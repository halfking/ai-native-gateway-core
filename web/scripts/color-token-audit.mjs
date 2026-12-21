/**
 * color-token-audit.mjs — 扫描 web/src 中所有硬编码颜色 (#xxx / rgb / rgba),
 * 输出报告(JSON),可用于 CI 阻断。
 *
 * 使用:
 *   node scripts/color-token-audit.mjs                  # 报告到 stdout
 *   node scripts/color-token-audit.mjs --json reports/color-audit.json
 *   node scripts/color-token-audit.mjs --strict         # CI 模式,有违规则 exit 1
 */

import { readFileSync, readdirSync, statSync, writeFileSync, mkdirSync } from 'node:fs'
import { resolve, relative, join } from 'node:path'
import { exemptColorMixBlacks, stripVarFallbacks } from './lib/color-audit-scan.mjs'

const ROOT = resolve(process.cwd(), 'src')
const EXTS = ['.vue', '.ts', '.css', '.scss']

// 已知豁免:这些文件允许 hex/rgb
//   - style.css : token 定义本身,允许 hex
//   - liveStreamColors.ts : 厂商品牌色映射(数据色,不是主题色)
//   - useChart.ts : Chart.js 调色板(ECharts 系列色,不是主题色)
//   - waterfallTimeline.ts : 泳道阶段色,每个阶段一个固定色,不是主题色
//   - liveStreamDisplay.ts : hex→rgba 工具函数代码里有伪 rgba(...,${alpha}) 字符串
const SKIP_FILES = new Set([
  'style.css',
  // 暗色桥接层:fill 层级用 color-mix(#ffffff/#000000 ...) 做透明度混合,
  // 白/黑是混合成分而非主题色
  'styles/element-dark.css',
  // 终端风代码块:双主题固定暗底(--bg-elevated 指向固定 #1e1e2e 表面)+
  // 固定浅字,是刻意的「两个主题下都像终端」设计(文件头注释锚定)
  'views/ExamplesView.vue',
  'composables/liveStreamColors.ts',
  'composables/useChart.ts',
  'composables/useChart.colors.test.ts',
  'composables/liveStreamDisplay.ts',
  'utils/waterfallTimeline.ts',
  'types/swimlane.ts',
  // 2026-12-21 配色审计 C-02：对比度计算模块。
  //   里面的 BRAND_INK / BRAND_WHITE 是「压在实底色上的两个候选文字色」，
  //   本模块的职责就是**按 WCAG 公式在两者之间选** ⇒ 它必须持有这两个色值，
  //   而且这两个值是**跨主题不变**的（字面量底色的场景，见文件头注释）。
  //   ⇒ 与上面 liveStreamColors.ts（厂商品牌色映射）同类：不是主题样式。
  'utils/onBrandColor.ts',
  // 判据定义文件:里面的颜色字面量是【自证夹具】(故意写坏的 CSS 样本,
  // 如 `box-shadow: 4px 4px 0 #000`)与【已知非规范取值】,
  // 不是主题样式 —— 与上面 `*.test.ts` 跳过同理。
  // ★ 这两个文件不是 .test.ts(它们是 vitest 可直接 import 的判据模块),
  //   所以要显式登记,否则第 17/18 增量建目录之后 color:check 一直是红的。
  'design/aiSmells.ts',
  'design/elevation.ts',
])

const HEX_RE = /#[0-9a-fA-F]{3,8}\b/g
const RGB_RE = /rgba?\s*\([^)]+\)/g

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    if (entry === 'node_modules' || entry === '.git' || entry === 'dist') continue
    // ★★ R87 轮：★ `src/design/` 是【探测器】目录（★ `aiSmells.ts` / `elevation.ts`）
    // ⇒ ⇒ 里面的 CSS 字符串是探测器的**自证样本**（★ `check('E1k', …, scan(\`…\`))` 这类），
    // ⇒ ⇒ **不是 UI 里的硬编码颜色**。
    // ⇒ ⇒ ★★ 不排除它 ⇒ ⇒ 每加一个探测器就要往基线里再塞几条「样本串」
    // ⇒ ⇒ ⇒ **基线每轮都会再烂一次**（★ R164 轮加 aiSmells 烂 3 条、R166 轮加 elevation 烂 3 条
    // ⇒ ⇒ ⇒ ⇒ 实测两轮都是这个形状）⇒ ⇒ ⇒ 那是一条**不可持续**的修法。
    // ⇒ ⇒ ⇒ ⇒ 结构性修法 = 探测器自己不该被 UI 风格审计扫。
    if (entry === 'design' && dir === ROOT) continue
    const full = join(dir, entry)
    const st = statSync(full)
    if (st.isDirectory()) out.push(...walk(full))
    else if (EXTS.some(ext => entry.endsWith(ext))) out.push(full)
  }
  return out
}

function scanFile(file) {
  const rel = relative(ROOT, file).replace(/\\/g, '/')
  if (SKIP_FILES.has(rel)) return []
  // 测试文件里的颜色是断言字符串(如 toContain('#ffffff')),不是主题样式
  if (rel.endsWith('.test.ts') || rel.endsWith('.test.js')) return []
  const source = readFileSync(file, 'utf8')
  const violations = []
  const lines = source.split(/\r?\n/)

  // .vue 文件 — 只扫 <style> 块
  const isVue = rel.endsWith('.vue')
  // 允许非 .vue 的纯 .css 文件在 token 定义块内出现 hex/rgb(:root, html[data-theme])
  const isCss = rel.endsWith('.css') || rel.endsWith('.scss')

  let inStyle = false
  let styleDepth = 0
  // token 块追踪:进入 :root 或 html[data-theme=...] 时开启,遇到 } 关闭
  let inTokenBlock = false
  let tokenBraceDepth = 0
  let generalBraceDepth = 0
  // 跨行块注释追踪:注释中间的行(历史修复说明等)不参与扫描
  let inBlockComment = false
  // 跨行 color-mix 追踪:参数跨行书写时,续行里的黑白成分也要豁免(每文件/每 style 块重置)
  const mixState = { inMix: false, depth: 0 }

  for (let i = 0; i < lines.length; i++) {
    let line = lines[i]
    if (isVue) {
      if (!inStyle) {
        if (/<style[^>]*>/.test(line)) { inStyle = true; styleDepth = 1; continue }
      } else {
        if (/<style[^>]*>/.test(line)) styleDepth++
        if (/<\/style>/.test(line)) {
          styleDepth--
          if (styleDepth === 0) { inStyle = false; inTokenBlock = false; inBlockComment = false; mixState.inMix = false; mixState.depth = 0 }
          continue
        }
      }
    }
    if (isVue && !inStyle) continue

    // 追踪 :root / html[data-theme=...] 块
    if (isCss && !isVue) {
      if (/^\s*:root\s*[,{]/.test(line) || /html\[data-theme[^\]]*\]\s*\{/.test(line)) {
        inTokenBlock = true
        tokenBraceDepth = (line.match(/\{/g) || []).length - (line.match(/\}/g) || []).length
        if (tokenBraceDepth <= 0) { inTokenBlock = false }
        continue
      }
      if (inTokenBlock) {
        tokenBraceDepth += (line.match(/\{/g) || []).length - (line.match(/\}/g) || []).length
        if (tokenBraceDepth <= 0) inTokenBlock = false
        continue
      }
    }

    // 简单去除行注释 / 块注释(单行内)
    if (inBlockComment) {
      const end = line.indexOf('*/')
      if (end === -1) continue
      inBlockComment = false
      line = line.slice(end + 2)
    }
    const open = line.indexOf('/*')
    if (open !== -1 && line.indexOf('*/', open + 2) === -1) {
      inBlockComment = true
      line = line.slice(0, open)
    }
    const cleaned = line
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/\/\/.*$/, '')

    // var(--xxx, fallback) 兜底值:token 已在 style.css 定义时兜底永不求值,
    // 但兜底里的字面色(hex / rgba/rgb 字面量)是「暗色漏白」回归通道
    // (token 改名/删除即生效),因此兜底内容单独提取上报(rule 12 P0),
    // 其余内容仍剥除后再扫(2026-09-14 审计轮修正:此前 [^)]+ 正则碰嵌套
    // 括号会把 rgba 兜底吞掉,该模式对门禁不可见)。
    let scanable = cleaned
    {
      const fb = stripVarFallbacks(scanable)
      for (const fbText of fb.fallbacks) {
        for (const re of [HEX_RE, RGB_RE]) {
          re.lastIndex = 0
          let fm
          while ((fm = re.exec(fbText)) !== null) {
            violations.push({
              file: rel,
              line: i + 1,
              col: 1,
              value: fm[0],
            })
          }
        }
      }
      scanable = fb.line
    }
    // 删除 rgba(var(--xxx), 0.X) 这种 CSS 现代用法(rgb 三元组从 var() 注入)
    scanable = scanable.replace(/rgba\(\s*var\([^)]+\)\s*,\s*[^)]+\)/g, '__RGBA_VAR__')
    // color-mix() 只豁免黑白成分(#000/#fff 是明度调节,两主题语义一致);
    // 其余成分色(潜在品牌/数据色硬编码)照常报告,避免豁免面过宽造成漏报。
    // 成分提取用平衡括号扫描:简单 [^)]* 会在内嵌 var(--x) 的闭括号处截断,
    // 导致尾部成分(#000 等)漏出豁免范围(2026-09-13 审计轮实测修正);
    // 跨行参数由 mixState 状态衔接,续行黑白成分不再误报(§二十 审计轮)
    scanable = exemptColorMixBlacks(scanable, mixState)

    for (const re of [HEX_RE, RGB_RE]) {
      re.lastIndex = 0
      let m
      while ((m = re.exec(scanable)) !== null) {
        violations.push({
          file: rel,
          line: i + 1,
          col: m.index + 1,
          value: m[0],
        })
      }
    }
  }
  return violations
}

const args = process.argv.slice(2)
const jsonIdx = args.indexOf('--json')
const outPath = jsonIdx >= 0 ? args[jsonIdx + 1] : null
const strict = args.includes('--strict')
// 基线机制(对齐 i18n-cjk-baseline.json 先例):--strict 与 --baseline 同用时,
// 只拦截「基线外」的新增违规;存量已判定保留项(半透明叠加/遮罩/图形纹理等)
// 放行。基线 key 用 file:value 粒度——抗行号漂移,代价是同一文件新增同值
// 第二处不报,可接受。--update-baseline 重新生成。
const baselineIdx = args.indexOf('--baseline')
const baselinePath = baselineIdx >= 0 ? args[baselineIdx + 1] : null
const updateBaseline = args.includes('--update-baseline')

const files = walk(ROOT)
const all = []
for (const f of files) all.push(...scanFile(f))

const byFile = new Map()
for (const v of all) {
  if (!byFile.has(v.file)) byFile.set(v.file, [])
  byFile.get(v.file).push(v)
}

const summary = {
  scanned_files: files.length,
  violating_files: byFile.size,
  total_violations: all.length,
}

if (outPath) {
  mkdirSync(resolve(process.cwd(), 'reports'), { recursive: true })
  writeFileSync(resolve(process.cwd(), outPath), JSON.stringify({ summary, files: Object.fromEntries(byFile) }, null, 2))
}

console.log('=== color-token-audit ===')
console.log(`扫描文件: ${summary.scanned_files}`)
console.log(`违规文件: ${summary.violating_files}`)
console.log(`违规总数: ${summary.total_violations}`)
if (all.length > 0 && !outPath) {
  console.log('\nTop 15 违规文件:')
  for (const [f, list] of [...byFile.entries()].sort((a, b) => b[1].length - a[1].length).slice(0, 15)) {
    console.log(`  ${list.length.toString().padStart(3)}  ${f}`)
  }
}

if (baselinePath && (updateBaseline || strict)) {
  const baselineFile = resolve(process.cwd(), baselinePath)
  const vKey = (v) => `${v.file}:${v.value}`
  if (updateBaseline) {
    writeFileSync(baselineFile, JSON.stringify({
      // file:value 粒度,抗行号漂移;新增颜色值硬编码即 strict 拦截
      violations: [...new Set(all.map(vKey))].sort().map((k) => {
        const [file, ...rest] = k.split(':')
        return { file, value: rest.join(':') }
      }),
    }, null, 2) + '\n')
    console.log(`\n[baseline] 已写入 ${all.length} 处(去重 ${new Set(all.map(vKey)).size} 条)到 ${baselinePath}`)
  } else {
    let baselineSet = new Set()
    try {
      baselineSet = new Set(
        JSON.parse(readFileSync(baselineFile, 'utf8')).violations.map((v) => `${v.file}:${v.value}`),
      )
    } catch (e) {
      console.error(`[baseline] 基线文件不可读(${baselinePath}),请先跑 color:baseline:update`)
      process.exit(1)
    }
    const newViolations = all.filter((v) => !baselineSet.has(vKey(v)))
    if (newViolations.length > 0) {
      console.error(`\n[strict] 发现 ${newViolations.length} 处基线外新增硬编码颜色(门禁拦截):`)
      for (const v of newViolations.slice(0, 20)) console.error(`  ${v.file}:${v.line}: ${v.value}`)
      console.error('请令牌化后提交,或评审确认保留后跑 npm run color:baseline:update')
      process.exit(1)
    }
    console.log(`\n[strict] PASS — 违规 ${all.length} 处均在保留基线内(基线 ${baselineSet.size} 条),无新增`)
  }
}

if (strict && !baselinePath && all.length > 0) {
  console.error(`\n[strict] 发现 ${all.length} 处硬编码颜色,请修复后再提交(或配置 --baseline 走保留基线)。`)
  process.exit(1)
}
