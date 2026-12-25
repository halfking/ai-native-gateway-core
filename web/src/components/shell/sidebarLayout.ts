/**
 * sidebarLayout — 左侧任务面侧栏的纯布局/排序逻辑。
 *
 * 与组件解耦，便于单测覆盖：
 *   · 可调整宽度：范围钳制与 RTL 方向下的拖动换算
 *   · 拖拽排序：解析持久化顺序、按自定义顺序稳定排序、单步移动
 */

export const SIDEBAR_DEFAULT_WIDTH = 248
export const SIDEBAR_MIN_WIDTH = 200
export const SIDEBAR_MAX_WIDTH = 420
export const SIDEBAR_COLLAPSED_WIDTH = 56
export const SIDEBAR_WIDTH_STEP = 8
export const SIDEBAR_WIDTH_STEP_LARGE = 24

export interface SidebarOrderMap {
  [sectionId: string]: string[]
}

/** 将任意输入钳制到可拖动宽度范围；非法值回退默认宽度。 */
export function clampSidebarWidth(width: unknown): number {
  const numeric = typeof width === 'number' ? width : Number(width)
  if (!Number.isFinite(numeric)) return SIDEBAR_DEFAULT_WIDTH
  return Math.min(SIDEBAR_MAX_WIDTH, Math.max(SIDEBAR_MIN_WIDTH, Math.round(numeric)))
}

/**
 * 把指针水平位移换算成新宽度。
 * RTL 下侧栏在右侧，向右拖（deltaX > 0）反而变窄。
 */
export function computeResizedWidth(startWidth: number, deltaX: number, rtl = false): number {
  const safeStart = clampSidebarWidth(startWidth)
  const safeDelta = Number.isFinite(deltaX) ? deltaX : 0
  return clampSidebarWidth(safeStart + (rtl ? -safeDelta : safeDelta))
}

/** 解析 localStorage 中的顺序表；丢弃非对象、非数组、非字符串项并去重。 */
export function normalizeNavOrder(raw: unknown): SidebarOrderMap {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const out: SidebarOrderMap = {}
  for (const [sectionId, value] of Object.entries(raw as Record<string, unknown>)) {
    if (!sectionId || !Array.isArray(value)) continue
    const seen = new Set<string>()
    const keys: string[] = []
    for (const item of value) {
      if (typeof item !== 'string' || !item || seen.has(item)) continue
      seen.add(item)
      keys.push(item)
    }
    if (keys.length > 0) out[sectionId] = keys
  }
  return out
}

/** 按持久化顺序稳定排序；未登记的新条目按原始顺序追加在末尾。 */
export function applyNavOrder<T>(
  items: readonly T[],
  getKey: (item: T) => string,
  order?: readonly string[],
): T[] {
  if (!order || order.length === 0) return items.slice()
  const rank = new Map<string, number>()
  order.forEach((key, index) => {
    if (!rank.has(key)) rank.set(key, index)
  })
  return items
    .map((item, index) => ({ item, index, key: getKey(item) }))
    .sort((a, b) => {
      const ra = rank.get(a.key)
      const rb = rank.get(b.key)
      if (ra === undefined && rb === undefined) return a.index - b.index
      if (ra === undefined) return 1
      if (rb === undefined) return -1
      return ra - rb || a.index - b.index
    })
    .map((entry) => entry.item)
}

/**
 * 把 fromKey 移动到 targetKey 之前/之后，返回新顺序（纯函数，不修改入参）。
 * 目标不存在、源键不存在或同一项时返回自身拷贝（调用方可用逐项相等判断无变化）。
 */
export function moveNavKey(
  keys: readonly string[],
  fromKey: string,
  targetKey: string,
  placeAfter: boolean,
): string[] {
  const current = keys.slice()
  if (fromKey === targetKey) return current
  const fromIndex = current.indexOf(fromKey)
  if (fromIndex < 0) return current
  current.splice(fromIndex, 1)
  const targetIndex = current.indexOf(targetKey)
  if (targetIndex < 0) return keys.slice()
  current.splice(targetIndex + (placeAfter ? 1 : 0), 0, fromKey)
  return current
}

export function navKeyListEquals(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false
  }
  return true
}
