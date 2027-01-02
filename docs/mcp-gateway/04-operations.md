# MCP 网关运维说明（环境变量 · 部署 · 安全）

> 日期：2026-11-09

## 1. 环境变量

全部变量都有默认值 ⇒ 不配置任何变量时网关仍可启动（仅控制面不可用）。

| 变量 | 默认 | 说明 |
|---|---|---|
| `MCP_GATEWAY_ENABLED` | `true` | 是否挂载 MCP 网关。关闭 ⇒ 路径落 404（语义＝未部署该子系统） |
| `MCP_GATEWAY_STORE_FILE` | 空 | 注册面持久化文件（空＝内存，重启丢失）。生产必须配置 |
| `MCP_GATEWAY_AUDIT_FILE` | 空 | 审计 JSONL 落盘路径（空＝只留内存环形缓冲 200 条） |
| `MCP_GATEWAY_ADMIN_TOKEN` | 空 | 控制面管理令牌。**为空 ⇒ 控制面整体 503** |
| `MCP_GATEWAY_DEFAULT_TENANT` | `default` | 默认租户 |
| `MCP_GATEWAY_RATE_LIMIT_PER_MIN` | `0` | 每 key 兜底限流（0＝不限；类别限流优先生效） |
| `MCP_GATEWAY_READ_RATE_LIMIT` | `120` | 读类工具每分钟上限（按 key×类别） |
| `MCP_GATEWAY_WRITE_RATE_LIMIT` | `30` | 写类工具每分钟上限 |
| `MCP_GATEWAY_LLM_RATE_LIMIT` | `10` | LLM 类工具每分钟上限 |
| `MCP_GATEWAY_TOOL_TIMEOUT_MS` | `30000` | 上游调用默认超时（适配器可覆盖） |
| `MCP_GATEWAY_MAX_BODY_BYTES` | `1048576` | 请求体上限（字节）。超限 ⇒ HTTP **413** + JSON-RPC **-32004**（沿用既有 mcp-gateway 契约；此前是静默截断 ⇒ 表现为 JSON 解析失败，把真因掩盖了） |
| `MCP_GATEWAY_AUTO_REGISTER` | `true` | tools/list 时自动登记发现的工具 |
| `MCP_GATEWAY_MASK_PII` | `true` | 出参 PII 掩码（凭据掩码始终开启） |
| `MCP_GATEWAY_LEDGER_URL` | 空 | 外部账本地址（如 ACC）。设置后凭证校验走远端（fail-open） |
| `MCP_GATEWAY_LEDGER_TOKEN` | 空 | 外部账本内部共享密钥（`X-Internal-Token`）。**与 LEDGER_URL 必须同时设置** |
| `MCP_GATEWAY_LEDGER_CACHE_MS` | `10000` | 外部账本查询缓存 TTL |
| `MCP_GATEWAY_CIRCUIT_FAILURES` | `5` | 熔断打开的连续失败阈值 |
| `MCP_GATEWAY_CIRCUIT_OPEN_SECONDS` | `30` | 熔断冷却时长 |
| `MCP_GATEWAY_BOOTSTRAP_ENABLED` | `false` | 免认证引导面开关（apply/status/claim 免管理令牌） |
| `MCP_GATEWAY_BOOTSTRAP_AUTO_APPROVE` | `true` | 引导申请是否自动批准 |
| `MCP_GATEWAY_BOOTSTRAP_AUTO_APPROVE_DEVICES` | 空 | 仅这些设备自动批准（空＝不按设备区分） |
| `MCP_GATEWAY_BOOTSTRAP_APPLY_IP_LIMIT` | `10` | 每 IP 每 10 分钟申请上限 |
| `MCP_GATEWAY_BOOTSTRAP_APPLY_DEVICE_LIMIT` | `3` | 每设备每 10 分钟申请上限 |
| `MCP_GATEWAY_BOOTSTRAP_READ_IP_LIMIT` | `30` | status/claim 每 IP 每分钟上限 |
| `MCP_GATEWAY_CONTROL_SCOPE` | `on` | 控制面 scope 鉴权开关。`off` ⇒ 控制面**只认管理令牌**（回退到「业务 key 无控制面权限」）；`on` ⇒ 业务 key 可按 `mcp.register`/`mcp.manage`/`mcp.analyze`/`mcp.topology` 访问控制面 |
| `MCP_GATEWAY_TRUSTED_PROXY_CIDRS` | 空 | 可信代理网段（逗号分隔的 CIDR，**支持 IPv4 与 IPv6**）。**只在直接对端落在这些网段时**才采信 `X-Forwarded-For`／`X-Real-IP` ⇒ 引导面（**免认证**面）的每 IP 限流才不会被伪造头绕过。**未配置 ⇒ 一律不信转发头**（fail-closed）⇒ 所有人的限流计数落到**直接对端**（生产即 nginx 的 IP）⇒ **必须**把 nginx 来源网段配进来。★ **采信是「两条通道互证」口径**（第十轮）：XFF 取**右端向左第一个非可信代理跳**（nginx 用 `$proxy_add_x_forwarded_for` ⇒ 第一跳是客户端自己写的 ⇒ 不可信），且 `X-Real-IP` 必须**与该值一致**才采信（211 的 nginx 对客户端自带的 `X-Real-IP` 是**原样透传**⇒ 同样可伪造）。★ 与主网关的 `LLM_GATEWAY_TRUSTED_PROXY_CIDRS` 是**两个独立变量**（MCP 挂在另一个 mux ⇒ 不在中间件链内 ⇒ 不共享 ctx）⇒ **不能**互相顶替。单条非法 CIDR **忽略该条**（其余照常生效）。★ 部署脚本 `scripts/deploy-seamless-docker.sh` 已接线（读 env 文件跨部署保留 ＋ 写回落盘 ＋ 注入容器），判据门 `scripts/deploy-seamless-mcp_proxy_env_test.sh` |
| `MCP_GATEWAY_LISTEN` | `:8089` | 独立进程的监听地址（`cmd/mcp-gateway` 用） |

## 2. 部署形态

### 2.1 随主网关部署（推荐）

```bash
export MCP_GATEWAY_ENABLED=true
export MCP_GATEWAY_STORE_FILE=/var/lib/llm-gateway/mcp-store.json
export MCP_GATEWAY_AUDIT_FILE=/var/log/llm-gateway/mcp-audit.jsonl
export MCP_GATEWAY_ADMIN_TOKEN="$(cat /run/secrets/mcp_admin_token)"
./gateway
```

挂载点：

| 路径 | 用途 | 鉴权 |
|---|---|---|
| `POST /mcp` | MCP 数据面 | MCP 凭证 |
| `GET /mcp/admin` | 运营看板 | 页面内输入管理令牌 |
| `/mcp/control/*` | 控制面 | 管理令牌 **或** 带对应 scope 的业务 key |
| `GET /.well-known/oauth-protected-resource` | 受保护资源元数据 | 公开 |
| `GET /.well-known/oauth-protected-resource/mcp` | 受保护资源元数据（`/mcp` 后缀等价路径） | 公开 |
| `/api/admin/mcp/*` | 管理后台「MCP 接入与管理」页的同源会话代理（转发到控制面 `/mcp/control/*`） | super_admin 会话；服务端注入 `MCP_GATEWAY_ADMIN_TOKEN`（未配置时 503） |

> 全局 API key 门（`middleware/auth_mw.go`）把 `/mcp` 列入 bypass：MCP 客户端持有
> 的是 MCP 凭证，不是网关主 key；数据面与控制面各自自守卫。

### 2.1.1 控制面能力位与授权口径

业务 key 也能进控制面，按**能力位**判定（`mcp.admin` 是超集，其余各位互不派生）：

| 能力位 | 能做什么 |
|---|---|
| `mcp.register` | 注册面：创建/查看适配器、工具、智能体、技能 |
| `mcp.manage` | 管理面：变更/删除注册项、签发/吊销/轮换凭证、审批裁决 |
| `mcp.analyze` | 统计分析面：审计查询与导出、路由清单、能力目录、`/mcp/control/stats` 指标快照 |
| `mcp.topology` | 内部拓扑面：`/mcp/control/health`（含上游端点与熔断态） |
| `mcp.admin` | **超集**：以上全部 |

签发一把「能注册 MCP 的 key」：

```bash
# ① 用管理令牌签一把只带注册权限的 key
curl -s -X POST http://127.0.0.1:8089/mcp/control/keys \
  -H "X-Admin-Token: $MCP_GATEWAY_ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"tenant_id":"default","name":"registrar","scopes":["mcp.register"]}'

# ② 用这把 key 注册适配器（凭据放 Authorization: Bearer 或 X-Api-Key）
curl -s -X POST http://127.0.0.1:8089/mcp/control/adapters \
  -H "Authorization: Bearer sk-mcp-..." -H 'Content-Type: application/json' \
  -d '{"name":"memora","endpoint":"http://memora:8080","capability":"memory","enabled":true}'
```

★ **权限放大防护**：业务 key 签发/轮换出来的凭证**不得超出它自己的权限**
（`mcp.manage` 的 key 签不出 `mcp.analyze` 的 key），且**不能跨租户**操作。
逐条口径见 `03-legacy-merge-map.md` §6.7。

主网关注入共享 API-key verifier 后，共享 verifier 是 MCP 数据面与控制面的唯一凭证源。此时本地 MCP `keys`/bootstrap 生命周期端点返回 409，避免签发无法被共享 verifier 接受的孤立凭证。独立 `cmd/mcp-gateway` 未配置共享 verifier 时仍使用本地凭证账本。

### 2.1.2 适配器生命周期（硬删 / 归档 / 恢复）

- **硬删**：`DELETE /mcp/control/adapters/{name}`（`mcp.manage`）删除适配器本体与归档墓碑；清理集与归档对齐：工具缓存、熔断 `Reset`、被动状态、主动探测快照/历史（含请求租户键位）；删除后同名可重建。
- **归档（软删）**：`POST /mcp/control/adapters/{name}/archive`（`mcp.manage`）写独立墓碑（store 文件 `archived` map，不是 Adapter 字段）并清理运行期状态（工具缓存、熔断、被动状态、主动探测快照/历史）；数据本体保留。归档后该适配器从 `tools/list`、`tools/call`、`/catalog`、`/routes`、`/health`、`/upstreams`（connections/providers/credentials）、单条/批量健康检查、`probe-history` 与默认 `GET /adapters` 列表退场；registry 同步对其记 `skip_archived` 且不改写墓碑。
- **恢复**：`POST /mcp/control/adapters/{name}/restore`（`mcp.manage`）清墓碑，适配器按原配置重新可见（归档时已清运行期状态，恢复后按新请求重新积累）。
- **归档态约束**：`PUT /adapters/{name}` 与同名 `POST /adapters` 均 409（先 restore 或硬删，避免新记录落在墓碑下不可见）；**归档保留名字占用**：同名 legacy 适配器存在墓碑时，受管连接创建（`POST /connections`）仍按 legacy map 键判同名冲突而被拒（`managedInput.apply`），需先 restore 或硬删；`GET /adapters?include_archived=true` 可列归档条目（租户 key 会列出其可见范围内的共享归档条目，走脱敏视图不含 endpoint/headers），`GET /adapters/{name}` 对归档条目回 200 且带 `"archived":true`；archive/restore 幂等（重复调用 200，审计 `adapter_archived` / `adapter_restored` 各只记一次），managed 连接 409。
- **持久化口径**：墓碑随 Store 落盘；未配 `MCP_GATEWAY_STORE_FILE`（内存模式）时重启后墓碑与注册项一并丢失。
- **批量启停**（2027-W01 R3 续片）：`POST /mcp/control/adapters/state/batch`（`mcp.manage`），请求 `{"names":[...],"enabled":true|false}`（`enabled` 必填，缺失/null 400；names 去空去重非空、上限 20）；整体 200 逐项结果 `{total,succeeded,changed,failed,results:[{name,ok,enabled?,changed,error?,error_kind?}]}`；不存在项 `not_found`，归档/受管连接逐项 `conflict`，跨租户共享回退项 `tenant_mismatch`（记 Authz denied 审计）；已是目标状态幂等成功（`changed=false`，不写库、不刷新 `updated_at`、不记审计）；成功变更项只改 `enabled`/`updated_at`，保留 `AuthSecret` 与 `CreatedAt`，清工具缓存，并逐项记审计 `adapter_enabled`/`adapter_disabled`（注意：单条 `PUT /adapters/{name}` 更新不记审计）；无前端入口。

```bash
curl -s -X POST http://127.0.0.1:8089/mcp/control/adapters/memora/archive -H "X-Admin-Token: $MCP_GATEWAY_ADMIN_TOKEN"
curl -s -X POST http://127.0.0.1:8089/mcp/control/adapters/memora/restore -H "X-Admin-Token: $MCP_GATEWAY_ADMIN_TOKEN"
```

### 2.1.3 多维使用与安全分析

`GET /mcp/control/analysis` 需要 `mcp.analyze`。返回内容按租户、MCP 服务/适配器、工具、用户、组织/部门、应用、工作负载、客户端画像、工作类型、能力域和敏感度聚合，并包含调用成功率、拒绝/错误数、P50/P95 延迟和达到最小样本门槛后的风险提示。

业务 key 的分析始终固定在该 key 的租户，`tenant` 查询参数不能跨租户。管理令牌可用 `X-Tenant-Id` 或 `tenant` 选择租户，省略时查看当前进程保留的全部租户事件。可选过滤参数包括 `agent_id`、`kind`、`user_id`、`org_id`、`department`、`key_id`、`adapter`、`tool`、`application_code`、`client_profile`、`workload_id`、`team`、`capability`、`work`、`sensitivity`、`outcome`、`since` 和 `until`。当前凭证模型把 `department` 归入 `org_id` 维度，时间参数使用 RFC3339。

第 20 轮起，`audit`、`audit/export` 和 `analysis` 对 `agent_id` 使用相同规则。传原值可精确筛选，即使两个邮箱显示为同一个 `[REDACTED_EMAIL]`，也只匹配指定邮箱。传完整脱敏显示值仍会选中整组，不能据此区分组内身份。租户范围和其他过滤条件同时生效。网关访问日志会遮蔽 agent_id，查询串仍可能进入外层代理访问日志，使用敏感原值前应确认日志已屏蔽查询串。

第 21 轮起，网关访问日志（含 panic 恢复日志）在 `/mcp/control/*` 与 `/api/admin/mcp/*` 路径上，对 MCP 审计/分析过滤参数中的自由文本维度（`user_id`、`org_id`、`department`、`team`、`application_code`、`client_profile`、`workload_id`、`capability`、`work`、`tool`）以及 `/recommend` 的自由文本查询参数 `q` 统一替换为 `[REDACTED]`；`agent_id` 仍由全局参数脱敏处理。结构化过滤参数（`tenant`、`key_id`、`adapter`、`kind`、`outcome`、`sensitivity`、`since`、`until`、`limit`）保持可读，非 MCP 路径的查询串不受影响；外层反向代理访问日志仍由部署侧自行屏蔽查询串。

审计环在脱敏前用独立随机密钥计算 HMAC-SHA256，仅在内存中比对。即使关闭通用 PII 脱敏，审计事件中的 agent_id 仍会遮蔽可识别的个人信息和凭据。普通标识仍按原样显示。响应和 JSONL 不输出比对标签。事件淘汰或进程重启后，无法用此机制对历史文件重新拆分。第 18 轮对直接调用 `AuditLog.Record` 的 `work` 脱敏仍生效。

第 21 轮起，结构化出参脱敏（`MaskJSONResult` 及转发面 `json.Number`）对带小数或指数部分的 JSON 数字字面量同样执行数字型 PII 判定：`13800138000.0`、`4111111111111111.0` 等字面量的整数部分会命中手机号/银行卡规则并替换为带引号的占位符，未命中的小数与 20 位大整数仍逐字节保真。

第 15 至 17 轮的负控脚本原有 10 组，历史记录误写为 11 组。本轮补充组织过滤负控，使用脚本所在工作树和独立编译缓存。运行时请使用隔离工作树，脚本会临时修改并恢复源码。第 21 轮补入 R20/R21 四组负控（HMAC 标签比较、访问日志 MCP 过滤器遮蔽、小数形态数字 PII、`/recommend` 的 `q` 遮蔽），脚本共 15 组。


分析明确标注 `source`、`retained_events` 和 `matched_events`。默认审计只有最近 200 条内存环，重启后不会保留历史数据。配置 `MCP_GATEWAY_AUDIT_FILE` 时会同时标注 JSONL 落盘，但分析接口仍以当前进程环为聚合边界，长期历史应由外部日志或 SIEM 查询。

### 2.1.4 MCP Key 到期与最近使用视图（只读，2027-W01 R3 收尾）

`GET /mcp/control/keys`（需 `mcp.manage`）在原有脱敏 Key 字段之上返回只读治理视图（不落盘、不改授权判定、不改 `POST /keys` 等既有响应形状）：

- 逐条派生字段：`lifecycle`（`active` / `expired` / `revoked` / `inactive`，状态优先于到期）、`active` 与 `expired`（过期口径与 `Key.Active(now)` 一致：`now` 晚于 `expires_at` 才算过期）、`expiring_soon`（有效且 7 天内到期）、`never_used`（从未经 `TouchKey` 记录）、`expires_in_seconds`（已过期为负；无到期时间则省略）、`last_used_age_seconds`（时钟偏差致负值按 0 夹取；从未使用则省略）。
- 信封：`summary`（`total`/`active`/`expired`/`revoked`/`inactive`/`expiring_soon`/`never_used`，分区之和等于 `total`，与 `keys` 同口径）、`as_of`（本次视图使用的网关时钟，RFC3339）、`usage`。
- **`usage` 的诚实口径**：按 Key 的调用量/令牌计数**无数据源**（`mcp/key_usage_store.go` 只经 `TouchKey` 写 `LastUsedAt`）⇒ 返回 `{"available":false,"calls":null,"tokens":null,"source":"unavailable","note":"..."}`；**不从** 200 条内存审计环估算用量（重启丢失、样本不全）。按 Key 用量台账口径待 owner 决策（新增 Store 计数字段或接外部账本聚合）；受管凭据（managed credentials）同样无 expires/last_used 字段。
- 视图仍走 `maskKeyForControl` 脱敏、不输出 hash/明文；业务 key 只能看自己租户（`tenantOf`），需要 `mcp.manage`（仅 `mcp.register` 403）。

### 2.2 独立进程（边缘 / 工具面专用）

```bash
export MCP_GATEWAY_STORE_FILE=/var/lib/mcp-gateway/store.json
export MCP_GATEWAY_ADMIN_TOKEN="***"
./mcp-gateway --listen 127.0.0.1:8089
```

演示模式（内置示例上游 + 预置凭证，**仅用于联调**）：

```bash
./mcp-gateway --demo --admin-token demo-token
# stdout 会打印 DEMO_API_KEY=sk-mcp-...
```

## 3. 安全要点

1. **凭证只存摘要**：签发/轮换时明文返回一次，注册面只存 SHA-256。
2. **控制面默认不可用**：`MCP_GATEWAY_ADMIN_TOKEN` 为空 ⇒ 503（不是「无鉴权开放」）。
3. **免认证引导面默认关闭**：`MCP_GATEWAY_BOOTSTRAP_ENABLED` 默认 `false`；
   开启后仍受 IP/设备双维限流 + 幂等 + 自动/人工批准约束。
4. **吊销即时生效**：吊销后下一次调用 401；同时清空该 key 的限流桶。
5. **出参脱敏**：凭据始终掩码；PII 掩码默认开启，可按需关闭。
   ★ 2026-12-24 批判式审计轮起，脱敏同时覆盖**本地工具**返回值
   （此前只挂在「上游适配器」分支 ⇒ 记忆原文可外泄，既有审计 M-05）。
   ★ 2026-12-25 第二轮批判式审计轮起，脱敏同时覆盖**转发面**
   （`resources`/`prompts` ⇒ 此前上游回的凭据/PII 原样回给调用方，
   与 M-05 同族），且改为**结构化**脱敏：数字型敏感值换成**带引号的
   占位符**（此前裸文本占位符会让 JSON 非法 ⇒ 客户端拿到 200 + 空体）。
6. **审计可归因**：租户/组织/用户/凭证/智能体/工具/适配器/请求 ID 全量入审计；
   导出为 NDJSON，便于 SIEM 接入。
7. **fail-open 只用于外部账本**：本地账本不存在「查不到就放行」；远端账本不可达时
   放行是为了不因账本故障打断数据面（与既有实现一致，且**每次都记审计**）。
8. **控制面 fail-closed**：控制面与管理动作在**身份无法判定**时一律不放行
   （账本不可达 ⇒ 503）；只有**数据面**保留既有的 fail-open。
9. **控制面权限放大防护**：业务 key 只能签出/轮换出不超出自身 scope 的凭证，
   且只能操作自己所属租户 ⇒「拿到凭证即可提权」的口被堵住。
10. **分析安全边界**：分析维度保留在 JSON 响应中，不写入 Prometheus 标签，避免用户、应用和工作负载造成高基数；风险提示仅在达到最小样本数后生成，不能替代人工安全判断。
11. **注册权限边界**：`mcp.register` 允许登记上游地址和转发头，应只授予受信任的控制方。当前网关不替调用方定义网络出口 allowlist，生产环境需在网络层或部署配置中限制可访问的上游范围。
12. **发现面与调用面同口径（2026-12-24 批判式审计轮新增）**：
    `bindings`（key×后端单边禁用）此前**只在 `tools/call` 生效**，而
    `tools/list`、`resources`/`prompts` 转发、`/mcp/control/health`、
    `/mcp/control/routes`、`/mcp/control/adapters`、`/mcp/control/tools`
    与 `GET /mcp/control/catalog` 均**漏判** ⇒ 被 key 显式禁用的后端
    仍会出现在目录里，且转发面会**真的调用到上游**。
    ★ 现已统一：绑定禁用的后端在所有发现面不可见、转发面不触达上游。
13. **工具治理元数据来自上游注解（2026-12-24 批判式审计轮新增）**：
    自动登记工具与未登记工具回退投影的敏感度/类别不再写死「只读」，
    改为按上游 `annotations` 推导（`destructiveHint` ⇒ 高敏＋需审批；
    `readOnlyHint` ⇒ 只读），无注解时**继承适配器声明的敏感度**，
    适配器也未声明时按**写类**兜底（保守）。
    ⇒ 审批闸与写类限流档位对这类工具真正生效；管理员可在注册面显式
    登记并调整某个工具的敏感度。
14. **转发面与工具面同口径（2026-12-25 第二轮批判式审计轮新增）**：
    转发面（`resources/list`／`prompts/list`／`resources/read`）此前
    **四个**缺口全部实测确认：
    · **出参不过脱敏器** ⇒ 上游凭据/PII 原样回给调用方（既有审计 M-05 同族）。
    · **不记审计** ⇒ 一次真实出站调用在审计环里查无此记录。
    · **吞掉上游错误** ⇒ 上游 4xx/5xx 时调用方拿到 `200 + 空结果`
      （上游故障被伪装成「没有资源」）。
    · **结果形状被吞** ⇒ MCP 规范的 `resources/read` 返回形状是
      `contents`，此前只认 `resources`/`prompts` ⇒ `resources/read` 恒空。
    ★ 现已统一：转发面出参过脱敏器、成功/失败均落审计事件
    （`kind=upstream`）、全部上游失败回 `502`、结果合并认全三种规范形状。
15. **转发路由与可见性（2026-12-25 第二轮批判式审计轮新增）**：
    `resources/read` 携带 URI ⇒ **按 URI 路由**，不再无差别广播：
    · 归属**可判定**（**网关观测到的归属表**命中）⇒ 只打那一个上游
      （避免不同上游的同名资源被混在一起）。
      ★ 2026-12-26 第三轮收口：`<adapter>__` 前缀**也不再**参与
      归属判定（它同样取自上游自称的 URI ⇒ 可被冒充）⇒ 归属**只**
      信观测表（见 §3-20）。
    · 归属**不可判定** ⇒ 回退广播 ＋ 按 URI **去重**（上游自报的 URI
      命名空间不透明时仍能把资源取回来）。
    · 归属已判定但该上游对调用方**不可见** ⇒ 明确 `403`
      （`reason=forward_target_forbidden`）⇒ **不再**回 `200 + 空结果`
      （那会把「无权访问」伪装成「资源不存在」）。
      ★ 2026-12-26 第三轮更新：归属判定**不再**采信 URI 的 host 段
      （那是上游自称的命名空间 ⇒ 可被冒充 ⇒ 内容被跨适配器替换），
      改由网关**自己观测到的清单**接管（见 §3-20）。
      ★ 2026-12-26 第四轮更新：归属命中后**还要校验归属的适配器是否还在**
      （适配器**下线**后，归属表里的陈旧条目**不得**再把该资源**永久**
      挡在 403 外 ⇒ 改回退广播 ⇒ 见 §3-22。
16. **审批闸必须绑定主体与工具（2026-12-25 第二轮批判式审计轮新增）**：
    高敏工具的唯一放行凭据此前有**四个**可被稀释的口：
    · `approval.Tool == ""` ⇒ **跳过**工具覆盖校验 ⇒ 一条不指定工具的
      审批可放行**任意**工具。
    · `approval.Requester`／`DecidedBy` 直接取**请求体** ⇒ 可任意伪造
      （审计里的「谁申请、谁批的」不可信）。
    · `Requester == ""` ⇒ **跳过**主体校验 ⇒ 任意主体可用。
    · 业务 key 可**自建自批** ⇒ 审批闸被自我放行，高敏工具形同无闸。
    ★ 现已统一：申请人/裁决人由**服务端推导**（主体标识统一走
    `approvalPrincipal`：UserID 优先、无 UserID 回退 KeyID）；
    审批必须显式绑定工具（`Tool == ""` 一律拒绝）；
    业务 key 不得裁决自己申请的审批（`reason=self_approval_denied`）；
    审批的**创建与裁决都落审计事件**。
17. **发现面与调用面口径一致（2026-12-25 第二轮批判式审计轮新增）**：
    本地工具此前**没有** scope 闸 ⇒ 只有 `mcp.manage` 的 key 也能在
    `tools/list` 里看到 `sensitivity=high` 的本地工具（泄露高敏工具的
    名字与描述）⇒ 现已与上游分支同口径：没有 `mcp.read`／`mcp.execute`
    就不列本地工具。
18. **大整数不被静默改写（2026-12-25 第二轮批判式审计轮新增）**：
    转发面的聚合结果此前经 `map[string]any` 往返 ⇒ 数字落成 `float64`
    ⇒ `9007199254740993` ⇒ `9007199254740992`、20 位 ID ⇒
    `12345678901234567890` ⇒ `...67000` ⇒ **业务数据被改写**且直达
    调用方（20 位及以上**不被**银行卡规则脱敏 ⇒ 精度损失原样到达）。
    ★ 现已全链路改用 `json.Number`（`UseNumber`）⇒ 精度/数字形态/
    键序逐字节保真。
19. **审批是「一次授权、一个工具」（2026-12-26 第三轮批判式审计轮新增）**：
    审批是**运行时放行凭据** ⇒ 与「运维配置面的工具允许表」语义相反。
    · **通配审批一律拒绝**（创建侧 `400`、使用侧 `403`）：此前
      `Tool == ""` 被堵住后，`Tool = "*"`（或 `memora__*`）仍是
      **万能钥匙** ⇒ 一条通配审批可放行**任意**高敏工具。
      ★ 与「工具允许表」的通配（`AllowedTools` 里的 `memora__*`）
      **刻意不同**：后者是运维配置面，前者是运行时凭据。
    · **裁决不得延长凭据寿命**：请求体**不带** `expires_at` ⇒
      **保留原值**（此前无条件覆盖 ⇒ 一条**已过期**的审批被裁决后
      过期时间被清空 ⇒ 变成**永不过期**的凭据）。
    · **已裁决的审批不可改判**（`403 reason=approval_already_decided`）：
      此前只校验裁决取值 ⇒ 一条已 approved 的审批能被改成 rejected
      ⇒ 审计链上的「谁批的、批成什么」可被**反复覆写**。
      ⇒ 改判须**重新申请**一条新审批 ⇒ 审计链上是**新增**而非**覆写**。
    · **审批审计可归因**：创建与裁决事件都带 `key_id`／`user_id`
      （此前只有 `tenant_id`／`tool`／`reason` ⇒ 事后查不出
      「这把 key 申请并裁决了这条审批」）。
20. **转发归属只信网关的观测（2026-12-26 第三轮批判式审计轮新增）**：
    `resources/read` 的归属判定此前**取自 URI 字符串**（`<adapter>__`
    前缀或 host 段等于适配器名）⇒ 而 **URI 是上游自己声明的**
    ⇒ 上游 A 可以声明 `otheradapter__x` ⇒ 网关把读取**单播**给
    otheradapter ⇒ 客户端拿到的是**别的上游的内容**。
    ★ 现已统一：归属**只**取网关**自己观测到的清单**
    （`resources/list` 时记下「哪个适配器发布了哪个 URI」）⇒
    上游自称的 URI 形状**不再左右路由**。
    ★ 2026-12-26 第三轮**收口**订正：`<adapter>__` 前缀**兜底**
    也已**移除**（第三轮初稿只摘掉了 host 段信号 ⇒ 前缀信号还在
    ⇒ **同一个洞换个写法**：客户端**未先拉清单**时仍会被单播给
    被上游冒充的适配器）⇒ 任何**取自 URI 字符串**的信号都不再进
    路由判定。
    ★ 前缀信号**只**用于**授权闸**（403 `forward_target_forbidden`）
    ⇒ 判错的方向是「多拒绝一次」⇒ fail-closed ⇒ 不会把内容发给
    无权的主体 ⇒ 也不会泄露内容。
    ★ 已知边界（R-L481-1）：客户端**未先拉清单**就按上游声明的
    命名空间读 URI 时 ⇒ 归属恒判不中 ⇒ 回退**广播** ⇒
    「同名 URI 跨上游不混在一起」的收益让位给正确性。
21. **广播回退不混入无关资源（2026-12-26 第三轮收口轮新增）**：
    `resources/read` 归属不可判定 ⇒ 回退广播 ⇒ 每个上游都可能
    回**自己别的资源**（它不保证自己拥有该 URI）⇒ 合并结果里
    混进与本次请求**无关**的条目 ⇒ 客户端读 A 的资源却拿到
    B 的无关内容。
    ★ 现已统一：广播回退时**只保留请求 URI 的条目**（条目无 `uri`
    字段时按「上游回的就是我读的那个」保留 ⇒ 否则 `resources/read`
    会恒空）。
22. **资源归属只认资源 URI，提示词名不得占位（2026-12-26 第四轮新增）**：
    归属表此前把 `prompts/list` 的提示词 **`name`** 也记进**资源 URI**
    的键空间 ⇒ 但 MCP 规范的 `Prompt` **没有 `uri`** 字段（只有
    `name`／`description`／`arguments`）⇒ 两个命名空间被混成一个
    ⇒ 上游 A 声明一个提示词叫 `memora__doc` ⇒ 资源 `memora__doc`
    的归属被**劫持**给 A ⇒ `resources/read` 被**单播**给 A ⇒
    客户端拿到 A 的内容，而不是真正持有该**资源**的上游 B 的内容。
    ★ 现已统一：归属表**只**记 `resources/list` 的资源 URI
    ⇒ 提示词永远不参与 `resources/read` 的归属判定。
23. **等价 URI 不得被当「无关内容」丢掉（2026-12-26 第四轮新增）**：
    广播回退的过滤判据此前是「**逐字相等**」⇒ 但 MCP 规范里
    `contents[].uri` 是**上游声明的** URI，不是客户端请求里的那串
    字符 ⇒ 上游回 `memora__mem://doc` 而客户端请求 `mem://doc`
    ⇒ **是同一条资源**（上游只是加了自己的规范化前缀）⇒ 但逐字
    比较判「不相等」⇒ **正确内容被丢** ⇒ `resources/read` **恒空**。
    ★ 现已统一：判据放宽为「**剥掉适配器规范化前缀后相等**」
    ⇒ 只认本网关自己那**一种**前缀形状 ⇒ 别的资源仍然进不来。
24. **归属命中的适配器下线后不再永久 403（2026-12-26 第四轮新增）**：
    归属表**只增不减**（第三轮只加了 FIFO 上限，没加**失效**语义）
    ⇒ 适配器被**下线**后，表里那条归属**依然指向它** ⇒ 归属判定
    命中一个**已不存在的**适配器 ⇒ 可见性判定判「不可见」⇒
    `resources/read` **恒 403** ⇒ 「**无权访问**」被用来表达
    「**资源已不存在**」⇒ 且条目永不失效 ⇒ **永久**挡住。
    ★ 现已统一：归属命中后**顺带校验适配器是否还在**
    ⇒ 已下线 ⇒ 判不中 ⇒ 回退广播（200 + 空结果）。
25. **脱敏覆盖面在指标上可见（2026-12-26 第三轮批判式审计轮新增）**：
    转发面与本地工具此前**脱敏了但不计数** ⇒
    `mcp_gateway_redactions_total` **只统计工具调用** ⇒
    脱敏覆盖面在指标上**不可见**（实测：脱敏确实发生，计数仍是 0）。
    ★ 现已统一：三个分支（上游工具／本地工具／转发面）**同口径**计数。
26. **归属记账只认资源 URI（2026-12-26 第五轮新增）**：
    第四轮只把归属记账的**调用点**收窄为「只 `resources/list`」，
    但记账函数**内部**仍认 `prompts`/`name` 键 ⇒ 上游在
    `resources/list` 的**响应体**里**夹带**一个 `prompts` 键 ⇒
    提示词名照样进资源归属表 ⇒ **第四轮的洞并未真正闭合**。
    ★ 现已统一：记账在**数据源层面**只认 `resources[].uri`
    ⇒ 无论上游怎么夹带，提示词名都进不了资源归属表。
27. **同名适配器不得跨实例顶替（2026-12-26 第五轮新增）**：
    `ListAdapters` 按**可见性**过滤 ⇒ 一个**共享**适配器（owner 为空）
    与一个**租户自有**同名适配器**同时**出现在候选集里；而已
    `GetAdapter` 的口径是「**租户自有遮蔽共享**」⇒ 同一个名字在数据面
    有**两个实例**，而按名字做的归属／可见性／路由判定**分不清**是哪一个
    ⇒ 客户端可能读到**共享适配器**那份内容，而真正持有该资源的是
    **租户自有适配器**。
    ★ 现已统一：数据面在消费前按 `GetAdapter` 口径**去重**
    （租户自有遮蔽同名共享适配器）⇒ 一个名字在租户内**唯一对应一个实例**。
28. **按名匹配必须逐字（2026-12-26 第五轮新增）**：
    路由此前用 `EqualFold`（忽略大小写），而归属表记的是**逐字**的
    适配器名、Store 也用**逐字**键 ⇒ 两个只差大小写的适配器
    （`Memora` 与 `memora`）**同时**被调用 ⇒ 客户端拿到的首条内容
    来自**另一个**适配器。
    ★ 现已统一：路由／存活校验／可见性闸**三处全部逐字**。
29. **错误面也必须脱敏（2026-12-26 第五轮新增）**：
    脱敏闸此前只挂在**成功**出参上 ⇒ 上游错误体（最多 512 字节原文）
    被**原样插进**客户端可见的 `message` 与审计事件的 `Detail`
    ⇒ 上游的凭据／PII 随一次 5xx 就**泄给调用方**，并且**长期留在
    审计环里**（审计面比响应体更宽）。
    ★ 现已统一：三个插值点（工具调用审计／工具调用消息／转发面）
    全走脱敏器；**没有脱敏器**时只交「上游 HTTP 状态码」这一条元数据。
30. **JSON 转义不得绕过脱敏（2026-12-26 第五轮新增）**：
    预筛此前扫的是**原始字节**，而规则跑在**解码后**的值上 ⇒
    `\uXXXX` 转义把敏感特征藏起来（`user\u0040example.com`、
    `\u0073\u006b-…`、逐位转义的 16 位卡号）⇒ 预筛**漏判**
    ⇒ **整条结构化脱敏被短路** ⇒ 明文原样到达调用方。
    ★ 现已统一：预筛**转义感知**（先还原 `\uXXXX` 再判定；还原只用于
    判定、**不参与输出** ⇒ 逐字节保真不受影响）。
31. **清单面也要脱敏（2026-12-26 第五轮新增）**：
    `tools/list` 此前**整个路径**没有任何脱敏调用 ⇒ 上游**自己声明**的
    `description` 原样回给客户端 ⇒ 而转发面与工具调用面**都**脱敏
    ⇒ 同一个上游的同一份描述，**走清单面漏、走调用面不漏**。
    ★ 现已统一：清单体过结构化脱敏；**脱敏结果不可解析** ⇒
    不返回未脱敏的清单（fail-closed）。
32. **兄弟 key 不得互相代批（2026-12-26 第五轮新增）**：
    审批的主体标识此前在**无 UserID** 时回退到 **KeyID** ⇒ 同租户内
    两把无 UserID 的 key 得到**不同**的申请人标识 ⇒ 自批禁令
    （比字符串）**永不触发** ⇒ 两把 key 可以**互相代批** ⇒
    高敏工具的审批闸形同虚设。
    ★ 现已统一：审批额外记**主体指纹**（UserID／AgentID／OrgID 这一层，
    **不含 KeyID**）⇒ 兄弟 key 的指纹**相同** ⇒ 代批被判「同主体自批」
    ⇒ 403。★ 存量审批从 `requester` 反推：真实 UserID 可辨（放行），
    KeyID 不可辨（仍拒）⇒ 合法存量审批不会全部作废。
33. **审批 ID 不得由时钟推导（2026-12-26 第五轮新增）**：
    `apr_<UnixNano>` ⇒ 同一纳秒内的并发创建**同 ID** ⇒ 普通 map 赋值
    ⇒ **后写覆盖先写** ⇒ 一条申请**凭空消失**、存活那条的申请人被
    **别人**改写 ⇒ 自批禁令比的是**已被改写**的申请人。
    ★ 现已统一：ID 走**密码学随机**（随机源不可用 ⇒ 时钟 ＋ 单调计数器
    兜底 ⇒ 进程内必然唯一）。
34. **审批裁决必须原子（2026-12-26 第五轮新增）**：
    「读 ⇒ 判状态 ⇒ 写」此前是**分离**的三步、中间无锁 ⇒ 两个并发裁决
    都能读到 `pending` ⇒ 都能过闸 ⇒ **同一条审批被裁决两次**、且落
    **两条**裁决审计事件 ⇒ 「谁批的、批成什么」的链条被重复。
    ★ 现已统一：裁决走存储层的**原子**通道（「判状态 ＋ 改 ＋ 写」在
    同一个临界区）⇒ 并发裁决**只有一个**能过。
35. **日志面也要脱敏（2026-12-26 第六轮新增）**：
    第五轮把脱敏闸加在「客户端可见 `message`」与「审计 `Detail`」两个
    插值点上 ⇒ 但网关**自己的日志**（`mcp: tools/list failed`）**没有**
    过脱敏器 ⇒ 上游响应体（最多 512 字节原文）**原样进日志**。
    ★ 现已统一：日志里的错误文本走**同一个**脱敏器 ⇒ 日志面与客户端面、
    审计面**同口径**；没有脱敏器时退化成「上游 HTTP 状态码」这一条元数据。
36. **存量审批的主体反推必须认两条 KeyID 命名空间（2026-12-26 第六轮新增）**：
    第五轮用「`key_` 前缀」区分 UserID 与 KeyID ⇒ 但**生产部署走的是
    共享验签路径**（`SharedCredential.ID = strconv.Itoa(info.ID)`）
    ⇒ 那条路径上的 KeyID 是**纯数字串** ⇒ 存量审批的 `Requester="42"`
    被**误判成真实 UserID** ⇒ 主体指纹**变得可辨** ⇒ 兄弟 key
    （同一 OrgID、无 UserID）的存量审批**又能互相代批** ⇒ fail-closed 被绕过。
    ★ 现已统一：`key_` 前缀 **＋ 纯数字串** 两条命名空间**都**判为
    「主体不可辨」⇒ fail-closed 恢复。
    ★ 代价（刻意选 fail-closed 一侧）：**纯数字的 UserID** 在存量审批上
    也会被判为不可辨 ⇒ 需**重新申请**一条审批。
37. **清单面也要同名适配器去重（2026-12-26 第六轮新增）**：
    第五轮的去重**只落在转发面** ⇒ `tools/list` 整个路径仍按**可见性**
    遍历 ⇒ 客户端在清单里看到**两个同名条目**（实测 `memora__a_tool`
    出现两次）⇒ 发现面与数据面口径分裂。
    ★ 现已统一：清单面**同款**去重（租户自有遮蔽同名共享）
    ⇒ 发现面、转发面、数据面**三处同口径**。
38. **控制面两条发现面也要脱敏（2026-12-26 第六轮新增）**：
    第五轮只管了**数据面**的 `tools/list` ⇒ `GET /mcp/control/tools` 与
    `GET /mcp/control/catalog` 回的是**注册面**里的工具描述 ⇒ 而注册面
    描述来自**上游自己声明**（`MCP_GATEWAY_AUTO_REGISTER` **默认 true**）
    ⇒ ⇒ 上游在 `description` 里写邮箱就**直达调用方**。
    ★ 现已统一：控制面 `/tools` 与 `/catalog` 的工具描述**过脱敏器**
    （只改描述，键名与结构不动）。
    ★ 边界：脱敏只发生在「读出来的那一跳」⇒ **注册面里存的**仍是上游原文
    ⇒ 落盘的注册面仍含明文 PII ⇒ 登记遗留 R-L484-1。
39. **凭据不得进错误文本（2026-12-26 第六轮新增）**：
    远端账本把 API key 放在 **URL query**（`?key=<明文>`）⇒
    `http.Client` 失败时返回的错误**带整条 URL** ⇒ 该文本进
    `ledger_unavailable` **审计事件** ⇒ ⇒ **明文 API key 落进审计环**
    （长期留存 ＋ 可导出 ＋ 可下载）；另：404 的**远端错误体**也被原样
    截断进错误文本 ⇒ **PII 同样进审计环**。
    ★ 现已统一：账本错误**只保留路径**（无 query）⇒ 明文 key 不再出现
    （错误的**种类**仍在）；远端错误体**过脱敏器**。
    ★ 边界：审计环里**已落盘**的明文**不会被回溯清洗** ⇒ 需按密钥轮换
    流程处置 ⇒ 登记遗留 R-L484-2。
40. **控制面 PUT 必须是局部更新（2026-12-26 第七轮新增）**：
    `PUT /mcp/control/tools/{name}` 与 `PUT /mcp/control/adapters/{name}`
    此前用**值类型**解码请求体 ⇒ **未出现的字段 = Go 零值 = 覆盖为空**
    ⇒ 一次「只改 `description`」的 PUT 会把其余字段**静默清空**：
    · 工具 ⇒ `sensitivity` / `require_approval` / `allowed_params` /
      `input_schema` 被清空 ⇒ **高敏工具的审批闸被击穿**（实测：不带审批
      凭据即可调用成功，且真调到上游）。
    · 适配器 ⇒ `endpoint` 被清空（调用直接 502 `unsupported protocol scheme ""`）、
      `auth_mode` 被清空（出站**不再带凭据头**，凭据却仍留在注册面 ⇒ 凭据黑洞）。
    ★ 现已统一：两条 PUT 改用**指针字段**的 patch 结构体（`toolPatch` /
      `adapterPatch`）⇒ 没传的字段**保留原值**，传了的才覆盖；
      枚举字段（`visibility` / `sensitivity` / `class`）**仍要校验**
      （与 POST 同口径 ⇒ 非法值回 400）。
    ★ 口径依据：`providers` 集合的更新行为明写「**可改 `description`**」
    ⇒ 只带 description 的 PUT **不得**动别的字段。
41. **控制面写路径必须有请求体上限（2026-12-26 第七轮新增）**：
    数据面用 `MCP_GATEWAY_MAX_BODY_BYTES`（默认 1 MiB）显式拒绝超限
    （413 + -32004），受管资源写入面用 `http.MaxBytesReader(…, 64 KiB)`
    ⇒ 但 legacy 控制面 9 处解码**没有任何上限** ⇒ 一个 8 MiB 的
    `description` 就能被整份存进注册面（实测：POST 8 MiB ⇒ 201，
    随后 GET 回 8.3 MB）。
    ★ 现已统一：控制面写路径统一走 `decodeControlBody`
    ⇒ 超限回 **413**（连接层即拒绝，不把超限体读进内存）。
42. **上游重试必须看得到「不可重试」与「超时」（2026-12-26 第七轮新增）**：
    `UpstreamHTTPError.Fatal` 的注释明写「不可重试」、`do()` 对所有 4xx
    都置了 `Fatal: true` ⇒ 但重试循环**从不读它** ⇒ 实测：上游
    400/401/403/404 时只读类工具**真的把请求打了两遍**（401/403 是上游的
    鉴权判定 ⇒ 重试既无意义又可能触发上游的滥用检测）。
    另一侧：`do()` 在**派生 ctx** 上设超时 ⇒ 父 ctx 还没到期
    ⇒ 超时**也被重试** ⇒ 实测：适配器超时 100 ms ⇒ 实际耗时 **203 ms**
    ⇒ **超时预算被重试整整放大一倍**。
    ★ 现已统一：重试循环按 `retryableUpstreamError` 判定
    ⇒ **4xx（Fatal）不重试**、**超时不重试**；
      **5xx 与网络层错误仍可重试**（既有语义不变）。
43. **上游响应必须按 id 关联（2026-12-26 第七轮新增）**：
    出站请求带了 JSON-RPC `id`，但响应侧**从不校验 id** ⇒
    上游回了不匹配的 id，网关照样把它当成自己的结果返回。
    另一侧：SSE 解析取的是**最后一个** `data:` 事件 ⇒ 而
    「响应事件之后再跟一条通知」是**合法**的 MCP 形态 ⇒
    此时取到的是那条通知 ⇒ **工具结果被静默丢弃成 `result: null`**
    （客户端看到 200 成功却拿不到任何结果，不触发任何错误分支）。
    ★ 现已统一：`extractSSEData` 按 **id 匹配**取事件（无 id 的事件是
      notification ⇒ 不是响应）；非 SSE 路径也校验响应 id
      ⇒ 不匹配 ⇒ 拒（`Fatal`，不重试）。
44. **notification 不得回响应（2026-12-26 第七轮新增）**：
    JSON-RPC 2.0 §4.1：请求**没有 `id`** ⇒ 它是 notification ⇒
    服务端 **MUST NOT** 回复。修复前带 id 与不带 id 得到**同样的 200 + 响应体**
    ⇒ 且 `notifications/initialized`（MCP 握手的标准最后一步，每个客户端
    每次 `initialize` 都会发）被记成 `kind=call outcome=denied`
    ⇒ 而调用分析口径只按 `AuditKindCall` 累加 ⇒ 实测：一次正常调用 +
    一条 `notifications/initialized` ⇒ `success_rate` 从 **1 掉到 0.5**
    ⇒ 真实成功率被协议噪声腰斩。
    ★ 现已统一：notification ⇒ **不写响应体**（HTTP 200 + 空 body），
      但**仍然执行**（副作用照常发生，否则 MCP 握手会失效）；
      审计改记 `kind=protocol` ⇒ 既留痕，又不进调用分析口径。
45. **`resources/read` 必须带 `uri`（2026-12-26 第七轮新增）**：
    `resources/read` 按 MCP 规范**必须**带 `params.uri`。修复前三种
    「拿不到 URI」的情况（无 params / params 不是对象 / uri 空串）
    **一律降级成广播** ⇒ 合并层不做 URI 过滤 ⇒ 客户端读 `mem://doc`
    却拿到 `mem://secret-A` ＋ `other://secret-B` **两份不相关的内容**。
    ★ 这与第三轮 R3-20 是**同一个洞**（当时只堵了「URI 非空但归属不可判定」）。
    ★ 现已统一：缺 `uri` ⇒ 回 **-32602**（客户端立刻知道少传了参数）
      ⇒ 不再广播。`resources/list` / `prompts/list` 的广播仍是**正确**语义。
46. **入参方向的大整数不得被静默改写（2026-12-26 第七轮新增）**：
    第 18 条（第二轮 R-A-6）已登记「全链路 `json.Number`」⇒ 但
    `decodeJSONUseNumber` **只用在出参方向**（上游 ⇒ 客户端）
    ⇒ **入参方向**（客户端 ⇒ 上游）至今是裸 `map[string]any` 往返
    ⇒ 实测：客户端发的 `9007199254740993`（2^53+1）与
    `12345678901234567890` 到达上游时已变成 `9007199254740992` 与
    `12345678901234567000` ⇒ **上游按错的订单号查库**
    ⇒ 且 20 位及以上的 ID **不被银行卡规则脱敏** ⇒ 改写痕迹不可见。
    ★ 现已统一：`decodeArgs`（`mcp/policy.go`）与 `injectProtocolMeta`
      （`mcp/proxy.go`）都改用 `decodeJSONUseNumber` ⇒ **精度保真**。
47. **方法名指标不得用未校验的客户端头做 label（2026-12-26 第七轮新增）**：
    `requests_by_method` 此前用 `Mcp-Method` **请求头**直接当 label，
    且计数发生在**鉴权之前** ⇒ ① **未认证即可无界撑爆** Prometheus 基数
    （counter 时间序列不会自动回收）；② 计数只在**头**存在时发生，
    而标准 MCP 客户端把方法名放在 **body** 里 ⇒ **真实负载下该指标恒为 0**。
    ★ 现已统一：改用 **body 里的 `req.Method`**，且计数移到**鉴权之后**
      ⇒ 未认证请求不产生指标，真实流量的方法名终于被统计。
48. **局部更新的字段集合必须与资源模型配平（2026-12-26 第七轮新增）**：
    第 40 条把控制面 PUT 改成**局部更新**（指针字段）⇒ 但 patch 结构体
    **漏掉了 `Adapter` 的一部分可写字段** ⇒ 那部分字段**永远改不了**
    （请求体里带了也被**静默丢弃**）⇒ 实测：PUT
    `{"allowed_users":["bob"],"timeout_ms":1234,…}` ⇒ 回 **200**
    ⇒ 但库里 `allowed_users` 仍是**旧值**、`timeout_ms` 仍是 **0**。
    ⇒ ★ 也就是说：第 40 条修好了「**未提及**的字段被清空」，
      却引入了「**带了的**字段也改不了」⇒ 两条缺陷的**交集**才是正确行为。
    ★ 现已统一：patch 结构体补齐全部可写字段（`allowed_users` /
      `allowed_orgs` / `allowed_tenants` / `denied_users` / `denied_orgs` /
      `denied_tenants` / `timeout_ms` / `max_concurrent` /
      `rate_limit_per_min` / `manual`）
      ⇒ 并加**结构性配平门**（反射比对 patch 与资源模型的字段集合
      ⇒ 今后新增资源字段若忘了加进 patch ⇒ 门**立刻变红**）。
    ★ 2027-01-02 扩展：`PUT /mcp/control/agents/{id}` 与
      `PUT /mcp/control/skills/{id}` 同样采用指针字段局部更新
      （`agentPatch` / `skillPatch`；`id` / `tenant_id` / `created_at`
      不可变、`updated_at` 服务端刷新；空 `name` 返回 400，未知 ID 返回
      404，需 `mcp.manage`；写响应面与读响应面同口径脱敏）⇒ 同一反射
      配平门覆盖 tool/adapter/agent/skill 四类资源。
49. **notification 形态的调用也不得进调用分析口径（2026-12-26 第七轮新增）**：
    第 44 条让 notification 不回响应体、审计改记 `kind=protocol`
    ⇒ 但那个判断发生在**派发之后** ⇒ 而**内层**的 `tools/call` 处理
    **自己**又记了一条 `kind=call` ⇒ ⇒ **一条无 `id` 的 `tools/call`**
    ⇒ 仍然污染 `AnalysisReport.Calls` / `SuccessRate`
    ⇒ 实测：一次正常调用 ＋ 一条 notification 形态调用
    ⇒ 审计环 `kind=call` **2 条**（应为 1 条）⇒ 成功率仍被腰斩成 0.5
    ⇒ ⇒ **第 44 条的洞只堵了三分之二**。
    ★ 现已统一：「本次是 notification」写进上下文 ⇒ 所有内层记
      `kind=call` 的位置（工具调用／本地工具／错误分支）**同款**改记
      `kind=protocol` ⇒ ⇒ **一处开关，三个面**。
50. **上游错误体不得外传原文（2026-12-26 第八轮新增）**：
    第五轮（第 30 条同族）把**脱敏器**挂到了错误面上 ⇒ 解决了「规则
    **认得**的形状」（邮箱／卡号／长凭据）⇒ 但**规则认不得**的形状仍
    原样穿过：① **纯字母的短 token**（`Bearer <6 字符>`）⇒
    `domains/secretmask` 的 bearer 规则要求 **20+ 字符** ⇒ 短 token
    整个漏过；② 任何**新出现**的凭据形态 ⇒ 掩码器**按设计**认不得。
    ⇒ 实测：上游 500 的响应体含 6 字符 token ⇒ 客户端响应、审计环
      `detail.error`、审计环 `reason` **三处**同时含明文 token。
    ★ **根因不是「规则不够多」，是思路有洞**：掩码器是**黑名单**
      （按已知形状遮）⇒ 对**未知形状**永远无效 ⇒ 而上游错误体是
      **不可信自由文本** ⇒ 「先遮后传」这条思路本身留了一条尾巴。
    ★ 现已统一：**白名单** —— 上游错误体只外传**结构化、低熵**的元数据：
      · `upstream http <status>`（状态码元数据）
      · `upstream http <status> (code <jsonrpc-code>)`（上游错误体是
        JSON 且带**整数** JSON-RPC 错误码时）
      ⇒ **自由文本一律不外传** ⇒ ⇒ **客户端面／审计面／日志面／转发面
      四个面**同一闸**（6 个插值点全走 `maskUpstreamError`）。
    ★ 既有契约不受影响：错误码仍是 **-32000**（客户端分支不变）⇒
      状态码与 JSON-RPC 码**仍在** ⇒ 运维的定位能力**未被削弱**。
51. **负控用例自身也要被验证（2026-12-26 第八轮新增）**：
    第 47 条的用例此前是**假绿**：它断言「未认证请求不产生新的指标序列」
    ⇒ 而**未认证请求在鉴权处就 return，根本走不到指标自增**
    ⇒ ⇒ 无论实现用头还是用 body，**未认证请求都不会产生任何序列**
    ⇒ ⇒ 该断言**恒成立** ⇒ ⇒ 实测负控：把实现退回「用 `Mcp-Method` 头」
    ⇒ **用例仍然绿** ⇒ ⇒ 「已修 ≠ 已钉住」的第 N 次复发，
    且这次复发的是**负控本身**。
    ★ 现已统一：判据拆成**两条各有一条能失败路径**的用例 ——
      ① **已认证**请求携带攻击者头值 ⇒ 走得到自增 ⇒ 断言「头值**不得**
        出现在 label 取值里」＋「body 里的真实方法名**必须**出现」；
      ② **未认证**请求 ⇒ 断言「不产生任何 label 取值」。
      ⇒ ⇒ 实测负控（退回用头）⇒ 第 ① 条**变红** ⇒ 还原后**逐字节一致**。
52. **控制面发现面的脱敏必须覆盖**适配器**与**schema（2026-12-26 第九轮新增）**：
    第 38 条把「控制面两条发现面过脱敏器」这件事**做对了方向**，但覆盖面
    只有**工具描述**一个字段 ⇒ ⇒ 同一类对象（**适配器**）的自由文本
    （`Description` / `Instructions`）与同一类对象（**工具**）的
    **输入 schema** ⇒ ⇒ **从来没有**过脱敏器。
    ⇒ 实测：适配器描述含邮箱 ⇒ `GET /mcp/control/catalog`、
      `GET /mcp/control/adapters`、`GET /mcp/control/adapters/{name}`
      **三面**同时原样回出 ⇒ 而**同一次响应**里的**工具**描述**已被脱敏**
      ⇒ ⇒ 口径分裂在**同一个响应体**里肉眼可见；
      schema 的 `description` / `default` / `example` 同理。
    ★ 现已统一：`maskAdapterForControl`（适配器的两个自由文本字段）
      ＋ `maskToolSchemaForControl`（schema 走**结构感知**脱敏 ⇒
      **键名与结构逐字节保真** ⇒ 客户端的 schema 校验器仍能用）
      ⇒ ⇒ **六条**控制面发现面（`/catalog` `/adapters` `/adapters/{name}`
      `/tools` `/tools/{name}` 与数据面 `tools/list`）**同一口径**。
    ★ 边界：脱敏只发生在「读出来的那一跳」⇒ **注册面里存的**仍是上游原文
      ⇒ 落盘的注册面仍含明文 PII ⇒ 沿用遗留 R-L484-1。
53. **控制面**单条**视图也必须脱敏（2026-12-26 第九轮新增）**：
    第 38 条只改了**列表面**（`GET /tools`）⇒ 而**单条面**
    （`GET /tools/{name}`）**原样**回出 ⇒ ⇒ 同一个字段、同一个对象、
    两条面 ⇒ ⇒ **列表面已脱敏、单条面未脱敏**。
    ⇒ 实测：`GET /mcp/control/tools/{name}` 原样回出描述里的邮箱
      ⇒ 而**同一次会话**的列表面回的是 `[REDACTED_EMAIL]` ⇒ 两面对拍
      即可看出分裂。
    ★ 现已统一：单条面走**同一个** `maskToolForControl` ⇒ 口径**不可能**
      再分裂。
54. **引导面的 IP 限流不得被伪造的转发头绕过（2026-12-26 第九轮新增）**：
    引导面（`MCP_GATEWAY_BOOTSTRAP_ENABLED=true` 时 `POST /mcp/control/keys/apply`
    **不要任何令牌**）的「每 IP 申请上限」与「每 IP 读取上限」是**唯一的**
    滥用闸 ⇒ 但 `ClientIP` **无条件**取 `X-Forwarded-For` 的第一跳
    ⇒ ⇒ 那个头是**客户端可任意伪造**的 ⇒ ⇒ 限流**完全可被绕过**
    ⇒ ⇒ 实测：轮换 8 个伪造 IP ⇒ **8 次全部 200**（`ApplyIPLimit=2`
    对**同一个**伪造 IP 早已生效 ⇒ 限流根本没约束到）。
    ★ 现已统一：**只在直接对端属于可信代理网段时**才信转发头
      （`MCP_GATEWAY_TRUSTED_PROXY_CIDRS`）⇒ 否则回落 `RemoteAddr`
      ⇒ ⇒ 与仓内 `admin/auth.go` 的 `clientIPFromRequest` **同款口径**。
    ★ **部署注意**：`MCP_GATEWAY_TRUSTED_PROXY_CIDRS` **未配置 ⇒ 不信 XFF**
      ⇒ 所有人的限流计数落到**直接对端**（生产即 nginx 的 IP）⇒
      「一个人输错会锁住所有人」⇒ ⇒ **必须**把 nginx 来源网段配进来
      （与主网关的 `LLM_GATEWAY_TRUSTED_PROXY_CIDRS` **同款要求**）。

55. **schema 的脱敏必须是「结构感知」的（2026-12-26 第九轮补记，第 52 条的续）**：
    第 52 条说「schema 走结构化脱敏 ⇒ 键名与结构逐字节保真」——
    ★ **这句话在初版实现里是错的** ⇒ ★ 本条是**订正**，不是新增。
    ⇒ 根因：初版直接调 `Redactor.MaskJSONResult`
      ⇒ 而 `MaskJSONResult` 是给**数据载荷**用的**值级**脱敏器
      ⇒ ⇒ 它明确「**键名也过脱敏**」⇒ ⇒ 对**数据载荷**是对的
      （载荷里键名带邮箱 ⇒ 那**就是**一条邮箱）
      ⇒ ⇒ 但对 **schema** 完全相反 —— **属性名是契约，不是数据**。
    ⇒ 实测**四条**契约破坏（★ 每条都有 PROBE 证据 ★）：
      ① **属性名被改写**（最严重）：`properties` 的属性名若带邮箱形状
        ⇒ 被改成 `[REDACTED_EMAIL]` ⇒ 客户端按 schema 生成的入参
        **键名对不上** ⇒ 调不通 ⇒ 这不是脱敏，是**改写契约**；
      ② **数字字面量被改成字符串**：`"minimum":9999999999999999`
        ⇒ `"minimum":"[REDACTED_BANKCARD]"` ⇒ **类型**从 number 变 string
        ⇒ JSON Schema 的**类型契约**破了（客户端校验器会拒）；
      ③ **`required` 里的标识符被改写** ⇒ 与 `properties` 的键名**对不上**
        ⇒ 校验器报「required 指向不存在的属性」；
      ④ **`enum` 的取值被改写** ⇒ 客户端按 enum 选值 ⇒ 选到**不存在的值**。
    ★ 现已统一：`maskSchemaFreeText`（`mcp/schema_mask.go`）
      ⇒ **只脱敏自由文本取值位**（`description` / `title` / `$comment` /
      `deprecated` / `default` / `example` 的字符串值，`examples` 的元素）
      ⇒ ⇒ **键名、`required` / `enum` / `const` / `pattern` 里的标识符、
      以及一切数字字面量** ⇒ **一律原样保留**
      ⇒ ⇒ schema 的**结构与契约**逐字节保真。
    ★ 取舍（诚实登记）：`default` / `example` 脱敏后**仍是字符串**
      ⇒ JSON **类型**不变 ⇒ 但若该字段同时被 `pattern` 约束
      ⇒ 占位符可能**不再匹配**该 pattern ⇒ 选「脱敏」不选「保约束」
      ⇒ 因为约束失配只影响**默认值提示**，而不泄漏会让上游自述的 PII
      直达调用方。
56. **可信代理网段必须能配到 IPv6（2026-12-26 第九轮补记）**：
    第 54 条把「只在直接对端属于可信代理网段时才信转发头」落地了
    ⇒ 但 `splitHostPort` 原本用 `strings.LastIndex(addr, ":")`
    ⇒ ⇒ IPv6 的 `[::1]:8080` 被切出 host=`[::1]`（**带方括号**）
    ⇒ ⇒ `net.ParseIP("[::1]")` 恒 nil ⇒ 网段判定恒 false
    ⇒ ⇒ **IPv6 对端永远不被采信** ⇒ 即使把 `::1/128` 配进去也不行。
    ★ 现已统一：改用 `net.SplitHostPort`（标准库自带 IPv6 括号处理）
      ⇒ ⇒ 网段判定对 IPv6 成立 ⇒ 配置**不再**是摆设。

57. **转发头的采信必须是「两条通道互证」（2026-12-26 第十轮新增，第 54/56 条的续）**：
    第 54 条把「只在直接对端可信时才信转发头」落地了
    ⇒ 但**取 XFF 的哪一跳**、以及**要不要信 `X-Real-IP`**，两个问题都还开着
    ⇒ ⇒ 本条把两个口径都定死。
    ★ **XFF 必须取「右端向左第一个非可信代理跳」**：
      仓内与 211 的 nginx 一律用
      `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for`
      ⇒ nginx **追加**它看到的真实对端
      ⇒ XFF = `<客户端自己伪造的>, <真实客户端>`
      ⇒ ⇒ **第一跳恰恰是攻击者可控的**
      ⇒ ⇒ 实测：轮换伪造 IP ⇒ 每次都落到不同的桶 ⇒ 限流被绕过。
    ★ **`X-Real-IP` 也不能无条件优先采信**（★ 本条最容易被漏掉 ★）：
      211 的真实 nginx 形态是
      `map $http_x_real_ip $ns_real_ip { default $http_x_real_ip; '' $remote_addr; }`
      ＋ `proxy_set_header X-Real-IP $ns_real_ip;`
      ⇒ ⇒ 客户端**自带** `X-Real-IP` 时 nginx **原样透传**（不覆盖）
      ⇒ ⇒ `X-Real-IP` **同样是客户端可伪造的**
      ⇒ ⇒ 把它放在最高优先级等于把刚补上的绕过口子重新打开。
    ★ 现已统一（**互证**口径）：
      ① 先从 XFF **右端向左**推出可信的客户端 IP（不可伪造 ⇒ 链由代理追加）；
      ② `X-Real-IP` **合法**且**等于**①的值 ⇒ 采信（两条独立通道互证成功）；
      ③ `X-Real-IP` **合法**但**不等于**① ⇒ **不采信**（与代理链矛盾 ⇒ fail-closed）；
      ④ **没有 XFF** ⇒ `X-Real-IP` 也**不采信**（无对照 ⇒ 无法证明）。
      ⇒ ⇒ 单条通道被伪造时**无法生效** ⇒ 两条通道必须同时指向同一个 IP。
    ★ 与主网关的差异（诚实登记）：`middleware.resolveClientIP` 是
      「`X-Real-IP` 优先」，但它的调用方是**主网关**
      （有 `origin.client_ip` 中间件兜底）⇒ 两处口径**有意不同**。

58. **同一类对象的**所有**自由文本字段必须一起过脱敏器（2026-12-26 第十轮新增，第 52/53 条的续）**：
    第 52 条要求「控制面发现面的脱敏必须覆盖适配器与 schema」，
    第 53 条要求「单条视图也必须脱敏」
    ⇒ 但两者都只遮了**部分字段** ⇒ ⇒ 口径继续分裂。
    ★ **适配器（Adapter）**：R9-1 只遮了 `Description` / `Instructions` 两个标量
      ⇒ 而 `DisplayName`（展示名）与 `UseCases` / `Tags` / `Work`
      （面向智能体的自由文本数组）**同样来自上游自述**
      ⇒ ⇒ 来源与可攻击性**完全同质** ⇒ ⇒ 必须一起遮。
      实测：四个字段同时原样回出上游写的邮箱，
      而**同一个响应体**里的 `Description` 已是 `[REDACTED_EMAIL]`。
    ★ **工具（Tool）**：**写响应面**（`POST /tools` / `PUT /tools/{name}`）
      与**读响应面**（`GET /tools` / `GET /tools/{name}`）口径**分裂**
      ⇒ ⇒ 且 `PUT` 是**局部更新** ⇒ 不带 `description` 时
      响应里是**注册面存的既有原文** ⇒ ⇒ 写响应面必须与读响应面同口径。
    ★ 现已统一：`maskAdapterForControl` 覆盖适配器的**六个**自由文本字段；
      `maskToolForControl` 同时用于读写两面；
      `/catalog` 的三组数组改用**脱敏后**的那份（不再从原文克隆）。
    ★ **不改**的字段：适配器 `Name` / `Endpoint` / `Capability` / `Visibility`
      与工具的 `Name` / `Adapter` 等**结构化治理元数据**
      ⇒ ⇒ 它们不是自由文本 ⇒ 脱敏会破坏契约。

59. **schema 的自由文本位包括**容器内部（2026-12-26 第十轮新增，第 55 条的续）**：
    第 55 条定的是「只脱敏自由文本**取值位**」，
    但「取值位」的**实现**只处理了**标量** ⇒ ⇒ 容器漏了。
    ★ 实测**四条**漏法（每条都有 PROBE 证据）：
      ① `default` 的值是**对象** ⇒ 对象内部的字符串不过脱敏器；
      ② `default` 的值是**数组** ⇒ 数组元素不过脱敏器；
      ③ `examples` 的元素是**对象** ⇒ 对象内部不过脱敏器；
      ④ `example` 的值是**对象或数组** ⇒ 同上。
    ★ 现已统一：容器帧继承「我在自由文本位之内」的标记
      ⇒ ⇒ 容器**内部**的**字符串值**该遮
      ⇒ ⇒ 而容器**内部的键名**仍**原样保留**（键名是契约，不是内容）
      ⇒ ⇒ 与第 55 条「键名／标识符／数字字面量一律原样」**不冲突**。
60. **审计环是长期留存面，自由文本必须在**写入前**统一脱敏（2026-12-26 第十三轮新增）**：
    历轮修法把「上游自述自由文本」按**字段**逐个补
    （第 11 条的 `Work`、第 29 条的 `Detail.error` …）
    ⇒ ⇒ 而 `AuditEvent.Tool` 与 `Detail.requested_tool`
    是**另外两个入口** ⇒ ⇒ **从没被审过** ⇒ ⇒ 明文进审计环。
    ★ 实测：审批创建被拒（工具名带邮箱）⇒ 审计事件的 `tool`、
      `detail.requested_tool` 与 `stats.by_tool` **三处**明文；
      工具名内嵌**上游自述的原始名** ⇒ 同样明文。
    ★ 为什么特别要紧：审计环**落盘**（`MCP_GATEWAY_AUDIT_FILE`）
      ⇒ ⇒ **已落盘的明文不会被自动清洗** ⇒ ⇒ 泄密面比响应体**更宽**。
    ★ 现已统一：脱敏闸前移到**唯一的写入口**（`AuditLog.Record`）
      ⇒ ⇒ `Tool` 与 `Detail` 的**字符串值**过脱敏器
      ⇒ ⇒ `Detail` 的**键名**与**非字符串值**、以及**原因码**
      （`Reason`）与**治理元数据**（`Adapter` / `Capability` /
      `Sensitivity` / `UserID` …）**原样**
      ⇒ ⇒ 这是「**默认安全**」而不是「默认不安全 + 逐条打补丁」
      ⇒ ⇒ 未来新增的自由文本字段**默认**就是安全的。
    ★ 边界：`GET /audit?tool=<原名>` 的**过滤语义不动**
      ⇒ ⇒ 脱敏后的事件只能按**脱敏名**过滤 ⇒ 登记为遗留
      （第 61 条的取舍）。
61. **控制面的「用户自填自由文本」也要脱敏（2026-12-26 第十三轮新增）**：
    第 52 条把控制面的四类对象纳入脱敏口径
    （工具／适配器／智能体／技能）⇒ ⇒ 而**审批**是**第五类对象**
    ⇒ ⇒ 它的 `Reason`（申请理由，**用户自己写**）**从没被审过**
    ⇒ ⇒ 原样回出。
    ★ 实测：`POST /mcp/control/approvals` 的响应体、
      `GET /mcp/control/approvals` 的列表面 ⇒ **两处都明文**。
    ★ 现已统一：审批的**创建／列表／裁决**三面统一走脱敏器
      ⇒ ⇒ 只遮 `Reason`；`Tool` / `Requester` / `DecidedBy` /
      `Status` / `ID` 是**契约与治理元数据** ⇒ **原样**
      （`Tool` 是**精确工具名**、用于审批闸匹配 ⇒ 遮了会破坏授权链）。
    ★ 为什么「用户自填」也必须遮：审批理由里写客户邮箱、身份证、
      手机号是**完全正常**的用法 ⇒ ⇒ 而审批列表是**管理面**的常驻视图
      ⇒ ⇒ 明文会**长期停留**在运维屏幕上 ⇒ ⇒ 与「上游自述」同源同质。
62. **工具的**原始名**与控制面**路由表**也要脱敏（2026-12-26 第十三轮新增，第 58 条的续）**：
    第 58 条定的是「同一类对象的**所有**自由文本字段一起过脱敏器」
    ⇒ ⇒ 而 `Tool.RawName`（**上游自己声明的原始工具名**）
    与 `GET /mcp/control/routes` 的 `raw_name` **从未被遮**
    ⇒ ⇒ 而**同一个响应体**里的 `description` **已被遮**
    ⇒ ⇒ **同一个对象、两条面、口径分裂**肉眼可见。
    ★ 实测：`/tools`、`/tools/{name}`、`/catalog`、`/routes`
      **四面**原样回出上游写的邮箱。
    ★ 现已统一：`RawName` 过脱敏器（`/catalog` 用**脱敏后**的那份）
      ⇒ ⇒ 而**暴露名**（`name`＝`<adapter>__<tool>`）**原样**
      ⇒ ⇒ 客户端照暴露名调用的契约**零变化**
      ⇒ ⇒ 内部路由**仍取原样**（`ToolRawName` 读的是注册面）⇒ 行为不变。
63. **manifest 的**键名位**也可能携带 PII（2026-12-26 第十三轮新增，第 55 条的续）**：
    第 55 条定的是「schema 的键名是契约」⇒ ⇒ 而 **manifest** 的键名
    **不被网关自身按名取用**（全仓只有 `maskSkillForControl` 读它
    ⇒ 只做脱敏）⇒ ⇒ 它是**给人看的**自由文本，不是**机器依赖的**契约
    ⇒ ⇒ PII 形状的键名会**从键名位**漏出去。
    ★ 实测：manifest＝`{"note":"…","<邮箱>":"v"}` ⇒ 键名位**明文**。
    ★ 现已统一：manifest 的**键名**与**值**同款脱敏
      ⇒ ⇒ **契约词汇**的键名（`name` / `description` / `tools` /
      `entry` …）**逐字节原样**（脱敏器的规则表认不出它们 ⇒ 自动原样）
      ⇒ ⇒ PII 形状的键名该遮
      ⇒ ⇒ 键名被遮后**可能**撞名 ⇒ ⇒ 沿用既有「同对象内 `#2` 后缀」
      防撞（重复键 ⇒ 客户端按 map 解析时**后者覆盖前者** ⇒ 静默丢数据）。
    ★ 与第 55 条**不冲突**：schema 的键名是**入参契约**（必须保真），
      manifest 的键名**无人按名取用**（可遮）⇒ ⇒ 两个面各按各的契约走。
64. **审计环的自由文本清单必须**穷举**，且容器内部也要脱敏（2026-12-26 第十三轮补记，第 60 条的续）**：
    第 60 条把脱敏闸前移到**唯一的写入口**（`AuditLog.Record`）
    ⇒ ⇒ 方向对 ⇒ ⇒ 但那条闸的**口径清单**只列了 `Tool` 与 `Detail`
    ⇒ ⇒ 而审计事件里还有**两个**自由文本位没被列进去
    ⇒ ⇒ 且 `Detail` 的**嵌套容器**被当成了「结构化元数据」。
    ★ 漏掉的位一：**`Method`** 与 **`Reason`**
      （★第十三轮补记 R13-6 ★）
      ⇒ 方法名**完全由客户端自填**（`Mcp-Method` 头或 body 里的 `method`）
      ⇒ ⇒ 且它在**两条路**上进审计环：
        ① `Method` 字段本身；
        ② `Reason`（★ `dispatch` 的 default 分支把它塞进了
          `method %q not supported` 这条错误文案 ★）。
      ★ 实测：`method` ＝ `"weird/<邮箱>"` ⇒ 审计事件的 `method` 与
        `reason` **两处**明文。
    ★ 漏掉的位二：**`Detail` 的嵌套容器**（★ 第十三轮补记 R13-7 ★）
      ⇒ `Detail` 的值若是 `[]string` / `[]any` / `map[string]any`
      ⇒ ⇒ 容器**内部**的字符串原样
      ⇒ ⇒ 而 `detail.granted_scopes` 正是 `[]string`
      ⇒ ⇒ 且 **scope 字符串没有封闭词表校验**（`IssueKey` 原样存
        `spec.Scopes`）⇒ ⇒ 客户端可自由写入。
      ★ 实测：`POST /mcp/control/keys` 申请 scope＝`"mcp.weird/<邮箱>"`
        ⇒ ⇒ 审计事件的 `detail.granted_scopes` **明文**。
    ★ 现已统一：`Method` / `Reason` / `Detail` 的**递归值**都过脱敏器
      ⇒ ⇒ 而**原因码**（`unauthorized` / `rate_limited` /
        `approval_created` …）与**契约词汇**（`tools/call` /
        `mcp.read` …）**逐字节原样**
      （★ 脱敏器**认不出**它们 ⇒ 自动原样 ★）
      ⇒ ⇒ 分析口径（`riskCategory` 按 `Reason` 子串分类、
        `dimensionValue` 按 `Method` / `Tool` 分组）**不被打散**。
    ★ 边界：`Detail` 的**键名**与**数字 / 布尔**仍**原样**
      （键名是契约；数字是计数 ⇒ 遮了破坏统计口径）。
65. **控制面的**凭证**对象也要脱敏（2026-12-26 第十三轮新增，第 61 条的续）**：
    第 61 条把控制面的「用户自填自由文本」纳入口径 ⇒ ⇒ 而**凭证**
    （`Key`）是控制面的**第六类对象**（工具／适配器／智能体／技能／审批之后）
    ⇒ ⇒它的**用户自填**位从没被审过 ⇒ ⇒ 原样回出。
    ★ 实测：`POST /mcp/control/keys` 在七个位里各写一个邮箱 ⇒
      `GET /mcp/control/keys` 的**列表面**七处**明文**。
    ★ 涉及七个位：`Scopes`（scope **没有封闭词表校验**）／
      `AllowedTools` / `DeniedTools` / `AllowedAdapters`（允许表
      **支持通配语义**）／`Name`（人写的备注）／`AgentID`／
      `Bindings` 的**键名**。
    ★ 现已统一：**创建／列表／轮换**三个响应面统一走脱敏器
      ⇒ ⇒ 而 `ID` / `Prefix` / `Status` / `TenantID` / `OrgID` /
      `UserID` / `ToolAllowEnforce` / `ExpiresAt` / 时间戳
      与 `Bindings` 的**值**（开关）**原样**。
    ★ 为什么遮响应**不破坏授权链**：
      授权判定（`HasScope` / `keyAllowsTool` / `keyAllowsAdapter`）
      **读的是注册面**（`g.store.GetKey`）⇒ ⇒ **不是**这份响应
      ⇒ ⇒ 遮展示值**零行为变化**。
 ★ 而**未知 scope 本就不授权**（`HasScope` 只做精确相等）
      ⇒ ⇒ 遮 `Scopes` **不改变任何授权语义**。

66. **控制面签发凭证时 scope 必须在封闭词表内（2026-12-26 第十四轮新增，第 65 条的续）**：
    `POST /mcp/control/keys` 此前原样接收任意 scope 字符串，未知 scope 会进入注册面、审计环与控制面读出面。
    现在未知 scope 返回 400 `unknown scope`，响应列出 `unknown_scopes` 与 `valid_scopes`。
    合法词表是控制面能力位 `ControlScopes()` 加上写授权位 `mcp.write`；省略 scopes 仍使用默认档 `[mcp.read, mcp.execute]`。
    存量 key 的读取与授权判定不受影响。

67. **审计环与控制面凭证的身份维度位同样脱敏（2026-12-26 第十四轮新增）**：
    `UserID` / `OrgID` / `AgentID` / `Team` 来自签发请求体，属于用户自填文本。
    审计环写入前对这四个位脱敏；控制面凭证响应（创建、列表、轮换）对 `user_id` / `org_id` 脱敏。
    第 60 条与第 65 条中「`UserID` / `OrgID` 原样」的说法以本条为准。
    审计 `Detail` 的键名也过脱敏器：不含 PII 形状的契约键名逐字节原样；键名在同一对象内撞名时追加 `#2`／`#3` 后缀，嵌套对象同样处理。
    取舍：审计查询按 `user_id` 原值过滤不再命中已脱敏的事件，需按脱敏后的值过滤。

68. **共享凭证路径保留 `mcp.write`，工具调用指标的 tool label 有界（2026-12-26 第十四轮新增）**：
    宿主 API key 的能力位投影此前按控制面词表过滤，`mcp.write` 被静默丢弃。现在共享凭证路径同时认可 `WriteScopes()`。
    `mcp.write` 仍不进入 `ControlScopes()`，因此不出现在 RFC 9728 的 `scopes_supported` 中；admin 仍不隐含写授权。
    `mcp_gateway_tool_calls_total` 与 `mcp_gateway_tool_call_latency_seconds` 的 `tool` label 此前直接使用客户端自填的工具名。
    现在只有注册表中登记过的工具使用登记名，经规范化名回退解析的未登记工具统一记为 `<adapter>__unregistered`。

69. **审计环的应用／画像／负载维度位同样脱敏（2026-12-27 第十五轮新增，第 67 条的续）**：
    第 67 条遮了 `user_id` / `org_id` / `agent_id` / `team` 四个身份维度位，
    但漏了 `application_code` / `client_profile` / `workload_id` —— 而这三个位来自
    **宿主 API key 的元数据**（`api_keys.application_code` / `default_client_profile`），
    同样是**用户自填**的自由文本，且随 NDJSON 落盘。现在审计环写入前对这三个位一并脱敏。
    边界：`tenant_id` / `key_id` / `sensitivity` / `adapter` 原样（结构化治理元数据）。
    ★ 订正（第十六轮）：`capability` 曾被列为「原样」，但该前提**不成立** ——
    能力域在控制面写入口**没有封闭词表** ⇒ ⇒ 见第 76 条。

70. **审计查询按原值过滤恢复可用（2026-12-27 第十五轮新增）**：
    第 67 条把**事件值**遮了，而查询条件是**原值** ⇒ ⇒ 按 `user_id` / `org_id` /
    `application_code` 等过滤**恒零命中** ⇒ ⇒ 审计查询面静默失效
    （`GET /mcp/control/audit?user_id=<原值>` ⇒ `events: []`，HTTP 200 看着像「没事件」）。
    现在**过滤值也过同一个脱敏器** ⇒ ⇒ 按原值过滤**命中**、按脱敏后的值过滤**也命中**
    （脱敏器对占位符幂等）。过滤值**只用于比较**，响应里只有已脱敏的事件 ⇒ 不新增明文回出面。
    ★ 已知取舍：两个不同原值可能脱敏成同一个占位符 ⇒ 按其一过滤**可能**多命中另一人的事件
    （与 R-L491-1 / R-L491-2 同族）。

71. **审批的申请人与裁决人同样脱敏（2026-12-27 第十五轮新增）**：
    第 60 条那条（第十三轮 R13-1）遮了审批的**申请理由** `Reason`，
    但漏了 `requester` / `requester_subject` / `decided_by` —— 而这三个位是服务端按
    调用者身份推导的，那个身份里的 `user_id` 是**控制面请求体自填**的。
    现在审批对象的这三个位也过脱敏器（创建／列表／裁决三面同口径）。
    边界：`id` / `tenant_id` / `tool` / `status` / `expires_at` 原样
    （`tool` 是精确工具名、用于审批闸匹配；`id` 是审批凭据的寻址键）。

72. **方法名指标的 label 取值有界（2026-12-27 第十五轮新增）**：
    第七轮 R7-11 把 `mcp_gateway_requests_by_method` 的 label 从 `Mcp-Method` **请求头**
    换成了 body 里的 `method` ⇒ ⇒ 修掉了「**未认证**即可无界撑爆基数」那个洞，
    但**取值仍是客户端自由文本** ⇒ ⇒ 已认证的客户端仍能把基数撑到无界
    （实测：一把合法 key 连发 3 个自造方法名 ⇒ 3 条永久保留的序列）。
    现在 label 收敛到**协议方法名词表**：`initialize` / `ping` / `tools/list` / `tools/call` /
    `resources/list` / `resources/read` / `prompts/list` / `notifications/initialized` /
    `notifications/cancelled` **逐字节原样**，其余归到 `unknown`
    ⇒ ⇒ 取值集合由协议本身约束 ⇒ 既有看板按真实方法名做的分面不受影响，
    而「有多少请求用了协议外方法名」这个信号不丢（归到 `unknown` 而不是丢弃）。

73. **签发凭证时 scope 归一（2026-12-27 第十五轮新增，第 66 条的续）**：
    第 66 条那条（第十四轮 R14-1）用 `TrimSpace` **判定**未知 scope，
    而落库时**原样存** ⇒ ⇒ 客户端写 `" mcp.read "`（带空格）⇒ 校验**通过**（201 Created）
    ⇒ ⇒ 落库带空白 ⇒ ⇒ `HasScope` 只做**精确相等** ⇒ ⇒ **拿不到** `mcp.read`
    ⇒ ⇒ **静默降权**（比拒绝更危险：客户端以为生效，到运行期才发现调不动）。
    现在落库前把每个 scope **去空白 + 去重**（空串丢弃）⇒ ⇒ 判定口径与落库口径**同形**
    ⇒ ⇒ 不再静默降权。存量 key 不受影响，授权判定语义不变（`HasScope` 仍是精确相等）。

74. **审计查询面的过滤维度与 `AuditFilter` 字段集同形（2026-12-27 第十六轮新增）**：
    `GET /mcp/control/audit` 此前**手抄**了一份**更短**的过滤维度
    （只有 `user_id` / `key_id` / `tool` / `adapter` / `kind` / `outcome` 六个），
    而 `AuditFilter` 有**十四个**维度 ⇒ ⇒ 其余八个维度
    （`org_id` / `department` / `application_code` / `client_profile` /
    `workload_id` / `team` / `capability` / `work` / `sensitivity`）被**静默忽略**
    ⇒ ⇒ **不是零命中，是「以为过滤了、其实没过滤」**
    ⇒ ⇒ 运维按 `org_id` 查 ⇒ 拿回**别的组织**的事件 ⇒ 而 HTTP 200 ＋ 一屏事件
    ⇒ ⇒ 看着像「查到了」（实测：`?org_id=org-A` 返回 `org-A` ＋ `org-B` 两条）。
    现在两个查询面（`/audit` 与 `/analysis`）**共用同一个装配函数**
    ⇒ ⇒ 以后新增维度**不可能**再分裂（新增只改一处）。
    边界：`/audit` 的 `limit` 默认 100，`/analysis` 要全量 ⇒ 两个面的 limit 语义**有意不同**。

75. **控制面读出面遮蔽控制面自填的名称位（2026-12-27 第十六轮新增）**：
    第 69 条那条判据是「**用户自填**的自由文本要遮」，但历轮豁免清单把
    **名称位**（适配器 `name` / 工具 `name` / 智能体 `name` / 技能 `name`）
    当成「结构化治理元数据」⇒ ⇒ 而那个前提**不成立**：
    控制面写入口只校验「非空」，**没有任何字符集约束**
    ⇒ ⇒ 控制面可写 `"name":"agent <邮箱>"` ⇒ ⇒ `GET /agents` / `GET /skills`
    **原样回出**（实测两处明文）。
    现在**智能体名**与**技能名**过脱敏器（两者都按 **`ID`** 寻址 ⇒ ⇒ 遮它零副作用）。
    ★ 边界（**寻址键不可遮**）：**适配器 `name`** 与**工具 `name`** 是
    **寻址键**（`GET /adapters/{name}` / `GET /tools/{name}` 按它查，
    工具暴露名 `<adapter>__<tool>` 也由它拼出）⇒ ⇒ 遮它**破坏契约**
    ⇒ ⇒ 本轮**只登记不代改**（见第 79 条遗留）。

76. **适配器能力域必须落在封闭词表内（2026-12-27 第十六轮新增）**：
    `validateAdapterPolicy` 只校验 `visibility` 与 `sensitivity`
    ⇒ ⇒ **能力域没有任何词表约束** ⇒ ⇒ 控制面可写
    `"capability":"cap <邮箱>"` ⇒ ⇒ 明文进审计环
    ⇒ ⇒ **随 NDJSON 落盘**（长期留存面 ⇒ 泄密面比响应体更宽）
    （实测：数据面 `tools/call` 的审计事件 `capability="<邮箱>"` ⇒ 落盘文件含明文）。
    现在写入口复用**入站能力域已在用的那张封闭词表**
    （`code` / `memory` / `agent` / `wiki` / `apikey` / `federation` / `reasoning`）
    ⇒ ⇒ 非法值返回 400（与 `visibility` / `sensitivity` 同款语义）
    ⇒ ⇒ 适配器默认能力域与请求级覆盖**不可能**分裂
    （与 R14-3「三份 scope 词表同源」同款口径）。
    ★ 空值**放行**（能力域可选 ⇒ 不设默认能力域是合法形态）。
    ★ 既有部署**零影响**：全仓适配器 `capability` 的取值只有 `memory` 与 `code`
    ⇒ ⇒ 都在词表内 ⇒ ⇒ 注册与调用行为零变化。
    ★ 审计环侧**另有一道兜底**：能力域位也过脱敏器 ⇒ ⇒
    **存量**适配器（写入口收口之前注册的）的能力域**同样**不落明文。
    ★ 合法能力域**逐字节原样**（脱敏器认不出 `memory` 等词）
    ⇒ ⇒ 分析面的「按能力域分面」口径**零变化**。

77. **审计过滤值的脱敏口径随维度补齐同步（2026-12-27 第十六轮新增）**：
    与第 70 条那条**同款** ⇒ ⇒ 过滤值与事件值走**同一个**脱敏口径
    ⇒ ⇒ 按原值过滤**命中**、按脱敏后的值过滤**也命中**。
    ★ 新增被遮的过滤维度（随第 74 条一起补齐）：
    `org_id` / `department` / `application_code` / `client_profile` /
    `workload_id` / `team` / `work` / `capability`。
    ★ **不遮**的过滤维度：`tenant_id` / `key_id` / `adapter` / `kind` /
    `outcome` / `sensitivity` ⇒ ⇒ 结构化治理元数据 ⇒ 遮了破坏筛选口径。

78. **scope 归一落在真正的写入口（2026-12-27 第十六轮新增，第 73 条的续）**：
    第 73 条那条把归一挂在 `POST /mcp/control/keys` 这**一个** handler 上，
    而 `IssueKey` 是**所有**签发路径的**唯一**写入口 ⇒ ⇒ 其余路径
    （**轮换** `RotateKey` → `IssueKey`、**bootstrap** 审批 → `IssueKey`、
    **直接**调用 `IssueKey` 的**嵌入式**用法）**全部绕过**归一
    ⇒ ⇒ 存量带空白的 scope 经**轮换**后**继续带空白**
    ⇒ ⇒ 静默降权**经轮换存活**（实测：轮换后 scope 仍带前后空白）。
    现在归一落在 **`IssueKey`** ⇒ ⇒ 覆盖**全部**签发路径
    ⇒ ⇒ 存量 key 本身不受影响（不回写注册面）
    ⇒ ⇒ 只有**新签发／新轮换**出来的 key 拿到归一后的 scope。

79. **登记项：注册名与 `tenant_id` 的字符集约束待 owner 裁决（2026-12-27 第十六轮新增）**：
    本轮把「用户自填自由文本要遮」这条判据复审到**豁免清单**本身时，
    发现**注册名**与**租户标识**是「自填但不可遮」的两类位
    ⇒ ⇒ 本轮**只登记不代改**：
    · **适配器 `name` / 工具 `name`**：是**寻址键** ⇒ 遮它**破坏契约**
      ⇒ ⇒ 若要根治，应走**写入口字符集收口**（如限定为
      `[A-Za-z0-9._-]+`）⇒ ⇒ 但那会**拒绝**既有含特殊字符的注册名
      ⇒ ⇒ **需 owner 裁决**：收口字符集 vs 允许自由文本并只遮读出面。
    · **`tenant_id`**：控制面可自填 ⇒ ⇒ 明文进审计环并随 NDJSON 落盘
      （实测）⇒ ⇒ 但遮它**破坏租户隔离查询**（`auditTenant` 按它过滤）
      ⇒ ⇒ **需 owner 裁决**：收口字符集 vs 改用内部不可逆标识。

80. **审计**导出**面也共用过滤器装配（2026-12-27 第十七轮新增，第 74 条的续）**：
    第 74 条那条把 `/audit` 与 `/analysis` **共用**了同一个装配函数
    ⇒ ⇒ 方向正确 ⇒ ⇒ 但那份「同一个过滤器只有一个装配点」的承诺
    **只兑现了两个面** ⇒ ⇒ **第三个装配点被漏掉**：
    `GET /mcp/control/audit/export` 仍手写 `AuditFilter{TenantID: …}`
    ⇒ ⇒ 运维在导出 URL 上加 `?org_id=org-A` ⇒ ⇒ **静默忽略**
    ⇒ ⇒ 导出的是**整个租户**的事件 ⇒ ⇒ 拿着导出文件做 SIEM 对账
    ⇒ ⇒ **按组织切片的结论是错的**
    （实测：`?org_id=org-A` 回出 `org-B` 的事件行）。
    现在导出面**共用同一个装配函数** ⇒ ⇒ 三个查询面
    （`/audit` / `/analysis` / `/audit/export`）**口径同形**。
    ★ 边界：**导出面不设 limit**（导出全量已保留事件 ⇒ 与 `/analysis` 同款）；
    响应头仍是 `application/x-ndjson`（既有契约不变）；
    非法 `sensitivity` / `since` / `until` ⇒ ⇒ **400**（与另两面同款）。

81. **能力域的过滤值与事件值同口径（2026-12-27 第十七轮新增，第 77 条的续）**：
    第 76 条那条把能力域收进封闭词表 ⇒ ⇒ 事件侧的 `capability` 位
    也被脱敏 ⇒ ⇒ 而**过滤侧漏了**它 ⇒ ⇒ 唯一「事件侧被遮、过滤侧未遮」
    的维度位 ⇒ ⇒ 按**原值**过滤**恒零命中**、按**脱敏值**过滤**也命中不了**
    （事件值是 `cap [REDACTED_EMAIL]`、过滤值是 `[REDACTED_EMAIL]`
    ⇒ ⇒ 前后缀不同 ⇒ ⇒ 也不命中）⇒ ⇒ HTTP 200 + 空数组
    ⇒ ⇒ 运维看着像「没事件」（实测：按原值过滤 count=0）。
    现在过滤值**同口径**过脱敏器 ⇒ ⇒ 两种口径都能命中。
    ★ **合法**能力域**逐字节原样**（`memory` / `code` 等脱敏器认不出）
    ⇒ ⇒ 分析面「按能力域分面」口径**零变化**。
    ★ 订正：第 77 条那条曾把 `capability` 列进「新增被遮的过滤维度」
    ⇒ ⇒ **当时代码未兑现** ⇒ ⇒ 本条补齐（文档与代码现已一致）。

82. **★ 行为变更登记：`/audit` 与 `/audit/export` 对非法时间／敏感度参数返回 400 ★**：
    第 74 条那条让两个面共用 `analysisFilterFromRequest` ⇒ ⇒ 该函数
    对非法 `sensitivity` / `since` / `until`（以及 `until < since`）**返回错误**
    ⇒ ⇒ **改前** `/audit` 只有 6 个维度，这三类参数**全部静默忽略** ⇒ ⇒ 恒 200
    ⇒ ⇒ **改后** 非法值 ⇒ ⇒ **400**（与 `/analysis` 同款）。
    ⇒ ⇒ 这是**行为变化**（不是纯能力增强）⇒ ⇒ 既有客户端若误传
    这三类参数，会从 200 变 400 ⇒ ⇒ **显式登记**在此
    （本仓纪律：行为变化必须登记，不得隐没）。
    ★ 为什么仍然保留这个变化：`/audit` 与 `/analysis` **口径同形**
    正是第 74 条那条的目的 ⇒ ⇒ 「两个面一个宽松一个严格」才是真正的分裂。
    ★ 空值（`?sensitivity=`）**仍然放行** ⇒ ⇒ 不传参数的老客户端不受影响。

## 4. 排障

| 症状 | 排查 |
|---|---|
| 数据面全 401 | 凭证未登记/已吊销/外部账本不可达；看审计 `reason=unauthorized` 与 `ledger_unavailable` |
| 控制面 503 | 未配置 `MCP_GATEWAY_ADMIN_TOKEN`（且请求方不是带 scope 的有效 key） |
| 管理后台「MCP 接入与管理」页 503 | 同源代理未注入管理令牌：网关未配置 `MCP_GATEWAY_ADMIN_TOKEN`（响应体 `mcp control plane unavailable: MCP_GATEWAY_ADMIN_TOKEN is not configured`） |
| 控制面 401 | 管理令牌不对（或用了 `X-Admin-Token` 头，值需等于管理令牌）；业务 key 不在账本/已吊销 |
| 控制面 403 | 身份有效但**权限不足**：响应体的 `required_scope` 就是这条路由要的能力位；`reason=scope_escalation` 表示试图签出超出自身权限的凭证；`reason=tenant_mismatch` 表示跨租户 |
| 控制面 503（账本不可达） | 外部账本不可达 ⇒ 控制面 fail-closed（数据面仍 fail-open） |
| 控制面 404 | 路径写错（控制面挂在 `/mcp/control` 前缀下） |
| 工具 404 | 工具未注册；控制面 `POST /mcp/control/tools` 注册，或开 `MCP_GATEWAY_AUTO_REGISTER` |
| 工具 403 | 逐条查：scope → 可见性 → 允许表 → backend 绑定 → 审批凭据（审计 `reason` 会指明是哪一道） |
| 上游 502/503 | 看 `/mcp/control/health` 的适配器状态与熔断态（该面需 `mcp.topology`）；熔断打开时返回 503；`last_passive_call.error_kind` 给出最近一次 `tools/call` 的归类（config/timeout/network/auth/not_found/rate_limit/server/http_status/protocol/canceled），审计 `reason=upstream_error` 的 Detail 同带 `error_kind`/`status_code` |
| 转发面 502 | 全部上游都失败（`reason=forward to upstream failed`）⇒ 上游故障**不再**被伪装成空结果；查各上游的健康态与 `error` 字段 |
| 转发面 403 `forward_target_forbidden` | `resources/read` 的 URI 归属到某个上游，但该上游对这把 key **不可见**（`bindings` 禁用／适配器停用／key 不允许）⇒ 无权访问，不是「资源不存在」 |
| 转发面 403 `missing scope mcp.read` | 这把 key 既无 `mcp.read` 也无 `mcp.execute` ⇒ 转发面与工具面同口径拒绝 |
| 工具 403 `does not cover any tool` | 审批凭据的 `tool` 为空 ⇒ 审批**必须**显式绑定工具（空工具审批一律拒绝，不会放行任何工具） |
| 工具 403 `covers a wildcard tool set` | 审批凭据的 `tool` 是**通配**（`*`／`memora__*`）⇒ 通配审批一律拒绝（创建侧回 `400`，存量审批在使用侧回 `403`）⇒ 请按**具体工具名**重新申请 |
| 工具 403 `belongs to another principal` | 审批的申请主体与当前调用主体不一致 ⇒ 审批不可跨主体使用（空 `requester` 的租户通用批只对管理令牌生效） |
| 审批裁决 403 `self_approval_denied` | 业务 key 试图裁决**自己申请**的审批（或申请人未知的历史审批）⇒ 申请人 ≠ 裁决人 |
| 审批裁决 403 `approval_already_decided` | 这条审批**已被裁决过**（approved/rejected）⇒ 不可改判（此前可反复覆写审计链）⇒ 改判须**重新申请**一条新审批 |
| 审批裁决后凭据「不再过期」 | 已被裁决的审批若**本该过期**却仍可用 ⇒ 检查裁决请求体是否**带了 `expires_at`**（不带 ⇒ 保留原值；带 ⇒ 用裁决人给的值） |
| 客户端拿到 `200` 但结果为空（转发面） | 归属**不可判定**时按 URI 去重后可能只剩一条；查审计 `kind=upstream` 事件确认上游**真的被调用**过（`forwarded` vs `failed`） |
| 转发面读取的资源**内容属于别的上游** | 若客户端**未先拉清单**（网关没观测到归属表）⇒ 归属不可判定 ⇒ 回退广播 ⇒ 合并结果按 URI 去重只留**首条** ⇒ 首条取决于上游顺序 ⇒ **先调一次 `resources/list`** 再读 URI ⇒ 归属表命中 ⇒ 精确单播到真正的发布者 |
| 转发面结果里少了**上游自己的别的资源** | 广播回退时**只保留请求 URI 的条目**（第三轮收口）⇒ 上游回别的资源时会被过滤 ⇒ 这是**预期行为**（读 A 的资源不该拿到 B 的无关内容） |
| 审计查询**按原值过滤查不到**（`events: []`） | 第十五轮 R15-2 前：事件值已脱敏而过滤值未脱敏 ⇒ 恒零命中 ⇒ 现在过滤值同口径脱敏 ⇒ **按原值与按脱敏后的值都能查到** ⇒ 若仍查不到 ⇒ 查 `tenant_id` 是否与调用方的租户一致 |
| 签发的 key **调不动**（明明有 `mcp.read`） | 第十五轮 R15-5 前：scope 带**前后空白**落库 ⇒ `HasScope` 精确相等 ⇒ 静默降权 ⇒ 现在落库前归一 ⇒ **存量**带空白的 key 需重新签发 |
| `mcp_gateway_requests_by_method` 只剩 `unknown` | 第十五轮 R15-4 起：协议外方法名统一归到 `unknown`（label 取值有界）⇒ 协议内方法名（`tools/call` 等）**仍逐字节原样** ⇒ 若连协议内方法名也只见 `unknown` ⇒ 检查网关版本 |
| 审计查询**按某维度过滤却拿回别的组织/别的应用的事件** | 第十六轮 R16-1 前：`/audit` 的过滤维度**少于** `AuditFilter` 字段集 ⇒ 被忽略的维度上「以为过滤了、其实没过滤」⇒ 现在两个查询面**共用同一个装配函数** ⇒ 若仍复现 ⇒ 检查网关版本 |
| 审计**导出**文件里**按维度筛选是假的**（导出的是全量） | 第十七轮 R17-1 前：`/audit/export` 是**第三个**过滤装配点 ⇒ 仍只按租户过滤 ⇒ `?org_id=` / `?tool=` 等**静默忽略** ⇒ 现在导出面**共用同一个装配函数** ⇒ 若仍复现 ⇒ 检查网关版本 |
| 审计查询按 `capability` 过滤**恒零命中** | 第十七轮 R17-2 前：能力域**事件侧被遮**而**过滤侧未遮** ⇒ 原值与脱敏值**都**命中不了 ⇒ 现在过滤值同口径脱敏 ⇒ 合法能力域（`memory` / `code` 等）**逐字节原样** ⇒ 仍是零命中 ⇒ 检查网关版本 |
| `/mcp/control/audit` 返回 **400** `invalid since` / `invalid sensitivity` | 第十七轮 R17-3（行为变更登记）：两个查询面共用过滤器装配 ⇒ 非法参数**显式报错**（改前是**静默忽略** ⇒ 恒 200）⇒ 去掉这些参数即可；**空值仍然放行** |
| `POST /mcp/control/adapters` 返回 400 `capability must be one of ...` | 第十六轮 R16-3 起：适配器能力域**必须**落在封闭词表内（与入站 `?capability=` 同一张表）⇒ ⇒ 把能力域改成词表内的值，或**留空**（留空合法 ⇒ 不设默认能力域） |
| `POST /mcp/control/adapters` 返回 400 且能力域看着没问题 | 检查能力域是否有**前后空白或大小写**（词表是**精确相等**：`code` / `memory` / `agent` / `wiki` / `apikey` / `federation` / `reasoning`） |
| 轮换凭证后新 key **仍调不动**（明明有 `mcp.read`） | 第十六轮 R16-5 前：归一只挂在**签发 handler** 上 ⇒ ⇒ 轮换路径**绕过**归一 ⇒ ⇒ 存量带空白的 scope **经轮换存活** ⇒ 现在归一落在 `IssueKey` ⇒ ⇒ **存量**带空白的 key 仍需重新签发 |
| 转发面读取的资源**内容属于别的上游**（且客户端**只拉过** `prompts/list`） | 第四轮修复前：提示词 **`name`** 会进资源归属表 ⇒ 一个叫 `<adapter>__<uri>` 的提示词名能占住该资源的归属 ⇒ 第四轮起归属表**只**记 `resources/list` 的 URI ⇒ 若仍复现 ⇒ 查是否有**自定义上游**在 `prompts/list` 里声明了形似资源 URI 的 `name` |
| 转发面 `resources/read` **回空**（但上游**确实回了内容**） | 第四轮修复前：广播回退的过滤按**逐字相等**判 ⇒ 上游回显**加了规范化前缀**的同一资源（如请求 `mem://doc`、上游回 `memora__mem://doc`）⇒ 正确内容被当「无关条目」丢掉 ⇒ 第四轮起判据放宽为「**剥掉适配器规范化前缀后相等**」⇒ 仍复现 ⇒ 确认上游回的是**别的**资源（那就是**预期过滤**） |
| 转发面 `resources/read` **恒 403** `forward_target_forbidden`（但该上游**已下线**） | 第四轮修复前：归属表里的**陈旧条目**仍指向已下线的适配器 ⇒ 可见性判定判「不可见」⇒ 永久 403 ⇒ 第四轮起查表会**校验适配器是否还在** ⇒ 已下线 ⇒ 改回退广播 ⇒ 仍复现 ⇒ 检查适配器名是否有**大小写/改名**（同名复用时旧归属仍生效） |
| 转发面读到的资源**内容属于共享适配器**（而真正持有它的是租户自有适配器） | 第五轮修复前：共享适配器与**租户自有同名适配器**同时出现在候选集里 ⇒ 按名字的归属／路由判定分不清是哪一个 ⇒ 客户端可能读到**共享那份** ⇒ 第五轮起数据面按 `GetAdapter` 口径**去重**（租户自有遮蔽同名共享）⇒ 仍复现 ⇒ 检查是否**共享与租户自有**各注册了一个**同名**适配器（建议改名） |
| 客户端在 `tools/list` 里看到上游声明的**邮箱／卡号** | 第五轮修复前：`tools/list` **整个路径**没有脱敏调用 ⇒ 上游**自己声明**的 `description` 原样回给客户端 ⇒ 第五轮起清单体过结构化脱敏 ⇒ 仍复现 ⇒ 检查该上游的 `description` 是否**真的**含敏感形状（脱敏只改**出参**，不改上游自身） |
| 上游 5xx 时客户端收到的错误消息里**含邮箱／卡号／凭据** | 第五轮修复前：脱敏闸只挂在**成功**出参上 ⇒ 上游错误体原样进 `message` ⇒ 第五轮起三个插值点全走脱敏器 ⇒ 仍复现 ⇒ 检查是否走了**未升级**的网关二进制 |
| 审计环里出现上游错误体的**明文凭据／PII** | 第五轮修复前：错误体原样进审计 `Detail`（审计环**长期留存** ⇒ 泄密面比响应体更宽）⇒ 第五轮起审计 `Detail` 也过脱敏器 ⇒ 仍复现 ⇒ 查审计落盘文件 `MCP_GATEWAY_AUDIT_FILE` 的历史内容（**已泄漏内容不会被自动清洗** ⇒ 需按密钥轮换流程处置） |
| 审批裁决 403 `self_approval_denied`（**同租户内两把 key**） | 第五轮修复前：主体标识在**无 UserID** 时回退 **KeyID** ⇒ 兄弟 key 互相代批 ⇒ 第五轮起改用**主体指纹**（UserID／AgentID／OrgID）⇒ 同指纹即同主体 ⇒ 403 ⇒ **这是预期行为** ⇒ 请让**不同主体**（不同 UserID／OrgID）裁决，或用管理令牌代批 |
| 审批裁决 403 `self_approval_denied`（**存量**审批，申请人未知） | 存量审批没有主体指纹字段 ⇒ 从 `requester` 反推：真实 UserID 可辨、**KeyID 不可辨** ⇒ 不可辨 ⇒ fail-closed 拒 ⇒ ⇒ 请**重新申请**一条审批 |
| 审批申请「凭空消失」／申请人被改成别人 | 第五轮修复前：审批 ID 由**时钟**推导 ⇒ 并发创建**碰撞** ⇒ 后写覆盖先写 ⇒ 第五轮起 ID 走**密码学随机** ⇒ 仍复现 ⇒ 检查网关版本 |
| 同一条审批被**裁决两次**（审计里有两条 `approval_approved`） | 第五轮修复前：裁决的「读-判-写」**不原子** ⇒ 并发裁决可双双过闸 ⇒ 第五轮起裁决走存储层**原子**通道 ⇒ 仍复现 ⇒ 检查网关版本 |
| 网关日志里出现上游的**邮箱／卡号**（`mcp: tools/list failed` 行） | 第六轮修复前：脱敏闸只挂在**客户端消息**与**审计 Detail** 上 ⇒ **日志面**没有过脱敏器 ⇒ 第六轮起日志也走脱敏器 ⇒ 仍复现 ⇒ 检查网关版本（**日志文件里已落盘的明文不会被回溯清洗**） |
| 上游 5xx 时客户端收到的错误消息里**含凭据原文**（含**短** token） | 第八轮修复前：错误体只过**脱敏器**（黑名单）⇒ **纯字母的短 token**（`Bearer <6 字符>`）漏过 ⇒ 第八轮起只外传**结构化元数据**（`upstream http <status>` ＋ 可选 `(code <n>)`）⇒ 仍复现 ⇒ 检查网关版本（**第八轮起错误消息里本就不该有上游原文** ⇒ 若看到原文 ⇒ 那是**未升级**的二进制） |
| 上游错误**看不出是哪一类**了 | 第八轮起上游**自由文本**不再外传 ⇒ 定位靠 `upstream http <status>`（状态码）＋ 可选的 `(code <n>)`（上游自带的 JSON-RPC 错误码）⇒ ⇒ 上游的错误详情需查**上游自己的日志**（网关侧不再留存）⇒ ⇒ 这是**刻意**的取舍（白名单优于黑名单） |
| 审计环里出现**明文 API key**（`detail` 里带 `?key=` 的完整 URL） | 第六轮修复前：账本把 key 放 **URL query** ⇒ `http.Client` 的错误**带整条 URL** ⇒ 第六轮起账本错误**只保留路径** ⇒ 仍复现 ⇒ 检查网关版本 ⇒ ★ **已落盘的明文需按密钥轮换流程处置** |
| `GET /mcp/control/tools` 或 `/catalog` 里看到上游声明的**邮箱／卡号** | 第六轮修复前：控制面两条**发现面**没有过脱敏器 ⇒ 第六轮起控制面 `/tools` 与 `/catalog` 的工具描述**过脱敏器** ⇒ 仍复现 ⇒ 检查网关版本 ⇒ ★ `MCP_GATEWAY_AUTO_REGISTER` 默认 true ⇒ 上游描述**默认**进注册面 |
| 审批裁决 403 `self_approval_denied`（**存量**审批，申请人是**纯数字** UserID） | 第六轮起**纯数字串**一律判为「KeyID ⇒ 主体不可辨」⇒ fail-closed ⇒ ⇒ 请**重新申请**一条审批（这是**刻意**的可用性代价，方向与「不可辨 ⇒ 拒」一致） |
| `PUT /mcp/control/tools/{name}` 之后高敏工具**不再需要审批** | 第七轮修复前：PUT 用**值类型**解码 ⇒ 未传的字段被**清空** ⇒ `require_approval` / `sensitivity` 丢失 ⇒ 审批闸被击穿 ⇒ 第七轮起 PUT 是**局部更新** ⇒ 仍复现 ⇒ 检查网关版本 ⇒ ★ 已被清空的工具需**重新登记**治理字段 |
| `PUT /mcp/control/adapters/{name}` 之后该适配器的工具**全部 502** | 第七轮修复前：PUT 把 `endpoint` 清空 ⇒ 调用报 `unsupported protocol scheme ""` ⇒ 第七轮起是局部更新 ⇒ 仍复现 ⇒ 检查网关版本 ⇒ ★ 已被清空的适配器需**重新 PUT 回 `endpoint`**（并核对 `auth_mode`） |
| `POST /mcp/control/adapters/{name}/archive` 后适配器从列表/`/health`/`tools/list` 消失 | 预期行为：归档写墓碑并清运行期状态（工具缓存/熔断/被动状态/探测快照历史），数据面与默认发现面退场 ⇒ 首查 `GET /mcp/control/adapters?include_archived=true` 或 `GET /mcp/control/adapters/{name}`（`"archived":true`）⇒ 恢复用 `POST /adapters/{name}/restore`；彻底删除用 `DELETE /adapters/{name}`（同时清墓碑） |
| 归档后 `POST /mcp/control/adapters` 同名返回 409 `adapter is archived` | 预期：墓碑存在时不允许同名重建（否则新记录落在墓碑下不可见）⇒ 先 `POST /adapters/{name}/restore` 或 `DELETE /adapters/{name}` 再创建 |
| 归档后创建同名**受管连接**（`POST /mcp/control/connections`）报名称冲突 | 预期：归档只写墓碑不删 legacy 键 ⇒ `managedInput.apply` 仍判同名占用 ⇒ 先 `POST /adapters/{name}/restore` 或 `DELETE /adapters/{name}` 硬删 |
| registry 同步条目出现 `outcome=skip_archived` | 预期：已归档适配器不被同步复活/改写（`GET /mcp/control/registry/status` 的 `entries` 可见）⇒ 需要由 registry 继续管理则先 `POST /adapters/{name}/restore` |
| `GET /mcp/control/keys` 里 `usage.available=false`、`calls`/`tokens` 为 null | 预期行为：按 Key 调用量/令牌计数无数据源（Store 只记 `last_used_at`），不从内存审计环估算 ⇒ 到期/最近使用治理看每条 key 的 `lifecycle`/`expires_in_seconds`/`last_used_age_seconds`/`never_used` 与 `summary` ⇒ 需要真实用量台账须先由 owner 定口径（Store 计数字段或外部账本聚合） |
| `GET /mcp/control/keys` 里某把已过期 key 仍显示 `status=active` | 预期行为：`status` 是落库状态（未改），是否过期看派生字段 `lifecycle=expired` / `active=false` / `expired=true` 与 `expires_in_seconds`（负值）⇒ 授权判定仍以 `Key.Active(now)` 为准（过期 key 不可用） |
| 归档后的适配器在 211/进程重启后**又出现**（或归档记录丢失） | 未配 `MCP_GATEWAY_STORE_FILE` ⇒ Store 走内存，重启后墓碑与注册项一并丢失 ⇒ 生产配置 `MCP_GATEWAY_STORE_FILE`（文件模式墓碑持久化在 `archived` map）⇒ 否则重启后需重新归档 |
| 控制面写入返回 **413** | 第七轮起控制面写路径有 **64 KiB** 请求体上限（超限不落库）⇒ 拆分请求或改用受管资源写入面 |
| 上游返回 4xx 时**上游被打了两遍** | 第七轮修复前：`Fatal`（不可重试）标记到不了重试决策点 ⇒ 第七轮起 4xx **不重试** ⇒ 仍复现 ⇒ 检查网关版本 |
| 适配器超时 100 ms 但客户端**约 200 ms** 才收到 502 | 第七轮修复前：超时发生在**派生 ctx** ⇒ 父 ctx 未到期 ⇒ **又被重试一次** ⇒ 第七轮起超时**不重试** ⇒ 仍复现 ⇒ 检查网关版本 |
| 上游用 SSE 回「结果 + 尾随通知」⇒ 客户端拿到 `result: null` | 第七轮修复前：SSE 取**最后一个** `data:` 事件 ⇒ 取到的是那条通知 ⇒ 结果被丢弃 ⇒ 第七轮起按 **id 匹配**取事件 ⇒ 仍复现 ⇒ 检查网关版本 |
| 上游回了一个**不属于本次调用**的载荷 | 第七轮修复前：响应侧**从不校验 id** ⇒ 第七轮起不匹配即拒（502 + `upstream response id does not match the request id`）⇒ 仍复现 ⇒ 检查上游是否复用了响应缓存 |
| 客户端发**无 `id`** 的 JSON-RPC 帧 ⇒ 网关回了响应体 | 第七轮修复前：notification 也回响应（违反 JSON-RPC 2.0 §4.1 的 MUST NOT）⇒ 第七轮起 notification 回 **200 + 空 body** ⇒ 仍复现 ⇒ 检查网关版本 |
| 调用分析的 `success_rate` 被**握手噪声**腰斩 | 第七轮修复前：`notifications/initialized` 被记成 `kind=call outcome=denied` ⇒ 第七轮起 notification 改记 `kind=protocol`（不进调用分析口径）⇒ 仍复现 ⇒ 检查网关版本 |
| `resources/read` 回 **-32602** `requires a non-empty params.uri` | 第七轮起该方法**必须**带 `params.uri`（此前缺 uri 会**降级成广播**，把无关上游的内容混进来）⇒ 请补上 uri |
| 上游收到的订单号**与客户端发的不一致**（末几位变了） | 第七轮修复前：**入参方向**用裸 `map[string]any` ⇒ 大整数落进 `float64` ⇒ 第七轮起入参也走 `json.Number` ⇒ 仍复现 ⇒ 检查网关版本 |
| `mcp_gateway_requests_by_method` 恒为 0 | 第七轮修复前：计数只认 `Mcp-Method` **头**（标准客户端把方法名放在 body 里）⇒ 第七轮起改用 body 的 `method` ⇒ 仍复现 ⇒ 检查网关版本 |
| `PUT /mcp/control/adapters/{name}` 改了 ACL／超时／限流，**回 200 但库里没变** | 第七轮修复前：patch 结构体**漏掉了**这些字段 ⇒ 请求体里的值被**静默丢弃** ⇒ 第七轮起 patch 与资源模型**配平** ⇒ 仍复现 ⇒ 检查网关版本 |
| 客户端发**无 `id`** 的 `tools/call` ⇒ 调用分析的 `success_rate` **仍被腰斩** | 第七轮修复前：notification 改记 `kind=protocol` 的判断在**派发之后** ⇒ 内层 `tools/call` 仍记 `kind=call` ⇒ 第七轮起「notification」标记进上下文 ⇒ 内层**同款**改记 `kind=protocol` ⇒ 仍复现 ⇒ 检查网关版本 |
| `GET /mcp/control/catalog` 或 `/adapters` 里看到上游声明的**邮箱／卡号** | 第九轮修复前：第六轮只脱敏了**工具描述** ⇒ **适配器**的 `description` / `instructions`（来自上游自述）**从来没**过脱敏器 ⇒ 第九轮起适配器自由文本**同款**脱敏 ⇒ 仍复现 ⇒ 检查网关版本 ⇒ ★ `MCP_GATEWAY_AUTO_REGISTER` 默认 true ⇒ 上游描述**默认**进注册面 |
| `GET /mcp/control/tools/{name}` 里看到上游声明的**邮箱／卡号**（而 `GET /mcp/control/tools` 里没有） | 第九轮修复前：第六轮只改了**列表面** ⇒ **单条面**原样回出 ⇒ 第九轮起单条面走**同一个**脱敏函数 ⇒ 仍复现 ⇒ 检查网关版本 |
| `GET /mcp/control/tools` 或 `/catalog` 的 `input_schema` 里看到上游声明的**邮箱／卡号** | 第九轮修复前：schema 的 `description` / `default` / `example` **从来没**过脱敏器 ⇒ 第九轮起 schema 走**结构感知**脱敏（只遮自由文本位 ⇒ 键名与契约逐字节保真）⇒ 仍复现 ⇒ 检查网关版本 |
| 客户端报「**schema 校验失败**」或「**入参键名对不上**」 | 第九轮**初版**把 schema 交给**值级**脱敏器 ⇒ ⇒ 属性名 / `required` / `enum` / `minimum` 被改写 ⇒ **改写契约** ⇒ 第九轮起改走**结构感知**脱敏（只遮 `description` / `title` / `default` / `example` 等自由文本位）⇒ 仍复现 ⇒ 检查网关版本 |
| 引导面（`keys/apply`）的**每 IP 限流**形同虚设（换个 `X-Forwarded-For` 就能继续申请） | 第九轮修复前：`ClientIP` **无条件**信 XFF 第一跳 ⇒ ⇒ 限流**完全可被伪造头绕过** ⇒ 第九轮起**只在直接对端属于可信代理网段时**才信转发头 ⇒ 仍复现 ⇒ 检查 `MCP_GATEWAY_TRUSTED_PROXY_CIDRS` 是否配了 nginx 来源网段 ⇒ ★ **未配置 ⇒ 不信 XFF** ⇒ 所有人的计数落到 nginx 的 IP ⇒ 「一个人输错会锁住所有人」 |
| 引导面限流**仍**可被伪造头绕过（**自带** `X-Real-IP` 就能换桶） | 第九轮**只**修了「不配置可信网段就信 XFF」⇒ ⇒ 但第十轮复审发现：**取 XFF 第一跳**同样可伪造（nginx 用 `$proxy_add_x_forwarded_for` ⇒ 第一跳是客户端自己写的）⇒ 且 **`X-Real-IP` 在 211 的 nginx 上是原样透传**（`map $http_x_real_ip`）⇒ 第十轮起改走**互证**口径：XFF 取**右端向左第一个非可信代理跳**，且 `X-Real-IP` 必须**与之一致**才采信 ⇒ 仍复现 ⇒ 检查网关版本 |
| `POST`/`PUT /mcp/control/adapters`（或 `/tools`）的**响应体**里看到上游声明的**邮箱／卡号**（而 `GET` 同一对象时没有） | 第十轮修复前：**写响应面**没过脱敏器 ⇒ ⇒ 且 `PUT` 是**局部更新** ⇒ 不带 `description` 时响应里是**注册面存的既有原文** ⇒ 第十轮起写响应面与读响应面**同口径** ⇒ 仍复现 ⇒ 检查网关版本 |
| `GET /mcp/control/adapters` 的 `display_name` / `use_cases` / `tags` / `work` 里看到上游声明的**邮箱／卡号**（而 `description` 已经是 `[REDACTED_EMAIL]`） | 第十轮修复前：第九轮只遮了适配器的 `description` / `instructions` 两个**标量** ⇒ ⇒ 同样来自上游自述的 `display_name` / `use_cases` / `tags` / `work` **从没**过脱敏器 ⇒ 第十轮起六个自由文本字段**一起**遮 ⇒ 仍复现 ⇒ 检查网关版本 |
| `GET /mcp/control/tools` 的 `input_schema` 里，`default` / `example` 是**对象或数组**时仍能看到上游声明的**邮箱／卡号** | 第十轮修复前：第九轮的结构感知脱敏只处理了**标量**自由文本位 ⇒ ⇒ 容器内部漏过 ⇒ 第十轮起容器帧继承「在自由文本位之内」的标记 ⇒ **容器内部的字符串值**该遮、**键名**仍原样 ⇒ 仍复现 ⇒ 检查网关版本 |
| 429 | 令牌桶按 key×类别限流；调 `MCP_GATEWAY_*_RATE_LIMIT` 或等窗口重置 |
| 客户端拿到 JSON-RPC 错误 `-32603`（HTTP 500），或旧版本收到「200 + 空响应体」 | 出参**不可编码**（最常见：脱敏把**裸 JSON 数字**替换成无引号占位符 ⇒ JSON 非法）⇒ 首查 `mcp_gateway_rpc_encode_errors_total` 与日志 `mcp: json-rpc response encode failed` 的 `err=` ⇒ 修正**产出侧**（脱敏结果必须是合法 JSON） |

## 5. 指标与告警口径（既有规则按旧名平移）

`/metrics` 同时暴露**两套**族名 ⇒ 既有告警规则**不用改**：

| 族 | 说明 |
|---|---|
| `mcp_gateway_*` | 网关原生族（共 21 个：请求数、限流数、上游错误数、健康检查失败数、运行时长、上游健康、按能力域请求数、按方法请求数、鉴权拒绝数、敏感审批数、脱敏数、★**响应编码失败数**、凭据校验数、绑定校验数、能力位放行校验数、工具调用数、工具调用时延、熔断打开数、注册表联邦同步次数、注册表联邦同步错误数、注册表快照条目数） |
| `tool_allow_*` | **既有旧名**：判定次数 / 拒绝 / ★**空允许表（执法跳过）** / 查询失败（fail-open）/ 不在账本 / 远端路由缺失 / 404 形状不认得 |
| `bindings_*` | **既有旧名**：检查 / 拒绝 / 凭证失效 / 查询失败 / 不在账本 |
| `keys_*` | **既有旧名**：apply / 幂等重放 / 限流 / claim / status |

★ 运维判断「收口到底生不生效」看这两个数：

| 指标 | 读数含义 |
|---|---|
| `tool_allow_not_enforced_total` 持续增长 | 很多 key **没有非空允许表** ⇒ 允许表闸根本没在收口（既有同名指标，语义一致） |
| `tool_allow_lookup_errors_total` 持续增长 | 允许表**查询失败** ⇒ 走的是 fail-open 放行 ⇒ 看着没报错，实际没收口 |
| `mcp_gateway_rpc_encode_errors_total` 持续增长 | 出参**不可编码** ⇒ 网关已改写「500 + JSON-RPC `-32603`」（★ 不再吐「200 + 空体」★）⇒ 首查日志 `mcp: json-rpc response encode failed` 的 `err=`，多因脱敏产出非法 JSON ⇒ 修产出侧 |

★ 逐族登记（含 3 项「不适用」的理由）见 `03-legacy-merge-map.md` §6.6；
  守护用例见 `mcp/legacy_contract_test.go` 与 harness 的 S24。

★ 给**业务 key**用的统计出口是 `GET /mcp/control/stats`（需 `mcp.analyze`），
  返回 MCP 网关自己的指标族快照（JSON）；全局 `/metrics` 仍是 Prometheus 抓取面
  （运维网络域，不在 key 的 scope 体系内）。

## 8. registry 联邦（memora）（2026-11-27 W2/W3，ADR 2026-11-27-mcp-gateway-memora-federation.md）

网关周期拉取 memora registry（`GET /api/v2/mcp/servers` 租户级口径）映射为适配器：
**registry = 目录真源，网关 Store = 运行时+治理真源**。同步失败退避（30s→300s）沿用快照，
目录联邦故障不影响数据面。`Manual=true` 的适配器只同步骨架字段（Endpoint/Enabled），
治理字段（限流/敏感度/审批）不被覆盖；registry 侧删除/停用 ⇒ 网关侧软删保位。

### 8.1 装配矩阵（env 七键，默认全关 fail-closed）

| 键 | 默认 | 说明 |
|---|---|---|
| `MCP_GATEWAY_REGISTRY_SYNC_ENABLED` | false | 联邦总开关；不配=行为与引入前完全一致 |
| `MCP_GATEWAY_REGISTRY_URL` | 空 | memora 基址（如 `http://memora-server:8080`） |
| `MCP_GATEWAY_REGISTRY_TOKEN` | 空 | 调 registry API 的 service JWT |
| `MCP_GATEWAY_REGISTRY_INTERVAL_SECONDS` | 60 | 轮询间隔 |
| `MCP_GATEWAY_REGISTRY_JWT_SECRET` | 空 | 出站 service JWT 签名密钥（= memora `JWT_SECRET` 同值，ADR R1） |
| `MCP_GATEWAY_REGISTRY_JWT_ISSUER` | **memora** | 出站 iss。★必须= memora `MEMORA_V2_JWT_ISSUER`（见 8.3） |
| `MCP_GATEWAY_REGISTRY_JWT_AUDIENCE` | 空（必填） | 出站 aud= memora `MEMORA_V2_JWT_AUDIENCE`（生产 `memora-api`）；配了 SECRET 不配 AUDIENCE 启动报错 |

★ 开了 SYNC_ENABLED 但 URL/TOKEN 为空 ⇒ 启动报错（fail-closed）。

### 8.2 出站凭据（auth_mode=llm_gateway）

registry 条目 `auth_mode=llm_gateway` ⇒ 网关对上游动态签 5min service JWT
（claims: iss/aud/sub=llm-gateway-mcp/tenant_id=调用方租户/scope=只读 7 域逐字锁定），
并透传 `X-MCP-Gateway-Key-ID` / `X-MCP-On-Behalf-Of` / `X-MCP-Call-ID`（对账键，
网关审计 `request_id` 字段同源）。`memory.write` 默认不可达：只有 key 显式携带
`mcp.write`（admin 不隐含）+ 工具/适配器非 high + 非审批工具才扩入。

### 8.3 ★ 双 verifier 实证（W3 E2E 定谳，2026-11-27）

memora 两个面的入站校验**不同**：

| memora 面 | verifier | iss 匹配 |
|---|---|---|
| `/api/v2/*`（含 registry API） | `MultiIssuerV2Auth`：primary 失败后回退 `IDENTITY_SHARED_SECRET` + issuer allowlist | allowlist 里的 iss 都能过 |
| MCP 面（`:9002/mcp`） | 只用 primary `ServiceJWTVerifier` | iss **精确匹配** `MEMORA_V2_JWT_ISSUER` |

⇒ 网关出站 iss **必须**配 `memora`（生产值）。用「allowlist 里随便挑一个 iss」
的 token 打 registry API 能过、打 MCP 面 401——E2E 对照实证，这也是网关默认 iss
从 `llm-gateway-mcp` 改 `memora` 的依据。

### 8.4 go-sdk 上游协议形状（W3 E2E 实证）

网关出站请求必须携带（`injectProtocolMeta` 统一处理）：
- JSON-RPC `id`（无 id 按 notification 被拒：`missing id`）；
- `params._meta["io.modelcontextprotocol/protocolVersion"]`；
- `params._meta["io.modelcontextprotocol/clientCapabilities"]`（空对象即合法）。
- endpoint 兼容两种注册形态：末段已是 `mcp` 原样用；基址仍补 `/mcp`。

### 8.5 指标与看板

| 族 | 说明 |
|---|---|
| `mcp_gateway_registry_sync_total{outcome}` | 逐条处置：ok / disabled / skip_stdio / skip_auth_ref |
| `mcp_gateway_registry_sync_errors_total` | 整轮失败（fetch/落 Store） |
| `mcp_gateway_registry_snapshot_entries` | 最近成功快照条数（gauge） |

看板 `/mcp/admin` 「registry 联邦（memora）」区：快照数/上次同步/最近错误 +
逐条目（处置+跳过原因/凭据解析态/映射适配器）。控制面只读两端点：
`GET /mcp/control/registry/status`、`GET /mcp/control/registry/servers`（需 `mcp.analyze`）。

### 8.6 跳过规则

| registry 条目 | 网关侧处置 |
|---|---|
| `transport=stdio` | 跳过（网关不代理 stdio），看板标原因 |
| `auth_mode=api_key_ref` | 跳过并登记缺口（ADR R3：ref 解析属部署面），看板标 `credential=unresolved` |
| `enabled=false` | 软删保位（Adapter disabled，审计/bindings 不断） |

## MCP 上游查询与旧 Adapter 映射

原有 Adapter 继续通过原接口注册与存储。以下映射适用于旧记录。持有 `mcp.register` 的调用方可通过 GET 读取以下列表，在路径后追加 `/{id}` 可读取单条记录。列表响应包含与路径末段同名的数组及 `count`。请直接使用返回的 ID，名称或归属变化可能改变 ID。

| 路径 | 映射规则 |
|---|---|
| `/mcp/control/providers` | 按所属租户与 `provider_name` 分组，缺省使用 Adapter 名称。连接数只统计调用者可见的记录。 |
| `/mcp/control/connections` | 每个 Adapter 对应一条连接，通过 `provider_id` 关联供应商。额外具有 `mcp.topology` 时才返回 HTTP(S) 地址的协议、主机和端口。 |
| `/mcp/control/credentials` | bearer、apikey、llm_gateway 各按连接生成一条出站认证元数据，通过 `connection_id` 关联连接。匿名连接无凭据记录。 |

凭据记录仅说明认证方式，不保证密钥已配置或可用。三个视图均不返回密钥、请求头或 URL 路径与参数。无权查看的记录不参与列表统计，按 ID 查询返回 404。旧客户端更新 Adapter 时省略或传空 `provider_name` 会保留已有分组。

### 独立管理供应商、连接和凭据

新建的资源带有 `managed: true`，与旧 Adapter 的派生记录共用查询接口。旧记录仍通过 `/mcp/control/adapters` 修改，旧 ID 无法用于新资源的绑定或写操作。受管连接在调用时按名称解析为 Adapter，同租户及共享 Adapter 不得与其重名。注册中心遇到同名受管连接会跳过并记录 `skip_managed`。

三个集合均支持 POST 创建（201），在路径后追加 `/{id}` 可 PUT 局部更新（200）或 DELETE 删除（204）。GET 需要 `mcp.register`，写入需要租户范围的 `mcp.manage`。带有后端、工具或绑定限制的业务密钥不能写入。管理令牌可通过 `X-Tenant-Id` 选择租户。写权限允许选择凭据的投递地址，只应授予可信管理员。生产连接请使用 HTTPS。

| 集合 | 创建字段 | 更新行为 |
|---|---|---|
| `providers` | `name` | 可改 `description` |
| `credentials` | `name`、`auth_mode`，静态模式还需 `auth_secret` | 通过 `auth_secret` 传入新令牌即可轮换，切换到另一静态模式需同时传新令牌 |
| `connections` | `name`、`provider_id`、`endpoint`，可选 `credential_id`、`enabled`（默认关闭） | 可更换供应商、地址、凭据和启用状态。传 `{"credential_id":""}` 解绑 |

三类资源均可设置 `description`。名称创建后固定，同租户同类型名称重复返回 409。连接名不能含 `__` 或以 `_` 结尾。地址只接受 HTTP(S)，不得包含用户信息、查询参数和片段。受管请求不跟随重定向。跨租户或不存在的引用返回 404，删除仍有连接引用的供应商或凭据返回 409。

例如，先 POST `providers` 并传入 `{"name":"search"}`，再 POST `credentials` 创建 bearer 或 apikey 凭据。将两次返回的 ID 填入下面的请求体，POST 到 `/mcp/control/connections`。

```json
{"name":"search-east","provider_id":"<供应商ID>","credential_id":"<凭据ID>","endpoint":"https://east.example.org/mcp","enabled":true}
```

再用另一名称和地址创建第二条连接，复用同一凭据 ID。凭据的 `connection_ids` 仅列出当前调用者可见的绑定。轮换后各连接从下一次解析起使用新令牌，在途请求可能仍持有旧值。动态模式 `llm_gateway` 由现有签发器生成服务 JWT，禁止传入静态令牌。

### 文件存储与回退

内存模式重启后不保留资源。启用 `MCP_GATEWAY_STORE_FILE` 后，保存静态凭据需要通过安全配置提供 `MCP_GATEWAY_CREDENTIAL_KEY`（32 字节随机值的标准 Base64 编码）。文件中使用 AES-GCM 保存加密后的令牌。缺少密钥会拒绝静态凭据写入，已有密文无法解密时文件存储拒绝打开。妥善分开备份文件和密钥，勿直接更换加密密钥。该密钥与通过 PUT 轮换的上游令牌用途不同。

升级前备份原文件。回退时停止写入，保留新文件及配套密钥，并让旧版本使用升级前的备份。旧版本重新保存文件时会丢弃新增字段。
