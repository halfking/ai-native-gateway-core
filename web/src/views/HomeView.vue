<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElAlert } from 'element-plus'
import { store } from '../store'
import { probeMaintainAvailable, probeMaintainPageReachable } from '../config/edition'
import SimpleOverviewView from './SimpleOverviewView.vue'
import { waitForAuthHydration } from '../router/authHydration'
import { decideGuestRedirectAction, MAINTAIN_HOME_PATH } from './homeView.guestRedirect'
import { useWorkMode } from '../composables/useWorkMode'
// 2026-12-17 首屏拆包：重入口视图按登录态按需加载
// （DashboardView 静态链会拉入 ECharts，不应进入入口块）。
const DashboardView = defineAsyncComponent(() => import('./DashboardView.vue'))
const LandingView = defineAsyncComponent(() => import('./LandingView.vue'))

const route = useRoute()
const router = useRouter()
const { isSimple } = useWorkMode()

const isLoggedIn = computed(() => !!(store.jwtToken || store.apiKey || store.userInfo))

// 2026-07-21: 根路径 /
//  - 未登录: redirect 到 ai-native-maintain 首页 (/maintain/home)
//  - 已登录: 专家模式 DashboardView；简易模式总览页（2026-11-17）
// 仅当 query.login=1 时（被 App.vue 触发）才内嵌 LandingView（用于弹登录框）。
const showLoginOverlay = computed(() => route.query.login === '1' || route.query.login === 'true')
const maintainUnavailable = ref(false)

// 未登录态先探测 Maintain；不可用时留在 Gateway 登录页，避免整页互踢。
//
// ★★ 2026-12-05（L347 轮·245 生产事故复盘）：**先等认证水合 settle，再判访客**。
//
//	★★ 原实现直接用 `isLoggedIn`（= jwtToken || apiKey || userInfo）⇒
//	★★ 冷启/整页加载瞬间 userInfo 必为 null（jwtToken 是内存态）⇒
//	★★ **已登录用户被判成访客** ⇒ 被整页弹到运维台（另一套前端、无内存态）
//	★★ ⇒ 视觉上「登录没生效」⇒ 245 上 Maestro 全量 flow 集体红在此。
//	★★ 路由守卫（router.ts beforeEach）本来就在等水合 ⇒ 只有这里漏了。
//
//	★ 判据本身抽成纯函数（./homeView.guestRedirect）⇒ 可单测；
//	★ 等待器复用路由守卫那一个（./router/authHydration）⇒ 口径同源。
onMounted(async () => {
  await waitForAuthHydration({
    snapshot: () => ({ authHydrated: store.authHydrated, userInfo: store.userInfo }),
  })
  const base = {
    authHydrated: store.authHydrated,
    isLoggedIn: isLoggedIn.value,
    showLoginOverlay: showLoginOverlay.value,
  }
  // ① 先判「要不要跳」：水合未 settle / 已登录 / 登录弹窗态 ⇒ 原地不动
  //   （顺带省掉访客以外的运维台探测请求）。
  const pre = decideGuestRedirectAction({ ...base, maintainAvailable: false })
  if (pre === 'wait' || pre === 'stay') return
  // ② 确实是访客 ⇒ 探测运维台可用性，再决定跳哪儿。
  //
  // ★ 2026-12-21（L451 轮 · 访客跳运维台红单根修）：★ **两个面都要探** ★
  //
  //	★ 原形态只探 **API 面**（probeMaintainAvailable ⇒ /maintain-api/healthz）
  //	  ⇒ ★ 答「可用」就跳 /maintain/home ⇒ ★ 但那是**页面面**
  //	  ⇒ ★ 两个面**可以一个通一个不通** ⇒ ★ 访客被弹到一个必然 503 的页面
  //	  ⇒ ★ 永远看不到登录弹窗 ⇒ ★ Maestro 01-public-guest 的 / 断言红。
  //	★ 211 生产实证（只读核对）：API 面 200；**直连容器端口**的页面面 503
  //	  （容器内没有 MAINTAIN_WEB_DIST ⇒ maintain_proxy.go 的 503 兜底页）；
  //	  经 nginx 的页面面 200 ⇒ ★ 边界在 nginx，而 Maestro 的 BASE_URL
  //	  正是 http://192.168.31.211:8781（**绕过 nginx**）★ ⇒ ★ 页面必须单独探。
  const available = await probeMaintainAvailable()
  const pageReachable = await probeMaintainPageReachable()
  const action = decideGuestRedirectAction({
    ...base,
    maintainAvailable: available,
    maintainPageReachable: pageReachable,
  })
  if (action === 'maintain') {
    if (typeof window !== 'undefined') {
      window.location.replace(MAINTAIN_HOME_PATH)
    }
    return
  }
  if (action === 'keep-login-page') {
    maintainUnavailable.value = true
    await router.replace({ path: '/', query: { login: '1' } })
  }
})
</script>

<template>
  <SimpleOverviewView v-if="isLoggedIn && isSimple" />
  <DashboardView v-else-if="isLoggedIn" />
  <template v-else>
    <el-alert
      v-if="maintainUnavailable"
      class="maintain-unavailable-alert"
      type="warning"
      :closable="false"
      title="运维平台暂时不可用，已保留在网关登录页。"
    />
    <LandingView />
  </template>
</template>