package admin

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"log/slog"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// beginCredKeyTx opens the transaction used by deleteCredentialKey and
// resetCredentialKey. Tests override beginCredKeyTxOverride to plug in
// pgxmock; production callers fall back to h.db.Begin.
//
// This mirrors the beginApprovalTx / beginApprovalTxOverride seam in
// stats.go: Handler.db is the concrete *pgxpool.Pool type, so tests
// can't inject a mock pool directly without touching the field. The
// override lets credential_keys_test.go drive the FOR-UPDATE + DELETE/
// UPDATE flow against an in-process mock pool.
func beginCredKeyTx(ctx context.Context, h *Handler) (pgx.Tx, error) {
	if beginCredKeyTxOverride != nil {
		return beginCredKeyTxOverride(ctx, h)
	}
	if h == nil || h.db == nil {
		return nil, fmt.Errorf("admin handler: nil database pool")
	}
	return h.db.Begin(ctx)
}

// beginCredKeyTxOverride lets tests inject a fake pgx.Tx source. Nil in
// production; the variable is package-private to keep the seam from
// leaking into other packages.
var beginCredKeyTxOverride func(ctx context.Context, h *Handler) (pgx.Tx, error)

// handleCredentialKeys manages the extra keys on a credential (migration 076).
//
//	GET    /api/providers/{id}/credentials/{cid}/keys
//	       → list extra keys (masked, never plaintext)
//	POST   /api/providers/{id}/credentials/{cid}/keys
//	       body: {"api_key": "...", "label": "..."} → add an extra key
//	DELETE /api/providers/{id}/credentials/{cid}/keys/{kid}
//	       → remove an extra key by kid_index
//	PATCH  /api/providers/{id}/credentials/{cid}/keys/{kid}
//	       body: {"status": "active"} → reset an invalid/terminal key to active
//
// The primary key (kid_index 0) lives in credentials.secret_ciphertext and is
// NOT managed here — it's revealed/rotated via the existing reveal/lifecycle
// endpoints. Only kid_index >= 1 (extras) are mutable here.
func (h *Handler) handleCredentialKeys(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	// Parse optional /keys/{kid} suffix from the URL to distinguish
	// collection ops (GET/POST) from item ops (DELETE/PATCH on {kid}).
	kidStr := ""
	if idx := strings.Index(r.URL.Path, "/keys/"); idx >= 0 {
		kidStr = r.URL.Path[idx+len("/keys/"):]
	}

	switch {
	case kidStr == "" && r.Method == http.MethodGet:
		h.listCredentialKeys(w, r, providerID, credID)
	case kidStr == "" && r.Method == http.MethodPost:
		h.addCredentialKey(w, r, providerID, credID)
	case kidStr != "" && r.Method == http.MethodDelete:
		kid, err := strconv.Atoi(kidStr)
		if err != nil || kid < 1 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid kid_index (must be >= 1)", nil)
			return
		}
		h.deleteCredentialKey(w, r, providerID, credID, kid)
	case kidStr != "" && r.Method == http.MethodPatch:
		kid, err := strconv.Atoi(kidStr)
		if err != nil || kid < 1 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid kid_index (must be >= 1)", nil)
			return
		}
		h.resetCredentialKey(w, r, providerID, credID, kid)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// listCredentialKeys returns the extra keys for a credential, masked.
func (h *Handler) listCredentialKeys(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	rows, err := h.db.Query(ctx, `
		SELECT ck.kid_index, COALESCE(ck.label,''), ck.status, ck.secret_ciphertext,
		       ck.last_used_at, ck.last_failed_at, ck.created_at
		FROM credential_keys ck
		JOIN credentials c ON c.id = ck.credential_id
		WHERE ck.credential_id = $1 AND c.provider_id = $2
          AND c.status <> 'deleted'
		ORDER BY ck.kid_index
	`, credID, providerID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type keyInfo struct {
		KidIndex     int     `json:"kid_index"`
		Label        string  `json:"label"`
		Masked       string  `json:"masked"`
		Status       string  `json:"status"`
		LastUsedAt   *string `json:"last_used_at,omitempty"`
		LastFailedAt *string `json:"last_failed_at,omitempty"`
		CreatedAt    string  `json:"created_at"`
	}
	var keys []keyInfo
	for rows.Next() {
		var ki keyInfo
		var ciphertext []byte
		var lastUsed, lastFailed *time.Time
		var createdAt time.Time
		if err := rows.Scan(&ki.KidIndex, &ki.Label, &ki.Status, &ciphertext,
			&lastUsed, &lastFailed, &createdAt); err != nil {
			writeInternalErr(w, "scan failed", err)
			return
		}
		// decrypt for masking only — never return plaintext
		if pt, _, derr := h.decryptCred(string(ciphertext)); derr == nil {
			ki.Masked = maskAPIKey(pt)
		}
		if lastUsed != nil {
			s := lastUsed.UTC().Format(time.RFC3339)
			ki.LastUsedAt = &s
		}
		if lastFailed != nil {
			s := lastFailed.UTC().Format(time.RFC3339)
			ki.LastFailedAt = &s
		}
		ki.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		keys = append(keys, ki)
	}
	// 迭代中断会让"该凭据有几把轮换 key"少报，且 kid_index 缺口无提示。
	if writeAggRowsErr(w, r.Context(), "credentialKeys.list", rows.Err()) {
		return
	}
	if keys == nil {
		keys = []keyInfo{}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

// addCredentialKey appends a new extra key to a credential.
func (h *Handler) addCredentialKey(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	var req struct {
		APIKey string `json:"api_key"`
		Label  string `json:"label"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.APIKey = strings.TrimSpace(req.APIKey)
	if req.APIKey == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "api_key required", nil)
		return
	}

	// 2026-09-07 本地托管供应商：凭据由系统自动管理，不允许追加 extra key。
	if isLocalKind(h.providerKindByID(r.Context(), providerID)) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, errLocalCredentialImmutable, nil)
		return
	}

	encrypted, err := h.encryptCred([]byte(req.APIKey))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "encryption failed", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tx, err := h.db.Begin(ctx)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "begin transaction failed", nil)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // harmless after successful Commit

	var credTenant string
	err = tx.QueryRow(ctx, `
		SELECT tenant_id
		FROM credentials
		WHERE id = $1 AND provider_id = $2 AND status <> 'deleted'
		FOR UPDATE
	`, credID, providerID).Scan(&credTenant)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}

	// Find the next free kid_index while holding a row lock on the parent
	// credential. This avoids MAX(kid_index)+1 races where concurrent POSTs can
	// select the same kid and silently overwrite each other.
	var maxKid int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(kid_index), 0) FROM credential_keys WHERE credential_id = $1
	`, credID).Scan(&maxKid); err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	newKid := maxKid + 1

	_, err = tx.Exec(ctx, `
		INSERT INTO credential_keys (credential_id, kid_index, secret_ciphertext, status, label, tenant_id)
		VALUES ($1, $2, $3, 'active', NULLIF($4,''), $5)
	`, credID, newKid, encrypted, req.Label, credTenant)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "insert failed", nil)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "commit failed", nil)
		return
	}

	// invalidate candidate cache and reset in-memory rotator so the next request
	// re-enriches/rebuilds from the current DB key set.
	provider.InvalidateCandidateCacheForCredential(credID)
	provider.ResetKeyRotatorForCredential(credID)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"kid_index": newKid, "message": "ok"})
}

// deleteCredentialKey removes an extra key by kid_index. The transaction holds
// a FOR UPDATE row lock on the parent credential so the DB write and the
// in-process cache+rotator invalidation commit together against any concurrent
// POST /keys on the same credential.
func (h *Handler) deleteCredentialKey(w http.ResponseWriter, r *http.Request, providerID, credID, kid int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tx, err := beginCredKeyTx(ctx, h)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "begin transaction failed", nil)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // harmless after successful Commit

	// Lock the parent credential row so concurrent add/list/status flips on the
	// same credential serialize. Mirrors addCredentialKey's pattern. The actual
	// FOR UPDATE here is what serializes against addCredentialKey's own
	// FOR UPDATE; without this lock a concurrent POST /keys could insert a
	// new kid_index between our ownership check and our DELETE.
	var credTenant string
	if err := tx.QueryRow(ctx, `
		SELECT tenant_id
		FROM credentials
		WHERE id = $1 AND provider_id = $2 AND status <> 'deleted'
		FOR UPDATE
	`, credID, providerID).Scan(&credTenant); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM credential_keys
		WHERE credential_id = $1 AND kid_index = $2
	`, credID, kid)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "delete failed", nil)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "key not found", nil)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "commit failed", nil)
		return
	}
	provider.InvalidateCandidateCacheForCredential(credID)
	// Deleting a key changes the *set* (not just one slot's status), so wipe
	// the rotator entirely so the next EnsureCred rebuilds from the new DB set.
	provider.ResetKeyRotatorForCredential(credID)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"message": "deleted"})
}

// resetCredentialKey marks an invalid/terminal key active again (e.g. after
// an operator tops up balance). The transaction holds a FOR UPDATE row lock
// on the parent credential so the DB write and the in-process rotator
// invalidation commit together; the surgical ResetKey(credID, kid) preserves
// the health state of sibling keys (admin can flip one key without nuking
// the round-robin state for the others).
func (h *Handler) resetCredentialKey(w http.ResponseWriter, r *http.Request, providerID, credID, kid int) {
	var req struct {
		Status string `json:"status"`
	}
	// body optional; default to "active"
	_ = readJSONRequired(r, &req)
	if req.Status == "" {
		req.Status = "active"
	}
	if req.Status != "active" && req.Status != "invalid" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "status must be 'active' or 'invalid'", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tx, err := beginCredKeyTx(ctx, h)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "begin transaction failed", nil)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var credTenant string
	if err := tx.QueryRow(ctx, `
		SELECT tenant_id
		FROM credentials
		WHERE id = $1 AND provider_id = $2 AND status <> 'deleted'
		FOR UPDATE
	`, credID, providerID).Scan(&credTenant); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	tag, err := tx.Exec(ctx, `
		UPDATE credential_keys
		SET status = $3
		WHERE credential_id = $1 AND kid_index = $2
	`, credID, kid, req.Status)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "update failed", nil)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "key not found", nil)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "commit failed", nil)
		return
	}
	provider.InvalidateCandidateCacheForCredential(credID)
	// Surgical reset: only the targeted key's in-memory state changes. Sibling
	// keys' round-robin health counters and the rotator's cursor are preserved.
	provider.ResetKeyRotatorKey(credID, kid)
	slog.Info("credential key status reset",
		"credential_id", credID, "kid_index", kid, "status", req.Status)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"message": "updated", "status": req.Status})
}
