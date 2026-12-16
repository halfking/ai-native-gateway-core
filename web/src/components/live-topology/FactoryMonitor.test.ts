import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { expect, it } from 'vitest'
import en from '../../locales/en-US/liveTopology'
import { gatewayTrace } from '../../lib/gatewayTrace'
import FactoryMonitor from './FactoryMonitor.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: { liveTopology: en as never } } })
it('shows a confirmed limit without reporting a fictional check or a dispatch', async () => {
  const trace = gatewayTrace({ status: 'rate_limited', failure_stage: 'gateway', latency_ms: 0 }, [])
  const monitor = mount(FactoryMonitor, {
    props: { id: 'rejected', trace, selected: true },
    global: { plugins: [i18n] },
  })
  expect(monitor.text()).toContain(en.flow.limitedHere)
  expect(monitor.text()).toContain('0 ms')
  expect(monitor.findAll('.observed')).toHaveLength(0)
  expect(monitor.findAll('.blocked')).toHaveLength(1)
  await monitor.get('[data-step=throttle]').trigger('click')
  expect(monitor.emitted('inspect')).toEqual([['station:1']])
  await monitor.setProps({ cue: { id: 'rejected', station: 0, returning: true, stopped: false, retry: false } })
  expect(monitor.text()).toContain(en.flow.inbound)
  expect(monitor.text()).not.toContain(en.flow.outbound)
})
