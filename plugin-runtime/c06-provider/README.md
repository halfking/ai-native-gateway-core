# C-06 Provider Pool Plugin

LLM Gateway 的代理池插件，实现多上游提供商之间的负载均衡。

## 功能特性

- **三种负载均衡策略**：
  - Round-Robin（轮询）
  - Weighted（加权）
  - Least-Connections（最少连接）

- **健康检查**：
  - 10秒轮询上游 `/health` 端点
  - 自动摘除故障节点
  - 恢复后自动加回

- **生产就绪**：
  - 基于 plugin-runtime 架构
  - transform 阶段执行
  - fail_closed 失败策略
  - 完整的单元测试（覆盖率 ≥ 80%）

## 配置

### PluginBinding 配置

位置：`configs/c06-provider-binding.json`

```json
{
  "binding_id": "c06-provider-pool",
  "phase": "transform",
  "capabilities": ["request.mutate"],
  "priority": 300,
  "timeout_ms": 3000,
  "failure_policy": "fail_closed",
  "config": {
    "strategy": "weighted",
    "upstreams": [
      {
        "name": "openai",
        "url": "https://api.openai.com/v1",
        "weight": 60
      },
      {
        "name": "anthropic",
        "url": "https://api.anthropic.com/v1",
        "weight": 30
      }
    ],
    "health_check": {
      "enabled": true,
      "interval_sec": 10,
      "timeout_ms": 5000,
      "fail_threshold": 3
    }
  }
}
```

### 配置说明

**负载均衡策略**：
- `round-robin`：均匀分配请求
- `weighted`：按权重分配（需设置 `weight` 字段）
- `least-conn`：路由到连接数最少的上游

**上游配置**：
- `name`：上游标识符
- `url`：上游 API 基础 URL
- `weight`：权重（仅 weighted 策略需要）

**健康检查配置**：
- `enabled`：是否启用健康检查
- `interval_sec`：检查间隔（秒）
- `timeout_ms`：检查超时（毫秒）
- `fail_threshold`：失败阈值（连续失败几次标记为不健康）

## 部署

### 1. 编译插件

```bash
cd llm-gateway-go/plugin-runtime/c06-provider
go build .
```

### 2. 运行测试

```bash
go test -v ./...
```

### 3. 检查覆盖率

```bash
go test -cover ./...
```

### 4. 注册插件

将 `configs/c06-provider-binding.json` 加载到 plugin-runtime 的 BindingRegistry。

### 5. 验证

发送测试请求，检查 `Metadata["c06_upstream"]` 确认负载均衡生效。

## 工作原理

1. 请求到达 transform 阶段
2. 插件根据策略选择上游提供商
3. 检查上游健康状态
4. 修改 `ModelID` 为 `{upstream}/{original_model}`
5. 添加元数据：
   - `c06_upstream`：选中的上游名称
   - `c06_url`：上游 URL
   - `c06_original_model`：原始模型 ID

## 测试用例

```bash
# 运行所有测试
go test -v

# 运行特定测试
go test -run TestPlugin_Execute_RoundRobin

# 生成覆盖率报告
go test -coverprofile=coverage.out
go tool cover -html=coverage.out
```

## 最佳实践

1. **生产环境**：
   - 使用 `weighted` 策略，根据成本和性能分配权重
   - 启用健康检查
   - 设置 `fail_closed` 失败策略

2. **开发环境**：
   - 使用 `round-robin` 简化调试
   - 可关闭健康检查

3. **监控指标**：
   - 请求计数（`requestCount`）
   - 错误计数（`errorCount`）
   - 上游健康状态（`GetHealthStatus()`）

## 故障排查

**问题：所有请求失败**
- 检查上游 URL 是否正确
- 检查健康检查是否通过
- 检查 `fail_threshold` 是否过低

**问题：负载不均衡**
- Round-Robin：检查请求总数是否是上游数量的倍数
- Weighted：检查权重总和是否正确
- Least-Conn：检查连接是否正确释放

## 技术细节

**线程安全**：
- 使用 `sync/atomic` 实现无锁计数器
- 使用 `sync.RWMutex` 保护共享状态

**性能**：
- Round-Robin：O(1) 选择
- Weighted：O(n) 选择（n = 上游数量）
- Least-Conn：O(n) 选择

**依赖**：
- 无外部依赖（仅标准库）

## 维护

- 版本：1.0.0
- 作者：LLM Gateway Team
- 文档更新：2026-12-11
