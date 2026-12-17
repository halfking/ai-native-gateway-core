<script setup lang="ts">
// RequestRateLimitPanel — 「命中限流/限速闸」时的成因分析与快捷处置卡。
//
// 触发条件（任一成立即显示，判定集中在 apiKeyRateLimit.ts）：
//   ① 链路里有**被拒**的 rate_limit_check 事件（status=failed 或 details.passed=false）
//   ② 请求账本 error_kind ∈ 限流码家族（写入侧真值）
//   ③ 请求账本 failure_detail_code ∈ 网关侧限流明细码（gw_ 前缀）
//   ④ 请求账本 request_status='rate_limited'（投影列兜底）
//
// ★ 为什么卡片要**逐类成因**（而不是一句「被限流了」）：
//   request_status='rate_limited' 这一个标签下面混着**九类成因**（完整清单见
//   apiKeyRateLimit.ts 头注释，含各自的 HTTP 状态码与账本码）：其中只有**三类**
//   属于「这把 Key 的限额闸」（请求数闸 / token 预算闸 / 它的排队准入面）；
//   其余是上游 429、入口容量、会话 loop guard、整把 Key 限速……
//   ⇒ 一律说成「命中 RPM 闸」会把处置带偏（去调一把根本没被限的 Key）。
//
// 卡片回答三个问题：
//   ① 命中的是**哪一类成因**（apiKeyRateLimit.resolveRateLimitCause 逐级降级判）
//   ② **这个 Key 当时的限流情况**（拒绝时刻的限额 / 剩余 / 窗口重置 +
//      该 Key 的限额配置 RPM / TPM / 并发）
//   ③ 接下来**怎么办**（逐成因的分析 + 处置建议 + 快捷跳到 Key 设置页）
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
  resolveRateLimitCause,
  type LimitKind,
  type RateLimitCause,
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
 *   · 有 ⇒ 确实是网关自己的 key 限额闸拒的（trace.stage.rate_limit_check 被拒）；
 *   · 没有 ⇒ 只有账本口径 ⇒ 而账本的 rate_limited 标签下混着上游 429 /
 *     入口容量 / loop guard / 整把 Key 限速 ⇒ 首句必须留余地。
 */
const hasBlockedTraceEvent = computed(() => event.value != null)

/**
 * 链路**是否已加载**（调用方给了 trace 对象）。
 *
 * ★ 2026-12-16（245 部署后实测）：★ 「没有闸门事件」有两种完全不同的含义，
 *   混成一句会**说错事实**：
 *   · 链路已加载、里面确实没有闸门事件 ⇒ 该请求不是被本 Key 的限额闸拒的；
 *   · 本视图压根没加载链路（概览页签就是这种：链路在「流程 Trace」页签才拉）
 *     ⇒ **不能断言**「没有闸门事件」—— 现场证据在别处，只是本页没拿。
 *   ⇒ 首句与快照提示按这两种状态分开说。
 */
const traceLoaded = computed(() => props.trace != null)

const triggered = computed(() =>
  isRateLimited({
    requestStatus: props.requestStatus,
    errorKind: props.errorKind,
    failureDetailCode: props.failureDetailCode,
    trace: props.trace,
  }),
)

const cause = computed(() =>
  resolveRateLimitCause({
    event: event.value,
    failureDetailCode: props.failureDetailCode,
    errorKind: props.errorKind,
  }),
)

/** 账本口径的原始码（给人看的证据，不做翻译）。 */
const ledgerCode = computed(() => {
  const ek = (props.errorKind || '').trim()
  const dc = (props.failureDetailCode || '').trim()
  if (ek && dc) return `${ek} · ${dc}`
  return ek || dc || '—'
})

const introText = computed(() => {
  if (hasBlockedTraceEvent.value) return t('requestDetail.rateLimit.intro')
  // ★ 两种「没有闸门事件」要分开说（见 traceLoaded 的注释）★
  return traceLoaded.value
    ? t('requestDetail.rateLimit.introLedger')
    : t('requestDetail.rateLimit.introLedgerNoTrace')
})

/** 拿不到闸门快照时的提示：区分「链路已加载但没有快照」与「本页没加载链路」。 */
const noSnapshotText = computed(() =>
  traceLoaded.value
    ? t('requestDetail.rateLimit.noSnapshot')
    : t('requestDetail.rateLimit.noSnapshotNoTrace'),
)

/**
 * 「闸门快照依赖型」成因：这几类的分析/建议要引用闸门当时的限额与窗口。
 *
 * ★ 拿不到快照时不能硬编数字（否则会渲染出「达到上限 —」这种**空占位断言**：
 *   实测 2026-12-16 245 概览页签：没有链路数据时显示「达到上限 —，本次请求被
 *   准入闸拒绝」——既漏了数字，又把「没证据」说成了「已确证」）。
 *   ⇒ 这几类改成「账本口径」的分析与建议：只说账本记了什么、缺哪份现场证据。
 */
const SNAPSHOT_BOUND_CAUSES: RateLimitCause[] = ['rpm', 'tpm', 'queue', 'concurrent']

/** 闸门快照缺失 ⇒ 这几类成因改用「账本口径」的分析与建议（不编数字、不咬定现场）。 */
const useLedgerOnlyText = computed(
  () => snapshot.value == null && SNAPSHOT_BOUND_CAUSES.includes(cause.value),
)

function causeLabel(c: RateLimitCause): string {
  switch (c) {
    case 'rpm':
      return t('requestDetail.rateLimit.gates.rpm')
    case 'tpm':
      return t('requestDetail.rateLimit.gates.tpm')
    case 'queue':
      return t('requestDetail.rateLimit.gates.queue')
    case 'concurrent':
      return t('requestDetail.rateLimit.gates.concurrent')
    case 'key-throttled':
      return t('requestDetail.rateLimit.gates.keyThrottled')
    case 'session-loop':
      return t('requestDetail.rateLimit.gates.sessionLoop')
    case 'ingress':
      return t('requestDetail.rateLimit.gates.ingress')
    case 'upstream':
      return t('requestDetail.rateLimit.gates.upstream')
    case 'limiter-unavailable':
      return t('requestDetail.rateLimit.gates.limiterUnavailable')
    case 'budget':
      return t('requestDetail.rateLimit.gates.budget')
    default:
      return t('requestDetail.rateLimit.gates.unknown')
  }
}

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
  if (useLedgerOnlyText.value) {
    return t('requestDetail.rateLimit.analysisLedgerOnly', {
      cause: causeLabel(cause.value),
      code: ledgerCode.value,
    })
  }
  switch (cause.value) {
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
    case 'key-throttled':
      return t('requestDetail.rateLimit.analysisKeyThrottled')
    case 'session-loop':
      return t('requestDetail.rateLimit.analysisSessionLoop')
    case 'ingress':
      return t('requestDetail.rateLimit.analysisIngress')
    case 'upstream':
      return t('requestDetail.rateLimit.analysisUpstream')
    case 'limiter-unavailable':
      return t('requestDetail.rateLimit.analysisLimiterUnavailable')
    case 'budget':
      return t('requestDetail.rateLimit.analysisBudget')
    default:
      return t('requestDetail.rateLimit.analysisUnknown', { code: ledgerCode.value })
  }
})

const adviceText = computed(() => {
  if (useLedgerOnlyText.value) {
    return t('requestDetail.rateLimit.adviceLedgerOnly', { cause: causeLabel(cause.value) })
  }
  switch (cause.value) {
    case 'rpm':
      return t('requestDetail.rateLimit.adviceRpm', { reset: snapshotReset.value })
    case 'tpm':
      return t('requestDetail.rateLimit.adviceTpm', { reset: snapshotReset.value })
    case 'queue':
      return t('requestDetail.rateLimit.adviceQueue', { reset: snapshotReset.value })
    case 'concurrent':
      return t('requestDetail.rateLimit.adviceConcurrent', { reset: snapshotReset.value })
    case 'key-throttled':
      return t('requestDetail.rateLimit.adviceKeyThrottled')
    case 'session-loop':
      return t('requestDetail.rateLimit.adviceSessionLoop')
    case 'ingress':
      return t('requestDetail.rateLimit.adviceIngress')
    case 'upstream':
      return t('requestDetail.rateLimit.adviceUpstream')
    case 'limiter-unavailable':
      return t('requestDetail.rateLimit.adviceLimiterUnavailable')
    case 'budget':
      return t('requestDetail.rateLimit.adviceBudget')
    default:
      return t('requestDetail.rateLimit.adviceUnknown')
  }
})

// 检查点（2026-12-17 诊断说明轮）：在「分析 / 处置建议」之外给一份可直接
// 核对的清单——每类成因要去看哪几处（Key 配置 / 链路事件 / 上游状态）。
// 与 analysis/advice 同口径：不改因果判定，只把人要核对的事实列出来。
const checkpointText = computed(() => {
  switch (cause.value) {
    case 'rpm':
      return t('requestDetail.rateLimit.checkpointRpm')
    case 'tpm':
      return t('requestDetail.rateLimit.checkpointTpm')
    case 'queue':
      return t('requestDetail.rateLimit.checkpointQueue')
    case 'concurrent':
      return t('requestDetail.rateLimit.checkpointConcurrent')
    case 'key-throttled':
      return t('requestDetail.rateLimit.checkpointKeyThrottled')
    case 'session-loop':
      return t('requestDetail.rateLimit.checkpointSessionLoop')
    case 'ingress':
      return t('requestDetail.rateLimit.checkpointIngress')
    case 'upstream':
      return t('requestDetail.rateLimit.checkpointUpstream')
    case 'limiter-unavailable':
      return t('requestDetail.rateLimit.checkpointLimiterUnavailable')
    case 'budget':
      return t('requestDetail.rateLimit.checkpointBudget')
    default:
      return t('requestDetail.rateLimit.checkpointUnknown')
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
      <span class="gate" data-testid="rate-limit-cause">{{ causeLabel(cause) }}</span>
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
      <div class="cell cell--wide">
        <span class="lbl">{{ t('requestDetail.rateLimit.ledger') }}</span>
        <code data-testid="rate-limit-ledger">{{ ledgerCode }}</code>
      </div>
    </div>

    <p v-if="!snapshot" class="muted small" data-testid="rate-limit-no-snapshot">
      {{ noSnapshotText }}
    </p>

    <p class="block">
      <span class="lbl">{{ t('requestDetail.rateLimit.analysis') }}</span>
      <span data-testid="rate-limit-analysis">{{ analysisText }}</span>
    </p>
    <p class="block">
      <span class="lbl">{{ t('requestDetail.rateLimit.checkpoints') }}</span>
      <span data-testid="rate-limit-checkpoints">{{ checkpointText }}</span>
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
.cell--wide { grid-column: 1 / -1; }
.lbl { color: var(--muted); font-size: 11px; }
.block { margin: 0 0 6px; font-size: 12px; line-height: 1.5; display: flex; flex-direction: column; gap: 2px; }
.muted { color: var(--muted); }
.small { font-size: 11px; }
.actions { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
</style>
