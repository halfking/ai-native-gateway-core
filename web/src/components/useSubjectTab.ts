import { ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'

// Keep browser history and links back from children on the current section.
export function useSubjectTab<const T extends string>(tabs: readonly T[], fallback: T) {
  const route = useRoute()
  const router = useRouter()
  function read(): T {
    const tab = route.query?.tab
    return typeof tab === 'string' && tabs.includes(tab as T) ? tab as T : fallback
  }
  const activeTab = ref<T>(read())
  watch(() => [route.path, route.query?.tab], () => { activeTab.value = read() })
  function choose(tab: T) {
    activeTab.value = tab
    if (route.query && route.query.tab !== tab) {
      void router.replace({ query: { ...route.query, tab } })
    }
  }
  return { activeTab, choose }
}
