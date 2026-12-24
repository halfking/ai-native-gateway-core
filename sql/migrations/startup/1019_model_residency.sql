-- ============================================================
-- 迁移 1019: 模型目录 residency 标签（T-05 / S-W4 P0）
-- 目的：
--   models_canonical 增加 residency 列，承载 P5 出域闸的模型归属事实：
--   local | domestic_cloud | overseas | unknown。
--   默认 'unknown'（旧行不改写语义）⇒ Bank Security Profile 下由内核 P5
--   按受限目标处理（fail-closed），默认 Profile 行为零变更。
-- 口径：
--   · residency 是目录事实，策略裁决在内核（security/kernel EgressVerdictForTenant）；
--   · 封闭词表由 CHECK 约束钉死，admin 写侧同为同一词表；
--   · 未来 backfill 由运维通过 admin PATCH /api/models/<id> 显式标注，迁移不猜。
-- 幂等：ADD COLUMN IF NOT EXISTS ＋ 约束 DO 块 ＋ 台账自登记 ON CONFLICT
--       DO UPDATE ＋ 自带 BEGIN/COMMIT ⇒ 重放安全。
-- 锁守卫：SET LOCAL lock_timeout='5s' / statement_timeout='10min'。
-- 预算说明：models_canonical 为小表（211 实测约 700+ 行量级），ADD COLUMN 为
--       元数据级操作，CHECK 约束校验为毫秒级；10min 预算有数量级余量。
-- 日期：2026-12-25
-- ============================================================

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

ALTER TABLE public.models_canonical
    ADD COLUMN IF NOT EXISTS residency TEXT NOT NULL DEFAULT 'unknown';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conname = 'models_canonical_residency_check'
           AND conrelid = to_regclass('public.models_canonical')
    ) THEN
        ALTER TABLE public.models_canonical
            ADD CONSTRAINT models_canonical_residency_check
            CHECK (residency IN ('local', 'domestic_cloud', 'overseas', 'unknown'));
    END IF;
END $$;

COMMENT ON COLUMN public.models_canonical.residency IS
    'Model residency fact for the P5 egress gate: local | domestic_cloud | overseas | unknown. Unknown is restricted under Bank Security Profile.';

-- ── 台账自登记（≥952 双账本纪律：迁移必须自己把行写进 public.schema_migrations）──
INSERT INTO public.schema_migrations (version, description)
VALUES ('1019', 'model catalog residency tag (local/domestic_cloud/overseas/unknown) for the P5 egress gate')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
