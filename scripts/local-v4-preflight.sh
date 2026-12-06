#!/usr/bin/env bash
# =====================================================================
# scripts/local-v4-preflight.sh —— v4 本地部署的【可达性预检】（★ 只读 ★）
#
# ★ 本脚本为什么存在（★ owner 显式授权的那一项 ★）★★
# ★ L373 轮把「脚本第 3 步本机不可验」那句**合成的话**拆成**四条不同性质**的前提
# ★ （★ 证据：docs/audit/2026-12/2026-12-06-L373-本地部署路径能不能起-v4local与脚本第3步的逐条前提坐实.md ★）
# ★ ⇒ ★ 而这四条里、★ 有三条会让「compose up」报一个**难懂的错**、★ 或者干脆起不来
# ★ ⇒ ⇒ 本脚本把它们变成【逐条明确诊断】：★★
# ★   每条输出形如 `[N/4] 标题：结论 —— 证据 —— 修法` ★
# ★   ⇒ ★ 结论来自**当场实测**（★ docker network ls / docker inspect / docker ps /
# ★     ls -ld ★）、★ 不是复述文档 ★
#
# ★ ★★ 只读原则（★ 硬约束 ★）★★
# ★ 本脚本**绝不做**任何改变宿主状态的动作：★
# ★   不建网络、★ 不起容器、★ 不建目录、★ 不改权限 ★
# ★ ⇒ ★ 只用 docker network ls / docker inspect / docker ps / ls -ld 这类读动作 ★
# ★ ⇒ ★ 目录缺失时它**只报修法**、★ 不代劳（★ 代劳是 L376 那条 build 脚本的活 ★）
#
# ★ ★★ 阻塞 vs 降级（★ 分类依据写在文件末尾「判定依据」一节 ★）★★
# ★   阻塞（★ 缺了这次部署就不可能成功 ⇒ 预检以**非零退出码**失败 ★）：★★
# ★     ① 外部网络 acc-local-net / shared-infra 缺失 ⇒ compose 解析阶段即失败 ★
# ★     ② 中心 PG 与网关不在同一网络 ⇒ 容器 DNS 解析不到 llm-gateway-pg ★
# ★     ③ 四个 bind 源目录缺失或对容器内那个非 root 用户不可写 ⇒ 启动即失败 ★
# ★   降级（★ 缺了仍能起、★ 只是功能打折 ⇒ **只 Warn、★ 退出码仍为 0** ★）：★★
# ★     ④ nbjl-redis 缺失 ⇒ compose 仍把 LLM_GATEWAY_REDIS_ADDR 设成 nbjl-redis:6379
# ★        ⇒ 网关只 Warn（★ cmd/gateway/main_redis_sessions.go:101#setupRedisSessionDeps ★）
# ★        ⇒ **带着降级的会话管理起来**、★ 而不是像未配置那样干脆关掉 ★
#
# ★ 退出码：0  = 无阻塞项（★ 可继续部署 ★）
# ★         1  = 有阻塞项（★ **不可部署** ★）
# ★         78 = 本机没有 docker / docker 不可用 ⇒ **本轮不可验**（★ 不是「通过」★）
# =====================================================================
set -euo pipefail

# ★ 网关容器要加入的两条网络（★ 与 docker-compose.v4-local.yml 的 networks 段一致 ★）
GATEWAY_NETWORKS="acc-local-net shared-infra"
# ★ compose 的四个 bind 源目录（★ 与 docker-compose.v4-local.yml 的 volumes 段一致 ★）
BIND_DIRS="attachments raw-logs logs backups"
# ★ bind 源目录的宿主根（★ 与 compose 的 ${HOME}/Downloads/kaixuan/llm-gateway 一致 ★）
LOCAL_DATA_ROOT="${HOME}/Downloads/kaixuan/llm-gateway"
# ★ 本地镜像（★ 用来读容器最终用户 ★）
IMAGE_TAG="llm-gateway-go:v4-local"

BLOCK_COUNT=0
WARN_COUNT=0
# ★ 当前判据的序号（★ 由派发循环递增、★ 各检查函数不自报序号 ★）
__idx=0

# ── 输出helpers（★ 每条诊断一行：★ 结论 —— 证据 —— 修法 ★）────────────
block() {
  # ★ 阻塞项：★ 缺了这次部署就不可能成功 ⇒ 计入 BLOCK_COUNT、★ 决定退出码 ★
  BLOCK_COUNT=$((BLOCK_COUNT + 1))
  printf '[%s/4] %s：阻塞 —— 证据：%s —— 修法：%s\n' "$__idx" "$1" "$2" "$3"
}

warn() {
  # ★ 降级项：★ 缺了仍能起、★ 只是功能打折 ⇒ 只 Warn、★ **绝不影响退出码** ★
  WARN_COUNT=$((WARN_COUNT + 1))
  printf '[%s/4] %s：降级 —— 证据：%s —— 修法：%s\n' "$__idx" "$1" "$2" "$3"
}

pass() {
  printf '[%s/4] %s：通过 —— 证据：%s\n' "$__idx" "$1" "$2"
}

# ── 环境探测（★ 不可测就说不可测 ★）──────────────────────────────────
if ! command -v docker >/dev/null 2>&1; then
  echo "★ 预检跳过：★ 本机没有 docker（★ command -v docker 无输出 ★）⇒ ★ **本轮不可验**（★ 不是「前提满足」★）★"
  exit 78
fi
if ! docker info >/dev/null 2>&1 && ! docker network ls >/dev/null 2>&1; then
  echo "★ 预检跳过：★ docker 不可用（★ docker info 与 docker network ls 都失败 ★）⇒ ★ **本轮不可验** ★"
  exit 78
fi

# ── 取证用的只读快照（★ 全部是读动作 ★）──────────────────────────────
if ! DOCKER_NETWORKS="$(docker network ls --format '{{.Name}}' 2>/dev/null)"; then
  echo "★ 预检跳过：★ docker network ls 失败 ⇒ ★ **本轮不可验** ★"
  exit 78
fi
NETWORKS_JOINED="$(printf '%s' "$DOCKER_NETWORKS" | tr '\n' ' ' | sed 's/[[:space:]]*$//')"
if [ -z "$NETWORKS_JOINED" ]; then
  NETWORKS_JOINED="（无）"
fi

# ═══════════════════════════════════════════════════════════════════
# ★ ① 外部网络（★ acc-local-net / shared-infra ★）—— ★ 阻塞 ★
# ═══════════════════════════════════════════════════════════════════
# ★ 依据：★ docker-compose.v4-local.yml 的 networks 段把这两条都声明成
# ★   external: true ⇒ ★ **缺失时 compose 在解析阶段就失败、★ 零副作用** ★
# ★   （★ L373 轮 §③② 实测：★ docker network ls 里只有 shared-infra ★）
check_external_networks() {
  local n missing="" found=""
  for n in $GATEWAY_NETWORKS; do
    if printf '%s\n' "$DOCKER_NETWORKS" | grep -qx "$n"; then
      found="${found}${n} "
    else
      missing="${missing}${n} "
    fi
  done
  if [ -n "$missing" ]; then
    block "外部网络（acc-local-net / shared-infra）" \
      "docker network ls 实测到的网络名＝${NETWORKS_JOINED}；★ 其中**没有** ${missing}；★ 而 compose 把这两条都声明成 external: true ⇒ ★ 缺失时 compose 解析阶段即失败、★ 零副作用（★ L373 轮 §③② 实测同款 ★）" \
      "在宿主上建出缺失的那条网络（★ 例：docker network create acc-local-net ★）；★ 仓内没有任何文件创建它 ⇒ ★ 它是**纯宿主级前提**"
  else
    pass "外部网络（acc-local-net / shared-infra）" \
      "docker network ls 实测两条都在（★ 网络名＝${NETWORKS_JOINED} ★）"
  fi
}

# ═══════════════════════════════════════════════════════════════════
# ★ ② 中心 PG 的网络可达性 —— ★ 阻塞 ★
# ═══════════════════════════════════════════════════════════════════
# ★ 依据：★ compose 的 DSN 写的是 llm-gateway-pg:5432 ⇒ ★ 靠**容器 DNS** 解析
# ★   ⇒ ★ 容器 DNS 只在**同一网络内**按容器名解析 ⇒ ★ pg 必须与网关**同网** ★
# ★   （★ L373 轮 §② 实测：★ pg 只在 bridge、★ 且未发布任何端口 ⇒ ★ 宿主侧也连不上 ★）
check_pg_reachable() {
  local pg_state pg_nets pg_ports overlap="" n
  if ! pg_state="$(docker ps -a --filter 'name=^llm-gateway-pg$' --format '{{.Names}} {{.State}}' 2>/dev/null)"; then
    echo "★ 预检跳过：★ docker ps 失败 ⇒ ★ **本轮不可验** ★"
    exit 78
  fi
  if [ -z "$pg_state" ]; then
    block "中心 PG 的网络可达性" \
      "docker ps -a --filter name=^llm-gateway-pg$ 实测**无输出** ⇒ ★ 本机没有这个容器 ⇒ ★ compose 的 DSN 指向 llm-gateway-pg:5432 会连不上（★ 它是宿主既有实例、★ 本仓不重建 ★）" \
      "先在宿主上把中心 PG 容器起起来（★ 镜像 kx-citus-pg17:offline-arm64 ★）"
    return
  fi
  pg_nets="$(docker inspect llm-gateway-pg --format '{{range $k,$v := .NetworkSettings.Networks}}{{$k}} {{end}}' 2>/dev/null || true)"
  pg_ports="$(docker inspect llm-gateway-pg --format '{{json .NetworkSettings.Ports}}' 2>/dev/null || true)"
  if [ -z "$pg_nets" ]; then
    pg_nets="（未读到）"
  fi
  if [ -z "$pg_ports" ]; then
    pg_ports="（未读到）"
  fi
  for n in $GATEWAY_NETWORKS; do
    case " ${pg_nets} " in
      *" ${n} "*) overlap="${overlap}${n} " ;;
    esac
  done
  if [ -z "$overlap" ]; then
    block "中心 PG 的网络可达性" \
      "docker inspect llm-gateway-pg 实测它所在的网络＝${pg_nets}；★ 而网关要加入的是 ${GATEWAY_NETWORKS} ⇒ ★ **两者无交集** ⇒ ★ 容器 DNS 解析不到 llm-gateway-pg；★ 且 docker inspect 实测端口发布＝${pg_ports} ⇒ ★ **宿主侧也连不到** ⇒ ★ 连不上 DB（★ L373 轮 §② 实测同款 ★）" \
      "把 pg 接到网关要用的那条网络上（★ 例：docker network connect shared-infra llm-gateway-pg ★）；★ 先确保该网络存在"
  else
    pass "中心 PG 的网络可达性" \
      "docker inspect llm-gateway-pg 实测它所在的网络＝${pg_nets}；★ 与网关的网络 ${overlap}有交集 ⇒ ★ 容器 DNS 能解析到（★ 端口发布＝${pg_ports} ★）"
  fi
}

# ═══════════════════════════════════════════════════════════════════
# ★ ③ nbjl-redis（★ 会话存储 ★）—— ★ **降级**、★ 不阻塞 ★
# ═══════════════════════════════════════════════════════════════════
# ★ 依据：★ compose 把 LLM_GATEWAY_REDIS_ADDR 设成 nbjl-redis:6379 ⇒ ★ **地址已配**
# ★   ⇒ ★ 与「完全未配置」是两种语义 ⇒ ★ 连不上时网关**只 Warn**、★ 不阻塞启动
# ★   （★ cmd/gateway/main_redis_sessions.go:101#setupRedisSessionDeps ★ 逐字：
# ★   slog.Warn("session manager: redis ping failed", …) ★）
check_redis_optional() {
  local r_state r_nets overlap="" n
  if ! r_state="$(docker ps -a --filter 'name=^nbjl-redis$' --format '{{.Names}} {{.State}}' 2>/dev/null)"; then
    echo "★ 预检跳过：★ docker ps 失败 ⇒ ★ **本轮不可验** ★"
    exit 78
  fi
  if [ -z "$r_state" ]; then
    warn "nbjl-redis（会话存储）" \
      "docker ps -a --filter name=^nbjl-redis$ 实测**无输出** ⇒ ★ 容器不在；★ 但 compose 仍把 LLM_GATEWAY_REDIS_ADDR 设成 nbjl-redis:6379 ⇒ ★ **地址已配** ⇒ ★ 连不上时网关只 Warn（★ cmd/gateway/main_redis_sessions.go:101#setupRedisSessionDeps ★）⇒ ★ **不会挡住启动**、★ 只是会话管理降级（★ L373 轮 §③③ 实测同款 ★）" \
      "起一个 nbjl-redis 并接到 shared-infra；★ 或接受降级（★ 会话存储半残 ★）"
    return
  fi
  r_nets="$(docker inspect nbjl-redis --format '{{range $k,$v := .NetworkSettings.Networks}}{{$k}} {{end}}' 2>/dev/null || true)"
  if [ -z "$r_nets" ]; then
    r_nets="（未读到）"
  fi
  for n in $GATEWAY_NETWORKS; do
    case " ${r_nets} " in
      *" ${n} "*) overlap="${overlap}${n} " ;;
    esac
  done
  if [ -z "$overlap" ]; then
    warn "nbjl-redis（会话存储）" \
      "docker ps -a 实测容器在（★ ${r_state} ★）、★ 但 docker inspect 实测它所在的网络＝${r_nets}；★ 与网关的网络 ${GATEWAY_NETWORKS} 无交集 ⇒ ★ 容器 DNS 解析不到 nbjl-redis ⇒ ★ 同样只 Warn、★ 不阻塞启动" \
      "把 nbjl-redis 接到 shared-infra；★ 或接受降级（★ 会话存储半残 ★）"
  else
    pass "nbjl-redis（会话存储）" \
      "docker ps -a 实测容器在（★ ${r_state} ★）、★ docker inspect 实测它所在的网络＝${r_nets}（★ 与网关有交集 ${overlap}★）"
  fi
}

# ═══════════════════════════════════════════════════════════════════
# ★ ④ 四个 bind 源目录的权限 —— ★ 阻塞 ★
# ═══════════════════════════════════════════════════════════════════
# ★ 依据：★ 宿主上不存在时 docker 会**自动创建、属主 root:root** ⇒ ★ 而镜像跑在
# ★   非 root 的 appuser（★ Dockerfile.local-arm64:35 逐字 USER appuser ★）⇒ ⇒
# ★   **首次部署即 permission denied**；★ 其中 LLM_GATEWAY_LOG_FILE 正落在 logs 里
# ★   （★ L373 轮 §③④ 实测 ★）⇒ ★ **写不进日志文件 ⇒ 启动即失败** ★
# ★
# ★ 判据口径：★ 宿主上能**免 root 读出来**的代理指标是「others 有写位」（★ o+w ★）
# ★   ⇒ ★ 那正是 L376 那条修法（★ mkdir ＋ chmod 0777 ★）所保证的性质 ★
# ★   ⇒ ★ 属主/uid 对应关系读不出来（★ 容器内 uid 由镜像决定 ★）⇒ ★ 只报实测
# ★   权限位与属主、★ 结论按 o+w 判 ★
check_bind_dirs() {
  local d p ls_line mode owner ow detail="" bad="" img_user
  img_user="$(docker image inspect "${IMAGE_TAG}" --format '{{.Config.User}}' 2>/dev/null || true)"
  if [ -z "$img_user" ]; then
    img_user="（本机无该镜像、★ 读不到 ★）"
  fi
  for d in $BIND_DIRS; do
    p="${LOCAL_DATA_ROOT}/${d}"
    if [ ! -d "$p" ]; then
      bad="${bad}${d}（不存在）"
      detail="${detail}${d}=不存在; "
      continue
    fi
    ls_line="$(ls -ld "$p" 2>/dev/null || true)"
    mode="${ls_line%% *}"
    owner="$(printf '%s' "$ls_line" | awk '{print $3":"$4}')"
    ow="${mode:8:1}"
    if [ "$ow" = "w" ]; then
      detail="${detail}${d}=${mode}/${owner}/others 可写; "
    else
      bad="${bad}${d}（${mode} ${owner}、others 无写位）"
      detail="${detail}${d}=${mode}/${owner}/others 不可写; "
    fi
  done
  if [ -n "$bad" ]; then
    block "四个 bind 源目录的权限" \
      "ls -ld 实测 ${LOCAL_DATA_ROOT} 下各目录＝${detail%; }；★ 不合格的有 ${bad}；★ 容器最终用户＝${img_user}（★ docker image inspect 实测 ★）⇒ ★ 缺失时 docker 会建成 root:root（★ 而容器是非 root ★）⇒ ★ **写不进去 ⇒ 启动即失败**（★ L373 轮 §③④ 实测同款 ★）" \
      "先把缺失的目录建出来、★ 并把已存在的那些放开写权限（★ 例：chmod 0777 那个目录 ★；★ 这正是 L376 那条修法 ★）"
  else
    pass "四个 bind 源目录的权限" \
      "ls -ld 实测 ${LOCAL_DATA_ROOT} 下各目录＝${detail%; }；★ 容器最终用户＝${img_user} ⇒ ★ 都可写"
  fi
}

# ── 判据清单（★ 契约：★ 门脚本按这三行做静态判读 ★）──────────────────
# ★ 阻塞项：★ 缺了这次部署就不可能成功 ⇒ 非零退出码 ★
CHECKS_BLOCKING="check_external_networks check_pg_reachable check_bind_dirs"
# ★ 降级项：★ 缺了仍能起、★ 只是功能打折 ⇒ **只 Warn、★ 不影响退出码** ★
CHECKS_DEGRADED="check_redis_optional"
# ★ 输出顺序（★ 让 [1/4]…[4/4] 按序出现 ★；★ 它的集合必须等于上面两行之和 ★）
CHECKS_ORDER="check_external_networks check_pg_reachable check_redis_optional check_bind_dirs"

echo "==> v4 本地部署前可达性预检（★ 只读、★ 不改宿主状态 ★）"

__idx=0
for __c in $CHECKS_ORDER; do
  __idx=$((__idx + 1))
  "$__c"
done
unset __c

echo
if [ "$BLOCK_COUNT" -gt 0 ]; then
  printf '★ 预检结论：★ %s 条阻塞项（★ 缺了这次部署就不可能成功 ★）⇒ ★ **不进入 compose up** ★\n' "$BLOCK_COUNT"
  if [ "$WARN_COUNT" -gt 0 ]; then
    printf '★ 另有 %s 条降级项（★ 不阻塞、★ 但功能打折 ★）\n' "$WARN_COUNT"
  fi
  exit 1
fi
printf '★ 预检结论：★ 0 条阻塞项、★ %s 条降级项 ⇒ ★ **可以进入 compose up** ★\n' "$WARN_COUNT"
exit 0

# =====================================================================
# ★ 判定依据（★ 四条各自的阻塞/降级归类、★ 以及它引用的事实 ★）★★
#
# ★ ① 外部网络 acc-local-net / shared-infra ⇒ **阻塞** ★
# ★   事实：★ docker-compose.v4-local.yml 的 networks 段把两条都写成 external: true
# ★   ⇒ ★ 缺失时 compose 在**解析阶段**就失败、★ 零副作用（★ L373 轮 §③② 实测 ★）
# ★   ⇒ ★ 缺了就**根本起不来** ⇒ 阻塞 ★
#
# ★ ② 中心 PG 的网络可达性 ⇒ **阻塞** ★
# ★   事实：★ compose 的 DSN 是 postgres://…@llm-gateway-pg:5432/… ⇒ ★ 靠容器 DNS
# ★   ⇒ ★ 容器 DNS 只在**同一网络内**按容器名解析 ⇒ ★ pg 不与网关同网就解析不到
# ★   ⇒ ★ 且 L373 轮 §② 实测 pg 只在 bridge、★ 未发布任何端口 ⇒ ★ 宿主侧也连不上
# ★   ⇒ ★ 连不上 DB 的网关**起来也干不了活** ⇒ 阻塞 ★
#
# ★ ③ nbjl-redis ⇒ **降级**（★ 不阻塞 ★）
# ★   事实：★ compose 把 LLM_GATEWAY_REDIS_ADDR 设成 nbjl-redis:6379 ⇒ ★ **地址已配**
# ★   ⇒ ★ 与「完全未配置」是两种语义 ⇒ ★ cmd/gateway/main_redis_sessions.go:101
# ★   #setupRedisSessionDeps 走的是 slog.Warn("session manager: redis ping failed")
# ★   ⇒ ★ **只 Warn、★ 不阻塞启动** ⇒ ★ 但会带着半残的会话管理起来 ⇒ 降级 ★
#
# ★ ④ 四个 bind 源目录的权限 ⇒ **阻塞** ★
# ★   事实：★ 宿主上不存在时 docker 自动创建、属主 root:root（★ L373 轮 §③④ 实测 ★）
# ★   ⇒ ★ 而 Dockerfile.local-arm64:35 逐字 USER appuser ⇒ ★ 镜像跑在非 root
# ★   ⇒ ★ 容器内那个用户写不进去 ⇒ ★ LLM_GATEWAY_LOG_FILE 就在 logs 里
# ★   ⇒ ★ **日志写不进去 ⇒ 启动即失败** ⇒ 阻塞 ★
# =====================================================================
