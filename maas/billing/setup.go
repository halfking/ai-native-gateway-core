package billing

// 2026-11-29 接线包第二批（handoff P0 任务 2/3）：计费组件栈一键装配。
//
// main.go 在 adminHandler 构造点调用 SetupStack 代替上一批的 db-only 兜底：
//   - Redis 在场 ⇒ L2=ResilientRedisCache（billing: 前缀命名空间，与
//     会话/指纹槽共享同一实例不同键域）＋ RedisQuotaManager（quota: 前缀）；
//   - Redis 缺席 ⇒ 仅 L1 内存缓存（loader 回退 L3=数据库，语义不变）；
//   - 引擎工厂注册三内置引擎（pay_as_you_go / token_plan / booster_pack）；
//   - DBPackManager（A-3 的表权威源）。
//
// 返回的 Stack 同时供 AdminAPI（管理面）与后续数据面鉴权接线使用。
// Redis 拨不通不需要预先 ping：Resilient 层自容错（Get 降级 L1→L3，
// Set/Delete 走错误回调），这正是 A-5 修订后的契约——失效路径的错误
// 由 Delete 的错误回调如实上报，不阻塞装配。

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Stack 计费组件栈（装配产物）。
type Stack struct {
	// Factory 三内置引擎已注册。
	Factory *BillingEngineFactory
	// Cache 多级缓存（L1 必有；L2 视 Redis 是否在场）。
	Cache *MultiLevelCache
	// Loader DB 配置加载器（L3 权威 + 缓存回填）。
	Loader *DatabaseConfigLoader
	// QuotaManager Redis 配额管理器（nil = Redis 未装配，套餐配额面降级）。
	QuotaManager QuotaManager
	// Windows 窗口配额管理器（2026-12-03 套餐窗口轮；nil = Redis 未装配，
	// 窗口判定降级恒不超、窗口记账 no-op——窗口限额是增量可选面）。
	Windows interface {
		WindowQuotaReader
		WindowQuotaWriter
	}
	// PackManager DB 增值包管理器（表权威源）。
	PackManager PackManager
	// WindowConfigLister 窗口配额**配置**查询器（PG 面；2026-12-05 L341）。
	//
	// ★ 为什么【单独一个字段】而不是让 Loader 多实现一个接口 ★：
	// ★ 「加载单个租户配置」与「枚举全量窗口配置」是两种职责、两种查询形态
	// ★ ⇒ 分家更清楚 ⇒ 而**显式字段**让「有没有接上」在装配处**一眼可见**
	// ★ （★ 原实现藏在类型断言里 ⇒ 生产恒失败而无人察觉 ★）。
	WindowConfigLister WindowQuotaConfigLister
	// Redis 计费域 Redis 原生客户端（nil = 未装配）。
	Redis *redis.Client
}

// SetupStack 装配计费组件栈。
//
// 参数：
//   - pool: 主 PG 连接池（billing_configs/booster_packs 权威源）
//   - redisClient: 共享 Redis 原生客户端（nil ⇒ 无 L2/配额面）；
//     键域隔离靠 billing:/quota: 前缀，不占独立 DB number
//     （实例的 DB number 分配已满员，加号易撞——键前缀即命名空间）
//   - l1Capacity: L1 条目上限（<=0 取 NewMemoryCache 默认 10000）
func SetupStack(pool *pgxpool.Pool, redisClient *redis.Client, l1Capacity int) (*Stack, error) {
	if pool == nil {
		return nil, fmt.Errorf("billing setup: nil pool")
	}

	var l2 RedisCache
	var quota QuotaManager
	if redisClient != nil {
		l2 = NewResilientRedisCache(redisClient, "billing:", func(op string, err error) {
			// ★ 12h 审计轮 A-9：旧实现是**无条件** fmt.Printf ⇒ 每次 L2 miss
			//   打一行 stdout（且与真 Redis 故障不可区分）。修法：① miss 已由
			//   ErrBillingCacheMiss sentinel 排除（见 redis_cache.go）；② 本回调
			//   改用 slog（结构化、可带 op/键域），不再裸打印到 stdout。
			slog.Warn("billing redis degraded", "op", op, "error", err, "prefix", "billing:")
		})
		quota = NewRedisQuotaManager(redisClient)
	}

	loader := NewDatabaseConfigLoader(pool, nil)

	// L3 回填源：把 loader 的读路径按缓存键前缀分流
	// （billing:apikey:<hash> → loadFromDBByAPIKey；billing:tenant:<id> →
	//  loadFromDBByTenant；billing:user:<tenant:user> → loadFromDBByUserID）。
	// 键前缀即路由语义（CacheKey 生成器是唯一写入口）。
	cache := NewMultiLevelCache(l1Capacity, l2, func(ctx context.Context, key string) (*BillingConfig, error) {
		const (
			pAPI    = "billing:apikey:"
			pTenant = "billing:tenant:"
			pUser   = "billing:user:"
		)
		switch {
		case strings.HasPrefix(key, pAPI):
			return loader.loadFromDBByAPIKey(ctx, strings.TrimPrefix(key, pAPI))
		case strings.HasPrefix(key, pTenant):
			return loader.loadFromDBByTenant(ctx, strings.TrimPrefix(key, pTenant))
		case strings.HasPrefix(key, pUser):
			// CacheKey.ForUser 的键形是 billing:user:<tenantID>:<userID>；
			// LoadByUserID 按 user_id 单列查询 ⇒ 取最后一个冒号后的尾部。
			userID := key[len(pUser):]
			if i := strings.LastIndex(userID, ":"); i >= 0 {
				userID = userID[i+1:]
			}
			return loader.LoadByUserID(ctx, userID)
		default:
			return nil, fmt.Errorf("billing cache: unknown key shape: %s", key)
		}
	})

	// loader 拿到多级缓存（LoadBy* 的 L1/L2 快路径生效）。
	loader.cache = cache

	// 引擎工厂：booster_pack 引擎需要 PackManager（构造顺序在前）；
	// PAYG 的费率与套餐的配额/价格都来自 config（FromConfig* 时绑定），
	// 工厂里注册的是各模式的基础引擎实例（UpdateBillingConfig 的
	// Validate 路径与 ListBillingModes 的 Available 判定都只查工厂）。
	packs := NewDBPackManager(pool)
	factory := NewBillingEngineFactory()
	for _, engine := range []BillingEngine{
		NewPayAsYouGoEngine(0, "CNY"),
		NewTokenPlanEngine(0, "", 1, 1, 0, "CNY", quota),
		NewBoosterPackEngine("fifo", "pay_as_you_go", 0.015, "CNY", packs),
	} {
		if err := factory.Register(engine); err != nil {
			return nil, fmt.Errorf("billing setup: register engine %s: %w", engine.SupportedMode(), err)
		}
	}

	return &Stack{
		Factory:      factory,
		Cache:        cache,
		Loader:       loader,
		QuotaManager: quota,
		Windows: func() interface {
			WindowQuotaReader
			WindowQuotaWriter
		} {
			if redisClient != nil {
				return NewRedisWindowQuotaManager(redisClient)
			}
			return nil
		}(),
		PackManager: packs,
		// ★ 2026-12-05 L343：窗口配额**配置**查询器在此真正接上
		// （★ 原先全仓零实例化 ⇒ 指标面静默不出数 ★）。
		//
		// ★ 而【实现者是谁】经历了一次修正（★ 并行车道先登 ★）：
		// ★ ① 本车道原用 `NewDBWindowQuotaConfigLister(pool)` ⇒ ★ 而上游
		// ★   批判式审计轮 N1 把那个类型**整体删除**了 ⇒ ★ ★ 理由＝它按
		// ★   **数组形状**解析 window_quotas、★ 而生产读面
		// ★   （ParseWindowQuotas／admin_api.GetWindowQuotaUsage）按**对象形状**读
		// ★   ⇒ ★ 两套口径自相矛盾（＝形状幻觉）⇒ ★ ⇒ **上游的更正确** ★
		// ★ ② 上游改让 `*DatabaseConfigLoader` 实现本接口（★ loader.go 有编译期
		// ★   断言 `var _ WindowQuotaConfigLister = (*DatabaseConfigLoader)(nil)` ★）
		// ★   ⇒ ★ ⇒ 而 loader 已在上面构造好、★ 本身就实现了该接口 ⇒ ★
		// ★ ⇒ ⇒ **本处直接用 loader**（★ 单一真源、★ 与生产读面同口径 ★）
		WindowConfigLister: loader,
		Redis:              redisClient,
	}, nil
}
