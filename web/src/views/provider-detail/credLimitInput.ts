// 2026-12-29 低危收口：凭据编辑抽屉保存 PATCH 时数值限速字段的序列化口径。
//
// 背景：旧写法 `rpm_limit: c.rpm_limit || null` 把输入 0 当成「没填」⇒
// 发 null ⇒ 后端视为省略 ⇒ 静默保留旧值（运营想清掉限速却以为生效了）。
// 0 本身是合法值（"无 RPM 限速"）；只有「清空输入 / 缺省 / 非有限数」才省略。
export function rpmLimitForPatch(v: unknown): number | null {
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}
