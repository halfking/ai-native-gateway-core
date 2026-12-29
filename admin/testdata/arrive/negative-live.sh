#!/bin/bash
# Use only temporary copies of the unminified build. A generic failure is not proof.
set -euo pipefail
# 专用 Go 构建缓存（仓内约定：编译型脚本须走 scripts/lib/gocache.sh，见专用构建缓存门）
# 从脚本位置向上找仓根；找不到共享入口就不设 GOCACHE（失败安全，不写垃圾值）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  # shellcheck disable=SC1091
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use arrive-live-negative || true
fi
: "${LIVE_DIST:?build-live.sh output dist required}"
target=TestLivePageReplay
if [[ "${1:-}" == dispatch ]]; then target=TestLiveDispatchReplay; fi
work=$(mktemp -d)
work=$(cd "$work" && pwd -P)
echo "Control logs: $work"
nice -n 15 go test -mod=vendor -p=1 -c -o "$work/live.test" ./admin/testdata/arrive
cd admin/testdata/arrive

control() {
  local name=$1 chunk=$2 expected=$3 from=$4 to=$5
  local dir="$work/$name" log="$work/$name.log"
  cp -R "$LIVE_DIST" "$dir"
  node --input-type=module - "$dir/assets" "$chunk" "$from" "$to" <<'JS'
import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
const [dir, chunk, from, to] = process.argv.slice(2)
const files = readdirSync(dir).filter(f => f.startsWith(chunk + '-') && f.endsWith('.js'))
let count = 0
for (const file of files) {
  const path = dir + '/' + file
  const code = readFileSync(path, 'utf8')
  count += code.split(from).length - 1
  if (code.includes(from)) writeFileSync(path, code.replace(from, to))
}
if (count !== 1) throw Error('Expected one mutation point for ' + chunk + ', got ' + count)
JS
  if LIVE_DIST="$dir" nice -n 15 "$work/live.test" -test.parallel=1 -test.v \
      -test.timeout=180s -test.run "^$target$" >"$log" 2>&1; then
    echo "Missed mutation: $name" >&2
    exit 1
  fi
  grep -F 'result: FAIL ["Error: ' "$log" | grep -E "$expected" | cut -c1-150
  grep -q "^--- FAIL: $target" "$log"
}

if [[ "$target" == TestLiveDispatchReplay ]]; then
  control credential index 'switch req-a' 'function recordAction(action) {' \
    'function recordAction(action) { if (action.action === "node_switch") action.from_credential_id = "201";'
  control foreign index 'isolation req-b' 'function recordAction(action) {' \
    'function recordAction(action) { if (action.request_id === "req-b" && action.action === "node_selected") action.credential_id = 102;'
fi
control store index '(store|station) req-b' 'function recordAction(action) {' \
  'function recordAction(action) { if (action.request_id === "req-b") action.local_inference = "true";'
control selection LiveTopologyView 'station req-b' 'return props.trace ?? (tracking.value ?' \
  'return props.trace ? props.lookupTrace("req-a") : (tracking.value ?'
control replay LiveTopologyView 'play trace req-b' 'isProbe: !!req.is_probe, trace: selectedTrace.value' \
  'isProbe: !!req.is_probe, trace: lookupTrace("req-a")'
control draw threeFlow 'draw trace req-' 'if (pinned && !tracked) continue;' '/* allow stale flights */'

if [[ "$target" == TestLiveDispatchReplay ]]; then
  # Keep every event and the browser assertions intact. An extra slot removes
  # the actual wait, even though the scheduler still emits node_enqueued.
  node --input-type=module - "$work" <<'JS'
import { readFileSync, writeFileSync } from 'node:fs'
const work = process.argv[2]
const source = process.cwd() + '/dispatch_test.go'
const code = readFileSync(source, 'utf8')
const anchor = 'one, wait := 1, 15000'
if (code.split(anchor).length !== 2) throw Error('Review concurrency limit mutation')
writeFileSync(work + '/extra.go', code.replace(anchor, 'one, wait := 2, 15000'))
writeFileSync(work + '/overlay.json', JSON.stringify({Replace:{[source]:work + '/extra.go'}}))
JS
  log="$work/extra.log"
  if nice -n 15 go test -mod=vendor -p=1 -parallel=1 -count=1 -timeout=180s -v \
      -overlay="$work/overlay.json" -run "^$target$" . >"$log" 2>&1; then
    echo "Missed extra concurrency slot" >&2
    exit 1
  fi
  grep -F 'local forwarded before queue release' "$log"
  grep -F 'no queue' "$log"
  grep -q '^        result: PASS {' "$log"
fi
