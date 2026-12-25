import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { testI18n } from '../test-utils/i18n'
import ScopeDirectory from './ScopeDirectory.vue'

const { load, download } = vi.hoisted(() => ({ load: vi.fn(), download: vi.fn() }))
vi.mock('../api/scopeReports', () => ({ getScopeReport: load, exportScopeReport: download }))

describe('tenant member tree', () => {
  it('localizes policies and avoids repeating equivalent identifiers', async () => {
    load.mockResolvedValue({
      columns: ['org_id','org_name','org_code','org_policy','user_id','username','display_name','user_policy','role'],
      rows: [[7,'Core','Core','warn',2,'alice','alice','block','user']],
    })
    const view = mount(ScopeDirectory, { props: { tenant: 'acme', initialOrg: '7' }, global: { plugins: [testI18n], stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    const org = view.get('[data-testid="tenant-org-row-7"]')
    expect(org.get('.expand').text().split('Core')).toHaveLength(2)
    expect(org.text()).toContain('仅告警')
    const person = view.get('[data-testid="directory-user-2"]')
    expect(person.text().split('alice')).toHaveLength(2)
    expect(person.text()).toContain('拦截')
    view.unmount()
  })

  it('shows empty organizations, expands members once, and exports the complete scope', async () => {
    load.mockResolvedValue({
      columns: ['org_id', 'org_name', 'org_balance', 'org_limit', 'user_id', 'username', 'user_balance', 'user_limit', 'role'],
      rows: [[7, 'Core', 45, null, 2, 'alice', -8, 12, 'user'], [7, 'Core', 45, null, 3, 'bob', 38, 0, 'user'],
             [8, 'Empty team', 0, null, null, null, null, null, null], [null, null, null, null, 5, 'carol', null, null, 'user']],
    })
    const view = mount(ScopeDirectory, { props: { tenant: 'acme' }, global: { plugins: [testI18n], stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    expect(view.text()).toContain('Empty team')
    expect(view.text()).not.toContain('alice')
    await view.get('[data-testid="expand-org-7"]').trigger('click')
    expect(view.text()).toContain('alice')
    expect(view.text()).toContain('bob')
    expect(view.text()).toContain('-8')
    await view.get('input[type="search"]').setValue('carol')
    expect(view.text()).toContain('carol')
    expect(view.text()).not.toContain('alice')
    await view.get('[data-testid="members-export"]').trigger('click')
    expect(download.mock.calls[0]?.[0]).toMatchObject({ scope: 'tenant', tenant_id: 'acme', table: 'members' })
    view.unmount()
  })
})
