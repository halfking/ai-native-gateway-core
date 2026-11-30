// useTurnTitleSummary.ts — per-turn title/summary fallback for TurnDigestDrawer
// (2026-09-05 audit F2-#9).
//
// The turn-detail endpoint (admin/session_turns_v2.go turnDetailV2Response)
// never produces `title` / `summary`, so the drawer's fallback chain was dead:
// when a turn has no persisted digest the card could only render
// t('turnDigest.empty') even though the turns LIST endpoint
// (GET /api/admin/sessions/{id}/turns → TurnListItem) already carries
// per-turn title/summary. This composable lazily fetches that list once per
// session (best effort), caches it, and exposes a synchronous lookup so the
// three drawer call sites (SessionDetailPage, SessionDrilldownPanel,
// SessionTurnsSyncPane) can pass real title/summary props.
//
// Failure semantics: the lookup is display-only polish. A failed or empty
// list leaves the cache empty and the drawer simply falls back to
// t('turnDigest.empty'); a later drawer open retries because failed sessions
// are never marked cached.
import { listSessionTurns } from '../api/sessions_v2'
import { BoundedCache } from '../lib/boundedCache'

export interface TurnTitleSummary {
  title: string
  summary: string
}

const EMPTY: TurnTitleSummary = { title: '', summary: '' }

/**
 * 缓存容量上限。此前这个 Map 既无 TTL 也无容量上限：每个打开过的会话
 * 永久驻留一份最多 200 条的标题/摘要 ⇒ 会话数增长时内存单调增长，
 * 直到整页刷新才释放。
 */
const MAX_SESSIONS = 50

/**
 * 存活期。标题/摘要是展示用的派生数据（会话列表端点已随带），
 * 过期后重新取一次即可，不必永久驻留。
 */
const TTL_MS = 5 * 60_000

/** sessionId → (turnNo → {title, summary}) */
const cache = new BoundedCache<string, Map<number, TurnTitleSummary>>({
  maxEntries: MAX_SESSIONS,
  ttlMs: TTL_MS,
})

/**
 * 在途请求表（★ 2026-12-01 审计轮 F2：值改为**带代次的令牌** ★）。
 *
 * ★ 为什么值不能是裸 promise（★ 缺陷形态 ★）：
 *
 *   ① **写回复活**：原先 `clearTurnTitleSummaryCache(sessionId)` 只删缓存项，
 *      **不动在途 promise** ⇒ 在途 `listSessionTurns(...).then(...)` 落地时
 *      仍会 `cache.set(sessionId, map)` ⇒ **刚被清掉的会话数据复活**。
 *      兄弟 `useCredentialLabels.ts` 对同一形态有守卫
 *      （`if (tenantCaches.get(tenantId) !== cache) return`）——本文件缺。
 *   ② **误删新一代的条目**：原先 `.finally(() => pending.delete(sessionId))`
 *      **不区分请求代次** ⇒ 若旧请求还在途时被清除并重新发起（同 sessionId），
 *      旧请求的 `finally` 会把**新请求**的 `pending` 条目一起删掉
 *      ⇒ **在途去重语义被破坏**（同一 session 的并发调用会各发一次请求）。
 *
 * ★ 修法：★ 值改为 `{ promise, token }` ⇒ ★ 写回前与删除前都校验
 * 「**当前令牌仍是我**」⇒ ★ 被清除/被取代的旧请求，其写回与删除**全部丢弃** ★
 * ⇒ ★ 与兄弟文件的守卫同构（判据与实现同源，不新造第二套语义）★
 */
interface PendingEntry {
  promise: Promise<void>
  /** 代次令牌：每次发起新请求生成一个唯一对象。 */
  token: object
}

const pending = new Map<string, PendingEntry>()

const LIST_LIMIT = 200

export async function ensureTurnTitleSummary(sessionId: string): Promise<void> {
  if (!sessionId || cache.has(sessionId)) return
  const inflight = pending.get(sessionId)
  if (inflight) return inflight.promise
  const token = {}
  const task = listSessionTurns(sessionId, { limit: LIST_LIMIT })
    .then((response) => {
      // ★ 写回守卫：★ 若本请求在途期间该会话被清除（或被新请求取代），
      // ★ 则**丢弃本次写回** ⇒ 清除才是权威的（否则被清的数据复活）。
      if (pending.get(sessionId)?.token !== token) return
      const map = new Map<number, TurnTitleSummary>()
      for (const item of response.turns ?? []) {
        map.set(item.turn_no, {
          title: item.title?.trim() || '',
          summary: item.summary?.trim() || '',
        })
      }
      cache.set(sessionId, map)
    })
    .catch(() => {
      // Best-effort: leave the session uncached so the next open retries.
    })
    .finally(() => {
      // ★ 删除守卫：★ 只删**自己那一代**的条目 ⇒ 旧请求不得误删新请求的条目
      // （否则在途去重被破坏 ⇒ 同 session 的并发调用会各发一次请求）。
      if (pending.get(sessionId)?.token === token) pending.delete(sessionId)
    })
  pending.set(sessionId, { promise: task, token })
  return task
}

export function lookupTurnTitleSummary(
  sessionId: string,
  turnNo: number | null | undefined,
): TurnTitleSummary {
  if (!sessionId || turnNo == null) return EMPTY
  return cache.get(sessionId)?.get(turnNo) ?? EMPTY
}

/**
 * Drop cached entries — all sessions when sessionId is omitted (logout).
 *
 * ★ 2026-12-01 F2：★ 指定 sessionId 时**同时丢弃该会话的在途令牌** ⇒
 * ★ ① 在途请求落地时的写回被守卫丢弃 ⇒ **被清的数据不会复活**；
 * ★ ② 清除后重新发起的请求，其 `pending` 条目不会被旧请求的 `finally` 误删。
 */
export function clearTurnTitleSummaryCache(sessionId?: string): void {
  if (sessionId === undefined) {
    cache.clear()
    pending.clear()
    return
  }
  cache.delete(sessionId)
  pending.delete(sessionId)
}

export function useTurnTitleSummary() {
  return {
    ensureTurnTitleSummary,
    lookupTurnTitleSummary,
    clearTurnTitleSummaryCache,
  }
}
