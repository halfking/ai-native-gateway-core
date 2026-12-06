// tenantFormValidation.ts — 「租户创建/编辑」两个对话框的**应用层**校验（2026-12-07，第 284 轮）
//
// ★ 为什么需要它（背景：台账 L408 轮未闭合项②）：
//   两个对话框原本把校验交给浏览器的原生 `required` / `pattern` / `type="email"`：
//     · 浏览器原生气泡按**浏览器语言**显示，不随 app locale 走
//       ⇒ 用户切到 ar-SA，界面全阿语，气泡仍是英文/系统语言
//     · 原生气泡的文案**不经过语言包** ⇒ i18n 门族对它们完全失明
//   ⇒ 本轮加 `novalidate` 让浏览器**不再**接管校验，改由应用层接管，
//     错误文案走语言包 ⇒ 随 locale 一起变、也能进门族的视野。
//
// ★ 口径（刻意保守，避免放宽既有约束）：
//   · 邮箱字段在两个对话框里**都不是必填** ⇒ 空值合法，非空时才校验格式
//   · code 的格式约束沿用原生 `pattern="[a-z0-9_-]+"` 与 `minlength=2 maxlength=64`
//     （原样搬进应用层，不是新发明的规则）

/** 租户 code 的字符集：与两个对话框原先的原生 `pattern` 逐字一致。 */
export const TENANT_CODE_PATTERN = /^[a-z0-9_-]+$/

/** 租户 code 的长度区间：与原先的原生 `minlength`/`maxlength` 逐字一致。 */
export const TENANT_CODE_MIN_LENGTH = 2
export const TENANT_CODE_MAX_LENGTH = 64

/**
 * 联系邮箱的格式判定。
 *
 * 刻意**不**用 HTML `<input type="email">` 的完整算法（那套规则更严、且各浏览器不一致），
 * 这里用一条对 8 个语种都中性、无需查表的最小规则：
 * 「本地部分 @ 域名 + 至少一个点的后缀」。
 */
export const CONTACT_EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

/** 租户 code 是否合法（字符集 + 长度区间）。 */
export function isValidTenantCode(value: string): boolean {
  if (value.length < TENANT_CODE_MIN_LENGTH || value.length > TENANT_CODE_MAX_LENGTH) return false
  return TENANT_CODE_PATTERN.test(value)
}

/**
 * 联系邮箱是否合法。
 *
 * ★ 空值合法：两个对话框的邮箱字段都没有 `required` ⇒ 空邮箱不是错误，
 *   只是「没填」；非空却写坏时才拦。
 */
export function isValidContactEmail(value: string): boolean {
  const trimmed = value.trim()
  if (trimmed === '') return true
  return CONTACT_EMAIL_PATTERN.test(trimmed)
}
