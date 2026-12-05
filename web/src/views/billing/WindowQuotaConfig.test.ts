import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, VueWrapper } from '@vue/test-utils'
import { ElMessage } from 'element-plus'
import WindowQuotaConfig from './WindowQuotaConfig.vue'
import { testI18n } from '../../test-utils/i18n'
import * as api from '../../api'

// Mock Element Plus components
vi.mock('element-plus', async () => {
  const actual = await vi.importActual('element-plus')
  return {
    ...actual,
    ElMessage: {
      success: vi.fn(),
      error: vi.fn(),
    },
    ElMessageBox: {
      confirm: vi.fn(() => Promise.resolve()),
    },
  }
})

vi.mock('../../api', () => ({
  default: {
    get: vi.fn(),
    put: vi.fn(),
  },
}))

describe('WindowQuotaConfig.vue', () => {
  let wrapper: VueWrapper
  const mockGetResponse = {
    data: {
      config: {
        engine_config: {
          window_quotas: {
     five_hour: { limit_credits: 100, overage_policy: 'warn' },
     weekly: { limit_credits: 500, overage_policy: 'block' },
     monthly: { limit_credits: 2000, overage_policy: 'bill' },
   },
        },
      },
    },
  }

  beforeEach(() => {
    vi.clearAllMocks()
  })

  function mount_component() {
    return mount(WindowQuotaConfig, {
      global: {
        plugins: [testI18n],
        stubs: {
          'el-skeleton': true,
   'el-alert': true,
   'el-card': true,
   'el-form-item': true,
   'el-input-number': true,
   'el-radio-group': true,
   'el-radio': true,
   'el-button': true,
        },
      },
    })
  }

  it('renders component without crashing', () => {
    wrapper = mount_component()
    expect(wrapper.exists()).toBe(true)
  })

  it('loads configuration when tenant ID is set', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    
    wrapper = mount_component()
    
    // Set tenant ID and load config
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    expect(api.default.get).toHaveBeenCalledWith(
      '/api/admin/billing/configs/test-tenant'
    )
  })

  it('populates form with loaded configuration', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    // Check form values
    expect(vm.form.five_hour.limit_credits).toBe(100)
    expect(vm.form.five_hour.overage_policy).toBe('warn')
    expect(vm.form.weekly.limit_credits).toBe(500)
    expect(vm.form.weekly.overage_policy).toBe('block')
    expect(vm.form.monthly.limit_credits).toBe(2000)
    expect(vm.form.monthly.overage_policy).toBe('bill')
  })

  it('displays error when loading fails', async () => {
    vi.mocked(api.default.get).mockRejectedValueOnce(new Error('Load failed'))
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    expect(vm.error).toBeTruthy()
  })

  it('saves configuration successfully', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    vi.mocked(api.default.put).mockResolvedValueOnce({ data: { status: 'updated' } })
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    // Modify form
    vm.form.five_hour.limit_credits = 150
    
    // Save
    await vm.handleSave()
    
    expect(api.default.put).toHaveBeenCalledWith(
      '/api/admin/billing/configs/test-tenant',
      {
        engine_config: {
          window_quotas: {
     five_hour: { limit_credits: 150, overage_policy: 'warn' },
     weekly: { limit_credits: 500, overage_policy: 'block' },
     monthly: { limit_credits: 2000, overage_policy: 'bill' },
   },
 },
      }
    )
    
    expect(ElMessage.success).toHaveBeenCalled()
  })

  it('displays error when save fails', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    vi.mocked(api.default.put).mockRejectedValueOnce(new Error('Save failed'))
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    // Try to save
    await vm.handleSave()
    
    expect(ElMessage.error).toHaveBeenCalled()
  })

  it('validates non-negative credit limits', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    // Set negative value
    vm.form.five_hour.limit_credits = -100
    
    // Try to save
    await vm.handleSave()
    
    // Should not call put API
    expect(api.default.put).not.toHaveBeenCalled()
  })

  it('handles all three window types', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    
    // Check form has all window types
    expect(vm.form).toHaveProperty('five_hour')
    expect(vm.form).toHaveProperty('weekly')
    expect(vm.form).toHaveProperty('monthly')
  })

  it('handles all three overage policies', async () => {
    vi.mocked(api.default.get).mockResolvedValueOnce(mockGetResponse)
    vi.mocked(api.default.put).mockResolvedValueOnce({ data: { status: 'updated' } })
    
    wrapper = mount_component()
    const vm = wrapper.vm as any
    vm.setTenantID('test-tenant')
    
    await wrapper.vm.$nextTick()
    
    // Test all policies
    const policies = ['bill', 'warn', 'block'] as const
    
    for (const policy of policies) {
      vm.form.five_hour.overage_policy = policy
      await wrapper.vm.$nextTick()
      expect(vm.form.five_hour.overage_policy).toBe(policy)
    }
  })
})
