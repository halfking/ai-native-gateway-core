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

func (s *DatabaseStage) Initialize(ctx context.Context) error {
	// #2 Fix: Explicit dependency validation
	if s.configResult == nil {
		return errors.New("database stage: configResult is nil, ConfigStage must run first")
	}

	cfg := s.configResult.Config
	if cfg == nil {
		return errors.New("database stage: config not loaded, ConfigStage.Initialize() must succeed first")
	}

	// #6 Fix: Add timeout control for database operations
	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
