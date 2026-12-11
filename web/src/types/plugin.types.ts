// Plugin management types

export interface PluginInfo {
  plugin_id: string
  display_name: string
  version: string
  status: 'available' | 'disabled' | 'error'
  enabled: boolean
  essential: boolean
  dependencies: string[]
  capabilities: string[]
  metadata: PluginMetadata
}

export interface PluginMetadata {
  author?: string
  description?: string
  homepage?: string
}

export interface PluginListResponse {
  success: boolean
  data: PluginInfo[]
  total: number
  error?: string
}

export interface PluginActionResponse {
  success: boolean
  error?: string
}
