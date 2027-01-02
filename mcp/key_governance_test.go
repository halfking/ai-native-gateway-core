package mcp

// key_governance_test.go — Key 到期与最近使用治理视图门（2027-W01 R3 收尾）。
//
// 守住的契约：
//   - GET /keys 在原有脱敏 Key 字段之上附加只读派生字段（lifecycle/active/
//     expired/expiring_soon/never_used/expires_in_seconds/last_used_age_seconds），
//     不落盘、不改授权；
//   - lifecycle 状态优先于到期：revoked / inactive / expired / active；过期口径
//     与 Key.Active(now) 一致；7 天窗口标 expiring_soon；
//   - summary 与 keys 同口径（分区计数之和 == total）；
//   - usage 明确返回可用性：调用量/令牌计数无数据源 ⇒ available=false、
//     calls/tokens 为 null、source=unavailable（不从审计环伪造数字）；
//   - TouchKey（数据面真实调用）会推进 last_used_at 并反映到视图；
//   - 权限与隔离：需要 mcp.manage（register 403）；业务 key 只能看自己租户，
//     不泄露其他租户 key；响应不含 hash/明文。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func keysByName(t *testing.T, body map[string]any) map[string]map[string]any {
	t.Helper()
	list, ok := body["keys"].([]any)
	if !ok {
		t.Fatalf("keys missing in body: %v", body)
	}
	out := map[string]map[string]any{}
	for _, it := range list {
		m, _ := it.(map[string]any)
		name, _ := m["name"].(string)
		if name == "" {
			name, _ = m["id"].(string)
		}
		out[name] = m
	}
	return out
}

func numField(t *testing.T, m map[string]any, key string) (float64, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("field %s = %T (%v), want number", key, v, v)
	}
	return f, true
}

func TestKeyGovernanceLifecycleAndSummary(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	g, srv := newTestGateway(t, nil, func(cfg *Config) {
		cfg.Now = func() time.Time { return now }
	})
	ctx := context.Background()

	create := func(body string) (string, string) {
		t.Helper()
		status, resp, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys", body)
		if status != http.StatusCreated {
			t.Fatalf("create key status=%d raw=%s", status, raw)
		}
		secret, _ := resp["secret"].(string)
		key, _ := resp["key"].(map[string]any)
		id, _ := key["id"].(string)
		if id == "" || secret == "" {
			t.Fatalf("create key response missing id/secret: %s", raw)
		}
		return id, secret
	}

	_, activeSecret := create(`{"tenant_id":"default","name":"k-active","scopes":["mcp.read","mcp.execute"]}`)
	create(`{"tenant_id":"default","name":"k-expiring","scopes":["mcp.read"],"expires_at":"2027-01-05T12:00:00Z"}`)
	create(`{"tenant_id":"default","name":"k-expired","scopes":["mcp.read"],"expires_at":"2027-01-02T11:00:00Z"}`)
	revokedID, _ := create(`{"tenant_id":"default","name":"k-revoked","scopes":["mcp.read"]}`)
	if status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys/"+revokedID+"/revoke", ""); status != http.StatusOK {
		t.Fatalf("revoke status=%d raw=%s", status, raw)
	}
	usedID, usedSecret := create(`{"tenant_id":"default","name":"k-used","scopes":["mcp.read","mcp.execute"]}`)
	if err := g.store.TouchKey(ctx, "default", usedID, now.Add(-90*time.Second)); err != nil {
		t.Fatalf("touch key: %v", err)
	}
	// inactive key：直接落库（控制面签发恒为 active）。
	if err := g.store.PutKey(ctx, Key{
		ID: "key_inactive_1", TenantID: "default", Name: "k-inactive", Status: StatusInactive,
		Scopes: []string{ScopeRead}, CreatedAt: now,
	}); err != nil {
		t.Fatalf("put inactive key: %v", err)
	}

	status, body, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", "")
	if status != http.StatusOK {
		t.Fatalf("list keys status=%d raw=%s", status, raw)
	}
	if strings.Contains(raw, "hash") {
		t.Fatalf("keys list leaked hash field: %s", raw)
	}
	if strings.Contains(raw, activeSecret) || strings.Contains(raw, usedSecret) {
		t.Fatalf("keys list leaked plaintext secret: %s", raw)
	}
	byName := keysByName(t, body)

	// active：未设到期/未使用。
	ka := byName["k-active"]
	if ka["lifecycle"] != "active" || ka["active"] != true || ka["expired"] != false || ka["never_used"] != true || ka["expiring_soon"] != false {
		t.Fatalf("k-active view = %v", ka)
	}
	if _, has := ka["expires_in_seconds"]; has {
		t.Fatalf("k-active must not have expires_in_seconds: %v", ka)
	}
	if _, has := ka["last_used_age_seconds"]; has {
		t.Fatalf("never-used key must not have last_used_age_seconds: %v", ka)
	}

	// expiring：3 天后到期 ⇒ expiring_soon + 正秒数。
	ke := byName["k-expiring"]
	if ke["lifecycle"] != "active" || ke["active"] != true || ke["expiring_soon"] != true || ke["expired"] != false {
		t.Fatalf("k-expiring view = %v", ke)
	}
	if secs, ok := numField(t, ke, "expires_in_seconds"); !ok || secs != 3*24*3600 {
		t.Fatalf("k-expiring expires_in_seconds = %v ok=%v want %d", secs, ok, 3*24*3600)
	}

	// expired：过期 1 小时 ⇒ 负秒数且 active=false。
	kx := byName["k-expired"]
	if kx["lifecycle"] != "expired" || kx["active"] != false || kx["expired"] != true || kx["expiring_soon"] != false {
		t.Fatalf("k-expired view = %v", kx)
	}
	if secs, ok := numField(t, kx, "expires_in_seconds"); !ok || secs != -3600 {
		t.Fatalf("k-expired expires_in_seconds = %v ok=%v want -3600", secs, ok)
	}

	// revoked：状态优先（active=false，lifecycle=revoked）。
	kr := byName["k-revoked"]
	if kr["lifecycle"] != "revoked" || kr["active"] != false || kr["expired"] != false {
		t.Fatalf("k-revoked view = %v", kr)
	}

	// inactive：直接落库的 inactive。
	ki := byName["k-inactive"]
	if ki["lifecycle"] != "inactive" || ki["active"] != false || ki["expired"] != false {
		t.Fatalf("k-inactive view = %v", ki)
	}

	// used：TouchKey 90 秒前 ⇒ 年龄与 never_used=false。
	ku := byName["k-used"]
	if ku["never_used"] != false || ku["lifecycle"] != "active" {
		t.Fatalf("k-used view = %v", ku)
	}
	if age, ok := numField(t, ku, "last_used_age_seconds"); !ok || age != 90 {
		t.Fatalf("k-used last_used_age_seconds = %v ok=%v want 90", age, ok)
	}

	// summary 与 keys 同口径：6 条 = active 3 + expired 1 + revoked 1 + inactive 1。
	summary, _ := body["summary"].(map[string]any)
	if summary["total"].(float64) != 6 || summary["active"].(float64) != 3 ||
		summary["expired"].(float64) != 1 || summary["revoked"].(float64) != 1 ||
		summary["inactive"].(float64) != 1 || summary["expiring_soon"].(float64) != 1 ||
		summary["never_used"].(float64) != 5 {
		t.Fatalf("summary = %v", summary)
	}

	// usage 明确不可用：不伪造调用量/令牌数字。
	usage, _ := body["usage"].(map[string]any)
	if usage["available"] != false || usage["source"] != "unavailable" || usage["calls"] != nil || usage["tokens"] != nil {
		t.Fatalf("usage = %v", usage)
	}
	if note, _ := usage["note"].(string); !strings.Contains(note, "last_used_at") {
		t.Fatalf("usage note must name last_used_at source: %q", note)
	}
	if body["as_of"] != "2027-01-02T12:00:00Z" {
		t.Fatalf("as_of = %v want 2027-01-02T12:00:00Z", body["as_of"])
	}

	// 数据面真实调用触发 TouchKey ⇒ last_used_at 推进到 now（年龄 0）。
	status, _ = rpcCall(t, srv, "/mcp", activeSecret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
	})
	if status != http.StatusOK {
		t.Fatalf("initialize with active key status=%d", status)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", "")
	if status != http.StatusOK {
		t.Fatalf("list keys after touch status=%d raw=%s", status, raw)
	}
	ka = keysByName(t, body)["k-active"]
	if ka["never_used"] != false {
		t.Fatalf("k-active still marked never_used after data-plane call: %v", ka)
	}
	if age, ok := numField(t, ka, "last_used_age_seconds"); !ok || age != 0 {
		t.Fatalf("k-active last_used_age_seconds = %v ok=%v want 0", age, ok)
	}
}

func TestKeyGovernanceTenantIsolationAndScope(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	var t1KeyID, t2KeyID string
	createKey := func(tenantID, name string) string {
		t.Helper()
		status, resp, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys",
			`{"tenant_id":"`+tenantID+`","name":"`+name+`","scopes":["mcp.read"]}`)
		if status != http.StatusCreated {
			t.Fatalf("create key %s/%s status=%d raw=%s", tenantID, name, status, raw)
		}
		secret, _ := resp["secret"].(string)
		key, _ := resp["key"].(map[string]any)
		id, _ := key["id"].(string)
		if tenantID == "t1" {
			t1KeyID = id
		} else if tenantID == "t2" {
			t2KeyID = id
		}
		return secret
	}
	t1Secret := createKey("t1", "t1-key")
	t2Secret := createKey("t2", "t2-key")
	if t1KeyID == "" || t2KeyID == "" {
		t.Fatalf("key ids missing: t1=%q t2=%q", t1KeyID, t2KeyID)
	}

	manageT1 := issueKey(t, g, KeySpec{TenantID: "t1", Scopes: []string{ScopeManage}})
	registerOnly := issueKey(t, g, KeySpec{TenantID: "t1", Scopes: []string{ScopeRegister}})

	// 只有 mcp.register 的 key 调 GET /keys ⇒ 403。
	status, _, _ := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", registerOnly, "")
	if status != http.StatusForbidden {
		t.Fatalf("register-only GET /keys status=%d want 403", status)
	}

	// t1 的 manage key：只看到 t1 的 key，看不到 t2，也不泄露明文。
	status, body, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", manageT1, "")
	if status != http.StatusOK {
		t.Fatalf("t1 manage GET /keys status=%d raw=%s", status, raw)
	}
	if strings.Contains(raw, t2KeyID) || strings.Contains(raw, "t2-key") || strings.Contains(raw, t2Secret) {
		t.Fatalf("t1 key list leaked t2 key: %s", raw)
	}
	if !strings.Contains(raw, t1KeyID) {
		t.Fatalf("t1 key list missing own key %s: %s", t1KeyID, raw)
	}
	if strings.Contains(raw, t1Secret) || strings.Contains(raw, manageT1) || strings.Contains(raw, "hash") {
		t.Fatalf("t1 key list leaked secret/hash: %s", raw)
	}
	// 隔离视图的 summary 只统计 t1 可见集合。
	summary, _ := body["summary"].(map[string]any)
	if summary["total"].(float64) < 1 {
		t.Fatalf("t1 summary = %v", summary)
	}
	if _, has := keysByName(t, body)["t2-key"]; has {
		t.Fatalf("t2 key visible in t1 list: %v", body)
	}
}

func TestKeyGovernanceViewEdges(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	// 恰好到期时刻：Key.Active 口径（now.After(ExpiresAt)==false ⇒ 仍 active）。
	atExpiry := now
	v := buildKeyGovernanceView(Key{ID: "k", Status: StatusActive, ExpiresAt: &atExpiry}, now)
	if !v.Active || v.Expired || v.Lifecycle != "active" || v.ExpiringSoon {
		t.Fatalf("at expiry view = %+v", v)
	}
	if v.ExpiresInSeconds == nil || *v.ExpiresInSeconds != 0 {
		t.Fatalf("at expiry expires_in_seconds = %v", v.ExpiresInSeconds)
	}
	// 7 天窗口边界：恰好 7 天 ⇒ expiring_soon；7 天 + 1 秒 ⇒ 否。
	in7 := now.Add(keyExpiringSoonWindow)
	v = buildKeyGovernanceView(Key{ID: "k", Status: StatusActive, ExpiresAt: &in7}, now)
	if !v.ExpiringSoon {
		t.Fatalf("exactly 7d must be expiring_soon: %+v", v)
	}
	in7plus := now.Add(keyExpiringSoonWindow + time.Second)
	v = buildKeyGovernanceView(Key{ID: "k", Status: StatusActive, ExpiresAt: &in7plus}, now)
	if v.ExpiringSoon {
		t.Fatalf("7d+1s must not be expiring_soon: %+v", v)
	}
	// 状态优先：revoked/inactive 即使已过期也按状态归类（expired 标志仍如实）。
	past := now.Add(-time.Hour)
	v = buildKeyGovernanceView(Key{ID: "k", Status: StatusRevoked, ExpiresAt: &past}, now)
	if v.Lifecycle != "revoked" || v.Active || !v.Expired || v.ExpiringSoon {
		t.Fatalf("revoked+expired view = %+v", v)
	}
	v = buildKeyGovernanceView(Key{ID: "k", Status: StatusInactive, ExpiresAt: &past}, now)
	if v.Lifecycle != "inactive" || v.Active || !v.Expired {
		t.Fatalf("inactive+expired view = %+v", v)
	}
	// 最近使用时间在未来（时钟偏差）：年龄按 0 夹取。
	future := now.Add(5 * time.Minute)
	v = buildKeyGovernanceView(Key{ID: "k", Status: StatusActive, LastUsedAt: &future}, now)
	if v.NeverUsed || v.LastUsedAgeSeconds == nil || *v.LastUsedAgeSeconds != 0 {
		t.Fatalf("future last_used view = %+v", v)
	}
	// summary 分区计数自洽。
	var s KeyGovernanceSummary
	s.accumulate(buildKeyGovernanceView(Key{ID: "a", Status: StatusActive}, now))
	s.accumulate(buildKeyGovernanceView(Key{ID: "b", Status: StatusActive, ExpiresAt: &in7}, now))
	s.accumulate(buildKeyGovernanceView(Key{ID: "c", Status: StatusActive, ExpiresAt: &past}, now))
	s.accumulate(buildKeyGovernanceView(Key{ID: "d", Status: StatusRevoked}, now))
	s.accumulate(buildKeyGovernanceView(Key{ID: "e", Status: StatusInactive}, now))
	if s.Total != 5 || s.Active+s.Expired+s.Revoked+s.Inactive != s.Total ||
		s.Active != 2 || s.Expired != 1 || s.Revoked != 1 || s.Inactive != 1 ||
		s.ExpiringSoon != 1 || s.NeverUsed != 5 {
		t.Fatalf("summary = %+v", s)
	}
	// usage 口径常量：无数据源，calls/tokens 恒 null。
	usage := newUnavailableKeyUsage()
	raw, _ := json.Marshal(usage)
	if !strings.Contains(string(raw), `"available":false`) || !strings.Contains(string(raw), `"calls":null`) || !strings.Contains(string(raw), `"tokens":null`) {
		t.Fatalf("usage json = %s", raw)
	}
}
