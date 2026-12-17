<script setup lang="ts">
/**
 * PluginMount.vue — 插件页 iframe 宿主（P2-4，docs/architecture/plugin-ui-runtime.md）。
 *
 * ## 职责
 *
 * 把插件静态产物（网关自己服务的 /plugins/<id>/<path>）嵌进壳路由
 * /plugins-host/<id>/<path>，并把插件页发来的 postMessage 请求接到壳的
 * 两个真源端口：
 *   - hyper:navigate-back → BackDispatcher.request('button')（单一返回仲裁）
 *   - hyper:set-title     → titleResolver.registerPageTitle（标题真源）
 *
 * ## 安全面（见 pluginIframeBridge.ts 头注释）
 *
 * 只接受 source === 本 iframe.contentWindow 且 origin === 本页 origin 的消息。
 */
import { onBeforeUnmount, onMounted, ref, watch, computed } from 'vue'
import { useRoute } from 'vue-router'
import { back } from '@/lib/shell/hyper/back'
import { titleResolver } from '@/lib/shell/hyper/title'
import { navigation } from '@/lib/shell/hyper/context'
import {
  buildBridgeAck,
  parseBridgeRequest,
  type PluginBridgeRequest,
} from '@/lib/shell/hyper/pluginIframeBridge'
import { reportError } from '@/utils/errorReporter'

const route = useRoute()

const pluginId = computed(() => String(route.params.pluginId ?? ''))
// pagePath 是 * 通配段，可能是 string 或 string[]；逐段编码后拼回。
const pagePath = computed(() => {
  const raw = route.params.pagePath
  const segs = Array.isArray(raw) ? raw : raw ? [raw] : []
  return segs.map((s) => encodeURIComponent(String(s))).join('/')
})

const src = computed(() => `/plugins/${encodeURIComponent(pluginId.value)}/${pagePath.value}`)

const frameRef = ref<HTMLIFrameElement | null>(null)
const bridgeError = ref<string | null>(null)
/** 稳定的页面 entry id：registerPageTitle 的 key（路由不变期内稳定）。 */
const entryId = computed(() => `plugin-host:${pluginId.value}:${pagePath.value}`)

function postAck(req: PluginBridgeRequest, ok: boolean, error?: string): void {
  const win = frameRef.value?.contentWindow
  if (!win) return
  win.postMessage(buildBridgeAck(req.requestId, ok, error), window.location.origin)
}

async function handleMessage(ev: MessageEvent): Promise<void> {
  if (ev.origin !== window.location.origin) return
  if (ev.source !== frameRef.value?.contentWindow) return
  const req = parseBridgeRequest(ev.data)
  if (!req) return

  switch (req.type) {
    case 'hyper:navigate-back': {
      try {
        const outcome = await back.request('button')
        const ok = outcome === 'navigated' || outcome === 'dismissed-overlay'
        postAck(req, ok, ok ? undefined : outcome)
      } catch (err) {
        reportError('[plugin-bridge] navigate-back failed', { pluginId: pluginId.value })
        postAck(req, false, err instanceof Error ? err.message : 'navigate-back-failed')
      }
      return
    }
    case 'hyper:set-title': {
      // 标题清洗（去标签/限长）由 titleResolver.sanitizeTitle 负责。
      const ok = titleResolver.registerPageTitle(entryId.value, {
        title: req.title,
        epoch: titleResolver.bumpEpoch(entryId.value),
      })
      postAck(req, ok, ok ? undefined : 'stale-epoch')
      return
    }
  }
}

onMounted(() => window.addEventListener('message', handleMessage))
onBeforeUnmount(() => {
  window.removeEventListener('message', handleMessage)
  // 离开宿主页：清掉该 entry 的标题登记，避免旧插件标题漏到别的页面。
  navigation.log(entryId.value, 'plugin-host:unmount', 'committed')
})

watch(src, () => {
  // src 变化 = 换了插件页：重置上一页的桥错误。
  bridgeError.value = null
})
</script>

<template>
  <div class="plugin-mount">
    <iframe
      ref="frameRef"
      class="plugin-mount__frame"
      :src="src"
      :title="`plugin-${pluginId}`"
    />
  </div>
</template>

<style scoped>
.plugin-mount {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
  width: 100%;
}
.plugin-mount__frame {
  flex: 1 1 auto;
  width: 100%;
  border: 0;
  background: transparent;
}
</style>
