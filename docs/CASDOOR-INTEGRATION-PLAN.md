# LLM Gateway Casdoor Integration Implementation Plan

**日期**: 2026-12-16  
**目标**: 将 Memora 的 Casdoor 集成经验应用到 llm-gateway-go，在 211 服务器部署并确保用户操作与数据查询不受影响  
**参考实现**: memora (commit b338c958, Phase 0-4 完成)

> **状态订正（2026-12-17 Casdoor 统一决策轮）**：方向定为**体系一（Casdoor 是认证与权限的
> 权威源）＋ 本地目录镜像同步**；两套 Casdoor 实现合并到 `pkg/authplugin/casdoor` provider 族，
> 本文 §3.1 的 `pkg/casdoor` 薄客户端与 §3.2 的请求期直连双路由（`admin/casdoor_integration.go`）
> 已退役删除，管理台改读本地镜像表。最新设计见 `docs/CASDOOR-UNIFICATION-DECISION-2026-12-17.md`；
> 下文保留为历史计划原文。

---

## 1. 现状分析

### 1.1 llm-gateway-go-orca 已有基础

✅ **配置框架已就绪** (settings/auth_specs.go)
- `auth.mode`: "native" | "casdoor" 认证模式切换
- `auth.casdoor.endpoint`: Casdoor 服务端点
- `auth.casdoor.client_id`: 客户端 ID
- `auth.casdoor.client_secret`: 客户端密钥（加密存储）
- `auth.casdoor.organization`: 组织名称
- `auth.casdoor.application`: 应用名称
- 测试状态字段：test_status/test_message/test_time

✅ **探针端点已实现** (admin/plugin_config_casdoor_probe.go)
- POST /api/admin/plugin-config/casdoor/test-connection
- 三态结果：ok / auth_failed / unreachable
- 10秒超时，支持参数合并（请求覆盖注册表）

✅ **数据库 Schema 清晰** (sql/init-complete-minimal.sql)
```sql
-- 用户表
CREATE TABLE users (
    id SERIAL PRIMARY KEY,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'user',
    tenant_id TEXT NOT NULL DEFAULT 'default',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 租户表
CREATE TABLE tenants (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

### 1.2 CSV 配置信息

**应用**: llm-gateway-bff  
**配置来源**: `/Users/xutaohuang/workspace/ai-native-tools/ai-platform/casdoor/casdoor_apps_config.csv` (第 8 行)

| 字段 | 值 |
|------|-----|
| Client ID | llm-gateway-bff |
| Client Secret | <从密钥库读取，勿入库：CASDOOR_CLIENT_SECRET> |
| Organization | built-in |
| 回调 URL (本地) | http://localhost:3003/api/auth/callback |
| 回调 URL (生产) | https://llm.itestu.cn/api/auth/callback |
| 令牌格式 | JWT (标准 JWT，非 JWT-Custom) |
| Access Token | 72h |
| Refresh Token | 168h |

### 1.3 缺失部分

❌ **Casdoor 客户端实现** - 需要创建类似 Memora 的 `internal/casdoor/client.go` (144 lines)  
❌ **数据映射器** - 需要创建类似 Memora 的 `internal/casdoor/mapper.go` (56 lines)  
❌ **双路由逻辑** - admin 端点需要支持 Casdoor/native 双模式  
❌ **迁移工具** - 现有用户/租户需要同步到 Casdoor 组织  
❌ **OAuth 回调处理** - 登录流程需要完整实现

---

## 2. Memora 成功模式总结

### 2.1 核心架构

**双路由设计**:
```
┌─────────────────────────────────────────┐
│  Admin API (ListTenants, ListUsers)    │
└──────────────┬──────────────────────────┘
               │
               ├─ if auth.mode == "casdoor"
               │  ├─→ Casdoor API (GetOrganizations, GetUsers)
               │  └─→ 本地 DB 统计 (augmentTenantStats, augmentUserStats)
               │
               └─ if auth.mode == "native"
                  └─→ 本地 DB 完整数据
```

**关键实现文件**:
1. **internal/casdoor/client.go** (144 lines)
   - `NewClient(endpoint, clientID, clientSecret)`
   - `GetOrganizations(ctx) ([]Organization, error)`
   - `GetUsers(ctx, orgName) ([]User, error)`
   - HTTP 超时 15s，自定义实现无外部 SDK 依赖

2. **internal/casdoor/mapper.go** (56 lines)
   - `MapOrganizationToTenantFields(org) → (tenantID, displayName, description, status, createdAt)`
   - `MapUserToUserFields(user) → (userID, username, displayName, email, status, createdAt)`
   - Organization.Name → tenant_id 映射

3. **internal/admin/service.go** (双路由实现)
   - Line 49: 检查 `s.casdoorClient != nil`
   - Line 58: `listTenantsFromCasdoor(ctx, req)`
   - Line 230: `augmentTenantStats(ctx, tenant)` - 本地统计增强
   - Line 653: `listUsersFromCasdoor(ctx, req)`
   - Line 833: `augmentUserStats(ctx, user)` - 本地统计增强

### 2.2 数据流

**认证数据**: Casdoor → Organizations/Users  
**统计数据**: 本地 PostgreSQL → tenant_stats_cache, tenant_quotas  
**合并策略**: Casdoor 数据 + 本地统计 = 完整响应

**向后兼容**: 本地数据库保留所有原始数据，统计查询不受影响

---

## 3. 实现方案设计

### 3.1 Phase 0: Casdoor Client 实现

**目标**: 创建 `pkg/casdoor` 包，实现 HTTP 客户端

**文件**: `pkg/casdoor/client.go`

```go
package casdoor

import (
    "context"
    "encoding/json"
    "fmt"
    "net/http"
    "strings"
    "time"
)

// Client 是 Casdoor HTTP 客户端（无外部 SDK 依赖）
type Client struct {
    endpoint     string
    clientID     string
    clientSecret string
    httpClient   *http.Client
}

// Organization 是 Casdoor 组织结构
type Organization struct {
    Owner       string   `json:"owner"`
    Name        string   `json:"name"`
    DisplayName string   `json:"displayName"`
    CreatedTime string   `json:"createdTime"`
    Tags        []string `json:"tags"`
}

// User 是 Casdoor 用户结构
type User struct {
    Owner       string `json:"owner"`
    Name        string `json:"name"`
    DisplayName string `json:"displayName"`
    Email       string `json:"email"`
    Phone       string `json:"phone"`
    CreatedTime string `json:"createdTime"`
    IsAdmin     bool   `json:"isAdmin"`
}

// NewClient 创建 Casdoor 客户端
func NewClient(endpoint, clientID, clientSecret string) *Client {
    return &Client{
        endpoint:     strings.TrimRight(endpoint, "/"),
        clientID:     clientID,
        clientSecret: clientSecret,
        httpClient:   &http.Client{Timeout: 15 * time.Second},
    }
}

// GetOrganizations 获取所有组织
func (c *Client) GetOrganizations(ctx context.Context) ([]Organization, error) {
    url := fmt.Sprintf("%s/api/get-organizations?owner=admin&clientId=%s&clientSecret=%s",
        c.endpoint, c.clientID, c.clientSecret)
    
    req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
    if err != nil {
        return nil, fmt.Errorf("create request: %w", err)
    }
    
    resp, err := c.httpClient.Do(req)
    if err != nil {
        return nil, fmt.Errorf("execute request: %w", err)
    }
    defer resp.Body.Close()
    
    if resp.StatusCode != http.StatusOK {
        return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
    }
    
    var envelope struct {
        Status string         `json:"status"`
        Msg    string         `json:"msg"`
        Data   []Organization `json:"data"`
    }
    
    if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
        return nil, fmt.Errorf("decode response: %w", err)
    }
    
    if envelope.Status != "ok" {
        return nil, fmt.Errorf("casdoor error: %s", envelope.Msg)
    }
    
    return envelope.Data, nil
}

// GetUsers 获取组织的用户列表
func (c *Client) GetUsers(ctx context.Context, orgName string) ([]User, error) {
    url := fmt.Sprintf("%s/api/get-users?owner=%s&clientId=%s&clientSecret=%s",
        c.endpoint, orgName, c.clientID, c.clientSecret)
    
    req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
    if err != nil {
        return nil, fmt.Errorf("create request: %w", err)
    }
    
    resp, err := c.httpClient.Do(req)
    if err != nil {
        return nil, fmt.Errorf("execute request: %w", err)
    }
    defer resp.Body.Close()
    
    if resp.StatusCode != http.StatusOK {
        return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
    }
    
    var envelope struct {
        Status string `json:"status"`
        Msg    string `json:"msg"`
        Data   []User `json:"data"`
    }
    
    if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
        return nil, fmt.Errorf("decode response: %w", err)
    }
    
    if envelope.Status != "ok" {
        return nil, fmt.Errorf("casdoor error: %s", envelope.Msg)
    }
    
    return envelope.Data, nil
}
```

**文件**: `pkg/casdoor/mapper.go`

```go
package casdoor

import (
    "time"
)

// TenantFields 是租户字段映射结果
type TenantFields struct {
    TenantID    string
    DisplayName string
    Description string
    Status      string
    CreatedAt   time.Time
}

// UserFields 是用户字段映射结果
type UserFields struct {
    UserID      string
    Username    string
    DisplayName string
    Email       string
    Phone       string
    Role        string
    Status      string
    CreatedAt   time.Time
}

// MapOrganizationToTenantFields 将 Casdoor 组织映射为租户字段
func MapOrganizationToTenantFields(org Organization) TenantFields {
    tenantID := org.Name
    displayName := org.DisplayName
    if displayName == "" {
        displayName = org.Name
    }
    
    description := ""
    if len(org.Tags) > 0 {
        description = org.Tags[0]
    }
    
    createdAt := ParseTime(org.CreatedTime)
    
    return TenantFields{
        TenantID:    tenantID,
        DisplayName: displayName,
        Description: description,
        Status:      "active",
        CreatedAt:   createdAt,
    }
}

// MapUserToUserFields 将 Casdoor 用户映射为网关用户字段
func MapUserToUserFields(user User, tenantID string) UserFields {
    userID := fmt.Sprintf("%s/%s", user.Owner, user.Name)
    username := user.Name
    displayName := user.DisplayName
    if displayName == "" {
        displayName = user.Name
    }
    
    role := "user"
    if user.IsAdmin {
        role = "admin"
    }
    
    createdAt := ParseTime(user.CreatedTime)
    
    return UserFields{
        UserID:      userID,
        Username:    username,
        DisplayName: displayName,
        Email:       user.Email,
        Phone:       user.Phone,
        Role:        role,
        Status:      "active",
        CreatedAt:   createdAt,
    }
}

// ParseTime 解析 Casdoor 时间字符串（ISO8601）
func ParseTime(s string) time.Time {
    if s == "" {
        return time.Time{}
    }
    
    t, err := time.Parse(time.RFC3339, s)
    if err != nil {
        // 尝试其他格式
        t, _ = time.Parse("2006-01-02T15:04:05Z07:00", s)
    }
    
    return t
}
```

### 3.2 Phase 1: Admin API 双路由改造

**目标**: 修改 admin/users.go 和 admin/tenants.go（如果存在），支持 Casdoor 模式

**修改点**: admin/auth.go 或新增 admin/casdoor_auth.go

```go
// getCasdoorClient 获取 Casdoor 客户端（从配置读取）
func (h *Handler) getCasdoorClient() (*casdoor.Client, error) {
    // 从 settings/registry 读取配置
    cfg := h.settingsRegistry.Config()
    
    if cfg.AuthMode != "casdoor" {
        return nil, nil // native 模式，不返回客户端
    }
    
    if cfg.CasdoorEndpoint == "" || cfg.CasdoorClientID == "" || cfg.CasdoorClientSecret == "" {
        return nil, fmt.Errorf("casdoor not configured")
    }
    
    return casdoor.NewClient(
        cfg.CasdoorEndpoint,
        cfg.CasdoorClientID,
        cfg.CasdoorClientSecret,
    ), nil
}

// listTenantsFromCasdoor 从 Casdoor 获取租户列表
func (h *Handler) listTenantsFromCasdoor(ctx context.Context) ([]TenantResponse, error) {
    client, err := h.getCasdoorClient()
    if err != nil {
        return nil, err
    }
    
    orgs, err := client.GetOrganizations(ctx)
    if err != nil {
        return nil, fmt.Errorf("get organizations: %w", err)
    }
    
    tenants := make([]TenantResponse, 0, len(orgs))
    for _, org := range orgs {
        fields := casdoor.MapOrganizationToTenantFields(org)
        
        tenant := TenantResponse{
            ID:          fields.TenantID,
            Name:        fields.DisplayName,
            Description: fields.Description,
            Status:      fields.Status,
            CreatedAt:   fields.CreatedAt,
        }
        
        // 从本地数据库增强统计信息
        h.augmentTenantStats(ctx, &tenant)
        
        tenants = append(tenants, tenant)
    }
    
    return tenants, nil
}

// augmentTenantStats 从本地数据库增强租户统计
func (h *Handler) augmentTenantStats(ctx context.Context, tenant *TenantResponse) {
    // 从 request_logs 或统计表查询使用量
    var userCount int
    var requestCount int
    var tokenUsage int64
    
    err := h.db.QueryRow(ctx, `
        SELECT COUNT(DISTINCT user_id), COUNT(*), COALESCE(SUM(total_tokens), 0)
        FROM request_logs
        WHERE tenant_id = $1
    `, tenant.ID).Scan(&userCount, &requestCount, &tokenUsage)
    
    if err == nil {
        tenant.UserCount = userCount
        tenant.RequestCount = requestCount
        tenant.TokenUsage = tokenUsage
    }
}

// listUsersFromCasdoor 从 Casdoor 获取用户列表
func (h *Handler) listUsersFromCasdoor(ctx context.Context, tenantID string) ([]UserResponse, error) {
    client, err := h.getCasdoorClient()
    if err != nil {
        return nil, err
    }
    
    casdoorUsers, err := client.GetUsers(ctx, tenantID)
    if err != nil {
        return nil, fmt.Errorf("get users: %w", err)
    }
    
    users := make([]UserResponse, 0, len(casdoorUsers))
    for _, cu := range casdoorUsers {
        fields := casdoor.MapUserToUserFields(cu, tenantID)
        
        user := UserResponse{
            ID:          fields.UserID,
            Username:    fields.Username,
            DisplayName: fields.DisplayName,
            Email:       fields.Email,
            Phone:       fields.Phone,
            Role:        fields.Role,
            TenantID:    tenantID,
            Status:      fields.Status,
            CreatedAt:   fields.CreatedAt,
        }
        
        // 从本地数据库增强统计信息
        h.augmentUserStats(ctx, &user)
        
        users = append(users, user)
    }
    
    return users, nil
}

// augmentUserStats 从本地数据库增强用户统计
func (h *Handler) augmentUserStats(ctx context.Context, user *UserResponse) {
    // 从 request_logs 查询用户的请求统计
    var requestCount int
    var tokenUsage int64
    
    err := h.db.QueryRow(ctx, `
        SELECT COUNT(*), COALESCE(SUM(total_tokens), 0)
        FROM request_logs
        WHERE tenant_id = $1 AND user_id = $2
    `, user.TenantID, user.ID).Scan(&requestCount, &tokenUsage)
    
    if err == nil {
        user.RequestCount = requestCount
        user.TokenUsage = tokenUsage
    }
}
```

### 3.3 Phase 2: 迁移工具实现

**目标**: 创建命令行工具，将现有用户/租户同步到 Casdoor

**文件**: `cmd/casdoor-migrate/main.go`

```go
package main

import (
    "context"
    "flag"
    "fmt"
    "log"
    "os"
    
    "github.com/jackc/pgx/v5/pgxpool"
    "github.com/kaixuan/llm-gateway-go/pkg/casdoor"
)

func main() {
    var (
        dbURL            = flag.String("db", os.Getenv("DATABASE_URL"), "Database connection URL")
        casdoorEndpoint  = flag.String("endpoint", os.Getenv("CASDOOR_ENDPOINT"), "Casdoor endpoint")
        casdoorClientID  = flag.String("client-id", os.Getenv("CASDOOR_CLIENT_ID"), "Casdoor client ID")
        casdoorSecret    = flag.String("secret", os.Getenv("CASDOOR_CLIENT_SECRET"), "Casdoor client secret")
        dryRun           = flag.Bool("dry-run", false, "Dry run mode (no actual changes)")
    )
    flag.Parse()
    
    if *dbURL == "" || *casdoorEndpoint == "" || *casdoorClientID == "" || *casdoorSecret == "" {
        log.Fatal("Required parameters missing")
    }
    
    ctx := context.Background()
    
    // 连接数据库
    pool, err := pgxpool.New(ctx, *dbURL)
    if err != nil {
        log.Fatalf("Connect to database: %v", err)
    }
    defer pool.Close()
    
    // 创建 Casdoor 客户端
    client := casdoor.NewClient(*casdoorEndpoint, *casdoorClientID, *casdoorSecret)
    
    // 读取现有租户
    tenants, err := loadTenants(ctx, pool)
    if err != nil {
        log.Fatalf("Load tenants: %v", err)
    }
    
    log.Printf("Found %d tenants in database", len(tenants))
    
    // 同步到 Casdoor（实际实现需要调用 Casdoor Admin API 创建组织）
    for _, tenant := range tenants {
        log.Printf("Tenant: %s (%s)", tenant.ID, tenant.Name)
        
        if *dryRun {
            log.Printf("  [DRY RUN] Would create organization: %s", tenant.ID)
        } else {
            // TODO: 调用 Casdoor API 创建组织
            // POST /api/add-organization
            log.Printf("  [TODO] Create organization: %s", tenant.ID)
        }
        
        // 读取租户的用户
        users, err := loadUsers(ctx, pool, tenant.ID)
        if err != nil {
            log.Printf("  Error loading users: %v", err)
            continue
        }
        
        log.Printf("  Found %d users", len(users))
        
        for _, user := range users {
            if *dryRun {
                log.Printf("    [DRY RUN] Would create user: %s", user.Username)
            } else {
                // TODO: 调用 Casdoor API 创建用户
                // POST /api/add-user
                log.Printf("    [TODO] Create user: %s", user.Username)
            }
        }
    }
    
    log.Println("Migration completed")
}

type Tenant struct {
    ID   string
    Name string
}

type User struct {
    Username     string
    PasswordHash string
    Role         string
    TenantID     string
}

func loadTenants(ctx context.Context, pool *pgxpool.Pool) ([]Tenant, error) {
    rows, err := pool.Query(ctx, "SELECT id, name FROM tenants ORDER BY created_at")
    if err != nil {
        return nil, err
    }
    defer rows.Close()
    
    var tenants []Tenant
    for rows.Next() {
        var t Tenant
        if err := rows.Scan(&t.ID, &t.Name); err != nil {
            return nil, err
        }
        tenants = append(tenants, t)
    }
    
    return tenants, rows.Err()
}

func loadUsers(ctx context.Context, pool *pgxpool.Pool, tenantID string) ([]User, error) {
    rows, err := pool.Query(ctx, 
        "SELECT username, password_hash, role, tenant_id FROM users WHERE tenant_id = $1 ORDER BY created_at",
        tenantID)
    if err != nil {
        return nil, err
    }
    defer rows.Close()
    
    var users []User
    for rows.Next() {
        var u User
        if err := rows.Scan(&u.Username, &u.PasswordHash, &u.Role, &u.TenantID); err != nil {
            return nil, err
        }
        users = append(users, u)
    }
    
    return users, rows.Err()
}
```

### 3.4 Phase 3: 配置与部署

**环境变量配置** (211 服务器)

```bash
# Casdoor 配置
export LLM_GATEWAY_AUTH_MODE=casdoor
export CASDOOR_ENDPOINT=https://auth.itestu.cn
export CASDOOR_CLIENT_ID=llm-gateway-bff
export CASDOOR_CLIENT_SECRET=<从密钥库读取，勿入库：CASDOOR_CLIENT_SECRET>
export CASDOOR_ORGANIZATION=built-in
export CASDOOR_APPLICATION=llm-gateway-bff

# 数据库配置（保持不变）
export DATABASE_URL=postgres://...
```

**部署步骤**:

1. **编译新版本**
```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca
go build -o llm-gateway-go ./cmd/server
```

2. **上传到 211 服务器**
```bash
scp llm-gateway-go root@192.168.31.211:/opt/llm-gateway/
```

3. **配置环境变量**
```bash
ssh root@192.168.31.211
cd /opt/llm-gateway
# 编辑 .env 文件或配置文件
```

4. **运行迁移工具**
```bash
./llm-gateway-migrate \
  -db="$DATABASE_URL" \
  -endpoint="$CASDOOR_ENDPOINT" \
  -client-id="$CASDOOR_CLIENT_ID" \
  -secret="$CASDOOR_CLIENT_SECRET" \
  -dry-run  # 先干跑验证
```

5. **重启服务**
```bash
systemctl restart llm-gateway
# 或 Docker: docker restart llm-gateway
```

### 3.5 Phase 4: 测试与验证

**测试清单**:

1. ✅ **Casdoor 连通性测试**
```bash
curl -X POST http://192.168.31.211:3003/api/admin/plugin-config/casdoor/test-connection \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

预期响应:
```json
{
  "status": "ok",
  "detail": "connection and application credentials are valid",
  "endpoint": "https://auth.itestu.cn",
  "latency_ms": 234,
  "http_status": 200,
  "param_source": "registry"
}
```

2. ✅ **租户列表测试**
```bash
curl http://192.168.31.211:3003/api/admin/tenants \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

预期: 返回 Casdoor 组织列表 + 本地统计

3. ✅ **用户列表测试**
```bash
curl http://192.168.31.211:3003/api/admin/users?tenant_id=built-in \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

预期: 返回 Casdoor 用户列表 + 本地统计

4. ✅ **OAuth 登录流程测试**
- 访问登录页面
- 重定向到 Casdoor
- 输入凭据
- 回调成功
- 获取 JWT token

5. ✅ **数据查询不受影响测试**
```bash
# 请求日志查询（应该正常工作）
curl http://192.168.31.211:3003/api/admin/request-logs?tenant_id=built-in \
  -H "Authorization: Bearer $ADMIN_TOKEN"

# 统计数据查询（应该正常工作）
curl http://192.168.31.211:3003/api/admin/stats/tenants \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

预期: 所有查询返回正确数据，无 403/401 错误

---

## 4. 风险评估与缓解

### 4.1 风险清单

| 风险 | 影响 | 概率 | 缓解措施 |
|------|------|------|---------|
| Casdoor 服务不可用 | 高 | 低 | 双模式支持，可切回 native |
| 迁移数据丢失 | 高 | 低 | dry-run 预览，本地数据不删除 |
| OAuth 回调失败 | 中 | 中 | 回调 URL 配置验证，测试环境先验证 |
| 统计查询变慢 | 中 | 低 | 双路由设计，本地统计独立查询 |
| 用户体验改变 | 中 | 中 | 保持 UI 一致，只改后端认证源 |

### 4.2 回滚方案

如果 Casdoor 集成出现问题:

1. **配置回滚**
```bash
export LLM_GATEWAY_AUTH_MODE=native
systemctl restart llm-gateway
```

2. **代码回滚**
```bash
git revert <commit-hash>
```

3. **数据完整性**: 本地数据库未修改，直接回滚配置即可

---

## 5. 时间估算

| 阶段 | 预计时间 | 说明 |
|------|---------|------|
| Phase 0: Casdoor Client | 2-3 小时 | 参考 Memora 实现，快速移植 |
| Phase 1: Admin API 改造 | 3-4 小时 | 双路由逻辑，统计增强 |
| Phase 2: 迁移工具 | 2-3 小时 | 基础框架，待完善 Casdoor Admin API |
| Phase 3: 配置部署 | 1-2 小时 | 环境配置，服务重启 |
| Phase 4: 测试验证 | 2-3 小时 | 全流程测试，问题修复 |
| **总计** | **10-15 小时** | 约 1.5-2 个工作日 |

---

## 6. 成功标准

✅ **功能完整性**
- [ ] Casdoor 客户端实现完成
- [ ] 双路由逻辑工作正常
- [ ] OAuth 登录流程打通
- [ ] 迁移工具可用

✅ **兼容性**
- [ ] 用户操作体验不变
- [ ] 数据查询结果正确
- [ ] 统计功能正常
- [ ] API 响应时间无明显增加

✅ **可维护性**
- [ ] 代码结构清晰
- [ ] 配置灵活可切换
- [ ] 错误处理完善
- [ ] 日志输出充分

✅ **部署验证**
- [ ] 211 服务器部署成功
- [ ] Casdoor 连通性测试通过
- [ ] 现有用户/租户同步到 Casdoor
- [ ] 生产流量验证通过

---

## 7. 参考资料

**Memora 实现**:
- `internal/casdoor/client.go` - HTTP 客户端实现
- `internal/casdoor/mapper.go` - 数据映射
- `internal/admin/service.go` - 双路由实现
- `docs/CASDOOR-CONFIG-VERIFICATION-2026-12-07.md` - 配置验证文档
- `docs/audit/CASDOOR-INTEGRATION-AUDIT-2026-12-06.md` - 审计报告

**Casdoor API 文档**:
- `/api/get-organizations` - 获取组织列表
- `/api/get-users` - 获取用户列表
- `/api/get-organization` - 获取单个组织
- OAuth 2.0 授权流程

**CSV 配置**:
- `/Users/xutaohuang/workspace/ai-native-tools/ai-platform/casdoor/casdoor_apps_config.csv` (第 8 行)

---

**文档版本**: v1.1（2026-12-17 审计轮订正状态：Phase 0-1 已随 `8c036d3c83` 实施合流 main，Phase 2-4 仍待实施）  
**最后更新**: 2026-12-17  
**作者**: AI Agent  
**状态**: Phase 0-1 已实施（合流 main）；Phase 2-4 待实施
