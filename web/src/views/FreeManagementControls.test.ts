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

function styleRules(rules: CSSRuleList): CSSStyleRule[] {
  return Array.from(rules).flatMap((entry) => {
    if (entry instanceof CSSStyleRule) return [entry]
    if ('cssRules' in entry) return styleRules((entry as CSSGroupingRule).cssRules)
    return []
  })
}

function declarations(css: string, selector: string): Array<Record<string, string>> {
  const want = selector.split(',').map((s) => s.trim()).sort().join(', ')
  const style = document.createElement('style')
  style.textContent = css
  document.head.append(style)
  try {
    return styleRules(style.sheet!.cssRules)
      .filter((entry) => entry.selectorText.split(',').map((s) => s.trim()).sort().join(', ') === want)
      .map((entry) => {
        const out: Record<string, string> = {}
        for (let i = 0; i < entry.style.length; i++) {
          const prop = entry.style[i]!
          out[prop] = entry.style.getPropertyValue(prop)
        }
        return out
      })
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
  expect(combined.length, 'style.css 缺少 input, select, textarea 基础规则').toBeGreaterThan(0)
  for (const decl of combined) expect(decl.width, '基础规则不应把 select 压成 100%').not.toBe('100%')
  const intrinsic = declarations(css, 'select, .btn')
  expect(
    intrinsic.some((decl) => decl.width === 'fit-content' && decl['max-width'] === '100%'),
    'select, .btn 需 width: fit-content 且 max-width: 100%',
  ).toBe(true)
  const textFields = declarations(css, 'input, textarea')
  expect(textFields.some((decl) => decl.width === '100%'), 'input, textarea 需 width: 100%').toBe(true)
})
