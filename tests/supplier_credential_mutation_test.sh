#!/usr/bin/env bash
# supplier_credential_mutation_test.sh — 供应商凭据验收测试的
# **变异负控自证**（证明测试真的会红，不是恒绿）。
#
# 手法：逐个把「被测行为」改坏 ⇒ 期望对应测试**当场变红** ⇒ 逐字还原。
#
# ★ 为什么需要这个脚本 ★：
#
#　仓内既有纪律要求「负控必须改真正决定输出的那一处」——
#　（见 LESSONS.md 与仓库第二轮审计的「假绿」教训）。
#　本脚本把本轮 8 处改坏的**手法**固化成可复跑的门，
#　⇒ 以后任何人改这批验收测试时，都能一条命令验证「我还钉得住」。
#
# ★ 前置条件 ★：
#
#　① 真实 PostgreSQL 已就绪（DSN 由 TEST_DATABASE_URL 提供）；
#　② 库已应用 schema（00-prereqs + 01-schema + 02-seed + startup 迁移
#　　 ＋ sql/migrations/076-credential-keys.sql）。
#　③ 脚本**只改工作树**并在结束时逐字还原 ⇒ 不产生提交。
#
# 用法：
#　bash tests/supplier_credential_mutation_test.sh
#
# 退出码：0 = 全部变异都被捕获；1 = 有变异未被捕获（= 假绿）。
set -uo pipefail

# 专用 Go 构建缓存（仓内约定：编译型脚本须走 scripts/lib/gocache.sh，见专用构建缓存门）
# 从脚本位置向上找仓根；找不到共享入口就不设 GOCACHE（失败安全，不写垃圾值）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  # shellcheck disable=SC1091
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use supplier-credential-mutation || true
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT" || exit 1

PASS=0
FAIL=0
pass() { printf '  \033[0;32mPASS\033[0m %s\n' "$1"; PASS=$((PASS + 1)); }
fail() { printf '  \033[0;31mFAIL\033[0m %s\n' "$1"; FAIL=$((FAIL + 1)); }

# ── 备份要改的文件 ──
BK="$(mktemp -d)"
trap 'rm -rf "$BK"' EXIT
FILES=(
  admin/provider_credential.go
  admin/credential_status.go
  admin/credential_keys.go
  admin/credential_monitor_heatmap.go
  admin/credential_state_handlers.go
  admin/crypto.go
)
for f in "${FILES[@]}"; do
  mkdir -p "$BK/$(dirname "$f")"
  cp "$f" "$BK/$f"
done

restore() {
  for f in "${FILES[@]}"; do
    cp "$BK/$f" "$f"
  done
}

# mutate <file> <python-replace-script>
mutate() {
  local file=$1 script=$2
  python3 - "$file" <<PYEOF
import sys
path = sys.argv[1]
s = open(path).read()
$script
open(path, 'w').write(s)
PYEOF
}

# expect_red <label> <test-pattern> [go-test flags...]
expect_red() {
  local label=$1 pattern=$2; shift 2
  local out
  out=$(go test "$@" ./admin/ -run "$pattern" -count=1 2>&1)
  if printf '%s' "$out" | grep -qE '^(FAIL|--- FAIL)'; then
    pass "$label (mutation caught → RED)"
  else
    fail "$label (mutation NOT caught → still GREEN = false green)"
    printf '%s\n' "$out" | grep -E '^(ok|FAIL|--- )' | head -4 | sed 's/^/      /'
  fi
  restore
}

expect_green() {
  local label=$1 pattern=$2; shift 2
  local out
  out=$(go test "$@" ./admin/ -run "$pattern" -count=1 2>&1)
  if printf '%s' "$out" | grep -qE '^FAIL'; then
    fail "$label (baseline should be GREEN but RED)"
    printf '%s\n' "$out" | grep -E '^(--- FAIL|    )' | head -8 | sed 's/^/      /'
  else
    pass "$label (baseline GREEN)"
  fi
}

echo "═══════════════════════════════════════════════════════════════"
echo " supplier credential acceptance — mutation self-proof"
echo "═══════════════════════════════════════════════════════════════"

# ── 基线 ──
echo ""
echo "── baseline (must be GREEN) ──"
expect_green "B0 offline legs" \
  'TestSupplierCredentialStatusAllowList|TestSupplierCredentialLifecycleStatusAllowList|TestSupplierCredentialLifecycleRejectsInvalidStatusBeforeDB|TestSupplierCredentialExtraKeyRejectsInvalidInputBeforeDB|TestSupplierCredentialExtraKeyResetRejectsInvalidStatusBeforeDB|TestSupplierCredentialHeatmapStatusContract|TestSupplierCredentialBatchTestRejectsOversizedInputBeforeDB|TestSupplierCredentialRefreshModelsRejectsWrongMethodBeforeDB'
expect_green "B0 realdb legs" 'TestSupplierCredentialCRUD' -tags=integration

# ── M1: 唯一约束冲突退回 500 ──
echo ""
echo "── M1: revert unique-violation → 409 fix ──"
mutate admin/provider_credential.go '
old = """		if isUniqueViolation(err) {
			respPkg.WriteJSONError(w, http.StatusConflict,
				"credential label already exists for this provider: "+label, nil)
			return
		}
"""
assert old in s, "anchor not found"
s = s.replace(old, "", 1)
'
expect_red "M1 unique violation back to 500" \
  'TestSupplierCredentialCRUDUniqueLabelConstraint' -tags=integration

# ── M2: 凭据状态白名单放宽 ──
echo ""
echo "── M2: widen credential status allow-list ──"
mutate admin/credential_status.go '
old = "\"quota_expired\": {}, \"disabled\": {}, \"deleted\": {},"
new = "\"quota_expired\": {}, \"disabled\": {}, \"deleted\": {}, \"bogus_state\": {},"
assert old in s, "anchor not found"
s = s.replace(old, new, 1)
'
expect_red "M2 status allow-list widened" 'TestSupplierCredentialStatusAllowList'

# ── M3: extra key status 白名单移除 ──
echo ""
echo "── M3: remove extra-key status allow-list ──"
mutate admin/credential_keys.go '
old = """	if req.Status != "active" && req.Status != "invalid" {"""
new = """	if false {"""
assert old in s, "anchor not found"
s = s.replace(old, new, 1)
'
expect_red "M3 extra-key status allow-list removed" \
  'TestSupplierCredentialExtraKeyResetRejectsInvalidStatusBeforeDB'

# ── M4: 热力图阈值放宽 ──
echo ""
echo "── M4: heatmap degraded threshold 0.5 → 0.1 ──"
mutate admin/credential_monitor_heatmap.go '
old = """	if successRate >= 0.5 {
		return "degraded"
	}"""
new = """	if successRate >= 0.1 {
		return "degraded"
	}"""
assert old in s, "anchor not found"
s = s.replace(old, new, 1)
'
expect_red "M4 heatmap threshold changed" 'TestSupplierCredentialHeatmapStatusContract'

# ── M5: 批量上限放大 ──
echo ""
echo "── M5: batch limit 100 → 100000 ──"
mutate admin/credential_state_handlers.go '
old = """	if len(req.CredentialIDs) > 100 {"""
new = """	if len(req.CredentialIDs) > 100000 {"""
assert old in s, "anchor not found"
s = s.replace(old, new, 1)
'
expect_red "M5 batch limit raised to 100000" \
  'TestSupplierCredentialBatchTestRejectsOversizedInputBeforeDB'

# ── M6: 掩码暴露 8+8（泄露面扩大一倍）──
echo ""
echo "── M6: mask exposes 8+8 instead of 4+4 ──"
mutate admin/crypto.go '
old = """	return plaintext[:4] + "..." + plaintext[len(plaintext)-4:]"""
new = """	return plaintext[:8] + "..." + plaintext[len(plaintext)-8:]"""
assert old in s, "anchor not found"
s = s.replace(old, new, 1)
'
expect_red "M6 mask exposes 16 chars" \
  'TestSupplierCredentialCRUDLifecycle|TestSupplierCredentialExtraKeysNeverLeakPlaintext' -tags=integration

# ── M7: 软删除不再置 lifecycle_status='retired' ──
echo ""
echo "── M7: soft-delete stops setting lifecycle_status=retired ──"
mutate admin/provider_credential.go '
old = "lifecycle_status = '"'"'retired'"'"'"
assert old in s, "anchor not found"
s = s.replace(old, "lifecycle_status = lifecycle_status", 1)
'
expect_red "M7 soft-delete keeps lifecycle_status" \
  'TestSupplierCredentialCRUDLifecycle' -tags=integration

# ── M8: 凭据 ID ≤ 0 守卫移除 ──
echo ""
echo "── M8: remove credID<=0 guard ──"
mutate admin/provider_credential.go '
old = "if err != nil || credID <= 0 {"
new = "if err != nil {"
assert old in s, "anchor not found"
s = s.replace(old, new, 1)
'
expect_red "M8 credID<=0 guard removed" \
  'TestSupplierCredentialCRUDRejectsInvalidCredentialIDOnRealDB' -tags=integration

restore

echo ""
echo "═══════════════════════════════════════════════════════════════"
printf ' mutation self-proof: PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
echo "═══════════════════════════════════════════════════════════════"
[ "$FAIL" -eq 0 ]
