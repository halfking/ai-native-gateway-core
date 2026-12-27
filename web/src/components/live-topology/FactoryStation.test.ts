import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { expect, it } from 'vitest'
import en from '../../locales/en-US/liveTopology'
import { gatewayTrace } from '../../lib/gatewayTrace'
import FactoryStation from './FactoryStation.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: { liveTopology: en as never } } })
it('reads the latest observed quantity, preserves zero, and separates upstream failure from a local alarm', async () => {
  const trace = gatewayTrace({ status: 'failure', failure_stage: 'upstream' }, [
    { action: 'node_enqueued', queue_depth: 7 }, { action: 'node_enqueued', queue_depth: 0 },
    { action: 'upstream_request' },
  ])
  const device = mount(FactoryStation, { props: { station: 'queue', trace }, global: { plugins: [i18n] } })
  expect(device.get('.reading').text()).toContain('0')
  await device.setProps({ station: 'access' })
  expect(device.find('.reading').exists()).toBe(false)
  await device.setProps({ station: 'upstream' })
  expect(device.get('.alarm').text()).toContain(en.filter.failure)
  const denied = gatewayTrace({ status: 'rate_limited', failure_stage: 'gateway' }, [])
  await device.setProps({ trace: denied })
  expect(device.find('.alarm').exists()).toBe(false)
  await device.setProps({ station: 'throttle' })
  expect(device.get('.alarm').text()).toContain(en.filter.rateLimited)
})

it('labels a monthly budget stop at the quota gate', () => {
  const trace = gatewayTrace({ status: 'rate_limited', error_kind: 'team_budget_exceeded' }, [])
  const device = mount(FactoryStation, { props: { station: 'throttle', trace }, global: { plugins: [i18n] } })
  expect(device.get('.alarm').text()).toContain(en.flow.budgetBlocked)
})

it('labels the local bypass using flattened SSE evidence', () => {
  const trace = gatewayTrace({}, [{ action: 'arrive', local_inference: 'true' }])
  const device = mount(FactoryStation, { props: { station: 'security', trace }, global: { plugins: [i18n] } })
  expect(device.get('.reading').text()).toMatch(/local/i)
  expect(device.classes()).not.toContain('observed')
})
