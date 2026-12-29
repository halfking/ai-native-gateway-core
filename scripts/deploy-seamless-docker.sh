#!/usr/bin/env bash
# =============================================================================
# deploy-seamless-docker.sh — Docker 形态的蓝绿无缝部署引擎（主机无关）
# =============================================================================
# 定位：与 deploy-seamless.sh（宿主机 systemd 形态）**同款蓝绿语义**的 Docker
#      版本：把本网关以两个槽位（slot a / slot b）跑在同一台机器上，
#      候选槽先起、验收过才切 nginx upstream，失败则原路退回旧槽。
#
# ★ 为什么是这个形态（2026-10-20 211 502 事故的直接教训）：
#   旧实现是单容器形态（`docker rm -f` 旧容器 → 才做输入校验 → 才起新容器），
#   于是**任何**拆后失败都把「一次部署失败」放大成「服务下线」（502）。
#   单容器形态没有候选实例可并行 ⇒ 失败无处可退。
#   蓝绿形态天然免疫：旧槽全程在服务，候选失败只要丢掉候选即可。
#   deploy-seamless.sh（154/245）早就是这个形态，本次把它移植到 Docker 侧，
#   并把「守卫（输入检查）必须跑在拆服务之前」一并带过来。
#
# ── 蓝绿状态机 ────────────────────────────────────────────────────────────
#   槽位：a ↔ b，各绑一个固定发布端口（DD_SLOT_A_PORT / DD_SLOT_B_PORT）。
#   活跃槽记在 <data root>/run/active-slot；nginx upstream 的主 server 行
#   指向活跃槽的端口。
#   一次部署：
#     ① 前置门（前端产物新鲜度）—— 任何破坏性动作之前，失败即「本次不部署」
#     ② 构建/推送新镜像（不动任何在跑的容器）
#     ③ 种子化**候选槽专属**目录（web/dist、version.json）
#     ④ 起候选容器（候选端口），旧槽继续服务 ⇒ 零停机
#     ⑤ 验收候选：readyz(DB+Redis) / version / 网页面(HTML+入口 JS MIME)
#     ⑥ 切流：改 nginx upstream 主 server 行 → nginx -t → reload
#        → 复验公网版本身份（防「文件已切、流量未切」的半切换态）
#     ⑦ 切流成功 ⇒ 停旧槽容器（保留镜像 tag，人工可回滚）
#     任一步失败 ⇒ abort：删候选槽、切回 upstream、旧槽继续服务
#
# ── 引擎参数（usage() 打印的就是本段）──────────────────────────────────
#   --via HOST            目标机（ssh 别名/地址）；不传 = 本机模式
#   --force               ★ 恢复**陈旧**的每目标本地部署锁（默认**关**）
#                         ★ 活着的持有者一律**不硬抢**；只处理已死的持有者
#                         ★ 只在**部署机侧**生效（锁也在部署机侧）
#   --status/--probe-only  只读探测
#   --rollback a|b       启用指定槽已保留的容器并安全切流
#   --stop               整机维护停服
#   --redis-db N          固定 redis db
#
# ── 主机无关：所有主机信息由**薄外壳**用环境变量注入 ──────────────────────
#   引擎自身不含任何具体主机名。新增一台 Docker 形态的主机 = 写一个薄外壳
#   （如 scripts/deploy-211.sh）设置下列变量后 exec 本引擎，无需复制引擎。
#     DD_TARGET            目标标识（日志/容器/镜像命名用）
#     DD_HOST              目标机地址（ssh 目标）
#     DD_STATE_DIR         目标机上的状态目录（锁/密钥/claim）
#     DD_REMOTE_ROOT       目标机上的仓库同步根
#     DD_DATA_ROOT         网关数据根（bind mount 落点）
#     DD_SLOT_A_PORT       槽 a 发布端口
#     DD_SLOT_B_PORT       槽 b 发布端口
#     DD_CONTAINER_PREFIX  容器名前缀（实际容器名 = <prefix>-<slot>）
#     DD_IMAGE             应用镜像名
#     DD_NETWORK           docker 网络名
#     DD_NGINX_CONF        nginx 配置文件（切流改这里）
#     DD_NGINX_UPSTREAM    nginx upstream 块名
#     DD_DOMAIN            公网域名（切流后验版本身份用）
#     DD_PG_* / DD_REDIS_* 数据库与缓存的复用口径
#     DD_BASE_REGISTRY / DD_GO_BASE_IMAGE / DD_RUNTIME_BASE_IMAGE 基础镜像
#   全部有默认值；外壳显式注入的优先（env > 默认）。
#
# 用法（通常由薄外壳调用）：
#   bash scripts/deploy-seamless-docker.sh                 # 部署
#   bash scripts/deploy-seamless-docker.sh --status        # 只看探测结果，不改动
#   bash scripts/deploy-seamless-docker.sh --stop          # 停掉两个槽的容器
#   bash scripts/deploy-seamless-docker.sh --via <host>    # 从部署机远程执行
#
# 密钥落点（不进仓库）：$DD_STATE_DIR/env/gateway.env（chmod 600）
# =============================================================================
set -euo pipefail

# ── 主机信息（由薄外壳注入；此处只给默认值）─────────────────────────────
DD_TARGET="${DD_TARGET:-docker}"
DD_HOST="${DD_HOST:-}"
DD_STATE_DIR="${DD_STATE_DIR:-/opt/llm-gateway-go-docker/$DD_TARGET}"
DD_REMOTE_ROOT="${DD_REMOTE_ROOT:-$DD_STATE_DIR/src}"
DD_NETWORK="${DD_NETWORK:-llm-gateway-net}"
# 蓝绿两槽的固定发布端口：槽位与端口是**绑定**的，活跃槽由状态文件记录。
DD_SLOT_A_PORT="${DD_SLOT_A_PORT:-8781}"
DD_SLOT_B_PORT="${DD_SLOT_B_PORT:-8782}"
DD_CONTAINER_PREFIX="${DD_CONTAINER_PREFIX:-llm-gateway-$DD_TARGET}"
DD_IMAGE="${DD_IMAGE:-llm-gateway-$DD_TARGET}"
DD_GW_IMAGE="${DD_GW_IMAGE:-$DD_IMAGE}"
DD_GW_DATA_ROOT="${DD_GW_DATA_ROOT:-/opt/kaixuan/data/llm-gateway}"
# 兼容旧变量名（DD_GW_PORT）：单机形态的历史写法。
DD_GW_PORT="${DD_GW_PORT:-$DD_SLOT_A_PORT}"
DD_PG_DB="${DD_PG_DB:-llm_gateway}"
DD_PG_USER="${DD_PG_USER:-llm_gateway}"
# 「调用方显式钉死」与「默认值」必须分开记：选谁 PG 的第一优先级是显式指定，
# 若把默认名 kx-pg17-columnar 也当成显式值，自管实例会永远压过任何真候选。
if [[ -n "${DD_PG_CONTAINER:-}" ]]; then DD_PG_CONTAINER_PINNED=1; else DD_PG_CONTAINER_PINNED=0; fi
DD_PG_CONTAINER="${DD_PG_CONTAINER:-kx-pg17-columnar}"
DD_PG_IMAGE="${DD_PG_IMAGE:-kx-pg17-columnar:17}"
DD_REDIS_CONTAINER="${DD_REDIS_CONTAINER:-llm-gateway-redis}"
DD_REDIS_IMAGE="${DD_REDIS_IMAGE:-redis:7-alpine}"
DD_PGCOLUMNAR_VER="${DD_PGCOLUMNAR_VER:-v1.0-alpha4}"
# 库号倒排：上界默认 15（Redis 默认 16 库的最大编号），下界 0
DD_REDIS_DB_START="${DD_REDIS_DB_START:-15}"
DD_REDIS_DB_END="${DD_REDIS_DB_END:-0}"
# nginx 切流：改 upstream 块里主 server 行的 127.0.0.1:<port>
DD_NGINX_CONF="${DD_NGINX_CONF:-/etc/nginx/conf.d/ns-gateway-${DD_TARGET}.conf}"
DD_NGINX_UPSTREAM="${DD_NGINX_UPSTREAM:-ns_llm_gateway_upstream}"
DD_DOMAIN="${DD_DOMAIN:-}"

DD_REPO_ROOT="${LLM_GATEWAY_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
# ★ upstream 端口读写判定脚本的路径：**按引擎自身所在目录解析**（scripts/ops/…），
#   而不是 DD_REPO_ROOT —— 后者可被 LLM_GATEWAY_ROOT 覆盖成别处 ⇒ 脚本就找不到了。
#   远端形态：引擎跑在 $DD_REMOTE_ROOT/scripts/ ⇒ 脚本在 $DD_REMOTE_ROOT/scripts/ops/。
DD_UPSTREAM_PORT_HELPER="${DD_UPSTREAM_PORT_HELPER:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/ops/nginx-upstream-port.py}"
# ★★ 2026-11-23：DB 修订序列脚本的路径**必须在脚本顶部解析成绝对路径**
#   （与 DD_UPSTREAM_PORT_HELPER 同款），**不得**等到用时才求值。
#
#   缺陷（211 seq 3230 实测，本轮部署因此在「镜像已推、容器未起」处中断）：
#     原第 2889 行写的是 `$(cd "$(dirname "$0")" && pwd)/apply-db-revision-sequence.sh`
#     —— 那是**全脚本唯一**残留的相对写法（其余三处都用 ${BASH_SOURCE[0]}）。
#     远端形态：引擎跑在 $DD_REMOTE_ROOT/scripts/ ⇒ $0 = scripts/deploy-seamless-docker.sh
#     ⇒ `dirname "$0"` = "scripts"（**相对**）⇒ 那行的 `cd scripts` 依赖**当时的 cwd**。
#     而它求值时已在 docker build 段之后 ⇒ cwd 可能已被 cd 走、
#     远端树也可能正被**并发部署**同步替换（scripts/ 短暂不存在）
#     ⇒ `cd: scripts: No such file or directory` ⇒ ★ **迁移腿被静默跳过**
#     ⇒ 部署中断（该脚本自己的 2979 行注释早已写过这个坑：相对 scripts/.. 会 No such file）。
#
#   ⇒ 顶部解析 ⇒ 绝对路径 ⇒ 与 cwd 无关、与 LLM_GATEWAY_ROOT 无关。
DD_REVISION_SEQ="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/apply-db-revision-sequence.sh"
# 前端产物来源（前端由部署机预构建，随 tar 上树，引擎不构建前端）。
DD_WEB_DIST_SRC="${DD_WEB_DIST_SRC:-$DD_REPO_ROOT/web/dist}"
DD_MOBILE_DIST_SRC="${DD_MOBILE_DIST_SRC:-$DD_REPO_ROOT/web-mobile/dist}"
# 纯 API 形态逃生舱：前端缺失/陈旧时是否继续部署（默认拒绝）。
DD_ALLOW_STALE_WEB="${DD_ALLOW_STALE_WEB:-0}"

# ★★ 2026-11-17：停旧槽的**等待预算**（docker stop -t）。
#
#   根因（本脚本曾用 `docker stop <容器>`、**不带 -t** ⇒ docker 默认只等
#   **10 秒**就 SIGKILL）：而网关自己的排空预算是 **36s**（注销 3s +
#   mock probe drain 5s + srv.Shutdown 23s + worker stop 5s，见
#   cmd/gateway/shutdown_budget.go 的 shutdownWorstCaseBudget）
#   ⇒ **进程在排空完成前被强杀** ⇒ 在途的 SSE 长连接 / 流式请求被硬切
#   ⇒ nginx 记 `upstream prematurely closed connection` ⇒ 客户端收到 **502**
#   ⇒ llm.itestu.cn 的用户可见形态＝「打不开 / 一直转圈 / 登录失败」。
#
#   实测锚点（211，2026-11-17 13:52 那一轮蓝绿切流）：
#     旧槽日志 "gateway shutting down" @ 05:52:30.040Z
#     容器退出 exit=137（SIGKILL）        @ 05:52:40.090Z   ← 差 10.05s
#     nginx   upstream prematurely closed connection @ 13:52:40（同一秒）
#
#   为什么给 60s 不会拖慢部署：`docker stop -t N` 的 N 是**上限**不是固定
#   时长 —— 容器进程自己退出，docker 立刻返回 ⇒ 正常情况（无在途请求）
#   仍然秒退；只有在**确有在途长请求**时才会真的等，而那正是我们需要的。
#   ★ 蓝绿切流场景下这个等待**零可用性代价**：nginx 早已切到新槽，
#     旧槽不会再接新连接，等它把在途请求排空是纯赚。
#
#   ★ 纪律：改这个数之前先看 cmd/gateway/shutdown_budget.go —— 若应用侧
#     排空预算变大了，这里必须同步变大，否则同一个坑会原地复发。
#     tests/deploy_stop_budget_test.sh 会把两侧对拍（改小任一侧 ⇒ 门红）。
DD_STOP_TIMEOUT="${DD_STOP_TIMEOUT:-60}"

log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
die()  { printf '[%s] FATAL: %s\n' "$DD_TARGET" "$*" >&2; exit 1; }

# ── 部署机侧公网入口验收（--via：客户端真实视角，2026-12-21 补）───────────
# ★ 为什么远端验收不够：--via 把引擎放到目标机（211）本机执行 ⇒ 引擎里的
#   「公网入口 / 版本身份」探针都是**目标机探自己**（curl --resolve 到 LAN IP）
#   ⇒ 客户端侧（部署机所在网络 / DNS / 防火墙）被拦截时远端照样 200。
#   实测（2026-12-21）：211 的 iptables 链 GWLOAD_L0_20261221 对
#   192.168.31.32→192.168.31.211:443 做 REJECT ⇒ 远端“公网入口 OK / 版本身份
#   OK”全绿，而部署机浏览器连不上 llm.itestu.cn。
# ★ 口径：从**部署机本机**走系统 DNS（与用户浏览器同一路径，不用 --resolve）
#   探 https://$DD_DOMAIN/ 与 /version：
#     · 连不上 / 非 200 ⇒ 打印 DNS 解析 + 目标机 INPUT 拒绝规则摘要 ⇒ 失败（fail-closed）
#     · /version 身份与本轮构建不同 ⇒ 仅告警（公共 DNS 可能指到另一节点，远端已验过身份）
#     · 显式逃生舱 DD_SKIP_DEPLOYER_PUBLIC_CHECK=1 ⇒ 只告警不阻断
dd_verify_deployer_public_entry() {
  local _tries="${DD_DEPLOYER_PUBLIC_TRIES:-3}" _i _code _body _identity="" _reason=""
  local _dns="" _fw="" _expect _src="" _line="" _policy=""
  _expect="[\"${DD_BUILD_SHA:-}\", \"${DD_BUILD_SEQ:-}\"]"
  for ((_i=1; _i<=_tries; _i++)); do
    _reason=""
    if ! _code="$(curl -q --noproxy '*' -k -sS --max-time 10 -o /dev/null -w '%{http_code}' \
        "https://${DD_DOMAIN}/" 2>/dev/null)"; then
      _reason="connect_failed"
    elif [[ "$_code" != "200" ]]; then
      _reason="http_${_code}"
    elif ! _body="$(curl -q --noproxy '*' -k -fsS --max-time 10 \
        "https://${DD_DOMAIN}/version" 2>/dev/null)"; then
      _reason="version_unreachable"
    else
      _identity="$(python3 -c 'import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(1)
if not isinstance(d, dict):
    sys.exit(1)
sha, seq = d.get("git_sha"), str(d.get("build_seq"))
if not sha or seq in ("", "None"):
    sys.exit(1)
print(json.dumps([sha, seq]))' <<<"$_body" 2>/dev/null || true)"
      [[ -n "$_identity" ]] || _reason="version_bad_json"
    fi
    [[ -z "$_reason" ]] && break
    (( _i == _tries )) || sleep 1
  done

  if [[ -z "$_reason" ]]; then
    if [[ -n "${DD_BUILD_SHA:-}" && "$_identity" != "$_expect" ]]; then
      warn "部署机侧 /version 身份与本轮构建不同：实得=${_identity} 期望=${_expect}（公共 DNS 可能指到另一节点；远端已验过身份，仅告警）"
    fi
    log "部署机侧公网入口 OK（${DD_DOMAIN} 本机解析 → 200；/version=${_identity}）"
    return 0
  fi

  # ── 失败诊断：DNS 解析 + 目标机拒绝规则（只读、best-effort）──────────
  if command -v dig >/dev/null 2>&1; then
    _dns="$(dig +short "$DD_DOMAIN" A 2>/dev/null | tr '\n' ' ' | sed 's/ $//' || true)"
  elif command -v getent >/dev/null 2>&1; then
    _dns="$(getent ahostsv4 "$DD_DOMAIN" 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ' | sed 's/ $//' || true)"
  fi
  if [[ "$_reason" == "connect_failed" ]]; then
    # ★ 2026-12-22（审计修正）：扫描**全部链**，不只 INPUT。
    #   真实的策略拦截形态是「自定义链里放 REJECT + INPUT 只加一条跳转」
    #   （见 docs/测试/04-gateway-parallel-high-pressure-20261221/03-env-deploy/
    #     firewall-allowlist.sh：add_rule 进 ${CHAIN}，add_jump INPUT ⇒ INPUT 里
    #   只有 `-j GWLOAD_L0_…`，**没有 REJECT|DROP 字面量**）
    #   ⇒ 只扫 INPUT 会让 _fw 为空 ⇒ 策略分支永不触发 ⇒ 每次部署都把
    #   成功的切流报成失败（正是本段要修的问题）。
    #   ⇒ `iptables -S`（不带链名）输出所有链；不截断（head 会切掉真正的规则）。
    _fw="$(ssh -o BatchMode=yes -o ConnectTimeout=5 "$VIA" \
      "iptables -S 2>/dev/null | grep -E 'REJECT|DROP'" 2>/dev/null || true)"
    _src="$(ssh -o BatchMode=yes -o ConnectTimeout=5 "$VIA" 'printf "%s" "${SSH_CLIENT%% *}"' 2>/dev/null || true)"
    # CIDR 归一前缀：部署机 IP 的 /24 网段（形如 192.168.31.0/24）。
    # 策略规则常以 `-s 192.168.31.0/24` 写来源 ⇒ 只按 IP 字面量匹配会漏。
    _src_prefix=""
    if [[ -n "$_src" ]]; then
      _src_prefix="$(printf '%s' "$_src" | awk -F. 'NF==4{printf "%s.%s.%s.0/24", $1, $2, $3}')"
    fi
  fi
  warn "部署机侧公网入口不可用（${DD_DOMAIN}）：${_reason}"
  [[ -z "$_dns" ]] || warn "部署机 DNS 解析：${_dns}"
  [[ -z "$_fw" ]] || warn "目标机拒绝规则摘要（只读，含自定义链）：$(printf '%s' "$_fw" | tr '\n' ';')"
  # ★ 2026-12-22：目标机防火墙**明确**拒绝部署机访问 443（策略性隔离，例如压测
  #   活动留下的 GWLOAD 链）⇒ 站点在目标机内部验收里是健康的，部署本身没有失败
  #   ⇒ 只告警并写清规则，不把一次成功的切流判成失败（否则每次部署都“失败”）。
  #   强制口径：DD_STRICT_DEPLOYER_PUBLIC_CHECK=1（策略拦截也判失败）。
  if [[ "$_reason" == "connect_failed" && -n "$_fw" ]]; then
    while IFS= read -r _line; do
      [[ -z "$_line" ]] || [[ "$_line" == "-A "* ]] || continue
      # 端口判据：真实链里 443 以 `--dport 443` 或 `--ctorigdstport 443` 出现
      # （conntrack 形态），也接受裸 `443` 词元。
      [[ "$_line" == *443* ]] || continue
      # 来源判据：接受 IP 字面量、**CIDR 归一前缀**（-s 192.168.31.0/24 形态）
      # 以及 0.0.0.0/0 全放行形态。
      # ★ 变量必须带 $ 且整体加引号（*"${_src_prefix}"*）：`*_src_prefix*` 里
      #   没有 $ ⇒ bash 不会展开变量 ⇒ 匹配的是字面量 "_src_prefix"（永远不中）。
      if [[ -n "$_src" && "$_line" == *"${_src}"* ]] \
         || [[ "$_line" == *"0.0.0.0/0"* ]] \
         || [[ -n "$_src_prefix" && "$_line" == *"${_src_prefix}"* ]]; then
        _policy="$_line"
        break
      fi
    done <<<"$_fw"
    if [[ -n "$_policy" && "${DD_STRICT_DEPLOYER_PUBLIC_CHECK:-0}" != "1" ]]; then
      warn "部署机侧被目标机防火墙策略拦截（规则：${_policy}）—— 目标机内部验收已绿 ⇒ 判定为策略性拦截，不判部署失败"
      warn "  · 要让部署机恢复访问：ssh ${VIA} 'iptables -S | grep -E \"REJECT|DROP\"'，确认后由规则属主回滚"
      warn "  · 强制判失败：DD_STRICT_DEPLOYER_PUBLIC_CHECK=1"
      return 0
    fi
  fi
  if [[ "${DD_SKIP_DEPLOYER_PUBLIC_CHECK:-0}" == "1" ]]; then
    warn "DD_SKIP_DEPLOYER_PUBLIC_CHECK=1 ⇒ 跳过部署机侧公网入口门（仅告警）"
    return 0
  fi
  cat >&2 <<EOF
[${DD_TARGET}] FATAL: 部署机侧访问 ${DD_DOMAIN} 失败（${_reason}）—— 目标机内部验收绿 ≠ 客户端打得开
  · 本机自测看细节: curl -vk --max-time 10 https://${DD_DOMAIN}/healthz
  · 目标机自测: ssh ${VIA} 'curl -sk -o /dev/null -w "%{http_code}\\n" --resolve ${DD_DOMAIN}:443:${DD_HOST:-127.0.0.1} https://${DD_DOMAIN}/'
  · 目标机拒绝规则: ssh ${VIA} "iptables -S INPUT | grep -E 'REJECT|DROP'"
  · 确认是部署机侧网络问题时可显式跳过: DD_SKIP_DEPLOYER_PUBLIC_CHECK=1
EOF
  return 1
}

# =============================================================================
# 失败必须以失败告终（2026-10-22）—— 「完成标记」守卫
# =============================================================================
# ★ 为什么不能只看 $?：
#   EXIT trap 的**最后一条命令的退出码**会成为整个脚本的退出码。原写法
#   `trap 'lock_release_local' EXIT` 里 lock_release_local 的**最后一条命令恒为 0**
#   （★ mkdir 形态末尾是 `rm -rf`（成功 ⇒ 0）；★ flock 形态末尾是显式 `return`
#   （★ 2026-10-29 共享部署库 C4 之后：★ flock 形态**不再 unlink** 锁文件 ⇒
#   ★ 末尾不再是 `rm -rf`，而是这句 `return` ⇒ ★ 两条路径的退出码**都仍是 0**）
#   ⇒ 任何**隐式**失败（set -u 的未绑定变量、set -e 的命令失败）
#   都会把退出码洗成 0 ⇒ 部署其实没发生，调用方却拿到「成功」。
#   ⇒ 在这个 2000+ 行、满是函数的引擎里，一次「其实啥都没干」的失败会被
#     报成**成功**。这正是「部署结果是错的」那一类故障的形态：人看到绿字，
#     线上没变（比如 llm.itestu.cn 仍是一段 JSON）。
#   ⇒ 判定成败不依赖 $?，改用**完成标记**：只有真正走到收尾才置 1；
#     没走到 ⇒ 退出码强制非 0（fail-closed）。
#
# ★★★★ 2026-10-23（12h 审计轮）**订正本块原先写的「实测矩阵」**：
#   原矩阵写的是「set -eu + 函数内未绑定 ⇒ 退出码 **0**」⇒ ⇒ **本轮实测证伪**。
#   实测矩阵（★ 每格都是真跑出来的，不是推出来的）：
#     死法              没有 EXIT trap    有 EXIT trap(bash 3.2.57)   有 EXIT trap(bash 5.2.0)
#     未绑定变量          1                 **0**（★ 察觉不到）        1
#     命令失败(false)     1                 1                          1
#     函数 return 1      1                 1                          1
#     exit 7             7                 7                          7
#   ⇒ ⇒ ★ **真正的因果变量是「有没有装 EXIT trap」与「哪个 bash」，不是 `set -eu`**：
#     · **没有 trap 时**，`set -eu` + 未绑定变量退出 **1**（可察觉）；
#     · **装了 trap 之后**，trap 入口处的 `$?` 才可能是 0，**且与 bash 版本相关**
#       （macOS 自带 bash 3.2.57 ⇒ 0；bash 5.2.0 ⇒ 1）。
#   ⇒ ⇒ ★ **光「保住 $?」是不够的**（在 bash 3.2 上它保住的恰恰是 0）⇒ ⇒
#   ⇒ ⇒ ★ **真正让结果在两个解释器上都确定的是【完成标记守卫】（fail-closed）**
#   ⇒ ⇒ ⇒ 这才是本守卫存在的理由（**不是**「set -eu 有 bug」）。
#   ⇒ 复现脚本与完整读数：docs/12小时内修订审计-2026-10-23-0331.md §2.4。
#   ⇒ 通用式（与 LESSONS「写『某形态失败 ⇒ exit N』必须带前提条件」同源）：
#     ★ **无条件的事实句会被读成普适规律** ⇒ ⇒ 事实句必须带前提条件。
#   ⇒ 回归门：scripts/ursmcheck/deploy_shared_build_lock_guard_test.go
#     （★ 行为式：把本守卫的真实实现抽出来在多个 bash 上跑四种死法）。
DD_DEPLOY_COMPLETED=0

# dd_exit_guard_finalize <退出码> —— EXIT trap 的收尾（把退出码判成「成功/失败」）。
dd_exit_guard_finalize() {
  local rc="${1:-0}"
  if [[ "$DD_DEPLOY_COMPLETED" != "1" && "$rc" == "0" ]]; then
    rc=1
    printf '[%s] FATAL: 部署未走到完成标记却将以 0 退出（bash set -eu 的隐式失败会丢退出码）—— 按失败处理\n' "$DD_TARGET" >&2
  fi
  exit "$rc"
}

# dd_install_exit_guard —— 装上完成标记守卫（只对 deploy 模式装）。
# ★ 2026-11-05：守卫里**顺带释放目标机侧部署锁**（自己拿的才释放；
#   继承自 --via 父进程的那把由父进程释放 ⇒ 不重复、不误删别人的锁）。
# ★ 2026-12-22：守卫里**先做收尾自愈**（dd_recover_deploy_state）——
#   任何没走到完成标记的退出（die / 隐式失败 / 被中断）都必须把现场收敛回
#   「入口有人服务、副节点在位、候选槽不占端口」，否则下一次部署会被残留
#   状态卡死（实测：一次部署在「副节点已停」后被中断 ⇒ 下一次部署
#   FATAL「无法安全替换候选槽 b」）。
# dd_kill_secondary_drain_bg —— 收尾时收掉还在跑的后台排空子进程。
# ★ 2026-12-22（提速轮）：排空等待转入后台后，若主流程在 join 之前 die/被中断，
#   这个子进程会变成孤儿（它自己会等到预算耗尽，但没人再读它的结论）。
#   ⇒ EXIT trap 里先收掉它，再做收尾自愈（顺序：先收进程，再收敛现场）。
dd_kill_secondary_drain_bg() {
  [[ -n "${DD_SECONDARY_DRAIN_PID:-}" ]] || return 0
  local _pid="$DD_SECONDARY_DRAIN_PID"
  if kill -0 "$_pid" 2>/dev/null; then
    kill "$_pid" 2>/dev/null || true
    log "已收掉后台排空等待子进程（pid=${_pid}）"
  fi
  DD_SECONDARY_DRAIN_PID=""
}

dd_install_exit_guard() {
  # ★★ 2026-12-22（中断演练轮，真机实测）：**收尾自愈绝不能依赖 stdout**。
  #   实测死法：本地 ssh 客户端被 TERM ⇒ 远端引擎的 stdout 管道随之断开 ⇒
  #   trap 里第一次 `log()` 写 stdout ⇒ bash 收到 **SIGPIPE 当场死** ⇒
  #   收尾自愈**只跑了一半**：副节点**没有**补挂（upstream 缺 8784 行）、
  #   候选槽**没有**清理（仍占着 8781）⇒ 现场降级为「单活 + 残留候选槽」。
  #   （入口主行一直在服务 ⇒ 站点没挂；但双活与候选槽都没收拾干净。）
  #   ⇒ 修法：整段收尾**重定向到远端文件**（输出与动作都不再走断掉的管道）；
  #     写不了文件时退回 /dev/null 重跑一次（recover 有 DD_RECOVERY_RAN 幂等守卫）。
  #   ⇒ 顺序不变：收子进程 → 收尾自愈 → 放锁（既有契约门钉住这个顺序）。
  trap 'rc=$?; _dlog="${DD_STATE_DIR:-/var/lib/llm-gateway-go}/deploy-recover-$(date +%s).log"; if ! { dd_kill_secondary_drain_bg || true; dd_recover_deploy_state || true; dd_release_target_lock || true; } >>"$_dlog" 2>&1; then { dd_kill_secondary_drain_bg || true; dd_recover_deploy_state || true; dd_release_target_lock || true; } >/dev/null 2>&1; fi; dd_exit_guard_finalize "$rc"' EXIT
}

# =============================================================================
# 收尾自愈（2026-12-22）：失败/中断时把现场收敛回可服务形态
# =============================================================================
# 口径（全部以**事实**为准，可重复执行）：
#   ① 入口主行指着谁、它是否就绪 ⇒ 就绪就**保持服务**，绝不为了「回到旧版本」
#      把流量切到未验证的槽（迁移已前滚，旧二进制对着新 schema 可能更糟）；
#   ② 入口主行不就绪 ⇒ 拉起旧槽并切回（切不动就如实告警，不做破坏性动作）；
#   ③ 本轮起的候选槽若**没在服务**且不在 upstream ⇒ 清掉（走在役槽保护）；
#   ④ 本轮摘掉的副节点 ⇒ 补挂（子进程执行，避免它的 die 打断 trap 后续步骤）。
# ⚠ 整个函数必须 `set +e`：trap 里任何 errexit 都会让**后续的放锁与完成判定
#   不执行**（锁泄漏 ⇒ 后续部署全被挡住）。
DD_RECOVERY_RAN=0
dd_recover_deploy_state() {
  set +e
  [[ "${MODE:-}" == "deploy" ]] || return 0
  [[ "${DD_DEPLOY_COMPLETED:-0}" == "1" ]] && return 0
  [[ "$DD_RECOVERY_RAN" == "1" ]] && return 0
  DD_RECOVERY_RAN=1
  local _main _serving="" _cand_port _cand_name _old_port _old_name _old_id
  _main="$(dd_upstream_port 2>/dev/null || true)"
  if [[ -n "$_main" ]] && dd_slot_ready "$_main"; then
    _serving="$_main"
  fi
  if [[ -z "$_serving" && -n "${DD_ACTIVE_SLOT:-}" ]]; then
    _old_port="$(dd_slot_port "$DD_ACTIVE_SLOT" 2>/dev/null || true)"
    _old_name="$(dd_container_name "$DD_ACTIVE_SLOT" 2>/dev/null || true)"
    if [[ -n "$_old_port" && -n "$_old_name" ]]; then
      docker start "$_old_name" >/dev/null 2>&1 || true
      if _old_id="$(dd_wait_ready_identity "$_old_port" 30 2>/dev/null)" &&
         dd_switch_upstream "$_old_port" "$_old_id" >/dev/null 2>&1; then
        _serving="$_old_port"
        warn "收尾自愈：入口主行不就绪 ⇒ 已拉起旧槽并切回 ${_old_port}"
      fi
    fi
  fi
  if [[ -n "$_serving" ]]; then
    log "收尾自愈：入口主行 ${_serving} 在服务（保持不动）"
  else
    warn "收尾自愈：入口主行（${_main:-读不到}）不就绪且旧槽拉不起来 —— 需人工介入（现场仍有容器与配置可查）"
  fi
  if [[ "${DD_CANDIDATE_CREATED:-0}" == "1" && -n "${DD_CANDIDATE_SLOT:-}" ]]; then
    _cand_port="$(dd_slot_port "$DD_CANDIDATE_SLOT" 2>/dev/null || true)"
    _cand_name="$(dd_container_name "$DD_CANDIDATE_SLOT" 2>/dev/null || true)"
    if [[ -n "$_cand_port" && "$_cand_port" == "$_serving" ]]; then
      log "收尾自愈：候选槽 ${_cand_port} 正在服务 ⇒ 保留"
    elif [[ -n "$_cand_name" ]]; then
      if dd_remove_inactive_slot "$_cand_name" "$_cand_port" >/dev/null 2>&1; then
        log "收尾自愈：候选槽 ${_cand_name} 已清理"
      elif dd_force_retire_candidate_slot "$_cand_name" "$_cand_port" >/dev/null 2>&1; then
        # ★ 2026-12-22：严判据的「版本身份不同」在**同构建**时不成立 ⇒ 走候选槽
        #   专用退役（判据：不在 upstream + 不是主槽端口）。
        log "收尾自愈：候选槽 ${_cand_name} 已清理（与在役槽同构建 ⇒ 走候选槽专用退役）"
      else
        warn "收尾自愈：候选槽 ${_cand_name:-?} 未清理（在役槽保护或端口仍被引用）—— 保留待人工确认"
      fi
    fi
  fi
  if [[ "${DD_DUAL_ACTIVE_WAS_ACTIVE:-0}" == "1" ]]; then
    if ( dd_start_secondary ) >/dev/null 2>&1; then
      log "收尾自愈：副节点已补挂"
    else
      warn "收尾自愈：副节点补挂失败（主槽服务不受影响）—— 可手工 bash scripts/deploy-211.sh --start-secondary"
    fi
  fi
  return 0
}

# =============================================================================
# 入口自愈（2026-12-22）：部署前把 upstream 收敛回「单主行 + 主行就绪」
# =============================================================================
# 两种会被上一次**中断/失败**的部署留下的残留形态：
#   ① 主行指着 a/b 槽但该槽**不就绪**、另一槽就绪 ⇒ 入口其实已经坏了
#      ⇒ 切到就绪的那一槽（只做这一件事，不动容器、不动库）；
#   ② 块里同时挂着两个槽端口（半切换残留）⇒ 下一次部署会在
#      「无法安全替换候选槽」处 FATAL ⇒ 摘掉非主行的槽端口行。
# 两者都以 nginx 为事实源，且都要求**主行/目标槽 readyz 就绪**才动手；
# 拿不准就不动（只告警），绝不制造新的 502。
dd_heal_upstream_slot_lines() {
  local _ports _main _p _extra="" _p2 _bak _out _other
  _ports="$(dd_upstream_servers 2>/dev/null || true)"
  [[ -n "$_ports" ]] || return 0
  _main="$(dd_upstream_port 2>/dev/null || true)"
  case "$_main" in
    "$DD_SLOT_A_PORT"|"$DD_SLOT_B_PORT") ;;
    *) return 0 ;;
  esac
  # ① 主行不就绪 ⇒ 尝试切到另一槽（若它就绪）
  if ! dd_slot_ready "$_main"; then
    if [[ "$_main" == "$DD_SLOT_A_PORT" ]]; then _other="$DD_SLOT_B_PORT"; else _other="$DD_SLOT_A_PORT"; fi
    if [[ "${DD_DISABLE_ENTRY_SELF_HEAL:-0}" == "1" ]]; then
      warn "入口主行 ${_main} 不就绪（DD_DISABLE_ENTRY_SELF_HEAL=1 ⇒ 不自动切换）"
      return 1
    fi
    if dd_slot_ready "$_other" && dd_switch_upstream "$_other" "" >/dev/null 2>&1; then
      warn "入口自愈：主行 ${_main} 不就绪 ⇒ 已切到就绪的槽 ${_other}（仅改 nginx，未动容器与库）"
      _main="$_other"
      _ports="$(dd_upstream_servers 2>/dev/null || true)"
    else
      warn "入口自愈：主行 ${_main} 不就绪，另一槽 ${_other} 也不就绪或切流失败 —— 不动现场，请人工介入"
      return 1
    fi
  fi
  # ② 摘掉非主行的槽端口残留行
  while IFS= read -r _p; do
    [[ -z "$_p" ]] && continue
    [[ "$_p" == "$_main" ]] && continue
    case "$_p" in
      "$DD_SLOT_A_PORT"|"$DD_SLOT_B_PORT") _extra="${_extra:+$_extra }$_p" ;;
    esac
  done <<<"$_ports"
  [[ -n "$_extra" ]] || return 0
  _bak="${DD_NGINX_CONF}.bak-dd-heal"
  for _p2 in $_extra; do
    if ! _out="$(python3 "$DD_UPSTREAM_PORT_HELPER" --conf "$DD_NGINX_CONF" \
        --upstream "$DD_NGINX_UPSTREAM" --remove-server "$_p2" --backup "$_bak" 2>&1)"; then
      warn "入口自愈：摘除残留槽端口行 ${_p2} 失败（判定=${_out:-empty}）—— 保持现场"
      return 1
    fi
    if nginx -t >/dev/null 2>&1 && nginx -s reload >/dev/null 2>&1; then
      warn "入口自愈：upstream 残留槽端口行 ${_p2} 已摘除并 reload（主行 ${_main} 继续服务）"
    else
      cp -f "$_bak" "$DD_NGINX_CONF" 2>/dev/null || true
      warn "入口自愈：摘除 ${_p2} 后 nginx -t/reload 失败 ⇒ 已还原配置"
      return 1
    fi
  done
  return 0
}


# =============================================================================
# 目标机侧部署锁（2026-11-05 · 蓝绿并发事故轮）★ ★ ★
# =============================================================================
# ★★★ 为什么必须有（**实测形态**，不是假想）：
#   2026-11-05 00:47~00:53，211 上同时跑着**两次部署**：
#     · 00:49:18  另一次部署构建了镜像 llm-gateway-211:latest(71e4b9dd55c2)
#     · 00:49:49  它起了**槽 b**（容器 llm-gateway-211-b）
#     · ~00:52:50 它把 nginx upstream 切到 8783（槽 b）
#     · 00:53:00  本次部署起了**槽 a**
#     · 00:53:03  本次部署把 upstream 切回 8781
#     · 00:53:14  本次部署**停掉**了另一个部署刚起、刚接流量的槽 b
#   ⇒ 两个部署**互相切流、互相停对方的槽** ⇒ 一旦两次部署选到同一个槽位，
#     「起候选槽」那步的 `docker rm -f <候选容器>` 会**直接删掉正在服务的那一个**
#     ⇒ ⇒ 流量落空 = 502。
#
# ★ 根因：**部署锁只在部署机侧拿**——
#   `kx-llm-gateway-deploy-<target>.lock` 建在**部署机本地**（/tmp）⇒
#   ⇒ 它只能挡住「**同一台**部署机上的两次并发」⇒
#   ⇒ 两台**不同**的部署机并发部署同一个目标时，两把锁在两台机器上 ⇒ **互不排斥** ⇒
#   ⇒ 而 211 的蓝绿语义是「两个固定槽位 + 一条 upstream」⇒ ⇒ 必须有**目标机侧**的锁。
#   ★ 154/245 的 systemd 路径**早就**有这一层（deploy-seamless.sh:488 的
#   `lock_acquire_remote`）⇒ ★ **211 的 docker 路径是同族里唯一漏接的一处**。
#
# ★ 锁的落点与口径（与 154/245 同族 SSOT）：
#   · 路径：/var/lib/llm-gateway-go/deploy.lock（**在目标机上**）
#   · 形态：mkdir 目录锁（原子）⇒ 与 lock_acquire_remote / lock_acquire_local 同形
#   · 谁能拿：任何要部署该目标的人 —— --via 的父进程（远端拿）或目标机直跑（本地拿）
#
# ★ 不自踩：--via 的父进程在目标机上拿了锁 ⇒ 子进程（目标机上的引擎）**不再拿**
#   （否则父子互踩 = 自死锁）⇒ 用 DD_TARGET_LOCK_HELD=1 随 ssh 命令传下去。
DD_TARGET_LOCK_PATH="${DD_REMOTE_LOCK_PATH:-/var/lib/llm-gateway-go/deploy.lock}"
# 1 = 这把锁当前被本进程持有（或被继承）；0 = 没锁
DD_TARGET_LOCK_HELD="${DD_TARGET_LOCK_HELD:-0}"
# 1 = 目标机侧锁**整个关掉**（测试缝 / 显式逃生舱）⇒ 父子都不拿
# ★ 2026-11-05（12h 审计轮 · D-7）：★ 同一个「跳过目标机锁」开关此前有两个名字
#   （★ 父进程读 DD_SKIP_TARGET_LOCK、★ 引擎读 DD_TARGET_LOCK_SKIP、★ 父进程转发的是后者）
#   ⇒ ⇒ 任一侧改名，另一侧静默变成「不跳过」或「恒跳过」⇒ ⇒ 现在统一成一个名字，
#   ★ 旧名保留为**兼容别名**（老运维脚本仍可用，但只在此处翻译一次）。
DD_TARGET_LOCK_SKIP="${DD_TARGET_LOCK_SKIP:-${DD_SKIP_TARGET_LOCK:-0}}"
# 1 = 这把锁是**本进程自己**拿的 ⇒ 释放责任在本进程（继承来的不释放）
DD_TARGET_LOCK_OWNED=0
dd_release_target_lock() {
  [[ "${DD_TARGET_LOCK_OWNED:-0}" == "1" ]] || return 0
  DD_TARGET_LOCK_OWNED=0
  DD_TARGET_LOCK_HELD=0
  lock_release_local >/dev/null 2>&1 || true
}

# ── 共享构建锁（2026-10-23 12h 审计轮新增）────────────────────────────
# ★ 为什么 docker 路径也必须拿这把锁：
#   deploy-seamless.sh（245/154 systemd 路径）**早就知道**共享 checkout 的写操作
#   必须单独串行 ⇒ 它在改 version / web/dist / 本地暂存前额外拿
#   【共享构建锁】（kx-llm-gateway-build.lock；scripts/deploy-lib/lock.sh 的注释
#   原文就是「A separate shared build lock protects checkout mutations」）。
#   ★ 而 2026-10-22 引入的 dd_build_web_dist 让**本脚本也开始写同一个共享 checkout**
#   （web/dist、web-mobile/dist、web/public/menu-config.json）
#   ⇒ 若本脚本只拿【每目标部署锁】（kx-llm-gateway-deploy-<target>.lock）
#   ⇒ ⇒ 两把锁**互不排斥** ⇒ ⇒ 一次 211 部署与一次 245 部署并发时，两个进程会在
#   ⇒ ⇒ **同一个 web/dist 里同时写** ⇒ ⇒ 产出可能是【半截的 dist】
#   ⇒ ⇒ 半截 dist 随 tar 上树 ⇒ ⇒ 线上是坏掉的 SPA。
#   ⇒ ⇒ 所以：凡是会写这个 checkout 的路径，都必须拿**同一把**共享构建锁。
#
# 释放时机：tar 同步完成之后（远端部署阶段是长耗时，且远端用的是**另一份拷贝**，
#   不再碰共享 checkout）⇒ ⇒ 与 systemd 路径的语义一致（它也在远端阶段前放锁）。
# ⚠ 释放失败不能盖掉原始退出码 ⇒ 一律 `|| true`。
DD_BUILD_LOCK_HELD=0
dd_release_build_lock() {
  [[ "${DD_BUILD_LOCK_HELD:-0}" == "1" ]] || return 0
  DD_BUILD_LOCK_HELD=0
  lock_release_build >/dev/null 2>&1 || true
}

# =============================================================================
# 前端产物新鲜度门（2026-10-20 211 502 事故收口）
# =============================================================================
# 211 的前端是「部署机预构建 → 随 tar 上树 → 种子进容器」，引擎**不构建**前端，
# 所以「产物是否比源码新」只能在这里判。两处调用：
#   ① --via 侧（部署机）：同步之前就判，失败则连目标机都不碰（最早可判点）；
#   ② 211 本机：远端树才是「真正要部署的那份」，是权威判据。
#
# ★ 为什么这道门必须单独抽出来、且必须在**拆掉旧容器之前**跑：
#   2026-10-20 实测事故——旧顺序是 `docker rm -f 旧容器` 之后才做新鲜度判定，
#   判定一失败（die）就变成「旧容器没了 + 新容器还没起」= llm.itestu.cn 502。
#   守卫是**部署前的输入检查**，它的失败形态必须是「这次部署不发生」，
#   而不是「服务下线」。⇒ 判定与拆服务必须是两段，且判定在前。
#
# 口径：dist/index.html 必须不早于源码树里最新的一个**会进 bundle** 的文件。
# *.test.ts / *.spec.ts 不进 bundle，mtime 漂移不该拦部署（2026-10-15 实测
# LiveRequestStreamV2.queueStreamNotice.test.ts 误杀整次 211 部署）。
dd_web_dist_newer_source() {
  local _dist="$1" _src="$2"
  [[ -d "$_src" ]] || return 0
  find "$_src" -type f \
    ! -name '*.test.ts' ! -name '*.test.tsx' ! -name '*.test.js' ! -name '*.test.jsx' \
    ! -name '*.spec.ts' ! -name '*.spec.tsx' ! -name '*.spec.js' ! -name '*.spec.jsx' \
    -newer "$_dist/index.html" -print -quit 2>/dev/null || true
}

# dd_check_web_dist <dist 目录> <源码目录> <标签>
#   0 = 通过
#   1 = 陈旧（产物比源码旧）—— 逃生舱 DD_ALLOW_STALE_WEB=1 可放行
#   2 = 缺失（压根没有前端）—— 逃生舱可放行（纯 API 形态）
#   3 = 缺失但上一轮种子还在 —— **无逃生舱**：沿用等于无声前端回滚
# 原因文本放在 DD_WEB_CHECK_ERR。
DD_WEB_CHECK_ERR=""
dd_check_web_dist() {
  local _dist="$1" _src="$2" _label="$3" _newer
  DD_WEB_CHECK_ERR=""
  if [[ ! -f "$_dist/index.html" ]]; then
    # 「上一轮种子还在」有两种布局，**都要认**：
    #   ① 旧平铺布局：<root>/<label>/dist/index.html
    #   ② 蓝绿按槽布局：<root>/<label>/<slot>/dist/index.html（当前形态）
    # ⚠ 2026-10-20 修：槽位隔离后只认① ⇒ ②下这条探测恒为「不在」⇒
    #   结论从「缺失但上一轮种子还在（**硬拒绝**，逃生舱也不放行）」掉成
    #   「缺失且无种子（逃生舱可放行走纯 API）」⇒ 逃生舱会把**没有前端**的
    #   版本发上线（用户打开是白页/404），而门禁本该拦住。
    if [[ -n "${DD_GW_DATA_ROOT:-}" ]]; then
      if [[ -f "${DD_GW_DATA_ROOT}/${_label}/dist/index.html" ]] \
         || compgen -G "${DD_GW_DATA_ROOT}/${_label}/*/dist/index.html" >/dev/null 2>&1; then
        DD_WEB_CHECK_ERR="缺少 ${_dist}，但上一轮种子仍在 ${DD_GW_DATA_ROOT}/${_label}/（平铺或按槽）—— 直接沿用等于无声前端回滚。请构建前端（corepack pnpm install --frozen-lockfile && pnpm build）后再部署"
        return 3
      fi
    fi
    DD_WEB_CHECK_ERR="缺少 $_dist/index.html，拒绝部署空前端（2026-10-11 2538 白页事故口径）。构建前端，或显式 DD_ALLOW_STALE_WEB=1 走纯 API 形态"
    return 2
  fi
  _newer="$(dd_web_dist_newer_source "$_dist" "$_src")"
  if [[ -n "$_newer" ]]; then
    DD_WEB_CHECK_ERR="$_dist 陈旧：$_newer 晚于 $_dist/index.html，拒绝部署陈旧前端（否则线上是旧 SPA 而部署显示成功）。重新构建前端，或显式 DD_ALLOW_STALE_WEB=1 走纯 API 形态"
    return 1
  fi
  return 0
}

# dd_preflight_web_dist <repo 根> [side]
#   side=repo   —— 部署机侧：判定**即将被同步上去**的那份产物。
#                   引擎在 211 上是从同步树的 web/dist 种子化的，而
#                   DD_WEB_DIST_SRC 覆盖项不会转发到远端，所以这里必须
#                   判仓库默认路径，不能判覆盖路径（否则会出现「本地判的
#                   是一份、线上发的是另一份」）。
#   side=target —— 211 本机侧：判**远端真正要用的**那份（尊重
#                   DD_WEB_DIST_SRC 覆盖）。
# 任何一项不通过 ⇒ **die**（拒绝部署）。
# ⚠ 2026-10-20 修（逃生舱在本层是**死的**）：本函数原先在「逃生舱放行」时
#   返回 **1**，而调用方写的是 `dd_preflight_web_dist ... || exit 1`
#   ⇒ 返回 1 = 「失败」⇒ **带了 DD_ALLOW_STALE_WEB=1 也照样退出**，
#   逃生舱形同虚设。实测：2026-10-20 真机部署带着逃生舱仍被
#   「web/dist 陈旧」拦死在远端侧。
#   ⇒ 语义改为：**放行 ⇒ 返回 0**（告警已经 warn 过了），与 deploy-local.sh
#     的 `check_web_dist_freshness`（逃生舱 → warn + return 0）同一族口径。
#     本函数只在**必须拒绝**时 die（code=3「上一轮种子还在」或没开逃生舱）。
dd_preflight_web_dist() {
  local _root="$1" _side="${2:-target}" _rc=0 _code
  local _web_dist _web_src _mob_dist _mob_src
  if [[ "$_side" == "repo" ]]; then
    _web_dist="$_root/web/dist";      _web_src="$_root/web/src"
    _mob_dist="$_root/web-mobile/dist"; _mob_src="$_root/web-mobile/src"
  else
    _web_dist="${DD_WEB_DIST_SRC:-$_root/web/dist}";      _web_src="$_root/web/src"
    _mob_dist="${DD_MOBILE_DIST_SRC:-$_root/web-mobile/dist}"; _mob_src="$_root/web-mobile/src"
  fi
  # ⚠ 必须写成 `|| _code=$?`：set -e 下裸调用返回非零会让整个脚本直接退出，
  # 根本走不到下面的分诊。
  _code=0; dd_check_web_dist "$_web_dist" "$_web_src" "web" || _code=$?
  if (( _code != 0 )); then
    if [[ "$_code" == "3" || "$DD_ALLOW_STALE_WEB" != "1" ]]; then
      die "$DD_WEB_CHECK_ERR"
    fi
    warn "${DD_WEB_CHECK_ERR}（DD_ALLOW_STALE_WEB=1：放行，继续部署）"
  fi
  _code=0; dd_check_web_dist "$_mob_dist" "$_mob_src" "web-mobile" || _code=$?
  if (( _code != 0 )); then
    if [[ "$_code" == "3" || "$DD_ALLOW_STALE_WEB" != "1" ]]; then
      die "$DD_WEB_CHECK_ERR"
    fi
    warn "${DD_WEB_CHECK_ERR}（DD_ALLOW_STALE_WEB=1：放行，继续部署）"
  fi
  return $_rc
}

# dd_build_web_dist <repo 根>
#   在**部署机**侧把 web/ 与 web-mobile/ 的前端产物构建出来。
#
#   为什么必须有这一步（2026-10-22「llm.itestu.cn 打开是一段 JSON」事故）：
#   211 的前端是「部署机预构建 → 随 tar 上树 → 种子进容器」，引擎本身**不构建**
#   前端。历史口径把「构建」当成运维手册里的一条前置条件 ⇒ 漏了就出三种故障，
#   而且是**同一个根因链**：
#     ① dist 比源码旧 ⇒ 新鲜度门拦死整次部署（2026-10-22 用户实测）；
#     ② 带 DD_ALLOW_STALE_WEB=1 硬闯 ⇒ 线上是**旧 SPA**，但部署**显示成功**
#        （这比 ① 更坏：门被绕过了，缺陷被藏起来了）；
#     ③ dist 压根不存在（纯 API 形态）⇒ 容器里没有 /app/web/dist
#        ⇒ Go 的 streaming.NewStaticHandler 因目录不存在返回 nil
#        ⇒ GET / 落到「版本 JSON」分支 ⇒ **站点根路径是一段 JSON**。
#   ⇒ 把构建收进脚本：新鲜度门就从「运维手册里的前置条件」变成
#     「脚本自己保证的不变量」，②③ 两种失败形态也一起消失。
#
#   口径与 245/154 的 systemd 路径（scripts/deploy-seamless.sh）**完全一致**：
#     · 包管理器由 scripts/lib/node-pm.sh 单点决策（pnpm 官方 / npm 并行）；
#     · 依赖「缺失 **或** manifest 比 node_modules 新」才按 lockfile 重装
#       （pm_deps_stale，SSOT，两条部署路径共用同一个判据）；
#     · 构建失败 ⇒ die（绝不「构建失败就拿旧产物继续部署」）。
#
#   只在**部署机**侧跑（--via 分支）：211 上没有 node/pnpm，且源码在部署机上
#   才是最新的（远端树只是同步过去的快照）。远端那侧仍然只做新鲜度**判定**
#   （权威判据 = 远端树里真正要部署的那份）。
#
#   逃生舱：DD_SKIP_WEB_BUILD=1 跳过构建（离线/CI 场景）。注意它**不等于**
#   「部署旧前端」：跳过后新鲜度门照常判定，陈旧仍会 die；纯 API 形态要另外
#   显式 DD_ALLOW_STALE_WEB=1（引擎里已有这个逃生舱，语义不变）。
dd_build_web_dist() {
  # ⚠ bash 的 `local a=$1 b=$a` **不行**：local 会先把所有名字声明成未绑定
  #   的局部变量，再逐个赋值 ⇒ `b=$a` 展开时 a 还是未绑定 ⇒ set -u 直接
  #   「_root: unbound variable」把脚本打死（2026-10-22 实测，第一次跑就撞上）。
  #   ⇒ 分成两条 local。
  local _root="$1"
  local _pm_lib="$_root/scripts/lib/node-pm.sh"
  local _dir
  if [[ "${DD_SKIP_WEB_BUILD:-0}" == "1" ]]; then
    warn "DD_SKIP_WEB_BUILD=1：跳过前端自动构建（新鲜度门仍照常判定；纯 API 形态请另设 DD_ALLOW_STALE_WEB=1）"
    return 0
  fi
  [[ -f "$_pm_lib" ]] || die "缺少 ${_pm_lib}（前端包管理器 SSOT 不在场，无法构建前端）"
  # shellcheck source=/dev/null
  source "$_pm_lib"
  # 先把「这台机器能不能构建前端」这件事说清楚，别让 pnpm 缺失伪装成
  # 「安装失败」（node-pm.sh 的报错是「pnpm 与 npm 都不在 PATH 上」）。
  pm_resolve >/dev/null 2>&1 || die "未找到 node/pnpm（前端构建需要 Node.js 20+ 与 pnpm 或 npm）"
  for _dir in web web-mobile; do
    [[ -f "$_root/$_dir/package.json" ]] || die "缺少 $_root/$_dir/package.json（前端源码不在仓内，无法构建）"
    if pm_deps_stale "$_root/$_dir"; then
      log "前端依赖（${_dir}）缺失或过期，按 lockfile 安装"
      pm_install "$_root/$_dir" || die "前端依赖安装失败（${_dir}）—— 拒绝部署"
    fi
    log "构建前端（${_dir}）..."
    pm_run build "$_root/$_dir" || die "前端构建失败（${_dir}）—— 拒绝部署旧产物"
    [[ -f "$_root/$_dir/dist/index.html" ]] || die "前端构建结束但 $_root/$_dir/dist/index.html 不存在（构建产物不完整）—— 拒绝部署"
    log "前端产物就绪：$_root/$_dir/dist"
  done
  return 0
}

# redis-cli 认证参数（由 redis_auth_args 填充；见 Redis 探测段）
REDIS_AUTH=()

usage() { sed -n '2,40p' "$0" | sed 's/^# \{0,1\}//'; }

MODE=deploy
DD_ROLLBACK_SLOT=""
VIA=""
FORCE_REDIS_DB=""
# ★ 2026-11-02 第二十轮（F-21）：--force = 恢复**陈旧**的每目标本地锁。
#   ★ 默认关（0）⇒ **不传 --force 的既有调用方行为逐字不变** ⇒ 本文件是
#     共享部署引擎（192.168.31.32 的自动化在用）⇒ 这一点是硬约束。
#   ★ 本地锁在**部署机侧**获取（见下方部署锁段）⇒ 恢复也必须在同一台机器上做。
FORCE_LOCK_RECOVER=0
# 转发给远端引擎的参数（--via 本身不转发：远端是本机模式执行）。
# ★ 2026-10-20 修：原实现在参数循环里 shift 完再用 `$*` 转发 ⇒ `$*` 恒为空
#   ⇒ `--redis-db 9` 从未到达远端引擎（外壳文档里还写着能传）。
#   现在显式收集，别再靠 `$*`。
DD_ARGS=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --status)     MODE=status; DD_ARGS+=(--status); shift ;;
    --probe-only) MODE=probe-only; DD_ARGS+=(--probe-only); shift ;;
    --stop)       MODE=stop; DD_ARGS+=(--stop); shift ;;
    --rollback)
      [[ "$MODE" == "deploy" ]] || die "--rollback 必须单独选择运行模式"
      case "${2:-}" in a|b) DD_ROLLBACK_SLOT="$2" ;; *) die "用法：--rollback a 或 --rollback b" ;; esac
      MODE=rollback; DD_ARGS+=(--rollback "$DD_ROLLBACK_SLOT"); shift 2 ;;
    # ★ 双活副节点生命周期（2026-11-27 多节点轮）：起/停在役主槽之外的
    #   第二个流量节点（traffic-only）。两个模式在远端引擎里独立分派，
    #   与常规蓝绿部署互斥（见各自实现段的守卫）。
    # ★ 2026-11-27 真机修正：必须进 DD_ARGS。--via 非 deploy 模式只把
    #   DD_ARGS 转发到目标机（:632 bash '$_dd_tmp' ${_dd_args}）；只设 MODE
    #   不进 DD_ARGS ⇒ 远端引擎以默认 MODE=deploy 启动 ⇒ 同步树无 .git ⇒
    #   撞 DD_BUILD_SHA 身份门 die（--start-secondary 实测三次 FATAL 的根因）。
    --start-secondary) MODE=start-secondary; DD_ARGS+=(--start-secondary); shift ;;
    --stop-secondary)  MODE=stop-secondary;  DD_ARGS+=(--stop-secondary);  shift ;;
    --redis-db)   FORCE_REDIS_DB="${2:?--redis-db N}"; DD_ARGS+=(--redis-db "$FORCE_REDIS_DB"); shift 2 ;;
    --via)        VIA="${2:?--via HOST}"; shift 2 ;;
    # ★ --force **不转发**给远端（它是**部署机侧**的本地锁恢复，不是远端动作）。
    --force)      FORCE_LOCK_RECOVER=1; shift ;;
    -h|--help)    usage; exit 0 ;;
    *) die "unknown argument: $1 (see --help)" ;;
  esac
done
[[ -z "$DD_ROLLBACK_SLOT" || "$MODE" == "rollback" ]] || die "--rollback 必须单独选择运行模式"

DD_LOCK_SLOT_MUTATION=0
case "$MODE:$DD_TARGET" in
  rollback:*|stop:211|start-secondary:211|stop-secondary:211) DD_LOCK_SLOT_MUTATION=1 ;;
esac

CLAIM_FILE="$DD_STATE_DIR/redis-db.claim"
ENV_FILE="$DD_STATE_DIR/env/gateway.env"

# Forward only explicit candidate overrides. The DB boot budget is independent
# of the outer readiness and projection deadlines. Omission keeps Go defaults.
dd_statistics_candidate_env() {
  local key quoted
  DD_STATS_REMOTE_ENV=""
  DD_STATS_CONTAINER_ENV=()
  for key in LLM_GATEWAY_METRICS_INTERVAL LLM_GATEWAY_METRICS_BATCH_SIZE LLM_GATEWAY_METRICS_MAX_ROUNDS \
             LLM_GATEWAY_RECONCILIATION_SHADOW_ENABLED LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED \
             LLM_GATEWAY_DB_BOOT_RETRY_SECONDS; do
    if [[ -n "${!key:-}" ]]; then
      printf -v quoted '%q' "${!key}"
      DD_STATS_REMOTE_ENV+=" ${key}=${quoted}"
      DD_STATS_CONTAINER_ENV+=( -e "${key}=${!key}" )
    fi
  done
}
dd_statistics_candidate_env

# ── AUTO-GENERATOR-ENV:BEGIN ──
# Keep explicit false across blue/green releases. Never source the saved file:
# values must match Gateway's boolean grammar before persistence or SSH forwarding.
dd_auto_generator_env() {
  local env_file="$1" key value line
  AUTO_GENERATOR_ENV=()
  for key in LLM_GATEWAY_AUTO_TITLE_ENABLED LLM_GATEWAY_AUTO_SUMMARY_ENABLED; do
    if [[ -n "${!key+x}" ]]; then
      value="${!key}"
    elif [[ -n "$env_file" && -f "$env_file" ]]; then
      line="$(sed -nE "/^(export )?${key}=/p" "$env_file" | tail -1)"
      [[ -n "$line" ]] || continue
      value="${line#*=}"
      # The engine writes unquoted bools; accept matching operator-added quotes.
      case "$value" in
        \"*\") value="${value#\"}"; value="${value%\"}";;
        \'*\') value="${value#\'}"; value="${value%\'}";;
      esac
    else
      continue
    fi
    value="${value#"${value%%[![:space:]]*}"}"
    value="${value%"${value##*[![:space:]]}"}"
    case "$value" in
      1|t|T|true|TRUE|True) value=true;;
      0|f|F|false|FALSE|False) value=false;;
      *) die "invalid auto generator boolean: ${key}";;
    esac
    printf -v "$key" '%s' "$value"
    AUTO_GENERATOR_ENV+=("${key}=${value}")
  done
}
# ── AUTO-GENERATOR-ENV:END ──
# Validate before writes/SSH; a --via caller must not forward its local saved file.
if [[ "$MODE" != "rollback" ]]; then
  if [[ -n "$VIA" ]]; then
    dd_auto_generator_env ''
  else
    dd_auto_generator_env "$ENV_FILE"
  fi
fi

# ── 执行位置守卫（2026-10-15）────────────────────────────────────────
# 无参模式 = 「在 211 本机以 root 执行」：状态目录 /opt/llm-gateway-go-211、
# 本机 docker 容器探测、docker build、127.0.0.1:8781 就绪探测全是目标机
# 语境。在部署机（macOS）上裸跑会在 mkdir /opt/llm-gateway-go-211 处报
# Permission denied——那不是权限配置问题，是执行位置不对；而且就算 sudo
# 建出目录，后面操作的也是 Mac 自己的 docker 而不是 211 的。远程部署一律
# 走 --via（tar 同步仓库 → ssh 到目标机以 root 重跑本脚本）。
if [[ -z "$VIA" && "$(uname -s)" == "Darwin" ]]; then
  die "检测到在 macOS 上以本机模式运行。本脚本无参模式必须在目标机（${DD_HOST:-本地}）本机以 root 执行（状态目录 ${DD_STATE_DIR} 是 Linux 路径）；从部署机远程部署请用对应的薄外壳（如 scripts/deploy-211.sh）或 $0 --via ${DD_HOST}（基础镜像可用 DD_GO_BASE_IMAGE/DD_RUNTIME_BASE_IMAGE 覆盖）"
fi

# =============================================================================
# --via：把当前仓库同步到目标机并在目标机上执行本脚本
# =============================================================================
if [[ -n "$VIA" ]]; then
  # ── 主机信息随行清单（两种 --via 路径共用）────────────────────────────
  # 用显式清单而不是「导出全部 DD_*」——内部量（DD_SWITCHED / DD_CANDIDATE_SLOT 等）
  # 转发过去只会制造歧义。
  # ⚠⚠ 2026-10-20 修（会让部署直接失败的一类）：**repo 相对派生的量不能转发**。
  #   DD_WEB_DIST_SRC / DD_MOBILE_DIST_SRC / DD_CONFIGS_SRC 在引擎顶部按
  #   `$DD_REPO_ROOT/<x>` 算出来，而 DD_REPO_ROOT **两侧不同**（部署机是
  #   /Users/…/llm-gateway-go，远端是 /root/llm-gateway-go-211）。
  #   转发过去 = 远端拿着 macOS 路径去种子化 ⇒ 前端产物「缺失」⇒ 撞
  #   「上一轮种子还在」判定 ⇒ **部署直接 die**；configs 则是静默回落内置
  #   脱敏集（sensitive_patterns.yaml 没种进去）。⇒ 一律**不转发**，
  #   让远端按自己的 DD_REPO_ROOT 重算。
  # ★ DD_GOACOS_* **必须**在这份清单里（2026-11-03 补）：
  #   切流时「同步登记注册表」由 dd_switch_upstream → dd_register_goacos 完成，
  #   而它读的就是这几个量。**不转发 ⇒ 远端拿到的只是引擎默认**：
  #   地址 / IP / 服务名 / 命名空间 / 分组恰好都有兜底（IP 还能退到 DD_HOST，
  #   而 DD_HOST 在清单里）⇒ **唯独 DD_GOACOS_ENV 没有兜底** ⇒ 注册实例的
  #   metadata 会少 `env` 键（消费方不按它过滤 ⇒ 不致命，但形状与编排台自己
  #   注册的条目不一致）。⇒ 门：scripts/deploy-seamless-goacos_test.sh 断言
  #   deploy-211.sh 导出的**每个** DD_GOACOS_* 都在这份转发清单里。
  _dd_fwd=""
  for _v in DD_TARGET DD_HOST DD_STATE_DIR DD_REMOTE_ROOT DD_NETWORK \
            DD_SLOT_A_PORT DD_SLOT_B_PORT DD_CONTAINER_PREFIX DD_IMAGE \
            DD_GW_DATA_ROOT DD_NGINX_CONF DD_NGINX_UPSTREAM DD_DOMAIN \
            DD_PG_DB DD_PG_USER DD_PG_CONTAINER DD_PG_IMAGE DD_PGCOLUMNAR_VER \
            DD_REDIS_CONTAINER DD_REDIS_IMAGE DD_REDIS_DB_START DD_REDIS_DB_END \
            DD_BASE_REGISTRY DD_GO_BASE_IMAGE DD_RUNTIME_BASE_IMAGE \
            DD_LOCAL_IMAGE_BUILD DD_PREBUILT_IMAGE_FILE DD_PREBUILT_IMAGE_SHA256 \
            DD_PREBUILT_IMAGE_ID DD_PREBUILT_IMAGE_REF \
            DD_ALLOW_STALE_WEB DD_PUBLIC_PROBE_IP DD_ADMIN_USER \
            DD_SKIP_LOGIN_SMOKE DD_SYNC_ADMIN_PASSWORD DD_REQUIRE_REQUEST_METRICS DD_REQUEST_METRICS_WAIT_SECS OMNIFREE_ENABLED LLM_GATEWAY_HARD_BLOCK_RULES \
            LLM_GATEWAY_PROBE_LANE_PHYSICAL LLM_GATEWAY_INGRESS_MAX_CONCURRENT \
            INFRASTRUCTURE_PROXY_ENABLED MEMORA_URL \
            LLM_GATEWAY_AUTO_TITLE_ENABLED LLM_GATEWAY_AUTO_SUMMARY_ENABLED \
            LLMGatewayAutoLLMEndpoint LLMGatewayAutoLLMApiKey LLMGatewayAutoLLMModel \
            LLMGatewayAutoLLMTimeout LLMGatewayAutoLLMMaxTokens LLM_GW_TEST_MODE_TOKEN \
            LLM_GATEWAY_USE_V2_PIPELINE \
            LLMGatewayPIErrorCollectorEnabled LLMGatewayPIErrorAnalysisEnabled \
            LLMGatewayPIErrorAnalysisModel LLMGatewayPIErrorAnalysisTimeoutSec \
            LLM_GATEWAY_ANALYSIS_BASE_URL LLM_GATEWAY_ANALYSIS_API_KEY \
            DD_GOACOS_ADDR DD_GOACOS_IP DD_GOACOS_SERVICE DD_GOACOS_NAMESPACE \
            DD_GOACOS_GROUP DD_GOACOS_ENV DD_REMOTE_LOCK_PATH DD_TEST_GO_BIN PROBE_TIMEOUT_SECS \
            DD_REPLICA_COUNT LLM_GATEWAY_REPLICA_COUNT; do
    if [[ -n "${!_v+x}" ]]; then _dd_fwd+=" ${_v}='${!_v}'"; fi
  done
  _dd_fwd+="$DD_STATS_REMOTE_ENV"
  _dd_args="${DD_ARGS[@]+"${DD_ARGS[@]}"}"

  # ── 非 deploy 模式（含 --rollback）───────────────────────────────────
  # 这些模式只依赖 docker 与环境变量，**不需要仓库内容** ⇒ 不同步工作树
  # （同步会 rm -rf 目标树，对「只想看一眼状态」是过大的副作用）。
  # 做法：只把引擎单文件送到目标机临时路径跑，跑完即删。
  if [[ "$MODE" != "deploy" ]]; then
    # ★ 2026-11-05：引擎与 **upstream 判定脚本**一起投递（同一目录结构）。
    #   根因：引擎默认从「脚本自己所在目录」找 ops/nginx-upstream-port.py ⇒
    #   ⇒ 只送引擎单文件时那个路径在目标机上不存在 ⇒ dd_upstream_port 恒为空 ⇒
    #   ⇒ --status 报「upstream=读不到」⇒ 活跃槽**只能**回退到状态文件 ⇒
    #   ⇒ 而状态文件可能与 nginx 实况脱节（2026-11-05 实测：状态文件说槽 a、
    #      upstream 实为槽 b）⇒ ⇒ 体检结论失真 ⇒ 「事实优先」的语义失效。
    #   ⇒ ⇒ 判定脚本必须随行（每次跑用**独立目录**，避免并发时互删对方的文件）。
    _dd_tmpdir="$(ssh "$VIA" 'mktemp -d /tmp/dd-engine.XXXXXX')" \
      || die "在 ${VIA} 上准备临时目录失败"
    _dd_tmp="${_dd_tmpdir}/deploy-seamless-docker.sh"
    _dd_helper="${_dd_tmpdir}/ops/nginx-upstream-port.py"
    log "远程执行 ${MODE}（送引擎 + upstream 判定脚本，不同步仓库）..."
    ssh "$VIA" "mkdir -p '${_dd_tmpdir}/ops'" || die "在 ${VIA} 上准备临时目录失败"
    scp "$DD_REPO_ROOT/scripts/deploy-seamless-docker.sh" "$VIA:$_dd_tmp" \
      || die "引擎单文件投递到 ${VIA} 失败"
    scp "$DD_REPO_ROOT/scripts/ops/nginx-upstream-port.py" "$VIA:$_dd_helper" \
      || die "upstream 判定脚本投递到 ${VIA} 失败（--status 会退化成「读不到 upstream」）"
    if [[ "$DD_LOCK_SLOT_MUTATION" == "1" ]]; then
      if [[ -z "${AIAN_DEPLOY_LIB:-}" ]]; then
        # shellcheck source=deploy-lib-resolve.sh
        source "$(dirname "${BASH_SOURCE[0]}")/deploy-lib-resolve.sh"
      fi
      scp "$AIAN_DEPLOY_LIB/lock.sh" "$VIA:$_dd_tmpdir/lock.sh" \
        || die "部署锁脚本投递到 ${VIA} 失败"
      _dd_fwd+=" AIAN_DEPLOY_LIB='$_dd_tmpdir'"
    fi
    ssh "$VIA" "chmod +x '$_dd_tmp' && DD_BUILD_SHA=''${_dd_fwd} bash '$_dd_tmp' ${_dd_args}; rc=\$?; rm -rf '$_dd_tmpdir'; exit \$rc"
    exit $?
  fi

  # ── 目标机侧锁用的 ssh 管道（与 deploy-seamless.sh 的 remote_ssh_pipe 同形）──
  _dd_target_ssh() { ssh "$VIA" "$1"; }
  # 释放远端锁：只释放**自己拿的**那把（继承来的不动 ⇒ 不误删别人的锁）。
  dd_release_target_lock_remote() {
    [[ "${DD_TARGET_LOCK_OWNED:-0}" == "1" ]] || return 0
    DD_TARGET_LOCK_OWNED=0
    DD_TARGET_LOCK_HELD=0
    lock_release_remote _dd_target_ssh "$DD_TARGET_LOCK_PATH" >/dev/null 2>&1 || true
  }

  # ── 部署锁（deploy-lib lock.sh，与 deploy-seamless 同一族 SSOT）────────
  # --via 全程是部署机侧的连续 ssh 步骤（rm → tar 同步 → 清理 → 远端执行），
  # 锁必须在部署机侧包住全程：两个并发 --via 会在 rm -rf vs tar 解包处互相
  # 炸（2026-10-14/15 三次实测 "Directory not empty"/"Cannot mkdir"）。
  # 锁不在场（如 211 本机模式无 deploy-lib）时 warn 跳过，行为同旧版。
  _dd_lib_resolve="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/deploy-lib-resolve.sh"
  if [[ -f "$_dd_lib_resolve" ]]; then
    # shellcheck source=deploy-lib-resolve.sh
    source "$_dd_lib_resolve"
  fi
  if [[ -n "${AIAN_DEPLOY_LIB:-}" && -f "$AIAN_DEPLOY_LIB/lock.sh" ]]; then
    # shellcheck source=/dev/null
    source "$AIAN_DEPLOY_LIB/lock.sh"
    LOCK_LOCAL_TARGET="$DD_TARGET"
    # ★ 2026-11-02 第二十轮（F-21）：--force ⇒ 先恢复**陈旧**的本地锁再获取。
    #   ★ 默认关 ⇒ 不传 --force 时下面这一行**不执行** ⇒ 与改动前逐字同行为。
    #   ★ 顺序是硬的：**先恢复、后获取** —— 反过来的话，恢复会把刚拿到的锁拆掉。
    #   ★ lock_recover_local 内部**只**在持有者已死（或可判定为部署进程）时才
    #   动手；活的持有者一律拒删（返回非 0 ⇒ 这里 die，不硬抢）。
    if [[ "${FORCE_LOCK_RECOVER:-0}" == "1" ]]; then
      log "--force：尝试恢复陈旧的 ${DD_TARGET} 本地锁…"
      lock_recover_local "$DD_TARGET" 1 \
        || die "--force：恢复陈旧锁失败（活着的持有者一律不硬抢；请等它跑完，或确认无存活部署进程后手工处理）"
    fi
    if ! lock_acquire_local; then
      die "另一个 ${DD_TARGET} 部署正在本机进行（锁：${LOCK_LOCAL_DIR}）。并发会话请等待其完成；确认无存活部署进程后可 rm -rf 该锁目录重试（勿在对方运行时硬抢）"
    fi
    # ★ 退出码必须被保住（2026-10-22 修）：EXIT trap 的**最后一条命令的退出码**
    #   会成为整个脚本的退出码。原写法 `trap 'lock_release_local' EXIT` 里
    #   lock_release_local 末尾是 `rm -rf`（成功 ⇒ 0）⇒ 任何**隐式**失败
    #   （set -u 的未绑定变量、set -e 的命令失败）都会把退出码洗成 **0**
    #   ⇒ 部署其实没发生，调用方却拿到「成功」。
    #   实测（2026-10-22）：第一次跑自动构建就被 `_root: unbound variable`
    #   打死，而 deploy-211.sh 的退出码是 **0** —— 正是「部署结果是错的」
    #   那种形态（人看到绿字，线上没变）。
    #   ⇒ 先把入口退出码存下来，释放锁之后再用它退出；
    #     并交给 dd_exit_guard_finalize 判「有没有走到完成标记」（fail-closed）。
    #   ⚠ `lock_release_local || true`：锁清理失败不能反过来盖掉原始失败码。
    #   ⚠ dd_release_build_lock || true：同上（共享构建锁的清理也不能盖掉原始码）。
    trap 'rc=$?; lock_release_local || true; dd_release_build_lock || true; dd_release_target_lock_remote || true; dd_exit_guard_finalize "$rc"' EXIT
    log "已取得 ${DD_TARGET} 部署锁: ${LOCK_LOCAL_DIR}"
    # ── 目标机侧部署锁（跨机器互斥；见上方「目标机侧部署锁」注释块）──────
    #   ★ 必须在**同步仓库之前**拿：同步那步会**清空目标机上的工作树**再解包
    #   ⇒ ⇒ 它落在**目标机的那份工作树**上 ⇒ ⇒ 两次并发部署会在同一棵树上互踩。
    if [[ "${DD_TARGET_LOCK_SKIP:-0}" != "1" ]]; then
      if [[ "${FORCE_LOCK_RECOVER:-0}" == "1" ]]; then
        log "--force：尝试恢复 ${DD_TARGET} 目标机上的陈旧部署锁…"
        lock_recover_remote _dd_target_ssh "$DD_TARGET" "$DD_TARGET_LOCK_PATH" 1 \
          || die "--force：恢复目标机部署锁失败（活着的持有者一律不硬抢；跨机器来源的锁**无法在本机判活**⇒ 必须先到持有者那台机器上确认它已结束，再重跑或设 DD_FORCE_FOREIGN_LOCK=1）"
      fi
      if ! lock_acquire_remote _dd_target_ssh "$DD_TARGET" "$DD_TARGET_LOCK_PATH"; then
        die "另一个部署正在对 ${DD_TARGET} 执行远端阶段（目标机锁 ${DD_TARGET_LOCK_PATH}）—— 拒绝并发部署。
      ★ 蓝绿是「两个固定槽位 + 一条 upstream」⇒ 两次部署同时跑会**互相切流、互相停对方的槽**
        （其中一个甚至会被对方的「起候选槽」那步 docker rm -f 直接删掉）⇒ ⇒ 502。
      ⇒ 等对方跑完再重试；若确认对方已死（锁里的 pid 是**部署机侧**的 pid），
        可用 --force 重跑（本脚本只回收【本机来源且持有者已死】的锁；活的一律不硬抢；
        ★ 跨机器来源的锁因**无法在本机判活**⇒ 一律拒绝自动回收 ⇒ 需人工确认持有者已死后设 DD_FORCE_FOREIGN_LOCK=1）。"
      fi
      DD_TARGET_LOCK_HELD=1
      DD_TARGET_LOCK_OWNED=1
      # 子进程（目标机上的引擎）**不再拿**这把锁 ⇒ 父子不自踩。
      _dd_fwd+=" DD_TARGET_LOCK_HELD=1"
      log "已取得目标机侧部署锁: ${DD_TARGET_LOCK_PATH}（@ ${DD_TARGET}）"
    else
      warn "DD_TARGET_LOCK_SKIP=1 ⇒ 本次部署**没有**目标机侧互斥保护（并发部署会互抢槽位）"
      # 父进程不拿 ⇒ 子进程**也不能自己拿**（否则子进程会在目标机上建锁失败，
      # 或者在真机上把「没保护」这件事悄悄变成「有保护」——两个都不对）。
      _dd_fwd+=" DD_TARGET_LOCK_SKIP=1"
    fi
    # ★ 共享构建锁（2026-10-23 12h 审计轮修）：与 deploy-seamless.sh（245/154
    #   systemd 路径）**同一把**（kx-llm-gateway-build.lock）。
    #   ⇒ 理由见上面 dd_release_build_lock 的注释：每目标部署锁只挡「同目标的两个
    #   --via」，**挡不住「211 docker × 245 systemd」** ⇒ ⇒ 两者会同时写同一份 dist。
    #   ⇒ 拿不到就**拒绝部署**（fail-closed）：宁可不部署，也不要产出一份半截 dist。
    LOCK_LOCAL_BUILD_DIR="${TMPDIR:-/tmp}/kx-llm-gateway-build.lock"
    LOCK_BUILD_TARGET="$DD_TARGET"
    if ! lock_acquire_build; then
      die "共享构建锁被占用（${LOCK_LOCAL_BUILD_DIR}）—— 另一个部署正在改这个共享 checkout（version / web/dist / 本地暂存）⇒ 请等它结束后再重试（勿在对方运行时硬抢）"
    fi
    DD_BUILD_LOCK_HELD=1
    log "已取得共享构建锁: ${LOCK_LOCAL_BUILD_DIR}"
  else
    warn "deploy-lib lock.sh 不在场，本次无部署锁（并发部署可能互相踩）—— ★ 这也意味着【共享构建锁】同样不可用 ⇒ ⇒ 跨部署路径（211 docker × 245/154 systemd）并发写同一份 web/dist 时【没有串行保护】"
  fi
  # ★ 构建提交号随行：目标树不带 .git，远端只能从这里拿到真实 HEAD，用来改写
  #   种子 version.json（否则 /version 显示的是工作区里别的部署留下的戳）。
  #
  # ★★ 必须**在构建前端之前**取（2026-10-22 修）：前端构建会**重新生成**
  #   web/public/menu-config.json（exported_at 每次都是当前时间戳）⇒ 构建一
  #   跑，工作树就「脏」了 ⇒ 随后的 dirty 判定恒为真 ⇒ **每次部署都带
  #   -dirty 后缀**，哪怕源码一个字没改 ⇒ 这个标记就永久失去了告警价值。
  #   ⇒ 取值时机挪到构建之前：
  #     · 源码真的漂了（有人改了 web/src 却没提交）⇒ 仍然是 -dirty（告警有效）；
  #     · 只是构建产物的时间戳变了 ⇒ 不再误报。
  #   （构建生成的那份 menu-config.json 仍会随 tar 上树 —— 那本来就是
  #     要进 SPA 的构建产物。）
  # ★ 2026-10-28 修：显式给的 DD_BUILD_SHA 不被 git 覆盖。
  #   理由：这一行原本**无条件**用 git rev-parse 的结果覆盖 DD_BUILD_SHA ⇒
  #   运维在部署机上 `export DD_BUILD_SHA=<号>` 的逃生门被静默吃掉 ⇒ 运维
  #   声明的身份永远到不了目标机（目标机侧会因空号而 fail-closed ⇒ 部署
  #   变成「两条出路都走不通」的死路）。
  #   ⇒ 语义改为：**显式给的值优先**（运维声明）；没给才从 git 取。
  #   ⇒ dirty 判定只对 git 取到的号有意义（声明的号是运维自称，不追加
  #     -dirty——追加反而会让「声明的号」与「实际树」的关系更难读）。
  if [[ -z "${DD_BUILD_SHA:-}" ]]; then
    DD_BUILD_SHA="$(git -C "$DD_REPO_ROOT" rev-parse --short=8 HEAD 2>/dev/null || true)"
    # ★ 2026-10-23（12h 审计轮修）：dirty 判定**排除三个版本产物**。
    #   理由：bump-version.sh（systemd 路径 245/154 的 1/9 步）会改
    #   VERSION / version.json / web/public/version.json 三个**被 git 跟踪**的文件
    #   **且从不提交** ⇒ ⇒ 任意一次 245/154 部署之后，这个共享 checkout 就长期脏
    #   ⇒ ⇒ 若把它们算进 dirty 判定 ⇒ ⇒ 2026-10-22 那次「版本戳不再恒带 -dirty」
    #   ⇒ ⇒ 的修复会**从另一扇门被原样顶回来**（告警永久失效）。
    #   ⇒ 版本产物的漂移 ≠ 源码漂移 ⇒ ⇒ 故排除。
    #   ★ 2026-10-30（24h 审计第 8 轮）：menu-config.json 加入豁免——它本来就是
    #     【本脚本自己】在后续步骤里重新生成的构建再生产物（exported_at 时间戳
    #     每次都变 ⇒ 只要有人跑过一次构建，共享 checkout 就长期脏），
    #     与 VERSION 家族同性质 ⇒ 排除（源码真漂时仍会带 -dirty，告警有效）。
    #   ⇒ 门：scripts/ursmcheck/deploy_shared_build_lock_guard_test.go 判据④。
    if [[ -n "$DD_BUILD_SHA" && -n "$(git -C "$DD_REPO_ROOT" status --porcelain --untracked-files=no -- . ':(exclude)VERSION' ':(exclude)version.json' ':(exclude)web/public/version.json' ':(exclude)web/public/menu-config.json' 2>/dev/null)" ]]; then
      DD_BUILD_SHA="${DD_BUILD_SHA}-dirty"
    fi
  else
    log "DD_BUILD_SHA=${DD_BUILD_SHA} 为显式声明（不取 git、不追加 -dirty；部署机侧的运维声明）"
  fi
  # ★ 前端自动构建（2026-10-22）：**先构建，再判新鲜度**。
  # 顺序不能反：门判的是「产物是否比源码新」，不构建就判 ⇒ 门只会把
  # 「运维忘了 build」翻译成一句 FATAL，而正确形态是「脚本自己把产物构建出来」。
  # 构建发生在**部署机**侧（211 上没有 node/pnpm），产物随后随 tar 上树，
  # 远端那道门（权威判据 = 远端树里真正要部署的那份）就自然通过。
  #
  # ★★★ 2026-10-23（12h 审计轮）**订正本行原注释**：
  #   原注释写「放在**拿锁之后**：两个并发部署不能同时构建同一份 dist」。
  #   ⇒ ⇒ **这句只对「同目标的两个 --via」成立**，对「211 docker × 245 systemd」
  #   ⇒ ⇒ **不成立**（两把锁互不排斥）⇒ ⇒ 它是一条**假不变量**。
  #   ⇒ ⇒ 现在真正保证这件事的是**上面那道共享构建锁**（与 deploy-seamless.sh 同一把）：
  #   ⇒ ⇒ 凡是写这个 checkout 的路径都必须拿它 ⇒ ⇒ 跨路径也串行。
  #   ⇒ 门：scripts/ursmcheck/deploy_shared_build_lock_guard_test.go 判据①（顺序）。
  dd_build_web_dist "$DD_REPO_ROOT"
  # ★ 前端产物新鲜度门（2026-10-20 211 502 事故收口）：**在同步之前**判。
  # 事故形态：这道门原先跑在「旧容器已 rm 之后」，一失败就等于「一次部署失败
  # = 服务下线」（llm.itestu.cn 502，根因见 dd_preflight_web_dist 注释）。
  # 放在部署机侧 = 最早可判点：不 sync、不 build、不 push，线上毫发无损。
  dd_preflight_web_dist "$DD_REPO_ROOT" repo || exit 1
  # ★★ 2026-12-21（本地镜像构建轮）：DD_LOCAL_IMAGE_BUILD=1 ⇒ 本地 Docker 构建
  #   目标环境 linux/amd64 运行镜像，只同步「远端引擎最小载荷」+ 上传镜像归档；
  #   目标机 `docker load` 并校验 sha256/镜像 ID/平台后直接起槽（跳过远端
  #   apk/npm/go 构建与整仓 tar）。默认 0 ⇒ 不设该开关时逐字走下方既有全仓
  #   同步 + 目标机构建路径（既有门不变）。
  DD_LOCAL_IMAGE_BUILD="${DD_LOCAL_IMAGE_BUILD:-0}"
  if [[ "$DD_LOCAL_IMAGE_BUILD" == "1" ]]; then
    _dd_local_lib="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/deploy-local-image.sh"
    [[ -f "$_dd_local_lib" ]] || die "缺少本地镜像构建库：${_dd_local_lib}"
    # shellcheck source=lib/deploy-local-image.sh
    source "$_dd_local_lib"
    DD_BUILD_TAGS="${LLM_GATEWAY_BUILD_TAGS-storage_s3,storage_oss}"
    _dd_prebuilt_ref="llm-gateway-local:${DD_BUILD_SHA}"
    _dd_prebuilt_dir="$DD_REPO_ROOT/.build-local/prebuilt-image"
    mkdir -p "$_dd_prebuilt_dir"
    # 只保留本次构建的镜像归档（每次约 95MB，旧 sha 的归档不再需要）
    # ★ -H：`.build-local` 是符号链接时（干净工作树部署），不加 -H 的 find 不会进入
    #   链接指向的目录 ⇒ 旧归档清不掉。-H 只跟随**命令行参数**上的符号链接。
    find -H "$_dd_prebuilt_dir" -maxdepth 1 -type f -name 'llm-gateway-*.tar.gz' -delete 2>/dev/null || true
    _dd_prebuilt_tar="${_dd_prebuilt_dir}/llm-gateway-${DD_BUILD_SHA}.tar.gz"
    dd_local_build_prebuilt_image "$DD_REPO_ROOT" "$_dd_prebuilt_ref" "$_dd_prebuilt_tar"

    # 远端引擎最小载荷：只含它运行时真正读取的文件（不再整仓 tar + 远端编译）。
    # 新增远端引擎依赖时必须同步补进这份清单（缺项在下面立即 die）。
    _dd_min_paths=(
      Dockerfile
      version.json
      configs
      deploy/sql
      provider/client.go
      scripts/ops
      scripts/apply-db-revision-sequence.sh
      scripts/deploy-lib-resolve.sh
      scripts/deploy-lib-candidates.sh
      scripts/deploy-seamless-docker.sh
      web/dist
      web/src
      web-mobile/dist
      web-mobile/src
      sql
    )
    for _dd_p in "${_dd_min_paths[@]}"; do
      [[ -e "$DD_REPO_ROOT/$_dd_p" ]] || die "最小部署载荷缺项：${DD_REPO_ROOT}/${_dd_p}（远端引擎需要它；请补进 --via 最小载荷清单）"
    done
    log "同步最小部署载荷到 $VIA:${DD_HOST}（${#_dd_min_paths[@]} 项，替代整仓同步）..."
    ssh "$VIA" "rm -rf '$DD_REMOTE_ROOT' && mkdir -p '$DD_REMOTE_ROOT'"
    _tar_min=(tar -C "$DD_REPO_ROOT")
    if [[ "$(uname -s)" == "Darwin" ]]; then
      export COPYFILE_DISABLE=1
      _tar_min+=(--no-xattrs)
      tar --help 2>&1 | grep -q -- '--no-mac-metadata' && _tar_min+=(--no-mac-metadata)
    fi
    _tar_min+=(-cf - "${_dd_min_paths[@]}")
    "${_tar_min[@]}" | ssh "$VIA" "tar --no-xattrs --no-same-owner --no-same-permissions --overwrite --warning=no-timestamp -C '$DD_REMOTE_ROOT' -xf - && \
          find '$DD_REMOTE_ROOT' -name '._*' -type f -delete && \
          find '$DD_REMOTE_ROOT' -name '.DS_Store' -type f -delete" \
      || die "最小部署载荷同步到 $VIA 失败"
    ssh "$VIA" "test -f '$DD_REMOTE_ROOT/scripts/deploy-seamless-docker.sh'" \
      || die "最小载荷同步后远端缺少 scripts/deploy-seamless-docker.sh；拒跑部署"

    # 上传镜像归档：ssh 重定向（不依赖 scp）；目标机侧再校验 sha256 → docker load
    # → 校验镜像 ID/平台（见远端 dd_load_prebuilt_image）。
    # ★ 2026-12-22：镜像按内容寻址（ID 相同即同一份）⇒ 目标机已有同 ID 镜像时
    #   **跳过 90M+ 上传与 docker load**，远端只做 ID/平台复核与 tag。
    _dd_img_remote="$DD_REMOTE_ROOT/.dd-prebuilt-image.tar.gz"
    _dd_remote_img_id="$(ssh "$VIA" "docker image inspect '${_dd_prebuilt_ref}' --format '{{.Id}}' 2>/dev/null" || true)"
    if [[ -n "$_dd_remote_img_id" && "$_dd_remote_img_id" == "$DD_LOCAL_IMAGE_ID" ]]; then
      log "目标机已有同 ID 镜像（${DD_LOCAL_IMAGE_ID:0:19}…）⇒ 跳过上传与 docker load"
      _dd_fwd+=" DD_PREBUILT_IMAGE_ID='${DD_LOCAL_IMAGE_ID}' DD_PREBUILT_IMAGE_REF='${_dd_prebuilt_ref}' DD_PREBUILT_IMAGE_PRESENT='1'"
      log "预构建镜像就绪：ref=${_dd_prebuilt_ref} id=${DD_LOCAL_IMAGE_ID:0:19}…（远端复核 ID/平台后直接起槽）"
    else
    log "上传预构建镜像归档到 $VIA:${_dd_img_remote}（$(du -h "$_dd_prebuilt_tar" | awk '{print $1}')）..."
    ssh "$VIA" "rm -f '$_dd_img_remote'" || die "清理远端旧预构建镜像归档失败"
    ssh "$VIA" "cat > '$_dd_img_remote'" < "$_dd_prebuilt_tar" || die "上传预构建镜像归档到 $VIA 失败"
    _dd_img_remote_sha="$(ssh "$VIA" "sha256sum '$_dd_img_remote' | awk '{print \$1}'")" \
      || die "计算远端镜像归档 sha256 失败"
    [[ "$_dd_img_remote_sha" == "$DD_LOCAL_IMAGE_SHA256" ]] \
      || die "远端镜像归档 sha256 不一致（远端=${_dd_img_remote_sha:-空} 本地=${DD_LOCAL_IMAGE_SHA256}）⇒ 拒绝继续（不把半截/串包的镜像发上线）"
    _dd_fwd+=" DD_PREBUILT_IMAGE_FILE='$_dd_img_remote' DD_PREBUILT_IMAGE_SHA256='${DD_LOCAL_IMAGE_SHA256}' DD_PREBUILT_IMAGE_ID='${DD_LOCAL_IMAGE_ID}' DD_PREBUILT_IMAGE_REF='${_dd_prebuilt_ref}'"
    log "预构建镜像就绪：ref=${_dd_prebuilt_ref} id=${DD_LOCAL_IMAGE_ID:0:19}… sha256=${DD_LOCAL_IMAGE_SHA256:0:12}…（远端将 docker load 并校验后直接起槽）"
    fi
  else
  log "同步仓库到 $VIA:${DD_HOST} ..."
  # 先在目标端把工作树整体清空——tar 解包不会删目标已有文件，旧部署残留的
  # macOS `._*` 元数据 / .env* 会一直挂在那让 docker COPY 重新带进镜像。
  # 2026-10-13 真机第三轮翻车根因：第一次同步带进去了 `._*`，加 --exclude 重跑也没用。
  ssh "$VIA" "rm -rf '$DD_REMOTE_ROOT' && mkdir -p '$DD_REMOTE_ROOT'"
  # 用 tar over ssh 排除体积大/无用目录，避免 node_modules、.git 拖慢或撑爆磁盘。
  # .env* 必须排干净：Dockerfile 里是 `COPY . .`，而 .dockerignore 并不排除
  # .env*，所以一旦把 .env.local 同步过去，它的 admin key / secret / 口令就会
  # 进 docker build 上下文、留在镜像层里（docker history 就能翻出来）。
  # ._* / .DS_Store 排除：macOS 同步到 Linux 时 AppleDouble 元数据会进 go:embed，
  # i18n 加载 `._ar.json` 直接 panic invalid character '\x00'。见真机 2026-10-13 翻车。
  # ⚠ 不要排除任何形态的 dist：macOS bsdtar 的 exclude 对无通配模式也按
  # 「任意尾部路径段」语义匹配（实测 --exclude=dist 与 --exclude=./dist 都会
  # 命中 web/dist），root 的 admin SPA 与 /m 移动端就没了——llm.itestu.cn
  # 打开只剩版本 JSON（2026-10-15 两轮实测）。目标树每次同步前整体 rm -rf
  # 重建，陈旧 dist 残留不成立；前端 dist 由部署机预构建后随树上树。
  # ⚠ 同样不要 --exclude=build：会误伤 vendor/.../api/types/build/*.go
  # （2026-10-15 12h 审计 P2）。仓库根无 build/ 目录；大缓存用 .build-local。
  # macOS bsdtar 默认把 quarantine/provenance xattr 打进 archive，GNU tar 刷屏
  # Ignoring unknown extended header；偶发半截同步 → 远端缺 scripts/（RC=127）。
  # COPYFILE_DISABLE + --no-xattrs/--no-mac-metadata（有则用）关掉资源叉/xattr。
  # ── 同步清单（2026-11-05 效率轮：find 精确剪枝）────────────────────────
  #   ★ 为什么不能再用 --exclude 表达这些目录（**本机实测**）：
  #     macOS bsdtar 的 --exclude 按**路径段**匹配、**不分深度** ⇒
  #     `--exclude=gateway` 会把 **cmd/gateway/**（主包源码，200 个跟踪文件）一起排掉
  #     ⇒ ⇒ 构建上下文里没有主包 ⇒ 镜像里没有 cmd/gateway ⇒ 产出**不含网关**的镜像。
  #     实测：--exclude=gateway / --exclude=./gateway / --exclude=*/gateway
  #           **三种写法都**命中 cmd/gateway/main.go。
  #   ⇒ ⇒ 改用 **find -path 精确剪枝**（-path 匹配**整条路径** ⇒ 不会误伤同名子目录）。
  #   ★★ `-mindepth 1` 是**硬要求**：find 默认会把 `.`（根目录自身）也列出来 ⇒
  #     tar -T 看到 `.` 就会**递归整棵树**（实测打出 16GB 的 tar！）⇒ ⇒ 必须剪掉根条目。
  #   ★ 剪掉的全是**本地构建/运行残留**（实测每个都是 **0 个 git 跟踪文件**）：
  #     logs/ run/ bin/ gateway/ llm-gateway/ gateway-v2/ quality-monitor/
  #     .codegraph/ .audit-validation/ llm-gateway-go.linux.amd64
  #   ★ 体量（实测）：剪枝前同步集合 **1.5GB**（远端树落盘 1.1GB）⇒ 剪枝后 ~百MB 级。
  #   ★ 顺带修掉一个**安全问题**：run/ 里存着 admin 口令散列、active-port 等运行态，
  #     旧口径**每次部署都往目标机传一遍** ⇒ 现在不传了。
  #   ★ 保留（这些都是**被跟踪**的，剪掉就构建不出来）：
  #     docs/（仓库知识）· vendor/（离线构建：go mod download 不可用时仍能构建）
  #     sql/（迁移）· cmd/gateway/（主包源码）· web/src/ + web/dist/（前端）
  _dd_sync_list="$(mktemp -t dd-sync-list.XXXXXX)"
  (
    cd "$DD_REPO_ROOT" && find . -mindepth 1 \
      \( -name .git -o -name node_modules -o -name .build-local \
         -o -name .codegraph -o -name codegraph -o -name .audit-validation \
         -o -path ./logs -o -path ./run -o -path ./bin -o -path ./gateway \
         -o -path ./maestro/reports \
         -o -path ./llm-gateway -o -path ./gateway-v2 -o -path ./quality-monitor \
         -o -path ./llm-gateway-go.linux.amd64 \
         -o -name '*.log' -o -name '.env' -o -name '.env.*' \
         -o -name '._*' -o -name '.DS_Store' \) -prune -o -print
  ) > "$_dd_sync_list"
  _dd_sync_count="$(wc -l < "$_dd_sync_list" | tr -d ' ')"
  log "同步清单：${_dd_sync_count} 个条目（已剪掉本地构建/运行残留：logs/ run/ bin/ gateway/ llm-gateway/ gateway-v2/ quality-monitor/ .codegraph/ .audit-validation/）"
  _tar_create=(tar -C "$DD_REPO_ROOT")
  if [[ "$(uname -s)" == "Darwin" ]]; then
    export COPYFILE_DISABLE=1
    _tar_create+=(--no-xattrs)
    tar --help 2>&1 | grep -q -- '--no-mac-metadata' && _tar_create+=(--no-mac-metadata)
  fi
  #   ★★ `-n`（--no-recursion）是**硬要求**（2026-11-05 实测踩到）：
  #     `tar -T 清单` 遇到清单里的**目录条目**会**递归进去** ⇒ ⇒ 清单之外的
  #     文件照样被打进 tar ⇒ ⇒ 剪枝规则**只在目录粒度生效**，文件粒度失效。
  #     实测：`deploy/prometheus/.env.example` 不在清单里，却仍随 tar 上了目标机
  #     （mtime＝worktree 检出时刻 ⇒ 是本次 tar 带过去的）。
  #     ⇒ 后果：**`.env*` 会被 COPY 进镜像**（密钥面）＋ `*.log` 会进镜像（体积面）。
  #     ⇒ ⇒ `-n` 让 tar **只打清单里列出的条目** ⇒ 清单 = 真产物（逐条可控）。
  #     ⇒ 清单里已含**每个文件与每个目录**（find -print 全列）⇒ 解包后目录完整。
  _tar_create+=( -cf - -n -T "$_dd_sync_list" )
  # ★ tar 提取标志说明（2026-12-20）：
  #   --no-xattrs: 不保留扩展属性（macOS 特有的元数据）
  #   --no-same-owner: 不尝试保留原始 UID/GID（本地 Mac 是 501:staff，211 上不存在）
  #   --no-same-permissions: 不尝试保留原始权限模式（避免 Cannot change mode 错误）
  #   --overwrite: 覆盖已存在的文件（避免 Cannot open 错误）
  #   --warning=no-timestamp: 忽略时间戳警告（Cannot utime 不应该是致命错误）
  "${_tar_create[@]}" | ssh "$VIA" "tar --no-xattrs --no-same-owner --no-same-permissions --overwrite --warning=no-timestamp -C '$DD_REMOTE_ROOT' -xf - && \
        find '$DD_REMOTE_ROOT' -name '._*' -type f -delete && \
        find '$DD_REMOTE_ROOT' -name '.DS_Store' -type f -delete && \
        echo '[${DD_TARGET}] 同步后 ._* 残留: '\$(find '$DD_REMOTE_ROOT' -name '._*' -type f | wc -l)"
  # 同步清单是一次性的：用完即删（它在 /tmp 里，但清单里全是仓库路径，留着没意义）
  rm -f "$_dd_sync_list"
  # 双保险：目标机上再扫一遍，真有残留就当场删掉，别留给下一次构建
  ssh "$VIA" "find '$DD_REMOTE_ROOT' -maxdepth 2 \( -name '.env*' -o -name '*.env' \) -type f -delete; \
             echo '[${DD_TARGET}] 目标树残留 .env*/ *.env: '\$(find '$DD_REMOTE_ROOT' \( -name '.env*' -o -name '*.env' \) -type f | wc -l) \
             ' ._*: '\$(find '$DD_REMOTE_ROOT' -name '._*' -type f | wc -l)"
  # 半截同步硬门：缺入口脚本就别往下跑（否则 bash 报 No such file → RC=127）
  ssh "$VIA" "test -f '$DD_REMOTE_ROOT/scripts/deploy-seamless-docker.sh'" \
    || die "同步后远端缺少 scripts/deploy-seamless-docker.sh（半截 tar？）；拒跑部署"
  fi
  # ★ 共享构建锁到此可以放（2026-10-23 12h 审计轮）：
  #   共享 checkout 的写操作（取 DD_BUILD_SHA → 构建前端 → 打包上树）已全部完成
  #   ⇒ ⇒ 下一个部署可以安全地改这个 checkout ⇒ ⇒ 不必占着锁跑完整个远端阶段。
  #   ⇒ 与 deploy-seamless.sh 的语义一致（它也在远端阶段前放锁）。
  #   ⚠ EXIT trap 里还有一次兜底释放 ⇒ 正常路径与异常路径都只放一次（幂等）。
  dd_release_build_lock
  # 基础镜像 build-arg 变量一并转发：权威仓 registry-<target>.itestu.cn（方案 42）；
  # 拉不到时引擎回落 /opt/kaixuan/base-images 离线包。空值 = 远端走脚本默认。
  # 入口未设时在 --via 侧按 target 拼 registry 默认，避免远端空值回落 docker.io。
  DD_BASE_REGISTRY="${DD_BASE_REGISTRY:-registry-${DD_TARGET}.itestu.cn}"
  DD_GO_BASE_IMAGE="${DD_GO_BASE_IMAGE:-${DD_BASE_REGISTRY}/lang-base/kx-base-golang:1.27.4-alpine-amd64}"
  DD_RUNTIME_BASE_IMAGE="${DD_RUNTIME_BASE_IMAGE:-${DD_BASE_REGISTRY}/lang-base/alpine:3.22-amd64}"
  log "在 $VIA 上执行 deploy（builder=${DD_GO_BASE_IMAGE} runtime=${DD_RUNTIME_BASE_IMAGE}）..."
  # ★ 2026-10-28：--via 路径的版本身份闸（部署机侧）。
  #   这一段在**目标机侧的门之前**（目标机侧那份脚本会在本脚本 exit 之后
  #   独立执行）⇒ ⇒部署机侧取不到号时若不拦，目标机会撞上 fail-closed die
  #   ⇒ ⇒ 报错发生在远端、看起来像「远端坏了」，而根因在部署机 ⇒ 排查
  #   成本极高。⇒ 在这里（信息最全的地方）拦：号为空 ⇒ 不发这次 ssh。
  #   ⇒ 与目标机侧的门同语义、同措辞（两边都是「宁可不部署，也不要
  #     产出一份身份不明的生产槽」）。
  if [[ -z "${DD_BUILD_SHA:-}" ]]; then
    die "部署机侧取不到构建提交号（DD_REPO_ROOT=$DD_REPO_ROOT 无 .git 或 git rev-parse 失败）⇒ 转发给目标机的号会是空 ⇒ 目标机将因 /version 身份不明而拒绝部署。两条出路：① 换一个带 .git 的部署树（LLM_GATEWAY_ROOT 指向它）；② 显式 export DD_BUILD_SHA=<8位提交号> 后重跑（运维声明的身份，不会追加 -dirty）。"
  fi
  # ★ L434 轮（owner 决策 2026-12-16）：build_seq 由**部署机**全局统一取号后下发，
  #   ★ 目标机不再自增 ★（原实现在目标机 floor 上 +1 ⇒ 与 245/154 两套计数器互不可见）。
  #   · 同一构建（DD_BUILD_SHA == 仓内 version.json 的 git_sha）⇒ **复用**同一个号
  #     ⇒ 245/154/211 三端同号，不再「一个部署一个序号」；
  #   · 新构建 ⇒ **全局 +1**：max(仓内 seq, 部署机 floor, 三端在役最高号) + 1；
  #   · 探测不到任一端 ⇒ **拒绝取新号**（fail-closed）。
  #   ★ 目标机侧拿不到号会 fail-closed die ⇒ 这里（信息最全处）先拦，别把根因送到远端。
  if [[ -z "${DD_BUILD_SEQ:-}" ]]; then
    _dd_engine_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    if ! DD_BUILD_SEQ="$(bash "$_dd_engine_dir/deploy-seq-align.sh" --allocate --build-sha "$DD_BUILD_SHA")"; then
      die "部署机侧全局取号失败（★ 见上方 deploy-seq-align 的说明 ★）⇒ 不发这次 ssh。三条出路：① 修好三端 ssh 连通性后重跑；② 显式 export DD_BUILD_SEQ=<号>（运维声明的号）；③ 显式 export LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=<fleet 最高号>（运维声明的 fleet 现状）。"
    fi
    log "全局取号：build_seq=${DD_BUILD_SEQ}（sha=${DD_BUILD_SHA}）"
  else
    log "build_seq=${DD_BUILD_SEQ}（运维显式声明，不取号）"
  fi
  # Read the candidate login password from the encrypted SSH stream, not the process command line.
  printf '%s\0' "${DD_ADMIN_PASSWORD:-}" | ssh -T "$VIA" "cd '$DD_REMOTE_ROOT' && IFS= read -r -d '' DD_ADMIN_PASSWORD && DD_ADMIN_PASSWORD=\"\$DD_ADMIN_PASSWORD\" DD_BUILD_SHA='${DD_BUILD_SHA}' DD_BUILD_SEQ='${DD_BUILD_SEQ}'${_dd_fwd} LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY='${LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY:-}' PROBE_TIMEOUT_SECS='${PROBE_TIMEOUT_SECS:-}' bash scripts/deploy-seamless-docker.sh ${_dd_args}"
  _dd_rc=$?
  # 只有远端真的跑完了，才置完成标记（fail-closed 的另一半）。
  if [[ $_dd_rc -eq 0 ]]; then
    # 部署机侧公网入口验收（客户端真实视角）：远端引擎在目标机本机探自己，
    # 客户端侧被防火墙/DNS/路由拦掉时照样报 OK（2026-12-21 实测）。
    # 失败 ⇒ 不置完成标记并按失败退出（逃生舱 DD_SKIP_DEPLOYER_PUBLIC_CHECK=1）。
    if ! dd_verify_deployer_public_entry; then
      warn "远端已切流，但部署机侧访问 ${DD_DOMAIN} 失败 ⇒ 本次部署按失败返回"
      exit 1
    fi
    DD_DEPLOY_COMPLETED=1
  else
    warn "远端部署返回 ${_dd_rc}（未置完成标记 ⇒ 本地按失败退出）"
  fi
  exit $_dd_rc
fi

# ★ 目标机侧（211 本机执行的那一份）的完成标记守卫。
#   远端这一份**没有** --via 分支里的锁 trap，所以要单独装守卫 ——
#   否则「函数内未绑定变量 ⇒ bash 退出码 0」这条坑在目标机侧照样会把
#   「啥都没干」报成成功（2026-10-22 实测矩阵）。
#   ⚠ 只对 deploy 模式装：--status / --probe-only / --stop 本来就是
#   「看一眼」的动作，不该被「没走到完成标记」判成失败。
# ── 目标机侧直跑（无 --via）：本机就是目标机 ⇒ 锁必须在本机拿 ────────
#   ★ --via 形态：父进程已在目标机上拿了锁（DD_TARGET_LOCK_HELD=1）⇒ 本进程不重复拿。
#   ★ 这段必须在 dd_install_exit_guard **之前**：守卫的 EXIT trap 负责释放本进程
#     自己拿到的锁 ⇒ 拿了却没放进 trap ⇒ 锁泄漏 ⇒ 后续部署全被挡住。
if [[ "$DD_LOCK_SLOT_MUTATION" == "1" ]] || \
   [[ "$MODE" == "deploy" && "${DD_TARGET_LOCK_HELD:-0}" != "1" && "${DD_TARGET_LOCK_SKIP:-0}" != "1" ]]; then
  _dd_lib_resolve="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/deploy-lib-resolve.sh"
  if [[ -f "$_dd_lib_resolve" ]]; then
    # shellcheck source=deploy-lib-resolve.sh
    source "$_dd_lib_resolve"
  fi
  if [[ -n "${AIAN_DEPLOY_LIB:-}" && -f "${AIAN_DEPLOY_LIB}/lock.sh" ]]; then
    # shellcheck source=/dev/null
    source "${AIAN_DEPLOY_LIB}/lock.sh"
    LOCK_LOCAL_TARGET="$DD_TARGET"
    LOCK_LOCAL_DIR="$DD_TARGET_LOCK_PATH"
    # ★★ 形态必须与【远端形态】一致（2026-11-05 · 12h 审计轮 · D-2）：
    #   ★ 远端（--via 路径）在这把锁上落的是**目录**（lock_acquire_remote ⇒ 远端 mkdir）。
    #   ★ 而 lock_acquire_local 会按【路径当前形态】挑实现 ⇒ 路径不存在 + 有 flock ⇒ 落**普通文件**；
    #   ★ 而 flock 形态的释放**刻意不删文件**（unlink-after-unlock 是竞态）⇒
    #   ★ ⇒ 一次目标机直跑 ⇒ 锁路径上永久留下一个**普通文件**
    #   ★ ⇒ 此后**每一次** --via 部署的远端 mkdir 都失败（rc=75）⇒ ⇒ 目标机部署路径被**永久堵死**，
    #   ★   而且报错文案说的是「另一个部署正在进行」⇒ ⇒ 把运维引向错误方向。
    #   ⇒ ⇒ 这里显式用【目录形态】（与远端同形）⇒ ⇒ 两侧互认，释放即消失。
    lock_acquire_local_dir \
      || die "无法取得 ${DD_TARGET} 的目标机部署锁（${DD_TARGET_LOCK_PATH}）—— 拒绝并发操作。
      ★ 蓝绿两个槽位不能被两次部署同时操作（会互切流、互停对方的槽 ⇒ 502）。
      ⇒ 等对方跑完再重试；陈旧锁按部署锁恢复手册处理。"
    DD_TARGET_LOCK_HELD=1
    DD_TARGET_LOCK_OWNED=1
    log "已取得目标机侧部署锁: ${DD_TARGET_LOCK_PATH}（本机直跑形态）"
  else
    [[ "$DD_LOCK_SLOT_MUTATION" == "0" ]] || die "部署锁脚本不可用，拒绝 ${MODE}"
    warn "deploy-lib/lock.sh 不在场 ⇒ 目标机侧部署锁不可用（本次部署无跨机器互斥保护）"
  fi
fi

if [[ "$MODE" == "deploy" || "$MODE" == "rollback" ]]; then
  dd_install_exit_guard
elif [[ "$DD_LOCK_SLOT_MUTATION" == "1" ]]; then
  trap 'rc=$?; dd_release_target_lock || true; exit "$rc"' EXIT
fi

# =============================================================================
# 版本身份链（2026-10-28）：目标机直跑必须有真实构建提交号
# =============================================================================
# ★ 根因（/version 谎报家族，本轮实证）：同步树不含 .git（tar --exclude=.git），
#   目标机直跑本引擎时 `git rev-parse` 必然失败 ⇒ DD_BUILD_SHA 为空 ⇒
#   下方版本戳改写、部署后版本核验、切流后公网身份核对【三道闸全部静默
#   跳过】⇒ 候选槽沿用仓库里任意一次 154/245/本地部署留下的旧戳上生产
#   ⇒ /version 报的是别人的身份（实测 211 曾出现 dc55570a-dirty 恰因 --via
#   路径带号才正确；直跑路径永远是空）。这与「版本戳 2886 收口轮」钉的
#   「git_sha 可追溯」原则正面冲突。
# ⇒ deploy 模式 + DD_BUILD_SHA 未显式给出 + DD_REPO_ROOT 无 .git ⇒ 响亮拒绝
#   （fail-closed）：宁可不部署，也不要产出一份身份不明的生产槽。
# ⇒ 两条出路：① 正路 = 从部署机走 `deploy-211.sh`（--via 自动取号并转发）；
#   ② 逃生门 = 目标机上显式 `DD_BUILD_SHA=<8位提交号>`（如镜像审计已知身份，
#   或纯重建槽位等场景），此时号来自运维声明而非 git ⇒ 部署日志会注明。
# ★ 2026-11-27：这组身份门只在 MODE=deploy 生效——--start-secondary 复用
#   在役镜像，副节点的 /version 与主槽同一份挂载（version/<slot>.json），
#   身份由主槽承担；它自己没有「新构建身份」可写。
if [[ "$MODE" == "deploy" && -z "${DD_BUILD_SHA:-}" ]]; then
  if [[ ! -e "$DD_REPO_ROOT/.git" ]]; then
    die "目标树没有 .git（同步树形态）且未显式给 DD_BUILD_SHA ⇒ /version 将沿用旧戳说谎。两条出路：① 从部署机跑 scripts/deploy-211.sh（--via 自动取号）；② 显式 export DD_BUILD_SHA=<8位提交号> 后重跑（运维声明的身份，日志将注明）。"
  fi
  DD_BUILD_SHA="$(git -C "$DD_REPO_ROOT" rev-parse --short=8 HEAD 2>/dev/null || true)"
  if [[ -z "$DD_BUILD_SHA" ]]; then
    die "DD_REPO_ROOT 有 .git 但 git rev-parse 失败（损坏的检出？）且未显式给 DD_BUILD_SHA ⇒ 拒绝产出身份不明的部署。"
  fi
  if [[ -n "$(git -C "$DD_REPO_ROOT" status --porcelain --untracked-files=no -- . ':(exclude)VERSION' ':(exclude)version.json' ':(exclude)web/public/version.json' 2>/dev/null)" ]]; then
    DD_BUILD_SHA="${DD_BUILD_SHA}-dirty"
  fi
  log "目标机直跑：DD_BUILD_SHA 从本仓 git 取得 ${DD_BUILD_SHA}"
elif [[ "$MODE" == "deploy" && -n "${DD_BUILD_SHA:-}" && ! -e "$DD_REPO_ROOT/.git" ]]; then
  log "DD_BUILD_SHA=${DD_BUILD_SHA} 为显式提供（目标树无 .git：或来自 --via 部署机转发，或来自运维声明；两种来源的号都会写进 /version）"
fi

# ★ L434 轮（owner 决策 2026-12-16）：deploy 模式必须拿到**部署机全局下发的 build_seq**。
#   ★ 放在这里（★ 任何写操作之前 ★）fail-closed ⇒ 不会留下「起了一半」的状态。
#   ★ 为什么不能沿用旧行为（旧行为=目标机自增）：那正是「一个部署一个序号」的根因
#     （2026-11-06 实录：211=2957 vs 245/154=2938，两套计数器互不可见）。
if [[ "$MODE" == "deploy" ]]; then
  case "${DD_BUILD_SEQ:-}" in
    ''|*[!0-9]*)
      die "deploy 模式没有全局 build_seq（DD_BUILD_SEQ 未下发或非法）⇒ 拒绝部署。★ 序号必须由部署机全局统一取号 ★（同一构建三端同号、新构建全局 +1、探测不到任一端就拒绝）。出路：① 从部署机跑 scripts/deploy-211.sh（--via 自动取号）；② 显式 export DD_BUILD_SEQ=<号>（★ 运维声明的号 ★）。"
      ;;
  esac
  log "全局 build_seq=${DD_BUILD_SEQ}（来源：部署机下发 / 运维声明）"
fi

mkdir -p "$DD_STATE_DIR/env" "$DD_STATE_DIR/logs"
chmod 700 "$DD_STATE_DIR" 2>/dev/null || true

# =============================================================================
# 前置：Docker 必须可用
# =============================================================================
need_docker() {
  command -v docker >/dev/null 2>&1 || die "docker 未安装（${DD_HOST:-本机}）"
  docker info >/dev/null 2>&1 || die "docker 守护进程未运行或当前用户无权限（试 sudo docker info）"
}
need_docker
log "Docker: $(docker --version)"

# ★ 前端产物新鲜度门（211 本机侧，远端树 = 真正要部署的那份，是权威判据）。
# 位置：一切破坏性动作之前（PG/Redis 新建、镜像构建推送、拆旧容器都在其后）。
# 2026-10-20 事故根因：这道门原先在 `docker rm -f` **之后** ⇒ 守卫失败＝停机。
# 守卫的失败形态必须是「这次部署不发生」，不是「服务下线」。
# --status/--probe-only/--stop 不该被前端新鲜度挡住（那是查环境的动作）。
if [[ "$MODE" == "deploy" ]]; then
  # ANCHOR: d211-preflight-guard（部署机侧 --via 分支还有一处同名门，见下）
  dd_preflight_web_dist "$DD_REPO_ROOT" || exit 1
fi

# =============================================================================
# 探测一：PostgreSQL 17 + columnar
# =============================================================================
# 探活单个候选容器，输出 "<server_version_num> <columnar_flag> <vector_flag>"；失败返回非 0。
# 关键变更：判定 columnar 不能查 pg_am —— pg_am 是「当前已建扩展的某库里」的访问方法表，
# 复用别人起的容器时若目标库还没建 citus_columnar/pgcolumnar，pg_am 永远是空的。
# 正确口径是查 pg_available_extensions（在 template1 上看安装能力），这才是「装了就能用」。
# 三种实现均认：citus_columnar（Citus 系，acc-pg17 / kx-citus-pg17 就是这种）、
# columnar（Citus 早版本/直挂）、pgcolumnar（独立发行版）。vector 也同时校验。
pg_probe_container() {
  local c="$1" u pw out
  u="$(docker exec "$c" printenv POSTGRES_USER 2>/dev/null || true)"
  u="${u:-postgres}"
  pw="$(docker exec "$c" printenv POSTGRES_PASSWORD 2>/dev/null || true)"
  pw="${pw:-${LLM_GATEWAY_PG_PASSWORD:-}}"
  for cu in "$u" postgres; do
    # ⚠ 不能 `tr -d '[:space:]'`：三段以空格分隔，去掉空格后会被 read 当成一个字段。
    # 这正是 2026-10-13 第一轮误判「acc-pg17 列不满足」的真因：把 "170010 1 1" 压成
    # "17001011"，pg_is_17 判 17001011 ≥ 180000 直接 false → 走「新建」。
    out="$(docker exec -e PGPASSWORD="$pw" "$c" \
      psql -X -U "$cu" -d postgres -tAc \
      "SELECT current_setting('server_version_num')::int
            || ' ' || (CASE WHEN EXISTS (SELECT 1 FROM pg_available_extensions
                                          WHERE name IN ('citus_columnar','columnar','pgcolumnar'))
                            THEN 1 ELSE 0 END)
            || ' ' || (CASE WHEN EXISTS (SELECT 1 FROM pg_available_extensions
                                          WHERE name='vector')
                            THEN 1 ELSE 0 END);" \
      2>/dev/null | tr -d '\r' | head -1)" || continue
    # 兼容 psql 在某些容器里多吐一个 "WARNING:" 头的情形——只取第一段三字段
    out="$(printf '%s\n' "$out" | awk '{print $1, $2, $3}')"
    [[ -n "$out" ]] && { printf '%s\n' "$out"; return 0; }
  done
  return 1
}

pg_is_17()         { local v="$1"; (( v >= 170000 && v < 180000 )); }
pg_has_columnar() { (( "$1" > 0 )); }
pg_has_vector()    { (( "$1" > 0 )); }

# ── 网关库检测（2026-10-18）──────────────────────────────────────────────
# 「这台容器里有没有网关的库」是**独立于**「这台容器是不是 pg17+columnar」的一个维度。
# 211 上同时满足 PG 能力判据的容器有两只：acc-pg17（持有 llm_gateway）与
# redclaw-local-stack-redclaw-casdoor-db-1（redclaw 栈自己的 PG，没有网关库），
# 两者镜像同为 kx-citus-pg17:amd64。只看能力判据无法区分，必须再问库。
#
# 输出 "<has_db> <has_gateway_objects>"，两者都是 0/1：
#   has_db            —— pg_database 里有 $DD_PG_DB
#   has_gateway_objects —— 该库 public schema 下有网关自己的表（schema_migrations /
#                       session_summaries / gateway_db_revision_sequences / api_keys）
# 连接口沿用 pg_probe_container 的解析口径（POSTGRES_USER → postgres），
# 因为复用他人容器时超级用户几乎从不叫 postgres（acc-pg17=acc_super、
# casdoor=casdoor）。注意全程不连 $DD_PG_DB 本身——它可能根本不存在。
pg_gateway_db_state() {
  local c="$1" u pw has objs
  u="$(docker exec "$c" printenv POSTGRES_USER 2>/dev/null || true)"
  u="${u:-postgres}"
  pw="$(docker exec "$c" printenv POSTGRES_PASSWORD 2>/dev/null || true)"
  pw="${pw:-${LLM_GATEWAY_PG_PASSWORD:-}}"
  for cu in "$u" postgres; do
    has="$(docker exec -e PGPASSWORD="$pw" "$c" \
      psql -X -U "$cu" -d postgres -tAc \
      "SELECT count(*) FROM pg_database WHERE datname='${DD_PG_DB}'" \
      2>/dev/null | tr -d '\r' | head -1)" || continue
    has="$(printf '%s' "$has" | tr -cd '0-9')"
    [[ -z "$has" ]] && continue
    if (( has == 0 )); then printf '0 0\n'; return 0; fi
    objs="$(docker exec -e PGPASSWORD="$pw" "$c" \
      psql -X -U "$cu" -d "$DD_PG_DB" -tAc \
      "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'
         AND table_name IN ('schema_migrations','session_summaries',
                            'gateway_db_revision_sequences','api_keys')" \
      2>/dev/null | tr -d '\r' | head -1)" || continue
    objs="$(printf '%s' "$objs" | tr -cd '0-9')"
    (( objs > 0 )) || objs=0
    printf '1 %s\n' "$objs"
    return 0
  done
  printf '0 0\n'
  return 0
}

# 上一次部署绑定的 PG 主机名（写在 gateway.env 的 DSN 里）。这是「上次用的是什么」
# 的**唯一权威记录**，比任何探测都强——但仍要过下面的 has_db 复核才敢直接复用。
pg_persisted_host() {
  [[ -f "$ENV_FILE" ]] || return 0
  sed -nE 's#^export LLM_GATEWAY_DATABASE_URL=postgres://[^@]*@([^:/]+).*#\1#p' "$ENV_FILE" | tail -1
}

# 上一次部署绑定的 Redis 实例名（写在 gateway.env 的 REDIS_ADDR 里）。与
# pg_persisted_host 同纪律：「上次用的是什么」比任何探测都强——仍要过
# redis_probe_usable 复核才敢直接复用。2026-11-10 事故：并行会话的测试
# 实例（lgw-mock-only-redis）出现在 docker ps 前列，find_redis_container
# 按扫描顺序选中它 ⇒ 网关连上一个凭据不匹配的空 mock ⇒ session store
# 503、大请求（large-ingress 必走 session 归档）全断。
redis_persisted_container() {
  [[ -f "$ENV_FILE" ]] || return 0
  sed -nE 's#^export LLM_GATEWAY_REDIS_ADDR=([^:/]+).*#\1#p' "$ENV_FILE" | tail -1
}

# 纯打分（无 IO，可离线驱动）：候选 → 分值，-1 = 不可复用。
# 六个入参：explicit persisted has_db has_objs managed n_qualified
# 判据纪律：唯一允许「什么都探测不到也敢复用」的情形是**全场只有一个**候选
# （那时不存在「选错谁」的可能）；一旦有歧义就走新建，而不是赌 docker ps 的顺序。
pg_candidate_score() {
  local is_explicit="${1:-0}" is_persisted="${2:-0}" has_db="${3:-0}" has_objs="${4:-0}"
  local is_managed="${5:-0}" n_qualified="${6:-1}"
  (( is_explicit )) && { printf '1000\n'; return 0; }
  (( is_persisted )) && { (( has_db )) && { printf '900\n'; return 0; }; printf '200\n'; return 0; }
  (( has_db )) && { (( has_objs )) && { printf '800\n'; return 0; }; printf '700\n'; return 0; }
  (( is_managed )) && { printf '600\n'; return 0; }
  (( n_qualified == 1 )) && { printf '500\n'; return 0; }
  printf -- '-1\n'
}

# 纯选择（无 IO）：入参是候选表，每行
#   "<name> <explicit> <persisted> <has_db> <has_objs> <managed>"
# 输出被选中的容器名；无可复用者返回非 0。
# 并列取**排序后第一个**（调用方按名字排序），保证同样的候选集永远选出同一个，
# 不受 docker ps 顺序影响。
pg_pick_from_candidates() {
  local table="$1" n
  n="$(printf '%s\n' "$table" | grep -c . || true)"
  (( n > 0 )) || return 1
  local name explicit persisted has_db has_objs managed score best="" best_score=-1
  while read -r name explicit persisted has_db has_objs managed; do
    [[ -n "$name" ]] || continue
    score="$(pg_candidate_score "${explicit:-0}" "${persisted:-0}" "${has_db:-0}" \
                                "${has_objs:-0}" "${managed:-0}" "$n")"
    if (( score > best_score )); then
      best_score="$score"; best="$name"
      [[ "$score" -ge 200 ]] && log "  候选 $name: 网关库=${has_db} 网关对象=${has_objs} → 分值 $score"
    fi
  done <<< "$table"
  [[ -n "$best" ]] || return 1
  printf '%s\n' "$best"
}

# 在所有容器里找一个 pg17+columnar 的实例；找到输出容器名，否则返回非 0。
#
# ⚠ 2026-10-13 真机翻车：docker ps --format "{{.Names}}|{{.Image}}" 用 `|` 分隔，
# 但默认 IFS=space+tab+newline，read -r name img 不会在 `|` 切分 → img 永远是空
# → case 关键字匹配只走 lower_name（永远没 *citus* 之类）→ 所有候选全 continue
# → 走「新建」路径 → codeload tarball 没 submodule → 构建炸。
# 修：单行 IFS='|' read 强制按 | 切。
#
# ⚠ 2026-10-18 真机翻车（本函数第二次重写）：旧实现「第一个合格者即返回」。
# 「合格」只覆盖了 pg17+columnar+vector 这三个**能力**维度，而 211 上同时满足
# 能力判据的容器有两只是常态（acc-pg17 与 redclaw 栈自己的
# redclaw-local-stack-redclaw-casdoor-db-1，同为 kx-citus-pg17 镜像）。docker ps
# 的输出顺序既不稳定也不带语义（实测选中了只活了 38 分钟的 casdoor PG），随后
# ensure_pg_database 在错误超级用户上静默失败，最终在几百行之后的迁移腿报
# 「database llm_gateway does not exist」——离根因三层远，且换个重启顺序就换一套
# 症状。⇒ **能力判据与「选谁」必须分离**：先把全部合格者收集齐，再按
#   谁持有网关库 / 谁是上次绑定 / 谁是脚本自建 / 唯一候选
# 的显式优先级打分（pg_candidate_score + pg_pick_from_candidates）。
find_pg_container() {
  local name img lower_name lower_img probe ver col vec
  local persisted has_db has_objs explicit managed persisted_hit list="" picked
  persisted="$(pg_persisted_host)"
  while IFS='|' read -r name img; do
    [[ -z "$name" ]] && continue
    # 容器状态必须是 running 才谈得上"能用"
    [[ "$(docker inspect -f '{{.State.Status}}' "$name" 2>/dev/null || true)" == "running" ]] || continue
    lower_name="$(printf '%s' "$name" | tr '[:upper:]' '[:lower:]')"
    lower_img="$(printf '%s' "$img" | tr '[:upper:]' '[:lower:]')"
    case "$lower_name$lower_img" in
      *postgres*|*citus*|*" pg"*|*-pg*|*pg17*) ;;
      *) continue ;;
    esac
    if probe="$(pg_probe_container "$name")"; then
      # probe 形如 "<ver> <col> <vec>"，三段用 read 拆
      read -r ver col vec < <(printf '%s\n' "$probe")
      if pg_is_17 "$ver" && pg_has_columnar "$col" && pg_has_vector "$vec"; then
        read -r has_db has_objs < <(pg_gateway_db_state "$name")
        explicit=0; managed=0
        [[ "$name" == "$DD_PG_CONTAINER" ]] && {
          [[ "$DD_PG_CONTAINER_PINNED" == "1" ]] && explicit=1 || managed=1
        }
        [[ -n "$persisted" && "$name" == "$persisted" ]] && persisted_hit=1 || persisted_hit=0
        list+="$name $explicit $persisted_hit ${has_db:-0} ${has_objs:-0} $managed"$'\n'
      else
        log "  候选 $name: 版本=${ver} columnar=${col} vector=${vec} → 不满足(需 PG17+columnar+vector)，继续找"
      fi
    else
      log "  候选 $name: psql 探活失败（可能不是 PG 或需密码），继续找"
    fi
  done < <(docker ps --format '{{.Names}}|{{.Image}}')
  [[ -n "$list" ]] || return 1
  # 按名字排序：把 docker ps 顺序这个隐含随机量从决策里彻底去掉，并列时结果稳定。
  picked="$(pg_pick_from_candidates "$(printf '%s' "$list" | sort)" || true)"
  if [[ -z "$picked" ]]; then
    warn "有合格 PG 实例但都无法判定归属（都没有网关库 ${DD_PG_DB}），不猜——将新建专用实例"
    printf '%s\n' "$list" | while read -r n _ _ _ _ _; do log "  落选 ${n}（无网关库，且存在多个候选）"; done
    return 1
  fi
  read -r _n _e _p _pdb _pobj _m < <(printf '%s' "$list" | awk -v p="$picked" '$1==p {print; exit}')
  local db_desc
  if (( ${_pdb:-0} )); then db_desc="存在（网关对象 ${_pobj:-0}）"; else db_desc="缺失（本次将创建）"; fi
  log "选定 PG 实例: ${picked}（网关库 ${DD_PG_DB} ${db_desc}）"
  printf '%s\n' "$picked"
}

# 新建 PG17+columnar 实例（源码编译 pgcolumnar 扩展打进镜像）
#
# 基础镜像选 pgvector/pgvector:pg17 而不是 postgres:17-*：网关库实际用到 8 个扩展，
#   btree_gist / pg_stat_statements / pg_trgm / pgcrypto / pgstattuple 属 contrib（自带），
#   pgcolumnar 需要源码编译，
#   **vector(pgvector) 在 vanilla postgres 镜像里根本没有** —— 少了它，
#   从本机灌数据时 CREATE EXTENSION vector 直接失败。
# 该镜像是 Debian 系（bookworm），所以构建链走 apt-get 而不是 apk。
create_pg_container() {
  log "未找到匹配的 pg17+columnar 实例，开始新建 ..."
  local build_dir="$DD_STATE_DIR/build"
  mkdir -p "$build_dir"
  cat > "$build_dir/Dockerfile.pgcolumnar" <<EOF
# 由 deploy-seamless-docker.sh 生成：PostgreSQL 17 + pgvector + pgcolumnar
# 关键：pgcolumnar 仓库的 objstore/ 是 git submodule，codeload 的 tarball 不含它，
# make 会在 objstore 步骤报 "No rule to make target 'all'"。改用 git clone
# --recurse-submodules 才是正确拉法。同时补 pkg-config（pgcolumnar 用它解析
# zlib/lz4/zstd 的 link flag，没有就 _inflateInit2_ undefined）。
FROM ${DD_PG_BASE_IMAGE:-pgvector/pgvector:pg17}
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      build-essential libzstd-dev liblz4-dev zlib1g-dev pkg-config git curl ca-certificates \
 && git clone --recurse-submodules --depth 1 --branch ${DD_PGCOLUMNAR_VER} \
      https://github.com/commandprompt/pgcolumnar /tmp/pgc \
 && cd /tmp/pgc && make PG_CONFIG=/usr/local/bin/pg_config LDFLAGS="-Wl,--as-needed" \
 && make PG_CONFIG=/usr/local/bin/pg_config LDFLAGS="-Wl,--as-needed" install \
 && rm -rf /tmp/pgc /var/lib/apt/lists/*
EOF
  log "构建 PG 镜像（含 pgcolumnar ${DD_PGCOLUMNAR_VER}），分钟级 ..."
  docker build -t "$DD_PG_IMAGE" -f "$build_dir/Dockerfile.pgcolumnar" "$build_dir" \
    || die "PG 镜像构建失败，见上方输出"

  local pw; pw="${LLM_GATEWAY_PG_PASSWORD:-}"
  if [[ -z "$pw" ]]; then
    pw="$(head -c 24 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=')"
  fi
  printf 'LLM_GATEWAY_PG_PASSWORD=%s\n' "$pw" > "$DD_STATE_DIR/env/pg.secret"
  chmod 600 "$DD_STATE_DIR/env/pg.secret"

  docker rm -f "$DD_PG_CONTAINER" >/dev/null 2>&1 || true
  # pg_stat_statements 必须预加载，否则后续 CREATE EXTENSION 会报
  # "must be loaded via shared_preload_libraries"。镜像 entrypoint 见到首个参数
  # 以 "-" 开头会自动补 "postgres"，所以这里可以直接传 -c。
  docker run -d --name "$DD_PG_CONTAINER" --restart unless-stopped \
    -e POSTGRES_USER=postgres -e POSTGRES_PASSWORD="$pw" \
    -e POSTGRES_DB=postgres \
    -v "${DD_PG_CONTAINER}-data:/var/lib/postgresql/data" \
    "$DD_PG_IMAGE" \
    -c shared_preload_libraries=pg_stat_statements,pgcolumnar \
    -c pg_stat_statements.track=all \
    >/dev/null || die "PG 容器启动失败"

  log "等待 PG 就绪 ..."
  local i
  for i in $(seq 1 60); do
    pg_probe_container "$DD_PG_CONTAINER" >/dev/null 2>&1 && break
    (( i == 60 )) && die "PG 60 次探测后仍未就绪：docker logs $DD_PG_CONTAINER"
    sleep 2
  done
  log "PG 实例就绪: $DD_PG_CONTAINER"
}

# 复用他人容器时的超级用户解析（2026-10-18）。
# ⚠ 旧代码这里硬编码 `-U postgres`。acc-pg17 的超级用户是 acc_super、casdoor 栈的
# 是 casdoor——`-U postgres` 在两者上都直接报「role does not exist」，而那一处
# 被 `2>/dev/null` + `|| warn` 双重吞掉：存在性检查判假不存在 → CREATE DATABASE
# 失败 → 只 warn → 脚本带着一个**根本没建出来的库**继续往下跑，最终在迁移腿报
# 「database llm_gateway does not exist」。根因离症状三百行，且换个容器就换症状。
# ⇒ 解析口径与 pg_probe_container / pg_gateway_db_state 统一（POSTGRES_USER 优先）。
pg_superuser_of() {
  local u
  u="$(docker exec "$1" printenv POSTGRES_USER 2>/dev/null || true)"
  printf '%s\n' "${u:-postgres}"
}

# 以超级用户身份在容器内跑 psql（不吞错误：调用方决定是 warn 还是 die）
pg_as_super() {
  local c="$1" su="$2"; shift 2
  docker exec -e PGPASSWORD="${LLM_GATEWAY_PG_PASSWORD:-}" "$c" \
    psql -X -v ON_ERROR_STOP=1 -U "$su" "$@"
}

# 在选定的 PG 实例里准备网关库/角色（幂等）
ensure_pg_database() {
  local c="$1" su exists
  su="$(pg_superuser_of "$c")"
  # 角色必须先于库创建：CREATE DATABASE ... OWNER 指向不存在的角色会 42704，
  # 而旧顺序（先建库后建角色）正好把这个失败也吞进 warn 里。
  pg_as_super "$c" "$su" -d postgres -c \
    "DO \$\$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='${DD_PG_USER}') THEN CREATE ROLE \"${DD_PG_USER}\" LOGIN PASSWORD '${LLM_GATEWAY_PG_PASSWORD:-}'; END IF; END \$\$;" \
    >/dev/null 2>&1 || die "无法在 PG 容器 $c 上以超级用户 $su 建角色 ${DD_PG_USER}（密码来源 LLM_GATEWAY_PG_PASSWORD）——不继续：带着建不出来的库往下走只会换一个更远的报错"

  # 若已被别的服务建过同名库，直接复用（不覆盖数据）
  exists="$(pg_as_super "$c" "$su" -d postgres -tAc \
    "SELECT 1 FROM pg_database WHERE datname='${DD_PG_DB}'" 2>/dev/null | head -1 || true)"
  if [[ "$exists" == "1" ]]; then
    log "数据库 $DD_PG_DB 已存在（容器 ${c}，超级用户 ${su}），复用"
  else
    pg_as_super "$c" "$su" -d postgres -c \
      "CREATE DATABASE \"${DD_PG_DB}\" OWNER \"${DD_PG_USER}\";" \
      >/dev/null 2>&1 \
      || die "在 PG 容器 ${c}（超级用户 ${su}）上创建数据库 $DD_PG_DB 失败；请确认容器归属正确后重试（用 DD_PG_CONTAINER 显式指定）"
    log "已创建数据库 ${DD_PG_DB}（容器 ${c}）"
  fi
  # 兼容多种 columnar 发行：citus_columnar（Citus 系，acc-pg17 即此）/
  # columnar / pgcolumnar / vector + 其他 contrib 扩展一并装上。
  # 网关运行时 00-prereqs.sql 会再 idempotent 装一次，这里是兜底（即使 prereqs
  # 没跑到也能让 USING columnar 立即可用）。
  pg_as_super "$c" "$su" -d "$DD_PG_DB" -v ON_ERROR_STOP=0 -c "
DO \$col\$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_available_extensions WHERE name='citus_columnar') THEN
    BEGIN EXECUTE 'CREATE EXTENSION IF NOT EXISTS citus WITH SCHEMA pg_catalog'; EXCEPTION WHEN OTHERS THEN NULL; END;
    EXECUTE 'CREATE EXTENSION IF NOT EXISTS citus_columnar WITH SCHEMA pg_catalog';
  ELSIF EXISTS (SELECT 1 FROM pg_available_extensions WHERE name='columnar') THEN
    EXECUTE 'CREATE EXTENSION IF NOT EXISTS columnar';
  ELSIF EXISTS (SELECT 1 FROM pg_available_extensions WHERE name='pgcolumnar') THEN
    EXECUTE 'CREATE EXTENSION IF NOT EXISTS pgcolumnar';
  END IF;
END\$col\$;
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE EXTENSION IF NOT EXISTS pgstattuple;
" >/dev/null 2>&1 || warn "扩展预装告警（可能无权限/部分扩展不可用，由 00-prereqs.sql 接管）"
}

# =============================================================================
# 探测二：Redis
# =============================================================================
# 复用别人起的 redis 容器时，密码可能既不在 env 也不在 REDISCLI_AUTH，而是埋在
# `docker inspect ... Cmd` 的 --requirepass 参数里。所以探测期不能假定 LLM_GATEWAY_REDIS_PASSWORD
# 已经设好——redis_cli 第一次先无密码 PING，不通再尝试从启动命令抽密码，再不通才放弃。
# 全局缓存到 REDIS_PASSWORD 以供后续 redis_db_in_use / cluster 探测共用。

redis_try_ping() {
  # $1=container $2=password(可空)；输出 PONG/错误；返回 0/非 0
  # ⚠ 2026-10-13 真机翻车：redis-cli 7 加 -a 时会在 PONG 之前多打一行
  # "Warning: Using a password with '-a' ..."，[[ "$out" == "PONG" ]] 直接不等 → 探活
  # 判失败 → 走「新建 Redis」分支 → 抢了别人的端口。修：再走一次 tail -1 拿 PONG。
  local c="$1" pw="${2:-}"
  local args=()
  [[ -n "$pw" ]] && args=( -a "$pw" )
  docker exec "$c" redis-cli "${args[@]}" PING 2>/dev/null | tail -n 1
}

redis_extract_password_from_cmd() {
  # 从 `docker inspect ... Cmd` + Entrypoint 拼出的字符串里抓 --requirepass 下一个 token
  local c="$1" args="" pw="" prev=""
  args="$(docker inspect -f '{{range .Config.Cmd}}{{.}} {{end}}{{range .Config.Entrypoint}}{{.}} {{end}}' "$c" 2>/dev/null || true)"
  for tok in $args; do
    case "$prev" in
      --requirepass) pw="$tok"; break ;;
    esac
    prev="$tok"
  done
  [[ -n "$pw" ]] && printf '%s' "$pw"
}

# 探活某容器是否可用：返回 0 表示 PING 通，并通过 stdout 末尾写密码（用 \x1f 分隔）。
# 调用方拿到「name\x1fpw」，拆开就够。子 shell 改全局变量在 bash 里无效，
# 所以走 stdout 通道回传更稳。调用方用 `printf '%s\n%s\n' name pw` 也能两行；
# 但本函数只产密码片段即可，name 由调用方自己加。
redis_probe_usable() {
  local c="$1" pw="" out
  pw="$(docker exec "$c" printenv REDISCLI_AUTH 2>/dev/null || true)"
  pw="${pw:-${LLM_GATEWAY_REDIS_PASSWORD:-}}"
  if [[ -z "$pw" ]]; then
    pw="$(redis_extract_password_from_cmd "$c" || true)"
  fi
  out="$(redis_try_ping "$c" "$pw")"
  if [[ "$out" == "PONG" ]]; then
    # stdout 第一行写"PONG 密码"前缀分隔，调用方按行解析拿到 pw。
    # 比「函数内改全局变量」更稳——bash 命令替换里子 shell 的全局赋值
    # 对父 shell 不可见，这是 2026-10-13 真机第四轮翻车根因。
    printf 'PONG\x1f%s\n' "$pw"
    return 0
  fi
  return 1
}

redis_auth_args() {
  if [[ -n "${REDIS_PASSWORD:-}" ]]; then
    REDIS_AUTH=( -a "$REDIS_PASSWORD" )
  else
    REDIS_AUTH=()
  fi
}

redis_ping() {
  local c="$1"
  redis_auth_args
  docker exec "$c" redis-cli "${REDIS_AUTH[@]}" PING 2>/dev/null | grep -q PONG
}

redis_cluster_enabled() {
  local c="$1"
  redis_auth_args
  [[ "$(docker exec "$c" redis-cli "${REDIS_AUTH[@]}" \
      INFO server 2>/dev/null | grep -c '^cluster_enabled:1')" == "1" ]]
}

find_redis_container() {
  local name img ln li
  # sticky-first：上次部署绑定的实例优先（仍须探活复核）。没有它，
  # docker ps 顺序里任何一个新 redis（测试 mock、其它服务实例）都会
  # 抢走绑定——见 redis_persisted_container 的 2026-11-10 事故注。
  local sticky_probe sticky_name sticky_pw
  sticky_name="$(redis_persisted_container 2>/dev/null || true)"
  if [[ -n "$sticky_name" ]] && sticky_probe="$(redis_probe_usable "$sticky_name")"; then
    sticky_pw="${sticky_probe#*$'\x1f'}"
    if [[ -n "$sticky_pw" ]]; then
      printf '%s\n%s\n' "$sticky_name" "$sticky_pw"
    else
      printf '%s\n' "$sticky_name"
    fi
    return 0
  fi
  [[ -n "$sticky_name" ]] && log "  上次绑定的 Redis $sticky_name 不可用（未运行/PING 失败），回退扫描"
  while IFS='|' read -r name img; do
    [[ -z "$name" ]] && continue
    [[ "$(docker inspect -f '{{.State.Status}}' "$name" 2>/dev/null || true)" == "running" ]] || continue
    ln="$(printf '%s' "$name" | tr '[:upper:]' '[:lower:]')"
    li="$(printf '%s' "$img" | tr '[:upper:]' '[:lower:]')"
    case "$ln$li" in
      *redis*) ;;
      *) continue ;;
    esac
    # 探活：redis_probe_usable stdout 写 "PONG\x1f<pw>"。
    #
    # ⚠️ 2026-10-13 12h 审计轮（P1）修正：此前本函数无条件 printf 两行
    # `name\n<pw>`，调用方用 tail -1 取密码。**无密码（trust 模式）时 pw 是空串**，
    # 输出 "name\n\n" 而命令替换的 $() **会剥掉尾部换行** ⇒ tail -1 取回的是
    # 容器名自己。实测 REDIS_PASSWORD=[my-redis]（应为空）。
    # 后果链：redis_auth_args 造出 `-a my-redis`；redis_db_in_use 的 DBSIZE 回包
    # 非数字，撞 `|| return 0`（读不出→保守当占用）⇒ 16 个库全被判占用 ⇒
    # allocate_redis_db die "db15..db0 全被占用"。侥幸存活也会把容器名当密码
    # 写进 env/gateway.env。
    #
    # 改法：**只在确有密码时才输出第二行**，调用方按行数判别。
    # 空密码 → 1 行；有密码 → 2 行。两种情形在 $() 剥尾换行后都无歧义。
    # （不能改成全局变量：REDIS_RAW="$(…)" 在子 shell 里跑，全局赋值传不回来。）
    if probe_out="$(redis_probe_usable "$name")"; then
      local rpw="${probe_out#*$'\x1f'}"
      if [[ -n "$rpw" ]]; then
        printf '%s\n%s\n' "$name" "$rpw"
      else
        printf '%s\n' "$name"          # trust 模式：只有容器名
      fi
      return 0
    fi
    log "  候选 $name: redis PING 失败（无密码+启动命令也抽不出），跳过"
  done < <(docker ps --format '{{.Names}}|{{.Image}}')
  return 1
}

# 某个库号是否已经被占用（有 key）。probe 可注入，便于离线测试。
redis_db_in_use() {
  local c="$1" idx="$2" n
  redis_auth_args
  n="$(docker exec "$c" redis-cli "${REDIS_AUTH[@]}" -n "$idx" DBSIZE 2>/dev/null | tr -d '[:space:]')"
  [[ "$n" =~ ^[0-9]+$ ]] || return 0   # 读不出来 → 保守当作占用
  (( n > 0 ))
}

# ── 网关自占命名空间（封闭集，2026-10-14）────────────────────────────
# claim 复用判定的「自占」识别依据：网关的 Redis 键持久化在复用的实例里
# （nbjl-redis 开 AOF），容器重建后旧库的键还在。此前 allocate 只看 DBSIZE>0，
# 网关自己昨天留下的键让自己永远「占用」自己的库 → 每次 deploy 都下移一号
# （211 实测 15→14→…→5，即挂账的「claim 不粘」根因）。
# ⚠ 新增网关 Redis 键前缀时必须同步本集合，否则漂移复发。
GATEWAY_KEY_PREFIXES=("llmgw:" "session:" "requestjourney:" "ursm:")

# claim 库的采样里是否出现网关自己的键前缀（出现即视为自占，可安全复用）
redis_db_has_gateway_keys() {
  local c="$1" idx="$2" k p
  redis_auth_args
  while IFS= read -r k; do
    [[ -z "$k" ]] && continue
    for p in "${GATEWAY_KEY_PREFIXES[@]}"; do
      case "$k" in "$p"*) return 0 ;; esac
    done
  done < <(docker exec "$c" redis-cli "${REDIS_AUTH[@]}" -n "$idx" --scan 2>/dev/null | head -50)
  return 1
}

create_redis_container() {
  log "未找到可用的 Redis 实例，开始新建 ..."
  docker pull "$DD_REDIS_IMAGE" >/dev/null 2>&1 || warn "拉取 $DD_REDIS_IMAGE 失败，使用本地镜像"
  docker rm -f "$DD_REDIS_CONTAINER" >/dev/null 2>&1 || true
  docker run -d --name "$DD_REDIS_CONTAINER" --restart unless-stopped \
    -v "${DD_REDIS_CONTAINER}-data:/data" \
    "$DD_REDIS_IMAGE" redis-server --appendonly yes >/dev/null \
    || die "Redis 容器启动失败"
  local i
  for i in $(seq 1 30); do
    redis_ping "$DD_REDIS_CONTAINER" && break
    (( i == 30 )) && die "Redis 30 次探测后仍未就绪"
    sleep 1
  done
  log "Redis 实例就绪: $DD_REDIS_CONTAINER"
}

# ── 核心：Redis 库号（"tableid"）从 15 往下倒排分配 ────────────────────
# in_use_fn: 形参为库号，返回 0 表示该库已被占用
# 规则：
#   1. 有持久化 claim 且该库当前仍空闲 → 复用（重跑不漂移）
#   2. 否则从 START(15) 递减到 END(0) 找第一个空闲库
#   3. 全被占 → 报错，不抢别人已用的库
allocate_redis_db() {
  local c="$1" claimed
  if [[ -f "$CLAIM_FILE" ]]; then
    claimed="$(cat "$CLAIM_FILE" 2>/dev/null || true)"
    if [[ "$claimed" =~ ^[0-9]+$ ]]; then
      if ! redis_db_in_use "$c" "$claimed"; then
        log "复用已分配的 Redis 库号 db${claimed}（claim 文件持久化，避免重跑漂移）"
        printf '%s\n' "$claimed"; return 0
      fi
      if redis_db_has_gateway_keys "$c" "$claimed"; then
        # 库非空但采样全是网关自己的键（部署间隙的持久化残留）→ 自占，复用不漂移
        log "复用已分配的 Redis 库号 db${claimed}（库内为网关自身残留键，非他人占用）"
        printf '%s\n' "$claimed"; return 0
      fi
      warn "claim 里的 db${claimed} 被其它服务的键占用，重新分配"
    fi
  fi
  local idx
  for (( idx = DD_REDIS_DB_START; idx >= DD_REDIS_DB_END; idx-- )); do
    if ! redis_db_in_use "$c" "$idx"; then
      printf '%s\n' "$idx" > "$CLAIM_FILE"
      log "已分配 Redis 库号 db${idx}（从 db$DD_REDIS_DB_START 往下倒排，避开其它服务）"
      printf '%s\n' "$idx"; return 0
    fi
  done
  die "db${DD_REDIS_DB_START}..db${DD_REDIS_DB_END} 全被占用，无法为网关分配独立库号"
}

# =============================================================================
# 探测汇总 / status
# =============================================================================
# find_redis_container：**1 行** = 只有容器名（trust 模式，密码为空）；
# **2 行** = 容器名 + 密码。命令替换的 $() 会剥掉尾部换行，故无密码时
# 绝不能多打一个空行——否则 tail -1 会取回容器名自己（见函数内 P1 注释）。
if [[ "$MODE" != "rollback" ]]; then
  PG_FOUND="$(find_pg_container || true)"
  REDIS_RAW="$(find_redis_container || true)"
  REDIS_FOUND=""
  REDIS_PASSWORD=""
  if [[ -n "$REDIS_RAW" ]]; then
    REDIS_FOUND="$(printf '%s\n' "$REDIS_RAW" | head -1)"
    if [[ "$(printf '%s\n' "$REDIS_RAW" | wc -l | tr -d ' ')" -ge 2 ]]; then
      REDIS_PASSWORD="$(printf '%s\n' "$REDIS_RAW" | tail -1)"
    fi
  fi
fi

show_status() {
  echo "=== ${DD_TARGET} 资源探测 ==="
  # 蓝绿槽位现状：一眼看出「现在谁在服务、候选槽该用哪个」。
  _st_active="$(dd_active_slot)"
  if [[ "$_st_active" == "a" ]]; then _st_cand="b"; else _st_cand="a"; fi
  _st_up="$(dd_upstream_port || true)"
  echo "槽位 : 活跃=${_st_active}(端口 $(dd_slot_port "$_st_active"))  候选=${_st_cand}(端口 $(dd_slot_port "$_st_cand"))  upstream=${_st_up:-读不到}"
  # 双活现状（2026-11-27 多节点轮）：全部主 server 行 + 副节点容器健康。
  _st_all="$(dd_upstream_servers | tr '\n' ' ' | sed 's/ $//' || true)"
  _st_extra="$(dd_dual_active_ports || true)"
  if [[ -n "$_st_all" ]]; then
    echo "多活跃端口 : ${_st_all// /, }$([[ -n "$_st_extra" ]] && echo "（双活形态，副节点端口 ${_st_extra}）")"
  fi
  if docker inspect --type container "$DD_SECONDARY_CONTAINER" >/dev/null 2>&1; then
    echo "副节点     : $DD_SECONDARY_CONTAINER 存在（端口 ${DD_SECONDARY_PORT}，健康=$(docker inspect --type container -f '{{.State.Health.Status}}' "$DD_SECONDARY_CONTAINER" 2>/dev/null || echo '?')，角色=$(curl -fsS --max-time 2 "http://127.0.0.1:${DD_SECONDARY_PORT}/version" 2>/dev/null | python3 -c 'import json,sys
try: print(json.load(sys.stdin).get("runtime_role") or "?")
except Exception: print("不可达")' 2>/dev/null || echo 不可达)）"
  fi
  for _st in a b; do
    if docker inspect --type container "$(dd_container_name "$_st")" >/dev/null 2>&1; then
      echo "容器 : $(dd_container_name "$_st") 存在（端口 $(dd_slot_port "$_st")）"
    fi
  done
  if [[ -n "$PG_FOUND" ]]; then
    local p ver col vec
    p="$(pg_probe_container "$PG_FOUND" || echo '? 0 0')"
    read -r ver col vec < <(printf '%s\n' "$p")
    echo "PG   : 复用容器 $PG_FOUND  (版本=${ver} columnar=${col} vector=${vec})"
    # 谁在服务网关库这件事必须看得见：能力判据合格的容器不止一只，
    # 「选中的这只里到底有没有网关库」才是复用的理由。
    local _db _objs
    read -r _db _objs < <(pg_gateway_db_state "$PG_FOUND")
    echo "       网关库 $DD_PG_DB: $( ((_db)) && echo "存在（网关对象 ${_objs}）" || echo '不存在（将在本次部署中创建）' )"
    local _prev; _prev="$(pg_persisted_host)"
    [[ -n "$_prev" && "$_prev" != "$PG_FOUND" ]] && \
      echo "       ⚠ 上次绑定的是 ${_prev}，与本次选定的不一致"
  else
    echo "PG   : 无可复用的 pg17+columnar+vector 实例（将新建 ${DD_PG_CONTAINER}）"
  fi
  if [[ -n "$REDIS_FOUND" ]]; then
    echo "Redis: 复用容器 $REDIS_FOUND"
    if redis_cluster_enabled "$REDIS_FOUND"; then
      echo "       ⚠ 该实例开启了 cluster（只支持 db0），库号倒排不可用，将固定 db0"
    else
      local cur="(未分配)"
      [[ -f "$CLAIM_FILE" ]] && cur="db$(cat "$CLAIM_FILE")"
      echo "       当前分配库号: $cur  (倒排区间 ${DD_REDIS_DB_START}..${DD_REDIS_DB_END})"
    fi
  else
    echo "Redis: 无可用实例（将新建 ${DD_REDIS_CONTAINER}）"
  fi
}

# ⚠ 2026-10-20：本块必须**排在 --status / --probe-only / --stop 的分派之前**。
#   show_status 会调 dd_active_slot（→ dd_upstream_port / dd_slot_port /
#   dd_container_name）—— 函数在 bash 里是**运行时**解析，定义在调用点之后
#   就是 `command not found`。实测：--status 直接报
#   `dd_active_slot: command not found`（2026-10-20 真机验证抓到）。

# =============================================================================
# 蓝绿：槽位状态 / nginx 切流 / 失败回退
# =============================================================================
# 2026-10-20 211 502 事故的直接教训：单容器形态（`docker rm -f` 旧容器 → 才做
# 输入校验 → 才起新容器）把**任何**拆后失败都放大成「服务下线」。
# 蓝绿形态：旧槽全程在服务，候选槽失败只要丢掉候选即可 —— 与 154/245 的
# deploy-seamless.sh 同语义（候选先起 → 验收 → 切流 → 停旧实例；失败 abort）。
#
# 槽位与端口是**绑定**的：槽 a 永远占 DD_SLOT_A_PORT，槽 b 永远占
# DD_SLOT_B_PORT；「谁是活跃槽」记在 <data root>/run/active-slot。
# 容器名 = <DD_CONTAINER_PREFIX>-<slot>。
DD_ACTIVE_SLOT=""       # 本次开始前在服务的槽
DD_CANDIDATE_SLOT=""    # 本次要发布的槽
DD_CANDIDATE_CREATED=0   # 只有本次启动的容器才可在 abort 中清理
DD_SWITCHED=0           # 是否已开始修改 nginx upstream（决定 abort 时要不要切回）
DD_OLD_STOPPED=0        # 旧槽是否已被停（切流成功后才会停）

dd_slot_port() {
  case "$1" in
    a) printf '%s' "$DD_SLOT_A_PORT" ;;
    b) printf '%s' "$DD_SLOT_B_PORT" ;;
    *) return 1 ;;
  esac
}

dd_container_name() { printf '%s-%s' "$DD_CONTAINER_PREFIX" "$1"; }

# dd_stop_container <容器名> —— 停一个网关容器，**显式**给等待预算。
#
# ★★ 2026-11-17（切流窗口 502 的根修）：这个函数存在的唯一理由是
#   **不许再出现裸 `docker stop`**。
#   裸 `docker stop` = docker 默认 10 秒后 SIGKILL，而网关的排空预算是 36s
#   （cmd/gateway/shutdown_budget.go 的 shutdownWorstCaseBudget）
#   ⇒ 进程在排空完成前被强杀 ⇒ 在途 SSE / 流式请求被硬切 ⇒ nginx 502。
#   实测：211 / 2026-11-17 13:52 —— "gateway shutting down" @05:52:30.040Z
#   ⇒ exit=137 @05:52:40.090Z（差 10.05s = docker 默认超时）
#   ⇒ nginx 同一秒记 5 条 `upstream prematurely closed connection`。
#
#   语义：`--time` 是**上限**不是固定时长 ⇒ 容器进程自己退出，docker 立即返回。
#   停不掉（进程 hang）时 docker 到点 SIGKILL ⇒ 退出码 137 ⇒ 调用方仍能
#   从退出码看出「没优雅退出」，**不会把强杀读成优雅停机**。
#
#   ★ 所有停网关容器的路径都必须走本函数（MODE=stop / 停旧槽 / 退役历史
#     单机容器），否则就会出现「一条路径带预算、另一条路径不带」的漏网。
dd_stop_container() {
  local _c="$1"
  [[ -n "$_c" ]] || return 0
  docker stop --time "$DD_STOP_TIMEOUT" "$_c"
}

# dd_wait_old_slot_drained <端口> —— 停旧槽**之前**等它的在途连接排空。
# ★ 为什么不能直接停：网关自己的关停预算（最坏 36s）与 docker stop 的等待
#   预算（60s）都远短于一条流式 / SSE 长连接 ⇒ 每次部署都会把在途请求硬切
#   （实测：nginx error.log 里 llm.itestu.cn 今日 35 条
#   `upstream prematurely closed connection`，全部落在部署时刻）。
# ★ 切流之后 nginx 已不再给旧槽派新连接 ⇒ 旧槽上的连接只减不增 ⇒ 等它们
#   自然结束是**零可用性代价**的；没有在途连接时本函数立即返回，不拖慢部署。
# ★ 判据：`ss -Htn state established '( sport = :<端口> )'` 的行数（宿主视角，
#   含 nginx 与直连客户端）。工具不在场 ⇒ 直接返回 0（退回旧行为）。
dd_wait_old_slot_drained() {
  local _port="$1" _budget="${DD_OLD_SLOT_DRAIN_WAIT:-90}" _t=0 _n=""
  command -v ss >/dev/null 2>&1 || return 0
  while :; do
    _n="$(ss -Htn state established "( sport = :${_port} )" 2>/dev/null | wc -l | tr -d ' ')"
    [[ "$_n" =~ ^[0-9]+$ ]] || return 0
    if (( _n == 0 )); then
      (( _t > 0 )) && log "旧槽 ${_port} 在途连接已排空（等待 ${_t}s）"
      return 0
    fi
    (( _t == 0 )) && log "旧槽 ${_port} 仍有 ${_n} 条在途连接，等待自然结束（上限 ${_budget}s，不影响新槽服务）"
    (( _t >= _budget )) && { warn "旧槽 ${_port} 在 ${_budget}s 内仍有 ${_n} 条在途连接 —— 继续停机，这些长连接将被切断"; return 0; }
    sleep 3
    _t=$(( _t + 3 ))
  done
}

# ── 双活感知（2026-11-27 多节点轮）─────────────────────────────────────
# 背景：本引擎的蓝绿语义建立在「upstream 主 server 行唯一」之上。211 的
# 多节点部署在该语义**之上**加了一层「双活」：upstream 块里同时挂两条
# 主 server 行（每行一个活跃节点），nginx 默认轮询分发。
#
# ★ 与蓝绿的关系（先读这段再改代码）：
#   · 双活是**部署窗口之外**的常态形态；蓝绿发布仍然是「双行暂时收敛成
#     单行 → 候选槽验收 → 切流 → 再扩回双行」——发布的回退语义（abort
#     切回旧槽）不变。
#   · 引擎**不负责**维护双活常态（那是 --start-secondary / --stop-secondary
#     的职责）；引擎只负责**不破坏**它：常规部署遇到双活 upstream 时拒绝
#     部署并给出两条明确路径，而不是拿着「第一条主行」当活跃槽去切流、
#     停掉一个正在接流的节点。
#
# 为什么判定以 nginx 为准、以「第二条主行」为双活证据：与单活形态同一
# 纪律——upstream 是事实，状态文件是账本；双活态只存在于 nginx conf 里。
dd_upstream_servers() {
  local _conf="$DD_NGINX_CONF" _helper="$DD_UPSTREAM_PORT_HELPER"
  [[ -f "$_conf" && -f "$_helper" ]] || return 1
  python3 "$_helper" --conf "$_conf" --upstream "$DD_NGINX_UPSTREAM" --list-ports 2>/dev/null
}

dd_single_slot_port() {
  local _port
  _port="$(dd_upstream_servers)" || return 1
  [[ "$_port" == "$DD_SLOT_A_PORT" || "$_port" == "$DD_SLOT_B_PORT" ]] || return 1
  printf '%s' "$_port"
}

dd_dual_active_ports() {
  local _ports _a="${DD_SLOT_A_PORT:-}" _b="${DD_SLOT_B_PORT:-}" _extra=""
  _ports="$(dd_upstream_servers || true)" || true
  [[ -n "$_ports" ]] || { printf ''; return 0; }
  local _p
  while IFS= read -r _p; do
    [[ -z "$_p" ]] && continue
    case "$_p" in
      "$_a"|"$_b") ;;                       # 已知的蓝绿两槽
      *) _extra="${_extra:+$_extra }$_p" ;; # 双活副节点端口
    esac
  done <<<"$_ports"
  printf '%s' "$_extra"
}

# ── 副节点常量与端口（--start-secondary 用）──────────────────────────
# 端口必须静态：与槽位端口同一条纪律（引擎/门/运维文档都按字面量对拍，
# 动态端口会让「谁是副节点」判定失效）。8782 被同机其它产品占用（2026-10-21
# 实测）、8783 是蓝绿 b 槽 ⇒ 副节点取 8784。
DD_SECONDARY_PORT="${DD_SECONDARY_PORT:-8784}"
DD_SECONDARY_CONTAINER="${DD_CONTAINER_PREFIX}-s"

# 活跃槽的判定：**以 nginx upstream 实际指向的端口为准**（流量在哪，活跃槽就在
# 哪），upstream 读不到时才回落到状态文件 <data root>/run/active-slot，
# 再兜底为 a（首次部署）。
# ⚠ 为什么不以状态文件为准：状态文件是本脚本的账本，upstream 是**事实**。
# 两者可能因手工改 nginx 而分叉；此时必须以事实为准，否则会把候选槽算成
# 活跃槽 → 切流方向反了。
# ⚠ 双活形态（块里有多条主 server 行）：本函数**只**回答「蓝绿引擎的主槽是
# 谁」——主行仍是第一条；副节点端口不在 a/b 槽位映射里，对槽位判定不可见。
# 双活常态下的部署动作由主入口的双活守卫拦下（见 MODE=deploy 段），
# 不会拿着这个「主槽」去切流。
dd_active_slot() {
  local _f="${DD_GW_DATA_ROOT}/run/active-slot" _s _port
  _port="$(dd_upstream_port || true)"
  case "$_port" in
    "$DD_SLOT_A_PORT") printf 'a'; return 0 ;;
    "$DD_SLOT_B_PORT") printf 'b'; return 0 ;;
  esac
  if [[ -f "$_f" ]]; then
    _s="$(tr -d '[:space:]' < "$_f" 2>/dev/null || true)"
    case "$_s" in a|b) printf '%s' "$_s"; return 0 ;; esac
  fi
  printf 'a'
}

dd_write_active_slot() {
  mkdir -p "${DD_GW_DATA_ROOT}/run" || return 1
  printf '%s\n' "$1" > "${DD_GW_DATA_ROOT}/run/active-slot" || return 1
  printf '%s\n' "$(dd_slot_port "$1")" > "${DD_GW_DATA_ROOT}/run/active-port"
}

# ── 槽位↔端口绑定体检（2026-10-23，211 的 502 事故收口）────────────────
# ★ 为什么这道闸必须存在（形态与 154/245 根本不同）：
#   · 154/245（systemd 形态）：nginx 里是
#       `include /opt/llm-gateway-go/run/active-upstream.conf;`
#     ⇒ 端口在**部署时生成的文件**里 ⇒ 不存在「端口烤死在 nginx 里」的形态。
#   · 211（docker 形态）：nginx 的 upstream 块里**直接写死**
#       `server 127.0.0.1:<活跃槽端口>;`
#     ⇒ 槽位端口在**两个地方**各存一份（脚本的 DD_SLOT_*_PORT 与 nginx）⇒
#       **可以漂移**。
#   ★ 漂移的真实形态（2026-10-21 17:0x 211 实测）：同机另一个产品
#     `ai-session-manager-asm-1` 占了 127.0.0.1:8782（网关旧 b 槽的端口），
#     而 nginx 的 upstream **仍指向 8782** ⇒ 网关的流量被送到**别的产品**的
#     端口上 ⇒ llm.itestu.cn 502。
#   ★ 而 `dd_active_slot` 在「upstream 端口不匹配任何槽位」时是**静默回退**
#     （状态文件 → 兜底 a）⇒ 引擎会拿着一个**猜出来的**活跃槽去决定
#     「候选槽」与「停哪个槽」⇒ 可能把流量切到没人监听的端口，或停掉
#     **正在服务**的槽 ⇒ 502。
#   ⇒ 这里改成：**先体检；对不上就拒绝部署**，并把现场事实与处置方法一并
#     打出来（属主需要的是「知道该怎么改」，不是「部署失败」四个字）。
#   ⇒ 体检只**读**（nginx conf + 状态文件），不写任何东西。
dd_check_slot_binding() {
  local _port _sa="${DD_SLOT_A_PORT:-}" _sb="${DD_SLOT_B_PORT:-}" _sf _claim
  # 没配槽位端口 ⇒ 这台机器不走蓝绿端口映射 ⇒ 本闸不适用
  [[ -n "$_sa" || -n "$_sb" ]] || return 0
  _port="$(dd_upstream_port || true)"
  # ★ 2026-10-24 12h 审计轮（问题⑨）：读不到 upstream 时**不阻断**（全新主机 /
  #   还没配 nginx ⇒ 本闸不适用，这个前提是成立的），但**必须出声**。
  #   ⇒ 原实现静默 `return 0` ⇒ 活跃槽判定**静默回退到状态文件**
  #   ⇒ 而状态文件记的是上一次部署的槽位 ⇒ 可能在没人看见的情况下
  #   切到/停掉一个**已经不对了**的槽位。
  #   ⇒ 保持 fail-open（不改阻断语义，避免打断全新主机首部署），
  #   但把「我这次没体检成」明确说出来 —— 静默的兜底比报错更危险。
  if [[ -z "$_port" ]]; then
    warn "★ 读不到 nginx upstream 主端口 ⇒ 本次**未做槽位绑定体检** ⇒ 活跃槽判定将回退到状态文件（${DD_GW_DATA_ROOT}/run/active-slot）"
    warn "  ⇒ 若这是全新主机（还没配 nginx）则属正常；若是**存量**机器，请先核对 nginx upstream 指向的端口。"
    return 0
  fi
  case "$_port" in
    "$_sa"|"$_sb") return 0 ;;
  esac
  # ★ 双活形态（2026-11-27 多节点轮）：块里挂着副节点端口（不在 a/b 槽位表
  #   里）⇒ 第一条主行若是它，属**已知的双活形态**而不是绑定脱节——副节点
  #   是引擎自己（--start-secondary）挂上去的。此时只告警点明形态，不 die
  #   （主入口的部署守卫随后会拦常规部署；这里若 die，--status 也会被杀）。
  local _extra
  _extra="$(dd_dual_active_ports || true)"
  if [[ -n "$_extra" ]]; then
    warn "nginx upstream ${DD_NGINX_UPSTREAM} 块内含副节点端口（${_extra}）——这是【双活形态】：upstream 主行（${_port}）不是 a/b 槽位端口属正常（主行=第一条，副节点行在后）。
      常规蓝绿部署在双活常态下会被主入口守卫拦下（先 --stop-secondary 收缩回单活再部署）；--status / --probe-only / --start-secondary 不受影响。"
    return 0
  fi
  _sf="${DD_GW_DATA_ROOT}/run/active-slot"
  _claim="(无状态文件)"
  if [[ -f "$_sf" ]]; then
    _claim="$(tr -d '[:space:]' < "$_sf" 2>/dev/null || true)"
    [[ -n "$_claim" ]] || _claim="(空)"
  fi
  die "nginx upstream ${DD_NGINX_UPSTREAM} 指向 127.0.0.1:${_port} —— 该端口**不属于任何配置槽位**（a=${_sa} / b=${_sb}）⇒ 槽位与端口的绑定已与现场脱节。
      拒绝继续部署：活跃槽判定会静默回退到状态文件（记的是 ${_claim}）⇒ 可能把流量切到没人监听的端口、或停掉正在服务的槽 ⇒ 502。
      现场处置（先看清端口是谁在听）：
        ssh ${DD_SSH_TARGET:-本机} 'ss -lntp | grep -E \":(${_sa}|${_sb}|${_port}) \"'
        · 若 ${_port} 上是**别的产品**（211 实测过：ai-session-manager-asm-1 占了 127.0.0.1:8782）⇒ 把 upstream 主 server 行改到网关**实际在服务**的端口（${_sa} 或 ${_sb}），再重跑部署；
        · 若 ${_port} 上**就是**网关容器 ⇒ 端口配置与现场不一致 ⇒ 改 DD_SLOT_*_PORT 使其与现场一致（槽位端口必须静态：活跃槽判定靠端口↔槽位配对）。
      只读体检：bash scripts/ops/deploy-doctor.sh --ssh ${DD_SSH_TARGET:-本机} --slot-a ${_sa} --slot-b ${_sb}"
}

# ---- nginx 切流：改 upstream 块里主 server 行的 127.0.0.1:<port> ----------
# 为什么切 upstream 而不是改容器端口：蓝绿两个槽各绑一个固定端口，切流的
# 动作只能是「把流量指向另一个端口」，容器端口本身不变（与 154/245 的
# active-upstream.conf 片段同一思路，这里是就地改 upstream 块的主 server 行，
# 少一个 include 迁移面）。
dd_upstream_port() {
  local _conf="$DD_NGINX_CONF" _helper="$DD_UPSTREAM_PORT_HELPER"
  [[ -f "$_conf" ]] || return 1
  # ★ 判定逻辑在共享脚本里（掩码后定位 ⇒ 注释里的旧端口不算数）。
  #   不剥注释 ⇒ 读到注释里的旧端口 ⇒ 活跃槽判错 ⇒ 可能切错端口/停掉活着的槽
  #   ⇒ 502（245 的 upstream 块里就留着 `# Original hardcoded server 127.0.0.1:8781;`）。
  [[ -f "$_helper" ]] || return 1
  python3 "$_helper" --conf "$_conf" --upstream "$DD_NGINX_UPSTREAM" 2>/dev/null
}

# GOACOS-REGISTER:BEGIN
# dd_register_goacos <端口> —— 把「当前活跃槽的发布口」写进 goacos 注册表，
# 并注销同服务下**旧槽**的那条登记。
#
# ★ 为什么必须与 upstream 切换**同一个动作**完成：
#   goacos 记的是「此刻发布在哪」；而蓝绿切换只改 nginx upstream
#   ⇒ 切换后注册表仍留着**旧槽**的口（实测 2026-11-02：槽位 a 的 8781 已下线、
#   槽位 b 的 8783 在服务，而注册表仍写 8781 ⇒ 编排台把**活着的**网关报成不健康，
#   假阴性）。⇒ 由同一个动作改 ⇒ 不会再漂。
#
# ★ **不因登记失败而让切流失败**：此刻 nginx 已 reload，切流本身已经生效，
#   因为登记失败就回退更危险（流量已经在新槽上）⇒ 只 warn 并保留现场。
# ★ **地址取 DD_GOACOS_IP，缺省取 DD_HOST**（211 的消费方地址；容器发布口是
#   0.0.0.0，不能直接当注册地址）。两者都空 ⇒ 跳过并 warn（消费方将读到旧端口）。
dd_register_goacos() {
  local _port="$1" _keep="${2:-0}"
  local _addr="${DD_GOACOS_ADDR:-http://127.0.0.1:8848}"
  local _ip="${DD_GOACOS_IP:-${DD_HOST:-}}"
  local _svc="${DD_GOACOS_SERVICE:-llm-gateway}"
  local _ns="${DD_GOACOS_NAMESPACE:-wm-deploy}"
  local _grp="${DD_GOACOS_GROUP:-DEFAULT_GROUP}"
  local _env="${DD_GOACOS_ENV:-}"
  [[ -n "$_port" ]] || { warn "goacos 登记：端口为空，跳过"; return 0; }
  [[ -n "$_ip" ]] || { warn "goacos 登记：DD_GOACOS_IP / DD_HOST 皆空，跳过（消费方将读到旧端口）"; return 0; }
  # ★ _keep=1（双活轮）：**只注册、不注销**同 IP 的其它端口。双活常态下
  #   主槽与副节点是**同时在役**的两个实例；蓝绿切流路径（_keep 缺省 0）
  #   语义不变（注册新端口 + 注销旧端口）。
  python3 - "$_addr" "$_ip" "$_port" "$_svc" "$_ns" "$_grp" "$_env" "$_keep" <<'PY'
import json, sys, urllib.parse, urllib.request

addr, ip, port, svc, ns, grp, env, keep = sys.argv[1:9]
keep = keep == "1"
port = int(port)
base = addr.rstrip("/")


def get(path, params):
    url = base + path + "?" + urllib.parse.urlencode(params)
    try:
        with urllib.request.urlopen(urllib.request.Request(url, method="GET"), timeout=8) as r:
            return r.status, r.read().decode(errors="replace")
    except Exception as exc:  # noqa: BLE001
        return 0, str(exc)


def post(path, params):
    url = base + path
    data = urllib.parse.urlencode({k: str(v) for k, v in params.items()}).encode()
    req = urllib.request.Request(url, data=data, method="POST")
    req.add_header("Content-Type", "application/x-www-form-urlencoded")
    try:
        with urllib.request.urlopen(req, timeout=8) as r:
            return r.status, r.read().decode(errors="replace")
    except Exception as exc:  # noqa: BLE001
        return 0, str(exc)


def delete(path, params):
    # goacos（Go net/http）只从 **query string** 读 DELETE 的参数 ⇒ 必须放 URL。
    url = base + path + "?" + urllib.parse.urlencode(params)
    try:
        with urllib.request.urlopen(urllib.request.Request(url, method="DELETE"), timeout=8) as r:
            return r.status, r.read().decode(errors="replace")
    except Exception as exc:  # noqa: BLE001
        return 0, str(exc)


st, body = get("/nacos/v1/ns/instance/list",
               {"serviceName": svc, "namespaceId": ns, "groupName": grp})
try:
    # ★ 2026-11-03 实测修：goacos v1 的 /ns/instance/list 把 hosts 放在**顶层**
    #   （{"name":…,"hosts":[…]}），不是 data.hosts ⇒ 原解析恒得空列表 ⇒
    #   **陈旧条目永远识别不到** ⇒ 契约②「注销旧槽登记」在真注册表上是死的
    #   （实测：登记 8781 后 8783 仍在，且 stale_removed=[]）。
    #   ⇒ 先读顶层 hosts，再回落 data.hosts（兼容其它实现的嵌套形状）。
    _doc = json.loads(body) or {}
    hosts = _doc.get("hosts") or []
    if not hosts and isinstance(_doc.get("data"), dict):
        hosts = _doc["data"].get("hosts") or []
except Exception:  # noqa: BLE001
    hosts = []
stale = []
for h in hosts:
    if not isinstance(h, dict):
        continue
    try:
        hip, hport = str(h.get("ip")), int(h.get("port") or 0)
    except Exception:  # noqa: BLE001
        continue
    if keep:
        continue
    if hip == ip and hport and hport != port:
        stale.append((hip, hport))

metadata = {"service_id": svc, "health_path": "/healthz"}
if env:
    metadata["env"] = env
st, body = post("/nacos/v1/ns/instance",
                {"ip": ip, "port": port, "serviceName": svc, "namespaceId": ns,
                 "groupName": grp, "ephemeral": "false",
                 "metadata": json.dumps(metadata, ensure_ascii=False)})
if st not in (200, 201):
    print(f"REGISTER-FAIL {st} {body[:160]}", file=sys.stderr)
    sys.exit(2)
for hip, hport in stale:
    st, body = delete("/nacos/v1/ns/instance",
                      {"ip": hip, "port": hport, "serviceName": svc, "namespaceId": ns,
                       "groupName": grp, "ephemeral": "false"})
    if st not in (200, 204):
        print(f"DEREGISTER-FAIL {st} {body[:160]}", file=sys.stderr)
        sys.exit(3)
print(f"OK registered {ip}:{port} stale_removed={stale}")
PY
}
# GOACOS-REGISTER:END

# dd_deregister_goacos <端口> —— 按同 IP+端口反注册副节点条目（--stop-secondary 用）。
# 幂等：条目不存在时 DELETE 返回 404 也算成功（要的是「注销后不在」这个终态）。
dd_deregister_goacos() {
  local _port="$1"
  local _addr="${DD_GOACOS_ADDR:-http://127.0.0.1:8848}"
  local _ip="${DD_GOACOS_IP:-${DD_HOST:-}}"
  local _svc="${DD_GOACOS_SERVICE:-llm-gateway}"
  local _ns="${DD_GOACOS_NAMESPACE:-wm-deploy}"
  local _grp="${DD_GOACOS_GROUP:-DEFAULT_GROUP}"
  [[ -n "$_port" ]] || { warn "goacos 注销：端口为空，跳过"; return 0; }
  [[ -n "$_ip" ]] || { warn "goacos 注销：DD_GOACOS_IP / DD_HOST 皆空，跳过"; return 0; }
  python3 - "$_addr" "$_ip" "$_port" "$_svc" "$_ns" "$_grp" <<'PY'
import json, sys, urllib.parse, urllib.request

addr, ip, port, svc, ns, grp = sys.argv[1:7]
port = int(port)
base = addr.rstrip("/")


def delete(path, params):
    url = base + path + "?" + urllib.parse.urlencode(params)
    try:
        with urllib.request.urlopen(urllib.request.Request(url, method="DELETE"), timeout=8) as r:
            return r.status, r.read().decode(errors="replace")
    except Exception as exc:  # noqa: BLE001
        code = getattr(exc, "code", 0)
        return code, str(exc)


st, body = delete("/nacos/v1/ns/instance",
                  {"ip": ip, "port": port, "serviceName": svc, "namespaceId": ns,
                   "groupName": grp, "ephemeral": "false"})
if st in (200, 204, 404):
    print(f"OK deregistered {ip}:{port} (status={st})")
    sys.exit(0)
print(f"DEREGISTER-FAIL {st} {body[:160]}", file=sys.stderr)
sys.exit(2)
PY
}

# dd_switch_upstream <端口> [已验证的版本身份] —— 把 upstream 主 server 行改到 <端口> 并 reload。
# 幂等：已经是该端口时不动文件（仍会 reload，nginx 平滑重载不中断连接）。
#
# ★ 2026-10-20 修（判据门 deploy_211_teardown_order_test.sh 场景⑤抓到）：
#   原实现是「先改文件 → 再 nginx -t → 失败就只 warn 不 reload」。
#   失败形态是**潜伏的半切换态**：磁盘上的配置已指向候选端口，nginx 跑的
#   还是旧配置（流量没变，暂不致命）—— 但此后**任何一次** nginx reload
#   （人工的、systemd 的、crontab 的）都会把这份已改未验证的配置加载进去。
#   ⇒ 改成：**先备份改前内容 → 改文件 → nginx -t → 失败则把文件还原**。
#   还原后磁盘与运行态一致，不留半切换态。
dd_switch_upstream() {
  local _port="$1" _expected="${2:-}" _conf="$DD_NGINX_CONF" _bak
  DD_SWITCH_REGISTRY_OK=0
  DD_UPSTREAM_RESTORE_REQUIRED=0
  [[ -f "$_conf" ]] || { warn "nginx conf 不在场（${_conf}），无法切流"; return 1; }
  if ! grep -q "upstream ${DD_NGINX_UPSTREAM}" "$_conf"; then
    warn "nginx conf 无 upstream ${DD_NGINX_UPSTREAM} 块，无法切流"
    return 1
  fi
  _bak="${_conf}.bak-dd-upstream"
  if [[ ! -f "$DD_UPSTREAM_PORT_HELPER" ]]; then
    warn "upstream 端口判定脚本不在场（${DD_UPSTREAM_PORT_HELPER}）⇒ 拒绝切流（不做半吊子改写）"
    return 1
  fi
  if [[ "$DD_TARGET" == "211" ]] && ! dd_slot_matches "$_port" "$_expected"; then
    warn "目标槽 ${_port} 未通过就绪或版本校验，拒绝改 upstream"
    return 1
  fi
  local _sw_out
  if ! _sw_out="$(python3 "$DD_UPSTREAM_PORT_HELPER" \
                  --conf "$_conf" --upstream "$DD_NGINX_UPSTREAM" \
                  --switch "$_port" --backup "$_bak" 2>&1)"; then
    warn "切流补丁未应用（upstream 块形态变了？判定=${_sw_out:-empty}）"
    return 1
  fi
  if ! nginx -t >/dev/null 2>&1; then
    warn "nginx -t 失败"
  elif [[ "$DD_TARGET" == "211" ]] && ! dd_slot_matches "$_port" "$_expected"; then
    warn "目标槽 ${_port} 在 reload 前失去就绪状态或版本身份不符"
  else
    # 即使命令返回失败，Nginx 也可能已收到信号，需要恢复原入口。
    DD_UPSTREAM_RESTORE_REQUIRED=1
    if nginx -s reload >/dev/null 2>&1; then
      log "nginx upstream ${DD_NGINX_UPSTREAM} → 127.0.0.1:${_port}（已 reload）"
      if dd_register_goacos "$_port"; then
        DD_SWITCH_REGISTRY_OK=1
        log "goacos 注册表已指向 127.0.0.1:${_port}（${DD_GOACOS_SERVICE:-llm-gateway}）"
      else
        warn "goacos 注册表更新失败（端口 ${_port}）—— 消费方可能仍读到旧端口，需手工重登记"
      fi
      return 0
    fi
    warn "nginx reload 失败"
  fi
  if cp -f "$_bak" "$_conf" 2>/dev/null; then
    warn "已还原 ${_conf}（备份 ${_bak}）"
  else
    DD_UPSTREAM_RESTORE_REQUIRED=1
    warn "还原配置失败（${_conf}），请核对 upstream"
  fi
  return 1
}

# 就绪探测需要排除 HTTP 200 的 lite 模式，并兼容旧版仅返回 status 的形态。
dd_ready_state() {
  python3 -c 'import json, sys
try:
    data = json.load(sys.stdin)
except ValueError:
    print("parse_error")
    sys.exit()
if not isinstance(data, dict):
    print("parse_error")
elif str(data.get("mode") or data.get("storage_mode") or "").lower() == "lite":
    print("lite")
else:
    for key, error in (("database", "db_down"), ("redis", "redis_down")):
        value = data.get(key)
        if key in data and (not isinstance(value, dict) or value.get("connected") is not True):
            print(error)
            sys.exit()
    status = str(data.get("status") or "").lower()
    print("ok" if status in ("ready", "ok", "healthy") else "not_ready")
' 2>/dev/null || printf '%s\n' parse_error
}

# ── 公网入口（**切流之后**才验）──────────────────────────────────────
# ⚠ 顺序是硬要求：切流前 upstream 还指着旧槽，这时验到的不是本次发布。
# 探不通（连不上）时只告警不阻断（nginx 腿可能绑在别的 IP 上，不是本次部署
# 的责任）；探得通但不是 200（502/5xx）则是真故障 ⇒ 阻断并 abort。
dd_verify_public_entry() {
  local probe_ip="${DD_PUBLIC_PROBE_IP:-$DD_HOST}" code
  code="$(curl -k -sSL --max-time 10 --resolve "${DD_DOMAIN}:443:${probe_ip}" \
      -H 'Accept: text/html' -o /dev/null -w '%{http_code}' \
      "https://${DD_DOMAIN}/dashboard" 2>/dev/null)" || {
    if [[ "${1:-}" == "strict" ]]; then
      warn "公网入口不可达（${probe_ip}:443）"
      return 1
    fi
    warn "公网入口不可达（${probe_ip}:443）——跳过公网校验，不阻断部署"
    return 0
  }
  if [[ "$code" != "200" ]]; then
    warn "公网入口 ${DD_DOMAIN} 返回 ${code}（期望 200）"
    return 1
  fi
  log "公网入口 OK（${DD_DOMAIN} → ${probe_ip}:443 → ${code}）"
  return 0
}

# dd_public_version —— 从**公网**读 /version（切流后的身份复验用）。
# 探不通返回空串（不 die，调用方决定）。
# 独立成函数是为了能**单独驱动**（判据门可以替身化它，做「reload 异步」的
# 竞态回归）。
dd_public_version() {
  local _probe_ip="${DD_PUBLIC_PROBE_IP:-$DD_HOST}" _response
  [[ -n "$DD_DOMAIN" ]] || return 0
  if [[ "$DD_TARGET" == "211" ]]; then
    if _response="$(curl -q --noproxy '*' -k -fsS --max-time 10 --resolve "${DD_DOMAIN}:443:${_probe_ip}" \
                       -w '\n%{http_code}' "https://${DD_DOMAIN}/version" 2>/dev/null)" &&
      [[ "${_response##*$'\n'}" == "200" ]]; then
      printf '%s' "${_response%$'\n'*}"
    fi
    return 0
  fi
  curl -k -fsSL --max-time 10 --resolve "${DD_DOMAIN}:443:${_probe_ip}" \
    "https://${DD_DOMAIN}/version" 2>/dev/null || printf ''
}

# The API can return build_seq as a positive integer or a decimal string.
dd_version_identity() {
  python3 -c '
import json
import re
import sys

data = json.load(sys.stdin)
if not isinstance(data, dict):
    sys.exit(1)
sha, seq = data.get("git_sha"), str(data.get("build_seq"))
if not isinstance(sha, str) or not sha or not re.fullmatch(r"[1-9][0-9]*", seq):
    sys.exit(1)
identity = [sha, seq]
expected = sys.argv[1:]
if identity[:len(expected)] != expected:
    sys.exit(1)
print(json.dumps(identity))
' "$@" 2>/dev/null
}

dd_slot_ready() {
  local _port="$1" _response
  [[ "$_port" =~ ^[0-9]{1,5}$ ]] || return 1
  _response="$(curl -q --noproxy '*' -fsS --max-time 2 -w '\n%{http_code}' \
    "http://127.0.0.1:${_port}/readyz" 2>/dev/null)" &&
    [[ "${_response##*$'\n'}" == "200" && "$(dd_ready_state <<<"${_response%$'\n'*}")" == "ok" ]]
}

dd_require_211_live_primary() {
  [[ "$DD_TARGET" == 211 ]] || return 0
  local _primary _slot_name _ready_response _container_status _attempt
  
  # 步骤 1: 读取 nginx upstream 端口
  if ! _primary="$(dd_upstream_port)"; then
    die "无法从 nginx 配置读取当前活跃槽端口（配置文件: ${DD_NGINX_CONF}, upstream: ${DD_NGINX_UPSTREAM}）"
  fi
  
  # 步骤 2: 验证端口是已知的槽位端口
  if [[ "$_primary" != "$DD_SLOT_A_PORT" && "$_primary" != "$DD_SLOT_B_PORT" ]]; then
    die "nginx upstream 指向未知端口 ${_primary}（已知槽位: a=${DD_SLOT_A_PORT}, b=${DD_SLOT_B_PORT}）"
  fi
  
  # 确定槽位名称
  if [[ "$_primary" == "$DD_SLOT_A_PORT" ]]; then
    _slot_name="a"
  else
    _slot_name="b"
  fi
  
  log "检查活跃槽状态: 槽位 $_slot_name (端口 $_primary)"
  
  # 步骤 3: 检查该槽位是否就绪
  if dd_slot_ready "$_primary"; then
    log "活跃槽状态检查通过: 槽位 $_slot_name (端口 $_primary) 健康"
    return 0
  fi
  
  # 健康检查失败，尝试自动修复
  warn "活跃槽健康检查失败，尝试自动修复..."
  
  # 检查容器状态
  _container_status="$(docker inspect ${DD_CONTAINER_PREFIX}-${_slot_name} --format '{{.State.Status}}' 2>/dev/null || echo 'not_found')"
  
  if [[ "$_container_status" == "not_found" ]]; then
    die "容器 ${DD_CONTAINER_PREFIX}-${_slot_name} 不存在，无法自动修复。建议使用 --rollback $_slot_name"
  fi
  
  if [[ "$_container_status" != "running" ]]; then
    # 容器停止了，尝试启动
    warn "容器状态: ${_container_status}，正在启动容器..."
    if docker start ${DD_CONTAINER_PREFIX}-${_slot_name} >/dev/null 2>&1; then
      log "容器已启动，等待应用就绪..."
    else
      die "无法启动容器 ${DD_CONTAINER_PREFIX}-${_slot_name}，请检查容器状态"
    fi
  else
    # 容器正在运行但未就绪，可能是启动中
    log "容器正在运行但未就绪，等待应用启动..."
  fi
  
  # 等待健康检查通过（最多等待 ${PROBE_TIMEOUT_SECS} 秒，默认 240 秒）
  local _timeout="${PROBE_TIMEOUT_SECS:-240}"
  local _start_time="$(date +%s)"
  local _elapsed=0
  _attempt=0
  
  while (( _elapsed < _timeout )); do
    _attempt=$(( _attempt + 1 ))
    
    if dd_slot_ready "$_primary"; then
      log "✓ 活跃槽恢复成功: 槽位 $_slot_name (端口 $_primary) 现在健康（尝试 $_attempt 次，耗时 ${_elapsed}s）"
      return 0
    fi
    
    # 每 10 次尝试（约 20 秒）报告一次进度
    if (( _attempt % 10 == 0 )); then
      log "  等待活跃槽就绪... (尝试 $_attempt, 已等待 ${_elapsed}s/${_timeout}s)"
    fi
    
    sleep 2
    _elapsed=$(( $(date +%s) - _start_time ))
  done
  
  # 超时后仍未就绪，尝试获取详细状态用于错误报告
  _ready_response="$(curl -q --noproxy '*' -fsS --max-time 2 \
    "http://127.0.0.1:${_primary}/readyz" 2>/dev/null || echo '')"
  
  if [[ -n "$_ready_response" ]]; then
    # 容器响应了但状态不对
    cat >&2 <<EOF
[211] FATAL: 活跃槽 $_slot_name (端口 $_primary) 在 ${_timeout}s 内未能就绪
  · 容器正在运行但应用未就绪
  · 健康检查响应: $_ready_response
  
  诊断建议：
    1. 查看容器日志: ssh $DD_SSH_TARGET 'docker logs --tail 100 ${DD_CONTAINER_PREFIX}-${_slot_name}'
    2. 检查依赖服务: PG 和 Redis 是否可访问
    3. 检查资源: 内存/磁盘是否充足
    
  如果问题持续，考虑使用 --rollback $_slot_name 回滚到上一个版本
EOF
  else
    # 完全无响应
    cat >&2 <<EOF
[211] FATAL: 活跃槽 $_slot_name (端口 $_primary) 在 ${_timeout}s 内未能就绪
  · 容器无响应（连接失败或超时）
  
  诊断建议：
    1. 检查容器状态: ssh $DD_SSH_TARGET 'docker ps -a | grep ${DD_CONTAINER_PREFIX}'
    2. 查看容器日志: ssh $DD_SSH_TARGET 'docker logs --tail 100 ${DD_CONTAINER_PREFIX}-${_slot_name}'
    3. 检查容器是否反复重启: docker inspect ${DD_CONTAINER_PREFIX}-${_slot_name}
    
  如果容器反复崩溃，考虑使用 --rollback $_slot_name 回滚到上一个版本
EOF
  fi
  
  exit 1
}

dd_slot_identity() {
  local _port="$1" _response
  shift
  [[ "$_port" =~ ^[0-9]{1,5}$ ]] || return 1
  _response="$(curl -q --noproxy '*' -fsS --max-time 2 -w '\n%{http_code}' \
    "http://127.0.0.1:${_port}/version" 2>/dev/null)" &&
    [[ "${_response##*$'\n'}" == "200" ]] &&
    dd_version_identity "$@" <<<"${_response%$'\n'*}"
}

dd_slot_matches() {
  local _port="$1" _expected="$2" _actual
  if [[ -n "$_expected" ]]; then
    _actual="$(dd_slot_identity "$_port")" && [[ "$_actual" == "$_expected" ]] || return 1
  fi
  dd_slot_ready "$_port"
}

dd_slot_has_port() {
  local _port="$2" _bindings
  _bindings="$(docker port "$1" 8781/tcp 2>/dev/null)" || return 1
  grep -qxE "(127\.0\.0\.1|0\.0\.0\.0):${_port}" <<<"$_bindings" \
    && ! grep -qvE ":${_port}$" <<<"$_bindings"
}

dd_wait_public_identity() {
  local _expected="$1" _tries="${DD_SWITCH_VERIFY_TRIES:-10}" _actual _i
  for ((_i=1; _i<=_tries; _i++)); do
    _actual="$(dd_public_version | dd_version_identity || true)"
    if [[ "$_actual" == "$_expected" ]]; then
      log "公网版本身份 OK（${_expected}，第 ${_i} 次探到）"
      return 0
    fi
    (( _i == _tries )) || sleep 1
  done
  warn "公网 /version 未证实目标构建：期望=${_expected}，实得=${_actual:-不可读}"
  return 1
}

dd_wait_ready_identity() {
  local _port="$1" _deadline=$((SECONDS + $2)) _identity
  while :; do
    if dd_slot_ready "$_port" && _identity="$(dd_slot_identity "$_port")"; then
      printf '%s' "$_identity"
      return 0
    fi
    (( SECONDS < _deadline )) || return 1
    sleep 1
  done
}

# 磁盘配置可能还没被 nginx 加载，运行中的容器须再核对入口的实际版本。
dd_slot_can_retire() {
  local _container="$1" _port="$2" _primary _running _serving _retiring _public
  [[ "$DD_TARGET" == 211 || "$MODE" == rollback ]] || return 0
  if ! _primary="$(dd_single_slot_port)" || [[ "$_primary" == "$_port" ]]; then
    warn "在役槽保护：端口 ${_port} 仍在 upstream 中或主槽不明确，保留 ${_container}"
    return 1
  fi
  _running="$(docker ps --filter "name=^/${_container}$" --format '{{.Names}}')" || return 1
  [[ -n "$_running" ]] || return 0
  if ! dd_slot_has_port "$_container" "$_port"; then
    warn "在役槽保护：容器 ${_container} 的端口绑定不符，拒绝停止或删除"
    return 1
  fi
  if ! dd_slot_ready "$_primary"; then
    warn "在役槽保护：当前主槽 ${_primary} 未就绪，保留 ${_container}"
    return 1
  fi
  _serving="$(dd_slot_identity "$_primary" || true)"
  _retiring="$(dd_slot_identity "$_port" || true)"
  _public="$(dd_public_version | dd_version_identity || true)"
  if [[ -z "$_public" || "$_public" != "$_serving" || -z "$_retiring" || "$_retiring" == "$_public" \
     || "$(dd_single_slot_port)" != "$_primary" ]]; then
    warn "在役槽保护：入口未证实流量已离开端口 ${_port}，保留 ${_container}"
    return 1
  fi
}

dd_remove_inactive_slot() {
  local _container="$1" _port="$2"
  dd_slot_can_retire "$_container" "$_port" || return 1
  if docker inspect --type container "$_container" >/dev/null 2>&1; then
    dd_stop_container "$_container" >/dev/null && docker rm "$_container" >/dev/null
  fi
}

# dd_force_retire_candidate_slot <容器> <端口> —— 退役**候选槽**（放宽判据版）。
# ★ 为什么需要它（2026-12-22 中断演练实测）：dd_slot_can_retire 用「入口版本
#   身份与待退役槽**不同**」来证明"流量已离开待退役槽"⇒ ★**候选槽与在役槽是
#   同一构建时这条判据永远不成立**（实测：演练中断后候选槽 b 与在役槽 a 同为
#   3534/aad96728 ⇒ 退役被拒 ⇒ 候选槽一直占着 8783 ⇒ ★**下一次部署就在
#   「无法安全替换候选槽 b」处 FATAL** —— 正是上一轮记录的卡死形态）。
#   ⇒ 对「候选槽」这一个角色，用**可判定的三件事**替代版本身份判据：
#     ① 该端口**不在** upstream 里（不会有流量过去）；
#     ② 该端口**不是**当前主槽端口（不是在役槽）；
#     ③ 调用方已确认它的角色是候选槽（本轮创建 / 部署前要替换的那个）。
#   ⇒ 三条都成立 ⇒ 可安全停+删。其它角色（停旧槽、删任意容器）仍走严判据。
dd_force_retire_candidate_slot() {
  local _c="$1" _p="$2" _main _ports
  [[ -n "$_p" ]] || return 1
  _main="$(dd_single_slot_port 2>/dev/null || true)"
  if [[ -z "$_main" ]]; then
    warn "候选槽退役：主槽端口读不出来 ⇒ 不动现场"
    return 1
  fi
  if [[ "$_p" == "$_main" ]]; then
    warn "候选槽退役：端口 ${_p} 就是当前主槽 ⇒ 拒绝"
    return 1
  fi
  _ports="$(dd_upstream_servers 2>/dev/null || true)"
  # ★ 2026-12-22（审阅指出）：**读不到 upstream 列表 ≠ 端口不在 upstream**。
  #   nginx conf 读不出来时 dd_upstream_servers 返回空串 ⇒ 下面的 grep 不匹配
  #   ⇒ 会被误判成「该端口不在 upstream」⇒ **可能误删在役槽**。
  #   ⇒ 读不到就**不动现场**（宁可不删，也不误删）。
  if [[ -z "$_ports" ]]; then
    warn "候选槽退役：读不到 upstream 端口列表（conf 不可读？）⇒ 不动现场"
    return 1
  fi
  if printf '%s\n' "$_ports" | grep -qx "$_p"; then
    warn "候选槽退役：端口 ${_p} 仍在 upstream 里 ⇒ 拒绝"
    return 1
  fi
  if ! docker inspect --type container "$_c" >/dev/null 2>&1; then
    return 0
  fi
  dd_stop_container "$_c" >/dev/null 2>&1 || true
  docker rm "$_c" >/dev/null 2>&1 || true
  log "候选槽 ${_c}（端口 ${_p}）已退役：不在 upstream、不是主槽端口（与在役槽同构建 ⇒ 版本身份判据不适用）"
  return 0
}

# nginx reload 是异步的。切回后先从入口确认旧槽身份，再允许停候选。
dd_restore_old_upstream() {
  local _port="$1" _candidate_port="$2" _old _candidate
  if ! _old="$(dd_wait_ready_identity "$_port" "${DD_SWITCH_VERIFY_TRIES:-10}")"; then
    warn "旧槽端口 ${_port} 尚未就绪，保留候选槽"
    return 1
  fi
  _candidate="$(dd_slot_identity "$_candidate_port" || true)"
  if ! dd_switch_upstream "$_port" "$_old"; then
    warn "upstream 切回失败，保留候选槽；请核对 ${DD_NGINX_CONF} 的 ${DD_NGINX_UPSTREAM} 块"
    return 1
  fi
  if [[ -n "$_candidate" && "$_candidate" != "$_old" ]] && dd_wait_public_identity "$_old"; then
    log "upstream 已切回旧槽端口 ${_port}（入口版本已复验）"
    return 0
  fi
  warn "入口未证实切回旧槽端口 ${_port}，保留候选槽"
  return 1
}

# ---- abort：恢复旧槽服务，确认入口切回后再清理候选槽 ---------------------
dd_abort_deploy() {
  local _reason="$1" _candidate_container
  warn "回退本次部署（蓝绿 abort）：$_reason"
  if [[ "$DD_OLD_STOPPED" == "1" && -n "$DD_ACTIVE_SLOT" ]]; then
    if docker start "$(dd_container_name "$DD_ACTIVE_SLOT")" >/dev/null 2>&1; then
      log "旧槽 ${DD_ACTIVE_SLOT} 已重新拉起"
    else
      warn "旧槽拉起失败，保留候选槽；请检查 $(dd_container_name "$DD_ACTIVE_SLOT")"
      return 1
    fi
  fi
  if [[ "$DD_SWITCHED" == "1" ]]; then
    [[ -n "$DD_ACTIVE_SLOT" ]] || return 1
    dd_restore_old_upstream "$(dd_slot_port "$DD_ACTIVE_SLOT")" "$DD_CANDIDATE_PORT" || return 1
    dd_write_active_slot "$DD_ACTIVE_SLOT" || true
    [[ "$DD_TARGET" != 211 || "$DD_SWITCH_REGISTRY_OK" == 1 ]] || return 1
  fi
  if [[ "$DD_CANDIDATE_CREATED" == "1" ]]; then
    _candidate_container="$(dd_container_name "$DD_CANDIDATE_SLOT")"
    dd_remove_inactive_slot "$_candidate_container" "$DD_CANDIDATE_PORT" || return 1
    log "候选槽 ${DD_CANDIDATE_SLOT} 已清理（容器 ${_candidate_container}）"
  fi
  return 0
}

# dd_fail <原因> —— 失败即 abort（旧槽继续服务），然后退出。
dd_fail() {
  local _reason="$1"
  if [[ -n "$DD_CANDIDATE_SLOT" || "$DD_SWITCHED" == "1" ]]; then
    dd_abort_deploy "$_reason" || warn "回退未完全成功，需人工确认槽位与 upstream"
  fi
  die "$_reason"
}

dd_rollback() {
  local _slot="$1" _port _container _from _from_slot _from_container _before _public _version
  local _timeout="${PROBE_TIMEOUT_SECS:-240}"
  [[ "$_timeout" =~ ^[1-9][0-9]*$ ]] || { warn "PROBE_TIMEOUT_SECS 必须是正整数"; return 1; }
  _port="$(dd_slot_port "$_slot")" || return 1
  _container="$(dd_container_name "$_slot")"
  if ! _from="$(dd_single_slot_port)"; then
    warn "回滚要求 Nginx 只有一个已知主槽；请先确认 upstream（双活时先收敛副节点）"
    return 1
  fi
  if ! docker inspect --type container "$_container" >/dev/null 2>&1; then
    warn "缺少可回滚容器 ${_container}"
    return 1
  fi
  _before="$(dd_slot_identity "$_from" || true)"
  _public="$(dd_public_version | dd_version_identity || true)"
  if [[ -n "$_public" && "$_public" != "$_before" ]]; then
    warn "入口版本与 Nginx 配置的主槽不一致，保留两槽"
    return 1
  fi
  if [[ "$_from" == "$_port" ]]; then
    [[ -n "$_public" && "$(dd_wait_ready_identity "$_port" "$_timeout")" == "$_public" ]] \
      && dd_verify_public_entry strict && [[ "$(dd_single_slot_port)" == "$_port" ]] \
      && dd_slot_matches "$_port" "$_public" && dd_write_active_slot "$_slot" || return 1
    log "槽 ${_slot} 已在役（${_public}）"
    return 0
  fi
  if ! docker start "$_container" >/dev/null; then
    warn "无法启动回滚槽 ${_container}"
    return 1
  fi
  if ! dd_slot_has_port "$_container" "$_port"; then
    warn "回滚容器 ${_container} 未发布到槽位端口 ${_port}"
    return 1
  fi
  if ! _version="$(dd_wait_ready_identity "$_port" "$_timeout")"; then
    warn "回滚槽 ${_slot} 未通过 /readyz 和 /version，保留两槽"
    return 1
  fi
  if [[ "$_version" == "$_before" || "$(dd_single_slot_port)" != "$_from" ]]; then
    warn "回滚槽版本无法区分或 upstream 已变化，保留两槽"
    return 1
  fi
  if ! dd_switch_upstream "$_port" "$_version" || ! dd_wait_public_identity "$_version" \
     || ! dd_verify_public_entry strict || [[ "$(dd_single_slot_port)" != "$_port" ]] \
     || ! dd_slot_matches "$_port" "$_version"; then
    if [[ "$DD_UPSTREAM_RESTORE_REQUIRED" == 1 ]]; then
      dd_restore_old_upstream "$_from" "$_port" || warn "未证实恢复原入口，请核对 Nginx 和两槽状态"
    fi
    return 1
  fi
  dd_write_active_slot "$_slot" || return 1
  log "回滚已切流到槽 ${_slot}（${_version}）"
  if [[ "$_from" == "$DD_SLOT_A_PORT" ]]; then _from_slot=a; else _from_slot=b; fi
  _from_container="$(dd_container_name "$_from_slot")"
  if docker inspect --type container "$_from_container" >/dev/null 2>&1; then
    if [[ "$DD_SWITCH_REGISTRY_OK" != 1 ]] \
       || ! dd_slot_can_retire "$_from_container" "$_from" \
       || ! dd_stop_container "$_from_container" >/dev/null; then
      warn "回滚入口已生效，原槽 ${_from_container} 保留运行，请核对流量和注册表"
      return 1
    fi
    log "原槽 ${_from_container} 已排空并保留，可用于再次切换"
  fi
}

if [[ "$MODE" == "rollback" ]]; then
  dd_rollback "$DD_ROLLBACK_SLOT" || die "回滚未完整完成，请核对上方日志"
  DD_DEPLOY_COMPLETED=1
  exit 0
fi

if [[ "$MODE" == "status" ]]; then
  show_status
  exit 0
fi

# --probe-only：探测 + show_status + 真伪密码验证，但不构建不启动
if [[ "$MODE" == "probe-only" ]]; then
  show_status
  if [[ -n "$PG_FOUND" ]]; then
    echo
    echo "PG 复用细节:"
    echo "  container     = $PG_FOUND"
    echo "  POSTGRES_USER = $(docker exec "$PG_FOUND" printenv POSTGRES_USER 2>/dev/null || echo '?')"
    echo "  POSTGRES_DB   = $(docker exec "$PG_FOUND" printenv POSTGRES_DB 2>/dev/null || echo '?')"
    echo "  网关库状态     = $(pg_gateway_db_state "$PG_FOUND")（有网关库, 网关对象数）"
  fi
  if [[ -n "$REDIS_FOUND" ]]; then
    echo
    echo "Redis 复用细节:"
    echo "  container  = $REDIS_FOUND"
    echo "  password 长度 = ${#REDIS_PASSWORD}（空=trust 模式）"
    docker exec "$REDIS_FOUND" redis-cli ${REDIS_PASSWORD:+-a "$REDIS_PASSWORD"} INFO server 2>/dev/null | grep -E "redis_version|cluster_enabled|tcp_port" | sed 's/^/    /'
    # 端到端 PING 一次，确认捕获的密码真能通过
    pong="$(docker exec "$REDIS_FOUND" redis-cli ${REDIS_PASSWORD:+-a "$REDIS_PASSWORD"} PING 2>/dev/null | tail -n 1)"
    echo "  PING(end-to-end) = $pong"
  fi
  exit 0
fi

if [[ "$MODE" == "stop" ]]; then
  # ★ 停而不删（与「停旧槽」同一口径）：容器与镜像都留着 ⇒ 人工 docker start
  #   即可回到停机前的版本。停掉的容器不占端口（端口由 docker proxy 释放），
  #   下一轮部署的候选槽起得来。
  log "停止网关容器（两个槽 + 历史单机容器；不动 PG/Redis，容器保留可 start 回来）"
  for _slot in a b; do
    _c="$(dd_container_name "$_slot")"
    if docker inspect --type container "$_c" >/dev/null 2>&1; then
      dd_stop_container "$_c" >/dev/null 2>&1 || warn "停止 ${_c} 失败"
    fi
  done
  # 蓝绿之前的单机形态容器（<prefix>，无 -<slot> 后缀）：一并停掉，
  # 否则它还占着槽 a 的端口，下一次蓝绿部署的候选槽起不来。
  if docker inspect --type container "$DD_CONTAINER_PREFIX" >/dev/null 2>&1; then
    dd_stop_container "$DD_CONTAINER_PREFIX" >/dev/null 2>&1 || warn "停止 ${DD_CONTAINER_PREFIX} 失败"
  fi
  # ★ 双活副节点（--s）：MODE=stop 的口径是「整机网关停服」，副节点一并停
  #   （它的 env 记录在 env/secondary.env，持久文件 ⇒ 下次 --start-secondary
  #   照常重建，不需要在这里摘 nginx 行——端口释放后 nginx 轮询到死端口
  #   会自动摘除，见 dd_start_secondary 的健康说明）。
  if docker inspect --type container "$DD_SECONDARY_CONTAINER" >/dev/null 2>&1; then
    dd_stop_container "$DD_SECONDARY_CONTAINER" >/dev/null 2>&1 || warn "停止 ${DD_SECONDARY_CONTAINER} 失败"
  fi
  exit 0
fi

# =============================================================================
# ── 双活副节点生命周期（2026-11-27 多节点轮）────────────────────────────────
# =============================================================================
# 目标形态：主槽（蓝绿 a/b 之一，active 角色）照常承担蓝绿发布与全部后台
# 循环；副节点（<prefix>-s，端口 DD_SECONDARY_PORT，traffic-only 角色）只接
# 流量。两节点共用同一 PG 库与 Redis——会话/限流/任务队列本就是共享面；
# 节点本地状态（Bleve 索引、session-archive、keystore 快照）落**独立**的
# data-s/logs-s 卷 ⇒ 无共享写面。
#
# ★ 镜像与构建面（本轮的核心决策）：副节点**复用在役主槽的镜像**
#   （<prefix>:latest，即当前接流的那个二进制）。理由：
#   · 多节点改造是基础设施变更（nginx + 容器 + 角色变量），不需要新二进制；
#   · 在役镜像已被生产流量验证——不用它才是引入漂移；
#   · 常规部署受双活守卫拦下 ⇒ 想换镜像：--stop-secondary → 部署 →
#     --start-secondary（文档见各模式段）。
#
# ★ 角色机制（config/runtime_role.go）：active / traffic-only 二值、未知值
#   fail-closed；traffic-only 跳过全部「数据面专属」后台循环（物化视图刷新、
#   亲和学习等），**保留**凭据恢复与配额探测（2026-09-09/10 P0 修复口径：
#   集群主节点不在时凭据自愈仍然存活）。副节点显式注入
#   LLM_GATEWAY_RUNTIME_ROLE=traffic-only ⇒ 无仲裁循环的双份写风险由角色
#   机制兜底（残余风险见 P2 孤循环审计）。
#
# ★ env 来源：主槽的持久 env（$DD_STATE_DIR/env/gateway.env）是唯一事实源
#   （引擎每次部署重写它）。副节点 env 在其上派生并**显式覆盖**身份/角色/
#   连接池三项，落 $DD_STATE_DIR/env/secondary.env（600）供审计与重启复用。
#   覆盖项：
#     · LLM_GATEWAY_RUNTIME_ROLE=traffic-only      —— 角色隔离（本模式的立身之本）
#     · LLM_GATEWAY_DB_MAX_CONNS（默认 10）        —— 双节点连接预算（见头注容量段）
#     · LLM_GATEWAY_LOG_INDEX_DIR / SESSION_RAW_DIR —— 节点本地状态落独立卷
#   其余键（DATABASE_URL/REDIS/SECRET_KEY/API keys/……）照抄主槽值 ⇒ 与在役
#   节点同一身份面（JWT 同链、HMAC 同链、license 同开关）。
dd_secondary_env_file() { printf '%s\n' "${DD_STATE_DIR:-/opt/llm-gateway-go-211}/env/secondary.env"; }

dd_secondary_active() {
  docker inspect --type container "$DD_SECONDARY_CONTAINER" >/dev/null 2>&1
}

# dd_read_env_file_value <file> <KEY> —— 读 env 文件里最后一处 KEY 的值（%q 解码）。
# gateway.env 由引擎 printf '%q' 写出；值解码复用 _dd_unq（同引擎读点纪律）。
dd_read_env_file_value() {
  local _file="$1" _key="$2" _line _raw
  [[ -f "$_file" ]] || return 1
  _line="$(sed -nE "s/^(export )?${_key}=(.*)$/\2/p" "$_file" | tail -1)"
  [[ -n "$_line" ]] || return 1
  _raw="$(_dd_unq "$_line")"
  printf '%s' "$_raw"
}

# dd_start_secondary —— 起副节点 + nginx 双活。
# 幂等：容器已在跑且 healthy ⇒ 幂等返回（nginx 行由 --add-server 幂等保证）。
# 前置：主槽必须有一个在跑（副节点是「第二个流量节点」，没有主槽就没有
# 「主」可依附；镜像也无处可取）。
dd_start_secondary() {
  local _env_file _gw_env_file="$ENV_FILE" _mirror _c="$DD_SECONDARY_CONTAINER"
  local _port="$DD_SECONDARY_PORT" _k _v _val
  _env_file="$(dd_secondary_env_file)"

  # ── 前置检查（任何一个不满足都拒绝起，不做半吊子形态）────────────────
  if ! dd_secondary_active || [[ "$(docker inspect --type container -f '{{.State.Running}}' "$_c" 2>/dev/null)" != "true" ]]; then
    :
  else
    # 容器已在跑：健康则幂等返回；不健康则重建（起副节点的人要的是可用）
    local _h
    _h="$(docker inspect --type container -f '{{.State.Health.Status}}' "$_c" 2>/dev/null || echo none)"
    if [[ "$_h" == "healthy" ]]; then
      log "副节点已在跑且 healthy（${_c} @ ${_port}）⇒ 幂等返回（nginx 行照常补挂）"
    else
      warn "副节点容器存在但状态=${_h} ⇒ 重建"
      docker rm -f "$_c" >/dev/null 2>&1 || true
    fi
  fi

  # 主槽在跑（镜像来源与「依附对象」的双重前置）
  local _main_running=0 _main_c
  for _main_c in "$(dd_container_name a)" "$(dd_container_name b)"; do
    if [[ "$(docker inspect --type container -f '{{.State.Running}}' "$_main_c" 2>/dev/null)" == "true" ]]; then
      _main_running=1; break
    fi
  done
  if [[ "$_main_running" != "1" ]]; then
    die "没有在跑的主槽（$(dd_container_name a) / $(dd_container_name b) 均未运行）—— 副节点依附于在役主槽（镜像与 env 都来自它）；先完成一次常规部署让主槽就位，再 --start-secondary"
  fi
  _mirror="$(docker inspect --type container -f '{{.Config.Image}}' "$_main_c" 2>/dev/null)"
  [[ -n "$_mirror" ]] || die "读不到主槽镜像名（${_main_c}）—— 无法复用镜像"
  log "副节点镜像：复用在役主槽镜像 ${_mirror}（不重新构建 ⇒ 与在役二进制零漂移）"

  # env 事实源必须在场且能读出关键键（读不出 = gateway.env 形状变了/被删了
  # ⇒ 副节点的身份面无法与主槽对齐 ⇒ 拒绝，宁可不起）
  [[ -f "$_gw_env_file" ]] || die "主槽 env 事实源不在场（${_gw_env_file}）—— 副节点 env 从它派生；先跑一次常规部署生成它"
  for _k in LLM_GATEWAY_DATABASE_URL LLM_GATEWAY_REDIS_ADDR LLM_GATEWAY_REDIS_DB LLM_GATEWAY_SECRET_KEY LLM_GATEWAY_API_KEY LLM_GATEWAY_ADMIN_API_KEY LLM_GATEWAY_ENV; do
    dd_read_env_file_value "$_gw_env_file" "$_k" >/dev/null 2>&1 \
      || die "env 事实源里读不到 ${_k} —— 派生副节点 env 会造成身份面与主槽不一致 ⇒ 拒绝起副节点（检查 ${_gw_env_file} 形状）"
  done

  # ── 组装副节点 env（照抄主槽 + 显式覆盖身份键）──────────────────────
  # 覆盖项在此处**显式列出**（不隐藏在循环里）；其余键一律照抄。
  mkdir -p "$(dirname "$_env_file")"
  {
    printf '# llm-gateway-go 副节点 env @ %s（由 deploy-seamless-docker.sh --start-secondary 生成，勿提交）\n' "${DD_HOST:-目标机}"
    printf '# 派生自 %s（主槽事实源）；身份面照抄，角色/连接池/本地状态三项显式覆盖\n' "$_gw_env_file"
    printf 'export LLM_GATEWAY_RUNTIME_ROLE=traffic-only\n'
    printf 'export LLM_GATEWAY_DB_MAX_CONNS=%q\n' "${DD_SECONDARY_DB_MAX_CONNS:-10}"
    # ★ 2026-12-16 P1-5：副节点**不跑启动期 DDL**，只做 catalog 校验。
    #
    #   为什么：db.Open 的 ApplyMigrations 链里有大量「ALTER TABLE …
    #   ADD COLUMN IF NOT EXISTS」⇒ **列已存在也要取 ACCESS EXCLUSIVE 锁**
    #   ⇒ 主副**同时**启动时会在同一批热表上排队 ⇒ 锁等待放大 ⇒ 可能撞
    #   角色级 statement_timeout（57014）⇒ boot 重试再撞 ⇒ postgres
    #   disabled ⇒ **副节点起不来**。
    #   ⇒ 多副本的正确形态：**主节点跑迁移，副节点只校验**。
    #
    #   ★ 迁移由部署序列执行：先跑 `gateway migrate`（主节点/独立一步），
    #   再起副节点。副节点自己**不改 schema**。
    #   ★ 逃生舱：DD_SECONDARY_RUN_MIGRATIONS=true 可让副节点也跑 DDL
    #   （单节点调试时用）。
    if [[ "${DD_SECONDARY_RUN_MIGRATIONS:-false}" == "true" ]]; then
      warn "副节点将自行跑启动期 DDL（DD_SECONDARY_RUN_MIGRATIONS=true）—— 与主节点同时启动时会在热表上排队抢 ACCESS EXCLUSIVE 锁"
    else
      printf 'export LLM_GATEWAY_DB_MIGRATIONS_MODE=off\n'
    fi
    # ★ 2026-12-16 P1-3：声明副本数，让连接池上限**按副本分摊**。
    #
    #   池子上限是**每进程**的 ⇒ N 个副本 ⇒ 网关一家在 PG 上的总占用是 N 倍
    #   ⇒ PG 是多服务共用实例时（211 实测 max_connections=500、当前 135 条
    #   客户端连接、网关两实例占 31+20=51 条）⇒ 副本数变多会让网关总占用
    #   线性膨胀 ⇒ ⇒ 必须分摊。
    #
    #   ★ 副节点默认声明 **2 个副本**（主 + 副）⇒ 每副本池上限减半
    #     ⇒ 合计不变 ⇒ 不会因为加副本而多吃 PG 槽位。
    #   ★ 第三次起副节点时，运维应把两个副节点都改成 3（或用
    #     DD_REPLICA_COUNT 覆盖）⇒ 否则分摊基数仍按 2 算 ⇒ 总量会超出。
    local _sec_replica_count=""
    _sec_replica_count="$(dd_read_env_file_value "$_gw_env_file" LLM_GATEWAY_REPLICA_COUNT 2>/dev/null || true)"
    _sec_replica_count="${_sec_replica_count:-${DD_REPLICA_COUNT:-2}}"
    if [[ ! "$_sec_replica_count" =~ ^[1-9][0-9]*$ ]]; then
      warn "主槽 env 的 LLM_GATEWAY_REPLICA_COUNT=${_sec_replica_count:-空} 非法 ⇒ 副节点回落 ${DD_REPLICA_COUNT:-2}"
      _sec_replica_count="${DD_REPLICA_COUNT:-2}"
    fi
    printf 'export LLM_GATEWAY_REPLICA_COUNT=%q\n' "$_sec_replica_count"
    # ★ 2026-12-17：主槽若**未**声明副本数 ⇒ 主槽池上限**不按副本分摊**
    #   （db/db.go:105 只在 replicas > 1 时分摊；且显式 LLM_GATEWAY_DB_MAX_CONNS
    #    视为「每副本上限」不再分摊）⇒ 双副本总预算 = 主槽**满额** + 副节点 N，
    #    与「按副本分摊」的意图不一致（211 实测：主槽未声明 ⇒ 不分摊）。
    #   ★ 2026-12-18：主槽侧已接线（GATEWAY-ENV-WRITE + GW_ENV 写
    #     LLM_GATEWAY_REPLICA_COUNT，跨部署保留；211 入口默认 DD_REPLICA_COUNT=2）
    #     ⇒ 本提醒只兜底「主槽 env 确实未声明」的存量/他机形态。
    if ! grep -qE "^[[:space:]]*(export[[:space:]]+)?LLM_GATEWAY_REPLICA_COUNT=" "$_gw_env_file" 2>/dev/null; then
      warn "主槽 env（${_gw_env_file}）未声明 LLM_GATEWAY_REPLICA_COUNT ⇒ 主槽连接池不按副本分摊（吃满单副本上限）⇒ 双副本总预算 ≈ 主槽满额 + 副节点 ${DD_SECONDARY_DB_MAX_CONNS:-10}；建议在主槽 env 设 LLM_GATEWAY_REPLICA_COUNT=${DD_REPLICA_COUNT:-2}（并保持不设 LLM_GATEWAY_DB_MAX_CONNS，让它真的分摊）"
    fi
    # ★ 路径必须是**容器内路径**（网关进程在容器里 mkdir）：data-s 挂载点 =
    #   /app/data ⇒ 归档/索引落 /app/data 下。首版写了宿主绝对路径
    #   /opt/kaixuan/... ⇒ 容器内 mkdir /opt/kaixuan 权限拒绝 ⇒ os.Exit(1)
    #   crash loop（211 实测 Restart 27 次）。主槽两键走默认相对路径（落
    #   WORKDIR/data ⇒ 挂载卷内）——副节点显式钉进独立卷 data-s。
    printf 'export LLM_GATEWAY_LOG_INDEX_DIR=%q\n' "/app/data/bleve-index"
    printf 'export LLM_GATEWAY_SESSION_RAW_DIR=%q\n' "/app/data/session-archive"
    # 部署期注入键补齐段（2026-11-27 真机补）：gateway.env 只存持久运维键，
    # 部署机转发的一部分键（STATIC_DIR / POSTGRES_URL / RECONCILIATION_* 等）
    # 只在容器创建时 -e 注入、从未落 gateway.env ⇒ 只照抄文件会缺键。
    # 事实源=在役主槽容器的真实 env：取它有而 gateway.env 没有的
    # LLM_GATEWAY_* 键补进来（逐行 %q 转义，与照抄段同构）。
    local _main_keys_file _envfile_keys_file _extra_line _extra_k
    _main_keys_file="$(mktemp)"; _envfile_keys_file="$(mktemp)"
    docker inspect "$_main_c" --format '{{range .Config.Env}}{{println .}}{{end}}' 2>/dev/null \
      | grep -E '^LLM_GATEWAY_[A-Za-z0-9_]+=' | cut -d= -f1 | sort -u > "$_main_keys_file" \
      || true
    grep -oE '^(export )?LLM_GATEWAY_[A-Za-z0-9_]+=' "$_gw_env_file" 2>/dev/null \
      | sed 's/^export //' | tr -d '=' | sort -u > "$_envfile_keys_file" || true
    while IFS= read -r _extra_k; do
      [[ -n "$_extra_k" ]] || continue
      grep -qxF "$_extra_k" "$_envfile_keys_file" && continue
      _extra_line="$(docker inspect "$_main_c" --format '{{range .Config.Env}}{{println .}}{{end}}' 2>/dev/null \
        | grep -E "^${_extra_k}=" | head -1)"
      [[ -n "$_extra_line" ]] || continue
      printf 'export %s\n' "$(printf '%q' "$_extra_line")"
    done < "$_main_keys_file"
    rm -f "$_main_keys_file" "$_envfile_keys_file"
    # 全量照抄段：从 gateway.env 逐行搬运（跳过将被覆盖的四个键与注释/空行）。
    # 值原样搬运（仍是 %q 形态）——docker 注入时逐键 _dd_unq 解码。
    # ★ 2026-11-27 真机修正：gateway.env 的行**本身带 `export ` 前缀** ⇒ 先剥
    #   掉再统一写一层；首版直接 `printf 'export %s\n' "$_line"` 产出
    #   `export export KEY=…` ⇒ 注入循环剥一层后 _k=「export KEY」，docker
    #   收到垃圾键名 ⇒ 副节点容器只剩覆盖段 4 键活着（no DB / no Redis ⇒
    #   readyz 不通 FATAL）。211 实测：secondary.env 45 行、容器只挂 4 键。
    local _line _key
    while IFS= read -r _line || [[ -n "$_line" ]]; do
      case "$_line" in
        ''|'#'*) continue ;;
      esac
      _line="${_line#export }"
      _key="${_line%%=*}"
      case "$_key" in
        LLM_GATEWAY_RUNTIME_ROLE|LLM_GATEWAY_DB_MAX_CONNS|LLM_GATEWAY_LOG_INDEX_DIR|LLM_GATEWAY_SESSION_RAW_DIR|LLM_GATEWAY_DB_MIGRATIONS_MODE|LLM_GATEWAY_REPLICA_COUNT) continue ;;
      esac
      printf 'export %s\n' "$_line"
    done < "$_gw_env_file"
  } > "$_env_file"
  chmod 600 "$_env_file"

  # ── 注入容器（-e 逐键解码；secret 不回显）────────────────────────────
  local _env_args=()
  while IFS= read -r _line || [[ -n "$_line" ]]; do
    # ★ 只注入 export 前缀行；空行/注释行跳过。首版 case 把 ''|'#'* 与
    #   'export '* 一起落到处理分支 ⇒ 头部注释行被当键名注入（键名守卫
    #   当场拦下：非法键名「# llm-gateway-go 副节点 env @ …」）。
    case "$_line" in
      'export '*) : ;;
      *) continue ;;
    esac
    _line="${_line#export }"
    _k="${_line%%=*}"
    _v="${_line#*=}"
    # ★ 键名合法性守卫（2026-11-27 真机教训）：双层 export 产出的
    #   「export KEY」这类垃圾键名在此处必须当场拒绝——静默注入会让容器
    #   缺键、症状延迟到 readyz 才暴露（中间隔着 no DB/no Redis 误导链）。
    if [[ "$_k" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
      :
    else
      die "secondary.env 出现非法键名「${_k:0:40}」—— env 派生层或 %q 解码层损坏 ⇒ 拒绝注入（宁可不起副节点）"
    fi
    _val="$(_dd_unq "$_v")"
    _env_args+=( -e "${_k}=${_val}" )
  done < "$_env_file"
  # 身份键再显式核对一次（-e 注入层面）：角色与连接池必须来自覆盖段
  log "副节点 env：$(grep -c '^export' "$_env_file") 键（role=traffic-only, db_max_conns=${DD_SECONDARY_DB_MAX_CONNS:-10}, 本地状态=data-s/logs-s 独立卷）"

  # ── 独立卷 + 起容器 ─────────────────────────────────────────────────
  mkdir -p "${DD_GW_DATA_ROOT}/data-s" "${DD_GW_DATA_ROOT}/logs-s"
  chown -R 65532:65532 "${DD_GW_DATA_ROOT}/data-s" "${DD_GW_DATA_ROOT}/logs-s" 2>/dev/null || true
  # web 静态资源与 version.json：**复用在役主槽**的种子（只读挂载 ⇒ 与主槽
  # 同一份 SPA/版本戳；副节点无独立的版本生命周期——它的版本就是主槽的版本）。
  # ★ 2026-11-28 修正（r9 真机抓到）：选槽判据原为「目录存在性」（for a b;
  #   -d web/$slot/dist ⇒ 挑中第一个目录还在的槽）——旧槽虽停但目录仍在 ⇒
  #   挑中**非在役旧槽** ⇒ 副节点挂旧 SPA/旧版本戳 ⇒ nginx 双行轮询下
  #   /api/system/version 一半新一半旧 ⇒ 前端更新横幅常驻 + /m 移动端滞后。
  #   修正＝与上方「镜像来源」同款判据：取**在役主槽容器**的槽位；目录
  #   存在性只作兜底（在役槽种子目录缺失时才回退，并保留 warn）。
  local _main_slot_web=""
  local _active_for_web="$(dd_active_slot 2>/dev/null || true)"
  case "$_active_for_web" in
    a|b)
      if [[ -d "${DD_GW_DATA_ROOT}/web/${_active_for_web}/dist" ]]; then
        _main_slot_web="$_active_for_web"
      else
        warn "在役槽 ${_active_for_web} 的 web 种子目录缺失 ⇒ 回退按目录存在性选槽（版本戳/SPA 可能与主槽漂移）"
      fi
      ;;
  esac
  if [[ -z "$_main_slot_web" ]]; then
    for _main_c in a b; do
      if [[ -d "${DD_GW_DATA_ROOT}/web/${_main_c}/dist" ]]; then
        _main_slot_web="$_main_c"; break
      fi
    done
  fi
  local _web_mounts=()
  if [[ -n "$_main_slot_web" ]]; then
    _web_mounts+=(
      -v "${DD_GW_DATA_ROOT}/web/${_main_slot_web}/dist:/app/web/dist:ro"
      -v "${DD_GW_DATA_ROOT}/version/${_main_slot_web}.json:/app/version.json:ro"
    )
    [[ -d "${DD_GW_DATA_ROOT}/web-mobile/${_main_slot_web}/dist" ]] && \
      _web_mounts+=( -v "${DD_GW_DATA_ROOT}/web-mobile/${_main_slot_web}/dist:/app/web-mobile/dist:ro" )
  else
    warn "读不到主槽 web 种子目录 ⇒ 副节点按纯 API 形态起（站点根路径将退化成版本 JSON）"
  fi

  docker rm -f "$_c" >/dev/null 2>&1 || true
  docker run -d --name "$_c" --restart unless-stopped \
    --network "$DD_NETWORK" \
    -p "${_port}:8781" \
    -v "${DD_GW_DATA_ROOT}/data-s:/app/data" \
    -v "${DD_GW_DATA_ROOT}/logs-s:/app/logs" \
    -v "${DD_GW_DATA_ROOT}/configs:/app/configs:ro" \
    ${_web_mounts[@]+"${_web_mounts[@]}"} \
    ${_env_args[@]+"${_env_args[@]}"} \
    "$_mirror" >/dev/null \
    || die "副节点容器启动失败（${_c} @ ${_port}）"
  log "副节点容器已起：${_c} @ ${_port}（traffic-only；等待 readyz）"

  # ── 就绪验证（与候选槽同一判据：readyz 必须 ok 且非 lite）────────────
  local _i _ready_body="" _ok=0
  for _i in $(seq 1 "$(( ${PROBE_TIMEOUT_SECS:-120} / 2 ))"); do
    if _ready_body="$(curl -fsS "http://127.0.0.1:${_port}/readyz" 2>/dev/null)"; then
      _ok=1; break
    fi
    sleep 2
  done
  if [[ "$_ok" != "1" ]]; then
    warn "副节点未就绪，最近日志："
    docker logs --tail 40 "$_c" >&2 || true
    die "副节点就绪验证失败（readyz 不通）—— 未挂 nginx 行，主槽流量不受影响"
  fi
  case "$(dd_ready_state <<<"$_ready_body")" in
    ok) log "副节点 readyz OK（database+redis connected）" ;;
    *)
      warn "副节点 readyz 正文: $_ready_body"
      docker logs --tail 40 "$_c" >&2 || true
      die "副节点就绪验证失败（check=$(dd_ready_state <<<"$_ready_body")）—— 未挂 nginx 行，主槽流量不受影响"
      ;;
  esac
  # 角色自证：/version 的 runtime_role 必须是 traffic-only（判据钉在响应体，
  # 不是钉在「我们注入了什么」）
  local _vjson _role
  _vjson="$(curl -fsS "http://127.0.0.1:${_port}/version" 2>/dev/null || true)"
  _role="$(printf '%s' "$_vjson" | python3 -c 'import json,sys
try: print(json.load(sys.stdin).get("runtime_role") or "")
except Exception: print("")' 2>/dev/null || printf '')"
  if [[ "$_role" != "traffic-only" ]]; then
    warn "副节点 /version.runtime_role=${_role:-空}（期望 traffic-only）—— 角色注入未在响应体得到证实，继续但标红"
  else
    log "副节点角色自证 OK（/version.runtime_role=traffic-only）"
  fi

  # ── nginx 双活：追加副节点行 + reload ────────────────────────────────
  local _conf="$DD_NGINX_CONF" _bak
  [[ -f "$_conf" ]] || die "nginx conf 不在场（${_conf}），无法挂双活行"
  _bak="${_conf}.bak-dd-secondary"
  local _sw_out
  if ! _sw_out="$(python3 "$DD_UPSTREAM_PORT_HELPER" \
                  --conf "$_conf" --upstream "$DD_NGINX_UPSTREAM" \
                  --add-server "$_port" --backup "$_bak" 2>&1)"; then
    die "副节点 nginx 行追加失败（判定=${_sw_out}）—— 容器 ${_c} 已起但未接流；处置：人工核对 upstream 块后重跑 --start-secondary（幂等）"
  fi
  log "nginx upstream 追加副节点行（判定=${_sw_out}）"
  if ! nginx -t >/dev/null 2>&1; then
    cp -f "$_bak" "$_conf" 2>/dev/null || true
    die "nginx -t 失败，已还原 ${_conf}（备份 ${_bak}）—— 副节点容器在跑但未接流"
  fi
  if ! nginx -s reload >/dev/null 2>&1; then
    warn "nginx reload 失败（配置已写，需人工 reload）—— 副节点暂不接流"
    return 1
  fi
  # goacos：双活注册（只注册、不注销主槽那条）
  if dd_register_goacos "$_port" 1; then
    log "goacos 注册表已追加 127.0.0.1:${_port}（保留主槽条目）"
  else
    warn "goacos 副节点登记失败（端口 ${_port}）—— 消费方暂看不到副节点，需手工补登记"
  fi
  log "=========================================================="
  log "双活副节点已上线 @ ${DD_HOST:-本机}"
  log "  副节点  : ${_c} @ 127.0.0.1:${_port}（traffic-only，镜像=${_mirror}）"
  log "  主槽    : 继续蓝绿语义（全部后台循环归属主槽）"
  log "  nginx   : ${DD_NGINX_UPSTREAM} 双行轮询（主行 + ${_port}）"
  log "  本地卷  : ${DD_GW_DATA_ROOT}/data-s、logs-s（独立于主槽）"
  log "  env     : ${_env_file}（身份面照抄主槽 + 覆盖 role/连接池/本地状态）"
  log "  回退    : bash $0 --stop-secondary（摘 nginx 行 → 停容器，主槽不受影响）"
  log "=========================================================="
}

# dd_start_secondary_drain_async <端口> <容器名> —— 把「等在途连接排空」转入**后台**。
# ★ 2026-12-22（提速轮）：原先排空等待是**串行阻塞**的 —— 摘掉 nginx 副节点行后
#   立刻同步等排空（实测 90s 上限，真实占满），而这段时间目标机**完全空闲**
#   （迁移腿 42s、起候选槽 11s 都还没开始）⇒ 白等一分钟。
#   ⇒ 改成：排空等待在后台跑，主流程**同时**做迁移腿与起槽，等要切流时才 join
#     （join 只等剩余预算）。⇒ 净省 ≈ min(排空时长, 迁移+起槽时长) ≈ 50s，
#     而**长连接仍不被硬切**（排空预算从后台启动那刻起算，语义不变）。
# ★ 排空预算语义不变：后台子进程内部仍走 dd_wait_old_slot_drained 的完整预算
#   （DD_OLD_SLOT_DRAIN_WAIT，默认 90s），join 不延长也不缩短它。
DD_SECONDARY_DRAIN_PID=""
DD_SECONDARY_DRAIN_LOG=""
dd_start_secondary_drain_async() {
  local _port="$1" _c="$2"
  DD_SECONDARY_DRAIN_LOG="$(mktemp "${TMPDIR:-/tmp}/dd-drain.XXXXXX" 2>/dev/null || printf '')"
  if [[ -z "$DD_SECONDARY_DRAIN_LOG" ]]; then
    log "副节点 ${_port} 排空等待**未能**转入后台（无临时文件）⇒ 退回同步等待"
    dd_wait_old_slot_drained "$_port"
    dd_stop_container "$_c" >/dev/null 2>&1
    return 0
  fi
  (
    dd_wait_old_slot_drained "$_port" >"$DD_SECONDARY_DRAIN_LOG" 2>&1
    printf 'drain-finished\n' >> "$DD_SECONDARY_DRAIN_LOG"
  ) &
  DD_SECONDARY_DRAIN_PID=$!
  log "副节点 ${_port} 排空等待已转入**后台**（并行做迁移/起槽）；容器在 join 时停"
}

# dd_secondary_drain_join —— 等后台排空结束，然后停副节点容器。
# ★ 幂等：没起过后台排空时直接返回（--stop-secondary 等同步路径不受影响）。
dd_secondary_drain_join() {
  [[ -n "${DD_SECONDARY_DRAIN_PID:-}" ]] || return 0
  local _pid="$DD_SECONDARY_DRAIN_PID" _c="$DD_SECONDARY_CONTAINER" _port="$DD_SECONDARY_PORT"
  if wait "$_pid"; then :; else warn "副节点排空等待子进程非 0 退出（按排空结束处理）"; fi
  DD_SECONDARY_DRAIN_PID=""
  if [[ -n "${DD_SECONDARY_DRAIN_LOG:-}" && -f "$DD_SECONDARY_DRAIN_LOG" ]]; then
    while IFS= read -r _l; do [[ -n "$_l" ]] && printf '%s\n' "$_l"; done < "$DD_SECONDARY_DRAIN_LOG"
  fi
  if dd_stop_container "$_c" >/dev/null 2>&1; then
    log "副节点已停：${_c}（容器保留，可 docker start 应急；常规重建走 --start-secondary）"
  else
    warn "副节点停止失败（${_c}）—— 仍占着 ${_port}，下次 --start-secondary 会先 rm -f"
  fi
  sleep 1
  if [[ "$(docker inspect --type container -f '{{.State.Running}}' "$_c" 2>/dev/null)" == "true" ]]; then
    warn "副节点容器仍在运行（排空中）—— 60s 预算内会退出；确认：docker inspect ${_c}"
  fi
}

# dd_stop_secondary —— 摘 nginx 行（先摘流）→ 停容器。主槽全程不受影响。
# ★ 2026-12-22：`defer` 参数 = 只做「摘行 + 注销 + 后台排空」，**不停容器**；
#   停容器由 dd_secondary_drain_join 在切流前完成（让排空与迁移/起槽并行）。
dd_stop_secondary() {
  local _conf="$DD_NGINX_CONF" _bak _c="$DD_SECONDARY_CONTAINER" _port="$DD_SECONDARY_PORT"
  if [[ -f "$_conf" ]] && [[ -f "$DD_UPSTREAM_PORT_HELPER" ]]; then
    _bak="${_conf}.bak-dd-secondary"
    local _sw_out
    if _sw_out="$(python3 "$DD_UPSTREAM_PORT_HELPER" \
                    --conf "$_conf" --upstream "$DD_NGINX_UPSTREAM" \
                    --remove-server "$_port" --backup "$_bak" 2>&1)"; then
      log "nginx upstream 已摘副节点行（判定=${_sw_out}）"
      if nginx -t >/dev/null 2>&1; then
        nginx -s reload >/dev/null 2>&1 \
          || warn "nginx reload 失败（配置已写，需人工 reload）—— 在途请求仍可能落到副节点"
      else
        cp -f "$_bak" "$_conf" 2>/dev/null || true
        warn "nginx -t 失败，已还原 ${_conf}—— 继续停容器（在途请求由主槽承接，副节点排空后退出）"
      fi
    else
      log "nginx 无副节点行可摘（判定=${_sw_out}）—— 继续停容器"
    fi
  else
    warn "nginx conf / 判定脚本不在场 ⇒ 跳过摘行，直接停容器"
  fi
  # goacos：注销副节点条目（按同 IP+端口反注册；失败只 warn）
  dd_deregister_goacos "$_port" || warn "goacos 副节点注销失败（端口 ${_port}）—— 消费方可能仍读到该端口"
  if dd_secondary_active; then
    # ★ 2026-12-22：nginx 行已摘 ⇒ 新流量不再来 ⇒ 先等在途连接自然结束再停，
    #   避免把副节点上的流式长连接硬切（主槽不受影响）。
    # ★ 2026-12-22（提速轮）：`defer` 模式把排空等待转入后台（与迁移/起槽并行），
    #   容器改由 dd_secondary_drain_join 在切流前停。
    if [[ "${1:-}" == "defer" ]]; then
      dd_start_secondary_drain_async "$_port" "$_c"
      return 0
    fi
    if { dd_wait_old_slot_drained "$_port"; dd_stop_container "$_c" >/dev/null 2>&1; }; then
      log "副节点已停：${_c}（容器保留，可 docker start 应急；常规重建走 --start-secondary）"
    else
      warn "副节点停止失败（${_c}）—— 仍占着 ${_port}，下次 --start-secondary 会先 rm -f"
    fi
  else
    log "副节点容器本就不在（${_c}）—— 幂等返回"
  fi
  # 在途排空提示：容器是 --time 60s 优雅停机；确认一下确实退干净
  sleep 1
  if [[ "$(docker inspect --type container -f '{{.State.Running}}' "$_c" 2>/dev/null)" == "true" ]]; then
    warn "副节点容器仍在运行（排空中）—— 60s 预算内会退出；确认：docker inspect ${_c}"
  fi
}

if [[ "$MODE" == "start-secondary" ]]; then
  # ★ 2026-11-27 真机修正（前置定义）：_dd_unq 的正式定义在 :2776（deploy
  #   主流程第一个读点之前）；bash 自上而下执行 ⇒ start-secondary 分派在这里
  #   （:2452 附近）就进 dd_start_secondary → env 派生 → _dd_unq 调用 ⇒
  #   正式定义还没被读到 ⇒ 真机 FATAL `_dd_unq: command not found`（deploy
  #   主流程不受影响：它流到 2776 之后才用）。这里就地前置定义**同一函数体**
  #   （身份门沙箱按 ^_dd_unq() { … ^} 提取 ⇒ 不挪正式定义位置，两处保持
  #   逐字一致，防漂移由 contract 门的两处对拍检查钉住）。
  # 行为门沙箱同款提取形态见 deploy-seamless-identity_env_test.sh。
  _dd_unq() {
    local v=$1 decoded i
    for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 \
             17 18 19 20 21 22 23 24 25 26 27 28 29 30 31 32; do
      case "$v" in
        *\\*) ;;
        *) break ;;
      esac
      local _probe=${v//\\$/} _bt _probe2
      printf -v _bt '\140'   # 反引号（八进制 140；不在源码里裸写反引号，防脚本自身被解析成替换。
                             # ★ %c 不能用：printf '%c' 96 取的是参数「96」的首字符 '9' —— 守卫首版实测漏判反引号形态）
      if [[ "$_probe" == *'$('* || "$_probe" == *'${'* || "$_probe" == *"$_bt"* ]]; then
        break
      fi
      _probe2=${_probe//\$\'/}
      if [[ "$_probe2" == *'$'* ]]; then
        break
      fi
      decoded=$(eval "printf '%s' ${v}" 2>/dev/null) || break
      (( ${#decoded} < ${#v} )) || break
      v=$decoded
    done
    printf '%s' "$v"
  }
  # 完成标记守卫：与 deploy 模式同一 fail-closed 语义 —— dd_start_secondary
  # 任何一步 die 都会以非 0 退出（不会把「副节点没起来」洗成成功）。
  dd_install_exit_guard
  dd_start_secondary
  DD_DEPLOY_COMPLETED=1
  exit 0
fi

if [[ "$MODE" == "stop-secondary" ]]; then
  dd_stop_secondary
  DD_DEPLOY_COMPLETED=1
  exit 0
fi

# =============================================================================
# 复用 / 新建
# =============================================================================
dd_require_211_live_primary
if [[ -n "$PG_FOUND" ]]; then
  log "复用已有 pg17+columnar 实例: $PG_FOUND"
  PG_CONTAINER="$PG_FOUND"
  PG_REUSED=1
  PG_USER="${LLM_GATEWAY_PG_USER:-$(docker exec "$PG_CONTAINER" printenv POSTGRES_USER 2>/dev/null || true)}"
  PG_USER="${PG_USER:-postgres}"
  PG_PASS="${LLM_GATEWAY_PG_PASSWORD:-}"
  if [[ -z "$PG_PASS" ]]; then
    PG_PASS="$(docker exec "$PG_CONTAINER" printenv POSTGRES_PASSWORD 2>/dev/null || true)"
  fi
  # 复用 Citus 系容器时超级用户是 acc_super 而非 POSTGRES_USER；为避免误用，
  # PG_USER 由后续 ensure_pg_database 内部用 postgres 走 DO 块建 role，与复用容器
  # 的实际超级用户解耦——这里只用于 DSN。
  [[ -z "$PG_PASS" ]] && PG_PASS="unused"
else
  create_pg_container
  PG_CONTAINER="$DD_PG_CONTAINER"
  PG_REUSED=0
  PG_PASS="${LLM_GATEWAY_PG_PASSWORD:-}"
  [[ -f "$DD_STATE_DIR/env/pg.secret" ]] && PG_PASS="$(cut -d= -f2- "$DD_STATE_DIR/env/pg.secret")"
fi

if [[ -n "$REDIS_FOUND" ]]; then
  log "复用已有 Redis 实例: $REDIS_FOUND"
  REDIS_CONTAINER="$REDIS_FOUND"
  REDIS_REUSED=1
else
  create_redis_container
  REDIS_CONTAINER="$DD_REDIS_CONTAINER"
  REDIS_REUSED=0
fi

ensure_pg_database "$PG_CONTAINER"

# ── Redis 库号分配（用户要求的"从 15 往前倒排"）────────────────────
if redis_cluster_enabled "$REDIS_CONTAINER"; then
  REDIS_DB=0
  warn "Redis $REDIS_CONTAINER 处于 cluster 模式，仅支持 db0，无法倒排隔离；固定 db0（可能与其它服务共用）"
else
  if [[ -n "$FORCE_REDIS_DB" ]]; then
    REDIS_DB="$FORCE_REDIS_DB"
    printf '%s\n' "$REDIS_DB" > "$CLAIM_FILE"
    log "按 --redis-db 强制指定库号 db$REDIS_DB"
  else
    REDIS_DB="$(allocate_redis_db "$REDIS_CONTAINER")"
  fi
fi

# URSM 专用 Redis db（与网关会话库隔离，避免 persist SCAN 扫会话键）。
# 允许调用方用 URSM_V2_REDIS_DB 覆盖；否则先复用 $ENV_FILE 里上次分配的库号
# （库空或只含网关自身键即视为自占）；都不成立才默认优先 14，跳过 REDIS_DB，找空库。
# 不复用时 URSM 写下的 ursm:* 键会让上次的库判「占用」，库号逐次下移直到 0～15
# 全被占、部署 die（211 实测 14→…→0）。
URSM_REDIS_DB="${URSM_V2_REDIS_DB:-}"
if [[ -z "$URSM_REDIS_DB" && -f "$ENV_FILE" ]]; then
  _prev_ursm="$(sed -nE 's/^(export )?URSM_V2_REDIS_DB=([0-9]+)$/\2/p' "$ENV_FILE" | tail -1)"
  if [[ "$_prev_ursm" =~ ^[0-9]+$ && "$_prev_ursm" != "$REDIS_DB" ]]; then
    if ! redis_db_in_use "$REDIS_CONTAINER" "$_prev_ursm" \
      || redis_db_has_gateway_keys "$REDIS_CONTAINER" "$_prev_ursm"; then
      URSM_REDIS_DB="$_prev_ursm"
      log "复用已分配的 URSM Redis 库号 db${URSM_REDIS_DB}（$ENV_FILE 持久化，避免重跑漂移）"
    fi
  fi
fi
if [[ -z "$URSM_REDIS_DB" ]]; then
  for _cand in 14 13 12 11 10 9 8 7 6 5 4 3 2 1 0; do
    if [[ "$_cand" == "$REDIS_DB" ]]; then
      continue
    fi
    if ! redis_db_in_use "$REDIS_CONTAINER" "$_cand"; then
      URSM_REDIS_DB="$_cand"
      break
    fi
  done
fi
[[ -n "$URSM_REDIS_DB" ]] || die "无法为 URSM 分配独立 Redis db（与会话库 db${REDIS_DB} 冲突且无空库）"
log "URSM 专用 Redis 库号 db${URSM_REDIS_DB}（会话库 db${REDIS_DB}）"

# =============================================================================
# 网络：把网关与复用的 PG/Redis 接到同一个网络，按容器名互访
# =============================================================================
docker network inspect "$DD_NETWORK" >/dev/null 2>&1 || docker network create "$DD_NETWORK" >/dev/null
for c in "$PG_CONTAINER" "$REDIS_CONTAINER"; do
  docker inspect -f '{{json .NetworkSettings.Networks}}' "$c" 2>/dev/null | grep -q "\"$DD_NETWORK\"" \
    || docker network connect "$DD_NETWORK" "$c" >/dev/null 2>&1 \
    || warn "把 $c 接入网络 $DD_NETWORK 失败（若已接入可忽略）"
done

# =============================================================================
# 构建网关镜像（仓库 Dockerfile；基础镜像默认 registry-<target>.itestu.cn）
# =============================================================================
# 内网机直连 docker.io 不通。权威基础镜像仓 = registry-<target>.itestu.cn
# （方案 42；211 ⇒ registry-211.itestu.cn，由薄外壳注入）：
#   builder = lang-base/kx-base-golang:1.27.4-alpine-amd64
#   runtime = lang-base/alpine:3.22-amd64
# 拉不到时回落 /opt/kaixuan/base-images 离线包（load + retag 到期望名）。
# ★ 默认值必须是**按 target 拼**的，不是写死某个主机名 —— 引擎主机无关。
DD_BASE_REGISTRY="${DD_BASE_REGISTRY:-registry-${DD_TARGET}.itestu.cn}"
DD_GO_BASE_IMAGE="${DD_GO_BASE_IMAGE:-${DD_BASE_REGISTRY}/lang-base/kx-base-golang:1.27.4-alpine-amd64}"
DD_RUNTIME_BASE_IMAGE="${DD_RUNTIME_BASE_IMAGE:-${DD_BASE_REGISTRY}/lang-base/alpine:3.22-amd64}"
DD_GO_BASE_OFFLINE="${DD_GO_BASE_OFFLINE:-kx-base/golang:1.27.4-alpine-amd64}"
DD_RUNTIME_BASE_OFFLINE="${DD_RUNTIME_BASE_OFFLINE:-alpine:3.22}"
DD_BASE_IMAGES_DIR="${DD_BASE_IMAGES_DIR:-/opt/kaixuan/base-images}"

# 确保单个基础镜像在本地：已有 → pull 权威仓 → 离线 tag 复用/装载后 retag。
dd_ensure_base_image() {
  local want="$1" offline="$2" tar_glob="$3" img
  if docker image inspect "$want" >/dev/null 2>&1; then
    log "基础镜像已在本地: $want"
    return 0
  fi
  log "拉取基础镜像: $want"
  if docker pull "$want" >/dev/null 2>&1; then
    log "已从 registry 拉取: $want"
    return 0
  fi
  warn "拉取失败，尝试离线回落 -> ${offline} / ${tar_glob}"
  if ! docker image inspect "$offline" >/dev/null 2>&1; then
    if [[ -x "$DD_BASE_IMAGES_DIR/load-base-images.sh" ]]; then
      bash "$DD_BASE_IMAGES_DIR/load-base-images.sh" load \
        || die "离线基础镜像装载失败: ${DD_BASE_IMAGES_DIR}"
    else
      # 最小回落：按 glob 直接 gunzip|load（load 脚本不在场时）
      local hit=""
      # shellcheck disable=SC2086
      for hit in $DD_BASE_IMAGES_DIR/$tar_glob; do
        [[ -f "$hit" ]] || continue
        log "docker load < $hit"
        gunzip -c "$hit" | docker load >/dev/null
        break
      done
    fi
  fi
  if docker image inspect "$offline" >/dev/null 2>&1; then
    docker tag "$offline" "$want"
    log "离线镜像已 retag: $offline → $want"
    return 0
  fi
  # load 后 RepoTags 可能与 offline 名不一致——扫本地找最接近的 golang/alpine
  if img="$(docker images --format '{{.Repository}}:{{.Tag}}' | grep -E "^(${offline}|${want})$" | head -1)"; then
    docker tag "$img" "$want"
    log "已对齐基础镜像标签: $img → $want"
    return 0
  fi
  die "基础镜像不可用: want=${want} offline=${offline} (${DD_BASE_REGISTRY} 与离线库都未命中; ${DD_TARGET} 不通 docker.io)"
}

dd_ensure_base_images() {
  dd_ensure_base_image "$DD_GO_BASE_IMAGE" "$DD_GO_BASE_OFFLINE" \
    'kx-base-golang-1.27.4-alpine-amd64.tar.gz'
  dd_ensure_base_image "$DD_RUNTIME_BASE_IMAGE" "$DD_RUNTIME_BASE_OFFLINE" \
    'alpine-3.22-amd64.tar.gz'
}

# ── 2026-12-21：本地预构建镜像路径（DD_PREBUILT_IMAGE_FILE 非空）──────────
# 部署机侧（DD_LOCAL_IMAGE_BUILD=1）本地 Docker 构建并上传归档；目标机侧只做：
#   校验归档 sha256 → docker load → 校验镜像 ID / 平台(linux/amd64) → tag 成
#   tag 成最终镜像标签 DD_GW_IMAGE。任一校验失败 fail-closed（拒绝起候选槽 ⇒ 旧槽继续服务）。
# 镜像参数（都由 --via 父进程计算并随 ssh 转发）：
#   DD_PREBUILT_IMAGE_FILE    目标机上的 .tar.gz 归档路径
#   DD_PREBUILT_IMAGE_SHA256  归档 sha256（上传完整性）
#   DD_PREBUILT_IMAGE_REF     归档内的镜像引用（如 llm-gateway-local:<sha>）
#   DD_PREBUILT_IMAGE_ID      期望镜像 ID（sha256:…；防同名 tag 串包/旧归档）
dd_load_prebuilt_image() {
  local f="${DD_PREBUILT_IMAGE_FILE:-}"
  local want_sha="${DD_PREBUILT_IMAGE_SHA256:-}"
  local ref="${DD_PREBUILT_IMAGE_REF:-}"
  local want_id="${DD_PREBUILT_IMAGE_ID:-}"
  local present="${DD_PREBUILT_IMAGE_PRESENT:-0}"
  local got_id got_plat
  [[ -n "$ref" && -n "$want_id" ]] \
    || die "预构建镜像参数不全（需要 DD_PREBUILT_IMAGE_REF/ID）⇒ 拒绝加载"
  if [[ "$present" == "1" ]]; then
    # ★ 2026-12-22：部署机判定「目标机已有同 ID 镜像」⇒ 跳过归档上传与 load，
    #   这里**仍然**复核 ID 与平台（fail-closed 不打折）。
    docker image inspect "$ref" >/dev/null 2>&1 \
      || die "部署机声明镜像已在场（DD_PREBUILT_IMAGE_PRESENT=1）但目标机找不到 ${ref} ⇒ 拒绝启动"
  else
    [[ -f "$f" ]] || die "预构建镜像归档不在场：${f}"
    [[ -n "$want_sha" ]] \
      || die "预构建镜像参数不全（需要 DD_PREBUILT_IMAGE_SHA256）⇒ 拒绝加载"
    local got_sha
    got_sha="$(sha256sum "$f" | awk '{print $1}')"
    [[ "$got_sha" == "$want_sha" ]] \
      || die "预构建镜像归档 sha256 不一致（got=${got_sha} want=${want_sha}）⇒ 拒绝加载"
    log "加载预构建镜像归档 ${f}（$(du -h "$f" | awk '{print $1}')）…"
    case "$f" in
      *.gz) gunzip -c "$f" | docker load || die "docker load 失败（${f}）" ;;
      *)    docker load -i "$f" || die "docker load 失败（${f}）" ;;
    esac
    docker image inspect "$ref" >/dev/null 2>&1 \
      || die "docker load 后找不到镜像 ${ref}（归档内引用名与预期不符？）"
  fi
  got_id="$(docker image inspect --format '{{.Id}}' "$ref")"
  [[ "$got_id" == "$want_id" ]] \
    || die "预构建镜像 ID 不一致（got=${got_id} want=${want_id}）⇒ 拒绝启动（串包/旧归档？）"
  got_plat="$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref")"
  [[ "$got_plat" == "linux/amd64" ]] \
    || die "预构建镜像平台不是 linux/amd64（实得 ${got_plat}）⇒ 拒绝启动"
  docker tag "$ref" "$DD_GW_IMAGE" || die "预构建镜像 tag 失败：${ref} → ${DD_GW_IMAGE}"
  [[ "$present" == "1" ]] || rm -f "$f" 2>/dev/null || true
  if [[ "$present" == "1" ]]; then
    log "预构建镜像已在目标机（跳过上传与 load）：${ref} → ${DD_GW_IMAGE}（id=${got_id:0:19}…, platform=${got_plat}）"
  else
    log "预构建镜像已加载并校验：${ref} → ${DD_GW_IMAGE}（id=${got_id:0:19}…, platform=${got_plat}）"
  fi
}

if [[ -n "${DD_PREBUILT_IMAGE_FILE:-}" || "${DD_PREBUILT_IMAGE_PRESENT:-0}" == "1" ]]; then
  dd_load_prebuilt_image
else
if [[ ! -f "$DD_REPO_ROOT/Dockerfile" ]]; then
  die "未找到 Dockerfile：$DD_REPO_ROOT/Dockerfile（请用 --via 同步仓库或手动放置）"
fi
dd_ensure_base_images
# ── 2026-12-18 P0-2：镜像构建必须带 storage build tags ───────────────────
#   根 Dockerfile 的 ARG BUILD_TAGS 默认 storage_s3,storage_oss（与
#   deploy-seamless.sh / deploy-test-gate.sh 同款）；本引擎把
#   LLM_GATEWAY_BUILD_TAGS 透传成 --build-arg。不带 tag 的镜像里 S3/OSS 是
#   stub ⇒ 显式 LLM_GATEWAY_STORAGE_TYPE=s3|minio 时网关 fail-fast 起不来。
#   空串是显式逃生舱（不带 -tags）；字符集守卫拒绝非法值进入 docker build。
DD_BUILD_TAGS="${LLM_GATEWAY_BUILD_TAGS-storage_s3,storage_oss}"
if [[ -n "$DD_BUILD_TAGS" && ! "$DD_BUILD_TAGS" =~ ^[A-Za-z0-9_,-]+$ ]]; then
  die "LLM_GATEWAY_BUILD_TAGS 含非法字符（只允许字母数字/下划线/逗号/连字符）: ${DD_BUILD_TAGS}"
fi
log "构建网关镜像 ${DD_GW_IMAGE} (builder=${DD_GO_BASE_IMAGE} runtime=${DD_RUNTIME_BASE_IMAGE} tags=${DD_BUILD_TAGS:-<none>}) ..."
build_gateway_image() {
  local net_flag="${1:-}"
  (
    cd "$DD_REPO_ROOT"
    # shellcheck disable=SC2086
    docker build $net_flag \
      --build-arg "BASE_REGISTRY=${DD_BASE_REGISTRY}" \
      --build-arg "GO_BASE_IMAGE=${DD_GO_BASE_IMAGE}" \
      --build-arg "RUNTIME_BASE_IMAGE=${DD_RUNTIME_BASE_IMAGE}" \
      --build-arg "BUILD_TAGS=${DD_BUILD_TAGS}" \
      -t "$DD_GW_IMAGE" -f Dockerfile .
  )
}
if ! build_gateway_image; then
  # 内网/NAT 下 docker build 默认桥接网络常常拉不动 go module；
  # 换宿主网络重试一次是这类环境的标准解法（基础镜像已在本地，host 网主要
  # 救 GOPROXY）。
  warn "首次构建失败，用 --network=host 重试一次（内网/NAT 常见原因）"
  build_gateway_image "--network=host" || die "网关镜像构建失败（两种网络模式都试过了）"
fi
fi

# 构建成功后把应用镜像推入 registry-<target>（经 loopback 写路径），便于审计与
# 他机拉取。失败只 warn——部署继续用本机刚 build 的 tag。
dd_publish_app_image() {
  local sha="${DD_BUILD_SHA:-latest}" local_reg="127.0.0.1:5000"
  local repo="app-images/llm-gateway-go" tag="${DD_TARGET}-${sha}"
  local push_ref="${local_reg}/${repo}:${tag}"
  local public_ref="${DD_BASE_REGISTRY}/${repo}:${tag}"
  [[ "${DD_PUBLISH_IMAGE:-1}" == "1" ]] || { log "跳过镜像推送（DD_PUBLISH_IMAGE≠1）"; return 0; }
  command -v docker >/dev/null 2>&1 || return 0
  # 仅本机 registry 写路径；公网域名对写有闸门。凭据来自已 login 的 docker config。
  if ! docker image inspect "$DD_GW_IMAGE" >/dev/null 2>&1; then
    warn "应用镜像 $DD_GW_IMAGE 不在本地，跳过推送"
    return 0
  fi
  if ! curl -fsS --connect-timeout 2 "http://${local_reg}/v2/" >/dev/null 2>&1 \
     && ! curl -fsS --connect-timeout 2 -o /dev/null -w '' "http://${local_reg}/v2/" >/dev/null 2>&1; then
    # registry:2 未认证时 /v2/ 返 401 也算在线
    local code
    code="$(curl -s -o /dev/null -w '%{http_code}' --connect-timeout 2 "http://${local_reg}/v2/" || echo 000)"
    [[ "$code" == "401" || "$code" == "200" ]] || {
      warn "本机 registry ${local_reg} 不可达 (code=${code}), 跳过推送 ${public_ref}"
      return 0
    }
  fi
  docker tag "$DD_GW_IMAGE" "$push_ref" || { warn "tag $push_ref 失败"; return 0; }
  if docker push "$push_ref" >/dev/null 2>&1; then
    docker tag "$DD_GW_IMAGE" "$public_ref" >/dev/null 2>&1 || true
    log "应用镜像已推送: ${public_ref}（via ${push_ref}）"
  else
    warn "应用镜像推送失败（可能缺 itestu-rw 登录 127.0.0.1:5000）；本机 tag 仍可用于部署"
  fi
}
dd_publish_app_image

# =============================================================================
# 启动网关容器
# =============================================================================
SECRET_KEY="${LLM_GATEWAY_SECRET_KEY:-}"
if [[ -z "$SECRET_KEY" ]]; then
  # ⚠ SECRET_KEY 决定 api_keys.key_hash 的 HMAC（domains/authentication/
  # verifier.go）。**换了库就得换对SECRET**：2026-10-14 实测，211 库为
  # mac mini 血统（生产 SECRET_KEY）时，用本机旧值/随机值 → 全部 key
  # invalid_key。持久文件 env/gateway.secret 是「这个库对应的秘钥」，
  # 与 DB 血统绑定，不要在换库时沿用旧值。
  if [[ -f "$DD_STATE_DIR/env/gateway.secret" ]]; then
    SECRET_KEY="$(cut -d= -f2- "$DD_STATE_DIR/env/gateway.secret")"
  else
    SECRET_KEY="$(head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=')"
    printf 'LLM_GATEWAY_SECRET_KEY=%s\n' "$SECRET_KEY" > "$DD_STATE_DIR/env/gateway.secret"
    chmod 600 "$DD_STATE_DIR/env/gateway.secret"
  fi
fi

CORS_ORIGINS="${LLM_GATEWAY_CORS_ORIGINS:-*}"

# 凭据密文解密密钥（r1024 部署轮补）：211 的库是生产数据副本，credentials
# 密文按生产 keyring（kid=legacy）加密；不注入 CREDENTIAL_ENCRYPTION_KEY 时
# 网关回落到 SECRET_KEY 派生钥，解不开信封（node_probe "cannot decrypt:
# unknown format" + 路由全灭 key_decrypt_failed）。与 SECRET_KEY 同款持久化：
# 环境变量优先，其次 gateway.credkey 文件；不自动生成（错钥只会静默全灭）。
CRED_ENC_KEY="${LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY:-}"
if [[ -z "$CRED_ENC_KEY" && -f "$DD_STATE_DIR/env/gateway.credkey" ]]; then
  CRED_ENC_KEY="$(cut -d= -f2- "$DD_STATE_DIR/env/gateway.credkey")"
fi
if [[ -n "$CRED_ENC_KEY" ]]; then
  printf 'LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=%s\n' "$CRED_ENC_KEY" > "$DD_STATE_DIR/env/gateway.credkey"
  chmod 600 "$DD_STATE_DIR/env/gateway.credkey"
fi

# 生产模式（LLM_GATEWAY_ENV=production）的启动门：config.ValidateAuthSecrets 缺任
# 一项即 panic。环境变量优先，其次 env/<文件> 持久值，都没有才首次生成——重跑
# 不轮换。静态 API key 不得用 sk- 前缀（auth_mw 把 sk-* 委托给库校验，静态比对
# 永远走不到）；admin token 按 rule 20 §3 带 ops_ 前缀。
dd_auth_secret() {
  local name="$1" file="$DD_STATE_DIR/env/$2" prefix="$3" val="${!1:-}"
  if [[ -z "$val" && -f "$file" ]]; then
    val="$(cut -d= -f2- "$file")"
  fi
  if [[ -z "$val" ]]; then
    val="${prefix}$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  fi
  printf '%s=%s\n' "$name" "$val" > "$file"
  chmod 600 "$file"
  printf '%s' "$val"
}
GW_STATIC_API_KEY="$(dd_auth_secret LLM_GATEWAY_API_KEY gateway.apikey "gw${DD_TARGET}_")"
GW_ADMIN_API_KEY="$(dd_auth_secret LLM_GATEWAY_ADMIN_API_KEY gateway.adminkey ops_)"
GW_CURSOR_HMAC="$(dd_auth_secret CURSOR_HMAC_SECRET gateway.cursorhmac '')"
[[ -n "$GW_STATIC_API_KEY" && -n "$GW_ADMIN_API_KEY" && ${#GW_CURSOR_HMAC} -ge 32 ]] \
  || die "鉴权密钥生成/读取失败（production 模式启动门会拒启）：检查 $DD_STATE_DIR/env/ 写权限"

# 组装网关要用的连接串（走 docker 网络内的容器名）
# 密码必须 URL-encode（`@` / `:` / `/` 会拆断 DSN；`unused` 表示 trust 模式可不带）
url_encode() { printf '%s' "$1" | python3 -c "import sys, urllib.parse; print(urllib.parse.quote(sys.stdin.read(), safe=''))" 2>/dev/null || printf '%s' "$1"; }
PG_PASS_ENC="$(url_encode "$PG_PASS")"
REDIS_PASS_ENC="$(url_encode "${REDIS_PASSWORD:-}")"
# PG_USER 也得编码（acc-pg17 实际是 acc_super，正常无特殊字符，但保持一致）
PG_USER_ENC="$(url_encode "$PG_USER")"
# ⚠ 2026-10-13 真机第六轮翻车：网关 config.Redis 只认 ADDR/DB/PASSWORD 三段，
# 不认 LLM_GATEWAY_REDIS_URL（v2 旧版协议已废弃）。按 config.RedisAddr / RedisDB /
# RedisPassword 三个独立变量注入。env 文件里仍保留 LLM_GATEWAY_REDIS_URL 仅作
# 运维查看用。
REDIS_ADDR="${REDIS_CONTAINER}:6379"
if [[ -n "${REDIS_PASSWORD:-}" ]]; then
  REDIS_URL="redis://:${REDIS_PASS_ENC}@${REDIS_ADDR}/${REDIS_DB}"
else
  REDIS_URL="redis://${REDIS_ADDR}/${REDIS_DB}"
fi
DB_URL="postgres://${PG_USER_ENC}:${PG_PASS_ENC}@${PG_CONTAINER}:5432/${DD_PG_DB}?sslmode=disable"

# 这个 env 文件是「shell 可 source」的**持久记录**（供运维查、同步脚本读），
# 不是给 docker --env-file 用的：
#   · docker 的 env-file 解析器不剥 `export` 前缀 —— 一行
#     `export FOO=bar` 会被当成 key 叫 "export FOO" 的变量，全部设不进去；
#   · 也不认 %q 的 shell 转义（\?、空格转义等），会把值改写坏。
# 所以容器一律走 -e argv（引号由 bash 负责，不经任何二次解析）。
# ── ENV-DECODE-HELPERS：env 读点共用的 %q 定点解码（第 50 增量 F-10）────────
# 写侧 GATEWAY-ENV-WRITE 统一 `printf %q`，读侧统一 `_dd_unq` ＋ 剥残余引号。
# 首版只给 3 个身份键接了解码；同族其余 13 个键仍是「写 %q 读不解码」⇒
# 首轮部署就注入损坏值、此后逐层累积（审计 C4 实测 4 轮部署 31→142 字符）。
# 本函数必须定义在**第一个读点**（HARD_BLOCK）之前 —— bash 函数先定义后调用。
# 行为门（deploy-seamless-identity_env_test.sh / -asm_env_test.sh）的沙箱
# 按 `^_dd_unq() {` … `^}` 单独提取本函数。
_dd_unq() {
  # _dd_unq VALUE — strip ALL accumulated printf-%q layers (2026-11-07 存量修复).
  # 停止条件（缺一不可，防过度解码把裸值打碎——裸值含空格时再 eval 会被分词截断）：
  #   1. 值里已无反斜杠（真值 = 运营配置的 issuer 列表，不含反斜杠）；
  #   2. eval 失败（不是合法 %q 形态）；
  #   3. 解码结果没有变短（说明当前层不是 %q 转义，是原始内容）。
  # ★ 有损边界（第 50 增量 C1b 登记）：本函数**无法区分**「一层 %q 转义」与
  #   「真值里本就含反斜杠」——真值 `C:\Users\test` 会被打到 `C:Userstest`、
  #   真值 `\` 会变空串。当前值域（URL/密钥/issuer 列表）不含反斜杠 ⇒ 实务
  #   可接受；未来若有含反斜杠的合法值，必须走别的通道（不能进 env 文件）。
  local v=$1 decoded i
  for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 \
           17 18 19 20 21 22 23 24 25 26 27 28 29 30 31 32; do
    case "$v" in
      # ★ 模式里 `\*` = 字面星号；字面**单反斜杠**必须写 `\\`（quoted '\\'* 会变成
      #   「两个字面反斜杠」，单层 %q 形态（has\ space）一个反斜杠就漏匹配）。
      *\\*) ;;
      *) break ;;
    esac
    # ★ 危险形态守卫（第 50 增量 F-11）：eval 是命令执行器。合法 %q 层里
    #   `$`/反引号必带前导反斜杠 ⇒ 剥掉全部 `\$` 对之后，剩下任何未转义的
    #   `$(`、`${`、反引号、或非 `$'` 形态的 `$`，都说明这不是合法 %q 层
    #   （混合形态 `a\b$(touch …)` 会让 eval 当场执行命令替换——第 50 增量
    #   审计 C1 在沙箱实测 touch 落地）⇒ 按停止条件 2 原样返回，**绝不 eval**。
    #   （`$'…'` 是 ANSI-C 引用形：eval 只做 \n\xNN 转义、不做展开，放行——
    #   多行/tab 值的合法 %q 层就是这个形态。）
    local _probe=${v//\\$/} _bt _probe2
    printf -v _bt '\140'   # 反引号（八进制 140；不在源码里裸写反引号，防脚本自身被解析成替换。
                           # ★ %c 不能用：printf '%c' 96 取的是参数「96」的首字符 '9' —— 守卫首版实测漏判反引号形态）
    if [[ "$_probe" == *'$('* || "$_probe" == *'${'* || "$_probe" == *"$_bt"* ]]; then
      break
    fi
    _probe2=${_probe//\$\'/}
    if [[ "$_probe2" == *'$'* ]]; then
      break
    fi
    decoded=$(eval "printf '%s' ${v}" 2>/dev/null) || break
    (( ${#decoded} < ${#v} )) || break
    v=$decoded
  done
  printf '%s' "$v"
}
# ── 硬阻断清单（r1037，2026-10-20）─────────────────────────────────────
# 「哪些规则允许终止回合」由 LLM_GATEWAY_HARD_BLOCK_RULES 决定（scope:rule
# 列表，如 egress:builtin.egress_sink）。出厂默认只有 input 允许硬阻断，
# egress/output 一律不终止回合。
#
# 取值优先级：部署机环境变量 > env 文件里上次落下的值（运维手工改过的那份，
# 跨部署保留） > 不设（用网关内置默认）。
#
# ⚠ env 文件每次部署都被重写 ⇒ 只在部署机 export 一次的话，下一次部署就没了。
#   运维要长期改，就改 env 文件里的这一行（引擎会保留它）。
# Keep the previous explicit setting when a later deployment omits the switch.
if [[ -z "${OMNIFREE_ENABLED:-}" && -f "$ENV_FILE" ]]; then
  OMNIFREE_ENABLED="$(sed -nE 's/^(export )?OMNIFREE_ENABLED=(true|false)$/\2/p' "$ENV_FILE" | tail -1)"
fi
case "${OMNIFREE_ENABLED:-}" in true|false|'') ;; *) die "OMNIFREE_ENABLED requires true or false" ;; esac
HARD_BLOCK_RULES="${LLM_GATEWAY_HARD_BLOCK_RULES:-}"
if [[ -z "$HARD_BLOCK_RULES" && -f "$ENV_FILE" ]]; then
  HARD_BLOCK_RULES="$(sed -nE 's/^(export )?LLM_GATEWAY_HARD_BLOCK_RULES=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  # ★ 第 50 增量 F-10：写侧 %q ⇒ 读侧统一先定点解码再剥引号（下同）。
  HARD_BLOCK_RULES="$(_dd_unq "$HARD_BLOCK_RULES")"
  # 去掉 shell 引号形态（bash %q 对空串会写成 ''，对含空格的值会加反斜杠）。
  HARD_BLOCK_RULES="${HARD_BLOCK_RULES%\'}"; HARD_BLOCK_RULES="${HARD_BLOCK_RULES#\'}"
  HARD_BLOCK_RULES="${HARD_BLOCK_RULES%\"}"; HARD_BLOCK_RULES="${HARD_BLOCK_RULES#\"}"
fi
# 格式体检：只接受 scope:rule 列表的字符集。非法值**不注入**——让网关用
# 它的内置默认（且网关那边会报 error 并保持默认），而不是把垃圾塞进容器。
if [[ -n "$HARD_BLOCK_RULES" && ! "$HARD_BLOCK_RULES" =~ ^[A-Za-z0-9:_.*,-]+$ ]]; then
  log "硬阻断清单值含非法字符，忽略并用网关内置默认: ${HARD_BLOCK_RULES}"
  HARD_BLOCK_RULES=""
fi

# ── 可信代理网段（2026-10-29 客户端识别轮）────────────────────────────
# 网关 origin_mw 只对**白名单网段的直连 peer**信任 X-Real-IP / X-Forwarded-For；
# 默认只有 loopback ⇒ 容器部署里 peer 恒是 docker 网桥 IP（211 实测 24h
# 全部落 172.21.0.1/127.0.0.1），真实客户端 IP 被吞。配置成 docker 网段后
# XFF 链恢复（上游 nginx 已把 proxy_protocol 真实 IP 放进 X-Real-IP）。
#
# 取值优先级与全文件同款：部署机环境变量 > env 文件里上次落下的值（运维
# 手工改过的那份，跨部署保留） > 不设（网关回落 loopback-only 默认）。
# ⚠ env 文件每次部署都被重写 ⇒ 要长期生效就改 env 文件里的这一行。
TRUSTED_PROXY_CIDRS="${LLM_GATEWAY_TRUSTED_PROXY_CIDRS:-}"
if [[ -z "$TRUSTED_PROXY_CIDRS" && -f "$ENV_FILE" ]]; then
  TRUSTED_PROXY_CIDRS="$(sed -nE 's/^(export )?LLM_GATEWAY_TRUSTED_PROXY_CIDRS=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  TRUSTED_PROXY_CIDRS="$(_dd_unq "$TRUSTED_PROXY_CIDRS")"
  TRUSTED_PROXY_CIDRS="${TRUSTED_PROXY_CIDRS%\'}"; TRUSTED_PROXY_CIDRS="${TRUSTED_PROXY_CIDRS#\'}"
  TRUSTED_PROXY_CIDRS="${TRUSTED_PROXY_CIDRS%\"}"; TRUSTED_PROXY_CIDRS="${TRUSTED_PROXY_CIDRS#\"}"
fi
# 格式体检：只接受 CIDR 逗号列表字符集。非法值不注入（网关回落内置默认）。
if [[ -n "$TRUSTED_PROXY_CIDRS" && ! "$TRUSTED_PROXY_CIDRS" =~ ^[0-9a-fA-F:.,/]+$ ]]; then
  log "可信代理网段值含非法字符，忽略: ${TRUSTED_PROXY_CIDRS}"
  TRUSTED_PROXY_CIDRS=""
fi

# MCP 网关的可信代理网段（2026-12-26 第九轮批判式审计轮 R9-4）。
#
# ★ 为什么要**单独**一个 env ★：MCP 网关（`/mcp` 与 `/mcp/control`）**不在**
#   主链的中间件链内（`cmd/gateway/main.go` 的 `registerMCPGateway` 把 handler
#   挂到**另一个** mux ⇒ 中间件链只包 `publicSurface`）
#   ⇒ ⇒ `ctx` 里**没有** `origin.client_ip`
#   ⇒ ⇒ MCP 网关**自带**判定（`mcp.ClientIP`）
#   ⇒ ⇒ 它需要**自己**的可信代理网段，不能借主网关那个。
#
# ★ 口径与主网关**同款** ★：部署机环境变量 > env 文件里上次落下的值
#   （运维手工改过的那份，跨部署保留） > 不设（**不信 XFF** ⇒ fail-closed）。
#
# ★ 不设的后果（★ 必须说清 ★）：MCP 引导面（`POST /mcp/control/keys/apply`
#   在 `MCP_GATEWAY_BOOTSTRAP_ENABLED=true` 时**不要任何令牌**）的每 IP 限流
#   ⇒ 计数全部落到**直接对端**（生产即 nginx 的 IP）
#   ⇒ ⇒ 「一个人输错会锁住所有人」⇒ ⇒ **必须**把 nginx 来源网段配进来。
MCP_TRUSTED_PROXY_CIDRS="${MCP_GATEWAY_TRUSTED_PROXY_CIDRS:-}"
if [[ -z "$MCP_TRUSTED_PROXY_CIDRS" && -f "$ENV_FILE" ]]; then
  MCP_TRUSTED_PROXY_CIDRS="$(sed -nE 's/^(export )?MCP_GATEWAY_TRUSTED_PROXY_CIDRS=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  MCP_TRUSTED_PROXY_CIDRS="$(_dd_unq "$MCP_TRUSTED_PROXY_CIDRS")"
  MCP_TRUSTED_PROXY_CIDRS="${MCP_TRUSTED_PROXY_CIDRS%\'}"; MCP_TRUSTED_PROXY_CIDRS="${MCP_TRUSTED_PROXY_CIDRS#\'}"
  MCP_TRUSTED_PROXY_CIDRS="${MCP_TRUSTED_PROXY_CIDRS%\"}"; MCP_TRUSTED_PROXY_CIDRS="${MCP_TRUSTED_PROXY_CIDRS#\"}"
fi
# 格式体检：同主网关口径（只接受 CIDR 逗号列表字符集）。
if [[ -n "$MCP_TRUSTED_PROXY_CIDRS" && ! "$MCP_TRUSTED_PROXY_CIDRS" =~ ^[0-9a-fA-F:.,/]+$ ]]; then
  log "MCP 可信代理网段值含非法字符，忽略: ${MCP_TRUSTED_PROXY_CIDRS}"
  MCP_TRUSTED_PROXY_CIDRS=""
fi

# ── INFRAPROXY-ENV-BLOCK:BEGIN ──
# Infrastructure Proxy（基础设施查询代理，2026-12-29）：把 gateway API Key
# 换签成 memora JWT 并代理 /api/v1/infrastructure/* 查询。
# 启用条件（internal/infraproxy/config.go）：INFRASTRUCTURE_PROXY_ENABLED=true
# 且 MEMORA_URL 非空；缺一即不启用。
#
# ★ env 文件每次部署都被整文件重写（GATEWAY-ENV-WRITE 块）⇒ 10:41 手工写进
#   gateway.env 的两键在 11:25 部署时被抹掉（实测）⇒ 必须读回＋写回＋注入。
# 取值优先级同库内其他键：部署机环境变量 > env 文件里上次落下的值 > 不设（关）。
INFRASTRUCTURE_PROXY_ENABLED="${INFRASTRUCTURE_PROXY_ENABLED:-}"
if [[ -z "$INFRASTRUCTURE_PROXY_ENABLED" && -f "$ENV_FILE" ]]; then
  INFRASTRUCTURE_PROXY_ENABLED="$(sed -nE 's/^(export )?INFRASTRUCTURE_PROXY_ENABLED=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  INFRASTRUCTURE_PROXY_ENABLED="$(_dd_unq "$INFRASTRUCTURE_PROXY_ENABLED")"
  INFRASTRUCTURE_PROXY_ENABLED="${INFRASTRUCTURE_PROXY_ENABLED%\'}"; INFRASTRUCTURE_PROXY_ENABLED="${INFRASTRUCTURE_PROXY_ENABLED#\'}"
  INFRASTRUCTURE_PROXY_ENABLED="${INFRASTRUCTURE_PROXY_ENABLED%\"}"; INFRASTRUCTURE_PROXY_ENABLED="${INFRASTRUCTURE_PROXY_ENABLED#\"}"
fi
# 格式体检：只接受 true/false；非法值忽略（=关，回落内置默认 false）。
if [[ -n "$INFRASTRUCTURE_PROXY_ENABLED" && ! "$INFRASTRUCTURE_PROXY_ENABLED" =~ ^(true|false)$ ]]; then
  log "INFRASTRUCTURE_PROXY_ENABLED 值非法，忽略: ${INFRASTRUCTURE_PROXY_ENABLED}"
  INFRASTRUCTURE_PROXY_ENABLED=""
fi
MEMORA_URL="${MEMORA_URL:-}"
if [[ -z "$MEMORA_URL" && -f "$ENV_FILE" ]]; then
  MEMORA_URL="$(sed -nE 's/^(export )?MEMORA_URL=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  MEMORA_URL="$(_dd_unq "$MEMORA_URL")"
  MEMORA_URL="${MEMORA_URL%\'}"; MEMORA_URL="${MEMORA_URL#\'}"
  MEMORA_URL="${MEMORA_URL%\"}"; MEMORA_URL="${MEMORA_URL#\"}"
fi
# 格式体检：只接受 http(s):// 起头且字符集受限的 URL；非法值忽略。
# ★ 正则必须放变量里再 =~：方括号里的 `&` 直接写在 [[ =~ ]] 里会被 bash 当运算符 → 语法错。
_infraproxy_url_re='^https?://[A-Za-z0-9._:%~/?&=+-]+$'
if [[ -n "$MEMORA_URL" && ! "$MEMORA_URL" =~ $_infraproxy_url_re ]]; then
  log "MEMORA_URL 格式非法，忽略（基础设施查询代理不会启用）"
  MEMORA_URL=""
fi
# ── INFRAPROXY-ENV-BLOCK:END ──

# ── 探测物理隔离车道（2026-11-02）────────────────────────────────────
# 取值优先级同 HARD_BLOCK：部署机环境变量 > gateway.env 上次值 > 不设（关）。
PROBE_LANE_PHYSICAL="${LLM_GATEWAY_PROBE_LANE_PHYSICAL:-}"
if [[ -z "$PROBE_LANE_PHYSICAL" && -f "$ENV_FILE" ]]; then
  PROBE_LANE_PHYSICAL="$(sed -nE 's/^(export )?LLM_GATEWAY_PROBE_LANE_PHYSICAL=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  PROBE_LANE_PHYSICAL="$(_dd_unq "$PROBE_LANE_PHYSICAL")"
  PROBE_LANE_PHYSICAL="${PROBE_LANE_PHYSICAL%\'}"; PROBE_LANE_PHYSICAL="${PROBE_LANE_PHYSICAL#\'}"
  PROBE_LANE_PHYSICAL="${PROBE_LANE_PHYSICAL%\"}"; PROBE_LANE_PHYSICAL="${PROBE_LANE_PHYSICAL#\"}"
fi
LLM_GATEWAY_PROBE_LANE_PHYSICAL="$PROBE_LANE_PHYSICAL"

# ── 大请求入口并发槽（2026-11-14 审计轮 sizing）────────────────────────
# 生成面 LargeIngress 槽位上限：槽按请求全生命周期持有（长流式也占位），
# 默认 4 会让第 5 个并发请求吃 429 ingress_capacity_exceeded（2026-11-11
# mock 压测轮登记的旋钮；2026-11-14 取证 4h 63 笔 429 且含公网真实用户）。
# 取值优先级同 HARD_BLOCK：部署机环境变量 > gateway.env 上次值 > 不设（网关默认 4）。
# 格式体检：只接受正整数。非法值不注入——让网关用内置默认 4。
INGRESS_MAX_CONCURRENT="${LLM_GATEWAY_INGRESS_MAX_CONCURRENT:-}"
if [[ -z "$INGRESS_MAX_CONCURRENT" && -f "$ENV_FILE" ]]; then
  INGRESS_MAX_CONCURRENT="$(sed -nE 's/^(export )?LLM_GATEWAY_INGRESS_MAX_CONCURRENT=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  INGRESS_MAX_CONCURRENT="${INGRESS_MAX_CONCURRENT%\'}"; INGRESS_MAX_CONCURRENT="${INGRESS_MAX_CONCURRENT#\'}"
  INGRESS_MAX_CONCURRENT="${INGRESS_MAX_CONCURRENT%\"}"; INGRESS_MAX_CONCURRENT="${INGRESS_MAX_CONCURRENT#\"}"
fi
if [[ -n "$INGRESS_MAX_CONCURRENT" && ! "$INGRESS_MAX_CONCURRENT" =~ ^[1-9][0-9]*$ ]]; then
  log "LLM_GATEWAY_INGRESS_MAX_CONCURRENT 含非法字符（须正整数），忽略并用网关内置默认 4: ${INGRESS_MAX_CONCURRENT}"
  INGRESS_MAX_CONCURRENT=""
fi
LLM_GATEWAY_INGRESS_MAX_CONCURRENT="$INGRESS_MAX_CONCURRENT"

# ── 网关 → ASM 事件投递开关（2026-10-21）──────────────────────────────
# 网关把 outbox 事件投给 ai-session-manager，需要**两个开关同时非空**：
#   ASM_INTERNAL_ENDPOINT                    —— ASM 的 /internal/v1/events 地址
#   AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET  —— 双方共用的 HMAC 密钥
# 网关侧是双开关 opt-in（cmd/gateway/main.go：两个都齐才起 outbox dispatcher
# 与 outbox writer，否则**一条事件都不投**）；ASM 侧用同一个密钥校验签名。
# 只配一个 = 仍然不投 ⇒ 两个要么都配要么都不配。
#
# 取值优先级：部署机环境变量 > env 文件里上次落下的值（运维手工改过的那份，
# 跨部署保留） > 不设（不投事件）。
# ⚠ env 文件每次部署都被重写 ⇒ 只在部署机 export 一次的话，下一次部署就没了
#   ⇒ 运维要长期开，就改 env 文件里的这两行（引擎会保留它们）。
#
# ── ASM-ENV-BLOCK:BEGIN ──
# 单独成函数是为了能被判据门**真实执行**（scripts/deploy-seamless-asm_env_test.sh
# 按哨兵抽取本函数在沙箱里跑 ⇒ 测的是真代码，不是复制一份的假实现）。
dd_asm_event_env() {
  local env_file="${1:-$ENV_FILE}"
  ASM_INTERNAL_ENDPOINT="${ASM_INTERNAL_ENDPOINT:-}"
  ASM_EVENT_SECRET="${AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET:-}"
  # 2026-10-27 多模态标准接口轮：/v1/summarize 的 asm 在线优先委托。
  # 取值优先级与全文件同款：部署机环境变量 > env 文件里上次落下的值 > 不设。
  LLM_GATEWAY_ASM_BASE_URL="${LLM_GATEWAY_ASM_BASE_URL:-}"
  LLM_GATEWAY_ASM_PLUGIN_ID="${LLM_GATEWAY_ASM_PLUGIN_ID:-}"
  # memora prewarm 灰度（P1-2③，2026-11-27）。
  AI_SESSION_MANAGER_URL="${AI_SESSION_MANAGER_URL:-}"
  ASM_PLUGIN_CONTEXT_TOKEN="${ASM_PLUGIN_CONTEXT_TOKEN:-}"
  if [[ -f "$env_file" ]]; then
    if [[ -z "$ASM_INTERNAL_ENDPOINT" ]]; then
      ASM_INTERNAL_ENDPOINT="$(sed -nE 's/^(export )?ASM_INTERNAL_ENDPOINT=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$ASM_EVENT_SECRET" ]]; then
      ASM_EVENT_SECRET="$(sed -nE 's/^(export )?AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLM_GATEWAY_ASM_BASE_URL" ]]; then
      LLM_GATEWAY_ASM_BASE_URL="$(sed -nE 's/^(export )?LLM_GATEWAY_ASM_BASE_URL=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLM_GATEWAY_ASM_PLUGIN_ID" ]]; then
      LLM_GATEWAY_ASM_PLUGIN_ID="$(sed -nE 's/^(export )?LLM_GATEWAY_ASM_PLUGIN_ID=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    # memora prewarm 灰度（P1-2③，2026-11-27）：跨部署保留两键。
    #   AI_SESSION_MANAGER_URL = prewarm 客户端的 ASM 根地址（缺省回落
    #   LLM_GATEWAY_ASM_BASE_URL —— 同一个 ASM，两个消费面共享一个配置）。
    #   ASM_PLUGIN_CONTEXT_TOKEN = Bearer 兜底（真认证走 X-Gateway-Context-*）。
    if [[ -z "$AI_SESSION_MANAGER_URL" ]]; then
      AI_SESSION_MANAGER_URL="$(sed -nE 's/^(export )?AI_SESSION_MANAGER_URL=(.*)$/\2/p' "$env_file" | tail -1)"
      [[ -z "$AI_SESSION_MANAGER_URL" ]] && AI_SESSION_MANAGER_URL="$LLM_GATEWAY_ASM_BASE_URL"
    fi
    if [[ -z "$ASM_PLUGIN_CONTEXT_TOKEN" ]]; then
      ASM_PLUGIN_CONTEXT_TOKEN="$(sed -nE 's/^(export )?ASM_PLUGIN_CONTEXT_TOKEN=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    # ★ 第 50 增量 F-10：写侧 %q ⇒ 读侧统一定点解码（HMAC 密钥含 $/空格时
    #   不解码会「首轮即坏值 + 逐层累积」，最终被 100KB 守卫 fail-fast）。
    ASM_INTERNAL_ENDPOINT="$(_dd_unq "$ASM_INTERNAL_ENDPOINT")"
    ASM_EVENT_SECRET="$(_dd_unq "$ASM_EVENT_SECRET")"
    LLM_GATEWAY_ASM_BASE_URL="$(_dd_unq "$LLM_GATEWAY_ASM_BASE_URL")"
    LLM_GATEWAY_ASM_PLUGIN_ID="$(_dd_unq "$LLM_GATEWAY_ASM_PLUGIN_ID")"
    # ★ 2026-11-28（fc66158fc0 部署失败收口）：token 与同块四键对称补解码。
    #   此前唯独 token 读侧不 _dd_unq ⇒ 写侧 %q 形态（backslash 密集值膨胀
    #   ~2x，65KB→131KB）原样进 GW_ENV，叠加部署机 shell env 里的同名变量
    #   （并行车会话 262KB 形态）触发 100KB 守卫 fail-fast（候选槽未起、
    #   主槽未切流）。定点解码后读-写往返恒等，值稳定在原始大小。
    ASM_PLUGIN_CONTEXT_TOKEN="$(_dd_unq "$ASM_PLUGIN_CONTEXT_TOKEN")"
    # 去掉 shell 引号形态（bash %q 对空串会写成 ''，对含空格的值会加反斜杠）。
    ASM_INTERNAL_ENDPOINT="${ASM_INTERNAL_ENDPOINT%\'}"; ASM_INTERNAL_ENDPOINT="${ASM_INTERNAL_ENDPOINT#\'}"
    ASM_INTERNAL_ENDPOINT="${ASM_INTERNAL_ENDPOINT%\"}"; ASM_INTERNAL_ENDPOINT="${ASM_INTERNAL_ENDPOINT#\"}"
    ASM_EVENT_SECRET="${ASM_EVENT_SECRET%\'}"; ASM_EVENT_SECRET="${ASM_EVENT_SECRET#\'}"
    ASM_EVENT_SECRET="${ASM_EVENT_SECRET%\"}"; ASM_EVENT_SECRET="${ASM_EVENT_SECRET#\"}"
    LLM_GATEWAY_ASM_BASE_URL="${LLM_GATEWAY_ASM_BASE_URL%\'}"; LLM_GATEWAY_ASM_BASE_URL="${LLM_GATEWAY_ASM_BASE_URL#\'}"
    LLM_GATEWAY_ASM_BASE_URL="${LLM_GATEWAY_ASM_BASE_URL%\"}"; LLM_GATEWAY_ASM_BASE_URL="${LLM_GATEWAY_ASM_BASE_URL#\"}"
    LLM_GATEWAY_ASM_PLUGIN_ID="${LLM_GATEWAY_ASM_PLUGIN_ID%\'}"; LLM_GATEWAY_ASM_PLUGIN_ID="${LLM_GATEWAY_ASM_PLUGIN_ID#\'}"
    LLM_GATEWAY_ASM_PLUGIN_ID="${LLM_GATEWAY_ASM_PLUGIN_ID%\"}"; LLM_GATEWAY_ASM_PLUGIN_ID="${LLM_GATEWAY_ASM_PLUGIN_ID#\"}"
  fi
}
# ── ASM-ENV-BLOCK:END ──

# ── AUTOLLM-ENV-BLOCK:BEGIN ──
# 2026-10-29 auto-route audit：低置信度任务识别走局域网 Ollama（host-30）。
# 取值优先级同 ASM：部署机环境变量 > env 文件上次落下的值 > 不设（DisabledCaller）。
# ⚠ env 文件每次部署重写 ⇒ 只靠 export 一次会丢；长期开必须写进 gateway.env。
dd_autollm_env() {
  local env_file="${1:-$ENV_FILE}"
  LLMGatewayAutoLLMEndpoint="${LLMGatewayAutoLLMEndpoint:-}"
  LLMGatewayAutoLLMApiKey="${LLMGatewayAutoLLMApiKey:-}"
  LLMGatewayAutoLLMModel="${LLMGatewayAutoLLMModel:-}"
  LLMGatewayAutoLLMTimeout="${LLMGatewayAutoLLMTimeout:-}"
  LLMGatewayAutoLLMMaxTokens="${LLMGatewayAutoLLMMaxTokens:-}"
  LLM_GW_TEST_MODE_TOKEN="${LLM_GW_TEST_MODE_TOKEN:-}"
  if [[ -f "$env_file" ]]; then
    if [[ -z "$LLMGatewayAutoLLMEndpoint" ]]; then
      LLMGatewayAutoLLMEndpoint="$(sed -nE 's/^(export )?LLMGatewayAutoLLMEndpoint=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLMGatewayAutoLLMApiKey" ]]; then
      LLMGatewayAutoLLMApiKey="$(sed -nE 's/^(export )?LLMGatewayAutoLLMApiKey=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLMGatewayAutoLLMModel" ]]; then
      LLMGatewayAutoLLMModel="$(sed -nE 's/^(export )?LLMGatewayAutoLLMModel=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLMGatewayAutoLLMTimeout" ]]; then
      LLMGatewayAutoLLMTimeout="$(sed -nE 's/^(export )?LLMGatewayAutoLLMTimeout=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLMGatewayAutoLLMMaxTokens" ]]; then
      LLMGatewayAutoLLMMaxTokens="$(sed -nE 's/^(export )?LLMGatewayAutoLLMMaxTokens=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLM_GW_TEST_MODE_TOKEN" ]]; then
      LLM_GW_TEST_MODE_TOKEN="$(sed -nE 's/^(export )?LLM_GW_TEST_MODE_TOKEN=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    for _v in LLMGatewayAutoLLMEndpoint LLMGatewayAutoLLMApiKey LLMGatewayAutoLLMModel \
              LLMGatewayAutoLLMTimeout LLMGatewayAutoLLMMaxTokens LLM_GW_TEST_MODE_TOKEN; do
      local _val="${!_v}"
      _val="$(_dd_unq "$_val")"
      _val="${_val%\'}"; _val="${_val#\'}"
      _val="${_val%\"}"; _val="${_val#\"}"
      printf -v "$_v" '%s' "$_val"
    done
  fi
}
# ── AUTOLLM-ENV-BLOCK:END ──

# ── PI-AGENT-ENV-BLOCK:BEGIN ──
# 2026-11-18 PI 智能体开闸（245 生产实证轮）：V2 pipeline / 错误采集 / LLM
# 分析三组开关的**跨部署保留**。取值优先级同 AUTOLLM：部署机环境变量 >
# env 文件上次落下的值 > 不设（全部默认关，与 cmd/gateway/pi_agent_init.go
# 的 opt-in 语义一致）。⚠ env 文件每次部署重写 ⇒ 不做这个块的话，运维在
# env 文件里手工加的 PI 行下一次部署即静默丢失（AUTOLLM 注释登记过的
# 同型故障面）。
# ★ LLM_GATEWAY_ANALYSIS_BASE_URL 同时被 sessionanalytics 复用（正典约定，
# cmd/gateway/main_pipeline.go 的 validateAnalysisEndpoint 消费）——非新增语义。
dd_pi_agent_env() {
  local env_file="${1:-$ENV_FILE}"
  local _k
  for _k in LLM_GATEWAY_USE_V2_PIPELINE \
            LLMGatewayPIErrorCollectorEnabled LLMGatewayPIErrorAnalysisEnabled \
            LLMGatewayPIErrorAnalysisModel LLMGatewayPIErrorAnalysisTimeoutSec \
            LLM_GATEWAY_ANALYSIS_BASE_URL LLM_GATEWAY_ANALYSIS_API_KEY; do
    if [[ -z "${!_k:-}" && -f "$env_file" ]]; then
      local _val
      _val="$(sed -nE "s/^(export )?${_k}=(.*)\$/\\2/p" "$env_file" | tail -1)"
      _val="$(_dd_unq "$_val")"
      _val="${_val%\'}"; _val="${_val#\'}"
      _val="${_val%\"}"; _val="${_val#\"}"
      printf -v "$_k" '%s' "$_val"
    fi
  done
}
# ── PI-AGENT-ENV-BLOCK:END ──

# ── IDENTITY-ENV-BLOCK:BEGIN ──
# 2026-11-03 身份网接入：网关要把「单点登录票据」签给兄弟服务（FreeLLM API），
# 就必须持有身份网的共享密钥 IDENTITY_SHARED_SECRET —— 没有它，
# /api/auth/app-token 会 fail-closed（503），兄弟服务拿不到票据。
#
# 为什么这一段单列一个块：env 文件**每次部署都被重写** ⇒ 只在部署机 export
# 一次，下一次部署就没了 ⇒ 「开关开了但下次部署静默失效」是一个**看不见**的
# 故障（与 ASM 开关同一类）。取值优先级同 ASM 开关：
#   部署机环境变量 > env 文件里上次落下的值 > 不设（不签发票据）。
# ★ 密钥不进日志；只有「配了没配」进日志。
#
# ★★ 2026-11-07（探测轮 211 部署阻塞 · E2BIG 根修）：写侧用 `printf %q`，
#   读侧此前只剥外层引号**不做 %q 解码** ⇒ 含空格/反斜杠的值（allowlist）每
#   部署一次就多一层转义（`\` → `\\`），以 2ⁿ 增长 —— 2026-11-06 的 2958 部署
#   时 64KB 尚可通过，2026-11-07 的 512KB 撞上 Linux 单参数上限
#   MAX_ARG_STRLEN(128KB) ⇒ docker run 直接 E2BIG（Argument list too long）。
#   ⇒ 读侧必须做 **%q 的逆变换**（eval 是唯一无损逆），并按**不动点**迭代
#   （存量值已积了 N 层，一次解干净；上限 32 层防失控）。解码后写侧再
#   %q 一次 ⇒ 从此读-写往返恒等（一层进一层出，不再累积）。
dd_identity_env() {
  local env_file="${1:-$ENV_FILE}"
  IDENTITY_SHARED_SECRET="${IDENTITY_SHARED_SECRET:-}"
  IDENTITY_ISSUER_ALLOWLIST="${IDENTITY_ISSUER_ALLOWLIST:-}"
  FREELLMAPI_PUBLIC_URL="${FREELLMAPI_PUBLIC_URL:-}"
  # ★ 2026-12-02（FreeLLM 入口域可配置化轮）：站点域也要跨部署保留 ⇒
  # ★ 否则每次部署都要人肉重填，换域时又得改回来。
  LLM_GATEWAY_SITE_DOMAIN="${LLM_GATEWAY_SITE_DOMAIN:-}"
  if [[ -f "$env_file" ]]; then
    if [[ -z "$IDENTITY_SHARED_SECRET" ]]; then
      IDENTITY_SHARED_SECRET="$(sed -nE 's/^(export )?IDENTITY_SHARED_SECRET=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$IDENTITY_ISSUER_ALLOWLIST" ]]; then
      IDENTITY_ISSUER_ALLOWLIST="$(sed -nE 's/^(export )?IDENTITY_ISSUER_ALLOWLIST=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$FREELLMAPI_PUBLIC_URL" ]]; then
      FREELLMAPI_PUBLIC_URL="$(sed -nE 's/^(export )?FREELLMAPI_PUBLIC_URL=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    if [[ -z "$LLM_GATEWAY_SITE_DOMAIN" ]]; then
      LLM_GATEWAY_SITE_DOMAIN="$(sed -nE 's/^(export )?LLM_GATEWAY_SITE_DOMAIN=(.*)$/\2/p' "$env_file" | tail -1)"
    fi
    # ★ 2026-11-07：先做 %q 定点解码（存量值可能积了 N 层），再剥残余引号。
    IDENTITY_SHARED_SECRET="$(_dd_unq "$IDENTITY_SHARED_SECRET")"
    IDENTITY_ISSUER_ALLOWLIST="$(_dd_unq "$IDENTITY_ISSUER_ALLOWLIST")"
    FREELLMAPI_PUBLIC_URL="$(_dd_unq "$FREELLMAPI_PUBLIC_URL")"
    LLM_GATEWAY_SITE_DOMAIN="$(_dd_unq "$LLM_GATEWAY_SITE_DOMAIN")"
    # 去掉 shell 引号形态（bash %q 对空串会写成 ''，对含空格的值会加反斜杠）。
    IDENTITY_SHARED_SECRET="${IDENTITY_SHARED_SECRET%\'}"; IDENTITY_SHARED_SECRET="${IDENTITY_SHARED_SECRET#\'}"
    IDENTITY_SHARED_SECRET="${IDENTITY_SHARED_SECRET%\"}"; IDENTITY_SHARED_SECRET="${IDENTITY_SHARED_SECRET#\"}"
    IDENTITY_ISSUER_ALLOWLIST="${IDENTITY_ISSUER_ALLOWLIST%\'}"; IDENTITY_ISSUER_ALLOWLIST="${IDENTITY_ISSUER_ALLOWLIST#\'}"
    IDENTITY_ISSUER_ALLOWLIST="${IDENTITY_ISSUER_ALLOWLIST%\"}"; IDENTITY_ISSUER_ALLOWLIST="${IDENTITY_ISSUER_ALLOWLIST#\"}"
    FREELLMAPI_PUBLIC_URL="${FREELLMAPI_PUBLIC_URL%\'}"; FREELLMAPI_PUBLIC_URL="${FREELLMAPI_PUBLIC_URL#\'}"
    FREELLMAPI_PUBLIC_URL="${FREELLMAPI_PUBLIC_URL%\"}"; FREELLMAPI_PUBLIC_URL="${FREELLMAPI_PUBLIC_URL#\"}"
    LLM_GATEWAY_SITE_DOMAIN="${LLM_GATEWAY_SITE_DOMAIN%\'}"; LLM_GATEWAY_SITE_DOMAIN="${LLM_GATEWAY_SITE_DOMAIN#\'}"
    LLM_GATEWAY_SITE_DOMAIN="${LLM_GATEWAY_SITE_DOMAIN%\"}"; LLM_GATEWAY_SITE_DOMAIN="${LLM_GATEWAY_SITE_DOMAIN#\"}"
  fi
}
# ── IDENTITY-ENV-BLOCK:END ──
# ── ATTACHMENT-STORAGE-ENV-BLOCK:BEGIN ──
# 2026-12-18 P0-2 收口：附件共享存储（S3/MinIO/OSS）配置跨部署保留。
#
# 为什么单列一个块：gateway.env 每次部署都被整文件重写；只把
# LLM_GATEWAY_STORAGE_TYPE / S3_* 写进 gateway.env 而不在这里读回，
# 下一次部署即被抹掉 ⇒ 网关静默退回 local（多副本下附件不跨副本可见）。
# 取值优先级同 ASM：部署机环境变量 > gateway.env 上次落下的值 > 不设（local）。
# 只做读取与校验；凭据值不打印。
# 校验（fail-fast，部署期就拦住）：
#   - 类型只接受 local|filesystem|fs|oss|s3|minio（大小写归一为小写）
#   - s3/minio 必须有 S3_ACCESS_KEY_ID / S3_SECRET_ACCESS_KEY / S3_BUCKET
#     （minio 另需 S3_ENDPOINT；region 走网关默认 us-east-1、prefix 默认 attachments/）
#   - oss 必须有 OSS_ENDPOINT / OSS_ACCESS_KEY_ID / OSS_ACCESS_KEY_SECRET / OSS_BUCKET
# ★ 为什么部署期校验而不是交给网关：网关对「未知 type」是 warn+回落 local，
#   拼写错误会静默退回节点私有存储 ⇒ 多副本不可见；缺键网关会 fail-fast。
dd_attachment_storage_env() {
  local env_file="${1:-$ENV_FILE}"
  local _k _raw _val
  local _as_keys=(
    LLM_GATEWAY_STORAGE_TYPE
    LLM_GATEWAY_S3_ENDPOINT
    LLM_GATEWAY_S3_REGION
    LLM_GATEWAY_S3_ACCESS_KEY_ID
    LLM_GATEWAY_S3_SECRET_ACCESS_KEY
    LLM_GATEWAY_S3_BUCKET
    LLM_GATEWAY_S3_PREFIX
    LLM_GATEWAY_S3_FORCE_PATH_STYLE
    LLM_GATEWAY_OSS_ENDPOINT
    LLM_GATEWAY_OSS_ACCESS_KEY_ID
    LLM_GATEWAY_OSS_ACCESS_KEY_SECRET
    LLM_GATEWAY_OSS_BUCKET
    LLM_GATEWAY_OSS_PREFIX
  )
  for _k in "${_as_keys[@]}"; do
    _val="${!_k:-}"
    if [[ -z "$_val" && -f "$env_file" ]]; then
      _raw="$(sed -nE "s/^(export )?${_k}=(.*)\$/\2/p" "$env_file" | tail -1)"
      if [[ -n "$_raw" ]]; then
        _val="$(_dd_unq "$_raw")"
      fi
    fi
    _val="${_val%\'}"; _val="${_val#\'}"
    _val="${_val%\"}"; _val="${_val#\"}"
    printf -v "$_k" '%s' "$_val"
  done
  LLM_GATEWAY_STORAGE_TYPE="$(printf '%s' "${LLM_GATEWAY_STORAGE_TYPE:-}" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
  local _req
  case "${LLM_GATEWAY_STORAGE_TYPE:-}" in
    ""|local|filesystem|fs) ;;
    s3|minio)
      for _req in LLM_GATEWAY_S3_ACCESS_KEY_ID LLM_GATEWAY_S3_SECRET_ACCESS_KEY LLM_GATEWAY_S3_BUCKET; do
        if [[ -z "${!_req:-}" ]]; then
          die "附件存储 LLM_GATEWAY_STORAGE_TYPE=${LLM_GATEWAY_STORAGE_TYPE} 缺少 ${_req}（写入 gateway.env 后重试）"
        fi
      done
      if [[ "$LLM_GATEWAY_STORAGE_TYPE" == "minio" && -z "${LLM_GATEWAY_S3_ENDPOINT:-}" ]]; then
        die "附件存储 LLM_GATEWAY_STORAGE_TYPE=minio 缺少 LLM_GATEWAY_S3_ENDPOINT"
      fi
      ;;
    oss)
      for _req in LLM_GATEWAY_OSS_ENDPOINT LLM_GATEWAY_OSS_ACCESS_KEY_ID LLM_GATEWAY_OSS_ACCESS_KEY_SECRET LLM_GATEWAY_OSS_BUCKET; do
        if [[ -z "${!_req:-}" ]]; then
          die "附件存储 LLM_GATEWAY_STORAGE_TYPE=oss 缺少 ${_req}"
        fi
      done
      ;;
    *)
      die "附件存储 LLM_GATEWAY_STORAGE_TYPE=${LLM_GATEWAY_STORAGE_TYPE} 不支持（允许 local/filesystem/fs/s3/minio/oss）"
      ;;
  esac
}
# ── ATTACHMENT-STORAGE-ENV-BLOCK:END ──
dd_asm_event_env "$ENV_FILE"
dd_auto_generator_env "$ENV_FILE"
dd_autollm_env "$ENV_FILE"
# PI 智能体开关沿用（2026-11-18）：同 AUTOLLM 优先级——部署机 > env 文件上次值。
dd_pi_agent_env "$ENV_FILE"
dd_identity_env "$ENV_FILE"
dd_attachment_storage_env "$ENV_FILE"
# ── MAINTAIN-ENV-BLOCK:BEGIN ──
# 2026-11-23（211 配置优化遗留 L1）：把「运维服务（maintain）」接进网关。
#
# 背景（211 生产实测）：maintain 服务跑在**宿主机** 127.0.0.1:8082，
# nginx 边缘已经在代理 /maintain-api/* ⇒ 前端「运维中心」用的是 maintain。
# 但**网关自身**没有 MAINTAIN_SERVICE_URL ⇒
#   · 直连网关端口（8781/8783）的 /maintain-api/* 恒 503
#     （code=maintain.not_configured）；
#   · 启动日志恒有一条 WARN「maintain proxy disabled」。
#
# ★ 取值优先级（与 AUTOLLM 同一套纪律：部署机环境变量 > env 文件 > 自动推导）：
#   ① 部署机环境变量 MAINTAIN_SERVICE_URL；
#   ② env 文件里的 MAINTAIN_SERVICE_URL（运维手工指定，跨部署保留）；
#   ③ 自动推导：宿主上的 maintain 服务（默认端口 8082）且**从容器网络网关
#      可达** ⇒ http://<DD_NETWORK 网关>:8082。
#      ★ 为什么不能用 127.0.0.1：那是**宿主**的回环地址；容器里的
#        127.0.0.1 是容器自己 ⇒ 必须走 docker 网络的网关 IP。
#      ★ 自动推导必须**实测可达**（从宿主用网关 IP 探 /healthz，
#        并确认回的是 ai-native-maintain），否则宁可不着线
#        （未接线 = 旧行为 = 503 可重试）——
#        宁可保持旧行为，也不要指到一个打不通的地址（那会 503 而不是回退）。
#   ④ 都没有 ⇒ 不注入（网关保持 legacy in-process handlers）。
dd_maintain_env() {
  local env_file="${1:-$ENV_FILE}"
  MAINTAIN_SERVICE_URL="${MAINTAIN_SERVICE_URL:-}"
  if [[ -z "$MAINTAIN_SERVICE_URL" && -f "$env_file" ]]; then
    MAINTAIN_SERVICE_URL="$(sed -nE 's/^(export )?MAINTAIN_SERVICE_URL=(.*)$/\2/p' "$env_file" | tail -1)"
    MAINTAIN_SERVICE_URL="$(_dd_unq "$MAINTAIN_SERVICE_URL")"
    MAINTAIN_SERVICE_URL="${MAINTAIN_SERVICE_URL%\'}"; MAINTAIN_SERVICE_URL="${MAINTAIN_SERVICE_URL#\'}"
    MAINTAIN_SERVICE_URL="${MAINTAIN_SERVICE_URL%\"}"; MAINTAIN_SERVICE_URL="${MAINTAIN_SERVICE_URL#\"}"
  fi
  if [[ -z "$MAINTAIN_SERVICE_URL" ]]; then
    local gw port probe
    gw="$(docker network inspect "$DD_NETWORK" -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null || true)"
    port="${MAINTAIN_PORT:-8082}"
    if [[ -n "$gw" ]]; then
      probe="$(_dd_http_get "http://${gw}:${port}/healthz" || true)"
      if [[ "$probe" == *"ai-native-maintain"* ]]; then
        MAINTAIN_SERVICE_URL="http://${gw}:${port}"
      fi
    fi
  fi
}

# _dd_http_get URL — 取一个 GET 的响应体（最多 2s）。curl 优先，退回 wget。
_dd_http_get() {
  local url="$1" out=""
  if command -v curl >/dev/null 2>&1; then
    out="$(curl -s -m 2 "$url" 2>/dev/null || true)"
  elif command -v wget >/dev/null 2>&1; then
    out="$(wget -qO- -T 2 "$url" 2>/dev/null || true)"
  fi
  printf '%s' "$out"
}
# ── MAINTAIN-ENV-BLOCK:END ──

dd_maintain_env "$ENV_FILE"

# ── AUTOUPDATE-ENV-BLOCK:BEGIN ──
# 2026-12-06（自更新审计轮）：211 的**自更新接线**进仓内构建/部署链路。
#
# ★ 为什么必须落在脚本里（而不是「登录 211 手改 env 文件」）：
#   · 本段 env 文件是**整文件重写**的（GATEWAY-ENV-WRITE 块）⇒ 手改的下次部署即丢；
#   · 用户口径：编译与配置随环境走（本机按环境构建/部署）⇒ 配置必须是**仓内产物**，
#     否则「在 211 上手工配置」这一步既不属于构建流程、也留不下痕迹。
#
# ★ 211 的形态边界（真机实测 2026-12-06）：
#   · **检索面可用**：容器内可达宿主机的 maintain
#     （http://<docker 网络网关>:8082 ⇒ 实测 /api/v1/updates/latest 返回 200）；
#   · **安装面不可用**：容器内没有 systemctl（which systemctl ⇒ NO_SYSTEMCTL）、
#     二进制在镜像内 /app/llm-gateway、运行身份 uid=65532(llmgw) 非 root
#     ⇒ 安装器「换二进制 + systemd 重启」这套动作在容器里不成立。
#   ⇒ 因此这里**只注入检索面需要的两个键**；**不注入** BIN_PATH/SERVICE_NAME
#     （那两个键一旦被注入，界面就会给出「点安装即失败」的假承诺）。
#
# ★ 取值优先级：显式 LLM_GATEWAY_UPDATE_SOURCE_URL > MAINTAIN_SERVICE_URL
#   （同一个 maintain 服务 ⇒ 同一份发版真源；maintain 为空 = 不接线 = 旧行为）。
DD_UPDATE_SOURCE_URL="${LLM_GATEWAY_UPDATE_SOURCE_URL:-${MAINTAIN_SERVICE_URL:-}}"
DD_UPDATE_CHECK_INTERVAL="${LLM_GATEWAY_UPDATE_CHECK_INTERVAL:-1h}"
# ── AUTOUPDATE-ENV-BLOCK:END ──


# ── 主槽副本数声明（2026-12-18 P1-3 收口）────────────────────────────
# 连接池按副本分摊读 LLM_GATEWAY_REPLICA_COUNT（db/pool_config.go）。
# 此前只有副节点 env 派生写这个键、主槽 gateway.env 整文件重写时把它丢了
# ⇒ 主槽永远不分摊（211 实测）。这里把它接进主槽事实源与容器 env：
#   优先级：部署机显式 LLM_GATEWAY_REPLICA_COUNT > gateway.env 既有值
#           （运维手改可跨部署保留） > 部署机 DD_REPLICA_COUNT > 不设（不分摊）。
# 格式体检：只接受正整数；非法值忽略并回到「不分摊」（与网关侧回落一致）。
MAIN_REPLICA_COUNT="${LLM_GATEWAY_REPLICA_COUNT:-}"
if [[ -z "$MAIN_REPLICA_COUNT" && -f "$ENV_FILE" ]]; then
  MAIN_REPLICA_COUNT="$(sed -nE 's/^(export )?LLM_GATEWAY_REPLICA_COUNT=(.*)$/\2/p' "$ENV_FILE" | tail -1)"
  MAIN_REPLICA_COUNT="$(_dd_unq "$MAIN_REPLICA_COUNT")"
  MAIN_REPLICA_COUNT="${MAIN_REPLICA_COUNT%\'}"
  MAIN_REPLICA_COUNT="${MAIN_REPLICA_COUNT#\'}"
  MAIN_REPLICA_COUNT="${MAIN_REPLICA_COUNT%\"}"
  MAIN_REPLICA_COUNT="${MAIN_REPLICA_COUNT#\"}"
fi
if [[ -z "$MAIN_REPLICA_COUNT" ]]; then
  MAIN_REPLICA_COUNT="${DD_REPLICA_COUNT:-}"
fi
if [[ -n "$MAIN_REPLICA_COUNT" && ! "$MAIN_REPLICA_COUNT" =~ ^[1-9][0-9]*$ ]]; then
  log "LLM_GATEWAY_REPLICA_COUNT 含非法字符（须正整数），忽略并用默认（不分摊）: ${MAIN_REPLICA_COUNT}"
  MAIN_REPLICA_COUNT=""
fi

# ── GATEWAY-ENV-WRITE:BEGIN ──
{
  printf '# llm-gateway-go @ %s（由 deploy-seamless-docker.sh 生成，勿提交）\n' "${DD_HOST:-目标机}"
  printf '# shell 可 source；容器用 -e 注入，不走 docker 的 env 文件参数\n'
  printf 'export LLM_GATEWAY_STORAGE_MODE=full\n'
  # P0-2 附件共享存储：跨部署保留（仅写非空值；未设 = 网关默认 local）。
  if [[ -n "${LLM_GATEWAY_STORAGE_TYPE:-}" ]]; then
    printf 'export LLM_GATEWAY_STORAGE_TYPE=%q\n' "$LLM_GATEWAY_STORAGE_TYPE"
  fi
  for _as_wk in LLM_GATEWAY_S3_ENDPOINT LLM_GATEWAY_S3_REGION \
                LLM_GATEWAY_S3_ACCESS_KEY_ID LLM_GATEWAY_S3_SECRET_ACCESS_KEY \
                LLM_GATEWAY_S3_BUCKET LLM_GATEWAY_S3_PREFIX LLM_GATEWAY_S3_FORCE_PATH_STYLE \
                LLM_GATEWAY_OSS_ENDPOINT LLM_GATEWAY_OSS_ACCESS_KEY_ID \
                LLM_GATEWAY_OSS_ACCESS_KEY_SECRET LLM_GATEWAY_OSS_BUCKET LLM_GATEWAY_OSS_PREFIX; do
    if [[ -n "${!_as_wk:-}" ]]; then
      printf 'export %s=%q\n' "$_as_wk" "${!_as_wk}"
    fi
  done
  printf 'export LLM_GATEWAY_DATABASE_URL=%q\n' "$DB_URL"
  # 网关 config.Redis 解析三段独立变量：ADDR/DB/PASSWORD
  printf 'export LLM_GATEWAY_REDIS_ADDR=%q\n' "$REDIS_ADDR"
  printf 'export LLM_GATEWAY_REDIS_DB=%q\n' "$REDIS_DB"
  printf 'export LLM_GATEWAY_REDIS_PASSWORD=%q\n' "${REDIS_PASSWORD:-}"
  # 兼容老格式：运维人看 env 也能直接拿到完整 DSN
  printf 'export LLM_GATEWAY_REDIS_URL=%q\n' "$REDIS_URL"
  printf 'export LLM_GATEWAY_SECRET_KEY=%q\n' "$SECRET_KEY"
  printf 'export LLM_GATEWAY_CORS_ORIGINS=%q\n' "$CORS_ORIGINS"
  if [[ -n "$CRED_ENC_KEY" ]]; then
    printf 'export LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=%q\n' "$CRED_ENC_KEY"
  fi
  # 2026-10-14：解 URSM ModeOff（SYSTEM_MONITOR 未设）+ persist SCAN 与会话键隔离。
  # URSM 专用 db 优先 14，且不得与网关会话 REDIS_DB 撞车；已被占用则降序找空库。
  printf 'export LLM_GATEWAY_SYSTEM_MONITOR_ENABLED=true\n'
  printf 'export URSM_V2_REDIS_DB=%q\n' "$URSM_REDIS_DB"
  printf 'export LLM_GATEWAY_ENV=production\n'
  if [[ -n "${OMNIFREE_ENABLED:-}" ]]; then
    printf 'export OMNIFREE_ENABLED=%q\n' "$OMNIFREE_ENABLED"
  fi
  # 211 是机队内部部署（非客户 first-boot）：未激活时 SPA router 会把
  # / 与管理页软重定向到 /bootstrap 激活向导，表现为「llm.itestu.cn 打不开」。
  # licensing/bootstrap_api.go 认此开关；154/245 靠库内 license 行，211 独立
  # 库 + 容器硬件指纹无对应 license，必须显式钉激活。
  printf 'export LLM_GATEWAY_LICENSE_ACTIVATED=1\n'
  printf 'export LLM_GATEWAY_API_KEY=%q\n' "$GW_STATIC_API_KEY"
  printf 'export LLM_GATEWAY_ADMIN_API_KEY=%q\n' "$GW_ADMIN_API_KEY"
  printf 'export CURSOR_HMAC_SECRET=%q\n' "$GW_CURSOR_HMAC"
  # 硬阻断清单（空 = 用网关内置默认：只有 input 允许硬阻断）。
  if [[ -n "$HARD_BLOCK_RULES" ]]; then
    printf 'export LLM_GATEWAY_HARD_BLOCK_RULES=%q\n' "$HARD_BLOCK_RULES"
  fi
  # 可信代理网段（空 = 网关回落 loopback-only 默认）。写进 env 文件是为了
  # 跨部署保留，同 ASM 开关的口径。
  if [[ -n "$TRUSTED_PROXY_CIDRS" ]]; then
    printf 'export LLM_GATEWAY_TRUSTED_PROXY_CIDRS=%q\n' "$TRUSTED_PROXY_CIDRS"
  fi
  # MCP 网关的可信代理网段（2026-12-26 第九轮 R9-4）：同样写进 env 文件
  # 以**跨部署保留**（运维手工改过的值下次部署还在）。
  if [[ -n "$MCP_TRUSTED_PROXY_CIDRS" ]]; then
    printf 'export MCP_GATEWAY_TRUSTED_PROXY_CIDRS=%q\n' "$MCP_TRUSTED_PROXY_CIDRS"
  fi
  # 网关 → ASM 事件投递开关（空 = 不投事件）。写进 env 文件是为了**跨部署保留**
  # （运维手工改过的值下次部署还在），不是给 docker --env-file 用的。
  # 运维服务（maintain）接线地址（2026-11-23，L1）：同样写进 env 文件以**跨部署
  # 保留**（运维手工指定的地址下次部署还在）；空 = 不接线。
  if [[ -n "${MAINTAIN_SERVICE_URL:-}" ]]; then
    printf 'export MAINTAIN_SERVICE_URL=%q\n' "$MAINTAIN_SERVICE_URL"
  fi
  # 自更新接线（2026-12-06 自更新审计轮）：只写检索面（SOURCE_URL + 检查间隔）。
  # ★ 写进 env 文件是为了**跨部署保留**（与 MAINTAIN_SERVICE_URL 同一口径）；
  #   ★ 不写 BIN_PATH/SERVICE_NAME：容器形态没有 systemd ⇒ 安装面不成立（见 AUTOUPDATE-ENV-BLOCK）。
  if [[ -n "${DD_UPDATE_SOURCE_URL:-}" ]]; then
    printf 'export LLM_GATEWAY_UPDATE_SOURCE_URL=%q\n' "$DD_UPDATE_SOURCE_URL"
    printf 'export LLM_GATEWAY_UPDATE_CHECK_INTERVAL=%q\n' "$DD_UPDATE_CHECK_INTERVAL"
  fi
  if [[ -n "$ASM_INTERNAL_ENDPOINT" ]]; then
    printf 'export ASM_INTERNAL_ENDPOINT=%q\n' "$ASM_INTERNAL_ENDPOINT"
  fi
  if [[ -n "$ASM_EVENT_SECRET" ]]; then
    printf 'export AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET=%q\n' "$ASM_EVENT_SECRET"
  fi
  for setting in "${AUTO_GENERATOR_ENV[@]+"${AUTO_GENERATOR_ENV[@]}"}"; do
    printf 'export %s\n' "$setting"
  done
  # 2026-10-27：长文本总结 asm 在线优先委托（空 = 恒走网关管线）。
  if [[ -n "$LLM_GATEWAY_ASM_BASE_URL" ]]; then
    printf 'export LLM_GATEWAY_ASM_BASE_URL=%q\n' "$LLM_GATEWAY_ASM_BASE_URL"
  fi
  if [[ -n "$LLM_GATEWAY_ASM_PLUGIN_ID" ]]; then
    printf 'export LLM_GATEWAY_ASM_PLUGIN_ID=%q\n' "$LLM_GATEWAY_ASM_PLUGIN_ID"
  fi
  # memora prewarm 灰度（P1-2③）：跨部署保留（同 ASM 键口径）。
  if [[ -n "${AI_SESSION_MANAGER_URL:-}" ]]; then
    printf 'export AI_SESSION_MANAGER_URL=%q\n' "$AI_SESSION_MANAGER_URL"
  fi
  if [[ -n "${ASM_PLUGIN_CONTEXT_TOKEN:-}" ]]; then
    printf 'export ASM_PLUGIN_CONTEXT_TOKEN=%q\n' "$ASM_PLUGIN_CONTEXT_TOKEN"
  fi
  # 2026-10-29：auto 低置信度分类 → 局域网 Ollama（跨部署保留）
  if [[ -n "${LLMGatewayAutoLLMEndpoint:-}" ]]; then
    printf 'export LLMGatewayAutoLLMEndpoint=%q\n' "$LLMGatewayAutoLLMEndpoint"
    [[ -n "${LLMGatewayAutoLLMApiKey:-}" ]] && printf 'export LLMGatewayAutoLLMApiKey=%q\n' "$LLMGatewayAutoLLMApiKey"
    [[ -n "${LLMGatewayAutoLLMModel:-}" ]] && printf 'export LLMGatewayAutoLLMModel=%q\n' "$LLMGatewayAutoLLMModel"
    [[ -n "${LLMGatewayAutoLLMTimeout:-}" ]] && printf 'export LLMGatewayAutoLLMTimeout=%q\n' "$LLMGatewayAutoLLMTimeout"
    [[ -n "${LLMGatewayAutoLLMMaxTokens:-}" ]] && printf 'export LLMGatewayAutoLLMMaxTokens=%q\n' "$LLMGatewayAutoLLMMaxTokens"
  fi
  [[ -n "${LLM_GW_TEST_MODE_TOKEN:-}" ]] && printf 'export LLM_GW_TEST_MODE_TOKEN=%q\n' "$LLM_GW_TEST_MODE_TOKEN"
  # 2026-11-18 PI 智能体开关：跨部署保留（见 PI-AGENT-ENV-BLOCK 头注）。
  [[ -n "${LLM_GATEWAY_USE_V2_PIPELINE:-}" ]] && printf 'export LLM_GATEWAY_USE_V2_PIPELINE=%q\n' "$LLM_GATEWAY_USE_V2_PIPELINE"
  [[ -n "${LLMGatewayPIErrorCollectorEnabled:-}" ]] && printf 'export LLMGatewayPIErrorCollectorEnabled=%q\n' "$LLMGatewayPIErrorCollectorEnabled"
  [[ -n "${LLMGatewayPIErrorAnalysisEnabled:-}" ]] && printf 'export LLMGatewayPIErrorAnalysisEnabled=%q\n' "$LLMGatewayPIErrorAnalysisEnabled"
  [[ -n "${LLMGatewayPIErrorAnalysisModel:-}" ]] && printf 'export LLMGatewayPIErrorAnalysisModel=%q\n' "$LLMGatewayPIErrorAnalysisModel"
  [[ -n "${LLMGatewayPIErrorAnalysisTimeoutSec:-}" ]] && printf 'export LLMGatewayPIErrorAnalysisTimeoutSec=%q\n' "$LLMGatewayPIErrorAnalysisTimeoutSec"
  [[ -n "${LLM_GATEWAY_ANALYSIS_BASE_URL:-}" ]] && printf 'export LLM_GATEWAY_ANALYSIS_BASE_URL=%q\n' "$LLM_GATEWAY_ANALYSIS_BASE_URL"
  [[ -n "${LLM_GATEWAY_ANALYSIS_API_KEY:-}" ]] && printf 'export LLM_GATEWAY_ANALYSIS_API_KEY=%q\n' "$LLM_GATEWAY_ANALYSIS_API_KEY"
  # 2026-11-02 探测物理隔离：跨部署保留；默认不写 = 关（与 probelane.PhysicalEnabled 一致）。
  if [[ -n "${LLM_GATEWAY_PROBE_LANE_PHYSICAL:-}" ]]; then
    printf 'export LLM_GATEWAY_PROBE_LANE_PHYSICAL=%q\n' "$LLM_GATEWAY_PROBE_LANE_PHYSICAL"
  fi
  # 2026-11-14 入口并发槽 sizing：跨部署保留（与 PROBE_LANE 同口径）。
  if [[ -n "${LLM_GATEWAY_INGRESS_MAX_CONCURRENT:-}" ]]; then
    printf 'export LLM_GATEWAY_INGRESS_MAX_CONCURRENT=%q\n' "$LLM_GATEWAY_INGRESS_MAX_CONCURRENT"
  fi
  # 2026-11-03 身份网：共享密钥跨部署保留（不配 = 网关不签发票据，兄弟服务免登不可用）。
  if [[ -n "${IDENTITY_SHARED_SECRET:-}" ]]; then
    printf 'export IDENTITY_SHARED_SECRET=%q\n' "$IDENTITY_SHARED_SECRET"
  fi
  if [[ -n "${IDENTITY_ISSUER_ALLOWLIST:-}" ]]; then
    printf 'export IDENTITY_ISSUER_ALLOWLIST=%q\n' "$IDENTITY_ISSUER_ALLOWLIST"
  fi
  if [[ -n "${FREELLMAPI_PUBLIC_URL:-}" ]]; then
    printf 'export FREELLMAPI_PUBLIC_URL=%q\n' "$FREELLMAPI_PUBLIC_URL"
  fi
  if [[ -n "${LLM_GATEWAY_SITE_DOMAIN:-}" ]]; then
    printf 'export LLM_GATEWAY_SITE_DOMAIN=%q\n' "$LLM_GATEWAY_SITE_DOMAIN"
  fi
  # Infrastructure Proxy（2026-12-29）：跨部署保留（两键缺一即不启用，见 INFRAPROXY-ENV-BLOCK）。
  if [[ -n "${INFRASTRUCTURE_PROXY_ENABLED:-}" ]]; then
    printf 'export INFRASTRUCTURE_PROXY_ENABLED=%q\n' "$INFRASTRUCTURE_PROXY_ENABLED"
  fi
  if [[ -n "${MEMORA_URL:-}" ]]; then
    printf 'export MEMORA_URL=%q\n' "$MEMORA_URL"
  fi
  if [[ -n "${MAIN_REPLICA_COUNT:-}" ]]; then
    printf 'export LLM_GATEWAY_REPLICA_COUNT=%q\n' "$MAIN_REPLICA_COUNT"
  fi
} > "$ENV_FILE"
chmod 600 "$ENV_FILE"
# ── GATEWAY-ENV-WRITE:END ──

GW_ENV=(
  -e "LLM_GATEWAY_STORAGE_MODE=full"
  # ★ 2026-12-05（敏感值治理轮）：把**宿主机** env 文件路径注入容器。
  # ★ 容器形态下网关进程**看不到**宿主机的 env 文件（没挂载、uid 也不是 root）
  # ⇒ 管理台无法告诉运维「这个值配在哪个文件里」⇒ 靠这条**纯路径**提示补上。
  # ★ 只含路径、不含任何值 ⇒ 出现在容器 env / `docker inspect` 里是安全的。
  # ★ systemd 宿主形态（245/154）不需要它：进程自己能读 unit 的 EnvironmentFile。
  -e "LLM_GATEWAY_ENV_FILE_PATH=${ENV_FILE}"
  -e "LLM_GATEWAY_DATABASE_URL=${DB_URL}"
  # ★ 2026-11-23（211 生产告警修复）：full_storage 段的两个入口此前没有注入
  # ⇒ config.StorageConfig.Full 恒为 nil ⇒ Validate() 报
  #   `storage_mode "full" requires a full_storage section in yaml`
  # ⇒ 网关降级到 legacy 装配（211 生产启动日志恒一条 WARN）。
  #
  # ★ 为什么必须注入：applyEnvOverrides（config/storage.go）只在
  # LLM_GATEWAY_POSTGRES_URL / LLM_GATEWAY_REDIS_URL 非空时**自动创建**
  # cfg.Full 段；AlignFullPostgresURL 虽然会在 postgres_url 为空时从
  # DATABASE_URL 回填，但它的前置条件是 c.Full != nil ⇒ 没有这两个变量
  # 时 c.Full 恒 nil ⇒ 回填永远不触发 ⇒ 死锁。
  -e "LLM_GATEWAY_POSTGRES_URL=${DB_URL}"
  -e "LLM_GATEWAY_REDIS_URL=${REDIS_URL}"
  -e "LLM_GATEWAY_REDIS_ADDR=${REDIS_ADDR}"
  -e "LLM_GATEWAY_REDIS_DB=${REDIS_DB}"
  -e "LLM_GATEWAY_REDIS_PASSWORD=${REDIS_PASSWORD:-}"
  # ★ 2026-11-23：时区。镜像里**没有** tzdata（/usr/share/zoneinfo 不存在）
  # ⇒ 单纯设 TZ=Asia/Shanghai 无效：Go 的 time.LoadLocation 找不到 zoneinfo
  # ⇒ 报 `unknown IANA timezone "Asia/Shanghai"` ⇒ 回退到 UTC。
  # ⇒ 必须同时挂载宿主机的 zoneinfo（见 GW_MOUNTS）—— 只设 TZ 是假修复。
  -e "TZ=Asia/Shanghai"
  # ★ 2026-11-23（211 遗留 L1）：运维服务（maintain）接线。
  #   未配置时网关保持 legacy in-process handlers（/maintain-api/* 返回 503
  #   maintain.not_configured）—— 那是有意的降级路径，不是缺陷。
  #   接线后：/maintain-api/* 由网关反代到 maintain；legacy /api/* 走
  #   「尽力迁移」（maintain 能服务就它服务，404/401/403 回落到 in-process）。
  #   （注入在下面 MAINTAIN-ENV-INJECT 块里做：空值不注入。）
  -e "LLM_GATEWAY_SECRET_KEY=${SECRET_KEY}"
  -e "LLM_GATEWAY_CORS_ORIGINS=${CORS_ORIGINS}"
  -e "LLM_GATEWAY_SYSTEM_MONITOR_ENABLED=true"
  -e "URSM_V2_REDIS_DB=${URSM_REDIS_DB}"
  -e "LLM_GATEWAY_ENV=production"
  -e "LLM_GATEWAY_LICENSE_ACTIVATED=1"
  -e "LLM_GATEWAY_API_KEY=${GW_STATIC_API_KEY}"
  -e "LLM_GATEWAY_ADMIN_API_KEY=${GW_ADMIN_API_KEY}"
  -e "CURSOR_HMAC_SECRET=${GW_CURSOR_HMAC}"
  ${DD_STATS_CONTAINER_ENV[@]+"${DD_STATS_CONTAINER_ENV[@]}"}
)
# ★ 2026-12-18 P1-3 收口：主槽容器也拿到 LLM_GATEWAY_REPLICA_COUNT（此前只有
# 副节点 env 有 ⇒ 主槽连接池不分摊）。db.Open 按该值把池上限除以副本数。
if [[ -n "${MAIN_REPLICA_COUNT:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_REPLICA_COUNT=${MAIN_REPLICA_COUNT}" )
  log "连接池分摊 LLM_GATEWAY_REPLICA_COUNT=${MAIN_REPLICA_COUNT}（每副本池上限 = 实例自适应上限 / ${MAIN_REPLICA_COUNT}）"
fi
# ── ATTACHMENT-STORAGE-ENV-INJECT:BEGIN ──
# P0-2 附件共享存储：主槽容器注入；副节点 env 从 gateway.env 全量照抄同键。
if [[ -n "${LLM_GATEWAY_STORAGE_TYPE:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_STORAGE_TYPE=${LLM_GATEWAY_STORAGE_TYPE}" )
  for _as_ik in LLM_GATEWAY_S3_ENDPOINT LLM_GATEWAY_S3_REGION \
                LLM_GATEWAY_S3_ACCESS_KEY_ID LLM_GATEWAY_S3_SECRET_ACCESS_KEY \
                LLM_GATEWAY_S3_BUCKET LLM_GATEWAY_S3_PREFIX LLM_GATEWAY_S3_FORCE_PATH_STYLE \
                LLM_GATEWAY_OSS_ENDPOINT LLM_GATEWAY_OSS_ACCESS_KEY_ID \
                LLM_GATEWAY_OSS_ACCESS_KEY_SECRET LLM_GATEWAY_OSS_BUCKET LLM_GATEWAY_OSS_PREFIX; do
    if [[ -n "${!_as_ik:-}" ]]; then
      GW_ENV+=( -e "${_as_ik}=${!_as_ik}" )
    fi
  done
  log "附件存储后端已配置 LLM_GATEWAY_STORAGE_TYPE=${LLM_GATEWAY_STORAGE_TYPE} bucket=${LLM_GATEWAY_S3_BUCKET:-${LLM_GATEWAY_OSS_BUCKET:-}} endpoint=${LLM_GATEWAY_S3_ENDPOINT:-${LLM_GATEWAY_OSS_ENDPOINT:-}}（凭据已配，值不打印）"
else
  log "附件存储后端未配置 → 默认 local（多副本下附件不跨副本可见；P0-2 切共享存储需在 gateway.env 配 LLM_GATEWAY_STORAGE_TYPE）"
fi
# ── ATTACHMENT-STORAGE-ENV-INJECT:END ──
if [[ -n "$CRED_ENC_KEY" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=${CRED_ENC_KEY}" )
fi
if [[ -n "${OMNIFREE_ENABLED:-}" ]]; then
  GW_ENV+=( -e "OMNIFREE_ENABLED=$OMNIFREE_ENABLED" )
fi
# 硬阻断清单（r1037）：空值不注入 ⇒ 网关用内置默认（只有 input 允许硬阻断）。
if [[ -n "$HARD_BLOCK_RULES" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_HARD_BLOCK_RULES=${HARD_BLOCK_RULES}" )
  log "硬阻断清单 LLM_GATEWAY_HARD_BLOCK_RULES=${HARD_BLOCK_RULES}"
else
  log "硬阻断清单未配置 → 用网关内置默认（只有 input 允许硬阻断，egress/output 不终止回合）"
fi
if [[ -n "${LLM_GATEWAY_PROBE_LANE_PHYSICAL:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_PROBE_LANE_PHYSICAL=${LLM_GATEWAY_PROBE_LANE_PHYSICAL}" )
  log "探测物理隔离 LLM_GATEWAY_PROBE_LANE_PHYSICAL=${LLM_GATEWAY_PROBE_LANE_PHYSICAL}"
else
  log "探测物理隔离未配置 → 关（探测仍写业务表；DDL 928 可已建表）"
fi
# 大请求入口并发槽（2026-11-14 审计轮 sizing）：空值不注入 ⇒ 网关内置默认 4。
if [[ -n "$INGRESS_MAX_CONCURRENT" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_INGRESS_MAX_CONCURRENT=${INGRESS_MAX_CONCURRENT}" )
  log "入口并发槽 LLM_GATEWAY_INGRESS_MAX_CONCURRENT=${INGRESS_MAX_CONCURRENT}（>1MiB 归档路径并发上限）"
else
  log "入口并发槽未配置 → 网关内置默认 4（2026-11-14 取证该默认在 211 造成 4h 63 笔 429）"
fi
# 可信代理网段（2026-10-29 客户端识别轮）：空值不注入 ⇒ 网关回落 loopback-only。
if [[ -n "$TRUSTED_PROXY_CIDRS" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_TRUSTED_PROXY_CIDRS=${TRUSTED_PROXY_CIDRS}" )
  log "可信代理网段 LLM_GATEWAY_TRUSTED_PROXY_CIDRS=${TRUSTED_PROXY_CIDRS}"
else
  log "可信代理网段未配置 → X-Real-IP/XFF 只信任 loopback peer（容器部署 client_ip 将是网桥 IP）"
fi
# MCP 网关的可信代理网段（2026-12-26 第九轮 R9-4）：**独立**于主网关那个
# （MCP 挂载在**另一个** mux ⇒ 不在中间件链内 ⇒ 不共享 ctx）。
# ★ 空值不注入 ⇒ MCP 网关回落「不信 XFF」（fail-closed）。
if [[ -n "$MCP_TRUSTED_PROXY_CIDRS" ]]; then
  GW_ENV+=( -e "MCP_GATEWAY_TRUSTED_PROXY_CIDRS=${MCP_TRUSTED_PROXY_CIDRS}" )
  log "MCP 可信代理网段 MCP_GATEWAY_TRUSTED_PROXY_CIDRS=${MCP_TRUSTED_PROXY_CIDRS}"
else
  log "MCP 可信代理网段未配置 → MCP 引导面只信直接对端（nginx 后 ⇒ 限流计数全落 nginx 的 IP）"
fi

# ── ASM-ENV-INJECT:BEGIN ──
# 网关 → ASM 事件投递：两个开关都齐才注入（网关侧是双开关 opt-in，
# 只给一个 = 网关照样不投事件）。★ 密钥不进日志。
if [[ -n "$ASM_INTERNAL_ENDPOINT" && -n "$ASM_EVENT_SECRET" ]]; then
  GW_ENV+=( -e "ASM_INTERNAL_ENDPOINT=${ASM_INTERNAL_ENDPOINT}" )
  GW_ENV+=( -e "AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET=${ASM_EVENT_SECRET}" )
  log "ASM 事件投递已启用：${ASM_INTERNAL_ENDPOINT}（共享密钥已配，值不打印）"
else
  log "ASM 事件投递未启用（endpoint_configured=$([[ -n "$ASM_INTERNAL_ENDPOINT" ]] && echo true || echo false) secret_configured=$([[ -n "$ASM_EVENT_SECRET" ]] && echo true || echo false)）—— 网关不会投任何事件"
fi
# 2026-10-27：/v1/summarize 的 asm 在线优先委托（endpoint 空 = 恒走网关
# 管线；plugin_id 缺省 ai-session-manager，由网关 main.go 兜底）。
# ★ ${VAR:-} 形态：本块会被判据门抽进 set -u 沙箱 eval，未设变量必须容错。
if [[ -n "${LLM_GATEWAY_ASM_BASE_URL:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_ASM_BASE_URL=${LLM_GATEWAY_ASM_BASE_URL}" )
  if [[ -n "${LLM_GATEWAY_ASM_PLUGIN_ID:-}" ]]; then
    GW_ENV+=( -e "LLM_GATEWAY_ASM_PLUGIN_ID=${LLM_GATEWAY_ASM_PLUGIN_ID}" )
  fi
  log "ASM 总结委托已启用：${LLM_GATEWAY_ASM_BASE_URL}"
else
  log "ASM 总结委托未配置（LLM_GATEWAY_ASM_BASE_URL 为空）—— 长文本总结恒走网关管线"
fi
# ── ASM-ENV-INJECT:END ──

# ── PREWARM-ENV-INJECT:BEGIN ──
# memora 上下文预热（P1-2③，ADR memory-prewarm-injection，2026-11-27）：
# 双键齐备才 armed（prewarm.go NewPrewarmHTTPClientFromEnv 语义）。
# 认证实际走 X-Gateway-Context-* 五头 HMAC（secret=LLM_GATEWAY_SECRET_KEY，
# 已与 ASM AI_SESSION_MANAGER_GATEWAY_CONTEXT_SECRET 配对核验）；
# TOKEN 仅作 Bearer 兜底占位。灰度开关本身走 settings 热更（不在 env 层）。
if [[ -n "${AI_SESSION_MANAGER_URL:-}" && -n "${ASM_PLUGIN_CONTEXT_TOKEN:-}" ]]; then
  GW_ENV+=( -e "AI_SESSION_MANAGER_URL=${AI_SESSION_MANAGER_URL}" )
  GW_ENV+=( -e "ASM_PLUGIN_CONTEXT_TOKEN=${ASM_PLUGIN_CONTEXT_TOKEN}" )
  log "memora prewarm 已装配：${AI_SESSION_MANAGER_URL}（灰度开关走 settings 两键）"
else
  log "memora prewarm 未装配（AI_SESSION_MANAGER_URL/ASM_PLUGIN_CONTEXT_TOKEN 缺一）—— 预热整体禁用"
fi
# ── PREWARM-ENV-INJECT:END ──

# ── IDENTITY-ENV-INJECT:BEGIN ──
# 身份网共享密钥：注入后网关才能为兄弟服务签发单点登录票据。
# ★ 密钥不进日志（只记「配了没配」）。
if [[ -n "${IDENTITY_SHARED_SECRET:-}" ]]; then
  GW_ENV+=( -e "IDENTITY_SHARED_SECRET=${IDENTITY_SHARED_SECRET}" )
  if [[ -n "${IDENTITY_ISSUER_ALLOWLIST:-}" ]]; then
    GW_ENV+=( -e "IDENTITY_ISSUER_ALLOWLIST=${IDENTITY_ISSUER_ALLOWLIST}" )
  fi
  if [[ -n "${FREELLMAPI_PUBLIC_URL:-}" ]]; then
    GW_ENV+=( -e "FREELLMAPI_PUBLIC_URL=${FREELLMAPI_PUBLIC_URL}" )
  fi
  if [[ -n "${LLM_GATEWAY_SITE_DOMAIN:-}" ]]; then
    GW_ENV+=( -e "LLM_GATEWAY_SITE_DOMAIN=${LLM_GATEWAY_SITE_DOMAIN}" )
  fi
  log "身份网共享密钥已配置 → 网关可签发兄弟服务单点登录票据（值不打印）"
else
  log "身份网共享密钥未配置 → /api/auth/app-token 返回 503，兄弟服务免登不可用"
fi
# ── IDENTITY-ENV-INJECT:END ──

# ── INFRAPROXY-ENV-INJECT:BEGIN ──
# Infrastructure Proxy（基础设施查询代理）：两键原样注入（缺 MEMORA_URL 时
# config.go 会报错并保持关闭，不在此处代判）。
if [[ -n "${INFRASTRUCTURE_PROXY_ENABLED:-}" ]]; then
  GW_ENV+=( -e "INFRASTRUCTURE_PROXY_ENABLED=${INFRASTRUCTURE_PROXY_ENABLED}" )
fi
if [[ -n "${MEMORA_URL:-}" ]]; then
  GW_ENV+=( -e "MEMORA_URL=${MEMORA_URL}" )
fi
if [[ "${INFRASTRUCTURE_PROXY_ENABLED:-}" == "true" && -n "${MEMORA_URL:-}" ]]; then
  log "基础设施查询代理已启用：MEMORA_URL=${MEMORA_URL}（INFRASTRUCTURE_PROXY_ENABLED=true）"
else
  log "基础设施查询代理未启用（INFRASTRUCTURE_PROXY_ENABLED=${INFRASTRUCTURE_PROXY_ENABLED:-unset} MEMORA_URL=${MEMORA_URL:+set}）—— /api/v1/infrastructure/* 不挂载"
fi
# ── INFRAPROXY-ENV-INJECT:END ──

# ── AUTO-GENERATOR-INJECT:BEGIN ──
for setting in "${AUTO_GENERATOR_ENV[@]+"${AUTO_GENERATOR_ENV[@]}"}"; do
  GW_ENV+=(-e "$setting")
done
# ── AUTO-GENERATOR-INJECT:END ──

# ── AUTOLLM-ENV-INJECT:BEGIN ──
# Endpoint 非空才注入（与 buildAutoLLMCaller 契约一致：无 Endpoint = DisabledCaller）。
if [[ -n "${LLMGatewayAutoLLMEndpoint:-}" ]]; then
  GW_ENV+=( -e "LLMGatewayAutoLLMEndpoint=${LLMGatewayAutoLLMEndpoint}" )
  [[ -n "${LLMGatewayAutoLLMApiKey:-}" ]] && GW_ENV+=( -e "LLMGatewayAutoLLMApiKey=${LLMGatewayAutoLLMApiKey}" )
  [[ -n "${LLMGatewayAutoLLMModel:-}" ]] && GW_ENV+=( -e "LLMGatewayAutoLLMModel=${LLMGatewayAutoLLMModel}" )
  [[ -n "${LLMGatewayAutoLLMTimeout:-}" ]] && GW_ENV+=( -e "LLMGatewayAutoLLMTimeout=${LLMGatewayAutoLLMTimeout}" )
  [[ -n "${LLMGatewayAutoLLMMaxTokens:-}" ]] && GW_ENV+=( -e "LLMGatewayAutoLLMMaxTokens=${LLMGatewayAutoLLMMaxTokens}" )
  log "AutoLLM 分类兜底已启用：endpoint=${LLMGatewayAutoLLMEndpoint} model=${LLMGatewayAutoLLMModel:-} timeout=${LLMGatewayAutoLLMTimeout:-default}"
else
  log "AutoLLM 分类兜底未配置（LLMGatewayAutoLLMEndpoint 为空）—— 低置信度停留启发式"
fi
# ── MAINTAIN-ENV-INJECT:BEGIN ──
# 2026-11-23（211 遗留 L1）：运维服务接线。空 = 不接线（网关保持 legacy
# in-process handlers；/maintain-api/* 仍返回 503 maintain.not_configured）。
if [[ -n "${MAINTAIN_SERVICE_URL:-}" ]]; then
  GW_ENV+=( -e "MAINTAIN_SERVICE_URL=${MAINTAIN_SERVICE_URL}" )
  log "maintain 已接线：MAINTAIN_SERVICE_URL=${MAINTAIN_SERVICE_URL}（/maintain-api/* 反代；legacy /api/* 尽力迁移，404/401/403 回落到 in-process）"
else
  log "maintain 未接线（未发现可用的 maintain 服务）—— /maintain-api/* 仍返回 503 maintain.not_configured（设计内降级）"
fi
# ── MAINTAIN-ENV-INJECT:END ──

# ── AUTOUPDATE-ENV-INJECT:BEGIN ──
# 2026-12-06（自更新审计轮）：211 的自更新**检索面**接线。
# ★ 只注入两个键：发布源 + 检查间隔；不注入安装面（容器无 systemd，见 AUTOUPDATE-ENV-BLOCK）。
if [[ -n "${DD_UPDATE_SOURCE_URL:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_UPDATE_SOURCE_URL=${DD_UPDATE_SOURCE_URL}" )
  GW_ENV+=( -e "LLM_GATEWAY_UPDATE_CHECK_INTERVAL=${DD_UPDATE_CHECK_INTERVAL}" )
  log "自更新检索面已接线：LLM_GATEWAY_UPDATE_SOURCE_URL=${DD_UPDATE_SOURCE_URL}（间隔 ${DD_UPDATE_CHECK_INTERVAL}）"
  log "  ★ 安装面**有意不接线**：211 是容器形态（容器内无 systemctl、二进制在镜像内、运行身份非 root）"
  log "    ⇒ 升级动作走标准部署脚本（deploy-211.sh），不由网关自更新安装器执行。"
else
  log "自更新检索面未接线（发布源为空）—— 自动版本检查与提醒保持关闭（设计内降级）"
fi
# ── AUTOUPDATE-ENV-INJECT:END ──

if [[ -n "${LLM_GW_TEST_MODE_TOKEN:-}" ]]; then
  GW_ENV+=( -e "LLM_GW_TEST_MODE_TOKEN=${LLM_GW_TEST_MODE_TOKEN}" )
  log "X-Gw-Test-Mode mock/auto-only 已启用（token 已配，值不打印）"
fi
# ── PI-AGENT-ENV-INJECT:BEGIN ──
# 2026-11-18 PI 智能体开关注入（值沿用优先级见 PI-AGENT-ENV-BLOCK）。
# 日志只打「开没开/端点/模型」，密钥不进日志。
if [[ -n "${LLM_GATEWAY_USE_V2_PIPELINE:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_USE_V2_PIPELINE=${LLM_GATEWAY_USE_V2_PIPELINE}" )
fi
if [[ -n "${LLMGatewayPIErrorCollectorEnabled:-}" ]]; then
  GW_ENV+=( -e "LLMGatewayPIErrorCollectorEnabled=${LLMGatewayPIErrorCollectorEnabled}" )
fi
if [[ -n "${LLMGatewayPIErrorAnalysisEnabled:-}" ]]; then
  GW_ENV+=( -e "LLMGatewayPIErrorAnalysisEnabled=${LLMGatewayPIErrorAnalysisEnabled}" )
fi
if [[ -n "${LLMGatewayPIErrorAnalysisModel:-}" ]]; then
  GW_ENV+=( -e "LLMGatewayPIErrorAnalysisModel=${LLMGatewayPIErrorAnalysisModel}" )
fi
if [[ -n "${LLMGatewayPIErrorAnalysisTimeoutSec:-}" ]]; then
  GW_ENV+=( -e "LLMGatewayPIErrorAnalysisTimeoutSec=${LLMGatewayPIErrorAnalysisTimeoutSec}" )
fi
if [[ -n "${LLM_GATEWAY_ANALYSIS_BASE_URL:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_ANALYSIS_BASE_URL=${LLM_GATEWAY_ANALYSIS_BASE_URL}" )
fi
if [[ -n "${LLM_GATEWAY_ANALYSIS_API_KEY:-}" ]]; then
  GW_ENV+=( -e "LLM_GATEWAY_ANALYSIS_API_KEY=${LLM_GATEWAY_ANALYSIS_API_KEY}" )
fi
log "PI 智能体开关：v2_pipeline=${LLM_GATEWAY_USE_V2_PIPELINE:-off} collector=${LLMGatewayPIErrorCollectorEnabled:-off} analysis=${LLMGatewayPIErrorAnalysisEnabled:-off} model=${LLMGatewayPIErrorAnalysisModel:-} timeout=${LLMGatewayPIErrorAnalysisTimeoutSec:-default}s endpoint=${LLM_GATEWAY_ANALYSIS_BASE_URL:-none} key=$( [[ -n "${LLM_GATEWAY_ANALYSIS_API_KEY:-}" ]] && echo set || echo none )"
# ── PI-AGENT-ENV-INJECT:END ──
# ── AUTOLLM-ENV-INJECT:END ──

# ── 状态目录出容器（2026-10-13，对齐 211 机 DEPLOY-STANDARDS 总纲）──────
# /app/data（keystore/hotzone/attachments/backups/model-quality）与 /app/logs
# 原先落在容器层——每次部署 docker rm -f 即静默清空（keystore 丢=api key
# 快照/凭据状态回落，hotzone 与模型质量观测归零）。按 211 机总纲「容器是
# 空壳，数据在宿主 /opt/kaixuan/data」改为 bind mount。宿主目录为空且旧
# 容器还在时，先 docker cp 导出一次（迁移；旧容器被 rm 后此步自然跳过）。
# DB（acc-pg17→/opt/kaixuan/data/pg/acc-pg17）与 Redis（→/opt/kaixuan/data/
# redis）按本脚本「优先复用」口径本就落在宿主 bind，不在本块范围。
# 属主对齐容器内运行用户（uid 65532=llmgw）。
DD_GW_DATA_ROOT="${DD_GW_DATA_ROOT:-/opt/kaixuan/data/llm-gateway}"
# 挂载和替换网关候选槽之前，核对绑定并重新探测 211 的当前主槽。
# ★ 2026-12-22：先做入口自愈（主行不就绪 ⇒ 切到就绪槽；块里残留另一个槽端口
#   ⇒ 摘掉），再做绑定体检 —— 否则上一次被中断的部署会把这一次卡死在
#   「无法安全替换候选槽」（实测形态）。
dd_heal_upstream_slot_lines || warn "入口自愈未完成（见上方原因）—— 按现场形态继续"
dd_check_slot_binding
dd_require_211_live_primary

# ★ 双活自动收挂（2026-11-28 轮，取代 2026-11-27 的 die 拦截形态）：
#   常规蓝绿部署**不认识**双活 upstream——切流=改第一条主行端口，随后停「旧槽」
#   时副节点仍在接流 ⇒ 验收结论不可信。原修法是拦下 die（要求人工三步：
#   --stop-secondary → 部署 → --start-secondary）；实际使用中每轮部署都要人工
#   三步 ⇒ 用户指令改为**自动管理**：
#     ① 检测到双活态 ⇒ 先自动收副节点（dd_stop_secondary：先摘 nginx 行再停
#        容器，主槽不受影响）⇒ 引擎拿到的就是熟悉的单活 upstream；
#     ② 蓝绿部署主流程照常走；
#     ③ 完成标记（DD_DEPLOY_COMPLETED=1）**之前**自动重挂副节点
#        （dd_start_secondary：复用在役主槽镜像 + env 派生 + readyz 通过才挂
#        nginx 行）。放在完成标记之前 ⇒ 重挂失败 = 部署失败（exit guard 判
#        非 0），不会把「副节点没了」洗成成功；主槽已切流不受影响。
#   ⚠ 显式禁用形态保留：DD_AUTO_MANAGE_SECONDARY=0 ⇒ 回到 die 拦截形态
#     （给需要人工掌控时序的场合，如更换副节点配置时）。
#   --start-secondary / --stop-secondary 分派不经过此段（它们在参数分派后
#   自行 exit）。dd_dual_active_states 在此置位后，完成段读取它决定重挂。
DD_AUTO_MANAGE_SECONDARY="${DD_AUTO_MANAGE_SECONDARY:-1}"
DD_DUAL_ACTIVE_EXTRA="$(dd_dual_active_ports || true)"
# ★ 2026-12-22（中断演练轮）：**孤儿副节点**也要当双活形态处理。
#   形态：upstream 里**没有**副节点行，但副节点容器**还在跑**
#   （上一轮部署在「行已摘、容器未停」之间被中断留下的；defer 模式让这个窗口
#   更明显）。实测现场：upstream 只剩 8783、s 容器健康跑着但不接流量。
#   ⇒ 只看 upstream 行会漏判 ⇒ 部署不会收它、部署后也不会重挂它
#     ⇒ 站点**永久停在单活**（双活静默丢失）。
#   ⇒ 判据：upstream 有副节点行 **或** 副节点容器在跑 ⇒ 都按双活形态收+重挂。
_dd_secondary_orphan=0
# ★ 2026-12-23（12h 审计轮 D-01 修正）：★ 判据必须是「副节点容器**在跑**」，
#   不是「容器**存在**」——
#   `docker inspect --type container` 对 **exited** 容器同样返回 0（实测），
#   而 `--stop-secondary`（运维显式「收缩回单活」）**故意保留容器**
#   （见 dd_stop_secondary 的「容器保留，可 docker start 应急」日志）
#   ⇒ 停用之后的下一次常规部署会把那个**已停用**的副节点误判成
#   「上次部署中断遗留的孤儿副节点」⇒ 自动收 + 部署 + **重挂**副节点
#   ⇒ 运维「收缩回单活」的意图被**静默反转**（并额外多占 10 条 PG 连接）。
#   ⇒ 与 dd_start_secondary 的既有判据（:3104）同款：存在 **且** .State.Running=true。
if dd_secondary_active >/dev/null 2>&1 &&
  [[ "$(docker inspect --type container -f '{{.State.Running}}' "$DD_SECONDARY_CONTAINER" 2>/dev/null)" == "true" ]]; then
  _dd_secondary_orphan=1
fi
if [[ -n "$DD_DUAL_ACTIVE_EXTRA" || "$_dd_secondary_orphan" == "1" ]]; then
  if [[ "$DD_AUTO_MANAGE_SECONDARY" == "1" ]]; then
    if [[ -n "$DD_DUAL_ACTIVE_EXTRA" ]]; then
      log "检测到双活形态（副节点端口：${DD_DUAL_ACTIVE_EXTRA}）⇒ 自动收副节点后部署，成功后自动重挂"
    else
      log "检测到**孤儿副节点**（容器在跑但 upstream 无副节点行 ⇒ 上次部署中断遗留）⇒ 自动收副节点后部署，成功后自动重挂"
    fi
    # ★ 2026-12-22（审计修正）：标志**必须在破坏性动作之前**置位。
    #   原写法是 `dd_stop_secondary; DD_DUAL_ACTIVE_WAS_ACTIVE=1` ⇒ 若在两者之间
    #   被中断（或 dd_stop_secondary 中途 die），标志仍为 0 ⇒ EXIT trap 的收尾
    #   自愈**不会补挂副节点** ⇒ 站点静默退化为单活，而部署报失败。
    #   ⇒ 先置位；dd_stop_secondary 若明确失败再清零（此时副节点多半还在）。
    DD_DUAL_ACTIVE_WAS_ACTIVE=1
    # ★ 2026-12-22（提速轮）：`defer` ⇒ 排空等待转后台，主流程同时做迁移/起槽，
    #   切流前再 join（净省 ~50s，长连接仍不被硬切）。
    if ! dd_stop_secondary defer; then
      warn "收副节点未完全成功 —— 补挂标志保持置位（收尾自愈会尝试补挂）"
    fi
    # 收副节点后 upstream 必须回到单活（只有 a/b 槽端口）；若仍有残留行，
    # 引擎的槽位判定照旧按第一条主行走，但这里如实提示。
    _dd_resid="$(dd_dual_active_ports || true)"
    [[ -n "$_dd_resid" ]] && warn "收副节点后 upstream 仍有非槽位端口行（${_dd_resid}）—— 蓝绿引擎按第一条主行切流"
  else
    die "nginx upstream ${DD_NGINX_UPSTREAM} 处于【双活形态】（主行之外还有副节点端口：${DD_DUAL_ACTIVE_EXTRA}）——DD_AUTO_MANAGE_SECONDARY=0 时常规部署会破坏双活语义（切流只改第一条主行，随后停「旧槽」时副节点仍在接流，发布验收结论不可信）。
      两条路径（按需选择）：
        · 默认（自动）：去掉本覆盖，脚本自动「收副节点 → 部署 → 重挂副节点」；
        · 人工：bash scripts/deploy-211.sh --stop-secondary → 常规部署 → bash scripts/deploy-211.sh --start-secondary。"
  fi
fi
mkdir -p "$DD_GW_DATA_ROOT/data" "$DD_GW_DATA_ROOT/logs"
# ★ 2026-12-22（提速轮）：原先这里是 `chown -R 65532:65532 "$DD_GW_DATA_ROOT"`
#   —— **全量递归**整个数据根。
#   实测（211 真库，2026-12-22）：数据根有 **3,344,108 个条目**，单是一次
#   `find` 遍历就要 **72s**（sys 57s）⇒ 每次部署白付一分钟级的 syscall 遍历，
#   而这些属主**早已全部正确**（顶层已是 65532:65532；容器内新建的文件天然
#   同属主，因为容器以 uid 65532 运行）⇒ ⇒ 这段是纯粹的空转。
#   （这正是「部署慢」里那段**无任何日志输出**的 69s 静默：既不是 docker load
#    ——实测 load 只花 6s——也不是 DB 修订重放。）
#   ⇒ 改为：**只 chown 顶层目录**（非递归）；仅当顶层属主**不对**时才递归修一次。
#   ⇒ 逃生舱：DD_CHOWN_DATA_ROOT=full 强制每次全量递归（需要修历史遗留的
#     异属主文件时用；日常部署不要开）。
_dd_chown_mode="${DD_CHOWN_DATA_ROOT:-top}"
_dd_root_uid="$(stat -c '%u' "$DD_GW_DATA_ROOT" 2>/dev/null || printf '')"
if [[ "$_dd_chown_mode" == "full" ]]; then
  log "数据根属主：全量递归 chown（DD_CHOWN_DATA_ROOT=full）…"
  chown -R 65532:65532 "$DD_GW_DATA_ROOT" 2>/dev/null || true
elif [[ "$_dd_root_uid" == "65532" ]]; then
  log "数据根顶层属主已是 65532 ⇒ 跳过全量递归 chown（省 ~60s 的百万级条目遍历；确需全量修正用 DD_CHOWN_DATA_ROOT=full）"
  chown 65532:65532 "$DD_GW_DATA_ROOT" 2>/dev/null || true
else
  log "数据根顶层属主是 ${_dd_root_uid:-<未知>}（期望 65532）⇒ 递归修正一次"
  chown -R 65532:65532 "$DD_GW_DATA_ROOT" 2>/dev/null || true
fi

# ── 迁移腿（2026-10-14 r1030）：网关容器启动前重放 DB 修订序列 ──────────
# deploy-seamless（245/154）自带 deploy_apply_pending_migrations；本脚本原先
# 缺这一腿——从别机 dump 恢复的库（如 acc-pg17 ← mac pg18 dump）停在旧迁移
# 位（实测 schema_migrations 止于 851），新网关 boot 探测 `_request_logs_hot`
# （迁移 860 改名后的家族名）失败 → 静默降级 lite（readyz 的 mode 字段是唯
# 一肉眼判据）。序列幂等（already applied 无操作、健康路径零 DDL），故每次
# 部署无脑重放是安全默认。
#
# ★ 位置（2026-10-20 211 502 事故收口）：本腿**前移到退役旧容器之前**。
# 迁移是幂等的前向 DDL，154/245 家族同样是「切流前迁移」；放在退役之前 ⇒
# 迁移失败时旧容器还在服务（旧二进制对着已迁移的库），不会把「迁移失败」
# 放大成「服务下线」。
REVISION_SEQ="$DD_REVISION_SEQ"
if [[ -f "$REVISION_SEQ" ]]; then
  log "重放 DB 修订序列（幂等）→ ${PG_CONTAINER}/${DD_PG_DB}"
  DATABASE_URL="$DB_URL" \
  LLM_GATEWAY_PSQL_TRANSPORT=container \
  LLM_GATEWAY_PG_CONTAINER="$PG_CONTAINER" \
  LLM_GATEWAY_PG_USER="${LLM_GATEWAY_PG_USER:-$PG_USER}" \
  LLM_GATEWAY_PG_PASSWORD="$PG_PASS" \
  LLM_GATEWAY_PG_DATABASE="$DD_PG_DB" \
    bash "$REVISION_SEQ" || die "DB 修订序列失败——直接启动会降级 lite，先修库再部署"
else
  echo "warning: apply-db-revision-sequence.sh 不在场，跳过迁移重放" >&2
fi

# ── 候选 SQL 函数依赖硬门（2026-10-28 211 routing_schema_error 事故）──────
# provider/client.go 的候选查询以 CROSS JOIN LATERAL 调用 public 下的 DB 函数
# （recent_success_rate / recent_cache_hit_rate…）。「二进制已引用、库未建
# 函数」的切流 = 全站 500：当晚 211 部署序列漏登记 915 ⇒ 函数从未建 ⇒
# 每个 /v1/chat/completions 都 42883。此门在迁移重放之后、起候选容器之前：
#   ① 从**本次要部署的树**的 client.go 里提取全部 LATERAL 函数引用；
#   ② 逐个核对 pg_proc 里存在同名重载（缺 = die，旧槽仍在服务，损失为零）；
#   ③ 对每个引用做一次 NULL 实参 smoke 调用——LANGUAGE sql 的函数体在
#      CREATE 时已校验表引用，但真调用 additionally 把它 plan 一遍，
#      「建得起来但调用即炸」的形态在这里当场现形。
# 注意：这是「切流前」硬门；boot 侧另有 db.ensureRecentCacheHitRate 自愈
# （rsr 同款防线），两层叠加后「库没函数 + 二进制引用它」不可能再上流量。
dd_verify_candidate_fn_deps() {
  local client_go="${DD_REPO_ROOT}/provider/client.go"
  local seg fn argc n nulls q cnt
  if [[ ! -f "$client_go" ]]; then
    warn "provider/client.go 不在场（${client_go}），跳过候选函数依赖门"
    return 0
  fi
  # 提取 'CROSS JOIN LATERAL fn(args)' 的完整调用（fn 名 + 实参元数——
  # smoke 要按调用点元数造 NULL 实参；当前调用点无嵌套括号，形态由
  # provider 的 shape 测试钉住）。
  local -a found=()
  while IFS='|' read -r fn argc; do
    [[ -n "$fn" ]] && found+=("${fn}|${argc}")
  done < <(grep -oE 'CROSS JOIN LATERAL [a-z_]+\([^)]*\)' "$client_go" | \
           sed -e 's/^CROSS JOIN LATERAL //' | awk -F'[(]' '{
             fn = $1; sub(/\)$/, "", $2);
             n = 1; if ($2 == "") n = 0; else n = gsub(/,/, ",", $2) + 1;
             print fn "|" n }' | sort -u)
  if [[ ${#found[@]} -eq 0 ]]; then
    warn "client.go 里没有 CROSS JOIN LATERAL 函数引用（形态变了？）—— 候选函数依赖门空转"
    return 0
  fi
  local entry
  for entry in "${found[@]}"; do
    fn="${entry%%|*}"; argc="${entry##*|}"
    # 存在性：public 下必须有同名函数（≥1 行）。
    q="SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = '${fn}'"
    cnt="$(docker exec -e PGPASSWORD="${PG_PASS:-unused}" "$PG_CONTAINER" \
      psql -X -Atqc "$q" -h 127.0.0.1 -p 5432 -U "${PG_USER:-postgres}" -d "${DD_PG_DB}" 2>&1)" \
      || die "候选函数依赖门：psql 探测 ${fn} 失败（${cnt}）—— 旧槽仍在服务，先修库"
    [[ "$cnt" =~ ^[0-9]+$ && "$cnt" -ge 1 ]] || \
      die "候选函数依赖门：public.${fn} 不在库里（psql 计数='${cnt}'）—— 候选查询会整条 42883 ⇒ 100% 流量 500（2026-10-28 211 事故形态）。旧槽仍在服务；先把迁移补齐再部署"
    # smoke：按调用点元数造 NULL 实参调用，必须不报错（空窗语义 = 无行，安全）。
    nulls=""
    if (( argc > 0 )); then
      nulls="NULL"; n=1
      while (( n < argc )); do nulls="${nulls}, NULL"; ((n++)); done
    fi
    if ! docker exec -e PGPASSWORD="${PG_PASS:-unused}" "$PG_CONTAINER" \
      psql -X -Atqc "SELECT * FROM public.${fn}(${nulls})" \
        -h 127.0.0.1 -p 5432 -U "${PG_USER:-postgres}" -d "${DD_PG_DB}" >/dev/null 2>&1; then
      die "候选函数依赖门：public.${fn}(${nulls}) smoke 调用失败—— 函数体可能引用了不存在的关系（首调 42P01 与「上游全挂」同形）或调用元数对不上。旧槽仍在服务；先修函数体再部署"
    fi
    log "候选函数依赖门：public.${fn} 存在且 smoke 通过（argc=${argc}）"
  done
}
dd_verify_candidate_fn_deps

# ── 蓝绿：确定本次的活跃槽与候选槽 ─────────────────────────────────────
# 活跃槽 = 状态文件记录的槽（缺省 a）；候选槽 = 另一个。
# ⚠ 顺序是硬要求：**槽位判定与全部输入判定（前端新鲜度、迁移重放）都必须在
# 任何破坏性动作之前**；旧槽此时仍在服务，旧槽的容器与种子目录本轮全程不动。
DD_ACTIVE_SLOT="$(dd_active_slot)"
if [[ "$DD_ACTIVE_SLOT" == "a" ]]; then DD_CANDIDATE_SLOT="b"; else DD_CANDIDATE_SLOT="a"; fi
DD_CANDIDATE_CONTAINER="$(dd_container_name "$DD_CANDIDATE_SLOT")"
DD_CANDIDATE_PORT="$(dd_slot_port "$DD_CANDIDATE_SLOT")"
DD_ACTIVE_CONTAINER="$(dd_container_name "$DD_ACTIVE_SLOT")"
DD_ACTIVE_PORT_NOW="$(dd_slot_port "$DD_ACTIVE_SLOT")"
log "蓝绿槽位：活跃=${DD_ACTIVE_SLOT}(端口 ${DD_ACTIVE_PORT_NOW}) → 候选=${DD_CANDIDATE_SLOT}(端口 ${DD_CANDIDATE_PORT})"

# ── configs 随部署种子（2026-10-14）────────────────────────────────────
# 镜像不含 configs/（sensitive_patterns.yaml 缺失时网关回落内置脱敏集，
# 与宿主机部署行为不一致）；docker cp 进容器层则 docker rm -f 即丢。
# 改为宿主 bind（只读），每次部署以仓库文件为准覆盖种子。
# 用 DD_REPO_ROOT（脚本顶部已解析），禁止再 $(cd "$(dirname "$0")/..")——
# docker build 段可能已 cd 走 cwd，相对 scripts/.. 会 No such file（2026-10-15 实测）。
DD_CONFIGS_SRC="${DD_CONFIGS_SRC:-$DD_REPO_ROOT/configs}"
mkdir -p "$DD_GW_DATA_ROOT/configs"
for _cfg in sensitive_patterns.yaml sensitive_words.json; do
  if [[ -f "$DD_CONFIGS_SRC/$_cfg" ]]; then
    cp -f "$DD_CONFIGS_SRC/$_cfg" "$DD_GW_DATA_ROOT/configs/$_cfg"
  else
    echo "warning: $DD_CONFIGS_SRC/$_cfg 不存在，容器将回落内置默认集" >&2
  fi
done
chown -R 65532:65532 "$DD_GW_DATA_ROOT/configs" 2>/dev/null || true

# ── Web 前端随部署种子（2026-10-15）：root SPA + /m 移动端 + 版本元数据 ──
# 网关从 cfg.StaticDir（env LLM_GATEWAY_STATIC_DIR，默认探 cwd 下的
# web/dist/index.html）挂 admin SPA，从 MOBILE_WEB_DIST 挂 /m 移动端，
# 从 version.json 读版本元数据——三者镜像里都没有，root 只会回落版本 JSON。
# 与 configs 同款治理：宿主 bind 只读，每次部署以仓库（部署机预构建）为准
# 覆盖种子。
#
# 2026-10-15 审计 P1 收口：本段原先只 warn 不拒绝，搬运链路通了但「产物是新的 /
# 构建成功 / 缺失要失败」三件事一条没闭环，于是——
#   ① dist 缺失时 rm -rf 不执行，上一版 SPA 继续被挂载 = **无声前端回滚**；
#   ② dist 陈旧时照样种子化，部署照样绿；
#   ③ 就绪只探 /readyz 与 /healthz、不探 /，以上两类都不会让部署失败。
# deploy-local.sh 对同一形态是硬失败（2026-10-11 2538 白页事故收口）。此处对齐
# 同一口径，同时保留「纯 API 形态」逃生舱：DD_ALLOW_STALE_WEB=1。
DD_WEB_DIST_SRC="${DD_WEB_DIST_SRC:-$DD_REPO_ROOT/web/dist}"
DD_MOBILE_DIST_SRC="${DD_MOBILE_DIST_SRC:-$DD_REPO_ROOT/web-mobile/dist}"
DD_ALLOW_STALE_WEB="${DD_ALLOW_STALE_WEB:-0}"

# seed_web_dist <dist 目录> <源码目录> <标签>
# 判定（存在性 + 新鲜度）复用 dd_check_web_dist —— 与部署机侧前置门、
# 211 本机侧前置门是**同一份规则**，避免三处口径漂移。本函数只回答
# 「这份产物能不能用」；搬运在下面单独做。
#   0 陈旧且 DD_ALLOW_STALE_WEB≠1 → 拒绝
#   1 陈旧且 DD_ALLOW_STALE_WEB=1  → 放行（仍会种子化这份旧产物）
#   2 缺失且 DD_ALLOW_STALE_WEB=1  → 纯 API 形态（不挂载前端）
#   3 缺失但上一轮种子还在            → 无逃生舱，直接拒绝
# 两个前端都通过校验后，才替换候选容器和它的挂载产物。
seed_web_dist() {
  local _dist="$1" _src="$2" _label="$3" _code
  _code=0
  dd_check_web_dist "$_dist" "$_src" "$_label" || _code=$?
  case "$_code" in
    0)
      return 0
      ;;
    1)
      if [[ "$DD_ALLOW_STALE_WEB" != "1" ]]; then
        dd_fail "$DD_WEB_CHECK_ERR"
      fi
      warn "${DD_WEB_CHECK_ERR}（$DD_ALLOW_STALE_WEB=1：放行并照常种子化这份旧产物）"
      return 0
      ;;
    2)
      if [[ "$DD_ALLOW_STALE_WEB" != "1" ]]; then
        dd_fail "$DD_WEB_CHECK_ERR"
      fi
      warn "${DD_WEB_CHECK_ERR}（$DD_ALLOW_STALE_WEB=1：按纯 API 形态继续，本次不挂载前端）"
      return 1
      ;;
    *)
      dd_fail "$DD_WEB_CHECK_ERR"
      ;;
  esac
}

seed_web_dist "$DD_WEB_DIST_SRC" "$DD_REPO_ROOT/web/src" "web" && GW_WEB_DIST_OK=1 || GW_WEB_DIST_OK=0
seed_web_dist "$DD_MOBILE_DIST_SRC" "$DD_REPO_ROOT/web-mobile/src" "web-mobile" && GW_MOBILE_DIST_OK=1 || GW_MOBILE_DIST_OK=0
# ★ 2026-12-22：替换候选槽前再自愈一次（幂等）——上一次中断留下的双槽残留行
#   会让 dd_remove_inactive_slot 的「在役槽保护」拒绝，从而把部署卡死在这里。
dd_heal_upstream_slot_lines || warn "替换候选槽前的入口自愈未完成（见上方原因）"
# ★ 2026-12-22：候选槽退役先用严判据；★ **候选槽与在役槽同构建**时严判据的
#   「版本身份不同」永远不成立（实测：中断演练后候选槽 b 与在役槽 a 同构建 ⇒
#   被拒 ⇒ 残留占着 8783 ⇒ 下一次部署就在这里 FATAL「无法安全替换候选槽 b」）
#   ⇒ 严判据不适用时改走**候选槽专用退役**（判据：不在 upstream + 不是主槽端口）。
if ! dd_remove_inactive_slot "$DD_CANDIDATE_CONTAINER" "$DD_CANDIDATE_PORT"; then
  dd_force_retire_candidate_slot "$DD_CANDIDATE_CONTAINER" "$DD_CANDIDATE_PORT" \
    || die "无法安全替换候选槽 ${DD_CANDIDATE_SLOT}"
fi

mkdir -p "$DD_GW_DATA_ROOT/web/$DD_CANDIDATE_SLOT" "$DD_GW_DATA_ROOT/web-mobile/$DD_CANDIDATE_SLOT"
GW_MOUNTS=(
  -v "${DD_GW_DATA_ROOT}/data:/app/data"
  -v "${DD_GW_DATA_ROOT}/logs:/app/logs"
  -v "${DD_GW_DATA_ROOT}/configs:/app/configs:ro"
)
# ★ 2026-11-23（211 生产告警修复）：挂载宿主机的 zoneinfo 到容器。
# 网关镜像里**没有** tzdata（/usr/share/zoneinfo 目录不存在）⇒ 容器内
# time.LoadLocation("Asia/Shanghai") 必然失败 ⇒ 启动日志恒两条 WARN：
#   settings: configured timezone invalid, falling back to default
#   settings: LoadLocation failed, falling back to default timezone
# ⇒ 只注入 TZ=Asia/Shanghai 是**假修复**（TZ 只是环境变量，zoneinfo 才是
# 数据源）—— 必须同时给容器可读的 zoneinfo。
#
# 优雅降级：宿主机没有 zoneinfo 时不挂载（网关回退 UTC，与今天行为一致，
# 不引入新的失败面）；有则挂载，两个路径都只读。
if [[ -f /usr/share/zoneinfo/Asia/Shanghai ]]; then
  GW_MOUNTS+=( -v /usr/share/zoneinfo:/usr/share/zoneinfo:ro )
  log "时区: 已挂载宿主机 zoneinfo（容器内 Asia/Shanghai 可用）"
else
  log "⚠ 时区: 宿主机无 /usr/share/zoneinfo/Asia/Shanghai ⇒ 不挂载 ⇒ 容器内回退 UTC（如需 Asia/Shanghai 请在宿主机安装 tzdata）"
fi
GW_WEB_ENV=()
# ⚠ 种子目录是**候选槽专属**的（web/<slot>/dist）：旧槽的目录本轮完全不碰。
# 这正是「回退不需要还原种子」的原因 —— 旧槽的 SPA/版本戳原样还在它自己的
# 目录里，不会出现「旧二进制 + 新 SPA」的错配组合。
if [[ "$GW_WEB_DIST_OK" == "1" ]]; then
  rm -rf "$DD_GW_DATA_ROOT/web/$DD_CANDIDATE_SLOT/dist"
  cp -R "$DD_WEB_DIST_SRC" "$DD_GW_DATA_ROOT/web/$DD_CANDIDATE_SLOT/dist"
  chown -R 65532:65532 "$DD_GW_DATA_ROOT/web/$DD_CANDIDATE_SLOT" 2>/dev/null || true
  GW_MOUNTS+=( -v "${DD_GW_DATA_ROOT}/web/$DD_CANDIDATE_SLOT/dist:/app/web/dist:ro" )
  GW_WEB_ENV+=( -e "LLM_GATEWAY_STATIC_DIR=/app/web/dist" )
  log "admin SPA 种子: web/dist → ${DD_GW_DATA_ROOT}/web/$DD_CANDIDATE_SLOT/dist（槽 ${DD_CANDIDATE_SLOT}）"
fi
if [[ "$GW_MOBILE_DIST_OK" == "1" ]]; then
  rm -rf "$DD_GW_DATA_ROOT/web-mobile/$DD_CANDIDATE_SLOT/dist"
  cp -R "$DD_MOBILE_DIST_SRC" "$DD_GW_DATA_ROOT/web-mobile/$DD_CANDIDATE_SLOT/dist"
  chown -R 65532:65532 "$DD_GW_DATA_ROOT/web-mobile/$DD_CANDIDATE_SLOT" 2>/dev/null || true
  GW_MOUNTS+=( -v "${DD_GW_DATA_ROOT}/web-mobile/$DD_CANDIDATE_SLOT/dist:/app/web-mobile/dist:ro" )
  GW_WEB_ENV+=( -e "MOBILE_WEB_DIST=/app/web-mobile/dist" )
  log "移动端 SPA 种子: web-mobile/dist → ${DD_GW_DATA_ROOT}/web-mobile/$DD_CANDIDATE_SLOT/dist（槽 ${DD_CANDIDATE_SLOT}）"
fi
mkdir -p "$DD_GW_DATA_ROOT/version"
DD_CANDIDATE_BUILD_SEQ=""
if [[ -f "$DD_REPO_ROOT/version.json" ]]; then
  cp -f "$DD_REPO_ROOT/version.json" "$DD_GW_DATA_ROOT/version/$DD_CANDIDATE_SLOT.json"
  # 仓库 version.json 的戳来自最近一次 154/245/本地部署（或提交时的旧值），
  # 不是本次 211 构建；有 DD_BUILD_SHA 时改写成 <tag>-<sha>-<date>-<target>。
  # ⚠ 改写的是**本槽的副本**（version/<slot>.json）：槽位隔离后旧槽的版本戳
  #   不能被本轮改掉（那会让仍在服务/可回滚的旧槽的 /version 说谎）。
  #   ⚠ 2026-10-20 修：原实现改写的是 $DD_GW_DATA_ROOT/version.json（**没被挂载
  #   的另一个路径**）且 python 只传了 2 个参数却读 sys.argv[3] ⇒ IndexError
  #   被 `|| warn` 吞掉 ⇒ 版本戳实际从未被改写。
  if [[ -n "${DD_BUILD_SHA:-}" ]]; then
    # ★ L434 轮（owner 决策 2026-12-16）：★ 目标机**不再自增** build_seq ★
    #   号由**部署机**全局统一取好后经 DD_BUILD_SEQ 下发（--via 路径）：
    #   · 同一构建 ⇒ 三端同号；新构建 ⇒ 全局 +1；探测不到任一端 ⇒ 部署机侧就拒绝。
    #   ★ 本块拿不到 DD_BUILD_SEQ ⇒ **fail-closed**（宁可不部署，也不要产出一份
    #     「序号来源不明」的生产槽 ⇒ 那会让 /version 的 build_seq 与 245/154 不可比，
    #     正是本轮要根除的「一个部署一个序号」）。
    #   ★ 出路：① 从部署机跑 scripts/deploy-211.sh（--via 自动取号）；
    #           ② 显式 export DD_BUILD_SEQ=<号>（★ 运维声明的号 ★）。
    #
    #   ★ 历史（★ 已被上面取代，留痕勿复活 ★）：2026-10-31 起本块在**目标机**上
    #     base = max(种子, 对侧槽, 目标机 floor) + 1 ⇒ 与部署机计数器互不可见
    #     （2026-11-06 实录：211=2957 vs 245/154=2938）。
    case "${DD_BUILD_SEQ:-}" in
      ''|*[!0-9]*)
        dd_fail "目标机侧没有全局 build_seq（DD_BUILD_SEQ 未下发或非法）⇒ 拒绝部署。★ 序号必须由部署机全局统一取号 ★。出路：① 从部署机跑 scripts/deploy-211.sh（--via 自动取号）；② 显式 export DD_BUILD_SEQ=<号>（运维声明）。"
        ;;
    esac
    if ! DD_CANDIDATE_BUILD_SEQ="$(python3 - "$DD_GW_DATA_ROOT/version/$DD_CANDIDATE_SLOT.json" "$DD_BUILD_SHA" "$DD_TARGET" \
      "$DD_GW_DATA_ROOT/version/$DD_ACTIVE_SLOT.json" \
      "${LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR:-$HOME/.llm-gateway-go}/build_seq.floor" \
      "$DD_BUILD_SEQ" <<'PY'
import json, os, sys, time
path, sha, target, other, floor_file, override = sys.argv[1:7]

def read_seq(p, as_json):
    try:
        if as_json:
            return int(json.load(open(p)).get("build_seq") or 0)
        return int(open(p).read().strip() or 0)
    except Exception:
        return 0

# floor 持锁段只有 read/compute/write 三步毫秒级；mkdir 原子锁 + 60s 崩溃接管，
# 有界等待后降级（同 bump-version.sh：防护失效不阻塞部署）。
#
# ★ 2026-11-01（12h 审计轮）：**读必须在锁内**。
#   原实现把 `base = max(read_seq(...))` + `new_seq = base + 1` 放在**拿锁之前**
#   ⇒ 读-改-写被拆成「锁外读 + 锁内写」⇒ 不是临界区 ⇒ N 个并发部署全部读到
#   同一个旧 floor、算出同一个 new_seq、写出同一个 floor ⇒ **撞号**
#   （实测：6 路并发全部拿到 build_seq 101，floor 仍是 101）。
#   ⇒ 修法：把 floor 的**读**也移进锁内（种子/对侧槽的读留在锁外无妨——
#   它们不是共享计数器，floor 才是唯一需要串行化的那个）。
#   ⇒ 照 scripts/bump-version.sh 的形态（先 acquire 再 read）走。
hold = floor_file + ".hold"
got_hold = False
deadline = time.time() + 3
while True:
    try:
        os.makedirs(os.path.dirname(floor_file), exist_ok=True)
        os.mkdir(hold)
        got_hold = True
        break
    except FileExistsError:
        try:
            if time.time() - os.path.getmtime(hold) > 60:
                import shutil
                shutil.rmtree(hold, ignore_errors=True)
                continue
        except OSError:
            pass
        if time.time() > deadline:
            sys.stderr.write("deploy: build_seq floor 锁等待超时，降级无 floor 模式\n")
            break
        time.sleep(0.05)
    except OSError as e:
        # ★ 目录不可写等非「已存在」类失败 ⇒ 走「无 floor 模式」降级，
        # 而不是让整个 python 块崩掉（崩掉 ⇒ 连 version.json 的 sha/date 都不改写）。
        sys.stderr.write("deploy: build_seq floor 锁不可用（%s），降级无 floor 模式\n" % e)
        break

forced = int(override) if override.isdigit() and int(override) > 0 else 0

if got_hold:
    try:
        # ★ 锁内读 floor —— 这是 2026-11-01 修的关键（原来在锁外）。
        floor_seq = read_seq(floor_file, False)
        base = max(read_seq(path, True), read_seq(other, True), floor_seq)
        # ★ L434：号由部署机全局下发 ⇒ **权威值是 forced**（同构建复用 / 全局 +1
        #   都已在部署机侧判完）；无下发时才回落到本机 base+1（★ 正常路径走不到，
        #   因为上面的 bash 门已 fail-closed ★）。
        new_seq = forced if forced > 0 else base + 1
        # floor 只增不减：即使 forced 低于本机 base（复用旧号），也不把 floor 拉回去。
        with open(floor_file, "w") as f:
            f.write("%d\n" % max(floor_seq, new_seq))
    except Exception as e:
        sys.stderr.write("deploy: build_seq floor 不可写（%s），降级无 floor 模式\n" % e)
        base = max(read_seq(path, True), read_seq(other, True))
        new_seq = forced if forced > 0 else base + 1
    finally:
        import shutil
        shutil.rmtree(hold, ignore_errors=True)
else:
    # 无 floor 模式（锁拿不到 / 锁不可用）：号仍以部署机下发的为准。
    base = max(read_seq(path, True), read_seq(other, True))
    new_seq = forced if forced > 0 else base + 1

v = json.load(open(path))
date = time.strftime("%Y%m%d")
# ★ 版本串末段必须是**发布序号**，不是目标机号（2026-12-06 自更新审计轮修）。
#
#   三端约定统一为 "<tag>-<sha>-<date>-<seq>"：
#     · systemd 形态（245/154）＝ scripts/bump-version.sh 的 NEW_VERSION；
#     · docker 形态（211）＝ 本块。
#   ★ 为什么 docker 路径原来写的是 target：target 同样是**纯数字**
#     （211 / 245 / 154），⇒ autoupdate/version.go#splitBuildTag 按
#     「末段纯数字 ⇒ 该段是发布序号」判别时，会把 **211（目标机号）**
#     读成 build_seq=211（211 真机实测 build_seq 其实是 3420）
#     ⇒ 同一个版本身份在两套计数器之间被误读，跨环境版本不可比。
#   ★ 目标机号在 version.json 里另有 "target" 字段承载（不必挤进版本串）。
v.update(git_sha=sha, build_date=date, target=target, build_seq=new_seq,
         version="%s-%s-%s-%s" % (v.get("git_tag", "dev"), sha, date, new_seq))
json.dump(v, open(path, "w"), indent=2)
print("build_seq: %d（本机 base=%d；来源=%s；floor=%s）" % (
    new_seq, base,
    "部署机全局下发" if forced > 0 else "本机回落 base+1",
    "locked" if got_hold else "degraded"), file=sys.stderr)
print(new_seq)
PY
    )"; then
      [[ "$DD_TARGET" != "211" ]] || dd_fail "候选槽版本种子改写失败"
      warn "version.json 改写失败，沿用仓库原戳"
    fi
  fi
  chown 65532:65532 "$DD_GW_DATA_ROOT/version/$DD_CANDIDATE_SLOT.json" 2>/dev/null || true
  GW_MOUNTS+=( -v "${DD_GW_DATA_ROOT}/version/$DD_CANDIDATE_SLOT.json:/app/version.json:ro" )
  log "版本元数据种子: version.json（$(python3 -c "import json;v=json.load(open('$DD_GW_DATA_ROOT/version/$DD_CANDIDATE_SLOT.json'));print(v.get('version','?'),'build_seq='+str(v.get('build_seq','?')))" 2>/dev/null || echo '?')）"
else
  [[ "$DD_TARGET" != "211" ]] || dd_fail "候选槽版本种子缺失（$DD_REPO_ROOT/version.json）"
  echo "warning: $DD_REPO_ROOT/version.json 缺失，/version 将显示 dev/unknown" >&2
fi
# ${arr[@]+…} 惯用法：GW_WEB_ENV 可能为空（dist 全缺），bash 3.2 在 set -u 下
# 直接 "${空数组[@]}" 会报 unbound variable
GW_ENV+=( ${GW_WEB_ENV[@]+"${GW_WEB_ENV[@]}"} )

# ── ★ 2026-11-07 env 参数尺寸守卫（E2BIG 提前失败）───────────────────────
# Linux execve 的单参数上限 MAX_ARG_STRLEN=128KB：任何一条 `-e K=V` 超过它，
# docker 直接 "Argument list too long"（候选槽起不来、蓝绿 abort，且报错点离
# 真凶隔了整个 GW_ENV 组装段）。这里提前点名超限的键 ⇒ 一次给出可诊断错误。
# 阈值取 100000（<128KB，留余量）。
# ★ 计数口径＝**字节**（第 50 增量 F-12）：MAX_ARG_STRLEN 按**字节**算，而
#   bash `${#var}` 在 UTF-8 locale 下按**字符**算 —— 5 万个中文=15 万字节
#   仍会被 ${#}=5 万放行，守卫被绕过（审计 C3a 实测）。`wc -c` 恒为字节。
for _e in "${GW_ENV[@]+"${GW_ENV[@]}"}"; do
  _e_len=$(printf '%s' "$_e" | wc -c | tr -d '[:space:]')
  if (( _e_len > 100000 )); then
    dd_fail "GW_ENV 单条参数 ${_e_len} 字节超过 100KB 上限（键=${_e%%=*}…）：很可能是 env 值被逐层转义累积（%q 读-写不对称）——修值源头后重跑，不要调大本阈值硬闯 execve 上限"
  fi
done
unset _e _e_len

# ── 起候选槽容器（旧槽继续服务 ⇒ 零停机）────────────────────────────────
# 候选槽占用的是**另一个端口**（槽位与端口绑定），所以两个容器可以并存；
# 流量仍由 nginx upstream 指向旧槽，直到切流那一步。
docker run -d --name "$DD_CANDIDATE_CONTAINER" --restart unless-stopped \
  --security-opt=no-new-privileges:true \
  --cap-drop=ALL \
  --cap-add=NET_BIND_SERVICE \
  --read-only=true \
  --tmpfs /tmp:noexec,nosuid,nodev,size=100m \
  --network "$DD_NETWORK" \
  -p "${DD_CANDIDATE_PORT}:8781" \
  "${GW_MOUNTS[@]}" \
  "${GW_ENV[@]}" \
  "$DD_GW_IMAGE" >/dev/null || dd_fail "候选槽容器启动失败（槽 ${DD_CANDIDATE_SLOT}，端口 ${DD_CANDIDATE_PORT}）"
DD_CANDIDATE_CREATED=1
log "候选槽已起：${DD_CANDIDATE_CONTAINER} @ ${DD_CANDIDATE_PORT}（Nginx 尚未切流）"

# =============================================================================
# 就绪验证
# =============================================================================
log "等待网关就绪 ..."
# PROBE_TIMEOUT_SECS 与 deploy-154/245 同一族标准（deploy-211.sh 入口默认
# export 120）。⚠ 必须带 :- 兜底：ssh 远端执行时该变量不一定穿过（bash 4.4+
# 的 set -u 会让未绑定变量进算术直接炸——2026-10-15 实测翻车点）；
# 2s 步进，轮次=超时/2，下限 1 防呆。
ready=0
ready_body=""
probe_rounds=$(( ${PROBE_TIMEOUT_SECS:-120} / 2 )); (( probe_rounds >= 1 )) || probe_rounds=1
for i in $(seq 1 "$probe_rounds"); do
  if ready_body="$(curl -fsS "http://127.0.0.1:${DD_CANDIDATE_PORT}/readyz" 2>/dev/null)"; then
    ready=1; break
  fi
  if curl -fsS "http://127.0.0.1:${DD_CANDIDATE_PORT}/healthz" >/dev/null 2>&1; then
    # healthz 通但 readyz 不通：继续等到 readyz，避免把半就绪当成功
    :
  fi
  sleep 2
done
if (( ready == 0 )); then
  warn "网关未在预期时间内就绪，最近日志："
  docker logs --tail 40 "$DD_CANDIDATE_CONTAINER" >&2 || true
  dd_fail "网关部署失败"
fi

ready_check="$(dd_ready_state <<<"$ready_body")"
case "$ready_check" in
  ok) log "readyz OK (database+redis connected, status=ready)" ;;
  lite)
    docker logs --tail 40 "$DD_CANDIDATE_CONTAINER" >&2 || true
    dd_fail "部署验证失败：readyz mode=lite（DB/迁移未接上）"
    ;;
  db_down|redis_down|not_ready|parse_error|*)
    warn "readyz 正文: $ready_body"
    docker logs --tail 40 "$DD_CANDIDATE_CONTAINER" >&2 || true
    dd_fail "部署验证失败：readyz 未证明 DB/Redis 就绪（check=${ready_check}）"
    ;;
esac

# The V2 pages depend on the asynchronous projection as well as DB/Redis.
if [[ "${DD_REQUIRE_REQUEST_METRICS:-0}" == "1" ]]; then
  if ! printf '%s\n' "$GW_ADMIN_API_KEY" | python3 "$DD_REPO_ROOT/scripts/ops/wait-request-metrics-ready.py" \
      "$DD_CANDIDATE_PORT" "${DD_REQUEST_METRICS_WAIT_SECS:-1800}"; then
    dd_fail "候选槽的请求统计投影未达到发布水位"
  fi
fi

dd_admin_login_body() {
  local user="${DD_ADMIN_USER:-${LLM_GATEWAY_ADMIN_USER:-admin}}"
  local pass="${DD_ADMIN_PASSWORD:-${LLM_GATEWAY_ADMIN_PASSWORD:-}}"
  [[ -n "$pass" ]] || return 1
  printf '%s\n%s' "$user" "$pass" | python3 -c 'import json,sys; u,p=sys.stdin.read().split("\n",1); print(json.dumps({"username":u,"password":p}))'
}

# ── admin 密码同步（部署凭据 → users 表）─────────────────────────────────
# ★ 2026-12-04 移植：154/245 的 deploy-seamless.sh 早就有 [9.1/9] 这一腿
#   （scripts/ops/sync-admin-password-from-env.sh），**211 的 docker 引擎没有**
#   ⇒ 2026-12-04 04:07 211 部署在「候选槽 V2 日对账验收」处 401 失败，根因＝
#   **凭据漂移**：admin/auth.go 的登录**只认 users.password_hash**（users 表有行就
#   不回退 env），而 211 的运行期 env 里**根本没有** LLM_GATEWAY_ADMIN_PASSWORD
#   （实测 gateway.env 与运行中容器都没有该键）⇒ 库内哈希与部署凭据
#   DD_ADMIN_PASSWORD 不一致时，**任何**登录门都必 401，且没有任何自愈路径。
#   当时只补了 401 诊断（scripts/ops/check-reconciliation-v2.py）；这里补根治。
#
# ★ 位置（硬要求）：候选槽 readyz 已证明 DB+Redis 就绪**之后**、**任何**需要登录的
#   门（V2 日对账验收 / 登录冒烟）**之前**。此刻旧槽仍在服务 ⇒ 失败零流量代价。
#
# ★ 语义（与 154/245 对齐）：
#   · 口令来源 = DD_ADMIN_PASSWORD → LLM_GATEWAY_ADMIN_PASSWORD（与登录门同源）
#   · **已一致 ⇒ 零写**（只读比对 bcrypt，不 UPDATE、不动 users.updated_at）
#   · 不一致 ⇒ pgcrypto 写 users.password_hash（+ must_change_password=false）
#   · 写完**当场**用候选槽验登录 200；不通过 ⇒ dd_fail（旧槽继续服务）
#   · 开关：DD_SYNC_ADMIN_PASSWORD=0 关闭（默认开）
#
# ★ 凭据纪律（★ 本轮实测教训，勿删）：
#   · SQL 一律走 **stdin（herestring）** ⇒ 口令**绝不进 argv**（ps 可见）
#   · psql 报错会**回显语句片段**（⇒ 可能带出口令）⇒ 失败输出**先脱敏**再打印
#   · dollar-quote 标签用 bash 内建随机量生成（口令含 $ ' " & 也不需要转义）

# 解析一个能连上 PG 容器的超级用户口令 → DD_PG_AUTH_USER / DD_PG_AUTH_PW。
# 连接口径与 pg_probe_container / pg_gateway_db_state 同源（容器 POSTGRES_USER →
# postgres 兜底；密码依次试 容器 POSTGRES_PASSWORD → LLM_GATEWAY_PG_PASSWORD →
# PG_PASS），复用他人容器（211 = acc-pg17 / acc_super）时同样可用。
dd_pg_super_auth() {
  local c="$1" u cand
  u="$(docker exec "$c" printenv POSTGRES_USER 2>/dev/null || true)"
  u="${u:-postgres}"
  for cand in "$(docker exec "$c" printenv POSTGRES_PASSWORD 2>/dev/null || true)" \
              "${LLM_GATEWAY_PG_PASSWORD:-}" "${PG_PASS:-}"; do
    [[ -n "$cand" ]] || continue
    if docker exec -e PGPASSWORD="$cand" "$c" \
         psql -X -At -U "$u" -d postgres -c 'SELECT 1' >/dev/null 2>&1; then
      DD_PG_AUTH_USER="$u"
      DD_PG_AUTH_PW="$cand"
      return 0
    fi
  done
  return 1
}

# 用已解析的超级用户执行一段 SQL（stdin 走 herestring）。
# 成功：结果放全局 DD_PG_SQL_OUT 并返回 0；失败：原始错误放 DD_PG_LAST_ERR 并返回非 0。
# ★ 调用方**必须**经 dd_redact 脱敏后再打印 —— psql 报错会回显语句片段。
# ★★ **不要用命令替换调用本函数**（`out="$(dd_pg_run_sql …)"` 是子 shell ⇒ 函数里对
#   全局量的赋值**传不回**调用方）：2026-12-04 本轮离线门实测踩过 —— 失败原因恒为空，
#   运维只看到「查询 users 失败（）」，等于把排障线索整个丢掉。
dd_pg_run_sql() {
  local db="$1" sql="$2" out rc
  DD_PG_LAST_ERR=""
  DD_PG_SQL_OUT=""
  out="$(docker exec -i -e PGPASSWORD="${DD_PG_AUTH_PW:-}" "$PG_CONTAINER" \
    psql -X -At -v ON_ERROR_STOP=1 -U "${DD_PG_AUTH_USER:-postgres}" -d "$db" -f - <<<"$sql" 2>&1)" && rc=0 || rc=$?
  if (( rc != 0 )); then
    DD_PG_LAST_ERR="$out"
    return 1
  fi
  DD_PG_SQL_OUT="$out"
  return 0
}

# 脱敏：把口令本身从一段待打印文本里抹掉（引号包住 pattern ⇒ 字面匹配，不做通配）。
dd_redact() {
  local s="${1:-}"
  [[ -n "${DD_SYNC_PW:-}" ]] && s="${s//"$DD_SYNC_PW"/<REDACTED>}"
  printf '%s' "$s"
}

dd_sync_admin_password() {
  local user pass tag sql out code resp snippet
  user="${DD_ADMIN_USER:-${LLM_GATEWAY_ADMIN_USER:-admin}}"
  pass="${DD_ADMIN_PASSWORD:-${LLM_GATEWAY_ADMIN_PASSWORD:-}}"
  if [[ -z "$pass" ]]; then
    # ★ 没口令 ⇒ **明说这次没同步**（绝不能让「没跑」被读成「跑过了」）。
    warn "admin 密码同步未执行：未提供口令（DD_ADMIN_PASSWORD / LLM_GATEWAY_ADMIN_PASSWORD）⇒ 本次发布**没有**把部署凭据同步进 users 表；下游登录门若 401，先补部署凭据再重跑"
    return 0
  fi
  DD_SYNC_PW="$pass"
  if ! dd_pg_super_auth "$PG_CONTAINER"; then
    dd_fail "admin 密码同步：连不上 PG 容器 ${PG_CONTAINER}（超级用户口径同 pg_probe_container；容器 POSTGRES_PASSWORD / LLM_GATEWAY_PG_PASSWORD / PG_PASS 都试过）——旧槽仍在服务，先修库连接再重跑"
  fi
  tag="pw_${RANDOM}${RANDOM}_$$"
  # ① 只读比对：已一致 ⇒ 零写（不动 users.updated_at）
  sql="SELECT (password_hash = crypt(\$${tag}\$${pass}\$${tag}\$, password_hash))::text FROM users WHERE username = \$${tag}\$${user}\$${tag}\$;"
  if ! dd_pg_run_sql "$DD_PG_DB" "$sql"; then
    dd_fail "admin 密码同步：查询 users 失败（$(dd_redact "$DD_PG_LAST_ERR")）——旧槽仍在服务"
  fi
  out="$DD_PG_SQL_OUT"
  case "$out" in
    t|true)
      log "admin 密码已与部署凭据一致（零写，未动 users.updated_at）"
      ;;
    f|false)
      # ★ 2026-12-21 R1（凭据漂移归因）：同一 psql 会话内补写 routing_audit_log，
      #   让「谁在何时改了 admin 口令」可追溯。此前这一步只 UPDATE users、不写审计
      #   ⇒ 03:03 的口令覆写只能靠登录序列反推。actor=deploy-sync、after_json 只记
      #   来源不记口令；两语句都走 stdin（口令仍不进 argv）。
      sql="UPDATE users SET password_hash = crypt(\$${tag}\$${pass}\$${tag}\$, gen_salt('bf', 10)), must_change_password = false, updated_at = now() WHERE username = \$${tag}\$${user}\$${tag}\$;
INSERT INTO routing_audit_log (actor, action, target_type, target_id, after_json, reason)
SELECT 'deploy-sync', 'user.reset_password', 'user', id,
       jsonb_build_object('source', 'deploy-admin-password-sync'), 'deployment credential sync'
FROM users WHERE username = \$${tag}\$${user}\$${tag}\$;"
      if ! dd_pg_run_sql "$DD_PG_DB" "$sql"; then
        dd_fail "admin 密码同步：写 users.password_hash 失败（$(dd_redact "$DD_PG_LAST_ERR")）——旧槽仍在服务"
      fi
      out="$DD_PG_SQL_OUT"
      case "$out" in
        UPDATE\ 1*)
          log "admin 密码已同步进 users（凭据漂移已消除）"
          ;;
        *)
          dd_fail "admin 密码同步：UPDATE 影响行数异常（$(dd_redact "$out")）——users 表可能没有 ${user} 行；先确认管理员账号存在再重跑"
          ;;
      esac
      ;;
    *)
      dd_fail "admin 密码同步：users 表查不到 ${user} 行（读数='$(dd_redact "$out")'）——该账号不存在时登录必 401，先建号或核对 DD_ADMIN_USER"
      ;;
  esac
  # ② 当场验登录（请求体走 stdin ⇒ 口令不进 argv；响应体落私有临时文件）
  resp="$(mktemp "${TMPDIR:-/tmp}/dd-sync-login.XXXXXX.json")"
  code="$(curl -sS -o "$resp" -w '%{http_code}' -X POST \
    "http://127.0.0.1:${DD_CANDIDATE_PORT}/api/auth/token" \
    -H 'Content-Type: application/json' --data-binary @- <<<"$(dd_admin_login_body)" || echo 000)"
  if [[ "$code" != "200" ]]; then
    snippet="$(head -c 200 "$resp" 2>/dev/null || true)"
    rm -f "$resp"
    dd_fail "admin 密码同步后登录验证失败 HTTP ${code}（$(dd_redact "$snippet")）——口令已与 users 表一致但登录仍不通：查 users.enabled / 租户状态（403）、限流（429）或候选槽 DB 连接"
  fi
  rm -f "$resp"
  log "admin 密码同步完成且登录验证通过（HTTP 200，user=${user}）"
}

if [[ "${DD_SYNC_ADMIN_PASSWORD:-1}" != "0" ]]; then
  dd_sync_admin_password
fi

if [[ "$DD_TARGET" == "211" ]]; then
  if ! dd_admin_login_body | python3 "$DD_REPO_ROOT/scripts/ops/check-reconciliation-v2.py" "$DD_CANDIDATE_PORT"; then
    dd_fail "候选槽 V2 日对账验收失败"
  fi
fi

# 版本戳与前端：部署成功后必须能读到本次构建痕迹（有 DD_BUILD_SHA 时）
if ver_body="$(curl -fsS "http://127.0.0.1:${DD_CANDIDATE_PORT}/version" 2>/dev/null || true)"; then
  log "version: $(printf '%s' "$ver_body" | python3 -c 'import sys,json
try:
  d=json.load(sys.stdin); print(d.get("version") or d)
except Exception:
  print(sys.stdin.read()[:120])' 2>/dev/null || printf '%s' "$ver_body" | head -c 120)"
fi
if [[ "${GW_WEB_DIST_OK:-0}" == "1" ]]; then
  root_ct="$(curl -fsSI "http://127.0.0.1:${DD_CANDIDATE_PORT}/" 2>/dev/null | tr -d '\r' | awk -F': ' 'tolower($1)=="content-type"{print tolower($2); exit}')"
  case "$root_ct" in
    text/html*) log "admin SPA 可达 (Content-Type: ${root_ct})" ;;
    *) warn "admin SPA 探测异常 Content-Type='${root_ct:-empty}' (期望 text/html)" ;;
  esac
fi

# ── nginx <域名> TLS 腿：X-Real-IP 必须是 $remote_addr ──────────────────
# 旧配置用 map 变量 ns_real_ip(= 入站 X-Real-IP 原样)，浏览器不带该头时为空，
# 限流/验证码只能落到 docker 桥接 RemoteAddr，多客户端共桶。幂等修补。
#
# ★★ 2026-10-23 重构（211 部署复验轮 F2）：判定逻辑**挪出**引擎，放到
#   scripts/ops/nginx-llm-realip-patch.py（可离线用夹具验证，见
#   tests/nginx_llm_realip_patch_test.sh）；引擎只做「调用 + 按分类处置」。
#   修掉的三个真缺陷（详见该脚本头注）：
#   ① ★ 只在**自己的 conf** 里找 443 块 ⇒ 211（443 腿在**通用 TLS 终结器**
#      里，server_name 不含该域）**永远找不到** ⇒ 每次部署打一条**假**告警
#      「块形态变了?」——既不是形态变了，也不是该修的没修成，而是**本机压根
#      不承担该域的 443**。⇒ 现在跨文件搜，且把「没找到」分成
#      「确实没有」（信息）与「形态不认识」（才告警）两种结论。
#   ② ★ 域名**写死** llm.itestu.cn（权威是 DD_DOMAIN）⇒ 换域名会静默改错对象。
#   ③ ★ `nginx -t` 失败时**不还原**文件 ⇒ 磁盘上留着没验证过的配置，
#      之后任何一次 reload 都会加载它（潜伏半切换态；同仓审计
#      docs/audit/2026-10-20-211-bluegreen-docker-engine.md §4.1 已定过形态）。
#
# ★ 处置一律按补丁器给出的**分类**（RESULT=），**不靠退出码做分支**
#   （原实现正是在这里踩过 `if ! cmd; then 成功 else 失败` 的反转坑）。
dd_fix_nginx_llm_real_ip() {
  local domain="${DD_DOMAIN:-}"
  local patcher="$DD_REPO_ROOT/scripts/ops/nginx-llm-realip-patch.py"
  if [[ -z "$domain" ]]; then
    log "nginx X-Real-IP：未配置 DD_DOMAIN ⇒ 跳过（不猜域名）"
    return 0
  fi
  if [[ ! -f "$patcher" ]]; then
    warn "nginx X-Real-IP 修补脚本不在场（${patcher}）⇒ 跳过"
    return 0
  fi
  # 候选：自己的 conf（切流用的那个）+ 标准 nginx 配置目录（★ 跨文件找 443 腿）
  # ★ 搜索根可覆盖（DD_NGINX_SEARCH_ROOTS，冒号分隔）：默认写死主机路径会让
  #   这段逻辑**无法离线验证**（测试机上 /etc/nginx 不存在 ⇒ 永远只扫一个文件）
  #   ⇒ 给了旋钮，门才能在临时目录里跑真引擎函数。
  local roots=()
  local d rest
  rest="${DD_NGINX_SEARCH_ROOTS:-/etc/nginx/conf.d:/etc/nginx/sites-enabled}"
  while [[ -n "$rest" ]]; do
    d="${rest%%:*}"
    if [[ "$rest" == *:* ]]; then rest="${rest#*:}"; else rest=""; fi
    [[ -n "$d" && -d "$d" ]] && roots+=(--search-root "$d")
  done
  # 遗留旋钮（历史上有主机用它指定「承载该域的另一个 conf」）：一并纳入候选
  local confs=(--conf "$DD_NGINX_CONF")
  [[ -n "${DD_NGINX_LLM_CONF:-}" ]] && confs+=(--conf "$DD_NGINX_LLM_CONF")
  local out result=""
  out="$(python3 "$patcher" --domain "$domain" "${confs[@]}" \
          ${roots[@]+"${roots[@]}"} --apply 2>&1)" || {
    warn "nginx X-Real-IP 修补脚本执行失败：${out}"
    return 0
  }
  result="$(printf '%s\n' "$out" | sed -n 's/^RESULT=//p' | head -1)"
  # 改了哪些文件 / 对应备份（还原要用）
  local files=() backs=()
  local line
  while IFS= read -r line; do
    case "$line" in
      FILE=*)   files+=("${line#FILE=}") ;;
      BACKUP=*) backs+=("${line#BACKUP=}") ;;
    esac
  done <<<"$out"
  local detail
  while IFS= read -r line; do
    detail="${line#DETAIL=}"
    [[ "$line" == DETAIL=* ]] || continue
    case "$result" in
      patched) ;;                       # patched 的明细由下面那行 log 概括
      *) log "  ${detail}" ;;
    esac
  done <<<"$out"
  case "$result" in
    patched)
      if nginx -t >/dev/null 2>&1; then
        if nginx -s reload >/dev/null 2>&1; then
          log "nginx ${domain} TLS: X-Real-IP -> \$remote_addr (reloaded)"
        else
          warn "nginx reload 失败（配置已改，需手工 reload）"
        fi
      else
        # ★ nginx -t 失败 ⇒ **还原**：磁盘上留着没验证过的配置 =
        #   潜伏半切换态（之后任何一次 reload 都会加载它）
        # ★ 用 ${#files[@]} 判空而不是直接展开空数组：bash 3.2 + set -u
        #   展开空数组会报未绑定变量（仓库通用纪律）。
        local i
        if [[ "${#files[@]}" -gt 0 ]]; then
          for i in "${!files[@]}"; do
            [[ -n "${backs[$i]:-}" ]] && cp "${backs[$i]}" "${files[$i]}" 2>/dev/null || true
          done
        fi
        warn "nginx -t 失败 ⇒ 已还原 X-Real-IP 改动（未 reload）"
      fi
      ;;
    already)
      log "nginx ${domain} TLS: X-Real-IP 已是 \$remote_addr (无需改动，未 reload)"
      ;;
    skip-domain-not-on-443-block)
      # ★ 这是**信息**不是告警：本机不承担该域的 443（211：443 由通用终结器承担）
      log "nginx ${domain}：本机没有该域的 443 TLS 块 ⇒ 无需 X-Real-IP 修补"
      ;;
    skip-shared-leg)
      log "nginx ${domain}：该 443 块是共享终结器（含其它域）⇒ 不自动改（不波及别的域）"
      ;;
    noop-unknown-shape)
      warn "nginx ${domain}：X-Real-IP 形态不认识 ⇒ 未改（需人工确认）"
      ;;
    *)
      warn "nginx X-Real-IP 修补未应用（结果=${result:-empty}）"
      ;;
  esac
}
dd_fix_nginx_llm_real_ip

# =============================================================================
# 网页面验收（2026-10-20，154/245 同款教训移植到 211）
# =============================================================================
# 154 的 500 事故证明：**API 全绿 ≠ 网页可用**——那次 readyz / healthz / 登录
# 全过，只有 nginx 读静态页失败，/dashboard 返 500。211 原来只探 /readyz 与 /
# （且 / 只 warn），网页面坏掉照样报「部署完成」。
# 这里按 154 的口径补齐两层：
#   ① 直连容器：取真实 HTML → 抽出入口 JS → 校验它以 JavaScript MIME 发出来；
#   ② 公网入口：llm.itestu.cn 经 nginx 终结后必须 200（不能 502）。
# ⚠ 211 的 nginx upstream 有 backup（100.106.169.63:8782 = mac mini），
# 所以公网 200 **可能**是 backup 顶上的；因此 ① 直连是「211 自己的责任」，
# ② 公网是「入口通不通」，两层都要过。
dd_verify_web_surface() {
  local base="http://127.0.0.1:${DD_CANDIDATE_PORT}"
  local html html_type asset asset_type
  html="$(curl -fsSL --max-time 10 -H 'Accept: text/html' -w '\n%{content_type}' "${base}/dashboard")" || {
    warn "网关直连 /dashboard 取不到 HTML（${base}）"; return 1; }
  html_type="${html##*$'\n'}"; html="${html%$'\n'*}"
  html_type="$(printf '%s' "${html_type%%;*}" | tr '[:upper:]' '[:lower:]' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
  [[ "$html_type" == "text/html" ]] || { warn "dashboard media type is not HTML: '${html_type:-empty}'"; return 1; }
  [[ "$html" == *"<html"* && "$html" == *"</html>"* ]] || { warn "dashboard did not return HTML"; return 1; }
  # 2026-12-06: 支持/admin/assets/路径（三级配额制UI使用base='/admin/'）
  asset="$(printf '%s\n' "$html" | sed -n 's@.*src="\(/\(admin/\)\?assets/[A-Za-z0-9._/-]*\.js\)".*@\1@p' | sed -n '1p')"
  [[ "$asset" == /assets/*.js || "$asset" == /admin/assets/*.js ]] || { warn "dashboard has no built JavaScript entry"; return 1; }
  asset_type="$(curl -fsS --max-time 10 -o /dev/null -w '%{content_type}' "${base}${asset}")" || {
    warn "dashboard 入口资源取不到: ${asset}"; return 1; }
  asset_type="$(printf '%s' "${asset_type%%;*}" | tr '[:upper:]' '[:lower:]' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
  case "$asset_type" in
    text/javascript|application/javascript)
      log "网页面 OK（HTML + 入口 JS ${asset} → ${asset_type}）"
      return 0
      ;;
    *)
      warn "dashboard 入口不是 JavaScript: '${asset_type:-empty}'"
      return 1
      ;;
  esac
}

# ── 切流 + 公网版本身份复验 ──────────────────────────────────────────
# 切流：把 nginx upstream 的主 server 行从旧槽端口改到候选槽端口并 reload。
# 复验：公网 /version 的 git_sha 和 build_seq 必须与候选槽直连结果一致。
#
# ★★ 2026-10-20 真机实测（211）：复验必须**轮询等新配置生效**，不能探一次
#   就下结论。`nginx -s reload` 是**异步**的 —— 它只给 master 发信号，
#   新 worker 起来之前，**旧 worker 仍会用旧 upstream 应答新连接**。
#   实测：切流后立刻探一次公网 /version ⇒ 拿到的是**旧槽**的版本戳
#   （3eb2be91）⇒ 误判「半切换态」⇒ 触发 abort（abort 本身是对的，
#   但判据太急，把一次成功的部署判成失败）。
#   ⇒ 改成轮询（默认 10 次 × 1s）：拿到新 sha 才算过；始终拿不到才判失败。
dd_switch_and_verify() {
  local _before _candidate=""
  if [[ "$DD_TARGET" == 211 ]]; then
    if [[ "$(dd_single_slot_port)" != "$(dd_slot_port "$DD_ACTIVE_SLOT")" ]] ||
      ! dd_slot_ready "$(dd_slot_port "$DD_ACTIVE_SLOT")"; then
      warn "当前主槽已变更或未就绪，拒绝常规蓝绿切流"
      return 1
    fi
    if ! _candidate="$(dd_slot_identity "$DD_CANDIDATE_PORT" "${DD_BUILD_SHA:-}" "${DD_CANDIDATE_BUILD_SEQ:-}")"; then
      warn "候选槽未返回本次构建的 git_sha 和 build_seq，拒绝切流"
      return 1
    fi
  elif [[ -n "${DD_BUILD_SHA:-}" ]]; then
    if ! _candidate="$(dd_version_identity "$DD_BUILD_SHA" <<<"${ver_body:-}")"; then
      warn "候选槽 /version 未返回本次构建 ${DD_BUILD_SHA} 的有效 git_sha 和 build_seq"
      return 1
    fi
  fi
  _before="$(dd_upstream_port || true)"
  log "切流：nginx upstream ${DD_NGINX_UPSTREAM} 由 127.0.0.1:${_before:-?} 切到 127.0.0.1:${DD_CANDIDATE_PORT}"
  if ! dd_switch_upstream "$DD_CANDIDATE_PORT" "$_candidate"; then
    DD_SWITCHED="$DD_UPSTREAM_RESTORE_REQUIRED"
    return 1
  fi
  DD_SWITCHED=1
  [[ -z "$_candidate" ]] || dd_wait_public_identity "$_candidate"
}

if [[ "${GW_WEB_DIST_OK:-0}" == "1" ]]; then
  dd_verify_web_surface || dd_fail "网页面验收失败（候选槽直连 /dashboard 或入口 JS 不可用）"
fi

# ── 切流前收尾副节点（join 后台排空并停容器）────────────────────────────
# ★ 2026-12-22（提速轮）：排空等待在「收副节点」时已转入后台，这里 join —— 它只
#   等**剩余**预算（迁移腿 + 起候选槽的时间已经被它吃掉）⇒ 净省 ~50s，
#   且切流前副节点容器一定已停（语义与同步路径一致）。
dd_secondary_drain_join

# ── 切流（此刻旧槽仍在服务；切流失败会 abort 切回）────────────────────
dd_switch_and_verify || dd_fail "切流失败（nginx upstream 未切到候选槽，或公网版本身份不符）"

# ── 公网入口（切流后验：这次验到的确实是本次发布）────────────────────
dd_verify_public_entry || dd_fail "公网入口验收失败（${DD_DOMAIN} 非 200）"

# ── 登录冒烟：/api/auth/token（不是 /api/admin/login）────────────────
# ★ 凭据**只**从环境变量取（DD_ADMIN_PASSWORD → LLM_GATEWAY_ADMIN_PASSWORD）：
#   ★ 2026-11-05（12h 审计轮 · D-4）：★ 原实现带着【硬编码默认口令】
#   ★   ⇒ ① 仓内留了明文凭据（既存泄漏面 ⇒ 新代码不得再复制一份）
#   ★   ⇒ ② 口令经 `python3 -c ... "$pass"` 与 `curl -d "$body"` 走 **argv** ⇒
#   ★      部署机上任何本地用户都能在 `ps` 里读到明文口令。
#   ★ ⇒ 修法：① 去掉默认值（env-only）② 口令与请求体一律走 **stdin/管道**，不进 argv。
# ★ 失败不阻断部署收尾，但标红方便运维看见。
dd_smoke_admin_login() {
  local user="${DD_ADMIN_USER:-${LLM_GATEWAY_ADMIN_USER:-admin}}"
  local pass="${DD_ADMIN_PASSWORD:-${LLM_GATEWAY_ADMIN_PASSWORD:-}}"
  local url="http://127.0.0.1:${DD_CANDIDATE_PORT}/api/auth/token"
  local body code resp
  if [[ -z "$pass" ]]; then
    # ★ 没有口令 ⇒ **明说这次没验**（★ 绝不能让「没跑」被读成「跑过了」）。
    warn "登录冒烟未执行：未提供管理员口令（DD_ADMIN_PASSWORD / LLM_GATEWAY_ADMIN_PASSWORD）⇒ 本次发布**未验证**登录路径"
    return 0
  fi
  # ★ 响应体落在【私有】临时文件（★ /tmp 下的固定名文件是全局可读的 ⇒ 里面装着 access_token）。
  resp="$(mktemp "${TMPDIR:-/tmp}/dd-login.XXXXXX.json")"
  # ★ 请求体走 stdin：★ 口令既不进 python 的 argv，也不进 curl 的 argv。
  body="$(dd_admin_login_body)"
  code="$(printf '%s' "$body" | curl -sS -o "$resp" -w '%{http_code}' -X POST "$url" \
    -H 'Content-Type: application/json' --data-binary @- || echo 000)"
  if [[ "$code" != "200" ]]; then
    warn "登录冒烟失败 HTTP ${code} body=$(head -c 160 "$resp" 2>/dev/null)"
    rm -f "$resp"
    return 1
  fi
  if ! python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert d.get("access_token") and d.get("user",{}).get("username")==sys.argv[2]' "$resp" "$user" 2>/dev/null; then
    warn "登录冒烟响应缺 access_token/user"
    rm -f "$resp"
    return 1
  fi
  # 连登 6 次必须仍 200（回归 JWT 成功路径 Reset 限流桶）
  local i c
  for i in 1 2 3 4 5 6; do
    c="$(printf '%s' "$body" | curl -sS -o /dev/null -w '%{http_code}' -X POST "$url" \
      -H 'Content-Type: application/json' --data-binary @- || echo 000)"
    if [[ "$c" != "200" ]]; then
      warn "登录限流回归失败：第 ${i} 次 HTTP ${c}（期望成功登录 Reset 后可连登）"
      rm -f "$resp"
      return 1
    fi
  done
  rm -f "$resp"
  log "登录冒烟 OK（user=${user}，连登 6 次无 429）"
  return 0
}
if [[ "${DD_SKIP_LOGIN_SMOKE:-0}" != "1" ]]; then
  dd_smoke_admin_login || warn "登录冒烟未通过——页面可能仍无法登录，请查 users.admin 密码与限流"
fi

# ── 切流成功：停旧槽 + 写活跃槽 + 清历史单机容器 ─────────────────────
# 旧槽容器**停而不删**，供 --rollback <槽> 恢复。
# 停掉它是为了释放它的端口给下一轮的候选槽（槽位与端口是绑定的）。
# 给旧槽留出与候选回退相同的时间，让网关在 23 秒 HTTP 关闭窗口内排空。
if [[ "$DD_TARGET" == 211 ]] && {
  [[ "$(dd_single_slot_port)" != "$DD_CANDIDATE_PORT" ]] ||
  ! dd_slot_ready "$DD_CANDIDATE_PORT" ||
  ! _dd_retire_identity="$(dd_slot_identity "$DD_CANDIDATE_PORT" "$DD_BUILD_SHA" "$DD_CANDIDATE_BUILD_SEQ")" ||
  [[ "$(dd_public_version | dd_version_identity || true)" != "$_dd_retire_identity" ]]
}; then
  dd_fail "退役旧槽前候选未就绪、入口绑定已变更或版本身份不符"
fi
if docker inspect --type container "$DD_ACTIVE_CONTAINER" >/dev/null 2>&1; then
  # ★★ 2026-11-17：必须经 dd_stop_container（带 --time 等待预算）。
  #   裸 `docker stop` 的默认 10 秒会**在网关排空完成前 SIGKILL**它 ⇒
  #   在途的 SSE / 流式请求被硬切 ⇒ nginx 502（llm.itestu.cn「打不开」）。
  #   实测：211 / 2026-11-17 13:52 —— 旧槽 05:52:30Z 开始关停，
  #   05:52:40Z exit=137（SIGKILL），nginx 同一秒记 5 条 prematurely closed。
  #   ★ 切流后 nginx 已指向新槽 ⇒ 旧槽排空期间**零可用性代价** ⇒ 放心等。
  if [[ "$DD_TARGET" == 211 && "$DD_SWITCH_REGISTRY_OK" != 1 ]] \
     || ! dd_slot_can_retire "$DD_ACTIVE_CONTAINER" "$DD_ACTIVE_PORT_NOW"; then
    warn "新槽已切流，原槽保留运行（需确认入口和注册表）"
  elif { dd_wait_old_slot_drained "$DD_ACTIVE_PORT_NOW"; dd_stop_container "$DD_ACTIVE_CONTAINER" >/dev/null 2>&1; }; then
    DD_OLD_STOPPED=1
    log "旧槽已停：${DD_ACTIVE_CONTAINER}（保留供 --rollback ${DD_ACTIVE_SLOT}；排空等待预算 ${DD_STOP_TIMEOUT}s）"
  else
    warn "旧槽停止失败（${DD_ACTIVE_CONTAINER}）——它仍占着端口，下一轮候选槽可能起不来"
  fi
fi
# 蓝绿之前的历史单机容器（<prefix>，无 -<slot> 后缀）：它占着槽 a 的端口，
# 下一轮候选槽=a 时会绑不上 ⇒ 切流成功后必须让位。
# ★ 停而不删：改名成 <prefix>-legacy 留着（容器 + 镜像都在），人工可
#   `docker start` 回滚到蓝绿之前的那一版。与「停旧槽」同一口径。
#   只有改名失败才退化为 rm -f（端口必须释放，端口不释放是硬故障）。
if docker inspect --type container "$DD_CONTAINER_PREFIX" >/dev/null 2>&1 \
   && [[ "$DD_TARGET" != 211 || "$DD_SWITCH_REGISTRY_OK" == 1 ]] \
   && dd_slot_can_retire "$DD_CONTAINER_PREFIX" "$DD_SLOT_A_PORT"; then
  _dd_legacy="${DD_CONTAINER_PREFIX}-legacy"
  if docker inspect --type container "$_dd_legacy" >/dev/null 2>&1 \
     && dd_slot_can_retire "$_dd_legacy" "$DD_SLOT_A_PORT"; then
    docker rm -f "$_dd_legacy" >/dev/null 2>&1 || true
  fi
  if docker rename "$DD_CONTAINER_PREFIX" "$_dd_legacy" >/dev/null 2>&1; then
    if dd_stop_container "$_dd_legacy" >/dev/null 2>&1; then
      log "历史单机容器已退役：${DD_CONTAINER_PREFIX} → ${_dd_legacy}（已停，保留可回滚）"
    else
      # ⚠ 改名成功但停失败 ⇒ 容器**已经**不叫原名了 ⇒ 再去 rm 原名是空操作，
      #   容器会继续占着 8781 ⇒ 下一轮候选槽=a 绑不上端口。
      docker rm -f "$_dd_legacy" >/dev/null 2>&1 || true
      warn "历史单机容器改名成功但停止失败（${_dd_legacy}）—— 已强制删除以释放端口"
    fi
  else
    docker rm -f "$DD_CONTAINER_PREFIX" >/dev/null 2>&1 || true
    warn "历史单机容器 ${DD_CONTAINER_PREFIX} 改名失败 —— 已强制删除以释放端口"
  fi
fi
dd_write_active_slot "$DD_CANDIDATE_SLOT"

log "=========================================================="
log "部署完成 @ ${DD_HOST:-本机}（槽 ${DD_CANDIDATE_SLOT} 接管）"
log "  活跃槽  : ${DD_CANDIDATE_SLOT} → 容器 $(dd_container_name "$DD_CANDIDATE_SLOT") @ 127.0.0.1:${DD_CANDIDATE_PORT}"
if [[ "$DD_OLD_STOPPED" == "1" ]]; then
  log "  旧槽    : ${DD_ACTIVE_CONTAINER}（已停，保留供回滚）"
else
  warn "旧槽未确认可回滚，请核对 ${DD_ACTIVE_CONTAINER} 状态"
fi
log "  网关    : http://${DD_HOST:-127.0.0.1}:${DD_CANDIDATE_PORT}"
log "  镜像    : $DD_GW_IMAGE  builder=$DD_GO_BASE_IMAGE"
log "  域名    : https://${DD_DOMAIN}/  (nginx ${DD_NGINX_UPSTREAM} → 127.0.0.1:${DD_CANDIDATE_PORT})"
log "  登录    : POST /api/auth/token  (不要用 /api/admin/login)"
log "  PG      : $PG_CONTAINER  ($( ((PG_REUSED)) && echo 复用 || echo 新建 ))  库=$DD_PG_DB"
log "  Redis   : $REDIS_CONTAINER ($( ((REDIS_REUSED)) && echo 复用 || echo 新建 ))  库号=db${REDIS_DB} (从 ${DD_REDIS_DB_START} 倒排)"
log "  密钥    : $ENV_FILE (chmod 600，勿提交)"
log "=========================================================="
# ★ 双活自动重挂（2026-11-28 轮）：主入口收了副节点（DD_DUAL_ACTIVE_WAS_ACTIVE=1）
#   ⇒ 这里在完成标记**之前**重挂——dd_start_secondary 复用在役主槽镜像 +
#   readyz 通过才挂 nginx 行，任何一步 die ⇒ exit guard 判本次部署失败
#   （主槽已切流不受影响，副节点可 --start-secondary 手工补）。
#   放在 DD_DEPLOY_COMPLETED=1 之前是 fail-closed 的另一半：不会把
#   「副节点没起来」洗成「部署成功」。
if [[ "${DD_DUAL_ACTIVE_WAS_ACTIVE:-0}" == "1" ]]; then
  log "双活重挂：按部署前形态重建副节点（traffic-only @ ${DD_SECONDARY_PORT}）"
  dd_start_secondary
fi
# ★ 完成标记（fail-closed 守卫的另一半）：只有真正走到这里，退出码 0 才代表
#   「这次部署成功了」。任何提前退出的路径（die / abort / 隐式失败）都会被
#   dd_exit_guard_finalize 判成失败。
DD_DEPLOY_COMPLETED=1
