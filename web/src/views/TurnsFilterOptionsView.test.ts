import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import TurnsFilterOptionsView from './TurnsFilterOptionsView.vue'
import { listTurnsFilterOptions } from '../api/turns'
import { testI18n } from '../test-utils/i18n'

vi.mock('../api/turns', () => ({
  listTurnsFilterOptions: vi.fn(),
}))

const mockedGet = vi.mocked(listTurnsFilterOptions)

beforeEach(() => {
  vi.clearAllMocks()
})

afterEach(() => {
  vi.restoreAllMocks()
})

// ★ fixture 必须追真源（★ admin/turns_filter_options.go 的
//   TurnsFilterOptionsResponse 只有 8 个字段 ★）。
// ★★ 原 fixture 造了 `api_keys`（★ 后端**从不返回** ★）⇒ ★★
//   ⇒ 它断言的「9 段 ＋ 2 行 api_keys 表格 ＋ 含 k-alpha」是**对错误契约的假绿**
//   ⇒ ⇒ 真实页面上 api_keys 恒空（★ TurnsFilterOptionsView.vue 的 apiKeyList() ★）
const SAMPLE = {
  projects: ['proj-a', 'proj-b'],
  tasks: ['task-1', 'task-2', 'task-3'],
  owners: ['alice'],
  clients: ['web', 'mobile'],
  tags: ['vip'],
  models: ['gpt-4o', 'claude-3.5'],
  providers: ['openai', 'anthropic'],
  status_codes: ['200', '4xx', '5xx'],
}

describe('TurnsFilterOptionsView', () => {
  it('renders 8 string sections from sample data (★ 后端只有 8 个维度 ★)', async () => {
    mockedGet.mockResolvedValueOnce(SAMPLE)
    const w = mount(TurnsFilterOptionsView, { global: { plugins: [testI18n] } })
    await flushPromises()
    // 8 string sections（projects/tasks/owners/clients/tags/models/providers/status_codes）
    const sections = w.findAll('.tfo-section')
    expect(sections).toHaveLength(8)
    // chips 总数 = 2+3+1+2+1+2+2+3 = 16
    expect(w.findAll('.tfo-chip')).toHaveLength(16)
    // 计数
    expect(w.text()).toContain('2 项')
    expect(w.text()).toContain('3 项')
  })

  it('★ 后端不返回 api_keys ⇒ 页面不得出现 api_keys 表格行（★ 契约对齐判据 ★）', async () => {
    mockedGet.mockResolvedValueOnce(SAMPLE)
    const w = mount(TurnsFilterOptionsView, { global: { plugins: [testI18n] } })
    await flushPromises()
    // ★ 后端从不下发 api_keys ⇒ ⇒ 那张表恒空 ⇒ ⇒ **不得有任何行** ★
    expect(w.findAll('.tfo-table tbody tr')).toHaveLength(0)
    expect(w.text()).not.toContain('k-alpha')
    expect(w.text()).not.toContain('k-beta')
  })

  it('filters out empty string sections and shows empty message when all empty', async () => {
    mockedGet.mockResolvedValueOnce({
      projects: [],
      tasks: [],
      owners: [],
      clients: [],
      tags: [],
      models: [],
      providers: [],
      status_codes: [],
    })
    const w = mount(TurnsFilterOptionsView, { global: { plugins: [testI18n] } })
    await flushPromises()
    expect(w.findAll('.tfo-section')).toHaveLength(0)
    expect(w.find('.tfo-empty').exists()).toBe(true)
    expect(w.text()).toContain('暂无筛选项')
  })

  it('shows error message on fetch failure and refresh works after recovery', async () => {
    mockedGet.mockRejectedValueOnce(new Error('forbidden 403'))
    const w = mount(TurnsFilterOptionsView, { global: { plugins: [testI18n] } })
    await flushPromises()
    expect(w.find('.tfo-error').exists()).toBe(true)
    expect(w.text()).toContain('forbidden 403')
    expect(w.findAll('.tfo-section')).toHaveLength(0)
    // 重试成功
    mockedGet.mockResolvedValueOnce(SAMPLE)
    await w.find('.btn').trigger('click')
    await flushPromises()
    expect(w.find('.tfo-error').exists()).toBe(false)
    expect(w.findAll('.tfo-section')).toHaveLength(8)
  })
})
