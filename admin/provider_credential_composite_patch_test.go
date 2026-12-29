package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
	dbURL := getTestDatabaseURL()
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL / TEST_PG_DSN / TEST_DB_URL not set — real-database regression skipped")
	}
	db, err := pgxpool.New(ctx, dbURL)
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
		INSERT INTO providers (code, display_name, protocol, base_url)
		VALUES ('test-rpm-patch', 'Test RPM Patch', 'openai', 'https://example.invalid')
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
		if detail := credentialErrorDetail(t, respBody); !strings.Contains(detail, "rpm_limit > 0") {
			t.Errorf("error detail = %q, want mention of 'rpm_limit > 0' (body: %s)", detail, respBody)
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
		if detail := credentialErrorDetail(t, respBody); !strings.Contains(detail, "concurrency_limit") {
			t.Errorf("error detail = %q, want mention of concurrency_limit (body: %s)", detail, respBody)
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
		if detail := credentialErrorDetail(t, respBody); !strings.Contains(detail, "rpm_limit > 0") {
			t.Errorf("error detail = %q, want mention of 'rpm_limit > 0' (body: %s)", detail, respBody)
		}
	})

	t.Run("update_concurrency_limit_to_zero_in_composite_mode", func(t *testing.T) {
		// Create credential with mode=rpm_and_concurrent, rpm=40, conc=10
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_mode, rpm_limit, concurrency_limit, fp_slot_limit)
			VALUES ($1, 'test-zero-conc', 'dummy', 'rpm_and_concurrent', 40, 10, 0)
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
		if detail := credentialErrorDetail(t, respBody); !strings.Contains(detail, "concurrency_limit") {
			t.Errorf("error detail = %q, want mention of concurrency_limit (body: %s)", detail, respBody)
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

	t.Run("update_negative_rpm_limit", func(t *testing.T) {
		// Create credential with valid composite mode
		var credID int
		err := db.QueryRow(ctx, `
			INSERT INTO credentials (provider_id, label, secret_ciphertext, 
			                         concurrency_mode, rpm_limit, concurrency_limit, fp_slot_limit)
			VALUES ($1, 'test-negative', 'dummy', 'rpm_and_concurrent', 40, 10, 0)
			RETURNING id
		`, providerID).Scan(&credID)
		if err != nil {
			t.Fatalf("create credential: %v", err)
		}
		defer db.Exec(ctx, "DELETE FROM credentials WHERE id = $1", credID)

		// PATCH: set rpm_limit to negative value (should be rejected by range validation)
		body := map[string]interface{}{
			"rpm_limit": -1,
		}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest("PATCH", "/api/providers/1/credentials/1", bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()

		h.updateCredential(w, req, providerID, credID)

		// Expect: 400 Bad Request (rpm_limit must be >= 0)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		respBody := w.Body.String()
		if detail := credentialErrorDetail(t, respBody); !strings.Contains(detail, "rpm_limit must be >= 0") {
			t.Errorf("error detail = %q, want mention of 'rpm_limit must be >= 0' (body: %s)", detail, respBody)
		}
	})
}

// credentialErrorDetail decodes the unified {"error":{"detail":...}} error body
// so assertions compare the decoded message (raw JSON HTML-escapes ">").
func credentialErrorDetail(t *testing.T, body string) string {
	t.Helper()
	var env struct {
		Error struct {
			Detail string `json:"detail"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("decode error body %q: %v", body, err)
	}
	return env.Error.Detail
}

// getTestDatabaseURL returns the test database connection string.
// Uses the repo-wide real-DB env names (datasource fact source:
// scripts/audit/datasource_env.sh): TEST_DATABASE_URL / TEST_DB_URL / TEST_PG_DSN.
func getTestDatabaseURL() string {
	for _, env := range []string{"TEST_DATABASE_URL", "TEST_PG_DSN", "TEST_DB_URL"} {
		if envURL := os.Getenv(env); envURL != "" {
			return envURL
		}
	}
	return ""
}
