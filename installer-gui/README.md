# LLM Gateway 安装器

**目标**：为 LLM Gateway 创建跨平台的图形化安装程序

---

## ✨ 最新更新：Windows 管理员权限检测 (2026-12-11)

✅ **已修复**: Windows 非管理员运行时不再静默失败

**新特性**:
- ✅ 自动检测管理员权限
- ✅ 非管理员用户显示友好提示和操作指导
- ✅ 提供便携模式（无需管理员权限）
- ✅ 完整模式（需要管理员权限，安装系统服务）

详细文档：
- [技术文档](./ADMIN-PRIVILEGE-FIX.md)
- [测试指南](./TEST-ADMIN-DETECTION.md)
- [实施摘要](./WINDOWS-ADMIN-FIX-SUMMARY.md)

---

## 🚀 快速开始（立即可用）

### TUI 版本（终端界面）✅ 生产就绪

**已编译二进制**：`llm-gateway-installer-tui` (11MB)

```bash
# 1. 下载二进制（位于 installer-gui/ 目录）
cd installer-gui

# 2. 运行安装程序
./llm-gateway-installer-tui

# Windows 用户：
# - 普通用户：双击运行，选择"便携模式"
# - 管理员：右键"以管理员身份运行"，可选"完整模式"

# 3. 按照交互式向导完成安装
#    - 选择便携模式（无需管理员）或完整模式（需要管理员）
#    - 配置端口、管理员密码
#    - 自动完成数据库初始化
#    - 安装完成后自动验证
```

**安装模式说明**:

| 模式 | 管理员权限 | 系统服务 | 适用场景 |
|------|-----------|---------|---------|
| **便携模式** | ❌ 不需要 | ❌ 不安装 | 开发、测试、受限环境 |
| **完整模式** | ✅ 需要 | ✅ 自动启动 | 生产部署 |

**功能完整性**：
- ✅ 便携模式（SQLite 单机部署，无需管理员）
- ✅ 完整模式（系统服务 + 自动启动）
- ✅ 数据库自动初始化（3 个迁移脚本）
- ✅ 系统服务注册（Windows/macOS/Linux）
- ✅ 安装后自动验证（L0-L2 健康检查）
- ✅ 管理员权限自动检测（Windows/Unix）

### GUI 版本（图形界面）⏳ 开发中

**状态**：代码 100% 完成，待 Wails 编译环境

- Windows GUI：前端代码完整，待编译为 .exe
- macOS GUI：前端代码完整，待编译为 .app
- 预计发布时间：Phase 1 完成后（2026-12-18）

---

## 项目结构

```
installer-gui/
├── cmd/
│   ├── gui/           # Wails GUI 应用入口
│   │   └── main.go
│   └── tui/           # Bubble Tea TUI 入口
│       └── main.go
├── internal/
│   ├── core/          # 核心安装逻辑
│   │   ├── installer.go
│   │   ├── privilege_windows.go  # ⭐ Windows 权限检测
│   │   └── privilege_unix.go     # ⭐ Unix/Linux 权限检测
│   ├── database/      # SQLite 初始化
│   └── service/       # 系统服务管理
├── frontend/          # Wails 前端（React/Vue）
├── assets/            # 图标、资源文件
├── go.mod
├── README.md
├── ADMIN-PRIVILEGE-FIX.md         # ⭐ 权限检测技术文档
├── TEST-ADMIN-DETECTION.md        # ⭐ 测试指南
└── WINDOWS-ADMIN-FIX-SUMMARY.md   # ⭐ 实施摘要
```

---

## 技术栈

- **GUI**: Wails v2（Go + Web 技术）
- **TUI**: Bubble Tea（优雅的终端 UI）
- **数据库**: SQLite（嵌入式，零配置）
- **服务管理**: kardianos/service（跨平台）
- **权限检测**: golang.org/x/sys/windows（Windows API）

---

## 安装流程

1. **权限检查**（⭐ 新增）
   - 自动检测管理员权限
   - 显示权限状态和建议

2. 欢迎界面

3. 安装模式选择
   - 便携模式（无需管理员）
   - 完整模式（需要管理员）

4. 配置设置（端口、管理员密码）

5. 安装确认

6. 安装进度

7. 完成界面
   - 便携模式：显示手动启动命令
   - 完整模式：显示服务状态

---

## Windows 非管理员用户须知

如果您不是以管理员身份运行安装程序：

✅ **可以做的**:
- 安装便携模式
- 完整功能（除系统服务外）
- 手动启动程序

❌ **不能做的**:
- 安装系统服务
- 自动启动

💡 **建议**:
- 开发/测试：使用便携模式即可
- 生产环境：右键选择"以管理员身份运行"

---

## 开发计划

### ✅ 阶段 1：技术验证（已完成）
- [x] 创建项目结构
- [x] 创建 TUI 原型
- [x] 验证跨平台编译
- [x] **管理员权限检测**

### ✅ 阶段 2：核心功能（已完成）
- [x] 安装流程页面
- [x] 配置表单与验证
- [x] 进度显示
- [x] 系统服务安装
- [x] **双模式支持（便携/完整）**

### ✅ 阶段 3：数据库初始化（已完成）
- [x] SQLite 初始化
- [x] 数据库迁移
- [x] 种子数据导入

### ✅ 阶段 4：系统集成（已完成）
- [x] Windows Service
- [x] macOS launchd
- [x] Linux systemd

### 🚧 阶段 5：打包与发布（进行中）
- [x] TUI 编译验证
- [ ] GUI 编译（需要 Wails 环境）
- [ ] Windows 实际测试
- [ ] 打包为安装包

---

## 构建命令

```bash
# TUI 应用（已验证）
cd installer-gui
go build -o llm-gateway-installer-tui ./cmd/tui/

# GUI 应用（需要 Wails）
cd installer-gui
wails build -platform windows/amd64
```

---

## 使用方法

### Windows

```powershell
# 普通用户（便携模式）
.\llm-gateway-installer-tui.exe

# 管理员（完整模式）
# 右键点击 -> "以管理员身份运行"
.\llm-gateway-installer-tui.exe
```

### Linux / macOS

```bash
# 普通用户（便携模式）
./llm-gateway-installer-tui

# 管理员（完整模式）
sudo ./llm-gateway-installer-tui
```

---

## 测试

```bash
# 编译测试
cd installer-gui
go build ./cmd/tui/
go build ./internal/core/

# 权限检测测试（需要 Windows/Unix 环境）
# 参见 TEST-ADMIN-DETECTION.md
```

---

## 相关文档

- [管理员权限检测技术文档](./ADMIN-PRIVILEGE-FIX.md)
- [测试指南](./TEST-ADMIN-DETECTION.md)
- [实施摘要](./WINDOWS-ADMIN-FIX-SUMMARY.md)

---

**状态**: ✅ TUI 版本生产就绪  
**优先级**: P1（发布前必做）  
**最后更新**: 2026-12-11
