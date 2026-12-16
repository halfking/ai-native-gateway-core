package db

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newPoolConfig(databaseURL string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	// 2026-06-26: raised from 16 → 32 to match 184 PG max_connections=1000 budget.
	// 31 PG-consumer pods × 32 = 992 connections (8 reserved for replication/stats).
	// 2026-09-18: default stays 32 for shared-PG clusters; LLM_GATEWAY_DB_MAX_CONNS
	// overrides per deployment when the PG headroom allows (e.g. single-pod local
	// dev against a dedicated PG with max_connections=1000). This is the pool the
	// full-mode gateway actually uses — StorageConfig.Full.MaxConnections only
	// governs the storage factory, which initStorageMode constructs in lite mode
	// only (see cmd/gateway/storage_mode_init.go), so it never caps this pool.
	cfg.MaxConns = poolMaxConnsFromEnv(32)
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute

	// ★★ 2026-10-29（第 ⑧ 项）：★ 重新开启 pgx 语句缓存（= 服务端预编译 = 计划缓存）。
	//
	// ★ 为什么现在可以开（★ 2026-07-15 关掉它的那个理由已不成立）：★
	//
	//	★ 2026-07-15 的事故形态是：provider_model_bindings → credential_model_bindings
	//	★ 改名之后，长连接里缓存的旧预编译语句继续引用旧名 ⇒ 「relation does not exist」。
	//	★ 那时选的解法是「关掉缓存，每次重新准备」⇒ 代价是**每请求重新规划**。
	//	★ 实测本轮本地真库（写路径的幂等探针 ExistsByKeySQL，字面量谓词）：
	//
	//		规划 38.0 ms / 执行 0.104 ms　　　← 规划是执行的 365 倍
	//		（预编译后：第 1 次规划 39.1 ms → 第 6 次起 0.004~0.015 ms）
	//
	//	★ ⇒ 写路径的真实成本在**规划期**，不在扫描 ⇒ 计划缓存是数量级收益。
	//
	// ★★ 四条安全依据（★ 逐条实测/查证，不是推断）：★★
	//
	//	① **pgx 会在任何错误上失效该语句的缓存**（vendor/.../pgx/v5/conn.go:519-528
	//	   的 defer：err != nil ⇒ sc.Invalidate(sql)）⇒ 陈旧语句**自愈**：
	//	   失败一次之后下一次重新准备 ⇒ 2026-07-15 的「一条坏语句毒死整条连接」
	//	   变成「一次请求失败」。★ 这条把「前提被破」的代价从**永久**降成**一次**。
	//	② **迁移期的 DDL 不会毒化缓存**：网关进程内的迁移链（applyMigrationsOnce）
	//	   全部是**无参** SQL ⇒ pgx 对无参语句强制走 simple protocol
	//	   （conn.go:513-515）⇒ 迁移期**从不产生预编译语句**；而 SQL 文件迁移
	//	   由安装器/部署序列执行，不在本进程内。
	//	③ **迁移结束 pool.Reset()** 丢弃全部连接（连同它们的缓存）⇒ boot 期的
	//	   任何 DDL 都不会残留到 serving 期。
	//	④ **运行期的 DDL 只动分区**（CREATE/DROP TABLE ... PARTITION OF）⇒
	//	   父表的缓存语句由 PG **自动重规划**（plan invalidation），不是报错。
	//
	// ★ 保留一个**杀开关**：LLM_GATEWAY_DB_STATEMENT_CACHE=false ⇒ 回到旧行为
	// ★ （每次重新准备）。理由：这是一处「全局行为」的改动，运维需要一条
	// ★ 不改代码就能退回去的路。
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	if statementCacheEnabledFromEnv() {
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	}

	// 2026-09-23 252 SQL 日志审计轮：迁移期 statement_timeout 钉住（D1 残余
	// 根修）。ApplyMigrations 期间置位 migrationsPinned，BeforeAcquire 给每条
	// 取出的连接抬 statement_timeout 到 5min——boot 链对 credentials /
	// _request_logs 等热表的 ALTER ... ADD COLUMN IF NOT EXISTS 即使全部列已
	// 在位也要 ACCESS EXCLUSIVE（逐列 no-op），共享库持续写流下锁等待稳定
	// 超角色级 30s 被 57014 击杀且烧点不推进（245 seq 2193-2202 十连败实证，
	// 07:23-08:16）。迁移结束 pool.Reset() 丢弃被抬连接，serving 期每条连接
	// 回到角色默认 30s（catalog 守卫族 + 本钉双保险，守卫管"能不能不跑"，
	// 钉管"跑的时候别被杀"）。
	return cfg, nil
}

func statementCacheEnabledFromEnv() bool {
	raw := strings.TrimSpace(os.Getenv("LLM_GATEWAY_DB_STATEMENT_CACHE"))
	if raw == "" {
		return true
	}
	switch strings.ToLower(raw) {
	case "false", "0", "no", "off":
		return false
	default:
		slog.Warn("postgres: invalid LLM_GATEWAY_DB_STATEMENT_CACHE, keeping default (enabled)",
			"value", raw, "default", true)
		return true
	}
}

// poolMaxConnsFromEnv 解析 LLM_GATEWAY_DB_MAX_CONNS 为 pgxpool 池上限：
// 未设置返回 def；非法值（非正整数/溢出）记 Warn 并保持 def——与

func poolMaxConnsFromEnv(def int32) int32 {
	v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_DB_MAX_CONNS"))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n <= 0 {
		slog.Warn("postgres: invalid LLM_GATEWAY_DB_MAX_CONNS, keeping default",
			"value", v, "default", def)
		return def
	}
	return int32(n)
}

// replicaCountEnv 是声明「本部署形态有几个网关副本」的环境变量。
//
// ★ 为什么需要它（★ 2026-12-16 P1-5/P1-3，★ 多副本形态）：
//
//	池子上限是**每个进程**的上限 ⇒ N 个副本 ⇒ 总占用是 N 倍 ⇒
//	PG 是**多服务共用**实例时，网关一家的总占用会随副本数线性膨胀
//	（★ 211 实测：max_connections=500、当前 135 条客户端连接；网关两实例
//	  分别占 31 与 20 条 ⇒ 合计 51 条）。
//	⇒ 副本数变多时，**必须**按副本数分摊池子上限，否则总占用会失控。
//
// ★ 口径：**每个副本的池子上限** = floor(总预算 / 副本数)。
const replicaCountEnv = "LLM_GATEWAY_REPLICA_COUNT"

// replicaCountFromEnv 解析声明的副本数。
//
// ★ 语义：**未设置 ⇒ 1**（⇒行为与今天完全一致，★ 零回归面）。
//
//	非法值（非正整数）⇒ 记 Warn 并按 1 处理（★ 不阻断启动）。
func replicaCountFromEnv() int32 {
	v := strings.TrimSpace(os.Getenv(replicaCountEnv))
	if v == "" {
		return 1
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n <= 0 {
		slog.Warn("postgres: invalid LLM_GATEWAY_REPLICA_COUNT, treating as 1",
			"value", v)
		return 1
	}
	return int32(n)
}

// poolBudgetForReplicas 把「总连接预算」按副本数分摊成**每副本**的池上限。
//
// ★ 输入：
//   - budget：网关**全部**副本合计允许占用的连接数
//   - replicas：副本数
//
// ★ 输出：每副本的池上限（≥ 1，★ 永不为 0 ⇒ 池子不会退化成"完全连不上"）。
//
// ★ 为什么 floor 而不是 ceil：
//
//	floor ⇒ N份之和 **不超过** budget（★ 预算不被超支）。
//	ceil  ⇒ 可能超预算（★ 违背「分摊」的语义）。
//
// ★ 为什么下限是 1 而不是 0：
//
//	副本数极多时 floor 会算出 0 ⇒ 池子上限 0 ⇒ 该副本**完全连不上 PG**
//	⇒ 静默变成 no-DB 模式 ⇒ 比「多占几条」危险得多 ⇒ ⇒ 下限钉 1，
//	并**显式 Warn**（提示预算/副本数配得不合理）。
func poolBudgetForReplicas(budget, replicas int32) int32 {
	if replicas <= 1 {
		return budget
	}
	if budget <= 0 {
		return 1
	}
	per := budget / replicas
	if per < 1 {
		slog.Warn("postgres: replica budget yields zero per-replica pool size; clamping to 1",
			"budget", budget, "replicas", replicas)
		return 1
	}
	return per
}

// poolCapForInstance 把池子上限收敛到【实例容量的 1/8】以内（★ 且不超过 32）。
//
// ★ 为什么（★ 211 生产读数，★ 2026-10-30）：
//
//	★ 211 的 PG 是**多服务共用**实例：max_connections=**100**，★ 实测全实例 81 条
//	★ （memora 14 / kaixuan 8 / acc_db 7 / smm 4 / shiyi 3 / redclaw 栈 / …）；
//	★ 网关一家占 **19~30 条**，★ 而**并发实测 0~1**（★ 连续 10 次采样 active ≤ 1）。
//	★ ⇒ 池子上限 32 是按【1000 槽集群 × 31 个消费方 Pod】预算的（★ 见 newPoolConfig 注释），
//	★ 落到 100 槽共享实例上 ⇒ **单家就占 19~32%**，★ 槽位被 idle 连接占着
//	★ （MaxConnIdleTime=5min ⇒ 流量一有就长到上限再慢慢回收）。
//
// ★ 规则：cap = clamp(instanceMax/8, 4, 32)
//
//	★ 100 槽 ⇒ **12**（★ 比实测并发高一个数量级 ⇒ 吞吐无虞，★ 且给其它服务让出 ~8~18 槽）
//	★ 1000 槽 ⇒ 125 ⇒ 仍被 32 封顶 ⇒ ★ **大集群行为完全不变**（★ 零回归面）。
//

func poolCapForInstance(instanceMax int32) int32 {
	const (
		absCap     int32 = 32
		minCap     int32 = 4
		shareShift       = 3 // /8
	)
	if instanceMax <= 0 {
		return absCap
	}
	cap := instanceMax >> shareShift
	if cap > absCap {
		cap = absCap
	}
	if cap < minCap {
		cap = minCap
	}
	return cap
}

// poolMaxConnsEnvExplicit 报告运维是否【显式】设了 LLM_GATEWAY_DB_MAX_CONNS。
//
// ★ 显式值优先于实例自适应（★ 运维意图高于自动推导）：★ 显式设了就**原样尊重**，

func poolMaxConnsEnvExplicit() bool {
	v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_DB_MAX_CONNS"))
	if v == "" {
		return false
	}
	n, err := strconv.ParseInt(v, 10, 32)
	return err == nil && n > 0
}

// probeInstanceMaxConnections 读实例的 max_connections。
//
// ★ 单连接、★ 有界超时（3s）、★ 失败即放弃（★ 调用方保持原池上限）。
//
// ★★ 2026-10-30 生产读数修正（★ **第一次实现是坏的**，★ 211 实测证伪）：
//
//	★ 第一版用 `Scan(&n)`（n 为 int32）⇒ ★ **探针在 211 生产上恒失败**
//	★   ⇒ 日志「probe failed, keeping pool cap pool_max_conns=32」⇒ ★ 修复**没有生效**
//	★   （★ 而 fail-open 让行为保持原样 ⇒ ★ **假绿**：★ 门绿、行为旧、且**无人发现**）。
//	★ 真因（★ 211 容器内用**同一个 DSN** 跑探针二进制实测）：
//	★   `pgx.Connect err=<nil>`（★ 连接**成功**）★ 但
//	★   `can't scan into dest[0] (col: max_connections): cannot scan text (OID 25) in text format into *int32`
//	★   ⇒ ★ **`SHOW max_connections` 返回的是 text 类型（OID 25）**，★ 不是 int4
//	★   ⇒ ★ 扫进 *int32 直接失败 ⇒ ★ 探针永远返回 false。
//	★ ⇒ 修法：★ **按 text 扫 + 自行 ParseInt**（★ 不依赖驱动对 SHOW 的类型推断）。
//
// ★★ 第二个缺陷（★ 同一轮修）：★ 第一版把探针**错误吞掉**（★ 只回 false、★ 不记 err）
//
//	★ ⇒ ★ 正是这个吞错让「探针失败」**看起来像网络问题**（★ 实际 PG 侧连一条拒绝日志都没有）
//	★ ⇒ ★ 我先怀疑了 DNS、★ 又怀疑了槽位耗尽、★ 又怀疑了 URL 里未编码的 `@`
//	★ ⇒ ★ **全是错的假设** ⇒ ★ 教训：★ **探针必须把失败原因记出来**，
//	★ 否则「探针失败」是一个**不可诊断**的读数。

func probeInstanceMaxConnections(ctx context.Context, databaseURL string) (int32, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := pgx.Connect(probeCtx, databaseURL)
	if err != nil {
		slog.Warn("postgres: instance max_connections probe: connect failed",
			"error", err)
		return 0, false
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	// ★ SHOW 的返回类型是 text（OID 25）⇒ 必须扫进 string 再自己解析。
	var raw string
	if err := conn.QueryRow(probeCtx, "SHOW max_connections").Scan(&raw); err != nil {
		slog.Warn("postgres: instance max_connections probe: query failed",
			"error", err)
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil {
		slog.Warn("postgres: instance max_connections probe: unparsable value",
			"raw", raw, "error", err)
		return 0, false
	}
	if n <= 0 {
		slog.Warn("postgres: instance max_connections probe: non-positive value",
			"raw", raw)
		return 0, false
	}
	return int32(n), true
}

// ApplyMigrations runs all idempotent schema migrations.
// Idempotent: safe to run repeatedly. Auto-called by Open() at startup.
// Also called by `gateway migrate` subcommand so launcher can run
// migrations while old version still serves traffic.
//
// 2026-08-06 retry: production PG (252) sets statement_timeout=30s and the
// shared DB is contended by a second gateway's hourly promote cron. A single
// ensure* statement can be canceled with SQLSTATE 57014 while it waits on a
// lock; treating that as fatal permanently bricks the process into
// no-DB mode ("postgres disabled") and trips deploy auto-rollback. Retrying
// once after a short backoff (bounded well under systemd TimeoutStartSec=90s:
// worst case ≈ 30s statement_timeout + 5s + 30s) lets a transient lock window
