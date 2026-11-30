import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import BarList from './BarList.vue'

// 本仓既定口径（Sparkline.spec.ts 同款）：样式契约读源文件判 ——
// jsdom 不做布局，getComputedStyle 拿不到 direction 的实际效果。
const SRC = resolve(process.cwd(), 'src/components/common/BarList.vue')

function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, ' '))
    .split('\n')
    .map((l) => (/^\s*(\/\/|\*|\/\*)/.test(l) ? '' : l))
    .join('\n')
}

// BarList 契约护栏：
//   ① percent 必须落在 0..100（越界/非有限 ⇒ 抛错，不画溢出条）；
//   ② 每行渲染 name + fill 宽度 + 值；
//   ③ 小占比仍保 3% 可见宽度（Math.max(3, …) 的既有口径）；
//   ④ 行首省略号截断策略钉死（direction: rtl + text-align: left，§4.6.76）。

describe('BarList', () => {
  it('throws when percent is out of 0..100 or non-finite', () => {
    expect(() =>
      mount(BarList, { props: { items: [{ label: 'x', valueText: '1', percent: 140 }] } }),
    ).toThrow(/out of 0\.\.100/)
    expect(() =>
      mount(BarList, { props: { items: [{ label: 'y', valueText: '1', percent: Number.NaN }] } }),
    ).toThrow(/finite/)
  })

  it('renders one row per item with width style and value text', () => {
    const w = mount(BarList, {
      props: {
        items: [
          { label: 'model-a', valueText: '120', percent: 60 },
          { label: 'model-b', valueText: '80', percent: 40, subText: '99.1%' },
        ],
      },
    })
    const rows = w.findAll('.barlist__row')
    expect(rows).toHaveLength(2)
    const fills = w.findAll('.barlist__fill')
    expect(fills[0]?.attributes('style')).toContain('width: 60%')
    expect(fills[1]?.attributes('style')).toContain('width: 40%')
    expect(w.find('.barlist__sub').text()).toBe('99.1%')
    expect(rows[0]?.text()).toContain('120')
  })

  it('keeps tiny shares visible with the 3% floor', () => {
    const w = mount(BarList, { props: { items: [{ label: 'tiny', valueText: '1', percent: 0.5 }] } })
    expect(w.get('.barlist__fill').attributes('style')).toContain('width: 3%')
  })

  it('pins the tail-preserving truncation strategy (rtl + text-align left)', () => {
    const css = stripComments(readFileSync(SRC, 'utf8'))
    expect(css).toContain('direction: rtl')
    expect(css).toContain('text-align: left')
  })
})
