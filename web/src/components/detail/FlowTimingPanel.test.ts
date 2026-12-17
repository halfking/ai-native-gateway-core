// FlowTimingPanel.test.ts — 流程页签失败现场展示回归（2026-12-17）。
//
// 钉住三件事：
//   ① 诊断卡挂到流程页签顶部（限流族由限流卡负责，不重复渲染）；
//   ② 阶段名走 i18n（不再把 trace.stage.* 原始 key 印到页面）；
//   ③ 失败事件默认展开 details（http_status / error_summary），可切换收起。
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import type { RequestLogDetail } from '../../api/logs'
import type { RequestTrace } from '../../api/trace'
import zhCnRequestDetail from '../../locales/zh-CN/requestDetail'
import zhCnTrace from '../../locales/zh-CN/trace'

const traceFixture: RequestTrace = {
  request_id: 'req-1',
  events: [
    {
      seq: 1,
      stage: 'receive_request',
      stage_name: 'trace.stage.receive_request',
      module: 'gateway',
      timestamp: '2026-12-17T00:00:00Z',
      duration_ms: 1,
      status: 'success',
      details: { method: 'POST', path: '/v1/chat/completions' },
    },
    {
      seq: 2,
      stage: 'upstream_request',
      stage_name: 'trace.stage.upstream_request',
      module: 'upstream',
      timestamp: '2026-12-17T00:00:00Z',
      duration_ms: 25,
      status: 'failed',
      error: 'upstream HTTP 502: bad gateway',
      details: { http_status: 502, error_kind: 'provider_error', tried: 2, error_summary: 'bad gateway' },
    },
  ],
  final_status: 'failed',
  failed_at_stage: 'upstream_request',
  total_duration_ms: 26,
  source: 'postgres',
}

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
}))
vi.mock('../../api/trace', () => ({
  getRequestTrace: vi.fn(async () => traceFixture),
}))
vi.mock('../../api/request-journeys', () => ({
  getRequestJourney: vi.fn(async () => {
    throw new Error('no journey')
  }),
}))
vi.mock('../../api/dispatchJournal', () => ({
  fetchDispatchJournal: vi.fn(async () => null),
}))
vi.mock('../../api/dispatch', () => ({
  fetchWaterfallByRequestId: vi.fn(async () => ({ request: null, source: '' })),
}))
vi.mock('../../api/keys', () => ({
  getKeyDetail: vi.fn(async () => null),
}))

import FlowTimingPanel from './FlowTimingPanel.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': { requestDetail: zhCnRequestDetail, trace: zhCnTrace },
  },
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

describe('FlowTimingPanel', () => {
  it('阶段名本地化 + 失败事件默认展开 details + 顶部诊断卡', async () => {
    const wrapper = mount(FlowTimingPanel, {
      props: { requestId: 'req-1', log: log() },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    // ① 诊断卡在流程页签顶部出现（非限流族失败）。
    expect(wrapper.find('[data-testid="request-diagnosis-panel"]').exists()).toBe(true)

    // ② 阶段名本地化：上游请求 / 接收请求；不得出现原始 trace.stage.* key。
    const text = wrapper.text()
    expect(text).toContain('上游请求')
    expect(text).toContain('接收请求')
    expect(text).not.toContain('trace.stage.upstream_request')

    // ③ 失败事件的 details 默认展开（http_status=502 可见）；成功事件默认收起。
    const details = wrapper.findAll('[data-testid="flow-event-detail"]')
    expect(details).toHaveLength(1)
    expect(details[0].text()).toContain('http_status')
    expect(details[0].text()).toContain('502')
    expect(details[0].text()).toContain('bad gateway')

    // 可切换收起（点失败事件所在行的展开/收起按钮）。
    const toggle = wrapper.get('[data-testid="flow-event-detail"]').element.closest('.flow-item')!
    const btn = wrapper.findAll('[data-testid="flow-event-toggle"]').find((b) => b.element.closest('.flow-item') === toggle)!
    await btn.trigger('click')
    expect(wrapper.findAll('[data-testid="flow-event-detail"]')).toHaveLength(0)
  })

  it('限流族失败 ⇒ 顶部不渲染诊断卡（由限流卡负责）', async () => {
    const wrapper = mount(FlowTimingPanel, {
      props: {
        requestId: 'req-1',
        log: log({ request_status: 'rate_limited', error_kind: 'rate_limit_exceeded' }),
      },
      global: { plugins: [i18n] },
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="request-diagnosis-panel"]').exists()).toBe(false)
  })
})
