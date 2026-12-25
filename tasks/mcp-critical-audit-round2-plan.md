# MCP 网关批判式审计（第二轮）—— 实施计划

## 目标

对 MCP 网关（`mcp/` 包 ＋ `cmd/gateway/mcp_*.go`）做**新一轮**批判式审计，
修正证实缺陷，同步文档，台账落笔，提交/合并/推送 main，脚本部署 211，
产出下一轮 handoff 提示词与 HTML 图表总结。

## 与上一轮（L474 前一轮）的边界

上一轮已完成 F-1..F-9 九条事实的复核与修复（绑定闸口径统一、脱敏快速路径收紧、
共享 verifier 摘除语义、治理元数据推导、复审轮负控加固），代码已合入 `main`
（`3944e4c1a5`）并推送 `origin/main`。上一轮**未做**：台账落笔、211 部署、
handoff、HTML 总结 ⇒ 本轮一并收口。

本轮**不复做**上一轮已定案的事实，只做**新事实**（探针复核的新缺陷）
与**上一轮修复的残留回归**。

## 方法（继承上一轮）

1. **探针优先**：每条待核事实先写最小可执行探针，用真实网关＋真实上游观测行为。
2. **负控必实跑**：每处修正配「撤掉即红」的用例，且实际撤掉跑一遍。
3. **守门人自审**：检查测试基础设施本身是否有洞（上一轮 G-1..G-3）。

## 事实定案（探针实证，2026-12-25）

| 编号 | 事实 | 探针读数 | 判定 |
|---|---|---|---|
| R-F1 | **转发面（resources/prompts）出参不过脱敏器**：上游返回的凭据/PII 原样回给调用方 | PROBE-F：`{"text":"email alice@example.com card 4111111111111111"}` 原样出现在响应 | ★ **确认缺陷**（与 M-05 同族，脱敏闸只挂在 `tools/call` 分支） |
| R-F2 | **转发面无审计事件**：一次成功的上游转发在审计环里查无此记录 | PROBE-I：auditBefore=1 → auditAfter=1，环里只有 `kind=key` 事件 | ★ **确认缺陷**（审计链断口；上游真被调用了却无痕） |
| R-F3 | **转发面吞掉上游错误**：上游返回 4xx/5xx 时 `handleForward` 直接 `continue` ⇒ 调用方拿到 200 + 空结果 | 读码 + PROBE-H 佐证 | ★ **确认缺陷**（静默失败；上游故障被伪装成「没有资源」） |
| R-F4 | **`resources/read` 的结果形状被吞**：MCP 规范用 `contents`，`mergeListResult` 只认 `resources`/`prompts` ⇒ `resources/read` 恒返回 `{}` | PROBE-H：上游返回 `{"contents":[...]}` ⇒ 网关回 `{"result":{}}` | ★ **确认缺陷**（功能不可用） |
| R-F5 | **本地工具在 `tools/list` 不受 scope 约束**：只有 `mcp.manage` 的 key 也能看到 `sensitivity=high` 的本地工具 | PROBE-G：manage-only key 的 tools/list 里出现 `local_secret_tool` | ★ **确认缺陷**（发现面与调用面口径分裂；上游分支走 `visibleTo` 有 scope 闸，本地分支没有） |
| R-F6 | **审批凭据不带工具名即可覆盖任意工具**：`checkApproval` 对 `approval.Tool == ""` 跳过工具覆盖校验 | PROBE-D：一条 `Tool=""` 的审批放行了 `memora__search_memory` | ★ **确认缺陷**（审批粒度可被稀释） |
| R-F7 | 远端账本「key 不在账本」⇒ 401 | PROBE-A：401 | ★ **非缺陷**（`authenticate` 对 `Found=false` 返 401） |
| R-F8 | 远端账本不可达 ⇒ fail-open 放行，但 tools/call 仍 403 | PROBE-B：tools/list 200（空清单）、tools/call 403 `missing scope mcp.execute` | ★ **非缺陷**（fail-open 身份无 scope ⇒ 调用面自然拒绝；与既有契约一致） |
| R-F9 | 共享适配器的自动登记工具落在共享面 | PROBE-E：`store.GetTool(default)` 与 `store.GetTool("")` 都能取到（`memoryStore.GetTool` 本就有共享回退） | ★ **非缺陷** |

## 任务清单

- [x] Task 1：审计范围确定 ＋ 探针扫描（数据面 / 控制面 / 治理链 / 受管上游 / 分析 / 账本）
- [x] Task 2：事实定案与判定（探针实证 9 条：6 确认缺陷 / 3 证伪）
- [x] Task 3：修复已确认缺陷 ＋ 回归用例 ＋ 负控实跑
- [ ] Task 4：文档同步（`docs/mcp-gateway/04-operations.md` ＋ 审计报告 md ＋ HTML）
- [ ] Task 5：台账落笔（AGENTS.md 块 ＋ 完整性基线 ＋ 必要归档腾体积）
- [ ] Task 6：提交 / 合并 / 推送 main
- [ ] Task 7：部署 211 ＋ 只读验收
- [ ] Task 8：handoff 提示词 ＋ HTML 图表总结

## 第二轮追加事实（A 系列，探针实证 2026-12-25）

第一轮（R-F1..R-F9）修复过程中**自身引入**或**暴露**的新缺口，
与 R-F 系列同批修复、同批负控：

| 编号 | 事实 | 探针读数 | 判定 |
|---|---|---|---|
| A-1 | **`resources/read` 恒返回 `{}`**（R-F7 与 R-F4 互相抵消） | PROBE-H：上游回 `{"contents":[…]}` ⇒ 网关回 `{"result":{}}`；PROBE-N：两上游同名 URI 内容被混在一起 | ★ **确认缺陷**（初版按 URI host 段匹配适配器 ⇒ 几乎永远判不中 ⇒ 全部上游被跳过） |
| A-2 | **数字型 PII 破坏 JSON** ⇒ HTTP 200 + 空 body | PROBE-Q：上游回数字型卡号 ⇒ 文本级脱敏产出非法 JSON ⇒ 网关写出空响应体 | ★ **确认缺陷** |
| A-2b | **结构化脱敏改写未脱敏数据** | PROBE-R：`12345678901234567890` ⇒ `...67000`；`1.50` ⇒ `1.5`；map 键序被重排 | ★ **确认缺陷**（修法：逐字面量重写） |
| A-2c | **脱敏后键名碰撞** ⇒ 重复键 ⇒ 静默丢数据 | PROBE-C4：两个不同原键脱敏成同一占位符 ⇒ 解析后只剩 1 个键 | ★ **确认缺陷**（修法：同对象内 `#2` 后缀） |
| A-3 | **转发成功被记成工具调用** | PROBE-I：一次 `resources/list` 产生 `kind=call` 事件 ⇒ `Calls=1` | ★ **确认缺陷**（口径污染：资源读取被算成工具调用） |
| A-4 | **审批生命周期零审计** | PROBE-O：创建＋裁决后 `auditBefore=0 → auditAfter=0` | ★ **确认缺陷**（高敏工具的唯一放行凭据查无此记录） |
| A-5 | **本地工具可见性判定丢请求 ctx** | 代码审查：`keyAllowsToolWithKernel(context.Background(), …)` | ★ **确认缺陷**（内核裁决拿到空 ctx） |
| A-6 | **转发面大整数被静默改写** | PROBE-S：`9007199254740993` ⇒ `...992`；20 位 ID ⇒ `...67000` | ★ **确认缺陷**（20 位不被银行卡规则脱敏 ⇒ 精度损失直达调用方） |
| A-1c | **归属已判定但目标不可见 ⇒ 200 + 空结果** | PROBE-C1：`upstreamCalls=0` 且 `status=200` | ★ **确认缺陷**（修法：403 `forward_target_forbidden`） |
| R-F6c/f | **裁决人字段口径分裂** | PROBE-C2：无 UserID 的 key 裁决后 `decided_by=""` 而 `requester=<keyID>` | ★ **确认缺陷**（修法：主体标识统一走 `approvalPrincipal`） |

## 负控实跑读数（Task 3）

每组负控＝「把修复点从源码摘掉 ⇒ 对应用例必须变红 ⇒ 还原后 sha256
与基线一致」。

| 组 | 撤掉的修复点 | 实跑结果 |
|---|---|---|
| NC-1 | R-F6 审批工具绑定闸 | **红**：`an approval without a tool was accepted: status=200` |
| NC-2 | R-F6e 主体绑定闸 | **红**：`another principal used an approval with an empty requester: status=200` |
| NC-3 | R-F6d 自批禁令 | **红**：`a business key approved its own high-sensitivity request` |
| NC-4 | R-F6b 服务端推导 requester | **红**：×2（`requester = "", want "alice"`／`requester is empty`） |
| NC-5 | R-F5 本地工具 scope 闸 | **红**：`manage-only key can see a high-sensitivity local tool` |
| NC-6 | R-F3 上游错误不再静默吞 | **红**：`upstream failure was masked as success: status=200` |
| NC-7 | R-F1 转发面脱敏 | **红**：`forward path did not redact upstream content`（邮箱＋卡号原样） |
| NC-8 | A-3 转发成功记 `AuditKindCall` | **红**：`forward was counted as a tool call: Calls=1` |
| NC-9 | A-1c 归属不可见 403 | **红**：`status=200, want 403` |
| NC-10 | A-6 `UseNumber` 数字保真 | **红**：×2（`9007199254740993` ⇒ `...992`／20 位 ⇒ `...67000`） |

★ 还原后 4 个生产文件 sha256 与基线**逐字节一致**（`ef91e639…`／`a7c7bf71…`／
`980a8cc2…`／`96ee81cd…`）。

## 验收口径

- `go build ./...` EXIT=0
- `go test ./mcp/... -count=1` 全绿
- `go test ./cmd/gateway/ -run 'MCP|SharedCredential' -count=1` 全绿
- `go test ./mcp/ -race -count=1` 全绿
- `go vet ./mcp/... ./cmd/gateway/...` 零输出
- `gofmt -l` 改动文件零输出
- 负控每组实跑变红 ＋ 还原后 sha256 与基线一致
- 台账门 `go test ./scripts/ursmcheck/` 全绿
- 部署后 211 只读验收：`/version`、`/readyz`、`/metrics`
