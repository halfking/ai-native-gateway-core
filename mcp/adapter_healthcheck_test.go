package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateAdapterProbeTargetRejectsMetadata(t *testing.T) {
	cases := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://metadata.google.internal/",
		"http://100.100.100.200/latest/meta-data/",
		"ftp://example.com/x",
		"",
	}
	for _, raw := range cases {
		if _, _, err := validateAdapterProbeTarget(raw); err == nil {
			t.Fatalf("expected error for %q", raw)
		}
	}
}

func TestValidateAdapterProbeTargetAcceptsHTTP(t *testing.T) {
	host, ep, err := validateAdapterProbeTarget("https://mcp.example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	if host != "mcp.example.com" {
		t.Fatalf("host=%q", host)
	}
	if !strings.HasPrefix(ep, "https://mcp.example.com/") {
		t.Fatalf("endpoint=%q", ep)
	}
}

func TestIsForbiddenProbeHost(t *testing.T) {
	if !isForbiddenProbeHost("169.254.169.254") {
		t.Fatal("link-local must be forbidden")
	}
	if !isForbiddenProbeHost("metadata.google.internal") {
		t.Fatal("gcp metadata host must be forbidden")
	}
	if isForbiddenProbeHost("127.0.0.1") {
		t.Fatal("loopback MCP adapters should be allowlistable")
	}
	if isForbiddenProbeHost("mcp.example.com") {
		t.Fatal("public host must not be forbidden")
	}
}

func TestIsForbiddenProbeHostNormalizesMetadataAliases(t *testing.T) {
	for _, host := range []string{
		"metadata.google.internal.",
		"METADATA.GOOGLE.INTERNAL",
		"instance-data.ec2.internal",
		"instance-data.ec2.internal.",
		"100.100.100.200",
		"::ffff:169.254.169.254",
		"fe80::1%eth0",
	} {
		if !isForbiddenProbeHost(host) {
			t.Fatalf("%q must be forbidden", host)
		}
	}
	if isForbiddenProbeHost("169.254.1.1.example.com") {
		t.Fatal("public hostname that only embeds a link-local string must not be forbidden")
	}
}

func TestValidateAdapterProbeTargetRejectsTrailingDotMetadata(t *testing.T) {
	for _, raw := range []string{
		"http://metadata.google.internal./latest/meta-data/",
		"http://instance-data.ec2.internal/latest/meta-data/",
	} {
		if _, _, err := validateAdapterProbeTarget(raw); err == nil {
			t.Fatalf("expected error for %q", raw)
		}
	}
}

func TestHandleAdapterHealthCheckRejectsHostnameResolvingToMetadata(t *testing.T) {
	orig := probeLookupIP
	t.Cleanup(func() { probeLookupIP = orig })
	probeLookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host == "evil.example.com" {
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		}
		return nil, fmt.Errorf("unexpected lookup %s", host)
	}

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"evil-dns\",\"endpoint\":\"http://evil.example.com/mcp\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/evil-dns/health-check", "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	errStr, _ := body["error"].(string)
	if !strings.Contains(errStr, "forbidden") || !strings.Contains(errStr, "169.254.169.254") {
		t.Fatalf("error=%q raw=%s", errStr, raw)
	}
}

func TestHandleAdapterHealthCheckHappyPath(t *testing.T) {
	var sawMethod string
	var sawBody []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawMethod = r.Method
		sawBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":\"health-check\",\"result\":{}}"))
	}))
	defer up.Close()

	g, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"demo\",\"endpoint\":\""+up.URL+"\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}

	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/demo/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); !ok {
		t.Fatalf("ok=false body=%s", raw)
	}
	if sawMethod != http.MethodPost {
		t.Fatalf("method=%q", sawMethod)
	}
	if !strings.Contains(string(sawBody), "ping") {
		t.Fatalf("body=%s", sawBody)
	}
	_ = g
}

func TestHandleAdapterHealthCheckRejectsMetadataEndpoint(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"evil\",\"endpoint\":\"http://169.254.169.254/latest/meta-data/\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/evil/health-check", "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d raw=%s", status, raw)
	}
	errStr, _ := body["error"].(string)
	if !strings.Contains(errStr, "forbidden") {
		t.Fatalf("error=%q raw=%s", errStr, raw)
	}
}

func TestHandleAdapterHealthCheckIgnoresClientURL(t *testing.T) {
	var hit int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}"))
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"demo\",\"endpoint\":\""+up.URL+"\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create status=%d raw=%s", status, raw)
	}
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/demo/health-check",
		"{\"url\":\"http://169.254.169.254/\"}")
	if status != http.StatusOK {
		t.Fatalf("status=%d raw=%s", status, raw)
	}
	if hit != 1 {
		t.Fatalf("upstream hits=%d want 1", hit)
	}
}

func TestHandleAdapterHealthCheckNotFound(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/missing/health-check", "")
	if status != http.StatusNotFound {
		t.Fatalf("status=%d raw=%s", status, raw)
	}
}

// Ensure json import used when decoding is needed in future helpers.
var _ = json.Marshal

// TestIsForbiddenProbeIP pins P3-1: resolved IPs are checked against the
// metadata/link-local/multicast/unspecified ranges while private adapters stay
// allowlistable.
func TestIsForbiddenProbeIP(t *testing.T) {
	cases := map[string]bool{
		"169.254.169.254": true,
		"100.100.100.200": true,
		"fe80::1":         true,
		"224.0.0.1":       true,
		"0.0.0.0":         true,
		"127.0.0.1":       false,
		"10.0.0.5":        false,
		"192.168.1.10":    false,
	}
	for raw, want := range cases {
		if got := isForbiddenProbeIP(net.ParseIP(raw)); got != want {
			t.Fatalf("isForbiddenProbeIP(%s)=%v want %v", raw, got, want)
		}
	}
	if isForbiddenProbeIP(nil) {
		t.Fatal("nil IP must not be reported forbidden")
	}
}

func TestResolveProbeHostIPsChecksEveryResolvedIP(t *testing.T) {
	orig := probeLookupIP
	t.Cleanup(func() { probeLookupIP = orig })
	probeLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		// Mixed answer: one private IP plus the AWS metadata address.
		return []net.IPAddr{
			{IP: net.ParseIP("10.0.0.7")},
			{IP: net.ParseIP("169.254.169.254")},
		}, nil
	}
	if _, err := resolveProbeHostIPs(context.Background(), "adapter.example"); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected forbidden resolution error, got %v", err)
	}
}

func TestResolveProbeHostIPsLiteralCases(t *testing.T) {
	for _, ok := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.10"} {
		ips, err := resolveProbeHostIPs(context.Background(), ok)
		if err != nil || len(ips) != 1 {
			t.Fatalf("resolveProbeHostIPs(%s)=%v,%v want one ip", ok, ips, err)
		}
	}
	for _, bad := range []string{"169.254.169.254", "100.100.100.200", "::1"} {
		if bad == "::1" {
			// ::1 is loopback, not forbidden by the probe blacklist.
			if _, err := resolveProbeHostIPs(context.Background(), bad); err != nil {
				t.Fatalf("loopback %s must stay allowlistable: %v", bad, err)
			}
			continue
		}
		if _, err := resolveProbeHostIPs(context.Background(), bad); err == nil {
			t.Fatalf("literal %s must be rejected", bad)
		}
	}
}

func TestHandleAdapterHealthCheckRejectsHostResolvingToMetadata(t *testing.T) {
	orig := probeLookupIP
	t.Cleanup(func() { probeLookupIP = orig })
	probeLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if host == "evil-resolve.example" {
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		}
		return orig(ctx, host)
	}

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"evil2\",\"endpoint\":\"http://evil-resolve.example/latest/meta-data/\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/evil2/health-check", "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d raw=%s", status, raw)
	}
	errStr, _ := body["error"].(string)
	if !strings.Contains(errStr, "forbidden") {
		t.Fatalf("error=%q raw=%s", errStr, raw)
	}
}

// TestHandleAdapterHealthCheckLookupFailureKeeps200 pins the pre-existing API
// contract: a DNS lookup failure is a probe failure (200 + ok=false with the
// error detail), not a 422 validation refusal.
func TestHandleAdapterHealthCheckLookupFailureKeeps200(t *testing.T) {
	orig := probeLookupIP
	t.Cleanup(func() { probeLookupIP = orig })
	probeLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return nil, errors.New("nxdomain sentinel")
	}
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"nx\",\"endpoint\":\"http://nx.example/mcp\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/nx/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("status=%d want 200 raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); ok {
		t.Fatalf("ok must be false: %s", raw)
	}
	errStr, _ := body["error"].(string)
	if !strings.Contains(errStr, "lookup failed") {
		t.Fatalf("error=%q raw=%s", errStr, raw)
	}
}

// TestHandleAdapterHealthCheckFallsBackAcrossResolvedIPs pins the P2 fix from
// the second-opinion review: when the first resolved IP is unreachable the
// probe must still reach a later resolved IP on the same host.
func TestHandleAdapterHealthCheckFallsBackAcrossResolvedIPs(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"health-check","result":{}}`))
	}))
	defer up.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(up.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	orig := probeLookupIP
	t.Cleanup(func() { probeLookupIP = orig })
	probeLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if host == "multi.example" {
			return []net.IPAddr{{IP: net.ParseIP("::1")}, {IP: net.ParseIP("127.0.0.1")}}, nil
		}
		return orig(ctx, host)
	}
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"multi\",\"endpoint\":\"http://multi.example:"+port+"/mcp\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/multi/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); !ok {
		t.Fatalf("ok=false raw=%s", raw)
	}
}

func TestControlPlaneHealthConsumesLastProbeAndErrorKind(t *testing.T) {
	statusCode := http.StatusUnauthorized
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusCode)
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"probe-demo\",\"endpoint\":\""+up.URL+"\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}

	// 探测前：被动口径，启用且未熔断 ⇒ healthy=true，health_source=passive。
	_, body, _ := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	adapter := findHealthAdapter(t, body, "probe-demo")
	if adapter["healthy"] != true || adapter["health_source"] != "passive" {
		t.Fatalf("pre-probe health=%v source=%v", adapter["healthy"], adapter["health_source"])
	}

	// 401 ⇒ auth 归类、探测快照落库，/health 变为不健康且来源为 probe。
	_, probeBody, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/probe-demo/health-check", "")
	if probeBody["ok"] != false || probeBody["error_kind"] != "auth" {
		t.Fatalf("probe body=%s", raw)
	}
	_, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	adapter = findHealthAdapter(t, body, "probe-demo")
	if adapter["healthy"] != false || adapter["health_source"] != "probe" {
		t.Fatalf("post-probe health=%v source=%v raw=%s", adapter["healthy"], adapter["health_source"], raw)
	}
	last, _ := adapter["last_probe"].(map[string]any)
	if last["error_kind"] != "auth" || last["status_code"] != float64(401) || last["checked_at"] == "" {
		t.Fatalf("last_probe=%v", last)
	}

	// 恢复 200 ⇒ 探测结果刷新后 healthy 回到 true。
	statusCode = http.StatusOK
	_, probeBody, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/probe-demo/health-check", "")
	if probeBody["ok"] != true || probeBody["error_kind"] != nil {
		t.Fatalf("recover probe body=%v", probeBody)
	}
	_, body, _ = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	adapter = findHealthAdapter(t, body, "probe-demo")
	if adapter["healthy"] != true || adapter["health_source"] != "probe" {
		t.Fatalf("recovered health=%v source=%v", adapter["healthy"], adapter["health_source"])
	}

	for status, want := range map[int]string{429: "rate_limit", 404: "not_found", 503: "server", 418: "http_status"} {
		if got := classifyAdapterProbeStatus(status); got != want {
			t.Fatalf("classify(%d)=%q want %q", status, got, want)
		}
	}
}

func findHealthAdapter(t *testing.T, body map[string]any, name string) map[string]any {
	t.Helper()
	list, _ := body["adapters"].([]any)
	for _, it := range list {
		m, _ := it.(map[string]any)
		if m["name"] == name {
			return m
		}
	}
	t.Fatalf("adapter %q not found in health body=%v", name, body)
	return nil
}
