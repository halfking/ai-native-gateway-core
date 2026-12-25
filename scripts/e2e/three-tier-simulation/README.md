# 三级钱包（租户 → 组织 → 用户）端到端模拟测试

本目录把「模拟客户端、租户、组织、用户 + 额度 + 模型积分配比 → 发起模型调用 → 对比三级余额消耗」的测试方案与验证脚本落到可重复执行的资产中。测试全部运行在本机隔离环境（专用 `*_test` 数据库 + 本地网关 + 本地 Redis 容器 + 本地 mock 上游），**零 211 生产写、零部署、零 schema 变更、零凭据轮换**。

## 1. 测试方案

### 1.1 拓扑与组件

| 组件 | 位置 | 说明 |
|---|---|---|
| 隔离测试库 | 本机 PG `127.0.0.1:5432/llmgw_tier3_sim_test` | 由 `scripts/init-local-db.sh` 初始化；脚本拒绝非 `*_test` 库 |
| 本地网关 | `127.0.0.1:18782` | 当前工作树 `go build ./cmd/gateway` 编译（`/tmp/llm-gateway-sim`） |
| 本地 Redis | 容器 `llmgw-sim-redis`，`127.0.0.1:16400` | 每轮开跑前 `FLUSHALL` + 重启网关，保证缓存/指标归零 |
| mock 上游 | `127.0.0.1:18999` | `mock_upstream.py`，按模型名返回固定 usage（非流式 + SSE） |
| 夹具/断言 | `seed_fixtures.py` / `run_simulation.py` | 造数与 18 条请求 + 123 项断言 |
| 编排 | `run.sh` | 编译 → 起依赖 → 重置夹具/Redis → 重启网关 → 跑断言 |

### 1.2 模拟数据（`seed_fixtures.py`）

租户（`tenant_credit_wallets`：granted / purchased / credit_limit / policy）：

| 租户 | granted | purchased | 起始余额 | 额度/策略 | 用途 |
|---|---:|---:|---:|---|---|
| `sim3t-tenant-a` | 3000 | 2000 | 5000 | unlimited / warn | 正常三级扣减、多组织/多用户/多模型 |
| `sim3t-tenant-b` | 1000 | 1000 | 2000 | unlimited / warn | 跨租户隔离 |
| `sim3t-tenant-c` | 60 | 940 | 1000 | unlimited / warn | 租户池跨池（granted→purchased）＋ 降级路径 |
| `sim3t-tenant-d` | 20 | 0 | 20 | 5 / warn | 透支（warn 放行）后下一次请求 402 |
| `sim3t-tenant-e` | 1000 | 0 | 1000 | unlimited / warn | 组织黑名单回落（仅租户层） |

组织（7 个）：A 两个组织 `a-main` 3000（is_default）与 `a-side` 1500；B `b-main` 1200；C `c-main` 800 与 `c-nowallet`（**无钱包行**）；D `d-main` 100；E `e-main` 800（**在黑名单中**）。

用户（9 个）：`a1` 1000 / `a2` 800 / `a3` 600（属 a-side）/ `b1` 500 / `c1` 400 / `c-nowallet`（**无钱包行**）/ `c-orgmissing` 300（属 c-nowallet 组织）/ `d1` 100 / `e1` 400。

API Key（10 把，`tenant_id` + `owner_user` 绑定）：`k-a1/a2/a3/b1/c1/c-nowallet/c-orgmissing/c-ghost/d1/e1`；其中 `k-c-ghost` 的 owner `sim3t-ghost` 在 users 表中不存在（用于 `resolve_failed`）。

模型费率（`model_credit_rates`，`manual_in/manual_out=true`，不受全局折扣/峰谷倍率影响）：

| 模型 | credits/1M in | credits/1M out | 配比 | mock usage (prompt/completion) | 应扣积分（ceil） |
|---|---:|---:|---|---|---:|
| `sim3t-alpha` | 10000 | 30000 | 1:3 | 1000 / 500 | 25 |
| `sim3t-beta` | 20000 | 60000 | 1:3 | 2000 / 1000 | 100 |
| `sim3t-gamma` | 15000 | 45000 | 1:3 | 333 / 777 | 40（39.96 向上取整） |
| `sim3t-delta` | 10000 | 40000 | 1:4 | 1000 / 500 | 30 |

公式：`ceil((prompt_tokens × credits_per_1m_in + completion_tokens × credits_per_1m_out) / 1_000_000)`。

开关（`settings_kv`）：`billing.three_tier_deduction_enabled=true`、`observe_only=false`、白名单 = 5 个模拟租户、`org_blacklist` = `sim3t-org-e-main` 的组织 id。

### 1.3 请求序列与期望（18 条）

| 用例 | Key | 模型 | 期望 HTTP | 应扣 | 覆盖点 |
|---|---|---|---:|---:|---|
| Q01–Q02 | k-a1 | alpha ×2 | 200 | 25×2 | A 主组织 / 用户 a1 |
| Q03 | k-a1 | delta | 200 | 30 | 1:4 配比 |
| Q04–Q05 | k-a2 | beta ×2 | 200 | 100×2 | 同组织第二个用户 |
| Q06 | k-a2 | gamma | 200 | 40 | 向上取整 |
| Q07–Q08 | k-a3 | alpha、gamma | 200 | 25+40 | A 第二组织（a-side） |
| Q09 | k-b1 | beta | 200 | 100 | 租户 B 隔离 |
| Q10–Q12 | k-c1 | alpha ×3 | 200 | 25×3 | Q12 租户池跨池：granted −10 / purchased −15 |
| Q13 | k-c-nowallet | alpha | 200 | 25 | 用户钱包缺失 → 租户+组织（degraded / no_user_wallet） |
| Q14 | k-c-orgmissing | alpha | 200 | 25 | 组织钱包缺失 → 租户+用户（degraded / no_org_wallet） |
| Q15 | k-c-ghost | alpha | 200 | 25 | owner 不存在 → 仅租户（degraded / resolve_failed） |
| Q16 | k-e1 | alpha | 200 | 25 | 组织黑名单 → 回落仅租户（skipped / org_blacklisted） |
| Q17 | k-d1 | alpha | 200 | 25 | 余额 20、信用额度 5 → 透支至 −5（warn 放行），跨池 granted −20 / purchased −5 |
| Q18 | k-d1 | alpha | 402 | 0 | 余额为负后预检阻断：`code=insufficient_credits`、`type=insufficient_quota`，无新流水 |

> Q18 在 Q17 的异步扣减账本落库后才发送（脚本显式等待 17 条 ref_id 落库），否则预检会读到旧余额造成 200/402 竞态。

### 1.4 断言集（共 123 项）

- **S1 三级齐全扣减（23）**：15 个租户字段（5 租户 × granted/purchased/balance）+ 8 个用户钱包终值。
- **S2 隔离（3）**：租户 B 不影响 A 侧组织；E 黑名单组织/用户不扣。
- **S3 多组织（6）**：6 个有钱包的组织终值。
- **S4 流水核对（71）**：`credit_ledger_hot` 总行数 = 47；每条扣减请求按 `ref_id` 核对 pool 组合（三层/降级/黑名单）、每层金额合计、跨池拆分（Q12、Q17）、`owner_user` 归属；租户 C 池拆分 `granted=−60; purchased=−90`；全部 47 行带 `balance_after`。
- **S5 降级（1）**：`c-nowallet` 用户未被创建钱包行。
- **S6 额度耗尽（6）**：Q17 租户级预检日志 allow=1；Q18 HTTP 402、响应体 `insufficient_credits` + `insufficient_quota`、无流水；D 租户 `billing_precheck_log` reject=0（Q18 被更早的 `PreCheckCredits` 闸拦截，该闸不写此日志）。
- **S7 指标与请求事实（13）**：`maas_three_tier_deduction_total{result=success}=13 / degraded=3 / skipped=1`；`deduction_credits_total{tier=tenant}=660 / org=610 / user=610`；`degradation_total{reason=resolve_failed|no_org_wallet|no_user_wallet|org_blacklisted}` 各 1；`session_turns_hot.credits_charged` 合计 685（有扣减行 17）；`request_logs_with_current_month` 合计 685。

## 2. 验证结果（2026-12-23）

执行命令：

```bash
SIM_DB_URL='postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable' \
  bash scripts/e2e/three-tier-simulation/run.sh
```

结果：**PASS=123 FAIL=0**（全部 18 条请求符合预期 HTTP 状态，结果 JSON 见 `result-20261223.json`）。两次独立执行（手工分步与 `run.sh` 编排）均为 123/0。

### 2.1 三级余额对比（初始 → 最终，实际消耗）

| 层级/对象 | 初始 | 应扣 | 最终实测 | 结论 |
|---|---:|---:|---:|---|
| 租户 A（granted/purchased） | 3000/2000 | 385 | 2615/2000（总 4615） | ✓ |
| 租户 B | 1000/1000 | 100 | 900/1000（1900） | ✓ |
| 租户 C | 60/940 | 150 | 0/850（850） | ✓ |
| 租户 D | 20/0 | 25 | 0/−5（−5） | ✓（透支后 Q18 402） |
| 租户 E | 1000/0 | 25 | 975/0（975） | ✓ |
| 组织 a-main | 3000 | 320 | 2680 | ✓ |
| 组织 a-side | 1500 | 65 | 1435 | ✓ |
| 组织 b-main | 1200 | 100 | 1100 | ✓ |
| 组织 c-main | 800 | 100 | 700 | ✓ |
| 组织 d-main | 100 | 25 | 75 | ✓ |
| 组织 e-main（黑名单） | 800 | 0 | 800 | ✓ |
| 用户 a1 / a2 / a3 | 1000/800/600 | 80/240/65 | 920/560/535 | ✓ |
| 用户 b1 | 500 | 100 | 400 | ✓ |
| 用户 c1 | 400 | 75 | 325 | ✓ |
| 用户 c-orgmissing | 300 | 25 | 275 | ✓ |
| 用户 d1 | 100 | 25 | 75 | ✓ |
| 用户 e1（黑名单） | 400 | 0 | 400 | ✓ |

合计：17 条成功请求共扣 **685** 积分；租户层（白名单内三级/降级路径）660 + 黑名单回落 25 = 685；组织层 610、用户层 610（缺层差额 75 与降级路径一一对应）。

### 2.2 流水与观测

- `credit_ledger_hot`：47 行（15 条三层请求 ×3 + Q12 跨池多 1 行 + Q17 跨池多 1 行 + Q13 2 行 + Q14 2 行 + Q15 1 行 + Q16 1 行 = 47）。租户流水 pool ∈ `granted|purchased`，组织 `org_wallet`（note `org_id:<id>`），用户 `user_wallet`（note `user_id:<id>`）；`owner_user` 逐行匹配 key 归属。
- 指标：`maas_three_tier_deduction_total{result="success"}=13`、`degraded=3`、`skipped=1`；`degradation_total` 四个 reason 各 1；`maas_three_tier_deduction_credits_total` tenant=660 / org=610 / user=610（skipped 不计入 tier credits，与代码口径一致）。
- 请求事实：`session_turns_hot` 17 行有扣减、合计 685；`request_logs_with_current_month` 合计 685。
- 402 响应体：`{"error":{"code":"insufficient_credits","message":"Insufficient credits. Please subscribe or purchase a top-up package.","type":"insufficient_quota",...}}`，且 Q18 无任何新流水。

### 2.3 验证过程中的脚本修正（如实登记）

首次执行有 4 项 FAIL，全部是**测试脚本期望写错**而非产品缺陷，已修正并重跑：

1. Q12/Q17 租户跨池时 `credit_ledger_hot` 拆成 `granted` + `purchased` 两行（各带实际扣减值），不是每层固定一行；原断言按「每行 −25」写死。改为按池校验拆分金额（Q12: −10/−15；Q17: −20/−5）＋各层合计校验。
2. `billing_precheck_log` 未出现 Q18 reject 行：余额为负时先被 handler 的 `PreCheckCredits` 闸拦截（`TotalAvailable<=0` → 402 `insufficient_credits`），该闸位于 `billing_precheck_log` 之前。测试改为断言该早闸行为（reject 行 0），并断言 Q17 的 allow 行 1 与 Q18 响应体。
3. Q18 紧随 Q17 发送存在异步扣减竞态（若 Q18 在 Q17 账本提交前到达，预检可能仍看到余额 20 而放行）。脚本改为先等待 17 条 ref_id 落库，再发 Q18。

## 2.4 统一台账与逐层下钻验证（2026-12-23 追加）

### 端点与界面

- 后端：`GET /api/admin/ledger/report?tenant=<code>[&org_id=<id>][&user_id=<id>][&from=<RFC3339>][&to=<RFC3339>]`（super_admin）。
  - 层级：不传 `org_id/user_id` = 租户级（children = 组织）；传 `org_id` = 组织级（children = 用户）；传 `user_id` = 用户级（children = 空；可单独传，后端按 `users.org_id` 推导组织）。
  - 余额口径：`期末 = 当前钱包余额 − to 之后流水净额`、`期初 = 期末 − [from,to) 流水净额` ⇒ `期初 + 充值 + 调整 + 其他 − 消耗 = 期末` 恒成立；未被台账追踪的历史余额自动归入期初。
  - 作用域流水：租户级排除 `pool IN ('org_wallet','user_wallet')`；组织级 `pool='org_wallet' AND note='org_id:<id>'`；用户级 `pool='user_wallet' AND note='user_id:<id>'`。
  - 请求明细来源：`usage_facts`（经 `api_keys.owner_user → users` 关联归属），逐请求返回模型 / prompt / completion / cache / total tokens / credits / cost_usd / status / error_kind / API Key / owner。
- 组织/用户钱包 PATCH（`PATCH /api/admin/orgs/{id}/wallet`、`PATCH /api/users/{id}/wallet`）：余额变化时在同一事务内写 `credit_ledger_hot`：
  - delta > 0 ⇒ `entry_type='topup'`；delta < 0 ⇒ `entry_type='adjust'`；delta = 0 不写流水。
  - `pool='org_wallet'/'user_wallet'`，`note='org_id:<id>'/'user_id:<id>'`，`ref_type='wallet_patch'`，`ref_id=操作者`，`detail={source,scope,target_id,before,after,delta,operator}`。
- 前端：新增 `/admin/ledger`（`web/src/views/admin/LedgerReportView.vue` + `web/src/api/ledger.ts`），租户/组织/用户统计表行内新增「查看台账」按钮（`@click.stop`，不冒触发行跳转），台账页展示面包屑、日期范围、期初/充值/消耗/调整/其他/期末汇总卡、下级台账（点击继续下钻）、请求明细与流水。

### 自动化验证（`run_ledger_verification.py`，123 项断言）

`run.sh` 第 7 步在 18 条请求之后执行：

- **L1 钱包变动写流水（12）**：经管理面登录（夹具新增 `admin` / `sim3t-admin-pass`，仅隔离库）后 PATCH 组织主钱包 +500、侧组织 −200、用户 a1 +300、用户 a2 −100；核对 `wallet_patch` 流水行数=4、字段/`balance_after`/`detail` 与操作一致；余额不变（delta=0）不写流水。
- **L2 租户台账（37）**：期初=种子 5000；租户级充值=0（组织/用户充值不计入租户台账）；消耗=SQL 独立聚合 385；期末=当前钱包 4615；恒等式成立；请求数/总 tokens/积分与 `usage_facts` 一致且逐请求字段（模型/tokens/credits/status）一致；组织子行（a-main/a-side）各自期初/充值/消耗/调整/期末与 SQL 和钱包余额一致；租户流水不含 `org_wallet`/`user_wallet`；请求/流水未截断标记为 false。
- **L3 组织台账（33）**：a-main 期初 3000、充值 +500、消耗 320、期末 3180；用户子行 a1（期初 1000、充值 +300、消耗 80、期末 1220）与 a2（期初 800、调整 −100、消耗 240、期末 460）与 SQL/钱包一致；请求明细与 `usage_facts` 一致；流水 pool 均为 `org_wallet`；请求/流水未截断标记为 false。
- **L4 用户台账（30）**：a1 期初 1000、充值 +300、消耗 80、期末 1220；3 条请求明细模型/tokens/积分与 DB 逐条一致、归属均为 `sim3t-a1`；流水含 `wallet_patch topup +300`；仅传 `user_id` 可自动推导组织并带出 `org_name`；与组织子行逐项一致；请求/流水未截断标记为 false。
- **L5 错误与边界（11）**：未知租户 404、组织不属租户 404、用户不属组织 400、非法时间窗 400、未认证 401；未来时间窗消耗/请求/流水均为空且期初=期末=当前钱包。

结果：**PASS=123 FAIL=0**（`result-ledger-20261223.json`）；同轮 `run_simulation.py` 保持 **PASS=123 FAIL=0**（`result-20261223.json`）。测试资产同时包含前端 `LedgerReportView.test.ts`（5 项：渲染汇总/下钻导航/用户级视图/失败态/截断提示）与 `api/ledger.test.ts`（2 项：`/api` 前缀与参数编码）。

首次台账编排在 L3 暴露一处产品缺陷并已修复：组织/用户作用域 SQL 的 `$4::text` 强制推断为 text 导致 int 参数编码失败（500）；改为 `($4::bigint)::text` 后全量通过（如实登记）。

第二处前端缺陷由真机渲染首跑发现并修复：`web/src/api/ledger.ts` 首版请求路径漏 `/api` 前缀（`req` 不会自动补），请求落到 SPA 返回 HTML 导致「Unexpected token '<'」；改为 `/api/admin/ledger/report` 并新增 `api/ledger.test.ts` 锁住前缀与参数编码。

## 3. 复现步骤

1. 初始化测试库（只需一次；见 §4 修补说明）：
   ```bash
   psql -h 127.0.0.1 -U xutaohuang -d postgres \
     -c "DROP DATABASE IF EXISTS llmgw_tier3_sim_test" \
     -c "CREATE DATABASE llmgw_tier3_sim_test"
   DATABASE_URL='postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable' \
     bash scripts/init-local-db.sh
   ```
2. 直接运行：
   ```bash
   SIM_DB_URL='postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable' \
     bash scripts/e2e/three-tier-simulation/run.sh
   ```
   可选：`SIM_REBUILD=1` 强制重编译网关；结果 JSON 路径由 `SIM_RESULT_JSON` 指定（默认 `/tmp/sim3t-result.json`），台账验证结果由 `LEDGER_RESULT_JSON` 指定（默认 `/tmp/ledger-verify-result.json`）。

## 4. 本机初始化缺陷与修补（仅测试库）

`scripts/init-local-db.sh` 在本机首轮运行会因迁移顺序/扩展问题留下 4 处缺口，已在 `llmgw_tier3_sim_test` 手工修补（不是本轮测试目标的产品问题，重建库时需重做）：

1. `tenant_credit_wallets` 缺 `credit_limit_credits` / `credit_policy`（1000 迁移因 `session_turns_hot` 不存在而事务中止）→ 手工补列并重跑 `sql/migrations/startup/1000_billing_status_and_credit_limit.sql`。
2. 再跑一次 `init-local-db.sh --skip-schema` 补齐 `session_turns.client_protocol` 等幂等列（第二轮）。
3. `session_summaries.user_intent` 长度 50 被 `v_session_analytics` 依赖导致启动自愈失败 → 暂存视图定义、删视图、扩列到 varchar(200)、重建视图。
4. `handoff_logs` 分区迁移需要 citus `columnar` AM（本地无）→ 用去掉 columnar 的适配版 SQL 建 `handoff_logs` 分区父表。

## 5. 边界与未覆盖

- 本套件使用非流式调用；`mock_upstream.py` 支持 SSE，但流式计费路径未纳入本轮断言。
- 仅覆盖租户池 `granted`/`purchased`；`subscription_quota` 池未造数。
- 幂等（同 request_id 重复扣减）、并发扣减竞争由 `maas` 包单测覆盖，本套件未重复。
- `billing_precheck_log` 的 reject 路径（余额为负但在信用额度内且超预估）需先过更早的 `PreCheckCredits` 闸，本套件未构造该组合；Q18 覆盖的是 `PreCheckCredits` 402 路径。
- 未测管理面签发 API Key 流程（夹具直接落库 key_hash，与现有测试一致）；未触碰 211 生产、未做生产写/部署/凭据轮换。
