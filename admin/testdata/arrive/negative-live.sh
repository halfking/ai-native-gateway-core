#!/bin/bash
# Use only temporary copies of the unminified build. A generic failure is not proof.
set -euo pipefail
: "${LIVE_DIST:?build-live.sh output dist required}"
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
      -test.timeout=120s -test.run '^TestLivePageReplay$' >"$log" 2>&1; then
    echo "Missed mutation: $name" >&2
    exit 1
  fi
  grep -F 'result: FAIL ["Error: ' "$log" | grep -E "$expected" | cut -c1-150
  grep -q '^--- FAIL: TestLivePageReplay' "$log"
}

control store index '(store|station) req-b' 'function recordAction(action) {' \
  'function recordAction(action) { if (action.request_id === "req-b") action.local_inference = "true";'
control selection LiveTopologyView 'station req-b' 'return props.trace ?? (tracking.value ?' \
  'return props.trace ? props.lookupTrace("req-a") : (tracking.value ?'
control replay LiveTopologyView 'play trace req-b' 'isProbe: !!req.is_probe, trace: selectedTrace.value' \
  'isProbe: !!req.is_probe, trace: lookupTrace("req-a")'
control draw threeFlow 'draw trace req-' 'if (pinned && !tracked) continue;' '/* allow stale flights */'
