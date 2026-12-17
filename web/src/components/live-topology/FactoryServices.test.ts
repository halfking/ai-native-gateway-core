import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { PerspectiveCamera } from 'three'
import { flowLayout } from '../../lib/liveFlow'
import { buildTopology } from '../../lib/liveTopologyGraph'
import { projectScene } from '../../lib/flowProjection'
import { createSpace, defaultView } from '../../lib/flowSpace'
import { serviceKeys } from '../../lib/factoryServices'
import liveTopology from '../../locales/zh-CN/liveTopology'
import FactoryServices from './FactoryServices.vue'

describe('service models and connection targets', () => {
  it('positions the controls on the projected models, opens by wire and keyboard, and follows the camera', async () => {
    const data = flowLayout(buildTopology({ requests: [], nodes: [], now: 1, windowMs: 1000 }), 1230, 405)
    const space = createSpace(data)
    const view = defaultView()
    const frame = () => projectScene(new PerspectiveCamera(), space, data, view)
    const projection = frame()
    const rows = serviceKeys.map(key => ({ key, active: false, count: 3, metric: 'linked' }))
    const i18n = createI18n({ legacy: false, locale: 'zh-CN', messages: { 'zh-CN': { liveTopology: liveTopology as never } } })
    const wrapper = mount(FactoryServices, { props: { rows, projection }, global: { plugins: [i18n] } })
    expect(wrapper.findAll('[data-service-wire]')).toHaveLength(5)
    for (const key of serviceKeys) {
      const pin = wrapper.get('[data-service=' + key + ']')
      const spot = projection.anchors.get('service:' + key)!
      expect((pin.element as HTMLElement).style.left).toBe(spot.x + 'px')
      const wire = wrapper.get('[data-service-wire=' + key + ']')
      expect(wire.attributes('d')).toEqual(projection.paths.get('service:' + key))
      await wire.trigger('mouseenter')
      expect(wire.classes()).not.toContain('lit')
      expect(wrapper.find('path.lit[aria-hidden=true]').exists()).toBe(true)
      await wire.trigger('mouseleave')
      await wire.trigger('click')
      await wire.trigger('keydown', { key: 'Enter' })
      await pin.trigger('click')
      expect(wrapper.emitted('inspect')?.slice(-3)).toEqual([[key], [key], [key]])
    }
    view.yaw += .32
    const before = wrapper.get('[data-service=probe]').attributes('style')
    await wrapper.setProps({ projection: frame() })
    expect(wrapper.get('[data-service=probe]').attributes('style')).not.toEqual(before)
    await wrapper.setProps({ projection: undefined })
    expect(wrapper.findAll('[data-service-wire]')).toHaveLength(0)
    expect(wrapper.findAll('[data-service]')).toHaveLength(5)
    wrapper.unmount()
  })
})
