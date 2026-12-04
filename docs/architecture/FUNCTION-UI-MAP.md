# 功能地图与 UI 交互地图

> 生成日期：2026-12-04｜数据源：全仓静态扫描（Go 路由注册 + 前端 `router.ts` + `web/src/api/`）
> 口径说明：端点数为**路径字面量**去重计数（含 Go/TS/Vue 三处声明），已剔除测试 fixture
> （`not-a-route` / `xxx` / `thing` / `noreason` / `off` / `test` / `principal-policy-fixture`，
> 逐个核实来源为 `_test.go` / `scan_self_test.go`）。

## 一、系统概览

| 层 | 规模 |
|---|---|
| Go 业务代码 | `domains/` 671,594 行 · `admin/` 313,797 · `internal/` 246,733 · `bg/` 144,571 · `cmd/` 121,887 · `security/` 42,698 · `sql/` 44,686 · `scripts/` 99,755 |
| 前端 | 369 个 Vue 组件 + 1,521 个 TS 文件 = **403,015 行** |
| API 端点 | **1,313** 个路径字面量 |

**四层 API 边界**（前缀分布）：

| 前缀 | 端点数 | 用途 |
|---|---|---|
| `/api` | 1,172 | 管理面（其中 `/api/admin` 687） |
| `/v1` | 78 | 对外 LLM API（OpenAI 兼容） |
| `/v1beta` | 21 | 对外 LLM API（**Google Gemini 路径约定**，非版本碎片） |
| `/maintain-api` | 23 | 运维面（自更新 / 升级） |

> `/v1beta/models/{m}:generateContent` 是 Gemini 官方 API 路径（`domains/streaming/handler_gemini.go:27-30` + `geminiModelPathRe`），
> `/v1/models/{m}:generateContent` 是其 newer path。**两套前缀并存是上游协议要求，不是版本策略混乱。**

---

## 二、功能地图（后端，按业务域分层）

`/api/admin` 共 **127 个模块 / 676 端点**，按业务域归为 13 类：

| 业务域 | 模块数 | 端点数 | 主要模块（端点数） |
|---|---|---|---|
| **会话与请求** | 20 | 114 | `session-analytics`(30) `sessions`(24) `request-detail`(14) `pending-responses`(8) `request-anomalies`(5) `session-audit`(4) `requests`(4) `bodies`(4) `session-export`(3) `turns`(3) `request-journeys`(3) `session-archive`(2) `session-clusters`(2) `session-approvals`(2) `session-compare`(1) `session-handoff`(1) `session-context`(1) `session-crosstalk`(1) `actions`(1) `anomaly-reporter`(1) |
| **安全与合规** | 12 | 72 | `sanitize-rules`(20) `prompt-injection`(13) `output-compliance`(9) `approvals`(9) `format-anomalies`(5) `policies`(4) `security`(3) `sensitive-words`(3) `auth-config`(3) `format-anomaly-summary`(1) `audit`(1) `audit-logs`(1) |
| **可观测性** | 12 | 75 | `dashboard`(19) `usage`(11) `system-monitor`(12) `stats`(8) `logs`(8) `tools`(5) `live-stream`(3) `report-rollup`(3) `cache-metrics`(2) `analytics`(2) `live`(1) `quality`(1) |
| **路由与调度** | 13 | 63 | `auto-route`(23) `dispatch`(6) `routing-opt`(5) `work-types`(5) `task-profile`(5) `topology`(5) `route-incidents`(3) `routing`(2) `taskprofile`(2) `auto-tune`(2) `fp-slot-policy`(2) `concurrency-limit`(2) `shadow-reconciliation`(1) |
| **租户与组织** | 9 | 62 | `tenants`(27) `teams`(8) `tenant-approval-config`(7) `orgs`(6) `users`(6) `applications`(4) `projects`(2) `tenant-settings`(1) `project_attribution`(1) |
| **计费与 MaaS** | 4 | 61 | `maas`(35) `billing`(9) `market`(9) `sales`(8) |
| **AI 分析** | 7 | 49 | `pi-analysis`(19) `error-playbook`(10) `attachments`(9) `annotations`(6) `compression`(3) `auto_title`(1) `vibecoding`(1) |
| **数据生命周期** | 7 | 46 | `data-lifecycle`(34) `backups`(5) `storage`(3) `cleanup`(1) `data-horizon`(1) `delete`(1) `recovery-tasks`(1) |
| **系统与配置** | 21 | 54 | `releases`(10) `modules`(9) `settings`(7) `feishubot`(6) `system-settings`(5) `env-vars`(3) `local-services`(3) `plugin-config`(2) `fs`(2) `basic-config`(1) `capabilities`(1) `licenses`(1) `autoupdate`(1) `plugin-providers`(1) `extension-points`(1) `system-timezone`(1) `db-status`(1) `downloads`(1) `center`(1) `ops`(1) `dynamic`(1) `execute-now`(1) |
| **探测与健康** | 8 | 31 | `probe`(17) `diagnostics`(5) `node-health`(4) `model-status`(1) `health`(1) `faults`(1) `ghost`(1) `mobile-node`(1) |
| **供应商与凭据** | 8 | 20 | `provider-cost-reconciliation`(4) `connection-registry`(4) `providers`(3) `credentials`(3) `credential-success-rates`(2) `identity-pool`(2) `credential-model-peaks`(1) `rotate-key`(1) |
| **模型治理** | 4 | 20 | `model-integrity`(9) `model-credibility`(6) `model-iq`(4) `models`(1) |
| **交接（handoff）** | 1 | 3 | `handoff`(3) |

### 对外 LLM API（网关核心）

| 协议 | 端点 |
|---|---|
| OpenAI 兼容 | `/v1/chat/completions` `/v1/models` `/v1/audio/*` `/v1/summarize` |
| Anthropic 兼容 | `/v1/messages` |
| Gemini 兼容 | `/v1beta/models/{m}:generateContent` `/v1beta/models/{m}:streamGenerateContent` `/v1beta/models/{m}:countTokens` |
| 网关扩展 | `/v1/sessions` `/v1/hosted-tasks` `/v1/goal-runs` |

---

## 三、UI 交互地图（前端）

**120 条路由**，权限 6 档（`web/src/router.ts`）：

| 权限档 | 路由数 | 含义 |
|---|---|---|
| `requiresSuper` | 43 | 超级管理员 |
| 无 `meta` | 34 | **默认要求登录**（见下方守卫说明） |
| `requiresAuth` | 21 | 显式要求登录 |
| `public` | 10 | 匿名可访问（登录 / 禁止 / 首页等） |
| `requiresPlatformOps` | 10 | 平台运维 |
| `requiresProviderConsole` | 2 | 供应商控制台 |

**权限守卫是 fail-closed**（`router.ts:590`）：

```ts
if (!to.meta.public && !isAuthed()) {
  return { path: '/', query: { login: '1', redirect: to.fullPath } }
}
```

⇒ 只有显式标 `meta.public` 的路由允许匿名，「无 meta」的 34 条**默认要求登录**，不构成暴露。

### 按业务域分层的视图

| 业务域 | 路由（示例） | 视图目录 |
|---|---|---|
| **认证与入口** | `/login` `/forbidden` `/` `/dashboard` | 根目录 |
| **实时观测** | `/live` `/live2` `/live/request/:requestId` | `views/` 根 |
| **个人视图** | `/my/sessions` `/my/usage` | 根目录 |
| **路由治理** | `/routing-v2` `/routing-v2/credentials` `/routing-v2/work-types` `/routing-v2/auto-ops` `/routing-policy` `/routing-overview` `/routing-decisions` `/correlations` `/routing/overrides` | 根目录 |
| **供应商与探测** | `/providers` `/providers/:id` `/probe-health/detail` | `views/provider-detail/`(10) |
| **密钥** | `/keys` `/keys/:id` `/simple/keys` `/key-applications` | 根目录 |
| **租户与组织** | `/tenants` `/tenants/:tenantId` `/orgs` `/orgs/:orgId` `/users` | `views/tenant/`(6) |
| **模型治理** | `/models` `/model-pricing` `/pricing` `/model-integrity` `/model-credibility` | 根目录 |
| **MaaS 计费** | `/tenant/models` `/tenant/account` `/tenant/bills` `/tenant/pricing` `/tenant/orders/:id` `/tenant/usage` | `views/tenant/` |
| **审计与异常** | `/audit-logs` `/format-anomalies` | 根目录 |
| **自由资源** | `/free-pool` `/free-discovery` | 根目录 |
| **管理面** | `/admin/*`(36 条) | `views/admin/`(22) |
| **客户面** | `/customer/*`(6 条) | — |
| **运维面** | `/operations/*`(4 条) | `views/operations/`(7) |
| **数据生命周期** | — | `views/data-lifecycle/`(9) |
| **运维入口** | `/maintain/*`(2 条) | `views/ops/` `views/management/` |

---

## 四、前后端交叉对照

**前端 API 客户端**：`web/src/api/` 下 **82 个顶层模块**（子目录 `modules/plugin-config.ts` 另 1 个）＋ **19 个 `.test.ts`**，前端代码共提及 **102 个** `/api/admin` 后端模块（127 − 25）。

**旧路径兼容层（顶层 redirect 共 20 条）**：

| 类别 | 条数 | 路由 |
|---|---|---|
| MaaS 路径迁移 | 5 | `/maas/{models,account,pricing,orders/:id,usage}` → `/tenant/*` |
| tab 归并 | 8 | `/catalog` `/probe-health` `/system-monitor` `/routing` `/routing-v2/{annotations,annotations/stats,task-profile,auto-tuning}` |
| 其他 | 6 | `/admin/session-analytics` `/operations/price-compare` `/customer/{site,activate,license,agreement}` |
| catch-all | 1 | `/:pathMatch(.*)*` → `/` |

> 逐行核实源：`web/src/router.ts:281,287,291,300,301,308,309,337-341,347,407,446,470-473,501`。
> 判据：目标路径带 `query.tab` 的归入「tab 归并」（`/routing → /routing-v2?tab=resolve` 亦属此类）。

**前端完全未提及的后端模块：25 个 / 95 端点**

| 模块（端点数） |
|---|
| `feishubot`(18) `pending-responses`(16) `routing-opt`(16) `sensitive-words`(8) `local-services`(6) `session-approvals`(6) `session-clusters`(5) `shadow-reconciliation`(4) `anomaly-reporter`(3) `extension-points`(3) `fp-slot-policy`(3) `auto-tune`(2) `cache-metrics`(2) `concurrency-limit`(2) `credential-success-rates`(2) `identity-pool`(2) `session-archive`(2) `credential-model-peaks`(1) `db-status`(1) `execute-now`(1) `mobile-node`(1) `project_attribution`(1) `recovery-tasks`(1) `rotate-key`(1) `session-crosstalk`(1) |

> **口径**：按模块名在前端 `web/src/` 全文（`.ts` + `.vue`）的出现次数统计，出现 0 次即列入。
> **不构成死代码判定**——这些模块可能供脚本 / CLI / 外部系统调用，或功能存在但无 UI。
> 方法有效性抽样验证：`dashboard` 1006 次、`sessions` 1352 次、`maas` 171 次、`security` 95 次、`policies` 93 次（明显在用）；`session-export` 仅 1 次（疑似注释提及）。
> ⚠️ 本轮曾用「完整端点路径前缀匹配」判定，得出 127/127 全部零调用的荒谬结果——**该方法有 bug，已弃用**。此处采用最简单可靠的模块名计数。


---

## 五、发现

### ✅ 结构健康

1. **管理面按业务模块组织**：`/api/admin` 有 127 个二级模块分组，**不是平铺**（最大域「会话与请求」20 模块、「系统与配置」21 模块）。
2. **前端按业务领域组织**：`views/` 12 个子目录（admin 22 / provider-detail 10 / data-lifecycle 9 / operations 7 / tenant 6 等），`components/` 19 个子目录。
3. **权限 fail-closed**：前端只有显式 `public` 才匿名；后端 `AdminMiddleware` 做用户级认证（JWT + cookie + `?token=` + 密码变更撤销 + MustChangePassword）。
4. **API 前缀有据**：`/v1`（OpenAI）+ `/v1beta`（Gemini 上游约定）+ `/maintain-api`（运维）三套边界清晰。

### 🟡 待治理

1. **「无 meta」与「requiresAuth` 行为等价但混用**：34 条路由靠默认 fail-closed 要求登录，21 条显式声明 `requiresAuth`。行为相同、写法两种——显式声明意图更清晰，但**当前实现下不构成安全问题**。
2. **20 条重定向兼容层**（5 条 `/maas/*` + 8 条 tab 归并 + 6 条其他 + 1 条 catch-all）：需确认是否仍有真实调用方（书签 / 外部链接 / 文档引用），无则可按「旧代码加待删除标记」处理。

### 规模观察

`session-analytics`(30) + `sessions`(24) + `request-detail`(14) = 68 端点集中在「会话与请求」域，
`data-lifecycle`(34) 单模块即 34 端点——这两个域是复杂度最高的业务域。
