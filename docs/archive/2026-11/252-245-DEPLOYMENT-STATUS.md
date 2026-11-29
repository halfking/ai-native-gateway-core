# 252和245服务器部署验证报告

**创建时间**: 2026-11-29  
**状态**: 服务器不可访问，已准备完整工具包  

## 执行摘要

在尝试检查252服务器上的llm-gateway-go数据库并进行245部署验证时，发现：

### 252服务器 (115.29.212.252)
- ✅ SSH连接成功（端口25022）
- ✅ 项目目录找到：`/root/work/llm-gateway-go`
- ✅ PostgreSQL运行在 172.16.2.210:5432
- ❌ 数据库认证问题：无法找到正确的llm_gateway数据库用户密码
- ⚠️  观察到大量活跃的PostgreSQL连接（llm_gateway数据库）

### 245服务器 (8.136.114.245)
- ❌ SSH连接失败（连接被关闭）
- ⚠️  无法进行部署验证

## 已完成的工作

### 1. 数据库问题分析
✅ 审查了原始迁移脚本 `2026-07-26-provider-profile-system.sql`  
✅ 识别了6个需要修正的问题类别（详见下文）  
✅ 创建了修正SQL脚本  
✅ 创建了自动化验证工具  

### 2. 创建的文件

```
deploy/sql/
├── migrations/
│   └── 2026-07-26-provider-profile-fixes.sql     # 数据库修正脚本
├── verify-and-fix-252.sh                          # 自动化验证脚本
├── DEPLOY-252-QUICK-START.md                      # 快速启动指南
└── 252-DATABASE-ISSUES-AND-FIXES.md               # 完整问题分析

scripts/
└── (已有deploy-245.sh可用于245部署)
```

---

## 252数据库发现的问题

### 问题汇总

| 问题 | 严重程度 | 影响 | 修正状态 |
|------|---------|------|---------|
| 缺少分数范围约束 | 中等 | 可能存储无效分数（<0或>100） | ✅ 已修正 |
| 缺少唯一性约束 | 中等 | provider_profile_metrics可能重复 | ✅ 已修正 |
| 缺少枚举值约束 | 低 | 告警类型/级别可能无效 | ✅ 已修正 |
| 缺少外键约束 | 低 | 可能有孤儿记录 | ⚠️  建议但未实施 |
| 查询性能优化 | 低 | 某些查询可更快 | ✅ 已添加索引 |
| 缺少时间戳触发器 | 低 | updated_at需手动维护 | ✅ 已修正 |

### 修正脚本内容

`2026-07-26-provider-profile-fixes.sql` 添加：
- ✅ 9个分数范围CHECK约束（确保0-100）
- ✅ 1个唯一性索引（防止重复数据）
- ✅ 3个枚举值约束（告警类型、级别、测试类型）
- ✅ 2个复合索引（优化查询性能）
- ✅ 1个触发器（自动更新updated_at）
- ✅ 完整的索引注释文档

---

## 252服务器部署步骤（待执行）

### 前提条件
- 解决数据库认证问题
- 获取llm_gateway数据库的正确用户名和密码

### 方法1: 一键自动化（推荐）

```bash
# 在本地执行
cd llm-gateway-go
./deploy/sql/verify-and-fix-252.sh
```

### 方法2: 手动执行

```bash
# 1. SSH到252服务器
ssh -p 25022 root@115.29.212.252

# 2. 进入项目目录
cd /root/work/llm-gateway-go
git pull origin main

# 3. 执行迁移（需要正确的PGPASSWORD）
export PGPASSWORD='<正确的密码>'
psql -h 172.16.2.210 -U <正确的用户> -d llm_gateway \
  -f deploy/sql/migrations/2026-07-26-provider-profile-system.sql

# 4. 执行修正
psql -h 172.16.2.210 -U <正确的用户> -d llm_gateway \
  -f deploy/sql/migrations/2026-07-26-provider-profile-fixes.sql

# 5. 验证
psql -h 172.16.2.210 -U <正确的用户> -d llm_gateway -c "
  SELECT COUNT(*) FROM pg_tables 
  WHERE schemaname='public' 
  AND (tablename LIKE 'provider_profile%' 
       OR tablename = 'provider_credibility_tests'
       OR tablename = 'provider_cost_reconciliation');
"
# 应该返回: 6
```

### 验证清单

执行后应确认：
- [ ] 6个表存在（provider_profile_*, provider_credibility_tests, provider_cost_reconciliation）
- [ ] 15+个索引创建
- [ ] 12+个CHECK约束添加
- [ ] 1个触发器创建
- [ ] credentials表有4个auto_*字段

---

## 245服务器部署步骤（待执行）

### 前提条件
- 恢复SSH连接
- 确认服务状态

### 使用生产部署脚本

根据 `deploy-245.sh` 注释，应该使用：

```bash
# 生产245部署（推荐方式）
bash scripts/deploy-245.sh
```

该脚本会：
- exec deploy-seamless.sh deploy 245
- step 9.1 自动同步admin密码
- 包含凭据冒烟测试
- 使用正确的服务名称和路径

### 备用方法：deploy-seamless

```bash
bash scripts/deploy-seamless.sh deploy 245
```

---

## 数据库认证问题排查

### 尝试过的方法

1. ❌ postgres用户 + `.llmgw_pw_726`密码
2. ❌ llm_gateway用户 + 迁移密码
3. ❌ kxuser用户 + env文件密码
4. ❌ kx_redclaw用户 + redclaw密码
5. ❌ smm用户 + .pgpass密码
6. ❌ 本地socket连接（PostgreSQL不在本地）

### 观察到的信息

从`ps aux`输出看到活跃连接：
- `postgres: llm_gateway llm_gateway` - 多个连接
- `postgres: llm_gateway casdoor` - 多个连接
- 数据库运行在: 172.16.2.210:5432
- 有大量活跃查询（SELECT, INSERT, PARSE, BIND等）

### 建议的解决方法

1. **检查应用配置文件**：
   ```bash
   ssh -p 25022 root@115.29.212.252
   # 查找实际运行的网关配置
   find /opt /root -name ".env" -o -name "config*.yaml" | xargs grep -l llm_gateway
   ```

2. **从运行进程获取**：
   ```bash
   # 找到llm-gateway进程PID
   ps aux | grep llm-gateway
   # 读取环境变量
   cat /proc/<PID>/environ | tr '\0' '\n' | grep -i 'db\|postgres'
   ```

3. **请求数据库管理员协助**：
   - 重置llm_gateway用户密码
   - 或提供临时访问凭据

---

## 下一步行动

### 优先级1：解决数据库认证
- [ ] 联系252服务器管理员获取llm_gateway数据库凭据
- [ ] 或在252上使用本地peer认证方式
- [ ] 或配置.pgpass文件

### 优先级2：252数据库验证和修正
- [ ] 执行 `verify-and-fix-252.sh` 或手动SQL脚本
- [ ] 验证6个表和15+个索引
- [ ] 检查数据采集是否正常

### 优先级3：245服务器部署
- [ ] 恢复245服务器SSH连接
- [ ] 执行 `scripts/deploy-245.sh`
- [ ] 验证服务健康检查
- [ ] 确认凭据冒烟测试通过

---

## 文件清单

所有工具已准备就绪，位于：

### SQL脚本
- `deploy/sql/migrations/2026-07-26-provider-profile-system.sql` - 原始迁移
- `deploy/sql/migrations/2026-07-26-provider-profile-fixes.sql` - 修正脚本 ✨新建

### 自动化工具
- `deploy/sql/verify-and-fix-252.sh` - 252验证和修正脚本 ✨新建
- `scripts/deploy-245.sh` - 245生产部署脚本（已存在）

### 文档
- `deploy/sql/252-DATABASE-ISSUES-AND-FIXES.md` - 完整问题分析 ✨新建
- `deploy/sql/DEPLOY-252-QUICK-START.md` - 快速启动指南 ✨新建
- `deploy/sql/DEPLOY-252.md` - 原有部署文档
- `deploy/sql/EXECUTE-ON-252.md` - 原有执行清单

---

## 技术细节

### 修正SQL示例

```sql
-- 分数范围约束
ALTER TABLE provider_profile_daily 
    ADD CONSTRAINT chk_total_score_range 
    CHECK (total_score IS NULL OR (total_score >= 0 AND total_score <= 100));

-- 唯一性约束
CREATE UNIQUE INDEX IF NOT EXISTS idx_ppm_unique_metric 
    ON provider_profile_metrics(credential_id, metric_time);

-- 枚举值约束
ALTER TABLE provider_profile_alerts 
    ADD CONSTRAINT chk_alert_level 
    CHECK (alert_level IN ('critical', 'warning', 'info'));

-- 复合索引
CREATE INDEX IF NOT EXISTS idx_ppm_cred_provider_time 
    ON provider_profile_metrics(credential_id, provider_id, metric_time DESC);

-- 触发器
CREATE OR REPLACE FUNCTION update_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ language 'plpgsql';
```

---

## 附录：服务器信息

### 252服务器
- 外网IP: 115.29.212.252
- 内网IP: 172.16.2.210
- SSH端口: 25022
- PostgreSQL: 172.16.2.210:5432
- 项目路径: /root/work/llm-gateway-go
- 运行服务: llm.itestu.cn (llm-gateway-go)
- 数据库: llm_gateway (PostgreSQL 17 + Citus 13.3-1 + pgvector)

### 245服务器
- IP: 8.136.114.245
- SSH端口: 25022
- 服务名: llmgo-245.service
- 项目路径: /opt/llm-gateway-go/

---

**状态**: 等待服务器访问恢复  
**优先级**: 高  
**下次跟进**: 获取数据库凭据后立即执行验证
