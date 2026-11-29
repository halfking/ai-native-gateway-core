-- Migration 1008 down: drop the layered billing system tables and
-- self-registered ledger row (migration 1008 state).
--
-- 回滚是破坏性的（删表即删数据）——按 1005/1006/1007 同款契约提供完整
-- down 体供 disaster recovery 使用；例行变更不走 down。

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

DROP TRIGGER IF EXISTS update_booster_packs_updated_at ON booster_packs;
DROP TRIGGER IF EXISTS update_billing_plans_updated_at ON billing_plans;
DROP TRIGGER IF EXISTS update_api_key_billing_map_updated_at ON api_key_billing_map;
DROP TRIGGER IF EXISTS update_billing_configs_updated_at ON billing_configs;

DROP TABLE IF EXISTS booster_packs;
DROP TABLE IF EXISTS billing_plans;
DROP TABLE IF EXISTS api_key_billing_map;
DROP TABLE IF EXISTS billing_configs;

-- update_updated_at_column() 是共享触发器函数（域迁移 130 同名同体在用，
-- 130 down 自己管自己的 DROP）⇒ 本件不 DROP——无条件删共享函数会让 130
-- 的触发器在下次触发时报 42883（2026-11-29 审计晚轮登记，owner 项落实）。

DELETE FROM public.schema_migrations WHERE version = '1008';

COMMIT;
