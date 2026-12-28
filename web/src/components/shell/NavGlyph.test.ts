// NavGlyph — 新 IA 菜单图标：空 icon 时显示线性图标，不再回退文案首字。
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NavGlyph from './NavGlyph.vue'
import { NAV_GROUP_GLYPHS, NAV_ITEM_GLYPHS, navGroupGlyph, navItemGlyph, NAV_FALLBACK_GLYPH } from './navGlyphs'
import { NAV_GROUPS_NEXT, NAV_PRIMARY_ITEMS_NEXT, listNextNavPaths } from '../../config/appNav.next'

describe('NavGlyph', () => {
  it('条目 icon 为空时渲染 svg 线性图标', () => {
    const w = mount(NavGlyph, { props: { path: '/keys', icon: '' } })
    expect(w.find('svg').exists()).toBe(true)
    expect(w.text()).toBe('')
  })

  it('条目自带 emoji（旧 IA）时原样显示 emoji', () => {
    const w = mount(NavGlyph, { props: { path: '/keys', icon: '🔑' } })
    expect(w.text()).toBe('🔑')
    expect(w.find('svg').exists()).toBe(false)
  })

  it('远端兜底的「•」视为没有图标，改用线性图标', () => {
    const w = mount(NavGlyph, { props: { path: '/maintain/ops/center', icon: '•' } })
    expect(w.find('svg').exists()).toBe(true)
    expect(w.text()).toBe('')
  })

  it('分组按 id 渲染线性图标', () => {
    const w = mount(NavGlyph, { props: { groupId: 'security' } })
    expect(w.find('svg[data-nav-glyph="group"]').exists()).toBe(true)
  })

  it('宿主路径 /maintain-host 与真源 /maintain 命中同一图标', () => {
    expect(navItemGlyph('/maintain-host/ops/releases')).toBe(navItemGlyph('/maintain/ops/releases'))
  })

  it('未登记的动态条目使用通用图标，不显示文字', () => {
    expect(navItemGlyph('/plugins/unknown')).toBe(NAV_FALLBACK_GLYPH)
    expect(navGroupGlyph('unknown-group')).toBe(NAV_FALLBACK_GLYPH)
  })

  it('新 IA 的每个分组和每个条目都有专门图标', () => {
    for (const g of NAV_GROUPS_NEXT) expect(NAV_GROUP_GLYPHS[g.id], g.id).toBeTruthy()
    for (const path of listNextNavPaths()) expect(NAV_ITEM_GLYPHS[path], path).toBeTruthy()
    for (const item of NAV_PRIMARY_ITEMS_NEXT) expect(NAV_ITEM_GLYPHS[item.path], item.path).toBeTruthy()
  })
})
