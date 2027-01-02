package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestControlPlaneForBatch(t *testing.T, regSyncCfg *RegistrySyncConfig) (*Gateway, *ControlPlane, http.Handler) {
	t.Helper()
	store := NewMemoryStore()
	cfg := Config{
		Store:      store,
		AdminToken: "admin-secret-token",
	}
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	if regSyncCfg != nil {
		gw.registrySync = NewRegistrySyncer(*regSyncCfg, store)
	}
	cp := NewControlPlane(gw)
	return gw, cp, cp.Handler()
}

func doAdminRequest(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Authorization", "Bearer admin-secret-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestHandleAdapterHealthCheckBatch_HappyPathAndHealthCompat(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	gw, _, handler := newTestControlPlaneForBatch(t, nil)
	ctx := context.Background()
	for _, a := range []Adapter{
		{Name: "alpha", TenantID: "default", Endpoint: okSrv.URL, Enabled: true},
		{Name: "beta", TenantID: "default", Endpoint: failSrv.URL, Enabled: true},
		{Name: "meta-bad", TenantID: "default", Endpoint: "http://169.254.169.254/latest/meta-data/", Enabled: true},
	} {
		if err := gw.store.PutAdapter(ctx, a); err != nil {
			t.Fatalf("PutAdapter(%s): %v", a.Name, err)
		}
	}

	rec := doAdminRequest(t, handler, http.MethodPost, "/adapters/health-check/batch",
		`{"names":["alpha","beta","alpha","ghost","meta-bad"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp adapterBatchHealthCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Total != 4 || resp.Succeeded != 1 || resp.Failed != 3 {
		t.Fatalf("unexpected counts: %+v", resp)
	}
	wantOrder := []string{"alpha", "beta", "ghost", "meta-bad"}
	for i, want := range wantOrder {
		if resp.Results[i].Name != want {
			t.Fatalf("result[%d].Name = %q, want %q", i, resp.Results[i].Name, want)
		}
	}
	if !resp.Results[0].OK || resp.Results[0].StatusCode != 200 {
		t.Fatalf("alpha should be ok: %+v", resp.Results[0])
	}
	if resp.Results[1].OK || resp.Results[1].ErrorKind != "server" {
		t.Fatalf("beta should fail with server: %+v", resp.Results[1])
	}
	if resp.Results[2].OK || resp.Results[2].ErrorKind != "not_found" {
		t.Fatalf("ghost should fail with not_found: %+v", resp.Results[2])
	}
	if resp.Results[3].OK || resp.Results[3].ErrorKind != "config" {
		t.Fatalf("meta-bad should fail with config: %+v", resp.Results[3])
	}

	// Verify /health compatibility: health_source == "probe" and last_probe populated.
	hRec := doAdminRequest(t, handler, http.MethodGet, "/health", "")
	if hRec.Code != http.StatusOK {
		t.Fatalf("GET /health status=%d body=%s", hRec.Code, hRec.Body.String())
	}
	var hBody map[string]any
	if err := json.Unmarshal(hRec.Body.Bytes(), &hBody); err != nil {
		t.Fatalf("decode /health: %v", err)
	}
	adaptersRaw, ok := hBody["adapters"].([]any)
	if !ok {
		t.Fatalf("/health missing adapters list: %s", hRec.Body.String())
	}
	var alphaHealth map[string]any
	for _, item := range adaptersRaw {
		if m, ok := item.(map[string]any); ok && m["name"] == "alpha" {
			alphaHealth = m
			break
		}
	}
	if alphaHealth == nil || alphaHealth["health_source"] != "probe" || alphaHealth["last_probe"] == nil {
		t.Fatalf("alpha /health compat broken: %#v", alphaHealth)
	}

	// Verify audit events recorded for registered adapters (alpha, beta, meta-bad).
	events := gw.Audit().Query(AuditFilter{Kind: AuditKindAdapterHealthCheck})
	if len(events) < 3 {
		t.Fatalf("expected >= 3 audit events, got %d", len(events))
	}
}

func TestHandleAdapterHealthCheckBatch_RejectsInvalidInputs(t *testing.T) {
	_, _, handler := newTestControlPlaneForBatch(t, nil)

	rec := doAdminRequest(t, handler, http.MethodPost, "/adapters/health-check/batch",
		`{"names":["a"],"url":"http://127.0.0.1:8080"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown url field, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = doAdminRequest(t, handler, http.MethodPost, "/adapters/health-check/batch", `{"names":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty names, got %d", rec.Code)
	}

	rec = doAdminRequest(t, handler, http.MethodPost, "/adapters/health-check/batch", `{"names":["ok","  "]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for blank adapter name, got %d", rec.Code)
	}

	names := make([]string, maxAdapterBatchHealthCheck+1)
	for i := range names {
		names[i] = fmt.Sprintf("adapter-%d", i)
	}
	payload, _ := json.Marshal(map[string]any{"names": names})
	rec = doAdminRequest(t, handler, http.MethodPost, "/adapters/health-check/batch", string(payload))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized batch, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleAdapterHealthCheckBatch_BoundedConcurrency(t *testing.T) {
	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		inFlight.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	gw, _, handler := newTestControlPlaneForBatch(t, nil)
	ctx := context.Background()
	names := make([]string, 10)
	for i := range names {
		name := fmt.Sprintf("slow-%d", i)
		names[i] = name
		if err := gw.store.PutAdapter(ctx, Adapter{
			Name: name, TenantID: "default", Endpoint: slowSrv.URL, Enabled: true,
		}); err != nil {
			t.Fatalf("PutAdapter: %v", err)
		}
	}
	payload, _ := json.Marshal(map[string]any{"names": names})
	rec := doAdminRequest(t, handler, http.MethodPost, "/adapters/health-check/batch", string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if peak := maxSeen.Load(); peak > adapterBatchHealthCheckConcurrency {
		t.Fatalf("concurrency exceeded bound: peak=%d limit=%d", peak, adapterBatchHealthCheckConcurrency)
	}
}

func TestHandleRegistrySync_DisabledAndEnabled(t *testing.T) {
	_, _, handlerDisabled := newTestControlPlaneForBatch(t, nil)
	rec := doAdminRequest(t, handlerDisabled, http.MethodPost, "/registry/sync", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when registry sync disabled, got %d: %s", rec.Code, rec.Body.String())
	}

	var failUpstream atomic.Bool
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failUpstream.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"servers":[{"id":"mcp-memora","name":"Memora","transport":"http","auth_mode":"none","endpoint":"http://127.0.0.1:19999/mcp","enabled":true}],"count":1,"scope":"tenant"}`))
	}))
	defer regSrv.Close()

	gw, _, handler := newTestControlPlaneForBatch(t, &RegistrySyncConfig{
		URL:      regSrv.URL,
		Token:    "test-token",
		Interval: time.Minute,
	})

	rec = doAdminRequest(t, handler, http.MethodPost, "/registry/sync", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on manual sync, got %d: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("expected ok:true in response: %s", rec.Body.String())
	}
	ad, err := gw.store.GetAdapter(context.Background(), "default", "memora")
	if err != nil || ad == nil {
		t.Fatalf("expected synced adapter 'memora' in store, err=%v", err)
	}

	failUpstream.Store(true)
	rec = doAdminRequest(t, handler, http.MethodPost, "/registry/sync", "")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 when upstream registry fails, got %d: %s", rec.Code, rec.Body.String())
	}

	events := gw.Audit().Query(AuditFilter{Kind: AuditKindRegistrySync})
	if len(events) != 2 {
		t.Fatalf("expected 2 registry.sync audit events, got %d", len(events))
	}
	if events[0].Outcome != "denied" || events[1].Outcome != "allowed" {
		t.Fatalf("unexpected audit outcomes: %+v", events)
	}
}
