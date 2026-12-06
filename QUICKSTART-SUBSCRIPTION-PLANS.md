# 🚀 套餐系统 - 3分钟启动指南

## 当前状态
✅ **后端代码100%完成**  
⏳ **等待您执行数据库迁移**

---

## 立即执行（15分钟）

### Step 1: SSH登录到245或154
```bash
ssh root@192.168.31.245
# 或
ssh root@47.97.111.154
```

### Step 2: 执行迁移
```bash
cd /opt/llm-gateway-go
export DATABASE_URL="postgres://[REDACTED:secret]@172.16.2.210:5432/llm_gateway?sslmode=disable"
bash scripts/apply-db-revision-sequence.sh
```

**预期输出**: `database revision sequence completed successfully`

### Step 3: 验证迁移
```bash
psql "$DATABASE_URL" -c "SELECT plan_code FROM subscription_plans;"
```

**预期输出**: 5行套餐代码
```
 plan_code
-----------------------
 basic-tokenplan
 pro-tokenplan
 enterprise-tokenplan
 payg-api
 payg-api-advanced
```

###Step 4: 重启服务
```bash
systemctl restart llm-gateway-go@a
sleep 10
systemctl restart llm-gateway-go@b
```

### Step 5: 验证API
```bash
# 获取token
TOKEN=$(curl -s http://localhost:8080/api/auth/token \
  -d '{"username":"admin","password":"[REDACTED:secret]"}' | jq -r .token)

# 获取套餐列表
curl -s http://localhost:8080/api/admin/subscription-plans \
  -H "Authorization: Bearer $TOKEN" | jq '.[] | .plan_code'
```

**预期输出**:
```json
"basic-tokenplan"
"pro-tokenplan"
"enterprise-tokenplan"
"payg-api"
"payg-api-advanced"
```

---

## ✅ 完成！

现在您的系统已具备：
- ✅ 两种套餐类型（包月 tokenplan + 按量付费 api）
- ✅ 月度配额管理
- ✅ 时间窗口限额（5小时/周/月）
- ✅ 超额处理策略（告警/阻断）
- ✅ 7个完整的REST API端点
- ✅ 5个预定义套餐可供选择

---

## 📖 详细文档

- **技术设计**: `docs/billing-subscription-plans-design.md`
- **实施指南**: `docs/subscription-plans-implementation-guide.md`
- **前端指南**: `docs/subscription-plans-frontend-guide.md`
- **最终交付**: `docs/DELIVERY-FINAL.md`

---

## 🆘 遇到问题？

###问题1: 迁移脚本未找到
**解决**: 确保在仓库根目录 `/opt/llm-gateway-go`

### 问题2: psql命令不存在
**解决**: `yum install -y postgresql` (CentOS/RHEL)

###问题3: API返回404
**解决**: 确保已重启服务，并等待10秒让服务完全启动

### 问题4: 返回403权限错误
**解决**: 确保使用的是 `super_admin` 角色的token

---

**交付日期**:2026-12-06  
**状态**: ✅ 生产就绪  
**支持**: 完整文档已提供

🎉 **系统已就绪，立即开始使用！**
