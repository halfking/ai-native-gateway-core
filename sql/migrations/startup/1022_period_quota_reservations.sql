-- Reserve the estimate once per request and subject, even when several
-- periods apply. The primary key also supports the subject's pending sum.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

CREATE TABLE IF NOT EXISTS public.period_quota_reservations (
    tenant_id text NOT NULL,
    scope text NOT NULL CHECK (scope IN ('tenant','org','user')),
    subject_key text NOT NULL,
    request_id text NOT NULL,
    credits bigint NOT NULL CHECK (credits > 0),
    started_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, scope, subject_key, request_id),
    UNIQUE (tenant_id, request_id, scope)
);

-- Wallet holds end when the posting commits. A period hold instead waits
-- for the terminal usage fact and its subject attribution.
CREATE TABLE IF NOT EXISTS public.wallet_credit_reservations
    (LIKE public.period_quota_reservations INCLUDING ALL);

INSERT INTO public.schema_migrations (version, description)
VALUES ('1022', 'In-flight estimates for bounded wallets and period quotas')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
COMMIT;
