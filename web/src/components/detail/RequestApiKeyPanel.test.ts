// RequestApiKeyPanel.test.ts — API Key 卡的定点回归。
//
// 三件事必须成立：
//   ① 请求没有关联 Key ⇒ 如实说「没有」，不渲染设置入口；
//   ② 有 Key ⇒ 显示身份（前缀 / ID / 别名 / 应用 / 归属）+ 三道限额；
//   ③ 「打开 API Key 设置」跳到该 Key 的设置页（/keys/:id）。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'

const pushMock = vi.fn()

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: pushMock }),
}))

const getKeyDetailMock = vi.fn(async (id: number) => ({
  id,
  key_prefix: 'sk-live-abcd',
  owner_user: 'alice',
  enabled: true,
  application_code: 'default',
  tenant_id: 'default',
  key_alias: 'prod-key',
  budget_usd: 100,
  rate_limit_rpm: 120,
  rate_limit_tpm: 5000,
  rate_limit_concurrent: 6,
}))
vi.mock('../../api/keys', () => ({
  getKeyDetail: (id: number) => getKeyDetailMock(id),
}))

import RequestApiKeyPanel from './RequestApiKeyPanel.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      requestDetail: {
        apiKey: {
          title: 'API Key',
          openSettings: '打开 API Key 设置',
          noKey: '该请求没有关联的 API Key',
          detailUnavailable: '无法读取该 Key 的详情（权限不足，或该 Key 已不存在）',
          application: '应用',
          alias: '别名',
          owner: '归属用户',
          state: '状态',
          enabled: '启用',
          disabled: '停用',
          rpm: 'RPM（每分钟请求数）',
          tpm: 'TPM（每分钟 token 预算）',
          concurrent: '并发请求数',
          limit: {
            unlimited: '不限',
            tierDefault: '按档位默认',
            unset: '未设限',
            unknown: '未知',
          },
        },
      },
    },
  },
})

describe('RequestApiKeyPanel', () => {
  it('没有关联 Key ⇒ 如实说明，且不提供设置入口', () => {
    const wrapper = mount(RequestApiKeyPanel, {
      props: { apiKeyId: null },
      global: { plugins: [i18n] },
    })
    expect(wrapper.get('[data-testid="apikey-none"]').text()).toContain('没有关联')
    expect(wrapper.find('[data-testid="apikey-open-settings"]').exists()).toBe(false)
  })

  it('有关联 Key ⇒ 显示身份与限额配置', async () => {
    const wrapper = mount(RequestApiKeyPanel, {
      props: { apiKeyId: 42, apiKeyPrefix: 'sk-live-abcd', applicationCode: 'default' },
      global: { plugins: [i18n] },
    })
    await vi.waitFor(() => expect(wrapper.text()).toContain('prod-key'))
    expect(wrapper.text()).toContain('sk-live-abcd')
    expect(wrapper.text()).toContain('120') // RPM
    expect(wrapper.text()).toContain('5000') // TPM
    expect(wrapper.text()).toContain('6') // 并发
  })

  it('「打开 API Key 设置」跳到该 Key 的设置页', async () => {
    pushMock.mockClear()
    const wrapper = mount(RequestApiKeyPanel, {
      props: { apiKeyId: 42, apiKeyPrefix: 'sk-live-abcd' },
      global: { plugins: [i18n] },
    })
    await wrapper.get('[data-testid="apikey-open-settings"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/keys/42')
  })

  it('读不到 Key 详情 ⇒ 如实提示，但卡片与设置入口仍在', async () => {
    // ★ 用一个没被缓存过的 Key ID：useApiKeyInfo 的缓存是**进程级**的
    //   （成功结果缓存 60s ⇒ 同一个 Key 第二次读不会打后端）。
    getKeyDetailMock.mockRejectedValueOnce(new Error('HTTP 403 forbidden'))
    const wrapper = mount(RequestApiKeyPanel, {
      props: { apiKeyId: 4242, apiKeyPrefix: 'sk-live-abcd' },
      global: { plugins: [i18n] },
    })
    await vi.waitFor(() =>
      expect(wrapper.find('[data-testid="apikey-detail-unavailable"]').exists()).toBe(true),
    )
    expect(wrapper.find('[data-testid="apikey-open-settings"]').exists()).toBe(true)
  })
})
