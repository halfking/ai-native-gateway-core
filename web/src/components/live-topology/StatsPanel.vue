<script setup lang="ts">
// StatsPanel.vue — 头部区间统计面板（2026-10-28 头部统计轮；2026-10-29 单一统计轮扩三组）
//
// owner 口径：所有统计放页面上部、可折叠展开；左下统计栏（TodaySummaryRail）
// 与下方 SSE 三块汇总（SummaryHeader）先后退役 —— **全页只有这一份统计**：
// 客户端 + 供应商 + 模型三组 + 总量行，区间 5分钟/1小时/当天。
// 客户端组的数据源与供应商/模型组不同（见 load 注释），口径行对用户说清。
//
// 区间口径（必须对用户说清，不许混）：
//   · 当天 = stats_usage_daily 日桶（providers-today / models-today 既有口径，
//     rollup 每小时重建 ⇒ 水位滞后 ≤1h，口径行显式展示）；
//   · 5 分钟 / 1 小时 = 同一端点 ?window= 直查 request_logs（实时、无 rollup
//     滞后）。★ 绝不从实时流（SSE）聚合短窗口：Redis 快照每泳道只留
//     LiveStreamLaneVisibleLimit=100 条，高峰期聚合出的「1 小时」系统性偏低
//     —— 把低估说成统计是本仓反复吃过的亏。
//
// 面板结构：
//   · 总量行（请求数/成功率/输入/输出/缓存/失败）**永远可见** —— 折叠只收
//     明细两组；把总账藏起来，面板就失去了「有地方显示所有请求数」的意义。
//   · 口径行以**响应自己的 window 字段**为准（数据说自己是什么口径），
//     不以当前选中的区间为准 —— 切换瞬间数据未到时不会把旧数据标成新口径。
//   · 明细两组与图、左右面板收敛到同一过滤子集（点行联动过滤）。
//
// 刷新节奏（2026-10-29 统计同步轮）：轮询是兜底（短窗口 30s / 日桶 60s，
// 且后台标签页跳过 tick），「新请求落地 ⇒ 统计同步」由 dataRevision
// （liveStreamStore.liveDataRevision）驱动：尾沿防抖 4s 合流突发，后台
// 标签页只记账、回前台补拉 —— 秒级同步且不给端点加突发压力。

import { useI18n } from 'vue-i18n'
import { CaretRight } from '@element-plus/icons-vue'
import { useLiveStats } from '../../composables/useLiveStats'

// 2026-12-21 /live 版面轮：数据口径与刷新逻辑抽到 useLiveStats（/live 拆分版面
// 与本组件共用同一份实现）。本组件保留原模板与 class / data-testid 契约，
// 继续服务 /live2 的 StageTreeStatsOverlay（统计收在全页浮层里）。
const props = defineProps<{
  /** 当前过滤的客户端身份键（空 = 不过滤）。面板与图收敛到同一子集。 */
  activeClient?: string
  /** 当前过滤的供应商 code（空 = 不过滤）。 */
  activeProvider?: string
  /** 当前过滤的模型 canonical 名（空 = 不过滤）。 */
  activeModel?: string
  /** 实时在途数（拓扑窗口口径，来自网关核心节点）——null/undefined = 未测量不显示。 */
  inFlight?: number | null
  /** 转发队列深度（未接线时 null —— 隐藏，不冒充 0）。 */
  queueDepth?: number | null
  /** 实时流数据修订号（liveStreamStore.liveDataRevision）：请求集合每变动
   *  一次 +1。2026-10-29 统计同步轮：统计是 DB 直查口径，此前只靠轮询 ⇒
   *  新请求进来图和面板立刻动、统计最多滞后一个轮询周期。现在 watch 本号
   *  触发**尾沿防抖**刷新 —— 突发合流成一次拉取，新数据落地后秒级同步。 */
  dataRevision?: number
}>()

const emit = defineEmits<{
  (e: 'select-client', key: string): void
  (e: 'select-provider', code: string): void
  (e: 'select-model', model: string): void
}>()

const { t } = useI18n()

const stats = useLiveStats({
  activeClient: () => props.activeClient,
  activeProvider: () => props.activeProvider,
  activeModel: () => props.activeModel,
  dataRevision: () => props.dataRevision,
})

const {
  interval,
  collapsed,
  groupOpen,
  toggleGroup,
  clientsFailed,
  providersFailed,
  modelsFailed,
  noteText,
  emptyText,
  totals,
  failureCount,
  successRateText,
  clientsUnavailable,
  providersUnavailable,
  modelsUnavailable,
  totalsDownText,
  clientItems,
  providerItems,
  modelItems,
  clientTotals,
  providerTotals,
  modelTotals,
  toggleModelProviders,
  modelProvidersExpanded,
  clientName,
  modelName,
  providerName,
  compactNumber,
  tokens,
  cacheSum,
  successRate,
  activeClient,
  activeProvider,
  activeModel,
} = stats
</script>

<template>
  <section class="stats" :class="{ 'is-collapsed': collapsed }" data-testid="stats-panel">
    <header class="stats__bar">
      <button
        type="button"
        class="stats__toggle"
        :aria-expanded="!collapsed"
        :aria-label="t(collapsed ? 'liveTopology.stats.expand' : 'liveTopology.stats.collapse')"
        data-testid="stats-toggle"
        @click="collapsed = !collapsed"
      >
        <CaretRight class="stats__caret" :class="{ 'is-open': !collapsed }" aria-hidden="true" />
        <span class="stats__title">{{ t('liveTopology.stats.title') }}</span>
      </button>

      <select
        v-model="interval"
        class="stats__interval"
        :aria-label="t('liveTopology.stats.intervalLabel')"
        data-testid="stats-interval"
      >
        <option value="5m">{{ t('liveTopology.stats.interval5m') }}</option>
        <option value="1h">{{ t('liveTopology.stats.interval1h') }}</option>
        <option value="day">{{ t('liveTopology.stats.intervalDay') }}</option>
      </select>

      <!-- 总量行常驻（折叠也可见）：请求数 / 成功率 / 输入 / 输出 / 缓存 / 失败 -->
      <div v-if="providersUnavailable" class="stats__totals stats__totals--down" data-testid="stats-totals-down">
        {{ totalsDownText }}
      </div>
      <div v-else-if="totals" class="stats__totals" data-testid="stats-totals">
        <span class="stats__metric">
          <i>{{ t('liveTopology.stats.requests') }}</i>
          <b>{{ compactNumber(totals.requests) }}</b>
        </span>
        <span class="stats__metric">
          <i>{{ t('liveTopology.stats.successRate') }}</i>
          <b>{{ successRateText }}</b>
        </span>
        <span class="stats__metric">
          <i>{{ t('liveTopology.stats.inputTokens') }}</i>
          <b>{{ tokens(totals.prompt_tokens) }}</b>
        </span>
        <span class="stats__metric">
          <i>{{ t('liveTopology.stats.outputTokens') }}</i>
          <b>{{ tokens(totals.completion_tokens) }}</b>
        </span>
        <span class="stats__metric">
          <i>{{ t('liveTopology.rail.cache') }}</i>
          <b>{{ tokens(cacheSum(totals)) }}</b>
        </span>
        <span class="stats__metric">
          <i>{{ t('liveTopology.stats.failures') }}</i>
          <b>{{ compactNumber(failureCount) }}</b>
        </span>
        <!-- 实时流程状态（网关核心窗口口径）：左栏明细/图看得到「正在发生」，
             DB 统计永远只看得到「已记账」——两个观测层在这里并排。 -->
        <template v-if="typeof inFlight === 'number'">
          <span class="stats__live-divider" aria-hidden="true" />
          <span class="stats__metric stats__metric--live" data-testid="stats-inflight">
            <i>{{ t('liveTopology.stats.inFlight') }}</i>
            <b>{{ compactNumber(inFlight) }}</b>
          </span>
          <span v-if="typeof queueDepth === 'number'" class="stats__metric stats__metric--live" data-testid="stats-queue">
            <i>{{ t('liveTopology.stats.queue') }}</i>
            <b>{{ compactNumber(queueDepth) }}</b>
          </span>
        </template>
      </div>
    </header>

    <template v-if="!collapsed">
      <p v-if="noteText" class="stats__note" data-testid="stats-note">{{ noteText }}</p>

      <div class="stats__groups">
        <!-- ── 客户端组（2026-10-29 单一统计轮：原 SSE 三块汇总的 clients 维度并入）── -->
        <section class="stats__group" data-testid="stats-group-clients">
          <button
            type="button"
            class="stats__group-head"
            :aria-expanded="groupOpen.clients"
            :aria-label="t('liveTopology.rail.toggle', { group: t('liveTopology.summary.clients') })"
            @click="toggleGroup('clients')"
          >
            <CaretRight class="stats__caret stats__caret--sub" :class="{ 'is-open': groupOpen.clients }" aria-hidden="true" />
            <span class="stats__group-title">{{ t('liveTopology.summary.clients') }}</span>
            <span v-if="!clientsUnavailable" class="stats__group-sum">
              {{ compactNumber(clientTotals.requests) }} · {{ tokens(clientTotals.total_tokens) }} ·
              {{ t('liveTopology.rail.cache') }} {{ compactNumber(clientTotals.cache_read_tokens + clientTotals.cache_write_tokens) }}
            </span>
          </button>

          <p v-if="clientsUnavailable" class="stats__group-down">
            {{ clientsFailed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded') }}
          </p>
          <template v-else-if="groupOpen.clients">
            <ul v-if="clientItems.length" class="stats__list">
              <li
                v-for="item in clientItems"
                :key="item.client_key"
                class="stats__row"
                :class="{ 'is-active': activeClient === item.client_key, 'is-unknown': item.client_key === 'unknown' }"
              >
                <button type="button" class="stats__row-btn" @click="emit('select-client', item.client_key)">
                  <span class="stats__name">{{ clientName(item.client_key) }}</span>
                  <span class="stats__figures">
                    <b>{{ compactNumber(item.requests) }}</b>
                    <i>{{ successRate(item) }}</i>
                  </span>
                  <span class="stats__share" :style="{ width: `${Math.round((item.share || 0) * 100)}%` }" />
                  <span class="stats__tokens">
                    {{ tokens(item.total_tokens) }}<template v-if="cacheSum(item)"> · {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(item)) }}</template>
                  </span>
                </button>
              </li>
            </ul>
            <p v-else class="stats__empty">{{ emptyText }}</p>
          </template>
        </section>

        <!-- ── 供应商组 ─────────────────────────────────────────── -->
        <section class="stats__group" data-testid="stats-group-providers">
          <button
            type="button"
            class="stats__group-head"
            :aria-expanded="groupOpen.providers"
            :aria-label="t('liveTopology.rail.toggle', { group: t('liveTopology.rail.providerGroup') })"
            @click="toggleGroup('providers')"
          >
            <CaretRight class="stats__caret stats__caret--sub" :class="{ 'is-open': groupOpen.providers }" aria-hidden="true" />
            <span class="stats__group-title">{{ t('liveTopology.rail.providerGroup') }}</span>
            <span v-if="!providersUnavailable && providerTotals" class="stats__group-sum">
              {{ compactNumber(providerTotals.requests) }} · {{ tokens(providerTotals.total_tokens) }} ·
              {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(providerTotals)) }}
            </span>
          </button>

          <p v-if="providersUnavailable" class="stats__group-down">
            {{ providersFailed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded') }}
          </p>
          <template v-else-if="groupOpen.providers">
            <ul v-if="providerItems.length" class="stats__list">
              <li
                v-for="item in providerItems"
                :key="item.provider_id || item.catalog_code"
                class="stats__row"
                :class="{ 'is-active': activeProvider === item.catalog_code, 'is-unknown': !item.known }"
              >
                <button type="button" class="stats__row-btn" @click="emit('select-provider', item.catalog_code)">
                  <span class="stats__name">
                    {{ item.display_name || item.catalog_code || t('liveTopology.rail.unknownProvider') }}
                  </span>
                  <span class="stats__figures">
                    <b>{{ compactNumber(item.requests) }}</b>
                    <i>{{ successRate(item) }}</i>
                  </span>
                  <span class="stats__share" :style="{ width: `${Math.round((item.share || 0) * 100)}%` }" />
                  <span class="stats__tokens">
                    {{ tokens(item.total_tokens) }}<template v-if="cacheSum(item)"> · {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(item)) }}</template>
                  </span>
                </button>
              </li>
            </ul>
            <p v-else class="stats__empty">{{ emptyText }}</p>
          </template>
        </section>

        <!-- ── 模型组 ───────────────────────────────────────────── -->
        <section class="stats__group" data-testid="stats-group-models">
          <button
            type="button"
            class="stats__group-head"
            :aria-expanded="groupOpen.models"
            :aria-label="t('liveTopology.rail.toggle', { group: t('liveTopology.rail.modelGroup') })"
            @click="toggleGroup('models')"
          >
            <CaretRight class="stats__caret stats__caret--sub" :class="{ 'is-open': groupOpen.models }" aria-hidden="true" />
            <span class="stats__group-title">{{ t('liveTopology.rail.modelGroup') }}</span>
            <span v-if="!modelsUnavailable" class="stats__group-sum">
              {{ compactNumber(modelTotals.requests) }} · {{ tokens(modelTotals.total_tokens) }} ·
              {{ t('liveTopology.rail.cache') }} {{ compactNumber(modelTotals.cache_read_tokens + modelTotals.cache_write_tokens) }}
            </span>
          </button>

          <p v-if="modelsUnavailable" class="stats__group-down">
            {{ modelsFailed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded') }}
          </p>
          <template v-else-if="groupOpen.models">
            <ul v-if="modelItems.length" class="stats__list">
              <li
                v-for="item in modelItems"
                :key="item.canonical_id || item.raw_model_name"
                class="stats__row"
                :class="{ 'is-active': activeModel === modelName(item) }"
              >
                <button type="button" class="stats__row-btn" @click="emit('select-model', modelName(item))">
                  <span class="stats__name">{{ modelName(item) }}</span>
                  <span class="stats__figures">
                    <b>{{ compactNumber(item.requests) }}</b>
                    <i>{{ successRate(item) }}</i>
                  </span>
                  <span class="stats__share" :style="{ width: `${Math.round((item.share || 0) * 100)}%` }" />
                  <span class="stats__tokens">
                    {{ tokens(item.total_tokens) }}<template v-if="cacheSum(item)"> · {{ t('liveTopology.rail.cache') }} {{ compactNumber(cacheSum(item)) }}</template>
                  </span>
                </button>
                <!-- 行内供应商展开（仅 day 区间有子行）：该模型在哪些供应商上
                     各跑了多少。展开钮与选行钮分开：展开不触发图过滤。 -->
                <button
                  v-if="item.providers?.length"
                  type="button"
                  class="stats__expand"
                  :aria-expanded="modelProvidersExpanded(item)"
                  :aria-label="t('liveTopology.rail.toggleProviders', { model: modelName(item) })"
                  data-testid="stats-model-expand"
                  @click.stop="toggleModelProviders(item)"
                >
                  <CaretRight class="stats__caret stats__caret--leaf" :class="{ 'is-open': modelProvidersExpanded(item) }" aria-hidden="true" />
                  {{ t('liveTopology.rail.providersCount', { n: item.providers.length }) }}
                </button>
                <ul v-if="item.providers?.length && modelProvidersExpanded(item)" class="stats__sublist" data-testid="stats-model-providers">
                  <li
                    v-for="sub in item.providers"
                    :key="sub.provider_id || sub.catalog_code"
                    class="stats__subrow"
                    :class="{ 'is-unknown': !sub.known }"
                  >
                    <span class="stats__name">{{ providerName(sub) }}</span>
                    <span class="stats__figures">
                      <b>{{ compactNumber(sub.requests) }}</b>
                      <i>{{ successRate(sub) }}</i>
                    </span>
                    <span class="stats__share" :style="{ width: `${Math.round((sub.share || 0) * 100)}%` }" />
                    <span class="stats__tokens">{{ Math.round((sub.share || 0) * 100) }}%</span>
                  </li>
                </ul>
              </li>
            </ul>
            <p v-else class="stats__empty">{{ emptyText }}</p>
          </template>
        </section>
      </div>
    </template>
  </section>
</template>

<style scoped>
.stats {
  padding: 4px 8px 8px;
  border: 1px solid var(--kx-border);
  border-radius: 10px;
  background: var(--kx-surface);
}

.stats__bar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

/* 折叠开关（caret + 标题一个按钮）；窗口区间选择独占其余空间。 */
.stats__toggle {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 4px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  cursor: pointer;
  color: inherit;
  flex: none;
}

.stats__toggle:hover {
  background: var(--kx-primary-soft);
}

.stats__title {
  font-size: var(--kx-font-md, 14px);
  font-weight: 600;
  color: var(--kx-text);
}

.stats__interval {
  /* 全局 select { width: 100% }（style.css 浏览器表面轮）会把表单控件撑满
     父容器 —— 头部这里必须收回内容宽（与过滤栏 select 的 max-width 同款修法）。 */
  width: auto;
  min-width: 72px;
  padding: 0 4px;
  height: 24px;
  border: 1px solid var(--kx-border);
  border-radius: 6px;
  background: var(--kx-surface);
  color: var(--kx-text);
  font-size: 11px;
  flex: none;
}

/* SVG 图标必须显式尺寸（裸 svg 按包含块宽度渲染会撑爆布局）。 */
.stats__caret {
  flex: none;
  color: var(--kx-muted);
  transform: rotate(0deg);
  transition: transform 0.15s var(--kx-motion-ease-out);
}

.stats__caret.is-open {
  transform: rotate(90deg);
}

.stats__caret > svg {
  width: 12px;
  height: 12px;
}

.stats__caret--leaf > svg {
  width: 10px;
  height: 10px;
}

/* 总量行：一个指标 = 标签 + 数值；窄屏换行不截断（总账不容许被裁）。 */
.stats__totals {
  display: flex;
  align-items: baseline;
  gap: 4px 12px;
  flex: 1;
  min-width: 0;
  flex-wrap: wrap;
  font-variant-numeric: tabular-nums;
}

.stats__totals--down {
  font-size: var(--kx-font-sm, 12px);
  color: var(--kx-warning);
}

.stats__metric {
  display: inline-flex;
  align-items: baseline;
  gap: 3px;
  white-space: nowrap;
}

.stats__metric i {
  font-size: 11px;
  font-style: normal;
  color: var(--kx-muted);
}

.stats__metric b {
  font-size: var(--kx-font-sm, 12px);
  font-weight: 600;
  color: var(--kx-text);
}

/* 实时流程状态（在途/排队）与 DB 记账指标的分隔：细竖线。 */
.stats__live-divider {
  align-self: stretch;
  width: 1px;
  background: var(--kx-border);
  flex: none;
}

/* 在途/排队的数值用主色：它们是「正在发生的流程」——与「已记账」的
   DB 指标在视觉上分层（文本色不算装饰性着色，第 21 轮判据不管文本）。 */
.stats__metric--live b {
  color: var(--kx-primary);
}

.stats__note {
  margin: 4px 0 0;
  font-size: 11px;
  color: var(--kx-muted);
}

/* 明细两组：桌面并排、窄屏单列（断点白名单 768）。 */
.stats__groups {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 4px 16px;
  margin-top: 4px;
}

@media (min-width: 768px) {
  .stats__groups {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

.stats__group {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.stats__group-head {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  padding: 2px 4px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: inherit;
  flex: none;
}

.stats__group-head:hover {
  background: var(--kx-primary-soft);
}

.stats__group-title {
  flex: none;
  font-size: var(--kx-font-sm, 12px);
  font-weight: 600;
  color: var(--kx-text);
}

/* 组头合计（折叠态也可见的「即时汇总」）：请求 · token · 缓存 */
.stats__group-sum {
  flex: 1;
  min-width: 0;
  font-size: 11px;
  color: var(--kx-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
}

.stats__group-down {
  margin: 0;
  padding: 4px 8px;
  border-radius: 8px;
  font-size: var(--kx-font-sm, 12px);
  color: var(--kx-warning);
  background: var(--kx-warning-soft);
}

.stats__list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  /* 三组默认全展开时必须限高：14 行 × 两行文本会把面板撑到两千多像素
     （2026-10-29 生产实测 2660px，拓扑被推出视口）——「所有统计可见」
     与「节约头部空间」的平衡点 = 组内滚动（旧左下栏同款手法）。 */
  max-height: 240px;
  overflow-y: auto;
}

.stats__row-btn {
  display: grid;
  grid-template-columns: 1fr auto;
  gap: 2px 4px;
  width: 100%;
  padding: 3px 4px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: inherit;
}

.stats__row-btn:hover,
.stats__row.is-active .stats__row-btn {
  background: var(--kx-primary-soft);
}

.stats__name {
  font-size: var(--kx-font-sm, 12px);
  color: var(--kx-text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.stats__row.is-unknown .stats__name {
  color: var(--kx-muted);
}

.stats__figures {
  display: flex;
  gap: 4px;
  font-size: var(--kx-font-sm, 12px);
  color: var(--kx-text);
}

.stats__figures i {
  color: var(--kx-muted);
  font-style: normal;
}

.stats__share {
  grid-column: 1 / -1;
  height: 3px;
  border-radius: 2px;
  background: var(--kx-primary);
  opacity: 0.65;
  /* 轮询刷新时占比条平滑移动（width 是数据编码 ⇒ 已在
     design-motion-decisions.json 的 layoutDriven 登记，key =
     components/live-topology/StatsPanel.vue|.stats__share|width）。
     ★ 2026-10-30 r1050 轮订正：★ 这条注释此前**声称已登记但裁决簿里没有** ⇒
     ★ ★ 注释里的「已登记」也是会过期的断言 ⇒ 本轮补登记并把 key 写进注释，
     ★ ★ 让「注释声称」与「裁决簿实有」逐字对应（★ 便于下一个人核对）。 */
  transition: width 0.4s var(--kx-motion-ease-out);
}

.stats__tokens {
  grid-column: 1 / -1;
  font-size: 11px;
  color: var(--kx-muted);
  font-variant-numeric: tabular-nums;
}

/* ── 模型行内供应商展开（day 区间）───────────────────────────────── */
.stats__expand {
  display: flex;
  align-items: center;
  gap: 3px;
  width: 100%;
  padding: 1px 4px 1px 12px;
  border: 0;
  background: transparent;
  cursor: pointer;
  text-align: left;
  font-size: 11px;
  color: var(--kx-muted);
}

.stats__expand:hover {
  color: var(--kx-text);
  background: var(--kx-primary-soft);
}

.stats__sublist {
  margin: 0;
  padding: 0 0 2px 12px;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.stats__subrow {
  display: grid;
  grid-template-columns: 1fr auto;
  gap: 1px 4px;
  padding: 2px 4px;
  border-left: 2px solid var(--kx-border);
  border-radius: 0 6px 6px 0;
}

.stats__subrow .stats__name {
  font-size: 11px;
  color: var(--kx-muted);
}

.stats__subrow .stats__figures {
  font-size: 11px;
}

.stats__subrow .stats__figures b {
  font-weight: 500;
}

.stats__subrow .stats__share {
  height: 2px;
  opacity: 0.45;
}

.stats__empty {
  margin: 0;
  font-size: var(--kx-font-sm, 12px);
  color: var(--kx-muted);
}

@media (prefers-reduced-motion: reduce) {
  .stats__share,
  .stats__caret {
    transition: none;
  }
}
</style>
