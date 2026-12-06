import { execSync } from 'child_process'
import { defineConfig, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import path from 'path'

// ── 部署序号构建期注入（UI规范 18 §3 / §10.3 步骤 4）──────────────────
// 取值优先级：LLMGW_DEPLOY_SEQ（deploy-local.sh 在 build_frontend 时从
// version.json 透传的 build_seq，接既有 bump-version 管线，不新造序号源）
// → BUILD_SEQ → git 短 SHA → 'unknown'（运行期界面按「不可判定」展示）。
// web-mobile/vite.config.ts 有同形实现（两项目独立 npm 包，无共享包目标）。
function resolveDeploySeq(): { seq: string; src: 'build-seq' | 'git-sha' | 'unknown' } {
  const explicit = process.env.LLMGW_DEPLOY_SEQ
  if (explicit) return { seq: explicit, src: 'build-seq' }
  const buildSeq = process.env.BUILD_SEQ
  if (buildSeq) return { seq: buildSeq, src: 'build-seq' }
  try {
    const sha = execSync('git rev-parse --short=8 HEAD', {
      stdio: ['ignore', 'pipe', 'ignore'],
    })
      .toString()
      .trim()
    if (sha) return { seq: sha, src: 'git-sha' }
  } catch {
    /* 无 git 可用 —— 落 unknown */
  }
  return { seq: 'unknown', src: 'unknown' }
}

function llmgwDeploySeq(): Plugin {
  const apply = (html: string): string => {
    const { seq, src } = resolveDeploySeq()
    return html.replace('__LLMGW_DEPLOY_SEQ__', seq).replace('__LLMGW_DEPLOY_SEQ_SRC__', src)
  }
  return {
    name: 'llmgw-deploy-seq',
    transformIndexHtml(html) {
      return apply(html)
    },
  }
}

// vite.config.ts — extended with vitest `test` field (v6.0 audit T11, 2026-06-22)
// Vitest 1.x auto-detects a `test` field in vite.config.ts, so we keep
// one config file instead of duplicating plugin/env across vite.config.ts
// and vitest.config.ts. This also means `vite build` and `vitest run`
// share the same plugin list (vue), avoiding drift.
export default defineConfig({
  // 2026-12-06: base路径已移除，StaticHandler挂载在'/'处理所有静态资源
  plugins: [vue(), llmgwDeploySeq()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  define: {
    // 2026-07-03: Enable vue-i18n JIT compilation in production
    // DO NOT set __INTLIFY_DROP_MESSAGE_COMPILER__ to true when using JIT mode
    __INTLIFY_JIT_COMPILATION__: true,
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    reportCompressedSize: false,
    // 2026-09-07: echarts (gzip > 500 kB) and the route manifest push the
    // legacy 500 kB warning limit on every build. The main entry chunk is
    // dominated by __vite__mapDeps — a flat array of lazy-chunk filenames
    // emitted by Rollup; real code is already code-split into vue/element/
    // echarts/chart/i18n vendor chunks and per-route lazy chunks. Raise the
    // warning limit to 1500 kB so deploy logs stay actionable instead of
    // always red. Split echarts into its own chunk so pages that don't
    // render charts (admin tables, login, settings) never load it.
    chunkSizeWarningLimit: 1500,
    rollupOptions: {
      maxParallelFileOps: 128,
      output: {
        manualChunks: {
          // Split vendor libraries into separate chunks to improve caching
          'vue-vendor': ['vue', 'vue-router'],
          'element-vendor': ['element-plus', '@element-plus/icons-vue'],
          'i18n-vendor': ['vue-i18n'],
          'chart-vendor': ['chart.js'],
          'echarts-vendor': ['echarts', 'vue-chartjs'],
        },
      },
    },
  },
  server: {
    port: 5780,
    proxy: (() => {
      // 2026-10-03：本地实测目标端口是 8782（compose 里 gateway-v2 映射），
      // 而 8781 已经没有进程在跑。默认值保持 8781 不动（不破坏既有工作流），
      // 需要对着实际在跑的那个网关做页面审计时用
      // GATEWAY_API_TARGET=http://localhost:8782 npm run dev 覆盖。
      const API = process.env.GATEWAY_API_TARGET || 'http://localhost:8781'
      // 本地 8782 的 ADMIN_PASSWORD 为空 → POST /api/auth/token 登录不可用
      // （见 docs/06-deployment/01-environments/local-8782-env-state-20260905.md §3）。
      // 需要逐页审计时，把自签的 admin JWT 放进这个环境变量，由 dev 代理注入
      // Authorization 头 —— 浏览器侧不需要、也不应该出现任何凭据。
      // 不设这个变量时代理行为与从前完全一致。
      const DEV_TOKEN = process.env.GATEWAY_DEV_AUTH_TOKEN
      const auth = DEV_TOKEN
        ? { headers: { Authorization: `Bearer ${DEV_TOKEN}` } }
        : {}

      // 本地 8782 处于「未激活」态（/api/system/bootstrap/status → activated:false），
      // 于是 router 的 bootstrap 门把每一个业务页都重定向到 /bootstrap，页面根本
      // 到不了。逐页审计需要绕过这道门。
      //
      // 做法：只在 dev 代理层把这个状态端点覆写成已激活。好处是——不动后端真实
      // 状态、不动浏览器 localStorage，而且走的是应用自己的分支：门读到
      // activated:true 后会自己写下 llmgw_activated='1'，后续导航不再打这个端点。
      // 显式 opt-in（GATEWAY_ASSUME_ACTIVATED=1），默认不启用。
      const ASSUME_ACTIVATED = process.env.GATEWAY_ASSUME_ACTIVATED === '1'
      const bootstrapStatusOverride = {
        '/api/system/bootstrap/status': {
          target: API,
          changeOrigin: true,
          ...auth,
          configure(proxy: any) {
            proxy.on('proxyReq', (proxyReq: any) => {
              proxyReq.setHeader('X-GW-Audit-Assume-Activated', '1')
            })
          },
          bypass(_req: any, res: any) {
            res.setHeader('Content-Type', 'application/json')
            res.end(JSON.stringify({ activated: true, registered: true, admin_bootstrap_required: false }))
          },
        },
      }

      return {
        // ★ 顺序要紧：vite 代理按对象键顺序做**前缀**匹配，先命中先处理。
        // 具体的 /api/system/bootstrap/status 必须排在通用的 /api 之前，
        // 否则会被 /api 吃掉，覆写静默失效（实测过一次）。
        ...(ASSUME_ACTIVATED ? bootstrapStatusOverride : {}),
        // 2026-07-09: rewrite cookie Domain so Set-Cookie from `localhost:8781`
        // is accepted by the browser running on `127.0.0.1:5783` (and vice versa).
        // Without this, dev-mode SPA can call /api/* but the auth cookie never
        // sticks, so the browser stays "logged out" even after a successful login.
        '/api': { target: API, changeOrigin: true, cookieDomainRewrite: { '*': '127.0.0.1' }, ...auth },
        '/v1': { target: API, changeOrigin: true, cookieDomainRewrite: { '*': '127.0.0.1' } },
        '/healthz': { target: API, changeOrigin: true, cookieDomainRewrite: { '*': '127.0.0.1' } },
        // 2026-10-03：SystemStatusIndicator 会并发打 /healthz 与 /readyz。
        // /readyz 原来不在白名单里，请求落到 vite 自身 → 返回 index.html →
        // 前端 JSON.parse('<!DOCTYPE ...') 抛错，页面控制台常驻一条 error，
        // 且 readiness 面板永远拿不到 DB/Redis 状态。
        '/readyz': { target: API, changeOrigin: true, cookieDomainRewrite: { '*': '127.0.0.1' } },
        '/maintain-api': {
          target: 'http://127.0.0.1:8082',
          changeOrigin: true,
          rewrite: (p) => p.replace(/^\/maintain-api/, '/maintain-api'),
        },
        '/artifacts': { target: 'http://127.0.0.1:8082', changeOrigin: true },
      }
    })(),
  },
  // @ts-ignore - vitest config is valid but not in vite's types
  test: {
    globals: true,
    environment: 'jsdom',
    // 2026-09-13: jsdom lacks window.matchMedia; stub it globally for
    // useBreakpoint / theme detection tests (see src/test/setup.ts).
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.{test,spec}.ts'],
    exclude: ['node_modules/**', 'dist/**'],

    // 2026-10-04: 全局 20s，取代散在各 describe 上的 32 处 `{ timeout: 20_000 }`
    // 声明作为**兜底**（那 32 处仍保留，与既有风格一致，不算冗余）。
    //
    // 为什么需要兜底：mount 型视图测试的实耗会被并发放大。实测
    // `requestFilterOptions.silentcatch.test.ts` 隔离跑 8.27s / 6 全过，全量
    // 187 文件并发下同一条 it 跑到 20176ms —— 放大 >2.5×。而该文件在改动前
    // **本就已经**有 `{ timeout: 20_000 }`，仍超时。这条反例说明「逐个文件补
    // 声明」是打到不着的：漏声明的文件照样翻车，全局兜底才收得住。
    //
    // 数值取 20_000 而非更大：既有 32 处声明全是这个值，全局与它们保持一致，
    // 免得出现「显式 20s / 隐式 30s」两套口径。没有测试依赖更短的默认值
    // （核过：无 it/test 第三参数、无 hook 级 timeout、无 vi.setConfig、
    // CI 走 verify.sh → pnpm test → `vitest run`，无 CLI 侧覆盖），
    // 所以抬高默认值不会掩盖任何靠超时行为吃饭的断言。
    //
    // 代价（如实记）：真挂起从 5s 才报红变成 20s 才报红，单条多等 15s。
    // 用 15s 换掉「宿主高负载下随机翻车」这个更糟的失败形态，是划算的；
    // 但**这仍是缓解不是根治** —— 根因是 187 个 jsdom 环境累计占用
    // 39–46% 的 tracked time，叠加共享宿主 CPU 争抢（实测 load1 峰值 236 /
    // 16 核）。要根治得动 pool 隔离策略，那会改全部 187 个文件的隔离性，
    // 风险远大于本条，故不在此引入。
    //
    // ★★ 2026-11-09（r1050 轮复核）：★ 上面那句「核过：无 it/test 第三参数」**已不再成立**
    // ★★ —— 现在有**一处刻意的例外**：`src/i18n/hardcoded_cjk.baseline.test.ts` 的两条
    // ★★ 用例**各带 `60_000` 显式超时**。★ **为什么它不在 20s 的口径里**：★ 那条门
    // ★★ **全量扫描 `src/`**，★ 工作量随仓规模**线性增长**，★ 不随测试框架的并发策略
    // ★★ 变化 ⇒ ★★ **它属于「仓库规模」族，不属于「视图测试实耗」族**。
    // ★★ **实测证据**：★ 2026-11-09 在 load average **207~371** 的宿主上跑
    // ★★ `web-gates` 总入口 ⇒ ★★ 该文件第一条 it 报 `Error: Test timed out in 20000ms`
    // ★★ ⇒ ★★★ **门总入口因此 EXIT=1**；★ 而**隔离单独跑同一条 ⇒ PASS / 3.63s~5.70s**
    // ★★★ ⇒ ⇒ ★★★★ **是预算与工作量失配，不是判据红**（★ 与同轮 Go 侧 `-timeout`
    // ★★★★ 失配**同族**：★ 同一道门在不同负载下寿命不同 ⇒ ⇒ ★★★ **同一个根因要在
    // ★★★★ 两侧各自修**）。
    // ★★ ⇒ ★★ **全局 20s 仍然不动**（★ 32 处既有 `{ timeout: 20_000 }` 与全局同口径，
    // ★★ 抬高全局会造成「两套口径」）⇒ ★★ **只给「工作量随仓增长」的这一条开口**。
    testTimeout: 20_000,
  },
})