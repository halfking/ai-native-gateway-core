package mcp

import (
	"context"
	"encoding/json"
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
