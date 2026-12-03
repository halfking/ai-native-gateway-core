-- Migration 1013: Add session title fields
-- ─────────────────────────────────────────────────────────────────────────────
-- Date: 2026-12-02
-- Author: llm-gateway-ops
-- Status: ACTIVE
--
-- Purpose
-- ───────
-- Add automatic title generation capability to sessions table.
-- 
-- Background:
--   - Users need a quick way to identify sessions from a list
--   - Current 'topic' field is often empty or generic
--   - LLM-generated titles based on first conversation turn provide
--     better UX and searchability
--
-- Design:
--   - auto_title: LLM-generated title (max 50 chars), nullable
--   - title_version: Version counter for regeneration, default 1
--   - is_manual_title: Flag for user-edited titles (don't auto-overwrite)
--   - title_generated_at: Timestamp of title generation
--
-- Why these fields:
--   1. auto_title is nullable - not all sessions get titles immediately
--   2. title_version enables A/B testing and regeneration tracking
--   3. is_manual_title prevents overwriting user customizations
--   4. title_generated_at helps with cache invalidation and analytics
--
-- Related:
--   - domains/session/title_generator.go (implementation)
--   - admin/session_title_handler.go (API endpoints)
--
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- Add title-related columns to sessions table
-- Note: ALTER TABLE on partitioned table automatically applies to all partitions
ALTER TABLE public.sessions
    ADD COLUMN IF NOT EXISTS auto_title TEXT,
    ADD COLUMN IF NOT EXISTS title_version INT DEFAULT 1 NOT NULL,
    ADD COLUMN IF NOT EXISTS is_manual_title BOOLEAN DEFAULT FALSE NOT NULL,
    ADD COLUMN IF NOT EXISTS title_generated_at TIMESTAMPTZ;

-- Create index for title search
-- This enables efficient "find sessions by title" queries
CREATE INDEX IF NOT EXISTS idx_sessions_auto_title 
    ON public.sessions (auto_title) 
    WHERE auto_title IS NOT NULL;

-- Create index for title generation queries
-- This helps identify sessions that need title generation
CREATE INDEX IF NOT EXISTS idx_sessions_title_generation_status 
    ON public.sessions (tenant_id, created_at DESC) 
    WHERE auto_title IS NULL AND status = 'active';

-- Add constraints
-- Ensure title length doesn't exceed UI limit
ALTER TABLE public.sessions
    ADD CONSTRAINT chk_sessions_title_length 
    CHECK (auto_title IS NULL OR length(auto_title) <= 50);

-- Add comments for documentation
COMMENT ON COLUMN public.sessions.auto_title IS
    'LLM-generated session title (max 50 chars). 
     Generated from first user message and assistant response.
     NULL means title not yet generated.
     Added: 2026-12-02, Migration 1013';

COMMENT ON COLUMN public.sessions.title_version IS
    'Title version counter. Increments on regeneration.
     Used for A/B testing and analytics.
     Default: 1
     Added: 2026-12-02, Migration 1013';

COMMENT ON COLUMN public.sessions.is_manual_title IS
    'Whether title was manually set by user.
     Manual titles are never auto-overwritten.
     Default: FALSE
     Added: 2026-12-02, Migration 1013';

COMMENT ON COLUMN public.sessions.title_generated_at IS
    'Timestamp when auto_title was generated.
     NULL if title not yet generated.
     Used for cache invalidation and analytics.
     Added: 2026-12-02, Migration 1013';

COMMIT;
