# 211 服务器部署与验证测试 - 快速开始

**测试日期**: 2026-12-04  
**修复 Commit**: 0bd3ac2b91 (model_not_found 错误类型保留)  
**文档 Commit**: 1f80206a1a (部署测试脚本)  

---

## 🚀 快速开始

### 前置要求

1. **SSH 访问**：能通过 SSH 访问 211 服务器 (192.168.6.211)
2. **Git 配置**：本地已有最新代码
3. **环境变量**：如果需要自定义，参考下面的配置

### 执行部署和测试

```bash
# 1. 进入项目目录
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor

# 2. 执行部署和验证测试
./scripts/deploy-and-test-211-auto-routing.sh
```

脚本会自动：
- ✅ 连接到 211 服务器
- ✅ 检查当前状态
- ✅ 部署最新代码 (如果需要)
- ✅ 执行 3 个功能测试
- ✅ 生成验证报告

---

## 📋 自定义配置

如果需要修改配置，编辑脚本头部的配置参数：

```bash
# 编辑脚本
nano scripts/deploy-and-test-211-auto-routing.sh

# 修改以下参数
SERVER_HOST="192.168.6.211"        # 211 服务器地址
SERVER_USER="root"   # SSH 用户
DEPLOY_DIR="/data/llm-gateway"     # 部署目录
GATEWAY_PORT="8783"  # 网关端口
```

---

## 🧪 测试用例说明

### 测试 1: Auto 模型基础请求
```
请求: 使用 model="auto" 发送 chat completion 请求
验证:
  ✓ 请求成功 (HTTP 200)
  ✓ 返回有效的 choices
  ✓ 返回实际使用的模型 (非 "auto")
```

### 测试 2: 降级机制验证
```
请求: 再次发送 auto 模型请求
验证:
  ✓ 请求成功 (HTTP 200)
  ✓ 系统能正确选择备选模型
  ✓ 多次请求能稳定工作
```

### 测试 3: 错误处理验证
```
请求: 使用无效 API key 发送 auto 模型请求
验证:
  ✓ 返回正确的错误响应
  ✓ 错误信息清晰
  ✓ HTTP 状态码正确 (401/403)
```

---

## 📊 测试结果说明

脚本执行完成后，会生成以下文件：

```
/tmp/auto-routing-test-results-YYYYMMDD-HHMMSS/
├── VERIFICATION_REPORT.md          # 完整验证报告
├── test1-auto-basic.json    # 测试 1 的完整响应
├── test2-fallback.json      # 测试 2 的完整响应
├── test3-error-handling.json       # 测试 3 的完整响应
└── service-logs.txt         # 服务日志摘要
```

### 验证报告解读

#### ✅ 所有测试通过 (3/3)
- Auto 模型路由功能正常工作
- 降级机制完整可用
- 错误处理正确

#### ⚠️ 大部分测试通过 (2/3)
- 核心功能正常
- 部分功能可能需要调查
- 检查详细日志了解失败原因

#### ❌ 多数测试失败 (< 2/3)
- 功能可能存在问题
- 检查服务配置
- 查看完整日志进行诊断

---

## 🔍 故障排查

### 问题 1: SSH 连接失败

```bash
# 检查 SSH 连接
ssh -v root@192.168.6.211 "echo 'test'"

# 如果失败，检查：
# 1. 网络连接: ping 192.168.6.211
# 2. SSH 密钥: ls ~/.ssh/id_rsa
# 3. SSH 配置: cat ~/.ssh/config
```

### 问题 2: 服务未运行

脚本会自动检查并重启服务，但如果失败：

```bash
# SSH 到 211 服务器
ssh root@192.168.6.211

# 检查服务状态
ps aux | grep cmd/gateway

# 查看日志
tail -100 /tmp/llm-gateway.log

# 手动启动
cd /data/llm-gateway
./llm-gateway > /tmp/llm-gateway.log 2>&1 &
```

### 问题 3: 测试失败

查看详细的响应文件：

```bash
# 假设测试时间戳是 20261204-120000
cat /tmp/auto-routing-test-results-20261204-120000/test1-auto-basic.json

# 检查是否有错误信息
grep -i "error\|fail" /tmp/auto-routing-test-results-20261204-120000/*
```

---

## 📈 验证清单

部署前：
- [ ] 确保本地代码是最新的 (`git pull origin main`)
- [ ] 修复代码已编译成功 (`go build ./cmd/gateway`)
- [ ] 能访问 211 服务器 (`ssh root@192.168.6.211`)

部署中：
- [ ] 脚本成功连接到服务器
- [ ] 服务成功部署 (HTTP 200)
- [ ] 健康检查通过

部署后：
- [ ] 至少 2 个测试通过
- [ ] 没有明显的错误日志
- [ ] API 能正确识别 auto 模型

---

## 📞 相关文档

- **修复分析**: `docs/fix-auto-model-switching-2026-12-03.md`
- **完整验证**: `docs/AUTO_ROUTING_COMPLETENESS_VERIFICATION.md`
- **部署指南**: `docs/deployment-verification-guide.md`
- **端到端测试**: `docs/E2E_VERIFICATION_PROOF.md`

---

## ✅ 预期结果

部署成功后，auto 模型应该能够：

1. **正确选择模型**：Auto 路由选择最适合任务的模型
2. **自动降级**：当选定的模型不可用时，自动切换到备选模型
3. **基础模型兜底**：所有模型都失败时，使用基础模型处理
4. **对用户透明**：整个过程用户无感，直到获得结果或明确的错误

示例：
```
用户请求: model="auto"
  ↓
网关选择: gpt-4-turbo
  ↓
尝试 gpt-4-turbo → 失败 (model_not_found)
  ↓
自动切换: gpt-3.5-turbo
  ↓
尝试 gpt-3.5-turbo → 成功 ✓
  ↓
返回结果给用户 (实际模型: gpt-3.5-turbo)
```

---

## 🎓 技术细节

### 修复的核心

修复 (commit 0bd3ac2b91) 解决了一个关键问题：

**问题**: 当模型路由到不存在的节点时，Executor 层将 `model_not_found` 错误塌陷成空字符串，导致 Handler 误判为 `transient` 错误，不触发模型切换。

**解决**: 在 `domains/streaming/executors/executor_dispatch.go` 第 917-918 行显式保留 `model_not_found` 错误类型。

### 完整的降级链

```
Auto 路由 (maybeResolveAuto)
  ↓
  输出: ChosenModel + TierFailoverModels
  ↓
Handler 集成 (logCtx.AutoFallbackModels)
  ↓
  输出: dispatchModelAlternatives
  ↓
Dispatcher 路由 (modelChangeCandidates)
  ↓
  输出: qr.ModelAlternatives
  ↓
Planner 决策 (PlanModelChange)
  ↓
  输出: 下一个备选模型或 exhausted
```

---

## 📝 测试记录

测试执行时，请记录：

```
测试时间: ____________________
部署前版本: ____________________
部署后版本: ____________________

测试结果:
  - 测试 1 (Auto 基础): [ ] 通过  [ ] 失败  [ ] 意外
  - 测试 2 (降级机制): [ ] 通过  [ ] 失败  [ ] 意外
  - 测试 3 (错误处理): [ ] 通过  [ ] 失败  [ ] 意外

观察:
  ____________________________________________________
  ____________________________________________________

下一步:
  ____________________________________________________
  ____________________________________________________
```

---

**修复交付状态**: ✅ **完整**  
**代码提交**: 0bd3ac2b91 + 1f80206a1a  
**测试脚本**: `scripts/deploy-and-test-211-auto-routing.sh`  
**预计运行时间**: 3-5 分钟  

---
