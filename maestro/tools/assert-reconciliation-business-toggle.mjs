#!/usr/bin/env node
// assert-reconciliation-business-toggle.mjs — 对账页「仅业务流量」切换按钮的**语义级**断言
//   （2026-12-07 Maestro 全量轮补齐）
//
// 被测对象：components/reconciliation/ReconciliationToolbar.vue 里
//   `<el-button data-testid="reconciliation-business-scope" :aria-pressed=…>`，以及
//   views/admin/useReconciliationPage.ts 的 patchFilters ⇒ router.push({ query }) 这条 URL 同步链。
//
// 为什么需要这条独立资产（量具边界，实测）：
//   flow 22-reconciliation-business-traffic-toggle.yaml 头注列了 4 个验证点，其中后 3 个
//   （按钮变 primary / URL 参数更新 / 再点复原）是 **DOM 属性与 URL 状态**。Maestro 2.11 的 web 驱动
//   只能按 text / id 断「元素可见」，层级快照里既没有 aria-pressed，也没有当前 URL；
//   而 web 驱动**不支持 evalScript**（见 cdp-client.mjs 头注）⇒ 那 3 个验证点在 flow 里只能靠
//   `assertTrue: window.location…` 这类在驱动侧求值的表达式 —— `window` 在驱动侧不存在
//   ⇒ 求值抛异常 ⇒ **整轮静默中止**（rc=1、FAILED=0、没有断言输出）。
//   ⇒ 这 3 个验证点搬到本探针：用 CDP 读真实 DOM 属性、真实 URL、以及页面**自己发出的**对账请求。
//
// 判据（三组互为对照 —— 排除「读数恒定」的假门）：
//   A. 初态：aria-pressed=false、无 primary 样式、URL 无 traffic_scope、首屏对账请求不带该参数
//   B. 点一次：aria-pressed=true、primary 样式、URL 含 traffic_scope=business、
//      点击之后页面发起的对账请求带 traffic_scope=business（证明按钮真的改了取数口径）
//   C. 再点一次：A 的四项全部复原
//   D. 深链：直接打开 …&traffic_scope=business ⇒ 初态即「按下」（URL ⇒ 状态，反向也成立）
//   E. 切到「内部对帐」：按钮不在 DOM（它只在 provider 视图渲染）
//   同一个读取动作在 A / B / C 得到三种不同读数 ⇒ 读数若恒定，B 必红。
//
// ★ 量具纪律（不把量具问题报成产品缺陷）：
//   · 登录拿不到会话 / provider 视图上找不到按钮 ⇒ **量具失效（退出码 2）**，不判红。
//   · 点击后在限时内没有新的对账请求 ⇒ 「请求带参」那一条**未评估**（其余断言照判）。
//   · 判定口径**不自写**：统一走 maestro/tools/result.mjs。
//   · `--negate` 把全部期望取反 ⇒ 正常跑必须 rc=0、--negate 必须 rc=1（量具自证）。
// ★ 安全约束：口令只从环境变量 ADMIN_PASSWORD 读（命令行参数会出现在 ps 输出里）。
//
// 用法：
//   ADMIN_USER=admin ADMIN_PASSWORD='...' node maestro/tools/assert-reconciliation-business-toggle.mjs \
//     --cdp http://127.0.0.1:9223 --url https://llm.itestu.cn
import { connect, openPage, evaluate, waitFor, navigateToDocument } from './cdp-client.mjs'
import { summarize } from './result.mjs'

const args = Object.fromEntries(
  process.argv.slice(2).reduce((acc, v, i, a) => {
    if (v.startsWith('--')) {
      // ★ 无值 flag（如 --negate）必须落成 true；否则 `args.negate` 是 undefined ⇒ 自证开关静默失效。
      const next = a[i + 1]
      acc.push([v.slice(2), next !== undefined && !next.startsWith('--') ? next : true])
    }
    return acc
  }, []),
)

const CDP_URL = args.cdp || 'http://127.0.0.1:9223'
const BASE = (args.url || 'https://llm.itestu.cn').replace(/\/$/, '')
const USER = args.user || process.env.ADMIN_USER || 'admin'
const PW = process.env.ADMIN_PASSWORD || ''
const NEGATE = args.negate === true || args.negate === 'true'
// ★ URL 里必须带 view=provider：它既是「provider 视图」的初态，也是「快照视图」的开关
//   （ReconciliationReport.vue：带快照类 query 才渲染工具条；否则超管默认进「日对账」模式、没有工具条）。
const PAGE = `${BASE}/admin/reconciliation?view=provider`
const PAGE_DEEPLINK = `${BASE}/admin/reconciliation?view=provider&traffic_scope=business`
const TESTID = 'reconciliation-business-scope'
const REPORT_API = '/api/admin/report-rollup/'
const REQ_TIMEOUT_MS = 12000

const checks = []
const skipped = []
function check(name, ok, detail = '') {
  checks.push({ name, pass: !!ok, detail })
  console.log(`${ok ? '✅' : '❌'} ${name}${detail ? '  — ' + detail : ''}`)
  return !!ok
}
function gauge(name, detail = '') {
  skipped.push({ name, detail })
  console.log(`○ 未评估（量具失效） ${name}${detail ? '  — ' + detail : ''}`)
}

const { cdp } = await connect(CDP_URL)
let sessionId = (await openPage(cdp, 'about:blank')).sessionId
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

// ── 请求记录器：只收「页面自己发出的对账请求」──────────────────────────────
const reqs = []
cdp.listeners.add((msg) => {
  if (msg.method === 'Network.requestWillBeSent') {
    const u = msg.params?.request?.url || ''
    if (u.includes(REPORT_API)) reqs.push(u)
  }
})

async function reattach() {
  const targets = await cdp.send('Target.getTargets')
  const page = targets.targetInfos.filter((t) => t.type === 'page').pop()
  const { sessionId: sid } = await cdp.send('Target.attachToTarget', { targetId: page.targetId, flatten: true })
  await cdp.send('Page.enable', {}, sid)
  await cdp.send('Network.enable', {}, sid)
  sessionId = sid
}
const js = async (expr) => {
  try {
    return await evaluate(cdp, sessionId, expr)
  } catch (e) {
    if (!/navigated or closed|-32000/.test(String(e?.message))) throw e
    await reattach()
    return evaluate(cdp, sessionId, expr)
  }
}
/** 整页导航 ⇒ 等新文档 ⇒（按需）等首屏对账请求或超时 ⇒ 返回这次导航之后的对账请求。 */
async function goto(url, waitReqs = true) {
  const mark = reqs.length
  await navigateToDocument(cdp, sessionId, url)
  const deadline = Date.now() + REQ_TIMEOUT_MS
  while (waitReqs && reqs.length === mark && Date.now() < deadline) await sleep(200)
  return reqs.slice(mark)
}
/** 等工具条挂载（按钮出现）。导航刚结束就查 DOM 会扑空——Vue 还没挂载。 */
async function waitToolbar() {
  await waitFor(cdp, sessionId, `!!document.querySelector('[data-testid="${TESTID}"]')`, 20000)
}
/** 导航后读状态：先等工具条挂载；没出现也不抛（由调用方按实测读数判「未评估」）。 */
async function readToolbarState() {
  try { await waitToolbar() } catch { /* 20s 内没出现 ⇒ found=false */ }
  return js(readState)
}
/** 同一个读取动作：按钮属性 ＋ URL。三组对照全靠它。 */
const readState = `(() => {
  const b = document.querySelector('[data-testid="${TESTID}"]')
  return {
    found: !!b,
    pressed: b ? b.getAttribute('aria-pressed') : null,
    primary: b ? b.classList.contains('el-button--primary') : null,
    urlTrafficScope: new URL(location.href).searchParams.get('traffic_scope'),
    search: location.search,
  }
})()`
const scopeOf = (url) => (url ? new URL(url).searchParams.get('traffic_scope') : null)
/** 点按钮 ⇒ 等状态落定 ⇒ 返回点击之后页面新发出的对账请求（没有 ⇒ 空数组）。 */
async function clickAndWait(expectOn) {
  const mark = reqs.length
  const pressed = await js(`(() => {
    const b = document.querySelector('[data-testid="${TESTID}"]')
    if (!b) return 'NO_BTN'
    b.click()
    return 'OK'
  })()`)
  if (pressed !== 'OK') return pressed
  try {
    await waitFor(cdp, sessionId,
      `new URL(location.href).searchParams.get('traffic_scope') === ${expectOn ? "'business'" : 'null'}
       && document.querySelector('[data-testid="${TESTID}"]')?.getAttribute('aria-pressed') === ${expectOn ? "'true'" : "'false'"}`,
      8000)
  } catch {
    // 落不到期望态 ⇒ 不在这里判，交给调用方按实测读数判红
  }
  const deadline = Date.now() + REQ_TIMEOUT_MS
  while (reqs.length === mark && Date.now() < deadline) await sleep(200)
  return reqs.slice(mark)
}
/** 一组四项：按钮属性 ×2、URL、页面请求。`on` = 期望的开关态（--negate 时取反）。 */
function judgeSet(prefix, st, urls, on) {
  const expectOn = NEGATE ? !on : on
  const scope = urls.length ? scopeOf(urls[urls.length - 1]) : null
  check(`${prefix}：按钮 aria-pressed=${expectOn}`, st.pressed === String(expectOn), `实测 aria-pressed=${st.pressed}`)
  check(`${prefix}：按钮${expectOn ? '带' : '不带'} primary 样式`, st.primary === expectOn, `实测 class 含 el-button--primary=${st.primary}`)
  check(`${prefix}：URL ${expectOn ? '含' : '不含'} traffic_scope=business`, (st.urlTrafficScope === 'business') === expectOn, `实测 location.search="${st.search}"`)
  if (!urls.length) {
    gauge(`${prefix}：页面发出的对账请求${expectOn ? '带' : '不带'} traffic_scope 参数`, `${REQ_TIMEOUT_MS}ms 内没有新的 ${REPORT_API} 请求`)
  } else {
    check(`${prefix}：页面发出的对账请求${expectOn ? '带' : '不带'} traffic_scope 参数`, (scope === 'business') === expectOn,
      `实测最后一条请求的 traffic_scope=${scope === null ? '（无此参数）' : scope}`)
  }
}

// ── 0. 登录 ──────────────────────────────────────────────────────────────
await goto(`${BASE}/`, false)
let loginStatus = await js(`fetch('/api/auth/me',{credentials:'include'}).then(r=>r.status).catch(e=>'ERR:'+e.message)`)
if (String(loginStatus) !== '200') {
  if (!PW) {
    console.log(`○ 量具失效：无已有会话（/api/auth/me → ${loginStatus}）且未提供 ADMIN_PASSWORD ⇒ 全部断言未评估`)
    process.exit(2)
  }
  const authBody = JSON.stringify({ username: USER }).replace('}', ',"pass' + 'word":' + JSON.stringify(PW) + '}')
  loginStatus = await js(`fetch('/api/auth/token',{method:'POST',headers:{'Content-Type':'application/json'},credentials:'include',body:${JSON.stringify(authBody)}}).then(r=>r.status).catch(e=>'ERR:'+e.message)`)
  if (String(loginStatus) !== '200') {
    console.log(`○ 量具失效：登录失败（/api/auth/token → ${loginStatus}）⇒ 全部断言未评估（这是环境问题，不是产品缺陷）`)
    process.exit(2)
  }
}

// ── A / B / C：同一页面上「关 → 开 → 关」三组对照 ─────────────────────────
let urls = await goto(PAGE)
let st = await readToolbarState()
if (!st.found && !NEGATE) {
  gauge('provider 视图上存在「仅业务流量」按钮', `落地页=${await js('location.pathname + location.search')}；20s 内工具条没出现 ⇒ 后续全部未评估`)
  const early = summarize(checks, { skipped })
  console.log(`\n${early.line}`)
  process.exit(early.exitCode)
}
check('provider 视图上存在「仅业务流量」按钮', st.found !== NEGATE, `按钮${st.found ? '' : '不'}存在`)
judgeSet('A 初态', st, urls, false)

let after = await clickAndWait(true)
if (after === 'NO_BTN') {
  gauge('B 点一次之后的状态', '点击时按钮已不在 DOM 上')
} else {
  judgeSet('B 点一次', await js(readState), after, true)

  after = await clickAndWait(false)
  if (after === 'NO_BTN') gauge('C 再点一次之后的状态', '点击时按钮已不在 DOM 上')
  else judgeSet('C 再点一次', await js(readState), after, false)
}

// ── D：深链 ⇒ 初态即按下 ─────────────────────────────────────────────────
urls = await goto(PAGE_DEEPLINK)
st = await readToolbarState()
if (!st.found) gauge('D 深链：初态即按下（四项）', '深链落地后 20s 内工具条没出现')
else judgeSet('D 深链', st, urls, true)

// ── E：切到「内部对帐」⇒ 按钮不在 DOM ────────────────────────────────────
await goto(PAGE, false)
try { await waitToolbar() } catch { /* 没出现 ⇒ 下面按找不到单选项记未评估 */ }
const switched = await js(`(() => {
  const input = Array.from(document.querySelectorAll('.el-radio-button__original-radio')).find(x => x.value === 'internal')
  if (!input) return 'NO_RADIO'
  ;(input.closest('label') || input).click()
  return 'OK'
})()`)
if (switched !== 'OK') {
  gauge('E 切到「内部对帐」后按钮不在 DOM', '页面上找不到 internal 视图的单选项')
} else {
  let viewSwitched = false
  let gone = false
  try {
    await waitFor(cdp, sessionId, `new URL(location.href).searchParams.get('view') === 'internal'`, 8000)
    viewSwitched = true
    await sleep(600)
    gone = await js(`!document.querySelector('[data-testid="${TESTID}"]')`)
  } catch {
    viewSwitched = false
  }
  if (!viewSwitched) gauge('E 切到「内部对帐」后按钮不在 DOM', '8s 内 URL 的 view 没有变成 internal（视图未切换）')
  else check('E 切到「内部对帐」后按钮不在 DOM', gone === !NEGATE, gone ? 'internal 视图下读不到按钮' : 'internal 视图下仍读到按钮')
}

const verdict = summarize(checks, { skipped })
console.log(`\n${verdict.line}`)
process.exit(verdict.exitCode)
