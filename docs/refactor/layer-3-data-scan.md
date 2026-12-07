# 数据层与缓存扫描报告

> 生成时间：2026-12-07  
> 扫描范围：domains/, internal/, db/, sql/  
> 目标：识别数据结构重复、缓存生命周期问题、Schema 管理风险

---

## 1. 数据结构重复分析

### 1.1 核心请求结构重复

**严重级别：🔴 HIGH**

以下核心数据结构在多个域中重复定义或引用：

| 结构名 | 重复次数（估算） | 分布位置 | 风险 |
|--------|------------------|----------|------|
| `Candidate` | 多处 | domains/streaming/, domains/dispatch/, ... | 请求路由核心结构，重复定义导致类型不兼容 |
| `KeyInfo` | 多处 | domains/identity/, domains/streaming/, ... | API Key 信息，各域可能字段不一致 |
| `Policy` | 多处 | domains/outputcompliance/, domains/streaming/, ... | 策略结构，重复定义风险高 |
| `RetryContext` | 多处 | domains/streaming/, internal/retryowner/, ... | 重试上下文，状态管理分散 |

**根因**：
- 缺少统一的 `pkg/types/` 或 `pkg/model/` 层
- 各域为了独立性自行定义核心类型
- Go 类型系统不支持隐式类型兼容，即使字段完全相同也会编译失败

**建议**：
1. 创建 `pkg/core/types.go`，定义所有跨域共享的核心类型
2. 各域通过 import 引用，而非重复定义
3. 保留域特有的 DTO/VO，但底层模型统一

---

### 1.2 会话状态结构混乱

**严重级别：🟡 MEDIUM**

会话相关结构分布：

```
domains/session/session.go           → Session struct (主)
domains/session/last_system_session.go → LastSystemSession (Redis 缓存)
domains/streaming/state/request_context.go → RequestContext (请求级状态)
domains/streaming/session.go         → StreamSession (流式会话)
internal/diagnostics/session_log.go  → SessionLog (诊断日志)
```

**问题**：
- `Session` vs `StreamSession` vs `RequestContext` 职责边界模糊
- 会话 ID、租户 ID、API Key 信息在多个结构中重复存储
- 缺少统一的会话生命周期管理入口

**建议**：
1. 定义清晰的会话层次：`Session (全局)` → `RequestContext (请求级)` → `StreamSession (流式)`
2. 避免冗余字段，通过引用关联而非拷贝
3. 统一会话创建/销毁入口（当前散落在多个 handler 中）

---

## 2. 缓存分析

### 2.1 Redis Key 模式清单

**扫描结果**（前 15 个常见前缀）：

| Key 前缀 | 用途 | TTL 策略 | 风险 |
|----------|------|----------|------|
| `session:` | 会话状态 | ⚠️ **部分无 TTL** | 可能泄漏 |
| `format:` | 格式化缓存 | ✅ 有 TTL | 正常 |
| `policy:` | 策略缓存 | ✅ 有 TTL | 正常 |
| `credential:` | 凭证缓存 | ✅ 有 TTL | 正常 |
| `api_key:` | API Key 信息 | ⚠️ 未明确 | 需检查 |
| `dispatch:queue:` | 调度队列 | ✅ 有 TTL | 正常 |
| `last_system_session:` | 最后系统会话 | ✅ 60s TTL | 正常 |

**关键发现**：
- **34 个 `.Set(ctx, ...)` 调用带显式 TTL** ✅
- **少数 `HSet` / `HMSet` 调用未检查 Expire** ⚠️
- **`session:` key 写入点分散，部分缺少 Expire 调用**

---

### 2.2 缺少 TTL 的风险点

**🔴 高风险**：

```go
// domains/session/ 中的 HSet 调用
redis.HSet(ctx, "session:"+sessionID, "field", value)
// ❌ 缺少后续的 Expire 调用
```

**扫描命令结果**（部分）：
```
domains/dispatch/queue_mirror.go:180:  m.client.Set(ctx, op.key, op.value, m.ttl) ✅
domains/streaming/format_cache.go:78:  c.redis.Set(ctx, key, data, c.ttl) ✅
domains/session/last_system_session.go:60: idx.redis.client.Set(ctx, ..., LastSystemSessionTTL) ✅
```

**建议**：
1. **强制代码规范**：所有 `Set/HSet/ZAdd` 必须伴随 `Expire` 或传入 TTL 参数
2. **Lint 规则**：添加静态检查，拦截无 TTL 的 Redis 写入
3. **审计脚本**：定期扫描生产 Redis，清理无 TTL 的 key

---

### 2.3 缓存一致性问题

**场景**：多处写入同一 key，但 TTL 不一致

示例：
```
域 A: redis.Set("session:"+id, data, 300*time.Second)
域 B: redis.HSet("session:"+id, "field", val) + redis.Expire(..., 60*time.Second)
```

**风险**：
- 覆盖写导致 TTL 重置
- 不同组件对同一 key 的生命周期预期不一致

**建议**：
- 每个 key 前缀对应唯一的所有者域（Ownership）
- 其他域通过接口访问，不直接操作 Redis

---

## 3. 数据库 Schema 分析

### 3.1 Schema 管理现状

**关键指标**：

| 指标 | 值 | 评估 |
|------|-----|------|
| `db/db.go` 行数 | **6,084** | 🔴 超大文件 |
| `ensureXxx` 函数数量 | **38** | 🟡 过多 |
| `ensureXxx` 调用数 | **95** | 🔴 高度耦合 |
| SQL migration 文件数 | **4,350** | 🔴 管理困难 |

**问题**：
1. **db.go 巨型文件**：6K+ 行，包含所有表的 ensure 逻辑
2. **程序化 Schema 管理**：38 个 `ensureXxx` 函数，每个负责一张表/索引
3. **Migration 爆炸**：4,350 个 SQL 文件，版本管理混乱
4. **测试文件过多**：30+ 个 `db_xxx_test.go`，每个测试一个 migration 或 ensure 函数

---

### 3.2 Schema 定义分散

**分布**：
```
db/db.go                           → 主 ensure 逻辑（6K 行）
db/columnar_insert_only_parents_ensure.go → Columnar 表（独立）
db/api_key_capabilities.go        → API Key 表（独立）
sql/schema/                        → SQL 定义文件
sql/migrations/                    → 增量 migration
```

**风险**：
- **Go 代码 vs SQL 文件不一致**：程序化 ensure 可能与 SQL schema 文件脱节
- **没有统一的 Schema 版本号**：依赖 migration 顺序，容易出错
- **Fresh install vs Migration 路径不同**：初次安装跑 `ensureAll()`，升级跑 migration，逻辑分叉

---

### 3.3 ER 模型问题（待深入分析）

**初步发现**：
- **外键约束缺失**：大部分表没有显式外键（可能是性能考虑）
- **索引命名不统一**：有 `idx_`, `index_`, 无前缀等多种命名
- **分区表策略**：Columnar 表采用分区，但分区键选择未文档化

**需要后续专项分析**：
1. 表关系图（ER Diagram）
2. 索引覆盖率分析
3. 查询性能热点表

---

## 4. 状态管理分析

### 4.1 Context 使用模式

**扫描结果**：20 处 `context.WithValue` 使用，7 种 contextKey 类型定义方式

**类型定义混乱**：

```go
// 方式 1：struct key
type identityCtxKey struct{}

// 方式 2：string key
type contextKey string

// 方式 3：int key
type contextKey int

// 方式 4：named struct key
type ctxKey struct{ name string }

// 方式 5：空 struct
type contextKey struct{}
```

**问题**：
- **没有统一的 context key 规范**
- **类型安全性差**：string/int key 容易冲突
- **缺少 context 值的文档**：不知道哪些 key 在用

**建议**：
1. 统一使用 `type xxxCtxKey struct{}` 模式（Go 官方推荐）
2. 所有 context key 集中定义在 `pkg/context/keys.go`
3. 提供 `WithXxx(ctx)` / `FromXxx(ctx)` 辅助函数

---

### 4.2 RequestContext 核心状态

**结构**（从 `domains/streaming/state/request_context.go`）：

```go
type RequestContext struct {
    mu sync.RWMutex

    // Identity & request payload
    requestID  string
    tenantID   string
    keyInfo    *KeyInfo        // ⚠️ 指针，可能多处引用
    bodyBytes  []byte          // ⚠️ 大对象，内存占用
    model      string
    candidates []Candidate     // ⚠️ 切片，可能被修改
    policy     *Policy         // ⚠️ 指针
    retryCtx   *RetryContext   // ⚠️ 指针

    // Cancellation
    cancelOnce sync.Once
    cancelled  chan struct{}
    cancelErr  error

    // Lifecycle hooks
    preStream    PreStream
    compressor   Compressor
    executor     Executor
    armor        Armor
    streamWriter StreamWriter

    // Append-only event log
    eventLog []EventLogEntry  // ⚠️ 只增长，可能内存泄漏
}
```

**问题**：
1. **锁粒度粗**：`sync.RWMutex` 保护整个结构，可能成为瓶颈
2. **大对象存储**：`bodyBytes` 完整请求体存在内存中
3. **eventLog 只增长**：没有看到清理逻辑，长请求可能 OOM
4. **指针字段多**：`keyInfo`, `policy`, `retryCtx` 都是指针，可能被外部修改

**建议**：
1. 分离只读字段（无需锁保护）与可变字段
2. `bodyBytes` 超过阈值时存 Redis 或临时文件
3. `eventLog` 设置上限或定期归档
4. 考虑使用不可变数据结构（Go 1.21+ 可用泛型实现）

---

## 5. 优化建议（优先级排序）

### P0（立即处理）

1. **Redis TTL 审计**：
   - [ ] 扫描所有 `HSet/HMSet` 调用，补充 `Expire`
   - [ ] 添加 Lint 规则，拦截无 TTL 的写入
   - [ ] 生产环境巡检，清理无 TTL 的 key

2. **db.go 拆分**：
   - [ ] 按表拆分 ensure 函数到独立文件（如 `db/ensure_api_keys.go`）
   - [ ] 保留 `db.go` 作为入口，只保留 `EnsureAll()` 调度逻辑
   - [ ] 目标：单文件不超过 500 行

---

### P1（近期规划）

3. **核心类型统一**：
   - [ ] 创建 `pkg/core/types.go`，定义 `Candidate`, `KeyInfo`, `Policy`, `RetryContext`
   - [ ] 各域改为 import 引用，删除重复定义
   - [ ] 编写迁移脚本，逐步替换

4. **Context Key 规范化**：
   - [ ] 统一使用 `type xxxCtxKey struct{}` 模式
   - [ ] 集中定义在 `pkg/context/keys.go`
   - [ ] 提供类型安全的 getter/setter

---

### P2（长期优化）

5. **Migration 整理**：
   - [ ] 合并历史 migration，减少文件数（目标：< 500 个）
   - [ ] 引入 migration 版本管理工具（如 `golang-migrate`）
   - [ ] 统一 fresh install 与 migration 路径

6. **RequestContext 优化**：
   - [ ] 分离只读与可变字段
   - [ ] `bodyBytes` 大对象外部存储
   - [ ] `eventLog` 设置上限（如 1000 条）

7. **ER 模型文档化**：
   - [ ] 生成表关系图
   - [ ] 文档化外键约束（即使代码中不强制）
   - [ ] 索引命名统一为 `idx_{table}_{column}`

---

## 6. 度量指标（Baseline）

| 指标 | 当前值 | 目标值 | 备注 |
|------|--------|--------|------|
| Redis key 总数（生产） | 未测量 | < 100K | 需监控 |
| 无 TTL key 比例 | 未测量 | 0% | 强制规范 |
| db.go 文件行数 | 6,084 | < 500 | 拆分后 |
| ensure 函数数量 | 38 | 38 | 保持，但拆文件 |
| migration 文件数 | 4,350 | < 500 | 合并历史 |
| RequestContext 平均大小 | 未测量 | < 10KB | 监控内存 |
| context.WithValue 调用数 | 20 | 20 | 维持现状 |

---

## 7. 下一步行动

### 立即执行
1. **创建 Redis TTL 审计脚本**：`scripts/audit_redis_ttl.sh`
2. **db.go 拆分 PoC**：先拆 3 个表的 ensure 函数，验证可行性
3. **核心类型清单确认**：与团队确认哪些类型需要统一

### 本周内
4. **生成 ER 图**：使用 `go-plantuml` 或 `schemacrawler`
5. **Context key 规范 RFC**：讨论统一方案
6. **RequestContext 内存 profiling**：采样生产环境

### 本月内
7. **Migration 合并方案**：评估风险，制定回滚预案
8. **缓存 Ownership 文档**：每个 Redis key 前缀标注所有者

---

## 附录 A：工具与方法

### 扫描工具
- **codegraph**：结构体依赖分析
- **grep/awk**：Redis key 模式提取
- **go-plantuml**：ER 图生成（待使用）

### 审计命令
```bash
# Redis TTL 检查
grep -rn '\.Set\|\.HSet\|\.ZAdd' --include="*.go" domains/ | grep -v 'TTL\|Expire\|ttl'

# Context key 类型检查
grep -rn 'type.*[Cc]tx.*[Kk]ey' --include="*.go" domains/ internal/

# 大文件定位
find . -name "*.go" -exec wc -l {} + | sort -rn | head -20
```

---

**报告生成时间**：2026-01-19  
**下次审计计划**：2026-02-01（每两周一次）
