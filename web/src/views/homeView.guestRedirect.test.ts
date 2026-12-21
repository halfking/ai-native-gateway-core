import { describe, it, expect } from 'vitest'
import {
  decideGuestRedirectAction,
  MAINTAIN_HOME_PATH,
  type GuestRedirectInput,
} from './homeView.guestRedirect'

/**
 * 2026-12-05（L347 轮·245 生产事故复盘）
 *
 * 事故：运维 env 的 LLM_GATEWAY_SITE_DOMAIN 写成了另一个环境的域 ⇒ cookie 域错配
 * ⇒ 浏览器拒收 ⇒ /api/auth/me 恒 401 ⇒ 整页加载即成访客
 * ⇒ 而访客判据**只看 isLoggedIn**（冷启瞬间 userInfo 必为 null）
 * ⇒ 已登录用户被整页弹到运维台 ⇒ 视觉上「登录没生效」
 * ⇒ 245 上 Maestro 全量 flow 集体红在这一条断言上。
 *
 * 本测试把「认证水合未 settle ⇒ 绝不跳转」这条不变量钉死。
 *
 * ★ 2026-12-21（L451 轮）：★ 新增「**两个面**」这条不变量 ★
 *   —— 探测打的是 API 面（/maintain-api/healthz），跳转落点是**页面面**
 *   （/maintain/…）⇒ 两个面**可以一个通一个不通**
 *   ⇒ 211 实测：API 200 / 直连容器端口的页面面 503
 *   ⇒ ⇒ 只看 API 面 ⇒ 访客被弹到必然 503 的页面 ⇒ 永远看不到登录弹窗。
 */
describe('decideGuestRedirectAction', () => {
  const base: GuestRedirectInput = {
    authHydrated: true,
    isLoggedIn: false,
    showLoginOverlay: false,
    maintainAvailable: true,
    // ★ 默认「页面面可达」⇒ 其余断言聚焦在别的维度上。
    maintainPageReachable: true,
  }

  it('访客 + 运维台两个面都可用 ⇒ 整页跳运维台', () => {
    expect(decideGuestRedirectAction(base)).toBe('maintain')
    expect(MAINTAIN_HOME_PATH).toBe('/maintain/home')
  })

  it('★ 认证水合未 settle ⇒ 绝不跳转（不得把冷启中的已登录用户判成访客）', () => {
    expect(decideGuestRedirectAction({ ...base, authHydrated: false })).toBe('wait')
  })

  it('已登录 ⇒ 原地不动（哪怕运维台可用）', () => {
    expect(decideGuestRedirectAction({ ...base, isLoggedIn: true })).toBe('stay')
  })

  it('登录弹窗态 ⇒ 原地不动（不得把正在登录的用户踢走）', () => {
    expect(decideGuestRedirectAction({ ...base, showLoginOverlay: true })).toBe('stay')
  })

  it('访客 + 运维台 API 面不可用 ⇒ 留在网关登录页', () => {
    expect(decideGuestRedirectAction({ ...base, maintainAvailable: false })).toBe('keep-login-page')
  })

  it('★ API 面通但**页面面 503** ⇒ 留在网关登录页（不得跳到 503 页）', () => {
    // ★ 这正是 211 的生产形态：/maintain-api/healthz 200，
    // ★ 而 /maintain/ 直连容器端口时 503 ⇒ 跳过去就是「运维平台暂时不可用」。
    expect(
      decideGuestRedirectAction({ ...base, maintainAvailable: true, maintainPageReachable: false }),
    ).toBe('keep-login-page')
  })

  it('★ 页面面**未探测**（undefined）⇒ 留在网关登录页（fail-closed）', () => {
    // ★ 刻意的收紧：新调用方不传页面面 ⇒ 等于「不跳」
    // ⇒ ⇒ 宁可少跳，也不要弹到一个必然 503 的页面。
    expect(
      decideGuestRedirectAction({
        authHydrated: true,
        isLoggedIn: false,
        showLoginOverlay: false,
        maintainAvailable: true,
      }),
    ).toBe('keep-login-page')
  })

  it('★ 页面面通但 API 面不通 ⇒ 留在网关登录页（两个面都要通）', () => {
    expect(
      decideGuestRedirectAction({ ...base, maintainAvailable: false, maintainPageReachable: true }),
    ).toBe('keep-login-page')
  })

  it('★ 优先级：水合未 settle 时「已登录/弹窗态/运维台可用」一律不改变结论', () => {
    // ★ 这是事故那一瞬的真实形态：cookie 被拒 ⇒ 水合后 userInfo 为 null，
    // ★ 而**冷启瞬间**更是 userInfo/jwtToken 双空 ⇒ 若判据不先问水合，
    // ★ 就会对「其实带着有效会话的用户」做出访客判断。
    expect(
      decideGuestRedirectAction({
        authHydrated: false,
        isLoggedIn: false,
        showLoginOverlay: false,
        maintainAvailable: true,
        maintainPageReachable: true,
      }),
    ).toBe('wait')
    expect(
      decideGuestRedirectAction({
        authHydrated: false,
        isLoggedIn: true,
        showLoginOverlay: true,
        maintainAvailable: true,
        maintainPageReachable: true,
      }),
    ).toBe('wait')
  })
})
