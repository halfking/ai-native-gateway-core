#!/usr/bin/env bash
# ★★ r1048 轮（★ 2026-10-29）：★ 本脚本在【宿主】上编译 Go ⇒ ⇒ 子进程会往 Go 的
# ★★ 构建缓存里写产物 ⇒ ⇒ 而那个缓存默认是【用户那个全局的】⇒ ⇒ 必须指向【专用缓存】
# ★★ （★ 目录约定与 6 GB 上限见 `scripts/lib/gocache.sh`；★ 理由与实测读数见
# ★★ `internal/gocache` 的包注释 ⇒ ⇒ ★★ 实测：★ **单包** `go test ./admin/` 就要
# ★★ **846 MB** ⇒ ⇒ ★★ 体积由【传递依赖闭包】决定 ⇒ ⇒ ★★ 按「编译范围」分层不成立）。
# ★★ 【失败安全】：★ 找不到共享入口 ⇒ ⇒ **不设 GOCACHE**（★ 宁可漏隔离 ⇒ ⇒ 也不要把
# ★★ GOCACHE 设成垃圾值 ⇒ ⇒ 那会让 go 直接报错 ⇒ ⇒ 把脚本弄坏）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use script
fi
# =====================================================================
# scripts/deploy-seamless.sh — 原子符号链接无缝部署 (245 / 154)
#
# 激活仓库已有的 deploy-lib/host.sh 原子切换机制：
#   releases/<version>/  每次部署一个自洽 bundle (binary + web + 校验)
#   current → releases/<version>   原子 ln -sfn 切换
#   gateway / web / version.json → current/...  符号链接间接层
#
# 与老的 deploy-245.sh / deploy-154.sh (stop→mv→scp→start) 并存：
#   - 老脚本保留为 fallback，本脚本是其增量替代
#   - 停机窗口从 ~15-35s 缩短到 ~5-8s (单次 restart)
#   - 回滚从「找 .bak 文件手动 mv」变成一条命令切回任意 verified 版本
#   - 文件状态永不破损：上传到独立目录，校验通过才切换符号链接
#
# 用法:
#   bash scripts/deploy-seamless.sh deploy 245 --seq 1004   # 部署到 245
#   bash scripts/deploy-seamless.sh deploy 154 --seq 1005   # 部署到 154 (默认通过 252 跳板机)
#   bash scripts/deploy-seamless.sh deploy 154 --direct     # 部署到 154 (直连，跳过跳板机)
#   bash scripts/deploy-seamless.sh rollback 245            # 一键回滚
#   bash scripts/deploy-seamless.sh rollback 154
#   bash scripts/deploy-seamless.sh status 245              # 查看 releases
#   bash scripts/deploy-seamless.sh deploy 245 --no-frontend --seq 1004
#   bash scripts/deploy-seamless.sh deploy 245 --force  # 恢复 stale locks 后重建
#
# 154 SSH 连接策略:
#   默认: 通过 252 跳板机 (root@115.29.212.252) 连接，最稳定
#   --direct: 直连 47.97.111.154:25022（应急场景，如 252 不可达）
#
# 安全网:
#   - healthz 失败 → 自动 rollback 到上一个 verified 版本
#   - healthz 通过但 DB 未就绪 (503) → 同样自动 rollback
#   - adopt 步骤保留旧二进制为 releases/legacy-<ts>/ (verified=true)
#   - build_seq 单调递增 (245→1004, 154→1005)
# =====================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$PROJECT_ROOT"

# ★★ 解析 envs SSOT 根（loader.sh 所在目录）—— ★ 必须**在**下面 source
#   共享部署库**之前**完成：
#   ① deploy-lib/deploy-prereqs.sh 的 envs 检查读的是 ${ENVS_ROOT:-<默认死路径>}
#      ⇒ ENVS_ROOT 此刻已 export ⇒ 共享库那条检查跟着我们的解析走；
#   ② 共享库的默认值 `$HOME/workspace/ai-native-tools/envs` 在 2026-11-04 工作区
#      重组后已不存在（envs 仓落到 deploy/envs/）⇒ 只靠共享库默认值必失败。
#   候选链的**单一真相**在 scripts/envs-resolve.sh（失败语义 rc=64 + 可执行提示）。
# shellcheck source=envs-resolve.sh
source "$SCRIPT_DIR/envs-resolve.sh"

# P1.1 SSOT 软链后，deploy-lib/db-changelog.sh 的 repo_root 第三级 fallback
# （BASH_SOURCE/../..）解析到共享库目录而非本仓库，迁移 ledger 逐版本核对会因
# canonical 文件 glob 为空而拒绝部署。这里显式钉住 resolver 的 override #1。
export DB_CHANGELOG_REPO_ROOT="$PROJECT_ROOT"
[[ -d "$DB_CHANGELOG_REPO_ROOT/sql/migrations" ]] || {
  echo "FATAL: DB_CHANGELOG_REPO_ROOT=$DB_CHANGELOG_REPO_ROOT 下没有 sql/migrations" >&2
  exit 64
}

# source 共享部署库 SSOT（P1.1）：_shared-lib.sh 导出 AIAN_DEPLOY_LIB 并预载
# deploy-prereqs.sh + deploy-image-resolution.sh；其余按需从 $AIAN_DEPLOY_LIB 加载。
# 历史副本留档于 deploy-lib.legacy/；scripts/deploy-lib 为共享 SSOT 的相对软链
# （deploy-154/245 等旧入口与 tests/ 仍经它加载）。
# shellcheck source=_shared-lib.sh
source "$SCRIPT_DIR/_shared-lib.sh"
# shellcheck source=deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
# shellcheck source=deploy-lib/ssh-retry.sh
source "$AIAN_DEPLOY_LIB/ssh-retry.sh"
# shellcheck source=deploy-lib/lock.sh
source "$AIAN_DEPLOY_LIB/lock.sh"
# shellcheck source=deploy-lib/host.sh
source "$AIAN_DEPLOY_LIB/host.sh"
# shellcheck source=deploy-lib/post-deploy-verify.sh
source "$AIAN_DEPLOY_LIB/post-deploy-verify.sh"
# shellcheck source=deploy-lib/db-changelog.sh
source "$AIAN_DEPLOY_LIB/db-changelog.sh"
# shellcheck source=deploy-lib/zero-downtime.sh
source "$AIAN_DEPLOY_LIB/zero-downtime.sh"

GREEN=$'\033[0;32m'; YELLOW=$'\033[1;33m'; RED=$'\033[0;31m'; BLUE=$'\033[0;34m'; NC=$'\033[0m'
log()  { echo -e "${BLUE}[seamless]${NC} $*"; }
ok()   { echo -e "${GREEN}  ✓${NC} $*"; }
warn() { echo -e "${YELLOW}  ⚠${NC} $*"; }
err()  { echo -e "${RED}  ✗${NC} $*" >&2; }

# ── 参数解析 ────────────────────────────────────────────────────
ACTION="${1:-}"; TARGET="${2:-}"
SEQ_FLAG=""; SKIP_FRONTEND=false; FORCE=false; LEGACY_RESTART=false
shift 2 2>/dev/null || true
while [[ $# -gt 0 ]]; do
  case "$1" in
    --seq) SEQ_FLAG="--seq $2"; shift 2 ;;
    --no-frontend) SKIP_FRONTEND=true; shift ;;
    --force) FORCE=true; shift ;;
    --direct) export SSH_RETRY_DIRECT_MODE=1; shift ;;
    --legacy-restart) LEGACY_RESTART=true; shift ;;
    --ssh-retries) export SSH_RETRY_MAX=$2; shift 2 ;;
    --ssh-verbose) export SSH_RETRY_VERBOSE=1; shift ;;
    -h|--help)
      sed -n '2,40p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0 ;;
    *) err "未知参数: $1"; exit 1 ;;
  esac
done

[[ -n "$ACTION" ]] || { err "用法: deploy-seamless.sh <deploy|rollback|status> <245|154> [--seq N] [--force] [--ssh-retries N]"; exit 1; }
[[ -n "$TARGET" ]] || { err "缺少目标 (245|154)"; exit 1; }
if [[ "$FORCE" == true && "$ACTION" == status ]]; then
  err "--force 仅适用于 deploy 或 rollback，不适用于 status"
  exit 64
fi

if [[ "$LEGACY_RESTART" == true && "$ACTION" != deploy ]]; then
  err "--legacy-restart 仅适用于 deploy"
  exit 64
fi

case "$TARGET" in
  154|245) ;;
  *) err "不支持的目标: $TARGET (仅 154|245)"; exit 1 ;;
esac

DEPLOY_LOCAL_LOCK_HELD=0
DEPLOY_BUILD_LOCK_HELD=0
DEPLOY_REMOTE_LOCK_HELD=0
DEPLOY_REMOTE_LOCK_PATH="/var/lib/llm-gateway-go/deploy.lock"
if [[ "$ACTION" == deploy || "$ACTION" == rollback ]]; then
  # Each target has its own lock: deployments to 154 and 245 use separate
  # remote hosts and must not block one another locally.
  #
  # 2026-09-18（并发部署竞争排查，MiniMax thinking 事故 §6.3）：本地锁路径
  # 钉死在机器级 /tmp，不随 $TMPDIR 漂移 —— 此前 "${TMPDIR:-/tmp}/..." 在
  # 不同 shell 环境（交互终端 /var/folders vs cron/agent 沙箱 unset→/tmp 或
  # 私有 TMPDIR）下解析出不同路径，本地锁层对不同 worktree / 不同上下文的
  # 并发部署静默失效，只剩远端 mkdir 锁兜底（--force 恢复时连它也不保）。
  # 显式 LOCK_LOCAL_DIR 仍可覆盖（测试用）。
  LOCK_LOCAL_DIR="/tmp/kx-llm-gateway-deploy-${TARGET}.lock"
  LOCK_LOCAL_TARGET="$TARGET"
  if [[ "$FORCE" == true ]]; then
    lock_recover_local "$TARGET" 1 || exit $?
  fi
  lock_acquire_local || exit $?
  DEPLOY_LOCAL_LOCK_HELD=1
fi

deploy_cleanup() {
  local status=$?
  trap - EXIT INT TERM
  # 2026-08-27: 升级页的清理由成功验证/成功回滚路径负责。
  # 如果新版本验证失败且回滚也失败，保留 marker，避免未确认版本继续
  # 接收真实请求；如果启用 marker 后尚未开始切换，则旧服务仍在运行，
  # 可以安全撤掉页面，避免一次性预检失败留下陈旧页面。
  if [[ "${UPGRADE_BANNER_ACTIVE:-0}" == 1 && "${UPGRADE_SWITCH_STARTED:-0}" != 1 && -n "${SSH_CMD:-}" ]]; then
    upgrade_hide_all >/dev/null 2>&1 || true
  fi
  if [[ "${DEPLOY_REMOTE_LOCK_HELD:-0}" == 1 ]]; then
    lock_release_remote remote_ssh "$DEPLOY_REMOTE_LOCK_PATH" || true
  fi
  if [[ "${DEPLOY_BUILD_LOCK_HELD:-0}" == 1 ]]; then
    lock_release_build || true
  fi
  if [[ "${DEPLOY_LOCAL_LOCK_HELD:-0}" == 1 ]]; then
    lock_release_local || true
  fi
  ssh_retry_close_all || true
  exit "$status"
}
trap deploy_cleanup EXIT INT TERM

# Load the shared envs SSOT before resolving SSH keys or target settings.
# ★ 2026-11-05：ENVS_ROOT 已由 scripts/envs-resolve.sh 解析并 export（在本文件
#   上游、source 共享部署库**之前**）⇒ 这里只负责「按目标机加载 envs」。
#   ★ 历史包袱（留档）：这一段原本内联了一个**两候选链**
#     （ai-native-workspace/envs → ai-native-tools/envs）且**兜底默认值**指向
#     ai-native-workspace ⇒ 工作区重组后两个候选全落空 ⇒ 每次部署第一步就退出：
#       ✗ envs SSOT loader not found: .../ai-native-workspace/envs/loader.sh
#     ⇒ 报的是一条**本机从来不存在**的死路径 ⇒ 看起来像「envs 丢了」，
#        实际是「默认值没跟着迁移改」。⇒ 现在收口到 envs-resolve.sh（单一真相）。
case "$TARGET" in
  245) ENV_SERVER="8.136.114.245" ;;
  154) ENV_SERVER="47.97.111.154" ;;
esac
# shellcheck disable=SC1090
source "$ENVS_ROOT/loader.sh" --all --project llm-gateway-go --server "$ENV_SERVER"

# ── SSH 命令构造 (2026-07-16: 走 ssh-retry.sh) ─────────────────
# 关键设计：host.sh 内部用 "$ssh_cmd" "remote-shell-cmd" 调用。
# 我们包装两个函数 remote_ssh / remote_ssh_pipe, 内部走 ssh-retry
# (ControlMaster 连接复用 + 指数退避重试). ssh-retry.sh 在 source 时
# 已安装 EXIT trap 自动清理 master socket.
#
# 154 公网 IP 47.97.111.154 偶发抖动 — 加 fallback via 252.
# 通过 ProxyCommand 实现: 本机 ssh → 252:25022 → 154.
# ssh-retry 会先直连, 失败 N 次后切到 ProxyCommand 路径.
SSH_PORT="${LLM_GATEWAY_SSH_PORT:-${SSH_PORT:-25022}}"
case "$TARGET" in
  245) SSH_KEY_FILE="${SSH_KEY_245:-${SSH_KEY_FILE:-}}" ;;
  154) SSH_KEY_FILE="${SSH_KEY_154:-${SSH_KEY_FILE:-}}" ;;
esac
# ★ 2026-12-05 键解析兜底 ——
#   targets.sh 的 _ssh_key_for 是既有 SSOT，头注明写「All ssh host / key
#   lookups prefer the per-target env override (e.g. SSH_KEY_245), fall back
#   to the global defaults set in scripts/deploy.sh, and otherwise return the
#   documented value」，但本脚本此前**只**认环境变量 ⇒ 裸跑
#   `bash scripts/deploy-245.sh` 必然在 "missing injected SSH key" 处退出，
#   契约里写好的默认值形同虚设。
#   ⇒ 兜底走 _ssh_key_for，让「契约默认值」真正生效；环境变量仍然优先。
if [[ -z "$SSH_KEY_FILE" || ! -f "$SSH_KEY_FILE" ]]; then
  SSH_KEY_FILE="$(_ssh_key_for "$TARGET")"
fi
if [[ -z "$SSH_KEY_FILE" || ! -f "$SSH_KEY_FILE" ]]; then
  err "missing injected SSH key for target $TARGET"
  exit 1
fi
export SSH_PORT SSH_KEY_FILE

SSH_HOST_CACHE=()
ssh_retry_init "$TARGET"

# host.sh 函数签名要求 ssh_cmd 是一个「可被 "$ssh_cmd" 调用的名字」。
# 我们定义 wrapper, 内部调 ssh_run <target> <cmd>。
remote_ssh() {
  ssh_run "$TARGET" "$1"
}
remote_ssh_pipe() {
  ssh_run_pipe "$TARGET" "$1"
}
SSH_CMD="remote_ssh"

# remote_probe <url> <timeout_secs>
# Polls a single HTTP endpoint until it returns a 2xx within the deadline.
# On success: prints the body on stdout (caller may ignore).
# On failure: prints a single-line diagnostic on stdout (captured by the caller
# via command substitution) explaining why the probe failed — curl exit code,
# the last HTTP status seen, or a timeout marker. The function NEVER aborts the
# script; it is the caller's job to inspect the captured diagnostic.
#
# URL is interpolated into a remote shell command. Callers MUST pass a
# hardcoded path under the candidate's port (no user-supplied query string,
# no single quotes). Current call sites pass http://127.0.0.1:<port>/{healthz,
# readyz,version}, all of which are safe.
#
# 2026-09-19（部署工单不变量）: 本脚本运行在部署机、网关跑在目标机，curl
# 一律经 remote_ssh 在目标机执行 —— 这里的 127.0.0.1 是网关主机的 loopback，
# 不是部署机的。只有 deploy-local.sh（与网关同机）允许在本机直接 curl
# 127.0.0.1。失败前缀用 "remote probe failed"，覆盖 ssh 层失败与远端探测
# 超时两种情况，避免 "ssh transport failed" 让人误以为探到了部署机本机。
remote_probe() {
  local url="$1" timeout="${2:-30}"
  local body
  # Capture both the curl exit code and the HTTP body. We use -w to append
  # the status line so a 5xx response surfaces distinctly from a connection
  # refused / timeout. The final line of stdout is the curl exit marker so
  # the caller can distinguish "transport failed" from "200 but wrong body"
  # without re-parsing the body itself.
  body=$(remote_ssh "deadline=\$((\$(date +%s)+${timeout})); while [ \"\$(date +%s)\" -lt \"\$deadline\" ]; do out=\$(curl -sS --max-time 2 -w '\n%{http_code}' '${url}' 2>&1); code=\$(printf '%s' \"\$out\" | tail -n1); body=\$(printf '%s' \"\$out\" | sed '\$d'); if printf '%s' \"\$code\" | grep -qE '^[0-9]+\$' && [ \"\$code\" -ge 200 ] && [ \"\$code\" -lt 400 ]; then printf '%s\n__CURL_OK__' \"\$body\"; exit 0; fi; sleep 1; done; printf 'probe timeout after ${timeout}s, last attempt: %s\n__CURL_FAIL__' \"\$out\"; exit 1" 2>&1) || {
    printf 'remote probe failed (curl runs on %s via ssh): %s' "$TARGET" "$body"
    return 1
  }
  local marker
  marker=$(printf '%s' "$body" | tail -n1)
  if [[ "$marker" == "__CURL_OK__" ]]; then
    printf '%s' "$body" | sed '$d'
    return 0
  fi
  printf '%s' "$body" | sed '$d'
  return 1
}

# version_identity_matches compares /version JSON with the immutable identity
# read from the staged bundle. It prints a concise diagnostic on mismatch.
version_identity_matches() {
  local body=$1 expected_version=$2 expected_seq=$3 expected_sha=$4 expected_date=$5
  VERSION_BODY="$body" EXPECTED_VERSION="$expected_version" EXPECTED_SEQ="$expected_seq" \
    EXPECTED_SHA="$expected_sha" EXPECTED_DATE="$expected_date" python3 -c '
import json, os, sys
try:
    actual = json.loads(os.environ["VERSION_BODY"])
except Exception as exc:
    print(f"invalid JSON: {exc}; body={os.environ['"'"'VERSION_BODY'"'"']}")
    raise SystemExit(1)
expected = {
    "version": os.environ["EXPECTED_VERSION"],
    "build_seq": int(os.environ["EXPECTED_SEQ"]),
    "git_sha": os.environ["EXPECTED_SHA"],
    "build_date": os.environ["EXPECTED_DATE"],
}
mismatches = [f"{key}: expected={value!r} got={actual.get(key)!r}" for key, value in expected.items() if actual.get(key) != value]
if mismatches:
    print("; ".join(mismatches) + f"; body={os.environ['"'"'VERSION_BODY'"'"']}")
    raise SystemExit(1)
'
}

# 9.6 收敛语义（2026-11-29 245 seq 3207 假半切换态复盘后的重写）：
# nginx graceful reload 不是瞬时原子路由切换。reload 后旧 worker 进入
# "shutting down" 排空态，但在监听 socket 关闭前仍可能接受新连接，且用的
# 是它启动时加载的旧 upstream 配置（245 实测 2026-11-29 04:09 受控复现：
# 切 fragment + reload 后 12 个全新连接里前 2 个仍打到旧后端；02:39 现场
# reload 后 ~3s 内 3 个探测样本全部返回旧身份）。零容忍的「20/20 必须全对」
# 会把这段过渡期抖动判成「文件已切、流量未切」，触发假回滚——而候选本身
# 是健康的（readyz 200），回滚反而把正确的发布撤掉了。
#
# 新判据（三段式收敛）：
#   ① 总预算 40 个样本（>20，覆盖慢收敛）；
#   ② 旧身份样本只允许出现在过渡期：出现即把「连续收敛计数」清零，
#      并累计 bad_count；
#   ③ 收敛判定 = 尾部连续 TAIL_CONSECUTIVE_OK（默认 20）个样本全部携带
#      本次发布身份。即：尾部 20 连对，之前允许有旧身份抖动；
#   ④ 传输层失败（curl 非零退出/非 2xx）与响应体解析失败仍然立即
#      fail-closed return 1——它们不是「旧代 worker 的良性抖动」，是链路故障；
#   ⑤ 预算耗尽仍不满足 ③ ⇒ 判半切换态（旧身份持续在场 = 真回退信号）。
#
# 传输层失败 fail-closed 而旧身份允许抖动的不对称是有意的：404/502/连接
# 拒绝说明 nginx 或目标端口真的坏了（OOM/配置错/端口冲突），延续 9.5 的
# 语义；「返回 200 但身份是旧的」只说明 reload 还没收敛完；而 200 但非
# JSON（HTML 错误页等）说明网关本身坏了，同样 fail-closed。
verify_nginx_identity_samples() {
  local url=$1 probe_args=$2 expected_version=$3 expected_seq=$4 expected_sha=$5 expected_date=$6
  local sample body tail_consecutive=0 bad_count=0 match_rc
  local total_samples=40 tail_needed=${NGINX_IDENTITY_TAIL_OK:-20}
  for ((sample=1; sample<=total_samples; sample++)); do
    # 样本间留 ~0.5s 间隔：ssh+curl 全速连发时 40 样本 ~2s 内打完，会整体
    # 落在 reload 过渡窗内（旧 worker 还在接连接），预算被白白烧光。间隔让
    # 40 样本覆盖 ~20s 的收敛窗；样本本身经 ssh 在目标机执行，节流也在
    # 部署机侧 sleep，不影响目标机。
    (( sample > 1 )) && sleep 0.5
    body=$("$SSH_CMD" "curl -kfSs ${probe_args} -H 'Connection: close' --max-time 5 '$url'" 2>/dev/null) || return 1
    # 非法 JSON（invalid JSON）与合法 JSON 但旧身份必须区分：前者 fail-closed，
    # 后者是 graceful reload 过渡期抖动。version_identity_matches 的诊断串打在
    # stdout；errexit 下不能裸调（非零返回会终止脚本），必须挂在 if/|| 里。
    local diag
    diag=$(version_identity_matches "$body" "$expected_version" "$expected_seq" "$expected_sha" "$expected_date") && match_rc=0 || match_rc=$?
    if (( match_rc == 0 )); then
      tail_consecutive=$((tail_consecutive + 1))
      (( tail_consecutive >= tail_needed )) && return 0
    elif printf '%s' "$diag" | grep -q "invalid JSON"; then
      # 200 但响应体不是合法 JSON：网关坏了（HTML 错误页/代理截断），
      # 与传输层失败同语义 fail-closed。
      return 1
    else
      # JSON 合法但身份是旧的：graceful reload 过渡期的良性抖动，
      # 清零尾部连续计数、消耗预算继续等收敛。
      tail_consecutive=0
      bad_count=$((bad_count + 1))
    fi
  done
  # 40 个样本里始终凑不出尾部 20 连对：旧身份持续在场，判半切换态。
  return 1
}

# detect_active_side — 部署前在目标机实测 8781/8782 哪个端口真正有网关在监听。
#
# 2026-09-19（部署工单）：旧逻辑直接信任 run/active-port 文件，但失败部署
# （candidate-port 已写、active-port 未推进）、rollback 以及任何带外手工
# systemctl 操作都会让该文件失真——失真的直接后果是候选与旧实例撞端口
# （bind: address already in use），或探针打到一个没人监听的端口报
# "Connection refused"（2026-09-19 245 工单现场即此形态）。本函数改用
# ss -ltnp 实测两个契约端口：
#   恰好一个在监听 → 它是 active；候选 = 契约对里的另一个
#   两个都在监听   → 用 nginx upstream fragment（真实流量去向）仲裁 active，
#                    另一侧视为残留实例，记入 DETECTED_STALE_PORT，由后续
#                    预热步骤的 systemctl stop 清理；fragment 无法仲裁时
#                    fail-closed，拒绝盲切
#   都没监听       → 全新主机：active 取契约 active_port（8781）
# 候选端口永远只在契约对 {8781, 8782} 内轮换，绝不落到其它值。
# 所有探测命令都经 remote_ssh 在目标机执行——本脚本跑在部署机上，
# 127.0.0.1 只允许出现在传给 remote_ssh 的远端命令串里（deploy-local.sh
# 例外：它与网关同机）。
#
# 成功时设置三个全局变量；失败时返回 1（调用方 exit）。
detect_active_side() {
  local contract_active contract_candidate listeners line
  local active_seen=0 candidate_seen=0 active_pid= candidate_pid=
  contract_active=$(target_field "$TARGET" active_port)
  contract_candidate=$(target_field "$TARGET" candidate_port)
  DETECTED_ACTIVE_PORT=""
  DETECTED_ACTIVE_UNIT=""
  DETECTED_STALE_PORT=""

  listeners=$(remote_ssh "ss -ltnp 2>/dev/null | grep -E ':${contract_active}[[:space:]]|:${contract_candidate}[[:space:]]' || true" 2>/dev/null || true)
  while IFS= read -r line; do
    [[ -z "$line" ]] && continue
    if printf '%s' "$line" | grep -q ":${contract_active}[[:space:]]"; then
      active_seen=1
      active_pid=$(printf '%s' "$line" | sed -n 's/.*pid=\([0-9][0-9]*\).*/\1/p' | head -n1)
    else
      candidate_seen=1
      candidate_pid=$(printf '%s' "$line" | sed -n 's/.*pid=\([0-9][0-9]*\).*/\1/p' | head -n1)
    fi
  done <<< "$listeners"

  if (( active_seen && candidate_seen )); then
    local upstream_fragment_path upstream_port
    upstream_fragment_path=$(target_field "$TARGET" upstream_fragment)
    upstream_port=$(remote_ssh "sed -n 's/.*127\\.0\\.0\\.1:\\([0-9][0-9]*\\).*/\\1/p' '$upstream_fragment_path' 2>/dev/null | head -n1" 2>/dev/null || true)
    if [[ "$upstream_port" == "$contract_active" || "$upstream_port" == "$contract_candidate" ]]; then
      DETECTED_ACTIVE_PORT="$upstream_port"
      if [[ "$upstream_port" == "$contract_active" ]]; then
        DETECTED_STALE_PORT="$contract_candidate"
      else
        DETECTED_STALE_PORT="$contract_active"
      fi
      warn "端口 ${contract_active}/${contract_candidate} 均在监听：按 nginx upstream 仲裁 active=${upstream_port}；残留侧 ${DETECTED_STALE_PORT} 将在预热阶段清理"
    else
      err "${contract_active}/${contract_candidate} 均在监听，且 upstream fragment（${upstream_fragment_path}）无法仲裁流量去向（读到 '${upstream_port:-<空>}'）。疑似带外部署或残留实例，拒绝盲切；请 ssh 确认两端口进程归属后重跑。"
      return 1
    fi
  elif (( active_seen )); then
    DETECTED_ACTIVE_PORT="$contract_active"
  elif (( candidate_seen )); then
    DETECTED_ACTIVE_PORT="$contract_candidate"
  else
    warn "${contract_active}/${contract_candidate} 均无监听 —— 按 fresh 主机处理，active 取契约端口 ${contract_active}"
    DETECTED_ACTIVE_PORT="$contract_active"
  fi

  # 解析 active 监听进程的 systemd unit（drain 阶段要停的就是它；
  # ps -o unit= 把 pid 映射回 unit 名，比 run/active-service 文件可信）。
  local unit_pid=""
  if [[ "$DETECTED_ACTIVE_PORT" == "$contract_active" ]]; then unit_pid="$active_pid"; else unit_pid="$candidate_pid"; fi
  if [[ -n "$unit_pid" ]]; then
    DETECTED_ACTIVE_UNIT="$(remote_ssh "ps -o unit= -p '$unit_pid' 2>/dev/null" 2>/dev/null | tr -d '[:space:]' || true)"
  fi
  return 0
}

# Install the blue-green assets (canary unit template + nginx upstream
# fragment bootstrap) on the target by shipping a minimal repo slice and
# running scripts/install-blue-green-assets.sh there as a REAL script file.
# The installer is file-only: it writes the canary unit (backing up any unit
# it replaces), then runs daemon-reload + nginx -t. It never starts a
# candidate or changes traffic, so re-running it mid-deploy for drift repair
# is safe.
#
# 2026-08-31: the previous implementation piped the installer BODY into the
# ssh command string. That is unrunnable: `bash -c` leaves BASH_SOURCE
# unbound (set -u aborts at SCRIPT_DIR), the installer re-parses its
# positional defaults and clobbers the injected TARGET=245 back to 154, and
# $SCRIPT_DIR/../deploy/<unit> only exists in a repo checkout, which the
# target does not have. Hence: tar the installer + deploy/<unit> into a temp
# dir on the target (preserving the scripts/ + deploy/ layout so the
# installer's own path resolution works), then execute it with ROOT/TARGET
# as positional arguments and stream its output back.
run_blue_green_assets_install() {
  local canonical_unit tmpdir
  canonical_unit="$SCRIPT_DIR/../deploy/$(target_field "$TARGET" candidate_unit)"
  tmpdir="/tmp/kx-bg-assets-${TARGET}"
  if [[ ! -f "$canonical_unit" ]]; then
    err "run_blue_green_assets_install: missing canonical unit template $canonical_unit"
    return 1
  fi
  log "    [blue-green-assets] install-blue-green-assets.sh $REMOTE_ROOT $TARGET (on target)"
  if ! tar -C "$SCRIPT_DIR/.." -cf - scripts/install-blue-green-assets.sh \
       "deploy/$(target_field "$TARGET" candidate_unit)" \
       | remote_ssh_pipe "rm -rf '$tmpdir' && mkdir -p '$tmpdir' && tar -C '$tmpdir' -xf -"; then
    err "run_blue_green_assets_install: 上传安装切片到目标机失败"
    return 1
  fi
  remote_ssh "bash '$tmpdir/scripts/install-blue-green-assets.sh' '$REMOTE_ROOT' '$TARGET'; rc=\$?; rm -rf '$tmpdir'; exit \$rc" 2>&1 | sed 's/^/      /'
}

# Blue-green is opt-in until the candidate unit and Nginx include are installed
# on the target. The canonical deployer fails closed rather than silently
# reverting to the old stop/start path; operators may explicitly request the
# legacy emergency flow with --legacy-restart.
# ★ 2026-10-24：此处曾有一行无条件 `LEGACY_RESTART=false`，把参数解析（第 80-91 行
#   的 `--legacy-restart) LEGACY_RESTART=true`）的结果**在主流程里覆盖回 false**
#   ⇒ 该旗标自本行引入起就是死的（2026-10-24 实测：带旗标跑仍走蓝绿预热路径，
#   日志 0 次 "legacy"）。默认值已在第 80 行声明 ⇒ 删掉这行重置。

# 154 的公网 HTTPS 入口在 252 上终止 TLS 并代理到 154:8781。
# 仅 154 部署需要同步保护 252 的公网 vhost；245 有自己的公网 vhost。
public_252_ssh() {
  local script=${1:-}
  local key=${SSH_KEY_252:-${HOME}/.ssh/id_ed25519}
  [[ -f "$key" ]] || { err "missing SSH key for public 252 ingress: $key"; return 1; }
  ssh -i "$key" -p "$SSH_PORT" \
    -o BatchMode=yes -o StrictHostKeyChecking=accept-new \
    root@115.29.212.252 "$script"
}

upgrade_show_all() {
  local version=$1
  # 2026-08-28: 写完后等待 nginx 真正返回维护页再继续 (超时 120s，典型 ~60s)。
  # 仅在“静态页已生效”后才停机切换，避免在 marker 未生效的窗口暴露真实首页。
  host_show_upgrade_banner "$SSH_CMD" "$TARGET" "$version" || return 1
  if [[ "$TARGET" == "245" ]]; then
    # 245 nginx selects the pre-prod vhost by Host/SNI. Probe that vhost
    # explicitly; https://127.0.0.1/ can match a different default server.
    if ! host_wait_upgrade_banner "$SSH_CMD" "$TARGET" 120 \
        /opt/llm-gateway-go /opt/llm-gateway-go/maintenance \
        "https://llmgo.kxpms.cn/" \
        "--resolve llmgo.kxpms.cn:443:127.0.0.1"; then
      upgrade_hide_all >/dev/null 2>&1 || true
      return 1
    fi
  elif ! host_wait_upgrade_banner "$SSH_CMD" "$TARGET" 120; then
    upgrade_hide_all >/dev/null 2>&1 || true
    return 1
  fi
  if [[ "$TARGET" == "154" ]]; then
    if ! host_show_upgrade_banner public_252_ssh "$TARGET" "$version" \
        /opt/llm-gateway-go /var/www/llm-gateway-maintenance; then
      upgrade_hide_all >/dev/null 2>&1 || true
      return 1
    fi
    # 2026-08-28: 252 上探测必须用 252 自己的 vhost。probe 走 public_252_ssh
    # 在 252 上执行 curl, target 字段仍是 154 — 127.0.0.1 在 252 上命中的
    # 是无关 vhost, 会永远等不到维护页 (120s 误判失败)。
    # --resolve 把 llm.kxpms.cn 钉在 127.0.0.1, 确保命中 252 本机 vhost。
    if ! host_wait_upgrade_banner public_252_ssh "$TARGET" 120 \
        /opt/llm-gateway-go /var/www/llm-gateway-maintenance \
        "https://llm.kxpms.cn/" \
        "--resolve llm.kxpms.cn:443:127.0.0.1"; then
      upgrade_hide_all >/dev/null 2>&1 || true
      return 1
    fi
  fi
}

upgrade_hide_all() {
  local rc=0
  if [[ "$TARGET" == "154" ]]; then
    host_hide_upgrade_banner public_252_ssh "$TARGET" \
      /opt/llm-gateway-go /var/www/llm-gateway-maintenance || rc=1
  fi
  host_hide_upgrade_banner "$SSH_CMD" "$TARGET" || rc=1
  return "$rc"
}

if [[ "$ACTION" == deploy || "$ACTION" == rollback ]]; then
  if [[ "$FORCE" == true ]]; then
    lock_recover_remote "$SSH_CMD" "$TARGET" "$DEPLOY_REMOTE_LOCK_PATH" 1 || exit $?
  fi
  lock_acquire_remote remote_ssh_pipe "$TARGET" "$DEPLOY_REMOTE_LOCK_PATH" || exit $?
  DEPLOY_REMOTE_LOCK_HELD=1
fi

# upload 不用 scp，用 tar 管道走 ssh (单连接，更可靠)。
REMOTE_ROOT=$(host_root_for "$TARGET")
SERVICE_NAME=$(target_field "$TARGET" service_name)
HEALTH_URL=$(target_field "$TARGET" health_url)
BIN_NAME=$(host_binary_name "$TARGET")

# 154 用 /etc/llm-gateway-go/env；245 用 /opt/llm-gateway-go/.env
_env_file_for_target() {
  case "$TARGET" in
    154) printf '%s\n' "/etc/llm-gateway-go/env" ;;
    245) printf '%s\n' "/opt/llm-gateway-go/.env" ;;
    *)   printf '%s\n' "/etc/llm-gateway-go/env" ;;
  esac
}

# ── 自更新接线（2026-12-06 自更新审计轮）──────────────────────────────────
# 把「发布源 + 检查间隔 + 主机配置文件」写进 **SSOT**（/etc/llm-gateway-go/env）。
#
# ★ 为什么写 SSOT 而不是运行时副本（245 的 /opt/llm-gateway-go/.env）：
#   245 的运行时副本每次部署都被 SSOT **整文件覆盖**（[0/9] 段同步块）
#   ⇒ 写运行时副本等于白写 ⇒ 唯一持久位置是 SSOT。
#
# ★ 为什么 SOURCE_URL 默认指向 211 的 maintain（发版中心）：
#   真机实测（2026-12-06）：154/245 **本机**的 maintain 里**没有任何已发布版本**
#   （/api/v1/updates/latest?current_version=0.0.1 ⇒ 200 且**无 version 字段**）
#   ⇒ 只有 211 的 maintain 载有发版真源（2.6.20 / build_seq 3220）
#   ⇒ 三端统一指向它（154 已经是这个值 ⇒ 本段对 154 是幂等确认）。
#
# ★ 已声明的值不覆盖（运维声明优先），只补缺失项；唯一例外是
#   LLM_GATEWAY_UPDATE_ENV_FILE：它必须指向 SSOT，否则升级配置合同写进去的
#   「主机配置变更」会被下次部署的 SSOT 整文件覆盖抹掉（⇒ 订正并打印日志）。
#
# ★ 不注入 BIN_PATH/SERVICE_NAME：那两个键是**安装面**的落点，而安装面必须
#   跟随**蓝绿槽位**（%i）⇒ 它们落在 unit 模板的 ExecStart 里（见 deploy/*.service）。
_ensure_autoupdate_env() {
  local target="${1:-$TARGET}"
  local ssot="/etc/llm-gateway-go/env"
  local default_source="${LLM_GATEWAY_UPDATE_SOURCE_URL:-http://192.168.31.211:8082}"
  local default_interval="${LLM_GATEWAY_UPDATE_CHECK_INTERVAL:-1h}"
  local cur_source cur_interval cur_envfile

  if ! $SSH_CMD "test -f '$ssot'" 2>/dev/null; then
    warn "SSOT $ssot 不存在（$target 无 SSOT）⇒ 跳过自更新接线（不凭空造一份 env）"
    return 0
  fi

  cur_source="$($SSH_CMD "sed -nE 's/^(export )?LLM_GATEWAY_UPDATE_SOURCE_URL=(.*)$/\2/p' '$ssot' | tail -1" 2>/dev/null | tr -d '\r' || true)"
  cur_interval="$($SSH_CMD "sed -nE 's/^(export )?LLM_GATEWAY_UPDATE_CHECK_INTERVAL=(.*)$/\2/p' '$ssot' | tail -1" 2>/dev/null | tr -d '\r' || true)"
  cur_envfile="$($SSH_CMD "sed -nE 's/^(export )?LLM_GATEWAY_UPDATE_ENV_FILE=(.*)$/\2/p' '$ssot' | tail -1" 2>/dev/null | tr -d '\r' || true)"

  if [[ -z "$cur_source" ]]; then
    $SSH_CMD "printf '%s\n' 'LLM_GATEWAY_UPDATE_SOURCE_URL=$default_source' >> '$ssot'" \
      && ok "自更新发布源已注入 SSOT（${target}）：LLM_GATEWAY_UPDATE_SOURCE_URL=$default_source" \
      || warn "自更新发布源注入失败（${target}）"
  else
    ok "自更新发布源已声明（${target}）：LLM_GATEWAY_UPDATE_SOURCE_URL=${cur_source}（保留运维声明）"
  fi

  if [[ -z "$cur_interval" ]]; then
    $SSH_CMD "printf '%s\n' 'LLM_GATEWAY_UPDATE_CHECK_INTERVAL=$default_interval' >> '$ssot'" \
      && ok "自更新检查间隔已注入 SSOT（${target}）：$default_interval" \
      || warn "自更新检查间隔注入失败（${target}）"
  else
    ok "自更新检查间隔已声明（${target}）：${cur_interval}（保留运维声明）"
  fi

  if [[ "$cur_envfile" != "$ssot" ]]; then
    $SSH_CMD "sed -i -e '/^LLM_GATEWAY_UPDATE_ENV_FILE=/d' -e '/^export LLM_GATEWAY_UPDATE_ENV_FILE=/d' '$ssot' && printf '%s\n' 'LLM_GATEWAY_UPDATE_ENV_FILE=$ssot' >> '$ssot'" \
      && ok "自更新主机配置文件已订正为 SSOT（${target}）：${cur_envfile:-（缺失）} → $ssot" \
      || warn "自更新主机配置文件订正失败（${target}）"
  fi
}

# 确认 current、systemd MainPID 和运行二进制都属于目标 release。
_verify_running_release() {
  local expected_version=$1 service_name=${2:-$SERVICE_NAME}
  remote_ssh "ROOT='$REMOTE_ROOT' SERVICE='$service_name' EXPECTED_VERSION='$expected_version' python3 - <<'PYVERIFY'
import hashlib
import os
import subprocess

root = os.environ['ROOT']
service = os.environ['SERVICE']
expected = os.path.realpath(os.path.join(root, 'releases', os.environ['EXPECTED_VERSION']))
current = os.path.realpath(os.path.join(root, 'current'))
if current != expected:
    raise SystemExit(f'current mismatch: {current} != {expected}')
show = subprocess.check_output(
    ['systemctl', 'show', service, '--property=MainPID'],
    universal_newlines=True,
)
pid = ''
for line in show.splitlines():
    stripped = line.strip()
    if stripped.startswith('MainPID='):
        pid = stripped.split('=', 1)[1].strip()
        break
if not pid or pid == '0':
    raise SystemExit('systemd MainPID is not running')
running = os.path.realpath('/proc/%s/exe' % pid)
binary_name = os.path.basename(running)
expected_binary = os.path.join(expected, binary_name)
if not os.path.isfile(expected_binary):
    raise SystemExit(f'expected release binary missing: {expected_binary}')
if running != os.path.realpath(expected_binary):
    raise SystemExit(f'running executable mismatch: {running} != {expected_binary}')
def digest(path):
    value = hashlib.sha256()
    with open(path, 'rb') as handle:
        for block in iter(lambda: handle.read(1024 * 1024), b''):
            value.update(block)
    return value.hexdigest()
if digest('/proc/%s/exe' % pid) != digest(expected_binary):
    raise SystemExit('running executable checksum mismatch')
PYVERIFY"
}

# ── ★ 2026-12-15 L433：切流「重试 ＋ 读回验证 ＋ 失败即还原」三件套 ─────────
#
# ★ 缘起（★ 154 生产 502 事故的逐字取证 ★）：
#   21:25:52 目标机 nginx 报 `[emerg] host not found in upstream
#   "rm-bp1ogfdwdq304ubea.mysql.rds.aliyuncs.com:3306"` ⇒ 那是**与网关无关的
#   第三方 upstream**（RDS MySQL，写在 nginx.conf 的 stream 块里）⇒ **它的 DNS
#   抖动会让每一次 nginx reload 都可能失败**（21:26:30 又一次同样的 emerg）。
#   而当时的回滚路径是共享库的 `zd_switch_upstream`：
#     ① 写片段 → `nginx -t`（失败）⇒ 走进自己的失败分支
#     ② 失败分支把片段**还原成切流前的样子**（在回滚路径里＝**候选端口**）
#     ③ 调用方 `_bluegreen_abort` 用 `|| true` **吞掉失败**、**照样停了候选**
#   ⇒ ⇒ nginx 指向一个刚被停掉的端口 ⇒ **生产全量 502**（21:27 起，实测到
#     21:47 才被发现）。
#
# ★ 本函数把三件事做成不可绕过的 ★：
#   ① **有界重试**：瞬时 DNS 失败不是判死理由（默认 6 次 × 5s；可用
#      NGINX_SWITCH_ATTEMPTS / NGINX_SWITCH_RETRY_DELAY 覆盖）⇒ 实测该 DNS
#      在数分钟内即恢复 ⇒ 一次失败就放弃切流＝把可恢复故障变成不可恢复事故。
#   ② **读回验证**：reload 返回 0 ≠ 上游真的换了 ⇒ 用 `nginx -T` 读**生效
#      配置**，里面必须出现目标端口；读不到 ⇒ 判失败（「文件说新、流量走旧」
#      的半切换态由此被抓住）。
#   ③ **失败即还原**：失败时把片段还原成切流前的内容并**明确报出**，
#      由调用方决定能不能停候选（见 `_bluegreen_abort`）。
#
# 用法：host_switch_upstream_verified <fragment> <port> [label]
# 返回：0 = 已切到目标端口（生效配置读回确认）；1 = 失败（片段已还原）
host_switch_upstream_verified() {
  local fragment=$1 port=$2 label=${3:-switch}
  local attempts="${NGINX_SWITCH_ATTEMPTS:-6}"
  local delay="${NGINX_SWITCH_RETRY_DELAY:-5}"
  local i=1 detail="" backup=""
  # ★★★ 2026-12-16（★ 12h 审计轮修 ★★★）：★★ **每次调用先把「路由是否已回到旧端口」清零** ★★
  #   ⇒ 绝不允许上一次调用的 verdict 泄漏到这一次（★ 否则调用方会拿着陈旧的
  #   「已恢复」去停候选 ⇒ 又是一次全量 502 ★）。
  NGINX_ROUTE_RESTORED=0

  # ① 记下切流前的片段内容（失败时原样还原）
  backup=$(remote_ssh "cat '$fragment' 2>/dev/null || true")
  # ② 原子写入目标片段
  if ! remote_ssh "umask 022; printf 'server 127.0.0.1:%s max_fails=3 fail_timeout=10s;\n' '$port' > '$fragment.tmp' && mv -f '$fragment.tmp' '$fragment'"; then
    err "[$label] 写 upstream 片段失败（${fragment}）"
    return 1
  fi

  while [[ "$i" -le "$attempts" ]]; do
    if detail=$(remote_ssh "nginx -t 2>&1"); then
      if detail=$(remote_ssh "nginx -s reload 2>&1"); then
        if remote_ssh "nginx -T 2>/dev/null | grep -q '127.0.0.1:$port'"; then
          ok "[$label] upstream 已切到 127.0.0.1:${port}（第 ${i} 次尝试；nginx -T 读回生效配置确认）"
          return 0
        fi
        detail="nginx -s reload 返回 0，但 nginx -T 读回的生效配置里没有 127.0.0.1:$port"
      else
        detail="nginx -s reload 失败：$(printf '%s' "$detail" | tail -n1)"
      fi
    else
      detail="nginx -t 失败：$(printf '%s' "$detail" | grep -m1 -E 'emerg|error' || printf '%s' "$detail" | tail -n1)"
    fi
    warn "[$label] 第 $i/$attempts 次切流未生效：$detail"
    [[ "$i" -lt "$attempts" ]] && sleep "$delay"
    i=$((i+1))
  done

  # 全部尝试失败 ⇒ 还原片段（回到切流前的内容）并**让 nginx 重新加载**
  if [[ -n "$backup" ]]; then
    remote_ssh "printf '%s\n' '$backup' > '$fragment.tmp' && mv -f '$fragment.tmp' '$fragment'" || true
    # ★★★ 2026-12-16（★ 12h 审计轮修 ★★★）：★★★ **还原必须 reload ＋ 读回** ★★★
    #   ★ 原写「nginx 生效配置本来就还是旧的」⇒ ★ **只对「reload 从未成功」成立** ★
    #   ★ ⇒ 「reload 成功、但 `nginx -T` 读回没匹配上」的**半切换态**里、★ nginx
    #   ★   的**生效配置仍指向候选端口** ⇒ ★ 只还原**片段文件**（不 reload）⇒ ★
    #   ★   **文件说旧、流量走新** ⇒ ★ ⇒ 调用方据此停候选 ⇒ ★ **全量 502** ★
    #   ★   （★ 这正是 154 事故的形态 ★）⇒ ⇒ 本轮把还原补成「**reload ＋ 读回确认**」★★
    #   ★ ★★ 旧实现（★ `deploy-lib/zero-downtime.sh` 的还原分支 ★）本来就是
    #   ★ ★★ `mv -f '$old' '$fragment'; $nginx_test && $nginx_reload` ★★ ⇒ ★ 新实现在
    #   ★ ★★ 这条腿上**比旧实现少了一步 reload** ⇒ ★ ⇒ 本轮补回（★ 属回归修 ★）★★
    #   ★ ★★ 判据：★ 还原后 **reload 成功** ＋ **读回生效配置里确实是旧端口** ⇒
    #   ★ ★★ 才算「路由已回到旧端口」⇒ ★ 调用方才可以停候选（★ **不确认 ⇒ 一律
    #   ★ ★★ 不许停** ★★ ⇒ 宁可「版本没回退」也不制造 502 ★★）★★
    local old_port="" restored=0
    old_port="$(printf '%s\n' "$backup" | grep -oE '127\.0\.0\.1:[0-9]+' | head -1 | cut -d: -f2 | tr -d '[:space:]')"
    if [[ -n "$old_port" ]] \
       && remote_ssh "nginx -t 2>&1" >/dev/null 2>&1 \
       && remote_ssh "nginx -s reload 2>&1" >/dev/null 2>&1 \
       && remote_ssh "nginx -T 2>/dev/null | grep -q '127.0.0.1:$old_port'"; then
      restored=1
    fi
    if [[ "$restored" -eq 1 ]]; then
      NGINX_ROUTE_RESTORED=1
      err "[$label] 切流失败（$attempts 次尝试）⇒ upstream 片段已还原 ＋ nginx 已 reload ＋ 生效配置读回确认回到旧端口 $old_port"
    else
      err "[$label] 切流失败（$attempts 次尝试）⇒ upstream 片段已还原为切流前的内容，但**生效配置未确认回到旧端口**（★ 旧端口读数＝${old_port:-未知} ★）⇒ ⇒ 调用方**不得停候选**"
    fi
  else
    err "[$label] 切流失败（$attempts 次尝试）⇒ 切流前没有片段可还原，片段保留为本次写入值，请人工核对"
  fi
  return 1
}

# host_nginx_config_ok —— 切流**前**先确认目标机 nginx 当前配置本身是好的。
# ★ 为什么要它（★ 154 事故的另一半 ★）：目标机 nginx.conf 里含**与网关无关的
#   第三方 upstream**（本例 RDS MySQL）⇒ 它的 DNS 抖动会让 `nginx -t` 失败 ⇒
#   此时切流必然失败、且失败路径会把片段还原成候选端口 ⇒ ⇒ 切流前就拦下来、
#   旧实例继续服务（而不是先切后炸）。
host_nginx_config_ok() {
  local detail
  if detail=$(remote_ssh "nginx -t 2>&1"); then
    return 0
  fi
  err "nginx -t 失败（配置本身有问题，与本次发布无关）："
  printf '%s\n' "$detail" | sed 's/^/    /'
  return 1
}

# healthz 或 DB 校验失败时回滚到上一个 verified 版本
#
# ★ 2026-12-15 L433：★ 「★ 路由没恢复就不许停候选 ★」★★
#   旧实现：`zd_switch_upstream ... || true`（★ 失败被吞 ★）→ 照样停候选
#   ⇒ ⇒ nginx 指向已停端口 ⇒ 全量 502（★ 154 现场 ★）。
#   新实现：**先确认路由真的恢复到旧端口**，恢复不了 ⇒ **保留候选实例运行**
#   （它还在服务、nginx 还指着它）⇒ 宁可「版本没回退」也不制造 502；
#   同时落一个 `run/ABORT-ROUTE-UNRESTORED` 标记给运维。
_bluegreen_abort() {
  local reason=$1 old_version=$2 old_port=$3 candidate_port=$4 candidate_service=$5 upstream_fragment=$6 old_service=${7:-$SERVICE_NAME}
  err "$reason — restoring previous upstream"
  local route_restored=0
  if host_switch_upstream_verified "$upstream_fragment" "$old_port" "abort"; then
    route_restored=1
  else
    err "★★ 路由未能恢复到旧端口 $old_port ★★"
    err "★★ ⇒ nginx 仍指向候选端口 $candidate_port ⇒ **候选实例必须保持运行**（否则全量 502）★★"
    err "★★ ⇒ 人工处置：目标机执行 \`nginx -T | grep 127.0.0.1\` 看生效上游、\`systemctl status $candidate_service\` 看候选实例 ★★"
  fi
  if [[ "$route_restored" -eq 1 ]]; then
    if [[ -n "$old_version" ]]; then
      remote_ssh "set -e; ln -sfn '$REMOTE_ROOT/releases/$old_version' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'; printf '%s\\n' '$old_port' > '$REMOTE_ROOT/run/active-port'; printf '%s\\n' '$old_service' > '$REMOTE_ROOT/run/active-service'" || true
    fi
    zd_stop_candidate "$SSH_CMD" "$candidate_service"
    remote_ssh "rm -f '$REMOTE_ROOT/slots/$candidate_port' '$REMOTE_ROOT/run/candidate-port'" || true
  else
    warn "★ 保留候选实例运行（路由仍指向它）★ ⇒ 不改符号链接、不停候选、不删槽位"
    remote_ssh "printf 'route-restore-failed port=%s reason=%s at %s\n' '$candidate_port' 'abort' \"\$(date -Is)\" > '$REMOTE_ROOT/run/ABORT-ROUTE-UNRESTORED'" || true
  fi
}

_seamless_auto_rollback() {
  local reason=$1 failed_version=$2
  err "$reason — 自动回滚..."
  local prev
  prev=$(host_select_rollback_target "$SSH_CMD" "$TARGET" "$failed_version" 2>/dev/null || true)
  if [[ -n "$prev" ]]; then
    warn "回滚到 releases/$prev"
    if ! host_atomic_switch "$SSH_CMD" "$TARGET" "$prev" 2>&1 | sed 's/^/    /'; then
      err "回滚切换或 restart 失败"
      return 1
    fi
    # 2026-08-28: 90s → 120s, 启动时 license 验证 + 数据库迁移可能需要更长时间
    if host_wait_healthy "$SSH_CMD" "$TARGET" 120 2>&1 \
      && _verify_running_release "$prev" \
      && deploy_preflight_pg_from_remote_env "$SSH_CMD" "$(_env_file_for_target)"; then
      ok "已回滚到 $prev (healthz + running release + PG OK)"
      if [[ "${UPGRADE_BANNER_ACTIVE:-0}" == 1 ]]; then
        if upgrade_hide_all >/dev/null 2>&1; then
          UPGRADE_BANNER_ACTIVE=0
        else
          warn "回滚成功但升级静态页撤掉失败，保留 marker 保护流量"
          return 1
        fi
      fi
      return 0
    fi
    err "回滚后 healthz/DB 仍失败!"
    return 1
  fi
  err "无可用回滚目标! 手动检查: $SSH_CMD 'systemctl status $SERVICE_NAME'"
  return 1
}

# ── 子命令: status ─────────────────────────────────────────────
do_status() {
  log "目标 $TARGET 的 release 状态:"
  echo ""
  $SSH_CMD "cd '$REMOTE_ROOT' 2>/dev/null && {
    echo '当前 current 指向:'; readlink current 2>/dev/null || echo '  (无 current 符号链接 — 未 adopt)';
    echo '';
    echo '已部署的 releases:';
    if [ -d releases ]; then
      for d in releases/*/; do
        [ -d \"\$d\" ] || continue;
        v=\$(basename \"\$d\");
        verified='?';
        [ -f \"\$d/deployment.json\" ] && grep -q '\"verified\":true' \"\$d/deployment.json\" && verified='✓verified' || verified='unverified';
        printf '  %-30s %s\\n' \"\$v\" \"\$verified\";
      done;
    else echo '  (无 releases 目录)'; fi;
    echo '';
    echo '符号链接:';
    ls -la current ${BIN_NAME} web version.json 2>/dev/null | grep -- '->' || echo '  (无符号链接)';
  }" 2>&1 || err "无法读取 $TARGET 状态"
}

# ── adopt: 把扁平布局纳入 releases/ 体系 ────────────────────────
# 首次无缝部署时调用。把当前运行的二进制 + web 复制到
# releases/legacy-<ts>/，标记 verified=true，建 current 符号链接。
# 之后部署走纯符号链接。旧扁平文件保留不动 (fallback)。
do_adopt() {
  local ts legacy_dir
  ts=$(date +%Y%m%d-%H%M%S)
  legacy_dir="$REMOTE_ROOT/releases/legacy-$ts"

  log "[adopt] 检测到 $TARGET 未采用 releases/ 布局，执行一次性 adopt..."

  # 1. 建 legacy bundle。注意：不用 set -e (cp web 大目录部分失败可容忍)。
  #    用 heredoc 写 deployment.json 避免转义地狱。
  $SSH_CMD "
    mkdir -p '$legacy_dir/web'
    # 复制当前二进制。245 是实文件 gateway；154 是符号链接 llm-gateway-go。
    # cp -aL 解引用符号链接拿到底层实文件。失败则尝试版本化文件名。
    if cp -aL '$REMOTE_ROOT/$BIN_NAME' '$legacy_dir/$BIN_NAME' 2>/dev/null; then
      :
    else
      # 154: llm-gateway-go -> llm-gateway-go.v*.linux.amd64
      for f in '$REMOTE_ROOT'/llm-gateway-go.v*.linux.amd64; do
        [ -f \"\$f\" ] || continue
        cp -a \"\$f\" '$legacy_dir/$BIN_NAME' && break
      done
    fi
    chmod +x '$legacy_dir/$BIN_NAME' 2>/dev/null || true
    # 复制 web (展平)。部分失败可容忍 (web 可能很大)。
    cp -a '$REMOTE_ROOT/web/.' '$legacy_dir/web/' 2>/dev/null || true
    # version.json
    cp -a '$REMOTE_ROOT/version.json' '$legacy_dir/version.json' 2>/dev/null || true
    # 修正属主 (tar 上传可能带来非 root 属主)
    chown -R root:root '$legacy_dir' 2>/dev/null || true
    # 校验和 + deployment.json (verified=true，让 host_select_rollback_target 能选到它)
    ( cd '$legacy_dir' && sha256sum '$BIN_NAME' version.json 2>/dev/null > SHA256SUMS || true )
    NOW=\$(date -u +%Y-%m-%dT%H:%M:%SZ)
    printf '{\"target\":\"$TARGET\",\"version\":\"legacy-$ts\",\"verified\":true,\"verified_at\":\"%s\",\"adopted\":true}\n' \"\$NOW\" > '$legacy_dir/deployment.json'
    # 确认 deployment.json 写入成功 (调试用)
    [ -s '$legacy_dir/deployment.json' ] || echo 'adopt: WARN deployment.json empty'
  " || { err "adopt: 复制旧二进制失败"; return 1; }

  # 2. 建 current → legacy，再建符号链接 (binary/web/version.json)
  $SSH_CMD "
    cd '$REMOTE_ROOT'
    # 备份原扁平文件/符号链接 (不删除，保留为终极 fallback)
    if [ -e '$BIN_NAME' ] && [ ! -L '$BIN_NAME' ]; then
      mv '$BIN_NAME' '${BIN_NAME}.pre-adopt-$ts'
    elif [ -L '$BIN_NAME' ]; then
      rm -f '$BIN_NAME'
    fi
    if [ -e 'web' ] && [ ! -L 'web' ]; then
      mv 'web' 'web.pre-adopt-$ts'
    fi
    ln -sfn '$legacy_dir' current
    ln -sfn 'current/$BIN_NAME' '$BIN_NAME'
    ln -sfn 'current/web' web
    [ -f 'current/version.json' ] && ln -sfn 'current/version.json' version.json 2>/dev/null || true
  " || { err "adopt: 建符号链接失败"; return 1; }

  ok "adopt 完成: 旧版本纳入 releases/legacy-$ts/ (verified=true，可回滚兜底)"
  return 0
}

# ── 安全 prune: 保留所有 verified + active，仅清理 unverified 失败尝试 ──
# 不用 host_prune_releases (timestamp 排序对 adopted/legacy 有 bug)。
prune_releases_safe() {
  local active_version=$1
  # 远端脚本：遍历 releases/*/，保留 verified=true 或 == active 的；unverified 保留最新 2 个
  remote_ssh "
    cd '$REMOTE_ROOT/releases' 2>/dev/null || exit 0
    active='$active_version'
    keep_unverified=2
    # 2026-10-27 245 现场实证（seq 2873 部署轮）：current 指向的 unverified
    # release（2823）被本函数删掉 ⇒ nginx SPA 根 current/web 悬空 ⇒
    # try_files 内部重定向循环 ⇒ /?login=1 全站 500，而 healthz 全绿 ⇒
    # 部署照样报成功。⇒ current 与 slots/* 指向的 release 一律不删
    # （即使 unverified）——删掉它们等于拆掉正在服务或可回滚的地板。
    cur_release=\$(readlink '$REMOTE_ROOT/current' 2>/dev/null | xargs basename 2>/dev/null || true)
    slot_targets=\$(for s in '$REMOTE_ROOT'/slots/*; do [ -L \"\$s\" ] && readlink \"\$s\" | xargs basename 2>/dev/null; done)
    # 收集 unverified (按 mtime 降序)，保留最新 keep_unverified 个，其余删除
    unverified_list=\$(for d in */; do
      [ -d \"\$d\" ] || continue
      v=\$(basename \"\$d\")
      [ \"\$v\" = \"\$active\" ] && continue
      [ -n \"\$cur_release\" ] && [ \"\$v\" = \"\$cur_release\" ] && continue
      [ -n \"\$slot_targets\" ] && printf '%s\n' \"\$slot_targets\" | grep -qxF \"\$v\" && continue
      meta=\"\${d}deployment.json\"
      [ -f \"\$meta\" ] || continue
      grep -q '\"verified\":true' \"\$meta\" 2>/dev/null && continue
      echo \"\$(stat -c %Y \"\$d\" 2>/dev/null || echo 0) \$v\"
    done | sort -rn | awk 'NR>\"\$keep_unverified\"{print \$2}')
    [ -n \"\$unverified_list\" ] && echo \"\$unverified_list\" | while read v; do
      [ -n \"\$v\" ] && rm -rf \"\$v\" && echo \"pruned unverified: \$v\"
    done
    # A crashed deploy can leave slots/<port> symlinks pointing at releases
    # that no longer exist. Never touch the slot the run/ pointers currently
    # reference, even if it dangles — that needs operator eyes, not a prune.
    active_slot=\$(cat '$REMOTE_ROOT/run/active-port' 2>/dev/null || true)
    cand_slot=\$(cat '$REMOTE_ROOT/run/candidate-port' 2>/dev/null || true)
    cd '$REMOTE_ROOT/slots' 2>/dev/null || exit 0
    for s in *; do
      [ \"\$s\" = '*' ] && continue
      [ -e \"\$s\" ] && continue
      if [ \"\$s\" != \"\$active_slot\" ] && [ \"\$s\" != \"\$cand_slot\" ]; then
        rm -f \"\$s\" && echo \"pruned dangling slot: \$s\"
      fi
    done
  " 2>&1 | sed 's/^/    /' || true
}

# ── 上传 release bundle ────────────────────────────────────────
upload_release() {
  local bundle_dir=$1 version=$2
  local release_dir="$REMOTE_ROOT/releases/$version"
  log "[upload] tar pipe bundle → $TARGET:$release_dir"
  # 陈旧产物防线（远端侧，同 bc6e696b3）：同一 version 重跑（--seq 复用、
  # 上次上传中断）时 releases/<version>/ 可能残留半截/陈旧文件；tar 解包
  # 只覆盖同名文件，残留的旧 web 资产等会被原样带进新 release。先删再传。
  # 若该 version 正是 current 指向的活跃 release 则拒绝覆盖（对照
  # deploy-local.sh ensure_release_available 的 fail-closed 语义），
  # 防止删掉正在服务、可能还是回滚目标的 bundle。
  if remote_ssh "test -e '$release_dir'"; then
    local live_version
    live_version=$(remote_ssh "readlink '$REMOTE_ROOT/current' 2>/dev/null | xargs basename 2>/dev/null" 2>/dev/null || true)
    if [[ "$live_version" == "$version" ]]; then
      err "releases/$version 已存在且是当前活跃 release，拒绝覆盖；请使用新的 build_seq"
      return 1
    fi
    remote_ssh "rm -rf '$release_dir'" || { err "清理旧 releases/$version 失败"; return 1; }
  fi
  # 远端先建目录 (避免锁竞争)
  remote_ssh "mkdir -p '$release_dir'" || { err "mkdir releases 失败"; return 1; }
  # tar 管道上传整个 bundle (单 ssh 连道，--no-xattrs 抑制 macOS xattr 警告)
  tar czf - --no-xattrs -C "$bundle_dir" . | remote_ssh_pipe "tar xzf - -C '$release_dir'" || {
    err "tar 管道上传失败"; return 1; }
  # 修正属主为 root (tar 会保留本地 UID 501，导致 systemd 读不到)
  remote_ssh "chown -R root:root '$release_dir'" || true
  # 2026-09-13 Windows 部署宿主：MSYS 对无扩展名文件不授予执行位（noacl
  # 挂载下 chmod 也无效），tar 按本地视角把 gateway 存成 644 → 远端解包后
  # 候选 unit exec 直接 Permission denied (status 126)。显式恢复执行位；
  # 对 Mac/Linux 宿主是无操作。
  local staged_bin_name
  staged_bin_name=$(HOST_STAGE_TARGET="$TARGET" host_binary_name "$TARGET") || staged_bin_name="gateway"
  remote_ssh "chmod 0755 '$release_dir/$staged_bin_name'" || { err "恢复二进制执行位失败"; return 1; }
  ok "bundle 上传完成"
}

# carry_forward_web_remote <new_version>
# --no-frontend 语义修正（2026-09-22）：把刚上传 release 的 web/ 用线上
# current 发布的 web 原样顶替，避免把检出陈旧 web/dist 发布上线。
# 2026-10-04：web-mobile 同语义跟进——current 有就顶替，没有（首次带
# 移动端之前的旧发布）就保留 staged web-mobile。
# 返回 0=已顶替；1=无法顶替（无 current / current 即新版本 / current 无
# web / 远端拷贝失败），调用方降级保留 staged web 并 warn。
# stage_mobile_surface <bundle_dir>
# 2026-10-07：原实现在 web-mobile/dist 缺失时只 warn 就继续，于是 release 里带一个
# **空** web-mobile/ 目录；网关侧 NewMobileStaticHandler 启动探测一次拿不到就返回
# nil —— /m 与统一入口分流都不注册。发布日志一片绿，手机用户却悄悄回到桌面页。
# 2485 就是这样把移动端下线掉的，直到有人从外部发现。
#
# 刻意分三路，而不是一刀切 exit 1：--no-frontend 的语义本就是「web 沿用线上」，
# 那种情况下 dist 缺失是**预期**，稍后 carry_forward_web_remote 会从线上 current
# 顶替（见该函数 2026-10-04 那段）。一刀切会把所有后端专用发布全拦死。
#   · dist 存在                  → 拷贝
#   · 缺失且 SKIP_FRONTEND=true   → warn（预期语义，但显式说出来，不静默）
#   · 缺失且构建跑过（未跳过）    → 硬失败
stage_mobile_surface() {
  local bundle_dir=$1
  mkdir -p "$bundle_dir/web-mobile"
  if [[ -d web-mobile/dist ]]; then
    cp -R web-mobile/dist/. "$bundle_dir/web-mobile/" || { err "stage web-mobile 失败"; return 1; }
    return 0
  fi
  if [[ "$SKIP_FRONTEND" == "true" ]]; then
    warn "web-mobile/dist 缺失（--no-frontend）：按语义沿用线上 current 的 web-mobile"
    return 0
  fi
  err "web-mobile/dist 缺失但前端构建已执行 —— refusing to deploy without the mobile surface（/m 与统一入口分流将不注册）"
  return 1
}

carry_forward_web_remote() {
  local new_version=$1
  local probe
  probe=$(remote_ssh "cur=\$(readlink -f '$REMOTE_ROOT/current' 2>/dev/null || true); new=\$(readlink -f '$REMOTE_ROOT/releases/$new_version' 2>/dev/null || true); if [ -n \"\$cur\" ] && [ \"\$cur\" != \"\$new\" ] && [ -d \"\$cur/web\" ] && [ -f \"\$cur/web/index.html\" ]; then echo \"OK:\$cur\"; else echo NO; fi" 2>/dev/null || true)
  if [[ "$probe" != OK:* ]]; then
    return 1
  fi
  local cur_rel=${probe#OK:}
  remote_ssh "set -e; rm -rf '$REMOTE_ROOT/releases/$new_version/web'; cp -a '$cur_rel/web' '$REMOTE_ROOT/releases/$new_version/web'; chown -R root:root '$REMOTE_ROOT/releases/$new_version/web'; if [ -d '$cur_rel/web-mobile' ]; then rm -rf '$REMOTE_ROOT/releases/$new_version/web-mobile'; cp -a '$cur_rel/web-mobile' '$REMOTE_ROOT/releases/$new_version/web-mobile'; chown -R root:root '$REMOTE_ROOT/releases/$new_version/web-mobile'; fi" \
    || return 1
  log "[carry-forward] web(+web-mobile) ← $cur_rel"
  return 0
}

# tar records the bundle's '.' mode; a deployer's umask 077 otherwise makes
# the release untraversable by nginx even when every health API is healthy.
# Only public surfaces are normalized; private configs retain their modes.
normalize_release_web_permissions() {
  local release_dir="$REMOTE_ROOT/releases/$1"
  remote_ssh "set -e; chmod 0755 '$release_dir';
    for surface in web web-mobile; do
      if [ -d '$release_dir'/\"\$surface\" ]; then
        find '$release_dir'/\"\$surface\" -type d -exec chmod 0755 {} +
        find '$release_dir'/\"\$surface\" -type f -exec chmod 0644 {} +
      fi
    done"
}

verify_public_web() {
  local health_url probe_args base_url html html_type asset asset_type
  health_url=$(target_field "$TARGET" internal_https_health_url)
  [[ -n "$health_url" ]] || return 0
  base_url=${health_url%/*}
  probe_args=$(target_field "$TARGET" internal_https_probe_args)
  if [[ "$TARGET" == 154 && "$health_url" == https://127.0.0.1/* ]]; then
    base_url=https://llm.kxpms.cn
    probe_args="$probe_args --resolve llm.kxpms.cn:443:127.0.0.1"
  fi
  html=$(remote_ssh "curl -kfsS $probe_args --max-time 10 -w '\n%{content_type}' -H 'Accept: text/html' '$base_url/dashboard'") || return 1
  html_type=${html##*$'\n'}; html=${html%$'\n'*}
  html_type=$(printf '%s' "${html_type%%;*}" | tr '[:upper:]' '[:lower:]' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  [[ "$html_type" == text/html ]] || { err "dashboard media type is not HTML"; return 1; }
  [[ "$html" == *"<html"* && "$html" == *"</html>"* ]] || { err "dashboard did not return HTML"; return 1; }
  asset=$(printf '%s\n' "$html" | sed -n 's@.*src="\(/assets/[A-Za-z0-9._/-]*\.js\)".*@\1@p' | sed -n '1p')
  [[ "$asset" == /assets/*.js ]] || { err "dashboard has no built JavaScript entry"; return 1; }
  asset_type=$(remote_ssh "curl -kfsS $probe_args --max-time 10 -o /dev/null -w '%{content_type}' '$base_url$asset'") || return 1
  asset_type=$(printf '%s' "${asset_type%%;*}" | tr '[:upper:]' '[:lower:]' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  [[ "$asset_type" == text/javascript || "$asset_type" == application/javascript ]] || { err "dashboard entry is not JavaScript"; return 1; }
}

# ── 子命令: deploy ─────────────────────────────────────────────
# ── 目标机身份校验（2026-12-05 防误部署门） ────────────────────────
# 近因（2026-12-05 实测）：`LLM_GATEWAY_SSH_PORT=22` 直连 8.136.114.245 时，
# 从本 LAN 出发实际落到的是 **211**（hostname=docker / machine-id=af6c972b…），
# 而 245 经 252 跳板是 iZbp1ipiir49tmm01urycqZ / 711f2fd0… ⇒ 端口/路由错配
# 会把 245 的产物写到 211 头上。那次靠 PG 预检在写盘前中止，侥幸无损。
# ⇒ 处置：契约里钉死每台机的 hostname + machine-id，部署第一步先比对，
#   不一致 fail-closed。**把产物推到错误的机器上，比中止部署糟糕得多。**
# 应急旁路：LLM_GATEWAY_SKIP_IDENTITY_CHECK=1（使用须在报告里登记）。
deploy_preflight_target_identity() {
  local want_host want_mid got_host got_mid
  if [[ "${LLM_GATEWAY_SKIP_IDENTITY_CHECK:-0}" == "1" ]]; then
    warn "目标机身份校验被 LLM_GATEWAY_SKIP_IDENTITY_CHECK=1 跳过（须在报告登记）"
    return 0
  fi
  want_host=$(target_field "$TARGET" identity_hostname)
  want_mid=$(target_field "$TARGET" identity_machine_id)
  if [[ -z "$want_host" && -z "$want_mid" ]]; then
    return 0
  fi
  got_host=$(remote_ssh 'hostname' 2>/dev/null | tr -d '\r' | head -1)
  got_mid=$(remote_ssh 'cat /etc/machine-id 2>/dev/null' 2>/dev/null | tr -d '\r' | head -1)
  if [[ -n "$want_host" && "$got_host" != "$want_host" ]]; then
    err "目标机身份不符：期望 hostname=${want_host}，实得 hostname=${got_host:-<空>}"
    err "  把产物推到错误的机器上比中止部署糟糕得多 —— 中止部署。"
    return 1
  fi
  if [[ -n "$want_mid" && "$got_mid" != "$want_mid" ]]; then
    err "目标机身份不符：期望 machine-id=${want_mid}，实得 machine-id=${got_mid:-<空>}"
    err "  把产物推到错误的机器上比中止部署糟糕得多 —— 中止部署。"
    return 1
  fi
  ok "目标机身份校验通过：hostname=$got_host machine-id=$got_mid"
  return 0
}

do_deploy() {
  local version bundle_dir deploy_start
  deploy_start=$(date +%s)

  log "[0/9] 目标机身份校验"
  deploy_preflight_target_identity || exit 2

  # 2026-12-06（自更新审计轮）：自更新接线**先于** SSOT 同步落进 SSOT ⇒
  # ① 245 的运行时副本（/opt/llm-gateway-go/.env）在本次部署的同步块里就带上它；
  # ② 154 的运行时文件就是 SSOT 本身 ⇒ 直接生效。
  log "[0/9] 自更新接线（SSOT）"
  _ensure_autoupdate_env "$TARGET"

  # 2026-11-29 handoff P1 配置 SSOT：245/154 都有 /etc/llm-gateway-go/env（SSOT）
  # 与运行时 env（systemd EnvironmentFile 读的那份）两个文件；运维改 /etc、
  # 部署脚本改运行时副本的历史让两者漂移（245 实证：/etc OPS_NODE_REGION=154
  # 停留在旧值、IR 行缺失，而 /opt/.env 是对的）。部署前把 SSOT 同步进运行时
  # 副本，运维侧的修改随每次部署生效、部署侧的注入不再被下次手工回写覆盖。
  # 154 的运行时文件就是 /etc 本身（_env_file_for_target），同步是自拷贝 no-op，
  # 统一走一遍保持两个目标同一条流水线。
  log "[0/9] 配置 SSOT 同步 (/etc/llm-gateway-go/env → 运行时 env)"
  local _ssot_env="/etc/llm-gateway-go/env"
  local _runtime_env _ssot_bak
  _runtime_env=$(_env_file_for_target)
  _ssot_bak="${_runtime_env}.bak.presync.$(date +%Y%m%d-%H%M%S)"
  if [[ "$_runtime_env" != "$_ssot_env" ]]; then
    if $SSH_CMD "test -f '$_ssot_env'"; then
      $SSH_CMD "cp -p '$_runtime_env' '$_ssot_bak' 2>/dev/null || true; cp '$_ssot_env' '$_runtime_env' && chmod 0600 '$_runtime_env' && chown root:root '$_runtime_env'" \
        && ok "SSOT 已同步 → $_runtime_env (旧副本备份 $_ssot_bak)" \
        || warn "SSOT 同步失败，沿用现有 $_runtime_env 继续"
    else
      warn "/etc/llm-gateway-go/env 不存在（此环境无 SSOT），沿用现有 $_runtime_env"
    fi
  else
    ok "运行时 env 即 SSOT ($_runtime_env)，无需同步"
  fi

  log "[0/9] 部署前 PG 预检"
  # The env file holds DB credentials; tighten a historically loose 0644
  # to root-only so every deploy run converges it to 0600.
  $SSH_CMD "chmod 0600 '$(_env_file_for_target)' 2>/dev/null || true; chown root:root '$(_env_file_for_target)' 2>/dev/null || true" || true
  deploy_preflight_pg_from_remote_env "$SSH_CMD" "$(_env_file_for_target)" || exit 2

  log "[0.5/9] 运维节点 env (OPS_NODE_REGION)"
  bash "$SCRIPT_DIR/ops/ensure-ops-node-env.sh" "$TARGET" || warn "OPS_NODE_REGION 设置失败，继续部署"

  if [[ "$TARGET" == "245" ]]; then
    if ! $SSH_CMD "grep -q '^LLM_GATEWAY_ADMIN_USER=' '$(_env_file_for_target)' && grep -q '^LLM_GATEWAY_ADMIN_PASSWORD=' '$(_env_file_for_target)'" 2>/dev/null; then
      warn "245 .env 缺少 ADMIN_USER/PASSWORD → 从 154 同步"
      bash "$SCRIPT_DIR/ops/sync-245-env-from-154.sh" || warn "245 env 同步失败，继续部署"
    fi
  fi

  # 0.8 确保 IR 默认路径开启（spec §10.4.1）
  log "[0.8/9] 确保 TRANSPORT_LAYER_IR_ENABLED=true (spec §10.4.1)"
  local _env_file
  _env_file=$(_env_file_for_target)
  if $SSH_CMD "grep -q '^TRANSPORT_LAYER_IR_ENABLED=true' '$_env_file'" 2>/dev/null; then
    ok "IR 已在 env 中启用"
  else
    # 移除可能的旧 false 行，追加 true
    $SSH_CMD "sed -i '/^TRANSPORT_LAYER_IR_ENABLED=/d' '$_env_file' && echo 'TRANSPORT_LAYER_IR_ENABLED=true' >> '$_env_file'" \
      && ok "IR 已注入 env (TRANSPORT_LAYER_IR_ENABLED=true)" \
      || warn "IR env 注入失败（可手动: echo TRANSPORT_LAYER_IR_ENABLED=true >> ${_env_file}）"
  fi

  # ★ 2026-12-04（批判式审计轮）：兄弟服务入口（FreeLLM）的落点地址是
  # ★【部署方的事实】⇒ ⇒ 脚本**不猜、也不覆盖**（★ 覆盖会抹掉运维的显式声明 ★）。
  # ★ ⇒ 只做两件事：★ ① 检查该环境是否已声明 ★ ② 未声明时给出可操作的手工命令。
  # ★ 为什么必须提示：★ 未声明 ⇒ 该环境的 FreeLLM 入口 fail-closed（503）⇒ ⇒
  # ★ 而 systemd 路径的进程直接读 env 文件 ⇒ ★ 只要 env 里有该变量就自动生效
  # ★ ⇒ ⇒ 本检查的**唯一**作用是【把失败可见性提前到部署期】。
  # ★ ⚠️ 绝不可照抄上面 IR 那段的 `sed -i '/^KEY=/d'` 形态：★ 那是「强制改成
  # ★ 期望值」；★ 而站点域是**运维声明**、★ 各环境不同（★ 211/245 ⇒ itestu.cn
  # ★ 与兄弟服务同域；★ 154 ⇒ 网关域是 llm.kxpms.cn 而兄弟服务在 itestu.cn
  # ★ ⇒ ⇒ 该用显式 FREELLMAPI_PUBLIC_URL 指向真实可达的兄弟地址 ★）⇒ ⇒
  # ★ **删掉运维的值＝替运维做决定** ⇒ 不可接受。
  # ★ ⚠️ 【必须写在 SSOT（★ /etc/llm-gateway-go/env ★）、★ 而不是运行时副本 ★】
  # ★ 依据：★ 本脚本 [0/9] 段的「配置 SSOT 同步」会用 SSOT **整文件覆盖**
  # ★ 运行时副本（★ 245 的 /opt/llm-gateway-go/.env ★）⇒ ⇒ 写在运行时副本里的
  # ★ 声明**每次部署都会被抹掉**（★ 2026-12-04 本轮实测：★ 写入后被并发车道
  # ★ 的下一次部署覆盖、★ 计数归零 ★）⇒ ⇒ 声明的唯一持久位置是 SSOT ★。
  local _sd_check_ok=0
  for _sd_f in "/etc/llm-gateway-go/env" "$(_env_file_for_target)"; do
    if $SSH_CMD "grep -qE '^(export )?(LLM_GATEWAY_SITE_DOMAIN|FREELLMAPI_PUBLIC_URL)=[^[:space:]]' '$_sd_f'" 2>/dev/null; then
      _sd_check_ok=1
    fi
  done
  if [[ "$_sd_check_ok" == "0" ]]; then
    warn "env 未声明站点域/兄弟地址 ⇒ 该环境的 FreeLLM 入口将 503（fail-closed，票据不会被送到未声明的域）"
    warn "  需要该功能时，声明后重新部署（★ 写在 SSOT：★ /etc/llm-gateway-go/env ★ —— ★ 运行时副本会被 SSOT 整文件覆盖 ★）："
    warn "    echo 'LLM_GATEWAY_SITE_DOMAIN=<你的域>' >> /etc/llm-gateway-go/env              # 兄弟 = https://<label>.<你的域>"
    warn "    echo 'FREELLMAPI_PUBLIC_URL=https://<兄弟服务基址>' >> /etc/llm-gateway-go/env   # 显式指向真实可达的兄弟服务"
  else
    ok "兄弟服务入口已声明（站点域或显式兄弟 URL）"
  fi

  # Shared checkout build state (version files, web/dist, local staging) is
  # serialized independently from the per-target deployment lock.
  log "[build-lock] 获取共享构建锁"
  # Never honor an inherited build-lock path: force recovery and normal
  # acquisition must address the one shared checkout lock only.
  LOCK_LOCAL_BUILD_DIR="${TMPDIR:-/tmp}/kx-llm-gateway-build.lock"
  LOCK_BUILD_TARGET="$TARGET"
  if [[ "$FORCE" == true ]]; then
    lock_recover_build 1 || exit $?
  fi
  lock_acquire_build || exit $?
  DEPLOY_BUILD_LOCK_HELD=1

  # 1. bump version
  if [[ -n "$SEQ_FLAG" ]]; then
    log "[1/9] bump version $SEQ_FLAG"
    bash "$SCRIPT_DIR/bump-version.sh" $SEQ_FLAG 2>&1 | sed 's/^/    /'
  else
    log "[1/9] bump version (auto +1)"
    bash "$SCRIPT_DIR/bump-version.sh" 2>&1 | sed 's/^/    /'
  fi
  version=$(python3 -c "import json;d=json.load(open('version.json'));print(f\"{d['build_seq']}-{d['git_sha'][:8]}\")")
  # 陈旧产物防线（同 bc6e696b3）：`local x=$(...)` 声明即赋值会把命令替换
  # 的失败状态整个吞掉（bash 实证：该语境 set -e 不触发），空 version/seq
  # 会混进 release 目录名与后续身份校验。拆成声明+赋值并显式检查。
  local full_version seq_val
  full_version="v$(python3 -c "import json;print(json.load(open('version.json'))['version'])")" \
    || { err "读取 version.json 的 version 字段失败; refusing to continue"; exit 1; }
  seq_val=$(python3 -c "import json;print(json.load(open('version.json'))['build_seq'])") \
    || { err "读取 version.json 的 build_seq 字段失败; refusing to continue"; exit 1; }
  [[ -n "$full_version" && "$seq_val" =~ ^[0-9]+$ ]] || {
    err "version.json 身份字段不完整 (version='$full_version' build_seq='$seq_val'); refusing to continue"
    exit 1
  }
  ok "version=$full_version seq=$seq_val"

  # 2–3. 前端 + 后端串行构建（降低 2GB 主机峰值内存）
  log "[2/9] 前端 + 后端串行构建"
  local tmpbin="/tmp/__seamless_${TARGET}_binary"
  # ── 2026-12-16 P0-2：构建 build tags ────────────────────────────────
  # ★ 为什么需要：附件存储的 S3/MinIO 与 OSS 后端是 **build-tag gated**
  #   （domains/attachments/storage_backend_s3.go 的 `//go:build storage_s3`、
  #   storage_backend_oss.go 的 `//go:build storage_oss`）⇒ **不带 tag 的
  #   二进制里它们是 stub**（返回 "not available - build with -tags …"）
  #   ⇒ ⇒ 运维即使把 LLM_GATEWAY_STORAGE_TYPE 配成 s3，附件也只会静默
  #   退化到本地磁盘（cmd/gateway/attachment_storage_init.go 的 fallback）
  #   ⇒ ⇒ **多副本下附件仍然是节点私有的**。
  #   ⇒ 这是「P0-2 附件切共享后端」的前置：先让二进制**真的**带 S3 后端。
  #
  # ★ 默认值＝storage_s3,storage_oss（两者都是纯 Go 实现，无需 CGO 依赖）。
  #   可用 LLM_GATEWAY_BUILD_TAGS 覆盖；传空字符串可**显式**退回无 tag 构建
  #   （逃生舱：万一某个 tag 在某台构建宿主上编译不过）。
  local build_tags="${LLM_GATEWAY_BUILD_TAGS-storage_s3,storage_oss}"
  local build_tags_arg=()
  local build_tags_shell=""
  if [[ -n "$build_tags" ]]; then
    # ★ 字符集守卫：build_tags 会被拼进 shell 命令行 ⇒ 只允许
    #   字母数字、下划线、逗号、连字符 ⇒ 挡掉空格/引号/分号等
    #   可改变命令结构的字符（env 是外部输入 ⇒ 必须守卫）。
    if [[ ! "$build_tags" =~ ^[A-Za-z0-9_,-]+$ ]]; then
      err "LLM_GATEWAY_BUILD_TAGS 含非法字符（只允许字母数字/下划线/逗号/连字符）: ${build_tags}; refusing to continue"
      exit 1
    fi
    build_tags_arg=(-tags "$build_tags")
    build_tags_shell="-tags ${build_tags}"
    log "构建 build tags：${build_tags}"
  else
    warn "LLM_GATEWAY_BUILD_TAGS 为空 ⇒ 不带 storage tag 构建（S3/OSS 后端将是 stub）"
  fi
  # go build refuses to overwrite a path that already holds a non-object file
  # (e.g. a leftover stub script from a previously interrupted run). Drop any
  # stale artifact before invoking the toolchain so the build never trips the
  # "already exists and is not an object file" guard.
  rm -f "$tmpbin"
  # 2026-09-13 opt-in 预编译二进制入口（LLM_GATEWAY_PREBUILT_BINARY）：为
  # 既跑不了 CGO=0 本机构建（CGO-only 依赖 sqlite/onnxruntime）、也跑不了
  # --platform linux/amd64 容器回退的构建宿主准备（实证：Windows-on-ARM64
  # 上本地 kx-base 镜像为 arm64 架构，--platform 校验直接拒用且无远端可拉）。
  # 调用方在带外用等价工具链（zig cc x86_64-linux-musl 静态）产出 linux/amd64
  # 二进制。后续所有身份防线不变：bundle version.json git_sha 来自当前 HEAD、
  # SHA256SUMS、远端 dl_verify_release、部署后 vcs.revision 三方比对仍然生效。
  if [[ -n "${LLM_GATEWAY_PREBUILT_BINARY:-}" ]]; then
    if [[ ! -s "$LLM_GATEWAY_PREBUILT_BINARY" ]]; then
      err "LLM_GATEWAY_PREBUILT_BINARY=$LLM_GATEWAY_PREBUILT_BINARY 不存在或为空; refusing to continue"
      exit 1
    fi
    install -m 0755 "$LLM_GATEWAY_PREBUILT_BINARY" "$tmpbin"
    warn "使用带外预编译二进制（LLM_GATEWAY_PREBUILT_BINARY），跳过本机构建；身份校验照常执行"
  fi
  if [[ "$SKIP_FRONTEND" == "false" ]]; then
    # 包管理器由 scripts/lib/node-pm.sh 单点决策（pnpm 官方 / npm 并行支持）。
    # 过去硬编码 npm ci，与官方 pnpm 路径并存且两个 lockfile 无同步门。
    # shellcheck source=scripts/lib/node-pm.sh
    source "$(dirname "${BASH_SOURCE[0]}")/lib/node-pm.sh"
    # 2026-10-10：只在 node_modules 缺失时装依赖是错的。合并上游后
    # package.json / lockfile 新增依赖时旧 node_modules 目录仍在，装依赖的
    # 分支永远不进，构建直接 TS2307。实录：mobile 分支并入 main 后
    # AppAccountSheet.vue 引入了 qrcode，web-mobile 构建失败、
    # 「refusing to deploy without the mobile surface」，部署在构建阶段中止。
    # 判据改为「缺失 **或** manifest 比 node_modules 新」：既保住无变更时不
    # 重装的优化，又不会漏装新依赖。
    #
    # 2026-10-22：该判据已抽到 scripts/lib/node-pm.sh 的 pm_deps_stale
    # （单点真源）—— 211 的 docker 路径（deploy-seamless-docker.sh）用**同一个**
    # 函数判「要不要重装」。两条部署路径各自演化过一次「重装判据」的漂移风险，
    # 现在只剩一份实现。
    if pm_deps_stale web; then
      log "web 依赖缺失或过期，按 lockfile 安装"
      pm_install web
    fi
    pm_run build web 2>&1 | tail -5
    ok "web/dist 已生成"
    # 2026-10-04 统一入口轮：web-mobile（Hyper 移动前端）与 web 同链路构建。
    # 构建失败 die 而不是 warn —— 静默发布一个没有 /m 的版本等于把手机用户
    # 扔回 PC 页面（入口 302 与 /m 挂载一起消失）。
    if pm_deps_stale web-mobile; then
      log "web-mobile 依赖缺失或过期，按 lockfile 安装"
      pm_install web-mobile
    fi
    pm_run build web-mobile 2>&1 | tail -5 || { err "web-mobile 构建失败; refusing to deploy without the mobile surface"; exit 1; }
    ok "web-mobile/dist 已生成"
  else
    warn "跳过前端构建 (--no-frontend)：web 不取检出的 web/dist，上传后用线上 current 发布原样顶替"
  fi
  # 陈旧二进制三重防线（同 deploy-local.sh build_backend，bc6e696b3）：
  # 1) 构建前 rm -f 旧产物（见上）2) 显式检查 go build 退出码，失败立即
  # 终止 3) 产物非空校验。do_deploy 目前由顶层 case 直接调用、set -e 可
  # 兜底，但防线必须内建而不能依赖调用语境——一旦未来被包进 if/$( ) 赋值
  # 语境，函数内失败命令不再触发 set -e（2026-09-05 陈旧二进制事故根因）。
  # CGO 回退（同 deploy-local.sh build_backend，2026-09-07）：上游引入
  # CGO-only 依赖（mattn/go-sqlite3、yalue/onnxruntime_go，见 Dockerfile
  # 2026-09-05 的 CGO_ENABLED=1 注）后，纯静态 CGO=0 构建必然失败（"build
  # constraints exclude all Go files"）。macOS 宿主机没有 linux 交叉 C
  # 工具链，回退到 kx-base/golang:1.27.4-alpine-amd64 容器内 CGO 构建，
  # musl 产物可直接跑在 154 的 alpine 运行时上（LLM_GATEWAY_BUILD_IMAGE 可覆盖）。
  # 旧的 1.27 minor tag 在离线 + Apple Silicon 场景下需要平台特化镜像；
  # 2026-11-14 将当前默认升级为精确 Go 1.27.4，并由对应的离线归档和私有
  # registry tag 提供兜底。重新构建/保存：
  # ~/work/docker-base-images/scripts/build-kx-base-golang-1.27.4-alpine.sh
  # （预编译入口已就位时整段构建跳过——tmpbin 非空即表示带外产物就绪。）
  if [[ -s "$tmpbin" ]]; then
    : # prebuilt binary supplied via LLM_GATEWAY_PREBUILT_BINARY
  elif ! CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false "${build_tags_arg[@]}" -ldflags="-s -w" \
    -o "$tmpbin" ./cmd/gateway; then
    command -v docker >/dev/null 2>&1 || {
      err "CGO=0 构建失败且 docker 不可用，无法回退容器 CGO 构建; refusing to continue with stale binary"
      exit 1
    }
    local build_image="${LLM_GATEWAY_BUILD_IMAGE:-kx-base/golang:1.27.4-alpine-amd64}"
    # 镜像解析走共享 SSOT resolve_build_image（UNIFICATION-PLAN-2026-09-09 §3.3，
    # P1.1 抽离原内联三层块）：docker inspect(含 linux/amd64 平台校验) → 离线
    # tar 自动 load(~/work/{docker-base-images,docker-base-image}/lang-base) →
    # registry.itestu.cn pull → docker hub 兜底；返回 0 保证本地可 inspect 该镜像。
    if ! resolve_build_image "$build_image" "linux/amd64"; then
      err "CGO 回退需要镜像 $build_image; 本地/离线/registry/docker hub 均不可用; refusing to continue"
      exit 1
    fi
    # 2026-09-09：与 deploy-local.sh build_backend 同样加固——cgo_out
    # 用 $$ 后缀独占文件名，docker run 写到 .$$ 文件再原子 install
    # 到 $tmpbin；并发 deploy（远端 + 本地 deploy-local 同跑、或外部
    # 清理工具触碰 .build-local）不会让 cgo_out 在 docker run 完成到
    # install 之间被互踩，导致 install 报"No such file"但 stage_release
    # 没炸——最后在远端 dl_verify_release 撞上"no SHA256SUMS"。
    local cgo_out="$PROJECT_ROOT/.build-local/seamless-binary.$$"
    mkdir -p "$PROJECT_ROOT/.build-local/.gocache"
    log "CGO=0 构建失败，回退 $build_image 容器内 CGO 构建 (linux/amd64)"
    # --platform linux/amd64 必须显式：Apple Silicon 上默认拉 arm64 镜像，
    # 容器内 aarch64 gcc 构建GOARCH=amd64 目标报 "unrecognized command-line
    # option '-m64'"；amd64 模拟容器内的 x86_64 gcc 才能出 musl amd64 产物。
    # GOCACHE 挂到 .build-local/.gocache 跨次复用（模拟执行全量重编很慢）。
    # -extldflags -static 产出纯静态 musl 产物：154 是 CentOS 7 裸机
    # systemd（glibc 2.17，无 musl loader），动态链接 musl 二进制会 exec
    # 失败；静态产物与原 CGO=0 部署形态兼容（154 无 onnxruntime.so，
    # ML 路由懒加载失败仅降级，不影响启动）。
    (cd "$PROJECT_ROOT" && HOST_UID="$(id -u)" HOST_GID="$(id -g)" docker run --rm --platform linux/amd64 \
        -v "$PROJECT_ROOT":/src -w /src \
        -v "$PROJECT_ROOT/.build-local/.gocache":/tmp/go-build-cache \
        -e HOST_UID -e HOST_GID \
        -e CGO_ENABLED=1 -e GOOS=linux -e GOARCH=amd64 \
        -e GOCACHE=/tmp/go-build-cache -e GOPATH=/tmp/go-path \
        -e BUILD_TAGS=\"$build_tags_shell\" \
        "$build_image" \
        sh -c 'apk add --no-cache gcc musl-dev >/dev/null && go build -trimpath -buildvcs=false $BUILD_TAGS -ldflags="-s -w -extldflags -static" -o /src/.build-local/seamless-binary.'"$$"' ./cmd/gateway && chown "$HOST_UID:$HOST_GID" /src/.build-local/seamless-binary.'"$$") \
      || { err "backend CGO container build failed (GOOS=linux GOARCH=amd64); refusing to continue with stale binary"; exit 1; }
    if [[ ! -s "$cgo_out" ]]; then
      err "CGO container build produced no output at $cgo_out (docker run returned 0 but file is missing or empty)"
      rm -f "$cgo_out"
      exit 1
    fi
    if ! install -m 0755 "$cgo_out" "$tmpbin"; then
      err "failed to install $cgo_out -> $tmpbin"
      rm -f "$cgo_out"
      exit 1
    fi
    rm -f "$cgo_out"
  fi
  [[ -s "$tmpbin" ]] || { err "backend build produced no output at $tmpbin"; exit 1; }
  ok "编译完成 ($(du -h "$tmpbin" | cut -f1))"

  # 4. stage bundle (本地)
  log "[4/9] stage release bundle"
  bundle_dir="/tmp/seamless-release-${TARGET}-${seq_val}"
  rm -rf "$bundle_dir"; mkdir -p "$bundle_dir/web"
  if ! HOST_STAGE_TARGET="$TARGET" HOST_STAGE_VERSION="$version" \
    host_stage_release "$bundle_dir" "$tmpbin" "web/dist" 2>&1 | sed 's/^/    /'; then
    err "stage release bundle 失败"
    exit 1
  fi
  # 2026-10-04 统一入口轮：web-mobile 直装 bundle/web-mobile/（dist 内容平铺，
  # 与 web/ 同形；远端 cwd 探测第二候选命中）。host_stage_release 在共享
  # deploy-lib（多项目共用）不动，staging 在本仓补腿。SHA256SUMS 与 web 一样
  # 不覆盖 web-mobile（manifest 只保二进制/version/configs 的身份校验）。
  # 空目录兜底：docker/local 的 COPY 与远端软链形态稳定，缺构建时网关侧
  # NewMobileStaticHandler 返回 nil（/m 与入口分流静默不注册）。
  stage_mobile_surface "$bundle_dir" || exit 1
  ok "bundle: $bundle_dir"
  local expected_release_version expected_release_seq expected_release_sha expected_release_date
  read -r expected_release_version expected_release_seq expected_release_sha expected_release_date < <(
    python3 -c 'import json, sys; d=json.load(open(sys.argv[1])); print(d["version"], d["build_seq"], d["git_sha"], d["build_date"])' "$bundle_dir/version.json"
  )
  [[ -n "$expected_release_version" && -n "$expected_release_seq" && -n "$expected_release_sha" && -n "$expected_release_date" ]] || {
    err "staged bundle version.json 不完整，拒绝部署"
    exit 1
  }
  ok "staged identity: ${expected_release_version} (seq=${expected_release_seq} sha=${expected_release_sha})"
  lock_release_build
  DEPLOY_BUILD_LOCK_HELD=0
  ok "共享构建锁已释放"

  # 5. upload
  log "[5/9] upload → $TARGET"
  upload_release "$bundle_dir" "$version" || { err "上传失败，中止"; exit 1; }

  # 5.5 --no-frontend carry-forward（2026-09-22 总览页陈旧事故根修）：
  # 跳过前端构建时，staged bundle 的 web/ 来自检出的 web/dist——检出 dist
  # 可能长期未重建（245 检出 dist 停在 V3.2 之前的构建，连续 --no-frontend
  # 部署把线上前端整体回退了一个多月，总览页丢失「按处理队列」）。
  # 正确语义：--no-frontend = "二进制更新，web 沿用线上"。SHA256SUMS 只覆盖
  # 二进制/version/VERSION/configs、不覆盖 web，远端原样顶替安全。首次部署
  # （无 current）时保留 staged web 并显式 warn。
  if [[ "$SKIP_FRONTEND" == "true" ]]; then
    if carry_forward_web_remote "$version"; then
      ok "--no-frontend: web 已沿用线上 current 发布"
    else
      warn "--no-frontend: 线上无可用 current web，保留检出 staged web（可能陈旧）"
    fi
  fi

  normalize_release_web_permissions "$version" || { err "发布目录网页权限校验失败，中止"; exit 1; }

  # 6. verify (远端 sha256)
  log "[6/9] verify bundle (sha256)"
  HOST_STAGE_TARGET="$TARGET" host_verify_bundle "$SSH_CMD" "$REMOTE_ROOT/releases/$version" \
    && ok "校验通过" || { err "校验失败，中止 (bundle 保留在 releases/$version/)"; exit 1; }

  # 6.5 切换前 DB 迁移 + changelog（缩短 restart 后 EnsureSchema 等待）
  log "[6.5/9] 切换前 pending 迁移 + db-changelog"
  deploy_apply_pending_migrations "$SSH_CMD" "$(_env_file_for_target)" "$TARGET" "$seq_val" "$(git rev-parse --short HEAD)" \
    || { err "DB 迁移失败，中止（未切换符号链接）"; exit 1; }

  # 7. adopt 检测
  log "[7/9] adopt 检测"
  if ! $SSH_CMD "test -L '$REMOTE_ROOT/current'" 2>/dev/null; then
    warn "current 符号链接不存在 → 执行 adopt"
    do_adopt || { err "adopt 失败，中止"; exit 1; }
  else
    ok "已采用 releases/ 布局"
  fi

  # 8. candidate warm-up + atomic Nginx handoff
  local switch_start_ns switch_end_ns switch_elapsed_ms active_port candidate_port upstream_fragment candidate_unit candidate_binary
  local candidate_service active_service old_version
  local baseline_active_port baseline_active_slot current_active_port current_active_slot
  active_port=$(target_field "$TARGET" active_port)
  candidate_port="$active_port"
  candidate_service="$SERVICE_NAME"
  active_service="$SERVICE_NAME"
  old_version=$(remote_ssh "readlink '$REMOTE_ROOT/current' 2>/dev/null | xargs basename" 2>/dev/null || true)
  if [[ "$LEGACY_RESTART" == true ]]; then
    log "[8/9] legacy stop/start emergency path"
    # 2026-10-26（245 seq 2823 现场实证的断链修复）：蓝绿迁移过的目标上，
    # 契约 service_name 是蓝绿前的弃用遗留 unit（245 = llmgo-245.service，
    # 且已被 mask）—— stop 它是 no-op 或直接报错；且 canary 的 ExecStart 跑
    # slots/%i/gateway，host_atomic_switch 翻的 current/顶层软链 canary
    # 根本不读 ⇒ 旧形态即便 restart 成功，起的也是旧 binary。
    # ⇒ 实况 unit 必须解析：ps 归属（detect_active_side）>
    #   run/active-service 记录 > 契约 service_name（逐级 warn）；
    #   canary 形态走 slots/<port> 重指 + restart 实况 unit
    #   （= 2026-10-24 2823 受控手动交换的等价自动化）。
    if ! detect_active_side; then
      err "legacy: 无法解析 ${TARGET} 实况服务端口/unit；拒绝盲切，中止（旧实例未受影响）"
      exit 1
    fi
    local legacy_unit="${DETECTED_ACTIVE_UNIT:-}" legacy_port="${DETECTED_ACTIVE_PORT:-}"
    if [[ -z "$legacy_unit" || "$legacy_unit" == "unknown" ]]; then
      legacy_unit=$(remote_ssh "cat '$REMOTE_ROOT/run/active-service' 2>/dev/null" 2>/dev/null | tr -d '[:space:]' || true)
      legacy_port=$(remote_ssh "cat '$REMOTE_ROOT/run/active-port' 2>/dev/null" 2>/dev/null | tr -d '[:space:]' || true)
      [[ -n "$legacy_unit" ]] && warn "legacy: ps 归属未解析出 unit，回落 run/active-service 记录: ${legacy_unit}:${legacy_port:-?}"
    fi
    if [[ -z "$legacy_unit" || "$legacy_unit" == "unknown" ]]; then
      legacy_unit=$(target_field "$TARGET" service_name)
      legacy_port=$(target_field "$TARGET" active_port)
      warn "legacy: 实况与记录均未解析出 unit，回退契约 service_name=${legacy_unit}（旧行为）"
    fi
    local canary_prefix
    canary_prefix=$(target_field "$TARGET" candidate_unit 2>/dev/null || true)
    # ★ 必须用参数展开剥后缀，不能用 sed：macOS BSD sed 对
    #   s/@\.service$//@ 报 bad flag（2026-10-26 部署现场实测），
    #   解析成空会让 canary 判定静默走错分支（回退 host_atomic_switch）。
    canary_prefix="${canary_prefix%@.service}"
    # ★★ 输入校验（2026-10-26 审计新增）：legacy_unit / legacy_port 来自
    #   远端文件（run/active-service / run/active-port）或 ps 输出，
    #   ★ 它们会被**原样拼进** `systemctl restart '<unit>'` 与 `ln -sfn ... '<path>'`
    #   ⇒ 一旦远端文件被写坏（多一个空格、引号、换行），拼出来的命令就**变形**
    #   ⇒ ⇒ 变形后的 systemctl 可能作用在**别的 unit** 上。
    #   ⇒ 端口：只允许 1~5 位数字；unit：只允许 systemd unit 名允许的字符集
    #     （字母数字与 . _ @ -），且必须以 .service 结尾。
    #   ⇒ ★ 不合规 ⇒ **拒绝盲切**（与本轮「检测失败拒绝盲切」的承诺一致）。
    if ! [[ "$legacy_port" =~ ^[0-9]{1,5}$ ]]; then
      err "legacy: 实况端口「${legacy_port}」不合法（只允许 1~5 位数字）⇒ 拒绝盲切，中止（旧实例未受影响）"
      exit 1
    fi
    if ! [[ "$legacy_unit" =~ ^[A-Za-z0-9_.@-]{1,64}\.service$ ]]; then
      err "legacy: 实况 unit「${legacy_unit}」不合法（只允许字母数字与 . _ @ -，且须以 .service 结尾）⇒ 拒绝盲切，中止（旧实例未受影响）"
      exit 1
    fi
    if [[ -n "$canary_prefix" && "$legacy_unit" == "${canary_prefix}"*".service" ]]; then
      # ★★ canary 形态的 slot 目录**必须由 unit 的实例名（%i）推导**，不能由端口推。
      #   事实：canary unit 的 ExecStart 是
      #     /opt/llm-gateway-go/slots/%i/gateway
      #   ⇒ slot 的键是 **systemd 实例名**（%i），而 %i 与**监听端口**是**两个不同的来源**
      #   （llmgo-245-canary@2823.service ⇒ %i=2823，而端口是 8781/8782）。
      #   ★ 原实现用 `slots/$legacy_port` ⇒ ★★ **重指的是一个 nobody 读的目录**
      #   ⇒⇒ restart 起来的仍是旧 binary ⇒ **静默 no-op 部署**
      #   ⇒⇒ 而提交说明写的是「canary 形态走 slots/<port> 重指」⇒ 承诺与实现不符。
      # ⇒ 修法：从 unit 名剥出 %i（`prefix@<instance>.service` ⇒ `<instance>`），
      #   并**校验它与实况监听端口一致**（不一致 ⇒ 拒绝盲切）。
      local legacy_instance="${legacy_unit#*@}"
      legacy_instance="${legacy_instance%.service}"
      if ! [[ "$legacy_instance" =~ ^[0-9]{1,5}$ ]]; then
        err "legacy: canary unit「${legacy_unit}」的实例名「${legacy_instance}」不是端口形态 ⇒ 拒绝盲切，中止（旧实例未受影响）"
        exit 1
      fi
      if [[ "$legacy_instance" != "$legacy_port" ]]; then
        err "legacy: canary 实例名（${legacy_instance}）与实况监听端口（${legacy_port}）不一致 ⇒ slot 键无法确定 ⇒ 拒绝盲切，中止（旧实例未受影响）"
        exit 1
      fi
      local legacy_slot="$REMOTE_ROOT/slots/$legacy_instance"
      local legacy_prev_release
      legacy_prev_release=$(remote_ssh "readlink '$legacy_slot' 2>/dev/null | xargs basename" 2>/dev/null || true)
      log "    legacy: canary 形态 —— ${legacy_slot} 重指 releases/${version} 后 restart ${legacy_unit}（原 release: ${legacy_prev_release:-<无>}）"
      # ★ 两个 ln 分开做、分开报错（2026-10-26 审计新增）：
      #   原实现把 slot 重指与 web-mobile 重指放在**同一条** `set -e` 命令里
      #   ⇒ web-mobile 那步失败时，外层收到的也是「槽重指失败」
      #   ⇒★ **报错与事实相反**（槽**已经**被重指了），且旧 release 并未「保持服务」。
      if ! remote_ssh "ln -sfn '$REMOTE_ROOT/releases/$version' '$legacy_slot'"; then
        err "legacy: ${legacy_slot} 重指失败；旧 release（${legacy_prev_release:-<无>}）保持服务"
        exit 1
      fi
      if ! remote_ssh "if [ -d '$REMOTE_ROOT/releases/$version/web-mobile' ]; then ln -sfn '$REMOTE_ROOT/releases/$version/web-mobile' '$REMOTE_ROOT/web-mobile'; fi"; then
        err "legacy: web-mobile 软链重指失败 —— ★ **槽已重指到 ${version}**（不是「保持服务」）⇒ 需回滚"
        err "legacy: 回滚命令: ln -sfn '$REMOTE_ROOT/releases/${legacy_prev_release}' '$legacy_slot' && systemctl restart '$legacy_unit'"
        exit 1
      fi
      if ! remote_ssh "systemctl restart '$legacy_unit'"; then
        err "legacy: restart ${legacy_unit} 失败 —— slot 已重指但进程未起"
        if [[ -n "$legacy_prev_release" ]]; then
          err "legacy: 回滚命令（可直接粘贴）: ln -sfn '$REMOTE_ROOT/releases/$legacy_prev_release' '$legacy_slot' && systemctl restart '$legacy_unit'"
        else
          err "legacy: ★ 原 release 未解析出来（readlink 无输出）⇒ 无法给出可执行的回滚命令 ⇒ 请人工确认 $legacy_slot 当前指向"
        fi
        exit 1
      fi
      # ★★★ 2026-10-26 审计新增（P1）：legacy 路径此前**完全没有**验证 ——
      #   [9/9] 探针与 host_mark_verified 都在蓝绿 else 分支里
      #   ⇒ ⇒ legacy 重启了一个起不来的 binary，脚本照样打印「✅ 部署完成」
      #   ⇒ ⇒ 且 release 从未被标记 verified ⇒ 回滚选目标时它是「不可信版本」。
      # ⇒⇒ 补上**最小必要**的验证：/healthz 探活 + 运行中版本身份核对。
      #   ⇒ ★ 用实况 unit/端口（legacy_port / legacy_unit），不是契约值。
      local legacy_health_url="http://127.0.0.1:${legacy_port}/healthz"
      log "    legacy: 探活 ${legacy_health_url}（timeout=120s）"
      if ! remote_probe "$legacy_health_url" 120 >/dev/null 2>&1; then
        err "legacy: ${legacy_unit} 重启后 ${legacy_health_url} 未就绪 ⇒ **不标记 verified** ⇒ 部署判定为失败"
        if [[ -n "$legacy_prev_release" ]]; then
          err "legacy: 回滚命令（可直接粘贴）: ln -sfn '$REMOTE_ROOT/releases/$legacy_prev_release' '$legacy_slot' && systemctl restart '$legacy_unit'"
        else
          err "legacy: ★ 原 release 未解析出来 ⇒ 无法给出可执行的回滚命令 ⇒ 请人工确认 $legacy_slot 当前指向"
        fi
        exit 1
      fi
      ok "    legacy: /healthz OK"
      # 运行中版本身份核对（与蓝绿路径同形）：确认起的确实是本次部署的版本。
      if ! _verify_running_release "$version"; then
        err "legacy: 运行中的 release 与目标版本 ${version} 不一致 ⇒ **不标记 verified**"
        if [[ -n "$legacy_prev_release" ]]; then
          err "legacy: 回滚命令（可直接粘贴）: ln -sfn '$REMOTE_ROOT/releases/$legacy_prev_release' '$legacy_slot' && systemctl restart '$legacy_unit'"
        fi
        exit 1
      fi
      ok "    legacy: 运行中 release 身份核对通过（${version}）"
      # ★★★ 2026-10-27 245 现场实证（seq 2873 部署轮）：canary 形态的 legacy
      #   路径此前只翻 slots/%i ⇒ `current`/web 顶层软链留在旧 release 上 ⇒
      #   nginx 的 SPA 根 (current/web) 与运行版本脱钩 —— 旧 release 一旦被
      #   prune 删除，SPA 全站 500（/?login=1），而 healthz 全绿、部署报成功。
      #   （10-26 seq 2860 legacy 部署后 current 仍指 2823，2823 被删即现场。）
      #   ⇒ 与蓝绿路径对齐：验证通过后翻 current/顶层软链，再跑
      #   verify_public_web 同一道门（蓝绿 [9.x] 已有，legacy 路径此前没有）。
      log "    legacy: 翻 current/顶层软链 → releases/${version}（nginx SPA 根跟随）"
      if ! remote_ssh "set -e; ln -sfn '$REMOTE_ROOT/releases/$version' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'"; then
        err "legacy: current/顶层软链翻转失败 —— slot 已指 ${version} 且在服务，但 nginx SPA 根仍指旧 release ⇒ 需人工对齐软链"
        exit 1
      fi
      if ! verify_public_web; then
        err "legacy: SPA 经 nginx 不可用（current/web 悬空或入口资源缺失）⇒ **不标记 verified** ⇒ 部署判定为失败"
        if [[ -n "$legacy_prev_release" ]]; then
          err "legacy: 回滚命令（可直接粘贴）: ln -sfn '$REMOTE_ROOT/releases/$legacy_prev_release' '$legacy_slot'; ln -sfn '$REMOTE_ROOT/releases/$legacy_prev_release' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'; systemctl restart '$legacy_unit'"
        fi
        exit 1
      fi
      ok "    legacy: SPA 经 nginx 验证通过 (verify_public_web)"
      # ★★★ 补上 host_mark_verified：蓝绿路径在 [9/9] 里会调它，legacy 路径此前**从不调**
      #   ⇒ ⇒ 部署成功的 release 仍标着 verified:false ⇒ 回滚选目标时它是「不可信版本」
      #   ⇒ ⇒ 即「部署成功了，但下一个部署不敢回滚到它」⇒ **闭环缺最后一环**。
      if ! host_mark_verified "$SSH_CMD" "$TARGET" "$version" 2>&1 | sed 's/^/    /'; then
        err "legacy: host_mark_verified 失败（release ${version} 未被标记 verified）⇒ 部署判定为失败"
        exit 1
      fi
      ok "    legacy: release ${version} 已标记 verified"
    else
      host_atomic_switch "$SSH_CMD" "$TARGET" "$version" 2>&1 | sed 's/^/    /'
      # ★ 同一条「验证 + 标记 verified」的要求也适用于 legacy host 形态
      #   （上面的 canary 分支已有；这里补齐 else 分支 ⇒ 两条路径口径一致）。
      local legacy_host_health_url="http://127.0.0.1:${legacy_port:-$(target_field "$TARGET" active_port)}/healthz"
      log "    legacy: 探活 ${legacy_host_health_url}（timeout=120s）"
      if ! remote_probe "$legacy_host_health_url" 120 >/dev/null 2>&1; then
        err "legacy: ${legacy_unit} 重启后 ${legacy_host_health_url} 未就绪 ⇒ **不标记 verified** ⇒ 部署判定为失败"
        exit 1
      fi
      ok "    legacy: /healthz OK"
      if ! _verify_running_release "$version"; then
        err "legacy: 运行中的 release 与目标版本 ${version} 不一致 ⇒ **不标记 verified**"
        exit 1
      fi
      ok "    legacy: 运行中 release 身份核对通过（${version}）"
      # ★ 2026-10-27（同 seq 2873 轮）：host_atomic_switch 已翻 current/顶层软链，
      #   但此前同样没有 SPA 门 ⇒ 与 canary 分支补齐同一道 verify_public_web。
      if ! verify_public_web; then
        err "legacy: SPA 经 nginx 不可用（current/web 悬空或入口资源缺失）⇒ **不标记 verified** ⇒ 部署判定为失败"
        exit 1
      fi
      ok "    legacy: SPA 经 nginx 验证通过 (verify_public_web)"
      if ! host_mark_verified "$SSH_CMD" "$TARGET" "$version" 2>&1 | sed 's/^/    /'; then
        err "legacy: host_mark_verified 失败（release ${version} 未被标记 verified）⇒ 部署判定为失败"
        exit 1
      fi
      ok "    legacy: release ${version} 已标记 verified"
    fi
    local switch_elapsed=0
    warn "legacy-restart used; 2-second blue-green SLO is not applicable"
  else
  log "[8/9] 候选预热 + Nginx 原子切流"
  upstream_fragment=$(target_field "$TARGET" upstream_fragment)
  candidate_unit=$(target_field "$TARGET" candidate_unit)
  # 2026-09-19（部署工单）：active 端口以目标机实测监听为准（detect_active_side），
  # run/active-port / run/active-service 文件只在实测拿不到 unit 时兜底。
  # 候选端口严格 = 契约对 {8781, 8782} 中 active 的另一侧，绝不偏离。
  detect_active_side || { err "无法确定 ${TARGET} 当前运行的网关端口，中止（旧实例未受影响）"; exit 1; }
  active_port="$DETECTED_ACTIVE_PORT"
  if [[ "$active_port" == "$(target_field "$TARGET" active_port)" ]]; then
    candidate_port=$(target_field "$TARGET" candidate_port)
  else
    candidate_port=$(target_field "$TARGET" active_port)
  fi
  candidate_service="${candidate_unit%@.service}@${candidate_port}.service"
  # active unit：实测 ps 归属 > 按端口推导 > run/active-service 记录。
  # 端口推导规则：主 unit 的监听端口钉在 env 里 = 契约 active_port(8781)；
  # 契约对的另一个端口(8782)上只可能是 canary@<port>。陈旧的 run/active-service
  # 记录排在最后，只在推导也拿不准时兜底。
  active_service="$DETECTED_ACTIVE_UNIT"
  local recorded_service
  recorded_service=$(remote_ssh "cat '$REMOTE_ROOT/run/active-service' 2>/dev/null" 2>/dev/null || true)
  if [[ -z "$active_service" || "$active_service" == "unknown" ]]; then
    # 2026-10-01（245 build_seq 2373 部署失败现场订正）：蓝绿契约下**不能**
    # 回落到 $SERVICE_NAME。契约端口对 {active_port, candidate_port} 由
    # canary 模板 unit 持有，$SERVICE_NAME 是蓝绿改造前的遗留单 unit
    #（deploy-245 契约注释明写「弃用遗留 unit，勿使用」）。
    #
    # 实测事故：drain/预热窗口内两端口瞬时都无监听 → detect_active_side 走
    # 「按 fresh 主机处理」分支 → ps 归属解析为空 → 旧代码把 active 端口
    # 推导成 llmgo-245.service 并真的启动它，回滚后留下错乱拓扑：
    # 弃用 unit 监听 8781、canary@8781 failed、canary@8782 active 但无监听
    # （僵尸）、run/active-port 记 8782 与实际 8781 不符。
    #
    # 只在「有 canary 模板」时改用 canary@<active_port>；无蓝绿契约的目标
    # 仍走 $SERVICE_NAME 旧路径，不改变其行为。
    if [[ -n "$candidate_unit" ]]; then
      active_service="${candidate_unit%@.service}@${active_port}.service"
    elif [[ "$active_port" == "$(target_field "$TARGET" active_port)" ]]; then
      active_service="$SERVICE_NAME"
    else
      active_service="${candidate_unit%@.service}@${active_port}.service"
    fi
    [[ -n "$recorded_service" && "$recorded_service" == "$active_service" ]] || \
      warn "active unit 无法从监听进程归属解析，按端口推导为 ${active_service}（run/active-service 记录: '${recorded_service:-<无>}'）"
  fi
  # 实测结果与 run/ 落笔不一致时（上次部署未收尾/带外操作），以实测为准回写，
  # 后续 drift 复核基线就是真实状态而不是陈旧文件。
  local recorded_port
  recorded_port=$(remote_ssh "cat '$REMOTE_ROOT/run/active-port' 2>/dev/null" 2>/dev/null | tr -d '[:space:]' || true)
  if [[ "$recorded_port" != "$active_port" ]]; then
    warn "run/active-port 记录 '${recorded_port:-<无>}' 与实测监听 ${active_port} 不一致，已按实测回写"
    remote_ssh "printf '%s\\n' '$active_port' > '$REMOTE_ROOT/run/active-port'" || true
  fi
  if [[ "$recorded_service" != "$active_service" ]]; then
    warn "run/active-service 记录 '${recorded_service:-<无>}' 与实测 ${active_service} 不一致，已按实测回写"
    remote_ssh "printf '%s\\n' '$active_service' > '$REMOTE_ROOT/run/active-service'" || true
  fi
  if [[ -n "$DETECTED_STALE_PORT" ]]; then
    local stale_service="${candidate_unit%@.service}@${DETECTED_STALE_PORT}.service"
    warn "清理残留监听 ${DETECTED_STALE_PORT}（stop ${stale_service}）"
    remote_ssh "systemctl stop '$stale_service' >/dev/null 2>&1 || true" || true
  fi
  # 2026-09-18（并发部署竞争排查）：带外变更漂移基线。锁只对"走本脚本的
  # 部署"互斥，锁不住手工 slots/run 改写（2026-09-18 事故 06:14/06:19 两次
  # 实测：手工 slot 与正规部署互相覆盖）。这里在预热前记下 active 侧状态，
  # 切流的破坏性动作（candidate stop + symlink 改写）前复核一次——窗口内
  # 出现带外变更就 fail-closed，让操作者重跑而不是叠出未知状态。
  baseline_active_port="$active_port"
  baseline_active_slot=$(remote_ssh "readlink '$REMOTE_ROOT/slots/$active_port' 2>/dev/null" 2>/dev/null || true)
  # 2026-08-31: env 245 has historically been deployed via the legacy stop/start
  # path, so the canary unit and active-upstream.conf fragment were never
  # installed on it. The first seamless run on a fresh / never-installed target
  # therefore failed closed at this gate. We now attempt a one-shot self-install
  # via scripts/install-blue-green-assets.sh when both assets are missing; if
  # only one is present we still refuse (partial install = operator judgment).
  if ! remote_ssh "test -f '$(target_field "$TARGET" candidate_unit_file)' && test -f '$upstream_fragment'"; then
    if remote_ssh "test -f '$(target_field "$TARGET" candidate_unit_file)' || test -f '$upstream_fragment'"; then
      err "目标蓝绿资产部分缺失（unit 或 fragment 仅有一个存在），拒绝切换以免误修；如需应急请显式使用 --legacy-restart"
      exit 1
    fi
    warn "目标未安装蓝绿候选 unit 与 upstream fragment，自动调用 install-blue-green-assets.sh 初始化"
    if [[ ! -x "$SCRIPT_DIR/install-blue-green-assets.sh" ]]; then
      err "缺少 scripts/install-blue-green-assets.sh，无法自愈；如需应急请显式使用 --legacy-restart"
      exit 1
    fi
    # The installer MUST run on the target so that `install /etc/systemd/system`
    # writes to the remote host, not the orchestrator; it is idempotent and
    # file-only (see run_blue_green_assets_install).
    if ! run_blue_green_assets_install; then
      err "install-blue-green-assets.sh 在目标机上失败，请检查目标 nginx / systemd 状态；如需应急请显式使用 --legacy-restart"
      exit 1
    fi
    if ! remote_ssh "test -f '$(target_field "$TARGET" candidate_unit_file)' && test -f '$upstream_fragment'"; then
      err "自愈后蓝绿资产仍未就位；如需应急请显式使用 --legacy-restart"
      exit 1
    fi
    ok "    [self-heal] 蓝绿资产已就位，继续蓝绿切流"
  else
    # 2026-08-31: the canary unit is a deployer-owned contract, but the gate
    # above only checked EXISTENCE. The original 245 unit pinned its listen
    # port in canary.env (frozen at install time), which made every second
    # blue-green deploy die on a port bind conflict; the fixed unit carries
    # the port on ExecStart (%i). Without a drift check the broken unit
    # installed by an earlier deploy would stay frozen forever. Re-install
    # whenever the installed unit differs from the repo contract — the
    # installer backs up the unit it replaces, and running instances are
    # untouched until their next start.
    local canonical_unit_file installed_unit_body
    canonical_unit_file="$SCRIPT_DIR/../deploy/$(target_field "$TARGET" candidate_unit)"
    installed_unit_body=$(remote_ssh "cat '$(target_field "$TARGET" candidate_unit_file)'" 2>/dev/null || true)
    if [[ -f "$canonical_unit_file" && "$installed_unit_body" != "$(cat "$canonical_unit_file")" ]]; then
      warn "目标 canary unit 与仓库契约不一致（端口契约等修复），重新安装（旧 unit 自动备份）"
      if ! run_blue_green_assets_install; then
        err "canary unit 漂移修复失败，请检查目标 nginx / systemd 状态；如需应急请显式使用 --legacy-restart"
        exit 1
      fi
      installed_unit_body=$(remote_ssh "cat '$(target_field "$TARGET" candidate_unit_file)'" 2>/dev/null || true)
      if [[ "$installed_unit_body" != "$(cat "$canonical_unit_file")" ]]; then
        err "重装后 canary unit 仍与仓库契约不一致；如需应急请显式使用 --legacy-restart"
        exit 1
      fi
      ok "    [drift-repair] canary unit 已同步为仓库契约"
    fi
  fi
  # （2026-09-19 起 active_service 由 detect_active_side 实测解析并回写
  #  run/active-service；这里不再从文件读回，避免陈旧记录覆盖实测归属。）
  # 2026-09-18（并发部署竞争排查）：切流前带外漂移复核（与上方基线配对）。
  current_active_port=$(remote_ssh "cat '$REMOTE_ROOT/run/active-port' 2>/dev/null" 2>/dev/null || true)
  current_active_port=${current_active_port:-$(target_field "$TARGET" active_port)}
  current_active_slot=$(remote_ssh "readlink '$REMOTE_ROOT/slots/$current_active_port' 2>/dev/null" 2>/dev/null || true)
  if [[ "$current_active_port" != "$baseline_active_port" || "$current_active_slot" != "$baseline_active_slot" ]]; then
    err "切流前检测到带外变更：active-port ${baseline_active_port}→${current_active_port}, slots/${baseline_active_port} → ${baseline_active_slot:-<none>} 变为 ${current_active_slot:-<none>}。并发部署或手工操作正在进行，拒绝切换以免互相覆盖；确认环境稳定后重跑部署。"
    exit 1
  fi
  old_version=$(remote_ssh "readlink '$REMOTE_ROOT/current' 2>/dev/null | xargs basename" 2>/dev/null || true)
  switch_start_ns=$(zd_now_ns)
  # The canary unit executes its slot directly. Pre-warming therefore never
  # mutates current, which remains the identity of the serving instance until
  # Nginx has accepted the candidate. web-mobile is the one exception: the
  # gateway resolves the mobile dist at process start (cwd-relative probe,
  # cmd/gateway/mobile_static.go), so on the FIRST mobile-carrying deploy the
  # top-level symlink does not exist yet when the candidate boots and the /m
  # mount silently stays unconfigured until a manual restart. Pre-bind it to
  # the candidate release; the switch and every rollback path re-point it at
  # current/web-mobile, and a dangling target just probes nil (pre-mobile
  # behavior), so this is safe to do before the candidate proves itself.
  remote_ssh "set -e; mkdir -p '$REMOTE_ROOT/run' '$REMOTE_ROOT/slots'; systemctl stop '$candidate_service' >/dev/null 2>&1 || true; deadline=\$((\$(date +%s)+45)); while systemctl is-active --quiet '$candidate_service'; do if [ \"\$(date +%s)\" -ge \"\$deadline\" ]; then echo 'candidate stop timed out after 45s' >&2; systemctl status '$candidate_service' --no-pager >&2 || true; journalctl -u '$candidate_service' -n 30 --no-pager >&2 || true; exit 1; fi; sleep 1; done; if ss -ltn | grep -q ':${candidate_port} '; then echo 'candidate port remains occupied after stop' >&2; ss -ltnp | grep ':${candidate_port} ' >&2 || true; exit 1; fi; ln -sfn '$REMOTE_ROOT/releases/$version' '$REMOTE_ROOT/slots/$candidate_port'; if [ -d '$REMOTE_ROOT/releases/$version/web-mobile' ]; then ln -sfn '$REMOTE_ROOT/releases/$version/web-mobile' '$REMOTE_ROOT/web-mobile'; fi; printf '%s\n' '$candidate_port' > '$REMOTE_ROOT/run/candidate-port'; printf '%s\n' '$candidate_service' > '$REMOTE_ROOT/run/candidate-service'; systemctl daemon-reload"
  if ! remote_ssh "systemctl start '$candidate_service'"; then
    # §R43/L7: 预绑的顶层 web-mobile 还指着这个失败的 release。正在服务的
    # 旧实例按请求穿过顶层软链读文件（WorkingDirectory=REMOTE_ROOT + 相对
    # 路径解析），失败 release 后续被清理时它会变悬空——把软链还给 current，
    # 与 :523 的回滚语义一致（目标不存在则悬空＝探测 nil，等同无移动端）。
    remote_ssh "if [ -d '$REMOTE_ROOT/current/web-mobile' ]; then ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; fi" || true
    err "候选实例启动失败，旧实例保持服务"
    exit 1
  fi
  if ! remote_ssh "systemctl is-active --quiet '$candidate_service'"; then
    zd_stop_candidate "$SSH_CMD" "$candidate_service"
    remote_ssh "if [ -d '$REMOTE_ROOT/current/web-mobile' ]; then ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; fi" || true
    err "候选 unit 未保持 active，旧实例继续服务"
    exit 1
  fi

  local candidate_health_url="http://127.0.0.1:${candidate_port}/healthz"
  local candidate_ready_url="http://127.0.0.1:${candidate_port}/readyz"
  local candidate_version_url="http://127.0.0.1:${candidate_port}/version"
  # 2026-08-31: probe failures previously collapsed into a single
  # "候选实例未通过 healthz/readyz" message with no per-probe diagnostics. Each
  # candidate can fail for a different reason (process not bound yet vs DB/Redis
  # not ready vs wrong binary on disk), and operators wasted an SSH round trip
  # to read journalctl to disambiguate. We now run each probe under its own
  # deadline, capture curl's exit code and HTTP body (when reachable), and print
  # the exact failure before stopping the candidate.
  #
  # 2026-08-31: default bumped 30 -> 60s. On env 154 a fresh candidate takes
  # 35-40s to bind its listener while it walks schema ensures for 8+
  # feature areas (_request_logs, quality_fix_mode, provider/credential
  # soft-delete, applications, fp_slot_limit, concurrency_mode,
  # credential_governor_revision, routing recent_success_rate,
  # unavailable_recover_at). With the prior 30s default the candidate
  # got killed mid-schema-ensure, /healthz never came up, and the
  # deploy aborted with a confusing "Connection refused". 60s still
  # leaves enough headroom for cold-start migrations while bounding
  # blast radius if the candidate truly is broken.
  # 2026-09-19: 60 -> 180s. Sticky-LB (9179d678c) + taskprofile audit hook
  # add a fresh candidate ensure chain of routing_overrides_audit (table +
  # 3 indexes + trigger), passive_probe_state (table + 1 index + 3
  # model_probe_state columns), probe state function fixes, plus two
  # promote-function repairs (dashboard_access_events, session_bodies).
  # On shared 252 PG that chain plus the existing backfills routinely
  # exceeds 60s, so the canary is still walking schema ensure when the
  # probe deadline fires and we see the misleading "Connection refused".
  # 180s covers worst-case cold start for this release without inflating
  # blast radius if the candidate really is broken.
  # 2026-09-20（部署可靠性）: 180 -> 120s + 第二窗口有界 cap=60s。120s 仍
  # 给典型 ensure 链（60-90s 区间）留有 ~30s 余量；观察到的擦边超时（61s
  # 在 60s 默认上）发生在旧的 8 个 ensure 项上，加 sticky-LB / taskprofile
  # audit 后虽然 ensure 项数增加，但共享 252 PG 缓存/连接池都是热路径，
  # 90s 区间足以覆盖。180s 仍是 PROBE_TIMEOUT_SECS env var 显式覆盖的值
  # ——任何怀疑 ensure 真正超过 120s 的部署，加 PROBE_TIMEOUT_SECS=180 重跑
  # 即可（与原 180s 行为等价）。第二窗口从"完整 probe_timeout"收紧到 60s：
  # 若第一窗口吃满（120s 都没拿到 200），候选只可能是"即将就绪"或"真坏"
  # 两种情况，60s 足够分辨；最坏总时长从 240s（120+120）压到 180s（120+60）。
  # 2026-09-26（owner 决策①）: 默认 120 -> 600s，与 deploy-245.sh 的 d5eeb71eb
  # 对齐。154/245 共享 252 PG，冷启动 ensure 链 90-150s 的同一失败模式在
  # 245 压垮过两次（09-19、09-23 seq 2221），154 一直暴露在同等风险下；
  # 120s 时代依赖"出事后 PROBE_TIMEOUT_SECS=600 手工重跑"，现在把等窗口
  # 变成默认。真坏候选的爆炸半径不变：探针期候选不接流量，第二窗口仍 60s。
  # host_rollback 路径（下方 fallback）保持 120s：回滚候选是已预热旧版本。
  local probe_timeout="${PROBE_TIMEOUT_SECS:-600}"
  local probe_retry_timeout="${PROBE_RETRY_TIMEOUT_SECS:-60}"
  local probe_failed=""
  local probe_detail=""
  log "    probe /healthz (timeout=${probe_timeout}s, retry=${probe_retry_timeout}s)"
  if ! probe_detail=$(remote_probe "$candidate_health_url" "$probe_timeout"); then
    # 2026-09-20（可靠性）：网关要等 DB ensure 链全部走完才初始化 http.Server，
    # 期间 /healthz 一直是 Connection refused（cmd/gateway/main.go: ensure →
    # srv := &http.Server）。ensure 链耗时随迁移数量与 252 PG 负载波动，
    # 61s-vs-60s 的擦边超时两天内在 245/154 各发生一次——超时瞬间候选
    # 其实"还活着、马上就绪"。判死刑前先看进程：仍 active 就再给一个
    # 有界探测窗口（PROBE_RETRY_TIMEOUT_SECS，默认 60s；有界：仅一次），
    # 避免杀掉一个即将就绪的候选再全量重走 ensure。进程已死（崩溃/被
    # systemd 放弃）则立即失败。仍 active 但 retry 也超时 → 真坏，失败。
    if remote_ssh "systemctl is-active --quiet '$candidate_service'" 2>/dev/null; then
      warn "    /healthz 未在 ${probe_timeout}s 内就绪，但候选进程仍 active（多半仍在走 ensure 链）——追加 ${probe_retry_timeout}s 探测窗口"
      if probe_detail=$(remote_probe "$candidate_health_url" "$probe_retry_timeout"); then
        ok "    /healthz OK (追加窗口)"
      else
        probe_failed="healthz"
        warn "    /healthz failed (追加窗口后仍超时): ${probe_detail}"
      fi
    else
      probe_failed="healthz"
      warn "    /healthz failed: ${probe_detail}"
    fi
  else
    ok "    /healthz OK"
  fi
  if [[ -z "$probe_failed" ]]; then
    log "    probe /readyz (timeout=${probe_timeout}s)"
    if ! probe_detail=$(remote_probe "$candidate_ready_url" "$probe_timeout"); then
      # /readyz 比 /healthz 慢但通常已绑定同次 ensure；不走 retry 路径（DB/Redis
      # ping 不一致就是 fail-closed 信号，不需要再等）。
      probe_failed="readyz"
      warn "    /readyz failed: ${probe_detail}"
    else
      ok "    /readyz OK"
    fi
  fi
  if [[ -z "$probe_failed" ]]; then
    log "    probe /version (timeout=5s, expected=${expected_release_version} seq=${expected_release_seq} sha=${expected_release_sha})"
    local version_body
    if ! version_body=$(remote_ssh "curl -sS --max-time 5 '$candidate_version_url' 2>&1"); then
      probe_failed="version"
      probe_detail="curl exit non-zero: ${version_body}"
      warn "    /version failed: ${probe_detail}"
    elif ! probe_detail=$(version_identity_matches "$version_body" "$expected_release_version" "$expected_release_seq" "$expected_release_sha" "$expected_release_date"); then
      probe_failed="version"
      warn "    /version failed: ${probe_detail}"
    else
      ok "    /version OK (${expected_release_version}, seq=${expected_release_seq}, sha=${expected_release_sha})"
    fi
  fi
  if [[ -n "$probe_failed" ]]; then
    # 2026-09-23（245 seq 2221 工单）：探针失败 ≠ 探针窗口不足。候选可能正
    # 处于迁移重试烧点（schema migrations failed transiently）、端口 bind
    # 失败（gateway listen failed）或 boot 挂起——三种情况处置完全不同，
    # 统一甩一句 "PROBE_TIMEOUT_SECS=600 重跑" 会误导排障方向。这里把
    # journal 尾、systemd 状态、端口监听一并自动拉出，并按 boot 标记分类
    # 给出排查提示。标记 grep 窗口取 400 行（迁移重试告警可能落在很早——
    # 09-23 第二次部署实证 60 行窗口刚好把它截掉，导致分类降级），展示仍取
    # 尾 60 行控制输出量。
    warn "    candidate probe failure tail (last 60 journal lines):"
    local probe_fail_tail
    probe_fail_tail=$(remote_ssh "journalctl -u '$candidate_service' -n 400 --no-pager 2>&1" 2>&1) || true
    printf '%s\n' "$probe_fail_tail" | tail -60 | sed 's/^/      /' || true
    warn "    candidate process/port state at failure:"
    remote_ssh "systemctl show '$candidate_service' -p ActiveState -p SubState -p NRestarts --no-pager 2>&1; ss -ltnp 2>/dev/null | grep ':${candidate_port} ' || echo 'port ${candidate_port}: 无监听'" 2>&1 | sed 's/^/      /' || true
    zd_stop_candidate "$SSH_CMD" "$candidate_service"
    remote_ssh "rm -f '$REMOTE_ROOT/slots/$candidate_port' '$REMOTE_ROOT/run/candidate-port'" || true
    # Restore current to the old release so the active (which also follows
    # current/) keeps serving the previously verified binary.
    if [[ -n "$old_version" ]]; then
      remote_ssh "set -e; ln -sfn '$REMOTE_ROOT/releases/$old_version' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'" || true
    fi
    err "候选实例未通过 ${probe_failed}: ${probe_detail}，旧实例保持服务"
    if grep -q "gateway listen failed" <<<"$probe_fail_tail"; then
      err "  排查: journal 见 gateway listen failed —— 候选端口 bind 失败（多为 address already in use），按上方 ss -ltnp 输出查端口占用进程"
    elif grep -q "schema migrations failed transiently" <<<"$probe_fail_tail"; then
      err "  排查: journal 见迁移重试/超时（context deadline exceeded）—— boot 迁移链自身在烧点，调大 PROBE_TIMEOUT_SECS 无效；查 252 PG 锁等待与 db.go ensure 链最近改动"
    elif grep -q "gateway listening" <<<"$probe_fail_tail"; then
      err "  排查: journal 已到 gateway listening 但探针未通过 —— bind 后即退出或就绪过慢，可 PROBE_TIMEOUT_SECS=600 重跑；仍败则查上方 ss -ltnp 与进程退出码"
    elif grep -qE "(schema ensured|CHECKPOINT)" <<<"$probe_fail_tail"; then
      err "  排查: ensure 链在推进但未到 gateway listening —— boot 仍在继续；journal 末条若持续 >3 分钟不动，按 boot 烧点排查（PG 锁等待），否则 PROBE_TIMEOUT_SECS=600 重跑"
    else
      err "  排查: 上方 journal 若显示仍在 ensure（列交集检查在大表上可 >3 分钟），用 PROBE_TIMEOUT_SECS=600 重跑；若 ensure 已走完仍 refused，查 candidate 端口 bind 报错"
    fi
    exit 1
  fi
  # ★ 2026-12-15 L433：★ 切流**前**先确认目标机 nginx 配置本身是好的 ★
  #   （nginx.conf 里含与网关无关的第三方 upstream ⇒ 它的 DNS 抖动会让
  #   `nginx -t` 失败 ⇒ 此时切流必失败，且失败路径会把片段还原成候选端口
  #   ⇒ 提前拦下、旧实例继续服务。）
  if ! host_nginx_config_ok; then
    zd_stop_candidate "$SSH_CMD" "$candidate_service"
    remote_ssh "rm -f '$REMOTE_ROOT/slots/$candidate_port' '$REMOTE_ROOT/run/candidate-port'" || true
    err "切流前 nginx 配置自检失败 ⇒ 放弃切流，旧实例继续服务"
    exit 1
  fi
  # ★ 切流走「重试 ＋ nginx -T 读回验证 ＋ 失败即还原」★（★ L433 ★）
  if ! host_switch_upstream_verified "$upstream_fragment" "$candidate_port" "switch"; then
    # ★★★ 2026-12-16（★ 12h 审计轮修 ★★★）：★★★ **不许无条件停候选** ★★★
    #   ★ 原写（无条件）：★ `zd_stop_candidate` ＋ 打印「旧 upstream 已恢复」★★
    #   ★ ⇒ ★ **违反被调函数自己的契约**（★ `host_switch_upstream_verified` 的
    #   ★   头注释逐字写着「失败即还原……**由调用方决定能不能停候选**（见
    #   ★   `_bluegreen_abort`）」★）★★ ⇒ ★ 而且**还原当时并没有 reload
    #   ★   nginx** ⇒ ★ 「reload 已成功、`nginx -T` 读回没匹配上」的**半切换态**
    #   ★   里 nginx 的**生效配置仍指向候选端口** ⇒ ★ 此时停候选 ⇒ ★ **全量
    #   ★   502**（★ 154 现场形态 ★）★★
    #   ★ ⇒ ★ 本轮按「**生效配置是否已确认回到旧端口**」分流：★★
    #   ★   ① 已确认 ⇒ 才停候选 ＋ 还原符号链接（★ 与旧行为一致 ★）；
    #   ★   ② 未确认 ⇒ **保留候选实例运行**（★ nginx 还指着它 ★）＋ 落
    #   ★      `ABORT-ROUTE-UNRESTORED` 标记 ＋ 报人工处置命令 ★
    #   ★   （★ 语义与 `_bluegreen_abort` 的「路由没恢复 ⇒ 不许停候选」同款 ★★）
    if [[ "${NGINX_ROUTE_RESTORED:-0}" == "1" ]]; then
      zd_stop_candidate "$SSH_CMD" "$candidate_service"
      remote_ssh "rm -f '$REMOTE_ROOT/slots/$candidate_port' '$REMOTE_ROOT/run/candidate-port'" || true
      if [[ -n "$old_version" ]]; then
        remote_ssh "set -e; ln -sfn '$REMOTE_ROOT/releases/$old_version' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'" || true
      fi
      err "Nginx 切流失败，旧 upstream 已恢复（★ 生效配置已读回确认 ★）"
    else
      warn "★ 切流失败且**生效配置未确认回到旧端口** ⇒ **保留候选实例运行**（★ 否则 nginx 指向已停端口 ⇒ 全量 502 ★）★"
      remote_ssh "printf 'route-restore-failed port=%s reason=%s at %s\n' '$candidate_port' 'switch-failed' \"\$(date -Is)\" > '$REMOTE_ROOT/run/ABORT-ROUTE-UNRESTORED'" || true
      err "Nginx 切流失败；**生效上游未确认回到旧端口** ⇒ 候选实例保持运行（★ 未停候选、未删槽位、未改符号链接 ★）"
      err "人工处置：目标机执行 \`nginx -T | grep 127.0.0.1\` 看生效上游、\`systemctl status $candidate_service\` 看候选实例"
    fi
    exit 1
  fi
  # Confirm the real Nginx path serves the candidate before changing the
  # release pointer. This protects rollback selection from a false handoff.
  if ! remote_ssh "curl -kfsS --max-time 5 https://127.0.0.1/version >/tmp/kx-candidate-version.json"; then
    _bluegreen_abort "切流后 Nginx 版本探针失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi
  remote_ssh "set -e; ln -sfn '$REMOTE_ROOT/releases/$version' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'; printf '%s\\n' '$candidate_port' > '$REMOTE_ROOT/run/active-port'; printf '%s\\n' '$candidate_service' > '$REMOTE_ROOT/run/active-service'"
  switch_end_ns=$(zd_now_ns)
  switch_elapsed_ms=$(( (switch_end_ns - switch_start_ns) / 1000000 ))
  local switch_elapsed=$(( (switch_elapsed_ms + 999) / 1000 ))
  ok "Nginx 已切到候选端口 ${candidate_port} (handoff=${switch_elapsed_ms}ms)"
  if (( switch_elapsed_ms > 2000 )); then
    warn "handoff 超过 2s（${switch_elapsed_ms}ms），仍保留旧实例用于回滚；不停止旧服务"
  fi
  # The old unit is deliberately stopped only after all post-switch gates.

  # 9. post-handoff liveness + strict readiness (失败时恢复旧 upstream)
  # The candidate is probed by its own port above; these checks remain
  # intentionally short and never stop the former active process first.
  # /healthz only proves that the process is alive. /readyz is the release gate:
  # it requires the database and Redis dependencies to be usable before the
  # release can be marked verified.
  # 2026-08-28: 90s → 120s, 启动时 license 验证 + 数据库迁移可能需要更长时间
  log "[9/9] 验证 /healthz + /readyz + DB + release identity"
  # 2026-08-31: surface the failing probe + last journal lines instead of a
  # bare "_bluegreen_abort" call. We deliberately do NOT auto-revert on these
  # post-handoff failures — the candidate has already been promoted to the
  # Nginx upstream and reversing is riskier than letting ops diagnose — but
  # the diagnostic tail makes the abort actionable.
  if ! post_handoff_detail=$(remote_probe "$candidate_health_url" 10); then
    warn "    post-handoff /healthz: ${post_handoff_detail}"
    warn "    journal tail:"
    remote_ssh "journalctl -u '$candidate_service' -n 30 --no-pager 2>&1 | tail -30" 2>&1 | sed 's/^/      /' || true
    _bluegreen_abort "候选切流后 healthz 失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi
  if ! post_handoff_detail=$(remote_probe "$candidate_ready_url" 10); then
    warn "    post-handoff /readyz: ${post_handoff_detail}"
    warn "    journal tail:"
    remote_ssh "journalctl -u '$candidate_service' -n 30 --no-pager 2>&1 | tail -30" 2>&1 | sed 's/^/      /' || true
    _bluegreen_abort "候选切流后 readyz 失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi

  # 9.5 2026-08-19 OOM 复盘加固: 验证目标机自身 nginx(443)→gateway 链路.
  # 旧流程只检查 127.0.0.1:8781/healthz, gateway 存活 ≠ 公网通. OOM 现场
  # gateway 活 + nginx failed = 1h21min 公网 502. 现增加 127.0.0.1:443/healthz
  # 校验, 失败 = nginx failed → 自动 rollback.
  # 2026-10-03: 探测 URL/参数改由 target 合同下发 (245 钉 llmgo vhost +
  # --resolve 回环), 回滚改走 _bluegreen_abort 与其余 9.x 门禁同语义 —
  # 原走 _seamless_auto_rollback → host_restart_service 会 restart 合同
  # service_name (245 = 已 mask 的弃用 llmgo-245.service), 回滚必失败.
  log "[9.5/9] 验证目标机自身 nginx→gateway (合同 internal_https_health_url)"
  if ! host_wait_https_healthy "$SSH_CMD" "$TARGET" 30 2>&1; then
    _bluegreen_abort "nginx (443) healthz 失败 — OOM 或 nginx 未自愈, 立即回滚" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi

  # 9.6 2026-10-01 245 半切换态防线: fragment 写入 + reload 信号 ≠ 路由已切换。
  # 09-30→10-01 现场: active-upstream.conf 已指向候选端口、reload 信号已发,
  # 但带外干预手工拉起弃用 unit 抢占旧端口后, 流量实际仍由旧版本服务 ~5h —
  # 9.5 的 healthz 200 检查对新旧实例都通过, 抓不住「文件说新、流量走旧」。
  # 此处经 nginx 路径读 healthz 的 version 字段, 必须携带本次 build_seq+sha8
  # (同码重部署靠 seq 区分, 换码重部署靠 sha 区分); 不符 → 先补一次 nginx
  # reload (幂等修复) 再验, 仍不符 → 与 9.5 同一失败语义自动回滚。
  # 2026-10-03 误判修复: 探测必须钉 llmgo vhost (245 的 443 为多站点共享
  # nginx, 无 Host 头的 127.0.0.1 命中默认 server 块 → 其它站点硬编码的
  # 8781) — 否则凡候选落在 8782, 仲裁读到的永远是旧端口版本, 假「半切换态」
  # 触发假回滚 (2026-10-03 00:52 seq 2401 实证); 探测参数由 target 合同
  # internal_https_probe_args 下发 (--resolve 回环, 请求不出目标机)。
  local _nginx_hc_url _nginx_probe_args _nginx_converged
  _nginx_hc_url=$(target_field "$TARGET" internal_https_health_url)
  _nginx_probe_args=$(target_field "$TARGET" internal_https_probe_args)
  if [[ -n "$_nginx_hc_url" ]]; then
    log "[9.6/9] 仲裁 nginx 实际路由身份 (期望 seq=$seq_val sha=${version#*-})"
    _nginx_converged=0
    if verify_nginx_identity_samples "$_nginx_hc_url" "$_nginx_probe_args" "$expected_release_version" "$expected_release_seq" "$expected_release_sha" "$expected_release_date"; then
      _nginx_converged=1
    else
      warn "nginx 路由未收敛 (尾部连续新身份不足) — 补 reload 后重新验证"
      "$SSH_CMD" "systemctl reload nginx" >/dev/null 2>&1 || true
      # graceful reload 后旧 worker 排空需要数秒；立即采样只会再次读旧代
      # worker 的旧 upstream（02:39 现场即此形态：reload 后 ~3s 内 3 样本
      # 全旧身份）。这里给一次有界的收敛等待，再进第二轮验证。
      sleep 8
      if verify_nginx_identity_samples "$_nginx_hc_url" "$_nginx_probe_args" "$expected_release_version" "$expected_release_seq" "$expected_release_sha" "$expected_release_date"; then
        _nginx_converged=1
      fi
    fi
    if (( !_nginx_converged )); then
      _bluegreen_abort "nginx 实际路由版本与本次发布不符 (文件已切、流量未切 = 半切换态)" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
      exit 1
    fi
    ok "nginx 路由身份仲裁通过（尾部连续20次独立连接新身份）"
  fi

  # API readiness bypasses nginx's static root: also exercise HTML and its
  # real entry asset before accepting the release or stopping the old unit.
  if ! verify_public_web; then
    _bluegreen_abort "公网网页或入口资源不可用" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi

  # 先确认 DB 已就绪，再同步 admin 密码并验证登录。
  # 否则网关在 postgres disabled (db == nil) 时 handleLogin 返回 503 database not configured，
  # 会误触发自动回滚；与 deploy_verify_gateway_ready 的 503-tolerant 契约保持一致。
  if ! deploy_verify_gateway_ready "$SSH_CMD" "$candidate_service" "$candidate_port" 90 "$(_env_file_for_target)"; then
    _bluegreen_abort "DB 未就绪 (database not configured 风险)" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi

  if [[ "${DEPLOY_SYNC_ADMIN_PASSWORD:-true}" == "true" ]]; then
    log "[9.1/9] 同步 admin 密码 (env → users)"
    if ! LLM_GATEWAY_ADMIN_SYNC_PORT="$candidate_port" LLM_GATEWAY_ADMIN_SYNC_SERVICE="$candidate_service" bash "$SCRIPT_DIR/ops/sync-admin-password-from-env.sh" "$TARGET"; then
      _bluegreen_abort "admin 密码同步或登录验证失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
      exit 1
    fi
    ok "admin 密码已同步"
  fi

  # 9.2 2026-09-04 245 凭据解密事故固化: DB 就绪 ≠ 解密链路可用。
  # 当天 245 跑了缺 DecryptAny 修复的 binary, healthz / background-tasks /
  # admin 登录全绿, 但 providers 页面所有凭据「无法解析」、用户 apikey
  # reveal 报 invalid fernet token。此检查真实拉取凭据列表统计
  # decrypt_failed, 系统性失败 = 回滚, 不允许带病切流。
  log "[9.2/9] 凭据解密冒烟 (providers → credentials, 全败则回滚)"
  if ! deploy_verify_credential_decrypt "$SSH_CMD" "$candidate_port" "$(_env_file_for_target)"; then
    _bluegreen_abort "凭据解密冒烟失败 (keyring 与 DB 密文不匹配或解密路径回归)" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi

  local public_version_body
  if ! public_version_body=$(remote_ssh "curl -kfsS --max-time 10 --resolve llmgo.kxpms.cn:443:127.0.0.1 https://llmgo.kxpms.cn/version" 2>&1); then
    warn "    public /version fetch failed: ${public_version_body}"
    _bluegreen_abort "公网入口版本身份校验失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  elif ! probe_detail=$(version_identity_matches "$public_version_body" "$expected_release_version" "$expected_release_seq" "$expected_release_sha" "$expected_release_date"); then
    warn "    public /version failed: ${probe_detail}"
    _bluegreen_abort "公网入口版本身份校验失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi
  if ! host_mark_verified "$SSH_CMD" "$TARGET" "$version" 2>&1 | sed 's/^/    /'; then
    _bluegreen_abort "标记 release verified 失败" "$old_version" "$active_port" "$candidate_port" "$candidate_service" "$upstream_fragment" "$active_service"
    exit 1
  fi
  ok "healthz + DB + running release 通过，标记 verified"

  # The candidate is now serving through nginx. Persist the active pointer and
  # only then drain the former systemd unit; a failed drain never takes the
  # new candidate out of service.
  if ! remote_ssh "systemctl stop '$active_service'"; then
    warn "旧实例停止失败；候选仍保持 active，需人工清理 $active_service"
  else
    ok "旧实例已进入 graceful drain"
  fi
  remote_ssh "rm -f '$REMOTE_ROOT/slots/$active_port' '$REMOTE_ROOT/run/candidate-port' '$REMOTE_ROOT/run/candidate-service'" || true
  UPGRADE_BANNER_ACTIVE=0
  ok "blue-green handoff complete (old=${old_version:-unknown}, new=$version, active_port=$candidate_port)"
  fi

  # 9.6 安装日志轮转配置 (按 systemd unit 模式自动分支)
  # 必做：服务已 healthz OK，再装轮转即便失败也不影响 deploy。
  #   - StandardOutput=append:/var/log/... → logrotate + copytruncate (245)
  #   - StandardOutput=journal / StandardError=inherit → systemd-journald drop-in (154)
  #   - 其它 → warn skip (无标准轮转路径)
  log "[9.6/9] 配置 stderr/stdout 日志轮转 (按 unit 模式自动分支)"
  local _std_out _std_err _target_rotate
  # 2026-08-17: drop `systemctl show ... --value` and parse the KEY=VALUE line ourselves.
  # Older systemd builds (<230) or vendor-stripped systemctl refuse `--value` with
  # "unrecognized option", which would silently mis-detect the unit mode and skip logrotate.
  _std_out="$(remote_ssh "systemctl show $SERVICE_NAME --property=StandardOutput" 2>/dev/null | sed -n 's/^StandardOutput=//p' | tail -1)"
  _std_err="$(remote_ssh "systemctl show $SERVICE_NAME --property=StandardError" 2>/dev/null | sed -n 's/^StandardError=//p' | tail -1)"
  : "${_std_out:=}"
  : "${_std_err:=}"
  log "  unit mode: StandardOutput=${_std_out:-<unset>} StandardError=${_std_err:-<unset>}"
  # decide: systemctl exposes the sink kind (append/journal/inherit), not
  # the configured path, so match the two-property pair directly.
  case "${_std_out}:${_std_err}" in
    append:*|*:append) _target_rotate="logrotate" ;;
    journal:*|*:journal|inherit:*|*:inherit)
      _target_rotate="journald" ;;
    *)
      warn "  未识别的 unit 模式 (${_std_out:-<unset>}:${_std_err:-<unset>}), 跳过轮转配置"
      _target_rotate="" ;;
  esac

  if [[ "$_target_rotate" == "logrotate" ]]; then
    # ── logrotate 路径 (245 + 未来改 unit 走 append: 的服务器) ──
    local lg_remote_dir="/tmp/llm-gw-deploy-helpers"
    local lg_remote_cfg="$lg_remote_dir/llm-gateway-go.logrotate"
    local lg_remote_script="$lg_remote_dir/install-logrotate.sh"
    local lg_local_cfg="$PROJECT_ROOT/deploy/logrotate-llm-gateway-go"
    local lg_local_script="$SCRIPT_DIR/install-logrotate.sh"
    if [[ -f "$lg_local_cfg" && -f "$lg_local_script" ]]; then
      if cat "$lg_local_cfg" | remote_ssh_pipe "mkdir -p '$lg_remote_dir' && cat > '$lg_remote_cfg'" \
         && cat "$lg_local_script" | remote_ssh_pipe "cat > '$lg_remote_script'"; then
        if remote_ssh "chmod +x '$lg_remote_script' && bash '$lg_remote_script' install '$lg_remote_cfg'"; then
          ok "logrotate 配置已就绪"
        else
          warn "logrotate install 失败（不影响 deploy, 可手动: ssh $TARGET 'bash $lg_remote_script install $lg_remote_cfg'）"
        fi
      else
        warn "logrotate 文件传输失败（不影响 deploy）"
      fi
    else
      warn "logrotate 资源缺失: $lg_local_cfg 或 $lg_local_script 不存在"
    fi
  elif [[ "$_target_rotate" == "journald" ]]; then
    # ── systemd-journald 路径 (154 + 未来改 unit 走 journal 的服务器) ──
    local jd_remote_dir="/tmp/llm-gw-deploy-helpers"
    local jd_remote_cfg="$jd_remote_dir/journald-conf-snippet.conf"
    local jd_remote_script="$jd_remote_dir/configure-journald.sh"
    local jd_local_cfg="$PROJECT_ROOT/deploy/journald-conf-snippet.conf"
    local jd_local_script="$SCRIPT_DIR/configure-journald.sh"
    if [[ -f "$jd_local_cfg" && -f "$jd_local_script" ]]; then
      if cat "$jd_local_cfg" | remote_ssh_pipe "mkdir -p '$jd_remote_dir' && cat > '$jd_remote_cfg'" \
         && cat "$jd_local_script" | remote_ssh_pipe "cat > '$jd_remote_script'"; then
        if remote_ssh "chmod +x '$jd_remote_script' && bash '$jd_remote_script' install '$jd_remote_cfg'"; then
          ok "journald drop-in 已就绪"
        else
          warn "configure-journald install 失败（不影响 deploy, 可手动: ssh $TARGET 'bash $jd_remote_script install $jd_remote_cfg'）"
        fi
      else
        warn "journald 文件传输失败（不影响 deploy）"
      fi
    else
      warn "journald 资源缺失: $jd_local_cfg 或 $jd_local_script 不存在"
    fi
  fi
  # else: 未识别 unit 模式, 已在前面 warn, 不动任何文件

  # 清理本地临时文件
  rm -f "$tmpbin"; rm -rf "$bundle_dir"

  # prune: 保留所有 verified + active，仅清理 unverified 的失败尝试 (保留最新 2 个用于排查)。
  # 不用 host_prune_releases (它的 timestamp 排序对 adopted/legacy 版本有 bug，会误删 verified legacy)。
  prune_releases_safe "$version"

  local elapsed=$(( $(date +%s) - deploy_start ))
  echo ""
  ok "✅ $TARGET 部署完成 (总 ${elapsed}s, 切换 ${switch_elapsed}s) — version=$version seq=$seq_val"
  echo ""
  echo "验证（本机≠网关机，127.0.0.1 必须在目标机上执行）:"
  echo "  ssh <目标机> 'curl http://127.0.0.1:8781/api/system/version'   (active 端口见上方 handoff 输出)"
  echo "  回滚: bash scripts/deploy-seamless.sh rollback $TARGET"
  echo "  状态: bash scripts/deploy-seamless.sh status $TARGET"
}

# ── 子命令: rollback ───────────────────────────────────────────
do_rollback() {
  log "查询 $TARGET 可回滚版本..."
  local active_version
  active_version=$($SSH_CMD "readlink '$REMOTE_ROOT/current' 2>/dev/null | xargs basename" 2>/dev/null || echo "")
  if [[ -z "$active_version" ]]; then
    err "无 current 符号链接 — 目标未采用 releases/ 布局，无法版本回滚"
    err "手动回滚: 老脚本 mv gateway.bak.* gateway && systemctl restart"
    exit 1
  fi
  warn "当前活跃: $active_version"

  local target_version
  target_version=$(host_select_rollback_target "$SSH_CMD" "$TARGET" "$active_version" 2>/dev/null || true)
  if [[ -z "$target_version" ]]; then
    err "无可用 verified 回滚目标 (需要至少一个 verified≠active 的 release)"
    err "可用版本:"
    $SSH_CMD "ls '$REMOTE_ROOT/releases/'" 2>/dev/null | sed 's/^/    /'
    exit 1
  fi
  local current_active_port current_active_service canonical_port
  current_active_port=$($SSH_CMD "cat '$REMOTE_ROOT/run/active-port' 2>/dev/null" 2>/dev/null || true)
  current_active_service=$($SSH_CMD "cat '$REMOTE_ROOT/run/active-service' 2>/dev/null" 2>/dev/null || true)
  canonical_port=$(target_field "$TARGET" active_port)
  # 2026-10-01（第十八轮审计 P1）：rollback 方向与 deploy 方向（4c0ed1f72）
  # 同理——蓝绿契约目标的 $SERVICE_NAME 是弃用遗留 unit，回滚**不能**再
  # `systemctl start $SERVICE_NAME` 并把它写回 run/active-service。契约对
  # 两端口都由 canary 模板 unit 持有，回滚目标侧 = canary@<canonical_port>。
  # 无蓝绿契约（candidate_unit 为空）的目标保持 $SERVICE_NAME 旧路径不变。
  # 三个连带语义：
  #   ① canary 已在 canonical 端口上时（service≠SERVICE_NAME 但 port==canonical），
  #     先停 rollback_service 再重指 slot 再启动 —— 旧代码 start 一个正在
  #     抢占同端口的弃用 unit 必然端口冲突失败，回滚实际不可用；
  #   ② 收尾只 stop 与 rollback_service 不同的旧 unit —— current 就是
  #     rollback_service 时（场景①）不能再把它停掉；
  #   ③ slots 清理只在 current_active_port ≠ canonical_port 时做 —— 端口相同
  #     时那个 slot 正是本轮重指过的，删掉等于拆自己的台（旧代码的隐性坑）。
  local candidate_unit rollback_service
  candidate_unit=$(target_field "$TARGET" candidate_unit)
  rollback_service="$SERVICE_NAME"
  if [[ -n "$candidate_unit" ]]; then
    rollback_service="${candidate_unit%@.service}@${canonical_port}.service"
  fi
  if [[ -n "$current_active_port" && ( "$current_active_port" != "$canonical_port" || "$current_active_service" != "$SERVICE_NAME" ) ]]; then
    # A previous blue-green deploy may leave a canary serving through Nginx
    # while the canonical unit is stopped. Roll back on the alternate port,
    # switch upstream, then update the release/state pointers atomically.
    log "检测到 canary active (${current_active_service:-unknown}:${current_active_port})，使用 ${rollback_service}:${canonical_port} 回滚"
    if ! $SSH_CMD "set -e; systemctl stop '$rollback_service' >/dev/null 2>&1 || true; deadline=\$((\$(date +%s)+45)); while systemctl is-active --quiet '$rollback_service'; do if [ \"\$(date +%s)\" -ge \"\$deadline\" ]; then systemctl status '$rollback_service' --no-pager >&2 || true; exit 1; fi; sleep 1; done; ln -sfn '$REMOTE_ROOT/releases/$target_version' '$REMOTE_ROOT/slots/$canonical_port'; systemctl daemon-reload; systemctl start '$rollback_service'"; then
      err "canonical rollback unit 启动失败，保持现有 canary 流量"
      exit 1
    fi
    # 2026-09-20: host_rollback 路径探测 fallback 180 -> 120s。
    # 2026-09-26 注记：forward 探测默认已升 600（owner 决策①，对齐 245），
    # 但 host_rollback 这里**有意保持 120s**：回滚候选是已被预热的旧版本，
    # ensure 链走热路径，60-90s 区间足以覆盖；回滚本身是故障恢复动作，
    # 探针窗口拉到 600s 只会把失败恢复拖长十分钟。仅当 deploy-154/245
    # 没显式 export PROBE_TIMEOUT_SECS 时才走这里的 fallback（正常 deploy
    # 链路两个 wrapper 现在都 export 600，走不到）。
    if ! remote_probe "http://127.0.0.1:${canonical_port}/healthz" "${PROBE_TIMEOUT_SECS:-120}" >/dev/null; then
      err "canonical rollback healthz 失败，保持现有 canary 流量"
      exit 1
    fi
    if ! host_switch_upstream_verified "$REMOTE_ROOT/run/active-upstream.conf" "$canonical_port" "rollback"; then
      err "回滚 upstream 切换失败，保持现有 canary 流量"
      exit 1
    fi
    if ! $SSH_CMD "set -e; ln -sfn '$REMOTE_ROOT/releases/$target_version' '$REMOTE_ROOT/current'; ln -sfn '$REMOTE_ROOT/current/$BIN_NAME' '$REMOTE_ROOT/$BIN_NAME'; ln -sfn '$REMOTE_ROOT/current/web' '$REMOTE_ROOT/web'; ln -sfn '$REMOTE_ROOT/current/web-mobile' '$REMOTE_ROOT/web-mobile'; ln -sfn '$REMOTE_ROOT/current/version.json' '$REMOTE_ROOT/version.json'; printf '%s\n' '$canonical_port' > '$REMOTE_ROOT/run/active-port'; printf '%s\n' '$rollback_service' > '$REMOTE_ROOT/run/active-service'; if [ -n '$current_active_service' -a '$current_active_service' != '$rollback_service' ]; then systemctl stop '$current_active_service' >/dev/null 2>&1 || true; fi; if [ '$current_active_port' != '$canonical_port' ]; then rm -f '$REMOTE_ROOT/slots/$current_active_port'; fi"; then
      err "回滚状态指针更新失败；请检查 Nginx 与 systemd"
      exit 1
    fi
    if _verify_running_release "$target_version" "$rollback_service" && deploy_preflight_pg_from_remote_env "$SSH_CMD" "$(_env_file_for_target)"; then
      ok "蓝绿回滚完成 → $target_version (canonical active)"
    else
      err "蓝绿回滚后 running release/DB 校验失败"
      exit 1
    fi
    if upgrade_hide_all >/dev/null 2>&1; then UPGRADE_BANNER_ACTIVE=0; else warn "回滚成功但升级静态页撤掉失败，保留 marker 保护流量"; exit 1; fi
    return 0
  fi

  UPGRADE_BANNER_ACTIVE=1
  if ! upgrade_show_all "$target_version"; then
    err "升级静态页启用失败，中止回滚"
    exit 1
  fi
  UPGRADE_SWITCH_STARTED=1
  log "原子切换 + restart..."
  if ! host_atomic_switch "$SSH_CMD" "$TARGET" "$target_version" 2>&1 | sed 's/^/    /'; then
    err "回滚切换或 restart 失败"
    exit 1
  fi
  if host_wait_healthy "$SSH_CMD" "$TARGET" 60 2>&1 \
    && _verify_running_release "$target_version" \
    && deploy_preflight_pg_from_remote_env "$SSH_CMD" "$(_env_file_for_target)"; then
    ok "回滚完成 → $target_version (healthz + running release + PG OK)"
    if upgrade_hide_all >/dev/null 2>&1; then
      UPGRADE_BANNER_ACTIVE=0
    else
      warn "回滚成功但升级静态页撤掉失败，保留 marker 保护流量"
      exit 1
    fi
    $SSH_CMD "curl -fsS '$HEALTH_URL' >/dev/null && echo '  healthz OK'" 2>/dev/null || true
  else
    err "回滚后 healthz/DB 失败! 手动检查"
    exit 1
  fi
}

# ── 分发 ───────────────────────────────────────────────────────
case "$ACTION" in
  deploy)   do_deploy ;;
  rollback) do_rollback ;;
  status)   do_status ;;
  *) err "未知动作: $ACTION (deploy|rollback|status)"; exit 1 ;;
esac
