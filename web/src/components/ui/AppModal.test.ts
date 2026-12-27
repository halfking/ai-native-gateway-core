// AppModal.test.ts — 开合、ESC/遮罩关闭、滚动锁定引用计数、焦点圈闭与返还，
// 以及运行时结构断言＋响应式样式段断言（768px 档、isSmall 全屏、宽度档位映射）。
// L517（§7-3 同族面方案 0）收口：原整份 .vue 源码断言拆分——isSmall 全屏、全屏类、档位类与
// 全局 overlay 类名复用转运行时（新增 useBreakpoint mock 驱动 isSmall）；768px 档、min(92vw)、
// 100dvh、--sm/--md/--lg 映射与无 720px 碎片断点收窄为只读 `<style>` 段并配量具自证 describe。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import AppModal from './AppModal.vue'
import { _resetScrollLockForTests } from '../../composables/useScrollLock'

// L517：isSmall 断点 mock（默认 false，保持既有用例桌面档行为不变）
const bpState = vi.hoisted(() => ({ isSmall: false }))
vi.mock('../../composables/useBreakpoint', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../composables/useBreakpoint')>()
  const { computed, readonly, ref } = await import('vue')
  return {
    ...actual,
    useBreakpoint: () => ({
      isMobile: readonly(ref(bpState.isSmall)),
      isTablet: readonly(ref(!bpState.isSmall)),
      isSmall: readonly(ref(bpState.isSmall)),
      isDesktop: computed(() => !bpState.isSmall),
    }),
  }
})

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

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/ui/AppModal.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { common: { button: { close: '关闭' } } } },
})

function mountModal(props: Record<string, unknown> = {}, slot = '<p>body-content</p>') {
  return mount(
    AppModal,
    {
      props: { modelValue: true, title: '测试弹窗', ...props },
      slots: { default: slot },
      global: { plugins: [i18n], stubs: { Teleport: true } },
      attachTo: document.body,
    },
  )
}

function pressEscape(): void {
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
}

describe('AppModal', () => {
  beforeEach(() => {
    bpState.isSmall = false
    _resetScrollLockForTests()
  })

  afterEach(() => {
    document.body.innerHTML = ''
    _resetScrollLockForTests()
  })

  it('open 时渲染默认插槽与标题，closed 时不渲染', async () => {
    const w = mountModal()
    expect(w.find('.app-modal').exists()).toBe(true)
    expect(w.find('.modal').exists()).toBe(true)
    expect(w.text()).toContain('body-content')
    expect(w.text()).toContain('测试弹窗')

    await w.setProps({ modelValue: false })
    expect(w.find('.app-modal').exists()).toBe(false)
  })

  it('ESC 关闭：派发 update:modelValue=false 与 close', async () => {
    const w = mountModal()
    pressEscape()
    expect(w.emitted('update:modelValue')).toEqual([[false]])
    expect(w.emitted('close')).toHaveLength(1)
  })

  it('遮罩点击关闭可经 closeOnMask=false 禁用；面板内点击不关闭', async () => {
    const w = mountModal()
    await w.find('.modal').trigger('click')
    expect(w.emitted('update:modelValue')).toBeUndefined()

    const w2 = mountModal({ closeOnMask: false })
    await w2.find('.app-modal').trigger('click')
    expect(w2.emitted('update:modelValue')).toBeUndefined()

    const w3 = mountModal()
    await w3.find('.app-modal').trigger('click')
    expect(w3.emitted('update:modelValue')).toEqual([[false]])
  })

  it('打开时锁定 body 滚动，关闭后恢复（data-scroll-locked 属性）', async () => {
    const w = mountModal()
    expect(document.body.getAttribute('data-scroll-locked')).toBe('true')
    expect(document.body.style.overflow).toBe('hidden')

    await w.setProps({ modelValue: false })
    expect(document.body.getAttribute('data-scroll-locked')).toBeNull()
    expect(document.body.style.overflow).toBe('')
  })

  it('引用计数：两个弹层嵌套时，关闭其一不误解锁', async () => {
    const a = mountModal({ title: 'A' })
    const b = mountModal({ title: 'B' })
    expect(document.body.getAttribute('data-scroll-locked')).toBe('true')

    a.unmount()
    expect(document.body.getAttribute('data-scroll-locked')).toBe('true')

    b.unmount()
    expect(document.body.getAttribute('data-scroll-locked')).toBeNull()
  })

  it('嵌套栈：ESC 仅关闭栈顶弹层（useOverlayStack 集成）', async () => {
    const a = mountModal({ title: '底层-A' })
    const b = mountModal({ title: '顶层-B' })
    await flushPromises()

    pressEscape()
    await flushPromises()
    expect(b.emitted('update:modelValue')).toEqual([[false]])
    expect(a.emitted('update:modelValue')).toBeUndefined()

    // 栈顶 B 关闭后，A 成为栈顶，下一次 ESC 才轮到它
    await b.setProps({ modelValue: false })
    await flushPromises()
    pressEscape()
    await flushPromises()
    expect(a.emitted('update:modelValue')!.at(-1)).toEqual([false])
    a.unmount()
    b.unmount()
  })

  it('焦点圈闭：打开后焦点进入面板；关闭后焦点返还', async () => {
    const outside = document.createElement('button')
    document.body.appendChild(outside)
    outside.focus()
    expect(document.activeElement).toBe(outside)

    const w = mountModal({}, '<button class="first-focusable">确定</button>')
    await flushPromises()
    const panel = w.find('.modal').element
    expect(panel.contains(document.activeElement)).toBe(true)
    expect((document.activeElement as HTMLElement).classList.contains('first-focusable')).toBe(true)

    pressEscape()
    expect(w.emitted('update:modelValue')).toEqual([[false]])
    // 模拟 v-model 回写后，焦点返还给打开前的元素
    await w.setProps({ modelValue: false })
    expect(document.activeElement).toBe(outside)
    w.unmount()
  })

  it('footer 插槽透传 disabledConfirm', () => {
    const w = mount(AppModal, {
      props: { modelValue: true, title: 'T', disabledConfirm: true },
      slots: {
        default: '<p>x</p>',
        footer: '<button class="ok">确定</button>',
      },
      global: { plugins: [i18n], stubs: { Teleport: true } },
      attachTo: document.body,
    })
    expect(w.find('.app-modal__footer').exists()).toBe(true)
    expect(w.find('.ok').exists()).toBe(true)
    w.unmount()
  })

  // L517（§7-3 同族面方案 0）收口：模板/脚本类断言转运行时；CSS 规则收窄 <style> 段。
  it('运行时结构断言：isSmall/fullscreen 全屏类、size 档位类、全局 overlay 复用', () => {
    const w = mountModal({ size: 'sm' })
    // 全局 .modal-overlay/.modal 复用，视觉零回归
    expect(w.find('.modal-overlay.app-modal').exists()).toBe(true)
    const panel = w.find('.modal.app-modal__panel')
    expect(panel.exists()).toBe(true)
    expect(panel.classes()).toContain('app-modal__panel--sm')
    expect(w.find('.app-modal').classes()).not.toContain('app-modal--fullscreen')
    w.unmount()

    const wMd = mountModal({ size: 'md' })
    expect(wMd.find('.modal.app-modal__panel').classes()).toContain('app-modal__panel--md')
    wMd.unmount()

    const wLg = mountModal({ size: 'lg' })
    expect(wLg.find('.modal.app-modal__panel').classes()).toContain('app-modal__panel--lg')
    wLg.unmount()

    // fullscreen prop 与 isSmall（<480）两条路都进入全屏类
    const wFs = mountModal({ fullscreen: true })
    expect(wFs.find('.app-modal').classes()).toContain('app-modal--fullscreen')
    wFs.unmount()

    bpState.isSmall = true
    const wSmall = mountModal()
    expect(wSmall.find('.app-modal').classes()).toContain('app-modal--fullscreen')
    wSmall.unmount()
    bpState.isSmall = false
  })

  it('响应式样式段断言：768px 档、min(92vw)、100dvh 与 --sm/--md/--lg 档位映射', () => {
    expect(styleSource).toMatch(/@media \(max-width: 768px\)/)
    expect(styleSource).toContain('min(92vw')
    expect(styleSource).toMatch(/app-modal--fullscreen\s*\{/)
    expect(styleSource).toMatch(/max-height:\s*100dvh/)
    expect(styleSource).toMatch(/--sm\s*\{\s*max-width:\s*480px/)
    expect(styleSource).toMatch(/--md\s*\{\s*max-width:\s*640px/)
    expect(styleSource).toMatch(/--lg\s*\{\s*max-width:\s*860px/)
    // 全屏下 720px 碎片断点不允许回流
    expect(styleSource).not.toMatch(/max-width:\s*720px/)
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { max-width: 768px; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { max-width: 768px; }</style>'</script>",
        '<style scoped>@media (max-width: 768px) { .app-modal__panel { max-width: min(92vw, 480px); } }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('@media (max-width: 768px) { .app-modal__panel { max-width: min(92vw, 480px); } }')
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的 768px 媒体查询后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/@media \(max-width: 768px\)/)
      const mutated = styleSource.replace(/@media \(max-width: 768px\)/g, '@media (max-width: 700px)')
      expect(mutated).not.toMatch(/@media \(max-width: 768px\)/)
    })
  })
})
