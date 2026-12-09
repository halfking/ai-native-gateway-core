// Command gateway-v2 is the new Pipeline-based entry point for llm-gateway-go.
//
// ⚠️ 重要警告（P3-8 审计轮 2026-11-15）：
//
// 本二进制是**演示/测试专用入口**，禁止用于生产环境。原因：
//
//  1. 不支持 streaming（line 534-538 明确拒绝 stream=true）
//  2. 缺少 KeyConcurrentGate 并发执法（per-key 并发帽不生效）
//  3. 缺少并发观测（api_key_concurrency_minute 迁移 965 数据不写入）
//  4. tierDefaults 并发限制为死值（admin 面与文档宣称的动态配置失效）
//
// 若需生产部署，必须：
//   - 集成 streaming.NewKeyConcurrentGate() 及其 Wrap 逻辑
//   - 集成 bg.KeyConcurrencyStatsWriter 观测写入
//   - 或改用 cmd/gateway/main.go（生产就绪）
//
// 当前定位：展示新 Hook Pipeline 架构的完整工作流程，供集成测试和未来切流参考。
// 不替换/不修改 cmd/gateway/main.go（避免影响生产部署路径）。
//
// 用法：
//
//	LLM_GATEWAY_LISTEN=:8782 go run ./cmd/gateway-v2
//
// 区别于 cmd/gateway/main.go：
//   - 使用 domain.PipelineRequest + pipeline.RequestPipeline
//   - 集成所有新领域 Hook（core + cross-cutting）
//   - 通过 metadata 而非全局状态传递数据
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/logging"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/domain"                                           //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	agentecosystem "github.com/kaixuan/llm-gateway-go/domains/agent-ecosystem"           //nolint:depguard
	"github.com/kaixuan/llm-gateway-go/domains/authentication"                           //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/credential"                               //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"                              //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/cache"                              //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/compression"                        //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability"                      //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/security"                           //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	sessioninspector "github.com/kaixuan/llm-gateway-go/domains/hooks/session-inspector" //nolint:depguard
	sessionaudithook "github.com/kaixuan/llm-gateway-go/domains/hooks/sessionaudit"      //nolint:depguard
	"github.com/kaixuan/llm-gateway-go/domains/hooks/tools"                              //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/identity"                                 //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/integration"                              //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/pipeline"                                 //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/provider"                                 //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/routing"                                  //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/session"                                  //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/sessionaudit"                             //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/streaming"                                //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/transformation"                           //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/eventbus"
	"github.com/kaixuan/llm-gateway-go/internal/auth"
	"github.com/kaixuan/llm-gateway-go/internal/handlers/pluginapi"
	"github.com/kaixuan/llm-gateway-go/internal/mockprobe"
	"github.com/kaixuan/llm-gateway-go/internal/providers/mock"
	"github.com/kaixuan/llm-gateway-go/internal/shutdown"
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// v2Config 简化的 v2 配置
type v2Config struct {
	Listen             string
	APIKey             string // NET-002 fix: v2 现在也要求 API Key 中间件
	EnableCache        bool
	EnableSecurity     bool
	EnableAudit        bool
	EnableSessionAudit bool // 2026-06-27: session audit hook 独立开关
	EnableApprovalGate bool // 2026-06-27: approval gate 独立开关(v2 demo 默认关,需 DB+Redis)
	EnableObserv       bool
	EnableStreaming    bool

	// Mock Probe 通道（2026-09-24，docs/design/2026-09-23-mock-probe-channel）。
	// 四个值均从 config.Load() 同步（单一事实源：LLM_GATEWAY_MOCK_PROBE_*
	// env / yaml）。DatabaseURL 仅用于 mock_probe_history 落库，为空时
	// runner 只打指标不写历史。
	MockProbeEnabled          bool
	MockProbeHideInAdmin      bool
	MockProbeInterval         time.Duration
	MockProbeFailureThreshold int
	DatabaseURL               string

	// Plugin directory (R1.12 P0 integration)
	PluginsDir string

	// Plugin lifecycle admin token (LLM_GATEWAY_ADMIN_API_KEY)。activate/deactivate
	// 属状态变更端点，凭 Bearer 鉴权；为空时一律拒绝（fail-closed）。
	AdminAPIKey string
}

// loadConfig 加载配置
func loadConfig() *v2Config {
	cfg := &v2Config{
		Listen:             getEnv("LLM_GATEWAY_LISTEN", ":8782"),
		APIKey:             getEnv("LLM_GATEWAY_API_KEY", ""),
		EnableCache:        getEnv("LLM_GATEWAY_V2_CACHE", "true") == "true",
		EnableSecurity:     getEnv("LLM_GATEWAY_V2_SECURITY", "true") == "true",
		EnableAudit:        getEnv("LLM_GATEWAY_V2_AUDIT", "true") == "true",
		EnableSessionAudit: getEnv("LLM_GATEWAY_V2_SESSION_AUDIT", "true") == "true",
		EnableApprovalGate: getEnv("LLM_GATEWAY_V2_APPROVAL_GATE", "false") == "true",
		EnableObserv:       getEnv("LLM_GATEWAY_V2_OBSERV", "true") == "true",
		EnableStreaming:    getEnv("LLM_GATEWAY_V2_STREAMING", "true") == "true",
	}
	// Mock Probe 四字段：交给 config 包统一解析（env/yaml/钳制），v2 侧
	// 只取值不重复实现默认逻辑。
	full := config.Load()
	cfg.MockProbeEnabled = full.MockProbeEnabled
	cfg.MockProbeHideInAdmin = full.MockProbeHideInAdmin
	cfg.MockProbeInterval = full.MockProbeInterval
	cfg.MockProbeFailureThreshold = full.MockProbeFailureThreshold
	cfg.DatabaseURL = full.DatabaseURL

	// Plugin directory: prefer canonical LLM_GATEWAY_PLUGINS_DIR, fall back to
	// PLUGIN_DIR for handoff compatibility, default empty (plugins disabled).
	pluginsDir := os.Getenv("LLM_GATEWAY_PLUGINS_DIR")
	if pluginsDir == "" {
		pluginsDir = os.Getenv("PLUGIN_DIR")
	}
	cfg.PluginsDir = pluginsDir
	cfg.AdminAPIKey = getEnv("LLM_GATEWAY_ADMIN_API_KEY", "")

	// ✅ P0 修复 #2：清除环境变量中的敏感凭据，防止子进程继承或内存泄露
	// 配置已加载到内存结构后，立即从 os.Environ() 中清除明文凭据
	os.Unsetenv("LLM_GATEWAY_API_KEY")
	os.Unsetenv("LLM_GATEWAY_ADMIN_API_KEY")
	slog.Debug("credential environment variables cleared from process context")

	return cfg
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// fingerprintKey 返回 API Key 的不可逆指纹（SHA-256 前 16 位 hex）。
// 用于审计/观测关联，但不暴露原密钥。NET-002 fix。
func fingerprintKey(key string) string {
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

// authChain 构建 v2 网关的中间件链：recovery → requestid → auth → logging。
// CORS 由调用方在外面 Wrap（这样 preflight 才能在 auth 之前通过）。
//
// NET-002 fix: 修复前 v2 完全无中间件，任何人都能访问。
//
// 与 cmd/gateway 的差异：
//   - 这里的 auth 是简化版——只校验单个静态 API Key，不查 DB。
//   - 无 Prometheus 中间件（v2 是 demo 端口，不需要 metrics）。
func authChain(deps *v2Deps, cfg *v2Config) http.Handler {
	h := httpHandler(deps)
	// 注意：logging 中间件包外层、auth 包里层 —— 这样 401 请求也被记录
	// 到访问日志（运维可观测"被拒绝"流量）。
	if cfg.APIKey != "" {
		apiGate := simpleAPIKeyAuth(cfg.APIKey)(h)
		// Mock Probe 旁路（2026-09-24）：Bearer mock-probe-client 且路径
		// /mock/* 的探测请求绕过 X-API-Key 门直进 mux；端点自身仍有
		// auth.MockEndpoint 守卫（Bearer + scope 白名单）。子系统关闭时
		// 不旁路，/mock/* 请求走原鉴权后落 mux 404。
		h = auth.MockProbeBypass(deps != nil && deps.Config != nil && deps.Config.MockProbeEnabled, apiGate, h)
	} else {
		// API Key 未配置时显式警告，但允许通过（演示场景）。
		slog.Warn("v2 API key authentication disabled (LLM_GATEWAY_API_KEY not set)")
	}
	h = middleware.NewRequestIDMiddleware().Wrap(h)
	h = middleware.NewRecoveryMiddleware().Wrap(h)
	return h
}

// simpleAPIKeyAuth 轻量级 API Key 校验（Header: X-API-Key）。
// 使用 crypto/subtle.ConstantTimeCompare 防 timing attack。
func simpleAPIKeyAuth(expected string) func(http.Handler) http.Handler {
	expectedSum := sha256.Sum256([]byte(expected))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got := r.Header.Get("X-API-Key")
			gotSum := sha256.Sum256([]byte(got))
			if subtle.ConstantTimeCompare(gotSum[:], expectedSum[:]) != 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// v2Deps 集中管理所有依赖（便于测试替换）
type v2Deps struct {
	Config           *v2Config
	Pipeline         *pipeline.RequestPipeline
	EventBus         *eventbus.MemoryBus
	CacheStore       cache.Store
	AuditSink        audit.Sink
	AuditWriter      *audit.BatchWriter
	Metrics          *observability.Registry
	Tracer           observability.Tracer
	AgentReg         *agentecosystem.Registry
	CredentialStore  *credential.InMemoryStore
	CredentialHealth *credential.HealthChecker
	CredentialLimit  *credential.Limiter
	ProviderStore    *provider.InMemoryStore
	ProviderProber   *provider.Prober
	// 2026-06-27: SessionAudit Hook（sessionaudit domain）
	AuditDetector *sessionaudit.FastDetector
	AuditHook     *sessionaudithook.SessionAuditHook
	GateHook      *sessionaudithook.ApprovalGateHook
}

// buildPipeline 组装完整的 Pipeline（包含所有横切 + 核心 Hook）
func buildPipeline(deps *v2Deps) *pipeline.RequestPipeline {
	p := pipeline.NewRequestPipeline()

	// === Phase: Tracing (PreRouting, priority 1) ===
	if deps.Config.EnableObserv {
		p.AddStage(&pipeline.PipelineStage{
			Name: "tracing", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{observability.NewTracingHook(deps.Tracer)},
		})
	}

	// === Phase: Session Audit (PreRouting, priority 100) ===
	// 2026-06-27: 实时安全检测（敏感词 / PII / jailbreak / injection）。
	// 命中 NeedApproval 时由 ApprovalGateHook (priority 105) 拦截。
	if deps.Config.EnableSessionAudit && deps.AuditHook != nil {
		p.AddStage(&pipeline.PipelineStage{
			Name: "session_audit", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{deps.AuditHook},
		})
	}

	// === Phase: Approval Gate (PreRouting, priority 105) ===
	// 在 SessionAuditHook 之后；如需审批，返回 202 + approval_id。
	// v2 demo 默认关（无 DB+Redis）；生产用 cmd/gateway/main.go 走真实 PG + Redis。
	if deps.Config.EnableApprovalGate && deps.GateHook != nil {
		p.AddStage(&pipeline.PipelineStage{
			Name: "session_approval_gate", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{deps.GateHook},
		})
	}

	// === Phase: Security (PreRouting, parallel) ===
	if deps.Config.EnableSecurity {
		p.AddStage(&pipeline.PipelineStage{
			Name: "security", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{
				security.NewSecurityHook(settings.Global),
			},
		})
	}

	// === Phase: Provider Discovery (PreRouting) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "provider_discovery", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{
			provider.NewProviderDiscoveryHook(deps.ProviderStore, deps.ProviderProber),
		},
	})

	// === Phase: Credential Health (PreRouting) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "credential_health", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{
			credential.NewHealthCheckHook(deps.CredentialStore, deps.CredentialHealth),
		},
	})

	// === Phase: Cache lookup (PreRouting) ===
	if deps.Config.EnableCache {
		p.AddStage(&pipeline.PipelineStage{
			Name: "cache_lookup", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{cache.NewCacheLookupHook(deps.CacheStore)},
		})
	}

	// === Phase: Session Inspect (PreRouting) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "session_inspect", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{
			sessioninspector.NewInspectorHookWithConfig(nil), // nil → LoadConfig()
		},
	})

	// === Phase: Agent Discovery (PreRouting) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "agent_discovery", Phase: pipeline.PhasePreRouting, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{agentecosystem.NewAgentDiscoveryHook(deps.AgentReg)},
	})

	// === Phase: Routing (Routing) ===
	sticky := routing.NewStickyRouter(routing.NewRoundRobinRouter())
	p.AddStage(&pipeline.PipelineStage{
		Name: "routing", Phase: pipeline.PhaseRouting, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{routing.NewRoutingHook(sticky)},
	})

	// === Phase: Credential Limit (PostRouting) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "credential_limit", Phase: pipeline.PhasePostRouting, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{credential.NewLimiterHook(deps.CredentialLimit)},
	})

	// === Phase: Transform (Transform) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "transform", Phase: pipeline.PhaseTransform, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{
			transformation.NewTransformHook(
				transformation.NewSanitizer(),
				transformation.NewCompressor(4096),
			),
		},
	})

	// === Phase: Compression (Transform) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "compression", Phase: pipeline.PhaseTransform, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{compression.NewCompressionHook(compression.NewLCSCompressor(4096))},
	})

	// === Phase: Tool Interception (PostTransform) ===
	p.AddStage(&pipeline.PipelineStage{
		Name: "tools", Phase: pipeline.PhasePostTransform, Mode: pipeline.ModeSequential,
		Hooks: []pipeline.Hook{tools.NewToolInterceptionHook(tools.NewMetaToolInterceptor(""))},
	})

	// === Phase: Streaming (PostUpstream) ===
	if deps.Config.EnableStreaming {
		p.AddStage(&pipeline.PipelineStage{
			Name: "streaming", Phase: pipeline.PhasePostUpstream, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{streaming.NewStreamHook(streaming.NewSSEStreamer())},
		})
	}

	// === Phase: Audit (PostResponse) ===
	if deps.Config.EnableAudit {
		p.AddStage(&pipeline.PipelineStage{
			Name: "audit", Phase: pipeline.PhasePostResponse, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{audit.NewAuditLogHook(deps.AuditWriter)},
		})
	}

	// === Phase: Cache save (PostResponse) ===
	if deps.Config.EnableCache {
		p.AddStage(&pipeline.PipelineStage{
			Name: "cache_save", Phase: pipeline.PhasePostResponse, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{cache.NewCacheSaveHook(deps.CacheStore, 5*time.Minute)},
		})
	}

	// === Phase: Metrics (PostResponse) ===
	if deps.Config.EnableObserv {
		p.AddStage(&pipeline.PipelineStage{
			Name: "metrics", Phase: pipeline.PhasePostResponse, Mode: pipeline.ModeSequential,
			Hooks: []pipeline.Hook{observability.NewMetricsHook(deps.Metrics)},
		})
	}

	return p
}

// newDeps 创建默认依赖
func newDeps(cfg *v2Config) *v2Deps {
	cacheStore := cache.NewInMemoryStore()
	auditSink := audit.NewInMemorySink()
	auditWriter := audit.NewBatchWriter(auditSink, 100, 5*time.Second)
	metrics := observability.NewRegistry()
	tracer := observability.NewInMemoryTracer()
	agentReg := agentecosystem.NewRegistry()

	credStore := credential.NewInMemoryStore()
	credHealth := credential.NewHealthChecker(credStore)
	// 2026-06-26 migration: NewLimiter() no longer takes *InMemoryStore.
	// The migrated 4-layer Limiter is keyed by int (providerID, credentialID)
	// and uses NewWithLimits(global, pool, credential, identity) for
	// custom limits. We use the defaults — the gateway-v2 demo is
	// single-tenant with no production concurrency tuning.
	credLimiter := credential.NewLimiter()

	// 预置一个默认 credential 供 demo 使用
	_ = credStore.Save(&credential.Credential{
		ID: "default-cred", TenantID: "default", ProviderID: "default-openai", Model: "gpt-4o",
		EncryptedKey:  []byte("demo-encrypted-key"),
		Priority:      50,
		Status:        credential.StatusActive,
		MaxConcurrent: 10,
	})

	provStore := provider.NewInMemoryStore()
	provProber := provider.NewProber(provStore)

	// 预置一个默认 provider（gpt-4o）供 demo 使用
	_ = provStore.Save(&provider.Provider{
		ID:       "default-openai",
		Name:     "OpenAI",
		BaseURL:  "https://api.openai.com",
		Protocol: provider.ProtocolOpenAI,
		AuthType: "bearer",
		Models: []provider.ModelSpec{
			{Name: "gpt-4o", MaxContextTokens: 128000, SupportsStream: true, SupportsTools: true},
			{Name: "gpt-4", MaxContextTokens: 8192, SupportsStream: true, SupportsTools: true},
			{Name: "gpt-3.5-turbo", MaxContextTokens: 4096, SupportsStream: true},
			{Name: "claude-3-5-sonnet-20241022", MaxContextTokens: 200000, SupportsStream: true, SupportsTools: true},
		},
		TimeoutSec: 60,
	})

	// 2026-06-27 session audit: 初始化检测器并构造 Hook。
	// v2 demo 无 DB → ApprovalGateHook 的 mgr=nil；hook 仍能注册但
	// 审批创建会降级（仅日志，不阻断主流程）。生产用 cmd/gateway/main.go
	// 走真实 PG + Redis。
	auditDetector := sessionaudit.NewFastDetector(sessionaudit.DefaultDetectorConfig())
	eventBus := eventbus.NewMemoryBus(100)
	auditHook := sessionaudithook.NewSessionAuditHook(auditDetector, eventBus)
	gateHook := sessionaudithook.NewApprovalGateHook(nil, nil, eventBus)

	return &v2Deps{
		Config:           cfg,
		CacheStore:       cacheStore,
		AuditSink:        auditSink,
		AuditWriter:      auditWriter,
		Metrics:          metrics,
		Tracer:           tracer,
		AgentReg:         agentReg,
		CredentialStore:  credStore,
		CredentialHealth: credHealth,
		CredentialLimit:  credLimiter,
		ProviderStore:    provStore,
		ProviderProber:   provProber,
		EventBus:         eventBus,
		AuditDetector:    auditDetector,
		AuditHook:        auditHook,
		GateHook:         gateHook,
	}
}

// httpHandler 简化的 HTTP handler（演示用）
func httpHandler(deps *v2Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		env := domain.NewRequestEnvelope(ctx, &domain.RequestEnvelope{
			RequestID: fmt.Sprintf("req-%d", time.Now().UnixNano()),
			CreatedAt: time.Now(),
			GoContext: ctx,
		})

		// 模拟提取请求信息
		env.TenantID = r.Header.Get("X-Tenant-ID")
		env.SessionID = r.Header.Get("X-Session-ID")
		// NET-002 fix: 严禁把原始 API Key 注入 env.Metadata（会落到
		// 审计/观测/session 钩子的可序列化字段中）。改用 SHA-256 前 16 位
		// 指纹，便于关联但不泄露密钥。
		apiKey := r.Header.Get("X-API-Key")
		// Only populate user_content when the URL param is actually present (non-empty).
		// Storing "" for "absent" makes it impossible for downstream to distinguish
		// "client sent no q param" from "client explicitly sent q="".
		env.Metadata = map[string]any{
			"model":      r.URL.Query().Get("model"),
			"api_key_fp": fingerprintKey(apiKey),
		}
		if q := r.URL.Query().Get("q"); q != "" {
			env.Metadata["user_content"] = q
		}

		// 执行 Pipeline
		if err := deps.Pipeline.Execute(ctx, env); err != nil {
			w.Header().Set("Content-Type", "application/json")
			if env.StatusCode == 0 {
				env.StatusCode = 500
			}
			w.WriteHeader(env.StatusCode)
			// NET-002 fix: 不再把 err.Error() 回显给客户端（含内部路径、
			// 依赖服务地址等），只回通用错误 + request_id。详细错误保留
			// 在服务端日志供运维排查。
			slog.Error("v2 pipeline execute failed", "request_id", env.Envelope.RequestID, "err", err)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":      "internal error",
				"request_id": env.Envelope.RequestID,
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"request_id": env.Envelope.RequestID,
			"status":     "ok",
			"tenant_id":  env.TenantID,
		})
	})

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// /v1/chat/completions — OpenAI 兼容 chat completions 端点
	// (2026-06-29 端点补全 P0 第 1 步)
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeOpenAIError(w, http.StatusMethodNotAllowed,
				"method not allowed, use POST", "invalid_request_error")
			return
		}

		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Stream bool   `json:"stream"`
			User   string `json:"user,omitempty"`
		}
		// 2026-08-26 (P1-23 fix): hard cap + strict single-value via
		// decodeStrictJSON. Replaces the unbounded json.NewDecoder call.
		if ok, _ := decodeStrictJSON(w, r, &req, "openai"); !ok {
			return
		}
		if req.Model == "" {
			req.Model = "gpt-4o"
		}
		if len(req.Messages) == 0 {
			writeOpenAIError(w, http.StatusBadRequest,
				"messages array is required", "invalid_request_error")
			return
		}
		if req.Stream {
			writeOpenAIError(w, http.StatusBadRequest,
				"stream=true is not supported in gateway-v2 demo mode; set stream=false",
				"invalid_request_error")
			return
		}

		lastUser := ""
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "user" {
				lastUser = req.Messages[i].Content
				break
			}
		}

		ctx := r.Context()
		env := domain.NewRequestEnvelope(ctx, &domain.RequestEnvelope{
			RequestID: fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano()),
			CreatedAt: time.Now(),
			GoContext: ctx,
		})
		env.TenantID = r.Header.Get("X-Tenant-ID")
		env.SessionID = r.Header.Get("X-Session-ID")
		env.Metadata = map[string]any{
			"model":         req.Model,
			"user_content":  lastUser,
			"message_count": len(req.Messages),
			"stream":        req.Stream,
			"api_key_fp":    fingerprintKey(r.Header.Get("X-API-Key")),
		}
		if err := deps.Pipeline.Execute(ctx, env); err != nil {
			slog.Error("v2 chat/completions pipeline failed",
				"request_id", env.Envelope.RequestID, "err", err)
			// 遵循 env.StatusCode (security hook 设 403, 其他默认 500)
			statusCode := env.StatusCode
			if statusCode == 0 {
				statusCode = http.StatusInternalServerError
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statusCode)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message":    "internal error",
					"type":       "internal_error",
					"request_id": env.Envelope.RequestID,
				},
			})
			return
		}

		promptTokens := len(lastUser) / 4
		completionContent := fmt.Sprintf("[gateway-v2 demo] 收到模型 %s 的请求。最后一条 user 消息: %q。完整 Pipeline 已执行 17 stages。",
			req.Model, truncate(lastUser, 100))
		completionTokens := len(completionContent) / 4

		completionID := env.Envelope.RequestID
		resp := map[string]any{
			"id":      completionID,
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   req.Model,
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": completionContent,
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     promptTokens,
				"completion_tokens": completionTokens,
				"total_tokens":      promptTokens + completionTokens,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	// /v1/messages — Anthropic Messages API 兼容端点 (2026-06-29 端点补全第 4 步)
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeAnthropicError(w, http.StatusMethodNotAllowed,
				"method not allowed, use POST", "invalid_request_error")
			return
		}

		var req struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
			System    string `json:"system"`
			Messages  []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		// 2026-08-26 (P1-23 fix): hard cap + strict single-value via
		// decodeStrictJSON. Replaces the unbounded json.NewDecoder call.
		if ok, _ := decodeStrictJSON(w, r, &req, "anthropic"); !ok {
			return
		}
		if req.Model == "" {
			req.Model = "claude-3-5-sonnet-20241022"
		}
		if req.MaxTokens <= 0 {
			req.MaxTokens = 1024
		}
		if len(req.Messages) == 0 {
			writeAnthropicError(w, http.StatusBadRequest,
				"messages is required", "invalid_request_error")
			return
		}
		for _, m := range req.Messages {
			if m.Role == "system" {
				writeAnthropicError(w, http.StatusBadRequest,
					"messages must not contain 'system' role (use top-level 'system' field)",
					"invalid_request_error")
				return
			}
		}

		lastUser := ""
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "user" {
				lastUser = req.Messages[i].Content
				break
			}
		}

		ctx := r.Context()
		env := domain.NewRequestEnvelope(ctx, &domain.RequestEnvelope{
			RequestID: fmt.Sprintf("msg_%d", time.Now().UnixNano()),
			CreatedAt: time.Now(),
			GoContext: ctx,
		})
		env.TenantID = r.Header.Get("X-Tenant-ID")
		env.SessionID = r.Header.Get("X-Session-ID")
		env.Metadata = map[string]any{
			"model":         req.Model,
			"max_tokens":    req.MaxTokens,
			"system":        req.System,
			"user_content":  lastUser,
			"message_count": len(req.Messages),
			"api_key_fp":    fingerprintKey(r.Header.Get("X-API-Key")),
		}
		if err := deps.Pipeline.Execute(ctx, env); err != nil {
			slog.Error("v2 messages pipeline failed",
				"request_id", env.Envelope.RequestID, "err", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    "internal_error",
					"message": "internal error",
				},
			})
			return
		}

		inputTokens := (len(lastUser) + len(req.System)) / 4
		contentText := fmt.Sprintf("[gateway-v2 demo] 收到 Anthropic Messages API 请求。模型: %s, max_tokens: %d, system: %q。最后一条 user: %q。Pipeline 已完成。",
			req.Model, req.MaxTokens, truncate(req.System, 50), truncate(lastUser, 80))
		outputTokens := len(contentText) / 4

		resp := map[string]any{
			"id":            env.Envelope.RequestID,
			"type":          "message",
			"role":          "assistant",
			"content":       []map[string]any{{"type": "text", "text": contentText}},
			"model":         req.Model,
			"stop_reason":   "end_turn",
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  inputTokens,
				"output_tokens": outputTokens,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	// /v1/responses — OpenAI Responses API 兼容端点
	// (2026-06-29 端点补全 P0 第 5 步)
	//
	// OpenAI Responses API 格式 (2025 新版):
	//   request:  {"model": "gpt-4o", "input": "Hello"} 或
	//             {"model": "gpt-4o", "input": [{"role": "user", "content": "Hello"}]}
	//   response: {"id": "resp_...", "object": "response", "status": "completed",
	//              "output": [{"type": "message", "role": "assistant",
	//                          "content": [{"type": "output_text", "text": "..."}]}],
	//              "model": "...", "usage": {"input_tokens": N, "output_tokens": M}}
	mux.HandleFunc("/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeOpenAIError(w, http.StatusMethodNotAllowed,
				"method not allowed, use POST", "invalid_request_error")
			return
		}

		var req struct {
			Model     string          `json:"model"`
			Input     json.RawMessage `json:"input"`
			MaxTokens *int            `json:"max_tokens"`
		}
		// 2026-08-26 (P1-23 fix): hard cap + strict single-value via
		// decodeStrictJSON. Replaces the unbounded json.NewDecoder call.
		if ok, _ := decodeStrictJSON(w, r, &req, "openai"); !ok {
			return
		}
		if req.Model == "" {
			req.Model = "gpt-4o"
		}
		if len(req.Input) == 0 {
			writeOpenAIError(w, http.StatusBadRequest,
				"input is required", "invalid_request_error")
			return
		}

		// 提取 input 内容（字符串或数组）
		inputText := strings.TrimSpace(string(req.Input))
		if strings.HasPrefix(inputText, "[") {
			// 数组格式: [{"role": "user", "content": "..."}]
			var items []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal(req.Input, &items); err == nil && len(items) > 0 {
				// 取最后一个 user 内容
				for i := len(items) - 1; i >= 0; i-- {
					if items[i].Role == "user" {
						inputText = items[i].Content
						break
					}
				}
			}
		}
		inputText = strings.Trim(inputText, `"`)

		ctx := r.Context()
		env := domain.NewRequestEnvelope(ctx, &domain.RequestEnvelope{
			RequestID: fmt.Sprintf("resp_%d", time.Now().UnixNano()),
			CreatedAt: time.Now(),
			GoContext: ctx,
		})
		env.TenantID = r.Header.Get("X-Tenant-ID")
		env.SessionID = r.Header.Get("X-Session-ID")
		env.Metadata = map[string]any{
			"model":        req.Model,
			"user_content": inputText,
			"api_key_fp":   fingerprintKey(r.Header.Get("X-API-Key")),
		}
		if req.MaxTokens != nil {
			env.Metadata["max_tokens"] = *req.MaxTokens
		}
		if err := deps.Pipeline.Execute(ctx, env); err != nil {
			slog.Error("v2 responses pipeline failed",
				"request_id", env.Envelope.RequestID, "err", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message": "internal error", "type": "internal_error",
					"request_id": env.Envelope.RequestID,
				},
			})
			return
		}

		inputTokens := len(inputText) / 4
		outputText := fmt.Sprintf("[gateway-v2 demo] 收到 OpenAI Responses API 请求。模型: %s, input: %q。Pipeline 17 stages 已完成。",
			req.Model, truncate(inputText, 100))
		outputTokens := len(outputText) / 4

		resp := map[string]any{
			"id":         env.Envelope.RequestID,
			"object":     "response",
			"created_at": time.Now().Unix(),
			"status":     "completed",
			"model":      req.Model,
			"output": []map[string]any{
				{
					"type": "message",
					// 使用 msg_<nanos> 格式（与 resp_<nanos> 区分），避免双重前缀
					"id":   fmt.Sprintf("msg_%d", time.Now().UnixNano()),
					"role": "assistant",
					"content": []map[string]any{
						{
							"type":        "output_text",
							"text":        outputText,
							"annotations": []any{},
						},
					},
				},
			},
			"usage": map[string]any{
				"input_tokens":  inputTokens,
				"output_tokens": outputTokens,
				"total_tokens":  inputTokens + outputTokens,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	// /v1/completions — OpenAI 旧版 completions 端点 (legacy)
	// (2026-06-29 端点补全 P0 第 3 步)
	//
	// 与 /v1/chat/completions 类似但请求/响应格式更简单:
	//   request:  {"model": "...", "prompt": "Hello", "max_tokens": 16}
	//   response: {"id": "cmpl-...", "object": "text_completion", "choices": [{"text": "..."}], ...}
	mux.HandleFunc("/v1/completions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeOpenAIError(w, http.StatusMethodNotAllowed,
				"method not allowed, use POST", "invalid_request_error")
			return
		}

		var req struct {
			Model     string `json:"model"`
			Prompt    string `json:"prompt"`
			MaxTokens int    `json:"max_tokens"`
		}
		// 2026-08-26 (P1-23 fix): hard cap + strict single-value via
		// decodeStrictJSON. Replaces the unbounded json.NewDecoder call.
		if ok, _ := decodeStrictJSON(w, r, &req, "openai"); !ok {
			return
		}
		if req.Model == "" {
			req.Model = "gpt-3.5-turbo" // legacy default (matches demo provider)
		}
		if req.Prompt == "" {
			writeOpenAIError(w, http.StatusBadRequest,
				"prompt is required", "invalid_request_error")
			return
		}

		ctx := r.Context()
		env := domain.NewRequestEnvelope(ctx, &domain.RequestEnvelope{
			RequestID: fmt.Sprintf("cmpl-%d", time.Now().UnixNano()),
			CreatedAt: time.Now(),
			GoContext: ctx,
		})
		env.TenantID = r.Header.Get("X-Tenant-ID")
		env.SessionID = r.Header.Get("X-Session-ID")
		env.Metadata = map[string]any{
			"model":        req.Model,
			"user_content": req.Prompt,
			"max_tokens":   req.MaxTokens,
			"api_key_fp":   fingerprintKey(r.Header.Get("X-API-Key")),
		}
		if err := deps.Pipeline.Execute(ctx, env); err != nil {
			slog.Error("v2 completions pipeline failed",
				"request_id", env.Envelope.RequestID, "err", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message": "internal error", "type": "internal_error",
					"request_id": env.Envelope.RequestID,
				},
			})
			return
		}

		promptTokens := len(req.Prompt) / 4
		completionText := fmt.Sprintf("[gateway-v2 demo] 收到模型 %s 的 completions 请求。Prompt: %q。",
			req.Model, truncate(req.Prompt, 80))
		completionTokens := len(completionText) / 4

		resp := map[string]any{
			"id":      env.Envelope.RequestID,
			"object":  "text_completion",
			"created": time.Now().Unix(),
			"model":   req.Model,
			"choices": []map[string]any{
				{
					"text":          completionText,
					"index":         0,
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     promptTokens,
				"completion_tokens": completionTokens,
				"total_tokens":      promptTokens + completionTokens,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	// /v1/models — OpenAI 兼容的模型列表端点（2026-06-26 端点补全第一步）
	// 返回所有活跃 provider 的 model 列表，按 OpenAI API 格式:
	//   { "object": "list", "data": [{ "id": "...", "object": "model", ... }] }
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		providers, err := deps.ProviderStore.List()
		if err != nil {
			writeOpenAIError(w, http.StatusInternalServerError,
				err.Error(), "api_error")
			return
		}

		type openAIModel struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		}

		data := make([]openAIModel, 0)
		now := time.Now().Unix()
		for _, p := range providers {
			if p.Disabled {
				continue
			}
			for _, m := range p.Models {
				data = append(data, openAIModel{
					ID:      m.Name,
					Object:  "model",
					Created: now,
					OwnedBy: p.Name,
				})
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   data,
		})
	})

	// /v1/models/{model_id} — OpenAI 兼容的单模型查询端点
	// (2026-06-29 端点补全 P0 第 2 步)
	//
	// 返回 404 如果模型不存在。查询所有 provider + models 列表，匹配第一个。
	mux.HandleFunc("/v1/models/", func(w http.ResponseWriter, r *http.Request) {
		// 从路径提取 model_id: "/v1/models/gpt-4o" -> "gpt-4o"
		modelID := strings.TrimPrefix(r.URL.Path, "/v1/models/")
		if modelID == "" || strings.Contains(modelID, "/") {
			writeOpenAIError(w, http.StatusBadRequest,
				"model_id required", "invalid_request_error")
			return
		}

		providers, err := deps.ProviderStore.List()
		if err != nil {
			writeOpenAIError(w, http.StatusInternalServerError,
				err.Error(), "api_error")
			return
		}

		type openAIModel struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		}

		now := time.Now().Unix()
		for _, p := range providers {
			if p.Disabled {
				continue
			}
			for _, m := range p.Models {
				if m.Name == modelID {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(openAIModel{
						ID:      m.Name,
						Object:  "model",
						Created: now,
						OwnedBy: p.Name,
					})
					return
				}
			}
		}

		// OpenAI 格式错误: {"error": {"message": "...", "type": "...", "code": "model_not_found"}}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"message": fmt.Sprintf("The model '%s' does not exist", modelID),
				"type":    "invalid_request_error",
				"param":   "model",
				"code":    "model_not_found",
			},
		})
	})

	// /metrics: Prometheus 格式指标端点。
	// 暴露两部分:
	//   1. prometheus.DefaultGatherer —— compression 包注册的
	//      compression_triggered_total / compression_latency_seconds / compression_ratio
	//      (这些用 prometheus.DefaultRegisterer)
	//   2. deps.Metrics (自研 observability.Registry) —— requests_total 等
	//      序列化为 Prometheus 文本格式追加在后面
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", prometheusTextContentType)

		// 1. 标准 Prometheus 指标 (compression_*)
		stdHandler := promhttp.HandlerFor(prometheus.DefaultGatherer,
			promhttp.HandlerOpts{EnableOpenMetrics: false})
		stdHandler.ServeHTTP(w, r)

		// 2. 自研 Registry 指标 (requests_total 等) —— 追加为文本
		if deps.Metrics != nil {
			renderInMemoryMetrics(w, deps.Metrics)
		}
	})

	// Mock Probe 端点（2026-09-24，docs/design/2026-09-23-mock-probe-channel）。
	// 仅 MockProbeEnabled=true 时注册（关闭时 ServeMux 自然 404）；每个
	// 端点挂 auth.MockEndpoint 守卫（POST + Bearer mock-probe-client +
	// 供应商 scope 白名单）。协议矩阵：OpenAI Chat Completions（探测主
	// 通道，协议锁定）+ Anthropic Messages（管理/联调用，探测不经过）。
	// 4 个端点 = 2 供应商 × 2 协议；stream/non-stream 由请求体决定。
	if deps.Config != nil && deps.Config.MockProbeEnabled {
		mux.Handle("/mock/v1/chat/completions/fast", auth.MockEndpoint(mock.CodeFast, mock.ChatCompletionsFast()))
		mux.Handle("/mock/v1/chat/completions/slow", auth.MockEndpoint(mock.CodeSlow, mock.ChatCompletionsSlow()))
		mux.Handle("/mock/v1/messages/fast", auth.MockEndpoint(mock.CodeFast, mock.MessagesFast()))
		mux.Handle("/mock/v1/messages/slow", auth.MockEndpoint(mock.CodeSlow, mock.MessagesSlow()))
		slog.Info("mock probe endpoints registered",
			"paths", "/mock/v1/chat/completions/{fast,slow},/mock/v1/messages/{fast,slow}")
	}

	// Plugin API (R1.12 P0): read-only list/detail/manifests endpoints.
	// Only register when PluginsDir is configured; otherwise 404.
	if deps.Config != nil && deps.Config.PluginsDir != "" {
		registerPluginAPI(mux, deps.Config.PluginsDir, deps.Config.AdminAPIKey)
	}

	return mux
}

// registerPluginAPI wires read-only plugin list/detail/manifests endpoints
// plus auth-guarded lifecycle (activate/deactivate) endpoints.
// Does not start plugin processes; only exposes manifest metadata for frontend.
func registerPluginAPI(mux *http.ServeMux, pluginsDir, adminToken string) {
	handler := pluginapi.NewPluginAPIHandler(pluginsDir, nil)

	// GET /api/v1/plugins — list all plugins
	// GET /api/v1/plugins/ — list (with trailing slash)
	// GET /api/v1/plugins/manifests — consolidated JSON (Shell compatibility)
	// GET /api/v1/plugins/{id} — single plugin detail
	// POST /api/v1/plugins/{id}/activate — enable plugin (Bearer admin token)
	// POST /api/v1/plugins/{id}/deactivate — disable plugin (Bearer admin token)
	mux.HandleFunc("/api/v1/plugins", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		handler.ListPluginsHandler(w, r)
	})

	mux.HandleFunc("/api/v1/plugins/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/")

		// 生命周期端点（状态变更）先过 fail-closed Bearer 鉴权再分发；
		// 鉴权失败/未配置 admin token 一律 401（day3-e2e S6 契约）。
		if r.Method == http.MethodPost {
			switch {
			case isPluginLifecyclePath(path, "activate"):
				requireAdminBearer(adminToken, handler.ActivatePluginHandler)(w, r)
			case isPluginLifecyclePath(path, "deactivate"):
				requireAdminBearer(adminToken, handler.DeactivatePluginHandler)(w, r)
			default:
				http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			}
			return
		}

		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if path == "" {
			handler.ListPluginsHandler(w, r)
			return
		}
		if path == "manifests" {
			handler.ListPluginsHandler(w, r)
			return
		}
		handler.GetPluginHandler(w, r)
	})

	slog.Info("plugin API registered", "plugins_dir", pluginsDir,
		"endpoints", "/api/v1/plugins,/api/v1/plugins/{id},/api/v1/plugins/manifests,/api/v1/plugins/{id}/activate,/api/v1/plugins/{id}/deactivate",
		"lifecycle_auth", "fail-closed")
}

// isPluginLifecyclePath reports whether path is exactly "<pluginID>/<action>"
// with a valid single-segment plugin ID (mirrors pluginapi.pluginIDFromPath
// 的 ID 校验：拒绝 "."/".."/含分隔符，防路径穿越)。
func isPluginLifecyclePath(path, action string) bool {
	id, ok := strings.CutSuffix(path, "/"+action)
	if !ok || id == "" || id == "." || id == ".." ||
		strings.ContainsAny(id, "/\\") || filepath.Base(id) != id {
		return false
	}
	return true
}

// requireAdminBearer is a fail-closed middleware: only requests carrying
// "Authorization: Bearer <adminToken>" pass through. An unset/empty
// adminToken denies everything — 状态变更端点宁拒勿放。
// 常量时间比较防 timing attack（与 simpleAPIKeyAuth 同一约定）。
func requireAdminBearer(adminToken string, next http.HandlerFunc) http.HandlerFunc {
	expectedSum := sha256.Sum256([]byte(adminToken))
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		gotSum := sha256.Sum256([]byte(token))
		if adminToken == "" || subtle.ConstantTimeCompare(gotSum[:], expectedSum[:]) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"detail":"authentication required"}}`))
			return
		}
		next(w, r)
	}
}

// prometheusTextContentType is the standard Prometheus text exposition format.
const prometheusTextContentType = "text/plain; version=0.0.4; charset=utf-8"

// renderInMemoryMetrics serializes the v2 in-memory observability.Registry
// (Counters + Histograms) into Prometheus text format and writes it to w.
// This is appended after the standard promhttp output so /metrics shows both
// the compression_* metrics (prometheus.DefaultRegisterer) and the v2 pipeline
// counters (requests_total etc.).
func renderInMemoryMetrics(w http.ResponseWriter, reg *observability.Registry) {
	// Counters
	for _, c := range reg.Counters() {
		fmt.Fprintf(w, "# TYPE %s counter\n", c.Name)
		fmt.Fprintf(w, "%s%s %v\n", c.Name, renderLabels(c.Labels), c.Value)
	}
	// Histograms
	for _, h := range reg.Histograms() {
		fmt.Fprintf(w, "# TYPE %s histogram\n", h.Name)
		lbl := renderLabels(h.Labels)
		for i, b := range h.Buckets {
			fmt.Fprintf(w, "%s_bucket%s{le=\"%g\"} %d\n", h.Name, lbl, b, h.Counts[i])
		}
		fmt.Fprintf(w, "%s_bucket%s{le=\"+Inf\"} %d\n", h.Name, lbl, h.Counts[len(h.Buckets)])
		fmt.Fprintf(w, "%s_sum%s %g\n", h.Name, lbl, h.Sum)
		fmt.Fprintf(w, "%s_count%s %d\n", h.Name, lbl, h.Count)
	}
}

// renderLabels renders a label map as Prometheus {k="v",...} suffix,
// or empty string if nil/empty.
func renderLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	// deterministic order
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString("=\"")
		b.WriteString(labels[k])
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func main() {
	// rule 71：结构化 JSONL + 规范字段（此前为 Text handler）。
	logger := logging.NewServiceLogger(slog.LevelInfo)
	cfg := loadConfig()
	deps := newDeps(cfg)
	deps.Pipeline = buildPipeline(deps)

	logger.Info("gateway-v2 starting", "listen", cfg.Listen, "stages", len(deps.Pipeline.Stages()))
	// 设计 §四 Step 2：启动时打印 mock probe 4 个配置值（debug 级）。
	slog.Debug("mock probe config",
		"enabled", cfg.MockProbeEnabled,
		"hide_in_admin", cfg.MockProbeHideInAdmin,
		"interval", cfg.MockProbeInterval.String(),
		"failure_threshold", cfg.MockProbeFailureThreshold)

	// 优雅退出
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := &http.Server{
		Addr: cfg.Listen,
		// NET-002 fix: 复用 cmd/gateway 的中间件链 —— recovery / requestid /
		// cors / auth / logging。修复前 v2 端完全裸奔。
		//
		// 超时：参考 cmd/gateway 的值，但 WriteTimeout 调大（演示环境可能
		// 需要长时间 SSE 流）。ReadHeaderTimeout 仍必须设置防 Slowloris。
		Handler:           middleware.NewCORSMiddleware(getEnv("LLM_GATEWAY_CORS_ORIGINS", "http://localhost:5173")).Wrap(authChain(deps, cfg)),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       120 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	// 启动竞态修复（audit P3）：先显式 net.Listen 建立监听，再启动 mock
	// probe runner——保证探测首轮发出时网关入口已绑定，首轮探测不会因
	// 入口未就绪而记脏失败。监听建立后、Serve 开始 accept 前到达的连接
	// 由内核 accept 队列兜住，不丢。
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		logger.Error("server failed", "err", err)
		os.Exit(1)
	}

	// Mock Probe runner（2026-09-24）：默认不启动；启用时可选挂 PG 历史
	// 落库（无 DATABASE_URL 则只打指标）。注册 shutdown.Manager 为
	// NonStream kind，停机顺序"先停 runner → 关 mux"。
	var probeRunner *mockprobe.Runner
	var probePool *pgxpool.Pool
	if cfg.MockProbeEnabled {
		probeRunner, probePool = startMockProbeRunner(ctx, cfg)
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		logger.Info("shutting down")
		// 先停 mock probe runner（排空历史写入），再关 HTTP 服务。
		if probeRunner != nil {
			// 停机预算分账（audit P3）：先 cancel runner 的运行 ctx 使在途
			// 探测（单次自带 probeTimeout 超时）即刻收敛，再为历史排空单独
			// 给 5s 预算——不再与在途探测共享同一个 10s 总预算互相挤占。
			cancel()
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
			probeRunner.Stop(drainCtx)
			drainCancel()
			// pgxpool 释放（audit P3）：历史排空完成后关闭连接池。
			if probePool != nil {
				probePool.Close()
			}
		}
		_ = deps.AuditWriter.Close()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		shutdownCancel()
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server failed", "err", err)
		os.Exit(1)
	}
}

// startMockProbeRunner 装配并启动 mock probe 子系统（cfg.MockProbeEnabled
// 已为 true）。DB 不可达时降级为"只打指标"并继续——探测主诉是链路自检，
// 历史落库是附属能力，不应因 PG 抖动阻塞启动。返回的 pgxpool（可能为
// nil）由调用方在停机序列负责 Close（历史排空之后）。
func startMockProbeRunner(ctx context.Context, cfg *v2Config) (*mockprobe.Runner, *pgxpool.Pool) {
	var history *mockprobe.HistoryStore
	var pool *pgxpool.Pool
	if cfg.DatabaseURL != "" {
		poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
		if err != nil {
			slog.Warn("mock probe: invalid DATABASE_URL, history disabled", "err", err)
		} else {
			poolCfg.MaxConns = 2 // 历史写入是单 goroutine 低频路径
			p, err := connectDBWithRetry(ctx, poolCfg)
			if err != nil {
				slog.Warn("mock probe: DB pool unavailable, history disabled", "err", err)
			} else {
				pool = p
				history = mockprobe.NewHistoryStore(ctx, p)
			}
		}
	} else {
		slog.Warn("mock probe: DATABASE_URL not set, history writes disabled (metrics only)")
	}
	client := mockprobe.NewClient(mockprobe.BaseURLFromListen(cfg.Listen))
	mgr := shutdown.NewManager()
	runner := mockprobe.NewRunner(client, cfg.MockProbeInterval, cfg.MockProbeFailureThreshold, history, mgr)
	if !runner.Start(ctx) {
		slog.Warn("mock probe runner failed to start (shutdown in progress?)")
	}
	return runner, pool
}

// connectDBWithRetry attempts to connect to PostgreSQL with exponential backoff.
// P0 Fix: Addresses connection_refused issue by retrying up to 3 times
// with delays of 1s, 2s, 4s between attempts to handle transient network issues.
// Returns the pool on success, or the last error after all retries exhausted.
func connectDBWithRetry(ctx context.Context, poolCfg *pgxpool.Config) (*pgxpool.Pool, error) {
	const maxAttempts = 3
	var lastErr error
	
	for attempt := 0; attempt < maxAttempts; attempt++ {
		pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
		if err == nil {
			if attempt > 0 {
				slog.Info("database connection successful after retry",
					"attempt", attempt+1,
					"total_attempts", maxAttempts)
			}
			return pool, nil
		}
		
		lastErr = err
		
		// Don't sleep after the last attempt
		if attempt < maxAttempts-1 {
			// Exponential backoff: 1s, 2s, 4s
			backoff := time.Duration(1<<uint(attempt)) * time.Second
			slog.Warn("database connection failed, retrying",
				"attempt", attempt+1,
				"max_attempts", maxAttempts,
				"backoff_seconds", backoff.Seconds(),
				"error", err)
			
			select {
			case <-time.After(backoff):
				// Continue to next attempt
			case <-ctx.Done():
				return nil, fmt.Errorf("context cancelled during retry backoff: %w", ctx.Err())
			}
		}
	}
	
	return nil, fmt.Errorf("failed to connect to database after %d attempts: %w", maxAttempts, lastErr)
}

// 编译期检查：确保新包被使用
var (
	_ *identity.IdentityBuilder
	_ *authentication.Verifier
	_ *session.SessionStore
	_ *integration.MinimalDeps
	_ pipeline.Hook = (*observability.TracingHook)(nil)
	_ *credential.HealthCheckHook
	_ *provider.ProviderDiscoveryHook
)

// truncate 截断字符串到 maxLen runes（避免 split multibyte）
func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}

// writeOpenAIError 返回 OpenAI 格式的 JSON 错误响应。
// 用于 OpenAI 兼容端点：/v1/chat/completions、/v1/completions、
// /v1/responses、/v1/models/{model_id}。
//
// OpenAI 错误格式：{"error": {"message": "...", "type": "...", "param": "...", "code": "..."}}
func writeOpenAIError(w http.ResponseWriter, status int, msg, errType string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
		},
	})
}

// writeAnthropicError 返回 Anthropic 格式的 JSON 错误响应。
// 用于 Anthropic Messages API 兼容端点：/v1/messages。
//
// Anthropic 错误格式：{"type": "error", "error": {"type": "...", "message": "..."}}
func writeAnthropicError(w http.ResponseWriter, status int, msg, errType string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

// gatewayV2MaxBodyBytes caps every v2 compat endpoint at 32 MiB. The
// previous implementation read with json.NewDecoder(r.Body).Decode(&req)
// against an unbounded body — a single 4 GiB chunked upload could
// exhaust the server's read buffer. 32 MiB is the same cap used by the
// production cmd/gateway dispatch path (MaxDispatchBodyBytes).
//
// 2026-08-26 (P1-23 fix): wrap r.Body in http.MaxBytesReader and run a
// second Decode into json.RawMessage to reject multiple top-level JSON
// values — the audit required strict single-value bodies across the
// v2 compat surface.
const gatewayV2MaxBodyBytes = 32 << 20

// decodeStrictJSON enforces (a) a hard body cap, (b) one well-formed
// top-level JSON value, (c) no trailing data. On success returns
// (true, nil) and leaves the response untouched for the caller to
// continue. On failure writes the proper OpenAI / Anthropic error and
// returns (false, err).
func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any, errorStyle string) (bool, error) {
	if r.Body == nil {
		return true, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, gatewayV2MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbErr *http.MaxBytesError
		if errors.As(err, &mbErr) {
			writeV2Error(w, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("request body exceeds %d bytes", gatewayV2MaxBodyBytes),
				"invalid_request_error", errorStyle)
			return false, err
		}
		writeV2Error(w, http.StatusBadRequest,
			fmt.Sprintf("invalid JSON: %v", err), "invalid_request_error", errorStyle)
		return false, err
	}
	// Reject multiple top-level JSON values — strict single-value
	// contract.
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err == nil && len(trailing) > 0 {
		writeV2Error(w, http.StatusBadRequest,
			"body must contain a single JSON value", "invalid_request_error", errorStyle)
		return false, fmt.Errorf("v2 decode: trailing data")
	}
	return true, nil
}

// writeV2Error routes to the correct error envelope for the v2 compat
// surface. errorStyle is "openai" or "anthropic".
func writeV2Error(w http.ResponseWriter, status int, msg, errType, style string) {
	switch style {
	case "anthropic":
		writeAnthropicError(w, status, msg, errType)
	default:
		writeOpenAIError(w, status, msg, errType)
	}
}
