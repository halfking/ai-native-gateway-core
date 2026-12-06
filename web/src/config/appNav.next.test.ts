import { describe, expect, it } from 'vitest'
import { NAV_GROUPS, NAV_PRIMARY_ITEMS } from './appNav'
import {
  NAV_GROUPS_NEXT,
  NAV_PRIMARY_ITEMS_NEXT,
  countNextNavItems,
  listDefaultNavPaths,
  listNextNavPaths,
} from './appNav.next'
import { buildSimpleNav, SIMPLE_GROUP_PATHS_NEXT, SIMPLE_HREF_REWRITE } from './simpleNav'

describe('appNav.next (IA preview source)', () => {
  it('keeps the same multiset of paths as the default expert nav', () => {
    const a = listDefaultNavPaths().slice().sort()
    const b = listNextNavPaths().slice().sort()
    expect(b).toEqual(a)
    expect(countNextNavItems()).toBe(
      NAV_PRIMARY_ITEMS.length + NAV_GROUPS.reduce((n, g) => n + g.items.length, 0),
    )
  })

  it('does not rewrite any item path', () => {
    for (const item of [...NAV_PRIMARY_ITEMS_NEXT, ...NAV_GROUPS_NEXT.flatMap((g) => g.items)]) {
      expect(item.path.startsWith('/') || item.path.startsWith('/api/')).toBe(true)
    }
  })

  
  it('places supplier reconciliation under usage-billing (not commerce)', () => {
    const usage = NAV_GROUPS_NEXT.find((g) => g.id === 'usage-billing')
    const commerce = NAV_GROUPS_NEXT.find((g) => g.id === 'commerce')
    expect(usage?.items.some((i) => i.path === '/admin/reconciliation')).toBe(true)
    expect(commerce?.items.some((i) => i.path === '/admin/reconciliation')).toBe(false)
  })

  it('preserves opsplatform group id for remote ops merge', () => {
    expect(NAV_GROUPS_NEXT.some((g) => g.id === 'opsplatform')).toBe(true)
  })

  it('upgrade rollout lives under system; opsplatform is center-only', () => {
    const system = NAV_GROUPS_NEXT.find((g) => g.id === 'system')!
    const ops = NAV_GROUPS_NEXT.find((g) => g.id === 'opsplatform')!
    const help = NAV_GROUPS_NEXT.find((g) => g.id === 'help')!
    // 2026-12-07：升级灰度并入发版中心，系统设置不再挂独立项
    expect(system.items.some((i) => i.path === '/maintain/ops/autoupdate')).toBe(false)
    expect(ops.items.some((i) => i.path === '/maintain/ops/autoupdate')).toBe(false)
    expect(ops.items.some((i) => i.path === '/maintain/ops/releases')).toBe(true)
    expect(system.items.some((i) => i.path === '/admin/self-update')).toBe(false)
    expect(system.items.some((i) => i.path === '/customer/update-activate')).toBe(true)
    expect(ops.items.some((i) => i.path === '/maintain/ops/releases')).toBe(true)
    expect(ops.items.some((i) => i.path === '/maintain/ops/settings')).toBe(true)
  })

  it('simple-mode derivation keeps every next-IA item (no silent drop)', () => {
    const primary = NAV_PRIMARY_ITEMS_NEXT
    const groups = NAV_GROUPS_NEXT
    const result = buildSimpleNav(primary, groups, { groupPaths: SIMPLE_GROUP_PATHS_NEXT })
    expect(result.stats.total).toBe(countNextNavItems())
    // 落地 path 可能经 SIMPLE_HREF_REWRITE（如 /keys → /simple/keys）
    const landed = new Set<string>()
    for (const i of result.direct) landed.add(i.path)
    for (const g of result.groups) for (const i of g.items) landed.add(i.path)
    for (const p of listNextNavPaths()) {
      const rewritten = SIMPLE_HREF_REWRITE[p] ?? p
      expect(landed.has(rewritten) || landed.has(p)).toBe(true)
    }
  })
})
