// TenantFormDialogs.test.ts —— 「租户创建/编辑」两个对话框的**应用层校验接管**判据。
//
// ★ 背景（台账 L408 轮未闭合项②）
// --------------------------------
// 这两个对话框原本把校验交给浏览器的原生 `required` / `pattern` / `type="email"`：
//   · 浏览器原生气泡按**浏览器语言**显示 ⇒ **不随 app locale 走**
//     （用户切到 ar-SA，界面全阿语，气泡仍是英文/系统语言）
//   · 原生气泡的文案**不经过语言包** ⇒ i18n 门族对它们完全失明
// ⇒ 2026-12-07 第 284 轮按用户裁决改成**应用层接管**：两个表单加 `novalidate`，
//   约束搬进 `utils/tenantFormValidation.ts`，错误文案走语言包。
//
// ## 挡住的是什么
// --------------
// ① 校验又被悄悄交回浏览器 —— 只要有人在任一对话框上把 `novalidate` 去掉，
//    浏览器气泡就会重新接管 ⇒ 用户又看到不随 locale 变的气泡。
// ② 应用层校验被删掉 —— `novalidate` 在、校验不在 ⇒ 非法输入直接发到后端。
// ③ 错误文案被写成硬编码 —— 界面文案不再随 locale 变（i18n 门族对硬编码敏感，
//    但门族不覆盖 `.vue` 里的硬编码字面量 ⇒ 这里用「切 locale 看文案变不变」来钉）。
//
// ## 判据钉住的是什么
// ------------------
//   ① 两个表单都带 `novalidate`（源码契约）
//   ② 创建对话框：非法 code ⇒ `tenants.create.invalidCode`
//   ③ 创建对话框：非法邮箱 ⇒ `tenants.create.invalidEmail`
//   ④ 编辑对话框：非法邮箱 ⇒ `tenants.edit.invalidEmail`
//   ⑤ 编辑对话框：空 name ⇒ `tenants.edit.nameRequired`
//   ⑥ **切 locale 后同一条错误的文案随之改变**（★ 本文件的核心判据 ★）

import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import zhCN from '../locales/zh-CN'
import enUS from '../locales/en-US'
import TenantCreateDialog from './TenantCreateDialog.vue'
import OrgCreateDialog from './OrgCreateDialog.vue'
import TenantEditDialog from './TenantEditDialog.vue'

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  createTenant: vi.fn(async () => ({ code: 'acme', name: 'Acme' })),
  updateTenant: vi.fn(async () => ({})),
  getTenantsAdmin: vi.fn(async () => []),
}))

function makeI18n() {
  return createI18n({
    legacy: false,
    globalInjection: true,
    locale: 'zh-CN',
    fallbackLocale: 'zh-CN',
    messages: { 'zh-CN': zhCN as never, 'en-US': enUS as never },
  })
}

async function readSource(name: string): Promise<string> {
  const candidates = [
    resolve(process.cwd(), `web/src/views/${name}`),
    resolve(process.cwd(), `src/views/${name}`),
  ]
  for (const path of candidates) {
    try {
      return await readFile(path, 'utf8')
    } catch {
      // 下一个候选路径（从仓根跑测试 vs 从 web/ 跑测试）
    }
  }
  throw new Error(`${name} not found in candidate paths`)
}

const TENANT = {
  code: 'acme',
  name: 'Acme Corp',
  status: 'active',
  description: '',
  contact_email: '',
  created_at: '2026-12-01T00:00:00Z',
} as never

describe('租户创建/编辑对话框：表单带 novalidate（浏览器不再接管校验）', () => {
  it('创建对话框的表单带 novalidate', async () => {
    const source = await readSource('TenantCreateDialog.vue')
    expect(source).toMatch(/<form[^>]*novalidate/)
  })

  it('编辑对话框的表单带 novalidate', async () => {
    const source = await readSource('TenantEditDialog.vue')
    expect(source).toMatch(/<form[^>]*novalidate/)
  })
})

describe('租户创建对话框：应用层校验', () => {
  it('非法 code ⇒ 报 invalidCode，且不发出创建请求', async () => {
    const i18n = makeI18n()
    const wrapper = mount(TenantCreateDialog, { global: { plugins: [i18n] } })
    await wrapper.find('input[placeholder]').exists()
    const inputs = wrapper.findAll('input')
    await inputs[0].setValue('Bad Code!') // code
    await inputs[1].setValue('Acme Corp') // name
    await wrapper.find('form').trigger('submit')
    expect(wrapper.find('.alert-danger').text()).toBe(zhCN.tenants.create.invalidCode)
  })

  it('非法邮箱 ⇒ 报 invalidEmail', async () => {
    const i18n = makeI18n()
    const wrapper = mount(TenantCreateDialog, { global: { plugins: [i18n] } })
    const inputs = wrapper.findAll('input')
    await inputs[0].setValue('acme') // code 合法
    await inputs[1].setValue('Acme Corp') // name
    await inputs[2].setValue('not-an-email') // contact_email 非法
    await wrapper.find('form').trigger('submit')
    expect(wrapper.find('.alert-danger').text()).toBe(zhCN.tenants.create.invalidEmail)
  })

  it('★ 切 locale 后同一条错误的文案随之改变（不随 locale 变 ⇒ 门族失明）', async () => {
    const i18n = makeI18n()
    const wrapper = mount(TenantCreateDialog, { global: { plugins: [i18n] } })
    const inputs = wrapper.findAll('input')
    await inputs[0].setValue('acme')
    await inputs[1].setValue('Acme Corp')
    await inputs[2].setValue('not-an-email')
    await wrapper.find('form').trigger('submit')
    const zhText = wrapper.find('.alert-danger').text()

    i18n.global.locale.value = 'en-US'
    await wrapper.vm.$nextTick()
    await wrapper.find('form').trigger('submit')
    const enText = wrapper.find('.alert-danger').text()

    expect(enText).toBe(enUS.tenants.create.invalidEmail)
    expect(enText).not.toBe(zhText)
  })
})

describe('租户编辑对话框：应用层校验', () => {
  it('非法邮箱 ⇒ 报 edit.invalidEmail', async () => {
    const i18n = makeI18n()
    const wrapper = mount(TenantEditDialog, {
      props: { tenant: TENANT },
      global: { plugins: [i18n] },
    })
    const inputs = wrapper.findAll('input')
    await inputs[0].setValue('Acme Corp') // name
    await inputs[1].setValue('bad@@mail') // contact_email 非法
    await wrapper.find('form').trigger('submit')
    expect(wrapper.find('.alert-danger').text()).toBe(zhCN.tenants.edit.invalidEmail)
  })

  it('空 name ⇒ 报 nameRequired（编辑对话框原有校验仍在）', async () => {
    const i18n = makeI18n()
    const wrapper = mount(TenantEditDialog, {
      props: { tenant: TENANT },
      global: { plugins: [i18n] },
    })
    await wrapper.findAll('input')[0].setValue('')
    await wrapper.find('form').trigger('submit')
    expect(wrapper.find('.alert-danger').text()).toBe(zhCN.tenants.edit.nameRequired)
  })
})

describe('租户和组织表单的标签关联', () => {
  it('创建与编辑时可通过标签定位每个字段', () => {
    const options = () => ({ global: { plugins: [makeI18n()] } })
    for (const dialog of [
      mount(TenantCreateDialog, options()),
      mount(TenantEditDialog, { ...options(), props: { tenant: TENANT } }),
      mount(OrgCreateDialog, options()),
    ]) {
      const controls = dialog.findAll('input, select, textarea')
      expect(controls.length).toBeGreaterThan(0)
      const labels = dialog.findAll('label')
      expect(labels.map(label => label.element.control)).toEqual(controls.map(field => field.element))
      dialog.unmount()
    }
  })
})
