#!/usr/bin/env bash
# =============================================================================
# admin_credential_drift_preflight_test.sh
# —— scripts/ops/check-admin-credential-drift-211.sh 的离线契约门
# =============================================================================
# 2026-12-21 R1：部署前只读预检「部署凭据 vs 211 users.password_hash」。
# 纯 bash + 假 ssh：钉住语义、退出码与口令纪律（不进 argv、不进输出）。
# =============================================================================
set -uo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$ROOT/scripts/ops/check-admin-credential-drift-211.sh"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
pass=0; fail=0
ok(){ pass=$((pass+1)); printf '  ok   %s\n' "$1"; }
bad(){ fail=$((fail+1)); printf '  FAIL %s\n' "$1"; }
check(){ if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1 (期望=$2 实得=$3)"; fi; }

[[ -f "$SCRIPT" ]] || { echo "找不到 $SCRIPT"; exit 1; }
bash -n "$SCRIPT" || { echo "语法错误"; exit 1; }

mkdir -p "$TMP/bin"
cat > "$TMP/bin/ssh" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "${SSH_ARGS_LOG:-/dev/null}"
if [[ -n "${SSH_STDIN_LOG:-}" ]]; then cat > "$SSH_STDIN_LOG"; else cat >/dev/null; fi
printf '%s\n' "${SSH_REPLY:-}"
STUB
chmod +x "$TMP/bin/ssh"

PW='pw$with&weird "chars" 1'
: > "$TMP/args.log"
run() {
  SSH_REPLY="$1" SSH_ARGS_LOG="$TMP/args.log" PATH="$TMP/bin:$PATH" \
    DD_ADMIN_USER=admin DD_ADMIN_PASSWORD="$PW" \
    bash "$SCRIPT" 2>&1
}

# ① 一致 ⇒ rc=0 + OK
out="$(run t)"; rc=$?
check "① 一致：rc=0" "0" "$rc"
if grep -q 'OK' <<<"$out"; then ok "① 一致：输出 OK"; else bad "① 一致：缺 OK（${out}）"; fi

# ② 漂移 ⇒ rc=3 + DRIFT 提示
out="$(run f)"; rc=$?
check "② 漂移：rc=3" "3" "$rc"
if grep -q 'DRIFT' <<<"$out"; then ok "② 漂移：输出 DRIFT"; else bad "② 漂移：缺 DRIFT（${out}）"; fi

# ③ 账号不存在 ⇒ rc=0 + SKIP none
out="$(run none)"; rc=$?
check "③ 无该行：fail-open rc=0" "0" "$rc"
if grep -q '没有 username' <<<"$out"; then ok "③ 无该行：给出建号提示"; else bad "③ 无该行：原因不明确（${out}）"; fi

# ④ ssh/库不可用 ⇒ fail-open rc=0 + SKIP
out="$(run '')"; rc=$?
check "④ 不可用：fail-open rc=0" "0" "$rc"
if grep -q 'SKIP' <<<"$out"; then ok "④ 不可用：明说 SKIP"; else bad "④ 不可用：没有 SKIP（${out}）"; fi

# ⑤ 口令纪律：不进 ssh argv、不进输出
if grep -qF -- "$PW" "$TMP/args.log" 2>/dev/null; then bad "⑤ ★ 口令泄漏进 ssh argv"; else ok "⑤ 口令未进 ssh argv"; fi
all_out="$(run t; run f; run none)"
if grep -qF -- "$PW" <<<"$all_out"; then bad "⑤ ★ 口令出现在输出"; else ok "⑤ 口令未出现在输出"; fi

# ⑥ 凭据经 stdin 的 base64 两行传递，且 stdin 不出现明文
SSH_STDIN_LOG="$TMP/stdin.log" run t >/dev/null || true
lines="$(wc -l < "$TMP/stdin.log" | tr -d ' ')"
check "⑥ 凭据经 stdin 传递（2 行）" "2" "$lines"
if grep -qF -- "$PW" "$TMP/stdin.log"; then bad "⑥ ★ 口令以明文出现在 stdin（应 base64）"; else ok "⑥ stdin 中不含明文口令"; fi

printf '\n结果: %d 通过, %d 失败\n' "$pass" "$fail"
(( fail == 0 )) || exit 1
