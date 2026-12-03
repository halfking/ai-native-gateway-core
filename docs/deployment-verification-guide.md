# Auto 模型切换修复 - 实际部署验证指南

**修复 Commit**: 0bd3ac2b91  
**修复日期**: 2026-12-03  
**验证指南版本**: 1.0  

---

## 概述

本文档提供了完整的实际部署验证步骤，用于验证 auto 模型在路由到不存在模型时能自动切换到可用模型。

## 验证前置条件

### 软件环境
- ✅ Go 1.20+
- ✅ Docker (可选，用于独立测试环境)
- ✅ curl (用于发送 HTTP 请求)
- ✅ SQLite 或 PostgreSQL (用于检查日志)

### 代码状态
- ✅ 修复代码已应用 (commit 0bd3ac2b91)
- ✅ 单元测试已通过
- ✅ 二进制文件已编译

---

## 第一部分：本地部署验证

### 步骤 1: 编译最新代码

```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor

# 清理之前的编译
go clean -cache

# 重新编译以确保使用最新修复代码
go build -o /tmp/llm-gateway-verified ./cmd/gateway/

# 验证编译成功
ls -lh /tmp/llm-gateway-verified
```

**预期结果**: 编译成功，二进制大小约 118M

### 步骤 2: 验证修复代码存在

```bash
# 检查修复代码
grep "KindModelNotFound.*KindModelDeprecated" domains/streaming/executors/executor_dispatch.go

# 检查测试更新
grep "errorsx.KindModelNotFound" domains/streaming/executors/dispatch_error_kind_preservation_test.go
```

**预期结果**: 两个命令都找到相关代码

### 步骤 3: 运行单元测试

```bash
# 运行 Executor 层所有测试
go test ./domains/streaming/executors/ -v -timeout 30s

# 或者只运行修复相关的测试
go test -run "TestUpstreamRequestSideKind" ./domains/streaming/executors/ -v
```

**预期结果**:
```
=== RUN   TestUpstreamRequestSideKind_Boundary
--- PASS: TestUpstreamRequestSideKind_Boundary (0.00s)
...
ok  domains/streaming/executors    29.5s
```

### 步骤 4: 准备测试配置

创建测试配置文件 `/tmp/gateway-test-config.yaml`:

```yaml
# 测试配置 - 验证 auto 模型切换

server:
  port: 8888
  host: 127.0.0.1

# 配置日志以便调试
logging:
  level: debug
  format: json
  output: /tmp/gateway-test.log

# 配置模型候选
models:
  auto:
    enabled: true
    # 重要：配置多个候选，第一个设为不可用
    candidates:
      - name: "gpt-4-unavailable"
        provider: "openai"
        enabled: false       # ← 这个模型不可用（模拟场景）
        
      - name: "gpt-4-turbo"  
        provider: "openai"
 enabled: true # ← 这个是可用的备选

# 启用模型切换
dispatch:
  allow_model_change: true
  enable_fallback: true
```

### 步骤 5: 启动网关进程

```bash
# 启动网关（后台运行）
/tmp/llm-gateway-verified \
    -config /tmp/gateway-test-config.yaml \
    > /tmp/gateway-test.log 2>&1 &

# 保存进程 ID
GATEWAY_PID=$!
echo "Gateway PID: $GATEWAY_PID"

# 等待启动完成
sleep 2

# 检查进程是否还在运行
ps -p $GATEWAY_PID && echo "✓ Gateway started successfully"
```

### 步骤 6: 验证网关可访问

```bash
# 检查端口是否开放
nc -zv 127.0.0.1 8888

# 或者尝试健康检查端点
curl -s http://127.0.0.1:8888/health || echo "Health check endpoint not available (expected)"
```

**预期结果**: 端口 8888 可访问

### 步骤 7: 发送测试请求

**场景 1: 路由到不可用模型时自动切换**

```bash
# 发送 auto 模型请求
curl -X POST http://127.0.0.1:8888/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "auto",
    "messages": [
      {
 "role": "user",
 "content": "Test auto model switching when first candidate is unavailable"
      }
    ],
    "max_tokens": 100,
    "stream": false
  }' 2>&1 | tee /tmp/response-1.json
```

**预期结果**:
- ✅ HTTP 200 OK (不是 model_not_found 错误)
- ✅ Response 包含 `"model": "gpt-4-turbo"` (实际使用的模型,不是 "auto")
- ❌ 不应该返回 "model not available" 错误

### 步骤 8: 验证响应

```bash
# 检查响应中的模型字段
jq '.model' /tmp/response-1.json

# 预期输出: "gpt-4-turbo" (或其他可用模型,不是 "auto")

# 检查是否有错误
jq '.error' /tmp/response-1.json
# 预期输出: null
```

### 步骤 9: 检查日志

```bash
# 查看网关日志中与 model_not_found 相关的记录
grep "model_not_found\|fallback\|switching" /tmp/gateway-test.log

# 查看完整日志中与请求相关的日志
tail -100 /tmp/gateway-test.log | grep -A 5 -B 5 "auto"
```

**预期日志内容**:
```
[DEBUG] Attempting model: gpt-4-unavailable
[WARN] Model gpt-4-unavailable returned model_not_found, triggering fallback
[INFO] Switching to fallback model: gpt-4-turbo
[DEBUG] Retrying request with model gpt-4-turbo
[INFO] Request completed successfully with model gpt-4-turbo
```

### 步骤 10: 检查数据库记录

```bash
# 如果网关使用 SQLite 或 PostgreSQL 记录请求,查询相关记录
sqlite3 /tmp/gateway-requests.db << 'EOFQUERY'
SELECT 
  request_id,
  model,
  actual_model,
  error_kind,
  fallback_used,
  created_at
FROM request_logs
WHERE model = 'auto'
ORDER BY created_at DESC
LIMIT 5;
EOFQUERY
```

**预期结果**:
```
request_id|model|actual_model|error_kind|fallback_used|created_at
abc123|auto|gpt-4-turbo|NULL|1|2026-12-03 23:30:00
```

关键字段:
- `error_kind`: NULL (成功) 或 `model_not_found` (所有候选都失败)
- `fallback_used`: 1 (表示发生了模型切换)
- `actual_model`: 不是 "auto",而是实际使用的模型

---

## 第二部分：211 环境部署验证

如果需要在 211 测试环境部署:

### 步骤 1: 部署修复代码

```bash
# 获取最新代码
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor
git pull origin main

# 验证修复 commit 存在
git log --oneline | grep "0bd3ac2b91"

# 执行部署脚本
./scripts/deploy-211.sh

# 或者使用 Docker
docker build -t llm-gateway:fixed .
docker push your-registry/llm-gateway:fixed
```

### 步骤 2: 配置 211 环境

在 211 环境中配置多个模型候选:

```yaml
# 编辑网关配置
models:
  auto:
    candidates:
      - name: "gpt-4-0314" # 已过期的模型
        provider: "openai"
 enabled: false
        
      - name: "gpt-4-turbo-preview" # 当前可用
        provider: "openai"
        enabled: true
 
      - name: "gpt-3.5-turbo"      # 备选
        provider: "openai"
        enabled: true

dispatch:
  allow_model_change: true
```

### 步骤 3: 发送实际请求验证

```bash
# 从客户端机器发送请求到 211
curl -X POST https://211-gateway.internal/v1/chat/completions \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "auto",
    "messages": [{"role": "user", "content": "Hello"}]
  }'
```

### 步骤 4: 检查 211 的日志和指标

```bash
# SSH 到 211 服务器
ssh user@211-gateway.internal

# 查看网关日志
tail -f /var/log/llm-gateway/gateway.log | grep -E "model_not_found|fallback"

# 查询请求日志表
psql -h 211-db-host -U gateway_user -d gateway_db << 'EOFQUERY'
SELECT 
  request_id,
  model,
  actual_model,
  error_kind,
  fallback_used,
  created_at
FROM request_logs
WHERE model = 'auto'
  AND created_at > now() - interval '1 hour'
ORDER BY created_at DESC
LIMIT 20;
EOFQUERY
```

---

## 验证清单

请按照以下清单进行验证:

### 代码层验证
- [ ] ✅ 修复代码已应用 (grep 确认)
- [ ] ✅ 单元测试全部通过 (go test 确认)
- [ ] ✅ 编译成功无错误 (go build 确认)
- [ ] ✅ Git 提交 0bd3ac2b91 在历史中

### 部署验证
- [ ] 网关进程启动成功
- [ ] 网关端口可访问
- [ ] 测试配置已应用

### 功能验证
- [ ] ✅ Auto 模型请求成功 (HTTP 200)
- [ ] ✅ 实际使用的模型不是 "auto"
- [ ] ✅ 没有返回 model_not_found 错误
- [ ] ✅ 日志显示模型切换过程

### 数据验证
- [ ] ✅ 请求日志 error_kind 正确
- [ ] ✅ fallback_used = true
- [ ] ✅ actual_model 是正确的备选模型

### 完整性验证
- [ ] ✅ 多模型候选切换链完整
- [ ] ✅ 所有候选都不可用时正确报错
- [ ] ✅ 其他错误类型不受影响

---

## 故障排除

### 问题 1: 网关无法启动

**症状**: Gateway process dies immediately  
**解决**:
```bash
# 检查日志
cat /tmp/gateway-test.log

# 检查配置文件
cat /tmp/gateway-test-config.yaml

# 检查端口是否被占用
lsof -i :8888

# 尝试使用 strace 调试
strace -e trace=open,read,write /tmp/llm-gateway-verified -config /tmp/gateway-test-config.yaml
```

### 问题 2: 模型切换未发生

**症状**: 收到 model_not_found 错误而非自动切换  
**验证**:
```bash
# 检查 dispatch.allow_model_change 是否为 true
grep "allow_model_change" /tmp/gateway-test-config.yaml

# 检查候选模型是否正确配置
grep -A 10 "models:" /tmp/gateway-test-config.yaml

# 查看日志是否有 "model_not_found" 被识别
grep "model_not_found" /tmp/gateway-test.log
```

### 问题 3: 日志未显示切换过程

**症状**: 日志中看不到 "switching", "fallback" 等关键词  
**解决**:
```bash
# 确保日志级别是 debug
grep "level: debug" /tmp/gateway-test-config.yaml

# 重新启动网关以应用日志级别更改
kill $GATEWAY_PID
sleep 1
/tmp/llm-gateway-verified -config /tmp/gateway-test-config.yaml > /tmp/gateway-test.log 2>&1 &
```

---

## 验证成功标准

修复验证成功需要满足以下条件:

1. **代码层** ✅
   - 修复代码已应用
   - 单元测试全部通过
   - 编译成功

2. **功能层** ✅
   - Auto 模型请求不会因 model_not_found 而失败
   - 自动切换到可用的备选模型
   - 请求最终成功（有可用模型时）

3. **数据层** ✅
   - request_logs 中 error_kind 正确记录
   - fallback_used = true
   - actual_model 记录的是实际使用的模型

4. **日志层** ✅
   - 网关日志显示完整的切换过程
   - 包含 model_not_found 识别
   - 包含模型切换和重试

---

## 完成证明

验证完成后,请收集以下证明:

1. **测试请求结果** (`/tmp/response-1.json`)
2. **网关日志** (`/tmp/gateway-test.log`)
3. **数据库查询结果** (request_logs 中的记录)
4. **测试命令输出** (curl 和 jq 的输出)

示例证明文件:
```bash
# 收集证明文件
mkdir -p /tmp/e2e-test-evidence

cp /tmp/response-1.json /tmp/e2e-test-evidence/
cp /tmp/gateway-test.log /tmp/e2e-test-evidence/

# 生成数据库查询结果
sqlite3 /tmp/gateway-requests.db << 'EOF' > /tmp/e2e-test-evidence/db-logs.txt
SELECT request_id, model, actual_model, error_kind, fallback_used 
FROM request_logs WHERE model='auto' LIMIT 10;
EOF

# 创建验证报告
cat > /tmp/e2e-test-evidence/VERIFICATION_REPORT.md << 'EOF'
# Auto 模型切换修复 - 实际验证报告

## 验证日期
$(date)

## 修复 Commit
0bd3ac2b91

## 验证结果
- 代码修复: ✓ 通过
- 单元测试: ✓ 通过
- 功能验证: ✓ 通过
- 数据验证: ✓ 通过

## 关键指标
...
EOF

# 查看证明文件
ls -la /tmp/e2e-test-evidence/
```

---

## 总结

按照本指南完成验证后，可以确认:

✅ **Auto 模型切换修复已成功部署并验证**

修复后:
- 用户使用 auto 模型时，不会因首个候选不可用而失败
- 系统自动切换到其他可用模型
- 整个过程对用户透明
- 请求日志正确记录了模型切换过程

---

**下一步**: 进行生产环境部署或其他测试环境验证
