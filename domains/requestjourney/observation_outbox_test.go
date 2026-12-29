package requestjourney

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestObservationOutboxEnqueueIsIdempotentAndConflictsOnDifferentPayload(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()

	event := testJourneyEvent("tenant-a", "request-1", 1)
	now := time.Unix(1700000000, 123456000).UTC()
	outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
	outbox.clock = func() time.Time { return now }

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectExec("INSERT INTO request_journey_observation_outbox").WithArgs(event.TenantID, event.RequestID, event.Seq, pgxmock.AnyArg(), pgxmock.AnyArg(), now).WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectCommit()
	if err := outbox.Enqueue(context.Background(), event); err != nil {
		t.Fatal(err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectExec("INSERT INTO request_journey_observation_outbox").WithArgs(event.TenantID, event.RequestID, event.Seq, pgxmock.AnyArg(), pgxmock.AnyArg(), now).WillReturnResult(pgxmock.NewResult("INSERT", 0))
	mock.ExpectQuery("SELECT payload_hash").WithArgs(event.TenantID, event.RequestID, event.Seq).WillReturnRows(pgxmock.NewRows([]string{"payload_hash"}).AddRow("different"))
	mock.ExpectRollback()
	if err := outbox.Enqueue(context.Background(), event); !errors.Is(err, ErrSequenceConflict) {
		t.Fatalf("conflicting enqueue error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestObservationOutboxClaimAndDeliverLeavesLeaseSafeAck(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()

	event := testJourneyEvent("tenant-a", "request-1", 1)
	payload, err := marshalJourneyEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0).UTC()
	outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
	outbox.clock = func() time.Time { return now }
	outbox.batch = 1

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
		WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).AddRow(7, payload, "hash", 0, 0))
	mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(7), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
		WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
	mock.ExpectCommit()
	claims, err := outbox.claim(context.Background(), "", "", 0, false)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claims=%+v err=%v", claims, err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectExec("INSERT INTO request_state_transitions").WithArgs(
		event.TenantID, event.GatewayInstanceID, event.RequestID, event.Seq,
		event.Type, event.Stage, pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(),
		pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(),
		pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(),
		pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(),
		event.ObservationStatus, pgxmock.AnyArg(), event.OccurredAt,
	).WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectExec("DELETE FROM request_journey_observation_outbox").WithArgs(int64(7), "worker-a", int64(1)).WillReturnResult(pgxmock.NewResult("DELETE", 1))
	mock.ExpectCommit()
	if err := outbox.deliver(context.Background(), claims[0]); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestObservationOutboxClaimQueriesLeaseOnlyWhenDueBatchIsShort(t *testing.T) {
	event := testJourneyEvent("tenant-a", "request-lease", 1)
	payload, err := marshalJourneyEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0).UTC()

	t.Run("due fills batch skips lease query", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatal(err)
		}
		defer mock.Close()
		outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
		outbox.clock = func() time.Time { return now }
		outbox.batch = 2

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").
			WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).
				AddRow(7, payload, "hash", 0, 0).AddRow(8, payload, "hash", 0, 0))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(7), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(8), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
		mock.ExpectCommit()

		claims, err := outbox.claim(context.Background(), "", "", 0, false)
		if err != nil || len(claims) != 2 {
			t.Fatalf("claims=%d err=%v, want 2", len(claims), err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("full due batch must not run the lease query: %v", err)
		}
	})

	t.Run("short due batch tops up from expired lease query", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatal(err)
		}
		defer mock.Close()
		outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
		outbox.clock = func() time.Time { return now }
		outbox.batch = 2

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").
			WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).
				AddRow(7, payload, "hash", 0, 0))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").
			WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).
				AddRow(9, payload, "hash", 1, 4))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(7), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(9), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(4)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(5, 2))
		mock.ExpectCommit()

		claims, err := outbox.claim(context.Background(), "", "", 0, false)
		if err != nil || len(claims) != 2 {
			t.Fatalf("claims=%d err=%v, want 2", len(claims), err)
		}
		if claims[1].ID != 9 || claims[1].ClaimFencingToken != 5 || claims[1].Attempts != 2 {
			t.Fatalf("lease claim not refreshed: %+v", claims[1])
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestObservationOutboxCloseBeforeStartIsTerminalAndIdempotent(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()

	outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-lifecycle")
	if outbox == nil {
		t.Fatal("expected outbox")
	}
	if err := outbox.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	outbox.Start()
	if err := outbox.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestObservationOutboxReleaseRequiresActiveFencedLease(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()

	now := time.Unix(1700000000, 0).UTC()
	outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
	outbox.clock = func() time.Time { return now }
	claim := claimedObservation{ID: 7, Owner: "worker-a", ClaimFencingToken: 2, Attempts: 2}
	cause := errors.New("redis unavailable")

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectExec("UPDATE request_journey_observation_outbox").
		WithArgs(int64(7), "worker-a", int64(2), cause.Error(), now.Add(500*time.Millisecond), now).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))
	mock.ExpectRollback()
	if err := outbox.release(context.Background(), claim, cause); err == nil {
		t.Fatal("release should reject a stale claim")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func marshalJourneyEvent(event JourneyEvent) ([]byte, error) {
	return json.Marshal(event)
}

func TestBuildObservationOutboxClaimQueryUsesIndexableShape(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()

	// Regular drain path: due and lease are two single-branch indexable
	// queries (no UNION under FOR UPDATE, no force OR-parameter).
	due, dueArgs := buildObservationOutboxDueClaimQuery(now, "", "", 0, 32)
	for _, want := range []string{
		"status IN ('pending', 'failed') AND next_retry_at <= $1",
		"ORDER BY next_retry_at, created_at",
		"LIMIT 32",
		"FOR UPDATE SKIP LOCKED",
	} {
		if !strings.Contains(due, want) {
			t.Fatalf("due claim query missing %q:\n%s", want, due)
		}
	}
	if strings.Contains(due, "UNION") || strings.Contains(due, "processing") || strings.Contains(due, "$2") {
		t.Fatalf("due claim query must be single-branch without force/lease parameters:\n%s", due)
	}
	if len(dueArgs) != 1 || dueArgs[0] != now {
		t.Fatalf("due claim args = %#v, want [%v]", dueArgs, now)
	}

	lease, leaseArgs := buildObservationOutboxLeaseClaimQuery(now, "", "", 0, 8)
	for _, want := range []string{
		"status = 'processing' AND (claim_until IS NULL OR claim_until < $1)",
		"ORDER BY claim_until, created_at",
		"LIMIT 8",
		"FOR UPDATE SKIP LOCKED",
	} {
		if !strings.Contains(lease, want) {
			t.Fatalf("lease claim query missing %q:\n%s", want, lease)
		}
	}
	if strings.Contains(lease, "UNION") || strings.Contains(lease, "pending") || strings.Contains(lease, "$2") {
		t.Fatalf("lease claim query must be single-branch without force/due parameters:\n%s", lease)
	}
	if len(leaseArgs) != 1 || leaseArgs[0] != now {
		t.Fatalf("lease claim args = %#v, want [%v]", leaseArgs, now)
	}

	// Tenant-scoped claims keep the identity filter in both branches.
	scopedDue, scopedDueArgs := buildObservationOutboxDueClaimQuery(now, "tenant-a", "req-1", 3, 8)
	scopedLease, scopedLeaseArgs := buildObservationOutboxLeaseClaimQuery(now, "tenant-a", "req-1", 3, 8)
	for name, query := range map[string]string{"due": scopedDue, "lease": scopedLease} {
		if !strings.Contains(query, "AND tenant_id=$2 AND request_id=$3 AND seq=$4") {
			t.Fatalf("scoped %s claim query lost identity filter:\n%s", name, query)
		}
	}
	for name, args := range map[string][]any{"due": scopedDueArgs, "lease": scopedLeaseArgs} {
		if len(args) != 4 || args[1] != "tenant-a" || args[2] != "req-1" || args[3] != int64(3) {
			t.Fatalf("scoped %s claim args = %#v", name, args)
		}
	}

	// Force replay keeps the original created_at ordering contract.
	forced, forcedArgs := buildObservationOutboxClaimQuery(now, "tenant-a", "req-1", 3, true, 1)
	if !strings.Contains(forced, "next_retry_at <= $1 OR $2") || !strings.Contains(forced, "$2 OR claim_until IS NULL OR claim_until < $1") {
		t.Fatalf("force claim query lost replay semantics:\n%s", forced)
	}
	if len(forcedArgs) != 5 || forcedArgs[1] != true {
		t.Fatalf("force claim args = %#v", forcedArgs)
	}
}

func TestObservationOutboxNextDrainLimit(t *testing.T) {
	cases := []struct {
		name      string
		cur       int
		claimed   int
		base, max int
		wantNext  int
		wantDrain bool
	}{
		{name: "full base batch doubles and drains", cur: 32, claimed: 32, base: 32, max: 256, wantNext: 64, wantDrain: true},
		{name: "full 64 doubles", cur: 64, claimed: 64, base: 32, max: 256, wantNext: 128, wantDrain: true},
		{name: "full 128 doubles to cap", cur: 128, claimed: 128, base: 32, max: 256, wantNext: 256, wantDrain: true},
		{name: "full at cap stays and drains", cur: 256, claimed: 256, base: 32, max: 256, wantNext: 256, wantDrain: true},
		{name: "partial resets to base and polls", cur: 256, claimed: 10, base: 32, max: 256, wantNext: 32, wantDrain: false},
		{name: "empty resets to base and polls", cur: 32, claimed: 0, base: 32, max: 256, wantNext: 32, wantDrain: false},
		{name: "base defaults when unset", cur: 0, claimed: defaultObservationOutboxBatch, base: 0, max: 256, wantNext: defaultObservationOutboxBatch * 2, wantDrain: true},
	}
	for _, tc := range cases {
		next, drain := observationOutboxNextDrainLimit(tc.cur, tc.claimed, tc.base, tc.max)
		if next != tc.wantNext || drain != tc.wantDrain {
			t.Fatalf("%s: got (%d,%v), want (%d,%v)", tc.name, next, drain, tc.wantNext, tc.wantDrain)
		}
	}
}

func TestObservationOutboxClaimFailureIsObservableAndRateLimited(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()

	now := time.Unix(1700000000, 0).UTC()
	outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
	outbox.clock = func() time.Time { return now }

	before := testutil.ToFloat64(journeyObservationOutboxClaimFailureTotal)
	for i := 0; i < 3; i++ {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).WillReturnError(errors.New("claim boom"))
		mock.ExpectRollback()
		if claimed := outbox.RunOnce(context.Background()); claimed != 0 {
			t.Fatalf("RunOnce with failing claim returned %d, want 0", claimed)
		}
	}
	if got := testutil.ToFloat64(journeyObservationOutboxClaimFailureTotal) - before; got != 3 {
		t.Fatalf("claim failure metric delta = %v, want 3", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if outbox.lastClaimErrLog.IsZero() {
		t.Fatal("claim failure must be logged (rate-limit timestamp not stamped)")
	}
	first := outbox.lastClaimErrLog
	outbox.clock = func() time.Time { return now.Add(observationOutboxClaimErrorLogInterval - time.Second) }
	outbox.noteClaimFailure(errors.New("claim boom"))
	if !outbox.lastClaimErrLog.Equal(first) {
		t.Fatal("claim failure log must be rate-limited within the interval")
	}
	outbox.clock = func() time.Time { return now.Add(observationOutboxClaimErrorLogInterval + time.Second) }
	outbox.noteClaimFailure(errors.New("claim boom"))
	if !outbox.lastClaimErrLog.After(first) {
		t.Fatal("claim failure log must be emitted again after the interval")
	}
}

// TestObservationOutboxLeaseReclaimRunsOnIndependentCadence pins the
// 2026-12-29 (12h audit round) fix: expired-lease reclaim runs on its own
// cadence (every leaseSweepRounds claim rounds) with its own quota, instead
// of only when the due batch leaves headroom. Negative control during the
// re-verification round showed that disabling the cadence leaves every
// existing test green (the "due fills batch skips lease query" contract
// never reaches round 10), so this pin is the only thing that turns a
// regression of the starvation fix red.
func TestObservationOutboxLeaseReclaimRunsOnIndependentCadence(t *testing.T) {
	event := testJourneyEvent("tenant-a", "request-lease-sweep", 1)
	payload, err := marshalJourneyEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0).UTC()

	t.Run("non-sweep round never runs the lease query even when due batch is full", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatal(err)
		}
		defer mock.Close()
		outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
		outbox.clock = func() time.Time { return now }
		outbox.batch = 1

		// Round 1: due batch full ⇒ no lease query (the 10-round cadence
		// has not fired yet). The pre-existing due-then-lease top-up path
		// is exercised by TestObservationOutboxClaimQueriesLeaseOnlyWhenDueBatchIsShort.
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).AddRow(7, payload, "hash", 0, 0))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(7), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
		mock.ExpectCommit()

		claims, err := outbox.claim(context.Background(), "", "", 0, false)
		if err != nil || len(claims) != 1 {
			t.Fatalf("claims=%d err=%v, want 1", len(claims), err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("round 1 (non-sweep) must not run the lease query: %v", err)
		}
	})

	t.Run("sweep round runs the lease query with its own quota", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatal(err)
		}
		defer mock.Close()
		outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
		outbox.clock = func() time.Time { return now }
		outbox.batch = 1

		// Burn 9 rounds cheaply: each round claims one due row. Only the
		// 10th round must carry the extra lease query.
		for round := 1; round <= 9; round++ {
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
			mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
				WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).AddRow(int64(round), payload, "hash", 0, 0))
			mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(round), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
				WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
			mock.ExpectCommit()
			claims, err := outbox.claim(context.Background(), "", "", 0, false)
			if err != nil || len(claims) != 1 {
				t.Fatalf("round %d: claims=%d err=%v", round, len(claims), err)
			}
		}

		// Round 10: sweep fires ⇒ due query + independent lease query.
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).AddRow(10, payload, "hash", 0, 0))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).AddRow(99, payload, "hash", 1, 4))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(10), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(0)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(1, 1))
		mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(99), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(4)).
			WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(5, 2))
		mock.ExpectCommit()

		claims, err := outbox.claim(context.Background(), "", "", 0, false)
		if err != nil || len(claims) != 2 {
			t.Fatalf("sweep round: claims=%d err=%v, want 2 (due + reclaimed lease)", len(claims), err)
		}
		if claims[1].ID != 99 {
			t.Fatalf("sweep round must reclaim the expired-lease row 99, got id=%d", claims[1].ID)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("sweep round must run the lease query: %v", err)
		}
	})
}

// TestObservationOutboxSweepRoundWithShortDueRunsLeaseQueryOnlyOnce pins the
// 2026-12-29 (24h audit round) fix: the 12h fix appended a cadence-driven
// lease query after the pre-existing "top up from lease when the due batch is
// short" query. On a sweep round with a short due batch both conditions held,
// so the same transaction ran the SAME lease SELECT twice; FOR UPDATE SKIP
// LOCKED only skips rows locked by OTHER transactions, so the second query
// re-selected the rows just locked by this transaction and claims carried
// duplicate ids ⇒ the second UPDATE ... AND claim_fencing_token=$5 matched 0
// rows ⇒ claim lost error ⇒ the whole claim transaction rolled back.
func TestObservationOutboxSweepRoundWithShortDueRunsLeaseQueryOnlyOnce(t *testing.T) {
	event := testJourneyEvent("tenant-a", "request-lease-double", 1)
	payload, err := marshalJourneyEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0).UTC()

	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	outbox := NewObservationOutbox(mock, NewPostgresRepository(mock), nil, "worker-a")
	outbox.clock = func() time.Time { return now }
	outbox.batch = 1

	// Burn 9 rounds with an empty due batch: each non-sweep round runs the
	// due query followed by exactly one top-up lease query (both empty).
	for round := 1; round <= 9; round++ {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}))
		mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
			WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}))
		mock.ExpectCommit()
		claims, err := outbox.claim(context.Background(), "", "", 0, false)
		if err != nil || len(claims) != 0 {
			t.Fatalf("round %d: claims=%d err=%v, want 0", round, len(claims), err)
		}
	}

	// Round 10: sweep fires AND the due batch is short. There must be exactly
	// ONE lease query; an additional cadence query would surface here as an
	// unexpected pgxmock query and fail the claim.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT set_config('app.bypass_rls', 'true', true)")).WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
		WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}))
	mock.ExpectQuery("SELECT id, payload, payload_hash, attempts, claim_fencing_token").WithArgs(now).
		WillReturnRows(pgxmock.NewRows([]string{"id", "payload", "payload_hash", "attempts", "claim_fencing_token"}).
			AddRow(99, payload, "hash", 1, 4))
	mock.ExpectQuery("UPDATE request_journey_observation_outbox").WithArgs(int64(99), "worker-a", now.Add(defaultObservationOutboxLease), now, int64(4)).
		WillReturnRows(pgxmock.NewRows([]string{"claim_fencing_token", "attempts"}).AddRow(5, 2))
	mock.ExpectCommit()

	claims, err := outbox.claim(context.Background(), "", "", 0, false)
	if err != nil || len(claims) != 1 {
		t.Fatalf("sweep round with short due: claims=%d err=%v, want 1", len(claims), err)
	}
	if claims[0].ID != 99 || claims[0].ClaimFencingToken != 5 || claims[0].Attempts != 2 {
		t.Fatalf("lease claim not refreshed: %+v", claims[0])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sweep round with short due must run the lease query exactly once: %v", err)
	}
}
