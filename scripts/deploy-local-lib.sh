#!/usr/bin/env bash
# Shared local deployment primitives. This file is sourced by deploy-local.sh.
set -euo pipefail

_dl_die() { printf 'error: %s\n' "$*" >&2; return 1; }
_dl_have() { command -v "$1" >/dev/null 2>&1; }
_dl_bool() { [[ "${1:-}" == 1 || "${1:-}" == true || "${1:-}" == yes ]]; }

# Run a command under a wall-clock cap, portably.
#
# ## 为什么不能直接用 GNU timeout
#
# `timeout` 是 coreutils 的可执行文件，**stock macOS 默认没有**（装了 coreutils
# 之后命令名还叫 `gtimeout`）。此前本文件直接写 `timeout 5 docker info`，于是
# 在 macOS 上：
#
#   1. 该命令以 127 失败（command not found）；
#   2. `DL_DOCKER` 恒为 0；
#   3. **整块 docker 探测被跳过**——即使 Docker Desktop 正在运行也不会走 docker
#      路径，且没有任何报错。
#
# 讽刺的是这段守卫的注释写明它是给「macOS Docker Desktop 繁忙时 docker info 卡住」
# 加的：防护为 macOS 而加，却在 macOS 上把功能整个关掉了。同一根因还让
# tests/deploy_local_contract_test.sh、scripts/deploy-local-preflight_test.sh、
# scripts/deploy-local-frontend_test.sh 三套测试在 macOS 上直接红。
#
# ## 回退顺序
#
# timeout → gtimeout（macOS coreutils）→ 纯 bash 轮询看门狗。
# 最后一级**不能**退化成「直接跑」：调用方要的就是别被卡死的守护进程拖住。
# 轮询每 0.2s 判一次 deadline，命中即 TERM；正常完成返回真实退出码，超时统一
# 返回 124（GNU timeout 的约定）。本文件现有调用点只判零/非零，保留 124 是为
# 后续调用方留出区分能力。
#
# 语义与 GNU timeout 一致：只对**直接子进程**发信号。若被限时的命令是个 shell
# wrapper 且自己 fork 了长命子进程（典型 `bash -c 'sleep 30'`），wrapper 被杀后
# 孙进程仍会跑完并持有继承来的 stdout —— 这不是回归，GNU timeout 同样如此。
# 需要连子孙一起收的调用点应自行使用进程组（setsid / kill -- -pgid）。
_dl_timeout() {
  local deadline pid rc=0 dur="$1"
  deadline=$(( $(date +%s) + dur ))
  shift
  if _dl_have timeout; then
    timeout "$dur" "$@"
    return $?
  fi
  if _dl_have gtimeout; then
    gtimeout "$dur" "$@"
    return $?
  fi
  "$@" &
  pid=$!
  while kill -0 "$pid" 2>/dev/null; do
    if (( $(date +%s) >= deadline )); then
      kill -TERM "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
      return 124
    fi
    sleep 0.2
  done
  wait "$pid" || rc=$?
  return "$rc"
}

# Fail-closed guard for dl_wait_pg_isready (DL_PG_PREFLIGHT_REQUIRED=1) and
# any other lib primitive that must TERMINATE the deploy, not merely return
# nonzero — a bare return would fall through `|| true` callers and fail open.
# deploy-local.sh defines its own branded die() after sourcing this file and
# overrides this fallback; the fallback exists so sourcing the lib alone
# (tests, upgrade/seamless tooling) never degrades `die` into
# "command not found" (exit 127) where fail-closed only holds by accident.
if ! declare -F die >/dev/null 2>&1; then
  die() { printf 'error: %s\n' "$*" >&2; exit 1; }
fi

# Use native paths for the current shell. Git Bash/MSYS accepts /d/kaixuan,
# while the displayed contract remains D:/kaixuan.
dl_default_root() {
  local os
  os=$(uname -s 2>/dev/null || printf unknown)
  case "$os" in
    Darwin) printf '%s\n' "$HOME/kaixuan/llm-gateway-go" ;;
    Linux) printf '%s\n' "/opt/kaixuan/llm-gateway-go" ;;
    MINGW*|MSYS*|CYGWIN*)
      if [[ -d /d && -w /d ]]; then printf '%s\n' '/d/kaixuan/llm-gateway-go';
      elif [[ -d /c && -w /c ]]; then printf '%s\n' '/c/kaixuan/llm-gateway-go';
      else printf '%s\n' "$HOME/kaixuan"; fi
      ;;
    *) printf '%s\n' "$HOME/kaixuan/llm-gateway-go" ;;
  esac
}

# The unified deploy-local entry point intentionally ignores the legacy
# INSTALL_ROOT variable, whose historical default was under ~/Downloads. Use
# only the explicit new override or the OS-specific default.
dl_root() { printf '%s\n' "${LLM_GATEWAY_ROOT:-$(dl_default_root)}"; }
dl_bin_dir() { printf '%s\n' "$(dl_root)/bin"; }
dl_run_dir() { printf '%s\n' "$(dl_root)/run"; }

# Shared service root (multi-project). The PostgreSQL and Redis data live here
# so multiple project installs on this host can reuse them. Override only when
# the host layout intentionally differs.
dl_default_shared_root() {
  local os
  os=$(uname -s 2>/dev/null || printf unknown)
  case "$os" in
    Darwin) printf '%s\n' "$HOME/kaixuan" ;;
    Linux) printf '%s\n' "/opt/kaixuan" ;;
    MINGW*|MSYS*|CYGWIN*)
      if [[ -d /d && -w /d ]]; then printf '%s\n' '/d/kaixuan';
      elif [[ -d /c && -w /c ]]; then printf '%s\n' '/c/kaixuan';
      else printf '%s\n' "$HOME/kaixuan"; fi
      ;;
    *) printf '%s\n' "$HOME/kaixuan" ;;
  esac
}
# 2026-09-23：递归自引用 ${KAIXUAN_ROOT:-${KAIXUAN_ROOT:-...}} 的 KAIXUAN_ROOT
# 会被原样吐出（如 `${KAIXUAN_ROOT:-/Users/xutaohuang/kaixuan}`），导致下游
# `docker --mount source=...` 报 "invalid mount path: ... must be absolute"。
# 用绝对路径白名单守门：路径必须以 `/` 开头才算可信，否则回退到默认
# `dl_default_shared_root` 并 warn 一次，避免下游 6 处的 SHARED_*_DIR 都被污染。
# R59 审计（S8-F1）：552770c96 的守门被 81e4ab932（T2 轮取远端消冲突）整体
# 回滚且零红灯——本轮原样恢复，并补契约测试防再犯。
dl_shared_root() {
  local v="${KAIXUAN_ROOT:-$(dl_default_shared_root)}"
  if [[ "$v" != /* || "$v" =~ \$\{[A-Za-z_][A-Za-z0-9_]*:- ]]; then
    printf '[deploy-local] warning: KAIXUAN_ROOT=%s looks recursive or non-absolute; falling back to %s\n' "$v" "$(dl_default_shared_root)" >&2
    v="$(dl_default_shared_root)"
  fi
  printf '%s\n' "$v"
}
dl_shared_pg_dir() {
  # 2026-10-20：LLM_GATEWAY_PG_DATA_DIR 覆盖。
  #
  # 本仓 local-dev 脚本（scripts/local-dev/recreate-llm-gateway-pg.sh:51、
  # scripts/local-dev/recover-pg-citus-image.sh:81）早就把 LLM_GATEWAY_PG_DATA_DIR
  # 当作「PG 数据目录在哪」的既有契约，但 deploy-local 的 shared 目录推导只看
  # KAIXUAN_ROOT ⇒ 一个**故意**指向别处的集群（本机是 ~/kaixuan/postgres-citus，
  # 承载 citus 13.3 + citus_columnar + vector，见 admin/data_lifecycle_storage.go:1001
  # 与 docs/audit/2026-10-20-request-logs-session-turns-复核轮.md:440）会被
  # migrate_existing_pg_to_shared 判成「不在 shared 位置」⇒ 触发搬迁回
  # $KAIXUAN_ROOT/postgres，**把运维刻意选定的目录换掉**（并且那一跳本身还带着
  # 硬编码宿主端口的缺陷，见 deploy-local.sh 的 migrate_existing_pg_to_shared）。
  #
  # 覆盖优先级：LLM_GATEWAY_PG_DATA_DIR（绝对路径）> $KAIXUAN_ROOT/postgres。
  # 非绝对路径的覆盖值一律忽略并告警——docker --mount 的 source 必须是绝对路径。
  local override="${LLM_GATEWAY_PG_DATA_DIR:-}"
  if [[ -n "$override" ]]; then
    if [[ "$override" == /* ]]; then
      printf '%s\n' "${override%/}"
      return 0
    fi
    printf '[deploy-local] warning: LLM_GATEWAY_PG_DATA_DIR=%s is not absolute; ignoring the override\n' "$override" >&2
  fi
  local v; v=$(dl_shared_root)
  if [[ "$v" != /* ]]; then
    printf '[deploy-local] warning: shared_root=%s is non-absolute; falling back to %s/postgres\n' "$v" "$(dl_default_shared_root)" >&2
    v="$(dl_default_shared_root)"
  fi
  printf '%s\n' "${v%/}/postgres"
}
# 物理路径（解析软链）。用于「容器数据目录 == 共享目录吗」这类判定：
# 宿主机上容器数据目录常以软链形态挂在共享根下（例如
# ~/kaixuan/postgres -> postgres-citus），字符串比较会把它误判成
# 「未绑定共享目录」⇒ 触发一次几百 MB 级数据搬迁 + 容器重建；重建固定
# 占用 5432，在该端口已被别的实例占用的机器上直接失败 ⇒ 整个部署中止。
# 目录不存在时回退到「压缩连续斜杠 + 去尾斜杠」的旧归一化，保证调用方
# 仍能比较字符串（不静默返回空串）。
dl_physical_path() {
  local p="${1:-}"
  [[ -n "$p" ]] || return 0
  local resolved=""
  resolved=$(cd -- "$p" 2>/dev/null && pwd -P) || resolved=""
  if [[ -z "$resolved" ]]; then
    resolved=$(printf '%s' "$p" | tr -s '/' | sed 's:/*$::')
  fi
  printf '%s\n' "$resolved"
}
# 两个目录是否指向**同一份数据**（物理路径相同即同一份）。
# 空输入一律判否：调用方据此区分「无法判定」与「确实不同」。
dl_same_physical_dir() {
  local a="${1:-}" b="${2:-}"
  [[ -n "$a" && -n "$b" ]] || return 1
  local pa pb
  pa=$(dl_physical_path "$a")
  pb=$(dl_physical_path "$b")
  [[ -n "$pa" && "$pa" == "$pb" ]]
}
dl_shared_redis_dir() { printf '%s\n' "$(dl_shared_root)/redis"; }

# 2026-10-20：重建 PG 容器时**沿用原容器实际发布的宿主端口**。
#
# deploy-local.sh 的 migrate_existing_pg_to_shared 过去硬编码
# `-p 127.0.0.1:5432:5432`，有两个各自会炸的后果：
#  (1) 宿主 5432 已被别的容器占用时 docker run 直接失败。本机实测 5432 被
#      acc-pg17 占着，而 llm-gateway-pg 发布在 127.0.0.1:54318 ⇒ 搬迁必炸。
#  (2) 即使 5432 恰好空闲，重建后的容器监听 5432，容器 env 里的 DSN 却仍写
#      @127.0.0.1:54318 ⇒ 网关去连一个没人监听的端口。
# 端口与 DSN 必须成对沿用，所以从原容器的 Ports 里读回 (HostIp, HostPort)。
#
# 抽成独立函数是为了让契约测试**不依赖 docker** 就能驱动这段推导
# （见 tests/deploy_local_contract_test.sh）。
#
# 参数：$1=宿主 IP（可空）、$2=宿主端口（可空）。
# 覆盖：LLM_GATEWAY_PG_PORT_BIND（ip:port:port，与
#       scripts/local-dev/recreate-llm-gateway-pg.sh:52 同一契约）优先级最高。
# 输出："ip:hostport:5432"。
dl_pg_publish_spec() {
  local host_ip="${1:-}" host_port="${2:-}" override="${LLM_GATEWAY_PG_PORT_BIND:-}"
  if [[ -n "$override" && "$override" =~ ^[0-9.]+:[0-9]+:[0-9]+$ ]]; then
    printf '%s\n' "$override"
    return 0
  fi
  [[ "$host_ip" =~ ^[0-9.]+$ ]] || host_ip=127.0.0.1
  [[ "$host_port" =~ ^[0-9]+$ ]] || host_port=5432
  printf '%s:%s:5432\n' "$host_ip" "$host_port"
}
dl_pg_log_dir() { printf '%s\n' "$(dl_shared_pg_dir)/logs"; }
dl_pg_backup_dir() { printf '%s\n' "$(dl_shared_pg_dir)/backups"; }
dl_pg_run_dir() { printf '%s\n' "$(dl_shared_pg_dir)/run"; }
dl_redis_log_dir() { printf '%s\n' "$(dl_shared_redis_dir)/logs"; }
dl_redis_run_dir() { printf '%s\n' "$(dl_shared_redis_dir)/run"; }

dl_active_version() { local p; p="$(dl_bin_dir)/current"; [[ -L "$p" ]] && basename "$(readlink "$p")" || true; }
dl_layout() {
  local r; r=$(dl_root)
  printf 'root=%s\nattachments=%s/attachments\nbin=%s/bin\nbackups=%s/backups\nlogs=%s/logs\nraw_logs=%s/raw-logs\nrun=%s/run\n' "$r" "$r" "$r" "$r" "$r" "$r" "$r"
  printf 'shared_root=%s\nshared_pg_dir=%s\nshared_pg_logs=%s\nshared_pg_backups=%s\nshared_redis_dir=%s\nshared_redis_logs=%s\n' \
    "$(dl_shared_root)" "$(dl_shared_pg_dir)" "$(dl_pg_log_dir)" "$(dl_pg_backup_dir)" "$(dl_shared_redis_dir)" "$(dl_redis_log_dir)"
}

dl_prepare_layout() {
  # need_pg/need_redis are retained for backwards compatibility with callers
  # that toggle a local Docker dependency. Service data lives under the shared
  # root now, so the project directory no longer creates postgres/redis.
  local need_pg=${1:-0} need_redis=${2:-0} r; r=$(dl_root)
  mkdir -p "$r/attachments" "$r/bin" "$r/backups" "$r/logs" "$r/raw-logs" "$r/run"
  # R37: removed a no-op `if _dl_bool "$need_pg" || _dl_bool "$need_redis"; then :; fi`
  # left over from the shared-root migration (params kept for caller compat).
}

dl_prepare_shared_service_dirs() {
  # Always create service-owned subdirectories so logs and backups have a
  # deterministic location regardless of who owns the underlying data.
  local pg; pg=$(dl_shared_pg_dir)
  local redis; redis=$(dl_shared_redis_dir)
  mkdir -p "$pg/logs" "$pg/backups" "$pg/run"
  mkdir -p "$redis/logs" "$redis/run"
}

# Archive and optionally remove the obsolete ~/Downloads/llm-gateway-files
# tree. Off by default; callers must set DL_CLEANUP_DOWNLOADS=1.
dl_cleanup_legacy_downloads() {
  [[ "${DL_CLEANUP_DOWNLOADS:-0}" == 1 ]] || { printf '[deploy-local] --cleanup-downloads not set; legacy Downloads copies left in place\n'; return 0; }
  local legacy="$HOME/Downloads/llm-gateway-files" archive
  [[ -d "$legacy" ]] || { printf '[deploy-local] no legacy Downloads copy at %s\n' "$legacy"; return 0; }
  dl_prepare_shared_service_dirs
  archive="$(dl_pg_backup_dir)/downloads-legacy-$(date -u +%Y%m%dT%H%M%SZ).tar.gz"
  printf '[deploy-local] archiving legacy Downloads copy to %s\n' "$archive"
  mkdir -p "$(dl_pg_backup_dir)"
  tar -C "$legacy" -czf "$archive" . || printf '[deploy-local] warning: failed to archive legacy Downloads copy\n'
  chmod 0600 "$archive"
  local sub
  for sub in postgres redis bin; do
    [[ -d "${legacy:?}/$sub" ]] || continue
    rm -rf "${legacy:?}/$sub" && printf '[deploy-local] removed %s/%s\n' "$legacy" "$sub"
  done
  printf '[deploy-local] legacy Downloads cleanup completed; review %s before deleting\n' "$archive"
}

# ---------------------------------------------------------------------------
# Host-first discovery (2026-10-10)
#
# 为什么改成「主机优先」：旧顺序先扫 docker 容器，扫到就直接把 DL_DB_MODE /
# DL_REDIS_MODE 定成 docker，主机上真实跑着的 pg/redis（源码编译的 pg18 +
# columnar、本机 redis）反而被跳过。目标要求「从主机到 docker 中寻找，以主机
# 上的优先匹配」，所以探测顺序必须是 host → docker → 自动安装。
#
# 主机探测只在**真的能连上并通过健康检查**时才认领：
#   - PG：psql SELECT 1（无 psql 时退回 pg_isready，再退回 TCP）
#   - Redis：redis-cli PING → PONG
# 这样「端口在监听但服务是坏的」不会被误判成可用实例。
# ---------------------------------------------------------------------------

# Candidate host ports for a locally-installed service. Ports already claimed
# by an explicit caller override stay authoritative and are probed first.
# 5432 是标准口；54318 是本机 kaixuan/pg18 实例（见 ~/kaixuan/scripts/verify-pg18.sh）。
dl_host_pg_candidate_ports() {
  local p
  for p in "${LLM_GATEWAY_PG_PORT:-}" "${PGPORT:-}" 5432 54318; do
    [[ -z "$p" ]] && continue
    printf '%s\n' "$p"
  done | awk 'NF && !seen[$0]++'
}

# Host-native pg/redis binaries that this repo's sibling installs (kaixuan
# tree) drop into ~/kaixuan. They are NOT on PATH by default, so every probe
# below prepends the known prefixes instead of assuming a login shell.
dl_host_bin_prefixes() {
  local shared; shared=$(dl_default_shared_root 2>/dev/null || printf '%s' "$HOME/kaixuan")
  printf '%s\n' "$shared/pg18/bin" "$shared/redis/bin" "$shared/deps/bin"
}

# Run a probe binary, preferring host-native installs over PATH.
dl_host_run() {
  local bin="$1"; shift
  local prefix
  while read -r prefix; do
    [[ -x "$prefix/$bin" ]] && { "$prefix/$bin" "$@"; return $?; }
  done < <(dl_host_bin_prefixes)
  command -v "$bin" >/dev/null 2>&1 && { "$bin" "$@"; return $?; }
  return 127
}

dl_host_have() {
  local bin="$1" prefix
  while read -r prefix; do
    [[ -x "$prefix/$bin" ]] && return 0
  done < <(dl_host_bin_prefixes)
  command -v "$bin" >/dev/null 2>&1
}

# Prepend the host-native bin dirs to PATH so the rest of the deploy can
# invoke psql/redis-cli/pg_ctl without assuming a login shell profile. The
# tier-2 probes resolve those binaries through dl_host_bin_prefixes, but the
# deploy body (psql_query, dl_wait_pg_isready, migrate helpers) still uses
# plain `psql`/`redis-cli` lookups — on a machine whose only PG client is
# ~/kaixuan/pg18/bin/psql those lookups failed with "psql is required" and
# killed the deploy AFTER the host instance had already been claimed.
dl_export_host_bin_path() {
  local prefix new_path="$PATH"
  while read -r prefix; do
    [[ -d "$prefix" ]] || continue
    case ":$new_path:" in *":$prefix:"*) continue ;; esac
    new_path="$prefix:$new_path"
  done < <(dl_host_bin_prefixes)
  [[ "$new_path" == "$PATH" ]] && return 0
  export PATH="$new_path"
  printf '[deploy-local] host-discover: PATH += %s\n' "$(dl_host_bin_prefixes | paste -sd: -)" >&2
}

# Health-check a host PostgreSQL. Sets DL_HOST_PG_PORT / DL_HOST_PG_USER /
# DL_HOST_PG_DB on success. User precedence: caller override > PGUSER > $USER.
# ★ 2026-11-30 审计轮修：$USER 在**非登录 shell / 容器**里可能未设置
#   （GitHub runner 的登录 shell 有设）⇒ 在 set -u 下 `${PGUSER:-$USER}` 抛
#   「USER: unbound variable」⇒ **整个函数直接崩** ⇒ 本仓的统一验收门
#   （verify.sh）在容器 / CI 镜像里跑不到这一关就断 ⇒ 门在「能跑的门」上是红的。
#   ⇒ 末位回退到 `id -un`（恒有值，且与 $USER 一致）⇒ 行为不变、依赖消失。
dl_pg_try_host() {
  local port user db pass=''
  user="${LLM_GATEWAY_PG_USER:-${PGUSER:-${USER:-$(id -un)}}}"
  db="${LLM_GATEWAY_PG_DATABASE:-llm_gateway}"
  # An explicit DSN from the caller already resolves its own endpoint; when it
  # points at loopback we can still use it as a health-checked host instance.
  if [[ -n "${LLM_GATEWAY_DATABASE_URL:-}" ]]; then
    local dsn_port dsn_user dsn_db
    dsn_port=$(printf '%s' "$LLM_GATEWAY_DATABASE_URL" | sed -nE 's|^postgres(ql)?://[^@]*@[^:]+:([0-9]+)/.*|\2|p')
    dsn_user=$(printf '%s' "$LLM_GATEWAY_DATABASE_URL" | sed -nE 's|^postgres(ql)?://([^:@/]+).*|\2|p')
    dsn_db=$(printf '%s' "$LLM_GATEWAY_DATABASE_URL" | sed -nE 's|^postgres(ql)?://[^@]*/([^?]+).*|\2|p')
    [[ -n "$dsn_port" ]] && port="$dsn_port"
    [[ -n "$dsn_user" ]] && user="$dsn_user"
    [[ -n "$dsn_db" ]] && db="$dsn_db"
  fi
  [[ -n "${LLM_GATEWAY_PG_PASSWORD:-}" ]] && pass="$LLM_GATEWAY_PG_PASSWORD"
  while read -r port; do
    [[ -z "$port" ]] && continue
    if dl_host_have psql; then
      # Probe the always-present `postgres` maintenance database rather than
      # the app database. A cluster whose llm_gateway database does not exist
      # yet is still a healthy, usable instance — the deploy creates that
      # database later. Connecting straight to $db would report "database
      # does not exist" and refuse to claim a live server, pushing a
      # docker-less host into the install path for no reason.
      if PGPASSWORD="$pass" _dl_timeout 5 "$(dl_host_bin_prefixes | head -1)/psql" -X -v ON_ERROR_STOP=1 -Atqc 'SELECT 1' \
           -h 127.0.0.1 -p "$port" -U "$user" -d postgres >/dev/null 2>&1; then
        DL_HOST_PG_PORT="$port"; DL_HOST_PG_USER="$user"; DL_HOST_PG_DB="$db"; DL_HOST_PG_PASS="$pass"
        return 0
      fi
    elif dl_host_have pg_isready; then
      if _dl_timeout 5 "$(dl_host_bin_prefixes | head -1)/pg_isready" -h 127.0.0.1 -p "$port" -U "$user" >/dev/null 2>&1; then
        DL_HOST_PG_PORT="$port"; DL_HOST_PG_USER="$user"; DL_HOST_PG_DB="$db"; DL_HOST_PG_PASS="$pass"
        return 0
      fi
    else
      # No client binary at all: a TCP handshake is advisory only (proves a
      # listener, not a working cluster). Accept it so a docker-less host with
      # a running PG is still claimed, and let dl_wait_pg_isready be the
      # fail-closed gate before the gateway starts.
      (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && { exec 3<&-; exec 3>&-
        DL_HOST_PG_PORT="$port"; DL_HOST_PG_USER="$user"; DL_HOST_PG_DB="$db"; DL_HOST_PG_PASS="$pass"; return 0; }
    fi
  done < <(dl_host_pg_candidate_ports)
  return 1
}

# Health-check a host Redis. Sets LLM_GATEWAY_REDIS_ADDR on PONG.
dl_redis_try_host() {
  dl_host_have redis-cli || return 1
  local port cli pass=''
  cli="$(dl_host_bin_prefixes | while read -r p; do [[ -x "$p/redis-cli" ]] && { printf '%s' "$p/redis-cli"; break; }; done)"
  [[ -n "${LLM_GATEWAY_REDIS_PASSWORD:-}" ]] && pass="$LLM_GATEWAY_REDIS_PASSWORD"
  while read -r port; do
    [[ -z "$port" ]] && continue
    if [[ -n "$pass" ]]; then
      _dl_timeout 5 "$cli" -h 127.0.0.1 -p "$port" -a "$pass" ping 2>/dev/null | grep -q PONG && {
        export LLM_GATEWAY_REDIS_ADDR="127.0.0.1:${port}"; DL_REDIS_MODE=host; return 0; }
    else
      _dl_timeout 5 "$cli" -h 127.0.0.1 -p "$port" ping 2>/dev/null | grep -q PONG && {
        export LLM_GATEWAY_REDIS_ADDR="127.0.0.1:${port}"; DL_REDIS_MODE=host; return 0; }
    fi
  done < <(dl_redis_host_listen_ports)
  return 1
}

# Detect without stopping or recreating anything. Results are exported for the
# caller and deliberately distinguish an existing service from a new local one.
#
# Order (2026-10-10, host-first): explicit caller config → host service →
# docker service. See the block comment above dl_host_pg_candidate_ports for
# why the host is probed before docker.
dl_detect_resources() {
  DL_DOCKER=0; DL_COMPOSE=0; DL_PG_CONTAINER=; DL_REDIS_CONTAINER=
  DL_PG_SOURCE=; DL_REDIS_SOURCE=; DL_PG_MOUNT_TYPE=; DL_REDIS_MOUNT_TYPE=
  DL_DB_MODE=none; DL_REDIS_MODE=none
  DL_HOST_PG_PORT=; DL_HOST_PG_USER=; DL_HOST_PG_DB=; DL_HOST_PG_PASS=

  # --- Tier 1: caller-supplied configuration is always authoritative. ---
  if [[ -n "${LLM_GATEWAY_DATABASE_URL:-}" ]]; then DL_DB_MODE=external; fi
  if [[ "${MINIMAL_DEPLOY:-0}" == 1 ]]; then
    DL_REDIS_MODE=minimal
  elif [[ -n "${LLM_GATEWAY_REDIS_ADDR:-}" ]]; then
    DL_REDIS_MODE=external
  fi

  # --- Tier 2: host-installed services (priority over docker). ---
  if [[ "$DL_DB_MODE" == none ]] && dl_pg_try_host; then
    DL_DB_MODE=host
    printf '[deploy-local] pg-discover: host → 127.0.0.1:%s db=%s\n' "$DL_HOST_PG_PORT" "$DL_HOST_PG_DB" >&2
    # Materialize a DSN for a host instance that was not caller-supplied, so
    # every downstream consumer (env file, migrations, pre-flight) sees one
    # canonical connection string instead of re-deriving host/port.
    if [[ -z "${LLM_GATEWAY_DATABASE_URL:-}" ]]; then
      local dsn_pass="$DL_HOST_PG_PASS"
      local creds="$DL_HOST_PG_USER"
      [[ -n "$dsn_pass" ]] && creds="${creds}:${dsn_pass}"
      export LLM_GATEWAY_DATABASE_URL="postgresql://${creds}@127.0.0.1:${DL_HOST_PG_PORT}/${DL_HOST_PG_DB}?sslmode=disable"
      export DATABASE_URL="$LLM_GATEWAY_DATABASE_URL"
      export LLM_GATEWAY_PG_USER="$DL_HOST_PG_USER" LLM_GATEWAY_PG_DATABASE="$DL_HOST_PG_DB"
    fi
  fi
  if [[ "${MINIMAL_DEPLOY:-0}" == 0 && "$DL_REDIS_MODE" == none ]] && dl_redis_try_host; then
    printf '[deploy-local] redis-discover: host → %s\n' "$LLM_GATEWAY_REDIS_ADDR" >&2
  fi
  # Any host-native service claimed → make its client binaries visible to the
  # deploy body for the rest of the run (see dl_export_host_bin_path).
  if [[ "$DL_DB_MODE" == host || "$DL_REDIS_MODE" == host ]]; then
    dl_export_host_bin_path
  fi

  # --- Tier 3: docker containers. Only consulted when the host has nothing. ---
  # 2026-09-18: docker info 偶发卡住（macOS Docker Desktop 繁忙时可能超时），
  # 导致 deploy-local.sh status 15s+ 挂死。加 timeout 5s 防护，超时时跳过
  # Docker 路径但不失败（外部 DSN/Redis 模式仍可用）。
  if [[ "$DL_DB_MODE" == none || "$DL_REDIS_MODE" == none ]]; then
  if _dl_have docker && _dl_timeout 5 docker info >/dev/null 2>&1; then
    DL_DOCKER=1
    _dl_timeout 3 docker compose version >/dev/null 2>&1 && DL_COMPOSE=1 || true
    for c in llm-gateway-pg postgres kx-citus; do
      if docker ps --format '{{.Names}}' 2>/dev/null | grep -Fxq "$c"; then DL_PG_CONTAINER=$c; break; fi
    done
    # Skip Redis detection in minimal mode
    if [[ "${MINIMAL_DEPLOY:-0}" == 0 ]]; then
      # Three-level Redis discovery: named → docker-scan → host ss+redis-cli.
      # The first level that yields a healthy endpoint short-circuits the rest.
      if dl_redis_try_named; then
        printf '[deploy-local] redis-discover: named → %s\n' "$DL_REDIS_CONTAINER" >&2
      elif dl_redis_try_scan; then
        printf '[deploy-local] redis-discover: scan → %s\n' "$DL_REDIS_CONTAINER" >&2
      fi
    fi
    # A host instance claimed in tier 2 keeps the slot: docker discovery below
    # may still set DL_DOCKER (used for the compose/dependency path), but it
    # must not downgrade a healthy host PG to a container.
    if [[ -n "$DL_PG_CONTAINER" && "$DL_DB_MODE" == none ]]; then
      DL_DB_MODE=docker
      DL_PG_SOURCE=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/var/lib/postgresql/data"}}{{.Source}}{{end}}{{end}}' "$DL_PG_CONTAINER" 2>/dev/null || true)
      DL_PG_MOUNT_TYPE=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/var/lib/postgresql/data"}}{{.Type}}{{end}}{{end}}' "$DL_PG_CONTAINER" 2>/dev/null || true)
    fi
    if [[ -n "$DL_REDIS_CONTAINER" && "$DL_REDIS_MODE" == none ]]; then
      DL_REDIS_MODE=docker
      DL_REDIS_SOURCE=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Source}}{{end}}{{end}}' "$DL_REDIS_CONTAINER" 2>/dev/null || true)
      DL_REDIS_MOUNT_TYPE=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Type}}{{end}}{{end}}' "$DL_REDIS_CONTAINER" 2>/dev/null || true)
    fi
  fi
  fi  # end tier-3 docker guard
  # Legacy fallbacks for hosts whose client binaries are only on PATH. The
  # host tier above already covers loopback instances; these catch a
  # pg_isready-only environment and keep the pre-host behavior intact.
  if [[ "$DL_REDIS_MODE" == none ]] && dl_redis_try_system; then
    printf '[deploy-local] redis-discover: system → %s\n' "$LLM_GATEWAY_REDIS_ADDR" >&2
  fi
  if [[ "$DL_DB_MODE" == none ]] && { _dl_have pg_isready || _dl_have psql; }; then
    if _dl_have pg_isready && pg_isready -h 127.0.0.1 -p "${PGPORT:-5432}" >/dev/null 2>&1; then DL_DB_MODE=host; fi
  fi
  export DL_DOCKER DL_COMPOSE DL_PG_CONTAINER DL_REDIS_CONTAINER DL_PG_SOURCE DL_REDIS_SOURCE DL_PG_MOUNT_TYPE DL_REDIS_MOUNT_TYPE DL_DB_MODE DL_REDIS_MODE
  export DL_HOST_PG_PORT DL_HOST_PG_USER DL_HOST_PG_DB DL_HOST_PG_PASS
}

# First-pass Redis discovery: check environment variable first, then fall back
# to hard-coded list of names the project or its siblings commonly use.
# Returns 0 and sets DL_REDIS_CONTAINER on success.
dl_redis_try_named() {
  local c
  # Check if user specified a Redis container name via environment variable
  if [[ -n "${LLM_GATEWAY_REDIS_CONTAINER:-}" ]]; then
    if docker ps --format '{{.Names}}' 2>/dev/null | grep -Fxq "$LLM_GATEWAY_REDIS_CONTAINER"; then
      if dl_redis_container_ping "$LLM_GATEWAY_REDIS_CONTAINER"; then
        DL_REDIS_CONTAINER=$LLM_GATEWAY_REDIS_CONTAINER
        return 0
      fi
    fi
  fi
  # Fall back to common names
  for c in nbjl-redis llm-gateway-redis redis kx-redis; do
    if docker ps --format '{{.Names}}' 2>/dev/null | grep -Fxq "$c"; then
      if dl_redis_container_ping "$c"; then
        DL_REDIS_CONTAINER=$c
        return 0
      fi
    fi
  done
  return 1
}

# Second-pass Redis discovery: scan running containers, look for images
# whose name looks like Redis / Valkey / cache, or ports that publish
# 6379/tcp. Validate with redis-cli PING inside the container before
# accepting the candidate.
dl_redis_try_scan() {
  local line name image ports
  while IFS=$'\t' read -r name image ports; do
    [[ -z "$name" ]] && continue
    [[ "$name" == "$DL_REDIS_CONTAINER" ]] && continue
    if [[ "$image" =~ (^|[/_-])(redis|valkey|cache)([/_-]|$) || "$ports" == *6379/tcp* ]]; then
      if dl_redis_container_ping "$name"; then
        DL_REDIS_CONTAINER=$name
        return 0
      fi
    fi
  done < <(docker ps --format '{{.Names}}\t{{.Image}}\t{{.Ports}}' 2>/dev/null)
  return 1
}

# Third-pass Redis discovery: probe host listeners on the canonical ports
# (6379 / 16379) using ss (preferred) or netstat, and confirm with
# redis-cli PING. Sets LLM_GATEWAY_REDIS_ADDR and DL_REDIS_MODE on success.
dl_redis_try_system() {
  _dl_have redis-cli || return 1
  local port
  while read -r port; do
    [[ -z "$port" ]] && continue
    if redis-cli -h 127.0.0.1 -p "$port" ping >/dev/null 2>&1; then
      export LLM_GATEWAY_REDIS_ADDR="127.0.0.1:${port}"
      DL_REDIS_MODE=system
      return 0
    fi
  done < <(dl_redis_host_listen_ports)
  return 1
}

# Probe a running Redis-shaped container with a non-destructive PING. The
# redis-cli binary is optional in alpine-based images; we tolerate its
# absence and still accept the container when the inspect result exposes
# a 6379 port, because future restart will be configured via the bind.
dl_redis_container_ping() {
  local name=$1
  docker exec "$name" sh -c 'command -v redis-cli >/dev/null 2>&1 && redis-cli PING' 2>/dev/null | grep -q PONG && return 0
  local ports; ports=$(docker inspect -f '{{.Config.Image}} {{range .NetworkSettings.Ports}}{{.PrivatePort}} {{end}}' "$name" 2>/dev/null || true)
  if [[ "$ports" == *' 6379 '* ]]; then
    printf '[deploy-local] redis-discover: %s lacks redis-cli but exposes 6379; trusting image/ports\n' "$name" >&2
    return 0
  fi
  return 1
}

# Enumerate candidate host ports for the system Redis fallback. Prefers
# `ss -ltn` (Linux) and falls back to `netstat -an` (macOS / older systems).
dl_redis_host_listen_ports() {
  if _dl_have ss; then
    ss -ltn 2>/dev/null | awk '
      tolower($0) ~ /:(6379|16379)[^0-9]/ {
        n = split($4, parts, ":"); print parts[n]
      }'
    return
  fi
  if _dl_have netstat; then
    netstat -an 2>/dev/null | awk '
      tolower($0) ~ /\.6379[^0-9]/ || tolower($0) ~ /\.16379[^0-9]/ {print "6379"}
    ' | sort -u
  fi
}

# A pre-existing container is never moved. If the detected bind mount lives
# outside the shared service directory, ensure the shared path resolves to
# that mount via a symlink. The shared service directories are multi-project
# roots, so linking is idempotent and never replaces existing entries.
dl_link_existing_data() {
  local pg_dir; pg_dir=$(dl_shared_pg_dir)
  local redis_dir; redis_dir=$(dl_shared_redis_dir)
  mkdir -p "$pg_dir" "$redis_dir"
  if [[ "${DL_DB_MODE:-}" == docker && -n "${DL_PG_SOURCE:-}" ]]; then
    if [[ ! -e "$pg_dir" && ! -L "$pg_dir" ]]; then
      ln -s "$DL_PG_SOURCE" "$pg_dir"
    fi
  fi
  if [[ "${DL_REDIS_MODE:-}" == docker && -n "${DL_REDIS_SOURCE:-}" ]]; then
    if [[ ! -e "$redis_dir" && ! -L "$redis_dir" ]]; then
      ln -s "$DL_REDIS_SOURCE" "$redis_dir"
    fi
  fi
}

dl_version_fields() {
  local f="${1:-$(dirname "$SCRIPT_DIR")/version.json}"
  [[ -f "$f" ]] || _dl_die "version file missing: $f"
  python3 - "$f" <<'PY'
import json, sys
x=json.load(open(sys.argv[1]))
for k in ('git_tag','git_sha','build_seq','build_date','version'):
    print(f'{k}={x.get(k, "")}')
PY
}

dl_release_name() {
  local f="$1" tag seq
  # 消费端是 RELEASE_VERSION="$(dl_release_name ...)" 赋值语境：函数内失败
  # 命令不触发 set -e（2026-09-05 陈旧二进制事故的 bash 怪癖），若静默继续
  # 到末尾 printf 会产出 ".0" 这类残缺版本号。此处把失败转成函数非零返回，
  # 让赋值语境的 set -e 在消费端触发。
  tag=$(python3 -c 'import json,sys; x=json.load(open(sys.argv[1])); print(x.get("git_tag") or x.get("version") or "dev")' "$f") || return 1
  seq=$(python3 -c 'import json,sys; x=json.load(open(sys.argv[1])); print(x.get("build_seq",0))' "$f") || return 1
  if [[ -z "$seq" ]]; then seq=0; fi
  [[ -n "$tag" && "$seq" =~ ^[0-9]+$ ]] || return 1
  printf '%s.%s\n' "$tag" "$seq"
}

dl_container_env() {
  local container="$1" key="$2"
  docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$container" 2>/dev/null \
    | sed -n "s/^${key}=//p" | head -n1
}

dl_sha256() {
  if _dl_have sha256sum; then sha256sum "$@"; elif _dl_have shasum; then shasum -a 256 "$@"; else _dl_die 'sha256sum or shasum is required'; fi
}

# Import .env.local keys that the calling environment left unset or empty.
# Caller-provided values stay authoritative (CI and production wrappers
# inject their own DSN), but gating the whole file on DATABASE_URL — the
# behavior this replaces — also dropped LLM_GATEWAY_SECRET_KEY whenever a
# deploy ran from a shell that had only the DSN exported: dl_write_env then
# emitted an empty key, the gateway started unable to sign admin sessions,
# every login returned "token generation failed", and previously issued
# tokens stopped verifying (incident 2026-09-05: every local deploy launched
# with DATABASE_URL preset). An empty caller value is treated as absent so
# exported-but-blank defaults still pick up the project configuration.
# Multi-line quoted values (PEM blocks in .env.local) survive because the
# sourcing subshell hands its environment over as NUL-delimited `env -0`
# records instead of line-parsed text.
dl_load_project_env() {
  local file="$1"
  if [[ ! -f "$file" ]]; then
    # Silent skip is how a deploy from a clean checkout (no gitignored
    # .env.local) came up with an empty LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY
    # and every stored credential undecryptable (incident 2026-09-05,
    # provider 587). Make the absence visible; deploy() gates the fatal case.
    printf '[deploy-lib] warning: %s not found; keys/DSN must all come from the calling environment\n' "$file" >&2
    return 0
  fi
  local kv key val
  # R55-F1b fix: the previous `_dl_safe_env_source ... >/dev/null 2>&1; env -0`
  # call silently DROPPED Python's NUL-delimited KEY=value records (the only
  # source of new env vars) and `env -0` runs in a different process, so it
  # never saw Python's os.environ writes either — the function was a no-op.
  # Replaced with a direct call into `<(...)` so bash reads the records.
  # Also moved the long context block OUT of `<(...)`: bash 5.x parses
  # process-substitution comments too aggressively and would segfault on
  # `${VAR}` / `(...)` characters inside them when this function was invoked
  # from a `()` subshell.
  while IFS= read -r -d '' kv; do
    key="${kv%%=*}"
    case "$key" in ''|*[!A-Za-z0-9_]*) continue ;; esac
    val="$(printenv "$key" || true)"
    if [[ -z "$val" ]]; then
      export "$key=${kv#*=}"
    fi
  done < <(_dl_safe_env_source "$file")
}

# _dl_safe_env_source — print KEY=value\0 records for _dl_load_project_env.
# Honors ${VAR} / $VAR interpolation from the current environment (and from
# values earlier in the same file, e.g. CRM_DATABASE_URL referencing the
# CRM_DB_USER assignment a few lines up), treats unquoted shell
# metacharacters (&, |, ;, (, ), <, >, `, $) as literal bytes, and accepts
# double- or single-quoted values verbatim. os.environ is updated as we
# parse so subsequent lines can reference earlier ones. Failure is non-fatal:
# the caller falls back to whatever was already in the calling environment.
_dl_safe_env_source() {
  local file="$1"
  python3 - "$file" <<'PY' || return 0
import os, re, sys

keys_re = re.compile(r'^([A-Za-z_][A-Za-z0-9_]*)=(.*)$')
export_re = re.compile(r'^export\s+')
var_ref_re = re.compile(r'\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)')

def expand(val):
    def repl(m):
        name = m.group(1) or m.group(2)
        return os.environ.get(name, '')
    return var_ref_re.sub(repl, val)

with open(sys.argv[1], encoding='utf-8') as fh:
    for raw in fh:
        line = raw.rstrip('\n').rstrip('\r')
        s = line.lstrip()
        if not s or s.startswith('#'):
            continue
        m = export_re.match(s)
        if m:
            s = s[m.end():]
        m = keys_re.match(s)
        if not m:
            continue
        key, raw_val = m.group(1), m.group(2)
        quoted = False
        quote_char = ''
        if len(raw_val) >= 2 and raw_val[0] == raw_val[-1] and raw_val[0] in ('"', "'"):
            quoted = True
            quote_char = raw_val[0]
            val = raw_val[1:-1]
        else:
            val = raw_val
        # Bash semantics: unquoted + double-quoted honor ${VAR}/$VAR
        # interpolation; single-quoted forbids ANY expansion (R55-F1b fix).
        if quote_char != "'":
            val = expand(val)
        os.environ[key] = val
        sys.stdout.buffer.write(f'{key}={val}\x00'.encode('utf-8'))
PY
}

# 12h 修订审计轮 2026-09-26（docs/handoff/20260926-probe-p02-longtail-throttle-audit.md
# §6.1 预防建议落地）：.env.local 重建曾丢 LLM_GATEWAY_ADMIN_PASSWORD（09-19，
# 旧 SSOT bin/2239/env 已不存在），sync_admin_password_from_env 对空密码只
# warn+skip、users 表留着旧 hash，凭据解密冒烟等到 ~2 分钟构建后才 401。
# deploy() 在 build 前调用本函数：用户名已设而密码为空时，冒烟与
# handleLogin 用同一 env，此形态必败，显式失败并给出修法。逃生口
# DL_ALLOW_EMPTY_ADMIN_PASSWORD=true（空密码管理员奇局）；两值同空维持
# 旧行为（sync 侧 warn+skip，不新增门槛）。
dl_admin_password_preflight() {
  if [[ -n "${LLM_GATEWAY_ADMIN_USER:-}" && -z "${LLM_GATEWAY_ADMIN_PASSWORD:-}" \
        && "${DL_ALLOW_EMPTY_ADMIN_PASSWORD:-false}" != "true" ]]; then
    _dl_die 'LLM_GATEWAY_ADMIN_USER is set but LLM_GATEWAY_ADMIN_PASSWORD is empty — the credential decrypt smoke would 401 after the build (fix .env.local / the calling environment, or set DL_ALLOW_EMPTY_ADMIN_PASSWORD=true to bypass)'
  fi
}

# 2026-09-29 R79 follow-up (audit 2026-09-28 §7.1 / §8.5 #2): .env.local lines
# 34-35 are gitignored and the repo had no machine-checked gate on the SK/CEK
# pair. Concurrent session 23:00 deployed 2300 with SK==CEK=identical 44-byte
# value (a CEK pasted into the SK slot); the gateway could not decrypt any
# stored credential, dispatch returned ErrNoRoute, the whole site 503'd for
# ~80 minutes. The two existing single-key guards were both satisfied:
#
#   * deploy() line 1111 `[[ -n SK ]] || die` — SK was non-empty
#   * gate_credential_encryption_key() line 995 — CEK was non-empty
#
# Neither asks "are they the same value?" or "are they long enough to be
# keys?"; the same-shape fix in deploy-local.sh would have to repeat after
# every future incident. This function adds the missing pair-level guard and
# runs once per deploy, BEFORE bump_local_version burns a build_seq.
#
# Invariants enforced:
#   1. SK != CEK when both are present (collision = definite bug; HS256
#      signing key and AES-256 credential encryption key must never share a
#      value, even though both are 32-byte secrets).
#   2. Each key >= 32 bytes — the minimum for either HS256 or AES-256. Short
#      values (placeholders, leftover fragments of an old deployment) cannot
#      be valid signing/encryption material.
#
# Both invariants are fail-closed by default; DL_ALLOW_KEY_DRIFT=true is the
# one explicit bypass and is logged so an audit trail exists. Either side
# empty is intentionally left to the existing single-key guards so clean CI
# environments (no .env.local at all) still pass through dl_load_project_env
# unchanged.
dl_key_drift_preflight() {
  local sk="${LLM_GATEWAY_SECRET_KEY:-}"
  local cek="${LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY:-}"

  # At least one side empty: leave it to the single-key guards
  # (deploy() line 1111 for SK, gate_credential_encryption_key for CEK).
  # Both empty is the clean-CI case and is never actionable.
  if [[ -z "$sk" || -z "$cek" ]]; then
    return 0
  fi

  local sk_len=${#sk} cek_len=${#cek}
  local problem=''
  if [[ "$sk" == "$cek" ]]; then
    problem="LLM_GATEWAY_SECRET_KEY and LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY are identical (${sk_len} bytes each); using the same value for the JWT signing key and the AES-256 credential encryption key produces a sitewide 503 with zero usable diagnostics (incident 2026-09-28 §7.1, deploy 2300). Check .env.local lines 34-35"
  elif (( sk_len < 32 )); then
    problem="LLM_GATEWAY_SECRET_KEY is only ${sk_len} bytes; the minimum for HS256 is 32 bytes (audit canonical length: 64 chars). Check .env.local line 34"
  elif (( cek_len < 32 )); then
    problem="LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY is only ${cek_len} bytes; the minimum for AES-256 is 32 bytes (audit canonical length: 44 chars). Check .env.local line 35"
  fi

  if [[ -z "$problem" ]]; then
    return 0
  fi

  if [[ "${DL_ALLOW_KEY_DRIFT:-false}" == "true" ]]; then
    printf '[deploy-lib] warning: DL_ALLOW_KEY_DRIFT=true bypassed key-drift check: %s\n' "$problem" >&2
    return 0
  fi

  _dl_die "$problem. Set DL_ALLOW_KEY_DRIFT=1 to bypass"
}

dl_write_env() {
  # docker --env-file consumes the file as KEY=value pairs without any shell
  # parsing. We avoid both %q-style backslash escapes and outer single
  # quotes because Docker does not strip them; values are written verbatim
  # unless they contain whitespace, in which case they are rejected because
  # DSNs and secret keys must not contain whitespace.
  local file="$1" port="$2"; umask 077
  local version_file log_file log_dir raw_log_dir attachment_dir backup_dir persistent_log_dir
  if [[ "${DL_DOCKER:-0}" == 1 ]]; then
    version_file=/opt/llm-gateway-go/version.json
    log_file=/opt/llm-gateway-go/logs/gateway.log
    log_dir=/opt/llm-gateway-go/logs
    raw_log_dir=/opt/llm-gateway-go/raw-logs
    attachment_dir=/opt/llm-gateway-go/attachments
    backup_dir=/opt/llm-gateway-go/backups
    persistent_log_dir=/opt/llm-gateway-go/logs
  else
    version_file="${LLM_GATEWAY_VERSION_FILE:-}"
    log_file="$(dl_root)/logs/gateway-${port}.log"
    log_dir="$(dl_root)/logs"
    raw_log_dir="$(dl_root)/raw-logs"
    attachment_dir="$(dl_root)/attachments"
    backup_dir="$(dl_root)/backups"
    persistent_log_dir="$log_dir"
  fi
  {
    printf 'LLM_GATEWAY_LISTEN=:%s\n' "$port"
    # R37: the CORS default was previously emitted twice with DIFFERENT
    # defaults (this one without localhost, the later one with) — docker
    # --env-file takes the last assignment, silently masking the divergence.
    # The later, more permissive default is the single source now.
    dl_emit_env_line LLM_GATEWAY_VERSION_FILE "$version_file"
    dl_emit_env_line LLM_GATEWAY_LOG_FILE "$log_file"
    dl_emit_env_line LLM_GATEWAY_LOG_DIR "$log_dir"
    dl_emit_env_line LLM_GATEWAY_RAW_LOG_DIR "$raw_log_dir"
    dl_emit_env_line LLM_GATEWAY_ATTACHMENT_DIR "$attachment_dir"
    dl_emit_env_line LLM_GATEWAY_BACKUP_DIR "$backup_dir"
    dl_emit_env_line LLM_GATEWAY_PERSISTENT_LOG_DIR "$persistent_log_dir"
    dl_emit_env_line LLM_GATEWAY_DATABASE_URL "${LLM_GATEWAY_DATABASE_URL:-}"
    dl_emit_env_line DATABASE_URL "${DATABASE_URL:-${LLM_GATEWAY_DATABASE_URL:-}}"
    # 2026-09-17：local 部署 2114 cutover 复盘 — gateway 内部
    # openDBWithBootRetry 默认 20s 预算不够覆盖 PG 在上一容器停服后的
    # 恢复窗口（cat /readyz 期间反复落 database:null）。脚本侧
    # dl_wait_pg_isready 已先行 SELECT 1 探测，理论上到这里 DSN 已可
    # 用；上调到 90s 作为 gateway 进程内的最后兜底，避免本地切流时偶发
    # 单次 ping 失败就触发 nil 降级。生产 245 走更保守默认 20s。
    # R37 fix (2026-09-17): the value MUST carry a duration unit ("90s") —
    # the gateway parses it with time.ParseDuration and a bare "90" fails
    # ("missing unit"), silently falling back to the 20s default and
    # neutralizing this defense layer (caught by R37 audit).
    dl_emit_env_line LLM_GATEWAY_DB_BOOT_RETRY_SECONDS "${LLM_GATEWAY_DB_BOOT_RETRY_SECONDS:-90s}"
    dl_emit_env_line LLM_GATEWAY_PG_DATA_DIR "$(dl_shared_pg_dir)"
    # In minimal mode, clear Redis configuration to force SQLite usage
    if [[ "${DL_REDIS_MODE:-}" == "minimal" ]]; then
      dl_emit_env_line LLM_GATEWAY_REDIS_ADDR ""
      dl_emit_env_line LLM_GATEWAY_REDIS_PASSWORD ""
    else
      dl_emit_env_line LLM_GATEWAY_REDIS_ADDR "${LLM_GATEWAY_REDIS_ADDR:-}"
      dl_emit_env_line LLM_GATEWAY_REDIS_PASSWORD "${LLM_GATEWAY_REDIS_PASSWORD:-}"
    fi
    dl_emit_env_line LLM_GATEWAY_REDIS_DB "${LLM_GATEWAY_REDIS_DB:-2}"
    dl_emit_env_line LLM_GATEWAY_REDIS_DATA_DIR "$(dl_shared_redis_dir)"
    dl_emit_env_line LLM_GATEWAY_SECRET_KEY "${LLM_GATEWAY_SECRET_KEY:-}"
    dl_emit_env_line LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY "${LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY:-}"
    dl_emit_env_line LLM_GATEWAY_DECRYPT_SMOKE_PROVIDER_ID "${LLM_GATEWAY_DECRYPT_SMOKE_PROVIDER_ID:-}"
    dl_emit_env_line LLM_GATEWAY_API_KEY "${LLM_GATEWAY_API_KEY:-}"
    dl_emit_env_line LLM_GATEWAY_ADMIN_API_KEY "${LLM_GATEWAY_ADMIN_API_KEY:-}"
    dl_emit_env_line LLM_GATEWAY_ADMIN_USER "${LLM_GATEWAY_ADMIN_USER:-}"
    dl_emit_env_line LLM_GATEWAY_ADMIN_PASSWORD "${LLM_GATEWAY_ADMIN_PASSWORD:-}"
    # Local gateways run URSM authoritative mode and the runtime requires the
    # system monitor opt-in; surface this for both Docker and native modes.
    dl_emit_env_line LLM_GATEWAY_SYSTEM_MONITOR_ENABLED "${LLM_GATEWAY_SYSTEM_MONITOR_ENABLED:-true}"
    # ★★ 2026-11-23（合并轮六 · 代上游登记）：★ 「请求/会话对账影子模式」开关
    # ★ （cmd/gateway/main.go:2007 用 os.Getenv 读）★ 上游 aac6602ab 带进来时
    # ★ **没进本白名单** ⇒ ★★ 容器形态下它【静默失效】（★ 不报错、不警告、只是
    # ★ 配置不生效）⇒ ★ 默认值必须为空（★ 未设时行为不变、★ 显式设了才开影子）。
    dl_emit_env_line LLM_GATEWAY_RECONCILIATION_SHADOW_ENABLED "${LLM_GATEWAY_RECONCILIATION_SHADOW_ENABLED:-}"
    # ★★ 2026-11-24（合并轮二十 · 代上游登记）：★ 对账的平台计费开关
    # ★ （domains/streaming/request_log_pipeline.go:1875 用 os.Getenv 读）
    # ★ ⇒ 与上面的影子开关同款后果：★ 没进本白名单 ⇒ ★★ 容器形态下【静默失效】
    # ★ （★ 不报错、不警告、只是配置不生效）⇒ ★ 默认值必须为空（★ 未设时行为不变）。
    dl_emit_env_line LLM_GATEWAY_RECONCILIATION_PLATFORM_BILLING_ENABLED "${LLM_GATEWAY_RECONCILIATION_PLATFORM_BILLING_ENABLED:-}"
    # ★★ 2026-11-24（合并轮二十 · 代上游登记）：★ 对账「日默认」开关
    # ★ （admin/capabilities.go:61 用 os.Getenv 读）★ 同款处置。
    dl_emit_env_line LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED "${LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED:-}"
    # ★★ 2026-12-20（12h 审计轮 · 代 wave2 登记）：★ 「OTel GenAI 语义约定指标」开关
    # ★ （internal/observability/genai_metrics.go:26 用 os.Getenv 读）★ wave2 提交
    # ★ 7e680ba03c 加了这个开关但**没进本白名单** ⇒ ★★ 容器形态下它【静默失效】
    # ★ （★ 不报错、不警告、只是配置不生效）⇒ ★ 默认值必须为空（★ 未设时行为不变、
    # ★ 显式设了才出 GenAI 指标序列）。
    dl_emit_env_line LLM_GATEWAY_OTEL_GENAI_METRICS_ENABLED "${LLM_GATEWAY_OTEL_GENAI_METRICS_ENABLED:-}"
    # ★★ 2026-12-20（12h 审计轮 · 代 wave2 登记）：★ 外部告警路由总开关
    # ★ （internal/observability/alertrouter/router.go:208 用 os.Getenv 读）★
    # ★ 同款后果：★ 没进本白名单 ⇒ ★★ 容器形态下【静默失效】⇒ ★ 默认值必须为空
    # ★ （★ 未设时行为不变＝告警路由保持关闭、零出网）。
    dl_emit_env_line LLM_GATEWAY_ALERT_ROUTER_ENABLED "${LLM_GATEWAY_ALERT_ROUTER_ENABLED:-}"
    # ★★ 2026-12-22（MCP 整合收口 · 六道长期红门）：★ 基础设施查询代理开关
    # ★ （internal/infraproxy/config.go:26 用 os.Getenv 读）★ 此前没进本白名单
    # ★ ⇒ ★ 容器形态下【静默失效】（★ 不报错、不警告、只是配置不生效）
    # ★ ⇒ 默认值必须为空（★ 未设时行为不变 ⇒ 代理保持关闭、零出网）。
    dl_emit_env_line INFRASTRUCTURE_PROXY_ENABLED "${INFRASTRUCTURE_PROXY_ENABLED:-}"
    dl_emit_env_line URSM_V2_MODE "${URSM_V2_MODE:-authoritative}"
    # CORS is fail-closed in the gateway (middleware.NewCORSMiddleware panics
    # on an empty list). Honor an explicit LLM_GATEWAY_CORS_ORIGINS (e.g.
    # sourced from .env.local) and otherwise default to the loopback origin of
    # the actual listen port, which is safe for the 127.0.0.1-bound local
    # deployment and keeps the co-served web UI same-origin.
    dl_emit_env_line LLM_GATEWAY_CORS_ORIGINS "${LLM_GATEWAY_CORS_ORIGINS:-http://127.0.0.1:${port},http://localhost:${port}}"
    # 2026-09-18：配合 PG max_connections=1000 落地（ALTER SYSTEM）。
    # LLM_GATEWAY_DB_MAX_CONNS 是 full 模式 gateway 实际使用的 db.Open
    # pgxpool 池上限（默认 32，见 db/db.go poolMaxConnsFromEnv）；
    # LLM_GATEWAY_STORAGE_MAX_CONNECTIONS 只作用于 storage factory（当前
    # 仅 lite 模式构造，full 模式 gateway 不消费）。两者均 honor .env.local
    # 显式值，未设时写空行（gateway 侧视为未设置走默认）。
    # Explicit write opt-ins only; unset retains the registry defaults.
    dl_emit_env_line LLM_GATEWAY_SESSIONS_V2_ENABLED "${LLM_GATEWAY_SESSIONS_V2_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_SESSIONS_V2_SHADOW_WRITE "${LLM_GATEWAY_SESSIONS_V2_SHADOW_WRITE:-}"
    dl_emit_env_line LLM_GATEWAY_DB_MAX_CONNS "${LLM_GATEWAY_DB_MAX_CONNS:-}"
    dl_emit_env_line LLM_GATEWAY_STORAGE_MAX_CONNECTIONS "${LLM_GATEWAY_STORAGE_MAX_CONNECTIONS:-}"
    # 2026-09-30 hotzone 部署演练 D1：双模式与热区旋钮透传。白名单此前缺失
    # 这组键，走管线部署的 full 环境热区永远不激活（dispatcher 对空 mode 走
    # 历史装配）；未设时写空行，gateway 侧视为未设置，行为与历史完全一致。
    dl_emit_env_line LLM_GATEWAY_STORAGE_MODE "${LLM_GATEWAY_STORAGE_MODE:-}"
    dl_emit_env_line LLM_GATEWAY_HOTZONE_ENABLED "${LLM_GATEWAY_HOTZONE_ENABLED:-}"
    # 2026-11-19 12h 审计轮补白名单：异常检测开关（cmd/gateway/main.go:1002 读，
    # 代码默认启用 ⇒ 未设时透传空值保持默认行为不变；显式 false 才禁用）。
    dl_emit_env_line LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED "${LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_HOTZONE_DIR "${LLM_GATEWAY_HOTZONE_DIR:-}"
    dl_emit_env_line LLM_GATEWAY_HOTZONE_RETENTION_HOURS "${LLM_GATEWAY_HOTZONE_RETENTION_HOURS:-}"
    dl_emit_env_line LLM_GATEWAY_HOTZONE_MAX_SIZE_GB "${LLM_GATEWAY_HOTZONE_MAX_SIZE_GB:-}"
    dl_emit_env_line LLM_GATEWAY_HOTZONE_REQUEST_MIRROR "${LLM_GATEWAY_HOTZONE_REQUEST_MIRROR:-}"
    # 2026-10-21 R72f：费用对账（provider cost reconciliation）子开关透传。
    # 与上面 hotzone 同一族：白名单缺失 ⇒ `.env.local` 里写
    # LLM_GATEWAY_PROVIDER_COST_RECONCILIATION_ENABLED=true 被**静默丢弃**
    # ⇒ 容器形态下该功能永远 off ⇒ `/api/admin/provider-cost-reconciliation*`
    # 永远 404 ⇒ 移动端 `/m/reconciliation` 席（super_admin 可见）点进去必然失败。
    # 该 env 是 `costReconciliationEnabled()` 的**第一优先**读法
    # （cmd/gateway/provider_profile_init.go:256）；而 settings 那条路的键
    # `provider_profile.cost_reconciliation.enabled` **从未 Register 成 spec**
    # ⇒ `Global.Spec(key)` 返回 nil ⇒ `GetPlatformBool` 直接回退 false
    # ⇒ ⇒ 补这一行是让 env 那条路可达的**最小修法**（未设时写空行，行为不变）。
    dl_emit_env_line LLM_GATEWAY_PROVIDER_COST_RECONCILIATION_ENABLED "${LLM_GATEWAY_PROVIDER_COST_RECONCILIATION_ENABLED:-}"
    # ★★ 2026-11-24（合并轮二十一 · 上游新增对账腿引入的两个 flag）：
    #   ① LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED
    #      （admin/capabilities.go:61 读它：★ h.db != nil 且该 env == "true" 时
    #      ★ 走「日结对账默认开启」那条路）
    #   ② LLM_GATEWAY_RECONCILIATION_PLATFORM_BILLING_ENABLED
    #      （domains/streaming/request_log_pipeline.go:1875 读它）
    # ★ 白名单是**白名单式**的 ⇒ 白名单之外的一切**静默失效**（不报错、不警告）
    #   ⇒ ⇒ 容器形态下这两个开关**永远 off** ⇒ ⇒ 与上面 provider_cost 同款问题。
    # ★ 修法＝同款一行（★ 默认值必须为空 ⇒ 未设时行为不变）。
    dl_emit_env_line LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED "${LLM_GATEWAY_RECONCILIATION_DAILY_DEFAULT_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_RECONCILIATION_PLATFORM_BILLING_ENABLED "${LLM_GATEWAY_RECONCILIATION_PLATFORM_BILLING_ENABLED:-}"
    # 2026-10-21 R72f（属主决策项 #9 = ★「逐个补进白名单」）：把「代码用 env 读、
    # 但白名单漏掉」的那 23 个 feature flag 一次性补齐。
    #
    # ★ 为什么这一批必须补：白名单是**白名单式**的 ⇒ 白名单之外的一切**静默失效**
    #   （不报错、不警告，只是配置不生效）⇒ ⇒ 「以为开了」比「没开」更危险。
    # ★ 为什么现在补是安全的：**全部写成 `${KEY:-}`** ⇒ 未设时写**空行** ⇒
    #   gateway 侧视为「未设置」⇒ 行为与改动前**逐字一致** ⇒ ⇒ 零语义风险。
    #   ⇒ 「容器形态下这些开关是否开启」完全取决于 `.env.local` 里有没有写，
    #     而 `.env.local` 是**逐环境**的（gitignored）⇒ ⇒ 不会把某个开关
    #     意外带到所有环境。
    # ★ 其中最要紧的一个：`LLM_GATEWAY_V2_ENABLED` —— 26 处引用，是
    #   「v1/v2 双写」的**总开关** ⇒ ⇒ 容器形态下它此前**根本不通**
    #   ⇒ ⇒ ⇒ 这正是「关停 request_logs 写入」只能靠迁移 890 硬删、
    #   不能靠开关的根因（见审计档 §3.9 与 §3.6.1）。
    dl_emit_env_line AUTO_ROUTE_FALLBACK_ENABLED "${AUTO_ROUTE_FALLBACK_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_ANOMALY_REPORTER_ENABLED "${LLM_GATEWAY_ANOMALY_REPORTER_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_COMPRESSION_STRATEGY_RUNNER_ENABLED "${LLM_GATEWAY_COMPRESSION_STRATEGY_RUNNER_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_CONSISTENCY_CHECK_ENABLED "${LLM_GATEWAY_CONSISTENCY_CHECK_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_HOSTED_TASKS_ENABLED "${LLM_GATEWAY_HOSTED_TASKS_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_INTEGRITY_HARVEST_ENABLED "${LLM_GATEWAY_INTEGRITY_HARVEST_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_LOG_BLEVE_ENABLED "${LLM_GATEWAY_LOG_BLEVE_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_MARKETPLACE_ENABLED "${LLM_GATEWAY_MARKETPLACE_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_MNF_STREAK_ENABLED "${LLM_GATEWAY_MNF_STREAK_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_MOCK_PROBE_ENABLED "${LLM_GATEWAY_MOCK_PROBE_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_PARTITION_MANAGER_ENABLED "${LLM_GATEWAY_PARTITION_MANAGER_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_PROVIDER_PROFILE_ENABLED "${LLM_GATEWAY_PROVIDER_PROFILE_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_RAW_LOG_ENABLED "${LLM_GATEWAY_RAW_LOG_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_RECOVERY_L2_ENABLED "${LLM_GATEWAY_RECOVERY_L2_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_REQUEST_SURVIVAL_DURABLE_ENABLED "${LLM_GATEWAY_REQUEST_SURVIVAL_DURABLE_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_REQUEST_SURVIVAL_ENABLED "${LLM_GATEWAY_REQUEST_SURVIVAL_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_SEMANTIC_ANALYSIS_ENABLED "${LLM_GATEWAY_SEMANTIC_ANALYSIS_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_STREAM_RETRY_ENABLED "${LLM_GATEWAY_STREAM_RETRY_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_V2_ENABLED "${LLM_GATEWAY_V2_ENABLED:-}"
    dl_emit_env_line OMNIFREE_ENABLED "${OMNIFREE_ENABLED:-}"
    dl_emit_env_line PARAMREG_ENABLED "${PARAMREG_ENABLED:-}"
    dl_emit_env_line PROFILE_UPDATER_ENABLED "${PROFILE_UPDATER_ENABLED:-}"
    dl_emit_env_line QUALITY_COLLECTOR_ENABLED "${QUALITY_COLLECTOR_ENABLED:-}"
    dl_emit_env_line QUOTA_AWARE_ROUTING_ENABLED "${QUOTA_AWARE_ROUTING_ENABLED:-}"
    dl_emit_env_line SANITIZE_SYSTEM_PROMPT_ENABLED "${SANITIZE_SYSTEM_PROMPT_ENABLED:-}"
    # ★★ 2026-12-24 审计 F3 收敛：双轨安全内核 / 银行画像开关透传。
    # 这些键由 security/kernel/config.go 读取，此前不在白名单 ⇒ 容器与原生
    # 部署都会被静默过滤（宿主设了开关，gateway 读不到即保持 off）。
    # 默认值全部为空：未设时行为与改动前逐字一致（内核保持 off）。
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_ENABLED "${LLM_GATEWAY_SECURITY_KERNEL_ENABLED:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_MODE "${LLM_GATEWAY_SECURITY_KERNEL_MODE:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_TENANTS "${LLM_GATEWAY_SECURITY_KERNEL_TENANTS:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINTS "${LLM_GATEWAY_SECURITY_KERNEL_POINTS:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P0 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P0:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P1 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P1:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P2 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P2:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P3 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P3:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P4 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P4:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P5 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P5:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P6 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P6:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POINT_P7 "${LLM_GATEWAY_SECURITY_KERNEL_POINT_P7:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS "${LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK "${LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_LOCAL_MODEL "${LLM_GATEWAY_SECURITY_KERNEL_LOCAL_MODEL:-}"
    dl_emit_env_line LLM_GATEWAY_SECURITY_KERNEL_POLICY_VERSION "${LLM_GATEWAY_SECURITY_KERNEL_POLICY_VERSION:-}"
    dl_emit_env_line LLM_GATEWAY_BANK_SECURITY_PROFILE "${LLM_GATEWAY_BANK_SECURITY_PROFILE:-}"
    dl_emit_env_line LLM_GATEWAY_BANK_SECURITY_TENANTS "${LLM_GATEWAY_BANK_SECURITY_TENANTS:-}"
    # ★★ T-06（2026-12-25）：v1 输入侧提示词注入防护总闸（默认关）与判官同信任域
    # 白名单（逗号分隔主机/IP/CIDR，无空白）。缺省为空 ⇒ 总闸关、白名单空。
    dl_emit_env_line LLM_GATEWAY_PROMPT_INJECTION_ENFORCE "${LLM_GATEWAY_PROMPT_INJECTION_ENFORCE:-}"
    dl_emit_env_line LLM_GATEWAY_TRUSTED_JUDGE_HOSTS "${LLM_GATEWAY_TRUSTED_JUDGE_HOSTS:-}"
  } > "$file"
  chmod 0600 "$file"
}

# Emit a KEY=value line that docker --env-file can read without surprises.
# Whitespace and newlines are rejected: docker would treat them as separate
# lines, so a malformed env file is preferable to silently corrupted values.
dl_emit_env_line() {
  local key="$1" value="${2-}"
  if [[ "$value" == *$'\n'* ]]; then
    printf 'error: %s contains a newline; refusing to write env file\n' "$key" >&2
    return 1
  fi
  if [[ -z "$value" ]]; then
    printf '%s=\n' "$key"
  elif [[ "$value" == *[[:space:]]* ]]; then
    printf 'error: %s contains whitespace; refusing to write env file\n' "$key" >&2
    return 1
  else
    printf '%s=%s\n' "$key" "$value"
  fi
}

# Load a dl_write_env-produced env file WITHOUT shell-sourcing it.
# Values are written verbatim (docker --env-file contract) so they may
# contain shell metacharacters — an unquoted '&' in LLM_GATEWAY_ADMIN_PASSWORD
# made `source` truncate the value and execute the rest as a command
# (mock system test 2026-09-07 §5.5). Exporting the whole KEY=value word is
# safe: bash treats the argument as a name=value assignment, never as syntax.
dl_load_env_file() {
  local file="$1" line
  [[ -f "$file" ]] || { printf 'error: env file not found: %s\n' "$file" >&2; return 1; }
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    [[ -z "$line" || "$line" == \#* ]] && continue
    [[ "$line" != *=* ]] && continue
    # shellcheck disable=SC2163  # line deliberately holds the whole KEY=value word
    export "$line" || { printf 'error: invalid env line: %s\n' "$line" >&2; return 1; }
  done < "$file"
}

dl_stage_release() {
  local bundle="$1" binary="$2" web="$3" version_json="$4" version_file="$5" name="$6"
  # 2026-10-04 统一入口轮：可选第 7 参 = web-mobile 构建产物（web-mobile/dist），
  # 拷为 bundle/web-mobile/（dist 内容直装，与 web/ 同形）。缺省/不存在时也建
  # 空目录——runtime.Dockerfile 的 COPY web-mobile 才不会因缺源失败，网关侧
  # NewMobileStaticHandler 对无 index.html 的目录返回 nil（/m 与入口分流
  # 一起静默不注册，零行为变化）。SHA256SUMS 覆盖在拷贝之后生成，web-mobile
  # 与 web 一样进清单。老调用方只传 6 参 → "$7" 为空 → 与旧行为一致。
  local mobile_web="${7:-}"
  # 本函数经 deploy-local.sh 的 var=$(stage_release ...) 赋值语境调用：
  # 该语境下 bash 不因函数内失败命令中断（2026-09-05 陈旧二进制事故的
  # set -e 怪癖），必须逐项显式检查。SHA256SUMS 放在最后生成——任一关键
  # 步骤失败都 return 1 且不留 SHA256SUMS，保证消费端 dl_verify_release
  # （|| die）对残缺 bundle 必然 fail-closed。
  mkdir -p "$bundle" || return 1
  # 2026-09-09：之前 install 失败只看到 bash 自带的 'No such file or
  # directory'，操作员误以为是脚本 bug。这里把"binary 不存在"翻译成
  # 明确信号——build_backend 一定把 binary 写到 $out，$binary 由调用方
  # 传入 = build_backend 的输出。若 binary 不在，说明 build_backend
  # 这一步**没有把 $out 留给 dl_stage_release**（并发 deploy 互踩、
  # 容器构建 SIGKILL 后遗症、或 docker run 返回 0 但产物不在）。
  if [[ ! -s "$binary" ]]; then
    printf '    [stage] binary missing or empty: %s\n' "$binary" >&2
    printf '    [stage] build_backend must produce the binary before stage_release.\n' >&2
    printf '    [stage] Likely cause: concurrent deploy on shared RUN_DIR, or CGO build silently failed.\n' >&2
    printf '    [stage] Inspect: %s/build-host.log, %s/build-cgo*.log\n' "$RUN_DIR" "$RUN_DIR" >&2
    return 1
  fi
  install -m 0755 "$binary" "$bundle/gateway" || { printf '    [stage] install failed: cannot copy %s to %s/gateway\n' "$binary" "$bundle" >&2; return 1; }
  [[ -s "$bundle/gateway" ]] || return 1
  if [[ -d "$web" ]]; then
    cp -R "$web" "$bundle/web" || return 1
  else
    mkdir -p "$bundle/web" || return 1
  fi
  if [[ -n "$mobile_web" && -d "$mobile_web" ]]; then
    mkdir -p "$bundle/web-mobile" || return 1
    cp -R "$mobile_web/." "$bundle/web-mobile/" || return 1
  else
    mkdir -p "$bundle/web-mobile" || return 1
  fi
  cp "$version_json" "$bundle/version.json" || return 1
  cp "$version_file" "$bundle/VERSION" 2>/dev/null || true
  python3 - "$bundle/deployment.json" "$name" <<'PY' || return 1
import json,sys,datetime
json.dump({'target':'local','version':sys.argv[2],'verified':False,'created_at':datetime.datetime.now(datetime.timezone.utc).isoformat()},open(sys.argv[1],'w'),indent=2); open(sys.argv[1],'a').write('\n')
PY
  (cd "$bundle"; find . -type f ! -name SHA256SUMS ! -name deployment.json -print0 | sort -z | while IFS= read -r -d '' f; do dl_sha256 "$f"; done) > "$bundle/SHA256SUMS" || { rm -f "$bundle/SHA256SUMS"; return 1; }
  [[ -s "$bundle/SHA256SUMS" ]] || { rm -f "$bundle/SHA256SUMS"; return 1; }
}

# 准备 bundle 目录供 dl_stage_release 写入：
#   - 目录不存在：no-op，返回 0
#   - 目录存在且就是 active 发布：mv 到 .prev-<epoch> 让路
#   - 目录存在且含完整 SHA256SUMS（旧发布）：mv 到 .prev-<epoch> 让路
#   - 目录存在但完全空（上次 dl_stage_release 在 mkdir -p 之后被打断留下
#     的残留，例如 Ctrl+C、容器构建 SIGKILL、build_backend 失败导致 install
#     找不到 gateway.build ——这就是 deploy-local-lib.sh:483 的
#     'SHA256SUMS: No such file or directory' 根因）：rmdir 自愈，允许本次
#     deploy 继续
#   - 目录存在且 *包含任何文件*（含隐藏文件）：fail-closed，要求人工确认，
#     因为可能是操作员数据；这是 deploy_local_contract_test 用 sentinel
#     文件守护的契约底线
#
# 2026-09-09 事故修正：早期实现的 rm -rf 会静默销毁含任意内容的同名目录
# （0c465a815），现已替换为只对"完全空"目录自愈，其余一律 fail-closed。
dl_ensure_release_available() {
  local bundle="${1:-}"
  local active_version="${2:-}"
  local aside
  [[ -n "$bundle" ]] || return 64
  if [[ -z "$active_version" ]]; then
    active_version=$(dl_active_version 2>/dev/null || printf '')
  fi
  [[ ! -e "$bundle" && ! -L "$bundle" ]] && return 0
  if [[ -n "$active_version" && "$(basename "$bundle")" == "$active_version" ]]; then
    aside="${bundle}.prev-$(date +%s)"
    printf '[deploy-local] warning: release %s is the active deployment; moving it aside to %s before restaging\n' "$bundle" "$(basename "$aside")" >&2
    mv "$bundle" "$aside" || { printf 'error: failed to move active release aside: %s\n' "$bundle" >&2; return 1; }
    return 0
  fi
  if [[ -e "$bundle/SHA256SUMS" ]]; then
    aside="${bundle}.prev-$(date +%s)"
    printf '[deploy-local] warning: release %s already exists (intact, not active); moving it aside to %s to allow same-version redeploy\n' "$bundle" "$(basename "$aside")" >&2
    mv "$bundle" "$aside" || { printf 'error: failed to move release aside: %s\n' "$bundle" >&2; return 1; }
    return 0
  fi
  if [[ -d "$bundle" ]] && [[ -z "$(ls -A "$bundle" 2>/dev/null || true)" ]]; then
    printf '[deploy-local] warning: release %s is empty (residue from a previous failed deploy); auto-cleaning and retrying staging\n' "$bundle" >&2
    rmdir "$bundle" || { printf 'error: failed to remove empty residue dir: %s (manual cleanup required)\n' "$bundle" >&2; return 1; }
    return 0
  fi
  printf 'error: release already exists: %s (no SHA256SUMS — not a verifiable release; inspect and remove it manually if it is a stale artifact)\n' "$bundle" >&2
  return 1
}

dl_verify_release() {
  local b="$1" line sum path actual
  # dl_stage_release 在 staging 任一关键步骤失败后会主动 rm -f SHA256SUMS
  # （deploy-local-lib.sh :471-472 注释），所以这里读不到 SHA256SUMS 不
  # 是 bash 自带的 'No such file or directory' 重定向错误，而是 staging
  # 早期失败的明确信号。把它翻译成可读错误，避免操作员误以为是脚本
  # bug 或文件权限问题（2026-09-09 事故：'SHA256SUMS: No such file or
  # directory' 让操作员去查 ~/.bashrc，没意识到是 staging 早期失败残留）。
  if [[ ! -f "$b/SHA256SUMS" ]]; then
    printf 'error: %s/SHA256SUMS is missing — the bundle was never successfully staged (dl_stage_release failed before the final checksum generation)\n' "$b" >&2
    return 1
  fi
  (cd "$b" && while IFS= read -r line; do
    sum=${line%% *}
    path=${line#*  }
    [[ -f "$path" ]] || { printf 'error: SHA256SUMS references missing file: %s\n' "$path" >&2; return 1; }
    actual=$(dl_sha256 "$path" | cut -d ' ' -f1)
    if [[ "$actual" != "$sum" ]]; then
      printf 'error: checksum mismatch for %s (expected %s, got %s)\n' "$path" "$sum" "$actual" >&2
      return 1
    fi
  done < SHA256SUMS)
}
dl_mark_verified() { python3 - "$1/deployment.json" <<'PY'
import json,sys,datetime
p=sys.argv[1]; x=json.load(open(p)); x['verified']=True; x['verified_at']=datetime.datetime.now(datetime.timezone.utc).isoformat(); json.dump(x,open(p,'w'),indent=2); open(p,'a').write('\n')
PY
}

dl_atomic_switch() {
  local name="$1" r; r=$(dl_root)
  ln -sfn "$name" "$r/bin/current"
  for link in gateway web version.json VERSION env; do
    [[ -e "$r/bin/current/$link" ]] || continue
    ln -sfn "current/$link" "$r/bin/$link"
  done
  printf '%s\n' "$name" > "$r/run/active-version"
  chmod 0600 "$r/run/active-version"
}
# Resolve the active listen port with a predictable priority chain. The
# project root is consulted first because the runtime env was generated
# against that root; env overrides win, then a per-project .env.local, and
# finally 8782 (the post-2026 port; the legacy default was 8781).
dl_active_port() {
  local f candidate
  f="$(dl_run_dir)/active-port"
  if [[ -s "$f" ]]; then cat "$f"; return; fi
  candidate="${LLM_GATEWAY_ACTIVE_PORT:-${SERVICE_PORT:-}}"
  if [[ -z "$candidate" ]]; then
    local env_root
    env_root=${DL_ROOT_DIR-$(dl_root)}
    if [[ -f "$env_root/.env.local" ]]; then
      # .env.local uses shell-style `export FOO=bar` lines; extract the first
      # assignment for SERVICE_PORT or LLM_GATEWAY_ACTIVE_PORT without sourcing
      # the file (which would re-export unrelated secrets).
      candidate=$(grep -E '^[[:space:]]*(export[[:space:]]+)?(SERVICE_PORT|LLM_GATEWAY_ACTIVE_PORT)=' \
        "$env_root/.env.local" 2>/dev/null \
        | tail -n1 | sed -E 's/^[[:space:]]*(export[[:space:]]+)?[^=]+=//' || true)
      # Strip leading/trailing single or double quotes the file may wrap around
      # the value. We avoid shell-level quote handling so the value can contain
      # any characters needed for a port.
      case $candidate in
        \"*\") candidate=${candidate#\"}; candidate=${candidate%\"} ;;
        \'*\') candidate=${candidate#\'}; candidate=${candidate%\'} ;;
      esac
    fi
  fi
  if [[ -z "$candidate" || "$candidate" == \'* || "$candidate" == \"* ]]; then
    candidate=8782
  fi
  printf '%s\n' "$candidate"
}
dl_candidate_port() { local cur; cur=$(dl_active_port); [[ "$cur" == 8782 ]] && printf 8781 || printf 8782; }

# 2026-09-19（部署工单）：蓝绿轮换前先实测哪个端口真的有网关在监听。
# deploy-local.sh 与网关同机，127.0.0.1 是合法探测目标（远程部署路径
# deploy-seamless.sh 的对应逻辑走 remote_ssh，勿混用）。
dl_port_listening() {
  local port="$1"
  curl -fsS -o /dev/null --max-time 1 "http://127.0.0.1:${port}/healthz" 2>/dev/null && return 0
  # /healthz 未应答不等于没人监听（网关可能在启动 ensure 链上，还没 bind
  # 完 / 或 503）——退回裸 TCP 探测，只要端口有人占就当它在监听。
  (exec 3<>"/dev/tcp/127.0.0.1/${port}") 2>/dev/null
}

# 输出 8781/8782 中正在监听的端口（0-2 行）。
dl_detect_active_port() {
  local port
  for port in 8781 8782; do
    dl_port_listening "$port" && printf '%s\n' "$port"
  done
  return 0
}

# dl_active_port 的文件/env 链与实测监听复核后的 active 端口（2026-09-20 修订）。
# 本地无代理拓扑里 active 端口就是对外契约端口（客户端直连 127.0.0.1:8782），
# 实测永远不能改写它——否则一次失败部署留下的残留候选（8781）会把下一次
# 部署整体劫持到 8781，对外端口 8782 静默死亡，再部署一次又可能翻回来，
# 形成用户观察到的 8781/8782 交替。修订后的语义：
#   文件/env 链结果永远优先（操作者意图 = 对外契约）
#   实测仅用于诊断：declared 没人监听而另一侧有人 → 大声 warn，本次部署
#   仍落回 declared（部署流程会在 cutover 阶段把 declared 端口重新拉起，
#   并清掉另一侧残留），对外端口自愈而不是漂移。
#   双监听 → declared（另一侧是残留候选，start_instance 起候选时先清理）
#   都没监听 → declared（全新安装 / 网关已停）
# 显式 LLM_GATEWAY_ACTIVE_PORT/SERVICE_PORT 自定义端口（非 8781/8782）时
# 同样透传，尊重操作者意图。
dl_resolve_active_port() {
  local declared probed
  declared=$(dl_active_port)
  [[ "$declared" == 8781 || "$declared" == 8782 ]] || { printf '%s\n' "$declared"; return 0; }
  probed=$(dl_detect_active_port)
  if ! printf '%s\n' "$probed" | grep -qx "$declared"; then
    local other
    other=$([[ "$declared" == 8781 ]] && printf 8782 || printf 8781)
    if printf '%s\n' "$probed" | grep -qx "$other"; then
      printf '[deploy-local] warning: 对外端口 %s 当前无人监听，而另一侧 %s 有残留网关 —— 仍按文件链部署到 %s（对外契约端口不可漂移），%s 将在本次部署中被清理\n' "$declared" "$other" "$declared" "$other" >&2
    else
      printf '[deploy-local] warning: 对外端口 %s 当前无人监听（全新安装或网关已停止）—— 部署仍落 %s\n' "$declared" "$declared" >&2
    fi
  fi
  printf '%s\n' "$declared"
}
dl_wait_http() {
  local url="$1" deadline=$(( $(date +%s)+${2:-60} ))
  while (( $(date +%s) < deadline )); do curl -fsS --max-time 2 "$url" >/dev/null 2>&1 && return 0; sleep 1; done
  return 1
}
# Pre-flight PostgreSQL reachability probe (2026-09-17, incident 2114).
# Symptom: the freshly started gateway's openDBWithBootRetry exhausted its
# 20s default budget while PG was still warming after a previous cutover,
# returned nil, and /readyz locked to database:null + not_ready forever.
# Fix: before docker run / nohup, prove PG answers SELECT 1 — via docker exec
# into the pg container (Docker mode; container-local view) or directly at
# the DSN host:port (native mode). Timeout 90s covers PG recovery windows
# seen locally.
# R37 (2026-09-17): DSN component validation made reachable (the old
# sed-exit-code guard never fired — both sessions found it independently) and
# the container name is resolved once per call (the log previously expanded
# the function name literally).
# 2026-09-17 audit wrap (origin): env DL_PG_PREFLIGHT_REQUIRED gates the
# timeout outcome. Default 0 (warn-only) keeps the historical `|| true`
# behavior so callers degrade gracefully and the in-gateway
# LLM_GATEWAY_DB_BOOT_RETRY_SECONDS budget (90s, see dl_write_env) still has
# a chance to recover. Set DL_PG_PREFLIGHT_REQUIRED=1 to make a probe timeout
# fatal (die); R39 correction: 245 deploys via deploy-seamless.sh do NOT
# source this library, so that gate can never be exercised there — validate
# it on the deploy-local path (local/252) before enabling it broadly.
dl_wait_pg_isready() {
  local required="${DL_PG_PREFLIGHT_REQUIRED:-0}"
  local dsn="${LLM_GATEWAY_DATABASE_URL:-${DATABASE_URL:-}}"
  if [[ -z "$dsn" ]]; then
    log 'no DATABASE_URL configured; skipping PG pre-flight'
    return 0
  fi
  local user pass host port db
  # R37 (2026-09-17, both sessions independently): sed -n returns exit 0 even
  # with no match, so the original `if ! user=$(... ) || ! ...` chain could
  # never fire — an unparseable DSN slid through with empty parts and burned
  # the full 90s probing nothing. Extract first, then require the parts every
  # probe needs (pass may be empty for passwordless DSNs).
  # R39: the user segment also accepts the passwordless `user@host` shape —
  # `([^:]+):` required a colon, so `postgresql://u@host:5432/db` slid to the
  # unparseable branch (or worse, matched `u@host` as user with -U).
  user=$(printf '%s' "$dsn" | sed -nE 's|^postgres(ql)?://([^@:/]+)(:[^@]*)?@.*|\2|p')
  pass=$(printf '%s' "$dsn" | sed -nE 's|^postgres(ql)?://[^:]+:([^@]+)@.*|\2|p')
  host=$(printf '%s' "$dsn" | sed -nE 's|^.*@([^:]+):.*|\1|p')
  port=$(printf '%s' "$dsn" | sed -nE 's|^.*@[^:]+:([0-9]+).*|\1|p')
  db=$(printf '%s' "$dsn" | sed -nE 's|^.*/([^?]+).*|\1|p')
  if [[ -z "$user" || -z "$host" || -z "$port" || -z "$db" ]]; then
    if [[ "$required" == "1" ]]; then
      die 'PG pre-flight: could not parse DATABASE_URL — fail-closed (DL_PG_PREFLIGHT_REQUIRED=1)'
    fi
    warn 'could not parse DATABASE_URL; skipping PG pre-flight'

    return 0
  fi
  # R37 fix: the old probe_host remap only fired under DL_DOCKER but was only
  # READ by the non-docker psql/TCP branches — dead logic. The psql/TCP path
  # probes the DSN host as written; the docker-exec path probes from inside
  # the pg container (container-local view — proves PG answers, which is the
  # uncertainty that mattered in incident 2114, but NOT the full
  # host.docker.internal path the gateway container traverses).
  # 2026-09-17 audit: always log the probe target so operators can see when
  # the pre-flight actually fired (success on attempt 1 was previously silent,
  # making it indistinguishable from "function never called").
  local pg_container
  pg_container=$(dl_pg_container_name)
  # R39: never exec into a local container when the caller brings its own PG
  # (DL_DB_MODE=external), and never exec into a STOPPED container —
  # dl_pg_container_name scans `docker ps -a`, so a stopped llm-gateway-pg
  # would fail every exec and burn the whole 90s window (false die under
  # DL_PG_PREFLIGHT_REQUIRED=1 for a healthy external PG).
  if [[ -n "$pg_container" ]] && { [[ "${DL_DB_MODE:-}" == "external" ]] || ! docker ps --filter "name=^${pg_container}$" --filter status=running --format '{{.Names}}' 2>/dev/null | grep -q .; }; then
    pg_container=""
  fi
  log "PG pre-flight: probing host=$host port=$port db=$db (docker=$DL_DOCKER pg_container=${pg_container:-<none>} required=$required)"
  local deadline=$(( $(date +%s) + 90 )) attempt=0
  while (( $(date +%s) < deadline )); do
    attempt=$(( attempt + 1 ))
    if (( DL_DOCKER )) && [[ -n "$pg_container" ]]; then
      docker exec -i -e PGPASSWORD="$pass" "$pg_container" \
        psql -X -v ON_ERROR_STOP=1 -Atqc 'SELECT 1' \
        -h 127.0.0.1 -p 5432 -U "$user" -d "$db" >/dev/null 2>&1 && {
        log "PG pre-flight: ready after $attempt probe(s) via docker exec"
        dl_pg_check_memory "$user" "$pass" "$host" "$port" "$db" || true
        return 0
      }
    elif dl_host_have psql; then
      # ★★ 2026-10-27（R165 轮）★★ dl_host_run 优先 ~/kaixuan/pg18/bin/psql
      #   ⇒ ★ 裸 `psql` 会命中 PATH 首位的容器转发 shim（★ 它丢 host/port、走容器内 socket）
      #   ⇒ ⇒ 连到【另一个集群】⇒ ⇒ 预检误判 + 误导性报错。
      PGPASSWORD="$pass" dl_host_run psql -X -v ON_ERROR_STOP=1 -Atqc 'SELECT 1' \
        -h "$host" -p "$port" -U "$user" -d "$db" >/dev/null 2>&1 && {
        log "PG pre-flight: ready after $attempt probe(s) via psql"
        dl_pg_check_memory "$user" "$pass" "$host" "$port" "$db" || true
        return 0
      }
    else
      # No psql and no usable pg container — TCP-connect fallback. LIMITATION:
      # a successful TCP handshake only proves something LISTENS on the port
      # (proxy, lingering socket), not that PG answers SQL; this branch is
      # advisory and may pass while PG is still warming.
      (exec 3<>"/dev/tcp/$host/$port") 2>/dev/null && { exec 3<&-; exec 3>&-; log "PG pre-flight: ready after $attempt probe(s) via /dev/tcp"; return 0; }
    fi
    sleep 2
  done
  if [[ "$required" == "1" ]]; then
    die "PG pre-flight timed out after 90s ($host:$port, db=$db) — fail-closed (DL_PG_PREFLIGHT_REQUIRED=1); gateway would have hit database:null in 20s; refusing to start the container"
  fi
  warn "PG pre-flight timed out after 90s ($host:$port, db=$db); gateway boot retry will have to absorb the remaining warmup"
  return 1
}
# dl_pg_check_memory — shared_buffers 下限体检（2026-10-20）。
#
# 为什么需要这道门：shared_buffers 被调小到几百 kB 时，PG **能正常应答**、
# 探活全绿、部署也报 VERIFY_PASS=1，但每条语句的**规划**要 ~1s
# （catalog 页根本进不了共享缓冲 ⇒ 规划期反复走系统调用）。
# 后果不是「慢」而是**静默丢数据**：session 族的写路径在 1~2s 的 context
# deadline 内超时 ⇒ 网关返回 200，但 session_turns / session_bodies /
# trace_events **一行都没落库**。
#
# 实测（2026-10-20，本机 llm-gateway-pg）：
#   shared_buffers=400kB  ⇒ session_turns_hot 规划 1195ms / 执行 0.03ms
#   shared_buffers=2GB    ⇒ session_turns_hot 规划   50ms / 执行 0.03ms
# 差的不是执行，是**规划**——而规划时间直接决定写路径能否在 deadline 内完成。
#
# 阈值：PG 自己的默认是 128MB（16384×8kB）。低于它 ⇒ 报 warn；
# DL_PG_MIN_SHARED_BUFFERS_REQUIRED=1 ⇒ die（fail-closed）。
# 只查 shared_buffers，不查 work_mem 等：后者只影响单条大查询，不影响落库。
dl_pg_check_memory() {
  local user="$1" pass="$2" host="$3" port="$4" db="$5"
  local min_kb="${DL_PG_MIN_SHARED_BUFFERS_KB:-131072}"
  local required="${DL_PG_MIN_SHARED_BUFFERS_REQUIRED:-0}"
  local raw='' kb=''
  raw=$(_dl_pg_scalar "SHOW shared_buffers" "$user" "$pass" "$host" "$port" "$db") || return 0
  [[ -z "$raw" ]] && return 0
  # SHOW shared_buffers 返回 '400kB' / '2GB' / '16384' (8kB blocks)
  kb=$(printf '%s' "$raw" | tr 'A-Z' 'a-z' | awk '
    {
      v=$1
      if (v ~ /mb$/)      { printf "%d", v*1024; next }
      if (v ~ /gb$/)      { printf "%d", v*1024*1024; next }
      if (v ~ /kb$/)      { printf "%d", v; next }
      if (v ~ /^[0-9]+$/) { printf "%d", v*8; next }
      print ""
    }')
  [[ -z "$kb" ]] && return 0
  if (( kb < min_kb )); then
    local msg="PG shared_buffers=${raw} (≈${kb}kB) < ${min_kb}kB — 每条语句的规划会退化到 ~1s，写路径会在 context deadline 内超时 ⇒ 请求返回 200 但 session 族一行都不落库。修：ALTER SYSTEM SET shared_buffers='2GB'; 然后重启 PG（容器：docker exec <pg> psql -c \"ALTER SYSTEM ...\" && docker restart <pg>）"
    if [[ "$required" == "1" ]]; then
      die "$msg — fail-closed (DL_PG_MIN_SHARED_BUFFERS_REQUIRED=1)"
    fi
    warn "$msg"
  else
    log "PG pre-flight: shared_buffers=${raw} (≈${kb}kB) ≥ ${min_kb}kB — ok"
  fi
  return 0
}
# _dl_pg_scalar — 在已探测通过的 PG 上取一个标量；拿不到就返回非 0（调用方跳过）。
_dl_pg_scalar() {
  local q="$1" user="$2" pass="$3" host="$4" port="$5" db="$6"
  local pg_container
  pg_container=$(dl_pg_container_name)
  if (( DL_DOCKER )) && [[ -n "$pg_container" ]]; then
    docker exec -i -e PGPASSWORD="$pass" "$pg_container" \
      psql -X -v ON_ERROR_STOP=1 -Atqc "$q" \
      -h 127.0.0.1 -p 5432 -U "$user" -d "$db" 2>/dev/null && return 0
    return 1
  fi
  if dl_host_have psql; then
    # ★★ 2026-10-27（R165 轮）★★ dl_host_run 优先 ~/kaixuan/pg18/bin/psql ⇒ ★ 绕开 shim
    PGPASSWORD="$pass" dl_host_run psql -X -v ON_ERROR_STOP=1 -Atqc "$q" \
      -h "$host" -p "$port" -U "$user" -d "$db" 2>/dev/null && return 0
    return 1
  fi
  return 1
}
dl_pg_container_name() {
  # Best-effort detection of the local PG container name; empty string when
  # running in system/host mode (dl_wait_pg_isready only execs when set).
  if [[ -n "${DL_PG_CONTAINER:-}" ]]; then printf '%s\n' "$DL_PG_CONTAINER"; return; fi
  for c in llm-gateway-pg postgres kx-citus; do
    if command -v docker >/dev/null 2>&1 && docker ps -a --format '{{.Names}}' 2>/dev/null | grep -Fxq "$c"; then
      printf '%s\n' "$c"; return
    fi
  done
  printf '\n'
}
dl_record_verify() {
  local root="$1" db="$2" redis="$3" version="$4" port="$5"
  printf 'VERIFY_TOOL=deploy-local.sh\nVERIFY_DEVICE=local\nVERIFY_PASS=1\nVERIFY_ROOT=%s\nVERIFY_RELEASE=%s\nVERIFY_PORT=%s\nVERIFY_DATABASE=%s\nVERIFY_REDIS=%s\n' "$root" "$version" "$port" "$db" "$redis"
}

# ─────────────────────────────────────────────────────────────────────────
# 跨 checkout 切流互斥（机器级 switch 锁）
#
# 2026-10-27（r1039 后续轮；审计档 docs/audit/2026-10-20-r1039-脱敏阻断与设置界面审计轮.md
# §8 第 18 条）。
#
# ## 缺陷（本机实测复现过两次，不是理论风险）
#
# 本机有多份 checkout（llm-gateway-go / -3 / -5 / -cursor），它们**共用同一个宿主
# 端口对**（8781/8782），而部署脚本的蓝绿切换是**固定 8781/8782 一对**的
# ⇒ 两份 checkout 同时部署时，**切流步会互相踩**：
#
#   · 候选在 8781 起好、验证全绿，切流步要抢占 8782 ⇒ 那里跑着**另一个部署根**
#     的进程（两个根各有自己的 pid/run 目录 ⇒ `stop_instance` 管不到它）
#     ⇒ 新实例绑不上 8782 ⇒ 老进程继续应答 ⇒ 「/version body did not match
#     bundle metadata」⇒ 重试 3 次全红 ⇒ **整轮部署回滚**。
#   · 兄弟 checkout 还会把本轮自己的提交从 origin/main 上挤掉（推送被拒）。
#
# ⇒ 根因：**端口是机器级资源，锁却只覆盖「同一部署根」**。
#
# ## 为什么「已有的构建锁」不够
#
# 机器级构建锁（`kx-llm-gateway-build.lock`，LOCK_TMP_ROOT=/tmp）确实**跨 checkout
# 共享** —— 但它在**候选实例起停之前**就被释放了（deploy-local.sh 的
# `release_build_lock`）⇒ **切流窗口根本不受保护**。
#
# ## 本锁的语义
#
#   · **机器级**：路径在 LOCK_TMP_ROOT 下，**不含任何 checkout 路径**
#     ⇒ 这正是「跨 checkout 互斥」能成立的前提（路径若含 checkout，两个 checkout
#     各拿各的锁，互斥就名存实亡 —— 这类「看起来有锁」的假互斥本仓吃过亏）。
#   · **覆盖窗口** = 候选实例起停 → 切流完成（deploy-local.sh：acquire 在
#     `start_instance` 之前，release 在 `dl_atomic_switch` 之后）。
#   · **争用快速失败**：rc 75（EX_TEMPFAIL），并打印持有者元数据
#     ⇒ 第二个部署**不去抢端口**，而是明确告诉运维「有人在切流，稍后重试」。
#   · **失败路径也释放**：deploy-local.sh 的 EXIT/INT/TERM trap 里调
#     `release_switch_lock` ⇒ 夭折的部署不会把锁留成「永久占用」。
#   · **硬杀留下的残锁**：持有者 pid 已死 ⇒ **自动接管**（否则机器会被永久卡死）；
#     持有者还活着 ⇒ 拒绝。★ 判据只看 pid 存活，**不按年龄**（部署可能正在长时间跑，
#     按年龄删锁会打断别人）。
#
# ## 2026-10-28（第二轮批判性审计）：★ 本节的四条语义此前与共享部署库**分叉**了
#
# ★ 审计对象不是「锁在不在」，而是「**锁到底互斥吗**」—— 逐条查了
#   「持有者还活着」这个判据本身，结论是：**本节在四个维度上与共享部署库 lock.sh
#   不一致，且其中三条会让互斥【失效】**：
#
#   ★ F-A（高）：**活着的持有者会被当成残锁接管**（EPERM ≠ ESRCH）。
#     本仓旧实现用 `kill -0` 判存活 —— 它对「进程存在但不属于我」返回 EPERM，
#     **退出码与「进程真没了」的 ESRCH 完全一样** ⇒ ⇒ 持有者是**别的用户**的进程时
#     （root cron vs 操作员 shell），它被判成「死了」⇒ **接管掉一把活锁**
#     ⇒ ⇒ 互斥被拆，两份 checkout 同时切流 ⇒ 正是这把锁要防的那个故障。
#     ★ 共享部署库 2026-09-18 就为此把口径换成 `ps -p`（lock_pid_alive 的注释
#     原文：「EPERM can no longer masquerade as death」）—— ★ **本仓把那个已修的
#     bug 又抄了回来**，且注释还写着「EPERM 也算活着」（与实现相反 ⇒ 声名与实现不符）。
#   ★ F-B（中）：**元数据读不出来时，两个函数的结论相反**。
#     「残锁判定」读不出 pid ⇒ 保守地判**不是**残锁（拒绝接管）；
#     「恢复命令」读不出 pid ⇒ 却**直接清掉** ⇒ ⇒ 一把【元数据损坏】的锁：
#     恢复命令能清，但**每一次部署都仍然被它挡住** ⇒ 文档承诺的「运维可以自己恢复」
#     与「恢复之后部署能过」是两回事；且清掉的可能正是**别人的活锁**。
#   ★ F-C（中）：**锁的形态由「本机有没有 flock」决定，而不是由「路径是什么形态」决定**
#     ⇒ 一旦某台机器后来装了 flock（brew install util-linux），而老的 mkdir 目录锁
#     还在 ⇒ flock 分支的 `exec <> "$path"` 会因 EISDIR 失败，而 **POSIX 规定
#     exec 的重定向失败是致命的** ⇒ 整个部署脚本带着一句 "Is a directory" 死掉，
#     而不是像设计意图那样 rc=75 快速失败。
#   ★ F-D（低）：**flock 分支在解锁后 unlink 锁文件** ⇒ 关闭 fd 与 rm 之间存在
#     窗口：别的进程可能刚好在旧 inode 上 flock 成功，随后第三个进程在同名新文件上
#     再 flock 一次 ⇒ **两个持有者**。⇒ flock 锁的正确做法是**不删文件**
#     （进程退出/OS 关闭 fd 即自动释放）。
#
# ★ 本节现在的口径：**「持有者是否还活着」只由一个判据回答 —— pid 存在与否**
#   （`ps -p`，跨用户安全），★ 两侧（共享部署库 lock.sh / 本仓）必须给出同一个答案
#   ⇒ 由 tests/deploy_switch_lock_parity_test.sh 逐 pid 对拍。
#
# ★★ 2026-10-28（第三轮 · 合并就绪轮）：★ **F-A 已收口** ——
#   本仓**不再自带**存活探针 ⇒ `dl_pid_alive` 改为**委托**共享部署库的
#   `lock_pid_alive` ⇒ **同一套机制不再有两份实现** ⇒ 第二轮的结论
#   「★ 同一套机制有两份实现 ⇒ 必然漂移」这一缺陷类别，在【存活判据】
#   这一格上**归零**（⇒ 本轮是「把切流锁并进仓外共享部署库 SSOT」的
#   **第一片**：不需要跨仓写入就能收掉的那一格）。
#   ★ 委托带来的**新前提**：「共享部署库没被 source」从「实现细节」变成
#     「可用性前提」⇒ ⇒ 本节新增 `dl_switch_lock_require_ssot`：
#     **缺判据 ⇒ 显式失败**，绝不猜（★ 猜「死」= 把活锁当残锁接管
#     ⇒ **F1 的新变体**）。缺判据时 `dl_pid_alive` 返回 **2（不知道）**，
#     「残锁判定」与「恢复命令」都把「不知道」当**不是**残锁 ⇒ fail-closed。
#   ★ 仍未收口（**待合并项**，见 tests/deploy_lock_parity_baseline.json）：
#     C3 形态判定（SSOT 按「有没有 flock」定形态 ⇒ 本仓已改为按路径形态）；
#     C4 释放语义（SSOT 的 flock 释放会 unlink ⇒ unlink-after-unlock 竞态）；
#     C5 pid 正则（SSOT `^[0-9]+$` 接受 0 与前导零 ⇒ 本仓 `^[1-9][0-9]*$`）。
#     ⇒ 这三条要在**共享部署库**那一侧修（跨仓写入）⇒ 本轮只登记 + 建棘轮门。
# ─────────────────────────────────────────────────────────────────────────

# dl_switch_lock_path 返回切流锁的**机器级**路径。
#
# LOCK_TMP_ROOT 只是测试隔离用的缝（与共享部署库 lock.sh 的同名变量语义一致）：
# 生产默认 /tmp ⇒ 所有 checkout、所有部署根共用同一个路径。
dl_switch_lock_path() {
  printf '%s\n' "${LOCK_TMP_ROOT:-/tmp}/kx-llm-gateway-switch.lock"
}

# dl_switch_lock_write_metadata 写持有者元数据（与共享部署库 lock.sh 同字段集）。
dl_switch_lock_write_metadata() {
  printf 'target=local-switch\n'
  printf 'source_user=%s\n' "${SOURCE_USER:-$(id -un 2>/dev/null || echo unknown)}"
  printf 'source_host=%s\n' "${SOURCE_HOST:-$(hostname 2>/dev/null || echo unknown)}"
  # The logical label can be shared by hosts; preserve the actual machine too.
  printf 'source_hostname=%s\n' "$(hostname 2>/dev/null || echo unknown)"
  printf 'pid=%s\n' "$$"
  printf 'started_at=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  printf 'commit=%s\n' "${SOURCE_COMMIT:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
  printf 'version=%s\n' "${SOURCE_VERSION:-$(cat version.json 2>/dev/null | sed -n 's/.*\"version\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p' || echo unknown)}"
}

# dl_switch_lock_flock_bin 探测 flock 可执行文件（macOS 默认没有 ⇒ 走 mkdir 回退）。
dl_switch_lock_flock_bin() {
  if [[ -n "${DL_SWITCH_LOCK_FLOCK_BIN:-}" ]]; then
    printf '%s\n' "$DL_SWITCH_LOCK_FLOCK_BIN"
    return 0
  fi
  command -v flock 2>/dev/null || true
}

# dl_bash_ge 判断 bash 版本 ≥ major.minor。
dl_bash_ge() {
  [[ -n "${BASH_VERSINFO[0]:-}" ]] || return 1
  (( BASH_VERSINFO[0] > $1 )) && return 0
  (( BASH_VERSINFO[0] == $1 && BASH_VERSINFO[1] >= $2 ))
}

# dl_open_lock_fd 打开锁文件，把 fd 号写进 DL_SWITCH_LOCK_FD。
#
# ★★ 2026-10-28（第二轮批判性审计 · F-G）：**去掉 bash 版本门**。
#   旧实现把「本机有没有 flock」**和**「bash 是不是 ≥ 4.1」绑在一起判断
#   （`exec {var}<>` 语法 4.1+ 才有）⇒ **macOS 的 /bin/bash（3.2）永远走不到
#   flock 分支** ⇒ ★★ 那条分支在本机**从未被执行过一次** ⇒ ★★ 它的缺陷
#   （目录形态 ⇒ exec 重定向失败 ⇒ 整个脚本带 "Is a directory" 死掉）
#   对本机完全不可见 ⇒ **门抓不到 ⇒ 等于没有门**。
#   ⇒ 现在 fd 的分配在 bash 3.2 上也可用（固定 fd 200，避开 0~9 的常用区），
#     ⇒ 「有没有 flock」成为**唯一**的形态判据 ⇒ ★ 两种形态在所有 bash 上
#     都可执行 ⇒ ⇒ **判据覆盖到了生产链上的那一段**（★ 仓内纪律：
#     判据必须覆盖生产链，而不是调用形状）。
#
# ★ 固定 fd 不会与「重复获取」冲突：重复获取在 dl_acquire_switch_lock 入口
#   就被 DL_SWITCH_LOCK_HELD 挡住（返回 75），**绝不会**二次打开同一个 fd。
dl_open_lock_fd() {
  local path="$1"
  if dl_bash_ge 4 1; then
    exec {DL_SWITCH_LOCK_FD}<>"$path"
    return $?
  fi
  DL_SWITCH_LOCK_FD=200
  eval "exec ${DL_SWITCH_LOCK_FD}<>\"\$path\""
}

# dl_switch_lock_metadata_file 返回锁的元数据文件路径（读不到 ⇒ 空串）。
#
# ★ 两种锁形态都要认：flock 分支是**文件**（元数据写在文件里），
#   mkdir 分支是**目录**（元数据在目录下的 metadata 文件里）。
dl_switch_lock_metadata_file() {
  local path meta
  path="$(dl_switch_lock_path)"
  meta="$path/metadata"
  [[ -f "$meta" ]] || meta="$path"
  [[ -f "$meta" ]] || return 1
  printf '%s\n' "$meta"
}

# dl_switch_lock_holder_pid 从锁的元数据里读出持有者 pid（读不到 ⇒ 空串）。
#
# ★★ 2026-10-28（第二轮批判性审计 · F-B）：**元数据必须【完整】才配作存活证据**。
#   旧实现只要求「能解析出一个数字 pid」⇒ 一份被 SIGKILL 打断的元数据
#   （写到一半 ⇒ "pid=12" 而真实 pid 是 12345）会被当成**另一个进程**的证据
#   ⇒ 那个 pid 大概率不存在 ⇒ 判成残锁 ⇒ **接管掉一把可能还活着的锁**
#   ⇒ 而且「读不出 pid」与「持有者已死」在旧实现里被混为一谈。
#   ⇒ 现在要求：`pid` 行存在 **且** 它**之后**的 `started_at` 行也在
#     （写入顺序 target → source_user → source_host → pid → started_at → …）
#     ⇒ 写入被打断的元数据一律判为「读不出来」⇒ **不接管**（保守：宁可拒绝）
#     ⇒ 由运维用 `recover-switch-lock --force` 显式接管。
dl_switch_lock_holder_pid() {
  local meta pid
  meta="$(dl_switch_lock_metadata_file 2>/dev/null || true)"
  [[ -n "$meta" ]] || return 1
  grep -q '^pid=' "$meta" 2>/dev/null || return 1
  grep -q '^started_at=' "$meta" 2>/dev/null || return 1
  pid="$(awk -F= '$1=="pid"{print $2; exit}' "$meta" 2>/dev/null || true)"
  dl_pid_valid "$pid" || return 1
  printf '%s\n' "$pid"
}

# dl_pid_valid 判 pid 形态是否可用作「持有者」证据。
#
# ★ pid 0 不是真进程：`kill -0 0` 探的是**进程组**、恒成功 ⇒ 一份 pid=0 的坏元数据
#   会被当成「持有者还活着」⇒ 锁永远不可接管 ⇒ 机器被**永久卡死**。
# ★ 前导零（0123）同样拒收：`ps -p 0123` 的进制语义依赖实现 ⇒ 判据必须无歧义。
# ⇒ 只接受「首位非 0 的十进制数字串」。
dl_pid_valid() {
  local pid="${1:-}"
  [[ "$pid" =~ ^[1-9][0-9]*$ ]]
}

# dl_pid_alive 判 pid 是否还活着。
#
# ★★ 2026-10-28（第二轮批判性审计 · F-A）：本函数此前只判 `kill -0`，
#   而 `kill -0` 的失败有**两种**含义、**退出码完全一样**：
#     · ESRCH —— 进程真没了          ⇒ 判「死」正确
#     · EPERM —— 进程**还活着**、只是不属于我 ⇒ 判「死」**错误**
#   ⇒ 持有者是**别的用户**的进程时（root cron vs 操作员 shell），本函数会把
#     **一把活锁**说成残锁 ⇒ 接管掉它 ⇒ **互斥被拆** ⇒ 两份 checkout 同时切流
#     ⇒ 正是这把锁要防的那个故障。
#   ⇒ 共享部署库 lock.sh 的 lock_pid_alive 早在 2026-09-18 就为此把口径换成
#     `ps -p`（原文：「EPERM can no longer masquerade as death」）—— ★ **本仓把那个
#     已经修掉的 bug 又抄了回来**，而且注释还写着「EPERM 也算活着」
#     ⇒ 注释与实现相反 ⇒ **声名与实现不符**。
#
# ★ 现在的口径（与共享部署库逐 pid 对拍，见 tests/deploy_switch_lock_parity_test.sh）：
#   **pid 存在就算活着**。
#     · kill -0 成功 ⇒ 活着（同用户快通道，不依赖 ps 的可用性）。
#     · kill -0 失败 ⇒ 再问 ps（跨用户安全：ps 看得见别人的进程）。
#     · ps 说没有 ⇒ 才判死。
#   ⇒ 取值顺序让「证据不足」偏向**活着** ⇒ 宁可拒绝接管，不可误杀活锁。
#
# ★★ 2026-10-28（第三轮 · 合并就绪轮）：**本仓不再自带存活探针**。
#
#   ★ 缺陷类别（第二轮的结论）：**同一套机制存在两份实现 ⇒ 必然漂移**
#     —— 共享部署库 2026-09-18 就把口径从 `kill -0` 换成 `ps -p`，
#     本仓 2026-10-27 新写的 `dl_pid_alive` 却把那个**旧版本**抄了回来（F1）。
#   ★ 本轮把这一格**收口**：判据改为**委托共享部署库**的 `lock_pid_alive`
#     ⇒ 本仓与 SSOT 不再是两份实现 ⇒ 这条缺陷类别在【存活判据】上**归零**。
#   ★ 本仓保留 `dl_pid_valid`（pid 形态校验）—— 那**不是**第二份实现，
#     而是更严的调用侧校验：SSOT 的 `^[0-9]+$` 接受 `0` 与前导零
#     ⇒ 收紧到 SSOT 属待合并项 C5（见 tests/deploy_lock_parity_baseline.json）。
#
# ★ **判据「不知道」时必须显式说不知道（rc=2），绝不能猜**：
#   猜「死」= 把一把可能还活着的锁当残锁接管 ⇒ **F1 的新变体**。
dl_pid_alive() {
  local pid="$1"
  dl_pid_valid "$pid" || return 1
  if ! command -v lock_pid_alive >/dev/null 2>&1; then
    printf 'ERROR: shared deploy library liveness oracle (lock_pid_alive) is not loaded\n' >&2
    return 2
  fi
  lock_pid_alive "$pid"
}

# dl_switch_lock_require_ssot —— 切流锁入口的**前置检查**。
#
# ★ 为什么要有它：委托之后，「SSOT 没被 source」从「实现细节」变成了
#   **可用性前提** ⇒ 若悄悄退化（猜一个答案 / 当成持有者已死），
#   F1 就以新形态复活 ⇒ ⇒ 所以这里**显式失败**（fail-fast），
#   而不是让调用方拿到一个假的「活着 / 死了」。
dl_switch_lock_require_ssot() {
  if command -v lock_pid_alive >/dev/null 2>&1; then
    return 0
  fi
  printf 'ERROR: shared deploy library is not loaded (lock_pid_alive missing) — refusing to run the deployment switch lock without its liveness oracle\n' >&2
  printf 'HINT: run via scripts/deploy-local.sh (it sources %s/lock.sh), or export AIAN_DEPLOY_LIB to a deploy-lib checkout\n' "${AIAN_DEPLOY_LIB:-<unset>}" >&2
  return 1
}

# dl_switch_lock_is_stale 判当前锁是不是**残锁**（持有者进程已死）。
#
# ★ 口径与共享部署库 lock.sh 一致：**只看「持有者 pid 是否还活着」，不按年龄判**
#   —— 部署可能正在长时间跑，按年龄清锁会打断别人。
# ★ pid 读不出来（元数据缺失/损坏）⇒ **不算残锁**（保守：宁可拒绝也不误杀）。
dl_switch_lock_is_stale() {
  local holder_pid rc
  holder_pid="$(dl_switch_lock_holder_pid 2>/dev/null || true)"
  [[ -n "$holder_pid" ]] || return 1
  if dl_pid_alive "$holder_pid"; then
    return 1        # 活着 ⇒ 不是残锁
  else
    rc=$?
  fi
  # ★ rc=1 = 确实死了（残锁）；rc=2 = **判据不知道**（共享部署库没加载）
  #   ⇒ 「不知道」**不等于**「死了」⇒ fail-closed ⇒ 不接管。
  [[ "$rc" -eq 1 ]]
}

# dl_acquire_switch_lock 获取机器级切流锁。
#
# 成功返回 0；被别的部署持有时返回 **75（EX_TEMPFAIL）**并打印持有者元数据。
# 已经是持有者时重复获取也返回 75（同一进程重复获取视为争用 ⇒ 宁可失败，
# 也不要让调用方以为自己持有两把锁）。
#
# ★★ **残锁接管**（2026-10-28 批判性审计轮补）：mkdir 回退路径下，进程被
#   SIGKILL / 机器重启 ⇒ 锁目录**留在原地** ⇒ 若不处理，**每一次后续部署都会
#   rc=75 永久失败**（把「偶发互踩」换成「必然卡死」，比原缺陷更糟）。
#   ⇒ 争用时先判持有者 pid 是否还活着：**已死 ⇒ 判定残锁 ⇒ 接管**；
#     **还活着 ⇒ 拒绝**（那是真的有人在切流）。
#   ⇒ flock 分支不需要这条：flock 随进程退出**自动释放**。
#
# ★★ 2026-10-28（第二轮批判性审计 · F-C）：**形态由「路径是什么形态」决定，
#   而不是由「本机有没有 flock」决定**。
#   旧实现先看 flock 能不能用、再 `exec <> "$path"` ⇒ 一旦路径上留着
#   【另一种形态】的锁（老版本 mkdir 建的目录锁、或装上 flock 之前建的目录锁），
#   `exec <> 目录` 会因 EISDIR 失败，而 **POSIX 规定 exec 的重定向失败是致命的**
#   ⇒ 整个部署脚本带着一句 "Is a directory" 死掉，**而不是**设计意图里的
#   rc=75 快速失败 ⇒ 运维看到的是「脚本崩了」，不是「有人在切流」。
#   ⇒ 现在：**目录形态 ⇒ 一律走目录语义**（残锁接管 / 拒绝），绝不碰 exec。
dl_acquire_switch_lock() {
  local path flock_bin
  # ★ 前置检查：判据（共享部署库）必须已加载 ⇒ 否则**显式失败**（rc 75），
  #   绝不靠「猜持有者已死」来继续（★ 那会把一把活锁当残锁接管 = F1 的新变体）。
  dl_switch_lock_require_ssot || return 75
  path="$(dl_switch_lock_path)"
  flock_bin="$(dl_switch_lock_flock_bin)"
  # ★ 已经是持有者时重复获取 ⇒ 75（同一进程重复获取视为争用 ⇒ 宁可失败，
  #   也不要让调用方以为自己持有两把锁）。
  #   ★ 这条必须**在碰 fd 之前**判：固定 fd 的实现里，二次 `exec` 会把上一把锁的
  #   fd 覆盖掉 ⇒ 上一把锁被**静默释放** ⇒ 互斥被拆（★ 见 dl_open_lock_fd 的 F-G）。
  if [[ -n "${DL_SWITCH_LOCK_HELD:-}" ]]; then
    printf 'ERROR: deployment switch lock held at %s (another checkout is switching the active port)\n' "$path" >&2
    if [[ -f "$path/metadata" ]]; then
      cat "$path/metadata" >&2
    elif [[ -f "$path" ]]; then
      cat "$path" >&2
    fi
    printf 'HINT: if the holder is gone but the lock remains, run: bash scripts/deploy-local.sh recover-switch-lock\n' >&2
    return 75
  fi
  if [[ -d "$path" ]]; then
    dl_acquire_switch_lock_dir
    return $?
  fi
  if [[ -n "$flock_bin" ]]; then
    # ★ 既不是文件也不是目录（FIFO / 设备 …）⇒ 绝不对它 exec（exec 重定向失败是致命的）
    if [[ -e "$path" && ! -f "$path" ]]; then
      printf 'ERROR: deployment switch lock path %s exists but is not a regular file (refusing)\n' "$path" >&2
      return 75
    fi
    dl_acquire_switch_lock_flock "$flock_bin"
    return $?
  fi
  dl_acquire_switch_lock_dir
}

# dl_acquire_switch_lock_flock：flock 形态（锁 = 一个普通文件）。
#
# ★ 释放时**不删这个文件**（见 dl_release_switch_lock 的 F-D 说明）⇒
#   所以这里必须能接管「上一次正常释放后留下的空壳文件」：flock 无人持有 ⇒ 立刻拿到。
dl_acquire_switch_lock_flock() {
  local flock_bin="$1" path dir
  path="$(dl_switch_lock_path)"
  dir="$(dirname "$path")"
  mkdir -p "$dir" 2>/dev/null || true
  # ★ exec 的重定向失败是**致命**的（POSIX）⇒ 先把「打不开」的情形变成干净的 rc=75，
  #   而不是让整个部署脚本带着一句重定向错误死掉。
  if [[ -e "$path" ]]; then
    if [[ ! -f "$path" || ! -w "$path" ]]; then
      printf 'ERROR: deployment switch lock file %s is not a writable regular file (refusing)\n' "$path" >&2
      return 75
    fi
  elif [[ ! -d "$dir" || ! -w "$dir" ]]; then
    printf 'ERROR: deployment switch lock directory %s is not writable (refusing)\n' "$dir" >&2
    return 75
  fi
  dl_open_lock_fd "$path" || return 75
  if ! "$flock_bin" -n "$DL_SWITCH_LOCK_FD"; then
    eval "exec ${DL_SWITCH_LOCK_FD}<&-"
    DL_SWITCH_LOCK_FD=
    printf 'ERROR: deployment switch lock held at %s (another checkout is switching the active port)\n' "$path" >&2
    if [[ -f "$path" ]]; then
      cat "$path" >&2
    fi
    printf 'HINT: if the holder is gone but the lock remains, run: bash scripts/deploy-local.sh recover-switch-lock\n' >&2
    return 75
  fi
  : >"$path"
  dl_switch_lock_write_metadata >&"$DL_SWITCH_LOCK_FD"
  DL_SWITCH_LOCK_HELD=1
  return 0
}

# dl_acquire_switch_lock_dir：mkdir 形态（锁 = 一个目录）。
#
# ★ 目录形态也能面对「另一种形态留下的文件」⇒ `mkdir` 会失败 ⇒ 走同一条
#   「残锁判定 ⇒ 接管 / 拒绝」的路（读元数据时认文件形态，见
#   dl_switch_lock_metadata_file）⇒ 形态迁移不需要人工清理。
dl_acquire_switch_lock_dir() {
  local path dir
  path="$(dl_switch_lock_path)"
  dir="$(dirname "$path")"
  # ★ 父目录要**先建**（flock 形态那一支一直这么做 ⇒ ★ 两种形态不该有差别）。
  #   缺了它 ⇒ 父目录不存在时 `mkdir "$path"` 直接失败 ⇒ 报出来的是
  #   「锁被占用」，而真相是「路径不存在」⇒ ★ 报错理由不对，运维会照着
  #   错误结论去 unlock 一把并不存在的锁。
  mkdir -p "$dir" 2>/dev/null || true
  if ! mkdir "$path" 2>/dev/null; then
    # ★ 残锁判定：持有者进程已死 ⇒ 接管（否则本机会被永久卡死）。
    if dl_switch_lock_is_stale; then
      local stale_pid
      stale_pid="$(dl_switch_lock_holder_pid 2>/dev/null || true)"
      printf 'WARNING: taking over stale deployment switch lock at %s (holder pid %s is gone)\n' "$path" "$stale_pid" >&2
      rm -rf "$path"
      if mkdir "$path" 2>/dev/null; then
        dl_switch_lock_write_metadata >"$path/metadata"
        DL_SWITCH_LOCK_HELD=1
        return 0
      fi
      printf 'ERROR: failed to take over the stale deployment switch lock at %s\n' "$path" >&2
      return 75
    fi
    printf 'ERROR: deployment switch lock held at %s (another checkout is switching the active port)\n' "$path" >&2
    if [[ -f "$path/metadata" ]]; then
      cat "$path/metadata" >&2
    elif [[ -f "$path" ]]; then
      cat "$path" >&2
    fi
    printf 'HINT: if the holder is gone but the lock remains, run: bash scripts/deploy-local.sh recover-switch-lock\n' >&2
    return 75
  fi
  dl_switch_lock_write_metadata >"$path/metadata"
  DL_SWITCH_LOCK_HELD=1
}

# dl_recover_switch_lock 清掉切流锁（**运维显式动作**，不是自动行为）。
#
# ★★ 2026-10-28（第二轮批判性审计 · F-B）：**两档**，且**默认档是 fail-closed**。
#   默认档（无 --force）：
#     · 持有者还活着          ⇒ **拒绝**（那是真的有人在切流）
#     · 持有者已死            ⇒ 清掉（残锁回收）
#     · ★ 持有者**读不出来**  ⇒ **拒绝**（元数据缺失 / 损坏 / 半截）
#       —— 读不出来 ≠「持有者已死」；共享部署库 lock.sh 的 lock_recover_local 在
#       「元数据缺失」时同样拒绝（fail-closed）。旧实现在这里直接清掉 ⇒
#       ⇒ 同一把锁在「残锁判定」与「恢复命令」两个函数里给出**相反**的结论；
#       ⇒ 且清掉的可能是**别人的活锁** ⇒ 互斥被拆。
#   强制档（--force）：**运维的显式授权** ⇒ 无论元数据能否读出来都清掉，
#       并把读到的元数据原样打印出来（读不到就明说读不到）。
#       ★ 与共享部署库 unlock-local.sh 的 --force 档同构；
#       ★ 差别：本仓**不杀进程** —— 杀掉另一个用户的部署是比「清一把锁」重得多的
#         动作，不在自动路径上做（★ 需要 owner 裁决的语义变更，本轮只登记）。
#
# ★ 口径与共享部署库 unlock-local.sh 对齐：**持有者还活着 ⇒ 拒绝**；
#   **持有者已死 ⇒ 才允许清**；★ 而「持有者是谁」读不出来时 ⇒ **也拒绝**。
dl_recover_switch_lock() {
  local force=0 path holder_pid meta pid_rc=0
  if [[ "${1:-}" == "--force" ]]; then force=1; fi
  path="$(dl_switch_lock_path)"
  if [[ ! -e "$path" ]]; then
    printf 'no deployment switch lock at %s — nothing to recover\n' "$path"
    return 0
  fi
  # ★ 恢复路径**不**做入口前置检查（否则下面的「判据不知道 ⇒ 拒绝」那支
  #   永远到不了 ⇒ 变成一段**从未被执行**的分支 ⇒ 它的缺陷对门不可见
  #   ⇒ ★ 这正是第二轮 F2 的教训：★ 守卫之间不能互相遮蔽 ⇒
  #   ⇒ 这里的 fail-closed 由下面那处「判据不知道 ⇒ 拒绝」独立承担。
  #   ⇒ 强制档（--force）不依赖判据（运维的显式授权 ⇒ 清锁，但不杀进程）。
  meta="$(dl_switch_lock_metadata_file 2>/dev/null || true)"
  holder_pid="$(dl_switch_lock_holder_pid 2>/dev/null || true)"
  if (( force )); then
    if [[ -n "$meta" ]]; then
      printf 'WARNING: force-recovering the deployment switch lock at %s — holder metadata:\n' "$path" >&2
      cat "$meta" >&2
    else
      printf 'WARNING: force-recovering the deployment switch lock at %s — holder metadata is missing or unreadable\n' "$path" >&2
    fi
    rm -rf "$path"
    printf 'deployment switch lock removed (forced): %s\n' "$path"
    return 0
  fi
  if [[ -z "$holder_pid" ]]; then
    printf 'ERROR: refusing to remove the deployment switch lock: holder pid cannot be determined (metadata missing or incomplete)\n' >&2
    if [[ -n "$meta" ]]; then
      printf 'holder metadata:\n' >&2
      cat "$meta" >&2
    fi
    printf 'HINT: if you are sure no deploy is running, run: bash scripts/deploy-local.sh recover-switch-lock --force\n' >&2
    return 1
  fi
  if dl_pid_alive "$holder_pid"; then
    printf 'ERROR: refusing to remove the deployment switch lock: holder pid %s is still alive\n' "$holder_pid" >&2
    printf 'HINT: wait for that deploy to finish; only recover a lock whose holder is gone\n' >&2
    return 1
  else
    pid_rc=$?
  fi
  # ★ 「判据不知道」（rc=2）⇒ **不等于「持有者已死」** ⇒ 拒绝（fail-closed）。
  if [[ "$pid_rc" -ne 1 ]]; then
    printf 'ERROR: refusing to remove the deployment switch lock: liveness of holder pid %s could not be determined (the shared deploy library oracle is not loaded)\n' "$holder_pid" >&2
    return 1
  fi
  rm -rf "$path"
  printf 'deployment switch lock removed: %s\n' "$path"
}

# dl_release_switch_lock 释放切流锁（**未持有时是 no-op**）。
#
# ★★ 2026-10-28（第二轮批判性审计 · F-D / F-E）：
#   ★ F-E：旧实现的注释写着「未持有时是 no-op」，而代码在 mkdir 形态下
#     **无条件 rm -rf 锁路径** ⇒ 任何误调用都会**删掉别人的锁** ⇒ 注释是假的。
#     ⇒ 现在用 DL_SWITCH_LOCK_HELD 明确持有关系（acquire 成功才置位）。
#   ★ F-D：flock 形态下**不删锁文件**。旧实现在关闭 fd 之后 `rm -f "$path"`
#     ⇒ 关闭与删除之间存在窗口：别的进程可能刚好在旧 inode 上 flock 成功，
#     随后第三个进程在同名新文件上再 flock 一次 ⇒ **两个持有者** ⇒ 互斥失效。
#     ⇒ flock 锁的正确释放方式就是**关 fd**（内核自动释放），文件留在原地即可
#       （下一次 acquire 会截断重写元数据）。
dl_release_switch_lock() {
  local path
  path="$(dl_switch_lock_path)"
  if [[ -z "${DL_SWITCH_LOCK_HELD:-}" ]]; then
    return 0
  fi
  DL_SWITCH_LOCK_HELD=
  if [[ -n "${DL_SWITCH_LOCK_FD:-}" ]]; then
    eval "exec ${DL_SWITCH_LOCK_FD}<&-"
    DL_SWITCH_LOCK_FD=
    return 0
  fi
  rm -rf "$path"
}
