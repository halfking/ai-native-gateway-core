-- 1010_vapeur_gemini_protocol.sql
-- 为 vapeur 供应商添加 gemini-generate 协议支持
--
-- 背景：
--   vapeur (provider_id=36) 使用 adaptive 协议，依赖 protocol.adaptive.allowed 
--   配置来选择实际出站协议。之前的配置缺少 gemini-generate，导致 gemini 
--   模型回退到 openai-completions（不兼容）。
--
-- 修复：
--   将 gemini-generate 添加到允许列表，使 gemini 模型能正确适配到其原生协议。
--
-- 影响范围：
--   vapeur 的 17 个 gemini 模型（gemini-2.0-flash 等）

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10s';

-- 更新 vapeur (provider_id=36) 的协议适配配置
UPDATE provider_settings
SET 
    setting_value = '["openai-completions", "openai-responses", "anthropic-messages", "gemini-generate"]'::jsonb,
    updated_at = NOW()
WHERE 
    provider_id = 36 
    AND setting_key = 'protocol.adaptive.allowed';

COMMIT;
