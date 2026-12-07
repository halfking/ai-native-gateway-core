# Bootstrap Architecture

新的 Stage-based 启动架构，旨在替代 `cmd/gateway/main.go` 中的单体启动流程。

## 架构概览

```
main() 
  └─> mainNew()
       └─> Orchestrator
            ├─> ConfigStage      (配置加载)
            ├─> DatabaseStage    (数据库连接)
            ├─> WorkersStage     (后台任务)
            ├─> RoutingStage     (HTTP 路由)
            ├─> ServerStage      (HTTP 服务器)
            └─> ShutdownStage    (优雅关闭)
```

## 灰度切换

### 启用新架构

```bash
# 设置环境变量启用新架构
export LLM_GATEWAY_USE_BOOTSTRAP=true
./gateway
```

### 使用旧架构（默认）

```bash
# 不设置环境变量，或显式设置为 false
export LLM_GATEWAY_USE_BOOTSTRAP=false
./gateway

# 或者不设置环境变量
./gateway
```

## 启动日志对比

### 新架构日志

```
INFO gateway starting with new bootstrap architecture feature_flag=LLM_GATEWAY_USE_BOOTSTRAP=true architecture=Stage-based
INFO Initializing: Config
INFO Initializing: Database
INFO Initializing: Workers
INFO Initializing: Routing
INFO Initializing: Server
INFO Initializing: Shutdown
INFO gateway bootstrap complete duration_ms=1234 duration=1.234s stages=6 architecture=Stage-based
INFO gateway listening listen=:8080
```

### 旧架构日志

```
INFO CHECKPOINT: main() entry
INFO CHECKPOINT: before config load
INFO CHECKPOINT: after config load
... (200+ 行 CHECKPOINT 日志)
```

## Stage 实现状态

| Stage | 结构定义 | 占位符实现 | 完整实现 | 说明 |
|-------|---------|-----------|---------|------|
| ConfigStage | ✅ | ✅ | 🔄 | 配置加载（待迁移） |
| DatabaseStage | ✅ | ✅ | 🔄 | PostgreSQL + Redis（待迁移） |
| WorkersStage | ✅ | ✅ | 🔄 | 20+ 后台 workers（待迁移） |
| RoutingStage | ✅ | ✅ | 🔄 | 107 个路由注册（待迁移） |
| ServerStage | ✅ | ✅ | ✅ | HTTP Server 启动（**完成**） |
| ShutdownStage | ✅ | ✅ | ✅ | 优雅关闭（**完成**） |

## 测试

```bash
# 运行单元测试
go test ./internal/bootstrap/... -v

# 编译验证
go build ./cmd/gateway

# 启动验证（新架构）
LLM_GATEWAY_USE_BOOTSTRAP=true \
LLM_GATEWAY_LISTEN=:8080 \
LLM_GATEWAY_API_KEY=test \
./gateway

# 健康检查
curl http://localhost:8080/healthz
# 预期输出: OK
```

## 优势

### 1. 可测试性
每个 Stage 独立可测，依赖注入清晰。

### 2. 可维护性
启动流程结构化，易于理解和修改。

### 3. 错误处理
Orchestrator 统一处理 Stage 失败，提供一致的错误传播。

### 4. 灰度发布
Feature flag 控制，可在生产环境逐步验证新架构。

### 5. 启动时间可观测
每个 Stage 的初始化时间可单独测量。

## 迁移计划

### Phase 2 ✅ (已完成)
- 2.1: Stage 架构骨架
- 2.2: DatabaseStage 结构定义
- 2.3: WorkersStage 结构定义
- 2.4: RoutingStage 结构定义
- 2.5: ServerStage 完整实现
- 2.6: ShutdownStage 完整实现

### Phase 3 🔄 (进行中)
- 3.0: 灰度切换机制（当前）
- 3.1: ConfigStage 实际逻辑迁移
- 3.2: DatabaseStage 实际逻辑迁移
- 3.3: WorkersStage 实际逻辑迁移
- 3.4: RoutingStage 实际逻辑迁移

### Phase 4 (计划中)
- 4.1: 生产环境灰度验证
- 4.2: 性能对比和优化
- 4.3: 切换默认架构
- 4.4: 移除旧架构代码

## 文件结构

```
internal/bootstrap/
├── README.md                  # 本文档
├── orchestrator.go            # Stage 编排器
├── orchestrator_test.go       # Orchestrator 单元测试
├── config_stage.go            # 配置加载 Stage
├── database_stage.go          # 数据库连接 Stage
├── workers_stage.go           # 后台任务 Stage
├── routing_stage.go           # HTTP 路由 Stage
├── server_stage.go            # HTTP 服务器 Stage
└── shutdown_stage.go          # 优雅关闭 Stage
```

## 贡献指南

### 添加新 Stage

1. 实现 `Stage` 接口：
```go
type Stage interface {
    Name() string
    Initialize(ctx context.Context) error
    Cleanup(ctx context.Context) error
}
```

2. 定义 Result 结构体（如果需要）：
```go
type MyStageResult struct {
    // Stage 输出字段
}
```

3. 添加到 Orchestrator：
```go
orchestrator := bootstrap.NewOrchestrator(
    configStage,
    myNewStage,  // 新 Stage
    // ...
)
```

### 编写测试

```go
func TestMyStage_Initialize(t *testing.T) {
    stage := bootstrap.NewMyStage(mockDeps)
    err := stage.Initialize(context.Background())
    if err != nil {
        t.Fatalf("Initialize failed: %v", err)
    }
}
```

## 参考

- [cmd/gateway/main.go](../../cmd/gateway/main.go) - 旧架构入口
- [cmd/gateway/shutdown_budget.go](../../cmd/gateway/shutdown_budget.go) - 停机预算定义
