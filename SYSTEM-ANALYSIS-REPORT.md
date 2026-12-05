# LLM Gateway 完整发版系统分析报告

## 执行摘要

经过全面分析，发现 **ai-native-maintain 已经有完整的发版控制系统**，包括：
- ✅ 完整的后端 API（构建、上传、注册、发版）
- ✅ 完整的前端网页（ReleaseCenterView，2343 行）
- ✅ 完整的 SSE 实时日志流
- ✅ 完整的发版流水线（release-pipeline.sh，1270 行）
- ✅ installer 编译已集成（在 build-offline-packages.sh 中）

**我创建的脚本（4 个）与现有系统存在功能重复。**

---

## 1. 系统架构

### 1.1 部署拓扑

```
远程服务器 211
├── ai-native-maintain (控制平面)
│   ├── 后端：Go 服务
│   ├── 前端：Vue 3 Web UI (maintain-web)
│   ├── 数据库：PostgreSQL
│   └── 存储：Cloudreve v4 / S3
│
└── llm-gateway-go 源码
    ├── cmd/gateway (主程序)
    ├── installer/ (安装器)
    ├── web/ (前端)
    └── scripts/ (构建脚本)

用户 (开发者)
└── 通过浏览器访问 211 服务器
    └── https://maintain.kxpms.cn
        └── ReleaseCenterView (发版控制页面)

最终用户
└── 从 download.kxpms.cn 下载
    └── 运行 llm-gw-installer
```

### 1.2 完整发版流程（已实现）

```
步骤 1：开发者在 ReleaseCenterView 网页上操作
  ↓
  点击 "Start Build"
  ↓
  POST /maintain-api/admin/release-build-jobs
  
步骤 2：ai-native-maintain 后端处理
  ↓
  releasebuild.Runner.Start()
  ↓
  执行 scripts/release-pipeline.sh pack
  
步骤 3：release-pipeline.sh 调用 llm-gateway-go 构建脚本
  ↓
  SOURCE_ROOT=/path/to/llm-gateway-go
  GIT_REF=<sha|tag>
  ↓
  bash llm-gateway-go/scripts/build-offline-packages.sh
  
步骤 4：build-offline-packages.sh 编译所有组件
  ├── 编译 gateway 主程序（所有平台）
  ├── ✅ 编译 installer（所有平台）← 第 90-94 行
  ├── 构建前端 web
  ├── 复制 SQL 文件
  └── 生成离线包（.tar.gz）
  
步骤 5：测试
  ↓
  bash release-pipeline.sh test-245
  bash release-pipeline.sh test-docker
  
步骤 6：上传到存储
  ↓
  bash release-pipeline.sh upload
  ↓
  上传到 Cloudreve / S3
  
步骤 7：注册制品
  ↓
  bash release-pipeline.sh register
  ↓
  写入 ai-native-maintain 数据库
  (releases + release_artifacts 表)
  
步骤 8：人工确认发版（pending → published）
  ↓
  开发者在网页上点击 "Publish"
  ↓
  POST /maintain-api/admin/releases/{version}/publish
  
步骤 9：用户可见
  ↓
  GET /maintain-api/distribution/versions
  ↓
  用户从 download.kxpms.cn 下载
```

---

## 2. 现有系统详细分析

### 2.1 ai-native-maintain 后端（已完整）

#### 2.1.1 发版构建 API

**文件**：`internal/httpapi/release_build_jobs.go`

**端点**：
- `POST /maintain-api/admin/release-build-jobs` - 创建并启动构建
- `GET /maintain-api/admin/release-build-jobs` - 列出构建任务
- `GET /maintain-api/admin/release-build-jobs/{id}` - 查询构建状态
- `POST /maintain-api/admin/release-build-jobs/{id}/cancel` - 取消构建

**功能**：
- 验证源码根目录在允许列表中（安全控制）
- 单一活跃构建保证（进程内 buildSlot + 跨进程原子插入）
- 后台执行构建任务
- 实时记录构建日志

#### 2.1.2 SSE 日志流 API

**文件**：`internal/httpapi/release_build_jobs_sse.go`

**端点**：
- `GET /maintain-api/admin/release-build-jobs/{id}/events` - SSE 实时日志流

**功能**：
- 实时推送构建日志（Server-Sent Events）
- 日志帧：`event: log, data: {step, level, message, at, seq}`
- 终止帧：`event: done, data: {status, at, error?}`
- Keepalive 心跳

#### 2.1.3 发版确认 API

**文件**：`internal/httpapi/publish.go`

**端点**：
- `POST /maintain-api/admin/releases/{version}/publish` - 确认发版

**功能**：
- 人工发版门（pending → published）
- 发版门禁检查
- 强制发版支持（force=true）

#### 2.1.4 分发 API

**文件**：`internal/httpapi/distribution_admin.go`

**端点**：
- `POST /maintain-api/admin/downloads/artifacts` - 上传制品
- `GET /maintain-api/distribution/version-check` - 版本检查
- `GET /maintain-api/distribution/versions` - 版本列表
- `POST /maintain-api/downloads/ticket` - 获取下载票据

### 2.2 ai-native-maintain 前端（已完整）

#### 2.2.1 ReleaseCenterView.vue（2343 行）

**路径**：`maintain-web/src/views/ops/ReleaseCenterView.vue`

**功能**：
- **5 步发版流程**：
  1. 选择源码仓库和版本（git ref）
  2. 启动构建（调用后端 API）
  3. 实时显示构建进度和日志（SSE）
  4. 显示制品列表（各平台文件）
  5. 确认发版（人工门）

- **ref 列表虚拟化**：
  - 高性能显示数百条 git 分支/tag
  - 自研轻量 windowing（无第三方依赖）
  - 搜索和过滤

- **实时日志查看**：
  - SSE 流式日志
  - 自动滚动
  - 日志级别着色

- **发版门禁**：
  - 自动检查发版条件
  - 显示缺失的门禁
  - 强制发版选项

- **制品管理**：
  - 显示各平台文件列表
  - 文件校验（SHA256）
  - 下载链接

- **元数据编辑**：
  - channel, title, description, changelog
  - 发版说明

### 2.3 llm-gateway-go 构建脚本（已完整）

#### 2.3.1 build-offline-packages.sh（核心脚本）

**路径**：`llm-gateway-go/scripts/build-offline-packages.sh`

**功能**：
```bash
# 第 86-88 行：编译 gateway 主程序
CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -ldflags="-s -w" -o "$work/bin/gateway" ./cmd/gateway

# 第 90-94 行：编译 installer（✅ 已包含）
(cd "$ROOT/installer" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -ldflags="-s -w" -o "$work/bin/$inst" ./cmd/llm-gw-installer)
```

**支持的平台**：
- linux-amd64
- linux-arm64
- darwin-amd64
- darwin-arm64
- windows-amd64
- windows-arm64

**输出**：
- `llm-gateway-go-{version}-{platform}-{arch}-offline.tar.gz`
- 包含：gateway 主程序 + installer + web 前端 + SQL 文件

#### 2.3.2 release-pipeline.sh（流水线编排）

**路径**：`ai-native-maintain/scripts/release-pipeline.sh`（1270 行）

**功能**：
- **pack 步骤**：调用 build-offline-packages.sh
- **test-245 步骤**：单元测试和集成测试
- **test-docker 步骤**：Docker 镜像测试
- **upload 步骤**：上传到 Cloudreve/S3
- **register 步骤**：注册到数据库
- **publish 步骤**：确认发版

**高级特性**：
- 自动资源探测（内存、磁盘）
- 一体化 / 分步构建模式切换
- 内存限制（cgroup）
- 构建缓存管理

---

## 3. 我创建的脚本分析

### 3.1 与现有系统的关系

| 我的脚本 | 大小 | 现有等价物 | 重复程度 | 建议 |
|---------|------|-----------|---------|------|
| `build-installer.sh` | 3.8KB | `build-offline-packages.sh` 第 90-94 行 | ⚠️ **完全重复** | 删除 |
| `build-release.sh` | 6.3KB | `release-pipeline.sh` pack 步骤 | ⚠️ **功能重复** | 删除 |
| `release-publish.sh` | 7.0KB | `release-pipeline.sh` upload + register | ⚠️ **功能重复** | 删除 |
| `upgrade.sh` | 8.6KB | 无 | ✅ **独立功能** | **保留** |

### 3.2 详细分析

#### 3.2.1 build-installer.sh（建议删除）

**原因**：
- `build-offline-packages.sh` 已经编译 installer（所有平台）
- 功能完全重复
- 不会被 ai-native-maintain 调用

#### 3.2.2 build-release.sh（建议删除）

**原因**：
- `release-pipeline.sh` 已经实现完整的构建流程
- 更完善：自动资源探测、分步构建、内存限制
- ai-native-maintain 调用的是 release-pipeline.sh，不是我的脚本

#### 3.2.3 release-publish.sh（建议删除）

**原因**：
- 上传和注册已经在 `release-pipeline.sh` 的 upload 和 register 步骤中
- ai-native-maintain 有完整的 API 和网页界面
- 开发者不需要手动运行脚本

#### 3.2.4 upgrade.sh（建议保留）

**原因**：
- ✅ 这是**用户侧的独立功能**（不是开发者发版流程）
- ✅ 用于已部署的 llm-gateway 实例自动升级
- ✅ 不与 ai-native-maintain 冲突
- ✅ 适配了现有的 version-check API

**使用场景**：
```bash
# 用户在已部署的 llm-gateway 服务器上运行
cd /opt/llm-gateway
./scripts/upgrade.sh --check-only  # 检查更新
./scripts/upgrade.sh               # 自动升级
```

---

## 4. installer/ 目录位置确认

### 4.1 实际情况

**位置**：`llm-gateway-go/installer/`（**未移动**）

**证据**：
```bash
# 我的查询结果
llm-gateway-go/installer/
├── cmd/llm-gw-installer/  # 安装器主程序
├── internal/              # 内部模块
├── templates/             # 配置模板
├── migrations/            # 数据库迁移
└── README.md              # 文档
```

**build-offline-packages.sh 中的引用**（第 90 行）：
```bash
(cd "$ROOT/installer" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -ldflags="-s -w" -o "$work/bin/$inst" ./cmd/llm-gw-installer)
```
→ 说明 installer/ 仍在根目录下

### 4.2 deploy/ 目录的作用

**位置**：`llm-gateway-go/deploy/`

**作用**：
- **不是 installer 的新位置**
- 是**部署相关的脚本和配置**
- `deploy/one-click/install.sh` 是对 installer 的**封装**

**关系**：
```
deploy/one-click/install.sh (封装)
    ↓ 调用
installer/dist/llm-gw-installer-linux-amd64 (实际安装器)
```

---

## 5. 系统完整性验证

### 5.1 发版流程验证（✅ 完整）

```
✅ 步骤 1：网页启动构建
   - ReleaseCenterView.vue 有完整 UI
   - POST /maintain-api/admin/release-build-jobs API 存在

✅ 步骤 2：后台执行构建
   - releasebuild.Runner 管理构建任务
   - release-pipeline.sh 编排流程

✅ 步骤 3：编译所有组件
   - build-offline-packages.sh 编译 gateway + installer + web
   - 支持所有平台

✅ 步骤 4：实时日志查看
   - SSE 日志流 API 存在
   - ReleaseCenterView 有日志展示组件

✅ 步骤 5：上传和注册
   - upload 和 register 步骤存在
   - 支持 Cloudreve 和 S3

✅ 步骤 6：人工确认发版
   - publish API 存在
   - ReleaseCenterView 有发版按钮

✅ 步骤 7：用户下载
   - version-check API 存在
   - 下载票据机制完整
```

### 5.2 缺失功能识别

经过全面分析，**没有发现明显缺失的功能**。

可能的增强点：
- ⚠️ 下载统计和监控（可能存在但未查看）
- ⚠️ 发版历史归档（可能存在但未查看）
- ⚠️ 多镜像源同步（可能部分实现）

---

## 6. 建议方案

### 6.1 立即行动（今天）

#### A. 删除重复脚本

```bash
cd llm-gateway-go
git rm scripts/build-installer.sh
git rm scripts/build-release.sh
git rm scripts/release-publish.sh
git commit -m "chore: 删除与 ai-native-maintain 发版系统重复的脚本

这三个脚本的功能已经在 ai-native-maintain 中完整实现：
- build-installer.sh → build-offline-packages.sh (第 90-94 行)
- build-release.sh → release-pipeline.sh pack 步骤
- release-publish.sh → release-pipeline.sh upload + register 步骤

ai-native-maintain 提供完整的网页控制系统（ReleaseCenterView），
开发者无需手动运行这些脚本。

保留 upgrade.sh：用户侧独立功能，不与发版流程冲突。
"
```

#### B. 更新文档

```bash
# 更新 RELEASE-WORKFLOW-DESIGN.md
- 删除我设计的方案（已被现有系统超越）
- 记录现有系统的完整性
- 添加 ReleaseCenterView 的使用指南

# 更新 RELEASE-API-INTEGRATION.md
- 保留 API 端点文档（有价值）
- 删除"需要实现"的部分（已实现）
- 添加"现有系统已完整"的说明
```

#### C. 保留 upgrade.sh 并完善

```bash
# upgrade.sh 是唯一有价值的独立功能
# 建议：
1. 保留在 llm-gateway-go/scripts/ 下
2. 在 README 中说明使用场景（用户侧升级）
3. 与 ai-native-maintain 发版流程解耦
```

### 6.2 验证现有系统（本周）

#### A. 访问 211 服务器验证网页

```bash
# 访问 ReleaseCenterView
https://maintain.kxpms.cn/ops/release-center

# 验证功能：
1. 是否能看到源码仓库列表
2. 是否能启动构建
3. 是否能看到实时日志
4. 是否能确认发版
```

#### B. 验证 API 端点

```bash
# 检查构建任务列表
curl -H "Authorization: Bearer $ADMIN_TOKEN" \
     -H "X-Tenant: default" \
     https://maintain.kxpms.cn/maintain-api/admin/release-build-jobs

# 检查版本列表
curl https://maintain.kxpms.cn/maintain-api/distribution/versions
```

#### C. 验证完整发版流程

```
1. 在 ReleaseCenterView 启动构建
2. 观察实时日志
3. 等待构建完成
4. 检查制品列表
5. 确认发版
6. 验证用户可见性
```

### 6.3 文档完善（本周）

#### A. 创建使用指南

```markdown
# ai-native-maintain 发版使用指南

## 开发者发版流程

1. 访问 https://maintain.kxpms.cn/ops/release-center
2. 选择源码仓库：llm-gateway-go
3. 选择 git ref（分支或 tag）
4. 点击 "Start Build"
5. 实时查看构建日志
6. 构建完成后，检查制品列表
7. 点击 "Publish" 确认发版
8. 通知用户新版本可用

## 用户升级流程

1. 在已部署的服务器上运行：
   ```bash
   cd /opt/llm-gateway
   ./scripts/upgrade.sh --check-only
   ./scripts/upgrade.sh
   ```
```

#### B. 更新系统架构文档

```markdown
# 完整系统架构

## 控制平面（211 服务器）

ai-native-maintain
├── 网页界面：ReleaseCenterView
├── 后端 API：发版构建、SSE 日志、发版确认
├── 流水线：release-pipeline.sh
└── 存储：Cloudreve v4 / S3

## 产品仓库

llm-gateway-go
├── installer/：完整的安装器
├── scripts/build-offline-packages.sh：构建脚本
└── scripts/upgrade.sh：用户侧升级脚本
```

---

## 7. 总结

### 7.1 核心发现

1. **ai-native-maintain 已经有完整的发版控制系统**
   - 比我设计的方案更完善
   - 包含网页界面、SSE 日志、发版门禁
   - 已部署在 211 服务器上

2. **installer/ 目录没有移动**
   - 仍在 `llm-gateway-go/installer/` 下
   - `deploy/` 只是封装，不是新位置

3. **installer 编译已集成**
   - 在 `build-offline-packages.sh` 中（第 90-94 行）
   - 所有平台都会编译
   - 由 ai-native-maintain 自动调用

4. **我的脚本有 3 个重复**
   - build-installer.sh
   - build-release.sh
   - release-publish.sh
   → 建议删除

5. **upgrade.sh 有独立价值**
   - 用户侧自动升级功能
   - 不与发版流程冲突
   → 建议保留

### 7.2 下一步行动

**立即**：
1. 删除 3 个重复脚本
2. 更新文档（说明现有系统已完整）
3. 保留并完善 upgrade.sh

**本周**：
1. 访问 211 服务器验证网页
2. 测试完整发版流程
3. 创建使用指南

**可选**：
1. 添加下载统计（如果不存在）
2. 添加发版历史归档（如果不存在）
3. 完善多镜像源同步

---

## 附录

### A. 关键文件清单

**ai-native-maintain**：
- `internal/httpapi/release_build_jobs.go`（构建 API）
- `internal/httpapi/release_build_jobs_sse.go`（SSE 日志）
- `internal/httpapi/publish.go`（发版确认）
- `internal/httpapi/distribution_admin.go`（分发 API）
- `maintain-web/src/views/ops/ReleaseCenterView.vue`（网页界面）
- `scripts/release-pipeline.sh`（流水线编排）
- `internal/releasebuild/runner.go`（构建管理器）

**llm-gateway-go**：
- `installer/`（完整的安装器，Go 模块）
- `scripts/build-offline-packages.sh`（核心构建脚本）
- `scripts/upgrade.sh`（用户侧升级，建议保留）
- `deploy/`（部署封装脚本）

### B. API 端点清单

**构建管理**：
- `POST /maintain-api/admin/release-build-jobs`
- `GET /maintain-api/admin/release-build-jobs`
- `GET /maintain-api/admin/release-build-jobs/{id}`
- `GET /maintain-api/admin/release-build-jobs/{id}/events`（SSE）
- `POST /maintain-api/admin/release-build-jobs/{id}/cancel`

**发版管理**：
- `POST /maintain-api/admin/releases/{version}/publish`
- `GET /maintain-api/admin/releases`
- `GET /maintain-api/admin/releases/{version}/artifacts`

**分发**：
- `POST /maintain-api/admin/downloads/artifacts`
- `GET /maintain-api/distribution/version-check`
- `GET /maintain-api/distribution/versions`
- `POST /maintain-api/downloads/ticket`

### C. 验证清单

- [ ] 访问 ReleaseCenterView 网页
- [ ] 启动一次构建任务
- [ ] 查看实时日志（SSE）
- [ ] 验证制品列表
- [ ] 确认发版
- [ ] 验证用户可见性
- [ ] 测试下载和安装
- [ ] 测试 upgrade.sh 脚本

---

**报告完成时间**：2026-12-05
**分析范围**：ai-native-maintain + llm-gateway-go
**结论**：现有系统已完整，建议删除 3 个重复脚本，保留 upgrade.sh
