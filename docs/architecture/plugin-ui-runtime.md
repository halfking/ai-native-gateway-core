# 插件 UI 承载形态裁决（P2-1/P2-4 · 2026-12-06）

> 裁决来源：owner 目标清单点名「插件架构 P2-4（iframe postMessage 桥：
> hyper:navigate-back / hyper:set-title，壳侧 back.ts/title.ts 已就绪）」
> ⇒ 形态裁决为 **iframe 宿主**（对拍分析 P2-1 建议的「先出裁决文档」由此完成）。

## 一、裁决

插件数据页（manifest `page_type: 'data'`）的承载形态从**整页跳转**
（现状：`remoteNavToNavItems` 标 `external: true`，AppTopbar 渲染 `<a href>`）
改为 **同源 iframe 宿主**：

- 壳内新增路由 `/plugins-host/:pluginId/*pagePath`，由
  `web/src/components/plugin/PluginMount.vue` 渲染
  `<iframe :src="/plugins/<pluginId>/<pagePath>">`。
- 插件静态资产由既有 `GET /plugins/{pluginId}/{rest...}`
  （`cmd/gateway/plugin_proxy_init.go` → `plugin-runtime/proxy.go`）服务，
  零后端改动。
- 插件页与壳之间用 **postMessage 协议 v1**：
  - 插件 → 壳：`{ type: 'hyper:navigate-back', requestId }`、
    `{ type: 'hyper:set-title', title, requestId }`。
  - 壳 → 插件：`{ type: 'hyper:ack', requestId, ok, error? }`。
  - 发送方只接受 `event.source === iframe.contentWindow` 且
    `event.origin === window.location.origin` 的消息（同源强校验，
    防 iframe 内第三方内容伪造消息）。
- `hyper:navigate-back` 走壳侧 `BackDispatcher.request('button')`
  （单一返回仲裁，覆盖层/Esc/返回钮同一套语义）；
  `hyper:set-title` 走 `titleResolver.registerPageTitle`（标题真源）。
- settings 页（`page_type: 'settings'`）维持现状：宿主渲染表单
  （`PluginSettingsForm.vue`），不经 iframe。

## 二、安全约束（逐条可核）

1. **同源强校验**：消息处理只认 `event.source === iframe.contentWindow`
   且 `event.origin === location.origin`（PluginMount 内实现）。
2. **全局 frame 头豁免**：网关 `middleware/security_headers_mw.go` 对所有
   HTML 响应发 `X-Frame-Options: DENY` + CSP `frame-ancestors 'none'`
   （NET-005，防 clickjack）。`/plugins/*` 是**同源自宿主**（壳与插件同
   origin），豁免只对 `/plugins/` 前缀放宽为 `SAMEORIGIN`/
   `frame-ancestors 'self'`——外站仍不能嵌；admin SPA 等其余路径维持 DENY。
3. **auth 面不变**：`/plugins/` 已在 AuthMiddleware bypass 名单
   （`auth_mw.go:115`）且属 `spaProtectedPrefixes`（不享受 SPA 导航豁免），
   插件页自身鉴权由插件运行时端点自守卫——本裁决不触碰。
4. **不新增信任面**：iframe 的 src 只拼 `/plugins/<id>/<path>` 两段，
   pluginId 已由 nav_validate 词表约束（禁 `..`/前导 `/`）；
   pagePath 经 `encodeURIComponent` 逐段编码。

## 三、为什么不是另外两种形态

- **维持整页跳转**：返回键脱离壳的仲裁（插件页内 Back 走浏览器历史，
  与 hyper 的 entry 链脱节）——正是 P2-4 登记的问题本身。
- **qiankun/module-federation 微前端**：对拍分析证实全仓零命中、无任何
  基建；插件是独立进程 + 静态 web 产物，iframe 是零依赖的最小宿主。

## 四、门

- `web/src/components/plugin/PluginMount.spec.ts`：协议握手、origin/source
  校验、navigate-back 联动 BackDispatcher、set-title 联动 titleResolver、
  协议版本字段、越权 origin 拒绝。
- `middleware/security_headers_mw` 测试：`/plugins/*` 豁免为 SAMEORIGIN，
  其余路径维持 DENY（防豁免面被无意扩大）。
- `web/src/config/appNav.test.ts` 形态门：插件 nav item 的
  `path` 必须落在 `/plugins-host/` 或 `/plugins/` 之下（形态与裁决一致）。
