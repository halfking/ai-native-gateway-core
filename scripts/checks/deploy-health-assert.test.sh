#!/usr/bin/env bash
# =====================================================================
# scripts/checks/deploy-health-assert.test.sh — G5/G6 断言脚本的夹具自测（快门）
#
# 对照臂：
#   A 干净 payload + SHA 一致 → PASS
#   B payload git_sha 带 -dirty → FAIL（G5）
#   C git_sha 与期望 SHA 不一致 → FAIL（G6）
#   D ready=false → FAIL（G6）
#   E status!=ok → FAIL（G6）
#   F 期望 SHA 自身带 -dirty → FAIL（G5）
#   G 非法 JSON → FAIL
#   H 缺 git_sha → FAIL
#   I 不给 --sha（仍查非 dirty）→ PASS
#   J stdin 输入 → PASS
#   K 未知参数 → 用法错误 rc=2
#   L 不给 --sha 但 payload dirty → FAIL
#
# 退出码：0 = 全部对照臂符合预期；1 = 有臂不符合预期；2 = 用法/环境错误。
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ASSERT="$REPO_ROOT/scripts/checks/deploy-health-assert.sh"
[ -f "$ASSERT" ] || { echo "missing $ASSERT" >&2; exit 2; }

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf '  ok   - %s\n' "$1"; }
bad() { FAIL=$((FAIL + 1)); printf '  FAIL - %s\n' "$1"; }

WORK="$(mktemp -d "${TMPDIR:-/tmp}/health-assert-test-XXXXXX")" || exit 2
trap 'cd /; rm -rf "$WORK"' EXIT

cat > "$WORK/clean.json" <<'JSON'
{"status":"ok","ready":true,"git_sha":"6e5266c9c0f1","version":"2.6.22-6e5266c9c0f1-20270102-3600"}
JSON
cat > "$WORK/dirty.json" <<'JSON'
{"status":"ok","ready":true,"git_sha":"6e5266c9-dirty","version":"2.6.22-6e5266c9-dirty-20270101-3580"}
JSON
cat > "$WORK/notready.json" <<'JSON'
{"status":"ok","ready":false,"git_sha":"6e5266c9c0f1"}
JSON
cat > "$WORK/badstatus.json" <<'JSON'
{"status":"degraded","ready":true,"git_sha":"6e5266c9c0f1"}
JSON
cat > "$WORK/nosha.json" <<'JSON'
{"status":"ok","ready":true}
JSON
printf 'not-json-at-all\n' > "$WORK/broken.json"

expect_rc() { # name want_rc got_rc out needle
  local name="$1" want="$2" got="$3" out="$4" needle="$5"
  if [ "$got" != "$want" ]; then
    bad "${name}（期望 rc=${want}，实际 rc=${got}；输出：$(printf '%s' "$out" | tail -3 | tr '\n' ' ')）"
    return
  fi
  if [ -n "$needle" ] && ! printf '%s' "$out" | grep -qF -- "$needle"; then
    bad "${name}（rc 符合但输出缺少 '$needle'）"
    return
  fi
  ok "$name"
}

out="$(bash "$ASSERT" --sha 6e5266c9c0f1 --file "$WORK/clean.json" 2>&1)"; rc=$?
expect_rc "臂 A：干净 payload + SHA 一致通过" 0 "$rc" "$out" "deploy-health-assert: PASS"

out="$(bash "$ASSERT" --sha 6e5266c9 --file "$WORK/dirty.json" 2>&1)"; rc=$?
expect_rc "臂 B：payload git_sha 带 -dirty 判红（G5）" 1 "$rc" "$out" "is dirty"

out="$(bash "$ASSERT" --sha deadbeef --file "$WORK/clean.json" 2>&1)"; rc=$?
expect_rc "臂 C：SHA 不一致判红（G6）" 1 "$rc" "$out" "expected build SHA"

out="$(bash "$ASSERT" --sha 6e5266c9c0f1 --file "$WORK/notready.json" 2>&1)"; rc=$?
expect_rc "臂 D：ready=false 判红" 1 "$rc" "$out" "ready="

out="$(bash "$ASSERT" --sha 6e5266c9c0f1 --file "$WORK/badstatus.json" 2>&1)"; rc=$?
expect_rc "臂 E：status!=ok 判红" 1 "$rc" "$out" "status="

out="$(bash "$ASSERT" --sha 6e5266c9-dirty --file "$WORK/clean.json" 2>&1)"; rc=$?
expect_rc "臂 F：期望 SHA 自身带 -dirty 判红（G5）" 1 "$rc" "$out" "expected build SHA is dirty"

out="$(bash "$ASSERT" --sha 6e5266c9c0f1 --file "$WORK/broken.json" 2>&1)"; rc=$?
expect_rc "臂 G：非法 JSON 判红" 1 "$rc" "$out" "not valid JSON"

out="$(bash "$ASSERT" --sha 6e5266c9c0f1 --file "$WORK/nosha.json" 2>&1)"; rc=$?
expect_rc "臂 H：缺 git_sha 判红" 1 "$rc" "$out" "git_sha missing"

out="$(bash "$ASSERT" --file "$WORK/clean.json" 2>&1)"; rc=$?
expect_rc "臂 I：不给 --sha 仍校验通过" 0 "$rc" "$out" "deploy-health-assert: PASS"

out="$(cat "$WORK/clean.json" | bash "$ASSERT" --sha 6e5266c9c0f1 2>&1)"; rc=$?
expect_rc "臂 J：stdin 输入通过" 0 "$rc" "$out" "deploy-health-assert: PASS"

out="$(bash "$ASSERT" --bogus 2>&1)"; rc=$?
expect_rc "臂 K：未知参数返回用法错误 rc=2" 2 "$rc" "$out" "unknown option"

out="$(bash "$ASSERT" --file "$WORK/dirty.json" 2>&1)"; rc=$?
expect_rc "臂 L：不给 --sha 但 payload dirty 仍判红" 1 "$rc" "$out" "git_sha=6e5266c9-dirty is dirty"

if [ "$FAIL" -ne 0 ]; then
  printf 'deploy-health-assert.test: FAIL（%d 条不满足）\n' "$FAIL" >&2
  exit 1
fi
printf 'deploy-health-assert.test: PASS（%d 条）\n' "$PASS"
exit 0
