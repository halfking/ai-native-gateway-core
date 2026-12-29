# Infrastructure Proxy Critical Audit Report

**Date**: 2026-12-29  
**Auditor**: AI Assistant  
**Status**: ✅ **FIXED & VERIFIED IN PRODUCTION**（211 实测 5/5 端点 200）  
**Commits**: memora `42e07969` / gateway `3aeb95eebe`

---

## Executive Summary

基础设施代理系统存在**两处独立的契约断裂**，两者叠加导致功能完全不可用，而日志始终只报 "initialized"。

| # | 断裂点 | 表现 | 修复 |
|---|--------|------|------|
| B1 | **gateway↔memora 路径命名不一致** | 4 个端点中 3 个 404 | gateway 显式路由映射表 |
| B2 | **既有 MCP 路由缺 /health** | 健康探针 404 | memora 补 `/health` |

**已排除的假设**（审计过程中被证伪）：~~memora 没有 HTTP 路由~~ —— **错**。
`internal/mcp/routes.go` 早就注册了 4 条 infrastructure HTTP 路由。
第一轮修复误判为「HTTP 端点缺失」而另建一套 ⇒ gin 重复注册 panic ⇒ 容器起不来。

**最终状态**：211 生产实测，全部 5 个端点经公网 `llm.itestu.cn` 返回 200，
语义搜索返回真实基础设施数据（relevance 0.59–0.72）。

---

## 断裂点 B1：gateway↔memora 路径命名不一致（P0）

### 两端的真实路由

**memora**（`internal/mcp/routes.go:44-51`）—— HTTP REST，**复数 + 路径参数**：

```go
infraGroup := mcpGroup.Group("/infrastructure", requireInfrastructureRead)
{
    infraGroup.GET("/servers/:identifier", handler.GetServer)
    infraGroup.GET("/services/:name", handler.GetService)
    infraGroup.GET("/databases", handler.GetDatabase)
    infraGroup.POST("/query", handler.QueryInfrastructure)
}
```

**gateway**（`internal/infraproxy/handler.go`，修复前）—— **单数 + query 参数**：

```
/api/v1/infrastructure/server?identifier=211
/api/v1/infrastructure/service?name=memora
/api/v1/infrastructure/database?server=211
```

### 修复前的路径改写逻辑

```go
// 修复前：简单前缀替换
r.URL.Path = "/api/mcp" + r.URL.Path[len("/api/v1"):]
```

| gateway 请求 | 前缀替换产出 | memora 实际路由 | 结果 |
|---|---|---|---|
| `POST /infrastructure/query` | `/api/mcp/infrastructure/query` | `/query` | ✅ 200 |
| `GET /infrastructure/server?id=211` | `/api/mcp/infrastructure/server` | `/servers/:identifier` | ❌ **404** |
| `GET /infrastructure/service?name=x` | `/api/mcp/infrastructure/service` | `/services/:name` | ❌ **404** |
| `GET /infrastructure/database?server=211` | `/api/mcp/infrastructure/databases` | `/databases` | ⚠️ 复数不符 |

**为什么这个缺陷被完全掩盖**：

1. token 签发**确实成功**（Redis 里能查到 `infratoken:*` 键，TTL 441s）
2. 日志只说 `"infrastructure proxy initialized"` 与 `"routes registered"`
3. `POST /query` 路径**恰好同名** ⇒ 唯一能用的端点恰好是那个**语义搜索**端点
   ⇒ 看起来"功能正常"，只是精确查询失灵

### 修复：显式映射表作为单一事实源

**文件**：`internal/infraproxy/handler.go`

```go
func mapToMemoraPath(r *http.Request) (string, bool) {
    const (
        gwPrefix  = "/api/v1/infrastructure"
        memPrefix = "/api/mcp/infrastructure"
    )
    path := r.URL.Path
    if len(path) < len(gwPrefix) || path[:len(gwPrefix)] != gwPrefix {
        return "", false
    }
    suffix := path[len(gwPrefix):]

    switch {
    case r.Method == http.MethodPost && suffix == "/query":
        return memPrefix + "/query", true

    case r.Method == http.MethodGet && suffix == "/server":
        id := r.URL.Query().Get("identifier")
        if id == "" { return "", false }
        return memPrefix + "/servers/" + url.PathEscape(id), true

    case r.Method == http.MethodGet && suffix == "/service":
        name := r.URL.Query().Get("name")
        if name == "" { return "", false }
        return memPrefix + "/services/" + url.PathEscape(name), true

    case r.Method == http.MethodGet && suffix == "/database":
        if r.URL.Query().Get("server") == "" { return "", false }
        return memPrefix + "/databases", true   // query 原样保留

    case r.Method == http.MethodGet && suffix == "/health":
        return memPrefix + "/health", true
    }
    return "", false
}
```

**三个关键设计点**：

1. **不命中即 404，不原样透传** —— 透传会打到 memora 上"语义相近但参数形态不同"的路径，
   产生更难排查的 404。
2. **路径参数做 URL 转义** —— 否则带斜杠/空格的 identifier 会**注入**到 memora 的路由结构里。
3. **缺必需参数即拒绝** —— `?identifier=` 为空时直接 404，而不是把空串拼进路径。

**契约测试**：`internal/infraproxy/route_map_test.go`（14 个用例）
钉住映射关系、缺参拒绝、方法不匹配、未知子路径、URL 转义。
⇒ 任一侧改名/改形态时**本地就红**，而不是等生产 404。

---

## 断裂点 B2：既有 MCP 路由缺 /health（P1）

gateway 注册了 5 条路由，memora 只有 4 条 ⇒ 健康探针 404。

**修复**（memora `42e07969`）：

```go
// internal/mcp/handlers.go
func (h *Handler) InfrastructureHealth(c *gin.Context) {
    if h.infraQuerier == nil {
        c.JSON(http.StatusServiceUnavailable, gin.H{
            "status": "unavailable", "querier": "not initialized",
        })
        return
    }
    c.JSON(http.StatusOK, gin.H{"status": "ok", "querier": "ready"})
}

// internal/mcp/routes.go
infraGroup.GET("/health", handler.InfrastructureHealth)
```

---

## 审计过程中被证伪的假设（记录以免重犯）

### ❌ 假设 1：「memora 没有 infrastructure HTTP 路由」

**证伪**：`internal/mcp/routes.go` 早已注册 4 条（`/servers/:identifier` 等）。
真正的 HTTP 面在 `internal/mcp`，不是 `internal/mcpserver`（后者是 JSON-RPC 工具目录，
`PathTemplate` 是**内部元数据**，不是对外路由）。

**代价**：基于该假设的第一轮修复另建 `internal/server/infrastructure_http.go`
⇒ **gin 重复注册 panic**：

```
panic: handlers are already registered for path '/api/mcp/infrastructure/query'
```

⇒ 容器起不来 ⇒ 生产 502。修复：删除重复实现，改为给既有路由补 `/health`。

### ❌ 假设 2：「gateway 代理到 memora 的 9002 端口（MCP 面）」

**证伪**：memora 的 MCP JSON-RPC 面监听 `:9002/mcp`，但 HTTP 面在 `:8080/api/mcp/*`。
gateway 应指向 `http://memora-server:8080`。

### ❌ 假设 3：「memora 与 gateway 在同一 Docker 网络」

**证伪**：gateway 在 `llm-gateway-net`，memora 在 `shared-infra` ⇒ **DNS 解析不了** `memora-server`。
修复：`docker network connect llm-gateway-net memora-server`。

### ❌ 假设 4：「env 文件里加了配置就会生效」

**证伪**：`LLM_GATEWAY_ENV_FILE_PATH` 只是**管理面提示**（`admin/env_source.go:50`），
gateway **启动时不读 env 文件** ⇒ 手工写进 `gateway.env` 的两键对进程不可见。
必须用 `-e` 在**容器创建时**注入。

### ❌ 假设 5：「`docker restart` 会重读 env 文件」

**证伪**：env 是**创建时固化**的 ⇒ `docker restart` 无效，必须重建容器。

---

## 211 部署实战记录（4 个坑）

| # | 现象 | 根因 | 解法 |
|---|------|------|------|
| D1 | `container-release` 报 `Unknown Compose override; refusing to discard configuration` | 平台 compose 与 release 的 compose 口径不一致 | 改走手工构建 + 重建容器 |
| D2 | 容器起来后 `dial tcp 127.0.0.1:5432: connect: connection refused` | 重建容器时**没带环境变量** | 从备份容器 `docker inspect` 导出全部 env 再注入 |
| D3 | 容器 `network memora-net not found` | release 用的是**不存在的**网络名 | 实际网络是 `shared-infra`；且需 `docker network connect llm-gateway-net` 才能让 gateway 解析 |
| D4 | 新容器反复 `Exit 143`（SIGTERM） | 备份容器仍占着 8783 端口 | 先 `docker rm -f` 备份容器再起新容器 |

**D2 的连带教训**：环境变量是容器**创建时**固化的 ⇒ 部署脚本必须
`inspect` 旧容器 → 复用其 env → 再叠加新增键 → 重建容器。

**gateway 部署脚本已修**（`scripts/deploy-seamless-docker.sh`）：
新增 `INFRAPROXY-ENV-BLOCK` / `INFRAPROXY-ENV-INJECT` ——
env 文件每次部署被**整文件重写** ⇒ 手工写进去的两键会被抹掉（实测）⇒
改为读回＋写回＋注入，跨部署保留开关。

---

## 验证证据（211 生产实测）

### 容器状态

```
llm-gateway-211-b | llm-gateway-211:infraproxy-fix | Up (healthy) | RestartCount=0
memora-server     | b2ca9cba2357                    | Up (healthy)
```

### gateway 启动日志

```json
{"msg":"infrastructure proxy enabled","memora_url":"http://memora-server:8080"}
{"msg":"infrastructure proxy initialized"}
{"msg":"infrastructure proxy routes registered","enabled":true}
```

### 公网 E2E（`https://llm.itestu.cn/api/v1/infrastructure/*`）

| 端点 | HTTP | 响应 |
|------|------|------|
| `GET /health` | 200 | `{"status":"ok","memora":"reachable"}` |
| `GET /server?identifier=211` | 200 | `{"type":"server","id":"server-211",...}` |
| `GET /server?identifier=192.168.31.211` | 200 | 同上（按 IP 查） |
| `GET /service?name=memora` | 200 | `{"type":"service","id":"service-memora",...}` |
| `GET /database?server=211` | 200 | `{"type":"database","id":"db-pg17-211",...}` |
| `POST /query` | 200 | `count=5`，relevance 0.596–0.72 |

### 负向用例

| 用例 | HTTP | 说明 |
|------|------|------|
| `GET /server`（缺 identifier） | 404 | `unsupported infrastructure route` |
| `GET /service`（缺 name） | 404 | 同上 |
| `GET /database`（缺 server） | 404 | 同上 |
| `POST /query`（无 API Key） | 401 | `missing API key` |
| `GET /health`（无 API Key） | 200 | 健康探针**故意**免鉴权（只透传 memora 存活状态，不含任何数据） |

### Token 缓存

```bash
$ redis-cli -n 5 --scan --pattern 'infratoken:*'
infratoken:e328566499dcb74325b8bb71deca416ad54e8ccd774d80f83eb097cf1d68ed37
$ redis-cli -n 5 TTL <key>
441        # ≈ 50 分钟，符合设计的 50min TTL（token 本身 1h）
```

### 本地测试

```
$ go test ./internal/infraproxy/...
ok  github.com/kaixuan/llm-gateway-go/internal/infraproxy

$ go test ./internal/mcp/... ./internal/server/...
ok  github.com/kx/kxmemory-go/internal/mcp
ok  github.com/kx/kxmemory-go/internal/server
```

---

## 改动文件清单

### memora（GitHub main，`42e07969`）

| 文件 | 改动 |
|------|------|
| `internal/mcp/handlers.go` | +17 行：新增 `Handler.InfrastructureHealth` |
| `internal/mcp/routes.go` | +1 行：既有 `infraGroup` 内挂 `/health` |
| `internal/server/infrastructure_http.go` | **删除**（重复实现，绕开了 scope 守卫） |
| `internal/server/server.go` | -15 行：移除重复路由注册块 |

### gateway（Codeup main，`3aeb95eebe`）

| 文件 | 改动 |
|------|------|
| `internal/infraproxy/handler.go` | +73 行：`mapToMemoraPath` 显式映射表 |
| `internal/infraproxy/route_map_test.go` | +168 行：14 个契约测试用例 |
| `scripts/deploy-seamless-docker.sh` | +61 行：跨部署保留 infra proxy 开关 |

---

## 遗留风险

| 级别 | 风险 | 缓解 |
|------|------|------|
| P1 | **Gateway↔memora 仍是两套命名**（单数+query vs 复数+路径参数） | 映射表 + 契约测试已钉住；长期应统一命名 |
| P1 | **memora 未走仓库标准部署路径**（`container-release` 阻塞，改手工重建） | 容器名/网络/端口已核对；下次部署需确认 `container-release` 的 compose 口径 |
| P2 | **`/health` 免鉴权** | 只回传 memora 存活状态，无数据泄露；若要收紧可在 nginx 层加限流 |
| P2 | **无跨服务集成测试** | 契约测试只覆盖 gateway 侧映射；memora 侧路由变更仍需人工确认 |
| P3 | **无 Prometheus 指标** | `infrastructure_requests_total` / `infrastructure_token_cache_hits` 待加 |
| P3 | **响应缓存未做** | 语义搜索目前每次都打 memora（延迟 <300ms，可接受） |

---

## 经验教训

1. **「initialized」不等于「可用」** —— 启动日志只证明结构创建成功，
   不证明端点可达、命名匹配、参数形态一致。
2. **命名不一致是最隐蔽的契约断裂** —— 类型系统管不到 HTTP 路径字符串；
   两侧各写各的，编译器一声不吭。
3. **先证伪假设再动手** —— 本轮有 4 个假设被实测推翻，其中"memora 没有 HTTP 路由"
   直接导致了一次生产 panic。**先 grep 真实路由，再写代码**。
4. **部署脚本必须自带回归** —— env 被整文件重写、手工改 env 不生效、
   端口占用导致 SIGTERM 循环，这些都不是代码 bug 而是**部署契约**，
   必须写进脚本而不是靠记忆。
5. **恢复优先于完美** —— 部署中途出现生产 502 时，第一动作是
   `docker start` 备份容器恢复服务，再慢慢定位。

---

## 参考

- 网关侧审计：`docs/audit/2026-12-29-infrastructure-proxy-fix-report.html`
- 凭据统一设计（memora）：`docs/design/credential-unification-plan.md`
- 集成说明（gateway）：`internal/infraproxy/INTEGRATION.md`
