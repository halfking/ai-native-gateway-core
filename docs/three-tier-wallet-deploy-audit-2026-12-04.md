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
| 分区表覆盖范围 | ⚠️ 实测仅 `2026-11-26 ~ 2026-12-03`（763 行）。**更早分区若被 DROP，则老 `request_id` 的幂等检查会返回 0 ⇒ 可能重复扣费**。此为既有风险，本轮未改动，登记为待裁决项 |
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

| # | 项 | 性质 | 状态 |
|---|---|---|---|
| 1 | `credit_ledger` 分区表仅覆盖 11-26 起；更早分区若 DROP，老 `request_id` 幂等检查失效 | 既有风险 | 登记待裁决（本轮未改动） |
| 2 | `DD_ADMIN_PASSWORD` 与 `users` 表哈希可漂移 ⇒ 部署门 401 失败 | 环境风险 | 已加诊断；根治（部署前凭据预检）待裁决 |
| 3 | 04:37 admin 密码被更新的来源未在本会话记录中 | 事实缺口 | 需运维确认（可能是并行会话/人工操作） |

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
