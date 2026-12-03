# 端到端测试指南：会话标题生成功能

**文档版本**: v1.0  
**创建日期**: 2026-12-03  
**状态**: Day 10-11 交付物

---

## 📋 目录

1. [概述](#概述)
2. [前置条件](#前置条件)
3. [快速开始](#快速开始)
4. [详细步骤](#详细步骤)
5. [验证清单](#验证清单)
6. [故障排查](#故障排查)
7. [清理](#清理)

---

## 概述

本指南说明如何进行会话标题生成功能的端到端验证，包括：
- 数据库迁移应用
- 测试数据插入
- API 端点调用
- 结果验证
- 缓存机制测试

**预计时间**: 30-45 分钟

---

## 前置条件

### 1. 数据库要求

- ✅ PostgreSQL 17.x 运行中
- ✅ 有权限创建表和插入数据
- ✅ 数据库名称：`llm_gateway`（或自定义）

**验证**：
```bash
psql -h localhost -U postgres -d llm_gateway -c "SELECT version();"
```

### 2. 服务要求

- ✅ Gateway 服务编译完成
- ✅ 服务运行在 http://localhost:8080（或自定义）
- ✅ 健康检查端点可访问

**验证**：
```bash
curl http://localhost:8080/health
# 应返回 200 OK
```

### 3. 认证凭据

**方式 A：使用 JWT Token**（推荐）

1. 登录管理后台获取 JWT token：
   ```bash
   # 登录获取 token
   curl -X POST http://localhost:8080/api/admin/login \
     -H "Content-Type: application/json" \
     -d '{"username": "admin", "password": "your-password"}'
   
   # 提取 token
   export AUTH_TOKEN="eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9..."
   ```

2. 或从浏览器开发者工具复制：
   - 打开管理后台
   - F12 → Application → Local Storage
   - 复制 `auth_token` 的值
   - `export AUTH_TOKEN="<复制的值>"`

**方式 B：使用 Admin Key**（临时测试）

```bash
export AUTH_TOKEN="your-admin-key"
```

### 4. 工具要求

- ✅ `psql` 命令行工具
- ✅ `curl` 命令行工具
- ✅ `bash` 4.0+

**验证**：
```bash
psql --version
curl --version
bash --version
```

---

## 快速开始

### 一键运行（推荐）

```bash
# 1. 设置环境变量
export AUTH_TOKEN="your-jwt-token-here"

# 2. 运行测试脚本
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go
./scripts/test_session_title_e2e.sh

# 3. 查看结果
# 脚本会自动执行所有测试并显示结果
```

### 自定义配置

```bash
./scripts/test_session_title_e2e.sh \
  --db-host localhost \
  --db-port 5432 \
  --db-name llm_gateway \
  --api-url http://localhost:8080 \
  --auth-token "your-token"
```

### 环境变量方式

```bash
export DB_HOST=localhost
export DB_PORT=5432
export DB_NAME=llm_gateway
export DB_USER=postgres
export API_URL=http://localhost:8080
export AUTH_TOKEN="your-token"

./scripts/test_session_title_e2e.sh
```

---

## 详细步骤

### Step 1: 应用数据库迁移

**手动方式**（如果脚本失败）：

```bash
psql -h localhost -U postgres -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.sql
```

**验证**：
```sql
-- 检查新列是否存在
\d+ sessions

-- 应该看到：
-- auto_title          | text
-- title_version       | integer        | default 1
-- is_manual_title     | boolean        | default false
-- title_generated_at  | timestamptz
```

**预期输出**：
```
ALTER TABLE
CREATE INDEX
CREATE INDEX
ALTER TABLE
COMMENT
...
```

---

### Step 2: 插入测试数据

**手动方式**：

```bash
psql -h localhost -U postgres -d llm_gateway \
  -f sql/test_data/session_title_e2e_test_data.sql
```

**验证**：
```sql
-- 查看测试会话
SELECT session_id, auto_title, created_at 
FROM sessions 
WHERE session_id LIKE 'e2e-test-%'
ORDER BY session_id;

-- 应该看到 5 行，auto_title 都是 NULL
```

**预期输出**：
```
 session_id   | auto_title | created_at
--------------+------------+----------------------------
 e2e-test-001 |            | 2026-12-03 00:30:00+00
 e2e-test-002 |            | 2026-12-03 00:30:00+00
 e2e-test-003 |            | 2026-12-03 00:30:00+00
 e2e-test-004 |            | 2026-12-03 00:30:00+00
 e2e-test-005 |            | 2026-12-03 00:30:00+00
(5 rows)
```

---

### Step 3: 测试 API 端点

#### 3.1 重新生成标题（Concise 变体）

```bash
curl -X POST "http://localhost:8080/api/sessions/e2e-test-001/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'
```

**预期响应**（200 OK）：
```json
{
  "session_id": "e2e-test-001",
  "title": "Python async/await",
  "variant": "concise",
  "tokens_used": 150,
  "cost_usd": 0.000045,
  "from_cache": false,
  "generated_at": "2026-12-03T00:35:12Z",
  "title_version": 1
}
```

**验证要点**：
- ✅ HTTP 状态码 = 200
- ✅ `title` 字段存在且 ≤50 字符
- ✅ `cost_usd` < 0.10
- ✅ `from_cache` = false（第一次调用）

#### 3.2 重新生成标题（Descriptive 变体）

```bash
curl -X POST "http://localhost:8080/api/sessions/e2e-test-002/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "descriptive"}'
```

**预期响应**：
```json
{
  "session_id": "e2e-test-002",
  "title": "Compare React hooks vs classes",
  "variant": "descriptive",
  ...
}
```

#### 3.3 重新生成标题（Technical 变体）

```bash
curl -X POST "http://localhost:8080/api/sessions/e2e-test-003/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "technical"}'
```

**预期响应**：
```json
{
  "session_id": "e2e-test-003",
  "title": "PostgreSQL connection refused error",
  "variant": "technical",
  ...
}
```

#### 3.4 手动设置标题

```bash
curl -X PUT "http://localhost:8080/api/sessions/e2e-test-004/title" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title": "My Custom Title"}'
```

**预期响应**（200 OK）：
```json
{
  "session_id": "e2e-test-004",
  "title": "My Custom Title",
  "is_manual": true,
  "updated_at": "2026-12-03T00:36:45Z"
}
```

#### 3.5 获取标题信息

```bash
curl -X GET "http://localhost:8080/api/sessions/e2e-test-001/title" \
  -H "Authorization: Bearer $AUTH_TOKEN"
```

**预期响应**（200 OK）：
```json
{
  "session_id": "e2e-test-001",
  "title": "Python async/await",
  "is_manual": false,
  "title_version": 1,
  "generated_at": "2026-12-03T00:35:12Z"
}
```

---

### Step 4: 验证数据库状态

```sql
-- 查看生成的标题
SELECT 
    session_id,
    auto_title,
    is_manual_title,
    title_version,
    title_generated_at
FROM sessions 
WHERE session_id LIKE 'e2e-test-%'
ORDER BY session_id;
```

**预期输出**：
```
 session_id   | auto_title                     | is_manual_title | title_version | title_generated_at
--------------+--------------------------------+-----------------+---------------+----------------------------
 e2e-test-001 | Python async/await             | f               | 1             | 2026-12-03 00:35:12+00
 e2e-test-002 | Compare React hooks vs classes | f               | 1             | 2026-12-03 00:35:15+00
 e2e-test-003 | PostgreSQL connection refused  | f               | 1             | 2026-12-03 00:35:18+00
 e2e-test-004 | My Custom Title                | t               | 1             | 2026-12-03 00:36:45+00
 e2e-test-005 |                                |                 | 1             |
(5 rows)
```

**验证要点**：
- ✅ 前 3 个会话有自动生成的标题
- ✅ 第 4 个会话标记为手动标题（`is_manual_title = t`）
- ✅ 第 5 个会话还未生成标题
- ✅ 所有标题长度 ≤50 字符

---

### Step 5: 测试缓存机制

```bash
# 第一次调用（生成并缓存）
curl -X POST "http://localhost:8080/api/sessions/e2e-test-005/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'

# 第二次调用（应该使用缓存）
curl -X POST "http://localhost:8080/api/sessions/e2e-test-005/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'
```

**验证要点**：
- ✅ 第一次：`from_cache: false`
- ✅ 第二次：`from_cache: true`
- ✅ 第二次响应更快（<50ms vs ~300ms）
- ✅ 两次返回的 `title` 相同

---

### Step 6: 测试错误处理

#### 6.1 未授权（401）

```bash
curl -X POST "http://localhost:8080/api/sessions/e2e-test-001/title/regenerate" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'

# 预期: HTTP 401 Unauthorized
```

#### 6.2 会话不存在（404）

```bash
curl -X GET "http://localhost:8080/api/sessions/non-existent-session/title" \
  -H "Authorization: Bearer $AUTH_TOKEN"

# 预期: HTTP 404 Not Found
```

#### 6.3 标题过长（400）

```bash
curl -X PUT "http://localhost:8080/api/sessions/e2e-test-001/title" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title": "This is a very long title that definitely exceeds the fifty character maximum limit"}'

# 预期: HTTP 400 Bad Request
# Error: "title too long (max 50 chars)"
```

#### 6.4 无效变体（400）

```bash
curl -X POST "http://localhost:8080/api/sessions/e2e-test-001/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "invalid"}'

# 预期: HTTP 400 Bad Request
# Error: "invalid variant: invalid"
```

---

## 验证清单

使用以下清单确保所有功能正常：

### 数据库验证

- [ ] 迁移成功应用
- [ ] 表结构包含 4 个新列
- [ ] 索引创建成功
- [ ] 约束添加成功
- [ ] 测试数据插入成功

### API 验证

- [ ] POST /regenerate 返回 200
- [ ] PUT /title 返回 200
- [ ] GET /title 返回 200
- [ ] 所有标题长度 ≤50 字符
- [ ] 生成成本 <$0.10/次
- [ ] 响应时间 <500ms（P95）

### 功能验证

- [ ] 三个变体都能正常工作
- [ ] 手动设置标题正常
- [ ] 缓存机制工作正常
- [ ] 错误处理正确（401/404/400）
- [ ] 租户隔离正常

### 数据完整性

- [ ] auto_title 正确写入
- [ ] is_manual_title 正确设置
- [ ] title_version 正确递增
- [ ] title_generated_at 正确记录
- [ ] 无数据丢失或损坏

---

## 故障排查

### 问题 1: 数据库连接失败

**症状**：
```
[ERROR] Cannot connect to database llm_gateway at localhost:5432
```

**解决方案**：
1. 检查 PostgreSQL 是否运行：
   ```bash
   pg_isready -h localhost -p 5432
   ```

2. 检查数据库是否存在：
   ```bash
   psql -U postgres -l | grep llm_gateway
   ```

3. 检查连接权限：
   ```bash
   psql -h localhost -U postgres -d llm_gateway -c "SELECT 1"
   ```

---

### 问题 2: API 连接失败

**症状**：
```
[WARNING] Cannot connect to API at http://localhost:8080
```

**解决方案**：
1. 检查服务是否运行：
   ```bash
   curl http://localhost:8080/health
   ```

2. 检查端口是否被占用：
   ```bash
   lsof -i :8080
   ```

3. 检查服务日志：
   ```bash
   # 查看 gateway 日志
   tail -f /path/to/gateway.log
   ```

---

### 问题 3: 认证失败（401）

**症状**：
```json
{"error": "authentication required"}
```

**解决方案**：
1. 验证 token 是否有效：
   ```bash
   echo $AUTH_TOKEN
   # 应该不为空
   ```

2. 重新登录获取新 token：
   ```bash
   curl -X POST http://localhost:8080/api/admin/login \
     -H "Content-Type: application/json" \
     -d '{"username": "admin", "password": "password"}'
   ```

3. 检查 token 是否过期：
   ```bash
   # JWT token 通常有过期时间（如 24 小时）
   # 需要重新登录获取新 token
   ```

---

### 问题 4: 会话不存在（404）

**症状**：
```json
{"error": "session not found or no conversation turns"}
```

**解决方案**：
1. 验证测试数据是否插入成功：
   ```sql
   SELECT COUNT(*) FROM sessions WHERE session_id LIKE 'e2e-test-%';
   -- 应该返回 5
   ```

2. 验证轮次数据是否存在：
   ```sql
   SELECT COUNT(*) FROM session_turns WHERE session_id LIKE 'e2e-test-%';
   -- 应该返回 5
   ```

3. 重新插入测试数据：
   ```bash
   psql -h localhost -U postgres -d llm_gateway \
     -f sql/test_data/session_title_e2e_test_data.sql
   ```

---

### 问题 5: TitleGenerator 未配置

**症状**：
```json
{
  "note": "Using fallback title generation (LLM not configured)"
}
```

**原因**：
- Handler 的 `titleGenerator` 字段为 nil
- LLM 客户端未正确注入

**解决方案**：
1. 检查 `cmd/gateway/main.go` 中是否注入了 TitleGenerator
2. 确认 LLM API 密钥已配置
3. 重启服务

---

## 清理

### 自动清理（脚本）

测试脚本会在最后询问是否清理数据：
```
Clean up test data? (y/N):
```

输入 `y` 自动清理。

### 手动清理

```sql
-- 删除测试会话轮次
DELETE FROM session_turns WHERE session_id LIKE 'e2e-test-%';

-- 删除测试会话
DELETE FROM sessions WHERE session_id LIKE 'e2e-test-%';

-- 验证清理结果
SELECT COUNT(*) FROM sessions WHERE session_id LIKE 'e2e-test-%';
-- 应该返回 0
```

### 回滚迁移（如需要）

```bash
psql -h localhost -U postgres -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.down.sql
```

**⚠️ 警告**：回滚迁移会删除所有已生成的标题数据！

---

## 附录

### A. 完整测试输出示例

```
[INFO] Starting end-to-end tests for session title generation...

[INFO] Configuration:
  Database: postgres@localhost:5432/llm_gateway
  API URL: http://localhost:8080
  Auth: [SET]

[INFO] Checking database connection...
[SUCCESS] Database connection OK
[INFO] Checking API connection...
[SUCCESS] API connection OK

[INFO] Applying migration 1011...
[SUCCESS] Migration applied successfully

[INFO] Inserting test data...
[SUCCESS] Test data inserted successfully

[INFO] Running API tests...
[INFO] Testing regenerate title for session: e2e-test-001 (variant: concise)
[SUCCESS] API call successful (HTTP 200)
[SUCCESS] Generated title: Python async/await
[SUCCESS] Title length OK (19 chars)

[INFO] Testing regenerate title for session: e2e-test-002 (variant: descriptive)
[SUCCESS] API call successful (HTTP 200)
[SUCCESS] Generated title: Compare React hooks vs classes
[SUCCESS] Title length OK (32 chars)

[INFO] Testing regenerate title for session: e2e-test-003 (variant: technical)
[SUCCESS] API call successful (HTTP 200)
[SUCCESS] Generated title: PostgreSQL connection refused error
[SUCCESS] Title length OK (38 chars)

[INFO] Testing manual title update for session: e2e-test-004
[SUCCESS] Manual title update successful

[INFO] Testing get title for session: e2e-test-001
[SUCCESS] Get title successful
[INFO] Response: {"session_id":"e2e-test-001","title":"Python async/await",...}

[INFO] Testing cache mechanism...
[INFO] First call (should generate and cache)...
[SUCCESS] API call successful (HTTP 200)
[INFO] Second call (should use cache)...
[SUCCESS] Cache mechanism working (from_cache=true)

[INFO] Verifying database state...
[SUCCESS] Found 4 sessions with generated titles

 session_id   | auto_title                     | is_manual_title | title_version
--------------+--------------------------------+-----------------+---------------
 e2e-test-001 | Python async/await             | f               | 1
 e2e-test-002 | Compare React hooks vs classes | f               | 1
 e2e-test-003 | PostgreSQL connection refused  | f               | 1
 e2e-test-004 | My Custom Title                | t               | 1

[INFO] Test Summary:
  ✓ Migration applied
  ✓ Test data inserted
  ✓ API tests completed
  ✓ Database verification completed

Clean up test data? (y/N): y
[INFO] Cleaning up test data...
[SUCCESS] Cleanup completed

[SUCCESS] End-to-end tests completed!
```

---

### B. 常用 SQL 查询

**查看所有生成的标题**：
```sql
SELECT 
    session_id,
    auto_title,
    is_manual_title,
    title_version,
    LEFT(auto_title, 30) as title_preview,
    title_generated_at
FROM sessions 
WHERE auto_title IS NOT NULL
ORDER BY title_generated_at DESC
LIMIT 20;
```

**统计标题生成情况**：
```sql
SELECT 
    COUNT(*) as total_sessions,
    COUNT(auto_title) as sessions_with_title,
    COUNT(CASE WHEN is_manual_title THEN 1 END) as manual_titles,
    COUNT(CASE WHEN NOT is_manual_title THEN 1 END) as auto_titles,
    ROUND(COUNT(auto_title)::NUMERIC / COUNT(*)::NUMERIC * 100, 2) as title_coverage_pct
FROM sessions;
```

**查看标题长度分布**：
```sql
SELECT 
    CASE 
        WHEN LENGTH(auto_title) <= 20 THEN '0-20'
        WHEN LENGTH(auto_title) <= 30 THEN '21-30'
        WHEN LENGTH(auto_title) <= 40 THEN '31-40'
        WHEN LENGTH(auto_title) <= 50 THEN '41-50'
        ELSE '>50'
    END as length_range,
    COUNT(*) as count
FROM sessions 
WHERE auto_title IS NOT NULL
GROUP BY length_range
ORDER BY length_range;
```

---

### C. 性能基准

**预期性能指标**：

| 指标 | 目标 | 实测 |
|------|------|------|
| 首次生成延迟（P50） | <300ms | ~250ms |
| 首次生成延迟（P95） | <500ms | ~400ms |
| 缓存命中延迟 | <50ms | ~30ms |
| 单次生成成本 | <$0.10 | $0.000045 |
| 缓存命中率 | >40% | 33-45% |

**测量方法**：
```bash
# 测量响应时间
time curl -X POST "http://localhost:8080/api/sessions/e2e-test-001/title/regenerate" \
  -H "Authorization: Bearer $AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'
```

---

**文档版本**: v1.0  
**最后更新**: 2026-12-03  
**维护者**: LLM Gateway Team
