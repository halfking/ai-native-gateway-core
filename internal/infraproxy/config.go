package infraproxy

// config.go — 基础设施代理配置
//
// 环境变量：
//   - INFRASTRUCTURE_PROXY_ENABLED: 功能开关 (default: false)
//   - MEMORA_URL: memora服务地址 (required)
//   - IDENTITY_SHARED_SECRET: JWT签发密钥 (required, 与memora共享)

import (
	"fmt"
	"os"
	"strings"

	"github.com/redis/go-redis/v9"
)

// Config 基础设施代理配置
type Config struct {
	Enabled   bool
	MemoraURL string
}

// LoadConfig 从环境变量加载配置
func LoadConfig() (*Config, error) {
	enabled := strings.ToLower(os.Getenv("INFRASTRUCTURE_PROXY_ENABLED")) == "true"
	if !enabled {
		return &Config{Enabled: false}, nil
	}

	memoraURL := strings.TrimSpace(os.Getenv("MEMORA_URL"))
	if memoraURL == "" {
		return nil, fmt.Errorf("MEMORA_URL required when INFRASTRUCTURE_PROXY_ENABLED=true")
	}

	// 验证IDENTITY_SHARED_SECRET存在
	if secret := os.Getenv("IDENTITY_SHARED_SECRET"); secret == "" {
		return nil, fmt.Errorf("IDENTITY_SHARED_SECRET required for JWT signing")
	}

	return &Config{
		Enabled:   true,
		MemoraURL: memoraURL,
	}, nil
}

// Setup 初始化基础设施代理handler
//
// 参数：
//   - config: 配置实例
//   - redisClient: Redis客户端 (用于token缓存)
//
// 返回：
//   - *Handler: HTTP handler实例
//   - error
func Setup(config *Config, redisClient *redis.Client) (*Handler, error) {
	if !config.Enabled {
		return nil, nil
	}

	// 1. 创建token签发器
	minter := NewTokenMinter()

	// 2. 创建token缓存
	cache := NewTokenCache(redisClient, minter)

	// 3. 创建handler
	handler, err := NewHandler(config.MemoraURL, cache)
	if err != nil {
		return nil, fmt.Errorf("create handler: %w", err)
	}

	return handler, nil
}
