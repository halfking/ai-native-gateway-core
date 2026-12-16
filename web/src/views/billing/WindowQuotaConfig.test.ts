// WindowQuotaConfig.test.ts — WindowQuotaConfigView 的接线门。
//
// ★ 2026-12-06 订正：本文件在 d60758f2e0（Phase 5 窗口配额前端集成）入库时
//   import 的是 `./WindowQuotaConfig.vue` —— 一个**从未存在**的组件（提交里
//   只有 `../WindowQuotaConfigView.vue`），且 mock 形状是 `api.default.get/put`，
//   而真组件消费的是具名函数（getWindowQuotaUsageSummary/getBillingConfig/
//   updateWindowQuotasConfig）⇒ 整份 9 用例从入库第一天起就没跑绿过
//   （suite 级 import 解析失败）。本轮按真组件的真实 API 重写。
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper, flushPromises } from '@vue/test-utils'
import { ElMessage, ElMessageBox } from 'element-plus'
import WindowQuotaConfigView from '../WindowQuotaConfigView.vue'
import { testI18n } from '../../test-utils/i18n'
import {
  getWindowQuotaUsageSummary,
  getBillingConfig,
  updateWindowQuotasConfig,
} from '../../api/windowQuota'
import type { WindowKind } from '../../api/windowQuota'

vi.mock('element-plus', async () => {
  const actual = await vi.importActual<typeof import('element-plus')>('element-plus')
  return {
    ...actual,
    ElMessage: {
      ...actual.ElMessage,
      success: vi.fn(),
      error: vi.fn(),
      warning: vi.fn(),
      info: vi.fn(),
    },
    ElMessageBox: {
      ...actual.ElMessageBox,
      confirm: vi.fn(() => Promise.resolve()),
    },
  }
})

vi.mock('../../api/windowQuota', async () => {
  const actual = await vi.importActual<typeof import('../../api/windowQuota')>(
    '../../api/windowQuota',
  )
  return {
    ...actual,
    getWindowQuotaUsageSummary: vi.fn(),
    getBillingConfig: vi.fn(),
    updateWindowQuotasConfig: vi.fn(),
  }
})

const TENANT = 'tenant_test'

function mockConfigResponse(
  windowQuotas: Record<string, { limit_credits: number; overage_policy: string }>,
) {
  return {
    tenant_id: TENANT,
    billing_mode: 'token_plan',
    engine_config: { window_quotas: windowQuotas },
  }
}

const LOADED = {
  five_hour: { limit_credits: 100, overage_policy: 'warn' },
  weekly: { limit_credits: 500, overage_policy: 'block' },
  monthly: { limit_credits: 2000, overage_policy: 'bill' },
}

describe('WindowQuotaConfigView 接线门', () => {
  let wrapper: VueWrapper

  afterEach(async () => {
    wrapper?.unmount()
    await flushPromises()
  })

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(getWindowQuotaUsageSummary).mockResolvedValue({
      tenant_id: TENANT,
      fetched_at: new Date().toISOString(),
    })
    vi.mocked(getBillingConfig).mockResolvedValue(mockConfigResponse(JSON.parse(JSON.stringify(LOADED))))
  })

  function mountComponent() {
    return mount(WindowQuotaConfigView, {
      props: { tenantId: TENANT },
      global: {
        plugins: [testI18n],
      },
    })
  }

  it('加载时调用两个读端点（用量汇总＋计费配置）', async () => {
    wrapper = mountComponent()
    await flushPromises()

    expect(getWindowQuotaUsageSummary).toHaveBeenCalledWith(TENANT)
    expect(getBillingConfig).toHaveBeenCalledWith(TENANT)
  })

  it('加载成功后表单填充已配置的三窗口', async () => {
    wrapper = mountComponent()
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      formData: Record<string, { limit_credits: number; overage_policy: string }>
    }
    expect(vm.formData.five_hour?.limit_credits).toBe(100)
    expect(vm.formData.five_hour?.overage_policy).toBe('warn')
    expect(vm.formData.weekly?.limit_credits).toBe(500)
    expect(vm.formData.weekly?.overage_policy).toBe('block')
    expect(vm.formData.monthly?.limit_credits).toBe(2000)
    expect(vm.formData.monthly?.overage_policy).toBe('bill')
  })

  it('加载失败 ⇒ ElMessage.error', async () => {
    vi.mocked(getBillingConfig).mockRejectedValueOnce(new Error('Load failed'))
    wrapper = mountComponent()
    await flushPromises()

    expect(ElMessage.error).toHaveBeenCalled()
  })

  it('保存成功 ⇒ 调 updateWindowQuotasConfig ＋ ElMessage.success', async () => {
    wrapper = mountComponent()
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      formData: Record<string, { limit_credits: number; overage_policy: string }>
      handleSave: () => Promise<void>
    }
    vm.formData.five_hour!.limit_credits = 150
    await vm.handleSave()
    await flushPromises()

    expect(updateWindowQuotasConfig).toHaveBeenCalledWith(
      TENANT,
      expect.objectContaining({
        five_hour: expect.objectContaining({ limit_credits: 150 }),
      }),
    )
    expect(ElMessage.success).toHaveBeenCalled()
  })

  it('保存失败 ⇒ ElMessage.error', async () => {
    vi.mocked(updateWindowQuotasConfig).mockImplementationOnce(() => Promise.reject(new Error('Save failed')))
    wrapper = mountComponent()
    await flushPromises()

    // ★ script setup 未 defineExpose ⇒ 状态不可从 vm 直改 ⇒ 走 UI 路径：
    //   「编辑」是加载后的第 0 个按钮；进入编辑态后按钮变成 [保存,取消,重置]，
    //   保存仍是第 0 个（probe 实测）。
    await wrapper.findAll('button')[0]!.trigger('click')
    await flushPromises()
    const numInput = wrapper.findAll('input[type="number"]')[0]!
        await numInput.setValue('150')
    await wrapper.findAll('button')[0]!.trigger('click')
    await flushPromises()
        await flushPromises()
    await flushPromises()

    expect(updateWindowQuotasConfig).toHaveBeenCalled()
    expect(ElMessage.error).toHaveBeenCalled()
  })

  it('负数 limit_credits 被校验拦下（不发起保存）', async () => {
    wrapper = mountComponent()
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      formData: Record<string, { limit_credits: number; overage_policy: string }>
      handleSave: () => Promise<void>
    }
    vm.formData.five_hour!.limit_credits = -100
    await vm.handleSave()
    await flushPromises()

    expect(updateWindowQuotasConfig).not.toHaveBeenCalled()
    expect(ElMessage.error).toHaveBeenCalled()
  })

  it('limit_credits=0 视为「不限」⇒ 保存载荷里被过滤掉', async () => {
    wrapper = mountComponent()
    await flushPromises()

    // 进编辑态 ⇒ 把 weekly（第 2 个数字输入，探针实测 [number,text,number,text,...] 交替）清 0 ⇒ 保存。
    await wrapper.findAll('button')[0]!.trigger('click')
    await flushPromises()
    const numInputs = wrapper.findAll('input[type="number"]')
    expect(numInputs.length).toBe(3) // five_hour / weekly / monthly
    await numInputs[1]!.setValue('0')
    await wrapper.findAll('button')[0]!.trigger('click') // 保存
    await flushPromises()
    await flushPromises()

    expect(updateWindowQuotasConfig).toHaveBeenCalled()
    const payload = vi.mocked(updateWindowQuotasConfig).mock.calls[0]![1]
    expect(payload.weekly).toBeUndefined()
    expect(payload.five_hour).toBeDefined()
  })

  it('三个窗口都在表单里（five_hour/weekly/monthly）', async () => {
    wrapper = mountComponent()
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      usageSummary: Record<WindowKind, unknown>
    }
    expect(vm.usageSummary).toHaveProperty('five_hour')
    expect(vm.usageSummary).toHaveProperty('weekly')
    expect(vm.usageSummary).toHaveProperty('monthly')
  })

  it('非 token_plan 计费模式 ⇒ ElMessage.warning', async () => {
    vi.mocked(getBillingConfig).mockResolvedValueOnce({
      ...mockConfigResponse(LOADED),
      billing_mode: 'payg',
    })
    wrapper = mountComponent()
    await flushPromises()

    expect(ElMessage.warning).toHaveBeenCalled()
  })

  it('GET 404（新租户无配置行）⇒ 不报错、空表单可编辑保存', async () => {
    const { ApiError } = await import('../../api/_core')
    vi.mocked(getBillingConfig).mockRejectedValueOnce(
      new ApiError(404, 'billing config not found'),
    )
    wrapper = mountComponent()
    await flushPromises()

    expect(ElMessage.error).not.toHaveBeenCalled()
    const vm = wrapper.vm as unknown as {
      formData: Record<string, { limit_credits: number; overage_policy: string }>
    }
    expect(vm.formData.five_hour).toBeUndefined()
    // 仍可进入编辑态并点保存（updateWindowQuotasConfig 由 API 层负责 404 回退）
    await wrapper.findAll('button')[0]!.trigger('click')
    await flushPromises()
    expect(wrapper.findAll('input[type="number"]').length).toBe(3)
  })
})
