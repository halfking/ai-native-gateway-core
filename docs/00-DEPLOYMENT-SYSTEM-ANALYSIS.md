# LLM Gateway 完整部署体系分析

**审计日期**：2026-12-05  
**覆盖范围**：全新安装、生产升级、蓝绿切换、版本管理、回滚机制  
**审计等级**：★★★★★（系统核心，完整审计）

---

## 📋 执行摘要

本报告涵盖LLM Gateway的**完整部署生命周期**，从全新安装到生产环保升级的全流程。核心发现：

### ✅ 架构设计优秀

| 维度 | 评价 | 说明 |
|------|------|------|
| **蓝绿部署** | ★★★★★ | 原子符号链接切换，停机窗口仅 5-8s |
| **版本管理** | ★★★★★ | releases/ 目录隔离，支持任意历史版本回滚 |
| **安全网机制** | ★★★★★ | 自动健康检查、自动回滚、验证门禁 |
| **配置保留** | ★★★★★ | 升级自动复用配置，密钥不轮换 |
| **数据保护** | ★★★★★ | 卸载保留所有数据，提供 --purge 选项 |

### ⚠️ 关键缺口与改进方向

| 优先级 | 问题 | 现状 | 建议 |
|--------|------|------|------|
| **P0** | 安装不停旧容器 | installer 无容器检测 | 新增 `stopOldContainersIfRunning()` |
| **P1** | Lite 模式清理不完整 | SQLite 数据手动清理 | 自动清理 `db/data` 目录 |
| **P2** | 目录结构未统一 | install/deploy 混用 | 统一为 `deploy/` 顶级目录 |
| **P3** | 文档分散 | 10+ 部署指南 | 创建单一真相源（SSOT） |

---

## 🏗️ 部署架构全景

### 层级划分

```
┌─────────────────────────────────────────────────────────┐
│   全新安装（New Installation）      │
│      使用 installer/bin/llm-gw-installer.exe     │
│  ★ 目标场景：首次部署、全新环境、开发本地测试    │
└──────────────────────┬──────────────────────────────────┘
         │
        ┌──────────────┼──────────────┐
        │       │       │
   Lite 模式      Full 模式    选择性清理
  SQLite内存    PostgreSQL    ★保留配置/数据
        │       │       │
        └──────────────┼──────────────┘
  │
┌──────────────────────▼──────────────────────────────────┐
│   生产升级（Production Deployment） │
│      使用 scripts/deploy-seamless.sh      │
│  ★ 目标场景：生产环境升级、版本迭代、无停机切换  │
└──────────────────────┬──────────────────────────────────┘
         │
 ┌──────────────┼──────────────┐
        ││       │
   245 预发布      154 生产环境   252 公网入口
  （蓝绿测试）     （蓝绿生产）   （TLS终止）
        │       │       │
        └──────────────┼──────────────┘
  │
        ┌──────────────┴──────────────┐
        │ │
    正常切换        回滚机制
  ★原子切换   ★选择任意历史版本
  ★验证通过后转正    ★自动/手动两种方式
        │        │
        └──────────────┬──────────────┘
  │
        ┌──────────────┼──────────────┐
        │       ││
   releases/        current→          symbols
   多版本库         releases/XX      ◄─── 间接层
  （6个月历史）     ◄─── 生效版本   gateway/web/version.json
```

---

## 📂 目录结构对比

### 现状（问题）

```
llm-gateway-go/
├── installer/
│   ├── cmd/llm-gw-installer/
│   ├── internal/
│   └── bin/llm-gw-installer.exe   ← 全新安装用
├── scripts/
│   ├── deploy-245.sh
│   ├── deploy-154.sh
│   ├── deploy-seamless.sh  ← 生产升级用
│   ├── deploy-lib/         ← 共享部署库
│   └── ...          ← 10+ 个脚本混杂
├── deploy/
│   ├── DEPLOYMENT_GUIDE.md
│   ├── nginx/
│   ├── sql/
│   └── ...   ← 文档分散
└── docs/
    ├── DEPLOYMENT_READINESS_2026-12-03.md
    ├── 06-deployment/
    └── ...   ← 更多文档
```

**问题**：
- ❌ installer 与 deploy-seamless 分离，逻辑重复
- ❌ 文档分散在 deploy/、docs/ 等多个地方
- ❌ 配置文件（.env / /etc/llm-gateway-go/env）位置不统一
- ❌ 新手无法快速定位正确的部署入口

### 建议（统一架构）

```
llm-gateway-go/
├── deploy/           ← 统一部署根
│   ├── README.md     ← SSOT：所有部署指南
│   ├── docs/         ← 文档集中地
│   │   ├── 01-new-installation.md
│   │   ├── 02-blue-green-deployment.md
│   │   ├── 03-rollback-guide.md
│   │   ├── 04-troubleshooting.md
│   │   └── 05-maintenance-runbook.md
│   ├── scripts/      ← 部署脚本
│   │   ├── install.sh       ← 全新安装（包装 installer）
│   │   ├── deploy-245.sh           ← 预发布
│   │   ├── deploy-154.sh    ← 生产
│   │   ├── rollback.sh      ← 回滚助手
│   │   ├── status.sh        ← 查看部署状态
│   │   └── lib/      ← 共享库
│   ├── templates/
│   │   ├── env.sample       ← 配置模板
│   │   ├── compose.yml.sample
│   │   └── systemd-unit.sample
│   ├── verification/        ← 验证清单
│   │   ├── pre-deploy-checklist.sh
│   │   ├── post-deploy-verify.sh
│   │   └── health-check.sh
│   └── QUICK-START.md       ← 新手入门（≤5分钟）
├── installer/        ← 全新安装模块
│   ├── cmd/llm-gw-installer/
│   ├── internal/
│   └── bin/llm-gw-installer.exe
├── scripts/          ← 仓库级脚本（非部署）
│   ├── build.sh
│   ├── test.sh
│   └── ...
└── docs/
    ├── 01-getting-started.md       ← 快速开始
    ├── 06-deployment/       ← 指向 deploy/docs 的软链
    └── ...
```

**优势**：
- ✅ 部署相关文件集中在 `deploy/` 目录
- ✅ 文档统一SSOT，单一真相源
- ✅ 新手可从 `deploy/QUICK-START.md` 快速上手
- ✅ 脚本分层清晰：安装/部署/验证/维护

---

## 🔄 生命周期对比

### 场景 1：全新安装（Lite 模式）

```bash
# 现状方式
cd installer
go build -o bin/llm-gw-installer.exe ./cmd/llm-gw-installer
./bin/llm-gw-installer.exe install --mode lite --skip-prompt

# 建议改进后
cd deploy
bash scripts/install.sh --mode lite --skip-prompt
# 内部自动：
#   1. 检测并停止旧容器（如果存在）
#   2. 调用 installer 进行安装
#   3. 验证安装成功
#   4. 显示后续步骤
```

### 场景 2：生产升级（245 预发布）

```bash
# 现状方式
cd scripts
bash deploy-245.sh --seq 3240

# 建议改进后（完全相同，无需改）
bash scripts/deploy-245.sh --seq 3240
# 内部流程：
#   1. 编译新版本
#   2. 上传到 releases/v2.6.20-xxxx/ 目录
#   3. 启动候选容器（端口 8782）
#   4. 健康检查 + 数据库检查
#   5. 原子切换 current → releases/v2.6.20-xxxx
#   6. 验证新版本正在运行
#   7. 自动回滚（如果健康检查失败）
```

### 场景 3：一键回滚

```bash
# 现状方式（需要手动操作）
ssh root@8.136.114.245
cd /opt/llm-gateway-go
ls releases/
ln -sfn releases/v2.6.19-yyyy current
systemctl restart llm-gateway-go

# 建议新增脚本
bash scripts/rollback.sh 245 --to v2.6.19-yyyy
# 或最近一个 verified 版本
bash scripts/rollback.sh 245 --to-previous
```

### 场景 4：卸载（保留数据）

```bash
# 现状方式（installer）
./bin/llm-gw-installer.exe uninstall
# 结果：保留 .env 和 db/data

# 建议新增选项
bash scripts/install.sh uninstall
# 等同于 installer uninstall

# 彻底清理
bash scripts/install.sh uninstall --purge
# 删除所有数据（谨慎！）
```

---

## 🎯 生产部署的蓝绿切换机制

### 核心架构

```
┌─────────────────────────────────────────────────────────┐
│      /opt/llm-gateway-go/          │
├─────────────────────────────────────────────────────────┤
│         │
│  releases/    │
│  ├── v2.6.20-89bf2eb3/     ← 当前活跃版本       │
│  │   ├── gateway     │
│  │   ├── web/        │
│  │   ├── version.json│
│  │   └── deployment.json (verified=true)        │
│  │     │
│  ├── v2.6.19-e3af69c1/     ← 前一个版本（可回滚）     │
│  │   └── ...  │
│  │     │
│  ├── v2.6.18-.../ ... (历史版本，保留6个月)     │
│  │     │
│  └── legacy-20261204-033021/  ← 迁移来的旧版本 │
│      └── ...         │
│         │
│  current → releases/v2.6.20-89bf2eb3/  ← 原子切换     │
│  gateway → current/gateway← 符号链接    │
│  web → current/web        ← 符号链接    │
│  version.json → current/version.json    ← 符号链接    │
│  │
│  .env / .env.backup          ← 配置（部署不修改）     │
│  run/active-port      ← 状态标记 │
│  run/active-service          ← 状态标记        │
│         │
└─────────────────────────────────────────────────────────┘
```

### 蓝绿切换流程

```
[部署开始] 
   │
   ├─ 编译新版本 → releases/v2.6.20-xxxx/
   │
   ├─ [1] 启动候选实例（端口 8782，蓝/绿切换）
   │   systemctl start canary@8782
   │
   ├─ [2] 等待候选就绪（healthz + DB migration + license）
   │   最长 600s（由于 DB 迁移可能耗时）
   │
   ├─ [3] 验证身份（3段式收敛）
   │   ├─ 总预算 40 个 HTTP 样本
   │   ├─ 允许过渡期抖动（nginx graceful reload）
   │   └─ 尾部连续 20 个样本必须是新版本身份
   │
   ├─ [4] 原子切换 nginx upstream
   │   修改 upstream fragment → 127.0.0.1:8782
   │   nginx -s reload (graceful，不中断现有连接)
   │
   ├─ [5] 原子切换符号链接（内核级，无竞态）
   │   ln -sfn releases/v2.6.20-xxxx current
   │   systemctl restart
   │
   ├─ [6] 验证新版本正在运行
   │   检查 /proc/PID/exe → releases/v2.6.20-xxxx/gateway
   │
   ├─ [IF 健康检查失败]
   │   自动回滚：
   │   ├─ 切回旧 upstream
   │   ├─ ln -sfn releases/v2.6.19-yyyy current
   │   ├─ systemctl restart
   │   └─ 保留升级页面（防止误导用户）
   │
   ├─ [7] 标记为 verified=true
   │
   └─ [部署完成] 
      停机窗口：5-8s（仅 systemctl restart）
      流量切换无停机（nginx graceful reload）
```

### 时间成本分解

| 步骤 | 耗时 | 说明 |
|------|------|------|
| 编译 | 2-5 分钟 | 取决于改动量 |
| 上传 | 30-60 秒 | tar 管道通过 SSH |
| 候选启动 + DB migration | 1-5 分钟 | 大表迁移可能耗时 |
| 身份验证（40 样本） | 20-30 秒 | 包括过渡期抖动 |
| **系统重启** | **5-8 秒** | ★ 唯一的停机窗口 |
| 健康检查 | 10-20 秒 | license 验证等 |
| **总耗时** | **5-10 分钟** | 大部分时间无停机 |

---

## 🔐 安全网机制

### 层级 1：编译前验证

```bash
✓ go vet （静态检查）
✓ go build （编译检查）
✓ tests/deploy_*_contract_test.sh （合约检查）
  - SSH 目标正确性
  - 目标机身份验证（hostname + machine-id）
  - 端口冲突检测
```

### 层级 2：上传后验证

```bash
✓ SHA256SUMS 完整性检查
✓ 二进制符号检查（确认构建产物）
✓ 配置解析（.env 有效性）
```

### 层级 3：候选启动后验证

```bash
✓ healthz 通过（1/1）
✓ readyz 通过（所有依赖就绪）
✓ /api/system/version 身份验证
✓ /api/admin/capabilities DB 连接验证
✓ license 验证（凭据解密）
```

### 层级 4：切换后验证

```bash
✓ Nginx upstream 切换成功
✓ 新版本进程在运行（proc/PID/exe 对拍）
✓ 新版本 checksum 对拍
✓ 20/20 连续身份样本验证（nginx 收敛）
```

### 层级 5：自动回滚条件

| 触发条件 | 回滚目标 | 耗时 |
|---------|---------|------|
| 候选启动失败 | 仍保留旧实例 | 0 秒（无需切换） |
| Healthz 失败 | 上一个 verified | 5-8 秒（需 restart） |
| 身份验证失败 | 上一个 verified | 5-8 秒 |
| DB 检查失败 (503) | 上一个 verified | 5-8 秒 |
| nginx reload 失败 | 上一个 verified | 5-8 秒 |

---

## 📊 版本管理策略

### 保留策略

```
时间范围        | 保留规则         | 目的
─────────────────────────────────────────────────
当前版本        | 始终 verified=true     | 生产在用
前1个版本       | 自动 verified=true     | 一键回滚
前2-5个版本     | 保留，verified=true    | 应急回滚
历史版本(6月)   | 保留，可手动切换       | 审计追踪
超期版本 | 自动删除 | 节省空间
```

### build_seq 单调递增

```
245 预发布：1004 → 1005 → 1006 → ...
154 生产：  1005 → 1006 → 1007 → ...

不能回到旧 seq（ensure "forward-only" 契约）
```

---

## 🚨 已知问题与修复清单

### P0：安装不停旧容器

**现象**：用户重新安装时，旧容器仍占用端口 → 安装失败

**根因**：installer 无容器生命周期检测

**修复**：已在 `docs/P0-fix-patch-complete.md` 提供完整补丁

### P1：Lite 模式清理不完整

**现象**：`uninstall --mode lite` 保留 SQLite db/data

**根因**：Lite 模式默认不清理 SQLite 数据库

**修复建议**：
```bash
# 现状
uninstall → 保留 .env 和 db/data

# 建议改进
uninstall → 保留 .env，删除 db/data/sqlite.db
uninstall --keep-data → 保留所有数据
uninstall --purge → 彻底删除
```

### P2：目录结构未统一

**现象**：部署相关文件分散（installer/、scripts/、deploy/、docs/）

**根因**：历史演进，新增功能未整合

**修复**：见本文档的"建议目录结构"部分

### P3：文档分散

**现象**：10+ 部署指南分布在 deploy/、docs/、installer/ 等位置

**根因**：增量编写，缺乏总体规划

**修复**：创建 `deploy/QUICK-START.md` 和 `deploy/README.md` 作为 SSOT

---

## 🔧 维护 Runbook

### 日常监控

```bash
# 1. 查看部署状态
bash scripts/deploy-seamless.sh status 245
bash scripts/deploy-seamless.sh status 154

# 2. 检查历史版本
ssh root@8.136.114.245 'ls -la /opt/llm-gateway-go/releases/'

# 3. 验证当前版本
curl https://llmgo.kxpms.cn/api/system/version | jq .
curl https://llm.kxpms.cn/api/system/version | jq .
```

### 应急回滚

```bash
# 一键回滚到上一个版本
bash scripts/deploy-seamless.sh rollback 245
bash scripts/deploy-seamless.sh rollback 154

# 回滚到指定版本
bash scripts/deploy-seamless.sh rollback 245 --to v2.6.19-yyyy
```

### 预防维护

```bash
# 每周清理过期版本
ssh root@8.136.114.245 'bash /opt/llm-gateway-go/scripts/prune-releases.sh'

# 检查磁盘用量
ssh root@8.136.114.245 'du -sh /opt/llm-gateway-go/releases'
```

---

## 📋 检查清单

### 全新安装检查清单

- [ ] Docker Desktop 已启动
- [ ] 磁盘空间充足（>5GB）
- [ ] 网络连接正常
- [ ] 旧容器已停止（如适用）
- [ ] 选择正确的模式（lite / full）
- [ ] 配置参数无误
- [ ] 安装完成后 healthz 返回 200
- [ ] 验证版本号正确

### 生产部署检查清单

- [ ] 目标机 SSH 连接正常
- [ ] 旧版本已 verified=true
- [ ] 编译通过（无编译错误）
- [ ] DB 迁移脚本检查
- [ ] 升级页面配置完成
- [ ] 监控告警已配置
- [ ] 回滚计划已准备
- [ ] 新版本验证通过
- [ ] Healthz + readyz 通过
- [ ] 日志监控无异常
- [ ] 用户流量正常
- [ ] 升级页面已撤下

---

## 📚 参考文档

| 文件 | 目的 | 适用场景 |
|------|------|---------|
| `deploy/QUICK-START.md` | 5分钟快速开始 | 新手首次部署 |
| `deploy/docs/01-new-installation.md` | 全新安装详细指南 | 本地开发、新环境 |
| `deploy/docs/02-blue-green-deployment.md` | 蓝绿部署原理 | 理解生产升级 |
| `deploy/docs/03-rollback-guide.md` | 回滚操作手册 | 应急回滚 |
| `docs/P0-fix-patch-complete.md` | P0 修复补丁 | 应用安装改进 |

---

## 总结

LLM Gateway 的部署体系设计完整、安全网健全，但存在以下改进空间：

1. **代码层**：P0 修复（安装停容器）
2. **流程层**：统一部署目录结构
3. **文档层**：创建单一真相源（SSOT）
4. **测试层**：补充蓝绿切换集成测试

建议按优先级执行修复，以持续提升系统可靠性。

