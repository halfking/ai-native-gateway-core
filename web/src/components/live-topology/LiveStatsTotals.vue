<script setup lang="ts">
// LiveStatsTotals.vue — 总计信息，放到「实时拓扑」下一行工具栏的右侧
//
// 2026-12-21 /live 版面轮：总量行从原 StatsPanel 头部拆出，常驻且不随明细折叠
// 消失（折叠只收明细三组）。口径与降级文案沿用 useLiveStats（假零禁令：
// 0 请求成功率显示「—」；未测量（null）的在途/排队不显示，不冒充 0）。
// data-testid 沿用原 StatsPanel 契约（stats-totals / stats-totals-down /
// stats-inflight / stats-queue）。

import { useI18n } from 'vue-i18n'
import type { LiveStats } from '../../composables/useLiveStats'

const props = defineProps<{
  stats: LiveStats
  inFlight?: number | null
  queueDepth?: number | null
}>()
const { t } = useI18n()
const {
  totals,
  failureCount,
  successRateText,
  providersUnavailable,
  totalsDownText,
  compactNumber,
  tokens,
  cacheSum,
} = props.stats
</script>

<template>
  <div class="ls-totals" data-testid="stats-totals-row">
    <div v-if="providersUnavailable" class="ls-totals__down" data-testid="stats-totals-down">
      {{ totalsDownText }}
    </div>
    <div v-else-if="totals" class="ls-totals__list" data-testid="stats-totals">
      <span class="ls-totals__metric">
        <i>{{ t('liveTopology.stats.requests') }}</i>
        <b>{{ compactNumber(totals.requests) }}</b>
      </span>
      <span class="ls-totals__metric">
        <i>{{ t('liveTopology.stats.successRate') }}</i>
        <b>{{ successRateText }}</b>
      </span>
      <span class="ls-totals__metric">
        <i>{{ t('liveTopology.stats.inputTokens') }}</i>
        <b>{{ tokens(totals.prompt_tokens) }}</b>
      </span>
      <span class="ls-totals__metric">
        <i>{{ t('liveTopology.stats.outputTokens') }}</i>
        <b>{{ tokens(totals.completion_tokens) }}</b>
      </span>
      <span class="ls-totals__metric">
        <i>{{ t('liveTopology.rail.cache') }}</i>
        <b>{{ tokens(cacheSum(totals)) }}</b>
      </span>
      <span class="ls-totals__metric">
        <i>{{ t('liveTopology.stats.failures') }}</i>
        <b>{{ compactNumber(failureCount) }}</b>
      </span>
      <!-- 实时流程状态（网关核心窗口口径）：与 DB 记账指标并排但在视觉上分层。 -->
      <template v-if="typeof inFlight === 'number'">
        <span class="ls-totals__divider" aria-hidden="true" />
        <span class="ls-totals__metric ls-totals__metric--live" data-testid="stats-inflight">
          <i>{{ t('liveTopology.stats.inFlight') }}</i>
          <b>{{ compactNumber(inFlight) }}</b>
        </span>
        <span v-if="typeof queueDepth === 'number'" class="ls-totals__metric ls-totals__metric--live" data-testid="stats-queue">
          <i>{{ t('liveTopology.stats.queue') }}</i>
          <b>{{ compactNumber(queueDepth) }}</b>
        </span>
      </template>
    </div>
  </div>
</template>

<style scoped>
.ls-totals {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  min-width: 0;
  font-variant-numeric: tabular-nums;
}

.ls-totals__list {
  display: flex;
  align-items: baseline;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
}

.ls-totals__down {
  font-size: var(--kx-text-xs);
  color: var(--kx-warning);
  white-space: nowrap;
}

.ls-totals__metric {
  display: inline-flex;
  align-items: baseline;
  gap: 2px;
  white-space: nowrap;
}

.ls-totals__metric i {
  font-size: var(--kx-text-2xs);
  font-style: normal;
  color: var(--kx-muted);
}

.ls-totals__metric b {
  font-size: var(--kx-text-xs);
  font-weight: 600;
  color: var(--kx-text);
}

.ls-totals__divider {
  align-self: center;
  width: 1px;
  height: 12px;
  flex: none;
  background: var(--kx-border);
}

.ls-totals__metric--live b {
  color: var(--kx-primary);
}
</style>
