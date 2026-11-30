import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import TrendChart from './TrendChart.vue'

// TrendChart 契约护栏：
//   ① <2 个点 ⇒ 「数据不足」占位（不渲染误导性的单段直线）；
//   ② 全零序列 ⇒ 贴底直线（真实「无流量」形态），peak 标记不出现；
//   ③ 正常序列 ⇒ 面积 + 折线 + 峰值点 + 末点，刻度标签透传。

describe('TrendChart', () => {
  it('renders nothing (placeholder) with fewer than 2 points', () => {
    const w = mount(TrendChart, { props: { points: [5] } })
    expect(w.find('path').exists()).toBe(false)
    expect(w.find('circle').exists()).toBe(false)
  })

  it('renders a bottom-hugging line for an all-zero series without a peak marker', () => {
    const w = mount(TrendChart, { props: { points: [0, 0, 0, 0], height: 80 } })
    expect(w.findAll('path').length).toBeGreaterThanOrEqual(1)
    // 全零序列 peak 标记不出现（max=0 时 peak=null），只剩末点圆点
    const circles = w.findAll('circle')
    expect(circles.every((c) => !c.classes().includes('peak'))).toBe(true)
  })

  it('renders area + line + peak + end dot for a normal series', () => {
    const w = mount(TrendChart, {
      props: { points: [3, 7, 2, 9, 4], height: 90, endLabel: '9', startLabel: '10:00', finishLabel: '11:00' },
    })
    const paths = w.findAll('path')
    expect(paths.length).toBe(2) // area + line
    expect(w.findAll('circle').length).toBe(2) // peak + end
    expect(w.get('.trendchart__end').text()).toBe('9')
    const axis = w.get('.trendchart__axis').text()
    expect(axis).toContain('10:00')
    expect(axis).toContain('11:00')
  })
})
