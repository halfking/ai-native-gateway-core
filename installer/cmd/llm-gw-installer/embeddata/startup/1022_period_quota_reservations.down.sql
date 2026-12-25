-- Drain in-flight requests on all gateway instances before rollback.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';
DROP TABLE IF EXISTS public.wallet_credit_reservations;
DROP TABLE IF EXISTS public.period_quota_reservations;
DELETE FROM public.schema_migrations WHERE version = '1022';
COMMIT;
