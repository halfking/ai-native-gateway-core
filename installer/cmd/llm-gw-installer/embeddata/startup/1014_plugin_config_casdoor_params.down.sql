-- ============================================================
-- 迁移 1014 回滚: 删除 plugin_config.casdoor_config 列
-- 目的：回滚 1014_plugin_config_casdoor_params.sql
-- 日期：2026-12-03
-- 回滚后果（如实登记）：管理面保存的 Casdoor 连接参数随列删除不可恢复；
--   删除后参数源回退为 CASDOOR_* 环境变量（列 NULL/缺失 = env-only 语义）。
-- ============================================================

SET lock_timeout = '5s';
SET statement_timeout = '10min';

BEGIN;

ALTER TABLE public.plugin_config
DROP COLUMN IF EXISTS casdoor_config;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1014';

COMMIT;
