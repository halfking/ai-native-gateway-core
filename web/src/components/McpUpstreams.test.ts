import { mount, flushPromises } from '@vue/test-utils'
import { it, expect, vi, beforeEach } from 'vitest'
import { testI18n } from '../test-utils/i18n'
import McpUpstreams from './McpUpstreams.vue'
import { req } from '../api/_core'
import { isSuperAdmin } from '../store'

vi.mock('../store', () => ({ isSuperAdmin: vi.fn() }))
vi.mock('../api/_core', () => ({ req: vi.fn(), ApiError: class extends Error {} }))
const data = {
  providers: [{ id: 'p', name: 'vendor', managed: true }, { id: 'old', name: 'legacy' }],
  connections: [{ id: 'c', provider_id: 'p', credential_id: 'k', name: 'east', managed: true, endpoint: 'https://example.org', enabled: true }],
  credentials: [{ id: 'k', name: 'shared', managed: true, auth_mode: 'bearer', connection_ids: ['c'] }],
}
const render = () => mount(McpUpstreams, {global: {plugins: [testI18n]}})
beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(isSuperAdmin).mockReturnValue(true)
  vi.mocked(req).mockImplementation(async (_,path) => {
    const [, kind, id] = path.split('/mcp/').pop()!.match(/^([^/?]+)(?:\/([^?]+))?/)!
    const rows = data[kind as keyof typeof data]
    return id ? rows.find(x => x.id === id) : {[kind]:rows}
  })
  HTMLDialogElement.prototype.showModal = function () {this.open=true}
  HTMLDialogElement.prototype.close = function () {this.open=false}
})
it('denies non-admin before querying', async () => {
  vi.mocked(isSuperAdmin).mockReturnValue(false)
  const w=render()
  await flushPromises()
  expect(req).not.toHaveBeenCalled()
  expect(w.find('button').exists()).toBe(false)
})
it('shows legacy detail without write controls', async () => {
  const w=render()
  await flushPromises()
  expect(w.get('[data-id="old"]').findAll('button')).toHaveLength(1)
  expect(w.get('[data-id="p"]').find('[data-action="edit"]').exists()).toBe(true)
})
it('can unbind without writing the redacted endpoint', async () => {
  const w=render()
  await flushPromises()
  await w.get('[data-kind="connections"]').trigger('click')
  await w.get('[data-action="edit"]').trigger('click')
  await flushPromises()
  await w.get('select[name="credential"]').setValue('')
  await w.get('dialog form').trigger('submit')
  await flushPromises()
  const write=vi.mocked(req).mock.calls.find(([method])=>method==='PUT')!
  expect(write[1]).toBe('/api/admin/mcp/connections/c')
  expect(write[2]).toMatchObject({credential_id:''})
  expect(write[2]).not.toHaveProperty('endpoint')
})
it('rotates only the secret and removes the password input', async () => {
  const w=render()
  await flushPromises()
  await w.get('[data-kind="credentials"]').trigger('click')
  vi.mocked(req).mockResolvedValueOnce({ ...data.credentials[0], connection_ids: ['c', 'just-bound'] })
  await w.get('[data-action="rotate"]').trigger('click')
  await flushPromises()
  expect(w.get('dialog').text()).toContain('just-bound')
  await w.get('input[type=password]').setValue('new-value')
  await w.get('dialog form').trigger('submit')
  await flushPromises()
  expect(vi.mocked(req).mock.calls.find(([method])=>method==='PUT')?.slice(1,3)).toEqual(['/api/admin/mcp/credentials/k',{auth_secret:'new-value'}])
  expect(w.find('input[type=password]').exists()).toBe(false)
})
