# 211 服务器部署测试执行指南

**准备时间**: 2026-12-04  
**执行者**: 运维团队  
**预期完成时间**: 3-5 分钟  

---

## 📋 执行前准备

### ✅ 检查项

```bash
# 1. 确保本地代码是最新的
cd /path/to/llm-gateway-go-cursor
git pull origin main
git log -1 --oneline
# 应该显示最新的提交

# 2. 确保脚本存在且可执行
ls -la scripts/deploy-and-test-211-auto-routing.sh
# 应该显示 -rwxr-xr-x 权限

# 3. 验证 SSH 连接到 211
ssh -o ConnectTimeout=5 root@192.168.6.211 "echo '✓ SSH 连接正常'"
# 应该返回 ✓ SSH 连接正常

# 4. 准备 API key
# 在 211 服务器上获取有效的 API key
ssh root@192.168.6.211 "
  psql -h localhost -U gateway_user -d gateway -t -c \
    \"SELECT api_key FROM api_keys WHERE is_active = true LIMIT 1;\"
"
# 记录返回的 api_key，稍后会用到
```

---

## 🚀 执行部署测试

### 方法 1: 自动执行 (推荐)

```bash
# 一键执行完整的部署和验证
./scripts/deploy-and-test-211-auto-routing.sh
```

脚本会自动处理所有步骤，最后生成验证报告。

### 方法 2: 手动执行 (调试用)

如果需要分步执行或调试，参考以下步骤：

#### 步骤 1: SSH 连接到 211

```bash
ssh root@192.168.6.211
```

#### 步骤 2: 检查当前状态

```bash
# 检查服务是否运行
pgrep -f 'cmd/gateway'
# 应该返回进程 ID

# 检查端口监听
netstat -tlnp | grep 8783
# 或
ss -tlnp | grep 8783
# 应该显示监听状态

# 检查当前 commit
cd /data/llm-gateway
git rev-parse HEAD
```

#### 步骤 3: 部署最新代码

```bash
cd /data/llm-gateway

# 拉取最新
git fetch origin
git checkout origin/main

# 编译
go build -o llm-gateway ./cmd/gateway

# 重启服务
pkill -f 'cmd/gateway' || true
sleep 2

# 启动新服务
nohup ./llm-gateway > /tmp/llm-gateway.log 2>&1 &

# 等待启动
sleep 5

# 验证启动
pgrep -f 'cmd/gateway'
# 应该返回新的进程 ID
```

#### 步骤 4: 健康检查

```bash
# 等待服务完全启动
sleep 3

# 执行健康检查
curl -s -o /dev/null -w '%{http_code}' http://localhost:8783/health
# 应该返回 200
```

#### 步骤 5: 测试 Auto 模型

```bash
# 获取一个有效的 API key (如果还没有)
API_KEY=$(psql -h localhost -U gateway_user -d gateway -t -c \
  "SELECT api_key FROM api_keys WHERE is_active = true LIMIT 1;" | tr -d ' ')

echo "使用 API key: ${API_KEY:0:20}..."

# 测试 1: Auto 基础请求
echo "测试 1: Auto 模型基础请求"
curl -s -X POST http://localhost:8783/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer ${API_KEY}" \
  -d '{
    "model": "auto",
    "messages": [{"role": "user", "content": "Hello, test auto routing"}],
    "max_tokens": 10
  }' | jq '.' > /tmp/test1-auto-basic.json

# 检查结果
if grep -q '"choices"' /tmp/test1-auto-basic.json; then
  echo "✓ 测试 1 通过"
  grep -o '"model":"[^"]*"' /tmp/test1-auto-basic.json | head -1
else
  echo "✗ 测试 1 失败"
  cat /tmp/test1-auto-basic.json
fi

# 测试 2: 再次请求验证降级
echo "测试 2: 降级机制验证"
curl -s -X POST http://localhost:8783/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer ${API_KEY}" \
  -d '{
    "model": "auto",
    "messages": [{"role": "user", "content": "Test fallback mechanism"}],
    "max_tokens": 10
  }' | jq '.' > /tmp/test2-fallback.json

if grep -q '"choices"' /tmp/test2-fallback.json; then
  echo "✓ 测试 2 通过"
else
  echo "✗ 测试 2 失败"
  cat /tmp/test2-fallback.json
fi

# 测试 3: 错误处理
echo "测试 3: 错误处理验证"
curl -s -X POST http://localhost:8783/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer invalid-key" \
  -d '{
    "model": "auto",
    "messages": [{"role": "user", "content": "Test error handling"}],
    "max_tokens": 10
  }' | jq '.' > /tmp/test3-error-handling.json

if grep -q '"error"' /tmp/test3-error-handling.json; then
  echo "✓ 测试 3 通过"
else
  echo "⚠  测试 3 意外结果"
  cat /tmp/test3-error-handling.json
fi
```

#### 步骤 6: 检查日志

```bash
# 查看最近的日志
tail -50 /tmp/llm-gateway.log

# 查找 auto/fallback/model_switch 相关日志
grep -i 'auto\|fallback\|model.*switch\|dispatcher' /tmp/llm-gateway.log | tail -20
```

---

## 📊 测试结果解读

### ✅ 预期的成功结果

```json
{
  "choices": [
    {
      "message": {
        "role": "assistant",
        "content": "..."
      },
      "index": 0
    }
  ],
  "model": "gpt-4-turbo",  // 注意: 不是 "auto"
  "usage": {
    "prompt_tokens": 10,
    "completion_tokens": 5,
    "total_tokens": 15
  }
}
```

**关键点**:
- ✅ `choices` 字段存在且不为空
- ✅ `model` 字段显示实际模型 (非 "auto")
- ✅ `usage` 字段显示消耗的 token

### ⚠️ 可能的失败结果

如果看到以下结果，说明可能存在问题：

```json
{
  "error": {
    "message": "当前使用的模型已不可用...",
    "type": "invalid_request_error",
    "code": "model_not_found"
  }
}
```

**可能原因**:
- 修复未正确部署
- 配置未更新
- 服务需要重启

**解决方案**:
1. 检查 commit: `git log -1 --oneline` 应该包含修复
2. 重新编译: `go build -o llm-gateway ./cmd/gateway`
3. 重启服务: `pkill -f cmd/gateway; sleep 2; nohup ./llm-gateway > /tmp/llm-gateway.log 2>&1 &`
4. 再次测试

---

## 📈 生成测试报告

### 自动生成 (推荐)

脚本会自动生成报告：

```bash
# 报告位置
/tmp/auto-routing-test-results-YYYYMMDD-HHMMSS/VERIFICATION_REPORT.md

# 查看报告
cat /tmp/auto-routing-test-results-YYYYMMDD-HHMMSS/VERIFICATION_REPORT.md
```

### 手动生成

如果需要自定义报告，参考以下模板：

```markdown
# 211 服务器 Auto 模型路由验证报告

**测试时间**: $(date '+%Y-%m-%d %H:%M:%S')
**服务器**: 192.168.6.211
**部署版本**: $(git rev-parse HEAD)

## 测试结果

### 测试 1: Auto 模型基础请求
- 状态: $([ -f /tmp/test1-auto-basic.json ] && grep -q '"choices"' /tmp/test1-auto-basic.json && echo "✅ 通过" || echo "⚠️  失败")
- 实际模型: $(grep -o '"model":"[^"]*"' /tmp/test1-auto-basic.json | cut -d'"' -f4)

### 测试 2: 降级机制验证
- 状态: $([ -f /tmp/test2-fallback.json ] && grep -q '"choices"' /tmp/test2-fallback.json && echo "✅ 通过" || echo "⚠️  失败")

### 测试 3: 错误处理验证
- 状态: $([ -f /tmp/test3-error-handling.json ] && grep -q '"error"' /tmp/test3-error-handling.json && echo "✅ 通过" || echo "⚠️  意外")

## 结论

[根据测试结果填写]
```

---

## 🔍 故障排查

### 问题 1: 服务启动失败

```bash
# 检查编译错误
go build -o llm-gateway ./cmd/gateway 2>&1

# 查看运行日志
tail -100 /tmp/llm-gateway.log

# 检查依赖
go mod verify
```

### 问题 2: 连接被拒绝

```bash
# 检查端口
netstat -tlnp | grep 8783

# 检查防火墙
iptables -L -n | grep 8783

# 重新启动服务
pkill -9 -f cmd/gateway
sleep 2
nohup ./llm-gateway > /tmp/llm-gateway.log 2>&1 &
sleep 5
curl http://localhost:8783/health
```

### 问题 3: API 请求失败

```bash
# 检查 API key
psql -h localhost -U gateway_user -d gateway \
  -c "SELECT * FROM api_keys WHERE is_active = true LIMIT 1;"

# 检查网关日志中的错误
grep -i 'error\|fail' /tmp/llm-gateway.log | tail -20

# 重新测试
curl -v http://localhost:8783/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer [YOUR_API_KEY]" \
  -d '{"model":"auto","messages":[{"role":"user","content":"test"}],"max_tokens":10}'
```

---

## 📝 执行记录模板

在进行实际测试时，请记录以下信息：

```
测试日期: ______________
执行人: ______________

部署信息:
  - 部署前版本: ______________
  - 部署后版本: ______________
  - 部署耗时: ______________

测试结果:
  □ 测试 1 (Auto 基础): 通过 / 失败 / 意外
  □ 测试 2 (降级机制): 通过 / 失败 / 意外
  □ 测试 3 (错误处理): 通过 / 失败 / 意外

观察:
  _________________________________________________
  _________________________________________________
  _________________________________________________

异常情况:
  _________________________________________________
  _________________________________________________

建议:
  _________________________________________________
  _________________________________________________
```

---

## ✅ 验收标准

部署验收标准：

| 条件 | 要求 | 检查项 |
|------|------|--------|
| 编译 | ✅ 成功 | `go build` 无错误 |
| 启动 | ✅ 成功 | 进程存在且端口监听 |
| 健康检查 | ✅ 200 | `/health` 返回 HTTP 200 |
| 测试 1 | ✅ 通过 | 返回有效的 choices 和实际模型 |
| 测试 2 | ✅ 通过 | 降级机制正常工作 |
| 测试 3 | ✅ 通过 | 错误处理正确 |

**总体验收**: 至少 5/6 条件通过 ✅

---

## 📞 支持和文档

如有问题，参考以下文档：

- **快速开始**: `docs/DEPLOYMENT_QUICKSTART.md`
- **完整验证**: `docs/AUTO_ROUTING_COMPLETENESS_VERIFICATION.md`
- **技术细节**: `docs/fix-auto-model-switching-2026-12-03.md`
- **部署脚本**: `scripts/deploy-and-test-211-auto-routing.sh` (可查看源码)

---

**修复 Commit**: 0bd3ac2b91  
**测试脚本**: 1f80206a1a  
**此指南**: 8c2529c726  
**状态**: ✅ 准备就绪  
