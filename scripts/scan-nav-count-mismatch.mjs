// scan-nav-count-mismatch.mjs — 活门 navCounts.test.ts 的【定点定位伴随脚本】。
//
// ★ 它解决的是活门**不解决**的那一半（★ 2026-12-01 L249 轮核对过）：
//   活门（web/src/config/navCounts.test.ts）判的是「三份稿的菜单口径 == 锁定值」，
//   但它失败时只报「哪份稿 × 哪条规则 × 期望几 实得几」——
//   **不给行号、不给上下文** ⇒ 想「定点改字面量」的人还得自己去找那一处。
//   本脚本补的就是这一半：把每一处不匹配连**行号 + 原文上下文**一起列出来。
//
// ★★ 为什么它必须和活门**共用同一份判据**（★ 本轮修的真缺陷 ★）：
//   本脚本原先把「锁定常量 + 判据正则 + 文档清单」**复刻**了一份（文件头原话「复刻
//   navCounts.test.ts 的数字规则」），而复刻的那份锁在 67/66/53、活门已锁到 71/70/57
//   ⇒ 实测本脚本报 **18 处不匹配**，而那 18 处**全是副本自己的过期常量**造成的假警报
//   （三份稿是对的：71 入口 / 70 落地路径 / 57 折叠 / 8 组 68 项 + 顶层 3 项）。
//   ⇒ 并且它**永远退出 0**（只 console.log，从不 process.exit(1)）
//   ⇒ 它不是恒绿门，是**恒响的哑弹**：报一屏「✗」，退出码还是 0，
//      谁跑它都会被假警报训练成「忽略输出」。
//
//   ⇒ 本轮起：常量、判据正则、文档清单**全部从同一份真源读**
//     （`web/src/config/navCounts.lock.json`，★ 活门也读它 ★）
//     ⇒ 判据只有一份实现 ⇒ 副本不可能再漂 ⇒ 假警报从根上消失。
//   ⇒ 并补上**红出口**：有任一处不匹配 ⇒ 退出码非 0（能被 shell / CI 接住）。
//   ⇒ 并补上**对拍自证**：本脚本用「保位掩码」抽取（为了给行号），
//     而活门用「折叠空白」抽取 —— 两者命中集**必须逐条相等**，不等就红。
//     ⇒ 这道自证保证「为了定位而改的抽取」没有偷走活门的判据能力。
//
// ★ 边界（如实登记）：
//   ① 本脚本**不是门**，是活门的定位伴随件 —— 它只报不修；
//      真正的门是 `web/src/config/navCounts.test.ts`（在 GitHub Actions 的
//      `verify.sh --web` → `pm_run test web` 路径上跑）。
//   ② 本仓的 codeup 载体（.workflow/main-verify.yml）**没有 node**
//      ⇒ 活门与本脚本在载体上**都跑不到** ⇒ 那道载体缺口不靠本脚本补。
//   ③ 本脚本只查「口径数字」，不查活门的 A/B/C 层（真源规模、落点规格、台账生成器、
//      归属表逐条对拍）—— 那些只有活门查得了。
//
// 用法：node scripts/scan-nav-count-mismatch.mjs
// 退出码：0 = 全部匹配；1 = 有不匹配（或对拍自证失败）；2 = 取不到真源/文档（fail-closed）。
import { readFileSync } from 'node:fs'
import { resolve, dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
const ROOT = resolve(HERE, '..')
const DOC_DIR = join(ROOT, 'docs/03-design/02-feature-design')
const LOCK_FILE = join(ROOT, 'web/src/config/navCounts.lock.json')

/** 取不到真源 ⇒ 退出码 2（fail-closed：绝不用默认值硬跑）。 */
function die(msg) {
  console.error(`✗ ${msg}`)
  process.exit(2)
}

// ── 真源 ─────────────────────────────────────────────────────────────
let lock
try {
  lock = JSON.parse(readFileSync(LOCK_FILE, 'utf8'))
} catch (e) {
  die(`读不到口径真源 ${LOCK_FILE}：${e && e.message ? e.message : e}`)
}
for (const k of ['items', 'paths', 'groups', 'primary', 'folded', 'visiblePages', 'groupItems']) {
  if (typeof lock[k] !== 'number') die(`口径真源缺常量 ${k}：${LOCK_FILE}`)
}
if (!Array.isArray(lock.countRules) || lock.countRules.length === 0) die('口径真源的 countRules 为空')
if (!Array.isArray(lock.docs) || lock.docs.length === 0) die('口径真源的 docs 为空')
if (!lock.decomposition || typeof lock.decomposition.pattern !== 'string') die('口径真源缺 decomposition')

// ── 抽取：两套口径 ───────────────────────────────────────────────────
// 活门口径（docText）：style/script/svg 整块剥掉 → 标签剥成空格 → [ \t]+ 折叠成一个空格。
function liveGateText(html) {
  return html
    .replace(/<style[^>]*>[\s\S]*?<\/style>/g, ' ')
    .replace(/<script[^>]*>[\s\S]*?<\/script>/g, ' ')
    .replace(/<svg[^>]*>[\s\S]*?<\/svg>/g, ' ')
    .replace(/<[^>]+>/g, ' ')
    .replace(/[ \t]+/g, ' ')
}

// 本脚本口径（masked）：同样剥，但**等长替换**（每个标签/整块换成同长度空格）
// ⇒ 掩码文本的每个下标仍对应原文的同一位置 ⇒ 能给行号与上下文。
// ★ 等长替换必须**保留换行**（`[^\n]` → 空格、换行原样留下）：
//   否则整块（<svg> 那种几十行的）里的换行被一并抹掉 ⇒ 后面所有行的行号都会偏。
function maskedText(html) {
  const blank = (m) => m.replace(/[^\n]/g, ' ')
  return html
    .replace(/<style[^>]*>[\s\S]*?<\/style>/g, blank)
    .replace(/<script[^>]*>[\s\S]*?<\/script>/g, blank)
    .replace(/<svg[^>]*>[\s\S]*?<\/svg>/g, blank)
    .replace(/<[^>]+>/g, blank)
}

// ── 自证模式（★ 负控：证明「对拍自证」真的有牙齿 ★）─────────────────
//
//   只看主流程跑绿是不够的 —— 那正是「恒绿门」的形状：它可能在什么都没比。
//   本模式用**合成 HTML**（不碰仓内文档）证明三件事：
//     ① 两套抽取在正常文档上命中集相等（自证会通过 ⇒ 不会误报）；
//     ② 一旦把「剥 script 整块」这一步去掉 ⇒ 命中集**不相等**
//        ⇒ 自证**会红** ⇒ 它不是恒绿；
//     ③ 合成文档里那一处「数字在 script 里」本不该被计入 ⇒ 证明抽取没把
//        script 里的数字当正文口径。
if (process.argv.includes('--selftest')) {
  const SYNTH = [
    '<html><body>',
    '<p>专家面 71 个导航入口 / 70 个落地路径 / 57 条收进「高级」折叠组</p>',
    '<script>const fake = "99 个入口";</script>',
    '</body></html>',
  ].join('\n')
  const hits = (text, pattern) => [...text.matchAll(new RegExp(pattern, 'g'))].map((m) => m[1])
  const PATTERN = '(\\d+)\\s*个(?:导航入口|专家面入口|入口)'

  const mOk = maskedText(SYNTH)
  const cOk = liveGateText(SYNTH)
  const a = hits(mOk, PATTERN)
  const b = hits(cOk, PATTERN)
  if (JSON.stringify(a) !== JSON.stringify(b)) {
    console.error(`✗ 自证：正常合成文档上两套抽取就不一致 ⇒ ${JSON.stringify(a)} vs ${JSON.stringify(b)}`)
    process.exit(1)
  }
  if (a.length !== 1 || a[0] !== '71') {
    console.error(`✗ 自证：正文命中集应为 ["71"]（script 里的 99 不该计入）⇒ 实际 ${JSON.stringify(a)}`)
    process.exit(1)
  }

  // ★ 负控：故意去掉「剥 script 整块」这一步 ⇒ 命中集必须变成不相等
  //   （若仍相等 ⇒ 说明自证没牙齿 ⇒ 整套自证形同虚设）
  const brokenMasked = SYNTH.replace(/<style[^>]*>[\s\S]*?<\/style>/g, (m) => m.replace(/[^\n]/g, ' '))
    .replace(/<svg[^>]*>[\s\S]*?<\/svg>/g, (m) => m.replace(/[^\n]/g, ' '))
    .replace(/<[^>]+>/g, (m) => m.replace(/[^\n]/g, ' '))
  const aBroken = hits(brokenMasked, PATTERN)
  const bBroken = hits(cOk, PATTERN)
  if (JSON.stringify(aBroken) === JSON.stringify(bBroken)) {
    console.error('✗ 自证负控：去掉「剥 script 整块」后命中集仍相等 ⇒ 自证没有牙齿')
    process.exit(1)
  }

  console.log('✓ 自证模式：正常命中集相等、负控（去掉剥 script）命中集不相等 ⇒ 对拍自证有牙齿')
  process.exit(0)
}

// ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★
// ★ `--dump` 模式：★ 吐出**逐条命中集**的 JSON（★ 供跨语言对拍用 ★）
// ★
// ★ 为什么需要它：★ Go 侧那道载体门（★ `internal/navcountguard` ★）声称
// ★ 「与 TS 活门同口径」⇒ ★ 而**同口径**这件事不能靠嘴说、★ 得能复算 ★
// ★ ⇒ ⇒ 本模式吐出 JS 侧的命中集、★ Go 侧吐出自己的命中集、★ 两者逐条相等才算数 ★
// ★ ⇒ ⇒ 对拍办法：`bash scripts/checks/navcount-crosslang-compare.sh` ★
// ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★ ★

// ── 主流程 ───────────────────────────────────────────────────────────
let bad = 0
const dump = { schema: 'navcount-hits-v1', docs: [] }

for (const d of lock.docs) {
  const file = d.file
  let html
  try {
    html = readFileSync(join(DOC_DIR, file), 'utf8')
  } catch (e) {
    die(`读不到文档 ${file}：${e && e.message ? e.message : e}`)
  }
  const masked = maskedText(html)
  const collapsed = liveGateText(html)
  const lines = html.split('\n')

  /** 命中集自证：掩码口径 vs 活门口径，必须逐条相等。 */
  function selfCheck(label, pattern, skipIfGroup) {
    const pick = (t) =>
      [...t.matchAll(new RegExp(pattern, 'g'))]
        // ★ skipIfGroup：★ 规则用【可选捕获组】把「这一处不是口径数字」的情形带出来
        //   （★ 例：「· 463 项设置」是设置项数、★ 不是菜单条目数 ★）⇒ ★ 命中了该组就不算口径命中。
        //   ★ 为什么不写负向前瞻(?!...)、★ 而要绕这一圈：★ Go 的 RE2 【不支持 lookahead】★
        //   ⇒ 写成前瞻、★ Go 侧那道载体门根本编不出来 ⇒ ⇒ 三处（TS 活门／本脚本／Go 门）都走这条路。
        .filter((m) => (skipIfGroup === undefined ? true : m[skipIfGroup] === undefined))
        .map((m) => m[1])
    const a = pick(masked)
    const b = pick(collapsed)
    if (JSON.stringify(a) !== JSON.stringify(b)) {
      console.error(`✗ ${file}  [对拍自证失败] ${label}：掩码抽取与活门抽取的命中集不一致`)
      console.error(`    掩码口径：${JSON.stringify(a)}`)
      console.error(`    活门口径：${JSON.stringify(b)}`)
      bad++
    }
    return a
  }

  function report(label, expected, actual, index) {
    const lineNo = masked.slice(0, index).split('\n').length
    const line = (lines[lineNo - 1] ?? '').trim().slice(0, 190)
    console.log(`✗ ${file}:${lineNo}  [${label}] 期望 ${expected} 实得 ${actual}`)
    console.log(`    ${line}`)
    bad++
  }

  const docDump = { file, rules: [], decomposition: [] }
  dump.docs.push(docDump)

  for (const rule of lock.countRules) {
    const expected = lock[rule.key]
    if (typeof expected !== 'number') die(`口径真源的规则「${rule.label}」引用了未知 key ${rule.key}`)
    // 对拍：先验活门口径的命中集（等价性自证），再在掩码文本上定位行号。
    selfCheck(rule.label, rule.pattern, rule.skipIfGroup)
    const re = new RegExp(rule.pattern, 'g')
    const hits = []
    for (const m of masked.matchAll(re)) {
      if (rule.skipIfGroup !== undefined && m[rule.skipIfGroup] !== undefined) continue
      const v = Number(m[1])
      hits.push(String(v))
      if (v !== expected) report(rule.label, expected, v, m.index)
    }
    docDump.rules.push({ label: rule.label, hits })
  }

  // 分解式：「8 组 68 项 + 顶层 3 项 = 71」
  {
    const label = '分解式'
    selfCheck(label, lock.decomposition.pattern)
    const want = {
      groups: lock.groups,
      groupItems: lock.decomposition.groupItems,
      primaryItems: lock.primary,
      total: lock.items,
    }
    for (const m of masked.matchAll(new RegExp(lock.decomposition.pattern, 'g'))) {
      const g = Number(m[1])
      const gi = Number(m[2])
      const p = Number(m[3])
      const t = m[4] !== undefined ? Number(m[4]) : null
      docDump.decomposition.push(`${g}|${gi}|${p}|${t === null ? '' : t}`)
      if (g !== want.groups) report(label, want.groups, g, m.index)
      if (gi !== want.groupItems) report(label, want.groupItems, gi, m.index)
      if (p !== want.primaryItems) report(label, want.primaryItems, p, m.index)
      if (t !== null && t !== want.total) report(label, want.total, t, m.index)
    }
  }
}

// ★ `--dump` 模式：★ 只吐 **紧凑 JSON**（★ 供跨语言对拍 ★）⇒ ★ 不打人类可读报告 ★
// ★ （★ 紧凑是为了与 Go 侧 `json.Encoder` 的输出**逐字节可比** ★）
if (process.argv.includes('--dump')) {
  console.log(JSON.stringify(dump))
  process.exit(0)
}

// ★ 红出口：报了就必须红（★ 这是本轮修掉的第二个病 ★）。
if (bad > 0) {
  console.error(`\n共 ${bad} 处不匹配`)
  process.exit(1)
}
console.log('\n✓ 全部匹配')
process.exit(0)
