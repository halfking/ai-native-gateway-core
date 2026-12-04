# 三级钱包幂等性修复 —— 部署审计与收口（2026-12-04）

> 本文档记录 2026-12-04 部署 211 时的**失败根因**、**幂等性修复的生产数据验证**，
> 以及为避免同类问题重复消耗排障时间而做的**验收诊断改进**。

---

## 一、结论速览

| 项 | 结论 |
|---|---|
| 幂等性修复（`AND pool IS NULL`） | ✅ **正确**，生产数据实证三级对应 |
| 211 部署失败根因 | **凭据漂移**（非代码缺陷）：部署时刻 `DD_ADMIN_PASSWORD` 与 `users` 表 admin 哈希不一致 |
| 部署回退行为 | ✅ **正确**：候选槽 a 丢弃，活跃槽 b（8783）持续服务，无流量中断 |
| 本轮修正 | 验收脚本 401 诊断从「不可操作」改为「可执行下一步」；判定逻辑（rc）不变 |
| 续轮（L328，同日；原取 L327，后登者让号） | 凭据漂移**根治已落地**：211 引擎新增 admin 密码同步腿（已一致 ⇒ 零写）；分区保留与幂等窗口**事实订正**；04:37 变更来源钉到 `192.168.31.30`；证据质量订正（211 的 763 行 ledger 里 761 行是上一轮测试夹具） |

---

## 二、幂等性修复的正确性验证（生产数据）

修复内容（`maas/deduct_three_tier.go:511`）：

```sql
WHERE tenant_id = $1 AND ref_type = 'request' AND ref_id = $2
  AND entry_type = 'consume' AND amount < 0
  AND pool IS NULL          -- ★ 本轮新增：只查租户层
```

### 2.1 三级 ledger 的 pool 字段形态（代码 + 生产数据双向验证）

| 层级 | 写入方式 | pool 值 | 生产 7 天数据（行数 / 请求数） |
|---|---|---|---|
| 租户层 | `deductTenantWalletInTx` 的 4 处 INSERT **列清单不含 pool** | `NULL` | 255 / 52 |
| 组织层 | `writeOrgLedger`（`:185`） | `'org_wallet'` | 255 / 52 |
| 用户层 | `writeUserLedger`（`:215`） | `'user_wallet'` | 251 / 48 |

DB 侧确认（`information_schema.columns`）：`credit_ledger.pool` 为 `character varying`、
**`is_nullable=YES`、无 `column_default`** ⇒ 不写即为 `NULL`，`AND pool IS NULL` 命中租户层。

> 用户层 48 < 52：对应「用户钱包不存在 ⇒ 优雅降级、跳过用户层」的设计（`deductThreeTier` 步骤 3），
> 与注释声明的降级策略一致，不是数据缺失。

### 2.2 修复前后语义

| | 幂等命中返回值 | 说明 |
|---|---|---|
| 修复前 | `600`（= 租户 200 + 组织 200 + 用户 200） | 三级之和，与「本次请求扣减额度」语义不符 |
| 修复后 | `200`（= 租户层金额 = 原始请求金额） | 与首次扣费的返回值 `credits` 一致 |

返回值语义见 `deductThreeTier` 注释（`:592`）：「是【本次请求的扣减额度】（不是各层之和）」。
公共接口与测试都按它断言 ⇒ 修复后幂等命中与首次扣费**返回值一致**。

### 2.3 边界审计（既有风险，非本轮引入）

| 边界 | 结论 |
|---|---|
| 跨月幂等 | ✅ 安全。视图 `credit_ledger_with_current_month` = `credit_ledger_hot` **UNION ALL** `credit_ledger`（分区表），含全历史 |
| 两臂 id 重叠 | 当前 `INTERSECT` 结果 **0 行**（hot 表 0 行）；`DISTINCT ON (id)` 为防御性去重，不影响当前读数 |
| 分区表覆盖范围 | ✅ **分区覆盖不是瓶颈**（2026-12-04 续轮订正，完整证据见 §七.2）：`credit_ledger` 是分区父表（`relkind='p'`），实测月分区 `2026_07 / 08 / 10 / 11 / 12` + `2027_01` + `DEFAULT` 全部在位；**行数据**跨度才是 `2026-11-26 ~ 2026-12-03`（763 行）。仓内分区回收清单（`bg/partition_manager.go#stateTableTTLSpecs`）**不含** `credit_ledger` ⇒ 无分区 DROP ⇒ 幂等窗口无界。⚠️ 上一版写的「分区表仅覆盖 11-26 起」把**数据跨度**误当成了**分区覆盖**，已订正 |
| 三级原子性 | ✅ 三级扣费在同一事务内（`deductThreeTier(ctx, tx, ...)`），租户层必先扣 ⇒ 只查租户层不会漏判 |

---

## 三、211 部署失败根因：凭据漂移

### 3.1 时间线（实测）

| 时刻 | 事件 |
|---|---|
| 04:00–04:07 | 执行 `bash scripts/deploy-211.sh`：测试门通过 → 镜像构建（含修复，SHA `4df01899`）→ 候选槽 a 起在 8781 → `readyz OK` |
| 04:07 | `check-reconciliation-v2.py` 登录候选槽 ⇒ **`/api/auth/token` 返回 401** ⇒ `候选槽 V2 日对账验收失败` |
| 04:07 | 自动回退：候选槽 a 丢弃，活跃槽 b（8783）持续服务 |
| 04:37:32 | `users` 表 admin 行 `updated_at` 更新（密码被同步） |
| 05:26 | 用 `~/.llm-gateway-211.env` 的 `DD_ADMIN_PASSWORD` 实测活跃槽 b ⇒ **HTTP 200 + `role=super_admin`** |

### 3.2 根因机制

登录路径（`admin/auth.go:444`）注释明确：

> 密码错误 — users 表存在则**不回退** env `LLM_GATEWAY_ADMIN_PASSWORD`

⇒ 登录**只查 `users` 表的 bcrypt 哈希**。部署时刻（04:07）该哈希与凭据文件中的
`DD_ADMIN_PASSWORD` 不一致（库内密码在此后被改过），故 401；04:37 同步后一致，故现在 200。

**这与本轮代码修复无关**：候选槽运行的是含修复的镜像，认证代码路径在两次构建间未改动
（`0a58d7c3..4df01899` 的 `admin/` 改动仅 `system_settings*.go`，无认证逻辑）。

### 3.3 为什么不属于部署脚本缺陷

蓝绿回退行为正确：候选槽验收失败 ⇒ 丢弃候选、**不切流**、活跃槽继续服务。
流量未中断、数据未写坏（部署全程零生产写）。

---

## 四、本轮修正：401 诊断可操作化

### 4.1 缺陷形态

旧报错（`scripts/ops/check-reconciliation-v2.py`）：

```
/api/auth/token returned HTTP 401
```

外层再包一层 `候选槽 V2 日对账验收失败`。运维需自行从「V2 对账失败」推导到
「users 表哈希与凭据漂移」，本轮实测排障耗时约 1.5 小时。

### 4.2 修正

仅当 `path == "/api/auth/token"` 且 `status == 401` 时，输出可执行诊断：
根因指向（`admin/auth.go:444` 不回退 env）、最可能原因（凭据漂移）、
**只读核对办法**（查 `users.updated_at` + 用现值 curl 验 200/401）、处置动作。

### 4.3 验证读数（正控 + 负控矩阵）

| 场景 | rc | 触发漂移诊断 | 判定 |
|---|---|---|---|
| HTTP 401（正控） | 1 | ✅ 是 | 正确触发 |
| HTTP 500 | 1 | ❌ 否 | 未误诊 |
| HTTP 503 | 1 | ❌ 否 | 未误诊 |
| HTTP 404 | 1 | ❌ 否 | 未误诊 |
| HTTP 403 | 1 | ❌ 否 | 未误诊 |

**判定逻辑不变**（全部 rc=1）⇒ 不改变部署门的通过/失败判定，只提升失败时的可操作性。

---

## 五、遗留风险与待裁决项

> 状态列已按 2026-12-04 续轮（L328）的实测结果更新；新增项见 #4–#6。

| # | 项 | 性质 | 状态 |
|---|---|---|---|
| 1 | `credit_ledger` 分区表覆盖范围与幂等窗口 | 既有风险 | ✅ **已收口（事实订正）**：分区 `2026_07/08/10/11/12` + `2027_01` + `DEFAULT` 全在；`credit_ledger` **不在**任何 DROP/TTL 清单里；promote 是单条 CTE（删 hot + 插父表同语句）⇒ 幂等读面（视图 = hot ∪ 父表）**无界**。详见 §七.2 |
| 2 | `DD_ADMIN_PASSWORD` 与 `users` 表哈希可漂移 ⇒ 部署门 401 失败 | 环境风险 | ✅ **已根治**：`scripts/deploy-seamless-docker.sh#dd_sync_admin_password` 在候选槽 readyz 之后、任何登录门之前同步（**已一致 ⇒ 零写**），写完当场验登录 200；离线门 `tests/deploy_211_admin_password_sync_test.sh` 34 断言 + 3 变异自证；211 真机零写验证通过。详见 §七.1 |
| 3 | 04:37 admin 密码被更新的来源 | 事实缺口 | ✅ **来源已钉到主机**：sshd 日志显示 04:37:28/04:37:31 有来自 `192.168.31.30`（公钥 `SHA256:/ELxtoXX…`，root）的非交互会话；`~/.llm-gateway-211.env` mtime `04:37:33` 与 `users.updated_at 04:37:32.114` 相差 1 秒 ⇒ 是一次**口令轮换**（env 与库同时改），不是单纯同步。⚠️ 仍需运维确认「`192.168.31.30` 是谁/哪个会话」。详见 §七.3 |
| 4 | 154 与 245 的库**是同一个**（`172.16.2.210:5432/llm_gateway`，`system_identifier=7659999004872011815`） | 事实订正 | ✅ 已实测。上一版「三机共用代码但库不同」对 154/245 **不成立** ⇒ 「两库各跑一遍」实为**一库一遍**。详见 §七.4 |
| 5 | 在 154/245 库跑 `TestDeductThreeTier` 会**写生产库并留残留** | 待拍板 | ⏳ **未执行**：该测试夹具**不清理**（`setupThreeTierWallets` 只建不删）。211 上一轮已留下 106 个 `test-tenant-*` 租户 / 95 组织 / 101 用户 / 101 租户钱包 / 761 行 ledger。154/245 共用的生产库当前**零**测试残留（`test_tenants=0`、ledger 仅 2 行）⇒ 跑一次会把它污染成 211 的形态。**需 owner 拍板**（照跑 / 改零写对拍 / 临时库） |
| 6 | 本会话输出中出现了 211 admin 口令的**片段** | 凭据卫生 | ⚠️ 续轮排查时一只探针的 dollar-quote 少写了 `$`，psql 报错把语句片段（⇒ 口令中段）回显进了会话输出。**建议轮换 211 admin 口令**（改 `~/.llm-gateway-211.env` 后跑一次部署或同步腿即可让 env 与 `users` 表重新一致） |

---

## 六、复现命令

```bash
# 幂等性集成测试（211 生产库，容器内跑）
ssh 192.168.31.211 'source /opt/llm-gateway-go-211/env/gateway.env && \
  docker run --rm --network container:acc-pg17 \
  -v /opt/llm-gateway-go-source:/src:ro -w /src \
  -e TEST_DATABASE_URL="$LLM_GATEWAY_DATABASE_URL" \
  golang:1.27.4-alpine-bash \
  sh -c "go test ./maas -run TestDeductThreeTier -v -count=1 -timeout=10m"'

# 三级 pool 分布（生产 7 天）
docker exec acc-pg17 psql -U acc_super -d llm_gateway -c \
  "SELECT COALESCE(pool,'<NULL>') AS pool, count(*) FROM credit_ledger
   WHERE entry_type='consume' AND ref_type='request'
     AND created_at > now() - interval '7 days' GROUP BY 1;"

# 凭据有效性（只读，仅输出状态码）
curl -s -o /dev/null -w '%{http_code}\n' -X POST \
  http://127.0.0.1:8783/api/auth/token \
  -H 'Content-Type: application/json' -d '{"username":"admin","password":"<口令>"}'
```

---

## 七、续轮补记（2026-12-04，L328）

### 7.1 凭据漂移根治：211 引擎新增 admin 密码同步腿

**为什么必须有这条腿（实测事实）**

- 登录**只认** `users.password_hash`：`admin/auth.go` 的 handleLogin 在 users 表查到该用户时**不回退** env（注释与代码一致）。
- 211 的运行期 env **根本没有** admin 口令：实测 `/opt/llm-gateway-go-211/env/gateway.env` 与运行中容器 `llm-gateway-211-a` 都**没有** `LLM_GATEWAY_ADMIN_PASSWORD` / `LLM_GATEWAY_ADMIN_USER` ⇒ 211 的登录**完全**依赖 `users` 表 ⇒ 漂移**无自愈路径**，只能靠外部同步。

**实现**（`scripts/deploy-seamless-docker.sh#dd_sync_admin_password`，语义对齐 154/245 的 `[9.1/9]`）

| 维度 | 口径 |
|---|---|
| 位置 | 候选槽 readyz（DB+Redis 就绪）**之后**、**任何**登录门（V2 日对账验收 / 登录冒烟）**之前**；此刻旧槽仍在服务 ⇒ 失败零流量代价 |
| 口令来源 | `DD_ADMIN_PASSWORD` → `LLM_GATEWAY_ADMIN_PASSWORD`（与登录门同源） |
| 已一致 | **零写**：先只读比对 bcrypt（`password_hash = crypt($pw$, password_hash)`），一致就不 UPDATE、不动 `users.updated_at` |
| 不一致 | pgcrypto 写 `password_hash = crypt($pw$, gen_salt('bf',10))` + `must_change_password=false` + `updated_at=now()`；影响行数必须 `UPDATE 1`，否则失败并给可执行下一步 |
| 写完 | **当场**用候选槽验 `/api/auth/token` 200；不通过 ⇒ `dd_fail`（蓝绿 abort，旧槽继续服务） |
| 开关 | `DD_SYNC_ADMIN_PASSWORD=0` 关闭（默认开），已加进 `--via` 转发清单 |
| 凭据纪律 | SQL 走 **stdin（herestring）** ⇒ 口令不进 argv；psql 报错会回显语句片段 ⇒ 失败输出先经 `dd_redact` 脱敏 |

**验证读数**

- 离线门 `tests/deploy_211_admin_password_sync_test.sh`：**34 断言全绿** —— 零写 / 恰好一次 UPDATE / bcrypt cost 10 / dollar-quote 原样包住含 `$ ' & "` 的口令 / 无该行 ⇒ 可执行失败 / 失败信息脱敏 / 登录 401 / 无口令 ⇒ 明说未同步且**完全不碰** docker / 引擎调用点在位。
- **变异自证（门有牙）**：M1 跳过只读比对结论（无条件写）⇒ 「零写」「无该行不发 UPDATE」断言红；M2 失败信息不脱敏 ⇒ 「口令泄漏」断言红；M3 回退到命令替换调用 ⇒ 整条腿红。
- **本轮抓到并修掉的真缺陷**：`dd_pg_run_sql` 最初被**命令替换**调用 ⇒ 子 shell 里的赋值传不回调用方 ⇒ 失败原因**恒为空**（运维只会看到「查询 users 失败（）」）。改为全局量 `DD_PG_SQL_OUT` / `DD_PG_LAST_ERR` + 直接调用，并在函数头注钉死「不要用命令替换调用本函数」。
- **真机零写端到端**（211 活跃槽 8781，用引擎里的真函数 + 真 docker/psql/curl）：日志「admin 密码已与部署凭据一致（零写，未动 users.updated_at）」+「登录验证通过（HTTP 200）」；同步前后 `users.updated_at` 均为 `2026-12-04 04:37:32.114423+08` ⇒ **零生产写**。
- `UPDATE` 语句形态另在**回滚事务**里验证可执行（`BEGIN; UPDATE …; ROLLBACK;` ⇒ `UPDATE 1`，事务外 `updated_at` 不变）。
- 受影响的门：`go test ./scripts/deploygate/...` ok；`bash tests/deploy_211_contract_test.sh` 139 通过 / 0 失败；pipefail 与全角相关 ursmcheck 门 ok（候选清单按生成器重跑，仅 1 处行号位移）。

### 7.2 分区保留策略 vs 幂等窗口（订正上一版说法）

- **幂等读面**：`maas/deduct_three_tier.go` 的幂等检查 `FROM credit_ledger_with_current_month`；视图定义＝`credit_ledger_hot` **UNION ALL** `credit_ledger`（分区父表），外层 `DISTINCT ON (id)`。
- **211 实测分区**（`pg_inherits`）：`credit_ledger_2026_07 / 08 / 10 / 11 / 12` + `credit_ledger_2027_01` + `credit_ledger_default` 全在；行数与跨度：`2026_11`=2 行（11-26）、`2026_12`=761 行（12-03 22:48→23:28）、其余 0；`credit_ledger_hot`=0 行。
- **promote 原子性**：`promote_credit_ledger_hot_to_partition`（默认 retention 8h）先 `ensure_credit_ledger_partition(月份)`，再用**单条 CTE**（`DELETE … RETURNING` → `INSERT`）搬行 ⇒ 结构上不存在「删了没插」路径；hot 行被搬走后**仍在视图里**。
- **保留策略**：仓内分区回收清单 `bg/partition_manager.go#stateTableTTLSpecs` 覆盖 `routing_decision_log / candidate_failure_logs / handoff_logs / model_probe_runs / credential_model_index / supplier_errors / cache_metrics / usage_facts` —— **不含 `credit_ledger`**；211 无 `pg_cron`（`cron.job` 不存在）；宿主 crontab 无 ledger 回收作业。
- ⇒ **结论：幂等窗口无界**（既无分区 DROP，也无 TTL 删除）。上一版「更早分区若被 DROP ⇒ 可能重复扣费」是**假设性风险**，实测没有对应机制；真正的数据跨度限制来自「211 本来就没有更早的计费数据」（见 7.4）。
- ⚠️ **诚实边界**：`pg_stat_user_tables.n_tup_ins` **不能**用来证「某分区从未写入」（`credit_ledger_2026_11` 有 2 行但 `n_tup_ins=0` ⇒ 统计被重置过）⇒ 本文只断言 `COUNT(*)` 读数，不做「从未写入」这类终态断言。

### 7.3 04:37 变更来源（钉到主机）

- sshd 日志（`journalctl`）04:37:00–04:37:50：`192.168.31.30` 的 root 公钥会话（`ED25519 SHA256:/ELxtoXXnzabqoBEEMNP3LUkNj9Vh21r+qn6Dz3nIFI`）在 04:37:04 / 09 / 12 / 21 / 28 / 31 多次短连接；同窗口还有 `192.168.31.32`（本机）与 `192.168.31.19`（证书 `86133-win@211-2026-10-21`），但 **04:37:31–04:37:32 只有 `.30` 在线**。
- `users.updated_at = 2026-12-04 04:37:32.114423+08`；`~/.llm-gateway-211.env` mtime `2026-12-04 04:37:33.522007804 +0800`（root 600）⇒ **env 与库同时被改**＝一次**口令轮换**（不是单纯同步）。
- **取证边界**：`log_statement=none`（PG 不记语句）、无 `audit_logs` 表、211 的 `~/.bash_history` 无相关痕迹（非交互 ssh 不写 history）⇒ 能钉到**主机与时点**，钉不到**具体命令/会话**；`.30` 的归属仍需运维确认。

### 7.4 证据质量订正（重要）

- 211 `credit_ledger` 共 **763** 行：其中 **761 行是上一轮 `TestDeductThreeTier` 的夹具**（`tenant_id LIKE 'test-tenant-%'`），另 2 行属租户 `chenb`（`pool='granted'`、`entry_type='consume'`、`amount=-1`，2026-11-26 17:14 / 17:15）。
- ⇒ 上一版「生产近 7 天 pool 分布 NULL 255 / org_wallet 255 / user_wallet 251、52 个请求」**全部来自测试夹具**（实测 `test-tenant-*` 行里 org_wallet 255 / NULL 255 / user_wallet 251、52 个 distinct `ref_id`）。它**仍然**证明了三层写入的 pool 形态（代码写什么、库里就是什么），但**不是**独立的生产流量证据。
- **154 与 245 指向同一个 PG 实例**：`172.16.2.210:5432/llm_gateway`，`system_identifier=7659999004872011815`；该库 `credit_ledger` 仅 **2 行**（`pool='granted'`）、`credit_ledger_hot`=0、`test_tenants`=0；两机 admin 行 `updated_at` 同为 `2026-12-04 05:53:12.721907+08`（微秒级一致）⇒ 同库同行的直接佐证。上一版「三机共用代码但库不同」对 154/245 **不成立**。
- 工具链：154 有 `go1.25.0` + docker + psql；245 **无 go**（只能走容器）。

### 7.5 本轮未做 / 待拍板

- 未部署任何环境（211 / 154 / 245 **零部署**）；**零生产写**；**零 schema 变更**。
- 未在 154/245 跑 `TestDeductThreeTier`（见 §五 #5：会写共用生产库并留残留，需 owner 拍板）。
- 未轮换 211 admin 口令（见 §五 #6：本会话输出含口令片段，建议轮换）。

