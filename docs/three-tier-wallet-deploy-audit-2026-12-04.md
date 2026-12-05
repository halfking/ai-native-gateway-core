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

修复内容（落笔时内联在 `maas/deduct_three_tier.go`；★ 2026-12-05 L344 轮订正（原取 L342，让号两次后终取 L344）：该检查已被上游 `d80a44cca5` 收敛进 `maas/deduct_credits.go:106#lookupChargedRequest`，下面是 12-04 的形态，现状见 §八 发现 5）：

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


---

## 八、批判式审计补记（2026-12-05，L344 轮）

> 审计对象＝本档 §七（L328 轮）与 AGENTS.md L328 块的全部事实声称及其「现有方案」。
> 方法：只读实测三台真实环境（211 直连；154/245 经 245 查共用生产库）＋ 逐行读被改代码 ＋ 仓内既有门族。
> **零生产写**（库查询全部只读；口令不进命令行、不进输出）。

### 8.1 L328 块声明逐条复核（结论：事实层全部仍成立）

| 声明 | 2026-12-05 实测 | 结论 |
|---|---|---|
| ① 登录只认 `users.password_hash`，users 有行则不回退 env | `admin/auth.go#handleLogin` 遗留 DB 分支：查到行 ⇒ 密码不符直接 401 | ✅ 成立 |
| ① 211 运行期 env 没有 admin 口令 | `gateway.env` 中 `LLM_GATEWAY_ADMIN_*` = 0 键；容器内同前缀仅 `LLM_GATEWAY_ADMIN_API_KEY`（非口令） | ✅ 成立 |
| ③ 离线门 34 断言 | 当前 main 复跑 **34 通过 / 0 失败** | ✅ 读数未变 |
| ⑤ 211 分区 `2026_11`=2 行、`2026_12`=761 行、hot=0 | 逐分区计数一致；ledger 自 12-05 00:00 起零新增 | ✅ 成立 |
| ⑦/⑧ 211 夹具残留 106 租户 / 95 组织 / 101 用户 / 101 钱包 / 761 ledger 行 | 106 / 95 / 101 / 101（租户钱包）/ 761；另有组织钱包 95、用户钱包 88；租户总数 115 | ✅ 成立，**原样未清** |
| ⑦ 154/245 共用库零测试残留 | `test-tenant-*` = 0；租户 9、用户 29；ledger 仅 2 行（均为 11-26） | ✅ 成立 |
| ⑧ 建议：轮换 211 admin 口令 | `admin.updated_at` 仍为 `2026-12-04 04:37:32`，部署凭据文件 mtime 仍为 `04:37:33` | ⚠️ **约 20 小时后仍未轮换**（同步腿走零写路径，不会替人改） |

### 8.2 本轮发现与修正（五项）

**发现 1（真实缺陷）｜154/245 同步腿与 211 腿「对齐」只在位置与语义上成立，凭据卫生不对等。**
§七.1 写「与 154/245 的 `[9.1/9]` 对齐」。实测 154/245 腿（`scripts/ops/sync-admin-password-from-env.sh`，自 2026-09-18 起未动）：

| 维度 | 211 腿（L328） | 154/245 腿（旧） |
|---|---|---|
| 口令传递 | SQL 走 stdin，口令不进 argv | `psql -c "<含明文口令的 SQL>"` ⇒ 口令进 argv（目标机 `ps` 可见） |
| 失败输出 | 先脱敏再打印 | psql 报错原样回显（可带出口令片段） |
| 已一致时 | 只读比对 ⇒ 零写 | 每次部署无条件 UPDATE |
| 无该行 / 用户名不唯一 | 可执行的失败原因 | 只报下游「登录 401」；多行会被静默改成同一口令 |

生产实证（共用库，只读）：`admin.updated_at = 2026-12-05 00:36:31` ＝ 245 部署时刻——口令没变，旧行为仍重写了哈希。

**修正**：远端主体改为单条 CTE（输出 `found|updated` 两列）单次往返；SQL 走 stdin；待打印文本一律脱敏；「不写」由数据库端保证（UPDATE 的 WHERE 带 `NOT tgt.same` 与 `n.c = 1`）；无该行 / 用户名不唯一给出点名原因并在登录门之前失败。保留既有的 8×10s 连接类重试；兼容远端 Python 3.6.8（245 实测）。

**发现 2（覆盖空洞）｜154/245 腿的远端主体从未被任何门执行过。**
`deploy_seamless_state_machine_test.sh` 的假 ssh 只执行 `bash -c "$script"`、不转发 stdin ⇒ `ssh_run "… bash -s" <<'REMOTE'` 的远端脚本被整个丢弃。

**修正**：新增 `tests/sync_admin_password_from_env_test.sh`——把主体从真脚本里抠出来原样执行。桩腿（记录 argv/stdin 的桩 psql ＋ 真 HTTP 登录桩）＋ 真库腿（一次性 `postgres:15-alpine` 容器，把主体产出的同一条 SQL 真打进去）。读数 **52 通过 / 0 失败（真库腿已跑）**；变异自证 4/4 当场红：回退 `-c` argv（红 7）／无条件写（红 6，含 `updated_at` 与哈希被改）／去脱敏（红 1）／先写后拒（红 2，含同名两行被改）。

**发现 3（针对 L328 自身）｜L328 新增的离线门没有任何调用方。**
`tests/deploy_211_admin_password_sync_test.sh` 自 12-04 落地起不在任何 Make/CI 入口里 ⇒ 登记册门 `tests/gate_scripts_caller_registry_test.sh` 在 main 上一直报「只是一段脚本，不是门」（PASS=263 FAIL=3，本门占 1 条）。§七.1 的「34 断言 + 3 变异自证」只在作者当时的手跑里成立过。

**修正**：两条同步腿的门一并接进 `make guards-gate-scripts` ⇒ PASS=265 FAIL=1（余 1 条 `scripts/tools/migration_sha_ledger_gen.py` 属他车道，登记不代改）。

**发现 4（根因）｜`TestDeductThreeTier` 无库名守卫——§五 #5 与 211 夹具残留是同一个缺口的两面。**
该测试只认 `TEST_DATABASE_URL`、只建不删、无 `_test` 库名守卫；而仓内口径明写「事实源统一下发的 `TEST_DATABASE_URL` 指向产品库」，同包两个较新的真库测试都自带守卫。

**修正**：`setupTestThreeTierDB` 补守卫（Fatal，与同包先例一致）。一次性真库双向实证：库名 `probe` ⇒ 在任何写入之前被拒；`probe_test` ⇒ 放行。**自本轮起，「要不要在 154/245 跑它」对生产库不再成立——它会拒绝。**

**发现 5（文档漂移 ＋ 未钉死的不变量）｜§二 的行锚已越界，且它描述的谓词已被上游泛化——此前被行锚门的「陈旧行先报」遮住。**
行锚门 `TestDocsSnapshotLineGate` 先报基线里 2 行「已不再越界、必须删」就停止；删掉后露出 1 条真错：§二 引用的 `maas/deduct_three_tier.go` 第 511 行越界。成因：文档落笔时（`0fbd7ddb5`）该文件 703 行，上游 `d80a44cca5`（12-04 18:05）重写为 411 行。**不是本轮 §八 带入的**（基线 `ea1fc3810` 同有）。

顺藤核下去，是比行号更要紧的一层——L328 轮那条 `AND pool IS NULL`（「只查租户层」）在现状里**不是原样搬家，而是被泛化**：

| | L328 轮形态（12-04） | 现状（`d80a44cca5` 之后） |
|---|---|---|
| 租户层写侧 | INSERT 列清单不含 pool ⇒ `NULL` | `writeLedgerWithBalanceDetail` 打标 `subscription_quota` / `granted` / `purchased` |
| 组织 / 用户层写侧 | `writeOrgLedger` / `writeUserLedger` 写 `org_wallet` / `user_wallet` | 同名标签，字面量传入 |
| 重放读侧谓词 | `AND pool IS NULL` | `AND (pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))` |

两侧是**配套改的**：写侧一旦打标，读侧若仍是 `pool IS NULL`，新的租户行就从重放计数里消失 ⇒ 重试请求被重复扣费。现状读侧靠**排除法**认租户行，其正确性依赖一条没有任何测试钉住的不变量：**租户池标签不得落入排除集、组织/用户层标签必须全部在排除集里**。既有测试 `TestIdempotencyQueryPoolScopeIsAligned` 只钉谓词字面量；真库重放测试在无库环境不跑。

**修正**：① §二 行锚重钉到现状 `maas/deduct_credits.go:106#lookupChargedRequest`，历史 SQL 保留并标注为 12-04 形态；② `maas/idem_pool_scope_test.go` 追加 `TestIdempotencyReplayPoolExclusionMatchesRequestConsumeWrites`——用 `go/ast` 从源码里分别解析出「排除集」「全部 `CreditPool` 常量」「每个 `consume`/`request` 写入的 pool 实参」再比对（不重抄字面量；无法解析的实参形态直接判错，新增写入口绕不过）。读数 PASS；变异自证 3/3 当场红：租户常量改成 `user_wallet`（红 3）／用户层写入标签改成 `user_wallet_x`（红 1）／排除集漏掉 `user_wallet`（红 1）；前两臂只改写侧，旧钉测保持绿 ⇒ 新门的牙独立。还原后复绿。

### 8.3 已查、未发现问题的项（如实登记，避免下轮重查）

- **版本戳被提交进 main**（`46dcde9c3` 等）：近 30 天 main 上有 37 笔提交在更新 `version.json`，是长期并行的既有做法；仓内戳天然是「上一次发布」的值，部署引擎每次重新 bump。**非缺陷。**
- **211 切流门 `dd_slot_matches`**：12-05 00:18 的 211 部署（seq 3408）日志实证同步腿（零写）→ 登录验证 200 → 切流 → 公网版本身份 OK，位置关系与设计一致，切流门正向路径放行；其后 seq 3409 的部署同样完成切流（在役版本已更新，未逐行取证）。⚠️ 23:47 的 seq 3406 不含该门（切流门随其后的合流才进 main）。反向拒绝路径仍只有离线门覆盖。
- **`feat(lite)` 对共享路径的改动**：`provider` 三处兜底入口只在 PG 不可用时才问兜底；`main.go` 接线在 full 形态下 `liteCatalog` 恒为 nil 指针 ⇒ PG 形态零行为变化。
- **maas 计费重构（L333）**：`lookupChargedRequest` 的锁键与幂等 SQL，与 `deduct_credits.go`（单层同步路径）被删除的内联块**逐字一致**（对拍 `d80a44cca5^`）。⚠️ 订正：这句只对单层路径成立——三层路径原来的 `AND pool IS NULL` 是被**泛化**而不是原样搬家，见发现 5。**生产验证仍是开放项**：共用库自今晚部署起**零计费流量**（ledger 无新增行）⇒ 被动观察无证据；本地无带 schema 的测试库 ⇒ 真库跑一遍未能执行。

### 8.4 遗留项现状（截至 2026-12-05 01:3x）

| 来源 | 项 | 现状 |
|---|---|---|
| §五 #5 | 154/245 跑 `TestDeductThreeTier` | ✅ 结构上收口：测试现在拒绝非 `_test` 库；要在真库验证请指向一次性 `*_test` 库 |
| §五 #6 | 轮换 211 admin 口令 | ⏳ **仍未轮换**（owner）：改 `~/.llm-gateway-211.env` 后跑一次部署即可让 env 与 `users` 重新一致 |
| L328 ⑧ | 清理 211 `test-tenant-*` 夹具 | ⏳ 原样未清（owner）：106 租户 / 95 组织 / 101 用户 / 95 组织钱包 / 101 租户钱包 / 88 用户钱包 / 761 ledger 行 |
| 交接清单 | stash@{0} 丢弃、8 语种 `systemCategory` 死键 | ✅ 已由 L331 轮执行（清单已过时） |
| L333 §六 | 三层 pool 标注生产核对 | ⏳ 待真实计费流量（见 8.3） |
| 本轮 | 库连接串仍作 psql 首参（库凭据在 argv） | 登记待办：部署脚本系统性形态，需统一改 libpq 连接口径 |
| 本轮 | 211 引擎 `dd_pg_super_auth` 的 `docker exec -e PGPASSWORD=` 进 argv | 登记待办：与既有 `pg_probe_container` 同款，涉及两处真机验证过的函数 |
| 本轮 | `balance_precheck_test.go` 的 `setupTestDB` 同样无库名守卫（有自清理） | 登记待裁 |
| 本轮 | 登记册门余 1 红：`scripts/tools/migration_sha_ledger_gen.py` 无调用方 | 属他车道，登记不代改 |
| 本轮 | 审计档 §二 行锚越界 ＋ 重放排除集不变量无测试钉住 | ✅ 已修（发现 5）：行锚重钉 ＋ 源码级不变量门（变异 3/3） |

### 8.5 本轮操作失误（如实登记）

- 一条查看 `.env.local` 键名的命令脱敏正则失效，把本地回环测试库（`127.0.0.1` 上低权限账号）的 DSN 整行打进了会话输出。风险低（本机回环、测试凭据），但属操作失误；后续命令不再回显。

### 8.6 收尾补记（2026-12-05 03:1x–03:4x，交接后复核）

交接之后对三台环境做了只读复核，并用复核读数反过来校验 §八 的自述。结果是一条自述被证伪、一条遗留项被收掉一半。

**① 订正：154 的 3236 跑的已经是加固腿，不是旧腿。**

AGENTS.md L344 块 ⑤ 与 HTML 总结都写过「并行车用旧同步腿部署 3236（日志文案『远端 pgcrypto 更新 users.password_hash』）」，并据此把 3237 称作「加固腿实战」。三路证据都否定前半句：

- **部署日志直证**：`/private/tmp/deploy-154-critique-1205.log`（02:40:11，3233-8b69d5ef → 3236-7cd6de16）第 176–177 行打的是加固腿文案「远端核对 admin 口令 (env ↔ users.password_hash；已一致 ⇒ 零写)」「admin 口令已与 env 一致（零写…）」。245 的 `deploy-245-critique-1205.log`（02:52，3232 → 3238）同样。
- **树内容**：`git show 7cd6de16:scripts/ops/sync-admin-password-from-env.sh` 含加固腿（`574a3161c` 是它的祖先），旧文案计数 0。
- **库读数**：共用库 `users.admin.updated_at = 2026-12-05 01:45:27.653755+08`，与 154 发布目录 `3233-8b69d5ef` 的 mtime（01:45:30）差 3 秒；此后 02:40（3236）、02:48（3237）、02:52（3238）、02:58（3239）四次部署都没有再动这一行。

⇒ 旧腿的最后一次无条件写是 **3233**，加固腿在共用库上的首次实战是 **3236（02:40）**，不是 3237。「同日新旧两代在役对照」成立，分界在 3233 → 3236。归因边界：3233 的部署日志本机未留存，「3233 用旧腿」依据的是时间吻合＋树 `8b69d5ef` 不含加固腿，不是日志直证。

**② 修正：同步腿的库连接串不再作 psql 首参（发现 1 留下的另一半）。**

旧形态 `psql <连接串> …` ⇒ 连接串连同库口令在目标机 `ps` 的 argv 里；§8.2 发现 1 只收掉了管理员口令那一半，§8.4 把另一半登记成待办。现在把 URI 拆成 libpq 环境变量（`PGHOST / PGPORT / PGDATABASE / PGUSER / PGPASSWORD / PGSSLMODE…`）交给子进程，argv 只剩 `psql -X -w -v ON_ERROR_STOP=1 -At -f -`。

- **语义与 URI 形态一致**：URI 里写了的分量覆盖同名 `PG*`；没写的分量不动环境（libpq 原本的优先级就是连接串 > 环境变量 > 默认值，`.pgpass` 仍可用）。
- **环境变量名用显式映射表（29 项），不按「PG + 参数名大写」推**：规则有两个例外（`dbname→PGDATABASE`、`application_name→PGAPPNAME`）。这个坑是门先行当场抓到的——首版按规则推 ⇒ `PGDATABASE` 没设；而生产库**库名恰好等于用户名**（都是 `llm_gateway`）⇒ psql 默认连「与用户同名的库」⇒ 功能上照样连得上，只有按显式变量名比对的断言钉得住它。
- **不猜形态**：非 URI / 端口非法 ⇒ 调用 psql 之前点名失败，不退回旧形态；没有环境变量可表达的查询参数（`fallback_application_name` 等）⇒ 打一行提示、不中断。
- **门先行**：`tests/sync_admin_password_from_env_test.sh` 把原来那条「边界：连接串仍作首参」翻成负控，让桩 psql 记录 `PG*` 环境，真库腿改用 `docker exec -e NAME`（不带值＝从环境取）把环境转交进容器 ⇒ 真库腿连库走的就是环境变量口径。读数：对**未改的旧脚本 58 通过 / 26 失败（真库腿 RAN）** ⇒ 改后 **84 / 0（真库腿 RAN）**。
- **变异自证 8/8 当场红**：M1 argv 退回首参（红 6）／M2 库口令不解码（红 2）／M3 去 `-w`（红 1）／M4 `+` 当空格（红 1）／M5 脱敏清单不含库口令（红 1）／M6 按规则推变量名（红 3）／M7 静默丢参数（红 1）／M8 子进程不继承环境（红 20）。第一版 M7 是语法坏掉的非法变异（红 50），换成可编译的 M7b 重做。还原后复绿 84/0。
- **libpq 行为实测**（一次性 postgres:15 容器）：URI 里的未知参数 libpq 报 `invalid URI query parameter`；查询串里的 `+` 不当空格（⇒ 用 `unquote` 而非 `parse_qsl`）；`docker exec -e NAME` 不带值可从环境转交。
- **真机只读验证**：把改后的脚本 scp 到 154 / 245，抽出其中**同一个** `pg_env_from_url` 跑只读查询（不执行同步主体、不写库）。两台都交出 6 个 `PG*`、`psql EXIT=0`（154＝psql 15.18、245＝psql 13.23；两台都没有残留的 `PG*` 环境变量）；临时件已删。
- **在役边界**：新口径要等下一次 154/245 部署才在同步腿里真跑；本轮没有为了验证它再部署。

**③ 三端在役复核（03:15，只读）**

| 环境 | 在役 | healthz | 备注 |
|---|---|---|---|
| 211 | `3414-e3af69c1`（槽 a @8781，nginx upstream 8781） | 公网 200 | `users.admin.updated_at` 仍 `2026-12-04 04:37:32` ⇒ 未轮换 |
| 154 | `3237-e3af69c1`（活跃 8782） | 200 | 公网 `/api/system/version` 同值 |
| 245 | `3239-e3af69c1`（活跃 8782） | 200 | |

**④ 三层 pool 生产核对：仍无流量可核。**

共用库 `credit_ledger_with_current_month`（会话强制只读）：`entry_type='consume' AND ref_type='request'` 仍只有 11-26 的 2 行（均 `pool='granted'`），12-04 起零新增；hot 0 / 分区 2 / 视图 2。重放谓词 `(pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))` 对这 2 行命中 2、排除 0、意外取值 0——但这 2 行早于 L333 重构，**不能当作「重构后写侧打标」的证据**。211 的 761 行仍是 12-03 的夹具（NULL 255 / org_wallet 255 / user_wallet 251），同样不是生产流量。

**⑤ 凭据进 argv 的剩余位置（逐处清点，本轮未改，待 owner）**

| 位置 | 处数 | 说明 |
|---|---|---|
| `scripts/deploy-seamless-docker.sh` 的 `docker exec … -e PGPASSWORD=<值>` | 8 处 / 6 个函数 | 211 引擎：`pg_probe_container`、`pg_gateway_db_state`（2）、`pg_as_super`、`dd_verify_candidate_fn_deps`（2）、`dd_pg_super_auth`、`dd_pg_run_sql`。候选配方＝`PGPASSWORD=… docker exec -e PGPASSWORD …`（不带值），同一招已在本轮真库腿里用过；改它要更新离线桩并重做 211 真机验证 |
| `scripts/deploy-three-tier.sh` 的 `psql "$DATABASE_URL"` | 12 处 | 12-03 的一次性迁移部署脚本，`scripts/`、`tests/`、`Makefile` 里没有调用方（仅文档提及） |
| `scripts/ops/verify-154-full.sh`、`verify-245-full.sh`、`analyze-partition-stats.sh`、`verify-ops-data-plane.sh` 的 `psql "$DB"` | 各 1–3 处 | 运维核对脚本，不在部署路径上 |
| `scripts/deploy-local.sh`、`deploy-local-lib.sh` 的 `docker exec … -e PGPASSWORD=<值>` | 3 ＋ 2 处 | 本机开发部署 |

**⑥ 遗留项现状更新（相对 §8.4）**

| 项 | 现状 |
|---|---|
| 轮换 211 admin 口令 | ⏳ 仍未轮换（owner）：`~/.llm-gateway-211.env` mtime 仍是 12-04 04:37:33 |
| 清理 211 `test-tenant-*` 夹具 | ⏳ 原样未清（owner）：03:16 复核 106 / 95 / 101 / 101 / 95 / 88 / 761，与 §8.4 一致 |
| 三层 pool 标注生产核对 | ⏳ 仍待真实计费流量（见 ④） |
| 库连接串作 psql 首参 | ✅ 同步腿已修（见 ②）；其余位置见 ⑤ |
| 211 引擎 `docker exec -e PGPASSWORD=` | ⏳ 清点为 8 处 / 6 个函数（见 ⑤），待 owner |
| `balance_precheck_test.go` 无库名守卫、登记册门余 1 红 | ⏳ 未变 |

### 8.7 真库实证补强（2026-12-05 12:2x–13:3x，owner 授权的替代路径）

生产核对在 12:28 复查仍零计费流量（consume/request 仍只有 11-26 的 2 行 `granted`，12-04 起零新增）⇒ 被动观察继续无证据。按「一次性 `*_test` 库真库实证」的替代路径补强：起一次性 citus+vector PG17 容器（仓内既有镜像 `registry.kxpms.cn/kx-citus-pg17:13.3.0-vector-arm64`），把真 schema 灌进去，把 maas 包全部真库判据真跑一遍，然后**读回测试真实写出的行**。容器用后即删，生产零接触。

**① 全部 11 条真库判据 PASS（一条命令、各自的专用库）**

`TEST_MAAS_CHARGE_IDEMPOTENCY_DATABASE_URL`（指向空库 `*_test`）＋ `TEST_MAAS_BILLS_DATABASE_URL` ＋ `TEST_MAAS_BUDGET_GATE_DATABASE_URL` 三个 DSN 同发 ⇒ **PASS=11 / SKIP=0 / FAIL=0**（退出码 0）。此前它们在本地全是恒 SKIP；§8.3 登记的「本地无带 schema 的测试库 ⇒ 真库跑一遍未能执行」这个未验边界就此消掉。

**② 三层 pool 的行级实证（L333 重构的写侧打标 + 读侧排除法，真 PG 上成立）**

`TestDeductThreeTier_*` 九条判据在真库上写出的行（读回 `credit_ledger_hot`）：

| pool | 行数 | 含义 |
|---|---|---|
| `subscription_quota` / `granted` / `purchased` | 1 / 1 / 35 | 租户层（有订阅时拆 quota→granted→purchased；无订阅行时整笔落 purchased） |
| `org_wallet` | 35 | 组织层 |
| `user_wallet` | 34 | 用户层（无钱包租户少一行 = 优雅降级） |

**重放谓词的读回**（对幂等请求 `test-req-idempotent-*`）：租户层合计 `-200`＝首扣金额，组织/用户层 `-400` 被 `(pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))` 正确排除——`lookupChargedRequest` 的幂等语义在真实行上成立（首扣 200、重放读回 200，九条判据里的幂等臂全绿）。带订阅路径的 `TestAsyncDeductCredits_PoolBalancesAndReplay_RealDB` 更进一步钉住精确拆分 `{subscription_quota:-2, granted:-3, purchased:-4}` 与「并发重放两次都返回 9」。

**③ schema 重建配方（一次性库，已验证可复现）**

生产基线 `deploy/sql/schemas/baseline/{00,01}.sql` 在 citus 镜像上**零错误**灌入（官方 `postgres:17` 镜像灌不进：`vector`/`columnar` 扩展缺失）。基线之后按序补：installer 的 `session_turns_hot_bootstrap.sql`、迁移 `707/640/733/650/656/658/885/890/389/913/935/996`，再跑网关自己的启动链（`db.Open → ApplyMigrations → EnsureMaasSchema`）收敛余下部分。三个坑：`02-seed.sql` 必须灌（`maas_settings` 缺行 ⇒ `GetSettings` no-rows ⇒ 计费门假失败）；预算门要求 `cents_per_credit=2`（基线种子 0.01 ⇒ spent 永远不够超限）；backfill 门要求**空库**（另起第二个库）。`*_test` 库里残留的 `test-tenant-*` 行是并发判据的已知只建不删行为，落在一次性库里＝无影响。

**④ 遗留项现状更新（相对 §8.6 ⑥）**

| 项 | 现状 |
|---|---|
| 三层 pool 标注生产核对 | ✅ **结构面收口**（本节 ②：写侧打标与读侧排除法在真 PG 上行级实证）；⏳ 生产数据面仍待真实计费流量（12:28 复查仍零行）——第一笔真实扣费出现时跑 §六 的只读 SQL 即可闭环 |
| `balance_precheck_test.go` 无库名守卫 | ⏳ 本节顺带实测：它有自清理（真库跑过后 `billing_precheck_log` 与钱包夹具零残留）；是否补守卫仍待 owner |
| 其余项 | 未变（admin 口令轮换、211 夹具清理仍待 owner） |
