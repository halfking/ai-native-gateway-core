-- Hosts opt shared keys into the MCP data plane separately from session capabilities.
-- A block at any level wins. Historical facts must survive transfers and key deletion.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

CREATE TABLE IF NOT EXISTS public.mcp_scope_blocks (
    tenant_id text NOT NULL,
    scope text NOT NULL CHECK (scope IN ('tenant','org','user')),
    subject_key text NOT NULL CHECK (subject_key <> ''),
    service text NOT NULL CHECK (service <> ''),
    updated_by text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, scope, subject_key, service)
);

-- Reassigning a key must never transfer a grant to its next owner.
CREATE TABLE IF NOT EXISTS public.mcp_key_access (
    api_key_id bigint PRIMARY KEY REFERENCES public.api_keys(id) ON DELETE CASCADE,
    tenant_id text NOT NULL,
    user_id integer NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    access_mode text NOT NULL CHECK (access_mode IN ('read','execute')),
    updated_by text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- One terminal tools/call event. No prompts, arguments, results or raw credentials.
CREATE TABLE IF NOT EXISTS public.mcp_call_facts (
    id bigserial PRIMARY KEY,
    occurred_at timestamptz NOT NULL,
    tenant_id text NOT NULL,
    org_id bigint,
    user_id bigint,
    username text NOT NULL,
    service text NOT NULL,
    outcome text NOT NULL CHECK (outcome IN ('allowed','denied','error')),
    latency_ms bigint NOT NULL DEFAULT 0
);
-- 2026-12-24 本机 PostgreSQL 17.11 空库实测。与建表同一事务，mcp_call_facts
-- 为 0 行，按下列顺序建索引耗时 0.322 ms、0.251 ms。重放时保留已有索引。
CREATE INDEX IF NOT EXISTS idx_mcp_call_facts_scope
    ON public.mcp_call_facts (tenant_id, occurred_at, org_id, user_id);
CREATE INDEX IF NOT EXISTS idx_mcp_call_facts_time
    ON public.mcp_call_facts (occurred_at);

INSERT INTO public.schema_migrations (version, description)
VALUES ('1021', 'Scoped MCP service blocks, explicit shared key access and call accounting')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
COMMIT;
