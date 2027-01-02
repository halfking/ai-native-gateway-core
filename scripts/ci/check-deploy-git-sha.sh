#!/usr/bin/env bash
# G5/G6: Validate deployed /healthz payload has non-empty, clean (non -dirty) git_sha,
# optional expected SHA match, and ready/ok status.
set -euo pipefail

URL=""
FILE=""
USE_STDIN=0
EXPECTED_SHA=""
REQUIRE_READY=1

usage() {
  cat <<'EOF'
Usage: check-deploy-git-sha.sh (--url <healthz_url> | --file <json_file> | --stdin) [--expected-sha <sha>] [--allow-not-ready]
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url)
      URL="${2:-}"
      shift 2
      ;;
    --file)
      FILE="${2:-}"
      shift 2
      ;;
    --stdin)
      USE_STDIN=1
      shift
      ;;
    --expected-sha)
      EXPECTED_SHA="${2:-}"
      shift 2
      ;;
    --allow-not-ready)
      REQUIRE_READY=0
      shift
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

sources=0
[[ -n "$URL" ]] && sources=$((sources + 1))
[[ -n "$FILE" ]] && sources=$((sources + 1))
[[ "$USE_STDIN" -eq 1 ]] && sources=$((sources + 1))
if [[ "$sources" -ne 1 ]]; then
  echo "ERROR: specify exactly one of --url, --file, or --stdin" >&2
  usage >&2
  exit 2
fi

if [[ -n "$URL" ]]; then
  PAYLOAD="$(curl -fsSL -m 10 "$URL")"
elif [[ -n "$FILE" ]]; then
  PAYLOAD="$(cat "$FILE")"
else
  PAYLOAD="$(cat)"
fi

python3 - "$PAYLOAD" "$EXPECTED_SHA" "$REQUIRE_READY" <<'PY'
import json
import sys

raw, expected_sha, require_ready = sys.argv[1], sys.argv[2].strip(), sys.argv[3] == "1"

try:
    data = json.loads(raw)
except Exception as exc:
    print(f"FAIL: invalid JSON payload: {exc}", file=sys.stderr)
    sys.exit(1)

if not isinstance(data, dict):
    print("FAIL: healthz payload is not a JSON object", file=sys.stderr)
    sys.exit(1)

git_sha = str(data.get("git_sha") or "").strip()
if not git_sha:
    print("FAIL: git_sha is empty or missing", file=sys.stderr)
    sys.exit(1)

if "-dirty" in git_sha:
    print(f"FAIL: git_sha contains -dirty: {git_sha}", file=sys.stderr)
    sys.exit(1)

if expected_sha:
    if len(expected_sha) < 7 or len(git_sha) < 7:
        if git_sha != expected_sha:
            print(f"FAIL: git_sha mismatch: got={git_sha} expected={expected_sha}", file=sys.stderr)
            sys.exit(1)
    elif not (git_sha == expected_sha or git_sha.startswith(expected_sha) or expected_sha.startswith(git_sha)):
        print(f"FAIL: git_sha mismatch: got={git_sha} expected={expected_sha}", file=sys.stderr)
        sys.exit(1)

if require_ready:
    status = data.get("status")
    ready = data.get("ready")
    if status != "ok":
        print(f"FAIL: status is not ok: {status!r}", file=sys.stderr)
        sys.exit(1)
    if ready is not True:
        print(f"FAIL: ready is not true: {ready!r}", file=sys.stderr)
        sys.exit(1)

print(f"PASS: healthz git_sha={git_sha} status={data.get('status')!r} ready={data.get('ready')!r}")
PY
