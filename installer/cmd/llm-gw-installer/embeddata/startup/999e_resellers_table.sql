-- Migration: 999e_resellers_table
-- Purpose: W4.3 渠道商门户 —— resellers 表（渠道商主体信息）
-- Phase: W4 能力体系交付轮（2026-12-01）
-- Author: AI Assistant (completing W4.3)
-- Date: 2026-12-01
--
-- ★ 背景：W4.3 渠道商门户需要持久化渠道商主体信息（名称/联系邮箱/佣金比例/状态）。
--   前端（llm-gateway-shell Resellers.vue）与后端（admin/reseller_handler.go）
--   已完成 CRUD 实现，但当前使用内存存储（resellerStore map）⇒ 重启丢失数据。
--
-- ★ 表结构设计：
--   - id: UUID 主键（前端调用 uuid.New().String() 生成）
--   - name: 渠道商名称（必填，不可为空）
--   - contact_email: 联系邮箱（可选）
--   - commission_rate: 佣金比例 NUMERIC(5,4)，范围 0.0-1.0（如 0.15 = 15%）
--   - status: 状态枚举（active/inactive），默认 active
--   - created_at/updated_at: 时间戳（自动管理）
--
-- ★ 索引策略：
--   - 主键索引（id）自动创建
--   - status 索引：支持按状态过滤（如只查询 active 渠道商）
--   - created_at 索引：支持按创建时间排序
--
-- ★ 锁守卫：本件含 CREATE TABLE + CREATE INDEX ⇒ 声明 5s lock_timeout / 
--   10min statement_timeout（同 999a/999d 口径，installer 门要求）。

\set ON_ERROR_STOP on

SET lock_timeout = '5s';
SET statement_timeout = '10min';

BEGIN;

CREATE TABLE IF NOT EXISTS public.resellers (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    contact_email TEXT,
    commission_rate NUMERIC(5,4) NOT NULL DEFAULT 0.0 CHECK (commission_rate >= 0 AND commission_rate <= 1),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_resellers_status 
    ON public.resellers(status);

CREATE INDEX IF NOT EXISTS idx_resellers_created_at 
    ON public.resellers(created_at DESC);

COMMENT ON TABLE public.resellers IS 
    'W4.3 渠道商主体表（name/email/佣金比例/状态），支持渠道商门户 CRUD（2026-12-01）';
COMMENT ON COLUMN public.resellers.id IS 'UUID 主键（前端生成）';
COMMENT ON COLUMN public.resellers.name IS '渠道商名称（必填，不可为空）';
COMMENT ON COLUMN public.resellers.contact_email IS '联系邮箱（可选，前端校验格式）';
COMMENT ON COLUMN public.resellers.commission_rate IS '佣金比例 0.0-1.0（如 0.15 = 15%），后端强制范围检查';
COMMENT ON COLUMN public.resellers.status IS '状态枚举：active（启用）/ inactive（禁用），默认 active';

-- ★ 运行时台账自登记（双账本纪律：≥952 起迁移文件必须自带 INSERT INTO public.schema_migrations）
INSERT INTO public.schema_migrations (version, description)
VALUES ('999e', 'W4.3 resellers table (reseller portal CRUD)')
ON CONFLICT (version) DO NOTHING;

COMMIT;
