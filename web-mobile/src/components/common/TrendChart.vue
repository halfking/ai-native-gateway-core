<script setup lang="ts">
// TrendChart — 带基线的面积趋势图（零依赖 SVG，Sparkline 的加档版）。
//
// 与 Sparkline 的分工：
//   · Sparkline：HomeView 卡片里的迷你线，无刻度、无 hover、随卡片伸缩；
//   · TrendChart：LiveView「窗口趋势」这类**要看读数**的场景 ——
//     底部刻度（首/末桶时间）、峰值标记、末点数值徽标。
//
// 契约：
//   · points.length < 2 ⇒ 渲染「数据不足」占位（一行两个点画不出趋势，
//     显示空轨道比渲染一条误导性的直线诚实）；
//   · 全零序列（max=0）⇒ 贴底直线 + 「无流量」由调用方文案承担；
//   · y 缩放以 max 为基准（不从 min 起）：用量趋势的「贴零抖动」是真实形态，
//     从 min 起会把小波动放大成大开大合的假象。
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    points: number[]
    height?: number
    tone?: string
    /** 末点数值徽标（已格式化的文本；空串 = 不显示） */
    endLabel?: string
    /** 首桶时刻（左下角刻度） */
    startLabel?: string
    /** 末桶时刻（右下角刻度） */
    finishLabel?: string
  }>(),
  { height: 96, tone: 'var(--app-primary)', endLabel: '', startLabel: '', finishLabel: '' },
)

const W = 320 // viewBox 宽（preserveAspectRatio=none 拉伸，与 Sparkline 同口径）
const PAD_TOP = 10
const PAD_BOTTOM = 6

const hasTrend = computed(() => props.points.length >= 2)
const maxVal = computed(() => Math.max(...props.points, 0))

const linePath = computed<string>(() => {
  const pts = props.points
  if (!hasTrend.value) return ''
  const max = maxVal.value || 1
  const span = W / (pts.length - 1)
  const h = props.height - PAD_TOP - PAD_BOTTOM
  return pts
    .map((v, i) => {
      const x = i * span
      // max=0 ⇒ 全部贴底（h 区域底），是真实的「无流量」形态
      const y = PAD_TOP + h - (max === 0 ? 0 : (v / max) * (h - 4))
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`
    })
    .join(' ')
})

const areaPath = computed<string>(() => {
  if (!linePath.value) return ''
  const h = props.height - PAD_BOTTOM
  return `${linePath.value} L${W} ${h} L0 ${h} Z`
})

/** 峰值点坐标（用于标记）。 */
const peak = computed<{ x: number; y: number } | null>(() => {
  const pts = props.points
  if (!hasTrend.value) return null
  let idx = 0
  for (let i = 1; i < pts.length; i += 1) {
    const cur = pts[i]
    if (cur !== undefined && cur > (pts[idx] ?? 0)) idx = i
  }
  const max = maxVal.value || 1
  if (max === 0) return null
  const span = W / (pts.length - 1)
  const h = props.height - PAD_TOP - PAD_BOTTOM
  return { x: idx * span, y: PAD_TOP + h - ((pts[idx] ?? 0) / max) * (h - 4) }
})

const endPoint = computed<{ x: number; y: number } | null>(() => {
  if (!hasTrend.value) return null
  const pts = props.points
  const max = maxVal.value || 1
  const h = props.height - PAD_TOP - PAD_BOTTOM
  const last = pts[pts.length - 1] ?? 0
  return { x: W, y: PAD_TOP + h - (max === 0 ? 0 : (last / max) * (h - 4)) }
})
</script>

<template>
  <div class="trendchart">
    <div v-if="endLabel" class="trendchart__end num">{{ endLabel }}</div>
    <svg :height="height" :viewBox="`0 0 ${W} ${height}`" preserveAspectRatio="none" class="trendchart__svg" aria-hidden="true">
      <path v-if="areaPath" :d="areaPath" :fill="tone" opacity="0.12" />
      <path
        v-if="linePath"
        :d="linePath"
        fill="none"
        :stroke="tone"
        stroke-width="1.8"
        stroke-linecap="round"
        stroke-linejoin="round"
        vector-effect="non-scaling-stroke"
      />
      <circle v-if="peak" :cx="peak.x" :cy="peak.y" r="3" :fill="tone" stroke="var(--app-surface)" stroke-width="1.5" vector-effect="non-scaling-stroke" />
      <circle v-if="endPoint" :cx="endPoint.x - 2" :cy="endPoint.y" r="2.5" :fill="tone" />
    </svg>
    <div v-if="startLabel || finishLabel" class="trendchart__axis">
      <span class="num">{{ startLabel }}</span>
      <span class="num">{{ finishLabel }}</span>
    </div>
  </div>
</template>

<style scoped>
.trendchart {
  position: relative;
}

.trendchart__svg {
  display: block;
  width: 100%;
}

.trendchart__end {
  position: absolute;
  top: 0;
  right: 0;
  padding: 2px 8px;
  border-radius: var(--app-radius-pill);
  background: color-mix(in srgb, var(--app-primary) 10%, var(--app-surface));
  color: var(--app-primary);
  font-size: 0.6875rem;
  font-weight: 600;
}

.trendchart__axis {
  display: flex;
  justify-content: space-between;
  margin-top: 2px;
  font-size: 0.6875rem;
  color: var(--app-text-muted);
}
</style>
