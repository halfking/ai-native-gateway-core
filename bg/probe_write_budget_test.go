package bg

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type probeWriteTrace struct{ acquire func(context.Context) }

func (t probeWriteTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (probeWriteTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (t probeWriteTrace) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	t.acquire(ctx)
	return ctx
}
func (probeWriteTrace) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {}

// Observe the real pool-acquisition boundary without contacting a database.
// SQL persistence is deliberately not claimed by this context-budget test.
func probeWriteTestPool(t *testing.T, acquire func(context.Context)) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig("postgres://test@127.0.0.1:1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MinConns, cfg.MaxConns = 0, 1
	cfg.ConnConfig.Tracer = probeWriteTrace{acquire: acquire}
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("test forbids database connection")
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestWriteHealthGetsBudgetAfterProbeDeadline(t *testing.T) {
	for _, observation := range []bool{true, false} {
		t.Run(map[bool]string{true: "observation", false: "conclusive"}[observation], func(t *testing.T) {
			var calls atomic.Int32
			pool := probeWriteTestPool(t, func(ctx context.Context) {
				calls.Add(1)
				deadline, bounded := ctx.Deadline()
				if ctx.Err() != nil || !bounded || time.Until(deadline) < 4*time.Second || time.Until(deadline) > 5*time.Second {
					t.Errorf("persistence inherited exhausted budget: err=%v bounded=%v remaining=%s", ctx.Err(), bounded, time.Until(deadline))
				}
			})
			ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			defer cancel()
			(&CredentialProbeV2{db: pool}).writeHealth(ctx, 7, probeResult{ObservationOnly: observation, HealthStatus: "healthy", AvailabilityState: "ready"})
			if calls.Load() != 1 {
				t.Fatalf("pool acquisitions=%d, want one real writer attempt", calls.Load())
			}
		})
	}
}

func TestWriteHealthExplicitCancellationStopsWrites(t *testing.T) {
	var calls atomic.Int32
	pool := probeWriteTestPool(t, func(context.Context) { calls.Add(1) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	(&CredentialProbeV2{db: pool}).writeHealth(ctx, 7, probeResult{HealthStatus: "healthy", AvailabilityState: "ready"})
	if calls.Load() != 0 {
		t.Fatalf("cancelled probe entered persistence %d times", calls.Load())
	}
}

func TestWriteHealthPropagatesCancellationDuringPersistence(t *testing.T) {
	entered, done := make(chan struct{}), make(chan struct{})
	pool := probeWriteTestPool(t, func(ctx context.Context) { close(entered); <-ctx.Done() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		defer close(done)
		(&CredentialProbeV2{db: pool}).writeHealth(ctx, 7, probeResult{ObservationOnly: true})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("writer never entered pool")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("explicit cancellation did not stop persistence")
	}
}

type probeAuditBudgetDB struct{ inspect func(context.Context) error }

func (db probeAuditBudgetDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("INSERT 0 1"), db.inspect(ctx)
}

func TestSyncAuditHasOwnBudgetAfterSlowGateway(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	var inserts int
	w := &NodeProbeWorker{baseURL: srv.URL, apiKey: "test", client: srv.Client(), auditDB: probeAuditBudgetDB{inspect: func(ctx context.Context) error {
		inserts++
		deadline, bounded := ctx.Deadline()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !bounded || time.Until(deadline) < 4*time.Second || time.Until(deadline) > 5*time.Second {
			t.Errorf("audit budget bounded=%v remaining=%s", bounded, time.Until(deadline))
		}
		return nil
	}}}
	bookCtx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	gw := w.probeGateway(bookCtx, 7, "test")
	if !errors.Is(bookCtx.Err(), context.DeadlineExceeded) || gw.ok {
		t.Fatalf("slow gateway failed to consume bookkeeping context: ctx=%v round=%+v", bookCtx.Err(), gw)
	}
	if err := w.emitSyncAudit(bookCtx, 7, "test", nodeProbeRoundResult{ok: true}, gw, time.Now(), "request"); err != nil {
		t.Fatal(err)
	}
	if inserts != 1 {
		t.Fatalf("audit inserts=%d", inserts)
	}
}

func TestSyncAuditRetainsCompletedEvidenceAfterCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := &NodeProbeWorker{auditDB: probeAuditBudgetDB{inspect: func(ctx context.Context) error { return ctx.Err() }}}
	if err := w.emitSyncAudit(ctx, 7, "test", nodeProbeRoundResult{ok: true}, nodeProbeRoundResult{}, time.Now(), "request"); err != nil {
		t.Fatal(err)
	}
}

func TestWriteHealthHardQuotaPreservesNewerStatePG(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TEMP TABLE credentials(
 id int, health_status text, health_error text, health_checked_at timestamptz,
 health_latency_ms int, health_probe_model text, health_source text,
 availability_state text, availability_recover_at timestamptz, quota_state text,
 quota_recover_at timestamptz, lifecycle_status text, auto_disabled_at timestamptz,
 auto_enabled_at timestamptz, auto_enabled_reason text, auto_disabled_reason text,
 state_reason_code text, state_reason_detail text, state_updated_at timestamptz,
 last_probe_at timestamptz, probe_consecutive_failures int, last_probe_success boolean, manual_disabled boolean);
 INSERT INTO credentials(id,lifecycle_status,quota_state,availability_state,health_status,state_updated_at,state_reason_code)
 VALUES(7,'active','permanently_exhausted','suspended','warning',now(),'quota_permanent')`)
	if err != nil {
		t.Fatal(err)
	}
	(&CredentialProbeV2{db: pool}).writeHealth(ctx, 7, probeResult{HealthStatus: "unreachable", AvailabilityState: "auth_failed", EvidenceAt: time.Now().Add(-time.Minute)})
	var state, health string
	var booked bool
	err = pool.QueryRow(ctx, `SELECT availability_state, health_status,
 last_probe_at IS NOT NULL AND probe_consecutive_failures=1 AND last_probe_success IS FALSE
 FROM credentials WHERE id=7`).Scan(&state, &health, &booked)
	if err != nil {
		t.Fatal(err)
	}
	if state != "suspended" || health != "warning" || !booked {
		t.Fatalf("state=%s health=%s booked=%v", state, health, booked)
	}
}

// TestWriteHealthHardQuotaFreshEvidenceUpdatesHealthPG 钉住回退更新的另一半语义：
// 证据不旧于库内裁决时，硬配额失败探测仍必须把健康/可用性面写进去
// （否则 health_error/health_checked_at 永久陈旧），同时原因两列仍归配额事件。
func TestWriteHealthHardQuotaFreshEvidenceUpdatesHealthPG(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TEMP TABLE credentials(
 id int, health_status text, health_error text, health_checked_at timestamptz,
 health_latency_ms int, health_probe_model text, health_source text,
 availability_state text, availability_recover_at timestamptz, quota_state text,
 quota_recover_at timestamptz, lifecycle_status text, auto_disabled_at timestamptz,
 auto_enabled_at timestamptz, auto_enabled_reason text, auto_disabled_reason text,
 state_reason_code text, state_reason_detail text, state_updated_at timestamptz,
 last_probe_at timestamptz, probe_consecutive_failures int, last_probe_success boolean, manual_disabled boolean);
 INSERT INTO credentials(id,lifecycle_status,quota_state,availability_state,health_status,state_updated_at,state_reason_code)
 VALUES(7,'active','permanently_exhausted','suspended','warning',now() - interval '5 minutes','quota_permanent')`)
	if err != nil {
		t.Fatal(err)
	}
	(&CredentialProbeV2{db: pool}).writeHealth(ctx, 7, probeResult{
		HealthStatus:      "unreachable",
		HealthError:       "probe failed: upstream 401",
		HealthLatencyMs:   42,
		HealthProbeModel:  "gpt-4o-mini",
		HealthSource:      "probe",
		AvailabilityState: "auth_failed",
		EvidenceAt:        time.Now(),
	})
	var state, health, healthErr, source, reason, model string
	var latency int
	var checked, updated bool
	err = pool.QueryRow(ctx, `SELECT availability_state, health_status, COALESCE(health_error,''),
 COALESCE(health_source,''), COALESCE(state_reason_code,''), COALESCE(health_probe_model,''), health_latency_ms,
 health_checked_at IS NOT NULL, state_updated_at > now() - interval '1 minute'
 FROM credentials WHERE id=7`).Scan(&state, &health, &healthErr, &source, &reason, &model, &latency, &checked, &updated)
	if err != nil {
		t.Fatal(err)
	}
	if state != "auth_failed" || health != "unreachable" || healthErr != "probe failed: upstream 401" ||
		source != "probe" || model != "gpt-4o-mini" || latency != 42 || !checked || !updated {
		t.Fatalf("state=%q health=%q err=%q source=%q model=%q latency=%d checked=%v updated=%v",
			state, health, healthErr, source, model, latency, checked, updated)
	}
	if reason != "quota_permanent" {
		t.Fatalf("state_reason_code=%q, want quota_permanent (quota event owns reason columns)", reason)
	}
}
