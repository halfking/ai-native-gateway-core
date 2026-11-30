import { describe, expect, it } from 'vitest'

import { BoundedCache } from './boundedCache'

describe('BoundedCache', () => {
  it('命中返回存入的值', () => {
    const cache = new BoundedCache<string, number>({ maxEntries: 4, ttlMs: 1000 })
    cache.set('a', 1)
    expect(cache.get('a')).toBe(1)
    expect(cache.has('a')).toBe(true)
    expect(cache.size).toBe(1)
  })

  it('未命中返回 undefined', () => {
    const cache = new BoundedCache<string, number>({ maxEntries: 4, ttlMs: 1000 })
    expect(cache.get('missing')).toBeUndefined()
    expect(cache.has('missing')).toBe(false)
  })

  it('超过存活期后条目视为不存在', () => {
    let now = 0
    const cache = new BoundedCache<string, number>({
      maxEntries: 4,
      ttlMs: 100,
      now: () => now,
    })
    cache.set('a', 1)
    now = 101
    expect(cache.get('a')).toBeUndefined()
    expect(cache.has('a')).toBe(false)
  })

  it('过期条目不计入 size', () => {
    let now = 0
    const cache = new BoundedCache<string, number>({
      maxEntries: 4,
      ttlMs: 100,
      now: () => now,
    })
    cache.set('a', 1)
    cache.set('b', 2)
    now = 101
    expect(cache.size).toBe(0)
  })

  it('★ 容量上限：条目数不超过 maxEntries', () => {
    const cache = new BoundedCache<string, number>({ maxEntries: 3, ttlMs: 100000 })
    for (let i = 0; i < 20; i++) cache.set(`k${i}`, i)
    expect(cache.size).toBe(3)
  })

  it('★ 容量淘汰按 LRU：最近读过的条目不被淘汰', () => {
    const cache = new BoundedCache<string, number>({ maxEntries: 3, ttlMs: 100000 })
    cache.set('a', 1)
    cache.set('b', 2)
    cache.set('c', 3)
    // 触碰 a ⇒ 它成为最近使用 ⇒ 淘汰时应先掉 b。
    cache.get('a')
    cache.set('d', 4)
    expect(cache.has('a')).toBe(true)
    expect(cache.has('b')).toBe(false)
    expect(cache.has('c')).toBe(true)
    expect(cache.has('d')).toBe(true)
  })

  it('★ 重复 set 同一 key 不增加条目数', () => {
    const cache = new BoundedCache<string, number>({ maxEntries: 3, ttlMs: 100000 })
    cache.set('a', 1)
    cache.set('a', 2)
    expect(cache.size).toBe(1)
    expect(cache.get('a')).toBe(2)
  })

  it('delete 与 clear 生效', () => {
    const cache = new BoundedCache<string, number>({ maxEntries: 3, ttlMs: 100000 })
    cache.set('a', 1)
    cache.set('b', 2)
    expect(cache.delete('a')).toBe(true)
    expect(cache.delete('a')).toBe(false)
    expect(cache.size).toBe(1)
    cache.clear()
    expect(cache.size).toBe(0)
  })

  it('★ 上界非法时构造即抛错（防止把「无上界」误当成「上界为 0」）', () => {
    expect(() => new BoundedCache<string, number>({ maxEntries: 0, ttlMs: 1000 })).toThrow()
    expect(() => new BoundedCache<string, number>({ maxEntries: -1, ttlMs: 1000 })).toThrow()
    expect(() => new BoundedCache<string, number>({ maxEntries: 1, ttlMs: 0 })).toThrow()
    expect(() => new BoundedCache<string, number>({ maxEntries: 1, ttlMs: -1 })).toThrow()
  })
})
