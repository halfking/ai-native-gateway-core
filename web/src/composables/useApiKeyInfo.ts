// useApiKeyInfo — 取某个 API Key 的配置（限额 / 别名 / 归属），带进程内缓存。
//
// 为什么要有缓存：同一个请求详情页里，「API Key 卡片」（概览页签）与
// 「限流分析卡片」（流程 Trace 页签 / 概览页签）都要读同一个 Key ⇒ 不缓存
// 就是两次同样的 GET /api/keys/:id。
//
// 缓存口径：成功结果缓存 60s（限额是运营动作，改完刷新即可）；
// **失败不缓存**（403/404 多半是权限或已吊销，重试一次成本很低，
// 而缓存失败会把「临时权限问题」固化成一整分钟的错态）。

import { ref, watch, type Ref } from 'vue'
import { getKeyDetail, type ApiKey } from '../api/keys'
import { BoundedCache } from '../lib/boundedCache'

const TTL_MS = 60_000

interface CacheEntry {
  key: ApiKey
  at: number
}

const cache = new BoundedCache<number, CacheEntry>({ maxEntries: 256, ttlMs: TTL_MS })
const inflight = new BoundedCache<number, Promise<ApiKey>>({ maxEntries: 256, ttlMs: TTL_MS })

function cached(id: number): ApiKey | null {
  const hit = cache.get(id)
  if (!hit) return null
  return hit.key
}

async function fetchKey(id: number): Promise<ApiKey> {
  const hit = cached(id)
  if (hit) return hit
  const pending = inflight.get(id)
  if (pending) return pending
  // include_revoked：被限流的 Key 有可能已被吊销，而「吊销」恰恰是
  // 限流分析里最该看见的状态 ⇒ 不能因为状态过滤把整张卡变成 404 空态。
  const p = getKeyDetail(id, { include_revoked: true })
    .then((k) => {
      cache.set(id, { key: k, at: Date.now() })
      return k
    })
    .finally(() => {
      inflight.delete(id)
    })
  inflight.set(id, p)
  return p
}

/**
 * useApiKeyInfo 订阅一个 apiKeyId，返回该 Key 的配置与读取状态。
 *
 * @param apiKeyId 响应式 Key ID（null / undefined = 无 Key）
 */
export function useApiKeyInfo(apiKeyId: Ref<number | null | undefined>) {
  const key = ref<ApiKey | null>(null)
  const loading = ref(false)
  const error = ref('')
  let seq = 0

  watch(
    apiKeyId,
    async (id) => {
      const current = ++seq
      error.value = ''
      if (id == null || !Number.isFinite(id) || id <= 0) {
        key.value = null
        loading.value = false
        return
      }
      const hit = cached(id)
      if (hit) {
        key.value = hit
        loading.value = false
        return
      }
      key.value = null
      loading.value = true
      try {
        const k = await fetchKey(id)
        if (current !== seq) return
        key.value = k
      } catch (e: unknown) {
        if (current !== seq) return
        key.value = null
        error.value = e instanceof Error ? e.message : String(e)
      } finally {
        if (current === seq) loading.value = false
      }
    },
    { immediate: true },
  )

  return { key, loading, error }
}
