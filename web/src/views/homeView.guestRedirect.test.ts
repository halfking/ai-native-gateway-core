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
 */
describe('decideGuestRedirectAction', () => {
  const base: GuestRedirectInput = {
    authHydrated: true,
    isLoggedIn: false,
    showLoginOverlay: false,
    maintainAvailable: true,
  }

  it('访客 + 运维台可用 ⇒ 整页跳运维台', () => {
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

  it('访客 + 运维台不可用 ⇒ 留在网关登录页', () => {
    expect(decideGuestRedirectAction({ ...base, maintainAvailable: false })).toBe('keep-login-page')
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
      }),
    ).toBe('wait')
    expect(
      decideGuestRedirectAction({
        authHydrated: false,
        isLoggedIn: true,
        showLoginOverlay: true,
        maintainAvailable: true,
      }),
    ).toBe('wait')
  })
})
