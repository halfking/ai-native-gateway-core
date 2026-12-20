# Infrastructure Proxy Integration Example

## 在 cmd/gateway/main.go 中集成

### 1. 导入包
```go
import (
    "github.com/kaixuan/llm-gateway-go/internal/infraproxy"
)
```

### 2. 加载配置 (在main函数中)
```go
// 加载基础设施代理配置
infraConfig, err := infraproxy.LoadConfig()
if err != nil {
    slog.Error("load infrastructure proxy config failed", "err", err)
    os.Exit(1)
}

if infraConfig.Enabled {
    slog.Info("infrastructure proxy enabled", "memora_url", infraConfig.MemoraURL)
}
```

### 3. 初始化handler (在已有Redis客户端之后)
```go
var infraHandler *infraproxy.Handler

if infraConfig.Enabled {
    infraHandler, err = infraproxy.Setup(infraConfig, redisClient)
    if err != nil {
        slog.Error("setup infrastructure proxy failed", "err", err)
        os.Exit(1)
    }
    slog.Info("infrastructure proxy initialized")
}
```

### 4. 注册路由 (在HTTP mux设置部分)
```go
if infraHandler != nil {
    // 基础设施查询路由
    mux.HandleFunc("/api/v1/infrastructure/query", infraHandler.ProxyQuery)
    mux.HandleFunc("/api/v1/infrastructure/server", infraHandler.ProxyServer)
    mux.HandleFunc("/api/v1/infrastructure/service", infraHandler.ProxyService)
    mux.HandleFunc("/api/v1/infrastructure/database", infraHandler.ProxyDatabase)
    mux.HandleFunc("/api/v1/infrastructure/health", infraHandler.HealthCheck)
    
    slog.Info("infrastructure routes registered")
}
```

## 配置示例

### 开发环境 (.env)
```bash
# 启用基础设施代理
INFRASTRUCTURE_PROXY_ENABLED=true

# Memora服务地址 (本地)
MEMORA_URL=http://localhost:12113

# JWT签发密钥 (与memora共享)
IDENTITY_SHARED_SECRET=[REDACTED:secret]
```

### 211生产环境
```bash
# 启用基础设施代理
INFRASTRUCTURE_PROXY_ENABLED=true

# Memora服务地址 (Docker内网)
MEMORA_URL=http://acc-pg17:12113

# JWT签发密钥
IDENTITY_SHARED_SECRET=[REDACTED:secret]
```

## 测试命令

### 1. 健康检查
```bash
curl http://localhost:8781/api/v1/infrastructure/health
```

### 2. 语义搜索
```bash
curl -X POST http://localhost:8781/api/v1/infrastructure/query \
  -H "Authorization: Bearer sk-your-api-key" \
  -H "Content-Type: application/json" \
  -d '{"query":"211服务器信息","limit":3}'
```

### 3. 服务器查询
```bash
curl http://localhost:8781/api/v1/infrastructure/server?identifier=211 \
  -H "Authorization: Bearer sk-your-api-key"
```

### 4. 服务查询
```bash
curl http://localhost:8781/api/v1/infrastructure/service?identifier=memora \
  -H "Authorization: Bearer sk-your-api-key"
```

## 验证清单

- [ ] 编译通过: `go build ./cmd/gateway`
- [ ] 配置加载正常
- [ ] Redis连接正常
- [ ] Memora连接正常 (health check)
- [ ] API Key验证生效
- [ ] JWT token签发成功
- [ ] Token缓存命中
- [ ] 语义搜索返回正确
- [ ] 精确查询返回正确
- [ ] 错误处理正确 (401, 500等)

## 监控指标 (TODO)

建议添加Prometheus metrics:
- `infrastructure_requests_total{method, status}`
- `infrastructure_request_duration_seconds{method}`
- `infrastructure_token_cache_hits_total`
- `infrastructure_token_cache_misses_total`
- `infrastructure_memora_errors_total{type}`

## 日志示例

成功请求：
```
time=... level=INFO msg="infrastructure query" method=POST path=/api/v1/infrastructure/query status=200 duration_ms=234 cache_hit=true
```

认证失败：
```
time=... level=WARN msg="infrastructure auth failed" method=POST path=/api/v1/infrastructure/query status=401 reason="invalid api key"
```

Memora不可达：
```
time=... level=ERROR msg="memora unreachable" method=POST path=/api/v1/infrastructure/query err="dial tcp: connection refused"
```
