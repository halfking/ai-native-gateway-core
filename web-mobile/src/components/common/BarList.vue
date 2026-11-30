<script setup lang="ts">
// BarList — 零依赖水平条形清单（top N 分布的统一渲染面）。
//
// 为什么抽组件：LiveView / HomeView / SessionAnalyticsView 各自手写了一份
// 「名称 + track/fill + 数值」的 bar-row（三家类名、截断策略、占比口径都不同）。
// 统一之后：
//   · 名称列沿用 HomeView 实测落定的「行首省略号」（direction: rtl +
//     text-align: left，把末尾版本号留住 —— §4.6.76 / D-IDENT-01）；
//   · 值与副值（成功率等）右对齐 tabular-nums；
//   · fill 宽度只接受 0..100 的百分数，越界在开发期炸出来（不让脏 share
//     画成 340% 宽的溢出条）。
import { computed } from 'vue'

export interface BarItem {
  label: string
  /** 主数值（右列展示的原始数，格式化由调用方完成） */
  valueText: string
  /** 条长百分数 0..100 */
  percent: number
  /** 可选副值（如成功率） */
  subText?: string
  /** 条色（CSS 颜色/token）；缺省主色 */
  tone?: string
}

const props = defineProps<{ items: BarItem[] }>()

function clamp(p: number, label: string): number {
  if (!Number.isFinite(p)) throw new Error(`BarList: item "${label}" percent must be finite, got ${p}`)
  if (p < 0 || p > 100) throw new Error(`BarList: item "${label}" percent out of 0..100, got ${p}`)
  return p
}

const normalized = computed(() => props.items.map((it) => ({ ...it, safePercent: clamp(it.percent, it.label) })))
</script>

<template>
  <div class="barlist">
    <div v-for="it in normalized" :key="it.label" class="barlist__row">
      <span class="barlist__name" :title="it.label">{{ it.label || '—' }}</span>
      <div class="barlist__track">
        <div class="barlist__fill" :style="{ width: `${Math.max(3, it.safePercent)}%`, background: it.tone || 'var(--app-primary)' }" />
      </div>
      <span class="barlist__value num">{{ it.valueText }}</span>
      <span v-if="it.subText !== undefined" class="barlist__sub num">{{ it.subText }}</span>
    </div>
  </div>
</template>

<style scoped>
.barlist {
  display: flex;
  flex-direction: column;
}

.barlist__row {
  display: flex;
  align-items: center;
  gap: var(--app-space-2);
  padding: var(--app-space-1) 0;
  font-size: 0.8125rem;
  /* R1-legacy: 非交互展示行（无 button/input，触控目标由所在卡片/按钮承担，
     HomeView / LiveView 既有 bar-row 同为 32px 档） */
  min-height: 32px;
}

.barlist__name {
  flex: 0 0 34%;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--app-text);
  /* ★ 行首省略号（§4.6.76 / D-IDENT-01，HomeView 同款）：把末尾的版本号留住。
     ⚠️ text-align: left 是必需的 —— 只写 direction: rtl 会把未截断短名整体右移。 */
  direction: rtl;
  text-align: left;
}

.barlist__track {
  flex: 1 1 auto;
  height: 8px;
  border-radius: var(--app-radius-pill);
  background: var(--app-surface-muted);
  overflow: hidden;
}

.barlist__fill {
  height: 100%;
  border-radius: var(--app-radius-pill);
  transition: width 0.25s ease;
}

.barlist__value {
  flex: 0 0 auto;
  min-width: 3.5em;
  text-align: right;
  font-size: 0.75rem;
  color: var(--app-text-secondary);
}

.barlist__sub {
  flex: 0 0 auto;
  min-width: 4em;
  text-align: right;
  font-size: 0.75rem;
  color: var(--app-text-muted);
}
</style>
