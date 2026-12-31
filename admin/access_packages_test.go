package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/accesspackage"
)

func TestCreateAccessPackageValidationBeforeDB(t *testing.T) {
	h := &Handler{}
	cases := []struct {
		name string
		body string
	}{
		{"bad json", `{not-json`},
		{"missing code/name", `{}`},
		{"invalid status", `{"code":"p1","name":"P1","status":"weird"}`},
		{"invalid visibility", `{"code":"p1","name":"P1","visibility":"private"}`},
		{"invalid billing period", `{"code":"p1","name":"P1","billing_period":"weekly"}`},
		{"negative base price", `{"code":"p1","name":"P1","base_price_cents":-1}`},
		{"negative included", `{"code":"p1","name":"P1","included_usd":-1}`},
		{"negative overage", `{"code":"p1","name":"P1","overage_multiplier":-1}`},
		{"bad effective_from", `{"code":"p1","name":"P1","effective_from":"not-a-date"}`},
		{"effective_to before from", `{"code":"p1","name":"P1","effective_from":"2026-12-22T00:00:00Z","effective_to":"2026-12-21T00:00:00Z"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/admin/access-packages", bytes.NewBufferString(tc.body))
			rr := httptest.NewRecorder()
			h.createAccessPackage(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestAccessPackageMemberAndPriceValidationBeforeDB(t *testing.T) {
	h := &Handler{}
	cases := []struct {
		name   string
		method string
		body   string
		fn     func(http.ResponseWriter, *http.Request)
	}{
		{
			name: "member invalid type", method: http.MethodPost,
			body: `{"member_type":"node","member_id":1}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.addAccessPackageMember(w, r, 1) },
		},
		{
			name: "member id zero", method: http.MethodPost,
			body: `{"member_type":"model","member_id":0}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.addAccessPackageMember(w, r, 1) },
		},
		{
			name: "grant missing tenant", method: http.MethodPost,
			body: `{"tenant_id":"  "}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.upsertAccessPackageGrant(w, r, 1) },
		},
		{
			name: "grant invalid status", method: http.MethodPost,
			body: `{"tenant_id":"t1","status":"paused"}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.upsertAccessPackageGrant(w, r, 1) },
		},
		{
			name: "grant valid_until before from", method: http.MethodPost,
			body: `{"tenant_id":"t1","valid_from":"2026-12-22T00:00:00Z","valid_until":"2026-12-21T00:00:00Z"}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.upsertAccessPackageGrant(w, r, 1) },
		},
		{
			name: "price invalid scope", method: http.MethodPost,
			body: `{"scope":"tenant"}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.createAccessPackagePrice(w, r, 1) },
		},
		{
			name: "price model missing canonical", method: http.MethodPost,
			body: `{"scope":"model","price_in_per_1m":1}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.createAccessPackagePrice(w, r, 1) },
		},
		{
			name: "price negative", method: http.MethodPost,
			body: `{"scope":"default","price_in_per_1m":-1}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.createAccessPackagePrice(w, r, 1) },
		},
		{
			name: "price bad date", method: http.MethodPost,
			body: `{"scope":"default","effective_to":"bad"}`,
			fn:   func(w http.ResponseWriter, r *http.Request) { h.createAccessPackagePrice(w, r, 1) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/x", bytes.NewBufferString(tc.body))
			rr := httptest.NewRecorder()
			tc.fn(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestUpdateCredentialBalanceMetadataValidationBeforeDB(t *testing.T) {
	h := &Handler{}
	cases := []string{
		`{"balance_spend_mode":"turbo"}`,
		`{"balance_expiring_usd":-1}`,
		`{"balance_period_value_usd":-2}`,
		`{"balance_expires_at":"yesterday"}`,
	}
	for _, body := range cases {
		req := httptest.NewRequest(http.MethodPatch, "/x", bytes.NewBufferString(body))
		rr := httptest.NewRecorder()
		h.updateCredential(rr, req, 1, 1)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("body %s: expected 400, got %d: %s", body, rr.Code, rr.Body.String())
		}
	}
}

func TestAccessPackageEffectiveEndpoint(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/access-packages/effective?tenant_id=t1", nil)
	rr := httptest.NewRecorder()
	h.handleAccessPackageEffective(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil checker expected 503, got %d", rr.Code)
	}

	h.accessPackages = accesspackage.NewChecker(nil)
	req = httptest.NewRequest(http.MethodGet, "/api/admin/access-packages/effective", nil)
	rr = httptest.NewRecorder()
	h.handleAccessPackageEffective(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("missing tenant_id expected 400, got %d", rr.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/admin/access-packages/effective?tenant_id=t1&canonical_id=100&provider_id=7&credential_id=55", nil)
	rr = httptest.NewRecorder()
	h.handleAccessPackageEffective(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("fail-open checker expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte(`"allowed":true`)) ||
		!bytes.Contains(rr.Body.Bytes(), []byte(`"reason":"fail_open"`)) {
		t.Fatalf("unexpected effective response: %s", rr.Body.String())
	}
}

func TestBalanceQueueHandlerGuards(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/routing/balance-queue", nil)
	rr := httptest.NewRecorder()
	h.handleRoutingBalanceQueue(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST expected 405, got %d", rr.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/routing/balance-queue", nil)
	rr = httptest.NewRecorder()
	h.handleRoutingBalanceQueue(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil DB expected 503, got %d", rr.Code)
	}
}

func TestValidateAccessPackageWindow(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	if err := validateAccessPackageWindow(&t1, &t2); err != nil {
		t.Fatalf("valid window rejected: %v", err)
	}
	if err := validateAccessPackageWindow(&t1, nil); err != nil {
		t.Fatalf("open-ended window rejected: %v", err)
	}
	if err := validateAccessPackageWindow(&t1, &t1); err == nil {
		t.Fatal("equal boundaries must be rejected")
	}
	if err := validateAccessPackageWindow(&t2, &t1); err == nil {
		t.Fatal("inverted window must be rejected")
	}
}

func TestParseHelpers(t *testing.T) {
	if tptr, err := parseAccessPackageTime(nil, "x"); err != nil || tptr != nil {
		t.Fatalf("nil should yield nil")
	}
	empty := "  "
	if tptr, err := parseAccessPackageTime(&empty, "x"); err != nil || tptr != nil {
		t.Fatalf("empty should yield nil")
	}
	raw := "2026-12-21T08:00:00+08:00"
	got, err := parseAccessPackageTime(&raw, "x")
	if err != nil || got == nil || got.Hour() != 0 || got.Day() != 21 {
		t.Fatalf("parse RFC3339 failed: %v %v", got, err)
	}
	bad := "nope"
	if _, err := parseAccessPackageTime(&bad, "x"); err == nil {
		t.Fatal("bad time should error")
	}
	if v, err := parsePositiveQueryInt("12", "x"); err != nil || v != 12 {
		t.Fatalf("parsePositiveQueryInt(12) = %d, %v", v, err)
	}
	if _, err := parsePositiveQueryInt("-1", "x"); err == nil {
		t.Fatal("negative id must error")
	}
	if ws := parseBalancePlanWindows(`{"windows":[{"window":"5h","used_percent":80}]}`); len(ws) != 1 || ws[0].UsedPercent != 80 {
		t.Fatalf("wrapper parse got %+v", ws)
	}
	if ws := parseBalancePlanWindows(`[{"window":"7d","used_percent":10}]`); len(ws) != 1 || ws[0].Window != "7d" {
		t.Fatalf("array parse got %+v", ws)
	}
}
