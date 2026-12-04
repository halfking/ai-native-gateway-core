# 系统配置管理功能说明

## 功能概述

本次更新增强了系统配置管理功能，新增统一的系统配置页面，将时区、环境变量、认证体系三大配置集中展示和管理。

## 访问路径

- **页面路径：** `/admin/system-config`
- **权限要求：** `super_admin`
- **API端点：** `GET /api/admin/system-config-unified`

## 核心功能

### 1. 时区配置

**功能说明：**
- 支持全球19个常用时区选择
- 实时显示当前时区和UTC偏移量
- 显示配置来源（数据库/环境变量/默认值）

**支持的时区：**
- 亚太地区：中国、香港、台湾、东京、首尔、新加坡、曼谷、迪拜等
- 欧洲：伦敦、巴黎、柏林、莫斯科
- 美洲：纽约、芝加哥、洛杉矶、多伦多
- 大洋洲：奥克兰、悉尼
- 标准：UTC

**生效时间：**
- 修改后约5分钟内生效（热加载）
- 影响所有时间相关的统计、查询和日切逻辑

**数据库存储：**
```sql
-- 配置键：system.timezone
-- 存储位置：settings_kv 表
SELECT key, value, source FROM settings_kv WHERE key = 'system.timezone';
```

### 2. 环境变量查看

**功能说明：**
- 只读展示所有部署配置信息
- 敏感值自动脱敏显示
- 按功能分类组织（数据库、Redis、存储、服务器、认证）

**分类说明：**

| 分类 | 包含配置 | 敏感度 |
|-----|---------|--------|
| 数据库 | DATABASE_URL | 高（脱敏） |
| Redis | REDIS_ADDR, REDIS_PASSWORD | 中（密码脱敏） |
| 存储 | ATTACHMENT_DIR, CACHE_DIR | 低 |
| 服务器 | PORT, ENV | 低 |
| 认证 | AUTH_MODE | 低 |

**脱敏规则：**
- 未设置：显示 "(未设置)"
- 长度<8：显示 "(已设置，长度过短)"
- 长度≥8：显示 "(已设置，长度 N 字符)"

**用途：**
- 快速查看当前部署配置
- 排查配置问题
- 记录配置状态

### 3. 认证配置管理

**功能说明：**
- 支持原生认证和Casdoor统一认证两种模式
- 可视化显示当前认证模式和状态
- 提供Casdoor配置测试功能
- 安全的认证模式切换流程

#### 3.1 原生认证

**特点：**
- 使用本地 `users` 表管理用户
- 密码加密存储
- 支持角色权限管理

**状态显示：**
- 是否为当前模式
- 用户总数

#### 3.2 Casdoor认证

**配置项：**
- 服务端点（endpoint）
- 客户端ID（client_id）
- 客户端密钥（client_secret）
- 组织名称（organization）
- 应用名称（application）

**测试功能：**
1. 填写配置信息
2. 点击"测试连接"
3. 系统自动验证配置有效性
4. 显示测试结果和时间戳

**切换流程：**
1. 配置Casdoor信息
2. 测试连接确保配置正确
3. 点击"切换到Casdoor"
4. 确认警告对话框
5. 系统保存配置到数据库
6. **重启服务后生效**

**安全措施：**
- 客户端密钥加密存储
- 测试连接不会泄露密钥
- 切换前强制测试通过
- 显示明确的警告提示

**数据库存储：**
```sql
-- Casdoor配置存储在 settings_kv 表
SELECT key, value FROM settings_kv WHERE key LIKE 'auth.%' ORDER BY key;

-- 配置键：
-- auth.mode                  -- 'native' 或 'casdoor'
-- auth.casdoor.endpoint      -- Casdoor服务地址
-- auth.casdoor.client_id     -- 应用客户端ID
-- auth.casdoor.client_secret -- 应用客户端密钥（加密）
-- auth.casdoor.organization  -- 组织名称
-- auth.casdoor.application   -- 应用名称
-- auth.casdoor.test_status   -- 测试状态
-- auth.casdoor.test_message  -- 测试结果消息
-- auth.casdoor.test_time     -- 最后测试时间
```

## 技术架构

### 配置优先级

系统采用三级优先级配置架构：

```
数据库 (settings_kv) > 环境变量 > 默认值
```

**优势：**
1. 灵活性：可在运行时动态修改配置
2. 多环境：同一镜像支持不同环境变量
3. 安全性：敏感配置可保留在环境变量中
4. 可追溯：数据库配置有完整审计日志

### 后端实现

**核心文件：**
- `admin/system_config_unified.go` - 统一配置API
- `admin/auth_config.go` - 认证配置管理
- `admin/env_vars.go` - 环境变量展示
- `settings/timezone.go` - 时区配置
- `settings/auth_specs.go` - 认证规格定义

**API端点：**
```
GET  /api/admin/system-config-unified  -- 获取统一配置
GET  /api/admin/auth-config            -- 获取认证配置
PUT  /api/admin/auth-config            -- 更新认证配置
POST /api/admin/auth-config/test       -- 测试Casdoor连接
POST /api/admin/auth-config/switch     -- 切换认证模式
```

### 前端实现

**核心文件：**
- `web/src/views/SystemConfigView.vue` - 系统配置页面
- `web/src/api/settings.ts` - API接口定义
- `web/src/router.ts` - 路由配置

**技术栈：**
- Vue 3 Composition API
- TypeScript
- Element Plus（部分组件）
- 自定义样式（符合全屏模式规范）

## 使用场景

### 场景1：调整系统时区

**需求：** 公司从UTC时区改为东8区

**步骤：**
1. 访问 `/admin/system-config`
2. 切换到"时区配置"标签
3. 选择 "Asia/Shanghai"
4. 点击"保存时区"
5. 等待5分钟生效

**影响范围：**
- 日期选择器的日切逻辑
- 统计报表的时间范围
- 日志查询的时间过滤
- 定时任务的执行时间

### 场景2：排查部署配置

**需求：** 服务启动失败，需要确认配置

**步骤：**
1. 访问 `/admin/system-config`
2. 切换到"环境变量"标签
3. 检查数据库连接配置
4. 检查Redis配置
5. 确认其他必需配置

**常见问题：**
- 数据库URL格式错误
- Redis地址不可达
- 端口被占用
- 环境变量未设置

### 场景3：接入统一认证

**需求：** 从原生认证迁移到Casdoor统一认证

**步骤：**
1. 准备Casdoor环境
2. 在Casdoor中创建应用
3. 访问 `/admin/system-config`
4. 切换到"认证配置"标签
5. 填写Casdoor配置信息
6. 点击"测试连接"确认配置正确
7. 点击"切换到Casdoor"
8. 确认警告对话框
9. 重启服务
10. 验证用户可以通过Casdoor登录

**注意事项：**
- 提前通知所有用户
- 在低峰期进行切换
- 准备回滚方案
- 保留原用户数据

## 权限控制

**页面访问：**
- 需要 `super_admin` 角色
- 前端路由守卫：`requiresSuper: true`
- 后端中间件：`h.admin()` 验证

**操作权限：**
- 时区配置：`super_admin`
- 环境变量查看：`super_admin`（只读）
- 认证配置：`super_admin`

## 审计日志

所有配置修改都会记录到 `settings_audit` 表：

```sql
SELECT 
  setting_key,
  action,
  old_value,
  new_value,
  operator_user,
  client_ip,
  created_at
FROM settings_audit
WHERE setting_key IN ('system.timezone', 'auth.mode', 'auth.casdoor.endpoint')
ORDER BY created_at DESC
LIMIT 10;
```

## 监控与告警

**关键指标：**
- 时区配置变更频率（建议<1次/月）
- 认证模式切换次数（建议<2次/年）
- 配置API响应时间（建议<500ms）

**告警规则：**
- 认证模式切换 → 立即通知运维团队
- 时区配置变更 → 通知相关业务团队
- 配置API异常 → 自动告警

## 故障排查

### 问题1：时区配置不生效

**原因：**
- 缓存TTL未过期（5分钟）
- 配置未写入数据库

**排查：**
```sql
-- 检查数据库配置
SELECT * FROM settings_kv WHERE key = 'system.timezone';

-- 检查审计日志
SELECT * FROM settings_audit WHERE setting_key = 'system.timezone' ORDER BY created_at DESC LIMIT 1;
```

**解决：**
- 等待5分钟缓存过期
- 或重启服务立即生效

### 问题2：Casdoor连接测试失败

**可能原因：**
- 网络不通
- 端点地址错误
- 客户端ID/密钥错误
- Casdoor服务未启动

**排查：**
```bash
# 测试网络连通性
curl -v https://casdoor.example.com

# 查看详细错误日志
docker logs llm-gateway-211 | grep -i casdoor
```

**解决：**
- 检查防火墙规则
- 验证Casdoor配置
- 查看Casdoor服务日志

### 问题3：认证模式切换后无法登录

**可能原因：**
- 服务未重启
- Casdoor配置错误
- 用户未在Casdoor中创建

**排查：**
```sql
-- 检查当前认证模式
SELECT value FROM settings_kv WHERE key = 'auth.mode';

-- 检查Casdoor配置
SELECT key, value FROM settings_kv WHERE key LIKE 'auth.casdoor%';
```

**解决：**
- 重启服务
- 切换回原生模式
- 在Casdoor中创建用户

## 最佳实践

1. **时区配置**
   - 一经确定尽量不改
   - 改动前评估影响范围
   - 在低峰期进行修改

2. **环境变量**
   - 定期审查配置
   - 敏感信息使用环境变量而非数据库
   - 记录配置变更历史

3. **认证配置**
   - 在测试环境充分验证
   - 准备详细的切换方案
   - 保留回滚预案
   - 通知所有相关方

4. **安全建议**
   - 定期轮换客户端密钥
   - 限制super_admin账号数量
   - 启用审计日志监控
   - 配置备份和恢复策略

## 相关文档

- [测试计划](./SYSTEM_CONFIG_TEST_PLAN.md)
- [环境变量指南](./operations/ENVIRONMENT_VARIABLES_GUIDE.md)
- [认证体系设计](./design/system-config-enhancement-plan.md)

## 更新日志

**v1.0.0 (2026-12-04)**
- 新增统一系统配置页面
- 支持时区可视化配置
- 增加环境变量只读展示
- 实现认证体系配置管理
- 提供Casdoor连接测试功能
