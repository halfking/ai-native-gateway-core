# MCP 整合任务提示词

本文根据 MCP 治理 handoff 整理可直接交给实现代理的任务提示词。任务按依赖顺序执行，后续任务读取前一任务的提交和验证记录。除非 owner 另行授权，所有任务都保持零生产写、零 schema 变更、零凭据轮换、零部署。

## 公共执行约束

每个任务开始前先读取本文件、`docs/mcp-gateway/04-operations.md`、当前 handoff 和 `AGENTS.md`。先检查分支、基线、未提交变更和测试状态。只修改任务范围内的文件，不回退其他车道的改动。实现采用测试驱动方式，先补能失败的回归测试，再做最小实现。完成后运行任务指定的验证命令，并输出改动文件、行为变化、测试结果、未解决风险和下一任务提示。

## 任务一　共享认证接入

```text
你负责把 MCP 接入主网关现有的 API-key 验证链。

目标
- 复用 domains/authentication.KeyVerifier 的哈希、过期、吊销、状态和租户身份判断。
- 通过 mcp.SharedCredentialVerifier 这类窄接口隔离 mcp 包与网关认证实现。
- 只有显式 mcp.* capability 才能进入 MCP，普通模型 key 必须拒绝。
- 保留独立 cmd/mcp-gateway 未配置共享 verifier 时的本地凭证账本行为。

范围
- mcp/auth.go、mcp/server.go
- cmd/gateway/mcp_shared_auth.go、cmd/gateway/mcp_gateway.go、cmd/gateway/main.go
- 对应认证和注册测试

验收
- 共享 key 的 tenant、user、org、application、client profile 能进入 Identity 和审计事件。
- 未配置、未知、过期、吊销、无 mcp capability 的 key 均 fail closed。
- verifier 后端错误不回退到本地账本。
- 不输出 key 明文，不新增 Prometheus 高基数用户标签。

验证
- go test ./mcp -run 'TestSharedCredential|TestNoSharedVerifier' -count=1
- go test ./cmd/gateway -run 'Test(RegisterMCPGateway|SharedCredential)' -count=1
- go vet ./mcp ./cmd/gateway
```

## 任务二　服务治理与目录发现

```text
你负责为 MCP adapter 和 tool 增加服务级治理与 agent 可读目录。

目标
- 支持服务按 tenant、user、org、team 的 public/team/private 可见性。
- deny 优先于 allow，多维 allow 同时满足，跨 tenant 永远不可见。
- tools/list、tools/call、resources、health、routes、registry 和 GET /tools 必须使用同一套 ACL。
- 增加服务描述、instructions、use cases、tags、work 和 capability 元数据。
- 提供受 mcp.analyze 保护的 GET /mcp/control/catalog。

范围
- mcp/types.go、mcp/policy.go、mcp/server.go、mcp/control.go、mcp/catalog.go
- 对应治理、路由和目录测试
- docs/mcp-gateway/04-operations.md

验收
- 隐藏服务和工具不出现在发现接口，也不能通过直接调用绕过。
- 同名工具和 adapter 的租户归属不会被共享 adapter 覆盖。
- catalog 不返回 endpoint、headers、auth secret 或 ACL 明细。
- topology 返回的 endpoint 清除 userinfo、query 和 fragment 中的凭据。

验证
- go test ./mcp -run 'Service|Catalog|Visibility|Adapter|Route|Resource' -count=1
- go test ./mcp -race -count=1
```

## 任务三　审计维度与分析聚合

```text
你负责把 MCP 调用审计扩展为可解释、租户安全的多维分析。

目标
- 审计记录 application、client profile、workload、team、capability、work、sensitivity 等维度。
- 聚合 service、adapter、tenant、user、org/department、application、workload、tool、capability、work、sensitivity。
- 提供调用数、允许/拒绝/错误数、成功率、P50/P95 延迟、热门原因和最小样本风险提示。
- 分析只使用当前审计 ring 的保留窗口，并在响应中说明 source、retained_events 和 matched_events。
- 业务 key 不能通过 retained_events 或过滤条件推断其他 tenant 的活动量。

范围
- mcp/audit.go、mcp/analysis.go、mcp/types.go、mcp/server.go
- 分析和审计维度测试

验收
- 只有 canonical call event 进入调用率和风险分母，authz、rate、upstream 明细不重复计数。
- tenant 过滤先于其他维度，空值使用稳定的 unknown 分组。
- 分析响应不含凭据、header、endpoint 或高基数 Prometheus label。
- local tools 和失败调用也保留相同的归因维度。

验证
- go test ./mcp -run 'Analysis|Audit|Usage|Dimension|LocalTool' -count=1
- go test -race ./mcp -count=1
```

## 任务四　分析控制面与运维文档

```text
你负责把分析能力暴露为受保护的控制面接口。

目标
- 增加 GET /mcp/control/analysis，并要求 mcp.analyze。
- 支持 tenant-safe 的 user_id、org_id、department、key_id、adapter、tool、application_code、client_profile、workload_id、team、capability、work、sensitivity、outcome、since、until 过滤。
- 业务 key 始终固定在自身 tenant，只有管理员能选择其他 tenant。
- 非法 sensitivity 或 RFC3339 时间返回明确 400，不泄露内部错误。
- 更新 04-operations 文档，解释保留窗口和长期 SIEM 取数边界。

范围
- mcp/control.go、mcp/analysis_control_test.go
- docs/mcp-gateway/04-operations.md

验收
- 无 analyze scope、跨 tenant 查询和未认证请求均被拒绝。
- 管理员可以用 tenant 查询参数或 X-Tenant-Id 选择租户。
- 返回 JSON 结构稳定、字段排序不依赖 map 顺序，且没有秘密字段。

验证
- go test ./mcp -run 'Analysis|Control|Tenant|Scope' -count=1
- go test ./cmd/gateway -run 'Test(RegisterMCPGateway|SharedCredential)' -count=1
```

## 任务五　合并前验证与交接

```text
你负责 MCP 整合的最终验证和交接，不做部署。

目标
- 检查 git diff、staged、unstaged、deleted、untracked 的完整改动面。
- 运行 go test ./mcp ./cmd/gateway -count=1、go test -race ./mcp -count=1、go build ./...、go vet ./mcp ./cmd/gateway、gofmt -l 和 git diff --check。
- 运行 go test ./... -count=1 -timeout 30m，逐项区分本次改动引入的失败与既有环境/守卫失败。
- 只有与 MCP 改动无关的既有失败才可以记录为遗留，任何 MCP 失败必须修复后再合并。
- 写入 task-stop summary，提交分支，merge --no-ff 到 main，push main，并用 git ls-remote 对拍。禁止执行部署脚本。

交接输出
- 基线和最终提交 SHA。
- 通过与失败的命令及退出状态。
- 每个全仓失败的包、测试名、归因和证据。
- MCP 行为变化、未解决风险、后续 handoff 提示词。
```
