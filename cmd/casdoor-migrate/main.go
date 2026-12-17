// Command casdoor-migrate 把网关本地目录（tenants / users）同步为 Casdoor 的
// 组织（organization）与用户，以便网关切到 Casdoor 认证后租户与用户清单
// 仍然完整可见。
//
// 用法（在 211 上对着 llm_gateway 库跑）：
//
//	casdoor-migrate \
//	  -db "$LLM_GATEWAY_DATABASE_URL" \
//	  -casdoor-endpoint https://auth.itestu.cn \
//	  -casdoor-client-id llm-gateway-bff \
//	  -casdoor-client-secret "$CASDOOR_CLIENT_SECRET" \
//	  [-dry-run] [-only-tenants] [-only-users] [-org-prefix ""]
//
// 设计要点：
//
//   - 组织名 = 本地 tenants.code（原样，不加前缀）⇒ 切到 Casdoor 后
//     Organization.Name → tenant_id 的映射与本地一致，网关现有的
//     request_logs.tenant_id / api_keys.tenant_id 关联不会断。
//   - 用户名 = 本地 users.username；所属组织 = 本地 users.tenant_id。
//     同一 username出现在多个租户时，Casdoor 侧以 owner/name 唯一，
//     后写的组织会因重名被拒（报错可见，不静默覆盖）。
//   - 密码不迁移：本地 bcrypt hash 无法反推明文，且 Casdoor 的
//     add-user 会对明文重新哈希。迁移后的用户在 Casdoor 侧需要走
//     「忘记密码 / 邮箱验证码」或管理员重置。这不影响网关自身
//     的数据查询（统计走本地库），只影响登录凭据的来源。
//   - 只创建、不删除。已存在的组织/用户跳过（幂等）。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// ── Casdoor 写侧 API 形状 ────────────────────────────────────────────

// casdoorOrg 是 add-organization 的请求体（只填我们需要的字段）。
type casdoorOrg struct {
	Owner           string   `json:"owner"`
	Name            string   `json:"name"`
	DisplayName     string   `json:"displayName"`
	CreatedTime     string   `json:"createdTime"`
	PasswordType    string   `json:"passwordType"`
	BalanceCurrency string   `json:"balanceCurrency"`
	Tags            []string `json:"tags,omitempty"`
	CountryCodes    []string `json:"countryCodes,omitempty"`
	Languages       []string `json:"languages,omitempty"`
	IsTop           bool     `json:"isTop,omitempty"`
}

// casdoorUser 是 add-user 的请求体。
type casdoorUser struct {
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	CreatedTime string `json:"createdTime"`
	Email       string `json:"email,omitempty"`
	Password    string `json:"password,omitempty"`
	IsAdmin     bool   `json:"isAdmin"`
	IsForbidden bool   `json:"isForbidden,omitempty"`
}

// casdoorEnvelope 是 Casdoor 的业务信封。
type casdoorEnvelope struct {
	Status string          `json:"status"`
	Msg    string          `json:"msg"`
	Data   json.RawMessage `json:"data"`
}

// casdoorClient 是 Casdoor 写侧 HTTP 客户端。
type casdoorClient struct {
	endpoint     string
	clientID     string
	clientSecret string
	http         *http.Client
}

func newCasdoorClient(endpoint, clientID, clientSecret string) *casdoorClient {
	return &casdoorClient{
		endpoint:     strings.TrimRight(endpoint, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		http:         &http.Client{Timeout: 20 * time.Second},
	}
}

// post 发一个 Casdoor 写 API，返回业务信封。
func (c *casdoorClient) post(ctx context.Context, path string, body any) (*casdoorEnvelope, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	url := c.endpoint + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(payload)))
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// Casdoor 写 API 认 client 凭据（BasicAuth）。
	req.SetBasicAuth(c.clientID, c.clientSecret)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do: %w", err)
	}
	defer resp.Body.Close()

	var env casdoorEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decode (HTTP %d): %w", resp.StatusCode, err)
	}
	if env.Status != "ok" {
		return &env, fmt.Errorf("casdoor %s: %s", path, env.Msg)
	}
	return &env, nil
}

// get 发一个 Casdoor 读 API，返回业务信封。
func (c *casdoorClient) get(ctx context.Context, path string) (*casdoorEnvelope, error) {
	url := c.endpoint + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.SetBasicAuth(c.clientID, c.clientSecret)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do: %w", err)
	}
	defer resp.Body.Close()

	var env casdoorEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decode (HTTP %d): %w", resp.StatusCode, err)
	}
	if env.Status != "ok" {
		return &env, fmt.Errorf("casdoor %s: %s", path, env.Msg)
	}
	return &env, nil
}

// casdoorQuery 拼 Casdoor 读 API 的查询串（只保留 owner）。
// 凭据一律走 get() 里的 Authorization: Basic 头，不拼进 URL —— 避免 clientSecret
// 进入访问日志（与 pkg/authplugin/casdoor 的 DirectoryHTTPSource.doGet 同口径，L436 登记同款缺陷）。
func (c *casdoorClient) casdoorQuery(path, owner string) string {
	q := url.Values{}
	q.Set("owner", owner)
	return path + "?" + q.Encode()
}

// existingOrganizations 取 Casdoor 侧已存在的组织名集合（幂等判定用）。
func (c *casdoorClient) existingOrganizations(ctx context.Context) (map[string]bool, error) {
	env, err := c.get(ctx, c.casdoorQuery("/api/get-organizations", "admin"))
	if err != nil {
		return nil, err
	}
	var orgs []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(env.Data, &orgs); err != nil {
		return nil, fmt.Errorf("decode orgs: %w", err)
	}
	set := make(map[string]bool, len(orgs))
	for _, o := range orgs {
		set[o.Name] = true
	}
	return set, nil
}

// existingUsers 取指定组织下已存在的用户名集合。
func (c *casdoorClient) existingUsers(ctx context.Context, org string) (map[string]bool, error) {
	env, err := c.get(ctx, c.casdoorQuery("/api/get-users", org))
	if err != nil {
		return nil, err
	}
	var users []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(env.Data, &users); err != nil {
		return nil, fmt.Errorf("decode users: %w", err)
	}
	set := make(map[string]bool, len(users))
	for _, u := range users {
		set[u.Name] = true
	}
	return set, nil
}

// ── 本地目录 ────────────────────────────────────────────────────────

type localTenant struct {
	Code  string
	Name  string
	Users int
	Keys  int
}

type localUser struct {
	Username    string
	DisplayName string
	Email       string
	TenantID    string
	Role        string
	Enabled     bool
}

func main() {
	var (
		dbURL           = flag.String("db", os.Getenv("LLM_GATEWAY_DATABASE_URL"), "PostgreSQL DSN of llm_gateway")
		casdoorEndpoint = flag.String("casdoor-endpoint", os.Getenv("CASDOOR_ENDPOINT"), "Casdoor base URL")
		casdoorClientID = flag.String("casdoor-client-id", os.Getenv("CASDOOR_CLIENT_ID"), "Casdoor client id")
		casdoorSecret   = flag.String("casdoor-client-secret", os.Getenv("CASDOOR_CLIENT_SECRET"), "Casdoor client secret")
		dryRun          = flag.Bool("dry-run", false, "Only report what would be created; no writes")
		onlyTenants     = flag.Bool("only-tenants", false, "Only migrate tenants (organizations)")
		onlyUsers       = flag.Bool("only-users", false, "Only migrate users")
		includeEmpty    = flag.Bool("include-empty-tenants", false, "Also create organizations that have no users locally")
		minUsers        = flag.Int("min-users", 0, "Only create organizations with at least N local users (0 = all)")
	)
	flag.Parse()

	if *dbURL == "" || *casdoorEndpoint == "" || *casdoorClientID == "" || *casdoorSecret == "" {
		log.Fatal("missing required flags: -db, -casdoor-endpoint, -casdoor-client-id, -casdoor-client-secret")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	db, err := sql.Open("pgx", *dbURL)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("ping db: %v", err)
	}

	cc := newCasdoorClient(*casdoorEndpoint, *casdoorClientID, *casdoorSecret)

	// ── 读本地租户 ───────────────────────────────────────────────
	tenants, err := loadTenants(ctx, db)
	if err != nil {
		log.Fatalf("load tenants: %v", err)
	}
	log.Printf("本地租户: %d", len(tenants))

	// ── 读本地用户 ───────────────────────────────────────────────
	users, err := loadUsers(ctx, db)
	if err != nil {
		log.Fatalf("load users: %v", err)
	}
	log.Printf("本地用户: %d", len(users))

	// ── 已有组织 ─────────────────────────────────────────────────
	existingOrgs, err := cc.existingOrganizations(ctx)
	if err != nil {
		log.Fatalf("fetch existing organizations: %v", err)
	}
	log.Printf("Casdoor 已有组织: %d", len(existingOrgs))

	createdOrgs, skippedOrgs, failedOrgs := 0, 0, 0

	if !*onlyUsers {
		for _, t := range tenants {
			if t.Users == 0 && !*includeEmpty {
				skippedOrgs++
				continue
			}
			if t.Users < *minUsers {
				skippedOrgs++
				continue
			}
			if existingOrgs[t.Code] {
				skippedOrgs++
				continue
			}
			org := casdoorOrg{
				Owner:           "admin",
				Name:            t.Code,
				DisplayName:     displayNameOr(t.Name, t.Code),
				CreatedTime:     time.Now().Format("2006-01-02 15:04:05 -0700"),
				PasswordType:    "bcrypt",
				BalanceCurrency: "USD",
				CountryCodes:    []string{"CN"},
				Languages:       []string{"zh", "en"},
			}
			if *dryRun {
				log.Printf("[dry-run] 组织 %s (%s) users=%d keys=%d", t.Code, org.DisplayName, t.Users, t.Keys)
				createdOrgs++
				continue
			}
			if _, err := cc.post(ctx, "/api/add-organization", org); err != nil {
				log.Printf("✗ 组织 %s 创建失败: %v", t.Code, err)
				failedOrgs++
				continue
			}
			log.Printf("✓ 组织 %s (%s) 已创建 users=%d keys=%d", t.Code, org.DisplayName, t.Users, t.Keys)
			createdOrgs++
		}
	}

	// ── 用户 ─────────────────────────────────────────────────────
	createdUsers, skippedUsers, failedUsers := 0, 0, 0
	orgUserCache := map[string]map[string]bool{}

	if !*onlyTenants {
		// 组织 → 用户集合（只对本次涉及的组织取一次）。
		orgsNeeded := map[string]bool{}
		for _, u := range users {
			orgsNeeded[u.TenantID] = true
		}
		for org := range orgsNeeded {
			set, err := cc.existingUsers(ctx, org)
			if err != nil {
				log.Printf("⚠ 取组织 %s 的用户列表失败（该组织用户跳过）: %v", org, err)
				set = map[string]bool{}
			}
			orgUserCache[org] = set
		}

		for _, u := range users {
			set, ok := orgUserCache[u.TenantID]
			if !ok {
				skippedUsers++
				continue
			}
			if set[u.Username] {
				skippedUsers++
				continue
			}
			email := u.Email
			if email == "" {
				// Casdoor 允许空邮箱；同名同组织靠 owner/name 唯一。
				email = ""
			}
			cu := casdoorUser{
				Owner:       u.TenantID,
				Name:        u.Username,
				DisplayName: displayNameOr(u.DisplayName, u.Username),
				CreatedTime: time.Now().Format("2006-01-02 15:04:05 -0700"),
				Email:       email,
				IsAdmin:     u.Role == "super_admin" || u.Role == "admin",
			}
			if *dryRun {
				log.Printf("[dry-run] 用户 %s/%s role=%s enabled=%v", cu.Owner, cu.Name, u.Role, u.Enabled)
				createdUsers++
				continue
			}
			if _, err := cc.post(ctx, "/api/add-user", cu); err != nil {
				log.Printf("✗ 用户 %s/%s 创建失败: %v", cu.Owner, cu.Name, err)
				failedUsers++
				continue
			}
			set[cu.Name] = true
			log.Printf("✓ 用户 %s/%s (%s) 已创建", cu.Owner, cu.Name, cu.DisplayName)
			createdUsers++
		}
	}

	// ── 汇总 ─────────────────────────────────────────────────────
	log.Printf("")
	log.Printf("=== 迁移汇总 ===")
	log.Printf("组织: 创建 %d / 跳过 %d / 失败 %d", createdOrgs, skippedOrgs, failedOrgs)
	log.Printf("用户: 创建 %d / 跳过 %d / 失败 %d", createdUsers, skippedUsers, failedUsers)
	if *dryRun {
		log.Printf("(dry-run：未做任何写入)")
	}
	if failedOrgs > 0 || failedUsers > 0 {
		log.Printf("有失败项，需人工处理")
		os.Exit(1)
	}
}

// loadTenants 读本地租户及其实计数。
func loadTenants(ctx context.Context, db *sql.DB) ([]localTenant, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT t.code, t.name,
		       (SELECT count(*) FROM users u WHERE u.tenant_id = t.code),
		       (SELECT count(*) FROM api_keys k WHERE k.tenant_id = t.code)
		FROM tenants t
		ORDER BY t.code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []localTenant
	for rows.Next() {
		var t localTenant
		if err := rows.Scan(&t.Code, &t.Name, &t.Users, &t.Keys); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// loadUsers 读本地用户。
func loadUsers(ctx context.Context, db *sql.DB) ([]localUser, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT username, COALESCE(display_name,''), COALESCE(email,''), tenant_id, role, enabled
		FROM users
		ORDER BY tenant_id, username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []localUser
	for rows.Next() {
		var u localUser
		if err := rows.Scan(&u.Username, &u.DisplayName, &u.Email, &u.TenantID, &u.Role, &u.Enabled); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// displayNameOr 空名字时回落到标识符。
func displayNameOr(name, fallback string) string {
	if strings.TrimSpace(name) == "" {
		return fallback
	}
	return name
}
