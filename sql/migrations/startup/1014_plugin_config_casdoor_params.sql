-- ============================================================
-- 迁移 1014: plugin_config 增加 casdoor_config JSONB 列
-- 目的：Casdoor 连接参数（endpoint/client_id/client_secret/organization/
--       application/tls_skip_verify/certificate）可经管理面持久化，
--       不再只依赖 CASDOOR_* 环境变量；配合 plugin-config PUT 面的
--       「热切换重建 casdoor provider」实现参数级不重启生效。
-- 范式：ALTER TABLE ADD COLUMN IF NOT EXISTS（幂等）+ 单例行语义不变
-- 口径：secret（client_secret）落库前经 AES-256-GCM 加密（信封字符串，
--       admin/handler.go encryptCred 同款），列内只存密文；管理面 GET
--       返回 masked（"******"），PUT 空串/缺省 = 保持现状（merge 语义）。
-- 依赖：968（plugin_config 表）
-- 日期：2026-12-03
-- 影响：plugin_config.casdoor_config（新列，NULL 允许）
-- ★ 取号：TSV 清单数字号最大 1012、1013 已占号（会话标题字段，走部署通道
--   投递腿）⇒ 顺延取 1014（防撞号四查：TSV 0 / apply 通道 0 / embeddata 0 /
--   sha-ledger 0，2026-12-03 实测）。
-- ============================================================

BEGIN;

-- 锁守卫：本件含 ALTER TABLE（ACCESS EXCLUSIVE 锁，虽为元数据级毫秒操作）
-- ⇒ 声明 5s lock_timeout / 10min statement_timeout（沿 1011/1012 口径）
-- ★ 实测（2026-12-03 Casdoor 参数可配置化轮，本地一次性 PG 空库
--   PostgreSQL 17.11 / Homebrew arm64，psql \timing）：
--   968 先建表（单例行 CHECK(id=1)）后本件单跑墙钟 **0.917 ms**
--   （ADD COLUMN JSONB 是纯元数据变更，PG17 无表重写）、幂等重放 <1 ms
--   （NOTICE「列已存在，跳过」）、down/up 往返实测通过；
--   目标库 plugin_config 为单例行（行数上界 = 1）⇒ 无存量扫描风险
--   ⇒ 与 10min 预算差六个数量级，无 914 型「拍小了中止部署」风险。
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

-- ── 新列（幂等）──────────────────────────────────────────────────────
-- NULL = 从未配置过 Casdoor 参数（维持 env-only 语义）。
-- JSON 对象形状（服务端校验，admin/plugin_config_handler.go validateCasdoorParams）：
--   {
--     "endpoint":         "https://casdoor.example.com",  -- 必填（http/https）
--     "client_id":        "<client-id>",                  -- 必填
--     "client_secret":    "v1:<kid>:<ciphertext>",        -- 必填，AES-256-GCM 信封密文
--     "organization":     "org-name",                     -- 必填
--     "application":      "app-name",                     -- 必填
--     "tls_skip_verify":  false,                          -- 可选，默认 false
--     "certificate":      "-----BEGIN CERTIFICATE..."     -- 可选
--   }
ALTER TABLE public.plugin_config
ADD COLUMN IF NOT EXISTS casdoor_config JSONB;

COMMENT ON COLUMN public.plugin_config.casdoor_config IS
  'Casdoor connection parameters (endpoint/client_id/client_secret(ciphertext)/organization/application/tls_skip_verify/certificate); NULL = not configured, env CASDOOR_* remains the source; client_secret stored as AES-256-GCM envelope ciphertext';

-- ── 台账自登记（≥952 双账本纪律：迁移必须自己把行写进 public.schema_migrations）──
-- ★ 幂等：ON CONFLICT DO UPDATE ⇒ 重放安全（968 同款）。
INSERT INTO public.schema_migrations (version, description)
VALUES ('1014', 'plugin_config.casdoor_config JSONB: admin-editable Casdoor connection parameters (client_secret AES-256-GCM encrypted), enabling parameter hot-swap without restart')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
