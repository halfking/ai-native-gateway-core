-- Back up the access rules and call history before dropping the tables.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';
DROP TABLE IF EXISTS public.mcp_call_facts;
DROP TABLE IF EXISTS public.mcp_key_access;
DROP TABLE IF EXISTS public.mcp_scope_blocks;
DELETE FROM public.schema_migrations WHERE version = '1021';
COMMIT;
