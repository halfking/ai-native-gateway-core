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

### 2.1.2 多维使用与安全分析

`GET /mcp/control/analysis` 需要 `mcp.analyze`。返回内容按租户、MCP 服务/适配器、工具、用户、组织/部门、应用、工作负载、客户端画像、工作类型、能力域和敏感度聚合，并包含调用成功率、拒绝/错误数、P50/P95 延迟和达到最小样本门槛后的风险提示。

业务 key 的分析始终固定在该 key 的租户，`tenant` 查询参数不能跨租户。管理令牌可用 `X-Tenant-Id` 或 `tenant` 选择租户，省略时查看当前进程保留的全部租户事件。可选过滤参数包括 `user_id`、`org_id`、`department`、`key_id`、`adapter`、`tool`、`application_code`、`client_profile`、`workload_id`、`team`、`capability`、`work`、`sensitivity`、`outcome`、`since` 和 `until`。当前凭证模型把 `department` 归入 `org_id` 维度，时间参数使用 RFC3339。

分析明确标注 `source`、`retained_events` 和 `matched_events`。默认审计只有最近 200 条内存环，重启后不会保留历史数据。配置 `MCP_GATEWAY_AUDIT_FILE` 时会同时标注 JSONL 落盘，但分析接口仍以当前进程环为聚合边界，长期历史应由外部日志或 SIEM 查询。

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
| 上游 502/503 | 看 `/mcp/control/health` 的适配器状态与熔断态（该面需 `mcp.topology`）；熔断打开时返回 503 |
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
| 转发面读取的资源**内容属于别的上游**（且客户端**只拉过** `prompts/list`） | 第四轮修复前：提示词 **`name`** 会进资源归属表 ⇒ 一个叫 `<adapter>__<uri>` 的提示词名能占住该资源的归属 ⇒ 第四轮起归属表**只**记 `resources/list` 的 URI ⇒ 若仍复现 ⇒ 查是否有**自定义上游**在 `prompts/list` 里声明了形似资源 URI 的 `name` |
| 转发面 `resources/read` **回空**（但上游**确实回了内容**） | 第四轮修复前：广播回退的过滤按**逐字相等**判 ⇒ 上游回显**加了规范化前缀**的同一资源（如请求 `mem://doc`、上游回 `memora__mem://doc`）⇒ 正确内容被当「无关条目」丢掉 ⇒ 第四轮起判据放宽为「**剥掉适配器规范化前缀后相等**」⇒ 仍复现 ⇒ 确认上游回的是**别的**资源（那就是**预期过滤**） |
| 转发面 `resources/read` **恒 403** `forward_target_forbidden`（但该上游**已下线**） | 第四轮修复前：归属表里的**陈旧条目**仍指向已下线的适配器 ⇒ 可见性判定判「不可见」⇒ 永久 403 ⇒ 第四轮起查表会**校验适配器是否还在** ⇒ 已下线 ⇒ 改回退广播 ⇒ 仍复现 ⇒ 检查适配器名是否有**大小写/改名**（同名复用时旧归属仍生效） |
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
