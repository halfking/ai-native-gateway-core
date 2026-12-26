<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Menu } from '@element-plus/icons-vue'
import { store, clearAll, clearJwt, clearMustChangePasswordFlag, isSuperAdmin as checkSuperAdmin, isPlatformOpsView as checkPlatformOps, markAuthHydrated, setJwtToken, setUserInfo, authBearer, userInfoFromAuthMe } from './store'
import { logout as apiLogout } from './api/auth'
import { throttledFetch, isMaintenanceEnvelopeCode, envelopeCodeOfObject } from './api/_core'
import { getAuthMe } from './api/admin'
import LoginModal from './components/LoginModal.vue'
import ChangePasswordDialog from './components/ChangePasswordDialog.vue'
import UserInfoDialog from './components/UserInfoDialog.vue'
import LanguageSelector from './components/LanguageSelector.vue'
import ThemeToggle from './components/ThemeToggle.vue'
import IaPreviewSidebar from './components/shell/IaPreviewSidebar.vue'
import AppTopbar from './components/shell/AppTopbar.vue'
// 2026-10-15 r1033：流量数据地平线告示（前一代 v1 停更横幅已退役）——
// 判据基于 session_turns 新鲜度 × hub 流量信号，全局横幅，且取不到时
// 也要显示（见 composable 的三态说明）。
import DataHorizonBanner from './components/shell/DataHorizonBanner.vue'
import { refreshDataHorizon } from './composables/useDataHorizon'
import { useIaPreview, syncIaPreviewFromLocation } from './composables/useIaPreview'
import { fetchSystemTimezone } from './utils/systemTimezone'
// 2026-10-05 部署序号更新提示（docs/UI规范/18 §4 / §10.3 步骤 4）：
// 桌面侧只接 deploy-seq 检查 + 非阻塞提示条，不接 SW。
import DeploySeqUpdateBanner from './components/shell/DeploySeqUpdateBanner.vue'
import { useDeploySeqUpdate } from './composables/useDeploySeqUpdate'
// 2026-09-13 方案 §4.4：移动端抽屉导航，与 AppTopbar 汉堡按钮共享开关状态
import AppNavDrawer from './components/ui/AppNavDrawer.vue'
import { useBreakpoint } from './composables/useBreakpoint'
// 2026-10-04 Hyper 移动端（docs/UI规范/00 §5.2 · H2）：compact 档的底栏与账户面板。
import AppBottomNav from './components/shell/AppBottomNav.vue'
import AppAccountSheet from './components/shell/AppAccountSheet.vue'
import { useWindowClass, getWindowClass } from './composables/useWindowClass'
import { installHyper, navigation, type NavigationScope } from './lib/shell/hyper'
import { navDrawerOpen } from './composables/useAppNav'
import { currentTheme, detectTheme, logoSrc } from './theme'
import { SITE_LOGO_SIZE, SITE_TITLE_LINE_ONE } from './config/brand'
import { useLoginModal } from './composables/useLoginModal'
import { onMaintainAvailabilityChange, probeMaintainAvailable, probeMaintainPageReachable } from './config/edition'
import { loadCredentialLabels, clearCredentialLabels } from './composables/useCredentialLabels'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const { isCompact } = useWindowClass()
const accountSheetOpen = ref(false)
const shellHealth = ref<'ok' | 'down' | 'unknown'>('unknown')
const { showLoginModal, openLogin, closeLogin } = useLoginModal()
const deploySeqUpdate = useDeploySeqUpdate()
const showChangePassword = ref(false)
const showUserInfo = ref(false)
const passwordSuccessMessage = ref('')
const mustChangePassword = computed(() => !!store.jwtToken && !!store.userInfo?.must_change_password)

// 2026-07-09: isHydrating 防止页面在 auth probe 完成前误判为未登录。
// 与 store.authHydrated 配合：App.vue onMounted 触发 /api/auth/me，settle 后翻为 true。
const isHydrating = computed(() => !store.authHydrated)

// The tenant editor owns destructive dialogs and asynchronous tenant-scoped forms.
const tenantEditorKey = computed(() => route.meta.requiresTenantManage && typeof route.params.tenantId === 'string'
  ? route.params.tenantId : undefined)
const isLoggedIn = computed(() => !!(store.jwtToken || store.apiKey || store.userInfo))
const brandLogo = ref(logoSrc(detectTheme()))
const logoObserver = typeof MutationObserver !== 'undefined'
  ? new MutationObserver(() => { brandLogo.value = logoSrc(currentTheme()) })
  : null
let stopMaintainAvailabilityWatch: (() => void) | null = null

onMounted(async () => {
  // Hyper 运行时装配（docs/UI规范/00 §5.2）。
  //
  // hyperActive 只在「壳内或 compact」为真：**桌面必须传 false** ——
  // 桌面走浏览器原生历史与现状顶栏，Hyper 的 entry 链与 Esc 仲裁都不该介入，
  // 那是桌面零回归红线（installHyper 内部据此不挂路由适配器与持久化）。
  //
  // scope 用于导航历史隔离：换账号/换服务端会清空历史，避免看到上一个人的
  // 标题与筛选。此处暂用稳定的部署标识占位，接入真实 serverId 是 H6 的事。
  const scope: NavigationScope = {
    serverId: window.location.origin,
    accountId: String(store.userInfo?.id ?? 'anonymous'),
  }
  const install = () =>
    installHyper(router, {
      scope,
      // 每次按当前档重算：窗口从桌面缩到 compact（分屏 / 折叠展开 / 旋转）时
      // 要能补上 Hyper。installHyper 内部的 routerHookInstalled 守卫保证
      // 重复调用不会重复注册路由钩子。
      hyperActive: isCompact.value,
      getWindowClass: () => getWindowClass(),
      translate: (key) => t(key),
    }).catch(() => {
      // Hyper 是增强层，装配失败不得让控制台打不开
    })
  void install()
  // 已知限制（本轮不实现）：compact → 桌面时**不拆卸**路由适配器，
  // 只停止新的 Hyper 行为。拆卸需要重放/合并 entry 链，收益低于风险。
  // 影响仅是桌面下仍会记录导航条目（sessionStorage），不改变任何可见行为。
  watch(isCompact, () => { void install() })

  // 非关键壳层请求延后到认证水合之后（空闲档），避免与首屏关键接口
  // （/api/auth/me、路由守卫、页面数据）抢同源并发槽。
  const scheduleShellBackground = () => {
    const run = () => {
      // 2026-11-20 时区设置轮：拉系统时区（system.timezone）注入全局状态，
      // datetime.ts 格式化面与 kxDatePresets/boardTimeRange 日切面按它解释。
      // 失败静默回退浏览器本地时区，不阻塞挂载。
      void fetchSystemTimezone()
      // 部署序号检查（UI规范 18 §4）：首查延迟晚于首屏落地，检查失败不打断页面。
      // 三态（登录/游客/hydrating）都检查——停在登录页的设备也该收到更新提示。
      deploySeqUpdate.start()
    }
    const ric = (window as unknown as { requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number }).requestIdleCallback
    if (typeof ric === 'function') {
      ric(run, { timeout: 1500 })
    } else {
      window.setTimeout(run, 0)
    }
  }
  brandLogo.value = logoSrc(detectTheme())
  logoObserver?.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  // 2026-07-10: Auth hydration — probe /api/auth/me if JWT not already in localStorage.
  try {
    if (!store.jwtToken && !store.apiKey) {
      try {
        const me = await getAuthMe()
        const meAny = me as any
        // 2026-10-23 修正：旧判据直接读 `meAny.id` / `meAny.username`，
        // 而 `/api/auth/me` 的**现行**响应把用户嵌在 `.user` 下
        // （实测 245 生产：`{"access_token":…,"user":{"id":41,…}}`）⇒
        // 恒判「形状异常」⇒ 落进下面的 `clearJwt()` ⇒ **每次冷启都被登出**
        // （/live 等 requiresAuth 路由当场把用户弹回登录页）。
        // 身份口径改与 setUserInfo 同源（userInfoFromAuthMe 同时认嵌套与扁平两种形态）。
        const user = userInfoFromAuthMe(me)
        if (!user) {
          // 仍要把**维护信封的 code** 带走：否则本 throw 出来的裸 Error 没有 code，
          // `isMaintenanceEnvelopeCode(undefined)` 恒 false ⇒ 维护窗口照样清状态。
          // （这就是 2026-10-22 那次修正没关掉的那半扇门。）
          throw Object.assign(new Error('unexpected /api/auth/me payload shape'), {
            status: 200,
            code: envelopeCodeOfObject(me),
          })
        }
        if (meAny?.access_token) {
          setJwtToken(meAny.access_token)
        }
        setUserInfo(user)
      } catch (e) {
        // 2026-10-22 审计修正：旧实现对**任何**失败都 clearJwt() ⇒ 清掉
        //   userInfo + localStorage ⇒ 维护窗口/断网/5xx 都把用户踢回登录页
        //   （移动端同一处缺陷 web-mobile/src/stores/auth.ts 已在本轮修）。
        //   瞬时故障（维护态信封 / 断网 / 5xx）**不清任何状态**：
        //   HttpOnly 会话 cookie 还在，服务端恢复后下一次冷启水合即可自愈。
        const err = e as { status?: unknown; code?: unknown }
        const status = err?.status
        const code = err?.code
        // ★ 2026-10-22 R107 轮（12h 审计）：判据从内联表达式提成**导出函数**
        //   `isMaintenanceEnvelopeCode`（./api/_core）——
        //   原内联判据在 .vue 的 setup 体里 ⇒ **桌面端这条决策逻辑没有任何测试
        //   覆盖**（envelope_code.test.ts 只测了 code 的**提取**）
        //   ⇒ 改坏它测试套件仍然全绿，而症状就是「维护窗口把用户踢回登录页」。
        //   ⇒ 口径与移动端 web-mobile/src/api/client.ts 的 isMaintenanceMode 一致。
        const maintenance = isMaintenanceEnvelopeCode(code)
        const transient =
          status === 0 || (typeof status === 'number' && status >= 500 && status !== 501)
        if (!maintenance && !transient) clearJwt()
      }
    }
  } finally {
    markAuthHydrated()
  }

  scheduleShellBackground()
  void probeMaintainAvailable()
  // 保留 maintain 可用性订阅入口以便未来 topbar 内 onUnmounted 正确清理。
  // 当前无回调（topbar 自取），不会泄漏 — onMaintainAvailabilityChange 在静态模块层仅保留全局 listener。
  stopMaintainAvailabilityWatch?.()
  stopMaintainAvailabilityWatch = onMaintainAvailabilityChange(() => { /* noop */ })
})

onUnmounted(() => {
  logoObserver?.disconnect()
  stopMaintainAvailabilityWatch?.()
  stopMaintainAvailabilityWatch = null
})

const versionInfo = ref<{
  version?: string
  git_sha?: string
  build_date?: string
  build_seq?: number
}>({})

async function loadVersion() {
  if (!isLoggedIn.value) return
  const token = authBearer()
  try {
    const resp = await throttledFetch('/api/system/version', {
      headers: token ? { Authorization: `Bearer ${token}` } : {},
      credentials: 'same-origin',
    })
    // /api/system/version is a public display endpoint. A 401 here must not
    // wipe the session or bounce a request-detail deep link to the overview.
    if (resp.status === 401) return
    if (resp.ok) {
      versionInfo.value = await resp.json()
    }
  } catch {
    // ignore — version display is non-critical
  }
}

watch(
  [isLoggedIn, () => store.authHydrated],
  ([loggedIn, hydrated]) => {
    // 等认证水合完成再取版本号：冷启时 JWT 尚未注入，提前请求会 401 被忽略，
    // 且与 /api/auth/me 抢并发槽。
    if (loggedIn) {
      closeLogin()
      if (hydrated) {
        void loadVersion()
        // This endpoint requires credentials. A guest 401 must not survive a fresh login.
        void refreshDataHorizon()
      }
    }
  },
  { immediate: true },
)

watch(
  mustChangePassword,
  (required) => {
    if (required) {
      passwordSuccessMessage.value = ''
      showChangePassword.value = true
    }
  },
  { immediate: true },
)

// 2026-08-23 (凭据显示) : 全局加载凭据名称缓存。selfcheck/stream/节点矩阵
// 等视图通过 useCredentialLabels 共享这份缓存，避免子组件各自拉取。
// 登出时必须清空，否则下一位用户（尤其跨租户）会在 TTL 内看到上一
// 用户的凭据标签——这是跨租户信息泄露。
watch([isLoggedIn, () => store.authHydrated], ([loggedIn, hydrated]) => {
  if (loggedIn) {
    // 非关键全局缓存：等认证水合完成后再拉，避免冷启抢首屏并发槽。
    if (hydrated) void loadCredentialLabels()
  } else {
    clearCredentialLabels()
  }
}, { immediate: true })

// 2026-09-13 方案 §4.4 P1c：访客壳 <768px 收纳为汉堡 + AppNavDrawer。
// guest-nav 桌面态（>=768）不动；断点用 isTablet(>=768) 而非 isMobile(<1024)。
const { isTablet, isMobile } = useBreakpoint()
const { isNextIa } = useIaPreview()

// URL ?ia= 在任意页切换时立即覆盖并写入 localStorage（与 theme 同构）
watch(
  () => route.query.ia,
  () => {
    syncIaPreviewFromLocation()
  },
)


// 现有 guest-nav 的 6 个静态链接数组化（抽屉数据源）
const guestNavLinks = [
  { labelKey: 'landing.navDownload', href: '/customer/update-activate' },
  { labelKey: 'landing.navSetup', href: '/bootstrap' },
  { labelKey: 'landing.navActivate', href: '/customer/update-activate' },
  { labelKey: 'landing.navLicense', href: '/customer/update-activate' },
  { labelKey: 'landing.navAgreement', href: '/customer/update-activate' },
  { labelKey: 'landing.navSupport', href: '/customer/update-activate' },
]

watch(
  () => route.query.login,
  (login) => {
    if (login && !isLoggedIn.value) openLogin()
  },
  { immediate: true },
)

async function logout() {
  try {
    await apiLogout()
  } catch {
    /* ignore */
  }
  clearAll()
  markAuthHydrated() // 2026-07-09: 登出后保持 hydrated=true，下一次 mount 才会重新探测
  // Maintain 未部署时留在 Gateway 登录页，不能停留在已清空认证态的受保护页面。
  //
  // ★ 2026-12-21（L451 轮 · 访客跳运维台红单根修）：★ **两个面都要探** ★
  //
  //	★ 原形态只探 **API 面**（probeMaintainAvailable）⇒ ★ 答「可用」就跳
  //	  /maintain/home ⇒ ★ 但那是**页面面** ⇒ ★ 两个面**可以一个通一个不通**
  //	  ⇒ ★ 登出后被弹到一个必然 503 的页面（「运维平台暂时不可用」）
  //	  ⇒ ★ 登出者看不到登录弹窗 ⇒ ★ 无法重新登录。
  //	★ 211 生产实证（只读核对）：API 面 200；直连容器端口的页面面 503
  //	  （容器内没有 MAINTAIN_WEB_DIST）；经 nginx 的页面面 200。
  //	★ 口径与 HomeView 的访客跳转**同源**：页面面必须**显式**可达才跳。
  if (typeof window !== 'undefined') {
    const [apiOk, pageOk] = await Promise.all([
      probeMaintainAvailable(),
      probeMaintainPageReachable(),
    ])
    if (apiOk && pageOk) {
      window.location.replace('/maintain/home')
    } else {
      await router.replace({ path: '/', query: { login: '1' } })
    }
  }
}

function openUserInfo() {
  showUserInfo.value = true
}

function openChangePassword() {
  passwordSuccessMessage.value = ''
  showChangePassword.value = true
}

async function handleChangePasswordSuccess() {
  clearMustChangePasswordFlag()
  showChangePassword.value = false
  // B4 (2026-09-22): the backend revokes every token issued before the
  // password change, so the current session is dead anyway — log out and
  // route to the login page instead of pretending to stay signed in.
  // (The success banner only renders in the logged-in shell, so it is
  // intentionally skipped here.)
  await logout()
}
</script>

<template>
  <!--
    2026-07-21: 三态渲染 — hydrating / logged-in / guest.
    - isHydrating=true 时显示加载中
    - 已登录态：顶部水平菜单（AppTopbar）+ 业务页（RouterView，业务页内部保持原貌）
    - 未登录态：保持原 LifecycleShell / LandingView 体系
    - 老板："其它页面风格保持不变" → 业务页 (DashboardView 等) 不动，只换外壳
  -->
  <div v-if="isHydrating" class="auth-loading">
    <div class="auth-loading-spinner" />
    <div class="auth-loading-text">{{ t('login.checking') || '正在检测登录状态…' }}</div>
  </div>
  <div v-else-if="isLoggedIn" class="app-layout app-layout--topbar">
    <AppTopbar
      :version-info="versionInfo"
      @user-info="openUserInfo"
      @change-password="openChangePassword"
      @logout="logout"
    />
    <DataHorizonBanner />
    <div class="app-body" :class="{ 'app-body--ia-next': isNextIa }">
    <IaPreviewSidebar v-if="isNextIa && !isMobile" />
    <main class="main-content">
      <div v-if="passwordSuccessMessage" class="main-banner">
        <div class="alert alert-success header-alert">{{ passwordSuccessMessage }}</div>
      </div>
      <section class="main-body" :class="{ 'main-body--fill': route.meta.fillViewport }">
        <!--
          路由转场（docs/UI规范/12 §7）：compact 顶级目的地切换 fade 160ms；
          medium+ 用 page-none —— 该名字刻意没有任何 CSS 规则，Transition 无匹配
          样式时瞬时完成。租户切换需要销毁旧表单、对话框和在途读取的目标实例。
        -->
        <RouterView v-slot="{ Component }">
          <Transition :name="isCompact ? 'page-fade' : 'page-none'" mode="out-in">
            <component :is="Component" :key="isCompact ? route.path : tenantEditorKey" />
          </Transition>
        </RouterView>
      </section>
    </main>
    </div>
    <!-- 移动导航抽屉挂载点（Teleport 到 body；遮罩 z-index 对齐既有弹层约定） -->
    <AppNavDrawer />

    <!--
      Hyper compact 壳（docs/UI规范/02 §3–§5）。
      AppBottomNav 内部 v-if="isCompact"，medium 及以上不渲染 —— 桌面 DOM 零变化。
      它的「更多」复用既有 navDrawerOpen，与 AppTopbar 汉堡同语义。
    -->
    <AppBottomNav
      @navigate="(item) => router.push(item.path)"
      @more="navDrawerOpen = true"
    />

    <!--
      账户面板：compact 上的系统设置唯一入口。
      桌面不渲染它 —— 桌面继续用 AppTopbar 的专业下拉（规范 02 §5 末句）。
    -->
    <AppAccountSheet
      v-if="isCompact"
      v-model="accountSheetOpen"
      :health="shellHealth"
      @logout="logout"
      @help="router.push('/examples')"
      @open-admin="router.push('/admin/users')"
    />
  </div>
  <div v-else class="guest-layout">
    <header class="guest-header">
      <a href="/" class="guest-brand" :aria-label="t('app.brand.siteTitle')">
        <img
          :src="brandLogo"
          :width="SITE_LOGO_SIZE"
          :height="SITE_LOGO_SIZE"
          :alt="t('app.brand.alt')"
          class="guest-brand-img"
        />
        <span class="guest-brand-text">
          <span>{{ SITE_TITLE_LINE_ONE }}</span>
          <span>{{ t('app.brand.siteTitleLineTwo') }}</span>
        </span>
      </a>
      <button
        v-if="!isTablet"
        type="button"
        class="btn btn-ghost btn-sm guest-hamburger"
        :aria-label="t('landing.guestNavAria')"
        aria-haspopup="dialog"
        @click="navDrawerOpen = true"
      ><Menu /></button>
      <nav v-else class="guest-nav" :aria-label="t('landing.guestNavAria') || '产品导航'">
        <a href="/customer/update-activate">{{ t('landing.navDownload') }}</a>
        <a href="/bootstrap">{{ t('landing.navSetup') || '安装激活' }}</a>
        <a href="/customer/update-activate">{{ t('landing.navActivate') }}</a>
        <a href="/customer/update-activate">{{ t('landing.navLicense') }}</a>
        <a href="/customer/update-activate">{{ t('landing.navAgreement') }}</a>
        <a href="/customer/update-activate">{{ t('landing.navSupport') }}</a>
      </nav>
      <div class="guest-header-right">
        <ThemeToggle />
        <LanguageSelector />
        <button type="button" class="btn btn-primary btn-sm guest-login-btn" @click="openLogin">{{ t('login.submit') }}</button>
      </div>
    </header>
    <main class="guest-main">
      <RouterView />
    </main>
    <AppNavDrawer :guest-links="guestNavLinks" />
    <LoginModal v-model="showLoginModal" />
  </div>
  <ChangePasswordDialog v-model="showChangePassword" :forced="mustChangePassword" @success="handleChangePasswordSuccess" />
  <UserInfoDialog v-model="showUserInfo" />
  <!-- 部署序号更新提示条（fixed 悬浮，不参与布局流；三态布局共用一个实例） -->
  <DeploySeqUpdateBanner />
</template>

<style scoped>

.app-body {
  display: flex;
  align-items: stretch;
  min-height: 0;
  flex: 1;
}
.app-body--ia-next .main-content {
  flex: 1;
  min-width: 0;
}

.app-layout--topbar .app-body {
  flex: 1 1 auto;
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}
.app-layout--topbar .app-body .main-content {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
}

.app-layout {
  display: flex;
  flex-direction: column;
  min-height: 100vh;
}

/*
 * compact 路由转场（docs/UI规范/12 §7，2026-10-05）。
 * 只动 opacity（GPU 合成，禁 layout 属性）；160ms 与 web-mobile 的 page-fade 对齐。
 * scoped 样式能命中子组件根节点（Vue 给子根挂父 scope 属性），Transition 类
 * 恰好作用在子组件根上，所以这里匹配。page-none 刻意不定义 —— 见模板注释。
 * prefers-reduced-motion 下转场取消（12 §4 契约）。
 */
.page-fade-enter-active,
.page-fade-leave-active {
  transition: opacity 160ms var(--kx-motion-ease-out);
}
.page-fade-enter-from,
.page-fade-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .page-fade-enter-active,
  .page-fade-leave-active {
    transition: none;
  }
}

/* 2026-07-09: 首次进入时的 auth 探测加载中状态 */
.auth-loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  height: 100vh;
  height: 100dvh;
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: 13px;
}
.auth-loading-spinner {
  width: 32px;
  height: 32px;
  border: 3px solid var(--border);
  border-top-color: var(--accent);
  border-radius: 50%;
  animation: auth-spin 0.8s linear infinite;
  margin-bottom: 12px;
}
.auth-loading-text {
  letter-spacing: 0.05em;
}
@keyframes auth-spin {
  to { transform: rotate(360deg); }
}

.app-layout {
  display: flex;
  flex-direction: column;
  height: 100vh;
  height: 100dvh;
  overflow: hidden;
}

/* 2026-07-21: topbar 模式下，.app-layout 改为纵向 flex（topbar 在上 + main-content 在下）。
 * overflow 必须 visible，否则绝对定位二级下拉会被裁切成「窄条内滚动」。
 * 滚动约束下放到 .main-content / .main-body。 */
.app-layout--topbar {
  flex-direction: column;
  overflow: visible;
  --app-topbar-h: 64px;
}
.app-layout--topbar .main-content {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  border-inline-start: 0;
  overflow: hidden;
}

.header-alert {
  margin: 0;
  padding: 4px 8px;
  font-size: 12px;
}

/* 2026-09-12: 删除 2026-07-21 topbar 迁移后遗留的整套 sidebar 死样式
 * (.sidebar / .sidebar-* / .nav-* / .toggle-icon / .user-name / .version-tag 等约 350 行，
 * 模板已无对应元素；连带清理 640px 媒体查询中的 .main-header 系列)。 */

.main-content {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.main-banner {
  padding: 8px 24px 0;
}

.main-body {
  flex: 1;
  overflow-y: auto;
  padding: 24px;
}

.guest-layout {
  display: flex;
  flex-direction: column;
  min-height: 100vh;
  min-height: 100dvh;
  width: 100%;
  background: var(--bg);
}

.guest-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 14px clamp(20px, 4vw, 48px);
  border-bottom: 1px solid var(--border);
  background: var(--sidebar);
  position: sticky;
  top: 0;
  z-index: 10;
  width: 100%;
  box-sizing: border-box;
}

.guest-nav {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  flex: 1;
  min-width: 0;
  margin-inline-start: 12px;
}

/* 2026-09-13 P1c：访客壳汉堡按钮（仅 <768 由 v-if 渲染），触摸目标 44px */
.guest-hamburger {
  flex-shrink: 0;
  min-width: 44px;
  min-height: 44px;
  padding: 8px 12px;
  font-size: 16px;
  line-height: 1;
}

.guest-nav a {
  color: var(--muted);
  font-size: 13px;
  font-weight: 600;
  text-decoration: none;
  white-space: nowrap;
  transition: color 0.15s var(--kx-motion-ease-out);
}

.guest-nav a:hover {
  color: var(--accent-h);
}

.guest-brand {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  font-weight: 700;
  color: var(--text);
  text-decoration: none;
  cursor: pointer;
}

.guest-brand-img {
  display: block;
  width: 60px;
  height: 60px;
  object-fit: contain;
  border-radius: 12px;
  flex-shrink: 0;
}

.guest-brand-text {
  display: inline-flex;
  flex-direction: column;
  gap: 1px;
  font-size: 13px;
  font-weight: 700;
  line-height: 1.2;
  letter-spacing: 0;
  color: var(--text);
  max-width: min(52vw, 420px);
}

.guest-header-right {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-shrink: 0;
  margin-left: auto;
}

.guest-login-btn {
  flex-shrink: 0;
}

.guest-main {
  flex: 1;
  overflow-y: auto;
  width: 100%;
}

@media (max-width: 640px) {
  .main-body {
    padding: 12px;
  }

  .guest-header {
    padding: 12px 16px;
    flex-wrap: wrap;
  }

  .guest-nav {
    order: 3;
    width: 100%;
    margin: 4px 0 0;
    gap: 8px 12px;
  }
}

/* fillViewport 路由（用量趋势等）铺满主区，不再套 24px 内边距。
   2026-11-23：overflow hidden → overflow-y auto。
   用量趋势页改为「所有列表完整展开、页面级滚动」，滚动责任上移到本层：
   页面自身（.ute）不再持有滚动容器 ⇒ 表格/排行榜都能整段铺开，
   而「全屏铺满」的效果（内容不满一屏时仍占满主区）由 .ute 的 min-height:100% 承担。 */
.main-body.main-body--fill {
  padding: 0;
  overflow-y: auto;
  overflow-x: hidden;
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
}
</style>
