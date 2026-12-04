\set ON_ERROR_STOP on
\getenv audit_pw TEST_PASSWORD

BEGIN;
INSERT INTO tenants(code,name,status) VALUES ('audit-e2e','Audit E2E Tenant','active') ON CONFLICT DO NOTHING;
INSERT INTO organizations(tenant_id,code,name,is_default,enabled)
VALUES ('audit-e2e','default','Audit Default Organization',true,true) ON CONFLICT DO NOTHING;
INSERT INTO users (tenant_id,username,password_hash,display_name,role,roles,enabled,must_change_password)
VALUES ('audit-e2e','audit-e2e-tenant',crypt(:'audit_pw',gen_salt('bf',6)),'Audit E2E','tenant_admin',ARRAY['tenant_admin'],true,false)
ON CONFLICT DO NOTHING;
INSERT INTO models_canonical (canonical_name,display_name,context_window,modality,modality_source,status)
VALUES ('e2e-gpt-text','Audit GPT Text',8192,'text','manual','active'),('e2e-audit-vision','Audit Vision',32768,'vision','manual','active')
ON CONFLICT DO NOTHING;
INSERT INTO model_credit_rates (canonical_id,credits_per_1m_in,credits_per_1m_out,manual_in,manual_out)
SELECT mc.id,1250000,2500000,true,true FROM models_canonical mc
WHERE mc.canonical_name IN ('e2e-gpt-text','e2e-audit-vision')
AND NOT EXISTS (SELECT 1 FROM model_credit_rates mcr WHERE mcr.canonical_id=mc.id);
COMMIT;
