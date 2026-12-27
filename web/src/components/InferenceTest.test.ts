import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { i18n } from '../i18n'
import { sessionPingCredential } from '../api/credential-monitor'
import InferenceTest from './InferenceTest.vue'
import InferenceResult from './InferenceResult.vue'

vi.mock('../api/credential-monitor', () => ({ sessionPingCredential: vi.fn() }))
const ping = vi.mocked(sessionPingCredential)
const global = { plugins: [i18n] }
const props = { credentialId: 41, model: 'vendor/raw', canEdit: true }
const response = { credential_id: 41, model: props.model, outbound_model: 'actual-id', status: 'error' as const,
  http_status: 429, latency_ms: 73, error: 'PRIVATE_BODY', tested_at: '2026-10-10T00:00:00Z' }

it('guards read-only, sends once and ignores stale responses', async () => {
  const w = mount(InferenceTest, { global, props: { ...props, canEdit: false } })
  await w.get('button').trigger('click')
  expect(ping).not.toHaveBeenCalled()
  await w.setProps({ canEdit: true })
  let finish!: (r: typeof response) => void
  ping.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  await w.get('button').trigger('click')
  await w.get('button').trigger('click')
  expect(ping).toHaveBeenCalledTimes(1)
  expect(ping).toHaveBeenCalledWith(41, props.model)
  await w.setProps({ credentialId: 42 })
  finish(response)
  await flushPromises()
  expect(w.find('output').exists()).toBe(false)
})

it('shows the same safe details for routed and pinned calls', async () => {
  const w = mount(InferenceTest, { global, props })
  ping.mockResolvedValueOnce(response)
  await w.get('button').trigger('click')
  await flushPromises()
  const route = mount(InferenceResult, { global, props: { result: {
    provider_name: 'Mock', success: false, outbound_model: response.outbound_model, probe_status: 429, latency_ms: 73, error: response.error,
  } } })
  for (const view of [w, route]) {
    const out = view.get('output').text()
    for (const part of [response.outbound_model, 'HTTP 429', '73ms']) expect(out).toContain(part)
    expect(out).not.toContain(response.error)
  }
  ping.mockRejectedValueOnce(new Error(response.error))
  await w.get('button').trigger('click')
  await flushPromises()
  expect(w.text()).not.toContain(response.error)
  expect(w.find('output').exists()).toBe(false)
})

it('releases the parent busy state when leaving a tab during a call', async () => {
  const busy = vi.fn()
  let finish!: (r: typeof response) => void
  ping.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  const w = mount(InferenceTest, { global, props: { ...props, onBusy: busy } })
  await w.get('button').trigger('click')
  expect(busy).toHaveBeenCalledWith(true)
  w.unmount()
  expect(busy).toHaveBeenLastCalledWith(false)
  finish(response)
  await flushPromises()
  expect(busy).toHaveBeenCalledTimes(2)
})
