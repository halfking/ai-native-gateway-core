/**
 * PluginMount.spec.ts — 插件 iframe 宿主 DOM 侧安全门测试。
 *
 * 判据：只有「同源（event.origin === window.location.origin）」且
 * 「来源就是本宿主 iframe 的 contentWindow」的消息才会被处理；
 * 通过校验后再走协议形状解析，合法请求必须回 ack（targetOrigin 为当前 origin），
 * 未知类型静默丢弃不回话。
 *
 * 协议形状层由 pluginIframeBridge.spec.ts 覆盖；这里钉 DOM 侧的两道门。
 */
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import PluginMount from './PluginMount.vue'
import { PLUGIN_BRIDGE_PROTOCOL } from '@/lib/shell/hyper/pluginIframeBridge'

const mocks = vi.hoisted(() => ({
  routeParams: { pluginId: 'demo-plugin', pagePath: ['index.html'] } as Record<string, unknown>,
  backRequest: vi.fn(),
  registerPageTitle: vi.fn(),
  bumpEpoch: vi.fn(),
  navLog: vi.fn(),
  reportError: vi.fn(),
}))

vi.mock('vue-router', () => ({ useRoute: () => ({ params: mocks.routeParams }) }))
vi.mock('@/lib/shell/hyper/back', () => ({
  back: { request: (...args: unknown[]) => mocks.backRequest(...args) },
}))
vi.mock('@/lib/shell/hyper/title', () => ({
  titleResolver: {
    registerPageTitle: (...args: unknown[]) => mocks.registerPageTitle(...args),
    bumpEpoch: (...args: unknown[]) => mocks.bumpEpoch(...args),
  },
}))
vi.mock('@/lib/shell/hyper/context', () => ({
  navigation: { log: (...args: unknown[]) => mocks.navLog(...args) },
}))
vi.mock('@/utils/errorReporter', () => ({
  reportError: (...args: unknown[]) => mocks.reportError(...args),
}))

function makeRequest(type: string, extra: Record<string, unknown> = {}) {
  return {
    protocol: PLUGIN_BRIDGE_PROTOCOL,
    version: 1,
    type,
    requestId: 'req-1',
    ...extra,
  }
}

function iframeWindowOf(wrapper: VueWrapper): Window {
  const el = wrapper.find('iframe').element as HTMLIFrameElement
  const win = el.contentWindow
  if (!win) throw new Error('jsdom iframe has no contentWindow')
  return win
}

async function flush() {
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

describe('PluginMount iframe host', () => {
  let wrapper: VueWrapper | null = null
  let postSpy: ReturnType<typeof vi.spyOn> | null = null

  beforeEach(() => {
    mocks.routeParams = { pluginId: 'demo-plugin', pagePath: ['index.html'] }
    mocks.backRequest.mockReset()
    mocks.registerPageTitle.mockReset()
    mocks.bumpEpoch.mockReset()
    mocks.navLog.mockReset()
    mocks.reportError.mockReset()
    mocks.backRequest.mockResolvedValue('navigated')
    mocks.registerPageTitle.mockReturnValue(true)
    mocks.bumpEpoch.mockReturnValue(1)
  })

  afterEach(() => {
    postSpy?.mockRestore()
    postSpy = null
    wrapper?.unmount()
    wrapper = null
  })

  function mountHost() {
    wrapper = mount(PluginMount, { attachTo: document.body })
    const frameWindow = iframeWindowOf(wrapper)
    postSpy = vi.spyOn(frameWindow, 'postMessage').mockImplementation(() => {})
    return wrapper
  }

  function dispatchMessage(
    target: VueWrapper,
    data: unknown,
    opts: { origin?: string; source?: MessageEventSource | null } = {},
  ) {
    const origin = opts.origin ?? window.location.origin
    const source = 'source' in opts ? opts.source : iframeWindowOf(target)
    window.dispatchEvent(new MessageEvent('message', { data, origin, source }))
  }

  it('renders a same-origin iframe src derived from encoded route params', () => {
    mocks.routeParams = { pluginId: 'session-manager', pagePath: ['sessions', 'a b.html'] }
    const w = mountHost()
    const iframe = w.find('iframe')
    expect(iframe.attributes('src')).toBe('/plugins/session-manager/sessions/a%20b.html')
    expect(iframe.attributes('title')).toBe('plugin-session-manager')
  })

  it('accepts pagePath given as a single string segment', () => {
    mocks.routeParams = { pluginId: 'demo-plugin', pagePath: 'index.html' }
    const w = mountHost()
    expect(w.find('iframe').attributes('src')).toBe('/plugins/demo-plugin/index.html')
  })

  it('rejects a same-origin message when event.source is not the mounted iframe', async () => {
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:navigate-back'), { source: window })
    await flush()
    expect(mocks.backRequest).not.toHaveBeenCalled()
    expect(mocks.registerPageTitle).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()

    // 另一个窗口对象（伪造同页其他 iframe）同样被拒。
    const otherFrame = document.createElement('iframe')
    document.body.appendChild(otherFrame)
    if (otherFrame.contentWindow) {
      dispatchMessage(w, makeRequest('hyper:navigate-back'), { source: otherFrame.contentWindow })
      await flush()
    }
    otherFrame.remove()
    expect(mocks.backRequest).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()
  })

  it('rejects a message from a different origin even when event.source is the iframe', async () => {
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:navigate-back'), { origin: 'https://evil.example' })
    await flush()
    expect(mocks.backRequest).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()
    expect(mocks.reportError).not.toHaveBeenCalled()
  })

  it('handles navigate-back from the same-origin iframe and acks with targetOrigin=window.origin', async () => {
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:navigate-back', { requestId: 'nav-1' }))
    await flush()

    expect(mocks.backRequest).toHaveBeenCalledTimes(1)
    expect(mocks.backRequest).toHaveBeenCalledWith('button')
    expect(postSpy).toHaveBeenCalledTimes(1)
    expect(postSpy).toHaveBeenCalledWith(
      {
        protocol: PLUGIN_BRIDGE_PROTOCOL,
        version: 1,
        type: 'hyper:ack',
        requestId: 'nav-1',
        ok: true,
      },
      window.location.origin,
    )
  })

  it('acks navigate-back as ok:false when the back outcome is not navigated/dismissed-overlay', async () => {
    mocks.backRequest.mockResolvedValue('unsupported')
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:navigate-back', { requestId: 'nav-2' }))
    await flush()

    expect(postSpy).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'hyper:ack', requestId: 'nav-2', ok: false, error: 'unsupported' }),
      window.location.origin,
    )
  })

  it('registers the page title on hyper:set-title and acks ok', async () => {
    mocks.bumpEpoch.mockReturnValue(7)
    mocks.registerPageTitle.mockReturnValue(true)
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:set-title', { title: 'Sessions', requestId: 'title-1' }))
    await flush()

    expect(mocks.bumpEpoch).toHaveBeenCalledWith('plugin-host:demo-plugin:index.html')
    expect(mocks.registerPageTitle).toHaveBeenCalledWith('plugin-host:demo-plugin:index.html', {
      title: 'Sessions',
      epoch: 7,
    })
    expect(postSpy).toHaveBeenCalledWith(
      {
        protocol: PLUGIN_BRIDGE_PROTOCOL,
        version: 1,
        type: 'hyper:ack',
        requestId: 'title-1',
        ok: true,
      },
      window.location.origin,
    )
  })

  it('acks hyper:set-title as ok:false (stale-epoch) when the resolver rejects it', async () => {
    mocks.registerPageTitle.mockReturnValue(false)
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:set-title', { title: 'Old', requestId: 'title-2' }))
    await flush()

    expect(postSpy).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'hyper:ack', requestId: 'title-2', ok: false, error: 'stale-epoch' }),
      window.location.origin,
    )
  })

  it('silently drops unknown message types without ack or handler calls', async () => {
    const w = mountHost()
    dispatchMessage(w, makeRequest('hyper:arbitrary-call', { requestId: 'x-1' }))
    dispatchMessage(w, { hello: 'world' })
    await flush()

    expect(mocks.backRequest).not.toHaveBeenCalled()
    expect(mocks.registerPageTitle).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()
  })

  it('removes the window listener and logs navigation on unmount', async () => {
    const w = mountHost()
    const frameWindow = iframeWindowOf(w)
    w.unmount()
    wrapper = null

    window.dispatchEvent(
      new MessageEvent('message', {
        data: makeRequest('hyper:navigate-back'),
        origin: window.location.origin,
        source: frameWindow,
      }),
    )
    await flush()

    expect(mocks.navLog).toHaveBeenCalledWith(
      'plugin-host:demo-plugin:index.html',
      'plugin-host:unmount',
      'committed',
    )
    expect(mocks.backRequest).not.toHaveBeenCalled()
    expect(postSpy).not.toHaveBeenCalled()
  })
})
