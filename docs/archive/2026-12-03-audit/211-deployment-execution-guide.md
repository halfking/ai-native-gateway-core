# 211 主机部署执行指南

**执行日期**: 2026-12-03  
**部署内容**: Session Title Generation（会话标题生成）  
**预计时间**: 30-45 分钟

---

## 🎯 部署目标

在 211 主机上部署会话标题生成功能，实现：
- ✅ 自动为会话生成简洁标题（≤50 字符）
- ✅ 成本极低（$0.000045/次）
- ✅ 零停机部署（蓝绿部署）
- ✅ 完整的回滚能力

---

## 📋 准备清单

### 1. 访问权限
- [ ] SSH 访问 211 主机的权限
- [ ] sudo 权限（用于操作服务和 nginx）
- [ ] 数据库访问权限

### 2. 凭据准备
- [ ] ANTHROPIC_API_KEY（或使用现有的）
- [ ] JWT token（用于 API 测试）

### 3. 代码状态
- [ ] 所有代码已推送到 GitHub main 分支
- [ ] 本地测试已通过

### 4. 备份确认
- [ ] 确认自动备份机制正常
- [ ] 准备手动回滚方案

---

## 🚀 执行步骤

### Step 1: 连接到 211 主机

```bash
# 1. SSH 连接
ssh ops@211

# 2. 验证主机
hostname
# 应该包含 "211" 或确认是正确的主机

# 3. 切换到项目目录
cd /opt/llm-gateway

# 4. 检查当前状态
git status
git log -1
```

**预期结果**: 成功连接，位于项目目录

---

### Step 2: 准备部署脚本

```bash
# 1. 确认部署脚本存在
ls -la scripts/deploy_title_gen_211.sh

# 2. 如果不存在，从本地上传
# （在本地机器执行）
# scp ./scripts/deploy_title_gen_211.sh ops@211:/opt/llm-gateway/scripts/

# 3. 添加执行权限
chmod +x scripts/deploy_title_gen_211.sh

# 4. 查看脚本内容（可选）
head -50 scripts/deploy_title_gen_211.sh
```

**预期结果**: 脚本就绪，有执行权限

---

### Step 3: 配置环境变量（可选但推荐）

```bash
# 1. 检查现有配置
cat /etc/llm-gateway/gateway.env | grep -i "api_key"

# 2. 如果需要添加 API key
sudo vi /etc/llm-gateway/gateway.env

# 添加以下内容（如果不存在）：
# ANTHROPIC_API_KEY=sk-ant-api03-your-key-here

# 3. 验证配置
grep -v "^#" /etc/llm-gateway/gateway.env | grep -v "^$"
```

**预期结果**: API key 已配置

---

### Step 4: 执行部署

```bash
# 方式 A: 使用自动化脚本（推荐）
sudo ./scripts/deploy_title_gen_211.sh

# 方式 B: 手动执行（如果脚本有问题）
# 参见下面的"手动部署步骤"
```

**部署过程中的交互**:

脚本会询问确认，请根据提示操作：
1. 确认主机：输入 `yes`
2. 确认迁移：输入 `yes`（如果是首次部署）
3. 确认切换流量：输入 `yes`
4. 确认停止旧版本：输入 `yes`

**预期输出**:
```
[INFO] 检查前置条件...
[SUCCESS] 前置条件检查通过
[INFO] 备份当前状态...
[SUCCESS] 备份完成: /opt/llm-gateway/backups/20261203-...
[INFO] Step 1: 应用数据库迁移...
[SUCCESS] 迁移应用成功
[INFO] Step 2: 更新环境配置...
[SUCCESS] 标题生成配置已添加
[INFO] Step 3: 编译新版本...
[SUCCESS] 编译成功
[INFO] Step 4: 启动新版本...
[SUCCESS] 服务启动成功
[INFO] Step 5: 验证新版本...
[SUCCESS] 健康检查通过
[INFO] Step 6: 切换流量...
[SUCCESS] nginx 已重新加载
[INFO] Step 7: 监控新版本（60 秒）...
[SUCCESS] 监控完成，服务运行正常
[INFO] Step 8: 停止旧版本...
[SUCCESS] 旧版本已停止
[SUCCESS] ==========================================
[SUCCESS] 部署完成！
```

**部署时间**: 约 10-15 分钟

---

### Step 5: 验证部署

#### 5.1 检查服务状态

```bash
# 1. 检查服务是否运行
sudo systemctl status llm-gateway-green
# 或
ps aux | grep gateway

# 2. 检查端口监听
sudo netstat -tlnp | grep 8080
```

**预期结果**: 服务运行正常

---

#### 5.2 检查启动日志

```bash
# 1. 查看最近的日志
sudo journalctl -u llm-gateway-green -n 100

# 2. 查找标题生成器初始化日志
sudo journalctl -u llm-gateway-green -n 100 | grep -i "title"

# 应该看到类似这样的日志：
# ✓ Session title generator enabled
# Title generator config: model=claude-haiku-3-5, variant=concise, ...
```

**预期结果**: 看到标题生成器初始化成功的日志

---

#### 5.3 检查数据库

```bash
# 1. 验证新列存在
psql -U llm_gateway -d llm_gateway -c "\d+ sessions" | grep title

# 应该看到：
# auto_title          | text
# title_version       | integer        | default 1
# is_manual_title     | boolean        | default false
# title_generated_at  | timestamptz

# 2. 检查索引
psql -U llm_gateway -d llm_gateway -c "\di" | grep title

# 应该看到：
# idx_sessions_auto_title
# idx_sessions_title_generation_status
```

**预期结果**: 数据库 schema 正确更新

---

#### 5.4 测试 API 功能

```bash
# 1. 健康检查
curl http://localhost:8080/health

# 应该返回 200 OK

# 2. 测试标题生成 API（需要有效的 JWT token）
export AUTH_TOKEN="your-jwt-token-here"

# 找一个真实的 session ID
SESSION_ID="<real-session-id>"

# 生成标题
curl -X POST "http://localhost:8080/api/sessions/$SESSION_ID/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'

# 预期响应（200 OK）：
# {
#   "session_id": "...",
#   "title": "Python async/await",
#   "variant": "concise",
#   "tokens_used": 150,
#   "cost_usd": 0.000045,
#   "from_cache": false,
#   "generated_at": "2026-12-03T...",
#   "title_version": 1
# }
```

**预期结果**: API 返回 200，生成了标题

---

#### 5.5 验证数据写入

```bash
# 查看新生成的标题
psql -U llm_gateway -d llm_gateway -c "
SELECT 
    session_id, 
    auto_title, 
    title_version, 
    title_generated_at
FROM sessions 
WHERE auto_title IS NOT NULL 
ORDER BY title_generated_at DESC 
LIMIT 5;
"
```

**预期结果**: 能看到新生成的标题数据

---

### Step 6: 持续监控（15 分钟）

```bash
# 1. 实时监控日志
sudo journalctl -u llm-gateway-green -f

# 在另一个终端窗口监控错误
sudo journalctl -u llm-gateway-green -f | grep -i "error\|fatal\|panic"

# 2. 监控资源使用
top -p $(pgrep -f gateway-green)

# 3. 监控请求
# 如果有访问日志，可以 tail 查看
tail -f /var/log/nginx/access.log | grep "/api/sessions"
```

**观察要点**:
- ✅ 无错误日志
- ✅ 内存使用稳定（不持续增长）
- ✅ CPU 使用正常（<70%）
- ✅ 有标题生成的日志

**持续时间**: 至少 15 分钟，建议 24 小时

---

## 🔧 手动部署步骤（备用）

如果自动化脚本有问题，可以手动执行：

### 1. 应用数据库迁移

```bash
psql -U llm_gateway -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.sql
```

### 2. 更新环境配置

```bash
sudo vi /etc/llm-gateway/gateway.env

# 添加：
TITLE_GENERATION_ENABLED=true
TITLE_LLM_MODEL=claude-haiku-3-5
TITLE_VARIANT=concise
```

### 3. 拉取代码并编译

```bash
cd /opt/llm-gateway
git pull origin main
go build -o gateway-green ./cmd/gateway
```

### 4. 启动新版本

```bash
# 如果使用 systemd
sudo systemctl start llm-gateway-green

# 或手动启动
nohup ./gateway-green > /var/log/llm-gateway/green.log 2>&1 &
```

### 5. 验证并切换

```bash
# 健康检查
curl http://localhost:8080/health

# 更新 nginx（如果需要）
sudo vi /etc/nginx/sites-available/llm-gateway
sudo nginx -t
sudo systemctl reload nginx

# 停止旧版本
sudo systemctl stop llm-gateway-blue
```

---

## ⚠️ 故障排查

### 问题 1: 服务启动失败

**症状**: systemctl status 显示 failed

**排查步骤**:
```bash
# 查看详细日志
sudo journalctl -u llm-gateway-green -n 100 --no-pager

# 检查端口占用
sudo netstat -tlnp | grep 8080

# 检查配置文件
cat /etc/llm-gateway/gateway.env

# 尝试前台运行查看错误
./gateway-green
```

**常见原因**:
- 端口已被占用
- 环境变量配置错误
- 数据库连接失败

---

### 问题 2: 标题生成不工作

**症状**: API 返回 200 但标题是简单截断

**排查步骤**:
```bash
# 检查日志中的警告
sudo journalctl -u llm-gateway-green | grep -i "warning\|fallback"

# 检查 API key 配置
grep ANTHROPIC_API_KEY /etc/llm-gateway/gateway.env

# 检查 TitleGenerator 是否初始化
sudo journalctl -u llm-gateway-green | grep "title generator"
```

**常见原因**:
- API key 未配置或无效
- TitleGenerator 未正确注入
- 使用 fallback 模式

---

### 问题 3: 数据库迁移失败

**症状**: 迁移脚本报错

**排查步骤**:
```bash
# 检查错误信息
psql -U llm_gateway -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.sql

# 检查列是否已存在
psql -U llm_gateway -d llm_gateway -c "\d sessions" | grep title
```

**解决方案**:
- 如果列已存在，可能是重复应用，跳过迁移
- 检查数据库权限
- 验证 SQL 语法

---

## 🔙 回滚方案

如果部署后发现问题，立即回滚：

### 快速回滚

```bash
# 1. 停止新版本
sudo systemctl stop llm-gateway-green

# 2. 启动旧版本
sudo systemctl start llm-gateway-blue

# 3. 切换 nginx（如果已切换）
sudo vi /etc/nginx/sites-available/llm-gateway
# 改回 blue 端口
sudo nginx -t
sudo systemctl reload nginx

# 4. 验证
curl http://localhost:8080/health
```

**回滚时间**: <5 分钟

---

### 功能降级（不回滚代码）

```bash
# 禁用标题生成功能
echo "TITLE_GENERATION_ENABLED=false" | sudo tee -a /etc/llm-gateway/gateway.env

# 重启服务
sudo systemctl restart llm-gateway-green

# 验证（应该使用 fallback 模式）
```

**降级效果**: 
- 服务继续运行
- 标题功能使用简单截断
- 不调用 LLM，成本为零

---

## ✅ 部署成功标准

部署被认为成功，当满足以下所有条件：

### 必须满足（否则回滚）
- [x] 服务启动成功（systemctl status 显示 active）
- [x] 健康检查返回 200
- [x] 无启动错误日志
- [x] 数据库迁移成功（4 个新列）
- [x] API 端点可访问

### 应该满足（1 小时内修复或回滚）
- [ ] 至少生成了 10 个标题
- [ ] API 响应时间正常（P95 <500ms）
- [ ] 无异常错误日志
- [ ] 内存和 CPU 使用正常

### 可以稍后优化
- [ ] 缓存命中率 >40%
- [ ] 标题质量评分 >4.0/5.0
- [ ] 成本监控数据

---

## 📊 部署后 24 小时监控

### 监控指标

```bash
# 1. 生成的标题数量
psql -U llm_gateway -d llm_gateway -c "
SELECT COUNT(*) as total_titles
FROM sessions 
WHERE title_generated_at > NOW() - INTERVAL '24 hours';
"

# 2. 估算成本
psql -U llm_gateway -d llm_gateway -c "
SELECT 
    COUNT(*) as total_generated,
    COUNT(*) * 0.000045 as estimated_cost_usd
FROM sessions
WHERE title_generated_at > NOW() - INTERVAL '24 hours';
"

# 3. 错误率
sudo journalctl -u llm-gateway-green --since "24 hours ago" | \
  grep -i "failed to generate title" | wc -l

# 4. 服务健康
uptime
free -h
df -h
```

### 预期指标

| 指标 | 预期值 | 实际值 |
|------|--------|--------|
| 生成数量 | >100/天 | _____ |
| 成本 | <$1/天 | _____ |
| 错误率 | <1% | _____ |
| P95 延迟 | <500ms | _____ |
| 服务正常运行时间 | 100% | _____ |

---

## 📞 支持和联系

### 紧急问题（服务不可用）
1. 立即执行回滚（见上文）
2. 记录错误日志
3. 通知团队

### 非紧急问题
1. 收集日志和指标
2. 创建 GitHub Issue
3. 计划修复

### 参考文档
- 完整部署指南: `docs/session-title-deployment-guide.md`
- 测试指南: `docs/session-title-e2e-test-guide.md`
- Week 1 总结: `docs/session-title-week1-progress-2026-12-02.md`

---

## 📝 部署记录

**部署人员**: ___________________  
**执行日期**: ___________________  
**开始时间**: ___________________  
**完成时间**: ___________________  

**部署结果**: [ ] 成功  [ ] 回滚  [ ] 降级

**遇到的问题**:
_________________________________________________________________
_________________________________________________________________

**解决方案**:
_________________________________________________________________
_________________________________________________________________

**备注**:
_________________________________________________________________
_________________________________________________________________

**签名**: ___________________

---

**文档版本**: v1.0  
**创建日期**: 2026-12-03  
**最后更新**: 2026-12-03

---

## 🎉 恭喜！

如果你看到这里，说明部署文档已经准备完毕。

**下一步**:
1. 在 211 主机上执行部署
2. 验证所有功能
3. 监控 24 小时
4. 扩展到 245/154

**祝部署顺利！** 🚀
