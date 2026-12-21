---
lang: zh
template: doc
title: 网关并行高压压测审批方案
subtitle: 先隔离、再校准、后执行
commit: 5d4a9b798f
source: llm-gateway-go-codex
---

本方案已经按现场拓扑修正。固定拓扑为 192.168.31.32 请求客户端、192.168.31.30 mock 供应商端、192.168.31.211 独立 Docker 网关与测试数据服务。当前只执行 L0 隔离检查和测试准备，不启动压力流量，不调用真实供应商，不把请求送入 211 现有网关栈。压力流量只允许进入 211 上独立的 Docker 测试栈。

## A 结论与审批门

:::callout ok 当前状态

**禁止现在运行。** 现有 `scripts/run-gateway-loadtest.sh:105-110` 的 `run` 和 `run-all` 仍是 TODO。未来执行必须使用本方案定义的 campaign runner，并把所有结果写入独立 campaign 目录。

当前 L0 machine gate 为 `PASS`。211 侧 legacy 出口和 32 侧 client PF anchor 均已收紧。当前只完成检查和测试准备，不启动独立服务或压力流量。

:::

本次活动的通过条件是四条同时成立。

| 门 | 通过条件 | 状态 |
|---|---|---|
| 生产隔离 | 211 现有栈只读观测和脱敏抽样，压力流量只进独立测试栈 | ok L0 网络出口已闭合 |
| 环境隔离 | 211 独立 gateway、PostgreSQL `_test` 数据库、独立 Redis 和网络 | warn 结构已核验，等待环境层审批 |
| 业务证据 | 路由、会话、请求日志、mock 回执、账本和钱包能按 `request_id` 对齐 | warn 待执行 |
| 账务正确 | 预检、完成侧扣减、幂等、重试队列和三层回落分支均有证据 | warn 待执行 |

审批人需要确认环境主机、执行窗口、最大并发、样本使用范围和数据保留期限。没有这些确认，活动停在 L0。

## B 资源拓扑与数据流

```flow TB
(开始) -> [当前主机]: 编排、样本脱敏、报告汇总
[当前主机] -> [192.168.31.32]: 下发客户端配置与收集证据
[192.168.31.32] -> [211 独立网关:18881]: 合成客户端请求
[211 独立网关:18881] -> [192.168.31.30 mock:19080-19091]: 路由后的合成请求
[211 独立网关:18881] -> [(211 test PostgreSQL)]: 请求、会话、账务
[211 独立网关:18881] -> [(211 test Redis)]: 会话与缓存
[211 现有网关栈] --> [当前主机]: 只读脱敏会话样本
[192.168.31.30 mock] --> [211 独立网关:18881]: 合成响应与 receipt
[211 独立网关:18881] --> [当前主机]: 脱敏指标与证据
```

`cmd/gateway/main.go:7860-7865` 注册生产 v1 入口。启用 V2 时，`cmd/gateway/main.go:8173-8179` 注册包装后的入口。两种形态都必须在隔离环境各跑一次校准。

`cmd/gateway/main_http_server.go:32-71` 将 HTTP/2 并发流上限设为 250。压测并发上限先留在 200，避免把协议连接上限误读成业务容量。

### 入口与协议覆盖

| 入口 | 上游形态 | L1 校准 | L2–L6 压力 | 证据重点 |
|---|---|---:|---:|---|
| `/v1/chat/completions` 非流式 | mock-v3 Chat Completions | 需要 | 需要 | JSON、计费、路由 |
| `/v1/chat/completions` SSE | mock-v3 Chat Completions | 需要 | 需要 | 首帧、尾帧、断流、重试 |
| `/v1/messages` | 网关 Anthropic→Chat 适配 | 需要 | 按比例 | 协议转换、会话、计费 |
| `/v1/responses` | 网关 Responses→Chat 适配 | 需要 | 按比例 | 响应桥、流式、计费 |

`server-v3.py` 原生只注册 `/v1/chat/completions` 和 `/v1/models`。Messages 与 Responses 的覆盖验证网关适配层，不能写成 mock 原生协议容量结论。音频、嵌入、图片和视频端点不纳入本轮容量结论。

### 资源角色

| 资源 | 角色 | 允许动作 | 禁止动作 |
|---|---|---|---|
| 当前主机 | 控制面与报告面 | 生成配置、接收脱敏结果、汇总证据 | 运行压力客户端、连接生产写库、保存原始密钥 |
| 192.168.31.32 | 请求客户端 | 运行合成 runner，访问 211 独立端口 18881 | 访问 211 现有 443/8781/8783/8784 发模型请求 |
| 192.168.31.30 | mock 供应商端 | 运行专用 Python mock-v3 进程，监听 19080–19091 | 使用现有 8086/8090/8899 服务作为供应商，调用真实 provider |
| 211 独立测试栈 | 隔离网关与数据面 | 独立 gateway、PG `_test`、Redis、Docker network | 连接 211 现有 PG、Redis、gateway 容器 |
| 211 现有栈 | 只读样本源 | 抽取、脱敏、人工复核会话模板 | 接收压力流量、部署、写库、改凭据 |

L0 现场只读核查显示，192.168.31.32 是 16 核、128 GiB 的 macOS 客户端主机，192.168.31.30 是 10 核、64 GiB 的 macOS mock 主机。192.168.31.30 的 Docker CLI 对当前 SSH 用户不可用，因此 mock 采用 host Python 进程。211 是 32 核 Linux Docker 主机。三台主机均可 ping 和 SSH。

211 的生产禁止端口集合为 443、8781、8783 和 8784。活跃/关闭状态以同一时刻在 211 本机 `ss` 读取的结果为准，不能把蓝绿槽位轮换写成固定状态。当前快照记录 443、8783、8784 活跃，8781 关闭。18881、18883、15434、16384 和 19080–19091 当前空闲。

最新复核确认 32→211:443/8781/8783/8784、211→30:8086/8090/8899 和 32→30:8086/8090/8899 均被 campaign 规则阻断。15:01 UTC 的新鲜探针曾发现 211 campaign 链因远端状态变化消失。按已授权的可回滚脚本立即重建后，15:03:33 UTC 复核确认上述路径全部被阻断，当前证据以该时点为准。完整证据见 `docs/测试/04-gateway-parallel-high-pressure-20261221/05-reports/l0-inventory.json`、`l0-gate.json`、`l0-firewall-state.txt` 和 `l0-firewall-allowlist.txt`。

## C 隔离与安全前置

### C1 数据库与 Redis

- 独立测试栈固定在 211 上创建，不能复用现有 `acc-pg17`、`salesdecorate-redis`、`llm-gateway-211-a` 或 `llm-gateway-211-s`。
- 创建专用数据库名 `llm_gateway_loadtest_20261221_test`，数据库名必须以 `_test` 结尾。
- 使用只包含 campaign 表权限的数据库角色。
- 使用 `TEST_DATABASE_URL` 形态的专用 DSN，不复用 `LLM_GATEWAY_DATABASE_URL`。
- `maas/deduct_three_tier_test.go:31-61` 已将非 `_test` 数据库定义为致命错误。runner 复制这个检查，并在启动时打印数据库名的哈希，不打印 DSN。
- PostgreSQL 使用独立实例，或使用独立数据库、schema、角色和连接池上限。
- Redis 使用独立实例或经核验的独立 DB。连接前记录 `PING`、DB 号和 key 前缀，连接后检查前缀外的 key 数不变。
- gateway 的所有测试数据使用 campaign ID，模型字段额外强制使用 `__gwload_20261221__` 前缀。清理按 campaign ID 执行。
- 退出前先停止客户端，再等待异步扣减与 retry queue 清空，最后才清理测试数据。

### C2 网络与凭据

- 211 独立 gateway 只允许访问独立 test PG、独立 test Redis、报告收集端点和 `gw-loadtest-egress-proxy`；只有 egress proxy 可以转发到 192.168.31.30:19080–19091，gateway 禁止直连 192.168.31.30。
- 192.168.31.32 只允许访问 211:18881。客户端不得访问 211:443、8781、8783、8784 发送模型请求。
- 通过防火墙或 Docker network deny 规则阻断 211、云厂商 API 和未登记外网地址。
- 211 上只应用 campaign 自有、可回滚的 `GWLOAD_L0_20261221` 拒绝链，阻断 32 到现有 211 模型端口以及 211 到 30:8086/8090/8899。32 侧加载了自有 `com.apple/gwload-l0-20261221` PF anchor，阻断 32 到 30:8086/8090/8899。30 的 macOS PF 没有修改，211 的其他 firewall、路由和 Docker 链没有修改。应用前后规则与回滚入口见 `03-env-deploy/firewall-allowlist.sh`、`05-reports/l0-firewall-allowlist.txt` 和 `05-reports/l0-firewall-state.txt`。
- API key 只从 runner 环境变量读取。不得进入 argv、文件名、日志、JSON 结果或页面。
- 任何日志只保留 request ID、session hash、tenant 的测试代号、模型代号和状态分类。
- 发现真实域名、真实 bearer token、真实租户名或真实 prompt 时，立即停止并隔离证据文件。

### C3 211 只读抽样

抽样工具的入口是 `cmd/sessionmeta-bench/main.go:109-169`。抽样连接必须由只读角色提供，并在连接层设置 `default_transaction_read_only=on`。工具自身只检查该值，不能替代数据库权限。

抽样前记录连接目标、时间范围、目标数量和 seed。抽样后只保留会话模板和不可逆 hash。不得保留 tenant ID、session ID、owner user 或 API key。

`cmd/sessionmeta-bench/sampler.go:81-167` 按时间、turn 数和目标数抽样。`cmd/sessionmeta-bench/sampler.go:169-241` 最多取 20 个 turn，并输出不可逆 session hash。`cmd/sessionmeta-bench/sampler.go:311-329` 脱敏邮箱、电话、IP、bearer token、连接串、文件路径和 URL query。

脱敏后还要做第二道检查。使用 allowlist 保留语言、长度、代码块和 turn 结构，默认替换所有业务专名、路径、域名、数字 ID 和自然语言中的唯一实体。

抽样工具的 `ExcludeActors` 当前没有参与 SQL 条件，不能依赖它排除内部会话。执行方必须在导出前按 `request_logs` 的 `origin_actor`、`is_auto_request` 或等价字段做只读过滤，并在导出后人工复核。工具使用 `ORDER BY RANDOM()`，seed 只进入会话 hash，不能复现同一批样本。报告必须冻结返回的 session hash 清单和导出文件校验值，不得声称“同 seed 可重抽同样本”。

## D 会话样本与客户端模型

### D1 三档会话

| 档位 | turn 数 | 内容预算 | 目标 |
|---|---:|---:|---|
| short | 1–3 | 约 0.5K token | 快速请求、认证、基础路由 |
| medium | 4–10 | 约 0.5K–4K token | 粘性、模型切换、重试 |
| long | 11–20 | 约 4K–16K token | 长上下文、流式、内存和超时 |

turn 数以脱敏结果为准。token 预算用隔离 runner 的 tokenizer 重新计算，不能用字符数直接代替。

### D2 内容形状

每个档位至少覆盖六种形状。

| 形状 | 保留的结构 | 处理方式 |
|---|---|---|
| plain | 单段自然语言 | 用生成的实体替换专名 |
| mixed-language | 中英文混合 | 保留语言比例，替换实体 |
| code | fenced code 或缩进代码 | 只保留语法结构和占位符 |
| json-tool | JSON 参数与工具调用 | 只保留字段形状，值全部合成 |
| long-context | 多轮历史和大段文本 | 使用合成重复块控制 token |
| streaming | 同一内容的 SSE 变体 | 对比首帧、尾帧和断流恢复 |

### D3 身份矩阵

- 3 个测试租户，每个租户 2 个组织。
- 每个组织 5 个测试用户。
- 每个用户 2 个 API key，分别绑定不同客户端 fingerprint。
- 每个 key 只映射到一个 tenant、org、user 组合。
- 所有身份、钱包和 key 使用 campaign 前缀。
- 原始 key 只在进程环境中短暂存在，runner 结束即销毁。

每个请求带独立 client request ID、session ID、client fingerprint、model ID 和 endpoint。runner 将 client request ID 写入 `X-Gw-Client-Request-Id`，网关生成的 `X-Request-Id` 作为服务端主键。每个客户端的多轮请求串行执行，不能把 rounds 误算成额外并发。`scripts/loadtest-gateway-pressure.py:121-133` 已固定这一语义。

### D4 会话轮次矩阵

| 会话 | 轮次序列 | 内容变化 | 验证点 |
|---|---|---|---|
| short | mini → standard → tool | plain → mixed-language → json-tool | 认证、基础路由、短会话归属 |
| medium | standard → pro → standard → tool → ultra → standard | plain → code → long-context → json-tool → streaming → mixed-language | 粘性、模型切换、重试 |
| long | 六模型循环 11–20 轮 | 每轮轮换六种内容形状，至少 2 轮 SSE | 长上下文、内存、流式、超时 |

同一会话的所有轮次复用 `X-Gw-Session-Id` 和会话语义，轮次内部保持串行。runner 必须记录期望模型、实际模型、turn number 和内容形状。模型切换是否保留供应商粘性由隔离环境配置决定，报告必须把“按配置命中”与“未按配置命中”分开统计。

## E Mock 上游配置

使用 `scripts/mocks/llm-mock-upstream/server-v3.py`。该 mock 支持并发限制、token quota、RPM、延迟分布、状态切换和管理端点，代码证据在 `scripts/mocks/llm-mock-upstream/server-v3.py:36-85` 和 `scripts/mocks/llm-mock-upstream/server-v3.py:782-800`。由于 192.168.31.30 的 Docker CLI 当前不可用，L0 准备采用 12 个 host Python 进程，端口固定为 19080–19091。每个进程使用独立状态文件和合成 token，不能复用 192.168.31.30 上现有的 8086、8090 或其他服务。

### E1 mock 池

隔离环境启动 12 个 mock 实例。需要更高并发时扩展到 20 个实例，不能直接把 211 的真实 provider 加入池。

| 组 | profile | 主要用途 |
|---|---|---|
| healthy | fixed / uniform | 基线、负载均衡 |
| slow | 2–8s 或 5–30s | 慢上游和排队 |
| rate | RPM 限制，返回 429 | 限流归因 |
| quota | 周期或永久 quota exhausted | 配额回落 |
| flaky | 500、断流、随机错误 | failover 和恢复 |
| constrained | 并发 reject 或 queue | 入口和上游容量边界 |

每个 mock 返回固定的 mock token 和 request receipt。每个场景开始前通过 `/admin/reset`，结束后通过 `/admin/metrics`、`/admin/profile`、`/admin/concurrency` 和 `/admin/quota` 取证。

### E2 模型集合

所有测试模型必须使用固定特殊前缀 `__gwload_20261221__`。runner 在发送前拒绝不带该前缀的模型名，网关测试 fixture 只注册该前缀下的模型。任何命中 211 现有栈或正常模型目录的请求都属于立即停止条件。

模型 ID 使用隔离注册表和 mock `/v1/models` 返回的合成名称。

- `__gwload_20261221__mini-alpha`
- `__gwload_20261221__standard-beta`
- `__gwload_20261221__pro-gamma`
- `__gwload_20261221__ultra-alpha`
- `__gwload_20261221__vision-beta`
- `__gwload_20261221__tool-gamma`

这些名称只代表 workload 形状。它们不代表真实供应商能力、价格或容量。

## F 负载矩阵与执行阶段

### F1 并发档位

| 档位 | 客户端数 | 每客户端行为 | 用途 |
|---|---:|---|---|
| L | 20 | 串行多轮 | 校准和业务冒烟 |
| M | 60 | 串行多轮 | 稳态基线 |
| H | 150 | 串行多轮 | 高压主场 |
| S | 200 | 串行多轮 | 饱和边界，低于 250 stream |

请求总量按 `clients × rounds` 统计。真实并发以活动中的 client loop 计数。

### F2 阶段时间表

```timeline v
L0 | 预检 | 资源清单、网络阻断、数据库后缀、Redis 隔离、密钥扫描
L1 | 业务校准 | 20 clients，10 分钟，六模型、三种会话档位
L2 | 并发校准 | 20/60/150/200 clients，各 10 分钟，健康 mock
L3 | 稳态基线 | 60 clients，30 分钟，短中长混合
L4 | 高压主场 | 150 clients，2 小时，六模型和六种内容形状
L5 | 故障矩阵 | 150 clients，六类 mock 故障，每类 20 分钟并带恢复窗
L6 | 长时 soak | 60 clients，6 小时，按固定周期轮换模型和故障
L7 | 收敛与对账 | 停止注入，等待 60 秒，完成请求、会话、账务三层对账
```

每个阶段都保存 start/end mock profile、gateway build、配置哈希、runner seed、统计摘要和原始 JSONL 的加密归档。未通过 L0 时不得进入 L1。

### F3 场景顺序

1. healthy 基线，确认所有模型可达。
2. 单 provider 500，确认 failover 和错误归因。
3. 单 provider slow，确认等待和动态路由。
4. rate 429，确认限流分类和恢复时间。
5. quota exhausted，确认配额回落和恢复。
6. all-bad，确认客户端收到预期 503，不能伪装成成功。
7. broken stream，确认首帧前失败可重试，首帧后断流有明确结果。
8. recovery，恢复一个 provider，确认它重新进入候选。
9. 重新跑 healthy，确认状态不会残留在故障态。

历史 `tests/stress/scripts/scenarios.json:1-220` 只作为场景语义参考。它的数量和阈值不能直接当作本次容量结论。

## G Runner 与结果契约

### G1 runner 必须具备

- 只从环境变量读取 key 和 DSN。
- 为每个请求生成 request ID 和 session ID。
- 记录 endpoint、tenant 代号、org 代号、user 代号、model、turn、content shape、status、latency、retry 次数和响应 request ID。
- 记录 `X-Gw-Credential-Id` 等可公开的测试路由标签。没有标签时标记 `unknown`，不能从响应正文猜测真实身份。
- 每个 request 只写一条 JSONL 记录，重试作为嵌套 attempts 数组。
- 结果中不写 prompt、response body、Authorization、DSN、真实用户名或真实 host。
- 输出 per-model、per-endpoint、per-shape、per-tenant、per-scenario 摘要。
- 失败时返回非零退出码，并保留停止原因。

`scripts/loadtest-gateway-pressure.py:170-202` 的 JSON 摘要和退出码可以复用。`scripts/run-gateway-loadtest.sh:105-110` 的 TODO 分支不能复用。

### G2 结果目录

本轮 campaign 目录已经落地为 `docs/测试/04-gateway-parallel-high-pressure-20261221/`。后续执行只能从该目录读取配置，并把结果实时写回该目录。

```text
docs/测试/NN-gateway-parallel-high-pressure/
├── INDEX.md
├── 01-test-cases/
├── 02-test-data/seeds/
├── 02-test-data/fixtures/
├── 03-env-deploy/
├── 04-prompts/
├── 05-reports/
├── 06-defects/
├── runner/
└── evidence/
```

`INDEX.md` 记录每轮 build、配置哈希、时间窗、阶段、退出原因和证据索引。执行前运行 `bash scripts/verify.sh test-campaign docs/测试/NN-gateway-parallel-high-pressure/`。

## H 观测与证据

### H1 网关与 mock

- gateway `/metrics` 使用 admin token。该端点在 `cmd/gateway/main.go:7241-7253` 注册，并不允许匿名抓取。
- 每 15 秒采集 request count、成功率、延迟分位、429/5xx、重试、入口拒绝、活动连接、goroutine、GC、RSS、FD 和 queue depth。
- mock 每 15 秒采集 requests、success/error、concurrency peak、quota rejection、RPM rejection、profile 和历史状态。
- 日志只保留 request ID、session hash、scenario ID、status 分类和 provider 测试代号。

### H2 PostgreSQL 与 Redis

每个阶段前后保存只读快照。

- `pg_stat_activity`、事务等待、锁等待、连接池占用。
- request log 写入延迟和未落盘数量。
- session turn 数、session owner 关联、session close 状态。
- `credit_ledger_hot` 与 `credit_ledger` 的记录数和最大时间。
- `billing_retry_queue` 的 pending、retrying、failed 数量。
- Redis DB 号、campaign key 数量、expired key 数量和 memory usage。

## I 账务与会话对账

### I1 请求级主键

以 runner 生成的 client request ID 建立入口关联，再以网关返回的 request ID 建立服务端主键，按以下顺序对齐。

1. runner 的 `X-Gw-Client-Request-Id` 与网关 `client_request_id`。
2. 网关 `X-Request-Id`、request log 的 tenant、model、status 和 token 用量。
3. mock receipt 的 upstream request ID，经网关 `provider_response_id` 或 attempt 记录回连。
4. session turn 的网关 request ID、session hash、turn number 和 owner。
5. wallet precheck 记录的网关 request ID、scope、decision 和 estimated cost。
6. `credit_ledger_hot` 与 `credit_ledger` 的 consume 行。
7. wallet 当前余额和 retry queue 状态。

`domains/streaming/handler.go:11232-11290` 说明完成侧扣减是异步路径，并在失败时进入 retry queue。对账必须等待至少 60 秒，不能在响应返回后立即判账务失败。

### I2 三层扣减公式

对每个成功且可计费请求，按 `credits_charged` 计算期望扣减。金额必须满足以下关系。

```text
tenant_delta =
  sum(ledger.amount where pool in subscription_quota, granted, purchased)
org_delta = sum(ledger.amount where pool = org_wallet)
user_delta = sum(ledger.amount where pool = user_wallet)

wallet_after = wallet_before + ledger_amounts
request_total = -credits_charged
```

`maas/deduct_three_tier.go:13-15` 固定三类 ledger pool。`maas/deduct_three_tier.go:339-431` 将幂等检查、扣减和提交放入同一事务。`maas/deduct_three_tier.go:568-654` 写入租户、组织和用户记录，并对缺失钱包做可见降级。

最近流水必须查询 `credit_ledger_hot UNION ALL credit_ledger`。写入面在 `maas/service.go:733-759` 直接落 `credit_ledger_hot`，保留期内只查父表会漏掉新流水。

### I3 验收断言

| 断言 | 通过条件 |
|---|---|
| 主键完整 | 每个 request ID 至少有 request log 和 mock receipt |
| session 完整 | 每个成功请求都有 session turn，或明确标记无 session 的 API 场景 |
| 幂等 | 同一 `(tenant_id, request_id)` 不产生第二次扣减 |
| 三层金额 | 每个启用三层的请求满足 tenant/org/user 期望金额 |
| 回落分支 | switch off、observe-only、非白名单、org blacklist、缺 wallet 各有独立样本 |
| retry 收敛 | 结束后 pending/retrying 为 0，failed 记录有根因和重试证据 |
| 无幽灵账单 | mock 失败、认证失败、预检阻断不会产生不符合规则的 consume 行 |
| hot 对账 | hot 与 parent union 后的总额与钱包 delta 一致 |

预检代码在 `domains/streaming/handler.go:2624-2695`。它有 fail-open 查询失败分支，所以报告必须把“允许请求”与“余额足够”分开统计。

### I4 计费场景矩阵

| 场景 | 预期租户层 | 预期组织层 | 预期用户层 | 主要证据 |
|---|---|---|---|---|
| 三层均启用且余额充足 | 扣减 | 扣减 | 扣减 | 三类 ledger 与三类 wallet 同步变化 |
| 开关关闭或 observe-only | 扣减 | 不扣减 | 不扣减 | fallback reason 与租户 ledger |
| 租户不在白名单 | 扣减 | 不扣减 | 不扣减 | `not_whitelisted` |
| 组织命中黑名单 | 扣减 | 不扣减 | 不扣减 | `org_blacklisted` |
| 组织钱包缺失 | 扣减 | 可见跳过 | 依配置验证 | Warn、ledger 和余额对账 |
| 用户钱包缺失 | 扣减 | 扣减或跳过 | 可见跳过 | Warn、ledger 和余额对账 |
| 组织或用户余额不足 | 按事务语义回滚或阻断 | 阻断 | 阻断 | 402、无幽灵 consume 行 |
| 同一 request 重放 | 只扣一次 | 只扣一次 | 只扣一次 | 幂等锁、ledger 行数、余额差 |

每个场景至少覆盖两个租户、两个组织和两个用户。相同 client request ID 在不同租户下必须保持隔离，不能因为 idempotency key 相同而互相影响。

## J 通过标准与停止条件

### J1 业务通过标准

- L1 校准阶段所有合成模型至少有一条成功路径。
- 健康基线中，非注入错误率为 0，或每类错误都有可解释的环境原因。
- 故障阶段只按场景预期计入失败。注入的 429、500、timeout 和 all-bad 不能被误算为 gateway defect。
- recovery 阶段必须看到被恢复 provider 重新进入候选。只看成功率不足以通过。
- session short、medium、long 三档都能完成请求链路和 turn 归属。
- 账务 I3 的八条断言全部通过。

### J2 立即停止

出现任一条件就停止客户端、封存现场并通知审批人。

- 任何压力请求进入 211。
- 任何生产 DSN、真实 API key、真实 prompt 或 PII 写入日志或结果。
- 发现 test gateway 连接了生产 PG、生产 Redis 或真实 provider。
- request ID 无法在 gateway 与 mock 之间对齐。
- 账本出现重复扣减、跨租户扣减或钱包负数漂移。
- gateway crash、OOM、文件描述符耗尽或 PG/Redis 锁无法释放。
- retry queue 在两个观察窗后仍持续增长。

### J3 软停止与降档

连续 5 分钟满足任一条件，先降到上一档并复核。

- 非注入错误率高于 5%。
- p95 或 p99 延迟超过校准值的 2 倍。
- CPU 高于 90%，RSS 每小时增长高于 20%，或 goroutine 持续增长。
- PG 连接池占用高于 80%，锁等待持续存在。
- session 或 request log 延迟超过 120 秒。
- mock queue timeout 或 gateway ingress rejection 持续增长。

这些是保护阈值，不是容量结论。容量结论必须附带硬件、OS、版本、配置、并发、模型、prompt token 和 mock profile。

### J4 承载能力结论规则

每个并发档位分别给出 `PASS`、`FAIL` 或 `UNKNOWN`。只有满足以下条件的最高档位才能写成稳定承载能力。

- 该档位完成规定观察窗口，健康窗口至少 30 分钟。
- 非注入错误率不超过 1%，并且没有未解释的 401、跨租户、重复扣费或数据丢失。
- p95 和 p99 不超过 L1 校准值的 2 倍，入口拒绝和 retry queue 均已归因。
- CPU、RSS、goroutine、FD、PG 连接池和 Redis memory 没有持续增长趋势。
- session、request log、账务 retry queue 在收敛窗口内完成落库，I3 全部通过。

容量结论按 endpoint、session tier、mock profile 和并发档位分组。报告不能把故障注入阶段或单次峰值当作全局容量上限。

### J5 最终报告章节

最终报告固定包含以下章节。

- 执行摘要、范围与排除项、环境指纹、隔离证明。
- 会话语料清单、mock profile、负载阶段、延迟与错误分布、资源曲线。
- 路由与 failover、session 完整性、租户/组织/用户计费对账。
- 缺陷清单、容量结论、限制与 UNKNOWN 项、回滚记录、证据校验清单。

## K 回滚与收尾

1. 停止 runner 的新请求。
2. 等待在途请求和异步扣减完成。
3. 将所有 mock profile 设为 healthy，保存最终 metrics。
4. 停止隔离 gateway、mock、test Redis 和 test PG。
5. 只清理 campaign 前缀的数据。保留加密原始证据直到报告归档。
6. 复核 211 只读连接未产生写入，复核生产网络阻断仍在。
7. 若发现环境污染，禁止清理现场，先保留证据并走事故流程。

当前 L0 不改 schema、不启动 211 服务。211 上的 campaign firewall 链带标签且可回滚。32 侧也加载了带标签的 PF anchor。回滚入口分别是 `firewall-allowlist.sh rollback` 和 PF anchor 的定向清理。

32→30 legacy direct path 已由客户端 PF anchor 闭合，L0 仍不得直接进入 L1，必须先取得独立环境层审批。后续只允许在 211 上启动本方案定义的独立测试栈，禁止改动现有 gateway、PG、Redis、nginx 和凭据。任何现有栈变更都需要单独部署审批，不能把本方案当作授权。

## L 审批后执行清单

| 顺序 | 事项 | 负责人 | 证据 |
|---:|---|---|---|
| 1 | 确认 192.168.31.32、192.168.31.30 和 211 的 OS、资源、容器和网络 | 环境 owner | `05-reports/l0-inventory.json` |
| 2 | 在 211 创建专用 `_test` PG、专用 Redis 和只写测试角色 | 数据库 owner | `03-env-deploy/env-check.json` |
| 3 | 限制 32→211:18881 和 211→30:19080–19091 的网络路径 | 网络 owner | `03-env-deploy/firewall-check.json` |
| 4 | 创建带特殊模型名前缀的 fixture、测试身份、钱包和合成 API key | 测试 owner | `02-test-data/seeds/seed-hash.json` |
| 5 | 从 211 只读抽样并二次脱敏 | 数据 owner | `02-test-data/fixtures/corpus-manifest.json` |
| 6 | 在 211 独立栈部署 gateway，在 30 启动 mock-v3 | 执行 owner | `03-env-deploy/version.json` |
| 7 | 运行 L1 校准并签署 go/no-go | 审批人 | round-0-report.md |
| 8 | 运行 L2–L7 并持续写证据 | 执行 owner | round-N-report.md |
| 9 | 完成账务、会话和环境收尾 | 数据库 owner | reconciliation.md |

### 审批决定

- [ ] 批准只读抽样范围与 211 访问窗口。
- [ ] 批准 192.168.31.32 作为请求客户端，192.168.31.30 作为 mock 供应商端，211 作为独立网关面。
- [ ] 批准最大 200 客户端、6 小时 soak 和故障矩阵。
- [ ] 批准测试数据保留期限与证据加密位置。
- [ ] 批准 I3 账务断言和 J2/J3 停止条件。

## M 未决问题

- 192.168.31.30 当前 Docker CLI 不可用，mock 需要 host Python 进程和进程级资源监控。
- 211 的独立 PG、Redis、gateway 尚未启动，现有栈仍然只允许只读观测。
- 211 的 campaign firewall allowlist 和 32 侧 PF anchor 已落地并通过复核，`l0_gate.py` 返回 `PASS`。进入 L1 前仍需独立环境层审批，且本轮没有启动服务或压力流量。
- 211 只读会话抽样需要继续核验只读角色，抽样前不能读取原始会话正文。
- 当前生产配置的 `LLM_GATEWAY_USE_V2_PIPELINE`、stream retry 和三层计费开关，不能直接复制到隔离环境。需要由 owner 明确测试矩阵。
- 真实容量上限不能从 `tests/stress/CAPACITY_HANDOVER.md:7-13` 的 in-process 数据推导。只有隔离 `cmd/gateway` 的校准和完整证据可以形成容量结论。
