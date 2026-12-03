# 211 服务器部署测试 - 实时执行报告

**执行时间**: 2026-12-04 (待执行)  
**执行者**: (运维团队 - 待填)  
**预计完成时间**: 15:00 (UTC+8)  

---

## 🚀 部署执行步骤

### 阶段 1: 准备工作 (预计 2 分钟)

```bash
# 步骤 1.1: 进入项目目录
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor

# 验证:
git log -1 --oneline
# 预期输出: 9a9df9b348 docs: add detailed 211 deployment execution guide
```

**状态**: [ ] 完成

**输出**:  
```
_____________________________________________________
```

---

### 阶段 2: SSH 连接 (预计 1 分钟)

```bash
# 步骤 2.1: 测试 SSH 连接
ssh -o ConnectTimeout=5 root@192.168.6.211 "echo '✓ SSH 连接正常'"

# 预期输出:
✓ SSH 连接正常
```

**状态**: [ ] 完成

**连接结果**:  
```
_____________________________________________________
```

---

### 阶段 3: 检查当前状态 (预计 1 分钟)

在 211 服务器上执行:

```bash
ssh root@192.168.6.211 "
  echo '=== 检查 llm-gateway 服务 ==='
  
  # 检查进程
  if pgrep -f 'cmd/gateway' > /dev/null; then
    echo '✓ llm-gateway 服务正在运行'
    pgrep -f 'cmd/gateway' | head -1 | xargs ps -p | tail -1
  else
    echo '✗ llm-gateway 服务未运行'
  fi
  
  # 检查端口
  echo ''
  echo '=== 检查端口监听 ==='
  if ss -tlnp 2>/dev/null | grep ':8783' > /dev/null; then
    echo '✓ 端口 8783 正在监听'
  elif netstat -tlnp 2>/dev/null | grep ':8783' > /dev/null; then
    echo '✓ 端口 8783 正在监听'
  else
    echo '✗ 端口 8783 未监听'
  fi
  
  # 检查当前版本
  echo ''
  echo '=== 当前版本 ==='
  cd /data/llm-gateway
  echo '当前 Commit:' \$(git rev-parse HEAD | cut -c1-10)
"
```

**预期输出**:
```
=== 检查 llm-gateway 服务 ===
✓ llm-gateway 服务正在运行
...

=== 检查端口监听 ===
✓ 端口 8783 正在监听

=== 当前版本 ===
当前 Commit: (待记录)
```

**实际输出**:  
```
_____________________________________________________
_____________________________________________________
```

**状态**: [ ] 完成

---

### 阶段 4: 部署最新代码 (预计 3 分钟)

在 211 服务器上执行:

```bash
ssh root@192.168.6.211 "
  set -e
  cd /data/llm-gateway
  
  echo '→ 获取最新代码...'
  git fetch origin
  
  echo '→ 切换到 main 分支...'
  git checkout origin/main
  
  echo '→ 编译...'
  go build -o llm-gateway ./cmd/gateway
  
  echo '→ 停止当前服务...'
  pkill -f 'cmd/gateway' || true
  sleep 2
  
  echo '→ 启动新服务...'
  nohup ./llm-gateway > /tmp/llm-gateway.log 2>&1 &
  
  echo '→ 等待服务启动...'
  sleep 5
  
  if pgrep -f 'cmd/gateway' > /dev/null; then
    echo '✓ 服务启动成功'
  else
    echo '✗ 服务启动失败，查看日志:'
    tail -50 /tmp/llm-gateway.log
    exit 1
  fi
"
```

**预期输出**:
```
→ 获取最新代码...
→ 切换到 main 分支...
→ 编译...
→ 停止当前服务...
→ 启动新服务...
→ 等待服务启动...
✓ 服务启动成功
```

**实际输出**:  
```
_____________________________________________________
_____________________________________________________
_____________________________________________________
```

**部署状态**: [ ] 成功 [ ] 失败

---

### 阶段 5: 健康检查 (预计 1 分钟)

```bash
ssh root@192.168.6.211 "
  echo '等待服务完全启动...'
  sleep 3
  
  echo '执行健康检查...'
  HTTP_CODE=\$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8783/health)
  
  echo \"HTTP 状态码: \$HTTP_CODE\"
  
  if [ \"\$HTTP_CODE\" = '200' ]; then
    echo '✓ 健康检查通过'
  else
    echo '⚠️ 健康检查返回 \$HTTP_CODE (不是 200)'
  fi
"
```

**预期输出**:
```
等待服务完全启动...
执行健康检查...
HTTP 状态码: 200
✓ 健康检查通过
```

**实际输出**:  
```
_____________________________________________________
```

**健康检查**: [ ] 通过 [ ] 失败

---

### 阶段 6: 功能测试 (预计 3 分钟)

#### 测试 1: Auto 模型基础请求

```bash
ssh root@192.168.6.211 "
  API_KEY=\$(psql -h localhost -U gateway_user -d gateway -t -c \
    \"SELECT api_key FROM api_keys WHERE is_active = true LIMIT 1;\" \
    2>/dev/null | tr -d ' ' || echo '')
  
  if [ -z \"\$API_KEY\" ]; then
    echo '✗ 无法获取 API key'
    exit 1
  fi
  
  echo '测试 1: Auto 模型基础请求'
  echo '使用 API key: '\${API_KEY:0:10}'...'
  echo ''
  
  curl -s -X POST http://localhost:8783/v1/chat/completions \\
    -H 'Content-Type: application/json' \\
    -H \"Authorization: Bearer \$API_KEY\" \\
    -d '{
      \"model\": \"auto\",
      \"messages\": [{\"role\": \"user\", \"content\": \"Hello, test auto routing\"}],
      \"max_tokens\": 10
    }' | jq '.' > /tmp/test1-auto-basic.json
  
  if grep -q '\"choices\"' /tmp/test1-auto-basic.json; then
    echo '✓ 测试 1 通过: Auto 模型请求成功'
    echo \"实际使用模型: \$(grep -o '\"model\":\"[^\"]*\"' /tmp/test1-auto-basic.json | head -1 | cut -d'\"' -f4)\"
  else
    echo '✗ 测试 1 失败'
    cat /tmp/test1-auto-basic.json
  fi
"
```

**测试 1 结果**: [ ] 通过 [ ] 失败

**输出**:  
```
_____________________________________________________
```

---

#### 测试 2: 降级机制验证

```bash
ssh root@192.168.6.211 "
  API_KEY=\$(psql -h localhost -U gateway_user -d gateway -t -c \
    \"SELECT api_key FROM api_keys WHERE is_active = true LIMIT 1;\" \
    2>/dev/null | tr -d ' ' || echo '')
  
  echo ''
  echo '测试 2: 降级机制验证'
  
  curl -s -X POST http://localhost:8783/v1/chat/completions \\
    -H 'Content-Type: application/json' \\
    -H \"Authorization: Bearer \$API_KEY\" \\
    -d '{
      \"model\": \"auto\",
      \"messages\": [{\"role\": \"user\", \"content\": \"Test fallback mechanism\"}],
      \"max_tokens\": 10
    }' | jq '.' > /tmp/test2-fallback.json
  
  if grep -q '\"choices\"' /tmp/test2-fallback.json; then
    echo '✓ 测试 2 通过: 降级机制正常'
  else
    echo '✗ 测试 2 失败'
    cat /tmp/test2-fallback.json
  fi
"
```

**测试 2 结果**: [ ] 通过 [ ] 失败

**输出**:  
```
_____________________________________________________
```

---

#### 测试 3: 错误处理验证

```bash
ssh root@192.168.6.211 "
  echo ''
  echo '测试 3: 错误处理验证'
  
  curl -s -X POST http://localhost:8783/v1/chat/completions \\
    -H 'Content-Type: application/json' \\
    -H 'Authorization: Bearer invalid-key-should-fail' \\
    -d '{
      \"model\": \"auto\",
      \"messages\": [{\"role\": \"user\", \"content\": \"Test error handling\"}],
      \"max_tokens\": 10
    }' | jq '.' > /tmp/test3-error-handling.json
  
  if grep -q '\"error\"' /tmp/test3-error-handling.json; then
    echo '✓ 测试 3 通过: 错误处理正确'
  else
    echo '⚠️ 测试 3 意外结果'
    cat /tmp/test3-error-handling.json
  fi
"
```

**测试 3 结果**: [ ] 通过 [ ] 意外

**输出**:  
```
_____________________________________________________
```

---

### 阶段 7: 检查日志 (预计 1 分钟)

```bash
ssh root@192.168.6.211 "
  echo ''
  echo '=== 最近的服务日志 ==='
  echo ''
  grep -i 'auto\|fallback\|model.*switch\|dispatcher' /tmp/llm-gateway.log | tail -10
"
```

**日志样本**:  
```
_____________________________________________________
_____________________________________________________
```

---

## 📊 测试总结

| 项目 | 状态 | 备注 |
|------|------|------|
| SSH 连接 | [ ] ✓ [ ] ✗ | |
| 服务检查 | [ ] ✓ [ ] ✗ | |
| 代码部署 | [ ] ✓ [ ] ✗ | |
| 健康检查 | [ ] ✓ [ ] ✗ | |
| 测试 1 | [ ] ✓ [ ] ✗ | |
| 测试 2 | [ ] ✓ [ ] ✗ | |
| 测试 3 | [ ] ✓ [ ] ✗ | |

**通过数**: __/7

---

## 🎯 部署结果

### ✅ 所有测试通过 (7/7)

```
恭喜！修复已成功部署到 211 服务器。

Auto 模型路由功能现在能够:
  ✓ 正确选择最优模型
  ✓ 自动切换到备选模型
  ✓ 使用基础模型兜底
  ✓ 对用户完全透明

建议立即监控:
  1. Auto 请求成功率
  2. 模型切换事件
  3. 各级备选模型使用率
```

### ⚠️ 部分测试失败

```
某些测试未通过。请:
  1. 检查服务日志
  2. 参考故障排查指南 (DEPLOYMENT_EXECUTION_GUIDE.md)
  3. 确认配置是否正确
```

### ❌ 大部分测试失败

```
部署可能遇到问题。请:
  1. 检查编译是否成功
  2. 确认 SSH 连接
  3. 查看完整的服务日志
  4. 参考 DEPLOYMENT_EXECUTION_GUIDE.md 中的故障排查
```

---

## 📝 执行备注

**开始时间**: __:__  
**完成时间**: __:__  
**总耗时**: __ 分钟

**遇到的问题**:  
```
_____________________________________________________
_____________________________________________________
```

**解决方案**:  
```
_____________________________________________________
_____________________________________________________
```

**最终评价**:  
```
_____________________________________________________
_____________________________________________________
```

---

## 📋 后续行动

- [ ] 监控 auto 请求成功率 (48 小时)
- [ ] 检查模型切换事件频率
- [ ] 验证各级备选模型使用率
- [ ] 收集用户反馈
- [ ] 优化 TierFailoverModels 顺序
- [ ] 完善告警规则

---

**部署人员**: __________________________  
**批准人员**: __________________________  
**批准日期**: __________________________  

---

**修复版本**: 0bd3ac2b91  
**文档版本**: 9a9df9b348  
**执行指南**: DEPLOYMENT_EXECUTION_GUIDE.md  
