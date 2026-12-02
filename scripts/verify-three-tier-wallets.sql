-- ============================================================
-- 三级钱包扣费系统 - 验证与监控SQL查询集
-- 版本：v2.0
-- 日期：2026-12-02
-- 用途：部署验证、数据一致性检查、监控告警
-- ============================================================

-- ═════════════════════════════════════════════════════════════
-- 第一部分：部署前验证查询（Pre-Deployment Verification）
-- ═════════════════════════════════════════════════════════════

-- 查询1.1：检查迁移1004A是否已执行
-- 预期结果：1 row，version = '1004A'
SELECT version, description, applied_at
FROM schema_migrations
WHERE version = '1004A';

-- 查询1.2：检查每个租户是否都有默认组织
-- 预期结果：0 rows（所有租户都有默认组织）
SELECT 
    t.code as tenant_id,
    COUNT(DISTINCT o.id) FILTER (WHERE o.is_default = true) as default_org_count
FROM tenants t
LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true
GROUP BY t.code
HAVING COUNT(DISTINCT o.id) FILTER (WHERE o.is_default = true) != 1;

-- 查询1.3：检查所有用户是否都有组织
-- 预期结果：0（所有用户都已分配组织）
SELECT COUNT(*) as users_without_org
FROM users
WHERE org_id IS NULL;

-- 查询1.4：检查所有默认组织是否都有钱包
-- 预期结果：0 rows（所有默认组织都有钱包）
SELECT o.id, o.tenant_id, o.code
FROM organizations o
WHERE o.is_default = true
  AND NOT EXISTS (
      SELECT 1 FROM org_credit_wallets w WHERE w.org_id = o.id
  );

-- 查询1.5：检查数据库表是否存在必要的列
-- 预期结果：3 rows（is_default, parent_org_id, path）
SELECT 
    column_name,
    data_type,
    is_nullable
FROM information_schema.columns
WHERE table_name = 'organizations'
  AND column_name IN ('is_default', 'parent_org_id', 'path')
ORDER BY column_name;

-- ═════════════════════════════════════════════════════════════
-- 第二部分：部署后验证查询（Post-Deployment Verification）
-- ═════════════════════════════════════════════════════════════

-- 查询2.1：验证默认组织统计
-- 预期：每个租户恰好一个默认组织
SELECT 
    '默认组织统计' as check_name,
    COUNT(DISTINCT tenant_id) as total_tenants,
    COUNT(*) as total_default_orgs,
    CASE 
        WHEN COUNT(DISTINCT tenant_id) = COUNT(*) THEN 'PASS'
        ELSE 'FAIL'
    END as status
FROM organizations
WHERE is_default = true;

-- 查询2.2：验证用户组织分配
-- 预期：所有用户都有 org_id
SELECT 
    '用户组织分配' as check_name,
    COUNT(*) as total_users,
    COUNT(*) FILTER (WHERE org_id IS NOT NULL) as users_with_org,
    COUNT(*) FILTER (WHERE org_id IS NULL) as users_without_org,
    CASE 
        WHEN COUNT(*) FILTER (WHERE org_id IS NULL) = 0 THEN 'PASS'
        ELSE 'FAIL'
    END as status
FROM users;

-- 查询2.3：验证钱包完整性
-- 预期：三个层级的钱包数量合理
SELECT 
    'tenant_wallets' as wallet_type,
    COUNT(*) as count,
    'PASS' as status
FROM tenant_credit_wallets

UNION ALL

SELECT 
    'org_wallets_total',
    COUNT(*),
    'PASS'
FROM org_credit_wallets

UNION ALL

SELECT 
    'org_wallets_for_default_orgs',
    COUNT(*),
    CASE WHEN COUNT(*) >= (SELECT COUNT(DISTINCT tenant_id) FROM organizations WHERE is_default = true)
         THEN 'PASS' ELSE 'FAIL' END
FROM org_credit_wallets w
INNER JOIN organizations o ON o.id = w.org_id
WHERE o.is_default = true

UNION ALL

SELECT 
    'user_wallets',
    COUNT(*),
    'PASS'
FROM user_credit_wallets;

-- 查询2.4：验证三级扣费是否开始工作（查看最近1小时的 ledger）
-- 预期：如果有请求，应该有三种 pool 的记录
SELECT 
    pool,
    COUNT(*) as entry_count,
    SUM(-amount) FILTER (WHERE entry_type = 'consume') as total_consumed,
    COUNT(DISTINCT tenant_id) as tenant_count,
    MIN(created_at) as earliest_entry,
    MAX(created_at) as latest_entry
FROM credit_ledger_hot
WHERE created_at > NOW() - INTERVAL '1 hour'
  AND entry_type = 'consume'
GROUP BY pool
ORDER BY pool;

-- ═════════════════════════════════════════════════════════════
-- 第三部分：数据一致性检查（Data Consistency Checks）
-- ═════════════════════════════════════════════════════════════

-- 查询3.1：检查三级消费一致性（核心检查）
-- 预期结果：0 rows（三级消费金额一致）
WITH tenant_consume AS (
    SELECT 
        tenant_id, 
        owner_user, 
        SUM(-amount) as total
    FROM credit_ledger_hot
    WHERE entry_type = 'consume' 
      AND pool IN ('purchased', 'granted', 'subscription_quota')
      AND created_at > NOW() - INTERVAL '24 hours'
    GROUP BY tenant_id, owner_user
),
org_consume AS (
    SELECT 
        tenant_id, 
        owner_user, 
        SUM(-amount) as total
    FROM credit_ledger_hot
    WHERE entry_type = 'consume' 
      AND pool = 'org_wallet'
      AND created_at > NOW() - INTERVAL '24 hours'
    GROUP BY tenant_id, owner_user
),
user_consume AS (
    SELECT 
        tenant_id, 
        owner_user, 
        SUM(-amount) as total
    FROM credit_ledger_hot
    WHERE entry_type = 'consume' 
      AND pool = 'user_wallet'
      AND created_at > NOW() - INTERVAL '24 hours'
    GROUP BY tenant_id, owner_user
)
SELECT 
    t.tenant_id,
    t.owner_user,
    t.total as tenant_total,
    COALESCE(o.total, 0) as org_total,
    COALESCE(u.total, 0) as user_total,
    ABS(t.total - COALESCE(o.total, 0)) as tenant_org_diff,
    ABS(t.total - COALESCE(u.total, 0)) as tenant_user_diff,
    CASE 
        WHEN ABS(t.total - COALESCE(o.total, 0)) > 1 OR 
             ABS(t.total - COALESCE(u.total, 0)) > 1
        THEN 'INCONSISTENT'
        ELSE 'OK'
    END as consistency_status
FROM tenant_consume t
LEFT JOIN org_consume o USING (tenant_id, owner_user)
LEFT JOIN user_consume u USING (tenant_id, owner_user)
WHERE ABS(t.total - COALESCE(o.total, 0)) > 1
   OR ABS(t.total - COALESCE(u.total, 0)) > 1
ORDER BY tenant_org_diff DESC, tenant_user_diff DESC
LIMIT 50;

-- 查询3.2：检查钱包余额与 ledger 流水对账
-- 预期结果：差异 < 1% 或绝对值 < 100（允许浮点误差和并发延迟）
WITH tenant_ledger_balance AS (
    SELECT 
        tenant_id,
        COALESCE(SUM(amount), 0) as ledger_balance
    FROM credit_ledger_hot
    WHERE pool IN ('purchased', 'granted', 'subscription_quota')
    GROUP BY tenant_id
)
SELECT 
    w.tenant_id,
    w.balance_credits as wallet_balance,
    l.ledger_balance,
    ABS(w.balance_credits - l.ledger_balance) as diff,
    ROUND(ABS(w.balance_credits - l.ledger_balance)::numeric / NULLIF(w.balance_credits, 0) * 100, 2) as diff_pct,
    CASE 
        WHEN ABS(w.balance_credits - l.ledger_balance) > 100 AND
             ABS(w.balance_credits - l.ledger_balance)::numeric / NULLIF(w.balance_credits, 0) > 0.01
        THEN 'MISMATCH'
        ELSE 'OK'
    END as status
FROM tenant_credit_wallets w
LEFT JOIN tenant_ledger_balance l USING (tenant_id)
WHERE ABS(w.balance_credits - COALESCE(l.ledger_balance, 0)) > 100
ORDER BY diff DESC
LIMIT 20;

-- 查询3.3：检查孤儿数据
-- 预期结果：0 rows（无孤儿数据）

-- 3.3a：用户的 org_id 指向不存在的组织
SELECT 
    'users_with_invalid_org_id' as check_name,
    u.id as user_id,
    u.username,
    u.org_id,
    u.tenant_id
FROM users u
WHERE u.org_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = u.org_id)
LIMIT 10;

-- 3.3b：组织钱包的 org_id 指向不存在的组织
SELECT 
    'org_wallets_with_invalid_org_id' as check_name,
    w.org_id,
    w.tenant_id,
    w.balance_credits
FROM org_credit_wallets w
WHERE NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = w.org_id)
LIMIT 10;

-- 3.3c：用户钱包的 user_id 指向不存在的用户
SELECT 
    'user_wallets_with_invalid_user_id' as check_name,
    w.user_id,
    w.tenant_id,
    w.balance_credits
FROM user_credit_wallets w
WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = w.user_id)
LIMIT 10;

-- ═════════════════════════════════════════════════════════════
-- 第四部分：监控查询（Monitoring Queries）
-- ═════════════════════════════════════════════════════════════

-- 查询4.1：三级钱包余额分布统计
-- 用途：监控各层级余额健康度
SELECT 
    'tenant' as level,
    COUNT(*) as wallet_count,
    AVG(balance_credits) as avg_balance,
    PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY balance_credits) as p50_balance,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY balance_credits) as p95_balance,
    MIN(balance_credits) as min_balance,
    MAX(balance_credits) as max_balance,
    COUNT(*) FILTER (WHERE balance_credits < 0) as negative_count,
    COUNT(*) FILTER (WHERE balance_credits < 1000) as low_balance_count
FROM tenant_credit_wallets

UNION ALL

SELECT 
    'org',
    COUNT(*),
    AVG(balance_credits),
    PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY balance_credits),
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY balance_credits),
    MIN(balance_credits),
    MAX(balance_credits),
    COUNT(*) FILTER (WHERE balance_credits < 0),
    COUNT(*) FILTER (WHERE balance_credits < 1000)
FROM org_credit_wallets

UNION ALL

SELECT 
    'user',
    COUNT(*),
    AVG(balance_credits),
    PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY balance_credits),
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY balance_credits),
    MIN(balance_credits),
    MAX(balance_credits),
    COUNT(*) FILTER (WHERE balance_credits < 0),
    COUNT(*) FILTER (WHERE balance_credits < 1000)
FROM user_credit_wallets;

-- 查询4.2：配额拒绝统计（最近24小时）
-- 用途：监控预检拒绝率
SELECT 
    DATE_TRUNC('hour', created_at) as hour,
    decision,
    policy,
    COUNT(*) as count
FROM billing_precheck_log
WHERE created_at > NOW() - INTERVAL '24 hours'
GROUP BY DATE_TRUNC('hour', created_at), decision, policy
ORDER BY hour DESC, count DESC
LIMIT 100;

-- 查询4.3：三级消费TOP租户（最近24小时）
-- 用途：识别高消费租户
SELECT 
    tenant_id,
    SUM(-amount) FILTER (WHERE pool IN ('purchased','granted','subscription_quota')) as tenant_consumed,
    SUM(-amount) FILTER (WHERE pool = 'org_wallet') as org_consumed,
    SUM(-amount) FILTER (WHERE pool = 'user_wallet') as user_consumed,
    COUNT(DISTINCT ref_id) as request_count,
    COUNT(DISTINCT owner_user) as user_count
FROM credit_ledger_hot
WHERE created_at > NOW() - INTERVAL '24 hours'
  AND entry_type = 'consume'
GROUP BY tenant_id
ORDER BY tenant_consumed DESC
LIMIT 20;

-- 查询4.4：默认组织使用率
-- 用途：监控有多少用户使用默认组织
SELECT 
    '默认组织使用率' as metric_name,
    COUNT(*) FILTER (WHERE o.is_default = true) as users_in_default_org,
    COUNT(*) FILTER (WHERE o.is_default = false) as users_in_custom_org,
    COUNT(*) as total_users,
    ROUND(COUNT(*) FILTER (WHERE o.is_default = true)::numeric / NULLIF(COUNT(*), 0) * 100, 2) as default_org_pct
FROM users u
INNER JOIN organizations o ON o.id = u.org_id;

-- 查询4.5：组织配额使用率TOP10
-- 用途：识别接近配额上限的组织
SELECT 
    o.id as org_id,
    o.tenant_id,
    o.code,
    o.name,
    w.balance_credits,
    w.credit_limit_credits,
    CASE 
        WHEN w.credit_limit_credits IS NULL THEN 'UNLIMITED'
        ELSE ROUND((w.balance_credits::numeric / NULLIF(w.credit_limit_credits, 0)) * 100, 2)::text || '%'
    END as usage_rate,
    CASE 
        WHEN w.credit_limit_credits IS NOT NULL AND w.balance_credits < 0 THEN 'OVER_LIMIT'
        WHEN w.credit_limit_credits IS NOT NULL AND w.balance_credits < w.credit_limit_credits * 0.1 THEN 'CRITICAL'
        WHEN w.credit_limit_credits IS NOT NULL AND w.balance_credits < w.credit_limit_credits * 0.2 THEN 'WARNING'
        ELSE 'OK'
    END as alert_level
FROM organizations o
INNER JOIN org_credit_wallets w ON w.org_id = o.id
WHERE w.credit_limit_credits IS NOT NULL
  AND w.balance_credits < w.credit_limit_credits * 0.3
ORDER BY (w.balance_credits::numeric / NULLIF(w.credit_limit_credits, 0)) ASC
LIMIT 10;

-- ═════════════════════════════════════════════════════════════
-- 第五部分：性能监控查询（Performance Monitoring）
-- ═════════════════════════════════════════════════════════════

-- 查询5.1：扣费操作频率（QPS）
-- 用途：监控系统负载
SELECT 
    DATE_TRUNC('minute', created_at) as minute,
    COUNT(*) FILTER (WHERE pool IN ('purchased','granted','subscription_quota')) as tenant_ops,
    COUNT(*) FILTER (WHERE pool = 'org_wallet') as org_ops,
    COUNT(*) FILTER (WHERE pool = 'user_wallet') as user_ops,
    COUNT(*) as total_ops,
    ROUND(COUNT(*)::numeric / 60, 2) as qps
FROM credit_ledger_hot
WHERE created_at > NOW() - INTERVAL '10 minutes'
  AND entry_type = 'consume'
GROUP BY DATE_TRUNC('minute', created_at)
ORDER BY minute DESC;

-- 查询5.2：锁等待统计
-- 用途：监控锁竞争
SELECT 
    pid,
    usename,
    wait_event_type,
    wait_event,
    state,
    query_start,
    NOW() - query_start as duration,
    LEFT(query, 100) as query_preview
FROM pg_stat_activity
WHERE wait_event_type = 'Lock'
  AND query LIKE '%credit_wallets%'
ORDER BY duration DESC;

-- 查询5.3：长事务监控
-- 用途：识别可能阻塞的事务
SELECT 
    pid,
    usename,
    application_name,
    state,
    xact_start,
    NOW() - xact_start as duration,
    LEFT(query, 100) as query_preview
FROM pg_stat_activity
WHERE state = 'active'
  AND NOW() - xact_start > interval '5 seconds'
  AND query LIKE '%credit_wallets%'
ORDER BY duration DESC;

-- ═════════════════════════════════════════════════════════════
-- 第六部分：故障排查查询（Troubleshooting Queries）
-- ═════════════════════════════════════════════════════════════

-- 查询6.1：查找余额异常的钱包
-- 用途：排查异常扣费
SELECT 
    '组织余额异常' as issue_type,
    o.id::text as wallet_id,
    o.code,
    o.tenant_id,
    w.balance_credits,
    w.credit_limit_credits,
    w.credit_policy,
    CASE 
        WHEN w.balance_credits < -1000000 THEN 'EXTREME_NEGATIVE'
        WHEN w.balance_credits < 0 AND w.credit_limit_credits IS NULL THEN 'UNEXPECTED_NEGATIVE'
        WHEN w.balance_credits > 100000000 THEN 'EXTREME_HIGH'
        ELSE 'OTHER'
    END as anomaly_type
FROM organizations o
INNER JOIN org_credit_wallets w ON w.org_id = o.id
WHERE w.balance_credits < -1000000
   OR (w.balance_credits < 0 AND w.credit_limit_credits IS NULL)
   OR w.balance_credits > 100000000

UNION ALL

SELECT 
    '用户余额异常',
    u.id::text,
    u.username,
    u.tenant_id,
    w.balance_credits,
    w.credit_limit_credits,
    w.credit_policy,
    CASE 
        WHEN w.balance_credits < -1000000 THEN 'EXTREME_NEGATIVE'
        WHEN w.balance_credits < 0 AND w.credit_limit_credits IS NULL THEN 'UNEXPECTED_NEGATIVE'
        WHEN w.balance_credits > 100000000 THEN 'EXTREME_HIGH'
        ELSE 'OTHER'
    END
FROM users u
INNER JOIN user_credit_wallets w ON w.user_id = u.id
WHERE w.balance_credits < -1000000
   OR (w.balance_credits < 0 AND w.credit_limit_credits IS NULL)
   OR w.balance_credits > 100000000
LIMIT 20;

-- 查询6.2：查找特定请求的三级扣费记录
-- 用途：排查单个请求的扣费情况
-- 使用方式：替换 'REQUEST_ID_HERE' 为实际的 request_id
SELECT 
    tenant_id,
    owner_user,
    entry_type,
    amount,
    balance_after,
    pool,
    note,
    created_at,
    CASE pool
        WHEN 'purchased' THEN '租户级'
        WHEN 'granted' THEN '租户级'
        WHEN 'subscription_quota' THEN '租户级'
        WHEN 'org_wallet' THEN '组织级'
        WHEN 'user_wallet' THEN '用户级'
        ELSE '其他'
    END as level
FROM credit_ledger_hot
WHERE ref_id = 'REQUEST_ID_HERE'
ORDER BY created_at, pool;

-- 查询6.3：查找用户的完整消费历史（最近100条）
-- 用途：排查用户扣费问题
-- 使用方式：替换 'USERNAME_HERE' 和 'TENANT_ID_HERE'
SELECT 
    created_at,
    entry_type,
    amount,
    balance_after,
    pool,
    ref_type,
    ref_id,
    note,
    CASE pool
        WHEN 'purchased' THEN '租户级'
        WHEN 'org_wallet' THEN '组织级'
        WHEN 'user_wallet' THEN '用户级'
        ELSE '其他'
    END as level
FROM credit_ledger_hot
WHERE tenant_id = 'TENANT_ID_HERE'
  AND owner_user = 'USERNAME_HERE'
ORDER BY created_at DESC
LIMIT 100;

-- 查询6.4：查找重复扣费（幂等性检查）
-- 用途：排查幂等性问题
SELECT 
    ref_id,
    tenant_id,
    owner_user,
    COUNT(*) as deduction_count,
    SUM(amount) as total_amount,
    STRING_AGG(DISTINCT pool, ', ') as pools,
    MIN(created_at) as first_deduction,
    MAX(created_at) as last_deduction
FROM credit_ledger_hot
WHERE entry_type = 'consume'
  AND ref_type = 'request'
  AND created_at > NOW() - INTERVAL '24 hours'
GROUP BY ref_id, tenant_id, owner_user
HAVING COUNT(*) > 3  -- 正常情况应该是3条（tenant+org+user）
ORDER BY deduction_count DESC
LIMIT 20;

-- ═════════════════════════════════════════════════════════════
-- 第七部分：运维操作查询（Operations Queries）
-- ═════════════════════════════════════════════════════════════

-- 查询7.1：手动为租户创建默认组织
-- 用途：修复缺失的默认组织
-- 使用方式：替换 'TENANT_ID_HERE' 为实际的租户ID
/*
DO $$
DECLARE
    v_tenant_id VARCHAR(64) := 'TENANT_ID_HERE';
    v_org_id INT;
BEGIN
    -- 检查是否已有默认组织
    IF EXISTS (SELECT 1 FROM organizations WHERE tenant_id = v_tenant_id AND is_default = true) THEN
        RAISE NOTICE 'Tenant % already has a default organization', v_tenant_id;
        RETURN;
    END IF;
    
    -- 创建默认组织
    INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
    VALUES (v_tenant_id, 'default', v_tenant_id || '_default_org', true, true)
    RETURNING id INTO v_org_id;
    
    -- 创建组织钱包
    INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy)
    VALUES (v_org_id, v_tenant_id, 0, 'warn');
    
    -- 将该租户下所有 org_id=NULL 的用户分配到默认组织
    UPDATE users SET org_id = v_org_id WHERE tenant_id = v_tenant_id AND org_id IS NULL;
    
    RAISE NOTICE 'Created default organization % for tenant %', v_org_id, v_tenant_id;
END $$;
*/

-- 查询7.2：手动修复三级一致性（慎用！）
-- 用途：修复 ledger 不一致的情况
-- 警告：此操作会修改数据，仅在确认不一致后使用
/*
-- 示例：手动补齐缺失的组织级 ledger 记录
INSERT INTO credit_ledger_hot (tenant_id, owner_user, entry_type, amount, balance_after, ref_type, ref_id, pool, note, created_at)
SELECT 
    tenant_id,
    owner_user,
    'consume',
    -100,  -- 替换为实际金额
    (SELECT balance_credits FROM org_credit_wallets WHERE org_id = 123),  -- 替换为实际 org_id
    'request',
    'REQUEST_ID_HERE',  -- 替换为实际 request_id
    'org_wallet',
    'org_id:123',  -- 替换为实际 org_id
    NOW()
WHERE NOT EXISTS (
    SELECT 1 FROM credit_ledger_hot 
    WHERE ref_id = 'REQUEST_ID_HERE' AND pool = 'org_wallet'
);
*/

-- 查询7.3：清理测试数据
-- 用途：删除测试环境中的测试数据
/*
DELETE FROM credit_ledger_hot WHERE tenant_id LIKE 'test-%';
DELETE FROM user_credit_wallets WHERE tenant_id LIKE 'test-%';
DELETE FROM org_credit_wallets WHERE tenant_id LIKE 'test-%';
DELETE FROM users WHERE tenant_id LIKE 'test-%';
DELETE FROM organizations WHERE tenant_id LIKE 'test-%';
DELETE FROM tenant_credit_wallets WHERE tenant_id LIKE 'test-%';
DELETE FROM tenants WHERE code LIKE 'test-%';
*/

-- ═════════════════════════════════════════════════════════════
-- 使用说明
-- ═════════════════════════════════════════════════════════════

/*
1. 部署前验证：
   - 执行"第一部分"的所有查询
   - 确保所有检查通过

2. 部署后验证：
   - 执行"第二部分"的所有查询
   - 验证三级扣费开始工作

3. 日常监控：
   - 将"第四部分"的查询加入监控系统
   - 建议监控频率：每5分钟

4. 数据一致性检查：
   - 每天执行"第三部分"的查询3.1
   - 如有不一致，立即调查

5. 性能监控：
   - 将"第五部分"的查询加入性能监控
   - 关注锁等待和长事务

6. 故障排查：
   - 根据告警使用"第六部分"的查询
   - 定位问题后使用"第七部分"的操作修复
*/
