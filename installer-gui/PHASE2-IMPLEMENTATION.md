# LLM Gateway 安装程序 GUI - 快速开始

## 项目结构

```
installer-gui/
├── frontend/# Vue 3 前端应用
│   ├── src/
│   │   ├── main.ts       # 应用入口
│   │   ├── App.vue       # 根组件
│   │   ├── stores/
│   │   │   └── installer.ts     # Pinia 状态管理
│   │   ├── composables/
│   │   │   ├── useWails.ts      # Wails 绑定
│   │   │   └── useValidation.ts # 表单验证
│   │   ├── components/
│   │   │   ├── StepNavigation.vue    # 步骤导航
│   │   │   └── steps/
│   │   │       ├── WelcomeStep.vue
│   │   │       ├── LicenseStep.vue
│   │   │       ├── PathSelectStep.vue
│   │   │       ├── ModeSelectStep.vue
│   │   │       ├── ConfigFormStep.vue
│   │   │       ├── PasswordFormStep.vue
│   │   │       ├── InstallingStep.vue
│   │   │       └── CompleteStep.vue
│   │   └── assets/
│   │       └── styles/
│   │    └── global.css
│   ├── index.html
│   ├── package.json
│   ├── vite.config.ts
│   ├── tsconfig.json
│   └── tsconfig.node.json
├── cmd/
│   └── gui/
│       └── main.go       # Wails 应用入口
├── internal/         # 后端业务逻辑（不改）
│   ├── core/
│   ├── service/
│   └── database/
├── wails.json       # Wails 配置
└── go.mod / go.sum

```

## 开发环境设置

### 前置要求

- **Node.js** >= 16
- **Go** >= 1.21
- **Wails CLI** (可选)

### 安装依赖

```bash
# 进入前端目录
cd frontend

# 安装 npm 依赖
npm install

# 返回项目根目录
cd ..

# 安装 Go 依赖
go mod download
```

### 本地开发

#### 方式 1：使用 Wails CLI（推荐）

```bash
# 安装 Wails CLI
go install github.com/wailsapp/wails/v2/cmd/wails@latest

# 运行开发服务
wails dev
```

#### 方式 2：分离开发

**终端 1 - 启动 Vite 开发服务器**：
```bash
cd frontend
npm run dev
```

这会启动 `http://localhost:5173` 的 HMR 开发服务器。

**终端 2 - 启动 Wails 应用**：
```bash
wails dev --loglevel=debug
```

Wails 会自动连接到本地 Vite 服务器进行热更新。

### 构建

```bash
# 构建前端
cd frontend
npm run build
cd ..

# 构建整个应用
wails build -platform windows -arch amd64

# 输出：build/bin/LLM-Gateway-Installer.exe
```

## 功能概览

### 8 步安装流程

1. **欢迎** - 系统检查 & 欢迎信息
2. **许可** - 显示许可协议，需用户确认
3. **路径** - 选择安装位置
4. **模式** - 选择 Lite（快速）或 Full（完整）
5. **配置** - 填写端口、邮箱等配置项
6. **密码** - 设置管理员密码（带强度指示）
7. **安装** - 实时显示安装进度（8 步）
8. **完成** - 显示安装结果 & 访问地址

### 核心特性

✅ **实时验证** - 表单输入实时验证反馈  
✅ **密码强度** - 密码强度指示器  
✅ **Mock 模式** - 无需 Wails 环境演示 UI  
✅ **TypeScript** - 完整类型安全  
✅ **Pinia Store** - 集中式状态管理  
✅ **响应式设计** - 移动端、平板、桌面端自适应  
✅ **深色主题** - 支持系统深色模式  

## API 对接

### Wails 绑定方法

前端通过 `useWails()` composable 调用后端方法：

```typescript
import { useWails } from '@/composables/useWails';

const { callWailsInstall, callWailsValidateConfig } = useWails();

// 验证配置
const result = await callWailsValidateConfig(config);

// 执行安装
const installResult = await callWailsInstall(config);
```

### 后端接口

Go 后端（`cmd/gui/main.go`）提供两个主要方法：

```go
// 安装
func (a *App) Install(config InstallConfig) (*InstallProgress, error)

// 验证配置
func (a *App) ValidateConfig(config InstallConfig) map[string]string
```

## 状态管理

使用 Pinia Store（`stores/installer.ts`）管理全局状态：

```typescript
import { useInstallerStore } from '@/stores/installer';

const store = useInstallerStore();

// 获取状态
store.currentStep      // 当前步骤 (0-7)
store.config    // 安装配置
store.progress         // 安装进度
store.licenseAccepted  // 许可协议是否同意

// 修改状态
store.nextStep()
store.previousStep()
store.updateConfig({ port: 9000 })
store.startInstall()
store.completeInstall()
```

## 验证与测试

### 本地测试

在浏览器开发者工具中查看：

1. **Network** - 检查 Wails 通信
2. **Console** - 查看 TypeScript 编译错误
3. **Vue DevTools** - 检查组件状态

### Mock 模式测试

无需 Wails 环境，直接在浏览器中测试 UI：

```bash
cd frontend
npm run dev
# 访问 http://localhost:5173
# 自动进入 Mock 模式
```

### 完整流程测试

```bash
wails dev
# 安装程序将以调试窗口启动
# 可进行完整的安装流程测试
```

## 常见问题

### Q: 如何修改步骤流程？

A: 编辑 `frontend/src/App.vue` 中的 `stepComponents` 数组和 `StepNavigation.vue` 中的 `stepLabels`。

### Q: 如何添加国际化支持？

A: 
1. 在 `frontend/src` 中创建 `i18n/` 目录
2. 添加 `en.json` 和 `zh.json` 翻译文件
3. 在 `useInstallerStore()` 中添加 `lang` 状态
4. 在各组件中使用翻译函数

### Q: 如何修改样式？

A: 
- 全局样式：`frontend/src/assets/styles/global.css`
- 组件样式：各 `.vue` 文件的 `<style scoped>` 部分
- 颜色变量：修改 CSS `--color-*` 变量

### Q: 如何调试 Wails 通信？

A: 在 `useWails.ts` 中添加 `console.log()` 语句，或在浏览器开发者工具中监听网络请求。

## 部署

### Windows MSI

```bash
# 编译
wails build -platform windows -arch amd64

# 生成 MSI（需要 WiX Toolset）
./scripts/windows-build-msi.ps1
```

### macOS DMG

```bash
# 编译通用二进制
wails build -platform darwin -arch universal2

# 生成 DMG
./scripts/macos-build-dmg.sh
```

### Linux

```bash
# 编译
wails build -platform linux -arch amd64

# 打包 deb
./scripts/linux-build-deb.sh
```

## 下一步

- [ ] 完成后端 Go 绑定方法
- [ ] 集成 License 激活逻辑
- [ ] 编写单元测试（`tests/` 目录）
- [ ] 编写 E2E 测试
- [ ] 本地完整流程测试
- [ ] 打包与分发

---

**更新于**：2026-12-10  
**维护者**：LLM Gateway Team  
**版本**：2.6.20
