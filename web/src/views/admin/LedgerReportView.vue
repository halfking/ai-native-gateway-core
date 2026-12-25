<script setup lang="ts">
// LedgerReportView — 统一台账与逐层下钻（2026-12-23）。
// 入口：租户/组织/用户统计表行内「查看台账」按钮。
// 层级：租户 → 组织 → 用户 → 请求明细（模型 / token / 积分 / 费用）。
// 余额口径：期初 + 充值 + 调整 + 其他 − 消耗 = 期末。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../../i18n/errorSurface'
import { localeRef } from '../../i18n'
import { formatDateTime } from '../../utils/datetime'
import PageHeader from '../../components/ui/PageHeader.vue'
import DataTable from '../../components/ui/DataTable.vue'
import KxDateRangePicker from '../../components/ui/KxDateRangePicker.vue'
import type { KxDateRange } from '../../components/ui/kx-date-types'
import { makeDateRangePresets, systemTzDateStr, systemTzNoonMs } from '../../components/ui/kxDatePresets'
import {
  getLedgerReport,
  type LedgerChild,
  type LedgerReport,
  type LedgerSummary,
  type LedgerRequestRow,
} from '../../api/ledger'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const report = ref<LedgerReport | null>(null)
const loading = ref(false)
const error = ref('')

const tenant = computed(() => String(route.query.tenant || ''))
const orgId = computed(() => (route.query.org_id ? String(route.query.org_id) : ''))
const userId = computed(() => (route.query.user_id ? String(route.query.user_id) : ''))

function defaultRange(): KxDateRange {
  const today = systemTzDateStr()
  return { start: today.slice(0, 8) + '01', end: today }
}
const dateRange = ref<KxDateRange>(defaultRange())
const presets = makeDateRangePresets('date', ['today', 'yesterday', 'last7d', 'last30d', 'thisMonth', 'lastMonth'])

// ★ 2026-12-24 12h 修订审计 FIX-10（★ P1：日期串按系统时区生成、区间却按浏览器时区解释 ★）：
//   defaultRange() 的日期串来自 systemTzDateStr()（**系统时区**，全站日切真源），
//   而下面两个转换用 `new Date(y, m-1, day)` ⇒ 按**浏览器本地时区**解释 ⇒
//   服务器设 Asia/Shanghai、浏览器在 UTC/欧洲时，整个默认区间偏移一个时差差值。
//   ⇒ 改用 systemTzNoonMs()（系统时区挂钟 12:00 的 UTC 毫秒）：当天零点 = 正午 −12h，
//   次日零点（排他上界）= 正午 +12h ⇒ 与日期串同源、与浏览器时区无关。
function localStartIso(d: string): string {
  return new Date(systemTzNoonMs(d) - 12 * 3600_000).toISOString()
}
function localEndExclusiveIso(d: string): string {
  return new Date(systemTzNoonMs(d) + 12 * 3600_000).toISOString()
}

async function load() {
  if (!tenant.value) {
    error.value = t('ledger.loadFailed')
    return
  }
  loading.value = true
  error.value = ''
  try {
    report.value = await getLedgerReport({
      tenant: tenant.value,
      orgId: orgId.value || undefined,
      userId: userId.value || undefined,
      from: localStartIso(dateRange.value.start),
      to: localEndExclusiveIso(dateRange.value.end),
    })
  } catch (e: unknown) {
    report.value = null
    error.value = surfaceError(e, { key: 'ledger.loadFailed' })
  } finally {
    loading.value = false
  }
}

function onRangeApply() {
  void load()
}

watch(
  () => [route.query.tenant, route.query.org_id, route.query.user_id],
  () => {
    void load()
  },
)

onMounted(load)

function drill(child: LedgerChild) {
  const q: Record<string, string> = { tenant: tenant.value }
  if (child.type === 'org') {
    q.org_id = String(child.id)
  } else {
    if (report.value?.org_id) q.org_id = String(report.value.org_id)
    q.user_id = String(child.id)
  }
  void router.push({ path: '/admin/ledger', query: q })
}

function goTenant() {
  void router.push({ path: '/admin/ledger', query: { tenant: tenant.value } })
}
function goOrg() {
  if (!report.value?.org_id) return
  void router.push({ path: '/admin/ledger', query: { tenant: tenant.value, org_id: String(report.value.org_id) } })
}

function fmtNum(n?: number | null) {
  if (n == null) return '—'
  return Number(n).toLocaleString()
}
function fmtSigned(n?: number | null) {
  if (n == null) return '-'
  const s = Number(n).toLocaleString()
  return Number(n) > 0 ? '+' + s : s
}
function fmtTime(s: string) {
  if (!s) return '-'
  return formatDateTime(s, { locale: localeRef.value })
}
const showCost = computed(() => report.value?.requests.some(row => row.cost_amount != null || row.cost_usd != null))
function fmtCost(row: LedgerRequestRow) {
  const amount = row.cost_amount ?? row.cost_usd
  if (amount == null) return '—'
  const unit = row.cost_currency || (row.cost_usd != null ? 'USD' : '')
  return [amount.toLocaleString(localeRef.value, { maximumFractionDigits: 10 }), unit].filter(Boolean).join(' ')
}

const ENTRY_TYPES = ['consume', 'topup', 'adjust', 'subscribe', 'refund']
function entryTypeLabel(s: string) {
  return ENTRY_TYPES.includes(s) ? t(`ledger.entryType.${s}`) : t('ledger.entryType.other')
}
function statusClass(s: string) {
  if (s === 'success') return 'badge-green'
  if (s === 'failure') return 'badge-red'
  return 'badge-yellow'
}

const balancesHidden = computed(() => report.value?.summary.current_balance === null)
const childBalancesHidden = computed(() => report.value?.children.some(c => c.current_balance === null))
const summaryCards = computed<{ key: string; label: string; value: string; tone?: string }[]>(() => {
  const s: LedgerSummary | undefined = report.value?.summary
  if (!s) return []
  return [
    ...(!balancesHidden.value ? [{ key: 'opening', label: t('ledger.summary.opening'), value: fmtNum(s.opening_balance) }] : []),
    { key: 'topup', label: t('ledger.summary.topup'), value: fmtSigned(s.topup_total), tone: s.topup_total > 0 ? 'pos' : '' },
    { key: 'consume', label: t('ledger.summary.consume'), value: fmtNum(s.consume_total), tone: s.consume_total > 0 ? 'neg' : '' },
    ...(s.subscription_total ? [{ key: 'subscription', label: t('scope.col.subscription'), value: fmtNum(s.subscription_total), tone: 'neg' }] : []),
    { key: 'adjust', label: t('ledger.summary.adjust'), value: fmtSigned(s.adjust_total), tone: s.adjust_total < 0 ? 'neg' : s.adjust_total > 0 ? 'pos' : '' },
    { key: 'other', label: t('ledger.summary.other'), value: fmtSigned(s.other_total) },
    ...(!balancesHidden.value ? [
      { key: 'closing', label: t('ledger.summary.closing'), value: fmtNum(s.closing_balance) },
      { key: 'current', label: t('ledger.summary.current'), value: fmtNum(s.current_balance), tone: 'muted' },
    ] : []),
    { key: 'requests', label: t('ledger.summary.requests'), value: fmtNum(s.request_count), tone: 'muted' },
    { key: 'tokens', label: t('ledger.summary.tokens'), value: fmtNum(s.total_tokens), tone: 'muted' },
    { key: 'credits', label: t('ledger.summary.credits'), value: fmtNum(s.credits_charged), tone: 'muted' },
  ]
})

const levelLabel = computed(() => {
  const lvl = report.value?.level
  if (lvl === 'org') return t('ledger.org')
  if (lvl === 'user') return t('ledger.user')
  return t('ledger.tenant')
})
</script>

<template>
  <div class="ledger-page">
    <PageHeader :title="t('ledger.title')">
      <template #actions>
        <KxDateRangePicker
          v-model="dateRange"
          :presets="presets"
          :precision="'date'"
          @apply="onRangeApply"
        />
      </template>
    </PageHeader>

    <p class="ledger-sub">{{ t('ledger.subtitle') }}</p>

    <nav class="ledger-crumbs" aria-label="breadcrumb">
      <button class="crumb-link" :class="{ active: report?.level === 'tenant' }" @click="goTenant">
        {{ t('ledger.tenant') }}: {{ report?.tenant_name || tenant || '-' }}
      </button>
      <template v-if="report?.org_id">
        <span class="crumb-sep">/</span>
        <button class="crumb-link" :class="{ active: report?.level === 'org' }" @click="goOrg">
          {{ t('ledger.org') }}: {{ report?.org_name || ('#' + report?.org_id) }}
        </button>
      </template>
      <template v-if="report?.user_id">
        <span class="crumb-sep">/</span>
        <span class="crumb-current">
          {{ t('ledger.user') }}: {{ report?.username || ('#' + report?.user_id) }}
        </span>
      </template>
    </nav>

    <div v-if="error" class="alert alert-danger" style="margin-bottom:12px">{{ error }}</div>
    <div v-if="loading" class="loading">{{ t('ledger.loading') }}</div>

    <template v-if="report && !loading">
      <p v-if="balancesHidden || childBalancesHidden" class="truncated-note" role="status">{{ t('scope.ledgerBalanceUnavailable') }}</p>
      <section class="ledger-cards">
        <div v-for="c in summaryCards" :key="c.key" class="ledger-card" :class="c.tone">
          <div class="card-label">{{ c.label }}</div>
          <div class="card-value mono">{{ c.value }}</div>
        </div>
      </section>

      <section v-if="report.level !== 'user'" class="ledger-section">
        <h3>{{ t('ledger.children.title') }} <span class="section-hint">{{ levelLabel }}</span></h3>
        <DataTable min-width="960px">
          <table class="table ledger-table">
            <thead>
              <tr>
                <th>{{ t('ledger.children.name') }}</th>
                <th>{{ t('ledger.children.type') }}</th>
                <th class="col-num">{{ t('ledger.summary.opening') }}</th>
                <th class="col-num">{{ t('ledger.summary.topup') }}</th>
                <th class="col-num">{{ t('ledger.summary.consume') }}</th>
                <th class="col-num">{{ t('ledger.summary.adjust') }}</th>
                <th class="col-num">{{ t('ledger.summary.other') }}</th>
                <th class="col-num">{{ t('ledger.summary.closing') }}</th>
                <th class="col-num">{{ t('ledger.summary.requests') }}</th>
                <th class="col-num">{{ t('ledger.summary.tokens') }}</th>
                <th class="col-num">{{ t('ledger.summary.credits') }}</th>
                <th>{{ t('ledger.children.action') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="c in report.children" :key="c.type + '-' + c.id">
                <td>
                  <strong>{{ c.name }}</strong>
                  <span v-if="c.code" class="cell-sub">{{ c.code }}</span>
                </td>
                <td><span class="badge badge-blue">{{ c.type === 'org' ? t('ledger.org') : t('ledger.user') }}</span></td>
                <td class="col-num mono">{{ fmtNum(c.opening_balance) }}</td>
                <td class="col-num mono">{{ fmtSigned(c.topup_total) }}</td>
                <td class="col-num mono">{{ fmtNum(c.consume_total) }}</td>
                <td class="col-num mono">{{ fmtSigned(c.adjust_total) }}</td>
                <td class="col-num mono">{{ fmtSigned(c.other_total) }}</td>
                <td class="col-num mono"><strong>{{ fmtNum(c.closing_balance) }}</strong></td>
                <td class="col-num">{{ fmtNum(c.request_count) }}</td>
                <td class="col-num">{{ fmtNum(c.total_tokens) }}</td>
                <td class="col-num">{{ fmtNum(c.credits_charged) }}</td>
                <td>
                  <button class="btn btn-ghost btn-sm" @click="drill(c)">{{ t('ledger.children.view') }}</button>
                </td>
              </tr>
              <tr v-if="report.children.length === 0">
                <td colspan="12" class="empty-cell">{{ t('ledger.children.empty') }}</td>
              </tr>
            </tbody>
          </table>
        </DataTable>
      </section>

      <section class="ledger-section">
        <h3>{{ t('ledger.requests.title') }} <span class="section-hint">{{ fmtNum(report.requests.length) }}</span></h3>
        <p v-if="report.requests_truncated" class="truncated-note" role="status">{{ t('ledger.requests.truncated') }}</p>
        <DataTable min-width="1100px">
          <table class="table ledger-table">
            <thead>
              <tr>
                <th>{{ t('ledger.requests.time') }}</th>
                <th>{{ t('ledger.requests.requestId') }}</th>
                <th>{{ t('ledger.requests.model') }}</th>
                <th class="col-num">{{ t('ledger.requests.prompt') }}</th>
                <th class="col-num">{{ t('ledger.requests.completion') }}</th>
                <th class="col-num">{{ t('ledger.requests.cache') }}</th>
                <th class="col-num">{{ t('ledger.requests.total') }}</th>
                <th class="col-num">{{ t('ledger.requests.credits') }}</th>
                <th v-if="showCost" class="col-num">{{ t('scope.col.cost') }}</th>
                <th>{{ t('ledger.requests.status') }}</th>
                <th>{{ t('ledger.requests.owner') }}</th>
                <th>{{ t('ledger.requests.apiKey') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in report.requests" :key="r.request_id + r.occurred_at">
                <td class="mono-time">{{ fmtTime(r.occurred_at) }}</td>
                <td class="mono">{{ r.request_id }}</td>
                <td>{{ r.model || '-' }}</td>
                <td class="col-num">{{ fmtNum(r.prompt_tokens) }}</td>
                <td class="col-num">{{ fmtNum(r.completion_tokens) }}</td>
                <td class="col-num">{{ fmtNum(r.cache_read_tokens + r.cache_write_tokens) }}</td>
                <td class="col-num">{{ fmtNum(r.total_tokens) }}</td>
                <td class="col-num">{{ fmtNum(r.credits_charged) }}</td>
                <td v-if="showCost" class="col-num mono">{{ fmtCost(r) }}</td>
                <td>
                  <span class="badge" :class="statusClass(r.status)">{{ r.status || '-' }}</span>
                  <span v-if="r.error_kind" class="cell-sub">{{ r.error_kind }}</span>
                </td>
                <td>
                  <span v-if="r.owner_user">{{ r.owner_user }}</span>
                  <span v-else class="txt-muted">-</span>
                  <span v-if="r.user_id" class="cell-sub">#{{ r.user_id }}</span>
                </td>
                <td class="mono">{{ r.api_key_id || '-' }}</td>
              </tr>
              <tr v-if="report.requests.length === 0">
                <td colspan="12" class="empty-cell">{{ t('ledger.requests.empty') }}</td>
              </tr>
            </tbody>
          </table>
        </DataTable>
      </section>

      <section class="ledger-section">
        <h3>{{ t('ledger.entries.title') }} <span class="section-hint">{{ fmtNum(report.entries.length) }}</span></h3>
        <p v-if="report.entries_truncated" class="truncated-note" role="status">{{ t('ledger.entries.truncated') }}</p>
        <DataTable min-width="920px">
          <table class="table ledger-table">
            <thead>
              <tr>
                <th>{{ t('ledger.entries.time') }}</th>
                <th>{{ t('ledger.entries.type') }}</th>
                <th class="col-num">{{ t('ledger.entries.amount') }}</th>
                <th v-if="!balancesHidden" class="col-num">{{ t('ledger.entries.balance') }}</th>
                <th>{{ t('ledger.entries.pool') }}</th>
                <th>{{ t('ledger.entries.source') }}</th>
                <th>{{ t('ledger.entries.note') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="e in report.entries" :key="e.id + e.created_at">
                <td class="mono-time">{{ fmtTime(e.created_at) }}</td>
                <td><span class="badge badge-gray">{{ entryTypeLabel(e.entry_type) }}</span></td>
                <td class="col-num mono" :class="e.amount < 0 ? 'neg' : 'pos'">{{ fmtSigned(e.amount) }}</td>
                <td v-if="!balancesHidden" class="col-num mono">{{ fmtNum(e.balance_after) }}</td>
                <td class="mono">{{ e.pool || '-' }}</td>
                <td class="mono">{{ e.ref_type }}{{ e.ref_id ? ' / ' + e.ref_id : '' }}</td>
                <td>{{ e.note || '-' }}</td>
              </tr>
              <tr v-if="report.entries.length === 0">
                <td :colspan="balancesHidden ? 6 : 7" class="empty-cell">{{ t('ledger.entries.empty') }}</td>
              </tr>
            </tbody>
          </table>
        </DataTable>
      </section>
    </template>
  </div>
</template>

<style scoped>
.ledger-page { padding: 20px; }
.ledger-sub { margin: -6px 0 12px; color: var(--muted); font-size: 13px; }
.ledger-crumbs { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 14px; font-size: 13px; }
.crumb-link { background: none; border: none; padding: 0; color: var(--accent); cursor: pointer; font-size: 13px; }
.crumb-link.active { color: var(--text); font-weight: 600; cursor: default; }
.crumb-sep { color: var(--muted); }
.crumb-current { font-weight: 600; }
.ledger-cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 10px; margin-bottom: 18px; }
.ledger-card { background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 10px 12px; }
.ledger-card .card-label { font-size: 12px; color: var(--muted); margin-bottom: 4px; }
.ledger-card .card-value { font-size: 18px; font-weight: 600; }
.ledger-card.pos .card-value { color: var(--success); }
.ledger-card.neg .card-value { color: var(--danger); }
.ledger-card.muted .card-value { color: var(--text); font-weight: 500; }
.ledger-section { margin-bottom: 22px; }
.ledger-section h3 { font-size: 14px; margin: 0 0 8px; display: flex; align-items: center; gap: 8px; }
.section-hint { font-size: 12px; font-weight: 400; color: var(--muted); }
.ledger-table { width: 100%; }
.ledger-table th, .ledger-table td { white-space: nowrap; }
.col-num { text-align: right; }
.cell-sub { display: block; font-size: 11px; color: var(--muted); }
.mono { font-family: 'SF Mono', 'Fira Code', monospace; font-size: 12px; }
.mono-time { font-size: 12px; color: var(--muted); }
.empty-cell { text-align: center; padding: 28px; color: var(--muted); }
.truncated-note { margin: 0 0 8px; padding: 6px 10px; border-radius: 6px; background: var(--warning-bg, #fff7e6); color: var(--warning, #ad6800); font-size: 12px; }
.pos { color: var(--success); }
.neg { color: var(--danger); }
.txt-muted { color: var(--muted); }
.badge-green { background: var(--success-bg); color: var(--success); }
.badge-red { background: var(--danger-bg); color: var(--danger); }
.badge-yellow { background: var(--warning-bg); color: var(--warning); }
.badge-blue { background: var(--info-bg); color: var(--accent); }
.badge-gray { background: var(--neutral-bg); color: var(--muted); }
.loading { text-align: center; padding: 40px; color: var(--muted); }
</style>
