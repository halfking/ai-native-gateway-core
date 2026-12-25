import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getScopeReport, exportScopeReport } from '../api/scopeReports'
import type { Cell, ReportSubject, ScopeQuery, ScopeTable, TableName, UsageMetric } from '../api/scopeReports'
import { surfaceError } from '../i18n/errorSurface'
import { makeDateRangePresets } from './ui/kxDatePresets'
import type { KxDateRange } from './ui/kx-date-types'

export interface ReportProps {
  subject: ReportSubject
  section: 'sessions' | 'reconcile' | 'matrices'
  range?: KxDateRange
}
const views: Record<ReportProps['section'], TableName[]> = {
  sessions: ['sessions', 'models', 'mcp', 'calls'],
  reconcile: ['reconcile', 'requests', 'ledger'],
  matrices: ['models', 'mcp'],
}
interface Detail {
  table: 'requests' | 'calls'
  tenant: string
  member: string
  member_id?: number
  resource?: string
  session?: string
  origin_org?: string
}
export function useScopeReports(props: ReportProps) {
  const { t, locale } = useI18n()
  const editableRange = ref(makeDateRangePresets('date', ['last7d'])[0]!.resolve())
  const table = ref<TableName>(views[props.section][0]!)
  const metric = ref<UsageMetric>('requests')
  const tabs = computed(() => views[props.section])
  const detail = ref<Detail>()
  const active = computed(() => detail.value?.table ?? table.value)
  const query = computed<ScopeQuery>(() => {
    const range = props.range ?? editableRange.value
    const base = { ...props.subject, start: range.start, end: range.end }
    if (!detail.value) return { ...base, table: table.value, metric: table.value === 'models' ? metric.value : 'requests' }
    const { member, member_id, resource, session, origin_org, tenant, table: target } = detail.value
    // Cross-tenant totals never stand in for a member's request-level charges.
    const subject = props.subject.scope === 'all' ? { scope: 'tenant' as const, tenant_id: tenant } : props.subject
    return { ...base, ...subject, table: target, member, member_id, resource, session, origin_org }
  })
  const dataset = shallowRef<ScopeTable>()
  const page = ref(1)
  const pageSize = 20
  const loading = ref(false)
  const error = ref('')
  const exporting = ref(false)
  const exportError = ref('')
  let generation = 0
  function select(name: TableName) {
    table.value = name
    detail.value = undefined
  }
  watch(() => props.section, section => select(views[section][0]!))
  watch(() => JSON.stringify(props.subject), () => { detail.value = undefined })
  onUnmounted(() => generation++)
  async function refresh() {
    const current = ++generation
    loading.value = true
    error.value = exportError.value = ''
    dataset.value = undefined
    page.value = 1
    try {
      const data = await getScopeReport(query.value)
      if (current === generation) dataset.value = data
    } catch (e) {
      if (current === generation) error.value = surfaceError(e, { key: 'quotaUsage.queryFailed' })
    } finally {
      if (current === generation) loading.value = false
    }
  }
  watch(() => JSON.stringify(query.value), refresh, { immediate: true })
  async function download() {
    if (!dataset.value || exporting.value || loading.value) return
    const current = generation
    exporting.value = true
    exportError.value = ''
    try {
      await exportScopeReport(query.value, locale.value)
    } catch (e) {
      if (current === generation) exportError.value = surfaceError(e, { key: 'scope.exportError' })
    } finally {
      exporting.value = false
    }
  }
  const rows = computed(() => dataset.value?.rows ?? [])
  const columns = computed(() => dataset.value?.columns ?? [])
  const pages = computed(() => Math.ceil(rows.value.length / pageSize))
  const visible = computed(() => rows.value.slice((page.value - 1) * pageSize, page.value * pageSize))
  function field(row: Cell[], name: string) {
    return row[columns.value.indexOf(name)]
  }
  function drill(row: Cell[], key: string) {
    const member = String(field(row, 'username') || '')
    const tenant = String(field(row, 'tenant') || '')
    if (!member || !tenant) return
    detail.value = {
      member, member_id: Number(field(row, 'user_id') ?? 0), tenant, table: active.value === 'mcp' ? 'calls' : 'requests',
      resource: key.startsWith('resource:') ? key.slice(9) : undefined,
      origin_org: key === 'session_id' ? String(field(row, 'org_id') || 'none') : undefined,
      session: key === 'session_id' ? String(field(row, key)) : undefined,
    }
  }
  const matrix = computed(() => active.value === 'models' || active.value === 'mcp')
  const max = computed(() => {
    if (!matrix.value) return 0
    const start = columns.value.findIndex(k => k.startsWith('resource:'))
    let peak = 0
    if (start >= 0) for (const row of rows.value) {
      for (let i = start; i < row.length; i++) peak = Math.max(peak, Number(row[i]))
    }
    return peak
  })
  function heat(cell: Cell | undefined) {
    return Number(cell) > 0 && max.value > 0 ? Math.ceil(5 * Math.sqrt(Number(cell) / max.value)) : 0
  }
  const summary = computed(() => {
    const sums = props.section === 'reconcile' || active.value === 'requests'
      ? ['requests', 'credits', 'debited', 'difference']
      : ['requests', 'success', 'denied', 'tokens', 'credits']
    return sums.filter(key => columns.value.includes(key) && !(active.value === 'models' && key === 'denied')).map(key => {
      const index = columns.value.indexOf(key)
      return { key, value: rows.value.reduce((count, row) => count + Number(row[index]), 0) }
    })
  })
  const number = computed(() => new Intl.NumberFormat(locale.value, { maximumFractionDigits: 10 }))
  function format(cell: Cell | undefined) {
    if (cell == null || cell === '') return '—'
    return typeof cell === 'number' ? number.value.format(cell) : cell
  }
  const headers = computed(() => {
    const items = columns.value.map((key, index) => ({
      index, key, resource: key.startsWith('resource:'),
      title: key.startsWith('resource:') ? key.slice(9) : t(`scope.col.${key}`),
    }))
    if (!matrix.value) return items
    // Pin the human label next to the cells. Summary columns follow the heat map.
    const order = (key: string) => key === 'username' ? 0 : key.startsWith('resource:') ? 2 : key === 'tenant' && props.subject.scope === 'all' ? 1 : 3
    return items.sort((a,b) => order(a.key) - order(b.key))
  })
  return { editableRange, metric, tabs, table, detail, active, dataset, page, loading, error, exporting, exportError,
    select, refresh, download, pages, visible, rows, field, drill, matrix, max, heat, summary, format, headers }
}
