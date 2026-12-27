// CredentialDetailDrawer.test.ts — 抽屉开合（v-model 单向流）、AppDrawer 关闭
// 委托回写 null、详情数据加载委托 refresh-list，以及运行时结构断言＋<style> 段断言
// （AppDrawer/AppModal 承载、640px 白名单断点、无 drawer-backdrop 遗留）。
// L517（§7-3 同族面方案 0）收口：原整份 .vue 源码断言拆分——承载组件（AppDrawer／6×AppModal sm）、
// 外壳宽度 prop、无手写 drawer 类名遗留转运行时组件/DOM 断言；640px 白名单断点收窄为只读 `<style>` 段
// （extractStyleBlocks 剥 <script> 与 HTML 注释后抽 <style> 块、再剥 CSS 注释），并配量具自证 describe。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import CredentialDetailDrawer from './CredentialDetailDrawer.vue'
import { getCredentialMonitorSummary } from '../../api'
import type { CredentialMonitorSummary } from '../../api'

// 完全自包含的模块 mock：不 importOriginal（真实 api 模块链会连带触发
// 本环境 jsdom localStorage 缺失的存量问题）；工厂内不引用顶层变量
// （vi.mock 会被提升到文件最前，顶层 const 尚未初始化）。
vi.mock('../../api', () => {
  const detail = {
    id: 5,
    label: 'cred-5-detail',
    provider_id: 11,
    provider_name: 'provider-a',
    availability_state: 'ready',
    health_status: 'healthy',
    quota_state: 'ok',
    consecutive_failures: 0,
    manual_disabled: false,
    total_requests: 100,
    concurrency_limit: 5,
    concurrency_limit_auto: null,
    effective_concurrency: 5,
    models: [],
  }
  return {
    getCredentialMonitorSummary: vi.fn(async () => ({ credentials: [detail], meta: null })),
    getCredentialDecisions: vi.fn(async () => ({ decisions: [] })),
    getCredentialFpSlotStats: vi.fn(async () => ({ unlimited: true, message: 'no slots' })),
    getSlidingWindow: vi.fn(async () => ({ entries: [], source: 'redis', stats: { error_kinds: {} } })),
    getModelHistory: vi.fn(async () => ({ events: [] })),
    promoteCredential: vi.fn(async () => ({})),
    demoteCredential: vi.fn(async () => ({})),
    setConcurrencyAuto: vi.fn(async () => ({})),
    toggleModelAvailability: vi.fn(async () => ({})),
    clearManualDisabled: vi.fn(async () => ({})),
    setManualDisabled: vi.fn(async () => ({})),
  }
})

// useCredentialLabels 内部引用真实 api/credential-monitor → store 模块链，
// 同样会触发本环境 jsdom localStorage 缺失问题；以最小替身隔离。
vi.mock('../../composables/useCredentialLabels', () => ({
  useCredentialLabels: () => ({
    credentialDisplayName: (_id: number, fallback: string) => fallback,
    loadCredentialLabels: async () => undefined,
  }),
}))

// store.ts 在模块顶层读取 localStorage（本环境未定义，即存量 40 文件失败
// 的同一环境问题）；组件仅用 isSuperAdmin，以替身隔离。
vi.mock('../../store', () => ({
  isSuperAdmin: () => true,
  getCurrentTenantId: () => 'default',
}))

function extractStyleBlocks(sfc: string): string {
  const withoutScripts = sfc.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '')
  const withoutHtmlComments = withoutScripts.replace(/<!--[\s\S]*?-->/g, '')
  const blocks: string[] = []
  const re = /<style\b[^>]*>([\s\S]*?)<\/style>/gi
  let m: RegExpExecArray | null
  while ((m = re.exec(withoutHtmlComments)) !== null) {
    blocks.push(m[1])
  }
  return blocks.join('\n')
}

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/credential-monitor/CredentialDetailDrawer.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      common: { button: { close: '关闭' } },
      credentialMonitor: {
        drawer: { tab: { overview: '概览', models: '模型', requests: '历史' } },
        chart: { allHealthy: '全绿', errorsTitle: '错误分布', errorsWhenHealthy: '无错误' },
        error: { clearFailed: '清除失败' },
      },
    },
  },
})

function makeSummary(overrides: Partial<CredentialMonitorSummary> = {}): CredentialMonitorSummary {
  return {
    id: 5,
    label: 'cred-5',
    provider_id: 11,
    provider_name: 'provider-a',
    availability_state: 'ready',
    health_status: 'healthy',
    quota_state: 'ok',
    consecutive_failures: 0,
    manual_disabled: false,
    total_requests: 100,
    concurrency_limit: 5,
    concurrency_limit_auto: null,
    effective_concurrency: 5,
    models: [],
    ...overrides,
  } as CredentialMonitorSummary
}

function mountDrawer(modelValue: CredentialMonitorSummary | null) {
  return mount(CredentialDetailDrawer, {
    props: { modelValue },
    global: { plugins: [i18n], stubs: { Teleport: true } },
    attachTo: document.body,
  })
}

describe('CredentialDetailDrawer', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    vi.clearAllMocks()
  })

  it('modelValue=null 不渲染；传入凭据后渲染 AppDrawer 面板并拉取详情', async () => {
    const w = mountDrawer(null)
    expect(w.find('.app-drawer').exists()).toBe(false)

    await w.setProps({ modelValue: makeSummary() })
    expect(w.find('.app-drawer').exists()).toBe(true)
    await flushPromises()
    expect(vi.mocked(getCredentialMonitorSummary)).toHaveBeenCalled()
    // 详情加载完成后经 update:modelValue 回写完整明细
    const writes = w.emitted('update:modelValue')!
    expect(writes.some((args) => (args[0] as CredentialMonitorSummary)?.label === 'cred-5-detail')).toBe(true)
    // 首次打开不强制刷列表（仅刷新详情时刷，保持原视图行为）
    expect(w.emitted('refresh-list')).toBeUndefined()
    w.unmount()
  })

  it('AppDrawer 遮罩关闭委托回写 update:modelValue=null', async () => {
    const w = mountDrawer(makeSummary())
    await flushPromises()
    await w.find('.app-drawer').trigger('click')
    const writes = w.emitted('update:modelValue')!
    expect(writes[writes.length - 1]).toEqual([null])
    w.unmount()
  })

  it('概览 tab 渲染状态概览与并发限流区块', async () => {
    const w = mountDrawer(makeSummary())
    await flushPromises()
    expect(w.text()).toContain('状态概览')
    expect(w.text()).toContain('并发限流')
    expect(w.text()).toContain('provider-a')
    w.unmount()
  })

  // L517（§7-3 同族面方案 0）收口：承载组件/宽度 prop/无手写弹层遗留转运行时；断点白名单收窄 <style> 段。
  it('运行时结构断言：AppDrawer/AppModal sm 承载、外壳宽度与无手写弹层遗留', async () => {
    const w = mountDrawer(makeSummary())
    await flushPromises()
    const drawer = w.findComponent({ name: 'AppDrawer' })
    expect(drawer.exists()).toBe(true)
    // 外壳宽度保持原 drawer-panel-wide 视觉
    expect(drawer.props('width')).toBe('min(1000px, 95vw)')
    // 6 个确认弹窗全部 AppModal（sm 档）
    const modals = w.findAllComponents({ name: 'AppModal' })
    expect(modals).toHaveLength(6)
    expect(modals.every((m) => m.props('size') === 'sm')).toBe(true)
    // 无手写 drawer-backdrop / drawer-panel 遗留
    expect(w.find('.drawer-backdrop').exists()).toBe(false)
    expect(w.find('.drawer-panel').exists()).toBe(false)
    w.unmount()
  })

  it('响应式样式段断言：640px 白名单断点，无 700–960 碎片断点', () => {
    // 断点只允许白名单值（640 为存量过渡值）
    expect(styleSource).toMatch(/@media \(max-width: 640px\)/)
    expect(styleSource).not.toMatch(/max-width: (700|720|760|800|900|960)px/)
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { max-width: 640px; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { max-width: 640px; }</style>'</script>",
        '<style scoped>@media (max-width: 640px) { .x { display: none; } }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('@media (max-width: 640px) { .x { display: none; } }')
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的 640px 媒体查询后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/@media \(max-width: 640px\)/)
      const mutated = styleSource.replace(/@media \(max-width: 640px\)/g, '@media (max-width: 600px)')
      expect(mutated).not.toMatch(/@media \(max-width: 640px\)/)
    })
  })
})
