# Post-Deployment Verification Steps

## 部署后验证清单 - 2026-12-02

### 1. 211 环境验证

#### 1.1 检查部署状态
```bash
# 检查容器状态
ssh 211 "docker ps | grep llm-gateway-211"

# 检查 nginx upstream 配置
ssh 211 "cat /etc/nginx/conf.d/ns-gateway-211.conf | grep -A 2 upstream"

# 检查健康状态
curl http://192.168.31.211/healthz
```

#### 1.2 检查日志
```bash
# 查看最新日志
ssh 211 "docker logs --tail 50 llm-gateway-211-a"
ssh 211 "docker logs --tail 50 llm-gateway-211-b"

# 检查启动日志中的关键信息
ssh 211 "docker logs llm-gateway-211-<active-slot> 2>&1 | grep -E '(build_seq|git_sha|started)'"
```

#### 1.3 功能验证：通过 UI 创建本地供应商

**测试场景**：验证新功能是否工作

```bash
# 准备：获取 admin token
# (从 ~/.llm-gateway-211.env 获取 DD_ADMIN_PASSWORD)

# 测试1：获取本地目录
curl -X GET "http://192.168.31.211/api/admin/provider-catalog?kind=local" \
  -H "Authorization: Bearer <admin-token>" \
  | jq '.items[] | {code, base_url_template, capabilities}'

# 测试2：创建本地供应商 (ollama)
curl -X POST "http://192.168.31.211/api/admin/providers" \
  -H "Authorization: Bearer <admin-token>" \
  -H "Content-Type: application/json" \
  -d '{
    "catalog_code": "local-ollama",
    "display_name": "本地 Ollama 测试"
  }' | jq '.'

# 预期结果：
# - 返回 HTTP 200 (不再是 400)
# - base_url 应该是渲染后的地址：http://host.docker.internal:11434/v1
# - 不应该包含 {host} 或 {port} 占位符

# 测试3：验证供应商列表
curl -X GET "http://192.168.31.211/api/admin/providers?kind=local" \
  -H "Authorization: Bearer <admin-token>" \
  | jq '.items[] | {id, code, base_url, kind}'
```

#### 1.4 回归测试：现有功能不受影响

```bash
# 测试云供应商创建（确保不受影响）
curl -X POST "http://192.168.31.211/api/admin/providers" \
  -H "Authorization: Bearer <admin-token>" \
  -H "Content-Type: application/json" \
  -d '{
    "catalog_code": "openai",
    "display_name": "OpenAI 测试",
    "base_url": "https://api.openai.com/v1"
  }' | jq '.'

# 预期：正常创建，base_url 应该保持原样
```

### 2. 245 环境验证

#### 2.1 部署前检查
```bash
# 检查当前版本
ssh 245 "cat /opt/llm-gateway-245/current/version.json"

# 检查服务状态
ssh 245 "systemctl status llm-gateway-245"
```

#### 2.2 部署
```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go-3
bash scripts/deploy-245.sh
```

#### 2.3 部署后验证
```bash
# 检查新版本
ssh 245 "cat /opt/llm-gateway-245/current/version.json"

# 检查健康状态
curl http://192.168.31.245/healthz

# 功能测试（同211）
curl -X GET "http://192.168.31.245/api/admin/provider-catalog?kind=local" \
  -H "Authorization: Bearer <admin-token>" \
  | jq '.items[] | {code, base_url_template}'
```

### 3. 154 环境验证（生产环境）

#### 3.1 部署前检查
```bash
# 检查当前版本
ssh 154 "cat /opt/llm-gateway-154/current/version.json"

# 检查服务状态
ssh 154 "systemctl status llm-gateway-154"

# 检查访问日志，确认无异常
ssh 154 "tail -100 /var/log/nginx/access.log | grep -E '(4[0-9]{2}|5[0-9]{2})'"
```

#### 3.2 部署（通过252跳板机）
```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go-3
bash scripts/deploy-154.sh
```

#### 3.3 部署后验证
```bash
# 检查新版本
ssh 154 "cat /opt/llm-gateway-154/current/version.json"

# 检查健康状态
curl https://llm.itestu.cn/healthz

# 生产环境仅做只读验证（不创建测试数据）
curl -X GET "https://llm.itestu.cn/api/admin/provider-catalog?kind=local" \
  -H "Authorization: Bearer <prod-admin-token>" \
  | jq '.items[] | {code, base_url_template}'
```

### 4. 监控与告警

#### 4.1 关键指标
- 本地供应商创建成功率（应从 0% 提升到 ~100%）
- 400 错误率（应显著下降）
- base_url 渲染失败的日志（应为 0）

#### 4.2 日志监控
```bash
# 监控相关错误日志
ssh 211 "docker logs -f llm-gateway-211-<active> 2>&1 | grep -E '(invalid port|base_url|template)'"

# 监控创建操作
ssh 211 "docker logs -f llm-gateway-211-<active> 2>&1 | grep 'createProvider'"
```

### 5. 回滚准备

#### 5.1 回滚条件
- 本地供应商创建失败率 > 10%
- 出现新的 500 错误
- 云供应商创建受影响
- 现有供应商功能受影响

#### 5.2 回滚命令
```bash
# 211 回滚（蓝绿切换）
bash scripts/deploy-211.sh --status  # 查看当前活跃槽
# 手动切换到旧槽（通过修改 nginx upstream）

# 245 回滚
ssh 245 "cd /opt/llm-gateway-245 && ln -snf builds/seq-<old> current && systemctl restart llm-gateway-245"

# 154 回滚
ssh 154 "cd /opt/llm-gateway-154 && ln -snf builds/seq-<old> current && systemctl restart llm-gateway-154"
```

### 6. 验收标准

**必须通过的验证项：**

- [x] 代码成功提交到 origin/main
- [ ] 211 部署成功，容器健康
- [ ] 211 上能通过 API 创建本地供应商（不再返回 400）
- [ ] 211 上创建的供应商 base_url 已正确渲染（包含 host.docker.internal）
- [ ] 245 部署成功，服务健康
- [ ] 245 上功能验证通过
- [ ] 154 部署成功，服务健康
- [ ] 154 上只读验证通过
- [ ] 无新增错误日志
- [ ] 现有功能不受影响（云供应商创建正常）

**预期改进：**

- 本地供应商创建 400 错误 → 0
- 用户可以通过 UI 添加本地模型
- 容器化部署下地址正确使用 host.docker.internal
- 原生部署下地址正确使用 127.0.0.1（向后兼容）
