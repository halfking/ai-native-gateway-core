#!/usr/bin/env bash
# requires-bash: 4
# ↑ 本脚本调起的 scripts/deploy-test-gate.sh 声明 `# requires-bash: 4`
#   （内部用 `declare -A` 关联数组）；macOS 自带 bash 3.2 不支持
#   ⇒ 本脚本在最前面做版本前置检查并给出可执行的下一步（见下方 R6 注记）。
# =====================================================================
# scripts/deploy-211.sh — 211 Docker 形态蓝绿部署的**薄外壳**
# =====================================================================
# 与 deploy-154.sh / deploy-245.sh 同一族入口标准：本文件**只**做「目标机
# 语境」的包装——把 211 这台主机的信息用环境变量注入，然后 exec 通用引擎
# scripts/deploy-seamless-docker.sh。部署逻辑（蓝绿状态机、切流、验收、
# 回退）全部在引擎里，引擎本身**不含任何具体主机名**。
#
# ⇒ 新增一台 Docker 形态的主机 = 复制本文件改主机信息 + 改文件名，
#   **不需要复制引擎**（复制引擎 = 两份蓝绿语义各自演化，必漂）。
#
# ── 211 的主机信息（本文件存在的唯一理由）────────────────────────────────
#   目标机        192.168.31.211（ssh 别名 211）
#   状态目录      /opt/llm-gateway-go-211   ← 含 env/gateway.secret，
#                   **路径不可改**：SECRET_KEY 与库内 api_keys.key_hash 的
#                   HMAC 绑定，换路径 ⇒ 换密钥 ⇒ 全部 key 失效。
#   远端仓库根    /root/llm-gateway-go-211
#   蓝绿槽位      a=8781（当前活跃） / b=8783（候选）
#                 ⚠ **b 不是 8782**：同机另一个产品 `ai-session-manager-asm-1`
#                 （docker compose，2026-10-21 17:0x 起）已占用 127.0.0.1:8782
#                 ⇒ ⇒ 候选槽 b 在 8782 上 `docker run` 必失败：
#                 `Bind for 127.0.0.1:8782 failed: port is already allocated`
#                 ⇒ ⇒ 端口被**别的产品**占住 ⇒ **不是僵尸 proxy、不是本仓的问题**
#                 ⇒ ⇒ 处置 = 换一个空闲端口（8783 实测空闲：211 上 8783-8787 无监听）
#                 ⇒ ⇒ ★ **槽位端口必须是静态的**：引擎用 nginx upstream 的端口
#                 反推「谁是活跃槽」（`dd_active_slot` 把端口与 a/b 槽位配对），
#                 ⇒ ⇒ 端口一动态，活跃槽判定就失效 ⇒ ⇒ 不能做「自动挑空闲端口」。
#   容器名        llm-gateway-211-<slot>
#   nginx         /etc/nginx/conf.d/ns-gateway-211.conf
#                 upstream ns_llm_gateway_upstream（主 server 行 = 活跃槽端口）
#
# 用法:
#   bash scripts/deploy-211.sh                 # 部署最新代码到 211（蓝绿）
#   bash scripts/deploy-211.sh --status        # 只看探测与槽位现状，不改动
#   bash scripts/deploy-211.sh --start-secondary  # 起双活副节点（traffic-only，端口 8784）
#   bash scripts/deploy-211.sh --stop-secondary   # 停副节点并收缩回单活（常规部署前必做）
#   bash scripts/deploy-211.sh --rollback a    # 用已保留的 a 槽回滚，目标也可选 b
#   bash scripts/deploy-211.sh --stop          # 停掉两个槽（容器保留可 start）
#   bash scripts/deploy-211.sh --redis-db 9    # 引擎参数原样转发
#   bash scripts/deploy-211.sh --dry-run       # 打印目标合同 JSON
#   bash scripts/deploy-211.sh --force         # 转交引擎：目标机锁恢复（陈旧锁判定后抢回；引擎 deploy_lib lock_recover_remote）
#
#   发布凭据优先使用调用方设置的 DD_ADMIN_PASSWORD 或 DD_ADMIN_CREDENTIALS_FILE。
#   默认从 SSH 目标的 ~/.llm-gateway-211.env 读取，缺失时回退到本机同名文件。
#
# ── 双通道 ssh（2026-11-12 内外网双位置轮）──────────────────────────────
#   211 有两条 ssh 通道（~/.ssh/config）：
#     · 内网/路由  211      → 192.168.31.211（31 网段直连；从外网/其他网段走
#       lan-router-100 时**不通**——CGNAT 出口 + netbird 常态 Connecting）
#     · mesh 中继  211-mesh → 100.106.67.198（netbird relay，外网可用；
#       首次 ssh 握手 15~20s，`ConnectTimeout` 必须 ≥ 15）
#   通道选择（优先级从高到低）：
#     1. 显式环境变量 DD_SSH_TARGET=<别名>（原样生效，最高优先）
#     2. 显式参数 --via-mesh（强制走 211-mesh）
#     3. 自动探测：内网别名 ping 通（<3s）⇒ 用内网；否则 ⇒ 回落 mesh
#   ★ 通道只影响 **ssh 怎么连**；DD_HOST（192.168.31.211）是目标机自身的
#     LAN 地址，公网复验/goacos 注册照旧用它 —— 两条通道下**都不变**。
#   ★ 探测通过的通道会打印到日志（"ssh 通道: ..."），排查时先看这一行。
#
# 前端: **不需要手工预构建**。引擎在**部署机**侧（--via 分支）先跑
#   scripts/lib/node-pm.sh 的包管理器决策 → 必要时按 lockfile 装依赖 →
#   pnpm build web / pnpm build web-mobile → 再判产物新鲜度 → 随 tar 上树
#   → 种子进**候选槽专属**目录 → 绑定挂载到容器 /app/web/dist 与
#   /app/web-mobile/dist。历史口径是「运维先手工 build，脚本只校验」，
#   漏了就整次部署被「web/dist 陈旧」拦死（2026-10-22 实测），更坏的是
#   带逃生舱硬闯 ⇒ 线上是旧 SPA 而部署显示成功。
#   逃生舱: DD_SKIP_WEB_BUILD=1 跳过构建（新鲜度门仍照常判定）；
#           DD_ALLOW_STALE_WEB=1 放行陈旧/缺失（纯 API 形态，站点根路径
#           会退化成一段版本 JSON —— 不建议）。
#
# 基础镜像默认（可覆盖）:
#   DD_BASE_REGISTRY=registry-211.itestu.cn
#   DD_GO_BASE_IMAGE=$DD_BASE_REGISTRY/lang-base/kx-base-golang:1.27.4-alpine-amd64
#   DD_RUNTIME_BASE_IMAGE=$DD_BASE_REGISTRY/lang-base/alpine:3.22-amd64
#
# 本地镜像构建（2026-12-21 起默认开启，DD_LOCAL_IMAGE_BUILD=1）:
#   部署机本地 Docker 用 linux/amd64 构建 Go 二进制（CGO=1、vendor、持久
#   GOCACHE=.build-local/.gocache-linux-amd64）+ Dockerfile.prebuilt 打包运行时
#   镜像（context 只有二进制/web/dist/config.example.yaml，不含 .env*），
#   只上传镜像 tar.gz + 远端引擎最小载荷；211 上 docker load 并校验
#   sha256/镜像 ID/平台后直接起槽。
#   本地基础镜像默认：Go 构建镜像 kx-base/golang:1.27.4-alpine-amd64（缺失则
#   golang:1.27.4-alpine），运行时镜像 alpine:3.22；可用
#   DD_LOCAL_GO_BASE_IMAGE / DD_LOCAL_RUNTIME_BASE_IMAGE 覆盖。
#   回退旧路径（整仓同步 + 211 上 docker build 根 Dockerfile）：DD_LOCAL_IMAGE_BUILD=0。
#
# 等价于:
#   bash scripts/deploy-seamless-docker.sh --via 192.168.31.211 [args...]
# =====================================================================
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# ── bash 版本前置检查（2026-11-02 12h 审计轮 R6）────────────────────────
#
# 本脚本与它调起的 scripts/deploy-test-gate.sh 都要求 bash ≥ 4：
# 闸门文件头声明 `# requires-bash: 4`，内部第 139-140 行用 `declare -A`
# 关联数组。macOS 自带的 /bin/bash 是 **3.2** ⇒ `declare -A` 必报
# `declare: -A: invalid option`。
#
# ★ 为什么必须**在这里**拦，而不是让闸门自己报：
#   `${BASH:-bash}` 继承调用方的解释器，这解决了「用 bash5 跑 deploy-211.sh
#   却把闸门降回系统 bash」那个问题；但**调用方自己**用文档写的
#   `bash scripts/deploy-211.sh` 启动时，$BASH 就是 /bin/bash（3.2）
#   ⇒ 继承下来还是 3.2 ⇒ 闸门在**开跑之前**就死在一行 `declare -A` 上
#   ⇒ 报错来自**另一个脚本**、不提示「用 bash5 跑」⇒ 运维看到的是一个
#   看不懂的错误（2026-11-01 18:2x 首次实测就是这样 RC≠0 中止在闸门行）。
#
#   ⇒ 在最前面拦一次，给出**可执行的下一步**（本机 bash5 的真实路径）。
#
# 退出码 78（EX_CONFIG）：配置错误，与「闸门测试红」的退出码区分开。
if (( BASH_VERSINFO[0] < 4 )); then
  # ★★★ **当场探测本机真实可用的 bash ≥ 4**（★ 2026-12-01 实测修 ★★★
  #   ★ 起因：★ 下面提示里写的 `~/sdk/bash5/bin/bash` **在本机并不存在**
  #     ⇒ ★ 运维照着提示敲 ⇒ **exit 127（命令找不到）** ⇒ ★ 而用 macOS 自带的
  #       /bin/bash 启动 ⇒ 会被本守卫拦成 **exit 78** ⇒ ⇒ ★ **两条路都走不通**
  #       （★ 本机真 bash5 在 /opt/homebrew/bin/bash ＝ 5.3.9 ★）
  #   ⇒ ⇒ ★ 提示必须给出**当场验证过「存在且版本 ≥ 4」**的那个路径，
  #       而不是打一个可能不存在的路径（★ 守卫的价值是「给出可执行的下一步」★）。
  _bash5_hint=""
  for _c in /opt/homebrew/bin/bash /usr/local/bin/bash "$HOME/sdk/bash5/bin/bash"; do
    [[ -n "$_c" && -x "$_c" ]] || continue
    if "$_c" -c '(( BASH_VERSINFO[0] >= 4 ))' 2>/dev/null; then _bash5_hint="$_c"; break; fi
  done
  cat >&2 <<EOF
[deploy-211] 需要 bash >= 4，当前是 ${BASH_VERSION:-未知}（${BASH:-bash}）

  原因：scripts/deploy-test-gate.sh 声明 \`# requires-bash: 4\`，内部用
  \`declare -A\` 关联数组；bash 3.2（macOS 自带 /bin/bash）不支持它。

  macOS 上的正确用法（用本机已装的 bash5）：
    ${_bash5_hint:-~/sdk/bash5/bin/bash} scripts/deploy-211.sh [args...]

  Linux 上 /bin/bash 已 >= 4，直接 bash scripts/deploy-211.sh 即可。
EOF
  exit 78
fi

# =====================================================================
# ── DD_CLEAN_WORKTREE=1：从**干净工作树**部署（2026-12-22 部署难度轮）──
# =====================================================================
# ★ 为什么要它：共享仓的主工作树常年带着**别的会话**的未提交改动（实测
#   2026-12-22：web/src/** 共 27 个已改文件 + 1 个未跟踪文件）⇒ 直接在主树
#   部署 ⇒ 这些改动会被一起构建、一起上线（前端产物来自脏树）⇒ 运维只有两条路：
#   ① 手工建干净工作树（要记 3 步：git worktree add + 两个 node_modules 符号
#      链接 + .build-local 符号链接）—— 门槛高、极易漏步骤（漏了 .build-local
#      会在容器里报 `mkdir /src/.build-local: file exists`，报错完全指不到真因）；
#   ② 冒险带着别人的半成品上线。
# ⇒ 本开关让脚本把①做完，调用方一条命令即可：
#   ① git worktree add --detach <临时目录> HEAD（干净树，不含任何未提交改动）
#   ② 把主仓的 .build-local 以**符号链接**指向主仓（★ **不链 node_modules** ★
#      —— 真机实测 2026-12-22 12:23:39：node_modules 链过去之后，干净树里的
#      `pnpm install` 会**穿透符号链接**去改写**主仓**的 node_modules
#      （日志原话：`Recreating /Users/.../llm-gateway-go/web/node_modules`）
#      ⇒ 部署动到了别的会话正在用的依赖目录 ⇒ 8fb774d86b 起已**只链 .build-local**，
#      依赖让干净树自己装（pnpm store 命中时 1~2s）。
#      —— 方向必须是「工作树 → 主仓」：工作树被清理时不会带走主仓的
#      东西；反过来（主仓 → 工作树）会让主仓留下指向临时目录的断链
#      （2026-12-21 实测踩过：21 个断链把前端构建炸在部署最末段）。
#   ③ 在干净树里跑本脚本（DD_CLEAN_WORKTREE_ACTIVE=1 ⇒ 不递归）
#   ④ 结束后清理工作树（git worktree remove --force + prune）
# ⇒ 逃生舱：DD_CLEAN_WORKTREE=0（**默认不开**）⇒ 行为与改动前逐字相同。
# ★ 位置：在**任何实质动作之前**（凭据读取 / 漂移预检 / 测试闸门都在干净树里
#   跑，避免在主树上白跑一遍闸门再在干净树里跑第二遍）。
if [[ "${DD_CLEAN_WORKTREE:-0}" == "1" && -z "${DD_CLEAN_WORKTREE_ACTIVE:-}" ]]; then
  _dd_cwt_repo="$(git -C "$SCRIPT_DIR" rev-parse --show-toplevel 2>/dev/null || printf '')"
  if [[ -z "$_dd_cwt_repo" ]]; then
    echo "[deploy-211] DD_CLEAN_WORKTREE=1 需要一个 git 工作树（当前 $SCRIPT_DIR 不是 git 仓库）⇒ 改用主树部署" >&2
  else
    _dd_cwt_sha="$(git -C "$_dd_cwt_repo" rev-parse --short HEAD 2>/dev/null || printf 'unknown')"
    _dd_cwt_dir="${DD_CLEAN_WORKTREE_DIR:-${TMPDIR:-/tmp}/lgw-clean-wt-${_dd_cwt_sha}-$$}"
    echo "[deploy-211] 干净工作树模式：${_dd_cwt_dir}（sha=${_dd_cwt_sha}）" >&2
    if ! git -C "$_dd_cwt_repo" worktree add --detach "$_dd_cwt_dir" HEAD >/dev/null 2>&1; then
      echo "[deploy-211] 建干净工作树失败（${_dd_cwt_dir}）⇒ 回退主树部署" >&2
    else
      # ── 复用主仓的重资产，但**只做单向链接** ──
      # ★ 只链 `.build-local`（Go 编译缓存 + 产物目录）——**不链 node_modules**。
      #   真机实测（2026-12-22 12:23:39）：node_modules 链过去之后，干净树里的
      #   `pnpm install` 会**穿透符号链接**去改写**主仓**的 node_modules
      #   （日志原话：`Recreating /Users/.../llm-gateway-go/web/node_modules`）
      #   ⇒ 部署动到了别的会话正在用的依赖目录（虽然内容等价、git 也看不到）。
      #   不链的代价很小：pnpm store 命中时安装只要 1~2s（实测），
      #   换来「部署不碰主仓依赖目录」。⇒ 依赖让干净树自己装，缓存才共享。
      _dd_cwt_linked=""
      for _dd_cwt_rel in .build-local; do
        _dd_cwt_src="$_dd_cwt_repo/$_dd_cwt_rel"
        [[ -e "$_dd_cwt_src" ]] || continue
        # 目标位置若已存在（上次残留）⇒ 先清掉再链，避免链接失败
        if [[ -e "$_dd_cwt_dir/$_dd_cwt_rel" || -L "$_dd_cwt_dir/$_dd_cwt_rel" ]]; then
          rm -rf "$_dd_cwt_dir/$_dd_cwt_rel" 2>/dev/null || true
        fi
        if ln -s "$_dd_cwt_src" "$_dd_cwt_dir/$_dd_cwt_rel" 2>/dev/null; then
          _dd_cwt_linked="${_dd_cwt_linked} ${_dd_cwt_rel}"
        else
          echo "[deploy-211] ⚠ 链接 ${_dd_cwt_rel} 失败（继续：该资源会在干净树里重建）" >&2
        fi
      done
      echo "[deploy-211] 复用主仓：${_dd_cwt_linked:-<无>}（node_modules **不链** ⇒ 干净树自装，不改写主仓依赖）" >&2
      # ── 清理函数 + trap（★ 2026-12-22 中断演练后补）────────────────────
      #   实测：部署被中断（kill 进程树）时，下面那段「跑完再清理」**根本没机会
      #   执行** ⇒ 临时工作树与 `git worktree` 登记双双残留（实测两次演练留下
      #   2 个目录 + 2 条登记）。⇒ 装 EXIT/TERM/INT trap ⇒ 被中断也清理。
      #   （SIGKILL 仍会残留 ⇒ 那时靠 `git worktree prune` + 人工清临时目录。）
      _dd_cwt_cleanup() {
        [[ -n "${_dd_cwt_dir:-}" ]] || return 0
        git -C "${_dd_cwt_repo:-.}" worktree remove --force "$_dd_cwt_dir" >/dev/null 2>&1 || true
        git -C "${_dd_cwt_repo:-.}" worktree prune >/dev/null 2>&1 || true
        if [[ -d "$_dd_cwt_dir" ]]; then
          rm -rf "$_dd_cwt_dir" 2>/dev/null || true
        fi
      }
      trap '_dd_cwt_cleanup' EXIT
      trap 'trap - TERM INT; _dd_cwt_cleanup; exit 143' TERM INT
      # ── 在干净树里跑本脚本（子 shell 而非 exec：exec 会替换进程 ⇒ 无法清理）──
      # ★ 子 shell 的非 0 返回码必须用 `|| _dd_cwt_rc=$?` 兜住：set -e 下裸写
      #   `(...); _dd_cwt_rc=$?` 会在子 shell 返回非 0 时**直接退出整个脚本**，
      #   部署失败会连同清理一起跳过（工作树与 git 登记都留成残留）。
      _dd_cwt_rc=0
      (
        cd "$_dd_cwt_dir" || exit 9
        DD_CLEAN_WORKTREE_ACTIVE=1 \
        DD_CLEAN_WORKTREE_ROOT="$_dd_cwt_dir" \
        DD_CLEAN_WORKTREE_REPO="$_dd_cwt_repo" \
          "${BASH:-bash}" scripts/deploy-211.sh "$@"
      ) || _dd_cwt_rc=$?
      _dd_cwt_cleanup
      trap - EXIT TERM INT
      # ── 清理：worktree remove 失败时（目录已被系统清理等）再 prune 一次登记 ──
      git -C "$_dd_cwt_repo" worktree remove --force "$_dd_cwt_dir" >/dev/null 2>&1 || true
      git -C "$_dd_cwt_repo" worktree prune >/dev/null 2>&1 || true
      if [[ -d "$_dd_cwt_dir" ]]; then
        rm -rf "$_dd_cwt_dir" 2>/dev/null || true
      fi
      echo "[deploy-211] 干净工作树已清理（rc=${_dd_cwt_rc}）" >&2
      exit "$_dd_cwt_rc"
    fi
  fi
fi

# 蓝绿两槽的固定发布端口：**必须在这里定义**（而不是等到下面的「主机信息」块）——
# 因为 `--dry-run` 的合同 JSON 在参数分派段就要打印这两个端口
# ⇒ ⇒ 定义晚了，dry-run 会报旧端口 ⇒ ⇒ 合同与实际不一致。
# ⚠ b 槽 = 8783 而**不是 8782**：8782 已被同机另一个产品
#   （ai-session-manager-asm-1，docker compose）占用 ⇒ 候选槽在 8782 上起不来
#   （`Bind for 127.0.0.1:8782 failed: port is already allocated`）。
#   ★ 端口必须静态：引擎靠 nginx upstream 的端口反推活跃槽（dd_active_slot），
#   动态端口会让「谁是活跃槽」判定失效 ⇒ 切流方向可能反了。
export DD_SLOT_A_PORT="${DD_SLOT_A_PORT:-8781}"
export DD_SLOT_B_PORT="${DD_SLOT_B_PORT:-8783}"

# ── ssh 双通道变量：**必须在这里定义**（与上方槽位端口同理）────────────
#   --dry-run 的合同 JSON 在参数分派段就要打印解析出的 ssh 通道 ⇒ 通道解析
#   （_dd_resolve_ssh_channel）会读这三个变量 ⇒ 若定义在下方「主机信息」块，
#   dry-run 会撞 set -u 未绑定变量直接死（2026-11-12 实测 rc=1）。
#   · 211      → 192.168.31.211：31 网段直连；外网/其他网段常态不通
#   · 211-mesh → 100.106.67.198：netbird relay，外网可用（ssh 握手 15~20s）
#   ★ 通道只影响 **ssh 怎么连**；DD_HOST 是目标机自身 LAN 地址（公网复验/
#     goacos 注册用），两条通道下都不变。
export DD_SSH_TARGET="${DD_SSH_TARGET:-}"
export DD_SSH_MESH_TARGET="${DD_SSH_MESH_TARGET:-211-mesh}"
export DD_HOST="${DD_HOST:-192.168.31.211}"

# Password authentication is never used by the canonical deploy path. Clear a
# stale inherited value so unrelated shell configuration cannot block a key-only
# deployment or leak into child processes.
unset SSHPASS

# Parse literal KEY=value records. Sourcing the file would interpret shell
# metacharacters in the credential and let unrelated keys change deployment.
_dd_load_admin_credentials() {
  local line key
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    [[ "$line" == *=* ]] || continue
    key="${line%%=*}"
    case "$key" in DD_ADMIN_USER|DD_ADMIN_PASSWORD) ;; *) continue ;; esac
    if [[ -z "${!key:-}" ]]; then
      export "$line"
    fi
  done
}

_dd_resolve_admin_credentials() {
  local file="${DD_ADMIN_CREDENTIALS_FILE:-$HOME/.llm-gateway-211.env}" credentials
  if [[ -z "${DD_ADMIN_PASSWORD:-}${DD_ADMIN_CREDENTIALS_FILE:-}" ]] &&
    credentials="$(ssh -o BatchMode=yes -n -o PreferredAuthentications=publickey -o ConnectTimeout=20 "$DD_SSH_TARGET" '
      file="$HOME/.llm-gateway-211.env"
      [ -f "$file" ] && [ ! -L "$file" ] &&
        [ "$(stat -c "%u:%a" "$file")" = "$(id -u):600" ] &&
        grep -q "^DD_ADMIN_PASSWORD=." "$file" &&
        sed -n "/^DD_ADMIN_USER=/p; /^DD_ADMIN_PASSWORD=/p" "$file"
    ')"; then
    _dd_load_admin_credentials <<<"$credentials"
    echo "[deploy-211] 已读取 211 上的部署凭据（SSH 公钥认证）" >&2
  elif [[ -f "$file" ]]; then
    _dd_load_admin_credentials <"$file"
  fi
  if [[ -z "${DD_ADMIN_PASSWORD:-}" ]]; then
    echo "[deploy-211] 缺少 V2 对账验收凭据，请核对 211 的 ~/.llm-gateway-211.env 或 DD_ADMIN_CREDENTIALS_FILE" >&2
    return 1
  fi
}

# scripts/deploy-lib is a repo-relative symlink that dangles in temporary
# worktrees (/private/tmp/lgw-merge-*); resolve the SSOT robustly instead of
# sourcing through it (env preset → link target → $HOME default, same order
# as _shared-lib.sh; 2026-10-07 audit round F2).
# shellcheck source=deploy-lib-resolve.sh
source "$SCRIPT_DIR/deploy-lib-resolve.sh"
# shellcheck source=deploy-lib/parse-wrapper-flags.sh
source "$AIAN_DEPLOY_LIB/parse-wrapper-flags.sh"

# Strip operator-level recovery flags before delegating. The seamless
# orchestrator owns recovery of all lock layers and then reacquires them.
FORCE_UNLOCK=0
ARGS=()
extract_force_unlock FORCE_UNLOCK ARGS "$@"

# bash 3.2 + set -u: empty-array "${ARGS[@]}" / "${ARGS[*]}" expansions die as
# unbound — guard by count (no-arg `bash scripts/deploy-211.sh` path).

# =====================================================================
# ── --via-mesh / 通道解析（2026-11-12 内外网双位置轮）──────────────────
#   ★ 定义在参数分派（--dry-run）**之前**：dry-run 的合同 JSON 也要带通道。
#   211 有两条 ssh 通道（~/.ssh/config）：
#     · 内网/路由  211      → 192.168.31.211（31 网段直连；从外网/其他网段走
#       lan-router-100 时**不通**——CGNAT 出口 + netbird 常态 Connecting）
#     · mesh 中继  211-mesh → 100.106.67.198（netbird relay，外网可用；
#       首次 ssh 握手 15~20s，全局 ConnectTimeout=120s 已覆盖）
#   优先级：显式 DD_SSH_TARGET > --via-mesh > 自动探测（ping 内网 3s）。
#   ★ 通道只影响 **ssh 怎么连**；DD_HOST（192.168.31.211）是目标机自身的
#     LAN 地址，公网复验/goacos 注册照旧用它 —— 两条通道下**都不变**。
DD_FORCE_MESH=0
if [[ " ${ARGS[*]+${ARGS[*]}} " == *' --via-mesh '* ]]; then
  DD_FORCE_MESH=1
  _dd_args2=()
  for _dd_arg in ${ARGS[@]+"${ARGS[@]}"}; do
    [[ "$_dd_arg" == "--via-mesh" ]] && continue
    _dd_args2+=("$_dd_arg")
  done
  ARGS=("${_dd_args2[@]+"${_dd_args2[@]}"}")
fi

_dd_resolve_ssh_channel() {
  # ① 显式 DD_SSH_TARGET（调用方 export 过）最高优先 —— 原样生效。
  if [[ -n "${DD_SSH_TARGET:-}" ]]; then
    echo "[deploy-211] ssh 通道: ${DD_SSH_TARGET}（DD_SSH_TARGET 显式指定）" >&2
    return 0
  fi
  # ② --via-mesh：强制 mesh（探测失败也用它，让 ssh 自己报错——显式语义）。
  if [[ "${DD_FORCE_MESH:-0}" == "1" ]]; then
    DD_SSH_TARGET="$DD_SSH_MESH_TARGET"
    export DD_SSH_TARGET
    echo "[deploy-211] ssh 通道: ${DD_SSH_TARGET}（--via-mesh 显式指定）" >&2
    return 0
  fi
  # ③ 自动探测：内网别名 ping 得通（3s 内）⇒ 内网；否则回落 mesh。
  #   ★ macOS ping 用 -t <秒>；Linux ping 用 -W <秒>——按平台给参数。
  local _ping_ok=0
  if [[ "$(uname -s)" == "Darwin" ]]; then
    ping -c 1 -t 3 "$DD_HOST" >/dev/null 2>&1 && _ping_ok=1
  else
    ping -c 1 -W 3 "$DD_HOST" >/dev/null 2>&1 && _ping_ok=1
  fi
  if [[ "$_ping_ok" == "1" ]]; then
    DD_SSH_TARGET="${DD_SSH_INTERNAL_TARGET:-211}"
    export DD_SSH_TARGET
    echo "[deploy-211] ssh 通道: ${DD_SSH_TARGET}（内网直连探测通过）" >&2
  else
    DD_SSH_TARGET="$DD_SSH_MESH_TARGET"
    export DD_SSH_TARGET
    echo "[deploy-211] ssh 通道: ${DD_SSH_TARGET}（内网 ${DD_HOST} ping 不通 ⇒ 回落 mesh 中继）" >&2
  fi
}

if (( ${#ARGS[@]} > 0 )); then
  for arg in "${ARGS[@]}"; do
    [[ "$arg" == --help || "$arg" == -h ]] && { sed -n '2,47p' "$0"; exit 0; }
  done
  if [[ " ${ARGS[*]} " == *' --dry-run '* ]]; then
    # 211 是 Docker 形态的**蓝绿**部署：两个槽各绑一个固定端口，活跃槽由
    # nginx upstream 实际指向的端口决定（事实优先于状态文件）。
    # ⚠ 端口从下面的 export 读，**不写死字面量** ⇒ 改了 DD_SLOT_*_PORT 时
    #   dry-run 的合同 JSON 不会继续报旧端口（否则合同与实际不一致）。
    # ★ 2026-11-12：合同里带上实际解析出的 ssh 通道（双通道轮）——
    #   dry-run 是「先看清要走哪条路」的工具，通道恰恰是这条路的一部分；
    #   探测不额外耗时（ping 3s 上限），不影响 dry-run 的轻量语义。
    _dd_resolve_ssh_channel
    printf '{"target":"211","ssh_channel":"%s","slot_a_port":"%s","slot_b_port":"%s","active_slot":null,"candidate_slot":null}\n' \
      "${DD_SSH_TARGET}" "${DD_SLOT_A_PORT:-8781}" "${DD_SLOT_B_PORT:-8783}"
    exit 0
  fi
fi

# =====================================================================
# ── SSH 通道解析（所有执行路径都需要）────────────────────────────────
# 在任何使用 DD_SSH_TARGET 的代码之前完成通道解析（包括 --doctor、凭据
# 读取、以及最终的 deploy-seamless-docker.sh 调用）。
# ★ dry-run 路径已在上方 272-284 行单独处理（带 exit 0）。
# =====================================================================
_dd_resolve_ssh_channel

if [[ $FORCE_UNLOCK -eq 1 ]]; then
  # ★ 订正（2026-11-02 12h 审计轮 R7）：本段原先写的是「211 部署无部署锁
  # ……接受但无操作」——**那句话与事实相反**：
  #   · 引擎**确实**拿每目标本地部署锁（scripts/deploy-lib/lock.sh:112
  #     ⇒ \${LOCK_TMP_ROOT}/kx-llm-gateway-deploy-<target>.lock；
  #     scripts/deploy-seamless-docker.sh:494 lock_acquire_local）；
  #   · 而引擎此前**没有任何 --force 处理** ⇒ --force 到不了引擎
  #     （这里就被 extract_force_unlock 剥掉了）⇒ 它**既不能**恢复、也**不能**
  #     重建任何锁。
  #   ⇒ 陈旧的 mkdir 形态锁（macOS 无 flock(1)，SIGKILL 会留下目录）
  #     会让 211 部署以 rc=75 卡住，而运维被告知的「--force 无需也无效」
  #     恰好让人以为「没有锁这回事」⇒ 排查方向被带偏。
  #
  # ★ 第二十轮（F-21）修法：与 154/245 **同款**（deploy-154.sh:70-72）
  #   —— extract_force_unlock 只负责**剥掉**（免得引擎报 unknown argument），
  #   由本外壳**加回** --force 转交引擎，由引擎在**部署机侧**恢复陈旧锁。
  #   ⇒ 引擎侧新增的 --force **默认关** ⇒ 不传时行为与改动前**逐字相同**。
  ARGS+=(--force)
  echo "[deploy-211] --force：已转交引擎（恢复陈旧的 211 本地部署锁；活的持有者一律不硬抢）" >&2
  echo "[deploy-211]   （\${LOCK_TMP_ROOT:-/tmp}/kx-llm-gateway-deploy-211.lock）" >&2
  # ★ 2026-11-05（12h 审计轮 · D-1）：--force 还会尝试恢复**目标机**上的锁。
  #   ★ 那把锁里的 pid 是**部署机侧**的 pid ⇒ 跨机器时本机判活【无效】
  #   ⇒ ⇒ 跨机来源的锁现在**一律拒绝自动回收**（fail-closed）⇒ 需人工确认后设 DD_FORCE_FOREIGN_LOCK=1。
  echo "[deploy-211]   ★ 目标机侧锁：跨机器来源的锁无法在本机判活 ⇒ 不自动回收；确认持有者已死后可设 DD_FORCE_FOREIGN_LOCK=1。" >&2
fi

# 透传健康探针超时：与 deploy-154/245 同一族标准（PROBE_TIMEOUT_SECS）。
# 211 的就绪等待是引擎内 curl 轮询（容器首启 ensure 链 + 前端种子挂载，
# 默认 240s），调用方可覆盖，引擎按 2s 步进取半作为轮次上限。
# ★ 2026-11-28：从 120s 延长到 240s，以覆盖 211 环境 discovery 阶段实测
#   耗时（正常容器 2分44秒，包含 1947 个模型的 upsert）。
export PROBE_TIMEOUT_SECS="${PROBE_TIMEOUT_SECS:-240}"

# =====================================================================
# 211 主机信息（引擎的全部主机相关输入都在这里）
# =====================================================================
export DD_TARGET="211"
export DD_REQUIRE_REQUEST_METRICS=1
# The candidate report gate uses the existing deployment admin credentials.
export LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED=true
# ssh 目标与探测 IP 分开：ssh 走别名（~/.ssh/config 里带 User/Port/密钥），
# 探测 IP 用于切流后的公网复验（--resolve 到 211 的 LAN 443 监听）。
# ★ DD_SSH_TARGET / DD_SSH_MESH_TARGET / DD_HOST 三个通道变量**已定义在文件头**
#   （dry-run 合同需要）——此处不再重复 export（重复 export 是无害的，但会
#   诱导「在两处各改一份默认值」的漂移，2026-11-12 双通道轮收口时删）。
export DD_STATE_DIR="${DD_STATE_DIR:-/opt/llm-gateway-go-211}"
export DD_REMOTE_ROOT="${DD_REMOTE_ROOT:-/root/llm-gateway-go-211}"
export DD_NETWORK="${DD_NETWORK:-llm-gateway-net}"
# ★ 蓝绿两槽的固定发布端口（槽位与端口绑定，活跃槽由 nginx upstream 判定）
#   **定义在文件头**（set -euo pipefail 之后）—— `--dry-run` 的合同 JSON 在
#   参数分派段就要打印它们 ⇒ 定义在这里会报旧端口 ⇒ 合同与实际不一致。
export DD_CONTAINER_PREFIX="${DD_CONTAINER_PREFIX:-llm-gateway-211}"
export DD_IMAGE="${DD_IMAGE:-llm-gateway-211}"
# ★ 2026-12-21（本地镜像构建轮）：默认在部署机本地 Docker 构建目标环境
#   linux/amd64 运行镜像（Go CGO=1 + 前端产物打包）→ 只上传镜像归档 + 最小
#   部署载荷 → 211 上 docker load 校验后直接起槽；不再在 211 上重复 npm/go
#   构建、也不再把整仓 tar 上去。
#   回退旧路径（整仓同步 + 211 上 docker build Dockerfile）：DD_LOCAL_IMAGE_BUILD=0。
export DD_LOCAL_IMAGE_BUILD="${DD_LOCAL_IMAGE_BUILD:-1}"
export DD_GW_DATA_ROOT="${DD_GW_DATA_ROOT:-/opt/kaixuan/data/llm-gateway}"
export DD_NGINX_CONF="${DD_NGINX_CONF:-/etc/nginx/conf.d/ns-gateway-211.conf}"
export DD_NGINX_UPSTREAM="${DD_NGINX_UPSTREAM:-ns_llm_gateway_upstream}"
export DD_DOMAIN="${DD_DOMAIN:-llm.itestu.cn}"
export DD_PG_DB="${DD_PG_DB:-llm_gateway}"
export DD_PG_USER="${DD_PG_USER:-llm_gateway}"
export DD_REDIS_DB_START="${DD_REDIS_DB_START:-15}"
export DD_REDIS_DB_END="${DD_REDIS_DB_END:-0}"

# ★ 2026-12-18 P1-3：211 稳态是「主槽 + 副节点」双副本 ⇒ 默认声明 2 个副本，
# 让主槽连接池也按副本分摊（此前只有副节点声明 REPLICA_COUNT ⇒ 主槽吃满单副本
# 上限，双副本总预算 ≈ 主槽满额 + 副节点 10）。
# 覆盖方式：调用方 export DD_REPLICA_COUNT=<N>；或直接改主槽 env 的
# LLM_GATEWAY_REPLICA_COUNT（引擎跨部署保留，且优先于本默认）。
export DD_REPLICA_COUNT="${DD_REPLICA_COUNT:-2}"

# ★ goacos（服务注册表）—— 切流时**同步**登记活跃槽的发布口。
#   注册表记的是「此刻发布在哪」；只切 nginx upstream 会让注册表留着旧槽的口
#   ⇒ 消费方（编排台 /api/verify）把活着的网关读成不健康（实测 2026-11-02 的假阴性）。
#   ⇒ 由引擎的 dd_switch_upstream 一并完成（见 deploy-seamless-docker.sh 的 GOACOS-REGISTER 块）。
#   ★ DD_GOACOS_IP 用**消费方地址**（211 的 LAN 口），不是容器的 0.0.0.0 发布口。
# ★ 2026-11-03 实测修：默认地址**不能是 loopback**。211 的 goacos 容器把 8848
#   发布在可路由地址 100.106.67.198 上（`docker inspect goacos` 的 HostIp），
#   **不在 127.0.0.1 上** ⇒ 旧默认 http://127.0.0.1:8848 连不上 ⇒ 每次部署的
#   「切流 ⇒ 同步登记注册表」都**静默失败**（引擎只 warn）⇒ 注册表仍指着已停的
#   旧槽口 ⇒ 消费方把活着的网关读成不健康（引擎注释里记的 2026-11-02 假阴性）。
export DD_GOACOS_ADDR="${DD_GOACOS_ADDR:-http://100.106.67.198:8848}"
export DD_GOACOS_IP="${DD_GOACOS_IP:-${DD_HOST:-192.168.31.211}}"
export DD_GOACOS_SERVICE="${DD_GOACOS_SERVICE:-llm-gateway}"
export DD_GOACOS_NAMESPACE="${DD_GOACOS_NAMESPACE:-wm-deploy}"
export DD_GOACOS_GROUP="${DD_GOACOS_GROUP:-DEFAULT_GROUP}"
export DD_GOACOS_ENV="${DD_GOACOS_ENV:-lab-211}"

# 211 直连 docker.io 不通；基础镜像权威仓是 registry-211.itestu.cn（方案 42）。
# 入口显式钉默认值，经 --via 转发到远端，避免引擎静默回落 docker.io。
export DD_BASE_REGISTRY="${DD_BASE_REGISTRY:-registry-211.itestu.cn}"
export DD_GO_BASE_IMAGE="${DD_GO_BASE_IMAGE:-${DD_BASE_REGISTRY}/lang-base/kx-base-golang:1.27.4-alpine-amd64}"
export DD_RUNTIME_BASE_IMAGE="${DD_RUNTIME_BASE_IMAGE:-${DD_BASE_REGISTRY}/lang-base/alpine:3.22-amd64}"

# =====================================================================
# ── 通道解析执行（真实部署路径；--via-mesh 的 flag 剥离与解析函数都定义
#    在文件头参数分派段）──
#   ★ 历史缺陷留痕（2026-11-12 双通道轮收口）：本段曾有两份重复实现——
#     这份后置副本无条件 `DD_FORCE_MESH=0`，会把前一份剥 flag 时置上的 1
#     洗掉（flag 已被剥 ⇒ 后置检测永远匹配不上）⇒ `--via-mesh` 在真实部署
#     路径上静默失效（只有 dry-run 那次解析是对的）。已删除后置副本，
#     单一实现留在文件头；此处只保留调用（--doctor 与 exec 都消费 DD_SSH_TARGET）。
_dd_resolve_ssh_channel

# =====================================================================
# ★ 2026-10-23：--doctor = **只读体检**（不部署、不改配置、不 reload）。
#   回答「这台机器上的「流量 → 槽位 → 端口」绑定还是真的吗？」
#   ⇒ 211 的 nginx 把活跃槽端口**烤死**在 upstream 块里（154/245 是 include
#     生成文件 ⇒ 无此形态）⇒ 端口与槽位可以漂移 ⇒ 漂了就是 llm.itestu.cn 502。
#   ⇒ 体检脚本：scripts/ops/deploy-doctor.sh（纯只读：cat + docker ps + 读 conf）。
#   ⇒ 退出码：0 正常 / 2 脱节（需人工处置）/ 3 体检没做成（**不是**正常）。
# ⚠ 2026-10-26：`ARGS[*]` 在 no-arg 路径上是 unbound（bash 3.2 + set -u 的
#   既有坑，下方末段注释点名过同一陷阱但只守卫了最后一处）⇒ 本行同款
#   `${ARGS[*]+...}` 守卫补齐，否则 `deploy-211.sh`（无参 = 标准部署）在
#   macOS bash 3.2 上根本起不来。
if [[ " ${ARGS[*]+${ARGS[*]}} " == *' --doctor '* ]]; then
  exec "${BASH:-bash}" "$SCRIPT_DIR/ops/deploy-doctor.sh" \
    --ssh "$DD_SSH_TARGET" \
    --nginx-conf "$DD_NGINX_CONF" \
    --upstream "$DD_NGINX_UPSTREAM" \
    --slot-a "$DD_SLOT_A_PORT" \
    --slot-b "$DD_SLOT_B_PORT" \
    --data-root "$DD_GW_DATA_ROOT"
fi

# =====================================================================
# ★ 部署前的**测试闸门**（2026-10-29 审计轮补）★★
#
# ★ 为什么必须有：★ 部署**只编译、不跑测试** ⇒ ★★ **红灯也能上线** ★★
#   （★ 实证：★ 2026-10-29 那一轮的容量契约测试一直是红的，★ 而它守的正是
#   「越界不再杀请求」这条误报修复的另一半 ⇒ ★★ 闸门 = 上线前把「改动触及
#   的包」的测试跑一遍 ★★）★★
# ★ 逃生舱：★ `DD_SKIP_TEST_GATE=1`（★ 显式给，★ 不允许默默跳过）★★
# ★ 闸门在**本机**跑（★ docker + vendor ⇒ 离线可用；★ 不依赖目标机环境）★★
#
# ★★ 2026-11-01 修：`bash` → `${BASH:-bash}`（本仓三处 exec 一并同款）。
#   `scripts/deploy-test-gate.sh` 头部声明 `# requires-bash: 4`
#   （:139 `declare -A` 关联数组）⇒ **macOS 自带 bash 3.2 直接跑必红**：
#   `declare: -A: invalid option` ⇒ 闸门在**开跑之前**就死 ⇒
#   首次实测（2026-11-01 18:2x）就是这样 RC≠0 中止在闸门行。
#   ⇒ 而"用 bash5 跑 deploy-211.sh"**救不了**：本行硬写 `bash` ⇒
#     解释器被降回 PATH 里的系统 bash（3.2）⇒ **调用方的 bash 根本没被继承**。
#   ⇒ `${BASH:-bash}` = **继承调用方当前的 bash**：
#     · 调用方用 bash5（如 ~/sdk/bash5/bin/bash scripts/deploy-211.sh）
#       ⇒ 闸门与引擎都跑在 bash5 ⇒ macOS 可用；
#     · Linux 上 BASH=/bin/bash（≥4）⇒ 行为**完全不变**；
#     · BASH 未设（非交互式）⇒ 回落 `bash` ⇒ 与旧行为一致。
#   ⇒ ★ 与 scripts/deploy-test-gate.sh 的 `# requires-bash: 4` 契约配套。
# ★ 2026-11-05 效率轮：非部署模式**不跑测试闸门**。
#   闸门是「上线前」的证据（改动触及的包要绿）；而 --status / --probe-only /
#   --stop 都是**看一眼 / 停一下**，**没有「上线」这回事** ⇒ ⇒ 白付闸门的时间。
#   实测：闸门在 macOS 上约 86s（核心包 ./admin/ 单包 82s）⇒ 每次只读查询
#   白等一分半。
#   ★ 逃生舱语义不变：真正部署时仍然必跑闸门（DD_SKIP_TEST_GATE=1 才可显式跳过）。
_DD_IS_DEPLOY=1
for _dd_arg in ${ARGS[@]+"${ARGS[@]}"}; do
  case "$_dd_arg" in
    # ★ 双活副节点模式也是「只读探测/生命周期」类（不构建、不上线代码）⇒
    #   与 --status 同口径跳过测试闸门（副节点复用在役镜像，无新构建证据可言）。
    --status|--probe-only|--stop|--start-secondary|--stop-secondary|--rollback) _DD_IS_DEPLOY=0 ;;
  esac
done
if [[ "$_DD_IS_DEPLOY" == "1" ]]; then
  _dd_resolve_admin_credentials
  # ★ 2026-12-21 R1（凭据漂移预检）：构建之前先只读比对「部署凭据 vs 211
  #   users.password_hash」。退出码 3 = 漂移（提示但**不阻断**——远端引擎的
  #   admin 同步腿会覆写并写 routing_audit_log）；0 = 一致/无法判定；
  #   任何失败 fail-open，不改变部署语义。
  _dd_drift_rc=0
  "${BASH:-bash}" "$SCRIPT_DIR/ops/check-admin-credential-drift-211.sh" >&2 || _dd_drift_rc=$?
  if [[ "$_dd_drift_rc" == "3" ]]; then
    echo "[deploy-211] ⚠ 预检：部署凭据 ≠ 库内 admin 口令（漂移）——远端同步腿将覆写并留审计" >&2
  elif [[ "$_dd_drift_rc" != "0" ]]; then
    echo "[deploy-211] 预检：admin 凭据漂移检查未完成（rc=${_dd_drift_rc}），继续部署" >&2
  fi
# ★ 2026-11-23（12h 修订审计轮）：D3 部署前置门禁（deploy-pre-gate.sh）此前
#   **零调用方**（`grep -rln "deploy-pre-gate" scripts/ deploy/` 只命中它自己）
#   ⇒ 它自述的「失败时阻止部署继续」**从来不会发生**。
#   现接入本脚本，但**默认不跑**（需 DD_RUN_PRE_GATE=1 **显式**启用）——
#   ★ 理由：pre-gate 的 G2 需要 Maestro + ADMIN_PASSWORD、G3 需要 web/dist
#   且 mtime<N 分钟，而实际部署流程是「产物随 tar 上树、部署机**不构建前端**」
#   ⇒ 接成必跑会让不具备条件的部署机**恒红**，把门禁变成噪声。
#   ⇒ 「是否把 D3 设为默认必跑」属 owner 决策（见
#   docs/12小时内修订审计-2026-11-23-0707.md 的待决清单）。
#   逃生舱语义与测试闸门一致：必须**显式**给，不允许默默跳过。
if [[ "${DD_RUN_PRE_GATE:-0}" == "1" ]]; then
  "${BASH:-bash}" "$SCRIPT_DIR/deploy-pre-gate.sh"
else
  echo "[deploy-211] DD_RUN_PRE_GATE 未开启 ⇒ 跳过 D3 部署前置门禁（★ 手工预检可用：bash scripts/deploy-pre-gate.sh）" >&2
fi
"${BASH:-bash}" "$SCRIPT_DIR/deploy-test-gate.sh"
else
  echo "[deploy-211] 本次无需构建新版本，跳过构建测试闸门" >&2
fi

# bash 3.2 + set -u: the `${ARGS[@]+${ARGS[@]}}` guard keeps the no-arg path
# (empty ARGS) from dying as an unbound variable, same reason as the guard above.
exec "${BASH:-bash}" "$SCRIPT_DIR/deploy-seamless-docker.sh" --via "$DD_SSH_TARGET" "${ARGS[@]+"${ARGS[@]}"}"
