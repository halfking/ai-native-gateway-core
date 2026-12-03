# Maestro 测试计划：用户体系全面验证

**测试范围**: 本地原生用户体系 & Casdoor 用户体系  
**测试目标**: 用户管理、认证、计费、额度管理、模型限制  
**创建时间**: 2026-12-02  
**测试方法**: Maestro (系统性、端到端、场景驱动)

---

## 📋 测试环境准备

### 环境配置

**测试环境清单**:
```bash
# 1. 本地开发环境
- PostgreSQL 数据库（已运行迁移 1011）
- Gateway 服务（本地编译）
- 测试用户数据（native + casdoor）

# 2. Casdoor 测试实例
- Casdoor 服务 URL: https://casdoor-test.example.com
- 测试应用配置：clientID, clientSecret
- 测试用户：至少 3 个不同 Affiliation 的用户

# 3. 配置模式切换
- 配置 A: OrgMappingEnabled=false (本地原生)
- 配置 B: OrgMappingEnabled=true, Source=affiliation (Casdoor 映射)
- 配置 C: OrgMappingEnabled=true, Source=manual (手动分配)
```

### 数据准备

**步骤 1: 运行迁移**
```bash
cd /path/to/llm-gateway-go-cursor
psql -U postgres -d llmgateway_test < sql/migrations/startup/1011_casdoor_org_mapping.sql
```

**步骤 2: 创建测试组织**
```sql
-- 创建 3 个测试组织
INSERT INTO organizations (tenant_id, code, name, description, enabled)
VALUES 
  ('test-tenant', 'org-rd', '研发团队', '研发部门', true),
  ('test-tenant', 'org-sales', '销售团队', '销售部门', true),
  ('test-tenant', 'org-ops', '运维团队', '运维部门', true);

-- 创建组织钱包（三级配额）
INSERT INTO org_credit_wallets (tenant_id, org_id, balance_credits, credit_limit_credits, credit_policy)
SELECT 'test-tenant', id, 1000000, 500000, 'warn'
FROM organizations WHERE tenant_id = 'test-tenant';
```

**步骤 3: 配置 Casdoor 映射规则**
```sql
-- 映射规则：Casdoor Affiliation → 本地组织
INSERT INTO casdoor_org_mapping (tenant_id, source_type, mapping_key, local_org_code, description, enabled)
VALUES 
  ('test-tenant', 'affiliation', 'research-dept', 'org-rd', '研发部门映射', true),
  ('test-tenant', 'affiliation', 'sales-dept', 'org-sales', '销售部门映射', true),
  ('test-tenant', 'affiliation', 'ops-dept', 'org-ops', '运维部门映射', true);
```

**步骤 4: 准备测试用户**

| 用户类型 | Username | 认证方式 | Affiliation | 组织归属 |
|---------|----------|---------|-------------|---------|
| Native-1 | alice-local | 本地密码 | - | org-rd (手动分配) |
| Native-2 | bob-local | 本地密码 | - | org-sales (手动分配) |
| Casdoor-1 | carol@casdoor | Casdoor SSO | research-dept | org-rd (自动映射) |
| Casdoor-2 | dave@casdoor | Casdoor SSO | sales-dept | org-sales (自动映射) |
| Casdoor-3 | eve@casdoor | Casdoor SSO | (空) | NULL (映射失败) |

---

## 🧪 测试场景 1: 本地原生用户体系

### 1.1 用户注册与管理

**测试用例 1.1.1: 创建本地用户（管理员操作）**
```
步骤：
1. 管理员登录 → POST /api/admin/login
2. 访问用户管理页面 → GET /api/admin/users
3. 创建新用户 alice-local → POST /api/admin/users
   {
     "username": "alice-local",
     "password": "StrongPass123!",
     "display_name": "Alice",
     "email": "alice@local.test",
     "role": "user",
     "tenant_id": "test-tenant",
     "org_id": null  // 暂不分配组织
   }
4. 验证用户创建成功 → 响应 201, 返回 user_id

预期结果：
✅ 用户在 users 表中创建成功
✅ org_id = NULL（未分配组织）
✅ password_hash 存储为 bcrypt
✅ enabled = true, must_change_password = false
```

**测试用例 1.1.2: 手动分配用户到组织**
```
步骤：
1. 管理员更新 alice-local 的组织 → PUT /api/admin/users/{alice_id}
   {
     "org_id": <org-rd 的 id>
   }
2. 查询用户详情 → GET /api/admin/users/{alice_id}

预期结果：
✅ users.org_id 更新为 org-rd 的 id
✅ updated_at 时间戳更新
✅ 用户可以看到所属组织信息
```

**测试用例 1.1.3: 本地用户登录**
```
步骤：
1. 用户登录 → POST /api/login
   {
     "username": "alice-local",
     "password": "StrongPass123!",
     "tenant_id": "test-tenant"
   }
2. 解析 JWT token

预期结果：
✅ 返回 access_token 和 refresh_token
✅ JWT claims 包含：
   - user_id = alice 的 users.id
   - username = "alice-local"
   - org_id = org-rd 的 id
   - tenant_id = "test-tenant"
   - role = "user"
✅ token 可用于后续 API 调用
```

**测试用例 1.1.4: 密码修改**
```
步骤：
1. alice-local 修改密码 → POST /api/user/change-password
   {
     "old_password": "StrongPass123!",
     "new_password": "NewSecurePass456!"
   }
2. 使用旧密码登录 → 应失败
3. 使用新密码登录 → 应成功

预期结果：
✅ 旧密码登录返回 401
✅ 新密码登录成功
✅ password_hash 在数据库中更新
✅ updated_at 更新
```

### 1.2 认证与授权

**测试用例 1.2.1: JWT Token 验证**
```
步骤：
1. alice-local 登录获取 token
2. 使用 token 访问受保护 API → GET /api/models
3. 修改 token (篡改 signature)
4. 再次访问 API

预期结果：
✅ 合法 token 访问成功
✅ 篡改 token 返回 401 Unauthorized
✅ token 过期后返回 401
```

**测试用例 1.2.2: 角色权限控制**
```
步骤：
1. alice-local (role=user) 访问管理员 API → GET /api/admin/users
2. 管理员访问同一 API

预期结果：
✅ alice-local 返回 403 Forbidden
✅ 管理员访问成功
```

**测试用例 1.2.3: 租户隔离**
```
步骤：
1. 创建另一个租户 "test-tenant-2" 的用户 bob-other
2. alice-local 尝试查询 bob-other 的信息

预期结果：
✅ alice-local 看不到 bob-other 的数据
✅ 租户间数据完全隔离
```

### 1.3 计费与额度管理（本地用户）

**测试用例 1.3.1: 用户钱包查询**
```
步骤：
1. 查询 alice-local 的钱包余额 → GET /api/user/wallet

预期结果：
✅ 返回用户钱包信息：
   - balance_credits: 当前余额
   - credit_limit_credits: 信用额度
   - credit_policy: "warn" 或 "block"
✅ 如果用户未创建钱包，返回空或默认值
```

**测试用例 1.3.2: 三级配额验证（租户→组织→用户）**
```
步骤：
1. 设置组织 org-rd 余额 = 100,000 credits
2. 设置用户 alice-local 余额 = 50,000 credits
3. alice-local 发起 API 请求 → POST /api/chat/completions
   预估成本 = 1,000 credits

预期结果：
✅ PreCheckOrgAndUserForOwner 检查通过
✅ 请求成功处理
✅ 扣费：
   - alice 余额: 50,000 → 49,000
   - org-rd 余额: 100,000 → 99,000
   - tenant 余额相应减少
```

**测试用例 1.3.3: 组织余额不足（阻断）**
```
步骤：
1. 设置 org-rd 余额 = 500 credits, credit_policy = "block"
2. alice-local 发起请求，预估成本 = 1,000 credits

预期结果：
✅ PreCheckOrgAndUserForOwner 返回错误
✅ 请求被拒绝，返回 402 Payment Required 或 403
✅ 错误消息："组织积分余额不足"
```

**测试用例 1.3.4: 用户余额负数（warn 模式）**
```
步骤：
1. 设置 alice 余额 = 100 credits, credit_policy = "warn"
2. 发起请求，预估成本 = 500 credits

预期结果：
✅ 请求通过（warn 模式允许负债）
✅ 扣费后 alice 余额 = -400 credits
✅ 记录告警日志
```

### 1.4 模型限制（本地用户）

**测试用例 1.4.1: 用户级模型策略**
```
步骤：
1. 配置 alice-local 只能使用 gpt-3.5-turbo
2. alice 请求 gpt-4 → POST /api/chat/completions
   {
     "model": "gpt-4",
     "messages": [...]
   }

预期结果：
✅ 请求被拒绝，返回 403
✅ 错误消息："您无权使用该模型"
```

**测试用例 1.4.2: 组织级模型策略**
```
步骤：
1. 配置 org-rd 可用模型白名单：["gpt-3.5-turbo", "gpt-4"]
2. alice (属于 org-rd) 请求 claude-3

预期结果：
✅ 请求被拒绝
✅ 组织策略优先于用户策略
```

**测试用例 1.4.3: 模型策略三级解析**
```
步骤：
1. 租户策略：允许所有模型
2. 组织策略：仅允许 GPT 系列
3. 用户策略：未设置
4. alice 请求各种模型

预期结果：
✅ GPT 系列模型：通过（继承组织策略）
✅ Claude 系列：拒绝（组织策略限制）
✅ ResolveOwner 正确解析三级策略
```

---

## 🔐 测试场景 2: Casdoor 用户体系

### 2.1 Casdoor 用户注册与物化

**测试用例 2.1.1: Casdoor OAuth2 登录流程**
```
步骤：
1. 用户访问登录页 → 重定向到 Casdoor
2. 在 Casdoor 完成认证 → 返回 authorization code
3. Gateway 交换 code 获取 access_token
4. Gateway 解析 JWT 获取 Casdoor user 信息

预期结果：
✅ OAuth2 流程完整无误
✅ 获取到 Casdoor user: carol@casdoor
✅ user.Id, user.Owner, user.Affiliation 等字段完整
```

**测试用例 2.1.2: 首次登录 - 用户物化（配置 B：自动映射）**
```
配置：
- OrgMappingEnabled = true
- OrgMappingSource = "affiliation"
- OrgMappingFailOpen = true

Casdoor 用户：
- Username: carol@casdoor
- Affiliation: "research-dept"
- DisplayName: "Carol"
- Email: "carol@casdoor.com"

步骤：
1. carol@casdoor 首次 Casdoor 登录
2. Gateway 调用 ensureLocalUser()
3. 查询数据库 users 表

预期结果：
✅ auth_id_mapping 创建映射：
   - provider = "casdoor"
   - external_id = carol 的 Casdoor UUID
   - tenant_id = "test-tenant"
   - metadata.users_id = 新创建的 users.id
✅ users 表创建新行：
   - username = "carol@casdoor"
   - password_hash = 随机 bcrypt（不可登录）
   - display_name = "Carol"
   - email = "carol@casdoor.com"
   - org_id = org-rd 的 id（自动映射成功！）
   - enabled = true
✅ 返回 JWT token，claims.user_id = users.id
✅ 日志记录："casdoor: mapped user to org, username=carol@casdoor, org_code=org-rd, org_id=X"
```

**测试用例 2.1.3: 二次登录 - 组织同步更新**
```
前置：carol@casdoor 已物化，org_id = org-rd

步骤：
1. 在 Casdoor 管理界面修改 carol 的 Affiliation: "research-dept" → "sales-dept"
2. carol 再次登录
3. 查询 users 表

预期结果：
✅ syncProvisionedUserProfile 执行
✅ users.org_id 从 org-rd 更新为 org-sales
✅ users.updated_at 更新
✅ 日志记录："casdoor: mapped user to org, ...org_code=org-sales"
```

**测试用例 2.1.4: 映射失败 - Fail-open 场景**
```
Casdoor 用户：
- Username: eve@casdoor
- Affiliation: ""  (空)

步骤：
1. eve@casdoor 登录
2. OrgMapper.MapUserToOrg() 被调用

预期结果：
✅ 映射键为空，返回 orgID = 0, err = nil
✅ users 表创建 eve 记录，org_id = NULL
✅ 登录成功（fail-open）
✅ 日志记录："casdoor org mapping: mapping key is empty, skip"
```

**测试用例 2.1.5: 映射规则不存在 - Fail-open**
```
Casdoor 用户：
- Affiliation: "unknown-dept"（映射表中无此规则）

步骤：
1. 用户登录
2. 查询 casdoor_org_mapping 未找到匹配

预期结果：
✅ 返回 orgID = 0, err = nil
✅ users.org_id = NULL
✅ 登录成功
✅ 日志记录："casdoor org mapping: rule not found (fail-open)"
```

**测试用例 2.1.6: 本地组织不存在 - Fail-open**
```
映射规则：
- mapping_key = "phantom-dept"
- local_org_code = "org-phantom"（organizations 表中不存在）

步骤：
1. 用户 Affiliation = "phantom-dept" 登录

预期结果：
✅ 映射规则查到，但本地组织不存在
✅ FailOpen=true，返回 orgID = 0, err = nil
✅ 登录成功，org_id = NULL
✅ 日志 WARN："casdoor org mapping: local org not found"
```

### 2.2 Casdoor 认证流程

**测试用例 2.2.1: Casdoor JWT Token 验证**
```
步骤：
1. carol@casdoor 登录，获取 Gateway 签发的 JWT
2. 使用 token 访问 API
3. Token 过期后访问

预期结果：
✅ 合法 token 访问成功
✅ Token 过期返回 401
✅ Casdoor 用户与本地用户 token 格式一致
```

**测试用例 2.2.2: Casdoor 用户被禁用**
```
步骤：
1. 在 Casdoor 管理界面禁用 carol (IsForbidden = true)
2. carol 尝试登录

预期结果：
✅ Gateway 检测到 user.IsForbidden
✅ 返回 403 Forbidden
✅ 错误消息："用户已被禁用"
```

**测试用例 2.2.3: 用户名冲突检测**
```
前置：
- 本地已有用户 "alice-local"
- Casdoor 新用户 username 也是 "alice-local"

步骤：
1. Casdoor alice-local 首次登录
2. ensureLocalUser() 尝试 INSERT users

预期结果：
✅ UNIQUE 约束冲突
✅ 返回 ErrUsernameConflict
✅ 登录失败（fail-closed）
✅ 错误消息："用户名与本地用户冲突"
```

### 2.3 Casdoor 用户计费与额度

**测试用例 2.3.1: Casdoor 用户钱包**
```
步骤：
1. carol@casdoor (已物化，org_id = org-rd) 登录
2. 查询钱包余额 → GET /api/user/wallet

预期结果：
✅ 返回 user_credit_wallets 中 carol 的余额
✅ 如未创建钱包，返回默认值或空
```

**测试用例 2.3.2: Casdoor 用户三级配额验证**
```
步骤：
1. carol (org_id = org-rd) 发起 API 请求
2. PreCheckOrgAndUserForOwner 检查

预期结果：
✅ 检查 carol 的 user_credit_wallets
✅ 检查 org-rd 的 org_credit_wallets
✅ 检查 tenant 的 tenant_credit_wallets
✅ 三级余额都足够 → 请求通过
✅ 任一级不足 → 根据 credit_policy 处理
```

**测试用例 2.3.3: Casdoor 用户组织切换后计费**
```
步骤：
1. carol 原属 org-rd，余额 100,000
2. Casdoor 修改 Affiliation: "research-dept" → "sales-dept"
3. carol 登录（org_id 更新为 org-sales）
4. 发起 API 请求

预期结果：
✅ 计费从 org-sales 的钱包扣除
✅ org-rd 余额不受影响
✅ 组织切换后计费正确归属
```

### 2.4 Casdoor 用户模型限制

**测试用例 2.4.1: Casdoor 用户继承组织策略**
```
步骤：
1. org-rd 模型白名单：["gpt-3.5-turbo", "gpt-4"]
2. carol (org_id = org-rd, 无用户级策略) 请求 claude-3

预期结果：
✅ ResolveOwner 解析 carol 的策略
✅ 继承 org-rd 的策略
✅ 请求被拒绝（claude-3 不在白名单）
```

**测试用例 2.4.2: Casdoor 用户 org_id=NULL 场景**
```
步骤：
1. eve@casdoor 登录，org_id = NULL（映射失败）
2. 请求模型

预期结果：
✅ ResolveOwner 仅检查租户级策略
✅ 不继承任何组织策略（org_id = NULL）
✅ 按租户默认策略处理
```

---

## 🔀 测试场景 3: 配置模式切换

### 3.1 模式 A：本地原生组织管理

**测试用例 3.1.1: 禁用 Casdoor 映射**
```
配置：
- OrgMappingEnabled = false
- OrgMappingSource = "disabled"

步骤：
1. Casdoor 用户 frank@casdoor (Affiliation="research-dept") 登录
2. 查询 users 表

预期结果：
✅ OrgMapper 不执行映射
✅ users.org_id = NULL
✅ 管理员需手动分配组织
✅ 日志："casdoor: organization mapping disabled, using native org management"
```

### 3.2 模式 B：Casdoor 自动映射

**测试用例 3.2.1: Affiliation 映射**
```
配置：
- OrgMappingEnabled = true
- OrgMappingSource = "affiliation"

Casdoor 用户：
- Affiliation = "sales-dept"

预期结果：
✅ 自动映射到 org-sales
✅ 每次登录都重新解析并同步
```

**测试用例 3.2.2: Tag 映射**
```
配置：
- OrgMappingSource = "tag"

Casdoor 用户：
- Tag = "vip-customer"
- Affiliation = "ignored"

映射规则：
- INSERT INTO casdoor_org_mapping (source_type, mapping_key, local_org_code)
  VALUES ('tag', 'vip-customer', 'org-vip');

预期结果：
✅ 根据 Tag 字段映射（忽略 Affiliation）
✅ 映射到 org-vip
```

**测试用例 3.2.3: Type 映射**
```
配置：
- OrgMappingSource = "type"

Casdoor 用户：
- Type = "admin-user"

映射规则：
- INSERT INTO casdoor_org_mapping (source_type, mapping_key, local_org_code)
  VALUES ('type', 'admin-user', 'org-admins');

预期结果：
✅ 根据 Type 字段映射
✅ 映射到 org-admins
```

### 3.3 模式 C：手动分配模式

**测试用例 3.3.1: Manual 模式**
```
配置：
- OrgMappingEnabled = true
- OrgMappingSource = "manual"

步骤：
1. Casdoor 用户登录
2. 管理员在界面手动分配组织

预期结果：
✅ 登录时 org_id = NULL（不自动映射）
✅ 管理员可手动 UPDATE users SET org_id = X
✅ 日志："casdoor org mapping: manual mode, skip auto-mapping"
```

---

## 🚨 测试场景 4: 边界条件与错误处理

### 4.1 并发与竞态

**测试用例 4.1.1: 同一 Casdoor 用户并发首次登录**
```
步骤：
1. 新用户 george@casdoor 同时从两个浏览器登录
2. 两个请求并发调用 ensureLocalUser()

预期结果：
✅ auth_id_mapping 只创建一条（UNIQUE 约束）
✅ users 只创建一条（UNIQUE 约束）
✅ 一个请求成功，另一个可能重试或返回已存在
✅ 最终数据一致
```

**测试用例 4.1.2: 组织余额并发扣费**
```
步骤：
1. org-rd 余额 = 1,000 credits
2. 两个用户（alice 和 carol）同时发起请求，各预估 600 credits
3. 并发执行 PreCheckOrgAndUserForOwner

预期结果：
✅ 使用数据库锁或事务保证一致性
✅ 一个请求成功（余额足够）
✅ 另一个请求失败（余额不足）
✅ 不出现超售（余额 < 0 且 policy=block）
```

### 4.2 数据一致性

**测试用例 4.2.1: 映射规则删除后的行为**
```
步骤：
1. carol@casdoor 已物化，org_id = org-rd
2. DELETE FROM casdoor_org_mapping WHERE mapping_key = 'research-dept'
3. carol 再次登录

预期结果：
✅ 映射规则不存在，返回 orgID = 0
✅ syncProvisionedUserProfile 尝试更新 org_id = NULL
✅ carol 的组织归属被清除（或保持旧值，取决于实现）
```

**测试用例 4.2.2: 本地组织被禁用**
```
步骤：
1. org-rd enabled = false
2. carol (org_id = org-rd) 发起请求

预期结果：
✅ PreCheckOrgAndUserForOwner 检查 enabled 字段
✅ 请求被拒绝（组织已禁用）
```

**测试用例 4.2.3: 用户被删除但映射仍存在**
```
步骤：
1. DELETE FROM users WHERE username = 'carol@casdoor'
2. 保留 auth_id_mapping 中的映射
3. carol 再次登录

预期结果：
✅ lookupProvisionedUserID 返回旧 users_id
✅ users 表中找不到该 id
✅ 重新创建 users 行（或报错，取决于实现）
```

### 4.3 配置错误

**测试用例 4.3.1: Casdoor 配置错误**
```
步骤：
1. 配置错误的 ClientSecret
2. 用户尝试 Casdoor 登录

预期结果：
✅ OAuth2 token exchange 失败
✅ 返回 502 Bad Gateway 或 503
✅ 错误消息："Casdoor 认证失败"
✅ 不计入用户登录失败次数（服务故障，非凭据错误）
```

**测试用例 4.3.2: 映射规则配置冲突**
```
映射规则：
- ('affiliation', 'research-dept', 'org-rd')
- ('affiliation', 'research-dept', 'org-sales')  // 冲突！

步骤：
1. 尝试插入第二条规则

预期结果：
✅ UNIQUE 约束拒绝插入
✅ 或最后插入的规则生效（LIMIT 1）
```

### 4.4 安全性测试

**测试用例 4.4.1: JWT Token 伪造**
```
步骤：
1. 获取合法 token
2. 修改 claims（如改 role 为 admin）
3. 重新签名（使用错误密钥）
4. 访问 API

预期结果：
✅ 签名验证失败
✅ 返回 401 Unauthorized
```

**测试用例 4.4.2: SQL 注入防护**
```
步骤：
1. 在 username 中注入 SQL：username = "admin' OR '1'='1"
2. 尝试登录或创建用户

预期结果：
✅ 参数化查询阻止注入
✅ 用户名作为字面量处理
✅ 登录失败或用户创建失败
```

**测试用例 4.4.3: 跨租户访问防护**
```
步骤：
1. alice (tenant=A) 获取 token
2. 修改 token claims 的 tenant_id = B
3. 访问 tenant B 的资源

预期结果：
✅ Token 验证失败（签名不匹配）
✅ 或租户隔离中间件拦截
✅ 返回 403 Forbidden
```

---

## 📊 测试场景 5: 性能与压力测试

### 5.1 登录性能

**测试用例 5.1.1: 本地用户登录响应时间**
```
步骤：
1. 执行 100 次本地用户登录
2. 测量平均响应时间

预期结果：
✅ P50 < 100ms
✅ P95 < 200ms
✅ P99 < 500ms
```

**测试用例 5.1.2: Casdoor 用户首次登录（含物化）**
```
步骤：
1. 执行 100 次新 Casdoor 用户首次登录
2. 包含 auth_id_mapping + users + org mapping

预期结果：
✅ P50 < 500ms（含外部 OAuth2 调用）
✅ P95 < 1s
✅ 数据库操作在事务中完成
```

**测试用例 5.1.3: Casdoor 用户二次登录（已物化）**
```
步骤：
1. 执行 100 次已物化用户登录
2. 只需 SELECT + syncProfile

预期结果：
✅ P50 < 150ms
✅ P95 < 300ms
✅ 接近本地用户登录性能
```

### 5.2 计费性能

**测试用例 5.2.1: PreCheckOrgAndUserForOwner 性能**
```
步骤：
1. 模拟 1000 个并发请求
2. 每个请求调用 PreCheckOrgAndUserForOwner

预期结果：
✅ P50 < 10ms（3 次 SELECT）
✅ P95 < 50ms
✅ 数据库连接池不耗尽
```

**测试用例 5.2.2: 组织映射查询性能**
```
步骤：
1. casdoor_org_mapping 表有 1000 条规则
2. 执行 1000 次映射查询

预期结果：
✅ 索引 idx_casdoor_org_mapping_lookup 生效
✅ P50 < 5ms
✅ EXPLAIN 显示 Index Scan
```

### 5.3 压力测试

**测试用例 5.3.1: 大量用户同时登录**
```
步骤：
1. 模拟 1000 用户同时登录（500 本地 + 500 Casdoor）
2. 监控系统资源

预期结果：
✅ 所有登录在 30 秒内完成
✅ CPU < 80%
✅ 内存稳定
✅ 数据库连接池不耗尽
```

---

## ✅ 测试执行检查清单

> ★ 2026-12-02 执行记录：迁移 1005 → **1011 改号**（与上游 1005_user_roles_array
> 撞号，CI workflow 的重复版本号检测设计所防的场景当场被验证）。以下为本轮
> 实际执行的读数。

### 阶段 1: 环境准备 ✅
- [x] 数据库迁移 ~~1005~~ **1011** 已运行（一次性 PG 空库：首跑 0.034s / 幂等重放 0.015s，0 ERROR）
- [x] 测试组织已创建（org-rd, org-sales）
- [x] 映射规则已配置（affiliation: research-dept→org-rd, sales-dept→org-sales）
- [ ] Casdoor 测试实例可访问（**未执行**：本轮无 Casdoor 实例，见"待办"）
- [x] Gateway 编译成功（`go build ./cmd/gateway` EXIT=0）

### 阶段 2: 本地用户体系测试
- [x] 1.3 计费与额度管理 —— **部分验证**：`go test ./maas/ -run 'TestTiered|TestPreCheck'` EXIT=0
- [x] 1.4 模型限制 —— **部分验证**：`go test ./internal/modelpolicy/` EXIT=0
- [ ] 1.1 / 1.2 的端到端 HTTP 用例（**待执行**：需运行中的 gateway + 前端）

### 阶段 3: Casdoor 用户体系测试
- [x] 2.1 用户注册与物化 —— **数据库层已验证**（单元测试 10/10 + SQL 层端到端）：
  - ✅ 2.1.2 映射查询走 idx_casdoor_org_mapping_lookup（EXPLAIN Index Scan）
  - ✅ 端到端：research-dept → org-rd → org_id=1
  - ✅ 2.1.5 未知映射键 → 无行（fail-open）
  - ✅ 2.1.6 本地组织不存在/禁用 → org_id=0（fail-open）
  - ⏸ 2.1.1 OAuth2 流程 / 2.1.3 Casdoor 侧改 Affiliation 再登录（需 Casdoor 实例）
- [x] 约束测试：UNIQUE 撞键拒绝（23505）/ CHECK 非法 source_type 拒绝（23514）
- [x] down 回滚：表 + 台账记录双清
- [ ] 2.2 / 2.3 / 2.4 端到端（**待执行**：需 Casdoor 实例 + 运行中的 gateway）

### 阶段 4: 配置模式切换测试
- [x] 3.x 单元级验证：`go test ./pkg/authplugin/casdoor -run TestOrgMapper` 10/10
  （Disabled / ManualMode / EmptyKey / RuleNotFound / OrgNotFound fail-open+fail-closed / Success×affiliation+tag+type / extractMappingKey）
- [ ] 配置文件加载链路验证（**待执行**：需完整部署）

### 阶段 5: 边界与错误处理
- [x] 4.3 配置错误 —— **数据库层已验证**（UNIQUE/CHECK 约束实测拒绝）
- [ ] 4.1 并发竞态 / 4.2 数据一致性（SQL 层）/ 4.4 安全性 —— **待执行**

### 阶段 6: 性能与压力测试
- [x] 5.x 初步读数：迁移本身 0.034s；映射查询走部分索引（无全表扫描）
- [ ] 完整压测（**待执行**：需压测工具 + 运行环境）

---

### 📋 执行总结（2026-12-02）

| 层级 | 验证方式 | 结果 |
|------|---------|------|
| 单元测试 | `go test ./pkg/authplugin/casdoor` 全包 | ✅ EXIT=0（含 OrgMapper 10 用例） |
| 迁移门 | `go test ./sql/migrations/startup` 全包 | ✅ EXIT=0（含实测预算门） |
| 真机迁移 | 一次性 PG 库首跑+重放+回滚 | ✅ 全部通过 |
| SQL 端到端 | 映射查询/约束/fail-open/索引 | ✅ 全部通过 |
| 三级配额 | `go test ./maas` TestTiered/TestPreCheck | ✅ EXIT=0 |
| 模型策略 | `go test ./internal/modelpolicy` | ✅ EXIT=0 |
| **待执行** | Casdoor 实例联调 / gateway 运行态 E2E / 压测 | ⏸ 需环境 |

**登记不代改**：installer/cmd/llm-gw-installer 存在 `resellersTable999e`
重复声明编译错误 —— `origin/main` 既有问题（已用 stash 对照验证归属），
非本轮引入。

---

### 📋 第二轮执行：211 真机部署验证（2026-12-03）

**部署终态**：211 在役 `2.6.4-89ea59fe`（build 3380，干净 detached
worktree 部署，版本戳无 -dirty），槽 b 接管（8783），双活健康。

**部署期间闸门真实拦截并修复的三个缺口**（闸门 fail-closed 生效实证）：

| # | 缺口 | 拦截者 | 修复 |
|---|------|--------|------|
| 1 | 迁移撞号：本车道 1005 与上游 1005_user_roles_array 冲突 | 手工侦察（远端清单比对） | 改号 1011 + installer 五点 + apply 通道行 |
| 2 | Env 装配缺失：CasdoorConfig 三字段从未在 LoadConfigFromEnv 装配（代码链全绿但部署侧恒 nil） | 部署前配置审查 | +3 行 getEnv 装配 + 装配钉测 |
| 3 | 前端类型错误：EntityCrudTable $event.target 6 处 TS18047/TS2399 | **部署闸门**（vue-tsc） | as HTML*Element 断言 |

**211 真机验证读数（全部实测）**：

迁移 1011：
- ✅ schema_migrations 登记行 '1011'
- ✅ 表 + 5 索引（含部分索引 idx_casdoor_org_mapping_lookup）+ CHECK + FK
- ✅ 测试数据：chenb 租户 2 组织 + 2 映射规则 + 2 组织钱包
- ✅ EXPLAIN：映射查询走 Index Scan

org_id 分配 API（211 HTTP 实测，maestro-org-test 用户 id=65）：
- ✅ 分配 org_id=5 → 200，响应带 `org:{"id":5,"code":"org-rd","name":"研发团队"}`
- ✅ 跨租户拒绝（default 组织 → chenb 用户）→ 400 + 明确文案
- ✅ 负参 org_id=-1 → 400
- ✅ 清除 org_id=0 → 200，org 字段消失，DB org_id=NULL
- ✅ DB 终态核对：users.org_id=5

三级配额链路（读路径）：
- ✅ GET /api/admin/tenants/chenb/users：org + wallet(0/null/warn) + org_wallet(1000000/500000/warn) 全带出
- ✅ GET /api/admin/orgs/5/members：成员 + 双钱包逐行

核心冒烟（部署后）：
- ✅ /api/users 200 ／ /api/admin/orgs 200 ／ /api/admin/tenants 200
- ✅ /api/admin/tenants/chenb/users 200 ／ /api/models 200
- ✅ 租户级 + 组织级模型策略端点 200

**暴露的功能缺口（已修复并重新部署）**：
- updateUser 无 org_id 字段 ⇒ 手动模式（OrgMapping 禁用时）无组织分配
  写路径 ⇒ 已补（admin/users.go + 5 钉测），第二轮部署后 211 实测通过。

**仍待执行（需 Casdoor 实例）**：
- 211 无 CASDOOR_* 环境变量（native 形态）⇒ Casdoor 登录链路/OAuth2
  流程/Affiliation 变更再登录（2.1.1/2.1.3/2.2.x）需先部署 Casdoor 实例
  并配置环境变量才能验证。映射表、规则、组织侧已就绪。

**清理**：测试用户已删（保留组织/映射/钱包供 Casdoor 联调）；
部署 worktree 已回收（status 干净 + is-ancestor 实证）。

---

## 📝 测试报告模板

```markdown
# 测试执行报告

**测试日期**: YYYY-MM-DD
**测试人员**: [姓名]
**环境**: [测试环境描述]

## 执行摘要
- 总测试用例数: X
- 通过: X
- 失败: X
- 跳过: X

## 失败用例详情
| 用例 ID | 用例名称 | 失败原因 | 优先级 |
|---------|---------|----------|--------|
| 1.1.1   | ...     | ...      | P0     |

## 性能数据
- 本地用户登录 P50: Xms
- Casdoor 用户登录 P50: Xms
- 计费检查 P50: Xms

## 建议与风险
1. ...
2. ...
```

---

## 🎯 验收标准

### 必须通过（P0）
✅ 所有场景 1（本地用户）测试用例通过  
✅ 所有场景 2（Casdoor 用户）测试用例通过  
✅ 组织映射核心功能（2.1.2, 2.1.3）正常工作  
✅ 三级配额验证（1.3.2, 2.3.2）正确扣费  
✅ 安全性测试（4.4）无漏洞  

### 应该通过（P1）
✅ 配置模式切换（场景 3）正常工作  
✅ 边界条件处理（场景 4）符合预期  
✅ 性能指标（场景 5）达到标准  

### 可以优化（P2）
- 压力测试通过率 > 95%
- 并发场景无死锁
- 错误消息用户友好

---

**测试计划完成**  
**预计执行时间**: 2-3 天（完整执行）  
**快速验证时间**: 4-6 小时（核心场景）
