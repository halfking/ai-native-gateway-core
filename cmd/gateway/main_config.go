// Startup configuration phase of main(), extracted from main.go.
//
// This file carries the "config load → logging init → YAML overlay →
// validation → storage mode → config store" phase that used to be inline
// in main(). It was moved as part of the P1 main.go split refactor;
// behaviour is unchanged from the original inline implementation — the
// statements below are verbatim, only grouped into functions.
//
// ★ 顺序合同（为什么是四个函数而不是一个）★：
//
//	main() 必须在 initGatewayLogging 返回之后、applyConfigOverlay 之前
//	安装 panic 兜底 defer（见 main.go 该 defer 处的注释）。defer 只覆盖
//	自己的函数 ⇒ 若把 ValidateRuntimeRole / auth fail-closed 的 panic 面
//	与 defer 一起搬进单个函数，那些 panic 将不再被持久化日志记录。
//	所以四个函数的调用顺序就是原代码的执行顺序，main() 逐个调用。
//
// All functions here are package-private; see docs/refactor-plans/main-go-split.md.
package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/domains/session"
	streaming "github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/internal/logging"
	"github.com/kaixuan/llm-gateway-go/pkg/logger"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// loadGatewayConfig runs the whole startup configuration phase in the exact
// original execution order: base config load → logging/persistent-logger
// init → panic-recovery defer → YAML overlay + validation → storage mode +
// config store. It returns everything later phases of main() consume.
//
// ★ defer 的位置就是合同 ★：defer 只覆盖自己的函数，这个兜底必须横跨
// 「持久化日志已就绪 → ValidateRuntimeRole / auth fail-closed 会 panic」
// 的整个窗口——原来它在内联块里的位置就是这个窗口的正中，搬进本函数后
// 窗口形状不变（窗口内新增的只有函数返回本身，正常路径不 panic）。
func loadGatewayConfig() (cfg *config.Config, sessionTTL time.Duration, configFile string, storageRt *storageRuntime, persistentLogger *logger.PersistentLogger, cfgStore *config.Store, persistentLogDir string) {
	cfg, sessionTTL = loadBaseConfig()
	persistentLogger = initGatewayLogging(cfg)
	// Panic 兜底必须无条件安装：后续的 cfg.ValidateRuntimeRole / auth
	// fail-closed panic 都发生在 dbConn defer 之前，若只在初始化成功分支
	// 安装，初始化失败时这些 panic 将没有持久化记录。
	defer func() {
		if r := recover(); r != nil {
			stackTrace := string(debug.Stack())
			if persistentLogger != nil {
				persistentLogger.LogPanic(fmt.Sprintf("panic recovered in main: %v", r), stackTrace)
				_ = persistentLogger.Close()
			}
			slog.Error("panic in main", "panic", r, "stack", stackTrace)
			panic(r) // re-panic after logging
		}
	}()
	configFile = applyConfigOverlay(cfg)
	storageRt, cfgStore = initStorageAndConfigStore(cfg, configFile)
	// The resource-monitor config in main() reuses the same log directory.
	persistentLogDir = os.Getenv("LLM_GATEWAY_PERSISTENT_LOG_DIR")
	if persistentLogDir == "" {
		persistentLogDir = "./logs"
	}
	return cfg, sessionTTL, configFile, storageRt, persistentLogger, cfgStore, persistentLogDir
}

// loadBaseConfig loads the process configuration and normalizes the knobs
// that must be settled before anything else reads cfg.
//
// Moved verbatim from main() (the former "── Logging ──" head up to the
// request-survival normalization) as part of the P1 main.go split refactor.
func loadBaseConfig() (*config.Config, time.Duration) {
	cfg := config.Load()
	// ★★ 会话 hash 的 TTL（**唯一真值**，2026-11-04 12h 审计轮 B-2）：
	//   ① session.Manager 的心跳续期（domains/session/session.go Touch）
	//   ② memoraprewarm 旁路写的 EXPIRE（internal/memoraprewarm）
	//   两边写的是**同一个 key**（session:{id}）⇒ Redis 的 EXPIRE 是 key 级
	//   ⇒ ⇒ 两个值只要不一致，**后写的那个就赢** ⇒ ⇒ 会话保留期被静默截短。
	//   ⇒ 只算一次、两个地方用同一个值 ⇒ 竞态自动消失。
	sessionTTL := time.Duration(cfg.SessionTTLHours) * time.Hour
	if sessionTTL == 0 {
		sessionTTL = session.DefaultTTL // 与 session.NewManager 的兜底一致
	}
	// Request survival (docs/修订0811/18+19): normalize knobs after load and
	// enforce the single-outer-retry-owner invariant at startup. Survival and
	// the mux streamretry wrapper are mutually exclusive; survival wins and
	// the wrapper is skipped with an error log so the misconfiguration is
	// visible instead of doubling retries silently.
	cfg.NormalizeRequestSurvival()
	if cfg.RequestSurvivalEnabled && cfg.StreamRetryEnabled {
		slog.Error("request_survival and stream_retry are both enabled; " +
			"disabling stream_retry wrapper (request_survival is the exclusive outer retry owner)")
		cfg.StreamRetryEnabled = false
	}
	return cfg, sessionTTL
}

// initGatewayLogging installs the final logging pipeline (file rotation +
// rule-71 canonical layer) and the persistent logger for critical events.
//
// Moved verbatim from main() (log-level switch through
// InitPersistentLogger) as part of the P1 main.go split refactor.
// The panic-recovery defer that used to follow this block stays in main():
// a defer only covers its own function, and that one must guard the whole
// startup, including the config-validation panics that follow.
func initGatewayLogging(cfg *config.Config) *logger.PersistentLogger {
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}

	// File-based rotation. When LLM_GATEWAY_LOG_FILE is set, slog's
	// default handler is replaced with one that writes JSON to the
	// rotated log file (and mirrors to stderr for safety). When the
	// env var is empty, logging.Init is a no-op and slog stays on
	// stderr. See internal/logging for the rotation policy and
	// config/config.go for the operator-spec defaults.
	logging.SetLevel(level)
	logCfg := logging.DefaultConfig()
	logCfg.File = cfg.LogFile
	logCfg.MaxSizeMB = cfg.LogMaxSizeMB
	logCfg.MaxBackups = cfg.LogMaxBackups
	logCfg.MaxAgeDays = cfg.LogMaxAgeDays
	logCfg.Compress = cfg.LogCompress
	if _, err := logging.Init(logCfg, level); err != nil {
		// Fall back to stderr so the service still starts and the
		// operator sees the misconfiguration in the log.
		fmt.Fprintf(os.Stderr, "logging: file rotation disabled: %v\n", err)
		// 2026-11-10 审计 C1：降级路径同样过 rule 71 规范层（必填字段 +
		// 脱敏）。此前裸 JSONHandler 会把早装规范层顶掉 ⇒ 降级窗口的行
		// 既缺 service/version/env 必填字段也不过脱敏。
		slog.SetDefault(logging.NewServiceStderrLogger(level))
	}

	// ── Initialize Persistent Logger ──────────────────────────────────────
	// 2026-09-04: Initialize persistent logger early so critical startup
	// errors and abnormal exits are captured to dedicated log files that
	// survive restarts. Log directory defaults to ./logs or can be overridden
	// via LLM_GATEWAY_PERSISTENT_LOG_DIR.
	persistentLogDir := os.Getenv("LLM_GATEWAY_PERSISTENT_LOG_DIR")
	if persistentLogDir == "" {
		persistentLogDir = "./logs"
	}
	// rule 71：instance_id 必须是**进程级常量**（能升为 Loki 标签的前提）。
	//
	// 取自 internal/logging 的进程级缓存，而不是自己再算一份——
	// 规范层（早装/全装/热加载）写入的 instance_id 与这里必须是同一个值，
	// 否则主日志与持久化日志的 instance_id 对不上，
	// 「按 instance_id 聚合一个实例的全部日志」就失效了。
	instanceID := logging.InstanceID()

	persistentLoggerCfg := logger.PersistentLoggerConfig{
		LogDir:     persistentLogDir,
		MaxSize:    100, // 100MB per file
		MaxBackups: 10,
		MaxAge:     30, // 30 days
		Compress:   true,
		InstanceID: instanceID,
		// rule 71：持久化日志（critical/error/panic/shutdown/audit）
		// 与主日志同一套规范字段——事故复盘时读这些文件的正是人和 AI。
		//
		// 工厂在**这里**构造而不是 pkg/logger 直接 import internal/logging：
		// internal/logging → metrics → pkg/logger ⇒ 反向 import 会成环。
		HandlerFactory: func(w io.Writer, level slog.Level) slog.Handler {
			h, err := logging.NewStandardHandler(w, logging.StandardOptions{
				Service: logging.ServiceName(),
				Version: logging.ServiceVersion(),
				Env:     logging.ServiceEnv(),
				Level:   level,
				// 与主日志同一个 instance_id：保留名优先，
				// 规范层注入的值会覆盖业务侧传的同名属性。
				InstanceID: instanceID,
			})
			if err != nil {
				// 规范层起不来不能拖垮持久化日志——退回裸 JSON handler。
				fmt.Fprintf(os.Stderr, "logging: standard layer init failed for persistent log: %v\n", err)
				return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})
			}
			return h
		},
	}

	persistentLogger, err := logger.InitPersistentLogger(persistentLoggerCfg)
	if err != nil {
		slog.Error("failed to initialize persistent logger", "error", err)
		// Non-fatal: continue without persistent logging
	} else {
		slog.Info("persistent logger initialized", "log_dir", persistentLogDir)
	}
	return persistentLogger
}

// applyConfigOverlay loads the optional YAML config file on top of the env
// configuration, re-applies the survival invariants, validates the runtime
// role and auth secrets (fail-closed in production), and announces the V2
// read mode. Returns the resolved config file path ("" = env-only), which
// the hot-reload endpoint wiring later needs.
//
// Moved verbatim from main() (the former "── Optional YAML config file ──"
// through the ops_-prefix soft check) as part of the P1 main.go split
// refactor. The panics here are covered by the panic-recovery defer that
// main() installs BEFORE calling this function — keep that order.
func applyConfigOverlay(cfg *config.Config) string {
	// ── Optional YAML config file ─────────────────────────────────────────
	configFile := os.Getenv("LLM_GATEWAY_CONFIG_FILE")
	if configFile == "" {
		if _, err := os.Stat("./config.yml"); err == nil {
			configFile = "./config.yml"
		}
	}
	if configFile != "" {
		if err := cfg.LoadFile(configFile); err != nil {
			slog.Warn("config: failed to load YAML file, using env-only", "path", configFile, "error", err)
		} else {
			slog.Info("config: loaded YAML file", "path", configFile)
		}
	}
	// YAML is merged after Load(), so apply survival invariants again to the
	// final effective configuration before any retry owner is constructed.
	cfg.NormalizeRequestSurvival()
	if cfg.RequestSurvivalEnabled && cfg.StreamRetryEnabled {
		slog.Error("request_survival and stream_retry are both enabled; disabling stream_retry wrapper")
		cfg.StreamRetryEnabled = false
	}
	if err := cfg.ValidateRuntimeRole(); err != nil {
		panic(fmt.Sprintf("runtime role validation failed: %v", err))
	}

	// V2-P8: 主读切换标记 — only the banner, the routing switch itself is
	// a follow-up PR so this commit stays a pure observable change.
	v2Primary := os.Getenv("SESSIONS_V2_PRIMARY_READ") == "true"
	if v2Primary {
		slog.Info("V2 PRIMARY READ ENABLED — V1 read-only compatibility layer")
	} else {
		slog.Info("V2 SHADOW WRITE — V1 remains primary (read + write)")
	}

	// ── Auth fail-closed guard (rule 20 §8) ───────────────────────────────
	// In production, the three auth secrets must be set; otherwise the
	// process refuses to start rather than running fail-open. dev/local
	// keeps fail-open but logs a prominent warning.
	if cfg.IsProduction() {
		if missing := cfg.ValidateAuthSecrets(); missing != "" {
			panic(fmt.Sprintf("auth fail-closed (LLM_GATEWAY_ENV=production): missing required secret %s", missing))
		}
		slog.Info("auth: production fail-closed mode active, all auth secrets present")
	} else if missing := cfg.ValidateAuthSecrets(); missing != "" {
		slog.Warn("auth: INSECURE fail-open mode — missing secret in non-production env", "missing", missing,
			"hint", "set LLM_GATEWAY_ENV=production to enforce fail-closed")
	}

	// 三十七轮审计 §三#6 (2026-09-30): SK==CEK 冲突在一切 env 都是确定性故障
	// （09-28 §7.1 全网 503 事故形态），shell 门（deploy-local-lib + load-env
	// 两变体）只护 operator shell，systemd env 等装载通道此前零防护——这里
	// 对齐 shell 门语义：硬失败，不随 LLM_GATEWAY_ENV 降级为告警。
	if violation := cfg.ValidateSecretKeyDistinct(); violation != "" {
		panic("auth fail-closed: " + violation)
	}

	// Rule 20 §3: ops token SHOULD carry the ops_ prefix (soft check, non-blocking)
	if cfg.AdminAPIKey != "" && !strings.HasPrefix(cfg.AdminAPIKey, "ops_") {
		slog.Warn("auth: ops token should use ops_ prefix per rule 20 §3",
			"hint", "rotate to ops_-prefixed value at next maintenance window")
	}
	return configFile
}

// initStorageAndConfigStore assembles the dual-mode storage runtime, runs
// the storage-related startup guards, aligns full_storage.postgres_url with
// DATABASE_URL, and publishes the effective config store for streaming.
// Returns the storage runtime (nil = legacy full assembly; use liteMode(),
// not nil, as the lite-semantics test) and the config store for the
// hot-reload endpoint.
//
// Moved verbatim from main() (the former "── 双模式存储装配 ──" through the
// "gateway starting" log) as part of the P1 main.go split refactor.
func initStorageAndConfigStore(cfg *config.Config, configFile string) (*storageRuntime, *config.Store) {
	// ── 双模式存储装配（Task 4.2 + 2026-09-24 方案 H2/P3）───────────────────
	// LLM_GATEWAY_STORAGE_MODE 未设置/非法时 storageRt 为 nil；显式 full 且
	// 热区关闭（config 通道）时同样为 nil——两者都走既有装配路径（行为零变化）。
	// lite 模式在此初始化存储工厂、L1.5 文件缓存与后台清理任务；full+热区
	// 装配 hotZoneOnly runtime（非 nil 但 liteMode()==false）。⚠ 一切「lite
	// 语义」判据必须用 storageRt.liteMode()，不得直接判 storageRt != nil。
	// Shutdown 挂在优雅关闭段末尾。
	storageCfg := loadStorageConfig(configFile)
	storageRt, storageInitErr := initStorageMode(cfg, storageCfg)
	if storageInitErr != nil {
		slog.Error("storage mode init failed", "error", storageInitErr)
		os.Exit(1)
	}

	// ── lite 模式 Redis env 收口（audit 2026-09-14 R28 #16）──────────────
	// lite 按策略禁用 Redis：在下游装配与 mode-blind 消费者（domains 侧直读
	// os.Getenv 的 credential fp slot / RPM 限流等）读取之前，把 Redis 相关
	// env 从进程环境摘除；先记 Warn（只记 key 与原值长度，不落明文）再 Unset。
	// nil-safe：full/未启用模式为 no-op。
	storageRt.disableRedisEnv()

	// ── LLM_GATEWAY_STORAGE_MAX_CONNECTIONS 误导护栏（2026-09-18 PG 池配置澄清）──
	// 非 lite 模式（生产 full / 未启用双模式）下，业务 PG 池由 db.Open 构造，
	// 上限旋钮是 LLM_GATEWAY_DB_MAX_CONNS。R43 注释纠偏（2026-09-18）：
	// 该 env 当前在**两种模式下都是死配置**——initStorageMode 从不把
	// MaxConnections 传给 factory（applyEnvOverrides 只填 Full 段，full
	// factory 是桩），lite 路径同样不消费；保留它仅作未来接线旋钮。
	// 曾因混淆把该 env 当生效旋钮并以连接计数"证实"（2026-09-18 假阳性
	// 复盘），此处启动期显式告警，验证一律以
	// "postgres connected max_conns=N" 日志为准。
	// （已知噪音：deploy-252-gateway.sh / start-full.sh 会无条件 export 该
	// env，full 模式下每次启动一条 Warn——脚本侧待清理，见 R43 轮文档遗留。）
	if !storageRt.liteMode() {
		if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_STORAGE_MAX_CONNECTIONS")); v != "" {
			slog.Warn("LLM_GATEWAY_STORAGE_MAX_CONNECTIONS set but does NOT cap the full-mode gateway PG pool",
				"effective_knob", "LLM_GATEWAY_DB_MAX_CONNS",
				"scope", "storage factory only (lite SQLite / future full wiring)",
				"value", v)
		}
	}

	// ── FF_OLLAMA_NATIVE 防呆护栏（R72 审计 §3.1，2026-10-01）──
	// 该开关当前不可开启：IR 模式下 ExecParams.ClientProtocol 由
	// ir.DetectProtocol 打标，产出的是 IR 词表（"openai-chat"），而 ollama
	// executor 的门禁（finalizeOllamaUpstreamBody）只认 catalog 词表
	// （"openai-completions"）——永不相等，开关一开所有 Ollama 出站全量 501。
	// 显式开启时在此打一条显眼的启动 Warn（GetP4Flags 的默认值是 false，
	// 值为 true 必然来自显式设置）；501 门禁行为不动，待四步接线
	// （usage 拆分 → ollama.* 命名空间 → tool_calls 解析 → 开开关）完成后
	// 本护栏随开关一起退役。
	if settings.GetP4Flags().OllamaNativeEnabled {
		slog.Warn("FF_OLLAMA_NATIVE is explicitly enabled but the ollama-native path is NOT wired: "+
			"IR protocol vocabulary (e.g. openai-chat) never matches the ollama executor gate's catalog vocabulary (openai-completions), "+
			"so ALL Ollama outbound traffic will fail with 501. Keep the flag false until the four-step wiring lands",
			"flag", "FF_OLLAMA_NATIVE",
			"audit_ref", "docs/全面审计v3/2026-10-01/42-R72 §3.1")
	}

	// ── full_storage.postgres_url ↔ DATABASE_URL 双向对齐（audit 2026-09-14 R28 #17）──
	// full_storage.postgres_url 此前是"假字段"（main 建池只读 DATABASE_URL）：
	// 只配 YAML 段会静默落入 no-DB 降级。full 模式下双向补齐——段有 env 无 →
	// 提升为 DATABASE_URL；env 有段无 → 回填 YAML 段；双设且不同 → WARN 声明
	// DATABASE_URL env 优先（历史行为不变）。对齐后补跑 Validate，full 段缺
	// 关键字段只告警不 fail-start（避免存量部署被卡）。
	if storageCfg != nil && storageCfg.NormalizeMode() == config.StorageModeFull {
		switch storageCfg.AlignFullPostgresURL(&cfg.DatabaseURL) {
		case config.PostgresURLPromoted:
			slog.Info("full_storage.postgres_url promoted to DATABASE_URL")
		case config.PostgresURLBackfilled:
			slog.Info("DATABASE_URL backfilled into full_storage.postgres_url")
		case config.PostgresURLConflict:
			slog.Warn("full_storage.postgres_url and DATABASE_URL both set and differ; DATABASE_URL env takes precedence (historical behavior unchanged)")
		}
		if err := storageCfg.Validate(); err != nil {
			slog.Warn("storage: full mode config validation failed (non-fatal, continuing legacy assembly)", "error", err)
		}
	}

	cfgStore := config.NewStore(cfg)
	streaming.SetConfigStore(cfgStore)
	slog.Info("gateway starting", "listen", cfg.Listen, "log_level", cfg.LogLevel, "runtime_role", cfg.RuntimeRole)
	return storageRt, cfgStore
}
