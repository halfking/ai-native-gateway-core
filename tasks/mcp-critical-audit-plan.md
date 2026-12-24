# MCP 网关批判式审计 —— 实施计划

## 目标

对 MCP 网关（`mcp/` 包 + `cmd/gateway/mcp_*.go`）做批判式审计，修正确证的缺陷，
同步文档，提交并合并推送 main，脚本部署 211，产出下一轮提示词与 HTML 总结。

## 审计范围

- `mcp/` 全包（数据面 / 控制面 / 治理链 / 受管上游三层资源 / 分析）
- `cmd/gateway/mcp_gateway.go`、`cmd/gateway/mcp_shared_auth.go`
- `docs/mcp-gateway/*`

## 审计事实（已复核，附落点）

> ★ **方法说明**：每条结论都用**可执行探针**复核过，不靠读源码臆断。
> ★ 探针期间发现**读源码会被脱敏层误导**：F-1 一度被读成「受管连接出站不带
>   凭据」，探针实测 `adapterAuthMode="bearer"` ⇒ **该条不是缺陷**（见下）。

| 编号 | 事实 | 落点 | 判定 |
|---|---|---|---|
| F-1 | 受管连接的出站鉴权模式投影 | `mcp/managed.go#adapter` | ★ **不是缺陷（探针证伪）**：实测 `adapterAuthMode="bearer"` 且密钥已投影 ⇒ 投影正确，**不改** |
| F-2 | 本地工具返回值不过 Redactor ⇒ 记忆原文可外泄 | `mcp/local_tools.go`（上游路径有 `MaskToolResult`，本地路径无） | ★ **确认缺陷（实测 `maskedEmail=false` / `leaksEmail=true`）**＝既有审计 M-05 |
| F-3 | `SetSharedCredentialVerifier(nil)` 不清 `cfg.SharedVerifier` ⇒ 「摘除共享 verifier」不生效 | `mcp/server.go#SetSharedCredentialVerifier` + `mcp/auth.go#sharedCredentialVerifier` | ★ **确认缺陷（实测摘除后仍非 nil）**＝既有审计 M-09 |
| F-4 | **绑定开关在发现面被绕过**：`tools/list` / `resources`转发 / 控制面列表 均只判可见性与适配器允许表，漏判 `bindings` | `mcp/server.go#handleToolsList` / `#handleForward`、`mcp/control.go#handleListAdapters` / `#handleListTools` / `#handleRoutes` / `#handleHealth`、`mcp/catalog.go#ServiceCatalog` | ★ **确认缺陷（本轮新发现）**：实测 `tools/list` 仍列出禁用适配器的工具（toolCount=1）、转发路径**真的打到了上游**（upstreamCalls=1），而同 key 的 `tools/call` 正确 403 |
| F-5 | 未登记上游工具的 `<adapter>__<tool>` 回退分支合成「最宽松」Tool ⇒ 工具级三闸被绕过 | `mcp/server.go#resolveTool` 回退分支 | ★ **确认缺陷**＝既有审计 M-06 |
| F-6 | 自动登记工具写死 `public` + `read` ⇒ 审批闸永不触发、敏感度分析失真 | `mcp/server.go#autoRegister` | ★ **确认缺陷**＝既有审计 M-04 |
| F-7 | 共享 key 的工具/适配器级限制恒空 ⇒ allow-all，比本地 MCP key 更松 | `mcp/auth.go#SharedCredential` 注释已如实登记 | ★ **口径债**：注释已订正，功能未修（需 owner 裁决） |
| F-8 | 业务 key 直连 `/mcp` 恒 401（两套词表不相交） | `cmd/gateway/mcp_shared_auth.go#mcpScopesFromCapabilities` | ★ **需 owner 裁决**（M-01，A/B/C 三方案） |
| F-9 | **脱敏快速路径口径漏判**：`MaskToolResult` 的快速路径只判 `@`/`+`/`sk-`/`Bearer` ⇒ 纯数字 PII（卡号/手机号/身份证）与 `AKIA`/`AIza`/`authorization`/`x-api-key` 形状**原样放行** | `mcp/redact.go#MaskToolResult` | ★ **确认缺陷（本轮新发现）**：实测本地工具返回的 19 位卡号原样出现在 JSON-RPC 响应里（`{"text":"card 777... end"}`） |

## 不改边界

- 不做 `api_keys` schema 变更（M-01 待 owner 裁决）
- 不改 `internal/capability` 词表（其包头明写「两词表不相交是设计」）
- 不代改仓内既有红项
- 不动与 MCP 无关的车道

## 任务清单

- [x] Task 1：受管连接出站凭据投影 —— **探针证伪，不改**
- [x] Task 2：本地工具返回值过 Redactor（F-2）
- [x] Task 3：共享 verifier 摘除语义 + 并发安全（F-3）
- [x] Task 4：发现面与调用面同口径判绑定（F-4）★ 本轮新发现
- [x] Task 5：回退分支收紧 + 自动登记元数据推导（F-5 / F-6）
- [x] Task 6：回归与负控（13 条用例 ＋ 3 组负控实跑变红）
- [x] Task 6b：F-9 脱敏快速路径收紧 ＋ 永久钉测（4 条用例 ＋ 1 组负控实跑变红）
- [x] Task 6c：★ 复审轮 —— 对**测试基础设施本身**做负控（11 组实跑）
  - G-1：源码门判据过粗（「出现过 bindingEnabled」就算有闸）⇒ 改成**配平不变量**
  - G-2：行为用例缺**正向对照**（夹具坏掉 ⇒ 断言恒绿）⇒ 补「未禁用时看得见」
  - G-3：`autoRegister` 只有纯函数单测、缺**接线证据** ⇒ 补端到端接线用例
  - ⇒ N-7b / N-10 两组负控**改前是绿的** ⇒ 「负控变红」必须实跑
- [x] Task 7：文档同步（`docs/mcp-gateway/04-operations.md` ＋ 审计报告）
- [ ] Task 8：台账（AGENTS.md 块 ＋ 完整性基线）
- [ ] Task 9：提交 / 合并 / 推送 main
- [ ] Task 10：部署 211 ＋ 只读验收
- [ ] Task 11：handoff 提示词 ＋ HTML 总结

## 验收口径

- `go build ./...` EXIT=0
- `go test ./mcp/... -count=1` 全绿
- `go test ./cmd/gateway/ -run 'MCP|SharedCredential' -count=1` 全绿
- `go test ./mcp/ -race -count=1` 全绿
- `go vet ./mcp/... ./cmd/gateway/...` 零输出
- `gofmt -l` 改动文件零输出
- 负控：每处修正对应至少一条「撤掉即红」的用例；**且每组都要实跑**
- 负控后：逐文件校验 sha256 与基线一致（还原必须无损）
- 部署后 211 只读验收：`/version`、`/readyz`、`/metrics`
