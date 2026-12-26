# 第十四轮（L492／第 361 轮）执行状态

## 判据（连续第五轮复审）

第十三轮把脱敏闸前移到 `AuditLog.Record`（唯一写入口）⇒ 本轮复审**「唯一写入口」这个前提本身**。

## 已完成的探针面

### 探针读数汇总（全部实跑，`go test ./mcp/ -run TestProbeR14 -count=1 -v`）

| 探针 | 面 | 读数 | 判定 |
|---|---|---|---|
| PROBE-R14-A | 写出面（scope 无封闭词表） | `POST /mcp/control/keys` 收 `mcp.weird/<pii>` ⇒ **201 原样接收**，注册面存原文 | **确认缺陷**（R-L491-4 移交项） |
| PROBE-R14-B | 审计 `RequestID` 位 | 写入口闸口径清单**没有** `RequestID` ⇒ 明文进审计环 | **确认缺陷**（但生产侧 `RequestID` 由 `newCallID()` 生成 ⇒ 非客户端可控 ⇒ 见下判定） |
| PROBE-R14-C | 审计 `Detail` 键名 | 键名原样（口径清单说「键名是契约 ⇒ 原样」）⇒ PII 形状的键名明文 | **确认**（与 R12-4 的「键名是契约」口径冲突 ⇒ 需**限窄**） |
| PROBE-R14-D | 导出面 / 统计面 | `Stats()` 读的是**脱敏后**那份（`by_tool` 无明文） | **不是缺陷**（闸前移 ⇒ 导出/统计/落盘三面同源） |
| PROBE-R14-E/H | 身份维度位 | `UserID`/`OrgID`/`AgentID` ⇒ 控制面写入的自由文本 ⇒ **明文进 NDJSON 落盘** | **确认缺陷（最重）** |
| PROBE-R14-F | scope 封闭词表**分裂** | `ControlScopes()` **不含** `mcp.write`，但 `writeGranted` 认它 ⇒ 共享凭证路径 `normalizeSharedScopes` **静默丢弃** `mcp.write` | **确认缺陷**（三份词表 ⇒ 写授权在共享凭证路径**不可达**） |
| PROBE-R14-G | 指标 label 基数 | `toolCallsTotal` / `toolLatency` 的 `tool` label ＝ **客户端自填**的 `params.Name` ⇒ 每次新名一条永久序列 | **确认缺陷**（R7-11 同族，但那条只修了 `requests_by_method`） |

### 未确认 / 排除

- `AuditLog.Record` 之外的审计写路径：**零**（`l.ring` 只在 `Record` 里 append）⇒
  「唯一写入口」这个前提**成立** ⇒ ⇒ 本轮的问题不在「还有别的入口」，
  而在「这道闸的**口径清单**漏了哪些位」＋「闸外还有哪些**同类的面**」。
- `ExportJSONL` / `ExportFilteredJSONL` / `Stats()` / `Analyze()`：读的都是
  `l.ring` 里**已脱敏**那份 ⇒ 闸前移的收益成立 ⇒ **零变更**。
