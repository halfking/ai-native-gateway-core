import { req } from './_core'

// periodQuota.ts — 三级周期性额度（tenant/org/user × daily/weekly/monthly）。
// 后端：admin/period_quotas.go（迁移 1018 period_quota_policies）。
//   GET    /api/admin/tenants/{code}/period-quotas
//   PUT    /api/admin/tenants/{code}/period-quotas
//   DELETE /api/admin/tenants/{code}/period-quotas?period=monthly
//   GET/PUT/DELETE /api/admin/orgs/{id}/period-quotas
//   GET/PUT/DELETE /api/users/{id}/period-quotas

export type PeriodQuotaScope = 'tenant' | 'org' | 'user'
export type PeriodQuotaPeriod = 'daily' | 'weekly' | 'monthly'
export type PeriodQuotaPolicyKind = 'warn' | 'block'

export interface PeriodQuotaPolicy {
  period: PeriodQuotaPeriod
  limit_credits: number
  overage_policy: PeriodQuotaPolicyKind
  enabled: boolean
  updated_at?: string
}

export interface PeriodQuotaUsage {
  period: PeriodQuotaPeriod
  used_credits: number
  period_start: string
  period_end: string
  utilization: number
  limit_credits: number
  overage_policy: string
}

export interface PeriodQuotaResponse {
  restricted?: boolean
  scope: PeriodQuotaScope
  subject_key: string
  policies: PeriodQuotaPolicy[]
  usage: PeriodQuotaUsage[]
}

function periodQuotaBase(scope: PeriodQuotaScope, subjectKey: string): string {
  switch (scope) {
    case 'tenant':
      return `/api/admin/tenants/${encodeURIComponent(subjectKey)}/period-quotas`
    case 'org':
      return `/api/admin/orgs/${encodeURIComponent(subjectKey)}/period-quotas`
    case 'user':
      return `/api/users/${encodeURIComponent(subjectKey)}/period-quotas`
  }
}

export async function getPeriodQuotas(scope: PeriodQuotaScope, subjectKey: string): Promise<PeriodQuotaResponse> {
  return req<PeriodQuotaResponse>('GET', periodQuotaBase(scope, subjectKey), undefined, { cacheTtlMs: 0 })
}

export async function upsertPeriodQuota(
  scope: PeriodQuotaScope,
  subjectKey: string,
  data: { period: PeriodQuotaPeriod; limit_credits: number; overage_policy: PeriodQuotaPolicyKind; enabled?: boolean },
): Promise<{ policy: PeriodQuotaPolicy }> {
  return req<{ policy: PeriodQuotaPolicy }>('PUT', periodQuotaBase(scope, subjectKey), data)
}

export async function deletePeriodQuota(
  scope: PeriodQuotaScope,
  subjectKey: string,
  period: PeriodQuotaPeriod,
): Promise<{ status: string; deleted: boolean; period: string; scope: string }> {
  return req<{ status: string; deleted: boolean; period: string; scope: string }>(
    'DELETE',
    `${periodQuotaBase(scope, subjectKey)}?period=${encodeURIComponent(period)}`,
  )
}
