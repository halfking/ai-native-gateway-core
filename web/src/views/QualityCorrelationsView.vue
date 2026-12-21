<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { useI18n } from 'vue-i18n'
import KxDateRangePicker from '../components/ui/KxDateRangePicker.vue'
import { useRangeDays } from '../composables/useSpanDaysRange'
import type { KxDateRange } from '../components/ui/kx-date-types'
import { useWindowClass } from '../composables/useWindowClass'
import { onBrandColor } from '../utils/onBrandColor'
import ResponsiveDataView from '../components/ui/ResponsiveDataView.vue'
import type { CardField } from '../components/ui/CardList.vue'
import {
  getQualityCorrelations,
  type QualityCorrelationResponse,
} from '../api'

const { t } = useI18n()
const { isCompact } = useWindowClass()

const resp = ref<QualityCorrelationResponse | null>(null)
const loading = ref(false)
const error = ref<string | null>(null)
const by = ref<'prompt_length' | 'tools' | 'images' | 'code_block'>('prompt_length')
// ★ 2026-11-23 时间范围静默改写收口轮：改用 useRangeDays（预设走 days 快路、自定义透传 start/end）
const days = ref(7)
const { presets: dayPresets, rangeValue, applyRange, customRange } = useRangeDays(days, [
  { days: 1, labelKey: 'qualityCorrelations.filter.days.d1' },
  { days: 7, labelKey: 'qualityCorrelations.filter.days.d7' },
  { days: 30, labelKey: 'qualityCorrelations.filter.days.d30' },
  { days: 90, labelKey: 'qualityCorrelations.filter.days.d90' },
])

/**
 * 后端在「无数据」时会把数组字段返成 **`null`**（Go 的 nil slice 被 JSON 序列化成
 * `null` 而不是 `[]`），而 `QualityCorrelationResponse` 把它们声明成**非空数组**
 * ⇒ 类型是**假的**。页面若直接 `resp.breakdown.reduce(...)` 就会抛
 * `TypeError: Cannot read properties of null (reading 'reduce')`
 * （本机实测：`/quality-correlations` 页，2026-10-20 逐页扫描抓到的唯一一条
 * JS 运行时异常）。
 *
 * 「无数据」是**合法业务状态**，必须渲染空态而不是抛异常。
 *
 * 归一化放在**边界**（写进 `resp` 之前）而不是模板里：
 *   · 模板继续用 `resp.breakdown` / `resp.insights`（既有跨层契约门禁钉的
 *     就是这个形态，且它们是本页**唯一**的数据出口）；
 *   · 页面各处拿到的都是数组，不需要各自设防（防御散落在 4 个模板表达式里
 *     就会漏掉第 5 个）。
 *
 * 后端也已改成恒返 `[]`（admin/quality_correlations.go），但**前端不能依赖
 * 后端**：同一份视图可能被别的后端实现喂数据。
 */
type QualityCorrelationWire = Omit<QualityCorrelationResponse, 'breakdown' | 'insights'> & {
  breakdown: QualityCorrelationResponse['breakdown'] | null
  insights: QualityCorrelationResponse['insights'] | null
}

function normalizeQualityCorrelations(
  raw: QualityCorrelationWire | null | undefined,
): QualityCorrelationResponse | null {
  if (!raw) return null
  return {
    ...raw,
    breakdown: Array.isArray(raw.breakdown) ? raw.breakdown : [],
    insights: Array.isArray(raw.insights) ? raw.insights : [],
  }
}

function onRangeApply(range: KxDateRange) {
  applyRange(range)
  void load()
}

async function load() {
  loading.value = true
  error.value = null
  try {
    const params: Parameters<typeof getQualityCorrelations>[0] = {
      by: by.value,
    }
    if (customRange.value) {
      params.start_date = customRange.value.start
      params.end_date = customRange.value.end
    } else {
      params.days = days.value
    }
    resp.value = normalizeQualityCorrelations(
      await getQualityCorrelations(params),
    )
  } catch (e: unknown) {
    error.value = surfaceError(e)
  } finally {
    loading.value = false
  }
}

function qualityColor(q: number): string {
  if (q >= 0.85) return '#22c55e'
  if (q >= 0.7) return '#84cc16'
  if (q >= 0.55) return '#eab308'
  if (q >= 0.4) return '#f97316'
  return '#ef4444'
}

function correlationColor(r: number): string {
  const abs = Math.abs(r)
  if (abs >= 0.7) return r > 0 ? '#22c55e' : '#ef4444'
  if (abs >= 0.4) return r > 0 ? '#84cc16' : '#f97316'
  if (abs >= 0.2) return '#eab308'
  return '#888'
}

/**
 * 2026-12-21 配色审计 C-02：相关系数徽章的文字色。
 *
 * ★ 这张色板是**字面量 hex**（不是主题令牌）⇒ 不能用 var(--on-primary)
 *   （主题令牌在亮暗两套皮肤里翻转，而这个色板不翻）
 *   ⇒ 必须**逐色**在「白字 / 深墨」之间取对比度更高者。
 * ★ 实测：白字压 #84cc16 只有 1.98、压 #eab308 只有 1.92 ⇒ 深墨（9.48 / 9.76）。
 */
function correlationBadgeStyle(r: number): { background: string; color: string } {
  const bg = correlationColor(r)
  return { background: bg, color: onBrandColor(bg) }
}

function fmtPct(v: number, digits = 1): string {
  return (v * 100).toFixed(digits) + '%'
}

function fmtMs(ms: number): string {
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

/** 样本数千分位。表格原先内联 `x.toLocaleString()`，搬出来给卡片共用同一份。 */
function fmtCount(n: number): string {
  return n.toLocaleString()
}

/** 成本：美元四位小数。表格原先内联 `$${x.toFixed(4)}`。 */
function fmtUsd(n: number): string {
  return `$${n.toFixed(4)}`
}

/**
 * 质量档位 → 卡片 tone。与 `qualityColor` 的 5 档色阶是**同一组阈值**，
 * 但收敛成 3 档（`CardField.tone` 只有 4 个取值）。
 * ⇒ 精确档位不丢：那一格的**数值**（如 `85.0%`）本来就在卡片上，
 * 颜色只承担「好 / 中 / 差」的粗信号。这是**有意的再编码**，不是漏。
 */
function qualityTone(v: number): 'good' | 'warn' | 'danger' {
  if (v >= 0.7) return 'good'
  if (v >= 0.4) return 'warn'
  return 'danger'
}

/**
 * ── H6 第八条切片（2026-10-06）：breakdown 表接 compact 卡片形态 ────────────
 * 本页**没有分页 API**（`getQualityCorrelations({days, by})` 一次取回整段），
 * 所以只改**呈现形态**，不引入连续加载。
 * `insights` 那一段是 `<ol>` 排名列表、自带序号与相关系数配色，**不是数据表** ——
 * 套 `CardList` 会丢掉序号与配色，所以不纳入本切片。
 *
 * 两处取舍（与切片七同源）：
 * 1. `#table` 槽内**保留 `v-if`**：桌面空态时原本整张表都不渲染，提到容器外
 *    会多出一个带边框的空表壳。
 * 2. **不传 `:loading`**：本段由 `v-if="resp"` 门控，`resp` 为空时整个 section
 *    都不渲染，传了就是死代码。
 */
const breakdownCardFields = computed<CardField[]>(() => [
  { key: 'samples', label: t('qualityCorrelations.breakdown.headers.samples'), format: (v) => fmtCount(Number(v)) },
  {
    key: 'success_rate',
    label: t('qualityCorrelations.breakdown.headers.success'),
    type: 'badge',
    tone: (row) => qualityTone(Number(row.success_rate)),
    format: (v) => fmtPct(Number(v)),
  },
  { key: 'avg_latency_ms', label: t('qualityCorrelations.breakdown.headers.latency'), format: (v) => fmtMs(Number(v)) },
  {
    key: 'avg_quality',
    label: t('qualityCorrelations.breakdown.headers.quality'),
    type: 'badge',
    tone: (row) => qualityTone(Number(row.avg_quality)),
    format: (v) => fmtPct(Number(v)),
  },
  { key: 'avg_cost_usd', label: t('qualityCorrelations.breakdown.headers.cost'), format: (v) => fmtUsd(Number(v)) },
])

function byLabel(b: string): string {
  const key = `qualityCorrelations.filter.by.${b}` as 'qualityCorrelations.filter.by.prompt_length'
  if (b === 'prompt_length' || b === 'tools' || b === 'images' || b === 'code_block') {
    return t(key)
  }
  return b
}

const totalSamples = computed(() => {
  if (!resp.value) return 0
  return resp.value.breakdown.reduce((acc, r) => acc + r.samples, 0)
})

onMounted(load)
</script>

<template>
  <div class="qc-view">
    <h1>{{ t('qualityCorrelations.title') }}</h1>
    <p class="subtitle">{{ t('qualityCorrelations.subtitle') }}</p>

    <section class="card filter-card">
      <div class="filter-bar">
        <label>{{ t('qualityCorrelations.filter.window') }}:
          <KxDateRangePicker
            :model-value="rangeValue"
            :presets="dayPresets"
            :max-span-days="90"
            @apply="onRangeApply"
          />
        </label>
        <label>{{ t('qualityCorrelations.filter.bucketBy') }}:
          <select v-model="by" @change="load">
            <option value="prompt_length">{{ t('qualityCorrelations.filter.by.prompt_length') }}</option>
            <option value="tools">{{ t('qualityCorrelations.filter.by.tools') }}</option>
            <option value="images">{{ t('qualityCorrelations.filter.by.images') }}</option>
            <option value="code_block">{{ t('qualityCorrelations.filter.by.code_block') }}</option>
          </select>
        </label>
        <button @click="load" :disabled="loading">
          {{ loading ? t('qualityCorrelations.filter.loading') : t('qualityCorrelations.filter.refresh') }}
        </button>
      </div>
      <p v-if="error" class="error">⚠️ {{ error }}</p>
    </section>

    <template v-if="resp">
      <p class="meta">
        <span>{{ t('qualityCorrelations.meta.generated') }}: {{ resp.generated_at }}</span>
        <span>{{ t('qualityCorrelations.meta.window') }}: {{ t('qualityCorrelations.meta.windowDays', { n: resp.window_days }) }}</span>
        <span>{{ t('qualityCorrelations.meta.totalSamples') }}: {{ totalSamples.toLocaleString() }}</span>
        <span v-if="totalSamples < 30" class="warn">⚠️ {{ t('qualityCorrelations.meta.needSamples') }}</span>
      </p>

      <section class="card">
        <h2>{{ t('qualityCorrelations.breakdown.title', { by: byLabel(by) }) }}</h2>
        <ResponsiveDataView
          :rows="resp.breakdown"
          title-key="bucket"
          :fields="breakdownCardFields"
          table-min-width="0px"
          :empty="isCompact && resp.breakdown.length === 0"
          :empty-text="t('qualityCorrelations.breakdown.empty')"
        >
          <template #table>
            <table v-if="resp.breakdown.length > 0" class="qc-table">
              <thead>
                <tr>
                  <th>{{ t('qualityCorrelations.breakdown.headers.bucket') }}</th>
                  <th>{{ t('qualityCorrelations.breakdown.headers.samples') }}</th>
                  <th>{{ t('qualityCorrelations.breakdown.headers.success') }}</th>
                  <th>{{ t('qualityCorrelations.breakdown.headers.latency') }}</th>
                  <th>{{ t('qualityCorrelations.breakdown.headers.quality') }}</th>
                  <th>{{ t('qualityCorrelations.breakdown.headers.cost') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="r in resp.breakdown" :key="r.bucket">
                  <td><span class="tag tag-bucket">{{ r.bucket }}</span></td>
                  <td>{{ fmtCount(r.samples) }}</td>
                  <td :style="{ color: qualityColor(r.success_rate), fontWeight: 600 }">
                    {{ fmtPct(r.success_rate) }}
                  </td>
                  <td>{{ fmtMs(r.avg_latency_ms) }}</td>
                  <td :style="{ color: qualityColor(r.avg_quality), fontWeight: 600 }">
                    {{ fmtPct(r.avg_quality) }}
                  </td>
                  <td>{{ fmtUsd(r.avg_cost_usd) }}</td>
                </tr>
              </tbody>
            </table>
          </template>
        </ResponsiveDataView>
        <p v-if="!isCompact && !resp.breakdown.length" class="empty">{{ t('qualityCorrelations.breakdown.empty') }}</p>
      </section>

      <section class="card insights-card">
        <h2>{{ t('qualityCorrelations.insights.title') }}</h2>
        <p class="hint">{{ t('qualityCorrelations.insights.hint') }}</p>

        <ol v-if="resp.insights.length > 0" class="insights-list">
          <li v-for="(ins, i) in resp.insights" :key="ins.predictor" class="insight-item">
            <div class="insight-rank">#{{ i + 1 }}</div>
            <div class="insight-content">
              <div class="insight-header">
                <span class="insight-predictor">{{ ins.predictor }}</span>
                <span class="insight-correlation"
                      :style="correlationBadgeStyle(ins.correlation)">
                  r = {{ ins.correlation.toFixed(3) }}
                </span>
              </div>
              <div class="insight-interpretation">{{ ins.interpretation }}</div>
              <div class="insight-meta">
                {{ t('qualityCorrelations.insights.buckets', { n: ins.buckets }) }}
                · {{ t('qualityCorrelations.insights.samples', { n: ins.samples }) }}
              </div>
            </div>
          </li>
        </ol>
        <p v-else class="empty">
          <span v-if="totalSamples < 30">{{ t('qualityCorrelations.insights.emptyInsufficient') }}</span>
          <span v-else>{{ t('qualityCorrelations.insights.emptyUnexpected') }}</span>
        </p>
      </section>
    </template>
  </div>
</template>

<style scoped>
.qc-view {
  padding: 24px;
  color: var(--text);
}
h1 { margin: 0 0 8px; font-size: 24px; }
h2 {
  margin: 0 0 12px;
  font-size: 20px;
  border-bottom: 1px solid var(--border);
  padding-bottom: 8px;
}
.subtitle { margin: 0 0 24px; color: var(--muted); font-size: 14px; }
.card {
  background: var(--card-bg);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 16px;
  margin-bottom: 16px;
}
.filter-card { padding: 16px 16px; }
.filter-bar {
  display: flex;
  gap: 16px;
  align-items: center;
  flex-wrap: wrap;
}
.filter-bar label {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 13px;
  color: var(--muted);
}
.filter-bar select {
  /* width:auto 覆盖全局 select width:100%，避免筛选下拉占满整行 */
  width: auto;
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--bg);
  color: inherit;
  border-radius: 4px;
  font-size: 13px;
  min-width: 140px;
}
.filter-bar button {
  padding: 4px 12px;
  background: var(--accent);
  color: var(--on-primary);
  border: none;
  border-radius: 4px;
  cursor: pointer;
  font-size: 13px;
}
.filter-bar button:disabled { opacity: 0.5; cursor: not-allowed; }
.error { color: var(--danger); font-size: 13px; margin-top: 8px; }
.meta {
  display: flex;
  gap: 16px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--muted);
  margin: 0 0 16px;
}
.meta .warn { color: var(--warning); }
.empty { color: var(--muted); font-size: 13px; font-style: italic; }
.hint { color: var(--muted); font-size: 13px; margin: 0 0 12px; }
.qc-table { width: 100%; border-collapse: collapse; font-size: 13px; }
.qc-table th {
  text-align: left;
  padding: 8px 8px;
  background: var(--bg);
  border-bottom: 1px solid var(--bg);
  color: var(--muted);
  font-weight: 500;
}
.qc-table td { padding: 8px 8px; border-bottom: 1px solid var(--bg); }
.tag {
  font-family: 'SF Mono', Menlo, monospace;
  font-size: 11px;
  padding: 2px 8px;
  background: var(--kx-text);
  color: var(--accent-h);
  border-radius: 3px;
}
.insights-list { list-style: none; padding: 0; margin: 0; }
.insight-item {
  display: grid;
  grid-template-columns: 48px 1fr;
  gap: 12px;
  align-items: center;
  padding: 12px 0;
  border-bottom: 1px solid var(--bg);
}
.insight-item:last-child { border-bottom: none; }
.insight-rank {
  font-size: 20px;
  font-weight: 700;
  color: var(--accent-h);
  text-align: center;
  font-family: 'SF Mono', Menlo, monospace;
}
.insight-header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 4px;
}
.insight-predictor {
  font-family: 'SF Mono', Menlo, monospace;
  font-size: 14px;
  color: var(--border);
  font-weight: 600;
}
.insight-correlation {
  padding: 3px 8px;
  border-radius: 4px;
  /* 2026-12-21 配色审计 C-02：文字色改由 correlationBadgeStyle() 按色板逐色给
     （深墨 / 白字），写死的 on-primary 在亮黄底上只有 1.92:1。 */
  font-size: 12px;
  font-weight: 600;
  font-family: 'SF Mono', Menlo, monospace;
}
.insight-interpretation { font-size: 13px; color: var(--border); margin-bottom: 2px; }
.insight-meta { font-size: 11px; color: var(--muted); }
</style>
