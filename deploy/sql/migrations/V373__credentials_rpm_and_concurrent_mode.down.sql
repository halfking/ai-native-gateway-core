-- V373 down: Remove the composite rpm_and_concurrent credential rate-limit mode
-- Date: 2026-12-28
--
-- Drop order matters: the composite-limits CHECK references
-- concurrency_mode, so it must be dropped before (or independently of) the
-- mode-value CHECK. Dropping the mode-value CHECK first would leave the
-- composite-limits CHECK still active but harmless; dropping both in one
-- transaction is simplest and leaves the table exactly as it was before
-- V373 -- i.e. concurrency_mode is a plain `text` column with no CHECK.

BEGIN;

ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_rpm_and_concurrent_limits;

ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_concurrency_mode;

COMMIT;

-- ============================================================================
-- Post-rollback note
-- ============================================================================
-- Rows that still carry concurrency_mode='rpm_and_concurrent' after this
-- rollback are no longer rejected by the storage layer. The dispatch
-- governor treats an unknown mode as the default 'concurrency' behaviour
-- (see domains/dispatch/governor.go newGovernor), so such a row degrades to
-- an in-flight cap only -- the RPM leg is silently dropped.
--
-- The operator should therefore either clear those rows before rolling
-- back, or keep the constraints in place:
--
--   UPDATE public.credentials
--      SET concurrency_mode = 'concurrency',
--          rpm_limit = NULL
--    WHERE concurrency_mode = 'rpm_and_concurrent';
