// localizedKeys.test.ts — 「新增键必须逐语种本地化」门（2026-10-21 新增）
//
// 为什么要这道门（一次真实的漏网，2026-10-20 轮引入）：
//   那一轮给 8 个语种各加了 3 个键，其中
//   `ops.overview.nodeDetailSuperAdminOnlyHint` 在 **ar-SA** 的值被填成了
//   **英文原文**（与 en-US 逐字相同）⇒ 阿拉伯语用户在节点详情抽屉里
//   看到的是英文提示。同一提交里的另外两个键（credentialMonitor.*）
//   在 ar-SA 却是**正经阿拉伯语** ⇒ 是漏，不是该 locale 的整体状态。
//
// 既有门为什么没抓到（量具的盲区，要说清楚）：
//   · `parity.test.ts` 只比**键集合**，不比**键值** ⇒ 英文占位照样"平"；
//   · `keys_referenced.test.ts` 只查**键是否存在**（引用侧）⇒ 同上；
//   · 硬编码中文棘轮（`hardcoded_cjk.baseline.test.ts`）**排除 src/locales/**
//     ⇒ 翻译成英文既不涨中文计数，也不被它管。
//   ⇒ 这三条门合起来也拦不住「键在、但值是英文」。
//
// 覆盖范围（重要，别误读成「全仓 i18n 已达标」）：
//   本门**只**覆盖 MUST_BE_LOCALIZED 登记册里的键。
//   存量里 **ar-SA/ops.ts 整个 ops 命名空间仍有大段英文**
//   （该文件 564 行里只有 14 行含阿拉伯字母），全量「值≠英文」扫描**必然是红的**
//   ⇒ 那会把增量信号淹没在存量噪声里。本门选择：登记册逐条收紧，
//   存量作为**已知负债**单独跟踪（见 docs/audit/2026-10-21-24h-audit-*.md）。
//
// 维护约定：
//   ① 新增任何**用户可见文案**的 i18n 键时，把它登记进 MUST_BE_LOCALIZED；
//   ② 若某键的合法译文**就是**与英文相同（如 'OK'、'HTTP 500'），
//      **不要**登记它——本门会误报；在登记处写明理由。
//   ③ 登记册只增不减（删条目等于撤掉一道门）。
//
// ── 2026-12-07（L406）新增第二条断言：★ 「原生文字」判据 ★ ──
// ★ 为什么加这一条（一次真实漏网、★ 且**绕过了本门原有的那条断言** ★）：
//   L404 轮给 ar-SA 的 `nav.iaPreview.badge` 译成了 'معاينة IA جديدة'，
//   但并行车道的一次 merge 把它覆盖成 'New IA preview (RTL layout)' ⇒
//   ★ 那还是**英文**、★ 而且是**用户可见文案**（★ IA preview 壳层的顶栏徽章 ★）★。
//   ⇒ 本门原有的第三条断言（★ 「值与 en-US 逐字相同」 ★）**抓不到它**：
//      ★ 因为 'New IA preview (RTL layout)' ≠ 'New IA preview'（★ 多了一个后缀 ★）★。
//   ⇒ 同一口径的盲区在别处也成立：★ `localeValueQuality` 的 untranslated 指标
//      同样是「与 en-US 逐字相同」⇒ ★ 英文**加一点东西**的值**既不计数、★ 也不被管** ★。
//
// ★ 新断言的口径（★ 不依赖「像不像英文」这种启发式 ★）：
//   对**书写系统与拉丁字母不同的语种**（★ ar-SA／ja-JP／zh-CN／zh-TW ★），
//   ★ 登记键的值**必须含至少一个该语种的原生文字** ★
//   （★ ar＝阿拉伯字母、★ ja＝假名／汉字、★ zh＝汉字 ★）。
//   ⇒ 这条判据**与 en-US 写成什么样无关** ⇒ ★ 英文多带几个后缀也照样被抓住 ★
//   ⇒ 而拉丁字母语种（de／es／fr）**无法用文字系统区分**「英文」与「德/西/法文」
//      ⇒ 那三个语种仍由第三条断言（★ 与 en-US 不逐字相同 ★）管。
//
// ★ 为什么注册这 14 个键（★ 登记册只增不减 ★）：
//   ★ nav.iaPreview.* 5 键 ＝ IA preview 壳层的用户可见文案（★ 本轮真机复验的那一段 ★）；
//   ★ nav.group.* 9 键 ＝ 目标信息架构的分组标签（★ 与 iaPreview 同一段导航投影 ★）。
//   ⇒ 登记后，★ 「壳层这一段不许再出英文」就成了一条**机器可判**的常驻门 ★。
//
// ★ 为什么**不**登记 nav.group.commerce / nav.group.extensions：
//   ★ fr-FR 的合法译法就是 'Commerce' / 'Extensions'（★ 法语本词、★ 与本册第 9 增量
//      登记的 Chat／Plugins／Download／Support 同族 ★）⇒ 与 en-US 逐字相同
//      ⇒ 按上面维护约定 ②，★ **不登记**（★ 登记会让本门误报 ★）。
//   ⇒ 它们的处置走**值质量基线**那条路（★ `localeValueBaseline.json` 的
//      `untranslated.fr-FR` 与 `baselineRaiseReason` ★），★ 不在本门口径内 ★。

import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import vm from 'vm'

const __filename = fileURLToPath(import.meta.url)
const __dirname = dirname(__filename)
const LOCALES_DIR = join(__dirname, '..', 'locales')
const LOCALES = ['ar-SA', 'de-DE', 'en-US', 'es-ES', 'fr-FR', 'ja-JP', 'zh-CN', 'zh-TW']
const REFERENCE_LOCALE = 'en-US'

/**
 * ★ 「原生文字」判据：★ 书写系统与拉丁字母不同的语种 ★ ⇒ 值里必须含该语种的原生文字。
 * ★ 键＝locale、★ 值＝该语种原生文字的正则（★ 拉丁字母语种故意**不在表里** ★）。
 */
const NATIVE_SCRIPT_REQUIRED: Record<string, RegExp> = {
  'ar-SA': /[\u0600-\u06FF]/,
  'ja-JP': /[\u3040-\u30FF\u4E00-\u9FFF]/,
  'zh-CN': /[\u4E00-\u9FFF]/,
  'zh-TW': /[\u4E00-\u9FFF]/,
}


// ── 登记册 ────────────────────────────────────────────────────────────────
// `module` = locale/<locale>/<module>.ts 这个文件
// `path`   = 该文件**内部**的点分路径（不含 module 名前缀）
// `full`   = 运行时用的完整键（<module>.<path>），只用于报错信息
type Registered = { module: string; path: string; full: string; added: string; note?: string }
const MUST_BE_LOCALIZED: Registered[] = [
  {
    module: 'credentialMonitor',
    path: 'error.superAdminOnlyHint',
    full: 'credentialMonitor.error.superAdminOnlyHint',
    added: '2026-10-20',
    note: '凭据监控「状态修正」只读提示（ar-SA 曾误填英文，本门首条即为其而设）',
  },
  {
    module: 'credentialMonitor',
    path: 'error.superAdminOnlyError',
    full: 'credentialMonitor.error.superAdminOnlyError',
    added: '2026-10-20',
  },
  {
    module: 'ops',
    path: 'overview.nodeDetailSuperAdminOnlyHint',
    full: 'ops.overview.nodeDetailSuperAdminOnlyHint',
    added: '2026-10-20',
    note: '节点详情抽屉「非 super_admin」只读提示',
  },
  {
    module: 'ops',
    path: 'overview.nodeDetailDefaultTenantOnlyHint',
    full: 'ops.overview.nodeDetailDefaultTenantOnlyHint',
    added: '2026-10-21',
    note: '节点详情抽屉「非 default 租户」只读提示——2026-10-20 轮漏了它仍是硬编码中文',
  },
  // ── 2026-11-26 角色治理轮（用户管理「变更角色」＋ 非 default 租户角色闭集）──
  {
    module: 'users',
    path: 'role.user',
    full: 'users.role.user',
    added: '2026-11-26',
    note: '普通用户（闭集第三档）——此前角色闭集只有两档，普通用户无处显示',
  },
  {
    module: 'users',
    path: 'action.changeRole',
    full: 'users.action.changeRole',
    added: '2026-11-26',
  },
  {
    module: 'users',
    path: 'modal.role.title',
    full: 'users.modal.role.title',
    added: '2026-11-26',
    note: '变更角色弹窗标题（带 {name} 占位）',
  },
  {
    module: 'users',
    path: 'modal.role.current',
    full: 'users.modal.role.current',
    added: '2026-11-26',
  },
  {
    module: 'users',
    path: 'modal.role.label',
    full: 'users.modal.role.label',
    added: '2026-11-26',
  },
  {
    module: 'users',
    path: 'modal.role.hint',
    full: 'users.modal.role.hint',
    added: '2026-11-26',
    note: '「非 default 租户不得是超级管理员」的可见说明',
  },
  {
    module: 'users',
    path: 'modal.create.roleHint',
    full: 'users.modal.create.roleHint',
    added: '2026-11-26',
  },
  {
    module: 'users',
    path: 'error.roleChangeFailed',
    full: 'users.error.roleChangeFailed',
    added: '2026-11-26',
  },
  {
    module: 'tenants',
    path: 'detail.roleUser',
    full: 'tenants.detail.roleUser',
    added: '2026-11-26',
  },
  {
    module: 'tenants',
    path: 'detail.changeRoleBtn',
    full: 'tenants.detail.changeRoleBtn',
    added: '2026-11-26',
  },
  {
    module: 'tenants',
    path: 'detail.changeRoleTitle',
    full: 'tenants.detail.changeRoleTitle',
    added: '2026-11-26',
  },
  {
    module: 'tenants',
    path: 'detail.currentRoleLabel',
    full: 'tenants.detail.currentRoleLabel',
    added: '2026-11-26',
  },
  {
    module: 'tenants',
    path: 'detail.changeRoleFailed',
    full: 'tenants.detail.changeRoleFailed',
    added: '2026-11-26',
  },
  // ── 2026-12-07（L406 IA preview 壳层真机复验轮）：壳层这一段不许再出英文 ──
  // ★ nav.iaPreview.* 5 键 ＝ IA preview 壳层的用户可见文案 ★
  {
    module: 'nav',
    path: 'iaPreview.tryNext',
    full: 'nav.iaPreview.tryNext',
    added: '2026-12-07',
    note: 'IA preview 壳层「试用新控制台」开关文案（★ ar-SA 曾被 merge 覆盖成英文 ★）',
  },
  {
    module: 'nav',
    path: 'iaPreview.backCurrent',
    full: 'nav.iaPreview.backCurrent',
    added: '2026-12-07',
    note: 'IA preview 壳层「返回旧版」开关文案',
  },
  {
    module: 'nav',
    path: 'iaPreview.badge',
    full: 'nav.iaPreview.badge',
    added: '2026-12-07',
    note: '★ IA preview 壳层顶栏徽章 —— L406 真机复验抓到的真缺陷：★ 它曾被对侧 merge 覆盖成 ' +
      "'New IA preview (RTL layout)'（★ 英文 ＋ 一句写给自己看的批注 ★）⇒ ★ 「与 en-US 逐字相同」" +
      '这个口径下它既不算未译、★ 也躲过了按键回填 ⇒ ★ 本门加「原生文字」断言后才抓得住 ★',
  },
  {
    module: 'nav',
    path: 'iaPreview.hintNext',
    full: 'nav.iaPreview.hintNext',
    added: '2026-12-07',
    note: 'IA preview 壳层「新 IA 预览中」提示（★ 开关 title ★）',
  },
  {
    module: 'nav',
    path: 'iaPreview.hintCurrent',
    full: 'nav.iaPreview.hintCurrent',
    added: '2026-12-07',
    note: 'IA preview 壳层「切换到目标 IA」提示（★ 开关 title ★）',
  },
  // ★ nav.group.* 9 键 ＝ 目标信息架构的分组标签（★ 与 iaPreview 同一段导航投影 ★）★
  // ★ 刻意**不含** nav.group.commerce / nav.group.extensions：★ fr 的合法译法就是法语本词 ★
  {
    module: 'nav',
    path: 'group.overview',
    full: 'nav.group.overview',
    added: '2026-12-07',
    note: 'IA preview 分组标签「总览与可观测性」',
  },
  {
    module: 'nav',
    path: 'group.access',
    full: 'nav.group.access',
    added: '2026-12-07',
    note: 'IA preview 分组标签「接入」',
  },
  {
    module: 'nav',
    path: 'group.modelsProviders',
    full: 'nav.group.modelsProviders',
    added: '2026-12-07',
    note: 'IA preview 分组标签「模型与供应商」',
  },
  {
    module: 'nav',
    path: 'group.usageBilling',
    full: 'nav.group.usageBilling',
    added: '2026-12-07',
    note: 'IA preview 分组标签「用量与计费」',
  },
  {
    module: 'nav',
    path: 'group.identity',
    full: 'nav.group.identity',
    added: '2026-12-07',
    note: 'IA preview 分组标签「身份与租户」',
  },
  {
    module: 'nav',
    path: 'group.reliability',
    full: 'nav.group.reliability',
    added: '2026-12-07',
    note: 'IA preview 分组标签「路由与可靠性」',
  },
  {
    module: 'nav',
    path: 'group.security',
    full: 'nav.group.security',
    added: '2026-12-07',
    note: 'IA preview 分组标签「安全与合规」',
  },
  {
    module: 'nav',
    path: 'group.system',
    full: 'nav.group.system',
    added: '2026-12-07',
    note: 'IA preview 分组标签「系统设置」',
  },
  {
    module: 'nav',
    path: 'group.help',
    full: 'nav.group.help',
    added: '2026-12-07',
    note: 'IA preview 分组标签「帮助」',
  },
]

// ── locale 读取（与 parity.test.ts 同法：vm 跑 CommonJS 化的 .ts）─────────
function loadModuleFile(locale: string, moduleName: string): Record<string, unknown> {
  const absPath = join(LOCALES_DIR, locale, `${moduleName}.ts`)
  const code = readFileSync(absPath, 'utf8').replace(/^export default /m, 'module.exports = ')
  const moduleObj: { exports: Record<string, unknown> } = { exports: {} }
  const sandbox = { module: moduleObj }
  vm.createContext(sandbox)
  vm.runInContext(code, sandbox, { filename: absPath })
  return moduleObj.exports
}

/** 取点分路径上的叶子值；取不到返回 undefined。 */
function leaf(obj: unknown, dotted: string): unknown {
  let cur: unknown = obj
  for (const part of dotted.split('.')) {
    if (cur === null || typeof cur !== 'object') return undefined
    cur = (cur as Record<string, unknown>)[part]
  }
  return cur
}

describe('i18n 本地化登记册（新增键必须逐语种本地化）', () => {
  it('登记册本身非空（防空过：门被清空时这条会红）', () => {
    expect(MUST_BE_LOCALIZED.length).toBeGreaterThan(0)
  })

  it('每个登记键在 8 个语种里都存在，且是非空字符串', () => {
    const missing: string[] = []
    for (const reg of MUST_BE_LOCALIZED) {
      for (const locale of LOCALES) {
        const mod = loadModuleFile(locale, reg.module)
        const v = leaf(mod, reg.path)
        if (typeof v !== 'string' || v.trim() === '') {
          missing.push(`${locale}/${reg.module}.${reg.path} → ${JSON.stringify(v)}`)
        }
      }
    }
    expect(missing, `登记键在部分语种缺失/为空（${missing.length}）：\n` + missing.join('\n')).toEqual([])
  })

  it('★ 每个登记键在非英文语种里都不是英文原文的复制（防「ar-SA 填英文」）', () => {
    // 这是本门的核心断言：值必须**在每个语种各自本地化**，
    // 而不是把 en-US 的句子复制过去。en-US 自身是参照系，不参与比较。
    const copies: string[] = []
    for (const reg of MUST_BE_LOCALIZED) {
      const ref = leaf(loadModuleFile(REFERENCE_LOCALE, reg.module), reg.path)
      if (typeof ref !== 'string') continue
      for (const locale of LOCALES) {
        if (locale === REFERENCE_LOCALE) continue
        const v = leaf(loadModuleFile(locale, reg.module), reg.path)
        if (typeof v !== 'string') continue
        if (v === ref) copies.push(`${locale}/${reg.full} 与 en-US 逐字相同：${JSON.stringify(v)}`)
      }
    }
    expect(
      copies,
      `登记键在非英文语种里仍是英文原文（${copies.length}）：\n` + copies.join('\n'),
    ).toEqual([])
  })

  it('★ 每个登记键在非拉丁字母语种里必须含该语种的原生文字（★ 抓「英文＋后缀」这类漏网 ★）', () => {
    // ★ 上一条断言的口径是「与 en-US 逐字相同」⇒ ★ 它**抓不到**「英文多带一个后缀」的值 ★
    //   （★ 实证：ar-SA/nav.iaPreview.badge 曾是 'New IA preview (RTL layout)' ★）。
    // ★ 这条断言换判据：★ 对书写系统与拉丁字母不同的语种 ★
    //   （★ ar-SA／ja-JP／zh-CN／zh-TW ★），★ 值里必须含该语种的原生文字 ★
    //   ⇒ ★ 与 en-US 写成什么样无关 ⇒ ★ 英文改一个字、加一个括号都照样被抓住 ★。
    // ★ 「键不存在」不归这条管：★ 上面第 2 条断言已逐语种查「存在且非空」 ★
    //   （★ 这里的 continue 只跳过「取不到值」的键、★ 而那种键会让第 2 条先红 ★）。
    const offenders: string[] = []
    for (const reg of MUST_BE_LOCALIZED) {
      for (const [locale, nativeScript] of Object.entries(NATIVE_SCRIPT_REQUIRED)) {
        const v = leaf(loadModuleFile(locale, reg.module), reg.path)
        if (typeof v !== 'string') continue
        if (!nativeScript.test(v)) {
          offenders.push(
            `${locale}/${reg.full} 不含该语种原生文字（★ 全是拉丁字母 ⇒ 疑似英文未译 ★）：${JSON.stringify(v)}`,
          )
        }
      }
    }
    expect(
      offenders,
      `登记键在非拉丁字母语种里不含原生文字（${offenders.length}）：\n` + offenders.join('\n'),
    ).toEqual([])
  })
})
