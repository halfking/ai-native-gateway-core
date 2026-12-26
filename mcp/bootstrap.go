package mcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// 密钥引导面（D2/D3）的 Prometheus 指标（指标名与既有 tools/mcp-gateway 对齐）。
var (
	keysApplyTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "keys_apply_total",
		Help: "MCP key bootstrap apply requests.",
	})
	keysApplyReplayTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "keys_apply_replay_total",
		Help: "MCP key bootstrap apply requests served from the idempotency cache.",
	})
	keysApplyRateLimitedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "keys_apply_rate_limited_total",
		Help: "MCP key bootstrap requests rejected by rate limiting.",
	})
	keysClaimTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "keys_claim_total",
		Help: "MCP key bootstrap claim requests.",
	})
	keysStatusTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "keys_status_total",
		Help: "MCP key bootstrap status requests.",
	})
)

// BootstrapConfig 是密钥引导面的配置。
//
// 语义与既有 tools/mcp-gateway/src/keys.js 对齐：
//   - apply：免认证、幂等（idempotencyKey）、IP/设备双维限流、策略自动批准。
//   - status：安全状态（无明文 key / 无 token）。
//   - claim：一次性领取（不缓存、不重放）。
type BootstrapConfig struct {
	// Enabled 是否开放免认证引导面。
	//
	// 默认关闭：免认证面意味着「任何人都能来申请凭证」，必须由企业显式开启
	// （并配合 IP/设备限流与人工审批策略）。
	Enabled bool
	// ApplyIPLimit 每 IP 每 10 分钟申请上限。
	ApplyIPLimit int
	// ApplyDeviceLimit 每 deviceName 每 10 分钟申请上限。
	ApplyDeviceLimit int
	// ReadIPLimit status/claim 每 IP 每分钟上限。
	ReadIPLimit int
	// IdempotencyTTL 幂等缓存时长。
	IdempotencyTTL time.Duration
	// AutoApprove 是否自动批准申请（对应既有实现的 MCP_KEYS_AUTO_APPROVE）。
	AutoApprove bool
	// AutoApproveDevices 自动批准的设备名单（空表示不按设备区分）。
	AutoApproveDevices []string
	// TenantID 引导面签发的凭证所属租户。
	TenantID string
}

// BootstrapService 实现密钥引导面。
type BootstrapService struct {
	gateway *Gateway
	cfg     BootstrapConfig

	mu          sync.Mutex
	idempotency map[string]bootstrapCacheEntry
	applyIP     *windowCounter
	applyDevice *windowCounter
	readIP      *windowCounter
}

type bootstrapCacheEntry struct {
	status int
	body   map[string]any
	until  time.Time
}

// windowCounter 是固定窗口计数器。
type windowCounter struct {
	mu      sync.Mutex
	entries map[string]*windowEntry
}

type windowEntry struct {
	count   int
	resetAt time.Time
}

func newWindowCounter() *windowCounter {
	return &windowCounter{entries: map[string]*windowEntry{}}
}

// hit 计数并返回是否放行与剩余等待。
func (c *windowCounter) hit(key string, limit int, window time.Duration) (bool, time.Duration) {
	if limit <= 0 {
		return true, 0
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || now.After(entry.resetAt) {
		entry = &windowEntry{resetAt: now.Add(window)}
		c.entries[key] = entry
	}
	entry.count++
	if len(c.entries) > 10000 {
		for k, v := range c.entries {
			if now.After(v.resetAt) {
				delete(c.entries, k)
			}
		}
	}
	if entry.count > limit {
		return false, time.Until(entry.resetAt)
	}
	return true, 0
}

// NewBootstrapService 构造引导面服务。
func NewBootstrapService(g *Gateway, cfg BootstrapConfig) *BootstrapService {
	if cfg.ApplyIPLimit <= 0 {
		cfg.ApplyIPLimit = 10
	}
	if cfg.ApplyDeviceLimit <= 0 {
		cfg.ApplyDeviceLimit = 3
	}
	if cfg.ReadIPLimit <= 0 {
		cfg.ReadIPLimit = 30
	}
	if cfg.IdempotencyTTL <= 0 {
		cfg.IdempotencyTTL = 15 * time.Minute
	}
	if cfg.TenantID == "" {
		cfg.TenantID = g.cfg.DefaultTenantID
	}
	return &BootstrapService{
		gateway:     g,
		cfg:         cfg,
		idempotency: map[string]bootstrapCacheEntry{},
		applyIP:     newWindowCounter(),
		applyDevice: newWindowCounter(),
		readIP:      newWindowCounter(),
	}
}

// ApplyRequest 是免认证申请请求。
type ApplyRequest struct {
	// IdempotencyKey 幂等键（重放返回同一申请）。
	IdempotencyKey string `json:"idempotencyKey"`
	// DeviceName 设备名（用于设备维限流与自动批准策略）。
	DeviceName string `json:"deviceName"`
	// Name 凭证用途名。
	Name string `json:"name"`
	// AllowedTools 申请的工具范围（空表示按分类默认）。
	AllowedTools []string `json:"allowedTools"`
	// AgentID 绑定智能体。
	AgentID string `json:"agentId"`
}

// ApplyResult 是申请结果。
type ApplyResult struct {
	OK        bool   `json:"ok"`
	RequestID string `json:"requestId,omitempty"`
	// ClaimToken 一次性领取令牌（用于后续 claim）。
	ClaimToken string `json:"claimToken,omitempty"`
	// Status 申请状态：approved / pending。
	Status string `json:"status,omitempty"`
	// Error 失败原因。
	Error string `json:"error,omitempty"`
	// RetryAfterSeconds 限流时的等待秒数。
	RetryAfterSeconds int `json:"retryAfterSeconds,omitempty"`
}

// Apply 处理一次申请。
//
// 顺序与既有实现一致：**先双维限流（防爆破枚举 idempotencyKey），后幂等命中**。
func (b *BootstrapService) Apply(ctx context.Context, req ApplyRequest, ip string) (ApplyResult, int) {
	keysApplyTotal.Inc()

	if ok, wait := b.applyIP.hit(ip, b.cfg.ApplyIPLimit, 10*time.Minute); !ok {
		keysApplyRateLimitedTotal.Inc()
		return ApplyResult{OK: false, Error: "rate_limit_exceeded", RetryAfterSeconds: int(wait.Seconds()) + 1}, http.StatusTooManyRequests
	}
	if req.DeviceName != "" {
		if ok, wait := b.applyDevice.hit(req.DeviceName, b.cfg.ApplyDeviceLimit, 10*time.Minute); !ok {
			keysApplyRateLimitedTotal.Inc()
			return ApplyResult{OK: false, Error: "rate_limit_exceeded", RetryAfterSeconds: int(wait.Seconds()) + 1}, http.StatusTooManyRequests
		}
	}

	idempotencyKey := strings.TrimSpace(req.IdempotencyKey)
	if idempotencyKey != "" {
		idempotencyKey = storeKey(ip, req.DeviceName) + "\x00" + idempotencyKey
	}
	if idempotencyKey != "" {
		b.mu.Lock()
		entry, ok := b.idempotency[idempotencyKey]
		b.mu.Unlock()
		if ok && time.Now().Before(entry.until) {
			keysApplyReplayTotal.Inc()
			return ApplyResult{
				OK:         true,
				RequestID:  stringField(entry.body, "requestId"),
				ClaimToken: stringField(entry.body, "claimToken"),
				Status:     stringField(entry.body, "status"),
			}, entry.status
		}
	}

	random, err := GenerateSecret()
	if err != nil {
		return ApplyResult{OK: false, Error: "token_generation_failed"}, http.StatusInternalServerError
	}
	claimToken := "clm_" + strings.TrimPrefix(random, KeyPrefix)
	requestID := "req_" + HashSecret(claimToken)[:16]
	spec := KeySpec{TenantID: b.cfg.TenantID, Name: req.Name, AgentID: req.AgentID,
		Scopes: []string{ScopeRead, ScopeExecute}, AllowedTools: req.AllowedTools}

	record := BootstrapRecord{
		Kind:           "apply",
		Token:          requestID,
		KeyID:          "",
		Status:         "pending",
		TenantID:       b.cfg.TenantID,
		Device:         req.DeviceName,
		IP:             ip,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
		ClaimTokenHash: HashSecret(claimToken),
		KeySpec:        &spec,
	}

	autoApprove := b.cfg.AutoApprove
	if autoApprove && len(b.cfg.AutoApproveDevices) > 0 {
		autoApprove = false
		for _, d := range b.cfg.AutoApproveDevices {
			if d == req.DeviceName {
				autoApprove = true
				break
			}
		}
	}

	result := ApplyResult{OK: true, RequestID: requestID, ClaimToken: claimToken, Status: "pending"}
	if autoApprove {
		key, secret, err := b.gateway.IssueKey(ctx, spec)
		if err != nil {
			return ApplyResult{OK: false, Error: "key_issue_failed"}, http.StatusInternalServerError
		}
		record.KeyID = key.ID
		record.Plaintext = secret
		record.Status = "approved"
		result.Status = "approved"
	}
	if err := b.gateway.Store().PutBootstrap(ctx, record); err != nil {
		return ApplyResult{OK: false, Error: "storage_failed"}, http.StatusInternalServerError
	}

	if idempotencyKey != "" {
		b.mu.Lock()
		b.idempotency[idempotencyKey] = bootstrapCacheEntry{
			status: http.StatusOK,
			body: map[string]any{
				"requestId":  requestID,
				"claimToken": claimToken,
				"status":     result.Status,
			},
			until: time.Now().Add(b.cfg.IdempotencyTTL),
		}
		b.mu.Unlock()
	}
	return result, http.StatusOK
}

// Status 返回申请状态（**不含明文**）。
func (b *BootstrapService) Status(ctx context.Context, requestID, ip string) (map[string]any, int) {
	keysStatusTotal.Inc()
	if ok, _ := b.readIP.hit(ip, b.cfg.ReadIPLimit, time.Minute); !ok {
		return map[string]any{"ok": false, "error": "rate_limit_exceeded"}, http.StatusTooManyRequests
	}
	record, err := b.gateway.Store().GetBootstrap(ctx, "apply", requestID)
	if err != nil {
		return map[string]any{"ok": false, "error": "storage_failed"}, http.StatusInternalServerError
	}
	if record == nil {
		return map[string]any{"ok": false, "error": "not_found"}, http.StatusNotFound
	}
	return map[string]any{
		"ok":        true,
		"requestId": record.Token,
		"status":    record.Status,
		"device":    record.Device,
		"createdAt": record.CreatedAt,
		"claimed":   record.Plaintext == "",
	}, http.StatusOK
}

// Claim 一次性领取明文凭证与后端绑定。
//
// 领取后立即清空存储的明文（**不缓存、不重放**）。
func (b *BootstrapService) Claim(ctx context.Context, requestID, claimToken, ip string) (map[string]any, int) {
	keysClaimTotal.Inc()
	if ok, _ := b.readIP.hit(ip, b.cfg.ReadIPLimit, time.Minute); !ok {
		return map[string]any{"ok": false, "error": "rate_limit_exceeded"}, http.StatusTooManyRequests
	}
	if requestID == "" || claimToken == "" {
		return map[string]any{"ok": false, "error": "requestId and claimToken are required"}, http.StatusBadRequest
	}
	record, err := b.gateway.Store().ClaimBootstrap(ctx, requestID, HashSecret(claimToken), time.Now())
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			return map[string]any{"ok": false, "error": "not_found"}, http.StatusNotFound
		case errors.Is(err, errClaimed):
			return map[string]any{"ok": false, "error": "already_claimed"}, http.StatusConflict
		case errors.Is(err, errClaimToken), errors.Is(err, errNotApproved):
			return map[string]any{"ok": false, "error": err.Error()}, http.StatusForbidden
		default:
			return map[string]any{"ok": false, "error": "storage_failed"}, http.StatusInternalServerError
		}
	}

	// 后端绑定：网关是统一入口，所有适配器都经同一数据面地址可达。
	bindings := map[string]string{}
	adapters, err := b.gateway.Store().ListAdapters(ctx, record.TenantID)
	if err == nil {
		for _, a := range adapters {
			if !a.Enabled {
				continue
			}
			bindings[a.Name] = "/mcp"
		}
	}
	return map[string]any{
		"ok":       true,
		"apiKey":   record.Plaintext,
		"keyId":    record.KeyID,
		"bindings": bindings,
	}, http.StatusOK
}

// ApproveApplication 人工批准一笔申请（管理员动作）。
func (b *BootstrapService) ApproveApplication(ctx context.Context, requestID, name string) (map[string]any, int) {
	return b.approveApplicationFor(ctx, requestID, name, nil)
}

func (b *BootstrapService) approveApplicationFor(ctx context.Context, requestID, name string, issuer *Identity) (map[string]any, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, err := b.gateway.Store().GetBootstrap(ctx, "apply", requestID)
	if err != nil {
		return map[string]any{"ok": false, "error": "storage_failed"}, http.StatusInternalServerError
	}
	if record == nil {
		return map[string]any{"ok": false, "error": "not_found"}, http.StatusNotFound
	}
	if record.Status != "pending" {
		return map[string]any{"ok": false, "error": "not_pending", "status": record.Status}, http.StatusConflict
	}
	spec := KeySpec{TenantID: record.TenantID, Scopes: []string{ScopeRead, ScopeExecute}}
	if record.KeySpec != nil {
		spec = *record.KeySpec
		spec.TenantID = record.TenantID
	}
	if name != "" {
		spec.Name = name
	}
	if issuer != nil && !issuer.Admin {
		_, scopeErr := delegateScopesOK(issuer, spec.Scopes)
		if scopeErr != nil || !delegationWithinIssuer(issuer, spec) {
			return map[string]any{"ok": false, "error": "delegation_escalation"}, http.StatusForbidden
		}
	}
	key, secret, err := b.gateway.IssueKey(ctx, spec)
	if err != nil {
		return map[string]any{"ok": false, "error": "key_issue_failed"}, http.StatusInternalServerError
	}
	record.KeyID = key.ID
	record.Plaintext = secret
	record.Status = "approved"
	record.UpdatedAt = time.Now()
	if err := b.gateway.Store().PutBootstrap(ctx, *record); err != nil {
		return map[string]any{"ok": false, "error": "storage_failed"}, http.StatusInternalServerError
	}
	return map[string]any{"ok": true, "requestId": requestID, "status": record.Status}, http.StatusOK
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// ClientIP 提取客户端 IP。
//
// ★ 2026-12-26（第九轮批判式审计轮 R9-4）★：**只在直接对端属于可信代理
//
//	网段时才信 `X-Forwarded-For`**。
//
//	根因：原实现**无条件**取 `X-Forwarded-For` 的第一跳
//	  ⇒ 而这个头是**客户端可任意伪造**的
//	  ⇒ ⇒ 引导面（**免认证**面）的「每 IP 申请上限」与「每 IP 读取上限」
//	    **完全可被绕过** ⇒ ⇒ 免认证的凭证申请面可以被无限打
//	    （实测 PROBE-R9-H：轮换 8 个伪造 IP ⇒ 8 次全部 200，
//	      而 `ApplyIPLimit=2` 对**同一个**伪造 IP 早已生效 ⇒ 限流根本没约束到）。
//
//	★ 为什么这条特别要紧：引导面是**免认证**面
//	  （`MCP_GATEWAY_BOOTSTRAP_ENABLED=true` 时 `POST /mcp/control/keys/apply`
//	    **不要任何令牌**）⇒ ⇒ 它的 IP 限流是**唯一的**滥用闸
//	  ⇒ ⇒ 闸被绕过 ⇒ 免认证面变成「无限制签发」。
//
//	★ 修法（★ 复用仓内**已有**的正确实现同款口径 ★）：
//	  · **直接对端**（`RemoteAddr`）落在**可信代理网段**内 ⇒ 才信 XFF
//	    （取第一跳，且必须是**合法 IP**）
//	  · 否则 ⇒ **回落到 `RemoteAddr`**（★ 绝不无条件信 XFF ★）
//	  · 与 `middleware.OriginMiddleware#resolveClientIP` **同款**
//	    （★ 仓内 `admin/auth.go` 的 `clientIPFromRequest` 也是同款口径 ★）
//
//	★ 为什么**不**直接复用 `middleware.ContextClientIP(ctx)`：
//	  MCP 网关的挂载点（`/mcp`）**不在**主链的中间件链内
//	  （`cmd/gateway/main.go` 的 `registerMCPGateway` 把 handler 挂到**另一个**
//	    `mux` ⇒ 而中间件链只包 `publicSurface`）⇒ ⇒ `ctx` 里**没有**
//	    `origin.client_ip` ⇒ ⇒ 必须**自带**判定。
//	  ⇒ ⇒ 判定逻辑与 `middleware` 的**同款**，但**各自实现**
//	    （★ 避免 `mcp` → `middleware` 的依赖方向问题 ★）。
//
//	★ 默认（未配置可信代理网段）＝**不信 XFF** ⇒ 所有人的限流计数落到
//	  **直接对端**（生产即 nginx 的 IP）⇒ ⇒ 「一个人输错会锁住所有人」
//	  ⇒ ⇒ **部署必须把 nginx 来源网段配进 `MCP_GATEWAY_TRUSTED_PROXY_CIDRS`**
//	    （★ 属配置变更、本轮不代改 ★）⇒ ★ 与 `admin/auth.go` 的既有口径
//	    **完全一致**（那边也是「不配 ⇒ 不信 XFF ⇒ 计数落到 nginx 的 IP」）。
func ClientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	remoteHost, _, err := splitHostPort(r.RemoteAddr)
	if err != nil {
		remoteHost = strings.TrimSpace(r.RemoteAddr)
	}
	// ★ 直接对端**不在**可信代理网段 ⇒ 不信任何转发头。
	if !trustedProxyPeer(remoteHost) {
		if remoteHost == "" {
			return "unknown"
		}
		return remoteHost
	}
	// ★ 直接对端可信 ⇒ 才认转发头。
	//
	// ★ 第十轮审计 ★：**不能**取 XFF 的第一跳。
	//   仓内 nginx 配置一律 `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for`
	//   ⇒ nginx **追加**它看到的真实对端 ⇒ XFF = "<客户端自己伪造的>, <真实客户端>"
	//   ⇒ 第一跳恰恰是**攻击者可控**的 ⇒ 轮换伪造值即可绕过引导面的每 IP 限流。
	//   ⇒ 右端是最近一跳可信代理追加的 ⇒ 客户端伪造的内容只会出现在更左侧。
	//
	// ★ 第十轮审计 R10-4 ★：**X-Real-IP 也**不能无条件优先采信。
	//   211 的真实 nginx 形态是：
	//     map $http_x_real_ip $ns_real_ip { default $http_x_real_ip; '' $remote_addr; }
	//     proxy_set_header X-Real-IP $ns_real_ip;
	//   ⇒ 客户端**自带** X-Real-IP 时 nginx **原样透传**（不覆盖）⇒ ⇒ X-Real-IP
	//     同样是**客户端可伪造**的 ⇒ ⇒ 优先采信它等于把绕过口子重新打开
	//     （实测 PROBE-R10-XREAL：真实客户端 203.0.113.9，伪造 6.6.6.6 ⇒ 采信 6.6.6.6）。
	//
	//   ⇒ ⇒ 判据改成「**该值必须与 XFF 链推导出的客户端 IP 一致**才采信」：
	//     · 先从 XFF **右端向左**推出可信的客户端 IP（不可伪造 ⇒ 链由代理追加）
	//     · X-Real-IP **合法**且**等于**该值 ⇒ 采信（两条独立通道互证）
	//     · X-Real-IP **合法**但**不等于** ⇒ 说明它与代理链矛盾 ⇒ **不采信**
	//       （★ 这正是「客户端自带 X-Real-IP」的情形 ⇒ 落回 XFF 推导值 ⇒ 不可伪造 ★）
	//     · 没有 XFF ⇒ X-Real-IP 也**不采信**（无对照 ⇒ 无法证明 ⇒ fail-closed）
	//
	//   ⇒ ⇒ 两条通道的**一致性**成为采信条件 ⇒ 单条通道被伪造时无法生效。
	//   （★ 与 `middleware.resolveClientIP` 的差异已登记：那边是「X-Real-IP 优先」，
	//     但它的调用方是**主网关**（有 `origin.client_ip` 中间件兜底）⇒ 口径不同 ★）
	//
	//   从 XFF **右端**向左找第一个**不在**可信代理网段里的合法 IP
	//   ⇒ 右端是最近一跳可信代理追加的 ⇒ 客户端伪造的内容只会出现在更左侧。
	chainClient := ""
	if fwd := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); fwd != "" {
		hops := strings.Split(fwd, ",")
		leftmostTrusted := ""
		allTrusted := true
		for i := len(hops) - 1; i >= 0; i-- {
			hop := strings.TrimSpace(hops[i])
			if net.ParseIP(hop) == nil {
				// 非法跳 ⇒ 链条不可信 ⇒ 停止向左追溯。
				allTrusted = false
				break
			}
			if !trustedProxyPeer(hop) {
				chainClient = hop
				break
			}
			leftmostTrusted = hop
		}
		// 整条链都是合法且可信的代理 ⇒ 取最左跳。
		if chainClient == "" && allTrusted && leftmostTrusted != "" {
			chainClient = leftmostTrusted
		}
	}
	// ★ X-Real-IP 只有在**与代理链推导值一致**时才采信（互证）。
	if chainClient != "" {
		if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); real != "" &&
			net.ParseIP(real) != nil && real == chainClient {
			return real
		}
		return chainClient
	}
	if remoteHost == "" {
		return "unknown"
	}
	return remoteHost
}

// trustedProxyPeer 判定「直接对端」是否属于**可信代理**网段。
//
// ★ 2026-12-26（第九轮批判式审计轮 R9-4）★：可信代理网段来自
//
//	`MCP_GATEWAY_TRUSTED_PROXY_CIDRS`（逗号分隔）⇒
//	· **未配置** ⇒ **无可信代理** ⇒ 一律不信 XFF（★ fail-closed ★）
//	· **配置了** ⇒ 只信落在这些网段里的直接对端
//	· 单条**非法** CIDR ⇒ **忽略该条**（其余照常生效）⇒ 一个坏条目
//	  不能毒化整张表（与 `middleware.ParseTrustedProxyCIDRs` 同款口径）
func trustedProxyPeer(remoteHost string) bool {
	if remoteHost == "" {
		return false
	}
	ip := net.ParseIP(remoteHost)
	if ip == nil {
		return false
	}
	for _, cidr := range trustedProxyCIDRs() {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// trustedProxyCIDRs 解析 `MCP_GATEWAY_TRUSTED_PROXY_CIDRS`（进程内缓存）。
var (
	trustedProxyOnce sync.Once
	trustedProxyNets []*net.IPNet
)

func trustedProxyCIDRs() []*net.IPNet {
	trustedProxyOnce.Do(func() {
		raw := strings.TrimSpace(os.Getenv(EnvTrustedProxyCIDRs))
		if raw == "" {
			return
		}
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			_, n, err := net.ParseCIDR(part)
			if err != nil {
				// ★ 坏条目**忽略**（其余照常生效）⇒ 一个坏条目不能毒化整张表。
				continue
			}
			trustedProxyNets = append(trustedProxyNets, n)
		}
	})
	return trustedProxyNets
}

// splitHostPort 把 `host:port` 拆成 host 与 port。
//
// ★ 2026-12-26（第九轮批判式审计轮 R9-6）★：**IPv6 形态**。
//
//	原实现用 `strings.LastIndex(addr, ":")` ⇒ 对 IPv6 的
//	`[::1]:8080` 会切出 host=`[::1]`（**带方括号**）
//	⇒ ⇒ `net.ParseIP("[::1]")` 恒 nil
//	⇒ ⇒ `trustedProxyPeer` 恒 false
//	⇒ ⇒ **可信代理网段里的 IPv6 对端永远不被采信**
//	⇒ ⇒ 即使运维把 `::1/128` 配进 `MCP_GATEWAY_TRUSTED_PROXY_CIDRS`
//	⇒ ⇒ 转发头**也不会**被采信 ⇒ 限流计数全部落到直接对端。
//
//	★ 修法：改用 `net.SplitHostPort`（★ 标准库自带 IPv6 括号处理 ★）
//	⇒ ⇒ `net.ParseIP` 能拿到裸 IP ⇒ CIDR 判定成立。
//	★ 保持既有语义：`net.SplitHostPort` 对**无端口**输入报错
//	⇒ ⇒ 调用方回落「原样当 host」⇒ 既有行为不变。
func splitHostPort(addr string) (string, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err == nil {
		return host, port, nil
	}
	// ★ 回落到旧语义：按最后一个 `:` 切（无端口时整串当 host）。
	idx := strings.LastIndex(addr, ":")
	if idx < 0 {
		return addr, "", fmt.Errorf("no port in %q", addr)
	}
	return addr[:idx], addr[idx+1:], nil
}
