# /api/v1/health 集成测试方案

## 测试目标
验证 `/api/v1/health` HTTP 接口功能正确性，覆盖需求验收标准。

## 测试层级
- **L2 集成测试**：使用 httptest 验证 HTTP 接口

## 测试范围

### 在范围内
1. HTTP 响应码验证（200 OK）
2. JSON 格式验证
3. 响应字段完整性（status/version/uptime）
4. status 字段值验证（"ok"）
5. version 字段非空验证
6. uptime 格式验证（Go duration 格式）
7. uptime 随时间增长验证

### 不在范围内
- 数据库健康检查
- 认证鉴权
- 性能测试
- 现有 /health 端点测试

## 覆盖矩阵

| 测试用例 ID | 需求验收标准 | 测试方法 | 预期结果 |
|------------|-------------|---------|---------|
| TC-01 | GET /api/v1/health 返回 200 | httptest GET 请求 | StatusCode == 200 |
| TC-02 | 返回正确 JSON 格式 | json.Unmarshal | 解析成功，无错误 |
| TC-03 | JSON 包含 status="ok" | 断言 response.Status | Status == "ok" |
| TC-04 | JSON 包含 version 不为空 | 断言 response.Version | Version != "" |
| TC-05 | JSON 包含 uptime（Go duration 格式）| time.ParseDuration | 解析成功，无错误 |
| TC-06 | uptime 随时间增长 | 两次请求比较 | uptime2 > uptime1 |

## 测试数据

### 测试环境准备
- 使用 httptest.NewRecorder() 创建测试响应记录器
- 使用 Gin 测试模式（gin.SetMode(gin.TestMode)）
- Mock version.json 路径（临时文件）

### 测试数据文件
```json
{
  "version": "1.0.0-test",
  "git_tag": "v1.0.0",
  "git_sha": "abc123",
  "build_seq": 1,
  "build_date": "2024-12-10",
  "module": "llm-gateway-go"
}
```

## 测试用例详细设计

### TC-01: HTTP 200 响应
**步骤：**
1. 创建 Server 实例
2. 加载测试 version.json
3. 发送 GET /api/v1/health 请求
4. 验证响应码

**断言：** `w.Code == 200`

### TC-02: JSON 格式验证
**步骤：**
1. 执行 TC-01
2. 解析响应 body 为 HealthResponse
3. 验证解析成功

**断言：** `json.Unmarshal(body, &resp) == nil`

### TC-03: status 字段验证
**步骤：**
1. 执行 TC-02
2. 检查 status 字段

**断言：** `resp.Status == "ok"`

### TC-04: version 字段验证
**步骤：**
1. 执行 TC-02
2. 检查 version 字段非空

**断言：** `resp.Version != "" && resp.Version == "1.0.0-test"`

### TC-05: uptime 格式验证
**步骤：**
1. 执行 TC-02
2. 解析 uptime 字段为 duration

**断言：** `time.ParseDuration(resp.Uptime)` 成功

### TC-06: uptime 增长验证
**步骤：**
1. 第一次请求，记录 uptime1
2. 等待 10ms
3. 第二次请求，记录 uptime2
4. 比较两次 uptime

**断言：** `uptime2 > uptime1`

## 出口标准

### 通过标准
- ✅ 所有 6 个测试用例通过
- ✅ `go test ./tests -run TestHealthIntegration -v` 全部 PASS
- ✅ 覆盖矩阵 100%（6/6 用例映射到需求）

### 失败处理
- ❌ 任何测试用例失败 → 登记缺陷，通知实现者修复
- ❌ 不修复缺陷，只登记 + 补回归用例

## 执行命令

### L0 静态检查
```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go
go vet ./tests
```

### L2 集成测试
```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go
go test ./tests -run TestHealthIntegration -v
```

## 参考规范
- rule 61: 测试验证流水线
- rule 17: 三件套门禁（go vet + go test + go build）
- rule 14: 持续验证
