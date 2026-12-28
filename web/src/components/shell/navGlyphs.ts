/**
 * navGlyphs — 新 IA 菜单的线性图标映射。
 *
 * 背景：appNav.next.ts（Pack C）把预览树的 emoji 主图标剥成空串，侧栏、移动抽屉
 * 和底栏在 icon 为空时回退成文案首字（「摘要字」）。这里按分组 id / 路径给出
 * @element-plus/icons-vue 线性图标，替代首字回退。旧 IA 条目自带 emoji，不受影响。
 */
import type { Component } from 'vue'
import {
  Aim,
  Avatar,
  Box,
  Briefcase,
  ChatDotRound,
  ChatLineRound,
  Coin,
  CollectionTag,
  Compass,
  Connection,
  Cpu,
  CreditCard,
  DataAnalysis,
  DataBoard,
  DataLine,
  Discount,
  Document,
  Download,
  Files,
  Grid,
  Guide,
  Help,
  Histogram,
  House,
  Key,
  Link,
  List,
  Lock,
  MagicStick,
  MapLocation,
  Memo,
  Menu,
  MessageBox,
  Monitor,
  Notebook,
  Odometer,
  OfficeBuilding,
  PieChart,
  Present,
  PriceTag,
  Promotion,
  Reading,
  Refresh,
  RefreshRight,
  School,
  Search,
  Setting,
  SetUp,
  Share,
  Suitcase,
  Tickets,
  Tools,
  TrendCharts,
  Upload,
  User,
  Wallet,
  Warning,
} from '@element-plus/icons-vue'

export const NAV_GROUP_GLYPHS: Record<string, Component> = {
  // 新 IA 任务面分组
  overview: Odometer,
  access: Connection,
  'models-providers': Cpu,
  'usage-billing': Wallet,
  identity: OfficeBuilding,
  reliability: Share,
  security: Lock,
  commerce: Briefcase,
  system: Setting,
  opsplatform: Monitor,
  extensions: Grid,
  help: Help,
  // 旧 IA 分组（移动抽屉在旧 IA 下分组标题不带图标，这里仅作兜底）
  operations: DataBoard,
  tenantPortal: House,
  'models-routing': Cpu,
  'tenant-users': Key,
  'requests-sessions': Files,
  'data-ops': Setting,
  guide: Guide,
  chat: ChatDotRound,
  plugins: Grid,
}

export const NAV_ITEM_GLYPHS: Record<string, Component> = {
  '/dashboard': Odometer,
  '/live': Monitor,
  '/live2': Histogram,
  '/request-logs': Document,
  '/admin/error-playbook': Notebook,
  '/format-anomalies': Warning,
  '/my/sessions': Files,
  '/admin/session-analytics/users/overview': DataAnalysis,
  '/admin/session-analytics/user-ranking': User,
  '/admin/session-analytics/agent-ranking': Avatar,
  '/admin/session-analytics/model-ranking': PieChart,
  '/keys': Key,
  '/key-applications': MessageBox,
  '/examples': Document,
  '/examples#auto-config': SetUp,
  '/chat': ChatDotRound,
  '/models': CollectionTag,
  '/tenant/models': Cpu,
  '/providers': Connection,
  '/free-models': Present,
  '/tenant/usage': TrendCharts,
  '/tenant/bills': Tickets,
  '/tenant/account': Wallet,
  '/tenant/pricing': CreditCard,
  '/my/usage': DataLine,
  '/admin/usage-trends': TrendCharts,
  '/admin/reconciliation': Tickets,
  '/tenants': OfficeBuilding,
  '/orgs': School,
  '/users': User,
  '/audit-logs': Memo,
  '/routing-v2': MapLocation,
  '/routing-v2/credentials': Aim,
  '/routing-v2/auto-ops': Refresh,
  '/dispatch/waterfall': Histogram,
  '/admin/turns': RefreshRight,
  '/admin/request-registry': Tickets,
  '/admin/connection-registry': Link,
  '/admin/prompt-injection': Lock,
  '/admin/pi-analysis': Search,
  '/admin/sanitize-rules': Lock,
  '/model-integrity': Aim,
  '/model-credibility': Search,
  '/admin/board-operational': Compass,
  '/pricing': Discount,
  '/model-pricing': Coin,
  '/operations/sales': Suitcase,
  '/operations/marketing': Promotion,
  '/operations/market-prices': PriceTag,
  '/admin/billing/window-quota': DataBoard,
  '/admin/system-config': Setting,
  '/admin/proxy': Connection,
  '/admin/data-lifecycle': Box,
  '/admin/modules': Grid,
  '/admin/compression': Box,
  '/admin/modules?module=wechat_bot': ChatLineRound,
  '/admin/agents': Cpu,
  '/admin/mcp': Tools,
  '/customer/update-activate': Refresh,
  '/customer/offline-activation': Key,
  '/maintain/tenant/telemetry': DataLine,
  '/maintain/ops/overview': Compass,
  '/maintain/ops/center': Monitor,
  '/maintain/ops/releases': Upload,
  '/maintain/ops/downloads': Download,
  '/maintain/ops/licenses': Key,
  '/maintain/ops/faults': Warning,
  '/maintain/ops/upgrade-tasks': List,
  '/maintain/ops/telemetry-sampling': DataLine,
  '/maintain/ops/subscriptions': CreditCard,
  '/maintain/ops/settings': Setting,
  '/ops/vibecoding': MagicStick,
  '/help': Reading,
  '/maintain/donate': Present,
}

export const NAV_FALLBACK_GLYPH: Component = Menu

/** 宿主路由 /maintain-host/... 映回真源 /maintain/...，便于命中映射。 */
export function normalizeGlyphPath(path: string): string {
  if (path.startsWith('/maintain-host/')) return '/maintain/' + path.slice('/maintain-host/'.length)
  return path
}

export function navGroupGlyph(groupId: string | undefined): Component {
  return (groupId && NAV_GROUP_GLYPHS[groupId]) || NAV_FALLBACK_GLYPH
}

export function navItemGlyph(path: string | undefined): Component {
  if (!path) return NAV_FALLBACK_GLYPH
  const key = normalizeGlyphPath(path)
  return NAV_ITEM_GLYPHS[key] || NAV_FALLBACK_GLYPH
}

/** 条目自带的 emoji 是否可用：空串与远端兜底的「•」都视为没有图标。 */
export function usableEmojiIcon(icon: string | undefined): string {
  const value = (icon ?? '').trim()
  if (!value || value === '•') return ''
  return value
}
