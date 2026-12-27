# Local Inference Arrive Event E2E Tests

## 测试目的

验证"修正并发队列与本地模型安全流程"（提交 9ec240ecfc / af09daac3e）的完整 HTTP→SSE 链路，覆盖代码复核报告中识别的**缺失测试场景**。

## 测试文件

`local_inference_arrive_e2e_test.go` - 完整的端到端集成测试

## 如何运行

### 运行所有测试

```bash
cd domains/streaming
go test -v -run TestArriveEvent
```

### 运行单个测试

```bash
# 核心端到端测试
go test -v -run TestArriveEventLocalInferenceE2E

# 安全边界测试
go test -v -run TestArriveEventClientHeaderCannotForgePinStatus

# 并发隔离测试
go test -v -run TestArriveEventConcurrentRequestsIsolation
```

### 低资源模式（单次运行）

```bash
go test -v -run TestArriveEventLocalInferenceE2E/small_local_only -count=1
```

## 测试场景覆盖

### Test 1: TestArriveEventLocalInferenceE2E

| 场景 | 请求大小 | 模型池 | Bank Profile | 预期 local_inference | 验证点 |
|------|----------|--------|--------------|---------------------|--------|
| **small_local_only** | 小 | 本地 | 否 | ✓ true | 正常路径Pin |
| **small_cloud_only** | 小 | 云端 | 否 | ✗ false | 云端不Pin |
| **small_mixed_pool** | 小 | 本地+云端 | 否 | ✗ false | 混合池设计限制 |
| **large_local_only** | 大(>10MB) | 本地 | 否 | ✓ true | LargeIngress路径 |
| **bank_profile_local** | 小 | 本地 | 是 | ✗ false | Bank豁免 |

### Test 2: TestArriveEventClientHeaderCannotForgePinStatus

**场景**：客户端发送 `X-Local-Inference: true` header 给云端模型

**预期**：arrive 事件不包含 `local_inference: "true"`（header 被忽略）

**验证**：安全边界，防止客户端绕过 security 检查的可视化

### Test 3: TestArriveEventConcurrentRequestsIsolation

**场景**：并发发送 10 个本地 + 10 个云端请求

**预期**：
- 10 个本地请求的 arrive 事件带 `local_inference: "true"`
- 10 个云端请求的 arrive 事件不带该标记
- 无 context 污染

**验证**：并发请求的 context 隔离性

## 预期输出示例

### 成功运行

```
=== RUN   TestArriveEventLocalInferenceE2E
=== RUN   TestArriveEventLocalInferenceE2E/small_local_only
    local_inference_arrive_e2e_test.go:XXX: ✓ small_local_only: local_inference=true (expected=true) - Small request with local-only pool should Pin and mark arrive event
=== RUN   TestArriveEventLocalInferenceE2E/small_cloud_only
    local_inference_arrive_e2e_test.go:XXX: ✓ small_cloud_only: local_inference=false (expected=false) - Small request with cloud-only pool should NOT Pin
=== RUN   TestArriveEventLocalInferenceE2E/small_mixed_pool
    local_inference_arrive_e2e_test.go:XXX: ✓ small_mixed_pool: local_inference=false (expected=false) - Mixed pool: AllLocalInference=false, should NOT Pin (design limit)
=== RUN   TestArriveEventLocalInferenceE2E/large_local_only
    local_inference_arrive_e2e_test.go:XXX: ✓ large_local_only: local_inference=true (expected=true) - Large request via LargeIngress should Pin and mark arrive event
=== RUN   TestArriveEventLocalInferenceE2E/bank_profile_local
    local_inference_arrive_e2e_test.go:XXX: ✓ bank_profile_local: local_inference=false (expected=false) - Bank profile exemption: should NOT Pin even for local model
--- PASS: TestArriveEventLocalInferenceE2E (1.23s)
    --- PASS: TestArriveEventLocalInferenceE2E/small_local_only (0.21s)
    --- PASS: TestArriveEventLocalInferenceE2E/small_cloud_only (0.19s)
    --- PASS: TestArriveEventLocalInferenceE2E/small_mixed_pool (0.20s)
    --- PASS: TestArriveEventLocalInferenceE2E/large_local_only (0.42s)
    --- PASS: TestArriveEventLocalInferenceE2E/bank_profile_local (0.21s)

=== RUN   TestArriveEventClientHeaderCannotForgePinStatus
    local_inference_arrive_e2e_test.go:XXX: ✓ Client header forgery blocked: local_inference flag not set
--- PASS: TestArriveEventClientHeaderCannotForgePinStatus (0.18s)

=== RUN   TestArriveEventConcurrentRequestsIsolation
    local_inference_arrive_e2e_test.go:XXX: ✓ Concurrent isolation verified: 10 local (flagged) + 10 cloud (unflagged)
--- PASS: TestArriveEventConcurrentRequestsIsolation (0.65s)

PASS
ok      github.com/kaixuan/llm-gateway-go/domains/streaming    2.345s
```

### 失败场景及诊断

#### 失败 1：small_local_only 没有 local_inference 标记

```
--- FAIL: TestArriveEventLocalInferenceE2E/small_local_only (0.21s)
    local_inference_arrive_e2e_test.go:XXX: arrive event local_inference=false, want true
      Description: Small request with local-only pool should Pin and mark arrive event
      Detail: map[client_protocol:openai-completions method:POST]
```

**根因**：
- `serveModelInput` 未正确调用 `inferenceContext`
- `PinLocalInference` 未执行
- `arrivalDetail` 时 context 未 Pin

**定位**：在 `local_inference.go:91` 和 `local_inference.go:68` 添加日志

---

#### 失败 2：large_local_only 没有 local_inference 标记

```
--- FAIL: TestArriveEventLocalInferenceE2E/large_local_only (0.42s)
    local_inference_arrive_e2e_test.go:XXX: context local=false, want true (before serveHTTPInner)
```

**根因**：
- `LargeIngress` 未正确 Pin context
- 或 `serveModelInput` 检测到 `archived` 后跳过 Pin，但 LargeIngress 也未 Pin

**定位**：检查 `LargeIngress` 实现中是否调用 `inferenceContext` 或 `PinLocalInference`

---

#### 失败 3：安全测试失败（CRITICAL）

```
--- FAIL: TestArriveEventClientHeaderCannotForgePinStatus (0.18s)
    local_inference_arrive_e2e_test.go:XXX: SECURITY ISSUE: client header forged local_inference flag
      Headers sent: X-Local-Inference=true, X-Inference-Path=local
      arrive event Detail: map[client_protocol:openai-completions local_inference:true method:POST]
```

**根因**：
- `arrivalDetail` 或 `inferenceContext` 错误地读取了客户端 header
- **这是安全漏洞**，客户端可以绕过 security 检查的可视化

**修复**：确保 `inferencepath.Pin` 只能通过 `provider.PinLocalInference` 调用，不受客户端输入影响

---

#### 失败 4：并发隔离失败

```
--- FAIL: TestArriveEventConcurrentRequestsIsolation (0.65s)
    local_inference_arrive_e2e_test.go:XXX: cloud request cloud-b has unexpected local_inference flag
```

**根因**：
- Context 传递中存在全局状态污染
- `inferencepath.Pin` 使用了全局变量而非 request-local context

**定位**：检查 `internal/inferencepath/local.go` 的 context key 实现

---

## 覆盖范围总结

### ✓ 已覆盖（本测试补丁）

1. **小请求正常路径**：本地/云端/混合池
2. **大请求 LargeIngress 路径**：arrive 事件端到端验证
3. **Bank profile 豁免**：arrive 事件不标记
4. **客户端伪造防护**：安全边界验证
5. **并发隔离**：context 不互相污染
6. **arrive 事件实际写入 Redis**：端到端集成

### ⚠ 部分覆盖

1. **混合池设计限制**：验证了不标记，但未验证实际路由行为
   - 测试确认 arrive 不标记
   - 未验证后续是否正确路由到本地模型
   - 未验证前端可视化的不准确性

### ✗ 未覆盖（需要额外测试）

1. **Fallback 场景**：
   - 本地模型失败后 fallback 到云端
   - Security 检查是否恢复
   - Arrive 事件已标记本地，但实际走云端

2. **重试场景**：
   - 本地模型重试后的 context 状态
   - `RestrictInference` 过滤行为

3. **前端集成**：
   - SSE 端点读取 Redis 事件
   - `gatewayTrace.ts` 解析 arrive 事件
   - `flowFlight.ts` 生成 `rail:local` 边
   - 3D 可视化渲染

4. **边界条件**：
   - Durable recovery 路径
   - Auto model 解析后的 Pin
   - Gemini 路径（`/v1beta/models/m:generateContent`）

## 资源需求

- **内存**：~50MB（miniredis + largebody store）
- **时间**：~2-3 秒（所有测试）
- **依赖**：miniredis（已在现有测试中使用）
- **并发**：Test 3 创建 20 个 goroutine（轻量级）

## 与现有测试的关系

### 现有测试（`local_ingress_test.go`）

- **TestArrivalReportsOnlyPinnedInference**：单元测试 `arrivalDetail` 函数
- **TestLocalIngressPinsBeforePipeline**：验证 LargeIngress Pin context

### 本补丁（端到端集成测试）

- 覆盖完整调用链：HTTP → middleware → handler → emitAction → Redis
- 验证实际 SSE 事件内容（现有测试未验证）
- 覆盖更多场景组合（混合池、Bank profile、并发）

**互补关系**：
- 现有测试 = 单元测试（组件隔离）
- 本补丁 = 集成测试（端到端流程）

## 下一步建议

1. **立即运行**：验证基础功能是否工作
2. **如果失败**：按照"失败场景及诊断"部分定位问题
3. **扩展测试**：
   - 添加 Fallback 场景测试（需要 mock upstream）
   - 添加前端集成测试（需要启动 SSE 端点）
   - 添加 Gemini 路径测试

## 参考文档

- 代码复核报告：`/path/to/review-report.md`
- 原始提交：`9ec240ecfc` / `af09daac3e`
- 相关文件：
  - `domains/streaming/handler.go:1694` - arrive 事件调用点
  - `domains/streaming/local_inference.go:101-110` - arrivalDetail 实现
  - `provider/local_scope.go:16-26` - PinLocalInference 逻辑
  - `internal/inferencepath/local.go` - context Pin 实现
