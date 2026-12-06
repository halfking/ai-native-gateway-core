import { beforeEach, describe, expect, it } from 'vitest'
import {
  IA_PREVIEW_STORAGE_KEY,
  _resetIaPreviewForTests,
  applyIaPreviewFromUrl,
  currentIaPreview,
  detectIaPreview,
  setIaPreview,
  syncIaPreviewFromLocation,
} from './useIaPreview'

describe('useIaPreview', () => {
  beforeEach(() => {
    _resetIaPreviewForTests()
    window.history.replaceState({}, '', '/')
  })

  it('defaults to current (preview off)', () => {
    expect(detectIaPreview()).toBe('current')
    expect(document.documentElement.getAttribute('data-ia')).toBe('current')
  })

  it('URL ?ia=next wins and persists', () => {
    window.history.replaceState({}, '', '/?ia=next')
    expect(applyIaPreviewFromUrl()).toBe('next')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('next')
    expect(currentIaPreview()).toBe('next')
  })

  it('URL ?ia=current turns preview off', () => {
    setIaPreview('next')
    window.history.replaceState({}, '', '/?ia=current')
    expect(detectIaPreview()).toBe('current')
  })

  it('applyIaPreview is idempotent (no attribute thrash)', () => {
    setIaPreview('next')
    const el = document.documentElement
    let writes = 0
    const mo = new MutationObserver(() => {
      writes += 1
    })
    mo.observe(el, { attributes: true, attributeFilter: ['data-ia'] })
    setIaPreview('next')
    setIaPreview('next')
    mo.disconnect()
    expect(writes).toBe(0)
  })

  it('storage-only restore without URL stays next across detect', () => {
    setIaPreview('next')
    window.history.replaceState({}, '', '/dashboard')
    expect(window.location.search).not.toContain('ia=')
    document.documentElement.removeAttribute('data-ia')
    expect(detectIaPreview()).toBe('next')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('next')
  })

  it('syncIaPreviewFromLocation ignores missing query (keeps stored next)', () => {
    setIaPreview('next')
    window.history.replaceState({}, '', '/keys')
    expect(syncIaPreviewFromLocation()).toBe('next')
  })

  it('syncIaPreviewFromLocation applies ?ia=current and persists', () => {
    setIaPreview('next')
    window.history.replaceState({}, '', '/models?ia=current')
    expect(syncIaPreviewFromLocation()).toBe('current')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('current')
  })
})
