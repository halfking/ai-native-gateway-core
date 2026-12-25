// SubjectModelPolicyPanel.org.test.ts — org/user 级模型管控面板守卫（2026-12-02）。
//
// 本轮把后端已有的 org/user 级 model-policies 端点接线到前端。面板与
// TenantModelPolicyPanel 同款形态（ModelPicker multi 批量添加 + 勾选批量删除），
// 且新增 mode 列（deny/allow 徽章）。本测试锁定五点契约：
//   1. scope='org' ⇒ 请求打 /api/admin/orgs/{id}/model-policies；
//   2. ModelPicker 确认多模型后提交 ⇒ 逐模型 POST 且带 mode 字段；
//   3. 已在管控中的模型自动剔除不重复 POST；
//   4. 勾选多行 ⇒ 批量删除逐行 DELETE；
//   5. mode 徽章渲染（deny 红 / allow 绿）。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi, beforeEach } from 'vitest'
import panel from '../locales/zh-CN/subjectModelPolicyPanel'

const orgPolicies = [
  { id: 1, subject_id: 3, mode: 'deny', canonical_name: 'glm-5.2', reason: '', created_by: 'admin', deleted_at: null, deleted_by: null, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
  { id: 2, subject_id: 3, mode: 'allow', canonical_name: 'qwen-max', reason: '只留一个', created_by: 'admin', deleted_at: null, deleted_by: null, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
  { id: 3, subject_id: 3, mode: 'deny', canonical_name: 'old-model', reason: '', created_by: 'admin', deleted_at: '2026-12-01T01:00:00Z', deleted_by: 'admin', created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T01:00:00Z' },
]

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getAvailableModels: vi.fn().mockResolvedValue({
      popular: [],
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
    listSubjectModelPolicies: vi.fn().mockImplementation((_scope: string, _id: number) =>
      Promise.resolve({ policies: orgPolicies.map((p) => ({ ...p })), count: orgPolicies.length })),
    createSubjectModelPolicy: vi.fn().mockResolvedValue({ id: 9, status: 'created', message: 'ok' }),
    deleteSubjectModelPolicy: vi.fn().mockResolvedValue({ status: 'deleted', id: 0 }),
    undeleteSubjectModelPolicy: vi.fn().mockResolvedValue({ status: 'restored', id: 0 }),
  }
})

vi.mock('../composables/useConfirmDialog', () => ({
  confirmDialog: vi.fn().mockResolvedValue(true),
}))

import SubjectModelPolicyPanel from './SubjectModelPolicyPanel.vue'
import {
  listSubjectModelPolicies,
  createSubjectModelPolicy,
  deleteSubjectModelPolicy,
} from '../api'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { subjectModelPolicyPanel: panel } },
})

async function mountPanel(props: Record<string, unknown> = {}) {
  const wrapper = mount(SubjectModelPolicyPanel, {
    props: { scope: 'org', subjectId: 3, label: 'platform', ...props },
    global: { plugins: [i18n] },
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.mocked(createSubjectModelPolicy).mockClear()
  vi.mocked(deleteSubjectModelPolicy).mockClear()
  vi.mocked(listSubjectModelPolicies).mockClear()
})

describe('SubjectModelPolicyPanel（org 级）', () => {
  it('scope=org ⇒ 打 /api/admin/orgs/{id}/model-policies 端点', async () => {
    await mountPanel()
    expect(vi.mocked(listSubjectModelPolicies).mock.calls[0][0]).toBe('org')
    expect(vi.mocked(listSubjectModelPolicies).mock.calls[0][1]).toBe(3)
  })

  it('渲染 mode 徽章（deny 与 allow 都可见）', async () => {
    const wrapper = await mountPanel()
    const badges = wrapper.findAll('tbody .badge')
    expect(badges.length).toBeGreaterThanOrEqual(2)
    expect(badges[0].text()).toBe('deny')
    expect(badges[1].text()).toBe('allow')
  })

  it('ModelPicker 多选后提交 ⇒ 逐模型 POST 且带 mode=deny 草稿', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    const picker = wrapper.findComponent({ name: 'ModelPicker' })
    expect(picker.exists()).toBe(true)
    await picker.vm.$emit('update:modelValue', ['kimi-k3', 'minimax-m3'])
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    const calls = vi.mocked(createSubjectModelPolicy).mock.calls
    expect(calls.length).toBe(2)
    for (const c of calls) {
      expect((c[2] as { mode: string }).mode).toBe('deny')
    }
    expect(calls.map((c) => (c[2] as { canonical_name: string }).canonical_name).sort())
      .toEqual(['kimi-k3', 'minimax-m3'])
  })

  it('已在管控中的模型（glm-5.2 / qwen-max）自动剔除不重复 POST', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    const picker = wrapper.findComponent({ name: 'ModelPicker' })
    await picker.vm.$emit('update:modelValue', ['glm-5.2', 'kimi-k3'])
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    const calls = vi.mocked(createSubjectModelPolicy).mock.calls
    expect(calls.length).toBe(1)
    expect((calls[0][2] as { canonical_name: string }).canonical_name).toBe('kimi-k3')
  })

  it('勾选多行 ⇒ 批量删除逐行 DELETE', async () => {
    const wrapper = await mountPanel()
    const boxes = wrapper.findAll('tbody input[type="checkbox"]')
    expect(boxes.length).toBe(2)
    await boxes[0].setValue(true)
    await boxes[1].setValue(true)
    await flushPromises()
    await wrapper.find('.batch-bar .btn-danger').trigger('click')
    await flushPromises()
    const calls = vi.mocked(deleteSubjectModelPolicy).mock.calls
    expect(calls.length).toBe(2)
    expect(calls.map((c) => c[2]).sort()).toEqual([1, 2])
  })

  it('空选提交被拦（零 POST + 拦截提示上屏）', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    expect(vi.mocked(createSubjectModelPolicy).mock.calls.length).toBe(0)
    expect(wrapper.find('.modal .alert-danger').exists()).toBe(true)
  })
})

describe('SubjectModelPolicyPanel subject changes and errors', () => {
  it('allows an organization reader to inspect but not alter policies', async () => {
    const wrapper = await mountPanel({ readOnly: true })
    expect(wrapper.find('tbody').text()).toContain('glm-5.2')
    expect(wrapper.findAll('button, tbody input, thead input')).toHaveLength(0)
  })

  it('closes stale edits and reloads when the subject changes', async () => {
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    await wrapper.setProps({ scope: 'user', subjectId: 8 })
    await flushPromises()
    expect(wrapper.find('.modal').exists()).toBe(false)
    expect(listSubjectModelPolicies).toHaveBeenLastCalledWith('user', 8, { includeDeleted: false })
  })

  it('keeps failed additions visible so they can be retried', async () => {
    vi.mocked(createSubjectModelPolicy).mockRejectedValueOnce(new Error('save failed'))
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    await wrapper.find('.modal input[placeholder*="minimax"]').setValue('new-model')
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    expect(wrapper.find('.modal .alert-danger').text()).toContain('new-model')
  })
})

describe('SubjectModelPolicyPanel asynchronous operations', () => {
  it('does not display a late response for a previous subject', async () => {
    let finish!: () => void
    vi.mocked(listSubjectModelPolicies).mockImplementationOnce(() => new Promise((resolve) => {
      finish = () => resolve({ policies: [{ ...orgPolicies[0], canonical_name: 'stale' }], count: 1 })
    }))
    const wrapper = await mountPanel()
    await wrapper.setProps({ scope: 'user', subjectId: 8 })
    await flushPromises()
    finish()
    await flushPromises()
    expect(wrapper.find('tbody').text()).toContain('glm-5.2')
    expect(wrapper.text()).not.toContain('stale')
  })

  it('stops a batch when the subject or privilege changes', async () => {
    let finish!: () => void
    vi.mocked(createSubjectModelPolicy).mockImplementationOnce(() => new Promise((resolve) => {
      finish = () => resolve({ id: 4, status: 'created', policy: orgPolicies[0], message: '' })
    }))
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    wrapper.findComponent({ name: 'ModelPicker' }).vm.$emit('update:modelValue', ['kimi-k3', 'minimax-m3'])
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await wrapper.setProps({ scope: 'user', subjectId: 8, readOnly: true })
    finish()
    await flushPromises()
    expect(createSubjectModelPolicy).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.modal').exists()).toBe(false)
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('only retries failed submissions after a partially successful batch', async () => {
    vi.mocked(createSubjectModelPolicy).mockRejectedValueOnce(new Error('retry'))
    const wrapper = await mountPanel()
    await wrapper.find('.actions .btn-primary').trigger('click')
    wrapper.findComponent({ name: 'ModelPicker' }).vm.$emit('update:modelValue', ['kimi-k3', 'minimax-m3'])
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    await wrapper.find('.modal-actions .btn-primary').trigger('click')
    await flushPromises()
    const submitted = vi.mocked(createSubjectModelPolicy).mock.calls.map((args) => args[2].canonical_name)
    expect(submitted).toEqual(['kimi-k3', 'minimax-m3', 'kimi-k3'])
    expect(wrapper.find('.modal').exists()).toBe(false)
  })
})
