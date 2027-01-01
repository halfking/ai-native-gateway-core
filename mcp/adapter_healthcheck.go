package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/httpx"
	"github.com/kaixuan/llm-gateway-go/internal/safehttpclient"
)

const adapterHealthCheckTimeout = 3 * time.Second

// adapterHealthCheckResult is the JSON body for POST /adapters/{name}/health-check.
type adapterHealthCheckResult struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMs  int64  `json:"latency_ms"`
	Endpoint   string `json:"endpoint,omitempty"`
	Circuit    string `json:"circuit,omitempty"`
	Error      string `json:"error,omitempty"`
}

// handleAdapterHealthCheck probes one *already registered* adapter by name.
// The request MUST NOT carry a URL: the endpoint is loaded from the store.
// Outbound calls go through safehttpclient with an allowlist limited to that
// adapter host; cloud-metadata / link-local targets are refused even if
// somehow registered.
func (c *ControlPlane) handleAdapterHealthCheck(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "adapter name required"})
		return
	}
	tenant := c.tenantOf(r)
	adapter, err := c.gateway.store.GetAdapter(r.Context(), tenant, name)
	if err != nil || adapter == nil {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	if id := controlIdentity(r); id != nil && !serviceVisible(adapter, id) {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}

	result := adapterHealthCheckResult{
		Name:     adapter.Name,
		Endpoint: safeEndpoint(adapter.Endpoint),
		Circuit:  c.gateway.breaker.State(adapter.Name),
	}

	host, endpointURL, verr := validateAdapterProbeTarget(adapter.Endpoint)
	if verr != nil {
		result.Error = verr.Error()
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		_ = httpx.WriteJSON(w, http.StatusUnprocessableEntity, "application/json", result)
		return
	}
	// The per-host allowlist below makes SafeHTTPClient skip its blocked-IP
	// checks for this exact host, so a hostname that resolves to a metadata /
	// link-local IP (e.g. an internal alias or a trailing-dot FQDN) must be
	// refused here before the probe is attempted.
	if badIP := forbiddenResolvedProbeIP(r.Context(), host); badIP != "" {
		result.Error = fmt.Sprintf("adapter endpoint host resolves to forbidden probe IP %s", badIP)
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		_ = httpx.WriteJSON(w, http.StatusUnprocessableEntity, "application/json", result)
		return
	}

	start := time.Now()
	status, probeErr := probeAdapterEndpoint(r.Context(), endpointURL, host, adapter)
	result.LatencyMs = time.Since(start).Milliseconds()
	result.StatusCode = status
	if probeErr != nil {
		result.OK = false
		result.Error = probeErr.Error()
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		_ = httpx.WriteJSON(w, http.StatusOK, "application/json", result)
		return
	}
	result.OK = status >= 200 && status < 300
	if !result.OK {
		result.Error = fmt.Sprintf("upstream status %d", status)
	}
	c.recordAdapterHealthCheck(r, adapter.Name, result.OK, result.Error)
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", result)
}

func (c *ControlPlane) recordAdapterHealthCheck(r *http.Request, adapterName string, ok bool, reason string) {
	if c == nil || c.gateway == nil || c.gateway.audit == nil {
		return
	}
	outcome := "allowed"
	if !ok {
		outcome = "denied"
	}
	ev := AuditEvent{
		Kind:    AuditKindAdapterHealthCheck,
		Outcome: outcome,
		Adapter: adapterName,
		Reason:  reason,
	}
	c.gateway.audit.Record(auditEventForIdentity(controlIdentity(r), ev))
}

// validateAdapterProbeTarget parses the stored endpoint and refuses
// schemes/hosts that must never be probed (metadata, empty, non-http).
// On success it returns the hostname to allowlist and the normalized URL.
func validateAdapterProbeTarget(raw string) (host string, endpoint string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("adapter endpoint is empty")
	}
	u, perr := url.Parse(raw)
	if perr != nil {
		return "", "", fmt.Errorf("adapter endpoint is not a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", fmt.Errorf("adapter endpoint scheme must be http or https")
	}
	rawHost := u.Hostname()
	host = strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if host == "" {
		return "", "", fmt.Errorf("adapter endpoint host is empty")
	}
	if isForbiddenProbeHost(host) {
		return "", "", fmt.Errorf("adapter endpoint host is forbidden for probing")
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	// Normalize the Host back to its canonical form (lowercase, no trailing
	// dot) so the probe allowlist and SafeHTTPClient see the same host string.
	if host != rawHost {
		if port := u.Port(); port != "" {
			u.Host = net.JoinHostPort(host, port)
		} else if strings.Contains(host, ":") {
			u.Host = "[" + host + "]"
		} else {
			u.Host = host
		}
	}
	return host, u.String(), nil
}

// isForbiddenProbeHost blocks cloud-metadata and link-local targets.
// Registered private/loopback MCP adapters are allowed (caller allowlists
// that specific host); metadata must never be probed.
func isForbiddenProbeHost(host string) bool {
	// Trim trailing dots: FQDNs such as "metadata.google.internal." resolve
	// to the same metadata endpoint as the unqualified name.
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	// Strip an IPv6 zone suffix ("fe80::1%eth0"); net.ParseIP rejects zoned
	// literals, which would otherwise skip the link-local check below.
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i]
	}
	switch h {
	case "metadata.google.internal", "metadata", "instance-data", "instance-data.ec2.internal":
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return true
		}
		// Aliyun metadata lives in CGNAT 100.100.100.200.
		if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] == 100 && v4[2] == 100 {
			return true
		}
	}
	return false
}

// probeLookupIP resolves adapter hostnames before probing. Overridable in
// tests so resolution failures / metadata answers stay deterministic.
var probeLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// forbiddenResolvedProbeIP returns a non-empty IP string when host (a
// hostname, not a literal IP) resolves to a forbidden probe target. Lookup
// errors return "" so the real probe connection reports the DNS failure.
func forbiddenResolvedProbeIP(ctx context.Context, host string) string {
	if net.ParseIP(host) != nil {
		return ""
	}
	lookupCtx, cancel := context.WithTimeout(ctx, adapterHealthCheckTimeout)
	defer cancel()
	ips, err := probeLookupIP(lookupCtx, host)
	if err != nil {
		return ""
	}
	for _, ipAddr := range ips {
		if isForbiddenProbeHost(ipAddr.IP.String()) {
			return ipAddr.IP.String()
		}
	}
	return ""
}

func probeAdapterEndpoint(ctx context.Context, endpoint, allowHost string, adapter *Adapter) (status int, err error) {
	if adapter == nil {
		return 0, fmt.Errorf("adapter is nil")
	}
	client := safehttpclient.NewWithAllowlist(adapterHealthCheckTimeout, []string{allowHost})

	// Minimal MCP JSON-RPC ping; servers that only speak initialize may
	// still return 2xx/JSON. We treat any completed HTTP exchange under
	// the SSRF client as the probe result.
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "health-check",
		"method":  "ping",
	})
	reqCtx, cancel := context.WithTimeout(ctx, adapterHealthCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "llm-gateway-mcp-healthcheck/1.0")
	switch adapter.AuthMode {
	case "bearer":
		if adapter.AuthSecret != "" {
			req.Header.Set("Authorization", "Bearer "+adapter.AuthSecret)
		}
	case "apikey":
		if adapter.AuthSecret != "" {
			req.Header.Set("X-Api-Key", adapter.AuthSecret)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}
