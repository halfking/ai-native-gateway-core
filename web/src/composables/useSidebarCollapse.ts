/**
 * useSidebarCollapse — 侧栏折叠状态管理
 * 
 * 管理 IaPreviewSidebar 的展开/收起状态，状态持久化到 localStorage。
 * 2026-12-08: 新增折叠按钮需求支持。
 */
import { ref, watch } from 'vue'

const STORAGE_KEY = 'llm-gateway-sidebar-collapsed'

// 全局单例状态
const sidebarCollapsed = ref<boolean>(false)

// 初始化：从 localStorage 读取
function initSidebarCollapse() {
  if (typeof window === 'undefined') return
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (stored !== null) {
      sidebarCollapsed.value = stored === 'true'
    }
  } catch {
    // localStorage 访问失败静默回退默认值
  }
}

// 持久化：状态变化时写入 localStorage
function setupPersistence() {
  if (typeof window === 'undefined') return
  watch(sidebarCollapsed, (collapsed) => {
    try {
      localStorage.setItem(STORAGE_KEY, String(collapsed))
    } catch {
      // 写入失败不影响功能
    }
  })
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

  return {
    sidebarCollapsed,
    toggle,
    collapse,
    expand,
  }
}
