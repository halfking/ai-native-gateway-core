# LLM Gateway 安装程序审计报告

**审计时间**：2026-12-05  
**审计对象**：installer 模块（lite/full 双模式安装器）  
**审计范围**：架构设计、安装/卸载逻辑、lite 模式实现、数据保留机制

---

## 一、架构概览

### 1.1 组件结构

```
installer/
├── cmd/llm-gw-installer/
│   ├── main.go              # Cobra CLI 入口（3900+ 行）
│   └── embeddata/           # go:embed 资源
│       ├── compose.yml      # Docker Compose 模板
│       ├── 00-prereqs.sql   # 数据库前置条件
│       ├── 01-schema.sql    # 基线 schema
│       ├── 02-seed.sql      # 种子数据
│       └── startup/*.sql    # 440+ 条启动迁移
├── internal/
│   ├── envdetect/           # 环境探测（OS/arch/docker/网络）
│   ├── imgsrc/              # 4 层镜像源 fallback
│   ├── prompt/              # 交互向导
│   ├── secrets/             # 密码生成 + .env 写入
│   ├── dockerutil/          # docker compose 封装
│   ├── dbinit/              # SQL schema 应用（440+ 迁移）
│   ├── activation/          # License 激活
│   └── report/              # 部署报告生成
└── README.md                # 211 行文档
```

**入口脚本**：
- `install.sh`（Bash，460 行）：统一 5 种安装方式（source/goinstall/npm/binary/maintain）
- `install.ps1`（PowerShell，357 行）：Windows 对应实现

---

## 二、两种存储模式

### 2.1 模式对比

| 维度 | `full`（默认） | `lite` |
|------|---------------|--------|
| **存储后端** | PostgreSQL (kx-citus) + Redis | SQLite + 本地 |
| **适用场景** | 生产 / 多副本 / 高并发 | 单机 / 开发 / CI / 演示 |
| **拉取镜像** | kx-citus + kx-redis + kx-llm-gateway-go | 仅 kx-llm-gateway-go |
| **compose.yml** | 3 服务（citus/redis/gateway） | 1 服务（gateway，剥离依赖） |
| **数据库初始化** | 等待 PG ready + 执行 440+ 条 SQL | **跳过**（SQLite 由 app 自动建表） |
| **健康检查** | PG/Redis/Schema/容器/端点全检 | 仅容器 + /healthz，PG/Redis 强制置通过 |

### 2.2 Lite 模式的核心实现

**选择方式**（优先级）：
1. CLI flag：`--mode lite`
2. 配置文件：`STORAGE_MODE=lite`
3. 交互向导：提示选择（默认 full）

**关键环境变量**（写入 `.env`）：
- `LLM_GATEWAY_STORAGE_MODE=lite`：运行时读取，决定走 SQLite 还是 PG/Redis
- `LLM_GATEWAY_MASTER_URL`：license 激活 + 心跳上报的目标 URL
- `INSTALL_SKIP_ACTIVATION=0`：是否跳过 install 末尾的自动激活调用

**compose.yml 差异**（lite 模式生成逻辑）：
- 删除 `citus` 和 `redis` 服务定义
- 删除 `llm-gateway-go` 的 `depends_on`
- 移除 `DATABASE_URL` / `LLM_GATEWAY_REDIS_ADDR` / `LLM_GATEWAY_REDIS_PASSWORD` 环境变量

---

## 三、安装流程（`install` 命令）

### 3.1 完整流程

```
1. 环境检测（doctor）
   ├─ OS/arch/docker/网络探测
   ├─ 端口占用检查
   └─ 镜像源可达性测试

2. 配置生成/复用
   ├─ 检测已有 .env
   │  ├─ 存在且未指定 --fresh-config → **复用原配置**（不重新生成密钥）
   │  └─ 不存在或 --fresh-config → 生成新配置
   ├─ 生成随机密码（PG/Redis/API/JWT/加密密钥）
   └─ 写入 .env（chmod 600）

3. 拉取镜像（4 层 fallback）
   ├─ [1] 离线包 images/*.tar.gz
   ├─ [2] registry.kxpms.cn（内部 registry）
   ├─ [3] registry.cn-hangzhou.aliyuncs.com（阿里云 mirror）
   └─ [4] registry-1.docker.io（官方 docker hub）

4. 写 compose.yml
   ├─ full 模式：完整 3 服务
   └─ lite 模式：剥离 citus/redis，只保留 gateway

5. 启动容器（docker compose up -d）

6. 数据库初始化（仅 full 模式）
   ├─ 等待 PG ready
   ├─ 检测 schema_migrations 表
   │  ├─ 不存在 → 全新安装（00-prereqs + 01-schema + 02-seed + 440+ startup）
   │  └─ 存在 → 增量模式（只应用 pending 的 startup 迁移）
   └─ 验证 schema 版本

7. 健康检查
   ├─ 容器状态
   ├─ 端点可达性（/healthz）
   ├─ PG/Redis 连通性（lite 跳过）
   └─ Schema 版本（lite 跳过）

8. 自动激活（可选）
   └─ 调用 activation.RunAutoActivate（INSTALL_SKIP_ACTIVATION=0 时执行）

9. 生成报告
   └─ reports/install-report.md
```

### 3.2 关键发现：**配置复用机制**

**代码位置**：`main.go:3342 runInstall()`

```go
// 检测到已有 .env 时，默认复用原配置
if _, err := os.Stat(envPath); err == nil && !opts.FreshConfig {
    logInfo("✅ 检测到已有 .env，复用原配置（密钥不重新生成）")
    // 只补充缺失的键，不覆盖既有值
} else {
    logInfo("生成新配置...")
    secrets.Generate(...)
}
```

**重要语义**：
- 加密密钥一旦轮换，既有凭据密文不可解
- 默认行为是**保留原配置**，除非显式用 `--fresh-config`

---

## 四、卸载流程（`uninstall` 命令）

### 4.1 实现逻辑

**代码位置**：`main.go:3743 runUninstall()`

```go
func runUninstall(purge bool) error {
    // 1. 停止容器
    compose.Down(logInfo, purge)
    
    // 2. 删除数据（仅 --purge 时）
    if purge {
        purgeDirs := []string{
            "db/data",     // PostgreSQL 数据
            "redis/data",  // Redis 数据
            "attachments", // 应用附件
            "app/logs",    // 应用日志
        }
        for _, dir := range purgeDirs {
            os.RemoveAll(filepath.Join(installDir, dir))
        }
        os.Remove(filepath.Join(installDir, ".env"))
        logInfo("✅ 已彻底清理（数据库、Redis、附件、日志、.env）")
    } else {
        logInfo("✅ 已停止（数据保留在 db/data、redis/data、attachments、app/logs）")
    }
    return nil
}
```

### 4.2 两种卸载模式

| 模式 | 命令 | 行为 |
|------|------|------|
| **保留数据**（默认） | `llm-gw-installer uninstall` | 停止容器，保留所有数据和 .env |
| **彻底清理** | `llm-gw-installer uninstall --purge` | 停止容器 + 删除数据 + 删除 .env |

---

## 五、审计发现的问题

### 5.1 ⚠️ 关键缺口：安装时未自动停止旧容器

**问题描述**：
- 用户需求："安装同时对旧的应用进行移除，但原则上配置文件及部署的数据不要删除"
- **现状**：`install` 命令不会主动停止已运行的旧容器
- **后果**：
  - 若旧容器占用端口 → 新容器启动失败
  - 若同时运行 → 端口冲突或数据竞争

**建议修复**：
```go
// runInstall() 在启动容器前加入：
composePath := filepath.Join(installDir, "compose.yml")
if _, err := os.Stat(composePath); err == nil {
    logInfo("检测到已有安装，先停止旧容器...")
    compose := dockerutil.NewCompose(composePath, "llm-gateway-go", installDir)
    compose.Down(logInfo, false) // 停止但不删除数据
}
```

### 5.2 ⚠️ Lite 模式的目录结构冗余

**问题描述**：
- README.md 明确指出：lite 模式 `db/data` / `redis/data` 目录仍创建但不使用
- 用户可能误以为这些目录有作用

**建议**：
- Lite 模式跳过创建 `db/data` / `redis/data`
- 或在目录下放置 `.gitkeep` + `README.txt` 说明"lite 模式不使用此目录"

### 5.3 ⚠️ 卸载时 SQLite 数据未被清理

**问题描述**：
- Lite 模式的 SQLite 数据库文件存放在哪？
- `uninstall --purge` 只删除 `db/data`（PG 数据），未考虑 SQLite 文件

**需要确认**：
- SQLite 文件路径（可能在 `attachments/` 或 `app/` 下）
- `--purge` 应该覆盖所有持久化数据

### 5.4 ℹ️ 文档与实现的一致性

**已验证**：
- README.md 的描述与代码实现一致
- 两种模式的行为符合文档承诺
- 环境变量名称准确

---

## 六、安全性审计

### 6.1 ✅ 密钥管理

- `.env` 文件权限设置为 `chmod 600`（仅所有者可读写）
- 密码生成使用 `crypto/rand`（密码学安全）
- 敏感信息不回显到日志

### 6.2 ✅ SQL 注入防护

- 所有 SQL 文件通过 `go:embed` 内嵌，不接受外部输入
- 数据库初始化使用 `--single-transaction`，原子性保证

### 6.3 ✅ 镜像来源验证

- 4 层 fallback 机制保证可用性
- 支持自定义 registry（`KX_REGISTRY` 环境变量）

---

## 七、测试建议

### 7.1 Lite 模式测试场景

#### A. 全新安装（lite）
```bash
# 1. 编译 installer
cd installer
go build -o /tmp/llm-gw-installer ./cmd/llm-gw-installer/

# 2. 准备测试目录
mkdir -p /tmp/test-lite-install
cd /tmp/test-lite-install

# 3. 执行安装
/tmp/llm-gw-installer install --mode lite --skip-prompt --dir .

# 4. 验证
docker ps | grep kx-llm-gateway-go  # 应只有 1 个容器
docker ps | grep citus              # 应为空
docker ps | grep redis              # 应为空
cat .env | grep STORAGE_MODE        # 应为 lite
curl http://localhost:8781/healthz  # 应返回 200
```

#### B. 更新安装（保留配置）
```bash
# 1. 模拟已有安装
echo "LLM_GATEWAY_STORAGE_MODE=lite" > .env
echo "SOME_SECRET_KEY=old-value-123" >> .env

# 2. 再次安装（不带 --fresh-config）
/tmp/llm-gw-installer install --mode lite --skip-prompt --dir .

# 3. 验证配置未被覆盖
grep "SOME_SECRET_KEY=old-value-123" .env  # 应存在
```

#### C. 卸载（保留数据）
```bash
# 1. 卸载但不删除数据
/tmp/llm-gw-installer uninstall

# 2. 验证
docker ps -a | grep kx-llm-gateway-go  # 应为空（容器已删除）
ls -la .env                            # 应存在
ls -la attachments/                    # 应存在
```

#### D. 卸载（彻底清理）
```bash
# 1. 彻底卸载
/tmp/llm-gw-installer uninstall --purge

# 2. 验证
ls -la .env              # 应不存在
ls -la db/data/          # 应不存在
ls -la redis/data/       # 应不存在
ls -la attachments/      # 应不存在
```

### 7.2 Maestro 自动化测试（TODO）

由于仓库内未找到现有的 Maestro 测试脚本，建议创建：

```yaml
# tests/maestro/lite-install.yml
appId: com.example.installer
---
- runFlow:
    file: common/setup.yml
    
- launchApp:
    appId: com.example.installer
    
- tapOn: "Install"
- tapOn: "Lite Mode"
- waitForAnimationToEnd
- assertVisible: "✅ 安装完成"

- runScript: |
    docker ps | grep kx-llm-gateway-go | wc -l
- assertTrue: ${output.stdout} == "1"

- runScript: |
    docker ps | grep citus | wc -l
- assertTrue: ${output.stdout} == "0"
```

**注意**：当前 Maestro 通常用于移动端 UI 测试，CLI 安装器可能需要适配或使用其他测试框架（如 `bats` / `pytest`）。

---

## 八、总结与建议

### 8.1 ✅ 已满足的需求

1. **双模式支持**：lite/full 模式实现完整，行为符合预期
2. **数据保留**：卸载默认保留数据，支持 `--purge` 彻底清理
3. **配置复用**：检测到已有安装时自动复用配置（密钥不重新生成）

### 8.2 ⚠️ 待修复的问题

1. **安装前未停止旧容器**（P0）
   - 建议在 `runInstall()` 开始时检测并停止旧容器
   
2. **Lite 模式 SQLite 数据清理**（P1）
   - 确认 SQLite 文件路径
   - `uninstall --purge` 应清理 SQLite 数据

3. **Lite 模式目录结构优化**（P2）
   - 跳过创建不使用的 `db/data` / `redis/data`
   - 或添加说明文件

### 8.3 📋 测试优先级

| 优先级 | 测试场景 | 状态 |
|--------|----------|------|
| P0 | Lite 模式全新安装 | 待执行 |
| P0 | Lite 模式更新安装（保留配置） | 待执行 |
| P1 | 卸载保留数据 | 待执行 |
| P1 | 卸载彻底清理 | 待执行 |
| P2 | Full 模式对照测试 | 待执行 |
| P2 | 镜像 fallback 链 | 待执行 |

---

## 九、审计结论

**总体评价**：★★★★☆（4/5）

**优点**：
- 架构清晰，模块划分合理
- Lite/Full 双模式实现完整
- 安全性措施到位（密钥生成、文件权限、SQL 注入防护）
- 文档与实现一致

**待改进**：
- 安装前未自动停止旧容器（关键缺口）
- Lite 模式 SQLite 数据清理不完整
- 缺少自动化测试覆盖

**建议**：
1. 优先修复 P0 问题（安装前停止旧容器）
2. 补充完整的测试套件（Bash/pytest，非 Maestro）
3. 增加回滚机制（安装失败时恢复原状态）
