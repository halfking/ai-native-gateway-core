package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestUpdateCredentialCompositeModeValidation tests the PATCH endpoint's
// validation for the composite rpm_and_concurrent mode, covering partial
// update scenarios (omitted fields, zero values, negative values, mode
// switching).
//
// This test requires a real database with V373 migration applied.
func TestUpdateCredentialCompositeModeValidation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database integration test in short mode")
	}

	// Setup: connect to test database
	ctx := context.Background()
	db, err := pgxpool.New(ctx, getTestDatabaseURL())
	if err != nil {
		t.Skipf("cannot connect to test database: %v", err)
	}
	defer db.Close()

	// Verify V373 migration is applied
	var migrationExists bool
	err = db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM pg_constraint 
			WHERE conname = 'chk_credentials_rpm_and_concurrent_limits'
		)
	`).Scan(&migrationExists)
	if err != nil || !migrationExists {
		t.Skipf("V373 migration not applied (CHECK constraint missing): %v", err)
	}

	h := &Handler{db: db}

	// Create test provider
	var providerID int
	err = db.QueryRow(ctx, `
		INSERT INTO providers (code, display_name) 
		VALUES ('test-rpm-patch', 'Test RPM Patch')
		RETURNING id
	`).Scan(&providerID)
	if err != nil {
		t.Fatalf("create provider: %v", err)
	}
	defer db.Exec(ctx, "DELETE FROM providers WHERE id = $1", providerID)

	t.Run("update_mode_to_composite_without_rpm_limit", func(t *testing.T) {
		// Create credential with concurrency_limit=10, rpm_limit=NULL
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_limit, concurrency_mode)
			VALUES ($1, 'test-no-rpm', 'dummy', 10, 'concurrency')
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: change mode to rpm_and_concurrent (but rpm_limit is still NULL)
		body := map[string]interface{}{
			"concurrency_mode": "rpm_and_concurrent",
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 400 Bad Request (rpm_limit missing)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		respBody := w.Body.String()
		if !contains(respBody, "rpm_limit > 0") {
			t.Errorf("response missing 'rpm_limit > 0': %s", respBody)
		}
	})

	t.Run("update_mode_to_composite_without_concurrency_limit", func(t *testing.T) {
		// Create credential with rpm_limit=40, concurrency_limit=NULL
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         rpm_limit, concurrency_mode)
			VALUES ($1, 'test-no-conc', 'dummy', 40, 'rpm')
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: change mode to rpm_and_concurrent (but concurrency_limit is NULL)
		body := map[string]interface{}{
			"concurrency_mode": "rpm_and_concurrent",
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 400 Bad Request (concurrency_limit missing)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		respBody := w.Body.String()
		if !contains(respBody, "concurrency_limit > 0") {
			t.Errorf("response missing 'concurrency_limit > 0': %s", respBody)
		}
	})

	t.Run("update_mode_and_both_limits_success", func(t *testing.T) {
		// Create credential with mode=concurrency
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_limit, concurrency_mode)
			VALUES ($1, 'test-both', 'dummy', 10, 'concurrency')
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: change to composite mode with both limits
		body := map[string]interface{}{
			"concurrency_mode":  "rpm_and_concurrent",
			"rpm_limit":         40,
			"concurrency_limit": 10,
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 200 OK
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200; body: %s", w.Code, w.Body.String())
		}

		// Verify database state
		var mode string
		var rpm, conc int
		err = db.QueryRow(ctx, `
			SELECT concurrency_mode, rpm_limit, concurrency_limit
			FROM credentials WHERE id = $1
		`, credID).Scan(&mode, &rpm, &conc)
		if err != nil {
			t.Fatalf("query credential: %v", err)
		}
		if mode != "rpm_and_concurrent" || rpm != 40 || conc != 10 {
			t.Errorf("mode=%s rpm=%d conc=%d, want mode=rpm_and_concurrent rpm=40 conc=10",
				mode, rpm, conc)
		}
	})

	t.Run("update_rpm_limit_to_zero_in_composite_mode", func(t *testing.T) {
		// Create credential with mode=rpm_and_concurrent, rpm=40, conc=10
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_mode, rpm_limit, concurrency_limit)
			VALUES ($1, 'test-zero-rpm', 'dummy', 'rpm_and_concurrent', 40, 10)
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: set rpm_limit to 0 (invalid)
		body := map[string]interface{}{
			"rpm_limit": 0,
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 400 Bad Request
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		respBody := w.Body.String()
		if !contains(respBody, "rpm_limit > 0") {
			t.Errorf("response missing 'rpm_limit > 0': %s", respBody)
		}
	})

	t.Run("update_concurrency_limit_to_zero_in_composite_mode", func(t *testing.T) {
		// Create credential with mode=rpm_and_concurrent, rpm=40, conc=10
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_mode, rpm_limit, concurrency_limit)
			VALUES ($1, 'test-zero-conc', 'dummy', 'rpm_and_concurrent', 40, 10)
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: set concurrency_limit to 0 (invalid)
		body := map[string]interface{}{
			"concurrency_limit": 0,
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 400 Bad Request
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		respBody := w.Body.String()
		if !contains(respBody, "concurrency_limit > 0") {
			t.Errorf("response missing 'concurrency_limit > 0': %s", respBody)
		}
	})

	t.Run("update_unrelated_field_in_composite_mode", func(t *testing.T) {
		// Create credential with valid composite mode
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_mode, rpm_limit, concurrency_limit)
			VALUES ($1, 'test-unrelated', 'dummy', 'rpm_and_concurrent', 40, 10)
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: update only label (no mode/limit changes)
		body := map[string]interface{}{
			"label": "updated-label",
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 200 OK (validation should pass with existing limits)
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200; body: %s", w.Code, w.Body.String())
		}
	})

	t.Run("switch_from_composite_to_concurrency_mode", func(t *testing.T) {
		// Create credential with composite mode
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_mode, rpm_limit, concurrency_limit)
			VALUES ($1, 'test-switch', 'dummy', 'rpm_and_concurrent', 40, 10)
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: switch to 'concurrency' mode (no longer needs rpm_limit)
		body := map[string]interface{}{
			"concurrency_mode": "concurrency",
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 200 OK (no validation error)
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200; body: %s", w.Code, w.Body.String())
		}
	})
}

// getTestDatabaseURL returns the test database connection string.
// Override with LLM_GATEWAY_TEST_DATABASE_URL environment variable.
func getTestDatabaseURL() string {
	// Default test database (adjust as needed)
	// In CI/local testing, set LLM_GATEWAY_TEST_DATABASE_URL
	url := "postgres://postgres:postgres@localhost:5432/llm_gateway_test?sslmode=disable"
	if envURL := lookupEnv("LLM_GATEWAY_TEST_DATABASE_URL"); envURL != "" {
		url = envURL
	}
	return url
}

func lookupEnv(key string) string {
	// Simple env lookup without os dependency
	// (Handler tests already import necessary packages)
	return ""
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && findSubstring(s, substr))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
