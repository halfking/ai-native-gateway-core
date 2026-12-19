#!/usr/bin/env bash
# =============================================================================
# scripts/deploy-seamless-attachment_storage_env_test.sh
#
# 判据门：附件共享存储（S3/MinIO/OSS）在部署引擎里的落地与跨部署保留（P0-2）。
#
# 为什么要有这道门：
#   deploy-seamless-docker.sh 每次部署都整文件重写 gateway.env。若引擎不读回
#   LLM_GATEWAY_STORAGE_TYPE / LLM_GATEWAY_S3_* 并写入 GW_ENV，运维写进
#   gateway.env 的对象存储配置会在下一次部署后静默丢失 ⇒ 网关退回 local ⇒
#   多副本下附件不跨副本可见（P0-2）。
#   与 identity_env 门同法：按哨兵注释抽取引擎里的真代码块在沙箱里跑，
#   不复制实现。
#
# 用法: bash scripts/deploy-seamless-attachment_storage_env_test.sh
# 退出码: 0 = 全过；1 = 有断言红
# =============================================================================
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENGINE="$SCRIPT_DIR/deploy-seamless-docker.sh"

PASS=0
FAIL=0
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

ok()   { PASS=$((PASS+1)); printf '  ✓ %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  ✗ %s\n' "$1"; }

extract_block() {
  awk -v b="$2" -v e="$3" '
    index($0, b) { f = 1 }
    f { print }
    index($0, e) { f = 0 }
  ' "$1"
}

echo "=== 判据门：deploy-seamless-attachment_storage_env_test ==="

[[ -f "$ENGINE" ]] || { echo "✗ 找不到引擎：$ENGINE"; exit 1; }

# ── 场景①：哨兵成对 + 函数存在 + 定义先于调用 ──────────────────────────────
echo "[1] 结构：哨兵成对、函数存在、定义先于调用"
BLK="$(extract_block "$ENGINE" '# ── ATTACHMENT-STORAGE-ENV-BLOCK:BEGIN ──' '# ── ATTACHMENT-STORAGE-ENV-BLOCK:END ──')"
INJ_BLK="$(extract_block "$ENGINE" '# ── ATTACHMENT-STORAGE-ENV-INJECT:BEGIN ──' '# ── ATTACHMENT-STORAGE-ENV-INJECT:END ──')"
WRITE_BLK="$(extract_block "$ENGINE" '# ── GATEWAY-ENV-WRITE:BEGIN ──' '# ── GATEWAY-ENV-WRITE:END ──')"
if [[ -n "$BLK" && "$BLK" == *"dd_attachment_storage_env()"* ]]; then
  ok "ATTACHMENT-STORAGE-ENV-BLOCK 哨兵成对且含 dd_attachment_storage_env()"
else
  bad "ATTACHMENT-STORAGE-ENV-BLOCK 哨兵缺失或未含 dd_attachment_storage_env()"
fi
if [[ -n "$INJ_BLK" && "$INJ_BLK" == *"LLM_GATEWAY_STORAGE_TYPE"* ]]; then
  ok "ATTACHMENT-STORAGE-ENV-INJECT 哨兵成对且含 LLM_GATEWAY_STORAGE_TYPE"
else
  bad "ATTACHMENT-STORAGE-ENV-INJECT 哨兵缺失或未含 LLM_GATEWAY_STORAGE_TYPE"
fi
_m="$(grep -n -m1 '^dd_attachment_storage_env() {' "$ENGINE" || true)"; DEF_LINE="${_m%%:*}"
_m="$(grep -n -m1 'dd_attachment_storage_env "\$ENV_FILE"' "$ENGINE" || true)"; CALL_LINE="${_m%%:*}"
if [[ -n "${DEF_LINE}" && -n "${CALL_LINE}" && "${DEF_LINE}" -lt "${CALL_LINE}" ]]; then
  ok "dd_attachment_storage_env 定义（行 ${DEF_LINE}）在调用（行 ${CALL_LINE}）之前"
else
  bad "dd_attachment_storage_env 定义（${DEF_LINE:-无}）未早于调用（${CALL_LINE:-无}）"
fi

_DD_UNQ_FN="$(sed -n '/^_dd_unq() {/,/^}/p' "$ENGINE")"
[[ -n "$_DD_UNQ_FN" ]] || { echo "✗ 引擎里提取不到 _dd_unq 函数"; exit 1; }

# 在沙箱里跑真代码块。$1=env 文件；其余环境变量由调用方 export 覆盖。
run_attachment_env() { # <env_file> [VAR=VALUE ...]
  local envf="$1"; shift
  (
    set -uo pipefail
    ENV_FILE="$envf"
    # 每个场景先清掉外部继承的存储变量，避免宿主环境污染
    unset LLM_GATEWAY_STORAGE_TYPE LLM_GATEWAY_S3_ENDPOINT LLM_GATEWAY_S3_REGION \
          LLM_GATEWAY_S3_ACCESS_KEY_ID LLM_GATEWAY_S3_SECRET_ACCESS_KEY \
          LLM_GATEWAY_S3_BUCKET LLM_GATEWAY_S3_PREFIX LLM_GATEWAY_S3_FORCE_PATH_STYLE \
          LLM_GATEWAY_OSS_ENDPOINT LLM_GATEWAY_OSS_ACCESS_KEY_ID \
          LLM_GATEWAY_OSS_ACCESS_KEY_SECRET LLM_GATEWAY_OSS_BUCKET LLM_GATEWAY_OSS_PREFIX
    for kv in "$@"; do export "$kv"; done
    die() { echo "DIE:$*" >&2; exit 9; }
    log() { :; }
    eval "$_DD_UNQ_FN"
    eval "$BLK"
    dd_attachment_storage_env "$ENV_FILE"
    printf 'TYPE=%s\n' "${LLM_GATEWAY_STORAGE_TYPE:-}"
    printf 'ENDPOINT=%s\n' "${LLM_GATEWAY_S3_ENDPOINT:-}"
    printf 'REGION=%s\n' "${LLM_GATEWAY_S3_REGION:-}"
    printf 'AK=%s\n' "${LLM_GATEWAY_S3_ACCESS_KEY_ID:-}"
    printf 'SK=%s\n' "${LLM_GATEWAY_S3_SECRET_ACCESS_KEY:-}"
    printf 'BUCKET=%s\n' "${LLM_GATEWAY_S3_BUCKET:-}"
    printf 'PREFIX=%s\n' "${LLM_GATEWAY_S3_PREFIX:-}"
    printf 'PATHSTYLE=%s\n' "${LLM_GATEWAY_S3_FORCE_PATH_STYLE:-}"
  )
}

# ── 场景②：从 gateway.env 读回 8 键（跨部署保留）─────────────────────────
echo "[2] 沿用 gateway.env 上次落下的值（跨部署保留）"
cat > "$TMP/env.keep" <<'EOF'
# llm-gateway-go @ 211（由 deploy-seamless-docker.sh 生成，勿提交）
export LLM_GATEWAY_STORAGE_MODE=full
export LLM_GATEWAY_STORAGE_TYPE=minio
export LLM_GATEWAY_S3_ENDPOINT=http://memora-minio:9000
export LLM_GATEWAY_S3_REGION=us-east-1
export LLM_GATEWAY_S3_ACCESS_KEY_ID=llm-gateway-211
export LLM_GATEWAY_S3_SECRET_ACCESS_KEY=test-secret-hex
export LLM_GATEWAY_S3_BUCKET=llm-gateway-attachments
export LLM_GATEWAY_S3_PREFIX=attachments/
export LLM_GATEWAY_S3_FORCE_PATH_STYLE=true
EOF
OUT="$(run_attachment_env "$TMP/env.keep")"
check_kv() { # <描述> <期望> <输出>
  local _line _v=""
  while IFS= read -r _line; do
    case "$_line" in
      "${2}="*) _v="${_line#"${2}="}"; break ;;
    esac
  done <<< "$3"
  if [[ "$_v" == "$1" ]]; then ok "$2=$1"; else bad "$2 期望 [$1] 实际 [${_v}]"; fi
}
check_kv "minio" TYPE "$OUT"
check_kv "http://memora-minio:9000" ENDPOINT "$OUT"
check_kv "us-east-1" REGION "$OUT"
check_kv "llm-gateway-211" AK "$OUT"
check_kv "test-secret-hex" SK "$OUT"
check_kv "llm-gateway-attachments" BUCKET "$OUT"
check_kv "attachments/" PREFIX "$OUT"
check_kv "true" PATHSTYLE "$OUT"

# ── 场景③：部署机环境变量优先于 env 文件里的旧值 ─────────────────────────
echo "[3] 部署机环境变量优先"
OUT="$(run_attachment_env "$TMP/env.keep" LLM_GATEWAY_S3_BUCKET=override-bucket LLM_GATEWAY_STORAGE_TYPE=MinIO)"
check_kv "override-bucket" BUCKET "$OUT"
check_kv "minio" TYPE "$OUT"

# ── 场景④：校验 fail-fast ────────────────────────────────────────────────
echo "[4] 校验 fail-fast"
cat > "$TMP/env.s3-nosecret" <<'EOF'
export LLM_GATEWAY_STORAGE_TYPE=s3
export LLM_GATEWAY_S3_ACCESS_KEY_ID=ak
export LLM_GATEWAY_S3_BUCKET=bkt
EOF
ERR="$(run_attachment_env "$TMP/env.s3-nosecret" 2>&1 >/dev/null)"; RC=$?
if [[ $RC -eq 9 && "$ERR" == *"LLM_GATEWAY_S3_SECRET_ACCESS_KEY"* ]]; then
  ok "s3 缺 secret ⇒ die(9) 且点名缺键"
else
  bad "s3 缺 secret 未被拦下（rc=${RC} err=${ERR}）"
fi

cat > "$TMP/env.minio-noendpoint" <<'EOF'
export LLM_GATEWAY_STORAGE_TYPE=minio
export LLM_GATEWAY_S3_ACCESS_KEY_ID=ak
export LLM_GATEWAY_S3_SECRET_ACCESS_KEY=sk
export LLM_GATEWAY_S3_BUCKET=bkt
EOF
ERR="$(run_attachment_env "$TMP/env.minio-noendpoint" 2>&1 >/dev/null)"; RC=$?
if [[ $RC -eq 9 && "$ERR" == *"LLM_GATEWAY_S3_ENDPOINT"* ]]; then
  ok "minio 缺 endpoint ⇒ die(9)"
else
  bad "minio 缺 endpoint 未被拦下（rc=${RC} err=${ERR}）"
fi

cat > "$TMP/env.badtype" <<'EOF'
export LLM_GATEWAY_STORAGE_TYPE=minioo
EOF
ERR="$(run_attachment_env "$TMP/env.badtype" 2>&1 >/dev/null)"; RC=$?
if [[ $RC -eq 9 && "$ERR" == *"不支持"* ]]; then
  ok "未知 STORAGE_TYPE ⇒ die(9)"
else
  bad "未知 STORAGE_TYPE 未被拦下（rc=${RC} err=${ERR}）"
fi

cat > "$TMP/env.local" <<'EOF'
export LLM_GATEWAY_STORAGE_TYPE=local
EOF
OUT="$(run_attachment_env "$TMP/env.local" 2>&1)"; RC=$?
if [[ $RC -eq 0 && "$OUT" == *"TYPE=local"* ]]; then
  ok "local 无需凭据、不拦"
else
  bad "local 被误拦（rc=${RC} out=${OUT}）"
fi

# ── 场景⑤：写回 gateway.env 与注入 GW_ENV 的键齐全 ─────────────────────────
echo "[5] 持久化 + 注入键齐全（静态断言）"
ALL_KEYS="LLM_GATEWAY_STORAGE_TYPE LLM_GATEWAY_S3_ENDPOINT LLM_GATEWAY_S3_REGION LLM_GATEWAY_S3_ACCESS_KEY_ID LLM_GATEWAY_S3_SECRET_ACCESS_KEY LLM_GATEWAY_S3_BUCKET LLM_GATEWAY_S3_PREFIX LLM_GATEWAY_S3_FORCE_PATH_STYLE LLM_GATEWAY_OSS_ENDPOINT LLM_GATEWAY_OSS_ACCESS_KEY_ID LLM_GATEWAY_OSS_ACCESS_KEY_SECRET LLM_GATEWAY_OSS_BUCKET LLM_GATEWAY_OSS_PREFIX"
for _k in $ALL_KEYS; do
  if [[ "$WRITE_BLK" == *"$_k"* ]]; then ok "GATEWAY-ENV-WRITE 含 $_k"; else bad "GATEWAY-ENV-WRITE 缺 $_k"; fi
  if [[ "$INJ_BLK" == *"$_k"* ]]; then ok "ENV-INJECT 含 $_k"; else bad "ENV-INJECT 缺 $_k"; fi
done
LOG_LINE="$(grep -F 'log "附件存储后端已配置' <<< "$INJ_BLK" || true)"
if [[ -n "$LOG_LINE" && "$LOG_LINE" != *"SECRET"* ]]; then
  ok "注入日志不展开凭据变量"
else
  bad "注入日志可能泄漏凭据（${LOG_LINE}）"
fi

# ── 场景⑥：副节点 env 派生不跳过存储键 ──────────────────────────────────
echo "[6] 副节点 env 派生不跳过存储键"
_m="$(grep -n -m1 'LLM_GATEWAY_RUNTIME_ROLE|LLM_GATEWAY_DB_MAX_CONNS' "$ENGINE" || true)"; SKIP_LINE="$_m"
if [[ -n "$SKIP_LINE" && "$SKIP_LINE" != *"LLM_GATEWAY_STORAGE_TYPE"* ]]; then
  ok "secondary.env 全量照抄段未跳过 STORAGE/S3/OSS 键"
else
  bad "secondary.env 派生段跳过列表异常：${SKIP_LINE:-未找到}"
fi

echo
echo "════ 汇总 ════"
echo "通过 $PASS / 失败 $FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1
