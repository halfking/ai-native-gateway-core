# LLM Gateway 部署指南

**单一真相源（SSOT）**：本文档是所有部署操作的统一入口

---

## 🚀 快速开始

**新手？** 请先阅读 [QUICK-START.md](QUICK-START.md)（5分钟上手）

**场景选择**：
- 🆕 **首次部署**？→ [全新安装](#全新安装)
- 🔄 **生产升级**？→ [生产部署](#生产部署)
- ⏪ **需要回滚**？→ [回滚操作](#回滚操作)
- 🗑️ **卸载清理**？→ [卸载指南](#卸载指南)

---

## 📋 两种场景对比

### 场景对照表

| 维度 | 全新安装（installer） | 生产升级（deploy-seamless） |
|------|---------------------|---------------------------|
| **目标** | 首次部署、开发测试 | 生产环境无停机升级 |
| **工具** | installer 二进制 | Bash 脚本 |
| **模式** | Lite/Full 可选 | 蓝绿部署 |
| **技术** | Docker Compose | 符号链接 + systemd |
| **目录** | 自定义路径 | /opt/llm-gateway-go/releases/ |
| **停机** | 首次启动 | 仅 5-8 秒 |
| **回滚** | N/A（无旧版本） | 支持任意历史版本 |

---

## 🆕 全新安装

### 场景 1：开发者本地测试（Lite 模式）

**目标**：快速搭建开发环境，SQLite 内存数据库

**前置条件**：
- Windows / Linux / macOS
- Docker Desktop 已安装并运行
- 磁盘空间 >5GB

**执行命令**：
```bash
# 方式 1：使用包装脚本（推荐）
cd deploy
bash scripts/install/install.sh --mode lite --skip-prompt

# 方式 2：直接使用 installer
cd ../installer
go build -o bin/llm-gw-installer.exe ./cmd/llm-gw-installer
./bin/llm-gw-installer.exe install --mode lite
```

**部署结果**：
- 启动 1 个 Docker 容器（`kx-llm-gateway-go`）
- 使用 SQLite 数据库（嵌入式）
- 无 PostgreSQL / Redis
- 访问地址：http://localhost:8781

**验证**：
```bash
docker ps  # 应只看到 1 个容器
curl http://localhost:8781/healthz  # 应返回 200
```

---

### 场景 2：生产环境全新部署（Full 模式）

**目标**：在新服务器上首次部署完整系统

**前置条件**：
- CentOS / Ubuntu / Debian
- Docker 已安装
- PostgreSQL 凭据准备好
- 磁盘空间 >20GB

**执行命令**：
```bash
cd deploy
bash scripts/install/install.sh --mode full --skip-prompt
```

**部署结果**：
- 启动 3 个 Docker 容器（gateway + citus + redis）
- 数据库初始化（440+ SQL 迁移）
- 访问地址：http://localhost:8781

**配置文件位置**：
- 配置：`/opt/llm-gateway-go/.env`
- 数据：`/opt/llm-gateway-go/db/data`

---

## 🔄 生产部署

### 场景 3：245 预发布环境升级

**目标**：零停机升级到新版本，保留回滚能力

**前置条件**：
- SSH 访问 245 服务器（`root@8.136.114.245`）
- 旧版本已 verified=true
- DB 迁移脚本已准备

**执行命令**：
```bash
# 在本地仓库执行
cd deploy
bash scripts/production/deploy-245.sh --seq 3240

# 或使用原路径（兼容）
bash ../scripts/deploy-245.sh --seq 3240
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

**验证**：
```bash
# 查看部署状态
bash scripts/production/deploy-seamless.sh status 245

# 验证版本
curl https://llmgo.kxpms.cn/api/system/version | jq .
```

---

### 场景 4：154 生产环境升级

**目标**：同场景 3，但在生产环境执行

**执行命令**：
```bash
bash scripts/production/deploy-154.sh --seq 3241
```

**流程同上，蓝绿切换保证零停机**

---

## ⏪ 回滚操作

### 场景 5：紧急回滚

**目标**：回滚到任意历史版本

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

## 🗑️ 卸载指南

### 场景 6：卸载（保留数据）

**目标**：停止服务但保留配置和数据

**执行命令**：
```bash
# 使用包装脚本
bash scripts/install/install.sh uninstall

# 或直接使用 installer
cd ../installer
./bin/llm-gw-installer.exe uninstall
```

**结果**：
- 停止所有容器
- 保留 `.env` 配置
- 保留 `db/data`、`attachments`、`app/logs`

---

### 场景 7：卸载（彻底清理）

**目标**：删除所有数据（⚠️ 谨慎！）

**执行命令**：
```bash
bash scripts/install/install.sh uninstall --purge
```

**结果**：
- 停止并删除所有容器
- 删除 `.env`
- 删除 `db/data`、`redis/data`、`attachments`、`app/logs`

---

## 📂 目录结构

```
deploy/
├── README.md                # 本文档（SSOT）
├── QUICK-START.md           # 5分钟快速开始
│
├── docs/                    # 完整部署文档
│   ├── 01-scenarios.md      # 场景对照表
│   ├── 02-new-installation.md        # 全新安装详细指南
│   ├── 03-blue-green-deployment.md   # 蓝绿部署原理
│   ├── 04-rollback.md       # 回滚操作手册
│   ├── 05-troubleshooting.md         # 故障排查
│   └── 06-maintenance.md    # 日常维护
│
├── scripts/                 # 部署脚本集中
│   ├── install/             # 全新安装脚本
│   │   ├── install.sh       # Linux/macOS 包装器
│   │   ├── install.ps1      # Windows 包装器
│   │   └── install.bat      # Windows 兼容
│   │
│   ├── production/          # 生产部署脚本
│   │   ├── deploy-245.sh    # 预发布（符号链接到 ../../scripts/deploy-245.sh）
│   │   ├── deploy-154.sh    # 生产（符号链接）
│   │   ├── deploy-seamless.sh        # 核心引擎（符号链接）
│   │   └── rollback.sh      # 回滚助手（待创建）
│   │
│   ├── verification/        # 验证脚本
│   │   ├── pre-deploy-check.sh
│   │   ├── post-deploy-verify.sh
│   │   └── health-check.sh
│   │
│   └── lib/ → ../../scripts/deploy-lib  # 共享库（符号链接）
│
├── templates/               # 配置模板
│   ├── env/
│   │   ├── lite.env.sample
│   │   ├── full.env.sample
│   │   └── production.env.sample
│   ├── compose/
│   │   ├── lite.yml
│   │   └── full.yml
│   └── systemd/
│       ├── llm-gateway-go.service
│       └── canary@.service
│
├── tests/                   # 部署测试
│   ├── test-lite-install.ps1         # Lite 模式测试
│   ├── test-blue-green-deploy.sh     # 蓝绿部署测试
│   └── test-rollback.sh     # 回滚测试
│
└── migrations/              # 数据库迁移（如需）
```

---

## 🔧 维护 Runbook

### 日常监控

```bash
# 1. 查看部署状态
bash scripts/production/deploy-seamless.sh status 245
bash scripts/production/deploy-seamless.sh status 154

# 2. 检查历史版本
ssh root@8.136.114.245 'ls -la /opt/llm-gateway-go/releases/'

# 3. 验证当前版本
curl https://llmgo.kxpms.cn/api/system/version | jq .
curl https://llm.kxpms.cn/api/system/version | jq .
```

### 应急操作

```bash
# 一键回滚
bash scripts/production/deploy-seamless.sh rollback 245

# 查看日志
ssh root@8.136.114.245 'journalctl -u llm-gateway-go -f'

# 重启服务
ssh root@8.136.114.245 'systemctl restart llm-gateway-go'
```

---

## 📚 相关文档

| 文件 | 目的 |
|------|------|
| [QUICK-START.md](QUICK-START.md) | 5分钟快速开始 |
| [docs/00-DEPLOYMENT-SYSTEM-ANALYSIS.md](../docs/00-DEPLOYMENT-SYSTEM-ANALYSIS.md) | 完整系统分析 |
| [docs/01-DEPLOYMENT-REORGANIZATION-PLAN.md](../docs/01-DEPLOYMENT-REORGANIZATION-PLAN.md) | 目录重组方案 |
| [docs/02-FINAL-DEPLOYMENT-AUDIT-REPORT.md](../docs/02-FINAL-DEPLOYMENT-AUDIT-REPORT.md) | 完整审计报告 |

---

## 🆘 故障排查

### 常见问题

**Q: Docker 未运行**
```bash
# Windows
# 启动 Docker Desktop

# Linux
sudo systemctl start docker
```

**Q: 端口被占用（8781）**
```bash
# 查看占用端口的进程
netstat -tulnp | grep 8781

# 停止旧容器
docker ps | grep llm-gateway
docker stop <container-id>
```

**Q: 安装失败**
```bash
# 查看详细日志
bash scripts/install/install.sh --verbose

# 清理后重试
bash scripts/install/install.sh uninstall --purge
bash scripts/install/install.sh --mode lite
```

**Q: 生产部署失败**
```bash
# 查看部署日志
bash scripts/production/deploy-seamless.sh status 245

# 手动回滚
bash scripts/production/deploy-seamless.sh rollback 245
```

---

## ⚠️ 注意事项

1. **全新安装 vs 生产升级**：两者使用不同的工具和流程
2. **配置保留**：升级不会重新生成加密密钥，保护既有凭据
3. **数据保护**：卸载默认保留数据，使用 `--purge` 需谨慎
4. **蓝绿切换**：生产升级的停机窗口仅 5-8 秒
5. **回滚能力**：保留 6 个月历史版本，支持任意版本回滚

---

## 📞 技术支持

- 完整文档：[docs/](docs/)
- 问题追踪：GitHub Issues
- 应急联系：见内部 Runbook

---

**最后更新**：2026-12-05  
**维护者**：LLM Gateway Team
