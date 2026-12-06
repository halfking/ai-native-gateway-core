import { useI18n } from 'vue-i18n'

/**
 * 租户状态标签（带原文回落）。
 *
 * ★ 前缀一律写成**带尾点**的形态（`tenants.status.`）：
 *   仓内的死键门（`scripts/i18n-dead-key-guard.mjs`）靠扫描源码里的
 *   「以 `.` 结尾的点分字面量」（`PREFIX_LIT_RE`）来识别**动态取键前缀**。
 *   ⇒ 本组合式的键是**运行时拼出来的**（`${prefix}${status}`）
 *   ⇒ 源码里没有叶子键的字面量
 *   ⇒ 若前缀不带尾点，门会把它当成「静态引用了前缀本身」，
 *     而**其下的每个叶子键仍被判 0 引用 ⇒ 共有死键 ⇒ 棘轮翻红**。
 *   ⇒ 与 `useEnumLabel`（`tenants.maas.pool.`）**同一口径**。
 */
const TENANT_STATUS_PREFIX = 'tenants.status.'

/**
 * @param prefix 状态键前缀；不带尾点时自动补齐（两种形态等价）。
 */
export function useTenantStatusLabel(prefix: string = TENANT_STATUS_PREFIX) {
  const { t, te } = useI18n()

  function tenantStatusLabel(status: string): string {
    const base = prefix.endsWith('.') ? prefix : `${prefix}.`
    const key = `${base}${status}`
    return te(key) ? t(key) : status
  }

  return { tenantStatusLabel }
}
