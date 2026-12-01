// TenantModelPolicyPanel.batch.test.ts — 2026-12-02 批量添加/批量移除守卫。
//
// 本轮把「模型管控」面板的添加对话框从手输文本框换成 ModelPicker
// （mode="multi"，与路由查询的模型选择同款控件），并给表格加多选批量删除。
// 本测试锁定四点契约，防回归退回单条交互：
//   1. 添加对话框渲染 .mp-trigger（ModelPicker 触发器）——模型可选择；
//   2. ModelPicker 确认多个模型后提交 ⇒ 对每个模型各发一次 POST（批量）；
//   3. 已在管控中的模型被自动剔除，不会重复 POST；
//   4. 勾选多行 ⇒「批量删除所选」对每行各发一次 DELETE。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi, beforeEach } from 'vitest'
import panel from '../locales/zh-CN/tenantModelPolicyPanel'

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getAvailableModels: vi.fn().mockResolvedValue({
      popular: [
        { canonical_name: 'glm-5.2', display_name: 'GLM-5.2', source: 'usage' },
      ],
      families: [
        {
          id: 'zhipu',
          display_name: '智谱',
          vendor: '智谱',
          versions: [
            { canonical_name: 'glm-5.2', display_name: 'GLM-5.2', featured: true },
            { canonical_name: 'kimi-k3', display_name: 'Kimi-K3', featured: false },
            { canonical_name: 'minimax-m3', display_name: 'MiniMax-M3', featured: false },
          ],
        },
      ],
      unmapped: [],
      total_raw: 3,
    }),
    listTenantModelPolicies: vi.fn().mockResolvedValue({
      policies: [
        { id: 1, tenant_id: 'hansi', canonical_name: 'glm-5.2', reason: '', created_by: 'admin', deleted_at: null, deleted_by: null, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
        { id: 2, tenant_id: 'hansi', canonical_name: 'qwen-max', reason: '成本', created_by: 'admin', deleted_at: null, deleted_by: null, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
        { id: 3, tenant_id: 'hansi', canonical_name: 'old-model', reason: '', created_by: 'admin', deleted_at: '2026-12-01T01:00:00Z', deleted_by: 'admin', created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T01:00:00Z' },
      ],
      count: 3,
      tenant: 'hansi',
    }),
    listTenantModelPoliciesAudit: vi.fn().mockResolvedValue({ audit: [], count: 0 }),
    createTenantModelPolicy: vi.fn().mockResolvedValue({ id: 9, status: 'created', message: 'ok' }),
    deleteTenantModelPolicy: vi.fn().mockResolvedValue({ id: 0, status: 'soft_deleted', message: 'ok' }),
    undeleteTenantModelPolicy: vi.fn().mockResolvedValue({ id: 0, status: 'active', message: 'ok' }),
    checkTenantModelPolicy: vi.fn().mockResolvedValue({ exists: true, canonical_name: 'x' }),
  }
})

// confirmDialog 走 ElMessageBox；单测环境钉成「总是确认」。
vi.mock('../composables/useConfirmDialog', () => ({
  confirmDialog: vi.fn().mockResolvedValue(true),
}))

import TenantModelPolicyPanel from './TenantModelPolicyPanel.vue'
import {
  listTenantModelPolicies,
  createTenantModelPolicy,
  deleteTenantModelPolicy,
} from '../api'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { tenantModelPolicyPanel: panel } },
})

async function mountPanel() {
  const wrapper = mount(TenantModelPolicyPanel, {
    props: { tenantCode: 'hansi' },
    global: { plugins: [i18n] },
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.mocked(createTenantModelPolicy).mockClear()
  vi.mocked(deleteTenantModelPolicy).mockClear()
  vi.mocked(listTenantModelPolicies).mockClear()
})

describe('TenantModelPolicyPanel 批量添加（ModelPicker 复用）', () => {
  it('添加对话框渲染 ModelPicker 触发器（.mp-trigger）——模型可选择而非手输', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    expect(wrapper.find('.modal .mp-trigger').exists()).toBe(true)
    // 多选模式：触发器带「选择」按钮（multi 非 compact 形态）
    expect(wrapper.find('.modal .mp-trigger--multi').exists()).toBe(true)
  })

  it('ModelPicker 确认多个模型后提交 ⇒ 对每个新模型各发一次 POST', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    // 直接过组件桥：模拟 ModelPicker emit 多选结果（kimi-k3 + minimax-m3）
    const picker = wrapper.findComponent({ name: 'ModelPicker' })
    expect(picker.exists()).toBe(true)
    await picker.vm.$emit('update:modelValue', ['kimi-k3', 'minimax-m3'])
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    const calls = vi.mocked(createTenantModelPolicy).mock.calls
    expect(calls.length).toBe(2)
    expect(calls.map((c) => (c[1] as { canonical_name: string }).canonical_name).sort())
      .toEqual(['kimi-k3', 'minimax-m3'])
  })

  it('已在管控中的模型（glm-5.2）被自动剔除，不重复 POST', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    const picker = wrapper.findComponent({ name: 'ModelPicker' })
    await picker.vm.$emit('update:modelValue', ['glm-5.2', 'kimi-k3'])
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    const calls = vi.mocked(createTenantModelPolicy).mock.calls
    expect(calls.length).toBe(1)
    expect((calls[0][1] as { canonical_name: string }).canonical_name).toBe('kimi-k3')
  })

  it('一个模型都不选且手输为空 ⇒ 提交被拦（零 POST）', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    expect(vi.mocked(createTenantModelPolicy).mock.calls.length).toBe(0)
    // 拦截提示上屏
    expect(wrapper.find('.modal .alert-danger').exists()).toBe(true)
  })
})

describe('TenantModelPolicyPanel 批量删除', () => {
  it('勾选多行 ⇒「批量删除所选」对每行各发一次 DELETE', async () => {
    const wrapper = await mountPanel()
    // 活动行 id=1（glm-5.2）与 id=2（qwen-max）；id=3 是软删行无勾选框
    const boxes = wrapper.findAll('tbody input[type="checkbox"]')
    expect(boxes.length).toBe(2)
    await boxes[0].setValue(true)
    await boxes[1].setValue(true)
    await flushPromises()
    const btn = wrapper.find('.batch-bar .btn-danger')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    const calls = vi.mocked(deleteTenantModelPolicy).mock.calls
    expect(calls.length).toBe(2)
    expect(calls.map((c) => c[1]).sort()).toEqual([1, 2])
  })

  it('勾选计数条随勾选出现/消失', async () => {
    const wrapper = await mountPanel()
    expect(wrapper.find('.batch-bar').exists()).toBe(false)
    const boxes = wrapper.findAll('tbody input[type="checkbox"]')
    await boxes[0].setValue(true)
    await flushPromises()
    expect(wrapper.find('.batch-bar').exists()).toBe(true)
    expect(wrapper.find('.batch-bar').text()).toContain('已选 1 条策略')
  })

  it('表头全选勾选 ⇒ 两行活动策略都进批量删除', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('thead input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.find('.batch-bar .btn-danger').trigger('click')
    await flushPromises()
    const calls = vi.mocked(deleteTenantModelPolicy).mock.calls
    expect(calls.length).toBe(2)
  })
})
