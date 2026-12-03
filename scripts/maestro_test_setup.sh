#!/bin/bash
# Maestro 测试快速启动脚本
# 用途：准备测试环境并执行核心验证场景

set -e

# ★★ L309 轮（2026-12-03）：本脚本在【宿主】上编译 Go ⇒ 子进程会往 Go 的
# ★★ 构建缓存里写产物 ⇒ 必须指向【专用缓存】（scripts/lib/gocache.sh 约定；
# ★★ 实测单包 go test ./admin/ 就要 846 MB，见 internal/gocache 包注释）。
# ★★ 【失败安全】：找不到共享入口 ⇒ 不设 GOCACHE（宁可漏隔离，不设垃圾值）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use script
fi

WORKSPACE_DIR="/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor"
TEST_TENANT="test-tenant"
DB_NAME="llmgateway_test"

echo "🚀 Maestro 测试环境准备"
echo "========================"

cd "$WORKSPACE_DIR"

# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
# 步骤 1: 编译验证
# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
echo ""
echo "📦 步骤 1/5: 编译 Gateway..."
if go build ./cmd/gateway; then
    echo "✅ Gateway 编译成功"
else
    echo "❌ Gateway 编译失败，请检查代码"
    exit 1
fi

# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
# 步骤 2: 运行单元测试
# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
echo ""
echo "🧪 步骤 2/5: 运行 OrgMapper 单元测试..."
if go test ./pkg/authplugin/casdoor -run TestOrgMapper -v; then
    echo "✅ OrgMapper 测试全部通过"
else
    echo "❌ OrgMapper 测试失败"
    exit 1
fi

# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
# 步骤 3: 检查数据库连接
# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
echo ""
echo "🗄️  步骤 3/5: 检查数据库连接..."
if psql -U postgres -d postgres -c "SELECT version();" > /dev/null 2>&1; then
    echo "✅ 数据库连接正常"
    
    # 检查测试数据库是否存在
    if psql -U postgres -lqt | cut -d \| -f 1 | grep -qw "$DB_NAME"; then
        echo "✅ 测试数据库 $DB_NAME 已存在"
    else
        echo "⚠️  测试数据库 $DB_NAME 不存在"
        echo "   提示：运行 'createdb $DB_NAME' 创建测试数据库"
    fi
else
    echo "❌ 无法连接到 PostgreSQL"
    echo "   提示：请确保 PostgreSQL 服务已启动"
fi

# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
# 步骤 4: 检查迁移文件
# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
echo ""
echo "📄 步骤 4/5: 检查迁移文件..."
if [ -f "sql/migrations/startup/1011_casdoor_org_mapping.sql" ]; then
    echo "✅ 迁移 1005 文件存在"
    
    # 验证迁移文件语法
    if psql -U postgres -d postgres --dry-run -f sql/migrations/startup/1011_casdoor_org_mapping.sql > /dev/null 2>&1; then
        echo "✅ 迁移 1005 SQL 语法正确"
    else
        echo "⚠️  迁移 1005 SQL 语法验证失败（可能需要实际数据库）"
    fi
else
    echo "❌ 迁移 1005 文件不存在"
    exit 1
fi

# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
# 步骤 5: 生成测试数据 SQL 脚本
# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
echo ""
echo "📝 步骤 5/5: 生成测试数据准备脚本..."

cat > /tmp/maestro_test_data.sql <<'EOF'
-- Maestro 测试数据准备脚本
-- 用途：创建测试组织、用户和映射规则

BEGIN;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1. 创建测试租户（如果不存在）
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
INSERT INTO tenants (code, name, enabled)
VALUES ('test-tenant', '测试租户', true)
ON CONFLICT (code) DO NOTHING;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 2. 创建测试组织
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
INSERT INTO organizations (tenant_id, code, name, description, enabled)
VALUES 
  ('test-tenant', 'org-rd', '研发团队', '研发部门测试组织', true),
  ('test-tenant', 'org-sales', '销售团队', '销售部门测试组织', true),
  ('test-tenant', 'org-ops', '运维团队', '运维部门测试组织', true)
ON CONFLICT (tenant_id, code) DO NOTHING;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 3. 创建组织钱包（三级配额）
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
INSERT INTO org_credit_wallets (tenant_id, org_id, balance_credits, credit_limit_credits, credit_policy)
SELECT 'test-tenant', id, 1000000, 500000, 'warn'
FROM organizations 
WHERE tenant_id = 'test-tenant' 
  AND code IN ('org-rd', 'org-sales', 'org-ops')
ON CONFLICT (tenant_id, org_id) DO NOTHING;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 4. 配置 Casdoor 映射规则
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
INSERT INTO casdoor_org_mapping (tenant_id, source_type, mapping_key, local_org_code, description, enabled)
VALUES 
  ('test-tenant', 'affiliation', 'research-dept', 'org-rd', '研发部门映射规则', true),
  ('test-tenant', 'affiliation', 'sales-dept', 'org-sales', '销售部门映射规则', true),
  ('test-tenant', 'affiliation', 'ops-dept', 'org-ops', '运维部门映射规则', true)
ON CONFLICT (tenant_id, source_type, mapping_key) DO NOTHING;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 5. 创建测试本地用户
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 注意：password_hash 是 'TestPass123!' 的 bcrypt
INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, enabled, org_id)
VALUES 
  ('test-tenant', 'alice-local', '$2a$10$rW8E6Z5H.VxGPQXvPYRGCOwNZy6JEqG0FMvVNR4N4Z2YBXvDjNxCK', 'Alice Local', 'alice@local.test', 'user', true, 
   (SELECT id FROM organizations WHERE tenant_id = 'test-tenant' AND code = 'org-rd' LIMIT 1)),
  ('test-tenant', 'bob-local', '$2a$10$rW8E6Z5H.VxGPQXvPYRGCOwNZy6JEqG0FMvVNR4N4Z2YBXvDjNxCK', 'Bob Local', 'bob@local.test', 'user', true,
   (SELECT id FROM organizations WHERE tenant_id = 'test-tenant' AND code = 'org-sales' LIMIT 1))
ON CONFLICT (tenant_id, username) DO NOTHING;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 6. 验证数据
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
SELECT 
  'Organizations' as entity, 
  COUNT(*) as count 
FROM organizations 
WHERE tenant_id = 'test-tenant'
UNION ALL
SELECT 
  'Org Wallets', 
  COUNT(*) 
FROM org_credit_wallets ocw
JOIN organizations o ON ocw.org_id = o.id
WHERE o.tenant_id = 'test-tenant'
UNION ALL
SELECT 
  'Mapping Rules', 
  COUNT(*) 
FROM casdoor_org_mapping 
WHERE tenant_id = 'test-tenant'
UNION ALL
SELECT 
  'Test Users', 
  COUNT(*) 
FROM users 
WHERE tenant_id = 'test-tenant' AND username LIKE '%-local';

COMMIT;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 验证查询（手动执行）
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- SELECT o.code, o.name, ocw.balance_credits, ocw.credit_limit_credits
-- FROM organizations o
-- LEFT JOIN org_credit_wallets ocw ON o.id = ocw.org_id
-- WHERE o.tenant_id = 'test-tenant';
--
-- SELECT source_type, mapping_key, local_org_code, description
-- FROM casdoor_org_mapping
-- WHERE tenant_id = 'test-tenant';
--
-- SELECT username, display_name, o.code as org_code
-- FROM users u
-- LEFT JOIN organizations o ON u.org_id = o.id
-- WHERE u.tenant_id = 'test-tenant';
EOF

echo "✅ 测试数据脚本已生成: /tmp/maestro_test_data.sql"

# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
# 完成提示
# ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
echo ""
echo "✅ 环境准备完成！"
echo ""
echo "📋 下一步操作："
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "1️⃣  运行迁移 1005（创建 casdoor_org_mapping 表）："
echo "   psql -U postgres -d $DB_NAME < sql/migrations/startup/1011_casdoor_org_mapping.sql"
echo ""
echo "2️⃣  准备测试数据："
echo "   psql -U postgres -d $DB_NAME < /tmp/maestro_test_data.sql"
echo ""
echo "3️⃣  配置 Gateway（三种模式选择一种）："
echo ""
echo "   【模式 A】启用 Casdoor 自动映射（使用 Affiliation）："
echo "   修改配置文件，设置："
echo "     casdoor:"
echo "       org_mapping_enabled: true"
echo "       org_mapping_source: affiliation"
echo "       org_mapping_fail_open: true"
echo ""
echo "   【模式 B】禁用映射（使用本地原生组织管理）："
echo "     casdoor:"
echo "       org_mapping_enabled: false"
echo "       org_mapping_source: disabled"
echo ""
echo "   【模式 C】手动分配模式："
echo "     casdoor:"
echo "       org_mapping_enabled: true"
echo "       org_mapping_source: manual"
echo ""
echo "4️⃣  启动 Gateway："
echo "   ./cmd/gateway/gateway"
echo ""
echo "5️⃣  执行核心测试用例（参考 docs/MAESTRO_TEST_PLAN.md）："
echo "   - 测试用例 2.1.2: Casdoor 首次登录自动映射"
echo "   - 测试用例 2.1.3: 组织归属同步更新"
echo "   - 测试用例 2.3.2: 三级配额验证"
echo "   - 测试用例 3.1.1: 禁用映射模式"
echo ""
echo "📖 完整测试计划文档："
echo "   docs/MAESTRO_TEST_PLAN.md"
echo ""
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
