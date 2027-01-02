package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config 是网关配置。
type Config struct {
	// Store 注册面持久化；为空时使用内存实现。
	Store Store
	// Ledger 凭证账本；为空时按 Store 自动构造本地账本。
	Ledger Ledger
	// SharedCredentialVerifier is the host application's authoritative API-key
	// verifier. When configured, data/control-plane authentication uses it in
	// preference to Ledger. SharedVerifier is a shorter compatibility alias.
	SharedCredentialVerifier SharedCredentialVerifier
	SharedVerifier           SharedCredentialVerifier
	// Audit 审计日志；为空时创建内存审计。
	Audit *AuditLog
	// Capability 能力路由器；为空时创建默认实现。
	Capability *CapabilityRouter
	// Limiter 限流器；为空时创建默认实现。
	Limiter *Limiter
	// Breaker 熔断器；为空时创建默认实现。
	Breaker *CircuitBreaker
	// Redactor 脱敏器；为空时创建默认实现。
	Redactor *Redactor
	// Upstream 上游客户端；为空时创建默认实现。
	Upstream *UpstreamClient
	// Logger 日志。
	Logger *slog.Logger
	// AdminToken 控制面管理令牌（留空则控制面不可用）。
	AdminToken string
	// DefaultTenantID 默认租户。
	DefaultTenantID string
	// DefaultRateLimitPerMin 每个 key 的默认每分钟上限（0 = 不限）。
	DefaultRateLimitPerMin int
	// ClassRateLimits 按工具类别的每分钟上限。
	ClassRateLimits map[ToolClass]int
	// ToolTimeout 上游调用默认超时。
	ToolTimeout time.Duration
	// MaxBodyBytes 请求体上限。
	MaxBodyBytes int64
	// AutoRegisterTools tools/list 时是否把发现的工具自动登记进注册面。
	AutoRegisterTools bool
	// ToolCacheTTL 上游工具清单缓存时长。
	ToolCacheTTL time.Duration
	// Bootstrap 密钥引导面（D2/D3）配置。
	Bootstrap BootstrapConfig
	// ControlScopeDisabled 关闭「业务 key 按 scope 访问控制面」。
	//
	// ★ 零值 = false ⇒ **能力默认开启**（新能力不需要额外配置即可用）。
	//   需要回退到「控制面只认管理令牌」的既有口径时，用环境变量
	//   MCP_GATEWAY_CONTROL_SCOPE=off（或构造 Config 时置 true）。
	ControlScopeDisabled bool
	// Now 时钟（测试可注入）。
	Now func() time.Time
	// LocalTools 是网关本地工具注册表（由网关自己执行，不经上游适配器）。
	//
	// ★ 零值 / nil ⇒ 没有任何本地工具 ⇒ 行为与引入本字段前完全一致。
	//   用途：把「网关自有的记忆能力」（按步取回明细 / 语义召回长期记忆）
	//   以 MCP 工具的形式暴露给 MCP 客户端 —— 现状 mcp 包的 tools/call
	//   只支持上游适配器，网关自有能力无法被列出、更无法被调用。
	LocalTools *LocalToolRegistry
}

// Gateway 是 MCP 网关。
type Gateway struct {
	cfg    Config
	store  Store
	ledger Ledger
	// sharedVerifier 保护 sharedVerifier / cfg.SharedCredentialVerifier /
	// cfg.SharedVerifier 三个来源字段的读写。
	//
	// ★ 2026-12-24（批判式审计轮 F-3）★：此前这三个字段**无锁**且
	//   `SetSharedCredentialVerifier(nil)` 只清了其中两个 ⇒
	//   「摘除共享 verifier」不生效（`cfg.SharedVerifier` 仍非 nil ⇒
	//   `sharedCredentialVerifier()` 仍返回旧 verifier ⇒ 摘除后数据面仍
	//   走共享认证路径）。既有审计 M-09 的功能侧修复。
	sharedVerifierMu sync.RWMutex
	sharedVerifier   SharedCredentialVerifier
	subjectAccess    func(context.Context, *SharedCredential) error
	audit            *AuditLog
	capability       *CapabilityRouter
	limiter          *Limiter
	concurrency      *ConcurrencyLimiter
	breaker          *CircuitBreaker
	redactor         *Redactor
	upstream         *UpstreamClient
	bootstrap        *BootstrapService
	// registrySync 联邦同步器（ADR 2026-11-27 §3；env 未启用时为 nil）。
	registrySync *RegistrySyncer
	logger       *slog.Logger
	now          func() time.Time
	startedAt    time.Time

	catalogMu sync.RWMutex
	catalog   map[string]*Tool

	// forwardOwnerMu 保护 forwardOwner（网关观测到的资源归属表）。
	//
	// ★ 2026-12-26（第三轮批判式审计轮 R3-14）★：转发面的**归属判定**
	//	不能信**上游自称的 URI**（上游可以声明别的适配器的命名空间
	//	⇒ 把读取请求单播到别的适配器 ⇒ 内容被跨适配器替换）。
	//	⇒ 归属只信本网关**自己观测到的清单**：`resources/list` /
	//	`prompts/list` 聚合时顺手记下「哪个适配器发布了哪个 URI」。
	forwardOwnerMu sync.RWMutex
	// forwardOwner 是 URI → 适配器名的归属表。
	//
	// ★ 作用域：按**租户**隔离（不同租户可能发布同名 URI）⇒
	//	键 = `<tenant>|<uri>`。
	//
	// ★ 2026-12-26（第三轮批判式审计轮 R3-15 收口）★：**有界**。
	//	这张表随 `resources/list` 的观测**只增不减** ⇒ 上游持续
	//	发布新 URI（或上游被停用后其 URI 仍留在表里）⇒ 长跑进程
	//	的内存**单调增长** ⇒ 属内存泄漏（与 `internal/paramledger`
	//	的 `maxEntries` 同一类问题、同一种修法）。
	//	⇒ 超过 `maxForwardOwnerEntries` 时按**插入序**淘汰最旧的
	//	（与 paramledger 的 FIFO 同口径 ⇒ 表内始终保留最近观测到的
	//	归属 ⇒ 刚拉过清单就立刻读 URI 的主路径不受影响）。
	forwardOwner map[string]string
	// forwardOwnerOrder 是 forwardOwner 的**插入序**（FIFO 淘汰用）。
	//
	// ★ 与 forwardOwner 同锁保护（forwardOwnerMu）⇒ 不会出现
	//	「map 已淘汰但 order 未同步」的半状态。
	forwardOwnerOrder []string

	toolCacheMu sync.Mutex
	toolCache   map[toolCacheKey]toolCacheEntry
	// Serialize registration existence checks with their writes so concurrent
	// register-only requests cannot turn a create into an unauthorized replacement.
	registrationMu sync.Mutex

	// passiveMu / passiveStates / lastPassiveSweep：被动 tools/call 的归类
	// 状态（2027-W01 R3），/health 的 last_passive_call 从这里读。
	passiveMu        sync.Mutex
	passiveStates    map[string]PassiveProbeState
	lastPassiveSweep time.Time
}

type toolCacheEntry struct {
	tools   []ToolView
	expires time.Time
}

// RegistrySyncStatus 返回联邦同步器状态（未启用时返回 nil）。
// 控制面 /mcp/control/registry/status 只读消费（ADR §4 D2b）。
func (g *Gateway) RegistrySyncStatus() *RegistrySyncStatus {
	if g.registrySync == nil {
		return nil
	}
	st := g.registrySync.Status()
	return &st
}

// RegistrySyncer 返回同步器实例（装配面用它启动 Run goroutine；未启用 nil）。
func (g *Gateway) RegistrySyncer() *RegistrySyncer {
	return g.registrySync
}

type toolCacheKey struct{ tenant, adapter, capability string }

// NewGateway 构造网关。
func NewGateway(cfg Config) (*Gateway, error) {
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.Ledger == nil {
		cfg.Ledger = NewLocalLedger(cfg.Store)
	}
	if cfg.Audit == nil {
		audit, err := NewAuditLog(200, "")
		if err != nil {
			return nil, err
		}
		cfg.Audit = audit
	}
	if cfg.Capability == nil {
		cfg.Capability = NewCapabilityRouter()
	}
	if cfg.Limiter == nil {
		cfg.Limiter = NewLimiter()
	}
	if cfg.Breaker == nil {
		cfg.Breaker = NewCircuitBreaker(5, 30*time.Second)
	}
	if cfg.Redactor == nil {
		cfg.Redactor = NewRedactor(true)
	}
	if cfg.Upstream == nil {
		cfg.Upstream = NewUpstreamClient(30 * time.Second)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.DefaultTenantID == "" {
		cfg.DefaultTenantID = "default"
	}
	if cfg.ToolTimeout <= 0 {
		cfg.ToolTimeout = 30 * time.Second
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.ToolCacheTTL <= 0 {
		cfg.ToolCacheTTL = 30 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ClassRateLimits == nil {
		cfg.ClassRateLimits = map[ToolClass]int{
			ClassRead:  120,
			ClassWrite: 30,
			ClassLLM:   10,
		}
	}

	// ★ 2026-12-24（批判式审计轮 F-3）★：构造期必须把**三个来源字段**
	//   归一，否则「别名来源」在构造路径与注入路径上语义不一致：
	//   `cfg.SharedVerifier` 非空但 `cfg.SharedCredentialVerifier` 为空时，
	//   构造后 `sharedCredentialVerifier()` 仍能读到别名（读侧会兜底），
	//   而 `SetSharedCredentialVerifier(nil)` 之后读侧又读不到 ⇒ 行为随
	//   调用顺序漂移。构造期统一：别名优先，其次正式字段。
	seedVerifier := cfg.SharedCredentialVerifier
	if seedVerifier == nil {
		seedVerifier = cfg.SharedVerifier
	}
	g := &Gateway{
		cfg:            cfg,
		store:          cfg.Store,
		ledger:         cfg.Ledger,
		sharedVerifier: seedVerifier,
		audit:          cfg.Audit,
		capability:     cfg.Capability,
		limiter:        cfg.Limiter,
		concurrency:    NewConcurrencyLimiter(),
		breaker:        cfg.Breaker,
		redactor:       cfg.Redactor,
		upstream:       cfg.Upstream,
		logger:         cfg.Logger,
		now:            cfg.Now,
		startedAt:      cfg.Now(),
		catalog:        map[string]*Tool{},
		forwardOwner:   map[string]string{},
		toolCache:      map[toolCacheKey]toolCacheEntry{},
	}
	g.bootstrap = NewBootstrapService(g, cfg.Bootstrap)
	// ★ 运行时长指标落一个初值：只声明不 Set ⇒ 它在 /metrics 上**恒为 0**
	//   （普通 Gauge 注册即存在、但永远不动 ⇒ 面板上是一条平的线；实测口径见
	//   mcp/metrics.go 的注释）⇒ internal/metricguard 门也会红。
	//   在这里落初值 ⇒ 进程一起来它就带上真实起点；之后由 control.go 的两个
	//   健康端点刷新（/healthz 是探针端点，部署里被周期性打 ⇒ 值不会长期陈旧）。
	uptimeSeconds.Set(float64(g.UptimeSeconds()))
	return g, nil
}

// SetSharedCredentialVerifier attaches the host application's API-key
// verifier after environment-based gateway construction. This keeps
// EnvConfig.Build and standalone cmd/mcp-gateway compatible while allowing
// cmd/gateway to inject its already-initialized verifier.
func (g *Gateway) SetSharedCredentialVerifier(verifier SharedCredentialVerifier) {
	if g == nil {
		return
	}
	g.sharedVerifierMu.Lock()
	defer g.sharedVerifierMu.Unlock()
	g.sharedVerifier = verifier
	g.cfg.SharedCredentialVerifier = verifier
	// ★ 2026-12-24（批判式审计轮 F-3）★：`cfg.SharedVerifier` 是
	//   `sharedCredentialVerifier()` 的第三个来源字段。此前只写前两个 ⇒
	//   `SetSharedCredentialVerifier(nil)` 之后 `cfg.SharedVerifier` 仍是旧
	//   verifier ⇒ 摘除不生效。三个来源字段必须**同进同退**。
	g.cfg.SharedVerifier = verifier
}

// SetSubjectAccess installs the host lookup before serving requests. The resolver
// receives an already verified identity and may only issue data-plane access.
func (g *Gateway) SetSubjectAccess(resolve func(context.Context, *SharedCredential) error) {
	g.subjectAccess = resolve
}

// Store 返回注册面（供控制面与测试使用）。
func (g *Gateway) Store() Store { return g.store }

// Audit 返回审计日志。
func (g *Gateway) Audit() *AuditLog { return g.audit }

// ---------------------------------------------------------------------------
// 数据面
// ---------------------------------------------------------------------------

// HandleMCP 是 MCP 数据面入口（JSON-RPC over HTTP）。
//
// 无状态约定：协议元数据随请求携带（`MCP-Protocol-Version` / `Mcp-Method` /
// `Mcp-Name`），路由不依赖 transport session。
func (g *Gateway) HandleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRPCError(w, http.StatusMethodNotAllowed, nil, Errorf(CodeInvalidRequest, "only POST is supported"))
		return
	}
	requestsTotal.Inc()
	// ── 请求级能力域（?capability=X）──
	//
	// 契约与既有 tools/mcp-gateway 的 gateway.js 逐字对齐：
	//   · 合法 ⇒ 计入 requests_by_capability，并把 X-MCP-Capability /
	//     X-MCP-Capability-Tools 注入上游（**覆盖**适配器默认能力域）；
	//   · 非法 ⇒ HTTP 400 + JSON-RPC -32602 + "Unknown capability: X. Valid: ..."。
	//
	// ★ 校验必须在计数**之前**：非法能力域不该污染 requests_by_capability
	//   （既有实现也是先判合法再计数）。
	capability := r.URL.Query().Get("capability")
	if capability != "" {
		if !ValidCapability(capability) {
			writeRPCError(w, http.StatusBadRequest, nil, Errorf(CodeInvalidParams,
				"Unknown capability: %s. Valid: %s", capability, strings.Join(ValidCapabilities(), ", ")))
			return
		}
		requestsByCapability.WithLabelValues(capability).Inc()
	}
	ctx := withCapability(r.Context(), capability)
	// ★ 2026-12-26（第七轮批判式审计轮 R7-11）★：**方法名指标不得用未校验的
	//	客户端头做 label**。
	//
	//	修复前：`requestsByMethod.WithLabelValues(method).Inc()` 用 `Mcp-Method`
	//	**请求头**直接当 label ⇒ 两个问题：
	//
	//	① **未认证即可无界撑爆基数**：计数发生在**鉴权之前**
	//	  （`authenticate()` 在本函数更下方）⇒ 不带任何 `Authorization` 头
	//	  就能发任意 `Mcp-Method` 值 ⇒ 每个新值在 Prometheus 里生成一条
	//	  **永久保留**的时间序列（counter 不会自动回收）
	//	  ⇒ 实测 PROBE-R7-BA：5 个未认证请求 ⇒ 5 条新 label 序列。
	//	② **口径反过来坏了**：计数只在**头**存在时发生，而标准 MCP 客户端
	//	  是**在 JSON-RPC body 的 `method` 字段**里带方法名的
	//	  ⇒ 实测 PROBE-R7-BB：3 次 body-only 的 `tools/list` ⇒ 计数 **0**
	//	  ⇒ 这条指标在**真实负载下恒为 0**，却在攻击者可控的输入下无界增长。
	//
	//	修法：改用 **body 里的 `req.Method`**（真实方法名，取值集合有界）
	//	  ⇒ ① 计数移到鉴权之后（未认证请求不产生指标）
	//	  ⇒ ② 真实流量的方法名终于被统计
	//	  ⇒ ③ label 取值集合由协议本身约束，不再是客户端自由文本。
	//
	//	★ 保留 `Mcp-Method` 头的读取（`method` 变量在下游用于
	//	  「头里带方法名 ⇒ 允许用头补 method」），只是**不再拿它当指标 label**。
	method := r.Header.Get("Mcp-Method")

	// 请求体上限：**显式拒绝**（413 + -32004，与既有 gateway.js:295 逐字一致）。
	//
	// ★ 此前用 LimitReader 静默截断 ⇒ 超限表现为「JSON 解析失败(-32700)」，
	//   把真因（体太大）掩盖成了客户端格式错误 ⇒ 既有客户端按 -32004 分支
	//   处理体超限，永远命中不到。
	body, err := io.ReadAll(io.LimitReader(r.Body, g.cfg.MaxBodyBytes+1))
	if err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, Errorf(CodeParseError, "read body: %s", err.Error()))
		return
	}
	if int64(len(body)) > g.cfg.MaxBodyBytes {
		writeRPCError(w, http.StatusRequestEntityTooLarge, nil, Errorf(CodePayloadTooLarge,
			"Request body exceeds the inspection limit (%d bytes)", g.cfg.MaxBodyBytes).
			WithData(map[string]any{"limit_bytes": g.cfg.MaxBodyBytes}))
		return
	}

	var req jsonrpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, Errorf(CodeParseError, "invalid JSON: %s", err.Error()))
		return
	}
	if req.Method == "" {
		req.Method = method
	}
	if req.Method == "" {
		writeRPCError(w, http.StatusBadRequest, req.ID, Errorf(CodeInvalidRequest, "method is required"))
		return
	}

	id, err := g.authenticate(ctx, r)
	if err != nil {
		g.audit.Record(AuditEvent{
			Kind:    AuditKindAuthz,
			Outcome: OutcomeDenied,
			Method:  req.Method,
			Reason:  "unauthorized",
		})
		// ★ 凭证「失效/吊销」⇒ 401 + **-32001**（既有 bindings.js 逐字一致）；
		//   凭证「不存在/未知」⇒ 401 + -32600（既有对此不产生 JSON-RPC 错误，
		//   交由上游 401 ⇒ 本实现沿用标准段，不去占用既有自定义码）。
		if errors.Is(err, ErrCredentialInactive) {
			writeRPCError(w, http.StatusUnauthorized, req.ID,
				Errorf(CodeBindingDenied, "API key is inactive or revoked"))
			return
		}
		writeRPCError(w, http.StatusUnauthorized, req.ID, Errorf(CodeInvalidRequest, "unauthorized"))
		return
	}
	g.touchKey(ctx, id)

	// ★ R7-11：方法名指标改用 **body 里的 `req.Method`**（见上方注释）。
	//   放在鉴权之后 ⇒ 未认证请求不产生指标（防基数被无界撑爆）。
	if req.Method != "" {
		requestsByMethod.WithLabelValues(metricMethodLabel(req.Method)).Inc()
	}

	// ★ 2026-12-26（第七轮批判式审计轮 R7-9）★：**notification 不回响应**。
	//
	//	JSON-RPC 2.0 §4.1：「Notifications are not confirmable by definition...
	//	the Server **MUST NOT** reply to a Notification」（含 batch 内的）。
	//	判定＝请求**没有 `id`**（`jsonrpcRequest.ID` 为空）。
	//
	//	修复前的三个问题：
	//
	//	① **回响应**：带 id 与不带 id 得到**同样的 200 + 响应体**
	//	  ⇒ 违反 MUST NOT。
	//	② **审计环被污染**：`notifications/initialized`（MCP 握手的**标准最后一步**，
	//	  每个客户端每次 `initialize` 都会发）被当成普通方法派发
	//	  ⇒ 落到 default 分支 ⇒ 记一条 `kind=call outcome=denied`
	//	  ⇒ 而 `AnalysisReport.Calls` / `SuccessRate` 只按 `AuditKindCall` 累加
	//	  ⇒ 实测 PROBE-R7-AH：一次正常工具调用 + 一条 `notifications/initialized`
	//	  ⇒ `success_rate` 从 `1` **掉到 `0.5`** ⇒ 真实成功率被协议噪声腰斩。
	//	③ 客户端拿不到「握手成功」的信号。
	//
	//	★ 口径（fail-closed 但不丢功能）：
	//	· 请求**无 `id`** ⇒ 是 notification ⇒ **不写任何响应体**（HTTP 200 + 空 body）
	//	  ⇒ 符合 MUST NOT。
	//	· **仍然执行**（副作用照常发生）⇒ HTTP 传输层没有别的通知通道，
	//	  丢弃执行会让 MCP 客户端的 `initialize` 握手失效。
	//	· **不记 `AuditKindCall` 审计事件** ⇒ 协议噪声不进调用分析口径
	//	  ⇒ 改记 `AuditKindSystem`（协议层事件）⇒ 既留痕又不污染成功率。
	isNotification := len(req.ID) == 0
	// ★ 2026-12-26（第七轮批判式审计轮 R7-13）★：**notification 标记要传进 ctx**。
	//
	//	根因：R7-9 把「notification ⇒ 不回响应体」放在 `dispatch` **之后**
	//	⇒ 而 `handleToolsCall` / `handleForward` / `handleLocalTool`
	//	**内部**各自记了一条 `AuditKindCall`
	//	⇒ ⇒ 「notification 不记 `AuditKindCall`」的承诺**只覆盖了 default 分支**
	//	⇒ ⇒ 一条 **notification 形态的 `tools/call`**（无 `id`）
	//	⇒   仍然记一条 `AuditKindCall`
	//	⇒ ⇒ `AnalysisReport.Calls` / `SuccessRate`（只按 `AuditKindCall` 累加）
	//	⇒   仍被协议噪声污染 ⇒ ⇒ **R7-9 的洞只堵了三分之二**
	//	（这正是前六轮反复出现的「**修复只覆盖了一个面**」）。
	//
	//	实测 PROBE-R7-X：一次正常 `tools/call` ＋ 一条 **notification 形态**的
	//	`tools/call` ⇒ 审计环 `kind=call` **2 条**（应为 1 条）
	//	⇒ `SuccessRate` 被腰斩成 0.5。
	//
	//	修法：把「本次是 notification」写进 ctx ⇒ 所有**内层**记
	//	`AuditKindCall` 的地方都改成记 `AuditKindProtocol`
	//	⇒ ⇒ 一处开关，**三个面**（工具调用／本地工具／转发）**同口径**。
	if isNotification {
		ctx = withNotification(ctx)
	}
	started := time.Now()
	result, rpcErr, status := g.dispatch(ctx, id, r, req)
	if isNotification {
		// notification ⇒ 只留痕，**不回响应体**。
		g.audit.Record(AuditEvent{
			Kind:      AuditKindProtocol,
			Outcome:   OutcomeAllowed,
			Method:    req.Method,
			Reason:    "notification",
			LatencyMS: time.Since(started).Milliseconds(),
		})
		w.WriteHeader(http.StatusOK)
		return
	}
	if rpcErr != nil {
		outcome := OutcomeDenied
		if rpcErr.Code == CodeUpstreamError || status >= http.StatusInternalServerError {
			outcome = OutcomeError
		}
		event := AuditEvent{
			// ★ R7-13：notification 形态 ⇒ 记 protocol（不进调用分析口径）。
			Kind:      callAuditKind(ctx),
			Outcome:   outcome,
			Method:    req.Method,
			Reason:    rpcErr.Message,
			Status:    status,
			LatencyMS: time.Since(started).Milliseconds(),
		}
		if req.Method == "tools/call" {
			var params struct {
				Name string `json:"name"`
			}
			if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) == nil {
				if params.Name == "" {
					params.Name = r.Header.Get("Mcp-Name")
				}
				event.Tool = params.Name
				if local, ok := g.localTool(params.Name); ok {
					localTool := local.asTool(id.TenantID)
					event = auditEventForLocalTool(id, localTool, event)
				} else if tool, adapter, resolveErr := g.resolveTool(ctx, id.TenantID, params.Name); resolveErr == nil {
					event = auditEventForTool(ctx, id, adapter, tool, event)
				}
			}
		}
		g.audit.Record(auditEventForIdentity(id, event))
		writeRPCErrorWithHeaders(w, status, req.ID, rpcErr, errorHeaders(rpcErr))
		return
	}
	writeRPCResult(w, http.StatusOK, req.ID, result)
}

// dispatch 把 JSON-RPC 方法分发到具体处理器。
func (g *Gateway) dispatch(ctx context.Context, id *Identity, r *http.Request, req jsonrpcRequest) (json.RawMessage, *RPCError, int) {
	switch req.Method {
	case "initialize":
		return g.handleInitialize(), nil, http.StatusOK
	case "ping":
		return json.RawMessage(`{}`), nil, http.StatusOK
	case "tools/list":
		return g.handleToolsList(ctx, id, r)
	case "tools/call":
		return g.handleToolsCall(ctx, id, r, req)
	case "resources/list", "resources/read", "prompts/list":
		return g.handleForward(ctx, id, req)
	default:
		return nil, Errorf(CodeMethodNotFound, "method %q not supported", req.Method), http.StatusOK
	}
}

func (g *Gateway) handleInitialize() json.RawMessage {
	payload := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": true},
			"resources": map[string]any{"subscribe": false, "listChanged": true},
			"prompts":   map[string]any{"listChanged": true},
			// 无状态路由：网关不签发 transport session。
			"logging": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    "llm-gateway-go mcp-gateway",
			"version": Version,
		},
	}
	raw, _ := json.Marshal(payload)
	return raw
}

// handleToolsList 聚合所有适配器的工具清单，并按身份过滤。
func (g *Gateway) handleToolsList(ctx context.Context, id *Identity, r *http.Request) (json.RawMessage, *RPCError, int) {
	group := r.URL.Query().Get("group")
	adapters, err := g.store.ListAdapters(ctx, id.TenantID)
	if err != nil {
		return nil, Errorf(CodeInternalError, "list adapters: %s", err.Error()), http.StatusInternalServerError
	}
	// ★ 2026-12-26（第六轮批判式审计轮 R6-3）★：清单面也要**同名去重**。
	//
	//	根因：第五轮（R5-2）的 `effectiveAdapters` 去重**只落在**
	//	`handleForward` 一处 ⇒ `tools/list` **整个路径**仍按**可见性**
	//	遍历适配器 ⇒ **共享**适配器（owner 为空）与**租户自有**同名适配器
	//	**同时**被列出 ⇒ 客户端在清单里看到**两个同名条目**
	//	（实测 PROBE-R6-H：`memora__a_tool` 出现两次，
	//	  `_meta.capability` 一个 `"memory"` 一个 `""`）
	//	⇒ ⇒ **发现面与数据面口径分裂**：数据面已按 `GetAdapter`
	//	  口径「一个名字对应一个实例」，发现面却给出两个实例
	//	  ⇒ 客户端按清单做的判定（选哪个、调谁）**分不清**。
	//
	//	★ 修法：清单面**同款**去重（租户自有遮蔽同名共享）
	//	  ⇒ 一个名字在租户内**唯一对应一个实例**
	//	  ⇒ 发现面与数据面、转发面**三处同口径**。
	adapters = effectiveAdapters(adapters, id.TenantID)
	views := make([]ToolView, 0, 32)
	// ★ 网关本地工具也要出现在清单里 —— 否则客户端根本不知道有这条路可走。
	//	group 过滤与上游分支同一口径（审计轮修复：本地分支原本无条件全列）。
	views = append(views, g.localToolViews(ctx, id, group)...)
	for _, a := range adapters {
		if !a.Enabled {
			continue
		}
		if !serviceVisible(&a, id) {
			continue
		}
		if !keyAllowsAdapter(g.keyOf(id), a.Name) {
			continue
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：绑定开关此前只在 tools/call
		//   生效，tools/list（发现面）漏判 ⇒ 被 key 显式禁用的适配器，其工具
		//   仍出现在目录里（实测：bindings{memora:false} 的 key 仍能列出
		//   memora 的工具）⇒ 「禁用」在发现面失效、调用面才拦 ⇒ 客户端能
		//   看到并尝试调用一个按策略禁用的后端。发现面与调用面必须同口径。
		if !bindingEnabled(g.keyOf(id), a.Name) {
			continue
		}
		for _, tv := range g.adapterTools(ctx, a) {
			meta, err := g.lookupTool(ctx, id.TenantID, tv.Name)
			if err != nil {
				continue
			}
			if group != "" && (meta == nil || meta.Group != group) {
				continue
			}
			if !g.visibleTo(ctx, id, tv, meta) {
				continue
			}
			views = append(views, tv)
		}
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	// ★ 2026-12-26（第五轮批判式审计轮 R5-6）★：**清单面也要脱敏**。
	//
	//	修复前：整个 `handleToolsList` **没有任何**脱敏调用
	//	⇒ 上游**自己声明**的 `description` 原样回给客户端
	//	⇒ 而转发面（R-F1）与工具调用面（M-05）**都**脱敏了
	//	⇒ ⇒ 同一个上游的同一份描述，**走清单面就漏、走调用面不漏**
	//	⇒ 面与面口径分裂。
	//
	//	实测 PROBE-R5-D3：上游声明
	//	`description="reach user@example.com now"` ⇒ 客户端原样收到。
	//
	//	★ 口径：清单面是**发现面** ⇒ 上游的描述文本是**不可信输入**
	//	  ⇒ 与成功出参同口径脱敏（结构化 ⇒ 键名与结构不动）。
	//	★ 脱敏失败 ⇒ 不返回未脱敏的清单（fail-closed，与 `maskForwardResult`
	//	  同口径）⇒ 宁可让客户端看不到清单，也不给明文。
	//
	// ★ 2026-12-26（第十一轮批判式审计轮 R11-1 / R11-3）★：**不能**再
	//   把**整份 payload**交给值级 `MaskJSONResult`。
	//
	//	根因：值级脱敏器**按设计**就改写**键名**（载荷里键名带邮箱说明
	//	  那**就是**一条邮箱）⇒ 对**数据载荷**是对的，但对**发现面**是错的
	//	  ⇒ ⇒ 实测**两条**契约破坏：
	//
	//	  ① **工具名被改写**（★ 最严重 ★）：上游的工具名若带邮箱形状
	//	    ⇒ 清单里回出 `"name":"[REDACTED_EMAIL]"`
	//	    ⇒ ⇒ 客户端**照着清单调** ⇒ 网关收到的是**改过的名字**
	//	    ⇒ ⇒ `tools/call` 返回 **404 not found**
	//	    ⇒ ⇒ 而用**上游原始名**调却**调得通**（实测 PROBE-R11-NAME）
	//	    ⇒ ⇒ **清单与调用两面口径分裂** ⇒ ⇒ 客户端**无法调用**
	//	    ⇒ ⇒ 工具名是**调用契约**，不是内容。
	//	  ② **schema 的契约位被改写**：属性名 / `required` / `enum` /
	//	    数字字面量 ⇒ 已在 `adapterTools` 里用**结构感知**脱敏器处理过
	//	    ⇒ ⇒ 但**整份 payload 再过一次值级脱敏器** ⇒ ⇒ **又被改回来**。
	//
	//	★ 修法：**逐字段**脱敏 ⇒ 只有**自由文本取值位**过脱敏器
	//	  ⇒ ⇒ 契约位（工具名 / `_meta` 的键与值 / schema）**逐字节保真**
	//	  ⇒ ⇒ 与控制面（`maskToolForControl`）**同一口径**
	//	  ⇒ ⇒ 数据面与控制面**不可能**再分裂。
	payload := map[string]any{"tools": maskToolViewsForDataPlane(views, g.redactor)}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, Errorf(CodeInternalError, "marshal tools list: %s", err.Error()), http.StatusInternalServerError
	}
	if g.redactor != nil {
		// ★ fail-closed：清单**必须**是合法 JSON ⇒ 不可解析 ⇒ 不交出清单。
		var probe map[string]any
		if err := decodeJSONUseNumber(raw, &probe); err != nil {
			return nil, Errorf(CodeInternalError, "mask tools list failed"), http.StatusInternalServerError
		}
	}
	return raw, nil, http.StatusOK
}

// maskToolViewsForDataPlane 给数据面**清单面**的工具视图逐字段脱敏。
//
// ★ 2026-12-26（第十一轮批判式审计轮 R11-1 / R11-3）★：**逐字段**脱敏。
//
//	根因：此前把**整份 payload**交给值级 `MaskJSONResult` ⇒ ⇒ 值级脱敏器
//	  **按设计**改写**键名** ⇒ ⇒ 发现面的**契约位**被改写：
//	  · **工具名**（调用契约）⇒ 客户端照清单调 ⇒ **404**
//	  · **schema 的属性名 / `required` / `enum` / 数字字面量**
//	    ⇒ 客户端按 schema 生成的入参**对不上**
//
//	★ 口径：**只有自由文本取值位过脱敏器**
//	  · `Description`（上游自述）⇒ 遮
//	  · `InputSchema` ⇒ 走**结构感知**脱敏（`maskToolSchema`，
//	    已在 `adapterTools` 里做过 ⇒ 这里**原样保留**）
//	  · `Annotations`（上游自述的注解，含 `title` 等自由文本）⇒ 遮
//	    （★ 键名是**契约**（`readOnlyHint` / `destructiveHint` …）⇒ 原样 ★）
//	  · `Name` / `Meta`（工具名与 `_meta`）⇒ **原样**
//	    （★ 契约位 ⇒ 脱敏会破坏调用 ★）
func maskToolViewsForDataPlane(views []ToolView, r *Redactor) []ToolView {
	if r == nil || len(views) == 0 {
		return views
	}
	out := make([]ToolView, 0, len(views))
	for _, v := range views {
		masked := v
		masked.Description = r.Mask(v.Description)
		masked.Annotations = maskAnnotationsForDataPlane(v.Annotations, r)
		masked.Meta = maskToolMetaForDataPlane(v.Meta, r)
		out = append(out, masked)
	}
	return out
}

// maskToolMetaForDataPlane 给 `_meta` 套一层**契约保真**的脱敏。
//
// ★ 2026-12-26（第十二轮批判式审计轮 R12-3）★：R11-1 把 `_meta`
//
//	  整块改成「**原样**」⇒ ⇒ **引入了一处泄漏回归**。
//
//		根因：R11-1 的修法把「整份 payload 过值级脱敏器」换成「逐字段脱敏」
//		  ⇒ `_meta` 被列为「**契约位**」⇒ 整块**原样**回出
//		  ⇒ ⇒ 而 `_meta.raw_name` 是**上游原始工具名**
//		  ⇒ ⇒ **上游自述的自由文本** ⇒ ⇒ **明文回出**。
//
//		实测 PROBE-R12-E：上游工具名＝`memora__r11probe@example.com`
//		  ⇒ `_meta.raw_name` 回出 `r11probe@example.com`（**明文**）
//		  ⇒ ⇒ 而**修前**（整份 payload 过值级脱敏器）它是**被遮**的
//		  ⇒ ⇒ 这是一处**回归**：修复引入的新泄漏。
//
//		★ 口径（R11-1 的判据**本身**是对的，只是**执行**漏了一个字段）：
//		  · `_meta` 的**键名**（`adapter` / `capability` / `raw_name` / `group` …）
//		    ⇒ **契约** ⇒ 原样
//		  · `_meta` 的**值**：
//		    · `adapter` / `capability` / `group` / `scope` / `sensitivity`
//		      ⇒ **结构化治理元数据** ⇒ 原样（遮了破坏分析口径）
//		    · `raw_name` ⇒ **上游自述的自由文本** ⇒ **该遮**
//		      （★ 但它是**路由用**的名字 ⇒ `ToolRawName` 仍按原名取
//		        ⇒ 内部路由**不受影响**；被遮的只是**回给客户端的那一份** ★）
//
//		★ 为什么「遮 `_meta.raw_name`」不破坏客户端：
//		  客户端调工具用的是**暴露名**（`name` 字段＝`<adapter>__<tool>`）
//		  ⇒ `_meta.raw_name` 只是**上游原始名**的**附加信息**
//		  ⇒ ⇒ 遮它不改变任何**调用契约**。
func maskToolMetaForDataPlane(meta map[string]any, r *Redactor) map[string]any {
	if r == nil || len(meta) == 0 {
		return meta
	}
	out := make(map[string]any, len(meta))
	for k, v := range meta {
		switch k {
		case "raw_name":
			// ★ 上游自述的自由文本 ⇒ 该遮（★ 修前被遮 ⇒ 不算回归 ★）。
			if s, ok := v.(string); ok {
				out[k] = r.Mask(s)
				continue
			}
			out[k] = v
		default:
			// ★ 结构化治理元数据 ⇒ 原样（遮了破坏分析口径）。
			out[k] = v
		}
	}
	return out
}

// maskAnnotationsForDataPlane 给上游自述的 MCP 注解套一层脱敏。
//
// ★ 2026-12-26（第十一轮批判式审计轮 R11-3）★：**只改值，不改键名**。
//
//	注解的**键名**是**契约**（`readOnlyHint` / `destructiveHint` /
//	  `idempotentHint` / `openWorldHint` / `title`）⇒ ⇒ 原样保留
//	  ⇒ ⇒ 客户端按注解分支**不受影响**。
//	而注解的**值**里可能带上游自述的自由文本
//	  （★ 实测 PROBE-R11-META：`annotations.title = "T 56551681@qq.com"`
//	    ⇒ 原样回出 ⇒ 与同一响应体里**已被遮**的 `description` 口径分裂 ★）
//	  ⇒ ⇒ 值过脱敏器。
func maskAnnotationsForDataPlane(ann map[string]any, r *Redactor) map[string]any {
	if r == nil || len(ann) == 0 {
		return ann
	}
	out := make(map[string]any, len(ann))
	for k, v := range ann {
		out[k] = maskAnnotationValue(v, r)
	}
	return out
}

// maskAnnotationValue 递归脱敏注解里的**值**（键名原样）。
func maskAnnotationValue(value any, r *Redactor) any {
	switch v := value.(type) {
	case string:
		return r.Mask(v)
	case map[string]any:
		return maskAnnotationsForDataPlane(v, r)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = maskAnnotationValue(item, r)
		}
		return out
	default:
		// 数字 / 布尔 / nil ⇒ **契约位** ⇒ 原样（与 schema 的数字字面量同口径）。
		return value
	}
}

// lookupTool 取工具元数据，并处理「同名工具已被别的租户私有化」的情形：
// 若该名在别的租户下已被注册（可见性为 private/team），对当前租户按未登记
// 处理会把它泄露出去，因此这种情况直接视为「不可见」。
func (g *Gateway) lookupTool(ctx context.Context, tenantID, name string) (*Tool, error) {
	meta, err := g.store.GetTool(ctx, tenantID, name)
	if err != nil {
		return nil, err
	}
	if meta != nil {
		return meta, nil
	}
	other, err := g.store.GetToolAnyTenant(ctx, name)
	if err != nil {
		return nil, err
	}
	if other != nil {
		// 名已被别的租户占用：标记为不可见（调用方按 meta==nil 且 hidden 处理）。
		return &Tool{Name: name, Visibility: VisibilityPrivate, TenantID: other.TenantID, Enabled: false}, nil
	}
	return nil, nil
}

// visibleTo 判断工具是否对该身份可见且被允许。
//
// meta 是工具在注册面里的元数据（可能为 nil：未显式登记的工具按公共读工具
// 处理，但仍受 key 的允许表与适配器白名单约束）。
func (g *Gateway) visibleTo(ctx context.Context, id *Identity, tv ToolView, meta *Tool) bool {
	if !id.HasScope(ScopeRead) && !id.HasScope(ScopeExecute) {
		return false
	}
	if meta != nil {
		if !meta.Enabled {
			return false
		}
		if !toolVisible(meta, id) {
			return false
		}
		if !keyAllowsToolWithKernel(ctx, g.keyOf(id), meta.Name) {
			return false
		}
	}
	return true
}

// keyOf 从身份还原 key 视图（远端账本下 Record 同样提供允许表）。
func (g *Gateway) keyOf(id *Identity) *Key {
	if id == nil {
		return nil
	}
	if id.Admin {
		// The control/admin token has no ledger Record by design. Project it to
		// an unrestricted key view so data-plane allowlist and binding helpers do
		// not mistake the global operator for a missing credential.
		return &Key{ID: id.KeyID, TenantID: id.TenantID, Scopes: id.Scopes}
	}
	if id.Record == nil {
		return nil
	}
	return &Key{
		ID:               id.Record.ID,
		TenantID:         id.Record.TenantID,
		OrgID:            id.Record.OrgID,
		UserID:           id.Record.UserID,
		AgentID:          id.Record.AgentID,
		Scopes:           id.Record.Scopes,
		AllowedTools:     id.Record.AllowedTools,
		DeniedTools:      id.Record.DeniedTools,
		AllowedAdapters:  id.Record.AllowedAdapters,
		Bindings:         id.Record.Bindings,
		ToolAllowEnforce: id.Record.Enforce,
		ExpiresAt:        id.Record.ExpiresAt,
	}
}

// handleToolsCall 执行一次工具调用（治理链在此汇聚）。
func (g *Gateway) handleToolsCall(ctx context.Context, id *Identity, r *http.Request, req jsonrpcRequest) (json.RawMessage, *RPCError, int) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, Errorf(CodeInvalidParams, "invalid params: %s", err.Error()), http.StatusOK
		}
	}
	if params.Name == "" {
		params.Name = r.Header.Get("Mcp-Name")
	}
	if params.Name == "" {
		return nil, Errorf(CodeInvalidParams, "tool name is required"), http.StatusOK
	}

	// mcp_call_id（ADR 2026-11-27 §6 D4）：本次调用的关联键，贯穿审计事件
	// （AuditEvent.RequestID）与 llm_gateway 出站头（X-MCP-Call-ID）。
	callID := newCallID()

	args, err := decodeArgs(params.Arguments)
	if err != nil {
		return nil, RPCErrorOf(err), http.StatusOK
	}

	// ── 网关本地工具（由网关自己执行，不经上游适配器）──
	// ★ 必须放在 resolveTool **之前**：本地工具没有 Adapter 记录，
	//   resolveTool 对没有适配器的工具直接 ErrNotFound。
	if lt, ok := g.localTool(params.Name); ok {
		return g.handleLocalToolCall(ctx, id, r, lt, args)
	}

	tool, adapter, err := g.resolveTool(ctx, id.TenantID, params.Name)
	if err != nil {
		return nil, RPCErrorOf(err), http.StatusNotFound
	}
	if !adapter.Enabled || tool != nil && !tool.Enabled {
		return nil, Errorf(CodeToolNotAllowed, "tool or backend is disabled"), http.StatusForbidden
	}
	if !serviceVisible(&adapter, id) {
		authzDeniedTotal.WithLabelValues("service_visibility").Inc()
		g.auditToolDeniedForTool(ctx, id, adapter, tool, toolNameOf(tool, params.Name), "service_visibility")
		return nil, Errorf(CodeToolNotAllowed, "service is not visible to this principal"), http.StatusForbidden
	}

	// ── 授权链（顺序固定，便于验收与审计）──
	if !id.HasScope(ScopeExecute) {
		authzDeniedTotal.WithLabelValues("scope").Inc()
		return nil, Errorf(CodeToolNotAllowed, "missing scope %s", ScopeExecute), http.StatusForbidden
	}
	if meta := tool; meta != nil {
		if !toolVisible(meta, id) {
			authzDeniedTotal.WithLabelValues("visibility").Inc()
			g.auditToolDeniedForTool(ctx, id, adapter, meta, meta.Name, "visibility")
			return nil, Errorf(CodeToolNotAllowed, "tool is not visible to this principal"), http.StatusForbidden
		}
		// ★ 遗留旧名计数器：既有 tool-allow.js 每次判定都记 checks_total，
		//   拒绝记 denied_total，**空允许表（执法跳过）记 not_enforced_total**
		//   ⇒ 运维靠第三个数就能判断「收口根本没生效」。
		toolAllowChecksTotal.Inc()
		if k := g.keyOf(id); k != nil && len(k.AllowedTools) == 0 && len(k.DeniedTools) == 0 {
			toolAllowNotEnforcedTotal.Inc()
		}
		if !keyAllowsToolWithKernel(ctx, g.keyOf(id), meta.Name) {
			authzDeniedTotal.WithLabelValues("tool_allow").Inc()
			toolAllowResultTotal.WithLabelValues("denied").Inc()
			toolAllowDeniedTotal.Inc() // 遗留旧名计数器
			g.auditToolDeniedForTool(ctx, id, adapter, meta, meta.Name, "tool_allow")
			return nil, Errorf(CodeToolNotAllowed, "tool is not in the allowed list"), http.StatusForbidden
		}
	}
	bindingsChecksTotal.Inc() // 遗留旧名计数器（既有 bindings.js 同名）
	if !keyAllowsAdapter(g.keyOf(id), adapter.Name) {
		authzDeniedTotal.WithLabelValues("adapter_allow").Inc()
		g.auditToolDeniedForTool(ctx, id, adapter, tool, toolNameOf(tool, params.Name), "adapter_allow")
		return nil, Errorf(CodeToolNotAllowed, "backend %q is not in the allowed list for this credential", adapter.Name), http.StatusForbidden
	}
	if !bindingEnabled(g.keyOf(id), adapter.Name) {
		bindingsResultTotal.WithLabelValues("denied").Inc()
		bindingsDeniedTotal.Inc() // 遗留旧名计数器
		g.auditToolDeniedForTool(ctx, id, adapter, tool, toolNameOf(tool, params.Name), "binding_disabled")
		return nil, Errorf(CodeBindingDenied, "backend %q is disabled for this credential", adapter.Name), http.StatusForbidden
	}
	bindingsResultTotal.WithLabelValues("allowed").Inc()
	toolAllowResultTotal.WithLabelValues("allowed").Inc()

	// ── 敏感度审批 ──
	if tool != nil && (tool.RequireApproval || tool.Sensitivity == SensitivityHigh) {
		if err := g.checkApproval(r, id, tool); err != nil {
			approvalsRequiredTotal.Inc()
			g.auditToolDeniedForTool(ctx, id, adapter, tool, params.Name, "approval_required")
			// ★ 审批缺失有专属码（-32007，新增、既有未使用）⇒ 不再借用
			//   -32003（既有语义是 tool-allow 拒绝）：审批闸与允许表闸是
			//   两件事，客户端要能分开分支。
			return nil, Errorf(CodeApprovalRequired, "%s", err.Error()), http.StatusForbidden
		}
	}

	// ── 参数校验 ──
	if tool != nil {
		if err := validateParams(tool, args); err != nil {
			authzDeniedTotal.WithLabelValues("params").Inc()
			g.auditToolDeniedForTool(ctx, id, adapter, tool, params.Name, "invalid_params")
			return nil, RPCErrorOf(err), http.StatusForbidden
		}
	}

	// ── 限流 ──
	limit := g.rateLimitFor(tool)
	if ok, wait := g.limiter.Allow("key:"+id.KeyID+":class:"+string(classOf(tool)), limit); !ok {
		rateLimitedTotal.Inc()
		retryMS := retryAfterMillis(wait)
		g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
			Kind:    AuditKindRate,
			Outcome: OutcomeDenied,
			Tool:    params.Name,
			Adapter: adapter.Name,
			Reason:  "rate_limited",
			Detail:  map[string]any{"limit_per_min": limit, "retry_after_sec": int(math.Ceil(wait.Seconds()))},
		}))
		return nil, Errorf(CodeRateLimited, "Rate limit exceeded").
			WithData(map[string]any{"retry_after_ms": retryMS, "limit": limit}), http.StatusTooManyRequests
	}
	if adapter.RateLimitPerMin > 0 {
		if ok, wait := g.limiter.Allow("adapter:"+adapter.Name, adapter.RateLimitPerMin); !ok {
			rateLimitedTotal.Inc()
			g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
				Kind:    AuditKindRate,
				Outcome: OutcomeDenied,
				Tool:    params.Name,
				Reason:  "adapter_rate_limited",
				Detail:  map[string]any{"limit_per_min": adapter.RateLimitPerMin, "retry_after_sec": int(math.Ceil(wait.Seconds()))},
			}))
			return nil, Errorf(CodeRateLimited, "Rate limit exceeded").
				WithData(map[string]any{
					"retry_after_ms": retryAfterMillis(wait),
					"limit":          adapter.RateLimitPerMin,
					"adapter":        adapter.Name,
				}), http.StatusTooManyRequests
		}
	}

	// ── 适配器并发上限（MaxConcurrent；2027-01-02 R3）──
	//
	// 与上面的令牌桶同层、非阻塞准入：已满直接 429，不排队堆积。
	// 失败不记熔断 Failure（本地闸门拒绝不是上游故障）。
	// 沿用 429 契约（-32002 + data.retry_after_ms，供 Retry-After 推导），
	// 并给出 max_concurrent/adapter 供客户端区分并发闸与速率闸。
	if adapter.MaxConcurrent > 0 {
		release, ok := g.concurrency.TryAcquire(adapter.Name, adapter.MaxConcurrent)
		if !ok {
			rateLimitedTotal.Inc()
			g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
				Kind:    AuditKindRate,
				Outcome: OutcomeDenied,
				Tool:    params.Name,
				Reason:  "adapter_concurrency_limited",
				Detail:  map[string]any{"max_concurrent": adapter.MaxConcurrent},
			}))
			return nil, Errorf(CodeRateLimited, "Adapter concurrency limit exceeded").
				WithData(map[string]any{
					"retry_after_ms": 1000,
					"max_concurrent": adapter.MaxConcurrent,
					"adapter":        adapter.Name,
				}), http.StatusTooManyRequests
		}
		defer release()
	}

	// ── 熔断 ──
	if !g.breaker.Allow(adapter.Name) {
		circuitOpenTotal.Inc()
		g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
			Kind:    AuditKindUpstream,
			Outcome: OutcomeDenied,
			Tool:    params.Name,
			Adapter: adapter.Name,
			Reason:  "circuit_open",
		}))
		return nil, Errorf(CodeCircuitOpen, "upstream %q circuit is open", adapter.Name), http.StatusServiceUnavailable
	}

	// ── 上游调用 ──
	rawName := params.Name
	if tool != nil && tool.RawName != "" {
		rawName = tool.RawName
	}
	callArgs, _ := json.Marshal(args)
	upParams, _ := json.Marshal(map[string]any{"name": rawName, "arguments": json.RawMessage(callArgs)})
	timeout := adapter.TimeoutMS
	if timeout <= 0 {
		timeout = int(g.cfg.ToolTimeout / time.Millisecond)
	}
	res, err := g.upstream.Call(ctx, CallContext{
		Adapter:         adapter,
		Method:          "tools/call",
		Params:          upParams,
		ToolName:        rawName,
		Capability:      effectiveCapability(ctx, adapter.Capability),
		ProtocolVersion: ProtocolVersion,
		Timeout:         time.Duration(timeout) * time.Millisecond,
		Retries:         g.retriesFor(tool),
		WriteGranted:    g.writeGranted(id, tool, adapter),
		KeyID:           id.KeyID,
		CallID:          callID,
		RequestID:       id2Raw(reqID()),
	})
	if err != nil {
		g.breaker.Failure(adapter.Name)
		upstreamErrorsTotal.Inc()
		// ★ 2026-12-26（第五轮批判式审计轮 R5-4）★：**错误面也要脱敏**。
		//
		//	修复前：审计 `Detail` 与客户端可见的 `message` 都直接用
		//	  `err.Error()` ⇒ 上游响应体里的凭据／PII **原样**落进
		//	  审计环与客户端（实测 PROBE-R5-T）。
		//	⇒ 审计环是**长期留存**的 ⇒ 泄密面比响应体更宽。
		safeErr := maskUpstreamError(g.redactor, err)
		// 2027-W01 R3：被动面沿用主动探测的错误归类（error_kind）——写审计
		// Detail，并记一次被动状态供 /health 的 last_passive_call 展示。
		errKind, upstreamStatus := classifyUpstreamCallError(err)
		// canceled（调用方取消）不是上游故障证据（与主动探测 F-03 同口径）：
		// 仍记审计，但不写入 /health 的被动状态。
		if errKind != "canceled" {
			g.recordPassiveState(adapter.TenantID, adapter.Name, PassiveProbeState{
				OK:         false,
				StatusCode: upstreamStatus,
				ErrorKind:  errKind,
				Error:      safeErr,
				CheckedAt:  g.now(),
			})
		}
		detail := map[string]any{"error": safeErr}
		if errKind != "" {
			detail["error_kind"] = errKind
		}
		if upstreamStatus != 0 {
			detail["status_code"] = upstreamStatus
		}
		g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
			Kind:      AuditKindUpstream,
			Outcome:   OutcomeError,
			Tool:      params.Name,
			Adapter:   adapter.Name,
			RequestID: callID,
			Reason:    "upstream_error",
			Detail:    detail,
		}))
		// ★ 超时**不单列错误码**：既有的上游错误（含超时）统一是 -32000 ⇒
		//   拆码会打断既有客户端的 -32000 分支。超时用 data.timeout 区分。
		if isTimeout(err) {
			return nil, Errorf(CodeUpstreamError, "upstream call timed out: %s", safeErr).
				WithData(map[string]any{"timeout": true}), http.StatusBadGateway
		}
		var rpcErr *RPCError
		if uerr, ok := err.(*UpstreamHTTPError); ok && uerr.Fatal {
			rpcErr = Errorf(CodeUpstreamError, "upstream error: %s", maskUpstreamError(g.redactor, uerr))
			return nil, rpcErr, http.StatusBadGateway
		}
		return nil, Errorf(CodeUpstreamError, "upstream call failed: %s", safeErr), http.StatusBadGateway
	}
	g.breaker.Success(adapter.Name)
	// 被动面最近一次 tools/call 成功（/health 的 last_passive_call 随之翻回 ok）。
	g.recordPassiveState(adapter.TenantID, adapter.Name, PassiveProbeState{
		OK:         true,
		StatusCode: res.Status,
		LatencyMs:  res.Latency.Milliseconds(),
		CheckedAt:  g.now(),
	})

	// ── 出参脱敏 ──
	out := res.Result
	if len(out) > 0 && g.cfg.Redactor != nil {
		// ★ 2026-12-25（A-2）★：走**结构化**脱敏。
		//
		//	此前走文本级 `MaskToolResult` ⇒ 命中形状被替换成**裸文本**
		//	占位符 ⇒ JSON 非法 ⇒ 整个响应体解析失败 ⇒ 网关写出
		//	**HTTP 200 + 空 body**（实测 PROBE-Q：上游回数字型卡号／
		//	手机号 ⇒ 客户端拿到空响应，既无结果也无错误）。
		//
		//	结构化脱敏：字符串节点走文本脱敏，数字节点命中 PII 时换成
		//	**字符串占位符** ⇒ JSON 始终可解析。
		masked := g.redactor.MaskJSONResult(string(out))
		if masked != string(out) {
			redactionsTotal.Inc()
			out = json.RawMessage(masked)
		}
	}

	latency := res.Latency.Milliseconds()
	metricTool := g.metricToolLabel(ctx, id.TenantID, adapter, params.Name)
	toolCallsTotal.WithLabelValues(metricTool, "ok").Inc()
	toolLatency.WithLabelValues(metricTool).Observe(res.Latency.Seconds())
	g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
		// ★ R7-13：notification 形态 ⇒ 记 protocol（不进调用分析口径）。
		Kind:      callAuditKind(ctx),
		Outcome:   toolResultOutcome(res.Result),
		Tool:      params.Name,
		Adapter:   adapter.Name,
		Method:    "tools/call",
		RequestID: callID,
		LatencyMS: latency,
	}))
	return out, nil, http.StatusOK
}

// metricToolLabel 返回工具调用指标的 tool label。
//
// ★ 2026-12-26（第十四轮 R14-4 指标面）★：此前直接用客户端自填的
//
//	params.Name。<adapter>__<任意后缀> 会经规范化名回退解析成功
//	（回退合成的 Tool.Name 就是客户端原文）⇒ 每个新后缀生成一条
//	永久保留的 Prometheus 序列，基数无界（实测 PROBE-R14-G）。
//
//	口径：只有注册表里登记过的工具才用它的登记名；其余（回退解析的
//	未登记工具）一律归到 <adapter>__unregistered，基数受适配器数量约束。
func (g *Gateway) metricToolLabel(ctx context.Context, tenantID string, adapter Adapter, requested string) string {
	if stored, err := g.store.GetTool(ctx, tenantID, requested); err == nil && stored != nil && stored.Name != "" {
		return stored.Name
	}
	if adapter.Name != "" {
		return adapter.Name + "__unregistered"
	}
	return "unregistered"
}

// metricMethodLabel 返回方法名指标的 method label。
//
// ★ 2026-12-26（第十五轮批判式审计轮 R15-4 指标面）★：R7-11 把这个
//
//		label 从 `Mcp-Method` **请求头**换成了 body 里的 `req.Method`
//		⇒ ⇒ 修掉了「**未认证**即可无界撑爆基数」那个洞
//		⇒ ⇒ **但取值仍然是客户端自由文本** ⇒ ⇒ 洞**没关上**，只是从
//		  「未认证可达」挪到了「**已认证**可达」。
//
//		实测 PROBE-R15-G：一把**合法** key 连发 3 个**互不相同**的
//		  自造方法名 ⇒ ⇒ `mcp_gateway_requests_by_method` 多出 3 条
//		  **永久保留**的序列（counter 不会自动回收）⇒ ⇒ 已认证的客户端
//		  仍能把基数撑到无界。
//
//		★ 为什么 R7-11 那条断言**测不出**这个洞 ★：
//		  它钉的是「攻击者控制的**头值**不得成为 label 取值」
//		  ⇒ ⇒ 而本轮的洞在**body 值**上 ⇒ ⇒ 那条用例**照样绿**
//		  ⇒ ⇒ 与 R7-11 用例注释里自己写的「假绿」**同款**：
//		    断言钉的**不是**这件事。
//
//		修法：**label 取值收敛到协议方法名词表** ⇒ ⇒
//		  · 网关**认识**的方法名 ⇒ ⇒ **逐字节原样**（口径保真 ★）
//	 · **不认识**的方法名 ⇒ ⇒ 归到 `unknown`
//		⇒ ⇒ label 取值集合**由协议本身约束**（有界）
//		⇒ ⇒ 客户端自造的方法名**不再**各占一条序列。
//
//		★ 为什么不能**直接丢弃**未知方法 ★：
//		  `requests_by_method` 是**运维可观测面** ⇒ ⇒ 「有多少请求
//		  用了协议外的方法名」本身是**有价值的信号**
//		  ⇒ ⇒ 归到 `unknown` 而不是丢弃 ⇒ ⇒ 信号不丢、基数有界。
//
//		★ 边界：`tools/call` / `tools/list` / `initialize` / `ping` /
//		  `resources/list` / `resources/read` / `prompts/list` ⇒ **原样**
//		  ⇒ ⇒ 既有看板按真实方法名做的分面**不受影响**。
func metricMethodLabel(method string) string {
	switch method {
	case "initialize", "ping", "tools/list", "tools/call",
		"resources/list", "resources/read", "prompts/list",
		// ★ MCP 的标准 notification 方法：握手最后一步
		//   （`notifications/initialized`）与取消通知
		//   ⇒ ⇒ 留在词表里 ⇒ ⇒ 运维看板仍能**分开**看
		//   「握手噪声」与「真实调用」⇒ ⇒ 而 R7-9 那条
		//   「notification 不进调用分析口径」的承诺不受影响。
		"notifications/initialized", "notifications/cancelled":
		return method
	}
	return "unknown"
}

// MCP tool failures may be represented by isError inside a successful
// JSON-RPC response. Count them once without retrying the tool invocation.
func toolResultOutcome(raw json.RawMessage) string {
	var result struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(raw, &result) == nil && result.IsError {
		return OutcomeError
	}
	return OutcomeAllowed
}

// resolveTool 解析工具与其归属适配器。
//
// 优先命中注册面（显式注册名）；未命中时按 `<adapter>__<tool>` 规范化名回退。
func (g *Gateway) resolveTool(ctx context.Context, tenantID, name string) (*Tool, Adapter, error) {
	tool, err := g.store.GetTool(ctx, tenantID, name)
	if err != nil {
		return nil, Adapter{}, err
	}
	if tool != nil {
		adapter, err := g.adapterForTool(ctx, tenantID, *tool)
		if err != nil {
			return nil, Adapter{}, err
		}
		if adapter == nil {
			return nil, Adapter{}, fmt.Errorf("%w: adapter %q of tool %q not found", ErrNotFound, tool.Adapter, name)
		}
		return tool, *adapter, nil
	}
	// 规范化名回退：<adapter>__<tool>
	if idx := strings.Index(name, "__"); idx > 0 {
		adapterName := name[:idx]
		adapter, err := g.store.GetAdapter(ctx, tenantID, adapterName)
		if err != nil {
			return nil, Adapter{}, err
		}
		if adapter != nil {
			// ★ 2026-12-24（批判式审计轮 F-6）★：回退分支此前合成的是
			//   「最宽松」Tool 投影（public ＋ read）⇒ 工具级三闸（可见性 /
			//   审批 / 参数校验）被整体绕过（既有审计 M-06）。
			//   收紧口径：敏感度与类别按 **write 档**（保守）⇒ 写类限流档位
			//   正确、审批闸对「声明为高敏」的显式登记仍可触发；
			//   可见性仍保持 public（**刻意不改**：既有的「未登记工具由上游
			//   裁定」契约见 mcp/legacy_contract_test.go，改 private 会破它）。
			meta := fallbackToolMetadata(adapter.Sensitivity)
			return &Tool{
				Name:        name,
				RawName:     name[idx+2:],
				Adapter:     adapterName,
				TenantID:    adapter.TenantID,
				Visibility:  VisibilityPublic,
				Sensitivity: meta.Sensitivity,
				Class:       meta.Class,
				Enabled:     true,
			}, *adapter, nil
		}
	}
	return nil, Adapter{}, fmt.Errorf("%w: tool %q", ErrNotFound, name)
}

// adapterForTool preserves registration ownership when shared and tenant-local
// adapters reuse the same name. A shared tool must resolve to a shared adapter,
// while a tenant-owned tool must resolve to that tenant's adapter.
func (g *Gateway) adapterForTool(ctx context.Context, tenantID string, tool Tool) (*Adapter, error) {
	owner := tenantID
	if tool.TenantID == "" {
		owner = ""
	}
	adapter, err := g.store.GetAdapter(ctx, owner, tool.Adapter)
	if err != nil || adapter == nil {
		return adapter, err
	}
	// A tenant-owned tool may intentionally use a shared adapter. A non-empty
	// adapter owner, however, must match the tool owner so a same-name tenant
	// adapter cannot be substituted for a shared/other-tenant registration.
	if adapter.TenantID != "" && adapter.TenantID != tool.TenantID {
		return nil, nil
	}
	return adapter, nil
}

// adapterTools 取某个适配器的工具清单（带短缓存）。
func (g *Gateway) adapterTools(ctx context.Context, a Adapter) []ToolView {
	key := toolCacheKey{tenant: a.TenantID, adapter: a.Name, capability: effectiveCapability(ctx, a.Capability)}
	g.toolCacheMu.Lock()
	if entry, ok := g.toolCache[key]; ok && g.now().Before(entry.expires) {
		g.toolCacheMu.Unlock()
		return entry.tools
	}
	g.toolCacheMu.Unlock()

	res, err := g.upstream.Call(ctx, CallContext{
		Adapter:         a,
		Method:          "tools/list",
		Capability:      effectiveCapability(ctx, a.Capability),
		ProtocolVersion: ProtocolVersion,
		Timeout:         g.cfg.ToolTimeout,
		RequestID:       id2Raw(reqID()),
	})
	if err != nil {
		healthCheckFailuresTotal.Inc()
		upstreamHealthy.WithLabelValues(a.Name).Set(0)
		// ★ 2026-12-26（第六轮批判式审计轮 R6-1）★：**日志面也要脱敏**。
		//
		//	根因：第五轮（R5-4）把脱敏闸加在「客户端可见 message」
		//	与「审计 Detail」两个插值点上 ⇒ 但**网关自己的日志**
		//	（`logger.Warn(..., "error", err)`）**没有**过脱敏器
		//	⇒ 上游响应体（最多 512 字节原文）**原样落进日志**
		//	⇒ 日志是**长期留存**的面（比一次性的响应体更宽）
		//	⇒ ⇒ R5-4 的洞只堵了三分之二。
		//
		//	实测 PROBE-R6-A：上游 500 且体含邮箱与卡号
		//	⇒ 日志行 `error="mcp: upstream http 500: {\"error\":{...email...}}"`
		//	⇒ **邮箱与卡号双双进日志**。
		//
		//	★ 修法：日志里的错误文本走**同一个** `maskUpstreamError`
		//	  ⇒ 日志面与客户端面、审计面**同口径**
		//	  ⇒ 没有脱敏器时退化成「上游 HTTP 状态码」这一条元数据。
		errKind, upstreamStatus := classifyUpstreamCallError(err)
		g.logger.Warn("mcp: tools/list failed", "adapter", a.Name, "error", maskUpstreamError(g.redactor, err), "error_kind", errKind, "status_code", upstreamStatus)
		return nil
	}
	upstreamHealthy.WithLabelValues(a.Name).Set(1)

	var payload struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Annotations map[string]any  `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(res.Result, &payload); err != nil {
		return nil
	}

	views := make([]ToolView, 0, len(payload.Tools))
	for _, t := range payload.Tools {
		// ★ 2026-12-26（第十一轮批判式审计轮 R11-1）★：**schema 先走结构感知脱敏**。
		//
		//	根因：数据面 `tools/list` 此前把**整份 payload**交给**值级**
		//	  `MaskJSONResult` ⇒ ⇒ schema 里的**属性名 / `required` / `enum` /
		//	  数字字面量**全被改写 ⇒ ⇒ **改写契约**（R9-5 已诊断出这四条）。
		//	⇒ 而 R9-5 的修法**只接到了控制面** ⇒ ⇒ 数据面这一半一直漏着。
		//
		//	实测 PROBE-R11-SCHEMA：同一份 schema ⇒ 控制面回出
		//	  `properties` 键名原样、`minimum` 仍是数字
		//	  ⇒ 而数据面回出 `"[REDACTED_EMAIL]"` 键名 +
		//	  `"minimum":"[REDACTED_BANKCARD]"` ⇒ ⇒ 两个面、两套结果。
		//
		//	★ 修法：在**构造 ToolView 之前**先过 `maskToolSchema`
		//	  ⇒ ⇒ 契约位（键名 / 数字 / `enum` / `required`）**逐字节保真**
		//	  ⇒ ⇒ 后续的值级脱敏器**再也碰不到**它们
		//	  ⇒ ⇒ 数据面与控制面**同一口径**。
		maskedSchema := g.maskToolSchema(t.InputSchema)
		view := ToolView{
			Name:        NormalizeToolName(a.Name, t.Name),
			Description: t.Description,
			InputSchema: maskedSchema,
			Annotations: t.Annotations,
			Meta: map[string]any{
				"adapter":    a.Name,
				"raw_name":   t.Name,
				"capability": a.Capability,
			},
		}
		views = append(views, view)
		if g.cfg.AutoRegisterTools {
			// ★ 注册面存**脱敏后**的 schema ⇒ 落盘注册面不再含明文 PII
			//   （★ 第十一轮 R11-1 的附带收益 ★）
			//   ⇒ ★ 边界：描述（`Description`）**仍**存原文 ⇒
			//     沿用遗留 R-L484-1（脱敏只发生在「读出来的那一跳」）★
			g.autoRegister(ctx, a, t.Name, t.Description, maskedSchema, view.Name, t.Annotations)
		}
	}

	g.toolCacheMu.Lock()
	g.toolCache[key] = toolCacheEntry{tools: views, expires: g.now().Add(g.cfg.ToolCacheTTL)}
	g.toolCacheMu.Unlock()
	return views
}

// autoRegister 把上游发现的工具登记进注册面（可搜索、可治理）。
func (g *Gateway) autoRegister(ctx context.Context, a Adapter, rawName, description string, schema json.RawMessage, exposedName string, annotations map[string]any) {
	existing, err := g.store.GetTool(ctx, a.TenantID, exposedName)
	if err != nil || existing != nil {
		return
	}
	// ★ 2026-12-24（批判式审计轮 F-5）★：治理元数据改由**上游注解推导**，
	//   不再写死 public+read（既有审计 M-04）。
	//   `annotations` 由调用方（`adapterTools`）从上游 tools/list 的
	//   `annotations` 字段透传进来。
	meta := deriveToolMetadataFromAnnotations(annotations, a.Sensitivity)
	tool := Tool{
		Name:        exposedName,
		RawName:     rawName,
		Adapter:     a.Name,
		TenantID:    a.TenantID,
		Description: description,
		InputSchema: schema,
		Visibility:  VisibilityPublic,
		Sensitivity: meta.Sensitivity,
		Class:       meta.Class,
		// 破坏性工具（上游声明 destructiveHint）⇒ 审批闸触发。
		RequireApproval: meta.RequireApproval,
		Enabled:         true,
		CreatedAt:       g.now(),
		UpdatedAt:       g.now(),
	}
	if err := g.store.PutTool(ctx, tool); err != nil {
		return
	}
	g.catalogMu.Lock()
	g.catalog[exposedName] = &tool
	g.catalogMu.Unlock()
}

// NormalizeToolName 生成聚合后的规范化工具名（`<adapter>__<tool>`）。
func NormalizeToolName(adapter, raw string) string {
	if raw == "" {
		return adapter
	}
	if strings.Contains(raw, "__") {
		// 上游已带命名空间，保持原样（避免二次加前缀）。
		return raw
	}
	return adapter + "__" + raw
}

// handleForward 把 resources/prompts 类只读方法广播到各适配器并合并。
func (g *Gateway) handleForward(ctx context.Context, id *Identity, req jsonrpcRequest) (json.RawMessage, *RPCError, int) {
	if !id.HasScope(ScopeRead) && !id.HasScope(ScopeExecute) {
		return nil, Errorf(CodeToolNotAllowed, "missing scope %s", ScopeRead), http.StatusForbidden
	}
	adapters, err := g.store.ListAdapters(ctx, id.TenantID)
	if err != nil {
		return nil, Errorf(CodeInternalError, "list adapters: %s", err.Error()), http.StatusInternalServerError
	}
	// ★ 2026-12-26（第五轮批判式审计轮 R5-2）★：数据面按 `GetAdapter`
	//	的**遮蔽口径**去重（租户自有遮蔽同名共享适配器）
	//	⇒ 一个名字在租户内**唯一对应一个实例**
	//	⇒ 按名字做的归属 / 可见性 / 路由判定才有意义
	//	⇒ ⇒ 避免「客户端读到共享适配器那份内容」的跨适配器替换。
	adapters = effectiveAdapters(adapters, id.TenantID)
	merged := map[string]any{}
	// ★ 2026-12-25（第二轮批判式审计轮 R-F1/R-F2/R-F3/R-F4）★：
	//
	//	修复前这条转发路径有**四个**独立缺口，全部实测确认：
	//
	//	① **出参不过脱敏器**：上游 `resources`/`prompts` 返回体里的
	//	   凭据/PII 原样回给调用方（实测：上游回的邮箱与 19 位卡号原样
	//	   出现在 JSON-RPC 响应里）⇒ 与既有审计 M-05 同族，但 M-05 只
	//	   修了本地工具分支，**转发分支**同样漏了。
	//	② **不记审计**：一次真实的出站调用在审计环里查无此记录
	//	   （实测：auditBefore=1 → auditAfter=1，环里只有 `kind=key`
	//	   事件）⇒ 上游被调用了却无痕。
	//	③ **吞掉上游错误**：上游 4xx/5xx ⇒ `continue` ⇒ 调用方拿到
	//	   HTTP 200 + 空结果 ⇒ 上游故障被伪装成「没有资源/提示词」。
	//	④ **结果形状被吞**：`mergeListResult` 只认 `resources`/`prompts`
	//	   两个键 ⇒ MCP 规范的 `resources/read` 返回形状是 **`contents`**
	//	   （实测：上游回 `{"contents":[...]}` ⇒ 网关回 `{"result":{}}`）
	//	   ⇒ `resources/read` 恒空，功能不可用。
	//
	//	修法：脱敏与审计补齐；错误不再静默吞（全部适配器都失败 ⇒ 报错）；
	//	结果合并认全 MCP 规范的三种列表/单值形状。
	var (
		forwarded int
		failed    int
		lastErr   error
		lastAdapt string
	)
	// ★ 2026-12-25（第二轮批判式审计轮 R-F7 → A-1）★：`resources/read`
	//	**按 URI 路由**，不再无差别广播给所有上游。
	//
	//	修复前：`resources/list` / `prompts/list` 广播是**对的**（它们就是
	//	聚合清单）；但 `resources/read` 是**按 URI 取单个资源** ⇒ 广播
	//	会把**每个上游**对同一 URI 的响应都合并进结果
	//	（实测 PROBE-N：两个上游都回 `mem://doc` ⇒ 网关回
	//	`{"contents":[{"text":"FROM-A"},{"text":"FROM-B"}]}`）
	//	⇒ **同名 URI 的跨上游内容被混在一起**，客户端无法分辨哪条来自
	//	哪个上游，且上游 B 的内容可能**根本不是调用方要的那个资源**。
	//
	//	★ 口径订正（A-1）：初版「判不中 ⇒ 不广播」是**错的**
	//	（URI 的 host 段是上游自命名空间 ⇒ 几乎永远判不中 ⇒
	//	 `resources/read` 恒空）⇒ 改为「判不中 ⇒ 广播 ＋ 按 URI 去重」。
	target, targetErr := resolveForwardTarget(req)
	if targetErr != nil {
		return nil, targetErr.(*RPCError), http.StatusOK
	}
	// ★ 2026-12-25（A-1）★：两段式路由 —— 先判归属，判不中才广播。
	//
	//   `routedAdapter` 非空 ⇒ 归属已判定 ⇒ 只打那一个上游。
	//   `routedAdapter` 为空 ⇒ 归属不可判定 ⇒ 广播（并由合并层按 URI 去重）。
	routedAdapter := ""
	if target.uri != "" {
		// ★ 2026-12-26（第三轮批判式审计轮 R3-14）★：归属**优先信网关
		//	自己观测到的清单**（`forwardOwner`）⇒ 上游自称的 URI 形状
		//	**不再决定路由**。
		//
		//	★ 为什么不能只靠 URI 形状（上一轮 A-1 的口径）：
		//	  URI 字符串是**上游自己声明**的 ⇒ 上游 M 可以声明
		//	  `otheradapter__x` ⇒ 网关把读取**单播**给 otheradapter
		//	  ⇒ 客户端拿到的是**别的上游的内容**（实测 PROBE-R3-14：
		//	  发布者 A 的 URI 被 B 应答）。
		//
		//	★ 归属判定分**两层**（R3-19 收口后口径收紧）：
		//	  ① **观测表**（`forwardOwner`）：网关自己在 `resources/list`
		//	    时记下「哪个适配器发布了哪个 URI」⇒ **最可信**
		//	    （是网关的观测，不是上游的自称）。
		//	  ② **规范化前缀**（`<adapter>__`）：★ **已移除**（见 R3-19）
		//	    ⇒ 前缀同样取自**上游自称的 URI** ⇒ 保留它＝把 R3-14 的
		//	    洞从「host 段」挪到「前缀段」而已。
		//
		//	★ 兜底：观测表判不中 ⇒ 回退**广播**（保留可用性）
		//	  ⇒ 与 A-1 的「归属不可判定 ⇒ 广播」口径一致。
		//
		//	★ 为什么**只能**信观测表：观测表是**网关自己的观测**
		//	  ⇒ 即使 URI 形状被上游伪造，观测表也指向**真正的发布者**。
		//	  ⇒ 任何**取自 URI 字符串**的信号（host 段、前缀）都可被
		//	  上游伪造 ⇒ 一律不进路由判定。
		//
		//	★ 代价（诚实登记）：客户端**未先拉清单**就按上游声明的
		//	  命名空间读 URI 时 ⇒ 归属恒判不中 ⇒ 恒广播 ⇒
		//	  「同名 URI 跨上游混在一起」的收益整个丢掉（R-L481-1）。
		//	  ⇒ 这是**用可用性换正确性**的取舍：宁可多打几个上游，
		//	  也不要把读取**单播**给一个上游自称的、可能并非发布者的
		//	  适配器 ⇒ 因为单播一旦判错，客户端拿到的是**别的上游的
		//	  内容**（跨适配器内容替换），而广播最多是「多打几个上游」。
		if name, ok := g.forwardOwnerLookupLive(id.TenantID, target.uri, adapters); ok {
			routedAdapter = name
		}
	}
	// ★ 2026-12-26（第三轮批判式审计轮 R3-19）★：**前缀信号只用于授权闸，
	//	不用于路由**。
	//
	//	★ 为什么把「归属判定」与「授权判定」拆成两个信号：
	//	  · **路由**（打给谁）⇒ 必须是**可信**的 ⇒ 只信观测表
	//	    （前缀取自上游自称的 URI ⇒ 可伪造 ⇒ 冒充别的适配器）。
	//	  · **授权**（该不该访问）⇒ 只需知道「URI 指向的那个适配器
	//	    对这把 key 不可见」⇒ 用前缀**判定不可见**是**安全**的：
	//	    判错的方向是「多拒绝一次」⇒ **fail-closed** ⇒ 不会把
	//	    内容发给无权的主体 ⇒ 也不会泄露内容。
	//
	//	★ 不拆开的后果（实测 PROBE-R3-19）：
	//	  把前缀当路由信号 ⇒ 上游 A 声明 `memora2__secret` ⇒ 网关单播
	//	  给 memora2 ⇒ 客户端拿到 B 的内容（"FROM-B-THE-OWNER"）。
	//
	//	★ 不拆开的**另一种**后果（本轮回归实测）：
	//	  把前缀整个删掉 ⇒ A-1c 的 403 闸也一起没了 ⇒ 归属指向的
	//	  适配器不可见时 ⇒ 200 + 空结果 ⇒ 「无权访问」又被伪装成
	//	  「资源不存在」⇒ 回归第二轮已修的缺陷。
	//
	//	⇒ 拆开：前缀 ⇒ 授权闸（403）；观测表 ⇒ 路由（单播）。
	if routedAdapter == "" && target.uri != "" {
		if name, ok := forwardAdapterNamedByURI(adapters, target.uri); ok {
			if !g.forwardAdapterVisible(id, adapters, name) {
				return nil, Errorf(CodeToolNotAllowed, "forward target %q is not accessible", name).
						WithData(map[string]any{"adapter": name}),
					http.StatusForbidden
			}
		}
	}
	// ★ 2026-12-25（A-1c）★：**归属已判定但目标上游对调用方不可见** ⇒
	//
	//	必须**明确报错**，不能回 200 + 空结果。
	//
	//	根因：循环体用 `continue` 跳过不可见的上游 ⇒ `forwarded == 0`
	//	且 `failed == 0` ⇒ 落不到「全部上游都失败 ⇒ 报错」那个分支
	//	⇒ 调用方拿到 **HTTP 200 + `{"result":{}}`**。
	//
	//	实测 PROBE-C1：归属命中 `memora`，但该 key 的 `bindings` 把
	//	`memora` 禁用了 ⇒ `upstreamCalls=0` 且 `status=200`。
	//
	//	★ 口径：归属判定为「这个资源属于某个上游」⇒ 若该上游对调用方
	//	  不可见，语义是**无权访问**，而不是「该资源不存在」⇒ 403
	//  `forward_target_forbidden`（fail-closed，且不泄露资源是否存在）。
	if routedAdapter != "" {
		if !g.forwardAdapterVisible(id, adapters, routedAdapter) {
			return nil, Errorf(CodeToolNotAllowed, "forward target %q is not accessible", routedAdapter).
					WithData(map[string]any{"adapter": routedAdapter}),
				http.StatusForbidden
		}
	}
	for _, a := range adapters {
		if !a.Enabled || !serviceVisible(&a, id) || !keyAllowsAdapter(g.keyOf(id), a.Name) {
			continue
		}
		// ★ 2026-12-24（批判式审计轮 F-4）★：resources/prompts 转发同样要走
		//   绑定开关。此前只判可见性与适配器允许表，漏判 bindings ⇒ 被 key
		//   显式禁用的适配器**仍被真实调用**（实测：上游收到 1 次请求，而
		//   同 key 的 tools/call 正确 403）⇒ 绑定禁用被转发面绕过。
		if !bindingEnabled(g.keyOf(id), a.Name) {
			continue
		}
		// ★ 2026-12-25（A-1）★：归属**已判定** ⇒ 只打目标上游；
		//   归属**不可判定** ⇒ 广播（回退既有语义）。
		// ★ 2026-12-26（第五轮批判式审计轮 R5-3）★：匹配**必须逐字**。
		//
		//	修复前：用 `EqualFold`（大小写不敏感）⇒ 归属表记的是
		//	**逐字**的适配器名（`a.Name`）⇒ 而路由按**忽略大小写**匹配
		//	⇒ 两个只差大小写的适配器（"Memora" 与 "memora"）**同时**
		//	被调用（实测 PROBE-R5-S：upA=1 upB=1）
		//	⇒ 客户端拿到的首条内容来自**另一个**适配器
		//	⇒ ⇒ 与 R5-2 同族的「跨适配器内容替换」。
		//
		//	★ 口径：Store 用**逐字**键存适配器（`storeKey(tenant, name)`）
		//	  ⇒ "Memora" 与 "memora" 是**两个不同的适配器**
		//	  ⇒ 数据面的按名匹配也必须**逐字**。
		if routedAdapter != "" && routedAdapter != a.Name {
			continue
		}
		res, err := g.upstream.Call(ctx, CallContext{
			Adapter:         a,
			Method:          req.Method,
			Params:          req.Params,
			Capability:      effectiveCapability(ctx, a.Capability),
			ProtocolVersion: ProtocolVersion,
			Timeout:         g.cfg.ToolTimeout,
			RequestID:       id2Raw(reqID()),
		})
		if err != nil {
			failed++
			lastErr = err
			lastAdapt = a.Name
			fwdKind, fwdStatus := classifyUpstreamCallError(err)
			fwdDetail := map[string]any{"error": maskUpstreamError(g.redactor, err)}
			if fwdKind != "" {
				fwdDetail["error_kind"] = fwdKind
			}
			if fwdStatus != 0 {
				fwdDetail["status_code"] = fwdStatus
			}
			g.audit.Record(auditEventForTool(ctx, id, a, nil, AuditEvent{
				Kind:    AuditKindUpstream,
				Outcome: OutcomeError,
				Method:  req.Method,
				Adapter: a.Name,
				Reason:  "forward_failed",
				// ★ 2026-12-26（第五轮批判式审计轮 R5-4）★：错误面脱敏。
				Detail: fwdDetail,
			}))
			continue
		}
		forwarded++
		mergeListResult(merged, res.Result)
		// ★ 2026-12-26（第三轮批判式审计轮 R3-14）★：记下**这个上游
		//	发布了哪些 URI**（网关自己观测到的归属）⇒ 后续
		//	`resources/read` 按这张表路由 ⇒ 上游自称的 URI 形状
		//	不再能左右路由。
		//
		//	★ 只在**列表类**方法上记（`resources/read` 的响应是单条内容，
		//	  它的 URI 是**读取目标**而非「发布声明」⇒ 记它会把
		//	  「我回了这个 URI」误当成「我拥有这个 URI」）。
		// ★ 2026-12-26（第四轮批判式审计轮 R4-1）★：**只**把
		//	`resources/list` 的 URI 记进**资源**归属表。
		//
		//	★ 修复前：`prompts/list` 也记 ⇒ 但提示词条目的标识是
		//	  **`name`**（MCP 规范的 `Prompt` 只有 name/description/
		//	  arguments，**没有 uri**）⇒ 提示词名与资源 URI 落进
		//	  **同一个命名空间** ⇒ 上游 A 声明一个提示词叫
		//	  `memora__doc` ⇒ 资源 `memora__doc` 的归属被**劫持**
		//	  给 A ⇒ 后续 `resources/read` 被**单播**给 A ⇒
		//	  客户端拿到 A 的内容而不是真正持有该资源的上游 B 的内容
		//	  （实测 PROBE-R4-A）。
		//
		//	★ 口径：**资源 URI 与提示词名是两个命名空间**
		//	  ⇒ 归属表**只**记资源 URI ⇒ 提示词永远不参与
		//	  `resources/read` 的归属判定。
		//
		//	★ 提示词侧的归属另有其表（不在本轮范围）：`prompts/get`
		//	  面尚未接线 ⇒ 本轮**只**是不再污染资源归属表。
		if req.Method == "resources/list" {
			g.recordForwardOwner(id.TenantID, a.Name, res.Result)
		}
		// ★ 2026-12-25（A-3）★：转发面的**成功**事件用 `AuditKindUpstream`
		//	而不是 `AuditKindCall`。
		//
		//	`AuditKindCall` 是**工具调用**的语义：`AnalysisReport.Calls` /
		//	`SuccessRate` / `analyzeRisks` 都只按 `AuditKindCall` 累加
		//	⇒ 把一次 `resources/list` 记成 `call` ⇒ 用量分析里
		//	「工具调用数 / 成功率」被**资源读取**污染
		//	（实测 PROBE-I：一次 resources/list 产生了 kind=call 事件）。
		//
		//	★ 口径：转发成功 ⇒ `AuditKindUpstream` + `OutcomeAllowed`
		//	  （出站调用发生了且成功）；转发失败 ⇒ `AuditKindUpstream`
		//	  + `OutcomeError`（既有写法）。
		//	  ⇒ **出站转发不计入工具调用口径**，但仍在审计环里可查。
		g.audit.Record(auditEventForTool(ctx, id, a, nil, AuditEvent{
			Kind:    AuditKindUpstream,
			Outcome: OutcomeAllowed,
			Method:  req.Method,
			Adapter: a.Name,
			Reason:  "forwarded",
		}))
	}
	// ★ 全部适配器都失败（且至少尝试过一个）⇒ 报错而不是回空结果。
	//   上游故障被伪装成「没有资源」会让客户端拿到错误的成功语义。
	if forwarded == 0 && failed > 0 {
		// ★ 2026-12-26（第五轮批判式审计轮 R5-4）★：错误面脱敏。
		return nil, Errorf(CodeUpstreamError, "forward to upstream failed: %s", maskUpstreamError(g.redactor, lastErr)).
				WithData(map[string]any{"adapter": lastAdapt, "failed_adapters": failed}),
			http.StatusBadGateway
	}
	// ★ 2026-12-26（第三轮批判式审计轮 R3-20）★：**广播回退时按 URI 过滤**。
	//
	//	归属**不可判定** ⇒ 广播 ⇒ 每个上游都可能回**自己别的资源**
	//	⇒ 合并结果里混进与本次请求**无关**的条目
	//	（实测 PROBE-R3-20：请求 `mem://doc` ⇒ 结果里混进
	//	`other__secret` ⇒ 客户端读 A 的资源却拿到 B 的无关内容）。
	//
	//	★ 只在**广播回退**（`routedAdapter == ""`）时生效
	//	  ⇒ 归属已判定（单播）时结果本就只有一个上游 ⇒ 零行为变更。
	if routedAdapter == "" && target.uri != "" {
		filterForwardEntriesByURIWithAdapters(merged, target.uri, adapters)
	}
	// ★ 出参脱敏（R-F1）：与 `tools/call` 分支同口径。
	//   合并结果里的**所有**字符串值都要过一遍脱敏器（结构保持不变）。
	//
	// ★ 2026-12-26（第十二轮批判式审计轮 R12-1）★：**清单面的契约位
	//   不得被值级脱敏器改写**。
	//
	//	根因：R11-1 把 `tools/list` 从「整份 payload 过值级
	//	  `MaskJSONResult`」改成「逐字段脱敏」⇒ **工具名**与
	//	  **schema 的契约位**保真了 ⇒ ⇒ 但**兄弟发现面**
	//	  （`resources/list` / `prompts/list`）**走的是转发路径**
	//	  ⇒ ⇒ 那条路径**仍在**把整份合并结果交给值级 `MaskJSONResult`
	//	  ⇒ ⇒ **同一类缺陷在兄弟面上原样复发**。
	//
	//	实测 PROBE-R12-A/B：
	//	  · `resources/list` 的 `uri`（★ **读取契约** ★）
	//	    ⇒ `mem://user/1234567890123456/doc`
	//	    ⇒ 回出 `mem://user/[REDACTED_BANKCARD]/doc`
	//	  · `prompts/list` 的 `name`（★ **调用契约** ★）
	//	    ⇒ 回出 `[REDACTED_EMAIL]`
	//
	//	★ 为什么这两处比工具名**更要命**：
	//	  · 网关自己**记**的是**原始** URI（`recordForwardOwner`
	//	    在**脱敏前**从上游原始响应抽取）
	//	  · 但回给客户端的是**改写后**的 URI
	//	  ⇒ ⇒ **清单与网关自己的归属表分裂**
	//	  ⇒ ⇒ 客户端照清单 `resources/read` ⇒ **读不到**
	//	    （实测 PROBE-R12-C：回 `200 + 空结果`）
	//	  ⇒ ⇒ 这正是 R11-1 在 `tools/list` 上诊断出的
	//	    「清单里的名字必须调得通」**同形**缺陷。
	//
	//	★ 触发形状的**现实概率**（实测 PROBE-R12-D）：
	//	  `uri` 里带 **16–19 位数字 ID**（比邮箱**更常见**）
	//	  ⇒ `mem://user/1234567890123456/doc` 必被改写
	//	  ⇒ ⇒ 这不是「邮箱形状才会触发」的边角料。
	//
	//	★ 修法：**逐字段**脱敏 ⇒ 只遮**自由文本取值位**
	//	  ⇒ ⇒ **契约位**（资源的 `uri` / 提示词的 `name`）
	//	    **逐字节保真**
	//	  ⇒ ⇒ 与 `tools/list`（R11-1）**同一口径**
	//	  ⇒ ⇒ 三个发现面**不可能**再分裂。
	if g.cfg.Redactor != nil && len(merged) > 0 {
		// ★ 2026-12-26（第三轮批判式审计轮 R3-11）★：**计入脱敏计数**。
		//
		//	★ 口径：与 `tools/call` 分支同口径 ⇒ **每次**脱敏记一次。
		before, _ := json.Marshal(merged)
		masked, ok := maskForwardListContractChecked(merged, g.redactor)
		if !ok {
			// ★ 2026-12-26（12h 修订审计轮 F-22）★：**fail-closed 名副其实**。
			//
			//	脱敏失败 ⇒ **不返回任何未脱敏数据**，改为报 502 并落审计事件
			//	（`forward_mask_failed`）⇒ 故障对调用方可见、可复盘，
			//	而不是"安静地把明文送出去"。
			//
			//	★ 2026-12-26（第十二轮 R12-1）★：R11 把这条路径换成
			//	  「逐字段脱敏」时**丢掉了这道闸** ⇒ ⇒ 本轮**补回**
			//	  ⇒ ⇒ fail-closed 仍是**显式契约**，不靠隐式依赖维持。
			g.audit.Record(auditEventForIdentity(id, AuditEvent{
				Kind:    AuditKindUpstream,
				Outcome: OutcomeError,
				Method:  req.Method,
				Reason:  "forward_mask_failed",
				Detail:  map[string]any{"detail": "redaction produced unparsable output; refusing to return unmasked upstream data"},
			}))
			return nil, Errorf(CodeUpstreamError,
				"forward result redaction failed; refusing to return unmasked upstream data").
				WithData(map[string]any{"method": req.Method}), http.StatusBadGateway
		}
		after, _ := json.Marshal(masked)
		if string(before) != string(after) {
			redactionsTotal.Inc()
		}
		merged = masked
	}
	raw, _ := json.Marshal(merged)
	return raw, nil, http.StatusOK
}

// maskForwardListContractChecked 是 `maskForwardListContract` 的
// **fail-closed** 包装（★ 沿用 F-22 的显式契约 ★）。
//
//	★ 返回 (结果, 是否成功)：
//	· 成功 ⇒ 结果是**合法 JSON**，且除被替换的自由文本外逐字节等同输入。
//	· 失败 ⇒ 调用方**不得**返回任何未脱敏数据（fail-closed）。
func maskForwardListContractChecked(merged map[string]any, r *Redactor) (map[string]any, bool) {
	if merged == nil {
		return nil, true
	}
	if r == nil {
		// ★ 没有脱敏器 ⇒ 不得把未脱敏的原始值交出去（与 `maskForwardResult` 同口径）。
		return nil, false
	}
	masked := maskForwardListContract(merged, r)
	// ★ 脱敏后必须仍是**合法 JSON** ⇒ 不可解析 ⇒ fail-closed。
	raw, err := json.Marshal(masked)
	if err != nil {
		return nil, false
	}
	var probe map[string]any
	if err := decodeJSONUseNumber(raw, &probe); err != nil {
		return nil, false
	}
	return masked, true
}

// maskForwardListContract 给转发聚合结果套一层**契约保真**的脱敏。
//
// ★ 2026-12-26（第十二轮批判式审计轮 R12-1）★：**发现面的契约位不得改写**。
//
//	根因：转发面此前把**整份**合并结果交给值级 `MaskJSONResult`
//	  ⇒ ⇒ 值级脱敏器**按设计**就改写**键名**与**字符串值**
//	  ⇒ ⇒ 对**数据载荷**是对的，但对**发现面**是错的
//	  ⇒ ⇒ 实测两条契约破坏：
//	  · 资源的 `uri`（客户端拿它去调 `resources/read`）被改写
//	  · 提示词的 `name`（客户端拿它去调 `prompts/get`）被改写
//
//	★ 口径（与 `tools/list` 的 R11-1 **同款**）：
//	  · **契约位**（`uri` / `name`）⇒ **逐字节保真**
//	  · **自由文本取值位**（`description` / `title` 等说明性字段）
//	    ⇒ 过脱敏器
//
//	★ 为什么**不用** `maskSchemaFreeText`（结构感知 schema 脱敏器）：
//	  那个脱敏器的归属键表是**按 JSON Schema 语义**定的
//	  （`description` / `title` / `default` / `example` …）
//	  ⇒ ⇒ 用在**清单面**上会把 `name`（提示词的契约）也当自由文本遮掉
//	  ⇒ ⇒ 这里用**独立**的清单面归属键表 ⇒ 两个面各按各的契约走。
func maskForwardListContract(merged map[string]any, r *Redactor) map[string]any {
	if merged == nil || r == nil {
		return merged
	}
	out := make(map[string]any, len(merged))
	for k, v := range merged {
		out[k] = v
	}
	// ★ 资源的契约位＝`uri`；提示词的契约位＝`name`。
	//   两者都是**客户端拿去调别的方法的标识** ⇒ 不得改写。
	for _, key := range []string{"resources", "prompts", "contents"} {
		list, ok := out[key].([]any)
		if !ok || len(list) == 0 {
			continue
		}
		items := make([]any, 0, len(list))
		for _, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				items = append(items, item)
				continue
			}
			items = append(items, maskForwardListEntry(obj, r))
		}
		out[key] = items
	}
	return out
}

// maskForwardListEntry 给转发清单里的**一个条目**套一层契约保真脱敏。
//
// ★ 契约位（`uri` / `name`）**原样**；其余**字符串值**过脱敏器。
func maskForwardListEntry(obj map[string]any, r *Redactor) map[string]any {
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		switch k {
		case "uri", "name":
			// ★ **契约位** ⇒ 原样（与 `tools/list` 的 `Name` 同款口径）。
			out[k] = v
		default:
			out[k] = maskForwardListValue(v, r)
		}
	}
	return out
}

// maskForwardListValue 递归脱敏条目里的**值**（键名原样）。
func maskForwardListValue(value any, r *Redactor) any {
	switch v := value.(type) {
	case string:
		return r.Mask(v)
	case json.Number:
		// ★ 2026-12-26（第十二轮批判式审计轮 R12-1）★：**数字字面量**
		//   仍**必须**过 PII 判定（★ 与值级 `MaskJSONResult` **同款**
		//   ⇒ ⇒ 第二轮 A-2 的既有语义**不丢** ★）。
		//
		//	实测 PROBE-R12-G：上游 `resources/list` 回
		//	  `{"id":9007199254740993}`（16 位）⇒ 必须被银行卡规则遮
		//	  ⇒ 而 `{"sn":12345678901234567890}`（20 位）⇒ **不遮**
		//	  （★ 规则只覆盖 16–19 位 ⇒ 20 位 ID 原样保真 ★）
		//	  ⇒ 这正是第二轮「入参/出参方向大整数保真」的既有契约。
		//
		//	★ 用**原始字面量**判定（不经 `float64`）⇒ 精度与形态都不丢。
		if hit, placeholder := r.numericPIIForLiteral(string(v)); hit {
			return placeholder
		}
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = maskForwardListValue(item, r)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = maskForwardListValue(item, r)
		}
		return out
	default:
		// 布尔 / nil ⇒ 原样。
		return value
	}
}

// forwardTarget 判定一次转发请求的**目标上游**。
//
// ★ 2026-12-25（R-F7）★：
//
//	· `resources/list` / `prompts/list` ⇒ broadcast=true（聚合清单，
//	  广播是正确语义）。
//	· `resources/read` ⇒ 按 params.uri 解析命名空间 ⇒ broadcast=false
//	  （单资源取回，广播会把不同上游的同名资源混在一起）。
//
//	返回的 target 为零值时（broadcast=true）不参与筛选。
type forwardTarget struct {
	uri string
}

// resolveForwardTarget 解析转发请求的**目标资源 URI**。
//
// ★ 2026-12-25（第二轮批判式审计轮 A-1）★：口径订正
//
//	初版（R-F7）在这里返回「是否广播」，并把 `resources/read` 定为
//	**不广播**。但实测（PROBE-H／PROBE-N）证明该口径是错的：
//
//	MCP 资源 URI 的 **host 段是上游自己定义的命名空间**
//	（上游 A 用 `mem://doc`、上游 B 用 `doc://x`），**与本网关的
//	适配器名没有必然对应关系** ⇒ 按 host 段等值匹配适配器几乎永远
//	判不中 ⇒ 全部上游被跳过 ⇒ `resources/read` **恒返回 `{}`**
//	（⇒ R-F7 与 R-F4 互相抵消，功能整体不可用）。
//
//	★ 现口径（两段式路由）：
//
//	① **归属可判定**（URI 带 `<adapter>__` 规范化前缀，或 host 段
//	  等于某个适配器名）⇒ 只打那一个上游（见 `matchForwardAdapter`）。
//	② **归属不可判定** ⇒ **回退广播**（保留可用性：上游自报的 URI
//	  命名空间不透明时仍能把资源取回来），并由 `mergeListResult`
//	  按 URI 去重 ⇒ 不重复堆叠同名内容。
//
//	⇒ 本函数只负责**取出 URI**；广播与否由 `matchForwardAdapter`
//	  的命中结果决定（命中 ⇒ 单播；未命中 ⇒ 广播）。
//
// ★ 2026-12-26（第七轮批判式审计轮 R7-10）★：**URI 缺失 ⇒ 报错，不广播**。
//
//	修复前：`resources/read` **必须**带 `params.uri`（MCP 规范），
//	但本函数把三种「拿不到 URI」的情况**一律降级成广播**：
//
//	① `json.Unmarshal` 的错误被 `_ =` **吞掉**（`params` 是字符串/数组时
//	  静默当成「没有 URI」）。
//	② `uri` 为空串。
//
//	⇒ 合并层的 URI 过滤条件是 `routedAdapter == "" && target.uri != ""`
//	  ⇒ URI 为空时**根本不过滤** ⇒ 客户端问「读 `mem://doc`」
//	  却拿到 **`mem://secret-A` ＋ `other://secret-B` 两份不相关的内容**
//	  （实测 PROBE-R7-S）。
//
//	★ 与 R3-20 是**同一个洞**：R3-20 修的是「URI 非空但归属不可判定」，
//	  **没堵住「URI 根本为空」这条路径** ⇒ 而 R3-20 自己的口径明写
//	  「广播回退时，**只保留请求 URI 的条目**」⇒ 请求 URI 为空时，
//	  「只保留请求 URI 的条目」的语义就是「**一条都不保留**」，
//	  而不是「全部保留」⇒ 当前实现给出的是**与该口径相反**的结果。
//
//	修法：`resources/read` 拿不到 URI ⇒ 回 `-32602`（参数非法）
//	  ⇒ 客户端立刻知道「你少传了 uri」，而不是拿到一堆无关内容。
//
//	★ 注意：`resources/list` / `prompts/list` 的广播是**正确**语义
//	  （聚合清单）⇒ 它们的零值 target 不受影响。
func resolveForwardTarget(req jsonrpcRequest) (forwardTarget, error) {
	if req.Method != "resources/read" {
		return forwardTarget{}, nil
	}
	var params struct {
		URI string `json:"uri"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return forwardTarget{}, Errorf(CodeInvalidParams,
				"resources/read requires params.uri: %s", err.Error())
		}
	}
	uri := strings.TrimSpace(params.URI)
	if uri == "" {
		return forwardTarget{}, Errorf(CodeInvalidParams,
			"resources/read requires a non-empty params.uri")
	}
	return forwardTarget{uri: uri}, nil
}

// ★ 2026-12-26（第四轮批判式审计轮 R4-4）★：`matchForwardAdapter`
//	与 `matchForwardAdapterObserved` **已删除**（两个都是零调用的死代码）。
//
//	★ 为什么必须删（三条实测口径，缺一不可）：
//	  ① Go **不会**因为「函数没被调用」而编译失败（只有未用的**变量**
//	     与**导入**才编译失败）⇒ 「任何调用都会被编译期发现」是**假**的。
//	  ② `TestRound3SourceGates` **并不**断言 `matchForwardAdapter`
//	     存在（实测：该门只断言 host 段信号已移除 ＋ 观测表两个函数名）
//	     ⇒ 注释里点名的那个守卫**根本不存在**。
//	  ③ `golangci-lint` 的 `unused` 门**会**报它
//	     （实测：`mcp/server.go: func matchForwardAdapter is unused`）
//	     ⇒ 留着就是**挂着一条真 lint 红**。
//
//	★ 归属判定的**真正**锚点改成**行为级**守卫
//	  （`TestForwardOwnershipPrefixFallbackNotSpoofable` 等）
//	  ⇒ 不再靠「留一个没人调的函数」当锚点。
//
//	★ 第二轮的 `TestRound2SourceGates` 断言随之改口径
//	  （见 `mcp/critical_audit_round2_test.go` 的改动说明）。

// forwardAdapterNamedByURI 按 **`<adapter>__` 前缀**取 URI 指向的适配器名。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-19）★：**只用于授权闸，不用于路由**。
//
//	★ 为什么这个信号仍可用（虽然它取自**上游自称的 URI**）：
//	  本函数**只**参与「这个适配器对调用方**可见吗**」的判定
//	  ⇒ 判错的方向是「**多拒绝一次**」⇒ fail-closed
//	  ⇒ 既不会把内容发给无权的主体 ⇒ 也不会泄露内容。
//	  ⇒ 与「用它决定**打给谁**」有本质区别（后者判错 ⇒
//	  **内容被跨适配器替换** ⇒ 实测 PROBE-R3-19）。
//
//	★ 与「路由」分开的后果：
//	  · 路由只信 `forwardOwner` 观测表（网关自己的观测）。
//	  · 授权额外认前缀 ⇒ 观测表判不中、但 URI 前缀指向一个
//	    **对这把 key 不可见**的适配器时 ⇒ 仍回 **403**
//	    （A-1c 口径不回归）⇒ 而不是 200 + 空结果。
func forwardAdapterNamedByURI(adapters []Adapter, uri string) (string, bool) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return "", false
	}
	for _, a := range adapters {
		if !a.Enabled {
			continue
		}
		if strings.HasPrefix(uri, a.Name+"__") {
			return a.Name, true
		}
	}
	return "", false
}

// effectiveAdapters 把候选适配器按**名字**去重，应用与
// `Store.GetAdapter` **同款**的遮蔽规则。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-2）★：**同名适配器遮蔽**。
//
//	根因：`ListAdapters` 按**可见性**过滤 ⇒ 一个**共享**适配器
//	（owner=""）与一个**租户自有**同名适配器（owner=租户）
//	**同时**出现在候选集里（实测：2 条都叫 "memora"）。
//	而 `GetAdapter` 的口径是「**租户自有遮蔽共享**」
//	⇒ ⇒ **同一个名字在数据面有两个不同实例**，而**按名字**做的
//	  判定（归属表 / 可见性闸 / 路由）分不清是哪一个。
//
//	实测 PROBE-R5-H 的后果（**跨适配器内容替换**）：
//	· 全局共享适配器 "memora"（owner=""）发布 `global://secret`
//	· 租户自有同名适配器 "memora"（owner=default）发布 `tenant://doc`
//	· 归属表按**名字**记 ⇒ `owner("tenant://doc") = "memora"`
//	· 路由按**名字**打 ⇒ **两个同名适配器都被调用**
//	⇒ 客户端拿到的 `contents[0]` 是**共享适配器**那份内容
//	  （`CONTENT-FROM-GLOBAL-SHADOW`），而真正持有该资源的是
//	  **租户自有适配器**（`CONTENT-FROM-TENANT-OWNER`）
//	⇒ ⇒ 客户端读到的是**别人的内容**。
//
//	★ 修法：在**数据面消费前**按 `GetAdapter` 的口径去重
//	  （租户自有**遮蔽**同名共享适配器）⇒ 一个名字在租户内
//	  **唯一对应一个实例** ⇒ 按名字的判定才有意义。
//	★ 为什么**不改** `ListAdapters`：控制面 `GET /adapters` 合法地
//	  要列出**全部**可见适配器（含同名的那两条）⇒ 改它会破坏
//	  管理面的可见性语义 ⇒ 只在**数据面**去重。
func effectiveAdapters(adapters []Adapter, tenantID string) []Adapter {
	if len(adapters) == 0 {
		return adapters
	}
	out := make([]Adapter, 0, len(adapters))
	// 先记每个名字**最具体**的那条（租户自有 > 共享）。
	best := make(map[string]Adapter, len(adapters))
	order := make([]string, 0, len(adapters))
	for _, a := range adapters {
		if a.Name == "" {
			continue
		}
		prev, seen := best[a.Name]
		if !seen {
			best[a.Name] = a
			order = append(order, a.Name)
			continue
		}
		// ★ 遮蔽规则：两者都非空租户时，**租户自有**的更具体
		//　（与 `GetAdapter` 的 `storeKey(tenantID, name)` 优先于
		//　 `storeKey("", name)` 同口径）。
		if prev.TenantID == "" && a.TenantID != "" {
			best[a.Name] = a
		}
	}
	for _, name := range order {
		out = append(out, best[name])
	}
	return out
}

// maxForwardOwnerEntries 是归属表的**条目上限**（进程内）。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-15 收口）★：归属表只增不减
//
//	⇒ 长跑进程内存单调增长 ⇒ 必须有界。
//
// ★ 取值依据：与 `internal/paramledger` 的 `maxEntries = 20000` 同量级
//
//	（同一仓的「进程内映射必须有界」约定）⇒ 上界在**几 MB** 量级
//	⇒ 不构成内存压力。
const maxForwardOwnerEntries = 20000

// forwardOwnerKey 生成归属表的键（按租户隔离）。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-10）★：分隔符必须**不可出现在
//
//	租户 ID 里**。
//
//	修复前：`tenantID + "|" + uri` ⇒ 租户 ID 里**含 `|`** 时，
//	两个不同的 (租户, URI) 组合会**落到同一个键**
//	（实测 PROBE-R5-L：`forwardOwnerKey("a|b", "x")` 与
//	`forwardOwnerKey("a", "b|x")` **完全相同**
//	⇒ 租户 "a" 查到了租户 "a|b" 的归属 ⇒ **跨租户串味**）。
//
//	★ 修法：改用 **`\x00`** 作分隔符（与 Store 的 `storeKey` 同口径）
//	  ⇒ NUL 字节不出现在租户 ID / URI 里（租户 ID 来自 HTTP 头或请求体，
//	  不含控制字符）⇒ 键**无歧义**。
func forwardOwnerKey(tenantID, uri string) string {
	return tenantID + "\x00" + uri
}

// forwardOwnerRecord 记下「**哪个适配器发布了哪个 URI**」。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-14）★：这是**网关自己观测到的**
//
//	归属 ⇒ 后续 `resources/read` 只按这张表路由 ⇒ 上游自称的 URI
//	形状不再影响路由。
//
//	★ 首次写入优先（先到先得）：两个上游发布**同名 URI** 时，
//	  归属留在**先发布**的那个 ⇒ 与「广播去重只留首条」的既有口径
//	  **一致**（客户端看到的首条内容 = 归属指向的那个上游的内容）。
func (g *Gateway) forwardOwnerRecord(tenantID, uri, adapter string) {
	uri = strings.TrimSpace(uri)
	adapter = strings.TrimSpace(adapter)
	if uri == "" || adapter == "" {
		return
	}
	key := forwardOwnerKey(tenantID, uri)
	g.forwardOwnerMu.Lock()
	defer g.forwardOwnerMu.Unlock()
	if g.forwardOwner == nil {
		g.forwardOwner = map[string]string{}
	}
	if _, ok := g.forwardOwner[key]; ok {
		return
	}
	g.forwardOwner[key] = adapter
	g.forwardOwnerOrder = append(g.forwardOwnerOrder, key)
	// ★ 有界：超上限则按插入序淘汰最旧的一条（FIFO）。
	//
	// ★ 与 paramledger 的 maxEntries 同口径 ⇒ 表内始终保留**最近**
	//	观测到的归属 ⇒「刚拉过清单就立刻读 URI」的主路径不受影响。
	for len(g.forwardOwnerOrder) > maxForwardOwnerEntries {
		oldest := g.forwardOwnerOrder[0]
		// ★ 2026-12-26（12h 修订审计轮 F-23）★：出队前先把槽位**置空**。
		//
		//	修复前：`order = order[1:]` 只是把 slice 的起点前移 ⇒ 被淘汰的
		//	元素**仍留在底层数组里**、仍持有 key 字符串的引用 ⇒ 淘汰后
		//	内存**不释放**（要等 append 触发重新分配才自愈）⇒ 归属表
		//	「有界」的只是 map 条目数，**底层数组的字符串引用会滞留**。
		//	★ 修法：出队前 `order[0] = ""` ⇒ 引用立即可回收，O(1) 不变。
		g.forwardOwnerOrder[0] = ""
		g.forwardOwnerOrder = g.forwardOwnerOrder[1:]
		delete(g.forwardOwner, oldest)
	}
}

// forwardOwnerLookup 查归属表。
func (g *Gateway) forwardOwnerLookup(tenantID, uri string) (string, bool) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return "", false
	}
	g.forwardOwnerMu.RLock()
	defer g.forwardOwnerMu.RUnlock()
	adapter, ok := g.forwardOwner[forwardOwnerKey(tenantID, uri)]
	if !ok || adapter == "" {
		return "", false
	}
	return adapter, true
}

// forwardOwnerLookupLive 查归属表，**并剔除已下线的适配器**。
//
// ★ 2026-12-26（第四轮批判式审计轮 R4-3）★：**陈旧条目**把资源永久挡住。
//
//	根因：归属表**只增不减**（R3-16 只加了 FIFO 上限，没加**失效**语义）
//	⇒ 适配器被**下线**（从 store 删除）后，表里那条归属**依然指向它**
//	⇒ `forwardAdapterVisible` 在候选适配器里**找不到**它 ⇒ 判「不可见」
//	⇒ `resources/read` **恒 403**（`forward_target_forbidden`）
//	⇒ 而该资源此刻**根本没有任何上游持有**
//	⇒ 「**无权访问**」的语义被用来表达「**资源已不存在**」
//	⇒ 且因条目永不失效 ⇒ **永久**挡住（实测 PROBE-R4-D）。
//
//	★ 修法：查表时**顺带校验归属的适配器是否还在**。
//	  · 适配器**仍在** ⇒ 照旧命中（零行为变更）。
//	  · 适配器**已下线** ⇒ **当作判不中** ⇒ 归属不可判定 ⇒ 回退
//	    **广播** ⇒ 与「该资源无人持有」的既有语义一致
//	    （`forwarded == 0 && failed == 0` ⇒ 回 `200` + 空结果）。
//
//	★ 为什么**不**顺手删条目：陈旧条目的**键**仍对应一个**真实存在过**
//	  的资源 URI ⇒ 若该适配器**被重新上线**（同名复用）⇒ 旧归属
//	  恰好又是对的 ⇒ 删掉反而丢信息 ⇒ 只在**读路径**上做「存活校验」。
func (g *Gateway) forwardOwnerLookupLive(tenantID, uri string, adapters []Adapter) (string, bool) {
	adapter, ok := g.forwardOwnerLookup(tenantID, uri)
	if !ok {
		return "", false
	}
	// ★ 归属的适配器**已下线** ⇒ 条目陈旧 ⇒ 判不中（回退广播）。
	for _, a := range adapters {
		// ★ 2026-12-26（第五轮批判式审计轮 R5-3）★：逐字匹配（见
		//	路由处的同款说明：Store 按逐字键存适配器）。
		if a.Name == adapter {
			return adapter, true
		}
	}
	return "", false
}

// recordForwardOwner 从一个**列表类**上游响应里抽出「资源 URI」，
// 记进归属表。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-14）★：
//
//	认两个键：`resources`（资源，字段 `uri`）与 `prompts`（提示词，
//	字段 `name`）⇒ 与 `mergeListResult` 认的键**同口径**。
//
//	★ 为什么提示词记 `name` 而不是 `uri`：MCP 规范的提示词条目用
//	  `name` 标识 ⇒ 与 `forwardEntryIdentity` 的「资源用 uri／提示词
//	  用 name」口径一致。
func (g *Gateway) recordForwardOwner(tenantID, adapter string, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	// ★ 2026-12-26（第五轮批判式审计轮 R5-1）★：**只认 `resources[].uri`**。
	//
	//	修复前：这里认两个键 —— `resources`（字段 `uri`）与 `prompts`
	//	（字段 `name`）⇒ 而**提示词名**与**资源 URI** 是**两个命名空间**
	//	（MCP 规范的 `Prompt` 只有 name/description/arguments，**没有 uri**）
	//	⇒ 提示词名落进资源归属表 ⇒ 一个提示词名就能占住一条资源 URI
	//	的归属 ⇒ `resources/read` 被单播给**错误**的上游。
	//
	//	★ 第四轮（R4-1）只把**调用点**收窄成「只 `resources/list`」
	//	  ⇒ 但**数据源**没堵：上游在 `resources/list` 的响应里**夹带**
	//	  一个 `prompts` 键 ⇒ 提示词名照样进资源归属表
	//	  ⇒ ⇒ R4-1 的洞**没被真正闭合**（实测 PROBE-R5-P：
	//	  `owner(memora__doc)="memora"` ⇒ 读取被**单播**给 A
	//	  ⇒ 客户端拿到 A 的内容，而真正持有该资源的是 B）。
	//
	//	★ 修法：**数据源层面**只认 `resources` 键的 `uri` 字段
	//	  ⇒ 无论上游怎么夹带，提示词名都**进不了**资源归属表。
	items, ok := payload["resources"]
	if !ok {
		return
	}
	var list []map[string]any
	if err := decodeJSONUseNumber(items, &list); err != nil {
		return
	}
	for _, item := range list {
		uri, _ := item["uri"].(string)
		g.forwardOwnerRecord(tenantID, uri, adapter)
	}
}

// forwardAdapterVisible 判断某个**已判定归属**的上游对调用方是否可见。
//
// ★ 2026-12-25（A-1c）★：与转发循环体里的可见性判据**同口径**：
//
//	· `a.Enabled`（上游本身启用）
//	· `serviceVisible(&a, id)`（服务级可见性）
//	· `keyAllowsAdapter(key, a.Name)`（key 的适配器允许表）
//	· `bindingEnabled(key, a.Name)`（key 的绑定开关）
//
// ★ 四条判据必须**与循环体逐条一致** ⇒ 否则就会出现
//
//	「循环体跳过了它（不可见）但这里判定可见」⇒ 仍然回 200 + 空结果
//	⇒ 或者反过来「循环体调它但这里判不可见」⇒ 误报 403。
func (g *Gateway) forwardAdapterVisible(id *Identity, adapters []Adapter, name string) bool {
	for _, a := range adapters {
		// ★ 2026-12-26（第五轮批判式审计轮 R5-3）★：逐字匹配（与路由
		//	与存活校验同口径 ⇒ 三处不得分裂）。
		if a.Name != name {
			continue
		}
		if !a.Enabled {
			return false
		}
		if !serviceVisible(&a, id) {
			return false
		}
		key := g.keyOf(id)
		if !keyAllowsAdapter(key, a.Name) {
			return false
		}
		if !bindingEnabled(key, a.Name) {
			return false
		}
		return true
	}
	return false
}

// mergeListResult 把上游的列表型结果合并进聚合结果。
//
// ★ 2026-12-25（R-F4）★：此前只认 `resources` / `prompts` 两个键，
//
//	而 MCP 规范里：
//	· `resources/list`   ⇒ `{"resources":[…]}`
//	· `prompts/list`    ⇒ `{"prompts":[…]}`
//	· `resources/read`  ⇒ `{"contents":[…]}`（**单值形状，不是列表**）
//	⇒ 此前 `resources/read` 的结果被整段丢掉 ⇒ 恒回 `{}`。
//	修法：认全三种键；`contents` 是**单对象**形态时也包成数组合并。
func mergeListResult(dst map[string]any, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	for _, key := range []string{"resources", "prompts", "contents"} {
		items, ok := payload[key]
		if !ok {
			continue
		}
		var list []any
		if err := decodeJSONUseNumber(items, &list); err != nil {
			// ★ `contents` 在 `resources/read` 里是**单对象**（不是数组）
			//   ⇒ 包成单元素数组再合并。
			var single map[string]any
			if err := decodeJSONUseNumber(items, &single); err != nil {
				continue
			}
			list = []any{single}
		}
		if len(list) == 0 {
			continue
		}
		existing, _ := dst[key].([]any)
		dst[key] = append(existing, list...)
	}
	dedupeForwardEntries(dst)
}

// decodeJSONUseNumber 解码 JSON，**数字保留原始字面量**。
//
// ★ 2026-12-25（第二轮批判式审计轮 A-6）★：为什么转发面必须用 `UseNumber`
//
//	默认 `json.Unmarshal` 把 JSON 数字解成 **`float64`** ⇒ 64 位整数
//	装不下 ⇒ **静默改写业务数据**（实测 PROBE-S）：
//
//	· `9007199254740993` ⇒ `9007199254740992`（2^53 边界外丢 1）
//	· `12345678901234567890`（20 位 ID）⇒ `12345678901234567000`
//
//	★ 为什么这类 ID 会**活到客户端**：`[REDACTED_BANKCARD]` 规则只覆盖
//	  **16–19** 位（`\b\d{16,19}\b`）⇒ **20 位及以上**的 ID 不被脱敏
//	  ⇒ 精度损失**直接到达调用方**。
//
//	修法：`UseNumber()` ⇒ 数字解成 `json.Number`（保留**原始文本**）
//	⇒ 回写时逐字还原（精度、指数形态、小数尾零都不丢）。
func decodeJSONUseNumber(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(dst)
}

// dedupeForwardEntries 按**稳定标识**去重转发聚合结果里的条目。
//
// ★ 2026-12-25（A-1）★：归属不可判定 ⇒ 广播回退时，多个上游可能
//
//		返回**同一个 URI**（上游各自声明的命名空间可能重叠）⇒ 直接 append
//		会把同名内容重复堆叠（实测 PROBE-N：同一 URI 的 FROM-A／FROM-B
//		同时出现在 `contents` 里，客户端无法分辨哪条来自哪个上游）。
//
//		★ 去重键：条目里的 `uri`（资源）／`name`（提示词）⇒ 同名只留
//	  **首次出现**的那条（保序、确定性）。
//
//		★ 没有稳定标识的条目（既无 uri 也无 name）⇒ **保留**
//	  （无法判定重复 ⇒ 不误删内容）。
func dedupeForwardEntries(dst map[string]any) {
	for _, key := range []string{"resources", "prompts", "contents"} {
		list, ok := dst[key].([]any)
		if !ok || len(list) < 2 {
			continue
		}
		seen := make(map[string]bool, len(list))
		out := make([]any, 0, len(list))
		for _, item := range list {
			ident := forwardEntryIdentity(item)
			if ident == "" {
				out = append(out, item)
				continue
			}
			if seen[ident] {
				continue
			}
			seen[ident] = true
			out = append(out, item)
		}
		dst[key] = out
	}
}

// filterForwardEntriesByURIWithAdapters 只保留**请求的那个 URI** 的条目。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-20）★：广播回退时的**内容污染**。
//
//	根因：`resources/read` 归属不可判定 ⇒ 回退**广播** ⇒ 每个上游
//	都可能被要求读这个 URI ⇒ 但上游**可以回自己别的资源**
//	（它不保证自己拥有该 URI）⇒ 合并结果里会混进
//	**与本次请求无关的条目**。
//
//	实测（PROBE-R3-20）：请求 `mem://doc`；上游 A 回 `mem://doc`
//	（正确），上游 B 回 `other__secret`（**完全无关的资源**）
//	⇒ 网关把两条一起放进 `contents` ⇒ 客户端拿到
//	`{"contents":[{"uri":"mem://doc"},{"uri":"other__secret"}]}`
//	⇒ **读 A 的资源却拿到了 B 的无关内容** ⇒ 与 R3-14「跨适配器
//	内容替换」同族，只是这里是**广播面**而不是**单播面**。
//
//	★ 修法：广播回退时，**只保留请求 URI 的条目**。
//	  · 条目带 `uri` 且**等于**请求 URI ⇒ 保留。
//	  · 条目**没有** `uri` 字段（`contents` 的常见形状：只有
//	    `mimeType`/`text`）⇒ **无法判定** ⇒ 按「上游回的就是我读的那个」
//	    处理 ⇒ 保留（否则 `resources/read` 会恒空 ⇒ 回到 A-1 的老坑）。
//	  · 条目带 `uri` 但**不等于**请求 URI ⇒ 丢弃（明确的无关内容）。
//
// ★ 2026-12-26（第四轮批判式审计轮 R4-2）★：**等价 URI 不得被误丢**。
//
//	根因：R3-20 的判据是「**逐字相等**」⇒ 但上游**有权**用**自己的
//	命名空间**回显同一条资源（MCP 规范里 `contents[].uri` 是
//	**上游声明的** URI，不是客户端请求里的那串字符）⇒ 上游回
//	`memora__mem://doc` 而客户端请求 `mem://doc` ⇒ **是同一条资源**
//	（上游只是加了自己的规范化前缀）⇒ 但逐字比较判「不相等」
//	⇒ **正确内容被当无关内容丢掉** ⇒ `resources/read` **恒空**
//	（实测 PROBE-R4-B：回 `{"contents":[]}`）。
//
//	★ 修法：判据从「逐字相等」放宽为「**去掉适配器规范化前缀后相等**」
//	  ⇒  · 条目 URI == 请求 URI ⇒ 保留（不变）。
//	  · 条目 URI == `<某个适配器名>__` ＋ 请求 URI ⇒ 保留
//	    （★ **只认网关自己的规范化前缀形状** ⇒ 上游**别处**加的
//	    任意前缀仍然判不中 ⇒ 不会把别的资源放进来）。
//	  · 其余 ⇒ 丢弃（明确的无关内容）。
//
//	★ 为什么只认「适配器规范化前缀」而不做通用 URL 归一：
//	  通用归一（去 scheme／去尾斜杠／大小写折叠）会把**语义不同**的
//	  URI 判成同一条 ⇒ 又变成「无关内容混进来」（R3-20 的原洞）
//	  ⇒ ⇒ 口径必须**窄**：只认本网关自己那一种前缀形状。
//
//	★ 只在**广播回退**时生效（归属已判定 ⇒ 单播 ⇒ 结果本就只有
//	  目标上游的条目）⇒ 零行为变更。
//
// filterForwardEntriesByURIWithAdapters 按 URI 过滤转发结果条目。
//
// ★ 2026-12-26（第四轮批判式审计轮 R4-2）★：**等价 URI** 判定需要知道
//
//	适配器名（才能剥掉规范化前缀）⇒ 故带候选集参数。
func filterForwardEntriesByURIWithAdapters(dst map[string]any, wantURI string, adapters []Adapter) {
	wantURI = strings.TrimSpace(wantURI)
	if wantURI == "" {
		return
	}
	// ★ R4-2：等价判定 = 请求 URI 本身 ＋ 「某适配器名__请求 URI」。
	//
	//	★ 只认**本网关自己的**规范化前缀形状 ⇒ 上游在**别处**加的
	//	  任意前缀仍然判不中 ⇒ 不会把别的资源放进来（R3-20 的原洞
	//	  不回归）。
	equivalent := map[string]bool{wantURI: true}
	for _, a := range adapters {
		if a.Name == "" {
			continue
		}
		equivalent[a.Name+"__"+wantURI] = true
	}
	for _, key := range []string{"resources", "prompts", "contents"} {
		list, ok := dst[key].([]any)
		if !ok || len(list) == 0 {
			continue
		}
		out := make([]any, 0, len(list))
		for _, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				out = append(out, item)
				continue
			}
			uri, hasURI := obj["uri"].(string)
			if !hasURI || uri == "" {
				// ★ 无 `uri` 字段 ⇒ 无法判定归属 ⇒ 保留。
				out = append(out, item)
				continue
			}
			if equivalent[uri] {
				out = append(out, item)
			}
		}
		dst[key] = out
	}
}

// forwardEntryIdentity 取一条转发结果条目的**稳定标识**。
func forwardEntryIdentity(item any) string {
	obj, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	for _, field := range []string{"uri", "name"} {
		if v, ok := obj[field].(string); ok && v != "" {
			return field + ":" + v
		}
	}
	return ""
}

// maskForwardResult 对转发聚合结果做**结构化**脱敏。
//
// ★ 2026-12-25（R-F1）★：转发面的出参此前**完全不脱敏**
//
//	（实测：上游回的邮箱与 19 位卡号原样出现在响应里）⇒ 与既有审计
//	M-05 同族（M-05 修了本地工具分支，转发分支同样漏了）。
//
// ★ 2026-12-25（A-2）★：改走**结构化**脱敏（`MaskJSONResult`），
//
//	而不是逐节点替换字符串：
//	· **数字型**敏感值（`{"card":4111111111111111}`）在逐节点
//	  路径下会**漏过**（只处理 string 分支）。
//	· 结构化路径下数字命中 PII 时换成**字符串占位符** ⇒ JSON 合法。
//
// ★ 结构保持不变：键名与 JSON 结构不动，只替换敏感**值**。
// ★ 2026-12-26（12h 修订审计轮 F-22）★：**返回值加 ok 判据，失败即 fail-closed**
//
//	修复前：脱敏链路任何一环失败（没有脱敏器 / 序列化失败 / 脱敏结果
//	不可解析）⇒ **回退到未脱敏的原始结构** ⇒ 注释写着「fail-closed」，
//	行为却是 fail-open ⇒ 上游凭据与 PII 会**原样直达调用方**。
//
//	★ 为什么当前**不可达**：`merged` 来自 `json.Marshal` ⇒ 必是合法 JSON；
//	  `maskJSONPreserving` 对合法 JSON 不失败 ⇒ 解码必成功。
//	  但这条安全性**依赖隐式前提**（入参来源、规则表、序列化器行为）⇒
//	  一旦前提变了就静默泄露 ⇒ 改为显式契约：失败 ⇒ 不返回任何数据。
func maskForwardResult(value map[string]any, r *Redactor) (map[string]any, bool) {
	if value == nil {
		return nil, true
	}
	if r == nil {
		// ★ 没有脱敏器 ⇒ 不得把未脱敏的原始值交出去。
		return nil, false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	masked := r.MaskJSONResult(string(raw))
	var out map[string]any
	// ★ 2026-12-25（A-6）★：用 `UseNumber` 解码 ⇒ 数字保留原始字面量
	//	（默认 `float64` 会把 20 位 ID 改写成 `...67000` ⇒ 精度损失
	//	直达调用方；见 `decodeJSONUseNumber`）。
	if err := decodeJSONUseNumber([]byte(masked), &out); err != nil {
		// ★ 脱敏后不可解析 ⇒ **不写**不可解析的结果，**也不写**未脱敏的
		//	  原始结构（fail-closed）⇒ 由调用方报错。
		return nil, false
	}
	return out, true
}

// maskUpstreamError 对**上游错误文本**做脱敏。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-4）★：**错误面从不过脱敏器**。
//
//	根因：脱敏闸只挂在**成功**出参上
//	  · `tools/call` 成功分支 ⇒ `g.redactor.MaskJSONResult(...)`
//	  · 转发成功分支 ⇒ `maskForwardResult(...)`
//	⇒ 而**错误**分支把上游的原始响应体（最多 512 字节）
//	  **原样插进**客户端可见的 `message` 与审计事件的 `Detail`
//	  ⇒ 上游的凭据／PII **原样直达调用方**（实测 PROBE-R5-T）。
//
//	实测：上游 500 且响应体含邮箱与银行卡
//	  ⇒ 客户端拿到
//	    `"upstream call failed: mcp: upstream http 500: {\"error\":{\"message\":\"failed for user@example.com with card 4111111111111111\"}}"`
//	  ⇒ **邮箱与卡号双双泄漏**。
//	  转发面同族：`"forward to upstream failed: mcp: upstream http 502: ..."`
//	  审计环同族：`detail={"error":"mcp: upstream http 500: {...}"}`
//
//	★ 口径：上游错误体是**不可信文本** ⇒ 与成功出参**同口径**脱敏
//	  ⇒ 只改**值**，不改结构（错误文本不是 JSON ⇒ 走文本级 `Mask`）。
//	★ 没有脱敏器时**不**把原始体交出去 ⇒ 退化成
//	  「上游 HTTP 状态码」这一条**元数据**（fail-closed）。
func maskUpstreamError(r *Redactor, err error) string {
	if err == nil {
		return ""
	}
	if r == nil {
		// ★ 没有脱敏器 ⇒ 只能交**状态码元数据**，不得交原始体。
		var uerr *UpstreamHTTPError
		if errors.As(err, &uerr) {
			return fmt.Sprintf("upstream http %d", uerr.Status)
		}
		return "upstream error"
	}
	// ★ 2026-12-26（第八轮批判式审计轮 R8-1）★：**上游错误体不得外传原文**。
	//
	//	根因（★ 与第五轮的 R5-4 不同的一个面 ★）：
	//	  R5-4 把**脱敏器**挂到了错误面上 ⇒ 解决了「**规则认得**的形状」
	//	  （邮箱／卡号／长凭据）⇒ 但**规则认不得**的形状仍原样穿过：
	//	  · 纯字母的短 token（`Bearer memora`）⇒ `domains/secretmask` 的
	//	    bearer 规则要求 20+ 字符 ⇒ 短 token 整个漏过
	//	  · 任何**新出现**的凭据形态（上游自定义头名／新方案）
	//	    ⇒ 掩码器**按设计**认不得
	//	  ⇒ ⇒ **「用掩码器挡自由文本」这个思路本身有洞**：
	//	    上游错误体是**不可信自由文本** ⇒ 掩码器只能挡**已知**形状。
	//
	//	★ 修法（★ fail-closed：**自由文本一律不外传** ★）：
	//	  1. **先试结构化**：上游错误体若是 JSON ⇒ 提取其中的
	//	     **JSON-RPC 错误码**（`code`）⇒ 那是**结构化、低熵**的
	//	     ⇒ 可安全外传（运维靠它定位问题）。
	//	  2. **再退到元数据**：拿不到 ⇒ 只交「`upstream http <status>`」
	//	     这一条**状态码元数据**。
	//	  3. **自由文本**（无论掩码器能不能识别）⇒ **不外传**。
	//
	//	★ 为什么**不**只依赖掩码器（★ 本轮的核心判断 ★）：
	//	  掩码器是**黑名单**（按已知形状遮）⇒ 对**未知形状**无效
	//	  ⇒ ⇒ 「先遮后传」永远留一条「认不得就漏」的尾巴
	//	  ⇒ ⇒ 而错误体的**用途**是「让人知道出错了」⇒ **不需要原文**
	//	  ⇒ ⇒ **白名单**（只放行结构化字段）才是与用途匹配的契约。
	//
	//	★ 既有契约不受影响（★ 逐条核对 ★）：
	//	  · `docs/mcp-gateway/03-legacy-merge-map.md` 第 99／119 条：
	//	    上游错误统一 **-32000** ⇒ **错误码**没变 ⇒ 客户端分支不受影响 ★
	//	  · `docs/mcp-gateway/04-operations.md` 第 526／527 行的排查口径
	//	    写的是「错误消息里**含**邮箱／卡号／凭据」⇒ 新口径**更强** ✓
	//	  · 第五轮源码门（`TestRound5SourceGates`）钉的是**调用形态**
	//	    `maskUpstreamError(g.redactor, err)` ⇒ 形态不变 ✓
	//	  · 第五轮用例（`TestRound5UpstreamErrorBodyIsMasked`）断言的是
	//	    「敏感值**不得**原样到达调用方」⇒ 新口径**仍成立** ✓
	return r.Mask(upstreamErrorDigest(err))
}

// upstreamErrorDigest 把**上游错误**压成一条**可安全外传**的摘要。
//
// ★ 2026-12-26（第八轮批判式审计轮 R8-1）★：见 `maskUpstreamError` 的
// 注释（根因与口径）。本函数是那段口径的实现。
//
// 返回值只可能包含：
//
//	· `upstream http <status>`（**状态码元数据**）—— 最保守的一档；
//	· `upstream http <status> (code <jsonrpc-code>)`—— 上游错误体是
//	  JSON 且带 JSON-RPC 错误码时。
//
// ★ **绝不**包含上游的自由文本（`message` / `error` 字段的字符串值）。
func upstreamErrorDigest(err error) string {
	var uerr *UpstreamHTTPError
	if !errors.As(err, &uerr) {
		// 非 HTTP 状态错误（网络层／超时／解码失败）⇒ 只交错误**类型**，
		// 不交 `err.Error()`（那可能含 URL／凭据／路径）。
		return "upstream call failed"
	}
	digest := fmt.Sprintf("upstream http %d", uerr.Status)
	// ★ 上游错误体若是 JSON ⇒ 尝试提取 **JSON-RPC 错误码**。
	//   · 码是**整数**（低熵、可校验）⇒ 安全可外传
	//   · 码**缺失或非整数** ⇒ 什么都不加（退到纯状态码）
	if code, ok := jsonrpcErrorCodeFromBody(uerr.Body); ok {
		digest += fmt.Sprintf(" (code %d)", code)
	}
	return digest
}

// jsonrpcErrorCodeFromBody 从上游错误体里提取 **JSON-RPC 错误码**。
//
// ★ 只认**整数**码（JSON-RPC 2.0 规定 `code` 是整数）⇒
//
//	⇒ 提取出来的一定是**低熵、无自由文本**的 ⇒ 可安全外传。
//
// ★ 上游错误体可能是：
//
//	· `{"error":{"code":-32000,"message":"..."}}`（JSON-RPC 形状）
//	· `{"code":-32000,...}`（裸形状）
//	· 非 JSON（HTML 错误页／纯文本）⇒ 一律取不到 ⇒ false
func jsonrpcErrorCodeFromBody(body string) (int, bool) {
	if body == "" || len(body) > 4096 {
		return 0, false
	}
	var probe struct {
		Code  *int `json:"code"`
		Error *struct {
			Code *int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &probe); err != nil {
		return 0, false
	}
	if probe.Error != nil && probe.Error.Code != nil {
		return *probe.Error.Code, true
	}
	if probe.Code != nil {
		return *probe.Code, true
	}
	return 0, false
}

// rateLimitFor 返回工具的每分钟限额（工具级 > 类别级 > 默认级）。
func (g *Gateway) rateLimitFor(tool *Tool) int {
	if tool != nil && tool.RateLimitPerMin > 0 {
		return tool.RateLimitPerMin
	}
	if limit, ok := g.cfg.ClassRateLimits[classOf(tool)]; ok {
		return limit
	}
	return g.cfg.DefaultRateLimitPerMin
}

// retriesFor 返回工具的重试次数（写类不重试）。
func (g *Gateway) retriesFor(tool *Tool) int {
	if tool == nil {
		return 0
	}
	switch classOf(tool) {
	case ClassRead:
		return 1
	default:
		return 0
	}
}

// checkApproval 校验审批凭据。
//
// 审批凭据通过 `X-MCP-Approval: <approvalID>` 头传递；必须是已批准、未过期、
// 且主体匹配的审批记录。
func (g *Gateway) checkApproval(r *http.Request, id *Identity, tool *Tool) error {
	grantID := r.Header.Get("X-MCP-Approval")
	if grantID == "" {
		return fmt.Errorf("%w: tool %q requires an approval grant", ErrForbidden, tool.Name)
	}
	approval, err := g.store.GetApproval(r.Context(), grantID)
	if err != nil {
		return err
	}
	if approval == nil {
		return fmt.Errorf("%w: approval %q not found", ErrForbidden, grantID)
	}
	if approval.TenantID != id.TenantID {
		return fmt.Errorf("%w: approval belongs to another tenant", ErrForbidden)
	}
	if approval.Status != ApprovalApproved {
		return fmt.Errorf("%w: approval %q is %s", ErrForbidden, grantID, approval.Status)
	}
	// ★ 2026-12-25（第二轮批判式审计轮 R-F6）★：**审批必须绑定工具**。
	//
	//	修复前：`approval.Tool == ""` ⇒ **跳过**工具覆盖校验
	//	（`approval.Tool != "" && ...` 的短路）⇒ 一条**不指定工具**的
	//	审批可以放行**任意**工具（实测：一条 Tool="" 的审批放行了
	//	`memora__search_memory`）。
	//
	//	★ 为什么 `Tool=""` 是危险形状：`Approval.Tool` 由控制面
	//	  `POST /approvals` 的**请求体**决定 ⇒ 调用方可以留空 ⇒
	//	  「为 A 工具申请的审批」就变成了「万能审批」。
	//
	//	修法：审批必须显式覆盖目标工具（精确名或通配模式）⇒
	//	  `Tool == ""` 一律拒绝（fail-closed 方向）。
	if approval.Tool == "" {
		return fmt.Errorf("%w: approval %q does not cover any tool", ErrForbidden, grantID)
	}
	// ★ 2026-12-26（第三轮批判式审计轮 R3-1）★：**通配审批一律拒绝**。
	//
	//	创建侧已拒（`approvalToolIsExact`），这里再拒一次是为了
	//	**存量**审批：已落库的老审批里可能已经有 `Tool="*"` ⇒
	//	不拒 ⇒ 万能钥匙继续生效 ⇒ 修法不生效。
	//
	//	口径：审批是**运行时放行凭据** ⇒ 必须绑定到**一个**具体工具
	//	⇒ 与「工具允许表」那套通配语义（运维配置面）**刻意不同**。
	if !approvalToolIsExact(approval.Tool) {
		return fmt.Errorf("%w: approval %q covers a wildcard tool set", ErrForbidden, grantID)
	}
	if approval.Tool != tool.Name && !matchPattern(approval.Tool, tool.Name) {
		return fmt.Errorf("%w: approval %q does not cover tool %q", ErrForbidden, grantID, tool.Name)
	}
	if approval.ExpiresAt != nil && g.now().After(*approval.ExpiresAt) {
		return fmt.Errorf("%w: approval %q expired", ErrForbidden, grantID)
	}
	// ★ 2026-12-25（R-F6e）★：**审批凭据的主体绑定**。
	//
	//	修复前：`approval.Requester != "" && approval.Requester != id.UserID`
	//	⇒ `Requester == ""`（租户通用批）**跳过**主体校验 ⇒ 任意主体可用。
	//	实测 PROBE-L：`user-b` 拿着 `requester=""` 的审批成功调用了高敏工具。
	//
	//	修法：主体标识统一用 `approvalPrincipal(id)`（UserID 优先、
	//	无 UserID 回退 KeyID）⇒ 通用批（空 requester）**只对管理令牌
	//	身份生效**（`approvalPrincipal` 对 Admin 返回空串 ⇒ 相等 ⇒ 放行）；
	//	业务 key 的主体标识**永远非空** ⇒ 与空 requester 不等 ⇒ 拒绝。
	if approval.Requester != approvalPrincipal(id) {
		return fmt.Errorf("%w: approval %q belongs to another principal", ErrForbidden, grantID)
	}
	return nil
}

// isTimeout 判断上游错误是否为超时（context 截止 / 网络超时）。
//
// ★ 只用于**区分**（写进 data.timeout 与审计），**不改错误码** —— 既有的
//
//	上游错误（含超时）统一是 -32000。
func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

// toolNameOf 取工具名（工具未登记时退回调用方给的名字）。
func toolNameOf(tool *Tool, fallback string) string {
	if tool != nil && tool.Name != "" {
		return tool.Name
	}
	return fallback
}

// auditToolDenied 记录一次授权拒绝。
func (g *Gateway) auditToolDenied(id *Identity, tool, reason string) {
	g.audit.Record(auditEventForIdentity(id, AuditEvent{
		Kind:    AuditKindAuthz,
		Outcome: OutcomeDenied,
		Tool:    tool,
		Reason:  reason,
	}))
}

func (g *Gateway) auditToolDeniedForTool(ctx context.Context, id *Identity, adapter Adapter, tool *Tool, name, reason string) {
	g.audit.Record(auditEventForTool(ctx, id, adapter, tool, AuditEvent{
		Kind:    AuditKindAuthz,
		Outcome: OutcomeDenied,
		Tool:    name,
		Reason:  reason,
	}))
}

func auditEventForIdentity(id *Identity, event AuditEvent) AuditEvent {
	if id == nil {
		return event
	}
	if event.TenantID == "" {
		event.TenantID = id.TenantID
	}
	if event.SubjectUserID == 0 {
		event.SubjectUserID = id.SubjectUserID
	}
	if event.OrgID == "" {
		event.OrgID = id.OrgID
	}
	if event.UserID == "" {
		event.UserID = id.UserID
	}
	if event.KeyID == "" {
		event.KeyID = id.KeyID
	}
	if event.AgentID == "" {
		event.AgentID = id.AgentID
	}
	if event.ApplicationCode == "" {
		event.ApplicationCode = id.ApplicationCode
	}
	if event.ClientProfile == "" {
		event.ClientProfile = id.ClientProfile
		if event.ClientProfile == "" {
			event.ClientProfile = id.DefaultClientProfile
		}
	}
	if event.WorkloadID == "" {
		event.WorkloadID = id.WorkloadID
		if event.WorkloadID == "" {
			event.WorkloadID = event.ClientProfile
		}
	}
	if event.Team == "" {
		event.Team = id.OrgID
	}
	return event
}

func auditEventForTool(ctx context.Context, id *Identity, adapter Adapter, tool *Tool, event AuditEvent) AuditEvent {
	event = auditEventForIdentity(id, event)
	if event.Adapter == "" {
		event.Adapter = adapter.Name
	}
	if event.Capability == "" {
		event.Capability = effectiveCapability(ctx, adapter.Capability)
	}
	if event.Work == "" && len(adapter.Work) > 0 {
		// ★ 2026-12-26（第十一轮批判式审计轮 R11-2）★：**上游自述的自由文本
		//   不得进审计环**。
		//
		//	根因：`AuditEvent.Work` 的注释写它是「**bounded** service/tool
		//	  dimension」（有界维度）⇒ ⇒ 用它做分析维度（`AnalysisDimensionWork`）
		//	  ⇒ 但**填值**却直接取 `adapter.Work[0]` ⇒ ⇒ 而 `adapter.Work`
		//	  是**上游自述**的自由文本（第十轮 R10-3/R10-5 已确认它与
		//	  `Description` / `Tags` **同源同质**）⇒ ⇒ **不受信输入进了
		//	  审计环**。
		//
		//	实测 PROBE-R11-AUDIT：适配器 `Work:["work 56551681@qq.com"]`
		//	  ⇒ 审计事件 `work="work 56551681@qq.com"`（**原样**）
		//	  ⇒ ⇒ 而 `GET /mcp/control/audit` 与 `GET /mcp/control/audit/export`
		//	  （**NDJSON 长期留存面**）都原样回出 ⇒ ⇒ 上游的明文 PII
		//	  **落进了审计环**。
		//
		//	★ 为什么这条特别要紧（★ 与响应体面的差别 ★）：
		//	  响应体是**一次性**的 ⇒ 客户端拿到即走 ⇒ 而审计环是
		//	  **长期留存**的 ⇒ 且 `MCP_GATEWAY_AUDIT_FILE` 会**落盘**
		//	  ⇒ ⇒ **已落盘的明文不会被自动清洗** ⇒ ⇒ 泄密面比响应体**更宽**。
		//
		//	★ 修法：填值时**过脱敏器** ⇒ 与「适配器自由文本」那条
		//	  （第十轮 R10-3）**同款口径** ⇒ ⇒ 口径不再分裂。
		//	★ 边界：`Capability` / `Adapter` / `Tool` / `Sensitivity` 是
		//	  **结构化治理元数据** ⇒ **不动**（脱敏会破坏分析口径）。
		event.Work = maskAuditFreeText(adapter.Work[0])
	}
	if event.Sensitivity == "" {
		if tool != nil && tool.Sensitivity != "" {
			event.Sensitivity = tool.Sensitivity
		} else {
			event.Sensitivity = adapter.Sensitivity
		}
	}
	return event
}

// maskAuditFreeText 把一条**上游自述的自由文本**塞进审计环**之前**脱敏。
//
// ★ 2026-12-26（第十一轮批判式审计轮 R11-2）★：**审计环是长期留存面**。
//
//	根因：`AuditEvent.Work` 注释写它是「**bounded** dimension」
//	  ⇒ ⇒ 但填值取的是 `adapter.Work[0]` ⇒ ⇒ 那是**上游自述**的自由文本
//	  ⇒ ⇒ 与第十轮 R10-3 确认过的「适配器自由文本」**同源同质**
//	  ⇒ ⇒ 却**从未**过脱敏器 ⇒ ⇒ 明文 PII **落进审计环**
//	  ⇒ ⇒ 而审计环**落盘**（`MCP_GATEWAY_AUDIT_FILE`）⇒ ⇒ **长期留存**。
//
//	★ 为什么用**文本级**脱敏而不是结构级：审计字段是**标量字符串**
//	  ⇒ 结构级脱敏器（`MaskJSONResult`）对它没有意义 ⇒ ⇒ 与控制面
//	  `maskControlText` **同款**口径（`Redactor.Mask`）。
func maskAuditFreeText(text string) string {
	if text == "" {
		return text
	}
	// ★ 2026-12-26（第十二轮批判式审计轮 R12-2）★：审计环的脱敏器
	//   **必须**跟网关实例**同口径** ⇒ ⇒ 改成**方法**，由
	//   `auditEventForTool` 从 `*Gateway` 上取**实例的**脱敏器。
	//   ⇒ ⇒ 「配置关掉 PII 脱敏 ⇒ 审计环也照样遮」的口径分裂被消除。
	//
	//   ★ 但 `auditEventForTool` 是**无状态纯函数**（不持有 `*Gateway`）
	//   ⇒ ⇒ 这里退回到「**按本次配置**构造」的包级缓存。
	return auditRedactorFor(maskPIIEnabled()).Mask(text)
}

// maskAuditEventFreeText 在**审计事件写入前**统一脱敏自由文本。
//
// ★ 2026-12-26（第十三轮批判式审计轮 R13-3 / R13-4）★：**唯一的写入口闸**。
//
//	根因：历轮修法按**字段**逐个补脱敏（R11-2 的 `Work`、R5-4 的
//	  `Detail.error` …）⇒ ⇒ 而 `Tool` 与 `Detail.requested_tool`
//	  是**另外两个**入口 ⇒ ⇒ 从没被审过 ⇒ ⇒ 明文进审计环。
//
//	★ 为什么放在**写入前**这一个闸（而不是继续逐字段补）：
//	  审计环是**长期留存面**（`MCP_GATEWAY_AUDIT_FILE` 会落盘）
//	  ⇒ ⇒ **每一个**未来新增的自由文本字段都会重演同一个洞
//	  ⇒ ⇒ 在**唯一的写入口**统一脱敏 ⇒ 新字段**默认**就是安全的
//	  ⇒ ⇒ 这是「默认安全」而不是「默认不安全 + 逐条打补丁」。
//
//	★ 口径（**只**动自由文本，不动结构化治理元数据）：
//	  · `Tool` ⇒ 过脱敏器
//	    （★ 工具名＝`<adapter>__<上游原始名>` ⇒ 内嵌**上游自述的自由文本** ★）
//	  · `Method` ⇒ 过脱敏器
//	    （★ 第十三轮 R13-6：方法名**完全由客户端自填** ⇒ 且它在两条路上
//	      进审计环：`Method` 字段本身＋ `Reason`（见下）★）
//	  · `Reason` ⇒ 过脱敏器
//	    （★ 第十三轮 R13-6：`Reason` 绝大多数是**原因码**
//	      （`unauthorized` / `rate_limited` / `approval_created` …）
//	      ⇒ ⇒ 原因码**不受影响**（脱敏器认不出它们 ⇒ 逐字节原样 ★）
//	      ⇒ ⇒ 但**方法未找到**那条把**客户端自填的方法名**塞进了
//	        `Reason`（`method %q not supported`）⇒ ⇒ 那是**自由文本** ★）
//	  · `Detail` 的**字符串值** ⇒ 过脱敏器
//	    （★ `requested_tool` 是**用户自填**的工具名 ★）
//	  · `Detail` 的**嵌套容器**（`[]string` / `[]any` / `map[string]any`）
//	    ⇒ **递归**过脱敏器
//	    （★ 第十三轮 R13-7：`Detail.granted_scopes` 是 `[]string`
//	      ⇒ 而 **scope 字符串没有封闭词表校验** ⇒ 客户端能把任意文本
//	      写进 scope ⇒ ⇒ 第十三轮的「只遮字符串值」漏掉了它 ★）
//	  · Detail 键名和身份、应用、能力、工作维度也脱敏。租户和适配器保留寻址值。
//
// Record 也可由嵌入方直接调用，不能依赖工具调用链预处理 Work。
func maskAuditEventFreeText(ev AuditEvent) AuditEvent {
	ev.Work = maskAuditFreeText(ev.Work)
	if ev.Tool != "" {
		ev.Tool = maskAuditFreeText(ev.Tool)
	}
	if ev.Method != "" {
		ev.Method = maskAuditFreeText(ev.Method)
	}
	if ev.Reason != "" {
		ev.Reason = maskAuditFreeText(ev.Reason)
	}
	// ★ 2026-12-26（第十四轮批判式审计轮 R14-2）★：**身份维度位**也是
	//   **用户自填**的自由文本 ⇒ 必须过脱敏器。
	//
	//	根因：第十三轮的口径清单把 `UserID` / `OrgID` / `AgentID` 归为
	//	  「身份维度」⇒ ⇒ **不动** ⇒ ⇒ 而这三个位的来源是
	//	  **控制面 `POST /mcp/control/keys` 的请求体**
	//	  （`KeySpec.UserID` / `OrgID` / `AgentID`）⇒ ⇒
	//	  客户端可写**任意文本**（实测 PROBE-R14-E：`user_id="alice <邮箱>"`）
	//	  ⇒ ⇒ 而这些位会进**每一条**数据面审计事件
	//	  ⇒ ⇒ 且**随 NDJSON 落盘**（长期留存面）
	//	  ⇒ ⇒ 明文 PII **永久留存**。
	//
	//	★ 为什么这**不破坏**归因能力：
	//	  归因（谁调用）靠的是 `KeyID`（网关生成的 `key_<hash>`）
	//	  与 `SubjectUserID`（**数值**主体指纹，`json:"-"` ⇒ 不落盘）
	//	  ⇒ ⇒ `UserID` 是**展示维度**（分析报告的 `by_user` 分组）
	//	  ⇒ ⇒ 遮了它**只**影响「按原值分组」的检索
	//	  ⇒ ⇒ 与 R-L491-1 / R-L491-2 **同族**（不泄漏 vs 可按原值检索）⇒
	//	  ⇒ **本轮登记为取舍**（见 R-L492-2）。
	//
	//	★ 边界：`TenantID` / `KeyID` / `Capability` / `Sensitivity` /
	//	  `Adapter` ⇒ **不动**（结构化治理元数据 ⇒ 遮了破坏统计口径）。
	//	★ `Team` ＝ `OrgID` 的回退 ⇒ ⇒ 一并遮（否则同一份明文换个位再来）。
	if ev.UserID != "" {
		ev.UserID = maskAuditFreeText(ev.UserID)
	}
	if ev.OrgID != "" {
		ev.OrgID = maskAuditFreeText(ev.OrgID)
	}
	if ev.AgentID != "" {
		// Agent identifiers can contain PII even when free-text masking is disabled.
		ev.AgentID = auditRedactorFor(true).Mask(ev.AgentID)
	}
	if ev.Team != "" {
		ev.Team = maskAuditFreeText(ev.Team)
	}
	// ★ 2026-12-26（第十五轮批判式审计轮 R15-1）★：**应用／画像／负载**
	//   三个维度位与上面四个**同源** ⇒ ⇒ 一并遮。
	//
	//	根因：R14-2 的口径清单列了 `UserID` / `OrgID` / `AgentID` /
	//	  `Team` 四个位 ⇒ ⇒ 而**漏了** `ApplicationCode` /
	//	  `ClientProfile` / `WorkloadID` ⇒ ⇒ 而这三个位的来源是
	//	  **宿主 API key 的元数据**（`api_keys.application_code` /
	//	  `default_client_profile` ⇒ 经 `SharedCredential` 投影）
	//	  ⇒ ⇒ 客户端**可自填**（`POST /api/keys` 的请求体带
	//	  `application_code` / `default_client_profile` 两个自由文本字段）
	//	  ⇒ ⇒ 而它们会进**每一条**数据面审计事件
	//	  ⇒ ⇒ 且**随 NDJSON 落盘**（长期留存面）。
	//
	//	实测 PROBE-R15-A / PROBE-R15-F：
	//	  审计事件的 `application_code` / `client_profile` / `workload_id`
	//	  **明文** ⇒ ⇒ 落盘文件里**明文**。
	//
	//	★ 为什么与 R14-2 **同款**（不推翻）：
	//	  那四个位是「**控制面请求体**自填」⇒ ⇒ 这三个位是
	//	  「**宿主 key 元数据**自填」⇒ ⇒ 来源不同、**可攻击性同质**
	//	  ⇒ ⇒ 同一类（用户自填自由文本的维度位）⇒ ⇒ 同一口径。
	//
	//	★ 边界：`TenantID` / `KeyID` / `Capability` / `Sensitivity` /
	//	  `Adapter` ⇒ **不动**（结构化治理元数据 ⇒ 遮了破坏统计口径）。
	if ev.ApplicationCode != "" {
		ev.ApplicationCode = maskAuditFreeText(ev.ApplicationCode)
	}
	if ev.ClientProfile != "" {
		ev.ClientProfile = maskAuditFreeText(ev.ClientProfile)
	}
	if ev.WorkloadID != "" {
		ev.WorkloadID = maskAuditFreeText(ev.WorkloadID)
	}
	// ★ 2026-12-27（第十六轮批判式审计轮 R16-3）★：**能力域**也是
	//	**控制面自填**的自由文本 ⇒ ⇒ 与上面三位**同源**。
	//
	//	根因：R13-3 / R13-4 把脱敏闸前移到唯一的写入口
	//	  ⇒ ⇒ 方向完全正确 ⇒ ⇒ 但那条闸的**口径清单**把
	//	    `Capability` 列为「**结构化治理元数据** ⇒ 不动」
	//	  ⇒ ⇒ 而这个前提**不成立**：
	//	    `validateAdapterPolicy` 只校验 `Visibility` 与 `Sensitivity`
	//	  ⇒ ⇒ **能力域没有任何封闭词表校验**
	//	  ⇒ ⇒ 控制面 `POST /mcp/control/adapters` 可写入
	//	    `"capability":"cap <邮箱>"` ⇒ ⇒ 明文进审计环
	//	    ⇒ ⇒ **随 NDJSON 落盘**（长期留存面）。
	//
	//	实测 PROBE-R16-I：数据面 `tools/call` 的审计事件
	//	  `capability="<邮箱>"` ⇒ 落盘文件含明文。
	//
	//	★ 为什么遮 `Capability` **不破坏路由** ★：
	//	  能力路由读的是**注册面**（`effectiveCapability(ctx,
	//	  adapter.Capability)` ⇒ `adapter` 来自 `store.GetAdapter`
	//	  ⇒ ⇒ **不是**这里脱敏后的副本）⇒ ⇒ 出站
	//	  `X-MCP-Capability` 头**仍是原值** ⇒ ⇒ 路由行为**零变化**。
	//	  脱敏只作用于**审计环里那一份**（回显/分析用）。
	//
	//	★ 与「`Adapter` 位不遮」的**差别**（口径必须写清楚）★：
	//	  · `Capability`：**能力路由的取值**（`X-MCP-Capability`）
	//	    ⇒ ⇒ 内部读注册面 ⇒ ⇒ 遮回显副本零副作用 ✔
	//	  · `Adapter`：**寻址键**（路由按名匹配、`GET /adapters/{name}`
	//	    寻址、工具暴露名 `<adapter>__<tool>` 由它拼出）
	//	    ⇒ ⇒ 遮它**破坏契约** ⇒ ⇒ 本轮**只登记不代改**
	//	    （见遗留 R-L494-1）。
	//
	//	★ 合法能力域**逐字节原样**（脱敏器认不出 `code` / `memory` /
	//	  `agent` / `wiki` / `apikey` / `federation` / `reasoning`）
	//	  ⇒ ⇒ 分析面的「按能力域分面」口径**零变化** ✔
	if ev.Capability != "" {
		ev.Capability = maskAuditFreeText(ev.Capability)
	}
	if len(ev.Detail) == 0 {
		return ev
	}
	// ★ 第十四轮补漏 ★：键名脱敏改为逐层处理，并做同对象内防撞（见 maskAuditDetailKeys）。
	detail := maskAuditDetailKeys(ev.Detail)
	for k, v := range detail {
		// ★ 键名是**契约**（`requested_tool` / `reject_reason` / …）⇒ 原样。
		//
		// ★ 2026-12-26（第十四轮批判式审计轮 R14-4）★：但**契约词汇**原样
		//   ≠ **任意文本**原样。
		//
		//	根因：R12-4 / R13-5 的口径是「键名是契约 ⇒ 原样」
		//	  ⇒ ⇒ 而这个口径**过宽** ⇒ ⇒ 客户端可以把**任意文本**当键名
		//	  ⇒ ⇒ 明文 PII 从**键名位**漏出去（实测 PROBE-R14-C：
		//	  `detail` 的键名原样带着邮箱）。
		//
		//	修法：**键名也过脱敏器** ⇒ ⇒
		//	  · 契约词汇（`requested_tool` / `reject_reason` / `error` …）
		//	    ⇒ 脱敏器认不出 ⇒ ⇒ **逐字节原样**（契约保真 ★）
		//	  · PII 形状的键名 ⇒ ⇒ 被遮
		//	⇒ ⇒ 这是对 R12-4 口径的**限窄**（不是推翻）：
		//	  「键名原样」的口径从「**一切**键名原样」收窄为
		//	  「**不含 PII 形状**的键名原样」。
		detail[maskAuditFreeText(k)] = maskAuditDetailValue(v)
	}
	ev.Detail = detail
	return ev
}

// maskAuditDetailValue 递归脱敏审计 `Detail` 里的**一个值**。
//
// ★ 2026-12-26（第十三轮批判式审计轮 R13-7）★：**容器也要递归**。
//
//	根因：第十三轮的 R13-4 只遮 `Detail` 的**顶层字符串值**
//	  ⇒ ⇒ 而 `Detail` 的**嵌套容器**（`[]string` / `[]any` /
//	    `map[string]any`）**原样** ⇒ ⇒ 明文从**容器内部**漏出去。
//
//	★ 实测 PROBE-R13-Q（**生产可达**）：
//	  `POST /mcp/control/keys` 申请一个 scope＝`"mcp.weird/<邮箱>"`
//	  ⇒ ⇒审计事件的 `detail.granted_scopes`（`[]string`）
//	    **明文** ⇒ ⇒ 而 scope 字符串**没有封闭词表校验**
//	    （`IssueKey` 原样存 `spec.Scopes`）⇒ ⇒ 客户端可自由写入。
//
//	★ 口径：
//	  · `string` ⇒ 过脱敏器
//	  · `[]string` / `[]any` ⇒ **逐元素递归**（元素类型不变 ⇒ JSON 结构不变 ★）
//	  · `map[string]any` ⇒ **逐值递归**（**键名仍原样** ⇒ 契约位保真 ★）
//	  · 数字 / 布尔 / `nil` ⇒ **原样**（结构化计数与开关 ⇒ 遮了破坏统计口径 ★）
//
// maskAuditDetailKeys 对一个 Detail 对象的**键名**逐个脱敏，并保证同一对象内键名唯一。
//
// ★ 2026-12-26（第十四轮补漏）★：
//
//	① 顶层键名脱敏后，两个不同的 PII 键名会撞成同一个占位符
//	   ⇒ 后者覆盖前者 ⇒ 静默丢一条 detail（实测探针：len=1）。
//	   沿用 MaskJSONResult / R13-5 的「撞名追加 #2／#3 后缀」口径。
//	② 嵌套 map 的键名同样处理。
func maskAuditDetailKeys(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	used := make(map[string]bool, len(in))
	for k, v := range in {
		out[uniqueJSONKey(maskAuditFreeText(k), used)] = v
	}
	return out
}

func maskAuditDetailValue(v any) any {
	switch val := v.(type) {
	case string:
		return maskAuditFreeText(val)
	case []string:
		out := make([]string, len(val))
		for i, s := range val {
			out[i] = maskAuditFreeText(s)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = maskAuditDetailValue(item)
		}
		return out
	case map[string]any:
		// ★ 第十四轮补漏 ★：嵌套对象的**键名**此前原样保留（实测嵌套邮箱键名明文），
		//   与顶层键名同口径逐层脱敏，并防撞名。
		out := maskAuditDetailKeys(val)
		for k, item := range out {
			out[k] = maskAuditDetailValue(item)
		}
		return out
	default:
		// ★ 数字 / 布尔 / nil ⇒ 原样。
		return v
	}
}

// maskPIIEnabled 报告本次进程是否启用了 PII 脱敏。
//
// ★ 2026-12-26（第十二轮批判式审计轮 R12-2）★：**与 `mcp/env.go` 同源**。
//
//	`EnvMaskPII`（`MCP_GATEWAY_MASK_PII`）是**唯一**的开关
//	  ⇒ ⇒ 审计环的脱敏口径**必须**跟它一致
//	  ⇒ ⇒ 否则 `MCP_GATEWAY_MASK_PII=0` 时：
//	    · 响应面：**不遮** PII（运营显式选择）
//	    · 审计环：**照遮** ⇒ ⇒ 两个面**分裂** ⇒ 运维看着
//	      「响应里没有 PII」却发现审计文件里**全是**占位符
//	      ⇒ ⇒ 反过来推不出「审计里的 PII 是原始的」⇒ 口径不可解释。
//
//	★ 为什么**不**直接读 `os.Getenv`：
//	`mcp/env.go` 的 `envBool` 已经有**完整**的取值口径
//	  （`1/true/yes/on` 与 `0/false/no/off` 大小写不敏感）
//	  ⇒ ⇒ 这里复用**同一套**判断 ⇒ 两个面**不可能**再分裂。
func maskPIIEnabled() bool {
	return envBool(EnvMaskPII, true)
}

// auditRedactorFor 构造（或复用）审计环用的脱敏器。
//
// ★ 2026-12-26（第十二轮批判式审计轮 R12-2）★：**按 PII 开关**缓存两个实例。
//
//	★ 为什么缓存：**纯函数**（无状态）⇒ ⇒ 构造一次即可
//	  ⇒ ⇒ 避免每次审计事件都构造正则表。
var (
	auditRedactorOnce  sync.Once
	auditRedactorPII   *Redactor
	auditRedactorNoPII *Redactor
)

func auditRedactorFor(maskPII bool) *Redactor {
	auditRedactorOnce.Do(func() {
		auditRedactorPII = NewRedactor(true)
		auditRedactorNoPII = NewRedactor(false)
	})
	if maskPII {
		return auditRedactorPII
	}
	return auditRedactorNoPII
}

// ---------------------------------------------------------------------------
// 请求级能力域
// ---------------------------------------------------------------------------

// ctxKeyCapability 是请求级能力域在 context 里的键。
type ctxKeyCapability struct{}

// withCapability 把**已通过合法性校验**的请求级能力域写进上下文。
func withCapability(ctx context.Context, cap string) context.Context {
	if cap == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyCapability{}, cap)
}

// capabilityFromContext 取请求级能力域（空 = 本次请求未指定）。
func capabilityFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyCapability{}).(string)
	return v
}

// ctxKeyNotification 是「本次请求是 JSON-RPC notification」在 context 里的键。
type ctxKeyNotification struct{}

// withNotification 标记本次请求是 notification（无 `id` ⇒ 不可确认 ⇒
// **不得**回响应、**不得**记 `AuditKindCall`）。
//
// ★ 2026-12-26（第七轮批判式审计轮 R7-13）★：见 `HandleMCP` 里的说明。
func withNotification(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyNotification{}, true)
}

// isNotificationContext 判断本次请求是否 notification。
func isNotificationContext(ctx context.Context) bool {
	v, _ := ctx.Value(ctxKeyNotification{}).(bool)
	return v
}

// callAuditKind 返回本次调用该记的审计 kind。
//
// ★ notification 形态 ⇒ 记 `AuditKindProtocol`（协议层事件）
//
//	⇒ **不进** `AnalysisReport.Calls` / `SuccessRate` 口径
//	⇒ 协议噪声不再把真实成功率腰斩（R7-9 / R7-13）。
//
// ★ 正常调用 ⇒ 记 `AuditKindCall`（既有语义不变）。
func callAuditKind(ctx context.Context) string {
	if isNotificationContext(ctx) {
		return AuditKindProtocol
	}
	return AuditKindCall
}

// effectiveCapability 返回本次上游调用生效的能力域：
// **请求级 ?capability= 覆盖优先于适配器默认能力域**。
//
// 与既有 tools/mcp-gateway 的语义一致：既有实现把 x-mcp-capability 直接写在
// 入站请求头上再往下游透传 ⇒ 谁在最后改写头谁说了算；这里等价地让请求级
// 覆盖适配器默认。
func effectiveCapability(ctx context.Context, adapterCap string) string {
	if req := capabilityFromContext(ctx); req != "" {
		return req
	}
	return adapterCap
}

// ---------------------------------------------------------------------------
// 响应写出
// ---------------------------------------------------------------------------

// encodeRPCPayload 把 JSON-RPC 响应体编码进内存缓冲。
//
// ★★ 为什么**不**直接 json.NewEncoder(w).Encode(payload)（★ 旧实现 ★）★★
//
//	Encoder **直写** ResponseWriter ⇒ 一旦编码失败（出参不是合法 JSON），
//	**HTTP 头已经写出**（200）、**响应体却是空的**
//	⇒ 客户端收到「**HTTP 200 + 空响应体**」：既拿不到 result、也拿不到
//	  JSON-RPC error ⇒ **客户端无法判错**，只能当成功处理。
//	★ 实测形态：脱敏把**裸 JSON 数字**替换成**无引号**占位符 ⇒ JSON 非法
//	  ⇒ json.Marshal 报 "invalid character 'R'" ⇒ 旧路径吐 200 + bodyLen=0。
//
//	⇒ 现在**先在内存里编码成功再落头**：编码失败 ⇒ 走 writeRPCEncodeFailure
//	⇒ 改写 500 + JSON-RPC 内部错误（★ 绝不吐「200 + 空体」★）。
func encodeRPCPayload(payload any) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(payload); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeRPCEncodeFailure 写出「响应体编码失败」时的兜底响应。
//
// ★ 契约（四条）★
//
//	① **绝不**吐「200 + 空体」⇒ 结果路径（status < 400）一律提升为 500；
//	② **错误路径保留原状态码**（如 429 的「Retry-After 头 + -32002 +
//	   data.retry_after_ms」三件套契约不能因编码失败而丢失），
//	   但原状态码 < 400 时才提升为 500；
//	③ 兜底体**只含可编码字段**（int / string）⇒ 兜底本身**永不失败**；
//	④ id 只在**本身是合法 JSON** 时才带上 ⇒ 否则连兜底体都会编码失败。
//
//	★ 计数与日志：rpcEncodeErrorsTotal（mcp_gateway_rpc_encode_errors_total）
//	  ⇒ 运维能看出「出参不可编码」这件事发生过多少次，而不是只看到空体。
func writeRPCEncodeFailure(w http.ResponseWriter, status int, id json.RawMessage, kind string, cause error) {
	rpcEncodeErrorsTotal.Inc()
	slog.Error("mcp: json-rpc response encode failed",
		"kind", kind, "status", status, "err", cause)
	if status < http.StatusBadRequest {
		status = http.StatusInternalServerError
	}
	fallback := map[string]any{
		"jsonrpc": "2.0",
		"error": map[string]any{
			"code":    CodeInternalError,
			"message": "response encoding failed",
		},
	}
	if len(id) > 0 && json.Valid(id) {
		fallback["id"] = id
	}
	body, err := encodeRPCPayload(fallback)
	if err != nil {
		// ★ 兜底再失败（理论上不可达：字段全是 int / string）⇒ 落**纯文本常量**，
		//   仍**不**吐空体。
		body = []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"response encoding failed"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeRPCResult 写 JSON-RPC 成功响应。
//
// ★ 失败方向（★ 与网关整体的 fail-closed 方向一致 ★）：
// 出参编码失败 ⇒ **不**吐 200 + 空体 ⇒ 改写 500 + JSON-RPC 内部错误。
func writeRPCResult(w http.ResponseWriter, status int, id json.RawMessage, result json.RawMessage) {
	payload := map[string]any{"jsonrpc": "2.0", "result": result}
	if len(id) > 0 {
		payload["id"] = id
	}
	body, err := encodeRPCPayload(payload)
	if err != nil {
		writeRPCEncodeFailure(w, status, id, "result", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, rpcErr *RPCError) {
	writeRPCErrorWithHeaders(w, status, id, rpcErr, nil)
}

// writeRPCErrorWithHeaders 写 JSON-RPC 错误响应，并附带附加 HTTP 头。
//
// ★ 编码失败时的方向：保留**原状态码**与**已设置的头**（如 Retry-After），
//
//	只把响应体换成**可编码**的兜底错误体 ⇒ 仍不吐空体。
func writeRPCErrorWithHeaders(w http.ResponseWriter, status int, id json.RawMessage, rpcErr *RPCError, headers map[string]string) {
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	payload := map[string]any{"jsonrpc": "2.0", "error": rpcErr}
	if len(id) > 0 {
		payload["id"] = id
	}
	body, err := encodeRPCPayload(payload)
	if err != nil {
		writeRPCEncodeFailure(w, status, id, "error", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// errorHeaders 由错误体推导需要附带的 HTTP 头。
//
// ★ 目前只有限流需要：既有 tools/mcp-gateway 的 429 契约是
// 「HTTP 头 Retry-After（秒）+ JSON-RPC 错误码 -32002 + data.retry_after_ms
// （毫秒）」三者同源。既有客户端按头决定退避、按 data 做精细提示，
// 缺任何一个都会被判成异常响应 ⇒ 这里统一由错误体推导，不允许只给一半。
func errorHeaders(rpcErr *RPCError) map[string]string {
	if sec, ok := retryAfterSeconds(rpcErr); ok {
		return map[string]string{"Retry-After": sec}
	}
	return nil
}

// retryAfterMillis 把等待时长转成毫秒（至少 1ms），用于 retry_after_ms。
func retryAfterMillis(wait time.Duration) int {
	ms := int(wait.Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms
}

// retryAfterSeconds 从限流错误体推出 Retry-After 的秒数（向上取整，最小 1）。
func retryAfterSeconds(rpcErr *RPCError) (string, bool) {
	if rpcErr == nil || rpcErr.Code != CodeRateLimited || rpcErr.Data == nil {
		return "", false
	}
	ms, ok := rpcErr.Data["retry_after_ms"].(int)
	if !ok || ms <= 0 {
		return "", false
	}
	sec := int(math.Ceil(float64(ms) / 1000))
	if sec < 1 {
		sec = 1
	}
	return strconv.Itoa(sec), true
}

// maskToolForControl 给控制面**发现面**的工具条目套一层脱敏。
//
// ★ 2026-12-26（第六轮批判式审计轮 R6-4）★：**控制面的发现面也得脱敏**。
//
//	根因：第五轮（R5-6）只把 `tools/list`（**数据面**清单）纳入脱敏
//	⇒ 而控制面的 `GET /tools` 与 `GET /catalog` 是**另外两条**发现面
//	⇒ 它们回的是**注册面里登记的工具描述**
//	⇒ 而注册面里的描述来自**上游自己声明**（`autoRegister`
//	  ⇒ `MCP_GATEWAY_AUTO_REGISTER` **默认 true** ⇒ 生产默认开启）
//	⇒ ⇒ 上游在 `description` 里写一个邮箱 / 卡号
//	⇒ 就会被**登记进注册面** ⇒ 再由控制面两条发现面**原样**回给调用方
//	⇒ ⇒ 与数据面「清单面已脱敏」的既有口径**分裂**。
//
//	实测 PROBE-R6-J：登记一个 `description="reach someone@example.com now"`
//	的工具 ⇒ `GET /mcp/control/tools` 与 `GET /mcp/control/catalog`
//	**双双原样回出**该描述 ⇒ 邮箱**直达调用方**。
//
//	★ 口径：工具描述是**不可信输入** ⇒ 与数据面清单面**同口径**脱敏
//	  （结构化脱敏 ⇒ 键名与结构不动，只改值）。
//	★ 脱敏失败 ⇒ 交出**未脱敏**的原文会让本条修复形同虚设
//	  ⇒ ⇒ 失败时**清空描述**（fail-closed：宁可没有描述，
//	  也不给明文）⇒ 与 `maskForwardResult` 的 fail-closed 同方向。
func (g *Gateway) maskToolForControl(t Tool) Tool {
	if g == nil || g.redactor == nil {
		return t
	}
	// ★ 2026-12-26（第十三轮批判式审计轮 R13-2）★：**原始名**也是上游自述
	//   的**自由文本** ⇒ 必须与描述**同款**脱敏。
	//
	//	根因：R6-4 起的历轮修法只遮了 `Description`（＋ schema）
	//	  ⇒ 而 `RawName`（**上游自己声明的原始工具名**）**从未**被遮
	//	  ⇒ ⇒ 上游把工具名叫 `reach r12probe@example.com` ⇒
	//	  `GET /tools`、`GET /tools/{name}`、`GET /catalog`、`GET /routes`
	//	  **四面**原样回出 ⇒ ⇒ 而**同一个响应体**里的 `description`
	//	  **已被遮** ⇒ ⇒ **同一个对象、两条面、口径分裂**肉眼可见。
	//
	//	实测 PROBE-R13-C/F/L：`/routes` 与 `/catalog` 与 `/tools` 的
	//	  `raw_name` 全部明文。
	//
	//	★ 为什么遮 `RawName` **不破坏任何调用契约**：
	//	  客户端调工具用的是**暴露名**（`name`＝`<adapter>__<tool>`）
	//	  ⇒ `raw_name` 只是**附加信息** ⇒ 遮它零副作用。
	//	★ 边界：内部路由**仍取原样**（`ToolRawName` 读的是注册面，
	//	  不是这里脱敏后的副本）⇒ 路由行为**零变化**。
	t.Description = g.maskControlText(t.Description)
	t.RawName = g.maskControlText(t.RawName)
	// ★ 2026-12-26（第九轮批判式审计轮 R9-3）★：描述为空**不等于**
	//   schema 也无需脱敏 ⇒ schema **总是**要过结构感知脱敏器。
	t.InputSchema = g.maskToolSchema(t.InputSchema)
	return t
}

// maskAdapterForControl 给控制面**发现面**的适配器条目套一层脱敏。
//
// ★ 2026-12-26（第九轮批判式审计轮 R9-1）★：**R6-4 只覆盖了工具描述**。
//
//	根因：第六轮（R6-4）给控制面两条发现面（`GET /tools` 与 `GET /catalog`）
//	  套了脱敏 ⇒ 但脱敏的**对象**只有 `Tool.Description`
//	  ⇒ 而**适配器**自己也有两个自由文本字段：`Description` 与 `Instructions`
//	  ⇒ ⇒ 这两个字段**从来没有**过脱敏器
//	  ⇒ ⇒ 而它们的来源**同样是不可信输入**：
//	  · `Adapter.Description` / `Adapter.Instructions` 由**上游自己声明**
//	    （registry 同步的 `mapAdapter` ⇒ `rs.Description` ⇒ registry 服务的
//	      **上游自述**）
//	  · 或由控制面 `POST /adapters` 的请求体写入（**租户运维面**）
//	  ⇒ ⇒ 上游在适配器描述里写一个邮箱 ⇒ 就**直达调用方**
//	  ⇒ ⇒ 与「工具描述已脱敏」的既有口径**分裂**（同一个控制面，
//	    一类对象脱敏、另一类对象不脱敏）。
//
//	实测 PROBE-R9-A：适配器 `Description` / `Instructions` 含邮箱
//	  ⇒ `GET /mcp/control/catalog`、`GET /mcp/control/adapters`、
//	    `GET /mcp/control/adapters/{name}` **三面**同时原样回出
//	  ⇒ 而**同一次**请求里的**工具**描述**已被脱敏**（`[REDACTED_EMAIL]`）
//	  ⇒ ⇒ 口径分裂在**同一个响应体**里肉眼可见。
//
//	★ 口径：适配器描述与工具描述是**同一类不可信输入** ⇒ **同款**脱敏
//	  （只改值，键名与结构不动）。
//	★ 为什么**只改这两个字段**：适配器的其余字段（name / endpoint /
//	  capability / visibility …）都是**结构化**的治理元数据 ⇒ 不含自由文本
//	  ⇒ 脱敏它们只会破坏契约。
func (g *Gateway) maskAdapterForControl(a Adapter) Adapter {
	if g == nil || g.redactor == nil {
		return a
	}
	// ★ 2026-12-26（第十轮批判式审计轮 R10-5）★：**同类自由文本**一起遮。
	//
	//	根因：R9-1 只遮了 `Description` / `Instructions` 两个标量字段
	//	  ⇒ 而 `DisplayName`（展示名）与 `UseCases` / `Tags` / `Work`
	//	  （面向智能体的自由文本数组）**同样来自上游自述**
	//	  ⇒ ⇒ 它们的来源与可攻击性**完全同质**
	//	  ⇒ ⇒ 「一类对象脱敏、另一类字段不脱敏」⇒ **口径分裂**。
	//
	//	实测 PROBE-R10-D1：`DisplayName` / `UseCases` / `Tags` / `Work`
	//	  四处同时原样回出上游写的邮箱 ⇒ 而**同一个响应体**里的
	//	  `Description` 已是 `[REDACTED_EMAIL]` ⇒ 口径分裂肉眼可见。
	//
	//	★ 为什么 `DisplayName` 也要遮：它是**上游自述**的展示名
	//	  （registry 同步的 `mapAdapter` ⇒ `rs.Name`）
	//	  ⇒ 与 `Description` 同源 ⇒ 同样可能是邮箱 / 卡号。
	//
	//	★ 为什么**不改** `Name` / `Endpoint` / `Capability` / `Visibility` 等：
	//	  它们是**结构化的治理元数据** ⇒ 不是自由文本 ⇒ 脱敏会破坏契约。
	a.DisplayName = g.maskControlText(a.DisplayName)
	a.Description = g.maskControlText(a.Description)
	a.Instructions = g.maskControlText(a.Instructions)
	a.UseCases = g.maskControlTexts(a.UseCases)
	a.Tags = g.maskControlTexts(a.Tags)
	a.Work = g.maskControlTexts(a.Work)
	// ★ 2026-12-27（第十六轮批判式审计轮 R16-2）★：**能力域**也是
	//	**控制面自填**的自由文本 ⇒ ⇒ 与上面那六位**同源**。
	//
	//	根因：R10-5 的豁免判据是「`Name` / `Endpoint` / `Capability` /
	//	  `Visibility` 等是**结构化的治理元数据** ⇒ 不含自由文本」
	//	  ⇒ ⇒ 而这个前提**对 `Capability` 不成立**：
	//	  `validateAdapterPolicy` 只校验 `Visibility` 与 `Sensitivity`
	//	  ⇒ ⇒ **能力域没有任何封闭词表校验**
	//	  ⇒ ⇒ 控制面 `POST /mcp/control/adapters` 可写入
	//	    `"capability":"cap <邮箱>"` ⇒ ⇒ **明文进审计环**并
	//	    **随 NDJSON 落盘**（长期留存面）。
	//
	//	实测 PROBE-R16-I：数据面 `tools/call` 的审计事件
	//	  `capability="<邮箱>"` ⇒ 落盘文件含明文。
	//
	//	★ 为什么 `Capability` 可以遮而 `Name` 不遮 ★：
	//	  · `Capability` 是**能力路由的取值**（`X-MCP-Capability` 头）
	//	    ⇒ ⇒ 脱敏后的值只影响**回显**⇒ ⇒ 内部路由**仍取原样**
	//	    （`effectiveCapability(ctx, adapter.Capability)` 读的是
	//	      注册面，**不是**这里脱敏后的副本）⇒ ⇒ 路由行为**零变化**。
	//	  · `Name` 是**寻址键**（路由表按名匹配、`GET /adapters/{name}`
	//	    寻址、工具暴露名 `<adapter>__<tool>` 由它拼出）
	//	    ⇒ ⇒ 遮它**破坏契约** ⇒ ⇒ 本轮**只登记不代改**
	//	    （见遗留 R-L494-1：注册名应有封闭字符集 ⇒ 属**输入校验**类
	//	      ⇒ ⇒ 需 owner 裁决走哪条：收口字符集 vs 允许自由文本）。
	a.Capability = g.maskControlText(a.Capability)
	return a
}

// maskControlText 对控制面的一条自由文本做脱敏（空串原样返回）。
//
// ★ 2026-12-26（第九轮批判式审计轮 R9-1）★：抽出的小助手，让
//
//	`maskToolForControl` 与 `maskAdapterForControl` **共用同一条**脱敏路径
//	⇒ ⇒ 两个函数的口径**不会**再分裂（这正是第六轮那次分裂的成因）。
func (g *Gateway) maskControlText(text string) string {
	if g == nil || g.redactor == nil || text == "" {
		return text
	}
	return g.redactor.Mask(text)
}

// maskControlTexts 对控制面的一组自由文本逐条脱敏。
//
// ★ 2026-12-26（第十轮批判式审计轮 R10-5）★：与 `maskControlText` **同款**口径
// ⇒ ⇒ 标量与数组两种形态**不可能**再分裂。
func (g *Gateway) maskControlTexts(texts []string) []string {
	if g == nil || g.redactor == nil || len(texts) == 0 {
		return texts
	}
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = g.maskControlText(t)
	}
	return out
}

// maskAgentForControl 给控制面的**智能体**条目套一层脱敏。
//
// ★ 2026-12-26（第十一轮批判式审计轮 R11-3）★：**第三类对象**。
//
//		根因：第六轮（R6-4）遮了**工具**描述、第九轮（R9-1）遮了**适配器**
//		  的自由文本、第十轮（R10-3）补齐了适配器的**兄弟字段**
//		  ⇒ ⇒ 而**智能体**与**技能**这两个对象**从来没**过脱敏器
//		  ⇒ ⇒ 同一个控制面，**三类对象**里**两类**脱敏、**一类**不脱敏。
//
//		实测 PROBE-R11-AGENT：`POST /mcp/control/agents` 写入
//		  `description="desc 56551681@qq.com"` 与
//		  `system_prompt="sys 56551681@qq.com"`
//		  ⇒ `POST` 的**响应体**与 `GET /mcp/control/agents` 的**列表面**
//		  ⇒ 都**原样**回出 ⇒ ⇒ 明文 PII **直达调用方**。
//
//		★ 为什么智能体／技能也在口径内（★ 与 R9-1 同款判据 ★）：
//		  R9-1 定的口径是「自由文本的来源是**不可信输入**」⇒ 列举了两种：
//		  · **上游自述**（registry 同步 ⇒ `rs.Description`）
//		  · **租户运维面**（控制面 `POST` 的请求体写入）
//		  ⇒ ⇒ 智能体／技能**只有第二种来源**（控制面 `POST` 写入）
//		  ⇒ ⇒ 与适配器／工具**同口径** ⇒ ⇒ 该遮。
//
//		★ 为什么**只遮这两个字段**：
//		  · `Description` / `SystemPrompt`（智能体）／`Description` / `Manifest`（技能）
//		    ⇒ 自由文本 ⇒ 该遮。
//		  · `Name` / `ID` / `Model` / `AllowedTools` / `KeyIDs` / `Entry` / `Tools`
//		    ⇒ 结构化治理元数据 ⇒ **不遮**（遮了破坏契约）。
//		  ★ `SystemPrompt` 是**智能体的人设正文** ⇒ 它会被**读进模型上下文**
//	   ⇒ ⇒ 明文 PII 会**进模型** ⇒ ⇒ 遮它比遮描述更紧要。
func (g *Gateway) maskAgentForControl(a Agent) Agent {
	if g == nil || g.redactor == nil {
		return a
	}
	// ★ 2026-12-27（第十六轮批判式审计轮 R16-2）★：**注册名**也是
	//	**控制面自填**的自由文本 ⇒ ⇒ 与描述**同源**。
	//
	//	根因：R11-3 给智能体套了脱敏 ⇒ 但只遮 `Description` /
	//	  `SystemPrompt` ⇒ ⇒ 而 `Name`（**控制面请求体自填**）
	//	  被归为「结构化治理元数据」⇒ ⇒ 而那个前提**不成立**：
	//	  `handleCreateAgent` 只校验 `Name != ""` ⇒ ⇒ 无字符集约束
	//	  ⇒ ⇒ 控制面可写 `"name":"agent <邮箱>"` ⇒ ⇒
	//	  `GET /agents` **原样回出**。
	//
	//	实测 PROBE-R16-J：`GET /agents` 的 `name` 明文含邮箱。
	//
	//	★ 为什么遮 `Name` **不破坏寻址契约** ★：
	//	  智能体是**按 `ID`** 寻址的（`GetAgent(ctx, tenant, id)`
	//	  ⇒ `DELETE /agents/{id}` 也用 `r.PathValue("id")`）
	//	  ⇒ ⇒ `Name` **不是**寻址键 ⇒ ⇒ 遮它**零副作用**。
	//	  （★ 与工具 `Name` 的差别：工具是**按 `Name`** 寻址的 ⇒ ⇒
	//	    ⇒ 工具那个见 `maskToolForControl` 里的说明 ★）
	a.Name = g.maskControlText(a.Name)
	a.Description = g.maskControlText(a.Description)
	a.SystemPrompt = g.maskControlText(a.SystemPrompt)
	return a
}

// maskSkillForControl 给控制面的**技能**条目套一层脱敏。
//
// ★ 2026-12-26（第十一轮批判式审计轮 R11-3）★：与 `maskAgentForControl`
//
//	  **同款**口径 ⇒ ⇒ 两类对象**不可能**再分裂。
//
//		★ `Manifest` 是技能清单（`SKILL.md` 语义的结构化形式）
//		  ⇒ 它的**值**是自由文本 ⇒ 走**结构化**脱敏（键名原样）
//		  ⇒ ⇒ 而 `Manifest` 里的**键名**是契约（`name` / `entry` …）⇒ 原样。
func (g *Gateway) maskSkillForControl(s Skill) Skill {
	if g == nil || g.redactor == nil {
		return s
	}
	// ★ 2026-12-27（第十六轮批判式审计轮 R16-2）★：同款（智能体）。
	//
	//	技能按 **`ID`** 寻址（`GetSkill(ctx, tenant, id)`
	//	⇒ `DELETE /skills/{id}` 也用 `r.PathValue("id")`）
	//	⇒ ⇒ `Name` **不是**寻址键 ⇒ ⇒ 遮它**零副作用**。
	//
	//	实测 PROBE-R16-J：`GET /skills` 的 `name` 明文含邮箱。
	s.Name = g.maskControlText(s.Name)
	s.Description = g.maskControlText(s.Description)
	if len(s.Manifest) > 0 {
		// ★ 2026-12-26（第十二轮批判式审计轮 R12-4）★：**不得**用值级
		//   `MaskJSONResult` ⇒ 它**按设计**就改写**键名** ⇒ 改的是契约。
		//
		//	实测 PROBE-R12-F：manifest＝
		//	  `{"probe@example.com":"v","note":"probe@example.com"}`
		//	  ⇒ 旧路径回出 `{"[REDACTED_EMAIL]":"v","note":"[REDACTED_EMAIL]"}`
		//	  ⇒ ⇒ **键名被改写** ⇒ ⇒ 这正是 R11-1 在 `tools/list` 上
		//	  诊断出的**同一类**契约破坏 ⇒ ⇒ 而 R11-3 在**本函数**里
		//	  引入它 ⇒ ⇒ **自相矛盾**。
		//
		//	★ 口径：与 `tools/list`（R11-1）**同款**
		//	  ⇒ **键名**是契约 ⇒ 原样
		//	  ⇒ **值**是自由文本 ⇒ 过脱敏器
		//	  ⇒ ⇒ 与本轮 R12-1 / R12-3 **同一口径**。
		masked := maskManifestValues(g.redactor, string(s.Manifest))
		if json.Valid([]byte(masked)) {
			s.Manifest = json.RawMessage(masked)
		} else {
			// ★ fail-closed：脱敏结果不可解析 ⇒ **清空** manifest
			//   （宁可没有 manifest，也不交出未脱敏的原文）⇒ 与
			//   `maskToolSchema` 同方向。
			s.Manifest = nil
		}
	}
	return s
}

// maskApprovalForControl 给控制面的**审批**条目套一层脱敏。
//
// ★ 2026-12-26（第十三轮批判式审计轮 R13-1）★：**审批理由**是
//
//	  **用户自填**的自由文本 ⇒ 必须脱敏。
//
//		根因：历轮修法（R6-4 / R9-1 / R10-3 / R11-3 / R12-*）把控制面
//		  的**四类对象**都纳入了脱敏口径：
//		  · **工具**（`Description` / schema）—— R6-4 / R9-3
//		  · **适配器**（六个自由文本字段）—— R9-1 / R10-3
//		  · **智能体**（`Description` / `SystemPrompt`）—— R11-3
//		  · **技能**（`Description` / `Manifest`）—— R11-3 / R12-4
//		  ⇒ ⇒ 而**审批**（`Approval`）是**第五类对象**
//		  ⇒ ⇒ 它的 `Reason`（**申请理由**，**用户自己写**）
//		  ⇒ ⇒ **从来没被审过** ⇒ ⇒ 原样回出。
//
//		实测 PROBE-R13-A：`POST /mcp/control/approvals` 的响应体、
//		  `GET /mcp/control/approvals` 的列表面 ⇒ **两处都明文**。
//
//		★ 为什么「用户自填」也必须遮：
//		  审批理由是**租户运维/业务方**写的自由文本
//		  ⇒ ⇒ 里面写客户邮箱、身份证、手机号是**完全正常**的用法
//		  ⇒ ⇒ 而审批列表是**管理面**（`mcp.manage`）的常驻视图
//		  ⇒ ⇒ 明文会**长期停留**在运维屏幕上
//		  ⇒ ⇒ 与「上游自述」的自由文本**同源同质** ⇒ 同款脱敏。
//
//		★ 口径：只遮 `Reason`（**自由文本**）
//		  ⇒ `Tool` / `Requester` / `DecidedBy` / `Status` / `ID`
//		  是**契约与治理元数据** ⇒ **不动**
//		  （`Tool` 是**精确工具名**、用于审批闸匹配 ⇒ 遮了会破坏授权链）。
func (g *Gateway) maskApprovalForControl(a Approval) Approval {
	if g == nil || g.redactor == nil {
		return a
	}
	// ★ 2026-12-26（第十五轮批判式审计轮 R15-3）★：**申请人与裁决人**
	//   也是**用户自填**的自由文本 ⇒ 必须过脱敏器。
	//
	//	根因：R13-1 给控制面的**审批对象**列了「申请理由（`Reason`）」
	//	  ⇒ ⇒ 而**漏了** `Requester` / `RequesterSubject` / `DecidedBy`
	//	  ⇒ ⇒ 而这三个位的来源是**服务端按调用者身份推导**
	//	    （`approvalPrincipal(id)` / `approvalSubject(id)`）
	//	  ⇒ ⇒ 而那个身份里的 `UserID` 是**控制面请求体自填**的
	//	    （`POST /mcp/control/keys` 的 `user_id`）
	//	  ⇒ ⇒ 客户端可写**任意文本**（实测 PROBE-R15-M：
	//	    `requester: "alice <邮箱>"` ⇒ 创建响应与列表面**两处明文**）。
	//
	//	★ 为什么与 R13-1 **同款**（不推翻）：
	//	  R13-1 的判据是「**用户自填**的自由文本必须遮」
	//	  ⇒ ⇒ `Requester` / `DecidedBy` 的**取值**就是那个自填文本
	//	  ⇒ ⇒ 同一类 ⇒ ⇒ 同一口径。
	//
	//	★ 为什么遮它**不破坏授权链**：
	//	  审批闸的判定读的是**注册面**（`store.GetApproval`）
	//	  ⇒ ⇒ **不读**这份响应 ⇒ ⇒ 零授权语义变化
	//	  ⇒ ⇒ 与 R13-1 / R13-8 那些位**同款**口径（只遮**回出**的副本）。
	//
	//	★ 边界：`ID` / `TenantID` / `Tool` / `Status` / `ExpiresAt`
	//	  与时间戳 ⇒ **不动**
	//	  （`Tool` 是**精确工具名**、用于审批闸匹配 ⇒ 遮了会破坏授权链；
	//	    `ID` 是审批凭据的**寻址键** ⇒ 遮了客户端就调不动了）。
	a.Requester = g.maskControlText(a.Requester)
	a.RequesterSubject = g.maskControlText(a.RequesterSubject)
	a.DecidedBy = g.maskControlText(a.DecidedBy)
	a.Reason = g.maskControlText(a.Reason)
	return a
}

// maskKeyForControl 给控制面的**凭证**条目套一层脱敏。
//
// ★ 2026-12-26（第十三轮批判式审计轮 R13-8）★：**凭证的六个自由文本位**。
//
//	根因：控制面历轮把**工具／适配器／智能体／技能／审批**都纳入了脱敏口径
//	  ⇒ ⇒ 而**凭证**（`Key`）是**第六类对象**
//	  ⇒ ⇒ 它的六个**用户自填**位从没被审过 ⇒ ⇒ 原样回出。
//
//	实测 PROBE-R13-T：`POST /mcp/control/keys` 在这六个位里各写一个邮箱
//	  ⇒ ⇒ `GET /mcp/control/keys` 的**列表面**六处**明文**。
//
//	★ 为什么这六个位是自由文本（**不是**契约）：
//	  · `Scopes` —— scope **没有封闭词表校验**（`IssueKey` 原样存
//	    `spec.Scopes`）⇒ ⇒ 客户端可写任意文本 ⇒ ⇒ 而**授权判定**
//	    （`HasScope`）只做**精确相等**⇒ ⇒ 未知 scope **不授权**
//	    ⇒ ⇒ **遮它不改变任何授权语义**（★ 关键安全读数 ★）。
//	  · `AllowedTools` / `DeniedTools` / `AllowedAdapters` —— 允许表
//	    **支持通配语义**（`keyAllowsTool` 的通配匹配）⇒ ⇒ 这些位
//	    是**上游/运营自述**的工具名 ⇒ ⇒ 与 `Tool.RawName` **同源同质**。
//	  · `Name` —— 人写的凭证备注 ⇒ ⇒ 典型的「顺手写了客户邮箱」。
//	  · `AgentID` —— 智能体标识 ⇒ ⇒ 与 `Tool.AgentID` 同类。
//	  · `Bindings` 的**键名** —— 后端标识 ⇒ ⇒ 同上。
//
//	★ 口径：
//	  · 六个自由文本位 ⇒ 过脱敏器
//	  · `ID` / `Prefix` / `Status` / `TenantID` / `OrgID` / `UserID` /
//	    `ToolAllowEnforce` / `ExpiresAt` / 时间戳 ⇒ **原样**
//	    （标识与治理元数据）
//	  · `Bindings` 的**值**（bool）⇒ **原样**（开关）
//	    ⇒ ⇒ **键名**过脱敏器（它也是自由文本）
//
//	★ 为什么遮响应**不破坏授权链**：
//	  授权判定（`HasScope` / `keyAllowsTool` / `keyAllowsAdapter`）
//	  **读的是注册面**（`g.store.GetKey`）⇒ ⇒ **不是**这份响应
//	  ⇒ ⇒ 遮响应里的展示值**零行为变化**。
func (g *Gateway) maskKeyForControl(k Key) Key {
	if g == nil || g.redactor == nil {
		return k
	}
	k.Name = g.maskControlText(k.Name)
	k.AgentID = g.maskControlText(k.AgentID)
	// ★ 2026-12-26（第十四轮批判式审计轮 R14-5）★：**身份维度位**
	//   也是**用户自填**的自由文本 ⇒ 必须过脱敏器。
	//
	//	根因：R13-8 给控制面凭证对象列了「六个用户自填自由文本位」
	//	  （`Scopes` / `AllowedTools` / `DeniedTools` /
	//	  `AllowedAdapters` / `Name` / `AgentID` / `Bindings` 的键名）
	//	  ⇒ ⇒ 而**漏了** `UserID` 与 `OrgID`
	//	  ⇒ ⇒ 这两个位的来源是**控制面 `POST /mcp/control/keys` 的
	//	  请求体**（`KeySpec.UserID` / `OrgID`）⇒ ⇒ 客户端可写
	//	  **任意文本**
	//	  ⇒ ⇒ 而它们会进**写响应面**（`POST /keys` 201 的 `key` 对象）
	//	  **和**读出面（`GET /mcp/control/keys` 的列表面）
	//	  ⇒ ⇒ 两处都**明文**（实测 PROBE-R14-CTRL）。
	//
	//	★ 为什么遮它**不破坏**授权链：
	//	  授权判定**读注册面**（`store.GetKey` / `identityFromKeyRecord`）
	//	  ⇒ ⇒ **不读**这份响应 ⇒ ⇒ 零授权语义变化
	//	  ⇒ ⇒ 与 R13-8 那六个位**同款**口径（只遮**回出**的副本）。
	//
	//	★ 为什么与 R14-2（审计环侧遮身份维度位）**同款**：
	//	  同一个值在**两条出站面**上都明文 ⇒ ⇒ 遮审计环那一面
	//	  而留控制面那一面 ⇒ ⇒ **同一个洞**从另一条路出来
	//	  ⇒ ⇒ 本轮**两侧一起收口**。
	//
	//	★ 边界：`TenantID` / `KeyID` / `Status` / `Prefix` /
	//	  `ToolAllowEnforce` / `ExpiresAt` ⇒ **不动**
	//	  （结构化治理元数据 ⇒ 遮了破坏统计口径与生命周期判定）。
	k.UserID = g.maskControlText(k.UserID)
	k.OrgID = g.maskControlText(k.OrgID)
	k.Scopes = g.maskControlTexts(k.Scopes)
	k.AllowedTools = g.maskControlTexts(k.AllowedTools)
	k.DeniedTools = g.maskControlTexts(k.DeniedTools)
	k.AllowedAdapters = g.maskControlTexts(k.AllowedAdapters)
	if len(k.Bindings) > 0 {
		bindings := make(map[string]bool, len(k.Bindings))
		for backend, enabled := range k.Bindings {
			bindings[g.maskControlText(backend)] = enabled
		}
		k.Bindings = bindings
	}
	return k
}

// maskManifestValues 对 **manifest** 做**值级**脱敏（**键名原样**）。
//
// ★ 2026-12-26（第十二轮批判式审计轮 R12-4）★：**键名是契约**。
//
//	根因：值级 `MaskJSONResult` **按设计**就改写**键名**
//	  ⇒ ⇒ 对**数据载荷**是对的（载荷里键名带邮箱说明那**就是**一条邮箱）
//	  ⇒ ⇒ 但对**契约**是错的（键名是客户端按它取值的标识）
//
//	★ 实现：**逐字面量**改写（`maskJSONPreserving` 的同款思路）
//	  ⇒ ⇒ 键名**逐字节**保留、只有**值**被替换
//	  ⇒ ⇒ JSON **结构**不变。
func maskManifestValues(r *Redactor, raw string) string {
	if r == nil || raw == "" {
		return raw
	}
	// ★ 预筛：没有敏感形状 ⇒ **不改一个字节**。
	if !r.mayContainSensitiveEscaped(raw) {
		return raw
	}
	if !json.Valid([]byte(raw)) {
		// 非 JSON ⇒ 文本级脱敏（与既有回落一致）。
		return r.Mask(raw)
	}
	masked, ok := maskManifestPreserving(r, raw)
	if !ok {
		return r.Mask(raw)
	}
	return masked
}

// maskManifestPreserving 逐字面量重写 manifest，只替换**值**（键名原样）。
func maskManifestPreserving(r *Redactor, raw string) (string, bool) {
	var out strings.Builder
	out.Grow(len(raw))
	// ★ 2026-12-26（第十三轮批判式审计轮 R13-5）★：**键名防撞**。
	//
	//	键名被脱敏后可能与**同一对象**里的另一个键名撞名
	//	（实测形状：两个不同邮箱 ⇒ 都脱成 `[REDACTED_EMAIL]`）
	//	⇒ ⇒ 输出 JSON 出现**重复键**
	//	⇒ ⇒ RFC 8259 只说键「SHOULD be unique」⇒ 客户端按 map 解析时
	//	  **后者覆盖前者** ⇒ ⇒ **静默丢数据**。
	//
	//	★ 沿用 `MaskJSONResult` 的既有口径（第二轮 A-2c）：
	//	  **同一对象内**键名唯一 ⇒ 撞名时追加 `#2`／`#3` 后缀。
	//	★ 作用域是**每个对象**（不同对象的同名键是**合法** JSON）。
	scopes := []map[string]bool{}
	for i := 0; i < len(raw); {
		c := raw[i]
		switch {
		case c == '{':
			out.WriteByte(c)
			scopes = append(scopes, map[string]bool{})
			i++
		case c == '}':
			out.WriteByte(c)
			if len(scopes) > 0 {
				scopes = scopes[:len(scopes)-1]
			}
			i++
		case c == '"':
			end, ok := scanJSONStringEnd(raw, i)
			if !ok {
				return "", false
			}
			literal := raw[i:end]
			var value string
			if err := json.Unmarshal([]byte(literal), &value); err != nil {
				return "", false
			}
			// ★ 判定这是**键名**还是**值**：看**下一个非空白字节**是不是 `:`。
			j := end
			for j < len(raw) && isJSONSpace(raw[j]) {
				j++
			}
			isKey := j < len(raw) && raw[j] == ':'
			if isKey {
				// ★ 2026-12-26（第十三轮批判式审计轮 R13-5）★：
				//   **键名位**也可能携带 PII ⇒ 该遮。
				//
				//	根因：R12-4 把 manifest 从「值级 `MaskJSONResult`」
				//	  换成「逐字面量」⇒ ⇒ **键名**被**保住了**
				//	  ⇒ ⇒ 而键名本身是**上游自述的自由文本**
				//	  （manifest 由上游/租户运维写入）
				//	  ⇒ ⇒ PII 从**键名位**漏出去。
				//
				//	实测 PROBE-R13-L：manifest＝
				//	  `{"note":"…","probecat@example.com":"v"}`
				//	  ⇒ 回出键名仍是**明文**。
				//
				//	★ 为什么这次**遮键名**不破坏契约：
				//	  manifest 的键名**不被网关自身按名取用**
				//	  （全仓 `mcp/` 只有 `maskSkillForControl` 读它 ⇒ 只做脱敏）
				//	  ⇒ ⇒ 键名是**给人看的**自由文本，不是**机器依赖的**契约
				//	  ⇒ ⇒ 遮它零副作用。
				//	★ 对比：schema 的键名**必须**保真
				//	  （`properties` 的属性名是**入参契约**）
				//	  ⇒ ⇒ 两个面各按各的契约走（与 R12-1 同款口径）。
				//
				//	★ 口径：**键名**与**值**同款脱敏
				//	  ⇒ ⇒ 键名被遮后**可能**与另一个键名撞名
				//	  ⇒ ⇒ 沿用 `MaskJSONResult` 的「同对象内 `#2` 后缀」防撞
				//	  ⇒ ⇒ 不产生**重复键**（重复键 ⇒ 静默丢数据）。
				masked := r.Mask(value)
				// ★ 键名**总是**登记进作用域（★ 与 `MaskJSONResult` 同款 ★）
				//   ⇒ ⇒ 「原样保留的键名」也参与撞名检测
				//   ⇒ ⇒ 遮出来的占位符键名不会与既有键名撞上。
				if len(scopes) > 0 {
					masked = uniqueJSONKey(masked, scopes[len(scopes)-1])
				}
				if masked == value {
					out.WriteString(literal)
				} else {
					encoded, err := json.Marshal(masked)
					if err != nil {
						return "", false
					}
					out.Write(encoded)
				}
			} else {
				masked := r.Mask(value)
				if masked == value {
					out.WriteString(literal)
				} else {
					encoded, err := json.Marshal(masked)
					if err != nil {
						return "", false
					}
					out.Write(encoded)
				}
			}
			i = end
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), true
}

// maskToolSchema 给**发现面**（控制面与数据面）的工具输入 schema 套一层脱敏。
//
// ★ 2026-12-26（第九轮批判式审计轮 R9-3）★：**schema 里也有自由文本**。
//
//	根因：R6-4 脱敏了 `Tool.Description`，R9-1 脱敏了 `Adapter.Description`
//	  ⇒ 但**输入 schema**（`Tool.InputSchema`）一直是**原样**回出的
//	  ⇒ ⇒ 而 JSON Schema 的**每一个**子字段都可能带自由文本：
//	  `description` / `title` / `default` / `example` / `enum` 的字符串项
//	  ⇒ ⇒ 上游在 schema 的 `description` 里写邮箱 ⇒ 同样**直达调用方**
//	  ⇒ ⇒ 与「描述已脱敏」的既有口径**分裂**。
//
//	实测 PROBE-R9-I：工具的 `input_schema.properties.contact.description`
//	  含邮箱 ⇒ `GET /mcp/control/tools`、`GET /mcp/control/tools/{name}`、
//	  `GET /mcp/control/catalog` **三面**同时原样回出。
//
//	★ 2026-12-26（第九轮批判式审计轮 R9-5）★：**「结构化脱敏」不等于
//	  「schema 适用」** ⇒ 本函数**曾经**直接调 `MaskJSONResult`
//	  ⇒ 而 `MaskJSONResult` 是给**数据载荷**用的**值级**脱敏器
//	  ⇒ ⇒ 它对 schema 这个**结构文档**做的是**值级**处理
//	  ⇒ ⇒ 实测**四条**契约破坏（★ 每条都有 PROBE 证据 ★）：
//
//	  ① **键名被改写**（★ 最严重 ★）：`properties` 的属性名若带邮箱形状
//	    ⇒ 属性名被改成 `[REDACTED_EMAIL]`
//	    ⇒ ⇒ **客户端按 schema 生成的入参键名对不上**
//	    ⇒ ⇒ **这不是脱敏，这是改写契约**。
//	  ② **数字字面量被改成字符串**：`"minimum":9999999999999999`
//	    ⇒ `"minimum":"[REDACTED_BANKCARD]"` ⇒ **类型**从 number 变成 string
//	    ⇒ ⇒ JSON Schema 的**类型契约**破了（客户端的校验器会拒）。
//	  ③ **`required` 数组里的标识符被改写** ⇒ 与 `properties` 的键名
//	    **对不上** ⇒ 校验器报「required 指向不存在的属性」。
//	  ④ **`enum` 的取值被改写** ⇒ 客户端按 enum 选值 ⇒ 选到**不存在的值**。
//
//	★ 修法：走 `maskSchemaFreeText`（**结构感知**，见 `mcp/schema_mask.go`）
//	  ⇒ 只脱敏**自由文本取值位**（`description` / `title` / `$comment` /
//	    `deprecated` / `default` / `example` 的**字符串值**）
//	  ⇒ ⇒ **键名、`required` / `enum` / `const` / `pattern` 里的标识符、
//	    以及一切数字字面量** ⇒ 一律**原样保留**
//	  ⇒ ⇒ **schema 的结构与契约**逐字节保真（★ 客户端的校验器仍能用 ★）。
//
//	★ 为什么**不**用「值级 `MaskJSONResult`」：schema 是**契约**，
//	  数据载荷是**内容** ⇒ 两者对「键名/数字/标识符」的处理**必须相反**。
//
//	★ fail-closed：脱敏后**不可解析** ⇒ **清空整个 schema**
//	  （宁可没有 schema，也不交出未脱敏的原文）⇒ 与 `maskToolForControl`
//	  同方向。
//
// ★ 2026-12-26（第十一轮批判式审计轮 R11-1）★：**数据面也必须走这条**。
//
//	根因：R9-5 把「结构感知脱敏」接到了**控制面**（`maskToolForControl`）
//	  ⇒ 而**数据面**（`tools/list`）仍是「整份 payload 过**值级**
//	    `MaskJSONResult`」⇒ ⇒ **属性名 / `required` / `enum` / `minimum`
//	    全被改写** ⇒ ⇒ 与 R9-5 自己诊断出的**四条**契约破坏**完全同形**
//	  ⇒ ⇒ **第九轮的洞只补了控制面那一半**。
//
//	实测 PROBE-R11-SCHEMA：上游声明的 schema 含
//	  `properties` 的属性名带邮箱形状 ＋ `minimum:9999999999999999`
//	  ＋ `enum` 含邮箱 ＋ `required` 指向那个属性名
//	  ⇒ 数据面 `tools/list` 回出：
//	    `{"properties":{"[REDACTED_EMAIL]":{...},"count":{"minimum":"[REDACTED_BANKCARD]",...},
//	      "mode":{"enum":["[REDACTED_EMAIL]","b"],...}},"required":["[REDACTED_EMAIL]","count"]}`
//	  ⇒ ⇒ **四条契约破坏**同时出现（属性名改写 / 数字变字符串 /
//	    `enum` 取值改写 / `required` 标识符改写）
//	  ⇒ ⇒ 而**同一份 schema** 走控制面 `GET /mcp/control/tools/{name}`
//	    是**结构感知**的结果（属性名原样、`minimum` 仍是数字）
//	  ⇒ ⇒ **同一个上游、同一份 schema、两个面、两套结果** ⇒ 口径分裂。
//
//	★ 修法：数据面**在构造 ToolView 之前**先过 `maskToolSchema`
//	  ⇒ ⇒ payload 里的 schema 已经是**结构感知**的结果
//	  ⇒ ⇒ 后续的「整份 payload 过值级 `MaskJSONResult`」**不再**碰到
//	    schema 里的契约位（因为它们已经被结构感知脱敏器处理过了）
//	  ⇒ ⇒ **值级脱敏器**再也碰不到 `properties` 的键名与数字字面量
//	  ⇒ ⇒ 数据面与控制面**同一口径**。
//
//	★ 为什么**不能**只调一次值级脱敏器：值级脱敏器**按设计**就改写
//	  键名（载荷里键名带邮箱说明那**就是**一条邮箱）⇒ 对**数据载荷**
//	  是对的，但对 **schema** 完全相反 ⇒ ⇒ 必须在 schema 进入 payload
//	  **之前**用结构感知脱敏器把它**摘出来**处理。
func (g *Gateway) maskToolSchema(schema json.RawMessage) json.RawMessage {
	if g == nil || g.redactor == nil || len(schema) == 0 {
		return schema
	}
	masked := maskSchemaFreeText(g.redactor, string(schema))
	if !json.Valid([]byte(masked)) {
		// ★ fail-closed：脱敏结果不是合法 JSON ⇒ 不交出原文。
		return nil
	}
	if masked == string(schema) {
		return schema
	}
	return json.RawMessage(masked)
}
