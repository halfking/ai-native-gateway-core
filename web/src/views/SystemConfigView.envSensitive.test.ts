// SystemConfigView.envSensitive.test.ts —— 系统配置页「环境变量」页签的**敏感值治理**行为门。
//
// ★ 这道门钉的是用户诉求的三件事（2026-12-05）：
//
//	① 敏感值有「查看」按钮 ⇒ super_admin 点一下能看到明文；
//	② 每个值都标出**在哪个环境文件、哪一行**（真实路径，不是猜的）＋ 托管方
//	   ＋ 当前形态下能不能直接改；
//	③ 「直接修正」是**两段式**：先预览（只读、拿令牌）⇒ 再确认写入（带令牌）。
//
// ★ 为什么第③条必须被门钉住：直改会写**服务启动用的配置文件** ⇒
// ★ 一旦变成「一点就写」，误操作就是「服务起不来」⇒ 必须有令牌这一道闸。
//
// ★ 门的「有牙」证明（变异自证）：把 applyEnvWrite 的令牌参数去掉 /
// ★ 把来源标注整段删掉，重跑本判据必须判红。

import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'

const revealMock = vi.fn()
const previewMock = vi.fn()
const applyMock = vi.fn()

vi.mock('../api', () => ({
  getAuthConfig: vi.fn(),
  updateAuthConfig: vi.fn(),
  testAuthConfig: vi.fn(),
  switchAuthMode: vi.fn(),
  updateSpecSetting: vi.fn(),
}))

vi.mock('../api/systemConfigEnv', () => ({
  revealEnvSecret: (...a: unknown[]) => revealMock(...a),
  previewEnvWrite: (...a: unknown[]) => previewMock(...a),
  applyEnvWrite: (...a: unknown[]) => applyMock(...a),
}))

const i18n = createI18n({
  legacy: false,
  globalInjection: true,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: { 'zh-CN': {} },
})

// 一个「宿主 systemd 形态」的环境变量载荷。
function envPayload(directWrite: boolean) {
  const source = {
    deployment: 'systemd-host',
    runtime_file: '/opt/llm-gateway-go/.env',
    runtime_line: 12,
    host_file: '',
    ssot_file: '/etc/llm-gateway-go/env',
    ssot_line: 12,
    managed_by: 'deploy-154.sh',
    readable: true,
    writable: true,
    direct_write: directWrite,
    reason: directWrite ? '' : '本进程对该 env 文件没有写权限。',
    remediation: '请以具备权限的账号修改 /etc/llm-gateway-go/env。',
    effective_after: 'restart',
    restart_command: 'systemctl restart llm-gateway-go-canary@8781.service',
  }
  return {
    timezone: { current: 'Asia/Shanghai', source: 'default', choices: [], offset: '+08:00' },
    env_vars: {
      categories: {
        auth: [
          {
            key: 'LLM_GATEWAY_ADMIN_PASSWORD',
            value: '***（已设置，长度 12）',
            description: '管理员默认密码',
            sensitive: true,
            set: true,
            source,
          },
        ],
      },
      total: 1,
      sensitive: [],
      env_source: source,
    },
    auth_config: {
      mode: 'native',
      native: { enabled: true, user_count: 1 },
      casdoor: {
        configured: false, endpoint: '', client_id: '', organization: '',
        application: '', test_status: '', test_message: '', test_time: '',
      },
    },
    collected_at: '2026-12-05T00:00:00Z',
  }
}

async function renderEnvTab(directWrite: boolean) {
  const payload = envPayload(directWrite)
  vi.stubGlobal('fetch', vi.fn(async () => ({
    ok: true,
    status: 200,
    json: async () => payload,
  })))
  const View = (await import('./SystemConfigView.vue')).default
  const w = mount(View, { global: { plugins: [i18n] }, shallow: true })
  await flushPromises()
  await flushPromises()
  const envTab = w.findAll('.tab-btn').find(b => b.text().includes('systemConfig.tabs.env'))
  expect(envTab, '环境变量页签没渲染出来').toBeTruthy()
  await envTab!.trigger('click')
  await flushPromises()
  return w
}

describe('系统配置页：环境变量页签的敏感值治理', { timeout: 20_000 }, () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.unstubAllGlobals()
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  it('标出值的真实落点：文件路径 + 行号 + 托管方 + 能不能直改', async () => {
    const w = await renderEnvTab(false)
    const text = w.text()
    expect(text).toContain('/opt/llm-gateway-go/.env')
    expect(text).toContain('12')
    expect(text).toContain('deploy-154.sh')
    expect(text).toContain('systemConfig.env.directWriteBlocked')
    expect(text).toContain('systemConfig.env.remediation')
  })

  it('「查看」按钮点一下能拿到明文', async () => {
    revealMock.mockResolvedValue({ key: 'LLM_GATEWAY_ADMIN_PASSWORD', value: 'plain-text-value' })
    const w = await renderEnvTab(false)
    expect(w.text()).not.toContain('plain-text-value')

    const revealBtn = w.findAll('button').find(b => b.text().includes('systemConfig.env.reveal'))
    expect(revealBtn, '敏感项没有「查看」按钮').toBeTruthy()
    await revealBtn!.trigger('click')
    await flushPromises()

    expect(revealMock).toHaveBeenCalledWith('LLM_GATEWAY_ADMIN_PASSWORD')
    expect(w.text()).toContain('plain-text-value')
  })

  it('不可直改时不给出「修改」入口', async () => {
    const w = await renderEnvTab(false)
    const editBtn = w.findAll('button').find(b => b.text().includes('common.edit'))
    expect(editBtn, '不可直改却给出了「修改」按钮').toBeFalsy()
  })

  it('可直改时走两段式：先预览拿令牌，再带令牌写入', async () => {
    previewMock.mockResolvedValue({
      key: 'LLM_GATEWAY_ADMIN_PASSWORD',
      confirm_token: 'TOKEN-123',
      targets: [{ path: '/etc/llm-gateway-go/env', line: 12, action: 'updated', writable: true }],
      current_masked: '***（已设置，长度 12）',
      effective_after: 'restart',
      restart_command: 'systemctl restart llm-gateway-go-canary@8781.service',
      expires_in_sec: 300,
    })
    applyMock.mockResolvedValue({
      key: 'LLM_GATEWAY_ADMIN_PASSWORD',
      written: [{ path: '/etc/llm-gateway-go/env', line: 12, action: 'updated' }],
      backups: ['/etc/llm-gateway-go/env.bak.20261205-000000'],
      effective_after: 'restart',
      restart_command: 'systemctl restart llm-gateway-go-canary@8781.service',
      audit_action: 'envvar.secret_written',
    })

    const w = await renderEnvTab(true)
    const editBtn = w.findAll('button').find(b => b.text().includes('common.edit'))
    expect(editBtn, '可直改却没有「修改」按钮').toBeTruthy()
    await editBtn!.trigger('click')
    await flushPromises()

    const input = w.find('.env-write-panel input')
    expect(input.exists()).toBe(true)
    await input.setValue('brand-new-value')

    const previewBtn = w.findAll('button').find(b => b.text().includes('systemConfig.env.preview'))
    expect(previewBtn, '没有「预览」按钮').toBeTruthy()
    await previewBtn!.trigger('click')
    await flushPromises()

    expect(previewMock).toHaveBeenCalledWith('LLM_GATEWAY_ADMIN_PASSWORD', 'brand-new-value')
    expect(applyMock, '预览阶段就写入了').not.toHaveBeenCalled()

    const confirmBtn = w.findAll('button').find(b => b.text().includes('common.confirm'))
    expect(confirmBtn, '预览后没有「确认」按钮').toBeTruthy()
    await confirmBtn!.trigger('click')
    await flushPromises()

    expect(applyMock).toHaveBeenCalledWith(
      'LLM_GATEWAY_ADMIN_PASSWORD',
      'brand-new-value',
      'TOKEN-123',
    )
  })
})
