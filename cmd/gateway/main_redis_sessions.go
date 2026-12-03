// Redis-backed session, credential-fingerprint, and pending-response wiring
// extracted from main() as part of the Phase4 continuation.
//
// The Redis availability gate and both success/failure paths are kept in
// their original order. The returned objects are consumed by later main()
// phases; ChatHandler and HealthHandler are passed in so their existing
// late-binding side effects remain at the same point in startup.
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/session"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	ursmstore "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/store" //nolint:depguard // Lua script preload (2026-08-27 P1)
	"github.com/kaixuan/llm-gateway-go/metrics"
	"github.com/kaixuan/llm-gateway-go/pending"
	"github.com/redis/go-redis/v9"
)

func setupRedisSessionDeps(
	redisAddr, redisPassword string,
	redisDB, pendingTTLSeconds, sessionTTLHours int,
	sessionTTL time.Duration,
	liteMode bool,
	chatHandler interface {
		SetSessionGetter(interface {
			Get(context.Context, string) (*session.Session, error)
			Touch(context.Context, string) error
			CreateV2(context.Context, int, string, string, string) (*session.Session, error)
			BindAPIKey(context.Context, string, int, string) error
		})
	},
	healthHandler *streaming.HealthHandler,
) (
	sessionMgr *session.Manager,
	fpSlotRedis *redis.Client,
	pendingStore *pending.Store,
	redisClientForCache *session.RedisClient,
	lastSystemSession *session.LastSystemSessionIndex,
	sessionPref *session.SessionPreference,
) {
	if redisAddr != "" && !liteMode {
		redisClient := session.NewRedisClient(redisAddr, redisPassword, redisDB)
		//2026-09-04 availability: bounded boot-ping retry so a Redis that
		// comes up slightly after the gateway (container ordering, short
		// failover) does not disable sessions/URSM for the process lifetime.
		pingErr := pingRedisWithBootRetry(redisClient,
			bootRetryBudgetEnv("LLM_GATEWAY_REDIS_BOOT_RETRY_SECONDS", 30*time.Second))
		if pingErr == nil {
			pendingTTL := time.Duration(pendingTTLSeconds) * time.Second
			sessionMgr = session.NewManager(redisClient, sessionTTL)
			chatHandler.SetSessionGetter(sessionMgr)
			redisClientForCache = redisClient
			// P1-15 fix (2026-08-28): Configure connection pool for fpSlotRedis
			//2026-11-28: Increased timeouts for production stability
			fpSlotRedis = redis.NewClient(&redis.Options{
				Addr:            redisAddr,
				Password:        redisPassword,
				DB:              redisDB,
				PoolSize:        100,
				MinIdleConns:    10,
				ConnMaxIdleTime: 5 * time.Minute,
				PoolTimeout:     10 * time.Second, // Increased from2s to10s
				DialTimeout:     5 * time.Second,  // Connection establishment timeout
				ReadTimeout:     3 * time.Second,  // Per-command read timeout
				WriteTimeout:    3 * time.Second,  // Per-command write timeout
			})
			pendingStore = pending.NewStore(fpSlotRedis, pendingTTL)
			lastSystemSession = session.NewLastSystemSessionIndex(redisClient)
			sessionPref = session.NewSessionPreference(redisClient)
			slog.Info("session manager enabled", "redis", redisAddr, "ttl_hours", sessionTTLHours)

			// ── Redis Lua 脚本预热 (2026-08-27 P1, Redis 审计) ──────────
			// Redis commandstats 显示 EVALSHA失败率3.4% (1184/34469)：
			// SCRIPT FLUSH / Redis 重启后脚本缓存失效，首次调用回退 EVAL
			//需传输完整脚本源码 (record_request.lua 达11,469 字节)。
			// 启动时 SCRIPT LOAD预热，让首次请求即命中 SHA 路径。
			// 非致命：失败时 go-redis Script.Run仍会在 NOSCRIPT 时自动
			//重新上传，只是预热优化未生效 (gauge=0 可观测)。
			preloadCtx, preloadCancel := context.WithTimeout(context.Background(), 10*time.Second)
			if _, err := ursmstore.PreloadScripts(preloadCtx, redisClient.Client()); err != nil {
				slog.Warn("redis: ursm lua script preload failed (will EVAL-fallback lazily)", "error", err)
				metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedFailed)
			} else {
				metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedOK)
			}
			preloadCancel()
			for name, size := range ursmstore.ScriptSizes() {
				metrics.RedisLuaScriptSizeBytes.WithLabelValues(name).Set(float64(size))
			}

			// Update health handler with Redis connection (2026-07-08)
			healthHandler.SetRedis(redisClient)
		} else {
			// Redis 配了 addr但 ping失败：和未配置区分开，preload=0
			// (Redis 可达但预加载失败) 而非 -1 (未配置 sentinel)。
			metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedFailed)
			slog.Warn("session manager: redis ping failed", "error", pingErr)
		}
	} else {
		// Redis 完全未配置：使用 -1作为 sentinel让 Prometheus query
		// 能区分"未启用"和"启用但预加载失败" (后者 =0)。
		// 脚本体积仍设上 — ScriptSizes() 是静态的，运维可据此评估
		// 启用 Redis 后的潜在带宽成本。
		metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedDisabled)
		for name, size := range ursmstore.ScriptSizes() {
			metrics.RedisLuaScriptSizeBytes.WithLabelValues(name).Set(float64(size))
		}
		slog.Warn("session manager disabled (no LLM_GATEWAY_REDIS_ADDR)")
	}
	return
}
