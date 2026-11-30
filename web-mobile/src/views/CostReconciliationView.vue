<script setup lang="ts">
// CostReconciliationView — 供应商费用对账。
//
// 2026-10-11（第二百零二批）：三件事一起改。
// 1. 月份选择原为 `<input type="month">`，iOS 同时弹键盘与转盘、半屏被压；
//    改为年份 + 月份两个 `<select>`，iOS 转盘不触发键盘，且月字段支持「全部月份」。
// 2. 「查询」按钮原本嵌在 page body 的 `.page__header`，与顶栏标题同排、独占一行；
//    现在改为顶栏右侧 actions（与 ProvidersView / ConnectionsView 同款），移除页面内那一行。
// 3. `<header class="page__header">` 同时被砍掉，标题由 AppTopbar 单一来源（06 §7）。
//
// 2026-11-30（图表化轮）：汇总从「三个裸数字」升级为「数字 + 图」：
//   · 双环对比：网关 vs 供应商总费用的 donut（中心放差率读数）；
//   · 逐供应商费用条形（BarList，一眼看出钱花在谁身上）；
//   · 差异卡保留数字口径，另加差异构成条（正常/差异较大/无账单 三段占比）。
//   ⚠️ 差率环的口径：diffDonut 用「供应商侧为 0 而网关有量」的记录把
//      providerTotal 视作不可信（hasBill=false）——图只画 hasBill 的记录，
//      无账单供应商走「无账单」段，不参与费用比例，避免把「账单没导入」
//      画成「供应商费用为 0」。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fetchCostReconciliation, type CostReconciliationRecord } from '@/api/costReconciliation'
import { useHyperPage } from '@/hyper'
import { useTopbarAction } from '@/components/shell/topbarActions'
import { t, getLocale } from '@/i18n'
import AppStateView from '@/components/common/AppStateView.vue'
import DonutChart from '@/components/common/DonutChart.vue'
import BarList, { type BarItem } from '@/components/common/BarList.vue'
import { formatApiError } from '@/utils/errors'

function currentYearMonth(): { year: number; month: number } {
  const now = new Date()
  return { year: now.getUTCFullYear(), month: now.getUTCMonth() + 1 }
}

// 月份下拉的取值：'all' 表示「全部月份」由前端聚合；其余为 1..12 的字符串形式，
// 拼接成 YYYY-MM 喂给 fetchCostReconciliation。
const MONTH_OPTIONS: Array<{ value: string; labelKey: string }> = [
  { value: 'all', labelKey: 'reconciliation.allMonths' },
  { value: '1', labelKey: 'common.month.jan' },
  { value: '2', labelKey: 'common.month.feb' },
  { value: '3', labelKey: 'common.month.mar' },
  { value: '4', labelKey: 'common.month.apr' },
  { value: '5', labelKey: 'common.month.may' },
  { value: '6', labelKey: 'common.month.jun' },
  { value: '7', labelKey: 'common.month.jul' },
  { value: '8', labelKey: 'common.month.aug' },
  { value: '9', labelKey: 'common.month.sep' },
  { value: '10', labelKey: 'common.month.oct' },
  { value: '11', labelKey: 'common.month.nov' },
  { value: '12', labelKey: 'common.month.dec' },
]

const initial = currentYearMonth()
const year = ref(initial.year)
const monthValue = ref(String(initial.month))

const month = computed(() => {
  if (monthValue.value === 'all') return 'all'
  return `${year.value}-${monthValue.value.padStart(2, '0')}`
})

// 年份范围：当前 ±3 年（覆盖 36 个月缓冲）。年度选择器是可选信息，避免让用户翻日历。
const yearOptions = computed(() => {
  const cy = new Date().getUTCFullYear()
  const list: number[] = []
  for (let y = cy - 3; y <= cy + 1; y += 1) list.push(y)
  return list
})

useHyperPage({ title: () => t('reconciliation.title') })
let generation = 0
let aborter: AbortController | null = null
watch([year, monthValue], () => { ++generation; aborter?.abort(); records.value = []; selected.value = null; error.value = ''; loading.value = false })
onBeforeUnmount(() => { ++generation; aborter?.abort() })
const loading = ref(false)
const error = ref('')
const records = ref<CostReconciliationRecord[]>([])
const selected = ref<CostReconciliationRecord | null>(null)
const totalGatewayCost = computed(() => records.value.reduce((sum, record) => sum + record.gateway_total_cost, 0))
const totalProviderCost = computed(() => records.value.reduce((sum, record) => sum + record.provider_total_cost, 0))
const driftCount = computed(() => records.value.filter(isDrift).length)

function hasBill(record: CostReconciliationRecord): boolean {
  return record.data_source !== '' || record.provider_total_tokens !== 0 || record.provider_total_cost !== 0
}

function isDrift(record: CostReconciliationRecord): boolean {
  return hasBill(record) && ((record.provider_total_cost === 0 && record.gateway_total_cost !== 0) || (record.provider_total_tokens === 0 && record.gateway_total_tokens !== 0) || Math.abs(record.cost_diff_rate) > 0.05 || Math.abs(record.token_diff_rate) > 0.05)
}

function money(value: number): string {
  return new Intl.NumberFormat(getLocale(), { style: 'currency', currency: 'USD', maximumFractionDigits: 4 }).format(value)
}

function number(value: number): string { return new Intl.NumberFormat(getLocale()).format(value) }
function percent(value: number): string { return new Intl.NumberFormat(getLocale(), { style: 'percent', maximumFractionDigits: 2 }).format(value) }

// ── 2026-11-30 图表化轮 ──────────────────────────────────────────────────

/** 双环费用对比：只画 hasBill 的记录（无账单不参与「供应商 0 元」的假比例）。 */
const billedRecords = computed(() => records.value.filter(hasBill))

const costDonutSlices = computed(() => {
  const gw = Math.max(totalGatewayCost.value, 0)
  const pv = Math.max(totalProviderCost.value, 0)
  if (gw + pv <= 0) return []
  return [
    { label: t('reconciliation.gateway'), value: gw, color: 'var(--app-primary)' },
    { label: t('reconciliation.provider'), value: pv, color: 'var(--app-success)' },
  ]
})

/** 中心差率读数：供应商侧全没账单时是「—」，不冒充 0%。 */
const costDiffText = computed(() => {
  if (!billedRecords.value.length || totalProviderCost.value === 0) return '—'
  return percent(totalGatewayCost.value === 0 ? 0 : (totalGatewayCost.value - totalProviderCost.value) / totalProviderCost.value)
})

/** 差异构成：正常 / 差异较大 / 无账单 三段占比（对齐三张汇总卡的口径）。 */
const driftSegments = computed(() => {
  const total = records.value.length
  if (total === 0) return []
  const noBill = records.value.length - billedRecords.value.length
  return [
    { label: t('reconciliation.segOk'), value: billedRecords.value.length - driftCount.value, color: 'var(--app-success)' },
    { label: t('reconciliation.driftCount'), value: driftCount.value, color: 'var(--app-warning)' },
    { label: t('reconciliation.noBill'), value: noBill, color: 'var(--app-surface-muted)' },
  ].filter((s) => s.value > 0)
})

/** 逐供应商费用条形（网关口径为主数；hasBill 的加供应商侧副数）。 */
const costBars = computed<BarItem[]>(() => {
  const items = [...records.value].sort((a, b) => b.gateway_total_cost - a.gateway_total_cost).slice(0, 8)
  const max = Math.max(...items.map((r) => r.gateway_total_cost), 0)
  if (max <= 0) return []
  return items.map((r) => ({
    label: t('reconciliation.providerId', { id: r.provider_id }),
    valueText: money(r.gateway_total_cost),
    percent: (r.gateway_total_cost / max) * 100,
    subText: hasBill(r) ? money(r.provider_total_cost) : '—',
    tone: isDrift(r) ? 'var(--app-warning)' : 'var(--app-primary)',
  }))
})

async function load(): Promise<void> {
  aborter?.abort()
  aborter = new AbortController()
  const current = ++generation
  records.value = []
  selected.value = null
  loading.value = true
  error.value = ''
  try {
    // 「全部月份」由前端并发拿 12 个月聚合；monthValue='all' 时 year 只作范围限定。
    if (monthValue.value === 'all') {
      const targets = MONTH_OPTIONS
        .filter((option) => option.value !== 'all')
        .map((option) => `${year.value}-${option.value.padStart(2, '0')}`)
      const settled = await Promise.allSettled(targets.map((m) => fetchCostReconciliation(m, { signal: aborter!.signal })))
      if (current !== generation) return
      const merged: CostReconciliationRecord[] = []
      for (const result of settled) {
        if (result.status === 'fulfilled') merged.push(...result.value.items)
      }
      records.value = merged
      selected.value = null
    } else {
      const response = await fetchCostReconciliation(month.value as string, { signal: aborter.signal })
      if (current !== generation) return
      records.value = response.items
      selected.value = null
    }
  } catch (reason) {
    if (current !== generation) return
    error.value = reason instanceof Error ? formatApiError(reason) : t('reconciliation.loadFailed')
  } finally {
    if (current === generation) loading.value = false
  }
}

// 顶栏右侧「刷新」actions：把原本嵌在 `.page__header` 的查询按钮迁过来。
// 用 disabled 函数把 loading 状态绑到 actions 上，避免组件卸载后按钮还能点。
useTopbarAction({
  key: 'reconciliation-refresh',
  label: () => t('reconciliation.refresh'),
  icon: 'refresh',
  disabled: () => loading.value,
  onClick: () => { void load() },
})

onMounted(() => { void load() })
</script>

<template>
  <div class="view-root reconciliation">
    <div class="reconciliation__filters">
      <label><span>{{ t('reconciliation.monthYear') }}</span><select v-model.number="year" data-testid="reconciliation-year">
        <option v-for="y in yearOptions" :key="y" :value="y">{{ y }}</option>
      </select></label>
      <label><span>{{ t('reconciliation.month') }}</span><select v-model="monthValue" data-testid="reconciliation-month">
        <option v-for="option in MONTH_OPTIONS" :key="option.value" :value="option.value">{{ t(option.labelKey) }}</option>
      </select></label>
    </div>
    <p class="reconciliation__scope">{{ t('reconciliation.scope') }}</p>
    <AppStateView v-if="loading && !records.length" :loading="true" :loading-text="t('common.loading')" />
    <AppStateView v-else-if="error && !records.length" :error="error" @retry="load" />
    <template v-else>
      <p v-if="error" class="reconciliation__error" role="alert">{{ error }}</p>
      <section class="reconciliation__summary">
        <article><span>{{ t('reconciliation.gatewayTotal') }}</span><strong>{{ money(totalGatewayCost) }}</strong></article>
        <article><span>{{ t('reconciliation.providerTotal') }}</span><strong>{{ records.some((record) => !hasBill(record)) ? '—' : money(totalProviderCost) }}</strong></article>
        <article><span>{{ t('reconciliation.driftCount') }}</span><strong>{{ number(driftCount) }}</strong></article>
      </section>

      <!-- 图表化：双环费用对比 + 逐供应商条形 + 差异构成 -->
      <section v-if="records.length" class="reconciliation__charts" data-testid="reconciliation-charts">
        <div class="reconciliation__donut-row">
          <DonutChart :slices="costDonutSlices" :size="124">
            <span class="reconciliation__donut-center-label">{{ t('reconciliation.costDiffLabel') }}</span>
            <span class="reconciliation__donut-center-value num">{{ costDiffText }}</span>
          </DonutChart>
          <DonutChart :slices="driftSegments" :size="124">
            <span class="reconciliation__donut-center-label">{{ t('reconciliation.driftCount') }}</span>
            <span class="reconciliation__donut-center-value num">{{ number(driftCount) }}</span>
          </DonutChart>
        </div>
        <ul class="reconciliation__legend">
          <li><span class="reconciliation__dot" style="background: var(--app-primary)" />{{ t('reconciliation.gateway') }}</li>
          <li><span class="reconciliation__dot" style="background: var(--app-success)" />{{ t('reconciliation.provider') }}</li>
          <li><span class="reconciliation__dot" style="background: var(--app-warning)" />{{ t('reconciliation.driftCount') }}</li>
          <li><span class="reconciliation__dot" style="background: var(--app-surface-muted)" />{{ t('reconciliation.noBill') }}</li>
        </ul>
        <div v-if="costBars.length" class="reconciliation__bars">
          <p class="reconciliation__bars-title">{{ t('reconciliation.perProvider') }}</p>
          <BarList :items="costBars" />
        </div>
      </section>

      <p v-if="!records.length" class="reconciliation__empty">{{ t('common.empty') }}</p>
      <button v-for="record in records" :key="record.id" type="button" class="reconciliation__card" @click="selected = selected?.id === record.id ? null : record">
        <div class="reconciliation__card-head">
          <strong>{{ t('reconciliation.providerId', { id: record.provider_id }) }}</strong>
          <span v-if="hasBill(record)" class="badge" :class="isDrift(record) ? 'badge--warning' : 'badge--success'">{{ t('reconciliation.costDiff', { rate: record.provider_total_cost === 0 ? '—' : percent(record.cost_diff_rate) }) }}</span>
          <span v-else class="badge badge--muted">{{ t('reconciliation.noBill') }}</span>
        </div>
        <div class="reconciliation__costs"><span>{{ t('reconciliation.gateway') }} {{ money(record.gateway_total_cost) }}</span><span>{{ t('reconciliation.provider') }} {{ hasBill(record) ? money(record.provider_total_cost) : '—' }}</span></div>
        <div v-if="selected?.id === record.id" class="reconciliation__details">
          <dl>
            <div><dt>{{ t('reconciliation.gatewayTokens') }}</dt><dd>{{ number(record.gateway_total_tokens) }}</dd></div>
            <div><dt>{{ t('reconciliation.providerTokens') }}</dt><dd>{{ hasBill(record) ? number(record.provider_total_tokens) : '—' }}</dd></div>
            <div><dt>{{ t('reconciliation.tokenDiff') }}</dt><dd>{{ !hasBill(record) || record.provider_total_tokens === 0 ? '—' : percent(record.token_diff_rate) }}</dd></div>
            <div><dt>{{ t('reconciliation.inputOutput') }}</dt><dd>{{ number(record.gateway_input_tokens) }} / {{ number(record.gateway_output_tokens) }}</dd></div>
            <div><dt>{{ t('reconciliation.source') }}</dt><dd>{{ record.data_source || '—' }}</dd></div>
            <div><dt>{{ t('reconciliation.updated') }}</dt><dd>{{ new Date(record.updated_at).toLocaleString(getLocale()) }}</dd></div>
            <div v-if="record.notes"><dt>{{ t('reconciliation.notes') }}</dt><dd>{{ record.notes }}</dd></div>
          </dl>
        </div>
      </button>
    </template>
  </div>
</template>

<style scoped>
.reconciliation { display: flex; flex-direction: column; gap: var(--app-space-3); }
.reconciliation__filters { display: flex; align-items: end; gap: var(--app-space-2); flex-wrap: wrap; }
.reconciliation__filters label { display: flex; flex-direction: column; gap: var(--app-space-1); color: var(--app-text-muted); font-size: 0.75rem; }
.reconciliation__filters select { min-height: 48px; padding: 0 var(--app-space-2); border: 1px solid var(--app-border); border-radius: var(--app-radius); background: var(--app-surface); color: var(--app-text); font: inherit; }
.reconciliation__scope { margin: 0; color: var(--app-text-muted); font-size: 0.8125rem; }
.reconciliation__summary { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--app-space-2); }
.reconciliation__summary article { display: flex; min-width: 0; flex-direction: column; gap: var(--app-space-2); padding: var(--app-space-3); border: 1px solid var(--app-border-subtle); border-radius: var(--app-radius); background: var(--app-surface); }
.reconciliation__summary span { color: var(--app-text-muted); font-size: 0.75rem; }
.reconciliation__summary strong { overflow-wrap: anywhere; font-size: 0.95rem; }

/* ── 2026-11-30 图表化轮 ──────────────────────────────────────────────── */
.reconciliation__charts { display: flex; flex-direction: column; gap: var(--app-space-3); padding: var(--app-space-3); border: 1px solid var(--app-border-subtle); border-radius: var(--app-radius-lg); background: var(--app-surface); }
.reconciliation__donut-row { display: flex; justify-content: space-around; gap: var(--app-space-2); flex-wrap: wrap; }
.reconciliation__donut-center-label { font-size: 0.625rem; color: var(--app-text-muted); }
.reconciliation__donut-center-value { font-size: 0.95rem; font-weight: 700; color: var(--app-text); }
.reconciliation__legend { display: flex; flex-wrap: wrap; gap: var(--app-space-3); margin: 0; padding: 0; list-style: none; font-size: 0.75rem; color: var(--app-text-secondary); }
.reconciliation__legend li { display: inline-flex; align-items: center; gap: 4px; }
.reconciliation__dot { width: 10px; height: 10px; border-radius: 50%; flex-shrink: 0; }
.reconciliation__bars { display: flex; flex-direction: column; gap: var(--app-space-1); }
.reconciliation__bars-title { margin: 0; font-size: 0.75rem; color: var(--app-text-muted); }

.reconciliation__card { width: 100%; padding: var(--app-space-3); border: 1px solid var(--app-border); border-radius: var(--app-radius); background: var(--app-surface); color: var(--app-text); text-align: start; }
.reconciliation__card-head, .reconciliation__costs { display: flex; align-items: center; justify-content: space-between; gap: var(--app-space-2); }
.reconciliation__costs { justify-content: flex-start; flex-wrap: wrap; margin-top: var(--app-space-2); color: var(--app-text-secondary); font-size: 0.8125rem; }
.reconciliation__details { margin-top: var(--app-space-3); border-top: 1px solid var(--app-border-subtle); }
.reconciliation__details dl { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--app-space-2); padding-top: var(--app-space-2); margin: 0; }
.reconciliation__details dl div { min-width: 0; }
.reconciliation__details dt { color: var(--app-text-muted); font-size: 0.75rem; }
.reconciliation__details dd { margin: 2px 0 0; overflow-wrap: anywhere; }
.reconciliation__empty { text-align: center; color: var(--app-text-muted); }
.reconciliation__error { color: var(--app-danger); }
@media (max-width: 380px) { .reconciliation__summary { grid-template-columns: 1fr; } }
</style>
