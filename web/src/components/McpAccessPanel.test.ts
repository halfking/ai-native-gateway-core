import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { testI18n } from '../test-utils/i18n'
import McpAccessPanel from './McpAccessPanel.vue'

const { load, save } = vi.hoisted(() => ({ load: vi.fn(), save: vi.fn() }))
vi.mock('../api/scopeReports', () => ({ getMcpAccess: load, setMcpAccess: save }))
vi.mock('../composables/useConfirmDialog', () => ({ confirmDialog: async () => true }))
const state = {
  can_manage: true, can_grant: true, keys: [{ id: 5, label: 'demo', mode: 'off' }],
  services: [{ name: '*', blocked: false, inherited: false }, { name: 'crm', blocked: false, inherited: true }],
}
const subject = { scope: 'user', user_id: '17' } as const
const render = () => mount(McpAccessPanel, { props: { subject }, global: { plugins: [testI18n] } })

describe('MCP service and key grants', () => {
  it('disables inherited denials, applies only an explicit key change', async () => {
    load.mockResolvedValue(state)
    save.mockResolvedValue(state)
    const view = render()
    await flushPromises()
    expect(view.get('[data-testid="mcp-service-crm"]').attributes('disabled')).toBeDefined()
    await view.get('[data-testid="mcp-key-5"]').setValue('execute')
    await flushPromises()
    expect(save).toHaveBeenCalledWith(subject, { key_id: 5, mode: 'execute' })
    view.unmount()
  })
  it('respects server-side read-only mode and hides key management', async () => {
    load.mockResolvedValue({ ...state, can_manage: false, can_grant: false })
    const view = render()
    await flushPromises()
    expect(view.find('select').exists()).toBe(false)
    expect(view.find('button:not([disabled])').exists()).toBe(false)
    view.unmount()
  })
})
