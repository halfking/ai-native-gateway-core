#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
TARGET="$SCRIPT_DIR/check-makefile-script-refs.sh"

TMPDIR_TEST="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_TEST"' EXIT

mkdir -p "$TMPDIR_TEST/scripts"
touch "$TMPDIR_TEST/scripts/ok.sh"

cat >"$TMPDIR_TEST/Makefile.ok" <<'EOF'
# comment mentioning scripts/ignored-missing.sh
.PHONY: ok
ok:
	@bash scripts/ok.sh
EOF

cat >"$TMPDIR_TEST/Makefile.bad" <<'EOF'
.PHONY: bad
bad:
	@bash scripts/ok.sh
	@bash scripts/missing-one.sh
	@make -f Makefile.release build
EOF

cat >"$TMPDIR_TEST/baseline.txt" <<'EOF'
# known debt
scripts/missing-one.sh
Makefile.release
EOF

# 1. Clean Makefile passes
bash "$TARGET" --makefile "$TMPDIR_TEST/Makefile.ok" --root "$TMPDIR_TEST" >/dev/null

# 2. Broken Makefile fails without baseline
if bash "$TARGET" --makefile "$TMPDIR_TEST/Makefile.bad" --root "$TMPDIR_TEST" >/dev/null 2>&1; then
  echo "FAIL: expected broken Makefile to fail" >&2
  exit 1
fi

# 3. Broken Makefile passes when known refs are in baseline
bash "$TARGET" --makefile "$TMPDIR_TEST/Makefile.bad" --root "$TMPDIR_TEST" --baseline "$TMPDIR_TEST/baseline.txt" >/dev/null

echo "PASS: all check-makefile-script-refs.sh tests passed (3/3)"
