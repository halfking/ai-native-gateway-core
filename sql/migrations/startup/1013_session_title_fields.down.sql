-- Migration 1013 (DOWN): Remove session title fields
-- ─────────────────────────────────────────────────────────────────────────────
-- Date: 2026-12-02
-- Author: llm-gateway-ops
--
-- Purpose: Rollback migration 1011 - remove title generation fields
--
-- ⚠️  WARNING: This will permanently delete all session titles
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- Drop indexes first (remove dependencies)
DROP INDEX IF EXISTS public.idx_sessions_title_generation_status;
DROP INDEX IF EXISTS public.idx_sessions_auto_title;

-- Drop constraint
ALTER TABLE public.sessions
    DROP CONSTRAINT IF EXISTS chk_sessions_title_length;

-- Drop columns (this removes data permanently)
ALTER TABLE public.sessions
    DROP COLUMN IF EXISTS title_generated_at,
    DROP COLUMN IF EXISTS is_manual_title,
    DROP COLUMN IF EXISTS title_version,
    DROP COLUMN IF EXISTS auto_title;

COMMIT;
