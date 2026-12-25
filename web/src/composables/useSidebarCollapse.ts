/**
 * useSidebarCollapse — 侧栏布局状态管理
 *
 * 管理 IaPreviewSidebar 的折叠/展开、可拖动宽度、拖拽排序持久化状态。
 * 状态持久化到 localStorage：
 *   · llm-gateway-sidebar-collapsed —— 折叠态
 *   · llm-gateway-sidebar-width     —— 用户拖动后的宽度
 *   · llm-gateway-sidebar-order     —— 各分组内菜单项的自定义顺序
 * 2026-12-08: 新增折叠按钮需求支持。
 * 2026-12-25: 新增宽度与排序状态（可调整宽度 / 拖拽排序）。
 */
import { ref, watch } from 'vue'
import {
  clampSidebarWidth,
  normalizeNavOrder,
  SIDEBAR_DEFAULT_WIDTH,
  type SidebarOrderMap,
} from '../components/shell/sidebarLayout'

const STORAGE_KEY = 'llm-gateway-sidebar-collapsed'
const WIDTH_STORAGE_KEY = 'llm-gateway-sidebar-width'
const ORDER_STORAGE_KEY = 'llm-gateway-sidebar-order'

// 全局单例状态
const sidebarCollapsed = ref<boolean>(false)
const sidebarWidth = ref<number>(SIDEBAR_DEFAULT_WIDTH)
const sidebarOrder = ref<SidebarOrderMap>({})

function readStorage(key: string): string | null {
  if (typeof window === 'undefined') return null
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function writeStorage(key: string, value: string): void {
  if (typeof window === 'undefined') return
  try {
    localStorage.setItem(key, value)
  } catch {
    // 写入失败不影响功能
  }
}

// 初始化：从 localStorage 读取
function initSidebarCollapse() {
  if (typeof window === 'undefined') return
  const stored = readStorage(STORAGE_KEY)
  if (stored !== null) sidebarCollapsed.value = stored === 'true'

  const storedWidth = readStorage(WIDTH_STORAGE_KEY)
  if (storedWidth !== null) {
    const parsed = Number(storedWidth)
    if (Number.isFinite(parsed)) sidebarWidth.value = clampSidebarWidth(parsed)
  }

  const storedOrder = readStorage(ORDER_STORAGE_KEY)
  if (storedOrder) {
    try {
      sidebarOrder.value = normalizeNavOrder(JSON.parse(storedOrder))
    } catch {
      sidebarOrder.value = {}
    }
  }
}

// 持久化：状态变化时写入 localStorage
function setupPersistence() {
  if (typeof window === 'undefined') return
  watch(sidebarCollapsed, (collapsed) => {
    writeStorage(STORAGE_KEY, String(collapsed))
  })
  watch(sidebarWidth, (width) => {
    writeStorage(WIDTH_STORAGE_KEY, String(clampSidebarWidth(width)))
  })
  watch(
    sidebarOrder,
    (order) => {
      writeStorage(ORDER_STORAGE_KEY, JSON.stringify(order))
    },
    { deep: true },
  )
}

// 一次性初始化
let initialized = false
if (!initialized) {
  initSidebarCollapse()
  setupPersistence()
  initialized = true
}

export function useSidebarCollapse() {
  function toggle() {
    sidebarCollapsed.value = !sidebarCollapsed.value
  }

  function collapse() {
    sidebarCollapsed.value = true
  }

  function expand() {
    sidebarCollapsed.value = false
  }

  function setSidebarWidth(width: number) {
    sidebarWidth.value = clampSidebarWidth(width)
  }

  function resetSidebarWidth() {
    sidebarWidth.value = SIDEBAR_DEFAULT_WIDTH
  }

  function setSectionOrder(sectionId: string, keys: string[]) {
    if (!sectionId) return
    const next: SidebarOrderMap = { ...sidebarOrder.value }
    if (keys.length > 0) next[sectionId] = keys.slice()
    else delete next[sectionId]
    sidebarOrder.value = next
  }

  function resetSidebarOrder() {
    sidebarOrder.value = {}
  }

  return {
    sidebarCollapsed,
    sidebarWidth,
    sidebarOrder,
    toggle,
    collapse,
    expand,
    setSidebarWidth,
    resetSidebarWidth,
    setSectionOrder,
    resetSidebarOrder,
  }
}

/** 仅供测试：复位单例状态与持久化键。 */
export function _resetSidebarLayoutForTests(): void {
  sidebarCollapsed.value = false
  sidebarWidth.value = SIDEBAR_DEFAULT_WIDTH
  sidebarOrder.value = {}
  if (typeof window !== 'undefined') {
    try {
      localStorage.removeItem(STORAGE_KEY)
      localStorage.removeItem(WIDTH_STORAGE_KEY)
      localStorage.removeItem(ORDER_STORAGE_KEY)
    } catch {
      // ignore
    }
  }
}
