-- ============================================================
-- 迁移 1018: 三级周期性额度策略表
-- 目的：
--   租户 / 组织 / 用户三级统一「额度与用量」tab 的周期性额度
--   （daily / weekly / monthly）落库，并在数据面余额预检中按
--   overage_policy（warn / block）执行。
--
-- 口径：
--   · scope ∈ tenant|org|user；subject_key 为文本键：
--       tenant = 租户 code；org = organizations.id；user = users.id
--     （单列文本键兼容三种主体，预检侧按 scope 分支使用不同用量 SQL）；
--   · period ∈ daily|weekly|monthly（UTC 自然日 / 周一起自然周 / 自然月）；
--   · limit_credits <= 0 视为不限；overage_policy ∈ warn|block；
--   · enabled = false 时规则保留但不参与数据面预检；
--   · 唯一键 (scope, subject_key, period) 保证每主体每周期一条规则，
--     管理面 PUT 走 ON CONFLICT 幂等 upsert。
-- 幂等：CREATE TABLE/INDEX IF NOT EXISTS ＋ 台账自登记 ON CONFLICT
--       DO UPDATE ＋ 自带 BEGIN/COMMIT ⇒ 重放安全。
-- 锁守卫：新建表无既有行扫描 ⇒ 仍按仓内口径带 SET LOCAL lock_timeout /
--       statement_timeout。
-- 依赖：无外键（三类主体多态引用，由应用层校验存在性）。
-- 日期：2026-12-23
-- ============================================================

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

CREATE TABLE IF NOT EXISTS public.period_quota_policies (
    id             BIGSERIAL PRIMARY KEY,
    scope          TEXT NOT NULL CHECK (scope IN ('tenant', 'org', 'user')),
    subject_key    TEXT NOT NULL CHECK (length(subject_key) > 0),
    period         TEXT NOT NULL CHECK (period IN ('daily', 'weekly', 'monthly')),
    limit_credits  BIGINT NOT NULL DEFAULT 0 CHECK (limit_credits >= 0),
    overage_policy TEXT NOT NULL DEFAULT 'warn' CHECK (overage_policy IN ('warn', 'block')),
    enabled        BOOLEAN NOT NULL DEFAULT true,
    created_by     TEXT NOT NULL DEFAULT '',
    updated_by     TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (scope, subject_key, period)
);

CREATE INDEX IF NOT EXISTS idx_period_quota_policies_scope_subject
    ON public.period_quota_policies (scope, subject_key);

COMMENT ON TABLE public.period_quota_policies IS
    'Periodic credit quota policies for tenant/org/user scopes (daily/weekly/monthly); 0 limit = unlimited; enforced fail-open in maas precheck';

-- ── 台账自登记（≥952 双账本纪律：迁移必须自己把行写进 public.schema_migrations）──
INSERT INTO public.schema_migrations (version, description)
VALUES ('1018', 'periodic quota policies for tenant/org/user scopes (daily/weekly/monthly) with warn/block overage policy')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
