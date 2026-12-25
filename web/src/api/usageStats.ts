import { req } from './_core'

export interface UsageStats {
  model_count?: number
  total_requests?: number
  total_tokens?: number
  input_tokens?: number
  output_tokens?: number
  cache_tokens?: number
  cache_rate?: number
  success_rate?: number
  consumed_credits?: number
}

export async function getUsageStats(opts: {
  scope?: 'tenant' | 'org' | 'user'
  tenantId?: string
  orgId?: string
  userId?: string
  start?: string
  end?: string
  fresh?: boolean
} = {}): Promise<UsageStats> {
  const params = new URLSearchParams()
  if (opts.fresh) params.set('fresh', '1')
  if (opts.scope) params.set('scope', opts.scope)
  if (opts.tenantId) params.set('tenant_id', opts.tenantId)
  if (opts.orgId) params.set('org_id', opts.orgId)
  if (opts.userId) params.set('user_id', opts.userId)
  if (opts.start) params.set('start', opts.start)
  if (opts.end) params.set('end', opts.end)

  const qs = params.toString() ? '?' + params.toString() : ''
  return req('GET', `/api/admin/billing/usage-stats${qs}`)
}
