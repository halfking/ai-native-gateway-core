package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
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
	// ErrorKind 是错误归类枚举（2027-01-02 审计 P0-3，与模型侧
	// provider_diagnose 的错误分类对齐；2027-W01 R3 起被动面共用同一套取值，
	// 见 error_kind.go）：config / timeout / network / auth / not_found /
	// rate_limit / server / http_status / protocol / canceled。成功时为空。
	ErrorKind string `json:"error_kind,omitempty"`
}

// classifyAdapterProbeStatus 把上游 HTTP 状态码归类为错误类别。
func classifyAdapterProbeStatus(status int) string {
	switch {
	case status >= 200 && status < 300:
		return ""
	case status == 401 || status == 403:
		return "auth"
	case status == 404:
		return "not_found"
	case status == 429:
		return "rate_limit"
	case status >= 500:
		return "server"
	default:
		return "http_status"
	}
}

// classifyAdapterProbeError 把探测阶段的网络/上下文错误归类。
//
// ★ 2027-01-02 审计 F-03：调用方取消（context.Canceled）与上游故障是两件事
// —— 客户端断开不是"上游不可达"的证据。取消单列 canceled，避免把一次
// 人工/客户端侧中断记成 network 故障并写进健康快照。
func classifyAdapterProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	return "network"
}

// handleAdapterHealthCheck probes one *already registered* adapter by name.
// The request MUST NOT carry a URL: the endpoint is loaded from the store.
// Outbound calls go through safehttpclient with an allowlist limited to that
// adapter host, pinned to the host's resolved IPs after every resolved IP has
// been checked against the forbidden-probe ranges (cloud metadata / link-local
// / CGNAT-metadata); literal forbidden hosts are rejected before any DNS
// lookup, and resolved forbidden IPs are rejected before any request.
const (
	maxAdapterBatchHealthCheck         = 20
	adapterBatchHealthCheckConcurrency = 4
)

type adapterBatchHealthCheckRequest struct {
	Names []string `json:"names"`
}

type adapterBatchHealthCheckResponse struct {
	Total     int                        `json:"total"`
	Succeeded int                        `json:"succeeded"`
	Failed    int                        `json:"failed"`
	Results   []adapterHealthCheckResult `json:"results"`
}

func (c *ControlPlane) handleAdapterHealthCheck(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{"error": "adapter name required"})
		return
	}
	tenant := c.tenantOf(r)
	httpStatus, result, notFound := c.probeAdapterByName(r.Context(), r, tenant, name)
	if notFound {
		_ = httpx.WriteJSON(w, http.StatusNotFound, "application/json", map[string]any{"error": "adapter not found"})
		return
	}
	_ = httpx.WriteJSON(w, httpStatus, "application/json", result)
}

// handleAdapterHealthCheckBatch probes a bounded list of *already registered*
// adapters by name with bounded concurrency, reusing single-adapter SSRF
// validation, DNS IP pinning, audit logging, and probe-state snapshots.
func (c *ControlPlane) handleAdapterHealthCheckBatch(w http.ResponseWriter, r *http.Request) {
	var req adapterBatchHealthCheckRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "invalid request body: only adapter names are allowed",
		})
		return
	}
	if len(req.Names) == 0 {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "names must be a non-empty list",
		})
		return
	}
	seen := make(map[string]struct{}, len(req.Names))
	unique := make([]string, 0, len(req.Names))
	for _, raw := range req.Names {
		name := strings.TrimSpace(raw)
		if name == "" {
			_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
				"error": "adapter name must not be empty",
			})
			return
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		unique = append(unique, name)
	}
	if len(unique) > maxAdapterBatchHealthCheck {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": fmt.Sprintf("batch size %d exceeds maximum %d", len(unique), maxAdapterBatchHealthCheck),
			"max":   maxAdapterBatchHealthCheck,
		})
		return
	}

	tenant := c.tenantOf(r)
	results := make([]adapterHealthCheckResult, len(unique))
	sem := make(chan struct{}, adapterBatchHealthCheckConcurrency)
	var wg sync.WaitGroup
	for i, name := range unique {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, adapterName string) {
			defer wg.Done()
			defer func() { <-sem }()
			_, res, notFound := c.probeAdapterByName(r.Context(), r, tenant, adapterName)
			if notFound {
				results[idx] = adapterHealthCheckResult{
					Name:      adapterName,
					OK:        false,
					Error:     "adapter not found",
					ErrorKind: "not_found",
				}
				return
			}
			results[idx] = res
		}(i, name)
	}
	wg.Wait()

	succeeded := 0
	for _, res := range results {
		if res.OK {
			succeeded++
		}
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", adapterBatchHealthCheckResponse{
		Total:     len(results),
		Succeeded: succeeded,
		Failed:    len(results) - succeeded,
		Results:   results,
	})
}

func (c *ControlPlane) probeAdapterByName(ctx context.Context, r *http.Request, tenant, name string) (int, adapterHealthCheckResult, bool) {
	adapter, err := c.gateway.store.GetAdapter(ctx, tenant, name)
	if err != nil || adapter == nil {
		return http.StatusNotFound, adapterHealthCheckResult{Name: name}, true
	}
	if id := controlIdentity(r); id != nil && !serviceVisible(adapter, id) {
		return http.StatusNotFound, adapterHealthCheckResult{Name: name}, true
	}

	result := adapterHealthCheckResult{
		Name:     adapter.Name,
		Endpoint: safeEndpoint(adapter.Endpoint),
		Circuit:  c.gateway.breaker.State(adapter.Name),
	}

	host, endpointURL, verr := validateAdapterProbeTarget(adapter.Endpoint)
	if verr != nil {
		result.Error = verr.Error()
		result.ErrorKind = "config"
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		c.recordProbeState(tenant, adapter.Name, result)
		return http.StatusUnprocessableEntity, result, false
	}

	// 2027-01-02 续：auth_mode=llm_gateway 的适配器在数据面由网关动态签
	// service JWT；探测此前不带任何鉴权头 ⇒ 这类上游会被 401 误判。无签发器
	// 时按配置错误 fail-closed（与数据面一致，不静默降级成无凭据探测）。
	serviceToken, terr := c.probeLLMGatewayToken(adapter)
	if terr != nil {
		result.Error = terr.Error()
		result.ErrorKind = "config"
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		c.recordProbeState(tenant, adapter.Name, result)
		return http.StatusUnprocessableEntity, result, false
	}

	rctx, rcancel := context.WithTimeout(ctx, adapterHealthCheckTimeout)
	defer rcancel()
	start := time.Now()
	pinnedIPs, rerr := resolveProbeHostIPs(rctx, host)
	if rerr != nil {
		result.Error = rerr.Error()
		if errors.Is(rerr, errForbiddenProbeAddr) {
			result.ErrorKind = "config"
		} else {
			result.ErrorKind = classifyAdapterProbeError(rerr)
		}
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		if result.ErrorKind != "canceled" {
			c.recordProbeState(tenant, adapter.Name, result)
		}
		if errors.Is(rerr, errForbiddenProbeAddr) {
			return http.StatusUnprocessableEntity, result, false
		}
		return http.StatusOK, result, false
	}

	status, probeErr := probeAdapterEndpoint(rctx, endpointURL, host, pinnedIPs, adapter, serviceToken)
	result.LatencyMs = time.Since(start).Milliseconds()
	result.StatusCode = status
	if probeErr != nil {
		result.OK = false
		result.Error = probeErr.Error()
		result.ErrorKind = classifyAdapterProbeError(probeErr)
		if result.ErrorKind == "network" && status != 0 {
			result.ErrorKind = classifyAdapterProbeStatus(status)
		}
		c.recordAdapterHealthCheck(r, adapter.Name, false, result.Error)
		if result.ErrorKind != "canceled" {
			c.recordProbeState(tenant, adapter.Name, result)
		}
		return http.StatusOK, result, false
	}
	result.OK = status >= 200 && status < 300
	if !result.OK {
		result.Error = fmt.Sprintf("upstream status %d", status)
		result.ErrorKind = classifyAdapterProbeStatus(status)
	}
	c.recordAdapterHealthCheck(r, adapter.Name, result.OK, result.Error)
	c.recordProbeState(tenant, adapter.Name, result)
	return http.StatusOK, result, false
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

// isForbiddenProbeHost blocks cloud-metadata and link-local targets by literal
// host name or IP. Registered private/loopback MCP adapters are allowed (the
// caller allowlists that specific host); hostnames must additionally pass
// resolveProbeHostIPs so every resolved IP is checked before probing.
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
		return isForbiddenProbeIP(ip)
	}
	return false
}

// isForbiddenProbeIP reports whether ip is a cloud-metadata / link-local /
// multicast / unspecified address that must never be probed.
func isForbiddenProbeIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	// Aliyun metadata lives in CGNAT 100.100.100.200.
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] == 100 && v4[2] == 100 {
		return true
	}
	return false
}

// probeLookupIP resolves adapter hostnames before probing. Overridable in
// tests so resolution failures / metadata answers stay deterministic.
var probeLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// errForbiddenProbeAddr marks a target refused by the probe address blacklist
// (as opposed to a transient DNS lookup failure).
var errForbiddenProbeAddr = errors.New("adapter endpoint host is forbidden for probing")

// resolveProbeHostIPs resolves host and validates every resolved IP. Literal
// IPs are validated directly without a DNS lookup; any forbidden address in the
// result fails the whole probe (a mixed answer with one metadata IP is refused).
// Forbidden targets wrap errForbiddenProbeAddr.
func resolveProbeHostIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if isForbiddenProbeIP(ip) {
			return nil, errForbiddenProbeAddr
		}
		return []net.IP{ip}, nil
	}
	addrs, err := probeLookupIP(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("adapter endpoint host lookup failed: %w", err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("adapter endpoint host resolved to no addresses")
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if isForbiddenProbeIP(a.IP) {
			return nil, fmt.Errorf("%w: resolves to forbidden address %s", errForbiddenProbeAddr, a.IP)
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// probeAdapterEndpoint performs a minimal MCP JSON-RPC liveness exchange.
//
// ★ 2027-01-02 续：状态型 / 要求握手的 MCP 服务会对裸 ping 返回 4xx（缺会话、
// 不支持该方法、缺 Accept 等）⇒ 只发 ping 会把可用上游误判成不健康。
// 现在先发 ping；仅当 ping 完成但 HTTP 非 2xx（且不是 401/403/429 这类
// 确定性拒绝）时回退发一次 initialize。initialize 拿到确定 HTTP 状态码才
// 覆盖 ping 的状态码；它若传输失败（含共用的 3s 预算被耗尽）仍返回 ping
// 的确定状态码，避免把已完成的 4xx 归类成 timeout/canceled。
// 本探测只判断 HTTP 层活性，不解析 JSON-RPC/SSE 响应体，也不建立完整会话。
func probeAdapterEndpoint(ctx context.Context, endpoint, allowHost string, pinnedIPs []net.IP, adapter *Adapter, serviceToken string) (status int, err error) {
	if adapter == nil {
		return 0, fmt.Errorf("adapter is nil")
	}
	// ★ 2027-01-01 audit P3-1/P3-2: allowlist only this host and pin it to the
	// already-validated IPs (dialer makes no second DNS lookup); close idle
	// connections when the probe returns so the per-probe transport does not
	// leave goroutines behind.
	client := safehttpclient.NewWithAllowlistAndPinnedIPs(
		adapterHealthCheckTimeout,
		[]string{allowHost},
		map[string][]net.IP{allowHost: pinnedIPs},
	)
	defer client.CloseIdleConnections()

	probeCtx, cancel := context.WithTimeout(ctx, adapterHealthCheckTimeout)
	defer cancel()

	pingBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "health-check",
		"method":  "ping",
	})
	pingStatus, perr := doAdapterProbeExchange(probeCtx, client, endpoint, adapter, pingBody, serviceToken)
	if perr != nil {
		return pingStatus, perr
	}
	if pingStatus >= 200 && pingStatus < 300 {
		return pingStatus, nil
	}
	if !shouldFallbackToInitializeProbe(pingStatus) {
		return pingStatus, nil
	}

	protocol := adapter.ProtocolVersion
	if protocol == "" {
		protocol = ProtocolVersion
	}
	initBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "health-check-init",
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": protocol,
			"capabilities":    map[string]any{},
			"clientInfo": map[string]any{
				"name":    "llm-gateway-mcp-healthcheck",
				"version": "1.0",
			},
		},
	})
	initStatus, ierr := doAdapterProbeExchange(probeCtx, client, endpoint, adapter, initBody, serviceToken)
	if ierr != nil {
		// 回退交换的传输错误（含预算耗尽/取消）不得覆盖 ping 已拿到的确定状态码。
		return pingStatus, nil
	}
	return initStatus, nil
}

// shouldFallbackToInitializeProbe 决定 ping 的非 2xx 状态是否值得回退 initialize。
// 401/403（鉴权拒绝）与 429（限流）对任何方法都会是同一结果，重试只会加重上游负担。
func shouldFallbackToInitializeProbe(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		return false
	default:
		return true
	}
}

// doAdapterProbeExchange sends one JSON-RPC probe request under the SSRF client.
// Both ping and the initialize fallback share the same headers (including the
// Streamable HTTP Accept pair), the adapter's static Headers (set after the
// defaults, so operator-configured values win — same order as the data plane),
// and the auth header for bearer / apikey / llm_gateway mode.
func doAdapterProbeExchange(ctx context.Context, client *safehttpclient.SafeHTTPClient, endpoint string, adapter *Adapter, body []byte, serviceToken string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "llm-gateway-mcp-healthcheck/1.0")
	for k, v := range adapter.Headers {
		req.Header.Set(k, v)
	}
	switch adapter.AuthMode {
	case "bearer":
		if adapter.AuthSecret != "" {
			req.Header.Set("Authorization", "Bearer "+adapter.AuthSecret)
		}
	case "apikey":
		if adapter.AuthSecret != "" {
			req.Header.Set("X-Api-Key", adapter.AuthSecret)
		}
	case AuthModeLLMGateway:
		if serviceToken != "" {
			req.Header.Set("Authorization", "Bearer "+serviceToken)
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

// probeLLMGatewayToken 为 auth_mode=llm_gateway 的适配器签发只读 service JWT。
// 与数据面同源：tenant 取适配器所属租户（proxy.go 的 Issue(cc.Adapter.TenantID, …)），
// 但探测恒只读（writeGranted=false）⇒ 探测不会带写权限。
func (c *ControlPlane) probeLLMGatewayToken(adapter *Adapter) (string, error) {
	if adapter == nil || adapter.AuthMode != AuthModeLLMGateway {
		return "", nil
	}
	if c == nil || c.gateway == nil || c.gateway.upstream == nil || c.gateway.upstream.jwtIssuer == nil {
		return "", fmt.Errorf("adapter auth_mode=%s requires a configured service jwt issuer", AuthModeLLMGateway)
	}
	tok, err := c.gateway.upstream.jwtIssuer.Issue(adapter.TenantID, false)
	if err != nil {
		return "", err
	}
	return tok, nil
}
