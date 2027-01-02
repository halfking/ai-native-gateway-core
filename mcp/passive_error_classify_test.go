package mcp

// passive_error_classify_test.go — 「错误归类贯通被动面」的门（2027-W01 R3）。
//
// 守住的契约：
//   - 被动上游错误与主动探测共用同一套 error_kind 枚举（classifyUpstreamCallError）；
//   - tools/call 失败 ⇒ 审计 Detail 带 error_kind/status_code，/health 的
//     last_passive_call 带同一归类；成功 ⇒ last_passive_call 翻回 ok=true；
//   - /health 的 healthy 判定不被单次被动失败改变（仍以启用+熔断为准）；
//   - 转发面失败（resources/list）审计 Detail 同样带 error_kind；
//   - tools/list 失败日志带 error_kind；
//   - 被动状态按 adapter.TenantID 隔离（共享适配器为空键），删除适配器时清理。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClassifyUpstreamCallErrorEnum(t *testing.T) {
	var jsonDst map[string]any
	synErr := json.Unmarshal([]byte(`{"a":}`), &jsonDst)

	cases := []struct {
		name       string
		err        error
		wantKind   string
		wantStatus int
	}{
		{"nil", nil, "", 0},
		{"401 auth", &UpstreamHTTPError{Status: 401, Fatal: true}, "auth", 401},
		{"403 auth", &UpstreamHTTPError{Status: 403, Fatal: true}, "auth", 403},
		{"404 not_found", &UpstreamHTTPError{Status: 404, Fatal: true}, "not_found", 404},
		{"429 rate_limit", &UpstreamHTTPError{Status: 429}, "rate_limit", 429},
		{"503 server", &UpstreamHTTPError{Status: 503}, "server", 503},
		{"400 http_status", &UpstreamHTTPError{Status: 400, Fatal: true}, "http_status", 400},
		{"2xx empty body protocol", &UpstreamHTTPError{Status: 200, Body: "empty upstream response", Fatal: true}, "protocol", 200},
		{"rpc error protocol", &RPCError{Code: -32601, Message: "method not found"}, "protocol", 0},
		{"wrapped canceled", fmt.Errorf("mcp: upstream call failed: %w", context.Canceled), "canceled", 0},
		{"deadline timeout", context.DeadlineExceeded, "timeout", 0},
		{"wrapped deadline timeout", fmt.Errorf("mcp: upstream call failed: %w", context.DeadlineExceeded), "timeout", 0},
		{"json syntax protocol", synErr, "protocol", 0},
		{"upstream protocol error", &upstreamProtocolError{err: errors.New("decode upstream response")}, "protocol", 0},
		{"config", &upstreamConfigError{err: errors.New("issue service jwt for adapter")}, "config", 0},
		{"network", errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), "network", 0},
	}
	for _, tc := range cases {
		gotKind, gotStatus := classifyUpstreamCallError(tc.err)
		if gotKind != tc.wantKind || gotStatus != tc.wantStatus {
			t.Fatalf("%s: classify = (%q,%d) want (%q,%d)", tc.name, gotKind, gotStatus, tc.wantKind, tc.wantStatus)
		}
	}
}

func findAuditEvent(t *testing.T, g *Gateway, reason string) AuditEvent {
	t.Helper()
	for _, ev := range g.Audit().Recent(100) {
		if ev.Reason == reason {
			return ev
		}
	}
	t.Fatalf("audit event reason=%q not found", reason)
	return AuditEvent{}
}

// tools/call 401：审计 Detail 与 /health.last_passive_call 都带 auth 归类；
// healthy 判定不变（单次失败不打开熔断）；随后成功调用 ⇒ last_passive_call 翻回 ok。
func TestToolsCallPassiveErrorKindInAuditAndHealth(t *testing.T) {
	var fail bool = true
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad token"}`))
			return
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      body["id"],
			"result":  map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}},
		})
	}))
	defer up.Close()

	g, srv := newTestGateway(t, nil)
	ctx := context.Background()
	adapter := Adapter{
		Name: "passive-demo", Endpoint: up.URL, Enabled: true, Capability: "memory",
		Sensitivity: SensitivityRead, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := g.store.PutAdapter(ctx, adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "passive-demo__foo", "arguments": map[string]any{}},
	})
	if status != http.StatusBadGateway {
		t.Fatalf("tools/call status = %d want 502", status)
	}

	ev := findAuditEvent(t, g, "upstream_error")
	if ev.Detail["error_kind"] != "auth" || ev.Detail["status_code"] != http.StatusUnauthorized {
		t.Fatalf("audit detail = %v want error_kind=auth status_code=401", ev.Detail)
	}

	_, body, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	health := findHealthAdapter(t, body, "passive-demo")
	if health["healthy"] != true || health["health_source"] != "passive" {
		t.Fatalf("passive health changed by single failure: healthy=%v source=%v raw=%s",
			health["healthy"], health["health_source"], raw)
	}
	lp, ok := health["last_passive_call"].(map[string]any)
	if !ok {
		t.Fatalf("last_passive_call missing: %s", raw)
	}
	if lp["ok"] != false || lp["error_kind"] != "auth" || lp["status_code"] != float64(401) || lp["checked_at"] == "" {
		t.Fatalf("last_passive_call = %v", lp)
	}
	// 共享适配器的被动状态全租户共用 ⇒ /health 不输出 error 文本（审计里仍保留）。
	if _, hasErr := lp["error"]; hasErr {
		t.Fatalf("last_passive_call must not expose error text on /health: %v", lp)
	}

	// 上游恢复 ⇒ 成功调用后 last_passive_call 翻回 ok=true，error_kind 清空。
	fail = false
	status, _ = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "passive-demo__foo", "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Fatalf("recovered tools/call status = %d want 200", status)
	}
	_, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	health = findHealthAdapter(t, body, "passive-demo")
	lp, _ = health["last_passive_call"].(map[string]any)
	if lp == nil || lp["ok"] != true || lp["error_kind"] != "" {
		t.Fatalf("recovered last_passive_call = %v raw=%s", lp, raw)
	}
}

// 超时归类：adapter.TimeoutMS 截断上游 ⇒ error_kind=timeout。
func TestToolsCallPassiveTimeoutKind(t *testing.T) {
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		up.Close()
	}()

	g, srv := newTestGateway(t, nil)
	ctx := context.Background()
	adapter := Adapter{
		Name: "slow-demo", Endpoint: up.URL, Enabled: true, Capability: "memory",
		Sensitivity: SensitivityRead, TimeoutMS: 50,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := g.store.PutAdapter(ctx, adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "slow-demo__foo", "arguments": map[string]any{}},
	})
	if status != http.StatusBadGateway {
		t.Fatalf("tools/call status = %d want 502", status)
	}
	ev := findAuditEvent(t, g, "upstream_error")
	if ev.Detail["error_kind"] != "timeout" {
		t.Fatalf("audit detail = %v want error_kind=timeout", ev.Detail)
	}
	_, body, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	health := findHealthAdapter(t, body, "slow-demo")
	lp, _ := health["last_passive_call"].(map[string]any)
	if lp == nil || lp["ok"] != false || lp["error_kind"] != "timeout" {
		t.Fatalf("last_passive_call = %v raw=%s", lp, raw)
	}
}

// 转发面失败（resources/list）：审计 forward_failed 的 Detail 带 error_kind。
func TestForwardFailureCarriesErrorKind(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"down"}`))
	}))
	defer up.Close()

	g, srv := newTestGateway(t, nil)
	ctx := context.Background()
	adapter := Adapter{
		Name: "fwd-demo", Endpoint: up.URL, Enabled: true, Capability: "memory",
		Sensitivity: SensitivityRead, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := g.store.PutAdapter(ctx, adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "resources/list",
	})
	if status == http.StatusOK {
		t.Fatalf("resources/list with failing upstream must not be 200")
	}
	ev := findAuditEvent(t, g, "forward_failed")
	if ev.Detail["error_kind"] != "server" || ev.Detail["status_code"] != http.StatusServiceUnavailable {
		t.Fatalf("forward audit detail = %v want error_kind=server status_code=503", ev.Detail)
	}
}

// tools/list 失败：日志带 error_kind（按适配器归类，不对客户端泄漏）。
func TestToolsListFailureLogsErrorKind(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer up.Close()

	var logBuf bytes.Buffer
	g, srv := newTestGateway(t, nil, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(&logBuf, nil))
	})
	ctx := context.Background()
	adapter := Adapter{
		Name: "list-demo", Endpoint: up.URL, Enabled: true, Capability: "memory",
		Sensitivity: SensitivityRead, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := g.store.PutAdapter(ctx, adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead}})
	status, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status = %d want 200 (adapter failure degrades to empty list)", status)
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "error_kind=auth") || !strings.Contains(logs, "status_code=401") {
		t.Fatalf("tools/list failure log missing classification: %s", logs)
	}
}

// 被动状态按 adapter.TenantID 隔离；删除适配器时清理。
func TestPassiveStateKeyingAndDeleteCleanup(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	now := time.Now()
	g.recordPassiveState("t1", "same", PassiveProbeState{OK: false, ErrorKind: "auth", CheckedAt: now})
	if _, ok := g.passiveState("t1", "same"); !ok {
		t.Fatal("tenant t1 state missing")
	}
	if _, ok := g.passiveState("t2", "same"); ok {
		t.Fatal("tenant isolation broken: t2 sees t1 state")
	}
	if _, ok := g.passiveState("", "same"); ok {
		t.Fatal("shared key must not alias tenant-owned state")
	}

	// 通过管理面删除适配器 ⇒ 被动状态清理（管理令牌的默认租户为 default）。
	ctx := context.Background()
	adapter := Adapter{
		Name: "del-demo", Endpoint: "http://127.0.0.1:1/mcp", Enabled: true, Capability: "memory",
		Sensitivity: SensitivityRead, TenantID: "default", CreatedAt: now, UpdatedAt: now,
	}
	if err := g.store.PutAdapter(ctx, adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	g.recordPassiveState("default", "del-demo", PassiveProbeState{OK: false, ErrorKind: "network", CheckedAt: now})
	status, _, raw := adminReq(t, srv.URL, http.MethodDelete, "/mcp/control/adapters/del-demo", "")
	if status != http.StatusNoContent {
		t.Fatalf("delete adapter status=%d raw=%s", status, raw)
	}
	if _, ok := g.passiveState("default", "del-demo"); ok {
		t.Fatal("passive state must be cleared when adapter is deleted")
	}
}

// canceled（调用方取消）不是上游故障证据：审计照记，但 /health 被动状态不更新
// （与主动探测 F-03 同口径）。
func TestCanceledToolsCallNotRecordedAsPassiveFailure(t *testing.T) {
	received := make(chan struct{})
	var once sync.Once
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 先读完请求体：Go 的 HTTP 服务器在请求体被读完后才启用后台读，
		// 客户端断开（网关取消出站请求）才会取消 r.Context()。
		_, _ = io.Copy(io.Discard, r.Body)
		once.Do(func() { close(received) })
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer up.Close()

	g, srv := newTestGateway(t, nil)
	ctx := context.Background()
	adapter := Adapter{
		Name: "cancel-demo", Endpoint: up.URL, Enabled: true, Capability: "memory",
		Sensitivity: SensitivityRead, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := g.store.PutAdapter(ctx, adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	reqCtx, cancel := context.WithCancel(context.Background())
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "cancel-demo__foo", "arguments": map[string]any{}},
	})
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.URL+"/mcp", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	go func() {
		resp, _ := http.DefaultClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
	}()
	<-received
	cancel()

	// 等审计落一条 upstream_error（error_kind=canceled），随后确认被动状态为空。
	var ev *AuditEvent
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if e := findAuditEventMaybe(g, "upstream_error"); e != nil {
			ev = e
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ev == nil {
		t.Fatal("canceled tools/call did not record an audit event")
	}
	if ev.Detail["error_kind"] != "canceled" {
		t.Fatalf("audit detail = %v want error_kind=canceled", ev.Detail)
	}
	if _, ok := g.passiveState("", "cancel-demo"); ok {
		t.Fatal("canceled call must not be recorded as a passive failure")
	}
}

func findAuditEventMaybe(g *Gateway, reason string) *AuditEvent {
	for _, ev := range g.Audit().Recent(100) {
		if ev.Reason == reason {
			e := ev
			return &e
		}
	}
	return nil
}
