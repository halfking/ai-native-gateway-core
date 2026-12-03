# LLM Gateway 环境变量配置完全指南

**版本**：v2.0（2026-12-03）  
**适用人员**：运维工程师、系统管理员、部署人员  
**维护状态**：活跃维护

---

## 一、配置架构概览

### 1.1 配置优先级

```
环境变量（启动时读取）
    ↓ 覆盖
settings_kv 表（运行时动态配置）
    ↓ 覆盖  
config.yml（开发便利）
    ↓ 覆盖
代码默认值
```

### 1.2 配置分类

| 类别 | 说明 | 重启需求 | 安全级别 |
|------|------|----------|----------|
| Infrastructure | 数据库、Redis等基础设施 | ✅ 是 | Critical |
| Security | 密钥、认证、加密 | ✅ 是 | Critical/High |
| Server | 监听端口、日志级别 | 部分 | Medium |
| Authentication | 认证模式、用户体系 | ✅ 是 | High |
| Timeout | 各类超时配置 | ✅ 是 | Low |
| Features | 功能开关 | ✅ 是 | Low |

---

## 二、关键配置详解

### 2.1 Critical 级别（必须配置）

#### LLM_GATEWAY_DATABASE_URL
```bash
# 说明
PostgreSQL 数据库连接字符串

# 影响范围
【关键】所有数据持久化依赖此配置
- 用户认证数据
- API 密钥
- 请求日志
- 会话数据
- 配置数据

# 配置要求
- 必须配置，无默认值
- 格式：postgresql://user:password@host:port/database
- 生产环境建议使用 SSL：?sslmode=require

# 配置示例
# 本地开发
LLM_GATEWAY_DATABASE_URL=postgresql://llmgw:dev123@localhost:5432/llmgw

# 生产环境（带SSL）
LLM_GATEWAY_DATABASE_URL=postgresql://llmgw_prod:user:pass@db.example.com:5432/llmgw_prod?sslmode=require

# 高可用（连接池）
LLM_GATEWAY_DATABASE_URL=postgresql://llmgw:user:pass@localhost:5432/llmgw?pool_max_conns=20

# 故障排查
# 1. 连接失败：检查主机名、端口、防火墙
# 2. 认证失败：检查用户名、密码
# 3. 数据库不存在：先创建数据库
# 4. SSL 错误：检查 sslmode 参数

# 相关配置
# - 数据库需预先创建
# - 执行迁移：scripts/apply-migrations.sh
# - 连接池大小影响并发性能

# 修改影响
⚠️ 修改后需重启服务
⚠️ 改变数据库会丢失所有数据
```

#### LLM_GATEWAY_SECRET_KEY
```bash
# 说明
JWT token 签名密钥

# 影响范围
【关键】用户认证的核心密钥
- 所有 JWT token 的签名验证
- 管理员登录 token
- API key 的 HMAC 计算

# 配置要求
- 必须配置，无默认值
- 长度：至少 32 字符
- 强度：高熵随机字符串
- 保密：绝不能泄露或提交到代码仓库

# 生成方法
# 方法1：OpenSSL
SECRET_KEY=$(openssl rand -base64 32)

# 方法2：Python
SECRET_KEY=$(python3 -c "import secrets; print(secrets.token_urlsafe(32))")

# 方法3：在线生成（不推荐生产环境）
# https://generate-secret.now.sh/32

# 配置示例
LLM_GATEWAY_SECRET_KEY=aB3dEf7GhI9jKlMn0PqRs2TuVwXy4Z6aC8bD1eF5gH7i

# 安全实践
✅ 每个环境使用不同的密钥
✅ 定期轮换（建议每季度）
✅ 使用密钥管理服务（如 Vault）
❌ 不要使用简单字符串
❌ 不要提交到 Git
❌ 不要在日志中输出

# 修改影响
⚠️ 修改后需重启服务
⚠️ 所有现有 token 立即失效
⚠️ 所有用户需要重新登录
⚠️ API key 验证失败

# 密钥轮换步骤
1. 生成新密钥
2. 配置到环境变量
3. 重启服务
4. 通知用户重新登录
5. 旧密钥安全销毁

# 相关配置
- LLM_GATEWAY_API_KEY（依赖此密钥）
- LLM_GATEWAY_ADMIN_PASSWORD（认证后颁发 token）
```

#### LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY
```bash
# 说明
供应商凭据加密密钥

# 影响范围
【关键】数据库中敏感凭据的加密保护
- 供应商 API 密钥
- OAuth token
- 其他敏感凭据

# 配置要求
- 必须配置，无默认值
- 长度：32 字节（base64 编码后 44 字符）
- 算法：AES-256-GCM

# 生成方法
CREDENTIAL_ENCRYPTION_KEY=$(openssl rand -base64 32)

# 配置示例
LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=xY2zA3bC4dE5fG6hI7jK8lM9nO0pQ1rS2tU3vW4xY5z6=

# 安全实践
✅ 使用硬件安全模块（HSM）生成
✅ 定期备份（加密存储）
✅ 访问控制（仅运维人员）
❌ 绝不能泄露
❌ 丢失后无法恢复数据

# 修改影响
⚠️ 修改后需重启服务
⚠️ 所有现有凭据无法解密
⚠️ 需要重新录入所有供应商凭据
⚠️ 数据库中旧凭据成为废数据

# 丢失恢复
如果密钥丢失：
1. 无法恢复已加密的凭据
2. 需要生成新密钥
3. 清空 provider_credentials 表
4. 重新录入所有供应商凭据

# 备份建议
1. 加密后存储在密钥管理服务
2. 离线备份到安全介质
3. 至少保留最近两个版本

# 相关配置
- 数据库中的 provider_credentials 表
- 供应商管理页面
```

---

### 2.2 High 级别（高度安全敏感）

#### LLM_GATEWAY_AUTH_MODE
```bash
# 说明
认证模式选择

# 影响范围
【高】决定用户认证方式
- native：本地用户表认证
- casdoor：Casdoor 统一认证平台

# 配置要求
- 默认值：native
- 可选值：native | casdoor
- 切换需配置相关参数

# 配置示例
# 本地认证（默认）
LLM_GATEWAY_AUTH_MODE=native

# Casdoor 统一认证
LLM_GATEWAY_AUTH_MODE=casdoor

# Casdoor 配置（通过 settings_kv）
# auth.casdoor.endpoint=https://casdoor.example.com
# auth.casdoor.client_id=xxx
# auth.casdoor.client_secret=xxx
# auth.casdoor.organization=my-org
# auth.casdoor.application=llm-gateway

# 切换步骤
## 切换到 Casdoor
1. 在 settings_kv 配置 Casdoor 参数
2. 通过 API 测试连接：POST /api/admin/auth-config/test
3. 测试成功后切换：POST /api/admin/auth-config/switch
4. 重启服务
5. 验证登录流程

## 回退到 native
1. 确保本地用户表数据完整
2. 切换模式：LLM_GATEWAY_AUTH_MODE=native
3. 重启服务

# 修改影响
⚠️ 修改后需重启服务
⚠️ 用户需使用新认证方式登录
⚠️ 现有 session 可能失效

# 故障排查
# 1. Casdoor 连接失败
#    - 检查 endpoint 可达性
#    - 检查 client_id 和 client_secret
#    - 查看 Casdoor 应用配置

# 2. 切换后无法登录
#    - 检查 auth_mode 是否生效
#    - 查看服务日志
#    - 验证 Casdoor 用户同步

# 相关 API
GET  /api/admin/auth-config          # 查看当前配置
PUT  /api/admin/auth-config          # 更新 Casdoor 配置
POST /api/admin/auth-config/test     # 测试连接
POST /api/admin/auth-config/switch   # 切换模式
```

#### LLM_GATEWAY_ADMIN_PASSWORD
```bash
# 说明
管理员初始密码

# 影响范围
【高】admin 用户的默认密码

# 配置要求
- 默认值：admin（不安全！）
- 生产环境：必须修改
- 强度：至少 12 字符，包含大小写字母、数字、特殊字符

# 配置示例
# ❌ 不安全（默认值）
LLM_GATEWAY_ADMIN_PASSWORD=admin

# ✅ 安全
LLM_GATEWAY_ADMIN_PASSWORD=Admin@2026!Secure#Pass

# 安全实践
1. 首次部署后立即修改
2. 通过 Web UI 修改密码
3. 修改后此环境变量不再生效
4. 定期强制修改密码策略

# 修改步骤
1. 登录管理后台
2. 进入用户管理 → 修改密码
3. 设置强密码
4. 退出重新登录验证

# 修改影响
⚠️ 仅影响首次登录
⚠️ Web UI 修改后优先级更高
⚠️ 不需要重启服务

# 相关配置
- LLM_GATEWAY_SECRET_KEY（token 签名）
- LLM_GATEWAY_AUTH_MODE（认证模式）
```

#### CURSOR_HMAC_SECRET
```bash
# 说明
Cursor 客户端请求签名验证密钥

# 影响范围
【高】Cursor 编辑器集成
- 验证 Cursor 客户端请求真实性
- 防止伪造请求

# 配置要求
- 默认值：空（禁用 Cursor 验证）
- 推荐：生成强随机字符串

# 配置示例
# 禁用 Cursor（默认）
# CURSOR_HMAC_SECRET=

# 启用 Cursor
CURSOR_HMAC_SECRET=$(openssl rand -base64 32)

# 修改影响
⚠️ 修改后需重启服务
⚠️ Cursor 客户端需更新配置

# 相关配置
- Cursor 客户端配置文件
- API 路由 /v1/cursor/*
```

---

### 2.3 Medium 级别（基础设施）

#### LLM_GATEWAY_REDIS_ADDR
```bash
# 说明
Redis 服务器地址

# 影响范围
【中】缓存、会话、限流功能
- API 限流
- 会话缓存
- 临时数据存储
- 分布式锁

# 配置要求
- 默认值：localhost:6379
- 未配置：使用内存模式（单实例）

# 配置示例
# 本地 Redis
LLM_GATEWAY_REDIS_ADDR=localhost:6379

# 远程 Redis
LLM_GATEWAY_REDIS_ADDR=redis.example.com:6379

# Redis Cluster（主从）
LLM_GATEWAY_REDIS_ADDR=redis-master.example.com:6379

# Redis Sentinel
LLM_GATEWAY_REDIS_ADDR=sentinel-host:26379
# 需配合 Sentinel 参数使用

# 内存模式（无 Redis）
# 不配置 REDIS_ADDR，自动使用内存模式
# ⚠️ 限制：
# - 不支持多实例部署
# - 重启后数据丢失
# - 限流在单实例内有效

# 修改影响
⚠️ 修改后需重启服务
⚠️ 切换 Redis 实例会丢失缓存数据

# 故障排查
# 1. 连接失败
#    检查：ping redis-host -c 1
#    检查防火墙：telnet redis-host 6379

# 2. 认证失败
#    检查 LLM_GATEWAY_REDIS_PASSWORD

# 3. 性能问题
#    - redis-cli INFO stats
#    - 查看连接数、内存使用
#    - 考虑增加 maxmemory

# 相关配置
- LLM_GATEWAY_REDIS_PASSWORD
- LLM_GATEWAY_REDIS_DB
```

#### LLM_GATEWAY_LISTEN
```bash
# 说明
HTTP 服务监听地址

# 影响范围
【中】服务可访问性
- HTTP 监听端口
- 绑定接口

# 配置要求
- 默认值：:8080
- 格式：[host]:port

# 配置示例
# 监听所有接口（默认）
LLM_GATEWAY_LISTEN=:8080

# 仅本机访问
LLM_GATEWAY_LISTEN=127.0.0.1:8080

# 指定 IP
LLM_GATEWAY_LISTEN=192.168.1.100:8080

# 自定义端口
LLM_GATEWAY_LISTEN=:8081

# 修改影响
⚠️ 修改后需重启服务
⚠️ 需同步更新 nginx/负载均衡配置
⚠️ 客户端需更新连接地址

# 故障排查
# 1. 端口被占用
#    lsof -i :8080
#    kill -9 <PID>

# 2. 权限不足（< 1024 端口）
#    需要 root 权限或 setcap

# 3. 防火墙阻止
#    firewall-cmd --add-port=8080/tcp

# 部署建议
✅ 生产：前置 nginx 反向代理
✅ 内网：绑定内网 IP
✅ Docker：使用端口映射

# 相关配置
- nginx upstream 配置
- Docker port 映射
- 防火墙规则
```

---

## 三、配置文件模板

### 3.1 生产环境 .env 模板

```bash
# ============================================
# LLM Gateway 生产环境配置
# ============================================
# 生成时间：2026-12-03
# 环境：生产
# 维护人：<your-name>
# ============================================

# ========== Critical：基础设施 ==========
# PostgreSQL 数据库（必需）
LLM_GATEWAY_DATABASE_URL=postgresql://llmgw_prod:user:pass@db.prod.example.com:5432/llmgw_prod?sslmode=require

# Redis 缓存
LLM_GATEWAY_REDIS_ADDR=redis.prod.example.com:6379
LLM_GATEWAY_REDIS_PASSWORD=[REDACTED:secret]
LLM_GATEWAY_REDIS_DB=0

# ========== Critical：安全密钥 ==========
# JWT 签名密钥（必需，32+ 字符）
LLM_GATEWAY_SECRET_KEY=$(openssl rand -base64 32)

# 凭据加密密钥（必需，32 字节）
LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=$(openssl rand -base64 32)

# Cursor HMAC 密钥（可选）
CURSOR_HMAC_SECRET=$(openssl rand -base64 32)

# ========== High：认证配置 ==========
# 认证模式
LLM_GATEWAY_AUTH_MODE=native

# 管理员初始密码（首次登录后立即修改！）
LLM_GATEWAY_ADMIN_PASSWORD=<change-me-immediately>

# ========== Medium：服务配置 ==========
# 监听地址
LLM_GATEWAY_LISTEN=:8080

# 日志级别
LLM_GATEWAY_LOG_LEVEL=info

# 运行时角色
LLM_GATEWAY_RUNTIME_ROLE=primary

# ========== Medium：超时配置 ==========
# 上游超时（秒）
LLM_GATEWAY_UPSTREAM_TIMEOUT=300

# 流式超时（秒）
LLM_GATEWAY_STREAM_TIMEOUT=1800

# ========== Low：功能开关 ==========
# 流式重试
LLM_GATEWAY_STREAM_RETRY_ENABLED=false

# ========== 安全：网络 ==========
# 受信任代理（严格限制！）
LLM_GATEWAY_TRUSTED_PROXY_CIDRS=10.0.0.0/8,172.16.0.0/12
```

### 3.2 Docker Compose 配置

```yaml
version: '3.8'

services:
  llm-gateway:
    image: llm-gateway:latest
    container_name: llm-gateway-prod
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      # Critical
      LLM_GATEWAY_DATABASE_URL: "postgresql://llmgw:${DB_PASSWORD}@postgres:5432/llmgw"
      LLM_GATEWAY_SECRET_KEY: "${SECRET_KEY}"
      LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY: "${CREDENTIAL_ENCRYPTION_KEY}"
      
      # Infrastructure
      LLM_GATEWAY_REDIS_ADDR: "redis:6379"
      LLM_GATEWAY_REDIS_PASSWORD: "${REDIS_PASSWORD}"
      
      # Server
      LLM_GATEWAY_LISTEN: ":8080"
      LLM_GATEWAY_LOG_LEVEL: "info"
      
    env_file:
      - .env.prod
    depends_on:
      - postgres
      - redis
    networks:
      - llm-gateway-net

  postgres:
    image: postgres:17-alpine
    container_name: llm-gateway-postgres
    restart: unless-stopped
    environment:
      POSTGRES_DB: llmgw
      POSTGRES_USER: llmgw
      POSTGRES_PASSWORD: "${DB_PASSWORD}"
    volumes:
      - postgres-data:/var/lib/postgresql/data
    networks:
      - llm-gateway-net

  redis:
    image: redis:7-alpine
    container_name: llm-gateway-redis
    restart: unless-stopped
    command: redis-server --requirepass "${REDIS_PASSWORD}"
    volumes:
      - redis-data:/data
    networks:
      - llm-gateway-net

volumes:
  postgres-data:
  redis-data:

networks:
  llm-gateway-net:
    driver: bridge
```

### 3.3 Systemd 服务配置

```ini
# /etc/systemd/system/llm-gateway.service
[Unit]
Description=LLM Gateway Service
After=network.target postgresql.service redis.service
Requires=postgresql.service

[Service]
Type=simple
User=llmgw
Group=llmgw
WorkingDirectory=/opt/llm-gateway

# 环境变量文件
EnvironmentFile=/opt/llm-gateway/.env

# 或直接配置
Environment="LLM_GATEWAY_DATABASE_URL=postgresql://..."
Environment="LLM_GATEWAY_SECRET_KEY=..."
Environment="LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=..."
Environment="LLM_GATEWAY_LISTEN=:8080"

# 执行命令
ExecStart=/opt/llm-gateway/bin/gateway

# 重启策略
Restart=always
RestartSec=10s

# 资源限制
LimitNOFILE=65536
MemoryLimit=2G

# 安全加固
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/llm-gateway/logs

[Install]
WantedBy=multi-user.target
```

---

## 四、安全检查清单

### 4.1 部署前检查

```bash
# 1. 必需变量检查
✅ LLM_GATEWAY_DATABASE_URL 已配置
✅ LLM_GATEWAY_SECRET_KEY 至少 32 字符
✅ LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY 已配置

# 2. 密钥强度检查
✅ SECRET_KEY 是高熵随机字符串
✅ CREDENTIAL_ENCRYPTION_KEY 是 32 字节 base64
✅ ADMIN_PASSWORD 不是默认值 "admin"

# 3. 网络安全检查
✅ TRUSTED_PROXY_CIDRS 仅包含实际代理 IP
✅ 数据库使用 SSL（sslmode=require）
✅ Redis 配置了密码保护

# 4. 文件权限检查
✅ .env 文件权限 600（仅所有者可读写）
✅ 密钥文件不在 Git 仓库中
✅ 日志目录有适当权限
```

### 4.2 运行时审计

```bash
# 通过 API 获取安全审计报告
curl -H "Authorization: Bearer {ADMIN_TOKEN}" \
  https://llm.itestu.cn/api/admin/env-vars/security-audit

# 返回示例
{
  "critical_vars": [
    "LLM_GATEWAY_DATABASE_URL",
    "LLM_GATEWAY_SECRET_KEY",
    "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY"
  ],
  "missing_vars": [],
  "weak_config": [
    "管理员密码使用默认值，存在安全风险"
  ],
  "recommendations": [
    "修复弱配置以提升安全性",
    "定期轮换关键密钥",
    "使用 Redis 密码保护缓存服务",
    "限制 TRUSTED_PROXY_CIDRS 为实际代理IP范围"
  ]
}
```

---

## 五、常见问题排查

### 5.1 服务无法启动

```bash
# 问题：数据库连接失败
# 症状：fatal: database connection failed
# 排查步骤：
1. 检查 DATABASE_URL 格式
2. 测试数据库连接：
   psql "postgresql://user:pass@host:5432/dbname"
3. 检查防火墙规则
4. 查看数据库日志

# 问题：密钥格式错误
# 症状：invalid secret key length
# 排查步骤：
1. 检查 SECRET_KEY 长度 >= 32
2. 检查 CREDENTIAL_ENCRYPTION_KEY 是 base64 格式
3. 确保没有多余空格或换行
```

### 5.2 认证问题

```bash
# 问题：所有用户 token 失效
# 症状：用户需要重新登录
# 原因：SECRET_KEY 已改变
# 解决：这是预期行为，通知用户重新登录

# 问题：无法切换到 Casdoor
# 症状：API 返回 "test not passed"
# 排查步骤：
1. 测试 Casdoor 连接
2. 检查 client_id 和 client_secret
3. 验证 organization 和 application 名称
4. 查看 Casdoor 应用配置
```

### 5.3 性能问题

```bash
# 问题：响应慢
# 排查步骤：
1. 检查数据库连接池大小
2. 检查 Redis 性能
3. 调整超时参数
4. 查看慢查询日志

# 问题：内存占用高
# 排查步骤：
1. 检查日志级别（debug 会增加内存）
2. 检查 Redis 内存使用
3. 调整 Go 的 GOGC 参数
```

---

## 六、维护建议

### 6.1 定期维护任务

| 任务 | 频率 | 说明 |
|------|------|------|
| 密钥轮换 | 每季度 | 轮换 SECRET_KEY 和 CREDENTIAL_ENCRYPTION_KEY |
| 密码策略 | 每月 | 强制修改管理员密码 |
| 安全审计 | 每周 | 运行安全审计 API |
| 配置备份 | 每天 | 备份 .env 文件（加密存储） |
| 日志清理 | 每周 | 清理旧日志文件 |

### 6.2 配置变更流程

```
1. 变更申请
   ↓
2. 影响评估（重启需求、用户影响）
   ↓
3. 测试环境验证
   ↓
4. 生产环境备份
   ↓
5. 执行变更
   ↓
6. 验证功能
   ↓
7. 记录变更日志
```

---

## 七、快速参考

### 7.1 一键生成配置

```bash
# 生成生产环境配置
cat > .env.prod << 'EOF'
LLM_GATEWAY_DATABASE_URL=postgresql://llmgw:CHANGE_ME@localhost:5432/llmgw
LLM_GATEWAY_SECRET_KEY=$(openssl rand -base64 32)
LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=$(openssl rand -base64 32)
LLM_GATEWAY_REDIS_ADDR=localhost:6379
LLM_GATEWAY_REDIS_PASSWORD=CHANGE_ME
LLM_GATEWAY_LISTEN=:8080
LLM_GATEWAY_LOG_LEVEL=info
EOF

# 生成密钥
sed -i "s/\$(openssl rand -base64 32)/$(openssl rand -base64 32)/" .env.prod

# 设置权限
chmod 600 .env.prod
```

### 7.2 配置验证

```bash
# 验证必需变量
required_vars=(
  "LLM_GATEWAY_DATABASE_URL"
  "LLM_GATEWAY_SECRET_KEY"
  "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY"
)

for var in "${required_vars[@]}"; do
  if [ -z "${!var}" ]; then
    echo "❌ $var 未配置"
  else
    echo "✅ $var 已配置"
  fi
done
```

---

## 八、获取帮助

### 8.1 配置查看 API

```bash
# 获取完整配置说明
GET /api/admin/env-vars

# 获取安全审计
GET /api/admin/env-vars/security-audit

# 获取部署指南
GET /api/admin/env-vars/deployment-guide
```

### 8.2 联系方式

- **文档仓库**：https://github.com/kaixuan/llm-gateway-go
- **Issue 跟踪**：https://github.com/kaixuan/llm-gateway-go/issues
- **技术支持**：support@example.com

---

**最后更新**：2026-12-03  
**文档版本**：v2.0  
**维护状态**：✅ 活跃维护
