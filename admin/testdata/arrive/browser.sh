#!/bin/bash
set -euo pipefail
url=$1
work=$2
: "${CHROMIUM_BIN:?set CHROMIUM_BIN to a local headless Chrome executable}"
command -v browser-use >/dev/null
[[ -x "$CHROMIUM_BIN" ]]
export ANONYMIZED_TELEMETRY=false BROWSER_USE_CLOUD_SYNC=false BROWSER_USE_DISABLE_EXTENSIONS=true NO_PROXY=localhost,127.0.0.1
export HTTP_PROXY=http://127.0.0.1:1 HTTPS_PROXY=http://127.0.0.1:1
session="arrive-$$"
profile="$work/profile"
"$CHROMIUM_BIN" --window-size=1800,1120 --use-gl=angle --use-angle=swiftshader --enable-unsafe-swiftshader --lang=zh-CN --user-data-dir="$profile" --remote-debugging-port=0 --disable-background-networking \
  --disable-component-update --no-first-run --disable-sync \
  --host-resolver-rules='MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1' \
  --proxy-server='http://127.0.0.1:1' --proxy-bypass-list='127.0.0.1;localhost' about:blank >"$work/chrome.log" 2>&1 &
chrome=$!
finish() {
  browser-use --session "$session" close || true
  kill "$chrome" 2>/dev/null || true
  wait "$chrome" || true
}
trap finish EXIT
for attempt in {1..50}; do
  [[ -s "$profile/DevToolsActivePort" ]] && break
  sleep .2
done
port=$(head -1 "$profile/DevToolsActivePort")
audit_browser() { browser-use --session "$session" --cdp-url "http://127.0.0.1:$port" "$@"; }
audit_browser open "$url"
if [[ "$url" == */live* ]]; then
  dispatch=false
  [[ "$url" == *'?dispatch=1' ]] && dispatch=true
  audit_browser eval "window.testDispatch=$dispatch;$(cat live.js)"
  for attempt in {1..110}; do
    audit_browser eval 'window.liveResult || "waiting"' >"$work/result.txt"
    grep -Eq '^result: (PASS|FAIL) ' "$work/result.txt" && break
    sleep .5
  done
else
  sleep 2
  audit_browser state | tee "$work/state.txt"
  button=$(sed -nE 's/.*\[([0-9]+)\]<button.*/\1/p' "$work/state.txt"|head -1)
  [[ -n "$button" ]] || exit 3
  audit_browser click "$button"
  for attempt in {1..10}; do
    audit_browser eval 'document.querySelector("#result").textContent' >"$work/result.txt"
    grep -Eq 'PASS |FAIL ' "$work/result.txt" && break
    sleep .5
  done
fi
cat "$work/result.txt"
if [[ -n "${ARRIVE_SCREENSHOT:-}" ]]; then
  audit_browser screenshot "$ARRIVE_SCREENSHOT"
fi
grep -q '^result: PASS {' "$work/result.txt"
