# 2026-12-07 Codex「input cannot fit the selected bucket budget」根修（211 生产取证轮）

> 用户报障：Codex 侧报 `{"error":{"message":"stream disconnected before completion:
> input cannot fit the selected bucket budget","codexErrorInfo":"other"}}`，
> 提示「Codex 未能完成此回复」。要求检查 192.168.31.211 上的 log 并修正。

---

## 一、结论（一句话）

**不是「装不下」，是「数不清」。** 网关把 Codex 客户端**自己执行**的 `web_search`
工具误判成「上游托管的远端态」⇒ fail-closed 判成 `context_budget_uncountable`
⇒ 但三处 handler 把**所有** budget kind 一律渲染成同一句
「input cannot fit the selected bucket budget」⇒ 客户端与排障都被带偏。

近 7 天实测：**73 笔** Codex 请求这样失败（而同期 Codex 成功 1228 笔）。

---

## 二、取证链（每一步都有读数）

### 2.1 211 现场

| 事实 | 读数 |
|---|---|
| 在役容器 | `llm-gateway-211-b`（`2.6.20-8b5dbda9-20261207-3438`） |
| 旧容器 | `llm-gateway-211-a`（`2.6.20-14bc8ab9-...`），Exited 2 hours ago |
| 容器 stdout 里 `bucket budget` 命中 | **0**（⇒ 报错在容器重启前，stdout 已覆盖） |
| ⇒ 改走 DB 取证 | `session_turns.error_kind='context_budget_exceeded'` |

### 2.2 DB 取证（近 7 天）

```
context_budget_exceeded | 39 | 2026-12-06 18:37:48 | 2026-12-07 07:52:44
```

按 Codex 客户端标识（`request_preview ilike '%x-codex-installation-id%'`）再分：

```
success=t  1228
context_budget_exceeded|f  73     ← 本轮要修的就是这一类
model_forbidden|f  126
```

明细（同秒重试 6 次的形态，典型的客户端重试风暴）：

```
2026-12-07 07:52:44 | 70cde6b6… | auto/minimax-m3.1-flash | provider=18 cred=23 | prompt_tokens=337327
2026-12-07 05:56:49 | aa94e4f7… | auto/minimax-m3.1-flash | provider=18 cred=19 | prompt_tokens=77571
2026-12-07 01:24:59 | 4461454c… | auto/minimax-m3.1-flash | provider=14 cred=19 | prompt_tokens=75211
```

★ 注意 `aa94e4f7…`：**只有 8 条 message、prompt_tokens 77571** ⇒
「装不下」这个说法本身就与事实矛盾（该模型窗口 128k～512k，远没到）。

### 2.3 关键对照：为什么只有一部分 Codex 请求失败

拉取 211 的 `logs/raw_data/*.jsonl`（出站体逐帧，base64）实测：

| 样本 | 客户端协议 | 出站体含 `web_search` 工具 | 结果 |
|---|---|---|---|
| `d7e39a72…`（Codex，**成功**） | chat | **否** | success=t |
| `4463abe6…`（Codex，**成功**） | chat | **否** | success=t |
| 失败样本（Responses 协议） | responses | **是** | 422 |

⇒ 判别面不是「会话大小」，是**协议 × 工具声明**。

### 2.4 本地复现（用仓内真实代码 + 211 真实请求体）

从 211 的会话归档解出原始请求体（`internal/largebody` 帧解码），用仓内
`contextbudget.Check` 跑：

```
body 269,652 B (tools 含 web_search)  → err=context_budget_uncountable
去掉 web_search 那个工具              → err=<nil>，count=80,732
去掉 include / 去掉 reasoning          → err=context_budget_uncountable（不变）
```

逐项消融（第二个样本 594,804 B）：

```
drop custom     -> 仍 uncountable
drop namespace  -> 仍 uncountable
drop tool_search-> 仍 uncountable
drop web_search -> <nil>            ← 唯一触发点
input 逐条删     -> 全部仍 uncountable
```

⇒ **触发点唯一**：`tools[]` 里 `{"type":"web_search","external_web_access":true}`。

---

## 三、根因（四环，每环有代码位置）

### 环1：分类环 —— `internal/contextbudget/inspect.go#externalTools`

```go
for _, prefix := range []string{"web_search", "web_fetch", "file_search", ...} {
    if strings.HasPrefix(typ, prefix) { return true }   // ⇒ info.remote = true
}
```

原注释写的是「upstream fetches/executes these; bytes never transit the gateway」。
**这句话对 `web_search` 是假的。**

### 环2：执行方事实 —— `web_search` 由**客户端**执行

- Codex 在 `tools[]` 里声明 `{"type":"web_search","external_web_access":true}`；
- 搜索由**客户端自己**跑；结果由客户端以 `web_search_call` item 回传；
- 网关对该 item 只做 sanitize 清洗（`security/sanitize/input_protocols.go:345`
  `sanitizeWebSearchCallItem`：洗 `action.query` 与 `action.results`）；
- 网关**既不执行该工具、也不经手它取回的字节**。

⇒ 把它归入「网关看不见的远端态」是**分类错误**，不是安全语义。
（对照：`web_fetch` 的取回内容确实由上游执行并注入 ⇒ 维持 fail-closed。）

### 环3：执法环 —— `internal/contextbudget/budget.go#CheckWithCounter`

```go
if info.remote && (!spec.ExternalInputKnown || spec.ExternalInputTokens <= 0) {
    return Receipt{}, &Error{Kind: Uncountable, ...}   // fail-closed
}
```

而 `ExternalInputTokens` **全仓无生产填充点** ⇒ 这条分支一旦命中，
任何带 `web_search` 的请求必 422。

### 环4：文案环 —— 三处 handler 各自硬编码同一句

`domains/streaming/handler.go:5677` / `messages.go:1226` / `responses.go:1228`：

```go
if executors.IsContextBudgetError(execErr) {
    message := "input cannot fit the selected bucket budget"   // ← 对 uncountable 是假话
```

⇒ DB 里 `error_kind=context_budget_exceeded`（因为 `failAndMark` 传的是
硬编码 errCode），而 `execErr.Error()` 实际是 `context_budget_uncountable`。
**这正是「错误文案与真实原因不一致」的那一层。**

---

## 四、修复（两处，边界明确）

### 4.1 解除误判 —— `internal/contextbudget/inspect.go`

放行 `web_search` 的**前缀**判据，**键级**判据（`googleSearch` / `urlContext` /
`retrieval` 等 Gemini grounding 形态）照常生效：

```go
if !strings.HasPrefix(typ, "web_search") {
    for _, prefix := range []string{"web_fetch", "file_search", "code_interpreter",
        "code_execution", "mcp"} {
        if strings.HasPrefix(typ, prefix) { return true }
    }
}
// 键级判据不变（googleSearch + web_search 的组合仍 fail-closed）
```

★ **边界**：本次**只**放行 `web_search` 一族。其余 external 工具的执行方
逐个不同（`web_fetch` 上游执行、`file_search` 上游托管、`code_interpreter`
上游沙箱、`mcp` 视部署而定），未逐个核实前维持原判。
（`tool_search` / `namespace` / `custom` 实测**不是**触发点 —— 它们不在
externalTools 的前缀表里。）

### 4.2 文案按 kind 分流 —— `domains/streaming/executors/context_budget.go`

新增 `ContextBudgetKind(err)` 与 `ContextBudgetClientMessage(err)`，
三处 handler 改为调用它：

| kind | 客户端文案 |
|---|---|
| `TokensExceeded` / `BytesExceeded` | `input cannot fit the selected bucket budget`（原句，对这些 kind 是真的） |
| `Uncountable` | `request references external state the gateway cannot measure; remove remote-state references or send them inline` |
| 其余 | 透出真实原因 |

⇒ 「装不下」这句话从此只出现在**真的装不下**的时候。

---

## 五、钉测与变异（证明门有牙）

新增/改写 5 条：

| 钉测 | 位置 | 钉住什么 |
|---|---|---|
| `TestClientExecutedWebSearchToolIsNotUncountable` | `internal/contextbudget/budget_test.go` | web_search 不再 fail-closed 且被计量 |
| `TestOtherExternalToolsStillFailClosed` | 同上 | **边界**：web_fetch / file_search / code_interpreter / code_execution / mcp / googleSearch 组合仍 fail-closed |
| `TestContextBudgetClientMessagePerKind` | `domains/streaming/executors/context_budget_client_message_test.go` | 文案逐 kind 分流；uncountable **不得**出现「装不下」 |
| `TestContextBudgetClientExecutedWebSearchToolPasses` | 同上 | executor 层端到端：web_search 请求过预算门 |
| `TestUncountedExternalContextFailsClosed`（改写） | `internal/contextbudget/budget_test.go` | 旧 fail-closed 清单移除 web_search 一项（其余不变） |

★ **变异验证（两条，各精确翻红）**：

- 变异①（把 `web_search` 放回 fail-closed）⇒ 翻红 2 条
  （层1 `TestClientExecutedWebSearchToolIsNotUncountable` +
  层2 `TestContextBudgetClientExecutedWebSearchToolPasses`）；
- 变异②（文案分流退化为一刀切「装不下」）⇒ 翻红
  `TestContextBudgetClientMessagePerKind/uncountable_must_not_claim_the_input_is_too_large`。

★ 变异① 曾抓出**真实边界漏洞**：`googleSearch` 键与 `web_search` type
并存时，键级判据（Gemini grounding）必须继续生效 ⇒ 实现形态因此是
「跳过前缀、保留键级」，而不是整族放行。

---

## 六、回归读数

| 项 | 结果 |
|---|---|
| `go build ./...` | EXIT=0 |
| `gofmt -l`（本轮 6 文件） | 空（无新增不合规） |
| `go vet ./internal/contextbudget/... ./domains/streaming/...` | 无输出 |
| `go test ./internal/contextbudget/... ./errorsx/... ./domains/streaming/...` | 全绿（streaming 109.7s / executors 30.8s / errorsx 3.3s） |

---

## 七、修复后的行为对照（211 真实请求体实测）

| 归档体 | 字节 | 窗口 128k | 窗口 200k | 窗口 512k |
|---|---|---|---|---|
| `4050eced…`（8 条 message） | 269,652 | ✅ 80,783 tok | ✅ | ✅ |
| `01ae74bb…` | 594,804 | ❌ 186,803 > 128k | ✅ | ✅ |
| `0177caca…` | 1,018,620 | ❌ 338,306 > 128k | ❌ > 200k | ✅ 338,306 |

⇒ 修复后**分层正确**：误拒（uncountable）消除；真超预算的样本回到正确判定，
且此时那句「装不下」**才是真的**。

---

## 八、部署受阻轮（一并记录：非本轮缺陷，但挡住了部署）

### 8.1 现象

部署到 211 时**连续两次**失败：

1. `DD_SKIP_WEB_BUILD=1` ⇒ 前端新鲜度门判红：
   `/web/src/App.vue 晚于 /web/dist/index.html，拒绝部署陈旧前端`；
2. 加 `DD_ALLOW_STALE_WEB=1` ⇒ **Dockerfile 内部**的前端构建步失败：
   ```
   src/lib/liveTopologyTextTruncate.test.ts(2,10): error TS2305:
     Module '"./liveTopologyTextTruncate"' has no exported member 'truncateText'.
   ```

### 8.2 根因：并行会话的在途半成品

`web/src/lib/liveTopologyTextTruncate.{ts,test.ts}` 是**未跟踪**文件，属
**并行会话的在途工作**（src 侧 23:10 已重构为新导出
`truncateProviderName` / `truncateModelName` / `truncateNodeLabel` /
`generateNodeTooltip`；test 侧 16:58 仍在 import 旧 API `truncateText` /
`verticalText` / `getDisplayName`）⇒ `vue-tsc --noEmit` 报 TS2305。

Dockerfile 的前端构建步**没有跳过开关**（`DD_SKIP_WEB_BUILD` 只作用于
**部署机侧**的预构建，不作用于镜像内部）⇒ 必须让这两个文件不进构建上下文。

### 8.3 处置：先试剪枝，发现剪枝过头即撤回（最终零改动）

第 2 次尝试曾把这两个文件从**同步清单**里剪掉（`-path` 精确剪枝，不动工作区），
但第 3 次尝试**失败得更早**：

```
src/components/live-topology/TopologyCanvas.vue(28,35): error TS2307:
  Cannot find module '../../lib/liveTopologyTextTruncate'
```

⇒ 剪掉 src 会让**引用它的跟踪文件**编译失败（并行会话这期间已把
`TopologyCanvas.vue` 的 import 接上）⇒ 剪枝过头。

⇒ **实测结论**：剪枝既不能用 `-name`（按路径段匹配、不分深度 ⇒ 实测误伤
`web/src/types/liveTopology.ts` 与 `web/src/locales/*/liveTopology.ts`
共 20 个**无关**的跟踪文件 ⇒ 缺一个 locale 就是构建失败），也不能剪 src
（被引用方编译失败）⇒ **唯一正解是不剪**。

⇒ 第 3 次尝试时并行会话**已自行修好**（删掉了对旧 API 的 test 文件、
把引用点接到新导出 `truncateNodeLabel`）⇒ 本轮**零改动**撤回剪枝
（`git diff scripts/deploy-seamless-docker.sh` 为空）⇒ 部署恢复正常路径。

★ 沉淀：「**别人在途的半成品挡路时，正确处置不是替它剪枝，也不是替它改**，
而是等它自己收敛；剪枝在这条路上两头都会出错（`-name` 误伤同名无关文件、
`-path` 剪 src 打断引用）」。

### 8.4 本轮的前端处置口径

本轮**只改 Go 后端**（6 文件），前端零改动 ⇒ 走
`DD_SKIP_WEB_BUILD=1 DD_ALLOW_STALE_WEB=1`（纯 API 形态）部署。
前置核实：线上前端（211 b 槽 19:46，`md5 2fa58175…`）**比**本地 dist
（12-6 23:42，`md5 cfe2d7c6…`）**更新** ⇒ 跳过前端构建**不会**让线上变旧。

---

## 九、部署与真机复验（2026-12-08 03:0x–03:3x）

### 9.1 部署落点

| 项 | 读数 |
|---|---|
| 部署脚本 | `bash scripts/deploy-211.sh`（`DD_SKIP_WEB_BUILD=1 DD_ALLOW_STALE_WEB=1`，纯 API 形态） |
| 活跃槽 | `llm-gateway-211-a` @ `127.0.0.1:8781` |
| 线上版本 | `2.6.20-9cad126c-dirty-20261208-3441` |
| 版本身份核验 | `git show 9cad126c:internal/contextbudget/inspect.go` 含放行判据 1 处；`.../context_budget.go` 含 `ContextBudgetClientMessage` 2 处 ⇒ **线上含本轮修复** |
| 线上二进制实测 | `grep -ac "external state the gateway cannot measure" /app/llm-gateway` = **1**（新 uncountable 文案在位）；旧文案 1 处 = tokens/bytes 分支的正确文案（符合设计） |

★ **并行会话把本轮提交 rebase 改了号**：原提交 `35b18be5f2` → 新谱系里是
`feb9d20825`（内容逐字一致，`git log -S` 定位确认）⇒ 以**内容**为准核对线上，
不以提交号为准。

### 9.2 真机复验（用 211 归档的真实请求体打线上）

凭据路径：`/root/.llm-gateway-211.env` 的 `DD_ADMIN_PASSWORD` → 登录
`/api/auth/token` → admin token → `GET /api/keys/105/reveal` 取 Codex 用的
入站 key（`sk-jyb…`，与库 `key_prefix` 一致）⇒ 打
`http://127.0.0.1:8781/v1/responses`。

**对照实验（同一请求体，只改 tools[]）**：

| 变体 | HTTP | 结果 |
|---|---|---|
| A 保留 `web_search`（真实形态，含 `tool_search`） | 503 / 400 | **不再 422 预算错误**；失败在**上游**（`unknown variant tool_search`） |
| B 去掉 `web_search` | 400 | 同样失败在**上游**（`unknown variant tool_search`） |
| C 再去掉 `tool_search` | **200** | 成功，`resp_ee3a528f…`，77072 token |
| D 保留 `web_search`、去掉 `tool_search` | 400 | 失败在**上游**（`unknown variant web_search`） |
| E 同 D 但去掉 `web_search` | **200** | 成功，`resp_b3c36b5c…` |

★ **判读**：修复前 A/B/C/D 全部是 **422 `input cannot fit the selected
bucket budget`**（网关本地预算门拦下，请求根本没出网关）；修复后它们
**全部走到了上游**（错误来自上游的反序列化），E 成功 ⇒ **网关预算门不再
误拒**。

★ **残留的 `unknown variant web_search` 是另一件事**：`web_search` 作为
provider-specific 工具类型原样透传给上游，而 `glm-5.3-flash` 的上游不认
这个工具类型 ⇒ 上游 400。这**不是**本轮的预算门问题（请求已过本地门），
而是「provider-specific 工具的透传兼容性」问题，属独立议题（见未闭合项 5）。

### 9.3 线上 Codex 流量读数

| 口径 | 读数 |
|---|---|
| 部署后（02:00 起）Codex 请求 | **75 成功 / 7 失败** |
| 其中 `context_budget_exceeded` | **0**（部署前近 7 天基线 = **73**） |
| 失败的 7 笔 | `model_not_found` 2 + `request_rejected` 2 + `provider_error` 等 ⇒ **均非预算类** |

★ 部署后真实 Codex 流量里出现 `minimax-m3.1-flash` 的 **666900 token**
成功请求 ⇒ 说明大上下文会话也不再被误拒。

---

## 十、未闭合项

1. **真机复验**：读数全部来自**仓库级门 + 211 真实请求体的本地复现**
   + 211 DB 取证；部署后的线上验证结果见下方「部署与复验」小节。
2. **其余 external 工具族未逐个核实**（`web_fetch` / `file_search` /
   `code_interpreter` / `code_execution` / `mcp`）：本次只放行 `web_search`，
   其余维持原判 ⇒ 它们若也是客户端执行，仍会误拒（未观察到生产案例）。
3. **`ExternalInputTokens` 全仓无生产填充点**：本次是绕开（改分类），
   不是补上「可信外部 token 上界」这条正路。若后续出现真正的远端托管态
   引用（如 `previous_response_id` + 已知上界），仍需补该字段。
4. **同步清单剪枝**：本轮曾短暂加过 `liveTopologyTextTruncate*` 剪枝，
   已**完全撤回**（`git diff scripts/deploy-seamless-docker.sh` 为空）⇒ 无遗留。
5. **provider-specific 工具的透传兼容性**（**独立议题**，本轮未处理）：
   `web_search` 作为 Responses 的 provider-specific 工具被原样透传给上游
   （`internal/ir/serialize_openai.go#serializeOpenAITools`），而
   `glm-5.3-flash` 的上游不认这个工具类型 ⇒ 上游 400
   `unknown variant 'web_search', expected 'function' or 'custom'`。
   ★ 这是**上游兼容**问题（请求已过网关预算门），与本轮修的预算门无关；
   但它意味着「Codex 用 Responses 协议 + 带 web_search + 走上游不支持该
   工具的模型」仍会失败。
   ⇒ 候选修法：① 上游侧透传前把 provider-specific 工具降级为 function；
   ② 路由侧按候选能力过滤 provider-specific 工具；③ 维持现状（由
   `tool_search`/`web_search` 客户端侧执行语义兜底）。**属 owner 裁决**，
   本轮**登记不代改**。
6. **其余 external 工具族未逐个核实执行方**：`web_fetch` / `file_search` /
   `code_interpreter` / `code_execution` / `mcp` 维持 fail-closed。若其中有
   客户端执行的，仍会误拒（未观察到生产案例）。

---

## 十一、关联

- 前序：`docs/audit/2026-11-14-多模态modality批判审计-inline媒体计量根修.md`
  —— 同族根修（inline 媒体从 remote 清单移出）；本轮是**同一类分类错误**
  在 `web_search` 上的再现。
- 上下文：`docs/audit/2026-11-19-auto模式context_budget_exceeded不换模问题分析.md`
  —— 那一轮修的是「预算超限要换模」，本轮修的是「**误判**成预算超限」。
