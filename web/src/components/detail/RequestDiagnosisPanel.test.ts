// RequestDiagnosisPanel.test.ts — 失败诊断卡组件回归。
//
// 用真实 zh-CN 文案（不是测试内联假文案）⇒ 组件引用不存在的 i18n 键会直接红。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import type { RequestLogDetail } from '../../api/logs'
import type { RequestTrace } from '../../api/trace'
import zhCn from '../../locales/zh-CN/requestDetail'

const pushMock = vi.fn()
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: pushMock }),
}))

import RequestDiagnosisPanel from './RequestDiagnosisPanel.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: { 'zh-CN': { requestDetail: zhCn } },
})

function log(partial: Partial<RequestLogDetail> = {}): RequestLogDetail {
  return {
    ts: '2026-12-17T00:00:00Z',
    request_id: 'req-1',
    api_key_id: 42,
    request_status: 'failure',
    success: false,
    error_kind: 'provider_error',
    failure_detail_code: null,
    failure_stage: 'upstream_request',
    routing_attempts: null,
    request_body: null,
    response_body: null,
    ...partial,
  } as unknown as RequestLogDetail
}

function trace(): RequestTrace {
  return {
    request_id: 'req-1',
    events: [
      {
        seq: 1,
        stage: 'upstream_request',
        module: 'upstream',
        timestamp: '2026-12-17T00:00:00Z',
        duration_ms: 5,
        status: 'failed',
        error: 'upstream HTTP 502',
        details: { http_status: 502, tried: 2, error_summary: 'bad gateway' },
      },
    ],
    final_status: 'failed',
    failed_at_stage: 'upstream_request',
    total_duration_ms: 10,
    source: 'postgres',
  }
}

function mountPanel(props: Record<string, unknown>) {
  return mount(RequestDiagnosisPanel, {
    props: props as never,
    global: { plugins: [i18n] },
  })
}

describe('RequestDiagnosisPanel', () => {
  it('非限流族失败 ⇒ 显示类别、结论、证据、检查点与建议', () => {
    const wrapper = mountPanel({ log: log(), trace: trace(), context: 'overview' })
    expect(wrapper.find('[data-testid="request-diagnosis-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="diagnosis-category"]').text()).toBe('上游调用失败')
    expect(wrapper.get('[data-testid="diagnosis-summary"]').text()).toContain('upstream_request')
    expect(wrapper.get('[data-testid="diagnosis-summary"]').text()).toContain('provider_error')
    const facts = wrapper.get('[data-testid="diagnosis-facts"]').text()
    expect(facts).toContain('provider_error')
    expect(facts).toContain('502')
    expect(facts).toContain('bad gateway')
    expect(wrapper.findAll('[data-testid="diagnosis-checkpoints"] li')).toHaveLength(2)
    expect(wrapper.get('[data-testid="diagnosis-advice"]').text().length).toBeGreaterThan(5)
    // 已加载链路 ⇒ 不提示「未加载链路」。
    expect(wrapper.find('[data-testid="diagnosis-no-trace"]').exists()).toBe(false)
  })

  it('链路未加载且不在加载中 ⇒ 如实提示证据仅来自账本', () => {
    const wrapper = mountPanel({ log: log(), trace: null, traceLoading: false })
    expect(wrapper.find('[data-testid="diagnosis-no-trace"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="diagnosis-no-trace"]').text()).toContain('请求账本')
  })

  it('正在加载链路 ⇒ 不误报「未加载链路」', () => {
    const wrapper = mountPanel({ log: log(), trace: null, traceLoading: true })
    expect(wrapper.find('[data-testid="diagnosis-no-trace"]').exists()).toBe(false)
  })

  it('限流族不渲染（由限流卡负责）', () => {
    const wrapper = mountPanel({
      log: log({ request_status: 'rate_limited', error_kind: 'rate_limit_exceeded' }),
    })
    expect(wrapper.find('[data-testid="request-diagnosis-panel"]').exists()).toBe(false)
  })

  it('操作按钮：跳转 Key 设置页 / 该 Key 请求 / 路由与重试 / 流程', async () => {
    pushMock.mockClear()
    const wrapper = mountPanel({ log: log(), trace: trace(), context: 'overview' })
    await wrapper.get('[data-testid="diagnosis-open-settings"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/keys/42')
    await wrapper.get('[data-testid="diagnosis-open-requests"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith({ path: '/request-logs', query: { api_key_id: '42' } })
    await wrapper.get('[data-testid="diagnosis-goto-attempts"]').trigger('click')
    await wrapper.get('[data-testid="diagnosis-goto-flow"]').trigger('click')
    expect(wrapper.emitted('goto')).toEqual([['attempts'], ['flow']])
  })

  it('流程页签内不重复显示「查看流程 Trace」按钮', () => {
    const wrapper = mountPanel({ log: log(), trace: trace(), context: 'flow' })
    expect(wrapper.find('[data-testid="diagnosis-goto-attempts"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="diagnosis-goto-flow"]').exists()).toBe(false)
  })
})
