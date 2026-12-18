// Package settings provides a unified runtime configuration registry.
//
// Design principles (verified with 老板 2026-06-20):
//   - Q1 (B): DB 覆盖 env，优先级 DB > env > default
//   - Q2 (A): 立即生效
//   - Q3 (B): 部分支持租户级
//   - Q4 (C): app_settings.rate_limit_* 迁移到 settings_kv，清理死字段
//   - Q6 (C): audit 保留 7 天
//
// Usage:
//
//	// At startup (main.go):
//	settingsDB := settings.NewStoreDB(dbPool)
//	settings.Init(settingsDB)
//	for _, sp := range settings.CompressionSpecs() {
//	    _ = settings.Global.RegisterSpec(sp)
//	}
//	for _, sp := range settings.RateLimitSpecs() {
//	    _ = settings.Global.RegisterSpec(sp)
//	}
//
//	// In code (compression.go):
//	mode := compression.LoadMode()  // reads via settings.Global
package settings

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
)

// ValueType is the JSON-compatible value type for a setting.
type ValueType string

const (
	TypeEnum     ValueType = "enum"
	TypeInt      ValueType = "int"
	TypeFloat    ValueType = "float"
	TypeBool     ValueType = "bool"
	TypeString   ValueType = "string"
	TypeURL      ValueType = "url"
	TypeDuration ValueType = "duration"
)

// Scope distinguishes platform-level vs tenant-level settings.
type Scope string

const (
	ScopePlatform Scope = "platform"
	ScopeTenant   Scope = "tenant"
)

// Category groups settings in the UI sidebar.
type Category string

const (
	CategoryCompression    Category = "compression"
	CategoryRateLimit      Category = "rate_limit"
	CategoryTimeout        Category = "timeout"
	CategoryRouting        Category = "routing"
	CategorySession        Category = "session"
	CategorySecurity       Category = "security"
	CategoryCircuitBreaker Category = "circuit_breaker"
	CategoryGeneral        Category = "general"
	CategoryIntegration    Category = "integration"
	// 2026-08-20: 项目归属（LLM 推断层）的归类。属于辅助分析类，不是
	// 计费/路由类，不参与 hot path 控制。
	CategoryAttribution Category = "attribution"
	// 2026-09-22: Wave 3 B5③ "网关重试与超时"聚合组 —— 只聚合展示，
	// 不迁移存储：goal.retry_*（tenant）/ stream_retry_threshold（platform）
	// / error_probe.timeout_ms（platform）分散三域，统一归入本组便于
	// 运维一处调参。存储键名与 scope 均不变。
	CategoryRetry Category = "retry"
	// 2026-11-05: 报价系统 MVP 红线数值组（DealHub 三维阈值 + 默认有效期）。
	CategorySales Category = "sales"
)

// DangerLevel gates the required role for PUT operations.
type DangerLevel int

const (
	Safe      DangerLevel = 0 // 改完无副作用
	Warning   DangerLevel = 1 // 改完有影响但容易回滚
	Dangerous DangerLevel = 2 // 可能影响所有请求
	Breaking  DangerLevel = 3 // 可能导致服务不可用
)

// Spec is the metadata for one configurable setting.
//
// One Spec is registered at package init() time per setting; the runtime
// Registry uses Spec to validate, type-check, and route storage backends.
type Spec struct {
	Key      string
	EnvName  string // e.g. "LLM_GATEWAY_COMPRESSION_MODE"
	Type     ValueType
	Scope    Scope
	Category Category

	// Default value (used when DB and env both miss).
	// Must match Type (an int when Type=TypeInt, etc.).
	Default any

	// Range constraints (optional).
	Min, Max *float64 // numeric
	Options  []string // enum

	// UI metadata (all Chinese).
	Description     string // 一句话描述
	DescriptionLong string // 详细说明
	Unit            string // "秒"/"RPM"/"毫秒"

	// Operational metadata.
	DangerLevel   DangerLevel
	HotReload     bool   // false = 必须重启才能生效
	Observability string // 反映此设置效果的查询 URL

	validateString func(string) error
}

// EnvNameAuto derives the canonical env-var name from Key.
// e.g. "compression.mode" → "LLM_GATEWAY_COMPRESSION_MODE"
func EnvNameAuto(key string) string {
	return "LLM_GATEWAY_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// Validate checks whether a candidate value matches Spec.Type and constraints.
func (s *Spec) Validate(v any) error {
	if v == nil {
		return fmt.Errorf("value is nil")
	}
	switch s.Type {
	case TypeInt:
		var n int
		switch x := v.(type) {
		case int:
			n = x
		case int64:
			n = int(x)
		case float64:
			if x != math.Trunc(x) {
				return fmt.Errorf("expected int, got fractional float %v", x)
			}
			n = int(x)
		default:
			return fmt.Errorf("expected int, got %T", v)
		}
		if s.Min != nil && float64(n) < *s.Min {
			return fmt.Errorf("value %d below min %v", n, *s.Min)
		}
		if s.Max != nil && float64(n) > *s.Max {
			return fmt.Errorf("value %d above max %v", n, *s.Max)
		}
	case TypeFloat:
		var f float64
		switch x := v.(type) {
		case float64:
			f = x
		case int:
			f = float64(x)
		case int64:
			f = float64(x)
		default:
			return fmt.Errorf("expected float, got %T", v)
		}
		if s.Min != nil && f < *s.Min {
			return fmt.Errorf("value %f below min %v", f, *s.Min)
		}
		if s.Max != nil && f > *s.Max {
			return fmt.Errorf("value %f above max %v", f, *s.Max)
		}
	case TypeBool:
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("expected bool, got %T", v)
		}
	case TypeEnum:
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("expected string, got %T", v)
		}
		valid := false
		for _, opt := range s.Options {
			if opt == str {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("value %q not in options %v", str, s.Options)
		}
	case TypeString, TypeURL, TypeDuration:
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("expected string, got %T", v)
		}
		if s.validateString != nil {
			return s.validateString(str)
		}
	default:
		return fmt.Errorf("unknown type %q", s.Type)
	}
	return nil
}

// jsonRawMessage is a JSON-encoded value (avoids importing encoding/json here).
type jsonRawMessage = []byte

// Backend is implemented by StoreDB / StoreEnv.
type Backend interface {
	// Get returns the stored value or (nil, nil) if absent.
	// For tenant scope, key is the bare setting key; the caller passes
	// tenant_id via a separate method.
	Get(scope Scope, key string) (jsonRawMessage, error)
	// Set writes the value, stashing the previous value for rollback.
	// Returns the previous value (or nil if first write).
	Set(scope Scope, key string, value any) (jsonRawMessage, error)
	// GetTenant is the tenant-scoped variant.
	GetTenant(tenantID, key string) (jsonRawMessage, error)
	// SetTenant is the tenant-scoped variant.
	SetTenant(tenantID, key string, value any) (jsonRawMessage, error)
}

// Registry is the global Spec → Backend index.
type Registry struct {
	mu       sync.RWMutex
	specs    map[string]*Spec
	backends map[Scope]Backend
}

// NewRegistry creates a fresh, empty registry.
func NewRegistry() *Registry {
	return &Registry{
		specs:    make(map[string]*Spec),
		backends: make(map[Scope]Backend),
	}
}

// RegisterBackend wires a backend (DB or env) for a scope.
func (r *Registry) RegisterBackend(scope Scope, b Backend) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backends[scope] = b
}

// RegisterSpec adds a Spec to the index. Returns error on duplicate.
func (r *Registry) RegisterSpec(s *Spec) error {
	if s.Key == "" {
		return fmt.Errorf("spec.Key empty")
	}
	if s.EnvName == "" {
		s.EnvName = EnvNameAuto(s.Key)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.specs[s.Key]; exists {
		return fmt.Errorf("spec %q already registered", s.Key)
	}
	r.specs[s.Key] = s
	return nil
}

// MustRegisterSpec is like RegisterSpec but panics on error. Use at init().
func (r *Registry) MustRegisterSpec(s *Spec) {
	if err := r.RegisterSpec(s); err != nil {
		panic("settings: " + err.Error())
	}
}

// Spec returns the Spec for key, or nil if absent.
func (r *Registry) Spec(key string) *Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.specs[key]
}

// AllSpecs returns a snapshot of all registered specs (sorted by key).
func (r *Registry) AllSpecs() []*Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Spec, 0, len(r.specs))
	for _, s := range r.specs {
		out = append(out, s)
	}
	return out
}

// ValueResolution 是一次设置读取的**完整**结果。
//
// ★ 为什么要多一个 BackendErr（2026-12-18 审计轮 P1-2）：
//
//	EffectiveValue 的 DB 段是 `if err == nil && len(v) > 0 { return v, "db", nil }`
//	⇒ **后端读失败时 err 被吞掉**、静默继续走 env→default ⇒
//	⇒ **「读失败」与「读都没读」对调用方完全不可区分** ⇒
//	⇒ 读失败时调用方**拿不到任何信号**（对财务开关尤其危险：
//	   「开关读到 false」会被读成「运营关了它」，而真相是「DB 抖动读不到」）。
//
//	⇒ 本结构把 BackendErr **单独带出来**，供需要区分的调用方使用；
//	⇒ EffectiveValue 的既有语义**完全不变**（它仍然丢弃 BackendErr）。
type ValueResolution struct {
	// Value 是解析出的原始值（JSON 文本）。
	Value jsonRawMessage
	// Source ∈ {"db","env","default"}。
	Source string
	// BackendErr 是**后端读失败**（DB 后端 / env 后端报错）。
	BackendErr error
	// Err 是本次**无法给出任何值**（规格未注册 / 租户级缺 tenant_id / marshal 失败）。
	Err error
}

// ResolveValue 按 DB > env > default 的优先级链解析一个设置，并把
// **后端读错误**与「无值」分开返回。
//
// ★ 与 EffectiveValue 的差别只有一处：后端读错误不再被吞掉（见 ValueResolution）。
func (r *Registry) ResolveValue(scope Scope, key, tenantID string) ValueResolution {
	s := r.Spec(key)
	if s == nil {
		return ValueResolution{Err: fmt.Errorf("unknown setting %q", key)}
	}
	// 1. DB
	// ★ 2026-10-22 12h 审计轮（B5）：`r.backends` 的**读**原先**没有持锁**，
	//   而 `RegisterBackend` 的**写**是在 `r.mu.Lock()` 下做的
	//   ⇒ ⇒ 并发读写同一个 map ⇒ Go runtime 直接
	//   `fatal error: concurrent map read and map write`（**不可 recover** ⇒ 整进程死）。
	//   ⇒ 本轮把 11 个新键的读路径引到了这一行 ⇒ 把一个潜伏的竞态变成热路径上的竞态。
	//   ⇒ 修法：读侧也取读锁（RLock 与写侧的 Lock 不冲突）。
	r.mu.RLock()
	backend, hasBackend := r.backends[scope]
	r.mu.RUnlock()
	var backendErr error
	if b, ok := backend, hasBackend; ok {
		var v jsonRawMessage
		var err error
		if scope == ScopeTenant {
			if tenantID == "" {
				return ValueResolution{Err: fmt.Errorf("setting %q is tenant-scoped; tenant_id required", key)}
			}
			v, err = b.GetTenant(tenantID, key)
		} else {
			v, err = b.Get(scope, key)
		}
		if err != nil {
			// ★ 2026-12-18：不再静默吞掉后端读错误（★ 见 ValueResolution 的说明 ★）
			backendErr = fmt.Errorf("read setting %q from %s backend: %w", key, scope, err)
		} else if len(v) > 0 {
			return ValueResolution{Value: v, Source: "db"}
		}
	}
	// 2. env-var (only for platform scope)
	if scope == ScopePlatform {
		// ★ 2026-10-22 12h 审计轮（B5 补漏）：这一行读的是**同一张 map**
		//   （r.backends），而 B5 只给上面那处读加了 RLock ⇒ 此处的读
		//   仍然与 RegisterBackend 的写（r.mu.Lock()）并发 ⇒ 同一个
		//   `fatal error: concurrent map read and map write`（**不可 recover
		//   ⇒ 整进程死**）依然可达。
		//   ⇒ 判据：**同一张 map 的每一次读都要在锁内**。
		// 只补一处 = 这条修法自身就是半截的（而且症状与没修时同形）。
		r.mu.RLock()
		envBackend, hasEnvBackend := r.backends[EnvBackendScope]
		r.mu.RUnlock()
		if b, ok := envBackend, hasEnvBackend; ok {
			if v, err := b.Get(ScopePlatform, s.EnvName); err != nil {
				if backendErr == nil {
					backendErr = fmt.Errorf("read setting %q from env backend: %w", key, err)
				}
			} else if len(v) > 0 {
				return ValueResolution{Value: v, Source: "env", BackendErr: backendErr}
			}
		}
	}
	// 3. default
	b, err := jsonMarshalAny(s.Default)
	if err != nil {
		return ValueResolution{Err: fmt.Errorf("marshal default: %w", err), BackendErr: backendErr}
	}
	return ValueResolution{Value: b, Source: "default", BackendErr: backendErr}
}

// EffectiveValue resolves a setting following the priority chain
// DB > env > default. tenantID is required when scope=ScopeTenant.
//
// Returns (rawValue, source, error) where source ∈ {"db","env","default"}.
//
// ★ 2026-12-18：语义**未变** —— 后端读错误仍然被静默回落（env→default）。
//
//	需要区分「读失败」与「读都没读」的调用方请改用 ResolveValue。
func (r *Registry) EffectiveValue(scope Scope, key, tenantID string) (jsonRawMessage, string, error) {
	res := r.ResolveValue(scope, key, tenantID)
	return res.Value, res.Source, res.Err
}

// Global is the process-wide Registry. Initialised by Init() at startup.
var Global = NewRegistry()

// EnvBackendScope is a sentinel Scope value used internally to address
// the env-var backend. The env backend is registered under this scope
// so it doesn't conflict with the platform DB backend.
const EnvBackendScope Scope = "__env__"

// Init wires the DB and env backends into Global. Idempotent.
//
// dbStore 为 nil 时仅注册 env backend（R52：lite 存储形态无 PG，但
// storage.* 开关仍需 env→default 解析链才能生效，见
// cmd/gateway/storage_mode_init.go 的注册点）。
func Init(dbStore Backend) {
	if dbStore != nil {
		Global.RegisterBackend(ScopePlatform, dbStore)
		Global.RegisterBackend(ScopeTenant, dbStore)
	}
	Global.RegisterBackend(EnvBackendScope, NewStoreEnv())
	slog.Info("settings: registry initialised",
		"platform_specs", len(Global.AllSpecs()))
}
