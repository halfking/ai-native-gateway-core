-- Migration: 1014_autofix_approval (DOWN)
-- Purpose: Rollback autofix_approvals table
-- Phase: Week 2 P0-2 自动修正闭环（2026-12-03）
-- Author: AI Assistant
-- Date: 2026-12-03

\set ON_ERROR_STOP on

SET lock_timeout = '5s';
SET statement_timeout = '10min';

-- ============================================================================
-- 回滚：删除 autofix_approvals 表
-- ============================================================================

DROP TABLE IF EXISTS autofix_approvals CASCADE;

-- 验证表已删除
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.tables 
        WHERE table_name = 'autofix_approvals'
    ) THEN
        RAISE EXCEPTION 'Rollback failed: autofix_approvals table still exists';
    END IF;
END $$;
