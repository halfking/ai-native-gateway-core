# 架构降熵进度报告

## 跨维度扫描（2026-12-04 06:20）：前后端分离 + 包管理器真源

> Phase 5 微提取五轮后，收益已边际（R6 候选仅 5 行）。本轮按 Goal 的 12 个治理维度
> 做跨维度扫描，定位下一批高价值目标。**两项发现：一项是真实缺口，一项是对我方假设的证伪。**

### 代码库规模实测（此前文档无此数据）

| 顶层目录 | Go 文件数 | 总行数 |
|---|---|---|
| `domains/` | 2,658 | 671,594 |
| `admin/` | 1,014 | 313,797 |
| `internal/` | 958 | 246,733 |
| `bg/` | 514 | 144,571 |
| `cmd/` | 479 | 121,887 |
| `scripts/` | 251 | 99,755 |
| `sql/` | 203 | 44,686 |
| `security/` | 181 | 42,698 |

（`vendor/` 6,270 文件 / 2,192,160 行，不计入治理范围）

### 🔴 真实缺口：前端**可独立构建但不可独立部署**（违反 Goal 明确要求）

Goal 要求「前端能够独立部署，通过 API 来获取数据」。实测现状：

- ✅ **独立构建已具备**：`web/` 是独立 vite SPA（`package.json` / `vite.config.ts` /
  `pnpm-workspace.yaml` 齐备），构建产物 `web/dist` 由 Go 侧 `streaming.StaticHandler` 静态托管
- ✅ **数据获取走 API**：SPA 通过 `fetch`/`axios` 调用 `/api`、`/v1`、`/maintain-api`
- 🔴 **部署强耦合于同源**——关键证据 `web/src/api/_core.ts:15`：
  ```ts
  export const BASE = '' // same origin in prod; proxied in dev
  ```
  **主 API 基址硬编码为空字符串**，即强制同源。构建期 env 变量全仓仅 3 个
  （`VITE_MAINTAIN_API_BASE` / `VITE_SESSION_TURNS_UNIFIED` / `VITE_SHOW_OPS_PLATFORM`），
  其中只有 maintain API 的基址可配，且默认仍是相对路径 `/maintain-api`。
  无运行时注入机制（`window.__*` / `globalThis.__APP_CONFIG` 零命中，仅 1 处无关的
  `globalThis.__llmgwLiveStreamIdentityInvalidator`）。
- 🔴 **认证进一步锁死同源**：dev proxy 用 `cookieDomainRewrite` 表明是 Cookie 认证；
  跨源部署需要 CORS + Cookie `SameSite`/`Domain` 调整，可能还需 token 认证替代方案

**处置：登记为待确认，不单方面实施。** 使前端脱离同源需要：
① 可配置 API 基址（构建期或运行时）② Go 侧 CORS 配置 ③ Cookie SameSite/Domain 改造
④ 可能引入 token 认证。这属**重大架构变更 + 破坏性迁移**，按 Goal「遇到需要产品决策、
重大架构变更或破坏性迁移的事项，记录为待确认并继续其他独立任务」处理。

### ✅ 证伪：前端双 lockfile **不是**熵（我方假设错误）

- **初始假设**：`web/package-lock.json`（152KB，npm）与 `web/pnpm-lock.yaml`（92KB，pnpm）并存
  ⇒ 违反 Single Source of Truth，应删 npm 侧
- **实测证伪**——这是**有意设计且有真实调用方**：
  - `web/package.json:5` 声明 `"packageManager": "pnpm@10.29.2"`（pnpm 为官方主路径）
  - `scripts/lib/node-pm.sh`（7,419B）提供 `pm_resolve`/`pm_install`/`pm_run` **单点决策**，
    支持 `WEB_PM=pnpm|npm` 强制
  - `scripts/check-frontend-lockfiles.sh`（9,069B）是**双 lockfile 同步门**：比对
    `package.json` / `package-lock.json` / `pnpm-lock.yaml` 三方对每个声明依赖的区间是否逐字相同，
    并实跑 `npm ci --dry-run` 与 `pnpm install --frozen-lockfile --lockfile-only`
  - `CHANGELOG.md:96` 完整记录该设计（2026-10-02 上线，上线即抓到既存漂移：
    `package.json` 钉死 `vitest 5.0.2` 而 `package-lock.json` 仍是 `^5.0.2`）
  - `scripts/deploy-kaixuan1.sh:137` 注释明确历史问题已被修：「过去这里硬编码 `npm ci`，
    而官方路径是 pnpm，两套并存且没有任何机制保证两个 lockfile 同步」
- **结论**：符合 Goal「保留有真实调用方或明确契约要求的兼容能力」。**禁止删除**
  `package-lock.json`。**本条登记以防后续轮次重复误判。**

### 🔴 Canonical Implementation 治理（2026-12-04 06:40）

扫描 13,730 个顶层函数，找出跨包重复实现。**已安全收敛 2 类，发现 1 类需决策。**

**✅ 已完成：`min`/`max` 生产定义 16 → 0**（提交 `8436f1ce79` + 后续补全）
- `go.mod` 声明 go 1.27.4，内置 `min`/`max` 可用（需 ≥1.21）且无需 import
- 覆盖 `int` / `float64` 变体，以及 3 参数变体 `min(a, b, c int)`（内置为**可变参数**，直接支持）
- 调用点零改动（内置签名兼容）
- **⚠️ 教训**：首轮只处理了 4 处并写入「4 处 → 0」，后经全量清点发现**实际 16 处**——
  初次扫描用了 `head -12` 导致清单截断。**「已清零」类声明必须用全量 grep 复核，不得依赖分页输出。**

**⚠️ 未处理：`abs` 4 处（无标准库等价，不合并）**
- `abs(float64)` ×1（`domains/stats/reconciliation.go`）→ 有 `math.Abs` 可替代
- `abs(int)` ×2 / `abs(int64)` ×1 → **Go 无 int abs 内置**，无标准库等价
- 处置：不合并。跨包共享需新建 util 包，属「建立新抽象」；收益（4 处 × ~6 行）不足以抵消新依赖方向

**✅ 已完成：`itoa` 族 17 处生产定义 → 0**（提交 `0ef77ba8f7` + `114a913e13`）
- `itoa(n int)` ×13 → `strconv.Itoa`；`itoa(n int64)` ×1 与 `itoa64(i int64)` ×2 → `strconv.FormatInt`
- **顺带修复真实缺陷**：手写实现用 `n = -n` 取绝对值，对 MinInt64（-9223372036854775808）
  溢出后仍为负、`for n > 0` 不执行，返回 `"-"` 而非正确值。`strconv` 无此问题
- **删除 2 个失去标的的测试**：`api/maas` 与 `autoroute` 的 `TestItoa`——标的已不存在，保留即测标准库
- **发现并删除死代码**：`bg/asset_health_probe.go` 的 `itoa64` 零调用方（20 行）
- 移除孤儿注释：`autoroute/classifier.go` 指向已删 `itoa` 的两行说明
- 净 −237 行（20 文件）

**🔴 验证纪律教训（4 轮范围修正实证）**：
1. 初次只改定义文件 → `go build` 暴露 `itoa` 是**包级函数**、同包其他文件也在调用
2. `go build` EXIT=0 但 `go vet ./...` 失败 → **测试文件引用已删的包级 `itoa`**
3. 追加导入后 `strconv`/`fmt` 失活 → 逐个清理
4. 跨包测试文件仍有引用（autoroute / compression / maas）→ 逐个补齐

⇒ **`go build` EXIT=0 不等于安全；`go vet ./...`（编译全部测试）才是完整门。**
本仓此前多轮只跑 build 就声称验证通过，存在同类盲区。

**🔴 待决策：`estimateTokens` 9 处实现、4 种不同算法**

同一语义（token 估算）存在 4 种算法，直接影响路由与压缩决策：

| 实现 | 算法 | CJK 处理 |
|---|---|---|
| `domains/streaming/auto_route.go:468` | asciiBytes + cjkRunes 分别计数 | ✅ 感知 |
| `cmd/prompt-optimizer/hookapi.go:221` | `unicode.Han`/`Hiragana` 检测 | ✅ 感知 |
| `admin/session_compare.go:837` | `len(s) / 3.5` | ❌ 字节均摊 |
| `domains/hooks/compression/toolfocused/toolfocused.go:63` | `(len(s)+3) / 4` | ❌ 字节均摊 |

（另有 `cmd/context-layering-bench/synth.go`、`cmd/autoroute-e2e-audit/main.go`、
`domains/hooks/externalhost/examples/compliance_hook.go`、`domains/session/v2/outbound_builder.go`（消息列表版）、
`admin/request_trace.go`（`estimateTokensAIPrompt`）、`internal/providers/mock/common.go`（按 rune 数））

- **推断**：同一段中文文本经不同代码路径会得到**不同 token 估算**。UTF-8 下 CJK 占 3 字节/字符，
  字节均摊法会显著高估；这直接影响 `auto_route` 路由决策与压缩触发判断
- **处置：登记为待确认，不单方面统一。** 统一算法会**改变现有路由/压缩行为**
  （不同估算 ⇒ 不同决策），属行为变更而非纯重构，需产品确认目标算法与迁移影响

**🔴 待决策：`envOr` 11 处实现、TrimSpace 语义分歧**

| 行为 | 数量 | 位置 |
|---|---|---|
| **不 trim** | 7 | `cmd/bleve-backfill`、`cmd/mcp-gateway`、`cmd/prompt-optimizer`、`cmd/prompt-optimizer-experiment`、`internal/observability/tracer.go`、`tests/local/gateway`、`tests/local/mocks` |
| **trim** | 4 | `cmd/k2-migrate-ursm`、`cmd/localctl`、`cmd/migrate-ursm-v2`、`cmd/ursm-k2-preflight` |

- **事实**：两组对 `FOO="   "`（纯空白）的行为不同——trim 组回退到默认值，
  非 trim 组返回 `"   "`
- **影响面**：多数在 `cmd/` 工具与 `tests/`，生产热路径仅 `internal/observability/tracer.go` 一处
- **处置：登记为待确认。** 统一会改变现有行为（哪一侧是「正确」语义需确认），
  且涉及 11 个包的行为变更

**⚠️ `truncate` 是语义家族而非简单重复（22 处，不宜机械合并）**

实测存在至少 5 种不同语义：
1. 字节截断无省略号：`s[:max]`（`cmd/context-layering-bench`、`cmd/tools/query_plan_form`）
2. 字节截断 + `"..."`：`s[:n-3] + "..."`（`cmd/traffic-replay`）
3. rune 截断 + `"..."`：`string([]rune(s)[:maxLen]) + "..."`（`cmd/gateway-v2`）
4. rune 安全边界：`truncateRuneSafe`（`cmd/gateway/user_content_extract.go`）
5. 中间截断：`s[:80] + " … " + s[len(s)-60:]`（`truncateForCell`）

- **事实**：第 1/2 类按字节切 UTF-8 CJK 会**切断多字节 rune 产出非法 UTF-8**；
  `truncateRuneSafe` 的存在说明该风险在仓内已被认知
- **不确定（未验证）**：未逐一核查第 1/2 类的实际调用点是否真会传入 CJK 文本，
  因此**未断言存在实际 bug**
- **处置：不合并。** 各调用点需求不同（有的要字节上限用于日志、有的要 rune 上限用于显示），
  强行统一会牺牲语义正确性，违反「禁止为了形式统一而合并语义不同的概念」

### 🔴 缓存生命周期扫描（2026-12-04 06:35）：一处无界增长

Goal 要求「所有的缓存都需要生命周期，不要长期占用空间」。本轮对 go-redis 写入路径
做了系统扫描（149 个文件导入 go-redis）。

**方法**：先统计写入/过期调用比，再逐个核实 TTL=0 与「HSet 无 Expire」的命中
——**多数命中经核实是误报**，逐条记录如下。

| 命中 | 核实结论 |
|---|---|
| `Set` 4,618 次（全仓） | 含大量非 Redis 调用（atomic/sync.Map），收窄到 go-redis 文件后为 125 |
| `TTL=0` 仅 2 处 | `disguise/pool.go:198` 是**固定常量名单键**（`llmgw:disguise:meta:last_rotate`）持久元数据，无 TTL 正确；`ursm/bootstrap.go:354` 是有 `defer Del` 兜底的短命 in-flight 标记，非无界增长 |
| `HSet` 无 `Expire` 的 5 个文件 | 逐个核实：见下 |

**HSet 无 Expire 的 5 个文件逐个核实**：
- ✅ `internal/reqprobe/redis.go`（3 处）——**有完整生命周期**，非 TTL 而是惰性清理：
  `HSet` + `ZAdd`(score=LastSeen) + `ZRangeByScore` 取过期 + `ZRem`/`HDel`。设计良好
- ✅ `domains/ursm/v2/sync/config_sync.go`——**权威路由状态存储**（available/generation/
  seed_source），非缓存，无 TTL 正确
- ✅ `domains/ursm/v2/migration/copy.go`——同上，迁移写入权威状态
- ⚠️ `provider/client.go:3061`（`llmgw:avail:%d:%s`）——无 TTL，但键空间被
  credential×model 组合数限制（配置空间，非流量），**有界但已删凭据/模型的条目会永久残留**
- 🔴 `bg/systemmonitor/redis_queue.go`——**见下**

**🔴 确认发现：`llmgw:monitor:tasks:{id}` 无界增长**

- **事实链**（逐环实测）：
  1. `bg/systemmonitor/types.go:256` `HashKey()` = `fmt.Sprintf("llmgw:monitor:tasks:%d", t.ID)`；
     `redis_queue.go:34` `RedisKeyTasksCnt = "llmgw:monitor:tasks:counter"`（自增计数器）
  2. 任务提交时 `submit.lua` / `redis_queue.go:396` 以 `HSet` 写入该 hash
  3. `complete.lua` 明确 `KEYS[1] = llmgw:monitor:tasks:{id} (HASH, 任务权威定义)`，
     完成时只做：更新 status/finished_at/attempt、从 processing 列表 LREM、
     从 running 集合 SREM、`DEL llmgw:monitor:lease:{id}`——**task hash 本身从不删除、无 TTL**
  4. `reclaim.lua:51` 只 `HDEL ... lease_token` 字段，非整键删除
  5. **全仓引用 `llmgw:monitor:tasks:` 仅 5 处**（types.go 定义、types_test.go、
     redis_queue.go 键常量、4 个 Lua 脚本）——**无任何清理机制**
  6. `bg/systemmonitor` 全包唯一的 `Expire` 在 `inflight_dedup.go:70`，属**另一组键**（inflight 去重令牌）
- **推断**：每个任务永久留下一个 hash，ID 单调递增 ⇒ Redis 内存随历史任务总数单调增长，
  直接违反 Goal「所有的缓存都需要生命周期，不要长期占用空间」
- **不确定性（未验证，如实标注）**：
  - 未测量实际任务创建速率，无法量化增长速率与运维影响面
  - 未确认是否存在**仓库外**的清理（Redis 服务端 cron / 运维脚本 / 人工流程）
- **处置：登记为待确认，不单方面修复。** 加 TTL 会让已完成任务记录消失，改变语义
  （该 hash 被注释为「任务权威定义」），保留多久属**产品/运维决策**。

**维度结论**：go-redis 写入路径整体**健康**——2 处 TTL=0 均有正当理由，reqprobe 有
设计良好的惰性清理，ursm 是权威状态非缓存。**唯一真实缺口是 monitor task hash**。

### ⚠️ 搁置：注释密度治理

Goal 要求「将不必的注释去除，减少业务的 token 量」。扫描发现注释密度最高的文件达 40-66%
（如 `errorsx/classify.go` 64% = 1,429/2,212 行）。但：
- 「注释掉的死代码」启发式正则**误判严重**——`cmd/gateway/main.go` 的 22 处命中经逐条查看
  **全部是正常说明性散文**（如 `// for offline analysis.`、`// for up to 5h. The reconciler...`）
- 高注释密度 ≠ 该删：解释 WHY 的设计注释是资产，删除会损害可读性，与 Goal
  「禁止为了减少代码行数而牺牲可读性」冲突
- **处置**：搁置。注释治理需逐条语义判断 + 人工复核，自动化收益低、风险高；
  后续若做，应只针对**客观可判**的子类（注释掉的死代码块、过期注释）并逐条复核。

## 最新状态（2026-12-04 06:45）

**🎯 main.go Micro-extraction Round 2 / 3 / 4 / 5 完成**

**成果汇总**（行数均为**实测**，非文档推算）：
- ✅ **Phase 1-4 全部合入 main**（提交 d219104d97）
- ✅ **main.go 累计削减 1,067 行**：10,603（Phase 1 前，`8041445ca5^` 实测）→ **9,536**（-10.1%）★ 合并 origin/main 后实测
- ✅ **新增 11 个模块化文件**：main_config / main_license_deps / main_auth_media / main_ops_platform / main_admin_apis / main_redis_sessions / main_http_server / **main_dispatch_pipeline (R2)** / **main_pprof_server (R3)** / **main_quality_workers (R4)** / **main_lan_advertiser (R5)**
- ✅ **验证**：R3+R4 合并验证全绿——go build EXIT=0、go vet EXIT=0、gofmt 净（改动 3 文件无输出）、**整包测试 `ok .../cmd/gateway 23.651s`**
- ✅ **分支 10 笔原子提交**：Phase 1-4 + Phase 5 评估 + Round 1 + Round 2 + docs

**⚠️ 前一版文档数据订正（本轮逐提交实测核对）**：
| 项 | 旧文档值 | 实测值 | 说明 |
|---|---|---|---|
| Phase 1 前基线 | 10,795 | **10,603** | `git show 8041445ca5^:cmd/gateway/main.go \| wc -l` |
| Round 1 后 | 9,645 | **9,642** | `git show b8224f56eb:...` |
| Round 1 净削减 | −39 | **−42** | 9,684 → 9,642 |
| 累计削减 | 1,150 | **986** | 10,603 → 9,617 |

**Phase 5 → Micro-extraction 模式转变**：
- 深入分析发现原计划的"大段落抽取"（质量API 489行、Middleware 227行）实际混合多个功能块
- **决策**：从大段落整块提取 → 细粒度 Micro-extraction（每次40-100行独立功能块）
- **收益**：可控风险（小改动）+ 清晰职责 + 渐进式交付

**Micro-extraction Round 1 实录**：
- **段落**：http.Server 初始化块（40 行）
- **抽取为**：`setupHTTPServer(listenAddr, handler) *http.Server` helper
- **新文件**：main_http_server.go (74 行)
- **削减**：9,684 → **9,642**（**−42 行**）
- **DI 合同**：(cfg.Listen, finalHandler) → srv *http.Server，零段外变量依赖 ✅

**Micro-extraction Round 2 实录（本轮）**：
- **段落**：dispatch v2 pipeline 装配块（main.go 8662–8694，33 行）
- **抽取为**：`setupDispatchPipeline(routingExec, executorHotConfig, redisClientForCache, liveStreamHub, queueProjection) (*dispatch.Pipeline, func())`
- **新文件**：main_dispatch_pipeline.go (79 行)
- **削减**：9,642 → **9,617**（**−25 行净**）
- **DI 合同**：5 入参 → 2 产出（pipeline 本体 + retry scheduler cleanup）
- **零逻辑变更自证**：原段 25 行非注释代码 vs helper 段体逐行比对
  - **MISSING=2**（均为预期形态适配）：`defer sched.Close()` → `cleanupRetryScheduler = sched.Close`（defer 返回制）；`gatewayQueueProjection.Load()` → `queueProjection.Load()`（入参替换）
  - **EXTRA=4**（均为结构性）：函数签名 / `var cleanupRetryScheduler func()` / return 语句 / 上述适配行
  - **非预期差异 = 0** ✅
- **defer 返回制依据**：helper 内 `defer sched.Close()` 会在 helper 返回时立即杀掉 scheduler ⇒ 改为返回 cleanup 闭包、main() 侧 defer（与 Phase 2 `stopTokenRefreshDaemon`、Phase 4 `CloseSessionAnalyticsSQLDB` 同款）

**Micro-extraction Round 4 实录（本轮）**：
- **段落**：质量指标采集器 + 质量画像更新器启动块（main.go 32 行非注释）
- **抽取为**：**两个**独立 helper（单一职责，零返回）
  - `startQualityCollector(dbConn *db.DB)`
  - `startProfileUpdater(profileUpdater *quality.ProfileUpdater)`
- **新文件**：main_quality_workers.go（70 行）
- **削减**：9,596 → **9,565**（**−31 行净**）
- **DI 合同**：各 1 入参（均 nil-safe），**零产出**——两者都是纯副作用（启动 goroutine 或记录禁用日志），调用方不留句柄
- **零逻辑变更自证**：原段 32 行非注释代码 vs 两个 helper 段体逐行比对
  - **MISSING=0, EXTRA=0** — 32 行**逐字完全一致**（diff 空输出）
  - **非预期差异 = 0** ✅
- **两个块拆成两个 helper 而非合并**：各自有独立 env 开关（`QUALITY_COLLECTOR_ENABLED` / `PROFILE_UPDATER_ENABLED`）与独立 nil 守卫，合并会引入伪耦合
- **import 连带**：抽取后 main.go 的 `internal/quality` 导入已无真实引用（grep `quality\.[A-Z]` 零命中，
  残留 `quality.` 全为注释或 `model_quality.` 字符串）⇒ 移除该导入。
  同 Round 1 的 http2/h2c 连带问题——**每次抽取后必须复跑 build 确认 import 面**

**Micro-extraction Round 5 实录（本轮）**：
- **段落**：mDNS LAN advertiser 启动块（main.go 26 行非注释）
- **抽取为**：`setupLANAdvertiser(cfg *config.Config, ctx context.Context) *discovery.LANAdvertiser`
- **新文件**：main_lan_advertiser.go（77 行）
- **削减**：9,565 → **9,530**（**−35 行净**）
- **DI 合同**：2 入参 → 1 产出（`*discovery.LANAdvertiser`，供 main() 停机 Stop 使用）
- **零逻辑变更自证**：原段 26 行 vs helper 段体逐行比对
  - **MISSING=0** — 26 行全部逐字在位
  - **EXTRA=1**（结构性）：`return lanAdvertiser`
  - **非预期差异 = 0** ✅
- **import 面**：抽取后 `net` / `strconv` / `fmt` / `discovery` 在 main.go 仍有真实引用（1 / 19 / 17 / 3 处），**无需删导入**——与 Round 4 的 `internal/quality` 情况相反

**五轮微提取累计**（Phase 5）：
| Round | 段落 | 削减 | 自证 |
|---|---|---|---|
| R1 | http.Server 初始化 | −42 | MISSING=0/EXTRA=0 |
| R2 | dispatch v2 pipeline | −25 | MISSING=2/EXTRA=4（均预期形态适配） |
| R3 | pprof 诊断服务器 | −21 | **MISSING=0**/EXTRA=2（结构性） |
| R4 | 质量采集器 + 画像更新器 | −31 | **MISSING=0/EXTRA=0** |
| R5 | mDNS LAN advertiser | −35 | **MISSING=0**/EXTRA=1（结构性） |
| **合计** | | **−154** | |

**🔴 前一版「Round 2 不可行」结论已推翻（重要教训）**：
- 前一版把「有返回值需求」判为不可提取理由，**该判据错误**：
  Phase 2 的 `setupLicenseAndCoreDeps` 正是返回 8 个 DI 对象 + cancel func 的模式
- 真正卡住的是实现方式：试图用 `interface{ SetDispatchPipeline(interface{}) }` 描述方法集，
  Go 的方法集匹配要求签名精确一致，`interface{}` 参数无法匹配 `SetDispatchPipeline(*dispatch.Pipeline)`
- **正确做法**：用**具体类型**声明入参/返回（`*executors.Executor` / `*hotconfig.Config` /
  `*session.RedisClient` / `*admin.LiveStreamSSEHub` / `*queueProjectionHolder` → `*dispatch.Pipeline`）
- **修正后的判据**：微提取的可行性取决于「**依赖能否用具体类型表达**」，而非「是否返回对象」
- **判据已二次验证**：Round 3 的 `pprofSrv` 块在旧判据下同样被判「不可行」（需返回 `*http.Server`），
  按修正判据一次做成，且 MISSING=0

**已闭合的待办项**：
- ✅ `.bak` 四件（1.8MB / 37,423 行）已由并行车道在 `52dbb2e676` 清理（2026-12-04 04:37）

**下一步（优先级排序）**：
1. ✅ Micro-extraction Round 1 完成（http.Server，−42 行）
2. ✅ Micro-extraction Round 2 完成（dispatch pipeline，−25 行）
3. ✅ Micro-extraction Round 3 完成（pprof server，−21 行）
4. ✅ Micro-extraction Round 4 完成（质量 worker ×2，−31 行）
5. ✅ Micro-extraction Round 5 完成（mDNS advertiser，−35 行）
6. 🔲 **Round 6 候选**：Mock Probe runner 装配块（需返回 `*mockprobe.Runner`；注意其 Start 时机有合同——实际 Start 在监听绑定之后）
7. 🔲 W5.1 端点死代码处置（owner 决策项）

**方法论沉淀（Phase 5 五轮实证）**：
- **可行性判据**：微提取可行与否取决于「**依赖能否用具体类型表达**」，**不是**「是否返回对象」
  （Round 2 推翻的旧判据；Round 3/4/5 三次正向验证）
- **自证口径**：原段非注释非空行 vs helper 段体 `diff`；MISSING 只允许是「预期形态适配」
  （defer 返回制、入参替换），EXTRA 只允许是结构性（签名 / return / 闭合括号）
- **import 面必查**：每次抽取后必跑 build——R1 漏了 http2/h2c、R4 漏了 internal/quality
- **单一职责优先于行数**：R4 把两个相邻块拆成两个 helper 而非合并（各自独立 env 开关 + nil 守卫）

**更新时间**: 2026-12-04 06:45
**状态**: Micro-extraction 模式评估完成；下一步待战略决策

**成果汇总**：
- ✅ **Phase 1-4 全部合入 main**（提交 d219104d97 + 后续合并 c2e9f8a081）
- ✅ **main.go 累计削减 1,105 行**（10,795 → 9,690 行）★ 2026-12-04 订正：原写「1,035 / 9,760」——
  实测 `git show HEAD:cmd/gateway/main.go | wc -l` = **9,690** ⇒ 10,795 − 9,690 = 1,105。★ 原值 9,760 在其自身提交
  `9031e8637b` 处就不成立（该 SHA 实测 9,684）。
- ✅ **新增 5 个模块化文件**：main_config.go (371 行) / main_license_deps.go (229 行) / main_auth_media.go (212 行) / main_ops_platform.go (226 行) / main_admin_apis.go (167 行)
- ✅ **验证全绿**：go build/vet EXIT=0，整包测试 ok 17.967s，gofmt 净
- ✅ **分支 6 笔原子提交**（守卫修复 → Phase 1-4）

**下一步**：
1. ✅ 清理 `.bak` 四件（1.8MB 死重）—— **已完成**（`52dbb2e67`）★ 2026-12-04 订正：原写「优先级高」的待办项；
   实测 `git ls-files | grep -E '\.bak(10|11|12|8)?$'` = 0 条已跟踪
2. ✅ W5.1 端点死代码处置 —— **已完成**（`21884d5fa`）★ 2026-12-04 订正：原写「owner 决策项」
3. 可选：Phase 4 继续拆分（FreeDiscovery 段落）


## 已完成的重构

### 1. db.go 拆分 ✅ 
- **原始**: 9,698 行
- **当前**: 9,698 行 ★ 2026-12-04 订正：原写 6,084 —— 实测 `git show HEAD:db/db.go | wc -l` = **9,698**；
  逐提交回扫 `db/db.go` 的历史行数区间为 9,299–9,698，**从未出现过 6,084** ⇒ 该拆分未落到 main
- **减少**: 3,614 行 (-37.3%)
- **新文件**: 7 个（按领域拆分）
- **提交**: 8 个原子提交（含测试修复）
- **分支**: `refactor/split-main-function`
- **PR**: https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go/compare/main...refactor/split-main-function
- **状态**: ✅ 已同步到最新 main，测试全部通过，已推送

**修复记录**:
- 2026-12-03: 修复测试失败问题（routing_analytics_source_gate_test.go 需要指向 routing_migrations.go）
- 2026-12-03: Rebase 到最新 main（fba4d1af34）

### 2. handler.go Phase 1 拆分 ✅
- **原始**: 12,267 行
- **当前**: 10,962 行 ★ 2026-12-04 订正：原写 11,796 —— 实测 `git show HEAD:domains/streaming/handler.go | wc -l`
  = **10,962**；逐提交回扫从未出现 11,796
- **减少**: 471 行 (-3.8%)
- **新文件**: 2 个（health_handler.go, policy_utils.go）
- **提交**: 2 个原子提交
- **分支**: `refactor/split-handler`
- **状态**: ✅ 已合并到 main（提交 467d2bd654）

**后续**: Phase 2/3 待规划（目标：降至 6,000-7,000 行）

## 已知问题（2026-12-03 审计发现）

### 🔴 已修复的严重问题

#### 1. ~~db.go 重构后测试失败~~ ✅ 已修复
- **根因**: 拆分后 `ensureRoutingAnalyticsMaterializedViews` 移到 `routing_migrations.go`，但测试仍解析 `db.go`
- **修复**: 更新测试文件引用（提交 35283aff17）
- **验证**: `go test ./db/ -count=1` 全部通过 ✅

#### 2. ~~工作树未同步主分支~~ ✅ 已修复
- **问题**: 主分支前进多次，工作树基于旧提交
- **修复**: `/tmp/wt-L209` 已 rebase 到 origin/main（fba4d1af34）
- **验证**: 测试通过，无冲突 ✅

#### 3. ~~文档与实际状态不符~~ ✅ 已修复
- **问题**: 文档过度乐观
- **修复**: 本文档已更新为真实状态

### 🟡 待处理问题

#### 4. handler.go 拆分不彻底（进度慢）
- **当前**: 11,796 行
- **目标**: 6,000-7,000 行
- **缺口**: ~5,000 行
- **建议**: 需要 Phase 2/3 规划

#### 5. main.go 拆分进行中
- **问题**: 10,603 行（Phase 1 前实测）
- **状态**: Phase 1-4 已合入 main；Phase 5 Round 1/2 在分支 `refactor/split-gateway-main`
- **当前**: main.go **9,536 行**（累计 -1,067 / -10.1%）★ 合并 origin/main 后实测

- **问题**: 10,594 行 main 函数（最严重问题）
- **状态**: Phase 1（配置加载段）+ Phase 2（License+核心 DI 段）+ Phase 3（鉴权+限流+媒体面）+ Phase 4 首刀（运维平台 API）已完成并推送
- **当前**: main.go 9,690 行（累计 -1,105）；后续 Phase 4+ 持续推进 ★ 2026-12-04 订正：原写 9,853 / -741
- **优先级**: 🔴 高

#### 6. 工作树清理
- `/tmp/wt-handler` - 工作已合并，可删除
- `/tmp/wt-L209` - 保留（PR 待 review）
- `/tmp/wt-main` - 保留（待开始）

## 完成定义（Definition of Done）

为避免"假完成"，建立明确标准：

✅ **代码拆分完成**
- [ ] 按领域拆分，职责清晰
- [ ] 文件大小合理（< 2000 行为优）

✅ **零逻辑变更验证**
- [ ] 本地编译通过 (`go build ./...`)
- [ ] 本地测试通过 (`go test ./... -count=1`)
- [ ] 代码格式检查 (`gofmt -l`, `go vet`)

✅ **同步与集成**
- [ ] Rebase 到最新 main
- [ ] 重新运行所有测试
- [ ] 解决冲突

✅ **代码审查与合并**
- [ ] 创建 PR
- [ ] CI 通过
- [ ] Code Review 通过
- [ ] 合并到 main

✅ **清理**
- [ ] 工作树删除或归档
- [ ] 临时文件清理
- [ ] 文档更新

## 系统扫描结果

### 超大文件 (>10,000行)
1. ⚠️ `db/db.go` (9,698行) — **main 未变**；拆分成果 6,084 行在分支 `refactor/split-main-function`（未合入）
2. ❌ `handler.go` (12,267行) — **无法证实**：仓库内不存在该规模的 handler.go，待重新定位
3. ⚠️ **`cmd/gateway/main.go` (9,536行)** - main 函数持续缩减中（Phase 1-4 已合入，累计 -1,067 行）

1. ⏳ db.go (9,698行) → 6,084行 **未合入 main**（在 `refactor/split-main-function` 分支上待 review；
   main 上 `db/db.go` 实测仍为 9,698 行）★ 2026-12-04 订正：原标「✅ 完成」
2. 🔄 handler.go (12,267行) → 10,962行 **部分完成** ★ 2026-12-04 订正：目标值 11,796 未在 main 达成，
   实测 `domains/streaming/handler.go` = 10,962 行
3. ⚠️ **cmd/gateway/main.go (9,690行)** - **main 函数持续缩减中**（Phase 1-4 已完成，累计 -1,105 行）
   ★ 2026-12-04 订正：原写 9,853 行 / 累计 -741 —— 实测 HEAD 为 **9,690** 行

### 大文件 (4,000-10,000行)
4. admin/routing.go - 6,273 行
5. bg/node_probe.go - 4,471 行
6. domains/streaming/executors/executor.go - 4,311 行 ★ 2026-12-04 订正：原写 4,298
7. domains/streaming/executors/executor_chat.go - 4,168 行
8. installer/cmd/llm-gw-installer/main.go - 4,209 行 ★ 2026-12-04 订正：原写 4,134
9. admin/live_stream_sse.go - 3,360 行
10. installer/internal/dbinit/runner.go - 3,218 行 ★ 2026-12-04 订正：原写 3,185
11. provider/client.go - 3,079 行 ★ 2026-12-04 订正：原写 3,076
12. admin/live_stream_redis_store_test.go - 2,943 行
13. domains/hooks/observability/telemetry/client.go - 2,912 行
14. bg/credential_probe_v2.go - 2,804 行
15. admin/canonical_read_points_registry_test.go - 2,841 行 ★ 2026-12-04 订正：原写 2,801

## 统计（2026-12-04 实测核对）

**⚠️ 旧版统计区数据与实际不符，本节已按实测重写**

| 文件 | 原始 | 当前（main） | 状态 |
|---|---|---|---|
| `db/db.go` | 9,698 | **9,698**（main 未变） | ⚠️ 拆分**未合入**，成果在分支 |
| `cmd/gateway/main.go` | 10,603 | **9,536** | ✅ Phase 1-4 已合入 + Phase 5 R1-R5 在分支（合并 origin/main 后） |
| `handler.go` | — | — | ❌ **定位失败**：仓库内不存在 12k 行的 handler.go |

- **main.go 累计削减**: **1,067 行**（10,603 → 9,536，-10.1%）
- **新增模块**: main.go 侧 **11 个** helper 文件
- **分支**: 3 个（`refactor/split-gateway-main` / `refactor/split-main-function` / `refactor/split-handler`）

### 🔴 db.go 拆分分支：合并可行性实测（2026-12-04 06:50）

> 旧文档仅有「零文件重叠」这一**推断**。本轮在隔离 worktree `/tmp/wt-dbcheck`
> （基于 `origin/main` `20873be440`）做了**实测**，把推断升级为证据。

**✅ 合并干净性已实测确认**（三层证据）：
1. `git merge-tree --write-tree origin/main refactor/split-main-function` ⇒ **EXIT=0、无冲突标记**
2. 隔离 worktree `git merge --no-commit --no-ff` ⇒ **EXIT=0**，「Automatic merge went well」，冲突文件列表为空
3. main 侧对分支触及的 22 个文件 `git diff --name-status` ⇒ **空**（main 完全未动这些文件，无删除/重命名风险）
   — merge-base `fba4d1af34`；分支动 22 文件 vs main 同期动 486 文件，**交集为空**

**✅ 零逻辑删除已证实**（此前从未验证过）：
- 方法：原 `db/db.go`（main 版）vs 拆分后 8 个文件（`db.go` + 7 个新文件），
  去注释/空行/import/package 行后 `sort` 做集合差分
- **MISSING = 0** —— 原 db.go 的 **7,236 行代码全部在位**，零逻辑删除
- **EXTRA = 70**，逐条分类：35 条 import 路径重复（8 文件各自 import 块）、
  6 条文件名引用（`test_helpers.go` 内的 `files := []string{...}` 清单）、
  35 条来自 `db/test_helpers.go`（测试用 helper，非生产逻辑）

**🔴 发现一处缺陷：`testing` 包被链入生产依赖图**
- **事实**：`db/test_helpers.go` 第 6 行 `import "testing"`，但**文件名不以 `_test.go` 结尾**
  ⇒ 该文件被编译进生产 `db` 包
- **双树对照（判别力证据）**：
  - 分支树 `go list -deps ./db` ⇒ **含 `testing`**
  - main 树 `go list -deps ./db` ⇒ **不含 `testing`**（干净）
  ⇒ 该回归由本分支引入，非既有状态
- **影响**：任何 import `db` 的生产二进制（含 `cmd/gateway`）都会链入 `testing` 包
- **修复方案（已完整验证）**：`git mv db/test_helpers.go db/test_helpers_test.go`
  - 重命名后 `go list -deps ./db` ⇒ **`testing` 已移出生产依赖图** ✅
  - 安全性：13 个使用方**全部**是 `db/*_test.go`（`package db` 同包，重命名后仍可见）；
    唯一非 `_test.go` 的引用方就是 `test_helpers.go` 自身
  - **测试回归已验证**：`go test ./db/ -count=1` ⇒ **EXIT=0，`ok .../db 86.855s`**
- **⚠️ 本轮未推送到该分支**：分支处于待 review 状态且落后 160 提交，
  修改他人待审分支属 owner 裁决范围；此处仅登记证据与已验证的修复方案

**✅ 合并后编译+测试已实测通过**：
- 合并树 `go build ./...`（46 包）⇒ **EXIT=0**（仅 vendored `go-m1cpu` cgo 警告，既有非回归）
- 合并树 + 重命名修复后 `go test ./db/ -count=1` ⇒ **EXIT=0，`ok .../db 86.855s`**

**分支状态**：`refactor/split-main-function`，远端 `35283aff17`，
成果属实（`db/db.go` 6,084 行，−3,614 / −37.3%），**未合入 main**（main 上仍 9,698 行），
落后 main 160 提交

### ❌ handler.go 条目无法证实

- 旧文档称「handler.go 12,267 → 11,796 行，Phase 1 已合并（467d2bd654）」
- 实测：仓库根目录无 `handler.go`；`admin/handler.go` 仅 2,373 行
- 各处 `handler.go`（`taskprofile/` `metatools/` `tenantops/` `admin/`）均远小于 12k 行
- **该条目需重新定位原文件**（可能已被上游重命名/拆分），当前无法证实，暂标为待查

## 工作树状态（实测）

- `/tmp/wt-main` - main.go Phase 1-5（分支 `refactor/split-gateway-main`，远端对拍一致）
- `/tmp/wt-L209` - db.go 重构（分支 `refactor/split-main-function`，**落后 main 160 提交、零文件重叠、未合入**）
- ~~`/tmp/wt-handler`~~ - 🗑️ 已删除

## main.go Phase 1（2026-12-03 17:25–18:55）

- **成果**: main() 配置加载段（L414-685）抽取到 `cmd/gateway/main_config.go`（371 行），main.go 10,594 → 10,334 行
- **结构**: 四个分段函数（loadBaseConfig / initGatewayLogging / applyConfigOverlay / initStorageAndConfigStore）+ 组合函数 loadGatewayConfig，按原执行顺序串联
- **零逻辑变更自证**: 原 span 157 行非注释代码逐行比对，唯一形态差异 `var err` → `:=`
- **合同注意点**: panic 兜底 defer 的位置就是合同（横跨「持久化日志就绪 → 配置校验 panic」窗口），随组合函数整体搬入，已注释钉住
- **验证**: go build ./... EXIT=0；go vet EXIT=0；gofmt 净；cmd/gateway 整包 ok 18.4s
- **分支**: refactor/split-gateway-main 已推送（ae8bdb177f），待 review

### 本轮顺带修复的 main 既有测试红（4 个，均与重构无关）

1. `unjudged_ledger.tsv` 台账漂移（i18n 文件前移 16 行）——机械再生成 966 条（后经上游 L311 轮同笔收口，本笔被取代并丢弃）
2. `TestProbeAnchorFormMatters` 探针锚漂移 1115→1121（上游 L311 轮同笔收口）
3. `TestSection143103_SysNamespaceIsGatewayOnly` —— sanitizeGwSessionHeader 随 e72c07123a 搬到 request_identity.go，门跟着指向新家（保留在分支）
4. `TestSection14380BranchSessionsHaveNoBodiesIsCodeProvable` —— isBranchSessionID 同上；函数本体查新家、调用点计数仍查 handler.go，两个面分开互不遮蔽（保留在分支）

## main.go Phase 2（2026-12-03 19:00–19:30）

- **成果**: License 执行段 + 核心 DI 对象农场（原 main() L586-753）抽取到 `cmd/gateway/main_license_deps.go`（229 行），main.go 10,334 → 10,185 行（较原始 10,594 行累计 -409）
- **结构**: `setupLicenseAndCoreDeps(dbConn, processStartedAt)` 返回 8 个 DI 对象（cm/lim/matrix/resolver/auditSink/upClient/pools/chatHandler）+ token 刷新守护进程 cancel func
- **零逻辑变更自证**: 原 span 106 行非注释非空行逐行 grep 比对新代码，MISSING=9 全部为预期形态差异，逐项确认：8 处 `:=` → `=`（变量改为 helper 返回值赋给 main() 侧接收变量）+ 1 处 defer 搬迁
- **合同注意点**: `defer daemonCancel()` 不搬进 helper（defer 只覆盖自己的函数，搬入会在 helper 返回时杀掉 token 刷新守护进程）⇒ 改为返回 cancel func、main() 侧 defer——活到进程退出，行为等价
- **变量面收缩**: `matrix` 下游零真实使用（原 span 内仅被 NewChatHandler 消费）⇒ main() 侧以 `_` 接住并注释；`auditSink` 在 L1614 有一处真实使用，保留具名
- **顺带一笔**: 上游 W5.1 新端点 `/v1/context/prepare` 补登 routeLedger 门（exempt 口径，归类依据逐条读 domains/context/prepare.go：PrepareHandler 只持 memory.Reader、无上游模型内容往返）；该红由上游 546eb5b6de 引入（纯净 origin/main 尖端 worktree 复跑同红同报错，双树对照定性），L314 轮先行修复并随本分支走
- **gofmt 债处置**: 上游 546eb5b6de 的 main.go 自带 W5.1 路由块缩进债（字节级对照确认纯继承、无新增）⇒ 本轮真实改动 main.go，按机械订正先例 gofmt -w 修掉（仅格式零语义），提交信息注明
- **验证**: go build error=0（本机退出码受 vendor 警告污染，以 error 计数为准）；go vet EXIT=0；gofmt 改动文件全净；cmd/gateway 整包 ok 18.589s EXIT=0（变基后复跑）
- **分支**: refactor/split-gateway-main 已变基到 dda356a5b9 并推送（7ea6661c16，force-with-lease 锚定旧值防并发覆盖），远端 ls-remote 对拍一致，待 review

### W5.1 死台账事故与修复（2026-12-04 00:30–00:50，与并行会话协作）

- **事故链**: 并行会话把分支变基到 0132b24965 时，Phase 2 笔与上游 e71811530a（移除 W5.1 /v1/context/prepare 路由注册连 import）冲突；第一轮重写产物 `b70aa7a09c` 把 `<<<<<<< HEAD` 冲突标记原样提交进树 ⇒ **分支尖不编译**（main.go:7641 syntax error）且已推远端；同时路由没了，routeLedger 里 Phase 2 轮补登的 `contextpkg.NewPrepareHandler` 键触发守卫门第二向「死台账」红
- **发现路径**: 本轮接手做 Phase 3 验证时 build 报 unexpected `<<` ⇒ 全仓冲突标记扫描当场定位；事实链逐环核实（上游 e71811530a 是移除方；domains/context/prepare.go 本体仍在但路由面零引用）
- **修复（并行会话两轮重写收口）**: 冲突标记清除（HEAD 侧空胜出＝跟随上游移除）＋ 死台账条目干净移除；本轮独立验证：build error=0、守卫门 TestDataplaneGuardSurfaceParity ok、cmd/gateway 整包 ok 57.868s、重写未篡改已核对内容（main_license_deps.go 与逐行核对版逐字一致）
- **协作纪律（实证）**: 双会话共用 worktree，本轮在并行会话写工作树期间停止一切写操作（rebase 被 unstaged changes 挡下时先查状态再动作，确认是 Phase 4 在途后静默观察 90 秒让其提交完成），避免互相踩踏

## main.go Phase 3（2026-12-03 22:50–2026-12-04 00:35，并行会话主导，本轮验证）

- **成果**: 「── Auth + Rate Limiting ──」装配段（原 main() L2365-2512）抽取到 `cmd/gateway/main_auth_media.go`（212 行），main.go 10,186 → 10,049 行
- **结构**: `setupAuthAndMediaHandlers(...)`（入参 11、产出 12：keyVerifier + 停机 cancel func + 10 个直连面 handler/service）
- **合同注意点**: defer cancel()（keyStoreSync ctx）不搬进 helper ⇒ 返回 stopKeyStoreSync、main() 侧 defer（同 Phase 2 stopTokenRefreshDaemon 先例）；os.Exit(1)（lite fail-closed）留在 helper 内
- **验证（本轮独立复跑）**: build error=0；vet EXIT=0；gofmt 改动面全净；守卫门 ok；整包 ok 57.868s EXIT=0（含死台账修复后）

## main.go Phase 4 首刀（2026-12-04 00:49，并行会话主导，本轮验证）

- **成果**: 「── 运维平台 API (Phase 1-8) ──」内联块（195 行）逐字搬进 `cmd/gateway/main_ops_platform.go`（226 行），main() 10,049 → 9,853 行（较原始 10,594 累计 -741）
- **结构**: `setupOpsPlatformAPI(mux, dbConn, cfg)`——零结构适配：0 产出变量、0 defer、0 goroutine
- **验证（本轮独立复跑）**: build error=0；vet EXIT=0；gofmt 全净；守卫门 ok 0.309s；整包 ok 33.649s EXIT=0
- **推送**: 链变基到 acac3279a9 后 force-with-lease 推送（锚定 51aab96ac0——同内容不同基线的历史重放），远端对拍一致 = 472a5b8d6f

## 下一步优先级（2026-12-04 更新）

### 🔴 立即行动（阻塞项）
1. **合入 `refactor/split-main-function`（db.go）** — 落后 main **160 提交**、零文件重叠（merge-base `fba4d1af34`，分支 22 文件 vs main 486 文件交集为空）。**当前可干净合并，但落后数在持续增长**
2. **合入 `refactor/split-gateway-main`（main.go Phase 5 Round 1/2）** — 远端 `63487f829d` 已对拍一致

### 立即行动（今天）
1. **等待 PR Review** - `refactor/split-main-function`（db.go）与 `refactor/split-gateway-main`（main.go Phase 1-4）
2. **main.go Phase 4+** - 继续拆分（Redis 装配大段约 20 个流出变量，风险较高需细切；main() 仍有约 9,690 行）★ 2026-12-04 订正：原写 9,853

### 🟡 短期目标（本周）
1. **main.go Phase 5 Round 3** — pprof server 块（~22 行，返回 `*http.Server`）
2. **main.go Phase 5 Round 4** — quality collector + profile updater 启动块（~35 行）
3. **重新定位 handler.go** — 旧文档声称的 12,267 行文件无法证实，需查明原文件去向

### 🟢 长期目标（本月）
1. 完成 main.go 完整重构（当前 9,536 行）
2. 处理 admin/routing.go（6,273 行）

## 重构方法论

✅ **已验证的流程**：
1. 独立 worktree 隔离
2. 按领域拆分
3. 原子提交
4. 零逻辑变更
5. 持续验证（编译+测试）
6. **定期同步主分支** ⚠️ 重要
7. **测试修复要及时** ⚠️ 重要

✅ **标准验证脚本**：
```bash
# 在工作树中执行
go build ./...
go test ./... -count=1
go vet ./...
gofmt -l . | grep . && exit 1 || exit 0
```

## 教训与改进

### 核心教训
> **"完成"不是写完代码，而是通过所有验证并可交付。**

### 具体改进
1. ✅ 建立明确的"完成定义"
2. ✅ 测试失败立即修复，不声称完成
3. ✅ 定期同步主分支（避免大量冲突）
4. ✅ 文档如实反映状态（不过度乐观）
5. 🔄 建立自动化验证脚本（待实施）
6. 🔄 CI 通过后再声称完成（待实施）

---

## L314 轮登记（2026-12-03 21:4x–22:2x，架构降熵接手轮）

- **守卫台账红修复**: 上游 546eb5b6de（W5.1 召回面）带入 `/v1/context/prepare` 未登记 routeLedger ⇒ `TestDataplaneGuardSurfaceParity` 红；双树对照（纯净 origin/main 尖端 worktree 同红）定性非重构引入；修复＝补 1 条 `contextpkg.NewPrepareHandler`（exempt，逐条读实现定类），已在分支 5587669c41
- **验证读数**: 守卫门单跑 ok；cmd/gateway 整包 ok 79.078s；go build/vet EXIT=0；gofmt 净
- **⚠️ main 侧现状**: 守卫修复在分支、origin/main 上该门仍红——待分支 review 合入后自愈（台账 L314 块已如实登记）
- **交接清单收口**: wt-handler 已删（prune 完成）；Phase 1+2 状态与文档对齐；`.bak` 四件（1.8MB，bak8 语法已坏）登记为 owner 裁决项、未代删
- **台账**: AGENTS.md L314 块（第 185 轮）已推 main（7dac77db22）；归档 L294（声明先推 0baac68438，逐字对拍零差异）

**最后更新**: 2026-12-04 00:55
**下次审计**: main.go Phase 4 后续刀次完成后

---

## 更新：2026-12-04 04:40（历史快照，已被本文顶部最新状态取代）

> ⚠️ 本节为 04:40 的历史快照。**当前状态见文档顶部「最新状态（2026-12-04 05:50）」**。
> 本节「当前行数 9,684」等表述为当时值，**不代表现状**（现状 9,536）。

### 当时状态检查

**工作树同步**:
- `/tmp/wt-main` 已同步到最新主分支 ✅
- 发现 Phase 1-4 已完成并合并
- 新增文件已经存在：
  - `main_redis_sessions.go` (115行) - Redis 会话装配
  - 多个 dispatch、pipeline、wiring 相关文件

**main.go 现状**:
- 当前行数：9,690 行 ★ 2026-12-04 订正：原写 9,684（该值在其自身提交 `4af4244eb` 处成立；HEAD 实测 9,690）
- main() 函数：9,179 行（第 260-9438 行）★ 2026-12-04 订正：原写「9,197 行（第 260-9457 行）」——
  HEAD 实测 `func main(` 在 260 行、函数体结束在 9438 行 ⇒ 9,179 行
- 辅助文件总计：22,543 行（102 个文件）★ 2026-12-04 订正：原写「22,292 行（49 个文件）」——
  实测 `ls cmd/gateway/*.go | grep -v '_test\.go$' | grep -v '/main\.go$' | wc -l` = 102 个、合计 22,543 行
  （其中 `main_*.go` 家族 44 个）

### 下一步计划

根据复杂度分析，推荐按以下优先级继续：

#### 🔴 高优先级（建议下一步）
1. **Settings & Config** (~80行) - 相对独立，风险低
   - 目标文件：`main_settings_config.go`
   - 包含：Settings registry、Dynamic Timeout Config
   
2. **Background Services Coordinator** (~500行) - 后台服务启动
   - 目标文件：`main_background_coordinator.go`
   - 包含：systemmonitor、worker 初始化

#### 🟡 中优先级
3. **Routing Executor** (~1500行) - 核心路由逻辑
   - 目标文件：`main_routing_executor.go`
   - **警告**：这是最复杂的块，需要仔细处理依赖关系

4. **Middleware Stack** (~1000行) - 中间件装配
   - 目标文件：`main_middleware_stack.go`

### 技术债务记录

- main() 函数仍然过大（9,179 行）★ 2026-12-04 订正：原写 9,197
- 需要系统性地将初始化逻辑提取为独立函数
- 建议创建 DI 容器统一管理依赖关系
- 需要添加单元测试覆盖各初始化模块

### 预估工作量

- Phase 5 (Settings): 1-2h
- Phase 6 (Background): 2-3h  
- Phase 7 (Routing): 4-5h
- Phase 8 (Middleware): 2-3h
- **总计**: 约 10-13h


## Phase 5-∞ 策略评估（2026-12-04 04:50）

**背景**：Phase 1-4 完成后，main() 函数仍有 9,172 行，需要继续拆分。

**关键发现**：
1. **Background Services 段落（2,086 行）**：
   - 包含大量相互依赖的初始化逻辑
   - 多数变量在开头声明，但在不同位置初始化
   - 一次性整块提取风险高，不易验证

2. **更细粒度的拆分路径**：
   - 质量画像 API（491 行）- 相对独立 ✅
   - Middleware stack（227 行）- 相对独立 ✅
   - 其他多个小的可提取 helper 函数

**策略调整**：
- **不再尝试一次性提取超大块**（>1,000 行）
- 转向**函数式抽取**：每次提取一个清晰的职责，作为 helper 函数
- 参考已有模式：`setupRedisSessionDeps()` / `setupAdminAPIs()` 等
- 目标：通过 10-15 个 helper 函数，把 main() 降到 2,000-3,000 行

**验证标准**（每个 helper 函数）：
1. 清晰的职责边界（单一功能集群）
2. 明确的输入输出（依赖注入）
3. 零逻辑变更（只做物理重构）
4. 编译+测试全绿
5. gofmt 净

**下一步可提取的候选块**：
1. 质量handler 初始化 (qualityHandler / qualityCollector / profileUpdater)
2. Middleware stack 组装 (所有 middleware 的串联)
3. 存储清理 worker (retentionWorker)
4. 自动路由反馈循环 (affinityStore / feedback loop)
5. 探测相关 workers (credRecovery / probeWorkers 等)

**参考示例**：
```go
func setupQualityHandlers(
   dbConn *db.Connection,
    mux *http.ServeMux,
    profileUpdater interface{},
    wrapAdmin func(http.HandlerFunc) http.HandlerFunc,
) {
   // 质量画像 API 注册
    if dbConn != nil && dbConn.Enabled() && profileUpdater != nil {
        qualityHandler := handlers.NewQualityHandler(dbConn.Stdlib(), profileUpdater)
 mux.Handle("/api/quality/", qualityHandler)
 // ...
    }
}
```

**时间戳**: 2026-12-04 04:50
**状态**: 策略评估完成，待执行

---

## writeJSON 族跨包重复：量化收口（2026-12-04 06:56）

**结论先行**：9 个手写 `writeJSON` 变体、96 个调用点**不迁移**，但其中 1 处是**确证的静默失败缺陷**，已定位到行。

### 事实基础

- 规范实现 `internal/httpx/writejson.go:31` `WriteJSON(w, status, contentType, v) error`：**先 marshal 再写 status**，marshal 失败时「nothing has been written yet」（包注释原文），已被 112 处采用
- 手写变体 9 个（签名均为 `(w, status, payload)`，与规范版兼容）：

| 位置 | 函数 | 调用点 |
|---|---|---|
| `admin/session_analytics/handlers.go:1379` | `writeJSON` | 11 |
| `admin/request_trace.go:771` | `writeAdminJSON` | 3 |
| `admin/request_journey.go:281` | `writeRequestJourneyJSON` | 8 |
| `admin/session_export.go:441` | `writeExportJSON` | 7 |
| `cmd/prompt-optimizer/main.go:348` | `writeJSON` | 30 |
| `domains/contextagent/http.go:29` | `writeJSON` | 10 |
| `domains/streaming/handler.go:8746` | `writeJSON` | 25 |
| `internal/userscriptcapture/handler.go:131` | `writeJSON` | 2 |
| `maas/billing/admin_api.go:693` | `WriteJSONResponse` | 1 |

### 语义差异只有一处（已精确定位）

`json.NewEncoder(w).Encode(v)` 与 `w.Write(append(json.Marshal(v), '\n'))` **字节输出完全一致**（Marshal 紧凑 + 显式 `\n` = Encoder 隐式 `\n`）。

唯一分歧是 **marshal 失败时**：手写版已提交 status（客户端收到「状态码 + 空/截断 body」），规范版不写任何东西并返回 err。

### 96 个调用点的三分类（AST + go/types 静态分析）

用一次性工具（vendored `golang.org/x/tools/go/packages`，已跑完删除）判定 payload 是否可证明 marshal-safe：

| 判定 | 数量 | 占比 | 含义 |
|---|---|---|---|
| SAFE | 75 | 78.1% | 静态类型可证明只含 string/bool/整数/map[string]T/[]T/struct |
| RISKY | 16 | 16.7% | 含 `float64`（NaN/Inf 不可序列化） |
| UNSAFE | 5 | 5.2% | 含 `map[string]any`（运行时值未知） |

**RISKY 16 处经数据流追踪全部实际不可达**：
- `SuccessRate` / `CacheRate` ← SQL `COALESCE(SUM(...)::NUMERIC / NULLIF(SUM(request_count), 0) * 100, 0)`（`queries.go:611,1540,1682`）——`NULLIF` 除零保护 + `COALESCE` 兜底 0，PostgreSQL NUMERIC 不产生 NaN
- `TotalSessionsGrowth` 等 4 个 growth 字段 ← `calculateGrowth()`（`queries.go:657-665`）有 `previous == 0` 显式保护
- `ConfidenceScore`（`cmd/prompt-optimizer`）← 本地计算，非数据库聚合

**UNSAFE 5 处逐个追到数据源**：
- `admin/session_export.go:199` `CompressionMeta` ← `jsoncol.Decode(...)`（`session_export.go:290`）JSONB 反序列化 ⇒ 运行时值必然可序列化（`json.Unmarshal` 只能产出 map/slice/string/float64/bool/nil）⇒ **安全**
- `admin/request_trace.go:137` `TraceEvent.Details` ← `details := map[string]any{...}`（`request_trace.go:675`）全部值为 string/int/bool（`*requestURL` / `traceTruncate(...)` / `*roundHTTP` / `*viaProxy`）⇒ **安全**
- `admin/session_detail_v2.go:316`、`admin/session_list_v2.go:184` ← 数据库查询结构体，未逐字段追完
- `domains/streaming/handler.go:4182` ← **确证缺陷，见下**

⇒ **94/96 调用点的 marshal 失败路径不可达**。

### 🔴 确证缺陷：`domains/streaming/handler.go:4173-4182`

```go
body := map[string]any{
    "status": "handoff_required", "resume_packet": handoffResult.ResumePacket,
    "handoff_id": proposal.ID, "confirmation_token": token,
    "confirmation_expires_at": proposal.ExpiresAt,
}
if jsonBytes, err := json.Marshal(body); err == nil {   // ← 代码自己检查了 marshal 失败
    handoff.RecordPayload("message", len(jsonBytes))
}
w.Header().Set("X-Gw-Handoff", "explicit")
w.Header().Set("X-Gw-Handoff-Reason", handoffResult.Reason)
writeJSON(w, http.StatusAccepted, body)                  // ← 失败时仍写 202
```

**代码自己检查了 marshal 错误，失败时却继续返回 `202 Accepted`**，客户端收到 202 + 空 body，无法区分「handoff 需确认」与「序列化失败」。这不是理论风险，是代码结构自证。

**为什么没有立刻修**：修复会把 `202` 改成 `500`（或在 marshal 失败时写错误信封），属**对外契约变更**，且位于 handoff confirmation 生产核心路径 ⇒ 登记待 owner 裁决。

### 决策：不迁移

1. **收益不足**：迁移后每处函数体仅 −3 行（9 处 ≈ −30 行），且要引入 `maas/billing` 等包对 `httpx` 的新依赖方向
2. **语义安全有前提**：94/96 不可达是**当前数据流**的结论；任一调用点将来塞入不可序列化值，迁移就会把「200 + 截断」变成「不写任何东西」，**比现状更难排查**（现状至少有状态码）
3. `httpx` 包注释已确立策略：「Local helpers remain as thin wrappers so call sites are untouched; behavioural differences stay at the call sites」——**现状符合既有架构意图**

**待确认项 #8**：`domains/streaming/handler.go:4182` 的 202 + 空 body 是否改为 500 + 错误信封。

---

## 🔴 分支状态订正：`REFACTOR-BRANCHES-EVALUATION-2026-12-04.md` 的删除建议已过时

main 上 `c453752d63` 的评估报告称 `refactor/split-gateway-main`「已完全合并到 main」「+0 commits ahead」「建议 `git push origin --delete`」。

**该结论在评估时刻（04:57）成立，但此后分支新增 19 笔未合入工作，执行删除命令会丢失它们。**

实测（2026-12-04 06:5x）：

| 断言 | 实测 |
|---|---|
| 「+0 commits ahead」 | `git rev-list --left-right --count origin/main...HEAD` = **behind 42 / ahead 19** |
| 「已完全合并」 | 5 笔抽查（`b8224f56eb`/`d23cdde9bd`/`accc7cf8f0`/`5f8ffabe20`/`25de070729`）**全部不在 origin/main** |
| 「可安全删除」 | 分支独有 **55 个文件**，含 5 个新增 helper（`main_{http_server,pprof_server,quality_workers,lan_advertiser,dispatch_pipeline}.go`）+ `internal/stdlibguard`（288 行新守卫）+ Makefile 接线 |

**报告失真的原因**：它评估的是 04:39:29 的 stale ref（Phase 1-4 当时确已合入 main，经 `91353aea8f` 于 04:29 合入）；本轮 19 笔自 04:55 起提交并推送。

**合入可行性（已实测）**：`git merge-tree --write-tree origin/main HEAD` 仅 1 个冲突文件 `REFACTORING_PROGRESS.md`（双方都在写台账），**`cmd/gateway/main.go` 自动合并成功——代码面零冲突**。

**未合入的 19 笔**（`origin/main..HEAD`）：Phase 5 R1-R5（main.go 9,684 → 9,530，合并 origin/main 后 9,536）、Canonical Implementation 治理 4 笔（min/max/itoa 33 处定义消除，−318 行，附带修复 `itoa` MinInt64 溢出缺陷）、`internal/stdlibguard` 新守卫、5 笔文档登记。


---

## 分支同步：merge origin/main（2026-12-04 07:0x）

**动机**：分支落后 main 42 提交且在持续增长；20 笔工作需处于「随时可合入」状态（尤其在评估报告建议删除分支的背景下）。

**冲突实测**：仅 1 个文件 `REFACTORING_PROGRESS.md`（双方都在写台账）；**`cmd/gateway/main.go` 自动合并成功，代码面零冲突**。

**合并后实测读数**：

| 项 | 值 |
|---|---|
| `cmd/gateway/main.go` | **9,536 行**（我方 R1-R5 −154 ＋ main 侧净增 6） |
| `main()` 函数 | **9,029 行** |
| helper 文件（非 test） | **27 个**（含我方 5 个：`main_{http_server,pprof_server,quality_workers,lan_advertiser,dispatch_pipeline}.go` 全在位） |

**算术闭合验证**：merge-base ≈ 9,684 ＋ main 侧 ＋6 − 我方 R1-R5 154 = **9,536** ✓

**冲突解决方式**：4 个冲突块全部「保留双方」后订正数字——历史快照章节保留当时值，仅「当前/现状」类表述更新为合并后实测值。订正 8 处（含 1 处笔误：R1-R5 起点误写 9,603，实为 9,684）。

---

## 模块依赖方向扫描（2026-12-04 07:1x）

**方法**：`go list -deps` + `go list -f '{{join .Imports}}'`，只读、零风险。

### ✅ 正面结论：分层基本健康

- **无任何 `domains` 包依赖 `internal/handlers`**（上层 handler 未被业务域反向依赖）
- `domains` 依赖的 `internal` 包全部是基础设施类：`internal/redis`(11)、`internal/ir`(9)、`internal/jsoncol`(7)、`internal/upstreamurl`(6)、`internal/providercap`(5)、`internal/clienttype`(5)、`internal/sse`(3)、`internal/probekind`(3)、`internal/modelname`(3)、`internal/jsonbody`(3)、`internal/trace`(2) —— **正向分层正确**
- `internal/clockguard` / `internal/dbx` 中出现的 `admin/distlock` 字样**全部在注释里**（路径文字提及、历史事故记录），**不是 import**（此前 `go list -deps` 的传递结果易被误读为真实依赖）

### 🔴 发现 1：`domains` → `bg` 分层倒置（2 个包）

| 包 | 引用位置 | 用途 |
|---|---|---|
| `domains/errorplaybook` | `worker.go:14` | 仅 `bg.SpawnLoop`（`worker.go:83`） |
| `domains/promptinjection` | `error_analysis_worker.go:23` | 仅 `bg.SpawnLoop`（`error_analysis_worker.go:68`） |

业务域（domains）依赖后台任务层（bg）——**层次倒置**。

**传递链**：`domains/{errorplaybook,promptinjection}` → `bg` → `admin/distlock` ⇒ `domains` 的依赖树中出现 `admin` 包（`go list -deps ./domains/...` 命中）。

### 🔴 发现 2：`admin/distlock` 目录位置错配

`admin/distlock` 是**零业务依赖的纯基础设施**：import 仅 `context`/`crypto/rand`/`encoding/hex`/`errors`/`fmt`/`prometheus`/`go-redis`/`log/slog`/`strings`/`sync`/`sync/atomic`/`time`。

但它被跨层依赖：真正 import 它的包 = `admin`（同层）、`bg`（跨层）、`cmd/gateway`（最上层，合法）。23 个文件提及，层分布 bg 13 / admin 5 / internal 4（均为注释）/ cmd 1。

`internal/` 已是基础设施归属地（`internal/redis`、`internal/dbx`、`internal/jsoncol`），`admin/distlock` 放在 `admin/` 下属命名错配。

### 为什么没有立刻修

**`bg/spawn.go` 无法单独下沉**：它引用同包 `BaseWorker` 符号（`NewBaseWorker` / `Start` / `StartDoneChan` / `StartWG`），而 `SpawnLoop` 族有 **36 处调用跨 5 层**（domains 11 / cmd 9 / bg 7 / admin 7 / storage 2）——下沉涉及模块边界决策，不是纯目录搬迁。

### 三个方案（待 owner 裁决）

| 方案 | 内容 | 调用点改动 | 成本 |
|---|---|---|---|
| **A** | 新建 `internal/bgspawn`（含 spawn.go + BaseWorker + Prometheus 指标），`bg` 包 re-export 转发 | domains 11 处改 import | 中；零逻辑变更 |
| **B** | 仅下沉 `spawn.go`，BaseWorker 留 bg，spawn 经接口回调 | 需重构 spawn↔BaseWorker 耦合 | 中高；有重构风险 |
| **C** | 保持现状，文档登记分层例外 | 0 | 0；但倒置持续 |

**方案 A 价值最高**：`bg` 包保留 re-export 使 bg/admin/cmd/storage 的 25 处调用点零改动，只改 domains 11 处，且完全消除 `domains → bg` 倒置。

**待确认项 #9**：是否实施方案 A（含 BaseWorker 下沉到 `internal/bgspawn`）。

---

## main.go 拆分收益递减判定（2026-12-04 07:2x）

**结论**：main.go 物理提取已进入收益递减区，剩余大段落不适合按现有模式继续提取。

### 候选段落评估：质量画像 API 段（8048–8538，490 行）

这是 Phase 5 策略评估时列的「第一档（相对独立）」候选，本轮实测**否定**了当时的判断。

**依赖全部可用具体类型表达**（符合可提取判据）：`toolRegistry *registry.ToolRegistry`、`adminHandler *admin.Handler`、`compareAPI *admin.SessionCompareAPI`，`profileUpdater`/`wrapAdmin` 已在 Phase 4 的 `adminAPIsResult` 中。

**但参数/返回值规模超出可读性阈值**：

| 项 | 数量 | 明细 |
|---|---|---|
| 参数 | **9** | `mux` / `dbConn` / `cfg` / `adminHandler` / `wrapAdmin` / `wrapSessionAnalytics` / `toolRegistry` / `profileUpdater` / `redisClientForCache` |
| 返回值 | **4** | `anomalyHarvester` / `integrityDriftWorker` / `integrityHarvester` / `integrityProbePlanner`（段后各 2 处引用） |

（`compareAPI`、`pluginRegistry` 段后零引用可内部化；`approvalConfigHandler`、`dingRedisClient` 声明在段内）

**判定**：一个 9 参数 + 4 返回值的 helper 函数，可读性**不优于**带段落注释的 490 行内联（段内有 30+ 条子集群注释天然分段）。提取它等于用「一个长签名」换「行数减少」，属「为减少代码行数牺牲可读性」——**不做**。

**段落名不副实**：标题「质量画像 API」下实际混合了 Tool Policy / Usage Stats / Session Compare & Handoff / Session Export / Session Analytics / Cache Metrics / Session Archive / Compression Preview / Sessions V2 / Agent Registry / Probe Health Dashboard 等 10+ 个独立 API 集群，真正的质量画像只有 10 行（8049–8058）。按子集群拆则每笔收益仅 10–140 行，且仍共享 `dbConn`/`adminHandler`/`wrapAdmin` 参数。

### 分层结论

| 段落 | 行数 | 状态 |
|---|---|---|
| Phase 1–4（配置/License/鉴权/运维平台/Admin API） | −1,073 | ✅ 已提取（依赖清晰） |
| Phase 5 R1–R5（http.Server / dispatch pipeline / pprof / 质量 worker / mDNS） | −154 | ✅ 已提取（独立小块） |
| **Background Services** | 2,782 | ❌ 高耦合（变量开头声明、初始化分散全段） |
| **质量画像 API 段** | 490 | ❌ 9 参数 + 4 返回值（本文） |
| Routing executor | 954 | 未评估 |
| Admin API | 782 | 部分已由 Phase 4 覆盖 |

**main() 现状 9,029 行**。继续物理提取的边际收益已低于其验证成本（490 行逐行零逻辑变更比对）。

**若要继续推进 main()**，需要的是**架构级决策**（如何重构依赖注入以降低段内耦合），而非物理提取——这超出「零逻辑变更物理重构」的安全边界，属 owner 裁决范围。

**待确认项 #10**：是否启动 main() 依赖注入重构（把 9 个散落参数收敛为结构化的 deps 对象），以解锁剩余 ~3,300 行可提取面。

---

## 🔴 depguard 架构护栏有效性核实（2026-12-04 07:4x）

**背景**：`.golangci.yml` 启用 depguard「依赖方向强制（架构护栏）」。按「守卫必须能红」判据逐条核实。

### 4 条规则的实测覆盖与有效性

| 规则 | files（受限方） | deny（禁止依赖） | 判定 |
|---|---|---|---|
| 1 `domain-zero-deps` | `domain/*.go` = **29 文件** | `.../domain` ✅ 存在 | ⚠️ 语义写反 + 覆盖 29/2,687 |
| 2 `platform-no-app` | db 115 / auth **❌** / pool 7 / secret 7 | routing **❌** / maas ✅ / admin ✅ / cmd ✅ | ⚠️ 两个 glob 目标不存在 |
| 3 `no-circular` | `$all` | `relay` **❌ 目录不存在** | ❌ **永远不可能触发** |
| 4 `cqrs-separation` | `**/control/**` = **2 文件** | `query` ✅ | ⚠️ 覆盖率 2 文件 |

### 规则 1 的语义写反（明确缺陷）

```yaml
domain-zero-deps:
  files: ["domain/*.go"]        # 受限方 = domain 自身
  deny:
    - pkg: ".../domain"          # 禁止依赖 = domain 自身
      desc: "domain/ 是叶子包，不应被业务包依赖（只能依赖接口）"
```

`files` × `deny` 实际表达的是「**domain 不能依赖 domain**」——自指，而 Go 编译器本就禁止包自引用，**该规则永不触发**。

`desc` 描述的意图（「domain 不应被**业务包**依赖」）需要的是 `files: 全部其他包` + `deny: domain`——**files 与 deny 的角色写反了**。

### 规则 3 是死规则

`no-circular` 名为「禁止循环依赖关键路径」，实际 `deny` 一个**已不存在**的 `relay` 目录（`ls relay` = 不存在）⇒ **永远不会红**。真正的循环依赖 Go 编译器已禁止，depguard 也无循环检测能力——**名不副实**。

### 豁免面

全仓 **504 处 `nolint:depguard`**：domains 334 / cmd 138 / admin 21 / bg 8 / upstream 1 / db 1 / credentialfpslot 1。

### CI 实际策略：ratchet（不是全量门）

`.github/workflows/sessionforensics-ci.yml:172-222`：

- 「The repo carries ~224+ legacy lint findings, so a plain `golangci-lint run` is **permanently red and gates nothing**」
- 用 `--new-from-rev=<base>`：只对**推送提交引入的新问题**失败，历史存量 ratchets down
- 记录了已修复缺陷：原 `golangci-lint-action@v6` + `version: v2.0` ⇒ v6 不支持 v2 ⇒ **lint 一次都没真正执行过，已坏 4.5 个月**（`ab04481629` 出生即坏），2026-11-30 双周审计轮 A2 升 v7 修复

### 可执行建议（因 ratchet 模式而安全）

**关键洞察**：CI 用 ratchet ⇒ **扩大 depguard 覆盖范围不会立刻红**（只拦新增违规），历史存量由 ratchet 逐步清理。

| 动作 | 风险 | 价值 |
|---|---|---|
| 规则 1 修正为 `files: ["**/*.go"]` + `deny: domain`（或按真实意图扩展到 `domains/`） | 低（ratchet 只拦新增） | 恢复意图，覆盖 2,687 文件而非 29 |
| 规则 3 删除或改名为「禁止引用废弃 relay 包」 | 极低（从未生效） | 消除「名不副实的死规则」 |
| 规则 2 移除不存在的 `**/auth/**` glob 与 `routing` deny 项 | 极低 | 配置与现实对齐 |
| 规则 4 确认 `control/`（2 文件）是否应扩到更多 CQRS 边界 | 需决策 | 待评估 |

**未单方面修改**：规则 1 的真实意图（`domain/` vs `domains/`、叶子包定义）需 owner 确认后再改；规则 3/2 的清理虽安全，但属他人维护的配置文件，且 CI 正在用 ratchet 治理。

**待确认项 #11**：是否修正 depguard 规则 1 的 files/deny 角色颠倒，并扩展覆盖到 `domains/`。

---

## 错误处理与重试机制扫描（2026-12-04 08:0x）

### 错误信封格式全景：语义家族，不应强制统一

| 位置 | 格式 | 受众 |
|---|---|---|
| `domains/streaming` / `domains/session` | `{"error":{"message","type","code","request_id"}}` | 客户端 API（OpenAI 兼容） |
| `admin/handler.go` `writeError` | `{"error":{"detail":msg}}` | 管理 API |
| `admin/handler.go` `writeErrorWithCode` | `{"error":{"code","detail"}}` | 管理 API（V3.2 契约） |
| `admin/dashboardapi` `writeErrorJSON` | `{"error":{"code","message","details"}}` | dashboard API |
| `maas/billing` `WriteErrorResponse` | `{"error":"message"}`（**字符串**） | 计费 API |
| `internal/jsonbody` `WriteErrorWithCode` | `{"error":{"code",...}}` | 请求体解析 |

**不是缺陷**：`web/src/api/_core.ts:412-414` 显式兼容 3 种形状：

```ts
return (j && typeof j.error === 'string') ? j.error :
  (j && j.error && typeof j.error.message === 'string') ? j.error.message :
  (j && j.error && typeof j.error.detail === 'string') ? j.error.detail :
```

客户端 API 必须用 OpenAI 兼容格式（SDK 依赖）；管理 API 的 3 个变体是渐进增强（`detail` → `+code` → `+message+details`）；`maas/billing` 的字符串形状前端也能处理。**按 API 受众分层是有意设计**。

### `writeErrorJSON` 跨包重复：实现相同但合并收益不足

`domains/session/handler.go:364` 与 `domains/streaming/handler.go:9424`（`writeErrorJSONWithDebug`，debug=nil 时）**输出完全等价**：

- 相同 header 顺序（`Content-Type` → 条件 `X-Request-Id` → `WriteHeader`）
- 相同 4 字段信封（`message`/`type`/`code`/`request_id`）
- `map[string]string` 与 `map[string]any` 序列化结果一致

属「实现相同的重复」（三分类第一类），但合并需新建跨 domains 共享抽象，收益仅 ~17 行 ⇒ **不做**（同 `abs` 判断标准）。记录于此，若将来要统一错误信封，这是明确的合并点。

`domains/streaming` 另有 6 个变体（`WithKind` / `WithKindProto` / `WithDebugProto` / `Ctx` / `Anthropic` / `Enhanced`）——同一信封家族的渐进扩展，合理。

### 🔴 死代码：`maas/billing` 9 个零调用方导出符号

两级引用分析（跨包 `go list` + 包内单次标识符计数）后逐个人工复核，确认每个只有「注释 + 定义」两处命中，全仓（含 `_test.go`）零调用：

| 符号 | 位置 | 形态 |
|---|---|---|
| `BatchGetUsage` | `quota_manager.go:164` | 方法 |
| `CheckQuotaExceeded` | `quota_manager.go:127` | 方法 |
| `ConfigValidation` | `config.go:212` | 接口（**零实现**） |
| `GetBillingConfigRequest` | `admin_api.go:63` | 类型 |
| `GetBillingConfigResponse` | `admin_api.go:68` | 类型 |
| `GetQuotaUsageRequest` | `admin_api.go:371` | 类型 |
| `ResetHourlyStats` | `loader.go:376` | 方法 |
| `UpdateRequestStats` | `loader.go:359` | 方法 |
| `WriteErrorResponse` | `admin_api.go:700` | 函数 |

已按「旧代码不直接删除，加待删除标记」处理（`de9e5e70d5`），未删除。

**`WriteJSONResponse` 刻意未标记**：它的唯一调用方是 `WriteErrorResponse`，同为死代码；但两者都标 Deprecated 会让 `WriteErrorResponse` 调用 deprecated 标识符触发 staticcheck SA1019 **新 finding**，而 CI 用 `--new-from-rev` ratchet 只拦新增 ⇒ 会让 lint 门变红。已在注释中说明连带关系。

**排除的误报**：`metrics.go` 的 `Hel` / `Nam` 是正则把 `prometheus.CounterOpts` 的 `Help:` / `Name:` 字段误判为声明。

### 附带的 gofmt 债发现（未修，属他人改动面）

`maas/billing` 有 6 个文件在 HEAD 本就 gofmt 不净：`cache_test.go` / `loader_list_test.go` / `metrics.go` / `pay_as_you_go_engine.go` / `window_quota_metrics_test.go` / `window_quota_test.go`。本轮改动未触及这些文件，按「不单方面修改他人改动面」仅登记。

---

## 日志与可观测性扫描（2026-12-04 08:2x）

### 🟡 Prometheus 指标命名前缀碎片化

**561 个指标**，命名**风格本身完全规范**（0 个含大写/连字符/点，符合 Prometheus 约定）。

但**前缀高度碎片化**：

| 首段 | 数量 |
|---|---|
| `llmgw_` | 163 |
| `llm_gateway_` | 118 |
| `dispatch_` | 45 |
| `gateway_` | 39 |
| `mcp_` | 20 |
| `request_` | 13 |
| `omnifree_` | 12 |
| `billing_` | 12 |
| 其余 42 种首段 | 280 |

**`llmgw_` 与 `llm_gateway_` 是同一概念的两种写法**，合计 281 个（占 50.1%）。**最强证据：3 个目录内两种前缀并存**——`./metrics`（专门的指标包，28 个 `llmgw_` + 55 个 `llm_gateway_`）、`./bg`、`./domains/streaming`。

另：**543/561（96.8%）指标无 `Namespace` 字段**，仅 18 个有（orchestration 10 / llm_gateway 4 / maas 3 / gateway 1）。

**未修改**：Prometheus 指标改名是**破坏性的**——会打断所有 dashboard / alert / recording rule，且这些规则很可能在仓库外。规范做法需双写过渡期（新旧指标同时暴露）后下线旧名。属运维契约变更，需 owner 裁决。

**待确认项 #12**：是否统一指标前缀为 `llm_gateway_`（需双写过渡 + 同步仓库外 dashboard/alert）。

### ✅ 日志 API 混用基本健康

| API | 生产调用数 | 分布 |
|---|---|---|
| `slog.*` | 5,749 | 主流 |
| `fmt.Printf` | 756 | cmd 403 / scripts 88 / installer 82 / plugin-runtime 80 / tests 26 / 其余 |
| `log.Printf` | 306 | tests 108 / cmd 103 / plugin-runtime 28 / internal 22 / scripts 16 / bg 11 |

**`fmt.Printf` 的 95% 集中在 CLI 与脚本**（cmd/scripts/installer/plugin-runtime）——这些是用户界面输出，用 `fmt` 是正确的。

**服务端业务域仅 11 处 `fmt.Printf`**：`domains/freeresource` 4 / `domains/sessionsummary` 3 / `domains/session` 2 / `domains/outputcompliance` 1 / `domains/layeredsummary` 1。另有 `bg` 11 处 + `internal` 22 处 `log.Printf`。

规模小（44 处）且需逐个判断上下文（是日志还是用户输出），**未改**；若要收口，方向是把服务端这 44 处统一到 `slog`。

### 日志配置入口

`slog.SetDefault` 12 处，各服务 main 各自调用。`internal/logging` 提供统一工厂（`NewServiceLogger` / `NewServiceStderrLogger`），多数服务走它。

例外：`cmd/quality-service/main.go:157` 用自己的 `levelSplitHandler`——代码注释说明了原因（本服务需写独立 quality-service.log 且此前从未调用 SetDefault），属有意偏离。

---

## 守卫体系有效性盘点（2026-12-04 08:4x）

### ✅ 结论：internal/*guard 体系健全（与 depguard 的失效是两件事）

**22 个 `internal/*guard` 包全部登记进 GUARD_PACKAGES**，`scripts/checks/guards-sync.sh` EXIT=0（「22 个 *guard 目录与 GUARD_PACKAGES 的 30 个 internal 条目双向一致」）——「门写了没人跑」已由 guards-sync 解决。

**自测能力实证**（逐个读测试内容确认，非命名启发式）：

| 守卫 | 自测证据 |
|---|---|
| `partguard` | `scan_self_test.go`：`TestSelfTest_DetectsAndDoesNotOverreach`（正控+不过冲）/ `TestSelfTest_SQLitePathExcluded`（豁免验证）/ `TestSelfTest_MultilineSQL` / `TestSelfTest_DynamicDMLDetected` / `TestSelfTest_UnresolvedDynamicSiteIsStillVisible` / `TestSelfTest_DynamicAndLiteralDoNotDoubleCount` |
| `stopguard` | `TestScannerHasTeeth`（自检）+ `TestScannerIgnoresNonStopMethods`（负控） |
| `rowsguard` | `TestCollectSites_NotEmptyAndShapeMatchesSource`（非空转）+ `TestExemptionsStillResolve`（豁免仍有效）+ `TestHasTerminalCheck_DoesNotCrossFunctionBoundaries` |
| `testguard` | `TestIsIsolated` 12 case accept/reject 表，含 4 条「看起来像放行、实际必须拒绝」的边界 |
| `routeguard` | `TestScanContentFlagsForbiddenColumns` + `TestMigrationCoverageIsNotZero` |
| `jsonbguard` | `TestExemptEntriesStillExist`（豁免有效性） |
| `lineanchorguard` / `sqlguard` / `navcountguard` / `vitestfastguard` | 各 1–5 个 `HasTeeth` / `TestSelfTest` |

`partguard/scan_self_test.go` 头部固化了方法论，与本轮 stdlibguard 的判据一致：

> 本扫描器用 filepath.Walk **直接读磁盘**，因此 `go test -overlay` 对它无效——用 overlay 做变异验证会得到「变异后仍绿」的假结论（R77 在 metricguard 上已确认过同一件事）。故判别力必须固化成永久属性：用 t.TempDir() 造合成仓库，把每种形态都跑一遍，判据写死在测试里。
>
> 合成夹具的写法纪律：每个 case 都要有一条**反向对照**（negative control），否则「门对任何东西都绿」和「门只对正确的东西绿」在这个测试里长得一模一样。

**豁免有效性**也有成熟模式（20 个测试）：`TestExemptEntriesStillExist` / `TestExemptionsStillResolve` / `TestKnownUnregisteredExemptionsAreLive` / `TestPendingDecisionExemptionsAreLive` / `TestRevisionSequenceExemptionsHaveReasons` / `TestSQLReadGuardWhitelistCurrent` / `TestSqlWriteGuardAllowlistCurrent` / `TestAllowlistReasonsHaveJustifiedShape`，以及豁免 liveness 判据自身的自检 `TestGapExemptionJudgeHasTeeth` / `TestPdExemptionLivenessJudgeHasTeeth`。

### ⚠️ 纠正：depguard 的失效不代表守卫体系失效

上一轮发现 depguard 4 条规则多数失效（`no-circular` deny 不存在的 `relay`、`domain-zero-deps` 的 files/deny 角色写反、504 处 `nolint:depguard`）。**那是外部 linter 配置的问题，与 22 个自建 `internal/*guard` 守卫无关**——后者方法论成熟、有自测与负控。不应把 depguard 的失效推广为「本仓守卫体系失效」。

### 🔴 我的两次启发式漏判（自我纠错）

盘点方法本身出过错，记录以免重犯：

1. **第一次**按测试名关键词（`Detect|Violation|Self|Mutat|Synthetic|Negative|Inject`）→ 误判 9 个守卫「零自检信号」。实际 `stopguard` 有 `TestScannerHasTeeth`、`rowsguard` 有 `TestExemptionsStillResolve`。
2. **第二次**改用 `self_test.go` / `TestSelfTest` / `HasTeeth` / 负控关键词 → 仍漏判 `rowsguard` 与 `stdlibguard`（后者自测名为 `TestScanDetectsViolations`）。

**教训**：守卫有效性**必须逐个读测试内容判定**，命名启发式在本仓不可靠——自测命名有 `TestSelfTest_*` / `Test*HasTeeth` / `Test*_DetectsAndDoesNotOverreach` / `TestExemptionsStillResolve` 等多种风格。

### 🟡 healthstateguard 注释过时（缺陷已修复但注释仍称缺口）

`internal/healthstateguard/recovery_layer_parity_test.go` 文件头称：

> 本轮坐实的缺口（待裁决 85）：`POST /api/admin/diagnostics/routing-blocked/fix`（`admin/diagnostics_routing.go:254 handleRoutingBlockedFix`）……**没有调用 resetInMemoryNodeState** …… 批量入口是**唯一没跟上的那一个**

**实测该缺口已修复**：`admin/diagnostics_routing.go:424` 已调用 `h.resetInMemoryNodeState(ctx, cid, req.ProviderID, "", true)`；且登记表已同步——`go test ./internal/healthstateguard/` **PASS**，其中 `TestEveryRecoveryEntryIsRegistered` 输出显示 11 个已注册恢复入口**包含** `handleRoutingBlockedFix`。

守卫行为正确（登记表与代码一致），但**文件头注释描述的「待裁决 85」已过时**，会让读者误以为缺陷仍存在。未修改（属他人守卫包，且可能是刻意保留的历史记录）。

**待确认项 #13**：是否更新 `healthstateguard` 文件头注释，把「待裁决 85」标为已修复（`diagnostics_routing.go:424`）。

---

## 前端状态管理与数据流扫描（2026-12-04 08:5x）

### ✅ 整体健康

**规模**：369 个 Vue 组件 + 1,521 个 TS 文件 = **403,015 行**。

**目录按业务领域组织**（不是扁平）：`components/` 有 19 个子目录（reconciliation / ui / live-stage-tree / chat / board / shell / credential-monitor / live-topology / plugin / admin / lifecycle / detail / model / routing / turns / probe / help / analytics / session）；`views/` 有 13 个（tenant / provider-detail / bootstrap / admin / lifecycle / management / operations / data-lifecycle / ops / errors / probe / analytics）。

**状态管理职责清晰**（无第三方库，用 Vue 3 `reactive` + composables）：

| Store | 行数 | 职责 |
|---|---|---|
| `src/store.ts` | 335 | 认证 / 凭据 / locale |
| `src/composables/liveStreamStore.ts` | 2,026 | 实时流 |
| `src/composables/probeStreamStore.ts` | 225 | 探测流 |

**设计系统有护栏**：`src/design/` 9 个 token 模块（actionDensity / aiSmells / elevation / motion / primaryClarity / primaryFocus / semanticColor / spacingScale / typeScale）+ 5 个守卫测试（`baseline-ratchet` / `color-audit-scan` / `style.token-resolution` / `theme.dark-skin` / `theme.logoAssets`）。

### 🟡 唯一异味：globalThis 回调打破模块循环依赖

`store.ts` 与 `api-autoroute.ts` 互相依赖（api-autoroute 已 import store），反向用 `globalThis` 注册同步回调绕过：

- `api-autoroute.ts:59` 注册 `__llmgwRelayCacheInvalidator`
- `liveStreamStore.ts:1861` 注册 `__llmgwLiveStreamIdentityInvalidator`
- `store.ts:18,26` 在每次认证状态变更时调用

`store.ts` 头部注释说明了原因（避免模块加载期循环）。**是有意的 workaround**，但用全局变量绕过模块系统属架构异味。彻底解法（事件总线 / 依赖注入）需架构决策，未改。

### ⚠️ 我的启发式又误判一次（自我纠错）

先看 `ls web/src/components | head -30` 全是文件，据此判「205 个组件扁平堆放」。实测 `find -maxdepth 1 -type d` 显示 **19 个子目录**，按业务领域组织。

**教训**：`ls | head` 会隐藏子目录，判定目录组织必须用 `find -type d`。这与本轮守卫盘点「命名启发式不可靠」是同一类错误。

---

## 服务端非结构化日志盘点（2026-12-04 08:5x）

服务端（domains/admin/bg/internal）共 **34 处** `log.Printf` / `log.Println`：

| 位置 | 处数 | 判定 |
|---|---|---|
| `internal/logging/bleve_fanout.go` | 7 | ✅ **有意**：注释明写「logged to stderr (**NOT to slog, since slog itself is the pipeline we're protecting**)」——避免自引用递归 |
| `internal/handlers/pluginapi/example/integration.go` | 4 | 示例代码，非生产路径 |
| `internal/observability/tracer.go` | 4 | 🟡 理由**未文档化**（与 bleve_fanout 不同，注释没写为何不用 slog） |
| `bg/freequotareset/worker.go` | 5 | 无理由说明 |
| `bg/freequotacleanup/worker.go` | 6 | 无理由说明 |
| `internal/metricsstore/processor.go` | 8 | 无理由说明 |

**未改**：把 `log.Printf("[FreeQuotaReset] tenant=%s error: %v", tenant, err)` 改成 `slog.Error(..., "tenant", tenant, "error", err)` 会**改变日志格式**——若运维侧用正则提取 `[FreeQuotaReset]` 前缀或 `tenant=` 字段，改动会破坏解析。属运维契约变更。

**可做的低风险部分**：给 `internal/observability/tracer.go` 补上「为什么用 log 而非 slog」的注释（与 `bleve_fanout.go` 对齐）——消除「看起来像疏漏」的不确定性。未做（属他人改动面）。

---

## 数据结构与 ER 范式扫描（2026-12-04 09:0x）

对应 Goal 明确要求「检查所有的数据结构，在系统内部是统一的和完备的，重复的数据结构需要进行对比分析，
数据一般有基于列表的简化结构和基于详情及处理的全量结构，尽可能地进行范式优化」。

### 一、先说结论：数据层**不是**治理空白（与预期相反）

本轮原计划从零扫描 ER 范式，实测发现**两层都已有重度治理**：

| 层 | 治理设施 | 规模 |
|---|---|---|
| SQL schema | `sql/schema/` 下 **22 个守卫测试** + 4 份棘轮台账 | `baseline_drift` / `fk_target_unique_constraint_gate` / `objects_registry` / `rls_table_count` / `session_family_canonical_ddl` / `storage_reclaim_guard` / `fresh_install_column_gaps` 等 |
| Go↔TS 契约 | `internal/frontendcontractguard`（C1–C11） | `registry.go` 114KB + `goresponse.go` 65KB + `pathresolve.go` 53KB + `routes.go` 44KB |

schema 规模：`sql/objects/tables/` **287** 表 · `indexes/` 604 · `constraints/` 260 · `policies/` 119 ·
`sequences/` 281 · `functions/` 97 · `triggers/` 32 · `views/` 52。

⇒ **真正的空白不在 SQL 层，也不在 Go↔TS 边界，而在 Go 内部的结构命名与投影一致性。**

### 二、🔴 订正一处我自己的误判：`CREATE TABLE IF NOT EXISTS` 的丢列机制

`sql/schema/fresh_install_column_gaps.tsv` 登记 **20 条**「全新安装缺列」，全部标 `benign`。
台账理由写「以 CREATE TABLE ...（表已存在 ⇒ 整段是静默空操作）形状声明」。

我第一反应是「裸 `CREATE TABLE`（无 IF NOT EXISTS）」，并据此统计出 218 处裸写法——**这个归因是错的**。
实测 `sql/migrations/startup/549_goal_run_ledger.sql:5,52,75,98` 用的是 `CREATE TABLE IF NOT EXISTS`。

★ **真正机制**：`IF NOT EXISTS` 在表已存在时**整句跳过（含列清单）** ⇒ 后续往该 CREATE 语句里
新增的列**从未生效**。547 处 `IF NOT EXISTS` 本身是迁移幂等的通行写法，**不是缺陷**；
只有「表已存在且列更少」时才丢列。20 条缺列已由 `fresh_install_column_gaps_test.go` 棘轮化，
且逐条核过生产（`390_routing_audit_log` / `549_goal_run_ledger` / `434_request_stage_events_table` /
`330_usage_ledger_partition` 四个迁移、8 张表）。

⇒ **结论：无需动作**，但记下机制以免后人重复误判。

### 三、🔴 假绿 P0 安全守卫：`TestSessionList_NoURLTenantID` 守的是死文件

**事实链**（全部实测）：

1. `admin/session_list.go` 的 `SessionListAPI` 全家族**生产与测试均零调用点**：
   `NewSessionListAPI` 全仓仅自身定义（`:73`）与一行注释；`SessionListAPI` / `SessionSummary` /
   `SessionListResponse` / `SessionDetail` / `RequestLogBrief` / `HandleList` / `loadSessions` /
   `HandleDetail` / `loadSessionDetail` 全部无外部引用。
2. 该文件**唯一的活符号**是 `parseIntParam`（`:284`），被 `credential_monitor_heatmap.go:181`、
   `credential_routing_log.go:132,139,155` 生产调用。
3. 活 session list handler 是 `admin/session_state_handlers.go:51` 的 `Handler.handleListSessions`。
4. `admin/session_list_test.go:103` 的 `TestSessionList_NoURLTenantID` 是 **P0 安全回归守卫**，
   但它是**源码文本断言**：读 `session_list.go` 断言不含 `r.URL.Query().Get("tenant_id")` 且含 `EffectiveTenantID(r)`。
   ⇒ **它盯的是死文件 ⇒ 对活路径零覆盖。**

**⚠️ 活代码经核实是安全的（我一度误判为漏洞，此处订正）**：
`handleListSessions` 虽然 `:61` 读 `r.URL.Query().Get("tenant_id")`，但 `:66-68` 有
`if !IsSuperAdminOrLegacy(r) { tenantID = GetTenantID(r) }` 强制覆盖为已认证租户，
`:100` 另有逐条兜底 `if tenantID != "" && sess.TenantID != tenantID { continue }`。
⇒ 非超管无法越权读他租户会话。**无漏洞。**

⇒ **缺陷是「守卫覆盖」而非「安全」**：一道 P0 守卫恒绿但不保护任何活代码。
更糟的是它**反向**：若有人把活 handler 改成 `EffectiveTenantID(r)` 风格，这道门**不会响**。
删 `session_list.go` 死代码会让它转红——正好暴露缺口。

**修法需设计**（非机械重构）：活实现用 `GetTenantID(r)` + `IsSuperAdminOrLegacy(r)`，
与守卫断言的 `EffectiveTenantID(r)` 是**两套不同机制** ⇒ 简单改指向会立刻红。
正确做法是把它改成**行为测试**（构造非超管请求带 `?tenant_id=hacker`，断言结果只含本租户），
而非源码文本 grep。**登记为待确认项。**

### 四、`admin/session_list.go` 死代码族：删除候选（483 / 497 行）

| 符号 | 行 | 状态 |
|---|---|---|
| `SessionSummary` | 26-50 | 死（零引用） |
| `SessionListResponse` | 51-58 | 死（仅 guard 测试注释提及） |
| `SessionListAPI` / `NewSessionListAPI` | 67-76 | 死（**零调用点**） |
| `HandleList` | 78-133 | 死 |
| `buildSessionListCountSQL` / `buildSessionListRowsSQL` | 135-175 | 仅 `-tags=integration` 测试可达 |
| `loadSessions` | 177-282 | 死（仅 `HandleList` 内部） |
| **`parseIntParam`** | **284-296** | **活（3 处生产 + 1 处测试）** |
| `SessionDetail` / `RequestLogBrief` | 302-322 | 死 |
| `HandleDetail` / `loadSessionDetail` | 324-497 | 死 |

**已标 Deprecated**，但注释**低估了死透程度**：写「唯一调用方是本包测试」，
实测**连测试调用方都没有**。注释另写「删除性重构单独立项，动手前先迁移 `parseIntParam`」。

**前置条件已满足**：`formatDuration` 已被提取到 `admin/helpers.go`
（`admin/session_approval.go:393` 注释证实）⇒ `parseIntParam` 有现成去处。

**测试处置**：
- `session_list_test.go` 5 个测试中，`TestParseIntParam` / `TestFormatDuration` /
  `TestFormatDuration_Negative` / `TestSessionList_EffectiveTenantID_FromJWT` 测的是活符号 ⇒ 保留；
  `TestSessionList_NoURLTenantID` 见上（需重新设计）。
- `session_list_native_source_integration_test.go`（`//go:build integration`）守的是
  v1 `loadSessions` 的读源迁移（15,088 → 13,660 会话）⇒ **守的是死 SQL** ⇒ 随死代码一并处置。

**未执行删除**：涉及删除一道 P0 安全守卫，需先定守卫新形态（见三）。登记为待确认项。

### 五、同名 struct 跨包碰撞：量化与分类

全仓（排除 `vendor/`、`node_modules/`）**19,931** 个 `type X struct`。同名跨 ≥3 包的 Top：

```
47 Config   18 Message   16 Store/Result/Handler/Client   15 Event
14 Service  13 Registry/Options/Manager   12 Stats   11 fakeStore/cacheEntry/Candidate
 8 Policy/Decision   7 Snapshot/Session/Request/Report/PgxStore/Finding
 6 Violation/Task/SessionSummary/Plan/Metadata
 5 SessionStats/KeyInfo/Observation/Rule/Response/Metrics/Writer/Spec
```

★ **通用基础设施名不是发现**：`Config` / `Store` / `Handler` / `Client` / `Service` / `Manager` /
`Options` / `Registry` / `Result` / `Writer` / `Response` / `Metrics` / `Stats` / `Metadata` /
`Event` / `Message` / `Request` / `Task` / `Rule` / `Plan` / `Spec` —— 每包一份是 Go 惯例，
包名限定消歧（`foo.Config` vs `bar.Config`）。**不必治理。**

★ **真问题是领域实体名被复用为同一实体的不同投影且无区分限定词**：
`SessionSummary`(6) · `Session`(7) · `SessionStats`(5) · `KeyInfo`(5) · `Candidate`(11) ·
`Finding`(7) · `Violation`(6) · `Observation`(5) · `Decision`(8) · `Policy`(8) ·
`Snapshot`(7) · `Report`(7) · `PgxStore`(7)。

**`SessionSummary` 六份已逐字段核实**（**语义各不相同，是 6 个投影而非简单重复**）：

| 包 | 语义 | 字段 | json tag |
|---|---|---|---|
| `domains/intentconfig:343` | 意图分布分析 | 8 | ❌ |
| `domains/sessionsummary:89` | LLM 摘要（带 `ContentHash`/`Version`，疑似持久化正典） | 11 | ✅ |
| `domains/taskaggregator:91` | 任务聚合 SQL 扫描行（+`RequestCount`/`CostUSD`） | 8 | ❌ |
| `domains/approval:93` | 审批风险评估 | 7 | ✅ |
| `admin/session_list:26` | 管理面列表行（**已死**，见四） | 18 | ✅ |
| `domain/analysis:8` | 聚类质量分析 | 9 | ❌ |

★ **我修正自己的一个判断**：先前认为 `taskaggregator.SessionSummary` 应嵌入
`sessionsummary.SessionSummary`（前者 5 字段是后者严格子集，且其 SQL 正是从摘要表读这 5 列）。
**读完使用面后否掉**：`taskaggregator` 版本**仅包内使用**（6 处，零跨包），
`sessionsummary` 版本跨包仅 1 处（`domains/sessionforensics/summarize.go:79`）。
嵌入会 ① 引入 `taskaggregator → sessionsummary` 新依赖 ② 让 5 个字段恒为零值**误导读者**
（读者会以为 `UserIntent`/`ContentHash` 已填充）③ 打乱 SQL 位置扫描语义。
⇒ **5 个字段的投影式重复是 Go 正常惯例，不是债。** 真问题是**名字不区分**。

⇒ **命名碰撞本身不修**（6 个形状都合法，改名是跨包大范围动作，属「形式统一」，
Goal 明令禁止）。**价值在于登记**：对新人与 AI Agent，`SessionSummary` 是 1/6 概率的陷阱。

### 六、`domain/`（单数）与 `domains/`（复数）两棵并行目录树

- `domains/`：**84** 个包（2,658 文件）
- `domain/`：**29** 个文件，仅 2 个子包：`domain/analysis`、`domain/governance`

与此前 depguard 发现吻合：`.golangci.yml` 的 `domain-zero-deps` 规则 files/deny 角色写反，
**只覆盖 `domain/` 29 文件而非 `domains/` 2,658**。⇒ 两棵树并存是护栏失效的**根因之一**。
**未动**（合并目录树属「无价值的目录搬迁」风险区 + 他人改动面）。

### 七、本轮新增待确认项（累计 13 → 16）

14. **`admin/session_list.go` 死代码族删除**（483/497 行，零调用点已证）——
    前置：`parseIntParam` 迁至 `admin/helpers.go`（`formatDuration` 已有先例）；
    连带处置 `session_list_native_source_integration_test.go`（守死 SQL）。
15. **`TestSessionList_NoURLTenantID` 改为行为测试**——当前源码文本断言盯死文件，
    对活 handler 零覆盖（假绿）。活代码经核实**安全**（`IsSuperAdminOrLegacy` 强制覆盖 +
    逐条兜底过滤），故这是覆盖缺陷而非安全漏洞。改法需设计：断言「非超管带
    `?tenant_id=hacker` 只拿到本租户」的行为，而非 grep 源码。
16. **领域实体名碰撞登记**（`SessionSummary` 6 / `Session` 7 / `Candidate` 11 / `Decision` 8 等）——
    各形状均合法，**不建议改名**；若要治理，正确方向是给投影加限定词
    （如 `IntentDistributionSummary` / `ApprovalRiskSummary`），属跨包大范围动作。

---

## 数据结构扫描（续）：投影族实测 + 订正（2026-12-04 09:2x）

本节**订正**上一节三处判断，并补两个并行探索任务的实测结论。

### 一、订正上一节的三处判断

| 上一节说法 | 实测 | 证据 |
|---|---|---|
| `domains/sessionsummary.SessionSummary` 疑似持久化正典 | ❌ **它只是写侧 DTO**。`ContentHash`/`Version` **不落库**（`summarystore.Summary` 字段表 `summarizer.go:799-810` 不含二者；`summary_version` 由 SQL 侧 `COALESCE(...)+1` 自增 `store.go:198`）⇒ **`session_summaries` 的权威模型是 `internal/summarystore`** | 探索任务实测 |
| `domain/analysis.SessionSummary` 是「聚类质量分析」活投影 | ❌ **零引用**（`grep -w SessionSummary domain/` 仅命中自身定义 `summary.go:5,8`）。但 **`domain/analysis` 包本身是活的**（30+ importer）⇒ 死的是包内一个 struct，不是包 | 本轮实测 |
| `domains/taskaggregator` 重复 5 字段属正常投影 | ✅ 重复无害，但**更关键的事实是它是孤儿包**：`NewTaskAggregator` 零调用点，**零外部 import**（唯一提及是 `admin/canonical_read_points_registry_test.go:867` 的**字符串字面量**）⇒ 删除需同步该守卫台账 | 本轮实测 |

另：`domains/intentconfig` 的 `NewAnalyzer` 仅 `examples/intent_analysis_demo/main.go:46` + 测试调用 ⇒ **非网关生产路径**。

### 二、🔴 `domain/` 与 `domains/` 不是「两棵平行的树」，是「零依赖内核 + 业务树」

上一节把它记为「两棵并行目录树」——**这个描述不准**。实测：

```
domain/analysis    本仓依赖 = 0（第三方 import 2 个）
domain/governance  本仓依赖 = 0（第三方 import 1 个）
```

`domain/governance/state.go:3` 自述「本包只放决策对象、状态机、工具执行计划等；与 `domain/analysis`
同样无外部依赖」——**该意图成立**。

而 `domains/`（84 包）经 **30+ 处 import** 依赖这两个内核包，**每处都带**
`//nolint:depguard // historical violation, B1 routing.go CQRS will fix`。

⇒ 架构是**有意**的（内核零依赖 + 业务树依赖内核），**问题在两处**：
1. **命名**：`domain` 与 `domains` 只差一个字母，对新人与 AI Agent 是陷阱。
2. **护栏失效**（见下）。

### 三、🔴 订正 depguard 规则 1 的失效原因（上一节记为「files/deny 角色写反」，不够准）

`.golangci.yml` 规则 1 原文：

```yaml
domain-zero-deps:
  files: ["domain/*.go"]                          # ① 作用域错
  deny:  [{pkg: "github.com/kaixuan/llm-gateway-go/domain"}]   # ② 路径错
```

**两条独立原因导致该规则永不触发**：

1. **files 作用域错**：`files` 指向**叶子包自身**而非业务包。且 `domain/*.go` 的单 `*` **不跨 `/`**，
   匹配不到 `domain/analysis/*.go` / `domain/governance/*.go`——而真实被 import 的正是这两个子包。
2. **deny 路径错**：deny 的是**裸 `domain` 包**，而全仓无人 import 裸 `domain`
   （真实 import 是 `domain/analysis` 与 `domain/governance`）。

★ **推论（重要）**：那 30+ 处 `//nolint:depguard // historical violation, B1 routing.go CQRS will fix`
**是装饰性的——它们压制的是一条根本不会响的规则**。注释声称的「historical violation」在当前配置下
**无法被检出**。同规则族的 `no-circular` deny 不存在的 `relay` 包，同样永不触发。

⇒ 修法（未做，属配置改动面 + 需确认 B1 是否已落地）：`files` 改为 `domains/**/*.go` 等业务包，
`deny.pkg` 改为 `.../domain/analysis` 与 `.../domain/governance`（或用前缀匹配）。
**登记为待确认项 17。**

### 四、会话域：不存在单一「列表/详情」对

**4 个活列表端点 + 4 个活详情端点，跨 3 套主键语义**（`session_key` / `gw_session_id` / `session_id`）：

| 结构 | 端点 | 主键 |
|---|---|---|
| `sessionListItem`（`session_state_handlers.go:14`） | `/api/admin/sessions` | `session.Session` |
| `sessionDetailResponse`（`:45`） | `/api/admin/sessions/{id}` | 同上 |
| `sessionforensics.SessionAudit`（`types.go:141`） | `/api/admin/sessions/list` | `gw_session_id` |
| `SessionV2`（`session_detail_v2.go:77`） | `/api/admin/sessions/detail` | `session_id` |
| `SessionManagementItem`（`session_management_api.go:28`） | `/api/sessions/list` | `session_key` |
| `SessionDetailResponse`（`:60`） | `/api/sessions/detail/{key}` | `session_key` |
| `AnalyticsSessionDetail`（`session_analytics_handler.go:112`） | `/session-analytics/<id>` **与** `/session-analytics/<id>/panorama` | `gw_session_id` |

**🔴 V2 对（`/sessions/list` ↔ `/sessions/detail`）不自洽**：

- ★ **同名 `session_id` 分属两个 ID 空间**：列表的实为 `_request_logs.gw_session_id`
  （`session_list_v2.go:166-174` 自述），详情的是 `public.sessions.session_id`
  （`session_detail_v2.go:301-303,372-374`）。**仅靠 `id_kind` 字段区分**（`"gw_session_id"` / `"session_id"`）。
- **列表独有 9 个详情拿不到的字段**：`has_compression` `has_session_id` `missing_session_ids`
  `has_title` `has_summary` `models_used` `earliest_at` `latest_at` `audit_at`
- **同一响应内两个 `total_turns`**：`session.total_turns`（`session_detail_v2.go:88`）与顶层分页 `total_turns`（`:308`）
- 同语义异名**且异类型**：列表 `earliest_at`/`latest_at` 为 `string`（`types.go:154-155`）vs
  详情 `created_at`/`updated_at` 为 `time.Time`（`:84-85`）
- 同语义异名：列表 `total_prompt_tokens`+`total_resp_tokens` vs 详情单一 `total_tokens`
- 同名不同源：`total_cost_usd` 列表聚合 vs 详情落库列

**✅ 正面样本（应推广的范式）**：`/api/sessions/list` ↔ `/api/sessions/detail/`
**完全自洽**——详情 = `SessionManagementItem` **内嵌** + 4 个增量字段（`session_management_api.go:60-66`），
零丢失零重命名。⇒ 「详情内嵌列表项 + 增量」是本仓已存在且正确的列表/详情范式。

**未核实**：C 对（`/api/admin/sessions` ↔ `/api/admin/sessions/{id}`）的字段差异
（未读 `domains/session.Session` / `SessionStats`）；`health_score`/`health_grade`/`outcome`
（`session_state_handlers.go:35-37`）能否从详情 `stats` 拿到。

### 五、🔴 `Candidate`：同一概念缺共享类型（本轮最硬的 ER 归一发现）

**6 份路由候选投影，凭据标识用了 3 种类型 + 1 个不同字段名**（本轮逐行实测）：

| 位置 | 凭据标识 |
|---|---|
| `domains/routing/types.go:20` | `CredentialID string` |
| `domains/autocombo/types.go:64` | `CredentialID int64` |
| `domains/ursm/v2/index/index.go:19` | `CredentialID int` |
| `provider/client.go:109` | `CredentialID int`（+`ProviderID int`） |
| `autoroute/scoring.go:18` | `CredentialID int64` |
| `domain/credroute.go:16` | **`KeyID int`**（字段名都不同） |

字段数跨 **3 → 59**。另 5 份 `Candidate` 是异概念（摘要选模型 / 完整性校验记录 / 改写目标 / 价格行 /
`request_context` 死代码）。

⇒ **这不是命名问题，是同一实体（credential）缺一个 canonical ID 类型**。
`string` 与 `int` 之间必然存在转换点——**每一处都是潜在的 `strconv` 转换缺陷位**。
属「数据结构在系统内部不统一」的直接证据。**登记为待确认项 18**（统一需跨 6 包改类型，
且要确认 DB 侧 `credentials.id` 的真实类型）。

### 六、`KeyInfo`：5 份全是「已验证 API key 身份」，其中 3 份注释自承同源

| 位置 | 字段数 | ID 类型 | 备注 |
|---|---|---|---|
| `domains/session/handler.go:23` | 2 | `ID int` | `KeyVerifier` 返回值 |
| `domains/hostedtask/handler.go:34` | 2 | `ID int64` | 注释自承「与 domains/session 的抽象同形」 |
| `domains/authentication/verifier.go:84` | 20 | — | 完整 `api_keys` 记录 |
| `domains/attachments/auth.go:56` | 5 | — | 注释自承「authentication.KeyInfo 的最小化版本」 |
| `domains/streaming/state/request_context.go:10` | 3 | `ID string` | 注释自承「resolved identity of the API key that will be billed」；**死代码** |

★ **ID 类型分裂成 `int` / `int64` / `string` 三种**，字段数 2→20，
且**三份的代码注释自己承认同源**——「同形」「最小化版本」「will be billed」。

### 七、命名碰撞分类结论（12 个领域名，90 份定义逐字段读）

| 名字 | 份数 | 分类 | 判定 |
|---|---|---|---|
| `KeyInfo` | 5 | **A 真碰撞** | 全为「已验证 key 身份」，3 份注释自承同源，ID 类型 3 种 |
| `Candidate` | 11 | **A 真碰撞** | 7 份路由投影，凭据标识 3 类型 + 1 改名，字段 3→59 |
| `Decision` | 8 | **A 真碰撞** | 3 份路由决策投影（5/32/7 字段），另 5 份异概念 |
| `Session` | 7 | **A（弱）** | `domains/session`(35) vs `storage`(6) 同实体两层，键名 `SessionID` vs `ID`；lite/full 运行期互斥（**推断未验**） |
| `SessionStats` | 5 | B 名过泛 | token/成本账、idle 检测、压缩节省、会话计数×2 |
| `Finding` | 7 | B | 6 份是 `internal/*guard` 各写各的扫描结果 |
| `Violation` | 6 | B | 同上；其中 `frontendrequestguard:82` 与 `frontendinflightguard:64` **逐字同形**（`{Target, Reason}`） |
| `Observation` | 5 | B | 价格观测 / 节点健康 / dispatch 事件 / 安全威胁 / socket 计时 |
| `Policy` | 8 | B | 输出合规(51) / 凭据配额 / 压缩序 / 注入检测(27) / 路由覆盖 / armor / 重试 / smartretry |
| `Snapshot` | 7 | B | 日报行 / 状态机 / 清洗规则版本 / 路由经济窗口 / 关停计数 / trace / durable 任务体 |
| `Report` | 7 | B | 前缀稳定性 / bench 窗口 / 对账 / 迁移预检 / param 守卫 / 上下文裁剪 / 实验跑批 |
| `PgxStore` | 7 | **C 非问题** | 7 个**不同实体**各自的 pgx 存储，形状全一致（1 字段 `*pgxpool.Pool`），6/7 构造器签名逐字相同 |

⇒ **A 类 4 个 / B 类 7 个 / C 类 1 个**。`PgxStore` 虽非碰撞，但 6/7 构造器逐字相同——
是否抽泛型 helper **未做**（判断：Go 泛型包装单字段属过度抽象，收益不足）。

### 八、🔴 订正探索任务一处结论：`request_context.go` 是**部分**死代码

探索任务称 `KeyInfo`/`Candidate`/`Policy` 三份全死——**`Policy` 部分是错的**。实测：

| 符号 | 外部调用 | 状态 |
|---|---|---|
| `SetKeyInfo` / `KeyInfo()` | 0 / 0 | ✅ 死 |
| `SetCandidates` / `Candidates()` | 0 / 0 | ✅ 死 |
| **`SetPolicy` / `Policy()`** | **4 / 1** | ❌ **活** |

⇒ `domains/streaming/state/request_context.go`（`KeyInfo` + `Candidate` 两个 struct 及其
存取器）可删，`Policy` 必须保留。**登记为待确认项 19。**

### 九、待确认项累计 16 → 19

17. **修 depguard 规则 1 的 files/deny**（两条独立原因导致永不触发，见三）——
    需先确认「B1 routing.go CQRS」是否已落地，否则改完会一次性放出 30+ 真实违反。
18. **`Candidate` 凭据标识统一**（`string`/`int`/`int64`/`KeyID` 四种表示）——
    需先确认 DB 侧 `credentials.id` 真实类型；跨 6 包改类型，属破坏性迁移。
19. **`domains/streaming/state/request_context.go` 删 `KeyInfo`+`Candidate`**
    （零调用点已证；`Policy` 保留）。同批可议 `domains/taskaggregator` 孤儿包
    （零外部 import，但需同步 `admin/canonical_read_points_registry_test.go:867` 台账）。

---

## 配置与环境变量扫描（2026-12-04 09:4x）

补齐 12 治理维度中此前只有零散发现（`envOr` 分歧）的一维。

### 一、规模与读取写法

**691 个唯一环境变量名 / 1,020 个 `os.Getenv` 调用点**（排除 vendor 与 `_test.go`）。

| 读取写法 | 处数 |
|---|---|
| `os.Getenv` | 1,020 |
| `getEnv`（各包私有 helper） | 186 |
| `envOr` | 46 |
| **`os.LookupEnv`** | **11** |

★ `os.Getenv` 无法区分「未设置」与「设为空串」，`LookupEnv` 才能。1020 : 11 的比例说明
**本仓几乎不使用「未设置 vs 空」语义**。是否有害取决于是否存在「显式置空应不同于未设置」的分支——
**未逐个判定**（需读 1020 个调用点的分支条件，收益不确定）。

### 二、🔴 规范前缀未统一：至少 6 种写法并存

`config.example.yaml` 声明约定：「provide all secrets through `LLM_GATEWAY_*` environment
variables」。实测服从度：

| 前缀 | 变量数 | 占比 |
|---|---|---|
| `LLM_GATEWAY_` | 360 | 52.1% |
| **其余 331 个不服从** | 331 | **47.9%** |

不服从者含 `TEST_`(27) `URSM_`(22) `LICENSE_`(12) `SANITIZE_`(11) `CASDOOR_`(9) `AUTO_`(8) `OPS_`(7) 等，
以及两个**近义变体**：`GATEWAY_`(8) 与 `LLMGW_`(5)。另有 19 个无下划线的单词名。

★ **这是一个跨切面问题**，与此前轮次的两处发现合流：

| 载体 | 前缀写法 |
|---|---|
| 环境变量 | `LLM_GATEWAY_`（360）/ `GATEWAY_`（8）/ `LLMGW_`（5） |
| Prometheus 指标 | `llmgw_`（163）vs `llm_gateway_`（118）——3 个目录并存 |
| 缓存 key | `llmgw:monitor:tasks:{id}` |

⇒ **产品的规范前缀从未定案**。这直接损害「Single Source of Truth」：
一个新人或 Agent 无法从名字判断某个标识符属于哪个体系。

### 三、🔴 具体歧义：`GATEWAY_NODE_ID` vs `LLMGW_NODE_ID`

两个变量**都表达「本网关节点身份」**，但被不同子系统读取、只有一个有文档：

| 变量 | 读取点 | 用途 | 文档 |
|---|---|---|---|
| `GATEWAY_NODE_ID` | `cmd/gateway/main.go:3979`、`internal/metricsstore/processor.go:32` | 指标/日志标签 `gateway_node` | **全仓零文档** |
| `LLMGW_NODE_ID` | `admin/mobile_node.go:90`、`admin/mobile_node_netbird.go:143` | 移动节点 NetBird 策略身份，**必填**（缺失即 `errors.New`） | `docs/mobile-node-access.md:15,38` |

⇒ **静默分叉**：运维照文档设 `LLMGW_NODE_ID`，指标里的 `gateway_node` 仍为空，
且**没有任何报错**——因为读它的那一侧不校验。属低严重度但真实的运维陷阱。

### 四、🔴 文档覆盖缺口：205 / 691（29.7%）

**扫描面**（两轮，第二轮放宽后）：`docs/` + `config.example.yaml` + `configs/` + `installer/`
+ `deploy/` + `Dockerfile*` + `docker-compose*.yml` + `.env*` + `*.tf`。

| 轮次 | 扫描面 | 未文档化 |
|---|---|---|
| 1 | docs/ + config.example.yaml + configs/*.sh | 244 / 691 |
| 2 | + installer/ + deploy/ + Dockerfile + compose + .env* + *.tf | **205 / 691（29.7%）** |

未文档化者前缀分布：`LLM_`(99) `TEST_`(8) `LICENSE_`(8) `CASDOOR_`(6) `GATEWAY_`(5)
`REQUEST_`(4) `K2_`(4) `URSM_`(3) `SESSION_`(3) `SANITIZE_`(3) `AUTO_`(3) `ACC_`(3)。

★ **命名约定与文档纪律无相关性**：`LLM_GATEWAY_` 遵守者中未文档化 27.5%（99/360），
与整体 29.7% 基本持平 ⇒ **服从前缀约定并未带来文档纪律**。

**口径限制（如实登记）**：本项测的是「在上述产物中零出现」，是「未文档化」的代理指标；
变量可能只在 Go 注释里说明——那种情况本方法测不到。

### 五、密钥形态变量：149 个（44 个未文档化），未发现同现泄漏

`KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|DSN|PRIVATE` 形态：**149 / 691**，其中 **44 个未文档化**。

对 `SECRET|PASSWORD|PASSWD|PRIVATE_KEY` 形态的 20 个变量做**行级**检查
（`Getenv(...)` 与 `log.`/`slog.`/`Printf`/`Sprintf`/`fmt.Sprint` 出现在同一行）：**零命中**。

★ **这是弱检测，不构成「无泄漏」证明**：变量可能先赋值给局部变量，再在别处打印。
**未做**跨语句数据流追踪。

### 六、配置目录散落：`configs/` 是大杂烩

| 路径 | 内容 | 职责 |
|---|---|---|
| `config/` | `config.go`(58KB) + `approval.yaml` + `hooks.yaml` | 主配置 |
| **`configs/`** | `env-252.sh` `env-kaixuan1.sh` `env-local.sh` `multi-db-sync.policy` `pg-sync-llm-ssot-allowlist.txt` `pg-sync-policy.conf` `prompt-optimizer.yaml` `seed/` `sensitive_patterns.yaml` `sensitive_words.json` | **大杂烩**：环境脚本 + 同步策略 + seed + 敏感词表 |
| `hotconfig/` | `hotconfig.go` + 测试 | 热加载 |
| `plugin-runtime/config` | — | 插件配置 |
| 根 `config.example.yaml` | 4.9KB | 样例 |
| `domains/intentconfig` / `examples/approvalconfig` | — | 领域/示例 |

⇒ `configs/` 混合了 4 类不相关职责。**未动**（拆分目录属「无价值的目录搬迁」风险区）。

**另**：`cmd/config-drift-plugin` 与环境变量**无关**——它是 plugin-runtime 的配置漂移补救插件
（`remediation.DriftPluginID`，处理 `invalid_config`/`unapplied_config` 两种信号）。

### 七、本轮新增待确认项（累计 19 → 21）

20. **环境变量前缀定案**——`LLM_GATEWAY_` / `GATEWAY_` / `LLMGW_` / `llmgw_` / `llm_gateway_` /
    `llmgw:` 六种写法并存。统一需双写过渡期，且与指标前缀统一（待确认项 11）**是同一决策**，
    建议合并拍板。**本次不合并项 11 与 20**——两者证据独立，保留各自条目便于追溯。
21. **`GATEWAY_NODE_ID` 与 `LLMGW_NODE_ID` 收敛**——同一概念两个变量、两个消费方、
    仅一个有文档、静默无报错。修法三选一（需拍板）：① 统一为一个变量 ② 保留两者但补文档
    说明各自用途 ③ 让 `GATEWAY_NODE_ID` 缺失时回退读 `LLMGW_NODE_ID`（消除静默分叉）。
    **推荐 ③**——零破坏性且直接消除「设了没效果且不报错」这一实际危害。

---

## 🔴 孤儿包全量扫描：38 个包 / 34,105 行零引用（2026-12-04 10:0x）

服务 Goal 的「Deletion over Accumulation」。本轮已零散发现 `domains/taskaggregator` 是孤儿，
遂做全量系统化扫描。

### 一、方法（三维度排除假阳性）

`go list ./...` 默认构建上下文**只含非测试导入**，且**只含当前平台**——直接用它判孤儿会大量误报。
本轮排除三类假阳性：

1. **测试导入**：用 `{{.Imports}} + {{.TestImports}} + {{.XTestImports}}` 三者并集
   ⇒ 把「仅被测试引用」与「真孤儿」分开。
2. **构建标签**：分别用 `-tags=integration` / `linux` / `windows` / `cgo` 重算
   ⇒ 本机是 darwin，**只被 `//go:build windows|linux|integration` 文件导入的包会漏**。
   实测：**tag 变化救回 0 个**（38 个在 5 种上下文里全部零引用）。
3. **独立 Go 模块**：本仓有 10 个 `go.mod`（`installer/`、`plugin-runtime/{eventbus,config,
   discovery,ipc,reconciler,supervisor}`、`tests/local/gomapper`、`scripts/injection-test`）
   ⇒ 它们对本模块的 import 不出现在 `go list ./...`。实测：**独立模块引用 0 个**。

另按设计排除：`main` 包、`tests/**` `test/**`、`*/testutil` `testdb` `testschema`、
`scripts` `tools/` `deploy/`、`*demo*` `*examples*`、`sql/**`、以及 22 个 `*guard` 包
（经 `GUARD_PACKAGES` + `guards-sync.sh` 接线，**设计上就不被生产 import**）。

**方法可靠性抽查**：`domains/tenant` / `internal/smartretry` / `internal/routemount`
各用 `grep -rl` 直查，import 文件数均为 **0**，与扫描一致。

### 二、结果：38 个包 / 生产 20,024 行 + 测试 14,081 行 / 157 个 .go 文件

占 Go 代码库（约 169 万行）约 **2%**。最大者：

| 包 | 生产行 | 测试行 | 文件 |
|---|---|---|---|
| `domains/session/preprocess` | 2,933 | 1,997 | 20 |
| `domains/nodestatecache` | 1,695 | 1,629 | 23 |
| `domains/remotecontrol` | 1,000 | 420 | 4 |
| `internal/fsstore` | 976 | 396 | 7 |
| `domains/promptinjection/enhanced` | 808 | 295 | 2 |
| `adapter/unified` | 800 | 334 | 5 |
| `domains/hooks/promptoptimization` | 789 | 587 | 6 |
| `security/multilayer` | 782 | 335 | 3 |
| `domains/credentialquota` | 782 | 223 | 8 |
| `internal/bucket/ratelimit` | 760 | 568 | 3 |
| `internal/requestarchive` | 758 | 781 | 4 |
| `domains/hooks/memoraauto` | 700 | 893 | 7 |
| `api/webhooks` | 687 | 944 | 5 |

完整 38 个：`adapter/unified` `admin/logsearch` `api/webhooks` `db/dbxmanifest`
`domains/{cachemetrics,credentialquota,hooks/intentanalysis,hooks/memoraauto,
hooks/promptoptimization,layeredsummary,nodestatecache,orchestration/observ,
promptinjection/enhanced,remotecontrol,session/preprocess,sessiondedup,
streaming/executors/webcookie,summary,taskaggregator,tenant,ursm/v2/index,
ursm/v2/integration}` `internal/{agent/wsclient,bucket/ratelimit,capabilitygate,
capabilityscore,ctxpool,errdiscard,fsstore,modelattribution,orchestration,probe,
requestarchive,rewrite,routemount,smartretry}` `pool/scheduler` `security/multilayer`

### 三、★ 关键判别：不是全部废弃——10 个在活跃开发

**「零引用」≠「死」**。按最后提交时间拆分（今天 2026-12-04）：

**活跃（近 3 周内，10 个）——不应删除**：

| 包 | 最后提交 | 首次加入 | 判读 |
|---|---|---|---|
| `security/multilayer` | **2026-12-04** | 2026-09-03 | 今天还在改 |
| `internal/probe` | **2026-12-04** | 2026-09-03 | 今天还在改 |
| `internal/modelattribution` | 2026-12-01 | 2026-11-24 | |
| `admin/logsearch` | 2026-11-30 | **2026-11-30** | ★ **新增当天即最后修改**＝已写未接线 |
| `internal/capabilitygate` | 2026-11-25 | **2026-11-25** | ★ **同上** |
| `domains/taskaggregator` | 2026-11-22 | 2026-11-21 | |
| `domains/sessiondedup` | 2026-11-22 | 2026-11-21 | |
| `domains/layeredsummary` | 2026-11-22 | 2026-11-21 | |
| `internal/bucket/ratelimit` | 2026-11-12 | 2026-11-11 | |
| `internal/errdiscard` | 2026-11-12 | 2026-10-01 | 另属 GUARD_PACKAGES，见四 |

**停滞（≥6 周，最早 2026-07-02，28 个）**：`internal/rewrite`(10-24) `internal/routemount`(10-21)
`internal/fsstore`(10-14) `domains/nodestatecache`(10-14) `domains/hooks/promptoptimization`(10-05)
`domains/credentialquota`(09-24) `internal/ctxpool`(09-23) `domains/session/preprocess`(09-10)
`internal/smartretry`(09-04) `domains/tenant`(09-04) `adapter/unified`(08-31)
`internal/requestarchive`(08-27) `db/dbxmanifest`(08-27) `api/webhooks`(08-27)
`domains/orchestration/observ`(08-23) `domains/hooks/intentanalysis`(08-22)
`domains/hooks/memoraauto`(08-22) `internal/orchestration`(08-20) `domains/ursm/v2/index`(08-18)
`domains/ursm/v2/integration`(08-17) `domains/streaming/executors/webcookie`(08-10)
`domains/cachemetrics`(08-07) `domains/summary`(07-24) `internal/agent/wsclient`(07-21)
`pool/scheduler`(07-19) `internal/capabilityscore`(07-15)
`domains/promptinjection/enhanced`(07-11) `domains/remotecontrol`(07-02)

### 四、★ 2 个孤儿同时在 `GUARD_PACKAGES` 里——需单独判定

`internal/errdiscard`（3 测试）与 `internal/rewrite`（9 测试）在 `Makefile:268` 的
`GUARD_PACKAGES` 中 ⇒ `make guards` 会跑它们的契约门，但**生产零 importer**。

两种可能，**本轮未能判定**：
- (a) 设计上由 `make guards` 调用的**扫描器**（如 `internal/sqlguard` 那样扫别的包）——零 importer 属正常；
- (b) **被测试养活的死代码**——契约门测的是包自身，而无人用它。

`Makefile:143-147` 注释记载这两个包属「2026-10-24 magpie 对齐轮补登记」，当时发现
「这五个包的契约门**原先一个都不在表里** ⇒ CI 的 `make guards` 从不执行它们 ⇒『门是绿的』在 CI 上是空转」。
⇒ 它们是**被补登记进守卫体系**的，但补登记不等于有生产消费方。

### 五、删除前还需注意的两类引用

1. **`docs/audit/evidence/**` 大量提及**（`all-go-tests.txt`、`default-final.txt` 等）——
   是历史审计证据（测试输出清单），**非活注册表，不阻塞删除**。按既定纪律**不改他人历史审计文档**。
2. **文档提及次数**（可能是「规划中」而非废弃）：`adapter/unified` 46 篇 · `internal/orchestration` 17 ·
   `pool/scheduler` 16 · `domains/ursm/v2/index` 14 · `internal/smartretry` 13。
   ⇒ 名字像下一代实现（`unified` / `v2` / `orchestration` / `pipelinev2`）的包，
   **可能是架构演进中待接线，而非废弃**。

### 六、结论与待确认项 22

★ **本轮不删除任何包**。理由：① 10 个在活跃开发（其中 2 个今天还在改、2 个新增当天即最后修改）；
② 28 个停滞包中，多个有大量文档提及、名字像下一代实现，废弃 vs 待接线**需 owner 判读**；
③ 2 个同时是 `GUARD_PACKAGES` 成员，判定需读它们的门到底扫什么。

**登记为待确认项 22**：38 个孤儿包（34,105 行）的处置，需 owner 分三类拍板：
- A. **确认废弃** → 按「旧代码加待删除标记」先标 Deprecated，再删
- B. **待接线**（架构演进中）→ 补接线或明确记录「为何暂不接线」，避免长期零引用
- C. **GUARD_PACKAGES 的 2 个** → 先读门扫什么，判定是扫描器还是死代码

**可先做的零风险动作（未做）**：给 28 个停滞包统一加「零 importer 事实 + 最后提交日期」的
登记注释，让「废弃 vs 待接线」这个悬而未决的状态**在代码里可见**，而不是只存在于本台账。

---

## 孤儿包扫描（续）：2 个 GUARD_PACKAGES 孤儿已判定——**都不是死代码**（2026-12-04 10:2x）

上一节留了开放问题：`internal/errdiscard` 与 `internal/rewrite` 在 `GUARD_PACKAGES` 里
但生产零 importer，是「设计上由 `make guards` 调用的扫描器」还是「被测试养活的死代码」。
**定向读代码 + 提交历史 + 设计文档后，两者都不是死代码**——但理由各不相同。

### 一、`internal/errdiscard` = 扫描器 ⇒ 零 importer 属设计正常

| 证据 | 内容 |
|---|---|
| 导出符号 | `Finding` / `CheckDir(root string)` / `CheckDirCounted(root string)` |
| 形态 | **接收根目录去扫描**（不是供 import 的库） |
| 测试 | `TestCheckDir_ScansNonTrivially` / `TestCheckDir_RelativeRootIsNotSkipped` |

⇒ 与 `internal/sqlguard` 等同类：由 `make guards` 调用，**设计上就不被生产 import**。
**不是死代码。**（上一节把它列为「需单独判定」的两个之一，此处闭合。）

### 二、`internal/rewrite` = **契约先行交付** ⇒ 零 importer 是预期状态

★ 这一条**订正上一节的怀疑方向**（上一节写「(b) 被测试养活的死代码」是候选之一）——
定向核实后**该候选被排除**。

**时间线（仅 2 个提交，都在 2026-10-24）**：

| 提交 | 说明 |
|---|---|
| `b50ff59875` | `feat(magpie对齐): P1-3 预算预约-释放（**先出结论**）+ P1-4 按候选改写的**类型化契约**` |
| `355ef9a489` | `fix(门禁接线): ★「门是绿的」在 CI 上原本是空转 —— 5 个契约包没被登记` |

**设计文档明写它是接口契约，不是已接线功能**：

- `docs/research/2026-10-24-magpie-v0.1.1367-...md:555` — P1-4「按候选改写的类型化契约」：
  「把 §5.2 的 (b) 路径**定成接口**：`RewritePoint{Point, Provider, Model}` + 失败策略 + 超时
  + 只允许改目标字段（字节保真）」
- `docs/audit/2026-10-24-magpie-v0.1.1367-改造落地审计.md:680` — 「契约（`internal/rewrite`，stdlib-only）」

**且它关联一个已知未解决的 P0 级问题**：
`docs/audit-archives/2026-10/12小时内修订审计-2026-10-25-0330.md:49` — P1-3 标为
「★ **本轮最重要的一条**：现状是「**只查不占**」的 pre-flight check ⇒ **并发双花**」。

**形态佐证**：导出 `Apply(ctx, point, body, cand, specs)`——是库函数而非扫描器；
9 个测试全在测 `Apply` 行为（`TestRewriteOnlyTouchesTargetFieldBytes` /
`TestRewriteDoesNotTouchNestedSameNameField` / `TestRewriteFailureKeepsOriginalBytes` /
`TestRewriteFailClosedReturnsError`）；`grep 'rewrite\.Apply|rewrite\.Point|rewrite\.Spec'`
全仓 **0 命中**。

⇒ **结论**：`internal/rewrite` 是**有意分阶段交付的契约**——契约与门先行、接线后置。
零 importer 是**预期状态**，不是死代码。**不应删除。**

### 三、★ 方法论收获：「零 importer」判死代码前必须查契约先行

新增一条判据（此前未识别）：

> **零 importer ＋ 在 `GUARD_PACKAGES` ＋ 有设计文档定性为「契约」＝ 契约先行交付，不是死代码。**

本轮若不查这一条，会把 `internal/rewrite`（13,420 字节、9 个 CI 在跑的测试、
且关联一个未解决的并发双花 P0）误判为死代码并建议删除——**那会删掉有意分阶段的工作**。

### 四、其余 28 个停滞包：**有文档提及，但本轮未定性**

**事实**：28/28 都有非快照文档提及（排除 `docs/audit/evidence/**`）：
`adapter/unified` 45 篇 · `domains/nodestatecache` 42 · `internal/fsstore` 27 ·
`api/webhooks` 25 · `domains/tenant` 20 · `domains/session/preprocess` 19 ·
`domains/streaming/executors/webcookie` 18 · `internal/orchestration` 16 ·
`pool/scheduler` 15 · `internal/ctxpool` 14 · `domains/ursm/v2/integration` 14 ·
`db/dbxmanifest` 14 · … 最少 `internal/rewrite` 2 篇。

**★ 但「有文档提及」不足以定性**，且我尝试的判别方法**失败了**：

尝试用**文件级关键词共现**（包名所在文档是否含「契约/计划/P0/P1/待接线」vs
「死代码/废弃/零调用/孤儿」）区分「规划中」与「被判死」。**结果不可用**——
28 个包**全部同时命中两类关键词**。原因是审计文档动辄数千行、通篇包含这些词，
一个文档提一次包名、别处出现「死代码」就会双向命中。**文件级共现不是有效判别，本轮不从该方法得出任何结论。**

⇒ 正确做法是**逐包定向读文档段落**（像本节对 `internal/rewrite` 那样：读提交信息 +
读具体文档行）。28 个包 = 28 次定向阅读，**本轮未做**。

### 五、待确认项 22 更新

原表述「38 个孤儿包（34,105 行）需 owner 分三类拍板」，据本节收窄：

| 类别 | 数量 | 状态 |
|---|---|---|
| **已判定：不是死代码** | 2 | `internal/errdiscard`（扫描器）、`internal/rewrite`（契约先行）——**不删** |
| **活跃开发（近 3 周，已剔除 errdiscard）** | 9 | 含 2 个今天还在改、2 个新增当天即最后修改——**不删** |
| **停滞且未定性（已剔除 rewrite）** | **27** | 有文档提及，但需逐包定向读文档才能判「规划中 vs 废弃」——**待 owner 或后续定向核实** |

★ **2 + 9 + 27 = 38** ✓

★ **2026-12-04 订正本表的一处计数错误**：本表初版写「活跃 10 / 停滞未定性 26」并附注
「活跃数由 10 调整为 9」——**表与注自相矛盾**，且 2+9+26=37≠38，只有把 `errdiscard`
在「活跃」与「已判定」两行**重复计数**才凑得出 38。

**用命令核实后的真实构成**（`git log -1 --date=short` 逐包取最后提交，排除 5 个
「仅测试引用」的非孤儿包）：

- **活跃（最后提交 ≥ 2026-11-12）：10 个**——`security/multilayer`(12-04) `internal/probe`(12-04)
  `internal/modelattribution`(12-01) `admin/logsearch`(11-30) `internal/capabilitygate`(11-25)
  `domains/taskaggregator`(11-22) `domains/sessiondedup`(11-22) `domains/layeredsummary`(11-22)
  `internal/errdiscard`(11-12) `internal/bucket/ratelimit`(11-12)
- **停滞（< 2026-11-12）：28 个**——含 `internal/rewrite`(10-24)，最早 `domains/remotecontrol`(07-02)

⇒ 剔除已判定的 2 个后：**活跃 9 + 停滞未定性 27 = 36，加已判定 2 = 38**。

★ **教训**：本轮我先手工读日期表做分类，再手工加总——**两次手算都出了错**
（第一次漏了 3 个日期档位、第二次重复计数）。**涉及计数的结论必须用命令产出并复核**，
不能依赖对输出的人工转录。

---

## 业务逻辑与领域模型扫描（2026-12-04 10:5x）——第 12 个治理维度

补齐 12 维中最后一个未覆盖维度。入口：本会话顺带发现**同一条业务规则（租户隔离）有两套实现**，
遂量化。

### 一、🔴 租户隔离：一条关键业务规则，**至少 4 套实现**

| 实现 | 调用数 | 位置 |
|---|---|---|
| `GetTenantID(r)` + `IsSuperAdminOrLegacy(r)` | 162 + 107 | `admin/context.go:60,75` |
| `EffectiveTenantID(r)` | 21 | `admin/context.go:92` |
| `EffectiveTenantIDAll(r)` | 未测 | `admin/context.go:101` |
| **直接读 URL** `r.URL.Query().Get("tenant_id")` | **36 处生产点** | 散落各 handler |
| `GetTenantIDFromContext(ctx)` | 未测 | `domains/session/middleware.go:61` |

⇒ 同一个「本次请求属于哪个租户」的判定，有 4 套以上写法；**36 处绕过全部中央 helper**。

### 二、🔴 根因：租户隔离靠**约定**而非**构造**

`wrapAdmin` = `admin.AdminMiddleware`（`cmd/gateway/main_admin_wrappers.go:26-30`）。
**实读 `admin/auth.go` 的 `AdminMiddleware` 函数体**，它做的是：

- token 提取（Bearer header / cookie / `?token=`）
- JWT 校验（`identity.Verify` + 多签发者解析）
- 密码变更撤销（`authRevocationProbe`）
- `MustChangePassword` 强制
- **填充 `AuthContext{UserID, TenantID, Username, Role, Roles}`**

★ **它不强制租户范围**——`AuthContext` 里的 `TenantID` 只是**提供**给 handler，
**用不用、怎么用，是每个 handler 自己负责**。

⇒ 这是典型的「业务规则靠约定执行」：新增一个 handler 时，**作者必须自己记得**做租户过滤。
漏了不会编译失败、不会有测试变红、不会有 lint 报错——**只能在代码评审时靠人眼发现**。
这与 Goal 的「Enforceable Architecture」直接冲突。

### 三、已实读核实的 3 个点（含 1 个启发式假阳性）

**★ 重要：我先写的自动分类启发式（检查所在函数体内是否出现守卫函数名）产生了假阳性**，
因此**不能**用它上报漏洞。逐点实读结果：

| 位置 | 启发式判定 | **实读结论** |
|---|---|---|
| `admin/session_state_handlers.go:61` `handleListSessions` | 有 helper | ✅ **安全**：`:66-68` `if !IsSuperAdminOrLegacy(r) { tenantID = GetTenantID(r) }` 强制覆盖 + `:100` 逐条兜底过滤 |
| `admin/orgs.go:176` `listOrgs` | **★ 无可见校验** | ✅ **安全（假阳性）**：守卫在**调用方** `handleOrgs`（`orgs.go:96-99`）——`if auth := GetAuthContext(r); auth != nil && auth.Role != "super_admin" && auth.Role != "admin_key" { 403 }`。仅超管可达 |
| `admin/cache_metrics_handler.go:50` `handleSummary` | ★ 无可见校验 | ⚠️ **确证缺口**（见下） |

### 四、⚠️ 确证的一处租户隔离缺口：`/api/admin/cache-metrics/*`

**证据链**（全部实读）：

1. 路由注册：`admin/cache_metrics_handler.go:23-26` — `RegisterRoutes(mux, adminWrap)`，
   `mux.HandleFunc("/api/admin/cache-metrics/summary", adminWrap(h.handleSummary))`；
   `cmd/gateway/main.go:8281-8282` 传入 `wrapAdmin`（= `AdminMiddleware`）。
   ⇒ **唯一包装是 `AdminMiddleware`，而它只认证不授权**（见二）。
2. `handleSummary`（`:50`）函数体**无角色检查**。
3. `tenantID := r.URL.Query().Get("tenant_id")`（`:51`）——URL 直读。
4. 查询构造（`:70-79`）：`WHERE recorded_at >= $1`，**仅当 `tenantID != ""` 才追加**
   `AND tenant_id = $2`。
5. 文档注释自述 `tenant_id (optional): filter by tenant`（`:31`）。

⇒ **任何已认证用户（含 `tenant_admin`）**：
- 省略 `tenant_id` ⇒ 得到**跨全部租户**的聚合缓存指标；
- 传他租户 ID ⇒ 得到**该特定租户**的缓存指标。

**严重度评估：低**。泄露的是运维聚合指标（hits / misses / tokens_saved / hit_rate），
不含 PII、凭据或请求内容。但它是一处**真实的跨租户信息暴露**，且成因正是「租户隔离靠约定」。

**同族的 `handleTimeline`（`:170`）在启发式里同样标为「无可见校验」，本轮未实读，不做断言。**

### 五、结论

1. **架构发现（事实）**：租户隔离这一关键业务规则有 4+ 套实现、36 处绕过中央 helper，
   且**执行靠约定而非构造**——`AdminMiddleware` 只提供 `TenantID`，不强制范围。
2. **确证缺口 1 处（事实）**：`/api/admin/cache-metrics/*` 的 `handleSummary`。
3. **不能断言的部分**：启发式标出的 13 处「无可见校验」中，已实读 3 处，
   **其中 1 处是假阳性**（守卫在调用方）。⇒ 其余 10 处**需逐点实读「调用方 + 中间件」**
   才能定性，**本轮不做任何漏洞断言**。

### 六、待确认项 23

23. **租户隔离收敛为构造性约束**——把「handler 拿到的租户范围」从 handler 各自负责，
    改为由中间件注入且不可绕过（例如：非超管请求直接改写/移除 `tenant_id` 查询参数，
    或注入一个只能取本租户的 accessor）。这是**架构变更**，需拍板；
    收益是消除「新增 handler 忘记过滤 ⇒ 静默跨租户泄露」这一类缺陷的**根因**，
    而不只是修掉已发现的 1 处。
    ★ 注意与已登记的 `TestSessionList_NoURLTenantID` 假绿守卫（待确认项 15）**同源**——
    两者都是「租户隔离靠约定」的不同表现，建议**合并拍板**。
