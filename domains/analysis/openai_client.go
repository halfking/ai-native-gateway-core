package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	"github.com/kaixuan/llm-gateway-go/pkg/httputil"
)

const (
	defaultEmbeddingDimensions   = 1024
	maxAnalysisResponseBodyBytes = 64 << 20
)

// OpenAIClient implements the analysis chat and embedding interfaces.
type OpenAIClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	dimensions int

	// ★ 2026-12-01（211 会话摘要 401 事故轮）：分析 key 回退。env 主 key 被端点
	//   拒绝（401/403＝认证面失败）时，换 FallbackKeyProvider 给出的备选 key
	//   重试一次；成功 ⇒ 粘性切换到备选；备选也被拒 ⇒ 回主 key 态并登记坏 key。
	//   与 domains/promptinjection.GatewayLLMClient 的同名机制同款语义——
	//   那边修的是 PI 分析链，这条链（session summary / sessionanalytics）
	//   当时没接 ⇒ session_summary_worker 在坏 key 下每小时数千次 401。
	//   动机同一行：一行配置错误不应打死整条分析链。
	fallbackProvider FallbackKeyProvider
	fallbackMu       sync.Mutex
	useFallback      bool // true ⇒ 当前粘性走备选 key
}

// FallbackKeyProvider 提供备选分析 key。
//
// 契约与 domains/promptinjection.FallbackKeyProvider 一致：
//   - 返回空串 ⇒ 没有备选（接线处取不到/解不开都算没有），客户端跳过回退；
//   - 实现方应自行缓存（客户端只在主 key 被拒时调用，频次天然有界）；
//   - 实现方不得 panic（客户端不 recover）。
//
// 独立接口而非复用 PI 包的：两条分析链互不依赖，接线方（cmd/gateway）用
// 同一个 provider 对象分别注入两侧。
type FallbackKeyProvider interface {
	FallbackAnalysisKey() string
}

// SetFallbackKeyProvider 注入备选 key 提供者；nil ⇒ 关闭回退（默认）。
func (c *OpenAIClient) SetFallbackKeyProvider(p FallbackKeyProvider) {
	if c == nil {
		return
	}
	c.fallbackMu.Lock()
	defer c.fallbackMu.Unlock()
	c.fallbackProvider = p
	c.useFallback = false
}

// CompletionRequest configures one non-streaming analysis completion.
type CompletionRequest struct {
	Model        string
	MaxTokens    int
	Temperature  float64
	SystemPrompt string
}

// NewOpenAIClient creates an OpenAI-compatible analysis client.
func NewOpenAIClient(baseURL, apiKey string, timeout time.Duration) *OpenAIClient {
	return NewOpenAIClientWithNetworkPolicy(baseURL, apiKey, timeout, false)
}

// NewOpenAIClientWithNetworkPolicy creates a client with optional loopback access for tests.
func NewOpenAIClientWithNetworkPolicy(baseURL, apiKey string, timeout time.Duration, allowInsecureLocal bool) *OpenAIClient {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(addresses) == 0 {
			return nil, fmt.Errorf("analysis endpoint hostname cannot be resolved")
		}
		for _, resolved := range addresses {
			ip := resolved.IP
			if ip.IsLoopback() && allowInsecureLocal {
				continue
			}
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				return nil, fmt.Errorf("analysis endpoint resolves to a non-public address")
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.String(), port))
	}
	return &OpenAIClient{
		baseURL: strings.TrimSpace(baseURL),
		apiKey:  strings.TrimSpace(apiKey),
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		dimensions: defaultEmbeddingDimensions,
	}
}

// Enabled reports whether the client has an endpoint and API key.
func (c *OpenAIClient) Enabled() bool {
	return c != nil && c.baseURL != "" && c.apiKey != ""
}

// Complete sends a short non-streaming completion request.
func (c *OpenAIClient) Complete(ctx context.Context, model, prompt string) (string, error) {
	return c.CompleteWithConfig(ctx, prompt, CompletionRequest{Model: model, MaxTokens: 256, Temperature: 0.1})
}

// CompleteWithConfig sends a configured non-streaming completion request.
func (c *OpenAIClient) CompleteWithConfig(ctx context.Context, prompt string, config CompletionRequest) (string, error) {
	if config.MaxTokens <= 0 {
		config.MaxTokens = 256
	}
	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(config.SystemPrompt) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": config.SystemPrompt})
	}
	messages = append(messages, map[string]string{"role": "user", "content": prompt})
	payload := map[string]any{
		"model":           config.Model,
		"messages":        messages,
		"max_tokens":      config.MaxTokens,
		"temperature":     config.Temperature,
		"stream":          false,
		"response_format": map[string]string{"type": "json_object"},
	}
	var response struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := c.postJSON(ctx, upstreamurl.ChatCompletionsURL(c.baseURL), payload, &response); err != nil {
		return "", err
	}
	if len(response.Choices) == 0 || strings.TrimSpace(response.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("analysis completion returned no content")
	}
	return strings.TrimSpace(response.Choices[0].Message.Content), nil
}

// Embed generates one 1024-dimensional embedding.
func (c *OpenAIClient) Embed(ctx context.Context, model, text string) ([]float32, error) {
	vectors, err := c.EmbedBatch(ctx, model, []string{text})
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

// EmbedBatch generates embeddings and restores provider results by index.
func (c *OpenAIClient) EmbedBatch(ctx context.Context, model string, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	payload := map[string]any{
		"model":      model,
		"input":      texts,
		"dimensions": c.dimensions,
	}
	var response struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
	}
	if err := c.postJSON(ctx, upstreamurl.EmbeddingsURL(c.baseURL), payload, &response); err != nil {
		return nil, err
	}
	if len(response.Data) != len(texts) {
		return nil, fmt.Errorf("embedding count %d does not match input count %d", len(response.Data), len(texts))
	}
	vectors := make([][]float32, len(texts))
	for _, item := range response.Data {
		if item.Index < 0 || item.Index >= len(vectors) {
			return nil, fmt.Errorf("embedding index %d out of range", item.Index)
		}
		if len(item.Embedding) != c.dimensions {
			return nil, fmt.Errorf("embedding dimensions %d, want %d", len(item.Embedding), c.dimensions)
		}
		vectors[item.Index] = item.Embedding
	}
	for index, vector := range vectors {
		if len(vector) == 0 {
			return nil, fmt.Errorf("embedding index %d missing", index)
		}
	}
	return vectors, nil
}

func (c *OpenAIClient) postJSON(ctx context.Context, url string, payload, result any) error {
	if !c.Enabled() {
		return fmt.Errorf("analysis client not configured")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	respBody, err := c.postJSONWithKey(ctx, c.currentKey(), url, body)
	if err == nil {
		return json.Unmarshal(respBody, result)
	}
	if !isAuthStatus(err) {
		return err
	}
	// 认证面失败（401/403）⇒ 尝试备选 key 重试一次。
	c.fallbackMu.Lock()
	provider := c.fallbackProvider
	c.fallbackMu.Unlock()
	if provider == nil {
		return err
	}
	fb := strings.TrimSpace(provider.FallbackAnalysisKey())
	if fb == "" || fb == c.apiKey {
		return err
	}
	slog.Warn("analysis client: primary key rejected by endpoint; falling back to db key", "status", authStatusOf(err))
	respBody2, err2 := c.postJSONWithKey(ctx, fb, url, body)
	if err2 == nil {
		if uerr := json.Unmarshal(respBody2, result); uerr != nil {
			return fmt.Errorf("decode analysis response: %w", uerr)
		}
		// 粘性切换：后续调用直接走备选。
		c.fallbackMu.Lock()
		c.useFallback = true
		c.fallbackMu.Unlock()
		return nil
	}
	if isAuthStatus(err2) {
		// 备选也被拒 ⇒ 回主 key 态（主 key 可能已被修复），并登记坏备选。
		c.fallbackMu.Lock()
		c.useFallback = false
		c.fallbackMu.Unlock()
		if m, ok := provider.(interface{ MarkFallbackRejected(string) }); ok {
			m.MarkFallbackRejected(fb)
		}
		slog.Warn("analysis client: fallback key also rejected; un-sticking to primary",
			"primary_status", authStatusOf(err), "fallback_status", authStatusOf(err2))
	}
	// ★ ★★ **保留错误链**（★ 2026-12-02 审计轮真缺陷 ★★）：
	//   旧写法 `fmt.Errorf("... primary: %v; fallback: %v", err, err2)`
	//   ⇒ ★★ 两个错误都被降级成**纯文本** ⇒ ★ errors.Is/As 对两者**全部失效** ★
	//   ⇒ ⇒ ★★ 备选侧恰恰常常是 **ctx 取消/超时** ⇒ ⇒
	//   ★ 上层再也认不出 context.Canceled / DeadlineExceeded ★★
	//   ⇒ ★★ 故：主错误用 **%w** 包装（错误链不断）★★
	//   ★★ 备选错误用 errors.Join 一并接上（★ 两个都留在链里 ★）★★
	return fmt.Errorf("analysis failed with primary and fallback keys: %w", errors.Join(err, err2))
}

// currentKey 返回当前应使用的 key：粘性备选态下返回备选（无备选 ⇒ 回主 key）。
//
// ★★ 为什么【provider 调用在锁外】★★（★ 2026-12-02 12h 修订审计轮 ★）：
//
//	★ 原实现把 `c.fallbackProvider.FallbackAnalysisKey()` **放在 fallbackMu 里**调用
//	★ ⇒ ⇒ 而该 provider 的实现（cmd/gateway/pi_analysis_fallback_key.go）
//	★ **缓存未命中时会打一次库**（★ 5s 超时的 QueryRow ★）⇒ ⇒
//	★ **持锁期间做了一次最长 5s 的 DB 往返**。
//	★ ⇒ ⇒ 而本客户端是**并发共享**的（★ eventbus 在 goroutine 里派发 handler、
//	★ summarizer 的契约明写「multiple summaries may run in parallel goroutines」★）
//	★ ⇒ ⇒ 并发调用会**互相堵在 fallbackMu 上**⇒ ⇒ 每个调用方都被前面那个的
//	★ DB 往返拖住（★ 锁持有期与 DB 超时同量级 ★）。
//	★ ⇒ ⇒ 且这与本仓的**参照实现**不一致：★ domains/promptinjection 的同名机制
//	★ **刻意**把 sticky / provider 拷出锁再调用（★ 见 llm_client_gateway.go
//	★ 的「锚点归属」与「选当前 key」两段 ★）⇒ ⇒ 两把尺子本该同形。
//	★ ⇒ ⇒ 修法＝**读锁内只取状态、出锁后再调 provider**（★ 语义不变 ★）。
func (c *OpenAIClient) currentKey() string {
	c.fallbackMu.Lock()
	sticky := c.useFallback
	provider := c.fallbackProvider
	c.fallbackMu.Unlock()
	if sticky && provider != nil {
		// ★ provider 调用在锁外：★ 它可能打库（★ 最长 5s ★）⇒ ★ 不得在锁里做 I/O ★
		if fb := strings.TrimSpace(provider.FallbackAnalysisKey()); fb != "" {
			return fb
		}
	}
	return c.apiKey
}

// postJSONWithKey 以指定 key 发一次 POST，成功时返回响应体（已读干）。
// 非 2xx ⇒ 返回「analysis upstream HTTP %d」形态的错误（与既有契约一致，
// summary worker 等调用方的错误串不变）。
func (c *OpenAIClient) postJSONWithKey(ctx context.Context, apiKey, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gateway-Internal-Purpose", "session-analysis")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	responseBody, bodyErr := httputil.ReadPrefixAndDrain(resp.Body, maxAnalysisResponseBodyBytes)
	if bodyErr != nil {
		return nil, fmt.Errorf("read analysis response: %w", bodyErr)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, authStatusError(resp.StatusCode, responseBody)
	}
	return responseBody, nil
}

// maxAnalysisErrorBodyExcerpt bounds how much of an upstream error body is
// carried into the error string. Error bodies are small; the cap only exists
// so a hostile/verbose upstream cannot bloat logs.
const maxAnalysisErrorBodyExcerpt = 512

// authStatusError 把非 2xx 状态码包装成既有形态的错误串。
// 401/403 额外带上可识别前缀供 isAuthStatus 判定（同串仍含原形态，调用方可见文本不变）。
//
// ★ 2026-12-20（211 日志取证轮）：**必须带上游响应体摘要**。
//
//	旧实现丢弃 responseBody ⇒ 211 在役 24h 内 151 次
//	「analysis upstream HTTP 400」全部**不可诊断**：
//	既看不出是参数被拒（response_format / max_tokens / 模型名），
//	也看不出是配额还是协议问题，只能靠人去上游复现。
//	本轮真机复现时同一 payload 有时 200、有时 400 ⇒ 恰恰说明
//	「没有响应体」这条缺陷让间歇性参数错误无法定位。
//
//	摘要只进错误串（→ 日志），不进客户端响应；单行化并截断，
//	避免上游把多行 HTML 错误页灌进日志。既有前缀保持不变，
//	isAuthStatus 的 strings.Contains 判定不受影响。
func authStatusError(status int, responseBody []byte) error {
	excerpt := analysisErrorBodyExcerpt(responseBody)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		if excerpt == "" {
			return fmt.Errorf("analysis upstream HTTP %d (auth)", status)
		}
		return fmt.Errorf("analysis upstream HTTP %d (auth): %s", status, excerpt)
	}
	if excerpt == "" {
		return fmt.Errorf("analysis upstream HTTP %d", status)
	}
	return fmt.Errorf("analysis upstream HTTP %d: %s", status, excerpt)
}

// analysisErrorBodyExcerpt renders a bounded single-line excerpt of an
// upstream error body. Returns "" when the body carries nothing printable.
func analysisErrorBodyExcerpt(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	if len(body) > maxAnalysisErrorBodyExcerpt {
		body = body[:maxAnalysisErrorBodyExcerpt]
	}
	// Collapse all whitespace (incl. newlines/tabs) into single spaces so a
	// multi-line upstream error page stays one log line.
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return ""
	}
	out := strings.Join(fields, " ")
	if len(out) > maxAnalysisErrorBodyExcerpt {
		out = out[:maxAnalysisErrorBodyExcerpt] + "…"
	}
	return out
}

// isAuthStatus 判定 err 是否为端点认证面失败（401/403）。
// 同时兼容带 (auth) 标记的新形态与既有「analysis upstream HTTP 401/403」裸形态。
func isAuthStatus(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "analysis upstream HTTP 401") ||
		strings.Contains(s, "analysis upstream HTTP 403")
}

// authStatusOf 从错误串里取状态码用于日志（取不到 ⇒ 0）。
func authStatusOf(err error) int {
	if err == nil {
		return 0
	}
	s := err.Error()
	if strings.Contains(s, "HTTP 401") {
		return 401
	}
	if strings.Contains(s, "HTTP 403") {
		return 403
	}
	return 0
}
