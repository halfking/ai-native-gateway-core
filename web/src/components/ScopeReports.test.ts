import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { testI18n } from '../test-utils/i18n'
import ScopeReports from './ScopeReports.vue'
import type { ScopeTable } from '../api/scopeReports'

const { load, download } = vi.hoisted(() => ({ load: vi.fn(), download: vi.fn() }))
vi.mock('../api/scopeReports', () => ({ getScopeReport: load, exportScopeReport: download }))

const table: ScopeTable = {
  timezone: 'Asia/Shanghai',
  columns: ['tenant', 'user_id', 'username', 'requests', 'resource:chat & α', 'resource:other'],
  rows: [['acme', 7, 'alice', 8, 7, 1], ['acme', 8, 'bob', 1, 1, 0]],
}
const range = { start: '2026-01-01', end: '2026-01-07' }
function render() {
  return mount(ScopeReports, {
    props: { subject: { scope: 'all' }, section: 'matrices', range },
    global: { plugins: [testI18n], stubs: { RouterLink: RouterLinkStub, KxDateRangePicker: true } },
  })
}

describe('scoped usage tables', () => {
  it('keeps the date, resource, tenant and user in a drilldown and its export', async () => {
    load.mockResolvedValue(table)
    const view = render()
    await flushPromises()
    const cells = view.findAll('button[data-heat]')
    expect(cells.map(x => x.text())).toEqual(['7', '1', '1'])
    expect(cells[0]!.attributes('data-heat')).not.toBe(cells[1]!.attributes('data-heat'))
    await cells[0]!.trigger('click')
    await flushPromises()
    const query = { ...range, scope: 'tenant', tenant_id: 'acme', member: 'alice', member_id: 7, resource: 'chat & α', table: 'requests' }
    expect(load).toHaveBeenLastCalledWith(expect.objectContaining(query))
    await view.get('[data-testid="scope-export"]').trigger('click')
    expect(download.mock.calls.at(-1)?.[0]).toMatchObject(query)
    await view.get('[data-testid="scope-back"]').trigger('click')
    await flushPromises()
    expect(load.mock.calls.at(-1)?.[0]).not.toHaveProperty('member')
    expect(load.mock.calls.at(-1)?.[0]).toMatchObject({ table: 'models', scope: 'all' })
    view.unmount()
  })

  it('discards late responses and never exports data for a previous subject', async () => {
    let finish!: (v: ScopeTable) => void
    load.mockResolvedValue(table).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const view = render()
    await view.setProps({ subject: { scope: 'org', org_id: '19' } })
    await flushPromises()
    finish({ ...table, rows: [['acme', 99, 'wrong-user', 11, 11, 0]] })
    await flushPromises()
    expect(view.text()).toContain('alice')
    expect(view.text()).not.toContain('wrong-user')
    await view.get('[data-testid="scope-export"]').trigger('click')
    expect(download.mock.calls.at(-1)?.[0]).toMatchObject({ scope: 'org', org_id: '19' })
    view.unmount()
  })

  it('uses the full set for totals and pagination, and distinguishes errors from empty data', async () => {
    load.mockResolvedValue({ ...table, rows: Array.from({ length: 32 }, (_, i) => ['acme', i, 'user-' + i, 8, 7, 1]) })
    const view = render()
    await flushPromises()
    expect(view.get('[data-testid="scope-total-requests"]').text()).toContain('256')
    expect(view.findAll('tbody tr').length).toBeLessThan(32)
    await view.get('[data-testid="scope-next"]').trigger('click')
    expect(view.text()).toContain('user-31')
    load.mockResolvedValueOnce({ ...table, rows: [] })
    await view.get('[data-testid="scope-table-mcp"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-testid="scope-empty"]').exists()).toBe(true)
    load.mockRejectedValueOnce(new Error('failed'))
    await view.get('[data-testid="scope-refresh"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-testid="scope-empty"]').exists()).toBe(false)
    expect(view.find('[role="alert"]').exists()).toBe(true)
    expect(view.get('[data-testid="scope-export"]').attributes('disabled')).toBeDefined()
    view.unmount()
  })
})
