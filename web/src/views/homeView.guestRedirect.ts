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
  /**
   * 运维台 **API 面**是否可用（probeMaintainAvailable 的结果）。
   *
   * ★ 2026-12-21（L451 轮）：★ 这一项**单独**不再足以放行跳转 ★
   *   —— 跳转的落点是**页面面**，而两个面**可以一个通一个不通**
   *   （211 实测：API 200 / 直连容器页面 503）★
   *   ⇒ ★ 必须同时看 maintainPageReachable ★。
   */
  maintainAvailable: boolean
  /**
   * 运维台 **页面面**是否可达（probeMaintainPageReachable 的结果）。
   *
   * ★ 2026-12-21（L451 轮）：★ 跳转的**落点**是页面面 ⇒ ★ 页面面不通就不该跳 ★
   *   ⇒ 否则访客被弹到一个必然 503 的页面 ⇒ 永远看不到登录弹窗。
   *
   * ★ 语义：**undefined ＝ 未知**（还没探测）★ ⇒ 当作「不可达」处理
   *   （fail-closed：宁可留在网关登录页，也不要弹到 503 页）。
   */
  maintainPageReachable?: boolean
}

/**
 * 访客跳转的**动作**：
 *  · `wait`            —— 认证探测尚未 settle ⇒ **本轮不做任何判断**（不许跳）
 *  · `stay`            —— 已登录，或正处于登录弹窗态 ⇒ 原地不动
 *  · `maintain`        —— 确实是访客且运维台**两个面都可用** ⇒ 整页跳运维台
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
 *
 * ★ 2026-12-21（L451 轮）：★ ④ 的判据从「一个面」改成「**两个面**」★
 *
 *	★ 原形态只看 `maintainAvailable`（API 面）⇒ ★ 答「可用」就跳。
 *	★ 但落点是**页面面** ⇒ ★ 页面面 503 时访客被弹到「运维平台暂时不可用」
 *	  ⇒ ★ 永远看不到登录弹窗 ⇒ ★ Maestro 01-public-guest 的 / 断言红。
 *	★ 现在：**两个面都通**才跳 ⇒ 任一面不通 ⇒ 留在网关登录页。
 *	★ 向后兼容：`maintainPageReachable` 缺省（undefined）时按**不可达**处理
 *	  —— ★ 这是刻意的 fail-closed：新调用方不传就等于「不跳」★
 *	  ⇒ ⇒ 老调用方（只传 maintainAvailable）的行为从「跳」变成「不跳」★
 *	  ⇒ ★ 刻意的行为收紧：宁可少跳，不要弹到 503 页 ★。
 */
export function decideGuestRedirectAction(input: GuestRedirectInput): GuestRedirectAction {
  if (!input.authHydrated) return 'wait'
  if (input.showLoginOverlay) return 'stay'
  if (input.isLoggedIn) return 'stay'
  if (!input.maintainAvailable) return 'keep-login-page'
  // ★ 页面面必须**显式**可达 ⇒ undefined（未探测）＝ 不可达（fail-closed）。
  if (input.maintainPageReachable !== true) return 'keep-login-page'
  return 'maintain'
}
