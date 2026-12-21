/**
 * onBrandColor.ts — 「压在品牌色实底上的文字色」（2026-12-21 配色审计 C-01/C-02）。
 *
 * ── 背景 ──────────────────────────────────────────────────────────────
 * 审计（reports/llm-kxpms-color-audit/，2026-12-21）发现：应用里有一批
 * **在 JS 里拼 style** 的徽章（内联 backgroundColor + 写死的 `color: '#fff'`），
 * 它们的底色来自一张**字面量 hex 调色板**（不是主题令牌）——
 * 例如 QUALITY_GRADE_COLORS 的 D 档、statusColors 的 no_data 档。
 * ⇒ 改 --kx-* 令牌对它们**完全无效**（令牌变了，这些色块纹丝不动）。
 *
 * 例：相关系数徽章压 #eab308（亮黄）白字只有 1.92:1；凭据热力图 no_data 压 #e5e7eb 白字 1.24:1。
 *
 * ── 判据 ──────────────────────────────────────────────────────────────
 * 给定一个**实底色**，在「白字 / 深墨字」之间取**对比度更高**的那个。
 * WCAG 2.x AA：正文 4.5:1，大字（≥24px 或 ≥18.66px 且加粗）3.0:1。
 * 徽章上的文字都是小号 ⇒ 一律按 4.5:1 判。
 *
 * ★ 为什么不是「一律白」或「一律深墨」：
 *   一律白 ⇒ 浅底（黄 #eab308 1.92、青 #84cc16 1.98）全线不过；
 *   一律深墨 ⇒ 深底（暗红 #dc2626 3.88）不过。
 *   ⇒ 必须**逐色选**。
 *
 * ★★ 主题相关性（关键，别搞错）──────────────────────────────────────
 *   本函数**只用于底色是字面量 hex 的场景**。这类底色在亮暗两套皮肤里**相同**
 *   ⇒ 「白字还是深墨字」的答案也**与主题无关** ⇒ 静态色值就是正解。
 *
 *   而底色是**主题令牌**（var(--accent) / var(--warning) / var(--muted) …）时，
 *   底色在亮暗两套皮肤里一深一浅，文字色必须**跟着翻** ⇒ 那种场景**不要用本函数**，
 *   要用 `var(--on-primary)`（它与主色令牌同步翻转：亮=白 / 暗=深墨）。
 *
 *   判据一句话：**底色是字面量 hex ⇒ 用本函数；底色是 var(--…) ⇒ 用 var(--on-primary)。**
 */

/** 深墨：压在亮色实底上的文字色（= --kx-text-on-primary 的暗色值）。 */
export const BRAND_INK = '#0b1220'
/** 纯白：压在深色实底上的文字色（= --kx-text-on-primary 的亮色值）。 */
export const BRAND_WHITE = '#ffffff'

function hexToRgb(hex: string): [number, number, number] | null {
  let h = hex.trim().replace(/^#/, '')
  if (h.length === 3) h = h.split('').map((c) => c + c).join('')
  if (h.length !== 6 || !/^[0-9a-f]{6}$/i.test(h)) return null
  return [
    parseInt(h.slice(0, 2), 16),
    parseInt(h.slice(2, 4), 16),
    parseInt(h.slice(4, 6), 16),
  ]
}

/** WCAG 相对亮度。 */
function relativeLuminance(rgb: [number, number, number]): number {
  const [r, g, b] = rgb.map((v) => {
    const c = v / 255
    return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4)
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

/** WCAG 对比度（1..21）。非 hex 输入返回 0。 */
export function contrastRatio(fg: string, bg: string): number {
  const a = hexToRgb(fg)
  const b = hexToRgb(bg)
  if (!a || !b) return 0
  const l1 = relativeLuminance(a)
  const l2 = relativeLuminance(b)
  const hi = Math.max(l1, l2)
  const lo = Math.min(l1, l2)
  return (hi + 0.05) / (lo + 0.05)
}

/**
 * 在「白字 / 深墨字」之间选对比度更高的那个。
 *
 * @param bg 实底色（6 位 hex，可带 #）
 * @returns 文字色（含 #）
 */
export function onBrandColor(bg: string): string {
  const ink = contrastRatio(BRAND_INK, bg)
  const white = contrastRatio(BRAND_WHITE, bg)
  return ink >= white ? BRAND_INK : BRAND_WHITE
}

/**
 * 行内 style 场景：返回可直接展开的 style 对象。
 *
 * @param bg 实底色（6 位 hex，可带 #）
 */
export function onBrandStyle(bg: string): { backgroundColor: string; color: string } {
  return { backgroundColor: bg.startsWith('#') ? bg : `#${bg}`, color: onBrandColor(bg) }
}
