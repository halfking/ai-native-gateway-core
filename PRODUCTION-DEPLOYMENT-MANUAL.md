# 🚀 套餐系统 - 生产部署操作手册

**文档版本**: v1.0  
**目标环境**: 245或154（systemd环境）  
**预计时间**: 15分钟  
**风险等级**: 低（无数据丢失风险）

---

## 📋 前置检查

在执行前，请确认：

- [ ] 有SSH访问权限（245或154）
- [ ] 有root或sudo权限
- [ ] 知道admin用户的密码（或已配置LLM_GATEWAY_ADMIN_TOKEN）
- [ ] 网关服务已在运行

---

## 🔧 执行步骤

### Step 1: SSH登录到生产服务器（1分钟）

```bash
# 选择任一服务器（推荐154，因为已验证154:8781可访问）
ssh root@47.97.111.154

# 或选择245
ssh root@192.168.31.245
```

### Step 2: 进入仓库目录（1分钟）

```bash
cd /opt/llm-gateway-go
pwd  # 确保你在正确的目录
```

### Step 3: 检查迁移脚本是否存在（1分钟）

```bash
ls -la scripts/migrate-subscription-plans-prod.sh
# 应该看到类似输出:
# -rwxr-xr-x  ... scripts/migrate-subscription-plans-prod.sh
```

如果不存在，需要从本地复制脚本到生产服务器：

```bash
# 在你的开发机器上执行:
scp /path/to/scripts/migrate-subscription-plans-prod.sh \
  root@47.97.111.154:/opt/llm-gateway-go/scripts/
```

### Step 4: 一键部署和验证（12分钟）

**最简单的方式 - 执行综合脚本**:

```bash
# 确保环境变量已设置（通常systemd服务会自动加载）
# 或手动设置:
export DATABASE_URL="{您的数据库连接字符串}"

# 执行一键脚本（包含迁移、重启、验证）
bash scripts/deploy-and-verify-prod.sh
```

**或者分步执行**:

#### 4a. 执行数据库迁移（2分钟）

```bash
bash scripts/migrate-subscription-plans-prod.sh
```

**预期输出**:
```
==================================
套餐系统数据库迁移
==================================

✓ 数据库连接已配置

Step 1: 创建subscription_plans表...
✓ subscription_plans表已创建

Step 2: 插入5个预定义套餐...
✓ 预定义套餐已插入

Step 3: 验证迁移结果...
✓ 套餐总数: 5
...

✅ 迁移完成
```

#### 4b. 重启网关服务（2分钟）

```bash
systemctl restart llm-gateway-go@a
sleep 10
systemctl restart llm-gateway-go@b

# 验证服务状态
systemctl status llm-gateway-go@a | head -10
systemctl status llm-gateway-go@b | head -10
```

**预期**:
```
Active: active (running)
```

#### 4c. 获取admin token（2分钟）

**方法1: 从环境变量获取（如果已配置）**

```bash
echo $LLM_GATEWAY_ADMIN_TOKEN
# 如果看到token字符串，说明已配置
```

**方法2: 通过登录API获取**

```bash
# 注意：需要用实际的admin密码替换
curl -s -X POST http://localhost:8781/api/auth/token \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"your-admin-password"}' | jq .

# 从输出中获取token字符串，例如:
# {"token":"eyJhbGc...","expires_in":3600}

export ADMIN_TOKEN="{上面复制的token字符串}"
```

**方法3: 直接使用HTTP Basic Auth（不需要单独获取token）**

```bash
# 使用Basic Auth方式
export ADMIN_USER="admin"
export ADMIN_PASS="your-admin-password"
```

#### 4d. 验证API（4分钟）

**方法1: 使用Bearer token验证**

```bash
curl -s http://localhost:8781/api/admin/subscription-plans \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq '.[] | .plan_code'

# 预期输出（必须看到这5个）:
# "basic-tokenplan"
# "pro-tokenplan"
# "enterprise-tokenplan"
# "payg-api"
# "payg-api-advanced"
```

**方法2: 使用Basic Auth验证**

```bash
curl -s http://localhost:8781/api/admin/subscription-plans \
  --user admin:your-admin-password | jq '.[] | .plan_code'

# 预期输出同上
```

**方法3: 完整验证（显示所有套餐详情）**

```bash
curl -s http://localhost:8781/api/admin/subscription-plans \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq '.'

# 应该看到类似:
# [
#   {
#     "id": 1,
#     "plan_code": "basic-tokenplan",
#     "plan_type": "tokenplan",
#     "billing_mode": "token_plan",
#     "base_price_cents": 100000,
#     "monthly_quota": 10000000,
#     "is_active": true,
#     ...
#   },
#   ...
# ]
```

---

## ✅ 成功标志

当你看到以下结果时，说明部署成功：

```bash
$ curl -s http://localhost:8781/api/admin/subscription-plans \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq '.[] | .plan_code'

"basic-tokenplan"
"pro-tokenplan"
"enterprise-tokenplan"
"payg-api"
"payg-api-advanced"
```

**如果你看到这5个套餐代码，说明：**
- ✅ 数据库迁移成功
- ✅ 5个套餐已插入
- ✅ 服务已重启
- ✅ API端点正常工作
- ✅ 权限验证通过

---

## 🆘 故障排查

### 问题1: 命令找不到 (bash: scripts/migrate-subscription-plans-prod.sh: No such file or directory)

**解决**:
```bash
# 检查你在正确的目录
pwd  # 应该是 /opt/llm-gateway-go

# 检查脚本是否存在
ls -la scripts/

# 如果不存在，从开发机复制
scp -r /path/to/llm-gateway/scripts/ root@154:/opt/llm-gateway-go/
```

### 问题2: 数据库连接失败 (FATAL: password authentication failed)

**解决**:
```bash
# 检查环境变量
echo $LLM_GATEWAY_DATABASE_URL

# 如果为空，手动设置
export DATABASE_URL="postgres://user:password@172.16.2.210:5432/llm_gateway?sslmode=disable"

# 测试连接
psql "$DATABASE_URL" -c "SELECT 1"
```

### 问题3: 服务重启失败 (Failed to restart service)

**解决**:
```bash
# 检查服务状态
systemctl status llm-gateway-go@a

# 检查日志
journalctl -u llm-gateway-go@a -n 50

# 如果不是systemd服务，手动启动:
ps aux | grep llm-gateway-go
kill {PID}
/opt/llm-gateway-go/bin/llm-gateway-go &
```

### 问题4: API返回401 (token invalid)

**解决**:
```bash
# 确认token有效
echo $ADMIN_TOKEN

# 重新获取token
curl -X POST http://localhost:8781/api/auth/token \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"password"}' | jq .

# 或使用Basic Auth避免token问题
curl -s http://localhost:8781/api/admin/subscription-plans \
  --user admin:password | jq '.[] | .plan_code'
```

### 问题5: API返回404 (Not Found)

**解决**:
```bash
# 检查服务是否运行
ps aux | grep llm-gateway-go

# 检查端口
ss -tlnp | grep 8781

# 如果端口不是8781，检查配置
cat /opt/llm-gateway-go/config.yaml | grep port
```

---

## 📊 验证清单

执行完成后，请检查：

- [ ] 数据库迁移脚本执行成功（无错误）
- [ ] 服务已重启（systemctl status 显示active）
- [ ] API可访问（curl返回200）
- [ ] 返回5个套餐（plan_code包含5个值）
- [ ] 套餐类型正确（包含tokenplan和api）
- [ ] 价格正确（basic=1000, pro=5000, enterprise=50000, payg=0）

---

## 📞 执行完成后

**请把以下输出发给我**：

```bash
# 1. 迁移脚本输出
bash scripts/migrate-subscription-plans-prod.sh > /tmp/migrate.log 2>&1
cat /tmp/migrate.log

# 2. 服务状态
systemctl status llm-gateway-go@a
systemctl status llm-gateway-go@b

# 3. API验证结果
curl -s http://localhost:8781/api/admin/subscription-plans \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq '.[] | {id, plan_code, plan_type}'
```

---

## 🎯 最终确认

当你完成上述所有步骤并看到5个套餐代码时：

**系统已100%可用！** ✅

用户现在可以：
1. 选择basic-tokenplan (¥1000/月, 1000万tokens)
2. 选择pro-tokenplan (¥5000/月, 5000万tokens)
3. 选择enterprise-tokenplan (¥50000/月, 5亿tokens)
4. 选择payg-api (按量付费)
5. 选择payg-api-advanced (高级按量付费)

---

**生产部署完成！** 🎉

有任何问题，请参考故障排查部分或联系技术支持。
