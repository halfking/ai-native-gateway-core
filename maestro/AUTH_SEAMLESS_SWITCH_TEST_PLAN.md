# 认证体系无缝切换测试方案

**版本**: 2026-12-08  
**目标**: 验证 native 和 Casdoor 两种认证体系的无缝切换能力  
**状态**: 实现完成，待执行验证

---

## 1. 测试目标

验证 llm-gateway 的双认证体系能够满足以下需求：

1. **模式切换正确性**: 能够从 native 模式切换到 Casdoor 模式，反之亦然
2. **配置持久化**: 切换操作后配置正确保存到数据库
3. **会话保护**: 切换过程不会破坏现有用户会话
4. **端点可用性**: 切换后相应的认证端点正常工作
5. **审计追踪**: 切换操作被正确记录到审计日志
6. **用户体验**: 切换对终端用户透明，登录体验流畅

---

## 2. 测试架构

### 2.1 测试层次

```
┌─────────────────────────────────────────────┐
│          完整测试套件（主脚本）              │
│   run-auth-seamless-switch-test.sh          │
└─────────────────────────────────────────────┘
              │
              ├─── API 层测试
              │    ├── verify-auth-mode-switch.sh
              │    └── test-auth-endpoints.sh
              │
              └─── UI 层测试
                   ├── 27-auth-mode-switch.yaml
                   ├── 13-user-auth-verification.yaml
                   └── 10-casdoor-oauth.yaml
```

### 2.2 测试策略

由于 Maestro web 驱动的限制（README §6.3, §6.6），采用**混合测试策略**：

- **UI 层**: Maestro flows 验证页面元素、导航流程、用户交互
- **API 层**: Shell 脚本验证端点可用性、状态码、响应内容
- **集成**: 主脚本协调两层测试，生成综合报告

---

## 3. 测试用例

### 3.1 API 层测试用例

#### 测试 A1: Native 模式端点功能
- **目标**: 验证 native 认证模式下所有端点正常工作
- **覆盖**:
  - `POST /api/admin/login` - 应返回 401（错误凭据）或 200（正确凭据）
  - `POST /api/admin/logout` - 应返回 200 或 401
  - `GET /api/admin/captcha` - 应返回 200 或 404
  - 会话验证 - 应正确拒绝无效 token
- **工具**: `test-auth-endpoints.sh native`

#### 测试 A2: Casdoor 模式端点功能
- **目标**: 验证 Casdoor 认证模式下所有端点正常工作
- **覆盖**:
  - `GET /api/auth/casdoor/login` - 应重定向到 Casdoor（302）或返回 URL（200）
  - `GET /api/auth/casdoor/callback` - 端点存在（无参数时返回 400/401）
  - `POST /api/admin/logout` - 应返回 200 或 401
  - Native 端点状态 - 应被禁用或返回特定错误
- **工具**: `test-auth-endpoints.sh casdoor`
- **前置条件**: Casdoor 已配置

#### 测试 A3: 认证模式切换（Native → Casdoor）
- **目标**: 验证从 native 切换到 Casdoor 的完整流程
- **步骤**:
  1. 获取当前配置（应为 native）
  2. 调用 `POST /api/admin/auth/switch-mode` 切换到 casdoor
  3. 验证响应包含切换成功信息
  4. 重新获取配置，验证已切换到 casdoor
  5. 验证原有 token 仍然有效
  6. 验证审计日志记录了切换操作
- **工具**: `verify-auth-mode-switch.sh`
- **前置条件**: Casdoor 已配置

#### 测试 A4: 认证模式切换（Casdoor → Native）
- **目标**: 验证从 Casdoor 切换回 native 的完整流程
- **步骤**: 与 A3 相同，方向相反
- **工具**: `verify-auth-mode-switch.sh`

#### 测试 A5: 配置持久化验证
- **目标**: 验证切换后配置持久保存
- **步骤**:
  1. 切换认证模式
  2. 等待 2 秒
  3. 重新查询配置
  4. 验证模式值与切换目标一致
- **包含在**: `verify-auth-mode-switch.sh`

#### 测试 A6: 审计日志记录
- **目标**: 验证切换操作被记录到审计日志
- **步骤**:
  1. 执行切换操作
  2. 查询审计日志 `GET /api/admin/settings/audit`
  3. 验证包含 `setting_key=auth.mode` 的记录
  4. 验证记录包含 old_value 和 new_value
- **包含在**: `verify-auth-mode-switch.sh`

### 3.2 UI 层测试用例

#### 测试 U1: 认证模式切换 UI 流程
- **目标**: 验证通过 UI 切换认证模式的完整流程
- **覆盖**:
  - 导航到系统设置 → 认证配置
  - 显示当前认证模式
  - 点击切换按钮
  - 确认对话框
  - 切换成功提示
  - 刷新后配置持久化
  - 原有会话仍然有效
  - 退出登录后，登录页面反映新模式
- **Flow**: `27-auth-mode-switch.yaml`
- **前置条件**: super_admin 权限

#### 测试 U2: 多用户认证验证
- **目标**: 验证三种角色用户的登录功能
- **覆盖**:
  - admin（super_admin）登录
  - demoadmin（super_admin）登录
  - demo（tenant_admin）登录
  - 每个用户的权限验证
- **Flow**: `13-user-auth-verification.yaml`

#### 测试 U3: Casdoor OAuth UI 验证
- **目标**: 验证 Casdoor OAuth 的 UI 元素
- **覆盖**:
  - 登录页面显示 Casdoor 选项
  - OAuth 端点可访问
  - 页面元素正确渲染
- **Flow**: `10-casdoor-oauth.yaml`
- **前置条件**: Casdoor 已配置
- **限制**: 完整 OAuth 流程需要手动验证（Maestro 限制）

---

## 4. 测试环境要求

### 4.1 软件依赖
- **Maestro**: 2.11.0+ （UI 测试）
- **curl**: 任意版本（API 测试）
- **bash**: 4.0+
- **jq**: 可选（JSON 解析，但脚本用 grep 替代）

### 4.2 权限要求
- **super_admin** 角色（切换认证模式需要此权限）
- 管理员账号密码或有效 token

### 4.3 配置要求
- **Native 模式**: 默认启用，无需额外配置
- **Casdoor 模式**: 需要配置以下参数
  - `CASDOOR_ENDPOINT`: Casdoor 服务地址
  - `CASDOOR_CLIENT_ID`: 客户端 ID
  - `CASDOOR_CLIENT_SECRET`: 客户端密钥
  - `CASDOOR_ORGANIZATION`: 组织名称
  - `CASDOOR_APPLICATION`: 应用名称

### 4.4 测试环境
- **推荐**: 211 测试环境（http://192.168.31.211:8781）
- **生产**: 可以执行，但建议仅在维护窗口进行
- **本地**: 支持，需要启动完整服务栈

---

## 5. 执行指南

### 5.1 快速开始

```bash
# 完整测试（需要管理员密码）
bash maestro/run-auth-seamless-switch-test.sh \
  --url https://llm.itestu.cn \
  --admin-user admin \
  --admin-password "your_password"
```

### 5.2 使用已有 token

```bash
# 如果已经登录，可以直接使用 token
bash maestro/run-auth-seamless-switch-test.sh \
  --url https://llm.itestu.cn \
  --admin-token "eyJhbGc..."
```

### 5.3 仅测试 API 层

```bash
# 跳过 UI 测试（不需要 Maestro）
bash maestro/run-auth-seamless-switch-test.sh \
  --url https://llm.itestu.cn \
  --admin-password "your_password" \
  --skip-ui
```

### 5.4 仅测试 UI 层

```bash
# 跳过 API 测试
bash maestro/run-auth-seamless-switch-test.sh \
  --url https://llm.itestu.cn \
  --admin-password "your_password" \
  --skip-api
```

### 5.5 测试后不恢复初始模式

```bash
# 保持切换后的模式
bash maestro/run-auth-seamless-switch-test.sh \
  --url https://llm.itestu.cn \
  --admin-password "your_password" \
  --no-restore
```

### 5.6 单独执行工具脚本

```bash
# 1. 测试 Native 端点
bash maestro/tools/test-auth-endpoints.sh native https://llm.itestu.cn

# 2. 测试 Casdoor 端点
bash maestro/tools/test-auth-endpoints.sh casdoor https://llm.itestu.cn

# 3. 验证模式切换
bash maestro/tools/verify-auth-mode-switch.sh https://llm.itestu.cn "your_token"

# 4. 单独运行 UI flow
maestro test maestro/flows/27-auth-mode-switch.yaml \
  -e BASE_URL=https://llm.itestu.cn \
  -e ADMIN_USER=admin \
  -e ADMIN_PASSWORD="your_password" \
  -e ADMIN_DISPLAY_NAME="系统管理员"
```

---

## 6. 测试输出

### 6.1 成功输出示例

```
========================================
认证体系无缝切换 - 完整测试套件
========================================

目标环境: https://llm.itestu.cn
管理员账号: admin

🔑 正在获取管理员 token...
✓ 登录成功

📋 获取当前认证模式...
   初始模式: native
   Casdoor 配置: true

========================================
开始执行测试
========================================

▶ 阶段 1: API 层测试

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
测试 1: 当前模式 (native) 的端点功能
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

✓ Native 登录端点可达
✓ Native 登出端点可达
✓ 验证码端点检查
✓ 会话验证机制正常

✓ 测试通过: 当前模式 (native) 的端点功能

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
测试 2: 认证模式切换 (native → casdoor → native)
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

✓ 切换到 Casdoor 模式
✓ 配置持久化验证（已切换到 Casdoor）
✓ 原有 token 仍然有效
✓ 切换到 Native 模式
✓ 配置持久化验证（已切换到 Native）
✓ 审计日志记录正常

✓ 测试通过: 认证模式切换

========================================
测试报告
========================================

测试统计:
  总计: 6
  通过: 6
  失败: 0
  跳过: 0

========================================
✓ 所有测试通过！
========================================

认证体系无缝切换功能验证完成：
  • Native 和 Casdoor 两种认证模式均可正常工作
  • 模式切换操作正常，配置持久化有效
  • 切换过程不影响现有会话
  • 所有认证端点功能正常
```

### 6.2 失败输出示例

测试失败时会显示详细的错误信息和 HTTP 响应内容，便于诊断问题。

---

## 7. 故障排查

### 7.1 常见问题

#### 问题 1: 登录失败
```
❌ 登录失败 (HTTP 401)
```
**解决方案**:
- 检查管理员用户名和密码是否正确
- 确认账号未被锁定
- 检查验证码是否启用（可能需要禁用或提供验证码）

#### 问题 2: Casdoor 未配置
```
⊘ 跳过测试: 认证模式切换测试 (Casdoor 未配置)
```
**解决方案**:
- 检查数据库中的 Casdoor 配置
- 通过 UI 或 API 配置 Casdoor 参数
- 或者使用 `--skip-ui` 只测试当前模式

#### 问题 3: Token 失效
```
❌ 原有 token 失效（切换破坏了会话）
```
**解决方案**:
- 这是一个严重问题，表示切换操作不正确
- 检查 auth.go 中的会话管理逻辑
- 确认 JWT 验证不依赖认证模式

#### 问题 4: Maestro 未安装
```
⚠ 警告: maestro 命令未找到，跳过 UI 测试
```
**解决方案**:
- 安装 Maestro: `brew tap mobile-dev-inc/tap && brew install maestro`
- 或使用 `--skip-ui` 只执行 API 测试

### 7.2 调试技巧

1. **查看详细响应**:
   - 脚本会输出 HTTP 状态码和响应体
   - 检查响应内容中的错误信息

2. **单独运行工具**:
   - 先运行单个工具脚本定位问题
   - 使用 `-x` 参数查看 bash 执行细节: `bash -x maestro/tools/...`

3. **检查审计日志**:
   - 通过 UI 或 API 查看审计日志
   - 确认切换操作是否被记录

4. **手动验证**:
   - 通过浏览器手动测试切换流程
   - 使用浏览器开发者工具查看网络请求

---

## 8. 测试资产清单

### 8.1 测试文件

| 文件 | 类型 | 行数 | 说明 |
|------|------|------|------|
| `flows/27-auth-mode-switch.yaml` | Maestro Flow | 290 | UI 层认证模式切换测试 |
| `tools/verify-auth-mode-switch.sh` | Shell 脚本 | 285 | API 层模式切换验证 |
| `tools/test-auth-endpoints.sh` | Shell 脚本 | 310 | 认证端点功能测试 |
| `run-auth-seamless-switch-test.sh` | Shell 脚本 | 650 | 完整测试套件主脚本 |
| `AUTH_SEAMLESS_SWITCH_TEST_PLAN.md` | 文档 | 本文件 | 测试方案文档 |

### 8.2 相关文件

| 文件 | 说明 |
|------|------|
| `flows/13-user-auth-verification.yaml` | 多用户认证验证（已存在） |
| `flows/10-casdoor-oauth.yaml` | Casdoor OAuth UI 验证（已存在） |
| `admin/auth_config.go` | 认证配置管理（后端实现） |
| `admin/auth.go` | 认证逻辑核心（后端实现） |

---

## 9. 验收标准

测试通过的标准：

- [ ] **API 层**: 所有 API 测试通过（6/6）
  - [ ] Native 端点功能正常
  - [ ] Casdoor 端点功能正常（如已配置）
  - [ ] Native → Casdoor 切换成功
  - [ ] Casdoor → Native 切换成功
  - [ ] 配置持久化验证通过
  - [ ] 审计日志正确记录

- [ ] **UI 层**: 所有 UI 测试通过（3/3 或 2/3）
  - [ ] 认证模式切换 UI 流程正常
  - [ ] 多用户认证验证通过
  - [ ] Casdoor OAuth UI 验证通过（如已配置）

- [ ] **集成**: 完整测试套件通过
  - [ ] 总通过率 100%（或跳过项有合理原因）
  - [ ] 无失败测试项
  - [ ] 测试后环境恢复到初始状态

---

## 10. 后续改进

### 10.1 短期改进（可选）
- 添加性能测试（切换操作耗时）
- 添加并发测试（多用户同时切换）
- 添加回滚测试（切换失败时的恢复）

### 10.2 长期改进（可选）
- 集成到 CI/CD 流程
- 添加监控告警（切换失败通知）
- 支持更多认证方式（LDAP、SAML 等）

---

## 11. 参考资料

- **主 README**: `maestro/README.md` - Maestro 测试框架文档
- **Casdoor 设计**: `maestro/CASDOOR_FLOWS_DESIGN.md` - Casdoor 集成设计
- **Casdoor 使用**: `maestro/CASDOOR_FLOWS_README.md` - Casdoor 测试使用指南
- **认证配置 API**: `admin/auth_config.go` - 后端实现源码

---

## 更新日志

- **2026-12-08**: 初始版本，完整测试方案设计和实现
