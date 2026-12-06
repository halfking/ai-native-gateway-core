/**
 * appNav.next.ts — 目标信息架构（IA preview）导航真源。
 *
 * ★ 与 appNav.ts 的 NAV_PRIMARY_ITEMS / NAV_GROUPS **并列**，默认渲染绝不读本文件。
 * ★ 条目对象从默认真源按 path **复制**（保留角色/门控/icon/external 等标记）；
 *   只改分组 id 与组 labelKey。path 一律不变。
 * ★ 对照：docs/product-ia/06-target-ia-for-gateway.md
 * ★ opsplatform 组 id 必须保留：useAppNav.mergeRemoteOps 靠它替换远端运维菜单。
 */
import {
  NAV_GROUPS,
  NAV_PRIMARY_ITEMS,
  type NavGroup,
  type NavItem,
} from './appNav'

function allDefaultItems(): NavItem[] {
  const out: NavItem[] = []
  for (const item of NAV_PRIMARY_ITEMS) out.push(item)
  for (const g of NAV_GROUPS) {
    for (const item of g.items) out.push(item)
  }
  return out
}

/** 按 path 取默认树中的**首次**出现（复制浅层字段，避免与默认树共享可变引用）。 */
/** Pack C：预览树去掉 emoji 主图标；默认树 icon 字段不动。 */
function stripPreviewIcon(it: NavItem): NavItem {
  const copy = { ...it }
  if ('icon' in copy) copy.icon = ''
  return copy
}

function item(path: string): NavItem {
  for (const it of allDefaultItems()) {
    if (it.path === path) return stripPreviewIcon(it)
  }
  throw new Error(`appNav.next: path not found in default nav: ${path}`)
}

function items(...paths: string[]): NavItem[] {
  return paths.map(item)
}

/** 预览态顶栏直链：仍是总览三件套（与默认 primary 同 path）。 */
export const NAV_PRIMARY_ITEMS_NEXT: NavItem[] = items('/dashboard', '/live', '/live2')

/**
 * 预览态分组。组 id 为任务面 id；labelKey 走 nav.group.*（八语种需补齐）。
 */
export const NAV_GROUPS_NEXT: NavGroup[] = [
  {
    id: 'overview',
    labelKey: 'nav.group.overview',
    items: items(
      '/request-logs',
      '/admin/error-playbook',
      '/format-anomalies',
      '/my/sessions',
      '/admin/session-analytics/users/overview',
      '/admin/session-analytics/user-ranking',
      '/admin/session-analytics/agent-ranking',
      '/admin/session-analytics/model-ranking',
    ),
  },
  {
    id: 'access',
    labelKey: 'nav.group.access',
    items: items(
      '/keys',
      '/key-applications',
      '/examples',
      '/examples#auto-config',
      '/chat',
    ),
  },
  {
    id: 'models-providers',
    labelKey: 'nav.group.modelsProviders',
    items: items(
      '/models',
      '/tenant/models',
      '/providers',
      '/api/auth/app-entry?app=freellmapi',
    ),
  },
  {
    id: 'usage-billing',
    labelKey: 'nav.group.usageBilling',
    items: items(
      '/tenant/usage',
      '/tenant/bills',
      '/tenant/account',
      '/tenant/pricing',
      '/my/usage',
      '/admin/usage-trends',
      '/admin/reconciliation',
    ),
  },
  {
    id: 'identity',
    labelKey: 'nav.group.identity',
    items: items('/tenants', '/orgs', '/users', '/audit-logs'),
  },
  {
    id: 'reliability',
    labelKey: 'nav.group.reliability',
    items: items(
      '/routing-v2',
      '/routing-v2/credentials',
      '/routing-v2/auto-ops',
      '/dispatch/waterfall',
      '/admin/turns',
      '/admin/request-registry',
      '/admin/connection-registry',
    ),
  },
  {
    id: 'security',
    labelKey: 'nav.group.security',
    items: items(
      '/admin/prompt-injection',
      '/admin/pi-analysis',
      '/admin/sanitize-rules',
      '/model-integrity',
      '/model-credibility',
    ),
  },
  {
    id: 'commerce',
    labelKey: 'nav.group.commerce',
    items: items(
      '/admin/board-operational',
      '/pricing',
      '/model-pricing',
      '/operations/sales',
      '/operations/marketing',
      '/operations/market-prices',
      '/admin/billing/window-quota',
    ),
  },
  {
    id: 'system',
    labelKey: 'nav.group.system',
    items: items(
      '/admin/system-config',
      '/admin/self-update',
      // 升级灰度：菜单在系统设置；页面暂仍 /maintain/ops/autoupdate
      '/maintain/ops/autoupdate',
      '/admin/proxy',
      '/admin/data-lifecycle',
      '/admin/modules',
      '/admin/compression',
      '/admin/modules?module=wechat_bot',
      '/admin/agents',
      '/customer/update-activate',
      '/customer/offline-activation',
      '/maintain/tenant/telemetry',
    ),
  },
  // id 必须仍是 opsplatform —— mergeRemoteOps 依赖（中心项；无 autoupdate）
  {
    id: 'opsplatform',
    labelKey: 'nav.group.opsplatform',
    items: items(
      '/maintain/ops/overview',
      '/maintain/ops/center',
      '/maintain/ops/releases',
      '/maintain/ops/downloads',
      '/maintain/ops/licenses',
      '/maintain/ops/faults',
      '/maintain/ops/upgrade-tasks',
      '/maintain/ops/telemetry-sampling',
      '/maintain/ops/subscriptions',
      '/maintain/ops/settings',
    ),
  },
  {
    id: 'extensions',
    labelKey: 'nav.group.extensions',
    items: items('/ops/vibecoding'),
  },
  {
    id: 'help',
    labelKey: 'nav.group.help',
    items: items(
      '/help',
      '/maintain/donate',
    ),
  },
]

/** 预览树条目总数（含 primary）；须与默认专家面 items 口径一致。 */
export function countNextNavItems(): number {
  return (
    NAV_PRIMARY_ITEMS_NEXT.length +
    NAV_GROUPS_NEXT.reduce((n, g) => n + g.items.length, 0)
  )
}

/** 预览树全部 path（含重复 path 的多次出现）。 */
export function listNextNavPaths(): string[] {
  const out: string[] = []
  for (const i of NAV_PRIMARY_ITEMS_NEXT) out.push(i.path)
  for (const g of NAV_GROUPS_NEXT) for (const i of g.items) out.push(i.path)
  return out
}

/** 默认树全部 path（含重复）。 */
export function listDefaultNavPaths(): string[] {
  const out: string[] = []
  for (const i of NAV_PRIMARY_ITEMS) out.push(i.path)
  for (const g of NAV_GROUPS) for (const i of g.items) out.push(i.path)
  return out
}
