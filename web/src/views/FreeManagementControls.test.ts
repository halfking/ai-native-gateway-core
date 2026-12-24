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
  expect(css).not.toMatch(/input, select, textarea\s*\{[^}]*width:\s*100%/)
  expect(css).toMatch(/select, \.btn\s*\{[^}]*width:\s*fit-content;[^}]*max-width:\s*100%/)
  expect(css).toMatch(/input, textarea\s*\{[^}]*width:\s*100%/)
})
