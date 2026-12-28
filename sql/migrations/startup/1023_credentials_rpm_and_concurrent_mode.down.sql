-- 1023 down: remove the composite rpm_and_concurrent mode constraints.
--
-- Rows that still carry concurrency_mode='rpm_and_concurrent' are not rewritten;
-- the dispatch governor treats an unknown mode as the default 'concurrency'
-- (in-flight cap only). Convert such rows explicitly before restoring any
-- four-value constraint:
--
--   UPDATE public.credentials
--      SET concurrency_mode = 'concurrency', rpm_limit = NULL
--    WHERE concurrency_mode = 'rpm_and_concurrent';
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_rpm_and_concurrent_limits;
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_concurrency_mode;
DELETE FROM public.schema_migrations WHERE version = '1023';
COMMIT;
