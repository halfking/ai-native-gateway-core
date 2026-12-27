#!/usr/bin/env node
// assert-default-ia.mjs —— 新左侧边栏「默认入口 / 回退 / 1024px 断点」行为级断言（CDP 探针）
//
// 与 Maestro flow 28 / 28b 的分工：
//   · Maestro flow 负责真实鼠标可达路径（可见文案断言）；
//   · 本探针负责 DOM/布局级精确判据：
//       ① 默认（无 ?ia 参数、无本地偏好）⇒ data-ia=next、侧栏挂载且有宽度、旧顶栏导航不存在；
//       ② 侧栏菜单为完整 next 分组投影（12 分组齐全）、旧 IA 独有分组不出现；
//          超管/运维视图的核心管理链接在位；隐藏项/租户专属项/旧捐赠与自动更新入口不出现；
//          链接图标全部非空（Pack C 空 icon 回退文案首字）；
//       ③ 顶栏切换按钮往返（next ⇄ current）与 localStorage/URL 同步；
//          旧版回退顶栏含旧分组且不含 next 独占分组；
//       ④ 显式 ?ia=current 回退、且本地偏好 current 跨无参访问保留；?ia=next 显式可用；
//       ⑤ 清除本地偏好后再次无参访问仍默认 next；
//       ⑥ 恰好 1024px 视口：侧栏可见且无汉堡（回归 1px 断点真空）；
//          1023px 视口：侧栏不挂载、汉堡可见、抽屉里是 next 完整分组与链接
//          （权限过滤同侧栏、图标非空、无导航真空）。
//
// 用法：
//   node maestro/tools/assert-default-ia.mjs --cdp http://127.0.0.1:9224 --url https://llmgo.kxpms.cn
//
// 退出码（统一走 result.mjs）：
//   0 = 全绿；1 = 有断言失败（产品红）；2 = 量具失效（未登录/语言钉不住/页面没起来）。
import { connect, openPage, evaluate, navigateToDocument, waitFor } from './cdp-client.mjs'
import { summarize } from './result.mjs'

const argv = process.argv.slice(2)
const args = {}
for (let i = 0; i < argv.length; i += 1) {
  if (argv[i].startsWith('--')) {
    const next = argv[i + 1]
    if (next !== undefined && !next.startsWith('--')) {
      args[argv[i].slice(2)] = next
      i += 1
    } else {
      args[argv[i].slice(2)] = true
    }
  }
}

const CDP_URL = args.cdp || 'http://127.0.0.1:9224'
const BASE = String(args.url || 'https://llmgo.kxpms.cn').replace(/\/$/, '')

const checks = []
const skipped = []
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

function check(name, ok, detail = '') {
  checks.push({ name, pass: !!ok, detail })
  console.log(`${ok ? '✅' : '❌'} ${name}${detail ? '  — ' + detail : ''}`)
  return !!ok
}

function finish() {
  const s = summarize(checks, { skipped })
  console.log(`\n${s.line}`)
  process.exit(s.exitCode)
}

const { cdp, ws } = await connect(CDP_URL)
const { targetId, sessionId } = await openPage(cdp, 'about:blank')

async function js(expr) {
  return evaluate(cdp, sessionId, expr)
}

async function setViewport(width, height) {
  await cdp.send(
    'Emulation.setDeviceMetricsOverride',
    { width, height, deviceScaleFactor: 1, mobile: false },
    sessionId,
  )
  await sleep(400)
}

async function goto(path, waitExpr = '!!document.querySelector(".app-body")', timeout = 30000) {
  await navigateToDocument(cdp, sessionId, `${BASE}${path}`, timeout)
  await waitFor(cdp, sessionId, waitExpr, timeout).catch(() => {})
  // 等待 RouterView 真正渲染出当前视图再交互：只等顶栏开关出现时，初始路由
  // 守卫（bootstrap 状态探测等）可能仍在途；此时切换 IA 写入的 ?ia= 会被
  // Vue Router 初始导航 finalize 时的 replaceState 覆盖回无 query URL。
  await waitFor(
    cdp,
    sessionId,
    `!!((document.querySelector('.main-body') && document.querySelector('.main-body').childElementCount > 0) || (document.querySelector('.guest-main') && document.querySelector('.guest-main').childElementCount > 0))`,
    timeout,
  ).catch(() => {})
  await sleep(500)
}

async function waitDataIa(expected, timeout = 20000) {
  return waitFor(
    cdp,
    sessionId,
    `document.documentElement.getAttribute('data-ia') === ${JSON.stringify(expected)}`,
    timeout,
  ).catch(() => false)
}

// next 真源（appNav.next.ts）的 12 个分组标签（zh-CN；opsplatform 远端/本地同文案）。
const NEXT_GROUP_LABELS = [
  '总览与观测', '接入', '模型与供应商', '用量与账单', '身份与租户', '路由与可靠性',
  '安全与合规', '经营中心', '系统设置', '运维中心', '扩展', '帮助',
]
// 旧 IA（appNav.ts NAV_GROUPS）独有分组标签 —— next 投影下不应出现（也检查无文案碰撞）。
const OLD_ONLY_LABELS = ['密钥与用户', '请求与会话', '运营管理', '我的服务', '供应商与模型', '接入指南']
// 旧顶栏回退时：旧分组必须出现、next 独占分组不得出现。
const OLD_NAV_REQUIRED_LABELS = ['密钥与用户', '请求与会话']
const OLD_NAV_FORBIDDEN_LABELS = ['总览与观测', '身份与租户', '路由与可靠性']
// 超管/运维（平台管理视角）的稳定核心链接：跨 245/211 均在位。
const EXPECTED_ADMIN_LINKS = [
  '/dashboard', '/live', '/request-logs', '/keys', '/chat', '/models', '/providers',
  '/users', '/tenants', '/audit-logs', '/routing-v2', '/routing-v2/credentials',
  '/admin/system-config', '/admin/sanitize-rules', '/admin/reconciliation', '/ops/vibecoding', '/help',
]
// 隐藏清单（navHidden.ts）与租户专属（tenantOnly）条目：平台管理视角一律不出现。
const HIDDEN_OR_TENANT_ONLY_LINKS = [
  '/maintain/donate', '/live2', '/tenant/models', '/tenant/pricing',
  '/my/sessions', '/my/usage', '/maintain/ops/donations', '/maintain/ops/autoupdate',
]
// maintain 外链在 next 下会改写为 /maintain-host/... ⇒ 用子串兜底堵捐赠入口残留。
// （注：远端 maintain 菜单仍可能下发 legacy `/maintain/ops/autoupdate`，会在
//  `/maintain-host/ops/autoupdate` 路由内由 rewriteRetiredMaintainPath 归并到
//  `/maintain/ops/releases?section=gray`；它不是隐藏项，故不在此断言。）
const HIDDEN_LINK_SUBSTRINGS = ['donations']

const snapshotExpr = `(() => {
  const sidebar = document.querySelector('[data-testid="ia-preview-sidebar"]')
  const aside = document.querySelector('.ia-sidebar') || sidebar
  const oldNav = document.querySelector('.app-topbar__nav')
  const hamburger = document.querySelector('.app-topbar__hamburger')
  const toggle = document.querySelector('.app-topbar__sidebar-toggle')
  const switchBtn = document.querySelector('[data-testid="ia-preview-switch"]')
  const rect = (el) => {
    if (!el) return null
    const r = el.getBoundingClientRect()
    const cs = getComputedStyle(el)
    return { w: Math.round(r.width), h: Math.round(r.height), display: cs.display, visibility: cs.visibility }
  }
  const visible = (el) => {
    if (!el) return false
    const r = el.getBoundingClientRect()
    const cs = getComputedStyle(el)
    return r.width > 0 && r.height > 0 && cs.display !== 'none' && cs.visibility !== 'hidden'
  }
  const sidebarLinks = Array.from(document.querySelectorAll('.ia-sidebar__link'))
    .map((a) => a.getAttribute('href') || '')
    .filter(Boolean)
  const sidebarLinkIcons = Array.from(document.querySelectorAll('.ia-sidebar__link-icon'))
    .map((el) => (el.textContent || '').trim())
  const drawerLinks = Array.from(document.querySelectorAll('.app-nav-drawer__item'))
    .map((a) => a.getAttribute('href') || '')
    .filter(Boolean)
  const drawerLinkIcons = Array.from(document.querySelectorAll('.app-nav-drawer__icon'))
    .map((el) => (el.textContent || '').trim())
  const sidebarText = aside ? (aside.textContent || '') : ''
  const oldNavText = oldNav ? (oldNav.textContent || '') : ''
  return {
    ia: document.documentElement.getAttribute('data-ia'),
    width: window.innerWidth,
    height: window.innerHeight,
    sidebar: !!sidebar,
    sidebarRect: rect(sidebar || aside),
    sidebarVisible: visible(sidebar || aside),
    oldNav: !!oldNav,
    oldNavVisible: visible(oldNav),
    hamburger: !!hamburger,
    hamburgerVisible: visible(hamburger),
    sidebarToggle: !!toggle,
    sidebarToggleVisible: visible(toggle),
    switchText: switchBtn ? (switchBtn.textContent || '').trim() : '',
    switchVisible: visible(switchBtn),
    sidebarLinks,
    sidebarIconEmpty: sidebarLinkIcons.filter((t) => !t).length,
    sidebarText,
    oldNavText,
    storage: (() => { try { return localStorage.getItem('llmgw_ia_preview') } catch { return 'ERR' } })(),
    search: location.search,
    pathname: location.pathname,
    drawer: (() => {
      const d = document.querySelector('.app-nav-drawer')
      if (!d) return null
      const r = d.getBoundingClientRect()
      return { visible: r.width > 0 && r.height > 0, text: (d.textContent || '') }
    })(),
    drawerLinks,
    drawerIconEmpty: drawerLinkIcons.filter((t) => !t).length,
  }
})()`

function leakedLinksOf(links) {
  return links.filter(
    (href) =>
      HIDDEN_OR_TENANT_ONLY_LINKS.includes(href) ||
      HIDDEN_LINK_SUBSTRINGS.some((sub) => href.includes(sub)),
  )
}

// ── 0. 语言钉住 + 登录态 ──────────────────────────────────────────────────
await setViewport(1440, 1400)
await goto('/', '!!document.body')
await js(`(() => { try { localStorage.setItem('llmgw_locale', 'zh-CN') } catch (e) {} })()`)
await goto('/dashboard', '!!document.body')
const lang = String(await js('document.documentElement.lang || ""'))
if (!/^zh/i.test(lang)) {
  console.log(`❌ 界面语言不是 zh-CN（<html lang>="${lang}"）`)
  skipped.push('全部默认 IA 断言（语言未钉住）')
  finish()
}
const meStatus = await js(`fetch('/api/auth/me', { credentials: 'include' }).then(r => r.status).catch(() => 0)`)
if (String(meStatus) !== '200') {
  console.log(`❌ 无预置会话（/api/auth/me → ${meStatus}）`)
  skipped.push('全部默认 IA 断言（未登录）')
  finish()
}
check('预置会话可用（/api/auth/me=200，zh-CN）', true)

// ── 1. 默认入口（无 ?ia 参数、无本地偏好）──────────────────────────────────
await js(`(() => { try { localStorage.removeItem('llmgw_ia_preview') } catch (e) {} })()`)
await goto('/dashboard', `!!document.querySelector('[data-testid="ia-preview-switch"]')`)
await waitDataIa('next')
await sleep(500)
let s = await js(snapshotExpr)
check('默认无参数进入：data-ia=next', s.ia === 'next', `data-ia=${s.ia}`)
check('默认无参数进入：新侧栏挂载且可见（1440px）', s.sidebar && s.sidebarVisible, JSON.stringify(s.sidebarRect))
check('默认无参数进入：旧顶栏导航不渲染', !s.oldNav && !s.oldNavVisible, `oldNav=${s.oldNav}`)
check('默认无参数进入：顶栏切换按钮为「返回旧版」', s.switchText === '返回旧版', `switch="${s.switchText}"`)
check('默认无参数进入：侧栏折叠按钮可见', s.sidebarToggleVisible)
check('默认无参数进入：无汉堡按钮（桌面档）', !s.hamburgerVisible)
for (const label of NEXT_GROUP_LABELS) {
  check(`默认侧栏含 next 分组「${label}」`, s.sidebarText.includes(label))
}
for (const label of OLD_ONLY_LABELS) {
  check(`默认侧栏不含旧 IA 分组「${label}」`, !s.sidebarText.includes(label))
}
const missingAdminLinks = EXPECTED_ADMIN_LINKS.filter((p) => !s.sidebarLinks.includes(p))
check(
  '默认侧栏（超管/运维视图）含核心管理链接',
  missingAdminLinks.length === 0,
  missingAdminLinks.length
    ? `缺少 ${missingAdminLinks.join(', ')}`
    : `links=${s.sidebarLinks.length}`,
)
check(
  '默认侧栏链接达到 next 投影规模（≥40 条）',
  s.sidebarLinks.length >= 40,
  `links=${s.sidebarLinks.length}`,
)
const leakedSidebarLinks = leakedLinksOf(s.sidebarLinks)
check(
  '默认侧栏链接不含隐藏项、租户专属项与旧捐赠入口',
  leakedSidebarLinks.length === 0,
  leakedSidebarLinks.length
    ? `泄漏 ${leakedSidebarLinks.join(', ')}`
    : `links=${s.sidebarLinks.length}`,
)
check(
  '默认侧栏链接图标全部非空（Pack C 空 icon 回退文案首字）',
  s.sidebarIconEmpty === 0,
  `empty=${s.sidebarIconEmpty}/${s.sidebarLinks.length}`,
)

// ── 2. 顶栏切换往返（next → current → next）───────────────────────────────
await js(`document.querySelector('[data-testid="ia-preview-switch"]').click()`)
await waitDataIa('current')
await waitFor(cdp, sessionId, `!!document.querySelector('.app-topbar__nav')`, 10000).catch(() => {})
await sleep(300)
s = await js(snapshotExpr)
check('切换回旧版：data-ia=current 且侧栏消失', s.ia === 'current' && !s.sidebar, `ia=${s.ia} sidebar=${s.sidebar}`)
check('切换回旧版：旧顶栏导航渲染且可见', s.oldNav && s.oldNavVisible)
for (const label of OLD_NAV_REQUIRED_LABELS) {
  check(`切换回旧版：旧顶栏含旧分组「${label}」`, s.oldNavText.includes(label))
}
for (const label of OLD_NAV_FORBIDDEN_LABELS) {
  check(`切换回旧版：旧顶栏不含 next 独占分组「${label}」`, !s.oldNavText.includes(label))
}
check('切换回旧版：localStorage=current 且 URL 带 ia=current', s.storage === 'current' && s.search.includes('ia=current'), `storage=${s.storage} search=${s.search}`)
check('切换回旧版：顶栏切换按钮为「试用新控制台」', s.switchText === '试用新控制台', `switch="${s.switchText}"`)

await js(`document.querySelector('[data-testid="ia-preview-switch"]').click()`)
await waitDataIa('next')
await waitFor(cdp, sessionId, `!!document.querySelector('[data-testid="ia-preview-sidebar"]')`, 10000).catch(() => {})
await sleep(300)
s = await js(snapshotExpr)
check('再切回新版：data-ia=next 且侧栏恢复', s.ia === 'next' && s.sidebar && s.sidebarVisible)
check('再切回新版：旧顶栏导航消失', !s.oldNav)
check('再切回新版：localStorage=next 且 URL 带 ia=next', s.storage === 'next' && s.search.includes('ia=next'), `storage=${s.storage} search=${s.search}`)

// ── 3. 显式 ?ia=current 回退 + 本地偏好保留 ───────────────────────────────
await goto('/dashboard?ia=current', `!!document.querySelector('.app-topbar__nav')`)
await waitDataIa('current')
await sleep(300)
s = await js(snapshotExpr)
check('显式 ?ia=current：旧版 IA 生效', s.ia === 'current' && s.oldNav && !s.sidebar)
check('显式 ?ia=current：写入本地偏好 current', s.storage === 'current', `storage=${s.storage}`)

// 无参访问：显式选择 current 应保持（不迁移用户显式偏好）
await goto('/dashboard', `!!document.querySelector('.app-topbar__nav')`)
await sleep(500)
s = await js(snapshotExpr)
check('无参再次访问：显式 current 偏好保留', s.ia === 'current' && s.oldNav && !s.sidebar, `ia=${s.ia} storage=${s.storage}`)

// 显式 ?ia=next 仍可用
await goto('/dashboard?ia=next', `!!document.querySelector('[data-testid="ia-preview-sidebar"]')`)
await waitDataIa('next')
await sleep(300)
s = await js(snapshotExpr)
check('显式 ?ia=next：新版 IA 生效', s.ia === 'next' && s.sidebar && s.sidebarVisible && !s.oldNav)

// 清除偏好后再无参访问 ⇒ 默认 next
await js(`(() => { try { localStorage.removeItem('llmgw_ia_preview') } catch (e) {} })()`)
await goto('/dashboard', `!!document.querySelector('[data-testid="ia-preview-switch"]')`)
await waitDataIa('next')
await sleep(500)
s = await js(snapshotExpr)
check('清除本地偏好后无参访问：仍默认 next', s.ia === 'next' && s.sidebar && s.sidebarVisible && !s.oldNav, `ia=${s.ia} storage=${s.storage}`)

// ── 4. 恰好 1024px：桌面侧栏可见（回归 1px 断点真空）───────────────────────
await setViewport(1024, 1000)
await goto('/dashboard', `!!document.querySelector('[data-testid="ia-preview-switch"]')`)
await waitDataIa('next')
await waitFor(cdp, sessionId, `!!document.querySelector('[data-testid="ia-preview-sidebar"]')`, 10000).catch(() => {})
await sleep(400)
s = await js(snapshotExpr)
check('1024px 视口：innerWidth=1024', s.width === 1024, `innerWidth=${s.width}`)
check('1024px 视口：新侧栏可见（无导航真空）', s.sidebar && s.sidebarVisible, JSON.stringify(s.sidebarRect))
check('1024px 视口：旧顶栏导航不渲染', !s.oldNav)
check('1024px 视口：不显示汉堡按钮', !s.hamburgerVisible)

// ── 5. 1023px：侧栏不挂载、汉堡接管、抽屉里仍是 next 导航 ──────────────────
await setViewport(1023, 1000)
await waitFor(cdp, sessionId, `!!document.querySelector('.app-topbar__hamburger')`, 10000).catch(() => {})
await sleep(400)
s = await js(snapshotExpr)
check('1023px 视口：innerWidth=1023', s.width === 1023, `innerWidth=${s.width}`)
check('1023px 视口：侧栏不挂载', !s.sidebar, `sidebar=${s.sidebar}`)
check('1023px 视口：汉堡按钮可见', s.hamburger && s.hamburgerVisible)
check('1023px 视口：旧顶栏导航不渲染', !s.oldNav)

await js(`document.querySelector('.app-topbar__hamburger').click()`)
await waitFor(cdp, sessionId, `!!document.querySelector('.app-nav-drawer')`, 8000).catch(() => {})
await sleep(500)
s = await js(snapshotExpr)
check('1023px 视口：汉堡打开抽屉', !!s.drawer && s.drawer.visible)
for (const label of NEXT_GROUP_LABELS) {
  check(`1023px 抽屉含 next 分组「${label}」`, !!s.drawer && s.drawer.text.includes(label))
}
for (const label of OLD_ONLY_LABELS) {
  check(`1023px 抽屉不含旧 IA 分组「${label}」`, !!s.drawer && !s.drawer.text.includes(label))
}
const missingDrawerLinks = ['/dashboard', '/keys', '/users'].filter((p) => !s.drawerLinks.includes(p))
check(
  '1023px 抽屉含核心 next 链接（/dashboard、/keys、/users）',
  missingDrawerLinks.length === 0,
  missingDrawerLinks.length
    ? `缺少 ${missingDrawerLinks.join(', ')}`
    : `links=${s.drawerLinks.length}`,
)
const leakedDrawerLinks = leakedLinksOf(s.drawerLinks)
check(
  '1023px 抽屉链接不含隐藏项与租户专属项',
  leakedDrawerLinks.length === 0,
  leakedDrawerLinks.length
    ? `泄漏 ${leakedDrawerLinks.join(', ')}`
    : `links=${s.drawerLinks.length}`,
)
check(
  '1023px 抽屉图标全部非空（空 icon 回退文案首字）',
  s.drawerIconEmpty === 0,
  `empty=${s.drawerIconEmpty}/${s.drawerLinks.length}`,
)

// 收回抽屉（保持浏览器 profile 干净）：AppDrawer 的遮罩是 .app-drawer 自身（@click.self）
await js(`(() => {
  const closeBtn = document.querySelector('.app-drawer__close')
  if (closeBtn) { closeBtn.click(); return }
  const mask = document.querySelector('.app-drawer')
  if (mask) mask.click()
})()`)

await cdp.send('Target.closeTarget', { targetId }).catch(() => {})
ws.close()
finish()
