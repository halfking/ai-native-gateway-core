<script setup lang="ts">
// FlowTimingPanel — shows each trace stage with duration_ms (— when unknown).
import { computed, ref, watch } from 'vue'
import { surfaceError } from '../../i18n/errorSurface'
import { useI18n } from 'vue-i18n'
import { getRequestTrace, type RequestTrace, type TraceEvent } from '../../api/trace'
import { getRequestJourney, type RequestJourney } from '../../api/request-journeys'
import { fetchDispatchJournal, type DispatchJournalSnapshot } from '../../api/dispatchJournal'
import { fetchWaterfallByRequestId, type WaterfallRequest } from '../../api/dispatch'
import type { RequestLogDetail } from '../../api/logs'
import RequestProcessingFlowDiagram from './RequestProcessingFlowDiagram.vue'
import RequestRateLimitPanel from './RequestRateLimitPanel.vue'
import RequestDiagnosisPanel from './RequestDiagnosisPanel.vue'
import { formatTraceDetailValue } from './requestDiagnosis'

const props = defineProps<{
  requestId: string | null
  /**
   * ★ 2026-12-16：请求账本（用于限流分析卡片取 api_key_id / 明细码）。
   *   链路事件本身只有「闸类型」，「这个 Key 是谁」在账本里 ⇒ 两边合起来
   *   才能回答「哪个 Key 被限流了、它的限额是多少」。
   */
  log?: RequestLogDetail | null
}>()
const emit = defineEmits<{
  (e: 'goto', section: 'waterfall' | 'attempts'): void
}>()

const loading = ref(false)
const error = ref('')
const trace = ref<RequestTrace | null>(null)
const journey = ref<RequestJourney | null>(null)
const waterfall = ref<WaterfallRequest | null>(null)
const waterfallResultSource = ref('')
const journal = ref<DispatchJournalSnapshot | null>(null)
const journeyError = ref('')
const waterfallError = ref('')
const journalError = ref('')
// 事件详情展开状态（按 seq 记显式切换；未切换时 failed/timeout 默认展开）
const expandedOverride = ref<Record<number, boolean>>({})
let loadSequence = 0

const { t } = useI18n()

watch(
  () => props.requestId,
  async (id) => {
    trace.value = null
    journey.value = null
    waterfall.value = null
    waterfallResultSource.value = ''
    journal.value = null
    error.value = ''
    journeyError.value = ''
    waterfallError.value = ''
    journalError.value = ''
    expandedOverride.value = {}
    if (!id) return
    const sequence = ++loadSequence
    loading.value = true
    const results = await Promise.allSettled([
      getRequestTrace(id),
      getRequestJourney(id),
      fetchWaterfallByRequestId(id),
    ])
    if (sequence !== loadSequence) return
    const [traceResult, journeyResult, waterfallResult] = results
    if (traceResult.status === 'fulfilled') trace.value = traceResult.value
    else error.value = surfaceError(traceResult.reason)
    if (journeyResult.status === 'fulfilled') journey.value = journeyResult.value
    else journeyError.value = surfaceError(journeyResult.reason)
    if (waterfallResult.status === 'fulfilled') {
      waterfall.value = waterfallResult.value.request
      waterfallResultSource.value = waterfallResult.value.source || ''
    } else {
      waterfallError.value = surfaceError(waterfallResult.reason)
    }
    if (journeyResult.status === 'fulfilled' && journeyResult.value.tenant_id) {
      try {
        const nextJournal = await fetchDispatchJournal(journeyResult.value.tenant_id, id)
        if (sequence === loadSequence) journal.value = nextJournal
      } catch (e: unknown) {
        if (sequence === loadSequence) journalError.value = surfaceError(e)
      }
    }
    if (sequence !== loadSequence) return
    loading.value = false
  },
  { immediate: true },
)

const events = computed(() => trace.value?.events ?? [])

function durationLabel(e: TraceEvent): string {
  if (typeof e.duration_ms !== 'number' || !Number.isFinite(e.duration_ms)) return '—'
  return `${e.duration_ms}ms`
}

function statusClass(status: string): string {
  if (status === 'failed' || status === 'timeout') return 'bad'
  if (status === 'skipped') return 'muted'
  return 'ok'
}

/** 阶段名本地化：后端 stage 是稳定标识（trace.stage.<stage> 有 8 语种文案）。 */
function stageLabel(stage: string): string {
  if (!stage) return '—'
  const key = `trace.stage.${stage}`
  const translated = t(key)
  return translated === key ? stage : translated
}

function eventStage(e: TraceEvent): string {
  const stageId = (e.stage || '').trim()
  if (stageId) return stageLabel(stageId)
  // 后端 stage_name 是 i18n key 形态（trace.stage.xxx）——去掉前缀再查，
  // 查不到也回退到短名，不把内部 key 印到页面上。
  const stripped = (e.stage_name || '').trim().replace(/^trace\.stage\./, '')
  if (!stripped) return '—'
  const key = `trace.stage.${stripped}`
  const translated = t(key)
  return translated === key ? stripped : translated
}

function eventDetailEntries(e: TraceEvent): Array<[string, string]> {
  const d = e.details
  if (!d || typeof d !== 'object') return []
  return Object.entries(d).map(([k, v]) => [k, formatTraceDetailValue(v)])
}

function snapshotEntries(e: TraceEvent): Array<[string, string]> {
  const s = e.snapshot
  if (!s || typeof s !== 'object') return []
  const out: Array<[string, string]> = []
  for (const [k, v] of Object.entries(s)) {
    if (v == null || v === '') continue
    if (typeof v === 'object' && !Array.isArray(v) && Object.keys(v as object).length === 0) continue
    out.push([k, formatTraceDetailValue(v)])
  }
  return out
}

function hasEventDetails(e: TraceEvent): boolean {
  return Boolean(e.error) || eventDetailEntries(e).length > 0 || snapshotEntries(e).length > 0
}

function isExpanded(e: TraceEvent): boolean {
  const explicit = expandedOverride.value[e.seq]
  if (typeof explicit === 'boolean') return explicit
  // 失败的阶段默认展开，靠近诊断卡「失败阶段」直接看到现场。
  return e.status === 'failed' || e.status === 'timeout'
}

function toggleEvent(e: TraceEvent) {
  expandedOverride.value = { ...expandedOverride.value, [e.seq]: !isExpanded(e) }
}

function onDiagnosisGoto(section: 'attempts' | 'flow') {
  // 流程页签里只可能来自「查看路由与重试」；flow 自身不重复跳。
  if (section === 'attempts') emit('goto', 'attempts')
}
</script>

<template>
  <div class="flow-panel">
    <!-- ★ 2026-12-17：非限流族失败的通用诊断说明（结论/证据/检查点/建议）。
         链路未加载或加载中时由组件内部如实提示，不编造链路事实。 -->
    <RequestDiagnosisPanel
      :log="props.log ?? null"
      :trace="trace"
      :trace-loading="loading"
      context="flow"
      @goto="onDiagnosisGoto"
    />
    <div v-if="loading" class="text-muted">{{ t('requestDetail.flow.loading') }}</div>
    <div v-else-if="error && !journey && !waterfall" class="err" role="alert">{{ error }}</div>
    <template v-else-if="trace || journey || waterfall">
      <!-- ★ 2026-12-16：链路里出现被拒的 rate_limit_check 事件时，在流程
           页签顶部给出该 Key 的限流情况 + 分析 + 快捷跳转到 Key 设置页。 -->
      <RequestRateLimitPanel
        :api-key-id="props.log?.api_key_id ?? null"
        :trace="trace"
        :request-status="props.log?.request_status ?? null"
        :error-kind="props.log?.error_kind ?? null"
        :failure-detail-code="props.log?.failure_detail_code ?? null"
      />
      <div class="flow-summary">
        <template v-if="trace">
          <span>{{ t('requestDetail.flow.total') }} <strong>{{
            typeof trace.total_duration_ms === 'number' ? `${trace.total_duration_ms}ms` : '—'
          }}</strong></span>
          <span>{{ t('requestDetail.flow.status', { value: trace.final_status || t('requestDetail.flow.inProgress') }) }}</span>
          <span v-if="trace.failed_at_stage" class="bad">{{ t('requestDetail.flow.failedAt', { stage: stageLabel(trace.failed_at_stage) }) }}</span>
          <span class="muted">{{ t('requestDetail.flow.source', { src: trace.source }) }}</span>
        </template>
        <span v-if="journey?.observation_status === 'observation_degraded' || journeyError || waterfallError" class="degraded" role="status">
          {{ t('requestDetail.flow.observationDegraded') }}
        </span>
        <span v-if="journal" class="muted" data-testid="journal-summary">
          Journal {{ journal.entries.length }} decisions<span v-if="journal.truncated"> ({{ journal.truncated_count }} truncated)</span>
        </span>
        <span v-if="journalError" class="degraded" role="status" data-testid="journal-degraded">
          Journal unavailable
        </span>
        <span v-if="journal?.entries?.length" class="journal-actions" aria-label="Journal decisions">
          <span v-for="entry in journal.entries.slice(-4)" :key="entry.seq" class="journal-chip">
            #{{ entry.seq }} {{ entry.action }}<span v-if="entry.model"> · {{ entry.model }}</span>
          </span>
        </span>
        <button type="button" class="btn btn-sm link" @click="emit('goto', 'waterfall')">{{ t('requestDetail.flow.viewWaterfall') }}</button>

        <button type="button" class="btn btn-sm link" @click="emit('goto', 'attempts')">{{ t('requestDetail.flow.viewRoutingRetry') }}</button>
      </div>
      <RequestProcessingFlowDiagram
        :trace="trace"
        :journey="journey"
        :waterfall="waterfall"
        :waterfall-source="waterfallResultSource"
      />
      <ul class="flow-list">
        <li
          v-for="e in events"
          :key="e.seq"
          class="flow-item"
          :class="statusClass(e.status)"
        >
          <div class="flow-row">
            <span class="stage">{{ eventStage(e) }}</span>
            <span class="status">{{ e.status }}</span>
            <span class="dur">{{ durationLabel(e) }}</span>
            <span v-if="e.error" class="err-snip">{{ e.error }}</span>
            <span v-else></span>
            <button
              v-if="hasEventDetails(e)"
              type="button"
              class="btn btn-sm link flow-toggle"
              :aria-expanded="isExpanded(e)"
              data-testid="flow-event-toggle"
              @click="toggleEvent(e)"
            >{{ isExpanded(e) ? t('requestDetail.flow.hideDetails') : t('requestDetail.flow.showDetails') }}</button>
          </div>
          <div
            v-if="isExpanded(e) && hasEventDetails(e)"
            class="flow-detail"
            data-testid="flow-event-detail"
          >
            <dl v-if="eventDetailEntries(e).length" class="detail-kv">
              <template v-for="[k, v] in eventDetailEntries(e)" :key="k">
                <dt>{{ k }}</dt>
                <dd>{{ v }}</dd>
              </template>
            </dl>
            <p v-if="e.error" class="detail-err">
              <span class="lbl">{{ t('requestDetail.flow.error') }}</span>{{ e.error }}
            </p>
            <div v-if="snapshotEntries(e).length" class="snapshot-block">
              <span class="lbl">{{ t('requestDetail.flow.snapshot') }}</span>
              <dl class="detail-kv">
                <template v-for="[k, v] in snapshotEntries(e)" :key="k">
                  <dt>{{ k }}</dt>
                  <dd>{{ v }}</dd>
                </template>
              </dl>
            </div>
          </div>
        </li>
      </ul>
      <p v-if="!events.length" class="text-muted">{{ t('requestDetail.flow.empty') }}</p>
    </template>
    <div v-else class="text-muted">{{ t('requestDetail.flow.noData') }}</div>
  </div>
</template>

<style scoped>
.flow-summary {
  display: flex; flex-wrap: wrap; gap: 12px;
  font-size: 12px; margin-bottom: 8px; color: var(--text-secondary);
}
.journal-actions { display: inline-flex; flex-wrap: wrap; gap: 4px; }
.journal-chip { border: 1px solid var(--border); border-radius: 999px; padding: 1px 4px; font-size: 11px; color: var(--text-secondary); }
.degraded { color: var(--warning); }
.flow-list { list-style: none; margin: 0; padding: 0; }
.flow-item { border-bottom: 1px solid var(--border); }
.flow-row {
  display: grid;
  grid-template-columns: minmax(120px, 1.4fr) 72px 72px minmax(0, 1fr) auto;
  gap: 8px; align-items: baseline;
  padding: 4px 8px;
  font-size: 12px;
}
.flow-item.bad .stage, .flow-item.bad .dur { color: var(--danger); }
.flow-item.muted { opacity: 0.65; }
.flow-toggle { white-space: nowrap; }
.flow-detail {
  margin: 0 8px 8px; padding: 6px 8px; border-radius: 6px;
  background: var(--bg-subtle, var(--surface-secondary));
  font-size: 12px;
}
.detail-kv {
  display: grid; grid-template-columns: minmax(90px, max-content) minmax(0, 1fr);
  gap: 2px 10px; margin: 0;
}
.detail-kv dt { color: var(--muted); font-family: var(--mono, monospace); font-size: 11px; }
.detail-kv dd { margin: 0; word-break: break-word; }
.detail-err { margin: 6px 0 0; color: var(--danger); word-break: break-word; }
.lbl { color: var(--muted); font-size: 11px; margin-right: 6px; }
.snapshot-block { margin-top: 6px; display: flex; flex-direction: column; gap: 2px; }
.stage { font-weight: 600; }
.dur { font-variant-numeric: tabular-nums; text-align: right; font-weight: 600; }
.status { color: var(--muted); }
.err-snip { color: var(--danger); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.err { color: var(--danger); }
.muted, .text-muted { color: var(--muted); font-size: 12px; }
.link { margin-left: 4px; }
</style>
