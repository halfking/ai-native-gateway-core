package db

import (
	"context"
	"fmt"
	"log/slog"
)

// provider_model_migrations.go - Provider & Model 供应商与模型相关的 schema 迁移方法
//
// 本文件包含所有与供应商（providers 表）和模型（provider_models 表及相关表）
// schema 演化相关的迁移方法。

func (d *DB) ensureProviderSoftDelete(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// providers 是共享库里读压最狠的表之一（实测 ~10.66M 次读取/天，其中
	// ~479k 次顺序扫描）。`ALTER TABLE … ADD COLUMN IF NOT EXISTS` 并不因为
	// 列早已存在就免锁：PG 必须先取 ACCESS EXCLUSIVE 才能判断列在不在，而
	// ACCESS EXCLUSIVE 与每次路由查询持有的 ACCESS SHARE 直接冲突。
	// §10.97 已按同一形状修过 credits_charged 与 quality_fix_mode；这里补第三个。
	if !d.providerSoftDeleteCurrent(ctx) {
		if _, err := d.pool.Exec(ctx, providerSoftDeleteDDL); err != nil {
			return err
		}
	}
	// credentials 的 CHECK 约束块自带 pg_constraint 定义守卫（2026-09-05），
	// 目录命中时连验证扫描都不做，保持原样。
	_, err := d.pool.Exec(ctx, `
		-- 2026-09-05: credentials 是共享库最热表，此前这里的无条件 DROP+ADD 每次
		-- 启动都对全表做验证扫描并持 ACCESS EXCLUSIVE。守卫：约束存在且定义一致
		-- 则跳过；状态列表变更时同步更新期望的 pg_get_constraintdef 串即可自愈。
		DO $$
		BEGIN
		    IF NOT EXISTS (
		        SELECT 1 FROM pg_constraint
		        WHERE conname = 'credentials_status_check'
		          AND conrelid = 'credentials'::regclass
		          AND pg_get_constraintdef(oid) = 'CHECK ((status = ANY (ARRAY[''active''::text, ''cooling''::text, ''degraded''::text, ''quarantine''::text, ''quota_expired''::text, ''disabled''::text, ''deleted''::text])))'
		    ) THEN
		        ALTER TABLE credentials
		            DROP CONSTRAINT IF EXISTS credentials_status_check;
		        ALTER TABLE credentials
		            ADD CONSTRAINT credentials_status_check
		            CHECK (status = ANY (ARRAY[
		                'active'::text, 'cooling'::text, 'degraded'::text,
		                'quarantine'::text, 'quota_expired'::text,
		                'disabled'::text, 'deleted'::text
		            ]));
		    END IF;
		END $$;
	`)
	if err != nil {
		return err
	}
	slog.Info("provider/credential soft-delete schema ensured (migration 631)")
	return nil
}

// ensureCredentialBalanceFloor mirrors sql/migrations/startup/701_credential_balance_floor.sql.
// 2026-09-13 余额下限 + 订阅套餐额度感知列：
//   - balance_floor_usd / quota_floor_tokens / quota_floor_percent：操作员
//     配置的下限（NULL = 不启用）。bg/balance_floor_guard 周期评估，低于下限
//     写 quota_state='balance_exhausted'（reason='balance_floor'）摘出路由池，
//     充值/窗口重置后自动恢复；绝不写 manual_disabled。
//   - plan_quota_*：zhipu/minimax 套餐探测结果的展示列。
//
// 幂等：纯 ADD COLUMN IF NOT EXISTS（与 631 同级的元数据变更，热表安全），
// 末尾按 693 先例补记 schema_migrations 账本 stamp（已 stamp 时为 no-op）。

func (d *DB) ensureModelBaselineObservationHealth(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if d.tableExists(ctx, "model_baseline_price_observation_health") {
		if _, err := d.pool.Exec(ctx, `
			INSERT INTO public.schema_migrations (version, description)
			VALUES ('832', 'model_baseline_price_observation_health: per-source health of the external price observation feed')
			ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
		`); err != nil {
			return err
		}
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS public.model_baseline_price_observation_health (
		    source_url          text PRIMARY KEY,
		    last_success_at     timestamptz,
		    last_attempt_at     timestamptz,
		    consecutive_failures integer NOT NULL DEFAULT 0,
		    last_error          text,
		    observed_models     integer,
		    updated_at          timestamptz NOT NULL DEFAULT now(),
		    CONSTRAINT model_baseline_price_observation_health_nonneg
		        CHECK (consecutive_failures >= 0 AND (observed_models IS NULL OR observed_models >= 0))
		);
		CREATE INDEX IF NOT EXISTS idx_model_baseline_price_observation_health_stale
		    ON public.model_baseline_price_observation_health (last_success_at NULLS FIRST)
		    WHERE consecutive_failures > 0 OR last_success_at IS NULL;
		INSERT INTO public.schema_migrations (version, description)
		VALUES ('832', 'model_baseline_price_observation_health: per-source health of the external price observation feed')
		ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
	`)
	if err != nil {
		return err
	}
	slog.Info("model_baseline_price_observation_health ensured (migration 832)")
	return nil
}

// ensureSupplierPriceNonnegCheckConstraints mirrors sql/migrations/startup/833_supplier_price_nonneg_check.sql.
// 2026-11-11（48h 审计）：832 的姊妹缺口——同一次文件链版本水位线跳过把
// 832/833 一起越过，832 已有 ensure，833 仍缺席（211 实测四个
// cmb_price_nonneg_* 约束 0 条）⇒ 供应商价格列的负价新写入不被拒。
// 幂等：约束已齐时只补账本戳；缺失时全量重放（文件本身就是
// DROP IF EXISTS + ADD 的幂等形态，部分缺失也收敛）。表不存在 ⇒ 返回
// （该库还没走到 826，交给文件链，与 590c632db 的 to_regclass 守卫同纪律）。

func (d *DB) ensureProviderModelsCanonicalClearedAt(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if d.providerModelsCanonicalClearedAtCurrent(ctx) {
		// Still record the migration stamp: it is idempotent and does not lock
		// provider_models.
		if _, err := d.pool.Exec(ctx, providerModelsCanonicalClearedAtStamp); err != nil {
			return fmt.Errorf("ensure provider_models canonical_cleared_at: %w", err)
		}
		return nil
	}
	_, err := d.pool.Exec(ctx, providerModelsCanonicalClearedAtDDL+providerModelsCanonicalClearedAtStamp)
	if err != nil {
		return fmt.Errorf("ensure provider_models canonical_cleared_at: %w", err)
	}
	slog.Info("provider_models canonical_cleared_at ensured (migration 693)")
	return nil
}

// ensureFreediscoveryTemplateHealth mirrors sql/migrations/087-freediscovery-health-feedback.sql.
//
// 2026-09-17 PG 日志审计（本机 llm_gateway 库 184 次 42703 实测）：087 的
// provider_templates 健康反馈三列只进了仓库根迁移文件，而根迁移没有自动
// 投递通道——bg/scan_scheduler 的失败计数/自动禁用分支与
// domains/freediscovery 的模板详情查询每个周期 42703，扫描健康反馈闭环
// 空转。本 ensure 与 693 同一"二进制启动即自愈"兜底模式。
// 幂等：纯 ADD COLUMN IF NOT EXISTS + CREATE INDEX IF NOT EXISTS，
// 已应用库上为 no-op。

func (d *DB) ensureModelIntegrityEventsSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS model_integrity_events (
			id BIGSERIAL PRIMARY KEY,
			ts TIMESTAMPTZ NOT NULL DEFAULT now(),
			request_id TEXT,
			tenant_id TEXT,
			application_id INT,
			api_key_id INT,
			provider_id INT,
			provider_code TEXT,
			credential_id INT,
			client_model TEXT,
			outbound_model TEXT,
			raw_model_name TEXT,
			anomaly_type TEXT NOT NULL,
			severity TEXT NOT NULL DEFAULT 'low',
			expected_value TEXT,
			actual_value TEXT,
			sample TEXT,
			context JSONB,
			resolved BOOLEAN NOT NULL DEFAULT false,
			resolved_at TIMESTAMPTZ,
			resolution_notes TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX IF NOT EXISTS idx_model_integrity_events_ts
			ON model_integrity_events(ts DESC);
		CREATE INDEX IF NOT EXISTS idx_model_integrity_events_cred_model_type
			ON model_integrity_events(credential_id, raw_model_name, anomaly_type, ts DESC);
		CREATE INDEX IF NOT EXISTS idx_model_integrity_events_provider_type
			ON model_integrity_events(provider_id, anomaly_type, ts DESC);
		CREATE INDEX IF NOT EXISTS idx_model_integrity_events_request_id
			ON model_integrity_events(request_id)
			WHERE request_id IS NOT NULL;
		CREATE INDEX IF NOT EXISTS idx_model_integrity_events_bridge
			ON model_integrity_events(resolved, ts, anomaly_type, severity)
			WHERE NOT resolved;
	`)
	if err != nil {
		return err
	}
	// R60 S6-1（2026-09-23）定义感知守卫：RLS 已启用且策略存储定义与期望
	// 等价时跳过 ENABLE+DROP+CREATE（ENABLE 本身也要排 ACCESS EXCLUSIVE）；
	// 漂移回落原路径（策略演进照常落库）。
	miePolicyDDLs := []string{`
		CREATE POLICY model_integrity_events_tenant_isolation ON public.model_integrity_events
			USING (
				tenant_id IS NULL
				OR tenant_id = public.get_current_tenant()
			)
			WITH CHECK (
				tenant_id IS NULL
				OR tenant_id = public.get_current_tenant()
			)`, `
		CREATE POLICY model_integrity_events_super_admin ON public.model_integrity_events
			USING (current_setting('app.bypass_rls', true) = 'true')
			WITH CHECK (current_setting('app.bypass_rls', true) = 'true')`,
	}
	policyBlock := ""
	if d.rlsPoliciesCurrent(ctx, "model_integrity_events", false, miePolicyDDLs) {
		slog.Info("model_integrity_events RLS ensured (policy definition short-circuit)")
	} else {
		policyBlock = `
		ALTER TABLE model_integrity_events ENABLE ROW LEVEL SECURITY;
		DROP POLICY IF EXISTS model_integrity_events_tenant_isolation ON public.model_integrity_events;
		` + miePolicyDDLs[0] + `;
		DROP POLICY IF EXISTS model_integrity_events_super_admin ON public.model_integrity_events;
		` + miePolicyDDLs[1] + `;
		`
	}
	if policyBlock != "" {
		if _, err := d.pool.Exec(ctx, policyBlock); err != nil {
			return err
		}
	}
	slog.Info("model_integrity_events schema ensured")
	return nil
}

// ensureIntegrityFingerprintBaselineSchema (2026-07-28) mirrors
// migration 348: integrity_fingerprint_baseline table. Holds the
// historical dominant fingerprint per (cred, model) and the most recent
// dominant fingerprint so the drift worker can detect genuine
// change-point events (A → B rollout) without conflating them with
// current-window fragmentation.
//
// PRIMARY KEY (tenant_id, credential_id, raw_model_name) so the same
// physical credential can host multiple tenants in deployments that
// share a row layout. tenant_id defaults to 'default' to match the
// rest of the integrity surface.

func (d *DB) ensureModelsCanonicalStandardIQ(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if d.columnsAllPresent(ctx, "models_canonical", modelsCanonicalStandardIQColumns) {
		return nil
	}
	_, err := d.pool.Exec(ctx, modelsCanonicalStandardIQDDL)
	if err != nil {
		return err
	}
	return nil
}

// modelsCanonicalStandardIQDDL 是 ensureModelsCanonicalStandardIQ 的 DDL 本体，
// 提成常量让真库门能逐字执行它做负控（db/boot_ensure_hot_table_guard_test.go）。
const modelsCanonicalStandardIQDDL = `
		ALTER TABLE models_canonical
		    ADD COLUMN IF NOT EXISTS standard_iq numeric(5,2),
		    ADD COLUMN IF NOT EXISTS standard_iq_source text DEFAULT 'artificialanalysis',
		    ADD COLUMN IF NOT EXISTS standard_iq_updated_at timestamptz;
		COMMENT ON COLUMN models_canonical.standard_iq IS '标准智商值（0-100，来自评测站点，默认 Artificial Analysis Intelligence Index）';
		COMMENT ON COLUMN models_canonical.standard_iq_source IS '标准智商数据来源标签，如 artificialanalysis / artificialanalysis-v4.1.1 / manual';
	`

// ensureModelIQSchema (2026-08-11) mirrors migration 350 parts 2-3:
//   - model_iq_runs: append-only per-node IQ test runs (one row per test),
//     supports the "供应商模型列表点击查看不同时点智商值" feature.
//   - node_iq_latest: 1:1 cache of latest + aggregate IQ per node, read by
//     the provider model list and the provider-quality ModelIQ dimension.
//
// Node identity is (credential_id, raw_model_name), matching node_probe_state;
// no FK so binding rename/rewrite paths are unaffected. Idempotent.

func (d *DB) ensureModelIQSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS model_iq_runs (
			id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			credential_id   bigint NOT NULL,
			provider_id     bigint NOT NULL,
			raw_model_name  text NOT NULL,
			canonical_id    bigint,
			benchmark_type  text NOT NULL DEFAULT 'mmlu_lite',
			total_questions integer NOT NULL DEFAULT 0,
			correct_count   integer NOT NULL DEFAULT 0,
			accuracy        numeric(5,2) NOT NULL DEFAULT 0,
			stability       numeric(5,2),
			latency_p95     integer,
			overall_score   numeric(5,2) NOT NULL DEFAULT 0,
			grade           text,
			probe_kind      text NOT NULL DEFAULT 'direct',
			trigger_kind    text NOT NULL DEFAULT 'scheduled',
			status          text NOT NULL DEFAULT 'success',
			error           text,
			tested_at       timestamptz NOT NULL DEFAULT now(),
			created_at      timestamptz NOT NULL DEFAULT now(),
			CONSTRAINT model_iq_runs_probe_kind_check CHECK (probe_kind IN ('gateway','direct','mock')),
			CONSTRAINT model_iq_runs_trigger_kind_check CHECK (trigger_kind IN ('scheduled','on_demand','anomaly')),
			CONSTRAINT model_iq_runs_status_check CHECK (status IN ('success','partial','failed'))
		);
		CREATE INDEX IF NOT EXISTS idx_model_iq_runs_node_time
			ON model_iq_runs(credential_id, raw_model_name, tested_at DESC);
		CREATE INDEX IF NOT EXISTS idx_model_iq_runs_provider_time
			ON model_iq_runs(provider_id, tested_at DESC);
		CREATE INDEX IF NOT EXISTS idx_model_iq_runs_canonical_time
			ON model_iq_runs(canonical_id, tested_at DESC);

		CREATE TABLE IF NOT EXISTS node_iq_latest (
			credential_id   bigint NOT NULL,
			raw_model_name  text NOT NULL,
			overall_score   numeric(5,2),
			grade           text,
			sample_count    integer NOT NULL DEFAULT 0,
			avg_score       numeric(5,2),
			min_score       numeric(5,2),
			max_score       numeric(5,2),
			tested_at       timestamptz,
			updated_at      timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (credential_id, raw_model_name)
		);
	`)
	if err != nil {
		return err
	}
	slog.Info("model_iq schema ensured")
	return nil
}


func (d *DB) ensureTenantModelPoliciesSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// R60 S6-1（2026-09-23）定义感知守卫：两张表的 RLS 策略与审计触发器
	// 拆为三段守卫块，存储定义（pg_policies.qual / pg_get_triggerdef）与
	// 期望等价时跳过；漂移回落原 DROP+CREATE 路径。
	tmpPolicyDDL := `
		CREATE POLICY tenant_isolation_tmp ON public.tenant_model_policies
		    USING ((tenant_id)::text = (public.get_current_tenant())::text)`
	tmpAuditPolicyDDL := `
		CREATE POLICY tenant_isolation_tmp_audit ON public.tenant_model_policies_audit
		    USING ((tenant_id)::text = (public.get_current_tenant())::text
		           OR (tenant_id) IS NULL)`
	tmpAuditTriggerDDL := `
		CREATE TRIGGER tenant_model_policies_audit_trg
		    AFTER INSERT OR UPDATE OR DELETE ON tenant_model_policies
		    FOR EACH ROW EXECUTE FUNCTION tenant_model_policies_audit_fn()`
	sql := `
		CREATE TABLE IF NOT EXISTS tenant_model_policies (
		    id              BIGSERIAL PRIMARY KEY,
		    tenant_id       VARCHAR(64) NOT NULL REFERENCES tenants(code) ON DELETE CASCADE,
		    canonical_name  TEXT NOT NULL,
		    reason          TEXT NOT NULL DEFAULT '',
		    created_by      VARCHAR(128) NOT NULL DEFAULT '',
		    deleted_at      TIMESTAMPTZ,
		    deleted_by      VARCHAR(128),
		    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
		    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
		    UNIQUE (tenant_id, canonical_name),
		    CHECK (canonical_name <> '')
		);
		CREATE INDEX IF NOT EXISTS idx_tmp_tenant_active
		    ON tenant_model_policies (tenant_id) WHERE deleted_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_tmp_canonical
		    ON tenant_model_policies (canonical_name);
`
	if d.rlsPoliciesCurrent(ctx, "tenant_model_policies", false, []string{tmpPolicyDDL}) {
		slog.Info("tenant_model_policies RLS ensured (policy definition short-circuit)")
	} else {
		sql += `
		ALTER TABLE tenant_model_policies ENABLE ROW LEVEL SECURITY;
		DROP POLICY IF EXISTS tenant_isolation_tmp ON public.tenant_model_policies;
		` + tmpPolicyDDL + `;
`
	}
	// 2026-11-27 形状感知守卫：视图按库内现值重建，不写死列清单。
	// 背景：迁移 1004（三级配额制轮）把 tenant_model_policies_active 追加到 8 列
	//（尾部 mode），而本 ensure 原先写死 7 列 ⇒ 库已是 8 列时 CREATE OR REPLACE
	// 视图缩列 ⇒ PG 42P16「cannot drop columns from view」⇒ boot 失败
	//（211 生产库实测 2026-11-27 21:53 chase 部署 abort：boot 重试报
	// cannot drop columns from view (SQLSTATE 42P16)；上游同日以 52ae9c32f
	// 把 ensure 写死成 8 列修复——本守卫与其等价且更稳：fresh 无 mode 建 7 列，
	// 1004 之后视图保持 8 列不动，两边声明互不冲突；读侧 checker 按列名
	// SELECT，视图多一列无害）。
	//
	// ★★★ 2026-12-02 修：★ 这个守卫的**判据取错了对象** ★★★
	// ⇒ 视图是由**表**派生的 ⇒ ⇒ **判据必须探【表】、★ 不能探【视图】**
	// ⇒ ⇒ 原实现探「视图有没有 mode 列」、★ 而它在「视图没有 mode 列」时建
	//     **含 mode 的**视图 ⇒ ⇒ ⇒ **而表没有 mode 列时、★ 这条 DDL 直接引用
	//     一个不存在的列** ⇒ ⇒ **PG 42703「column "mode" does not exist」**
	//     ⇒ ⇒ **boot 直接失败**（★ 实测：★ 真库契约门
	//     `TestDDLSkipGuardsAgainstRealPostgres` 在**全新空库**上即复现 ★）
	// ⇒ ⇒ 而「表无 mode」正是**迁移 1004 还没跑过**的那种形态（★ 实测：★
	//     本地库的 `schema_migrations` 里没有 1004 的记录、★ 表实测 9 列无
	//     mode ★）⇒ ⇒ **⇒ 两种形态都必须能 boot** ⇒ ⇒ 判据改成探【表】：
	//     ★ **表有 mode** ⇒ 视图 8 列（★ 与迁移 1004 同形 ★）
	//     ★ **表无 mode** ⇒ 视图 7 列（★ 不引用任何不存在的列 ★）
	// ⇒ ⇒ ★ **不替 installer 跑迁移 1004 去加列**（★ 那是迁移的职责 ★）
	//     ⇒ ★ 本 ensure 只保证「表与视图形状自洽、★ 不阻断 boot」
	tableHasMode := false
	if err := d.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_attribute a
			JOIN pg_class c ON c.oid = a.attrelid
			WHERE c.relname = 'tenant_model_policies'
			  AND c.relkind IN ('r','p')
			  AND a.attname = 'mode' AND a.attnum > 0 AND NOT a.attisdropped
		)`).Scan(&tableHasMode); err != nil {
		return fmt.Errorf("probe tenant_model_policies shape: %w", err)
	}
	viewHasMode := false
	if err := d.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_attribute a
			JOIN pg_class c ON c.oid = a.attrelid
			WHERE c.relname = 'tenant_model_policies_active'
			  AND c.relkind IN ('v','m')
			  AND a.attname = 'mode' AND a.attnum > 0 AND NOT a.attisdropped
		)`).Scan(&viewHasMode); err != nil {
		return fmt.Errorf("probe tenant_model_policies_active shape: %w", err)
	}
	switch {
	case tableHasMode:
		// ★ 表有 mode ⇒ 视图 8 列（★ 追加列合法、★ 幂等替换安全 ★）
		sql += `
		CREATE OR REPLACE VIEW tenant_model_policies_active AS
		    SELECT id, tenant_id, canonical_name, reason, created_by,
		           created_at, updated_at, mode
		    FROM tenant_model_policies
		    WHERE deleted_at IS NULL;
`
	case viewHasMode:
		// ★ 异常态：★ 视图引用了表没有的列（★ PG 里不可能出现、★ 纯防御 ★）
		// ⇒ ★ 不动视图（★ 替换成 7 列会触发 42P16「cannot drop columns」★）
	default:
		// ★ 表无 mode ⇒ 视图 7 列（★ 不引用任何不存在的列 ★）
		sql += `
		CREATE OR REPLACE VIEW tenant_model_policies_active AS
		    SELECT id, tenant_id, canonical_name, reason, created_by,
		           created_at, updated_at
		    FROM tenant_model_policies
		    WHERE deleted_at IS NULL;
`
	}
	sql += `
		CREATE TABLE IF NOT EXISTS tenant_model_policies_audit (
		    id              BIGSERIAL PRIMARY KEY,
		    ts              TIMESTAMPTZ NOT NULL DEFAULT now(),
		    action          TEXT NOT NULL CHECK (action IN ('insert','update','delete','undelete')),
		    policy_id       BIGINT,
		    tenant_id       TEXT,
		    canonical_name  TEXT,
		    reason          TEXT,
		    actor           TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_tmp_audit_ts ON tenant_model_policies_audit (ts DESC);
		CREATE INDEX IF NOT EXISTS idx_tmp_audit_tenant_ts ON tenant_model_policies_audit (tenant_id, ts DESC);
`
	if d.rlsPoliciesCurrent(ctx, "tenant_model_policies_audit", false, []string{tmpAuditPolicyDDL}) {
		slog.Info("tenant_model_policies_audit RLS ensured (policy definition short-circuit)")
	} else {
		sql += `
		ALTER TABLE tenant_model_policies_audit ENABLE ROW LEVEL SECURITY;
		DROP POLICY IF EXISTS tenant_isolation_tmp_audit ON public.tenant_model_policies_audit;
		` + tmpAuditPolicyDDL + `;
`
	}
	sql += `
		CREATE OR REPLACE FUNCTION tenant_model_policies_audit_fn()
		RETURNS TRIGGER AS $$
		DECLARE
		    v_actor TEXT := COALESCE(
		        NULLIF(current_setting('app.current_admin', true), ''),
		        'system'
		    );
		BEGIN
		    IF (TG_OP = 'INSERT') THEN
		        INSERT INTO tenant_model_policies_audit
		            (action, policy_id, tenant_id, canonical_name, reason, actor)
		        VALUES
		            ('insert', NEW.id, NEW.tenant_id, NEW.canonical_name, NEW.reason, v_actor);
		        RETURN NEW;
		    ELSIF (TG_OP = 'UPDATE') THEN
		        IF NEW.deleted_at IS DISTINCT FROM OLD.deleted_at THEN
		            IF NEW.deleted_at IS NULL THEN
		                INSERT INTO tenant_model_policies_audit
		                    (action, policy_id, tenant_id, canonical_name, reason, actor)
		                VALUES
		                    ('undelete', NEW.id, NEW.tenant_id, NEW.canonical_name, NEW.reason, v_actor);
		            ELSE
		                INSERT INTO tenant_model_policies_audit
		                    (action, policy_id, tenant_id, canonical_name, reason, actor)
		                VALUES
		                    ('delete', NEW.id, NEW.tenant_id, NEW.canonical_name, NEW.reason, v_actor);
		            END IF;
		        ELSIF NEW.reason IS DISTINCT FROM OLD.reason
		              OR NEW.canonical_name IS DISTINCT FROM OLD.canonical_name
		        THEN
		            INSERT INTO tenant_model_policies_audit
		                (action, policy_id, tenant_id, canonical_name, reason, actor)
		            VALUES
		                ('update', NEW.id, NEW.tenant_id, NEW.canonical_name, NEW.reason, v_actor);
		        END IF;
		        RETURN NEW;
		    ELSIF (TG_OP = 'DELETE') THEN
		        INSERT INTO tenant_model_policies_audit
		            (action, policy_id, tenant_id, canonical_name, reason, actor)
		        VALUES
		            ('delete', OLD.id, OLD.tenant_id, OLD.canonical_name, OLD.reason, v_actor);
		        RETURN OLD;
		    END IF;
		    RETURN NULL;
		END;
		$$ LANGUAGE plpgsql;
`
	if d.triggersCurrent(ctx, "tenant_model_policies", []string{tmpAuditTriggerDDL}) {
		slog.Info("tenant_model_policies audit trigger ensured (trigger definition short-circuit)")
	} else {
		sql += `
		DROP TRIGGER IF EXISTS tenant_model_policies_audit_trg ON tenant_model_policies;
		` + tmpAuditTriggerDDL + `;
`
	}
	_, err := d.pool.Exec(ctx, sql)
	if err != nil {
		return err
	}
	slog.Info("tenant_model_policies schema ensured (table + RLS + active view + audit trigger)")
	return nil
}

// ensureSupplementalRLS — Round 48 (2026-06-21)
//
// Adds RLS policies to tables whose CREATE TABLE statements live in
// earlier migrations owned by other projects (022/023 settings,
// 025 tool_registry). Without this, pg-rls-lint flags L1 for the
// five pre-existing tenant-scoped tables and the cross-tenant
// defense-in-depth guarantee is missing in production.
//
// Idempotent (definition-guarded since R60 S6-1, 2026-09-23): per-table
// ENABLE RLS + DROP/CREATE POLICY blocks are skipped when the stored policy
// definition (pg_policies.qual) is canonically equal to the expected one —
// existence checks alone would strand policy evolution on existing installs.
// Any drift replays the original block; final state is identical either way.

