// OrgDetailView.test.ts — 组织/用户钱包三态信用额度控件回归门（2026-12-16 二审修复 高-2）。
//
// 背景：用户/组织钱包的 credit_limit_credits 为 NULL 时原下拉只有「不限制」一项
// 且输入框条件永假 ⇒ 一旦不限额就改不回数值上限。现改为「数字输入（恒可见，
// 不限制时禁用）+ 不限制复选框」，本文件钉住两条真实交互路径：
//  ① NULL（不限制）⇒ 取消勾选 → 输入 250 → 保存 payload 为数字 250；
//  ② 数值 100 ⇒ 勾选不限制 → 保存 payload 为 "unlimited"（不是 null）。
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper, flushPromises } from '@vue/test-utils'
import { testI18n } from '../test-utils/i18n'

const routeObj = { params: { orgId: '7' } }
const pushMock = vi.fn()
vi.mock('vue-router', () => ({
  useRoute: () => routeObj,
  useRouter: () => ({ push: pushMock }),
}))

const getOrgMock = vi.fn()
const getOrgMembersMock = vi.fn()
const updateOrgWalletMock = vi.fn()
const updateUserWalletMock = vi.fn()
const deleteOrgMock = vi.fn()
const updateOrgMock = vi.fn()
vi.mock('../api', () => ({
  getOrg: (...args: unknown[]) => getOrgMock(...args),
  getOrgMembers: (...args: unknown[]) => getOrgMembersMock(...args),
  updateOrgWallet: (...args: unknown[]) => updateOrgWalletMock(...args),
  updateUserWallet: (...args: unknown[]) => updateUserWalletMock(...args),
  deleteOrg: (...args: unknown[]) => deleteOrgMock(...args),
  updateOrg: (...args: unknown[]) => updateOrgMock(...args),
}))

import OrgDetailView from './OrgDetailView.vue'

function orgPayload(userLimit: number | null) {
  return {
    org: {
      id: 7,
      tenant_id: 'default',
      code: 'acme',
      name: 'Acme',
      description: '',
      enabled: true,
      wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' },
    },
    members: [
      {
        id: 42,
        username: 'alice',
        display_name: 'Alice',
        role: 'user',
        enabled: true,
        user_wallet: { balance_credits: 5, credit_limit_credits: userLimit, credit_policy: 'warn' },
        org_wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' },
      },
    ],
  }
}

describe('OrgDetailView 钱包三态额度控件', () => {
  let wrapper: VueWrapper

  beforeEach(() => {
    vi.clearAllMocks()
    getOrgMock.mockResolvedValue(orgPayload(null))
    updateUserWalletMock.mockResolvedValue({
      wallet: { balance_credits: 5, credit_limit_credits: 250, credit_policy: 'warn' },
    })
    updateOrgWalletMock.mockResolvedValue({
      wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' },
    })
  })

  afterEach(() => {
    wrapper?.unmount()
  })

  function mountView() {
    return mount(OrgDetailView, {
      global: {
        plugins: [testI18n],
        stubs: { SubjectModelPolicyPanel: true },
      },
    })
  }

  async function openUserEdit(w: VueWrapper) {
    // 成员行「编辑」按钮（唯一带 edit 文案的按钮）
    const editBtn = w.findAll('button').find(b => b.text().includes('编辑') || b.text().toLowerCase() === 'edit')
    expect(editBtn).toBeTruthy()
    await editBtn!.trigger('click')
    await flushPromises()
    // 用户编辑表单是该视图中第 2 个 wallet-form（第 1 个是组织钱包卡）
    const forms = w.findAll('form.wallet-form')
    expect(forms.length).toBe(2)
    return forms[1]!
  }

  it('不限额（NULL）用户：取消勾选后可输入数值并保存为数字', async () => {
    wrapper = mountView()
    await flushPromises()
    const form = await openUserEdit(wrapper)

    const checkbox = form.find('input[type="checkbox"]')
    const numberInput = form.find('input[type="number"][placeholder="∞"]')
    expect((checkbox.element as HTMLInputElement).checked).toBe(true)
    expect((numberInput.element as HTMLInputElement).disabled).toBe(true)

    await checkbox.setValue(false)
    expect((numberInput.element as HTMLInputElement).disabled).toBe(false)
    await numberInput.setValue('250')
    await form.trigger('submit')
    await flushPromises()

    expect(updateUserWalletMock).toHaveBeenCalledWith(
      42,
      expect.objectContaining({ credit_limit_credits: 250 }),
    )
  })

  it('数值上限用户：勾选不限制后保存为 "unlimited"', async () => {
    getOrgMock.mockResolvedValue(orgPayload(100))
    wrapper = mountView()
    await flushPromises()
    const form = await openUserEdit(wrapper)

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

  it('组织钱包卡：NULL 不限额时同样可取消勾选并输入数值', async () => {
    wrapper = mountView()
    await flushPromises()
    const form = wrapper.findAll('form.wallet-form')[0]!
    const checkbox = form.find('input[type="checkbox"]')
    const numberInput = form.find('input[type="number"][placeholder="∞"]')
    expect((checkbox.element as HTMLInputElement).checked).toBe(true)
    expect((numberInput.element as HTMLInputElement).disabled).toBe(true)

    await checkbox.setValue(false)
    await numberInput.setValue('777')
    await form.trigger('submit')
    await flushPromises()

    expect(updateOrgWalletMock).toHaveBeenCalledWith(
      7,
      expect.objectContaining({ credit_limit_credits: 777 }),
    )
  })
})
