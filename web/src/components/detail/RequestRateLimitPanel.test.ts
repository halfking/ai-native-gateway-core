// RequestRateLimitPanel.test.ts — 限流分析卡的定点回归。
//
// 三件事必须成立：
//   ① 命中限流 ⇒ 卡片出现，且**说清是哪一道闸**（不是笼统的「被限流」）；
//   ② 卡片给出该 Key 的限流情况（拒绝时刻的限额/剩余/窗口 + Key 的限额配置）；
//   ③ 卡片带**跳转该 Key 设置页**的快捷方式（/keys/:id）。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import type { RequestTrace } from '../../api/trace'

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

import RequestRateLimitPanel from './RequestRateLimitPanel.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      requestDetail: {
        apiKey: {
          limit: {
            unlimited: '不限',
            tierDefault: '按档位默认',
            unset: '未设限',
            unknown: '未知',
          },
        },
        rateLimit: {
          title: 'API Key 限流分析',
          intro: '本次请求被该 API Key 的限流闸拒绝（链路阶段 trace.stage.rate_limit_check）。',
          introLedger: '本次请求与限流有关（请求账本口径），但链路里没有被拒的限流闸事件。',
          limit: '拒绝时的限额',
          remaining: '拒绝时的剩余',
          reset: '窗口重置',
          seconds: '{n} 秒后',
          rpm: 'RPM（每分钟请求数）',
          tpm: 'TPM（每分钟 token 预算）',
          concurrent: '并发请求数',
          analysis: '分析',
          advice: '处置建议',
          gates: {
            rpm: '请求数闸（RPM）',
            tpm: 'Token 预算闸（TPM）',
            queue: '排队准入闸',
            concurrent: '并发闸',
            unknown: '未能判定具体闸',
          },
          analysisRpm: '命中请求数闸（RPM）：上限 {limit}。',
          analysisTpm: '命中 token 预算闸（TPM）：上限 {limit}。',
          analysisQueue: '命中排队准入闸：成因 {reason}。',
          analysisConcurrent: '命中并发闸：上限 {limit}。',
          analysisUnknown: '未能判定具体闸。',
          adviceRpm: '等待约 {reset} 后重试。',
          adviceTpm: '等待约 {reset} 后重试。',
          adviceQueue: '等待约 {reset} 后重试。',
          adviceConcurrent: '等待在途请求释放后重试。',
          adviceUnknown: '去 Key 设置页核对限额。',
          reasonUnknown: '未记录成因',
          noSnapshot: '该请求的链路记录里没有限流闸快照。',
          openSettings: '打开 API Key 设置',
          viewRequests: '查看该 Key 的请求',
        },
      },
    },
  },
})

function blockedTrace(reason: string, limit: number): RequestTrace {
  return {
    request_id: 'req-1',
    events: [
      {
        seq: 3,
        stage: 'rate_limit_check',
        stage_name: 'trace.stage.rate_limit_check',
        module: 'ratelimit',
        timestamp: '2026-12-16T10:00:00Z',
        duration_ms: 1,
        status: 'failed',
        details: { passed: false, kind: 'blocked', limit, remaining: 0, reset_sec: 60, reason },
      },
    ],
    final_status: 'failed',
    failed_at_stage: 'rate_limit_check',
    total_duration_ms: 5,
    source: 'postgres',
  }
}

describe('RequestRateLimitPanel', () => {
  it('命中限流 ⇒ 显示卡片、说清命中的闸、给出限流快照与分析', () => {
    const wrapper = mount(RequestRateLimitPanel, {
      props: { apiKeyId: 42, trace: blockedTrace('tpm_limit', 5000) },
      global: { plugins: [i18n] },
    })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="rate-limit-gate"]').text()).toBe('Token 预算闸（TPM）')
    expect(wrapper.get('[data-testid="rate-limit-analysis"]').text()).toContain('5000')
    expect(wrapper.get('[data-testid="rate-limit-advice"]').text()).toContain('60 秒后')
  })

  it('只有账本口径（没有链路的被拒事件）⇒ 首句留余地，不咬定是本 Key 的闸', () => {
    const wrapper = mount(RequestRateLimitPanel, {
      props: { apiKeyId: 42, requestStatus: 'rate_limited', errorKind: 'rate_limit' },
      global: { plugins: [i18n] },
    })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    // 上游 429 也会被 824 投影成 request_status='rate_limited' ⇒ 不能一口咬定。
    expect(wrapper.get('[data-testid="rate-limit-intro"]').text()).toContain('请求账本口径')
    expect(wrapper.get('[data-testid="rate-limit-gate"]').text()).toBe('未能判定具体闸')
  })

  it('未命中限流 ⇒ 不渲染卡片', () => {
    const wrapper = mount(RequestRateLimitPanel, {
      props: { apiKeyId: 42, requestStatus: 'success' },
      global: { plugins: [i18n] },
    })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(false)
  })

  it('提供跳转到该 Key 设置页的快捷方式', async () => {
    pushMock.mockClear()
    const wrapper = mount(RequestRateLimitPanel, {
      props: { apiKeyId: 42, trace: blockedTrace('rpm_limit', 120) },
      global: { plugins: [i18n] },
    })
    await wrapper.get('[data-testid="rate-limit-open-settings"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/keys/42')
  })

  it('「查看该 Key 的请求」指向按 key 过滤的请求日志', async () => {
    pushMock.mockClear()
    const wrapper = mount(RequestRateLimitPanel, {
      props: { apiKeyId: 42, trace: blockedTrace('rpm_limit', 120) },
      global: { plugins: [i18n] },
    })
    await wrapper.get('[data-testid="rate-limit-open-requests"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith({ path: '/request-logs', query: { api_key_id: '42' } })
  })

  it('没有账本对象时，从链路事件自带的 api_key_id 定位到 Key', async () => {
    pushMock.mockClear()
    const trace = blockedTrace('rpm_limit', 120)
    ;(trace.events[0].details as Record<string, unknown>).api_key_id = 77
    const wrapper = mount(RequestRateLimitPanel, {
      props: { trace },
      global: { plugins: [i18n] },
    })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    await wrapper.get('[data-testid="rate-limit-open-settings"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/keys/77')
  })

  it('老链路行（没有 reason 字段）也能识别出限流并给出闸判定', () => {
    const trace = blockedTrace('', 120)
    // 老数据里 details 没有 reason ⇒ 闸类型只能靠账本口径兜底。
    delete (trace.events[0].details as Record<string, unknown>).reason
    const wrapper = mount(RequestRateLimitPanel, {
      props: { apiKeyId: 42, trace, failureDetailCode: 'gw_tpm_exceeded' },
      global: { plugins: [i18n] },
    })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="rate-limit-gate"]').text()).toBe('Token 预算闸（TPM）')
  })
})
