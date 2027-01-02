# MCP 网关能力矩阵（开源对标 + 实施状态）

> 日期：2026-11-09
> 对标对象与来源见 §1；「本仓状态」口径：**已实现**（本仓有代码且有测试证据）/ **部分**
> （有实现但语义有边界）/ **未做**（明确登记为后续增强）。

## 1. 开源对标（事实与来源）

| 项目 | 仓库 / 文档 | 许可 | 语言 | 定位 |
|---|---|---|---|---|
| Microsoft MCP Gateway | https://github.com/microsoft/mcp-gateway | MIT | C# | K8s 上的 MCP 反向代理 + 管理面；**无状态**按请求路由；adapters/tools CRUD；Agents & Sessions（预览） |
| IBM ContextForge | https://github.com/IBM/mcp-context-forge | Apache-2.0 | Python | 注册中心 + 联邦代理 + 41 个治理插件；协议覆盖最广；RFC 9728 / 8707 / 7591 / 8414 规范族 |
| Docker MCP Gateway | https://github.com/docker/mcp-gateway | MIT | Go | 容器级信任边界 + MCP Catalog/Toolkit |
| MCPJungle | https://github.com/mcpjungle/MCPJungle | MPL-2.0 | Go | 轻量自托管网关；工具规范化命名 `<server>__<tool>`；独立 tool-group 端点 |
| agentgateway | https://github.com/agentgateway/agentgateway | Apache-2.0 | Rust | MCP + A2A + LLM 统一代理；CEL 策略引擎 |
| mcp-gateway-registry | https://github.com/agentic-community/mcp-gateway-registry | Apache-2.0 | Python | nginx 数据面 + FastAPI 控制面；per-user 3LO/OBO 出向鉴权；RFC 8693 |
| lasso mcp-gateway | https://github.com/lasso-security/mcp-gateway | MIT | Python | 插件式护栏：PII/令牌掩码、prompt injection |
| Kong AI MCP Proxy | https://developer.konghq.com/plugins/ai-mcp-proxy/ | 商业（AI Gateway Enterprise 专有插件） | Lua | 把 MCP 接入既有 API 网关插件生态（4 种模式） |
| Azure API Management MCP | https://learn.microsoft.com/azure/api-management/mcp-server-overview | 商业 | — | REST-as-MCP + 外部 MCP server 代理治理 |

> 商业边界说明：Kong 的 `ai-mcp-proxy` 插件与 Azure APIM 的 MCP 能力**不在开源仓库中**
> （Kong OSS 的 `kong/plugins` 只有 `ai-proxy`/`ai-prompt-*` 等 6 个 AI 插件），
> 因此其特性不计入「可自建复现」的基线。

## 2. 基线能力清单（可直接当验收项）

### 2.1 协议与路由

- [x] Streamable HTTP 入口（JSON-RPC 2.0 over HTTP）— `POST /mcp`
- [x] 上游 Streamable HTTP 接入（含 SSE 响应解析）— `mcp/proxy.go`
- [ ] 上游 stdio / SSE 传输归一化 — **未做**（登记）
- [ ] REST/gRPC 虚拟化为工具 — **未做**（marketing 侧已有 http-adapter 骨架）
- [x] 多上游聚合 + 工具命名空间化（`<adapter>__<tool>`）
- [x] 按分组暴露工具子集（`?group=`）
- [x] 无状态路由（协议元数据随请求携带，不依赖 session 亲和）
- [x] 无状态为默认、有状态显式开启 — 本仓只提供无状态（有意取舍，避免多副本粘性问题）

### 2.2 认证与授权

- [x] 入站 API key（`Authorization: Bearer` / `X-Api-Key`）
- [x] 入站 scope 动作位（`mcp.read` / `mcp.execute` / `mcp.admin` / `mcp.register` / `mcp.manage` / `mcp.analyze` / `mcp.topology`）
- [x] RFC 9728 受保护资源元数据（`/.well-known/oauth-protected-resource`）
- [x] 两层工具授权：可见性（private/team/public）+ 动作位（read/execute）
- [x] 「key × 工具」允许表（deny-wins，空表＝不收口）
- [x] 一 key 多后端单边禁用（bindings）
- [x] 外部账本 fail-open（远端不可达 ⇒ 放行 + 审计）
- [x] 凭证签发 / 轮换 / 吊销（明文一次性、摘要存储、吊销即时生效）
- [x] 零凭据引导面（apply 幂等 + IP/设备双维限流 + 自动批准 / 人工批准 / 一次性 claim）
- [ ] RFC 8707 `resource` 参数 + 入站 audience 校验 — **未做**（需要 IdP 侧配合）
- [ ] RFC 7591 动态客户端注册 / RFC 8414 AS 元数据发现 — **未做**
- [ ] 出向 OAuth 2.1（3LO/OBO）、RFC 8693 令牌交换 — **未做**
- [ ] CEL 策略引擎 — **未做**（以三层策略替代）
- [x] 企业 IdP 接入路径：外部账本（ACC 兼容）+ Bearer 凭证由 IdP 侧签发后写入注册面
- [x] 主网关注入共享 API-key verifier（`cmd/gateway/mcp_shared_auth.go` ＋ `mcp/server.go` 的 `SharedCredentialVerifier`：共享 verifier 为数据面/控制面唯一凭证源；未配置时回落本地凭证账本）

### 2.3 治理

- [x] 参数白名单
- [x] JSON Schema 入参校验（复用仓内 `santhosh-tekuri/jsonschema/v6`）
- [x] 工具级速率限制（按 key×类别 + 按工具覆盖 + 适配器全局）
- [x] 并发上限（适配器 `MaxConcurrent`：`tools/call` 非阻塞准入，满则 429 / `-32002` / `data.max_concurrent`；2027-01-02 落地）
- [x] 超时（适配器级 + 工具级覆盖）
- [x] 重试（只读类 1 次，写类不重试）
      - ★ 2026-12-26 第七轮补充：重试只针对**可重试**的失败
        （★ 4xx 与**超时**一律**不重试** ⇒ 见 04-operations 第 42 条 ★）
- [x] 熔断（closed/open/half-open，按适配器）
- [x] 敏感度分级（read/write/high）与分级审批凭据
- [x] 注册期治理（工具元数据可登记：可见性、敏感度、分组、参数白名单）
- [x] MCP 服务目录（`GET /mcp/control/catalog`，需 `mcp.analyze`，按租户与身份过滤）
- [x] 多维使用与安全分析（`GET /mcp/control/analysis`，需 `mcp.analyze`）
- [x] 上游只读视图（`GET /mcp/control/providers`、`/mcp/control/connections`、`/mcp/control/credentials`，需 `mcp.register`；单条为同名路径追加 `/{id}`）
- [ ] 插件式治理中间件（可插拔 hook 链）— **部分**：治理链按闸位切分，但未提供第三方插件接口

### 2.4 数据安全

- [x] 出参凭据掩码（复用 `domains/secretmask`）
- [x] 出参 PII 掩码（邮箱/手机/身份证/银行卡，可关闭）
- [x] 审计可归因（租户/组织/用户/凭证/智能体/工具/适配器/请求 ID/耗时/结果）
- [x] 审计导出（NDJSON，SIEM 友好）+ 环形缓冲 + 可选 JSONL 落盘
- [ ] Prompt injection 检测 — **未做**（仓内 `domains/promptinjection` 依赖 DB 规则，未接入）

### 2.5 可观测性

- [x] Prometheus（沿用既有 `mcp_gateway_*` 指标名 + 21 个治理指标）
- [x] 结构化审计日志
- [x] 独立健康检查（`/health` 含上游适配器与熔断状态；`health_source`=probe/passive、`last_probe` 主动探测结果、`last_passive_call` 最近一次 `tools/call` 被动结果——两者共用同一 `error_kind` 枚举；被动单次失败不改 `healthy` 判定）；主动探测先发 JSON-RPC `ping`，仅当 ping 完成但 HTTP 非 2xx（且非 401/403/429）时回退发一次 `initialize`（`protocolVersion` 取适配器配置、缺省 `ProtocolVersion`；ping 与回退共用同一 3s 预算）；回退交换拿到确定 HTTP 状态码才覆盖 ping 的状态码，其传输失败（含预算耗尽）保留 ping 的确定状态码；探测请求按数据面同序带 `adapter.Headers` 静态头（可覆盖默认 Content-Type/Accept/UA）与鉴权头（bearer/apikey；`auth_mode=llm_gateway` 由网关按适配器租户签只读 service JWT、不含 `memory.write`，无 issuer 时返回 422 + `error_kind=config` 且不发请求）；不解析 JSON-RPC/SSE 响应体，也不建立完整会话）
- [x] 运营看板（`/mcp/admin`，自包含 HTML）
- [ ] OpenTelemetry trace — **未做**（仓内已有 OTel 依赖，接入留待后续轮次）

### 2.6 多租户与生命周期

- [x] 多租户隔离（租户维资源归属 + 共享资源回退）
- [x] 跨租户同名工具不泄露（`GetToolAnyTenant` 判定）
- [x] Key 到期与最近使用治理视图（2027-W01 R3 收尾）：`GET /keys` 在原有脱敏字段上附加只读派生字段 `lifecycle`(active/expired/revoked/inactive，状态优先)、`active`/`expired`（与 `Key.Active(now)` 同口径）、`expiring_soon`（7 天窗口）、`never_used`、`expires_in_seconds`、`last_used_age_seconds`，并返回同口径 `summary` 与 `as_of`；`usage` 明确 `available=false`、`calls`/`tokens=null`、`source=unavailable`（按 Key 调用量/令牌计数无数据源：`TouchKey` 只写 `LastUsedAt`；不从 200 条内存审计环估算）；不落盘、不改授权、不改 `POST /keys` 等既有契约
- [x] 适配器生命周期：硬删 `DELETE /adapters/{name}`（清墓碑与探测快照/历史）、软删归档 `POST /adapters/{name}/archive` 与恢复 `POST /adapters/{name}/restore`（需 `mcp.manage`；墓碑为独立 `archived` map，旧 store 文件缺该字段由 `ensureMaps` 兜底；归档后 `tools/list`、`tools/call`、`catalog`、`routes`、`health`、`upstreams`、健康检查、探测历史与 registry 同步（`skip_archived`）一律退场；归档态同名创建/更新 409，managed 连接 409；归档清理集与硬删对齐：工具缓存、熔断、被动状态、探测快照/历史；归档/恢复幂等且审计各记一次；归档保留名字占用：同名 legacy 重建与受管连接创建（`managedInput.apply` 按 legacy map 键判冲突）需先 restore 或硬删）
- [x] 批量启停（2027-W01 R3 续片）：`POST /adapters/state/batch`（需 `mcp.manage`；请求 `{"names":[...],"enabled":true|false}`，`enabled` 缺省/null 400，names 去重/非空/上限 20，results `{name,ok,enabled?,changed,error?,error_kind?}`；逐项部分成功整体 200；归档/受管连接逐项 conflict，跨租户共享回退 `tenant_mismatch` 并留 Authz 审计；成功变更项只改 Enabled/UpdatedAt、保留 AuthSecret/CreatedAt、invalidateToolCache、审计 `adapter_enabled`/`adapter_disabled`，幂等不写库不记审计；无前端消费；未现网实测）
- [x] 凭证吊销即时生效；离职回收的落点（吊销 API + 外部账本接管）
- [ ] SCIM/HR 事件自动回收 — **未做**（需 IdP 侧）
- [ ] Session 管理（无状态默认）— 本仓只提供无状态

## 3. 已知边界（诚实登记）

| 边界 | 影响 | 处置 |
|---|---|---|
| 注册面默认在内存（未配 `MCP_GATEWAY_STORE_FILE` 时） | 进程重启后凭证、注册项与最近探测快照丢失（文件存储模式探测快照持久化在 `probe_states`） | 生产必须配置文件路径或接外部账本（`MCP_GATEWAY_LEDGER_URL`） |
| 适配器并发上限仅约束 `tools/call` | 列表/转发类上游调用不计入 `MaxConcurrent` | 2027-01-02 已接入 `tools/call`（与令牌桶同层，进程内计数；多实例需外部协调） |
| 被动归类状态仅进程内（`last_passive_call`） | 进程重启即清空；不落盘（与熔断器同属运行期状态） | 主动探测快照可经 Store 持久化（`probe_states`）；被动状态只作 `/health` 归类证据 |
| 主动探测仅判 HTTP 活性（`ping`，非 2xx 时回退一次 `initialize`） | 不解析 JSON-RPC/SSE 响应体（200+JSON-RPC error 仍算活）；只试一个 `protocolVersion`（适配器配置，缺省 `ProtocolVersion`），拒绝该版本的服务仍可能误判；静态头按数据面同序转发（可覆盖默认 Content-Type/Accept/UA）；`auth_mode=llm_gateway` 探测由网关按适配器租户签只读 service JWT（不含 `memory.write`），无 issuer 时 422+`config` 且不发请求；`status_code` 为最终生效那次交换的状态码 | 状态型服务可判活；401/403/429 不回退（鉴权失败/限流不二次请求）；需完整会话握手的上游仍需看 `last_probe.error_kind` 与 `probe-history` |
| MCP Key 按 key 调用量/令牌计数无数据源 | `GET /keys` 的 `usage.available=false`、`calls`/`tokens` 为 null（只读治理视图只提供 `last_used_at`/`expires_at` 派生字段与生命周期汇总）；受管凭据（managed credentials）同样无 expires/last_used 字段 | 按 Key 用量台账口径待 owner 决策：新增 Store 计数字段（需评估写热路径/持久化/多实例）或接外部账本聚合；不得用内存审计环伪造用量数字 |
| 适配器归档墓碑随 Store 持久化 | 未配 `MCP_GATEWAY_STORE_FILE` 时 Store 走内存：重启后墓碑与注册项一起丢失（已归档适配器的数据本体在文件模式 `archived` map 中保留，硬删才删数据）；归档保留名字占用（受管连接创建仍按 legacy map 键判同名冲突，需先 restore 或硬删）；`GET /adapters?include_archived=true` 租户 key 可见范围内共享归档条目（脱敏视图，不含 endpoint/headers）；fileStore 归档/恢复落盘失败时内存态先变（与既有 `PutAdapter` 同款） | 生产配置 `MCP_GATEWAY_STORE_FILE`；内存模式重启后需重新归档（211 当前未配 `MCP_*` ⇒ 实测仍为内存 Store） |
| 工具结果缓存未实现 | 读类工具重复调用会打到上游 | 已登记（见 03-legacy-merge-map §5） |
| 审批凭据通过请求头传递 | 需要客户端配合改造 | 与审批队列（RedClaw/ACC）集成后由 SDK 注入 |
| 出参脱敏是模式匹配 | 非规范形态的凭据可能漏网 | 与仓内 `secretmask` 同级风险，已在代码注释中声明 |

## 4. 验证矩阵

| 层 | 内容 | 入口 |
|---|---|---|
| L1 | Go 单测/集成测（治理链、存储、策略、账本、控制面、看板） | `go test ./mcp/...` |
| L2 | 真实进程 + 真实 HTTP 的 API 场景（S01–S31） | `bash tests/mcp-gateway-maestro/run.sh` |
| L3 | 浏览器逐页断言（运营看板） | `maestro/flows/10-mcp-gateway.yaml` |
