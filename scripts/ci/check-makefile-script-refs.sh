#!/usr/bin/env bash
# G8: Statically verify that script and Makefile.release references in Makefile exist.
set -euo pipefail

MAKEFILE="Makefile"
ROOT="."
BASELINE=""

usage() {
  cat <<'EOF'
Usage: check-makefile-script-refs.sh [--makefile <path>] [--root <dir>] [--baseline <allowlist_file>]
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --makefile)
      MAKEFILE="${2:-}"
      shift 2
      ;;
    --root)
      ROOT="${2:-}"
      shift 2
      ;;
    --baseline)
      BASELINE="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ ! -f "$MAKEFILE" ]]; then
  echo "ERROR: Makefile not found: $MAKEFILE" >&2
  exit 2
fi

python3 - "$MAKEFILE" "$ROOT" "$BASELINE" <<'PY'
import os
import re
import sys

makefile_path, root_dir, baseline_path = sys.argv[1], sys.argv[2], sys.argv[3]

allowlist = set()
if baseline_path:
    if not os.path.isfile(baseline_path):
        print(f"ERROR: baseline file not found: {baseline_path}", file=sys.stderr)
        sys.exit(2)
    with open(baseline_path, "r", encoding="utf-8") as fh:
        for line in fh:
            s = line.strip()
            if s and not s.startswith("#"):
                allowlist.add(s)

pattern = re.compile(r'(?:\$\(CURDIR\)/|\./)?((?:scripts|tests)/[A-Za-z0-9_./-]+\.(?:sh|py)|Makefile\.release)\b')

refs = {}
with open(makefile_path, "r", encoding="utf-8", errors="replace") as fh:
    for lineno, line in enumerate(fh, 1):
        stripped = line.lstrip()
        if stripped.startswith("#"):
            continue
        for m in pattern.finditer(line):
            ref = m.group(1)
            if "$" in ref:
                continue
            refs.setdefault(ref, []).append(lineno)

missing_unexpected = []
missing_baseline = []
for ref in sorted(refs):
    full = os.path.join(root_dir, ref)
    if not os.path.exists(full):
        if ref in allowlist:
            missing_baseline.append((ref, refs[ref]))
        else:
            missing_unexpected.append((ref, refs[ref]))

print(f"Checked {len(refs)} unique script/release references in {makefile_path}")
if missing_baseline:
    print(f"Baseline-allowlisted missing references ({len(missing_baseline)}):")
    for ref, lines in missing_baseline:
        print(f"  [baseline] {ref} (lines: {','.join(map(str, lines))})")

if missing_unexpected:
    print(f"FAIL: {len(missing_unexpected)} unexpected missing reference(s):", file=sys.stderr)
    for ref, lines in missing_unexpected:
        print(f"  [missing] {ref} (lines: {','.join(map(str, lines))})", file=sys.stderr)
    sys.exit(1)

print("PASS: no unexpected missing Makefile script references")
PY
