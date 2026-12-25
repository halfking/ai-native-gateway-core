package bg

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestPullForwardFutureReadyTaskSQLGuards pins the safety guards of the
// dedup-conflict pull-forward (2026-12-25 211 evidence: credential 99564 /
// __gwload_20261221__standard-beta, credential_probe_queue row 8796705,
// next_run_at=2027-01-01 occupying the dedup key; Enqueue returned duplicate
// forever and the pair was never probed again).
//
// Required semantics:
//  1. Only a ready row for this dedup_key is touched (running rows belong to a
//     worker and must never be rescheduled underneath it).
//  2. Only rows scheduled beyond the 24h horizon are pulled — a row due within
//     the TTL (or on a legitimate 6h protocol/model-not-served park) is owned
//     by the queue and left alone. The horizon was added after the first
//     deploy re-probed credential 62's 6h-parked glm pairs every 1-3 minutes.
//  3. A credential inside an active quota-exhaustion window with a future
//     quota_recover_at keeps its deliberate quotaResetAlignedBackoff pin.
//  4. The pulled row lands at the submitted schedule (never later) and gets a
//     fresh TTL so Claim can pick it up.
func TestPullForwardFutureReadyTaskSQLGuards(t *testing.T) {
	sql := pullForwardFutureReadyTaskSQL()
	mustContain := []string{
		"UPDATE credential_probe_queue q",
		"next_run_at = LEAST(q.next_run_at, $2)",
		"expires_at = GREATEST($2, now()) + $3::interval",
		"WHERE q.dedup_key = $1",
		"AND q.status = 'ready'",
		"AND q.next_run_at > now() + $4::interval",
		"NOT EXISTS (",
		"FROM credentials c",
		"c.id = q.credential_id",
		"c.quota_state IN ('periodic_exhausted', 'balance_exhausted', 'permanently_exhausted')",
		"c.quota_recover_at IS NOT NULL",
		"c.quota_recover_at > now()",
		"RETURNING q.id",
	}
	for _, want := range mustContain {
		if !strings.Contains(sql, want) {
			t.Fatalf("pullForwardFutureReadyTaskSQL missing %q in:\n%s", want, sql)
		}
	}
	if probeQueuePullForwardHorizon != 24*time.Hour {
		t.Fatalf("probeQueuePullForwardHorizon = %s, want 24h (longest legitimate park is 6h)", probeQueuePullForwardHorizon)
	}
}

// TestPullForwardFutureReadyTaskContract runs Enqueue against a disposable
// PostgreSQL (TEST_PG_URL must point at a disposable database — never a shared
// or production one). It creates only the two tables the dedup branch reads.
func TestPullForwardFutureReadyTaskContract(t *testing.T) {
	url := os.Getenv("TEST_PG_URL")
	if url == "" {
		t.Skip("TEST_PG_URL not set — pull-forward SQL semantics pin skipped")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect TEST_PG_URL: %v", err)
	}
	defer pool.Close()

	preCred := false
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.credentials') IS NOT NULL`).Scan(&preCred); err != nil {
		t.Fatalf("probe credentials pre-existence: %v", err)
	}
	preQueue := false
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.credential_probe_queue') IS NOT NULL`).Scan(&preQueue); err != nil {
		t.Fatalf("probe credential_probe_queue pre-existence: %v", err)
	}
	preProv := false
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.providers') IS NOT NULL`).Scan(&preProv); err != nil {
		t.Fatalf("probe providers pre-existence: %v", err)
	}
	if preCred || preQueue || preProv {
		t.Fatalf("refusing to run on non-disposable database: credentials=%v credential_probe_queue=%v providers=%v already exist", preCred, preQueue, preProv)
	}

	if _, err := pool.Exec(ctx, `CREATE TABLE providers (
		id bigint PRIMARY KEY,
		enabled boolean NOT NULL DEFAULT TRUE,
		manual_disabled boolean NOT NULL DEFAULT FALSE
	);
	CREATE TABLE credentials (
		id bigint PRIMARY KEY,
		provider_id bigint,
		status text NOT NULL DEFAULT 'active',
		lifecycle_status text NOT NULL DEFAULT 'active',
		manual_disabled boolean NOT NULL DEFAULT FALSE,
		quota_state text,
		quota_recover_at timestamptz
	)`); err != nil {
		t.Fatalf("create providers/credentials: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE credential_probe_queue (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		credential_id bigint NOT NULL,
		provider_id bigint,
		tenant_id text NOT NULL DEFAULT 'default',
		canonical_model text,
		raw_model text NOT NULL,
		outbound_model text,
		probe_command text NOT NULL,
		probe_mode text NOT NULL DEFAULT 'single',
		priority smallint NOT NULL DEFAULT 50,
		status text NOT NULL DEFAULT 'ready',
		reason_code text,
		reason_detail text,
		attempt int NOT NULL DEFAULT 0,
		max_attempts int NOT NULL DEFAULT 1,
		next_run_at timestamptz NOT NULL DEFAULT now(),
		lease_until timestamptz,
		lease_token uuid,
		automatic boolean NOT NULL DEFAULT TRUE,
		source text NOT NULL DEFAULT 'request_failure',
		source_event_id text,
		parent_request_id text,
		dedup_key text NOT NULL,
		result_http_status int,
		result_latency_ms int,
		result_body_preview text,
		started_at timestamptz,
		finished_at timestamptz,
		last_error text,
		expires_at timestamptz NOT NULL DEFAULT (now() + interval '300 seconds'),
		created_at timestamptz NOT NULL DEFAULT now(),
		updated_at timestamptz NOT NULL DEFAULT now()
	);
	CREATE UNIQUE INDEX uq_credential_probe_queue_dedup_active
		ON credential_probe_queue (dedup_key) WHERE status IN ('ready', 'running')`); err != nil {
		t.Fatalf("create credential_probe_queue: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		conn, cerr := pgx.Connect(cctx, url)
		if cerr != nil {
			t.Errorf("cleanup: connect: %v", cerr)
			return
		}
		defer conn.Close(cctx)
		if _, derr := conn.Exec(cctx, `DROP TABLE IF EXISTS credential_probe_queue; DROP TABLE IF EXISTS credentials; DROP TABLE IF EXISTS providers`); derr != nil {
			t.Errorf("cleanup: drop fixture tables: %v", derr)
		}
	})

	q := NewProbeQueue(pool)
	const (
		credZombie    = int64(99564)
		credQuotaPin  = int64(99599)
		credBackoff   = int64(99600)
		credSixHour   = int64(99601)
		rawModel      = "__gwload_20261221__standard-beta"
		dedupZombie   = "node_probe:99564:gwload_20261221_standard-beta"
		dedupQuotaPin = "node_probe:99599:gwload_20261221_standard-beta"
		dedupBackoff  = "node_probe:99600:gwload_20261221_standard-beta"
		dedupSixHour  = "node_probe:99601:gwload_20261221_standard-beta"
	)
	if _, err := pool.Exec(ctx, `INSERT INTO providers (id) VALUES (1)`); err != nil {
		t.Fatalf("insert provider: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO credentials (id, provider_id, quota_state, quota_recover_at) VALUES
		($1, 1, 'ok', NULL),
		($2, 1, 'periodic_exhausted', now() + interval '7 days'),
		($3, 1, 'ok', NULL),
		($4, 1, 'ok', NULL)`, credZombie, credQuotaPin, credBackoff, credSixHour); err != nil {
		t.Fatalf("insert credentials: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO credential_probe_queue
		(credential_id, raw_model, probe_command, status, source, max_attempts, next_run_at, expires_at, dedup_key)
		VALUES
		($1, $4, 'node_probe', 'ready', 'credential_recovery', 5, now() + interval '30 days', now() + interval '30 days' + interval '5 minutes', $5),
		($2, $4, 'node_probe', 'ready', 'credential_recovery', 5, now() + interval '7 days 1 minute', now() + interval '7 days 6 minutes', $6),
		($3, $4, 'node_probe', 'ready', 'credential_recovery', 5, now() + interval '120 seconds', now() + interval '125 seconds', $7),
		($8, $4, 'node_probe', 'ready', 'credential_recovery', 5, now() + interval '6 hours', now() + interval '6 hours 5 minutes', $9)`,
		credZombie, credQuotaPin, credBackoff, rawModel, dedupZombie, dedupQuotaPin, dedupBackoff, credSixHour, dedupSixHour); err != nil {
		t.Fatalf("insert queue fixtures: %v", err)
	}

	enqueue := func(dedup string, cred int64) (bool, error) {
		return func() (bool, error) {
			_, inserted, err := q.Enqueue(ctx, ProbeQueueTask{
				CredentialID: cred,
				TenantID:     "default",
				RawModel:     rawModel,
				Command:      "node_probe",
				Mode:         "multi_round",
				Priority:     80,
				MaxAttempts:  5,
				NextRunAt:    time.Now().Add(2 * time.Second),
				Automatic:    false,
				Source:       "periodic",
				DedupKey:     dedup,
			})
			return inserted, err
		}()
	}

	// ① Zombie row (scheduled 30 days out, credential healthy): duplicate
	// result but the row is pulled to the submitted schedule + fresh TTL,
	// and Claim can pick it up.
	inserted, err := enqueue(dedupZombie, credZombie)
	if err != nil {
		t.Fatalf("enqueue zombie: %v", err)
	}
	if inserted {
		t.Fatalf("enqueue zombie: expected duplicate (inserted=false)")
	}
	var (
		zombieID     int64
		nextInSec    float64
		expiresInSec float64
		zombieStatus string
	)
	if err := pool.QueryRow(ctx, `SELECT id, status,
			EXTRACT(EPOCH FROM (next_run_at - now())),
			EXTRACT(EPOCH FROM (expires_at - now()))
		FROM credential_probe_queue WHERE dedup_key = $1`, dedupZombie).Scan(
		&zombieID, &zombieStatus, &nextInSec, &expiresInSec); err != nil {
		t.Fatalf("read zombie row: %v", err)
	}
	if zombieStatus != "ready" {
		t.Fatalf("zombie status = %q, want ready", zombieStatus)
	}
	if nextInSec > 30 || nextInSec < -5 {
		t.Fatalf("zombie next_run_at not pulled forward: delta=%fs (want ~<=30s)", nextInSec)
	}
	if expiresInSec <= 0 || expiresInSec > 360 {
		t.Fatalf("zombie expires_at not refreshed: delta=%fs (want within TTL window)", expiresInSec)
	}
	if err := pool.QueryRow(ctx, `UPDATE credential_probe_queue
		SET next_run_at = now() - interval '1 second' WHERE dedup_key = $1 RETURNING id`,
		dedupZombie).Scan(&zombieID); err != nil {
		t.Fatalf("make zombie due: %v", err)
	}
	claimed, err := q.Claim(ctx, 10, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	found := false
	for _, ct := range claimed {
		if ct.DedupKey == dedupZombie {
			found = true
		}
	}
	if !found {
		t.Fatalf("pulled-forward zombie row was not claimable; claimed=%d", len(claimed))
	}

	// ② Active quota pin (periodic_exhausted + future quota_recover_at): the
	// far-future schedule is deliberate and must stay untouched.
	inserted, err = enqueue(dedupQuotaPin, credQuotaPin)
	if err != nil {
		t.Fatalf("enqueue quota pin: %v", err)
	}
	if inserted {
		t.Fatalf("enqueue quota pin: expected duplicate (inserted=false)")
	}
	var pinNextDays float64
	if err := pool.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM (next_run_at - now())) / 86400.0
		FROM credential_probe_queue WHERE dedup_key = $1`, dedupQuotaPin).Scan(&pinNextDays); err != nil {
		t.Fatalf("read quota pin row: %v", err)
	}
	if pinNextDays < 6.5 {
		t.Fatalf("quota-pinned row was pulled forward: next_run_at in %.2f days (want ~7 days)", pinNextDays)
	}

	// ③ Ready row due within the TTL (120s backoff): queue already owns it and
	// the row must not be moved earlier.
	inserted, err = enqueue(dedupBackoff, credBackoff)
	if err != nil {
		t.Fatalf("enqueue backoff: %v", err)
	}
	if inserted {
		t.Fatalf("enqueue backoff: expected duplicate (inserted=false)")
	}
	var backoffNextSec float64
	if err := pool.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM (next_run_at - now()))
		FROM credential_probe_queue WHERE dedup_key = $1`, dedupBackoff).Scan(&backoffNextSec); err != nil {
		t.Fatalf("read backoff row: %v", err)
	}
	if backoffNextSec < 100 {
		t.Fatalf("within-TTL ready row was pulled forward: delta=%.1fs (want ~120s)", backoffNextSec)
	}

	// ④ Legitimate 6h park (model-not-served / protocol recheck): a fresh
	// enqueue must leave the park intact — pulling it forward re-probed
	// credential 62's dead glm pairs every 1-3 minutes in the first deploy.
	inserted, err = enqueue(dedupSixHour, credSixHour)
	if err != nil {
		t.Fatalf("enqueue 6h park: %v", err)
	}
	if inserted {
		t.Fatalf("enqueue 6h park: expected duplicate (inserted=false)")
	}
	var parkNextHours float64
	if err := pool.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM (next_run_at - now())) / 3600.0
		FROM credential_probe_queue WHERE dedup_key = $1`, dedupSixHour).Scan(&parkNextHours); err != nil {
		t.Fatalf("read 6h park row: %v", err)
	}
	if parkNextHours < 5.5 {
		t.Fatalf("6h protocol park was pulled forward: next_run_at in %.2f hours (want ~6h)", parkNextHours)
	}
}
