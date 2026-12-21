import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'

// 移动端行点击契约门禁（docs/UI规范/03 §3.3 条款 1/2/5）。
//
// ## 为什么要有门
//
// 03 §3.3 规定「**行 = 详情入口**」，但本仓的实现分**两套**：
//   · 卡片形态：`ResponsiveDataView` → `CardList`，靠 `clickable` + `@row-click`；
//   · 表格形态：桌面 `<tr class="row-click" @click>` —— **compact 下不存在**。
// 而 `ResponsiveDataView` 的 `#table` 插槽**只在桌面渲染**。
// ⇒ 于是「把入口写在 `#table` 里」这个写法，会让 compact 端**静默丢掉**进入详情的路径：
//   不报错、测试全绿、页面照常渲染，只是手机上点不动。
//
// ## 判据：登记表与实测集合**双向相等**
//
// 任何「compact 无入口」的调用点，都必须显式登记，并写清**为什么**可以没有入口：
//   · `NON_NAVIGABLE` —— 本就没有详情目的地（登记即「已确认合格」）；
//   · `KNOWN_GAP`    —— 有详情目的地却没有 compact 入口（**登记即「不合格但已知」**）。
// 两条登记都必须是**具体理由**，不接受空字符串 ——
// 「注册表」若无理由字段，就退化成一张「已知问题清单」的摆设。
//
// ⚠️ 03 §3.3 的门禁描述（「扫 `CardList` 调用点 + `#cards` 插槽两层」）是照参考仓写的，
// 与本仓实际形状**不符**：本仓 `web/src` 里 `#cards` 插槽**零消费者**，
// 卡片全部由 `ResponsiveDataView` 默认渲染。门禁按**本仓实际形状**写。

const ROOT = resolve(process.cwd(), 'src')

/** compact 下确实有进入详情/动作的入口。 */
function hasCompactEntry(tag: string, slots: Set<string>): boolean {
  const clickable = /:clickable\b|clickable=/.test(tag)
  return (clickable && /@row-click\b/.test(tag)) || slots.has('actions') || slots.has('cards')
}

/**
 * 注释剥离口径：块注释 + HTML 注释 + trim 后以 `//` / `*` / `/*` 开头的整行。
 *
 * ★ **必须保持行结构与字符位置不变**（把注释内容替换成等长空格）。
 * 第一版直接 `replace(/\/\*[\s\S]*?\*\//g, '')`，整块注释被删 ⇒
 * **后续所有行号整体前移**，登记表按原文行号写的，于是 13 条断言里 4 条红，
 * 且红的原因是「找不到」而不是「不合格」—— 判量具坏了，不是产品坏了。
 */
function stripComments(src: string): string {
  const blank = (m: string) => m.replace(/[^\n]/g, ' ')
  return src
    .replace(/\/\*[\s\S]*?\*\//g, blank)
    .replace(/<!--[\s\S]*?-->/g, blank)
    .split('\n')
    .map((l) => {
      const t = l.trim()
      return t.startsWith('//') || t.startsWith('*') || t.startsWith('/*') ? blank(l) : l
    })
    .join('\n')
}

function walk(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir)) {
    const full = join(dir, e)
    if (statSync(full).isDirectory()) walk(full, out)
    else if (e.endsWith('.vue')) out.push(full)
  }
  return out
}

interface Site {
  file: string
  line: number
  hasCompactEntry: boolean
  slots: string[]
  /** 该文件是否存在详情目的地（router.push / router.replace）。 */
  fileHasNav: boolean
}

/** 取 `<ResponsiveDataView …>` 起始标签的完整文本（含 `>`），正确处理属性里的花括号。 */
function readTag(src: string, from: number): { tag: string; end: number } {
  let i = from
  let depth = 0
  while (i < src.length) {
    const c = src[i]
    if (c === '{') depth++
    else if (c === '}') depth--
    else if (c === '>' && depth === 0) return { tag: src.slice(from, i + 1), end: i + 1 }
    i++
  }
  return { tag: src.slice(from, i), end: i }
}

function scan(): Site[] {
  const sites: Site[] = []
  for (const file of walk(ROOT)) {
    const raw = readFileSync(file, 'utf8')
    if (file.endsWith('ResponsiveDataView.vue')) continue // 组件自身（文档注释里的示例）
    const src = stripComments(raw)
    if (!src.includes('<ResponsiveDataView')) continue
    const rel = relative(resolve(process.cwd()), file).replace(/\\/g, '/')
    const fileHasNav = /router\.push|router\.replace/.test(src)
    for (const m of src.matchAll(/<ResponsiveDataView\b/g)) {
      const from = m.index! + m[0].length - 1
      const { tag, end } = readTag(src, from)
      const close = src.indexOf('</ResponsiveDataView>', end)
      const body = src.slice(end, close === -1 ? src.length : close)
      const slots = [...body.matchAll(/<template #(\w+)/g)].map((x) => x[1])
      sites.push({
        file: rel,
        // stripComments 保持行结构，故 src 上的偏移与 raw 行号一致
        line: src.slice(0, m.index!).split('\n').length,
        hasCompactEntry: hasCompactEntry(tag, new Set(slots)),
        slots,
        fileHasNav,
      })
    }
  }
  return sites
}

/** 本仓确实没有详情目的地的调用点（登记即「已确认合格」）。 */
const NON_NAVIGABLE: Array<[string, number, string]> = [
  ['src/views/PublicQuoteView.vue', 111, '客户只读报价快照，卡片已展示全部报价字段；公开面不提供内部模型详情目的地，打印为整单操作'],
  // ⚠ 行号锚点：2026-11-23 由  307 改为  314（+7）。
  //   原因：上游「时间范围统一收口」轮（46e169cae / 3e262b7ef 一族）改该文件
  //   （接真实区间 / 换 useRangeDays）⇒ 其后行号整体位移 +7。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  ['src/views/CorrelationsView.vue', 314, '按模型聚合的相关性（rows=resp.by_model，title-key=label）：一行是「模型」的统计，不是某次调用，无详情页'],
  // ⚠ 行号锚点：2026-11-23 由  351 改为  358（+7）。
  //   原因：上游「时间范围统一收口」轮（46e169cae / 3e262b7ef 一族）改该文件
  //   （接真实区间 / 换 useRangeDays）⇒ 其后行号整体位移 +7。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  ['src/views/CorrelationsView.vue', 358, '按策略聚合（resp.by_strategy，title-key=label）：策略是下拉筛选维度，不是可导航实体'],
  // ⚠ 行号锚点：2026-11-23 由  391 改为  398（+7）。
  //   原因：上游「时间范围统一收口」轮（46e169cae / 3e262b7ef 一族）改该文件
  //   （接真实区间 / 换 useRangeDays）⇒ 其后行号整体位移 +7。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  ['src/views/CorrelationsView.vue', 398, '按任务类型聚合（resp.by_task_type，title-key=label）：任务类型同为筛选维度，无落地页'],
  // ⚠ 行号锚点：2026-11-23 由  437 改为  444（+7）。
  //   原因：上游「时间范围统一收口」轮（46e169cae / 3e262b7ef 一族）改该文件
  //   （接真实区间 / 换 useRangeDays）⇒ 其后行号整体位移 +7。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  ['src/views/CorrelationsView.vue', 444, '模型×任务交叉表（modelTaskRows，title-key=card_key）：交叉统计单元，两侧都无详情页'],
  // ⚠ 行号锚点：2026-10-27 第 16 增量（错误出口轮）由 1083 改为 1084。
  //   原因：本轮把错误文案统一接到 src/i18n/errorSurface.ts 的 surfaceError()
  //   ⇒ 该文件的 <script setup> 头部**新增了 1 行 import** ⇒ 其后所有行号整体 +1。
  //   与 QualityCorrelationsView（186→223）、UserProfileView（285/308→286/309）同类。
  ['src/views/FreeDiscoveryView.vue', 1084, '发现流列表，本视图只做发现不做详情'],
  // ⚠ 行号锚点：2026-10-20 由 186 改为 223。
  //   原因：QualityCorrelationsView.vue 在 <script setup> 头部插入了 37 行
  //   （后端把数组字段返成 null 时的边界归一化，见该文件的 normalizeQualityCorrelations
  //   与 docs/audit/2026-10-20-request-logs-session-turns-复核轮.md §5.8），
  //   186 之后的所有行整体后移 37 行 ⇒ 锚点必须跟着走。
  //   本仓同类改键先例：internal/billguard/month_key_test.go（2026-10-13 :126→:145、
  //   2026-10-17 :91→:243）—— 每次都要在登记处写明原因与行数。
  // ⚠ 行号锚点：2026-10-27 第 16 增量（错误出口轮）由 223 改为 224。
  //   原因：本轮把错误文案统一接到 src/i18n/errorSurface.ts 的 surfaceError()
  //   ⇒ 该文件的 <script setup> 头部**新增了 1 行 import** ⇒ 其后所有行号整体 +1。
  //   与 QualityCorrelationsView（186→223）、UserProfileView（285/308→286/309）同类。
  // ⚠ 行号锚点：2026-11-23 由  224 改为  231（+7）。
  //   原因：上游「时间范围统一收口」轮（46e169cae / 3e262b7ef 一族）改该文件
  //   （接真实区间 / 换 useRangeDays）⇒ 其后行号整体位移 +7。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  // ⚠ 行号锚点：2026-12-21（配色审计 C-02 轮）由 231 改为 245（+14）。
  //   原因：该文件在 <script setup> 里**新增了 correlationBadgeStyle()**（14 行）
  //   并把相关系数徽章的底色判定从「内联 :style 写死」改为「逐色取对比度更高者」
  //   —— 审计实测白字压 #eab308 只有 1.92:1 ⇒ 必须逐色判。
  //   ⇒ <ResponsiveDataView> 块起点整体后移 14 行。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口、块内仍无 router.push）⇒ 只重锁行号。
  ['src/views/QualityCorrelationsView.vue', 245, '质量相关性聚合，无单条详情'],
  // ⚠ 行号锚点：2026-11-19 由 286/309 改为 331/354。
  //   原因：444865860（用户会话分析增强轮）在 top_tasks 卡片**之前**插入了
  //   模型使用统计与帮助面板 ⇒ 其后所有行号整体 +45。同日 cf8d7bffe 改 1 行无位移。
  // ⚠ 行号锚点：2026-11-20 由 331/354 改为 426/457；top_tasks 从 NON_NAVIGABLE
  //   **移入 KNOWN_GAP**（见下），并**新登记** 394（projects）。
  //   原因：f5fe7e5cb（users 数字出处轮）+ 6c4da0ae7（员工→项目下钻 L1）在该文件
  //   插入了项目卡块（projects，394）与帮助抽屉 ⇒ top_tasks/top_end_users 整体
  //   后移至 426/457。
  // ⚠ 行号锚点：2026-11-23 由 394 改为 423（+29）。
  //   原因：L11 收口轮（undefined 防护 + 回归门）在该文件 <script setup> 段
  //   **插入了 28 行**（successRateText computed + 其说明注释）⇒ 其后所有行号
  //   整体 +28；**同一轮上游**（时间范围统一收口，`:presets-only="true"`）又在
  //   模板段 313 行附近**加了 1 行** ⇒ 合计 +29
  //   ⇒ 模板段四个 <ResponsiveDataView> 块起点
  //   394/426/457 → **423/455/486**。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  //   ★ 同族先例见本表各处（2026-10-27 / 2026-11-19 / 2026-11-20 均因上游在
  //     <script setup> 头部插行而重锁）。★ 根治方向（未做，登记在 AGENTS.md）：
  //     本表按**行号**锚定 ⇒ 该文件任何增删行都会让它红；改「内容锚点」才谈得
  //     上不漂移（同 internal/rowsguard 的 exemptionAnchorSep 先例）。
  ['src/views/UserProfileView.vue', 477, '画像内嵌的 projects（title-key=project_id）：项目是分组标签，本视图无项目详情页'],
  ['src/views/UserProfileView.vue', 540, '画像内嵌的 top_end_users（title-key=end_user_id）：画像页本身就是终点，无二级详情'],
  // ⚠ 行号锚点：2026-10-27 第 16 增量（错误出口轮）由 282 改为 283。
  //   原因：本轮把错误文案统一接到 src/i18n/errorSurface.ts 的 surfaceError()
  //   ⇒ 该文件的 <script setup> 头部**新增了 1 行 import** ⇒ 其后所有行号整体 +1。
  //   与 QualityCorrelationsView（186→223）、UserProfileView（285/308→286/309）同类。
  // ⚠ 行号锚点：2026-12-07（L408 轮）由 283 改为 282（−1）。
  //   原因：`fb127d4cff`（L402 续／L403「马甲标签 i18n 化」轮）在该文件的
  //   import 段删了 3 行常量导入（MAAS_*_LABELS）、加了 1 行 useEnumLabel 导入
  //   （−2），又在 <script setup> 里加了 1 行 `const enumLabel = useEnumLabel()`
  //   （+1）⇒ 净 −1 ⇒ 其后所有行号整体 −1。
  //   ★ 契约语义未变（账号内嵌表仍无 compact 入口、无二级目的地）⇒ 只重锁行号。
  ['src/views/tenant/MaaSAccountView.vue', 282, '账号内嵌表，无账号详情页'],
  // ⚠ 行号锚点：2026-10-28 **新登记**（此前本视图不在表里 ⇒ 不是行号漂移）。
  //   起因：`eb6f6582d`（分支审计轮）为修「compact-card 覆盖率基线红」，
  //   给本视图接上了 <ResponsiveDataView>（compact 出卡片、桌面 <table> 逐字保留）。
  //   那个调用点只带 `#table` 插槽 ⇒ compact 无入口 ⇒ 本门要求登记，
  //   而**那次改动漏了登记** ⇒ ⇒ 本门在合并后判红（合并带进来的红）。
  //   归属 NON_NAVIGABLE：本文件里 router.push / router.replace 出现 0 次，
  //   路由表也只有 `/tenant/bills`（无账单详情页）⇒ 属「本就没有详情目的地」。
  // ★ 并行会话（a82ebec4f）为**同一个 (文件, 行号)** 独立登记过一次
  //   （月账单行的载荷是账期聚合 period_ym + 合计 ⇒ 无账单详情页 ⇒
  //   与 MaaSAccountView / MaaSUsageView 同族 NON_NAVIGABLE），
  //   两边都推上 origin/main ⇒ 合并时 git **自动合并成功**，
  //   但合并后的登记表里同一 (文件, 行号) 出现了**两条登记** ⇒
  //   ⇒ 登记必须收敛成一条（同一句话不许两份），理由取信息量最大的一份。
  //   ★ 这是【登记表自身重复】的第一个实例 ⇒ 已补断言兜住
  //     （见「登记表自身不得有重复的 (文件, 行号)」那条）——
  //     此前登记集收进 `Set` 会被去重 ⇒ 重复项对既有断言**完全不可见**。
  // ⚠ 行号锚点：2026-11-25 由 125 改为 128（+3）。
  //   原因：DailyReconciliationPanel 接入轮在该文件的 <template> 头部插入了 3 行
  //   （PageBackLink + DailyReconciliationPanel 三行）⇒ 其后行号整体 +3。
  //   ★ 契约语义未变（月账单内嵌表仍无 compact 入口、无二级目的地）⇒ 只重锁行号。
  ['src/views/tenant/MaaSBillsView.vue', 128, '月账单内嵌表（账期聚合行，title-key=period_ym）：/tenant/bills 无账单详情页，本视图无二级目的地'],
  // ⚠ 行号锚点：2026-10-27 第 16 增量（错误出口轮）由 354 改为 355。
  //   原因：本轮把错误文案统一接到 src/i18n/errorSurface.ts 的 surfaceError()
  //   ⇒ 该文件的 <script setup> 头部**新增了 1 行 import** ⇒ 其后所有行号整体 +1。
  //   与 QualityCorrelationsView（186→223）、UserProfileView（285/308→286/309）同类。
  // ⚠ 行号锚点：2026-11-23 由  355 改为  356（+1）。
  //   原因：上游「时间范围统一收口」轮（46e169cae / 3e262b7ef 一族）改该文件
  //   （接真实区间 / 换 useRangeDays）⇒ 其后行号整体位移 +1。
  //   ★ 契约语义未变（仍是同一批块、同样无 compact 入口）⇒ 只重锁行号。
  // ⚠ 行号锚点：2026-11-27（三级配额制 P1-a 轮）由 359 改为 458（+99）。
  //   原因：该轮在 stat-cards 与柱状趋势卡之间插入了 9 项统计卡栅格与
  //   ModelTrendChart 折线图两个块（含 script 侧 state/loader）⇒ 其后行号整体 +99。
  //   ★ 契约语义未变（账本内嵌表仍无 compact 入口、无二级目的地）⇒ 只重锁行号。
  // ⚠ 行号锚点：2026-12-07（L408 轮）由 458 改为 459（+1）。
  //   原因：`fb127d4cff`（L402 续／L403「马甲标签 i18n 化」轮）在该文件的
  //   import 段删了 1 行常量导入（MAAS_LEDGER_TYPE_LABELS）、加了 1 行
  //   useEnumLabel 导入（净 0），又在 <script setup> 里加了 1 行
  //   `const enumLabel = useEnumLabel()`（+1）⇒ 净 +1 ⇒ 其后行号整体 +1。
  //   ★ 契约语义未变（账本内嵌表仍无 compact 入口、无二级目的地）⇒ 只重锁行号。
  ['src/views/tenant/MaaSUsageView.vue', 459, '用量内嵌表，无用量详情页'],
  // ⚠ 行号锚点：2026-10-27 第 16 增量（错误出口轮）由 207 改为 208。
  //   原因：本轮把错误文案统一接到 src/i18n/errorSurface.ts 的 surfaceError()
  //   ⇒ 该文件的 <script setup> 头部**新增了 1 行 import** ⇒ 其后所有行号整体 +1。
  //   与 QualityCorrelationsView（186→223）、UserProfileView（285/308→286/309）同类。
  ['src/views/tenant/TenantModelsView.vue', 208, '租户模型内嵌表，无详情页'],
]

/** 有详情目的地、但 compact 没有入口 —— **不合格但已知**，等产品裁决。 */
const KNOWN_GAP: Array<[string, number, string]> = [
  [
    'src/views/ApprovalListView.vue',
    // ⚠ 行号锚点：2026-10-25 由 451 改为 452。
    //   原因**不是**「后来插了一行」—— `git blame` 显示本视图的
    //   `<ResponsiveDataView>` 自 8f819d104（2026-10-04 落库）起就在 452 行，
    //   结构至今未变；⇒ 是当初**登记时手误**（把 `<ResponsiveDataView` 当成
    //   0-based 或按上一行注释数），把 452 写成了 451。
    //   ⇒ 后果：本门同时报「未登记 452」与「451 在源码里找不到了」两条红。
    //   （本仓同类改键先例：QualityCorrelationsView.vue 186→223，见 NON_NAVIGABLE 注释。）
    452,
    '详情目的地 /admin/approvals/:request_id 存在，但 viewDetail 两个调用点都写在 #table 插槽里；'
      + '该视图只传 #table ⇒ compact 卡片无任何入口。修法涉及桌面行是否整行可点（行内有 ✕ 拒绝等写操作），属产品裁决。',
  ],
  [
    'src/views/UserProfileView.vue',
    // ⚠ 行号锚点：2026-11-20 由 NON_NAVIGABLE 331 改挂 KNOWN_GAP 426。
    //   原因：6c4da0ae7（员工→任务逐层下钻轮）给 top_tasks 加了 goTask 行点击
    //   （员工 → 任务 → 会话 的任务层入口）——但入口按钮写在 **#table 插槽内**
    //   （el-button link，桌面表格列里）⇒ compact 卡片形态依旧无任何入口，
    //   而文件里已存在 router.push ⇒ 按门语义不再满足 NON_NAVIGABLE（其前提
    //   是「文件无详情目的地」）⇒ 移入 KNOWN_GAP 登记「有目的地、compact 无入口」。
    //   修法 = 给 ResponsiveDataView 的 compact 卡片头/行补点击入口，属 UI 迭代项。
    // ⚠ 行号锚点：2026-11-23 由 426 改为 455（+29）。
    //   原因：L11 收口轮在该文件 <script setup> 段插入了 28 行
    //   （successRateText computed + 说明注释），同一轮上游又在模板段 +1 行
    //   ⇒ 其后行号整体 +29。
    //   ★ 契约语义未变（top_tasks 仍是「有目的地、compact 无入口」）⇒ 只重锁行号。
    509,
    '详情目的地 /admin/session-analytics/tasks/:id 存在（goTask 行点击，2026-11-20 逐层下钻轮），'
      + '但入口只写在 #table 插槽的列按钮里 ⇒ compact 卡片无入口（与 ApprovalListView 同型）。',
  ],
]

const key = (f: string, l: number) => `${f}:${l}`
const sites = scan()

describe('03 §3.3 移动端行点击契约', () => {
  it('登记表与实测集合双向相等', () => {
    const measured = new Set(sites.filter((s) => !s.hasCompactEntry).map((s) => key(s.file, s.line)))
    const registered = new Set([...NON_NAVIGABLE, ...KNOWN_GAP].map(([f, l]) => key(f, l)))

    const unregistered = [...measured].filter((k) => !registered.has(k)).sort()
    const stale = [...registered].filter((k) => !measured.has(k)).sort()

    expect(
      unregistered,
      `这些调用点 compact 无入口但**未登记**（要么补入口，要么登记理由）：\n  ${unregistered.join('\n  ')}`,
    ).toEqual([])
    expect(
      stale,
      `登记表里有**已不成立**的调用点 —— 要么该处已具备 compact 入口（缺陷已修，未销账），要么行号漂移/文件已改名：\n  ${stale.join('\n  ')}`,
    ).toEqual([])
    expect(measured.size, '实测集合大小变化时务必复核上面两条的输出').toBe(registered.size)
  })

  /**
   * ★ 登记表**自身**不得有重复的 (文件, 行号)。
   *
   * 为什么要单列一条（★ 这是本门自己的盲区，不是新增的规约）：
   * 上面那条「双向相等」把登记集收进 `Set`，而 `Set` 会**去重** ⇒
   * 同一个 (文件, 行号) 被登记两次时：
   *   · `registered.size` 不变 ⇒ `measured.size === registered.size` 照常绿；
   *   · `unregistered` / `stale` 都是集合差 ⇒ 照常绿；
   *   · 「每条登记都必须写明理由」把同一条跑两遍 ⇒ 照常绿；
   *   · 「NON_NAVIGABLE 的每一项…」也是逐条遍历 ⇒ 照常绿。
   * ⇒ **重复登记对既有断言完全不可见** —— 门全绿，但登记表已经脏了。
   *
   * 第一个实例（2026-10-28 实测）：并行会话与本会话**各自**为
   * `src/views/tenant/MaaSBillsView.vue:125` 登记了一条（同一行号、两条理由），
   * 两边都推上 origin/main ⇒ `git merge` **自动合并成功、零冲突** ⇒
   * 合并后的登记表里同一 (文件, 行号) 出现两条 ⇒ 而门全绿 ⇒
   * ★ 「git 合干净了」≠「语义合干净了」；★ 「门全绿」≠「登记表是干净的」。
   *
   * 为什么重复本身是缺陷（而不只是冗余）：
   *   ① 两条理由会**各自漂移**（后来只改一条 ⇒ 登记理由与事实脱节）；
   *   ② 行号漂移时要改**两处**，漏改一处就留下一个「看似已登记、实则对不上」的幽灵；
   *   ③ 按行号查登记表会看到两条 ⇒ 「这条到底登记了几次」变成不确定问题；
   *   ④ 跨表重复（同一行号既在 NON_NAVIGABLE 又在 KNOWN_GAP）会把
   *      「已确认合格」与「不合格但已知」两个互斥结论同时挂在同一处。
   */
  it('登记表自身不得有重复的 (文件, 行号)', () => {
    const seen = new Map<string, number>()
    for (const [f, l] of [...NON_NAVIGABLE, ...KNOWN_GAP, ...ASYMMETRY]) {
      const k = key(f, l)
      seen.set(k, (seen.get(k) ?? 0) + 1)
    }
    const dup = [...seen.entries()].filter(([, n]) => n > 1).map(([k, n]) => `${k} × ${n}`)
    expect(
      dup,
      `登记表里有重复的 (文件, 行号)：\n  ${dup.join('\n  ')}\n`
        + '  ⇒ 收敛成一条（理由取信息量最大的一份）；★ 注意：git 自动合并成功不代表语义合干净',
    ).toEqual([])
  })

  it('每条登记都必须写明理由（拒绝空理由的走过场）', () => {
    for (const [f, l, why] of [...NON_NAVIGABLE, ...KNOWN_GAP]) {
      expect(typeof why, `${key(f, l)} 缺少理由`).toBe('string')
      expect(why.trim().length, `${key(f, l)} 的理由是空的`).toBeGreaterThan(8)
    }
  })

  /**
   * ⚠️ 这条判据是**粗判据**：它只验「该文件里还有 `router.push`」，
   * 验不出「还是不是同一个目的地」——
   * `ApprovalListView` 有两处 `router.push`（`/admin/approvals/:id` 与
   * `/admin/approval-config`），只摘掉前者这条判据仍绿。
   * 变异台账 M6 因此必须摘掉**全部** `router.push` 才能转红（已实测）。
   * 真正把住「同一个目的地」的是登记条目里写下的目标路径与理由文本（人工核对项）。
   * 不把它写成更严的形式，是因为要让判据识破「目标换了一个 push」，
   * 就得把目标路径做成结构化字段并做跨行匹配 —— 收益不抵漂移成本。
   */
  it('KNOWN_GAP 的每一项，其文件必须真的有详情目的地（缺口已修则本门转红）', () => {
    for (const [f, l] of KNOWN_GAP) {
      const site = sites.find((s) => s.file === f && s.line === l)
      expect(site, `${key(f, l)} 在源码里找不到了`).toBeTruthy()
      expect(site!.fileHasNav, `${key(f, l)} 文件里已无 router.push ⇒ 缺口可能已修，请销账`).toBe(true)
    }
  })

  it('NON_NAVIGABLE 的每一项，其文件不得有详情目的地（有了就该给入口）', () => {
    // ★ 块作用域精确化（2026-11-20）：UserProfileView 在 6c4da0ae7（员工→任务
    //   逐层下钻轮）引入 goTask 的 router.push —— push 属于 top_tasks 块专用，
    //   同文件的 projects / top_end_users 块仍无任何目的地。文件级粗判据会把
    //   这两个无辜块也判红（这正是本判据注释里自认的粒度局限的实例化）。
    //   ⇒ 判定改为：文件级 push 存在时，回退到「登记块作用域内（起始标签起
    //   至下一 <ResponsiveDataView 或文件尾）无 router.push」——块内无目的地
    //   即满足 NON_NAVIGABLE 语义；块内出现 push 则仍红（真有了就该给入口）。
    for (const [f, l] of NON_NAVIGABLE) {
      const site = sites.find((s) => s.file === f && s.line === l)
      expect(site, `${key(f, l)} 在源码里找不到了`).toBeTruthy()
      if (!site!.fileHasNav) continue
      // 文件级 push 在场 ⇒ 收窄到本块作用域复核
      const raw = stripComments(readFileSync(site!.file.startsWith('src/') ? resolve(process.cwd(), site!.file) : site!.file, 'utf8'))
      const startIdx = raw.split('\n').slice(0, site!.line - 1).join('\n').length
      const nextBlock = raw.indexOf('<ResponsiveDataView', startIdx + 1)
      const scope = raw.slice(startIdx, nextBlock === -1 ? raw.length : nextBlock)
      const blockHasNav = /router\.push|router\.replace/.test(scope)
      expect(
        blockHasNav,
        `${key(f, l)} 块作用域内已有 router.push ⇒ 该块真的有了详情目的地，请改挂入口或移入 KNOWN_GAP`,
      ).toBe(false)
    }
  })
})
// ─────────────────────────────────────────────────────────────────────────
// 块级「同一意图」判据（10 §4.6.38）
//
// ★ 作用域必须是 **ResponsiveDataView 块**，不能是文件。
//   `TenantDashboardView` 同一文件里有两个列表：模型行（裸表格，`showModelDetail`
//   就地展开）与详情卡里的请求行（`@row-click` → /request-logs）。
//   按文件比对会把这两个不同实体当成一对 ⇒ 报假阳性。
//
// ★ 比对的是**目的地**，不是**函数名**。
//   `onCardClick` 与 `viewSession` 名字不同但转调同一函数，是合法的包装；
//   名字相同也未必同意图。所以判据接受两种形态：
//     ① 卡片处理函数就是表格那个；
//     ② 卡片处理函数的函数体里调用了表格那个（1 级转调）。
// ─────────────────────────────────────────────────────────────────────────

interface Block {
  file: string
  line: number
  cardHandler: string | null
  tableHandlers: string[]
}

/** 函数基名：`foo(a.b(c))` → `foo` */
function baseName(h: string): string {
  return h.trim().split('(')[0].replace(/^.*\./, '').trim()
}

/** 卡片处理函数的函数体（1 级转调用）。取不到返回 null。 */
function fnBody(src: string, name: string): string | null {
  const m = new RegExp(`function\\s+${name}\\s*\\([^)]*\\)\\s*\\{([\\s\\S]*?)\\n\\}`).exec(src)
  return m ? m[1] : null
}

function scanBlocks(): Block[] {
  const out: Block[] = []
  for (const file of walk(ROOT)) {
    if (file.endsWith('ResponsiveDataView.vue')) continue
    const rel = relative(resolve(process.cwd()), file).replace(/\\/g, '/')
    const src = stripComments(readFileSync(file, 'utf8'))
    if (!src.includes('<ResponsiveDataView')) continue
    for (const m of src.matchAll(/<ResponsiveDataView\b/g)) {
      const { tag, end } = readTag(src, m.index! + m[0].length - 1)
      const close = src.indexOf('</ResponsiveDataView>', end)
      const body = src.slice(end, close === -1 ? src.length : close)
      const rc = /@row-click="([^"]+)"/.exec(tag)
      const trs = [...body.matchAll(/<tr\b[^>]*?@click="([^"]+)"/gs)].map((x) => x[1])
      if (!rc && trs.length === 0) continue
      out.push({
        file: rel,
        line: src.slice(0, m.index!).split('\n').length,
        cardHandler: rc ? rc[1] : null,
        tableHandlers: trs,
      })
    }
  }
  return out
}

const blocks = scanBlocks()

/**
 * 「卡片可点、桌面表格行不可点」的不对称 —— 需逐条登记。
 *
 * `TenantDashboardView` 是**当前唯一**一条，且它其实是可辩护的：
 * compact 的行点击跳 `/request-logs`，而桌面页脚 `detailFooterLogs`
 * 本来就是同一个目标的 `RouterLink`。条款 1 要求「桌面行不可点则 compact
 * 也不得凭空造出第二条导航」—— 这里是同一目的地，只是入口位置不同。
 * **不擅自改桌面行为**，登记待裁决。
 */
const ASYMMETRY: Array<[string, number, string]> = [
  [
    'src/views/TenantDashboardView.vue',
    // ⚠ 行号锚点：2026-10-25 由 716 改为 717。
    //   与 KNOWN_GAP 同源：登记时手误少算一行，不是后来插了行 ——
    //   `git blame` 显示本视图的 `<ResponsiveDataView>` 自 8f819d104
  // ⚠ 行号锚点：2026-10-27 第 16 增量（错误出口轮）由 717 改为 718。
  //   原因：本轮把错误文案统一接到 src/i18n/errorSurface.ts 的 surfaceError()
  //   ⇒ 该文件的 <script setup> 头部**新增了 1 行 import** ⇒ 其后所有行号整体 +1。
  //   与 QualityCorrelationsView（186→223）、UserProfileView（285/308→286/309）同类。
    //   （2026-10-04 落库）起就在 717 行，结构至今未变。
    // ⚠ 行号锚点：2026-11-23 由 718 改为 719（+1）。
    //   原因：上游「时间范围统一收口」轮（3e262b7ef 一族）给该文件
    //   （换 useRangeDays / 加 :presets-only）⇒ 其后行号整体位移 +1。
    //   ★ 契约语义未变（仍是「详情块：卡片可跳、桌面 tr 无 @click」的不对称）⇒ 只重锁行号。
    719,
    '详情块：卡片 clickable 跳 /request-logs，桌面 detail-table 的 <tr> 无 @click。'
      + '桌面页脚 detailFooterLogs 本就是同一目标的 RouterLink ⇒ 同目的地、不同入口位置。'
      + '是否让桌面行也整行可点属产品裁决，未擅自改。',
  ],
]

describe('块级「同一意图」（03 §3.3 条款 1）', () => {
  it('两种形态都在时：卡片处理函数必须就是表格那个，或 1 级转调它', () => {
    const bad: string[] = []
    for (const b of blocks) {
      if (!b.cardHandler || b.tableHandlers.length === 0) continue
      const card = baseName(b.cardHandler)
      const tables = b.tableHandlers.map(baseName)
      if (tables.includes(card)) continue
      const raw = readFileSync(resolve(process.cwd(), b.file), 'utf8')
      const body = fnBody(stripComments(raw), card)
      const delegates = body !== null && tables.some((t) => new RegExp(`\\b${t}\\s*\\(`).test(body))
      if (!delegates) {
        bad.push(`${key(b.file, b.line)}：卡片=${card}，表格=${tables.join('/')}（既非同函数也未转调）`)
      }
    }
    expect(bad, `卡片与表格指向不同意图：\n  ${bad.join('\n  ')}`).toEqual([])
  })

  it('★ 桌面表格行可点、卡片却不可点 ⇒ 必须登记（compact 会丢掉这个入口）', () => {
    const offenders: string[] = []
    for (const b of blocks) {
      if (!b.cardHandler && b.tableHandlers.length > 0) offenders.push(key(b.file, b.line))
    }
    const registered = new Set(ASYMMETRY.map(([f, l]) => key(f, l)))
    const unknown = offenders.filter((k) => !registered.has(k))
    expect(
      unknown,
      `这些块桌面行可点但卡片不可点，compact 会丢掉该入口（LogsTab 同款）：\n  ${unknown.join('\n  ')}`,
    ).toEqual([])
  })

  it('ASYMMETRY 登记与实测双向相等，且理由不得空洞', () => {
    const cardOnly = blocks.filter((b) => b.cardHandler && b.tableHandlers.length === 0)
    const measured = new Set(cardOnly.map((b) => key(b.file, b.line)))
    const registered = new Set(ASYMMETRY.map(([f, l]) => key(f, l)))
    expect([...measured].filter((k) => !registered.has(k)), '未登记的不对称').toEqual([])
    expect([...registered].filter((k) => !measured.has(k)), '已不成立的登记（桌面已补 @click？）').toEqual([])
    for (const [f, l, why] of ASYMMETRY) {
      expect(why.trim().length, `${key(f, l)} 的理由是空的`).toBeGreaterThan(20)
    }
  })
})
