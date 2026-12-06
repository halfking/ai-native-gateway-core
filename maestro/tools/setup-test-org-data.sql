-- setup-test-org-data.sql
-- 为 Maestro 组织管理测试创建测试数据
-- 用法: psql -h <host> -U <user> -d <database> -f maestro/tools/setup-test-org-data.sql
--
-- 功能：
-- 1. 创建两个测试组织（test-org-1, test-org-2）
-- 2. 创建两个测试用户（分别属于不同组织）
-- 3. 使用 ID 范围 9001-9999 避免与生产数据冲突
--
-- 注意：
-- - 密码哈希需要在外部生成（使用 bcrypt）
-- - 执行前请确认 ID 范围未被占用
-- - 仅在测试环境执行

BEGIN;

-- 检查 ID 是否已被占用
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM organizations WHERE id BETWEEN 9001 AND 9099) THEN
    RAISE EXCEPTION 'ID range 9001-9099 already in use in organizations table';
  END IF;
  IF EXISTS (SELECT 1 FROM users WHERE id BETWEEN 9001 AND 9099) THEN
    RAISE EXCEPTION 'ID range 9001-9099 already in use in users table';
  END IF;
END $$;

-- 创建测试组织
INSERT INTO organizations (id, name, tenant_id, created_at, updated_at) VALUES
  (9001, 'test-org-1', 'default', NOW(), NOW()),
  (9002, 'test-org-2', 'default', NOW(), NOW());

-- 创建测试用户
-- 注意：password_hash 需要替换为实际的 bcrypt 哈希值
-- 生成方法：echo -n "test-password" | bcrypt-cli
-- 或使用 Python: import bcrypt; bcrypt.hashpw(b"test-password", bcrypt.gensalt()).decode()
--
-- 下面的哈希对应密码 "TestPassword123!"
-- bcrypt 生成示例（需要实际运行以下命令）：
-- python3 -c "import bcrypt; print(bcrypt.hashpw(b'TestPassword123!', bcrypt.gensalt()).decode())"
INSERT INTO users (
  id,
  username,
  tenant_id,
  org_id,
  role,
  display_name,
  email,
  password_hash,
  enabled,
  created_at,
  updated_at
) VALUES
  (
    9001,
    'test-user-org-1',
    'default',
    9001,
    'user',
    'Test User Org 1',
    '[REDACTED:email:1]',
    '$2b$12$REPLACE_WITH_ACTUAL_BCRYPT_HASH',  -- ⚠️ 需要替换
    true,
    NOW(),
    NOW()
  ),
  (
    9002,
    'test-user-org-2',
    'default',
    9002,
    'user',
    'Test User Org 2',
    '[REDACTED:email:2]',
    '$2b$12$REPLACE_WITH_ACTUAL_BCRYPT_HASH',  -- ⚠️ 需要替换
    true,
    NOW(),
    NOW()
  );

-- 验证数据已创建
SELECT 'Organizations created:' AS status;
SELECT id, name, tenant_id FROM organizations WHERE id BETWEEN 9001 AND 9099;

SELECT 'Users created:' AS status;
SELECT id, username, tenant_id, org_id, role FROM users WHERE id BETWEEN 9001 AND 9099;

COMMIT;

-- 执行后输出
\echo '✓ Test data setup completed'
\echo 'Organizations: test-org-1 (9001), test-org-2 (9002)'
\echo 'Users: test-user-org-1 (9001), test-user-org-2 (9002)'
\echo '⚠️  Remember to update password hashes before using test users'
