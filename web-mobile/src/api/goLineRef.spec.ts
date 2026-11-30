import { describe, it, expect } from 'vitest'
import { readFileSync, existsSync, readdirSync } from 'node:fs'
import { join, relative, sep } from 'node:path'

/**
 * 前端注释里「Go 行号引用」的门 —— ★★ **复合锚口径**（★ 2026-11-30 双周审计轮立项）。
 *
 * ★★★★★★ 本仓的权限决策大量压在**注释里的 Go 行号引用**上 ——
 *   例如「服务端是真门」整条依据是 `admin/handler.go:936-937` 挂
 *   `h.superAdmin(...)` 与 `admin/auth.go:383-384` 逐字比 `claims.Role`。
 *   ★ 行号一旦漂移，★ 注释就从「证据」退化成「装饰」★ ⇒ ★ 而**漂移本身不会让任何测试变红**。
 *
 * ★★★★★★ **口径变更（★ 本轮的核心，★ 沿 L178 取证结论「复合锚为主锚」落地）★★
 *
 *   ★ **旧口径**：★ 判据是「**token 必须落在被引行区间内**」⇒ ★ ⇒ 每次上游合并推大 Go 文件，
 *     ★ 那批引用**整体漂移** ⇒ ★ ⇒ 只能**人工逐条订正并重新登记**（★ 旧账本一度 **56 条**）
 *     ★ ⇒ ★★ 而合并天天在上游发生 ⇒ ★★ 这笔债永远还不完 ★★。
 *   ★ **新口径（复合锚）**：★
 *     · **主锚 ＝ （Go 文件，符号）**：★ 符号取自引用**同一行**的候选 token
 *       （★ 端点字面量 `/api/...`、★ 反引号标识符、★ 点分标识符（★ 取最后一段）），
 *       且必须**在 Go 树里真实存在**（★ ⇒ 前端概念如 `requiresRole` 天然出局 ⇒ ★ 不会被误判）。
 *     · **行号 ＝ 提示级**：★ 符号在被引文件里存在 ⇒ **引用有效**（★ 行号漂了不算错）；
 *       ★ 符号不在被引文件里 ⇒ **漂移（真错）** ⇒ ★ ⇒ 红。
 *   ★★ ⇒ ★★ **合并推大 Go 文件不再产生红灯** ⇒ ★★ 人工逐行订正的债**从根上消失** ★★
 *     （★ 旧账本 56 条行号漂移登记 ⇒ 本门口径下 **0 条** ⇒ ★ 账本文件
 *     ★ `internal/lineanchorguard/drift_ledger.tsv` 现在是**空的**）。
 *
 * ★★★★ **旧账本 56 条为什么能整体作废（★ 逐条定性，★ 不是「删了拉倒」）★★：
 *   · 旧账本里的绝大多数条目是「**token 在文件里、但不在被引行区间**」⇒ ★★ 那正是
 *     ★★ **行号漂移** ⇒ ★★ 在新口径下它们**全部有效** ⇒ ★★ 不再是债 ★★。
 *   · 剩下「token 在文件里根本不存在」的少数几条，★ 本轮**逐条核对了 Go 侧事实**：
 *     ★ 多数是「**同一行有多条引用、锚点归属错了**」（★ 如 `journal_consumer.go:99` 的 token
 *     ★ 其实配的是同行的另一条）⇒ ★★ 本轮**把那些注释改写成可机器核验的写法** ★★
 *     ⇒ ★★ 于是连最后 6 条真错也清零 ⇒ ★★ **账本可以整个空掉** ★★。
 *
 * ★★★★ **两侧同源 ★★：★ 本门与 Go 侧那道门（★ `internal/lineanchorguard`
 *   ★ 登记进 `GUARD_PACKAGES` ⇒ 进 `guards-fast` ⇒ **进 codeup 载体**）**读同一份漂移账本**
 *   （★ `internal/lineanchorguard/drift_ledger.tsv`）⇒ ⇒ 两套判据一旦分叉，
 *   ★ **账本就会立刻在两侧打脸**（★ 一侧看到未登记的漂移、★ 另一侧看到登记项已失效）。
 *   ★★ ⇒ 顺带解决了一件旧账本解决不了的事：★ **旧门在 CI 上是零覆盖**
 *   （★ 本仓远端是 codeup ⇒ ★ 载体里**没有 node** ⇒ ★ ⇒ vitest 门在 CI 上一次都没跑过
 *   ⇒ ⇒ 「门是绿的」在 CI 上是空转）★★。
 *
 * ★★★ **诚实边界 ★★★：
 *   · ① 只扫 `web-mobile/src/**`（★ 注释载体）⇒ AGENTS.md / LESSONS.md / docs/ 不在视野内
 *     （★ 实测 `docs/` 有 **2.1 万处**行号引用，★ 但那是**历史审计快照**，★ 它们的行号
 *     ★ **本来就该**停在当时 ⇒ ★ 用现行代码去判它们是**错的口径**）。
 *   · ② 判「符号还在不在」⇒ ★ 判不了「符号还在但**语义已变**」（★ 那要逐条人工核对）。
 *   · ③ 「同行无 Go 符号」的引用**不判** ⇒ ★★ **不判 ≠ 对** ★★（★ 分母写在读数里）。
 */

// ── 仓内事实 ────────────────────────────────────────────────────────────────

const ROOT = process.cwd().replace(new RegExp(`${sep}web-mobile$`), '')
const WEB = join(process.cwd(), 'src')

/** ★ 与 Go 侧 `SkipDirs` **逐项一致**（★ vendor 必须跳过：★ 第三方符号是噪声）。 */
const SKIP_DIRS = new Set([
  'node_modules', 'dist', '.git', 'vendor', '.build-local', 'data', 'handoff', 'coverage', '.output',
])

/** ★ 与 Go 侧 `stopTokens` **逐项一致**（★ 文件名后缀与常见噪声，★ 不是锚点）。 */
const STOP_TOKENS = new Set([
  'go', 'ts', 'vue', 'js', 'json', 'sql', 'md', 'www', 'com', 'org',
])

/** ★ **共享漂移账本**（★ Go 侧与 TS 侧读**同一份**）。 */
export const LEDGER_REL = 'internal/lineanchorguard/drift_ledger.tsv'

/** ★ 判据自身（★ 相对 `web-mobile/src`）★ ⇒ 排除在扫描面外（★ 与 Go 侧 `SelfExcludeRel` 同源）。 */
const SELF_EXCLUDE_REL = 'api/goLineRef.spec.ts'

function collectGoFiles(dir: string, acc: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isSymbolicLink()) continue
    const p = join(dir, e.name)
    if (e.isDirectory()) {
      if (SKIP_DIRS.has(e.name)) continue
      collectGoFiles(p, acc)
    } else if (e.isFile() && e.name.endsWith('.go')) {
      acc.push(relative(ROOT, p).split(sep).join('/'))
    }
  }
  return acc
}

const GO_FILES = collectGoFiles(ROOT).sort()

const goLineCache = new Map<string, string[]>()
function goLines(rel: string): string[] {
  let v = goLineCache.get(rel)
  if (v === undefined) {
    v = readFileSync(join(ROOT, rel), 'utf8').split('\n')
    goLineCache.set(rel, v)
  }
  return v
}

function byBase(base: string): string[] {
  return GO_FILES.filter((f) => f.slice(f.lastIndexOf('/') + 1) === base)
}

/** ★ 路径后缀索引（★ 与 Go 侧 `bySuffix` 同构）。 */
const BY_SUFFIX = new Map<string, string[]>()
for (const rel of GO_FILES) {
  const parts = rel.split('/')
  for (let k = 1; k < parts.length; k++) {
    const key = parts.slice(k).join('/')
    const list = BY_SUFFIX.get(key) ?? []
    list.push(rel)
    BY_SUFFIX.set(key, list)
  }
}

// ── token 抽取（★ 与 Go 侧逐条同源）────────────────────────────────────────

const REF = /((?:[A-Za-z0-9_]+\/)*[A-Za-z0-9_]+\.go):(\d+)(?:-(\d+))?/g
const ENDPOINT = /\/api\/[A-Za-z0-9_/{}.:-]+/g
const TICKED = /`([A-Za-z_][A-Za-z0-9_.]*)`/g
const DOTTED = /\b([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+)\b/g

export type TokenKind = 'endpoint' | 'ident'
export interface Token { kind: TokenKind; value: string }
interface TokenPos extends Token { start: number; end: number }

function baseNameOf(cited: string): string {
  const base = cited.slice(cited.lastIndexOf('/') + 1)
  return base.endsWith('.go') ? base.slice(0, -3) : base
}

/**
 * ★ 抽取一行的候选锚点符号（★ 带字符位置，★ 供「锚点归属」用）。
 *
 * ★★ **三条排除规则（★ 与 Go 侧逐条同源）★★：
 *   ① 同一行上**所有被引文件的 basename**（★ 那是「路径」不是「符号」）。
 *   ② 长度 < 4 的短 token（★ `go` / `ts` / `id` 之类）。
 *   ③ 文件名后缀类噪声（★ `stopTokens`）。
 */
export function extractTokensPos(line: string, excluded: Set<string>): TokenPos[] {
  const out: TokenPos[] = []
  const seen = new Set<string>()
  const add = (kind: TokenKind, v: string, start: number, end: number) => {
    if (!v || excluded.has(v) || seen.has(v)) return
    if (v.length < 4 || STOP_TOKENS.has(v)) return
    seen.add(v)
    out.push({ kind, value: v, start, end })
  }
  for (const m of line.matchAll(ENDPOINT)) add('endpoint', m[0], m.index, m.index + m[0].length)
  for (const m of line.matchAll(TICKED)) {
    const raw = m[1]!
    const v = raw.slice(raw.lastIndexOf('.') + 1)
    add('ident', v, m.index, m.index + m[0].length)
  }
  for (const m of line.matchAll(DOTTED)) {
    const raw = m[1]!
    const v = raw.slice(raw.lastIndexOf('.') + 1)
    add('ident', v, m.index, m.index + m[0].length)
  }
  return out
}

export interface Ref {
  file: string
  line: number
  raw: string
  goFile: string
  from: number
  to: number
  tokens: Token[]
}

function spanDistance(aStart: number, aEnd: number, bStart: number, bEnd: number): number {
  if (aStart <= bEnd && bStart <= aEnd) return 0
  if (aEnd < bStart) return bStart - aEnd
  return aStart - bEnd
}

/**
 * ★ 抽出一段文本里的全部行号锚引用（★ 纯函数，★ 不碰文件系统）。
 *
 * ★★ **锚点归属**：★ 同一行里常有**多条引用**，★ 而锚点属于哪一条不能靠「同在��行」定：
 *   ★ 实测原句 `A. GET /api/routing/overview（admin 档，handler.go:930 → routing.go:2075）`
 *   ★ ⇒ ★★ 端点字面量说的是**整条链路**，★ 不是 `routing.go:2075` 的锚点
 *   ★ ⇒ ★★ 若按「同行即归属」⇒ ★★ 正确引用被误判成真错 ⇒ ★★ **假红**。
 *   ★ ⇒ 所以：**锚点归属于同一行里「字符距离最近」的那条引用** ★。
 */
export function scanRefs(text: string, fileLabel: string): Ref[] {
  const out: Ref[] = []
  text.split('\n').forEach((line, i) => {
    const bases = new Set<string>()
    for (const m of line.matchAll(REF)) bases.add(baseNameOf(m[1]!))
    const positions: { ref: Ref; start: number; end: number }[] = []
    for (const m of line.matchAll(REF)) {
      const from = Number(m[2])
      const to = m[3] ? Number(m[3]) : from
      positions.push({
        ref: {
          file: fileLabel,
          line: i + 1,
          raw: m[0],
          goFile: m[1]!,
          from,
          to,
          tokens: [],
        },
        start: m.index,
        end: m.index + m[0].length,
      })
    }
    for (const tp of extractTokensPos(line, bases)) {
      let best = -1
      let bestDist = Number.MAX_SAFE_INTEGER
      positions.forEach((rp, idx) => {
        const d = spanDistance(tp.start, tp.end, rp.start, rp.end)
        if (d < bestDist) {
          best = idx
          bestDist = d
        }
      })
      if (best >= 0) {
        positions[best]!.ref.tokens.push({ kind: tp.kind, value: tp.value })
      }
    }
    for (const rp of positions) out.push(rp.ref)
  })
  return out
}

// ── Go 符号全集（★ 只收**代码里的真实标识符**）────────────────────────────

const goIdent = /[A-Za-z_][A-Za-z0-9_]*/g

/** ★ 粗滤注释与字符串字面量（★ 与 Go 侧 `stripGoNoise` 逐条同源）。 */
export function stripGoNoise(line: string): string {
  let s = line
  const i = s.indexOf('//')
  if (i >= 0) s = s.slice(0, i)
  const j = s.indexOf('/*')
  if (j >= 0) s = s.slice(0, j)
  let out = ''
  let inStr = false
  for (const ch of s) {
    if (ch === '"') {
      inStr = !inStr
      out += ' '
      continue
    }
    out += inStr ? ' ' : ch
  }
  return out
}

const GO_SYMBOLS = new Set<string>()
const GO_ENDPOINTS = new Set<string>()

function markFile(rel: string) {
  for (const line of goLines(rel)) {
    for (const w of stripGoNoise(line).match(goIdent) ?? []) GO_SYMBOLS.add(w.toLowerCase())
  }
  for (const m of goLines(rel).join('\n').matchAll(ENDPOINT)) GO_ENDPOINTS.add(m[0])
}

function isGoSymbol(t: Token): boolean {
  if (t.kind === 'endpoint') return true
  return GO_SYMBOLS.has(t.value.toLowerCase())
}

/**
 * ★ 标识符按**子串**判定（★ 而不是标识符集合）：★ 前端注释里的锚点有时指的是
 * ★ **字符串字面量里的键**（★ 如 `models` / `tenants` 这类 JSON 键在 Go 里是 `"models"`
 * ★ ⇒ ★ 它**不是标识符** ⇒ ★ 若按标识符集合判 ⇒ ★ ⇒ 正确引用被判成漂移 ⇒ ★ ⇒ 假红）。
 */
function hasSymbol(rel: string, t: Token): boolean {
  const text = goLines(rel).join('\n')
  if (!text) return false
  if (t.kind === 'endpoint') return text.includes(t.value)
  return text.toLowerCase().includes(t.value.toLowerCase())
}

// ── 解析与判定（★ 与 Go 侧逐条同源）───────────────────────────────────────

export type Bucket =
  | '精确命中'
  | '行号漂移(提示级)'
  | '漂移(符号不在被引文件)'
  | '无复合锚'
  // ★★ **新桶（★ 与 Go 侧 `BucketAnchorlessVoid` 逐字同源 ★）** ★★
  //   ★ ＝ **无符号锚** ＋ **被引区间已无活代码**（★ 真债形态 ★）
  //   ★ ⇒ ★ 「不判」从此**不是同质的黑箱**：★ 「缺符号锚（★ 补个锚就能判定 ★）」
  //     与「引用所指已不在原地（★ 真债 ★）」**分得开** ★
  | '无锚·区间已失效'
  | '路径不可解析'
  | '行号越界/反向'

export interface Finding {
  ref: Ref
  bucket: Bucket
  target: string
  reason: string
  anchor: string
}

function anchorsOf(ref: Ref): Token[] {
  return ref.tokens.filter(isGoSymbol)
}

function disambiguate(ref: Ref, cands: string[], why: string): { target: string; reason: string } {
  const anchors = anchorsOf(ref)
  if (anchors.length === 0) return { target: '', reason: why + '·无锚点' }
  let best = ''
  let bestScore = -1
  let tie = false
  for (const c of cands) {
    markFile(c)
    let score = 0
    for (const t of anchors) if (hasSymbol(c, t)) score++
    if (score > bestScore) {
      best = c
      bestScore = score
      tie = false
    } else if (score === bestScore && score > 0) {
      tie = true
    }
  }
  if (bestScore > 0 && !tie) return { target: best, reason: why + '·锚点消歧' }
  if (bestScore === 0) return { target: '', reason: why + '·锚点全不命中' }
  return { target: '', reason: why + '·锚点命中多个' }
}

function resolve(ref: Ref): { target: string; reason: string } {
  const norm = ref.goFile.replace(/^\.\//, '')
  if (GO_FILES.includes(norm)) return { target: norm, reason: '精确路径' }
  const parts = norm.split('/')
  for (let start = 1; start < parts.length; start++) {
    const suf = parts.slice(start).join('/')
    const hits = BY_SUFFIX.get(suf) ?? []
    if (hits.length === 1) return { target: hits[0]!, reason: '唯一后缀' }
    if (hits.length > 1) return disambiguate(ref, hits, '后缀多候选')
  }
  const cands = byBase(norm.slice(norm.lastIndexOf('/') + 1))
  if (cands.length === 1) return { target: cands[0]!, reason: '唯一 basename' }
  if (cands.length > 1) return disambiguate(ref, cands, 'basename 多候选')
  return { target: '', reason: '无此文件' }
}

/**
 * ★ `hasLiveCode` 判断一个行区间里**是否还有活代码**（★ 非空、非纯注释、非纯字符串 ★）。
 *
 * ★★ **这是「无锚引用」唯一的剩余证据形态 ★★：
 *
 *	★ 一条引用若**没有符号锚**（★ 同行没写 Go 符号 ★）⇒ ★ 它的**行号**就是全部证据 ★
 *	  ⇒ ★ 那就必须问一句「**这段区间里还有代码吗**」★
 *	  ⇒ ★★ 若**没有**（★ 只剩注释/空行 ★）⇒ ★★ 引用**彻底失去所指** ⇒ ★★ **真债** ★★
 *	  ⇒ ★ 若**有** ⇒ ★ 引用**仍指得到东西** ⇒ ★ 只是**缺符号锚** ⇒ ★ **补个锚就能判定** ★
 *
 * ★ 口径与 Go 侧 `hasLiveCode` **逐字同源**（★ 两侧都要用它 ⇒ ★ 读数才对得上 ★）。
 */
export function hasLiveCode(lines: string[], from: number, to: number): boolean {
  if (from < 1 || from > lines.length) return false
  if (to > lines.length) to = lines.length
  for (let i = from; i <= to; i++) {
    if (stripGoNoise(lines[i - 1]!).trim() !== '') return true
  }
  return false
}

export function judge(ref: Ref): Finding {
  const { target, reason } = resolve(ref)
  if (!target) return { ref, bucket: '路径不可解析', target: '', reason, anchor: '' }
  markFile(target)
  const anchors = anchorsOf(ref)
  const lines = goLines(target)
  // ★ 区间越界判定（★ 与 Go 侧**逐字同源**：★ 两边都只查 from/to 的**方向与下界** ★
  // ★ 而**不**查 `to` 的上界 ★ ⇒ ★ `to` 越界时由下面**钳位**处理 ★）。
  const rangeInvalid = ref.from < 1 || ref.from > lines.length || ref.to < ref.from
  if (anchors.length === 0) {
    // ★★ **无符号锚 ⇒ 行号是这条引用的「唯一证据」** ★★
    // ★ ⇒ ★ 所以这时**必须**查「被引区间里是否还有活代码」（★ 否则「代码没了」这件事没人看见 ★★）
    if (rangeInvalid) {
      return {
        ref, bucket: '行号越界/反向', target,
        reason: `行区间 ${ref.from}-${ref.to} 越界（目标文件 ${lines.length} 行）`, anchor: '',
      }
    }
    if (!hasLiveCode(lines, ref.from, ref.to)) {
      return {
        ref, bucket: '无锚·区间已失效', target,
        reason: '无符号锚 ＋ 被引区间已无活代码（★ 引用所指已不在原地 ⇒ 真债形态 ★）', anchor: '',
      }
    }
    return {
      ref, bucket: '无复合锚', target,
      reason: '同行无 Go 符号级锚点（★ 被引区间仍有活代码 ⇒ 补个锚即可判定 ★）', anchor: '',
    }
  }
  if (rangeInvalid) {
    return {
      ref, bucket: '行号越界/反向', target,
      reason: `行区间 ${ref.from}-${ref.to} 越界（目标文件 ${lines.length} 行）`, anchor: '',
    }
  }
  const seg = lines.slice(ref.from - 1, ref.to).join('\n')
  for (const t of anchors) {
    const hit = t.kind === 'endpoint'
      ? seg.includes(t.value)
      : seg.toLowerCase().includes(t.value.toLowerCase())
    if (hit) {
      return { ref, bucket: '精确命中', target, reason: '锚点落在被引区间', anchor: t.value }
    }
  }
  for (const t of anchors) {
    if (t.kind === 'endpoint') {
      // ★ 端点字面量按**全局存在性**判定：★ 它命名的是**路由**，★ 不是「文件内的位置」
      // ★ ⇒ ★ 只要它在 Go 树里真实存在 ⇒ ★ 引用有效。
      // ★ ★ 依据（★ 本轮实测）：★ `GET /api/routing/model-tree（admin 档，routing.go:2249）`
      // ★ ★ 这类写法里端点描述的是**整条链路**，★ 若按「端点必须在被引文件里」判 ⇒ ★ ⇒ 假红。
      if (GO_ENDPOINTS.has(t.value)) {
        return {
          ref, bucket: '行号漂移(提示级)', target, anchor: t.value,
          reason: '端点字面量在 Go 树里存在（端点命名路由，★ 不按文件定位判定）',
        }
      }
      continue
    }
    if (hasSymbol(target, t)) {
      return {
        ref, bucket: '行号漂移(提示级)', target, anchor: t.value,
        reason: '符号仍在被引文件内、但不在被引行区间（行号提示级）',
      }
    }
  }
  return {
    ref, bucket: '漂移(符号不在被引文件)', target,
    reason: '锚点符号在被引文件内不存在（真错）', anchor: '',
  }
}

// ── 扫描面 ──────────────────────────────────────────────────────────────────

function frontendFiles(): string[] {
  const out: string[] = []
  const walk = (d: string) => {
    for (const e of readdirSync(d, { withFileTypes: true })) {
      if (e.isSymbolicLink()) continue
      const p = join(d, e.name)
      if (e.isDirectory()) {
        if (SKIP_DIRS.has(e.name)) continue
        walk(p)
      } else if (e.isFile() && (e.name.endsWith('.ts') || e.name.endsWith('.vue'))) {
        // ★★ **判据自身不扫自己** ★★（★ 它写着合成负控样例 ⇒ ★ 那些行本身就是
        // ★ 「符号不在被引文件里」⇒ ★ ⇒ 门会把自己的负控样例当真错 ⇒ ★ ⇒ 门永远红）。
        // ★ ★ 与 Go 侧 `SelfExcludeRel` **逐条同源** ⇒ ★ ⇒ 两侧扫描面一致。
        // ★ ★ 按**相对路径**排除（★ 而不是 `__filename`）：★ ESM 下 `__filename` 不保证存在
        // ★ ⇒ ★ 拿它当排除依据会**时灵时不灵** ⇒ ★ ⇒ 那种门比没有门更坏。
        if (relative(WEB, p).split(sep).join('/') === SELF_EXCLUDE_REL) continue
        out.push(p)
      }
    }
  }
  walk(WEB)
  return out.sort()
}

/** ★ 候选文件 ＝ 精确命中 ＋ 后缀命中 ＋ basename 命中（★ 也就是**可能被引用到**的那些）。 */
function candidateFiles(refs: Ref[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  const add = (rel: string) => {
    if (!rel || seen.has(rel)) return
    seen.add(rel)
    out.push(rel)
  }
  for (const ref of refs) {
    const norm = ref.goFile.replace(/^\.\//, '')
    if (GO_FILES.includes(norm)) add(norm)
    const parts = norm.split('/')
    for (let start = 1; start < parts.length; start++) {
      const suf = parts.slice(start).join('/')
      for (const rel of BY_SUFFIX.get(suf) ?? []) add(rel)
    }
    for (const rel of byBase(norm.slice(norm.lastIndexOf('/') + 1))) add(rel)
  }
  return out.sort()
}

/**
 * ★ **扫描结果只算一次**（★ 缓存）：★ 一轮扫描要读 500+ 前端文件与数百个 Go 文件，
 *   ★ 在负载高的机器上**单次就要十几秒** ⇒ ★ ⇒ 每个用例各扫一次会**顶爆 vitest 默认的
 *   ★ 20s 超时** ⇒ ★ ⇒ **假红**（★ 那是「机器慢」，★ 不是「引用错了」）。
 *   ⇒ ★ 所以：★ **首次扫描给足预算**（★ 见各用例的 timeout 参数），★ 之后复用缓存。
 */
let cachedFindings: Finding[] | null = null
function allFindings(): Finding[] {
  if (cachedFindings === null) cachedFindings = scanAll()
  return cachedFindings
}

function scanAll(): Finding[] {
  const refs: Ref[] = []
  for (const f of frontendFiles()) {
    const rel = relative(WEB, f).split(sep).join('/')
    refs.push(...scanRefs(readFileSync(f, 'utf8'), rel))
  }
  for (const rel of candidateFiles(refs)) markFile(rel)
  return refs.map(judge)
}

// ── 共享漂移账本（★ 与 Go 侧读**同一份**）────────────────────────────────

export interface LedgerEntry { key: string; note: string }

export function loadLedger(): LedgerEntry[] {
  const p = join(ROOT, LEDGER_REL)
  if (!existsSync(p)) return []
  const out: LedgerEntry[] = []
  for (const raw of readFileSync(p, 'utf8').split('\n')) {
    const line = raw.replace(/\r$/, '')
    if (!line.trim() || line.trim().startsWith('#')) continue
    const parts = line.split('\t')
    const key = (parts[0] ?? '').trim()
    if (!key) continue
    out.push({ key, note: (parts[1] ?? '').trim() })
  }
  return out
}

const keyOf = (f: Finding) => `${f.ref.file}:${f.ref.line} ${f.ref.raw}`

// ── ① 读数：分母必须写在这里（★ 不许只报「红了几条」）──────────────────────

describe('① 复合锚读数', () => {
  it('①-1 扫描面与判定分布（★ 不判 ≠ 对：★ 分母写在这里）', () => {
    const findings = allFindings()
    const counts: Record<string, number> = {}
    for (const f of findings) counts[f.bucket] = (counts[f.bucket] ?? 0) + 1
    const judged = (counts['精确命中'] ?? 0) + (counts['行号漂移(提示级)'] ?? 0)
    // ★★ **不判面 ＝ 三个「不判」桶之和**（★ 与 Go 侧**逐字同源** ★★）
    //   ★ 「无复合锚」＝ 缺符号锚（★ 补个锚就能判定 ★）
    //   ★ 「无锚·区间已失效」＝ 引用所指已不在原地（★ 真债形态 ★）
    //   ★ 「路径不可解析」＝ 路径解不出唯一文件
    const unjudged =
      (counts['无复合锚'] ?? 0) +
      (counts['无锚·区间已失效'] ?? 0) +
      (counts['路径不可解析'] ?? 0)
    console.log(
      `[①-1] 引用 ${findings.length} 处 · 精确命中 ${counts['精确命中'] ?? 0} · ` +
      `行号漂移(提示级) ${counts['行号漂移(提示级)'] ?? 0} · ` +
      `真错 ${counts['漂移(符号不在被引文件)'] ?? 0} · ` +
      `无复合锚 ${counts['无复合锚'] ?? 0} · ` +
      `无锚·区间已失效 ${counts['无锚·区间已失效'] ?? 0} · ` +
      `路径不可解析 ${counts['路径不可解析'] ?? 0} · ` +
      `行号越界 ${counts['行号越界/反向'] ?? 0} · 可判定 ${judged} · 不判 ${unjudged}`,
    )
    expect(findings.length).toBeGreaterThan(1200)
    expect(judged).toBeGreaterThan(200)
    // ★★ **棘轮：★ 不判面不得回升（★ 与 Go 侧 `maxUnjudged` **逐字同源** ★★）★★
    //
    //	★ 纪律来源（★ L206/L207 轮 ★）：★ 「**不判 ≠ 对**」★ ⇒ ★ 若不判面悄悄变大，
    //	  ★ 门就**假装自己还覆盖着**（★ 而实际覆盖在缩 ★）⇒ ★ ⇒ 必须有棘轮 ★
    //	★ 为什么锁「**不判总数**」而不是「新桶条数」（★ 前者稳 ★）：
    //	  ★ 新桶的条数**会被上游合并推动**（★ 位移会改它 ★）⇒ ★ 锁它会误伤上游合并 ★
    //	  ★ ⇒ ★ 只锁**总量**（★ 口径稳 ★）★。
    const maxUnjudged = 1382
    expect(
      unjudged,
      `★ 不判面 ${unjudged} 条 > 基线 ${maxUnjudged} 条 ⇒ 覆盖在缩（★ 不判 ≠ 对 ★）`,
    ).toBeLessThanOrEqual(maxUnjudged)
  }, 300000)
})

// ── ② 棘轮：真错必须全部已登记（★ 不许悄悄新增）──────────────────────────

describe('② 棘轮', () => {
  it('②-1 真错必须全部登记在共享账本里', () => {
    const findings = allFindings()
    const registered = new Set(loadLedger().map((e) => e.key))
    const unknown = findings
      .filter((f) => f.bucket === '漂移(符号不在被引文件)')
      .map(keyOf)
      .filter((k) => !registered.has(k))
    expect(
      unknown,
      `这些引用判为真错但没登记 ⇒ 债又欠下了（订正，或在 ${LEDGER_REL} 里显式登记）：\n` +
      unknown.join('\n'),
    ).toEqual([])
  }, 300000)

  it('②-2 登记项必须仍然是真错（修好了就要删登记）', () => {
    const findings = allFindings()
    const drifted = new Set(
      findings.filter((f) => f.bucket === '漂移(符号不在被引文件)').map(keyOf),
    )
    const stale = loadLedger().map((e) => e.key).filter((k) => !drifted.has(k))
    expect(
      stale,
      `这些登记项已经不判为真错了 ⇒ 把它们从账本里删掉：\n${stale.join('\n')}`,
    ).toEqual([])
  }, 300000)

  it('②-3 账本自洽（★ 无重名、★ 每条都写清「为什么它不是债」）', () => {
    const ledger = loadLedger()
    const seen = new Set<string>()
    for (const e of ledger) {
      expect(seen.has(e.key), `账本里有重名项：${e.key}`).toBe(false)
      seen.add(e.key)
      expect(e.note, `账本项缺说明：${e.key}`).not.toBe('')
    }
  })
})

// ── ③ 量具自证（★ 负控：★ 判据没牙时必须红）──────────────────────────────

describe('③ 量具自证', () => {
  it('③-1 合成坏引用必须被判为真错（★ 否则「红了几条」可能只是「没扫到」）', () => {
    // ★ `handleModelIntegrity` 是 `admin/handler.go` 里的真实 Go 符号；★ 把它挂到
    // ★ `admin/logs.go`（★ 同仓、真实存在、★ 但**没有**这个符号）⇒ ⇒ 必须判漂移。
    // ★ ⚠ 选材有讲究（★ 本轮实测撞过）：★ 早先选的 `queryInt` 在 `admin/logs.go` 里
    // ★ **也有 8 处** ⇒ ★ ⇒ 负控**前提不成立** ⇒ ★ ⇒ 判据被误判成「没牙」。
    markFile('admin/handler.go')
    markFile('admin/logs.go')
    const refs = scanRefs('// 见 admin/logs.go:1 的 `handleModelIntegrity`\n', 'api/__synthetic__.ts')
    expect(refs).toHaveLength(1)
    const f = judge(refs[0]!)
    expect(f.bucket, '抓到引用却判成「不是漂移」⇒ 判据没牙').toBe('漂移(符号不在被引文件)')
    // ★ 弱判据（★ 「文件存在即通过」）会放过它 ⇒ ★★ 这道判据不是白写的。
    expect(existsSync(join(ROOT, 'admin', 'logs.go'))).toBe(true)
  })

  it('③-2 符号在被引文件里时绝不能判漂移（★ 假红比没门更坏）', () => {
    markFile('admin/handler.go')
    const refs = scanRefs('// 见 admin/handler.go:1 的 `handleModelIntegrity`\n', 'api/__synthetic__.ts')
    const f = judge(refs[0]!)
    expect(f.bucket).not.toBe('漂移(符号不在被引文件)')
  })

  it('③-3 前端概念（★ 非 Go 符号）必须落进「无复合锚」（★ 不判，★ ≠ 红）', () => {
    markFile('admin/handler.go')
    const refs = scanRefs(
      '// 见 admin/handler.go:1 的 `requiresRoleXyzNotAGoSymbol`\n',
      'api/__synthetic__.ts',
    )
    const f = judge(refs[0]!)
    expect(f.bucket).toBe('无复合锚')
  })

  // ★★ **③-4 新桶负控（★ 与 Go 侧 `TestGate07AnchorlessVoidHasTeeth` 逐字同源 ★★）★★
  //
  //	★ 证明新桶 `无锚·区间已失效` **不是恒空**（★ 摘掉判据就得红 ★）
  //	★ 负控设计：
  //	  · 合成一条**无符号锚**、且被引区间**确实只有注释/空行**的引用
  //	    ⇒ ★ 必须落进 `无锚·区间已失效`（★ 而不是混进「无复合锚」★）
  //	  · 再合成一条**无符号锚**、但被引区间**有活代码**的引用
  //	    ⇒ ★ 必须落进 `无复合锚`（★ 两个桶必须**分得开** ★）
  it('③-4 新桶「无锚·区间已失效」必须有牙（★ 两个桶要分得开）', () => {
    markFile('admin/handler.go')
    const lines = goLines('admin/handler.go')
    expect(lines.length).toBeGreaterThan(0)

    // ★ 找第一行「没有活代码」的行（★ 用来造死区间 ★）。
    let dead = -1
    for (let i = 1; i <= lines.length; i++) {
      if (stripGoNoise(lines[i - 1]!).trim() === '') { dead = i; break }
    }
    expect(dead, 'admin/handler.go 应当至少有一行「没有活代码」（★ 空行/注释行 ★）')
      .toBeGreaterThan(0)

    const mk = (from: number): Ref => ({
      file: 'api/__synthetic__.ts',
      line: 1,
      raw: 'admin/handler.go:1',
      goFile: 'admin/handler.go',
      from,
      to: from,
      tokens: [{ kind: 'ident', value: 'requiresRoleXyzNotAGoSymbol' }],
    })

    // ★ 负控 ①：无锚 ＋ 死区间 ⇒ 必须落进 `无锚·区间已失效`。
    const d = judge(mk(dead))
    expect(d.bucket, '负控 ①：无锚＋死区间 ⇒ 期望落进「无锚·区间已失效」').toBe('无锚·区间已失效')

    // ★ 负控 ②：无锚 ＋ 活区间 ⇒ 必须落进 `无复合锚`（★ 两个桶要分得开 ★）。
    let live = -1
    for (let i = 1; i <= lines.length; i++) {
      if (stripGoNoise(lines[i - 1]!).trim() !== '') { live = i; break }
    }
    expect(live).toBeGreaterThan(0)
    const l = judge(mk(live))
    expect(l.bucket, '负控 ②：无锚＋活区间 ⇒ 期望落进「无复合锚」').toBe('无复合锚')
  })
})
