// @vitest-environment jsdom
import { mount, flushPromises } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { NAV_GROUPS } from '../config/appNav'
import FreeModelsView from './FreeModelsView.vue'

const mocks = vi.hoisted(() => ({ req: vi.fn(), super: false }))
vi.mock('../api/_core', () => ({ req: mocks.req }))
vi.mock('../store', () => ({ isSuperAdmin: () => mocks.super }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

beforeEach(() => {
  mocks.super = false
  mocks.req.mockReset().mockImplementation(async (_method, path) =>
    path.endsWith('/registered') ? { models: [{ model_id: 'example', provider_code: 'demo', trains_on_prompts: true }] }
      : { mode: 'quota', enabled: false })
})
async function render() {
  const view = mount(FreeModelsView, { global: { stubs: { RouterLink: true, PageHeader: true } } })
  await flushPromises()
  return view
}

it('opens the gateway menu, retaining SSO without exposing write controls', async () => {
  const item = NAV_GROUPS.flatMap(g => g.items).find(i => i.path === '/free-models')
  expect(item?.userFacing).toBe(true)
  expect(item?.external).toBeFalsy()
  const view = await render()
  expect(view.get('a').attributes('href')).toBe('/api/auth/app-entry?app=freellmapi')
  expect(view.text()).toContain('example')
  expect(view.text()).toContain('common.button.yes')
  expect(view.text()).toContain('OMNIFREE_ENABLED')
  expect(view.find('select').exists()).toBe(false)
  expect(view.find('router-link-stub').exists()).toBe(false)
})

it('allows super admins to manage registration and persist only valid modes', async () => {
  mocks.super = true
  const view = await render()
  expect(view.get('router-link-stub').attributes('to')).toBe('/free-pool')
  expect(view.findAll('option').map(o => o.attributes('value'))).toEqual(['standard', 'latency', 'quota', 'round-robin'])
  await view.get('select').setValue('latency')
  mocks.req.mockRejectedValueOnce(new Error('denied'))
  await view.get('form').trigger('submit')
  await flushPromises()
  expect(mocks.req).toHaveBeenCalledWith('PUT', '/api/free-pool/routing-mode', { mode: 'latency' })
  expect(view.text()).toContain('common.feedback.saveFailed')
  expect(view.get('select').element.value).toBe('quota')
})

it('retains registered models if the routing endpoint is unavailable', async () => {
  mocks.req.mockRejectedValueOnce(new Error('offline'))
  const view = await render()
  expect(view.text()).toContain('example')
  expect(view.text()).toContain('common.feedback.loadFailed')
})

it('never presents missing training consent or an unknown free tier as a negative', async () => {
  mocks.req.mockResolvedValueOnce({ mode: 'standard', enabled: true })
    .mockResolvedValueOnce({ models: [{ model_id: 'trial', free_type: 'unknown', trains_on_prompts: null }] })
  const cells = (await render()).findAll('td')
  expect(cells[2].text()).toBe('common.status.unknown')
  expect(cells[4].text()).toBe('common.status.unknown')
})

it('sorts models by name before provider', async () => {
  mocks.req.mockImplementation(async (_method, path) => path.endsWith('/registered')
    ? { models: [{ model_id: 'z', provider_code: 'a' }, { model_id: 'a', provider_code: 'z' }] }
    : { mode: 'standard', enabled: true })
  expect((await render()).get('tbody code').text()).toBe('a')
})
