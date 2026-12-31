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

	"github.com/kaixuan/llm-gateway-go/internal/safehttpclient"
	"github.com/kaixuan/llm-gateway-go/internal/httpx"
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
		Kind:    "adapter.health_check",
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
	host = strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "", "", fmt.Errorf("adapter endpoint host is empty")
	}
	if isForbiddenProbeHost(host) {
		return "", "", fmt.Errorf("adapter endpoint host is forbidden for probing")
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return host, u.String(), nil
}

// isForbiddenProbeHost blocks cloud-metadata and link-local targets.
// Registered private/loopback MCP adapters are allowed (caller allowlists
// that specific host); metadata must never be probed.
func isForbiddenProbeHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "metadata.google.internal", "metadata", "instance-data":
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
