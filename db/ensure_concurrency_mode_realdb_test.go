package db

// ensure_concurrency_mode_realdb_test.go —— 1023 同口径的启动期回归（真库）。
//
// ensureConcurrencyMode 旧版在 4 列已在位时短路，并在执行路径上重建 479 的
// 四值约束 credentials_concurrency_mode_check。带该约束的存量库（实测
// llmgw_scope_1224_test 形态）写入 'rpm_and_concurrent' 会被 23514 拒绝，
// 而 4 列在场又让短路直接跳过修复。本测试用一次性空库钉住修复行为：
//
//	旧四值约束在位 ⇒ composite 写入必然 23514（前置负控）
//	ensureConcurrencyMode ⇒ 旧约束移除、两条 1023 约束建成
//	composite 双限额写入通过；缺限额/非法模式仍 23514（正向 + 反向）
//	再跑一次 ensureConcurrencyMode ⇒ 幂等
//
// 无 TEST_DATABASE_URL / TEST_DB_URL 时跳过（scratchPool 自带一次性空库）。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func concurrencyModeSQLState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func TestEnsureConcurrencyModeReplacesLegacyFourValueCheck(t *testing.T) {
	pool := scratchPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if _, err := pool.Exec(ctx, `
		CREATE TABLE public.credentials (
			id bigserial PRIMARY KEY,
			concurrency_mode text NOT NULL DEFAULT 'concurrency',
			tpm_limit int,
			max_queue_depth int,
			max_queue_wait_ms int,
			rpm_limit int,
			concurrency_limit int
		);
		ALTER TABLE public.credentials
			ADD CONSTRAINT credentials_concurrency_mode_check
			CHECK (concurrency_mode IN ('concurrency','rpm','tpm','disabled'));
	`); err != nil {
		t.Fatalf("seed legacy credentials table: %v", err)
	}
	// 前置负控：旧四值约束真的会拒绝复合模式（否则本测试没有牙齿）。
	if _, err := pool.Exec(ctx, `
		INSERT INTO public.credentials (concurrency_mode, rpm_limit, concurrency_limit)
		VALUES ('rpm_and_concurrent', 10, 5)
	`); concurrencyModeSQLState(err) != "23514" {
		t.Fatalf("precondition: legacy four-value CHECK must reject rpm_and_concurrent with 23514, got %v", err)
	}

	d := &DB{pool: pool}
	if d.credentialsConcurrencyModeInPlace(ctx) {
		t.Fatal("precondition: legacy constraint state must not be reported as in place")
	}
	if err := d.ensureConcurrencyMode(ctx); err != nil {
		t.Fatalf("ensureConcurrencyMode: %v", err)
	}
	if !d.credentialsConcurrencyModeInPlace(ctx) {
		t.Fatal("after ensureConcurrencyMode the 1023 constraints must be the in-force catalog state")
	}

	var oldCount, modeCount, limitsCount int
	if err := pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM pg_constraint
		    WHERE conrelid = 'public.credentials'::regclass
		      AND conname = 'credentials_concurrency_mode_check'),
		  (SELECT count(*) FROM pg_constraint
		    WHERE conrelid = 'public.credentials'::regclass
		      AND conname = 'chk_credentials_concurrency_mode'
		      AND pg_get_constraintdef(oid) LIKE '%rpm_and_concurrent%'),
		  (SELECT count(*) FROM pg_constraint
		    WHERE conrelid = 'public.credentials'::regclass
		      AND conname = 'chk_credentials_rpm_and_concurrent_limits')
	`).Scan(&oldCount, &modeCount, &limitsCount); err != nil {
		t.Fatalf("read constraints: %v", err)
	}
	if oldCount != 0 || modeCount != 1 || limitsCount != 1 {
		t.Fatalf("constraints after ensure: legacy=%d mode=%d limits=%d, want 0/1/1", oldCount, modeCount, limitsCount)
	}

	// 正向：复合模式 + 双限额可写入。
	if _, err := pool.Exec(ctx, `
		INSERT INTO public.credentials (concurrency_mode, rpm_limit, concurrency_limit)
		VALUES ('rpm_and_concurrent', 10, 5)
	`); err != nil {
		t.Fatalf("composite insert with both limits must succeed: %v", err)
	}

	// 反向：缺任一限额、或非法模式，都必须被约束拒绝。
	cases := []struct {
		name string
		sql  string
	}{
		{"missing rpm_limit", `INSERT INTO public.credentials (concurrency_mode, rpm_limit, concurrency_limit) VALUES ('rpm_and_concurrent', NULL, 5)`},
		{"zero concurrency_limit", `INSERT INTO public.credentials (concurrency_mode, rpm_limit, concurrency_limit) VALUES ('rpm_and_concurrent', 10, 0)`},
		{"unknown mode", `INSERT INTO public.credentials (concurrency_mode, rpm_limit, concurrency_limit) VALUES ('bogus', 10, 5)`},
	}
	for _, tc := range cases {
		if _, err := pool.Exec(ctx, tc.sql); concurrencyModeSQLState(err) != "23514" {
			t.Errorf("%s: want 23514, got %v", tc.name, err)
		}
	}

	// 幂等：再跑一遍不报错、约束仍在位。
	if err := d.ensureConcurrencyMode(ctx); err != nil {
		t.Fatalf("second ensureConcurrencyMode: %v", err)
	}
	if !d.credentialsConcurrencyModeInPlace(ctx) {
		t.Fatal("second run must keep 1023 constraints in place")
	}
}
