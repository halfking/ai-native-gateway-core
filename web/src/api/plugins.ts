// Plugin management APIs
import type { PluginInfo, PluginListResponse, PluginActionResponse } from '../types/plugin.types'
import type { RemoteNavEntry } from '../config/appNav'

export type { RemoteNavEntry as NavEntry }

export async function fetchPluginNav(): Promise<RemoteNavEntry[]> {
  const response = await fetch('/api/v1/plugins/nav', { credentials: 'include' })

  if (!response.ok) {
    return []
  }

  const data = await response.json()

  if (!data.success) {
    return []
  }

  return data.data || []
}

export async function listPlugins(filters?: {
  enabled?: boolean
  status?: string
}): Promise<PluginInfo[]> {
  const params = new URLSearchParams()
  if (filters?.enabled !== undefined) {
    params.append('enabled', String(filters.enabled))
  }
  if (filters?.status) {
    params.append('status', filters.status)
  }

  const url = `/api/v1/plugins${params.toString() ? '?' + params.toString() : ''}`
  const response = await fetch(url, { credentials: 'include' })
  
  if (!response.ok) {
    throw new Error(`Failed to load plugins: ${response.statusText}`)
  }
  
  const data: PluginListResponse = await response.json()
  
  if (!data.success) {
    throw new Error(data.error || 'Failed to load plugins')
  }

  return data.data || []
}

export async function getPlugin(pluginId: string): Promise<PluginInfo> {
  const response = await fetch(`/api/v1/plugins/${encodeURIComponent(pluginId)}`, {
    credentials: 'include'
  })
  
  if (!response.ok) {
    throw new Error(`Failed to load plugin: ${response.statusText}`)
  }
  
  const data = await response.json()
  
  if (!data.success) {
    throw new Error(data.error || 'Failed to load plugin')
  }
  
  return data.data
}

export async function activatePlugin(pluginId: string): Promise<void> {
  const response = await fetch(`/api/v1/plugins/${encodeURIComponent(pluginId)}/activate`, {
    method: 'POST',
    credentials: 'include'
  })
  
  if (!response.ok) {
    throw new Error(`Failed to activate plugin: ${response.statusText}`)
  }
  
  const data: PluginActionResponse = await response.json()
  
  if (!data.success) {
    throw new Error(data.error || 'Failed to activate plugin')
  }
}

export async function deactivatePlugin(pluginId: string): Promise<void> {
  const response = await fetch(`/api/v1/plugins/${encodeURIComponent(pluginId)}/deactivate`, {
    method: 'POST',
    credentials: 'include'
  })
  
  if (!response.ok) {
    throw new Error(`Failed to deactivate plugin: ${response.statusText}`)
  }
  
  const data: PluginActionResponse = await response.json()
  
  if (!data.success) {
    throw new Error(data.error || 'Failed to deactivate plugin')
  }
}
