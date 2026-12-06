// batchDeleteDeadKeysScope.test.ts — 死键批量删除工具的「父路径限定 + 越界守卫」门
//
// ── 为什么有这道门（2026-12-05 并发车道实测事故）────────────────────────────
// 死键工具加了「nested key 删除」能力后，用「按 leaf 名全文件匹配」的正则删键：
//   web/src/locales/en-US/common.ts 里同时存在 顶层 `clear`、`button.clear`、
//   `terms.clear` 三个同名 leaf ⇒ 删任意一个 ⇒ 三个一起被删
//   ⇒ 41 个**仍被源码引用**的活键被删（i18n 门实测：missing 0 → 41，
//     localeKeyParity 硬闸 17 条红）。
// 根因不是「引用检查没拦住」——引用检查只管【被请求的那条键】，
//   管不了「删除动作顺手带走了兄弟路径」⇒ 越界守卫必须单独存在。
//
// ── 本门断言四件事 ─────────────────────────────────────────────────────────
// ① 删顶层键不动兄弟路径；② 删嵌套键只动它自己的父块；
// ③ 删块内最后一条不产生悬空逗号（语法仍合法）；
// ④ **越界守卫有牙**：把旧算法（leaf 全文件匹配）复现一遍，
//    证明守卫的判据（被删集合 ⊆ 请求集合）确实能区分好坏。

import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  parseLocaleKeyPaths,
  deleteKeyPathFromContent,
  syntaxCheck,
} from '../../scripts/batch-delete-dead-keys.mjs'

// 与仓内既有 i18n 测试同款路径推导（见 keys_referenced.test.ts）。
const __filename = fileURLToPath(import.meta.url)
const __dirname = dirname(__filename)
const LOCALES_EN = join(__dirname, '../locales/en-US')

const FIXTURE = `export default {
  clear: "Clear",
  noData: 'No data',
  button: {
    remove: 'Remove',
    clear: 'Clear',
  },
  terms: {
    clear: 'Clear',
    message: 'msg',
  },
}
`

/** 解析后取键路径集合。 */
function keysOf(content: string): string[] {
  return [...parseLocaleKeyPaths(content).entries.keys()].sort()
}

describe('死键删除工具 · 父路径限定（不得连坐兄弟路径）', () => {
  it('① 删顶层 clear ⇒ 只动顶层 clear，button.clear / terms.clear 原样保留', () => {
    const r = deleteKeyPathFromContent(FIXTURE, 'clear')
    expect(r.changed).toBe(true)
    // ★ 被删集合必须【恰好】只有被请求的那一条
    expect(r.removedPaths).toEqual(['clear'])

    const after = keysOf(r.content)
    expect(after).not.toContain('clear')
    expect(after).toContain('button.clear')
    expect(after).toContain('terms.clear')
    expect(after).toContain('noData')
  })

  it('② 删 button.clear ⇒ 只动 button 块，顶层 clear / terms.clear 不动', () => {
    const r = deleteKeyPathFromContent(FIXTURE, 'button.clear')
    expect(r.changed).toBe(true)
    expect(r.removedPaths).toEqual(['button.clear'])

    const after = keysOf(r.content)
    expect(after).not.toContain('button.clear')
    expect(after).toContain('clear')
    expect(after).toContain('terms.clear')
  })

  it('③ 删块内最后一条 ⇒ 前一条的尾逗号被摘掉，语法仍合法', () => {
    const r = deleteKeyPathFromContent(FIXTURE, 'button.clear')
    expect(r.changed).toBe(true)
    // 前一条（remove）原本带逗号 ⇒ 删掉末条后逗号必须摘掉，否则块里留下悬空逗号。
    // （注：对象字面量里的尾逗号在 JS/TS 本身是合法的，所以真正的硬不变量是
    //   「删完仍然能解析」—— 由 syntaxCheck 断言；逗号摘除是本工具的额外收敛。）
    expect(r.content).not.toContain("remove: 'Remove',")
    expect(r.content).toContain("remove: 'Remove'")
    const syn = syntaxCheck('fixture.ts', r.content)
    expect(syn.checked).toBe(true)
    expect(syn.ok).toBe(true)
  })

  it('④ 越界守卫有牙：旧算法（leaf 全文件匹配）会被判据拦下', () => {
    // 复现旧算法：只看 leaf 名、不限定父路径 ⇒ 三个 clear 一起没了。
    const oldAlgorithm = (content: string, leaf: string): string => {
      const lines = content.split('\n')
      const out = lines.filter((line) => {
        const m = line.match(/^\s*['"]?([A-Za-z0-9_-]+)['"]?\s*:/)
        return !(m && m[1] === leaf)
      })
      return out.join('\n')
    }

    const before = new Set(keysOf(FIXTURE))
    const afterOld = new Set(keysOf(oldAlgorithm(FIXTURE, 'clear')))
    const removedByOld = [...before].filter((k) => !afterOld.has(k)).sort()

    // 旧算法一次带走 3 条 ⇒ 守卫判据（被删集合 ⊆ 请求集合）能区分好坏
    expect(removedByOld).toEqual(['button.clear', 'clear', 'terms.clear'])
    expect(removedByOld.length).toBeGreaterThan(1)

    // 新实现同一条请求只带走 1 条
    const r = deleteKeyPathFromContent(FIXTURE, 'clear')
    expect(r.removedPaths).toEqual(['clear'])
    expect(r.removedPaths.length).toBe(1)
  })
})

describe('死键删除工具 · 真实 locale 文件', () => {
  // ★ 2026-12-06（二订）：三级配额合并轮恢复了 button.clear 的消费方
  //   （FilterBar/CollapsibleFilterSection 等 6 处引用）⇒ 真实文件里现在是
  //   button.clear 与 terms.clear 两个活键并存 —— 恰好回到「同名 leaf 并存」
  //   的原始场景。前提改随现实，父路径限定守卫的判据不变。
  it('en-US/common.ts 里同名 clear leaf 并存（用例前提，不是回归）', () => {
    const content = readFileSync(join(LOCALES_EN, 'common.ts'), 'utf-8')
    const keys = keysOf(content)
    expect(keys).toContain('button.clear')
    expect(keys).toContain('terms.clear')
  })

  it('删真实文件里的 button.clear ⇒ terms.clear 仍在，且语法合法', () => {
    const content = readFileSync(join(LOCALES_EN, 'common.ts'), 'utf-8')
    const r = deleteKeyPathFromContent(content, 'button.clear')
    expect(r.changed).toBe(true)
    expect(r.removedPaths).toEqual(['button.clear'])

    const after = keysOf(r.content)
    expect(after).toContain('terms.clear')
    expect(after).not.toContain('button.clear')

    const syn = syntaxCheck('common.ts', r.content)
    expect(syn.checked).toBe(true)
    expect(syn.ok).toBe(true)
  })

  it('删真实文件里的 terms.clear ⇒ button.clear 仍在', () => {
    const content = readFileSync(join(LOCALES_EN, 'common.ts'), 'utf-8')
    const r = deleteKeyPathFromContent(content, 'terms.clear')
    expect(r.changed).toBe(true)
    expect(r.removedPaths).toEqual(['terms.clear'])

    const after = keysOf(r.content)
    expect(after).toContain('button.clear')
    expect(after).not.toContain('terms.clear')
  })
})
