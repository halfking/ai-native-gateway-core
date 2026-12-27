// CredentialMonitorView.test.ts — 装配层契约（§4.7-4 拆分后本视图只留装配）：
// 子组件引用、批量弹窗 AppModal 承载、详情抽屉 v-model 装配、无手写弹层/表格遗留。
// L519（§7-3 同族面方案 0）收口：原 12 条整份 .vue 源码断言（子组件引用 5＋AppModal 承载 3＋
// 无遗留 3＋无碎片断点 1）拆分——子组件/弹窗/抽屉装配转运行时 mount 断言（子组件桩＋api/store mock）；
// 无 @media (max-width:) 收窄为只读 <style> 段（extractStyleBlocks 剥 <script> 与 HTML 注释后抽
// <style> 块、再剥 CSS 注释），并配量具自证 describe。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { defineComponent } from 'vue'
import CredentialMonitorView from './CredentialMonitorView.vue'

const api = vi.hoisted(() => ({
  getCredentialMonitorSummary: vi.fn(),
  promoteCredential: vi.fn(),
  demoteCredential: vi.fn(),
}))

vi.mock('../api', () => ({
  getCredentialMonitorSummary: api.getCredentialMonitorSummary,
  promoteCredential: api.promoteCredential,
  demoteCredential: api.demoteCredential,
}))
vi.mock('../composables/useCredentialLabels', () => ({
  useCredentialLabels: () => ({
    credentialDisplayName: (_id: number, fallback: string) => fallback,
    loadCredentialLabels: async () => undefined,
  }),
}))
vi.mock('../store', () => ({ isSuperAdmin: () => true }))
vi.mock('../i18n/errorSurface', () => ({ surfaceError: () => 'err' }))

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

const vueSource = readFileSync(resolve(process.cwd(), 'src/views/CredentialMonitorView.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': {
      credentialMonitor: {
        page: { title: '凭据监控' },
        error: { selectFirst: '请先选择凭据', batchFailed: '批量失败' },
      },
    },
  },
})

function credentialFixture(overrides: Record<string, unknown> = {}) {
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
    total_requests: 10,
    concurrency_limit: 5,
    concurrency_limit_auto: null,
    effective_concurrency: 5,
    broken_model_count: 0,
    aggregated_success_rate: 1,
    model_total: 2,
    model_available: 2,
    models: [],
    ...overrides,
  }
}

const CredentialMonitorTableStub = defineComponent({
  name: 'CredentialMonitorTable',
  props: ['rows', 'selectedIds'],
  emits: ['toggle-all', 'toggle', 'open'],
  template: '<div class="table-stub" />',
})
const CredentialMonitorFiltersStub = defineComponent({
  name: 'CredentialMonitorFilters',
  props: ['availStateFilter', 'healthFilter', 'quickFilter', 'selectedCount', 'canManage'],
  emits: ['batch'],
  template: '<div class="filters-stub" />',
})
const CredentialDetailDrawerStub = defineComponent({
  name: 'CredentialDetailDrawer',
  props: ['modelValue'],
  emits: ['update:modelValue', 'refresh-list'],
  template: '<div class="drawer-stub" />',
})
const AppDrawerStub = defineComponent({
  name: 'AppDrawer',
  template: '<div class="app-drawer-stub" />',
})

function mountView() {
  return mount(CredentialMonitorView, {
    global: {
      plugins: [i18n],
      stubs: {
        RouterLink: { template: '<a><slot /></a>' },
        CredentialMonitorTable: CredentialMonitorTableStub,
        CredentialMonitorFilters: CredentialMonitorFiltersStub,
        CredentialDetailDrawer: CredentialDetailDrawerStub,
        AppDrawer: AppDrawerStub,
      },
    },
  })
}

describe('CredentialMonitorView（装配层）', () => {
  beforeEach(() => {
    api.getCredentialMonitorSummary.mockReset()
    api.promoteCredential.mockReset()
    api.demoteCredential.mockReset()
    api.getCredentialMonitorSummary.mockResolvedValue({ credentials: [credentialFixture()], meta: null })
  })

  it('引用 credential-monitor 子组件与 ui 组件', async () => {
    const w = mountView()
    await flushPromises()
    expect(w.findComponent({ name: 'CredentialMonitorFilters' }).exists()).toBe(true)
    expect(w.findComponent({ name: 'CredentialMonitorTable' }).exists()).toBe(true)
    expect(w.findComponent({ name: 'CredentialDetailDrawer' }).exists()).toBe(true)
    expect(w.findComponent({ name: 'AppModal' }).exists()).toBe(true)
    expect(w.findComponent({ name: 'StatsRow' }).exists()).toBe(true)
    expect(w.findAllComponents({ name: 'StatCard' })).toHaveLength(4)
    w.unmount()
  })

  it('批量弹窗迁 ui/AppModal sm；详情抽屉 v-model 装配', async () => {
    const w = mountView()
    await flushPromises()
    const modal = w.findComponent({ name: 'AppModal' })
    expect(modal.exists()).toBe(true)
    expect(modal.props('size')).toBe('sm')
    expect(modal.props('modelValue')).toBe(false)

    // 选中一行后由筛选栏 batch 事件打开弹窗（v-model 绑定生效）
    w.findComponent({ name: 'CredentialMonitorTable' }).vm.$emit('toggle', 5)
    await flushPromises()
    w.findComponent({ name: 'CredentialMonitorFilters' }).vm.$emit('batch', 'promote')
    await flushPromises()
    expect(w.findComponent({ name: 'AppModal' }).props('modelValue')).toBe(true)

    // 表格 open 事件写入 selectedCred，经 v-model 传给详情抽屉
    const cred = credentialFixture()
    w.findComponent({ name: 'CredentialMonitorTable' }).vm.$emit('open', cred)
    await flushPromises()
    expect(w.findComponent({ name: 'CredentialDetailDrawer' }).props('modelValue')).toEqual(cred)
    w.unmount()
  })

  it('无手写 drawer-backdrop / 手写表格遗留（视觉结构已下沉子组件）', async () => {
    const w = mountView()
    await flushPromises()
    expect(w.find('.drawer-backdrop').exists()).toBe(false)
    expect(w.find('table').exists()).toBe(false)
    // 抽屉壳由 CredentialDetailDrawer 承载，视图不直接渲染通用抽屉组件
    expect(w.findComponent({ name: 'AppDrawer' }).exists()).toBe(false)
    expect(w.find('.app-drawer-stub').exists()).toBe(false)
    w.unmount()
  })

  it('保留 720px 之外无新增碎片断点（行1工具栏无 media）', () => {
    expect(styleSource).not.toMatch(/@media\s*\(max-width:/)
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.media-fake { @media (max-width: 720px) { display: none; } }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>@media (max-width: 720px) { display: none; }</style>'</script>",
        '<style scoped>.page-container { display: flex; }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('.page-container { display: flex; }')
      expect(extractStyleBlocks(sample)).not.toContain('media-fake')
      expect(extractStyleBlocks(sample)).not.toContain('decoy')
    })

    it('负控：向 styleSource 注入碎片断点后，同一断言必不通过', () => {
      expect(styleSource).not.toMatch(/@media\s*\(max-width:/)
      const mutated = `${styleSource}\n@media (max-width: 720px) { .page-container { display: none; } }`
      expect(mutated).toMatch(/@media\s*\(max-width:/)
    })
  })
})
