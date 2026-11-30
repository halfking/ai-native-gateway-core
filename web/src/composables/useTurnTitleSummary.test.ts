// useTurnTitleSummary.test.ts — F2-#9 fallback lookup (2026-09-05).
import { beforeEach, describe, expect, it, vi } from 'vitest'

const listSessionTurns = vi.fn()
vi.mock('../api/sessions_v2', () => ({
  listSessionTurns: (...args: unknown[]) => listSessionTurns(...args),
}))

import {
  clearTurnTitleSummaryCache,
  lookupTurnTitleSummary,
  useTurnTitleSummary,
} from './useTurnTitleSummary'

const { ensureTurnTitleSummary } = useTurnTitleSummary()

beforeEach(() => {
  listSessionTurns.mockReset()
  clearTurnTitleSummaryCache()
})

describe('useTurnTitleSummary', () => {
  it('fetches the turns list once per session and maps trimmed title/summary', async () => {
    listSessionTurns.mockResolvedValue({
      turns: [
        { turn_no: 1, title: '  hello ', summary: 'world' },
        { turn_no: 2, title: '', summary: undefined },
      ],
    })
    await ensureTurnTitleSummary('s1')
    expect(listSessionTurns).toHaveBeenCalledWith('s1', { limit: 200 })
    expect(lookupTurnTitleSummary('s1', 1)).toEqual({ title: 'hello', summary: 'world' })
    expect(lookupTurnTitleSummary('s1', 2)).toEqual({ title: '', summary: '' })
    expect(lookupTurnTitleSummary('s1', 3)).toEqual({ title: '', summary: '' })

    // Cached per session: a second ensure must not refetch.
    await ensureTurnTitleSummary('s1')
    expect(listSessionTurns).toHaveBeenCalledTimes(1)
  })

  it('leaves failed sessions uncached so the next open retries', async () => {
    listSessionTurns.mockRejectedValueOnce(new Error('boom'))
    await ensureTurnTitleSummary('s2')
    expect(lookupTurnTitleSummary('s2', 1)).toEqual({ title: '', summary: '' })

    listSessionTurns.mockResolvedValue({ turns: [{ turn_no: 1, title: 't', summary: 's' }] })
    await ensureTurnTitleSummary('s2')
    expect(listSessionTurns).toHaveBeenCalledTimes(2)
    expect(lookupTurnTitleSummary('s2', 1)).toEqual({ title: 't', summary: 's' })
  })

  it('returns the empty fallback without fetching for null turn numbers', () => {
    expect(lookupTurnTitleSummary('s3', null)).toEqual({ title: '', summary: '' })
    expect(lookupTurnTitleSummary('', 1)).toEqual({ title: '', summary: '' })
    expect(listSessionTurns).not.toHaveBeenCalled()
  })

  it('dedupes concurrent ensures for the same session', async () => {
    let resolveFn!: (value: unknown) => void
    listSessionTurns.mockImplementation(() => new Promise((resolve) => { resolveFn = resolve }))
    const a = ensureTurnTitleSummary('s4')
    const b = ensureTurnTitleSummary('s4')
    resolveFn({ turns: [] })
    await Promise.all([a, b])
    expect(listSessionTurns).toHaveBeenCalledTimes(1)
  })

  // ── 2026-12-01 12h 审计轮 F2：在途请求必须有代次守卫 ─────────────────────
  //
  // ★ 缺陷形态：★ `pending` 存的是**裸 promise** ⇒ ★ ① 清除后在途请求落地时
  //   仍会 `cache.set(...)` ⇒ **被清掉的数据复活**；★ ② `.finally` 不区分请求
  //   代次 ⇒ **旧请求的 finally 会误删新请求的 pending 条目** ⇒ 在途去重被破坏。

  it('does not resurrect a cleared session when the in-flight request lands', async () => {
    let resolveFn!: (value: unknown) => void
    listSessionTurns.mockImplementation(() => new Promise((resolve) => { resolveFn = resolve }))

    const p = ensureTurnTitleSummary('s5')
    clearTurnTitleSummaryCache('s5')          // 在途期间清掉该会话
    resolveFn({ turns: [{ turn_no: 1, title: 'ghost', summary: 'g' }] })
    await p

    // ★ 清除必须是权威的：★ 在途请求的迟到数据**不得写回** ★
    expect(lookupTurnTitleSummary('s5', 1)).toEqual({ title: '', summary: '' })
  })

  it('keeps the newer in-flight entry alive when the older request settles', async () => {
    const resolvers: Array<(value: unknown) => void> = []
    listSessionTurns.mockImplementation(() => new Promise((resolve) => { resolvers.push(resolve) }))

    const first = ensureTurnTitleSummary('s6')       // 第一代
    clearTurnTitleSummaryCache('s6')                 // 丢弃第一代
    const second = ensureTurnTitleSummary('s6')      // 第二代
    expect(resolvers).toHaveLength(2)

    resolvers[0]({ turns: [] })                      // 第一代落地（其 finally 不得误删第二代）
    await first

    // ★ 第三发必须与第二代**去重**（⇒ 第二代的 pending 条目还活着）★
    const third = ensureTurnTitleSummary('s6')
    expect(listSessionTurns).toHaveBeenCalledTimes(2)

    resolvers[1]({ turns: [] })
    await Promise.all([second, third])
  })

  it('clearTurnTitleSummaryCache drops a single session or everything', async () => {
    listSessionTurns.mockResolvedValue({ turns: [] })
    await ensureTurnTitleSummary('a')
    await ensureTurnTitleSummary('b')

    clearTurnTitleSummaryCache('a')
    await ensureTurnTitleSummary('a')
    expect(listSessionTurns).toHaveBeenCalledTimes(3)

    clearTurnTitleSummaryCache()
    await ensureTurnTitleSummary('b')
    expect(listSessionTurns).toHaveBeenCalledTimes(4)
  })
})
