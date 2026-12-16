import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { getMemoraStatus } from '../../api/memora'
import { isSuperAdmin } from '../../store'
import MemoraQueue from './MemoraQueue.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../api/memora', () => ({ getMemoraStatus: vi.fn() }))
vi.mock('../../store', () => ({ isSuperAdmin: vi.fn() }))
enableAutoUnmount(afterEach)
afterEach(() => { vi.useRealTimers() })

const read = vi.mocked(getMemoraStatus)
const status = { enabled: true, connected: true, base_url: 'private-url', last_error: 'private-error' }
const sink = { queue_len: 0, queue_cap: 64, enqueued: 23, dropped: 0, errored: 2, processed: 999,
  consecutive_errors: 0, last_error: 'private-cause', last_error_at: null }
beforeEach(() => {
  read.mockReset()
  vi.mocked(isSuperAdmin).mockReturnValue(true)
})

it('does not request or display instance health without super admin access', () => {
  vi.mocked(isSuperAdmin).mockReturnValue(false)
  expect(mount(MemoraQueue).find('[data-memora-queue]').exists()).toBe(false)
  expect(read).not.toHaveBeenCalled()
})

it.each([
  [{ ...status, enabled: false, sink }, 'disabled'],
  [{ ...status, connected: false }, 'disconnected'],
  [{ ...status, sink: null }, 'connected'],
] as const)('does not invent queue counts for an inactive or absent sink (%s)', async (response, state) => {
  read.mockResolvedValue(response)
  const panel = mount(MemoraQueue)
  await flushPromises()
  expect(panel.get('[role=status]').text()).toBe('liveTopology.service.' + state)
  expect(panel.find('dl').exists()).toBe(false)
})

it.each([{ sink_paused: true, sink }, { sink: { ...sink, paused: true } }])('shows pause and zero values without diagnostics', async data => {
  read.mockResolvedValue({ ...status, ...data })
  const panel = mount(MemoraQueue)
  await flushPromises()
  expect(panel.get('[data-memora-queue]').text()).toContain('liveTopology.service.instance')
  expect(panel.text()).toContain('liveTopology.service.paused')
  expect(panel.findAll('dd').map(el => el.text())).toEqual(['0 / 64', '23', '0', '2'])
  expect(panel.html()).not.toMatch(/private|999/)
})

it('refreshes only on demand and clears stale metrics on failure', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'setTimeout'] })
  read.mockResolvedValueOnce({ ...status, sink }).mockRejectedValueOnce(new Error('private-failure'))
  const panel = mount(MemoraQueue)
  await nextTick()
  expect(panel.get('button').element.disabled).toBe(true)
  expect(panel.text()).toContain('liveTopology.service.loading')
  await flushPromises()
  await vi.advanceTimersByTimeAsync(120_000)
  expect(read).toHaveBeenCalledTimes(1)
  expect(panel.get('button').text()).toBe('liveTopology.service.refresh')
  await panel.get('button').trigger('click')
  await flushPromises()
  expect(read).toHaveBeenCalledTimes(2)
  expect(panel.text()).toContain('liveTopology.service.unavailable')
  expect(panel.find('dl').exists()).toBe(false)
  expect(panel.html()).not.toContain('private')
  expect(panel.get('button').element.disabled).toBe(false)
})
