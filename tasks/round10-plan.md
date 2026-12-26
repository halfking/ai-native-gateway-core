# MCP 网关批判式审计 —— 第十轮（Round 10）实施计划

## 起点基线

- `HEAD` ＝ `4656352756`（L487 台账笔；第九轮代码笔 `ef9929fd45` 已合入 main）
- 号段：`L488`／「第 357 轮」四查全 0 ⇒ 沿用

## 本轮定位

第九轮把「复审上一轮的修法本身」这条方法跑通了 ⇒ 第十轮**继续复审第九轮**，
但**重点转向「第九轮修完之后，剩下的同类面还有哪些没盖住」**。

★ 方法论的一句话 ★：**上一轮修了「一条路」，这一轮问「这一类路有几条」。**

⇒ 复审对象＝**第九轮的五条修复**（R9-1 / R9-2 / R9-3 / R9-4 / R9-5 + R9-6）
⇒ 判据＝**同一个类的其余入口**是否都盖住了。

## 本轮待办

- [x] T1：复审 R9-5（schema 结构感知脱敏）⇒ 找出**容器内部**漏过
- [x] T2：复审 R9-1（适配器脱敏）⇒ 找出**兄弟自由文本字段**漏过
- [x] T3：复审 R9-2（单条工具视图脱敏）⇒ 找出**写响应面**漏过
- [x] T4：复审 R9-4（可信代理判定）⇒ 找出**取哪一跳**与**X-Real-IP 可伪造**两处新洞
- [x] T5：修 T1–T4
- [x] T6：负控实跑（7 组，改坏 ⇒ 必须变红 ⇒ 还原后 sha256 逐字节一致）
- [x] T7：读数（build / vet / gofmt / go test / race / cmd/gateway 子集）
- [x] T8：文档同步（`docs/mcp-gateway/04-operations.md` 第 57–59 条 ＋ 4 行排障 ＋ env 参考行）
- [x] T9：台账（AGENTS.md L488 段块 ＋ 完整性基线行）
- [x] T10：commit / merge --no-ff / push main
- [x] T11：211 标准脚本部署 ＋ 只读验收
- [x] T12：handoff 提示词（下一轮）
- [x] T13：HTML 图表总结（改动 ＋ 遗留）

## 本轮定案的缺陷

| 编号 | 缺陷 | 修法 |
|---|---|---|
| R10-1 | schema 的**容器内部**不过脱敏器：`default` / `example` 的值是**对象或数组**、以及 `examples` 的**对象元素** ⇒ 内部字符串原样回出 | 容器帧继承「在自由文本位之内」的标记（`schemaFrame.inFreeText`）⇒ 容器**内部**的**字符串值**该遮、**键名**仍原样 |
| R10-2 | 控制面**写响应面**不过脱敏器：`POST /adapters`、`PUT /adapters/{name}`、`POST /tools`、`PUT /tools/{name}` ⇒ 原样回出注册面原文（且 `PUT` 是局部更新 ⇒ 回出的是**既有存储原文**） | 四个写响应面统一走 `maskAdapterForControl` / `maskToolForControl` |
| R10-3 | 适配器的**兄弟自由文本字段**不过脱敏器：`DisplayName` / `UseCases` / `Tags` / `Work` ⇒ 同样来自上游自述 ⇒ 口径分裂 | `maskAdapterForControl` 覆盖**六个**自由文本字段（新增 `maskControlTexts` 处理数组形态） |
| R10-4 | 引导面可信代理判定**两处新洞**：① XFF 取**第一跳** ⇒ nginx 用 `$proxy_add_x_forwarded_for` ⇒ 第一跳是**客户端自己写的** ⇒ 仍可伪造；② **`X-Real-IP` 优先采信** ⇒ 211 的 nginx `map $http_x_real_ip` 对客户端自带头**原样透传** ⇒ 同样可伪造 | 改走**互证**口径：XFF 取**右端向左第一个非可信代理跳**；`X-Real-IP` 必须**合法且与之相等**才采信；无 XFF ⇒ 不采信 |
| R10-5 | `/catalog` 面的三组数组**从原文克隆**（`cloneStrings(adapter.UseCases)`）⇒ 目录面又漏 | 改用**脱敏后**的那份（`maskedAdapter.UseCases` 等） |

## 不改边界

- 默认 Profile／转发广播聚合／fail-open 只用于外部账本／工具允许表的通配语义／
  管理令牌裁决人 `"admin"`／未登记工具由上游裁定
- 零生产写／零 schema 变更／零凭据轮换（部署只换二进制）
- `domains/secretmask` 的 20 字符下限**不动**（那是刻意的防误伤）
- `middleware.resolveClientIP` 的「X-Real-IP 优先」**不动**
  （★ 它的调用方是主网关 ⇒ 有 `origin.client_ip` 中间件兜底 ⇒ 口径有意不同 ★）
- 适配器 `Name` / `Endpoint` / `Capability` / `Visibility` 等**结构化治理元数据**不动
- 上游错误的 JSON-RPC 错误码仍是 -32000

## 本轮实测证据（PROBE）

- `PROBE-R10-S1..S9`：schema 容器漏法（default 标量**已遮** vs default 对象/数组、examples 对象元素、example 对象/数组 **漏**）
- `PROBE-R10-A`：GET 单条适配器面**已遮** vs `PROBE-R10-B`：PUT 响应面**漏**
- `PROBE-R10-C1..C3`：GET 单条工具面**已遮** vs POST/PUT 响应面**漏**
- `PROBE-R10-D1`：适配器六个自由文本字段 ⇒ 四个**漏**
- `PROBE-R10-X1/X2`：XFF 第一跳被采信 ⇒ **可伪造**
- `PROBE-R10-XREAL`：`X-Real-IP` 被采信 ⇒ **可伪造**
