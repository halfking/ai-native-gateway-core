# Session Title Generation 部署检查清单

**快速参考**  
**版本**: v1.0  
**创建日期**: 2026-12-03

---

## 📋 部署前检查

### 代码准备
- [ ] 所有代码已合并到 main 分支
- [ ] 本地编译成功：`go build ./cmd/gateway`
- [ ] 单元测试全部通过：`go test ./...` (45/45 ✅)
- [ ] 端到端测试脚本准备就绪

### 数据库准备
- [ ] 迁移文件已审查：`1013_session_title_fields.sql`
- [ ] Down 迁移已准备：`1013_session_title_fields.down.sql`
- [ ] 在测试环境成功应用迁移
- [ ] 迁移回滚已测试

### 环境配置
- [ ] `ANTHROPIC_API_KEY` 或 `TITLE_LLM_API_KEY` 已设置
- [ ] `TITLE_GENERATION_ENABLED` 配置确认（默认 true）
- [ ] `TITLE_LLM_MODEL` 配置确认（默认 claude-haiku-3-5）
- [ ] `TITLE_VARIANT` 配置确认（默认 concise）

### 代码集成
- [ ] 在 main.go 中添加了 TitleGenerator 初始化代码
- [ ] 添加了必要的导入语句
- [ ] 调用了 `adminHandler.SetTitleGenerator(titleGen)`
- [ ] 添加了启动日志输出

---

## 🚀 部署步骤（211 实例）

### Step 1: 数据库迁移
```bash
psql -U llm_gateway -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.sql
```
- [ ] 执行成功，无错误
- [ ] 验证新列存在：`\d+ sessions`

### Step 2: 环境变量
```bash
# 在 /etc/llm-gateway/gateway.env 中添加：
TITLE_GENERATION_ENABLED=true
TITLE_LLM_MODEL=claude-haiku-3-5
TITLE_VARIANT=concise
# TITLE_LLM_API_KEY=sk-ant-...  # 可选
```
- [ ] 配置文件已更新
- [ ] 配置语法正确

### Step 3: 部署新版本
```bash
git pull origin main
go build -o gateway-new ./cmd/gateway
cp gateway-new gateway-green
```
- [ ] 代码拉取成功
- [ ] 编译成功，无错误
- [ ] 二进制文件大小合理（~50-100MB）

### Step 4: 启动新版本
```bash
sudo systemctl stop llm-gateway-blue
sudo systemctl start llm-gateway-green
```
- [ ] 服务启动成功
- [ ] 启动时间正常（<30s）

### Step 5: 验证启动日志
```bash
sudo journalctl -u llm-gateway-green -n 50 | grep -i title
```
- [ ] 看到：`✓ Session title generator enabled`
- [ ] 看到：`Title generator config: ...`
- [ ] 无错误或 WARNING

### Step 6: 健康检查
```bash
curl http://localhost:8080/health
```
- [ ] 返回 200 OK
- [ ] 响应时间正常（<100ms）

### Step 7: 功能测试
```bash
# 使用真实会话 ID
curl -X POST "http://localhost:8080/api/sessions/<session-id>/title/regenerate" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'
```
- [ ] 返回 200 OK
- [ ] 响应包含 `title` 字段
- [ ] 标题长度 ≤50 字符
- [ ] 响应时间 <500ms

### Step 8: 数据库验证
```sql
SELECT session_id, auto_title, title_version 
FROM sessions 
WHERE auto_title IS NOT NULL 
ORDER BY title_generated_at DESC 
LIMIT 5;
```
- [ ] 能看到新生成的标题
- [ ] 数据格式正确

### Step 9: 监控检查
```bash
sudo journalctl -u llm-gateway-green -f
```
观察 5-10 分钟：
- [ ] 无错误日志
- [ ] 无异常重启
- [ ] 内存使用正常
- [ ] CPU 使用正常

### Step 10: 切换流量（nginx）
```bash
sudo vi /etc/nginx/sites-available/llm-gateway
# 切换 upstream 到 green
sudo nginx -t
sudo systemctl reload nginx
```
- [ ] nginx 配置测试通过
- [ ] nginx 重新加载成功
- [ ] 外部访问正常

---

## 🔍 部署后验证（生产）

### 功能验证（15 分钟后）
- [ ] 至少 10 个新标题已生成
- [ ] 手动设置标题功能正常
- [ ] 获取标题功能正常
- [ ] 缓存机制工作（第二次调用 from_cache=true）

### 性能验证（1 小时后）
- [ ] API 响应时间无退化（P95 <500ms）
- [ ] 错误率未上升（<0.1%）
- [ ] 服务器负载正常（CPU <70%, Memory <80%）

### 成本验证（1 天后）
```sql
SELECT 
    COUNT(*) as total_generated,
    COUNT(*) * 0.000045 as estimated_cost_usd
FROM sessions
WHERE title_generated_at > NOW() - INTERVAL '1 day';
```
- [ ] 日成本 <$1（预期 ~$0.27）
- [ ] 月成本预估 <$10

### 监控验证（持续）
- [ ] Grafana dashboard 显示正常
- [ ] 无告警触发
- [ ] 日志无异常

---

## 🌐 扩展到其他实例

### 245 实例
- [ ] 重复 211 的步骤 1-10
- [ ] 验证与 211 一致

### 154 实例
- [ ] 重复 211 的步骤 1-10
- [ ] 验证与 211 一致

### 三实例一致性检查
```bash
# 在三台实例上执行
curl http://localhost:8080/api/admin/debug/title-generator
```
- [ ] 三台实例配置一致
- [ ] 三台实例版本一致
- [ ] 三台实例状态正常

---

## ⚠️ 回滚准备

### 回滚条件（触发以下任一条件立即回滚）
- [ ] 服务无法启动
- [ ] 错误率 >1%
- [ ] API 响应时间 P95 >2s
- [ ] 内存泄漏（持续增长）
- [ ] 生产事故

### 快速回滚步骤
```bash
# 1. 切回旧版本
sudo systemctl stop llm-gateway-green
sudo systemctl start llm-gateway-blue

# 2. 切换 nginx
sudo systemctl reload nginx

# 3. 验证
curl http://localhost:8080/health
```
- [ ] 回滚步骤已测试
- [ ] 回滚时间 <5 分钟

### 功能降级（不回滚代码）
```bash
# 设置环境变量禁用功能
echo "TITLE_GENERATION_ENABLED=false" >> /etc/llm-gateway/gateway.env
sudo systemctl restart llm-gateway-green
```
- [ ] 降级步骤已文档化
- [ ] 降级后服务正常（使用 fallback）

---

## 📊 验收标准

### 必须满足（否则回滚）
- [x] 服务启动成功
- [x] 健康检查返回 200
- [x] 无启动错误日志
- [x] 基本功能可用

### 应该满足（1 小时内修复或回滚）
- [ ] 标题生成成功率 >99%
- [ ] API 响应时间 P95 <500ms
- [ ] 错误率 <0.1%
- [ ] 无内存泄漏

### 可以稍后优化
- [ ] 缓存命中率 >40%（当前 ~33%）
- [ ] 标题质量评分 >4.0/5.0
- [ ] 成本优化

---

## 📞 问题联系

**紧急问题**（服务不可用）：
1. 立即执行回滚
2. 通知 on-call 工程师
3. 记录问题详情

**非紧急问题**（功能异常）：
1. 收集日志和指标
2. 创建 issue
3. 计划修复

**参考文档**：
- 部署指南：`docs/session-title-deployment-guide.md`
- 测试指南：`docs/session-title-e2e-test-guide.md`
- 进度报告：`docs/session-title-week1-progress-2026-12-02.md`

---

## ✅ 签名确认

**部署负责人**: ________________  
**审核人**: ________________  
**日期**: ________________  
**环境**: [ ] 211  [ ] 245  [ ] 154

**部署结果**: [ ] 成功  [ ] 回滚  [ ] 降级

**备注**:
_________________________________________________________________
_________________________________________________________________
_________________________________________________________________

---

**清单版本**: v1.0  
**最后更新**: 2026-12-03
