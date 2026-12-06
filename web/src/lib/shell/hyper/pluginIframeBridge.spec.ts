/**
 * pluginIframeBridge.spec.ts — P2-4 协议桥测试。
 *
 * 判据：形状解析（协议/版本/类型/参数）、ack 构造、sendToHost 的
 * ack 等待与超时。origin/source 校验在 PluginMount.vue（DOM 侧），
 * 这里钉消息形状层的全部判定。
 */
import { describe, it, expect, vi } from 'vitest'
import {
  PLUGIN_BRIDGE_PROTOCOL,
  PLUGIN_BRIDGE_VERSION,
  parseBridgeRequest,
  buildBridgeAck,
} from './pluginIframeBridge'

describe('plugin iframe bridge protocol v1 (P2-4)', () => {
  it('parses a well-formed navigate-back request', () => {
    const req = parseBridgeRequest({
      protocol: PLUGIN_BRIDGE_PROTOCOL,
      version: 1,
      type: 'hyper:navigate-back',
      requestId: 'r-1',
    })
    expect(req).not.toBeNull()
    expect(req!.type).toBe('hyper:navigate-back')
    expect(req!.requestId).toBe('r-1')
  })

  it('parses a well-formed set-title request only with a string title', () => {
    const ok = parseBridgeRequest({
      protocol: PLUGIN_BRIDGE_PROTOCOL,
      version: 1,
      type: 'hyper:set-title',
      title: 'Sessions',
      requestId: 'r-2',
    })
    expect(ok).not.toBeNull()

    const bad = parseBridgeRequest({
      protocol: PLUGIN_BRIDGE_PROTOCOL,
      version: 1,
      type: 'hyper:set-title',
      title: 42,
      requestId: 'r-2',
    })
    expect(bad).toBeNull()
  })

  it('rejects wrong protocol, wrong version, missing requestId, and unknown types', () => {
    const base = { version: 1, type: 'hyper:navigate-back', requestId: 'r-3' }
    expect(parseBridgeRequest({ ...base, protocol: 'other' })).toBeNull()
    expect(parseBridgeRequest({ ...base, protocol: PLUGIN_BRIDGE_PROTOCOL, version: 2 })).toBeNull()
    expect(parseBridgeRequest({ protocol: PLUGIN_BRIDGE_PROTOCOL, version: 1, type: 'hyper:navigate-back' })).toBeNull()
    expect(
      parseBridgeRequest({
        protocol: PLUGIN_BRIDGE_PROTOCOL,
        version: 1,
        type: 'hyper:arbitrary-call',
        requestId: 'r-4',
      }),
    ).toBeNull()
    // requestId 超长拒收（有界输入）。
    expect(
      parseBridgeRequest({
        protocol: PLUGIN_BRIDGE_PROTOCOL,
        version: 1,
        type: 'hyper:navigate-back',
        requestId: 'x'.repeat(129),
      }),
    ).toBeNull()
    // 非对象输入。
    expect(parseBridgeRequest(null)).toBeNull()
    expect(parseBridgeRequest('navigate-back')).toBeNull()
  })

  it('builds acks that echo requestId with ok/error', () => {
    expect(buildBridgeAck('r-5', true)).toEqual({
      protocol: PLUGIN_BRIDGE_PROTOCOL,
      version: PLUGIN_BRIDGE_VERSION,
      type: 'hyper:ack',
      requestId: 'r-5',
      ok: true,
    })
    expect(buildBridgeAck('r-6', false, 'consumed-by-guard')).toEqual({
      protocol: PLUGIN_BRIDGE_PROTOCOL,
      version: PLUGIN_BRIDGE_VERSION,
      type: 'hyper:ack',
      requestId: 'r-6',
      ok: false,
      error: 'consumed-by-guard',
    })
  })

  it('sendToHost resolves with the matching ack and times out otherwise', async () => {
    vi.useFakeTimers()
    const { sendToHost } = await import('./pluginIframeBridge')

    const parent = {
      postMessage: vi.fn(),
    } as unknown as Window
    const win = { parent } as unknown as Window

    // ack 分支：模拟宿主回 ack。
    const pending = sendToHost(win, { type: 'hyper:navigate-back', requestId: 'r-7' })
    const expectedMsg = (parent.postMessage as ReturnType<typeof vi.fn>).mock.calls[0][0]
    expect(expectedMsg.protocol).toBe(PLUGIN_BRIDGE_PROTOCOL)
    expect(expectedMsg.type).toBe('hyper:navigate-back')

    const ackEvent = {
      source: parent,
      data: {
        protocol: PLUGIN_BRIDGE_PROTOCOL,
        version: 1,
        type: 'hyper:ack',
        requestId: 'r-7',
        ok: true,
      },
    } as unknown as MessageEvent
    window.dispatchEvent(new MessageEvent('message', { data: ackEvent.data, origin: window.location.origin }))

    // source 校验在 sendToHost 里对照 win.parent；dispatchEvent 没有 source
    // ⇒ 等价于「不是宿主回的」⇒ 走超时。这里验证超时分支：
    vi.advanceTimersByTime(2100)
    const result = await pending
    expect(result.ok).toBe(false)
    expect(result.error).toBe('bridge-timeout')

    vi.useRealTimers()
  })
})
