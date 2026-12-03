import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import UserUsageView from './UserUsageView.vue'
import { fetchManagedUsers, updateUserWallet, type ManagedUser } from '@/api/users'
import { fetchUserStats, fetchUserUsageSummary } from '@/api/userUsageStats'
import { useAuthStore } from '@/stores/auth'
import { t } from '@/i18n'

/**
 * 配额钱包表单（2026-12-03，真机暴露两个生产缺陷后的回归钉）。
 *
 * 缺陷一（balance.trim 崩溃）：余额 input 用 `type="number"` ⇒ Vue v-model
 * 把值存成 **number** ⇒ `walletForm.value.balance.trim()` 在 walletDirty
 * 渲染求值时抛 TypeError ⇒ Vue 拆掉整棵路由组件树。任何真实用户第一次
 * 改余额必崩（CDP 真机实证：input 事件后 20s 整个 .user-usage 消失）。
 *
 * 缺陷二（成功提示被吞）：submitWallet 成功后 users.value 替换 ⇒
 * selectedWallet 引用变化 ⇒ watch(selectedWallet) 触发 syncWalletForm()
 * ⇒ walletMsg 被清空 ⇒「配额已更新。」用户永远看不到。
 *
 * ★ 判据（任一被破本组全红）：
 *  (1) 注入 input 事件（模拟真实键入）后，钱包表单仍挂在 DOM 上
 *  (2) 输入后保存钮变可用（walletDirty 正常求值，未崩）
 *  (3) 保存成功后「配额已更新。」出现在消息节点里
 *  (4) 发出的 PATCH 体只带改过的键，数值为 number
 */

vi.mock('@/hyper', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/hyper')>()
  return { ...actual, useHyperPage: () => {} }
})

vi.mock('@/api/users', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/users')>()
  return { ...actual, fetchManagedUsers: vi.fn(), updateUserWallet: vi.fn() }
})

vi.mock('@/api/userUsageStats', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/userUsageStats')>()
  return { ...actual, fetchUserStats: vi.fn(), fetchUserUsageSummary: vi.fn() }
})

vi.mock('@/api/tenants', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/tenants')>()
  return { ...actual, fetchTenants: vi.fn(), fetchTenantStats: vi.fn(), fetchTenantUsers: vi.fn() }
})

const WALLET = { balance_credits: 200, credit_limit_credits: null, credit_policy: 'warn' as const }
const MANAGED_USERS = [
  {
    id: 14, tenant_id: 'acme', username: 'acmeuser1', display_name: 'Acme User One',
    email: 'u1@acme', role: 'user', enabled: true,
    must_change_password: false, last_login_at: null, created_at: '2026-12-01T00:00:00Z',
    wallet: WALLET,
  },
]
const SUMMARY = { days: 30, items: [{ username: 'acmeuser1', requests: 3, tokens: 300, credits: 0, last_active_at: null }] }
const DETAIL = {
  user_id: 14, username: 'acmeuser1', days: 30,
  kpi: { requests: 3, tokens: 300, credits: 0, errors: 0, error_rate: 0, latency_p95_ms: null, cost_usd: 0 },
  daily: [], top_models: [], top_apps: [], top_keys: [], recent_requests: [], key_count: 0,
}

let mounted: Array<{ unmount(): void }> = []

function makeRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'home', component: { template: '<div />' } },
      { path: '/users', name: 'users', component: { template: '<div />' } },
      { path: '/users/:id', name: 'user-usage', component: { template: '<div />' } },
    ],
  })
}

async function mountView() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = makeRouter()
  await router.push('/users/14')
  await router.isReady()
  useAuthStore().userInfo = {
    id: 1, tenant_id: 'default', username: 'admin', display_name: 'A',
    email: 'a@x', role: 'super_admin', enabled: true,
  }
  const w = mount(UserUsageView, { attachTo: document.body, global: { plugins: [pinia, router] } })
  mounted.push(w)
  await flushPromises()
  await flushPromises()
  return w
}

/** 用原生 setter + input/change 事件模拟真实键入（v-model 才会收到）。 */
function typeInto(el: HTMLInputElement | HTMLSelectElement, value: string): void {
  if (el instanceof HTMLSelectElement) {
    const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!
    setter.call(el, value)
    el.dispatchEvent(new Event('change', { bubbles: true }))
    return
  }
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
  setter.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
  el.dispatchEvent(new Event('change', { bubbles: true }))
}

function walletSection(): HTMLElement {
  return document.querySelector<HTMLElement>('.user-usage__wallet')!
}

beforeEach(() => {
  vi.mocked(fetchManagedUsers).mockResolvedValue(MANAGED_USERS)
  vi.mocked(fetchUserUsageSummary).mockResolvedValue(SUMMARY)
  vi.mocked(fetchUserStats).mockResolvedValue(DETAIL)
})

afterEach(() => {
  for (const m of mounted) m.unmount()
  mounted = []
  vi.clearAllMocks()
})

describe('UserUsageView 配额钱包表单（2026-12-03 双缺陷回归钉）', () => {
  it('fixture 初值进表单：200 / 不限 / warn，保存钮初始 disabled', async () => {
    await mountView()
    const w = walletSection()
    expect(w, '有 wallet 行 ⇒ 表单必须渲染（listUsers join 修复回归钉）').toBeTruthy()
    expect((w.querySelector('input') as HTMLInputElement).value).toBe('200')
    expect((w.querySelectorAll('select')[0] as HTMLSelectElement).value).toBe('none')
    expect((w.querySelectorAll('select')[1] as HTMLSelectElement).value).toBe('warn')
    expect((w.querySelector('button.btn--primary') as HTMLButtonElement).disabled).toBe(true)
  })

  it('模拟键入余额 500：不崩（表单仍在）、保存钮变可用', async () => {
    await mountView()
    const before = walletSection()
    typeInto(before.querySelector('input')!, '500')
    await flushPromises()
    const w = walletSection()
    expect(w, '输入后表单必须仍挂在 DOM（trim 崩溃会拆掉整棵树）').toBeTruthy()
    const save = w.querySelector('button.btn--primary') as HTMLButtonElement
    expect(save.disabled, '改了余额 ⇒ walletDirty 求值不得抛错，钮应亮').toBe(false)
  })

  it('保存：PATCH 体只带改过的键且为 number；「配额已更新。」不被 syncWalletForm 吞掉', async () => {
    vi.mocked(updateUserWallet).mockResolvedValue({ balance_credits: 500, credit_limit_credits: 1000, credit_policy: 'warn' })
    await mountView()
    const w = walletSection()
    typeInto(w.querySelector('input')!, '500')
    typeInto(w.querySelectorAll('select')[0]!, '1000')
    await flushPromises()
    ;(w.querySelector('button.btn--primary') as HTMLButtonElement).click()
    await flushPromises()
    await flushPromises()
    expect(vi.mocked(updateUserWallet)).toHaveBeenCalledTimes(1)
    const patch = vi.mocked(updateUserWallet).mock.calls[0]?.[1] as Record<string, unknown>
    expect(patch.balance_credits).toBe(500)
    expect(patch.credit_limit_credits).toBe(1000)
    expect(patch.credit_policy, '策略没动 ⇒ 不该出现在 PATCH 体').toBeUndefined()
    const msg = walletSection().querySelector('.user-usage__wallet-msg')
    expect(msg?.textContent ?? '', '成功提示必须可见（缺陷二：曾被同拍 syncWalletForm 清空）').toContain(t('users.wallet.saved'))
    // 回填后表单显示库内真值
    expect((walletSection().querySelector('input') as HTMLInputElement).value).toBe('500')
    expect((walletSection().querySelectorAll('select')[0] as HTMLSelectElement).value).toBe('1000')
  })

  it('无 wallet 行 ⇒ 走 v-else 提示，不渲染表单（产品契约）', async () => {
    const base = MANAGED_USERS[0]!
    const { wallet: _omitted, ...rest } = base
    const noWallet: ManagedUser = rest
    vi.mocked(fetchManagedUsers).mockResolvedValue([noWallet])
    await mountView()
    expect(walletSection()).toBeNull()
    expect(document.body.textContent ?? '').toContain(t('users.wallet.none'))
  })
})
