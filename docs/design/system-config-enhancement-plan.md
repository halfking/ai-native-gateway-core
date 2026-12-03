# 系统配置管理优化方案

## 一、需求分析

### 1.1 核心需求
1. **时区配置**：已实现（system.timezone），需确认下拉选择正常工作
2. **环境变量展示**：管理员可查看所有部署中的配置信息（只读展示）
3. **认证体系配置**：
   - 原生认证（已有）
   - Casdoor 认证配置
   - 可测试、可切换
   - 配置持久化到数据库
4. **配置架构优化**：
   - 环境变量配置移入数据库（除数据库连接本身）
   - 数据库连接仍从环境变量/配置文件读取
   - 易于不同环境部署

### 1.2 现状分析

**已有基础设施：**
- ✅ `settings` 包：统一配置管理框架（`settings_kv` 表 + 审计）
- ✅ `/api/admin/settings` 端点：设置列表、读取、更新、历史、回滚
- ✅ `/api/admin/basic-config` 端点：基础设置聚合视图
- ✅ 前端 `SettingsView.vue`：设置管理界面
- ✅ Casdoor 认证插件：`admin/plugin_config_casdoor_*.go`
- ✅ 时区配置：`system.timezone`（已实现下拉选择）

**待实现功能：**
- ⚠️ 环境变量展示（只读）
- ⚠️ 认证体系统一配置界面
- ⚠️ Casdoor 配置测试与切换机制
- ⚠️ 配置持久化策略优化

## 二、技术方案

### 2.1 配置架构设计

#### 2.1.1 配置分层原则

```
Layer 1: 环境变量（启动依赖）
  ├─ LLM_GATEWAY_DATABASE_URL       # 数据库连接（必须）
  ├─ LLM_GATEWAY_SECRET_KEY          # JWT签名密钥（必须）
  ├─ LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY  # 凭据加密（必须）
  └─ LLM_GATEWAY_LISTEN              # 监听地址（可选，默认:8080）

Layer 2: settings_kv 表（运行时配置）
  ├─ 认证配置（auth.mode / casdoor.*）
  ├─ 系统配置（system.timezone / gateway.display_name）
  ├─ 业务配置（rate_limit / routing / security）
  └─ 其他可热更新配置

Layer 3: 配置文件（开发/测试环境）
  └─ config.yml（本地开发便利，生产环境不用）
```

**优先级：** `环境变量 > settings_kv > config.yml > 代码默认值`

#### 2.1.2 认证体系配置设计

```go
// 认证模式枚举
type AuthMode string
const (
    AuthModeNative  AuthMode = "native"   // 原生认证（默认）
    AuthModeCasdoor AuthMode = "casdoor"  // Casdoor认证
)

// settings_kv 中的键
auth.mode                    string   "native" | "casdoor"
auth.casdoor.endpoint        string   Casdoor服务地址
auth.casdoor.client_id       string   应用ID
auth.casdoor.client_secret   string   应用密钥（加密存储）
auth.casdoor.organization    string   组织名
auth.casdoor.application     string   应用名
auth.casdoor.test_status     string   测试状态："untested" | "testing" | "success" | "failed"
auth.casdoor.test_message    string   测试结果消息
auth.casdoor.test_time       string   最后测试时间
```

### 2.2 API 设计

#### 2.2.1 环境变量展示 API

```
GET /api/admin/env-vars
返回：
{
  "items": [
    {
      "key": "LLM_GATEWAY_DATABASE_URL",
      "value": "postgresql://***:***@localhost:5432/llmgw",  // 敏感信息脱敏
      "category": "infrastructure",
      "description": "数据库连接字符串",
      "sensitive": true,
      "source": "environment"
    },
    {
      "key": "LLM_GATEWAY_LISTEN",
      "value": ":8080",
      "category": "server",
      "description": "HTTP监听地址",
      "sensitive": false,
      "source": "environment"
    }
  ],
  "config_file_path": "/app/config.yml",
  "config_file_exists": false
}
```

**脱敏规则：**
- 包含 `PASSWORD`/`SECRET`/`KEY`/`TOKEN` 的变量：只显示前3后3字符，中间用 `***` 替代
- 数据库URL：协议和主机保留，用户名密码脱敏
- 其他：完整展示

#### 2.2.2 认证配置 API

```
# 获取当前认证配置
GET /api/admin/auth-config
返回：
{
  "mode": "native",           # 当前激活模式
  "native": {
    "enabled": true,
    "user_count": 5          # 本地用户数量
  },
  "casdoor": {
    "configured": false,     # 是否已配置
    "endpoint": "",
    "organization": "",
    "application": "",
    "test_status": "untested",
    "test_message": "",
    "test_time": null
  }
}

# 更新认证配置
PUT /api/admin/auth-config
请求体：
{
  "casdoor": {
    "endpoint": "https://casdoor.example.com",
    "client_id": "...",
    "client_secret": "...",
    "organization": "my-org",
    "application": "llm-gateway"
  }
}

# 测试 Casdoor 连接
POST /api/admin/auth-config/test
请求体：
{
  "config": {
    "endpoint": "https://casdoor.example.com",
    "client_id": "...",
    "client_secret": "...",
    "organization": "my-org",
    "application": "llm-gateway"
  }
}
返回：
{
  "success": true,
  "message": "连接成功，应用配置有效",
  "details": {
    "response_time_ms": 150,
    "casdoor_version": "v1.x.x"
  }
}

# 切换认证模式（需测试通过）
POST /api/admin/auth-config/switch
请求体：
{
  "mode": "casdoor",
  "confirm_token": "understood-auth-switch"  # 防误操作确认
}
返回：
{
  "success": true,
  "old_mode": "native",
  "new_mode": "casdoor",
  "effective_at": "2026-12-03T21:00:00Z"
}
```

### 2.3 数据库 Schema

#### 2.3.1 新增 Specs（settings/auth_specs.go）

```go
func AuthSpecs() []*Spec {
    return []*Spec{
        {
            Key:         "auth.mode",
            EnvName:     "LLM_GATEWAY_AUTH_MODE",
            Type:        TypeString,
            Scope:       ScopePlatform,
            Category:    "authentication",
            Default:     "native",
            Options:     []string{"native", "casdoor"},
            Description: "认证模式：native=原生认证，casdoor=Casdoor统一认证",
            DangerLevel: DangerLevelDangerous,  // 切换认证是危险操作
            HotReload:   false,  // 需重启生效
        },
        {
            Key:         "auth.casdoor.endpoint",
            Type:        TypeString,
            Scope:       ScopePlatform,
            Category:    "authentication",
            Default:     "",
            Description: "Casdoor服务端点地址（如 https://casdoor.example.com）",
            DangerLevel: DangerLevelWarning,
            HotReload:   false,
        },
        {
            Key:         "auth.casdoor.client_id",
            Type:        TypeString,
            Scope:       ScopePlatform,
            Category:    "authentication",
            Default:     "",
            Description: "Casdoor应用客户端ID",
            DangerLevel: DangerLevelWarning,
            HotReload:   false,
        },
        {
            Key:         "auth.casdoor.client_secret",
            Type:        TypeString,
            Scope:       ScopePlatform,
            Category:    "authentication",
            Default:     "",
            Description: "Casdoor应用客户端密钥（加密存储）",
            DangerLevel: DangerLevelDangerous,
            HotReload:   false,
            Observability: "masked",  // 读取时自动脱敏
        },
        // ... 更多 Casdoor 配置项
    }
}
```

### 2.4 实现计划

#### 阶段一：环境变量展示（1小时）
1. 后端：`admin/env_vars.go` - 收集、分类、脱敏
2. 前端：`SettingsView.vue` 新增"环境变量"标签页
3. 测试：本地验证展示正确

#### 阶段二：认证配置基础（2小时）
1. `settings/auth_specs.go` - 定义认证配置规范
2. `admin/auth_config.go` - 认证配置CRUD API
3. 数据库迁移：注册 `AuthSpecs()`
4. 测试：API 正常工作

#### 阶段三：Casdoor测试机制（1.5小时）
1. `admin/auth_config_test.go` - Casdoor连接测试逻辑
2. 测试端点实现
3. 测试状态持久化
4. 测试：模拟测试流程

#### 阶段四：前端界面（2小时）
1. 新增"认证配置"标签页
2. Casdoor配置表单
3. 测试按钮与状态显示
4. 切换确认对话框
5. 测试：UI交互完整

#### 阶段五：集成测试（1小时）
1. 本地完整流程测试
2. 部署到211
3. Maestro 自动化测试
4. 问题修复

#### 阶段六：文档与提交（0.5小时）
1. 更新操作手册
2. 代码提交
3. 推送到远程

**总计：约8小时**

## 三、安全考虑

### 3.1 敏感信息保护
- ✅ Casdoor client_secret 加密存储（使用 `CREDENTIAL_ENCRYPTION_KEY`）
- ✅ 环境变量展示自动脱敏
- ✅ API 响应中密钥类字段默认 masked

### 3.2 权限控制
- ✅ 所有认证配置 API 要求 `super_admin` 权限
- ✅ 切换认证模式需二次确认（confirm_token）
- ✅ 测试失败不允许切换

### 3.3 审计日志
- ✅ 所有配置变更写入 `settings_audit` 表
- ✅ 认证模式切换单独记录审计事件

## 四、降级与回滚

### 4.1 认证模式切换失败
- 自动回滚到旧模式
- 保留旧配置不删除
- 错误信息详细记录

### 4.2 配置错误
- 通过 `/api/admin/settings/{key}/rollback` 恢复
- 保留最近50条历史记录

## 五、部署建议

### 5.1 生产环境配置优先级
```bash
# 必须的环境变量（Docker/systemd 启动参数）
LLM_GATEWAY_DATABASE_URL=postgresql://...
LLM_GATEWAY_SECRET_KEY=...
LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=...
LLM_GATEWAY_LISTEN=:8080

# 其他配置通过 Web UI 管理（写入 settings_kv）
# 认证模式、时区、业务配置等
```

### 5.2 配置文件使用场景
- 开发环境：使用 `config.yml` 快速启动
- 生产环境：只用环境变量 + settings_kv，不依赖配置文件

## 六、验收标准

### 6.1 功能验收
- [ ] 环境变量页面正确展示所有配置，敏感信息已脱敏
- [ ] 时区下拉选择正常工作
- [ ] Casdoor 配置表单可保存
- [ ] Casdoor 连接测试返回明确结果
- [ ] 测试失败时不允许切换
- [ ] 切换认证模式后系统正常工作
- [ ] 配置变更有审计记录

### 6.2 性能验收
- [ ] 环境变量接口响应 < 100ms
- [ ] 认证配置接口响应 < 200ms
- [ ] Casdoor 测试超时设置合理（5秒）

### 6.3 安全验收
- [ ] 非 super_admin 无法访问认证配置 API（403）
- [ ] 密钥类字段在响应中已脱敏
- [ ] 切换认证需明确确认

## 七、后续优化方向

1. **配置导入导出**：支持配置批量导出/导入（环境间迁移）
2. **配置版本管理**：配置快照、批量回滚
3. **更多认证插件**：LDAP、OAuth2、OIDC
4. **配置模板**：常见场景配置模板
5. **配置校验增强**：配置依赖检查、冲突检测
