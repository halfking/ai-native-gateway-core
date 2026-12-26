#!/usr/bin/env bash
# =============================================================================
# scripts/deploy-seamless-mcp_proxy_env_test.sh
#
# 判据门：MCP 网关的**可信代理网段**在**部署引擎**里的落地与跨部署保留。
#
# 为什么要有这道门（2026-12-26 第九轮批判式审计轮 R9-4）：
#   R9-4 修掉了「MCP 引导面（**免认证**面）的每 IP 限流被伪造的
#   `X-Forwarded-For` 绕过」这个洞 ⇒ 修法是「**只在直接对端属于可信代理
#   网段时**才信转发头」⇒ 而那个网段来自 `MCP_GATEWAY_TRUSTED_PROXY_CIDRS`。
#
#   ★ 引擎的 env 文件**每次部署都被重写** ⇒ 只在部署机 export 一次，
#     下一次部署就没了 ⇒ 限流口径**静默**回到「不信 XFF」
#     ⇒ ⇒ 「今天在拦、明天不拦」是一个**看不见**的故障
#     （与 IDENTITY_SHARED_SECRET / ASM 开关同一类）。
#
#   ★ 而且它**不能**借主网关的 `LLM_GATEWAY_TRUSTED_PROXY_CIDRS`
#     ⇒ MCP 挂载在**另一个** mux（`cmd/gateway/main.go` 的
#     `registerMCPGateway`）⇒ **不在**中间件链内 ⇒ **不共享** ctx
#     ⇒ ⇒ 必须**单独**注入一个 env。
#
# 测法：按哨兵注释**抽取引擎里的真代码块**在沙箱里跑 ⇒ 测的是真实现，
#       不是把逻辑复制一份的假实现（复制品会跟引擎一起漂移，测了等于没测）。
#
# 用法: bash scripts/deploy-seamless-mcp_proxy_env_test.sh
# 退出码: 0 = 全过；1 = 有断言红
# =============================================================================
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENGINE="$SCRIPT_DIR/deploy-seamless-docker.sh"

PASS=0
FAIL=0
TMP="$(mktemp -d)"
cleanup() {
  python3 -c 'import shutil,sys; shutil.rmtree(sys.argv[1], ignore_errors=True)' "$TMP" 2>/dev/null || true
}
trap cleanup EXIT

ok()   { PASS=$((PASS+1)); printf '  ✓ %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  ✗ %s\n' "$1"; }
check() { # <描述> <期望> <实际>
  if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1（期望 [$2] 实际 [$3]）"; fi
}

extract_block() {
  awk -v b="$2" -v e="$3" '
    index($0, b) { f = 1 }
    f { print }
    index($0, e) { f = 0 }
  ' "$1"
}

echo "=== 判据门：deploy-seamless-mcp_proxy_env_test ==="

[[ -f "$ENGINE" ]] || { echo "✗ 找不到引擎：$ENGINE"; exit 1; }

# ── 场景①：引擎里确实有这三处（MCP 独立 env 的三段式）────────────────────
echo "[1] 结构：读侧 / 写回落盘 / 注入 三处都在"
if grep -q 'MCP_GATEWAY_TRUSTED_PROXY_CIDRS' "$ENGINE"; then
  ok "引擎里存在 MCP_GATEWAY_TRUSTED_PROXY_CIDRS"
else
  bad "引擎里没有 MCP_GATEWAY_TRUSTED_PROXY_CIDRS（MCP 网关拿不到可信代理网段）"
fi

READ_BLK="$(extract_block "$ENGINE" '# MCP 网关的可信代理网段（2026-12-26 第九轮批判式审计轮 R9-4）。' '# ── 探测物理隔离车道（2026-11-02）')"
if [[ "$READ_BLK" == *'MCP_GATEWAY_TRUSTED_PROXY_CIDRS'* && "$READ_BLK" == *'_dd_unq'* ]]; then
  ok "读侧块存在且含 env 文件回读（跨部署保留）"
else
  bad "读侧块缺失或未含 env 文件回读"
fi

WRITE_BLK="$(extract_block "$ENGINE" '# ── GATEWAY-ENV-WRITE:BEGIN ──' '# ── GATEWAY-ENV-WRITE:END ──')"
if [[ "$WRITE_BLK" == *"MCP_GATEWAY_TRUSTED_PROXY_CIDRS=%q"* ]]; then
  ok "GATEWAY-ENV-WRITE 块会写回 MCP 可信代理网段"
else
  bad "GATEWAY-ENV-WRITE 块未写回 MCP 可信代理网段"
fi

INJ_HIT="$(grep -c -- '-e "MCP_GATEWAY_TRUSTED_PROXY_CIDRS=' "$ENGINE")"
if [[ "$INJ_HIT" -ge 1 ]]; then
  ok "容器注入侧有 -e MCP_GATEWAY_TRUSTED_PROXY_CIDRS（$INJ_HIT 处）"
else
  bad "容器注入侧缺 -e MCP_GATEWAY_TRUSTED_PROXY_CIDRS"
fi

# ── 场景②：格式体检必须与主网关**同款**（只接受 CIDR 字符集）─────────────
echo "[2] 格式体检：非法值不注入"
if [[ "$READ_BLK" == *'^[0-9a-fA-F:.,/]+$'* ]]; then
  ok "读侧有 CIDR 字符集体检（非法值丢弃 ⇒ 回落 fail-closed）"
else
  bad "读侧缺 CIDR 字符集体检"
fi

# ── 场景③：★ 关键 ★：MCP 的 env 与主网关的 env 是**两个独立变量** ────────
echo "[3] 独立性：MCP 网段不得借主网关那个变量"
if [[ "$READ_BLK" == *'MCP_TRUSTED_PROXY_CIDRS="${MCP_GATEWAY_TRUSTED_PROXY_CIDRS:-}"'* ]]; then
  ok "读侧只认 MCP_GATEWAY_TRUSTED_PROXY_CIDRS（不回落主网关那个）"
else
  bad "读侧的口径不对（可能误借 LLM_GATEWAY_TRUSTED_PROXY_CIDRS）"
fi
if [[ "$READ_BLK" == *"LLM_GATEWAY_TRUSTED_PROXY_CIDRS"* ]]; then
  bad "读侧块里出现了主网关变量名（两个网段必须独立）"
else
  ok "读侧块里没有主网关变量名"
fi

# ── 场景④：沙箱里跑**真**读侧代码块 ─────────────────────────────────────
echo "[4] 沙箱：读侧真代码块的行为"
_DD_UNQ_FN="$(sed -n '/^_dd_unq() {/,/^}/p' "$ENGINE")"
if [[ -z "$_DD_UNQ_FN" ]]; then echo "✗ 引擎里提取不到 _dd_unq 函数"; exit 1; fi

run_read() { # <env_file> <deployer_env_value> ⇒ 打印解析后的值
  (
    set -uo pipefail
    ENV_FILE="$1"
    MCP_GATEWAY_TRUSTED_PROXY_CIDRS="$2"
    log() { :; }
    eval "$_DD_UNQ_FN"
    eval "$READ_BLK"
    printf '%s\n' "$MCP_TRUSTED_PROXY_CIDRS"
  )
}

cat > "$TMP/env.keep" <<'EOF'
export LLM_GATEWAY_STORAGE_MODE=full
export MCP_GATEWAY_TRUSTED_PROXY_CIDRS=10.0.0.0/8
EOF
check "沿用 env 文件里的旧值（跨部署保留）" "10.0.0.0/8" "$(run_read "$TMP/env.keep" "")"
check "部署机环境变量优先"                 "172.16.0.0/12" "$(run_read "$TMP/env.keep" "172.16.0.0/12")"
check "无 env 文件且无部署机变量 ⇒ 空"     ""              "$(run_read "$TMP/nope" "")"
check "非法字符值被丢弃 ⇒ 空"             ""              "$(run_read "$TMP/nope" "10.0.0.0/8 && id")"

cat > "$TMP/env.quoted" <<'EOF'
export MCP_GATEWAY_TRUSTED_PROXY_CIDRS='10.0.0.0/8'
EOF
check "bash %q 的引号形态被剥" "10.0.0.0/8" "$(run_read "$TMP/env.quoted" "")"

# ── 场景⑤：★ 关键 ★：主网关的网段**不得**被当成 MCP 的网段 ──────────────
echo "[5] 隔离：主网关网段不喂给 MCP"
cat > "$TMP/env.mainonly" <<'EOF'
export LLM_GATEWAY_TRUSTED_PROXY_CIDRS=192.168.0.0/16
EOF
check "只有主网关那个变量时，MCP 侧为空" "" "$(run_read "$TMP/env.mainonly" "")"

echo
echo "=== 结果：通过 $PASS / 失败 $FAIL ==="
[[ "$FAIL" -eq 0 ]] || exit 1
