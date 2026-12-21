/**
 * Dual-mode product edition + runtime Maintain detection.
 *
 * - Customer / gateway console (default): llm-gateway-go SPA is the
 *   post-login admin UI. Ops center lives in Maintain SPA and is NOT
 *   present in Gateway menus unless Maintain is reachable.
 * - Runtime probe: GET /maintain-api/healthz — when ai-native-maintain
 *   is co-deployed (local or same-origin), inject the ops-center group.
 * - Override: VITE_SHOW_OPS_PLATFORM=true|false forces show/hide.
 *
 * ★ 2026-12-21（L451 轮）：★ **页面面与 API 面必须分开** ★
 *   —— 「运维台可用吗」的探测打的是 **API 面**，而「跳过去」的落点是
 *   **页面面** ⇒ ★ 两个面**可以一个通一个不通** ⇒ 探测答「可用」而落点答 503。
 */

export const MAINTAIN_API_BASE = String(import.meta.env.VITE_MAINTAIN_API_BASE || '/maintain-api')

/**
 * Maintain **页面**面的宿主前缀（ai-native-maintain SPA 的落点）。
 *
 * ★ 2026-12-21（L451 轮 · 访客跳运维台红单根修）：211 生产实证（只读核对）
 *   · API 面：/maintain-api/healthz → **200**
 *     （{"service":"ai-native-maintain","status":"ok"}）；
 *   · 页面面：**直连网关容器端口**（8781/8783）的 /maintain/* → **503**
 *     （cmd/gateway/maintain_proxy.go#serveMaintainUnavailablePage 的兜底页
 *     「运维平台暂时不可用 请稍后重试或联系支持。」）；
 *   · 而**经 nginx 的 /maintain/** → **200**（nginx 侧有 maintain SPA 的
 *     alias：location ^~ /maintain/ ⇒ /opt/kaixuan/ai-native-maintain/web/maintain/）
 *     ⇒ ★ 两面分裂的**边界是 nginx**：过了 nginx 就通，直连容器就不通。
 * ★ 后果：访客被 `window.location.replace('/maintain/home')` 弹到 503 页
 *   ⇒ 访客永远看不到登录弹窗 ⇒ Maestro 01-public-guest 的 / 断言红。
 */
export const MAINTAIN_PAGE_BASE = String(import.meta.env.VITE_MAINTAIN_PAGE_BASE || '/maintain')

type TriState = 'unknown' | 'available' | 'unavailable'

let maintainState: TriState = 'unknown'
let probePromise: Promise<boolean> | null = null

// ★ 2026-12-21（L451 轮）：页面面的可达性**独立**于 API 面 ★
//   —— 两个面可以一个通一个不通（211 实测：API 200 / 直连容器页面 503）。
//   ⇒ 合用一份状态会把「API 通」当成「页面通」⇒ 访客被弹到 503 页。
let maintainPageState: TriState = 'unknown'
let maintainPageProbePromise: Promise<boolean> | null = null

const listeners = new Set<() => void>()

function envOpsOverride(): boolean | null {
  const raw = String(import.meta.env.VITE_SHOW_OPS_PLATFORM || '').toLowerCase()
  if (raw === 'true' || raw === '1' || raw === 'yes') return true
  if (raw === 'false' || raw === '0' || raw === 'no') return false
  return null
}

/**
 * Whether the ops-center nav group should be visible right now.
 *
 * audit 2026-07-22 (A): 探测到 maintain 可达时，运维中心菜单优先用 maintain
 * 远程 `/maintain-api/menu/ops` 返回的超集；否则降级到本地 6 项兜底，
 * vibecoding 始终由本地菜单挂载（不在 maintain 描述里）。
 */
export function showOpsPlatform(): boolean {
  const forced = envOpsOverride()
  if (forced !== null) return forced
  return maintainState === 'available'
}

/**
 * Core node = ai-native-maintain co-deployed (same-origin healthz OK).
 * Super-admin + core node → full「运维中心」; otherwise customer「更新与激活」.
 */
export function isCoreNode(): boolean {
  return showOpsPlatform()
}

/** Cached remote ops menu (maintain). `null` while loading or when absent. */
let remoteOpsMenu: OpsMenuGroup[] | null = null
let remoteOpsMenuAt = 0
let remoteOpsMenuPromise: Promise<OpsMenuGroup[] | null> | null = null
const REMOTE_OPS_MENU_TTL_MS = 5 * 60_000

export type OpsMenuItem = {
  path: string
  /**
   * 2026-10-27（第 10 增量 · 应用外壳 i18n 化）：`label` 由**必填**改为**可选**。
   * 本地兜底菜单（LOCAL_OPS_MENU）现在只带 `labelKey` ⇒ 值在语言包里，
   * 代码里不再留一份中文副本（避免两份真值漂移 —— 实测 appNav.ts 的
   * 'License管理' 与语言包的 'License 管理' 早已不一致）。
   * ⚠ 远端 maintain 菜单仍只有 `label`（后端下发中文）⇒ 那条路走的是
   *   `label` 兜底，属于「后端下发的中文」工作线，尚未处理。
   */
  label?: string
  labelKey?: string
  icon?: string
  super?: boolean
  hide_for_tenant?: boolean
  external?: boolean
  sort?: number
}

export type OpsMenuGroup = {
  id: string
  /** 同上：可选；本地兜底组只带 `labelKey`。 */
  label?: string
  labelKey?: string
  items: OpsMenuItem[]
}

export type OpsMenuDocument = { version: number; groups: OpsMenuGroup[] }

async function loadRemoteOpsMenu(force = false): Promise<OpsMenuGroup[] | null> {
  // Do not gate on showOpsPlatform(): that races with probeMaintainAvailable
  // (state starts unknown → false) and permanently fell back to LOCAL_OPS_MENU.
  // A successful menu/ops fetch is itself proof maintain is reachable.
  const now = Date.now()
  if (!force && remoteOpsMenu && now - remoteOpsMenuAt < REMOTE_OPS_MENU_TTL_MS) {
    return remoteOpsMenu
  }
  if (!force && remoteOpsMenuPromise) return remoteOpsMenuPromise
  remoteOpsMenuPromise = (async () => {
    try {
      const res = await fetch(`${MAINTAIN_API_BASE}/menu/ops?tenant_id=default`, {
        credentials: 'omit',
        cache: 'no-store',
      })
      if (!res.ok) return null
      const doc = (await res.json()) as OpsMenuDocument
      remoteOpsMenu = doc.groups || []
      remoteOpsMenuAt = Date.now()
      if (maintainState !== 'available') {
        maintainState = 'available'
        notify()
      }
      return remoteOpsMenu
    } catch {
      return null
    } finally {
      remoteOpsMenuPromise = null
    }
  })()
  return remoteOpsMenuPromise
}

/**
 * Local fallback menu (when maintain is unreachable or remote menu not yet fetched).
 *
 * ★ 2026-10-27（第 10 增量）：本地兜底菜单原先 7 条全是硬编码中文 `label`，
 *   而这些条目在语言包里**本来就有对应的键**（nav.item.ops* / nav.group.opsplatform）
 *   ⇒ 现在只留 `labelKey`，值由语言包提供（唯一真值）。
 */
export const LOCAL_OPS_MENU: OpsMenuGroup[] = [
  {
    id: 'opsplatform',
    labelKey: 'nav.group.opsplatform',
    items: [
      // 中心专属（无自动更新——菜单归属网关系统设置，见 docs/product-ia/10）
      { path: '/maintain/ops/overview', labelKey: 'nav.item.opsOverview', icon: '🧭', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/center', labelKey: 'nav.item.opsCenter', icon: '🖥️', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/releases', labelKey: 'nav.item.opsReleases', icon: '🚀', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/downloads', labelKey: 'nav.item.opsDownloads', icon: '📦', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/licenses', labelKey: 'nav.item.opsLicenses', icon: '🔑', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/faults', labelKey: 'nav.item.opsFaults', icon: '⚠️', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/upgrade-tasks', labelKey: 'nav.item.opsUpgradeTasks', icon: '📋', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/telemetry-sampling', labelKey: 'nav.item.opsTelemetrySampling', icon: '📶', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/subscriptions', labelKey: 'nav.item.opsSubscriptions', icon: '💳', super: true, hide_for_tenant: true, external: true },
      { path: '/maintain/ops/settings', labelKey: 'nav.item.opsSettings', icon: '⚙️', super: true, hide_for_tenant: true, external: true },
    ],
  },
]

/** Resolve the ops-center menu (remote superset if available, else local fallback). */
export async function resolveOpsMenu(): Promise<OpsMenuGroup[]> {
  const remote = await loadRemoteOpsMenu()
  if (remote && remote.length) return remote
  return LOCAL_OPS_MENU
}

export function isMaintainProbed(): boolean {
  return maintainState !== 'unknown' || envOpsOverride() !== null
}

export function onMaintainAvailabilityChange(cb: () => void): () => void {
  listeners.add(cb)
  return () => listeners.delete(cb)
}

function notify() {
  listeners.forEach((cb) => {
    try {
      cb()
    } catch {
      /* ignore listener errors */
    }
  })
}

/**
 * Probe same-origin Maintain health. Safe to call repeatedly; caches result.
 * Returns true when ai-native-maintain is reachable.
 */
export async function probeMaintainAvailable(force = false): Promise<boolean> {
  const forced = envOpsOverride()
  if (forced !== null) {
    maintainState = forced ? 'available' : 'unavailable'
    notify()
    return forced
  }

  if (!force && maintainState !== 'unknown') {
    return maintainState === 'available'
  }
  if (!force && probePromise) return probePromise

  const currentProbe = (async () => {
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
    const timer = controller ? window.setTimeout(() => controller.abort(), 2500) : 0
    try {
      const res = await fetch(`${MAINTAIN_API_BASE}/healthz`, {
        method: 'GET',
        credentials: 'omit',
        cache: 'no-store',
        signal: controller?.signal,
      })
      const contentType = res.headers.get('content-type') || ''
      maintainState = res.ok && contentType.toLowerCase().includes('json')
        ? 'available'
        : 'unavailable'
    } catch {
      maintainState = 'unavailable'
    } finally {
      if (timer) window.clearTimeout(timer)
    }
    notify()
    return maintainState === 'available'
  })()
  probePromise = currentProbe
  try {
    return await currentProbe
  } finally {
    if (probePromise === currentProbe) probePromise = null
  }
}

/**
 * Probe the Maintain **page** surface — i.e. the surface a guest is actually
 * redirected to.
 *
 * ★ 2026-12-21（L451 轮 · 访客跳运维台红单根修）：★ 为什么需要这个独立的探测 ★
 *
 *	★ `probeMaintainAvailable()` 问的是「**API 面**通不通」
 *	  （GET /maintain-api/healthz），而访客跳转的落点是「**页面面**」
 *	  （/maintain/…）★ ⇒ ★ 两个面**可以一个通一个不通** ★
 *	  ⇒ ★ 探测答「可用」⇒ 前端把访客弹到页面面 ⇒ 而页面面 503
 *	  ⇒ ⇒ 访客看到「运维平台暂时不可用」而不是登录弹窗
 *	  ⇒ ⇒ Maestro 01-public-guest 的 / 断言红（且 5 条 flow 集体红在同一根因上）。
 *
 *	★ 211 生产实证（2026-12-21 只读核对）：
 *	  · API 面 200（maintain 服务在 172.21.0.1:8082，容器可达）；
 *	  · 页面面：**直连容器端口** 8781/8783 的 /maintain/* → 503
 *	    （容器内没有 MAINTAIN_WEB_DIST ⇒ cmd/gateway/maintain_proxy.go
 *	    的 serveMaintainUnavailablePage 兜底）；
 *	  · 经 nginx 的 /maintain/ → 200（nginx 侧有 maintain SPA 的 alias）。
 *	  ⇒ ★ 边界在 **nginx**，而浏览器走的是 nginx ⇒ ★ **浏览器视角下两面都通**
 *	  ⇒ ⇒ 真正会红的形态是「**绕过 nginx 直连容器**」（Maestro 的 BASE_URL
 *	  就是 http://192.168.31.211:8781）★ ⇒ ⇒ 页面探测必须打**页面面**。
 *
 *	★ 判据：★ 页面面返回 **2xx 且是 HTML** ⇒ 可用 ★
 *	  （503 兜底页也是 HTML ⇒ 必须看**状态码**，不能只看 content-type）。
 *	★ 失败策略：**不缓存**、**不抛错**、返回 false ⇒ 调用方据此留在登录页 ★
 *	  （fail-closed：宁可留在网关登录页，也不要把访客弹到一个必然 503 的页面）。
 */
export async function probeMaintainPageReachable(force = false): Promise<boolean> {
  const forced = envOpsOverride()
  if (forced !== null) return forced

  if (!force && maintainPageState !== 'unknown') {
    return maintainPageState === 'available'
  }
  if (!force && maintainPageProbePromise) return maintainPageProbePromise

  const currentProbe = (async () => {
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
    const timer = controller ? window.setTimeout(() => controller.abort(), 2500) : 0
    try {
      const res = await fetch(`${MAINTAIN_PAGE_BASE}/`, {
        method: 'GET',
        credentials: 'omit',
        cache: 'no-store',
        redirect: 'manual',
        signal: controller?.signal,
      })
      // ★ redirect:'manual' ⇒ 3xx 也当作「不可用」★
      //   （运维台的入口是 /maintain/home，而 /maintain/ 是 SPA 入口；
      //   若某个部署把 /maintain/ 302 到别处，我们宁可判不可用也别弹过去）。
      maintainPageState = res.ok ? 'available' : 'unavailable'
    } catch {
      maintainPageState = 'unavailable'
    } finally {
      if (timer) window.clearTimeout(timer)
    }
    return maintainPageState === 'available'
  })()
  maintainPageProbePromise = currentProbe
  try {
    return await currentProbe
  } finally {
    if (maintainPageProbePromise === currentProbe) maintainPageProbePromise = null
  }
}
