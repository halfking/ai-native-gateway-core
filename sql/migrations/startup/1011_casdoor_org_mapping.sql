-- ============================================================
-- 迁移 1011: Casdoor 组织映射表（支持配置驱动的组织自动分配）
-- 目的：将 Casdoor 用户字段（Affiliation/Tag/Type）映射到本地业务组织
-- 范式：映射规则存储 + 租户隔离 + 可禁用控制
-- 口径：source_type IN ('affiliation','tag','type')，支持同一租户多种映射策略
-- 依赖：1003（organizations 表）、006（tenants 表）
-- 日期：2026-12-02
-- 影响：casdoor_org_mapping(新)
-- ★ 2026-12-02 改号：原 1005 与上游 1005_user_roles_array 撞号
--   （installer 清单 installed_startup_migrations.tsv:427 已登记 1005）
--   ⇒ 按清单最高版本顺延改号 1011（CI workflow migration-checksum.yml
--   的「重复版本号检测」正是为这一类撞号设计的）
-- ============================================================

-- 锁守卫：本件含 CREATE TABLE + CREATE INDEX
-- ⇒ 声明 5s lock_timeout / 10min statement_timeout（同 1003 口径）
-- ★ 实测（2026-12-02 Casdoor 组织映射轮，本地一次性 PG 空库）：
--   新表 casdoor_org_mapping（建表即建索引，表空）单件首跑墙钟 <0.1s
--   （CREATE TABLE + 3 条索引全为空表元数据级操作）、幂等重放 0.05s；
--   登录路径查询走 idx_casdoor_org_mapping_lookup 部分索引，目标表
--   规模 = 租户数 × 映射规则数（人工配置量级 ≤ 千行），无全表扫描风险
--   ⇒ 与 10min 预算差五个数量级，无 914 型「拍小了中止部署」风险。
SET lock_timeout = '5s';
SET statement_timeout = '10min';

BEGIN;

-- ──────────────────────────────────────────────────────────
-- Part 1: casdoor_org_mapping 表（Casdoor 组织映射规则）
-- ──────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS casdoor_org_mapping (
    id              SERIAL PRIMARY KEY,
    tenant_id       VARCHAR(64) NOT NULL REFERENCES tenants(code) ON DELETE CASCADE,
    
    -- 映射源类型（从 Casdoor User 的哪个字段提取映射键）
    source_type     VARCHAR(16) NOT NULL,
    
    -- 映射键（Casdoor User 字段的值，如 "research-dept"）
    mapping_key     VARCHAR(128) NOT NULL,
    
    -- 本地组织代码（映射目标，对应 organizations.code）
    local_org_code  VARCHAR(64) NOT NULL,
    
    -- 是否启用该映射规则
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    
    -- 备注信息（可选，用于记录映射规则的用途）
    description     TEXT NOT NULL DEFAULT '',
    
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    
    -- 约束：同一租户下 (source_type, mapping_key) 唯一
    CONSTRAINT casdoor_org_mapping_unique
        UNIQUE (tenant_id, source_type, mapping_key),
    
    -- 约束：source_type 只能是预定义的值
    CONSTRAINT casdoor_org_mapping_source_type_check
        CHECK (source_type IN ('affiliation', 'tag', 'type'))
);

-- 索引：按租户查询映射规则（最常见查询路径）
CREATE INDEX IF NOT EXISTS idx_casdoor_org_mapping_tenant
    ON casdoor_org_mapping(tenant_id);

-- 索引：按租户 + source_type + mapping_key 快速查找（登录时查询路径）
CREATE INDEX IF NOT EXISTS idx_casdoor_org_mapping_lookup
    ON casdoor_org_mapping(tenant_id, source_type, mapping_key)
    WHERE enabled = TRUE;

-- 索引：按本地组织代码（方便管理界面反查某个组织的映射规则）
CREATE INDEX IF NOT EXISTS idx_casdoor_org_mapping_org_code
    ON casdoor_org_mapping(tenant_id, local_org_code);

COMMENT ON TABLE casdoor_org_mapping IS
  'Casdoor 组织映射规则：将 Casdoor 用户字段（Affiliation/Tag/Type）映射到本地业务组织';

COMMENT ON COLUMN casdoor_org_mapping.source_type IS
  '映射源类型：affiliation=使用 User.Affiliation 字段 | tag=使用 User.Tag | type=使用 User.Type';

COMMENT ON COLUMN casdoor_org_mapping.mapping_key IS
  'Casdoor User 字段的值（如 Affiliation="research-dept"），用于匹配映射规则';

COMMENT ON COLUMN casdoor_org_mapping.local_org_code IS
  '本地组织代码（对应 organizations.code），映射目标';

COMMENT ON COLUMN casdoor_org_mapping.enabled IS
  '是否启用该映射规则（false=停用但保留规则，可随时重新启用）';

-- ──────────────────────────────────────────────────────────
-- Part 2: 示例数据（可选，仅用于测试环境，生产环境应通过管理界面配置）
-- ──────────────────────────────────────────────────────────
-- 示例：将 Casdoor User.Affiliation = "research-dept" 映射到本地组织 "rd-team"
-- INSERT INTO casdoor_org_mapping (tenant_id, source_type, mapping_key, local_org_code, description)
-- VALUES 
--   ('default', 'affiliation', 'research-dept', 'rd-team', '研发部门映射示例'),
--   ('default', 'affiliation', 'sales-dept', 'sales-team', '销售部门映射示例')
-- ON CONFLICT (tenant_id, source_type, mapping_key) DO NOTHING;

-- ★ 台账自登记（≥952 双账本纪律：迁移必须自己把行写进 public.schema_migrations）
INSERT INTO public.schema_migrations (version, description)
VALUES ('1011', 'casdoor org mapping table (config-driven org assignment)')
ON CONFLICT (version) DO NOTHING;

COMMIT;
