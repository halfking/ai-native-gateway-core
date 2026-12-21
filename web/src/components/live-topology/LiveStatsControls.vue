<script setup lang="ts">
// LiveStatsControls.vue — 统计条件（区间 + 明细折叠开关），并进「实时拓扑」下一行
//
// 2026-12-21 /live 版面轮：统计的「条件」（5分钟/1小时/当天 与 明细展开/收起）
// 从原 StatsPanel 头部拆出，与顶部过滤条件合并在同一行；总计与明细分别交给
// LiveStatsTotals / LiveStatsGroupCard。数据与口径统一来自 useLiveStats。
// data-testid 沿用原 StatsPanel 契约（stats-toggle / stats-interval）。

import { useI18n } from 'vue-i18n'
import { CaretRight } from '@element-plus/icons-vue'
import type { LiveStats } from '../../composables/useLiveStats'

const props = defineProps<{ stats: LiveStats }>()
const { t } = useI18n()
const { interval, collapsed, toggleCollapsed } = props.stats
const toggleLabel = () => (collapsed.value ? 'liveTopology.stats.expand' : 'liveTopology.stats.collapse')
</script>

<template>
  <div class="ls-controls" data-testid="stats-controls">
    <button
      type="button"
      class="ls-controls__toggle"
      :class="{ 'is-open': !collapsed }"
      :aria-expanded="!collapsed"
      :aria-label="t(toggleLabel())"
      :title="t(toggleLabel())"
      data-testid="stats-toggle"
      @click="toggleCollapsed"
    >
      <CaretRight class="ls-controls__caret" aria-hidden="true" />
      <span class="ls-controls__title">{{ t('liveTopology.stats.title') }}</span>
    </button>
    <span class="ls-controls__sep" aria-hidden="true" />
    <select
      v-model="interval"
      class="ls-controls__interval"
      :aria-label="t('liveTopology.stats.intervalLabel')"
      data-testid="stats-interval"
    >
      <option value="5m">{{ t('liveTopology.stats.interval5m') }}</option>
      <option value="1h">{{ t('liveTopology.stats.interval1h') }}</option>
      <option value="day">{{ t('liveTopology.stats.intervalDay') }}</option>
    </select>
  </div>
</template>

<style scoped>
.ls-controls {
  display: inline-flex;
  align-items: center;
  height: 24px;
  box-sizing: border-box;
  padding: 0 2px;
  border: 1px solid var(--kx-border);
  border-radius: var(--kx-radius-sm);
  background: var(--kx-surface);
  color: var(--kx-text);
  font-size: var(--kx-text-2xs);
  flex: none;
}

.ls-controls__toggle {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 22px;
  padding: 0 2px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--kx-text);
  font: inherit;
  font-weight: 600;
  cursor: pointer;
  white-space: nowrap;
}

.ls-controls__toggle:hover {
  background: var(--kx-primary-soft);
}

.ls-controls__toggle.is-open {
  color: var(--kx-primary);
}

.ls-controls__toggle:focus-visible {
  outline: 2px solid var(--kx-primary);
  outline-offset: -2px;
}

.ls-controls__caret {
  width: 12px;
  height: 12px;
  flex: none;
  color: var(--kx-muted);
  transition: transform 0.15s var(--kx-motion-ease-out);
}

.ls-controls__toggle.is-open .ls-controls__caret {
  transform: rotate(90deg);
}

.ls-controls__sep {
  width: 1px;
  height: 12px;
  flex: none;
  background: var(--kx-border);
}

.ls-controls__interval {
  width: auto;
  min-width: 54px;
  height: 22px;
  padding: 0 2px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--kx-text);
  font-size: inherit;
  flex: none;
  cursor: pointer;
}

.ls-controls__interval:hover {
  background: var(--kx-primary-soft);
}

.ls-controls__interval:focus-visible {
  outline: 2px solid var(--kx-primary);
  outline-offset: -2px;
}

@media (prefers-reduced-motion: reduce) {
  .ls-controls__caret {
    transition: none;
  }
}
</style>
