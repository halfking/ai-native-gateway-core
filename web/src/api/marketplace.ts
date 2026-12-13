// ★★ 2026-12-12 12h 审计轮 · Marketplace 链路的真实状态（2026-12-14 12h 审计轮订正）★★
//
// ★ 2026-12-14 的订正（★ 原注释已与代码状态相反、且是**反向误导** ★）：
//   ① 后端 `/api/v1/marketplace/*` **已有 Go 实现**（admin/marketplace.go 的 5 个
//      handler，★ cmd/gateway/main.go 注册 ★）⇒ ★ 原注释说「无任何 Go 实现、必然 404」
//      **不成立**；
//   ② 前端**已注册路由**（web/src/router.ts 的 `/marketplace` ⇒ PluginMarketplace.vue）
//      ⇒ ★ 原注释说「从未注册路由、整个页面不可达」**不成立**；
//   ③ ★★ 但那 5 个 handler 返回的是**硬编码 mock 数据**（★ 全文件 0 次 DB 访问 ★）
//      ⇒ ★ **数据不落库、进程重启即丢** ⇒ ★
//   ④ ★★ 2026-12-14 起，mock 市场**缺省关**（★ LLM_GATEWAY_MARKETPLACE_ENABLED=1 才开 ★）
//      ⇒ ★ 生产上这 5 个端点返回 503 + code `marketplace_not_enabled` ⇒ ★
//      ⇒ ★ **不把「写死的假插件」当真实插件事实发出去** ★★。
//
// ⇒ ★★ 因此本文件的定位是：★ **一个「为真接后端而预写、但当前后端只提供 mock」的客户端** ★★
// ⇒ ★★ 而**不是**「已可用的功能」★★
// ⇒ ★ 待属主拍板：① 真接后端（落库 + 真实插件源）② 整条链摘除（★ 见
//   docs/12小时内修订审计-2026-12-14-*.md §五 ★）。
// ⇒ ★★ 在此之前，页面上任何"已安装/可购买"字样都**不代表真实状态** ★★。
//
// ★★ 本文件当前**无任何调用方**（★ 全仓 grep 函数名 ⇒ NO CALLERS ★）★★
// ⇒ ★ 保留它是为了「真接后端时直接可用」⇒ ★ 但它**当前是死代码** ★。

// 插件市场 API（2026-12-11）
import type {
  MarketplacePlugin,
  PluginReview,
  PurchaseRequest,
  MyPlugin
} from '@/types/marketplace.types'

const API_BASE = '/api/v1/marketplace'

// marketplaceSortToBackend 把前端的排序口径映射到后端的 sort 值域。
//
// ★ 2026-12-14 12h 审计轮修（★ 前后端口径对不上 ★）：
// ★ 后端 admin/marketplace.go 的 sort 值域是
// ★   `downloads` / `rating` / `created_at` / `updated_at` ★
// ★ 而前端原本发的是 `popular` / `newest` / `rating` ★
// ★ ⇒ `popular` 与 `newest` 都落到后端默认的 downloads ⇒ ★「最新」静默按下载量排 ★
// ⇒ ⇒ 这里做**显式映射**，让值域一一对应。
function marketplaceSortToBackend(sort: 'popular' | 'newest' | 'rating'): string {
  switch (sort) {
    case 'popular':
      return 'downloads'
    case 'newest':
      return 'created_at'
    case 'rating':
      return 'rating'
  }
}

export async function listMarketplacePlugins(filters?: {
  category?: string
  search?: string
  sort?: 'popular' | 'newest' | 'rating'
}): Promise<MarketplacePlugin[]> {
  const params = new URLSearchParams()
  if (filters?.category) params.set('category', filters.category)
  // ★ 2026-12-14 12h 审计轮修：后端读的是 **q**（admin/marketplace.go 的
  // ★ `r.URL.Query().Get("q")`）★ 而原代码发的是 `search` ⇒ ★
  // ★ **搜索参数被后端直接忽略 ⇒ 搜索静默返回全量** ★ ⇒ ⇒ 改成发 `q`。
  if (filters?.search) params.set('q', filters.search)
  if (filters?.sort) params.set('sort', marketplaceSortToBackend(filters.sort))

  const url = `${API_BASE}/plugins?${params.toString()}`
  const response = await fetch(url)
  if (!response.ok) throw new Error('Failed to fetch marketplace plugins')
  return response.json()
}

export async function getPluginDetail(pluginId: string): Promise<MarketplacePlugin> {
  const response = await fetch(`${API_BASE}/plugins/${pluginId}`)
  if (!response.ok) throw new Error('Failed to fetch plugin detail')
  return response.json()
}

// ★ 2026-12-14 12h 审计轮订正：★ 后端**没有** `/plugins/{id}/reviews` 路由 ★
// ★ ⇒ ★ 原实现必然 404 ★ ⇒ ★ 本函数标注为「后端未实现」★
export async function getPluginReviews(pluginId: string): Promise<PluginReview[]> {
  const response = await fetch(`${API_BASE}/plugins/${pluginId}/reviews`)
  if (!response.ok) throw new Error('Failed to fetch plugin reviews')
  return response.json()
}

export async function purchasePlugin(request: PurchaseRequest): Promise<void> {
  const response = await fetch(`${API_BASE}/purchase`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request)
  })
  if (!response.ok) throw new Error('Failed to purchase plugin')
}

// ★ 2026-12-14 12h 审计轮修：★ 后端是 `POST /install` + **body** `{plugin_id, license_key}`
// ★（admin/marketplace.go 的 HandleInstallPlugin）★ ⇒ ★ 原实现打的是
// ★ `POST /install/{pluginId}`（★ 路径形态错 ⇒ 必然 404 ★）★ ⇒ ★ 改成 body 形态 ★。
export async function installPlugin(pluginId: string, licenseKey?: string): Promise<void> {
  const response = await fetch(`${API_BASE}/install`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ plugin_id: pluginId, license_key: licenseKey ?? '' })
  })
  if (!response.ok) throw new Error('Failed to install plugin')
}

// ★ 2026-12-14 12h 审计轮订正：★ 后端**没有** `/uninstall/{id}` 路由 ★
// ★ ⇒ ★ 原实现必然 404 ★ ⇒ ★ 标注为「后端未实现」★
export async function uninstallPlugin(pluginId: string): Promise<void> {
  const response = await fetch(`${API_BASE}/uninstall/${pluginId}`, {
    method: 'POST'
  })
  if (!response.ok) throw new Error('Failed to uninstall plugin')
}

export async function listMyPlugins(): Promise<MyPlugin[]> {
  const response = await fetch(`${API_BASE}/my-plugins`)
  if (!response.ok) throw new Error('Failed to fetch my plugins')
  return response.json()
}
