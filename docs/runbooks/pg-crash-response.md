# PostgreSQL 崩溃应急响应手册

**版本**: 1.0  
**生成时间**: 2026-12-02  
**维护者**: 网关运维团队

---

## 🚨 问题识别

### 自动检测
采样器 v2（`/tmp/pg-scene-sampler2.sh`）以 30 秒节拍监控 PG 容器，崩溃时自动触发现场夹取脚本 `scripts/monitoring/pg-crash-scene.sh`。

### 手动检查
```bash
# 1. 检查容器状态
docker inspect llm-gateway-pg --format 'RestartCount={{.RestartCount}} Status={{.State.Status}} OOMKilled={{.State.OOMKilled}}'

# 2. 检查 PG 是否接受连接
docker exec llm-gateway-pg pg_isready -U "$POSTGRES_USER"

# 3. 查看最近崩溃记录
docker exec llm-gateway-pg sh -c 'grep -E "exited with exit code|server process.*exited" /var/lib/postgresql/data/log/postgresql-*.log | tail -5'
```

---

## 📸 现场快照位置

**采样日志**: `~/Library/Logs/ilmgw-pg-scene/scene-YYYYMMDD.log`  
**崩溃快照**: 由 `pg-crash-scene.sh` 自动生成，包含：
- PG 日志尾部（最后 200 行）
- 容器资源使用（`docker stats --no-stream`）
- 主机磁盘 I/O（`iostat`）
- 主机内存状态（`vm_stat`）
- 数据目录磁盘用量（`df -h`）

---

## 🔍 根因分析

### 已知根因（2026-12-02 实测）
**症状**: 7 次同形崩溃，exit code 2，间隔 2–20 分钟，redo 仅 0.1–4.5 秒  
**根因**: **virtiofs 写路径慢**（1–1.5 MB/s vs 原生盘 1,048 MB/s）  
**证据**:
- 采样器 `rootfs_wbytes` 累计写字节（单调递增，崩溃时采样值 ≈586 MB）
- PG 日志 "checkpoint starting" 后数秒即崩溃
- 实测写速度：`docker exec llm-gateway-pg sh -c 'dd if=/dev/zero of=/var/lib/postgresql/data/test bs=1M count=100 oflag=direct'` → **1–1.5 MB/s**

**处置建议**: 迁移数据目录到 Docker 命名卷（需 owner 授权）

### 其他可能原因
1. **OOM（内存不足）**: 检查 `OOMKilled=true` 与主机 `vm_stat`
2. **磁盘满**: 检查 `df -h /var/lib/postgresql/data`
3. **配置错误**: 检查 `shared_buffers`、`max_connections`、`work_mem`
4. **数据损坏**: 检查日志里的 "checksum failure" 或 "corrupted page"

---

## 🛠️ 应急操作

### 1. 立即恢复服务（重启容器）
```bash
docker restart llm-gateway-pg
# 等待 PG 启动（通常 5–15 秒）
docker exec llm-gateway-pg pg_isready -U "$POSTGRES_USER"
```

### 2. 保存现场（防止日志轮转覆盖）
```bash
mkdir -p ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)
cp ~/Library/Logs/ilmgw-pg-scene/scene-$(date +%Y%m%d).log ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)/
docker cp llm-gateway-pg:/var/lib/postgresql/data/log/postgresql-$(date +%Y-%m-%d)_000000.log ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)/
```

### 3. 收集系统信息
```bash
# 主机资源
top -l 1 | head -20 > ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)/host-top.txt
vm_stat > ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)/host-vm.txt
df -h > ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)/host-df.txt

# 容器配置
docker inspect llm-gateway-pg > ~/pg-crash-archive/$(date +%Y%m%d-%H%M%S)/container-inspect.json
```

---

## 🔧 长期修复

### 方案 A: 迁移到 Docker 命名卷（推荐）
**优点**: 原生性能（实测 1,048 MB/s）、持久化、备份容易  
**缺点**: 需要停机迁移（约 2–5 分钟）  
**风险**: 迁移失败需回滚，备份必须完整

**步骤**（需 owner 授权）:
```bash
# 1. 备份现有数据
docker exec llm-gateway-pg pg_dumpall -U "$POSTGRES_USER" > /tmp/pg-backup-$(date +%Y%m%d).sql

# 2. 创建命名卷并迁移数据
docker volume create llm-gateway-pg-data
# （详细步骤见 L300 台账块 ⑬§⑧）

# 3. 验证新容器启动
docker exec llm-gateway-pg-new pg_isready

# 4. 切换流量（蓝绿部署）
docker stop llm-gateway-pg
docker rename llm-gateway-pg llm-gateway-pg-old
docker rename llm-gateway-pg-new llm-gateway-pg
```

### 方案 B: 调优 PG 配置
- 降低 `checkpoint_timeout`（减少单次写入量）
- 增大 `checkpoint_completion_target`（延长写入窗口）
- 启用 `synchronous_commit = off`（非金融场景可接受）

**风险**: 仍会受 virtiofs 写速度限制，治标不治本

---

## 📊 监控指标

**关键指标**:
- `RestartCount`: 崩溃次数（每次 +1）
- `rootfs_wbytes`: 累计写字节（单调递增，崩溃前激增）
- `log_bytes`: PG 日志文件大小（增速异常 → checkpoint 频繁）
- `last_log` 时间戳: 最后一条日志时间（长时间不动 → 可能卡住）

**告警阈值**:
- `RestartCount > 0` → P2（已崩溃至少 1 次）
- `RestartCount >= 3` → P1（频繁崩溃）
- `rootfs_wbytes` 增速 > 10 MB/min → P2（写压力大）

---

## 🔗 相关资源

- **台账**: `AGENTS.md` L300 块（第 172 轮「崩溃现场」轮）
- **监控脚本**: `scripts/monitoring/pg-crash-scene.sh`
- **采样器**: `/tmp/pg-scene-sampler2.sh`（6 小时自限）
- **门测**: `scripts/ursmcheck/shell_special_var_gate_test.go`

---

## 📝 变更记录

| 日期 | 版本 | 变更内容 | 作者 |
|------|------|----------|------|
| 2026-12-02 | 1.0 | 初版，基于 7 次崩溃实测根因分析 | 网关运维团队 |
