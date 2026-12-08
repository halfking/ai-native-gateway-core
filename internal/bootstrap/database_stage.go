package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/redis/go-redis/v9"
)

// DatabaseResult holds all database connections and clients.
type DatabaseResult struct {
	DBConn              *db.DB        // PostgreSQL connection pool
	FpSlotRedis         *redis.Client // Fingerprint slot Redis client
	RedisClientForCache interface{}   // Redis client wrapper for session cache
}

type DatabaseStage struct {
	configResult *ConfigResult
	result       *DatabaseResult
}

func NewDatabaseStage(configResult *ConfigResult) *DatabaseStage {
	return &DatabaseStage{
		configResult: configResult,
		result:       &DatabaseResult{},
	}
}

func (s *DatabaseStage) Name() string { return "Database" }

// databaseInitTimeout 是 DB 初始化阶段的上限（★ 启动期最慢的一步 ★）。
const databaseInitTimeout = 30 * time.Second

func (s *DatabaseStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.2 - 从 main() 提取数据库初始化逻辑
	// 1. PostgreSQL: openDBWithBootRetry
	// 2. Redis: setupRedisSessionDeps

	// ★ 2026-12-09 12h 审计轮订正（F5）★★
	//
	// ★ ★ 上游（huangzhouzixuan/weakfish 的 e7c7ea5dc5）在此处引入的是
	// ★ ★ 一个**回归** ★★：★ 它把「config 为 nil ⇒ 跳过」改成
	// ★ 「config 为 nil ⇒ 返回 error」★★
	// ★ 而【★ ConfigStage.Initialize 是占位符、★ 从不给 Config 赋值 ★】
	// ★ ⇒ ★ cfg **恒为 nil** ★ ⇒ ★ 该分支【★ 恒真 ★】⇒ ★
	// ★ Stage 2 必然失败 ⇒ ★ Orchestrator 回滚并返回错误 ⇒ ★
	// ★ **开启 LLM_GATEWAY_USE_BOOTSTRAP 时启动必然失败** ★★。
	//
	// ★ 判定依据：★ 其余 4 个 Stage（Routing／Server／Workers／Database）
	// ★ 对「config 为 nil」的口径**一致**＝「Warn ＋ 跳过」★★
	// ★ ⇒ ★ DatabaseStage 单方面改成硬失败 ⇒ ★ **与兄弟 Stage 不自洽** ★
	// ★ ⇒ ★ 订正回「Warn ＋ 跳过」★。
	//
	// ★ 而「configResult 本身为 nil」是**另一回事** ★（★ 那是真正的
	// ★ 编程错误：★ NewDatabaseStage(configStage.Result()) 传的必然非 nil ★）
	// ★ ⇒ ★ 保留该防御性检查 ★（★ 它不与「cfg 为 nil」同义 ★）。
	if s.configResult == nil {
		return errors.New("database stage: configResult is nil, ConfigStage must run first")
	}

	cfg := s.configResult.Config
	if cfg == nil {
		// ★ 与兄弟 Stage 口径一致：★ 占位符形态 ⇒ Warn ＋ 跳过 ★。
		// ★ ★ 不返回 error ★★：★ ConfigStage 目前是占位符、★ cfg 恒为 nil ★
		// ★ ⇒ ★ 返回 error 等于「Stage 2 恒失败」★ ⇒ ★ 开启灰度 flag
		// ★ 时启动必然失败 ★★。
		slog.Warn("database stage: config not loaded, skipping initialization")
		return nil
	}

	// #6 Fix: Add timeout control for database operations
	// ★ 超时上限常量 ★：★ DB 初始化是启动期最慢的一步 ★ ⇒ ★ 兜一个上限 ★
	// ★ （★ 待 TODO 里的 openDBWithBootRetry 真正接上 initCtx 后生效 ★）。
	initCtx, cancel := context.WithTimeout(ctx, databaseInitTimeout)
	defer cancel()

	// PostgreSQL initialization (placeholder)
	bootDatabaseURL := cfg.DatabaseURL
	if bootDatabaseURL != "" {
		// TODO: Call openDBWithBootRetry logic with initCtx
		slog.Info("database stage: PostgreSQL initialization placeholder", "url", maskDBURL(bootDatabaseURL))
	}

	// Redis initialization (placeholder)
	if cfg.RedisAddr != "" {
		// TODO: Call setupRedisSessionDeps logic with initCtx
		slog.Info("database stage: Redis initialization placeholder", "addr", cfg.RedisAddr)
	}

	_ = initCtx // Will be used when actual DB init logic is migrated

	return nil
}

func (s *DatabaseStage) Cleanup(ctx context.Context) error {
	if s.result.DBConn != nil {
		s.result.DBConn.Close()
	}
	if s.result.FpSlotRedis != nil {
		_ = s.result.FpSlotRedis.Close()
	}
	return nil
}

// Result returns the database connections.
func (s *DatabaseStage) Result() *DatabaseResult {
	return s.result
}

// maskDBURL masks sensitive parts of database URL for logging.
func maskDBURL(url string) string {
	if len(url) > 20 {
		return url[:10] + "..." + url[len(url)-5:]
	}
	return "***"
}
