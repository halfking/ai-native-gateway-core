#!/bin/bash
# Run at repository root. Write only into a fresh, caller-supplied directory.
set -euo pipefail
out=${1:?absolute path for a new temporary build}
[[ "$out" == /* ]]
mkdir "$out"
cp -R web/{src,public,content,index.html,vite.config.ts,tsconfig*.json,package.json} "$out/"
ln -s "${WEB_MODULES:-$PWD/web/node_modules}" "$out/node_modules"
cd "$out"

# Read the same singleton as the view. No second SSE connection or state injection.
cat >>src/main.ts <<'TS'

import { getRequestActions, initialDataReceivedRef, requestsRef } from './composables/liveStreamStore'
Object.assign(window, { liveProbe: (id: string) => ({
  ready: initialDataReceivedRef.value,
  actions: getRequestActions(id),
  request: requestsRef.value.find(r => r.request_id === id),
}) })
TS

# Observe the actual journey before reconciliation and on the WebGL draw path.
node --input-type=module <<'JS'
import { readFileSync, writeFileSync } from 'node:fs'
const file = 'src/lib/threeFlow.ts'
let code = readFileSync(file, 'utf8')
function observe(anchor, observer) {
  if (code.split(anchor).length !== 2) throw Error('Review playback probe: ' + anchor)
  code = code.replace(anchor, observer + '\n    ' + anchor)
}
observe('journeys.forEach((source, i) => queueFlight', `
    if (replay) for (const j of journeys) {
      window.dispatchEvent(new CustomEvent('live-play', {detail:[j.id, j.trace?.localBypass, j.trace?.steps.map(s => s.action)]}))
    }`)
observe('if (tracked) cue =', `
      if (pinned) {
        window.dispatchEvent(new CustomEvent('live-draw', {detail:[journey.id, journey.trace?.localBypass, sample.id, sample.returning, journey.edges]}))
      }`)
writeFileSync(file, code)
JS
RAYON_NUM_THREADS=1 UV_THREADPOOL_SIZE=1 nice -n 15 node node_modules/vite/bin/vite.js build --minify false
