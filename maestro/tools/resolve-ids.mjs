#!/usr/bin/env node
/**
 * maestro/tools/resolve-ids.mjs —— 从**活着的网关**解析 Maestro 动态路由需要的真实 ID。
 *
 * 为什么需要它：maestro/flows/*.yaml 里有 16 处动态路由参数（`${PROVIDER_ID}`、
 * `${TENANT_CODE}`、`${REQUEST_ID}`…）。Maestro 的 `${}` 只做字符串替换，不会去
 * 问后端 ⇒ 不喂真值就会退化成 `/providers/`、`?tenant=` 这种**打不开的 URL**，
 * 断言必然红，而红的原因与被测页面无关。
 *
 * 口径：每个变量都尽量取**活系统里真实存在**的那一条；确实没有数据的
 * （本机没有审批、没有订单）会给一个**格式合法但不存在**的哨兵值，
 * 并在 stderr 上标明 —— 这类页面的断言必须降级为 optional（见 flows 里的注释）。
 *
 * 用法：
 *   node maestro/tools/resolve-ids.mjs                # 输出 KEY=VALUE 行
 *   node maestro/tools/resolve-ids.mjs --json         # 输出 JSON
 *   BASE_URL=... node maestro/tools/resolve-ids.mjs   # 换网关
 *
 * 凭据：只从**仓根 .env.local** 读（LLM_GATEWAY_ADMIN_USER / _PASSWORD）。
 * 口令不出现在 argv、不落盘、不打印。
 */
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(HERE, '..', '..')
const BASE_URL = (process.env.BASE_URL || 'http://127.0.0.1:8782').replace(/\/$/, '')
const AS_JSON = process.argv.includes('--json')

function readEnvFile(path) {
  const out = {}
  let text
  try {
    text = readFileSync(path, 'utf8')
  } catch {
    return out
  }
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const eq = line.indexOf('=')
    if (eq < 0) continue
    const k = line.slice(0, eq).trim()
    let v = line.slice(eq + 1).trim()
    if ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'"))) v = v.slice(1, -1)
    out[k] = v
  }
  return out
}

const envFile = process.env.LLMGW_ENV_FILE || resolve(REPO_ROOT, '.env.local')
const env = readEnvFile(envFile)
const USER = process.env.LLM_GATEWAY_ADMIN_USER || env.LLM_GATEWAY_ADMIN_USER
const PASS = process.env.LLM_GATEWAY_ADMIN_PASSWORD || env.LLM_GATEWAY_ADMIN_PASSWORD
if (!USER || !PASS) {
  console.error(`resolve-ids: 仓根 ${envFile} 里没有 LLM_GATEWAY_ADMIN_USER / _PASSWORD`)
  process.exit(2)
}

async function api(path, { method = 'GET', token = '', body = null } = {}) {
  const headers = { Accept: 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`
  if (body !== null) headers['Content-Type'] = 'application/json'
  const res = await fetch(BASE_URL + path, {
    method,
    headers,
    body: body === null ? undefined : JSON.stringify(body),
  })
  const text = await res.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    /* 非 JSON 响应（404 页面等）→ json 保持 null */
  }
  return { status: res.status, json, text }
}

const login = await api('/api/auth/token', { method: 'POST', body: { username: USER, password: PASS } })
if (login.status !== 200) {
  console.error(`resolve-ids: 登录失败 HTTP ${login.status} ${login.text.slice(0, 160)}`)
  process.exit(2)
}
const token = login.json?.access_token || ''
if (!token) {
  console.error('resolve-ids: 登录响应里没有 access_token')
  process.exit(2)
}

const missing = []
const values = {}

async function take(name, path, pick, fallback = null) {
  const r = await api(path, { token })
  if (r.status !== 200 || r.json === null) {
    missing.push(`${name}  ← ${path} HTTP ${r.status}`)
    if (fallback !== null) values[name] = fallback
    return
  }
  const v = pick(r.json)
  if (v === undefined || v === null || v === '') {
    missing.push(`${name}  ← ${path} 没有可用数据`)
    if (fallback !== null) values[name] = fallback
    return
  }
  values[name] = String(v)
}

// ── 租户 ──────────────────────────────────────────────────────────────────
// ★ 整站租户 default 优先，不取列表首项：列表按 code 字母序返回，一旦栈里有 acme / chenb
//   这类 fixture 租户（maestro/tools/seed-mock-fixtures.mjs 会种），首项就不再是 default
//   ⇒ 租户详情页 / 租户门户类 flow 会被打到别的租户上（断言红在「租户不对」，与页面无关）。
await take('TENANT_CODE', '/api/admin/tenants', (j) => {
  const list = Array.isArray(j) ? j : Array.isArray(j?.items) ? j.items : []
  return (list.find((t) => t?.code === 'default') ?? list[0])?.code
}, 'default')
values.TENANT_ID = values.TENANT_CODE // 路由参数就是租户 code（TenantDetailView.vue:33）

// ── 供应商 / 密钥 ─────────────────────────────────────────────────────────
// ★ 必须挑**启用中**的那一条，不能拿列表首项：
//   mock-only 栈的 G2 门会把所有非 mock 供应商**禁用**（压测拓扑要求），
//   而列表首项往往正是被禁用的一条 ⇒ 详情页直接回「invalid provider id」
//   （ProviderDetailView 的错误条）⇒ flow 的断言必红，**与代码无关**。
//   判据：优先 enabled === true 的首项；没有启用项才回落列表首项。
// ★ 2026-11-22 修复：密钥还需排除 status === 'revoked'，否则详情页会 404
//   （getKeyDetail 默认不返回 revoked key，前端未传 include_revoked）
const pickEnabled = (j, field = 'id', excludeRevoked = false) => {
  const list = Array.isArray(j) ? j : Array.isArray(j?.items) ? j.items : []
  if (list.length === 0) return undefined
  const on = list.find((x) => {
    if (!x || x.enabled !== true) return false
    if (excludeRevoked && x.status === 'revoked') return false
    return true
  })
  return (on ?? list[0])?.[field]
}
await take('PROVIDER_ID', '/api/providers', (j) => pickEnabled(j, 'id'))
await take('API_KEY_ID', '/api/keys', (j) => pickEnabled(j, 'id', true))

// ── 请求日志 ──────────────────────────────────────────────────────────────
await take('REQUEST_ID', '/api/logs?limit=5', (j) => j?.items?.[0]?.request_id)

// ── 会话族 ────────────────────────────────────────────────────────────────
const sess = await api('/api/admin/sessions?limit=5', { token })
const firstSession = sess.status === 200 ? sess.json?.sessions?.[0] : null
if (firstSession) {
  values.SESSION_ID = firstSession.session_id
  if (firstSession.current_credential_id) values.CREDENTIAL_ID = firstSession.current_credential_id
  if (firstSession.api_key_id) {
    // 2026-11-23 修复：会话的 api_key_id 可能挂在**已吊销**的 key 上。
    // 上面列表侧 pickEnabled 已排除 revoked；这里覆盖前同样要校验，否则
    // 覆盖成 revoked key 后密钥详情页必 404（详情接口默认不返回 revoked，
    // 与前端页面可见性完全一致）——探一下详情接口，404 就不覆盖。
    const sessKey = await api(`/api/keys/${firstSession.api_key_id}`, { token })
    if (sessKey.status === 200) values.API_KEY_ID = firstSession.api_key_id
  }
} else {
  missing.push('SESSION_ID  ← /api/admin/sessions 没有会话')
}

// ── 会话画像三个维度 ──────────────────────────────────────────────────────
await take('CLIENT_ID', '/api/admin/session-analytics/v2/clients', (j) => j?.clients?.[0]?.client_id && encodeURIComponent(j.clients[0].client_id))
await take('TASK_ID', '/api/admin/session-analytics/v2/tasks', (j) => j?.tasks?.[0]?.task_id && encodeURIComponent(j.tasks[0].task_id))
// 画像详情沿用列表的租户和精确查询窗口。
await take('SESSION_OWNER', '/api/admin/session-analytics/v2/users', (j) => {
  const row = j?.ready && j.users?.[0]
  if (!row?.owner_user) return undefined
  const scope = new URLSearchParams()
  if (row.tenant_id) scope.set('tenant_id', row.tenant_id)
  if (j.usage_meta?.window_start && j.usage_meta?.window_end) {
    scope.set('start_time', j.usage_meta.window_start)
    scope.set('end_time', j.usage_meta.window_end)
  }
  const owner = encodeURIComponent(row.owner_user)
  return scope.size ? `${owner}?${scope}` : owner
}, 'unknown')

// ── 路由工作类型 ──────────────────────────────────────────────────────────
await take('WORK_TYPE_KEY', '/api/admin/work-types', (j) => j?.[0]?.key)

// ── 探活详情页的 ?model= 参数 ─────────────────────────────────────────────
// /probe-health/detail 的所有数据（节点/路由/决策/监控/探活/价格）都按单个模型组织
// ⇒ 不带 ?model= 时页面只渲染「未指定模型」空态（实测 2026-10-28 R176）。
// 取值口径 = 探活看板里的 raw_model_name（ProbeHealthDetailView 用它调
// /api/admin/probe/model/<name>/nodes）。
await take('MODEL_NAME', '/api/admin/probe/dashboard', (j) => j?.models?.[0]?.raw_model_name)

// ── 请求日志「今天」档位 ─────────────────────────────────────────────────
// ★ 19-request-logs-time-ranges 断言「切到今天后列表有数据」。凌晨整点后「今天」可能确实
//   还没有请求 ⇒ 那是预期内的空集、不是缺陷 ⇒ 这里按 API 实况把该档换成「昨天」
//   （口径与 maestro/run-request-logs-time-ranges.sh#compute_today_preset 相同；
//    后者对着 211 时靠预置会话的 cookie，这里靠上面登录拿到的 token）。
{
  const pad = (n) => String(n).padStart(2, '0')
  const now = new Date()
  const localMidnight = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const isoLocal = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
  const offsetMin = -now.getTimezoneOffset()
  const sign = offsetMin >= 0 ? '+' : '-'
  const offset = `${sign}${pad(Math.floor(Math.abs(offsetMin) / 60))}:${pad(Math.abs(offsetMin) % 60)}`
  const q = new URLSearchParams({ from: isoLocal(localMidnight) + offset, to: now.toISOString().replace(/\.\d{3}Z$/, 'Z'), page_size: '1' })
  const r = await api(`/api/logs?${q}`, { token })
  const count = Number(r.json?.count)
  values.TODAY_PRESET_ID = Number.isFinite(count) && count > 0 ? 'kx-dr-preset-today' : 'kx-dr-preset-yesterday'
  if (!(Number.isFinite(count) && count > 0)) missing.push('TODAY_PRESET_ID  ← 今天还没有请求（已换成「昨天」档）')
}

// ── 审批 / 订单（本机可能压根没有数据） ────────────────────────────────────
await take('APPROVAL_ID', '/api/admin/approvals', (j) => j?.items?.[0]?.id, '0')
await take('ORDER_ID', '/api/admin/maas/orders', (j) => j?.items?.[0]?.id, '0')

if (missing.length) {
  console.error('resolve-ids: 以下变量在本机没有真实数据（已用哨兵值兜底，断言须降级 optional）：')
  for (const m of missing) console.error('  · ' + m)
}

if (AS_JSON) {
  console.log(JSON.stringify(values, null, 2))
} else {
  for (const [k, v] of Object.entries(values)) console.log(`${k}=${v}`)
}
