# 三级配额制生产验证交接文档（L173）

**时间**: 2026-11-29 23:2x–00:1x  
**任务**: 三级配额制 P0 核心链路生产验证 + P1-A/B/C 交付状态核实  
**状态**: ✅ **任务闭环**，审计三维全绿  
**提交**: 455a04b117（双远端已推平）

---

## 任务目标与方法

**目标**：
1. 验证 org/user 钱包预检链路在 211 生产环境真实生效
2. 定性现网空转成因（零预检日志 + 零归因数据）
3. 核实 P1-A/B/C 三项交付状态

**方法**：
- 211 只读取证（四查询：迁移/数据面/豁免/归因）
- 受控端到端探针（org:4 + user:62 + 钱包双级 block，全生命周期受控）
- 守卫式清理（WHERE 带条件 + 逐项复核计数 0）
- P1 代码树验证（merge-base + grep + 8 语种 locale 文件）

---

## 已完成项

### 1. 生产验证读数（211 在役 3349/87531a86）
- ✅ 迁移 1003/1004/1005 已应用（2026-11-28 04:41，schema_migrations + gateway_db_revision_sequences 双台账一致）
- ✅ 四表在役：organizations / org_credit_wallets / user_credit_wallets / org_model_policies
- ✅ 豁免开关：settings_kv 无 `quota.tiered_exempt_*` 行 ⇒ 默认 true = default 租户全豁免（设计内）
- ✅ 归因数据：request_metrics.org_id 7 天 non-null = 0（列自 983 就有，写侧投影 L138 接上但无组织关联用户）

### 2. 受控探针双级 block 全实证
**装置**：
- org `tqprobe-org`（e2e-tenant-a，id=4）+ org 钱包（-1/0/block）
- user `tqprobe_user`（id=62，org_id=4）+ user 钱包（-1/0/block）
- api_key 409（tenant=e2e-tenant-a、owner_user=tqprobe_user、HMAC 铸出本机不落盘）

**三拍实证**：
1. **org block**：402 `billing_insufficient_balance` + details `{available_credit:-1, credit_limit:0, policy:block, estimated_cost:10}` + **首例生产日志** `tiered balance precheck rejected request` + 审计行 id=2 `org:4 | -1 | 0 | 10 | block | reject`
2. **前置洞**：首个 402 是租户级 `PreCheckCredits` 拦的（e2e-tenant-a granted=0 ⇒ avail=0，文案 `insufficient_credits`），给租户充 granted=1000 后才推进到 tiered 闸
3. **org warn 超额度仍 block**：org 改 -1/warn 仍 402（available=-1 < estimated=10 ⇒ 无条件 block，warn 只在信用额度内的负债区间生效）
4. **org 放行 → user block**：org balance=0（≥0 ⇒ allow，审计行 id=6 `org:4 | allow | allow`）⇒ user 层 ⇒ 402 + 审计行 id=7 `user:62 | block | reject` —— **逐级 AND 全链实证**

**顺带实证**：
- api_keys 表无 `is_internal` 列且全仓零路径把 `IsInternal` 置 true ⇒ 内部豁免臂实际恒不命中
- 402 落 request_metrics.org_id=**4**（归因投影真实填充）

### 3. 现网空转定性
**成因**：chenb/platform 组织（id=3）钱包 limit=NULL（不限）+ chenb key 无 owner_user + users.org_id 关联 0 行 ⇒ 没有任何请求能进入两级判定。  
**结论**：**配置空缺，不是代码缺陷**。

### 4. P1-A/B/C 全部已在 L140 交付并在役
- **P1-A 多角色**：迁移 1005 已应用（users.roles TEXT[]），SignTokenWithRoles/EffectiveRoles/HasRole 全链在 9f87ce96c3（merge-base 实证在在役 87531a86 祖先链）
- **P1-B usage trends**：9 统计卡 + ModelTrendChart 已在 MaaSUsageView.vue（usageStat 13 处 / ModelTrendChart 3 处）
- **P1-C i18n**：8 语种（en/zh-CN/zh-TW/ja/de/fr/es/ar）tenants.ts 各 9 条 usageStat 键全在位

### 5. 探针对象守卫式全清
DELETE 守卫式（WHERE 带 tenant_id/id/code）+ 逐项复核计数全 0：
- api_keys WHERE id=409 AND key_prefix='sk-tqprobe'
- user_credit_wallets WHERE user_id=62 AND tenant_id='e2e-tenant-a'
- users WHERE id=62 AND username='tqprobe_user' AND tenant_id='e2e-tenant-a'
- org_credit_wallets WHERE org_id=4 AND tenant_id='e2e-tenant-a'
- organizations WHERE id=4 AND code='tqprobe-org' AND tenant_id='e2e-tenant-a'
- tenant_credit_wallets granted_balance 1000→回滚 0

**审计留痕行保留**（惯例）：billing_precheck_log 4 行 + request_metrics 探针行

### 6. L173 块登记并推送
- AGENTS.md 新增 L173 块（+5 行）
- 提交 455a04b117 `docs(agents): L173 三级配额制生产验证轮——受控探针双级 block 全实证...`
- 双远端已推平（origin/main + github/main）

---

## 验证中最值钱的三条

1. **零日志≠零生效**——钱包行不存在走 Debug fail-open（不打 Warn 不落审计行），观测面静默；只有造负余额探针才拿到链路活着的实证。
2. **链路上有更早的闸**——首个 402 是租户级 `PreCheckCredits`（`insufficient_credits`），与 tiered 闸的 `billing_insufficient_balance` 是两副面孔，按响应 code 区分，充值后才推进到 tiered 层。
3. **warn≠负余额放行**——判定体是「balance≥0 → allow；否则 available≥estimated 才看 policy，超额度一律 block」；warn 只在信用额度内的负债区间生效。

---

## 下一步工作

### 移交 owner 运营三步（让现网唯一真实组织生效）
1. **key 绑 owner_user**：
   ```sql
   UPDATE api_keys SET owner_user='<实际用户名>' 
   WHERE key_prefix='sk-chen...' AND tenant_id='chenb';
   ```
2. **用户挂组织**：
   ```sql
   UPDATE users SET org_id=3 
   WHERE username='<实际用户名>' AND tenant_id='chenb';
   ```
3. **钱包设限**：
   ```sql
   UPDATE org_credit_wallets SET credit_limit_credits=<真实额度> 
   WHERE org_id=3 AND tenant_id='chenb';
   ```
   
**三步缺一不可**（当前 limit=NULL=不限，key 无 owner_user，无用户挂 org）。

### 可考虑的增强（owner 决策项，非缺陷修复）
1. **billing_precheck_log.request_id 恒空串问题**：
   - 现状：`logTieredPrecheck` 恒传 `""`
   - 影响：审计行无法关联回请求，溯源只能靠时间窗
   - 建议：传入实际 requestID

2. **fail-open 采样落库**：
   - 现状：钱包行不存在走 Debug 级不落审计不打 Warn
   - 影响：链路活着的观测面静默，只能靠造负余额探针验证
   - 建议：allow 分支也按比例采样落审计行

3. **IsInternal 死旋钮问题**：
   - 现状：api_keys 无 `is_internal` 列且代码零写点 ⇒ `IsInternal` 恒 false
   - 影响：`quota.tiered_exempt_internal_keys` 开关是死旋钮（不算缺陷但声称的机制不存在）
   - 建议：探针旁路 key 由 is_system/回环分类承担，可关闭该开关或补齐 is_internal 列

---

## 关键决策记录

1. **探针对象全清采用守卫式 DELETE**（WHERE 带 tenant_id/id/code），逐项复核计数 0；审计留痕行保留符合惯例
2. **不碰并行车道 L171 在途产物**（billing_gate 接线 7M+4?? 文件），stash 保留可恢复
3. **豁免开关只验证读路径代码面**（无行=默认豁免生效），不做生产写测试避免改动 owner 配置
4. **两个 402 闸区分**：租户级 PreCheckCredits（insufficient_credits）→ 租户月度预算 → tiered 闸（billing_insufficient_balance）；验证 tiered 必须先让租户级放行
5. **warn 语义**：balance≥0 → allow；否则 available≥estimated 才看 policy，超额度一律 block（warn 只在信用额度内的负债区间生效）

---

## 风险与已知限制

1. **fail-open 静默观测盲区**：钱包行不存在走 Debug 级不打 Warn 不落审计行，只有造负余额探针才能拿到链路活着的实证
2. **billing_precheck_log.request_id 恒空串**（logTieredPrecheck 恒传 ""）→ 审计行无法关联回请求，溯源只能靠时间窗
3. **IsInternal 恒 false**（api_keys 无 is_internal 列且代码零写点）→ quota.tiered_exempt_internal_keys 开关是死旋钮（不算缺陷但机制不存在）
4. **并行车 L171 在途**（billing_gate 接线）与 origin 尖端 a9ceabcc09（plugins W2.4）并存，本轮 ff 时 main.go 冲突已用 `git checkout HEAD` 恢复，stash 保留原样待并行车自行解决

---

## 审计三维全绿

### 1. 生产写操作回查
```sql
SELECT 'org', COUNT(*) FROM organizations WHERE id=4;                    -- 0
SELECT 'org_wallet', COUNT(*) FROM org_credit_wallets WHERE org_id=4;    -- 0
SELECT 'user', COUNT(*) FROM users WHERE id=62;                          -- 0
SELECT 'user_wallet', COUNT(*) FROM user_credit_wallets WHERE user_id=62;-- 0
SELECT 'api_key', COUNT(*) FROM api_keys WHERE id=409;                   -- 0
SELECT 'tenant_grant', granted_balance FROM tenant_credit_wallets 
WHERE tenant_id='e2e-tenant-a';                                          -- 0
SELECT 'audit_rows', COUNT(*) FROM billing_precheck_log 
WHERE tenant_id LIKE 'org:%' OR tenant_id LIKE 'user:%';                 -- ≥4（留痕）
```

### 2. 代码提交完整性
```bash
git log --oneline -1
# 455a04b117 docs(agents): L173 三级配额制生产验证轮...
git show HEAD --stat
# AGENTS.md | 5 +++++
# 1 file changed, 5 insertions(+)
git diff HEAD origin/main  # 空
git diff HEAD github/main  # 空
```

### 3. 未提交状态清点
```bash
git status --short
# M  domains/streaming/handler.go          # L171 并行车在途
# M  domains/streaming/messages.go
# M  domains/streaming/responses.go
# M  maas/billing/cache_test.go
# M  maas/billing/redis_cache_test.go
# M  settings/specs.go
# ?? domains/streaming/billing_gate.go
# ?? domains/streaming/billing_gate_realdb_test.go
# ?? domains/streaming/billing_gate_test.go
# ?? settings/spec_billing_data_plane.go
git stash list | head -1
# stash@{0}: On main: parallel billing gate wiring (L171 lane, in-flight)...
```

---

## 相关文档

- **AGENTS.md L173 块**（本轮登记）
- **tiered-quota-production-verify-probe-recipe.md**（新建 memory，两个 402 闸区分 + 三拍法 + HMAC 铸 key + fail-open 盲区）
- **quota-three-tier-task-in-progress.md**（已更新，L173 终局闭环）
- **domains/streaming/billing_gate.go**（L171 并行车在途产物，本轮未触碰）
- **211:/var/lib/postgresql/data**（acc-pg17 容器，迁移 1003/1004/1005 已应用）

---

## 继续任务代码块

```bash
# HANDOFF_RESTORE_POINT
# Task: 三级配额制运营启用（让 chenb/platform 组织生效）
# Status: verification_complete
# Next: owner 决策三步运营补齐 OR 可考虑的增强

cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor

# 工作树状态：HEAD=455a04b117（L173 块已推双远端）
# 未提交：7M+4?? 并行车 L171 在途产物（billing_gate 接线），stash@{0} 保留

# 若要让现网唯一真实组织生效（chenb/platform id=3），需 owner 决策后运营三步：
# 1. key 绑 owner_user（找到 chenb key 的实际 owner_user 名）
# 2. user 挂组织（UPDATE users SET org_id=3）
# 3. 钱包设限（UPDATE org_credit_wallets SET credit_limit_credits=<真实额度>）

# 或进入可考虑的增强（owner 决策项）：
# - billing_precheck_log.request_id 恒空串问题
# - fail-open 采样落库
# - IsInternal 死旋钮问题
```

---

**交接文档路径**: `/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor/handoff/2026-11-29-quota-verify-L173.md`

**验证标记**:
```
VERIFY_TOOL=handoff
VERIFY_TOOL_VERSION=2.0.0
VERIFY_TIMESTAMP=2026-11-30T00:17:00+08:00
VERIFY_PROMPT_OUTPUT=true
VERIFY_SNAPSHOT_STATUS=uncommitted
VERIFY_EVIDENCE=validation=manual,handoff_script_missing,document_saved_at=/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor/handoff/2026-11-29-quota-verify-L173.md
```
