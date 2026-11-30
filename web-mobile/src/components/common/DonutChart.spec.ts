import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import DonutChart from './DonutChart.vue'

// DonutChart 契约护栏（2026-11-30 移动端图表化轮）。
//
// 三条最要紧的判据（与 LiveView / SessionAnalytics / CostReconciliation 的
// 「不许假数据」红线同源）：
//   ① 全零切片 ⇒ 空态（灰环），**不渲染任何假比例**；
//   ② 负值/非有限值 ⇒ 当场抛错（脏数据画成反弓弧比崩溃更危险）；
//   ③ 正常切片 ⇒ 每个非零值有一段 path，0 值切片不产生弧段。

describe('DonutChart', () => {
  it('renders an empty grey ring (no fake arcs) when all slices are zero', () => {
    const w = mount(DonutChart, {
      props: {
        slices: [
          { label: 'A', value: 0, color: 'var(--app-success)' },
          { label: 'F', value: 0, color: 'var(--app-danger)' },
        ],
      },
    })
    expect(w.findAll('path')).toHaveLength(0)
    expect(w.find('circle').exists()).toBe(true)
  })

  it('throws on negative or non-finite slice values', () => {
    expect(() =>
      mount(DonutChart, { props: { slices: [{ label: 'bad', value: -1, color: 'red' }] } }),
    ).toThrow(/>= 0/)
    expect(() =>
      mount(DonutChart, { props: { slices: [{ label: 'nan', value: Number.NaN, color: 'red' }] } }),
    ).toThrow(/finite/)
  })

  it('renders one arc per non-zero slice and skips zero-value slices', () => {
    const w = mount(DonutChart, {
      props: {
        slices: [
          { label: 'A', value: 3, color: 'var(--app-success)' },
          { label: 'B', value: 0, color: 'var(--app-success)' },
          { label: 'C', value: 1, color: 'var(--app-warning)' },
        ],
      },
    })
    const arcs = w.findAll('path')
    expect(arcs).toHaveLength(2)
  })

  it('single non-zero slice renders a full ring (>=359deg special path)', () => {
    const w = mount(DonutChart, { props: { slices: [{ label: 'only', value: 7, color: 'blue' }] } })
    const d = w.get('path').attributes('d') ?? ''
    // 满环特判会画两个外弧 + 两个内弧（两条 A 命令 ×2）
    expect((d.match(/A/g) ?? []).length).toBeGreaterThanOrEqual(4)
  })

  it('exposes slice summary via aria-label', () => {
    const w = mount(DonutChart, {
      props: { slices: [{ label: 'A', value: 3, color: 'red' }, { label: 'F', value: 1, color: 'blue' }] },
    })
    expect(w.attributes('aria-label')).toContain('A 3')
    expect(w.attributes('aria-label')).toContain('F 1')
  })
})
