package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ProtocolVersion 是网关对外声明的 MCP 协议版本。
const ProtocolVersion = "2026-07-28"

// jsonrpcRequest 是 JSON-RPC 2.0 请求体。
type jsonrpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// jsonrpcResponse 是 JSON-RPC 2.0 响应体。
type jsonrpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// UpstreamClient 负责把 JSON-RPC 请求转发到上游 MCP 适配器。
type UpstreamClient struct {
	http *http.Client
	// jwtIssuer 为 auth_mode=llm_gateway 的适配器签发出站 service JWT
	// （ADR 2026-11-27 §4 D2a）。nil ⇒ 该模式不可用（装配时必须显式给）。
	jwtIssuer *ServiceJWTIssuer
}

// NewUpstreamClient 构造上游客户端。timeout 为单次请求超时上限。
func NewUpstreamClient(timeout time.Duration) *UpstreamClient {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &UpstreamClient{
		http: &http.Client{Timeout: timeout},
	}
}

// SetServiceJWTIssuer 注入 llm_gateway 模式的出站签发器（装配面调用）。
func (c *UpstreamClient) SetServiceJWTIssuer(i *ServiceJWTIssuer) {
	c.jwtIssuer = i
}

// CallContext 是一次上游调用的上下文参数。
type CallContext struct {
	// Adapter 目标适配器。
	Adapter Adapter
	// Method JSON-RPC 方法名。
	Method string
	// Params 调用参数（JSON 编码后透传）。
	Params json.RawMessage
	// ToolName 目标工具名（用于 Mcp-Name 头与能力路由）。
	ToolName string
	// Capability 能力域（能力路由头）。
	Capability string
	// ProtocolVersion 协议版本头。
	ProtocolVersion string
	// ExtraHeaders 附加头。
	ExtraHeaders map[string]string
	// Timeout 单次调用超时（覆盖客户端默认）。
	Timeout time.Duration
	// Retries 重试次数（仅对幂等方法有意义）。
	Retries int
	// WriteGranted 调用方 key 具备显式 write 授权（仅 llm_gateway 模式消费：
	// true 才在出站 service JWT scope 里扩入 memory.write；ADR §4 默认不可达）。
	WriteGranted bool
	// KeyID 调用方 mcp key 的 ID（llm_gateway 模式透传 X-MCP-Gateway-Key-ID 归因）。
	KeyID string
	// CallID 网关侧调用关联键 ULID（llm_gateway 模式透传 X-MCP-Call-ID，
	// ADR §6 三本日志对账键）。
	CallID string
	// RequestID 是要透传给上游的 JSON-RPC id（E2E 实证：go-sdk 上游对
	// 带 method 无 id 的请求按 notification 语义拒绝——missing id）。
	// 空 ⇒ 序列化省略（保持既有对 stdio/notification 类上游的宽容）。
	RequestID json.RawMessage
}

// injectProtocolMeta 把 MCP 协议版本注入 params._meta（go-sdk 上游按
// 2026-06 规范要求请求级 `_meta["io.modelcontextprotocol/protocolVersion"]`；
// E2E 实证缺失即 -32602）。params 为空/非对象时从零构造。
func injectProtocolMeta(params json.RawMessage, protocol string) json.RawMessage {
	if protocol == "" {
		protocol = ProtocolVersion
	}
	// ★ 2026-12-26（第七轮批判式审计轮 R7-8）★：**数字保留原始字面量**。
	//
	//	修复前：裸 `json.Unmarshal` ⇒ 大整数落进 `float64` ⇒ 精度丢失
	//	⇒ 客户端的订单号／游标被**改写**后才发往上游。
	//	⇒ 与 `decodeArgs`（`mcp/policy.go`）同款修法：`UseNumber`。
	var m map[string]any
	if len(params) > 0 {
		if err := decodeJSONUseNumber(params, &m); err != nil || m == nil {
			m = map[string]any{}
		}
	} else {
		m = map[string]any{}
	}
	meta, _ := m["_meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	if _, ok := meta["io.modelcontextprotocol/protocolVersion"]; !ok {
		meta["io.modelcontextprotocol/protocolVersion"] = protocol
	}
	// go-sdk 上游同时要求 clientCapabilities 声明（空对象即合法：
	// 网关是聚合代理，不代持客户端能力协商结果）。
	if _, ok := meta["io.modelcontextprotocol/clientCapabilities"]; !ok {
		meta["io.modelcontextprotocol/clientCapabilities"] = map[string]any{}
	}
	m["_meta"] = meta
	out, err := json.Marshal(m)
	if err != nil {
		return params
	}
	return out
}

// upstreamURLOf 由适配器基址推导上游 MCP 端点。
//
// 兼容两种注册形态（E2E 实证：memora registry 条目的 endpoint 常已带
// `/mcp` 路径，如 http://memora-server:9002/mcp——无条件追加会拼出
// `/mcp/mcp`）：末段已是 `mcp` 视为完整端点原样用；否则按基址约定补
// `/mcp`（既有行为，存量适配器不受影响）。
func upstreamURLOf(base string) string {
	b := strings.TrimRight(strings.TrimSpace(base), "/")
	if b == "" {
		return "/mcp"
	}
	if idx := strings.LastIndex(b, "/"); idx >= 0 && b[idx+1:] == "mcp" {
		return b
	}
	return b + "/mcp"
}

// reqIDSeq 是网关对上游请求的 JSON-RPC id 序列（进程内自增即可：
// 上游按 id 回配响应，跨进程唯一性无意义）。
var reqIDSeq atomic.Int64

// reqID 取下一个上游请求 id。
func reqID() int64 { return reqIDSeq.Add(1) }

// id2Raw 把 int64 id 编成 JSON number 形态的 RawMessage。
func id2Raw(v int64) json.RawMessage {
	return json.RawMessage(strconv.FormatInt(v, 10))
}

// UpstreamResult 是上游返回结果。
type UpstreamResult struct {
	// Result 成功结果体。
	Result json.RawMessage
	// Status HTTP 状态码。
	Status int
	// Latency 耗时。
	Latency time.Duration
}

// Call 转发一次 JSON-RPC 调用到上游。
//
// 无状态路由约定：协议元数据随请求携带（`MCP-Protocol-Version` / `Mcp-Method` /
// `Mcp-Name` 头），网关不依赖 transport session 亲和。
func (c *UpstreamClient) Call(ctx context.Context, cc CallContext) (*UpstreamResult, error) {
	params := injectProtocolMeta(cc.Params, cc.ProtocolVersion)
	body, err := json.Marshal(jsonrpcRequest{
		JSONRPC: "2.0",
		ID:      cc.RequestID,
		Method:  cc.Method,
		Params:  params,
	})
	if err != nil {
		return nil, &upstreamConfigError{err: fmt.Errorf("mcp: marshal upstream request: %w", err)}
	}

	protocol := cc.ProtocolVersion
	if protocol == "" {
		protocol = ProtocolVersion
	}

	retries := cc.Retries
	if retries < 0 {
		retries = 0
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		res, err := c.do(ctx, cc, body, protocol)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// ★ 2026-12-26（第七轮批判式审计轮 R7-6 / R7-7）★：**重试闸必须看得到
		//	「不可重试」与「本次已超时」**。
		//
		//	修复前：本循环只判 `ctx.Err() != nil` ⇒ 两种错误**都被重试**：
		//
		//	① **Fatal**（4xx / 非法响应）：`UpstreamHTTPError.Fatal` 的注释明写
		//	   「不可重试」，`do()` 对所有 4xx 都置了 `Fatal: true`
		//	   ⇒ 但这个标记**到不了重试决策点**（`server.go` 读它只是为了换文案）
		//	   ⇒ 实测 PROBE-R7-R：上游 400/401/403/404 ⇒ 上游被打了**两遍**。
		//	   ★ 4xx 尤其危险：401/403 是上游的**鉴权/授权判定** ⇒ 重试既无意义
		//	   又可能触发上游的暴力破解检测。
		//
		//	② **超时**：`do()` 在**派生 ctx** 上设 `context.WithTimeout(ctx, cc.Timeout)`
		//	   ⇒ 派生 ctx 到期 ⇒ `do()` 返回超时错误 ⇒ 但**父 ctx 还没到期**
		//	   ⇒ 本循环看不到 ⇒ **再重试一次**
		//	   ⇒ 实测 PROBE-R7-U：适配器超时 100ms ⇒ 实际耗时 **203ms**
		//	   ⇒ **超时预算被重试整整放大一倍**（对「每次都刚好超时」的慢上游
		//	     是 100% 命中，不是边缘情况）。
		//
		//	修法：把「不可重试」与「超时」都变成**调用层可见**的信号
		//	⇒ 循环据此决定是否再试。
		if !retryableUpstreamError(err) {
			return nil, lastErr
		}
	}
	return nil, lastErr
}

// retryableUpstreamError 判断一次上游失败**是否值得再试**。
//
// ★ 2026-12-26（第七轮批判式审计轮 R7-6 / R7-7）★：
// 两条「不得重试」的判据（fail-closed 方向）：
//
//	① `UpstreamHTTPError.Fatal` ⇒ 4xx / 非法响应 ⇒ 上游已明确拒绝
//	  ⇒ 再打一遍只是**加倍打**（且 401/403 可能触发上游的滥用检测）。
//	② 本次调用**已耗尽超时预算** ⇒ 再试一次等于把「一次调用最多花多久」
//	  的契约（`Adapter.TimeoutMS` / `cc.Timeout`）**放大一倍**。
//
// ★ 5xx 与网络层错误**仍可重试**（既有语义不变）。
func retryableUpstreamError(err error) bool {
	if err == nil {
		return false
	}
	var uerr *UpstreamHTTPError
	if errors.As(err, &uerr) && uerr.Fatal {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

func (c *UpstreamClient) do(ctx context.Context, cc CallContext, body []byte, protocol string) (*UpstreamResult, error) {
	endpoint := upstreamURLOf(cc.Adapter.Endpoint)
	reqCtx := ctx
	if cc.Timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, cc.Timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, &upstreamConfigError{err: fmt.Errorf("mcp: build upstream request: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", protocol)
	if cc.Method != "" {
		req.Header.Set("Mcp-Method", cc.Method)
	}
	if cc.ToolName != "" {
		req.Header.Set("Mcp-Name", cc.ToolName)
	}
	if cc.Capability != "" {
		req.Header.Set("X-MCP-Capability", cc.Capability)
		if tools := CapabilityTools(cc.Capability); len(tools) > 0 {
			// ★ 值必须是 **JSON 数组字符串**（既有实现是 JSON.stringify([...])）：
			//   上游按 JSON.parse 解析这个头，逗号分隔会让解析失败。
			//   头名大小写由 Go 规范化（X-Mcp-Capability），HTTP 头名本身大小写不敏感
			//   （RFC 9110 §5.1），语义与既有实现一致。
			raw, err := json.Marshal(tools)
			if err != nil {
				raw = []byte("[]")
			}
			req.Header.Set("X-MCP-Capability-Tools", string(raw))
		}
	}
	for k, v := range cc.Adapter.Headers {
		req.Header.Set(k, v)
	}
	for k, v := range cc.ExtraHeaders {
		req.Header.Set(k, v)
	}
	switch cc.Adapter.AuthMode {
	case "bearer":
		if cc.Adapter.AuthSecret != "" {
			req.Header.Set("Authorization", "Bearer "+cc.Adapter.AuthSecret)
		}
	case "apikey":
		if cc.Adapter.AuthSecret != "" {
			req.Header.Set("X-Api-Key", cc.Adapter.AuthSecret)
		}
	case AuthModeLLMGateway:
		// ADR 2026-11-27 §4 D2a：网关动态签短 service JWT（memora 入站唯一
		// 凭据形态），scope 恒只读最小集；write 扩入由 writeGranted 决定
		// （缺签发器 ⇒ 调用失败：该模式配置了就必须能签，静默降级=凭据黑洞）。
		if c.jwtIssuer == nil {
			return nil, &upstreamConfigError{err: fmt.Errorf("mcp: adapter %q auth_mode=%s but no service jwt issuer configured", cc.Adapter.Name, AuthModeLLMGateway)}
		}
		token, err := c.jwtIssuer.Issue(cc.Adapter.TenantID, cc.WriteGranted)
		if err != nil {
			return nil, &upstreamConfigError{err: fmt.Errorf("mcp: issue service jwt for adapter %q: %w", cc.Adapter.Name, err)}
		}
		req.Header.Set("Authorization", "Bearer "+token)
		// 归因透传（ADR §4/§6）：tenant/账户维度只作归因记录，memora 鉴权
		// 与 RLS 钉的是 JWT claim 本身。
		if cc.Adapter.TenantID != "" {
			req.Header.Set("X-MCP-On-Behalf-Of", cc.Adapter.TenantID)
		}
		if cc.KeyID != "" {
			req.Header.Set("X-MCP-Gateway-Key-ID", cc.KeyID)
		}
		if cc.CallID != "" {
			req.Header.Set("X-MCP-Call-ID", cc.CallID)
		}
	}

	start := time.Now()
	client := c.http
	if cc.Adapter.managed {
		// Never forward a bound credential to a redirect target.
		copyClient := *client
		copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &copyClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp: upstream call failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("mcp: read upstream body: %w", err)
	}
	latency := time.Since(start)

	if resp.StatusCode >= 500 {
		return nil, &UpstreamHTTPError{Status: resp.StatusCode, Body: truncate(string(raw), 512)}
	}
	if resp.StatusCode >= 400 {
		return nil, &UpstreamHTTPError{Status: resp.StatusCode, Body: truncate(string(raw), 512), Fatal: true}
	}

	payload := raw
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		payload = extractSSEData(raw, cc.RequestID)
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil, &UpstreamHTTPError{Status: resp.StatusCode, Body: "empty upstream response", Fatal: true}
	}

	var out jsonrpcResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, &upstreamProtocolError{err: fmt.Errorf("mcp: decode upstream response: %w", err)}
	}
	// ★ 2026-12-26（第七轮批判式审计轮 R7-5）★：**校验响应的 id**。
	//
	//	出站请求带了 id（`RequestID: id2Raw(reqID())`）⇒ 响应**必须**回同一个 id。
	//	不匹配 ⇒ 这条载荷**不是**本次调用的响应（可能是别的并发调用的、
	//	或是上游缓存串味）⇒ **不得**把它当成结果返回给客户端。
	//
	//	实测 PROBE-R7-AT：上游回 `id:"TOTALLY-DIFFERENT"` ⇒ 修复前网关把
	//	`FOREIGN-PAYLOAD` 原样返回给客户端。
	//
	//	★ 只在「响应**带** id」时校验：上游对 notification 请求不回 id
	//	  （出站永远带 id ⇒ 这里带 id 才是异常）⇒ 无 id 的响应**放行**
	//	  （保持与既有宽松口径一致，避免打断上游的合规实现）。
	if len(out.ID) > 0 && len(cc.RequestID) > 0 && !bytes.Equal(bytes.TrimSpace(out.ID), bytes.TrimSpace(cc.RequestID)) {
		return nil, &UpstreamHTTPError{
			Status: resp.StatusCode,
			Body:   "upstream response id does not match the request id",
			Fatal:  true,
		}
	}
	if out.Error != nil {
		return nil, out.Error
	}
	return &UpstreamResult{Result: out.Result, Status: resp.StatusCode, Latency: latency}, nil
}

// upstreamConfigError 标记调用装配阶段的本地失败（请求序列化、请求构造、
// service JWT 签发）——被动错误归类映射为 config，与上游网络/响应失败区分。
type upstreamConfigError struct{ err error }

func (e *upstreamConfigError) Error() string { return e.err.Error() }
func (e *upstreamConfigError) Unwrap() error { return e.err }

// upstreamProtocolError 标记上游响应非法（JSON 解码失败等）——被动错误
// 归类映射为 protocol，与传输层失败区分。
type upstreamProtocolError struct{ err error }

func (e *upstreamProtocolError) Error() string { return e.err.Error() }
func (e *upstreamProtocolError) Unwrap() error { return e.err }

// UpstreamHTTPError 表示上游返回了非 2xx 或非法响应。
type UpstreamHTTPError struct {
	Status int
	Body   string
	// Fatal 表示不可重试（4xx / 非法响应）。
	Fatal bool
}

// Error 实现 error 接口。
func (e *UpstreamHTTPError) Error() string {
	return fmt.Sprintf("mcp: upstream http %d: %s", e.Status, e.Body)
}

// extractSSEData 从 SSE 流中取出**属于本次请求**的 JSON-RPC 响应体。
//
// ★ 2026-12-26（第七轮批判式审计轮 R7-4 / R7-5）★：**按 id 关联，不取最后一个**。
//
//	修复前：取**最后一个** `data:` 段 ⇒ 两个问题：
//
//	① **合法上游的结果被静默丢弃**（R7-4）：MCP 的 Streamable HTTP SSE 形态下，
//	   一个响应可以携带**多个事件** —— 响应事件之后**再跟一条通知**（进度／
//	   日志）是**合法**的 ⇒ 此时取到的最后一个 `data:` 是那条通知
//	   ⇒ `jsonrpcResponse.Result == nil` ⇒ **工具结果被丢弃成 `result: null`**
//	   ⇒ 客户端看到「HTTP 200 + 成功」却**拿不到任何结果**（不触发任何错误分支）
//	   ⇒ 实测 PROBE-R7-O：上游发「结果 + 尾随通知」⇒ 网关回 `result:null`。
//
//	② **别人的载荷被当成本次结果**（R7-5）：出站请求带了 id
//	   （`RequestID: id2Raw(reqID())`），但响应侧**从不校验 id**
//	   ⇒ 上游回了不匹配的 id ⇒ 网关照样把它当成自己的结果返回
//	   ⇒ 实测 PROBE-R7-AT：上游回 `id:"TOTALLY-DIFFERENT"` ⇒ 网关把
//	   `FOREIGN-PAYLOAD` 返回给客户端。
//
//	★ 为什么不是设计如此：`mcp/proxy.go` 的 `RequestID` 注释明写「要透传给上游的
//	  JSON-RPC id」，且记录了 go-sdk 上游「对带 method 无 id 的请求按 notification
//	  语义拒绝」的实证 ⇒ **协议形状是严格对待的** ⇒ 入站却完全不校验 id 是口径分裂。
//
//	修法：遍历所有 `data:` 事件 ⇒ 取 **id 与本次请求 id 一致**的那一条；
//	  没有 id 的事件（notification）**不是**响应 ⇒ 跳过；
//	  找不到匹配 ⇒ 返回空（调用方按「无响应」处理）。
func extractSSEData(raw []byte, wantID json.RawMessage) []byte {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 8<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		// ★ 判「是不是本次请求的响应」⇒ 是就直接用。
		if sseEventMatchesID([]byte(data), wantID) {
			return []byte(data)
		}
	}
	// ★ 没有一条 id 匹配 ⇒ 说明上游没回本次请求的响应
	//   ⇒ 返回空（**不**回退到「最后一个事件」⇒ 那可能是别人的载荷）。
	return nil
}

// sseEventMatchesID 判定一个 SSE 事件的 JSON-RPC id 是否与本次请求一致。
//
// ★ 无 `id` 字段 ⇒ 它是 **notification** ⇒ 不是响应 ⇒ 不匹配。
// ★ id 用**字面量比对**（不是解码成数字再比）⇒ 避免 `1` 与 `1.0`、
//
//	`"1"` 与 `1` 之间的类型歧义把不相关的事件判成匹配。
func sseEventMatchesID(data []byte, wantID json.RawMessage) bool {
	if len(wantID) == 0 {
		return false
	}
	var probe struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return false
	}
	if len(probe.ID) == 0 {
		return false
	}
	return bytes.Equal(bytes.TrimSpace(probe.ID), bytes.TrimSpace(wantID))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
