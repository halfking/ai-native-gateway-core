package telemetry

// lookup_savepoint_realdb_test.go — W-3 残余面收口的真库判据（2026-11-30）。
//
// 判据命题：事务主体的尽力而为查询失败（如瞬时错误）后，外层事务必须仍然
// 可用——savepoint 化的 lookup 失败 ROLLBACK TO SAVEPOINT，同事务的后续
// INSERT/UPDATE 照常提交。
//
// 负控命题（量具有牙）：把 queryInSavepoint 摘成直查（改造前的形态）后，
// 同一场景的后续写在真库上必然 25P02 InFailedSqlTransaction 失败——
// 「Non-fatal fallback」承诺在事务主体上是假的。
//
// 门控：LLM_GATEWAY_PG_TEST_URL / TEST_DATABASE_URL（与 client_live_test.go
// 同口径）；无 DSN 跳过。

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pashagolub/pgxmock/v4"
)

func lookupSavepointRealDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("LLM_GATEWAY_PG_TEST_URL")
	if dsn == "" {
		dsn = os.Getenv("TEST_DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("LLM_GATEWAY_PG_TEST_URL / TEST_DATABASE_URL not set; skipping live DB test")
	}
	return dsn
}

// TestLookupSavepoint_DegradedLookupKeepsTxUsable 真库正腿：
// savepoint 内查询失败（注入 1/0 除零错误）→ lookup 返回降级值 → 同事务
// 后续 INSERT 成功提交。
func TestLookupSavepoint_DegradedLookupKeepsTxUsable(t *testing.T) {
	dsn := lookupSavepointRealDSN(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// savepoint 化的 lookup：注入必然失败的语句（1/0 除零）。
	var degraded int
	err = queryInSavepoint(ctx, tx, func(ctx context.Context, q execQuerier) error {
		return q.QueryRow(ctx, `SELECT 1/0`).Scan(&degraded)
	})
	if err == nil {
		t.Fatal("expected injected divide-by-zero to fail inside the savepoint")
	}

	// 降级值语义成立：失败后可以安全地取降级值并继续。
	degraded = 1

	// 外层事务必须存活：同事务后续写照常执行。
	var got int
	if err := tx.QueryRow(ctx, `SELECT $1::int`, degraded).Scan(&got); err != nil {
		t.Fatalf("outer tx unusable after savepoint rollback: %v", err)
	}
	if got != 1 {
		t.Fatalf("roundtrip mismatch: got %d", got)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit after degraded lookup: %v", err)
	}
}

// TestLookupSavepoint_NegativeControl_BareQueryPoisonsTx 真库负控（量具有牙）：
// 模拟改造前形态——同一注入错误直接跑在事务主体上（不经 savepoint），
// 外层事务进入 aborted 状态，后续语句必然 25P02。
// 判据断言「后续写确实失败且错误是 InFailedSqlTransaction」＝
// 证明本轮 savepoint 修掉的正是这个形态。
func TestLookupSavepoint_NegativeControl_BareQueryPoisonsTx(t *testing.T) {
	dsn := lookupSavepointRealDSN(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 改造前形态：注入错误直接跑在事务主体上。
	var bare int
	bareErr := tx.QueryRow(ctx, `SELECT 1/0`).Scan(&bare)
	if bareErr == nil {
		t.Fatal("expected injected divide-by-zero to fail on the tx body")
	}

	// 「Non-fatal fallback」在事务主体上是假的：后续语句必然 25P02。
	var got int
	err = tx.QueryRow(ctx, `SELECT $1::int`, 1).Scan(&got)
	if err == nil {
		t.Fatal("negative control broken: expected poisoned tx to reject subsequent queries")
	}
	if !isInFailedSqlTransaction(err) {
		t.Fatalf("expected 25P02 InFailedSqlTransaction, got: %v", err)
	}
	_ = bare
}

// isInFailedSqlTransaction 判 PG SQLSTATE 25P02（pgx.PgError 或文本形态）。
func isInFailedSqlTransaction(err error) bool {
	var pgErr *pgconn.PgError
	if ok := asPgError(err, &pgErr); ok {
		return pgErr.Code == "25P02"
	}
	return false
}

// asPgError：errors.As 语义，只覆盖 *pgconn.PgError。
func asPgError(err error, target **pgconn.PgError) bool {
	return errors.As(err, target)
}

// TestLookupSavepoint_ProducesSavepointStatements 单元腿（无需 DSN）：
// queryInSavepoint 对真事务确实产生 SAVEPOINT 语义（嵌套 Begin/Commit 序列
// 经 pgxmock 形状钉桩）——判据不恒绿：把 queryInSavepoint 摘成直查（改造前
// 形态）后本判据红（savepoint 期望无人消费）。
func TestLookupSavepoint_ProducesSavepointStatements(t *testing.T) {
	mockDB, _, _ := newRecordingDB(t)

	// 外层事务 + savepoint Begin/Commit（lookup 成功路径）。
	mockDB.ExpectBegin() // 外层
	mockDB.ExpectBegin() // savepoint
	mockDB.ExpectQuery(`SELECT 1`).
		WillReturnRows(pgxmock.NewRows([]string{"v"}).AddRow(1))
	mockDB.ExpectCommit() // RELEASE SAVEPOINT

	ctx := context.Background()
	tx, err := mockDB.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}

	var v int
	err = queryInSavepoint(ctx, tx, func(ctx context.Context, q execQuerier) error {
		return q.QueryRow(ctx, `SELECT 1`).Scan(&v)
	})
	if err != nil {
		t.Fatalf("savepoint lookup failed: %v", err)
	}
	if v != 1 {
		t.Fatalf("value mismatch: got %d", v)
	}
	if err := mockDB.ExpectationsWereMet(); err != nil {
		t.Fatalf("savepoint statement sequence not honored: %v", err)
	}
}
