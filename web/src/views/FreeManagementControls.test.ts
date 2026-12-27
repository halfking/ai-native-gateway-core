import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

function rule(view: 'Pool' | 'Discovery', selector: string) {
  const source = readFileSync(`src/views/Free${view}View.vue`, 'utf8')
  const style = document.createElement('style')
  style.textContent = source.split('<style scoped>')[1]!.split('</style>')[0]!
  document.head.append(style)
  try {
    return Array.from(style.sheet!.cssRules)
      .filter((entry): entry is CSSStyleRule => entry instanceof CSSStyleRule && entry.selectorText.split(/,\s*/).includes(selector))
      .map(entry => entry.style.cssText).join(' ')
  } finally {
    style.remove()
  }
}

function declarations(css: string, selector: string) {
  const want = selector.split(',').map((s) => s.trim()).sort().join(', ')
  const style = document.createElement('style')
  style.textContent = css
  document.head.append(style)
  try {
    const matched = Array.from(style.sheet!.cssRules).filter(
      (entry): entry is CSSStyleRule =>
        entry instanceof CSSStyleRule && entry.selectorText.split(',').map((s) => s.trim()).sort().join(', ') === want,
    )
    if (!matched.length) return null
    const out: Record<string, string> = {}
    for (const entry of matched) {
      for (let i = 0; i < entry.style.length; i++) {
        const prop = entry.style[i]!
        out[prop] = entry.style.getPropertyValue(prop)
      }
    }
    return out
  } finally {
    style.remove()
  }
}

describe('Free management controls', () => {
  it('keeps pool selects within their grid cells and wraps actions', () => {
    const select = rule('Pool', '.form-item select')
    expect(select).toContain('width: auto')
    expect(select).toContain('max-width: 100%')
    expect(rule('Pool', '.form-actions')).toContain('flex-wrap: wrap')
  })

  it('fits discovery controls to their content and wraps scan actions', () => {
    for (const selector of ['.scan-select', '.policy-label select', '.inline-form select']) {
      expect(rule('Discovery', selector)).toContain('width: auto')
      expect(rule('Discovery', selector)).toContain('max-width: 100%')
    }
    expect(rule('Discovery', '.scan-bar')).toContain('flex-wrap: wrap')
    expect(rule('Discovery', '.preset-card > .btn')).toContain('align-self: flex-start')
  })
})

it('uses intrinsic control widths by default without narrowing text fields', () => {
  const css = readFileSync('src/style.css', 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
  const combined = declarations(css, 'input, select, textarea')
  expect(combined, 'style.css 缺少 input, select, textarea 基础规则').not.toBeNull()
  expect(combined!.width, '基础规则不应把 select 压成 100%').not.toBe('100%')
  const intrinsic = declarations(css, 'select, .btn')
  expect(intrinsic, 'style.css 缺少 select, .btn 规则').not.toBeNull()
  expect(intrinsic!.width).toBe('fit-content')
  expect(intrinsic!['max-width']).toBe('100%')
  const textFields = declarations(css, 'input, textarea')
  expect(textFields, 'style.css 缺少 input, textarea 规则').not.toBeNull()
  expect(textFields!.width).toBe('100%')
})
