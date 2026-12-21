package bg

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/pashagolub/pgxmock/v4"
)

func TestSelfcheckHealthStatusMapsCredentialFailures(t *testing.T) {
	tests := []struct {
		name     string
		success  bool
		httpCode int
		errType  string
		want     string
	}{
		{name: "success", success: true, want: "healthy"},
		{name: "gateway timeout", httpCode: 0, errType: "timeout", want: ""},
		{name: "gateway transport", httpCode: 0, errType: "http_000", want: ""},
		{name: "network", httpCode: 0, errType: string(errorsx.KindNetwork), want: "unreachable"},
		{name: "auth", httpCode: httpStatusUnauthorized, errType: string(errorsx.KindAuth), want: "unreachable"},
		{name: "provider upstream failure", httpCode: http.StatusInternalServerError, errType: string(errorsx.KindUpstreamDown), want: ""},
		{name: "gateway auth", httpCode: httpStatusUnauthorized, errType: "gateway_auth", want: ""},
		{name: "quota permanent over 403", httpCode: httpStatusForbidden, errType: string(errorsx.KindQuotaPermanent), want: ""},
		{name: "quota periodic over 403", httpCode: httpStatusForbidden, errType: string(errorsx.KindQuotaPeriodic), want: ""},
		{name: "rate limited", httpCode: httpStatusTooManyRequests, errType: string(errorsx.KindRateLimit), want: ""},
		{name: "model failure", httpCode: httpStatusNotFound, errType: string(errorsx.KindModelNotFound), want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := selfcheckHealthStatus(tt.success, tt.errType); got != tt.want {
				t.Fatalf("selfcheckHealthStatus(%v, %d, %q) = %q, want %q", tt.success, tt.httpCode, tt.errType, got, tt.want)
			}
		})
	}
}

func TestUpdateCredentialSelfcheckStatusSkipsGatewayOnlyFailures(t *testing.T) {
	w := &CredentialSelfcheckWorker{}
	for _, errType := range []string{"timeout", "http_000", credentialSelfcheckGatewayAuthError, credentialSelfcheckGatewayInternalError} {
		t.Run(errType, func(t *testing.T) {
			if err := w.updateCredentialSelfcheckStatus(context.Background(), 7, false, 125, "gpt-test", errType, "gateway failure", time.Now(), false); err != nil {
				t.Fatalf("gateway-only status write = %v, want nil without a DB write", err)
			}
		})
	}
}

func TestSelfcheckCredentialStatusSQLPreservesSharedStateOwnership(t *testing.T) {
	if strings.Contains(selfcheckCredentialStatusSQL, "state_updated_at = NOW()") {
		t.Fatal("selfcheck status SQL must not advance shared state_updated_at")
	}
	if strings.Contains(selfcheckCredentialStatusSQL, "COALESCE(last_probe_at, to_timestamp(0)) < $7::timestamptz") {
		t.Fatal("selfcheck status SQL must not skip probe bookkeeping because a gateway write-through advanced last_probe_at")
	}
	for _, want := range []string{
		"WITH candidate AS",
		"health_status = CASE",
		"health_is_stale",
		"FOR UPDATE",
		"RETURNING candidate.health_is_stale",
	} {
		if !strings.Contains(selfcheckCredentialStatusSQL, want) {
			t.Fatalf("selfcheck status SQL missing %q", want)
		}
	}
}

func TestSelfcheckCredentialStatusSQLKeepsInconclusiveRoundsObservationOnly(t *testing.T) {
	for _, want := range []string{
		"NULLIF($2::text, '') IS NOT NULL AS has_health_evidence",
		"candidate.health_is_stale AND candidate.has_health_evidence THEN $2",
		"candidate.health_is_stale AND candidate.has_health_evidence THEN NULLIF($3::text, '')",
		"candidate.health_is_stale AND candidate.has_health_evidence THEN NOW()",
		"RETURNING candidate.health_is_stale AND candidate.has_health_evidence AS health_is_stale",
	} {
		if !strings.Contains(selfcheckCredentialStatusSQL, want) {
			t.Fatalf("selfcheck status SQL missing health-evidence gate %q", want)
		}
	}
	for _, field := range []string{"health_source", "health_latency_ms", "health_probe_model"} {
		idx := strings.Index(selfcheckCredentialStatusSQL, field+" = CASE")
		if idx < 0 {
			t.Fatalf("selfcheck status SQL missing %s CASE", field)
		}
		caseBody := selfcheckCredentialStatusSQL[idx:]
		if end := strings.Index(caseBody, "END,"); end >= 0 {
			caseBody = caseBody[:end]
		}
		if !strings.Contains(caseBody, "candidate.health_is_stale AND candidate.has_health_evidence") {
			t.Fatalf("%s must require positive health evidence before refreshing", field)
		}
	}
}

func TestRequeueSelfcheckRunOutlivesCanceledWorkerContext(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectExec("UPDATE self_check_runs SET completed_at = NULL, status = 'retrying' WHERE id = \\$1").
		WithArgs(int64(42)).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &CredentialSelfcheckWorker{db: mock}
	if err := w.requeueSelfcheckRun(ctx, 42); err != nil {
		t.Fatalf("requeueSelfcheckRun: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateCredentialSelfcheckStatusWritesCredentialSurface(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("WITH candidate AS[\\s\\S]*last_probe_success = \\$6[\\s\\S]*SELECT COALESCE\\(bool_or\\(health_is_stale\\), FALSE\\)").
		WithArgs(
			7,
			"healthy",
			"",
			125,
			"gpt-test",
			true,
			pgxmock.AnyArg(),
		).
		WillReturnRows(pgxmock.NewRows([]string{"health_updated", "wrote"}).AddRow(true, true))

	invalidated := 0
	w := &CredentialSelfcheckWorker{db: mock, invalidateCandidateCache: func(credentialID int) {
		invalidated = credentialID
	}}
	if err := w.updateCredentialSelfcheckStatus(context.Background(), 7, true, 125, "gpt-test", "none", "", time.Now(), false); err != nil {
		t.Fatalf("updateCredentialSelfcheckStatus: %v", err)
	}
	if invalidated != 7 {
		t.Fatalf("candidate cache invalidation credential_id=%d, want 7", invalidated)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateCredentialSelfcheckStatusPreservesCredentialOwnersOnFailure(t *testing.T) {
	for _, forbidden := range []string{"availability_state =", "quota_state =", "state_reason_code ="} {
		if strings.Contains(selfcheckCredentialStatusSQL, forbidden) {
			t.Fatalf("selfcheck status SQL must not assign %q", forbidden)
		}
	}

	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("WITH candidate AS[\\s\\S]*probe_consecutive_failures = CASE[\\s\\S]*SELECT COALESCE\\(bool_or\\(health_is_stale\\), FALSE\\)").
		WithArgs(
			9,
			"unreachable",
			"network down",
			80,
			"gpt-test",
			false,
			pgxmock.AnyArg(),
		).
		WillReturnRows(pgxmock.NewRows([]string{"health_updated", "wrote"}).AddRow(true, true))

	w := &CredentialSelfcheckWorker{db: mock}
	if err := w.updateCredentialSelfcheckStatus(context.Background(), 9, false, 80, "gpt-test", string(errorsx.KindNetwork), "network down", time.Now(), false); err != nil {
		t.Fatalf("updateCredentialSelfcheckStatus: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateCredentialSelfcheckStatusUsesDemotingCacheInvalidation(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("WITH candidate AS[\\s\\S]*last_probe_success = \\$6[\\s\\S]*SELECT COALESCE\\(bool_or\\(health_is_stale\\), FALSE\\)").
		WithArgs(
			13,
			"unreachable",
			"network down",
			90,
			"gpt-test",
			false,
			pgxmock.AnyArg(),
		).
		WillReturnRows(pgxmock.NewRows([]string{"health_updated", "wrote"}).AddRow(true, true))

	var neutral, demoting int
	w := &CredentialSelfcheckWorker{
		db: mock,
		invalidateCandidateCache: func(credentialID int) {
			neutral = credentialID
		},
		invalidateCandidateCacheDemoting: func(credentialID int) {
			demoting = credentialID
		},
	}
	if err := w.updateCredentialSelfcheckStatus(context.Background(), 13, false, 90, "gpt-test", string(errorsx.KindNetwork), "network down", time.Now(), false); err != nil {
		t.Fatalf("updateCredentialSelfcheckStatus: %v", err)
	}
	if demoting != 13 {
		t.Fatalf("demoting cache invalidation credential_id=%d, want 13", demoting)
	}
	if neutral != 0 {
		t.Fatalf("neutral cache invalidation credential_id=%d, want 0 for demotion", neutral)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateCredentialSelfcheckStatusKeepsProbeBookkeepingWhenHealthIsNewer(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("WITH candidate AS[\\s\\S]*SELECT COALESCE\\(bool_or\\(health_is_stale\\), FALSE\\)").
		WithArgs(
			17,
			"unreachable",
			"newer health already won",
			75,
			"gpt-test",
			false,
			pgxmock.AnyArg(),
		).
		WillReturnRows(pgxmock.NewRows([]string{"health_updated", "wrote"}).AddRow(false, true))

	var invalidated bool
	w := &CredentialSelfcheckWorker{
		db:                               mock,
		invalidateCandidateCache:         func(int) { invalidated = true },
		invalidateCandidateCacheDemoting: func(int) { invalidated = true },
	}
	if err := w.updateCredentialSelfcheckStatus(context.Background(), 17, false, 75, "gpt-test", string(errorsx.KindNetwork), "newer health already won", time.Now(), false); err != nil {
		t.Fatalf("updateCredentialSelfcheckStatus: %v", err)
	}
	if invalidated {
		t.Fatal("cache invalidation must wait for this selfcheck to win the health evidence race")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// Keep the test independent of net/http imports while still making the status
// mapping cases readable.
const (
	httpStatusUnauthorized    = 401
	httpStatusForbidden       = 403
	httpStatusNotFound        = 404
	httpStatusTooManyRequests = 429
)
