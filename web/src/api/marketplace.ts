// ★★ 2026-12-12 12h 审计轮 · Marketplace 链路**未接线**（勿对外承诺该能力）★★
//
// 现状（逐条实测）：
//   ① 后端 `/api/v1/marketplace/*`（本文件调用的 7 个端点）**无任何 Go 实现**
//      （`grep -rn marketplace --include=*.go` 零命中）⇒ 全部请求必然 404；
//   ② 前端**从未注册路由**（web/src/router.ts 的 MarketplaceView import 已摘掉）
//      ⇒ 整个页面不可达；
//   ③ 组件内是**硬编码占位数据**，安装/卸载走 `// TODO: Call install API`
//      与 `console.log`，不产生任何真实副作用。
//
// ⇒ 本文件是「占位实现」，不是「可用功能」。
// ⇒ 待属主拍板：落地后端 + 注册路由，或整条链摘除。
// ⇒ ★ 在此之前，页面上任何"已安装/可购买"字样都**不代表真实状态**。

// 插件市场 API（2026-12-11）
import type {
  MarketplacePlugin,
  PluginReview,
  PurchaseRequest,
  MyPlugin
} from '@/types/marketplace.types'

const API_BASE = '/api/v1/marketplace'

export async function listMarketplacePlugins(filters?: {
  category?: string
  search?: string
  sort?: 'popular' | 'newest' | 'rating'
}): Promise<MarketplacePlugin[]> {
  const params = new URLSearchParams()
  if (filters?.category) params.set('category', filters.category)
  if (filters?.search) params.set('search', filters.search)
  if (filters?.sort) params.set('sort', filters.sort)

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

export async function installPlugin(pluginId: string): Promise<void> {
  const response = await fetch(`${API_BASE}/install/${pluginId}`, {
    method: 'POST'
  })
  if (!response.ok) throw new Error('Failed to install plugin')
}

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
