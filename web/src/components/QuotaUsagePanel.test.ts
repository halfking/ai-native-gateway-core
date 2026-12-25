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

  it('切换日期后清除旧用量并忽略仍在传输的旧区间结果', async () => {
    let finish!: (result: { total_requests: number }) => void
    getUsageStatsMock.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    wrapper = mountPanel({ orgId: 7, tenantId: 'acme' })
    await flushPromises()
    const dates = { start: '2026-01-06', end: '2026-01-10' }
    wrapper.getComponent({ name: 'KxDateRangePicker' }).vm.$emit('update:modelValue', dates)
    await flushPromises()
    const query = wrapper.get('[data-testid="usage-query"]')
    expect(query.attributes('disabled')).toBeUndefined()
    getUsageStatsMock.mockResolvedValueOnce({ total_requests: 3 })
    await query.trigger('click')
    await flushPromises()
    expect(getUsageStatsMock).toHaveBeenLastCalledWith(expect.objectContaining({ ...dates, fresh: true }))
    finish({ total_requests: 66 })
    await flushPromises()
    expect(wrapper.getComponent({ name: 'UsageStatsCard' }).props('stats')).toEqual({ total_requests: 3 })
  })

  it('日期已修改或再次查询失败时不保留上次的统计卡片数据', async () => {
    getUsageStatsMock.mockResolvedValueOnce({ total_requests: 36 })
    wrapper = mountPanel({ orgId: 7, tenantId: 'acme' })
    await flushPromises()
    const card = wrapper.getComponent({ name: 'UsageStatsCard' })
    const picker = wrapper.getComponent({ name: 'KxDateRangePicker' })
    expect(card.props('stats')).toEqual({ total_requests: 36 })
    picker.vm.$emit('update:modelValue', { start: '2026-02-01', end: '2026-02-05' })
    await flushPromises()
    expect(card.props('stats')).toBeUndefined()
    const query = wrapper.get('[data-testid="usage-query"]')
    await query.trigger('click')
    await flushPromises()
    expect(card.props('stats')).toEqual(emptyStats)
    getUsageStatsMock.mockRejectedValueOnce(new Error('failed'))
    await query.trigger('click')
    await flushPromises()
    expect(card.props('stats')).toBeUndefined()
    expect(wrapper.find('[data-testid="usage-section"] .alert-danger').exists()).toBe(true)
    picker.vm.$emit('update:modelValue', { start: '2026-02-01', end: '2026-02-07' })
    await flushPromises()
    expect(wrapper.find('[data-testid="usage-section"] .alert-danger').exists()).toBe(false)
  })

  it('explains the balance, credit limit and policy in the active locale', async () => {
    wrapper = mountPanel({ orgId: 7, tenantId: 'acme', canManage: false })
    await flushPromises()
    const summary = wrapper.get('.wallet-summary')
    expect(summary.text()).toContain('余额')
    expect(summary.text()).toContain('信用额度')
    expect(summary.text()).toContain('仅告警')
    expect(summary.text()).not.toContain('warn')
  })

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
    const block = dailyRow.get('[data-testid="period-block-daily"]')
    await block.trigger('click')
    expect(block.attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="period-warn-weekly"]').attributes('aria-pressed')).toBe('true')
    // 第 1 个按钮 = 保存
    const dailyButtons = dailyRow.findAll('.row-actions button')
    await dailyButtons[0]!.trigger('click')
    await flushPromises()
    expect(upsertPeriodQuotaMock).toHaveBeenCalledWith('org', '7', {
      period: 'daily',
      limit_credits: 500,
      overage_policy: 'block',
      enabled: true,
    })

    // monthly 行有「保存 + 删除」两个按钮
    const monthlyButtons = wrapper.find('[data-testid="period-row-monthly"]').findAll('.row-actions button')
    expect(monthlyButtons.length).toBe(2)
    await monthlyButtons[1]!.trigger('click')
    await flushPromises()
    expect(confirmDialogMock).toHaveBeenCalled()
    expect(deletePeriodQuotaMock).toHaveBeenCalledWith('org', '7', 'monthly')
  })

  it('keeps other period drafts after saving and shows uncapped restricted usage', async () => {
    const resp = { ...periodResp([{period: 'daily', limit_credits: 1, enabled: true, overage_policy: 'warn'}], [{ period: 'daily', utilization: 17500, used_credits: 175 }]), restricted: true }
    getPeriodQuotasMock.mockResolvedValue(resp)
    wrapper = mountPanel({ scope: 'user', subjectKey: '7' })
    await flushPromises()
    expect(wrapper.get('[data-testid="period-restricted"]').text()).toContain('组织')
    await wrapper.get('[data-testid="period-limit-weekly"]').setValue('33')
    await wrapper.get('[data-testid="period-limit-daily"]').setValue('1')
    await wrapper.get('[data-testid="period-save-daily"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="period-limit-weekly"]').element as HTMLInputElement).value).toBe('33')
    expect(wrapper.get('[data-testid="period-row-daily"]').text()).toContain('17500.0%')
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
  it('saves limits without rewriting a balance that could have changed since load', async () => {
    wrapper = mountPanel({})
    await flushPromises()
    await wrapper.get('form.wallet-form').trigger('submit')
    await flushPromises()
    expect(updateOrgWalletMock.mock.calls[0]?.[1]).toEqual({ credit_policy: 'warn', credit_limit_credits: 'unlimited' })
  })

  it('shows the account name and ID before confirming a deposit', async () => {
    wrapper = mountPanel({ scope: 'user', subjectKey: '42', subjectName: 'alice', userId: 42, tenantId: 'acme' })
    await flushPromises()
    confirmDialogMock.mockResolvedValueOnce(false)
    await wrapper.get('[data-testid="wallet-amount"]').setValue('30')
    await wrapper.get('[data-testid="wallet-fund"]').trigger('submit')
    await flushPromises()
    expect(confirmDialogMock).toHaveBeenCalledWith(expect.stringContaining('alice (#42)'))
    expect(updateUserWalletMock).not.toHaveBeenCalled()
  })

  it('retries the same deposit receipt after an ambiguous error and resets it on success', async () => {
    wrapper = mountPanel({ scope: 'user', subjectKey: '42' })
    await flushPromises()
    updateUserWalletMock.mockRejectedValueOnce(new Error('timeout'))
    const deposit = wrapper.get('[data-testid="wallet-fund"]')
    const amount = deposit.get('input')
    await amount.setValue('20')
    await deposit.trigger('submit')
    await flushPromises()
    await deposit.trigger('submit')
    await flushPromises()
    const body = updateUserWalletMock.mock.calls[0]?.[1]
    expect(body).toEqual({ topup_credits: 20, idempotency_key: expect.stringMatching(/^[a-zA-Z0-9_-]{8,96}$/) })
    expect(updateUserWalletMock.mock.calls[1]?.[1]).toEqual(body)
    await amount.setValue('20')
    await deposit.trigger('submit')
    await flushPromises()
    expect(updateUserWalletMock.mock.calls[2]?.[1].idempotency_key).not.toBe(body.idempotency_key)
  })

  it('does not confuse tenant policy management with funding permission', async () => {
    wrapper = mountPanel({ scope: 'tenant', subjectKey: 'acme', canFund: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="wallet-fund"]').exists()).toBe(false)
    expect(wrapper.find('form.wallet-form').exists()).toBe(true)
    expect(wrapper.find('form.wallet-form input[type="number"]:not([placeholder])').exists()).toBe(false)
  })

  it('rejects invalid period inputs instead of silently removing the cap', async () => {
    wrapper = mountPanel({})
    await flushPromises()
    const row = wrapper.get('[data-testid="period-row-monthly"]')
    await row.get('input[type="number"]').setValue('-1')
    await row.get('.row-actions button').trigger('click')
    await flushPromises()
    expect(upsertPeriodQuotaMock).not.toHaveBeenCalled()
  })

  it('keeps a timed-out receipt for the same operator and subject across reloads', async () => {
    const send = async (key: string) => {
      wrapper = mountPanel({ scope: 'user', subjectKey: key, tenantId: 'acme', userId: Number(key) })
      await flushPromises()
      const form = wrapper.get('[data-testid="wallet-fund"]')
      await form.get('input').setValue('19')
      await form.trigger('submit')
      await flushPromises()
      wrapper.unmount()
    }
    updateUserWalletMock.mockRejectedValueOnce(new Error('timeout'))
    await send('42')
    await send('43')
    await send('42')
    const keys = updateUserWalletMock.mock.calls.map(([, body]) => body.idempotency_key)
    expect(keys[1]).not.toBe(keys[0])
    expect(keys[2]).toBe(keys[0])
  })

  it('discards confirmation of a deposit after leaving the subject', async () => {
    let finish!: (v: boolean) => void
    confirmDialogMock.mockReturnValueOnce(new Promise<boolean>(resolve => { finish = resolve }))
    wrapper = mountPanel({ scope: 'user', subjectKey: '42' })
    await flushPromises()
    const form = wrapper.get('[data-testid="wallet-fund"]')
    await form.get('input').setValue('11')
    await form.trigger('submit')
    wrapper.unmount()
    finish(true)
    await flushPromises()
    expect(updateUserWalletMock).not.toHaveBeenCalled()
  })

})
