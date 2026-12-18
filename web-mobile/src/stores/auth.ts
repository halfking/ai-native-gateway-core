import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import type { UserInfo } from '@/api/client'
import { bumpSessionEpoch, isMaintenanceMode } from '@/api/client'
import * as authApi from '@/api/auth'
import type { LoginOptions } from '@/api/auth'
import { useCapabilitiesStore } from '@/stores/capabilities'
import { Hyper } from '@/hyper'

// 鉴权 store — 网关 web/src/store.ts 的 2026-08-26 P1-7 语义照搬：
// JWT/sk-key 只存内存（HttpOnly llmgw_session cookie 承载跨请求鉴权），
// localStorage 只存非敏感展示数据 llmgw_mobile_user。
//
// ★ 「保持登录」（2026-10-10）把存储位置也变成了二选一：
//
//	勾选   → localStorage  —— 关掉 App / 浏览器后仍在（配 7d 持久 cookie）
//	不勾选 → sessionStorage —— 关掉即失效（配会话级 cookie）
//
// 为什么用两个 storage 而不是给 localStorage 加时间戳：后端 cookie 的
// 存活期已经由 remember_me 决定了，前端再实现一套过期逻辑就成了第二份
// 事实源，两份迟早漂。sessionStorage 的原生语义「随会话消亡」正好就是
// 「不保持登录」，不需要任何自研过期逻辑。
//
// ⚠️ 两条路径共用同一个 USER_KEY 是**故意的**：任何时刻只可能有一份落盘，
// 切换模式时另一侧会被清掉（见 persistUser），否则会出现「localStorage 里
// 残留着上一次勾选的账号」这种幽灵登录态。

const USER_KEY = 'llmgw_mobile_user'
// Origin-scoped tombstone survives an offline logout without erasing node profiles.
const LOGOUT_KEY = 'llmgw_mobile_logged_out'
function wasLoggedOut(): boolean {
  try { if (localStorage.getItem(LOGOUT_KEY) === '1') return true } catch { /* unavailable */ }
  try { return sessionStorage.getItem(LOGOUT_KEY) === '1' } catch { return false }
}
function markLoggedOut(value: boolean): void {
  for (const area of [localStorage, sessionStorage]) {
    try { if (value) area.setItem(LOGOUT_KEY, '1'); else area.removeItem(LOGOUT_KEY) } catch { /* unavailable */ }
  }
}

function readUser(raw: string | null): UserInfo | null {
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw) as UserInfo & { user?: UserInfo }
    if (!parsed || typeof parsed !== 'object') return null
    // ⚠️ 2026-10-06 修正：原先在这里判 `typeof parsed.username !== 'string'` 就 return null。
    // 但落盘的可能是**包裹态**（{access_token, expires_at, user:{...}}）——
    // 那时 username 在 `parsed.user.username`，顶层没有 username，
    // 于是守卫**误杀**包裹态，刷新后 userInfo 变 null，
    // 账户面板退化成「—」+「普通用户」（super_admin 被显示成普通用户）。
    //
    // 正确顺序：先按 api/auth.ts 的 unwrapMe 取出真正的 UserInfo，再校验它。
    // 顺带修掉第 22 行的逻辑洞：`wrapped.role ? parsed : wrapped.user` 在
    // 包裹态下 role 也在内层，恒走 else 分支；裸态下才看得到 role。
    const user = parsed.user && typeof parsed.user === 'object' ? parsed.user : parsed
    if (typeof user.username !== 'string') return null
    return user
  } catch {
    return null
  }
}

/**
 * 冷启动恢复。
 *
 * 返回值里的 `remember` 不是「用户勾没勾」，而是**这份落盘是从哪儿读到的**：
 *   - 从 localStorage 读到  → true  （当初勾了「保持登录」）
 *   - 从 sessionStorage 读到 → false （当初没勾）
 *   - 两边都没有            → null  （未登录）
 *
 * ⚠️ 必须把 remember 一起恢复出来。store 在每次页面刷新时重建，
 * `rememberMe` ref 会复位成 null；而 `hydrate()` 是在 store 建好之后才跑的。
 * 若不恢复，刷新一次就会走 `persistUser` 的 `?? true` 分支，
 * 把一个明确选了「不保持登录」的用户**悄悄升级**成 localStorage 持久用户
 * ——正是这个特性要避免的事。（2026-10-10 实测修正）
 */
function loadStoredUser(): { user: UserInfo | null; remember: boolean | null } {
  // localStorage（保持登录）优先，其次 sessionStorage（本次会话）。
  try {
    const persisted = readUser(localStorage.getItem(USER_KEY))
    if (persisted) return { user: persisted, remember: true }
  } catch {
    /* Safari 隐私模式等：localStorage 不可用，退到 sessionStorage */
  }
  try {
    const session = readUser(sessionStorage.getItem(USER_KEY))
    if (session) return { user: session, remember: false }
  } catch {
    /* ignore */
  }
  return { user: null, remember: null }
}

function safeSet(area: Storage, value: string): void {
  try {
    area.setItem(USER_KEY, value)
  } catch {
    /* 配额满 / 隐私模式：登录本身不依赖落盘，忽略 */
  }
}

function safeClear(area: Storage): void {
  try {
    area.removeItem(USER_KEY)
  } catch {
    /* ignore */
  }
}

export const useAuthStore = defineStore('auth', () => {
  const restored = wasLoggedOut() ? { user: null, remember: null } : loadStoredUser()
  let generation = 0
  let authAborter: AbortController | null = null
  let pendingLogout: Promise<void> | null = null
  // hydrate 单飞：并发调用复用同一个在途 Promise（不再 abort 前一次）。
  let hydrateInflight: Promise<void> | null = null
  const userInfo = ref<UserInfo | null>(restored.user)
  const token = ref('') // 内存 only
  const authHydrated = ref(false)
  /**
   * 当前登录是否勾选了「保持登录」。null = 本次会话尚未登录（未决）。
   *
   * 冷启动时从「落盘在哪个 storage」反推（见 loadStoredUser）；
   * hydrate() 复用它，避免刷新页面时把「会话级」用户悄悄升级成持久用户。
   */
  const rememberMe = ref<boolean | null>(restored.remember)

  const isAuthenticated = computed(() => userInfo.value != null)
  const role = computed(() => userInfo.value?.role ?? '')
  const accountId = computed(() => String(userInfo.value?.id ?? 'anon'))

  async function hydrate(): Promise<void> {
    // 并发调用（main.ts 挂载后 + 路由守卫）复用同一个在途请求。
    if (hydrateInflight) return hydrateInflight
    const run = doHydrate()
    hydrateInflight = run
    try {
      await run
    } finally {
      if (hydrateInflight === run) hydrateInflight = null
    }
  }

  async function doHydrate(): Promise<void> {
    authAborter = new AbortController()
    const signal = authAborter.signal
    const current = ++generation
    if (wasLoggedOut() || pendingLogout) {
      userInfo.value = null
      authHydrated.value = true
      return
    }
    try {
      // 2026-10-11：`/api/auth/me` 在签发新 token 成功时返回**包裹态**
      //   { access_token, expires_at, user }（admin/users.go handleAuthMe）。
      //   旧实现只取 user ⇒ 冷启动后 Bearer 丢失 ⇒ 壳内 CapacitorHttp
      //   不共享 WebView cookie jar（client.ts:165-170 注释），所有无 token 的
      //   受保护请求直接 401 ⇒ unauthorizedHandler 把整页跳到 /login。
      //   修法：用 fetchMeRaw 拿到原响应，unwrap 出 user 与 access_token，
      //   二者都装进 store。
      const raw = await authApi.fetchMeRaw({ signal })
      if (current !== generation) return
      const me = authApi.unwrapMe(raw)
      const refreshedToken = typeof raw.access_token === 'string' ? raw.access_token : ''
      userInfo.value = me
      // ★ 不要**清掉**一份还在内存里的合法 token：hydrate 期间用户可能
      //   又触发 login() 拿到新 token；只在 /me 真给了新 token 时才覆盖。
      if (refreshedToken) token.value = refreshedToken
      persistUser(me)
    } catch (err) {
      if (current !== generation) return
      // 2026-10-22：只把「确定是会话死了」的失败（401）当登出处理。
      // 维护态信封 / 断网 / 5xx 都是**瞬时故障**：此时清空 localStorage 会把
      // 本地用户态连同主题/语言/节点配置一起抹掉（用户看到「登录状态丢失」），
      // 而 HttpOnly 会话 cookie 其实还在。瞬时失败保持现状、不清任何状态，
      // 服务端恢复后下一次冷启水合即可自愈。
      //
      // 2026-10-22 审计修正：上一条注释写着「维护态信封是瞬时故障」，
      // **但实现里没有维护态这一支** —— 只按 HTTP status 判（0 / 5xx）。
      // 维护闸门若对 /me 回 401/403 + 维护信封（正是维护态最常见的形态），
      // 瞬时判据不成立 ⇒ 照旧清掉 userInfo/token/localStorage/sessionStorage
      // ⇒ 正是本函数要治的「登录状态丢失」放大器。
      // ⇒ 判据补齐：维护态信封一律按瞬时处理，不看 status。
      if (isMaintenanceMode(err)) return
      const status = (err as unknown as { status?: unknown }).status
      const transient =
        typeof status === 'number' && (status === 0 || (status >= 500 && status !== 501))
      if (transient) return
      userInfo.value = null
      token.value = ''
      safeClear(localStorage)
      safeClear(sessionStorage)
    } finally {
      if (current === generation) authHydrated.value = true
    }
  }

  async function login(username: string, password: string, options?: LoginOptions): Promise<UserInfo> {
    // A late logout response must not clear a newly issued session cookie.
    if (pendingLogout) await pendingLogout
    authAborter?.abort()
    hydrateInflight = null
    authAborter = new AbortController()
    const current = ++generation
    const resp = await authApi.login(username, password, { ...options, signal: authAborter.signal })
    if (current !== generation) throw new Error('Login superseded')
    bumpSessionEpoch()
    useCapabilitiesStore().reset()
    markLoggedOut(false)
    token.value = resp.access_token
    userInfo.value = resp.user
    rememberMe.value = options?.rememberMe ?? false
    authHydrated.value = true
    persistUser(resp.user)
    return resp.user
  }

  /**
   * 落盘策略的唯一入口。
   *
   * remember=true  → localStorage，并清掉 sessionStorage 里的旧值
   * remember=false → sessionStorage，并清掉 localStorage 里的旧值
   * remember=null  → hydrate() 路径：沿用当前模式；会话刚启动还判不出来时，
   *                  按「保持登录」处理（旧的 app 升级过来就是这个状态）。
   */
  function persistUser(user: UserInfo): void {
    const persist = rememberMe.value ?? true
    const target: Storage = persist ? localStorage : sessionStorage
    const other: Storage = persist ? sessionStorage : localStorage
    safeSet(target, JSON.stringify(user))
    safeClear(other)
  }

  async function logout(): Promise<void> {
    if (pendingLogout) return pendingLogout
    ++generation
    authAborter?.abort()
    hydrateInflight = null
    bumpSessionEpoch()
    useCapabilitiesStore().reset()
    markLoggedOut(true)
    token.value = ''
    userInfo.value = null
    rememberMe.value = null
    authHydrated.value = true
    safeClear(localStorage)
    safeClear(sessionStorage)
    Hyper.clearPersistence()
    const aborter = new AbortController()
    const timeout = setTimeout(() => aborter.abort(), 5000)
    pendingLogout = authApi.logout({ signal: aborter.signal }).catch(() => {
      // Offline logout stays logged out on this origin until an explicit login.
    }).finally(() => { clearTimeout(timeout); pendingLogout = null })
    return pendingLogout
  }

  function bearer(): string {
    return token.value
  }

  return {
    userInfo,
    authHydrated,
    isAuthenticated,
    role,
    accountId,
    rememberMe,
    hydrate,
    login,
    logout,
    bearer,
  }
})
