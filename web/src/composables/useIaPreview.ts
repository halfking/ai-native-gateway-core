/**
 * useIaPreview — 信息架构切换开关（2026-12-06；默认入口 2026-12-26 切换为 next）。
 *
 * 与 theme.ts 同构：`?ia=next|current` URL 永远赢，其次 localStorage
 * （`llmgw_ia_preview`），无显式选择时默认 `next`（新左侧边栏入口）。
 * 旧版 IA 仍通过显式 `?ia=current` / localStorage `current` 或顶栏切换按钮可达。
 *
 * ★ 幂等写 data-ia：属性值未变不重写，避免 MutationObserver 自激
 *   （同类缺陷已在 applyTheme 修过，这里照抄纪律）。
 *
 * ★ 本开关只影响导航投影与可选壳层标记；不改路由 path、不改默认
 *   NAV_GROUPS / navCounts 真源。
 */
import { computed, ref, type Ref } from 'vue'

export type IaPreviewMode = 'current' | 'next'

export const IA_PREVIEW_STORAGE_KEY = 'llmgw_ia_preview'
export const URL_IA_KEY = 'ia'

/** 无 URL 参数且无本地偏好时的默认 IA：新左侧边栏（无需 ?ia=next）。 */
export const DEFAULT_IA_PREVIEW: IaPreviewMode = 'next'

export function isIaPreviewMode(value: unknown): value is IaPreviewMode {
  return value === 'current' || value === 'next'
}

function readUrlIa(search?: string): IaPreviewMode | null {
  if (typeof window === 'undefined') return null
  try {
    const params =
      search !== undefined
        ? new URLSearchParams(search)
        : new URLSearchParams(window.location.search)
    const raw = params.get(URL_IA_KEY)
    return isIaPreviewMode(raw) ? raw : null
  } catch {
    return null
  }
}

/** 把生效模式写到 <html data-ia>；值未变则跳过。 */
export function applyIaPreview(mode: IaPreviewMode): void {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  if (root.getAttribute('data-ia') !== mode) {
    root.setAttribute('data-ia', mode)
  }
}

/**
 * URL 透传：若 URL 带合法 ia，写入 localStorage 并 apply。
 * 返回 URL 上的值；无则 null。
 */
export function applyIaPreviewFromUrl(search?: string): IaPreviewMode | null {
  const fromUrl = readUrlIa(search)
  if (fromUrl) {
    try {
      localStorage.setItem(IA_PREVIEW_STORAGE_KEY, fromUrl)
    } catch {
      /* ignore */
    }
    applyIaPreview(fromUrl)
  }
  return fromUrl
}

/** 求值（可含 URL 写入副作用）。启动时用。 */
export function detectIaPreview(): IaPreviewMode {
  const fromUrl = applyIaPreviewFromUrl()
  if (fromUrl) return fromUrl
  try {
    const saved = localStorage.getItem(IA_PREVIEW_STORAGE_KEY)
    if (isIaPreviewMode(saved)) {
      applyIaPreview(saved)
      return saved
    }
  } catch {
    /* ignore */
  }
  applyIaPreview(DEFAULT_IA_PREVIEW)
  return DEFAULT_IA_PREVIEW
}

/** 纯读当前生效模式（观察者回调必须用这个，勿用 detect）。 */
export function currentIaPreview(): IaPreviewMode {
  if (typeof document !== 'undefined') {
    const attr = document.documentElement.getAttribute('data-ia')
    if (isIaPreviewMode(attr)) return attr
  }
  try {
    const saved = localStorage.getItem(IA_PREVIEW_STORAGE_KEY)
    if (isIaPreviewMode(saved)) return saved
  } catch {
    /* ignore */
  }
  return DEFAULT_IA_PREVIEW
}

const _boot = detectIaPreview()
const iaModeRef: Ref<IaPreviewMode> = ref(_boot)

export function setIaPreview(mode: IaPreviewMode): void {
  try {
    localStorage.setItem(IA_PREVIEW_STORAGE_KEY, mode)
  } catch {
    /* ignore */
  }
  applyIaPreview(mode)
  // ★ 2026-12-27 审计修正：同步模块级 ref，否则直接调用导出的 setIaPreview /
  // toggleIaPreview 时（以及 useIaPreview() 直接返回的 setIaPreview）只写
  // localStorage/data-ia/history，不触发 isNextIa 等 computed 重新求值
  // （computed 的缓存只在响应式依赖变化时失效）。
  iaModeRef.value = mode
  if (typeof window !== 'undefined') {
    try {
      const url = new URL(window.location.href)
      url.searchParams.set(URL_IA_KEY, mode)
      window.history.replaceState(window.history.state, '', url.toString())
    } catch {
      /* ignore */
    }
  }
}

export function toggleIaPreview(): IaPreviewMode {
  const next: IaPreviewMode = currentIaPreview() === 'next' ? 'current' : 'next'
  setIaPreview(next)
  return next
}

/**
 * 路由变化时调用：若 URL 带 ?ia= 则覆盖并持久化；否则保持 data-ia / storage。
 * 不在无 query 时强制回退 current（否则会清掉用户已选的 next）。
 */
export function syncIaPreviewFromLocation(search?: string): IaPreviewMode {
  const fromUrl = applyIaPreviewFromUrl(search)
  if (fromUrl) {
    iaModeRef.value = fromUrl
    return fromUrl
  }
  const cur = currentIaPreview()
  iaModeRef.value = cur
  applyIaPreview(cur)
  return cur
}


export function useIaPreview() {
  const mode = computed({
    get: () => {
      const cur = currentIaPreview()
      if (iaModeRef.value !== cur) iaModeRef.value = cur
      return iaModeRef.value
    },
    set: (v: IaPreviewMode) => {
      setIaPreview(v)
      iaModeRef.value = v
    },
  })

  const isNextIa = computed(() => mode.value === 'next')

  function enableNext(): void {
    mode.value = 'next'
  }
  function enableCurrent(): void {
    mode.value = 'current'
  }
  function toggle(): void {
    mode.value = mode.value === 'next' ? 'current' : 'next'
  }

  return { mode, isNextIa, enableNext, enableCurrent, toggle, setIaPreview }
}

/** 仅供测试：复位单例状态。 */
export function _resetIaPreviewForTests(): void {
  try {
    localStorage.removeItem(IA_PREVIEW_STORAGE_KEY)
  } catch {
    /* ignore */
  }
  applyIaPreview(DEFAULT_IA_PREVIEW)
  iaModeRef.value = DEFAULT_IA_PREVIEW
}
