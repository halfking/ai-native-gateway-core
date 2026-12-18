import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import * as capabilitiesApi from '@/api/featureCapabilities'
import type { FeatureCapabilities } from '@/api/featureCapabilities'

/**
 * capabilities store — 功能能力位（2026-10-21，R72f 轮 / 属主决策项 #10 的后半）。
 *
 * ## 用途
 *
 * 让导航层能**按能力隐藏入口**：某功能在当前实例没装配时，
 * 那一席就不渲染、那条路由也进不去 ⇒ ⇒ 而不是「显示出来、点进去必然 404」。
 *
 * ## ★ 失败口径：**fail-closed**
 *
 * 能力位取不到（网络错 / 401 / 403 / 尚未加载）⇒ **一律当作「该能力没开」**。
 *
 * ★ 为什么不是 fail-open：★ fail-open 的代价是「用户点进去必然失败，
 * 而且 404 与『端点不存在』同形、没有一层会说真话」——那正是本轮要修的
 * 症状。⇒ ⇒ **宁可少显示一席，也不要显示一个死入口。**
 *
 * ★ 同理，「尚未加载」也按「没开」处理 ⇒ 抽屉可能先不显示、加载完再出现
 *   （一次可见的闪动）⇒ ⇒ 换取「绝不会点到一个死入口」，这个交换是划算的。
 *
 * ## 2026-12-17 性能/可靠性修正
 *
 *   · refresh() 单飞：并发调用复用同一个在途请求；
 *   · 失败**不**置 `loaded=true`（否则一次瞬时失败会把能力位永久钉成全关，
 *     后续导航因 `loaded` 已真而不再重试，必须整页刷新才能恢复）；
 *   · 失败后按指数退避（1s → 2s → 4s … 上限 30s）自动重试，成功后清零；
 *   · reset()（登出/切身份）清状态并取消待重试定时器。
 */
const BASE_RETRY_MS = 1_000
const MAX_RETRY_MS = 30_000

export const useCapabilitiesStore = defineStore('capabilities', () => {
  const caps = ref<Partial<FeatureCapabilities>>({})
  const loaded = ref(false)
  const loadError = ref<string | null>(null)

  let inflight: Promise<void> | null = null
  let retryTimer: ReturnType<typeof setTimeout> | null = null
  let attempts = 0
  let resetGeneration = 0

  /** 已开启的能力名集合（便于 O(1) 判定）。 */
  const enabled = computed<ReadonlySet<string>>(() => {
    const out = new Set<string>()
    for (const [name, on] of Object.entries(caps.value)) {
      if (on === true) out.add(name)
    }
    return out
  })

  /**
   * 某能力是否开启。
   *
   * ★ fail-closed：未加载 / 取失败 / 键不存在 ⇒ **false**。
   */
  function isEnabled(name: string): boolean {
    return enabled.value.has(name)
  }

  function clearRetryTimer(): void {
    if (retryTimer !== null) {
      clearTimeout(retryTimer)
      retryTimer = null
    }
  }

  function scheduleRetry(): void {
    clearRetryTimer()
    const delay = Math.min(BASE_RETRY_MS * 2 ** Math.max(0, attempts - 1), MAX_RETRY_MS)
    const myGeneration = resetGeneration
    retryTimer = setTimeout(() => {
      retryTimer = null
      if (myGeneration !== resetGeneration) return
      void refresh(true)
    }, delay)
  }

  /** 拉取能力位（幂等：已加载且无错时直接返回；并发调用单飞）。 */
  async function refresh(force = false): Promise<void> {
    if (loaded.value && !force) return
    if (inflight) return inflight
    const myGeneration = resetGeneration
    const run = (async () => {
      try {
        const data = await capabilitiesApi.fetchCapabilities()
        if (myGeneration !== resetGeneration) return
        caps.value = { ...data }
        loadError.value = null
        loaded.value = true
        attempts = 0
        clearRetryTimer()
      } catch (e) {
        if (myGeneration !== resetGeneration) return
        // ★ 失败 ⇒ 保持「全关」（fail-closed），并记住错误供诊断。
        //   不置 loaded=true：允许后续刷新/退避重试再次拉取。
        caps.value = {}
        loadError.value = e instanceof Error ? e.message : String(e)
        attempts++
        scheduleRetry()
      }
    })()
    inflight = run
    try {
      await run
    } finally {
      if (inflight === run) inflight = null
    }
  }

  /** 登出/切换身份时清空（能力位可能随身份/装配变化）。 */
  function reset(): void {
    resetGeneration++
    clearRetryTimer()
    inflight = null
    attempts = 0
    caps.value = {}
    loaded.value = false
    loadError.value = null
  }

  return { caps, loaded, loadError, enabled, isEnabled, refresh, reset }
})
