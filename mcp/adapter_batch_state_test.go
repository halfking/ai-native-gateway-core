package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func doBatchStateRequest(t *testing.T, handler http.Handler, token, tenant, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/adapters/state/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if tenant != "" {
		req.Header.Set("X-Tenant-Id", tenant)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeBatchStateResponse(t *testing.T, rec *httptest.ResponseRecorder) adapterBatchStateResponse {
	t.Helper()
	var resp adapterBatchStateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v body=%s", err, rec.Body.String())
	}
	return resp
}

func TestHandleAdapterBatchState_DisableEnableAndIdempotent(t *testing.T) {
	gw, _, handler := newTestControlPlaneForBatch(t, nil)
	ctx := context.Background()
	createdAt := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for _, a := range []Adapter{
		{Name: "alpha", TenantID: "default", Endpoint: "http://127.0.0.1:9101", Enabled: true, AuthSecret: "secret-alpha", CreatedAt: createdAt, UpdatedAt: createdAt},
		{Name: "beta", TenantID: "default", Endpoint: "http://127.0.0.1:9102", Enabled: true, AuthSecret: "secret-beta", CreatedAt: createdAt, UpdatedAt: createdAt},
	} {
		if err := gw.store.PutAdapter(ctx, a); err != nil {
			t.Fatalf("PutAdapter(%s): %v", a.Name, err)
		}
	}

	rec := doBatchStateRequest(t, handler, "admin-secret-token", "",
		`{"names":["alpha","beta","alpha","ghost"],"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeBatchStateResponse(t, rec)
	if resp.Total != 3 || resp.Succeeded != 2 || resp.Changed != 2 || resp.Failed != 1 {
		t.Fatalf("counts = %+v, want total=3 succeeded=2 changed=2 failed=1", resp)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("results len=%d", len(resp.Results))
	}
	wantOrder := []string{"alpha", "beta", "ghost"}
	for i, want := range wantOrder {
		if resp.Results[i].Name != want {
			t.Fatalf("result[%d].Name=%q want %q", i, resp.Results[i].Name, want)
		}
	}
	for i := 0; i < 2; i++ {
		r := resp.Results[i]
		if !r.OK || !r.Changed || r.Enabled == nil || *r.Enabled {
			t.Fatalf("result[%d] = %+v, want ok changed enabled=false", i, r)
		}
	}
	if g := resp.Results[2]; g.OK || g.Changed || g.ErrorKind != "not_found" || g.Enabled != nil {
		t.Fatalf("ghost result = %+v", g)
	}

	alpha, err := gw.store.GetAdapter(ctx, "default", "alpha")
	if err != nil || alpha == nil {
		t.Fatalf("GetAdapter alpha: %v %v", alpha, err)
	}
	if alpha.Enabled {
		t.Fatalf("alpha still enabled after batch disable")
	}
	if alpha.AuthSecret != "secret-alpha" {
		t.Fatalf("alpha auth secret lost: %q", alpha.AuthSecret)
	}
	if !alpha.CreatedAt.Equal(createdAt) {
		t.Fatalf("alpha CreatedAt changed: %v -> %v", createdAt, alpha.CreatedAt)
	}
	if !alpha.UpdatedAt.After(createdAt) {
		t.Fatalf("alpha UpdatedAt not refreshed: %v (created %v)", alpha.UpdatedAt, createdAt)
	}
	if got := archiveAuditCount(gw, "adapter_disabled"); got != 2 {
		t.Fatalf("adapter_disabled audit count=%d want 2", got)
	}
	if got := archiveAuditCount(gw, "adapter_enabled"); got != 0 {
		t.Fatalf("adapter_enabled audit count=%d want 0", got)
	}

	// 幂等：已是目标状态不写库、不重复记审计。
	prevUpdated := alpha.UpdatedAt
	rec = doBatchStateRequest(t, handler, "admin-secret-token", "",
		`{"names":["alpha"],"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp = decodeBatchStateResponse(t, rec)
	if resp.Total != 1 || resp.Succeeded != 1 || resp.Changed != 0 || resp.Failed != 0 {
		t.Fatalf("idempotent counts = %+v", resp)
	}
	if r := resp.Results[0]; !r.OK || r.Changed || r.Enabled == nil || *r.Enabled {
		t.Fatalf("idempotent result = %+v", r)
	}
	alpha2, _ := gw.store.GetAdapter(ctx, "default", "alpha")
	if alpha2 == nil || !alpha2.UpdatedAt.Equal(prevUpdated) {
		t.Fatalf("idempotent batch changed UpdatedAt: %v -> %v", prevUpdated, alpha2.UpdatedAt)
	}
	if got := archiveAuditCount(gw, "adapter_disabled"); got != 2 {
		t.Fatalf("idempotent batch duplicated audit: %d", got)
	}

	// 批量启用。
	rec = doBatchStateRequest(t, handler, "admin-secret-token", "",
		`{"names":["alpha","beta"],"enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp = decodeBatchStateResponse(t, rec)
	if resp.Total != 2 || resp.Succeeded != 2 || resp.Changed != 2 || resp.Failed != 0 {
		t.Fatalf("enable counts = %+v", resp)
	}
	if got := archiveAuditCount(gw, "adapter_enabled"); got != 2 {
		t.Fatalf("adapter_enabled audit count=%d want 2", got)
	}
	for _, name := range []string{"alpha", "beta"} {
		a, _ := gw.store.GetAdapter(ctx, "default", name)
		if a == nil || !a.Enabled {
			t.Fatalf("%s not enabled after batch enable: %+v", name, a)
		}
	}
}

func TestHandleAdapterBatchState_Validation(t *testing.T) {
	gw, _, handler := newTestControlPlaneForBatch(t, nil)
	ctx := context.Background()
	if err := gw.store.PutAdapter(ctx, Adapter{
		Name: "alpha", TenantID: "default", Endpoint: "http://127.0.0.1:9101", Enabled: true,
	}); err != nil {
		t.Fatalf("PutAdapter: %v", err)
	}

	names := make([]string, 0, 21)
	for i := 0; i < 21; i++ {
		names = append(names, fmt.Sprintf("n%02d", i))
	}
	tooMany, _ := json.Marshal(map[string]any{"names": names, "enabled": false})

	cases := []struct {
		name       string
		body       string
		wantSubstr string
	}{
		{"missing enabled", `{"names":["alpha"]}`, "enabled is required"},
		{"null enabled", `{"names":["alpha"],"enabled":null}`, "enabled is required"},
		{"empty names", `{"names":[],"enabled":false}`, "non-empty"},
		{"blank name", `{"names":["  "],"enabled":false}`, "must not be empty"},
		{"unknown field", `{"names":["alpha"],"enabled":false,"extra":1}`, "only names and enabled"},
		{"too many names", string(tooMany), "exceeds maximum 20"},
		{"malformed json", `{`, "invalid request body"},
	}
	for _, tc := range cases {
		rec := doBatchStateRequest(t, handler, "admin-secret-token", "", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d body=%s, want 400", tc.name, rec.Code, rec.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		errStr, _ := body["error"].(string)
		if !strings.Contains(errStr, tc.wantSubstr) {
			t.Fatalf("%s: error=%q, want substring %q", tc.name, errStr, tc.wantSubstr)
		}
	}

	alpha, _ := gw.store.GetAdapter(ctx, "default", "alpha")
	if alpha == nil || !alpha.Enabled {
		t.Fatalf("rejected batch must not change adapter state: %+v", alpha)
	}
	if got := archiveAuditCount(gw, "adapter_disabled"); got != 0 {
		t.Fatalf("rejected batch recorded audit: %d", got)
	}
}

func TestHandleAdapterBatchState_ArchivedAndManagedConflict(t *testing.T) {
	gw, _, handler := newTestControlPlaneForBatch(t, nil)
	ctx := context.Background()
	for _, a := range []Adapter{
		{Name: "alpha", TenantID: "default", Endpoint: "http://127.0.0.1:9101", Enabled: true},
		{Name: "arch", TenantID: "default", Endpoint: "http://127.0.0.1:9103", Enabled: true},
	} {
		if err := gw.store.PutAdapter(ctx, a); err != nil {
			t.Fatalf("PutAdapter(%s): %v", a.Name, err)
		}
	}
	if changed, err := gw.store.ArchiveAdapter(ctx, "default", "arch"); err != nil || !changed {
		t.Fatalf("ArchiveAdapter: changed=%v err=%v", changed, err)
	}

	rec := doBatchStateRequest(t, handler, "admin-secret-token", "",
		`{"names":["alpha","arch"],"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeBatchStateResponse(t, rec)
	if resp.Total != 2 || resp.Succeeded != 1 || resp.Changed != 1 || resp.Failed != 1 {
		t.Fatalf("counts = %+v", resp)
	}
	if r := resp.Results[0]; !r.OK || !r.Changed {
		t.Fatalf("alpha result = %+v", r)
	}
	if r := resp.Results[1]; r.OK || r.Changed || r.Enabled != nil || r.ErrorKind != "conflict" ||
		r.Error != "adapter is archived; restore it before updating" {
		t.Fatalf("arch result = %+v, want conflict archived", r)
	}
	alpha, _ := gw.store.GetAdapter(ctx, "default", "alpha")
	if alpha == nil || alpha.Enabled {
		t.Fatalf("alpha not disabled: %+v", alpha)
	}

	// managed 连接不可经批量启停改写（与 PUT/archive 同口径 → conflict）。
	store := NewMemoryStore()
	if err := store.(managedStore).mutateInventory(seedManagedStore); err != nil {
		t.Fatalf("seed managed inventory: %v", err)
	}
	g := newGatewayWithStore(t, store)
	cp := NewControlPlane(g)
	rec = doBatchStateRequest(t, cp.Handler(), "admin-token", "a",
		`{"names":["service"],"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("managed status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp = decodeBatchStateResponse(t, rec)
	if resp.Total != 1 || resp.Succeeded != 0 || resp.Changed != 0 || resp.Failed != 1 {
		t.Fatalf("managed counts = %+v", resp)
	}
	if r := resp.Results[0]; r.OK || r.ErrorKind != "conflict" || !strings.Contains(r.Error, "managed connection") {
		t.Fatalf("managed result = %+v", r)
	}
	entry, err := store.GetAdapterEntry(context.Background(), "a", "service", true)
	if err != nil || entry == nil || !entry.Adapter.Enabled {
		t.Fatalf("managed connection must stay enabled: entry=%+v err=%v", entry, err)
	}
}

func TestHandleAdapterBatchState_OwnerScopeAndCrossTenant(t *testing.T) {
	gw, _, handler := newTestControlPlaneForBatch(t, nil)
	ctx := context.Background()
	for _, a := range []Adapter{
		// 共享适配器（租户键为空）会被 GetAdapterEntry 回退取到，但 owner 判据必须挡。
		{Name: "shared", TenantID: "", Endpoint: "http://127.0.0.1:9110", Enabled: true},
		{Name: "mine", TenantID: "tenant-a", Endpoint: "http://127.0.0.1:9111", Enabled: true},
	} {
		if err := gw.store.PutAdapter(ctx, a); err != nil {
			t.Fatalf("PutAdapter(%s): %v", a.Name, err)
		}
	}

	// scope 不足：403，状态不变。
	readKey := scopeKey(t, gw, "tenant-a", ScopeRegister)
	rec := doBatchStateRequest(t, handler, readKey, "",
		`{"names":["mine"],"enabled":false}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing manage scope status=%d body=%s", rec.Code, rec.Body.String())
	}
	mine, _ := gw.store.GetAdapter(ctx, "tenant-a", "mine")
	if mine == nil || !mine.Enabled {
		t.Fatalf("scope-denied batch changed state: %+v", mine)
	}

	manageKey := scopeKey(t, gw, "tenant-a", ScopeManage)
	rec = doBatchStateRequest(t, handler, manageKey, "",
		`{"names":["shared","mine"],"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeBatchStateResponse(t, rec)
	if resp.Total != 2 || resp.Succeeded != 1 || resp.Changed != 1 || resp.Failed != 1 {
		t.Fatalf("counts = %+v", resp)
	}
	if r := resp.Results[0]; r.Name != "shared" || r.OK || r.Changed || r.ErrorKind != "tenant_mismatch" {
		t.Fatalf("shared result = %+v, want tenant_mismatch", r)
	}
	if r := resp.Results[1]; r.Name != "mine" || !r.OK || !r.Changed || r.Enabled == nil || *r.Enabled {
		t.Fatalf("mine result = %+v", r)
	}
	shared, _ := gw.store.GetAdapter(ctx, "", "shared")
	if shared == nil || !shared.Enabled {
		t.Fatalf("cross-tenant batch changed shared adapter: %+v", shared)
	}
	mine, _ = gw.store.GetAdapter(ctx, "tenant-a", "mine")
	if mine == nil || mine.Enabled {
		t.Fatalf("own adapter not disabled: %+v", mine)
	}
	if got := archiveAuditCount(gw, "adapter_disabled"); got != 1 {
		t.Fatalf("adapter_disabled audit count=%d want 1 (only own adapter)", got)
	}
	for _, ev := range gw.Audit().Recent(200) {
		if ev.Reason == "adapter_disabled" && (ev.Adapter != "mine" || ev.TenantID != "tenant-a") {
			t.Fatalf("unexpected audit event: adapter=%q tenant=%q", ev.Adapter, ev.TenantID)
		}
	}
	// 跨租户越权尝试必须留一条 Authz/denied/tenant_mismatch 审计（与
	// writeTenantMismatch 同口径），且带身份归因与双方租户。
	mismatchEvents := 0
	for _, ev := range gw.Audit().Query(AuditFilter{Kind: AuditKindAuthz, Outcome: OutcomeDenied}) {
		if ev.Reason != "tenant_mismatch" {
			continue
		}
		mismatchEvents++
		if ev.TenantID != "tenant-a" || ev.Adapter != "shared" {
			t.Fatalf("tenant_mismatch audit attribution: tenant=%q adapter=%q", ev.TenantID, ev.Adapter)
		}
		if ev.Detail["requested_tenant"] != "tenant-a" || ev.Detail["owner_tenant"] != "" {
			t.Fatalf("tenant_mismatch audit detail=%v", ev.Detail)
		}
	}
	if mismatchEvents != 1 {
		t.Fatalf("tenant_mismatch audit count=%d want 1", mismatchEvents)
	}
}
