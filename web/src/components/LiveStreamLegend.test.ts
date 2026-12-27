// LiveStreamLegend.test.ts — 探测图例（与 RequestTile 同一雷达 SVG、非 T 徽章）与
// 在途阶段图例（路由中／等大模型）的运行时 DOM 断言。
// L518（§7-3 同族面方案 0）收口：原 7 条整份 .vue 源码断言全部转运行时
// （mount 后点击展开图例，断言 SVG viewBox、无 T 徽章文案、阶段类名与文案）。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it } from 'vitest'
import LiveStreamLegend from './LiveStreamLegend.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': {
      dashboard: { liveStream: { legendButton: '图例' } },
      common: { terms: { status: '状态' } },
      liveTopology: {
        legend: { itemTitle: '{name}（{count}）{state}', highlightOn: '高亮中', highlightOff: '未高亮' },
      },
    },
  },
})

async function mountExpanded() {
  const w = mount(LiveStreamLegend, {
    props: {
      dimensionItems: [{ key: 'vendor-a', name: '供应商 A', count: 2 }],
      statusItems: [{ key: 'ok', name: '正常', count: 1 }],
      selectedLegends: new Set<string>(),
      dimensionLabel: '维度',
    },
    global: { plugins: [i18n] },
  })
  // 图例默认收拢，点开后才渲染图例行
  await w.find('.legend-toggle').trigger('click')
  return w
}

describe('LiveStreamLegend probe icon', () => {
  it('uses the same radar SVG as RequestTile instead of a T badge', async () => {
    const w = await mountExpanded()
    const probe = w.find('.legend-probe-icon')
    expect(probe.exists()).toBe(true)
    expect(probe.attributes('viewBox')).toBe('0 0 16 16')
    expect(w.find('.legend-probe-badge').text()).not.toContain('T')
    w.unmount()
  })

  it('documents routing vs llm in-flight stage markers', async () => {
    const w = await mountExpanded()
    expect(w.find('.legend-stage--routing').exists()).toBe(true)
    expect(w.find('.legend-stage--llm').exists()).toBe(true)
    expect(w.text()).toContain('路由中')
    expect(w.text()).toContain('等大模型')
    w.unmount()
  })
})
