import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount, flushPromises } from '@vue/test-utils'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { testI18n } from '../test-utils/i18n'
import { getProviders, getCatalog, getBackgroundTasksStatus } from '../api'

// ★ 供应商列表页（/providers，专家面）的**列表形态契约**守卫
//   2026-12-16：owner 指令「列表里不要显示供应商的备注 ＋ 放宽显示名列，
//   尽量不要折行多行」—— 起因是真实页面上「M4 Max (Strata)」那一行，
//   备注（268 字运维长文本）被整段塞在名称下面 ⇒ 一行撑到 20+ 行、
//   整张表被撑散；「显示名」列又只有 1/17 ≈ 106px ⇒ 名称普遍折成两行。
//
// ★ 这个测试钉三件事（每件都能单独红）：
//   ① **备注不进 DOM** —— 列表行里不得再出现 `p.notes` 的插值
//      （备注仍留在「编辑供应商」弹窗里可读可改，见 ProvidersView.openEdit）。
//   ② **显示名是单行元素** —— 名称节点带 `.provider-name` 钩子 + title 全量兜底。
//   ③ **列宽有真实下限** —— table-layout:fixed 下不给 <col> 宽度 ⇒
//      17 列各占 1/17（≈106px）⇒ 名称必然折行 ⇒ 首列必须显式定宽（≥280px）。
//
// ★ 为什么第③条要读源码而不是量 DOM：
//   jsdom 不做布局（getBoundingClientRect 全 0），且 SFC 的 <style scoped>
//   在 vitest 里不注入 ⇒ 「实际渲染宽度」在单测里**量不出来**。
//   ⇒ 列宽契约只能钉在「源码里写了多宽」这一层；
//   **真实渲染宽度由真机量测兜底**（见本轮部署后的浏览器实测记录）。

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

vi.mock('../store', () => ({
  isSuperAdmin: () => true,
}))

vi.mock('../api', () => ({
  getProviders: vi.fn(),
  getCatalog: vi.fn(),
  getBackgroundTasksStatus: vi.fn(),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  toggleProvider: vi.fn(),
  addCredential: vi.fn(),
  deleteCredential: vi.fn(),
  deleteProvider: vi.fn(),
  getProviderCredentials: vi.fn(),
  updateCredential: vi.fn(),
  checkProvider: vi.fn(),
  checkCredential: vi.fn(),
  diagnoseProvider: vi.fn(),
  probeURL: vi.fn(),
  probeProviderURL: vi.fn(),
  refreshCredentialBalance: vi.fn(),
}))

vi.mock('../composables/useProviderQualitySummary', () => ({
  useProviderQualitySummary: () => ({
    loadQualitySummary: vi.fn(),
    enrichProviders: (rows: unknown[]) => rows,
    sortProvidersByQuality: (rows: unknown[]) => rows,
  }),
}))

vi.mock('../composables/useCredentialLabels', () => ({
  useCredentialLabels: () => ({
    credentialDisplayName: (id: number) => `凭据 #${id}`,
    loadCredentialLabels: vi.fn(),
  }),
}))

// 211 真实库的备注形态（2026-12-16 只读抽样：notes 长度 268 / 328 / 960 字）
const LONG_NOTES =
  'Mac M4 Max (192.168.31.32) 上的 Strata 引擎，Metal 后端 + MTP 草稿（升级到 engine 0.1.83 后 decode 中位 92.7 tok/s，草稿接受率 84%）。端口 8081: 8080 被另一会话的 nas-video 测试进程占用（IPv6），Strata 的端口预检会拒绝启动。'

const ROW = {
  id: 114319,
  code: 'strata',
  catalog_code: 'strata',
  display_name: 'M4 Max (Strata)',
  enabled: true,
  base_url: 'http://192.168.31.32:8080/v1',
  notes: LONG_NOTES,
  active_credential_count: 1,
  health_status: 'healthy' as const,
  health_checked_at: '2026-12-16T10:00:00Z',
  created_at: '2026-12-01T10:00:00Z',
  routability: 'available' as const,
  routable_binding_count: 1,
  total_binding_count: 1,
  free_model_count: 0,
  category: 'relay',
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(getProviders).mockResolvedValue([ROW] as never)
  vi.mocked(getCatalog).mockResolvedValue([] as never)
  vi.mocked(getBackgroundTasksStatus).mockResolvedValue(null as never)
})

async function mountView() {
  const w = mount((await import('./ProvidersView.vue')).default, {
    global: { plugins: [testI18n] },
  })
  await flushPromises()
  return w
}

async function readProvidersViewSource(): Promise<string> {
  const candidates = [
    resolve(process.cwd(), 'src/views/ProvidersView.vue'),
    resolve(process.cwd(), 'web/src/views/ProvidersView.vue'),
  ]
  for (const p of candidates) {
    try {
      return await readFile(p, 'utf8')
    } catch {
      // try next candidate
    }
  }
  throw new Error(`None of the candidate paths exist: ${candidates.join(', ')}`)
}

describe('ProvidersView —— 列表形态契约（备注不显示 ＋ 显示名单行）', () => {
  it('① ★ 列表行里**不再显示供应商备注**', async () => {
    const w = await mountView()
    const row = w.find('tbody tr')
    expect(row.exists()).toBe(true)
    // 备注的任意片段都不得出现在列表 DOM 里
    expect(w.text()).not.toContain('Strata 引擎')
    expect(w.text()).not.toContain('MTP 草稿')
    expect(w.text()).not.toContain('nas-video 测试进程')
    expect(row.text()).not.toContain(LONG_NOTES)
  })

  it('①b 源码里也没有 `{{ p.notes }}` 插值（防有人从别的模板路径塞回来）', async () => {
    const src = await readProvidersViewSource()
    expect(src).not.toMatch(/\{\{\s*p\.notes\s*\}\}/)
  })

  it('② ★ 显示名是单行元素：带 class 钩子 + title 全量兜底', async () => {
    const w = await mountView()
    const nameEl = w.find('tbody tr td .provider-name')
    expect(nameEl.exists()).toBe(true)
    expect(nameEl.text()).toBe('M4 Max (Strata)')
    expect(nameEl.attributes('title')).toBe('M4 Max (Strata)')
  })

  it('③ ★ 显示名列有真实宽度下限（table-layout:fixed 下否则只有 1/17）', async () => {
    const src = await readProvidersViewSource()
    // 首列宽度必须显式声明，且不小于 280px（106px = 17 列均分 ⇒ 必然折行）
    const m = src.match(/col\.col-provider-name\s*\{\s*width:\s*(\d+)px/)
    expect(m).not.toBeNull()
    expect(Number(m![1])).toBeGreaterThanOrEqual(280)
    // 名称本身必须 nowrap（超长名走省略号，不靠折行硬撑）
    expect(src).toMatch(/\.provider-name\s*\{[^}]*white-space:\s*nowrap/)
  })

  it('④ 备注仍在「编辑供应商」弹窗里可读可改（信息不丢）', async () => {
    const src = await readProvidersViewSource()
    expect(src).toMatch(/editNotes\.value\s*=\s*p\.notes\s*\?\?\s*''/)
  })

  it('⑤ 供应商渠道徽标：本地模型（kind=local / category=self_host）显示「本地」而非「中转」', async () => {
    vi.mocked(getProviders).mockResolvedValue([
      { ...ROW, id: 12, code: 'llamacpp', display_name: 'llama.cpp Server', kind: 'local', category: 'self_host' },
      { ...ROW, id: 114319, code: 'strata', display_name: 'M4 Max (Strata)', kind: 'cloud', category: 'self_host' },
      { ...ROW, id: 21, code: 'openrouter', display_name: 'OpenRouter', kind: 'cloud', category: 'third_party_relay' },
      { ...ROW, id: 20, code: 'openai', display_name: 'OpenAI', kind: 'cloud', category: 'official' },
      { ...ROW, id: 999, code: 'unknown-cat', display_name: 'Unknown Category', kind: 'cloud', category: null },
    ] as never)
    const w = await mountView()
    const rows = w.findAll('tbody tr')
    expect(rows).toHaveLength(5)
    const channelTexts = rows.map((row) => row.findAll('td')[1].text().trim())
    expect(channelTexts).toEqual(['本地', '本地', '中转', '原厂', '未知'])
  })
})
