# MCP 网关批判式审计 —— 第七轮（Round 7）实施计划

## 起点基线

- 已合入 main：`1fa4915c8d`（L483 台账行）＋ `0d1b985bf9`（R5-1..R5-10 ＋ R6-1..R6-5）
- 工作树已有改动（**本轮继续面**）：`mcp/control.go`、`mcp/proxy.go`、
  新增 `mcp/control_update_patch.go`、`mcp/critical_audit_round7_test.go`、
  `mcp/zz_r7p_verify_test.go`

## 已落地的轮次条目（工作树）

| 编号 | 缺陷 | 修法 | 状态 |
|---|---|---|---|
| R7-1 | 控制面 `PUT /tools/{name}` 值类型解码 ⇒ 未出现字段被清空 ⇒ 审批闸被击穿 | `toolPatch` 指针字段 | 已改，**缺回归** |
| R7-2 | 控制面 `PUT /adapters/{name}` 同款 ⇒ endpoint/auth_mode 被清空 | `adapterPatch` 指针字段 | 已改，**缺回归** |
| R7-3 | 控制面 9 处解码**无请求体上限** ⇒ 8 MiB description 落注册面 | `decodeControlBody` ＋ `MaxBytesReader` | 已改，**缺回归** |
| R7-4 | SSE 取**最后一个** data ⇒ 合法结果被尾随通知顶掉 | `extractSSEData(raw, wantID)` | 已改，**缺回归** |
| R7-5 | 响应 id **从不校验** ⇒ 别人的载荷被当本次结果 | `sseEventMatchesID` ＋ 非 SSE 路径同款校验 | 已改，**缺回归** |
| R7-6 | 4xx（Fatal）**被重试** ⇒ 上游被打两遍 | `retryableUpstreamError` | 已改，**缺回归** |
| R7-7 | 超时被重试 ⇒ 超时预算翻倍 | `retryableUpstreamError` | 已改，**缺回归** |
| R7-8 | 入参方向裸 `json.Unmarshal` ⇒ 大整数被改写 | `decodeArgs` ＋ `injectProtocolMeta` 用 `UseNumber` | 已改，**缺回归** |

## 本轮（Round 7）待办

- [x] T1：给 R7-4..R7-8 补**行为级**回归用例（每条至少一条负控）⇒ 8 条
      （`mcp/critical_audit_round7b_test.go`）
- [x] T2：**批判式复审**每一处既有修复 ⇒ 找「只覆盖了一个面」的漏网
- [x] T3：修 T2 找到的缺陷（新增编号接续）⇒ **R7-12**（适配器 patch 字段不配平）
      ＋ **R7-13**（notification 形态的 `tools/call` 仍记 `AuditKindCall`）
- [ ] T4：负控实跑（改坏 ⇒ 必须变红 ⇒ 还原后 sha256 逐字节一致）
- [ ] T5：读数（build / vet / gofmt / go test / race / lint）
- [ ] T6：文档同步（`docs/mcp-gateway/04-operations.md` ＋ 审计报告）
- [ ] T7：台账（AGENTS.md L484 段块 ＋ 完整性基线行）
- [ ] T8：task-stop-audit ＋ `.acc-task-stop-summary.md`
- [ ] T9：commit / merge --no-ff / push main
- [ ] T10：211 标准脚本部署 ＋ 只读验收
- [ ] T11：handoff 提示词 ＋ HTML 总结

## 不改边界

- 默认 Profile／转发广播聚合／fail-open 只用于外部账本／工具允许表通配语义／
  管理令牌裁决人 `"admin"`／未登记工具由上游裁定
- 零生产写／零 schema 变更／零凭据轮换（部署只换二进制）

## 复审结论（T2）

### R7-12（★ 本轮新发现并已修 ★）：适配器 PUT 的 patch 字段集合**不配平**

- **缺陷**＝R7-2 的 `adapterPatch` **漏掉了 `Adapter` 的 10 个可写字段**
  （`allowed_users` / `allowed_orgs` / `allowed_tenants` / `denied_users` /
  `denied_orgs` / `denied_tenants` / `timeout_ms` / `max_concurrent` /
  `rate_limit_per_min` / `manual`）⇒ ⇒ 那部分字段**永远改不了**
  （请求体里带了也被**静默丢弃**）⇒ ⇒ 「局部更新」只覆盖了**一部分字段**
- **方法论**＝R7-2 修好了「**未提及**的字段被清空」，却引入了「**带了的**字段
  也改不了」⇒ ⇒ 两条缺陷的**交集**才是正确行为
- **实测**＝PROBE-R7-R（修复前）：PUT `{"allowed_users":["bob"],"timeout_ms":1234,…}`
  ⇒ 200 ⇒ 库里仍是 `allowed_users=[alice]`、`timeout_ms=0`
- **HEAD 对照**＝HEAD（值类型解码）时 ACL **能**被改（代价是其余字段被清空）
  ⇒ ⇒ R7-2 是**换了一种坏**，不是「从坏变好」
- **修法**＝补齐 10 个字段（指针形态）＋ **结构性配平门**
  （`TestRound7AdapterPatchFieldCoverage` 用反射比对字段集合
  ⇒ 今后新增 `Adapter` 字段若忘了加进 patch ⇒ 门**立刻变红**）
- **负控**＝摘掉 `allowed_users` / `timeout_ms` ⇒ 两条用例**双双变红** ⇒ 还原后绿

### 已复核但**判为非本轮缺陷**

- **R7-10（候选）**＝`POST /mcp/control/adapters` 同名 upsert 会**抹掉凭据**
  ⇒ 实测 PROBE-R7-S 确认（`auth_secret` 由有变空）
  ⇒ **但** HEAD 行为**相同** ⇒ **不是本轮回归**
  ⇒ 且 legacy 路径**根本没有**设置 `AuthSecret` 的入口（`json:"-"`）
  ⇒ 静态凭据只由**受管连接**（`managed.go`）与 **registry 同步**提供
  ⇒ ⇒ 登记为**遗留**待裁决，不在本轮改（避免扩大改动面）

### R7-13（★ 本轮新发现并已修 ★）：R7-9 的「notification 不记 `AuditKindCall`」**只覆盖了一个分支**

- **缺陷**＝R7-9 把「notification ⇒ 不回响应体」放在 `dispatch` **之后**
  ⇒ 而 `handleToolsCall` / `handleLocalTool` **内部**各自记了一条 `AuditKindCall`
  ⇒ ⇒ 承诺**只覆盖了 default 分支**（`notifications/initialized` 落到 default）
  ⇒ ⇒ 一条 **notification 形态的 `tools/call`**（无 `id`）**仍然**记
  `AuditKindCall` ⇒ ⇒ `AnalysisReport.Calls` / `SuccessRate` **仍被污染**
  ⇒ ⇒ **R7-9 的洞只堵了三分之二**
- **实测**＝PROBE-R7-X（修复前）：一次正常 `tools/call` ＋ 一条 notification 形态的
  `tools/call` ⇒ 审计环 `kind=call` **2 条**（应为 1 条）⇒ 成功率被腰斩成 0.5
- **修法**＝把「本次是 notification」写进 ctx（`withNotification`）
  ⇒ 所有**内层**记 `AuditKindCall` 的地方改走 `callAuditKind(ctx)`
  ⇒ ⇒ **一处开关，三个面**（工具调用／本地工具／错误分支）**同口径**
- **负控**＝撤掉 ctx 标记 ⇒ 两条用例**双双变红** ⇒ 还原后绿

### 本轮修复清单（合计）

| 编号 | 一句话 | 负控 |
|---|---|---|
| R7-1 | 工具 PUT 局部更新（审批闸不再被击穿） | 已有 |
| R7-2 | 适配器 PUT 局部更新（路由/鉴权字段不再被清空） | 已有 |
| R7-3 | 控制面写路径请求体上限（64 KiB） | 已有 |
| R7-4 | SSE 按 id 关联（尾随通知不再顶掉结果） | ★本轮补 |
| R7-5 | 响应 id 校验（别人的载荷不再被当本次结果） | ★本轮补 |
| R7-6 | 4xx 不再被重试（上游不再被打两遍） | ★本轮补 |
| R7-7 | 超时不再被重试（超时预算不再翻倍） | ★本轮补 |
| R7-8 | 入参方向大整数保真（`UseNumber`） | ★本轮补 |
| R7-9 | notification 不回响应体 | 已有 |
| R7-10 | `resources/read` 缺 URI ⇒ 报错不广播 | 已有 |
| R7-11 | 方法名指标改用 body（防基数被撑爆） | 已有 |
| **R7-12** | **适配器 patch 字段与 `Adapter` 配平** | ★本轮修 |
| **R7-13** | **notification 形态调用不进调用分析口径** | ★本轮修 |



