import { BASE, headers, req, throttledFetch } from './_core'
import { exportFile } from '../utils/exportFile'
import { readExportBlob } from '../utils/exportResponse'
import type { KxDateRange } from '../components/ui/kx-date-types'

export type Subject =
  | { scope: 'tenant'; tenant_id: string }
  | { scope: 'org'; org_id: string; tenant_id?: string }
  | { scope: 'user'; user_id: string; tenant_id?: string; org_id?: string }
export type ReportSubject = (Subject | { scope: 'all' }) & { member?: string }
export type TableName = 'sessions' | 'models' | 'mcp' | 'calls' | 'reconcile' | 'requests' | 'ledger' | 'members'
export type UsageMetric = 'requests' | 'tokens' | 'credits'
export type ScopeQuery = ReportSubject & KxDateRange & {
  table: TableName
  metric?: UsageMetric
  member_id?: number
  resource?: string
  session?: string
  origin_org?: string
}
export type Cell = string | number | null
export interface ScopeTable { columns: string[]; rows: Cell[][]; timezone: string; restricted?: boolean }
export type KeyMode = 'off' | 'read' | 'execute'
export interface McpAccess {
  can_manage: boolean
  can_grant: boolean
  services: { name: string; blocked: boolean; inherited: boolean }[]
  keys: { id: number; label: string; mode: KeyMode }[]
}
export type AccessChange = { key_id: number; mode: KeyMode } | { service: string; blocked: boolean }

const root = '/api/admin/billing'
function params(q: ScopeQuery | Subject) {
  const search = new URLSearchParams()
  for (const [name, value] of Object.entries(q)) {
    if (value !== undefined && value !== '') search.set(name, String(value))
  }
  return search
}
export function getScopeReport(q: ScopeQuery) {
  return req<ScopeTable>('GET', `${root}/scope-report?${params(q)}`, undefined, { cacheTtlMs: 0 })
}
export async function exportScopeReport(q: ScopeQuery, locale: string) {
  const search = params(q)
  search.set('format', 'xlsx')
  search.set('lang', locale.startsWith('zh') ? 'zh' : 'en')
  const response = await throttledFetch(`${BASE}${root}/scope-report?${search}`, {
    credentials: 'same-origin', headers: headers('GET'),
  })
  if (!response.ok || !response.headers.get('Content-Type')?.includes('spreadsheetml.sheet')) {
    throw new Error(`Excel export failed (${response.status})`)
  }
  const filename = `${q.scope}-${q.table}-${q.start}-${q.end}.xlsx`
  return exportFile({ filename, blob: await readExportBlob(response) })
}
export function getMcpAccess(subject: Subject) {
  return req<McpAccess>('GET', `${root}/mcp-access?${params(subject)}`, undefined, { cacheTtlMs: 0 })
}
export function setMcpAccess(subject: Subject, change: AccessChange) {
  return req<McpAccess>('PUT', `${root}/mcp-access?${params(subject)}`, change)
}
