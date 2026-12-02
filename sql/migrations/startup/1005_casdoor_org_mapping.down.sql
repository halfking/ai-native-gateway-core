-- ============================================================
-- 迁移 1005 回滚: 删除 Casdoor 组织映射表
-- 目的：回滚 1005_casdoor_org_mapping.sql
-- 日期：2026-12-02
-- ============================================================

SET lock_timeout = '5s';
SET statement_timeout = '10min';

BEGIN;

-- 删除 casdoor_org_mapping 表（CASCADE 自动删除关联索引）
DROP TABLE IF EXISTS casdoor_org_mapping CASCADE;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1005';

COMMIT;
