package freeresource

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func TestQuotaCooldownResetDefaultsWhen429HasNoResetEvidence(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	resetAt, permanent := quotaCooldownResetAt(now, CorrectionRequest{
		Headers: map[string]string{},
	})
	if permanent {
		t.Fatal("a headerless rate limit must not become permanent")
	}
	if got := resetAt.Sub(now); got != time.Minute {
		t.Fatalf("headerless rate-limit cooldown = %s, want 1m", got)
	}
}

func TestQuotaCooldownResetPrefersGoogleRetryInfo(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	resetAt, permanent := quotaCooldownResetAt(now, CorrectionRequest{
		Body: []byte(`{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"5.5s"}]}}`),
	})
	if permanent {
		t.Fatal("RetryInfo must not become permanent")
	}
	if want := now.Add(5500 * time.Millisecond); !resetAt.Equal(want) {
		t.Fatalf("RetryInfo cooldown = %s, want %s", resetAt, want)
	}
}

func TestQuotaCooldownResetPermanentQuotaHasNoExpiry(t *testing.T) {
	resetAt, permanent := quotaCooldownResetAt(time.Now().UTC(), CorrectionRequest{
		Body: []byte(`{"error":{"message":"insufficient balance"}}`),
	})
	if !permanent || !resetAt.IsZero() {
		t.Fatalf("permanent quota cooldown = (%s, %v), want zero and permanent", resetAt, permanent)
	}
}

func TestQuotaTrackerCooldownIsPerCredentialAndExpires(t *testing.T) {
	qt := NewQuotaTracker(nil)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	req := CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
		Headers:      map[string]string{"Retry-After": "60"},
	}
	qt.markCooldownAt(req, now)

	if !qt.cooldownActiveAt(PreflightRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}, now.Add(30*time.Second)) {
		t.Fatal("the marked credential should be cooling down")
	}
	if qt.cooldownActiveAt(PreflightRequest{
		CredentialID: 43,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}, now.Add(30*time.Second)) {
		t.Fatal("a different credential must not inherit the cooldown")
	}
	if qt.cooldownActiveAt(PreflightRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}, now.Add(61*time.Second)) {
		t.Fatal("an expired cooldown should be removed")
	}
}

func TestQuotaTrackerQueuedCorrectionBecomesStaleAfterHealthyClear(t *testing.T) {
	qt := NewQuotaTracker(nil)
	req := CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
		Headers:      map[string]string{"Retry-After": "60"},
	}
	req.CooldownGeneration = qt.MarkCooldown(req)
	req.CooldownMarked = true
	if qt.correctionSuperseded(req) {
		t.Fatal("a synchronously marked correction should remain current")
	}
	qt.clearCooldown(ApplyRequest{
		CredentialID: req.CredentialID,
		ProviderCode: req.ProviderCode,
		ModelID:      req.ModelID,
		TenantID:     req.TenantID,
	})
	if !qt.correctionSuperseded(req) {
		t.Fatal("a queued correction must become stale after healthy reconciliation")
	}
}

func TestQuotaTrackerNaturalExpiryDoesNotSupersedeDurableCorrection(t *testing.T) {
	qt := NewQuotaTracker(nil)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	req := CorrectionRequest{
		CredentialID: 43,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}
	req.CooldownGeneration = qt.markCooldownAt(req, now)
	_ = qt.cooldownActiveAt(PreflightRequest{
		CredentialID: 43,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}, now.Add(2*time.Minute))
	if qt.correctionSuperseded(req) {
		t.Fatal("natural expiry must not be confused with healthy reconciliation")
	}
}

func TestQuotaTrackerOlderQueuedCorrectionLosesToNewer429(t *testing.T) {
	qt := NewQuotaTracker(nil)
	oldAt := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	newAt := oldAt.Add(time.Second)
	oldReq := CorrectionRequest{
		CredentialID: 44,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}
	oldReq.CooldownGeneration = qt.markCooldownAt(oldReq, oldAt)
	newReq := oldReq
	newReq.CooldownGeneration = qt.markCooldownAt(newReq, newAt)
	if !qt.correctionSuperseded(oldReq) {
		t.Fatal("an older queued correction must not overwrite a newer 429")
	}
	if qt.correctionSuperseded(newReq) {
		t.Fatal("the newest correction must remain current")
	}
}

func TestQuotaTrackerCachedHealthyApplyDoesNotTouchDatabase(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	err = qt.ApplyFetchedQuota(context.Background(), ApplyRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		KnownHealthy: true,
		Fresh:        false,
	})
	if err != nil {
		t.Fatalf("cached apply returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("cached apply touched the database: %v", err)
	}
}

func TestQuotaTrackerFreshHealthyApplyClearsMatchingCooldown(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	cooldown := CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
		Headers:      map[string]string{"Retry-After": "60"},
	}
	generation := qt.MarkCooldown(cooldown)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SET LOCAL app.current_tenant = 'tenant-a'")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)INSERT INTO free_quota_tracker.*ON CONFLICT`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = qt.ApplyFetchedQuota(context.Background(), ApplyRequest{
		CredentialID:       42,
		ProviderCode:       "groq",
		ModelID:            "llama-3.3-70b",
		TenantID:           "tenant-a",
		Total:              100,
		KnownHealthy:       true,
		Fresh:              true,
		CooldownGeneration: generation,
	})
	if err != nil {
		t.Fatalf("fresh apply returned error: %v", err)
	}
	if qt.cooldownActive(PreflightRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	}) {
		t.Fatal("matching healthy evidence should clear the local cooldown")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaTrackerStaleHealthyApplySkipsDatabase(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	qt.MarkCooldown(CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
	})
	err = qt.ApplyFetchedQuota(context.Background(), ApplyRequest{
		CredentialID:       42,
		ProviderCode:       "groq",
		ModelID:            "llama-3.3-70b",
		KnownHealthy:       true,
		Fresh:              true,
		CooldownGeneration: 0,
	})
	if err != nil {
		t.Fatalf("stale apply returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("stale apply touched the database: %v", err)
	}
}

func TestQuotaTrackerCorrectFromHeadersStaleCorrectionSkipsDatabase(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	old := CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		Headers:      map[string]string{"Retry-After": "60"},
	}
	old.CooldownGeneration = qt.MarkCooldown(old)
	old.CooldownMarked = true
	qt.MarkCooldown(old)

	if err := qt.CorrectFromHeaders(context.Background(), old); err != nil {
		t.Fatalf("stale correction returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("stale correction touched the database: %v", err)
	}
}

func TestQuotaTrackerCorrectFromHeadersPersistsFreshCorrection(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SET LOCAL app.current_tenant = 'tenant-a'")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)INSERT INTO free_quota_tracker.*ON CONFLICT`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = qt.CorrectFromHeaders(context.Background(), CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
		Headers:      map[string]string{"Retry-After": "60", "X-RateLimit-Limit": "100"},
	})
	if err != nil {
		t.Fatalf("fresh correction returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaTrackerPreflightCooldownShortCircuitsDatabase(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	qt.MarkCooldown(CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
		Headers:      map[string]string{"Retry-After": "60"},
	})
	allowed, err := qt.Preflight(context.Background(), PreflightRequest{
		CredentialID:    42,
		ProviderCode:    "groq",
		ModelID:         "llama-3.3-70b",
		WindowType:      WindowTypeDay1,
		TenantID:        "tenant-a",
		DefaultLimit:    100,
		MinRemainingPct: 0.1,
	})
	if err != nil {
		t.Fatalf("Preflight returned error: %v", err)
	}
	if allowed {
		t.Fatal("an active cooldown must fail preflight")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("cooldown preflight touched the database: %v", err)
	}
}

func TestQuotaTrackerCurrentCooldownGenerationTracksLatestEvent(t *testing.T) {
	qt := NewQuotaTracker(nil)
	if got := qt.CurrentCooldownGeneration("tenant-a", 42, "groq", "llama-3.3-70b"); got != 0 {
		t.Fatalf("empty generation = %d, want 0", got)
	}
	generation := qt.MarkCooldown(CorrectionRequest{
		CredentialID: 42,
		ProviderCode: "groq",
		ModelID:      "llama-3.3-70b",
		TenantID:     "tenant-a",
	})
	if got := qt.CurrentCooldownGeneration("tenant-a", 42, "groq", "llama-3.3-70b"); got != generation {
		t.Fatalf("current generation = %d, want %d", got, generation)
	}
}

func TestQuotaTrackerPreflightReadsFreshDatabaseRow(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	qt := NewQuotaTracker(db)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SET LOCAL app.current_tenant = 'tenant-a'")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT\s+COALESCE\(corrected_limit, \$1\).*FROM free_quota_tracker`).
		WithArgs(int64(100), int64(42), "groq", "llama-3.3-70b", "day-1", "tenant-a").
		WillReturnRows(sqlmock.NewRows([]string{"limit", "used", "is_exhausted", "auto_reset_at"}).
			AddRow(int64(100), int64(10), false, nil))
	mock.ExpectRollback()

	allowed, err := qt.Preflight(context.Background(), PreflightRequest{
		CredentialID:    42,
		ProviderCode:    "groq",
		ModelID:         "llama-3.3-70b",
		WindowType:      WindowTypeDay1,
		TenantID:        "tenant-a",
		DefaultLimit:    100,
		MinRemainingPct: 0.1,
	})
	if err != nil {
		t.Fatalf("Preflight returned error: %v", err)
	}
	if !allowed {
		t.Fatal("a healthy database row should pass preflight")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
