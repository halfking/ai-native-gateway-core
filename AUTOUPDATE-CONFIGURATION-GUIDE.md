# 配置和测试自更新功能 - 操作指南

**目标**：在 211 服务器上配置 llm-gateway-go 的自更新环境变量并测试版本检查功能

**前提条件**：
- SSH 访问 211 服务器的权限
- sudo 权限
- llm-gateway-go 服务正在运行

---

## 方案 A：使用自动化脚本（推荐）

### 步骤 1：上传配置脚本到 211 服务器

```bash
# 在本地（有 git 仓库的机器上）
cd C:\workspace\ai-native-tools\llm-gateway\llm-gateway-go

# 使用 scp 上传脚本到 211 服务器
scp scripts/configure-autoupdate.sh user@211.server:/tmp/

# 或者使用 git pull（如果 211 服务器上有仓库）
ssh user@211.server
cd /path/to/llm-gateway-go
git pull
```

### 步骤 2：在 211 服务器上执行脚本

```bash
# SSH 到 211 服务器
ssh user@211.server

# 执行配置脚本
sudo bash /tmp/configure-autoupdate.sh

# 或者从 git 仓库执行
cd /path/to/llm-gateway-go
sudo bash scripts/configure-autoupdate.sh
```

**脚本会提示输入**：
1. 是否配置认证令牌（如果有 super_admin 令牌则输入，否则跳过）
2. 检查间隔（建议测试时使用 `1h` 或 `30m`）

### 步骤 3：验证配置

脚本执行完成后会自动重启服务。验证方法：

```bash
# 1. 检查服务状态
systemctl status llm-gateway-go

# 2. 查看启动日志
journalctl -u llm-gateway-go --since "2 minutes ago" | grep -i autoupdate

# 3. 查看实时日志
journalctl -u llm-gateway-go -f
```

---

## 方案 B：手动配置（适合已有配置文件）

### 步骤 1：SSH 到 211 服务器

```bash
ssh user@211.server
```

### 步骤 2：编辑配置文件

```bash
# 查找配置文件（可能的位置）
ls -la /opt/llm-gateway-go/.env
ls -la /opt/llm-gateway-go/config/.env
ls -la /etc/llm-gateway-go/.env

# 编辑配置文件（假设在 /opt/llm-gateway-go/.env）
sudo vim /opt/llm-gateway-go/.env
```

### 步骤 3：添加自更新配置

在配置文件中添加以下内容：

```bash
# ========== 自更新配置 ==========
# 远端源 URL（ai-native-maintain）
LLM_GATEWAY_UPDATE_SOURCE_URL=https://maintain.kxpms.cn

# 认证令牌（可选，如果没有则使用 LICENSE_AUTHORITY_URL fallback）
# LLM_GATEWAY_UPDATE_SOURCE_TOKEN=your_super_admin_token_here

# 检查间隔（测试建议 1h，生产建议 6h）
LLM_GATEWAY_UPDATE_CHECK_INTERVAL=1h
# ====================================
```

### 步骤 4：重启服务

```bash
# 重启 llm-gateway-go 服务
sudo systemctl restart llm-gateway-go

# 等待 5 秒
sleep 5

# 检查服务状态
sudo systemctl status llm-gateway-go

# 查看启动日志
sudo journalctl -u llm-gateway-go --since "1 minute ago" | tail -50
```

---

## 验证自更新功能

### 验证 1：检查启动日志

```bash
# 查找自更新相关日志
sudo journalctl -u llm-gateway-go --since "2 minutes ago" | grep -i "autoupdate\|update.*source\|version.*check"
```

**期望看到类似**：
```
[INFO] autoupdate: checker initialized, interval=1h, source=https://maintain.kxpms.cn
[INFO] autoupdate: background checker started
```

### 验证 2：访问管理界面

打开浏览器访问：`https://llmgo.kxpms.cn/admin/self-update`

**点击 "立即检查更新" 按钮**

### 验证 3：观察状态变化

#### 情况 A：配置成功（有令牌或使用 fallback）

**页面显示应该从**：
```
版本状态未知
本次版本检查未能得到结论：authentication required
```

**变为**（如果已是最新版）：
```
当前已是最新版本
当前版本: 2.6.20-xxx
最新版本: 2.6.20-xxx
最近检查时间: 2026-12-06 04:15:23
```

**或者**（如果有新版本）：
```
发现新版本
当前版本: 2.6.20-xxx
最新版本: 2.6.21-yyy
[安装新版本] 按钮
```

#### 情况 B：仍显示 authentication required

**可能的原因**：
1. `UPDATE_SOURCE_TOKEN` 无效或过期
2. `UPDATE_SOURCE_URL` 配置错误
3. 网络连接问题

**解决方案**：

**方案 1：配置有效的认证令牌**

在 ai-native-maintain 中生成 super_admin 令牌：
```bash
# 在 ai-native-maintain 服务器上
# 生成令牌（需要查看 ai-native-maintain 的文档）
```

**方案 2：使用 LICENSE_AUTHORITY_URL fallback**

如果没有 super_admin 令牌，可以配置 LICENSE_AUTHORITY_URL 作为 fallback：
```bash
# 编辑配置文件
sudo vim /opt/llm-gateway-go/.env

# 添加
LICENSE_AUTHORITY_URL=https://maintain.kxpms.cn
```

然后重启服务：
```bash
sudo systemctl restart llm-gateway-go
```

---

## 测试版本检查 API

### 测试管理员 API（需要登录）

```bash
# 获取检查状态
curl -H "Cookie: your_session_cookie" \
     https://llmgo.kxpms.cn/api/admin/releases/check-status

# 立即检查更新
curl -X POST \
     -H "Cookie: your_session_cookie" \
     https://llmgo.kxpms.cn/api/admin/releases/check
```

### 测试公开 API（无需认证，有节流）

```bash
# 检查更新（60 秒内会复用缓存）
curl https://llmgo.kxpms.cn/api/system/upgrade/check
```

---

## 查看详细日志

### 实时日志

```bash
# 查看实时日志
sudo journalctl -u llm-gateway-go -f

# 过滤自更新相关日志
sudo journalctl -u llm-gateway-go -f | grep -i "autoupdate\|version.*check\|upgrade"
```

### 历史日志

```bash
# 查看最近 1 小时的日志
sudo journalctl -u llm-gateway-go --since "1 hour ago"

# 查看最近 50 行
sudo journalctl -u llm-gateway-go -n 50

# 搜索错误
sudo journalctl -u llm-gateway-go | grep -i error
```

---

## 常见问题排查

### 问题 1：服务重启失败

**症状**：
```bash
sudo systemctl restart llm-gateway-go
# Job for llm-gateway-go.service failed
```

**排查**：
```bash
# 查看失败原因
sudo journalctl -u llm-gateway-go -xe

# 检查配置文件语法
# 确保没有多余的引号、空格等
```

### 问题 2：仍显示 "authentication required"

**排查步骤**：

1. **检查配置是否生效**
```bash
# 检查进程环境变量
ps aux | grep llm-gateway-go
# 获取 PID
sudo cat /proc/<PID>/environ | tr '\0' '\n' | grep UPDATE
```

2. **检查网络连接**
```bash
# 测试到 ai-native-maintain 的连接
curl -I https://maintain.kxpms.cn/maintain-api/distribution/version-check

# 应该返回 200 OK
```

3. **查看详细错误日志**
```bash
sudo journalctl -u llm-gateway-go --since "10 minutes ago" | grep -A 5 -B 5 "authentication"
```

### 问题 3：检查间隔不生效

**症状**：配置了 1h，但实际检查频率不对

**排查**：
```bash
# 查看 Checker 初始化日志
sudo journalctl -u llm-gateway-go --since "10 minutes ago" | grep "checker initialized"

# 应该看到：
# checker initialized, interval=1h
```

---

## 验证清单

- [ ] SSH 到 211 服务器
- [ ] 配置环境变量（UPDATE_SOURCE_URL + UPDATE_SOURCE_TOKEN 或 LICENSE_AUTHORITY_URL）
- [ ] 重启 llm-gateway-go 服务
- [ ] 检查服务状态（systemctl status）
- [ ] 查看启动日志（确认自更新模块启动）
- [ ] 访问管理界面（https://llmgo.kxpms.cn/admin/self-update）
- [ ] 点击 "立即检查更新" 按钮
- [ ] 观察状态变化（从 unknown 到 upToDate/available）
- [ ] 测试 API 端点（可选）
- [ ] 查看实时日志（确认无错误）

---

## 预期结果

✅ **成功配置后**：

1. **页面显示**：
   - 当前版本：2.6.20-f49b4a0b-20261204-3235
   - 最新版本：2.6.20-xxx（或更高版本）
   - 最近检查时间：显示具体时间
   - 检查间隔：1h（或配置的值）
   - 版本状态：已是最新 / 有新版本可用

2. **日志显示**：
   ```
   [INFO] autoupdate: checker initialized
   [INFO] autoupdate: background checker started
   [INFO] autoupdate: check completed, update_available=false
   ```

3. **API 响应**：
   ```json
   {
     "configured": true,
     "checked": true,
     "interval_secs": 3600,
     "current_version": "2.6.20-xxx",
     "result": {
       "update_available": false,
       "latest_version": "2.6.20-xxx",
       "checked_at": "2026-12-06T04:15:23Z"
     }
   }
   ```

---

## 下一步

配置成功后，可以测试完整的升级流程：

1. **模拟新版本发布**（在 ai-native-maintain 中）
2. **等待自动检查**（或手动点击检查）
3. **查看升级提醒**
4. **点击安装新版本**
5. **观察安装进度**
6. **验证升级后的版本**

---

**文档创建时间**：2026-12-06  
**目标服务器**：211 服务器  
**相关文件**：scripts/configure-autoupdate.sh
