<script setup lang="ts">
// RequestOverviewPanel — request detail overview cells.
//
// 数据来源策略（2026-08-28）：
//   - 主要来源：props.log（/api/logs/:id，request_logs 表全字段）。
//   - 兜底来源：props.unified?.meta（/api/admin/request-detail/:id，仅含 8 个
//     核心字段：request_id/tenant_id/gw_session_id/gw_task_id/client_model/
//     request_status/success/latency_ms）。
//   - 兜底场景：/api/logs/:id 返回 500/超时/被拒时（admin 端点也可能在
//     tenant_admin 鉴权下 403），抽屉只拿到 unified 也能展示关键信息。
//     只读字段（latency_ms/client_model 等）使用 ?? 短路 fallback；嵌套
//     结构（compression_meta 等）则保持 log-only，不污染类型。
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { RequestLogDetail } from '../../api/logs'
import type { UnifiedRequestDetail } from '../../api/requestDetail'
import { getRequestTrace, type RequestTrace } from '../../api/trace'
import {
  extractAssistantReply,
  extractLastUserPrompt,
} from './messageHelpers'
import RequestApiKeyPanel from './RequestApiKeyPanel.vue'
import RequestRateLimitPanel from './RequestRateLimitPanel.vue'
import RequestDiagnosisPanel from './RequestDiagnosisPanel.vue'
import { buildRequestDiagnosis } from './requestDiagnosis'
import { statusToneClass } from './statusTone'
import { useFormat } from '../../i18n/useFormat'

const { t } = useI18n()
const { fmtDateTimeWithSeconds } = useFormat()

const props = defineProps<{
  log: RequestLogDetail | null
  unified: UnifiedRequestDetail | null
  requestBody?: unknown
  responseBody?: unknown
  sessionSnap?: Record<string, unknown> | null
}>()

const emit = defineEmits<{
  (e: 'goto', section: 'chat' | 'waterfall' | 'attempts' | 'flow'): void
}>()

const qaExpanded = ref(false)

// ── 失败诊断说明的链路证据（2026-12-17）────────────────────────────────
// 概览页默认只拿请求账本；只有「非限流族失败」需要通用诊断卡时才拉一次
// 链路（getRequestTrace），用于补全失败阶段、上游 HTTP 状态与错误摘要。
// 成功/在途/限流族请求不拉（限流卡的链路证据在「流程 Trace」页签）。
const diagnosisTrace = ref<RequestTrace | null>(null)
const diagnosisTraceLoading = ref(false)
let diagnosisTraceSeq = 0
const diagnosisKey = computed(() =>
  [
    props.log?.request_id ?? '',
    props.log?.request_status ?? '',
    props.log?.error_kind ?? '',
    props.log?.failure_detail_code ?? '',
  ].join('|'),
)
watch(
  diagnosisKey,
  async () => {
    const seq = ++diagnosisTraceSeq
    diagnosisTrace.value = null
    const log = props.log
    if (!log?.request_id) {
      diagnosisTraceLoading.value = false
      return
    }
    // 先用账本判定是否属于「非限流族失败」——不是就不花这次链路请求。
    if (!buildRequestDiagnosis(log, null)) {
      diagnosisTraceLoading.value = false
      return
    }
    diagnosisTraceLoading.value = true
    try {
      const tr = await getRequestTrace(log.request_id)
      if (seq === diagnosisTraceSeq) diagnosisTrace.value = tr
    } catch {
      if (seq === diagnosisTraceSeq) diagnosisTrace.value = null
    } finally {
      if (seq === diagnosisTraceSeq) diagnosisTraceLoading.value = false
    }
  },
  { immediate: true },
)

const sourceLabel = computed(() => {
  const s = props.unified?.source
  if (!s) return '—'
  const map: Record<string, string> = {
    memory: t('requestDetail.overview.source.memory'),
    file: t('requestDetail.overview.source.file'),
    // ★ R182 轮修正：★ 原来这两个分支直接渲染**裸表名**（"request_logs" /
    //   "session_turns"）⇒ ★ 与旁边两个已本地化的兄弟标签并列时，
    //   ★ 【退役表的旧名 + 内部表名】就那样上屏 ⇒ ★ 现在走 i18n。
    request_logs: t('requestDetail.overview.source.requestLogs'),
    session_turns: t('requestDetail.overview.source.sessionTurns'),
    // ★ R182 轮补齐：★ 后端还有第 5 个取值 `live_stream`
    //   （domains/requestdetail/types.go:14，locator.go:146 产出）
    //   ⇒ ★ 旧联合漏了它 ⇒ ★ 它落进兜底分支 ⇒ ★ 裸串上屏。
    live_stream: t('requestDetail.overview.source.liveStream'),
  }
  // ★ 兜底**不许把未知值当文案上屏**：★ 未知 source 一律显示「—」
  //   （★ 宁可空着，也不要把一个内部标识符摆到用户面前）。
  return map[s] ?? '—'
})

const persistenceLabel = computed(() =>
  props.unified?.persistence === 'in_flight'
    ? t('requestDetail.overview.inFlight')
    : t('requestDetail.overview.persisted'),
)

const log = computed(() => props.log)
const um = computed(() => props.unified?.meta)

/**
 * 请求发起时间（request_logs.ts），精确到秒。unified.meta 不携带时间字段，
 * 故以 log.ts 为准。
 */
const requestTime = computed(() => fmtDateTimeWithSeconds(props.log?.ts))

function fmt(v: unknown): string {
  if (v == null || v === '') return '—'
  return String(v)
}

const userPrompt = computed(() => {
  const fromBody = extractLastUserPrompt(props.requestBody)
  if (fromBody) return fromBody
  return String(props.log?.request_preview || '').trim()
})

const assistantReply = computed(() => {
  const fromBody = extractAssistantReply(props.responseBody)
  if (fromBody) return fromBody
  return String(props.log?.response_preview || '').trim()
})

const snapTitle = computed(() => {
  const t = props.sessionSnap?.title
  return typeof t === 'string' ? t : ''
})

const sessionTitle = computed(
  () => snapTitle.value || String(props.log?.session_title || '').trim() || '',
)

const requestStatus = computed(
  () => props.log?.request_status ?? um.value?.request_status ?? '',
)

const hasFailure = computed(() => {
  const stage = props.log?.failure_stage
  const code = props.log?.failure_detail_code || props.log?.error_kind
  return Boolean(stage || code)
})

/** sessionmeta.Result from snapshot.session_analysis.payload (when analysed). */
const analysisPayload = computed(() => {
  const sa = props.sessionSnap?.session_analysis
  if (!sa || typeof sa !== 'object') return null
  const payload = (sa as Record<string, unknown>).payload
  if (!payload || typeof payload !== 'object') return null
  return payload as Record<string, unknown>
})

const analysisStatus = computed(() => {
  const sa = props.sessionSnap?.session_analysis
  if (!sa || typeof sa !== 'object') return ''
  return String((sa as Record<string, unknown>).status || '')
})

const metaAgent = computed(() => {
  const a = analysisPayload.value?.agent
  if (!a || typeof a !== 'object') return ''
  const o = a as Record<string, unknown>
  return [o.name, o.type].filter(Boolean).map(String).join(' · ')
})

const metaExpert = computed(() => {
  const e = analysisPayload.value?.expert
  if (!e || typeof e !== 'object') return ''
  const t = String((e as Record<string, unknown>).type || '')
  return t && t !== 'unknown' ? t : ''
})

const metaClient = computed(() => {
  const c = analysisPayload.value?.client
  if (!c || typeof c !== 'object') return ''
  const o = c as Record<string, unknown>
  return [o.type, o.protocol].filter(Boolean).map(String).join(' · ')
})

const metaWorkTypes = computed(() => {
  const wt = analysisPayload.value?.work_types
  if (!Array.isArray(wt)) return ''
  return wt
    .map((x) => (x && typeof x === 'object' ? String((x as Record<string, unknown>).value || '') : ''))
    .filter((v) => v && v !== 'unknown')
    .join(', ')
})

const metaProject = computed(() => {
  const p = analysisPayload.value?.project
  if (!p || typeof p !== 'object') return ''
  const o = p as Record<string, unknown>
  return [o.label, o.ref].filter(Boolean).map(String).join(' / ')
})

const securityChips = computed(() => {
  const meta = props.log?.compression_meta
  if (!meta || typeof meta !== 'object') return [] as string[]
  const m = meta as Record<string, unknown>
  const chips: string[] = []
  if (m.pii_strip === true || m.pii_strip === 'true') chips.push(t('requestDetail.overview.chips.piiScrubbed'))
  if (m.pii_strip_turn === true || m.pii_strip_turn === 'true') chips.push(t('requestDetail.overview.chips.thisTurnPii'))
  if (m.sen_det === true || m.sen_det === 'true') chips.push(t('requestDetail.overview.chips.sensitivity'))
  if (m.audit_score != null && m.audit_score !== '') chips.push(t('requestDetail.overview.chips.auditScore', { score: m.audit_score }))
  return chips
})

function clip(text: string, max = 480): string {
  if (!text) return '—'
  if (qaExpanded.value || text.length <= max) return text
  return `${text.slice(0, max)}…`
}
</script>

<template>
  <div class="overview">
    <!-- ★ 2026-12-17：非限流族失败的通用「请求诊断」说明（结论/证据/检查点/建议）。
         限流族由下方 RequestRateLimitPanel 负责（本组件自身判定为 null 时不渲染）。 -->
    <RequestDiagnosisPanel
      :log="log"
      :trace="diagnosisTrace"
      :trace-loading="diagnosisTraceLoading"
      context="overview"
      @goto="emit('goto', $event)"
    />
    <!-- ★ 2026-12-16：本次请求用的 API Key（身份 + 限额配置 + 设置页快捷入口）。
         概览页此前只有一行纯文本「应用 / Key」，看到限流报错时无法从这一页
         跳到该 Key 的设置页调限额。 -->
    <RequestApiKeyPanel
      :api-key-id="log?.api_key_id ?? null"
      :api-key-prefix="log?.api_key_prefix ?? null"
      :application-code="log?.application_code ?? null"
      :owner-user="log?.api_key_owner_user ?? null"
    />
    <!-- ★ 命中 API Key 限流闸时：显示该 Key 的限流情况 + 分析 + 快捷处置。 -->
    <RequestRateLimitPanel
      :api-key-id="log?.api_key_id ?? null"
      :request-status="log?.request_status ?? null"
      :error-kind="log?.error_kind ?? null"
      :failure-detail-code="log?.failure_detail_code ?? null"
    />
    <section class="qa-card" data-testid="overview-turn-qa">
      <div class="qa-head">
        <strong>{{ t('requestDetail.overview.thisTurn') }}</strong>
        <button type="button" class="btn btn-sm" @click="emit('goto', 'chat')">{{ t('requestDetail.overview.viewFullConversation') }}</button>
      </div>
      <div class="qa-block qa-block--user">
        <span class="lbl">{{ t('requestDetail.overview.userLabel') }}</span>
        <pre class="qa-pre">{{ clip(userPrompt) }}</pre>
      </div>
      <div class="qa-block qa-block--assistant">
        <span class="lbl">{{ t('requestDetail.overview.assistantLabel') }}</span>
        <pre class="qa-pre">{{ clip(assistantReply) }}</pre>
      </div>
      <button
        v-if="(userPrompt.length > 480 || assistantReply.length > 480) && !qaExpanded"
        type="button"
        class="btn btn-sm linkish"
        @click="qaExpanded = true"
      >{{ t('requestDetail.overview.expand') }}</button>
    </section>

    <div class="grid">
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.requestId') }}</span><code>{{ fmt(log?.request_id || um?.request_id) }}</code></div>
      <!-- 请求时间：request_logs.ts，基础信息必备字段。精确到秒，方便与日志对照。 -->
      <div class="cell cell--emphasis" data-testid="overview-request-time">
        <span class="lbl">{{ t('requestDetail.overview.labels.requestTime') }}</span>
        <span class="value-lg">{{ requestTime || '—' }}</span>
      </div>
      <div class="cell" :class="statusToneClass(requestStatus, 'cell')">
        <span class="lbl">{{ t('requestDetail.overview.labels.status') }}</span>
        <span class="pill" :class="statusToneClass(requestStatus, 'pill')">{{ fmt(requestStatus) }}</span>
      </div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.latency') }}</span><span>{{ fmt(log?.latency_ms ?? um?.latency_ms) }}ms</span></div>
      <!-- tenant_id: /api/logs/:id 不返回该字段（RequestLogDetail 类型无 tenant_id），
           仅在 unified meta 中存在（admin/request-detail 端点从 admin session 注入）。
           直接读 um.tenant_id 即可。 -->
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.tenant') }}</span><code>{{ fmt(um?.tenant_id) }}</code></div>
      <!-- success: 两个端点都有；用 ?? 让 log?.success 为 null 时仍能回退到 um。 -->
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.success') }}</span><span>{{ fmt(log?.success ?? um?.success) }}</span></div>
      <!-- 模型字段放大展示，便于在概览中快速识别。 -->
      <div class="cell cell--emphasis" data-testid="overview-client-model">
        <span class="lbl">{{ t('requestDetail.overview.labels.clientModel') }}</span>
        <span class="value-lg">{{ fmt(log?.client_model ?? um?.client_model) }}</span>
      </div>
      <div class="cell cell--emphasis" data-testid="overview-canonical-model">
        <span class="lbl">{{ t('requestDetail.overview.labels.canonicalModel') }}</span>
        <span class="value-lg">{{ fmt(log?.outbound_model || log?.canonical_model) }}</span>
      </div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.provider') }}</span><span>{{ fmt(log?.provider_name || log?.provider_code) }}</span></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.credential') }}</span><span>{{ fmt(log?.credential_label || log?.credential_id) }}</span></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.session') }}</span><code>{{ fmt(log?.gw_session_id ?? um?.gw_session_id) }}</code></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.sessionTitle') }}</span><span>{{ sessionTitle || '—' }}</span></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.taskId') }}</span><code>{{ fmt(log?.gw_task_id ?? um?.gw_task_id) }}</code></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.endUser') }}</span><code>{{ fmt(log?.end_user_id) }}</code></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.token') }}</span><span>{{ fmt(log?.prompt_tokens) }} / {{ fmt(log?.completion_tokens) }}（{{ t('requestDetail.overview.labels.total') }} {{ fmt(log?.total_tokens) }}）</span></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.cache') }}</span><span>{{ fmt(log?.cache_read_tokens) }} / {{ fmt(log?.cache_write_tokens) }}</span></div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.costCredits') }}</span><span>{{ fmt(log?.cost_usd) }} / {{ fmt(log?.credits_charged) }}</span></div>
      <div v-if="securityChips.length" class="cell span2" data-testid="overview-security-chips">
        <span class="lbl">{{ t('requestDetail.overview.labels.security') }}</span>
        <span class="chip-row">
          <span v-for="c in securityChips" :key="c" class="sec-chip">{{ c }}</span>
        </span>
      </div>
      <div class="cell"><span class="lbl">{{ t('requestDetail.overview.labels.finishReason') }}</span><span>{{ fmt(log?.upstream_finish_reason) }}</span></div>
      <div class="cell" :class="{ 'cell--err': hasFailure }">
        <span class="lbl">failure</span>
        <span>{{ fmt(log?.failure_stage) }} · {{ fmt(log?.failure_detail_code || log?.error_kind) }}</span>
      </div>
      <div class="cell"><span class="lbl">压缩</span><span>{{ fmt(log?.compression_strategy) }} · {{ fmt(log?.compression_reason) }}</span></div>
      <div class="cell"><span class="lbl">parent_request</span><code>{{ fmt(log?.parent_request_id) }}</code></div>
      <div class="cell"><span class="lbl">Agent</span><span>{{ fmt(log?.agent_name) }} · {{ fmt(log?.agent_type) }}</span></div>
      <div v-if="metaAgent || metaExpert || metaClient || metaWorkTypes || metaProject || analysisStatus" class="cell cell--meta" data-testid="overview-sessionmeta">
        <span class="lbl">会话分析{{ analysisStatus ? ` (${analysisStatus})` : '' }}</span>
        <span v-if="metaAgent">智能体 {{ metaAgent }}</span>
        <span v-if="metaExpert">专家 {{ metaExpert }}</span>
        <span v-if="metaClient">客户端 {{ metaClient }}</span>
        <span v-if="metaWorkTypes">工作类型 {{ metaWorkTypes }}</span>
        <span v-if="metaProject">项目 {{ metaProject }}</span>
        <span v-if="!metaAgent && !metaExpert && !metaClient && !metaWorkTypes && !metaProject">—</span>
      </div>
      <div class="cell"><span class="lbl">快照模型/供应商</span><span>{{ fmt(sessionSnap?.last_model) }} · {{ fmt(sessionSnap?.last_provider) }}</span></div>
      <div class="cell"><span class="lbl">Stream</span><span>首包 {{ fmt(log?.stream_first_chunk_ms) }}ms · chunks {{ fmt(log?.stream_chunk_count) }}</span></div>
      <div
        class="cell"
        :class="log?.affinity_hit == null ? '' : statusToneClass(log.affinity_hit ? 'hit' : 'miss', 'cell')"
      >
        <span class="lbl">亲和</span>
        <span>{{ log?.affinity_hit == null ? '—' : (log.affinity_hit ? 'hit' : 'miss') }}</span>
      </div>
      <div class="cell"><span class="lbl">应用 / Key</span><span>{{ fmt(log?.application_code) }} · {{ fmt(log?.api_key_prefix) }}</span></div>
      <div class="cell"><span class="lbl">附件</span><span>{{ fmt(log?.attachment_count ?? 0) }}</span></div>
      <div class="cell"><span class="lbl">数据源</span><span>{{ sourceLabel }} · {{ persistenceLabel }}</span></div>
      <div class="cell"><span class="lbl">轮次</span><span>{{ fmt(unified?.meta.turn_number) }}</span></div>
    </div>
    <p class="flow-links">
      <button type="button" class="btn btn-sm" @click="emit('goto', 'waterfall')">调度瀑布</button>
      <button type="button" class="btn btn-sm" @click="emit('goto', 'attempts')">路由与重试</button>
      <button type="button" class="btn btn-sm" @click="emit('goto', 'flow')">流程 Trace</button>
    </p>
    <p v-if="unified?.warning" class="warn">{{ unified.warning }}</p>
  </div>
</template>

<style scoped>
.qa-card {
  margin-bottom: 12px; padding: 12px; border: 1px solid var(--border);
  border-radius: 8px; background: var(--bg-subtle, var(--surface-secondary));
}
.qa-head {
  display: flex; align-items: center; justify-content: space-between;
  gap: 8px; margin-bottom: 8px;
}
/* 引用块：整块 1px 描边（user / assistant 两态由 .qa-block--* 改描边色）。
   原来左沿是 3px 粗边，且被 .qa-block--user / --assistant 染了色 ——
   那是 craft-floor 硬禁的「卡片单边色条」。 */
.qa-block { margin-bottom: 8px; padding: 8px; border-radius: 6px; border: 1px solid var(--border); }
.qa-block--user { border-color: var(--kx-primary); background: color-mix(in srgb, var(--kx-primary) 8%, transparent); }
.qa-block--assistant { border-color: var(--kx-success); background: color-mix(in srgb, var(--kx-success) 8%, transparent); }
.qa-pre {
  margin: 4px 0 0; white-space: pre-wrap; word-break: break-word;
  font-size: 12px; line-height: 1.45; max-height: 220px; overflow: auto;
}
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 8px 12px;
}
.cell {
  display: flex; flex-direction: column; gap: 2px;
  font-size: 12px; padding: 8px; border: 1px solid var(--border); border-radius: 6px;
}
.cell--ok { border-color: color-mix(in srgb, var(--kx-success) 45%, var(--border)); }
.cell--err { border-color: color-mix(in srgb, var(--kx-error) 55%, var(--border)); background: color-mix(in srgb, var(--kx-error) 6%, transparent); }
.cell--warn { border-color: color-mix(in srgb, var(--kx-warning) 50%, var(--border)); }
.cell--info { border-color: color-mix(in srgb, var(--kx-primary) 45%, var(--border)); }
.cell--meta { gap: 4px; }
.cell--meta > span:not(.lbl) { display: block; line-height: 1.35; }
.cell--emphasis .value-lg {
  font-size: 14px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.01em;
}
/* .pill / .pill--* 全部从全局 styles/pill-chip.css 继承（P1-8）。 */
.lbl { color: var(--muted); font-size: 11px; }
code { font-size: 11px; word-break: break-all; }
.flow-links { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 12px; }
.warn { color: var(--warning); font-size: 12px; margin-top: 8px; }
.linkish { margin-top: 4px; }
.chip-row { display:flex; flex-wrap:wrap; gap:4px; }
.sec-chip {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid var(--kx-border, var(--border));
  background: color-mix(in srgb, var(--kx-warning) 12%, transparent);
  color: var(--kx-text);
}
</style>
