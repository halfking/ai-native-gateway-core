package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrBillingConfigNotFound 表示「该租户/查询条件下没有计费配置行」（区别于
// DB/网络错误）。写路径 UpdateBillingConfig 用 errors.Is 区分「新建」与「读取失败」：
// 前者允许按默认值创建，后者必须返回错误而不是拿默认值覆盖旧配置。
var ErrBillingConfigNotFound = errors.New("billing config not found")

// ConfigLoader 定义配置加载接口（用于测试和依赖注入）。
type ConfigLoader interface {
	LoadByTenantID(ctx context.Context, tenantID string) (*BillingConfig, error)
}

// DatabaseConfigLoader 从数据库加载计费配置
//
// 实现特性：
// - 自动集成多级缓存
// - 支持API Key、租户ID、用户ID多种查询
// - 预加载热门配置
// - 配置失效管理
type DatabaseConfigLoader struct {
	pool  *pgxpool.Pool
	cache BillingConfigCache
}

// NewDatabaseConfigLoader 创建数据库配置加载器
func NewDatabaseConfigLoader(pool *pgxpool.Pool, cache BillingConfigCache) *DatabaseConfigLoader {
	return &DatabaseConfigLoader{
		pool:  pool,
		cache: cache,
	}
}

// LoadByAPIKey 通过API Key加载计费配置
//
// 查询流程：
// 1. 尝试从缓存获取
// 2. 未命中则查询数据库：api_keys → api_key_billing_map → billing_configs
// 3. 加载成功后回填缓存
func (l *DatabaseConfigLoader) LoadByAPIKey(ctx context.Context, apiKey string) (*BillingConfig, error) {
	// 生成缓存键
	cacheKey := CacheKey{}.ForAPIKey(apiKey)

	// 1. 尝试从缓存获取
	if l.cache != nil {
		config, err := l.cache.Get(ctx, cacheKey)
		if err == nil && config != nil {
			return config, nil
		}
		// ★ 12h 审计轮 A-9：「缓存的 L3 读函数**就是**本 loader 的 DB 读路径」
		//   （setup.go 的多级缓存按键前缀分流到 loadFromDBByAPIKey）⇒ 缓存读到
		//   「无此行」时，数据库**已经查过一遍**。旧实现在这里**再查一遍**
		//   ⇒ 未接入分层的租户**每请求 2 次等价 DB 查询**（且错误路径不写缓存
		//   ⇒ 永不复用）。修法：命中 pgx.ErrNoRows ⇒ 直接上抛缓存的错误
		//   （它带着原始 sentinel，errors.Is 照常成立）⇒ 不再二次查询。
		//   ★ 其它错误（Redis 故障/缓存层坏掉）**仍走**下面的直查 ⇒ 缓存层
		//   故障时 DB 直查仍是兜底（行为不变）。
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}

	// 2. 从数据库查询
	config, err := l.loadFromDBByAPIKey(ctx, apiKey)
	if err != nil {
		return nil, fmt.Errorf("load from database: %w", err)
	}

	if config == nil {
		return nil, fmt.Errorf("config not found for api_key")
	}

	// 3. 回填缓存
	config.LoadedAt = time.Now()
	if l.cache != nil {
		l.cache.Set(ctx, cacheKey, config)
	}

	return config, nil
}

// LoadByTenantID 通过租户ID加载计费配置
func (l *DatabaseConfigLoader) LoadByTenantID(ctx context.Context, tenantID string) (*BillingConfig, error) {
	cacheKey := CacheKey{}.ForTenant(tenantID)

	// 尝试从缓存获取
	if l.cache != nil {
		config, err := l.cache.Get(ctx, cacheKey)
		if err == nil && config != nil {
			return config, nil
		}
		// ★ 12h 审计轮 A-9：同 LoadByAPIKey —— 缓存的 L3 已经查过数据库 ⇒
		//   「无此行」时不再二次查询（未接入分层的租户每请求 2 次等价查询）。
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("config not found for tenant: %s: %w", tenantID, ErrBillingConfigNotFound)
		}
	}

	// 从数据库加载
	config, err := l.loadFromDBByTenant(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("load from database: %w", err)
	}

	if config == nil {
		return nil, fmt.Errorf("config not found for tenant: %s: %w", tenantID, ErrBillingConfigNotFound)
	}

	// 回填缓存
	config.LoadedAt = time.Now()
	if l.cache != nil {
		l.cache.Set(ctx, cacheKey, config)
	}

	return config, nil
}

// LoadByUserID 通过用户ID加载计费配置
func (l *DatabaseConfigLoader) LoadByUserID(ctx context.Context, userID string) (*BillingConfig, error) {
	// 注意：需要先获取租户ID，简化实现假设user_id格式包含租户信息
	// 实际实现需要查询 users 表获取 tenant_id

	// 从数据库加载（简化查询）
	query := `
		SELECT bc.id, bc.tenant_id, bc.user_id, bc.billing_mode, bc.plan_id,
		       bc.engine_config, bc.discount_rules, bc.quota_limits,
		       bc.cache_priority, bc.cache_ttl_seconds, bc.preload_hint,
		       bc.created_at, bc.updated_at
		FROM billing_configs bc
		WHERE bc.user_id = $1
		LIMIT 1
	`

	var config BillingConfig
	var planID *int64
	var engineConfigJSON, discountRulesJSON, quotaLimitsJSON []byte
	var cacheTTLSeconds int

	err := l.pool.QueryRow(ctx, query, userID).Scan(
		&config.ID,
		&config.TenantID,
		&config.UserID,
		&config.BillingMode,
		&planID,
		&engineConfigJSON,
		&discountRulesJSON,
		&quotaLimitsJSON,
		&config.CacheHint.Priority,
		&cacheTTLSeconds,
		&config.CacheHint.PreloadHint,
		&config.CreatedAt,
		&config.UpdatedAt,
	)

	if err != nil {
		return nil, fmt.Errorf("query user config: %w", err)
	}

	config.PlanID = planID
	config.CacheHint.TTL = time.Duration(cacheTTLSeconds) * time.Second

	// 解析JSON字段
	if err := json.Unmarshal(engineConfigJSON, &config.EngineConfig); err != nil {
		return nil, fmt.Errorf("parse engine_config: %w", err)
	}

	if len(discountRulesJSON) > 0 {
		if err := json.Unmarshal(discountRulesJSON, &config.DiscountRules); err != nil {
			return nil, fmt.Errorf("parse discount_rules: %w", err)
		}
	}

	if len(quotaLimitsJSON) > 0 {
		config.QuotaLimits = &QuotaLimits{}
		if err := json.Unmarshal(quotaLimitsJSON, config.QuotaLimits); err != nil {
			return nil, fmt.Errorf("parse quota_limits: %w", err)
		}
	}

	config.LoadedAt = time.Now()
	return &config, nil
}

// PreloadHotConfigs 预加载热门配置
//
// 基于 request_stats_hourly 表识别热门API Key，提前加载到缓存。
// 策略：最近1小时请求数 > 阈值的前N个
func (l *DatabaseConfigLoader) PreloadHotConfigs(ctx context.Context, limit int) error {
	if l.cache == nil {
		return fmt.Errorf("cache not configured")
	}

	// 查询热门API Keys
	// 2026-11-29 接线包 A-8（12h 审计 §三.A）：本战役自产的 api_key_billing_map
	// 只有 api_key_id 列，原查询的 akbm.api_key_hash 上线即 42703（列不存在）。
	// 改为 join api_keys 取 key_hash（loadFromDBByAPIKey 的既有 join 口径一致：
	// ak.id = akbm.api_key_id），只在有映射的 key 上预加载。
	query := `
		SELECT ak.key_hash
		FROM api_key_billing_map akbm
		INNER JOIN api_keys ak ON ak.id = akbm.api_key_id
		WHERE akbm.request_count_1h > 100  -- 阈值：1小时内>100次请求
		ORDER BY akbm.request_count_1h DESC
		LIMIT $1
	`

	rows, err := l.pool.Query(ctx, query, limit)
	if err != nil {
		return fmt.Errorf("query hot api keys: %w", err)
	}
	defer rows.Close()

	preloadCount := 0
	for rows.Next() {
		var apiKeyHash string
		if err := rows.Scan(&apiKeyHash); err != nil {
			continue
		}

		// 加载配置（会自动缓存）
		_, err := l.LoadByAPIKey(ctx, apiKeyHash)
		if err != nil {
			// 记录错误但继续下一个
			continue
		}

		preloadCount++
	}
	// ★ 2026-11-30 双周审计轮 A7：★ 补终止检查。
	//
	// ★ 【缺陷】★ 循环里对 Scan/Load 失败都是 `continue`（★ 跳行容错 ★）⇒ ★
	// ★ 但 **rows 迭代本身**的中断（★ 网络断 / ctx 超时 ★）没有终止检查 ⇒ ⇒
	// ★ `internal/rowsguard` 那道门在尖端就是**红的** ⇒ ⇒ `make test-short`
	// ★ 因此 EXIT=2 ⇒ ⇒ CI 的「Build + Unit」作业在尖端就红。
	//
	// ★ 【为什么这里必须**报错**而不是只留日志】★ ★ 本函数是**热门 key预热**
	// ★（★ 目的是把热点 key 的计费配置提前塞进缓存 ★）⇒ ★ 迭代中断 ⇒ ★
	// ★ ★ 只预热了一部分 key ⇒ ⇒ ★ 其余热点 key 在**真实请求**到来时才会
	// ★ ★ 走 DB 慢路径 ⇒ ⇒ ★ 那不是「少预热几个」而是「**热点路径退化**」
	// ★ ⇒ ⇒ ★ 必须让调用方知道「这次预热不完整」⇒ ⇒ ★ 而不是静默成功。
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate hot api keys: %w", err)
	}

	return nil
}

// InvalidateCache 失效指定租户的缓存
func (l *DatabaseConfigLoader) InvalidateCache(ctx context.Context, tenantID string) error {
	if l.cache == nil {
		return nil
	}

	return l.cache.InvalidateTenant(ctx, tenantID)
}

// 内部方法：从数据库加载配置

func (l *DatabaseConfigLoader) loadFromDBByAPIKey(ctx context.Context, apiKey string) (*BillingConfig, error) {
	// 通过API Key查询配置
	// 路径：api_keys → api_key_billing_map → billing_configs
	query := `
		SELECT bc.id, bc.tenant_id, bc.user_id, bc.billing_mode, bc.plan_id,
		       bc.engine_config, bc.discount_rules, bc.quota_limits,
		       bc.cache_priority, bc.cache_ttl_seconds, bc.preload_hint,
		       bc.created_at, bc.updated_at
		FROM billing_configs bc
		INNER JOIN api_key_billing_map akbm ON akbm.billing_config_id = bc.id
		INNER JOIN api_keys ak ON ak.id = akbm.api_key_id
		WHERE ak.key_hash = $1
		LIMIT 1
	`

	return l.scanConfig(ctx, query, apiKey)
}

func (l *DatabaseConfigLoader) loadFromDBByTenant(ctx context.Context, tenantID string) (*BillingConfig, error) {
	query := `
		SELECT id, tenant_id, user_id, billing_mode, plan_id,
		       engine_config, discount_rules, quota_limits,
		       cache_priority, cache_ttl_seconds, preload_hint,
		       created_at, updated_at
		FROM billing_configs
		WHERE tenant_id = $1 AND user_id IS NULL
		LIMIT 1
	`

	return l.scanConfig(ctx, query, tenantID)
}

func (l *DatabaseConfigLoader) scanConfig(ctx context.Context, query string, args ...interface{}) (*BillingConfig, error) {
	var config BillingConfig
	var planID *int64
	var engineConfigJSON, discountRulesJSON, quotaLimitsJSON []byte
	var cacheTTLSeconds int

	// 2026-11-29 接线包冒烟实测（setup_smoke_realdb）：user_id 是可空列，
	// 直接扫进 &config.UserID（string）在租户级配置（user_id NULL）上必炸
	// 「cannot scan NULL into *string」——与 L165 修的 provider 候选
	// _mc_family NULL 扫描同族。JOIN/可空列一律经可空指针中转。
	var userID *string
	err := l.pool.QueryRow(ctx, query, args...).Scan(
		&config.ID,
		&config.TenantID,
		&userID,
		&config.BillingMode,
		&planID,
		&engineConfigJSON,
		&discountRulesJSON,
		&quotaLimitsJSON,
		&config.CacheHint.Priority,
		&cacheTTLSeconds,
		&config.CacheHint.PreloadHint,
		&config.CreatedAt,
		&config.UpdatedAt,
	)

	if err != nil {
		return nil, err
	}

	if userID != nil {
		config.UserID = *userID
	}
	config.PlanID = planID
	config.CacheHint.TTL = time.Duration(cacheTTLSeconds) * time.Second

	// 解析JSON字段
	if err := json.Unmarshal(engineConfigJSON, &config.EngineConfig); err != nil {
		return nil, fmt.Errorf("parse engine_config: %w", err)
	}

	if len(discountRulesJSON) > 0 {
		if err := json.Unmarshal(discountRulesJSON, &config.DiscountRules); err != nil {
			return nil, fmt.Errorf("parse discount_rules: %w", err)
		}
	}

	if len(quotaLimitsJSON) > 0 {
		config.QuotaLimits = &QuotaLimits{}
		if err := json.Unmarshal(quotaLimitsJSON, config.QuotaLimits); err != nil {
			return nil, fmt.Errorf("parse quota_limits: %w", err)
		}
	}

	return &config, nil
}

// UpdateRequestStats 更新API Key的请求统计
//
// 应该在每次请求处理后调用，用于识别热数据。
//
// Deprecated: 零调用方（2026-12-04 全仓核实，含测试与跨包），待删除。
func (l *DatabaseConfigLoader) UpdateRequestStats(ctx context.Context, apiKeyID int64) error {
	query := `
		INSERT INTO api_key_billing_map (api_key_id, billing_config_id, request_count_1h, last_used_at)
		VALUES ($1, (SELECT billing_config_id FROM api_key_billing_map WHERE api_key_id = $1), 1, NOW())
		ON CONFLICT (api_key_id) 
		DO UPDATE SET 
			request_count_1h = api_key_billing_map.request_count_1h + 1,
			last_used_at = NOW()
	`

	_, err := l.pool.Exec(ctx, query, apiKeyID)
	return err
}

// ResetHourlyStats 重置小时统计
//
// 应该通过定时任务每小时调用一次，重置计数器。
//
// Deprecated: 零调用方（2026-12-04 全仓核实，含测试与跨包），待删除。
func (l *DatabaseConfigLoader) ResetHourlyStats(ctx context.Context) error {
	query := `
		UPDATE api_key_billing_map 
		SET request_count_1h = 0
		WHERE last_used_at < NOW() - INTERVAL '1 hour'
	`

	_, err := l.pool.Exec(ctx, query)
	return err
}

// ListTenantsByMode 查询指定计费模式的所有租户列表
//
// 参数：
//   - ctx: 上下文
//   - mode: 计费模式（ModePayAsYouGo / ModeTokenPlan / ModeBoosterPack）
//
// 返回：
//   - 租户 ID 列表
//
// 用途：
//   - 配额重置定时任务：遍历所有 token_plan 租户
//   - 增值包过期检查：遍历所有 booster_pack 租户
//   - 指标采集：批量查询租户状态
//
// 注意：billing_configs 表没有 is_active 列（见 migration 1008），
// 仅按 billing_mode 过滤。
func (l *DatabaseConfigLoader) ListTenantsByMode(ctx context.Context, mode BillingMode) ([]string, error) {
	query := `
		SELECT DISTINCT tenant_id
		FROM billing_configs
		WHERE billing_mode = $1
		ORDER BY tenant_id
	`

	rows, err := l.pool.Query(ctx, query, mode)
	if err != nil {
		return nil, fmt.Errorf("query tenants by mode: %w", err)
	}
	defer rows.Close()

	var tenantIDs []string
	for rows.Next() {
		var tenantID string
		if err := rows.Scan(&tenantID); err != nil {
			return nil, fmt.Errorf("scan tenant_id: %w", err)
		}
		tenantIDs = append(tenantIDs, tenantID)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}

	return tenantIDs, nil
}

// ListTenantQuotaLimits 列出各租户当前的**月度配额上限**（QuotaLimitLister 实现）。
//
// ★ 12h 审计轮 A-5：配额使用率指标的分母。RedisQuotaManager 只持有计数器
//
//	⇒ 拿不到上限 ⇒ 使用率永不写入、剩余量恒 0 ⇒ 两条 Prometheus 规则永久
//	常亮。真值在 billing_configs.engine_config.monthly_quota（与引擎自己
//	的 totalUsed > MonthlyQuota 同量纲）。
//
// ★ 只取**租户级**配置行（user_id IS NULL）⇒ 与 loadFromDBByTenant 的
//
//	WHERE 条件逐字一致 ⇒ 指标口径与引擎口径同源。
//
// ★ engine_config 是 jsonb 且由管理面自由填写 ⇒ 数值形态不可信 ⇒ 用正则
//
//	判形状后再 cast（否则一句 `::numeric` 就能让**整条查询**报错 ⇒ 采集
//	全灭）；非数值一律按 0 处理（= 未知上限 ⇒ 不写该租户的指标）。
func (l *DatabaseConfigLoader) ListTenantQuotaLimits(ctx context.Context, mode BillingMode) (map[string]int64, error) {
	query := `
		SELECT tenant_id,
		       CASE WHEN (engine_config->>'monthly_quota') ~ '^[0-9]+(\.[0-9]+)?$'
		            THEN (engine_config->>'monthly_quota')::numeric::text
		            ELSE '0' END
		FROM billing_configs
		WHERE billing_mode = $1 AND user_id IS NULL
	`

	rows, err := l.pool.Query(ctx, query, mode)
	if err != nil {
		return nil, fmt.Errorf("query tenant quota limits: %w", err)
	}
	defer rows.Close()

	limits := map[string]int64{}
	for rows.Next() {
		var tenantID string
		var raw *string
		if err := rows.Scan(&tenantID, &raw); err != nil {
			return nil, fmt.Errorf("scan tenant quota limit: %w", err)
		}
		if raw == nil {
			continue
		}
		v, perr := strconv.ParseFloat(*raw, 64)
		if perr != nil {
			// 形状已由 SQL 的正则把过 ⇒ 到这里说明数值溢出/格式异常 ⇒ 视为未知。
			slog.Warn("billing loader: unparsable monthly_quota, treating as unknown",
				"tenant_id", tenantID, "value", *raw, "error", perr)
			continue
		}
		limits[tenantID] = int64(v)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate quota limit rows: %w", err)
	}

	return limits, nil
}

// ListTenantWindowConfigs 列出所有已配置窗口配额的租户窗口（WindowQuotaConfigLister 实现）。
//
// ★ 2026-12-05 批判式审计轮（N1 假接线根修）：L332 轮的接线
// `lister.(WindowQuotaConfigLister)` 依赖 TenantLister 顺带实现
// ListTenantWindowConfigs，但生产传入的 *DatabaseConfigLoader 当时只有
// ListTenantsByMode ⇒ 断言在生产**恒失败、静默跳过** ⇒
// billing_window_quota_* 指标依旧是恒 0（假接线未被任何门拦住：
// NewDBWindowQuotaConfigLister 当时零构造方、collectMetrics 零窗口用例）。
//
// ★ 形状契约（与读面同源，不另立口径）：window_quotas 按
// ParseWindowQuotas 的**对象形状**（{"five_hour":{"limit_credits":…},…}）
// 解析——管理面 GET /api/admin/billing/quotas 的读数同走该函数。
// （原 DBWindowQuotaConfigLister 按**数组形状**解析 ⇒ 与生产读面自相矛盾，
// 属形状幻觉 ⇒ 本轮整体删除。）
//
// ★ ★ 而【★ 剥层口径的修正（★ 2026-12-05 L343 轮、★ 真库实测逼出来的 ★）★★】★★：★
// ★ ★ 本函数原先 SELECT 的是 `engine_config->'window_quotas'`（★ **剥了一层** ★）
// ★ ⇒ ★ ⇒ 而它随后 `json.Unmarshal(raw, &engineConfig)` 把**剥层后的结果**
// ★ 当成**完整 engine_config**、★ 再交给 `ParseWindowQuotas(engineConfig)` ★
// ★ ⇒ ★ ⇒ **而 ParseWindowQuotas 找的是 `engineConfig["window_quotas"]`**（★
// ★ 它按定义吃的是**完整 engine_config** ★）⇒ ★ ⇒ **剥层后那个键不存在** ⇒
// ★ ⇒ **返回 (nil, nil)** ⇒ ★ ⇒ **该租户被 `continue` 跳过** ⇒ ★ ⇒
// ★ ⇒ ★ **⇒ 真库上这条查询一条都取不到 ⇒ 指标仍然恒 0** ★｜★ ★ **⇒ 而
// ★ 【这意味着「N1 假接线根修」只修掉了【断言恒失败】、★ 却没修掉【指标恒 0】
// ★ 这个真症状】** ★｜★ ★ **⇒ 而生产读面（`ParseWindowQuotas(cfg.EngineConfig)`、
// ★ `admin_api.GetWindowQuotaUsage`、★ `token_plan_engine.go`）吃的是**完整
// ★ engine_config** ★ ⇒ ★ ⇒ **⇒ 所以本函数必须取完整 `engine_config`**（★
// ★ 与读面逐字同源 ★）★ ｜★ ★ **而【怎么发现的】★★**：★ 本轮末真库门在真 PG
// ★ 上实跑 ⇒ ★ 数据在库里、★ WHERE 条件逐条命中、★ **但 loader 返回 0 条**
// ★ ⇒ ★ ⇒ 顺着读到「SELECT 剥层」与「ParseWindowQuotas 找键」这一对 ⇒ ★ ⇒
// ★ ⇒ **用一个 12 行探针复现**（★ unmarshal 剥层结果 ⇒ ParseWindowQuotas
// ★ 返回 nil ★）⇒ ★ ⇒ **确诊** ★｜★ ★ **而【为什么不改 SQL 而改解析器】★★**：
// ★ ★ 改 SQL 取完整 engine_config ＝ **单一真源**（★ 读面、★ 使用面、★ 采集面
// ★ 三处吃的是同一个形状 ★）⇒ ★ ⇒ 而另立一个「接受剥层输入」的解析入口 ＝
// ★ **又开一个口径** ⇒ ★ ⇒ **与上游 N1 删掉数组形状实现的同一个病根**（★
// ★ 形状幻觉 ＝ 同一份数据两套形状 ★）⇒ ★ ⇒ **不这么做** ★★
//
// ★ 过滤口径与解析纪律：
//   - 只取**租户级**配置行（user_id IS NULL，与 ListTenantQuotaLimits 同款）；
//   - WHERE 里的 jsonb_typeof 过滤仍按 `engine_config->'window_quotas'` 判形
//     （★ 那是**过滤条件**、★ 不是**取值形状** ★）；
//   - limit_credits <= 0 = 不限 ⇒ 不监控（与 L332 原口径一致）；
//   - 单租户解析失败**跳过不中断**（fail-safe：部分失败不灭掉整体采集），
//     与 ParseWindowQuotas 的返回 error 语义对齐后降级为 Warn。
func (l *DatabaseConfigLoader) ListTenantWindowConfigs(ctx context.Context) ([]TenantWindowSpec, error) {
	if l.pool == nil {
		return nil, fmt.Errorf("window quota config lister: nil pool")
	}
	const query = `
		SELECT tenant_id, engine_config
		FROM billing_configs
		WHERE user_id IS NULL
		  AND engine_config->'window_quotas' IS NOT NULL
		  AND jsonb_typeof(engine_config->'window_quotas') = 'object'
		  AND jsonb_typeof(engine_config->'window_quotas') <> 'null'
	`
	rows, err := l.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("window quota config lister: query failed: %w", err)
	}
	defer rows.Close()

	var result []TenantWindowSpec
	for rows.Next() {
		var tenantID string
		var raw []byte
		if err := rows.Scan(&tenantID, &raw); err != nil {
			return nil, fmt.Errorf("window quota config lister: scan failed: %w", err)
		}
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var engineConfig map[string]interface{}
		if err := json.Unmarshal(raw, &engineConfig); err != nil {
			// 单租户形状坏 ⇒ 跳过不中断（fail-safe，与 L332 原注释契约一致）。
			slog.Warn("billing loader: unparsable window_quotas, skipping tenant",
				"tenant_id", tenantID, "error", err)
			continue
		}
		wcfg, perr := ParseWindowQuotas(engineConfig)
		if perr != nil || wcfg == nil {
			if perr != nil {
				slog.Warn("billing loader: invalid window_quotas, skipping tenant",
					"tenant_id", tenantID, "error", perr)
			}
			continue
		}
		for _, pair := range []struct {
			kind WindowKind
			spec *WindowSpec
		}{
			{WindowFiveHour, wcfg.FiveHour},
			{WindowWeekly, wcfg.Weekly},
			{WindowMonthly, wcfg.Monthly},
		} {
			// limit_credits <= 0 = 不限 = 不需要监控（L332 原口径）。
			if pair.spec == nil || pair.spec.LimitCredits <= 0 {
				continue
			}
			result = append(result, TenantWindowSpec{
				TenantID: tenantID,
				Window:   pair.kind,
				Spec:     pair.spec,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("window quota config lister: iteration failed: %w", err)
	}
	return result, nil
}

// 编译期断言（2026-12-05 N1 假接线根修）：cron.collectMetrics 里的
// `lister.(WindowQuotaConfigLister)` 可选接口断言依赖本类型实现该方法；
// 断言放编译期 ⇒ 实现被误删/改名时**编译失败**，而不是运行时静默跳过、
// 指标恒 0（L332 轮正是漏在这：断言恒失败无人知）。
var _ WindowQuotaConfigLister = (*DatabaseConfigLoader)(nil)
