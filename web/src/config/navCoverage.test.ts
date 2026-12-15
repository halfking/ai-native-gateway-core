/**
 * navCoverage — 菜单可达性守卫（R85-C P1 配套）
 *
 * ## 为什么要有这道门
 *
 * 2026-10-01 R85 审计发现：后端 `/api/admin/session-analytics` 三端点与真库
 * `session_dim`（121 万行）均已就绪，但 `router.ts:257-258` 的
 * `/admin/session-analytics/users` 及其子路由**没有任何菜单入口**，只能手敲 URL。
 * 8 个语种的 `nav.item.sessionAnalytics` 文案**早已存在**却零引用 —— 典型的
 * 「可交付未交付」。
 *
 * 更糟的是 `appNav.test.ts` 21/21 全绿却**一行业务都没守**（全测可见性逻辑，
 * 无 labelKey×语种断言、无菜单↔路由断言）。本门补上这个缺口。
 *
 * ## 判据的语义（重要：不要改回「只看菜单」）
 *
 * 「孤儿路由」= **既没有菜单入口，也没有任何视图内的导航链接指向它**。
 *
 * 第一版只按菜单前缀匹配，得出 46 条「孤儿」——那是**代理量不是语义量**：
 * `/request-detail/:requestId`、`/admin/sessions/:id`、`/admin/approvals/:id`
 * 这类详情页本来就不该有菜单项，它们由列表页内部跳转到达。
 * 收紧为「菜单可达 **或** 视图内导航可达」后才落到真实的 17 条。
 *
 * 判定「视图内可达」要求路径字面量出现在**导航上下文**中
 * （`to=` / `:to=` / `href=` / `router.push` / `router.replace` / `$router` /
 * `window.location`）的同一行 —— 仅仅在 API 调用或注释里出现该字符串**不算**
 * （第一版就是栽在这里，把 5 条真孤儿判成了可达）。
 *
 * @see docs/全面审计v3/2026-10-01/59-R85-三域审计本体与主代理重新定级.md §3
 */

import { describe, it, expect } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const srcRoot = join(here, '..')

const readSrc = (rel: string) => readFileSync(join(srcRoot, rel), 'utf8')

/**
 * 已知孤儿路由登记处。
 *
 * 每条必须写**具体**理由（≥ 20 字符且含可核对的细节）——沿用 `internal/metricguard`
 * 的教训：白名单里写「同上」等于没有约束。
 *
 * 白名单条目失效（router 里已删）会让门转红 —— 否则白名单会腐烂成一张
 * 「什么都豁免」的废纸，门对已修复项失去约束。
 */
const KNOWN_ORPHANS: Record<string, string> = {
  '/marketplace': 'PluginMarketplace 为预览深链，MarketplaceList 使用占位数据，后端 LLM_GATEWAY_MARKETPLACE_ENABLED 默认关闭，暂不提供生产菜单入口',
  '/admin/self-update': '2026-12-07 IA 合并轮：自更新并入 /customer/update-activate（本地安装面板嵌在该页 #self-update 锚点），本路径改为纯 redirect 供旧书签兼容，无 component；按 Phase B 决策系统设置不再单列独立菜单项，故不挂 appNav',
  '/admin/analytics/:dimension/:id': '2026-11-21 审计轮登记：运营看板详情分析页（822c9cc78），仅由运营看板列表行点击深链进入（AnalyticsCrossTable 行点击 / board.operational.more），不是菜单入口，故不挂 appNav',
 '/operations/price-compare': '2026-11-19 合并轮：重定向到 /model-pricing（原价格对比分析页并入，收藏链接兼容），无 component；不占菜单项',
  '/forbidden': '403 页面，仅由路由守卫在无权限时跳转进入，不应出现在菜单',
  '/routing': '纯 redirect 路由（→ /routing-v2?tab=resolve），无 component；供旧书签兼容，不占菜单项',
  '/maintain/:pathMatch(.*)*': 'ai-native-maintain SPA 的同源子路径兜底；由 appNav 的 external 入口整体进入，非单条菜单项',
  '/maintain-host/:pathMatch(.*)*': 'LGG-1 新 IA 壳内嵌 maintain SPA（2026-12-07）：菜单仍宣传 /maintain/*；宿主路由无独立菜单入口 ⇒ 静态扫描判孤儿',
  '/:pathMatch(.*)*': 'vue-router 404 兜底路由，匹配一切未命中路径；按设计永不可从菜单到达',
  '/free-pool': '2026-11-02 S0 归档：菜单改指 https://freellm.itestu.cn；路由暂留深链/回滚',
  '/free-discovery': '2026-11-02 S0 归档：菜单改指 https://freellm.itestu.cn；路由暂留深链/回滚',
  '/catalog': '遗留目录页，appNav 无对应项；R85 未确认是否仍有消费者',
  '/customer/activate': '租户门户独立入口（customer 域），与控制台菜单是两套导航',
  '/customer/agreement': '租户门户独立入口（customer 域），与控制台菜单是两套导航',
  '/customer/site': '租户门户独立入口（customer 域），与控制台菜单是两套导航',
  '/dev/waterfall-preview': '开发期瀑布图预览页，刻意不暴露给生产菜单导航；仅供本地调试时手敲 URL 进入',
  '/dev/live-topology-preview': '开发期实时拓扑夹具预览页（同 /dev/waterfall-preview 的做法）：无登录态/无真实 SSE 时肉眼验收拓扑动效与排版，生产构建不注册该路由',
  '/dev/live-request-preview/:requestId': '开发期请求详情全页的免登录别名（配套 /dev/live-topology-preview 的肉眼验收）：生产构建不注册，仅 DEV 手敲 URL 验证详情排版；生产路径 /live/request/:id 保持 requiresAuth',
  '/maas/account': 'MaaS 门户独立入口（maas 域），由 /maas/models 进入',
  '/maas/models': 'MaaS 门户独立入口（maas 域），与控制台菜单是两套导航',
  '/maas/orders/:id': 'MaaS 门户子页，由 /maas/orders 内部跳转',
  '/maas/pricing': 'MaaS 门户独立入口（maas 域），与控制台菜单是两套导航',
  '/maas/usage': 'MaaS 门户子页，由 /maas/models 内部跳转',
  '/system-monitor': '已折叠进 /dashboard?tab=selfcheck（见 appNav.ts 2026-09-07 注释自证）',
  '/routing-decisions': 'R85 判 P3：路由决策页可交付未挂菜单，待产品确认归属后挂载',
  '/routing/overrides/audit': 'R85 判 P3：路由覆写审计页可交付未挂菜单，待产品确认归属后挂载',
  '/quality-correlations': 'R85 判 P3：质量关联页可交付未挂菜单，待产品确认归属后挂载',
  '/admin/output-compliance': 'R85 判 P3：输出合规页可交付未挂菜单，待产品确认归属后挂载',
  '/admin/usage': 'R85 判 P3：用量成本页可交付未挂菜单，R84 已证与 report-rollup 数字不同源',
  '/admin/usage-enhanced': '2026-10-21 审计轮按同族先例登记：用量增强分析页与 /admin/usage 同属 super_admin 档、同源 5 个 usage 端点，菜单归属与 /admin/usage 一并待产品确认后挂载；本轮只修契约不擅自改菜单',
  // ── 2026-10-25 登记：5 条 admin 档独立深链页（批 158b–204 交付）──
  //   共同事实（逐条核过）：router.ts 有定义、全仓 grep router.push / router-link
  //   **无任何站内入口**、且都不在 appNav.ts ⇒ 判为「菜单外深链页」。
  //   与 /admin/usage-enhanced 同族：菜单归属待产品确认后挂载，
  //   本轮只登记契约，**不擅自改菜单**（改菜单 = 改产品信息架构）。
  '/admin/ops-overview': '运维总览（批 158e，12 路 payload 卡片布局）：router 自证「与 appNav 的 maintain SPA 平级、web/ 内部独立深链」；super_admin 档，菜单归属待产品确认后挂载',
  '/admin/subscription-tiers': '订阅层级（批 200）：P5 跨仓 license-authority 独立服务、nginx 反代 /api/admin/tiers；与控制台菜单是两套导航，不由 appNav 承载',
  '/admin/request-actions/:id': '请求动作时间线（批 203，Redis LIST by request_id）：super_admin 档带参深链页（:id），全仓无站内入口 ⇒ 独立深链，菜单归属待产品确认后挂载',
  '/admin/storage-and-log-config': '存储与日志配置（批 204，3 段只读摘要）：其子视图 StorageConfig / FilesystemMaintenance / LogManagement 全在 DataLifecycleView 父视图下，本路由是独立深链入口',
  // ── 2026-11-16 登记：随 plugin-architecture 合并进入 router.ts 的插件配置页 ──
  //   事实（逐条核过）：router.ts:345 注册了 /admin/plugin-settings（super_admin 档，
  //   视图 PluginSettingsPage，2026-11-15 随「插件提供商配置：Native/Casdoor 切换」
  //   进入），但 appNav.ts 无对应菜单项、视图内也无站内导航链接 ⇒ 判为孤儿路由。
  //   该路由由并发会话的 WIP 快照提交 3f7f0dd5c 带入（同一提交还带入了不可编译的
  //   JSX 片段），属尚未定归属的新功能页 ⇒ 按本组既有 P3 口径登记，
  //   **不擅自改菜单**（改菜单 = 改产品信息架构，需属主裁决挂到哪个组）。
  '/admin/plugin-settings': '插件提供商配置（Native/Casdoor 切换）：super_admin 档深链页，由并发会话 WIP 快照 3f7f0dd5c 带入 router.ts:345，尚未挂菜单入口；菜单归属待产品确认后挂载',
  // ── 2026-11-23 登记：W2-Q2 团队层级管理（W2-Q2 团队层级预算管理）──
  //   事实（逐条核过）：router.ts 注册了 /admin/teams（路由名 team-list，视图 TeamListView）
  //   与 /admin/teams/:id（路由名 team-detail，视图 TeamDetailView）；appNav.ts 无任何
  //   teams 菜单项（该文件本轮由并发会话在改，本切片不得触碰）。
  //   详情页 /admin/teams/:id 由列表页的**路径字面量** `/admin/teams/${teamId}` 到达
  //   ⇒ 判据能识别 ⇒ 不算孤儿，故不登记。
  //   列表页 /admin/teams 只被详情页的**命名路由** team-list 指回（navCoverage 的判据
  //   只识别路径字面量，识别不到命名路由）⇒ 按本门判据它是孤儿路由 ⇒ 登记，
  //   菜单归属待产品确认后挂载（与 /admin/plugin-settings 同族口径）。
  '/admin/teams': 'W2-Q2 团队层级管理列表页（2026-11-23 接入 router.ts，路由名 team-list，视图 TeamListView）：appNav.ts 本轮由并发会话在改、未挂菜单入口；详情页返回按钮用命名路由 team-list 指回本页（navCoverage 判据只识别路径字面量）⇒ 判为孤儿路由，菜单归属待产品确认后挂载',
  // ── 2026-12-02 会话分析弹窗选择器轮（owner 指令）──
  //   事实：owner 指令「原菜单中的『会话分析中心』需要移除，对应的页面没有意义」
  //   ⇒ appNav 删掉 /admin/session-analytics/users 菜单项（唯一入口归一为
  //   /admin/session-analytics/users/overview 整合页，本轮同名「会话分析」）。
  //   路由与 UserProfileListView 页面**保留**（直链可达：用户画像列表能力
  //   未下线，SessionStatsPanel.vue:191 的「查看更多」仍在链入）⇒ 按本门
  //   判据（菜单 ∪ 其它视图导航）它本不算孤儿 —— 但菜单项删除后 navCovers
  //   不再覆盖该前缀，恰因 SessionStatsPanel 的链接兜底才判可达；
  //   本条登记是**双保险**：若将来该视图链接也消失，门仍指向这里的处置口径
  //   （菜单归一整合页，不回加列表页菜单项），防止有人「顺手」把菜单加回来。
  '/admin/session-analytics/users': '2026-12-02 会话分析弹窗选择器轮（owner 指令）：「会话分析中心」菜单项移除（对应页面没有意义），唯一入口归一整合页 /admin/session-analytics/users/overview；路由与用户画像列表页保留（直链/SessionStatsPanel 链接可达），只删菜单宣传；登记防止菜单项被顺手加回',
  // ── 2026-12-06 登记：P2-4 插件页 iframe 宿主 ──
  //   事实（逐条核过）：/plugins-host/:pluginId/:pagePath(.*) 由本日 P2-4 轮注册
  //   （router.ts，视图 PluginMount，docs/architecture/plugin-ui-runtime.md）。
  //   它的入口**不是静态菜单项**，而是运行期的插件导航条目：
  //   /api/v1/plugin-nav 返回的 page_type='data' 条目经
  //   remoteNavToNavItems（appNav.ts）把 route_url 的 /plugins/ 段映射成
  //   /plugins-host/ ⇒ navCoverage 的静态扫描判据识别不到运行期条目 ⇒ 判孤儿。
  //   形态正确性由 appNav.test.ts 的「iframe host form」形态门钉住。
  '/plugins-host/:pluginId/:pagePath(.*)': 'P2-4 插件页 iframe 宿主（2026-12-06，docs/architecture/plugin-ui-runtime.md）：入口是运行期插件导航条目（/api/v1/plugin-nav 的 data 页经 remoteNavToNavItems 映射 /plugins/→/plugins-host/），静态扫描识别不到 ⇒ 判孤儿；形态由 appNav.test.ts 形态门钉住',
}

/** 扫描器不得腐化：路由数掉到这个量级说明解析正则坏了（沿用 metricguard「声明数<100 即红」）。 */
const MIN_ROUTER_PATHS = 80
const MIN_NAV_PATHS = 40

/**
 * 判据：一条路由是「孤儿」当且仅当 —— **既无菜单入口，也没有任何其它视图的
 * 导航链接指向它**。
 *
 * ## 三版判据的取舍记录（别改回前两版）
 *
 * **v1 只看菜单** → 报 46 条「孤儿」。那是**代理量不是语义量**：
 * `/request-detail/:requestId`、`/admin/sessions/:id` 这类详情页本就不该有菜单项，
 * 它们由列表页内部跳转。噪音太大 ⇒ 门会被当噪音关掉，比没有门更糟。
 *
 * **v2 无参数顶层页必须有菜单** → 降到 13 条，但**方向反了地制造假阳性**：
 * `/correlations`、`/routing/overrides`、`/admin/approvals` 都是无参数页，
 * 却由各自的父页面内部跳转到达。切分不紧。
 *
 * **v3 传递闭包**（沿 router.push 逐跳展开）→ 方向对，但**静态追不动**：
 * 链接目标常是模板字面量（`/x/users/${owner}`）与运行期拼接。
 *
 * **v4 = 菜单覆盖 ∪ 视图内链接，但排除「自我背书」**（本版）。
 * v1 的唯一真缺陷是**环形 vouch**：`UserProfileListView.vue` 里的
 * `router.push('/admin/session-analytics/users/${owner}')` 让列表页的**子树**
 * 给自己背书，于是「删掉菜单入口」这个真实回归**门是绿的**（变异 M1 未变红）。
 * 修法只需一句话：**判定某路由时，忽略它自己那个视图文件里的链接**。
 * 这样 `/admin/session-analytics/users` 回到孤儿（正确），
 * 而 `/correlations`（由 RoutingView 这个**别的**文件链入）仍算可达（也正确）。
 */
const NAV_CONTEXT = /(to=|:to=|href=|router\.push|router\.replace|\$router|window\.location)/

function collectSourceFiles(dir: string, acc: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    if (entry === 'node_modules' || entry.startsWith('.')) continue
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) collectSourceFiles(full, acc)
    else if (/\.(ts|vue)$/.test(entry) && entry !== 'router.ts') acc.push(full)
  }
  return acc
}

const routerSrc = readSrc('router.ts')
const navSrc = readSrc('config/appNav.ts')
// 同时剥掉 query 与 hash：视图里常见 :to="`/routing/overrides#${id}`" 这种带片段的链接
const base = (p: string) => p.split(/[?#]/)[0].replace(/\/+$/, '') || '/'

/** router.ts 单行里的 `path: 'X', component: YyyView`。 */
const ROUTE_TO_VIEW = new Map<string, string>()
for (const line of routerSrc.split('\n')) {
  const m = line.match(/path:\s*'([^']+)'.*?component:\s*([A-Za-z0-9_]+)/)
  if (m) ROUTE_TO_VIEW.set(m[1], m[2])
}
/** 组件名 → 懒加载的 .vue 路径。 */
const VIEW_TO_FILE = new Map<string, string>()
for (const m of routerSrc.matchAll(/const\s+([A-Za-z0-9_]+)\s*=\s*\(\)\s*=>\s*import\('([^']+)'\)/g)) {
  VIEW_TO_FILE.set(m[1], m[2])
}

const routerPaths = [...new Set([...routerSrc.matchAll(/path:\s*'([^']+)'/g)].map(m => m[1]))]
const navPaths = [...new Set([...navSrc.matchAll(/path:\s*'([^']+)'/g)].map(m => m[1]))]

/**
 * 菜单项里的**绝对 URL**形态（`http://` / `https://` 开头）。
 *
 * ★ 它用来把「跨站外链」从「站内死链」里分出去：★ vue-router 的 path 恒以
 *   「/」开头 ⇒ ★ 绝对 URL 按定义不是站内路由 ⇒ ★ 它落不到 router 是**设计**，
 *   ★ 不是死链。★★ 判据是**形态**（scheme 前缀）而不是「某条具体 URL」——
 *   ★★ 这样站内死链（path 拼错）仍然会被判红。
 */
const ABSOLUTE_URL_RE = /^https?:\/\//i

/**
 * 菜单项里的**后端落地面**形态（`/api/...` 开头）。
 *
 * ★ 2026-12-02（FreeLLM 入口域可配置化轮）：菜单项可以是**网关后端的
 *   API 端点** —— 它是「整页跳转的落地面」，不是 vue-router 路由。
 *   ★ 典型例子：FreeLLM 免费模型入口 `/api/auth/app-entry?app=freellmapi`
 *   （网关在此签票并 302 到兄弟服务）。
 *   ★⇒ 它落不到 vue-router 是**设计**，不是死链 ⇒ 本门必须分出去。
 *
 * ★★★ **判据必须是形态、不是具体某条路径** ★★★
 *   ★ 写成「豁免 `/api/auth/app-entry`」⇒ 任何人往 /api/ 下放一条拼错的
 *   ★ 路径，这扇门都会放过它 ⇒ 门的牙齿被磨掉了。
 *   ★ 写成「豁免 `/api/` 前缀」⇒ 同理，`/api/typo-xyz` 这种真死链
 *   ★ 会被放过 ⇒ 一样是假绿。
 *   ★★ 而「形态」本身也必须**有牙**：★ `/api/...` 是后端端点前缀，
 *   ★★ 但**光靠前缀**仍挡不住「拼错的后端路径」。
 *   ★★ ⇒ 所以真正的牙齿在**另一条腿**：★ 下面那条「后端落地面端点必须
 *   ★★ 真的在 Go 侧注册」的门（见 appEntryEndpointGate.test.ts）——
 *   ★★ 落地面路径必须与 Go 侧 mux 注册的端点逐字对上 ⇒ 拼错即红。
 *
 * ★⇒ 本门只负责「站内 vue-router 死链」；★ 后端落地面的存在性由那条
 * ★   跨语言门负责。★★ 两扇门合起来才有牙 ★★。
 */
const BACKEND_LANDING_RE = /^\/api\//i

/** 路径字面量 → 路由模式。分级：精确 > 参数归一 > 前缀（取最长）。 */
function resolveRoute(literal: string): string | undefined {
  const b = base(literal)
  const exact = routerPaths.find(r => base(r) === b)
  if (exact) return exact
  // **两侧都要归一**：只归一路由侧的 `:owner` 而放过链接侧的 `${owner}`，
  // 会让模板字面量永远匹配不上（本门第一版就栽在这里，报了 7 条假孤儿）。
  const dyn = (seg: string) => seg.startsWith(':') || seg.includes('(') || /^\$\{.*\}$/.test(seg)
  const strip = (s: string) => s.split('/').map(seg => (dyn(seg) ? '*' : seg)).join('/')
  const param = routerPaths.find(r => strip(base(r)) === strip(b))
  if (param) return param
  const cands = routerPaths.filter(r => {
    const rb = base(r)
    return b.startsWith(rb + '/') || rb.startsWith(b + '/')
  })
  if (!cands.length) return undefined
  return cands.sort((x, y) => base(y).length - base(x).length)[0]
}

const navCovers = (target: string) => {
  const t = base(target)
  return navPaths.some(p => {
    const b = base(p)
    return t === b || t.startsWith(b + '/')
  })
}

const corpus = collectSourceFiles(srcRoot).map(p => ({ file: p, text: readFileSync(p, 'utf8') }))

function linkedFromOtherView(target: string): boolean {
  const self = ROUTE_TO_VIEW.get(target)
  const selfFile = self ? VIEW_TO_FILE.get(self) : undefined
  return corpus.some(({ file, text }) => {
    if (selfFile && file.endsWith(selfFile.replace('./', ''))) return false // 排除自我背书
    return text.split('\n').some(line => NAV_CONTEXT.test(line) && resolveRouteFromLine(line, target))
  })
}

/** 该行是否包含指向 target 的路径字面量。 */
function resolveRouteFromLine(line: string, target: string): boolean {
  for (const m of line.matchAll(/['"`]([^'"`]*\/[^'"`]*)['"`]/g)) {
    if (resolveRoute(m[1]) === target) return true
  }
  return false
}

const orphans = routerPaths.filter(p => !navCovers(p) && !linkedFromOtherView(p))

describe('菜单可达性守卫（R85-C）', () => {
  it('扫描器未腐化：路由与菜单条目数在合理量级', () => {
    expect(routerPaths.length).toBeGreaterThanOrEqual(MIN_ROUTER_PATHS)
    expect(navPaths.length).toBeGreaterThanOrEqual(MIN_NAV_PATHS)
  })

  it('无未登记的孤儿路由', () => {
    const unlisted = orphans.filter(p => !(p in KNOWN_ORPHANS))
    expect(
      unlisted,
      `新增孤儿路由 ${unlisted.length} 条：\n` + unlisted.map(p => `  ${p}`).join('\n') +
        '\n请在 appNav.ts 挂载菜单入口，或在 KNOWN_ORPHANS 登记并写明具体理由。',
    ).toEqual([])
  })

  it('白名单条目全部有效：每条仍存在于 router.ts', () => {
    const stale = Object.keys(KNOWN_ORPHANS).filter(p => !routerPaths.includes(p))
    expect(stale, `白名单已失效（路由已删除），应移除：${stale.join(', ')}`).toEqual([])
  })

  it('白名单理由必须具体（≥20 字符，不接受「同上」式敷衍）', () => {
    const weak = Object.entries(KNOWN_ORPHANS)
      .filter(([, reason]) => reason.trim().length < 20)
      .map(([p, r]) => `${p} → "${r}"（${r.trim().length} 字符）`)
    expect(weak, '白名单理由过短，等于没有约束：\n' + weak.join('\n')).toEqual([])
  })

  it('白名单不得凭空登记未被门覆盖的路由（防止门被整体绕过）', () => {
    // 若有人把 nav 覆盖判据改成恒真，orphans 会整体变空、白名单全体失效。
    // 这条断言确保白名单与实际孤儿集合保持同源。
    const listedButNotOrphan = Object.keys(KNOWN_ORPHANS).filter(p => !orphans.includes(p))
    expect(
      listedButNotOrphan,
      `以下白名单条目已不再是孤儿（可能已被菜单或视图链接覆盖），应移除：\n` +
        listedButNotOrphan.map(p => `  ${p}`).join('\n'),
    ).toEqual([])
  })

  it('菜单项无死链：每个 nav path 都能落到某个 router 路径', () => {
    // ★★ 2026-11-02：本条要判的是**站内**死链。★★ 菜单里可以有**绝对 URL 外链**
    //   （★ appNav.ts 的 path 字段直接放外链 URL）⇒ ★★ 而 vue-router 的 path
    //   ★★ **恒以「/」开头** ⇒ ★★ 绝对 URL **按定义**不可能是站内路由 ⇒ ★★ 对它
    //   ★★ 「落不到 router」**不是死链**，而是「它本来就不在站内」⇒ ★★ 不参与本条。
    //   ★★★ 2026-12-02 追加第三类：**后端落地面**（`/api/...`）⇒ ★★★ 它是
    //   ★★★ 网关后端端点（整页跳转落地面），同样按定义不是 vue-router 路由
    //   ★★★ ⇒ 同样分出去。★★
    //   ★★ **排除条件是形态判据（scheme 前缀 / /api/ 前缀），不是具体某条 URL**
    //   ★★ ⇒ ★★ 站内死链仍会被判红（★ 变异验证：把该外链改回站内假路径 ⇒
    //   ★★ 本条立即红）。
    //   ★★ **诚实边界**：外链与后端落地面的**可达性**（端点是否存在）**不归本门管**
    //   —— ★★ 单元测试做网络检查既慢又不稳 ⇒ ★★ 那由跨语言门
    //   ★★ （appEntryEndpointGate.test.ts：落地面必须与 Go 侧注册端点逐字对上）负责。
    const dead = navPaths.filter(p => {
      if (ABSOLUTE_URL_RE.test(p)) return false
      if (BACKEND_LANDING_RE.test(p)) return false
      const b = base(p)
      return !routerPaths.some(r => {
        const rb = base(r)
        return rb === b || rb.startsWith(b + '/') || b.startsWith(rb + '/')
      })
    })
    expect(dead, `菜单死链 ${dead.length} 条：${dead.join(', ')}`).toEqual([])
  })
})
