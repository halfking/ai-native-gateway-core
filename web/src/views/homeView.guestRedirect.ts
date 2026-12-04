/**
 * homeView.guestRedirect.ts —— 「未登录访客要不要整页跳到运维台」的判据（纯逻辑，可单测）。
 *
 * ★★★ 2026-12-05（L347 轮·245 生产事故复盘）★★★
 *
 * 事故链（245 生产**实测**，不是推演）：
 *   ① 运维 env 的 LLM_GATEWAY_SITE_DOMAIN=itestu.cn（2026-12-05 01:32 由本任务
 *      前一轮写入，**改前该变量根本不存在**）＋ 公网域 llmgo.kxpms.cn
 *      ⇒ Set-Cookie 的 Domain=itestu.cn ⇒ **浏览器直接拒收**
 *      ⇒ /api/auth/me 恒 401 ⇒ 整页重载后必是访客
 *   ② 本文件的判据原本**只看 `isLoggedIn`**（= jwtToken || apiKey || userInfo），
 *      而 jwtToken 是**内存态**（2026-08-26 P1-7 凭据卫生）、userInfo 在
 *      冷启瞬间也还没水合 ⇒ **整页加载时恒为 false**
 *      ⇒ 已登录用户被判成访客 ⇒ `window.location.replace('/maintain/home')`
 *      ⇒ 运维台是**另一套前端**，没有本 SPA 的内存态 ⇒ 视觉上「登录没生效」
 *      ⇒ 245 上 Maestro 全量 flow 集体红在这一条断言上。
 *
 * ★ 所以判据必须**先问「认证探测 settle 了没有」**：
 *   路由守卫（router.ts beforeEach）本来就在等水合（waitForAuthHydration），
 *   ⇒ **只有 HomeView 这一处漏了** ⇒ 本文件把这条补齐并固化成可单测的纯函数。
 *
 * ★ 为什么不能靠「把 cookie 修对」就完事：
 *   cookie 修对之后，水合成功 ⇒ isLoggedIn 为真 ⇒ 本就不会跳；
 *   但**运维台不可用**或**探测超时**的部署仍要能正确地留在网关登录页
 *   ⇒ 判据本身必须把「水合未 settle」和「确实是访客」分开。
 */

/** 运维台（ai-native-maintain）首页路径。 */
export const MAINTAIN_HOME_PATH = '/maintain/home'

export interface GuestRedirectInput {
  /** /api/auth/me 探测是否已经 settle（store.authHydrated）。 */
  authHydrated: boolean
  /** 当前是否已登录（store.jwtToken || store.apiKey || store.userInfo）。 */
  isLoggedIn: boolean
  /** 是否处于「内嵌登录弹窗」态（route.query.login=1）。 */
  showLoginOverlay: boolean
  /** 运维台是否可用（probeMaintainAvailable 的结果）。 */
  maintainAvailable: boolean
}

/**
 * 访客跳转的**动作**：
 *  · `wait`            —— 认证探测尚未 settle ⇒ **本轮不做任何判断**（不许跳）
 *  · `stay`            —— 已登录，或正处于登录弹窗态 ⇒ 原地不动
 *  · `maintain`        —— 确实是访客且运维台可用 ⇒ 整页跳运维台
 *  · `keep-login-page` —— 确实是访客但运维台不可用 ⇒ 留在网关登录页（弹提示）
 */
export type GuestRedirectAction = 'wait' | 'stay' | 'maintain' | 'keep-login-page'

/**
 * 访客跳转判据（纯函数）。
 *
 * ★ 顺序是**语义**的一部分：
 *   ① 先看 authHydrated —— 未 settle 时**任何**跳转判断都是错的
 *      （冷启瞬间 userInfo 必为 null ⇒ 已登录用户会被误判成访客）；
 *   ② 再看 showLoginOverlay —— 登录弹窗开着时不能把用户踢走；
 *   ③ 再看 isLoggedIn —— 已登录 ⇒ 原地不动；
 *   ④ 最后才看运维台可用性 —— 决定跳运维台还是留在网关登录页。
 */
export function decideGuestRedirectAction(input: GuestRedirectInput): GuestRedirectAction {
  if (!input.authHydrated) return 'wait'
  if (input.showLoginOverlay) return 'stay'
  if (input.isLoggedIn) return 'stay'
  return input.maintainAvailable ? 'maintain' : 'keep-login-page'
}
