// RequestRateLimitPanel.test.ts — 限流分析卡的定点回归。
//
// 四件事必须成立：
//   ① 命中限流 ⇒ 卡片出现，且**说清是哪一类成因**（不是笼统的「被限流」）；
//   ② 卡片给出该 Key 的限流情况（拒绝时刻的限额/剩余/窗口 + Key 的限额配置）；
//   ③ 卡片带**跳转该 Key 设置页**的快捷方式（/keys/:id）；
//   ④ **不是限额闸的成因不能被说成限额闸**（上游 429 / 入口容量 /
////      会话 loop guard / 整把 Key 限速 ⇒ 处置方向完全不同）。
//
// ★ 用**真实 zh-CN 文案**（而不是测试内联的假文案）⇒ 组件引用了不存在的
//   翻译键时，本用例会直接红，而不是被假文案掩盖过去。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import type { RequestTrace } from '../../api/trace'
import zhCn from '../../locales/zh-CN/requestDetail'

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
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': { requestDetail: zhCn },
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

function mountPanel(props: Record<string, unknown>) {
  return mount(RequestRateLimitPanel, {
    props: props as never,
    global: { plugins: [i18n] },
  })
}

describe('RequestRateLimitPanel', () => {
  it('命中限流 ⇒ 显示卡片、说清命中的成因、给出限流快照与分析', () => {
    const wrapper = mountPanel({ apiKeyId: 42, trace: blockedTrace('tpm_limit', 5000) })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('Token 预算闸（TPM）')
    expect(wrapper.get('[data-testid="rate-limit-analysis"]').text()).toContain('5000')
    expect(wrapper.get('[data-testid="rate-limit-advice"]').text()).toContain('60 秒后')
  })

  it('链路 reason=rpm_limit ⇒ 成因是请求数闸', () => {
    const wrapper = mountPanel({ apiKeyId: 42, trace: blockedTrace('rpm_limit', 120) })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('请求数闸（RPM）')
    // 分析必须点明「命中上限」与「排队准入面」共用一个明细码 ⇒ 不把话说死。
    expect(wrapper.get('[data-testid="rate-limit-analysis"]').text()).toContain('gw_rpm_exceeded')
  })

  it('排队面 reason ⇒ 成因是排队准入面（不是请求数闸）', () => {
    const wrapper = mountPanel({ apiKeyId: 42, trace: blockedTrace('queue_full', 120) })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('排队准入面（分钟桶）')
  })

  it('只有账本口径（没有链路的被拒事件）⇒ 首句留余地，不咬定是本 Key 的闸', () => {
    const wrapper = mountPanel({ apiKeyId: 42, requestStatus: 'rate_limited', errorKind: 'rate_limit' })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    // 上游 429 也会被 824 投影成 request_status='rate_limited' ⇒ 不能一口咬定。
    expect(wrapper.get('[data-testid="rate-limit-intro"]').text()).toContain('请求账本')
    // 上游 429 的成因必须被如实标出，不能说成「本 Key 的限额闸」。
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('上游供应商限速')
  })

  it('未命中限流 ⇒ 不渲染卡片', () => {
    const wrapper = mountPanel({ apiKeyId: 42, requestStatus: 'success' })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(false)
  })

  it('提供跳转到该 Key 设置页的快捷方式', async () => {
    pushMock.mockClear()
    const wrapper = mountPanel({ apiKeyId: 42, trace: blockedTrace('rpm_limit', 120) })
    await wrapper.get('[data-testid="rate-limit-open-settings"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/keys/42')
  })

  it('「查看该 Key 的请求」指向按 key 过滤的请求日志', async () => {
    pushMock.mockClear()
    const wrapper = mountPanel({ apiKeyId: 42, trace: blockedTrace('rpm_limit', 120) })
    await wrapper.get('[data-testid="rate-limit-open-requests"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith({ path: '/request-logs', query: { api_key_id: '42' } })
  })

  it('没有账本对象时，从链路事件自带的 api_key_id 定位到 Key', async () => {
    pushMock.mockClear()
    const trace = blockedTrace('rpm_limit', 120)
    ;(trace.events[0].details as Record<string, unknown>).api_key_id = 77
    const wrapper = mountPanel({ trace })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    await wrapper.get('[data-testid="rate-limit-open-settings"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/keys/77')
  })

  it('老链路行（没有 reason 字段）也能识别出限流并给出成因', () => {
    const trace = blockedTrace('', 120)
    // 老数据里 details 没有 reason ⇒ 成因只能靠账本明细码兜底。
    delete (trace.events[0].details as Record<string, unknown>).reason
    const wrapper = mountPanel({ apiKeyId: 42, trace, failureDetailCode: 'gw_tpm_exceeded' })
    expect(wrapper.find('[data-testid="request-rate-limit-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('Token 预算闸（TPM）')
  })

  // ——— 九类成因逐条落点（写入侧逐一核对过的清单）———
  it('整把 Key 限速（key_throttled）⇒ 成因与建议都指向「整把限速」，不是限额不够', () => {
    const wrapper = mountPanel({
      apiKeyId: 42,
      requestStatus: 'rate_limited',
      errorKind: 'key_throttled',
      failureDetailCode: 'gw_key_throttled',
    })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('该 Key 被整把限速')
    expect(wrapper.get('[data-testid="rate-limit-ledger"]').text()).toBe(
      'key_throttled · gw_key_throttled',
    )
    expect(wrapper.get('[data-testid="rate-limit-advice"]').text()).toContain('整把限速')
  })

  it('会话 loop guard（loop_guard_repeat）⇒ 成因是会话防复读闸', () => {
    const wrapper = mountPanel({
      apiKeyId: 42,
      requestStatus: 'rate_limited',
      errorKind: 'loop_guard_repeat',
    })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('会话 loop guard')
    expect(wrapper.get('[data-testid="rate-limit-ledger"]').text()).toBe('loop_guard_repeat')
  })

  it('入口容量闸（ingress_capacity_exceeded）⇒ 成因是进程容量，不是 Key 限额', () => {
    const wrapper = mountPanel({
      apiKeyId: 42,
      requestStatus: 'rate_limited',
      errorKind: 'ingress_capacity_exceeded',
    })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('入口容量闸')
    expect(wrapper.get('[data-testid="rate-limit-advice"]').text()).toContain('不要去调这把 Key 的限额')
  })

  it('上游 429（error_kind=rate_limit）⇒ 成因是上游供应商限速', () => {
    const wrapper = mountPanel({
      apiKeyId: 42,
      requestStatus: 'rate_limited',
      errorKind: 'rate_limit',
    })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('上游供应商限速')
  })

  it('租户/团队月预算超限（429）⇒ 成因是预算闸，明确写「调限额无效」', () => {
    const wrapper = mountPanel({
      apiKeyId: 42,
      requestStatus: 'rate_limited',
      errorKind: 'team_budget_exceeded',
      failureDetailCode: 'team_budget_exceeded',
    })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('预算/额度闸')
    expect(wrapper.get('[data-testid="rate-limit-ledger"]').text()).toBe(
      'team_budget_exceeded · team_budget_exceeded',
    )
    expect(wrapper.get('[data-testid="rate-limit-advice"]').text()).toContain('不要去调这把 Key 的限额')
  })

  it('证据不足（rate_limit_exceeded 且无明细码/无链路）⇒ 如实说判不出，并给出账本口径', () => {
    const wrapper = mountPanel({
      apiKeyId: 42,
      requestStatus: 'rate_limited',
      errorKind: 'rate_limit_exceeded',
    })
    expect(wrapper.get('[data-testid="rate-limit-cause"]').text()).toBe('未能判定具体成因')
    expect(wrapper.get('[data-testid="rate-limit-analysis"]').text()).toContain('rate_limit_exceeded')
    expect(wrapper.find('[data-testid="rate-limit-no-snapshot"]').exists()).toBe(true)
  })
})
