<script setup lang="ts">
/**
 * IaPreviewSidebar — ?ia=next 桌面左侧任务面导航。
 * 数据与 AppTopbar / AppNavDrawer 同源（useAppNav）。
 * 仅在预览 IA + 非移动布局下由 App.vue 挂载；旧 IA 不渲染。
 * 2026-12-08: 支持折叠/展开状态（useSidebarCollapse）。
 * 2026-12-09: 折叠态点击分组按钮弹出浮层子菜单，保证收起后仍可完整操作。
 * 2026-12-25: 侧栏交互升级：
 *   ① 滑动式选中指示器（共享高亮胶囊随路由滑动）
 *   ② 折叠时文字自然退场、图标保持对齐、内容区同步伸缩
 *   ③ 手风琴二级菜单（箭头旋转 + 子项依次展开 + 下方内容自然让位）
 *   ④ 折叠态悬浮/点击直接唤出二级菜单（带悬停桥接与入场过渡）
 *   ⑤ 可拖动边缘调整宽度（键盘/双击复位 + 持久化 + RTL 适配）
 *   ⑥ 拖拽排序（实时让位 / FLIP 过渡 + 持久化 + 取消还原）
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppNav } from '../../composables/useAppNav'
import { useRequestAnomalyBadge } from '../../composables/useRequestAnomalyBadge'
import { useSidebarCollapse } from '../../composables/useSidebarCollapse'
import { isNavItemActive } from '../../config/appNav'
import { navActivePath } from '../../config/maintainHost'
import {
  applyNavOrder,
  computeResizedWidth,
  moveNavKey,
  navKeyListEquals,
  SIDEBAR_MAX_WIDTH,
  SIDEBAR_MIN_WIDTH,
  SIDEBAR_WIDTH_STEP,
  SIDEBAR_WIDTH_STEP_LARGE,
} from './sidebarLayout'

const { t } = useI18n()
const { route, navGroups, navPrimaryResolved, navLabel } = useAppNav()
const { totalUnresolved } = useRequestAnomalyBadge()
const {
  sidebarCollapsed,
  sidebarWidth,
  sidebarOrder,
  setSidebarWidth,
  resetSidebarWidth,
  setSectionOrder,
} = useSidebarCollapse()
const requestAnomalyCount = totalUnresolved

type ResolvedItem = {
  item: { path: string; label?: string; icon?: string; exact?: boolean; labelKey?: string }
  resolved: { path: string; external?: boolean; activateAction?: boolean }
}

type NavSection = {
  id: string
  flat: boolean
  label?: string
  labelKey?: string
  items: ResolvedItem[]
}

const sections = computed<NavSection[]>(() => [
  {
    id: '__primary',
    flat: true,
    items: navPrimaryResolved.value as unknown as ResolvedItem[],
  },
  ...navGroups.value.map((g) => ({
    id: g.id,
    flat: false,
    label: g.label,
    labelKey: g.labelKey,
    items: g.items as unknown as ResolvedItem[],
  })),
])

/* ── 折叠 / 手风琴 ─────────────────────────────────────────────── */

const expanded = ref<Set<string>>(new Set())

function groupActive(items: ResolvedItem[]): boolean {
  const cur = navActivePath(route.path)
  return items.some(({ item }) => isNavItemActive(item.path, cur, item.exact))
}

function groupLabel(section: Pick<NavSection, 'label' | 'labelKey'>): string {
  return navLabel(section.labelKey, section.label ?? '')
}

function groupIcon(section: Pick<NavSection, 'label' | 'labelKey'>): string {
  return (groupLabel(section) || '•').charAt(0)
}

/** 手风琴：只保留当前激活组展开；路由进入组内时自动展开该组。 */
function ensureActiveGroupsExpanded() {
  const activeIds = sections.value
    .filter((s) => !s.flat && s.items.length > 0 && groupActive(s.items))
    .map((s) => s.id)
  if (activeIds.length === 0) return
  const nextId = activeIds[0]
  if (expanded.value.size === 1 && expanded.value.has(nextId)) return
  expanded.value = new Set([nextId])
}

function toggleGroup(id: string) {
  expanded.value = expanded.value.has(id) ? new Set<string>() : new Set([id])
}

function isGroupOpen(section: NavSection): boolean {
  return !sidebarCollapsed.value && expanded.value.has(section.id)
}

function onCollapseTransitionEnd(event: TransitionEvent) {
  if (event.target !== event.currentTarget) return
  if (event.propertyName !== 'grid-template-rows') return
  scheduleIndicatorSync(0)
}

/* ── 菜单项排序（拖拽排序） ─────────────────────────────────────── */

function entryKey(entry: ResolvedItem): string {
  return `${entry.item.path}::${entry.item.labelKey ?? entry.item.label ?? ''}`
}

function orderedItems(section: NavSection): ResolvedItem[] {
  return applyNavOrder(section.items, entryKey, sidebarOrder.value[section.id])
}

type DragSession = {
  sectionId: string
  key: string
  originalKeys: string[]
  dropped: boolean
}

let dragSession: DragSession | null = null
const draggingEntry = ref<{ sectionId: string; key: string } | null>(null)

function isEntryDragging(sectionId: string, entry: ResolvedItem): boolean {
  const cur = draggingEntry.value
  return !!cur && cur.sectionId === sectionId && cur.key === entryKey(entry)
}

function onItemDragStart(section: NavSection, entry: ResolvedItem, event: DragEvent) {
  if (sidebarCollapsed.value) {
    event.preventDefault()
    return
  }
  const key = entryKey(entry)
  dragSession = {
    sectionId: section.id,
    key,
    originalKeys: orderedItems(section).map(entryKey),
    dropped: false,
  }
  draggingEntry.value = { sectionId: section.id, key }
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    try {
      event.dataTransfer.setData('text/plain', entry.item.path)
    } catch {
      /* 某些环境禁止写入自定义拖拽数据，不影响排序 */
    }
  }
  event.stopPropagation()
}

function onItemDragOver(section: NavSection, entry: ResolvedItem, event: DragEvent) {
  if (!dragSession || dragSession.sectionId !== section.id) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'

  const targetKey = entryKey(entry)
  if (targetKey === dragSession.key) return

  const currentKeys = orderedItems(section).map(entryKey)
  const targetEl = event.currentTarget as HTMLElement | null
  if (!targetEl) return
  const rect = targetEl.getBoundingClientRect()
  const placeAfter = rect.height > 0 ? event.clientY > rect.top + rect.height / 2 : false
  const nextKeys = moveNavKey(currentKeys, dragSession.key, targetKey, placeAfter)
  if (navKeyListEquals(nextKeys, currentKeys)) return

  setSectionOrder(section.id, nextKeys)
  nextTick(() => {
    syncIndicatorNow()
    scheduleIndicatorSync(260)
  })
}

function onItemDrop(section: NavSection, event: DragEvent) {
  if (!dragSession) return
  event.preventDefault()
  if (dragSession.sectionId === section.id) dragSession.dropped = true
}

function onItemDragEnd() {
  if (dragSession && !dragSession.dropped) {
    setSectionOrder(dragSession.sectionId, dragSession.originalKeys)
  }
  dragSession = null
  draggingEntry.value = null
  nextTick(() => {
    syncIndicatorNow()
    scheduleIndicatorSync(260)
  })
}

/* ── 滑动式选中指示器 ───────────────────────────────────────────── */

const asideEl = ref<HTMLElement | null>(null)
const navEl = ref<HTMLElement | null>(null)
const indicatorReady = ref(false)
const indicatorStyle = ref<Record<string, string>>({ opacity: '0' })
let indicatorTimer: ReturnType<typeof setTimeout> | null = null

function elementVisible(el: HTMLElement): boolean {
  const rect = el.getBoundingClientRect()
  if (rect.height <= 0 || rect.width <= 0) return false
  if (typeof getComputedStyle !== 'function') return true
  const cs = getComputedStyle(el)
  return cs.display !== 'none' && cs.visibility !== 'hidden'
}

function findActiveTarget(): HTMLElement | null {
  const nav = navEl.value
  if (!nav) return null
  const links = Array.from(nav.querySelectorAll<HTMLElement>('.ia-sidebar__link.active'))
  for (const el of links) {
    // 折叠区收起时子项仍保留布局盒（被 overflow 裁切/隐藏），不能只量自身 rect。
    const collapse = el.closest<HTMLElement>('.ia-sidebar__collapse')
    if (collapse && !collapse.classList.contains('is-open')) continue
    if (!elementVisible(el)) continue
    return el
  }
  const groups = Array.from(nav.querySelectorAll<HTMLElement>('.ia-sidebar__group-btn.has-active'))
  for (const el of groups) {
    if (elementVisible(el)) return el
  }
  return null
}

function syncIndicatorNow() {
  const nav = navEl.value
  if (!nav) return
  const target = findActiveTarget()
  if (!target) {
    indicatorStyle.value = { ...indicatorStyle.value, opacity: '0' }
    return
  }
  const navRect = nav.getBoundingClientRect()
  const rect = target.getBoundingClientRect()
  const top = Math.round((rect.top - navRect.top) * 100) / 100
  indicatorStyle.value = {
    transform: `translate3d(0, ${top}px, 0)`,
    opacity: '1',
  }
}

function scheduleIndicatorSync(delayMs = 0) {
  if (indicatorTimer) {
    clearTimeout(indicatorTimer)
    indicatorTimer = null
  }
  if (delayMs <= 0) {
    syncIndicatorNow()
    return
  }
  indicatorTimer = setTimeout(() => {
    indicatorTimer = null
    syncIndicatorNow()
    syncFlyoutIndicator()
  }, delayMs)
}

/* ── 悬浮式二级菜单（折叠态） ───────────────────────────────────── */

const flyoutGroupId = ref<string | null>(null)
const flyoutStyle = ref<Record<string, string>>({})
const flyoutTrigger = ref<HTMLElement | null>(null)
const flyoutEl = ref<HTMLElement | null>(null)
const flyoutListEl = ref<HTMLElement | null>(null)
const flyoutIndicatorStyle = ref<Record<string, string> | null>(null)
const flyoutIndicatorReady = ref(false)

let flyoutOpenedBy: 'hover' | 'click' | null = null
let flyoutOpenTimer: ReturnType<typeof setTimeout> | null = null
let flyoutCloseTimer: ReturnType<typeof setTimeout> | null = null

const flyoutSection = computed<NavSection | null>(() => {
  const id = flyoutGroupId.value
  if (!id) return null
  const section = sections.value.find((s) => !s.flat && s.id === id)
  return section ?? null
})

const flyoutItems = computed<ResolvedItem[]>(() =>
  flyoutSection.value ? orderedItems(flyoutSection.value) : [],
)

const flyoutGroupLabel = computed(() => {
  const section = flyoutSection.value
  return section ? groupLabel(section) : ''
})

function clearFlyoutTimers() {
  if (flyoutOpenTimer) {
    clearTimeout(flyoutOpenTimer)
    flyoutOpenTimer = null
  }
  if (flyoutCloseTimer) {
    clearTimeout(flyoutCloseTimer)
    flyoutCloseTimer = null
  }
}

function closeFlyout() {
  clearFlyoutTimers()
  flyoutGroupId.value = null
  flyoutTrigger.value = null
  flyoutOpenedBy = null
  flyoutIndicatorStyle.value = null
  flyoutIndicatorReady.value = false
}

function syncFlyoutPosition() {
  const trigger = flyoutTrigger.value
  if (!trigger || typeof window === 'undefined') return
  const rect = trigger.getBoundingClientRect()
  const flyoutHeight = flyoutEl.value?.offsetHeight ?? 0
  const flyoutWidth = flyoutEl.value?.offsetWidth ?? 0
  const gap = 8
  const maxTop = Math.max(gap, window.innerHeight - flyoutHeight - gap)
  const style: Record<string, string> = {
    position: 'fixed',
    top: `${Math.max(gap, Math.min(rect.top, maxTop))}px`,
    zIndex: '1000',
  }
  const isRtl = getComputedStyle(trigger).direction === 'rtl'
  if (isRtl) {
    // RTL 下侧栏位于右侧，浮层应出现在触发按钮左侧（用 right 定位避免溢出视口）
    const rawRight = window.innerWidth - rect.left + gap
    const maxRight = Math.max(gap, window.innerWidth - flyoutWidth - gap)
    style.right = `${Math.round(Math.max(gap, Math.min(rawRight, maxRight)))}px`
  } else {
    const rawLeft = rect.right + gap
    const maxLeft = Math.max(gap, window.innerWidth - flyoutWidth - gap)
    style.left = `${Math.round(Math.max(gap, Math.min(rawLeft, maxLeft)))}px`
  }
  flyoutStyle.value = style
}

function syncFlyoutIndicator() {
  const list = flyoutListEl.value
  if (!list) {
    flyoutIndicatorStyle.value = null
    return
  }
  const active = list.querySelector<HTMLElement>('.ia-sidebar__flyout-item.active')
  if (!active || !elementVisible(active)) {
    flyoutIndicatorStyle.value = null
    return
  }
  const listRect = list.getBoundingClientRect()
  const rect = active.getBoundingClientRect()
  const top = Math.round((rect.top - listRect.top) * 100) / 100
  flyoutIndicatorStyle.value = {
    transform: `translate3d(0, ${top}px, 0)`,
    opacity: '1',
  }
}

function revealFlyoutIndicator() {
  flyoutIndicatorReady.value = false
  nextTick(() => {
    syncFlyoutPosition()
    syncFlyoutIndicator()
    const raf = typeof requestAnimationFrame === 'function'
      ? requestAnimationFrame
      : (cb: FrameRequestCallback) => setTimeout(() => cb(0), 0)
    raf(() => {
      flyoutIndicatorReady.value = true
    })
  })
}

function openFlyout(id: string, trigger: EventTarget | null, source: 'hover' | 'click') {
  clearFlyoutTimers()
  if (trigger instanceof HTMLElement) flyoutTrigger.value = trigger
  const switched = flyoutGroupId.value !== id
  flyoutGroupId.value = id
  flyoutOpenedBy = source
  if (switched) {
    flyoutIndicatorStyle.value = null
    flyoutIndicatorReady.value = false
  }
  revealFlyoutIndicator()
}

function requestOpenFlyout(id: string, trigger: EventTarget | null, delay: number) {
  if (!sidebarCollapsed.value) return
  clearFlyoutTimers()
  if (flyoutGroupId.value === id) return
  if (delay <= 0) {
    openFlyout(id, trigger, 'hover')
    return
  }
  flyoutOpenTimer = setTimeout(() => {
    flyoutOpenTimer = null
    openFlyout(id, trigger, 'hover')
  }, delay)
}

function requestCloseFlyout(delay = 160) {
  if (flyoutOpenTimer) {
    clearTimeout(flyoutOpenTimer)
    flyoutOpenTimer = null
  }
  if (flyoutCloseTimer) clearTimeout(flyoutCloseTimer)
  flyoutCloseTimer = setTimeout(() => {
    flyoutCloseTimer = null
    closeFlyout()
  }, delay)
}

function onGroupMouseEnter(section: NavSection, event: MouseEvent) {
  if (!sidebarCollapsed.value) return
  requestOpenFlyout(section.id, event.currentTarget, 70)
}

function onGroupMouseLeave() {
  if (!sidebarCollapsed.value) return
  if (flyoutOpenedBy === 'hover') requestCloseFlyout(160)
}

function onFlyoutMouseEnter() {
  if (flyoutCloseTimer) {
    clearTimeout(flyoutCloseTimer)
    flyoutCloseTimer = null
  }
  if (flyoutOpenTimer) {
    clearTimeout(flyoutOpenTimer)
    flyoutOpenTimer = null
  }
}

function onFlyoutMouseLeave() {
  if (flyoutOpenedBy === 'hover') requestCloseFlyout(160)
}

function onFlyoutAfterEnter() {
  syncFlyoutPosition()
  syncFlyoutIndicator()
}

function onGroupClick(section: NavSection, event: MouseEvent) {
  if (sidebarCollapsed.value) {
    if (flyoutGroupId.value === section.id) {
      if (flyoutOpenedBy === 'hover') {
        // 悬停已唤出时，点击图标只「钉住」不关闭，符合「点击图标直接唤出」的直觉。
        flyoutOpenedBy = 'click'
        if (flyoutCloseTimer) {
          clearTimeout(flyoutCloseTimer)
          flyoutCloseTimer = null
        }
        return
      }
      closeFlyout()
      return
    }
    openFlyout(section.id, event.currentTarget, 'click')
    return
  }
  toggleGroup(section.id)
}

function handleOutsideClick(event: MouseEvent) {
  if (!flyoutGroupId.value) return
  const target = event.target as HTMLElement | null
  if (!target) return
  if (target.closest('.ia-sidebar') || target.closest('.ia-sidebar__flyout')) return
  closeFlyout()
}

function handleKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && flyoutGroupId.value) closeFlyout()
}

function handleViewportChange(event?: Event) {
  if (!flyoutGroupId.value) return
  // 浮层内部滚动不应关闭浮层；页面/侧栏滚动与窗口尺寸变化才关闭。
  const target = event?.target
  if (target instanceof HTMLElement && target.closest('.ia-sidebar__flyout, .ia-sidebar')) return
  closeFlyout()
}

/* ── 可调整宽度侧栏 ─────────────────────────────────────────────── */

const isResizing = ref(false)
type ResizeSession = {
  startX: number
  startWidth: number
  rtl: boolean
}
let resizeSession: ResizeSession | null = null

function isRtlRoot(): boolean {
  const el = asideEl.value
  if (!el || typeof getComputedStyle !== 'function') return false
  return getComputedStyle(el).direction === 'rtl'
}

function onResizePointerDown(event: PointerEvent) {
  if (sidebarCollapsed.value) return
  if (typeof event.button === 'number' && event.button !== 0) return
  const el = asideEl.value
  if (!el) return
  event.preventDefault()
  resizeSession = {
    startX: event.clientX,
    startWidth: sidebarWidth.value,
    rtl: isRtlRoot(),
  }
  isResizing.value = true
  if (typeof window !== 'undefined') {
    window.addEventListener('pointermove', onResizePointerMove)
    window.addEventListener('pointerup', onResizePointerUp)
    window.addEventListener('pointercancel', onResizePointerUp)
  }
  if (typeof document !== 'undefined') {
    document.body.style.cursor = 'col-resize'
    document.body.style.userSelect = 'none'
  }
  const handle = event.currentTarget as HTMLElement | null
  if (handle && typeof handle.setPointerCapture === 'function' && typeof event.pointerId === 'number') {
    try {
      handle.setPointerCapture(event.pointerId)
    } catch {
      /* ignore */
    }
  }
}

function onResizePointerMove(event: PointerEvent) {
  if (!resizeSession) return
  event.preventDefault?.()
  const next = computeResizedWidth(
    resizeSession.startWidth,
    event.clientX - resizeSession.startX,
    resizeSession.rtl,
  )
  setSidebarWidth(next)
  syncIndicatorNow()
}

function cleanupResize() {
  if (!resizeSession) return
  if (typeof window !== 'undefined') {
    window.removeEventListener('pointermove', onResizePointerMove)
    window.removeEventListener('pointerup', onResizePointerUp)
    window.removeEventListener('pointercancel', onResizePointerUp)
  }
  resizeSession = null
  isResizing.value = false
  if (typeof document !== 'undefined') {
    document.body.style.cursor = ''
    document.body.style.userSelect = ''
  }
}

function onResizePointerUp() {
  cleanupResize()
  nextTick(() => scheduleIndicatorSync(0))
}

function onResizeReset() {
  resetSidebarWidth()
  nextTick(() => scheduleIndicatorSync(0))
}

function onResizeKeydown(event: KeyboardEvent) {
  if (sidebarCollapsed.value) return
  const rtl = isRtlRoot()
  const step = event.shiftKey ? SIDEBAR_WIDTH_STEP_LARGE : SIDEBAR_WIDTH_STEP
  if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
    event.preventDefault()
    const deltaX = event.key === 'ArrowRight' ? step : -step
    setSidebarWidth(computeResizedWidth(sidebarWidth.value, deltaX, rtl))
  } else if (event.key === 'Home') {
    event.preventDefault()
    setSidebarWidth(SIDEBAR_MIN_WIDTH)
  } else if (event.key === 'End') {
    event.preventDefault()
    setSidebarWidth(SIDEBAR_MAX_WIDTH)
  }
  nextTick(() => scheduleIndicatorSync(0))
}

/* ── 展示辅助 ───────────────────────────────────────────────────── */

function itemLabel(entry: ResolvedItem): string {
  return navLabel(
    entry.resolved.activateAction ? undefined : entry.item.labelKey,
    entry.resolved.activateAction ? t('nav.item.activateAction') : entry.item.label,
  )
}

function showAnomalyBadge(path: string): boolean {
  return path === '/format-anomalies' && requestAnomalyCount.value > 0
}

function anomalyBadgeText(): string | number {
  return requestAnomalyCount.value > 99 ? '99+' : requestAnomalyCount.value
}

/** 活性：对照真源 path（/maintain/...），兼容宿主路由 /maintain-host/... */
function linkActive(entry: ResolvedItem): boolean {
  const cur = navActivePath(route.path)
  return (
    isNavItemActive(entry.item.path, cur, entry.item.exact) ||
    isNavItemActive(entry.resolved.path, route.path, entry.item.exact)
  )
}

/** 获取菜单项图标（新预览导航无 emoji 图标时使用首字母 fallback） */
function itemIcon(entry: ResolvedItem): string {
  if (entry.item.icon) return entry.item.icon
  const label = itemLabel(entry)
  return label.charAt(0).toUpperCase()
}

/* ── 生命周期与响应 ─────────────────────────────────────────────── */

watch(
  () => route.path,
  () => {
    closeFlyout()
    ensureActiveGroupsExpanded()
    nextTick(() => {
      scheduleIndicatorSync(0)
      scheduleIndicatorSync(300)
      syncFlyoutIndicator()
    })
  },
  { immediate: true },
)

watch(
  expanded,
  () => {
    nextTick(() => {
      scheduleIndicatorSync(0)
      scheduleIndicatorSync(300)
      if (flyoutGroupId.value) syncFlyoutIndicator()
    })
  },
  { deep: true },
)

watch(sidebarCollapsed, (collapsed) => {
  if (!collapsed) closeFlyout()
  nextTick(() => {
    scheduleIndicatorSync(0)
    scheduleIndicatorSync(300)
  })
})

watch(sidebarWidth, () => {
  nextTick(() => scheduleIndicatorSync(0))
})

watch(
  sidebarOrder,
  () => {
    nextTick(() => {
      scheduleIndicatorSync(0)
      scheduleIndicatorSync(280)
      if (flyoutGroupId.value) syncFlyoutIndicator()
    })
  },
  { deep: true },
)

watch(
  () =>
    sections.value
      .map((s) => `${s.id}:${orderedItems(s).map(entryKey).join(',')}`)
      .join('|'),
  () => {
    nextTick(() => {
      scheduleIndicatorSync(0)
      if (flyoutGroupId.value) {
        syncFlyoutPosition()
        syncFlyoutIndicator()
      }
    })
  },
)

onMounted(() => {
  document.addEventListener('click', handleOutsideClick)
  document.addEventListener('keydown', handleKeydown)
  window.addEventListener('resize', handleViewportChange)
  window.addEventListener('scroll', handleViewportChange, true)
  nextTick(() => {
    syncIndicatorNow()
    const raf = typeof requestAnimationFrame === 'function'
      ? requestAnimationFrame
      : (cb: FrameRequestCallback) => setTimeout(() => cb(0), 0)
    raf(() => {
      indicatorReady.value = true
      syncIndicatorNow()
    })
  })
})

onBeforeUnmount(() => {
  document.removeEventListener('click', handleOutsideClick)
  document.removeEventListener('keydown', handleKeydown)
  window.removeEventListener('resize', handleViewportChange)
  window.removeEventListener('scroll', handleViewportChange, true)
  clearFlyoutTimers()
  if (indicatorTimer) {
    clearTimeout(indicatorTimer)
    indicatorTimer = null
  }
  cleanupResize()
})
</script>

<template>
  <aside
    ref="asideEl"
    class="ia-sidebar"
    :class="{ 'ia-sidebar--collapsed': sidebarCollapsed, 'is-resizing': isResizing }"
    :style="{ '--ia-sidebar-w': `${sidebarWidth}px` }"
    :aria-label="t('nav.mainAria')"
    data-testid="ia-preview-sidebar"
  >
    <div class="ia-sidebar__scroll">
      <nav ref="navEl" class="ia-sidebar__nav">
        <span
          class="ia-sidebar__indicator"
          :class="{ 'ia-sidebar__indicator--ready': indicatorReady }"
          :style="indicatorStyle"
          aria-hidden="true"
          data-testid="ia-sidebar-active-indicator"
        />
        <div
          v-for="section in sections"
          :key="section.id"
          class="ia-sidebar__section"
          :class="{
            'ia-sidebar__section--primary': section.flat,
            'ia-sidebar__section--group': !section.flat,
          }"
        >
          <template v-if="section.flat">
            <TransitionGroup tag="div" name="ia-sort" class="ia-sidebar__list">
              <div
                v-for="(entry, index) in orderedItems(section)"
                :key="entryKey(entry)"
                class="ia-sidebar__item"
                :class="{ 'is-dragging': isEntryDragging(section.id, entry) }"
                :style="{ '--i': String(index) }"
                :draggable="!sidebarCollapsed"
                :data-nav-key="entryKey(entry)"
                @dragstart="onItemDragStart(section, entry, $event)"
                @dragover="onItemDragOver(section, entry, $event)"
                @drop="onItemDrop(section, $event)"
                @dragend="onItemDragEnd()"
              >
                <a
                  v-if="entry.resolved.external"
                  :href="entry.resolved.path"
                  class="ia-sidebar__link"
                  :class="{ active: linkActive(entry) }"
                  :data-nav-active="linkActive(entry) ? 'true' : undefined"
                  :title="sidebarCollapsed ? itemLabel(entry) : undefined"
                >
                  <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
                  <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
                </a>
                <router-link
                  v-else
                  :to="entry.resolved.path"
                  class="ia-sidebar__link"
                  :class="{ active: linkActive(entry) }"
                  :data-nav-active="linkActive(entry) ? 'true' : undefined"
                  :title="sidebarCollapsed ? itemLabel(entry) : undefined"
                >
                  <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
                  <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
                </router-link>
                <span
                  v-if="!sidebarCollapsed"
                  class="ia-sidebar__drag-handle"
                  :title="t('nav.reorderItem')"
                  aria-hidden="true"
                >
                  <svg viewBox="0 0 10 16" width="10" height="16" fill="currentColor">
                    <circle cx="3" cy="3" r="1.2" />
                    <circle cx="7" cy="3" r="1.2" />
                    <circle cx="3" cy="8" r="1.2" />
                    <circle cx="7" cy="8" r="1.2" />
                    <circle cx="3" cy="13" r="1.2" />
                    <circle cx="7" cy="13" r="1.2" />
                  </svg>
                </span>
              </div>
            </TransitionGroup>
          </template>
          <template v-else>
            <button
              type="button"
              class="ia-sidebar__group-btn"
              :class="{
                'is-open': isGroupOpen(section),
                'has-active': groupActive(section.items),
              }"
              :aria-expanded="sidebarCollapsed ? flyoutGroupId === section.id : isGroupOpen(section)"
              :aria-haspopup="sidebarCollapsed ? 'menu' : undefined"
              :title="sidebarCollapsed ? groupLabel(section) : undefined"
              :data-nav-active="groupActive(section.items) && sidebarCollapsed ? 'true' : undefined"
              @click="onGroupClick(section, $event)"
              @mouseenter="onGroupMouseEnter(section, $event)"
              @mouseleave="onGroupMouseLeave()"
            >
              <span class="ia-sidebar__group-icon" aria-hidden="true">{{ groupIcon(section) }}</span>
              <span class="ia-sidebar__group-text">{{ groupLabel(section) }}</span>
              <span
                class="ia-sidebar__caret"
                :class="{ 'is-open': isGroupOpen(section) }"
                aria-hidden="true"
              >
                <svg viewBox="0 0 12 12" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                  <path d="M4.5 2.5 8 6 4.5 9.5" />
                </svg>
              </span>
            </button>
            <div
              class="ia-sidebar__collapse"
              :class="{ 'is-open': isGroupOpen(section) }"
              :data-open="isGroupOpen(section) ? 'true' : 'false'"
              @transitionend="onCollapseTransitionEnd"
            >
              <div
                class="ia-sidebar__collapse-inner"
                :inert="isGroupOpen(section) ? undefined : true"
              >
                <TransitionGroup tag="div" name="ia-sort" class="ia-sidebar__list ia-sidebar__list--sub">
                  <div
                    v-for="(entry, index) in orderedItems(section)"
                    :key="entryKey(entry)"
                    class="ia-sidebar__item ia-sidebar__item--child"
                    :class="{ 'is-dragging': isEntryDragging(section.id, entry) }"
                    :style="{ '--i': String(index) }"
                    :draggable="!sidebarCollapsed"
                    :data-nav-key="entryKey(entry)"
                    @dragstart="onItemDragStart(section, entry, $event)"
                    @dragover="onItemDragOver(section, entry, $event)"
                    @drop="onItemDrop(section, $event)"
                    @dragend="onItemDragEnd()"
                  >
                    <a
                      v-if="entry.resolved.external"
                      :href="entry.resolved.path"
                      class="ia-sidebar__link ia-sidebar__link--child"
                      :class="{ active: linkActive(entry) }"
                      :data-nav-active="linkActive(entry) ? 'true' : undefined"
                      :title="sidebarCollapsed ? itemLabel(entry) : undefined"
                    >
                      <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
                      <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
                      <span v-if="showAnomalyBadge(entry.item.path)" class="ia-sidebar__badge">{{ anomalyBadgeText() }}</span>
                    </a>
                    <router-link
                      v-else
                      :to="entry.resolved.path"
                      class="ia-sidebar__link ia-sidebar__link--child"
                      :class="{ active: linkActive(entry) }"
                      :data-nav-active="linkActive(entry) ? 'true' : undefined"
                      :title="sidebarCollapsed ? itemLabel(entry) : undefined"
                    >
                      <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
                      <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
                      <span v-if="showAnomalyBadge(entry.item.path)" class="ia-sidebar__badge">{{ anomalyBadgeText() }}</span>
                    </router-link>
                    <span
                      v-if="!sidebarCollapsed"
                      class="ia-sidebar__drag-handle"
                      :title="t('nav.reorderItem')"
                      aria-hidden="true"
                    >
                      <svg viewBox="0 0 10 16" width="10" height="16" fill="currentColor">
                        <circle cx="3" cy="3" r="1.2" />
                        <circle cx="7" cy="3" r="1.2" />
                        <circle cx="3" cy="8" r="1.2" />
                        <circle cx="7" cy="8" r="1.2" />
                        <circle cx="3" cy="13" r="1.2" />
                        <circle cx="7" cy="13" r="1.2" />
                      </svg>
                    </span>
                  </div>
                </TransitionGroup>
              </div>
            </div>
          </template>
        </div>
      </nav>
    </div>
    <div
      v-if="!sidebarCollapsed"
      class="ia-sidebar__resize"
      role="separator"
      aria-orientation="vertical"
      :aria-label="t('nav.resizeSidebar')"
      :title="t('nav.resizeSidebar')"
      :aria-valuenow="sidebarWidth"
      :aria-valuemin="SIDEBAR_MIN_WIDTH"
      :aria-valuemax="SIDEBAR_MAX_WIDTH"
      tabindex="0"
      data-testid="ia-sidebar-resize-handle"
      @pointerdown="onResizePointerDown"
      @dblclick="onResizeReset"
      @keydown="onResizeKeydown"
    />
  </aside>

  <Teleport to="body">
    <Transition name="ia-flyout" @after-enter="onFlyoutAfterEnter">
      <div
        v-if="sidebarCollapsed && flyoutSection"
        ref="flyoutEl"
        class="ia-sidebar__flyout"
        :style="flyoutStyle"
        role="menu"
        :aria-label="flyoutGroupLabel"
        data-testid="ia-preview-sidebar-flyout"
        @mouseenter="onFlyoutMouseEnter"
        @mouseleave="onFlyoutMouseLeave"
      >
        <div class="ia-sidebar__flyout-title">{{ flyoutGroupLabel }}</div>
        <div ref="flyoutListEl" class="ia-sidebar__flyout-list">
          <span
            class="ia-sidebar__flyout-indicator"
            :class="{ 'ia-sidebar__flyout-indicator--ready': flyoutIndicatorReady }"
            :style="flyoutIndicatorStyle ?? undefined"
            aria-hidden="true"
          />
          <template
            v-for="entry in flyoutItems"
            :key="entryKey(entry)"
          >
            <a
              v-if="entry.resolved.external"
              :href="entry.resolved.path"
              class="ia-sidebar__flyout-item"
              :class="{ active: linkActive(entry) }"
              role="menuitem"
              @click="closeFlyout()"
            >
              <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
              <span class="ia-sidebar__flyout-text">{{ itemLabel(entry) }}</span>
              <span v-if="showAnomalyBadge(entry.item.path)" class="ia-sidebar__badge">{{ anomalyBadgeText() }}</span>
            </a>
            <router-link
              v-else
              :to="entry.resolved.path"
              class="ia-sidebar__flyout-item"
              :class="{ active: linkActive(entry) }"
              role="menuitem"
              @click="closeFlyout()"
            >
              <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
              <span class="ia-sidebar__flyout-text">{{ itemLabel(entry) }}</span>
              <span v-if="showAnomalyBadge(entry.item.path)" class="ia-sidebar__badge">{{ anomalyBadgeText() }}</span>
            </router-link>
          </template>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.ia-sidebar {
  width: var(--ia-sidebar-w, 248px);
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  border-inline-end: 1px solid var(--kx-border, var(--border));
  background: var(--kx-sidebar, var(--sidebar));
  overflow: hidden;
  height: calc(100vh - var(--app-topbar-h, 64px));
  position: sticky;
  top: var(--app-topbar-h, 64px);
  align-self: flex-start;
  transition: width 0.24s var(--kx-motion-ease-out);
  box-sizing: border-box;
}
.ia-sidebar.is-resizing {
  transition: none;
  cursor: col-resize;
}
.ia-sidebar--collapsed {
  width: 56px;
  overflow: hidden;
}
.ia-sidebar__scroll {
  flex: 1;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  scrollbar-width: thin;
}
.ia-sidebar__nav {
  position: relative;
  padding: 12px 8px 24px;
  box-sizing: border-box;
}

/* 滑动式选中指示器 */
.ia-sidebar__indicator {
  position: absolute;
  top: 0;
  inset-inline-start: 8px;
  inset-inline-end: 8px;
  height: 40px;
  border-radius: 8px;
  background: var(--kx-primary-soft, var(--bg-subtle));
  pointer-events: none;
  z-index: 0;
  opacity: 0;
  will-change: transform;
  transition: none;
}
.ia-sidebar__indicator--ready {
  transition:
    transform 240ms var(--kx-motion-ease-out),
    opacity 160ms var(--kx-motion-ease-out);
}

.ia-sidebar__section {
  margin-bottom: 4px;
}
.ia-sidebar__section--primary {
  padding-bottom: 8px;
  margin-bottom: 8px;
  border-bottom: 1px solid var(--kx-border, var(--border));
}

.ia-sidebar__list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding: 0;
}
.ia-sidebar__list--sub {
  padding-top: 4px;
}

/* 菜单项包裹层：承载拖拽状态与拖拽把手 */
.ia-sidebar__item {
  position: relative;
  display: flex;
  align-items: center;
  min-height: 40px;
  border-radius: 8px;
  transition: opacity 160ms var(--kx-motion-ease-out);
}
.ia-sidebar__item.is-dragging {
  opacity: 0.42;
}
.ia-sidebar__item--child {
  opacity: 0;
  transform: translateY(-6px);
  transition:
    opacity 180ms var(--kx-motion-ease-out),
    transform 220ms var(--kx-motion-ease-out);
}
.ia-sidebar__collapse.is-open .ia-sidebar__item--child {
  opacity: 1;
  transform: translateY(0);
  transition-delay: calc(24ms + var(--i, 0) * 22ms);
}
.ia-sort-move {
  transition: transform 220ms var(--kx-motion-ease-out);
}

.ia-sidebar__group-btn {
  position: relative;
  z-index: 1;
  width: 100%;
  min-height: 40px;
  display: flex;
  align-items: center;
  gap: 8px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--kx-muted, var(--text-secondary));
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  padding: 8px;
  cursor: pointer;
  text-align: start;
  font-family: inherit;
  box-sizing: border-box;
  transition:
    background-color 150ms var(--kx-motion-ease-out),
    color 150ms var(--kx-motion-ease-out),
    gap 200ms var(--kx-motion-ease-out);
}
.ia-sidebar__group-btn:hover {
  background: var(--bg-hover);
  color: var(--kx-text, var(--text));
}
.ia-sidebar__group-btn.has-active,
.ia-sidebar__group-btn.has-active:hover {
  color: var(--kx-primary, var(--accent));
}
.ia-sidebar__group-icon,
.ia-sidebar__link-icon {
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  border-radius: 6px;
  background: var(--kx-surface-soft, var(--bg-hover));
  color: var(--kx-muted, var(--text-secondary));
  font-size: 11px;
  font-weight: 700;
  text-transform: uppercase;
  display: flex;
  align-items: center;
  justify-content: center;
  box-shadow: inset 0 0 0 1px var(--kx-border, var(--border));
  transition:
    background-color 160ms var(--kx-motion-ease-out),
    color 160ms var(--kx-motion-ease-out);
}
.ia-sidebar__group-icon {
  /* 展开态分组图标保持轻量；折叠态才显现为图标瓦片 */
  background: transparent;
  box-shadow: none;
}
.ia-sidebar__group-btn.has-active .ia-sidebar__group-icon {
  background: transparent;
  color: var(--kx-primary, var(--accent));
  box-shadow: none;
}
.ia-sidebar--collapsed .ia-sidebar__group-icon {
  background: var(--kx-surface-soft, var(--bg-hover));
  color: var(--kx-text, var(--text));
  box-shadow: inset 0 0 0 1px var(--kx-border, var(--border));
}
.ia-sidebar--collapsed .ia-sidebar__group-btn.has-active .ia-sidebar__group-icon {
  background: var(--kx-surface, var(--card));
  color: var(--kx-primary, var(--accent));
  box-shadow: inset 0 0 0 1px var(--kx-primary-soft, var(--bg-subtle));
}
.ia-sidebar__group-text,
.ia-sidebar__link-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  flex: 1 1 auto;
  max-width: 360px;
  opacity: 1;
  transform: translateX(0);
  transition:
    opacity 160ms var(--kx-motion-ease-out) 70ms,
    transform 200ms var(--kx-motion-ease-out) 70ms,
    max-width 220ms var(--kx-motion-ease-out);
}
.ia-sidebar__caret {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  max-width: 16px;
  opacity: 0.7;
  transform: rotate(0deg);
  transition:
    max-width 220ms var(--kx-motion-ease-out),
    opacity 160ms var(--kx-motion-ease-out),
    transform 220ms var(--kx-motion-ease-out);
}
.ia-sidebar__caret.is-open {
  transform: rotate(90deg);
}

.ia-sidebar__collapse {
  display: grid;
  grid-template-rows: 0fr;
  opacity: 0;
  transition:
    grid-template-rows 260ms var(--kx-motion-ease-out),
    opacity 180ms var(--kx-motion-ease-out);
}
.ia-sidebar__collapse.is-open {
  grid-template-rows: 1fr;
  opacity: 1;
}
.ia-sidebar__collapse-inner {
  overflow: hidden;
  min-height: 0;
}

.ia-sidebar__link {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 8px;
  width: 100%;
  min-height: 40px;
  padding: 8px 24px 8px 8px;
  border-radius: 8px;
  color: var(--kx-text, var(--text));
  text-decoration: none;
  font-size: 13px;
  line-height: 20px;
  box-sizing: border-box;
  transition:
    background-color 150ms var(--kx-motion-ease-out),
    color 150ms var(--kx-motion-ease-out),
    gap 200ms var(--kx-motion-ease-out);
}
.ia-sidebar__link:hover {
  background: var(--bg-hover);
}
.ia-sidebar__link.active {
  background: transparent;
  color: var(--kx-primary, var(--accent));
  font-weight: 600;
}
.ia-sidebar__link.active:hover {
  background: transparent;
}
.ia-sidebar__link-icon {
  width: 24px;
  height: 24px;
}
.ia-sidebar__link.active .ia-sidebar__link-icon {
  background: var(--kx-surface, var(--card));
  color: var(--kx-primary, var(--accent));
  box-shadow: inset 0 0 0 1px var(--kx-primary-soft, var(--bg-subtle));
}
.ia-sidebar__link--child {
  font-size: 13px;
}

.ia-sidebar__badge {
  min-width: 18px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--kx-warning-soft, var(--bg-subtle));
  color: var(--kx-warning, var(--accent));
  font-size: 11px;
  font-weight: 700;
  text-align: center;
  flex-shrink: 0;
}

/* 拖拽把手：仅悬停时显现，不占菜单文本空间 */
.ia-sidebar__drag-handle {
  position: absolute;
  inset-inline-end: 4px;
  top: 50%;
  transform: translateY(-50%);
  width: 16px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 4px;
  color: var(--kx-muted, var(--text-secondary));
  opacity: 0;
  pointer-events: none;
  z-index: 2;
  cursor: grab;
  transition:
    opacity 140ms var(--kx-motion-ease-out),
    background-color 140ms var(--kx-motion-ease-out);
}
.ia-sidebar__item:hover .ia-sidebar__drag-handle,
.ia-sidebar__item:focus-within .ia-sidebar__drag-handle {
  opacity: 0.9;
  pointer-events: auto;
}
.ia-sidebar__drag-handle:hover {
  background: var(--kx-surface, var(--card));
}
.ia-sidebar__item.is-dragging .ia-sidebar__drag-handle {
  cursor: grabbing;
}

/* 折叠态：文字自然退场、图标保持原位居中、箭头淡出 */
.ia-sidebar--collapsed .ia-sidebar__group-text,
.ia-sidebar--collapsed .ia-sidebar__link-text {
  max-width: 0;
  opacity: 0;
  transform: translateX(-6px);
  transition-delay: 0ms;
}
:global([dir='rtl']) .ia-sidebar--collapsed .ia-sidebar__group-text,
:global([dir='rtl']) .ia-sidebar--collapsed .ia-sidebar__link-text {
  transform: translateX(6px);
}
.ia-sidebar--collapsed .ia-sidebar__group-btn,
.ia-sidebar--collapsed .ia-sidebar__link {
  gap: 0;
  padding-inline: 8px;
  justify-content: flex-start;
}
.ia-sidebar--collapsed .ia-sidebar__caret {
  max-width: 0;
  opacity: 0;
  transform: rotate(0deg);
}
.ia-sidebar--collapsed .ia-sidebar__collapse {
  display: none;
}
.ia-sidebar--collapsed .ia-sidebar__link--child {
  display: none;
}
.ia-sidebar--collapsed .ia-sidebar__badge {
  opacity: 0;
  width: 0;
  min-width: 0;
  padding: 0;
}

/* 边缘拖动手柄 */
.ia-sidebar__resize {
  position: absolute;
  top: 0;
  bottom: 0;
  inset-inline-end: 0;
  width: 8px;
  cursor: col-resize;
  z-index: 5;
  touch-action: none;
}
.ia-sidebar__resize::after {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  inset-inline-end: 0;
  width: 2px;
  background: var(--kx-primary, var(--accent));
  opacity: 0;
  transition: opacity 150ms var(--kx-motion-ease-out);
}
.ia-sidebar__resize:hover::after,
.ia-sidebar__resize:focus-visible::after,
.ia-sidebar.is-resizing .ia-sidebar__resize::after {
  opacity: 0.65;
}
.ia-sidebar__resize:focus-visible {
  outline: none;
}

/* 折叠态悬浮二级菜单 */
.ia-sidebar__flyout {
  min-width: 220px;
  max-width: 320px;
  max-height: min(70vh, 480px);
  overflow-x: hidden;
  overflow-y: auto;
  padding: 8px;
  background: var(--kx-surface, var(--card));
  border: 1px solid var(--kx-border, var(--border));
  border-radius: 12px;
  box-shadow: var(--kx-shadow-md);
  display: flex;
  flex-direction: column;
  gap: 4px;
  box-sizing: border-box;
}
.ia-sidebar__flyout-title {
  padding: 4px 8px 8px;
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  color: var(--kx-muted, var(--text-secondary));
}
.ia-sidebar__flyout-list {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ia-sidebar__flyout-indicator {
  position: absolute;
  top: 0;
  inset-inline: 0;
  height: 40px;
  border-radius: 8px;
  background: var(--kx-primary-soft, var(--bg-subtle));
  pointer-events: none;
  z-index: 0;
  opacity: 0;
  transition: none;
}
.ia-sidebar__flyout-indicator--ready {
  transition:
    transform 220ms var(--kx-motion-ease-out),
    opacity 160ms var(--kx-motion-ease-out);
}
.ia-sidebar__flyout-item {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 40px;
  padding: 8px;
  border-radius: 8px;
  color: var(--kx-text, var(--text));
  font-size: 13px;
  text-decoration: none;
  white-space: nowrap;
  box-sizing: border-box;
  transition:
    background-color 150ms var(--kx-motion-ease-out),
    color 150ms var(--kx-motion-ease-out);
}
.ia-sidebar__flyout-item:hover {
  background: var(--bg-hover);
}
.ia-sidebar__flyout-item.active {
  background: transparent;
  color: var(--kx-primary, var(--accent));
  font-weight: 600;
}
.ia-sidebar__flyout-item.active:hover {
  background: transparent;
}
.ia-sidebar__flyout-item.active .ia-sidebar__link-icon {
  background: var(--kx-surface, var(--card));
  color: var(--kx-primary, var(--accent));
  box-shadow: inset 0 0 0 1px var(--kx-primary-soft, var(--bg-subtle));
}
.ia-sidebar__flyout-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}

/* 浮层入场/退场过渡 */
.ia-flyout-enter-active,
.ia-flyout-leave-active {
  transition:
    opacity 160ms var(--kx-motion-ease-out),
    transform 160ms var(--kx-motion-ease-out);
}
.ia-flyout-enter-from,
.ia-flyout-leave-to {
  opacity: 0;
  transform: translateX(-4px);
}

/*
  ★ 2026-12-07 L417 轮订正：原写 1023px（白名单外）⇒ 收敛到白名单值 1024。
  ★ 依据＝仓内 CSS 断点惯例：`config/breakpoints.ts` 的 desktop 档＝1024，
  ★ 全仓 36 处 `max-width: 1024px`（含本壳同族 `components/ui/FilterBar.vue:277`
  ★ 与 `components/shell/AppTopbar.vue` 体系）★，白名单值 480/640/768/1024/1440。
  ★ ★ 1px 边界语义：1023 → 1024 后，恰好 1024px 视口由「显示侧栏」变为「隐藏侧栏」★
  ★ ⇒ ★ 这不是纯读数订正、★ 是行为微调（1px 断点差）★。
  ★ 选它而非 767.98 分数写法：分数边界是 window-class 层（compact 上界）的专用形态，
  ★ `styles/hyper.css` 那两处有专门的门豁免（见 gates.spec.ts:78）★；本处是
  ★ 「desktop 档以下不显示侧栏」⇒ 与 desktop=1024 档位对齐最贴切。
*/
@media (max-width: 1024px) {
  .ia-sidebar {
    display: none;
  }
}

/* 空间移动的 reduced-motion 路径：保留透明度/颜色反馈，去掉位移与旋转。 */
@media (prefers-reduced-motion: reduce) {
  .ia-sidebar__indicator--ready,
  .ia-sidebar__flyout-indicator--ready,
  .ia-sidebar__link-text,
  .ia-sidebar__group-text,
  .ia-sidebar__caret,
  .ia-sidebar__item--child {
    transition-property: opacity;
  }
  .ia-sidebar__link,
  .ia-sidebar__group-btn {
    transition-property: background-color, color;
  }
  .ia-sort-move {
    transition: none;
  }
  .ia-flyout-enter-active,
  .ia-flyout-leave-active {
    transition-property: opacity;
  }
  .ia-flyout-enter-from,
  .ia-flyout-leave-to {
    transform: none;
  }
  .ia-sidebar__drag-handle {
    transform: translateY(-50%);
  }
  .ia-sidebar {
    transition: none;
  }
}
</style>
