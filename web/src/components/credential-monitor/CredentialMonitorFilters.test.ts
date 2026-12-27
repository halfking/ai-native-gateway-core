// CredentialMonitorFilters.test.ts — 筛选/快捷过滤/批量入口的事件透传，
// 运行时 DOM 结构断言 + <style> 段断言（§4.7-4 拆分后的筛选行子组件）。
// L516（§7-3 同族面方案 0）收口：原先 4 条整份 .vue 源码断言拆分——
//   · top-bar-secondary／qf-active 的视觉规则收窄为只读 `<style>` 段（extractStyleBlocks，
//     剥 <script>、HTML 注释后抽 <style> 块再剥 CSS 注释），并配量具自证 describe；
//   · 类名挂载、快捷按钮激活态、批量按钮文案改为 mount 后的运行时 DOM 断言。
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import CredentialMonitorFilters from './CredentialMonitorFilters.vue'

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

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/credential-monitor/CredentialMonitorFilters.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

function mountFilters(props: Record<string, unknown> = {}) {
  return mount(CredentialMonitorFilters, {
    props: {
      availStateFilter: '',
      healthFilter: '',
      quickFilter: 'none',
      selectedCount: 0,
      canManage: true,
      ...props,
    },
  })
}

describe('CredentialMonitorFilters', () => {
  it('可用性/健康下拉 change 透传 update 事件', async () => {
    const w = mountFilters()
    const selects = w.findAll('select')
    await selects[0].setValue('ready')
    expect(w.emitted('update:availStateFilter')).toEqual([['ready']])
    await selects[1].setValue('warning')
    expect(w.emitted('update:healthFilter')).toEqual([['warning']])
  })

  it('快捷过滤按钮透传 update:quickFilter', async () => {
    const w = mountFilters()
    const buttons = w.findAll('.quick-filter-group button')
    await buttons[1].trigger('click')
    expect(w.emitted('update:quickFilter')).toEqual([['broken']])
    await buttons[2].trigger('click')
    expect(w.emitted('update:quickFilter')![1]).toEqual(['low-rate'])
  })

  it('批量按钮：透传 batch action；未选中或无权限时禁用', async () => {
    const w = mountFilters({ selectedCount: 3 })
    const [promoteBtn, demoteBtn] = w.findAll('button.btn-success, button.btn-danger')
    await promoteBtn.trigger('click')
    await demoteBtn.trigger('click')
    expect(w.emitted('batch')).toEqual([['promote'], ['demote']])

    const w2 = mountFilters({ selectedCount: 0 })
    expect((w2.find('button.btn-success').element as HTMLButtonElement).disabled).toBe(true)

    const w3 = mountFilters({ selectedCount: 3, canManage: false })
    expect((w3.find('button.btn-success').element as HTMLButtonElement).disabled).toBe(true)
  })

  // L516（§7-3 同族面方案 0）收口：原「源码断言」一条拆为运行时结构断言 + <style> 段断言。
  it('运行时结构断言：top-bar-secondary 类名挂载、快捷激活态、批量按钮文案', () => {
    const w = mountFilters({ quickFilter: 'none', selectedCount: 3 })
    expect(w.find('.top-bar.top-bar-secondary').exists()).toBe(true)
    const quickButtons = w.findAll('.quick-filter-group button')
    expect(quickButtons[0].classes()).toContain('qf-active')
    expect(quickButtons[1].classes()).not.toContain('qf-active')
    expect(w.text()).toContain('批量恢复')
    expect(w.text()).toContain('批量降级')

    const wBroken = mountFilters({ quickFilter: 'broken' })
    const brokenButtons = wBroken.findAll('.quick-filter-group button')
    expect(brokenButtons[1].classes()).toContain('qf-active')
    expect(brokenButtons[1].classes()).toContain('qf-bad')
    expect(brokenButtons[0].classes()).not.toContain('qf-active')
  })

  it('响应式样式段断言：top-bar-secondary 与 qf-active 视觉规则仍定义', () => {
    expect(styleSource).toMatch(/\.top-bar-secondary\s*\{[^}]*flex-wrap:\s*wrap/)
    expect(styleSource).toMatch(/\.qf-active\s*\{[^}]*border-color:/)
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { border-color: red; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { border-color: red; }</style>'</script>",
        '<style scoped>.qf-active { border-color: var(--accent); }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('.qf-active { border-color: var(--accent); }')
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的 .qf-active 选择器后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/\.qf-active\s*\{[^}]*border-color:/)
      const mutated = styleSource.replace(/\.qf-active\s*\{/g, '.qf-active-broken {')
      expect(mutated).not.toMatch(/\.qf-active\s*\{[^}]*border-color:/)
    })
  })
})
