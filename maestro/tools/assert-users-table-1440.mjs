#!/usr/bin/env node
// assert-users-table-1440.mjs —— /users 宽表 1440 视口 + 默认左侧栏真机复测（CDP 探针）
//
// 背景：2026-12-28 /users 宽表横向溢出治理（列宽上限/省略号 + 操作列 sticky 冻结
// + 操作列 170px 两列换行）的读数来自「真实组件 CSS + style.css 的最坏夹具」，
// 文档「诚实边界」登记未在 211 真机复测。本探针用超管预置会话在目标机
// （默认 211：https://llm.itestu.cn，235 用户数据）真机实测：
//   ① 1440 视口 + 默认新侧栏（.ia-sidebar 挂载）下内容区宽度；
//   ② .app-data-table__scroller 横向零溢出（scrollWidth ≤ clientWidth+1）；
//   ③ 操作列 .col-actions sticky 贴容器右缘（gap ≤ 1），「变更角色」按钮落在
//      滚动容器可视区间内；
//   ④ 首行/末行行高收敛（不再 379/447 膨胀）。
//
// 用法：
//   node maestro/tools/assert-users-table-1440.mjs \
//     --cdp http://127.0.0.1:9227 --url https://llm.itestu.cn
//
// 退出码（统一走 result.mjs）：
//   0 = 全绿；1 = 有断言失败（产品红）；2 = 量具失效（未登录/角色不符/用户表未渲染）。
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

const CDP_URL = args.cdp || 'http://127.0.0.1:9227'
const BASE = String(args.url || 'https://llm.itestu.cn').replace(/\/$/, '')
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

async function goto(path, waitExpr = '!!document.body', timeout = 30000) {
  await navigateToDocument(cdp, sessionId, `${BASE}${path}`, timeout)
  await waitFor(cdp, sessionId, waitExpr, timeout).catch(() => {})
  await sleep(500)
}

// ── 0. 1440 视口 + 语言 + 会话守卫 ─────────────────────────────────────────
await setViewport(1440, 1000)
await goto('/')
await js(`(() => { try { localStorage.setItem('llmgw_locale', 'zh-CN') } catch (e) {} })()`)
await goto('/users', `!!document.querySelector('.app-data-table__scroller')`)
const me = await js(
  `fetch('/api/auth/me', { credentials: 'include' })
     .then(async r => {
       let role = '', tenant = ''
       try { const j = JSON.parse(await r.text()); role = (j.user && j.user.role) || ''; tenant = (j.user && j.user.tenant_id) || ''; } catch (e) {}
       return { status: r.status, role, tenant }
     })
     .catch(() => ({ status: 0, role: '', tenant: '' }))`,
)
if (!me || me.status !== 200 || me.role !== 'super_admin') {
  console.log(`❌ 无超管预置会话（/api/auth/me → status=${me && me.status} role=${me && me.role}）`)
  skipped.push('全部 /users 宽表断言（未登录或非超管）')
  finish()
}
check(`预置会话可用（/api/auth/me=200，role=super_admin，tenant=${me.tenant}）`, true)

// 等数据表渲染出数据行（/users 异步拉取；最多等 30s）
const rowsReady = await waitFor(
  cdp,
  sessionId,
  `document.querySelectorAll('.app-data-table__scroller table.table tbody tr.row-click').length > 0`,
  30000,
).catch(() => false)
if (!rowsReady) {
  console.log('❌ /users 数据行未渲染（30s 超时）')
  skipped.push('全部 /users 宽表断言（数据表未就绪）')
  finish()
}
await sleep(600)

const snap = await js(`(() => {
  const scroller = document.querySelector('.app-data-table__scroller')
  const table = scroller ? scroller.querySelector('table.table') : document.querySelector('table.table')
  const rows = table ? Array.from(table.querySelectorAll('tbody tr.row-click')) : []
  const sidebar = document.querySelector('.ia-sidebar') || document.querySelector('[data-testid="ia-preview-sidebar"]')
  const rect = (el) => {
    if (!el) return null
    const b = el.getBoundingClientRect()
    return {
      x: Math.round(b.x), y: Math.round(b.y), w: Math.round(b.width), h: Math.round(b.height),
      left: Math.round(b.left), right: Math.round(b.right), top: Math.round(b.top), bottom: Math.round(b.bottom),
    }
  }
  const first = rows[0]
  const last = rows[rows.length - 1]
  const actOf = (row) => (row ? row.querySelector('.col-actions') : null)
  const roleBtn = first ? first.querySelector('[data-testid="user-change-role-btn"]') : null
  const scRect = rect(scroller)
  const actFirst = rect(actOf(first))
  const actLast = rect(actOf(last))
  const roleBtnRect = rect(roleBtn)
  return {
    ia: document.documentElement.getAttribute('data-ia'),
    vw: window.innerWidth,
    docClientW: document.documentElement.clientWidth,
    docScrollW: document.documentElement.scrollWidth,
    sidebar: rect(sidebar),
    sidebarVisible: !!sidebar && sidebar.getBoundingClientRect().width > 0,
    scroller: scroller ? { clientW: scroller.clientWidth, scrollW: scroller.scrollWidth, rect: scRect } : null,
    table: rect(table),
    rowCount: rows.length,
    firstRowH: first ? Math.round(first.getBoundingClientRect().height) : null,
    lastRowH: last ? Math.round(last.getBoundingClientRect().height) : null,
    actFirst,
    actFirstGap: scRect && actFirst ? Math.round(scRect.right - actFirst.right) : null,
    actLastGap: scRect && actLast ? Math.round(scRect.right - actLast.right) : null,
    actBtnCount: first ? first.querySelectorAll('.col-actions button').length : 0,
    roleBtn: roleBtnRect,
    roleBtnInViewport: !!(roleBtnRect && scRect
      && roleBtnRect.right <= scRect.right + 1 && roleBtnRect.left >= scRect.left - 1),
    tableH: table ? Math.round(table.getBoundingClientRect().height) : null,
  }
})()`)

console.log(`ℹ 读数：vw=${snap.vw} sidebar=${snap.sidebar ? snap.sidebar.w : 0}px scroller=${snap.scroller ? snap.scroller.clientW : 0}px scrollW=${snap.scroller ? snap.scroller.scrollW : 0}px table=${snap.table ? snap.table.w : 0}px rows=${snap.rowCount} firstRowH=${snap.firstRowH} actGap=${snap.actFirstGap}/${snap.actLastGap}`)

check('1440 视口：新左侧栏挂载可见（默认 next IA）', snap.ia === 'next' && snap.sidebarVisible && snap.sidebar && snap.sidebar.w >= 200, snap.sidebar ? `${snap.sidebar.w}px` : 'sidebar=null')
check(
  '1440 视口：内容区宽度进入 1144px 档（1440 − 侧栏 248 − 留白）',
  !!snap.scroller && snap.scroller.clientW >= 1100 && snap.scroller.clientW < snap.vw,
  snap.scroller ? `clientW=${snap.scroller.clientW}` : 'scroller=null',
)
check(
  '数据表横向零溢出（scroller.scrollWidth ≤ clientWidth+1）',
  !!snap.scroller && snap.scroller.scrollW <= snap.scroller.clientW + 1,
  snap.scroller ? `scrollW=${snap.scroller.scrollW} clientW=${snap.scroller.clientW}` : '',
)
check(
  '表格渲染宽度不超出滚动容器',
  !!snap.table && !!snap.scroller && snap.table.w <= snap.scroller.clientW + 1,
  snap.table ? `table=${snap.table.w} scroller=${snap.scroller && snap.scroller.clientW}` : '',
)
check('页面级无横向滚动（documentElement.scrollWidth ≤ clientWidth+1）', snap.docScrollW <= snap.docClientW + 1, `scrollW=${snap.docScrollW} clientW=${snap.docClientW}`)
check('数据行已渲染（235 用户数据）', snap.rowCount > 0, `rows=${snap.rowCount}`)
check(
  '操作列 sticky 贴容器右缘（首行/末行 gap ≤ 1）',
  snap.actFirstGap !== null && snap.actLastGap !== null && Math.abs(snap.actFirstGap) <= 1 && Math.abs(snap.actLastGap) <= 1,
  `gap=${snap.actFirstGap}/${snap.actLastGap}`,
)
check(
  '首行「变更角色」按钮落在滚动容器可视区间内',
  snap.roleBtnInViewport,
  snap.roleBtn ? JSON.stringify({ left: snap.roleBtn.left, right: snap.roleBtn.right, scrollerRight: snap.scroller && snap.scroller.rect.right }) : 'button=null',
)
check(
  '操作列按钮数 ≥ 1（操作列已渲染）',
  snap.actBtnCount >= 1,
  `buttons=${snap.actBtnCount}`,
)
check(
  '首行/末行行高收敛（≤ 160px，治理前 379/447）',
  snap.firstRowH !== null && snap.lastRowH !== null && snap.firstRowH <= 160 && snap.lastRowH <= 160,
  `first=${snap.firstRowH} last=${snap.lastRowH}`,
)

await cdp.send('Target.closeTarget', { targetId }).catch(() => {})
ws.close()
finish()
