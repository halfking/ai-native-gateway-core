#!/usr/bin/env node
// symbol-anchor-recall-probe.mjs —— 行号锚 → 符号锚的**召回自证**探针
//
// ★★ **★ 本探针与它产出的报告已被上游 L206（3055804613）取代 ★★**
//   ★ 上游已把「行号锚」根治为「**复合锚**」（★ 主锚＝符号、★ 行号降级为提示 ★），
//     ★ 并把旧 56 条账本整体作废 ⇒ ⇒ ★ ⇒ **本探针的四档锚量表不再代表现行口径**。
//   ★ ⇒ ★ 现状口径请看：`internal/lineanchorguard/`（Go 侧门 ＋ drift_ledger.tsv）
//     ★ 与 `web-mobile/src/api/goLineRef.spec.ts`（TS 侧门）。
//   ★ ⇒ ★ **本文件按「保留不删、只标过时」处置**（★ 2026-12-01 L207 轮 ★）；
//     ★ 重跑它得到的仍是**旧口径**的对照读数，★ 引用时必须带口径标注。
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ 本探针回答的唯一问题（owner 决策项「是否根治行号锚反复到期」的前置）：
//
//   **若把 web-mobile 注释与判据里的「file.go:行号」换成符号锚，
//     判据还能不能覆盖到与今天等价的那些引用？**
//
// ★ 为什么要做（债的成因，不是猜测）：
//   L175 审计轮（AGENTS.md §⑤①）已判定：把行号「订正到现行行号」只是
//   **把债期从『上一次上游改动』推到『下一次上游改动』**。本轮实测坐实：
//   · 被引用最多的两个 Go 文件＝admin/handler.go（28 条登记引用）与
//     cmd/gateway/main.go（7 条）——近 30 天分别被改 **34 次 / 104 次**；
//   · 一次纯位移（在两文件中部各插 15 行）就能让行号锚判据**红 10 条**。
//
// ★ 方法（不靠猜，靠四档锚形态的**对照实验**）：
//   每档锚都在同一批「今天判据自己算出的可判定引用」上跑：
//     ① 行号锚（现状）      ：file.go:行号  → 区间内是否含 token
//     ② 内容锚              ：file.go + 被引行文本全文唯一
//     ③ 语义锚              ：file.go + 语义行文本全文唯一
//     ④ 复合锚 v2           ：file.go + **函数名** + token + 行文本唯一
//   变异＝**纯位移**（在 admin/handler.go 与 cmd/gateway/main.go 中部各插 15 行
//   注释行，语义零变化）⇒ 比较各档「变红条数」。变红越少＝越抗位移。
//
// ★ 实测结论（origin/main 尖端 ab8809aab，可判定引用 141 条）：
//     行号锚：基线绿 85 → 变红 **10** 条
//     复合锚 v2：基线绿 53 → 变红 **0** 条
//   ⇒ **符号锚能把「上游一改就红」变成「上游一改不红」**。
//   ⇒ 但覆盖率是 53/141（不是 141/141）：巨型函数（RegisterRoutes / main）
//     内部 token 重复 ⇒ 复合锚只能唯一定位一部分。
//   ⇒ 结论：**符号锚可作主锚，但需与行号锚并存**（行号锚降级为
//     「提示性定位」，不再作判红依据）—— 实施属 owner 决策后的独立一轮。
//
// ★ 诚实边界：
//   - 本探针**不改任何产品文件、不改判据语义**，只产出决策所需的事实读数。
//   - 「某档锚不红」≠「该档锚已可用」：它只说明**抗位移性**更强，
//     唯一性/语义保真仍需在实施轮逐条复核。
//   - 变异只覆盖「纯位移」这一种漂移形态；改名/重构/删除不在本轮覆盖面内。
//   - 用法：`node scripts/audit/symbol-anchor-recall-probe.mjs`（在仓库根或
//     scripts/audit/ 下皆可；输出 JSON 报告到同目录）。

import { readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join, relative, sep, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
const ROOT = join(HERE, '..', '..')
const WEB = join(ROOT, 'web-mobile', 'src')

// ── 与判据（web-mobile/src/api/goLineRef.spec.ts）同形的扫描规则 ──────────
// ★ 与判据同形是纪律：测「另一个口径」等于没测。
const REF = /((?:[A-Za-z0-9_]+\/)*[A-Za-z0-9_]+\.go):(\d+)(?:-(\d+))?/g
const TOKEN = /(\/api\/[A-Za-z0-9_/{}.:-]+)|(`[a-z][A-Za-z0-9_]{3,}`)/g

function collectGoFiles(dir, acc = []) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name)
    if (e.isDirectory()) {
      if (e.name === 'node_modules' || e.name === '.git' || e.name === 'dist') continue
      collectGoFiles(p, acc)
    } else if (e.isFile() && e.name.endsWith('.go')) {
      acc.push(relative(ROOT, p).split(sep).join('/'))
    }
  }
  return acc
}

const GO_FILES = new Set(collectGoFiles(ROOT))
const cache = new Map()
const goText = (rel) => {
  if (!cache.has(rel)) cache.set(rel, readFileSync(join(ROOT, rel), 'utf8'))
  return cache.get(rel)
}

const FUNC = /^func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)\s*\(/
function funcIndex(rel) {
  const lines = goText(rel).split('\n')
  const fns = []
  lines.forEach((l, i) => { const m = l.match(FUNC); if (m) fns.push({ name: m[1], start: i + 1 }) })
  for (let i = 0; i < fns.length; i++) fns[i].end = i + 1 < fns.length ? fns[i + 1].start - 1 : lines.length
  return fns
}

function wideFiles() {
  const out = []
  const walk = (d) => {
    for (const e of readdirSync(d, { withFileTypes: true })) {
      const p = join(d, e.name)
      if (e.isDirectory()) walk(p)
      else if (e.isFile() && (p.endsWith('.ts') || p.endsWith('.vue'))) {
        if (p.endsWith('goLineRef.spec.ts')) continue // 判据自身不自食其尾
        out.push(p)
      }
    }
  }
  walk(WEB)
  return out.sort()
}

const norm = (s) => s.replace(/\s+/g, ' ').trim()

// 登记项 note 里的「现行 :NNNN」＝已人工订正过的真值行 ⇒ 迁移后应锚在这一行。
const specPath = join(WEB, 'api', 'goLineRef.spec.ts')
const noteTruth = new Map()
if (readFileSync(specPath, 'utf8').includes('KNOWN_FALSE_POSITIVE')) {
  const specTxt = readFileSync(specPath, 'utf8')
  for (const m of specTxt.matchAll(/key:\s*'([^']+)'\s*,\s*note:\s*'([^']*)'/g)) {
    const n = [...m[2].matchAll(/现行[^:：]*[:：]\s*(\d+)/g)].map((x) => Number(x[1]))
    if (n.length) noteTruth.set(m[1], n[0])
  }
}

const refs = []
for (const p of wideFiles()) {
  const rel = relative(WEB, p).split(sep).join('/')
  readFileSync(p, 'utf8').split('\n').forEach((line, i) => {
    for (const m of line.matchAll(REF)) {
      const tokens = [...line.matchAll(TOKEN)].map((t) => (t[1] ?? t[2] ?? '').replace(/`/g, ''))
      refs.push({
        file: rel, line: i + 1, raw: m[0], goFile: m[1] ?? '',
        from: Number(m[2]), to: m[3] ? Number(m[3]) : Number(m[2]), tokens,
        key: `${rel}:${i + 1} ${m[0]}`,
      })
    }
  })
}

const det = refs.filter((r) => {
  if (!GO_FILES.has(r.goFile)) return false
  const s = goText(r.goFile).split('\n')
  if (r.from < 1 || r.from > s.length || r.to < r.from) return false
  return r.tokens.length > 0
})

// ── 四档锚形态 ────────────────────────────────────────────────────────────
function anchorLineNumber(r) {          // ① 行号锚（现状）
  const lines = goText(r.goFile).split('\n')
  const seg = lines.slice(r.from - 1, r.to).join('\n')
  return r.tokens.some((t) => seg.includes(t))
}
function contentAnchor(r) {             // ② 内容锚：被引行文本全文唯一
  const lines = goText(r.goFile).split('\n')
  const truth = noteTruth.get(r.key)
  const idx = truth != null ? truth - 1 : r.from - 1
  const t = norm(lines[idx] ?? '')
  return lines.filter((l) => norm(l) === t).length === 1
}
function semanticAnchor(r) {            // ③ 语义锚：非平凡且含 token 的行文本唯一
  const lines = goText(r.goFile).split('\n')
  const truth = noteTruth.get(r.key)
  const cands = []
  if (truth != null && truth >= 1 && truth <= lines.length) cands.push(truth - 1)
  for (let i = r.from - 1; i < r.to; i++) cands.push(i)
  for (const i of cands) {
    const t = norm(lines[i] ?? '')
    if (t.length < 12) continue
    if (/^[\s{}()[\];,]*$/.test(t)) continue
    if (lines.filter((l) => norm(l) === t).length === 1) return true
  }
  return false
}
function compositeAnchor(r) {           // ④ 复合锚 v2：函数名 + token + 行文本唯一
  const lines = goText(r.goFile).split('\n')
  const fns = funcIndex(r.goFile)
  const truth = noteTruth.get(r.key)
  const owner =
    fns.find((f) => truth != null && truth >= f.start && truth <= f.end) ??
    fns.find((f) => r.from >= f.start && r.from <= f.end)
  if (!owner) return false
  const body = lines.slice(owner.start - 1, owner.end)
  const inOwner = r.tokens.filter((t) => body.some((l) => l.includes(t)))
  const probe = inOwner.length ? inOwner : r.tokens
  for (const t of probe) {
    const hits = body.filter((l) => l.includes(t))
    if (hits.length === 0) continue
    if (new Set(hits.map((l) => norm(l))).size === 1) return true
  }
  return false
}

function measure() {
  const stat = { line: 0, content: 0, semantic: 0, composite: 0 }
  const detail = []
  for (const r of det) {
    const a = { line: anchorLineNumber(r), content: contentAnchor(r), semantic: semanticAnchor(r), composite: compositeAnchor(r) }
    for (const k of Object.keys(stat)) if (a[k]) stat[k]++
    detail.push({ key: r.key, goFile: r.goFile, ...a })
  }
  return { det: det.length, stat, detail }
}

// ── 纯位移变异（语义零变化）────────────────────────────────────────────────
const TARGETS = ['admin/handler.go', 'cmd/gateway/main.go']
const INSERTED = 15
const before = new Map()
for (const t of TARGETS) before.set(t, readFileSync(join(ROOT, t), 'utf8'))
for (const t of TARGETS) {
  const lines = before.get(t).split('\n')
  const at = Math.floor(lines.length / 2)
  lines.splice(at, 0, ...Array(INSERTED).fill('// drift-probe inserted line'))
  writeFileSync(join(ROOT, t), lines.join('\n'))
}
cache.clear()
const after = measure()
// ★ 还原（不留痕）
for (const [t, src] of before) writeFileSync(join(ROOT, t), src)
cache.clear()
const restored = measure()

const base = measure()
const report = {
  generatedAt: new Date().toISOString(),
  root: ROOT,
  determinable: base.det,
  baseline: base.stat,
  afterDrift: after.stat,
  driftRed: Object.fromEntries(
    Object.keys(base.stat).map((k) => [k, base.stat[k] - after.stat[k]]),
  ),
  restored: restored.stat,
  restoreIdentical:
    JSON.stringify(restored.stat) === JSON.stringify(base.stat),
  byGoFile: Object.entries(
    base.detail.reduce((acc, d) => {
      acc[d.goFile] = acc[d.goFile] ?? { total: 0, composite: 0 }
      acc[d.goFile].total++
      if (d.composite) acc[d.goFile].composite++
      return acc
    }, {}),
  )
    .sort((a, b) => b[1].total - a[1].total)
    .slice(0, 15)
    .map(([file, v]) => ({ file, ...v })),
  detail: base.detail,
}
writeFileSync(join(HERE, 'symbol-anchor-recall-report.json'), JSON.stringify(report, null, 2))

console.log('=== 符号锚召回自证（纯位移对照实验）===')
console.log(`可判定引用总数 : ${base.det}`)
console.log(`位移 ${INSERTED} 行 × ${TARGETS.length} 个高频文件`)
console.log('\n锚形态          基线绿   位移后绿   位移变红')
for (const [k, label] of [['line', '① 行号锚（现状）'], ['content', '② 内容锚'], ['semantic', '③ 语义锚'], ['composite', '④ 复合锚 v2']]) {
  console.log(
    `${label.padEnd(18)} ${String(base.stat[k]).padStart(4)}   ${String(after.stat[k]).padStart(6)}   ${String(base.stat[k] - after.stat[k]).padStart(6)}`,
  )
}
console.log(`\n还原复核逐字一致 : ${report.restoreIdentical}`)
console.log('\n复合锚覆盖率（按 Go 文件 top 15）：')
for (const f of report.byGoFile) {
  console.log(`  ${String(f.total).padStart(3)} 条  ${f.file}  (复合锚可唯一定位 ${f.composite})`)
}
console.log(`\n报告写入: ${join(HERE, 'symbol-anchor-recall-report.json')}`)
