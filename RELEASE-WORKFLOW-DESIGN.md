# LLM Gateway Go 完整发版流程设计

## 现状分析

### 1. 现有组件

#### 1.1 安装器（已存在）
**位置**: `llm-gateway/llm-gateway-go/installer/`

**功能**:
- ✅ 支持 lite/full 两种模式
- ✅ 4层镜像源 fallback（离线包 → 内部 registry → 国内 mirror → 官方源）
- ✅ 13步交互向导
- ✅ 跨平台支持（Windows/Linux/macOS/国产OS）
- ✅ Docker compose 封装 + 健康检查
- ✅ 数据库自动初始化
- ✅ 随机密码生成

**构建命令**:
```bash
# 多平台编译
GOOS=linux GOARCH=amd64 go build -o dist/llm-gw-installer-linux-amd64 ./cmd/llm-gw-installer/
GOOS=darwin GOARCH=amd64 go build -o dist/llm-gw-installer-darwin-amd64 ./cmd/llm-gw-installer/
GOOS=windows GOARCH=amd64 go build -o dist/llm-gw-installer-windows-amd64.exe ./cmd/llm-gw-installer/
```

#### 1.2 发版控制平面（已存在）
**位置**: `llm-gateway/ai-native-maintain/`

**功能**:
- ✅ 发版分发和安装激活工作流
- ✅ 实例和故障管理
- ✅ 授权和支付/权限功能
- ✅ P3/P4 升级编排

#### 1.3 版本管理（已存在）
**文件**: 
- `VERSION`: `2.6.20-f49b4a0b-20261204-3235`
- `version.json`: 包含 version, git_tag, git_sha, build_seq, build_date, module

### 2. 缺失的环节

#### 2.1 自动化构建脚本
- ❌ 缺少统一的安装器构建脚本
- ❌ 缺少离线包打包脚本
- ❌ 缺少多平台并行构建脚本

#### 2.2 发版自动化
- ❌ 缺少版本号自动递增机制
- ❌ 缺少 changelog 自动生成
- ❌ 缺少发版包自动上传到 ai-native-maintain

#### 2.3 下载分发
- ❌ 缺少下载页面生成
- ❌ 缺少多镜像源同步机制
- ❌ 缺少下载统计和监控

#### 2.4 自动升级
- ❌ 缺少版本检查 API
- ❌ 缺少自动升级脚本
- ❌ 缺少增量升级机制

## 完整流程设计

### 阶段 1: 开发 → 构建

```
开发者提交代码
    ↓
版本号自动递增（build_seq++）
    ↓
更新 VERSION 和 version.json
    ↓
编译主程序（llm-gateway-go）
    ↓
编译安装器（多平台）
    ↓
打包 Docker 镜像
    ↓
生成离线安装包
```

**需要创建的脚本**:
1. `scripts/build-installer.sh` - 编译安装器（多平台）
2. `scripts/build-release.sh` - 完整发版构建（主程序+安装器+镜像+离线包）
3. `scripts/version-bump.sh` - 自动递增版本号

### 阶段 2: 构建 → 发版

```
构建产物验证
    ↓
生成 changelog
    ↓
打 git tag
    ↓
上传到 ai-native-maintain 发版服务器
    ↓
同步到多个镜像源
    ↓
更新下载页面
```

**需要创建的脚本**:
1. `scripts/release-publish.sh` - 发布到 ai-native-maintain
2. `scripts/mirror-sync.sh` - 同步到多个镜像源
3. `scripts/changelog-generate.sh` - 自动生成 changelog

### 阶段 3: 发版 → 下载

```
用户访问下载页面
    ↓
ai-native-maintain 返回下载链接
    ↓
智能选择最快镜像源
    ↓
下载安装器
    ↓
（可选）下载离线包
```

**需要实现的功能**:
1. ai-native-maintain 增加下载 API
2. 多镜像源负载均衡
3. 下载统计和监控
4. CDN 加速支持

### 阶段 4: 下载 → 安装

```
用户运行安装器
    ↓
安装器检查系统环境
    ↓
13步交互向导
    ↓
选择 lite/full 模式
    ↓
配置参数
    ↓
拉取镜像（4层 fallback）
    ↓
启动服务
    ↓
数据库初始化
    ↓
健康检查
    ↓
激活（调用 ai-native-maintain API）
```

**现有功能**: 已完整实现，无需修改

### 阶段 5: 安装 → 升级

```
llm-gateway 定期检查版本
    ↓
调用 ai-native-maintain 版本检查 API
    ↓
发现新版本
    ↓
提示用户升级或自动升级
    ↓
下载升级包
    ↓
备份当前版本
    ↓
执行升级脚本
    ↓
数据库迁移（如需要）
    ↓
重启服务
    ↓
健康检查
    ↓
回滚机制（如失败）
```

**需要创建的组件**:
1. llm-gateway 中的版本检查模块
2. ai-native-maintain 中的版本检查 API
3. 升级脚本（增量升级）
4. 数据库迁移脚本
5. 回滚机制

## 实施计划

### 第 1 步: 完善构建脚本（1-2天）

#### 1.1 创建 `scripts/build-installer.sh`
```bash
#!/bin/bash
# 编译安装器（多平台）

set -e

cd installer

# 清理旧产物
rm -rf dist
mkdir -p dist

# Linux
GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/llm-gw-installer-linux-amd64 ./cmd/llm-gw-installer/
GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o dist/llm-gw-installer-linux-arm64 ./cmd/llm-gw-installer/

# macOS
GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w" -o dist/llm-gw-installer-darwin-amd64 ./cmd/llm-gw-installer/
GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w" -o dist/llm-gw-installer-darwin-arm64 ./cmd/llm-gw-installer/

# Windows
GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o dist/llm-gw-installer-windows-amd64.exe ./cmd/llm-gw-installer/
GOOS=windows GOARCH=arm64 go build -ldflags="-s -w" -o dist/llm-gw-installer-windows-arm64.exe ./cmd/llm-gw-installer/

# 国产平台
GOOS=linux GOARCH=mips64le go build -ldflags="-s -w" -o dist/llm-gw-installer-linux-mips64le ./cmd/llm-gw-installer/
GOOS=linux GOARCH=loong64 go build -ldflags="-s -w" -o dist/llm-gw-installer-linux-loong64 ./cmd/llm-gw-installer/

echo "✓ 安装器编译完成"
```

#### 1.2 创建 `scripts/build-release.sh`
```bash
#!/bin/bash
# 完整发版构建

set -e

VERSION=$(cat VERSION)
echo "构建版本: $VERSION"

# 1. 编译主程序
make build

# 2. 编译安装器
./scripts/build-installer.sh

# 3. 构建 Docker 镜像
docker build -t kx-llm-gateway-go:$VERSION .
docker tag kx-llm-gateway-go:$VERSION kx-llm-gateway-go:latest

# 4. 保存 Docker 镜像为离线包
mkdir -p dist/offline
docker save kx-llm-gateway-go:$VERSION | gzip > dist/offline/kx-llm-gateway-go-$VERSION.tar.gz

# 5. 打包完整发版包
mkdir -p dist/release
tar -czf dist/release/llm-gateway-go-$VERSION-full.tar.gz \
    bin/ \
    installer/dist/ \
    dist/offline/ \
    docker-compose.yml \
    README.md \
    VERSION \
    version.json

echo "✓ 发版包构建完成: dist/release/llm-gateway-go-$VERSION-full.tar.gz"
```

#### 1.3 创建 `scripts/version-bump.sh`
```bash
#!/bin/bash
# 自动递增版本号

set -e

# 读取当前版本
CURRENT_VERSION=$(jq -r '.version' version.json)
CURRENT_SEQ=$(jq -r '.build_seq' version.json)
GIT_TAG=$(jq -r '.git_tag' version.json)
GIT_SHA=$(git rev-parse --short HEAD)
BUILD_DATE=$(date +%Y%m%d)

# 递增 build_seq
NEW_SEQ=$((CURRENT_SEQ + 1))
NEW_VERSION="$GIT_TAG-$GIT_SHA-$BUILD_DATE-$NEW_SEQ"

# 更新 VERSION 文件
echo "$NEW_VERSION" > VERSION

# 更新 version.json
jq --arg version "$NEW_VERSION" \
   --arg git_sha "$GIT_SHA" \
   --arg build_seq "$NEW_SEQ" \
   --arg build_date "$BUILD_DATE" \
   '.version = $version | .git_sha = $git_sha | .build_seq = ($build_seq | tonumber) | .build_date = $build_date' \
   version.json > version.json.tmp && mv version.json.tmp version.json

echo "✓ 版本号已更新: $NEW_VERSION"
```

### 第 2 步: 发版自动化集成（2-3天）

#### 2.1 在 ai-native-maintain 中创建发版 API

**文件**: `ai-native-maintain/internal/release/handler.go`

```go
package release

import (
    "encoding/json"
    "net/http"
)

type ReleaseHandler struct {
    storage ReleaseStorage
}

// UploadRelease 上传发版包
func (h *ReleaseHandler) UploadRelease(w http.ResponseWriter, r *http.Request) {
    // 1. 验证上传者身份
    // 2. 解析上传的文件
    // 3. 验证签名
    // 4. 存储到发版服务器
    // 5. 更新发版记录
    // 6. 触发镜像源同步
}

// ListReleases 列出所有发版
func (h *ReleaseHandler) ListReleases(w http.ResponseWriter, r *http.Request) {
    releases, err := h.storage.ListReleases()
    if err != nil {
        http.Error(w, err.Error(), http.StatusInternalServerError)
        return
    }
    json.NewEncoder(w).Encode(releases)
}

// GetLatestVersion 获取最新版本
func (h *ReleaseHandler) GetLatestVersion(w http.ResponseWriter, r *http.Request) {
    latest, err := h.storage.GetLatestRelease()
    if err != nil {
        http.Error(w, err.Error(), http.StatusInternalServerError)
        return
    }
    json.NewEncoder(w).Encode(latest)
}
```

#### 2.2 创建 `scripts/release-publish.sh`
```bash
#!/bin/bash
# 发布到 ai-native-maintain

set -e

VERSION=$(cat VERSION)
RELEASE_FILE="dist/release/llm-gateway-go-$VERSION-full.tar.gz"

if [ ! -f "$RELEASE_FILE" ]; then
    echo "错误: 发版包不存在: $RELEASE_FILE"
    exit 1
fi

# 1. 计算文件哈希
SHA256=$(sha256sum "$RELEASE_FILE" | awk '{print $1}')

# 2. 生成发版元数据
cat > dist/release/metadata.json <<EOF
{
    "version": "$VERSION",
    "build_date": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
    "file_name": "$(basename $RELEASE_FILE)",
    "file_size": $(stat -c%s "$RELEASE_FILE"),
    "sha256": "$SHA256",
    "platforms": [
        "linux-amd64", "linux-arm64",
        "darwin-amd64", "darwin-arm64",
        "windows-amd64", "windows-arm64"
    ]
}
EOF

# 3. 上传到 ai-native-maintain
curl -X POST \
    -H "Authorization: Bearer $RELEASE_TOKEN" \
    -F "file=@$RELEASE_FILE" \
    -F "metadata=@dist/release/metadata.json" \
    https://maintain.kxpms.cn/api/v1/releases/upload

echo "✓ 发版包已上传到 ai-native-maintain"
```

### 第 3 步: 自动升级功能（3-4天）

#### 3.1 在 llm-gateway-go 中添加版本检查模块

**文件**: `llm-gateway-go/internal/autoupdate/checker.go`

```go
package autoupdate

import (
    "encoding/json"
    "fmt"
    "net/http"
    "time"
)

type VersionChecker struct {
    maintainURL string
    currentVersion string
    checkInterval time.Duration
}

type VersionInfo struct {
    Version     string    `json:"version"`
    ReleaseDate time.Time `json:"release_date"`
    DownloadURL string    `json:"download_url"`
    Changelog   string    `json:"changelog"`
    Critical    bool      `json:"critical"` // 是否为关键更新
}

func NewVersionChecker(maintainURL, currentVersion string) *VersionChecker {
    return &VersionChecker{
        maintainURL:    maintainURL,
        currentVersion: currentVersion,
        checkInterval:  24 * time.Hour, // 每天检查一次
    }
}

func (vc *VersionChecker) CheckForUpdates() (*VersionInfo, error) {
    resp, err := http.Get(fmt.Sprintf("%s/api/v1/releases/latest", vc.maintainURL))
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()

    var info VersionInfo
    if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
        return nil, err
    }

    // 比较版本号
    if info.Version != vc.currentVersion {
        return &info, nil
    }

    return nil, nil // 已是最新版本
}

func (vc *VersionChecker) StartAutoCheck() {
    ticker := time.NewTicker(vc.checkInterval)
    defer ticker.Stop()

    for range ticker.C {
        info, err := vc.CheckForUpdates()
        if err != nil {
            log.Printf("版本检查失败: %v", err)
            continue
        }

        if info != nil {
            log.Printf("发现新版本: %s", info.Version)
            if info.Critical {
                log.Printf("这是一个关键更新，请尽快升级")
            }
            // 发送通知到管理员
            notifyAdmin(info)
        }
    }
}
```

#### 3.2 创建升级脚本

**文件**: `scripts/upgrade.sh`

```bash
#!/bin/bash
# 自动升级脚本

set -e

CURRENT_VERSION=$(cat VERSION)
MAINTAIN_URL="${MAINTAIN_URL:-https://maintain.kxpms.cn}"

echo "当前版本: $CURRENT_VERSION"
echo "检查更新..."

# 1. 检查新版本
LATEST_INFO=$(curl -s "$MAINTAIN_URL/api/v1/releases/latest")
LATEST_VERSION=$(echo "$LATEST_INFO" | jq -r '.version')

if [ "$LATEST_VERSION" == "$CURRENT_VERSION" ]; then
    echo "已是最新版本"
    exit 0
fi

echo "发现新版本: $LATEST_VERSION"

# 2. 下载新版本
DOWNLOAD_URL=$(echo "$LATEST_INFO" | jq -r '.download_url')
echo "下载中..."
curl -L -o /tmp/llm-gateway-upgrade.tar.gz "$DOWNLOAD_URL"

# 3. 验证哈希
EXPECTED_SHA256=$(echo "$LATEST_INFO" | jq -r '.sha256')
ACTUAL_SHA256=$(sha256sum /tmp/llm-gateway-upgrade.tar.gz | awk '{print $1}')

if [ "$EXPECTED_SHA256" != "$ACTUAL_SHA256" ]; then
    echo "错误: 文件哈希不匹配"
    exit 1
fi

# 4. 备份当前版本
echo "备份当前版本..."
mkdir -p backups
tar -czf backups/llm-gateway-$CURRENT_VERSION-backup.tar.gz \
    bin/ \
    config/ \
    data/

# 5. 停止服务
echo "停止服务..."
docker-compose down

# 6. 解压新版本
echo "安装新版本..."
tar -xzf /tmp/llm-gateway-upgrade.tar.gz -C /tmp/upgrade/

# 7. 执行升级脚本
if [ -f /tmp/upgrade/scripts/migrate.sh ]; then
    echo "执行数据迁移..."
    /tmp/upgrade/scripts/migrate.sh
fi

# 8. 替换文件
cp -r /tmp/upgrade/bin/* bin/
cp -r /tmp/upgrade/config/* config/

# 9. 启动服务
echo "启动服务..."
docker-compose up -d

# 10. 健康检查
echo "健康检查..."
sleep 10
if curl -f http://localhost:8080/health; then
    echo "✓ 升级成功: $CURRENT_VERSION → $LATEST_VERSION"
    echo "$LATEST_VERSION" > VERSION
else
    echo "✗ 健康检查失败，回滚..."
    docker-compose down
    tar -xzf backups/llm-gateway-$CURRENT_VERSION-backup.tar.gz
    docker-compose up -d
    echo "已回滚到版本: $CURRENT_VERSION"
    exit 1
fi

# 11. 清理
rm -rf /tmp/upgrade/
rm /tmp/llm-gateway-upgrade.tar.gz
```

### 第 4 步: Makefile 集成（1天）

在 `llm-gateway-go/Makefile` 中添加新目标：

```makefile
# ==================== 发版流程 ====================

.PHONY: version-bump
version-bump: ## 自动递增版本号
	./scripts/version-bump.sh

.PHONY: build-installer
build-installer: ## 编译安装器（多平台）
	./scripts/build-installer.sh

.PHONY: build-release
build-release: version-bump ## 完整发版构建
	./scripts/build-release.sh

.PHONY: release-publish
release-publish: build-release ## 发布到 ai-native-maintain
	./scripts/release-publish.sh

.PHONY: release-all
release-all: release-publish ## 完整发版流程（构建+发布）
	@echo "✓ 发版完成"
```

## 使用流程

### 开发者发版流程

```bash
# 1. 完整发版（自动递增版本、构建、发布）
make release-all

# 或分步执行：

# 2. 仅递增版本号
make version-bump

# 3. 仅构建安装器
make build-installer

# 4. 完整构建（不发布）
make build-release

# 5. 发布到 ai-native-maintain
make release-publish
```

### 用户安装流程

```bash
# 1. 下载安装器
curl -O https://maintain.kxpms.cn/downloads/llm-gw-installer-linux-amd64

# 2. 运行安装器
chmod +x llm-gw-installer-linux-amd64
./llm-gw-installer-linux-amd64

# 3. 按照13步向导完成安装
```

### 用户升级流程

```bash
# 方式 1: 自动升级（推荐）
./scripts/upgrade.sh

# 方式 2: 手动升级
# 2.1 下载新版本
curl -O https://maintain.kxpms.cn/downloads/llm-gateway-go-2.6.21-full.tar.gz

# 2.2 解压并运行升级脚本
tar -xzf llm-gateway-go-2.6.21-full.tar.gz
cd llm-gateway-go-2.6.21
./scripts/upgrade.sh
```

## 安全考虑

### 1. 文件签名
所有发版包需要用 GPG 签名，确保完整性：

```bash
# 签名
gpg --armor --detach-sign dist/release/llm-gateway-go-$VERSION-full.tar.gz

# 验证
gpg --verify dist/release/llm-gateway-go-$VERSION-full.tar.gz.asc
```

### 2. HTTPS 传输
所有下载和 API 调用必须使用 HTTPS

### 3. 访问控制
- 发版上传需要认证 token
- 下载可以公开，但需要记录统计

### 4. 回滚机制
升级前必须备份，失败时自动回滚

## 监控和告警

### 1. 下载统计
- 记录每个版本的下载次数
- 记录下载来源（IP、地区）
- 生成下载趋势报告

### 2. 升级成功率
- 记录升级尝试次数
- 记录升级成功/失败次数
- 记录失败原因

### 3. 版本分布
- 实时统计各版本的部署数量
- 发现过时版本，推送升级通知

## 总结

完整的发版→下载→安装→升级流程包含：

1. **自动化构建**: 版本递增 → 编译 → 打包 → 验证
2. **发版管理**: 上传到 ai-native-maintain → 多镜像同步
3. **下载分发**: 智能镜像选择 → CDN 加速 → 下载统计
4. **安装部署**: 交互向导 → 环境检测 → 自动化部署
5. **自动升级**: 版本检查 → 下载 → 备份 → 升级 → 验证 → 回滚

所有环节都有完整的错误处理和回滚机制，确保用户体验和系统可靠性。
