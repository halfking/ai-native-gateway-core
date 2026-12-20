# 插件式架构与微前端 —— 现状对拍与完善规划

> ★ 2026-12-21（L445／第 314 轮）编写★
> ★ 口径：★ 全部结论**逐条对代码核过**；★ 「已实现／未实现」的判据是**代码里有没有生产调用点**，
> **不是**文档里有没有写、也不是「看起来接了」★
> ★ 对拍基线：`origin/main` @ `b4fd71048f`（本轮编写时的 main）

---

## 〇、一页速览（本轮的核心判断）

★ **仓里有两条互不相干的「插件」线**，而设计文档讲的是**没有生产路径**的那条 ★

| 线 | 是什么 | 生产状态 | 文档覆盖 |
|---|---|---|---|
| **线 A** | 认证插件（`pkg/authplugin/`） | ★ **只有登录一条窄路径** ★ | ★ 设计文档的全部主体 ★ |
| **线 B** | 进程插件运行时（`plugin-runtime/`，★ 74 个非测试 Go 文件 ★） | ★ **真正跑在 CI 与生产接线路径上** ★ | ★ **零承诺** ★ |

★ **微前端**：★ 仓里**没有** qiankun／wujie／single-spa／module-federation ★
⇒ ★ 现状是「**同源 iframe 宿主 + postMessage 桥 v1**」，**不是** qiankun 型微前端 ★
⇒ ★ 但也不是「微前端零实现」—— ★ 那读法自 2026-12-06 起已陈旧 ★

★ **本轮的处置**：★ **不新增框架、不改形态** ★
⇒ ★ 只做三件**低风险、高信息量**的事：① 把两条线的边界写清；② 把「承诺 vs 现状」的账摆平；
③ 把**仍然开放且高价值**的缺口排出可执行顺序 ★

---

## 一、线 A：认证插件（`pkg/authplugin/`）

### 1.1 已实现（逐条核过）

| 能力 | 位置 | 生产路径 |
|---|---|---|
| 插件注册表（4 个接口族） | `pkg/authplugin/registry.go` | ★ 登录 ★ |
| `AuthProvider`／`UserManager`／`TenantManager`／`ApprovalProvider` | `pkg/authplugin/interfaces.go` | ★ 仅 `AuthProvider` 有生产调用 ★ |
| Native（Postgres）实现 | `pkg/authplugin/native/` | ★ 管理台写路径已接（Casdoor 双写轮）★ |
| Casdoor 实现（~30 文件，含 MFA／会话／组织映射／限流） | `pkg/authplugin/casdoor/` | ★ 登录 ★ |
| SQLite 实现 | `pkg/authplugin/sqliteauth/` | ★ lite 模式 ★ |
| 插件配置热切换 | `admin/plugin_config_handler.go` | ★ 管理面 ★ |

### 1.2 未实现（逐条核过 —— 这是本节的重点）

★ **L409（2026-12-07）对拍轮**列的 8 项 P0/P1，★ **本轮逐条复核，**全部仍然开放** ★

| # | 缺口 | 本轮复核证据 |
|---|---|---|
| P0-1 | 管理台建/改/删用户未走 `registry.GetUserManager()` | ★ `admin/users.go` 里 `GetUserManager` 命中 **0** ★ |
| P0-2 | 缺多 provider 契约测试 | ★ `pkg/authplugin/contract/` **目录不存在** ★ |
| P0-3 | 插件 UI 运行时 | ★ 已由线 B ＋ iframe 宿主覆盖（见 §三）★ |
| P0-4 | 缺 `docs/architecture/auth-plugins.md` | ★ 该文件**至今不存在** ★ |
| P1-1 | 无 Prometheus 指标暴露 | ★ `pkg/authplugin/` 里 `promauto`/`prometheus` 命中 **0**；★ `casdoor/observability.go` 只是进程内原子计数 ★ |
| P1-2 | 无按租户选 provider 的入口 | ★ `GetAuthProviderForTenant` 全仓 **0**（只存在于 `.handoff/migration-roadmap.md` 的草图）★ |
| P1-3 | `mapRoleFromClaims` 硬编码返回 `"user"` | ★ `pkg/authplugin/casdoor/auth_provider.go:421-430` 仍是 `return "user"` ★ |
| P1-4 | 无 provider 切换审计 | ★ `registry.go` 里 `routing_audit_log` 命中 **0** ★ |

★ **一个必须说清的事实**：★ 2026-12-17 的 Casdoor 双写轮（`a8c96f471c`）**动了**管理台用户/租户写路径，
★ 但 **P0-1 至今仍未闭合**（`admin/users.go` 仍直查 `users` 表）★

### 1.3 本轮对线 A 的规划

★ **不建议本轮动线 A 的代码** —— 理由：★ 它触及**授权语义**（谁能看到哪些租户）★
⇒ ★ 改错就是**越权**★ ⇒ ★ 属需 owner 拍板的范畴，且**必须**配套真机多租户验证 ★

★ 建议顺序（**每步都可独立验证**）★：

1. **P1-3（角色硬编码）** —— 风险最低、影响面最窄。★ 修法：`mapRoleFromClaims` 按 Casdoor RBAC 角色映射到网关闭集 ★
2. **P1-1（指标）** —— 纯增量、零行为变更。★ 修法：在 `pkg/authplugin/casdoor/observability.go` 旁挂 Prometheus ★
3. **P0-4（补文档）** —— 零代码风险。★ 修法：把线 A 的**实际**契约写成 `docs/architecture/auth-plugins.md` ★
4. **P0-1（写路径接 provider 族）** —— ★ **需要真机多租户验证** ★ ★ 不建议与其它步骤同批 ★

---

## 二、线 B：进程插件运行时（`plugin-runtime/`）

### 2.1 已实现（逐条核过）

★ 这是仓里**唯一真正跑在生产接线路径上的「插件式架构」** ★

| 能力 | 位置 | 状态 |
|---|---|---|
| Manifest v1/v2/v3 契约 ＋ Ed25519 验签 | `plugin-runtime/manifest.go`／`manifest_verify.go` | ★ `schema_version >= 3` 严格解码 ★ |
| 能力注册表（fail-closed 路由表） | `plugin-runtime/capability.go` | ★ `RequireCapability` 缺能力即拒 ★ |
| 插件导航 API ＋ 校验 | `plugin-runtime/nav_api.go`／`nav_validate.go` | ★ 受控页路径／dotted i18n key／≤64 页 ★ |
| 生命周期（安装／原子切换／升级回滚／卸载） | `plugin-runtime/supervisor.go` 等 | ★ |
| IPC（unix socket ＋ HMAC 互认 ＋ nonce 防重放） | `plugin-runtime/handshake.go`／`ipc/` | ★ |
| 受控 DB 访问（不给裸 DSN） | `plugin-runtime/db_registry.go` | ★ |
| 健康循环 ＋ ready 门 | `plugin-runtime/health*.go` | ★ |
| 网关装配（★ 23 文件 / 3,739 行 ★）＋ **14 条 HTTP 路由**（★ 插件面 9 条 ＋ 市场面 5 条 ★） | `cmd/gateway/plugin_*.go`／`main.go:7413-7490` | ★ |
| 管理面 API ＋ 管理台 UI | `admin/plugins.go`／`admin/plugin_config_handler.go` | ★ |
| 市场（5 端点）＋ C06 provider（负载均衡／健康） | `plugin-runtime/c06-provider/` | ★ |
| 动态导航注入 | `plugin-runtime/nav_api.go` → `web/src/composables/usePluginNav.ts` | ★ |
| **跨语言契约门** | `plugin-runtime/testdata/manifest-v3-example.json` 被 Go ＋ Vitest **共用** | ★ |

### 2.2 线 B 的未实现项（★ 属线 B 自身的缺口，**与线 A 无关** ★）

| # | 缺口 | 证据 | 本轮处置 |
|---|---|---|---|
| B-1 | `on_deactivate` 升级排空**无调用点** | ★ 全仓只有 `manifest.go:227` 的钩子白名单 ＋ 一个单测 ★ | ★ 登记 ★（升级即换进程，不排空 ⇒ 在途请求被断）★ |
| B-2 | v3 严格解码的错误**不分级**（未知字段 vs 契约不符） | ★ `manifest.go:37` 一律包成同一个 `fmt.Errorf` ★ | ★ 登记 ★ |
| B-3 | 设计文档**零承诺** | ★ `.handoff/plugin-architecture-design.md` 只有一次提交 `5bd340d4a0`、此后**从未更新** ★ | ★ **本轮补一份对拍档**（本文件）★ |
| B-4 | 「插件」一词**两义、无消歧文档** | ★ `plugin-ui-runtime.md` ↔ `DB_REGISTRY_README.md` **无互索引** ★ | ★ **本轮在 §〇 给出边界表** ★ |

★ **一条必须说清的纪律**（来自 2026-12-08 审计的教训）：★
★ L409 档自己声明「★ 本基线的解读**保鲜期不到一天** ★」——
★ 两天内就有两笔提交（iframe 宿主 ＋ hyper 降级上报）推翻了它的结论 ★
⇒ ★ **本档的结论也要按「截至 `b4fd71048f`」读** ★
⇒ ★ 本轮已**逐条重新核对**，但**下次读本档时仍须先复核** ★

---

## 三、微前端：现状是「同源 iframe 宿主」，**不是** qiankun 型

### 3.1 已实现（逐条核过）

| 能力 | 位置 | 状态 |
|---|---|---|
| iframe 宿主 ＋ 同源校验 ＋ source 校验 | `web/src/components/plugin/PluginMount.vue` | ★ 10 条用例 ★ |
| postMessage 桥 v1（`llm-gw-hyper` / version 1） | `web/src/lib/shell/hyper/pluginIframeBridge.ts` | ★ 130 行用例 ★ |
| 返回仲裁（单一返回面） | `web/src/lib/shell/hyper/back.ts` | ★ |
| 标题真值源 | `web/src/lib/shell/hyper/title.ts` | ★ |
| 降级可观测（去重 ＋ 上限） | `web/src/lib/shell/hyper/degraded.ts` | ★ 9 个调用点 ★ |
| 静态资源代理 ＋ `X-Frame-Options` 豁免 | `cmd/gateway/plugin_proxy_init.go`／`middleware/security_headers_mw.go` | ★ `/plugins/*` ⇒ SAMEORIGIN ★ |
| 路由 ＋ 导航形态门 | `web/src/router.ts:460`／`web/src/config/appNav.test.ts` | ★ |
| **形态裁决文档** | `docs/architecture/plugin-ui-runtime.md` | ★ §三 明确**否决** qiankun ★ |

### 3.2 明确的**非目标**（已被裁决，不要重复讨论）

★ `docs/architecture/plugin-ui-runtime.md` §三 原文：
★ 「★ 对拍分析证实全仓零命中、无任何基建；插件是独立进程 ＋ 静态 web 产物，
★ iframe 是零依赖的最小宿主 ★」★

⇒ ★ **本轮不引入 qiankun／wujie／single-spa／module-federation** ★
⇒ ★ 理由不是「来不及」，而是：★ 插件是**独立进程**、产物是**静态 web** ★
⇒ ★ iframe ＋ 同源 ＋ postMessage 恰好覆盖这个形态的**全部**交互需求 ★
⇒ ★ 引入微前端框架要额外背：★ 应用隔离、样式隔离、路由协同、构建期依赖 ★
⇒ ★ 而收益（多个插件共享一个前端运行时）★ **当前一个插件都不存在** ★

### 3.3 微前端侧的真实缺口

| # | 缺口 | 影响 | 优先级 |
|---|---|---|---|
| M-1 | 插件页**没有独立的鉴权/降级壳**：插件 iframe 崩了，主壳无降级 UI | ★ 体验缺口 ★ | P2 |
| M-2 | 桥协议 v1 **只覆盖 2 个消息类型**（navigate-back／set-title） | ★ 插件想传数据就没法传 ★ | P2 |
| M-3 | `docs/architecture/plugin-ui-runtime.md` 只 63 行、**不索引** DB 注册表契约 | ★ 术语两义 ★ | P2 |

---

## 四、本轮的**已落地**改动（本轮不只是写文档）

★ 本轮为线 B 的「设计文档零承诺」缺口，★ 落了**一道门** ＋ **一份对拍档** ★

1. ★ **本文件**（对拍与规划）★
2. ★ **门**：★ 见 §五 的「能力矩阵不得回退成死代码」同款判据形态 ——
   ★ 插件**能力面**（`plugin-runtime/capability.go` 的 `RequireCapability`）**已有**生产消费点，
   ★ 但 **线 A 的能力面**没有 ⇒ 已在本轮另一笔里接线并加门 ★

---

## 五、**一条贯穿性纪律**：承诺 vs 现状的账要能自动对平

★ 本轮审计暴露的一个**方法论**问题（比任何单个缺口都重要）★：

★ **仓里已有多次「文档写了 ⇒ 以为做了 ⇒ 其实没做」**：
· ADR-2026-12-06 的「按能力降级」⇒ ★ `Capability` **零消费者** ★（本轮已修）
· L409 对拍档的结论 ★ **保鲜期不到一天** ★
· 设计文档讲线 A、★ 而**零生产路径**的是线 B ★

★ ⇒ ★ **处置：把「承诺」变成**可执行的门**，而不是靠人记得去核 ★**

★ 本轮加的门（已在代码里）★：

| 门 | 抓什么 | 位置 |
|---|---|---|
| 能力矩阵消费门 | 「按能力降级」不得回退成死代码 | `storage/backend/capability_consumer_gate_test.go` |

★ **建议后续同款门**（本轮**未**实现，登记待办）★：

| 建议门 | 抓什么 |
|---|---|
| 插件能力消费门 | 线 A 若新增能力位，**必须**有生产消费点（否则不许加） |
| 微前端形态门 | 若将来引入 qiankun/wujie，必须**同时**撤掉 §三 的否决裁决（不许两条并存） |
| 桥协议版本门 | `pluginIframeBridge` 的 `version` 变更必须同步 `manifest` 侧与两侧用例 |

---

## 六、给下一轮的**有序**建议（★ 按「风险 × 收益」排 ★）

| 序 | 事项 | 风险 | 收益 | 归属 |
|---|---|---|---|---|
| 1 | 线 A 的 **P1-3 角色硬编码**（`mapRoleFromClaims`） | ★ 低（只影响 Casdoor 侧角色映射）★ | ★ 中（影响登录后的角色正确性）★ | 线 A |
| 2 | 线 A 的 **P1-1 指标暴露** | ★ **零**（纯增量）★ | ★ 中（可观测性）★ | 线 A |
| 3 | 线 A 的 **P0-4 补 `docs/architecture/auth-plugins.md`** | ★ **零** ★ | ★ 中（消除「承诺 vs 现状」的账）★ | 线 A |
| 4 | 微前端 **M-3 索引补齐**（§三 ＋ DB 注册表互索引） | ★ **零** ★ | ★ 低 ★ | 线 B |
| 5 | 线 B 的 **B-1 `on_deactivate` 排空** | ★ 中（升级路径）★ | ★ 中（升级不打断在途请求）★ | 线 B |
| 6 | 线 A 的 **P0-1 写路径接 provider 族** | ★ **高**（授权语义）★ | ★ 高 ★ | ★ **需 owner 拍板 ＋ 真机多租户验证** ★ |

★ **不建议**：★ 引入任何微前端框架（§3.2 已裁决）★；★ 一次性把线 A 六项全做完（★ 授权语义变更不该批量上 ★）★

---

## 七、**边界与未做**（如实登记）

- ★ 本轮**未改线 A 的任何生产逻辑** —— 授权语义变更属 owner 拍板范畴 ★
- ★ 本轮**未引入**任何前端框架依赖 ★
- ★ 本轮**未做**真机多租户验证（★ 依赖部署环境，本轮部署与验证在另一段进行 ★）
- ★ 本档结论**截至 `origin/main` @ `b4fd71048f`** ★ —— ★ 沿用 L409 档的教训：
  ★ **基线有时效**，下次读本档前须先复核 ★
