#!/usr/bin/env node
// assert-default-ia-lowpriv.mjs —— 低权限角色（tenant_admin / user）默认 IA 权限过滤回归（CDP 探针）
//
// 背景：assert-default-ia.mjs 的预置会话固定为 super_admin（/api/auth/me=admin）。
// 真机验收长期只有超管的菜单投影断言，低权限角色（tenant_admin / role=user）
// 的权限过滤只有 useAppNav.test.ts 单测覆盖。本探针把单测口径搬到真机：
// 用 211 库中真实的低权限种子账号现签短期 JWT（mint-jwt-token.py --role ...），
// seed-session.mjs 注入会话后断言新左侧边栏（1440）与抽屉（1023）的可见链接集合。
//
// 期望来源（真源，非猜测）：
//   · web/src/config/appNav.ts          canShowNavItem（management / userFacing /
//     tenantOnly / tenantManage / orgManage / super / platformOps / providerConsole）
//   · web/src/config/appNav.next.ts     next 分组投影（默认入口真源）
//   · web/src/config/navHidden.ts       路径级隐藏清单（与角色无关）
//   · web/src/composables/useAppNav.ts  非管理视角（isPlatformOps=false）：
//     management 项全隐；远端运维菜单整组不合并
//   · web/src/composables/useAppNav.test.ts 低权限单测期望（tenant_admin 见
//     /tenants /orgs /users；user 全隐；/tenant/* 租户门户项对非平台视角可见）
//
// 用法：
//   node maestro/tools/assert-default-ia-lowpriv.mjs \
//     --cdp http://127.0.0.1:9226 --url https://llm.itestu.cn --role tenant_admin
//   node maestro/tools/assert-default-ia-lowpriv.mjs \
//     --cdp http://127.0.0.1:9226 --url https://llm.itestu.cn --role user
//
// 退出码（统一走 result.mjs）：
//   0 = 全绿；1 = 有断言失败（产品红）；2 = 量具失效（未登录/角色不符/语言钉不住）。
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

const CDP_URL = args.cdp || 'http://127.0.0.1:9226'
const BASE = String(args.url || 'https://llm.itestu.cn').replace(/\/$/, '')
const ROLE = String(args.role || '')
const TENANT = String(args.tenant || 'default')

const VALID_ROLES = ['tenant_admin', 'user']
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

if (!VALID_ROLES.includes(ROLE)) {
  console.log(`❌ --role 必须是 ${VALID_ROLES.join(' | ')}（当前 "${ROLE}"）`)
  skipped.push('全部低权限断言（角色参数缺失/非法）')
  finish()
}

// ── 期望集合（与 appNav.ts 标记一一对应）───────────────────────────────────
// 两种低权限角色都应可见（userFacing 穿透 + 无角色门 + 租户门户 tenantOnly）：
const COMMON_REQUIRED = [
  '/dashboard',
  '/live',
  '/request-logs',
  '/admin/error-playbook',
  '/format-anomalies',
  '/admin/session-analytics/users/overview',
  '/keys',
  '/examples',
  '/chat',
  '/models',
  '/tenant/models',
  '/free-models',
  '/tenant/usage',
  '/tenant/bills',
  '/tenant/account',
  '/admin/usage-trends',
  '/routing-v2',
  '/admin/sanitize-rules',
  '/admin/prompt-injection',
  '/help',
]
// 管理视角（super_admin ∧ default 租户）专属 / 管理面 / 平台运维面：
// 对 tenant_admin 与 role=user 都必须不可见。
const COMMON_FORBIDDEN = [
  // identity（super / tenantManage / orgManage 专属）
  '/audit-logs',
  // access
  '/key-applications',
  // usage-billing / commerce / reliability / security / system（management / super / platformOps）
  '/admin/reconciliation',
  '/pricing',
  '/model-pricing',
  '/operations/sales',
  '/operations/marketing',
  '/operations/market-prices',
  '/admin/board-operational',
  '/admin/billing/window-quota',
  '/admin/mcp',
  '/routing-v2/credentials',
  '/routing-v2/auto-ops',
  '/dispatch/waterfall',
  '/admin/turns',
  '/admin/request-registry',
  '/admin/connection-registry',
  '/admin/session-analytics/user-ranking',
  '/admin/session-analytics/agent-ranking',
  '/admin/session-analytics/model-ranking',
  '/admin/system-config',
  '/admin/proxy',
  '/admin/data-lifecycle',
  '/model-integrity',
  '/model-credibility',
  '/admin/modules',
  '/admin/compression',
  '/admin/agents',
  '/customer/update-activate',
  '/maintain/tenant/telemetry',
  // opsplatform / extensions（management + opsPlatform）
  '/ops/vibecoding',
  '/maintain/ops/overview',
  '/maintain/ops/releases',
  '/maintain/ops/faults',
]
// 路径级隐藏清单（navHidden.ts）：与角色无关，任何角色都不应出现在菜单。
const HIDDEN_FORBIDDEN = [
  '/maintain/donate',
  '/maintain/ops/donations',
  '/live2',
  '/tenant/pricing',
  '/my/sessions',
  '/my/usage',
]
// 角色差异：tenant_admin 见租户/组织/用户（tenantManage/orgManage）＋
// default 租户 tenant_admin 见 providerConsole 的 /providers；role=user 全隐。
const ROLE_REQUIRED = {
  tenant_admin: ['/tenants', '/orgs', '/users', '/providers'],
  user: [],
}
const ROLE_FORBIDDEN = {
  tenant_admin: [],
  user: ['/tenants', '/orgs', '/users', '/providers'],
}
// next 分组标签（zh-CN）：低权限必有组 / 按角色差异组 / 必无组。
const REQUIRED_GROUP_LABELS = ['总览与观测', '接入', '模型与供应商', '用量与账单']
const IDENTITY_GROUP_LABEL = '身份与租户'
const FORBIDDEN_GROUP_LABELS = ['运维中心']

const snapshotExpr = `(() => {
  const sidebar = document.querySelector('[data-testid="ia-preview-sidebar"]')
  const aside = document.querySelector('.ia-sidebar') || sidebar
  const oldNav = document.querySelector('.app-topbar__nav')
  const hamburger = document.querySelector('.app-topbar__hamburger')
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
  return {
    ia: document.documentElement.getAttribute('data-ia'),
    width: window.innerWidth,
    sidebar: !!sidebar,
    sidebarRect: rect(sidebar || aside),
    sidebarVisible: visible(sidebar || aside),
    oldNav: !!oldNav,
    oldNavVisible: visible(oldNav),
    hamburger: !!hamburger,
    hamburgerVisible: visible(hamburger),
    switchText: switchBtn ? (switchBtn.textContent || '').trim() : '',
    sidebarLinks,
    sidebarIconEmpty: sidebarLinkIcons.filter((t) => !t).length,
    sidebarText: aside ? (aside.textContent || '') : '',
    search: location.search,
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

function diffRequired(links, required) {
  return required.filter((p) => !links.includes(p))
}
function leakedOf(links, forbidden) {
  return links.filter((href) => forbidden.includes(href))
}

/** 按角色与作用域（sidebar | drawer）跑同一套链接/分组/图标断言。 */
function runScopeChecks(scope, s, links, text) {
  const must = [...COMMON_REQUIRED, ...ROLE_REQUIRED[ROLE]]
  const mustNot = [...COMMON_FORBIDDEN, ...HIDDEN_FORBIDDEN, ...ROLE_FORBIDDEN[ROLE]]
  const missing = diffRequired(links, must)
  check(
    `${scope}（${ROLE}）含低权限可见链接（${must.length} 条）`,
    missing.length === 0,
    missing.length ? `缺少 ${missing.join(', ')}` : `links=${links.length}`,
  )
  const leaked = leakedOf(links, mustNot)
  check(
    `${scope}（${ROLE}）不含管理面/超管/运维/隐藏链接`,
    leaked.length === 0,
    leaked.length ? `泄漏 ${leaked.join(', ')}` : `links=${links.length}`,
  )
  check(
    `${scope}（${ROLE}）链接达到低权限投影规模（≥15 条）`,
    links.length >= 15,
    `links=${links.length}`,
  )
  for (const label of REQUIRED_GROUP_LABELS) {
    check(`${scope}（${ROLE}）含分组「${label}」`, text.includes(label))
  }
  if (ROLE === 'tenant_admin') {
    check(`${scope}（${ROLE}）含分组「${IDENTITY_GROUP_LABEL}」`, text.includes(IDENTITY_GROUP_LABEL))
  } else {
    check(`${scope}（${ROLE}）不含分组「${IDENTITY_GROUP_LABEL}」`, !text.includes(IDENTITY_GROUP_LABEL))
  }
  for (const label of FORBIDDEN_GROUP_LABELS) {
    check(`${scope}（${ROLE}）不含分组「${label}」`, !text.includes(label))
  }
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

async function goto(path, waitExpr = '!!document.body', timeout = 30000) {
  await navigateToDocument(cdp, sessionId, `${BASE}${path}`, timeout)
  await waitFor(cdp, sessionId, waitExpr, timeout).catch(() => {})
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

// ── 0. 语言钉住 + 登录态 + 角色守卫 ────────────────────────────────────────
await setViewport(1440, 1400)
await goto('/')
await js(`(() => { try { localStorage.setItem('llmgw_locale', 'zh-CN') } catch (e) {} })()`)
await goto('/dashboard')
const lang = String(await js('document.documentElement.lang || ""'))
if (!/^zh/i.test(lang)) {
  console.log(`❌ 界面语言不是 zh-CN（<html lang>="${lang}"）`)
  skipped.push('全部低权限断言（语言未钉住）')
  finish()
}
const me = await js(
  `fetch('/api/auth/me', { credentials: 'include' })
     .then(async r => {
       let role = '', tenant = ''
       try { const j = JSON.parse(await r.text()); role = (j.user && j.user.role) || ''; tenant = (j.user && j.user.tenant_id) || ''; } catch (e) {}
       return { status: r.status, role, tenant }
     })
     .catch(() => ({ status: 0, role: '', tenant: '' }))`,
)
if (!me || me.status !== 200) {
  console.log(`❌ 无预置会话（/api/auth/me → ${me && me.status}）`)
  skipped.push('全部低权限断言（未登录）')
  finish()
}
if (me.role !== ROLE || me.tenant !== TENANT) {
  console.log(`❌ 预置身份与期望不符（/api/auth/me role=${me.role} tenant=${me.tenant}，期望 role=${ROLE} tenant=${TENANT}）`)
  skipped.push('全部低权限断言（用例身份不符）')
  finish()
}
check(`预置会话可用（/api/auth/me=200，role=${ROLE}，tenant=${TENANT}，zh-CN）`, true)

// ── 1. 1440px 桌面侧栏 ───────────────────────────────────────────────────
await js(`(() => { try { localStorage.removeItem('llmgw_ia_preview') } catch (e) {} })()`)
await goto('/dashboard', `!!document.querySelector('[data-testid="ia-preview-switch"]')`)
await waitDataIa('next')
await sleep(500)
let s = await js(snapshotExpr)
check('默认无参数进入：data-ia=next', s.ia === 'next', `data-ia=${s.ia}`)
check('默认无参数进入：新侧栏挂载且可见（1440px）', s.sidebar && s.sidebarVisible, JSON.stringify(s.sidebarRect))
check('默认无参数进入：旧顶栏导航不渲染', !s.oldNav && !s.oldNavVisible, `oldNav=${s.oldNav}`)
check('默认无参数进入：顶栏切换按钮为「返回旧版」', s.switchText === '返回旧版', `switch="${s.switchText}"`)
check('默认无参数进入：无汉堡按钮（桌面档）', !s.hamburgerVisible)
runScopeChecks('1440 侧栏', s, s.sidebarLinks, s.sidebarText)
check(
  '1440 侧栏（低权限）图标全部非空',
  s.sidebarIconEmpty === 0,
  `empty=${s.sidebarIconEmpty}/${s.sidebarLinks.length}`,
)

// ── 2. 1023px：侧栏不挂载、汉堡抽屉同口径过滤 ─────────────────────────────
await setViewport(1023, 1000)
await waitFor(cdp, sessionId, `!!document.querySelector('.app-topbar__hamburger')`, 10000).catch(() => {})
await sleep(400)
s = await js(snapshotExpr)
check('1023px 视口：侧栏不挂载', !s.sidebar, `sidebar=${s.sidebar}`)
check('1023px 视口：汉堡按钮可见', s.hamburger && s.hamburgerVisible)
await js(`document.querySelector('.app-topbar__hamburger').click()`)
await waitFor(cdp, sessionId, `!!document.querySelector('.app-nav-drawer')`, 8000).catch(() => {})
await sleep(500)
s = await js(snapshotExpr)
check('1023px 视口：汉堡打开抽屉', !!s.drawer && s.drawer.visible)
if (s.drawer) {
  runScopeChecks('1023 抽屉', s, s.drawerLinks, s.drawer.text)
  check(
    '1023 抽屉（低权限）图标全部非空',
    s.drawerIconEmpty === 0,
    `empty=${s.drawerIconEmpty}/${s.drawerLinks.length}`,
  )
}

// 收回抽屉（保持浏览器 profile 干净）
await js(`(() => {
  const closeBtn = document.querySelector('.app-drawer__close')
  if (closeBtn) { closeBtn.click(); return }
  const mask = document.querySelector('.app-drawer')
  if (mask) mask.click()
})()`)

await cdp.send('Target.closeTarget', { targetId }).catch(() => {})
ws.close()
finish()
