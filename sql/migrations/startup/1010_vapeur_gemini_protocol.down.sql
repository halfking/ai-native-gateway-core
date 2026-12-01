-- 1010_vapeur_gemini_protocol.down.sql
-- 回退：移除 vapeur 的 gemini-generate 协议支持

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10s';

-- 恢复到原始配置（不含 gemini-generate）
UPDATE provider_settings
SET 
    setting_value = '["openai-completions", "openai-responses", "anthropic-messages"]'::jsonb,
    updated_at = NOW()
WHERE 
    provider_id = 36 
    AND setting_key = 'protocol.adaptive.allowed';

COMMIT;
