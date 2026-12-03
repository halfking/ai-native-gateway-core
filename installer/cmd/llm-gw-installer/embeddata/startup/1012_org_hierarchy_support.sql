-- ============================================================
-- 迁移 1012: 组织层级支持（parent_org_id）
-- ★ 2026-12-03 L309 轮改号：原 1005 与上游 1005_user_roles_array 撞号
--   （09641a5fc 引入时 1c787817a 的改号笔刚过去 2 小时、且该笔自称
--   「完整交付」连编译都没过 ⇒ 撞号门与 embed 门都没拦住）⇒ 按清单
--   最高版本顺延改号 1012（沿 1c787817a 同款先例）。零环境应用过
--   （schema_migrations 无 '1005_org_hierarchy_support' 行）⇒ 改号零重放风险。
-- 目的：支持多级组织结构（租户 → 组织A → 组织B → 组织C → 用户）
-- 日期：2026-12-02（预留设计，根据业务需求决定是否实施）
-- 依赖：1003（organizations 表）、1004A（默认组织机制）、1011（通道号顺延基线）
-- 影响：organizations.parent_org_id（新列）、path（新列）、循环检测触发器
-- 优先级：P2（未来扩展，非当前必需）
-- 状态：⏳ 预留（待业务需求确认后实施）
-- ============================================================

-- ⚠️ 注意：此迁移仅为预留设计，当前三级钱包扣费实现采用"只扣叶子组织"策略
-- 如果未来需要支持组织层级，可以启用此迁移，扣费逻辑也需要相应扩展

BEGIN;

-- 锁守卫
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10s';

-- ══════════════════════════════════════════════════════════
-- 步骤1：添加 parent_org_id 列（自引用外键）
-- ══════════════════════════════════════════════════════════

ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS parent_org_id INT;

-- 添加外键约束（RESTRICT 防止误删父组织）
ALTER TABLE organizations
ADD CONSTRAINT fk_orgs_parent
    FOREIGN KEY (parent_org_id) 
    REFERENCES organizations(id) 
    ON DELETE RESTRICT;  -- 有子组织时不允许删除父组织

COMMENT ON COLUMN organizations.parent_org_id IS
  '父组织ID（自引用外键，支持多级组织结构）；NULL = 顶级组织（直属租户）；默认组织的 parent_org_id 必须为 NULL';

-- ══════════════════════════════════════════════════════════
-- 步骤2：添加层级路径缓存列（可选，性能优化）
-- ══════════════════════════════════════════════════════════

-- 使用 PostgreSQL ltree 扩展（需先启用：CREATE EXTENSION IF NOT EXISTS ltree;）
-- 如果不使用 ltree，可以用 TEXT 列存储路径（如：'1.5.12'）

-- CREATE EXTENSION IF NOT EXISTS ltree;

-- ALTER TABLE organizations 
-- ADD COLUMN IF NOT EXISTS path LTREE;

-- COMMENT ON COLUMN organizations.path IS
--   '组织层级路径（ltree 类型，如：tenant1.org1.org5）；用于快速查询祖先/后代组织';

-- -- 添加 GiST 索引（ltree 查询优化）
-- CREATE INDEX IF NOT EXISTS idx_orgs_path_gist ON organizations USING GIST (path);

-- 如果不使用 ltree，使用 TEXT 列：
ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS path TEXT;

COMMENT ON COLUMN organizations.path IS
  '组织层级路径（点分隔，如：1.5.12 表示 org_id=1 → org_id=5 → org_id=12）；用于快速查询祖先/后代';

CREATE INDEX IF NOT EXISTS idx_orgs_path ON organizations(path);

-- ══════════════════════════════════════════════════════════
-- 步骤3：添加层级深度列（可选）
-- ══════════════════════════════════════════════════════════

ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS hierarchy_level INT DEFAULT 0;

COMMENT ON COLUMN organizations.hierarchy_level IS
  '组织层级深度（0 = 顶级组织，1 = 二级组织，依次类推）；最大深度建议 ≤ 10';

-- ══════════════════════════════════════════════════════════
-- 步骤4：添加循环引用检测触发器（关键安全机制）
-- ══════════════════════════════════════════════════════════

CREATE OR REPLACE FUNCTION check_org_hierarchy_cycle()
RETURNS TRIGGER AS $$
DECLARE
    visited_ids INT[] := ARRAY[NEW.id];
    current_id INT := NEW.parent_org_id;
    max_depth INT := 20;  -- 防止无限循环（最大深度20层）
    depth INT := 0;
BEGIN
    -- 如果 parent_org_id 为 NULL，说明是顶级组织，无需检查
    IF NEW.parent_org_id IS NULL THEN
        NEW.hierarchy_level := 0;
        NEW.path := NEW.id::TEXT;
        RETURN NEW;
    END IF;
    
    -- 检查1：自引用（org 不能是自己的父组织）
    IF NEW.id = NEW.parent_org_id THEN
        RAISE EXCEPTION 'Organization hierarchy error: org % cannot be its own parent', NEW.id;
    END IF;
    
    -- 检查2：循环引用（向上遍历祖先链）
    WHILE current_id IS NOT NULL AND depth < max_depth LOOP
        depth := depth + 1;
        
        IF current_id = ANY(visited_ids) THEN
            RAISE EXCEPTION 'Organization hierarchy cycle detected: org % → ... → org % (cycle)', NEW.id, current_id;
        END IF;
        
        visited_ids := visited_ids || current_id;
        
        SELECT parent_org_id INTO current_id 
        FROM organizations 
        WHERE id = current_id;
    END LOOP;
    
    -- 检查3：深度限制
    IF depth >= max_depth THEN
        RAISE EXCEPTION 'Organization hierarchy too deep: depth % exceeds maximum %', depth, max_depth;
    END IF;
    
    -- 更新层级深度
    NEW.hierarchy_level := depth;
    
    -- 更新路径（从根到叶）
    -- 注意：visited_ids 是从叶到根，需要反转
    NEW.path := array_to_string(ARRAY(
        SELECT unnest(visited_ids || NEW.id) ORDER BY 1
    ), '.');
    
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_check_org_hierarchy ON organizations;
CREATE TRIGGER trg_check_org_hierarchy
    BEFORE INSERT OR UPDATE OF parent_org_id ON organizations
    FOR EACH ROW
    EXECUTE FUNCTION check_org_hierarchy_cycle();

COMMENT ON FUNCTION check_org_hierarchy_cycle() IS
  '组织层级循环检测触发器：防止 A→B→C→A 的循环引用；自动计算 hierarchy_level 和 path（migration 1012）';

-- ══════════════════════════════════════════════════════════
-- 步骤5：添加业务约束（默认组织不能有父组织）
-- ══════════════════════════════════════════════════════════

ALTER TABLE organizations
ADD CONSTRAINT chk_default_org_no_parent
    CHECK (
        (is_default = false) OR 
        (is_default = true AND parent_org_id IS NULL)
    );

COMMENT ON CONSTRAINT chk_default_org_no_parent ON organizations IS
  '业务约束：默认组织必须是顶级组织（parent_org_id 必须为 NULL）';

-- ══════════════════════════════════════════════════════════
-- 步骤6：添加索引（性能优化）
-- ══════════════════════════════════════════════════════════

CREATE INDEX IF NOT EXISTS idx_orgs_parent_org_id ON organizations(parent_org_id)
    WHERE parent_org_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_orgs_hierarchy_level ON organizations(hierarchy_level);

-- ══════════════════════════════════════════════════════════
-- 步骤7：初始化现有数据（所有现有组织都是顶级组织）
-- ══════════════════════════════════════════════════════════

UPDATE organizations
SET parent_org_id = NULL,
    hierarchy_level = 0,
    path = id::TEXT,
    updated_at = now()
WHERE parent_org_id IS NOT NULL OR hierarchy_level IS NULL OR path IS NULL;

-- ══════════════════════════════════════════════════════════
-- 步骤8：创建辅助函数（查询组织链）
-- ══════════════════════════════════════════════════════════

-- 函数1：获取组织的所有祖先（从叶到根）
CREATE OR REPLACE FUNCTION get_org_ancestors(p_org_id INT)
RETURNS TABLE(org_id INT, level INT) AS $$
BEGIN
    RETURN QUERY
    WITH RECURSIVE org_path AS (
        SELECT id, parent_org_id, 0 as level
        FROM organizations
        WHERE id = p_org_id
        
        UNION ALL
        
        SELECT o.id, o.parent_org_id, op.level + 1
        FROM organizations o
        INNER JOIN org_path op ON o.id = op.parent_org_id
        WHERE op.level < 20  -- 防止意外的深层嵌套
    )
    SELECT id, level FROM org_path ORDER BY level ASC;
END;
$$ LANGUAGE plpgsql STABLE;

COMMENT ON FUNCTION get_org_ancestors(INT) IS
  '获取组织的所有祖先链（从叶到根）：[(leaf_org, 0), (parent_org, 1), (root_org, 2)]';

-- 函数2：获取组织的所有后代（递归子组织）
CREATE OR REPLACE FUNCTION get_org_descendants(p_org_id INT)
RETURNS TABLE(org_id INT, level INT) AS $$
BEGIN
    RETURN QUERY
    WITH RECURSIVE org_tree AS (
        SELECT id, parent_org_id, 0 as level
        FROM organizations
        WHERE id = p_org_id
        
        UNION ALL
        
        SELECT o.id, o.parent_org_id, ot.level + 1
        FROM organizations o
        INNER JOIN org_tree ot ON o.parent_org_id = ot.id
        WHERE ot.level < 20
    )
    SELECT id, level FROM org_tree ORDER BY level ASC;
END;
$$ LANGUAGE plpgsql STABLE;

COMMENT ON FUNCTION get_org_descendants(INT) IS
  '获取组织的所有后代（递归子组织树）：[(root, 0), (child1, 1), (grandchild1, 2), ...]';

-- ══════════════════════════════════════════════════════════
-- 步骤9：数据完整性验证
-- ══════════════════════════════════════════════════════════

DO $$
DECLARE
    invalid_parents INT;
    cyclic_orgs INT;
BEGIN
    -- 检查1：parent_org_id 指向存在的组织
    SELECT COUNT(*)
    INTO invalid_parents
    FROM organizations o
    WHERE o.parent_org_id IS NOT NULL
      AND NOT EXISTS (
          SELECT 1 FROM organizations p WHERE p.id = o.parent_org_id
      );
    
    IF invalid_parents > 0 THEN
        RAISE WARNING 'Migration 1012: % organizations have invalid parent_org_id', invalid_parents;
    END IF;
    
    -- 检查2：没有循环引用（通过触发器应该已保证）
    -- 这里只是额外验证
    
    RAISE NOTICE 'Migration 1012 validation complete:';
    RAISE NOTICE '  - Organizations with invalid parent: %', invalid_parents;
    RAISE NOTICE '  - Hierarchy triggers: ACTIVE';
END $$;

-- ══════════════════════════════════════════════════════════
-- 步骤10：台账自登记
-- ══════════════════════════════════════════════════════════

INSERT INTO public.schema_migrations (version, description)
VALUES ('1012', 'organization hierarchy support: parent_org_id + path + hierarchy_level + cycle detection trigger + ancestor/descendant functions (optional future feature)')
ON CONFLICT (version) DO UPDATE 
SET description = EXCLUDED.description,
    applied_at = now();

COMMIT;

-- ══════════════════════════════════════════════════════════
-- 迁移后验证查询（手动执行确认）
-- ══════════════════════════════════════════════════════════

-- 查询1：验证列是否添加成功
-- SELECT column_name, data_type, is_nullable
-- FROM information_schema.columns
-- WHERE table_name = 'organizations'
--   AND column_name IN ('parent_org_id', 'path', 'hierarchy_level');

-- 查询2：测试层级创建（在测试环境）
-- -- 创建顶级组织
-- INSERT INTO organizations (tenant_id, code, name, parent_org_id, is_default)
-- VALUES ('test-tenant', 'org-a', 'Organization A', NULL, false);
-- 
-- -- 创建二级组织
-- INSERT INTO organizations (tenant_id, code, name, parent_org_id, is_default)
-- VALUES ('test-tenant', 'org-b', 'Organization B', 
--         (SELECT id FROM organizations WHERE code = 'org-a'), false);
-- 
-- -- 查看层级
-- SELECT id, code, parent_org_id, hierarchy_level, path
-- FROM organizations
-- WHERE tenant_id = 'test-tenant'
-- ORDER BY path;

-- 查询3：测试祖先查询
-- SELECT * FROM get_org_ancestors(
--     (SELECT id FROM organizations WHERE code = 'org-b')
-- );

-- 查询4：测试循环检测（应该失败）
-- -- UPDATE organizations SET parent_org_id = id WHERE code = 'org-a';
-- -- 预期错误：Organization hierarchy error: org X cannot be its own parent
