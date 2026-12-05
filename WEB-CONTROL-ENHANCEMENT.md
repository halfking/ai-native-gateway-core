# ai-native-maintain 网页控制能力完善方案

## 现状分析

### 1. 现有基础设施

ai-native-maintain **已经有完整的发版构建系统**：

#### 1.1 后端模块（已存在）

**releasebuild**：
- ✅ 受控的后台发版构建
- ✅ 源码允许列表（write blast radius 控制）
- ✅ 单一活跃构建任务保证
- ✅ 管道步骤：pack → test-245 → test-docker → upload → register
- ✅ 人工发版门（publish 是人工决定）

**distribution**：
- ✅ 文件上传：`POST /maintain-api/admin/downloads/artifacts`
- ✅ 版本检查：`GET /maintain-api/distribution/version-check`
- ✅ 版本列表：`GET /maintain-api/distribution/versions`

**httpapi**：
- ✅ 完整的 HTTP API 端点
- ✅ 权限控制（super_admin + X-Tenant: default）
- ✅ 票据系统（安全下载）

#### 1.2 前端模块（需完善）

**maintain-web**：
- ✅ Vue 3 + TypeScript + Vite
- ⚠️ 现有页面功能不完整
- ❌ 缺少完整的发版构建控制页面
- ❌ 缺少安装程序编译控制
- ❌ 缺少版本生成控制

### 2. llm-gateway-go 中现有资源

#### 2.1 安装程序（已完成）

**位置**：`llm-gateway-go/installer/`
- ✅ 完整的安装器（支持 lite/full 两种模式）
- ✅ 多平台支持（Linux/macOS/Windows/国产平台）
- ✅ 编译脚本：`scripts/build-installer.sh`
- ✅ 完整构建脚本：`scripts/build-release.sh`
- ✅ 发版上传脚本：`scripts/release-publish.sh`
- ✅ 自动升级脚本：`scripts/upgrade.sh`

#### 2.2 版本管理（已完成）

**现有脚本**：
- ✅ `scripts/bump-version.sh` - 自动递增版本号
- ✅ 版本 SSOT：`version.json`（单一真实源）
- ✅ 支持跨 checkout 机器级计数器

### 3. 缺失的环节

从我的脚本到最终用户的完整流程缺失的部分：

```
我的脚本 (bash)     ai-native-maintain 网页
    ↓        ↓
make build-release     →        [需要添加] 自动化构建启动按钮
    ↓ ↓
make release-publish   → [需要添加] 发版管理界面
    ↓ ↓
        [ai-native-maintain API]
     ↓
    /maintain-api/distribution/versions
     ↓
        用户检查更新和下载
```

## 完善方案

### 阶段 1：后端 API 完善（1-2 天）

#### 1.1 新增"发版构建"API 端点

**路由**：`POST /maintain-api/admin/releases/build`

```go
// AdminStartBuildRelease 启动发版构建（后台任务）
// 需要：super_admin + X-Tenant: default
// 请求体：
{
    "source_root": "/path/to/llm-gateway-go",  // 源码根目录
    "git_ref": "main",     // git 分支/tag
    "skip_upload": false,         // 是否跳过上传
    "skip_tests": false    // 是否跳过测试
}
// 响应：
{
    "build_id": "build_12345",
    "status": "queued",
    "created_at": "2026-12-05T...",
    "source_root": "/path/to/llm-gateway-go"
}
```

**路由**：`GET /maintain-api/admin/releases/builds/{build_id}`

```go
// AdminGetBuildStatus 查询构建状态
// 响应：
{
    "build_id": "build_12345",
    "status": "in_progress",  // queued | in_progress | completed | failed
    "progress": {
        "step": "pack",
        "step_index": 1,
        "total_steps": 5
    },
    "logs": "...",  // 实时日志
    "version": "2.6.21",
    "created_at": "2026-12-05T...",
    "started_at": "2026-12-05T...",
    "completed_at": null,
    "error": null
}
```

**路由**：`POST /maintain-api/admin/releases/{version}/publish`

```go
// AdminConfirmPublishRelease 确认发版（人工门）
// 需要：super_admin + X-Tenant: default
// 响应：
{
    "version": "2.6.21",
    "published": true,
    "published_at": "2026-12-05T...",
    "public_url": "https://maintain.kxpms.cn/maintain-api/distribution/versions"
}
```

#### 1.2 SSE 流端点（实时日志）

**路由**：`GET /maintain-api/admin/releases/builds/{build_id}/logs`

- 实时推送构建日志
- 实现为 Server-Sent Events (SSE)
- 建议复用现有的 `buildEventHub`

#### 1.3 安装程序编译专项 API

**路由**：`POST /maintain-api/admin/releases/compile-installer`

```go
// AdminCompileInstaller 触发安装程序编译
// 请求体：
{
    "version": "2.6.21",
    "platforms": ["linux-amd64", "darwin-arm64", "windows-amd64"]  // 可选，默认全部
}
// 响应：
{
    "task_id": "installer_12345",
    "version": "2.6.21",
    "status": "queued",
    "platforms": ["linux-amd64", "darwin-arm64", "windows-amd64"]
}
```

**路由**：`GET /maintain-api/admin/releases/compile-installer/{task_id}`

```go
// 返回编译进度和状态
{
    "task_id": "installer_12345",
    "version": "2.6.21",
    "status": "in_progress",
    "completed_platforms": ["linux-amd64"],
    "pending_platforms": ["darwin-arm64", "windows-amd64"],
    "failed_platforms": [],
    "progress": "1/3"
}
```

### 阶段 2：前端网页完善（2-3 天）

#### 2.1 发版构建控制页面

**路径**：`/maintain-api/admin/release-builds`

**功能**：
- [x] 启动新构建
  - 输入框：源码根目录
  - 选择框：git 分支/tag
  - 复选框：skip_upload, skip_tests
  - 按钮：Start Build
  
- [x] 显示构建列表
  - 表格：构建 ID, 状态, 进度, 版本, 创建时间
  - 自动刷新（每 2 秒）
  
- [x] 实时日志查看
  - 展开面板：显示构建日志（SSE 流）
  - 自动滚动
  - 日志级别着色
  
- [x] 状态指示
  - 颜色：queued (灰) → in_progress (蓝) → completed (绿) / failed (红)

#### 2.2 发版管理页面

**路径**：`/maintain-api/admin/releases`

**功能**：
- [x] 发版列表
  - 表格：版本号, 状态 (pending/published), 创建时间, 操作
  
- [x] 版本详情面板
  - 版本号、构建时间、发版者
  - 包含的文件列表（各平台安装器）
  - 下载统计
  
- [x] 发版操作
  - "发版"按钮（确认后 → published）
  - "回滚"按钮（将已发版改为 archived）
  - "删除"按钮（删除未发版版本）

#### 2.3 安装程序编译控制面板

**路径**：`/maintain-api/admin/installer-compile`

**功能**：
- [x] 编译任务启动
  - 输入框：版本号
  - 多选框：选择平台
  - 按钮：Compile
  
- [x] 编译进度显示
  - 进度条：X/8 平台完成
  - 完成列表：✓ linux-amd64, ✓ darwin-arm64, ...
  - 失败列表（如有）：✗ windows-arm64, ...
  
- [x] 编译日志
  - 实时日志流
  - 可展开/折叠

#### 2.4 仪表板（概览页面）

**路径**：`/maintain-api/admin/release-dashboard`

**显示**：
- 最新版本号
- 最近的构建
- 进行中的任务
- 本周发版统计
- 下载统计

### 阶段 3：后端实现（3-4 天）

#### 3.1 修改 httpapi/server.go

```go
// 添加新路由
mux.Handle("POST /maintain-api/admin/releases/build", 
    admin(http.HandlerFunc(s.AdminStartBuildRelease)))
mux.Handle("GET /maintain-api/admin/releases/builds/{build_id}", 
    admin(http.HandlerFunc(s.AdminGetBuildStatus)))
mux.Handle("GET /maintain-api/admin/releases/builds/{build_id}/logs", 
    admin(http.HandlerFunc(s.AdminBuildLogs)))
mux.Handle("POST /maintain-api/admin/releases/{version}/publish", 
    admin(http.HandlerFunc(s.AdminConfirmPublishRelease)))

mux.Handle("POST /maintain-api/admin/releases/compile-installer", 
    admin(http.HandlerFunc(s.AdminCompileInstaller)))
mux.Handle("GET /maintain-api/admin/releases/compile-installer/{task_id}", 
    admin(http.HandlerFunc(s.AdminGetInstallerCompileStatus)))
```

#### 3.2 实现构建启动处理

```go
func (s *Server) AdminStartBuildRelease(w http.ResponseWriter, r *http.Request) {
    // 1. 解析请求
    var req struct {
        SourceRoot string `json:"source_root"`
        GitRef     string `json:"git_ref"`
 SkipUpload bool   `json:"skip_upload"`
 SkipTests  bool   `json:"skip_tests"`
    }
    
    // 2. 验证源码根目录在允许列表中
    
    // 3. 调用 releaseBuilds.Start() 启动后台任务
    
    // 4. 返回任务 ID
}
```

#### 3.3 实现状态查询处理

```go
func (s *Server) AdminGetBuildStatus(w http.ResponseWriter, r *http.Request) {
    buildID := r.PathValue("build_id")
    
    // 从数据库查询构建状态
    // 返回进度、日志、版本等信息
}
```

#### 3.4 实现日志 SSE 流

```go
func (s *Server) AdminBuildLogs(w http.ResponseWriter, r *http.Request) {
    buildID := r.PathValue("build_id")
    
    // 设置 SSE 头
    w.Header().Set("Content-Type", "text/event-stream")
    w.Header().Set("Cache-Control", "no-cache")
    w.Header().Set("Connection", "keep-alive")
    
    // 订阅构建事件
    // 实时推送日志到客户端
}
```

### 阶段 4：数据库模式完善（1 天）

需要增加新的表和字段以支持新功能：

```sql
-- 发版构建任务表
CREATE TABLE release_build_jobs (
    id UUID PRIMARY KEY,
    version VARCHAR,
    status VARCHAR,  -- queued, in_progress, completed, failed
    source_root VARCHAR,
    git_ref VARCHAR,
    skip_upload BOOLEAN,
    skip_tests BOOLEAN,
    logs TEXT,
    error TEXT,
    created_at TIMESTAMP,
    started_at TIMESTAMP,
    completed_at TIMESTAMP
);

-- 安装程序编译任务表
CREATE TABLE installer_compile_tasks (
    id UUID PRIMARY KEY,
    version VARCHAR,
    platforms TEXT[],  -- 平台列表
    status VARCHAR,
    progress TEXT,
    created_at TIMESTAMP,
    completed_at TIMESTAMP
);

-- 发版状态表（扩展）
ALTER TABLE releases ADD COLUMN published_by VARCHAR;
ALTER TABLE releases ADD COLUMN published_at TIMESTAMP;
```

## 完整流程图

```
web UI (maintain-web)
    ↓
1. 点击 "Start Build"
    ↓
2. POST /maintain-api/admin/releases/build
    ↓
ai-native-maintain 后端
    ↓
3. 验证 + 在 releaseBuilds 中排队
    ↓
4. 后台执行 scripts/release-pipeline.sh
    ├─ pack (编译)
    ├─ test-245
    ├─ test-docker
    ├─ upload
    └─ register
    ↓
5. 存储版本 (status=pending)
    ↓
web UI 实时显示进度
    ├─ GET /maintain-api/admin/releases/builds/{build_id} (轮询)
    └─ GET /maintain-api/admin/releases/builds/{build_id}/logs (SSE)
    ↓
6. 构建完成
    ↓
7. 点击 "Publish" 按钮
    ↓
8. POST /maintain-api/admin/releases/{version}/publish
    ↓
9. 状态变更：pending → published
    ↓
10. 用户可见：GET /maintain-api/distribution/versions
```

## 实施时间表

### 第 1 周（优先级 P0）
- Day 1-2: 后端 API 实现（构建启动、状态查询）
- Day 2-3: 前端构建页面基础
- Day 3: 数据库迁移
- Day 4: 集成测试

### 第 2 周（优先级 P1）
- Day 1-2: 安装程序编译专项功能
- Day 2-3: 发版管理页面完善
- Day 3-4: 仪表板和监控
- Day 5: 生产部署准备

## 关键设计决策

### 1. 单一活跃构建保证

现有 releasebuild.Runner 已经实现了这一点：
- 进程内：单个 buildSlot
- 跨进程：store.ClaimReleaseBuildJob（原子插入）

网页需要在 UI 上反映这一点：
- 如果已有构建在运行，"Start Build" 按钮应该禁用
- 显示"当前正在进行的构建"

### 2. 人工发版门

**设计原则**：
- 构建失败 ⇒ 仅管理员看到（不会进入目录）
- 构建成功 ⇒ pending 状态（需要人工确认）
- 确认发版 ⇒ published 状态（用户可见）

网页需要清晰表示这个决策流：
- "Build Completed" → 等待人工审核
- "Review & Publish" → 确认后发版
- "Published" → 用户可用

### 3. 源码安全（write blast radius）

releasebuild.Runner 只允许在 allowlist 中的目录执行构建。

网页需要：
- 仅显示允许的源码根目录
- 允许选择 git ref（分支/tag）
- 限制特殊字符

### 4. 日志可见性

**设计**：
- 进行中的构建：实时显示日志
- 已完成的构建：保存完整日志
- 失败构建：高亮错误行

实现方式：
- SSE：实时日志流（进行中）
- 数据库：历史日志查询（已完成）

## 技术栈选择

### 后端
- Go 1.27
- 现有的 store.Repository + releasebuild.Runner
- 新增 SSE 中间件（复用 buildEventHub）

### 前端
- Vue 3
- TypeScript
- Vite
- 实时刷新（2 秒轮询）

### 数据库
- PostgreSQL
- 新增 3 张表，扩展现有表

## 风险和缓解

### 风险 1: 构建时间过长
**缓解**：
- 显示进度条
- 允许后台运行（用户可关闭页面）
- 保存构建历史

### 风险 2: 多用户并发操作
**缓解**：
- 使用原子操作（ClaimReleaseBuildJob）
- 乐观锁（for update）
- 清晰的错误提示

### 风险 3: 存储空间占用
**缓解**：
- 自动清理旧构建（>30 天）
- 离线包压缩存储
- 定期存档

## 下一步行动

### 立即开始（今天）
1. ✅ 分析现有系统（本文档完成）
2. ⏳ 设计数据库模式
3. ⏳ 实现后端 API（构建启动）

### 本周完成
4. ⏳ 实现状态查询 API
5. ⏳ 实现 SSE 日志流
6. ⏳ 前端基础页面

### 下周完成
7. ⏳ 安装程序编译专项
8. ⏳ 发版管理完善
9. ⏳ 生产部署

## 参考资源

- **现有 releasebuild 文档**：ai-native-maintain 源码
- **现有 distribution 文档**：ai-native-maintain 源码
- **安装程序脚本**：llm-gateway-go/scripts/
- **现有网页**：ai-native-maintain/maintain-web/

---

## 总结

ai-native-maintain **已经有完整的后端基础设施**（发版构建、文件分发、权限控制），
现在需要：

1. **完善后端 API**（2-3 天）
   - 构建启动和状态查询
   - 实时日志流 (SSE)
   - 发版确认（人工门）

2. **完善前端网页**（2-3 天）
   - 构建控制面板
   - 发版管理界面
   - 安装程序编译控制

3. **集成测试**（1 天）
   - 完整流程验证
   - 性能测试
   - 生产部署准备

通过这三个阶段，就能实现完整的"网页 → 自动化构建 → 自动化发版 → 用户下载"闭环。
