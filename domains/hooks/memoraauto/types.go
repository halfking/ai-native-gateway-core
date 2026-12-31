// Package memoraauto 实现 Memora 自动沉淀 Hook。
//
// 功能：
//   - 检测会话空闲（最后活动 > 1小时 且 请求数 ≥ 3）
//   - 异步调用 kxmemory 接收 API 进行会话数据沉淀
//   - 支持重试机制（指数退避，最多3次）
//   - 在 PhasePostResponse 阶段执行（不阻塞响应）
//
// 依赖：
//   - Task A1: Hook 框架（domains/pipeline）
//   - Task A3: kxmemory 会话接收 API
package memoraauto

import (
	"time"
)

// SessionStats 会话统计信息
type SessionStats struct {
	SessionKey   string
	TaskID       string
	TenantID     string
	RequestCount int
	LastActive   time.Time
	CreatedAt    time.Time
}

// IsIdle 判断会话是否空闲
// 空闲条件：最后活动时间 > 1小时 且 请求数 >= 3
func (s *SessionStats) IsIdle() bool {
	if s.RequestCount < 3 {
		return false
	}
	idleDuration := time.Since(s.LastActive)
	return idleDuration > 1*time.Hour
}

// SessionIngestRequest kxmemory 会话接收请求
type SessionIngestRequest struct {
	SessionKey string                 `json:"session_key"`
	TaskID     string                 `json:"task_id"`
	TenantID   string                 `json:"tenant_id"`
	Metadata   map[string]interface{} `json:"metadata,omitempty"`
}

// SessionIngestResponse kxmemory 会话接收响应
type SessionIngestResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	JobID   string `json:"job_id,omitempty"`
}

// Backend 选择会话沉淀写入实现。
const (
	BackendKxmemory  = "kxmemory"   // 默认：legacy kxmemory sessions/ingest
	BackendMemoraV2  = "memora_v2"  // 显式开启：Memora v2 memories/ingest（service JWT）
)

// MemoraV2Config 是可选的 Memora v2 写入配置。
// 仅当 Backend=memora_v2 时必填；默认路径完全忽略这些字段。
type MemoraV2Config struct {
	// BaseURL Memora 服务根地址，例如 http://127.0.0.1:12113（不要带 /api/v2 后缀）。
	BaseURL string `yaml:"base_url"`
	// JWTSecret HS256 共享密钥（勿写入日志）。
	JWTSecret string `yaml:"jwt_secret"`
	// ProjectID 项目作用域（fail-closed）。
	ProjectID string `yaml:"project_id"`
	// TenantID 默认 default。
	TenantID string `yaml:"tenant_id"`
	// ActorID 授权主体，默认 local-ops。
	ActorID string `yaml:"actor_id"`
	// Issuer / Audience 与 Memora 部署一致；空则用客户端默认。
	Issuer   string `yaml:"issuer"`
	Audience string `yaml:"audience"`
}

// Config Memora 自动沉淀配置。
//
// 注意：字段名与默认 URL 仍沿用历史 kxmemory 会话接收契约
// （POST http://localhost:8000/api/sessions/ingest）。
// 现网 Memora v2 写入面是另一套契约（service JWT + project scope）：
//   POST /api/v2/memories/ingest
//   POST /api/v2/session-analysis
//   POST /api/v2/agent-context
// 见 internal/prompt-optimizer/memora。
// 未确认目标环境有兼容接收器之前，不要改本包默认 URL；
// 应通过配置显式覆盖 kxmemory_url，或规划迁移到 Memora v2 客户端。
type Config struct {
	// Enabled 是否启用
	Enabled bool `yaml:"enabled"`

	// Backend 写入后端：kxmemory（默认）或 memora_v2（显式开启）。
	// 未设置或空字符串视为 kxmemory，保持历史行为。
	Backend string `yaml:"backend"`

	// KxmemoryURL 会话沉淀接收地址。
	// 默认指向本地 kxmemory legacy ingest；生产/Memora 环境必须显式覆盖。
	KxmemoryURL string `yaml:"kxmemory_url"`

	// MemoraV2 仅 Backend=memora_v2 时使用；默认路径忽略。
	MemoraV2 MemoraV2Config `yaml:"memora_v2"`

	// Timeout HTTP 请求超时时间
	Timeout time.Duration `yaml:"timeout"`

	// IdleThreshold 空闲阈值（默认 1 小时）
	IdleThreshold time.Duration `yaml:"idle_threshold"`

	// MinRequestCount 最小请求数（默认 3）
	MinRequestCount int `yaml:"min_request_count"`

	// MaxRetries 最大重试次数（默认 3）
	MaxRetries int `yaml:"max_retries"`

	// RetryBackoff 重试退避基础时间（默认 1 秒）
	RetryBackoff time.Duration `yaml:"retry_backoff"`
}

// DefaultConfig 返回默认配置。
// KxmemoryURL 默认值是 legacy kxmemory ingest，不是 Memora v2。
// 保持该默认是为了不破坏既有本地/测试部署；接入 Memora 时请显式配置。
func DefaultConfig() *Config {
	return &Config{
		Enabled:         true,
		Backend:         BackendKxmemory,
		KxmemoryURL:     "http://localhost:8000/api/sessions/ingest",
		Timeout:         10 * time.Second,
		IdleThreshold:   1 * time.Hour,
		MinRequestCount: 3,
		MaxRetries:      3,
		RetryBackoff:    1 * time.Second,
	}
}

// ResolvedBackend 返回规范化后的后端名；空或未知值回落 kxmemory（安全默认）。
func (c *Config) ResolvedBackend() string {
	if c == nil {
		return BackendKxmemory
	}
	switch c.Backend {
	case BackendMemoraV2:
		return BackendMemoraV2
	case BackendKxmemory, "":
		return BackendKxmemory
	default:
		// 未知后端不猜测走 v2，避免半配置误写。
		return BackendKxmemory
	}
}
