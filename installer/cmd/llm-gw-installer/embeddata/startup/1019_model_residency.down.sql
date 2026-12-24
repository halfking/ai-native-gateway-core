-- ============================================================
-- 迁移 1019 回滚: 删除模型目录 residency 标签
-- 目的：回滚 1019_model_residency.sql
-- 日期：2026-12-25
-- 回滚后果（如实登记）：所有运维标注的模型 residency 随列删除不可恢复；
--   P5 出域闸候选事实回落到未知（代码侧 COALESCE(..., 'unknown') 要求列存在，
--   故回滚前须先回退调用该列的应用版本）。
-- ============================================================

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

ALTER TABLE public.models_canonical
    DROP CONSTRAINT IF EXISTS models_canonical_residency_check,
    DROP COLUMN IF EXISTS residency;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1019';

COMMIT;
