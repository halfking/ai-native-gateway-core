# ai-native-maintain 现有 API 适配指南

## 现状分析

ai-native-maintain **已经有完整的发版 API 实现**，功能包括：

1. ✅ **文件上传**：`POST /maintain-api/admin/downloads/artifacts`
2. ✅ **版本检查**：`GET /maintain-api/distribution/version-check`
3. ✅ **版本列表**：`GET /maintain-api/distribution/versions`
4. ✅ **下载目录**：`GET /maintain-api/downloads/catalog`
5. ✅ **下载票据**：`POST /maintain-api/downloads/ticket`
6. ✅ **文件注册**：`POST /maintain-api/admin/releases/{version}/artifacts/register`

## API 端点对比

### 我的脚本假设的 API（需要调整）

```bash
# release-publish.sh 假设
POST /api/v1/releases/upload           # 上传发版包
GET  /api/v1/releases/latest           # 获取最新版本
GET  /api/v1/releases/{version}/download  # 下载

# upgrade.sh 假设
GET  /api/v1/releases/latest           # 获取最新版本
GET  /api/v1/releases/{version}/download  # 下载升级包
```

### 现有 API（实际可用）

```bash
# 管理员 API（需要 super_admin + X-Tenant: default）
POST /maintain-api/admin/downloads/artifacts              # 上传文件
POST /maintain-api/admin/releases/{version}/artifacts/register  # 注册文件（来自 Cloudreve）
GET  /maintain-api/admin/releases                         # 列出发版
GET  /maintain-api/admin/releases/{version}/artifacts     # 列出文件

# 公开 API
GET  /maintain-api/distribution/version-check?current=&platform=&arch=  # 检查更新
GET  /maintain-api/distribution/versions                  # 可用版本列表
GET  /maintain-api/downloads/catalog                      # 下载目录
POST /maintain-api/downloads/ticket                       # 获取下载票据
```

## API 调用示例

### 1. 上传发版包（管理员）

```bash
# 文件名格式：llm-gateway-go-{version}-{platform}-{arch}.tar.gz
# 或使用表单字段显式指定

curl -X POST \
  -H "Authorization: Bearer ${ADMIN_TOKEN}" \
  -H "X-Tenant: default" \
  -F "file=@llm-gateway-go-2.6.21-linux-amd64.tar.gz" \
  -F "version=2.6.21" \
  -F "platform=linux" \
  -F "arch=amd64" \
  https://maintain.kxpms.cn/maintain-api/admin/downloads/artifacts
```

### 2. 检查更新（公开 API）

```bash
curl "https://maintain.kxpms.cn/maintain-api/distribution/version-check?\
current=2.6.20&\
platform=linux&\
arch=amd64&\
edition=customer"

# 响应示例
{
  "update_available": true,
  "channel": "stable",
  "latest_version": "2.6.21",
  "release_date": "2026-12-05T10:00:00Z",
  "changelog_url": "https://...",
  "target_artifacts": [
    {
      "platform": "linux",
      "arch": "amd64",
      "edition": "customer",
      "label": "Linux x86_64",
      "size_bytes": 123456789,
      "sha256": "abc123...",
      "storage_uri": "https://maintain.kxpms.cn/maintain-api/downloads/artifact?ticket=..."
    }
  ]
}
```

### 3. 下载文件（使用 ticket）

```bash
# 从 version-check 响应中获取 storage_uri（已包含 ticket）
curl -L -o llm-gateway-go-2.6.21.tar.gz \
  "https://maintain.kxpms.cn/maintain-api/downloads/artifact?ticket=eyJhbGc..."
```

## 脚本适配方案

### 方案 A：更新脚本适配现有 API（推荐）

**优点**：
- 利用现有完整功能
- 更安全（ticket 机制、权限控制）
- 已经过测试和验证

**缺点**：
- 脚本需要较大调整
- API 调用更复杂

**修改内容**：
1. `release-publish.sh` - 使用 `/maintain-api/admin/downloads/artifacts`
2. `upgrade.sh` - 使用 `/maintain-api/distribution/version-check` 和 ticket 下载

### 方案 B：在 ai-native-maintain 中添加简化 API

**优点**：
- 脚本无需修改
- API 更简洁

**缺点**：
- 需要在 ai-native-maintain 中添加代码
- 重复现有功能
- 维护成本增加

## 推荐方案：方案 A（适配现有 API）

更新 `release-publish.sh` 和 `upgrade.sh` 以使用现有 API。

## 下一步行动

1. **更新 release-publish.sh**：
   - 改用 `POST /maintain-api/admin/downloads/artifacts`
   - 添加必需的 HTTP 头（X-Tenant: default）
   - 处理现有 API 的响应格式

2. **更新 upgrade.sh**：
   - 改用 `GET /maintain-api/distribution/version-check`
   - 从响应中提取 `storage_uri`（已包含 ticket）
   - 使用带 ticket 的 URL 下载文件

3. **更新 RELEASE-WORKFLOW-DESIGN.md**：
   - 记录实际 API 端点
   - 更新使用示例

4. **测试完整流程**：
   - 测试上传
   - 测试版本检查
   - 测试下载
   - 测试升级

## 认证要求

### 管理员 API（上传）

需要三个条件：
1. `Authorization: Bearer <token>` - super_admin 令牌
2. `X-Tenant: default` - 必须是默认租户
3. 令牌必须有 `super_admin` 角色

### 公开 API（版本检查、下载）

- 版本检查：无需认证
- 下载：需要有效的 ticket（从版本检查响应中获取）

## 存储后端

ai-native-maintain 支持三种存储后端：
1. **LocalFS** - 本地文件系统
2. **Cloudreve** - Cloudreve v4 云存储
3. **S3** - S3 兼容对象存储

上传的文件会保存到配置的存储后端。

## 完整示例：发版流程

```bash
# 1. 构建发版包
make build-release

# 2. 上传（使用适配后的脚本）
export ADMIN_TOKEN="your-super-admin-token"
export MAINTAIN_URL="https://maintain.kxpms.cn"
./scripts/release-publish.sh

# 3. 用户检查更新
curl "https://maintain.kxpms.cn/maintain-api/distribution/version-check?current=2.6.20&platform=linux&arch=amd64"

# 4. 用户升级（使用适配后的脚本）
./scripts/upgrade.sh
```

## 总结

ai-native-maintain **已经有完整的发版基础设施**，包括：
- ✅ 文件上传和存储
- ✅ 版本管理和查询
- ✅ 安全的下载机制（ticket）
- ✅ 多存储后端支持
- ✅ 权限控制

**下一步：更新脚本以适配现有 API**，无需在 ai-native-maintain 中添加新代码。
