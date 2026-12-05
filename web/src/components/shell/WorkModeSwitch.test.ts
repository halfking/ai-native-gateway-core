// WorkModeSwitch.test.ts — 工作模式切换器的钉测（2026-12-05）
//
// 钉住本轮修复的核心事实：**本机选择必须可见、可解**。
//
// 缺陷背景（2026-12-05 审计 W2）：
//   - `resetToPlatformDefault()` 有实现、**无生产调用方**；
//   - `source`（本机选择 / 平台默认）**从不渲染**；
//   ⇒ 用户点过一次切换后，localStorage 里的本机选择**永久遮挡**平台默认，
//     管理员在设置页改 `gateway.mode` 对这台机器不再生效，
//     而用户既**看不出来**、也**解不开**（只能手改浏览器存储）。
//
// 本文件的断言：
//   1. 无本机选择时：来源是 platform/default，**不出现**复位按钮与来源徽标；
//   2. 有本机选择时：来源徽标与复位按钮都出现；
//   3. 点复位 ⇒ localStorage 键被删除、模式回到平台默认；
//   4. 切换按钮本身仍然只写本机选择、**不写平台设置**。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const getSettingMock = vi.fn()
vi.mock('../../api/settings', () => ({
  getSetting: (...args: unknown[]) => getSettingMock(...args),
}))

import WorkModeSwitch from './WorkModeSwitch.vue'
import {
  _resetWorkModeForTests,
  useWorkMode,
  WORK_MODE_STORAGE_KEY,
} from '../../composables/useWorkMode'

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      simpleMode: {
        mode: {
          simple: '简易模式',
          expert: '专家模式',
          switchToSimple: '切到简易模式',
          switchToExpert: '切到专家模式',
          resetToPlatform: '恢复平台默认',
          sourceLocal: '本机选择',
          simpleHint: '首页是接入清单，专家面收在「高级」里',
          expertHint: '完整导航与全部页面',
        },
      },
    },
  },
})

function mountSwitch() {
  return mount(WorkModeSwitch, { global: { plugins: [i18n] } })
}

describe('WorkModeSwitch', () => {
  beforeEach(() => {
    _resetWorkModeForTests()
    localStorage.clear()
    getSettingMock.mockReset()
  })

  it('无本机选择时：来源徽标与复位按钮都不出现', () => {
    const wrapper = mountSwitch()
    expect(wrapper.find('[data-testid="work-mode-switch-reset"]').exists()).toBe(false)
    expect(wrapper.find('.work-mode-switch__source').exists()).toBe(false)
    expect(wrapper.find('[data-testid="work-mode-switch"]').attributes('data-work-mode-source')).toBe('default')
  })

  it('有本机选择时：来源徽标与复位按钮都出现', async () => {
    getSettingMock.mockResolvedValue({ spec: {}, value: 'expert', source: 'db' })
    const { setMode, refreshPlatformDefault } = useWorkMode()
    await refreshPlatformDefault()
    setMode('simple')

    const wrapper = mountSwitch()
    expect(wrapper.find('[data-testid="work-mode-switch-reset"]').exists()).toBe(true)
    expect(wrapper.find('.work-mode-switch__source').exists()).toBe(true)
    expect(wrapper.find('[data-testid="work-mode-switch"]').attributes('data-work-mode-source')).toBe('local')
  })

  it('★ 点复位 ⇒ 本机选择被删、模式回到平台默认', async () => {
    getSettingMock.mockResolvedValue({ spec: {}, value: 'simple', source: 'db' })
    const { setMode, refreshPlatformDefault } = useWorkMode()
    await refreshPlatformDefault()
    setMode('expert')
    expect(localStorage.getItem(WORK_MODE_STORAGE_KEY)).toBe('expert')

    const wrapper = mountSwitch()
    await wrapper.find('[data-testid="work-mode-switch-reset"]').trigger('click')

    expect(localStorage.getItem(WORK_MODE_STORAGE_KEY)).toBe(null)
    expect(useWorkMode().mode.value).toBe('simple')
    // 复位后按钮本身也随之消失（来源已回到平台）。
    expect(wrapper.find('[data-testid="work-mode-switch-reset"]').exists()).toBe(false)
  })

  it('切换按钮只写本机选择，不写平台设置', async () => {
    getSettingMock.mockResolvedValue({ spec: {}, value: 'expert', source: 'db' })
    const { refreshPlatformDefault } = useWorkMode()
    await refreshPlatformDefault()
    getSettingMock.mockClear()

    const wrapper = mountSwitch()
    await wrapper.find('[data-testid="work-mode-switch"]').trigger('click')

    expect(localStorage.getItem(WORK_MODE_STORAGE_KEY)).toBe('simple')
    expect(getSettingMock).not.toHaveBeenCalled()
  })
})
