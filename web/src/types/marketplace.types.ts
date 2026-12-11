// 插件市场类型定义（2026-12-11）
export interface MarketplacePlugin {
  plugin_id: string
  display_name: string
  version: string
  description: string
  author: string
  icon_url: string
  category: string[]
  tags: string[]
  rating: number
  reviews_count: number
  downloads_count: number
  pricing: PluginPricing
  features: string[]
  screenshots: string[]
  dependencies: string[]
  installed: boolean
  purchased: boolean
  created_at: string
  updated_at: string
}

export interface PluginPricing {
  type: 'free' | 'one_time' | 'subscription' | 'usage_based'
  price?: number
  currency?: string
  billing_period?: 'monthly' | 'yearly'
  usage_unit?: string  // "per 1k requests"
  discount?: {
    code: string
    rate: number  // 0.8 = 20% off
    expires_at: string
  }
}

export interface PluginReview {
  review_id: string
  user_name: string
  rating: number
  content: string
  created_at: string
}

export interface PurchaseRequest {
  plugin_id: string
  pricing_type: 'one_time' | 'subscription' | 'usage_based'
  discount_code?: string
}

export interface MyPlugin {
  plugin_id: string
  display_name: string
  version: string
  purchased_at: string
  installed: boolean
  expires_at?: string  // for subscription
  usage_quota?: number  // for usage-based
  usage_consumed?: number
}
