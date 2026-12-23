// QuotaUsagePanel.test.ts — 统一「额度与用量」面板回归门（2026-12-23）。
//
// 覆盖三级（tenant/org/user）统一面板的三段行为：
//  ① 一次性额度（钱包三态：NULL 不限制 ↔ 数值上限、余额、超额策略）——从旧
//     OrgDetailView.test.ts 迁移并按新位置适配；
//  ② 周期性额度：已配置/未配置展示、保存（PUT 体）与删除（confirm 后 DELETE）；
//  ③ 用量查询：按 scope 组装 usage-stats 参数（tenant/org/user 三种）。
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper, flushPromises } from '@vue/test-utils'
import { testI18n } from '../test-utils/i18n'

const getOrgMock = vi.fn()
const getTenantWalletMock = vi.fn()
const getUserDetailMock = vi.fn()
const updateOrgWalletMock = vi.fn()
const updateTenantWalletMock = vi.fn()
const updateUserWalletMock = vi.fn()
vi.mock('../api', () => ({
  getOrg: (...args: unknown[]) => getOrgMock(...args),
  getTenantWallet: (...args: unknown[]) => getTenantWalletMock(...args),
  getUserDetail: (...args: unknown[]) => getUserDetailMock(...args),
  updateOrgWallet: (...args: unknown[]) => updateOrgWalletMock(...args),
  updateTenantWallet: (...args: unknown[]) => updateTenantWalletMock(...args),
  updateUserWallet: (...args: unknown[]) => updateUserWalletMock(...args),
}))

const getPeriodQuotasMock = vi.fn()
const upsertPeriodQuotaMock = vi.fn()
const deletePeriodQuotaMock = vi.fn()
vi.mock('../api/periodQuota', () => ({
  getPeriodQuotas: (...args: unknown[]) => getPeriodQuotasMock(...args),
  upsertPeriodQuota: (...args: unknown[]) => upsertPeriodQuotaMock(...args),
  deletePeriodQuota: (...args: unknown[]) => deletePeriodQuotaMock(...args),
}))

const getUsageStatsMock = vi.fn()
vi.mock('../api/usageStats', () => ({
  getUsageStats: (...args: unknown[]) => getUsageStatsMock(...args),
}))

const confirmDialogMock = vi.fn()
vi.mock('../composables/useConfirmDialog', () => ({
  confirmDialog: (...args: unknown[]) => confirmDialogMock(...args),
}))

import QuotaUsagePanel from './QuotaUsagePanel.vue'

function periodResp(policies: unknown[] = [], usage: unknown[] = []) {
  return { scope: 'org', subject_key: '7', policies, usage }
}

const emptyStats = {
  total_requests: 0,
  total_input_tokens: 0,
  total_output_tokens: 0,
  total_credits: 0,
}

describe('QuotaUsagePanel 三级统一额度与用量', () => {
  let wrapper: VueWrapper

  beforeEach(() => {
    vi.clearAllMocks()
    getOrgMock.mockResolvedValue({
      org: { id: 7, wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' } },
    })
    getTenantWalletMock.mockResolvedValue({
      wallet: { balance_credits: 100, credit_limit_credits: 500, credit_policy: 'block' },
    })
    getUserDetailMock.mockResolvedValue({
      wallet: { balance_credits: 5, credit_limit_credits: null, credit_policy: 'warn' },
    })
    updateOrgWalletMock.mockResolvedValue({
      wallet: { balance_credits: 10, credit_limit_credits: 250, credit_policy: 'warn' },
    })
    updateUserWalletMock.mockResolvedValue({
      wallet: { balance_credits: 5, credit_limit_credits: 250, credit_policy: 'warn' },
    })
    updateTenantWalletMock.mockResolvedValue({
      wallet: { balance_credits: 100, credit_limit_credits: null, credit_policy: 'warn' },
    })
    getPeriodQuotasMock.mockResolvedValue(periodResp([
      { period: 'monthly', limit_credits: 1000, overage_policy: 'block', enabled: true },
    ], [
      { period: 'monthly', used_credits: 250, period_start: '', period_end: '', utilization: 25, limit_credits: 1000, overage_policy: 'block' },
    ]))
    upsertPeriodQuotaMock.mockResolvedValue({ policy: { period: 'daily', limit_credits: 500, overage_policy: 'block', enabled: true } })
    deletePeriodQuotaMock.mockResolvedValue({ status: 'ok', deleted: true, period: 'monthly', scope: 'org' })
    getUsageStatsMock.mockResolvedValue(emptyStats)
    confirmDialogMock.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
  })

  function mountPanel(props: Record<string, unknown>) {
    return mount(QuotaUsagePanel, {
      props: { scope: 'org', subjectKey: '7', ...props },
      global: {
        plugins: [testI18n],
        stubs: { UsageStatsCard: true, KxDateRangePicker: true },
      },
    })
  }

  it('org 钱包三态：NULL 不限制 → 取消勾选输入 250 保存为数字', async () => {
    wrapper = mountPanel({ scope: 'org', subjectKey: '7', orgId: 7, tenantId: 'acme' })
    await flushPromises()
    const form = wrapper.find('form.wallet-form')
    const checkbox = form.find('input[type="checkbox"]')
    const numberInput = form.find('input[type="number"][placeholder="∞"]')
    expect((checkbox.element as HTMLInputElement).checked).toBe(true)
    expect((numberInput.element as HTMLInputElement).disabled).toBe(true)

    await checkbox.setValue(false)
    expect((numberInput.element as HTMLInputElement).disabled).toBe(false)
    await numberInput.setValue('250')
    await form.trigger('submit')
    await flushPromises()

    expect(updateOrgWalletMock).toHaveBeenCalledWith(
      7,
      expect.objectContaining({ credit_limit_credits: 250 }),
    )
  })

  it('数值上限用户：勾选不限制后保存为 "unlimited"（user scope 走 updateUserWallet）', async () => {
    getUserDetailMock.mockResolvedValue({
      wallet: { balance_credits: 5, credit_limit_credits: 100, credit_policy: 'warn' },
    })
    wrapper = mountPanel({ scope: 'user', subjectKey: '42', tenantId: 'acme', userId: 42 })
    await flushPromises()
    const form = wrapper.find('form.wallet-form')
    const checkbox = form.find('input[type="checkbox"]')
    const numberInput = form.find('input[type="number"][placeholder="∞"]')
    expect((checkbox.element as HTMLInputElement).checked).toBe(false)
    expect((numberInput.element as HTMLInputElement).disabled).toBe(false)
    expect((numberInput.element as HTMLInputElement).value).toBe('100')

    await checkbox.setValue(true)
    await form.trigger('submit')
    await flushPromises()

    expect(updateUserWalletMock).toHaveBeenCalledWith(
      42,
      expect.objectContaining({ credit_limit_credits: 'unlimited' }),
    )
  })

  it('tenant scope：读 getTenantWallet，改策略后保存走 updateTenantWallet', async () => {
    wrapper = mountPanel({ scope: 'tenant', subjectKey: 'default' })
    await flushPromises()
    expect(getTenantWalletMock).toHaveBeenCalledWith('default')
    const form = wrapper.find('form.wallet-form')
    await form.find('select').setValue('warn')
    await form.trigger('submit')
    await flushPromises()
    expect(updateTenantWalletMock).toHaveBeenCalledWith(
      'default',
      expect.objectContaining({ credit_policy: 'warn', credit_limit_credits: 500 }),
    )
  })

  it('周期性额度：展示已配置与已用，保存 daily 行 PUT 体正确，删除 monthly 走 confirm + DELETE', async () => {
    wrapper = mountPanel({ scope: 'org', subjectKey: '7', orgId: 7, tenantId: 'acme' })
    await flushPromises()

    const monthlyRow = wrapper.find('[data-testid="period-row-monthly"]')
    expect(monthlyRow.text()).toContain('250')
    expect(monthlyRow.find('button').exists()).toBe(true)

    const dailyRow = wrapper.find('[data-testid="period-row-daily"]')
    const dailyInput = dailyRow.find('input[type="number"]')
    await dailyInput.setValue('500')
    await dailyRow.find('select').setValue('block')
    // 第 1 个按钮 = 保存
    const dailyButtons = dailyRow.findAll('button')
    await dailyButtons[0]!.trigger('click')
    await flushPromises()
    expect(upsertPeriodQuotaMock).toHaveBeenCalledWith('org', '7', {
      period: 'daily',
      limit_credits: 500,
      overage_policy: 'block',
      enabled: true,
    })

    // monthly 行有「保存 + 删除」两个按钮
    const monthlyButtons = wrapper.find('[data-testid="period-row-monthly"]').findAll('button')
    expect(monthlyButtons.length).toBe(2)
    await monthlyButtons[1]!.trigger('click')
    await flushPromises()
    expect(confirmDialogMock).toHaveBeenCalled()
    expect(deletePeriodQuotaMock).toHaveBeenCalledWith('org', '7', 'monthly')
  })

  it('用量查询：按 scope 组装 usage-stats 参数（org / tenant / user）', async () => {
    wrapper = mountPanel({ scope: 'org', subjectKey: '7', orgId: 7, tenantId: 'acme' })
    await flushPromises()
    expect(getUsageStatsMock).toHaveBeenCalledWith(expect.objectContaining({
      scope: 'org', tenantId: 'acme', orgId: '7',
    }))
    wrapper.unmount()

    getUsageStatsMock.mockClear()
    wrapper = mountPanel({ scope: 'tenant', subjectKey: 'default' })
    await flushPromises()
    expect(getUsageStatsMock).toHaveBeenCalledWith(expect.objectContaining({
      scope: 'tenant', tenantId: 'default',
    }))
    wrapper.unmount()

    getUsageStatsMock.mockClear()
    wrapper = mountPanel({ scope: 'user', subjectKey: '42', tenantId: 'acme', userId: 42 })
    await flushPromises()
    expect(getUsageStatsMock).toHaveBeenCalledWith(expect.objectContaining({
      scope: 'user', tenantId: 'acme', userId: '42',
    }))
  })

  it('canManage=false：隐藏钱包表单、周期输入与保存按钮（只读展示数值）', async () => {
    wrapper = mountPanel({ scope: 'org', subjectKey: '7', orgId: 7, tenantId: 'acme', canManage: false })
    await flushPromises()
    expect(wrapper.find('form.wallet-form').exists()).toBe(false)
    const monthlyRow = wrapper.find('[data-testid="period-row-monthly"]')
    expect(monthlyRow.find('input').exists()).toBe(false)
    expect(monthlyRow.findAll('button').length).toBe(0)
    expect(monthlyRow.text()).toContain('1,000')
  })
})
