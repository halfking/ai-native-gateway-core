package infraproxy

// token_minter.go — 为基础设施查询签发memora JWT token
//
// 功能：
//   - 验证gateway API Key
//   - 映射scope (API Key → infrastructure.read)
//   - 签发跨仓库JWT (issuer=llm-gateway, audience=memora-api)
//
// 认证链：
//   API Key (sk-xxx) → JWT (HS256, infrastructure.read) → memora MCP

import (
	"fmt"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/pkg/identity"
)

// TokenMinter 签发memora访问token
type TokenMinter struct {
	issuer   string
	audience string
}

// NewTokenMinter 创建token签发器
func NewTokenMinter() *TokenMinter {
	return &TokenMinter{
		issuer:   "llm-gateway",
		audience: "memora-api",
	}
}

// MintMemoraToken 为API Key签发memora访问token
//
// 参数：
//   - apiKey: gateway API key (用于审计日志，不直接用于签发)
//   - scopes: 授予的scope列表，如 []string{"infrastructure.read"}
//
// 返回：
//   - JWT token字符串 (Bearer {token})
//   - error
func (m *TokenMinter) MintMemoraToken(apiKey string, scopes []string) (string, error) {
	if len(scopes) == 0 {
		return "", fmt.Errorf("scopes required")
	}

	// 使用gateway的跨仓库JWT签发机制
	// 参考: pkg/identity/minting.go MintCrossIssuerToken
	spec := identity.MintSpec{
		Subject:  "service:llm-gateway-infra-proxy",
		UserID:   "gateway-proxy",
		TenantID: "system", // 基础设施信息存储在system租户
		Scope:    strings.Join(scopes, " "),
		Audience: m.audience,
		TTL:      time.Hour, // 1小时有效期
		Issuer:   m.issuer,
	}

	token, err := identity.MintCrossIssuerToken(spec)
	if err != nil {
		return "", fmt.Errorf("mint memora token: %w", err)
	}

	return token, nil
}

// DefaultScopes 返回默认授予的scope列表
//
// 当前策略：所有有效API Key授予infrastructure.read
// 未来可扩展：
//   - 管理员key → infrastructure.write
//   - 服务账号key → memory.read, knowledge.read
func DefaultScopes() []string {
	return []string{"infrastructure.read"}
}

// ScopesForAPIKey 根据API Key特征返回应授予的scopes
//
// 当前实现：所有key授予相同scope
// 未来可根据key的权限级别、租户等返回不同scope
func ScopesForAPIKey(apiKey string) []string {
	// TODO: 实现基于API Key的scope映射
	// 可选方案：
	//   1. 查询数据库中的key权限配置
	//   2. 根据key前缀判断（sk-admin-xxx, sk-service-xxx）
	//   3. 集成到existing auth middleware
	return DefaultScopes()
}
