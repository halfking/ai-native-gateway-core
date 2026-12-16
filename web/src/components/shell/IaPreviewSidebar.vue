<script setup lang="ts">
/**
 * IaPreviewSidebar — ?ia=next 桌面左侧任务面导航。
 * 数据与 AppTopbar / AppNavDrawer 同源（useAppNav）。
 * 仅在预览 IA + 非移动布局下由 App.vue 挂载；旧 IA 不渲染。
 * 2026-12-08: 支持折叠/展开状态（useSidebarCollapse）。
 * 2026-12-09: 折叠态点击分组按钮弹出浮层子菜单，保证收起后仍可完整操作。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppNav } from '../../composables/useAppNav'
import { useRequestAnomalyBadge } from '../../composables/useRequestAnomalyBadge'
import { useSidebarCollapse } from '../../composables/useSidebarCollapse'
import { isNavItemActive } from '../../config/appNav'
import { navActivePath } from '../../config/maintainHost'

const { t } = useI18n()
const { route, navGroups, navPrimaryResolved, navLabel } = useAppNav()
const { totalUnresolved } = useRequestAnomalyBadge()
const { sidebarCollapsed } = useSidebarCollapse()
const requestAnomalyCount = totalUnresolved

type ResolvedItem = {
  item: { path: string; label?: string; icon?: string; exact?: boolean; labelKey?: string }
  resolved: { path: string; external?: boolean; activateAction?: boolean }
}

const expanded = ref<Set<string>>(new Set())
const flyoutGroupId = ref<string | null>(null)
const flyoutStyle = ref<Record<string, string>>({})
const flyoutTrigger = ref<HTMLElement | null>(null)
const flyoutEl = ref<HTMLElement | null>(null)

const sections = computed(() => [
  {
    id: '__primary',
    flat: true as const,
    items: navPrimaryResolved.value as unknown as ResolvedItem[],
  },
  ...navGroups.value.map((g) => ({
    id: g.id,
    flat: false as const,
    label: g.label,
    labelKey: g.labelKey,
    items: g.items as unknown as ResolvedItem[],
  })),
])

const flyoutSection = computed(() => {
  const id = flyoutGroupId.value
  if (!id) return null
  const section = sections.value.find((s) => !s.flat && s.id === id)
  if (!section || section.flat) return null
  return section
})

const flyoutGroupLabel = computed(() => {
  const section = flyoutSection.value
  if (!section) return ''
  return navLabel(section.labelKey, section.label)
})

function groupActive(items: ResolvedItem[]): boolean {
  const cur = navActivePath(route.path)
  return items.some(({ item }) => isNavItemActive(item.path, cur, item.exact))
}

function ensureActiveGroupsExpanded() {
  const next = new Set(expanded.value)
  for (const s of sections.value) {
    if (!s.flat && s.items.length > 0 && groupActive(s.items)) next.add(s.id)
  }
  expanded.value = next
}

function toggleGroup(id: string) {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}

function closeFlyout() {
  flyoutGroupId.value = null
  flyoutTrigger.value = null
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

function openFlyout(id: string, trigger: EventTarget | null) {
  if (trigger instanceof HTMLElement) flyoutTrigger.value = trigger
  flyoutGroupId.value = id
  nextTick(() => syncFlyoutPosition())
}

function onGroupClick(section: { id: string }, event: MouseEvent) {
  if (sidebarCollapsed.value) {
    if (flyoutGroupId.value === section.id) {
      closeFlyout()
      return
    }
    openFlyout(section.id, event.currentTarget)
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

function handleViewportChange() {
  if (flyoutGroupId.value) closeFlyout()
}

watch(
  () => route.path,
  () => {
    closeFlyout()
    ensureActiveGroupsExpanded()
  },
  { immediate: true },
)

watch(sidebarCollapsed, (collapsed) => {
  if (!collapsed) closeFlyout()
})

onMounted(() => {
  document.addEventListener('click', handleOutsideClick)
  document.addEventListener('keydown', handleKeydown)
  window.addEventListener('resize', handleViewportChange)
  window.addEventListener('scroll', handleViewportChange, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('click', handleOutsideClick)
  document.removeEventListener('keydown', handleKeydown)
  window.removeEventListener('resize', handleViewportChange)
  window.removeEventListener('scroll', handleViewportChange, true)
})

function itemLabel(entry: ResolvedItem): string {
  return navLabel(
    entry.resolved.activateAction ? undefined : entry.item.labelKey,
    entry.resolved.activateAction ? t('nav.item.activateAction') : entry.item.label,
  )
}

function showAnomalyBadge(path: string): boolean {
  return path === '/format-anomalies' && requestAnomalyCount.value > 0
}

/** 活性：对照真源 path（/maintain/...），兼容宿主路由 /maintain-host/... */
function linkActive(entry: ResolvedItem): boolean {
  const cur = navActivePath(route.path)
  // resolved.path 在新 IA 下可能是 /maintain-host/...；item.path 仍是真源
  return (
    isNavItemActive(entry.item.path, cur, entry.item.exact) ||
    isNavItemActive(entry.resolved.path, route.path, entry.item.exact)
  )
}

/** 获取菜单项的图标（使用首字母作为fallback） */
function itemIcon(entry: ResolvedItem): string {
  if (entry.item.icon) return entry.item.icon
  const label = itemLabel(entry)
  return label.charAt(0).toUpperCase()
}
</script>

<template>
  <aside 
    class="ia-sidebar" 
    :class="{ 'ia-sidebar--collapsed': sidebarCollapsed }"
    :aria-label="t('nav.mainAria')" 
    data-testid="ia-preview-sidebar"
  >
    <nav class="ia-sidebar__nav">
      <div v-for="section in sections" :key="section.id" class="ia-sidebar__section">
        <template v-if="section.flat">
          <template v-for="entry in section.items" :key="entry.item.path">
            <a
              v-if="entry.resolved.external"
              :href="entry.resolved.path"
              class="ia-sidebar__link"
              :class="{ active: linkActive(entry) }"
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
              :title="sidebarCollapsed ? itemLabel(entry) : undefined"
            >
              <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
              <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
            </router-link>
          </template>
        </template>
        <template v-else>
          <button
            type="button"
            class="ia-sidebar__group-btn"
            :class="{ 'is-open': expanded.has(section.id), 'has-active': groupActive(section.items) }"
            :aria-expanded="sidebarCollapsed ? flyoutGroupId === section.id : expanded.has(section.id)"
            :aria-haspopup="sidebarCollapsed ? 'menu' : undefined"
            :title="sidebarCollapsed ? (section.labelKey ? t(section.labelKey) : section.label) : undefined"
            @click="onGroupClick(section, $event)"
          >
            <span class="ia-sidebar__group-icon" aria-hidden="true">{{ navLabel(section.labelKey, section.label).charAt(0) }}</span>
            <span class="ia-sidebar__group-text">{{ section.labelKey ? t(section.labelKey) : section.label }}</span>
            <span class="ia-sidebar__caret" aria-hidden="true">{{ expanded.has(section.id) ? '▾' : '▸' }}</span>
          </button>
          <div v-show="expanded.has(section.id)" class="ia-sidebar__group-body">
            <template v-for="entry in section.items" :key="entry.item.path + (entry.item.labelKey || '')">
              <a
                v-if="entry.resolved.external"
                :href="entry.resolved.path"
                class="ia-sidebar__link ia-sidebar__link--child"
                :class="{ active: linkActive(entry) }"
                :title="sidebarCollapsed ? itemLabel(entry) : undefined"
              >
                <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
                <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
                <span
                  v-if="showAnomalyBadge(entry.item.path)"
                  class="ia-sidebar__badge"
                >{{ requestAnomalyCount }}</span>
              </a>
              <router-link
                v-else
                :to="entry.resolved.path"
                class="ia-sidebar__link ia-sidebar__link--child"
                :class="{ active: linkActive(entry) }"
                :title="sidebarCollapsed ? itemLabel(entry) : undefined"
              >
                <span class="ia-sidebar__link-icon" aria-hidden="true">{{ itemIcon(entry) }}</span>
                <span class="ia-sidebar__link-text">{{ itemLabel(entry) }}</span>
                <span
                  v-if="showAnomalyBadge(entry.item.path)"
                  class="ia-sidebar__badge"
                >{{ requestAnomalyCount }}</span>
              </router-link>
            </template>
          </div>
        </template>
      </div>
    </nav>
  </aside>

  <Teleport to="body">
    <div
      v-if="sidebarCollapsed && flyoutSection"
      ref="flyoutEl"
      class="ia-sidebar__flyout"
      :style="flyoutStyle"
      role="menu"
      :aria-label="flyoutGroupLabel"
      data-testid="ia-preview-sidebar-flyout"
    >
      <div class="ia-sidebar__flyout-title">{{ flyoutGroupLabel }}</div>
      <template
        v-for="entry in flyoutSection.items"
        :key="entry.item.path + (entry.item.labelKey || '')"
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
          <span
            v-if="showAnomalyBadge(entry.item.path)"
            class="ia-sidebar__badge"
          >{{ requestAnomalyCount }}</span>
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
          <span
            v-if="showAnomalyBadge(entry.item.path)"
            class="ia-sidebar__badge"
          >{{ requestAnomalyCount }}</span>
        </router-link>
      </template>
    </div>
  </Teleport>
</template>

<style scoped>
.ia-sidebar {
  width: 248px;
  flex-shrink: 0;
  border-inline-end: 1px solid var(--kx-border, var(--border, #e4e7ec));
  background: var(--kx-sidebar, var(--kx-surface, #fff));
  overflow: auto;
  height: calc(100vh - var(--app-topbar-h, 64px));
  position: sticky;
  top: var(--app-topbar-h, 64px);
  align-self: flex-start;
  transition: width 0.2s var(--kx-motion-ease-out);
}
.ia-sidebar--collapsed {
  width: 56px;
  overflow: hidden;
}
.ia-sidebar__nav {
  padding: 10px 8px 24px;
}
.ia-sidebar__section {
  margin-bottom: 6px;
}
.ia-sidebar__group-btn {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  border: 0;
  background: transparent;
  color: var(--kx-muted, #667085);
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  padding: 8px 10px 4px;
  cursor: pointer;
  text-align: start;
}
.ia-sidebar__group-btn.has-active {
  color: var(--kx-primary, #1e4fd6);
}
.ia-sidebar__group-icon {
  display: none;
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  border-radius: 4px;
  background: var(--kx-surface-soft, #f5f7fa);
  color: var(--kx-text, #1b1f24);
  font-size: 12px;
  font-weight: 600;
  text-transform: uppercase;
  align-items: center;
  justify-content: center;
}
.ia-sidebar--collapsed .ia-sidebar__group-icon {
  display: flex;
}
.ia-sidebar__group-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
}
.ia-sidebar--collapsed .ia-sidebar__group-text {
  opacity: 0;
  width: 0;
}
.ia-sidebar__caret {
  font-size: 10px;
  opacity: 0.7;
  flex-shrink: 0;
}
.ia-sidebar--collapsed .ia-sidebar__caret {
  opacity: 0;
  width: 0;
}
.ia-sidebar__link {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 7px;
  color: var(--kx-text, #1b1f24);
  text-decoration: none;
  font-size: 13px;
}
.ia-sidebar__link:hover {
  background: var(--kx-surface-soft, #f5f7fa);
}
.ia-sidebar__link.active {
  background: var(--kx-primary-soft, #e8f0ff);
  color: var(--kx-primary, #1e4fd6);
  font-weight: 600;
}
.ia-sidebar__link-icon {
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  border-radius: 4px;
  background: var(--kx-surface-soft, #f5f7fa);
  color: var(--kx-muted, #667085);
  font-size: 11px;
  font-weight: 600;
  text-transform: uppercase;
  display: flex;
  align-items: center;
  justify-content: center;
}
.ia-sidebar__link.active .ia-sidebar__link-icon {
  background: var(--kx-primary-softer, #f0f5ff);
  color: var(--kx-primary, #1e4fd6);
}
.ia-sidebar__link-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}
.ia-sidebar--collapsed .ia-sidebar__link-text {
  opacity: 0;
  width: 0;
}
.ia-sidebar--collapsed .ia-sidebar__link {
  padding: 8px 12px;
  justify-content: center;
}
.ia-sidebar__link--child {
  padding-inline-start: 16px;
  font-size: 13px;
}
.ia-sidebar--collapsed .ia-sidebar__link--child {
  padding-inline-start: 12px;
}
.ia-sidebar__badge {
  min-width: 18px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--kx-warning-soft, #fffaeb);
  color: var(--kx-warning, #b54708);
  font-size: 11px;
  font-weight: 700;
  text-align: center;
  flex-shrink: 0;
}
.ia-sidebar--collapsed .ia-sidebar__badge {
  opacity: 0;
  width: 0;
  min-width: 0;
  padding: 0;
}
.ia-sidebar--collapsed .ia-sidebar__group-body {
  display: none;
}
.ia-sidebar__flyout {
  min-width: 220px;
  max-width: 320px;
  max-height: min(70vh, 480px);
  overflow-x: hidden;
  overflow-y: auto;
  padding: 6px;
  background: var(--kx-surface, var(--card));
  border: 1px solid var(--kx-border, var(--border));
  border-radius: 12px;
  box-shadow: var(--kx-shadow-md);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.ia-sidebar__flyout-title {
  padding: 6px 10px 4px;
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  color: var(--kx-muted, var(--muted));
}
.ia-sidebar__flyout-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 7px;
  color: var(--kx-text, var(--text));
  font-size: 13px;
  text-decoration: none;
  white-space: nowrap;
}
.ia-sidebar__flyout-item:hover {
  background: var(--kx-surface-soft, var(--bg-hover));
}
.ia-sidebar__flyout-item.active {
  background: var(--kx-primary-soft, var(--bg-subtle));
  color: var(--kx-primary, var(--accent));
  font-weight: 600;
}
.ia-sidebar__flyout-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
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
</style>
