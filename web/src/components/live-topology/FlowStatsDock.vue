<script setup lang="ts">
// FlowStatsDock.vue — 中央图内两侧的统计分类卡片（客户端 / 模型 / 供应商）
//
// 2026-12-21 图内两侧轮：统计分类明细从图外的左右栏搬进中央图 plot 内，
// 做成与「客户端请求 / 供应商响应」（FlowDock）同族的浮层卡片：左列放
// 客户端统计，右列放模型 + 供应商统计；卡片上显示统计区间总数 / 状态提示 /
// 状态分段条，点击展开抽屉里的明细列表（LiveStatsGroupCard，复用原
// stats-group-* 契约）。点行仍把过滤收敛到图上同一子集。
//
// 布局不参与图的行高：整块 absolute 覆盖在 .plot 两侧（z-index 低于 FlowDock，
// 请求/响应抽屉打开时自然盖住统计卡）。窄屏默认由父级折叠隐藏。
// data-testid：flow-stats-clients / flow-stats-models / flow-stats-providers。

import { computed, nextTick, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowDown, Connection, Guide, Monitor } from '@element-plus/icons-vue'
import type { LiveStats, StatsDockSummaries, StatsGroupKey } from '../../composables/useLiveStats'
import LiveStatsGroupCard from './LiveStatsGroupCard.vue'

const props = defineProps<{
  stats: LiveStats
  summaries: StatsDockSummaries
  width: number
}>()

const emit = defineEmits<{
  (e: 'select-client', key: string): void
  (e: 'select-provider', code: string): void
  (e: 'select-model', model: string): void
}>()

const { t } = useI18n()
const id = useId()
const root = ref<HTMLElement>()
const expanded = ref<StatsGroupKey | null>(null)
const narrow = computed(() => props.width < 768)

const cards = computed(() => [
  { group: 'clients' as const, icon: Monitor, summary: props.summaries.clients },
  { group: 'models' as const, icon: Guide, summary: props.summaries.models },
  { group: 'providers' as const, icon: Connection, summary: props.summaries.providers },
])

function toggle(group: StatsGroupKey) {
  expanded.value = expanded.value === group ? null : group
}

function escape(event: KeyboardEvent) {
  if (!expanded.value) return
  event.stopPropagation()
  const group = expanded.value
  expanded.value = null
  void nextTick(() => {
    root.value?.querySelector<HTMLButtonElement>(`[data-testid="flow-stats-${group}"]`)?.focus({ preventScroll: true })
  })
}

function onSelectClient(key: string) {
  emit('select-client', key)
}

function onSelectProvider(code: string) {
  emit('select-provider', code)
}

function onSelectModel(model: string) {
  emit('select-model', model)
}
</script>

<template>
  <div ref="root" class="stats-docks" :class="{ narrow }" @keydown.esc="escape">
    <div v-for="card in cards" :key="card.group" class="stat-slot" :class="card.group">
      <button
        type="button"
        class="summary"
        :data-testid="'flow-stats-' + card.group"
        :aria-expanded="expanded === card.group"
        :aria-controls="id + '-' + card.group"
        :aria-label="card.summary.detail"
        :title="expanded === card.group ? t('liveTopology.flow.collapseList') : t('liveTopology.flow.expandList')"
        @click="toggle(card.group)"
      >
        <component :is="card.icon" class="icon" aria-hidden="true" />
        <span class="title">{{ card.summary.title }}</span>
        <ArrowDown class="caret" aria-hidden="true" />
        <span class="readout">
          <strong class="total">{{ card.summary.totalText }}</strong>
          <span v-if="card.summary.hint" class="hint" :class="card.summary.status">{{ card.summary.hint }}</span>
        </span>
        <span v-if="card.summary.metrics.length" class="strip" aria-hidden="true">
          <i v-for="m in card.summary.metrics" :key="m.key" :class="m.key" :style="{ flexGrow: m.n }" />
        </span>
      </button>
    </div>

    <div
      v-for="card in cards"
      v-show="expanded === card.group"
      :id="id + '-' + card.group"
      :key="'drawer-' + card.group"
      class="drawer"
      :class="card.group"
    >
      <LiveStatsGroupCard
        :stats="stats"
        :group="card.group"
        @select-client="onSelectClient"
        @select-provider="onSelectProvider"
        @select-model="onSelectModel"
      />
    </div>
  </div>
</template>

<style scoped>
.stats-docks {
  --card-height: 56px;
  position: absolute;
  inset: 70px 4px 4px;
  z-index: 1;
  pointer-events: none;
  /* 抽屉里的明细列表由卡片高度伸缩滚动，不再按窄屏 240px 限高。 */
  --ls-list-max: none;
}

.stat-slot {
  position: absolute;
  width: min(180px, calc((100% - 12px) / 2));
}

.stat-slot.clients {
  --accent: var(--kx-flow-outbound);
  left: 0;
  top: 0;
}

.stat-slot.models {
  --accent: var(--kx-flow-model);
  right: 0;
  top: 0;
}

.stat-slot.providers {
  --accent: var(--kx-flow-inbound);
  right: 0;
  top: calc(var(--card-height) + 8px);
}

.summary {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 14px;
  grid-template-rows: 16px 18px 3px;
  align-items: center;
  gap: 3px 4px;
  width: 100%;
  height: var(--card-height);
  box-sizing: border-box;
  padding: 4px 8px;
  border: 1px solid var(--kx-flow-edge);
  border-radius: 12px;
  background: var(--kx-flow-label);
  backdrop-filter: blur(12px);
  color: var(--kx-flow-text);
  text-align: start;
  font: inherit;
  font-variant-numeric: tabular-nums;
  pointer-events: auto;
  cursor: pointer;
}

.summary:hover,
.summary[aria-expanded=true] {
  border-color: var(--accent);
}

.summary:focus-visible {
  outline: 2px solid var(--kx-flow-selected);
  outline-offset: 2px;
}

.icon {
  display: none;
  width: 16px;
  height: 16px;
  color: var(--accent);
}

.caret {
  width: 14px;
  height: 14px;
  color: var(--kx-flow-muted);
  transition: transform 0.15s var(--kx-motion-ease-out);
}

.summary[aria-expanded=true] .caret {
  transform: rotate(180deg);
}

.title,
.hint {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.title {
  font-size: var(--kx-text-xs);
  font-weight: 600;
}

.readout {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
}

.total {
  font-size: var(--kx-text-lg);
  line-height: 1;
}

.hint {
  font-size: var(--kx-text-2xs);
}

.strip {
  display: flex;
  grid-column: 1 / -1;
  height: 3px;
  border-radius: 3px;
  background: var(--kx-flow-edge);
  overflow: hidden;
}

.strip i {
  background: currentColor;
}

.success {
  color: var(--kx-flow-inbound);
}

.inProgress {
  color: var(--kx-flow-outbound);
}

.failure,
.blockedHere {
  color: var(--kx-flow-danger);
}

.rateLimited {
  color: var(--kx-flow-warning);
}

.unavailable {
  color: var(--kx-flow-warning);
}

.loading {
  color: var(--kx-flow-muted);
}

.drawer {
  position: absolute;
  width: min(364px, 100%);
  pointer-events: auto;
  box-shadow: var(--kx-shadow-md);
  border-radius: 12px;
  overflow: hidden;
}

.drawer.clients {
  left: 0;
  top: calc(var(--card-height) + 4px);
  height: min(520px, 64dvh, calc(100% - var(--card-height) - 4px));
}

.drawer.models {
  right: 0;
  top: calc(var(--card-height) + 4px);
  height: min(520px, 64dvh, calc(100% - var(--card-height) - 4px));
}

.drawer.providers {
  right: 0;
  top: calc(var(--card-height) * 2 + 12px);
  height: min(520px, 64dvh, calc(100% - var(--card-height) * 2 - 12px));
}

.drawer :deep(.ls-group) {
  height: 100%;
  border: 0;
  border-radius: 0;
}

@media (height > 540px) {
  .stats-docks:not(.narrow) {
    --card-height: 70px;
    inset: 134px 8px 8px;
  }

  .stats-docks:not(.narrow) .summary {
    grid-template-columns: 16px minmax(0, 1fr) 14px;
    grid-template-rows: 18px 24px 3px;
    gap: 4px;
    padding: 8px;
  }

  .stats-docks:not(.narrow) .icon {
    display: block;
  }
}

@media (max-height: 540px) {
  .stats-docks {
    --card-height: 44px;
    inset: 56px 4px 4px;
  }

  .summary {
    grid-template-rows: 16px 16px;
    padding-block: 4px;
  }

  .total {
    font-size: var(--kx-text-md);
  }

  .strip {
    display: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .caret {
    transition: none;
  }
}
</style>
