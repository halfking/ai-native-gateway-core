package streaming

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/internal/auth"
	upstreampkg "github.com/kaixuan/llm-gateway-go/upstream"
)

// Health handler
//-----------------------------------------------------------------------------

// ResourceStatus represents the connection status of a resource (DB, Redis, etc).
type ResourceStatus struct {
	Connected bool   `json:"connected"`
	Latency   string `json:"latency,omitempty"`
	Error     string `json:"error,omitempty"`
	// Mode explains the readiness semantics when the connector is not a live
	// external dependency: "local" (lite storage: SQLite + local dirs carry
	// persistence) or "not_required" (optional in this runtime mode).
	Mode string `json:"mode,omitempty"`
}

// HealthResponse represents the health check response.
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	// 2026-08-29 扩 fields：/healthz 暴露 git_sha + build_seq + build_date，
	// 让 scripts/lifecycle/preflight.sh 的 /version 段能与切完后的 bundle version 比对。
	// 字段保持 minimal，仅 SSOT；不要把 internal versionInfoStruct 全部泄出去。
	GitSHA    string `json:"git_sha,omitempty"`
	BuildSeq  int    `json:"build_seq,omitempty"`
	BuildDate string `json:"build_date,omitempty"`
	// Ready 标识依赖是否就绪：DB ping + Redis ping 都通时 true。
	// 由 HealthHandler.ServeHTTP 在 anonymous 路径上设置（不暴露任何内网拓扑）。
	Ready       bool            `json:"ready"`
	Database    *ResourceStatus `json:"database,omitempty"`
	Redis       *ResourceStatus `json:"redis,omitempty"`
	Circuit     any             `json:"circuit,omitempty"`
	Concurrency any             `json:"concurrency,omitempty"`
	Proxy       map[string]any  `json:"proxy,omitempty"`
}

// HealthHandler returns health information including circuit breaker and limiter stats.
type HealthHandler struct {
	circuit *credential.Manager
	limiter *credential.Limiter
	proxy   *upstreampkg.ProxyResolver
	db      dbConnector
	redis   redisConnector
	// depsOptional marks the lite storage runtime: PostgreSQL is intentionally
	// bypassed (SQLite + local dirs), so h.db == nil is a configuration fact
	// rather than an init failure and must not fail readiness forever.
	depsOptional bool
	// Runtime identity is included in /version so a proxy can prove that it
	// switched to the warmed candidate rather than merely seeing a live port.
	runtimeRole string
	listen      string
}

// dbConnector interface for database ping check
type dbConnector interface {
	Ping(ctx context.Context) error
}

// redisConnector interface for Redis ping check
type redisConnector interface {
	Ping(ctx context.Context) error
}

// NewHealthHandler creates a new health handler.
func NewHealthHandler(cm *credential.Manager, l *credential.Limiter, proxy *upstreampkg.ProxyResolver, db dbConnector, redis redisConnector) *HealthHandler {
	return &HealthHandler{circuit: cm, limiter: l, proxy: proxy, db: db, redis: redis}
}

// SetRuntimeIdentity attaches non-sensitive process identity to /version.
// It is intentionally separate from the constructor because config and Redis
// are initialized at different points in the gateway composition root.
func (h *HealthHandler) SetRuntimeIdentity(role, listen string) {
	h.runtimeRole = role
	h.listen = listen
}

// SetDepsOptional marks the runtime as lite storage mode (PostgreSQL bypassed).
// Full mode keeps the historical fail-closed semantics; only the composition
// root may call this, exactly once at startup.
func (h *HealthHandler) SetDepsOptional(optional bool) {
	h.depsOptional = optional
}

func healthResourceStatus(parent context.Context, connector interface{ Ping(context.Context) error }) *ResourceStatus {
	if connector == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	start := time.Now()
	err := connector.Ping(ctx)
	status := &ResourceStatus{Connected: err == nil, Latency: time.Since(start).String()}
	if err != nil {
		status.Error = err.Error()
	}
	return status
}

// SetRedis updates the Redis connection for health checks (2026-07-08).
// Called after Redis is initialized in main.go.
func (h *HealthHandler) SetRedis(redis redisConnector) {
	h.redis = redis
}

func (h *HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 2026-08-29：按 path 分发：
	//   /version   仅 build metadata（version + git_sha + build_seq + build_date）
	//   /readyz    严格门：DB + Redis 都通才 200，否则 503。K8s readiness 用。
	//   /healthz   现有逻辑（anon 暴露 Ready，full=true 暴露 Circuit/Concurrency/Proxy 需 admin token）
	switch r.URL.Path {
	case "/version":
		h.serveVersion(w)
		return
	case "/readyz":
		h.serveReadyz(w, r)
		return
	}

	// 2026-08-29：/healthz 暴露 git_sha / build_seq / build_date / ready（DB+Redis 是否通）。
	// 字段保持 minimal，不暴露 internal versionInfoStruct 的全部内容；与
	// scripts/lifecycle/preflight.sh 的 /version 段配合，让客户级升级器能确认
	// 切完后的 binary 真的起来了，且依赖就绪。
	// 解析 version.json 时拿到 GitSHA / BuildSeq / BuildDate；与 BuildNumber() 复用同一路径。
	vInfo := resolveGatewayVersionInfo()
	resp := HealthResponse{
		Status:    "ok",
		Version:   vInfo.Version,
		GitSHA:    vInfo.GitSHA,
		BuildSeq:  vInfo.BuildSeq,
		BuildDate: vInfo.BuildDate,
	}

	// NET-007 fix: ?full=true 必须 admin token（完整的 LLM_GATEWAY_ADMIN_API_KEY
	// 校验由外层 AdminTokenMiddleware 完成；这里只拒绝"完全无 token"的情形）。
	//
	// ?full=true 会暴露 circuit.Stats() / limiter.Stats() / proxy.Status()
	// （含 18 个内网域名、credential 熔断状态等敏感信息），不应匿名访问。
	full := r.URL.Query().Get("full") == "true"
	if full {
		const expectedHeader = "Bearer "
		auth := r.Header.Get("Authorization")
		if len(auth) <= len(expectedHeader) || auth[:len(expectedHeader)] != expectedHeader {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("WWW-Authenticate", `Bearer realm="admin"`)
			w.WriteHeader(http.StatusUnauthorized)
			//nolint:errcheck
			w.Write([]byte(`{"error":"admin token required for full healthz"}`))
			return
		}
		resp.Circuit = h.circuit.Stats()
		resp.Concurrency = h.limiter.Stats()

		// Check database connection (2026-07-08: add resource status)
		if h.db != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			start := time.Now()
			dbErr := h.db.Ping(ctx)
			latency := time.Since(start)

			resp.Database = &ResourceStatus{
				Connected: dbErr == nil,
				Latency:   latency.String(),
			}
			if dbErr != nil {
				resp.Database.Error = dbErr.Error()
			}
		}

		// Check Redis connection (2026-07-08: add resource status)
		if h.redis != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			start := time.Now()
			redisErr := h.redis.Ping(ctx)
			latency := time.Since(start)

			resp.Redis = &ResourceStatus{
				Connected: redisErr == nil,
				Latency:   latency.String(),
			}
			if redisErr != nil {
				resp.Redis.Error = redisErr.Error()
			}
		}
	} else {
		// 匿名路径：DB + Redis ping 都通才算 ready=true。任一不通 → ready=false 但仍 200，
		// 让 L1 healthz 在依赖故障时仍能 serve 探针（K8s liveness 不应 fail），
		// 同时把 Ready=false 暴露给 readyz 端点做 L2 严格门。
		resp.Ready = h.dependenciesReady(r)
	}

	// NET-007 fix: proxy 字段也属于敏感信息（暴露 internal.example.com 等内网
	// 域名）。仅当 full=true 时才返回（与 circuit/concurrency 同样需要 admin token）。
	if full && h.proxy != nil {
		if status := h.proxy.Status(); status != nil {
			resp.Proxy = status
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	//nolint:errcheck // HTTP write error non-recoverable
	json.NewEncoder(w).Encode(resp)
}

// serveVersion — /version 端点：仅 build metadata，anon 可访问。
// scripts/lifecycle/preflight.sh 用它与切完后的 bundle version.json 比对。
func (h *HealthHandler) serveVersion(w http.ResponseWriter) {
	v := resolveGatewayVersionInfo()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	//nolint:errcheck
	json.NewEncoder(w).Encode(map[string]any{
		"version":      v.Version,
		"git_sha":      v.GitSHA,
		"build_seq":    v.BuildSeq,
		"build_date":   v.BuildDate,
		"module":       "llm-gateway-go",
		"runtime_role": h.runtimeRole,
		"listen":       h.listen,
	})
}

// serveReadyz — /readyz 端点：DB + Redis 都通才 200，否则 503。
// 严格门：与 /healthz 的 anon 路径区分——healthz 在 K8s liveness 中应 fail-open，
// readyz 在 readiness 中应 fail-closed（依赖故障时摘流量）。
//
// 2026-09-03: 返回结构同时包含 `database` 与 `redis` ResourceStatus 字段，
// 让前端 SystemStatusIndicator 的 D/R 徽章可以从这个匿名端点拿到真实
// 连通性，而不必依赖 /healthz?full=true (需要 admin token)。Error 字段
// 继续 strip，避免向匿名端点泄漏后端错误字符串。
func (h *HealthHandler) serveReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	// lite storage mode: PostgreSQL is bypassed by design, so readiness is
	// governed by the optional Redis dependency only (2026-09-05 audit B1 —
	// previously lite reported not_ready 503 forever).
	if h.depsOptional {
		resp := map[string]any{
			"status":   "ready",
			"mode":     "lite",
			"database": &ResourceStatus{Connected: true, Mode: "local"},
		}
		if h.redis != nil {
			redisStatus := healthResourceStatus(r.Context(), h.redis)
			if redisStatus != nil {
				redisStatus.Error = ""
			}
			resp["redis"] = redisStatus
			if redisStatus == nil || !redisStatus.Connected {
				resp["status"] = "not_ready"
				w.WriteHeader(http.StatusServiceUnavailable)
				//nolint:errcheck
				json.NewEncoder(w).Encode(resp)
				return
			}
		} else {
			resp["redis"] = &ResourceStatus{Connected: true, Mode: "not_required"}
		}
		w.WriteHeader(http.StatusOK)
		//nolint:errcheck
		json.NewEncoder(w).Encode(resp)
		return
	}

	dbStatus := healthResourceStatus(r.Context(), h.db)
	redisStatus := healthResourceStatus(r.Context(), h.redis)
	if dbStatus != nil {
		dbStatus.Error = "" // 不要向匿名端点泄漏 ping 错误细节
	}
	if redisStatus != nil {
		redisStatus.Error = ""
	}
	resp := map[string]any{
		"database": dbStatus,
		"redis":    redisStatus,
	}
	allReady := dbStatus != nil && dbStatus.Connected &&
		redisStatus != nil && redisStatus.Connected
	if allReady {
		resp["status"] = "ready"
		w.WriteHeader(http.StatusOK)
	} else {
		resp["status"] = "not_ready"
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	//nolint:errcheck
	json.NewEncoder(w).Encode(resp)
}

// dependenciesReady — 内部 helper：DB ping + Redis ping（任一失败返回 false）。
func (h *HealthHandler) dependenciesReady(r *http.Request) bool {
	// lite storage mode: the DB is intentionally nil (SQLite + local dirs);
	// only a configured-but-unreachable Redis blocks readiness (audit B1).
	if h.depsOptional {
		if h.redis == nil {
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		return h.redis.Ping(ctx) == nil
	}
	// DB and Redis are mandatory runtime dependencies. A nil connector means
	// initialization did not complete and must never be reported as ready.
	if h.db == nil || h.redis == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := h.db.Ping(ctx); err != nil {
		return false
	}
	ctx, cancel = context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	return h.redis.Ping(ctx) == nil
}

// healthVersionInfo 是 /healthz 暴露字段的子集（SSOT 来自 version.json）。
// 不要把这个 struct 直接暴露给客户端——只暴露 HealthResponse 字段。
type healthVersionInfo struct {
	Version   string
	GitSHA    string
	BuildSeq  int
	BuildDate string
}

// resolveGatewayVersionInfo reads the same instance-local override used by the
// gateway version loader, then falls back to the active release paths.
func resolveGatewayVersionInfo() healthVersionInfo {
	candidates := make([]string, 0, 3)
	if path := strings.TrimSpace(os.Getenv("LLM_GATEWAY_VERSION_FILE")); path != "" {
		candidates = append(candidates, path)
	}
	candidates = append(candidates,
		"/opt/llm-gateway-go/version.json",
		"version.json",
	)
	out := healthVersionInfo{
		Version:   "dev",
		GitSHA:    "unknown",
		BuildDate: "unknown",
	}
	for _, path := range candidates {
		if raw, err := os.ReadFile(path); err == nil {
			var v struct {
				Version   string `json:"version"`
				GitSHA    string `json:"git_sha"`
				BuildSeq  int    `json:"build_seq"`
				BuildDate string `json:"build_date"`
			}
			if err := json.Unmarshal(raw, &v); err == nil && v.Version != "" {
				out.Version = v.Version
				out.GitSHA = v.GitSHA
				out.BuildSeq = v.BuildSeq
				out.BuildDate = v.BuildDate
				return out
			}
		}
	}
	return out
}

// extractBearerToken returns the client credential presented by r.
//
// ★ 2026-10-26（Gemini 原生认证修复轮）：本函数此前只认
// `Authorization: Bearer` 与 `x-api-key`（Anthropic）两种形态 ⇒ 原生
// Gemini 客户端（x-goog-api-key 头 / ?key= query，形态见
// docs/vendor-formats/gemini.md §HTTP 形态 与 docs/供应商协议优化.md §8.3）
// 一律在这里拿到空串 ⇒ 401 missing_key。
//
// ⇒ 收口到 internal/auth.ExtractClientKey（唯一事实源），与 middleware/auth_mw.go
// 的全局静态 key 门**同源** ⇒ 两份实现不再漂移。
func extractBearerToken(r *http.Request) string {
	key, _ := auth.ExtractClientKey(r)
	return key
}

// insertRateLimitedPlaceholder ensures _request_logs_hot has a row before the
// rate-limit UPDATE writes its terminal fields. Used by the rate-limit
// early-return path (handler.go captureAndEmitRateLimited) which bypasses
// recordInitialRequestLog. Idempotent: INSERT … ON CONFLICT (request_id)
// DO UPDATE means a subsequent UPDATE still lands on the same row.
//
// 2026-08-26: introduced to plug the kimi-k3 / RPM queue blind spot —
// when the queue budget was exceeded the request returned 429/200 bytes
// but never landed in _request_logs_hot (only WAL + Redis trace did),
// producing "request log row not found, retaining Redis trace" warnings
// at FlushToPG. Mirrors the seed surface of recordInitialRequestLog
// without pulling in its 14-arg signature.
