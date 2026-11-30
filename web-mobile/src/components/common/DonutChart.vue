<script setup lang="ts">
// DonutChart — 零依赖 SVG 环形图（与 Sparkline 同一族：移动端快查不引图表库）。
//
// 为什么自己写：web 端用 echarts/v-echarts，但移动端的图表面只有
// 「健康等级 5 档分布」「对账差额占比」「模型 share」这类 ≤8 片的小圆环 ——
// 为它们引一个 ~1MB 的库换不来可读性收益，且 i18n / 主题 token 都要再桥一层。
//
// 契约：
//   · slices 的 value 求和为 0 ⇒ 渲染整环灰色「无数据」态，**不渲染假比例**。
//   · slice 为负值 ⇒ 直接抛错（调用方在拿到脏数据时就该失败，不能静默画歪）。
//   · 颜色由调用方传 token（如 var(--app-success) 等），组件不内置业务配色 ——
//     与 theme.spec.ts 的「四状态色钉死」同守一条：业务语义色只在视图层定。
//   · a11y：整图 aria-hidden，语义（「A 3 / B 2 …」）由调用方的图例列表承担。
import { computed } from 'vue'

export interface DonutSlice {
  label: string
  value: number
  /** CSS 颜色（通常是 app 的语义色 token） */
  color: string
}

const props = withDefaults(
  defineProps<{
    slices: DonutSlice[]
    /** 环粗占半径比例（0..1）；0.28 ≈ 常见 donut 观感 */
    thickness?: number
    size?: number
  }>(),
  { thickness: 0.28, size: 132 },
)

const RADIUS = 54 // viewBox 120×120，中心 60,60，留 6px 描边余量
const CENTER = 60

// ★ 运行时防御：负值在环形图上没有意义（会画成反弓弧），必须当场炸出来。
for (const s of props.slices) {
  if (!Number.isFinite(s.value) || s.value < 0) {
    throw new Error(`DonutChart: slice "${s.label}" value must be a finite number >= 0, got ${s.value}`)
  }
}

const total = computed(() => props.slices.reduce((sum, s) => sum + s.value, 0))

/** 空数据态：整环灰底 + 调用方文案，不渲染任何「0% 也算一片」的假象。 */
const isEmpty = computed(() => total.value <= 0)

/**
 * 弧段路径。从 12 点方向顺时针；每段留 2° 间隙（同一 token 色相邻段
 * 在浅色主题下会糊成一块，间隙是区分度最低成本的做法）。
 * ⚠️ 单片占满（360°-gap）时 arc 退化 —— 用「两段 180° 拼环」特判。
 */
const arcs = computed(() => {
  if (isEmpty.value) return []
  const gapDeg = props.slices.length > 1 ? 2.4 : 0
  const usable = 360 - gapDeg * props.slices.length
  let cursor = -90 // 12 点起
  const out: Array<{ d: string; color: string; label: string }> = []
  for (const s of props.slices) {
    if (s.value <= 0) continue
    const sweep = (s.value / total.value) * usable
    const startDeg = cursor + gapDeg / 2
    const endDeg = startDeg + sweep
    out.push({ d: donutArc(CENTER, CENTER, RADIUS, startDeg, endDeg, props.thickness), color: s.color, label: s.label })
    cursor = endDeg
  }
  return out
})

function polar(cx: number, cy: number, r: number, deg: number): [number, number] {
  const rad = (deg * Math.PI) / 180
  return [cx + r * Math.cos(rad), cy + r * Math.sin(rad)]
}

/** 环段路径：外弧 → 内弧（反向）→ 闭合。>180° 时 large-arc=1。 */
function donutArc(cx: number, cy: number, r: number, a0: number, a1: number, thickness: number): string {
  const sweep = a1 - a0
  if (sweep >= 359.999) {
    // 满环：两个半环拼成一个（单条 arc 无法画 360°）
    const mid = a0 + 180
    const [x0, y0] = polar(cx, cy, r, a0)
    const [xm, ym] = polar(cx, cy, r, mid)
    const ri = r * (1 - thickness)
    return [
      `M${x0.toFixed(2)} ${y0.toFixed(2)}`,
      `A${r} ${r} 0 0 1 ${xm.toFixed(2)} ${ym.toFixed(2)}`,
      `A${r} ${r} 0 0 1 ${x0.toFixed(2)} ${y0.toFixed(2)}`,
      `M${cx + ri} ${cy}`,
      `A${ri} ${ri} 0 0 0 ${cx - ri} ${cy}`,
      `A${ri} ${ri} 0 0 0 ${cx + ri} ${cy}`,
      'Z',
    ].join(' ')
  }
  const large = sweep > 180 ? 1 : 0
  const ri = r * (1 - thickness)
  const [x0, y0] = polar(cx, cy, r, a0)
  const [x1, y1] = polar(cx, cy, r, a1)
  const [xi1, yi1] = polar(cx, cy, ri, a1)
  const [xi0, yi0] = polar(cx, cy, ri, a0)
  return [
    `M${x0.toFixed(2)} ${y0.toFixed(2)}`,
    `A${r} ${r} 0 ${large} 1 ${x1.toFixed(2)} ${y1.toFixed(2)}`,
    `L${xi1.toFixed(2)} ${yi1.toFixed(2)}`,
    `A${ri} ${ri} 0 ${large} 0 ${xi0.toFixed(2)} ${yi0.toFixed(2)}`,
    'Z',
  ].join(' ')
}
</script>

<template>
  <div class="donut" role="img" :aria-label="slices.map((s) => `${s.label} ${s.value}`).join(', ')">
    <svg :width="size" :height="size" viewBox="0 0 120 120" class="donut__svg" aria-hidden="true">
      <circle v-if="isEmpty" :cx="CENTER" :cy="CENTER" :r="RADIUS * (1 - thickness / 2)" fill="none" stroke="var(--app-surface-muted)" :stroke-width="RADIUS * thickness" />
      <path v-for="(a, i) in arcs" :key="i" :d="a.d" :fill="a.color" />
    </svg>
    <div class="donut__center">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.donut {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.donut__svg {
  display: block;
}

.donut__center {
  position: absolute;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  pointer-events: none;
}
</style>
