# LLM Gateway 安装器

**目标**：为 LLM Gateway 创建跨平台的图形化安装程序

---

## 🚀 快速开始（立即可用）

### TUI 版本（终端界面）✅ 生产就绪

**已编译二进制**：`llm-gateway-installer-tui` (11MB)

```bash
# 1. 下载二进制（位于 installer-gui/ 目录）
cd installer-gui

# 2. 运行安装程序
./llm-gateway-installer-tui

# 3. 按照交互式向导完成安装
#    - 选择 Lite 模式（SQLite）或 Full 模式（PostgreSQL）
#    - 配置端口、管理员密码
#    - 自动完成数据库初始化
#    - 安装完成后自动验证
```

**功能完整性**：
- ✅ Lite 模式（SQLite 单机部署）
- ✅ Full 模式（PostgreSQL 生产部署）
- ✅ 数据库自动初始化（3 个迁移脚本）
- ✅ 系统服务注册（Windows/macOS/Linux）
- ✅ 安装后自动验证（L0-L2 健康检查）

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
│   ├── core/          # 核心安装逻辑（复用 installer）
│   ├── database/      # SQLite 初始化
│   └── service/       # 系统服务管理
├── frontend/          # Wails 前端（React/Vue）
├── assets/            # 图标、资源文件
├── go.mod
└── README.md
```

---

## 技术栈

- **GUI**: Wails v2（Go + Web 技术）
- **TUI**: Bubble Tea（优雅的终端 UI）
- **数据库**: SQLite（嵌入式，零配置）
- **服务管理**: kardianos/service（跨平台）

---

## 安装流程

1. 欢迎界面
2. 许可协议
3. 安装模式选择（Lite/Full）
4. 安装路径选择
5. 配置设置（端口、管理员密码）
6. 安装确认
7. 安装进度
8. 完成界面

---

## 开发计划

### 阶段 1：技术验证（当前）
- [x] 创建项目结构
- [ ] 创建简单 GUI 原型
- [ ] 创建简单 TUI 原型
- [ ] 验证跨平台编译

### 阶段 2：核心功能
- [ ] 安装流程页面
- [ ] 配置表单与验证
- [ ] 进度显示
- [ ] 系统服务安装

### 阶段 3：数据库初始化
- [ ] SQLite 初始化
- [ ] 数据库迁移
- [ ] 种子数据导入

### 阶段 4：系统集成
- [ ] Windows Service
- [ ] macOS launchd
- [ ] Linux systemd

### 阶段 5：打包与发布
- [ ] Windows: .exe 安装包
- [ ] macOS: .dmg 安装包
- [ ] Linux: .deb / .rpm + TUI 二进制

---

## 构建命令

```bash
# GUI 应用
cd cmd/gui
go build -o ../../dist/llm-gateway-installer.exe

# TUI 应用
cd cmd/tui
go build -o ../../dist/llm-gateway-installer-tui
```

---

## 使用方法

```bash
# GUI 安装器
./llm-gateway-installer.exe

# TUI 安装器（Linux）
sudo ./llm-gateway-installer-tui
```

---

**状态**: 🚧 开发中  
**最后更新**: 2026-12-05
