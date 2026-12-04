# 系统配置功能验证清单

## 快速验证步骤

### 1. 访问页面 (1分钟)

✅ **访问路径：** https://llm.itestu.cn/admin/system-config

**检查项：**
- [ ] 页面正常加载，无404错误
- [ ] 显示三个标签页：时区配置、环境变量、认证配置
- [ ] 页面样式正常，无布局错乱

---

### 2. 时区配置验证 (2分钟)

**步骤：**
1. 点击"时区配置"标签
2. 查看当前时区显示
3. 下拉框选择一个不同的时区
4. 点击"保存时区"

**预期结果：**
- [ ] 当前时区显示为 `Asia/Shanghai +08:00`
- [ ] 下拉框包含19个时区选项
- [ ] 保存后显示"时区保存成功"
- [ ] 页面自动刷新显示新时区

**验证数据库：**
```bash
ssh root@115.29.212.211 "docker exec -i llm-gateway-postgres psql -U postgres -d llm_gateway -c \"SELECT key, value, source FROM settings_kv WHERE key='system.timezone';\""
```

---

### 3. 环境变量验证 (1分钟)

**步骤：**
1. 点击"环境变量"标签
2. 查看各分类的显示

**预期结果：**
- [ ] 显示5个分类：数据库、Redis、存储、服务器、认证
- [ ] 敏感配置显示为 "(已设置，长度 N 字符)"
- [ ] 非敏感配置正常显示实际值
- [ ] 显示总计数量（约10项）

**关键检查：**
- [ ] `LLM_GATEWAY_DATABASE_URL` - 已脱敏
- [ ] `LLM_GATEWAY_REDIS_PASSWORD` - 已脱敏
- [ ] `LLM_GATEWAY_PORT` - 显示 "8080"
- [ ] `LLM_GATEWAY_ENV` - 显示 "production"

---

### 4. 认证配置验证 (3分钟)

**步骤：**
1. 点击"认证配置"标签
2. 查看当前认证模式
3. 查看原生认证用户数
4. （可选）配置Casdoor并测试

**预期结果：**
- [ ] 显示"原生认证"为当前模式（绿色标记）
- [ ] 显示用户数量（>0）
- [ ] Casdoor显示为"未配置"或已配置状态
- [ ] Casdoor表单字段齐全（端点、ID、密钥、组织、应用）

**如果测试Casdoor（可选）：**
- [ ] 填写测试配置
- [ ] 点击"测试连接"
- [ ] 显示测试结果和时间

⚠️ **不要切换认证模式**（除非有明确需求和准备）

---

### 5. API验证 (1分钟)

**测试统一配置API：**

需要先获取有效的session_token，然后：

```bash
# 替换 {YOUR_SESSION_TOKEN} 为实际token
curl -s -X GET 'https://llm.itestu.cn/api/admin/system-config-unified' \
  -H 'Cookie: session_token={YOUR_SESSION_TOKEN}' \
  | jq '.timezone.current, .env_vars.total, .auth_config.mode'
```

**预期输出：**
```json
"Asia/Shanghai"
10
"native"
```

---

### 6. 权限验证 (1分钟)

**步骤：**
1. 使用非super_admin账号尝试访问
2. 或者退出登录状态访问

**预期结果：**
- [ ] 非super_admin账号无法访问（重定向或403）
- [ ] 未登录状态要求登录

---

## 快速回归检查

**原有功能不受影响：**
- [ ] `/admin/settings` 页面仍正常工作
- [ ] 其他管理页面可正常访问
- [ ] 用户登录功能正常

---

## 性能检查

**响应时间：**
- [ ] 页面首次加载 < 3秒
- [ ] 标签页切换 < 500ms
- [ ] 保存操作响应 < 1秒

---

## 问题记录

| 发现时间 | 问题描述 | 严重程度 | 状态 | 备注 |
|---------|---------|---------|------|------|
|         |         |         |      |      |

---

## 验证结论

**验证日期：** ___________  
**验证人员：** ___________

**整体状态：** ⬜ 通过 / ⬜ 不通过 / ⬜ 有保留通过

**签字确认：** ___________

---

## 快速命令参考

**SSH登录211：**
```bash
ssh root@115.29.212.211
```

**查看容器状态：**
```bash
docker ps | grep llm-gateway
```

**查看容器日志：**
```bash
docker logs -f llm-gateway-211 --tail=100
```

**重启容器（如需要）：**
```bash
docker restart llm-gateway-211
```

**数据库查询：**
```bash
docker exec -i llm-gateway-postgres psql -U postgres -d llm_gateway -c "SELECT * FROM settings_kv WHERE key LIKE 'system.%' OR key LIKE 'auth.%';"
```

**回滚命令（如需要）：**
```bash
# 先记录当前commit
git rev-parse HEAD

# 回滚到上一个版本
git revert HEAD
git push origin main

# 重新部署
./scripts/deploy-211.sh
```

---

## 注意事项

⚠️ **切换认证模式前必须：**
1. 在测试环境充分验证
2. Casdoor连接测试通过
3. 准备回滚方案
4. 通知所有相关方
5. 选择低峰期操作
6. 操作后必须重启服务

⚠️ **时区修改影响：**
- 所有时间范围查询
- 统计报表的日切
- 定时任务执行时间

⚠️ **部署注意：**
- 确保前后端版本一致
- 检查数据库迁移是否执行
- 验证静态资源加载正常
