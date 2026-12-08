package bootstrap

import (
	"context"
	"log/slog"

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

func (s *DatabaseStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.2 - 从 main() 提取数据库初始化逻辑
	// 1. PostgreSQL: openDBWithBootRetry
	// 2. Redis: setupRedisSessionDeps

	cfg := s.configResult.Config
	if cfg == nil {
		slog.Warn("database stage: config not loaded, skipping initialization")
		return nil
	}

	// PostgreSQL initialization (placeholder)
	bootDatabaseURL := cfg.DatabaseURL
	if bootDatabaseURL != "" {
		// TODO: Call openDBWithBootRetry logic
		slog.Info("database stage: PostgreSQL initialization placeholder", "url", maskDBURL(bootDatabaseURL))
	}

	// Redis initialization (placeholder)
	if cfg.RedisAddr != "" {
		// TODO: Call setupRedisSessionDeps logic
		slog.Info("database stage: Redis initialization placeholder", "addr", cfg.RedisAddr)
	}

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
