#!/usr/bin/env node
/**
 * maestro/tools/seed-mock-fixtures.mjs —— 给 **mock-only 栈**补上 Maestro flow 需要、
 * 而栈自带种子没有的前置数据（幂等）。
 *
 * 为什么需要它：mock 栈的种子只有「default 租户 + admin 一个账号 + 4 个 mock 供应商」
 * （tests/mock-system-test/mock-only-seed.sql）。仓内不少 flow 的断言是对着有完整数据的
 * 环境写的（211 / 本地开发网关），它们依赖的数据在 mock 栈上压根不存在 ⇒ 红的原因是
 * 「没数据」，与被测页面无关。本工具把这一族前置数据补齐，让这些 flow 在 mock 上**真的测到**。
 *
 * 数据清单（名字取自各 flow 的断言，不能随便改）：
 *   · 租户 acme / chenb        —— 20-user-role-governance（在 acme 验建号下拉、在 chenb 验变更角色）、
 *                                 16 / 17-three-tier-*（chenb 租户管理员登录）
 *   · 组织「平台组」（default）  —— 16-three-tier-quota-verification、11-manual-org-assignment
 *
 * 走哪些口子：租户与默认组织只能走 SQL（见下）；组织、账号走管理 API（/api/admin/orgs、/api/users）。
 *   · 账号 demoadmin「演示管理员」（超管）/ demo「演示用户」（租户管理员），default 租户 —— 13-user-auth-verification(-simple)、
 *                                 12-org-isolation 的 TEST_USER_A
 *   · 账号 chenb（chenb 租户的租户管理员）—— 17-three-tier-tenant-role-chenb
 *   · **有用户归属的会话流量**（demo / demoadmin 名下各一把 key ＋ 3 个会话 × 3 轮真实请求）
 *                                 —— 13-session-analytics-users、16-session-analytics-system
 *                                    （栈自带流量的 owner_user 恒为空 ⇒ 不补，这些页面就是空的）
 *   · **历史日流量**（昨天 ＝ 19-closed-day 的对照夹具；上月 ＝ 真实流量克隆）
 *                                 —— 19-request-logs-time-ranges、19-closed-day-session-attribution
 *                                    （栈活着的时候才打得出流量 ⇒ 只有「今天」；昨天 / 上月两个档位是空的）
 *                                    造法与理由见 maestro/tools/seed-mock-history.sql。
 *
 * 口径：
 *   · 幂等：已存在就跳过；账号口令每次都重置成调用方传入的值（保证与本轮 runner 传给 Maestro 的一致）。
 *   · 口令不落仓：全部从环境变量读（见下）。本文件不含任何口令字面量。
 *   · 两件事只能走 SQL（管理 API 不提供），用 `docker exec -i $MOCK_PG_CONTAINER psql` 执行
 *     （mock 栈脚本 normalize_after_boot / ensure_default_org 的同款做法）：
 *     ① 给还没有默认组织的租户补默认组织 —— 触发器 ensure_user_has_org 在「租户没有默认组织」时
 *        拒绝建人，而运行时新建的租户不会自动得到一个 ⇒ 这一步必须排在建人**之前**；
 *     ② 清掉 fixture 账号的 must_change_password —— 建出来的账号默认带 TRUE（产品行为：首登改密），
 *        而 create / update / reset 三条路都只能写 TRUE；不清掉，登录会被「修改密码」弹窗接管。
 *
 * 用法：
 *   BASE_URL=http://127.0.0.1:18781 \
 *   LLM_GATEWAY_ADMIN_USER=... LLM_GATEWAY_ADMIN_PASSWORD=... \
 *   DEMOADMIN_PASSWORD=... DEMO_PASSWORD=... CHENB_PASSWORD=... \
 *   node maestro/tools/seed-mock-fixtures.mjs
 *
 * 退出码：0 = 就绪；1 = 失败（看 stderr）；2 = 量具失效（登录拿不到 token / 缺口令环境变量 /
 *         没法执行 SQL —— 例如对着远端栈跑）——这一种说明「没测到」，不是产品红。
 */
import { spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'

const BASE_URL = (process.env.BASE_URL || 'http://127.0.0.1:18781').replace(/\/$/, '')
const USER = process.env.LLM_GATEWAY_ADMIN_USER || 'admin'
const PASS = process.env.LLM_GATEWAY_ADMIN_PASSWORD || ''
if (!PASS) {
  console.error('seed-mock-fixtures: 缺 LLM_GATEWAY_ADMIN_PASSWORD')
  process.exit(2)
}

const REQUIRED_SECRETS = ['DEMOADMIN_PASSWORD', 'DEMO_PASSWORD', 'CHENB_PASSWORD']
const missingSecrets = REQUIRED_SECRETS.filter((k) => !process.env[k])
if (missingSecrets.length) {
  console.error('seed-mock-fixtures: 缺口令环境变量：' + missingSecrets.join(', ') + '（口令只从环境读，不落仓）')
  process.exit(2)
}

const created = []
const skipped = []

async function api(path, { method = 'GET', token = '', body = null } = {}) {
  const headers = { Accept: 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`
  if (body !== null) headers['Content-Type'] = 'application/json'
  const res = await fetch(BASE_URL + path, { method, headers, body: body === null ? undefined : JSON.stringify(body) })
  const text = await res.text()
  let json = null
  try { json = JSON.parse(text) } catch { /* 非 JSON ⇒ null */ }
  return { status: res.status, json, text }
}

const login = await api('/api/auth/token', { method: 'POST', body: { username: USER, password: PASS } })
const token = login.json?.access_token || ''
if (login.status !== 200 || !token) {
  console.error(`seed-mock-fixtures: 登录失败 HTTP ${login.status} ${login.text.slice(0, 160)}`)
  process.exit(2)
}

const list = (r) => (Array.isArray(r.json) ? r.json : Array.isArray(r.json?.items) ? r.json.items : [])

function runSql(what, sql) {
  // PG 容器名跟着栈的身份走（栈脚本用 MOCK_PROJECT 参数化：容器名 = <project>-pg）⇒ 对着私有实例跑时
  // SQL 落在私有库上，而不是默认的共享库。显式的 MOCK_PG_CONTAINER 仍然优先。
  const pg = process.env.MOCK_PG_CONTAINER || `${process.env.MOCK_PROJECT || 'lgw-mock-only'}-pg`
  const run = spawnSync('docker', ['exec', '-i', pg, 'psql', '-U', 'mocktest', '-d', 'llm_gateway_mock', '-v', 'ON_ERROR_STOP=1'], { input: sql, encoding: 'utf8' })
  if (run.error || run.status !== 0) {
    console.error(`seed-mock-fixtures: SQL 未能执行（${what}）：${run.error ? run.error.message : run.stderr.trim().slice(0, 200)}`)
    process.exit(2)
  }
}

// ── 租户 ＋ 默认组织（只能走 SQL，且必须先于建人）──────────────────────────
//   · 为什么不走 POST /api/admin/tenants：它会顺带建该租户的默认管理员，而此刻新租户还没有默认组织
//     ⇒ 触发器 ensure_user_has_org 拒绝建人 ⇒ 整个请求 500（"create default admin failed"）并回滚
//     —— 先有鸡还是先有蛋。生产由安装器处理这一步；mock 栈绕过安装器 ⇒ 这里直接落租户行
//     （与 tests/mock-system-test/run-mock-only.sh#ensure_default_org 同一思路）。
const TENANTS = [
  { code: 'acme', name: 'Acme 示例租户', description: 'Maestro fixture：非 default 租户（角色治理 flow 用）' },
  { code: 'chenb', name: 'chenb 示例租户', description: 'Maestro fixture：非 default 租户（三级配额 / 角色治理 flow 用）' },
]
const q = (s) => `'${String(s).replace(/'/g, "''")}'`
const tenantsNow = list(await api('/api/admin/tenants', { token })).map((t) => t.code)
for (const t of TENANTS) {
  if (tenantsNow.includes(t.code)) skipped.push(`tenant ${t.code}`)
  else created.push(`tenant ${t.code}`)
}
runSql('建租户 + 补默认组织', `${TENANTS.map((t) => `INSERT INTO tenants (code, name, status, description, contact_email)
VALUES (${q(t.code)}, ${q(t.name)}, 'active', ${q(t.description)}, '') ON CONFLICT (code) DO NOTHING;`).join('\n')}
INSERT INTO organizations (tenant_id, code, name, description, is_default, enabled, created_at, updated_at)
SELECT t.code, 'default', t.code || '_default_org',
       'Default organization for mock-only tenant ' || t.code,
       true, true, now(), now()
FROM tenants t
WHERE NOT EXISTS (SELECT 1 FROM organizations o WHERE o.tenant_id = t.code AND o.is_default = true)
ON CONFLICT (tenant_id, code) DO NOTHING;
`)

// ── 组织 ────────────────────────────────────────────────────────────────
// 「平台组」：default 租户下的一个普通组织（flow 按名字点进去看组织钱包 / 成员）。
const ORG = { tenant_id: 'default', code: 'platform', name: '平台组', description: 'Maestro fixture 组织' }
const orgsNow = list(await api(`/api/admin/orgs?tenant_id=${ORG.tenant_id}`, { token }))
let platformOrg = orgsNow.find((o) => o.code === ORG.code || o.name === ORG.name)
if (platformOrg) {
  skipped.push('org 平台组')
} else {
  const r = await api('/api/admin/orgs', { method: 'POST', token, body: ORG })
  if (r.status !== 200 && r.status !== 201) {
    console.error(`seed-mock-fixtures: 建组织 ${ORG.name} 失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
    process.exit(1)
  }
  platformOrg = list(await api(`/api/admin/orgs?tenant_id=${ORG.tenant_id}`, { token })).find((o) => o.code === ORG.code)
  created.push('org 平台组')
}

// ── 账号 ────────────────────────────────────────────────────────────────
// 角色：按 flow 自己写的规格（13-user-auth-verification 头注：demoadmin 是 super_admin、demo 是
// tenant_admin；它登录 demoadmin 后断言能看到「系统设置」）⇒ demoadmin = 超级管理员（显示名
// 「演示管理员」）、demo = 租户管理员（「演示用户」）、chenb = chenb 租户的租户管理员
// （显示名 chenb123：flow 17 登录后按它认人）。
const USERS = [
  { username: process.env.DEMOADMIN_USER || 'demoadmin', password: process.env.DEMOADMIN_PASSWORD, display_name: process.env.DEMOADMIN_DISPLAY_NAME || '演示管理员', role: 'super_admin', tenant_id: 'default' },
  { username: process.env.DEMO_USER || 'demo', password: process.env.DEMO_PASSWORD, display_name: process.env.DEMO_DISPLAY_NAME || '演示用户', role: 'tenant_admin', tenant_id: 'default', org_id: platformOrg?.id ?? undefined },
  { username: process.env.CHENB_USER || 'chenb', password: process.env.CHENB_PASSWORD, display_name: 'chenb123', role: 'tenant_admin', tenant_id: 'chenb' },
]
const fixtureUsernames = USERS.map((u) => u.username)
// 超级管理员**建不了也改不成**：管理 API 有角色治理规则「不能授予不低于自己的角色」
// （create / update 都拒）⇒ 这类账号先用 API 按 tenant_admin 建，再由下面的 SQL 提升到规格里的角色。
const apiRole = (role) => (role === 'super_admin' ? 'tenant_admin' : role)
const superAdmins = USERS.filter((u) => u.role === 'super_admin').map((u) => u.username)
for (const u of USERS) {
  const users = list(await api(`/api/users?tenant_id=${encodeURIComponent(u.tenant_id)}`, { token }))
  const existing = users.find((x) => x.username === u.username)
  if (!existing) {
    const r = await api('/api/users', { method: 'POST', token, body: { ...u, role: apiRole(u.role) } })
    if (r.status !== 200 && r.status !== 201) {
      console.error(`seed-mock-fixtures: 建账号 ${u.username} 失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
      process.exit(1)
    }
    created.push(`user ${u.username}`)
    continue
  }
  // 已存在 ⇒ 口令对齐成调用方这一轮的值（PUT password 会重新置 must_change_password=TRUE，由下面的 SQL 清）。
  //   角色不在这里对齐：非超管的角色若与规格不符，同样交给下面的 SQL（同一条口径）。
  const r = await api(`/api/users/${existing.id}`, { method: 'PUT', token, body: { password: u.password } })
  if (r.status !== 200) {
    console.error(`seed-mock-fixtures: 重置账号 ${u.username} 口令失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
    process.exit(1)
  }
  skipped.push(`user ${u.username}（口令已对齐）`)
}

// ── SQL：角色对齐到规格 ＋ 清掉 fixture 账号的「首登必须改密」──────────────────
const allNames = fixtureUsernames.map(q).join(', ')
runSql('角色对齐 + 清 must_change_password', `${USERS.map((u) => `UPDATE users SET role = ${q(u.role)}, updated_at = now() WHERE username = ${q(u.username)} AND role <> ${q(u.role)};`).join('\n')}
UPDATE users SET must_change_password = FALSE, updated_at = now()
WHERE username = ANY (ARRAY[${allNames}]::text[]) AND must_change_password = TRUE;
${superAdmins.length ? `-- 超管 fixture（${superAdmins.join('、')}）：管理 API 不允许授予，只能在这里落` : ''}`)

// ── 端点协议夹具供应商（23-provider-endpoint-table）─────────────────────────
//   该 flow 的头注写明「前提由调用方预置，flow 自己不建数据」：一个临时供应商，预置两条协议端点
//   （openai-completions 主端点 ＋ openai-responses）。flow 每跑一次会删掉非主端点那条 ⇒ 每次运行前补齐。
//   · 供应商 code **不以 mock-vendor- 开头**：栈门 G3 数的是「恰好 4 个 mock 厂商」，混进去会红；
//     非 mock 供应商按栈自己的归一化规则禁用（tests/mock-system-test/run-mock-only.sh#normalize_after_boot
//     里同一条 UPDATE）⇒ 它不参与路由、名下没有凭据 ⇒ 不会被探测。
//   · base_url 用 .invalid 顶级域：保证永远解析不到 —— 这两条端点只为「页面渲染 ＋ 删主端点 409 负控」而存在。
//   · 端点行走管理 API（PUT …/endpoints/{protocol}）：与页面上的「保存」是同一个写入口（校验、置主、缓存失效都在里面）。
//   ★ 这一段失败**不让种子整体失败**：它是单个 flow 的前置，不该连带拿掉其余 fixture 的口令注入；
//     失败时在末行写明「未就绪」，对应 flow 自己会红、原因在这里能看到。
const ENDPOINT_PROVIDER = { code: 'maestro-endpoint-fixture', name: 'Mock 端点协议夹具', base: 'https://maestro-endpoint-fixture.invalid' }
const ENDPOINT_ROWS = [
  { protocol: 'openai-completions', base_url: `${ENDPOINT_PROVIDER.base}/v1`, is_primary: true, weight: 100 },
  { protocol: 'openai-responses', base_url: `${ENDPOINT_PROVIDER.base}/responses`, is_primary: false, weight: 50 },
]
let endpointNote = '端点夹具：未就绪'
try {
  let prov = list(await api('/api/providers', { token })).find((p) => p.code === ENDPOINT_PROVIDER.code)
  if (!prov) {
    const r = await api('/api/providers', {
      method: 'POST', token,
      body: { code: ENDPOINT_PROVIDER.code, display_name: ENDPOINT_PROVIDER.name, base_url: `${ENDPOINT_PROVIDER.base}/v1`, protocol: 'openai-completions' },
    })
    if (!(r.status === 200 || r.status === 201) || !r.json?.id) throw new Error(`建夹具供应商失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
    prov = { id: r.json.id }
    created.push(`provider ${ENDPOINT_PROVIDER.code}`)
  } else {
    skipped.push(`provider ${ENDPOINT_PROVIDER.code}`)
  }
  runSql('禁用端点夹具供应商', `UPDATE providers SET enabled = false, manual_disabled = true, updated_at = now()
WHERE code = ${q(ENDPOINT_PROVIDER.code)} AND (enabled = true OR COALESCE(manual_disabled, false) = false);`)
  const now = await api(`/api/providers/${prov.id}/endpoints`, { token })
  if (now.status !== 200 || !Array.isArray(now.json?.endpoints)) throw new Error(`读端点列表失败 HTTP ${now.status} ${now.text.slice(0, 160)}`)
  for (const row of ENDPOINT_ROWS) {
    const have = now.json.endpoints.find((e) => e.protocol === row.protocol)
    if (have && have.is_primary === row.is_primary) continue
    const r = await api(`/api/providers/${prov.id}/endpoints/${row.protocol}`, { method: 'PUT', token, body: row })
    if (!(r.status === 200 || r.status === 201 || r.status === 204)) throw new Error(`写端点 ${row.protocol} 失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
    created.push(`endpoint ${row.protocol}${row.is_primary ? '（主）' : ''}`)
  }
  const [rowA, rowB] = ENDPOINT_ROWS
  endpointNote = `端点夹具供应商 #${prov.id}（两条协议端点就绪） ENDPOINT_PROVIDER_ID=${prov.id} ENDPOINT_A_BASE_URL=${rowA.base_url} ENDPOINT_B_BASE_URL=${rowB.base_url}`
} catch (err) {
  console.error(`seed-mock-fixtures: 端点夹具未就绪（23-provider-endpoint-table 会红）：${err.message}`)
}

// ── 用户归属的会话流量 ──────────────────────────────────────────────────
//   为什么：会话分析一族 flow（13-session-analytics-users / 16-session-analytics-system …）按「人 × 模型 ×
//   会话」看数。栈自带的流量（压测 / 冒烟）全走环境静态键 ⇒ owner_user 恒为空 ⇒ 这些页面在 mock 上
//   是空的，flow 红在「行不存在」。
//   ⇒ 用**属于 fixture 用户**的 API key 打一小批带会话头的真实请求（照常过网关、打到 mock 上游）。
//   · 只给 default 租户的账号打（mock 的四个厂商只挂在 default 上）。
//   · 幂等：key 已存在且已经被用过（total_requests > 0）就不再打 ⇒ 重复跑不会把用量越叠越多。
//   · key 明文只在内存里用一次，不落盘、不打日志（已存在的 key 用 reveal 接口取回）。
const TRAFFIC_SESSIONS = Number(process.env.FIXTURE_TRAFFIC_SESSIONS || 3) // 每人几个会话
const TRAFFIC_ROUNDS = Number(process.env.FIXTURE_TRAFFIC_ROUNDS || 3) // 每会话几轮
const TRAFFIC_MODELS = ['mock-model-fast', 'mock-model-long'] // 两个模型 ⇒ 画像里的「模型数」> 1
const trafficUsernames = []
const trafficFailures = []
for (const u of USERS.filter((x) => x.tenant_id === 'default')) {
  const alias = `maestro-fixture-${u.username}`
  // 只认未吊销的 key：吊销的（例如换过 SecretKey 之后旧哈希失效的那批）不算「已存在」⇒ 重新建一把。
  const keys = list(await api(`/api/keys?owner=${encodeURIComponent(u.username)}`, { token })).filter((k) => k.status !== 'revoked')
  let key = keys.find((k) => k.key_alias === alias)
  let rawKey = ''
  if (!key) {
    const r = await api('/api/keys', {
      method: 'POST',
      token,
      body: { application_code: 'mock-vendor-alpha', tenant_id: u.tenant_id, key_alias: alias, owner_user: u.username },
    })
    if ((r.status !== 200 && r.status !== 201) || !r.json?.api_key) {
      console.error(`seed-mock-fixtures: 给 ${u.username} 建 fixture key 失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
      process.exit(1)
    }
    key = { id: r.json.id, status: r.json.status || 'active' }
    rawKey = r.json.api_key
    created.push(`api key ${alias}`)
  }
  if (key.status && key.status !== 'active') {
    const r = await api(`/api/keys/${key.id}/approve`, { method: 'POST', token })
    if (r.status !== 200) {
      console.error(`seed-mock-fixtures: 批准 ${alias} 失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
      process.exit(1)
    }
  }
  if (!rawKey) {
    const r = await api(`/api/keys/${key.id}/reveal`, { token })
    rawKey = r.json?.api_key || ''
    if (!rawKey) {
      console.error(`seed-mock-fixtures: 取回 ${alias} 明文失败 HTTP ${r.status} ${r.text.slice(0, 160)}`)
      process.exit(1)
    }
  }
  if (!key.id) {
    const again = list(await api(`/api/keys?owner=${encodeURIComponent(u.username)}`, { token })).find((k) => k.key_alias === alias)
    key.id = again?.id
  }
  if (Number(key.total_requests || 0) > 0) {
    skipped.push(`traffic ${u.username}（已有用量）`)
    trafficUsernames.push(u.username)
    continue
  }
  let sent = 0
  for (let s = 1; s <= TRAFFIC_SESSIONS; s++) {
    const sid = `mz-fx-${u.username}-${s}`
    for (let round = 1; round <= TRAFFIC_ROUNDS; round++) {
      const model = TRAFFIC_MODELS[(s + round) % TRAFFIC_MODELS.length]
      const res = await fetch(`${BASE_URL}/v1/chat/completions`, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${rawKey}`,
          'Content-Type': 'application/json',
          'X-Gw-Session-Id': sid, // 与压测脚本同一对会话头（X-Gw-Session-Id 供网关内识别，X-Session-Id 是兼容头）
          'X-Session-Id': sid,
        },
        body: JSON.stringify({ model, messages: [{ role: 'user', content: `maestro fixture ${sid} turn ${round}` }], max_tokens: 32, stream: false }),
        signal: AbortSignal.timeout(60_000),
      }).catch((err) => ({ status: 0, text: async () => String(err?.message || err) }))
      if (res.status === 200) sent++
      else trafficFailures.push(`${u.username}/${sid}#${round} ${model}: HTTP ${res.status} ${(await res.text()).slice(0, 120)}`)
    }
  }
  if (trafficFailures.length) break
  created.push(`traffic ${u.username}（${sent} 次请求 / ${TRAFFIC_SESSIONS} 个会话 / ${TRAFFIC_MODELS.length} 个模型）`)
  trafficUsernames.push(u.username)
}
if (trafficFailures.length) {
  for (const f of trafficFailures.slice(0, 5)) console.error(`seed-mock-fixtures: 会话流量失败 ${f}`)
  process.exit(1)
}

// ── 历史日流量（昨天 / 上月）─────────────────────────────────────────────
//   为什么需要：栈的流量全是「栈活着的时候」打的 ⇒ 只有今天；按时间档位取数的 flow 在
//   「昨天」「上月」两个档位上是空集。造法（昨天放哪几笔、金额是多少、上月克隆到哪几天）
//   全在 seed-mock-history.sql 里，这里只负责：执行 ⇒ 等统计投影落定 ⇒ 报数。
//   顺序：必须排在上面「有用户归属的会话流量」之后 —— 历史夹具是克隆一条真实请求造出来的。
//   幂等：SQL 内部按（锚点、造法版本）记账 ⇒ 同一天重复跑是空操作；隔天 / 跨月自动重新落锚。
const historySql = readFileSync(new URL('./seed-mock-history.sql', import.meta.url), 'utf8')
const history = spawnSync(
  'docker',
  ['exec', '-i', process.env.MOCK_PG_CONTAINER || `${process.env.MOCK_PROJECT || 'lgw-mock-only'}-pg`,
    'psql', '-U', 'mocktest', '-d', 'llm_gateway_mock', '-v', 'ON_ERROR_STOP=1', '-tA', '-f', '-'],
  { input: historySql, encoding: 'utf8' },
)
if (history.error || history.status !== 0) {
  console.error(`seed-mock-fixtures: 历史日流量没造上：${history.error ? history.error.message : (history.stderr || '').trim().slice(-400)}`)
  process.exit(1)
}
const historyNotices = (history.stderr || '').split('\n').filter((l) => l.includes('[mock-history]'))
const pgOf = (sql) => {
  const run = spawnSync('docker',
    ['exec', '-i', process.env.MOCK_PG_CONTAINER || `${process.env.MOCK_PROJECT || 'lgw-mock-only'}-pg`,
      'psql', '-U', 'mocktest', '-d', 'llm_gateway_mock', '-tA', '-c', sql],
    { encoding: 'utf8' })
  return (run.stdout || '').trim()
}
// 统计页读的是 usage_facts → request_metrics 的**投影**（网关的 worker 异步落）⇒ 事实行入库不等于页面读得到。
let historyLine = '历史日流量：未造（栈里还没有可克隆的真实请求 —— 先打一笔流量再重跑；依赖它的 19-* 两个 flow 会红在没数据）'
if (!historyNotices.some((l) => l.includes('未造'))) {
  const expect = Number(pgOf(`SELECT count(*) FROM public.usage_facts u JOIN public._maestro_history_fixture f
    ON f.tag = 'closed_day' AND u.request_id = ANY (f.request_ids)`)) || 0
  let projected = 0
  for (let i = 0; i < 20 && projected < expect; i++) {
    projected = Number(pgOf(`SELECT count(*) FROM public.request_metrics_projection p JOIN public._maestro_history_fixture f
      ON f.tag = 'closed_day' AND p.request_id = ANY (f.request_ids)`)) || 0
    if (projected < expect) await new Promise((r) => setTimeout(r, 1500))
  }
  if (projected < expect) {
    console.error(`seed-mock-fixtures: 历史日事实已入库但统计投影没落定（${projected} / ${expect}）⇒ 统计页读不到昨天的夹具`)
    process.exit(1)
  }
  const prevMonth = pgOf(`SELECT count(*) FROM public.request_logs_with_current_month r JOIN public._maestro_history_fixture f
    ON f.tag = 'prev_month' AND r.request_id = ANY (f.request_ids)`)
  historyLine = `历史日流量：昨天 ${projected} 笔（含无会话业务 1 笔 ＋ 付费探测 1 笔）、上月 ${prevMonth} 笔`
}

console.log(`seed-mock-fixtures: 就绪（新建 ${created.length}：${created.join('、') || '无'}；已存在 ${skipped.length}：${skipped.join('、') || '无'}）
有用户归属的会话流量：${trafficUsernames.join('、') || '无'}；${historyLine}；${endpointNote}；fixture 账号口令取自环境变量 DEMOADMIN_PASSWORD / DEMO_PASSWORD / CHENB_PASSWORD（不落仓）`)
