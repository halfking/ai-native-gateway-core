-- 1009_vapeur_claude_stream_unblock.down.sql
-- Restore the migration-868 restriction: vapeur claude bindings back to
-- non_stream_only (the original 868 seed state).

UPDATE public.credential_model_bindings cmb
SET stream_mode = 'non_stream_only',
    updated_at = NOW()
FROM public.credentials c
JOIN public.providers p ON p.id = c.provider_id
JOIN public.provider_models pm ON pm.provider_id = p.id
WHERE cmb.credential_id = c.id
  AND cmb.provider_model_id = pm.id
  AND lower(p.code) = 'vapeur'
  AND (
      lower(pm.raw_model_name) LIKE 'claude%'
      OR lower(COALESCE(pm.standardized_name, '')) LIKE 'claude%'
      OR lower(COALESCE(pm.outbound_model_name, '')) LIKE 'claude%'
  )
  AND cmb.stream_mode IS DISTINCT FROM 'non_stream_only';
