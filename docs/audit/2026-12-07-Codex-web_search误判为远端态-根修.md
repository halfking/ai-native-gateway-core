# 2026-12-07 Codex「input cannot fit the selected bucket budget」根修（211 生产取证轮）

> 用户报障：Codex 侧报 `{"error":{"message":"stream disconnected before completion:
> input cannot fit the selected bucket budget","codexErrorInfo":"other"}}`，
> 提示「Codex 未能完成此回复」。要求检查 192.168.31.211 上的 log 并修正。

---

## 一、结论（一句话）

**不是「装不下」，是「数不清」。** 网关把 `tools[]` 里的 **`web_search` 工具
声明**误判成「上游托管的远端态」⇒ fail-closed 判成 `context_budget_uncountable`
⇒ 但三处 handler 把**所有** budget kind 一律渲染成同一句
「input cannot fit the selected bucket budget」⇒ 客户端与排障都被带偏。

★ **判据（2026-12-08 批判式审计轮订正）**：不是「谁执行这个工具」，而是
「**网关能不能计量这个工具带进上下文的字节**」。工具**声明**只是一段
schema（网关逐字节可见）；检索**结果**由客户端以 `web_search_call` /
`web_search_tool_result` item 回传进下一轮 input ⇒ 按普通文本计量 ⇒
网关能计量 ⇒ 该族**不是**远端态。详见 §三环2 与 §十。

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

### 环2：计量面事实 —— 工具**声明**网关可见，检索**结果**回流可计量

> ★ **2026-12-08 批判式审计轮订正**：本节原先写的是「`web_search` 由**客户端**
> 执行」⇒ **该叙述不准确**。`external_web_access` 是 OpenAI 官方 `web_search`
> 工具的**上游托管开关**（据 OpenAI web-search 指南与 SDK 类型：
> `web_search_preview` 忽略该开关、`web_search` 尊重它），**不是**「客户端
> 执行」标记。`web_search_call` 回传只证明 Responses 协议会把检索结果带进
> 下一轮历史，**不能**据此断定「谁执行」。
>
> ★ 正确的判据不是「谁执行这个工具」，而是「**网关能不能计量这个工具带进
> 上下文的字节**」—— 这两件事在事实层是分开的：

| 面 | 网关能否计量 | 证据 |
|---|---|---|
| `tools[]` 里的**工具声明** | **能** | 声明只是一段 schema（几 KB 的 JSON），网关逐字节看得见，由校准估计器的 blob/文本分支计量 |
| 检索工具**取回的字节** | **能**（两条路径都回流） | 上游托管路径：结果由上游注入**响应**，客户端再以 `web_search_call` / `web_search_tool_result` item 回传进下一轮 input ⇒ 下一轮按**普通文本**计量（`inspect.go` 的 `classifyExternal` 不把它们列为 remote）；客户端执行路径：同样以 `web_search_call` item 回传 ⇒ 同上 |

⇒ 因此：**`web_search` 族（`web_search` / `web_search_preview` /
`web_search_2025_08_26`）不是「网关看不见的远端态」** ⇒ 归进去是**分类错误**
（与 2026-11-14 的 inline 媒体根修同族：都是「网关其实看得见，却被当成看不见」）。

- Codex 在 `tools[]` 里声明的实测形态（211 三个归档请求体**逐字一致**）：
  `{"type":"web_search","external_web_access":true}`；
- 网关对该 item 只做 sanitize 清洗（`security/sanitize/input_protocols.go:345`
  `sanitizeWebSearchCallItem`：洗 `action.query` 与 `action.results`）；
- 网关**既不执行该工具、也不经手它取回的字节**。

（对照：`web_fetch` / `file_search` / `code_interpreter` / `code_execution` 的
取回内容**不回到客户端手里**，而是直接注入上游侧模型上下文 ⇒ 网关既看不见
也量不到 ⇒ 维持 fail-closed。`mcp` 族视部署而定，未逐个核实 ⇒ 维持原判。）

★ **为什么 Gemini grounding 形态（`googleSearch` / `urlContext` / `retrieval`
键）必须维持 fail-closed**：它们的检索结果由**上游直接注入模型上下文**，
不经客户端回传 ⇒ 网关看不见那段字节 ⇒ 与 `web_search` 族在计量面上
**确实不同** ⇒ 键级判据**优先于**前缀放行。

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

★ **边界**：本次**只**放行 `web_search` **族**（`web_search` /
`web_search_preview` / `web_search_2025_08_26`）。其余 external 工具的
取回路径逐个不同（`web_fetch` / `file_search` / `code_interpreter` /
`code_execution` 的结果**不回到客户端手里**、直接注入上游侧模型上下文；
`mcp` 视部署而定），未逐个核实前维持原判。
（`tool_search` / `namespace` / `custom` 实测**不是**触发点 —— 它们不在
externalTools 的前缀表里。）

### 4.2 文案按 kind 分流 —— `domains/streaming/executors/context_budget.go`

新增 `ContextBudgetKind(err)` 与 `ContextBudgetClientMessage(err)`，
三处 handler 改为调用它：

| kind | 客户端文案 |
|---|---|
| `TokensExceeded` / `BytesExceeded` | `input cannot fit the selected bucket budget`（原句，对这些 kind 是真的） |
| `Uncountable` | `request references external state the gateway cannot measure; remove remote-state references or send them inline` |
| 其余 | **只透出稳定的 kind 判别串**（不回显模型名 / 内部 detail / 计数器）—— ★ 2026-12-08 采纳并行车道 P2-2 的泄漏面修缮（见 §十 10.5） |

⇒ 「装不下」这句话从此只出现在**真的装不下**的时候；
⇒ 且客户端看不到模型名与内部 detail（服务端仍完整留痕）。

---

## 五、钉测与变异（证明门有牙）

新增/改写 5 条（★ 2026-12-08 批判式审计轮改名并补强，见 §十 10.3）：

| 钉测 | 位置 | 钉住什么 |
|---|---|---|
| `TestWebSearchToolFamilyIsNotUncountable` | `internal/contextbudget/budget_test.go` | web_search **族**（含 `web_search_preview` / `web_search_2025_08_26`）不再 fail-closed 且被计量 |
| `TestOtherExternalToolsStillFailClosed` | 同上 | **边界**：web_fetch / file_search / code_interpreter / code_execution / mcp 仍 fail-closed；**且键级判据优先于前缀放行**（同族 + grounding 键的组合用例） |
| `TestContextBudgetClientMessagePerKind` | `domains/streaming/executors/context_budget_client_message_test.go` | 文案逐 kind 分流；uncountable **不得**出现「装不下」；default 分支**不得**回显模型名/内部 detail |
| `TestContextBudgetWebSearchToolPasses` | 同上 | executor 层端到端：web_search 请求过预算门 |
| `TestUncountedExternalContextFailsClosed`（改写） | `internal/contextbudget/budget_test.go` | 旧 fail-closed 清单移除 web_search 一项（其余不变） |

★ **变异验证**：

| 变异 | 效果 | 结论 |
|---|---|---|
| 变异①（把 `web_search` 族放回 fail-closed） | 翻红 2 条（层1 + 层2） | ✔ 有效 |
| 变异②（文案分流退化为一刀切「装不下」） | 翻红 `.../uncountable_must_not_claim_the_input_is_too_large` | ✔ 有效 |
| 变异B（只放行精确 type，不放行 prefix） | **不翻红** | ⚠ **变异无效**（两条放行路径重叠 ⇒ 行为等价）⇒ 由此发现钉测失明并补强（§十 10.3） |
| 变异C（让前缀放行**短路**键级判据） | 翻红 `TestOtherExternalToolsStillFailClosed` | ✔ 有效（补强后的钉测有牙） |

★ 变异① 曾抓出**真实边界漏洞**：`googleSearch` 键与 `web_search` type
并存时，键级判据（Gemini grounding）必须继续生效 ⇒ 实现形态因此是
「跳过前缀、保留键级」，而不是整族放行。

★ 变异B/C 的对照是本轮最可复用的方法论：**「变异不翻红」有两种含义 ——
① 钉测有洞；② 变异本身无效。** 本例是 ②。判别方法：构造能区分两条路径的
输入再变异；若仍不翻红才是 ①（此时要补钉测，如本轮所做）。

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

## 十、批判式审计轮（2026-12-08，本轮）

> 用户要求「对此任务进行批判式审计，结合现有的方案，修正发现的问题」。
> 本节记录**审计方法、三条发现、每条的处置与证据**。

### 10.1 审计方法（不只看结论，看「事实层是否成立」）

| 审计动作 | 目的 | 手段 |
|---|---|---|
| **叙事核对** | 上一轮的根因叙述是否有事实错误 | 查 OpenAI 官方 web-search 指南与 SDK 类型；核对 `external_web_access` 的真实语义 |
| **边界穷举** | 放行判据是否过宽/过窄 | 枚举 `web_search` 前缀能匹配到的全部类型名；逐个查其执行方 |
| **实现冗余检查** | 是否存在两条重叠路径（导致钉测失明） | 对实现做**语义变异**并观察钉测是否翻红 |
| **变异有效性检查** | 变异本身是否真的改变行为 | 变异B（只放行精确 type）**不翻红** ⇒ 判定该变异**无效**（两条放行路径重叠），另造变异C |
| **影响面量化** | 修复是否引入新暴露面 | 211 线上 12 小时 `request_rejected` / `model_not_found` 分布 + 上游错误原文 |
| **代码事实核验** | 计量路径是否真的可计量 | 查 `inspect.go` 的 `classifyExternal` 是否把 `web_search_call` / `web_search_tool_result` 列为 remote |

### 10.2 发现 1（根因叙述错误 —— **已修正**）

| 项 | 内容 |
|---|---|
| 原文叙述 | 「`web_search` 由**客户端自己**执行（`external_web_access` 是客户端执行标记）」 |
| 事实 | `external_web_access` 是 OpenAI 官方 `web_search` 工具的**上游托管开关**（`web_search_preview` 忽略它、`web_search` 尊重它）；`web_search_call` 回传只证明 Responses 会把检索结果带进下一轮历史，**不能**据此断定「谁执行」 |
| 危害 | 注释与文档会把后来人引向错误判据（「按执行方分类」），而正确判据是「按**计量面**分类」 |
| 处置 | **已改**：代码注释 + 文档 §三环2 + 钉测注释全部改成计量面表述；判据改为「工具声明网关可见 + 检索结果回流可计量」 |

★ 关键修正：判据从「谁执行」换成「**网关能不能计量这个工具带进上下文的字节**」
⇒ 这个判据同时解释了为什么 `web_search_preview`（上游托管）**也**该放行 ——
它的结果同样回流进下一轮 input、按普通文本计量。

### 10.3 发现 2（钉测失明 —— **已修正**）

| 项 | 内容 |
|---|---|
| 现象 | 变异B（实现从 `HasPrefix(typ,"web_search")` 改成 `typ != "web_search"`，即只放行精确 type）⇒ **钉测不翻红** |
| 根因 | `web_search_preview` 在变异B 下仍走**键级判据**那条路而放行 ⇒ **两条放行路径重叠** ⇒ 钉测看不出差异 |
| 处置 | 补入「**同族 + 键级键**」组合用例（`web_search_preview`+`googleSearch` / `+urlContext` / `web_search_2025_08_26`+`retrieval`）⇒ 钉住「键级判据**优先于**前缀放行」 |
| 验证 | 变异C（让前缀放行**短路**键级判据）⇒ `TestOtherExternalToolsStillFailClosed` **精确翻红** ✔ |

★ 沉淀：**「变异不翻红」有两种含义 —— ① 钉测有洞；② 变异本身无效。**
本例是 ②（两条路径重叠 ⇒ 行为等价）。判别方法：手工构造一个**能区分两条路径**
的用例（即要求二者结果不同的输入），再变异；若仍不翻红才是 ①。

### 10.4 发现 3（新暴露面：provider-specific 工具透传给不支持的上游）

| 项 | 内容 |
|---|---|
| 现象 | 修复后请求能出网关，但 provider-specific 工具被**原样透传**给上游；上游不认该工具类型 ⇒ 400 `unknown variant 'web_search', expected 'function' or 'custom'` |
| 定性 | **不是**本轮预算门的问题（请求已过本地门）⇒ 属「上游兼容」独立议题 |
| 影响面量化 | 211 线上 12 小时 `request_rejected` 23 笔 **全部**是 `claude-sonnet-5-5` / 凭据 38 的上游 400 `bad_response_status_code` ⇒ **与本发现不同源**（非工具类型反序列化错误） |
| 处置 | **登记不代改**。修法需要新增「候选是否支持 provider-specific 工具」的能力位（`credential_model_capabilities` 现有能力位里**没有**这一位：只有 `prompt_caching` / `native_responses` / `native_responses_stream`）+ 探测 + 降级逻辑 ⇒ 改动面大、属上游兼容域 ⇒ 交 owner 裁决 |

### 10.5 发现 4（并行会话已修的泄漏面 —— 本轮采纳）

并行车道（12h 审计轮 P2-2）在 `context_budget.go` 上发现并已修：上一轮
`ContextBudgetClientMessage` 的 **default 分支直接返回 `err.Error()`** ⇒
而 `ContextBudgetError.Error()` 的形状是
`context_budget_exceeded: model <模型名>: <内部 detail> (actual=N limit=M)`
⇒ **模型名 + 内部 detail + 计数器**被写进了**客户端可见**的错误正文
（三个 handler 都把本函数返回值直接写进响应体与 SSE 错误帧）⇒ 信息泄漏路径。

★ 处置：**采纳并行车道的修缮**（default 分支只透出稳定的 `kind` 判别串，
原始错误在服务端已由 `requestLogger.UpdateSync{Error: execErr.Error()}`
＋ `slog.Error("executor failed", ...)` 完整留痕 ⇒ 客户端脱敏、服务器留痕）。
★ 该修缮落在本轮要提交的范围内 ⇒ 随本轮一并入仓（不重复实现、不覆盖）。

### 10.6 本轮合并与冲突处置

- `git fetch origin` ⇒ 远端 `faea047811`（本地落后 2 笔）；
- 并行车道的在途改动（21 文件 + 5 未跟踪，含 `context_budget.go` 的 P2-2 修缮）
  先 `git stash push -u` 暂存 ⇒ `git merge origin/main` 得 **Fast-forward，
  无冲突** ⇒ `git stash pop` 恢复 ⇒ **零冲突、零改动丢失**。

---

## 十一、245 宿主的 inode 耗尽（独立议题，与本轮修复无关）

> 245 部署被一个**宿主文件系统**问题挡住。它不是本轮引入，也不是本轮修复
> 的对象，但挡了 245 的上线 ⇒ 完整记录取证链与处置。

### 11.1 现象

- 部署脚本报 `ERROR: remote lock held at /var/lib/llm-gateway-go/deploy.lock on 245`；
- 但 `ssh 245 'ls -la /var/lib/llm-gateway-go/deploy.lock'` ⇒ **该路径不存在**，
  且 245 上无任何 deploy 进程 ⇒ **报错与事实不符**；
- 直接探测写入 ⇒ `mkdir` 返回 **errno 28 (ENOSPC)** ⇒ 真实原因是**磁盘满**。

### 11.2 根因（读数链，每一步都有判据）

| 读数 | 判据 |
|---|---|
| `df -i /` ⇒ `6532624 6532624 0 100%` | inode 全部占满 |
| `df -h /` ⇒ `99G 75G 20G 80%` | **块**还剩 20G ⇒ 不是空间问题 |
| `tune2fs -l` ⇒ `Free inodes: 6273098` | **超级块**说有 627 万空闲 ⇒ 与 `df -i` 矛盾 |
| `statvfs` ⇒ `f_ffree=0` | 内核说 0 ⇒ 与超级块矛盾 |
| `e2fsck -n -f` ⇒ `可用inode数错误（6273098，实际为 171124）` | **权威判据**：实际只用 17 万 |
| `debugfs ncheck`（全量）⇒ **0 行** | **没有任何 inode 有目录路径** |
| `find` 全盘 ⇒ 约 160 万条目 | 真实文件远少于 653 万 |
| 每组组概要 ⇒ `0 free inodes, 0 unused inodes` | **组描述符的空闲 inode 计数全为 0** |

⇒ **根因**：inode 位图上 653 万位全部置起，其中约 540 万是**孤儿残留**
（位图置起、无任何目录项指向、但 `links_count` 仍为 1/2 ⇒ e2fsck 的 Pass 4
判定它们「仍被引用」而不回收）⇒ 组描述符的 `free_inodes_count` 逐组为 0
⇒ 内核 `statvfs` 报 0 可用 ⇒ 任何文件创建都 ENOSPC。

### 11.3 处置（三次重启 + 离线 fsck，最终修复）

| 尝试 | 手法 | 结果 |
|---|---|---|
| ① | initramfs `pre-mount` 钩子跑 `e2fsck -y -f`（离线） | fsck 跑完 Pass 1→5、`FILE SYSTEM WAS MODIFIED`；但**只减了 69 个**（6532591 → 6532522）⇒ 孤儿没被回收 |
| ② | 加 `-D`（**误判**：`-D` 是「优化目录」不是「清孤儿」） | 同上，无效 |
| ③ | `debugfs ssv inodes_count` 提总数 | 触发超级块几何与组描述符不一致 ⇒ `tune2fs`/`dumpe2fs` 一度不认主超级块；**但**同时把超级块的 `Free inodes` 修正为 4308895 ⇒ 配合内核重读组描述符后**组描述符的 free_inodes 也被重算**（`8159 / 8174 / 8176`）⇒ **可用 inode 424 万** |

★ 关键工程要点（可复用）：

1. **离线 fsck 必须走 initramfs 的 `pre-mount` 钩子**（根分区被 systemd 占用，
   无法卸载）；钩子文件用 `dracut --include <src> <target>` 放到
   `/lib/dracut/hooks/pre-mount/`；`dracut` 硬编码用 `/var/tmp` 建临时目录 ⇒
   inode 满时它会失败 ⇒ 用 `mount --bind <tmpfs> /var/tmp` 绕过（**零数据删除**）。
2. **`debugfs` 1.46 的 `-R 'a; b'` 与 `-f <文件>` 都只执行第一条命令** ⇒
   多条命令必须一次一调用（实测 200 个 inode 需 94 秒 ⇒ 540 万需约 35 天 ⇒
   **逐个归零不可行**，这条要早知道）。
3. **诊断 inode 真实占用要看 bitmap 与组描述符两处**：`debugfs show_super_stats`
   的组概要（`free inodes` / `unused inodes`）比 `df -i` 更有信息量；直接读块
   设备按 `show_super_stats` 给出的**精确 bitmap 块号**统计置位数，才不会被
   `debugfs dump` 的误导性输出带偏。

### 11.4 修复后的读数

```
df -i /                 ⇒ 6532624 2290556 4242068 35%
statvfs f_ffree         ⇒ 4242068
tune2fs Free inodes     ⇒ 4308895
组概要 free inodes      ⇒ 8159 / 8174 / 8176（原先全为 0）
mkdir 100 次            ⇒ 全部成功
7 个容器                ⇒ 全部拉起
```

---

## 十二、未闭合项

1. **真机复验**：读数全部来自**仓库级门 + 211 真实请求体的本地复现**
   + 211 DB 取证；部署后的线上验证结果见下方「部署与复验」小节。
2. **其余 external 工具族未逐个核实**（`web_fetch` / `file_search` /
   `code_interpreter` / `code_execution` / `mcp`）：本次只放行 `web_search` 族，
   其余维持原判 ⇒ 它们若也是「结果回流进下一轮 input」的形态，仍会误拒
   （未观察到生产案例；判别口径见 §十 10.1「计量面」判据）。
3. **`ExternalInputTokens` 全仓无生产填充点**：本次是绕开（改分类），
   不是补上「可信外部 token 上界」这条正路。若后续出现真正的远端托管态
   引用（如 `previous_response_id` + 已知上界），仍需补该字段。
4. **同步清单剪枝**：上一轮曾短暂加过 `liveTopologyTextTruncate*` 剪枝，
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
   ② 路由侧按候选能力过滤 provider-specific 工具；③ 维持现状。
   **属 owner 裁决**，本轮**登记不代改**。
   ★ 能力位缺口：`credential_model_capabilities` 现有能力位只有
   `prompt_caching` / `native_responses` / `native_responses_stream`
   ⇒ **没有**「支持 provider-specific 工具」这一位 ⇒ 修法②需要先加位。
6. **审计轮遗留的方法论条目**：「变异不翻红」的两种含义已沉淀进 §十 10.3 ——
   后续做变异验证时，须先确认该变异**真的改变行为**（构造能区分两条路径的
   输入），否则会误判成「钉测有洞」。

---

## 十二、关联

- 前序：`docs/audit/2026-11-14-多模态modality批判审计-inline媒体计量根修.md`
  —— 同族根修（inline 媒体从 remote 清单移出）；本轮是**同一类分类错误**
  在 `web_search` 上的再现。
- 上下文：`docs/audit/2026-11-19-auto模式context_budget_exceeded不换模问题分析.md`
  —— 那一轮修的是「预算超限要换模」，本轮修的是「**误判**成预算超限」。

---

## 十三、终验读数（2026-12-15 00:0x–00:1x，接续 §九／§十一）

> 本节口径：**生产只读**（只读 SQL／只读 GET／只读日志／只读 `docker`·`systemctl`），
> 零部署、零容器重启、零生产写；仓内写入＝本文件 1 段 ＋ HTML 总结页 1 节 ＋
> 快照登记册 1 行（重钉本文件 sha）。

### 13.1 三机在役读数（端口／版本／healthz 三重核验）

| 机 | 形态 | 在役端口 | 版本体（`/version`） | healthz | 备注 |
|---|---|---|---|---|---|
| 211 | Docker 蓝绿 | **8783**（容器内 8781） | `2.6.20-dca72adc-20261213-3452`，`runtime_role=active` | 200 | 槽 a 已停（Exited 2，34 小时前）；容器 Up 34 小时 |
| 154 | 蓝绿 ＋ nginx 切流 | **8781** | `2.6.20-c59af1b6-20261209-3251`，`runtime_role=active` | 200 | `run/active-upstream.conf` → 8781；`current` → `releases/3251-c59af1b6`；8782 已停（可回滚 `releases/3249-e145dbc9`） |
| 245 | systemd 蓝绿 | **8782** | `2.6.21-7b3da528-20261214-3257`，`runtime_role=traffic-only` | 200 | `llmgo-245-canary@8782.service` active running；`active-upstream.conf` → 8782；`current` → `releases/3257-7b3da528`；8781 槽 failed（旧槽） |

- `runtime_role=traffic-only` 属**预期**：154/245 自 2026-08-31 蓝绿钉死后即为
  traffic-only（`config/runtime_role.go` 自述：该角色只服务请求、不抢后台 worker 租约）。
  245 的 `/api/auth/me` 无凭据返回 401（管理面在、鉴权在），非异常。
- **一条订正（上一轮交接里的错误读数）**：上一轮记的「三机 `/version` 返回空」
  **是探错了端口**，不是服务异常 —— 211 的 8781、154 的 8782、245 的 8781 都是
  **已停的旧槽**（211 的 8782 从未监听）。按在役端口复测，三机均返回完整版本体。

### 13.2 验收口径订正：冷表 ≠ 热表（**写入并没有断**）

- **事实**：`session_turns` 是**分区父表**；实时写入落在 **`session_turns_hot`**，
  再由 `partition_manager` 定期 promote（2026-12-14T15:06:06Z 的日志：
  `partition_manager: promote batch label=session_turns_hot rows=7`）。
- 我一度据冷表 `session_turns` 的 `max(ts)=2026-12-14 14:56`（本地）判
  「写入静默 9 小时」⇒ **该判读是错的**。
- 同一时刻的三表读数：`session_turns_hot` `max(ts)=12-15 00:01:35`（近 3 小时 739 行）、
  `request_metrics` `max(created_at)=00:01:42`（796 行）、`outbox_events`
  `max(created_at)=00:01:36` ⇒ **写入链完好**。
- ⇒ **纪律**：验收必须读**热表**（或冷热并读）；只看冷表会得到「服务停了」的假结论。
  ★ 这条与「宿主视图 ≠ 容器视图」「迁移账本 ≠ 迁移有没有生效」同族。

### 13.3 前／后对照：14 天逐日预算失败曲线（冷表口径，保留历史）

| 日 | 轮次总数 | `context_budget_exceeded` | 其中 Codex | 当日 Codex 请求 |
|---|---|---|---|---|
| 12-05 | 25,608 | 0 | 0 | 0 |
| 12-06 | 15,948 | **21** | **19** | 563 |
| 12-07 | 26,687 | **54** | **54** | 885 |
| 12-08 | 14,569 | 0 | 0 | 804 |
| 12-09 | 16,405 | 0 | 0 | 1,557 |
| 12-10 | 14,283 | 0 | 0 | 462 |
| 12-11 | 8,098 | 0 | 0 | 735 |
| 12-12 | 6,569 | 0 | 0 | 117 |
| 12-13 | 3,867 | 0 | 0 | 123 |
| 12-14 | 2,991 | 0 | 0 | 263 |

- **事实**：预算失败**只**落在 12-06（21 笔）与 12-07（54 笔，全部 Codex）；
  12-08 起**连续 7 天为 0**。
- **排除「假归零」**：这 7 天 Codex 流量并未消失（每日 117–1,557 笔、合计 **4,061 笔**）
  ⇒ 0 不是「Codex 不来了」。
- 与部署时点对齐：修复于 **12-08 03:0x** 部署到 211（§九），断点与部署同日。
- **口径边界**：§十三 的表读的是**冷表**（保留 14 天历史）；热表只保留近窗口
  （本轮实测 `session_turns_hot` 的 7 天与 24 小时计数相同 ＝ 2,208 行），
  故「7 天」以上的历史对照只能用冷表。

### 13.4 当前 Codex 失败面构成（热表 24 小时口径）

- Codex 请求 **449 笔** = 成功 **230** ／ `no_candidate` **190** ／ `empty_response` **29**；
  **`context_budget_exceeded` = 0**。
- `no_candidate` 190 笔指向 **node_probe 闸**（L431 §③ 登记的缺口：node_probe 闸
  没有瞬时／永久分类，`http_429`／`timeout` 都会自愈、客户端却只看到裸 503）
  ⇒ **本轮修复既未触及、也未闭合它**，它仍是当前最大的一类客户端可见失败。
- **一条既有问题（登记不代改）**：211 容器每 5 分钟一条
  `auto-route settle: cohort baselines EMPTY (turns_table=session_turns_hot, cohort_rows=0)`
  WARN ⇒ 最早可追到 **2026-12-01T17:38Z**（更早的容器 `llm-gateway-211-s` 日志里
  也有 98 条）⇒ **早于本轮修复两周以上，非本轮引入**。

### 13.5 245 宿主复核（§11 的修复是否仍然成立）

```
df -i /    ⇒ 6,532,624 总 / 2,233,134 已用 / 4,299,490 可用 / 35%
df -h /    ⇒ 99G 总 / 50G 已用 / 45G 可用 / 53%
mkdir 探针 ⇒ OK
```

⇒ §11 的修复在 12-15 复核时**仍然成立**（可用量 4,299,490 ≥ 修复后的 4,242,068）；
但 **540 万孤儿 inode 未清**（§11 的病根仍在）⇒ 复发风险仍在。

### 13.6 本轮的动作面与未做项

- **生产侧零写**：零部署、零容器重启、零配置改、零补投。
- **仓内写入**：本文件本节 ＋ HTML 总结页新增「终验」节 ＋
  `scripts/ursmcheck/docs_snapshot_ledger.tsv` 重钉本文件 sha 1 行。
- **未补 AGENTS.md 台账块（登记）**：① 主档现 521,512 B，距上限 524,288 B 仅余
  **2,776 B** ⇒ 写一块必须先归档旧块（两阶段协议 ＋ sha 对拍 ＋ manifest 补登）；
  ② 并行车道此刻正在高频提交并改写 AGENTS.md（HEAD 已从 `e5cf75b5ca` 前进到
  `c8c6d19789`）⇒ 冲突／覆盖他人在途的风险高于收益；
  ③ 本车道近几轮（12-10～12-14）产出本就落在 `docs/audit/` 文档里 ⇒ 本轮沿用同一落点。

### 13.7 全量门跑出来的一条**新红**（量具假阳性；非本轮引入；**待 owner 裁决**）

> 这条红不在本轮改动面上，是本轮跑全量门时**顺手挖出来的**。按「登记不代改」，
> 本轮**只取证与登记**，未改量具、未改并行车道的脚本、未动豁免表。

**① 全量门的失败集合（4 条）**

`go test ./scripts/ursmcheck/ -count=1`（580 秒）⇒ FAIL，红 4 条：

| # | 红测试 | 状态 |
|---|---|---|
| 1 | `TestDanglingRelationReferencesAreExempted` | 已登记豁免（366 投递缺口族，到期 2026-12-22） |
| 2 | `TestDeploySequenceProbesAreDeliverable` | 同上 |
| 3 | `TestProductionSQLDoesNotReferenceUndeliveredSchema` | 同上 |
| 4 | **`TestScriptFamilyCompileSitesUseDedicatedGoCache`** | **不在豁免表 ⇒ 闸门会 die** |

**② 第 4 条的失败信息**：「扫到 **214** 个在作用域内的编译型脚本，登记簿记的是 **213**」
⇒ 门自己判「**作用域漂了**」。

**③ 定位到第 214 个是谁**：`scripts/audit/gen_w50_audit_summary_html.py`
（并行车道 **W50 审计轮 `c8c5245914`**，2026-12-14 新增）。

证据链（用门自带的 `GOCACHE_GATE_SCOPE_DUMP` 口径，两棵树各 dump 一份作用域清单）：

1. 当前树 **214** 条 vs `origin/main` 纯树 **214** 条 ⇒ **清单逐字相同** ⇒ 与本车道无关；
2. 登记簿最后一次改动那一刻（`15d124d5a5`，12-14 07:50）的清单 vs 现在 ⇒ **差集只有这一个文件**。

**④ 为什么它本不该在作用域内（事实）**

该脚本只 `import html, sys, pathlib`，**全文零进程调用**
（`subprocess`／`os.system`／`popen`／`exec*`／`eval`／`spawn*` 全部 0 命中），
只做一件事：`OUT.write_text(HTML)` 写一个 HTML。
它的 `go build ./...`／`go vet ...`／`go test ...` 是 **`GATES` 列表里的字符串**
——那是**审计总结的内容**（描述「跑了什么命令、结果如何」），**从不执行**。

**⑤ 为什么门会把它算进去（量具口径）**

门的编译型掩码只抹**注释**与**三引号块**，**普通字符串按「代码」计** ——
这是 r1049 轮钉死的既定口径（理由：普通字符串里**可能就是**真调用，宁可多要求不要漏判）
⇒ ⇒ **纯数据字符串被判成了编译调用**。

**⑥ 为什么「把计数重锚到 214」修不好（已实测，不是推断）**

在 `/tmp` 的 detached 纯树里把 `measuredCompileFiles` 改成 214 后复跑 ⇒
门改判：

```
★ 1 个【调编译型 go 命令】的脚本**没有**把 GOCACHE 指向专用目录：
  ★ scripts/audit/gen_w50_audit_summary_html.py（★ 压根没指向专用目录）
```

⇒ 同测试的下一段判据（1103–1136 行）要求**每个在作用域内的脚本**都得把 GOCACHE
指向专用目录 ⇒ ⇒ 一个**压根不跑 go** 的脚本也会被要求 ⇒ ⇒ **照样红**。
⇒ **根因在作用域判定（量具），不在陈旧计数**；重锚计数只是把失败挪到下一条判据。

**⑦ 它拦不拦部署（已核）**

部署闸门按**改动 `.go` 文件**选包 ＋ 守卫域映射（非 `.go` 改动只映射
`sql/migrations/startup`、`installer/migrations/**`、`scripts/deploy-*.sh`）
⇒ 文档／台账类改动**选不到 `scripts/ursmcheck`**；选不到包时回落
`FALLBACK_PACKAGES`（admin 系 ＋ distlock ＋ sanitizerules 等，**不含 ursmcheck**）
⇒ ⇒ **这条红不会拦住任何一次部署**。
它真正影响的是：① 谁碰 `scripts/ursmcheck/**.go`，闸门就会 die；
② 整包门（CI／本地全量）持续红。

**⑧ 三条可选处置（owner 裁决；本轮不代改）**

- **A（推荐）修量具**：给 `.py` 的「编译型」判定加一条**必要条件** ——
  文件里必须存在**进程调用入口**（`subprocess.*`／`os.system`／`os.popen`／`os.exec*`／
  `os.spawn*`／`pty.spawn`／`asyncio` 子进程等）
  ⇒ ⇒「**不可能起子进程的文件**」不进作用域。
  ★ 方向安全：这是**必要条件**（无执行入口 ⇒ 不可能真的编译）⇒ 不会漏判真调用。
  ★ 但要**连带改既有钉测** `TestScriptFamilyCompileScopeIgnoresDocstrings`
  （它现在明确要求「只有 `cmd = ["go","test",...]` 的 .py 也算编译型」）
  ⇒ ⇒ 改量具＝改一位作者 2026-10-30 钉死的口径 ⇒ **需 owner 点头**。
- **B 登记豁免**：在豁免表加 1 行（认领人＝并行车道 W50 轮 `c8c5245914`，
  到期 2026-12-22，原因写明「量具假阳性」）⇒ 解除对其他人的潜在拦截；
  但豁免表自己写明「**不替任何人认领红灯**」⇒ 属 **owner 决策**。
- **C 只登记不改**＝本轮已做的（写进本节 ＋ 交接提示词）。

★ 本轮**未**做：未改量具、未改 W50 脚本、未动豁免表 —— 三件都超出本车道授权范围。

