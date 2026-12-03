-- ============================================================
-- 迁移 1004B: 强制用户组织归属（三级配额制强约束）
-- 目的：users.org_id 改为 NOT NULL，保证三层结构完整性
-- 日期：2026-12-02
-- 依赖：1004A（默认组织已创建，所有用户已分配）
-- 影响：users.org_id 列约束变更（NULL → NOT NULL）
-- 优先级：P1（可选，建议在代码稳定后执行）
-- ⚠️ 风险等级：中高（生产环境需在维护窗口执行）
-- ============================================================

BEGIN;

-- 锁守卫
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10s';

-- ══════════════════════════════════════════════════════════
-- 步骤1：前置条件验证（严格检查）
-- ══════════════════════════════════════════════════════════

DO $$
DECLARE
    null_count INT;
    missing_default_orgs INT;
BEGIN
    -- 检查1：是否所有用户都已分配组织
    SELECT COUNT(*) INTO null_count FROM users WHERE org_id IS NULL;
    
    IF null_count > 0 THEN
        RAISE EXCEPTION 'Migration 1004B pre-check FAILED: % users have org_id=NULL. Please run migration 1004A first or manually assign these users to organizations.', null_count;
    END IF;
    
    -- 检查2：是否所有租户都有默认组织
    SELECT COUNT(DISTINCT t.code) - COUNT(DISTINCT o.tenant_id)
    INTO missing_default_orgs
    FROM tenants t
    LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true;
    
    IF missing_default_orgs > 0 THEN
        RAISE EXCEPTION 'Migration 1004B pre-check FAILED: % tenants without default organization. Please run migration 1004A first.', missing_default_orgs;
    END IF;
    
    RAISE NOTICE 'Migration 1004B pre-check passed:';
    RAISE NOTICE '  - All users have org_id: YES';
    RAISE NOTICE '  - All tenants have default org: YES';
    RAISE NOTICE '  - Ready to add NOT NULL constraint';
END $$;

-- ══════════════════════════════════════════════════════════
-- 步骤2：添加 NOT NULL 约束
-- ══════════════════════════════════════════════════════════

-- 注意：在 PostgreSQL 11+，添加 NOT NULL 约束会触发全表扫描验证
-- 对于大表（>1M行），建议使用 CHECK 约束替代（更快）：
-- ALTER TABLE users ADD CONSTRAINT users_org_id_not_null CHECK (org_id IS NOT NULL) NOT VALID;
-- ALTER TABLE users VALIDATE CONSTRAINT users_org_id_not_null;
-- 然后转换为真正的 NOT NULL

-- 方案A：直接添加 NOT NULL（适用于中小型表）
ALTER TABLE users 
ALTER COLUMN org_id SET NOT NULL;

-- 如果上述语句因表太大而超时，请改用方案B：
-- 方案B：通过 CHECK 约束（适用于大表）
-- ALTER TABLE users ADD CONSTRAINT users_org_id_not_null CHECK (org_id IS NOT NULL) NOT VALID;
-- COMMIT;
-- BEGIN;
-- ALTER TABLE users VALIDATE CONSTRAINT users_org_id_not_null;
-- -- 验证后，可以手动转换为真正的 NOT NULL（可选）

-- ══════════════════════════════════════════════════════════
-- 步骤3：更新注释
-- ══════════════════════════════════════════════════════════

COMMENT ON COLUMN users.org_id IS
  '所属组织ID（NOT NULL 强约束，三级配额制：租户→组织→用户）；通过 migration 1004A 自动分配到租户的默认组织';

-- ══════════════════════════════════════════════════════════
-- 步骤4：添加应用层触发器（确保新用户必须有组织）
-- ══════════════════════════════════════════════════════════

-- 注意：这个触发器是防御性的，因为应用层代码应该在创建用户时就分配组织
-- 如果应用层未分配，触发器自动分配到默认组织

CREATE OR REPLACE FUNCTION ensure_user_has_org()
RETURNS TRIGGER AS $$
DECLARE
    default_org_id INT;
BEGIN
    -- 如果 org_id 为 NULL，自动分配到租户的默认组织
    IF NEW.org_id IS NULL THEN
        SELECT id INTO default_org_id
        FROM organizations
        WHERE tenant_id = NEW.tenant_id AND is_default = true
        LIMIT 1;
        
        IF default_org_id IS NULL THEN
            RAISE EXCEPTION 'Cannot create user: tenant % has no default organization', NEW.tenant_id;
        END IF;
        
        NEW.org_id := default_org_id;
        
        RAISE NOTICE 'User % auto-assigned to default organization % for tenant %', 
            NEW.username, default_org_id, NEW.tenant_id;
    END IF;
    
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_ensure_user_has_org ON users;
CREATE TRIGGER trg_ensure_user_has_org
    BEFORE INSERT OR UPDATE OF org_id ON users
    FOR EACH ROW
    EXECUTE FUNCTION ensure_user_has_org();

COMMENT ON FUNCTION ensure_user_has_org() IS
  '防御性触发器：确保新用户必须有组织，如果应用层未分配则自动分配到租户的默认组织（migration 1004B）';

-- ══════════════════════════════════════════════════════════
-- 步骤5：迁移后验证
-- ══════════════════════════════════════════════════════════

DO $$
DECLARE
    null_count INT;
BEGIN
    SELECT COUNT(*) INTO null_count FROM users WHERE org_id IS NULL;
    
    IF null_count > 0 THEN
        RAISE EXCEPTION 'Migration 1004B post-check FAILED: % users still have org_id=NULL after migration', null_count;
    END IF;
    
    RAISE NOTICE 'Migration 1004B validation complete: All users have org_id (NOT NULL constraint applied)';
END $$;

-- ══════════════════════════════════════════════════════════
-- 步骤6：台账自登记
-- ══════════════════════════════════════════════════════════

INSERT INTO public.schema_migrations (version, description)
VALUES ('1004B_enforce_org_not_null', 'enforce users.org_id NOT NULL constraint (three-tier integrity strong guarantee) + auto-assign trigger')
ON CONFLICT (version) DO UPDATE 
SET description = EXCLUDED.description,
    applied_at = now();

COMMIT;

-- ══════════════════════════════════════════════════════════
-- 迁移后验证查询（手动执行确认）
-- ══════════════════════════════════════════════════════════

-- 查询1：验证约束是否生效
-- SELECT 
--     a.attname AS column_name,
--     a.attnotnull AS is_not_null,
--     pg_catalog.format_type(a.atttypid, a.atttypmod) AS data_type
-- FROM pg_catalog.pg_attribute a
-- WHERE a.attrelid = 'users'::regclass
--   AND a.attname = 'org_id'
--   AND NOT a.attisdropped;

-- 查询2：测试触发器（在测试环境）
-- INSERT INTO users (tenant_id, username, org_id) 
-- VALUES ('test-tenant', 'test-user-1004b', NULL);
-- -- 应该自动分配到默认组织

-- 查询3：验证所有用户都有组织
-- SELECT COUNT(*) as users_without_org FROM users WHERE org_id IS NULL;
-- -- 预期：0
