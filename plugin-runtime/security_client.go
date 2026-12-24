package pluginruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

// SecurityEvaluatePath 是安全插件必须提供的评估端点。
//
// ★ 契约说明（外置安全插件与内核之间的唯一协议）：
//   - 请求：POST <unix socket>/v1/security/evaluate，body 是
//     SecurityEvaluateRequest；
//   - 响应：200 + secplug.Verdict 的 JSON。
//   - 任何非 2xx、解析失败或连接失败都**必须**当成插件失败返回，
//     由内核按 PEP 规则仲裁（Bank 画像下 fail-closed）——绝不能把失败
//     当成「放行」。
const SecurityEvaluatePath = "/v1/security/evaluate"

// SecurityEvaluateRequest 是发给安全插件的评估请求。
//
// ★ 只带**元数据 + 可选载荷**：租户/请求 ID/执行点/画像/策略版本是裁决
// 所需的全部上下文；Payload 由内核按该插件的 data_access 授权决定是否携带
// （当前接线尚未把正文接进来 ⇒ Payload 缺省为空）。
type SecurityEvaluateRequest struct {
	Point         string          `json:"point"`
	CapabilityID  string          `json:"capability_id"`
	PluginID      string          `json:"plugin_id"`
	TenantID      string          `json:"tenant_id"`
	RequestID     string          `json:"request_id"`
	Profile       string          `json:"profile"`
	PolicyVersion string          `json:"policy_version"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// SecurityClient 通过插件的 unix socket 与一个外置安全插件通信。
type SecurityClient struct {
	socketPath string
	client     *http.Client
}

// NewSecurityClient 为一个 unix socket 路径创建客户端。
func NewSecurityClient(socketPath string) *SecurityClient {
	if strings.TrimSpace(socketPath) == "" {
		return nil
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socketPath)
		},
	}
	return &SecurityClient{
		socketPath: socketPath,
		client:     &http.Client{Transport: transport, Timeout: 5 * time.Second},
	}
}

// SocketPathFromPluginBase 把 "unix://<path>"（或裸路径）解析成 socket 路径。
func SocketPathFromPluginBase(base string) string {
	b := strings.TrimSpace(base)
	if b == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(b, "unix://"); ok {
		return rest
	}
	return b
}

// Evaluate 调用安全插件并返回它的裁决。
//
// 失败一律以 error 返回（由调用方交给内核的失败仲裁），**不会**伪造一个
// allow 裁决。
func (c *SecurityClient) Evaluate(ctx context.Context, req SecurityEvaluateRequest) (secplug.Verdict, error) {
	if c == nil || c.client == nil {
		return secplug.Verdict{}, fmt.Errorf("security client is not configured")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return secplug.Verdict{}, fmt.Errorf("marshal security evaluate request: %w", err)
	}
	url := "http://unix" + SecurityEvaluatePath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return secplug.Verdict{}, fmt.Errorf("build security evaluate request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return secplug.Verdict{}, fmt.Errorf("call security plugin %s: %w", req.PluginID, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return secplug.Verdict{}, fmt.Errorf("read security plugin %s response: %w", req.PluginID, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return secplug.Verdict{}, fmt.Errorf("security plugin %s returned HTTP %d", req.PluginID, resp.StatusCode)
	}
	var verdict secplug.Verdict
	if err := json.Unmarshal(raw, &verdict); err != nil {
		return secplug.Verdict{}, fmt.Errorf("parse security plugin %s verdict: %w", req.PluginID, err)
	}
	if !verdict.Action.Valid() {
		return secplug.Verdict{}, fmt.Errorf("security plugin %s returned an invalid action %q", req.PluginID, verdict.Action)
	}
	return verdict, nil
}
