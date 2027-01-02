#!/usr/bin/env bash
# scripts/checks/deploy-health-assert.sh — G5/G6 部署健康断言
#
# 判据：
#   G5：git_sha 不含 -dirty（构建干净可追溯）；--sha 自身含 -dirty 亦判红。
#   G6：healthz JSON 的 status == "ok"、ready == true、git_sha 非空，
#       且（给了 --sha 时）git_sha == --sha。
#
# 用法：
#   bash scripts/checks/deploy-health-assert.sh --sha <sha> --url http://127.0.0.1:8783/healthz
#   bash scripts/checks/deploy-health-assert.sh --sha <sha> --file health.json
#   cat health.json | bash scripts/checks/deploy-health-assert.sh --sha <sha>
# 退出码：0 = PASS；1 = 断言失败（含取不到端点 / 非法 JSON）；2 = 用法/环境错误。
set -uo pipefail

SHA=""
URL=""
FILE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --sha)
      [ $# -ge 2 ] || { echo "usage: deploy-health-assert.sh --sha SHA [--url URL | --file FILE]" >&2; exit 2; }
      SHA="$2"; shift 2 ;;
    --url)
      [ $# -ge 2 ] || { echo "usage: deploy-health-assert.sh --sha SHA [--url URL | --file FILE]" >&2; exit 2; }
      URL="$2"; shift 2 ;;
    --file)
      [ $# -ge 2 ] || { echo "usage: deploy-health-assert.sh --sha SHA [--url URL | --file FILE]" >&2; exit 2; }
      FILE="$2"; shift 2 ;;
    -h|--help)
      sed -n '2,15p' "$0"
      exit 0 ;;
    *)
      echo "unknown option: $1" >&2
      exit 2 ;;
  esac
done
if [ -n "$URL" ] && [ -n "$FILE" ]; then
  echo "--url and --file are mutually exclusive" >&2
  exit 2
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "deploy-health-assert: ABORT (python3 not found in PATH)" >&2
  exit 2
fi

TMP_PAYLOAD=""
TMP_ERR=""
cleanup() {
  [ -n "$TMP_PAYLOAD" ] && rm -f "$TMP_PAYLOAD"
  [ -n "$TMP_ERR" ] && rm -f "$TMP_ERR"
}
trap cleanup EXIT

if [ -n "$URL" ]; then
  command -v curl >/dev/null 2>&1 || { echo "deploy-health-assert: ABORT (curl not found in PATH)" >&2; exit 2; }
  TMP_PAYLOAD="$(mktemp "${TMPDIR:-/tmp}/healthz.XXXXXX")" || exit 2
  TMP_ERR="$(mktemp "${TMPDIR:-/tmp}/healthz-err.XXXXXX")" || exit 2
  if ! curl -fsS -m "${HEALTH_ASSERT_TIMEOUT:-5}" "$URL" -o "$TMP_PAYLOAD" 2>"$TMP_ERR"; then
    echo "deploy-health-assert: FAIL (health endpoint unreachable: $URL)" >&2
    cat "$TMP_ERR" >&2 || true
    exit 1
  fi
  INPUT="$TMP_PAYLOAD"
elif [ -n "$FILE" ]; then
  INPUT="$FILE"
else
  TMP_PAYLOAD="$(mktemp "${TMPDIR:-/tmp}/healthz.XXXXXX")" || exit 2
  cat > "$TMP_PAYLOAD" || true
  INPUT="$TMP_PAYLOAD"
fi

python3 - "$INPUT" "$SHA" <<'PY'
import json
import sys

path, expected = sys.argv[1], sys.argv[2].strip()
failures = []

try:
    with open(path, encoding="utf-8", errors="replace") as fh:
        data = json.load(fh)
except Exception as exc:
    print("deploy-health-assert: FAIL (payload is not valid JSON: %s)" % exc, file=sys.stderr)
    sys.exit(1)

if not isinstance(data, dict):
    print("deploy-health-assert: FAIL (payload root is not a JSON object)", file=sys.stderr)
    sys.exit(1)

if expected.endswith("-dirty"):
    failures.append("G5: expected build SHA is dirty (%s)" % expected)

status = data.get("status")
ready = data.get("ready")
sha = data.get("git_sha")

if status != "ok":
    failures.append("G6: status=%r, want 'ok'" % (status,))
if ready is not True:
    failures.append("G6: ready=%r, want true" % (ready,))
if not isinstance(sha, str) or not sha.strip():
    failures.append("G6: git_sha missing or empty")
else:
    if sha.endswith("-dirty"):
        failures.append("G5: git_sha=%s is dirty (deployment build not traceable)" % sha)
    if expected and sha != expected:
        failures.append("G6: git_sha=%s != expected build SHA %s" % (sha, expected))

if failures:
    for msg in failures:
        print("FAIL: " + msg, file=sys.stderr)
    print("deploy-health-assert: FAIL")
    sys.exit(1)

print("deploy-health-assert: PASS (git_sha=%s)" % sha)
sys.exit(0)
PY
rc=$?
exit "$rc"
