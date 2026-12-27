import { beforeEach, describe, expect, it } from 'vitest'
import {
  DEFAULT_IA_PREVIEW,
  IA_PREVIEW_STORAGE_KEY,
  _resetIaPreviewForTests,
  applyIaPreviewFromUrl,
  currentIaPreview,
  detectIaPreview,
  setIaPreview,
  syncIaPreviewFromLocation,
  toggleIaPreview,
  useIaPreview,
} from './useIaPreview'

describe('useIaPreview', () => {
  beforeEach(() => {
    _resetIaPreviewForTests()
    window.history.replaceState({}, '', '/')
  })

  it('defaults to next so the new sidebar is the entry without ?ia=next', () => {
    expect(DEFAULT_IA_PREVIEW).toBe('next')
    expect(detectIaPreview()).toBe('next')
    expect(document.documentElement.getAttribute('data-ia')).toBe('next')
  })

  it('currentIaPreview defaults to next when neither data-ia nor storage is set', () => {
    document.documentElement.removeAttribute('data-ia')
    localStorage.removeItem(IA_PREVIEW_STORAGE_KEY)
    expect(currentIaPreview()).toBe('next')
  })

  it('URL ?ia=next wins and persists', () => {
    window.history.replaceState({}, '', '/?ia=next')
    expect(applyIaPreviewFromUrl()).toBe('next')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('next')
    expect(currentIaPreview()).toBe('next')
  })

  it('URL ?ia=current opts out to the legacy IA and persists', () => {
    window.history.replaceState({}, '', '/?ia=current')
    expect(applyIaPreviewFromUrl()).toBe('current')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('current')
    expect(currentIaPreview()).toBe('current')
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

  it('explicit stored current preference is preserved across reload without ?ia=', () => {
    setIaPreview('current')
    window.history.replaceState({}, '', '/dashboard')
    document.documentElement.removeAttribute('data-ia')
    expect(detectIaPreview()).toBe('current')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('current')
  })

  it('syncIaPreviewFromLocation ignores missing query (keeps stored next)', () => {
    setIaPreview('next')
    window.history.replaceState({}, '', '/keys')
    expect(syncIaPreviewFromLocation()).toBe('next')
  })

  it('syncIaPreviewFromLocation ignores missing query (keeps stored current)', () => {
    setIaPreview('current')
    window.history.replaceState({}, '', '/keys')
    expect(syncIaPreviewFromLocation()).toBe('current')
  })

  it('syncIaPreviewFromLocation applies ?ia=current and persists', () => {
    setIaPreview('next')
    window.history.replaceState({}, '', '/models?ia=current')
    expect(syncIaPreviewFromLocation()).toBe('current')
    expect(localStorage.getItem(IA_PREVIEW_STORAGE_KEY)).toBe('current')
  })

  it('exported setIaPreview / toggleIaPreview keep composable consumers reactive', () => {
    const { isNextIa } = useIaPreview()
    expect(isNextIa.value).toBe(true)
    setIaPreview('current')
    expect(isNextIa.value).toBe(false)
    expect(document.documentElement.getAttribute('data-ia')).toBe('current')
    expect(toggleIaPreview()).toBe('next')
    expect(isNextIa.value).toBe(true)
    expect(document.documentElement.getAttribute('data-ia')).toBe('next')
  })
})
