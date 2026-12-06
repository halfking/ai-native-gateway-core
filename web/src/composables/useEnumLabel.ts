import { useI18n } from 'vue-i18n'

/**
 * Resolve enum/status labels with fallback when API returns unknown values.
 *
 * ★ 前缀可以写成**带尾点**的形态（`tenants.maas.pool.`）或不带尾点
 *   （`tenants.maas.pool`）—— 两者等价。
 *
 *   为什么支持带尾点：仓内的死键门（`scripts/i18n-dead-key-guard.mjs`）靠扫描源码里的
 *   「以 `.` 结尾的点分字面量」来识别**动态取键前缀**（`PREFIX_LIT_RE`）。
 *   ⇒ 经本组合式取键的键，其叶子在源码里**不是字面量**（是运行时拼出来的），
 *   ⇒ 若调用点只写不带尾点的前缀，门会把它当成「静态引用了前缀本身」，
 *   而**其下的每个叶子键仍被判成 0 引用 ⇒ 共有死键** ⇒ 棘轮翻红。
 *   ⇒ 调用点写成带尾点形态（`enumLabel('tenants.maas.pool.', v)`）时，
 *   门会把它收进动态前缀集 ⇒ 其下的键豁免死键判定 ⇒ 与实际「活键」一致。
 */
export function useEnumLabel() {
  const { t, te } = useI18n()

  return function enumLabel(prefix: string, value?: string | null): string {
    // 统一成带尾点的基准前缀：两种入参形态都归一到这里。
    const base = prefix.endsWith('.') ? prefix : `${prefix}.`
    const unknownKey = `${base}_unknown`

    if (value == null || value === '' || value === 'undefined') {
      return te(unknownKey) ? t(unknownKey) : '—'
    }
    const key = `${base}${value}`
    if (te(key)) return t(key)
    return te(unknownKey) ? t(unknownKey) : String(value)
  }
}
