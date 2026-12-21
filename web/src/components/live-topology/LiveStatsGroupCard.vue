<script setup lang="ts">
// LiveStatsGroupCard.vue — 统计明细分组卡片（客户端 / 模型 / 供应商）
//
// 2026-12-21 /live 版面轮：统计明细从原 StatsPanel 的整行三列改为独立卡片，
// 放在中央网关工厂图的两侧（左侧客户端；右侧模型 + 供应商）。折叠只影响明细
// 卡片，总计行常驻在工具栏右侧。数据与口径统一来自 useLiveStats（与
// /live2 的 StatsPanel 同一份实现），点行仍发 select-* 与图收敛到同一过滤子集。
// data-testid 沿用原 StatsPanel 契约（stats-group-* / stats-model-expand /
// stats-model-providers）。

import { useI18n } from 'vue-i18n'
import { CaretRight } from '@element-plus/icons-vue'
import type { LiveStats, StatsGroupKey } from '../../composables/useLiveStats'

const props = defineProps<{
  stats: LiveStats
  group: StatsGroupKey
}>()

const emit = defineEmits<{
  (e: 'select-client', key: string): void
  (e: 'select-provider', code: string): void
  (e: 'select-model', model: string): void
}>()

const { t } = useI18n()
const {
  groupOpen,
  toggleGroup,
  clientsFailed,
  providersFailed,
  modelsFailed,
  clientsUnavailable,
  providersUnavailable,
  modelsUnavailable,
  clientItems,
  providerItems,
  modelItems,
  clientTotals,
  providerTotals,
  modelTotals,
  activeClient,
  activeProvider,
  activeModel,
  emptyText,
  clientName,
  modelName,
  providerName,
  compactNumber,
  tokens,
  cacheSum,
  successRate,
  toggleModelProviders,
  modelProvidersExpanded,
} = props.stats

/** 占比条走 transform: scaleX（非布局驱动属性）：--share 取值 0..1。 */
function shareStyle(share?: number): Record<string, string> {
  const ratio = Math.max(0, Math.min(1, Number(share) || 0))
  return { '--share': String(ratio) }
}
</script>

<template>
  <!-- ── 客户端卡片 ─────────────────────────────────────────────── -->
  <section v-if="group === 'clients'" class="ls-group" data-testid="stats-group-clients">
    <button
      type="button"
      class="ls-group__head"
      :class="{ 'is-closed': !groupOpen.clients }"
      :aria-expanded="groupOpen.clients"
      :aria-label="t('liveTopology.rail.toggle', { group: t('liveTopology.summary.clients') })"
      @click="toggleGroup('clients')"
    >
      <CaretRight class="ls-group__caret" :class="{ 'is-open': groupOpen.clients }" aria-hidden="true" />
      <span class="ls-group__title">{{ t('liveTopology.summary.clients') }}</span>
      <span v-if="!clientsUnavailable" class="ls-group__sum">
        {{ compactNumber(clientTotals.requests) }} · {{ tokens(clientTotals.total_tokens) }} ·
        {{ t('liveTopology.rail.cache') }} {{ compactNumber(clientTotals.cache_read_tokens + clientTotals.cache_write_tokens) }}
      </span>
    </button>
    <p v-if="clientsUnavailable" class="ls-group__down">
      {{ clientsFailed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded') }}
    </p>
    <ul v-else-if="groupOpen.clients && clientItems.length" class="ls-group__list">
      <li
        v-for="item in clientItems"
        :key="item.client_key"
        class="ls-group__row"
        :class="{ 'is-active': activeClient === item.client_key, 'is-unknown': item.client_key === 'unknown' }"
      >
        <button type="button" class="ls-group__row-btn" @click="emit('select-client', item.client_key)">
          <span class="ls-group__name">{{ clientName(item.client_key) }}</span>
          <span class="ls-group__figures">
            <b>{{ compactNumber(item.requests) }}</b>
            <i>{{ successRate(item) }}</i>
          </span>
          <span class="ls-group__track" aria-hidden="true">
            <span class="ls-group__share" :style="shareStyle(item.share)" />
          </span>
          <span class="ls-group__tokens">
            {{ tokens(item.total_tokens) }}<template v-if="cacheSum(item)"> · {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(item)) }}</template>
          </span>
        </button>
      </li>
    </ul>
    <p v-else-if="groupOpen.clients" class="ls-group__empty">{{ emptyText }}</p>
  </section>

  <!-- ── 供应商卡片 ─────────────────────────────────────────────── -->
  <section v-else-if="group === 'providers'" class="ls-group" data-testid="stats-group-providers">
    <button
      type="button"
      class="ls-group__head"
      :class="{ 'is-closed': !groupOpen.providers }"
      :aria-expanded="groupOpen.providers"
      :aria-label="t('liveTopology.rail.toggle', { group: t('liveTopology.rail.providerGroup') })"
      @click="toggleGroup('providers')"
    >
      <CaretRight class="ls-group__caret" :class="{ 'is-open': groupOpen.providers }" aria-hidden="true" />
      <span class="ls-group__title">{{ t('liveTopology.rail.providerGroup') }}</span>
      <span v-if="!providersUnavailable && providerTotals" class="ls-group__sum">
        {{ compactNumber(providerTotals.requests) }} · {{ tokens(providerTotals.total_tokens) }} ·
        {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(providerTotals)) }}
      </span>
    </button>
    <p v-if="providersUnavailable" class="ls-group__down">
      {{ providersFailed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded') }}
    </p>
    <ul v-else-if="groupOpen.providers && providerItems.length" class="ls-group__list">
      <li
        v-for="item in providerItems"
        :key="item.provider_id || item.catalog_code"
        class="ls-group__row"
        :class="{ 'is-active': activeProvider === item.catalog_code, 'is-unknown': !item.known }"
      >
        <button type="button" class="ls-group__row-btn" @click="emit('select-provider', item.catalog_code)">
          <span class="ls-group__name">
            {{ item.display_name || item.catalog_code || t('liveTopology.rail.unknownProvider') }}
          </span>
          <span class="ls-group__figures">
            <b>{{ compactNumber(item.requests) }}</b>
            <i>{{ successRate(item) }}</i>
          </span>
          <span class="ls-group__track" aria-hidden="true">
            <span class="ls-group__share" :style="shareStyle(item.share)" />
          </span>
          <span class="ls-group__tokens">
            {{ tokens(item.total_tokens) }}<template v-if="cacheSum(item)"> · {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(item)) }}</template>
          </span>
        </button>
      </li>
    </ul>
    <p v-else-if="groupOpen.providers" class="ls-group__empty">{{ emptyText }}</p>
  </section>

  <!-- ── 模型卡片 ───────────────────────────────────────────────── -->
  <section v-else class="ls-group" data-testid="stats-group-models">
    <button
      type="button"
      class="ls-group__head"
      :class="{ 'is-closed': !groupOpen.models }"
      :aria-expanded="groupOpen.models"
      :aria-label="t('liveTopology.rail.toggle', { group: t('liveTopology.rail.modelGroup') })"
      @click="toggleGroup('models')"
    >
      <CaretRight class="ls-group__caret" :class="{ 'is-open': groupOpen.models }" aria-hidden="true" />
      <span class="ls-group__title">{{ t('liveTopology.rail.modelGroup') }}</span>
      <span v-if="!modelsUnavailable" class="ls-group__sum">
        {{ compactNumber(modelTotals.requests) }} · {{ tokens(modelTotals.total_tokens) }} ·
        {{ t('liveTopology.rail.cache') }} {{ compactNumber(modelTotals.cache_read_tokens + modelTotals.cache_write_tokens) }}
      </span>
    </button>
    <p v-if="modelsUnavailable" class="ls-group__down">
      {{ modelsFailed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded') }}
    </p>
    <ul v-else-if="groupOpen.models && modelItems.length" class="ls-group__list">
      <li
        v-for="item in modelItems"
        :key="item.canonical_id || item.raw_model_name"
        class="ls-group__row"
        :class="{ 'is-active': activeModel === modelName(item) }"
      >
        <button type="button" class="ls-group__row-btn" @click="emit('select-model', modelName(item))">
          <span class="ls-group__name">{{ modelName(item) }}</span>
          <span class="ls-group__figures">
            <b>{{ compactNumber(item.requests) }}</b>
            <i>{{ successRate(item) }}</i>
          </span>
          <span class="ls-group__track" aria-hidden="true">
            <span class="ls-group__share" :style="shareStyle(item.share)" />
          </span>
          <span class="ls-group__tokens">
            {{ tokens(item.total_tokens) }}<template v-if="cacheSum(item)"> · {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(item)) }}</template>
          </span>
        </button>
        <!-- 行内供应商展开（仅 day 区间有子行）：展开不触发图过滤。 -->
        <button
          v-if="item.providers?.length"
          type="button"
          class="ls-group__expand"
          :aria-expanded="modelProvidersExpanded(item)"
          :aria-label="t('liveTopology.rail.toggleProviders', { model: modelName(item) })"
          data-testid="stats-model-expand"
          @click.stop="toggleModelProviders(item)"
        >
          <CaretRight class="ls-group__caret ls-group__caret--leaf" :class="{ 'is-open': modelProvidersExpanded(item) }" aria-hidden="true" />
          {{ t('liveTopology.rail.providersCount', { n: item.providers.length }) }}
        </button>
        <ul v-if="item.providers?.length && modelProvidersExpanded(item)" class="ls-group__sublist" data-testid="stats-model-providers">
          <li
            v-for="sub in item.providers"
            :key="sub.provider_id || sub.catalog_code"
            class="ls-group__subrow"
            :class="{ 'is-unknown': !sub.known }"
          >
            <span class="ls-group__name">{{ providerName(sub) }}</span>
            <span class="ls-group__figures">
              <b>{{ compactNumber(sub.requests) }}</b>
              <i>{{ successRate(sub) }}</i>
            </span>
            <span class="ls-group__track" aria-hidden="true">
              <span class="ls-group__share" :style="shareStyle(sub.share)" />
            </span>
            <span class="ls-group__tokens">{{ Math.round((sub.share || 0) * 100) }}%</span>
          </li>
        </ul>
      </li>
    </ul>
    <p v-else-if="groupOpen.models" class="ls-group__empty">{{ emptyText }}</p>
  </section>
</template>

<style scoped>
.ls-group {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  border: 1px solid var(--kx-border);
  border-radius: 10px;
  background: var(--kx-surface);
  color: var(--kx-text);
  font-size: var(--kx-text-xs);
}

.ls-group__head {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  padding: 8px 12px;
  border: 0;
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: inherit;
  flex: none;
}

.ls-group__head:not(.is-closed) {
  border-bottom: 1px solid var(--kx-border);
}

.ls-group__head:hover {
  background: var(--kx-primary-soft);
}

.ls-group__head:focus-visible,
.ls-group__row-btn:focus-visible,
.ls-group__expand:focus-visible {
  outline: 2px solid var(--kx-primary);
  outline-offset: -2px;
}

.ls-group__title {
  flex: none;
  font-size: var(--kx-text-xs);
  font-weight: 600;
  color: var(--kx-text);
}

/* 组头合计（折叠态也可见的即时汇总）：请求 · token · 缓存 */
.ls-group__sum {
  flex: 1;
  min-width: 0;
  font-size: var(--kx-text-2xs);
  color: var(--kx-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
}

.ls-group__caret {
  width: 12px;
  height: 12px;
  flex: none;
  color: var(--kx-muted);
  transform: rotate(0deg);
  transition: transform 0.15s var(--kx-motion-ease-out);
}

.ls-group__caret.is-open {
  transform: rotate(90deg);
}

.ls-group__caret--leaf {
  width: 10px;
  height: 10px;
}

.ls-group__down {
  margin: 8px 12px;
  padding: 4px 8px;
  border-radius: 8px;
  font-size: var(--kx-text-xs);
  color: var(--kx-warning);
  background: var(--kx-warning-soft);
}

.ls-group__list {
  margin: 0;
  padding: 4px;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 0;
  flex: 1 1 auto;
  min-height: 0;
  /* 窄屏堆叠布局下给列表限高；桌面侧栏由父级把 --ls-list-max 设为 none
     并让卡片随中央图等高伸展（见 LiveTopologyView 侧栏样式）。 */
  max-height: var(--ls-list-max, 240px);
  overflow-y: auto;
}

.ls-group__row {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.ls-group__row-btn {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 2px 8px;
  width: 100%;
  padding: 4px 8px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: inherit;
}

.ls-group__row-btn:hover,
.ls-group__row.is-active .ls-group__row-btn {
  background: var(--kx-primary-soft);
}

.ls-group__row.is-active .ls-group__name {
  color: var(--kx-primary);
  font-weight: 600;
}

.ls-group__name {
  font-size: var(--kx-text-xs);
  color: var(--kx-text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ls-group__row.is-unknown .ls-group__name {
  color: var(--kx-muted);
}

.ls-group__figures {
  display: flex;
  gap: 4px;
  font-size: var(--kx-text-xs);
  color: var(--kx-text);
  font-variant-numeric: tabular-nums;
}

.ls-group__figures i {
  color: var(--kx-muted);
  font-style: normal;
}

.ls-group__track {
  grid-column: 1 / -1;
  display: block;
  height: 3px;
  border-radius: 2px;
  background: var(--kx-border);
  overflow: hidden;
}

.ls-group__share {
  display: block;
  width: 100%;
  height: 100%;
  border-radius: 2px;
  background: var(--kx-primary);
  opacity: 0.65;
  transform: scaleX(var(--share, 0));
  transform-origin: left center;
  transition: transform 0.4s var(--kx-motion-ease-out);
}

.ls-group__tokens {
  grid-column: 1 / -1;
  font-size: var(--kx-text-2xs);
  color: var(--kx-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
}

.ls-group__expand {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  padding: 2px 8px 2px 12px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  cursor: pointer;
  text-align: left;
  font-size: var(--kx-text-2xs);
  color: var(--kx-muted);
}

.ls-group__expand:hover {
  color: var(--kx-text);
  background: var(--kx-primary-soft);
}

.ls-group__sublist {
  margin: 0;
  padding: 0 4px 4px 16px;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 0;
}

.ls-group__subrow {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 2px 8px;
  padding: 2px 8px;
  border-radius: 6px;
  background: var(--kx-bg);
}

.ls-group__subrow .ls-group__name {
  font-size: var(--kx-text-2xs);
  color: var(--kx-muted);
}

.ls-group__subrow .ls-group__figures {
  font-size: var(--kx-text-2xs);
}

.ls-group__subrow .ls-group__figures b {
  font-weight: 500;
}

.ls-group__subrow .ls-group__share {
  opacity: 0.45;
}

.ls-group__empty {
  margin: 0;
  padding: 8px 12px;
  font-size: var(--kx-text-xs);
  color: var(--kx-muted);
}

@media (prefers-reduced-motion: reduce) {
  .ls-group__share,
  .ls-group__caret {
    transition: none;
  }
}
</style>
