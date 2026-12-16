# LLM Gateway 跨平台安装程序完整方案

**版本**：1.0 | **创建日期**：2026-12-10 | **状态**：设计阶段

---

## 目录

1. [执行摘要](#执行摘要)
2. [需求分析](#需求分析)
3. [完整安装流程](#完整安装流程)
4. [UI/UX 设计](#uiux-设计)
5. [技术实现方案](#技术实现方案)
6. [打包与分发](#打包与分发)
7. [验收标准](#验收标准)

---

## 执行摘要

### 目标

为 llm-gateway-go 提供一个**统一的、跨平台的、易用的**安装解决方案，支持三种形态：

| 形态 | 目标用户 | 交付方式 | 体验 |
|------|----------|----------|------|
| **图形化安装** | 企业用户、非技术用户 | Windows MSI / macOS DMG | 点击下一步完成安装 |
| **终端安装** | Linux 系统管理员、DevOps | Bash 脚本 / deb / rpm | `curl -sSL https://get.llm-gw.io \| bash` |
| **开发者安装** | 程序员、贡献者 | npm（源码树）/ yarn / GitHub | `npm install -g ./npm/llm-gw-installer`（registry 包 `@kaixuan/llm-gw-installer` 尚未首发） |

### 核心特性

✅ **智能模式选择** — 根据系统自动推荐 lite/full，用户可手动切换  
✅ **交互式配置** — 安装过程中实时填写端口、密码、存储模式、License  
✅ **自动验证** — 安装完成后自动检查容器、端点、数据库  
✅ **一键激活** — 支持自动注册、在线激活、离线激活  
✅ **多语言支持** — 中文、英文、自动检测系统语言  
✅ **易卸载管理** — 卸载时支持保留数据 / 彻底清理  

### 交付成物

```
llm-gateway-go/
├── installer/       # CLI 安装器（已存在，增强）
├── installer-gui/   # Wails GUI（完善实现）
├── docs/INSTALLER_*.md     # 本文档 + 用户指南
├── scripts/
│   ├── install.sh   # Linux/macOS 一键安装
│   ├── install.ps1         # Windows PowerShell 安装
│   └── macos-build-dmg.sh  # macOS DMG 打包脚本
├── packaging/# 打包配置
│   ├── windows-msi/ # WiX MSI 配置
│   ├── macos-dmg/   # DMG 打包脚本
│   └── linux-deb-rpm/      # Debian/RPM 包配置
└── npm-package/     # npm 分发配置
    └── package.json
```

---

## 需求分析

### 场景 1：企业用户（Windows/macOS）

**用户画像**：采购部、IT 经理、运维负责人，不熟悉命令行

**安装流程**：
1. 从 llm-gw.io 官网下载 `LLM-Gateway-Installer.exe` / `LLM-Gateway-Installer.dmg`
2. 双击安装程序
3. 欢迎页 → 许可协议 → 安装路径 → 模式选择 → 配置设置 → 管理员密码 → 自动部署 → 完成
4. 自动打开管理后台链接 `http://localhost:8080/admin`

**关键设计**：
- 预选 lite 模式（大多数中小企业用户）
- 配置以"表单"形式呈现，不要求用户手动编辑 `.env`
- 密码自动生成，用户可选"自定义"
- 安装过程显示进度条，每一步有清晰的状态反馈

### 场景 2：Linux 运维（CentOS/Ubuntu/Debian）

**用户画像**：系统管理员、DevOps 工程师，熟悉命令行

**安装流程**：
```bash
# 一键安装（推荐）
curl -sSL https://get.llm-gw.io/install | bash

# 或通过包管理器
sudo apt-get install llm-gw-installer    # Debian/Ubuntu
sudo dnf install llm-gw-installer  # CentOS/RHEL
```

**配置方式**：
- 交互式终端提示符（TUI）
- 或通过环境变量预设：`LGW_MODE=full LGW_PORT=8080 bash install.sh`

**关键设计**：
- 检测包管理器（apt、dnf、pacman），自动选择最合适的安装方式
- 支持离线模式（所有镜像 / 包预下载到 `/opt/llm-gateway-offline/`）
- 生成 systemd service 文件，支持 `systemctl start llm-gateway`

### 场景 3：开发者（npm / GitHub）

**用户画像**：源代码贡献者、集成开发者

**安装流程**：
```bash
# registry 包 @kaixuan/llm-gw-installer 尚未首发（首发前 404），先从源码树装：
npm install -g ./npm/llm-gw-installer
llm-gw-installer install --mode full --port 9000
```

**配置文件支持**：
```bash
llm-gw-installer install --config ./install.env
```

**关键设计**：
- npm 包包含 CLI 工具和完整的源代码引用（git 仓库链接）
- 支持本地开发模式：`npm run dev:installer`

---

## 完整安装流程

### 总体流程图

```
用户启动 → 系统检测 → 模式选择 → 配置填写 → 权限验证 → 部署 → 验证 → 激活 → 完成
   ↓   ↓    ↓          ↓   ↓       ↓      ↓     ↓     ↓
  平台    Docker/网络/   lite/full   表单      sudo/管 compose 容器/  试用/在线 生成报告
 判定    端口/存储      理员      UP   数据库   /离线
      启动
```

### 详细步骤

#### 第 1 步：平台检测与欢迎

**输入**：无  
**处理**：
- 检测操作系统（Windows/macOS/Linux）
- 检测 Docker 安装状态
- 检测网络连通性
- 检测现有安装

**输出**：
- **Windows/macOS GUI**：显示欢迎页面
- **Linux CLI**：进入 TUI 菜单
- **已安装**：提示升级或卸载

---

#### 第 2 步：模式选择（lite vs full）

**设计**：

| 维度 | Lite | Full |
|------|------|------|
| **存储** | SQLite（容器内） | PostgreSQL（外部） |
| **缓存** | 内存（容器内） | Redis（外部） |
| **推荐用户** | 开发 / 演示 / 小规模 | 生产 / 多副本 / 企业 |
| **启动时间** | < 10 秒 | 30-60 秒（首次）|
| **数据持久化** | Bind mount | 外部 PG |
| **扩展性** | ✗ | ✓ |

**UI 交互**：

```
╔════════════════════════════════════════╗
║  选择安装模式     ║
╠════════════════════════════════════════╣
║            ║
║  ◉ Lite 模式（推荐） 推荐║
║    └─ 适合：演示、开发、单机           ║
║       存储：SQLite（无需 PostgreSQL）  ║
║       缓存：内存（无需 Redis）  ║
║     ║
║  ◯ Full 模式 高级 ║
║    └─ 适合：生产环境、多副本           ║
║       存储：PostgreSQL          ║
║       缓存：Redis        ║
║     ║
║  [下一步] [取消]  ║
╚════════════════════════════════════════╝
```

**逻辑**：
- 首次安装默认选 lite
- 用户可手动切换
- lite 模式下跳过 PostgreSQL/Redis 配置

---

#### 第 3 步：配置填写

**表单项**（根据模式显示/隐藏）：

```
基础配置：
  ☐ 安装路径           [/opt/llm-gateway/]
  ☐ 端口号      [8080]
  ☐ 语言        [简体中文 ▼]

存储配置（Full 模式独有）：
  ☐ PostgreSQL 主机    [localhost]
  ☐ PostgreSQL 端口    [5432]
  ☐ PostgreSQL 用户名  [postgres]
  ☐ PostgreSQL 密码    [• • • • •] [生成随机]
  ☐ Redis 主机         [localhost]
  ☐ Redis 端口  [6379]

安全配置：
  ☐ 管理员用户名       [admin]
  ☐ 管理员密码  [• • • • •] [生成随机]
  ☐ 确认密码    [• • • • •]
  ☐ JWT 密钥    [• • • • •] [生成随机]

高级选项：
  ☐ 启用 HTTPS         [✓]
  ☐ 自动启动    [✓]
  ☐ 收集诊断信息       [✓]
```

**交互**：
- 每个字段都有实时验证反馈
- 密码字段支持"显示/隐藏"
- "生成随机"按钮自动填充强密码
- 点击"下一步"前进行完整性检查

---

#### 第 4 步：权限验证

**Windows**：
```
系统要求管理员权限以:
  • 安装 Docker Desktop（如未安装）
  • 创建系统服务（可选）
  • 访问 localhost:8080

[是否继续？] [是] [否]
```

**macOS/Linux**：
```
需要输入管理员密码以完成安装：

密码: [• • • • •]
```

---

#### 第 5 步：自动部署

**UI 进度条**：

```
正在安装 LLM Gateway...

[████████░░░░░░░░░░░░] 40%

当前步骤：正在启动 PostgreSQL 容器...

预计剩余时间：1 分 23 秒
```

**后台操作**：
1. 验证 Docker 守护进程
2. 创建必要目录结构
3. 生成 `.env` 文件（chmod 600）
4. 生成 `compose.yml`
5. 拉取 Docker 镜像（带 fallback 机制）
6. 启动容器（`docker compose up -d`）
7. 等待服务健康（轮询 `/healthz` 端点）
8. 执行数据库初始化（Full 模式）
9. 验证数据库连接
10. 生成 JWT 密钥、API 凭证

---

#### 第 6 步：自动验证

**检查项**（按顺序）：

```
验证安装...

[✓] Docker 已连接
[✓] 容器已启动（llm-gateway）
[✓] PostgreSQL 健康检查通过 (Full 模式)
[✓] Redis 健康检查通过 (Full 模式)
[✓] 数据库模式验证通过
[✓] API 端点可访问 (http://localhost:8080)
[✓] 管理后台已初始化
[✓] 诊断工具就绪

所有检查通过 ✓
```

**失败处理**：

如果某个检查失败，显示：
```
[✗] PostgreSQL 健康检查失败

原因：连接超时（30 秒）
建议：
  1. 检查 Docker Desktop 是否运行
  2. 检查端口 5432 是否被占用
  3. 查看完整日志：llm-gw-installer logs
```

---

#### 第 7 步：License 激活

**三种模式**：

**A. 试用激活**（默认）
```
├─ 激活试用许可证
├─ 有效期：30 天
├─ 功能：完整功能
├─ 激活方式：自动（无需输入）
└─ 续期：通过在线激活
```

**B. 在线激活**
```
请输入 License Key：
[________________________________]

[在线激活] [离线激活] [跳过]

正在连接激活服务器...
激活成功 ✓
License 有效期至：2027-12-31
```

**C. 离线激活**（无网络环境）
```
离线激活（适用于隔离网络）

1. 生成请求文件
   [下载 activation.request]

2. 在有网络的机器上
   访问 https://activate.llm-gw.io
   上传 activation.request
   下载 activation.response

3. 上传响应文件
   [选择文件] activation.response
   [验证并激活]
```

---

#### 第 8 步：完成与后续

**完成屏幕**：

```
╔════════════════════════════════════════╗
║  安装完成！       ║
╠════════════════════════════════════════╣
║     ║
║ ✓ LLM Gateway 已成功安装        ║
║            ║
║ 【快速链接】      ║
║   📊 管理后台            ║
║      http://localhost:8080/admin       ║
║     ║
║   📖 文档  ║
║      https://docs.llm-gw.io    ║
║     ║
║   💬 社区支持     ║
║      https://github.com/kxpms/...     ║
║     ║
║ 【安装信息】      ║
║   安装路径：/opt/llm-gateway           ║
║   模式：Lite      ║
║   管理员：admin / (密码已保存)         ║
║   端口：8080      ║
║     ║
║ [打开管理后台] [复制链接] [完成]       ║
╚════════════════════════════════════════╝
```

**生成报告文件**：
```
~/.llm-gateway/installation-report.json
{
  "timestamp": "2026-12-10T15:30:00Z",
  "mode": "lite",
  "platform": "macos",
  "version": "2.6.20",
  "install_path": "/opt/llm-gateway",
  "admin_user": "admin",
  "port": 8080,
  "storage": "sqlite",
  "containers": ["llm-gateway-go"],
  "health_checks": "PASS",
  "license": {
    "type": "trial",
    "expires": "2027-01-10",
    "key": "***"
  }
}
```

---

## UI/UX 设计

### 平台适配

#### Windows（MSI 安装程序 GUI）

**界面规范**：
- DPI 感知，支持 100% / 125% / 150% 缩放
- 深色 / 浅色主题自适应
- 系统字体（Segoe UI）
- 标准 Windows 控件样式

**流程**：
```
欢迎 → 许可 → 路径 → 模式 → 配置 → 密码 → 安装 → 验证 → 激活 → 完成
```

#### macOS（DMG 安装程序）

**设计**：
- 拖拽式安装（.app 拖到应用程序文件夹）
- 或通过 PKG 安装程序

**流程**：
```
欢迎 → 许可 → 路径 → 模式 → 配置 → 密码 → 安装 → 验证 → 激活 → 完成
```

**权限处理**：
- 首次运行提示"开发者无法验证"→ 右键打开
- 管理员密码输入框（优雅的系统对话框）

#### Linux（TUI 终端界面）

**框架**：使用 `bubbletea` (Go TUI 库)

**菜单导航**：
```
╔════════════════════════════════════════╗
║ LLM Gateway 安装程序 v2.6.20   ║
║ ────────────────────────────────────── ║
║     ║
║  > 新建安装       ║
║    检查更新║
║    卸载    ║
║    帮助    ║
║    退出    ║
║     ║
║  按 ↑↓ 选择, 按 Enter 确认      ║
╚════════════════════════════════════════╝
```

---

### 交互设计（通用）

#### 表单验证反馈

**实时验证**：
- 输入时显示绿色勾（✓）或红色叉（✗）
- 错误消息显示在字段下方（红色，小字号）

**示例**：
```
管理员密码 [• • • • •]
✓ 长度：8 字符以上
✓ 包含大写字母
✓ 包含数字
✗ 包含特殊字符（需要）
```

#### 进度提示

**多级反馈**：
1. **步骤进度条**：显示当前步骤（N/M）
2. **当前操作**：清晰的中英文文字说明
3. **实时日志**：（可展开的"详细信息"）

---

## 技术实现方案

### 架构

```
┌─────────────────────────────────────────────┐
│          用户界面层（UI/UX）         │
├─────────────────────────────────────────────┤
│  Windows MSI   │  macOS DMG   │  Linux TUI  │
│  (Wix)        │  (bash)      │  (bubbletea)│
└────────┬───────────┬──────────────┬─────────┘
  │    │       │
┌────────▼───────────▼──────────────▼─────────┐
│      统一的安装程序内核（Go 二进制）  │
├─────────────────────────────────────────────┤
│  • 参数解析     │
│  • 配置管理     │
│  • Docker 编排         │
│  • 数据库初始化 │
│  • 健康检查     │
│  • License 激活 │
│  • 升级 / 卸载         │
└────────┬────────────────────────────────────┘
  │
┌────────▼────────────────────────────────────┐
│      系统与依赖层       │
├─────────────────────────────────────────────┤
│  • Docker Compose      │
│  • PostgreSQL 容器     │
│  • Redis 容器   │
│  • llm-gateway-go 容器        │
│  • SQLite（Lite 模式） │
└─────────────────────────────────────────────┘
```

### 技术栈

| 组件 | 技术 | 版本 | 说明 |
|------|------|------|------|
| **CLI 核心** | Go | 1.22+ | 跨平台单二进制 |
| **GUI 框架** | Wails | v2.5+ | Electron 替代品，更轻 |
| **TUI 框架** | bubbletea | 最新 | Go 终端 UI 库 |
| **包管理** | npm | 最新 | npm 包发布 |
| **打包** | WiX / DMG / deb | 最新 | 操作系统原生包 |
| **CI/CD** | GitHub Actions | v4 | 自动化构建 / 发布 |

### 文件结构（新增 & 修改）

```
llm-gateway-go/
├── installer-gui/
│   ├── frontend/          # Wails 前端
│   │   ├── src/
│   │   │   ├── App.vue          # 主容器
│   │   │   ├── pages/
│   │   │   │   ├── Welcome.vue
│   │   │   │   ├── ModeSelect.vue
│   │   │   │   ├── ConfigForm.vue
│   │   │   │   ├── Installing.vue
│   │   │   │   ├── Verification.vue
│   │   │   │   ├── Activation.vue
│   │   │   │   └── Complete.vue
│   │   │   ├── components/
│   │   │   ├── stores/          # Pinia 状态管理
│   │   │   └── utils/
│   │   └── wails.json
│   ├── cmd/gui/
│   │   └── main.go       # Wails 后端入口
│   └── internal/
│       ├── backend.go    # Wails 绑定方法
│       └── config.go            # 配置管理
│
├── installer/      # CLI 安装器（增强）
│   ├── cmd/llm-gw-installer/
│   │   ├── main.go       # 主入口
│   │   ├── gui.go        # GUI 模式入口
│   │   ├── tui.go        # TUI 模式入口
│   │   ├── cli.go # CLI 参数处理
│   │   └── ...（已有文件）
│   └── internal/
│
├── scripts/
│   ├── install.sh # Linux/macOS 一键安装
│   ├── install.ps1       # Windows PowerShell 安装
│   ├── macos-build-dmg.sh       # macOS DMG 打包
│   └── windows-build-msi.ps1    # Windows MSI 打包
│
├── packaging/
│   ├── windows-msi/
│   │   ├── Product.wxs   # WiX 源码
│   │   ├── Banner.bmp    # UI 资源
│   │   └── Dialog.bmp
│   ├── macos-dmg/
│   │   ├── dmg.json      # DMG 配置
│   │   └── background.png
│   └── linux-deb-rpm/
│       ├── control# Debian 控制文件
│       ├── llm-gw-installer.spec # RPM 规格文件
│       └── postinst      # 安装后脚本
│
├── npm-package/
│   ├── package.json
│   ├── bin/
│   │   └── llm-gw-installer
│   ├── lib/
│   │   ├── installer-windows.exe
│   │   ├── installer-macos.app
│   │   └── installer-linux
│   └── README.md
│
└── docs/
    ├── INSTALLER_COMPREHENSIVE_PLAN.md  # 本文档
    ├── INSTALLER_USER_GUIDE.md   # 用户指南
    └── INSTALLER_DEV_GUIDE.md    # 开发指南
```

---

## 打包与分发

### 分发渠道

#### 1. 官网直接下载

```
https://llm-gw.io/download/

└─ Windows
   ├─ LLM-Gateway-Installer-2.6.20.exe (60 MB)
   └─ 校验和：SHA256
└─ macOS
   ├─ LLM-Gateway-Installer-2.6.20-arm64.dmg (45 MB)
   ├─ LLM-Gateway-Installer-2.6.20-x86_64.dmg (50 MB)
   └─ 校验和：SHA256
└─ Linux
   ├─ llm-gw-installer-2.6.20.deb (35 MB)
   ├─ llm-gw-installer-2.6.20.rpm (35 MB)
   └─ llm-gw-installer-2.6.20.tar.gz (30 MB)
```

#### 2. 一键安装脚本

```bash
# Linux / macOS
curl -sSL https://get.llm-gw.io/install | bash

# Windows (PowerShell)
(New-Object Net.WebClient).DownloadString('https://get.llm-gw.io/install.ps1') | PowerShell.exe -
```

#### 3. 包管理器

```bash
# Ubuntu / Debian
sudo apt-add-repository ppa:kxpms/llm-gateway
sudo apt-get update
sudo apt-get install llm-gw-installer

# CentOS / RHEL
sudo dnf copr enable kxpms/llm-gateway
sudo dnf install llm-gw-installer

# macOS (Homebrew)
brew install kxpms/tap/llm-gateway-installer

# Arch Linux
yay -S llm-gw-installer

# npm / yarn（registry 包尚未首发，先从源码树装）
npm install -g ./npm/llm-gw-installer
# 首发后可用：npm install -g @kaixuan/llm-gw-installer
```

#### 4. Docker 容器中安装

```dockerfile
FROM ubuntu:22.04
RUN apt-get update && apt-get install -y \
    curl docker.io
RUN curl -sSL https://get.llm-gw.io/install | bash
```

---

### 打包脚本

#### Windows MSI 打包

```powershell
# scripts/windows-build-msi.ps1

$version = "2.6.20"
$outputDir = "build/windows"

# 1. 编译 Go 二进制
go build -o "$outputDir/llm-gw-installer.exe" ./installer/cmd/llm-gw-installer

# 2. 编译 Wails GUI
cd installer-gui
wails build -o "$outputDir/LLM-Gateway-Installer.exe" -platform windows -arch amd64

# 3. 生成 MSI
heat.exe dir "$outputDir" -o "$outputDir/files.wxs"
candle.exe packaging/windows-msi/Product.wxs -o "$outputDir/Product.wixobj"
candle.exe "$outputDir/files.wxs" -o "$outputDir/files.wixobj"
light.exe "$outputDir/Product.wixobj" "$outputDir/files.wixobj" \
  -o "dist/LLM-Gateway-Installer-$version.msi"
```

#### macOS DMG 打包

```bash
# scripts/macos-build-dmg.sh

VERSION="2.6.20"
OUTPUT_DIR="build/macos"

# 1. 编译通用二进制（arm64 + x86_64）
mkdir -p "$OUTPUT_DIR/arm64" "$OUTPUT_DIR/x86_64"

# arm64
GOARCH=arm64 go build -o "$OUTPUT_DIR/arm64/llm-gw-installer" ./installer/cmd/llm-gw-installer

# x86_64
GOARCH=amd64 go build -o "$OUTPUT_DIR/x86_64/llm-gw-installer" ./installer/cmd/llm-gw-installer

# 2. 合并为 universal
lipo -create \
  "$OUTPUT_DIR/arm64/llm-gw-installer" \
  "$OUTPUT_DIR/x86_64/llm-gw-installer" \
  -output "$OUTPUT_DIR/llm-gw-installer"

# 3. 编译 Wails GUI
cd installer-gui
wails build -o "$OUTPUT_DIR/Wails" -platform darwin -arch universal2

# 4. 生成 DMG
mkdir -p "LLM-Gateway"
cp "$OUTPUT_DIR/llm-gw-installer" "LLM-Gateway/"
cp -r "$OUTPUT_DIR/Wails/LLM-Gateway.app" "LLM-Gateway/"
cp packaging/macos-dmg/background.png "LLM-Gateway/.background/"

hdiutil create -volname "LLM-Gateway $VERSION" \
  -srcfolder LLM-Gateway \
  -ov -format UDZO \
  "dist/LLM-Gateway-$VERSION.dmg"
```

---

## 验收标准

### 功能验收

#### Windows MSI 安装程序

- [ ] 双击 MSI 文件可正常启动安装向导
- [ ] 欢迎页、许可协议、安装路径选择显示正确
- [ ] 模式选择（lite/full）可正常切换
- [ ] 配置表单的所有字段可填写和验证
- [ ] 管理员密码生成和自定义均可用
- [ ] 安装过程显示进度条和实时日志
- [ ] 验证步骤全部通过后显示完成页面
- [ ] 点击"打开管理后台"可访问 `http://localhost:8080/admin`
- [ ] 卸载时提示保留数据或彻底清理选项
- [ ] 安装报告文件已生成到正确位置

#### macOS DMG 安装程序

- [ ] 打开 DMG 可看到应用程序和说明文字
- [ ] 拖拽应用到应用程序文件夹可正常安装
- [ ] 首次运行提示"开发者无法验证"可右键打开
- [ ] 安装向导流程与 Windows 一致
- [ ] 生成的 `/usr/local/bin/llm-gw-installer` 命令行工具可用
- [ ] 支持自动启动（`launchd` agent）

#### Linux 安装程序

- [ ] `curl -sSL https://get.llm-gw.io/install | bash` 可正常执行
- [ ] 交互式 TUI 菜单正常显示
- [ ] `apt-get install llm-gw-installer` 可成功安装（Ubuntu）
- [ ] `dnf install llm-gw-installer` 可成功安装（CentOS）
- [ ] `systemctl start llm-gateway` 可正常启动服务
- [ ] `systemctl status llm-gateway` 显示服务状态

#### npm 包安装

- [ ] `npm install -g @kaixuan/llm-gw-installer` 可成功安装
- [ ] `llm-gw-installer --version` 显示正确版本号
- [ ] `llm-gw-installer install` 进入交互式安装
- [ ] `llm-gw-installer install --config ./install.env` 使用配置文件安装

---

### 质量验收

#### 功能完整性

- [ ] 所有 UI 界面都已实现（欢迎 / 配置 / 验证 / 激活 / 完成）
- [ ] 所有业务流程已验证（新建 / 更新 / 卸载）
- [ ] 错误处理覆盖所有异常场景（Docker 失败 / 网络问题 / 权限不足）
- [ ] 多语言支持（至少中文和英文）

#### 安全性

- [ ] 密码存储使用 `.env` chmod 600 保护
- [ ] 敏感信息不会被打印到日志
- [ ] SQL 注入防护（参数化查询）
- [ ] 升级时不会重新生成加密密钥

#### 性能

- [ ] Lite 模式启动时间 < 30 秒
- [ ] Full 模式启动时间 < 2 分钟
- [ ] GUI 界面响应时间 < 100 ms
- [ ] 大文件转移不会导致内存泄漏

#### 兼容性

- [ ] 在 Windows 10/11 上测试通过
- [ ] 在 macOS 11+ 上测试通过
- [ ] 在 Ubuntu 20.04 / 22.04 上测试通过
- [ ] 在 CentOS 8+ 上测试通过
- [ ] 在 Docker Desktop / Colima 上测试通过

---

### 文档验收

- [ ] 用户快速开始指南已完成
- [ ] 管理员配置文档已完成
- [ ] 故障排查指南已完成
- [ ] 开发者贡献指南已完成
- [ ] README 中的安装说明已更新

---

## 交付时间表

| 阶段 | 任务 | 时间 |
|------|------|------|
| **Phase 1** | 需求分析 & UI 设计文档 | 完成✅ |
| **Phase 2** | GUI 实现（Wails） | 2 周 |
| **Phase 3** | 打包脚本（Windows/macOS/Linux） | 2 周 |
| **Phase 4** | npm 包配置 & 发布 | 1 周 |
| **Phase 5** | License 激活集成 | 1 周 |
| **Phase 6** | 完整集成测试 & 修复 | 2 周 |
| **Phase 7** | 文档编写 & 发布 | 1 周 |
| **总计** | | ~10 周 |

---

## 下一步行动

1. **审批本设计文档** — 确认需求范围、时间表、验收标准
2. **启动 Phase 2** — GUI 实现
3. **并行启动 Phase 3** — 打包脚本
4. **建立 CI/CD 流水线** — 自动化构建和测试

---

**文档版本**：1.0 | **最后更新**：2026-12-10 | **状态**：设计完成，待审批
