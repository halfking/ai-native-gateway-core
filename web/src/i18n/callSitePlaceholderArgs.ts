// callSitePlaceholderArgs.ts —— 「消息声明的占位符，调用点必须都传」的判定层
//
// ── 为什么需要它 ───────────────────────────────────────────────────────────
// ★★ 2026-12-06（L378 轮审计 · D2）实测到的盲区：
//   仓内已有的三道 i18n 门合起来，管的是「**传了但没人显示**」：
//     · localePlaceholderParity     —— 跨语种占位符集合是否一致（有的语种显示、有的不显示）
//     · callSitePlaceholderCoverage —— 调用点传的参数名是否在候选消息里出现过（**死参数**）
//     · localeValueQuality          —— 值的语言/质量
//   ⇒ **「消息自己声明了 {x}、而调用点根本没传 x」这一族，无人管**。
//   ⇒ 运行时后果（vue-i18n v9 实测）：占位符被替换成**空串** ⇒
//     `t('…notTokenPlanMode', { mode })` 少传 ⇒ 用户看到
//     「Not in token_plan mode (), cannot use quota」——**空括号**。
//   ⇒ 本轮实测的 3 处（D2：windowQuota.error.{invalidLimit,invalidPolicy,notTokenPlanMode}）
//     与另 7 处（standardModelPricing.*：`t(key).replace('{n}', …)` 手工替换形态）
//     都属这一族 ⇒ ⇒ 补上这道门。
//
// ── 判据 ───────────────────────────────────────────────────────────────────
//   对每个**字面量**调用点（`t('a.b.c')` / `$t('a.b.c')`）：
//     ① 取该键在 8 个语种里的**占位符并集**（任一语种声明了 {x}，调用点就必须传 x；
//        否则那个语种的用户会看到空占位符）。
//     ② 调用点必须把并集里的每个占位符都作为**具名参数**传进去。
//   违例 = 上面的 ② 不成立。
//
// ── 刻意的**不判**形态（各有归属门，不得静默放过）─────────────────────────
//   · keyKind ≠ literal（模板键 / 动态键）⇒ 静态不可知 ⇒ 归
//     `localeKeyParity` 的「可达键」口径 + `callSitePlaceholderCoverage` 的未决登记册。
//   · 第二参数不是对象字面量（`t(key, 'en')` 的 locale 参数、`t(key, someVar)`）
//     ⇒ 参数集合静态不可知 ⇒ 同上（未决登记册）。
//   · 第二参数含 spread / 计算属性（`t(key, { ...summary })`）⇒ 同上。
//     ★ 该形态**已由 `callSitePlaceholderCoverage` 的 UNRESOLVED_REGISTRY 登记**，
//       且那份登记会断言候选消息在 8 语种里都真的带上了期望占位符 ⇒ 不重复管。
//   · 该键在 8 个语种里**都不存在** ⇒ 「缺键」是 `keys_referenced` 门的职责
//     ⇒ 本门不重复报（避免一道缺陷两处红、互相掩盖）。
//
// ── 为什么用「并集」而不是「取某个语种」──
//   不设参照方（与 `localePlaceholderParity` 同一纪律）：参照方本身可能是错的
//   ⇒ 用并集 ⇒ **任何**语种声明了 {x}，调用点就必须传 x ⇒ 最严且与参照方无关。

import { allLocaleValues, type LocaleValues } from './localeValueQuality.ts'
import {
  scanAllCallSiteKeys,
  scanAllCallSiteParams,
  type CallSiteKeyKind,
  type CallSiteKeyRef,
  type CallSiteParamRef,
} from './callSiteParams.ts'

/** vue-i18n v9 的具名插值语法。`{'@'}` 这类字面量转义不匹配 ⇒ 不会误算成占位符。 */
const PLACEHOLDER_RE = /\{([A-Za-z0-9_]+)\}/g

export interface PlaceholderArgsViolation {
  /** 相对 src/ 的文件路径 */
  file: string
  /** 1-based 行号 */
  line: number
  /** 1-based 列号 */
  column: number
  /** 键（literal 形态的完整键路径） */
  key: string
  /** 消息在 8 语种里声明的占位符并集 */
  declared: string[]
  /** 调用点实际传的具名参数 */
  passed: string[]
  /** 并集里没被传到的占位符 */
  missing: string[]
  /** 违例形态 */
  reason: 'no-params-object' | 'params-object-missing'
  /** 人类可读的说明 */
  detail: string
}

export interface PlaceholderArgsReport {
  /** 扫描到的调用点总数（含 template / dynamic 键） */
  scannedCallSites: number
  /** 字面量调用点里，消息声明了至少一个占位符的个数 */
  literalSitesWithDeclaredPlaceholders: number
  /** 违例 */
  violations: PlaceholderArgsViolation[]
  /** 各形态的豁免计数（**不静默**：报告里必须看得见） */
  exempt: {
    /** 键形态不是 literal */
    dynamicKey: number
    /** 第二参数不是对象字面量 */
    secondArgNotObject: number
    /** 第二参数含 spread / 计算属性 */
    unresolvedParams: number
    /** 该键在 8 语种里都不存在（缺键归 keys_referenced 门） */
    messageMissing: number
  }
}

/** 取一个键在 8 个语种里声明的占位符并集。 */
export function declaredPlaceholders(
  key: string,
  tables: LocaleValues[],
): Set<string> {
  const out = new Set<string>()
  for (const t of tables) {
    const v = t[key]
    if (typeof v !== 'string') continue
    for (const m of v.matchAll(PLACEHOLDER_RE)) out.add(m[1])
  }
  return out
}

function relFile(file: string, srcDir: string): string {
  return file.startsWith(srcDir + '/') ? file.slice(srcDir.length + 1) : file
}

/**
 * 量一遍「调用点没传消息声明的占位符」这一族。
 * @param srcDir 源码根（默认 `web/src`）
 * @param localesDir 语言包根（默认 `web/src/locales`）
 */
export function measurePlaceholderArgs(
  srcDir: string,
  localesDir?: string,
): PlaceholderArgsReport {
  const values = allLocaleValues(localesDir)
  const tables = [...values.values()]

  const keySites = scanAllCallSiteKeys(srcDir).callSites
  const paramSites = scanAllCallSiteParams(srcDir).callSites
  const paramIndex = new Map<string, CallSiteParamRef>()
  for (const p of paramSites) {
    paramIndex.set(`${p.file}:${p.line}:${p.column}`, p)
  }

  const violations: PlaceholderArgsViolation[] = []
  const exempt = {
    dynamicKey: 0,
    secondArgNotObject: 0,
    unresolvedParams: 0,
    messageMissing: 0,
  }
  let literalSitesWithDeclaredPlaceholders = 0

  for (const site of keySites as CallSiteKeyRef[]) {
    if (site.keyKind !== 'literal') {
      exempt.dynamicKey++
      continue
    }
    const declared = declaredPlaceholders(site.key, tables)
    if (!declared.size) continue
    literalSitesWithDeclaredPlaceholders++

    if (site.secondArgKind === 'none') {
      violations.push({
        file: relFile(site.file, srcDir),
        line: site.line,
        column: site.column,
        key: site.key,
        declared: [...declared].sort(),
        passed: [],
        missing: [...declared].sort(),
        reason: 'no-params-object',
        detail:
          `消息声明了占位符 {${[...declared].sort().join('},{')}}，` +
          '但调用点**一个具名参数都没传** ⇒ vue-i18n 会把它们替换成空串（界面上出现空括号）。',
      })
      continue
    }
    if (site.secondArgKind !== 'object-literal') {
      exempt.secondArgNotObject++
      continue
    }
    const p = paramIndex.get(`${site.file}:${site.line}:${site.column}`)
    if (!p) {
      // ★ 参数扫描器没认出这个调用点 ⇒ 参数集合静态不可知 ⇒ 归未决登记册。
      exempt.unresolvedParams++
      continue
    }
    if (p.unresolvedParams) {
      exempt.unresolvedParams++
      continue
    }
    const missing = [...declared].filter((d) => !p.params.includes(d)).sort()
    if (missing.length) {
      violations.push({
        file: relFile(site.file, srcDir),
        line: site.line,
        column: site.column,
        key: site.key,
        declared: [...declared].sort(),
        passed: [...p.params].sort(),
        missing,
        reason: 'params-object-missing',
        detail:
          `消息声明了占位符 {${missing.join('},{')}}，` +
          `调用点只传了 {${p.params.join('},{')}} ⇒ 缺的那几个会被替换成空串。`,
      })
    }
  }

  return {
    scannedCallSites: keySites.length,
    literalSitesWithDeclaredPlaceholders,
    violations,
    exempt,
  }
}
