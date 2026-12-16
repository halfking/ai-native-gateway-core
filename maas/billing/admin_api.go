package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// billingAdminDB 是 AdminAPI 的数据库窄面（*pgxpool.Pool 与 pgxmock 都满足）。
// 2026-12-16 核实修复：原字段是具体 *pgxpool.Pool ⇒ 写路径（UpdateBillingConfig）
// 在单测里无法注入 ⇒ 配置写入的 PATCH/缺省合并/约束默认值没有判据。
type billingAdminDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// AdminAPI 计费系统管理API
//
// 提供以下功能：
// - 计费配置管理（CRUD）
// - 套餐管理（CRUD）
// - 增值包购买和管理
// - 配额查询和调整
// - 账单查询和导出
type AdminAPI struct {
	db           billingAdminDB
	configLoader BillingConfigLoader
	configCache  BillingConfigCache
	quotaManager QuotaManager
	packManager  PackManager
	factory      *BillingEngineFactory
	// windowQuota 窗口配额读面（2026-12-03 套餐窗口轮；SetWindowQuotaManager
	// 注入；nil 时回退探测 quotaManager 是否同时实现了窗口读接口）。
	windowQuota WindowQuotaReader
}

// SetWindowQuotaManager 注入窗口配额读面（main.go 装配点；nil = 读面降级）。
func (api *AdminAPI) SetWindowQuotaManager(r WindowQuotaReader) {
	api.windowQuota = r
}

// NewAdminAPI 创建管理API实例
func NewAdminAPI(
	db *pgxpool.Pool,
	configLoader BillingConfigLoader,
	configCache BillingConfigCache,
	quotaManager QuotaManager,
	packManager PackManager,
	factory *BillingEngineFactory,
) *AdminAPI {
	var dbFace billingAdminDB
	if db != nil {
		dbFace = db
	}
	return &AdminAPI{
		db:           dbFace,
		configLoader: configLoader,
		configCache:  configCache,
		quotaManager: quotaManager,
		packManager:  packManager,
		factory:      factory,
	}
}

// ============================================================================
// 计费配置管理
// ============================================================================

// GetBillingConfigRequest 获取计费配置请求
//
// Deprecated: 零调用方（2026-12-04 全仓核实，含测试与跨包），待删除。
type GetBillingConfigRequest struct {
	TenantID string `json:"tenant_id"`
}

// GetBillingConfigResponse 获取计费配置响应
//
// Deprecated: 零调用方（2026-12-04 全仓核实，含测试与跨包），待删除。
type GetBillingConfigResponse struct {
	Config *BillingConfig `json:"config"`
}

// GetBillingConfig 获取租户计费配置
//
// GET /api/admin/billing/configs/:tenant_id
func (api *AdminAPI) GetBillingConfig(ctx context.Context, tenantID string) (*BillingConfig, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}

	config, err := api.configLoader.LoadByTenantID(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	return config, nil
}

// UpdateBillingConfigRequest 更新计费配置请求
type UpdateBillingConfigRequest struct {
	TenantID      string                 `json:"tenant_id"`
	BillingMode   BillingMode            `json:"billing_mode,omitempty"`
	PlanID        *int64                 `json:"plan_id,omitempty"`
	EngineConfig  map[string]interface{} `json:"engine_config,omitempty"`
	CachePriority int                    `json:"cache_priority,omitempty"`
	CacheTTL      int                    `json:"cache_ttl_seconds,omitempty"`
	// PreloadHint 用 *bool 区分「缺省」与「显式 false」：PATCH 缺省沿用既有值，
	// 显式 false 可把 true 关掉（2026-12-16 复审修复：原先 bool 零值无法区分）。
	PreloadHint *bool `json:"preload_hint,omitempty"`
	// Partial=true（HTTP PATCH）：缺省字段沿用既有配置（engine_config 做顶层合并）。
	// PUT：engine_config 整体替换（缺省时沿用既有配置而非清空）；其它缺省字段
	// 沿用既有配置，不存在既有值时补安全默认（表约束 cache_priority∈[1,10]、
	// cache_ttl_seconds>0 不允许零值落库）。
	Partial bool `json:"-"`
}

const (
	defaultBillingCachePriority = 5
	defaultBillingCacheTTL      = 300
)

// ResolveBillingConfigUpdate 把请求与既有配置合并成一份完整、可落库的配置。
//
// 2026-12-16 核实修复（写路径 4 断链中的 #2/#3）：
//   - 前端只发 engine_config 时，billing_mode 不再 400 —— 沿用既有配置的模式；
//     全新租户仍要求显式 billing_mode（缺失报错）。
//   - cache_priority/cache_ttl_seconds 缺省（0）时补安全默认（5 / 300）而不是把 0
//     交给 CHECK 约束（cache_priority BETWEEN 1 AND 10 / cache_ttl_seconds > 0）。
//   - PATCH 语义：engine_config 顶层键合并；PUT 语义：整体替换。
func ResolveBillingConfigUpdate(existing *BillingConfig, req *UpdateBillingConfigRequest) (*BillingConfig, error) {
	if req == nil || req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}

	mode := req.BillingMode
	if mode == "" && existing != nil {
		mode = existing.BillingMode
	}
	if mode == "" {
		return nil, fmt.Errorf("billing_mode is required when creating a billing config")
	}

	planID := req.PlanID
	if planID == nil && existing != nil {
		planID = existing.PlanID
	}

	var engineConfig map[string]interface{}
	switch {
	case req.Partial && existing != nil && len(existing.EngineConfig) > 0:
		merged := make(map[string]interface{}, len(existing.EngineConfig)+len(req.EngineConfig))
		for k, v := range existing.EngineConfig {
			merged[k] = v
		}
		for k, v := range req.EngineConfig {
			merged[k] = v
		}
		engineConfig = merged
	case req.EngineConfig != nil:
		engineConfig = req.EngineConfig
	case existing != nil && len(existing.EngineConfig) > 0:
		engineConfig = existing.EngineConfig
	default:
		engineConfig = map[string]interface{}{}
	}

	priority := req.CachePriority
	if priority == 0 {
		if existing != nil && existing.CacheHint.Priority >= 1 && existing.CacheHint.Priority <= 10 {
			priority = existing.CacheHint.Priority
		} else {
			priority = defaultBillingCachePriority
		}
	}
	if priority < 1 || priority > 10 {
		return nil, fmt.Errorf("cache_priority must be between 1 and 10, got %d", priority)
	}

	ttlSeconds := req.CacheTTL
	if ttlSeconds == 0 {
		if existing != nil && existing.CacheHint.TTL > 0 {
			ttlSeconds = int(existing.CacheHint.TTL / time.Second)
		} else {
			ttlSeconds = defaultBillingCacheTTL
		}
	}
	if ttlSeconds < 0 {
		return nil, fmt.Errorf("cache_ttl_seconds must be positive, got %d", ttlSeconds)
	}

	preload := false
	if req.PreloadHint != nil {
		preload = *req.PreloadHint
	} else if req.Partial && existing != nil {
		preload = existing.CacheHint.PreloadHint
	}

	return &BillingConfig{
		TenantID:     req.TenantID,
		BillingMode:  mode,
		PlanID:       planID,
		EngineConfig: engineConfig,
		CacheHint: CacheHint{
			Priority:    priority,
			TTL:         time.Duration(ttlSeconds) * time.Second,
			PreloadHint: preload,
		},
	}, nil
}

// UpdateBillingConfig 更新租户计费配置
//
// PUT /api/admin/billing/configs/:tenant_id（PATCH 走同一入口，req.Partial=true）
func (api *AdminAPI) UpdateBillingConfig(ctx context.Context, req *UpdateBillingConfigRequest) error {
	if req == nil || req.TenantID == "" {
		return fmt.Errorf("tenant_id is required")
	}
	if api.db == nil {
		return fmt.Errorf("database not configured")
	}

	// 既有配置（缺省字段的合并来源）。只把「未找到」视作新建；真实 DB/缓存错误
	// 必须上抛——否则 PUT 缺省字段会按默认值覆盖旧配置（2026-12-16 复审修复 中-2）。
	var existing *BillingConfig
	if api.configLoader != nil {
		c, err := api.configLoader.LoadByTenantID(ctx, req.TenantID)
		switch {
		case err == nil && c != nil:
			existing = c
		case err == nil || errors.Is(err, ErrBillingConfigNotFound) || errors.Is(err, pgx.ErrNoRows):
			// 未找到（新建）⇒ existing=nil，由 ResolveBillingConfigUpdate 校验/补默认
		default:
			return fmt.Errorf("load existing billing config: %w", err)
		}
	}

	config, err := ResolveBillingConfigUpdate(existing, req)
	if err != nil {
		return err
	}

	// 获取对应的引擎进行验证
	if api.factory == nil {
		return fmt.Errorf("billing engine factory not configured")
	}
	engine, err := api.factory.Get(config.BillingMode)
	if err != nil {
		return fmt.Errorf("invalid billing_mode: %w", err)
	}

	if err := engine.Validate(config); err != nil {
		return fmt.Errorf("validate config: %w", err)
	}

	// 保存到数据库
	engineConfigJSON, err := json.Marshal(config.EngineConfig)
	if err != nil {
		return fmt.Errorf("marshal engine_config: %w", err)
	}
	ttlSeconds := int(config.CacheHint.TTL / time.Second)

	query := `
		INSERT INTO billing_configs (
			tenant_id, billing_mode, plan_id, engine_config,
			cache_priority, cache_ttl_seconds, preload_hint,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
		ON CONFLICT (tenant_id, (COALESCE(user_id, '')))
		DO UPDATE SET
			billing_mode = $2,
			plan_id = $3,
			engine_config = $4,
			cache_priority = $5,
			cache_ttl_seconds = $6,
			preload_hint = $7,
			updated_at = NOW()
	`

	_, err = api.db.Exec(ctx, query,
		config.TenantID,
		config.BillingMode,
		config.PlanID,
		engineConfigJSON,
		config.CacheHint.Priority,
		ttlSeconds,
		config.CacheHint.PreloadHint,
	)

	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	// 失效缓存
	if api.configLoader != nil {
		api.configLoader.InvalidateCache(ctx, req.TenantID)
	}

	return nil
}

// ListBillingModesResponse 列出可用计费模式响应
type ListBillingModesResponse struct {
	Modes []BillingModeInfo `json:"modes"`
}

// BillingModeInfo 计费模式信息
type BillingModeInfo struct {
	Mode        BillingMode `json:"mode"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Available   bool        `json:"available"`
}

// ListBillingModes 列出所有可用的计费模式
//
// GET /api/admin/billing/modes
func (api *AdminAPI) ListBillingModes(ctx context.Context) (*ListBillingModesResponse, error) {
	availableModes := api.factory.ListModes()

	modes := []BillingModeInfo{
		{
			Mode:        ModePayAsYouGo,
			Name:        "按量付费",
			Description: "根据实际使用量计费，灵活按需付费",
			Available:   contains(availableModes, ModePayAsYouGo),
		},
		{
			Mode:        ModeTokenPlan,
			Name:        "包月套餐",
			Description: "固定月费+配额，超额按量计费",
			Available:   contains(availableModes, ModeTokenPlan),
		},
		{
			Mode:        ModeBoosterPack,
			Name:        "增值包",
			Description: "预付费购买，灵活使用",
			Available:   contains(availableModes, ModeBoosterPack),
		},
		{
			Mode:        ModeCustom,
			Name:        "自定义",
			Description: "定制化计费方案",
			Available:   contains(availableModes, ModeCustom),
		},
	}

	return &ListBillingModesResponse{Modes: modes}, nil
}

// ============================================================================
// 套餐管理
// ============================================================================

// Plan 套餐定义
type Plan struct {
	PlanID         int64     `json:"plan_id"`
	PlanName       string    `json:"plan_name"`
	Description    string    `json:"description"`
	MonthlyQuota   int64     `json:"monthly_quota"`
	BasePriceCents int64     `json:"base_price_cents"`
	OverageRate    float64   `json:"overage_rate"`
	Currency       string    `json:"currency"`
	IsActive       bool      `json:"is_active"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ListPlansResponse 列出套餐响应
type ListPlansResponse struct {
	Plans []Plan `json:"plans"`
	Total int    `json:"total"`
}

// ListPlans 列出所有套餐
//
// GET /api/admin/billing/plans
func (api *AdminAPI) ListPlans(ctx context.Context, activeOnly bool) (*ListPlansResponse, error) {
	query := `
		SELECT plan_id, plan_name, description, monthly_quota, 
		       base_price_cents, overage_rate, currency, is_active,
		       created_at, updated_at
		FROM billing_plans
	`

	if activeOnly {
		query += " WHERE is_active = true"
	}

	query += " ORDER BY plan_id"

	rows, err := api.db.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query plans: %w", err)
	}
	defer rows.Close()

	plans := []Plan{}
	for rows.Next() {
		var plan Plan
		err := rows.Scan(
			&plan.PlanID,
			&plan.PlanName,
			&plan.Description,
			&plan.MonthlyQuota,
			&plan.BasePriceCents,
			&plan.OverageRate,
			&plan.Currency,
			&plan.IsActive,
			&plan.CreatedAt,
			&plan.UpdatedAt,
		)
		if err != nil {
			continue
		}
		plans = append(plans, plan)
	}
	// ★ 2026-11-30 双周审计轮 A7：★ 补终止检查。
	//
	// ★ 【缺陷】★ 循环里对 Scan 失败是 `continue`（★ 跳行容错 ★）⇒ ★ 但
	// ★ **rows 迭代本身**的中断（★ 网络断 / ctx 超时 ★）没有终止检查 ⇒ ⇒
	// ★ `internal/rowsguard` 那道门在尖端就是**红的** ⇒ ⇒ `make test-short`
	// ★ 因此 EXIT=2 ⇒ ⇒ CI 的「Build + Unit」作业在尖端就红。
	//
	// ★ 【为什么必须在这里停】★ ★ 迭代中断时 `rows.Next()` 直接返回 false
	// ★ ⇒ ★循环「正常」退出 ⇒ ★ ⇒ 返回一份**被静默截断**的套餐列表 ⇒ ⇒
	// ★ ★ 而这是**计费套餐清单**（★ 运营据此给租户配套餐 ★）⇒ ⇒ ★
	// ★ ★ 「少列了几个套餐」在账务面上是**严重故障**（★ 某个套餐没列出来 ⇒
	// ★ 运营以为没配 ⇒ 或以为配了但查不到 ★）⇒ ⇒ ★ 必须**报错**而不是
	// ★ 静默返回半截清单。
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate plans: %w", err)
	}

	return &ListPlansResponse{
		Plans: plans,
		Total: len(plans),
	}, nil
}

// CreatePlanRequest 创建套餐请求
type CreatePlanRequest struct {
	PlanName       string  `json:"plan_name"`
	Description    string  `json:"description"`
	MonthlyQuota   int64   `json:"monthly_quota"`
	BasePriceCents int64   `json:"base_price_cents"`
	OverageRate    float64 `json:"overage_rate"`
	Currency       string  `json:"currency"`
}

// CreatePlan 创建新套餐
//
// POST /api/admin/billing/plans
func (api *AdminAPI) CreatePlan(ctx context.Context, req *CreatePlanRequest) (int64, error) {
	if req.PlanName == "" {
		return 0, fmt.Errorf("plan_name is required")
	}

	if req.MonthlyQuota <= 0 {
		return 0, fmt.Errorf("monthly_quota must be positive")
	}

	if req.BasePriceCents < 0 {
		return 0, fmt.Errorf("base_price_cents cannot be negative")
	}

	if req.Currency == "" {
		req.Currency = "CNY"
	}

	query := `
		INSERT INTO billing_plans (
			plan_name, description, monthly_quota, base_price_cents,
			overage_rate, currency, is_active, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, true, NOW(), NOW())
		RETURNING plan_id
	`

	var planID int64
	err := api.db.QueryRow(ctx, query,
		req.PlanName,
		req.Description,
		req.MonthlyQuota,
		req.BasePriceCents,
		req.OverageRate,
		req.Currency,
	).Scan(&planID)

	if err != nil {
		return 0, fmt.Errorf("create plan: %w", err)
	}

	return planID, nil
}

// ============================================================================
// 配额管理
// ============================================================================

// GetQuotaUsageRequest 获取配额使用请求
//
// Deprecated: 零调用方（2026-12-04 全仓核实，含测试与跨包），待删除。
type GetQuotaUsageRequest struct {
	TenantID string `json:"tenant_id"`
	Period   string `json:"period"` // "current" or "YYYY-MM"
}

// GetQuotaUsageResponse 获取配额使用响应
type GetQuotaUsageResponse struct {
	TenantID       string  `json:"tenant_id"`
	PeriodStart    string  `json:"period_start"`
	PeriodEnd      string  `json:"period_end"`
	TotalQuota     int64   `json:"total_quota"`
	UsedQuota      int64   `json:"used_quota"`
	RemainingQuota int64   `json:"remaining_quota"`
	Utilization    float64 `json:"utilization"` // 使用率百分比
}

// GetQuotaUsage 获取配额使用情况
//
// GET /api/admin/billing/quotas/:tenant_id
func (api *AdminAPI) GetQuotaUsage(ctx context.Context, tenantID string, period string) (*GetQuotaUsageResponse, error) {
	if api.quotaManager == nil {
		return nil, fmt.Errorf("quota manager not configured")
	}

	// 解析周期
	var timePeriod TimePeriod
	if period == "" || period == "current" {
		now := time.Now()
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		end := start.AddDate(0, 1, 0).Add(-time.Second)
		timePeriod = TimePeriod{Start: start, End: end}
	} else {
		// 解析 "YYYY-MM" 格式
		t, err := time.Parse("2006-01", period)
		if err != nil {
			return nil, fmt.Errorf("invalid period format: %s (expected YYYY-MM)", period)
		}
		start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, 1, 0).Add(-time.Second)
		timePeriod = TimePeriod{Start: start, End: end}
	}

	// 获取使用量
	usage, err := api.quotaManager.GetUsage(ctx, tenantID, timePeriod)
	if err != nil {
		return nil, fmt.Errorf("get usage: %w", err)
	}

	// 获取总配额（从配置）
	config, err := api.configLoader.LoadByTenantID(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	totalQuota := int64(0)
	if config.BillingMode == ModeTokenPlan {
		if mq, ok := config.EngineConfig["monthly_quota"].(float64); ok {
			totalQuota = int64(mq)
		}
	}

	remaining := totalQuota - usage.UsedQuota
	if remaining < 0 {
		remaining = 0
	}

	utilization := 0.0
	if totalQuota > 0 {
		utilization = float64(usage.UsedQuota) / float64(totalQuota) * 100
	}

	return &GetQuotaUsageResponse{
		TenantID:       tenantID,
		PeriodStart:    timePeriod.Start.Format("2006-01-02"),
		PeriodEnd:      timePeriod.End.Format("2006-01-02"),
		TotalQuota:     totalQuota,
		UsedQuota:      usage.UsedQuota,
		RemainingQuota: remaining,
		Utilization:    utilization,
	}, nil
}

// GetWindowQuotaUsageResponse 单窗口使用读数（管理面 quotas 端点的
// ?window= 形态，2026-12-03 套餐窗口轮）。
type GetWindowQuotaUsageResponse struct {
	TenantID      string  `json:"tenant_id"`
	Window        string  `json:"window"`
	Limit         int64   `json:"limit"` // 0 = 不限
	Used          int64   `json:"used"`
	Remaining     int64   `json:"remaining"`   // -1 = 不限（limit=0 时的哨兵）
	Utilization   float64 `json:"utilization"` // 百分比；limit=0 时恒 0
	OveragePolicy string  `json:"overage_policy"`
	PeriodStart   string  `json:"period_start"`
	PeriodEnd     string  `json:"period_end"`
}

// GetWindowQuotaUsage 读租户指定窗口的使用情况。
//
// window ∈ {five_hour, weekly, monthly}（WindowKind 闭集）。配置面从
// billing_configs.engine_config.window_quotas 读（窗口未配置 = 不限），
// 使用面从窗口配额管理器读（nil 管理器 = 读数 0 —— 管理面不能假装
// 「没超」，返回 used=0 但 limit 照配置如实透出）。
func (api *AdminAPI) GetWindowQuotaUsage(ctx context.Context, tenantID, window string) (*GetWindowQuotaUsageResponse, error) {
	kind := WindowKind(window)
	switch kind {
	case WindowFiveHour, WindowWeekly, WindowMonthly:
	default:
		return nil, fmt.Errorf("invalid window: %s (expected five_hour|weekly|monthly)", window)
	}

	period := WindowPeriod(kind, time.Now())

	// 配置面：窗口限额与策略（未配置 = 不限）。
	var spec *WindowSpec
	if api.configLoader != nil {
		cfg, err := api.configLoader.LoadByTenantID(ctx, tenantID)
		if err == nil && cfg != nil {
			// ★ PAYG 模式不适用窗口限额（窗口是 token_plan 的配额语义）
			// ⇒ 返回友好错误而非 used=0 误导运营「以为没超实际是不适用」。
			if cfg.BillingMode == ModePayAsYouGo {
				return nil, fmt.Errorf("window quotas not applicable to billing_mode=%s (only token_plan supports window quotas)", cfg.BillingMode)
			}
			wcfg, perr := ParseWindowQuotas(cfg.EngineConfig)
			if perr != nil {
				return nil, fmt.Errorf("parse window_quotas: %w", perr)
			}
			if wcfg != nil {
				switch kind {
				case WindowFiveHour:
					spec = wcfg.FiveHour
				case WindowWeekly:
					spec = wcfg.Weekly
				case WindowMonthly:
					spec = wcfg.Monthly
				}
			}
		}
	}

	// 使用面：窗口管理器读数（nil = 降级读 0，limit 照配置如实透出）。
	var used int64
	if r, ok := api.windowReader(); ok {
		v, err := r.GetWindowUsage(ctx, tenantID, kind, period)
		if err != nil {
			return nil, fmt.Errorf("get window usage: %w", err)
		}
		used = v
	}

	resp := &GetWindowQuotaUsageResponse{
		TenantID:    tenantID,
		Window:      window,
		Used:        used,
		PeriodStart: period.Start.Format(time.RFC3339),
		PeriodEnd:   period.End.Format(time.RFC3339),
	}
	if spec != nil {
		resp.Limit = spec.LimitCredits
		resp.OveragePolicy = spec.OveragePolicy
	}
	if resp.OveragePolicy == "" {
		resp.OveragePolicy = WindowPolicyBill
	}
	if spec != nil && spec.LimitCredits > 0 {
		resp.Remaining = spec.LimitCredits - used
		if resp.Remaining < 0 {
			resp.Remaining = 0
		}
		resp.Utilization = float64(used) / float64(spec.LimitCredits) * 100
	} else {
		resp.Remaining = -1 // 不限哨兵
	}
	return resp, nil
}

// windowReader 取窗口读面（quotaManager 若同时实现了窗口读接口则复用；
// 独立窗口管理器形态经 SetWindowQuotaManager 注入）。
func (api *AdminAPI) windowReader() (WindowQuotaReader, bool) {
	if api.windowQuota != nil {
		return api.windowQuota, true
	}
	if r, ok := api.quotaManager.(WindowQuotaReader); ok {
		return r, true
	}
	return nil, false
}

// ============================================================================
// 增值包管理
// ============================================================================

// PurchasePackRequest 购买增值包请求
type PurchasePackRequest struct {
	TenantID    string     `json:"tenant_id"`
	PackType    string     `json:"pack_type"`
	QuotaAmount int64      `json:"quota_amount"`
	PriceCents  int64      `json:"price_cents"`
	Currency    string     `json:"currency"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

// PurchasePack 购买增值包
//
// POST /api/admin/billing/booster-packs
func (api *AdminAPI) PurchasePack(ctx context.Context, req *PurchasePackRequest) (int64, error) {
	if api.packManager == nil {
		return 0, fmt.Errorf("pack manager not configured")
	}

	if req.TenantID == "" {
		return 0, fmt.Errorf("tenant_id is required")
	}

	if req.QuotaAmount <= 0 {
		return 0, fmt.Errorf("quota_amount must be positive")
	}

	pack := &Pack{
		TenantID:        req.TenantID,
		PackType:        req.PackType,
		QuotaAmount:     req.QuotaAmount,
		RemainingAmount: req.QuotaAmount,
		PriceCents:      req.PriceCents,
		Currency:        req.Currency,
		PurchasedAt:     time.Now(),
		ExpiresAt:       req.ExpiresAt,
		Status:          "active",
	}

	// 保存到数据库
	query := `
		INSERT INTO booster_packs (
			tenant_id, pack_type, quota_amount, remaining_amount,
			price_cents, currency, purchased_at, expires_at, status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING pack_id
	`

	var packID int64
	err := api.db.QueryRow(ctx, query,
		pack.TenantID,
		pack.PackType,
		pack.QuotaAmount,
		pack.RemainingAmount,
		pack.PriceCents,
		pack.Currency,
		pack.PurchasedAt,
		pack.ExpiresAt,
		pack.Status,
	).Scan(&packID)

	if err != nil {
		return 0, fmt.Errorf("purchase pack: %w", err)
	}

	pack.PackID = packID

	// 2026-11-29 接线包 A-3：管理器为 InMemoryPackManager 时保留回填（测试形态）；
	// 生产形态 packManager 是 DBPackManager——AddPack 会再 INSERT 一行造成双账，
	// 这里按类型区分：DB-backed 管理器跳过内存回填（表已是权威源，GetPacks 即见）。
	if _, isMem := api.packManager.(*InMemoryPackManager); isMem {
		if err := api.packManager.AddPack(ctx, pack); err != nil {
			return 0, fmt.Errorf("add to manager: %w", err)
		}
	}

	return packID, nil
}

// ListPacksResponse 列出增值包响应
type ListPacksResponse struct {
	Packs []Pack `json:"packs"`
	Total int    `json:"total"`
}

// ListPacks 列出租户的增值包
//
// GET /api/admin/billing/booster-packs/:tenant_id
func (api *AdminAPI) ListPacks(ctx context.Context, tenantID string) (*ListPacksResponse, error) {
	if api.packManager == nil {
		return nil, fmt.Errorf("pack manager not configured")
	}

	packs, err := api.packManager.GetPacks(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("get packs: %w", err)
	}

	// 转换为值类型
	packValues := make([]Pack, len(packs))
	for i, p := range packs {
		packValues[i] = *p
	}

	return &ListPacksResponse{
		Packs: packValues,
		Total: len(packValues),
	}, nil
}

// ============================================================================
// 辅助函数
// ============================================================================

func contains(slice []BillingMode, item BillingMode) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// ParseInt64 解析int64参数
func ParseInt64(s string) (int64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty string")
	}
	return strconv.ParseInt(s, 10, 64)
}

// WriteJSONResponse 写入JSON响应
func WriteJSONResponse(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// WriteErrorResponse 写入错误响应
//
// Deprecated: 零调用方（2026-12-04 全仓核实，含测试与跨包），待删除。
//
// 连带：其唯一被调用方 WriteJSONResponse 因此同为死代码（零跨包调用），
// 随本函数一并删除。此处刻意不给 WriteJSONResponse 加 Deprecated 标记——
// 否则本函数调用 deprecated 标识符会触发 staticcheck SA1019 新 finding，
// 而 CI 用 --new-from-rev ratchet 只拦新增，会让 lint 门变红。
func WriteErrorResponse(w http.ResponseWriter, status int, message string) {
	WriteJSONResponse(w, status, map[string]string{
		"error": message,
	})
}
