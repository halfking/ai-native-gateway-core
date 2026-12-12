package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// ============================================================================
// POST /api/admin/plugin-config/casdoor/test-connection
//（★ 2026-12-03 Casdoor 参数可配置化轮 · B 桶 ★）
//
// 三态可判读结果（验收标准：连通+凭据有效 / 凭据错 / 网络不可达）：
//   ok           — /api/get-organization 返回 status=ok（凭据被 Casdoor 接受）
//   auth_failed  — Casdoor 可达但明确拒绝凭据（HTTP 401/403 或业务 status=error）
//   unreachable  — DNS/TCP/TLS/超时层失败（请求根本没到 Casdoor 或没等到底）
//
// 判定实现说明：直发 HTTP GET（不借 casdoorsdk）——三态区分需要拿 HTTP 状态
// 码与响应体，而 SDK 的 DoGetResponse 把 4xx 折叠成无类型的 error，无法区分
// auth_failed 与 unreachable；直发便于 httptest 假 Casdoor 钉三态映射。
// 端点选择 /api/get-organization（Casdoor 原生 admin API，BasicAuth =
// clientId:clientSecret，响应形状 {status,msg,data}）——不调登录/用户接口，
// 只验证「端点可达 + 应用凭据有效」，不产生任何业务副作用。
// ============================================================================

// casdoorProbeTimeout 是探针硬预算（同步端点；30s 的 routing probe 先例对
// 管理面交互太慢，10s 足够覆盖跨机房 RTT）。
const casdoorProbeTimeout = 10 * time.Second

// casdoorProbeResult 是三态探针的响应体。
type casdoorProbeResult struct {
	Status      string `json:"status"`       // ok | auth_failed | unreachable
	Detail      string `json:"detail"`       // 人读判读说明（不含 secret）
	Endpoint    string `json:"endpoint"`     // 探测目标（回显，便于核对配置）
	LatencyMS   int64  `json:"latency_ms"`   // 探针墙钟
	HTTPStatus  int    `json:"http_status"`  // Casdoor 侧 HTTP 状态码（unreachable 时 0）
	CasdoorMsg  string `json:"casdoor_msg"`  // Casdoor 响应里的 msg 字段（原样透出）
	ParamSource string `json:"param_source"` // request | registry（参数从哪来）
}

// CasdoorProbeParams 是探针的入参形状（与 casdoorParamsWire 同形；全部可选 ——
// 任一空字段回落 registry 当前合并参数；两者都缺 ⇒ 400 指路先保存参数）。
type CasdoorProbeParams struct {
	Endpoint     string `json:"endpoint"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Organization string `json:"organization"`
	Application  string `json:"application"`
}

// HandleCasdoorTestConnection implements POST /api/admin/plugin-config/casdoor/test-connection.
func (h *PluginConfigHandler) HandleCasdoorTestConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.registry == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "plugin registry not available", nil)
		return
	}

	var req CasdoorProbeParams
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
			return
		}
	}

	// 参数合并：请求显式给的字段优先，空字段回落 registry 当前合并参数。
	cur := h.registry.Config()
	merged := CasdoorProbeParams{
		Endpoint:     firstNonEmpty(req.Endpoint, casdoorFieldOr(cur.Casdoor, func(c *authplugin.CasdoorConfig) string { return c.Endpoint })),
		ClientID:     firstNonEmpty(req.ClientID, casdoorFieldOr(cur.Casdoor, func(c *authplugin.CasdoorConfig) string { return c.ClientID })),
		ClientSecret: firstNonEmpty(req.ClientSecret, casdoorFieldOr(cur.Casdoor, func(c *authplugin.CasdoorConfig) string { return c.ClientSecret })),
		Organization: firstNonEmpty(req.Organization, casdoorFieldOr(cur.Casdoor, func(c *authplugin.CasdoorConfig) string { return c.Organization })),
		Application:  firstNonEmpty(req.Application, casdoorFieldOr(cur.Casdoor, func(c *authplugin.CasdoorConfig) string { return c.Application })),
	}
	paramSource := "registry"
	if req.Endpoint != "" || req.ClientID != "" || req.ClientSecret != "" ||
		req.Organization != "" || req.Application != "" {
		paramSource = "request"
	}

	// 必填判定（探针能跑的最小集；application 不参与 get-organization 但
	// 属于完整配置面，缺失只提示不阻断 —— 组织探针不需要它）。
	if merged.Endpoint == "" || merged.ClientID == "" || merged.ClientSecret == "" || merged.Organization == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest,
			"casdoor probe needs endpoint/client_id/client_secret/organization (give them in the request body or save them first)", nil)
		return
	}

	result := probeCasdoorConnection(r.Context(), h.probeHTTPClient(), merged, paramSource)
	respPkg.WriteJSON(w, http.StatusOK, result)
}

// probeHTTPClient 返回探针用的 http.Client（独立方法便于测试注入超时）。
func (h *PluginConfigHandler) probeHTTPClient() *http.Client {
	return &http.Client{Timeout: casdoorProbeTimeout}
}

// casdoorFieldOr 从 CasdoorConfig 取字段，nil 安全。
func casdoorFieldOr(c *authplugin.CasdoorConfig, get func(*authplugin.CasdoorConfig) string) string {
	if c == nil {
		return ""
	}
	return get(c)
}

// probeCasdoorConnection 执行三态探针（纯函数形态，测试直接喂 httptest server）。
func probeCasdoorConnection(ctx context.Context, client *http.Client, p CasdoorProbeParams, paramSource string) casdoorProbeResult {
	start := time.Now()
	result := casdoorProbeResult{
		Endpoint:    p.Endpoint,
		ParamSource: paramSource,
	}

	probeCtx, cancel := context.WithTimeout(ctx, casdoorProbeTimeout)
	defer cancel()

	endpoint := strings.TrimRight(p.Endpoint, "/")
	probeURL := fmt.Sprintf("%s/api/get-organization?id=%s/0", endpoint, url.QueryEscape(p.Organization))

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		result.Status = "unreachable"
		result.Detail = fmt.Sprintf("invalid endpoint URL: %v", err)
		result.LatencyMS = time.Since(start).Milliseconds()
		return result
	}
	req.SetBasicAuth(p.ClientID, p.ClientSecret)

	resp, err := client.Do(req)
	if err != nil {
		result.Status = "unreachable"
		result.Detail = fmt.Sprintf("network error: %v", err)
		result.LatencyMS = time.Since(start).Milliseconds()
		return result
	}
	defer func() { _ = resp.Body.Close() }()

	result.HTTPStatus = resp.StatusCode
	result.LatencyMS = time.Since(start).Milliseconds()

	// Casdoor 业务信封：{status: "ok"|"error", msg: "...", data: ...}
	var envelope struct {
		Status string `json:"status"`
		Msg    string `json:"msg"`
	}
	body := readProbeBodyLimited(resp)
	_ = json.Unmarshal(body, &envelope)
	result.CasdoorMsg = envelope.Msg

	switch {
	case resp.StatusCode == http.StatusOK && envelope.Status == "ok":
		result.Status = "ok"
		result.Detail = "connection and application credentials are valid"
	case resp.StatusCode >= 500:
		// 服务端错误先于业务信封判：5xx 是 Casdoor 侧故障，不是凭据被拒
		//（信封里 status=error 只是 Casdoor 的兜底渲染，无判读价值）。
		result.Status = "unreachable"
		result.Detail = fmt.Sprintf("casdoor server error (HTTP %d)", resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusBadRequest:
		result.Status = "auth_failed"
		result.Detail = fmt.Sprintf("casdoor rejected the application credentials (HTTP %d)", resp.StatusCode)
	case envelope.Status == "error":
		result.Status = "auth_failed"
		result.Detail = fmt.Sprintf("casdoor returned business error (HTTP %d): %s", resp.StatusCode, envelope.Msg)
	default:
		result.Status = "auth_failed"
		result.Detail = fmt.Sprintf("unexpected response (HTTP %d, status=%q)", resp.StatusCode, envelope.Status)
	}
	return result
}

// readProbeBodyLimited 读取响应体（上限 64KB，防大响应撑爆内存；探针只需要信封头）。
func readProbeBodyLimited(resp *http.Response) []byte {
	buf := make([]byte, 64*1024)
	n, _ := resp.Body.Read(buf)
	return buf[:n]
}
