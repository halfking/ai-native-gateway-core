-- V373: Allow the composite rpm_and_concurrent credential rate-limit mode
-- Author: dispatch governor (RPM + concurrency composite)
-- Date: 2026-12-28
--
-- Background
-- ----------
-- credentials.concurrency_mode historically allowed exactly one pacing
-- dimension per credential:
--   'concurrency' | 'rpm' | 'tpm' | 'disabled'
--
-- Vendors that publish BOTH a per-minute request cap and a per-account
-- in-flight cap (e.g. "40 RPM" + "N concurrent" on the same key) could not
-- be expressed: picking 'rpm' dropped the in-flight cap, picking
-- 'concurrency' dropped the rate cap.
--
-- This migration adds a fifth mode, 'rpm_and_concurrent', whose semantics
-- are:
--   * RPM leg    -> strict sliding window (any 60 consecutive seconds may
--                   contain at most rpm_limit *admitted* requests), enforced
--                   cluster-wide through the Redis enforce backend.
--   * Concurrency leg -> in-flight cap of concurrency_limit, enforced
--                   cluster-wide through the same Redis lease machinery.
--   * Both legs are configured independently and are enforced SIMULTANEOUSLY.
--
-- Scope of the quota
-- -----------------
-- The RPM window is scoped to the credential's *upstream shared scope* as
-- configured per provider, NOT per API key. A vendor whose account quota is
-- shared across several keys of the same account must be configured with
-- one logical credential (or a single shared governor key) so the sliding
-- window sees one scope. This migration does not attempt to discover that
-- scope; the operator owns that mapping.
--
-- Constraint
-- ----------
-- The new mode is only meaningful when BOTH limits are positive. A row with
-- concurrency_mode='rpm_and_concurrent' and a NULL/zero rpm_limit or
-- concurrency_limit would silently degrade to a single dimension (or to
-- no limiting at all) at governor-construction time, which is exactly the
-- "silently disabled limit" failure mode we want to rule out. The CHECK
-- constraint below makes that state unrepresentable at the storage layer,
-- so it is rejected whether it arrives through the admin API or through a
-- direct SQL write.
--
-- Existing rows are unaffected: their concurrency_mode values are all in
-- the pre-existing four-value set and are therefore not touched by the
-- new CHECK.

BEGIN;

-- ============================================================================
-- 1. Extend the allowed concurrency_mode value set.
-- ============================================================================
-- The baseline schema declares credentials.concurrency_mode as a plain
-- `text` column with no CHECK constraint (verified in
-- deploy/sql/schemas/baseline/01-schema.sql:6890), so there is no
-- constraint to drop -- only the admin-side whitelist
-- (admin/plan_type_helpers.go:validConcurrencyModes) needed widening, which
-- is a Go change, not a SQL one.
--
-- We still add a defensive CHECK so that a future baseline regeneration that
-- reintroduces the historical migration-479 constraint cannot silently
-- reject the new mode. The constraint is written to tolerate the legacy
-- four-value set plus the new composite mode, and to tolerate NULL
-- concurrency_mode (legacy rows; readers COALESCE it to 'concurrency').

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'chk_credentials_concurrency_mode'
          AND conrelid = 'public.credentials'::regclass
    ) THEN
        ALTER TABLE public.credentials
            ADD CONSTRAINT chk_credentials_concurrency_mode
            CHECK (
                concurrency_mode IS NULL
                OR concurrency_mode IN ('concurrency', 'rpm', 'tpm', 'rpm_and_concurrent', 'disabled')
            );
    END IF;
END
$$;

-- ============================================================================
-- 2. Enforce that the composite mode carries both limits.
-- ============================================================================
-- A composite row must have rpm_limit > 0 AND concurrency_limit > 0.
-- Other modes are unconstrained (a row may legitimately carry only one
-- limit, or none at all, for the single-dimension modes).
--
-- NOT VALID is deliberately NOT used: the constraint is checked for new and
-- updated rows immediately, and existing rows are validated too. Because
-- the predicate only fires for concurrency_mode='rpm_and_concurrent', and
-- no row can currently hold that value (the column is plain text and no
-- writer emitted it before this migration), validation is a no-op for
-- existing data.

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'chk_credentials_rpm_and_concurrent_limits'
          AND conrelid = 'public.credentials'::regclass
    ) THEN
        ALTER TABLE public.credentials
            ADD CONSTRAINT chk_credentials_rpm_and_concurrent_limits
            CHECK (
                concurrency_mode IS DISTINCT FROM 'rpm_and_concurrent'
                OR (
                    rpm_limit IS NOT NULL AND rpm_limit > 0
                    AND concurrency_limit IS NOT NULL AND concurrency_limit > 0
                )
            );
    END IF;
END
$$;

COMMENT ON CONSTRAINT chk_credentials_concurrency_mode ON public.credentials IS
    'Allowed credential pacing modes: concurrency (in-flight cap), rpm (per-minute token bucket), tpm (per-minute token budget), rpm_and_concurrent (strict sliding-window RPM AND in-flight cap, both enforced, requires Redis enforce backend), disabled (no limiting).';

COMMENT ON CONSTRAINT chk_credentials_rpm_and_concurrent_limits ON public.credentials IS
    'concurrency_mode=rpm_and_concurrent requires BOTH rpm_limit > 0 AND concurrency_limit > 0. Prevents a silently-degraded composite governor where one dimension is left unset.';

COMMIT;

-- ============================================================================
-- Verification queries (commented out, for manual execution)
-- ============================================================================
-- SELECT conname, pg_get_constraintdef(oid)
--   FROM pg_constraint
--  WHERE conrelid = 'public.credentials'::regclass
--    AND conname IN ('chk_credentials_concurrency_mode',
--                    'chk_credentials_rpm_and_concurrent_limits');
--
-- Expected: 2 rows, both CHECK.
--
-- SELECT id, concurrency_mode, rpm_limit, concurrency_limit
--   FROM public.credentials
--  WHERE concurrency_mode = 'rpm_and_concurrent';
--
-- Expected: only rows with rpm_limit > 0 AND concurrency_limit > 0.
