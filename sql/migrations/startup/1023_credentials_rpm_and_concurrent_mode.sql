-- 1023: Permit the composite rpm_and_concurrent credential pacing mode.
--
-- This is the delivered counterpart of
-- deploy/sql/migrations/V373__credentials_rpm_and_concurrent_mode.sql
-- (deploy/sql/migrations is retired and never delivered to any database).
--
-- It also removes the legacy four-value CHECK credentials_concurrency_mode_check
-- left behind by migration 479 / db.go ensureConcurrencyMode on existing
-- databases: that constraint rejects 'rpm_and_concurrent' with SQLSTATE 23514,
-- so adding the new mode without dropping it would still fail on upgrade.
--
-- Mode semantics (enforced by domains/dispatch):
--   * rpm leg         -> strict sliding window, rpm_limit > 0
--   * concurrency leg -> in-flight cap, concurrency_limit > 0
--   * rpm_and_concurrent requires BOTH limits to be set and positive;
--     otherwise the governor would silently degrade to one dimension.
--
-- Existing rows only carry the historical four-value set (or NULL) and are
-- unaffected by the tightened predicate.
--
-- Idempotent: DROP ... IF EXISTS + ADD CONSTRAINT + self-registering ledger row
-- (ON CONFLICT DO UPDATE) make every replay harmless.

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

-- 1. Remove the legacy four-value constraint from migration 479 / db.go.
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS credentials_concurrency_mode_check;

-- 2. Five-value mode constraint, tolerant of legacy NULL rows.
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_concurrency_mode;
ALTER TABLE public.credentials
    ADD CONSTRAINT chk_credentials_concurrency_mode
    CHECK (
        concurrency_mode IS NULL
        OR concurrency_mode IN ('concurrency', 'rpm', 'tpm', 'rpm_and_concurrent', 'disabled')
    );

-- 3. Composite mode must carry both limits (no silently degraded governor).
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_rpm_and_concurrent_limits;
ALTER TABLE public.credentials
    ADD CONSTRAINT chk_credentials_rpm_and_concurrent_limits
    CHECK (
        concurrency_mode IS DISTINCT FROM 'rpm_and_concurrent'
        OR (
            rpm_limit IS NOT NULL AND rpm_limit > 0
            AND concurrency_limit IS NOT NULL AND concurrency_limit > 0
        )
    );

COMMENT ON CONSTRAINT chk_credentials_concurrency_mode ON public.credentials IS
    'Allowed credential pacing modes: concurrency (in-flight cap), rpm (per-minute request cap), tpm (per-minute token budget), rpm_and_concurrent (strict sliding-window RPM AND in-flight cap enforced together), disabled (no limiting).';

COMMENT ON CONSTRAINT chk_credentials_rpm_and_concurrent_limits ON public.credentials IS
    'concurrency_mode=rpm_and_concurrent requires BOTH rpm_limit > 0 AND concurrency_limit > 0.';

INSERT INTO public.schema_migrations (version, description)
VALUES ('1023', 'Composite rpm_and_concurrent credential pacing constraints')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
