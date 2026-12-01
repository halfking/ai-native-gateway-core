package localservice

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestScannerFindsServiceOnExplicitEndpoint —— 显式端点被认出来时，
// 报告里必须有它，且 BaseURL 是 OpenAI 兼容面（供应商要用的那个）。
func TestScannerFindsServiceOnExplicitEndpoint(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/tags":  map[string]any{"models": []any{map[string]any{"name": "qwen3.5-4b"}}},
		"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "qwen3.5-4b"}}},
	})
	root := serverRoot(t, srv)
	host, portStr, _ := strings.Cut(strings.TrimPrefix(root, "http://"), ":")

	scanner := NewScanner(Options{
		HTTPClient: srv.Client(),
		Endpoints:  []Endpoint{{Host: host, Port: atoiOrFail(t, portStr)}},
	})
	report := scanner.Scan(context.Background())

	if len(report.Services) != 1 {
		t.Fatalf("认出 %d 个服务，want 1（attempts=%+v）", len(report.Services), report.Attempts)
	}
	svc := report.Services[0]
	if svc.Kind != KindOllama {
		t.Errorf("Kind = %q，want %q", svc.Kind, KindOllama)
	}
	if !strings.HasSuffix(svc.BaseURL, "/v1") {
		t.Errorf("BaseURL = %q，want 以 /v1 结尾（供应商用的是 OpenAI 兼容面）", svc.BaseURL)
	}
	if len(report.Attempts) == 0 || !report.Attempts[0].Recognized {
		t.Errorf("attempts 报告缺认出的端点：%+v", report.Attempts)
	}
}

// TestScannerDeduplicatesSameKind —— 同一个 kind 在多个端点上出现时只保留一个
// （供应商 code 唯一 ⇒ 同一 kind 只能有一个供应商）。
func TestScannerDeduplicatesSameKind(t *testing.T) {
	mk := func() *httptest.Server {
		return fakeRuntimeServer(t, map[string]any{
			"/api/tags":  map[string]any{"models": []any{map[string]any{"name": "m"}}},
			"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "m"}}},
		})
	}
	srvA, srvB := mk(), mk()
	rootA, rootB := serverRoot(t, srvA), serverRoot(t, srvB)
	hostA, portA, _ := strings.Cut(strings.TrimPrefix(rootA, "http://"), ":")
	hostB, portB, _ := strings.Cut(strings.TrimPrefix(rootB, "http://"), ":")

	scanner := NewScanner(Options{
		HTTPClient: srvA.Client(),
		Endpoints: []Endpoint{
			{Host: hostA, Port: atoiOrFail(t, portA)},
			{Host: hostB, Port: atoiOrFail(t, portB)},
		},
	})
	report := scanner.Scan(context.Background())

	if len(report.Services) != 1 {
		t.Fatalf("同 kind 认出 %d 个服务，want 1（必须归并）", len(report.Services))
	}
	if len(report.Attempts) != 2 {
		t.Errorf("attempts = %d，want 2（两个端点都要有结论）", len(report.Attempts))
	}
}

// TestHostPriorityPrefersDockerHost —— 容器里 host.docker.internal 指的是**宿主机**，
// 而 127.0.0.1 指的是容器自己 ⇒ 宿主机优先。
func TestHostPriorityPrefersDockerHost(t *testing.T) {
	if got, want := hostPriority("host.docker.internal"), 0; got != want {
		t.Errorf("host.docker.internal 优先级 = %d，want %d", got, want)
	}
	if hostPriority("127.0.0.1") <= hostPriority("host.docker.internal") {
		t.Errorf("127.0.0.1 的优先级不该高于 host.docker.internal")
	}
	if hostPriority("127.0.0.1") > hostPriority("192.168.1.10") {
		t.Errorf("回环地址的优先级不该低于普通私网地址")
	}
}

// TestScannerReportsUnrecognizedEndpoint —— 端口上跑的是别的东西 ⇒ 报告里要有
// 「探过但没认出来」的结论（否则运维看不到「扫过了」）。
func TestScannerReportsUnrecognizedEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	root := serverRoot(t, srv)
	host, portStr, _ := strings.Cut(strings.TrimPrefix(root, "http://"), ":")

	scanner := NewScanner(Options{
		HTTPClient: srv.Client(),
		Endpoints:  []Endpoint{{Host: host, Port: atoiOrFail(t, portStr)}},
	})
	report := scanner.Scan(context.Background())

	if len(report.Services) != 0 {
		t.Fatalf("不该认出服务，却认出 %d 个", len(report.Services))
	}
	if len(report.Attempts) != 1 || report.Attempts[0].Recognized {
		t.Fatalf("attempts 报告不对：%+v", report.Attempts)
	}
	if report.Attempts[0].Reason == "" {
		t.Error("没认出来的端点必须带原因")
	}
}

func atoiOrFail(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("端口 %q 不是数字", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}
