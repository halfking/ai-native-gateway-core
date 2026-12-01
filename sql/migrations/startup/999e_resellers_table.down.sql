-- Migration rollback: 999e_resellers_table
-- Purpose: 回滚 W4.3 渠道商门户 resellers 表
-- Date: 2026-12-01

\set ON_ERROR_STOP on

SET lock_timeout = '5s';
SET statement_timeout = '10min';

BEGIN;

-- 删除台账登记（双账本纪律：down 件必须对称清理 schema_migrations 行）
DELETE FROM public.schema_migrations WHERE version = '999e';

-- 回滚索引和表（逆序删除）
DROP INDEX IF EXISTS public.idx_resellers_created_at;
DROP INDEX IF EXISTS public.idx_resellers_status;
DROP TABLE IF EXISTS public.resellers;

COMMIT;
