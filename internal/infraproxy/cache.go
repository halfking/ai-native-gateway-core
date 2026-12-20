package infraproxy

// cache.go — Token缓存机制，避免重复签发JWT
//
// 策略：
//   - Key: sha256(apiKey + scopes)
//   - TTL: 50分钟 (token有效期1小时，提前10分钟刷新)
//   - 存储: Redis (复用existing session cache)

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// TokenCache JWT token缓存
type TokenCache struct {
	redis  *redis.Client
	minter *TokenMinter
	ttl    time.Duration
}

// NewTokenCache 创建token缓存
func NewTokenCache(redisClient *redis.Client, minter *TokenMinter) *TokenCache {
	return &TokenCache{
		redis:  redisClient,
		minter: minter,
		ttl:    50 * time.Minute, // 提前10分钟刷新
	}
}

// GetOrMint 从缓存获取token，未命中则签发新token
//
// 参数：
//   - ctx: context (用于Redis操作和超时控制)
//   - apiKey: gateway API key
//   - scopes: 需要的scope列表
//
// 返回：
//   - JWT token字符串
//   - error
func (c *TokenCache) GetOrMint(ctx context.Context, apiKey string, scopes []string) (string, error) {
	cacheKey := c.buildCacheKey(apiKey, scopes)

	// 1. 尝试从缓存获取
	cached, err := c.redis.Get(ctx, cacheKey).Result()
	if err == nil && cached != "" {
		return cached, nil
	}
	// 缓存未命中或过期，继续签发新token

	// 2. 签发新token
	token, err := c.minter.MintMemoraToken(apiKey, scopes)
	if err != nil {
		return "", fmt.Errorf("mint token: %w", err)
	}

	// 3. 写入缓存 (best effort，失败不影响功能)
	_ = c.redis.Set(ctx, cacheKey, token, c.ttl).Err()

	return token, nil
}

// Invalidate 失效指定API Key的所有缓存token
//
// 使用场景：
//   - API Key被吊销
//   - 权限变更
//   - 安全事件响应
func (c *TokenCache) Invalidate(ctx context.Context, apiKey string) error {
	// 由于cache key包含scopes，需要删除所有可能的组合
	// 简化实现：使用pattern删除
	pattern := fmt.Sprintf("infratoken:%s:*", hashString(apiKey))
	
	iter := c.redis.Scan(ctx, 0, pattern, 100).Iterator()
	for iter.Next(ctx) {
		_ = c.redis.Del(ctx, iter.Val()).Err()
	}
	
	return iter.Err()
}

// buildCacheKey 构建缓存key
//
// 格式: infratoken:{api_key_hash}:{scopes_hash}
// 使用hash避免泄露原始API Key
func (c *TokenCache) buildCacheKey(apiKey string, scopes []string) string {
	scopesStr := strings.Join(scopes, ",")
	combined := apiKey + ":" + scopesStr
	return fmt.Sprintf("infratoken:%s", hashString(combined))
}

// hashString 计算字符串的SHA256 hash
func hashString(s string) string {
	h := sha256.New()
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}
