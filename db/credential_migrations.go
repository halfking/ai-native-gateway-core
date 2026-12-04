package db

import (
	"context"
	"log/slog"
)

// credential_migrations.go - Credential 凭据管理相关的 schema 迁移方法
//
// 本文件包含所有与凭据（credentials 表及相关表）schema 演化相关的迁移方法。

func (d *DB) ensureCredentialBalanceFloor(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// D1 残余：8 列全部在位时跳过 credentials ALTER（ACCESS EXCLUSIVE 锁
	// 等待是 boot 烧点，见 columnsAllPresent 注）；701 stamp 幂等照常执行。
	if d.columnsAllPresent(ctx, "credentials", []string{
		"balance_floor_usd", "quota_floor_tokens", "quota_floor_percent",
		"plan_quota_kind", "plan_quota_windows", "plan_quota_remaining_tokens",
		"plan_quota_used_percent", "plan_quota_checked_at",
	}) {
		if _, err := d.pool.Exec(ctx, `
			INSERT INTO public.schema_migrations (version, description)
			VALUES ('701', 'credential balance-floor + plan quota sensing columns')
			ON CONFLICT (version) DO NOTHING;
		`); err != nil {
			return err
		}
		slog.Info("credential balance-floor schema ensured (migration 701, catalog short-circuit)")
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS balance_floor_usd numeric(14,6);

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS quota_floor_tokens bigint;

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS quota_floor_percent numeric(5,2);

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS plan_quota_kind text;

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS plan_quota_windows jsonb;

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS plan_quota_remaining_tokens bigint;

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS plan_quota_used_percent numeric(5,2);

		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS plan_quota_checked_at timestamptz;

		INSERT INTO public.schema_migrations (version, description)
		VALUES ('701', 'credential balance-floor + plan quota sensing columns')
		ON CONFLICT (version) DO NOTHING;
	`)
	if err != nil {
		return err
	}
	slog.Info("credential balance-floor schema ensured (migration 701)")
	return nil
}

// ensureBillingUnitAndAudioSeconds mirrors sql/migrations/startup/848_billing_unit_and_audio_seconds.sql.

func (d *DB) ensureCredentialRoutingScope(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if d.columnsAllPresent(ctx, "credentials", []string{"routing_scope"}) {
		if _, err := d.pool.Exec(ctx, `
			INSERT INTO public.schema_migrations (version, description)
			VALUES ('847', 'credentials.routing_scope for media/chat credential isolation')
			ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
		`); err != nil {
			return err
		}
		slog.Info("credential routing_scope schema ensured (migration 847, catalog short-circuit)")
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS routing_scope text NOT NULL DEFAULT 'all';

		DO $do$
		BEGIN
		    IF NOT EXISTS (
		        SELECT 1 FROM pg_constraint
		        WHERE conname = 'credentials_routing_scope_check'
		          AND conrelid = 'public.credentials'::regclass
		    ) THEN
		        ALTER TABLE credentials
		            ADD CONSTRAINT credentials_routing_scope_check
		            CHECK (routing_scope = ANY (ARRAY['all'::text, 'chat_only'::text, 'media_only'::text]));
		    END IF;
		END
		$do$;

		CREATE INDEX IF NOT EXISTS idx_credentials_routing_scope
		    ON credentials (routing_scope)
		    WHERE status <> 'deleted';

		INSERT INTO public.schema_migrations (version, description)
		VALUES ('847', 'credentials.routing_scope for media/chat credential isolation')
		ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
	`)
	if err != nil {
		return err
	}
	slog.Info("credential routing_scope schema ensured (migration 847)")
	return nil
}

// ensurePIIIPAddressRuleDisabled mirrors
// sql/migrations/startup/851_disable_overbroad_pii_ip_address_rule.sql.
//
// 2026-10-10 补登。851 此前只以文件形式躺在 sql/migrations/startup/ 里：
// 部署脚本的目录扫描会捡到它，但**安装器只跑 StartupFiles**，而 851 从未被
// 登记进去。于是每台全新安装的机器上，316 幂等播种的 pii_patterns.ip_address
// 规则都仍然是 enabled=true。
//
// 这条规则把每一个 IPv4（环回、RFC1918、公网，连版本号一起）都当成 PII，
// 在**输出侧**单向遮成 `*********`。而响应链的顺序是
//
//	mandatory 输出守卫 → 占位符还原 → 输出合规（cmd/gateway/goal_control.go）
//
// 输出合规排在还原**之后**，所以模型回显的地址刚被还原成原文，就被压成星号，
// 而且没有任何映射能把它换回来——客户端拿到的是坏掉的运维命令、坏掉的工具
// 参数（代码执行路径同样走这条链）。
//
// 与 851 等价：幂等 UPDATE，不删行（316 的幂等重放会把删掉的行重新种回来，
// UPDATE 不会），成功即 stamp，使安装器台账与实际状态一致。
// 表不存在说明 316 没装过，属另一种缺失形态，不在这里把启动打成失败。

func (d *DB) ensureCredentialPlanQuotaProbeBackoff(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// D1 残余：同 701——列在位时跳过 credentials ALTER，704 stamp 照常。
	if d.columnsAllPresent(ctx, "credentials", []string{"plan_quota_probe_failed_at"}) {
		if _, err := d.pool.Exec(ctx, `
			INSERT INTO public.schema_migrations (version, description)
			VALUES ('704', 'plan quota probe failure backoff stamp (credentials.plan_quota_probe_failed_at)')
			ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
		`); err != nil {
			return err
		}
		slog.Info("credential plan-quota probe backoff schema ensured (migration 704, catalog short-circuit)")
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS plan_quota_probe_failed_at timestamp with time zone;

		INSERT INTO public.schema_migrations (version, description)
		VALUES ('704', 'plan quota probe failure backoff stamp (credentials.plan_quota_probe_failed_at)')
		ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
	`)
	if err != nil {
		return err
	}
	slog.Info("credential plan-quota probe backoff schema ensured (migration 704)")
	return nil
}

// ensureTaskTypeCorrections mirrors sql/migrations/startup/
// 724_task_type_corrections.sql — taskprofile 模块（2026-09-18）的逐请求
// auto 任务类型人工修正表。独立新表、无既有对象改动；与 ensureRouteIncident
// 同一"二进制启动即生效"的自愈模式，保证 admin /api/admin/task-profile 端点
// 与 routingopt 修正混入在全新安装与存量升级库上都可用。
// 幂等：CREATE TABLE / INDEX IF NOT EXISTS，已应用库上为 no-op。

func (d *DB) ensureCredentialColumns(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// D1 残余（2026-09-23 审计轮）：credentials 热表 ALTER/UPDATE 家族守卫——
	// 245 seq 2200 boot 实测本步 15s 锁等待（预算 75s 吃掉 1/5）。列、表、
	// 索引全在位时跳过（backfill UPDATE 的 IS NULL 谓词在成熟库为空集）。
	if d.columnsAllPresent(ctx, "credentials", []string{"concurrency_limit_auto"}) {
		var have int
		if err := d.pool.QueryRow(ctx, `
			SELECT count(*) FROM (
			  SELECT 1 WHERE to_regclass('public.credential_model_call_history') IS NULL
			  UNION ALL
			  SELECT 1 FROM unnest(ARRAY['idx_call_history_cred_time','idx_call_history_model_time']) AS want(name)
			  WHERE NOT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname=want.name)
			) t`).Scan(&have); err == nil && have == 0 {
			slog.Info("credential columns ensured (catalog short-circuit)")
			return nil
		}
	}
	_, err := d.pool.Exec(ctx, `
		-- 034: credentials.concurrency_limit_auto
		ALTER TABLE credentials
		    ADD COLUMN IF NOT EXISTS concurrency_limit_auto INT;
		CREATE INDEX IF NOT EXISTS idx_credentials_auto_limit
		    ON credentials (concurrency_limit_auto)
		    WHERE concurrency_limit_auto IS NOT NULL;
		UPDATE credentials
		    SET concurrency_limit_auto = COALESCE(concurrency_limit, 5)
		    WHERE concurrency_limit_auto IS NULL;

		-- 033: credential_model_call_history (sliding window for the
		-- credential monitor UI; consumed by CallHistoryAggregator)
		-- 🆕 2026-06-23 真实表 schema (从 71 llm-pg-71 docker 内 psql 远程验证):
		--   credential_id, raw_model, window_start, total_calls, success_calls,
		--   failed_calls, avg_latency_ms, p95_latency_ms, p99_latency_ms, ...
		-- 老 schema (raw_model_name + ts per-call) 是 design 错位, 已不创建
		CREATE TABLE IF NOT EXISTS credential_model_call_history (
		    credential_id          BIGINT NOT NULL REFERENCES credentials(id) ON DELETE CASCADE,
		    raw_model              TEXT NOT NULL,
		    window_start           TIMESTAMPTZ NOT NULL,
		    total_calls            INT NOT NULL DEFAULT 0,
		    success_calls          INT NOT NULL DEFAULT 0,
		    failed_calls           INT NOT NULL DEFAULT 0,
		    avg_latency_ms         NUMERIC(8,2),
		    p95_latency_ms         INT,
		    p99_latency_ms         INT,
		    error_rate_limit_count INT NOT NULL DEFAULT 0,
		    error_quota_count      INT NOT NULL DEFAULT 0,
		    error_concurrent_count INT NOT NULL DEFAULT 0,
		    error_network_count    INT NOT NULL DEFAULT 0,
		    error_auth_count       INT NOT NULL DEFAULT 0,
		    error_other_count      INT NOT NULL DEFAULT 0,
		    avg_concurrent         NUMERIC(5,2),
		    peak_concurrent        INT,
		    created_at             TIMESTAMPTZ DEFAULT now(),
		    PRIMARY KEY (credential_id, raw_model, window_start)
		);
		CREATE INDEX IF NOT EXISTS idx_call_history_cred_time
		    ON credential_model_call_history (credential_id, window_start DESC);
		CREATE INDEX IF NOT EXISTS idx_call_history_model_time
		    ON credential_model_call_history (raw_model, window_start DESC);
	`)
	if err != nil {
		return err
	}
	slog.Info("credential columns ensured (concurrency_limit_auto, credential_model_call_history)")
	return nil
}

// ensureFpSlotLimit mirrors db/migrations/036_fp_slot_limit.sql.
//
// Adds credentials.fp_slot_limit (INT NOT NULL DEFAULT 20) and the
// credentials_fp_slot_limit_check CHECK constraint, plus the
// system_identity_pool singleton for the global end-user cap.
//
// Why this matters: admin/provider_credential.go (listCredentials,
// addCredential, updateCredential, resetCredentialFpSlots,
// getCredentialFpSlotStats) and provider/client.go (loadCandidatesDB)
// all reference c.fp_slot_limit. Without this column, every SELECT /
// INSERT / UPDATE on those paths returns SQLSTATE 42703
// ("column does not exist") and surfaces to the API as 500 — most
// visibly on GET /api/providers/{id}/credentials and on every
// /v1/chat/completions request that needs to load candidates.
//
// Mirrors the SQL in db/migrations/036_fp_slot_limit.sql so the
// in-process migration runner covers this even if the .sql file was
// never applied by an external tool. Idempotent (ADD COLUMN IF NOT
// EXISTS, UPDATE guarded by IS NULL, NOT NULL via information_schema
// check, CHECK via pg_constraint check).
//
// Runs at startup via ensureSchema so every gateway instance
// (184 k3s + 71 host docker) converges on the same schema without
// needing a separate migration runner.

func (d *DB) ensureCredentialGovernorRevision(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// D1 残余（2026-09-23 审计轮）：本 ensure 含 credentials 的 ALTER + 4 个
	// DROP/CREATE TRIGGER，每条都要排 credentials 的 ACCESS EXCLUSIVE 锁队列
	// （154 seq 2204/2205 boot 实测本步 1m22s）。序列、函数、触发器、revision
	// 列全部在位时整体跳过——清单与下方 DDL 同步。
	// R60 S6-1（2026-09-23）：原触发器守卫只查 tgname 存在（存在性守卫），
	// 定义漂移（WHEN/UPDATE OF 列清单/函数变更）会永远落不到存量安装——现补
	// pg_get_triggerdef 定义比对，4 条全等价才短路，任一漂移回落全量 ensure。
	const governorBumpTriggerDDL = `
		CREATE TRIGGER trg_bump_credentials_governor_revision
		BEFORE INSERT OR UPDATE OF concurrency_limit, concurrency_mode, rpm_limit,
			tpm_limit, fp_slot_limit, max_queue_depth, max_queue_wait_ms
		ON public.credentials FOR EACH ROW
		EXECUTE FUNCTION public.bump_credentials_governor_revision()`
	const governorNotifyInsertTriggerDDL = `
		CREATE TRIGGER trg_notify_credentials_governor_revision_insert
		AFTER INSERT ON public.credentials FOR EACH ROW
		EXECUTE FUNCTION public.notify_credentials_governor_revision()`
	const governorNotifyUpdateTriggerDDL = `
		CREATE TRIGGER trg_notify_credentials_governor_revision_update
		AFTER UPDATE OF concurrency_limit, concurrency_mode, rpm_limit, tpm_limit,
			fp_slot_limit, max_queue_depth, max_queue_wait_ms
		ON public.credentials FOR EACH ROW
		WHEN (OLD.revision IS DISTINCT FROM NEW.revision)
		EXECUTE FUNCTION public.notify_credentials_governor_revision()`
	const governorAutoRouteTriggerDDL = `
		CREATE TRIGGER trg_notify_auto_route_creds
		AFTER UPDATE OF status, availability_state, quota_state, circuit_state,
			concurrency_limit, concurrency_mode, rpm_limit, tpm_limit, fp_slot_limit,
			max_queue_depth, max_queue_wait_ms, lifecycle_status, manual_disabled
		ON public.credentials FOR EACH ROW
		WHEN (OLD.* IS DISTINCT FROM NEW.*)
		EXECUTE FUNCTION public.notify_auto_route_refresh()`
	governorTriggerDDLs := []string{
		governorBumpTriggerDDL, governorNotifyInsertTriggerDDL,
		governorNotifyUpdateTriggerDDL, governorAutoRouteTriggerDDL,
	}
	const governorGuardSQL = `
		SELECT count(*) FROM (SELECT 1) AS one
		WHERE to_regclass('public.credentials') IS NULL
		   OR NOT EXISTS (SELECT 1 FROM information_schema.columns
		     WHERE table_schema='public' AND table_name='credentials'
		       AND column_name='revision')
		   OR to_regclass('public.credentials_governor_revision_seq') IS NULL
		   OR to_regprocedure('public.bump_credentials_governor_revision()') IS NULL
		   OR to_regprocedure('public.notify_credentials_governor_revision()') IS NULL
		   OR (SELECT count(*) FROM pg_trigger
		     WHERE tgrelid = 'public.credentials'::regclass AND NOT tgisinternal
		       AND tgname IN ('trg_bump_credentials_governor_revision',
		         'trg_notify_credentials_governor_revision_insert',
		         'trg_notify_credentials_governor_revision_update',
		         'trg_notify_auto_route_creds')) < 4
		`
	var governorMissing int
	if err := d.pool.QueryRow(ctx, governorGuardSQL).Scan(&governorMissing); err == nil && governorMissing == 0 &&
		d.triggersCurrent(ctx, "credentials", governorTriggerDDLs) {
		slog.Info("credential governor revision schema ensured (catalog short-circuit)")
		return nil
	} else if err != nil {
		slog.Warn("credential governor revision catalog probe failed; falling back to full ensure", "error", err)
	}
	_, err := d.pool.Exec(ctx, `
		ALTER TABLE public.credentials
			ADD COLUMN IF NOT EXISTS revision BIGINT NOT NULL DEFAULT 0;
		CREATE SEQUENCE IF NOT EXISTS public.credentials_governor_revision_seq
			AS BIGINT START WITH 1 MINVALUE 1;
		SELECT setval(
			'public.credentials_governor_revision_seq',
			GREATEST(
				COALESCE((SELECT MAX(revision) FROM public.credentials), 0),
				COALESCE(pg_sequence_last_value('public.credentials_governor_revision_seq'), 0),
				1
			),
			COALESCE((SELECT MAX(revision) FROM public.credentials), 0) > 0
				OR pg_sequence_last_value('public.credentials_governor_revision_seq') IS NOT NULL
		);
		CREATE INDEX IF NOT EXISTS credentials_revision_idx ON public.credentials (revision);
		COMMENT ON COLUMN public.credentials.revision IS
			'Globally monotonic governor policy revision. Bumped by governor-relevant credential writes and consumed by domains/dispatch/policy_publisher.go via LISTEN credentials_revision.';

		CREATE OR REPLACE FUNCTION public.bump_credentials_governor_revision()
		RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF TG_OP = 'INSERT' THEN
				NEW.revision := nextval('public.credentials_governor_revision_seq');
			ELSIF OLD.concurrency_limit IS DISTINCT FROM NEW.concurrency_limit
			   OR OLD.concurrency_mode IS DISTINCT FROM NEW.concurrency_mode
			   OR OLD.rpm_limit IS DISTINCT FROM NEW.rpm_limit
			   OR OLD.tpm_limit IS DISTINCT FROM NEW.tpm_limit
			   OR OLD.fp_slot_limit IS DISTINCT FROM NEW.fp_slot_limit
			   OR OLD.max_queue_depth IS DISTINCT FROM NEW.max_queue_depth
			   OR OLD.max_queue_wait_ms IS DISTINCT FROM NEW.max_queue_wait_ms THEN
				NEW.revision := nextval('public.credentials_governor_revision_seq');
			ELSE
				NEW.revision := OLD.revision;
			END IF;
			RETURN NEW;
		END;
		$$;

		CREATE OR REPLACE FUNCTION public.notify_credentials_governor_revision()
		RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_notify('credentials_revision', NEW.revision::text);
			RETURN NEW;
		END;
		$$;

		DROP TRIGGER IF EXISTS trg_bump_credentials_governor_revision ON public.credentials;
		`+governorBumpTriggerDDL+`;

		DROP TRIGGER IF EXISTS trg_notify_credentials_governor_revision_insert ON public.credentials;
		`+governorNotifyInsertTriggerDDL+`;

		DROP TRIGGER IF EXISTS trg_notify_credentials_governor_revision_update ON public.credentials;
		`+governorNotifyUpdateTriggerDDL+`;

		DROP TRIGGER IF EXISTS trg_notify_auto_route_creds ON public.credentials;
		`+governorAutoRouteTriggerDDL+`;
	`)
	if err != nil {
		return err
	}
	slog.Info("credential governor revision schema ensured")
	return nil
}

// ensureRoutingRecentSuccessRate mirrors the live _request_logs_hot definition
// from sql/migrations/startup/406_recent_success_rate_read_hot.sql.
//
// Two parts, both idempotent:
//  1. Backfill: any binding whose (credential, model) pair is currently
//     model_probe_state='broken_confirmed' gets cmb.available=FALSE. This
//     covers bindings that reached broken_confirmed before the P4 propagation
//     code (2026-06-19) landed — e.g. cred-11/minimax-m3 from 2026-06-17 —
//     which otherwise stay available=TRUE forever and keep re-entering the
//     candidate pool.
//  2. recent_success_rate(cred, model, sample_n) helper used by
//     loadCandidatesDB so the last-N gate is a single SQL expression. The
//     function is STABLE and uses the _request_logs_hot composite index for a
//     50-row index descent.
//
// Runs at startup via ensureSchema so every gateway instance converges on the
// same function definition without a separate migration runner.
// recentSuccessRateExistsSQL 探测 recent_success_rate(bigint,text,int,int)
// 的精确 4 参签名 **＋函数体是否已摘净 v1 腿**。R69：提为包级常量供
// TestRecentSuccessRateExistsSQLShape 钉形状——pronargtypes 拼写错误
// （09-23 引入、09-27 修复）之所以存活，正因为没有任何测试断言这条 SQL，
// 错误分支静默走"每 boot DROP+CREATE"。
// proargtypes 的 oidvector 20 25 23 23 = (int8, text, int4, int4)；
// pronargtypes 在 pg_proc 中不存在（只有计数列 pronargs）。
//
// ★ 2026-11-28（42P01 噪声收口轮）加第二判据——函数体检查：老二进制
//   （boot ensure 先于迁移 890 的版本）会把 **406 形态**的函数体
//   （FROM request_logs_hot）写回库里；v1 族随后被 890 删除后，
//   这个坏函数体在被调用时 42P01（CROSS JOIN LATERAL ⇒ 整条候选查询
//   失败 ⇒ 100% 流量失败，见 recentSuccessRateEnsureSQL 的注释）。
//   原探针只查签名 ⇒ 签名相同就跳过 ⇒ 坏函数体永久存活。
//   现役 ensure（ensureRoutingRecentSuccessRate 每 boot CREATE OR
//   REPLACE recentSuccessRateEnsureSQL）本来就是自愈通道——探针判定
//   「函数体仍是 v1 形态」⇒ fnMissing>0 ⇒ 走 DROP+CREATE 路径 ⇒ 同一
//   boot 内自愈。检查用 pg_get_functiondef 的文本包含判定（对齐既有
//   惯例：函数体检查不追求解析，只钉「v1 热表名出现在体内」这一事实）。
const recentSuccessRateExistsSQL = `
		SELECT count(*) FROM (SELECT 1) AS one
		WHERE NOT EXISTS (SELECT 1 FROM pg_proc p
		  JOIN pg_namespace n ON n.oid = p.pronamespace
		  WHERE n.nspname = 'public'
		    AND p.proname = 'recent_success_rate'
		    AND p.proargtypes = '20 25 23 23'::oidvector
		    AND position('request_logs_hot' in pg_get_functiondef(p.oid)) = 0)
	`


func (d *DB) ensureCredentialKeysSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS public.credential_keys (
		    id                BIGSERIAL PRIMARY KEY,
		    credential_id     BIGINT NOT NULL REFERENCES public.credentials(id) ON DELETE CASCADE,
		    kid_index         INT NOT NULL,
		    label             TEXT,
		    secret_ciphertext BYTEA NOT NULL,
		    status            TEXT NOT NULL DEFAULT 'active',
		    last_used_at      TIMESTAMPTZ,
		    last_failed_at    TIMESTAMPTZ,
		    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
		    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
		    tenant_id         TEXT NOT NULL DEFAULT public.get_current_tenant(),
		    CONSTRAINT credential_keys_cred_kid_key UNIQUE (credential_id, kid_index),
		    CONSTRAINT credential_keys_status_chk CHECK (status IN ('active','invalid')),
		    CONSTRAINT credential_keys_kid_pos_chk CHECK (kid_index >= 1)
		);

		CREATE INDEX IF NOT EXISTS idx_credential_keys_credential
		    ON public.credential_keys(credential_id)
		    WHERE status = 'active';
		CREATE INDEX IF NOT EXISTS idx_credential_keys_tenant
		    ON public.credential_keys(tenant_id);

		CREATE OR REPLACE FUNCTION public.credential_keys_enforce_parent_tenant()
		RETURNS TRIGGER AS $fn$
		DECLARE
		    parent_tenant text;
		BEGIN
		    SELECT tenant_id INTO parent_tenant
		    FROM public.credentials
		    WHERE id = NEW.credential_id;

		    IF parent_tenant IS NULL OR NEW.tenant_id <> parent_tenant THEN
		        RAISE EXCEPTION 'credential_keys tenant_id must match parent credential'
		            USING ERRCODE = '23514';
		    END IF;
		    RETURN NEW;
		END;
		$fn$ LANGUAGE plpgsql;
	`)
	if err != nil {
		return err
	}
	// R60 S6-1（2026-09-23）定义感知守卫：credential_keys 在凭据热路径，
	// 两个 DROP/CREATE TRIGGER + RLS 策略每-boot 排 ACCESS EXCLUSIVE。存储
	// 定义（pg_get_triggerdef / pg_policies.qual）与期望等价时整段跳过；
	// 漂移回落原路径。
	credKeysTriggerDDLs := []string{`
		CREATE TRIGGER trg_credential_keys_enforce_parent_tenant
		    BEFORE INSERT OR UPDATE OF credential_id, tenant_id ON public.credential_keys
		    FOR EACH ROW EXECUTE FUNCTION public.credential_keys_enforce_parent_tenant()`, `
		CREATE TRIGGER trg_credential_keys_touch_updated_at
		    BEFORE UPDATE ON public.credential_keys
		    FOR EACH ROW EXECUTE FUNCTION public.credential_keys_touch_updated_at()`,
	}
	credKeysPolicyDDL := `
		CREATE POLICY tenant_isolation_credential_keys ON public.credential_keys
		    USING (
		        tenant_id = public.get_current_tenant()
		        OR current_setting('app.current_role', true) = 'super_admin'
		        OR current_setting('app.bypass_rls', true) = 'true'
		    )
		    WITH CHECK (
		        tenant_id = public.get_current_tenant()
		        OR current_setting('app.current_role', true) = 'super_admin'
		        OR current_setting('app.bypass_rls', true) = 'true'
		    )`
	// R61：函数体 CREATE OR REPLACE 保持在守卫之外无条件执行——CREATE OR
	// REPLACE FUNCTION 不取表级 ACCESS EXCLUSIVE，若随 trigger 守卫命中被
	// 跳过，手改函数体的漂移将永不自愈（R60 曾移入 else，本轮纠回）。
	if _, err := d.pool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION public.credential_keys_touch_updated_at()
		RETURNS TRIGGER AS $fn$
		BEGIN
		    NEW.updated_at = now();
		    RETURN NEW;
		END;
		$fn$ LANGUAGE plpgsql;
	`); err != nil {
		return err
	}
	if d.triggersCurrent(ctx, "credential_keys", credKeysTriggerDDLs) {
		slog.Info("credential_keys triggers ensured (trigger definition short-circuit)")
	} else {
		if _, err := d.pool.Exec(ctx, `
			DROP TRIGGER IF EXISTS trg_credential_keys_enforce_parent_tenant ON public.credential_keys;
			`+credKeysTriggerDDLs[0]+`;
			DROP TRIGGER IF EXISTS trg_credential_keys_touch_updated_at ON public.credential_keys;
			`+credKeysTriggerDDLs[1]+`;
		`); err != nil {
			return err
		}
	}
	if d.rlsPoliciesCurrent(ctx, "credential_keys", false, []string{credKeysPolicyDDL}) {
		slog.Info("credential_keys RLS ensured (policy definition short-circuit)")
		return nil
	}
	if _, err := d.pool.Exec(ctx, `
		ALTER TABLE public.credential_keys ENABLE ROW LEVEL SECURITY;

		DROP POLICY IF EXISTS tenant_isolation_credential_keys ON public.credential_keys;
		`+credKeysPolicyDDL+`;
	`); err != nil {
		return err
	}
	slog.Info("credential_keys schema ensured")
	return nil
}

// ensureWebCookieSessionsSchema mirrors sql/migrations/077-webcookie-sessions.sql.

func (d *DB) ensureCredentialClientQuotaSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS public.credential_client_quota (
		    credential_id    BIGINT NOT NULL REFERENCES public.credentials(id) ON DELETE CASCADE,
		    client_type      VARCHAR(64) NOT NULL,
		    owner_tenant_id  TEXT NOT NULL,
		    max_concurrent   INTEGER,
		    max_fp_slots     INTEGER,
		    fp_enforce_after TIMESTAMPTZ,
		    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
		    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
		    updated_by       TEXT,
		    CONSTRAINT credential_client_quota_pkey
		        PRIMARY KEY (credential_id, client_type),
		    CONSTRAINT credential_client_quota_client_type_check
		        CHECK (client_type IN (
		            'cursor', 'claude-code', 'opencode', 'zcode', 'codex', 'roocode',
		            'vscode', 'copilot', 'windsurf', 'zed', 'jetbrains', 'unknown'
		        )),
		    CONSTRAINT credential_client_quota_max_concurrent_check
		        CHECK (max_concurrent IS NULL OR max_concurrent > 0),
		    CONSTRAINT credential_client_quota_max_fp_slots_check
		        CHECK (max_fp_slots IS NULL OR max_fp_slots > 0),
		    CONSTRAINT credential_client_quota_has_limit_check
		        CHECK (max_concurrent IS NOT NULL OR max_fp_slots IS NOT NULL)
		);
		CREATE INDEX IF NOT EXISTS idx_credential_client_quota_owner_client
		    ON public.credential_client_quota (owner_tenant_id, client_type);
		ALTER TABLE public.credential_client_quota
		    ADD COLUMN IF NOT EXISTS updated_by TEXT;
	`)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION public.credential_client_quota_set_owner_tenant()
		RETURNS TRIGGER AS $fn$
		DECLARE
		    parent_tenant TEXT;
		BEGIN
		    SELECT tenant_id INTO parent_tenant
		    FROM public.credentials
		    WHERE id = NEW.credential_id;
		    IF NOT FOUND THEN
		        RAISE EXCEPTION 'credential_client_quota credential_id % does not exist', NEW.credential_id
		            USING ERRCODE = '23503';
		    END IF;
		    NEW.owner_tenant_id := parent_tenant;
		    RETURN NEW;
		END;
		$fn$ LANGUAGE plpgsql;

		CREATE OR REPLACE FUNCTION public.credential_client_quota_touch_updated_at()
		RETURNS TRIGGER AS $fn$
		BEGIN
		    NEW.updated_at := now();
		    RETURN NEW;
		END;
		$fn$ LANGUAGE plpgsql;
	`)
	if err != nil {
		return err
	}
	// R60 S6-1（2026-09-23）定义感知守卫：trigger / RLS(含 FORCE)+策略存储
	// 定义与期望等价时分别跳过；漂移回落原 DROP+CREATE 路径。
	ccqTriggerDDLs := []string{`
		CREATE TRIGGER trg_credential_client_quota_set_owner_tenant
		    BEFORE INSERT OR UPDATE OF credential_id, owner_tenant_id
		    ON public.credential_client_quota
		    FOR EACH ROW
		    EXECUTE FUNCTION public.credential_client_quota_set_owner_tenant()`, `
		CREATE TRIGGER trg_credential_client_quota_touch_updated_at
		    BEFORE UPDATE ON public.credential_client_quota
		    FOR EACH ROW
		    EXECUTE FUNCTION public.credential_client_quota_touch_updated_at()`,
	}
	if d.triggersCurrent(ctx, "credential_client_quota", ccqTriggerDDLs) {
		slog.Info("credential_client_quota triggers ensured (trigger definition short-circuit)")
	} else {
		if _, err := d.pool.Exec(ctx, `
			DROP TRIGGER IF EXISTS trg_credential_client_quota_set_owner_tenant
			    ON public.credential_client_quota;
			`+ccqTriggerDDLs[0]+`;
			DROP TRIGGER IF EXISTS trg_credential_client_quota_touch_updated_at
			    ON public.credential_client_quota;
			`+ccqTriggerDDLs[1]+`;
		`); err != nil {
			return err
		}
	}
	ccqPolicyDDL := `
		CREATE POLICY tenant_isolation_credential_client_quota
		    ON public.credential_client_quota
		    USING (
		        owner_tenant_id = public.get_current_tenant()
		        OR current_setting('app.current_role', true) = 'super_admin'
		        OR current_setting('app.bypass_rls', true) = 'true'
		    )
		    WITH CHECK (
		        owner_tenant_id = public.get_current_tenant()
		        OR current_setting('app.current_role', true) = 'super_admin'
		        OR current_setting('app.bypass_rls', true) = 'true'
		    )`
	if d.rlsPoliciesCurrent(ctx, "credential_client_quota", true, []string{ccqPolicyDDL}) {
		slog.Info("credential_client_quota RLS ensured (policy definition short-circuit)")
		return nil
	}
	if _, err := d.pool.Exec(ctx, `
		ALTER TABLE public.credential_client_quota ENABLE ROW LEVEL SECURITY;
		ALTER TABLE public.credential_client_quota FORCE ROW LEVEL SECURITY;

		DROP POLICY IF EXISTS tenant_isolation_credential_client_quota
		    ON public.credential_client_quota;
		`+ccqPolicyDDL+`;
	`); err != nil {
		return err
	}
	slog.Info("credential_client_quota schema ensured")
	return nil
}

// ensureUrsmKeyMigrationLedgerSchema maintains the final schema formed by
// sql/migrations/080-ursm-key-migration-ledger.sql and the additive 081
// rollback_deadline repair. Idempotent and startup-safe so multi-key
// admin/runtime paths do not depend on an external file runner applying root
// sql/migrations/*.sql. The schema records the durable migration identity
// (owner / ledger_id / mode / preflight checksum / checkpoint) and one row per
// exact source Redis key so copy and cleanup remain exact-key and
// interruptible.

