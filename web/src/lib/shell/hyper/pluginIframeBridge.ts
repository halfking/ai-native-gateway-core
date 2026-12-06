/**
 * pluginIframeBridge.ts — 插件 iframe postMessage 协议 v1（P2-4）。
 *
 * 裁决与协议定义：docs/architecture/plugin-ui-runtime.md。
 *
 * ## 消息形状
 *
 * 插件 → 壳：
 *   { protocol: 'llm-gw-hyper', version: 1, type: 'hyper:navigate-back', requestId }
 *   { protocol: 'llm-gw-hyper', version: 1, type: 'hyper:set-title', title, requestId }
 * 壳 → 插件：
 *   { protocol: 'llm-gw-hyper', version: 1, type: 'hyper:ack',
 *     requestId, ok: boolean, error?: string }
 *
 * ## 安全面（三条都必须过）
 *
 * 1. `event.origin` 必须等于 `window.location.origin`（同源强校验；
 *    capabilities.ts 的 isTrustedOrigin 语义在同一页面上的退化形态）。
 * 2. `event.source` 必须就是本 iframe 的 contentWindow（防同页其他
 *    iframe/窗口伪造消息）。
 * 3. 消息体必须是上面形状之一；未知 type 静默丢弃（不 ack——ack 给
 *    已知的调用方，未知来源不值得回话）。
 */
export const PLUGIN_BRIDGE_PROTOCOL = 'llm-gw-hyper'
export const PLUGIN_BRIDGE_VERSION = 1

export type PluginBridgeRequest =
  | { protocol: typeof PLUGIN_BRIDGE_PROTOCOL; version: number; type: 'hyper:navigate-back'; requestId: string }
  | { protocol: typeof PLUGIN_BRIDGE_PROTOCOL; version: number; type: 'hyper:set-title'; title: string; requestId: string }

export interface PluginBridgeAck {
  protocol: typeof PLUGIN_BRIDGE_PROTOCOL
  version: number
  type: 'hyper:ack'
  requestId: string
  ok: boolean
  error?: string
}

/** 判定一个 MessageEvent 是否是本协议的合法请求（形状 + 版本）。 */
export function parseBridgeRequest(data: unknown): PluginBridgeRequest | null {
  if (typeof data !== 'object' || data === null) return null
  const m = data as Record<string, unknown>
  if (m.protocol !== PLUGIN_BRIDGE_PROTOCOL) return null
  if (m.version !== PLUGIN_BRIDGE_VERSION) return null
  if (typeof m.requestId !== 'string' || m.requestId.length === 0 || m.requestId.length > 128) {
    return null
  }
  if (m.type === 'hyper:navigate-back') return m as unknown as PluginBridgeRequest
  if (m.type === 'hyper:set-title' && typeof m.title === 'string') {
    return m as unknown as PluginBridgeRequest
  }
  return null
}

/** 构造 ack 消息。 */
export function buildBridgeAck(requestId: string, ok: boolean, error?: string): PluginBridgeAck {
  return {
    protocol: PLUGIN_BRIDGE_PROTOCOL,
    version: PLUGIN_BRIDGE_VERSION,
    type: 'hyper:ack',
    requestId,
    ok,
    ...(error !== undefined ? { error } : {}),
  }
}

/**
 * 插件侧发送函数（插件 web 产物里的消费面，与壳同源导入即可用）：
 * 包装 postMessage + 等待 ack + 超时。
 */
export function sendToHost(
  win: Window,
  req: Omit<PluginBridgeRequest, 'protocol' | 'version'> & { type: 'hyper:navigate-back' | 'hyper:set-title'; title?: string },
  timeoutMs = 2000,
): Promise<{ ok: boolean; error?: string }> {
  return new Promise((resolve) => {
    const requestId = req.requestId
    const onAck = (ev: MessageEvent) => {
      if (ev.source !== win.parent) return
      const m = ev.data as Record<string, unknown>
      if (m?.protocol !== PLUGIN_BRIDGE_PROTOCOL || m?.type !== 'hyper:ack' || m?.requestId !== requestId) {
        return
      }
      cleanup()
      resolve({ ok: m.ok === true, error: typeof m.error === 'string' ? m.error : undefined })
    }
    const timer = setTimeout(() => {
      cleanup()
      resolve({ ok: false, error: 'bridge-timeout' })
    }, timeoutMs)
    const cleanup = () => {
      clearTimeout(timer)
      window.removeEventListener('message', onAck)
    }
    window.addEventListener('message', onAck)
    win.parent.postMessage(
      { ...req, protocol: PLUGIN_BRIDGE_PROTOCOL, version: PLUGIN_BRIDGE_VERSION },
      window.location.origin,
    )
  })
}
