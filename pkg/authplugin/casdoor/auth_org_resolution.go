package casdoor

// auth_org_resolution.go —— 多组织密码登录：按用户所属组织解析 OAuth 应用
// （方案 A，2026-12-18；见 docs/CASDOOR-LOGIN-ORG-RESOLUTION-2026-12-18.md）。
//
// 问题：Casdoor 的 OAuth password grant 按「应用所属组织」查找用户
// （本地隔离栈实测：应用属 built-in 时，其它组织用户纯用户名与
// 「组织/用户名」都返回 invalid_grant: the user does not exist）。
// 网关配置的应用（如 211 的 llm-gateway-bff）属 built-in；体系一里
// 「Casdoor 组织 = 租户」，所以只用一个应用时，各租户组织用户切
// auth_provider=casdoor 后全部无法用密码登录。
//
// 方案 A：先按现有路径用配置应用做 password grant（配置组织用户零变化）；
// 失败且属凭据类错误时，按本地目录镜像（auth_id_mapping, provider='casdoor'）
// 找该用户名所属且 ≠ 配置组织的候选组织，用**该组织的 OAuth 应用**重试：
//  1. 管理客户端（配置应用；需属 built-in 才有全局管理员权限）取
//     <org>-app（管理台建租户时自动创建的默认应用）；
//  2. 默认应用不存在或不可用时，列出该组织应用
//     （get-organization-applications）挑一个可用的（确定性取名字最小者）；
//  3. 取应用签名证书公钥（应用 Cert 为空 ⇒ Casdoor 用内置 cert-built-in 签发，
//     本地实测）供 ParseJwtToken 验签；证书 owner 恒为 admin，必须传
//     "admin/<name>" 全限定 id（裸名会被 SDK 按配置组织限定 ⇒ 查空）；
//  4. 按组织短期缓存解析结果（正缓存 5min；负缓存 30s），遇到 invalid_client
//     时清缓存重取一次（覆盖 secret 轮换）。
//
// 不在登录热路径写 Casdoor（不懒建应用）。没有可用应用 ⇒ WARN + 凭据错；
// 管理 API 网络/5xx/权限故障 ⇒ 服务故障（WARN，不归凭据错）。
// 边界：① 用户需已有 auth_id_mapping 镜像行（目录同步每 60s 一轮；从未
// 镜像过的新用户在新一轮同步前会登录失败）；② 旧组织若没有启用 password
// grant 的应用仍需一次性补齐（迁移工具，另行授权）。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"golang.org/x/oauth2"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

const (
	// orgOAuthCacheTTL 组织 OAuth 应用解析结果的正缓存时长。
	orgOAuthCacheTTL = 5 * time.Minute
	// orgOAuthNegativeTTL 负缓存时长（组织无可用应用），避免每次失败登录都打管理 API。
	orgOAuthNegativeTTL = 30 * time.Second
	// orgResolutionMaxOrgs 每次登录最多尝试的候选组织数（正常 1 个；防脏数据放大）。
	orgResolutionMaxOrgs = 5
	// casdoorBuiltInCertName 应用未指定 Cert 时 Casdoor 用内置证书签发 token。
	// ★ 证书 owner 恒为 admin ⇒ get-cert 必须传全限定 id。
	casdoorBuiltInCertName = "admin/cert-built-in"
)

var errNoUsableOrgOAuthApp = errors.New("casdoor: no usable OAuth application for organization")

type orgOAuthCacheEntry struct {
	client    *casdoorsdk.Client
	expiresAt time.Time
}

// orgOAuthResolver 按 Casdoor 组织缓存 OAuth 应用客户端（只读缓存，不写 Casdoor）。
type orgOAuthResolver struct {
	mu     sync.Mutex
	cache  map[string]orgOAuthCacheEntry
	now    func() time.Time
	ttl    time.Duration
	negTTL time.Duration
}

func newOrgOAuthResolver() *orgOAuthResolver {
	return &orgOAuthResolver{
		cache:  make(map[string]orgOAuthCacheEntry),
		now:    time.Now,
		ttl:    orgOAuthCacheTTL,
		negTTL: orgOAuthNegativeTTL,
	}
}

// get 返回 (client, hit)。hit=true 且 client=nil 表示负缓存命中（该组织无可用应用）。
func (r *orgOAuthResolver) get(org string) (*casdoorsdk.Client, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.cache[org]
	if !ok || !r.now().Before(entry.expiresAt) {
		return nil, false
	}
	return entry.client, true
}

// put 写入缓存；client=nil 记负缓存（短 TTL）。
func (r *orgOAuthResolver) put(org string, client *casdoorsdk.Client) {
	ttl := r.ttl
	if client == nil {
		ttl = r.negTTL
	}
	r.mu.Lock()
	r.cache[org] = orgOAuthCacheEntry{client: client, expiresAt: r.now().Add(ttl)}
	r.mu.Unlock()
}

func (r *orgOAuthResolver) invalidate(org string) {
	r.mu.Lock()
	delete(r.cache, org)
	r.mu.Unlock()
}

// casdoorUserRef 返回 get-user 需要的 "owner/name" 限定 id。
// owner 为空或 name 已含 "/" 时回落裸 name（由 SDK 按 client 的配置组织补齐）。
func casdoorUserRef(claims *casdoorsdk.Claims) string {
	if claims == nil {
		return ""
	}
	if claims.Owner != "" && !strings.Contains(claims.Name, "/") {
		return claims.Owner + "/" + claims.Name
	}
	return claims.Name
}

// casdoorOAuthErrorCode 取 oauth2.RetrieveError 的 RFC 6749 error code（其它错误返回 ""）。
func casdoorOAuthErrorCode(err error) string {
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		return retrieveErr.ErrorCode
	}
	return ""
}

// authenticateWithOrgFallback 执行 password grant，并在凭据错时按用户所属组织
// 解析 OAuth 应用重试（方案 A）。
//
// 返回签发该 token 的 client（验签与 get-user 都用它：不同组织的应用可能
// 用不同证书签发，且 get-user 需带 owner 限定）。
//
// 错误语义（沿用既有口径）：
//   - 凭据类错误且用户不在可解析的其它组织 / 其它组织无可用应用 ⇒ ErrInvalidCredentials；
//   - 非凭据类错误（网络/超时/5xx/管理 API 权限故障）⇒ 包装错误 + WARN（服务故障），
//     不计入登录失败计数。
func (p *CasdoorAuthProvider) authenticateWithOrgFallback(ctx context.Context, username, password string) (*oauth2.Token, *casdoorsdk.Client, error) {
	token, err := p.client.GetOAuthTokenByPassword(username, password)
	if err == nil {
		return token, p.client, nil
	}
	if !isCasdoorCredentialError(err) {
		slog.Warn("casdoor: password grant failed for a non-credential reason "+
			"(treat as service fault, not bad password)",
			"username", username, "error", err)
		return nil, nil, fmt.Errorf("casdoor password grant failed: %w", err)
	}

	// 配置应用认不出该用户（其所属组织不是配置应用的组织）：按本地目录镜像重试。
	orgs, lookupErr := p.lookupCasdoorOrgCandidates(ctx, username)
	if lookupErr != nil {
		if errors.Is(lookupErr, errIDMapperNoDB) {
			// 未装配 DB 的单测/退化环境：保持旧语义（凭据错）
			return nil, nil, authplugin.ErrInvalidCredentials
		}
		slog.Warn("casdoor: org resolution lookup failed "+
			"(treat as service fault, not bad password)",
			"username", username, "error", lookupErr)
		return nil, nil, fmt.Errorf("casdoor org resolution lookup failed: %w", lookupErr)
	}

	for _, org := range orgs {
		token, client, ok, orgErr := p.tryOrgPasswordGrant(org, username, password)
		if orgErr != nil {
			slog.Warn("casdoor: organization OAuth password grant failed for a non-credential reason "+
				"(treat as service fault, not bad password)",
				"username", username, "organization", org, "error", orgErr)
			return nil, nil, fmt.Errorf("casdoor organization password grant failed: %w", orgErr)
		}
		if ok {
			slog.Info("casdoor: password grant succeeded via organization OAuth application",
				"username", username, "organization", org)
			return token, client, nil
		}
	}
	return nil, nil, authplugin.ErrInvalidCredentials
}

// lookupCasdoorOrgCandidates 按本地目录镜像返回用户名所属且 ≠ 配置组织的候选组织。
//
// ★ 用 DISTINCT + ORDER BY + LIMIT：候选确定性排序，最多尝试 orgResolutionMaxOrgs 个。
// ★ 只认 provider='casdoor' 的映射行（目录同步 / 登录物化 / 管理台写路径都会写）。
func (p *CasdoorAuthProvider) lookupCasdoorOrgCandidates(ctx context.Context, username string) ([]string, error) {
	db, err := p.idMapper.requireDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `
		SELECT DISTINCT tenant_id
		FROM auth_id_mapping
		WHERE provider = 'casdoor' AND username = $1 AND tenant_id <> $2 AND tenant_id <> ''
		ORDER BY tenant_id
		LIMIT $3
	`, username, p.organization, orgResolutionMaxOrgs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var orgs []string
	for rows.Next() {
		var org string
		if err := rows.Scan(&org); err != nil {
			return nil, err
		}
		orgs = append(orgs, org)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return orgs, nil
}

// tryOrgPasswordGrant 用组织 OAuth 应用做一次 password grant。
//
// 返回四元组：
//   - ok=true ⇒ 成功，返回 token 与该组织 client；
//   - ok=false 且 err=nil ⇒ 该组织的凭据不成立，或该组织无可用应用（已 WARN）⇒ 调用方按凭据错处理；
//   - err!=nil ⇒ 服务侧故障（非凭据类），调用方不得归成密码错。
func (p *CasdoorAuthProvider) tryOrgPasswordGrant(org, username, password string) (*oauth2.Token, *casdoorsdk.Client, bool, error) {
	client, cached, err := p.orgOAuthClient(org, false)
	if err != nil {
		if errors.Is(err, errNoUsableOrgOAuthApp) {
			slog.Warn("casdoor: no usable OAuth application for organization; "+
				"cannot resolve cross-organization password login",
				"username", username, "organization", org)
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}

	token, err := client.GetOAuthTokenByPassword(username, password)
	if err == nil {
		return token, client, true, nil
	}
	if isCasdoorCredentialError(err) {
		// 缓存里的组织应用客户端可能是轮换前的 secret（invalid_client）⇒ 清缓存重取一次。
		if cached && casdoorOAuthErrorCode(err) == "invalid_client" {
			p.orgAuth.invalidate(org)
			client, _, rerr := p.orgOAuthClient(org, true)
			if rerr != nil {
				if errors.Is(rerr, errNoUsableOrgOAuthApp) {
					slog.Warn("casdoor: no usable OAuth application for organization after refresh; "+
						"cannot resolve cross-organization password login",
						"username", username, "organization", org)
					return nil, nil, false, nil
				}
				return nil, nil, false, rerr
			}
			token, err = client.GetOAuthTokenByPassword(username, password)
			if err == nil {
				return token, client, true, nil
			}
		}
		if isCasdoorCredentialError(err) {
			return nil, nil, false, nil
		}
	}
	return nil, nil, false, err
}

// orgOAuthClient 返回某组织可用的 OAuth client（带缓存）；force=true 跳过缓存重取。
// 第二个返回值 cached 表示结果是否来自缓存。
func (p *CasdoorAuthProvider) orgOAuthClient(org string, force bool) (*casdoorsdk.Client, bool, error) {
	if p.orgAuth == nil {
		return nil, false, fmt.Errorf("casdoor: organization OAuth resolver is not initialized")
	}
	if !force {
		if client, hit := p.orgAuth.get(org); hit {
			if client == nil {
				return nil, true, errNoUsableOrgOAuthApp
			}
			return client, true, nil
		}
	}
	client, err := p.buildOrgOAuthClient(org)
	if err != nil {
		if errors.Is(err, errNoUsableOrgOAuthApp) {
			p.orgAuth.put(org, nil)
			return nil, false, err
		}
		// 服务侧故障不写负缓存（下一拍重试）
		return nil, false, err
	}
	p.orgAuth.put(org, client)
	return client, false, nil
}

// buildOrgOAuthClient 解析组织 OAuth 应用 + 签名证书公钥并构造 SDK client。
func (p *CasdoorAuthProvider) buildOrgOAuthClient(org string) (*casdoorsdk.Client, error) {
	app, err := p.findUsableOrgOAuthApp(org)
	if err != nil {
		return nil, err
	}
	certPEM, err := p.orgAppCertificate(org, app)
	if err != nil {
		return nil, err
	}
	return casdoorsdk.NewClientWithConf(&casdoorsdk.AuthConfig{
		Endpoint:         p.config.Endpoint,
		ClientId:         app.ClientId,
		ClientSecret:     app.ClientSecret,
		Certificate:      certPEM,
		OrganizationName: org,
		ApplicationName:  app.Name,
	}), nil
}

// findUsableOrgOAuthApp 优先取组织默认应用 <org>-app，不可用时列出该组织应用挑选。
func (p *CasdoorAuthProvider) findUsableOrgOAuthApp(org string) (*casdoorsdk.Application, error) {
	defaultName := defaultApplicationName(org)
	app, err := p.client.GetApplication(defaultName)
	if err != nil {
		return nil, fmt.Errorf("casdoor: get application %s: %w", defaultName, err)
	}
	if orgAppUsableForPasswordGrant(org, app) {
		return app, nil
	}

	// 回落：列出该组织应用（临时 client 只换 OrganizationName，仍用配置应用凭据）
	listClient := casdoorsdk.NewClientWithConf(&casdoorsdk.AuthConfig{
		Endpoint:         p.config.Endpoint,
		ClientId:         p.config.ClientID,
		ClientSecret:     p.config.ClientSecret,
		Certificate:      p.config.Certificate,
		OrganizationName: org,
		ApplicationName:  p.application,
	})
	apps, err := listClient.GetOrganizationApplications()
	if err != nil {
		return nil, fmt.Errorf("casdoor: list applications for organization %s: %w", org, err)
	}
	var best *casdoorsdk.Application
	for _, a := range apps {
		if !orgAppUsableForPasswordGrant(org, a) {
			continue
		}
		if best == nil || a.Name < best.Name {
			best = a
		}
	}
	if best == nil {
		return nil, fmt.Errorf("%w: %s", errNoUsableOrgOAuthApp, org)
	}
	return best, nil
}

// orgAppUsableForPasswordGrant 判断应用能否用于该组织用户的 password grant。
//
// ★ 必须拒绝被打码的响应（clientSecret="***"）：非全局管理员视角下 Casdoor
// 会对其它组织的应用打码并清空 enablePassword/grantTypes（本地实测）。
func orgAppUsableForPasswordGrant(org string, app *casdoorsdk.Application) bool {
	if app == nil || app.Organization != org {
		return false
	}
	if app.ClientId == "" || app.ClientSecret == "" {
		return false
	}
	if app.ClientId == "***" || app.ClientSecret == "***" {
		return false
	}
	if !app.EnablePassword || app.DisableSignin {
		return false
	}
	return containsGrantType(app.GrantTypes, "password")
}

func containsGrantType(grantTypes []string, want string) bool {
	for _, gt := range grantTypes {
		if strings.EqualFold(strings.TrimSpace(gt), want) {
			return true
		}
	}
	return false
}

// orgAppCertificate 解析组织应用签发 token 用的证书公钥 PEM。
//
// ★ Casdoor 证书 owner 恒为 admin；app.Cert 为空时服务端用 cert-built-in 签发
// （本地隔离栈实测：新建组织默认应用（未指定 Cert）的 token 只能用
// admin/cert-built-in 验签，配置应用自己的证书会报 crypto/rsa: verification error）。
func (p *CasdoorAuthProvider) orgAppCertificate(org string, app *casdoorsdk.Application) (string, error) {
	name := strings.TrimSpace(app.Cert)
	switch {
	case name == "":
		name = casdoorBuiltInCertName
	case !strings.Contains(name, "/"):
		name = "admin/" + name
	}
	cert, err := p.client.GetCert(name)
	if err != nil {
		return "", fmt.Errorf("casdoor: get certificate %s for organization %s: %w", name, org, err)
	}
	if cert == nil || strings.TrimSpace(cert.Certificate) == "" {
		// 查不到证书：若配置了配置应用证书则回落（同钥时仍可验签，不同则验签失败）
		if strings.TrimSpace(p.config.Certificate) != "" {
			slog.Warn("casdoor: organization application certificate not found; "+
				"falling back to configured certificate",
				"organization", org, "cert", name)
			return p.config.Certificate, nil
		}
		return "", fmt.Errorf("casdoor: certificate %s for organization %s is empty", name, org)
	}
	return cert.Certificate, nil
}
