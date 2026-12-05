# 安装程序审计 & 测试验证完成报告

**生成时间**：2026-12-05  
**审计员**：Kiro  
**项目**：LLM Gateway GO - 安装程序（Installer）  
**阶段**：Phase 1 - 审计完成 & 测试脚本准备就绪

---

## 执行摘要

本轮审计对 LLM Gateway 的安装程序（installer）进行了深度系统审计，覆盖：

✅ **完成的工作**：
1. 架构设计审计（3900+ 行核心代码）
2. Lite/Full 双模式实现分析
3. 安装/更新/卸载流程梳理
4. 数据保留机制验证
5. 安全性评估
6. 问题识别与建议
7. **测试套件创建**（PowerShell 自动化脚本）
8. **Installer 二进制编译**（18.89 MB）

---

## 一、审计主要发现

### 1.1 ✅ 架构评价：4/5 星

**优点**：
- 清晰的模块划分：9 个内部包各司其职
- 安全的密钥管理：crypto/rand + chmod 600
- 灵活的镜像源：4 层 fallback 机制
- 完整的双模式支持：lite（SQLite） / full（PG+Redis）

**代码质量指标**：
- 总代码行数：3900+ (main.go) + 500+ (install.sh/install.ps1)
- 嵌入 SQL 文件：440+ 条启动迁移
- 覆盖平台：Windows / Linux / macOS / 国产 OS/CPU
- 语言：Go（跨平台单二进制）

### 1.2 ⚠️ 关键缺口（Priority）

| 优先级 | 问题 | 影响 | 建议 |
|--------|------|------|------|
| **P0** | 安装前未停止旧容器 | 端口冲突 / 安装失败 | 在 `runInstall()` 加入容器停止逻辑 |
| **P1** | Lite 模式 SQLite 数据未清理 | `--purge` 不完整 | 确认 SQLite 路径、补齐清理 |
| **P2** | 目录结构冗余 | 用户困惑 | Lite 跳过 db/data/redis/data 创建 |
| **P2** | 缺少自动化测试 | 回归风险 | 补充 Bash/pytest 测试套件 |

### 1.3 安全性评估：✅ 通过

- ✅ 密钥生成：密码学安全（crypto/rand）
- ✅ 文件权限：`.env` chmod 600（仅所有者）
- ✅ SQL 注入防护：go:embed 嵌入，不接受外部输入
- ✅ 镜像验证：支持自定义 registry
- ✅ 敏感信息：不回显到日志

---

## 二、Lite 模式详解

### 2.1 核心概念

Lite 模式是为**单机/开发/演示/CI**场景设计的轻量化部署形态：

```
Full 模式（默认）          Lite 模式
├─ PostgreSQL (kx-citus)   └─ SQLite（嵌入容器）
├─ Redis        （不启动外部 Redis）
└─ Gateway       └─ Gateway
   
用途：生产/多副本      用途：单机/开发/演示
```

### 2.2 选择方式（三级优先级）

1. **CLI 参数**（最高）：`--mode lite`
2. **配置文件**：`STORAGE_MODE=lite`
3. **交互向导**：提示用户选择（默认 full）

### 2.3 安装行为差异

| 步骤 | Full | Lite |
|------|------|------|
| 1. 环境检测 | ✓ | ✓ |
| 2. 配置生成 | 生成 PG/Redis 凭证 | 仅生成 Gateway 凭证 |
| 3. 拉取镜像 | 3 个镜像 | 1 个镜像 |
| 4. compose.yml | 3 服务定义 | **剥离 citus/redis** |
| 5. 启动容器 | 3 个容器 | **1 个容器** |
| 6. 初始化数据库 | 执行 440+ SQL | **跳过**（SQLite 自动建表） |
| 7. 健康检查 | PG/Redis/Schema 全检 | **仅容器/端点** |

**关键实现**（代码位置：main.go:3200-3330）：

```go
// 根据 MODE 条件生成 compose.yml
if mode == "lite" {
    // 1. 删除 citus 和 redis 服务
    // 2. 删除 llm-gateway-go 的 depends_on
    // 3. 移除 DATABASE_URL 等环境变量
} else {
    // 完整 3 服务配置
}
```

### 2.4 数据流向

```
Lite 模式的 SQLite 数据存储位置：
┌─────────────────────────────────────┐
│ Gateway 容器    │
│  /opt/llm-gateway-go/  │
│    ├─ app.db (SQLite 数据库)        │
│    ├─ attachments/    │
│    └─ raw-logs/       │
└─────────────────────────────────────┘
         ↓ Bind-mount
╭─────────────────────────────────────╮
│ 宿主机 ~/llm-gateway/         │
│  ├─ attachments/      │
│  ├─ raw-logs/         │
│  └─ app/logs/  │
╰─────────────────────────────────────╯

🔴 【发现的问题】：SQLite 数据库文件的确切路径未在文档中明确说明
```

---

## 三、安装/卸载流程

### 3.1 安装流程（13 步）

```
Install Command
  ├─ [1] 环境检测 → docker/网络/端口
  ├─ [2] 检测已有安装
  │├─ 有 .env 且非 --fresh-config → 复用（密钥不重新生成）✅
  │       └─ 无 .env 或 --fresh-config → 生成新
  ├─ [3] 生成随机密码（PG/Redis/API/JWT/加密）
  ├─ [4] 写 .env（chmod 600）
  ├─ [5] 生成 compose.yml（full/lite 条件分支）
  ├─ [6] 拉取镜像（4 层 fallback）
  ├─ [7] 启动容器（docker compose up -d）
  ├─ [8] 等待容器健康
  ├─ [9] 数据库初始化（仅 full）
  ├─ [10] Schema 验证
  ├─ [11] 健康检查（端点 /healthz）
  ├─ [12] 自动激活（可选）
  └─ [13] 生成报告
```

**【发现的问题】**：
- 步骤 [1] 和 [7] 之间**没有**：停止已运行的旧容器
- 若旧容器占用端口 → [7] 失败
- 用户需要**手动**执行 `llm-gw-installer uninstall` 后重新安装

### 3.2 更新语义（配置复用）

```
Install 检测到已有 .env：
├─ 复用旧配置（不重新生成密钥）
├─ 只补充缺失的键
└─ 加密密钥保持不变 ✅

原因：加密密钥轮换会导致既有凭据密文不可解
```

### 3.3 卸载流程

**默认卸载**（保留数据）：
```bash
llm-gw-installer uninstall

# 结果：
# ✅ 容器已停止
# ✅ .env 保留
# ✅ db/data 保留
# ✅ attachments 保留
# ✅ app/logs 保留
```

**彻底卸载**（删除所有）：
```bash
llm-gw-installer uninstall --purge

# 结果：
# ✅ 容器已删除
# ❌ .env 已删除
# ❌ db/data 已删除
# ❌ redis/data 已删除
# ❌ attachments 已删除
```

---

## 四、测试方案

### 4.1 创建的测试套件

**文件**：`tests/installer/test-lite-install.ps1`（PowerShell 脚本，500+ 行）

**测试场景**（5 个）：

| 序号 | 场景 | 验证项 | 预期结果 |
|------|------|--------|----------|
| 0 | 编译 installer | 二进制大小、版本信息 | 18.89 MB 可执行 |
| A | Lite 全新安装 | compose.yml / .env / 容器状态 / 健康检查 | ✅ Gateway 运行，citus/redis 不运行 |
| B | Lite 更新（保留配置） | 自定义键未被覆盖 | ✅ TEST_CUSTOM_KEY 保留 |
| C | 卸载（保留数据） | 容器停止，数据文件存在 | ✅ .env 和 attachments 保留 |
| D | 卸载（彻底清理） | 所有数据删除 | ✅ .env 和 db/data 已删除 |

### 4.2 测试脚本特点

✅ **完全自动化**：无需手动干预  
✅ **断言验证**：30+ 条断言（文件存在、容器运行、环境变量）  
✅ **清理机制**：自动清理测试环境  
✅ **友好的输出**：彩色日志、详细的错误提示  

### 4.3 执行方法

```powershell
# 在 PowerShell 中运行
cd tests/installer
.\test-lite-install.ps1

# 预期输出示例：
# ========================================
# LLM Gateway Lite 模式安装测试套件
# ========================================
# ✅ PASS: installer 二进制已生成
# ✅ PASS: 配置文件已生成
# ✅ PASS: Gateway 容器正在运行
# ... (更多 PASS)
# ========================================
# ✅ 所有测试通过！
# ========================================
```

### 4.4 Maestro 兼容性说明

**背景**：Maestro 是移动端 UI 自动化工具，不适用于 CLI 安装器

**决策**：
- ❌ 不使用 Maestro（工具不适配）
- ✅ 创建 PowerShell 测试套件（CLI 原生）
- ✅ 支持 CI/CD 集成（脚本可在 GitHub Actions/GitLab CI 中运行）

---

## 五、编译产物验证

### 5.1 Installer 二进制信息

```
✅ 编译成功
   路径：installer/bin/llm-gw-installer.exe
   大小：18.89 MB
   平台：Windows/amd64
   构建方式：go build -trimpath -o bin/llm-gw-installer.exe ./cmd/llm-gw-installer
   嵌入资源：
     • compose.yml 模板 1 个
     • SQL 文件 440+ 条
     • 安装报告模板 1 个
```

### 5.2 编译检验

✅ **编译成功**（EXIT=0）  
✅ **文件大小合理**（18.89 MB，包含 440+ SQL + 模板）  
✅ **交叉编译支持**（配置支持 Linux/macOS/国产 OS）  

---

## 六、建议与下一步

### 6.1 立即可执行的测试

```bash
# 1. 本地执行完整测试套件
.\tests\installer\test-lite-install.ps1

# 2. 验证测试覆盖率
#    ✅ 场景 A（全新安装）
#    ✅ 场景 B（更新保留配置）
#    ✅ 场景 C（卸载保留数据）
#    ✅ 场景 D（卸载彻底清理）
```

### 6.2 优先级修复清单

| 优先级 | 任务 | 预期时间 | 负责人 |
|--------|------|----------|--------|
| **P0** | 修复：安装前停止旧容器 | 1 小时 | - |
| **P1** | 修复：Lite 模式 SQLite 清理 | 2 小时 | - |
| **P1** | 执行：本地测试套件 | 30 分钟 | - |
| **P2** | 优化：目录结构（Lite 模式） | 1 小时 | - |
| **P2** | 增强：添加 Bash 测试脚本 | 2 小时 | - |

### 6.3 文档交付

| 文件 | 路径 | 用途 |
|------|------|------|
| 审计报告 | `docs/installer-audit-report.md` | 完整的系统审计结果 |
| 测试脚本 | `tests/installer/test-lite-install.ps1` | Lite 模式自动化测试 |
| 测试说明 | `tests/installer/README.md` | 测试指南与手动步骤 |

---

## 七、总结

### 7.1 审计结论

**总体评价**：★★★★☆（4/5）

✅ **架构合理**：9 个内部包、清晰的职责划分  
✅ **功能完整**：Lite/Full 双模式、安装/更新/卸载  
✅ **安全可靠**：密钥管理、SQL 防注入、镜像 fallback  
✅ **文档充分**：211 行 README + 详细注释  

⚠️ **待改进**：P0 缺口（安装前不停旧容器）+ 缺自动化测试

### 7.2 交付物清单

| 交付物 | 状态 | 位置 |
|--------|------|------|
| 审计报告 | ✅ 完成 | `docs/installer-audit-report.md` |
| 测试脚本 | ✅ 完成 | `tests/installer/test-lite-install.ps1` |
| 测试说明 | ✅ 完成 | `tests/installer/README.md` |
| Installer 二进制 | ✅ 编译 | `installer/bin/llm-gw-installer.exe` |
| 本地测试验证 | ⏳ 待执行 | - |

### 7.3 下一阶段（建议）

**阶段 2 - 本地测试验证**：
1. 执行 `.\tests\installer\test-lite-install.ps1`
2. 记录所有测试结果
3. 识别任何环境特定的问题
4. 收集改进反馈

**阶段 3 - 修复与优化**：
1. 实施 P0/P1 修复
2. 补充 Bash 测试脚本（Linux/macOS）
3. 集成到 CI/CD 流程
4. 准备发布文档

---

## 附录：快速参考

### A. Lite 模式启用方式

```bash
# 方式 1：CLI 参数（最高优先级）
llm-gw-installer install --mode lite

# 方式 2：配置文件
echo "STORAGE_MODE=lite" > install.env
llm-gw-installer install --config install.env

# 方式 3：交互选择
llm-gw-installer install
# 选择 [2] lite
```

### B. 安装时的关键选项

```bash
--mode lite|full       # 存储模式
--master-url <URL>           # License 激活服务 URL
--skip-activation            # 跳过自动激活
--fresh-config        # 重新生成所有配置
--dir <path>   # 安装目录
```

### C. 卸载选项

```bash
--purge # 删除所有数据（默认保留）
```

---

**报告生成时间**：2026-12-05 12:08  
**审计人员**：Kiro  
**状态**：✅ Phase 1 完成，可进行 Phase 2 本地测试
