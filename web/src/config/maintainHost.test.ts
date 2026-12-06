import { describe, expect, it } from 'vitest'
import {
  fromMaintainHostPath,
  isMaintainHostPath,
  maintainIframeSrcFromHostPath,
  mapExternalMaintainForNextIa,
  navActivePath,
  toMaintainHostPath,
} from './maintainHost'

describe('maintainHost path mapping', () => {
  it('maps /maintain/* ↔ /maintain-host/*', () => {
    expect(toMaintainHostPath('/maintain/ops/overview')).toBe('/maintain-host/ops/overview')
    expect(toMaintainHostPath('/maintain')).toBe('/maintain-host')
    expect(toMaintainHostPath('/admin/self-update')).toBe('/admin/self-update')
    expect(fromMaintainHostPath('/maintain-host/ops/overview')).toBe('/maintain/ops/overview')
    expect(fromMaintainHostPath('/maintain-host')).toBe('/maintain')
    expect(isMaintainHostPath('/maintain-host/ops/center')).toBe(true)
    expect(isMaintainHostPath('/maintain/ops/center')).toBe(false)
  })

  it('only rewrites external maintain links when next IA is on', () => {
    const base = { path: '/maintain/ops/overview', external: true as boolean | undefined }
    expect(mapExternalMaintainForNextIa(base, false)).toEqual(base)
    expect(mapExternalMaintainForNextIa(base, true)).toEqual({
      path: '/maintain-host/ops/overview',
      external: false,
    })
    expect(
      mapExternalMaintainForNextIa({ path: '/admin/proxy', external: true }, true),
    ).toEqual({ path: '/admin/proxy', external: true })
    expect(
      mapExternalMaintainForNextIa({ path: '/maintain/ops/overview', external: false }, true),
    ).toEqual({ path: '/maintain/ops/overview', external: false })
  })

  it('navActivePath maps host route back to maintain true path', () => {
    expect(navActivePath('/maintain-host/ops/releases')).toBe('/maintain/ops/releases')
    expect(navActivePath('/dashboard')).toBe('/dashboard')
  })

  it('iframe src strips ia query but keeps other params', () => {
    expect(maintainIframeSrcFromHostPath('/maintain-host/ops/releases')).toBe(
      '/maintain/ops/releases',
    )
    expect(
      maintainIframeSrcFromHostPath(
        '/maintain-host/ops/releases',
        '/maintain-host/ops/releases?ia=next&tab=rules',
      ),
    ).toBe('/maintain/ops/releases?tab=rules')
  })

  it('rewrites retired autoupdate host path to releases gray section', () => {
    expect(maintainIframeSrcFromHostPath('/maintain-host/ops/autoupdate')).toBe(
      '/maintain/ops/releases?section=gray',
    )
    expect(
      maintainIframeSrcFromHostPath(
        '/maintain-host/ops/autoupdate',
        '/maintain-host/ops/autoupdate?ia=next&tab=rules',
      ),
    ).toBe('/maintain/ops/releases?section=gray')
  })
})
