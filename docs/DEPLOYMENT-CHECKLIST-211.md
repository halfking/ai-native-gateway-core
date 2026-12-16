# LLM Gateway 211 服务器部署检查清单

**日期**: 2026-12-16  
**目标服务器**: 192.168.31.211  
**容器名**: llm-gateway-211-a  
**端口**: 8781

---

## 预备信息

### 当前运行状态
- 容器 ID: `6be73e776325`
- 镜像: `llm-gateway-211`
- 运行时间: 19 小时（自 Dec 15）
- 健康状态: healthy
- 工作目录: `/app`
- 二进制文件: `/app/llm-gateway` (126MB)
- 配置文件: `/app/config.yaml`

### Casdoor 配置（CSV 第 8 行）
- **应用名**: llm-gateway-bff
- **Client ID**: llm-gateway-bff
- **Client Secret**: <从密钥库读取，勿入库：CASDOOR_CLIENT_SECRET>
- **Organization**: built-in
- **Endpoint**: https://auth.itestu.cn
- **回调 URL**: http://localhost:3003/api/auth/callback | https://llm.itestu.cn/api/auth/callback

---

## 部署步骤

### 步骤 1: 编译新版本

```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca
GOOS=linux GOARCH=amd64 go build -o llm-gateway-linux ./cmd/gateway
```

**验证编译**:
```bash
ls -lh llm-gateway-linux
# 预期: 文件大小 ~120-130MB
```

---

### 步骤 2: 备份当前二进制

```bash
# 连接到 211 服务器
ssh root@192.168.31.211

# 从容器复制当前二进制作为备份
docker cp llm-gateway-211-a:/app/llm-gateway /root/llm-gateway-backup-$(date +%Y%m%d-%H%M%S)

# 验证备份
ls -lh /root/llm-gateway-backup-*
```

---

### 步骤 3: 上传新二进制到服务器

```bash
# 在本地机器执行
scp llm-gateway-linux root@192.168.31.211:/root/llm-gateway-new
```

**验证上传**:
```bash
ssh root@192.168.31.211 "ls -lh /root/llm-gateway-new"
# 预期: 文件大小与本地一致
```

---

### 步骤 4: 替换容器内二进制

```bash
# 在 211 服务器执行
ssh root@192.168.31.211

# 停止容器（优雅停止，给 15 秒）
docker stop -t 15 llm-gateway-211-a

# 复制新二进制到容器
docker cp /root/llm-gateway-new llm-gateway-211-a:/app/llm-gateway

# 设置正确的权限和所有者
docker exec llm-gateway-211-a chown llmgw:llmgw /app/llm-gateway
docker exec llm-gateway-211-a chmod +x /app/llm-gateway

# 启动容器
docker start llm-gateway-211-a

# 等待 5 秒让服务启动
sleep 5

# 检查容器状态
docker ps | grep llm-gateway-211-a
# 预期: STATUS 显示 "Up X seconds (healthy)" 或 "Up X seconds (health: starting)"
```

---

### 步骤 5: 验证服务健康

```bash
# 检查容器日志
docker logs --tail 50 llm-gateway-211-a

# 检查健康端点
curl -s http://localhost:8781/healthz | jq .
# 预期: {"status": "ok"} 或类似的健康响应

# 检查进程
docker exec llm-gateway-211-a ps aux | grep llm-gateway
```

---

### 步骤 6: 配置 Casdoor

#### 方法 A: 通过 API 配置（推荐）

```bash
# 获取 Admin Token（需要先登录获取）
# 假设你已经有 ADMIN_TOKEN

# 配置 Casdoor 参数
# ★ client_secret 从环境变量注入，★ 不写进命令历史 / shell trace ★
curl -X PUT http://192.168.31.211:8781/api/admin/plugin-config \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{
    \"user_manager\": \"casdoor\",
    \"tenant_manager\": \"casdoor\",
    \"casdoor_params\": {
      \"endpoint\": \"https://auth.itestu.cn\",
      \"client_id\": \"llm-gateway-bff\",
      \"client_secret\": \"${CASDOOR_CLIENT_SECRET}\",
      \"organization\": \"built-in\",
      \"application\": \"llm-gateway-bff\"
    }
  }"

# 预期响应: {"status": "success"} 或类似确认
```

#### 方法 B: 通过数据库配置（备选）

```bash
# 连接到数据库（如果 API 方法不可用）
docker exec -it acc-pg17 psql -U postgres -d llm_gateway

# 插入或更新配置
-- 此处需要根据实际 plugin_config 表结构调整 SQL
-- 示例（实际结构可能不同）:
INSERT INTO plugin_config (key, value, updated_at)
VALUES 
  ('auth.casdoor.endpoint', 'https://auth.itestu.cn', NOW()),
  ('auth.casdoor.client_id', 'llm-gateway-bff', NOW()),
  ('auth.casdoor.client_secret', '<从密钥库读取，勿入库：CASDOOR_CLIENT_SECRET>', NOW()),
  ('auth.casdoor.organization', 'built-in', NOW()),
  ('auth.casdoor.application', 'llm-gateway-bff', NOW())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW();
```

---

### 步骤 7: 测试 Casdoor 连通性

```bash
# 测试 Casdoor 探针端点
curl -X POST http://192.168.31.211:8781/api/admin/plugin-config/casdoor/test-connection \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" | jq .

# 预期响应:
# {
#   "status": "ok",
#   "detail": "connection and application credentials are valid",
#   "endpoint": "https://auth.itestu.cn",
#   "latency_ms": 234,
#   "http_status": 200,
#   "casdoor_msg": "",
#   "param_source": "registry"
# }
```

---

### 步骤 8: 测试租户列表（Casdoor 组织）

```bash
# 获取租户列表
curl http://192.168.31.211:8781/api/admin/tenants \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期响应: Casdoor 组织列表
# [
#   {
#     "code": "built-in",
#     "name": "Built-in",
#     "status": "active",
#     "user_count": 3,
#     "api_key_count": 5,
#     "requests_7d": 12345,
#     ...
#   },
#   ...
# ]
```

---

### 步骤 9: 测试用户列表（Casdoor 用户）

```bash
# 获取所有用户列表（super_admin）
curl http://192.168.31.211:8781/api/admin/users \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 获取特定租户的用户（tenant_admin）
curl 'http://192.168.31.211:8781/api/admin/users?tenant_id=built-in' \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期响应: Casdoor 用户列表
# [
#   {
#     "username": "admin",
#     "display_name": "Admin",
#     "email": "admin@example.com",
#     "role": "admin",
#     "tenant_id": "built-in",
#     "wallet": { ... },
#     ...
#   },
#   ...
# ]
```

---

### 步骤 10: 验证数据查询不受影响

```bash
# 测试请求日志查询
curl 'http://192.168.31.211:8781/api/admin/request-logs?tenant_id=built-in&limit=10' \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 测试统计数据查询
curl http://192.168.31.211:8781/api/admin/stats/tenants \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 测试 API Key 管理
curl http://192.168.31.211:8781/api/admin/api-keys \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期: 所有查询正常返回数据，无 403/401 错误
```

---

## 回滚步骤

如果部署后发现问题，立即回滚：

```bash
# 1. 停止容器
docker stop -t 15 llm-gateway-211-a

# 2. 恢复备份二进制
docker cp /root/llm-gateway-backup-20261216-HHMMSS llm-gateway-211-a:/app/llm-gateway

# 3. 设置权限
docker exec llm-gateway-211-a chown llmgw:llmgw /app/llm-gateway
docker exec llm-gateway-211-a chmod +x /app/llm-gateway

# 4. 启动容器
docker start llm-gateway-211-a

# 5. 验证服务恢复
docker logs --tail 50 llm-gateway-211-a
curl -s http://localhost:8781/healthz
```

---

## 故障排查

### 问题 1: 容器启动失败

**症状**: `docker start` 后容器立即退出

**排查**:
```bash
# 查看容器日志
docker logs llm-gateway-211-a

# 检查二进制是否可执行
docker exec llm-gateway-211-a ls -la /app/llm-gateway

# 尝试手动运行查看错误
docker exec -it llm-gateway-211-a /app/llm-gateway --help
```

**可能原因**:
- 二进制损坏或不完整
- 权限问题
- 依赖缺失

### 问题 2: Casdoor 连接失败

**症状**: test-connection 返回 "unreachable" 或 "auth_failed"

**排查**:
```bash
# 1. 测试网络连通性
docker exec llm-gateway-211-a ping -c 3 auth.itestu.cn
docker exec llm-gateway-211-a curl -v https://auth.itestu.cn

# 2. 检查配置是否正确保存
curl http://192.168.31.211:8781/api/admin/plugin-config \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 3. 检查容器日志中的错误
docker logs --tail 100 llm-gateway-211-a | grep -i casdoor
```

**可能原因**:
- Client ID/Secret 错误
- Endpoint URL 错误
- 网络防火墙阻止
- Casdoor 服务不可用

### 问题 3: 用户/租户列表为空

**症状**: API 返回空数组 []

**排查**:
```bash
# 1. 检查是否切换到 Casdoor 模式
curl http://192.168.31.211:8781/api/admin/plugin-config \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq '.current'

# 2. 检查 Casdoor 是否有数据
# ★ 凭据走 HTTP Basic（与网关内 pkg/authplugin/casdoor 及官方 SDK 同形态）★
# ★ ⇒ secret 不进 URL ⇒ 不进 nginx / 网关访问日志 ★
curl -u "llm-gateway-bff:${CASDOOR_CLIENT_SECRET}" \
  "https://auth.itestu.cn/api/get-organizations?owner=admin" | jq .

# 3. 检查容器日志
docker logs --tail 100 llm-gateway-211-a | grep -E "casdoor|tenant|user"
```

**可能原因**:
- 配置未生效（需要重启？）
- Casdoor 模式未启用
- API 权限问题

### 问题 4: 统计数据缺失

**症状**: 用户/租户列表返回但缺少 wallet、requests_7d 等字段

**排查**:
```bash
# 1. 检查数据库连接
docker exec llm-gateway-211-a curl -s http://localhost:8781/healthz | jq .

# 2. 手动查询数据库验证数据存在
docker exec -it acc-pg17 psql -U postgres -d llm_gateway -c \
  "SELECT tenant_id, COUNT(*) FROM users GROUP BY tenant_id;"

# 3. 检查统计查询超时
docker logs --tail 100 llm-gateway-211-a | grep -i timeout
```

**可能原因**:
- 数据库查询超时（2秒限制）
- 数据库连接失败
- SQL 查询错误

---

## 性能监控

### 监控指标

```bash
# 1. 容器资源使用
docker stats llm-gateway-211-a --no-stream

# 2. API 响应时间
time curl -s http://192.168.31.211:8781/api/admin/tenants \
  -H "Authorization: Bearer $ADMIN_TOKEN" > /dev/null

# 3. Casdoor API 延迟
# 在 test-connection 响应中查看 latency_ms 字段

# 4. 数据库查询性能
docker exec -it acc-pg17 psql -U postgres -d llm_gateway -c \
  "SELECT query, calls, mean_exec_time, max_exec_time 
   FROM pg_stat_statements 
   WHERE query LIKE '%tenant%' OR query LIKE '%user%' 
   ORDER BY mean_exec_time DESC LIMIT 10;"
```

### 性能基线

- **容器内存**: < 1GB
- **API 响应时间**: < 2s (租户列表), < 3s (用户列表)
- **Casdoor 延迟**: < 500ms
- **数据库查询**: < 100ms (统计增强)

---

## 成功标准

### 功能验证 ✅

- [ ] 容器启动成功且健康
- [ ] Casdoor 连接测试通过 (status: "ok")
- [ ] 租户列表返回 Casdoor 组织
- [ ] 用户列表返回 Casdoor 用户
- [ ] 统计数据正确增强 (wallet, requests_7d, etc.)
- [ ] 请求日志查询正常
- [ ] API Key 管理正常

### 兼容性验证 ✅

- [ ] 现有 API 端点无 breaking change
- [ ] 权限系统工作正常 (super_admin/tenant_admin)
- [ ] 本地统计查询不受影响
- [ ] 降级到 native 模式正常（如果 Casdoor 失败）

### 性能验证 ✅

- [ ] API 响应时间在基线内
- [ ] 容器资源使用正常
- [ ] 无明显性能退化

---

## 完成后操作

### 1. 提交代码

```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca

# 检查当前分支
git branch

# 如果是 detached HEAD，创建新分支
git checkout -b feat/casdoor-integration

# 推送到远程
git push origin feat/casdoor-integration

# 创建 PR 合并到 main
```

### 2. 更新文档

- [ ] 更新 docs/CASDOOR-INTEGRATION-PROGRESS.md
- [ ] 创建部署总结报告
- [ ] 更新 README（如果需要）

### 3. 通知相关人员

- [ ] 通知团队 Casdoor 集成已部署
- [ ] 分享测试结果和性能数据
- [ ] 安排后续迁移工作（如果需要）

---

**检查清单创建时间**: 2026-12-16  
**最后更新**: 2026-12-16  
**状态**: 准备就绪
