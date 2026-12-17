<script setup lang="ts">
// RequestDiagnosisPanel — 请求失败诊断说明（非限流族失败）。
//
// 触发与判定全部在 requestDiagnosis.ts（纯函数，可单测）：
//   · 请求为失败态且**不属于限流族**（限流族由 RequestRateLimitPanel 负责）
//   · 输出结构化结论（类别/失败阶段/证据）＋检查点＋下一步建议
//
// 数据来源：请求账本（props.log）＋ 链路（props.trace，可选）。
// 链路未加载时如实提示「证据仅来自请求账本」，不编造链路事实。
//
// 文案全部走 i18n（requestDetail.diagnosis.*，8 语种）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { RequestLogDetail } from '../../api/logs'
import type { RequestTrace } from '../../api/trace'
import {
  buildRequestDiagnosis,
  type DiagnosisCategory,
  type DiagnosisFactKey,
  type RequestDiagnosis,
} from './requestDiagnosis'

const props = defineProps<{
  log: RequestLogDetail | null
  trace?: RequestTrace | null
  /** 调用方正在拉取链路（此时不显示「本视图未加载链路」的提示，避免误报） */
  traceLoading?: boolean
  /** 所在页签（流程页签里不再重复给「查看流程 Trace」按钮）。 */
  context?: 'overview' | 'flow'
}>()

const emit = defineEmits<{
  (e: 'goto', section: 'attempts' | 'flow'): void
}>()

const { t } = useI18n()
const router = useRouter()

const diagnosis = computed<RequestDiagnosis | null>(() =>
  buildRequestDiagnosis(props.log, props.trace ?? null),
)
const keyId = computed<number | null>(() => props.log?.api_key_id ?? null)

function stageLabel(stage: string): string {
  if (!stage) return '—'
  const key = `trace.stage.${stage}`
  const translated = t(key)
  return translated === key ? stage : translated
}

function categoryLabel(c: DiagnosisCategory): string {
  switch (c) {
    case 'upstream':
      return t('requestDetail.diagnosis.category.upstream')
    case 'upstreamCredential':
      return t('requestDetail.diagnosis.category.upstreamCredential')
    case 'routing':
      return t('requestDetail.diagnosis.category.routing')
    case 'budget':
      return t('requestDetail.diagnosis.category.budget')
    case 'auth':
      return t('requestDetail.diagnosis.category.auth')
    case 'requestInvalid':
      return t('requestDetail.diagnosis.category.requestInvalid')
    case 'contextLimit':
      return t('requestDetail.diagnosis.category.contextLimit')
    case 'policy':
      return t('requestDetail.diagnosis.category.policy')
    case 'session':
      return t('requestDetail.diagnosis.category.session')
    case 'clientCancel':
      return t('requestDetail.diagnosis.category.clientCancel')
    case 'gateway':
      return t('requestDetail.diagnosis.category.gateway')
    default:
      return t('requestDetail.diagnosis.category.unknown')
  }
}

const summaryText = computed(() => {
  const d = diagnosis.value
  if (!d) return ''
  const params = { stage: stageLabel(d.stage), code: d.code }
  switch (d.category) {
    case 'upstream':
      return t('requestDetail.diagnosis.detail.upstream.summary', params)
    case 'upstreamCredential':
      return t('requestDetail.diagnosis.detail.upstreamCredential.summary', params)
    case 'routing':
      return t('requestDetail.diagnosis.detail.routing.summary', params)
    case 'budget':
      return t('requestDetail.diagnosis.detail.budget.summary', params)
    case 'auth':
      return t('requestDetail.diagnosis.detail.auth.summary', params)
    case 'requestInvalid':
      return t('requestDetail.diagnosis.detail.requestInvalid.summary', params)
    case 'contextLimit':
      return t('requestDetail.diagnosis.detail.contextLimit.summary', params)
    case 'policy':
      return t('requestDetail.diagnosis.detail.policy.summary', params)
    case 'session':
      return t('requestDetail.diagnosis.detail.session.summary', params)
    case 'clientCancel':
      return t('requestDetail.diagnosis.detail.clientCancel.summary', params)
    case 'gateway':
      return t('requestDetail.diagnosis.detail.gateway.summary', params)
    default:
      return t('requestDetail.diagnosis.detail.unknown.summary', params)
  }
})

const check1Text = computed(() => {
  const d = diagnosis.value
  if (!d) return ''
  switch (d.category) {
    case 'upstream':
      return t('requestDetail.diagnosis.detail.upstream.check1')
    case 'upstreamCredential':
      return t('requestDetail.diagnosis.detail.upstreamCredential.check1')
    case 'routing':
      return t('requestDetail.diagnosis.detail.routing.check1')
    case 'budget':
      return t('requestDetail.diagnosis.detail.budget.check1')
    case 'auth':
      return t('requestDetail.diagnosis.detail.auth.check1')
    case 'requestInvalid':
      return t('requestDetail.diagnosis.detail.requestInvalid.check1')
    case 'contextLimit':
      return t('requestDetail.diagnosis.detail.contextLimit.check1')
    case 'policy':
      return t('requestDetail.diagnosis.detail.policy.check1')
    case 'session':
      return t('requestDetail.diagnosis.detail.session.check1')
    case 'clientCancel':
      return t('requestDetail.diagnosis.detail.clientCancel.check1')
    case 'gateway':
      return t('requestDetail.diagnosis.detail.gateway.check1')
    default:
      return t('requestDetail.diagnosis.detail.unknown.check1')
  }
})

const check2Text = computed(() => {
  const d = diagnosis.value
  if (!d) return ''
  switch (d.category) {
    case 'upstream':
      return t('requestDetail.diagnosis.detail.upstream.check2')
    case 'upstreamCredential':
      return t('requestDetail.diagnosis.detail.upstreamCredential.check2')
    case 'routing':
      return t('requestDetail.diagnosis.detail.routing.check2')
    case 'budget':
      return t('requestDetail.diagnosis.detail.budget.check2')
    case 'auth':
      return t('requestDetail.diagnosis.detail.auth.check2')
    case 'requestInvalid':
      return t('requestDetail.diagnosis.detail.requestInvalid.check2')
    case 'contextLimit':
      return t('requestDetail.diagnosis.detail.contextLimit.check2')
    case 'policy':
      return t('requestDetail.diagnosis.detail.policy.check2')
    case 'session':
      return t('requestDetail.diagnosis.detail.session.check2')
    case 'clientCancel':
      return t('requestDetail.diagnosis.detail.clientCancel.check2')
    case 'gateway':
      return t('requestDetail.diagnosis.detail.gateway.check2')
    default:
      return t('requestDetail.diagnosis.detail.unknown.check2')
  }
})

const adviceText = computed(() => {
  const d = diagnosis.value
  if (!d) return ''
  switch (d.category) {
    case 'upstream':
      return t('requestDetail.diagnosis.detail.upstream.advice')
    case 'upstreamCredential':
      return t('requestDetail.diagnosis.detail.upstreamCredential.advice')
    case 'routing':
      return t('requestDetail.diagnosis.detail.routing.advice')
    case 'budget':
      return t('requestDetail.diagnosis.detail.budget.advice')
    case 'auth':
      return t('requestDetail.diagnosis.detail.auth.advice')
    case 'requestInvalid':
      return t('requestDetail.diagnosis.detail.requestInvalid.advice')
    case 'contextLimit':
      return t('requestDetail.diagnosis.detail.contextLimit.advice')
    case 'policy':
      return t('requestDetail.diagnosis.detail.policy.advice')
    case 'session':
      return t('requestDetail.diagnosis.detail.session.advice')
    case 'clientCancel':
      return t('requestDetail.diagnosis.detail.clientCancel.advice')
    case 'gateway':
      return t('requestDetail.diagnosis.detail.gateway.advice')
    default:
      return t('requestDetail.diagnosis.detail.unknown.advice')
  }
})

function factLabel(key: DiagnosisFactKey): string {
  switch (key) {
    case 'errorKind':
      return t('requestDetail.diagnosis.facts.errorKind')
    case 'detailCode':
      return t('requestDetail.diagnosis.facts.detailCode')
    case 'failureStage':
      return t('requestDetail.diagnosis.facts.failureStage')
    case 'failedStage':
      return t('requestDetail.diagnosis.facts.failedStage')
    case 'httpStatus':
      return t('requestDetail.diagnosis.facts.httpStatus')
    case 'attempts':
      return t('requestDetail.diagnosis.facts.attempts')
    case 'attemptError':
      return t('requestDetail.diagnosis.facts.attemptError')
    default:
      return t('requestDetail.diagnosis.facts.traceError')
  }
}

function openSettings() {
  const id = keyId.value
  if (id == null) return
  void router.push(`/keys/${id}`)
}

function openKeyRequests() {
  const id = keyId.value
  if (id == null) return
  void router.push({ path: '/request-logs', query: { api_key_id: String(id) } })
}
</script>

<template>
  <section
    v-if="diagnosis"
    class="dx-card"
    data-testid="request-diagnosis-panel"
  >
    <div class="head">
      <span class="title">{{ t('requestDetail.diagnosis.title') }}</span>
      <span class="badge" data-testid="diagnosis-category">{{ categoryLabel(diagnosis.category) }}</span>
    </div>

    <p class="summary" data-testid="diagnosis-summary">{{ summaryText }}</p>

    <div class="facts" data-testid="diagnosis-facts">
      <span v-for="f in diagnosis.facts" :key="f.key" class="fact">
        <span class="lbl">{{ factLabel(f.key) }}</span>
        <code>{{ f.value }}</code>
      </span>
    </div>

    <p v-if="!diagnosis.traceLoaded && !traceLoading" class="muted small" data-testid="diagnosis-no-trace">
      {{ t('requestDetail.diagnosis.noTrace') }}
    </p>

    <div class="block">
      <span class="lbl">{{ t('requestDetail.diagnosis.checkpoints') }}</span>
      <ol class="checks" data-testid="diagnosis-checkpoints">
        <li>{{ check1Text }}</li>
        <li>{{ check2Text }}</li>
      </ol>
    </div>

    <p class="block">
      <span class="lbl">{{ t('requestDetail.diagnosis.advice') }}</span>
      <span data-testid="diagnosis-advice">{{ adviceText }}</span>
    </p>

    <div class="actions">
      <button
        v-if="keyId != null"
        type="button"
        class="btn btn-sm btn-primary"
        data-testid="diagnosis-open-settings"
        @click="openSettings"
      >{{ t('requestDetail.diagnosis.actions.settings') }}</button>
      <button
        v-if="keyId != null"
        type="button"
        class="btn btn-sm"
        data-testid="diagnosis-open-requests"
        @click="openKeyRequests"
      >{{ t('requestDetail.diagnosis.actions.requests') }}</button>
      <button
        type="button"
        class="btn btn-sm"
        data-testid="diagnosis-goto-attempts"
        @click="emit('goto', 'attempts')"
      >{{ t('requestDetail.diagnosis.actions.attempts') }}</button>
      <button
        v-if="context !== 'flow'"
        type="button"
        class="btn btn-sm"
        data-testid="diagnosis-goto-flow"
        @click="emit('goto', 'flow')"
      >{{ t('requestDetail.diagnosis.actions.flow') }}</button>
    </div>
  </section>
</template>

<style scoped>
.dx-card {
  margin-bottom: 12px; padding: 12px; border: 1px solid var(--border);
  border-radius: 8px; background: var(--bg-subtle, var(--surface-secondary));
}
.head { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.title { font-size: 13px; font-weight: 600; }
.badge {
  font-size: 11px; padding: 1px 8px; border-radius: 999px;
  border: 1px solid var(--kx-border, var(--border));
  background: color-mix(in srgb, var(--kx-error) 12%, transparent);
  color: var(--kx-text);
}
.summary { margin: 0 0 8px; font-size: 12px; line-height: 1.5; color: var(--text-secondary); }
.facts { display: flex; flex-wrap: wrap; gap: 6px 14px; margin-bottom: 8px; }
.fact { display: inline-flex; align-items: baseline; gap: 4px; font-size: 12px; }
.lbl { color: var(--muted); font-size: 11px; }
.fact code { font-size: 11px; word-break: break-all; }
.block { margin: 0 0 6px; font-size: 12px; line-height: 1.5; display: flex; flex-direction: column; gap: 2px; }
.checks { margin: 0; padding-left: 18px; line-height: 1.5; }
.muted { color: var(--muted); }
.small { font-size: 11px; }
.actions { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
</style>
