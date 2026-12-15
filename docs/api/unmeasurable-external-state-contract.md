# 客户端可见的「不可计量外部状态」契约

> ★ **本文档按实现实测写（2026-12-15）**。
> 主题：当客户端请求**引用了网关看不见的外部状态**（远程媒体 URL、provider 托管的文件 id、opaque 的 provider 状态）时，
> 网关**为什么**会拒绝它、**错误长什么样**、以及**客户端该怎么做**。
>
> 实现位置：
> - 判据与计算：`internal/contextbudget/{inspect.go, budget.go}`
> - 客户端文案与状态码：`domains/streaming/executors/context_budget.go`
> - 三协议面出口：`domains/streaming/handler.go`（chat/completions、messages、responses）

---

## 0. 一句话

**网关只计量它逐字节看得见的东西。** 请求体里出现的**远程引用**（`http(s)` 媒体 URL、
`file_id`、opaque 的 provider 托管状态）所对应的**实际字节在网关这一侧不存在** ⇒
⇒ 网关**既量不到、也不能替上游承诺一个上界** ⇒ ⇒ 这类请求**一律被拒**（HTTP 422），
而**不是**被当成「超预算」。

---

## 1. 三类「外部状态」与判别方式

| 类别 | 客户端形态 | 网关看得见吗 | 处置 |
|---|---|---|---|
| ★ **inline 媒体** | `data:` URL、内联 base64（★ 含 `input_file.file_data` ★） | ★ **看得见**（★ 逐字节 ★） | ★ **照常计量**（★ 校准估计器的 blob 分支；★ 方向是**高估**、★ 从不低估 ★）★ |
| ★ **远程媒体** | `http(s)` 媒体 URL | ✘ **看不见**（★ 网关不会去下载 ★） | ★ **422 拒绝** ★ |
| ★ **provider 托管 id** | `file_id`、`audio.id` | ✘ **看不见** | ★ **422 拒绝** ★ |
| ★ **opaque provider 状态** | `redacted_thinking`、`item_reference` | ✘ **看不懂** | ★ **422 拒绝** ★ |

★ ★★ **关键区分（★ 2026-11-13 的根修 ★★）**：★ **`data:` URL 与 `https` URL 走的是两条路** ★★
—— ★ 旧实现把两者一起 fail-closed（★ 「media or remote context requires a trusted token bound」★）⇒
⇒ ★★ 那是**分类错误**、★ 不是安全语义 ★★ ⇒ ★★ inline 数据**不该**被当成 remote 拒掉 ★★（★ 现已分开 ★）。

---

## 2. 客户端看到什么

### 2.1 状态码与错误码

- ★ **HTTP 422**（`http.StatusUnprocessableEntity`）；
- ★ 响应体的 `error` 里：
  - ★ **`code` ＝ `"context_budget_exceeded"`**（★ 三协议面都是这个**常量** ★）；
  - ★ **`kind` ＝ `"context_budget_exceeded"`**（★ ★★ **实测：★ 三个协议面写的都是它**、★★
    ★★ **没有任何一个面写 `context_budget_uncountable`** ⇒ ⇒ ★★ **别拿 `kind` 去区分「量不了」与「太大」** ★★）；
  - ★ `type` ＝ `"invalid_request_error"`；
  - ★ `extras.retryable` ＝ `false`（★ 减小请求不会让它通过、★ 但**改成内联**会 ★）。

★ ⇒ ★★ **★ 客户端唯一可靠的判别位是 `message` 文案（★ 下一节 ★）★★ —— ★★
★★ `code` / `kind` 两者在两种情形下**完全相同** ⇒ ⇒ ★★ 拿它们判别会得到错误结论 ★★

★ ★★ **（★ 顺带一条工程事实：★ 网关内部**有** `context_budget_uncountable` 这个 kind（★ `contextbudget.Error.Kind` ★）、★★
★★ 且 `ContextBudgetKind(err)` 能取到它 ⇒ ⇒ ★★ **但它目前没有出现在任何客户端可见的字段里** ★★
★★ ⇒ ⇒ ★★ 若客户端需要机器可读地判别，★ **当前实现不提供**（★ 只有文案可判 ★）★★

### 2.2 文案（逐字，来自 `ContextBudgetClientMessage`）

```
request references external state the gateway cannot measure; remove remote-state references or send them inline
```

★ ★★ **这句文案刻意与「超预算」那句分开**（★ 2026-12-07 Codex 事故轮落的 ★）★★：

| 情形 | 文案 | 含义 |
|---|---|---|
| ★ **真的超预算**（★ tokens/bytes 超限 ★） | `input cannot fit the selected bucket budget` | ★ 请求**太大** ★ |
| ★ **不可计量**（★ 本节 ★） | ★ 上面的 `request references external state…` ★ | ★ 请求**量不了**、★ 不是太大 ★ |

★ ⇒ ★★ **两句混用会误导客户端**：★ 「量不了」被说成「太大」⇒ 客户端会去**减小请求**、★★
而正确的处置是**把远程引用改成本地内联** ⇒ ⇒ ★★ 两者的处置完全不同 ★★。

### 2.3 「超预算」与「不可计量」的判别面

| | 真超预算 | 不可计量 |
|---|---|---|
| ★ 触发条件 | ★ 计数 > 桶预算 ★ | ★ 存在 remote 态、★ 且**没有**可信上界 ★ |
| ★ 客户端处置 | ★ 减小请求 ★ | ★ **改成本地内联**（★ 或去掉远程引用 ★） ★ |
| ★ `Retry-After` | ★ 无（★ 减小也不会立刻变小 ★） ★ | ★ 无（★ 不是时间问题 ★） ★ |

---

## 3. 客户端该怎么改（★ 三条，按成本从低到高 ★）

1. ★ **改成内联**：★ 把远程 URL 的内容**下载后以 `data:` URL 传回** ⇒ ⇒ 网关逐字节看得见 ⇒ ⇒
   ★ **照常计量**（★ 注意：★ 高估方向、★ 图片 token 会明显高于字节/5 ★）；
2. ★ **去掉远程引用**：★ 若本次请求并不需要那段外部内容；
3. ★ **换模型/换协议**：★ 某些上游原生支持远程 URL ⇒ ⇒ 此时**不要**再经本网关转发该 URL（★ 除非本网关能计量它 ★）。

★ ⇒ ★★ **两条硬约束（★ 网关侧的安全不变量 ★★）★★：

- ★ **客户端不能自己声明上界**（★ `Spec` 的纪律：★ 「**must come from trusted bucket capabilities, never client claims**」★）
  ⇒ ⇒ ★★ 客户端**无权**通过请求头/参数声明「我这个远程文件只有 100 token」★★
  ⇒ ⇒ ★★ **网关不接受未经实测的声明** ⇒ ⇒ ★★ 这是**刻意**的：★ 声明若可被伪造 ⇒ ⇒ ★★ 网关的预算保证就是假的 ★★；
- ★ ⇒ ★★ 因此「**自己算一个上界并声明**」这条路**不存在** ⇒ ⇒ ★★ 客户端唯一的出路是**让网关看得见**（★ 即内联 ★）★★。

---

## 4. 为什么没有「声明一个上界」这个选项（★ 2026-12-15 的查实 ★）

★ 网关侧确实有一个字段 `Spec.ExternalInputTokens`（★ 「远端外部状态的 token 上界」★），
★ 但它**只能来自可信的桶能力**（★ 能力位表 `credential_model_capabilities` ★），**不能**来自客户端。

★ ★★ **而「可信上界的数值来源」目前不存在**（★ 211 生产库只读实测 ★★）★★：

| 取数路径 | 实测结论 |
|---|---|
| ★ **历史数据推导** | ★ 现网 `request_metrics.image_tokens` 近 7 天 **零行有值** ⇒ ⇒ 网关从未观测到媒体 token 消耗 ⇒ ⇒ **无分布可推** ★ |
| ★ **新探测协议** | ★ 要测出上界必须发**带远程媒体**的请求 ⇒ ⇒ 与能力位探测器自己的纪律（「**不新造探测协议**」）**冲突**；★ 且 opaque 态**根本测不出** ★ |
| ★ **网关侧探测资源大小** | ★ 只覆盖「远程 URL」这一类；★ 且**测的是字节、不是 token**（★ 图片 token 由上游按尺寸换算 ★）⇒ ⇒ **不精确** |

★ ⇒ ⇒ ★★ **结论**：★ 「新增能力位承载 remote 态上界」这条路**当前做不出来** ⇒ ⇒
★★ ⇒ **现行契约就是「remote 态一律 422」** ⇒ ⇒ ★★ **本文档即是该契约的权威表述** ★★。

★ ★★ **而 inline 侧不受影响**：★ 内联媒体**照常被计量与放行**（★ 走 blob 分支 ★）★★。

---

## 5. 自查（★ 客户端侧 ★）

- ★ 收到 **422 ＋ `kind=context_budget_uncountable`** ⇒ ⇒ 就是本文档描述的情形；
- ★ 收到 **422 ＋ 文案「input cannot fit the selected bucket budget」** ⇒ ⇒ 是**真超预算** ⇒ ⇒ 减小请求；
- ★ ⇒ ⇒ **两者不要混为一谈**（★ 处置完全不同 ★）。

★ ★★ 相关实现与测试：★★

- ★ 判据：`internal/contextbudget/inspect.go#classifyExternal` / `#externalTools`
- ★ 计算：`internal/contextbudget/budget.go#CheckWithCounter`
- ★ 文案与状态码：`domains/streaming/executors/context_budget.go#ContextBudgetClientMessage`
- ★ 钉测：`internal/contextbudget/budget_test.go`（★ 含 `TestOtherExternalToolsStillFailClosed` ★）
