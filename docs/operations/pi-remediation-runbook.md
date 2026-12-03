# PI 分析结果运维手册

> **2026-12-04 修订**：本手册初版（同日早些时候）对三处事实的描述与代码/生产数据不符，
> 本版逐条订正（订正依据见 §九）：
> ① `rule_adjustment` 实际上**从不**承载运维动作（`credential_demote`/`disable_node`
> 是 LLM 写在 `suggested_fix` **散文**里的词，结构化字段里从未出现过——211 生产 30 天
> 76 条结果 100% 为 JSON null）。运维动作的结构化通道是 **`ops_actions`**（本轮新增）。
> ② 节点禁用的真实 API 是 `PATCH /api/admin/providers/{id}/enable`（需 `X-Confirm: yes`
> 头 + `reason` 体），它改的是该 provider 下**全部凭据**的 `credentials.manual_disabled`
> 并同步 URSM v2 —— 不是改 `providers.enabled`。
> ③ 手册新增「一键应用运维动作」端点（`apply-ops` / `revert-ops`）与自动应用开关
> （默认关）的说明。

## 一、概览

**PI（Prompt Injection）分析管线**在 211 生产环境已全开，能够：
- 自动分析 `request_failed` 和 `output_guard_blocked` 错误
- 产出三类建议：`rule_adjustment`（**仅限** PI 检测规则调整）、`suggested_fix`（分受众散文）、
  `analysis_details.fix_plan.ops_actions`（**运维面动作**，2026-12-04 起结构化产出）
- 应用方式三档：
  - **规则类**（disable_rule/adjust_severity/update_pattern）⇒ 管理面 `apply`（置信度 ≥0.80）
  - **运维类**（credential_demote/disable_node）⇒ 管理面 `apply-ops`（置信度 ≥0.90）
  - **自动应用** ⇒ 后台 worker（**默认关**，见 §3.4）

---

## 二、巡检流程

### 2.1 查询待处理的 PI 建议

```sql
-- 查询最近 24 小时内 PI 分析产出的建议（尚未应用）
SELECT
  q.id,
  q.error_type,
  q.request_id,
  q.created_at,
  r.root_cause,
  r.error_category,
  r.suggested_fix,
  -- 运维面动作（结构化；2026-12-04 起产出。null/[] = 模型没给 = 无可执行动作）
  COALESCE(r.analysis_details->'fix_plan'->'ops_actions','[]'::jsonb)::text AS ops_actions,
  -- 规则类建议（仅当模型要改 PI 检测规则时非 null）
  r.rule_adjustment::text AS rule_adj,
  r.confidence_score,
  -- 运维动作是否已应用（apply-ops 写入）
  COALESCE(r.metadata->'ops_remediation'->>'applied','false') AS ops_applied,
  r.auto_applied AS rules_applied
FROM error_analysis_queue q
JOIN error_analysis_results r ON r.queue_id = q.id
WHERE q.created_at >= NOW() - INTERVAL '24 hours'
  AND (r.rule_adjustment IS NOT NULL
       OR jsonb_typeof(r.analysis_details->'fix_plan'->'ops_actions') = 'array'
          AND jsonb_array_length(r.analysis_details->'fix_plan'->'ops_actions') > 0
       OR r.suggested_fix IS NOT NULL)
ORDER BY r.confidence_score DESC, q.created_at DESC;
```

**执行方式**：
```bash
ssh 211 "docker exec -i acc-pg17 psql -U postgres -d llm_gateway" < query.sql
```

### 2.2 解读建议字段（订正版）

| 字段 | 承载内容 | 可执行性 |
|------|---------|---------|
| `rule_adjustment` JSONB | **仅限** PI 检测规则动作：`{"action":"disable_rule\|adjust_severity\|update_pattern","rule_name":...}`（提示词契约 + ApplyFix 白名单双闸） | 规则类 `apply`，置信度 ≥0.80 |
| `analysis_details.fix_plan.ops_actions` JSONB 数组 | **运维面动作**：`[{"action":"credential_demote","credential_id":N,"recover_after_hours":H,"reason":...}]` 或 `{"action":"disable_node","provider_id":N,"reason":...}` | 运维类 `apply-ops`，置信度 ≥0.90 |
| `suggested_fix` TEXT | 分受众散文（客户端侧/运维侧）。⚠️ 初版手册把这里的 `credential_demote` 等词当成了结构化建议——它们只是 LLM 的**文字描述**，不可机读 | 人工阅读执行 |
| `metadata.ops_remediation` JSONB | `apply-ops` 写入的应用状态：`{"applied":true,"applied_at":...,"applied_by":...,"records":[...旧值快照...]}` | revert-ops 按快照回滚 |

> ★ 2026-12-04 之前入库的历史结果 `ops_actions` 全部为空（该通道当时不存在）——
> 对它们调 `apply-ops` 会得到 422「this result has no ops_actions」，这是预期行为。

---

## 三、执行操作（按类型分档）

### 3.1 凭据降级（`credential_demote`）

**场景**：某凭据持续 429/配额耗尽且证据充分（单点偶发不该降级）

**推荐：管理面一键应用（自带快照回滚）**
```bash
# 铸管理员 JWT（如密码失效）
ssh 211 'docker exec llm-gateway-211-b /opt/llm-gateway-go/bin/llm-gateway-go \
  mint-jwt --user-id 1 --tenant default --role super_admin --ttl 1h'

# 一键应用该条结果的运维动作（后端校验置信度 ≥0.90、目标存在、幂等）
curl -X POST "http://192.168.31.211:8783/api/admin/pi-analysis/results/<queue_id>/apply-ops" \
  -H "Authorization: Bearer <JWT>"

# 回滚（按快照逐字段恢复旧状态）
curl -X POST "http://192.168.31.211:8783/api/admin/pi-analysis/results/<queue_id>/revert-ops" \
  -H "Authorization: Bearer <JWT>"
```

**或：既有手工端点**
```bash
curl -X POST http://192.168.31.211:8783/api/credentials/demote \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -d '{"credential_id": 456, "reason": "PI 分析引用的原因", "recover_after_hours": 2}'
```

**验证**（订正：`credentials` 表**没有** `demoted_at` / `demotion_reason` 两列；但**有** `status` 列，
另有 `health_status` / `lifecycle_status`；demote 实际写的是 `availability_state`）：
```sql
SELECT id, availability_state, availability_recover_at,
       state_reason_code, state_reason_detail, state_updated_at
FROM credentials
WHERE id = 456;
```
> 降级语义 = `availability_state='cooling'` + `availability_recover_at`（默认 2h 到点自愈，
> apply-ops 通道按建议夹取 1..72h）。路由候选实时读该状态 ⇒ 无需清缓存。

### 3.2 节点禁用（`disable_node`）

**⚠️ 订正**：真实端点是 `PATCH /api/admin/providers/{id}/enable`（不是 `/api/admin/providers/{id}`）。
它做的事比「改一个布尔列」重得多：
- 把该 provider 下**所有凭据**的 `manual_disabled` 置 true/false
- 同步 URSM v2 的 manual_hold（Redis 运行态标记）
- 逐凭据失效路由候选缓存
- 必须带 `X-Confirm: yes` 头 + `reason` 请求体

**API 调用**：
```bash
# 禁用（⚠️ X-Confirm 必填；reason 必填；Idempotency-Key 可选防重复）
curl -X PATCH http://192.168.31.211:8783/api/admin/providers/123/enable \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -H "X-Confirm: yes" \
  -d '{"enabled": false, "reason": "PI 分析：通道持续熔断"}'

# 重新启用
curl -X PATCH http://192.168.31.211:8783/api/admin/providers/123/enable \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -H "X-Confirm: yes" \
  -d '{"enabled": true, "reason": "上游恢复"}'
```

**验证**（订正：禁用状态在 `credentials.manual_disabled`，不在 `providers.enabled`）：
```sql
SELECT id, enabled FROM providers WHERE id = 123;

SELECT id, provider_id, manual_disabled, updated_at,
       last_probe_at, consecutive_failures
FROM credentials WHERE provider_id = 123 ORDER BY id;
```
> ★ 2026-12-04 订正：原 `providers` 查询带 `manual_disabled, last_probe_at, consecutive_failures` 三列，
> 但 `sql/objects/tables/providers.sql` 只有 `id`(:6) / `enabled`(:21) / `manual_disabled`(:27)，
> **没有** `last_probe_at` / `consecutive_failures`（这两列在 `credentials.sql`:67 / :29）⇒ 原 SQL 会直接
> 报 `column "last_probe_at" does not exist`。另：`admin/node_operations.go:456` 写的是
> `UPDATE credentials SET manual_disabled = $1 …`，**从不写 `providers.manual_disabled`** ⇒ 已从查询中移除。

> ★ 为什么 `disable_node` **不会被自动应用**（apply-ops 会跳过它并记日志）：
> 完整禁用语义（全部凭据 + URSM v2 同步）只有上述手工端点才有；自动通道只写得到
> PG 那一列，自动执行会留下「PG 说禁用 / URSM 说可用」的分裂态。这条动作**永远走人工**。

### 3.3 规则类调整（`rule_adjustment`）

**场景**：模型建议改 PI 检测规则（disable_rule / adjust_severity / update_pattern）

**API 调用**：
```bash
# 应用（置信度 ≥0.80；规则必须真实存在；正则必须编译通过）
curl -X POST "http://192.168.31.211:8783/api/admin/pi-analysis/results/<queue_id>/apply" \
  -H "Authorization: Bearer <JWT>"

# 回滚（按 applied_actions 旧值快照恢复）
curl -X POST "http://192.168.31.211:8783/api/admin/pi-analysis/results/<queue_id>/revert" \
  -H "Authorization: Bearer <JWT>"
```

**3.3b 配置类建议（`fix_plan.config_changes` / `manual_steps`）**

⚠️ **必须人工审批**：配置变更影响全局。模型给的是**文字建议**（target/current/proposed），
没有对应的执行 API —— 在测试环境验证后，通过对应配置端点（如 `PUT /api/billing/configs/{id}`）人工应用。

### 3.4 自动应用（**默认关**，owner 显式打开）

> **2026-12-04 状态更新**：owner 已授权打开。211 生产 `settings_kv` 现值
> `pi_analysis.ops_auto_apply_enabled = true`（`updated_by='owner-authorized-via-zcode'`，
> 审计行 settings_audit id=59）。worker 每 tick 热读该键（`StoreDB.Get` 无缓存
> 直查 settings_kv），改值即生效、无需重启。要关回：同一键 UPDATE 为 `'false'`。

后台 worker 每轮按 `confidence_score DESC` 取高置信度结果自动执行 `credential_demote`：
- 开关：settings `pi_analysis.ops_auto_apply_enabled`（默认 **false**，Dangerous 级）
- 置信度：`pi_analysis.ops_auto_apply_min_confidence`（默认 0.90，**只能调高不能调低**）
- 单轮上限：`pi_analysis.ops_auto_apply_max_per_round`（默认 3，硬顶 10）
- 轮询间隔：`pi_analysis.ops_auto_apply_interval_minutes`（默认 5）
- `disable_node` 不会被自动执行（见 §3.2 ★）
- `applied_by='auto'`，留痕与手工 apply-ops 同一位置（`metadata.ops_remediation`），revert-ops 同样可回滚
- **只对带结构化 `ops_actions` 的结果生效**：2026-12-04 之前的历史结果建议都在
  `suggested_fix` 散文里（`ops_actions` 从未存在）⇒ 自动执行器对存量 29 条
  高置信度结果无事可做（设计正确：无结构化动作不执行）；部署后新产生的分析
  才会带 `ops_actions`

---

## 四、标记建议为「已应用」

**规则类 / 运维类都由端点自动写账本，不需要手工 UPDATE**：
- `apply` / `revert` ⇒ 写 `auto_applied/applied_at/applied_by/applied_actions`
- `apply-ops` / `revert-ops` ⇒ 写 `metadata.ops_remediation`

若确实绕过端点手工执行了操作（例如直接 curl 旧端点），补账写法（订正初版的列名与语法错误）：
```sql
-- 运维动作：写 metadata.ops_remediation（不要动 auto_applied——那是规则类的账本）
UPDATE error_analysis_results
SET metadata = jsonb_set(COALESCE(metadata,'{}'::jsonb), '{ops_remediation}',
  jsonb_build_object(
    'applied', true,
    'applied_at', NOW(),
    'applied_by', 'ops:your-name',
    'records', jsonb_build_array(jsonb_build_object(
      'action','credential_demote','target','credential:456',
      'old', jsonb_build_object('availability_state','ready'),
      'new', jsonb_build_object('availability_state','cooling'),
      'reason','手工降级（无快照回滚）')))
  )
WHERE queue_id = <queue_id>;
```
> ⚠️ 手工补账没有旧值快照 ⇒ **revert-ops 无法回滚它**。能用端点就用端点。

---

## 五、监控指标

### 5.1 PI 分析覆盖率

```sql
SELECT
  q.error_type,
  COUNT(*) AS analyzed,
  COUNT(*) FILTER (WHERE r.rule_adjustment IS NOT NULL) AS has_rule_adj,
  COUNT(*) FILTER (WHERE jsonb_typeof(r.analysis_details->'fix_plan'->'ops_actions')='array'
                   AND jsonb_array_length(r.analysis_details->'fix_plan'->'ops_actions')>0) AS has_ops_actions
FROM error_analysis_queue q
JOIN error_analysis_results r ON r.queue_id = q.id
WHERE q.created_at >= NOW() - INTERVAL '24 hours'
GROUP BY q.error_type;
```

### 5.2 建议执行率

```sql
SELECT
  COUNT(*) FILTER (WHERE r.auto_applied = false
                    AND COALESCE(r.metadata->'ops_remediation'->>'applied','false')='false') AS pending,
  COUNT(*) FILTER (WHERE r.auto_applied = true) AS rules_applied,
  COUNT(*) FILTER (WHERE COALESCE(r.metadata->'ops_remediation'->>'applied','false')='true') AS ops_applied,
  ROUND(100.0 * (COUNT(*) FILTER (WHERE r.auto_applied = true
                                   OR COALESCE(r.metadata->'ops_remediation'->>'applied','false')='true')
                 / NULLIF(COUNT(*),0)), 2) AS apply_rate
FROM error_analysis_results r
WHERE created_at >= NOW() - INTERVAL '7 days';
```

---

## 六、已知限制（订正版）

| 错误类型 | PI 能力 | 自动化程度 |
|---------|---------|-----------|
| 供应商429（凭据级） | ✅ 结构化 `credential_demote`（ops_actions） | ✅ apply-ops 一键；或自动（开关默认关） |
| 节点/通道故障 | ✅ 结构化 `disable_node`（ops_actions） | ⚠️ 一键 apply-ops 会**跳过**它——完整禁用语义必须人工走 PATCH enable |
| 格式守卫（tool_json_invalid） | ✅ 分析根因 | ❌ 无 operational API（修复在上游 provider 侧） |
| 断流（ErrStreamTerminated） | ❌ 不进 PI queue | ✅ 代码层 TransientChatRetryPolicy 自动重试 |
| Ingress429 | ❌ 不进 PI queue | ➖ 属边界外（网关自身容量门，非上游故障） |

---

## 七、故障排查

### 7.1 PI 分析没有产出建议

**可能原因**：
1. 错误形态不在覆盖范围（如 ingress 429）
2. 分组窗口内未达阈值（`pi_analysis.request_error_threshold`，默认 5 次）
3. LLM 置信度低（`confidence_score < 0.5`）
4. `LLMGatewayPIErrorCollectorEnabled` / `LLMGatewayPIErrorAnalysisEnabled` 环境变量未开启

**验证**：
```bash
# 检查环境变量
ssh 211 'docker exec llm-gateway-211-b env | grep LLMGatewayPI'

# 检查分析队列
ssh 211 "docker exec acc-pg17 psql -U postgres -d llm_gateway -c '
  SELECT COUNT(*), error_type
  FROM error_analysis_queue
  WHERE created_at >= NOW() - INTERVAL '1 hour'
  GROUP BY error_type;
'"
```

### 7.2 应用运维动作失败

**常见错误**：
- `422 ... below ops floor` ⇒ 置信度 <0.90，建议只读（运维自行判断是否手工执行）
- `422 credential N does not exist` ⇒ 模型幻觉 id，整事务已回滚，无副作用
- `422 ops_actions contains no executable whitelisted action` ⇒ 模型没给动作/给了不认的（note 里计数）
- `409 already applied` ⇒ 已应用过，先 revert-ops 再重做
- `422 all credentials ... already manually disabled` ⇒ 目标早就禁完了，无需重复操作

### 7.3 回滚失败

- `422 revert aborted: N target(s) could not be restored` ⇒ 有目标恢复不了（如凭据已被删除）
  ⇒ **整个回滚事务已回滚**，不会出现半恢复态；先查目标现状再决定手工处置。

---

## 八、联系方式

- **文档维护者**：网关运维团队
- **代码位置**：`domains/promptinjection/`（采集/分析/harvest）、`admin/pi_ops_remediation*.go`（运维执行面）、`admin/pi_analysis_fix_apply.go`（规则执行面）
- **相关 memory**：`tool-json-invalid-211-forensics-2026-12-03.md`

---

## 九、2026-12-04 修订依据（逐条实测）

| 初版说法 | 实测事实 | 证据 |
|---------|---------|------|
| §2.2 `rule_adjustment` 可含 disable_node/credential_demote/config_change | 211 生产 30 天 76 条结果 `rule_adjustment` **100% 是 JSON null**；提示词契约只允许三种 PI 规则动作；ApplyFix 白名单同样只认三种 | SQL 抽查 + `error_analyzer.go` analysisOutputContract + `pi_analysis_fix_apply.go` |
| §3.2 节点禁用 PATCH `/api/admin/providers/123` 且 `{"enabled":false}` 改 providers | 真实端点 `PATCH /api/admin/providers/{id}/enable`，需 `X-Confirm: yes`+`reason`，改的是该 provider 下**全部凭据**的 `manual_disabled` + URSM v2 同步 + 缓存失效 | `admin/node_operations.go#handleNodeToggle` |
| §3.1/§3.2 验证 SQL 查 `status/demoted_at/demotion_reason`、`providers.enabled` | credentials 表无这些列；真实列 = `availability_state/availability_recover_at/state_reason_*`；节点禁用态在 `credentials.manual_disabled` | `sql/objects/tables/credentials.sql` / `providers.sql` |
| §4 手工 UPDATE `applied_actions` 标记已应用 | 规则类与运维类是**两本账**（auto_applied vs metadata.ops_remediation）；手工补账无快照 ⇒ 不可回滚 | `admin/pi_ops_remediation_worker.go` 头注 |
| 「需手工执行」的全部表述 | 新增 apply-ops/revert-ops 一键端点 + 自动应用 worker（默认关） | 本轮交付物 |
