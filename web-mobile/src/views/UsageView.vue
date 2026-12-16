<script setup lang="ts">
// UsageView — 用量：Tab 停靠（07 §5 简化：点按切换，不做横滑）+ 汇总卡 +
// 按模型宽表（专注模式）。Tab 独立数据、共享一次拉取。
//
// 2026-12-16 图表化＋自动刷新（对齐 PC SessionStatsPanel：5 分钟自动刷新 +
// ECharts 趋势/环形图）：
//   · 汇总/按模型数据 5min 轮询（document.hidden 跳过、卸载清理、
//     轮询走同一 aborter 链：新请求天然打断上一发）；
//   · 按模型 tab → Top8 请求量 BarList（对齐 PC Top 模型用量排行）；
//   · 成本趋势 tab → top8 占比 DonutChart（percentage 字段现成）+ 图例。
//     ★ 后端把第 9 名以后合并进「其他」（other_count > 0 ⇒ entries 非全集），
//       donut 只画 top8 片，「其他」不进环（画进会与图例表格的双口径打架）。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useHyperPage } from '@/hyper'
import {
  COST_TREND_DIMENSIONS,
  fetchUsageByModel,
  fetchUsageSummary,
  readCostTrend,
  unwrapModelUsage,
  type CostTrendDimension,
  type CostTrendReading,
  type ModelUsage,
  type UsageSummary,
} from '@/api/usage'
import { fetchCostTrend } from '@/api/usageEnhanced'
import { t } from '@/i18n'
import AppStateView from '@/components/common/AppStateView.vue'
import StatCard from '@/components/common/StatCard.vue'
import DataTableFocus from '@/components/common/DataTableFocus.vue'
import BarList, { type BarItem } from '@/components/common/BarList.vue'
import DonutChart, { type DonutSlice } from '@/components/common/DonutChart.vue'
import { fmtInt, fmtNum, fmtUsd } from '@/utils/format'

useHyperPage({ title: () => t('usage.title') })

const tab = ref<'summary' | 'byModel' | 'costTrend'>('summary')
const summary = ref<UsageSummary | null>(null)
const modelItems = ref<ModelUsage[]>([])
const degraded = ref(false)
const loading = ref(true)
const error = ref<string | null>(null)

let aborter: AbortController | null = null

async function load(): Promise<void> {
  aborter?.abort()
  aborter = new AbortController()
  const signal = aborter.signal
  error.value = null
  try {
    const [s, m] = await Promise.all([fetchUsageSummary(7, { signal }), fetchUsageByModel(7, { signal })])
    summary.value = s
    const unwrapped = unwrapModelUsage(m)
    modelItems.value = unwrapped.items
    degraded.value = unwrapped.degraded
  } catch (err) {
    if ((err as { name?: string })?.name === 'AbortError') return
    error.value = err instanceof Error ? err.message : String(err)
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

onMounted(() => {
  void load()
  // ★ 5min 自动刷新（对齐 PC SessionStatsPanel 的 autoRefresh 300s）。
  //   轮询走同一个 load()：aborter 链保证新请求打断上一发；document.hidden
  //   时跳过（后台标签不烧请求），卸载时清定时器 + 断在途请求。
  pollTimer = window.setInterval(() => {
    if (disposed || document.hidden) return
    void load()
  }, POLL_INTERVAL_MS)
})
onBeforeUnmount(() => {
  disposed = true
  if (pollTimer !== null) window.clearInterval(pollTimer)
  aborter?.abort()
})

const sortedModels = computed(() => [...modelItems.value].sort((a, b) => b.total_requests - a.total_requests))

// ── 图表派生（2026-12-16 图表化）──────────────────────────────────────────

const POLL_INTERVAL_MS = 300_000 // 5 分钟，与 PC SessionStatsPanel.refreshInterval 同值
let pollTimer: number | null = null
let disposed = false

/**
 * 按模型 Top8 请求量条形（对齐 PC Top 模型用量排行）。
 * percent 按第一名归一（BarList 的口径是相对条长）。
 */
const modelBars = computed<BarItem[]>(() => {
  const items = sortedModels.value
    .filter((m) => Number.isFinite(m.total_requests) && m.total_requests > 0)
    .slice(0, 8)
  const max = Math.max(...items.map((m) => m.total_requests), 0)
  if (max <= 0) return []
  return items.map((m) => ({
    label: m.model,
    valueText: fmtInt(m.total_requests),
    percent: (m.total_requests / max) * 100,
  }))
})

/**
 * 成本趋势 top8 占比 donut（percentage 字段现成，0-100）。
 * ★ 只画 top8 片：「其他」（other_count>0 时后端合并的剩余项）不进环 ——
 *   环是「前 8 名的相对构成」，图例与表格承担全集口径。
 * ★ 降级/空态不画：costTrend.kind !== 'ok' 时模板里根本不渲染这一块。
 */
const DONUT_TONES = [
  'var(--app-primary)',
  'var(--app-success)',
  'var(--app-info)',
  'var(--app-warning)',
  'var(--app-danger)',
]
const costSlices = computed<DonutSlice[]>(() => {
  if (costTrend.value?.kind !== 'ok') return []
  const entries = costTrend.value.entries
    .filter((e) => Number.isFinite(e.total_cost_usd) && e.total_cost_usd > 0)
    .slice(0, 8)
  return entries.map((e, i) => ({
    label: e.dimension_value,
    value: e.total_cost_usd,
    color: DONUT_TONES[i % DONUT_TONES.length] ?? 'var(--app-primary)',
  }))
})

// ── 成本趋势（cost-trend）─────────────────────────────────────────────
// ★ 降级与「真的零花费」必须分开：后端可选视图未迁移时返回 200 +
//   一次系统降级会被显示成「这周没花钱」。
const costGroupBy = ref<CostTrendDimension>('model')
const costTrend = ref<CostTrendReading | null>(null)
const costLoading = ref(false)
const costError = ref<string | null>(null)

const COST_DIMS: CostTrendDimension[] = [...COST_TREND_DIMENSIONS]

async function loadCostTrend(): Promise<void> {
  costLoading.value = true
  costError.value = null
  try {
    costTrend.value = readCostTrend(await fetchCostTrend({ group_by: costGroupBy.value, days: 7 }))
  } catch (err) {
    if ((err as { name?: string })?.name === 'AbortError') return
    costError.value = err instanceof Error ? err.message : String(err)
    costTrend.value = null
  } finally {
    costLoading.value = false
  }
}

async function onCostDimChange(d: CostTrendDimension): Promise<void> {
  if (costGroupBy.value === d) return
  costGroupBy.value = d
  await loadCostTrend()
}
</script>

<template>
  <div class="page usage">
    <!-- Tab 停靠：.page 即滚动宿主，sticky top:0 = 顶栏下沿（07 §4 effectiveTop） -->
    <div class="usage__tabs" role="tablist">
      <button
        type="button"
        role="tab"
        class="usage__tab"
        :class="{ 'usage__tab--active': tab === 'summary' }"
        :aria-selected="tab === 'summary'"
        @click="tab = 'summary'"
      >
        {{ t('usage.summary') }}
      </button>
      <button
        type="button"
        role="tab"
        class="usage__tab"
        :class="{ 'usage__tab--active': tab === 'byModel' }"
        :aria-selected="tab === 'byModel'"
        @click="tab = 'byModel'"
      >
        {{ t('usage.byModel') }}
      </button>
      <button
        type="button"
        role="tab"
        class="usage__tab"
        :class="{ 'usage__tab--active': tab === 'costTrend' }"
        :aria-selected="tab === 'costTrend'"
        @click="tab = 'costTrend'; void loadCostTrend()"
      >
        {{ t('usage.costTrend') }}
      </button>
    </div>

    <AppStateView :loading="loading" :error="error" @retry="load">
      <template v-if="tab === 'summary' && summary">
        <!-- ★ 2026-10-06：原先降级只在「请求数」一张卡的 hint 上提示，其余 5 张卡
             照常显示 0（tokens / cost / credits / 成功率 / 延迟）。
             ⇒ 一次后端视图缺失会被读成「这段时间真的一分钱没花、零调用」。
             现在降级是**整块**声明：降级时不再展示那些无依据的 0。 -->
        <p v-if="summary.degraded" class="usage__degraded" role="status">
          <span class="badge badge--warning">{{ t('home.degraded') }}</span>
          {{ t('usage.summaryDegraded') }}
        </p>
        <div v-else class="usage__grid">
          <StatCard :label="t('home.totalRequests')" :value="fmtInt(summary.total_requests)" :hint="summary.degraded ? t('home.summaryMissing') : undefined" />
          <StatCard :label="t('home.totalTokens')" :value="fmtInt(summary.total_prompt_tokens + summary.total_completion_tokens)" />
          <StatCard :label="t('home.totalCost')" :value="fmtUsd(summary.total_cost_usd)" />
          <StatCard :label="t('home.creditsCharged')" :value="fmtInt(summary.total_credits_charged)" />
          <StatCard :label="t('home.successRate')" :value="summary.success_rate != null ? fmtNum(summary.success_rate, 2) + '%' : '—'" />
          <StatCard :label="t('home.avgLatency')" :value="summary.avg_latency_ms != null ? fmtInt(Math.round(summary.avg_latency_ms)) + 'ms' : '—'" />
        </div>
        <p class="usage__period">{{ t('usage.period') }}</p>
      </template>

      <template v-else-if="tab === 'byModel'">
        <div class="usage__focus-head">
          <span v-if="degraded" class="badge badge--warning">{{ t('home.degraded') }}</span>
        </div>

        <!-- ★ Top8 请求量条形：读排行的入口（表格承担精确读数） -->
        <section v-if="modelBars.length" class="usage__chart-card">
          <p class="usage__chart-title">{{ t('usage.topModelBars') }}</p>
          <BarList :items="modelBars" />
        </section>

        <DataTableFocus :title="t('usage.byModel')">
          <div class="table-scroll">
            <table class="table">
              <thead>
                <tr>
                  <th>{{ t('usage.model') }}</th>
                  <th class="num">{{ t('usage.requests') }}</th>
                  <th class="num">{{ t('usage.tokens') }}</th>
                  <th class="num">{{ t('usage.cost') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="m in sortedModels" :key="m.model">
                  <td>{{ m.model }}</td>
                  <td class="num">{{ fmtInt(m.total_requests) }}</td>
                  <td class="num">{{ fmtInt(m.total_tokens) }}</td>
                  <td class="num">{{ fmtUsd(m.total_cost_usd) }}</td>
                </tr>
                <tr v-if="sortedModels.length === 0">
                  <td colspan="4">{{ t('common.empty') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </DataTableFocus>
      </template>

      <!-- 成本趋势：降级 / 真空 / 有数据 三态严格分开 -->
      <template v-else-if="tab === 'costTrend'">
        <!-- ★ 成本占比 donut：top8 成本片的相对构成（表格承担全集与精确读数）。
             降级 / 真空态不渲染（costSlices 只在 kind==='ok' 时非空）。 -->
        <section v-if="costSlices.length" class="usage__chart-card">
          <p class="usage__chart-title">{{ t('usage.costShareDonut') }}</p>
          <div class="usage__donut-row">
            <DonutChart :slices="costSlices" :size="124">
              <span class="usage__donut-center">{{ t('usage.costShareDonut') }}</span>
            </DonutChart>
            <ul class="usage__legend">
              <li v-for="s in costSlices" :key="s.label">
                <span class="usage__legend-dot" :style="{ background: s.color }" />
                <span class="usage__legend-k">{{ s.label }}</span>
                <span class="usage__legend-v">{{ fmtUsd(s.value) }}</span>
              </li>
            </ul>
          </div>
        </section>

        <div class="usage__dims">
          <button
            v-for="d in COST_DIMS"
            :key="d"
            type="button"
            class="usage__dim"
            :class="{ 'usage__dim--on': costGroupBy === d }"
            @click="onCostDimChange(d)"
          >
            {{ t(`usage.dim.${d}`) }}
          </button>
        </div>

        <p v-if="costLoading" class="usage__hint-line">{{ t('common.loading') }}</p>
        <p v-else-if="costError" class="usage__hint-line usage__hint-line--err">{{ costError }}</p>

        <template v-else-if="costTrend">
          <!-- 三态各自的文案，绝不混用 -->
          <p v-if="costTrend.kind === 'degraded'" class="usage__degraded" role="status">
            <span class="badge badge--warning">{{ t('home.degraded') }}</span>
            {{ t('usage.costTrendDegraded') }}
            <span v-if="costTrend.reason" class="usage__degraded-reason">{{ costTrend.reason }}</span>
          </p>
          <p v-else-if="costTrend.kind === 'empty'" class="usage__hint-line">
            {{ t('usage.costTrendEmpty') }}
          </p>
          <template v-else>
            <p class="usage__cost-total">
              {{ t('usage.totalCostLabel') }} {{ fmtUsd(costTrend.totalCost) }}
            </p>
            <DataTableFocus :title="t('usage.costTrend')">
              <div class="table-scroll">
                <table class="table">
                <thead>
                  <tr>
                    <th>{{ t('usage.dimensionLabel') }}</th>
                    <th class="num">{{ t('usage.requests') }}</th>
                    <th class="num">{{ t('usage.cost') }}</th>
                    <th class="num">{{ t('usage.percent') }}</th>
                    <th class="num">{{ t('usage.errorRate') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="e in costTrend.entries" :key="e.dimension_value">
                    <td>{{ e.dimension_value }}</td>
                    <td class="num">{{ fmtInt(e.request_count) }}</td>
                    <td class="num">{{ fmtUsd(e.total_cost_usd) }}</td>
                    <td class="num">{{ fmtNum(e.percentage, 1) }}%</td>
                    <td class="num">{{ fmtNum(e.error_rate * 100, 1) }}%</td>
                  </tr>
                </tbody>
                </table>
              </div>
            </DataTableFocus>
          </template>
        </template>
      </template>
    </AppStateView>
  </div>
</template>

<style scoped>
.usage__degraded {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--app-space-2);
  padding: var(--app-space-3);
  margin-bottom: var(--app-space-3);
  border-radius: var(--app-radius);
  background: color-mix(in srgb, var(--app-warning) 10%, transparent);
  font-size: 0.8125rem;
  color: var(--app-text-secondary);
}

.usage__degraded-reason {
  display: block;
  width: 100%;
  font-size: 0.6875rem;
  color: var(--app-text-muted);
}

.usage__hint-line {
  margin: var(--app-space-2) 0;
  font-size: 0.8125rem;
  color: var(--app-text-secondary);
}

.usage__hint-line--err {
  color: var(--app-danger);
}

.usage__dims {
  display: flex;
  gap: var(--app-space-2);
  overflow-x: auto;
  padding-bottom: var(--app-space-2);
}

.usage__dim {
  flex: 0 0 auto;
  min-height: 48px;
  padding: 0 var(--app-space-3);
  /* R1（17 §4-R1 / 06 §7）：新增触控控件一律 ≥48 CSS px。
     44px 是存量 .btn 的下限、不是新标准；这些 chip 是 2026-10-06 新增的，
     走的是自定义选择器而非 .btn，故此前落在 32-40px —— 违反 R1。 */
  border: 1px solid var(--app-border);
  border-radius: 999px;
  background: var(--app-surface);
  color: var(--app-text-secondary);
  font: inherit;
  font-size: 0.8125rem;
  cursor: pointer;
}

.usage__dim--on {
  background: var(--app-primary);
  border-color: var(--app-primary);
  color: var(--app-on-primary);
}

.usage__cost-total {
  margin: var(--app-space-2) 0;
  font-size: 0.9375rem;
  font-weight: 600;
}

.usage__tabs {
  position: sticky;
  top: 0;
  z-index: 2;
  display: flex;
  gap: var(--app-space-1);
  background: var(--app-bg);
  padding: var(--app-space-2) 0;
  margin-bottom: var(--app-space-2);
}

.usage__tab {
  flex: 1;
  /* R1-legacy：存量 44px（首个落地轮既有，R1 明确 44 是存量下限而非新标准）。
     保留原值以免改变存量控件的手感；新增控件一律走 48px（见 §11.27）。 */
  min-height: 44px;
  border: 1px solid var(--app-border);
  border-radius: var(--app-radius);
  background: var(--app-surface);
  color: var(--app-text-secondary);
  font-size: 0.875rem;
  font-weight: 500;
  cursor: pointer;
}

.usage__tab--active {
  border-color: var(--kx-primary);
  color: var(--kx-primary);
  background: var(--app-primary-soft);
}

.usage__grid {
  display: grid;
  /* ★ 列数用 auto-fit，让「装得下几列就排几列」。
     ⚠️⚠️ **下面这段理由已被 §4.6.72 / §4.6.74 推翻，保留原文只为对照，不要再当依据：**
     原写「font_scale 改的是**根字号**，改不动 min-width:600px 的视口像素 ⇒ 列数不变；
     同时外层 padding 用 rem ⇒ 字号越大、可用宽越小（实测 390 视口 358px@1.0× →
     326px@2.0×）；两个方向叠加 ⇒ 值槽宽随字号**反向缩小**（141px → 89px）」——
     **三处都不成立**：① font_scale 根本不碰 rem 基数（真机 font_scale=2.0 时
     `1rem` 仍 16px、`9em` 仍 126px，只有渲染字号翻倍）；② padding 是 rem，
     所以它**一点也不缩**，可用宽不变（真机容器宽恒 379.4px、gap 恒 8px）；
     ③ 因此也不存在「槽宽反向缩小」。
     真实机制：字放大 2×、版式一点没放宽 ⇒ 值槽恒 152px 而数字需 221~238px。
     `auto-fit` 在这个机制下**并不能**让列数下降（rem 轨道下限恒定 ⇒ 恒 2 列），
     它只是无害的兜底；真正解决截断的是 `.stat-card__value` 允许换行（§4.6.74）。
     ⚠️ min 用 `min(9rem, 100%)`：`min()` 兜底防止窄视口下轨道下限撑破容器。
     ⚠️⚠️ **只用在 compact 这一支。** `@media (min-width: 600px)` 里的列数
     **必须保持写死**：第一版把它换成 auto-fit(7rem)，宽视口从 4 列变 6 列、
     卡片变窄 ⇒ 7 个 ≥600px 视口**新增**量值截断（§4.6.70 第四节）。 */
  grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr));
  gap: var(--app-space-2);
}

@media (min-width: 600px) {
  .usage__grid {
    /* ⚠️ 保持写死 3 列，不要换成 auto-fit（见 HomeView 同处注释） */
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

.usage__period {
  margin-top: var(--app-space-4);
  font-size: 0.75rem;
  color: var(--app-text-muted);
  text-align: center;
}

.usage__focus-head {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--app-space-2);
  margin-bottom: var(--app-space-2);
}

/* ── 图表卡（2026-12-16 图表化）────────────────────────────────────────── */
.usage__chart-card {
  border: 1px solid var(--app-border);
  border-radius: var(--app-radius);
  background: var(--app-surface);
  padding: var(--app-space-3);
  margin-bottom: var(--app-space-3);
}
.usage__chart-title {
  margin: 0 0 var(--app-space-2);
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--app-text-secondary);
}
.usage__donut-row {
  display: flex;
  align-items: center;
  gap: var(--app-space-3);
  flex-wrap: wrap;
}
.usage__donut-center {
  font-size: 0.625rem;
  color: var(--app-text-muted);
  max-width: 72px;
  text-align: center;
}
.usage__legend {
  list-style: none;
  margin: 0;
  padding: 0;
  flex: 1 1 140px;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 0.75rem;
  color: var(--app-text-secondary);
}
.usage__legend li {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.usage__legend-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  flex-shrink: 0;
}
.usage__legend-k {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.usage__legend-v {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
  color: var(--app-text);
  flex-shrink: 0;
}
</style>
