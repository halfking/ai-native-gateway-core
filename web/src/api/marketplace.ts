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
