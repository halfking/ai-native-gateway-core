#!/usr/bin/env bash
# =============================================================================
# check-admin-credential-drift-211.sh
# 部署前只读预检：本地部署凭据（DD_ADMIN_USER / DD_ADMIN_PASSWORD）是否与
# 211 库内 users.password_hash 一致。
#
# 背景（2026-12-21 L448／第 317 轮 R1）：admin 口令 03:03 被改、05:32 被部署
# 同步覆盖 ⇒ 审计期间 Admin API 一度 401。漂移本身由部署引擎的 admin 同步腿
# 消除（dd_sync_admin_password，现已补 routing_audit_log 审计），但预检能让
# 运维在**构建之前**就看到「此刻凭据是漂移的」，而不是在下游登录门撞 401。
#
# 语义（只读）：
#   · 口令只走 stdin（base64 行），不进本地/远端 argv，也不打印
#   · 远端脚本把 SQL 经 stdin 交给 acc-pg17 的 psql（与 dd_pg_run_sql 同口径）
#   · 退出码：0 = 一致 或 无法判定（说明原因，fail-open）；3 = 检测到漂移
#   · 不写任何库表、不触发同步、不改用户
#
# 用法：
#   DD_ADMIN_PASSWORD=... bin/bash scripts/ops/check-admin-credential-drift-211.sh
#   DD_SSH_TARGET=211-mesh ...（远端通道可覆盖）
# 环境变量：
#   DD_ADMIN_USER / DD_ADMIN_PASSWORD（缺省时按行读取 ~/.llm-gateway-211.env）
#   DD_SSH_TARGET（缺省 211）/ DD_DB_CONTAINER（acc-pg17）/ DD_DB_USER（acc_super）
#   DD_DB_NAME（llm_gateway）
# =============================================================================
set -euo pipefail

SSH_TARGET="${DD_SSH_TARGET:-211}"
DB_CONTAINER="${DD_DB_CONTAINER:-acc-pg17}"
DB_USER="${DD_DB_USER:-acc_super}"
DB_NAME="${DD_DB_NAME:-llm_gateway}"

ADMIN_USER="${DD_ADMIN_USER:-admin}"
ADMIN_PASS="${DD_ADMIN_PASSWORD:-}"
if [[ -z "$ADMIN_PASS" && -f "$HOME/.llm-gateway-211.env" ]]; then
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    case "$line" in
      DD_ADMIN_USER=*) [[ -z "${DD_ADMIN_USER:-}" ]] && ADMIN_USER="${line#DD_ADMIN_USER=}" ;;
      DD_ADMIN_PASSWORD=*) [[ -z "$ADMIN_PASS" ]] && ADMIN_PASS="${line#DD_ADMIN_PASSWORD=}" ;;
    esac
  done < "$HOME/.llm-gateway-211.env"
fi
if [[ -z "$ADMIN_PASS" ]]; then
  echo "[admin-drift-check] SKIP: 未提供 DD_ADMIN_PASSWORD（环境变量或 ~/.llm-gateway-211.env）" >&2
  exit 0
fi

# 标识符白名单：拼进远端命令前先拒绝异常值（容器名/库名/用户名为字母数字下划线）
for ident in "$DB_CONTAINER" "$DB_USER" "$DB_NAME"; do
  [[ "$ident" =~ ^[A-Za-z_][A-Za-z0-9_.-]*$ ]] || {
    echo "[admin-drift-check] SKIP: 非法的库标识符 '$ident'" >&2
    exit 0
  }
done

# base64 单行编码 ⇒ 口令可含换行/引号/任意字节而不破坏 stdin 逐行协议。
b64() { printf '%s' "$1" | base64 | tr -d '\r\n'; }
U_B64="$(b64 "$ADMIN_USER")"
P_B64="$(b64 "$ADMIN_PASS")"

# 远端主体：读 stdin 两行 → 还原 → 生成带随机 dollar-quote 标签的只读 SQL →
# 经 stdin 交给容器内 psql。口令只存在于远端 shell 变量与 SQL stdin 中。
REMOTE_SCRIPT="$(cat <<'REMOTE'
IFS= read -r u_b64 || true
IFS= read -r p_b64 || true
u=$(printf '%s' "$u_b64" | base64 -d 2>/dev/null)
p=$(printf '%s' "$p_b64" | base64 -d 2>/dev/null)
tag="drift_${RANDOM}_$$"
sql="SELECT COALESCE((SELECT (password_hash = crypt(\$${tag}\$${p}\$${tag}\$, password_hash))::text FROM users WHERE username = \$${tag}\$${u}\$${tag}\$), 'none');"
printf '%s\n' "$sql" | docker exec -i __DB_CONTAINER__ psql -U __DB_USER__ -d __DB_NAME__ -X -At -v ON_ERROR_STOP=1 2>/dev/null || echo err
REMOTE
)"
REMOTE_SCRIPT="${REMOTE_SCRIPT//__DB_CONTAINER__/$DB_CONTAINER}"
REMOTE_SCRIPT="${REMOTE_SCRIPT//__DB_USER__/$DB_USER}"
REMOTE_SCRIPT="${REMOTE_SCRIPT//__DB_NAME__/$DB_NAME}"

# ★ 不把口令拼进 ssh 命令/参数：用户与口令都从 stdin 送入远端脚本。
OUT="$(printf '%s\n%s\n' "$U_B64" "$P_B64" | ssh -o BatchMode=yes -o ConnectTimeout=20 "$SSH_TARGET" "$REMOTE_SCRIPT" 2>/dev/null || true)"
OUT="$(printf '%s\n' "$OUT" | tr -d '\r' | awk 'NF{last=$0} END{print last}')"

case "$OUT" in
  t|true)
    echo "[admin-drift-check] OK: 部署凭据与 users.password_hash 一致（user=${ADMIN_USER}，零漂移）"
    exit 0
    ;;
  f|false)
    echo "[admin-drift-check] DRIFT: 部署凭据 ≠ users.password_hash（user=${ADMIN_USER}）⇒ 部署引擎同步腿会覆写 users.password_hash 并写 routing_audit_log(actor=deploy-sync)" >&2
    exit 3
    ;;
  none)
    echo "[admin-drift-check] SKIP: users 表没有 username=${ADMIN_USER} 的行（登录必 401；先建号或核对 DD_ADMIN_USER）" >&2
    exit 0
    ;;
  *)
    echo "[admin-drift-check] SKIP: 无法判定（ssh/db 不可用；远端读数='${OUT}'）" >&2
    exit 0
    ;;
esac
