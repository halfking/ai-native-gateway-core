import { req } from './_core'

/** 台账汇总（余额口径：期初 + 充值 + 调整 + 其他 − 消耗 = 期末）。 */
export interface LedgerTotals {
  /** 组织范围无法拆分用户钱包时，余额字段为 null。 */
  opening_balance: number | null
  topup_total: number
  consume_total: number
  adjust_total: number
  other_total: number
  closing_balance: number | null
  current_balance: number | null
}

export interface LedgerSummary extends LedgerTotals {
  subscription_total?: number
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  credits_charged: number
}

export interface LedgerChild extends LedgerSummary {
  type: 'org' | 'user'
  id: number
  name: string
  code?: string
}

export interface LedgerRequestRow {
  request_id: string
  occurred_at: string
  model: string
  prompt_tokens: number
  completion_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  total_tokens: number
  credits_charged: number
  cost_usd?: number
  cost_amount?: number
  cost_currency?: string
  status: string
  error_kind: string
  api_key_id: string
  owner_user: string
  user_id: number
  org_id: number
}

export interface LedgerEntryRow {
  id: number
  created_at: string
  entry_type: string
  amount: number
  balance_after: number | null
  pool: string
  ref_type: string
  ref_id: string
  note: string
  detail?: Record<string, unknown>
}

export interface LedgerReport {
  level: 'tenant' | 'org' | 'user'
  tenant_id: string
  tenant_name: string
  org_id?: number
  org_name?: string
  user_id?: number
  username?: string
  period: { from: string; to: string }
  summary: LedgerSummary
  children: LedgerChild[]
  requests: LedgerRequestRow[]
  entries: LedgerEntryRow[]
  requests_truncated: boolean
  entries_truncated: boolean
  generated_at: string
}

export interface LedgerReportQuery {
  tenant: string
  orgId?: number | string
  userId?: number | string
  /** RFC3339（含） */
  from?: string
  /** RFC3339（不含） */
  to?: string
}

export async function getLedgerReport(opts: LedgerReportQuery): Promise<LedgerReport> {
  const params = new URLSearchParams()
  params.set('tenant', opts.tenant)
  if (opts.orgId != null && String(opts.orgId) !== '') params.set('org_id', String(opts.orgId))
  if (opts.userId != null && String(opts.userId) !== '') params.set('user_id', String(opts.userId))
  if (opts.from) params.set('from', opts.from)
  if (opts.to) params.set('to', opts.to)
  return req('GET', `/api/admin/ledger/report?${params.toString()}`)
}
