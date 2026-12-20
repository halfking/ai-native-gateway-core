--
-- Name: v_routable_credential_models; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.v_routable_credential_models AS
 SELECT cmb.id AS binding_id,
    cmb.credential_id,
    cmb.provider_model_id,
    c.tenant_id,
    p.id AS provider_id,
    c.label AS credential_label,
    pm.raw_model_name,
    pm.canonical_id,
    cmb.billing_mode,
    c.plan_type,
    cmb.plan_type_origin,
    (p.enabled AND (COALESCE(p.manual_disabled, false) = false) AND (c.status = 'active'::text) AND (c.lifecycle_status = 'active'::text) AND (COALESCE(c.manual_disabled, false) = false) AND (c.availability_state = 'ready'::text) AND (c.quota_state <> ALL (ARRAY['permanently_exhausted'::text, 'balance_exhausted'::text, 'periodic_exhausted'::text])) AND (pm.available = true) AND (cmb.available = true) AND (cmb.unavailable_reason IS DISTINCT FROM 'manual'::text) AND (COALESCE(c.health_status, 'unknown'::text) = ANY (ARRAY['healthy'::text, 'unknown'::text])) AND (NOT (EXISTS ( SELECT 1
           FROM public.node_probe_state nps
          WHERE ((nps.credential_id = cmb.credential_id) AND (nps.raw_model_name = pm.raw_model_name) AND (nps.last_direct_ok = false) AND (nps.next_retry_at > now())))))) AS is_routable,
        CASE
            WHEN (NOT p.enabled) THEN 'provider_disabled'::text
            WHEN COALESCE(p.manual_disabled, false) THEN 'provider_manual_disabled'::text
            WHEN (c.status <> 'active'::text) THEN ('credential_status_'::text || c.status)
            WHEN (c.lifecycle_status <> 'active'::text) THEN ('lifecycle_'::text || c.lifecycle_status)
            WHEN COALESCE(c.manual_disabled, false) THEN 'credential_manual_disabled'::text
            WHEN (c.availability_state = 'cooling'::text) THEN 'availability_cooling'::text
            WHEN (c.availability_state = 'rate_limited'::text) THEN 'availability_rate_limited'::text
            WHEN (c.availability_state = 'auth_failed'::text) THEN 'availability_auth_failed'::text
            WHEN (c.availability_state = 'unreachable'::text) THEN 'availability_unreachable'::text
            -- ★ 2026-12-21（migration 1016，G4 F1 根因）：周期配额耗尽必须先于
            -- 'suspended' 判定 ⇒ 否则对外报 'availability_suspended'，
            -- 把「可恢复的周期配额」伪装成「人工挂起」，半开兜底词表命中不到。
            WHEN (c.quota_state = 'periodic_exhausted'::text) THEN 'quota_periodic_exhausted'::text
            WHEN (c.availability_state = 'suspended'::text) THEN 'availability_suspended'::text
            WHEN (c.quota_state = ANY (ARRAY['permanently_exhausted'::text, 'balance_exhausted'::text, 'periodic_exhausted'::text])) THEN ('quota_'::text || c.quota_state)
            WHEN ((c.health_status = 'unreachable'::text) AND (c.health_checked_at > (now() - '01:00:00'::interval))) THEN 'recent_probe_unreachable'::text
            WHEN (NOT pm.available) THEN 'model_unavailable'::text
            WHEN (cmb.unavailable_reason = 'manual'::text) THEN 'model_manual_disabled'::text
            WHEN (NOT cmb.available) THEN 'binding_unavailable'::text
            WHEN (EXISTS ( SELECT 1
               FROM public.node_probe_state nps
              WHERE ((nps.credential_id = cmb.credential_id) AND (nps.raw_model_name = pm.raw_model_name) AND (nps.last_direct_ok = false) AND (nps.next_retry_at > now())))) THEN 'node_probe_failed'::text
            ELSE NULL::text
        END AS unavailable_reason
   FROM (((public.credential_model_bindings cmb
     JOIN public.credentials c ON ((c.id = cmb.credential_id)))
     JOIN public.providers p ON ((p.id = c.provider_id)))
     JOIN public.provider_models pm ON ((pm.id = cmb.provider_model_id)));


--
-- Name: VIEW v_routable_credential_models; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON VIEW public.v_routable_credential_models IS 'Routable credential-model bindings with quota/availability state gates. Sync with sql/objects/views/v_routable_credential_models.sql. Updated by migration 460 (2026-07-27) to add periodic_exhausted to quota_state check. Updated by migration 1016 (2026-12-21) to report quota_periodic_exhausted before availability_suspended.';

