<script setup lang="ts">
// RequestRateLimitPanel — 「命中 API Key 限流闸」时的分析与快捷处置卡。
//
// 触发条件（任一成立即显示）：
//   ① 链路里有**被拒**的 rate_limit_check 事件（status=failed 或 details.passed=false）
//   ② 请求账本 request_status='rate_limited'
//   ③ error_kind ∈ {rate_limit_exceeded, tpm_limit_exceeded, concurrent_limit_exceeded, key_throttled}
//   ④ failure_detail_code ∈ {gw_rpm_exceeded, gw_tpm_exceeded}
//   —— 判定口径集中在 apiKeyRateLimit.ts（概览页与流程 Trace 页签共用一份）。
//
// 卡片回答三个问题：
//   ① 命中的是**哪一道闸**（RPM 请求数闸 / TPM token 预算闸 / 排队准入闸 / 并发闸）
//   ② **这个 Key 当时的限流情况**（拒绝时刻的限额 / 剩余 / 窗口重置 + 该 Key 的限额配置）
//   ③ 接下来**怎么办**（分析 + 处置建议 + 一键跳到该 Key 的设置页）
//
// ★ 「未能判定具体闸」是一个**合法结论**，不是兜底偷懒：reason 字段是
//   2026-12-16 才补进 trace 事件的 ⇒ 早于该版本的链路行没有闸类型。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { RequestTrace } from '../../api/trace'
import { useApiKeyInfo } from '../../composables/useApiKeyInfo'
import {
  describeLimit,
  findBlockedRateLimitEvent,
  isRateLimited,
  readRateLimitSnapshot,
  resolveRateLimitGate,
  type LimitKind,
} from './apiKeyRateLimit'

const props = defineProps<{
  apiKeyId?: number | null
  trace?: RequestTrace | null
  requestStatus?: string | null
  errorKind?: string | null
  failureDetailCode?: string | null
}>()

const { t } = useI18n()
const router = useRouter()

const event = computed(() => findBlockedRateLimitEvent(props.trace))
const snapshot = computed(() => readRateLimitSnapshot(event.value))

/**
 * 生效的 Key ID：优先用调用方给的（请求账本口径），没有就回退到
 * **链路事件自带的 api_key_id**（2026-12-16 起写进 rate_limit_check 事件）。
 * ⇒ 抽屉里的「流程」页签没有账本对象时，仍能定位到是哪个 Key 被限流。
 */
const keyId = computed(() => props.apiKeyId ?? snapshot.value?.apiKeyId ?? null)
const { key } = useApiKeyInfo(keyId)

/**
 * 链路里是否有**被拒**的限流闸事件。
 *
 * ★ 这个区分决定首句能不能说「被该 Key 的限流闸拒绝」：
 *   · 有 ⇒ 确实是网关自己的闸拒的（trace.stage.rate_limit_check 被拒）；
 *   · 没有 ⇒ 只有账本口径（request_status='rate_limited' 等）⇒
 *     而 request_status 的投影口径里 **status_code=429 也会落成
 *     rate_limited**（db/request_logs_view_schema.go 的 824 迁移）
 *     ⇒ 可能命中的根本不是这个 Key 的闸（上游 429 / 并发闸 / 团队预算 /
 *     模态限流）⇒ 首句必须留余地，不能一口咬定。
 */
const hasBlockedTraceEvent = computed(() => event.value != null)

const triggered = computed(() =>
  isRateLimited({
    requestStatus: props.requestStatus,
    errorKind: props.errorKind,
    failureDetailCode: props.failureDetailCode,
    trace: props.trace,
  }),
)

const gate = computed(() =>
  resolveRateLimitGate({
    event: event.value,
    failureDetailCode: props.failureDetailCode,
    errorKind: props.errorKind,
  }),
)

const introText = computed(() =>
  hasBlockedTraceEvent.value
    ? t('requestDetail.rateLimit.intro')
    : t('requestDetail.rateLimit.introLedger'),
)

const gateLabel = computed(() => {
  switch (gate.value) {
    case 'rpm':
      return t('requestDetail.rateLimit.gates.rpm')
    case 'tpm':
      return t('requestDetail.rateLimit.gates.tpm')
    case 'queue':
      return t('requestDetail.rateLimit.gates.queue')
    case 'concurrent':
      return t('requestDetail.rateLimit.gates.concurrent')
    default:
      return t('requestDetail.rateLimit.gates.unknown')
  }
})

/** 拒绝时刻的限额（链路口径 = 当时生效的限额，可能是档位默认）。 */
const snapshotLimit = computed(() => {
  const v = snapshot.value?.limit
  return v == null ? '—' : String(v)
})
const snapshotRemaining = computed(() => {
  const v = snapshot.value?.remaining
  if (v == null) return '—'
  if (v < 0) return '—'
  return String(v)
})
const snapshotReset = computed(() => {
  const v = snapshot.value?.resetSec
  if (v == null || v <= 0) return '—'
  return t('requestDetail.rateLimit.seconds', { n: v })
})
const snapshotReason = computed(() => snapshot.value?.reason || '')

function limitText(kind: LimitKind): string {
  const raw = key.value
  if (!raw) return '—'
  const value =
    kind === 'rpm'
      ? raw.rate_limit_rpm
      : kind === 'tpm'
        ? raw.rate_limit_tpm
        : raw.rate_limit_concurrent
  const display = describeLimit(value ?? null, kind)
  switch (display.kind) {
    case 'value':
      // 数值本身是语言中立的 ⇒ 直接渲染数字，不为它单造一条「{n}」文案
      // （那种纯占位符文案在 8 个语种里逐字相同 ⇒ 会顶到「未翻译」棘轮）。
      return String(display.value)
    case 'unlimited':
      return t('requestDetail.apiKey.limit.unlimited')
    case 'tierDefault':
      return t('requestDetail.apiKey.limit.tierDefault')
    case 'unset':
      return t('requestDetail.apiKey.limit.unset')
    default:
      return t('requestDetail.apiKey.limit.unknown')
  }
}

const analysisText = computed(() => {
  switch (gate.value) {
    case 'rpm':
      return t('requestDetail.rateLimit.analysisRpm', { limit: snapshotLimit.value })
    case 'tpm':
      return t('requestDetail.rateLimit.analysisTpm', { limit: snapshotLimit.value })
    case 'queue':
      return t('requestDetail.rateLimit.analysisQueue', {
        reason: snapshotReason.value || t('requestDetail.rateLimit.reasonUnknown'),
      })
    case 'concurrent':
      return t('requestDetail.rateLimit.analysisConcurrent', { limit: snapshotLimit.value })
    default:
      return t('requestDetail.rateLimit.analysisUnknown')
  }
})

const adviceText = computed(() => {
  switch (gate.value) {
    case 'rpm':
      return t('requestDetail.rateLimit.adviceRpm', { reset: snapshotReset.value })
    case 'tpm':
      return t('requestDetail.rateLimit.adviceTpm', { reset: snapshotReset.value })
    case 'queue':
      return t('requestDetail.rateLimit.adviceQueue', { reset: snapshotReset.value })
    case 'concurrent':
      return t('requestDetail.rateLimit.adviceConcurrent')
    default:
      return t('requestDetail.rateLimit.adviceUnknown')
  }
})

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
    v-if="triggered"
    class="rl-card"
    data-testid="request-rate-limit-panel"
  >
    <div class="head">
      <span class="title">{{ t('requestDetail.rateLimit.title') }}</span>
      <span class="gate" data-testid="rate-limit-gate">{{ gateLabel }}</span>
    </div>

    <p class="intro" data-testid="rate-limit-intro">{{ introText }}</p>

    <div class="grid">
      <div class="cell">
        <span class="lbl">{{ t('requestDetail.rateLimit.limit') }}</span>
        <span>{{ snapshotLimit }}</span>
      </div>
      <div class="cell">
        <span class="lbl">{{ t('requestDetail.rateLimit.remaining') }}</span>
        <span>{{ snapshotRemaining }}</span>
      </div>
      <div class="cell">
        <span class="lbl">{{ t('requestDetail.rateLimit.reset') }}</span>
        <span>{{ snapshotReset }}</span>
      </div>
      <div class="cell">
        <span class="lbl">{{ t('requestDetail.rateLimit.rpm') }}</span>
        <span>{{ limitText('rpm') }}</span>
      </div>
      <div class="cell">
        <span class="lbl">{{ t('requestDetail.rateLimit.tpm') }}</span>
        <span>{{ limitText('tpm') }}</span>
      </div>
      <div class="cell">
        <span class="lbl">{{ t('requestDetail.rateLimit.concurrent') }}</span>
        <span>{{ limitText('concurrent') }}</span>
      </div>
    </div>

    <p v-if="!snapshot" class="muted small" data-testid="rate-limit-no-snapshot">
      {{ t('requestDetail.rateLimit.noSnapshot') }}
    </p>

    <p class="block">
      <span class="lbl">{{ t('requestDetail.rateLimit.analysis') }}</span>
      <span data-testid="rate-limit-analysis">{{ analysisText }}</span>
    </p>
    <p class="block">
      <span class="lbl">{{ t('requestDetail.rateLimit.advice') }}</span>
      <span data-testid="rate-limit-advice">{{ adviceText }}</span>
    </p>

    <div class="actions">
      <button
        v-if="keyId != null"
        type="button"
        class="btn btn-sm btn-primary"
        data-testid="rate-limit-open-settings"
        @click="openSettings"
      >{{ t('requestDetail.rateLimit.openSettings') }}</button>
      <button
        v-if="keyId != null"
        type="button"
        class="btn btn-sm"
        data-testid="rate-limit-open-requests"
        @click="openKeyRequests"
      >{{ t('requestDetail.rateLimit.viewRequests') }}</button>
    </div>
  </section>
</template>

<style scoped>
.rl-card {
  margin-bottom: 12px; padding: 12px; border: 1px solid var(--border);
  border-radius: 8px; background: var(--bg-subtle, var(--surface-secondary));
}
.head { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.title { font-size: 13px; font-weight: 600; }
.gate {
  font-size: 11px; padding: 1px 8px; border-radius: 999px;
  border: 1px solid var(--kx-border, var(--border));
  background: color-mix(in srgb, var(--kx-warning) 12%, transparent);
  color: var(--kx-text);
}
.intro { margin: 0 0 8px; font-size: 12px; color: var(--text-secondary); }
.grid {
  display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: 6px 12px; margin-bottom: 8px;
}
.cell {
  display: flex; flex-direction: column; gap: 2px;
  font-size: 12px; padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
}
.lbl { color: var(--muted); font-size: 11px; }
.block { margin: 0 0 6px; font-size: 12px; line-height: 1.5; display: flex; flex-direction: column; gap: 2px; }
.muted { color: var(--muted); }
.small { font-size: 11px; }
.actions { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
</style>
