# 部署体系重组改进方案

**目标**：统一安装与部署流程，建立清晰的目录结构和职责划分

---

## 🎯 核心原则

### 1. 两种场景，两套工具链

| 场景 | 工具 | 目标环境 | 核心特性 |
|------|------|----------|----------|
| **全新安装** | `installer` | 开发本地、新服务器 | Docker Compose、单次部署 |
| **生产升级** | `deploy-seamless` | 生产环境（245/154） | 蓝绿切换、符号链接、回滚 |

**关键区别**：
- 全新安装：**不需要**蓝绿切换（首次部署无旧版本）
- 生产升级：**必须**蓝绿切换（保证零停机）

### 2. 版本管理策略

```
生产环境目录结构：/opt/llm-gateway-go/

releases/                    ← 多版本仓库
├── v2.6.20-89bf2eb3/       ← 当前活跃版本
│   ├── gateway             ← 二进制
│   ├── web/                ← 前端资源
│   ├── version.json        ← 版本元数据
│   └── deployment.json     ← 部署记录 (verified=true)
├── v2.6.19-e3af69c1/       ← 前一版本（可回滚）
└── v2.6.18-.../ ← 历史版本（6个月）

current → releases/v2.6.20-89bf2eb3/  ← 原子切换点
gateway → current/gateway     ← 符号链接
web → current/web   ← 符号链接
version.json → current/version.json
```

**关键设计**：
- **符号链接间接层**：`current` 是唯一的切换点
- **原子操作**：`ln -sfn` 是内核级原子操作，无竞态
- **版本隔离**：每个 release 完全独立，不共享文件
- **快速回滚**：只需切换 `current` 指向

---

## 📂 目录结构改进方案

### 现状问题

```
llm-gateway-go/
├── installer/              ← 全新安装模块
├── scripts/                ← 部署脚本混杂
│   ├── deploy-245.sh
│   ├── deploy-seamless.sh
│   ├── build.sh
│   └── ...（100+ 个脚本）
├── deploy/                 ← 部分部署文档
└── docs/                   ← 更多文档

问题：
❌ 新手不知道从哪里开始
❌ 部署脚本与仓库脚本混杂
❌ 文档分散（10+ 个位置）
❌ installer 与 deploy-seamless 职责不清
```

### 改进方案

```
llm-gateway-go/
├── deploy/                      ← 统一部署根目录
│   ├── README.md                ← 单一真相源（SSOT）
│   ├── QUICK-START.md           ← 5分钟快速开始
│   │
│   ├── docs/                    ← 完整部署文档
│   │   ├── 01-scenarios.md      ← 场景对照表
│   │   ├── 02-new-installation.md        ← 全新安装
│   │   ├── 03-blue-green-deployment.md   ← 蓝绿部署
│   │   ├── 04-rollback.md       ← 回滚操作
│   │   ├── 05-troubleshooting.md         ← 故障排查
│   │   └── 06-maintenance.md    ← 日常维护
│   │
│   ├── scripts/                 ← 部署脚本集中
│   │   ├── install/             ← 全新安装脚本
│   │   │   ├── install.sh       ← 包装 installer
│   │   │   ├── install.ps1      ← Windows 版本
│   │   │   └── install.bat
│   │   │
│   │   ├── production/          ← 生产部署脚本
│   │   │   ├── deploy-245.sh    ← 预发布
│   │   │   ├── deploy-154.sh    ← 生产
│   │   │   ├── deploy-seamless.sh        ← 核心引擎
│   │   │   └── rollback.sh      ← 回滚助手
│   │   │
│   │   ├── verification/        ← 验证脚本
│   │   │   ├── pre-deploy-check.sh
│   │   │   ├── post-deploy-verify.sh
│   │   │   └── health-check.sh
│   │   │
│   │   └── lib/                 ← 共享库
│   │       └── deploy-lib/ → ../../scripts/deploy-lib
│   │
│   ├── templates/               ← 配置模板
│   │   ├── env/
│   │   │   ├── lite.env.sample
│   │   │   ├── full.env.sample
│   │   │   └── production.env.sample
│   │   ├── compose/
│   │   │   ├── lite.yml
│   │   │   └── full.yml
│   │   └── systemd/
│   │       ├── llm-gateway-go.service
│   │       └── canary@.service
│   │
│   ├── tests/                   ← 部署测试
│   │   ├── test-lite-install.ps1         ← Lite 模式测试
│   │   ├── test-blue-green-deploy.sh     ← 蓝绿部署测试
│   │   └── test-rollback.sh     ← 回滚测试
│   │
│   └── migrations/              ← 数据库迁移（如需）
│
├── installer/                   ← 全新安装模块
│   ├── cmd/llm-gw-installer/
│   ├── internal/
│   └── bin/
│
├── scripts/                     ← 仓库级脚本（非部署）
│   ├── build.sh
│   ├── test.sh
│   ├── lint.sh
│   └── deploy-lib/              ← 共享库（被 deploy/ 引用）
│
└── docs/
    ├── 01-getting-started.md
    ├── 06-deployment/ → ../deploy/docs/  ← 软链
    └── ...
```

**优势**：
✅ 部署相关内容集中在 `deploy/` 目录  
✅ 清晰的子目录划分（scripts/docs/templates/tests）  
✅ 新手入口明确（`deploy/QUICK-START.md`）  
✅ 文档 SSOT（`deploy/README.md`）  
✅ 测试与代码并排（便于维护）  

---

## 🔄 场景对照表

### 场景 1：开发者本地测试（Lite 模式）

**目标**：快速搭建开发环境，SQLite 内存数据库

**使用工具**：`installer`（Lite 模式）

**执行命令**：
```bash
cd deploy
bash scripts/install/install.sh --mode lite --skip-prompt

# 或直接使用 installer
cd installer
go build -o bin/llm-gw-installer.exe ./cmd/llm-gw-installer
./bin/llm-gw-installer.exe install --mode lite
```

**部署结果**：
- 启动 1 个 Docker 容器（`kx-llm-gateway-go`）
- 使用 SQLite 数据库（嵌入式）
- 无 PostgreSQL / Redis
- 配置文件：`C:\temp\llm-gateway\.env`

**无需蓝绿切换**（首次部署）

---

### 场景 2：生产环境全新安装（Full 模式）

**目标**：在新服务器上首次部署完整系统

**使用工具**：`installer`（Full 模式）

**执行命令**：
```bash
cd deploy
bash scripts/install/install.sh --mode full --skip-prompt

# 或直接使用 installer
./bin/llm-gw-installer.exe install --mode full
```

**部署结果**：
- 启动 3 个 Docker 容器（gateway + citus + redis）
- 数据库初始化（440+ SQL 迁移）
- 配置文件：`/opt/llm-gateway-go/.env`

**无需蓝绿切换**（首次部署）

---

### 场景 3：生产环境升级（245 预发布）

**目标**：零停机升级到新版本，保留回滚能力

**使用工具**：`deploy-seamless`（蓝绿部署）

**执行命令**：
```bash
cd deploy
bash scripts/production/deploy-245.sh --seq 3240

# 或直接使用
bash scripts/deploy-245.sh --seq 3240
```

**部署流程**：
```
1. 编译新版本 → releases/v2.6.20-xxxx/
2. 启动候选实例（端口 8782）
3. 健康检查 + 数据库迁移
4. 原子切换 nginx upstream → 8782
5. 原子切换符号链接 current → releases/v2.6.20-xxxx/
6. 验证新版本正在运行
7. 标记为 verified=true
8. [如失败] 自动回滚到上一个 verified 版本
```

**蓝绿切换**：
- 旧实例：端口 8781
- 新实例：端口 8782
- Nginx 原子切换路由
- 停机窗口：仅 5-8 秒（systemctl restart）

---

### 场景 4：生产环境升级（154 生产）

**目标**：同场景 3，但在生产环境执行

**使用工具**：`deploy-seamless`

**执行命令**：
```bash
bash scripts/production/deploy-154.sh --seq 3241
```

**流程同上，蓝绿切换保证零停机**

---

### 场景 5：紧急回滚

**目标**：回滚到任意历史版本

**使用工具**：`deploy-seamless rollback`

**执行命令**：
```bash
# 回滚到上一个 verified 版本
bash scripts/production/deploy-seamless.sh rollback 245

# 回滚到指定版本
bash scripts/production/deploy-seamless.sh rollback 245 --to v2.6.19-yyyy
```

**回滚流程**：
```
1. 切换 current → releases/v2.6.19-yyyy/
2. systemctl restart llm-gateway-go
3. 验证旧版本正在运行
4. 保留升级页面（防止误导）
```

**回滚窗口**：5-8 秒

---

### 场景 6：卸载（保留数据）

**目标**：停止服务但保留配置和数据

**使用工具**：`installer uninstall`

**执行命令**：
```bash
bash scripts/install/install.sh uninstall

# 或直接使用 installer
./bin/llm-gw-installer.exe uninstall
```

**结果**：
- 停止所有容器
- 保留 `.env` 配置
- 保留 `db/data`、`attachments`、`app/logs`

---

### 场景 7：卸载（彻底清理）

**目标**：删除所有数据（谨慎！）

**使用工具**：`installer uninstall --purge`

**执行命令**：
```bash
bash scripts/install/install.sh uninstall --purge

# 或直接使用 installer
./bin/llm-gw-installer.exe uninstall --purge
```

**结果**：
- 停止并删除所有容器
- 删除 `.env`
- 删除 `db/data`、`redis/data`、`attachments`、`app/logs`

---

## 🧪 测试验证方案

### 测试 1：Lite 模式全新安装

**测试脚本**：`deploy/tests/test-lite-install.ps1`（已创建）

**覆盖场景**：
- 场景 A：Lite 模式全新安装
- 场景 B：更新安装（保留配置）
- 场景 C：卸载（保留数据）
- 场景 D：卸载（彻底清理）

**状态**：✅ 已创建，待执行

---

### 测试 2：蓝绿部署验证

**测试脚本**：`deploy/tests/test-blue-green-deploy.sh`（待创建）

**覆盖场景**：
- 蓝绿切换流程
- 符号链接原子性
- 健康检查门禁
- 自动回滚机制

**测试逻辑**：
```bash
#!/usr/bin/env bash
# 蓝绿部署集成测试

# 1. 模拟部署新版本
deploy_new_version() {
  local seq=$1
  # 创建 releases/v2.6.X-$seq/
  # 启动候选实例
  # 健康检查
  # 切换 current 符号链接
}

# 2. 验证符号链接原子性
verify_symlink_atomicity() {
  # 读取 current 指向
  # 验证指向的 release 存在
  # 验证二进制文件可执行
}

# 3. 验证版本身份
verify_version_identity() {
  # 调用 /api/system/version
  # 对拍 build_seq / git_sha
}

# 4. 模拟回滚
test_rollback() {
  local prev_version=$1
  # 切换 current → releases/$prev_version/
  # 重启服务
  # 验证旧版本正在运行
}
```

---

### 测试 3：回滚验证

**测试脚本**：`deploy/tests/test-rollback.sh`（待创建）

**覆盖场景**：
- 一键回滚到上一版本
- 回滚到指定版本
- 回滚后健康检查
- 回滚窗口测量

---

## 📋 实施路线图

### 阶段 1：目录重组（1 天）

**目标**：建立统一的 `deploy/` 目录结构

**任务**：
- [ ] 创建 `deploy/` 目录及子目录
- [ ] 迁移部署脚本到 `deploy/scripts/`
- [ ] 迁移文档到 `deploy/docs/`
- [ ] 创建 `deploy/README.md`（SSOT）
- [ ] 创建 `deploy/QUICK-START.md`

**产出**：
- 统一的部署入口
- 清晰的文档结构

---

### 阶段 2：P0 修复（2 小时）

**目标**：修复"安装不停旧容器"缺口

**任务**：
- [ ] 应用 `docs/P0-fix-patch-complete.md` 补丁
- [ ] 重新编译 installer
- [ ] 本地测试验证

**产出**：
- 修复后的 installer 二进制
- 安装前自动停止旧容器

---

### 阶段 3：测试脚本补全（1 天）

**目标**：补充蓝绿部署测试

**任务**：
- [ ] 创建 `test-blue-green-deploy.sh`
- [ ] 创建 `test-rollback.sh`
- [ ] 本地/预发布环境测试
- [ ] 文档化测试结果

**产出**：
- 完整的测试套件
- 测试报告

---

### 阶段 4：文档完善（1 天）

**目标**：创建 SSOT 文档

**任务**：
- [ ] 完善 `deploy/README.md`
- [ ] 编写 `deploy/QUICK-START.md`
- [ ] 编写场景对照表
- [ ] 录制演示视频（可选）

**产出**：
- 新手友好的部署指南
- 场景驱动的文档

---

### 阶段 5：生产验证（持续）

**目标**：在生产环境验证改进

**任务**：
- [ ] 在 245 预发布环境测试
- [ ] 在 154 生产环境测试
- [ ] 收集反馈
- [ ] 迭代改进

**产出**：
- 生产验证报告
- 持续改进计划

---

## 🎯 总结

本方案解决了以下问题：

1. **✅ 场景区分清晰**：全新安装（installer）vs 生产升级（deploy-seamless）
2. **✅ 蓝绿切换完整**：符号链接 + 原子操作 + 自动回滚
3. **✅ 版本管理规范**：releases/ 目录 + 保留策略
4. **✅ 目录结构统一**：deploy/ 作为部署根目录
5. **✅ 文档 SSOT**：deploy/README.md 单一真相源
6. **✅ 测试覆盖**：Lite 安装 + 蓝绿部署 + 回滚

**下一步**：按实施路线图执行改进。
