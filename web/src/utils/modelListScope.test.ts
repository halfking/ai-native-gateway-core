import { describe, expect, it } from 'vitest'
import { buildCommonModelNameSet, splitModelsByCommonScope } from './modelListScope'

const MODELS = [
  { id: 1, canonical_name: 'claude-sonnet-5-5' },
  { id: 2, canonical_name: 'deepseek-v4.1-flash' },
  { id: 3, canonical_name: 'rare-embedding-model' },
  { id: 4, canonical_name: 'older-long-tail-model' },
]

describe('modelListScope — 模型清单默认隐藏不常用模型', () => {
  it('buildCommonModelNameSet trims/lowercases and dedupes popular names', () => {
    const set = buildCommonModelNameSet([
      { canonical_name: ' Claude-Sonnet-5-5 ' },
      { canonical_name: 'deepseek-v4.1-flash' },
      { canonical_name: 'CLAUDE-SONNET-5-5' },
      { canonical_name: '' },
      {},
    ])
    expect(set).toEqual(['claude-sonnet-5-5', 'deepseek-v4.1-flash'])
  })

  it('default scope only shows common models and reports hidden count', () => {
    const common = ['claude-sonnet-5-5', 'deepseek-v4.1-flash']
    const r = splitModelsByCommonScope(MODELS, common, false)
    expect(r.scopeActive).toBe(true)
    expect(r.visible.map((m) => m.id)).toEqual([1, 2])
    expect(r.commonCount).toBe(2)
    expect(r.hiddenCount).toBe(2)
  })

  it('showAll reveals every model (manual expand)', () => {
    const common = ['claude-sonnet-5-5', 'deepseek-v4.1-flash']
    const r = splitModelsByCommonScope(MODELS, common, true)
    expect(r.visible.map((m) => m.id)).toEqual([1, 2, 3, 4])
    expect(r.commonCount).toBe(2)
    expect(r.hiddenCount).toBe(0)
  })

  it('empty common set fails open (shows all) instead of hiding everything', () => {
    const r = splitModelsByCommonScope(MODELS, [], false)
    expect(r.scopeActive).toBe(false)
    expect(r.visible.map((m) => m.id)).toEqual([1, 2, 3, 4])
    expect(r.hiddenCount).toBe(0)
  })
})
