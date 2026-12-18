/**
 * 有界缓存原语（TTL + 容量上限 + LRU 淘汰）。
 *
 * 仓内曾有三处各写各的模块级 Map 缓存，彼此的生命周期语义互不相同：
 * 一处只有 TTL 没有容量上限，一处两者皆无，一处靠事件手动清空。
 * 它们的共同缺陷是「条目数只增不减」——高基数 key（requestId / sessionId）
 * 会让 Map 无限增长直到整页刷新。
 *
 * 本模块把「缓存必须同时有时间和空间上界」这条规则收敛成一处实现，
 * 让调用方只声明上界数值，不再各自实现淘汰逻辑。
 */

/** 缓存条目：值 + 写入时刻（毫秒）。 */
interface Entry<V> {
  value: V
  at: number
}

export interface BoundedCacheOptions {
  /** 容量上限：条目数超过时按 LRU 淘汰最久未访问的一条。 */
  maxEntries: number
  /** 存活期（毫秒）：超过后条目视为过期，读取时惰性清除。 */
  ttlMs: number
  /** 可注入的时钟，供判据确定性使用。 */
  now?: () => number
}

/**
 * 容量有界 + 有存活期的缓存。
 *
 * 淘汰策略是 LRU：`get` 会刷新条目的访问次序，使「最近用过」的条目最后被淘汰。
 * 过期条目在 `get` / `has` / `size` 时惰性清除——不引入定时器，
 * 避免每个缓存实例挂一个后台任务。
 */
export class BoundedCache<K, V> {
  private readonly entries = new Map<K, Entry<V>>()
  private readonly maxEntries: number
  private readonly ttlMs: number
  private readonly now: () => number

  constructor(options: BoundedCacheOptions) {
    if (options.maxEntries <= 0) {
      throw new Error('boundedCache: maxEntries 必须为正数')
    }
    if (options.ttlMs <= 0) {
      throw new Error('boundedCache: ttlMs 必须为正数')
    }
    this.maxEntries = options.maxEntries
    this.ttlMs = options.ttlMs
    this.now = options.now ?? Date.now
  }

  /** 当前条目数（过期条目在此计数前被惰性清除）。 */
  get size(): number {
    this.evictExpired()
    return this.entries.size
  }

  has(key: K): boolean {
    const entry = this.entries.get(key)
    if (!entry) return false
    if (this.isExpired(entry)) {
      this.entries.delete(key)
      return false
    }
    return true
  }

  get(key: K): V | undefined {
    const entry = this.entries.get(key)
    if (!entry) return undefined
    if (this.isExpired(entry)) {
      this.entries.delete(key)
      return undefined
    }
    // 命中即刷新访问次序 ⇒ 淘汰时留下的是最久未用的条目。
    this.entries.delete(key)
    this.entries.set(key, entry)
    return entry.value
  }

  set(key: K, value: V): void {
    this.entries.delete(key)
    this.entries.set(key, { value, at: this.now() })
    this.evictExpired()
    while (this.entries.size > this.maxEntries) {
      const oldest = this.entries.keys().next()
      if (oldest.done) break
      this.entries.delete(oldest.value)
    }
  }

  delete(key: K): boolean {
    return this.entries.delete(key)
  }

  clear(): void {
    this.entries.clear()
  }

  private isExpired(entry: Entry<V>): boolean {
    return this.now() - entry.at > this.ttlMs
  }

  private evictExpired(): void {
    for (const [key, entry] of this.entries) {
      if (this.isExpired(entry)) this.entries.delete(key)
    }
  }
}
