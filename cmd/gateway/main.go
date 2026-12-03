// Command gateway is the LLM Gateway Go data-plane entry point.
//
// Usage:
//
//	LLM_GATEWAY_LISTEN=:8781 LLM_GATEWAY_API_KEY=... go run ./cmd/gateway
//
// Configuration (priority: env vars > YAML file > defaults):
//   - Environment variables (see each var below)
//   - YAML config file (LLM_GATEWAY_CONFIG_FILE or ./config.yml)
//
// Hot-reload: POST /admin/config/reload to reload YAML config at runtime.
// Only YAML-sourced values are reloaded; env vars keep their process-level values.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	// 2026-11-28 审计轮：内嵌 IANA tzdata。Alpine 运行时镜像无 tzdata 包，
	// 系统 /usr/share/zoneinfo 缺失时 time.LoadLocation("Asia/Shanghai") 失败，
	// settings.SystemTimezoneLocation 回退 UTC ⇒ 租户看板/统计面时间聚合漂移
	// （211「unknown time zone Asia/Shanghai」实录，docs/operations/2026-11-23-211配置优化执行报告.md:39）。
	// 部署脚本挂载宿主 zoneinfo 只是缓解，二进制内嵌才是治本（settings/timezone_tzdata_gate_test.go 钉住）。
	_ "time/tzdata"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/admin/distlock" // 2026-08-19 title-gen per-session distributed lock
	sessionanalytics "github.com/kaixuan/llm-gateway-go/admin/session_analytics"
	"github.com/kaixuan/llm-gateway-go/api"
	"github.com/kaixuan/llm-gateway-go/apihub"
	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/bg"
	"github.com/kaixuan/llm-gateway-go/bg/freequotacleanup"
	"github.com/kaixuan/llm-gateway-go/bg/freequotareset"
	"github.com/kaixuan/llm-gateway-go/bg/systemmonitor"
	"github.com/kaixuan/llm-gateway-go/center"
	"github.com/kaixuan/llm-gateway-go/cmd/gateway/webhooks" //nolint:depguard // 充值回调 webhook 模块 (落点 B, 2026-08-26)
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/discovery"
	"github.com/kaixuan/llm-gateway-go/disguise"
	"github.com/kaixuan/llm-gateway-go/domains/analysis"      //nolint:depguard // M3 embedding shadow adapter
	"github.com/kaixuan/llm-gateway-go/domains/analysis/bus"  //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/approval"      //nolint:depguard // D1: approval config management
	"github.com/kaixuan/llm-gateway-go/domains/assets"        //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/attachments"   //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/freediscovery" //nolint:depguard // 2026-11-09 运营审计轮项5：扫描成功自动导入
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/autocombo"                                  //nolint:depguard // OmniFree virtual auto/* routing
	"github.com/kaixuan/llm-gateway-go/domains/credential"                                 //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/credentialstate"                            //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/dbdegradation"                              //nolint:depguard // 数据库降级模块
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"                                   //nolint:depguard // v4 T2: queue mirror wiring at pipeline assembly
	"github.com/kaixuan/llm-gateway-go/domains/freeresource"                               //nolint:depguard // OmniFree quota tracker
	"github.com/kaixuan/llm-gateway-go/domains/goalintegration"                            //nolint:depguard // Wave 2-D: HTTP API integration
	"github.com/kaixuan/llm-gateway-go/domains/goalrun"                                    //nolint:depguard // Wave 2-A: durable ledger
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"                                //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/compression"                          //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"              //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	promptinjectionhooks "github.com/kaixuan/llm-gateway-go/domains/hooks/promptinjection" //nolint:depguard // F-41 桥接：hook 最小 Detector 接口
	sessionaudithook "github.com/kaixuan/llm-gateway-go/domains/hooks/sessionaudit"        //nolint:depguard
	"github.com/kaixuan/llm-gateway-go/domains/hostedtask"
	"github.com/kaixuan/llm-gateway-go/domains/integration"                     //nolint:depguard // clientprofile worker wiring
	"github.com/kaixuan/llm-gateway-go/domains/modelcredibility"                // 模型可信度（防掺水）worker 扫描面
	"github.com/kaixuan/llm-gateway-go/domains/modelquality"                    //nolint:depguard // 模型质量监控
	"github.com/kaixuan/llm-gateway-go/domains/notification"                    //nolint:depguard // 审批通知器
	promptinjection "github.com/kaixuan/llm-gateway-go/domains/promptinjection" //nolint:depguard // F-41 桥接：hook Detector 的具体实现
	"github.com/kaixuan/llm-gateway-go/domains/providerprofile"                 //nolint:depguard // 供应商画像告警 handler (AlertType)
	"github.com/kaixuan/llm-gateway-go/domains/quotafetcher"                    //nolint:depguard // P1 proactive upstream quota prefetch
	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"                  //nolint:depguard // supplier attempt shadow ledger
	"github.com/kaixuan/llm-gateway-go/domains/requestdetail"                   //nolint:depguard // in-flight request content store
	"github.com/kaixuan/llm-gateway-go/domains/requestjourney"                  //nolint:depguard // request lifecycle observation
	"github.com/kaixuan/llm-gateway-go/domains/routeincident"                   //nolint:depguard // 2026-07-13 route incident diagnosis (Phase 1)
	"github.com/kaixuan/llm-gateway-go/domains/routingstate"
	"github.com/kaixuan/llm-gateway-go/domains/security" //nolint:depguard // 2026-10-18 topology plugins source（v2Deps.SecurityRegistry 类型）
	"github.com/kaixuan/llm-gateway-go/domains/session"  //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	v2 "github.com/kaixuan/llm-gateway-go/domains/session/v2"
	"github.com/kaixuan/llm-gateway-go/domains/sessionarchive" //nolint:depguard // M5: session_summaries archival
	"github.com/kaixuan/llm-gateway-go/domains/sessionaudit"   //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/stats"
	"github.com/kaixuan/llm-gateway-go/domains/stats/boardcache"
	streaming "github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"   //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/streaming/integrity"   //nolint:depguard // 2026-07-28: model integrity detection
	"github.com/kaixuan/llm-gateway-go/domains/transformation"        //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	ursmv2 "github.com/kaixuan/llm-gateway-go/domains/ursm/v2"        //nolint:depguard // URSM v2 wiring (T20)
	ursmv2api "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api" //nolint:depguard // URSM v2 ModeOff constant (Task 8)
	ursmcache "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/cache"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/persist"         //nolint:depguard // URSM v2 persist writer
	ursmstore "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/store" //nolint:depguard // Lua script preload (2026-08-27 P1)
	"github.com/kaixuan/llm-gateway-go/durable"
	"github.com/kaixuan/llm-gateway-go/eventbus"
	"github.com/kaixuan/llm-gateway-go/fault"
	"github.com/kaixuan/llm-gateway-go/hotconfig"
	"github.com/kaixuan/llm-gateway-go/internal/anomaly"
	"github.com/kaixuan/llm-gateway-go/internal/attachmentmirror"
	"github.com/kaixuan/llm-gateway-go/internal/auth"
	"github.com/kaixuan/llm-gateway-go/internal/centeragent"
	"github.com/kaixuan/llm-gateway-go/internal/collector"
	"github.com/kaixuan/llm-gateway-go/internal/dbx"
	"github.com/kaixuan/llm-gateway-go/internal/handlers"
	"github.com/kaixuan/llm-gateway-go/internal/handlers/pluginapi"
	"github.com/kaixuan/llm-gateway-go/internal/hostedcallback"
	"github.com/kaixuan/llm-gateway-go/internal/instanceid"
	"github.com/kaixuan/llm-gateway-go/internal/ir" //nolint:depguard // 诊断组件：语义分析器
	"github.com/kaixuan/llm-gateway-go/internal/jsoncol"
	"github.com/kaixuan/llm-gateway-go/internal/largebody"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
	"github.com/kaixuan/llm-gateway-go/internal/logging"
	"github.com/kaixuan/llm-gateway-go/internal/loopback"
	"github.com/kaixuan/llm-gateway-go/internal/memoraprewarm"
	"github.com/kaixuan/llm-gateway-go/internal/metricsstore"
	"github.com/kaixuan/llm-gateway-go/internal/mockprobe"
	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
	"github.com/kaixuan/llm-gateway-go/internal/observability"
	"github.com/kaixuan/llm-gateway-go/internal/outbox"
	"github.com/kaixuan/llm-gateway-go/internal/paramledger"
	"github.com/kaixuan/llm-gateway-go/internal/probelane"
	"github.com/kaixuan/llm-gateway-go/internal/providers/mock"
	"github.com/kaixuan/llm-gateway-go/internal/quality"
	"github.com/kaixuan/llm-gateway-go/internal/registration"
	"github.com/kaixuan/llm-gateway-go/internal/reqprobe"
	"github.com/kaixuan/llm-gateway-go/internal/sanitizejudge" //nolint:depguard
	"github.com/kaixuan/llm-gateway-go/internal/securityevent"
	"github.com/kaixuan/llm-gateway-go/internal/securitypattern"
	"github.com/kaixuan/llm-gateway-go/internal/sessioncontext"
	"github.com/kaixuan/llm-gateway-go/internal/sessionid"
	"github.com/kaixuan/llm-gateway-go/internal/sessionv2mirror"
	"github.com/kaixuan/llm-gateway-go/internal/streamretry" //nolint:depguard // 2026-08-12: v1 chat 入口的 pre-stream 重试包装
	"github.com/kaixuan/llm-gateway-go/internal/taskbus"
	"github.com/kaixuan/llm-gateway-go/internal/tooloffer"
	gwtrace "github.com/kaixuan/llm-gateway-go/internal/trace"
	"github.com/kaixuan/llm-gateway-go/internal/userscriptcapture" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/licensing"
	"github.com/kaixuan/llm-gateway-go/maas"
	"github.com/kaixuan/llm-gateway-go/maas/billing"
	"github.com/kaixuan/llm-gateway-go/mcp"
	"github.com/kaixuan/llm-gateway-go/metatools"
	"github.com/kaixuan/llm-gateway-go/metrics"
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/pending"
	"github.com/kaixuan/llm-gateway-go/pkg/logger"
	"github.com/kaixuan/llm-gateway-go/pkg/monitor"
	"github.com/kaixuan/llm-gateway-go/plugin-runtime"
	"github.com/kaixuan/llm-gateway-go/plugin-runtime/controller"
	pluginruntimeeventbus "github.com/kaixuan/llm-gateway-go/plugin-runtime/eventbus"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/proxy"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/registry"
	"github.com/kaixuan/llm-gateway-go/resolve"
	"github.com/kaixuan/llm-gateway-go/routingopt"
	"github.com/kaixuan/llm-gateway-go/secret"
	"github.com/kaixuan/llm-gateway-go/security/armor"
	"github.com/kaixuan/llm-gateway-go/security/ipblocklist"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/security/sensitive"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/kaixuan/llm-gateway-go/storage"
	"github.com/kaixuan/llm-gateway-go/tenantops"
	upstream "github.com/kaixuan/llm-gateway-go/upstream"
	"github.com/kaixuan/llm-gateway-go/vibecoding"
	"github.com/labstack/echo/v5"
	"github.com/redis/go-redis/v9"
)

// positiveDurationEnv, positiveIntEnv, envBoolOff, liveStreamCachedDurationsFromEnv,
// sessionAuditApprovalTimeoutFromEnv, parseModelFallbackEnv and useNewProbeMode
// were moved to main_helpers.go as part of the P0 main.go split refactor.
// See docs/refactor-plans/main-go-split.md.

// ── 模块装配后置状态 ──────────────────────────────────────────
// 2026-07-09: 这些变量由 initApprovalNotifier 写入，由 router 注册阶段读取
// 以完成 feishubot 模块的 late-binding。包级可见避免传递整条 init 链。
var (
	gAuditBus    *eventbus.MemoryBus
	gLarkCh      *notification.LarkBotChannel
	gApprovalMgr *sessionaudit.ApprovalManager
	// gRestrictedMode 在 license 校验失败时设为 true；router 注册阶段
	// 据此决定是否启用 licensing.RestrictedModeMiddleware。
	gRestrictedMode bool
	// gOmniFreeTracker 在 OMNIFREE_ENABLED=true 的装配分支里写入，在 SSE hub
	// 装配阶段（不同的嵌套作用域）读取以注入 QuotaEventSink。两个分支处在
	// main() 的不同 if 嵌套中，无法用局部变量跨越，故沿用本文件既有的
	// 包级 late-binding 模式（与 gAuditBus 等一致）。
	gOmniFreeTracker *freeresource.QuotaTracker
)

// outboxWriterStub is a no-op OutboxWriter used as a feature flag.
// The actual outbox INSERT happens in telemetry.Client.insertRequestLog()
// via direct tx.Exec(), not through this interface.
type outboxWriterStub struct{}

func (s *outboxWriterStub) Write(ctx context.Context, env outbox.EventEnvelope) error {
	return nil // no-op
}

// retentionSource 标出快照留存窗口是**显式配置来的**还是**兜底来的**。
//
// 留存档位漂移最隐蔽的一种形态就是回落：URSM_SNAPSHOT_RETENTION_DAYS 一旦
// 丢失或被清空，进程不会报错、不会告警，只会安静地换一个更宽的窗口
// （历史上是 30 天 ⇒ 分区 8→31、4~7 GB→13~19 GB）。
// 而多实例下两台的兜底值与显式值可能不同，事后只看「生效窗口」分不清
// 「我配的就是这样」与「我根本没配上」。这行 source 就是为了分开这两种。
func retentionSource(cfg persist.SnapshotRetentionConfig) string {
	if v := strings.TrimSpace(os.Getenv("URSM_SNAPSHOT_RETENTION_DAYS")); v != "" {
		if _, err := strconv.Atoi(v); err == nil {
			return "env"
		}
		return "env-invalid-fell-back-to-default"
	}
	return "unset-fell-back-to-default"
}

// keyVerifierAdapter 把数据面 KeyVerifier 窄化为 capture 身份层接口
// （api key → tenant；Verify 的完整 KeyInfo 此处只取 TenantID）。
type keyVerifierAdapter struct {
	kv *authentication.KeyVerifier
}

func (a keyVerifierAdapter) VerifyKeyTenant(rawKey string) (string, bool) {
	info, err := a.kv.Verify(context.Background(), rawKey)
	if err != nil || info == nil || !info.StatusValid() {
		return "", false
	}
	return info.TenantID, true
}

// 2026-11-17: PI 错误分析组件（全局变量，用于跨作用域注册路由）
var (
	piErrorCollectorGlobal *promptinjection.ErrorCollector
	piErrorAnalyzerGlobal  *promptinjection.ErrorAnalyzer
	piSQLDBGlobal          *sql.DB

	// analysisFallbackKeyProviderShared 分析 key 回退的共享 provider（main()
	// 装配一次；session summary 链（V2 块与独立闭链）经它取得备选 key）。
	// db 未启用时保持 nil ⇒ 回退自然关闭。
	analysisFallbackKeyProviderShared *analysisFallbackKeyProvider

	// piDetectionChainWired 报告 PI **检测链**是否接线。
	//
	// ★ 2026-11-18 审计轮 P1：采集队列的**唯一生产者**是
	//	promptinjection.Detector，而检测器只在 LLM_GATEWAY_USE_V2_PIPELINE
	//	（默认关）开启时才构造 ⇒ 默认形态下队列恒为空，且「空」与
	//	「没有生产者」不可区分 ⇒ 管理面必须能看到这条链路状态。
	piDetectionChainWired bool
)

func main() {
	// migrate subcommand: connect DB, run migrations, exit.
	// Used by launcher to run forward-compatible migrations while old
	// version still serves traffic (zero-downtime upgrade).
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		os.Exit(runMigrate(config.Load().DatabaseURL))
	}

	// --version: print version identity and exit 0.
	//
	// ★ 这条契约不是「方便一下」：autoupdate.Installer 在替换二进制前会执行
	//   `<new-binary> --version` 做校验。旧实现里网关只认 `migrate` 子命令，
	//   传 --version 会让它**整体启动**（连数据库、抢监听端口），被 5 秒超时
	//   杀掉 ⇒ 校验恒失败 ⇒ 安装 100% 回滚。自更新链路因此从未真正可用。
	//
	//   安装器侧已改为「先结构校验、再尽力语义探测」，但两侧对齐契约才是根治：
	//   被装的二进制必须能用 --version 自证身份。
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Printf("llm-gateway-go %s (git %s, build %s, seq %s)\n",
				Version(), GitCommit(), BuildDate(), BuildNumber())
			os.Exit(0)
		}
	}

	// P0-3 fix: wire the global metrics recorder so the P0-2 / P0-3
	// counters (shadow_write_failed / ringbuffer_dropped /
	// rawaudit_write_failed / ursm_v2_shadow_records_total) actually
	// register with prometheus. Before this call, metrics.Global()
	// returns NoopRecorder (set by metrics/interface.go init()) and
	// every Inc() is a no-op — the /metrics endpoint shows only the
	// counters that prometheus_mw.go registers directly (HTTP latency
	// histogram) and not the metrics package counters.
	//
	// Must be set BEFORE any goroutine that records metrics starts.
	// The migrate subcommand above does not record metrics so it does
	// not need the recorder — it exits before any concurrent caller.
	//
	// Idempotency: metrics.SetGlobal uses atomic.Pointer.Store so
	// repeated calls (e.g. main reload) are safe.
	metrics.SetGlobal(metrics.NewPrometheusRecorder())

	// rule 71：规范层必须装在**任何日志产生之前**。
	//
	// 配置加载过程本身就会打日志——下一步的 loadHardBlockPolicy() 就打
	// "hard block allowlist loaded"。若等 logging.Init（在 config.Load() 之后）
	// 才装规范层，那几行会是旧格式（纯文本、缺 service/version/env/instance_id），
	// 同一进程出现两种格式 ⇒ AI 侧要么写两套解析分支，要么把早期行判为不合规。
	//
	// 这里只装规范层（输出到 stderr）；后面的 logging.Init 会用文件管线
	// （落盘 + Bleve fanout + 规范层）整体替换它。
	logging.InstallEarly(gatewayEarlyLogLevel())

	// r1037（2026-10-20，211）：装载「硬阻断清单」。默认清单里 egress/output 一律
	// 不终止回合（形状匹配只记录/遮蔽），要拦的规则由环境变量显式开。
	// 必须在任何请求进来之前装载，否则前几秒的请求会走默认值。
	loadHardBlockPolicy()

	// 2026-08-18 fix: explicitly register credential reveal-failure metric.
	// The provider package's init() already calls this, but main()-time
	// invocation is auditable in source and removes the "metric visible
	// only if init() ran" hidden dependency. The function is guarded by
	// sync.Once so the second call is a no-op.
	//
	// Without this + the Add(0) pre-warm inside
	// RegisterCredentialRevealMetrics, the CounterVec would have zero
	// children until the first reveal failure (which is rare) and the
	// gateway /metrics endpoint would not emit HELP/TYPE/series at all
	// (prometheus/client_golang emits a *Vec family only after at least
	// one WithLabelValues call). The 5 alert rules in
	// deploy/prometheus/rules/credential-reveal-failures.yml all
	// rate() this metric and would silently never fire.
	//
	// See docs/handoff/2026-08-18-245-reveal-metric-not-exposed.md for
	// the 2026-08-18 245 finding that motivated this wiring change.
	provider.RegisterCredentialRevealMetrics()

	processStartedAt := time.Now()
	// Round 39 (2026-06-16) — initialize OTel tracer.
	// Default-disabled; activates only when OTEL_EXPORTER_OTLP_ENDPOINT
	// is set. The shutdown function flushes pending spans before
	// process exit (called via os.Exit defer in the bg block).
	tracerShutdown := observability.InitTracer("llm-gateway-go", "1.0.0")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		tracerShutdown(ctx)
	}()

	// Package-level singletons declared early so the executor wiring
	// (lines ~196) and the shutdown sequence (lines ~500) can both
	// reference them. Actual construction happens in the bg block
	// after dbConn is initialized.
	var peakCollector *bg.ConcurrencyPeakCollector
	var weeklyPeakRollup *bg.WeeklyPeakRollup
	var marketScoringWorker *bg.MarketScoringWorker
	var statsMinuteAccumulator *stats.MinuteAccumulator
	var statsEventWriter *stats.EventWriter
	var statsInboxConsumer *stats.InboxConsumer
	var statsDailyMonthlyRollup *stats.DailyMonthlyRollup
	var statsReconciliationWorker *stats.ReconciliationWorker
	var statsBoardCache *boardcache.Service

	var statsMinuteRollup *bg.StatsMinuteRollup
	var slotSuggester *bg.SlotSuggester
	var autoIndexRefresher *bg.AutoIndexRefresher
	// credRollupRefresher：凭据请求数预物化（迁移 963）——monitor-summary 的
	// total_requests 读面 O(1) 化（2026-11-13 24h 审计轮路径③）。
	var credRollupRefresher *bg.CredentialRollupRefresher
	// memorySvc holds the legacy memora concrete client/sink behind the
	// live memory.Reader / memory.Writer interfaces used by gateway runtime.
	var memorySvc *legacyMemoryServices
	// R12（2026-09-11）：raw 审计落盘抽象为 logging.RawSink 接口，
	// 灰度开关 LLM_GATEWAY_RAW_LOG_SINK=legacy|buffered 决定具体实现。
	var rawDataLogger logging.RawSink
	var anomalyReporter *logging.LockFreeAnomalyReporter

	// 2026-07-20: ringBuffer holds failed request_log INSERTs in memory
	// for online dump/replay via /internal/telemetry/fallback-buffer/*.
	// Declared at top-level so the HTTP handler (registered later in main)
	// can reach it; assigned in the dbConn != nil block below.
	var ringBuffer *dbdegradation.RingBuffer
	var sanitizePatternDetector *sanitize.PatternDetector
	var journeyObservationOutbox *requestjourney.ObservationOutbox
	var journeyRetentionWorker *requestjourney.RetentionWorker
	// 容量门禁整改（2026-09-05）：两张无界增长表的保留清理，
	// 见 docs/perf/capacity-retention-baseline-2026-09-05.md §5。
	var snapshotRetentionWorker *persist.SnapshotRetentionWorker
	var stageEventsRetentionWorker *gwtrace.StageEventsRetentionWorker

	// ── Persistent Logger & Resource Monitor ──────────────────────────────
	// 2026-09-04: Initialize persistent logger for critical events (startup,
	// shutdown, panics, errors) that must survive restarts, and resource
	// monitor to track memory/goroutine/FD usage for leak detection.
	var persistentLogger *logger.PersistentLogger
	var resourceMonitor *monitor.ResourceMonitor

	// ── Logging ───────────────────────────────────────────────────────────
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

	var err error
	persistentLogger, err = logger.InitPersistentLogger(persistentLoggerCfg)
	if err != nil {
		slog.Error("failed to initialize persistent logger", "error", err)
		// Non-fatal: continue without persistent logging
	} else {
		slog.Info("persistent logger initialized", "log_dir", persistentLogDir)
	}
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

	// ── Dependencies ──────────────────────────────────────────────────────
	// 2026-09-04 availability: an unreachable DB at boot is retried within a
	// bounded budget (LLM_GATEWAY_DB_BOOT_RETRY_SECONDS) instead of dropping
	// the process into permanent no-DB mode; see openDBWithBootRetry.
	// Task 4.2: lite 模式持久化由 SQLite + 本地目录承担，显式传空 URL 跳过
	// PostgreSQL 初始化（openDBWithBootRetry 对空 URL 返回 nil，即既有 no-DB
	// 降级路径），避免无谓的连接重试拖慢启动。
	bootDatabaseURL := cfg.DatabaseURL
	if storageRt.liteMode() {
		slog.Warn("storage lite mode: PostgreSQL disabled, using SQLite + local dirs",
			"database_url_configured", cfg.DatabaseURL != "")
		bootDatabaseURL = ""
	}
	dbConn := openDBWithBootRetry(context.Background(), bootDatabaseURL)
	defer func() {
		if r := recover(); r != nil {
			panicMsg := fmt.Sprintf("%v", r)
			stackTrace := string(debug.Stack())
			slog.Error("main: panic during startup", "panic", panicMsg, "stack", stackTrace)

			// Flush the final resource snapshot, persist the panic record, and
			// close both writers so the abnormal exit leaves a durable trail.
			if resourceMonitor != nil {
				_ = resourceMonitor.Stop()
			}
			if persistentLogger != nil {
				persistentLogger.LogPanic("panic during startup", stackTrace, "panic", panicMsg)
				_ = persistentLogger.Close()
			}

			if dbConn != nil {
				dbConn.Close()
			}
			os.Exit(1)
		}
		if dbConn != nil {
			dbConn.Close()
		}
	}()

	// ── Initialize Resource Monitor ───────────────────────────────────────
	// 2026-09-04: Start resource monitor to track memory, goroutines, file
	// descriptors, and detect potential leaks. Logs to resource_monitor.log
	// for offline analysis. Interval and thresholds can be tuned via env vars.
	resourceMonitorInterval := positiveDurationEnv("LLM_GATEWAY_RESOURCE_MONITOR_INTERVAL", 30*time.Second)
	memGrowthThreshold := float64(positiveIntEnv("LLM_GATEWAY_MEM_GROWTH_THRESHOLD_MB", 10))
	goroutineThreshold := positiveIntEnv("LLM_GATEWAY_GOROUTINE_THRESHOLD", 10000)
	fdGrowthThreshold := float64(positiveIntEnv("LLM_GATEWAY_FD_GROWTH_THRESHOLD", 100))
	// 泄漏判定的趋势窗口。相邻采样的 RSS 差值 100% 被 GC 锯齿支配（实测 245 上
	// 产生 6646 条误报），所以内存/FD 走跨窗口趋势而不是瞬时速率；窗口越长越
	// 抗噪、但发现越迟，故留成 env 供现场调节。
	leakWindow := positiveDurationEnv("LLM_GATEWAY_LEAK_WINDOW", 10*time.Minute)

	resourceMonitorCfg := monitor.ResourceMonitorConfig{
		LogDir:             persistentLogDir,
		Interval:           resourceMonitorInterval,
		MaxSize:            100, // 100MB per file
		MaxBackups:         30,  // keep 30 files
		MaxAge:             90,  // 90 days
		Compress:           true,
		InstanceID:         instanceID,
		MemGrowthThreshold: memGrowthThreshold,
		GoroutineThreshold: goroutineThreshold,
		FDGrowthThreshold:  fdGrowthThreshold,
		LeakWindow:         leakWindow,
	}

	resourceMonitor, err = monitor.InitResourceMonitor(resourceMonitorCfg)
	if err != nil {
		slog.Error("failed to initialize resource monitor", "error", err)
		if persistentLogger != nil {
			persistentLogger.LogError("failed to initialize resource monitor", "error", err)
		}
		// Non-fatal: continue without resource monitoring
	} else {
		resourceMonitor.Start()
		slog.Info("resource monitor started",
			"interval", resourceMonitorInterval,
			"mem_growth_threshold_mb_per_min", memGrowthThreshold,
			"goroutine_threshold", goroutineThreshold,
			"fd_growth_threshold_per_min", fdGrowthThreshold,
			"leak_window", leakWindow)
	}

	// ── Columnar invariant check (Phase 23 / 03, 2026-07-02) ────────
	// Run once at startup. Surfaces drift between expected and actual
	// access method. The event trigger + daily cron handle repair; we
	// never block startup on this.
	if dbConn != nil {
		_, _ = bg.ColumnarInvariantCheck(context.Background(), dbConn.Pool())
	}

	// 安全事件出网 sink（M2-2）：把网关侧的安全检测结果按统一契约写进
	// memora。默认关（LLM_GATEWAY_SECURITY_EVENT_SINK=1 才装）。
	var securityEventSink *securityevent.Sink
	var securityEventSinkStop context.CancelFunc

	// 跨实例威胁模式（M2-3）：把共享域里别的实例写的安全事件读回来，
	// 聚成本地模式快照，供请求路径给事件挂"全网视角"。
	// 默认关（LLM_GATEWAY_SECURITY_PATTERN_SYNC=1 才装）。
	var securityPatternCache *securitypattern.Cache
	var securityPatternSyncer *securitypattern.Syncer
	var securityPatternStop context.CancelFunc

	// ── Gateway → ASM outbox dispatcher (Phase 3, 2026-08-11) ───────
	// Opt-in: only starts when both ASM_INTERNAL_ENDPOINT and
	// AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET are configured.
	var outboxDispatcherStop context.CancelFunc
	if dbConn != nil && dbConn.Enabled() {
		asmEndpoint := strings.TrimSpace(os.Getenv("ASM_INTERNAL_ENDPOINT"))
		hmacSecret := gatewayEventSecret()
		if asmEndpoint == "" || hmacSecret == "" {
			slog.Info("outbox dispatcher disabled: incomplete ASM configuration",
				"endpoint_configured", asmEndpoint != "",
				"secret_configured", hmacSecret != "")
		} else {
			dispatcherCtx, cancel := context.WithCancel(context.Background())
			outboxDispatcherStop = cancel
			dispatcherCfg := outbox.DispatcherConfig{
				DB:           dbConn.Stdlib(),
				ASMEndpoint:  asmEndpoint,
				HMACSecret:   hmacSecret,
				PollInterval: positiveDurationEnv("OUTBOX_POLL_INTERVAL", 5*time.Second),
				MaxAttempts:  positiveIntEnv("OUTBOX_MAX_ATTEMPTS", 5),
				HTTPTimeout:  positiveDurationEnv("OUTBOX_HTTP_TIMEOUT", 10*time.Second),
				Logger:       slog.Default(),
			}
			// P1-1 S1 灰度双写桥（TASKBUS_ASM_BRIDGE=1，默认关）：outbox
			// 每投递成功一条 asm 事件，镜像 Enqueue 一条 asm.event.v1 任务
			// 到 task_events（SQLStore）。event_id 即 idempotency_key ⇒
			// 天然幂等；桥失败只 log，绝不回压主投递。对账口径：两表按
			// event_id 比对（ADR outbox-consolidation S1→S2 门禁）。
			if os.Getenv("TASKBUS_ASM_BRIDGE") == "1" {
				bridgePool := dbConn.Pool()
				bridgeStore := taskbus.NewSQLStore(bridgePool)
				dispatcherCfg.OnEventSent = func(env outbox.EventEnvelope) {
					payload, err := json.Marshal(env)
					if err != nil {
						slog.Warn("taskbus bridge: marshal failed", "error", err)
						return
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					if _, err := bridgeStore.Enqueue(ctx, taskbus.TaskTypeASMEventV1, env.EventID, env.SchemaVersion, payload); err != nil {
						slog.Warn("taskbus bridge: enqueue failed (non-blocking)", "event_id", env.EventID, "error", err)
					}
				}
				slog.Info("taskbus asm bridge enabled (dual-write to task_events)")
			}
			dispatcher := outbox.NewDispatcher(dispatcherCfg)
			go func() {
				if err := dispatcher.Start(dispatcherCtx); err != nil && err != context.Canceled {
					slog.Error("outbox dispatcher stopped unexpectedly", "error", err)
				}
			}()
			slog.Info("outbox dispatcher enabled", "endpoint", asmEndpoint)
		}
	}

	// ── License enforcement (2026-07-12) ─────────────────────────────
	// Verify license at startup. Failure enters restricted mode (warn only).
	//
	// LICENSE_MODE controls offline vs online verification:
	//   - "offline" (M1): runs OfflineVerificationDaemon (6h cron), no heartbeat
	//   - "online" (default): runs StartTokenRefreshDaemon for token refresh

	licenseMode := os.Getenv("LICENSE_MODE")
	if licenseMode == "" {
		licenseMode = "online"
	}

	if licenseMode == "offline" {
		// M1 offline mode: verify license.dat locally, no network calls
		slog.Info("license mode: offline (M1)", "interval", "6h", "heartbeat", "disabled")

		// Initial verification at startup
		if err := licensing.EnforceAtStartup(
			"/var/lib/kx-gateway/license.dat",
			"/var/lib/kx-gateway/server.pub",
			"/var/lib/kx-gateway",
		); err != nil {
			slog.Warn("license verification failed, entering community mode", "error", err)
			if enterErr := licensing.EnterCommunityMode(); enterErr != nil {
				slog.Error("failed to enter community mode", "error", enterErr)
			}
		} else {
			slog.Info("license verification successful")
		}

		// Start offline verification daemon (6h interval)
		go licensing.OfflineVerificationDaemon(
			context.Background(),
			licensing.DefaultOfflineVerificationInterval,
			"/var/lib/kx-gateway/license.dat",
			"/var/lib/kx-gateway/server.pub",
			"/var/lib/kx-gateway",
		)
		slog.Info("offline verification daemon started", "interval", "6h")
	} else {
		// Online mode: verify and start token refresh daemon
		// 2026-08-28: In online mode, if offline license.dat verification fails,
		// we do NOT enter restricted mode because the license is managed through
		// the database and license API. The offline file is optional in this mode.
		//
		// audit-24h-20260828-r4 P3 doc (2026-08-28): The previous "license
		// verification successful" log was ambiguous — it printed the same
		// message whether the license came from the DB / license API (the
		// authoritative source in online mode) OR from the offline file
		// (which is OPTIONAL in online mode and ignored for authorization
		// decisions). After the r4 patch below, the operator sees:
		//   - offline file PRESENT and verifies  → "offline license file
		//       detected and verified; ignored in online mode (DB is
		//       authoritative)"
		//   - offline file PRESENT but FAILS     → already handled by the
		//       Warn branch above
		//   - offline file ABSENT                 → "offline license file
		//       absent; online mode (DB authoritative)" — common case for
		//       fresh installs
		// Either way the success log now tells the operator that the offline
		// file is informational, not gating.
		offlinePath := "/var/lib/kx-gateway/license.dat"
		if _, statErr := os.Stat(offlinePath); statErr == nil {
			if err := licensing.EnforceAtStartup(
				"/var/lib/kx-gateway/license.dat",
				"/var/lib/kx-gateway/server.pub",
				"/var/lib/kx-gateway",
			); err != nil {
				slog.Warn("offline license file verification failed (expected in online mode with DB license)", "error", err)
			} else {
				slog.Info("offline license file detected and verified; ignored in online mode (DB / license API is authoritative)")
			}
		} else {
			slog.Info("offline license file absent; online mode (DB / license API authoritative)")
		}

		// Token refresh daemon (online mode only)
		if masterURL := os.Getenv("LICENSE_AUTHORITY_URL"); masterURL != "" {
			homeDir, _ := os.UserHomeDir()
			tokenDir := filepath.Join(homeDir, ".kx-gateway")
			_ = tokenDir // 保留以兼容后续逻辑

			// 2026-07-21: 启用 token 自动续期守护进程。
			// - 首次延迟 1 小时（避免启动风暴）
			// - 之后每 6 天执行一次刷新
			// - 失败不中断，自动按 BackoffConfig 退避
			// - 守护进程使用独立 context，与主进程生命周期解耦
			//   （关闭时由 daemon 内部的 ticker.Stop 自动回收）。
			refreshTokenPath := filepath.Join(tokenDir, "refresh_token")
			instanceTokenPath := filepath.Join(tokenDir, "instance_token")
			daemonCtx, daemonCancel := context.WithCancel(context.Background())
			defer daemonCancel() // 进程退出时通知守护进程退出
			go licensing.StartTokenRefreshDaemon(
				daemonCtx,
				masterURL,
				refreshTokenPath,
				instanceTokenPath,
				6*24*time.Hour, // 518400 秒 = 6 天
			)
			slog.Info("token refresh daemon started",
				"master_url", masterURL,
				"interval", "6d",
				"initial_delay", "1h")
		} else {
			slog.Info("token refresh daemon disabled (LICENSE_AUTHORITY_URL not set)")
		}
	}

	if dbConn != nil && dbConn.Enabled() {
		collector.MaybeStart(context.Background(), collector.StartupConfig{
			Pool:         dbConn.Pool(),
			DataDir:      "/var/lib/kx-gateway",
			AuthorityURL: os.Getenv("LICENSE_AUTHORITY_URL"),
			Version:      Version(),
			StartTime:    processStartedAt,
		})
		centeragent.MaybeStart(context.Background(), centeragent.StartupConfig{
			Pool:         dbConn.Pool(),
			Version:      Version(),
			BuildSeq:     BuildSeqInt(),
			StartTime:    processStartedAt,
			Region:       os.Getenv("OPS_NODE_REGION"),
			DataDir:      strings.TrimSpace(os.Getenv("OPS_DATA_DIR")),
			AuthorityURL: os.Getenv("LICENSE_AUTHORITY_URL"),
		})
		go center.MonitorInstances(context.Background(), center.NewPgxStore(dbConn.Pool()), 30*time.Second)
	}

	// Check if community mode is active
	if licensing.IsCommunityMode() {
		slog.Warn("running in community mode",
			"max_tenants", licensing.MaxCommunityTenants,
			"features", "basic_api_only",
			"restrictions", licensing.GetCommunityModeRestrictions()["restrictions"])
		// 2026-07-21: 社区模式的租户数量限制通过 admin API 主动检查
		// （创建租户时校验），不在 middleware 层强制（middleware 难以
		// 高效查询租户总数）。完整方案见 docs/TODO_COMMUNITY_MODE.md。
		// 短期先暴露状态供 ops 仪表盘告警。
		_ = licensing.GetCommunityModeRestrictions
	}

	cm := credential.NewManager()
	lim := credential.NewLimiter()

	matrixPath := transformation.DefaultMatrixPath()
	matrix := transformation.New(matrixPath)

	resolver := resolve.NewResolver("", 120*time.Second)

	auditSink := audit.NewMultiSink(
		&audit.LogSink{},
		audit.NewJSONSink(10000),
	)

	// OPT-4 (2026-07-12): use 0 internal retries so retry decisions are
	// owned entirely by the routing executor (which can switch credentials,
	// skip client-bug kinds, and update health state). The previous default
	// of 2 inner retries × N candidate retries could amplify a single
	// failure to 6×N upstream dials.
	upClient := upstream.NewWithRetries(0)
	slog.Info("upstream proxy resolver initialised",
		"proxy_configured", upClient.ProxyStatus()["proxy"] != "",
		"domestic_hosts", len(upClient.ProxyStatus()["domestic"].([]string)),
	)

	pools := pool.NewPoolManager(upClient.Proxy().ProxyFunc())

	chatHandler := streaming.NewChatHandler(cm, lim, matrix, pools, resolver, auditSink)

	// ── 2026-11-14: Anomaly Detection (kimi-k3 incident defense) ────────────
	// 异常检测管理器：拦截附件重发循环、请求频率风暴、媒体/文本失衡
	// 默认启用，可通过 LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED=false 禁用
	var anomalyManager *anomaly.Manager
	anomalyEnabled := os.Getenv("LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED") != "false"
	if anomalyEnabled {
		var err error
		anomalyManager, err = anomaly.NewDefaultManager()
		if err != nil {
			slog.Error("failed to create anomaly manager", "error", err)
			os.Exit(1)
		}
		slog.Info("anomaly detector initialized",
			"enabled", true,
			"detectors", []string{"attachment_replay", "request_rate", "media_ratio"})
	} else {
		slog.Info("anomaly detector disabled by LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED=false")
	}

	// X-LLMGW-Preferred-Credential 钉扎的操作员闸门键。r1024（2026-10-13）：
	// SetAdminAPIKey 此前从未被调用，adminAPIKey 恒空导致该路由覆盖在 v1
	// 数据面静默失效（QA 钉扎请求被自由路由，E2E 归因失真）。键来自
	// LLM_GATEWAY_ADMIN_API_KEY，与 /metrics 的 AdminTokenMiddleware 同源。
	chatHandler.SetAdminAPIKey(cfg.AdminAPIKey)
	if len(cfg.SessionIDBodyKeys) > 0 {
		streaming.SetSessionIDBodyKeys(cfg.SessionIDBodyKeys)
	}

	// 2026-08-27: connectionRegistry wiring restored from deployed build
	// 298201fe0. d2cbaf88b dropped this block, leaving every main.go caller
	// to instantiate its own streaming.NewConnectionRegistry — admin's
	// read-only projection then lists an empty set because stream ingress
	// writes to a different instance. Promote the registry to a single
	// shared instance (declared at function scope alongside chatHandler
	// and admin handler) and call SetConnectionRegistry on the chat
	// handler. admin.SetConnectionRegistry below is updated in the same
	// commit to use the shared instance instead of allocating a second.
	connectionRegistry := streaming.NewConnectionRegistry(0, 0, 0)
	chatHandler.SetConnectionRegistry(connectionRegistry)

	// ── Wave 2-D: unified orchestration plugin — GoalRun store + status handler ──
	// 2026-08-27: restored from deployed build 298201fe0. d2cbaf88b
	// collapsed the goalrun + goalintegration wiring block — the
	// handlers package and the goalrun/goalintegration domains were both
	// still importable, but main() never instantiated them, so explicit
	// /api/goal/* requests returned 404 and the orchestration plugin
	// failed open with no lease owner. Migration 554 must be deployed
	// before this path can persist GoalRun rows; without a configured
	// store, the goalintegration layer returns ErrInvalidGoal (fail-closed)
	// and clients get 400 on explicit goal requests.
	var goalrunStore *goalrun.Store
	if dbConn != nil && dbConn.Enabled() && dbConn.Pool() != nil {
		goalrunStore = goalrun.NewStore(dbConn.Pool())
	}
	goalRunHandler := handlers.NewGoalRunHandler(goalrunStore, slog.Default())
	goalIntegrator := goalintegration.New(goalintegration.Config{
		Store:      goalrunStore,
		LeaseOwner: "gateway-" + cfg.Listen,
	})
	chatHandler.SetGoalIntegrator(goalIntegrator)
	slog.Info("goal integration initialised",
		"store_configured", goalIntegrator.IsConfigured(),
	)

	// Health handler with database and Redis status checking (2026-07-08)
	// Pass db and redis connections for health checks (will be updated with redis later)
	var dbPinger interface{ Ping(context.Context) error }
	var redisPinger interface{ Ping(context.Context) error }
	if dbConn != nil && dbConn.Pool() != nil {
		dbPinger = dbConn.Pool()
	}
	healthHandler := streaming.NewHealthHandler(cm, lim, upClient.Proxy(), dbPinger, redisPinger)
	healthHandler.SetRuntimeIdentity(cfg.RuntimeRole, cfg.Listen)
	// lite storage mode: PostgreSQL is bypassed by design — nil dbPinger must
	// not pin /healthz ready=false and /readyz 503 forever (audit B1).
	// Only flip the optional flag when PG is actually disabled; otherwise a
	// half-initialized dbConn (e.g. ensure still running on a large table)
	// would let /readyz return 200 while DB queries fail downstream.
	if dbConn == nil || !dbConn.Enabled() {
		healthHandler.SetDepsOptional(true)
	}

	modelsHandler := streaming.NewModelsHandler()
	messagesHandler := streaming.NewMessagesHandler(chatHandler)
	responsesHandler := streaming.NewResponsesHandler(chatHandler)
	// EmbeddingsHandler 在 providerClient 就绪后初始化（见 ~SetAuth 区）。
	var embeddingsHandler *streaming.EmbeddingsHandler
	// 2026-10-03 音频端点轮：/v1/audio/transcriptions、/v1/audio/speech 与
	// /v1/mcp 共享一个 AudioService（候选解析 + 上游适配 + 鉴权）。同
	// embeddings，在 providerClient + upClient 就绪后初始化。
	var audioService *streaming.AudioService
	var audioTranscriptionsHandler *streaming.AudioTranscriptionsHandler
	var audioSpeechHandler *streaming.AudioSpeechHandler
	var audioMCPHandler *streaming.AudioMCPHandler
	// 2026-10-06 ASR 多模型轮：refine/analyze 转写后处理二件套，与
	// /v1/audio/* 共享 AudioService 鉴权；LLM 步骤走环回 chat 面。
	var audioTransformHandler *streaming.AudioTransformHandler
	// 2026-11-26 语音流式轮：/v1/audio/converse 级联语音会话（ASR → 环回
	// chat → TTS 一次调用串成多轮语音对话），与 /v1/audio/* 共享
	// AudioService。
	var audioConverseHandler *streaming.ConverseHandler
	// 2026-10-26 多模态标准接口轮：文本加工三件套（标题总结 / 内容总结 /
	// 任务分类），LLM 编排经环回 chat 面，与 refine/analyze 同款鉴权。
	var summarizeHandler *streaming.SummarizeHandler
	// 2026-10-08 Phase C：OpenAI 兼容 /v1/images|/v1/videos generations 骨架。
	var imagesGenerationsHandler *streaming.ImagesGenerationsHandler
	var videosGenerationsHandler *streaming.VideosGenerationsHandler

	// ── Tenant model policy (Round 48, 2026-06-21) ─────────────────
	// Single Checkerr singleton shared by streaming.ChatHandler (hot
	// path enforcement) and admin.Handler (write-path Invalidate).
	// Pre-warm at startup so the first request doesn't pay the
	// singleflight reload cost.
	var modelPolicy *modelpolicy.Checker
	if dbConn != nil && dbConn.Enabled() {
		modelPolicy = modelpolicy.New(dbConn.Pool())
		chatHandler.SetModelPolicy(modelPolicy)
		warmupCtx, warmupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := modelPolicy.ReloadAll(warmupCtx); err != nil {
			slog.Warn("model_policy: startup pre-warm failed (will lazy-load)",
				"error", err)
		} else {
			slog.Info("model_policy: pre-warm complete")
		}
		warmupCancel()
	} else {
		slog.Info("model_policy: disabled (no DB)")
	}

	// ── Redis (sessions + credential fp slots + pending response cache) ─
	var sessionMgr *session.Manager
	var fpSlotRedis *redis.Client
	var pendingStore *pending.Store
	var redisClientForCache *session.RedisClient
	var routingExec *executors.Executor
	var supplierAttemptRecorder reconciliation.AttemptStore
	var routingRouter *executors.Router
	var contextLimitUpdateQueue *executors.ContextLimitUpdateQueue
	var stateManager *credentialstate.Manager // 2026-06-30: credential×model state manager
	var lastSystemSession *session.LastSystemSessionIndex
	var sessionPref *session.SessionPreference
	// reqProbeCoord (2026-09-21) 请求侧异常探测（参数剔除/模式回退重试 +
	// 记录）。按部署模式选存储：Redis 可用 → RedisStore（跨重启保留，
	// Full 形态），否则 MemoryStore（lite 形态，重启清零）。装配在
	// executor 构造前，注入点两处：routingExec.RequestProbe 与
	// adminHandler.SetRequestAnomalyStore。
	var reqProbeCoord *reqprobe.Coordinator
	// paramLedger (2026-09-22) 参数协商账本：见 executor 构造段的装配说明。
	var paramLedger *paramledger.Ledger
	// 2026-07-28 request-flow Step 3 (spec §6.3 + Step 3): session_state_init
	// 返回的 DBWriter 需要在 telemetryClient.Stop 之后、pools.CloseAll 之前
	// 显式 Stop（flush 排空）。声明为函数级变量以便 shutdown goroutine 访问；
	// DBWriter.Stop 已具备 idempotent 语义（sync.Once），与 init 处的 defer
	// c.DBWriter.Stop() 安全共存，不会 panic on close-of-closed-channel。
	var sessionStateForShutdown *SessionStateComponents
	// sessionV2Writer is the V2 sessions shadow writer; Stop() drains its
	// lifecycle-managed aggregate goroutine (spec §6.3). It is constructed when
	// the DB pool is available; the persisted hook applies live feature flags.
	var sessionV2Writer *v2.SessionWriterV2
	var sessionCacheV2ForShutdown *v2.SessionCacheV2
	// sessionAggregateOutboxReaperForShutdown — audit-data-closure-C
	// (2026-08-31): durable retry for session aggregate snapshot updates.
	// Started after dbConn is ready; stopped before pools.CloseAll so its
	// final tick can still reach the DB.
	var sessionAggregateOutboxReaperForShutdown any
	// sessionBodiesCleanupForShutdown — W1.4 hourly body retention cleaner.
	var sessionBodiesCleanupForShutdown any
	// sessionDigestBackfillForShutdown — turn-digest 第二阶段 (2026-09-04):
	// 后台回填 session_turns.digest jsonb envelope（存量 NULL 行）。与 reaper
	// 同一生命周期：dbConn 就绪后启动，pools.CloseAll 前排空 in-flight 批。
	var sessionDigestBackfillForShutdown any
	// sessionRequestStatusBackfillForShutdown — request_status 存量回填
	// (migration 823, 2026-10-04, 审计 §9.155/§9.156)：把
	// _request_logs.request_status 批量复制进 session_turns.request_status。
	// 退役 _request_logs 之后源表不复存在，存量标签就此定格，所以「回填
	// 完成」是退役的前置条件（决策表 D9 第四条）。
	// 作业在 _request_logs 消失时安静停摆（不再重试、不刷 ERROR）。
	// 与 digest 同一生命周期：dbConn 就绪后启动，pools.CloseAll 前排空。
	var sessionRequestStatusBackfillForShutdown any
	// sessionMirrorOutboxReaperForShutdown — spec §12 GAP 2 closure (migration
	// 712, 2026-09-15): durable replay for failed sessionv2mirror shadow
	// writes. Same lifecycle as the aggregate outbox reaper.
	var sessionMirrorOutboxReaperForShutdown any
	// routingOptimizerForShutdown — P2.2 Track B: 优雅关闭时在 DB pool
	// 关闭前排空异步反馈批量队列（FlushFeedback）。buildRoutingOptimizer
	// 成功时（ROUTING_OPT_ENABLED=true 且有 DB pool）非 nil，否则保持 nil
	// （关闭路径零开销）。
	var routingOptimizerForShutdown *routingopt.RealOptimizer
	// piAgentStopForShutdown — 2026-11-17 第57增量：PI collector/worker 的
	// 停机闭环（先 Stop worker、再 cancel ctx），在 piSQLDB 关闭**之前**执行；
	// 装配块内赋值，nil = 未装配（关闭路径零开销）。
	var piAgentStopForShutdown func()
	// 2026-09-14 R28 #16: lite 模式（storageRt.liteMode()）按策略禁用 Redis——
	// 主 Config 在上方 env 收口之前已完成解析，cfg.RedisAddr 可能仍残留值，
	// 此处以 !liteMode() 为准做二次门控（full 热区装配 P3 的 runtime 非 nil
	// 但不是 lite，Redis 必须照常装配——它是 L2 治理缓存）；跳过本段后
	// sessionMgr 等保持 nil，走与"Redis 未配置/不可达"一致的既有降级路径。
	if cfg.RedisAddr != "" && !storageRt.liteMode() {
		redisClient := session.NewRedisClient(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
		// 2026-09-04 availability: bounded boot-ping retry so a Redis that
		// comes up slightly after the gateway (container ordering, short
		// failover) does not disable sessions/URSM for the process lifetime.
		pingErr := pingRedisWithBootRetry(redisClient,
			bootRetryBudgetEnv("LLM_GATEWAY_REDIS_BOOT_RETRY_SECONDS", 30*time.Second))
		if pingErr == nil {
			pendingTTL := time.Duration(cfg.PendingTTLSeconds) * time.Second
			sessionMgr = session.NewManager(redisClient, sessionTTL)
			chatHandler.SetSessionGetter(sessionMgr)
			redisClientForCache = redisClient
			// P1-15 fix (2026-08-28): Configure connection pool for fpSlotRedis
			// 2026-11-28: Increased timeouts for production stability
			fpSlotRedis = redis.NewClient(&redis.Options{
				Addr:            cfg.RedisAddr,
				Password:        cfg.RedisPassword,
				DB:              cfg.RedisDB,
				PoolSize:        100,
				MinIdleConns:    10,
				ConnMaxIdleTime: 5 * time.Minute,
				PoolTimeout:     10 * time.Second, // Increased from 2s to 10s
				DialTimeout:     5 * time.Second,  // Connection establishment timeout
				ReadTimeout:     3 * time.Second,  // Per-command read timeout
				WriteTimeout:    3 * time.Second,  // Per-command write timeout
			})
			pendingStore = pending.NewStore(fpSlotRedis, pendingTTL)
			lastSystemSession = session.NewLastSystemSessionIndex(redisClient)
			sessionPref = session.NewSessionPreference(redisClient)
			slog.Info("session manager enabled", "redis", cfg.RedisAddr, "ttl_hours", cfg.SessionTTLHours)

			// ── Redis Lua 脚本预热 (2026-08-27 P1, Redis 审计) ──────────
			// Redis commandstats 显示 EVALSHA 失败率 3.4% (1184/34469)：
			// SCRIPT FLUSH / Redis 重启后脚本缓存失效，首次调用回退 EVAL
			// 需传输完整脚本源码 (record_request.lua 达 11,469 字节)。
			// 启动时 SCRIPT LOAD 预热，让首次请求即命中 SHA 路径。
			// 非致命：失败时 go-redis Script.Run 仍会在 NOSCRIPT 时自动
			// 重新上传，只是预热优化未生效 (gauge=0 可观测)。
			preloadCtx, preloadCancel := context.WithTimeout(context.Background(), 10*time.Second)
			if _, err := ursmstore.PreloadScripts(preloadCtx, redisClient.Client()); err != nil {
				slog.Warn("redis: ursm lua script preload failed (will EVAL-fallback lazily)", "error", err)
				metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedFailed)
			} else {
				metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedOK)
			}
			preloadCancel()
			for name, size := range ursmstore.ScriptSizes() {
				metrics.RedisLuaScriptSizeBytes.WithLabelValues(name).Set(float64(size))
			}

			// Update health handler with Redis connection (2026-07-08)
			healthHandler.SetRedis(redisClient)
		} else {
			// Redis 配了 addr 但 ping 失败：和未配置区分开，preload=0
			// (Redis 可达但预加载失败) 而非 -1 (未配置 sentinel)。
			metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedFailed)
			slog.Warn("session manager: redis ping failed", "error", pingErr)
		}
	} else {
		// Redis 完全未配置：使用 -1 作为 sentinel 让 Prometheus query
		// 能区分"未启用"和"启用但预加载失败" (后者 = 0)。
		// 脚本体积仍设上 — ScriptSizes() 是静态的，运维可据此评估
		// 启用 Redis 后的潜在带宽成本。
		metrics.RedisLuaScriptPreloaded.WithLabelValues("ursm").Set(metrics.RedisLuaScriptPreloadedDisabled)
		for name, size := range ursmstore.ScriptSizes() {
			metrics.RedisLuaScriptSizeBytes.WithLabelValues(name).Set(float64(size))
		}
		slog.Warn("session manager disabled (no LLM_GATEWAY_REDIS_ADDR)")
	}

	// RequestJourney and the executor share one hot-reload source so queue
	// capacities and retry settings observe the same configuration snapshot.
	var executorHotConfig *hotconfig.Config
	if dbConn != nil && dbConn.Enabled() {
		executorHotConfig = hotconfig.New(dbConn.Pool())
		if err := executorHotConfig.Start(context.Background()); err != nil {
			slog.Warn("executor hotconfig disabled", "error", err)
			executorHotConfig = nil
		} else {
			defer executorHotConfig.Stop()
		}
	}

	// requestjourney.LoadConfig accepts an interface. Do not pass a nil
	// *hotconfig.Config directly: it becomes a non-nil typed interface and
	// dereferences during cold/no-DB local startup.
	journeyConfig := requestjourney.DefaultConfig()
	if executorHotConfig != nil {
		journeyConfig = requestjourney.LoadConfig(executorHotConfig)
	}
	journeyProjection := requestjourney.NewProjection(journeyConfig)
	journeyInstanceID := stableGatewayInstanceID()
	var journeyRedisStore *requestjourney.RedisStore
	if redisClientForCache != nil {
		journeyRedisStore = requestjourney.NewRedisStore(redisClientForCache.Client(), journeyConfig)
	} else {
		journeyRedisStore = requestjourney.NewRedisStore(nil, journeyConfig)
	}
	var journeyRepository *requestjourney.PostgresRepository
	if dbConn != nil && dbConn.Enabled() {
		journeyRepository = requestjourney.NewPostgresRepository(dbConn.Pool())
	} else {
		journeyRepository = requestjourney.NewPostgresRepository(nil)
	}
	if dbConn != nil && dbConn.Enabled() {
		journeyObservationOutbox = requestjourney.NewObservationOutbox(
			dbConn.Pool(), journeyRepository, journeyRedisStore, journeyInstanceID,
		)
		if journeyObservationOutbox != nil {
			journeyObservationOutbox.Start()
		}
	}
	var journeyRecorder *requestjourney.Recorder
	if journeyObservationOutbox != nil {
		journeyRecorder = requestjourney.NewDurableRecorder(journeyProjection, journeyObservationOutbox, journeyRedisStore)
	} else {
		journeyRecorder = requestjourney.NewRecorder(journeyProjection, journeyRedisStore, journeyRepository)
	}
	journeyRecorder.SetErrorHandler(func(err error) {
		slog.Warn("request journey observation degraded", "error", err)
	})
	journeyQueryService := requestjourney.NewQueryService(journeyRedisStore, journeyRepository, journeyProjection, journeyConfig)
	journalSnapshotStore := dispatch.NewInMemoryJournalStore(10000)
	chatHandler.SetRequestJourney(journeyRecorder, journeyInstanceID)
	gatewayRequestJourneySink = newDispatchJourneyAdapter(journeyRecorder)
	// Terminal journal snapshots are retained in a bounded, tenant-scoped
	// diagnostic read model and bridged into RequestJourney events.
	var journalSnapshotReceipt *requestjourney.JournalSnapshotReceiptStore
	if dbConn != nil && dbConn.Enabled() {
		journalSnapshotReceipt = requestjourney.NewPostgresJournalSnapshotReceiptStore(dbConn.Pool(), journalSnapshotReceiptOwner(journeyInstanceID))
	}
	gatewayRequestJourneyJournalSink = newDispatchJourneyJournalAdapterWithReceipt(journeyRecorder, journeyInstanceID, journalSnapshotReceipt, journalSnapshotStore)
	slog.Info("request journey recorder wired",
		"gateway_instance_id", journeyInstanceID,
		"durable_outbox", journeyObservationOutbox != nil,
		"redis", redisClientForCache != nil,
		"postgres", dbConn != nil && dbConn.Enabled(),
		"total_capacity", journeyConfig.TotalRequestCapacity,
		"per_model_capacity", journeyConfig.PerModelCapacity,
		"per_node_capacity", journeyConfig.PerNodeCapacity)

	// URSM v2 starts authoritative by default. The ready gate remains closed
	// until legacy state bootstrap and full coverage validation complete; off,
	// shadow, and canary remain explicit diagnostic or rollback modes.
	//
	// 2026-09-04 availability policy: when a mode that requires Redis or
	// PostgreSQL boots without them (or its synchronous bootstrap fails), the
	// gateway degrades URSM v2 to ModeOff — the legacy routing path, i.e. the
	// documented rollback — and keeps serving instead of aborting the process.
	// Set URSM_V2_STRICT_DEPS=true to restore the pre-2026-09 fail-fast
	// behaviour for operators who prefer the process to die (and be restarted
	// elsewhere by the orchestrator) rather than serve legacy routing.
	var ursmV2Mgr *ursmv2.Manager
	ursmV2Cfg := ursmv2.LoadFromEnv()
	if err := ursmV2Cfg.Validate(); err != nil {
		slog.Error("ursm.v2: invalid startup configuration", "error", err)
		return
	}
	ursmStrictDeps := envBool("URSM_V2_STRICT_DEPS", false)
	ursmDepsRefused := ""
	if ursmV2Cfg.StrictCanary {
		switch {
		case redisClientForCache == nil:
			ursmDepsRefused = "strict canary requires reachable isolated Redis"
		case dbConn == nil || !dbConn.Enabled():
			ursmDepsRefused = "strict canary requires reachable isolated PostgreSQL"
		case envBoolOff("LLM_GATEWAY_PROBE_QUEUE_ENABLED") || !useNewProbeMode():
			ursmDepsRefused = "strict canary requires durable probe queue and LLM_GATEWAY_USE_NEW_PROBE_MODE=true"
		}
	}
	// Shadow 模式也需要 PostgreSQL 进行影子写入，Authoritative 模式同样依赖
	if ursmDepsRefused == "" && (ursmV2Cfg.Mode == ursmv2api.ModeShadow || ursmV2Cfg.Mode == ursmv2api.ModeAuthoritative) {
		switch {
		case redisClientForCache == nil:
			ursmDepsRefused = fmt.Sprintf("mode %s requires reachable Redis", ursmV2Cfg.Mode)
		case dbConn == nil || !dbConn.Enabled():
			ursmDepsRefused = fmt.Sprintf("mode %s requires reachable PostgreSQL", ursmV2Cfg.Mode)
		}
	}
	// Authoritative cutover must be recoverable by systemmonitor; without the
	// monitor the process would serve a full cutover with no automatic gate
	// close/reopen support, so it is treated as a failed dependency too.
	if ursmDepsRefused == "" && ursmV2Cfg.Mode == ursmv2api.ModeAuthoritative && os.Getenv("LLM_GATEWAY_SYSTEM_MONITOR_ENABLED") != "true" {
		ursmDepsRefused = "authoritative mode requires LLM_GATEWAY_SYSTEM_MONITOR_ENABLED=true"
	}
	if ursmDepsRefused != "" {
		if ursmStrictDeps {
			slog.Error("ursm.v2: refusing to start (URSM_V2_STRICT_DEPS set)", "reason", ursmDepsRefused)
			return
		}
		slog.Error("ursm.v2: dependency unavailable, degrading to ModeOff and continuing on legacy routing",
			"requested_mode", ursmV2Cfg.Mode,
			"reason", ursmDepsRefused,
			"hint", "set URSM_V2_STRICT_DEPS=true to fail fast instead of serving degraded",
		)
		ursmV2Cfg.Mode = ursmv2api.ModeOff
	}
	// ursmV2Redis is the exact client the v2 manager was constructed on, and
	// the exact client the coverage bootstrap must use.
	//
	// 2026-10-04 (db14 migration incident): bootstrap.Apply used to be handed
	// redisClientForCache — the *gateway* client. As soon as URSM_V2_REDIS_DB
	// pointed at a dedicated db, Apply wrote every node hash and the coverage
	// manifest into the gateway db while the manager validated coverage in the
	// dedicated one, so authoritative startup could never converge and always
	// degraded to ModeOff. Reads and writes of one subsystem must not be able
	// to drift onto two different databases, so the client is captured here and
	// both consumers are wired from this single value.
	var ursmV2Redis *redis.Client
	if redisClientForCache != nil {
		// 2026-10-03: URSM 可用独立 db（URSM_V2_REDIS_DB）。
		//
		// 起因是 persist writer 的全键空间 SCAN：它要扫完整个 db 才能找齐
		// ~1.3K 个 URSM 节点，而共享 db2 意味着要走过 ~158 万个会话键。
		// 实测完整遍历 12.95s–30.40s（强负载相关），而预算只有 30s
		// —— 于是快照时好时坏。独立 db 上同一动作实测 ~0.11s。
		//
		// 留空（RedisDB == -1）或与网关相同时，沿用共享 client，行为与今天完全一致。
		ursmRedis := redisClientForCache
		if ursmV2Cfg.RedisDB >= 0 && ursmV2Cfg.RedisDB != cfg.RedisDB {
			dedicated := session.NewRedisClient(cfg.RedisAddr, cfg.RedisPassword, ursmV2Cfg.RedisDB)
			if err := pingRedisWithBootRetry(dedicated,
				bootRetryBudgetEnv("LLM_GATEWAY_REDIS_BOOT_RETRY_SECONDS", 30*time.Second)); err != nil {
				// 拿不到连接就不切换：回落到共享 client，行为与配置前一致。
				// 宁可慢，也不能让 URSM 因为一个新 db 不可达而整体失效。
				slog.Warn("ursm.v2: dedicated redis db unreachable, falling back to shared client",
					"db", ursmV2Cfg.RedisDB, "gateway_db", cfg.RedisDB, "error", err)
			} else {
				ursmRedis = dedicated
				slog.Info("ursm.v2: using dedicated redis db",
					"db", ursmV2Cfg.RedisDB, "gateway_db", cfg.RedisDB)
			}
		}
		ursmV2Redis = ursmRedis.Client()
		ursmV2Mgr = ursmv2.New(ursmv2.Dependencies{
			Redis:  ursmV2Redis,
			Config: ursmV2Cfg,
		})
		// Shadow and canary cannot reject a route before their own guarded
		// planning branches, so they may open immediately. Authoritative starts
		// closed even if a prior shadow instance left meta:ready=1; the coverage
		// manifest below is the only path that can open its gate.
		if ursmV2Cfg.Mode == ursmv2api.ModeShadow || ursmV2Cfg.Mode == ursmv2api.ModeCanary {
			if err := ursmV2Mgr.SetReady(context.Background(), true); err != nil {
				slog.Warn("ursm.v2: ready set failed", "error", err)
			}
		} else if ursmV2Cfg.Mode == ursmv2api.ModeAuthoritative {
			if err := ursmV2Mgr.SetReady(context.Background(), false); err != nil {
				slog.Error("ursm.v2: authoritative startup could not close ready gate", "error", err)
			}
		}
		slog.Info("ursm.v2 manager constructed",
			"mode", ursmV2Mgr.Mode(),
			"ready", ursmV2Mgr.Ready(context.Background()),
			"shadow_double_write", ursmV2Cfg.ShadowDoubleWrite,
			"shadow_sample_rate", ursmV2Cfg.ShadowSampleRate)
		// 会话优化 v4 (T5/P1-6): URSM 快恢复参数（cool/node-TTL/退避封顶）
		// 与镜像宽限档接入 settings_kv 热更新（键 llmgw_ursm_*）。
		if executorHotConfig != nil {
			ursmV2Mgr.SetHotConfig(executorHotConfig)
		}
	} else {
		slog.Info("ursm.v2 manager disabled (no redis client)")
	}

	// Startup migration is asynchronous only for non-authoritative compatibility
	// modes. A full cutover verifies coverage synchronously before the server can
	// begin accepting traffic.
	if redisClientForCache != nil && ursmV2Mgr != nil && ursmV2Mgr.Mode() != ursmv2api.ModeOff {
		if ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative {
			// ursmV2Redis is non-nil whenever ursmV2Mgr is; the two are
			// constructed together above. Passing the manager's own client is
			// what keeps bootstrap writes and coverage validation on one db.
			result, bootstrapErr := applyBootstrapWithRetry(dbConn.Pool(), ursmV2Redis, ursmV2Cfg)
			if bootstrapErr != nil {
				if ursmStrictDeps {
					slog.Error("ursm.v2: authoritative startup refused; legacy bootstrap failed", "error", bootstrapErr)
					return
				}
				slog.Error("ursm.v2: authoritative bootstrap failed, degrading to ModeOff and continuing on legacy routing",
					"error", bootstrapErr,
					"attempts", bootstrapAttempts,
					"hint", "set URSM_V2_STRICT_DEPS=true to fail fast instead of serving degraded",
				)
				ursmV2Cfg.Mode = ursmv2api.ModeOff
				ursmV2Mgr = nil
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				count, warmupErr := ursmV2Mgr.WarmupFromCoverage(ctx)
				cancel()
				if warmupErr != nil {
					if ursmStrictDeps {
						slog.Error("ursm.v2: authoritative startup refused; coverage validation failed", "error", warmupErr)
						return
					}
					slog.Error("ursm.v2: coverage validation failed, degrading to ModeOff and continuing on legacy routing",
						"error", warmupErr,
						"hint", "set URSM_V2_STRICT_DEPS=true to fail fast instead of serving degraded",
					)
					ursmV2Cfg.Mode = ursmv2api.ModeOff
					ursmV2Mgr = nil
				} else {
					slog.Info("ursm.v2: authoritative gate opened after bootstrap and coverage validation",
						"node_count", count,
						"bootstrap_total", result.Total,
						"bootstrap_written", result.Written,
						"bootstrap_skipped", result.Skipped)
				}
			}
		} else {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				n, err := ursmcache.MigrateFpSlotsNodeStates(ctx, ursmV2Redis)
				if err != nil {
					slog.Warn("fpslots node-state migration failed", "error", err)
					return
				}
				if n > 0 {
					slog.Info("fpslots node states migrated to ursm:v2", "count", n)
				}
			}()
		}
	}

	// 2026-10-11 (154 fleet-wide park incident): healthy pairs are parked in
	// node_probe_state for 30 days by the probe-volume policy, so nothing
	// refreshes their URSM v2 node keys when request telemetry goes quiet —
	// the T4 fail-closed read then filters every candidate and requests park
	// for up to 5h. The reconciler re-writes DB-verified healthy pairs whose
	// URSM v2 view reads unavailable, at probe priority with the 7h TTL floor.
	// Disabled via settings_kv ursm.healthy_reconcile_interval_seconds <= 0.
	if ursmV2Mgr != nil && dbConn != nil && dbConn.Enabled() {
		bg.NewUrsmlHealthyKeyReconciler(ursmV2Mgr, dbConn.Pool()).Start(context.Background())
	}

	// URSM v2 persist writer snapshots live v2 state for audit. Off mode
	// never scans a leftover namespace; shadow starts persistence only when
	// its outcome double-write is enabled.
	var persistWriterStop context.CancelFunc
	if ursmV2Mgr != nil && dbConn != nil && dbConn.Enabled() {
		persistEnabled := ursmV2Cfg.ResolvePersistEnabled()
		if persistEnabled {
			persistWriter := persist.New(ursmV2Redis, ursmV2Cfg.RedisKeyPrefix, dbConn.Pool())
			persistInterval := time.Duration(ursmV2Cfg.PersistIntervalSec) * time.Second
			if persistInterval == 0 {
				persistInterval = 60 * time.Second // default 1 minute
			}

			// 2026-07-22: 使用可取消的 context 支持 graceful shutdown
			persistCtx, cancel := context.WithCancel(context.Background())
			persistWriterStop = cancel

			go func() {
				defer cancel()
				ticker := time.NewTicker(persistInterval)
				defer ticker.Stop()

				// 2026-10-06（§10.61）：连续失败计数。
				// 之前 flush 失败只记 Warn，于是 62 小时里 701 次写入全丢
				// 却没有一次告警；而单次抖动与永久停摆在同一条 Warn 里
				// 也根本分不出来。成功一次即清零。
				flushFailStreak := 0

				// yieldedToPeer 记录本实例当前是否在让位，仅用于让「角色切换」
				// 各打一条日志（首次让位 / 恢复写入）。让位本身不记 streak。
				yieldedToPeer := false

				// 2026-10-18（§10.110.55）：一轮 Collect+Flush 的预算与耗时
				// 在 persist.RunCycle 里集中编排。
				// 默认 Preset=false ⇒ 与改动前**同构**（两阶段共用同一个 ctx，
				// 总预算仍是 30s），只多出 collect_took / flush_budget 两个观测值
				// —— §40 §四要的正是这两个数，此前任何日志里都没有。
				// ⚠️ 不要单独打开 Preset：实测它会**减少**写入量（Collect 超时
				// 时 return nil, err，一行都交不出来），详见 persist/cycle.go 头注释。
				cycleTimeouts := persist.CycleTimeoutsFromEnv()

				// 2026-10-18（§10.110.61）：跨实例写入者守卫。
				// 实测这张表有三个并发写入者（245@8781 / 154@8782 /
				// 245@8782 残留），跑两个进程那台机 persist 成功率只有 15~17%。
				// 守卫保证同一时刻只有一个写入者；URSM_V2_PERSIST_WRITER_GUARD=0
				// 可关（关掉即恢复三写入者，仅供回退）。
				writerGuardOn := os.Getenv("URSM_V2_PERSIST_WRITER_GUARD") != "0"
				var writerLocker persist.WriterLocker
				if writerGuardOn {
					writerLocker = persist.NewPgWriterLocker(dbConn.Pool())
				}

				for {
					select {
					case <-ticker.C:
						var outcome persist.CycleOutcome
						if writerGuardOn {
							outcome = persist.RunCycleGuarded(persistCtx, persistWriter, writerLocker, cycleTimeouts)
						} else {
							outcome = persist.RunCycle(persistCtx, persistWriter, cycleTimeouts)
						}

						// 让位是**预期行为**，不是失败：既不计入 streak 也不打 Warn。
						// 但角色切换（开始/停止让位）各打一次 Info —— 否则
						// 「谁在写」在日志里完全不可见，而那正是 §10.110.60 里
						// 陈旧槽位抢到锁就静默接管的风险面。
						if outcome.YieldedToPeer {
							if !yieldedToPeer {
								slog.Info("ursm.v2: persist writer yielded to peer",
									"note", "another instance is the snapshot writer; this instance idles")
							}
							yieldedToPeer = true
							continue
						}
						if yieldedToPeer {
							slog.Info("ursm.v2: persist writer resumed",
								"note", "peer stopped writing; this instance took the snapshot lock")
							yieldedToPeer = false
						}

						if outcome.CollectErr != nil {
							slog.Warn("ursm.v2: persist collect failed",
								"error", outcome.CollectErr,
								"collect_took", outcome.CollectTook,
								"preset", outcome.PresetApplied)
							continue
						}
						if outcome.FlushErr != nil {
							flushFailStreak++
							lvl, msg, args := ursmPersistFlushFailure(flushFailStreak, outcome.FlushErr)
							args = append(args,
								"collect_took", outcome.CollectTook,
								"flush_budget", outcome.FlushBudget,
								"preset", outcome.PresetApplied,
								"guard", outcome.GuardState())
							slog.Log(persistCtx, lvl, msg, args...)
						} else {
							if flushFailStreak > 0 {
								slog.Info("ursm.v2: persist flush recovered",
									"after_streak", flushFailStreak, "rows", outcome.Rows)
							}
							flushFailStreak = 0
							slog.Debug("ursm.v2: persist flushed", "rows", outcome.Rows)
						}

					case <-persistCtx.Done():
						slog.Info("ursm.v2: persist writer stopped")
						return
					}
				}
			}()
			slog.Info("ursm.v2: persist writer started", "interval_sec", persistInterval.Seconds())
		} else {
			slog.Info("ursm.v2: persist writer disabled", "mode", ursmV2Cfg.Mode,
				"shadow_double_write", ursmV2Cfg.ShadowDoubleWrite)
		}
	}

	// 快照保留清理独立于 URSM v2 mode / persist writer 的启用状态接线：
	// shadow 未开 double-write 时 persist 不落盘，但历史残留行仍需回收，
	// 且清理本身不依赖 Redis（容量基线 §5 门禁项 1 的解除条件）。
	if dbConn != nil && dbConn.Enabled() {
		retentionCfg := persist.SnapshotRetentionConfigFromEnv()
		snapshotRetentionWorker = persist.NewSnapshotRetentionWorker(dbConn.Pool(), retentionCfg)
		if !snapshotRetentionWorker.Disabled() {
			// ★ 打实际生效的 Retention，而不只是「启用了」。
			//   留存档位漂移的真实触发路径是「env 丢失/被清空 ⇒ 静默回落默认值」，
			//   只在启动时留一行，就能在事后分辨当前窗口是配置来的还是兜底来的
			//   （设计文档 2026-10-04-ursm-snapshot-partitioning-design.md §9 Finding E 建议）。
			slog.Info("ursm.v2: snapshot retention worker starting",
				"retention", retentionCfg.Retention.String(), "batch_size", retentionCfg.BatchSize,
				"cleanup_window", retentionCfg.MaxCleanupWindow.String(),
				"source", retentionSource(retentionCfg))
			snapshotRetentionWorker.Start()
		} else {
			slog.Info("ursm.v2: snapshot retention disabled (URSM_SNAPSHOT_RETENTION_DAYS<=0)")
		}
	}

	// URSM v2 cache stores (Tasks 1-5): 进程 LRU 镜像 + Redis 权威源。
	// 仅在 redis 可用时构造; nil 时下游 SetRedisStore 接受 nil 退化为旧行为。
	// NodeMirror 不在此构造 — 它在 Task 10 才接入 FilterAndScore 读路径,
	// 现在构造会产生 unused lint。stickyStore/intentStore 在下方注入双写。
	var (
		stickyStore *ursmcache.StickyStore
		intentStore *ursmcache.IntentStore
	)
	if ursmV2Redis != nil {
		stickyStore = ursmcache.NewStickyStore(ursmV2Redis, 100000, time.Hour)
		intentStore = ursmcache.NewIntentStore(ursmV2Redis, 50000, time.Minute)
	}

	// V2-P3.2: turn_logs aggregator — flushes 24h-TTL per-stage logs into
	// public.sessions.turn_logs_summary and deletes the source rows.
	// 5-minute polling, runs only when DB is enabled.
	if dbConn != nil && dbConn.Enabled() {
		turnLogsCtx, turnLogsCancel := context.WithCancel(context.Background())
		defer turnLogsCancel()
		turnLogsAgg := NewTurnLogsAggregator(dbConn.Pool())
		go func() {
			defer turnLogsCancel()
			ticker := time.NewTicker(5 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-turnLogsCtx.Done():
					slog.Info("turn_logs aggregator stopped")
					return
				case <-ticker.C:
					// Extracted to TurnLogsAggregator.PendingSessions so the
					// selection order is testable; it used to be an inline
					// query here with no ORDER BY (critical audit 2026-09-27).
					pending, err := turnLogsAgg.PendingSessions(turnLogsCtx, 100)
					if err != nil {
						slog.Warn("turn_logs aggregator: poll query failed", "err", err)
						continue
					}
					for _, k := range pending {
						if aggErr := turnLogsAgg.AggregateAndFlush(turnLogsCtx, k.TenantID, k.SessionID); aggErr != nil {
							slog.Warn("turn_logs aggregator: flush failed", "tenant", k.TenantID, "session", k.SessionID, "err", aggErr)
						}
					}
				}
			}
		}()
		slog.Info("turn_logs aggregator started", "interval_sec", (5 * time.Minute).Seconds())
	}

	fpSlots := credentialfpslot.New(credentialfpslot.Config{
		DefaultLimit:       cfg.DefaultCredentialConcurrency,
		Enabled:            cfg.EnableCredentialFpSlots,
		ActiveGateSeconds:  cfg.CredentialFpSlotActiveGateSeconds,
		ReclaimIdleSeconds: cfg.CredentialFpSlotReclaimIdleSeconds,
	}, fpSlotRedis)

	// 2026-06-23: enable background idle-slot reclaim.
	// 2026-06-24: reclaim config is now derived from Config.ReclaimIdleSeconds
	// (independent from the in-line Acquire-time active gate). Without
	// reclaim, slots that have been silent past ReclaimIdleSeconds but
	// have no incoming traffic would stick around for the full 30-min
	// Redis TTL, blocking later arrivals that would otherwise be eligible
	// for an in-line Acquire-time preempt.
	fpSlots.StartReclaim(context.Background())

	// ── Settings registry (Q1: B, Q2: A) ───────────────────────────────
	// Initialise the unified runtime-config registry. Specs registered here
	// become readable via settings.Global.EffectiveValue(scope, key, tenantID).
	// Order matters: must run BEFORE any code that calls LoadMode/LoadFraction
	// (e.g. compression.NewCompressor).
	var providerSettingsResolver *settings.ProviderSettingsResolver
	if dbConn != nil && dbConn.Enabled() {
		settingsDB := settings.NewStoreDB(dbConn.Pool())
		settings.Init(settingsDB)
		for _, sp := range settings.PlatformSpecs() {
			settings.Global.MustRegisterSpec(sp)
		}
		for _, sp := range settings.TenantSpecs() {
			settings.Global.MustRegisterSpec(sp)
		}
		// 2026-07-09: handoff / goal / audit auto-control settings.
		// These are registered UNCONDITIONALLY (regardless of bgDataPlaneOnly)
		// so admins can configure handoff.* / goal.* / auto_control.* via
		// /api/admin/settings + ModulesView even in data-plane-only mode.
		// The actual response-interceptor chain (initGoalControl) is still
		// gated on !bgDataPlaneOnly because it consumes request hot-path
		// CPU; the spec registration here is purely metadata + validation.
		for _, sp := range settings.AutoControlSpecs() {
			s := sp // take a stable address
			if err := settings.Global.RegisterSpec(&s); err != nil {
				slog.Debug("settings: auto_control spec register skipped",
					"key", sp.Key, "error", err)
			}
		}
		slog.Info("settings: registry initialised",
			"platform_specs", len(settings.Global.AllSpecs()),
			"auto_control_specs", len(settings.AutoControlSpecs()))

		// AUDIT-2 / AUDIT-3 (2026-07-12): 启动时同步 rate_limit.enabled 到
		// ratelimit 包内的 atomic.Bool 缓存，热路径不再读 settings KV。
		// 后续通过 admin /api/settings 更新后，由对应的 onChange 回调触发
		// ratelimit.SetRateLimitEnabled(v) 更新缓存。
		syncRateLimitGateFromSettings()
		// 2026-08-11 (479): 同步 dispatch_v2.enabled 到 dispatch 包的 atomic.Bool 缓存。
		syncDispatchGateFromSettings()

		// 2026-07-02: apply persisted log.* settings after the registry is
		// initialized. Keep this independent from the rate-limit gate sync.
		applyLogSettingsToLogging()

		// Phase 3.2: Provider-level settings resolver
		providerSettingsResolver = settings.NewProviderSettingsResolver(dbConn.Pool(), settings.Global)
		defer providerSettingsResolver.Close()
		slog.Info("settings: provider-level resolver initialised")
	} else {
		slog.Info("settings: registry disabled (no DB)")
	}

	if err := validateSessionWriteSafety(dbConn != nil && dbConn.Enabled()); err != nil {
		slog.Error("unsafe request storage configuration", "error", err)
		slog.Error("accepted configurations:\n" + validSessionWriteConfigExamples())
		os.Exit(1)
	}

	// ── Dynamic Timeout Config (Phase 2, 2026-07-23) ────────────────────
	// Initialize TimeoutConfig for adaptive timeout calculation based on
	// context size, historical latency, and network conditions.
	// Hot-reloads config from system_settings table every 30 seconds.
	var timeoutConfig *config.TimeoutConfig
	if dbConn != nil && dbConn.Enabled() {
		timeoutConfig = config.NewTimeoutConfigWithPool(dbConn.Pool(), slog.Default())
		// Graceful shutdown on exit
		defer timeoutConfig.Stop()

		slog.Info("timeout config initialized",
			"mode", timeoutConfig.GetCurrentMode(),
			"base_timeout", timeoutConfig.GetBaseTimeout(),
			"hot_reload_interval", "30s")
	} else {
		slog.Warn("timeout config disabled (no DB), using static timeout from env")
	}

	// Keep executor continuation/retry settings backed by the same hot-reload
	// source used by RequestJourney. Defaults remain active without DB.
	executors.SetHotConfig(executorHotConfig)

	// ── Routing executor (multi-candidate P2C) ──────────────────────────
	providerClient := provider.NewClient()
	if fpSlotRedis != nil {
		providerClient.SetAvailabilityRedis(fpSlotRedis)
		// 2026-11-11（缓存与路由状态即时同步轮）：**跨实例**候选缓存失效桥。
		//   候选计划的内容取决于跨进程共享事实（探测判定：availability_state /
		//   broken_confirmed 裁剪，见 brokenPairExcludeSQL），而判定可能是在
		//   **别的进程**里翻的（蓝绿两槽同时在跑 / 多副本）⇒ 进程内失效不够
		//   ⇒ 别的实例的缓存里那条「已被别处判死的桶」还能再活 30s
		//   ⇒ 表现就是「路由总是命中不可用或失败的供应商桶」。
		//   通道形状与 URSM v2 的节点失效通道同构（见
		//   provider/candidate_cache_invalidation.go 文件头）。
		//   ★ 没有 Redis ⇒ 整条桥不启动 ⇒ 行为退回到「进程内失效 + 30s 上界」。
		provider.StartCandidateCacheInvalidationBridge(context.Background(), providerClient, fpSlotRedis)
	}
	if dbConn != nil && dbConn.Enabled() {
		providerClient.SetDB(dbConn.Pool(), cfg.SecretKey, cfg.CredentialEncryptionKey)
		resolver.SetDB(dbConn.Pool())
	}
	var stickyCache *executors.StickyCache // promoted to function scope so admin.SetHotReloadDeps (later in main) can wire the same instance
	// stickyLoadTrackerForShutdown — R47：提升到函数作用域供停机段 Close
	// sweep goroutine（进程级单例，此前只靠进程退出兜底）。
	var stickyLoadTrackerForShutdown *executors.StickyLoadTracker
	if providerClient.Enabled() {
		stickyCache = executors.NewStickyCache()
		if dbConn != nil && dbConn.Enabled() {
			stickyCache.SetDB(dbConn.Pool())
			if err := stickyCache.RestoreFromDB(context.Background()); err != nil {
				slog.Warn("sticky restore from DB failed", "error", err)
			}
		}
		// URSM v2 双写过渡: 注入 StickyStore (Task 2)。
		// nil(redis 不可用) 时 SetRedisStore 退化为纯内存/DB 旧行为。
		// 2026-09-17: 显式判空再传——typed-nil *StickyStore 会骗过
		// StickyCache 内部的 store != nil 守卫（252 无 Redis 部署实抓）。
		if stickyStore != nil {
			stickyCache.SetRedisStore(stickyStore)
		} else {
			stickyCache.SetRedisStore(nil)
		}
		router := executors.NewRouter(stickyCache, lim)
		if dbConn != nil && dbConn.Enabled() {
			historyCtx, stopHistory := context.WithCancel(context.Background())
			defer stopHistory()
			router.RecentHistory = startRoutingHistory(historyCtx, dbConn.Pool()).Latest
		}
		// 2026-09-09 P0 修复：dispatch 路径绕过 Limiter 的 credential 信号量，
		// 导致 routing 永远按 weight 而不是实时并发分摊。把 PeakCollector
		// 注入 Router.LiveLoad，使 P2C 拿到真正的 in-flight 计数。
		router.LiveLoad = peakCollector
		// P0-A (2026-10-28 两层路由审计 G1): 内存熔断面的恢复时刻接入
		// 路由评分——恢复期渐进回流量（recovery ramp）的信号源之一。
		// cm 与 Executor.Circuit 是同一个 Manager（executor.go:1035），
		// 读写同一份内存状态。
		router.CircuitRecovery = cm
		routingRouter = router

		// 2026-09-19 sticky-session load balancing：每凭据 5 分钟 sticky
		// 会话滑窗 + 最近请求时间信号，接入 P2C 评分（新会话节点选择按
		// 并发容量拉平 sticky 会话数，降低上游并发会话封禁风险）。
		// 无 Redis 部署（252 形态）退化为纯本实例内存窗口。
		stickyLoadTrackerForShutdown = executors.NewStickyLoadTracker()
		stickyLoadTracker := stickyLoadTrackerForShutdown
		if ursmV2Redis != nil {
			stickyLoadTracker.SetStore(ursmcache.NewStickyLoadStore(ursmV2Redis))
		}
		router.StickyLoad = stickyLoadTracker

		// Connect FpSlots to Router for load-aware P2C selection
		router.FpSlots = fpSlots

		// 2026-07-24 Phase 2.3: 启用压力感知路由（通过环境变量控制）
		if os.Getenv("PRESSURE_AWARE_ROUTING") == "true" {
			router.PressureAwareEnabled = true
			slog.Info("pressure-aware routing enabled", "feature", "phase2.3")
		}

		// GW-03 (omni-ref2): 可选路由策略 shadow 评分。仅观测，不改选中候选。
		// LLM_GATEWAY_ROUTING_SHADOW_STRATEGY=p2c|cost-optimized|...（默认空=关）。
		// GW-04 提供后四个策略；GW-03 仅 p2c 可用（identity shadow，验证管线）。
		if shadowName := os.Getenv("LLM_GATEWAY_ROUTING_SHADOW_STRATEGY"); shadowName != "" {
			if ss, err := executors.NewStrategyByName(shadowName, router); err != nil {
				slog.Warn("unknown shadow strategy, ignoring (routing unchanged)", "name", shadowName, "err", err)
			} else if ss != nil {
				router.ShadowStrategy = ss
				slog.Info("routing shadow strategy enabled (observe-only)", "strategy", ss.Name())
			}
		}

		// 2026-07-21, URSM v2 plan T20: 把 v2 Manager 注入 Router，使
		// PlanCandidates 在 mode=authoritative 时按 v2 FilterAndScore 过滤候选。
		// URSM_V2_MODE=off 时 Manager.Mode() == off，PlanCandidates 里的 v2 分支
		// 不会进入（见 router.go:URSMv2.Mode() == ModeAuthoritative 守卫）。
		router.URSMv2 = ursmV2Mgr

		// 2026-06-30: Credential×model state manager — provides
		// real-time (<1s) availability for routing decisions via a
		// memory→redis→db cache hierarchy. Created early so it can be
		// wired into healthTracker; started later after probe services
		// are initialised.
		//
		// Only authoritative mode disables the legacy credentialstate.Manager.
		// off, canary, and shadow must keep it assembled for rollback and
		// comparison. In shadow, legacy remains the production read/write
		// authority; URSM v2 only receives outcome sidecar writes and performs
		// sampled observe-only diffs, neither of which may change routing.
		// Authoritative leaves stateManager nil so downstream legacy wiring is
		// skipped and v2 is the single state authority.
		if ursmV2Mgr != nil && ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative {
			slog.Info("credentialstate.Manager disabled in URSM v2 authoritative mode (spec §10 Step 5 C-1)")
			// stateManager stays nil; fall through without wiring.
		} else if dbConn != nil && dbConn.Enabled() {
			stateManager = credentialstate.NewManager(dbConn.Pool(), fpSlotRedis)

			// Phase 2 (2026-07-01): Enable model popularity tracking.
			// Hot models (>100 req/h) → 10s probe; cold models (<10 req/h) → 10m probe.
			// Requires LLM_GATEWAY_ENABLE_POPULARITY_TRACKING=true (default: false).
			if os.Getenv("LLM_GATEWAY_ENABLE_POPULARITY_TRACKING") == "true" {
				stateManager.EnablePopularityTracking()
				slog.Info("popularity tracking enabled (Phase 2)",
					"hot_interval", "10s",
					"warm_interval", "2m",
					"cold_interval", "10m")
			}

			router.StateManager = stateManager
			slog.Info("credential state manager created",
				"redis_enabled", fpSlotRedis != nil)
		}

		// Wire TimeoutConfig to Router (Phase 2, 2026-07-23)
		if timeoutConfig != nil {
			router.TimeoutConfig = executors.NewTimeoutConfigAdapter(timeoutConfig)
			slog.Info("timeout config wired to router")
		}

		// Bandit 选路已删除（2026-09-19）：Router.Bandit/BanditFlusher 自
		// 2026-06-26 起从未在生产接线（该块一直是注释），R28 审计 #20 判定死
		// 代码后整体移除。Thompson Sampling 评分器本体仍在
		// domains/credential（reputation worker 每日聚合使用）。

		norm := streaming.NewNormalizer()
		// reqprobe (2026-09-21): 请求侧异常探测协调器。fpSlotRedis 非空
		// 说明 Redis 通道已 ping 通（Full 形态）；lite/无 Redis 形态落
		// 进程内存。full 但 Redis 不可达的场景同样安全降级为内存。
		if fpSlotRedis != nil {
			reqProbeCoord = reqprobe.NewCoordinator(reqprobe.NewRedisStore(fpSlotRedis, "llmgw:reqanom"))
			slog.Info("reqprobe coordinator wired (redis-backed)")
		} else {
			reqProbeCoord = reqprobe.NewCoordinator(reqprobe.NewMemoryStore())
			slog.Info("reqprobe coordinator wired (in-memory, lite mode)")
		}
		// paramledger (2026-09-22): 参数协商账本——paramguard/reqprobe 的
		// 出站调整记账，native responses 回程把 reasoning.effort 回显还原
		// 为客户端原值。主存为进程内存（流式逐帧还原零网络）；Full 形态
		// 异步镜像到 Redis 供跨进程审计。
		if fpSlotRedis != nil {
			paramLedger = paramledger.New(paramledger.RedisMirror(fpSlotRedis, "llmgw:paramledger"))
			slog.Info("paramledger wired (in-memory + redis mirror)")
		} else {
			paramLedger = paramledger.New(nil)
			slog.Info("paramledger wired (in-memory, lite mode)")
		}
		streaming.SetParamLedger(paramLedger)
		routingExec = executors.NewExecutor(
			router, cm, lim, pools, upClient,
			norm.NormalizeChunk,
			// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
			func(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outboundModel, catalogCode string, normFunc executors.NormalizerFunc, capture *audit.StreamCapture, toolsRequested bool) executors.StreamOutcome {
				tenantID := extractTenantIDFromUpstreamResp(resp)
				var pc *streaming.PendingCapturer
				if pendingStore != nil && streaming.ClientHasSessionID(w, resp) {
					pc = streaming.NewPendingCapturer(0)
					markCapturedPendingInProgress(pendingStore, resp, tenantID)
				}
				var stripFn func([]byte) []byte
				vendorCode := strings.ToLower(strings.TrimSpace(catalogCode))
				switch vendorCode {
				case "doubao":
					stripFn = streaming.StripDoubaoFieldsBody
				case "minimax":
					stripFn = streaming.NewMiniMaxStreamFieldStripper()
				case "zhipu", "glm":
					stripFn = streaming.StripZhipuFieldsBody
				case "sensenova":
					stripFn = streaming.StripSensenovaFieldsBody
				case "deepseek":
					stripFn = streaming.StripDeepSeekFieldsBody
				}
				diagnostics := &streaming.DiagnosticContext{
					RawLogger: routingExec.RawDataLogger,
					Anomaly:   routingExec.AnomalyReporter,
					Semantic:  routingExec.SemanticAnalyzer,
				}
				resp.Body = streaming.NewXMLToolCallCoercingBodyWithNames(resp.Body, tooloffer.FromContext(ctx))
				outcome := streaming.StreamChatWithPendingCaptureAndDiagnosticsWithVendor(
					ctx, w, resp, clientModel, outboundModel, norm, capture, toolsRequested, stripFn, vendorCode, pc, diagnostics,
				)
				saveCapturedPending(pendingStore, pc, resp, tenantID)
				return outcome
			},
			auditSink,
		)
		if reconciliationShadowSetup(os.Getenv("LLM_GATEWAY_RECONCILIATION_SHADOW_ENABLED"), dbConn != nil && dbConn.Pool() != nil) {
			backupDir := os.Getenv("LLM_GATEWAY_BACKUP_DIR")
			if backupDir == "" {
				backupDir = "./data/backups"
			}
			outboxCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			outbox, err := reconciliation.OpenAttemptOutbox(outboxCtx, backupDir, dbConn.Pool(), attemptJournalOpener)
			cancel()
			if err != nil {
				slog.Error("supplier attempt shadow outbox unavailable; evidence will be written directly", "error", err)
				supplierAttemptRecorder = reconciliation.NewAttemptRecorder(dbConn.Pool())
			} else {
				supplierAttemptRecorder = outbox
				defer func() {
					if err := outbox.Close(); err != nil {
						slog.Warn("supplier attempt shadow outbox close failed", "error", err)
					}
				}()
			}
			routingExec.SetAttemptRecorder(supplierAttemptRecorder)
			bg.SetAttemptRecorder(supplierAttemptRecorder)
			slog.Info("supplier attempt shadow ledger enabled")
		}
		routingExec.EnforceContextBudget = true
		routingExec.FitContext = sessioncontext.Fit
		routingExec.RequestProbe = reqProbeCoord
		// P0-D：probeOne 跨实例单飞（同 model SET NX）。无 Redis 时 executor
		// 回落进程内 memory（多实例最多各探一次，规划可接受）。
		if fpSlotRedis != nil {
			routingExec.ProbeOneFlight = executors.NewRedisProbeOneFlight(fpSlotRedis, "")
		}
		routingExec.ParamLedger = paramLedger
		routingExec.XMLCoerceNonStreamWithContext = func(ctx context.Context, body []byte) []byte {
			return streaming.CoerceXMLToolCallsInChatResponseWithNames(body, tooloffer.FromContext(ctx))
		}
		routingExec.QualityProcessNonStream = streaming.WrapQualityProcessNonStream()
		routingExec.QualitySetMode = streaming.WrapSetQualityFixModeOnContext()
		// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
		routingExec.AnthropicPassthroughStream = func(
			ctx context.Context,
			w http.ResponseWriter,
			resp *http.Response,
			clientModel, outboundModel, requestID string,
			cap *audit.StreamCapture,
			pcAny any,
		) executors.StreamOutcome {
			tenantID := extractTenantIDFromUpstreamResp(resp)
			var pc *streaming.PendingCapturer
			if pendingStore != nil && streaming.ClientHasSessionID(w, resp) {
				pc = streaming.NewPendingCapturer(0)
				markCapturedPendingInProgress(pendingStore, resp, tenantID)
			}
			diagnostics := &streaming.DiagnosticContext{
				RawLogger: routingExec.RawDataLogger,
				Anomaly:   routingExec.AnomalyReporter,
				Semantic:  routingExec.SemanticAnalyzer,
			}
			outcome := streaming.StreamAnthropicPassthroughWithDiagnostics(ctx, w, resp, clientModel, outboundModel, requestID, cap, pc, diagnostics)
			saveCapturedPending(pendingStore, pc, resp, tenantID)
			return outcome
		}
		routingExec.ChatToAnthropic = streaming.ConvertChatRequestToAnthropic
		routingExec.AnthropicToOpenAI = streaming.ConvertAnthropicBodyToOpenAI
		// 2026-11-12（审计第二轮批 5）：responses 客户端 IR 主路径的断路器应急回退
		//（主路径 = executor 按 ClientProtocol 分派 ir.ParseResponses）。
		routingExec.ResponsesToChat = streaming.ConvertResponsesBodyToChat

		// Phase B (2026-06-22): IR-based protocol converter.
		// 2026-08-27: restored from deployed build 298201fe0. IR is the
		// default protocol-conversion path. Set either switch to "false"
		// only for an explicit emergency rollback to the legacy path.
		if os.Getenv("LLM_GATEWAY_IR_CONVERTER") != "false" {
			routingExec.IR = &irAdapter{}
			slog.Info("ir_converter", "enabled", true)
			if os.Getenv("LLM_GATEWAY_TRANSPORT_IR") != "false" {
				routingExec.IR = transformation.NewTransportIRConverter(&irAdapter{})
				slog.Info("transport_ir", "enabled", true, "features", "extensions-roundtrip,circuit-breaker")
			}
		}

		// ── 诊断与监控组件初始化 (2026-07-26) ──────────────────────────
		// 原始数据日志默认开启（2026-07-27）：只有审计可见的请求历史能
		// 解释 minimax-m3 “首轮为空 / 工具丢失” 等问题。仅允许通过环境变量
		// 调整目录和文件大小，不能关闭。
		{
			// 原始数据日志
			logDir := os.Getenv("LLM_GATEWAY_RAW_LOG_DIR")
			if logDir == "" {
				logDir = "./logs/raw_data"
			}
			maxSizeStr := os.Getenv("LLM_GATEWAY_RAW_LOG_MAX_SIZE")
			// 2026-08-18: 默认 100MB/文件（rule 11 §3 红线），保留 10 个 ≈ 1000MB。
			maxSize := int64(100 * 1024 * 1024) // 100MB default
			if maxSizeStr != "" {
				if parsed, err := strconv.ParseInt(maxSizeStr, 10, 64); err == nil && parsed > 0 {
					maxSize = parsed
				} else if err != nil || parsed <= 0 {
					slog.Warn("raw_data_logger: invalid max size, using default", "value", maxSizeStr)
				}
			}
			// LLM_GATEWAY_RAW_LOG_ENABLED=false 仍然允许停用，但默认行为
			// 改为开启；这样可以保证 P0 审计数据稳定落盘。
			if os.Getenv("LLM_GATEWAY_RAW_LOG_ENABLED") == "false" {
				slog.Warn("raw_data_logger: explicitly disabled by env; audit data will not be persisted")
			} else {
				// R12（2026-09-11）：灰度开关。空值/legacy = 现网
				// AsyncRawDataLogger（行为零变化）；buffered 切换
				// BufferedRawSink；非法值拒绝启动——拼错静默回退会无声
				// 改变审计实现（预研 §5）。回滚 = env 改回 legacy + 重启。
				rawSink, err := logging.NewRawSink(logDir, maxSize, true, os.Getenv("LLM_GATEWAY_RAW_LOG_SINK"))
				if err != nil {
					slog.Error("raw_data_logger: refusing to start with unsupported sink", "err", err)
					os.Exit(1)
				}
				rawDataLogger = rawSink
				routingExec.RawDataLogger = executors.NewRawDataLoggerAdapter(rawSink)
				slog.Info("raw_data_logger: initialized (default-on)",
					"sink", logging.RawSinkModeName(os.Getenv("LLM_GATEWAY_RAW_LOG_SINK")),
					"dir", logDir, "max_size", maxSize)
				if buffered, ok := rawSink.(*logging.BufferedRawSink); ok {
					cfg := buffered.Config()
					slog.Info("raw_data_logger: buffered sink windows",
						"flush_every", cfg.FlushEvery, "batch_size", cfg.BatchSize,
						"max_bytes", cfg.MaxBytes, "max_write_attempts", cfg.MaxWriteAttempts)
				}
			}

			// 异常报告器
			if os.Getenv("LLM_GATEWAY_ANOMALY_REPORTER_ENABLED") == "true" {
				endpoint := os.Getenv("LLM_GATEWAY_ANOMALY_ENDPOINT")
				if endpoint == "" {
					endpoint = "https://llmgo.kxpms.cn/format-anomalies"
				}

				// 2026-07-28: 把 raw audit log 的当前位置注入到异常报告器，
				// 让 AnomalyReport.RawLogFile/RawLogOffset 不再是占位字段。
				// 当 raw logger 被禁用时 locator 为 nil，行为兼容。
				var locator func() (string, int64)
				if rawDataLogger != nil {
					locator = rawDataLogger.CurrentLocation
				}
				anomalyReporter = logging.NewLockFreeAnomalyReporterWithRawLogLocator(endpoint, true, 1000, locator)
				routingExec.AnomalyReporter = executors.NewAnomalyReporterAdapter(anomalyReporter)
				slog.Info("anomaly_reporter: initialized", "endpoint", endpoint)
			}

			// 语义分析器
			if os.Getenv("LLM_GATEWAY_SEMANTIC_ANALYSIS_ENABLED") == "true" {
				semanticAnalyzer := ir.NewSemanticAnalyzer(true)
				routingExec.SemanticAnalyzer = executors.NewSemanticAnalyzerAdapter(semanticAnalyzer)
				slog.Info("semantic_analyzer: initialized")
			}
		}

		// ── Cross-provider model fallback chain (Phase 2, 2026-07-19) ──
		// When all credentials for the client-requested model are exhausted,
		// try equivalent models from other providers. Format:
		//
		//	LLM_GATEWAY_MODEL_FALLBACK="primary=fb1,fb2;..."
		//
		// Example:
		//	LLM_GATEWAY_MODEL_FALLBACK="claude-sonnet-4-20250514=gpt-4o-2024-11-20;claude-haiku-3-20240307=gpt-4o-mini-2024-07-18"
		//
		// When unset, a sensible default chain for common models is used.
		// Set to empty to disable fallback entirely.
		{
			if raw := os.Getenv("LLM_GATEWAY_MODEL_FALLBACK"); raw != "" {
				routingExec.ModelFallbackChain = parseModelFallbackEnv(raw)
			} else {
				routingExec.ModelFallbackChain = executors.DefaultFallbackChain()
			}
		}

		// Q3 streaming
		// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
		routingExec.AnthropicToOpenAIStream = func(
			ctx context.Context,
			w http.ResponseWriter,
			resp *http.Response,
			clientModel, outboundModel, requestID string,
			cap *audit.StreamCapture,
			pcAny any,
		) executors.StreamOutcome {
			tenantID := extractTenantIDFromUpstreamResp(resp)
			var pc *streaming.PendingCapturer
			if pendingStore != nil && streaming.ClientHasSessionID(w, resp) {
				pc = streaming.NewPendingCapturer(0)
				markCapturedPendingInProgress(pendingStore, resp, tenantID)
			}
			diagnostics := &streaming.DiagnosticContext{
				RawLogger: routingExec.RawDataLogger,
				Anomaly:   routingExec.AnomalyReporter,
				Semantic:  routingExec.SemanticAnalyzer,
			}
			outcome := streaming.StreamAnthropicSSEToOpenAIWithDiagnostics(ctx, w, resp, clientModel, outboundModel, requestID, cap, pc, diagnostics)
			saveCapturedPending(pendingStore, pc, resp, tenantID)
			return outcome
		}
		routingExec.AnthropicToChatResponse = streaming.ConvertAnthropicResponseToChat
		// 2026-06-29: Q2 (anthropic client ← openai upstream) **response**
		// conversion hooks. Closes the Q2 rows of the protocol conversion
		// matrix audit (docs/2026-06-29-protocol-conversion-matrix.md).
		// Pre-fix, the executor wrote the raw OpenAI body / SSE bytes
		// back to the Anthropic client.
		routingExec.ChatResponseToAnthropic = streaming.ConvertChatResponseToAnthropic
		// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
		routingExec.OpenAIToAnthropicStream = func(
			ctx context.Context,
			w http.ResponseWriter,
			resp *http.Response,
			clientModel, outboundModel, requestID string,
			cap *audit.StreamCapture,
			pcAny any,
			inputTokensEstimate int,
			toolsRequested bool,
		) executors.StreamOutcome {
			tenantID := extractTenantIDFromUpstreamResp(resp)
			var pc *streaming.PendingCapturer
			if pendingStore != nil && streaming.ClientHasSessionID(w, resp) {
				pc = streaming.NewPendingCapturer(0)
				markCapturedPendingInProgress(pendingStore, resp, tenantID)
			}
			diagnostics := &streaming.DiagnosticContext{
				RawLogger: routingExec.RawDataLogger,
				Anomaly:   routingExec.AnomalyReporter,
				Semantic:  routingExec.SemanticAnalyzer,
			}
			// 2026-09-23 (leak fix): agent clients on /v1/messages over an
			// OpenAI-shaped upstream previously bypassed the XML/minimax
			// tool-call coercer entirely (it was wired only into the chat
			// passthrough loop), so minimax-m3 wrapper tokens leaked into
			// client-visible text. Coerce at the body-reader seam so the
			// bridge converts a real tool_calls delta instead of text.
			resp.Body = streaming.NewXMLToolCallCoercingBodyWithNames(resp.Body, tooloffer.FromContext(ctx))
			// 审计 R3 #2 (2026-09-09)：透传 executor 基于请求体的 input_tokens 估算值，
			// 写入 message_start.usage.input_tokens（此前恒 0）。
			outcome := streaming.StreamOpenAIToAnthropicSSEWithDiagnostics(ctx, w, resp, clientModel, outboundModel, requestID, cap, pc, diagnostics, inputTokensEstimate)
			saveCapturedPending(pendingStore, pc, resp, tenantID)
			return outcome
		}
		// Phase E (2026-07-01): Responses API client target. Wired only
		// when the handler sets ClientProtocol == "openai-responses" —
		// currently set by domains/streaming/responses.go for /v1/responses.
		// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
		routingExec.AnthropicToResponsesStream = func(
			ctx context.Context,
			w http.ResponseWriter,
			resp *http.Response,
			clientModel, outboundModel, requestID string,
			cap *audit.StreamCapture,
			pcAny any,
		) executors.StreamOutcome {
			tenantID := extractTenantIDFromUpstreamResp(resp)
			var pc *streaming.PendingCapturer
			if pendingStore != nil && streaming.ClientHasSessionID(w, resp) {
				pc = streaming.NewPendingCapturer(0)
				markCapturedPendingInProgress(pendingStore, resp, tenantID)
			}
			diagnostics := &streaming.DiagnosticContext{
				RawLogger: routingExec.RawDataLogger,
				Anomaly:   routingExec.AnomalyReporter,
				Semantic:  routingExec.SemanticAnalyzer,
			}
			outcome := streaming.StreamAnthropicSSEToResponsesWithDiagnostics(ctx, w, resp, clientModel, outboundModel, requestID, cap, pc, diagnostics)
			saveCapturedPending(pendingStore, pc, resp, tenantID)
			return outcome
		}
		// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
		routingExec.NativeResponsesStream = func(ctx context.Context, w http.ResponseWriter, resp *http.Response, requestID string, cap *audit.StreamCapture, visible *atomic.Bool) executors.StreamOutcome {
			return streaming.StreamNativeResponsesSSE(ctx, w, resp, requestID, cap, visible)
		}
		routingExec.OpenAIToResponsesStream = func(
			ctx context.Context,
			w http.ResponseWriter,
			resp *http.Response,
			clientModel, outboundModel, requestID string,
			cap *audit.StreamCapture,
			pcAny any,
			toolsRequested bool,
		) executors.StreamOutcome {
			tenantID := extractTenantIDFromUpstreamResp(resp)
			var pc *streaming.PendingCapturer
			if pendingStore != nil && streaming.ClientHasSessionID(w, resp) {
				pc = streaming.NewPendingCapturer(0)
				markCapturedPendingInProgress(pendingStore, resp, tenantID)
			}
			diagnostics := &streaming.DiagnosticContext{
				RawLogger: routingExec.RawDataLogger,
				Anomaly:   routingExec.AnomalyReporter,
				Semantic:  routingExec.SemanticAnalyzer,
			}
			// 2026-09-23 (leak fix): see the OpenAIToAnthropicStream wiring
			// above — coerce XML/minimax tool-call text before conversion.
			resp.Body = streaming.NewXMLToolCallCoercingBodyWithNames(resp.Body, tooloffer.FromContext(ctx))
			outcome := streaming.StreamOpenAIToResponsesSSEWithDiagnostics(ctx, w, resp, clientModel, outboundModel, requestID, cap, pc, diagnostics)
			saveCapturedPending(pendingStore, pc, resp, tenantID)
			return outcome
		}
		routingExec.SanitizeAnthropicTools = streaming.SanitizeAnthropicToolsInBody
		routingExec.NormalizeOpenAITools = streaming.NormalizeToolsInChatBody
		routingExec.StripMinimaxFields = streaming.StripMinimaxFieldsBody
		routingExec.StripZhipuFields = streaming.StripZhipuFieldsBody
		routingExec.StripDeepSeekFields = streaming.StripDeepSeekFieldsBody
		routingExec.StripDoubaoFields = streaming.StripDoubaoFieldsBody
		// Write-time 客户端可见脱敏（2026-07-09，增强 1）
		routingExec.RedactBodyWithContextFn = buildRedactBodyWithContextFn(dbConn.Stdlib())
		routingExec.StreamTimeout = time.Duration(cfg.StreamTimeout) * time.Second
		routingExec.UpstreamTimeout = time.Duration(cfg.UpstreamTimeout) * time.Second
		routingExec.StreamRetryThreshold = cfg.StreamRetryThreshold
		// MM-1 (doc 19): outbound multimodal URL rewrite — swap stored
		// base64 image blocks for gateway URLs when the target provider
		// prefers URL references. Default OFF; requires a public base URL.
		if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ATTACHMENT_URL_OUTBOUND")); v != "" && v != "0" {
			base := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ATTACHMENT_PUBLIC_BASE_URL"))
			if base == "" {
				slog.Warn("attachments: outbound URL rewrite disabled: LLM_GATEWAY_ATTACHMENT_PUBLIC_BASE_URL not set")
			} else {
				routingExec.AttachmentURLRewriter = attachments.NewOutboundURLRewriter(base)
				slog.Info("attachments: outbound URL rewrite enabled", "base_url", base)
			}
		}
		// 2026-06-21: 同步重试超时（全候选失败后保持客户端连接继续重试）
		// 2026-07-18: 设为60s，给慢节点足够时间，同时配合单节点快速恢复机制
		routingExec.SyncRetryTimeout = 60 * time.Second
		if v := os.Getenv("LLM_GATEWAY_SYNC_RETRY_TIMEOUT"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				routingExec.SyncRetryTimeout = time.Duration(n) * time.Second
				slog.Warn("sync_retry_timeout_overridden",
					"timeout", routingExec.SyncRetryTimeout)
			}
		}
		slog.Info("sync_retry", "timeout", routingExec.SyncRetryTimeout)
		// MnfStreak (Step 6, 2026-06-18): client hot-path breaker
		// for persistent model_not_found. When the same sticky
		// session accumulates M MnfStickyBreakThreshold
		// model_not_found responses from the same credential, the
		// sticky binding is deleted so the next request re-picks.
		// See routing/mnf_streak.go.
		//
		// Defaults: enabled, threshold 3, cap 10000. Override via
		// env (LLM_GATEWAY_MNF_STREAK_ENABLED / _THRESHOLD /
		// _CAPACITY) for emergency rollback — set _ENABLED=false
		// to disable without removing the code path.
		mnfStreakCap := 10000
		if v := os.Getenv("LLM_GATEWAY_MNF_STREAK_CAPACITY"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				mnfStreakCap = n
			}
		}
		routingExec.MnfStreak = executors.NewMnfStreak(mnfStreakCap)
		routingExec.MnfStickyBreakThreshold = 3
		routingExec.MnfStreakEnabled = true
		if v := os.Getenv("LLM_GATEWAY_MNF_STREAK_ENABLED"); v == "false" || v == "0" {
			routingExec.MnfStreakEnabled = false
			slog.Warn("mnf_streak_disabled_via_env")
		}
		if v := os.Getenv("LLM_GATEWAY_MNF_STREAK_THRESHOLD"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				routingExec.MnfStickyBreakThreshold = n
			}
		}
		slog.Info("mnf_streak_enabled",
			"threshold", routingExec.MnfStickyBreakThreshold,
			"capacity", mnfStreakCap,
		)
		// BUG-4 fix: mnf_cooling temporarily disables a binding when
		// it accumulates too many model_not_found errors in 10 min.
		routingExec.MnfCoolThreshold = 5
		routingExec.MnfCoolMinutes = 2
		if v := os.Getenv("LLM_GATEWAY_MNF_COOL_THRESHOLD"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				routingExec.MnfCoolThreshold = n
			}
		}
		if v := os.Getenv("LLM_GATEWAY_MNF_COOL_MINUTES"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				routingExec.MnfCoolMinutes = n
			}
		}
		slog.Info("mnf_cooling_enabled",
			"threshold", routingExec.MnfCoolThreshold,
			"cool_minutes", routingExec.MnfCoolMinutes,
		)
		// Track C C4 (2026-06-18): wire the pending response cache into
		// the executor for the session retry-replay read path. The async
		// 202 demotion (and the LLM_GATEWAY_ASYNC_* env knobs) went with
		// the legacy sync candidate loop — AUDIT_24H B2b, 2026-08-17.
		if pendingStore != nil {
			routingExec.PendingStore = pendingStore
		}
		// Round 47 compression v7 T16: build the unified compression dispatcher.
		// The Compressor reads LLM_GATEWAY_COMPRESSION_MODE (default=on_4xx per
		// user Q1) and LLM_GATEWAY_COMPRESSION_WINDOW_FRACTION (default=0.8).
		// All three modes (off / auto_threshold / on_4xx) are nil-safe so a
		// misconfigured install degrades gracefully to ModeOff.
		routingExec.Compressor = compression.NewCompressor()
		// GW-05 (omni-ref2): Lite compression stage。默认关，feature flag 开。
		// LLM_GATEWAY_COMPRESSION_LITE=true 时在 mechanical trim 之前跑 5 个纯函数
		// stage。Lite 经 NeverWorse 守卫保证不增字节，fail-open。注意：当前 Compressor
		// 未接入执行器实时路径（执行器直接调 transformation.*），故 Lite 即使开启也只
		// 影响显式调 Compressor 的路径（CompressionHook / 测试），零线上风险。
		if os.Getenv("LLM_GATEWAY_COMPRESSION_LITE") == "true" {
			routingExec.Compressor.LiteStageEnabled = true
			slog.Info("compression lite stage enabled (GW-05)")
		}
		// GW-07 (omni-ref2): Caveman 压缩 stage。默认关，feature flag 开。
		// LLM_GATEWAY_COMPRESSION_CAVEMAN=true 时在 Lite 之后、mechanical trim 之前跑
		// 8 语言 306 规则 + 保护块 + validation。经 NeverWorse 守卫保证不增字节，fail-open。
		if os.Getenv("LLM_GATEWAY_COMPRESSION_CAVEMAN") == "true" {
			routingExec.Compressor.CavemanStageEnabled = true
			slog.Info("compression caveman stage enabled (GW-07)")
		}
		// GW-09 (omni-ref2): Tool-Focused 压缩 stage。默认关，feature flag 开。
		// LLM_GATEWAY_COMPRESSION_TOOLFOCUSED=true 时在 Caveman 之后、mechanical trim
		// 之前跑 5 种 per-type 工具结果压缩（fileContent/grepSearch/shellOutput/json/
		// errorMessage），OpenAI tool 消息 + Anthropic tool_result block 双形态。
		// [COMPRESSED: 前缀幂等，经 NeverWorse 守卫保证不增字节，fail-open。
		if os.Getenv("LLM_GATEWAY_COMPRESSION_TOOLFOCUSED") == "true" {
			routingExec.Compressor.ToolFocusedStageEnabled = true
			slog.Info("compression tool-focused stage enabled (GW-09)")
		}
		// GW-10 Phase 2 (omni-ref2): 算法选择器模式。
		// LLM_GATEWAY_COMPRESSION_SELECTOR=adaptive 启用上下文预算自适应升级选择器；
		// 默认 manual（Phase 1 行为：由显式 Policy 驱动 RunStrategies）。
		if mode := compression.LoadSelectorMode(); mode == "adaptive" {
			routingExec.Compressor.SelectorMode = "adaptive"
			slog.Info("compression selector = adaptive (GW-10 Phase 2)",
				"target_ratio", compression.LoadAdaptiveTargetRatio(),
				"selector_spec", compression.LoadSelectorSpec())
		} else {
			routingExec.Compressor.SelectorMode = "manual"
			routingExec.Compressor.SelectorSpec = compression.LoadSelectorSpec()
		}
		slog.Info("compressor initialized",
			"mode", routingExec.Compressor.Mode().String(),
			"window_fraction", routingExec.Compressor.Estimator().Fraction(),
			"selector_mode", routingExec.Compressor.SelectorMode,
			"strategy_runner_enabled", routingExec.Compressor.StrategyRunnerEnabled,
			"adaptive_target_ratio", routingExec.Compressor.AdaptiveTargetRatio,
			"selector_spec", routingExec.Compressor.SelectorSpec,

			"lite_stage", routingExec.Compressor.LiteStageEnabled,
			"caveman_stage", routingExec.Compressor.CavemanStageEnabled,
			"toolfocused_stage", routingExec.Compressor.ToolFocusedStageEnabled,
		)

		// Phase 3.2: Wire provider-level settings resolver into executor and compressor
		if providerSettingsResolver != nil {
			routingExec.ProviderSettings = providerSettingsResolver
			routingExec.Compressor.ProviderSettings = providerSettingsResolver
			slog.Info("provider-level settings resolver wired to executor")
		}

		// Memora: optional context-compression oracle. When the
		// LLM_GATEWAY_MEMORA_BASE_URL env is set, the executor can ask
		// Memora for L1 session facts on context overflow and rebuild
		// the body around them. Disabled by default (no env var).
		if memoraBase := os.Getenv("LLM_GATEWAY_MEMORA_BASE_URL"); memoraBase != "" {
			memorySvc = newLegacyMemoryServicesFromEnv(memoraBase)
			routingExec.Memora = memorySvc.Reader()
			// Async sink: fire-and-forget write buffer for L1 session
			// memory persistence. 2 workers / 2048-deep queue is enough
			// for the write volume (one enqueue per successful request).
			memorySvc.Start()
			routingExec.MemoraSink = memorySvc.Writer()
			smartSearchBase := os.Getenv("LLM_GATEWAY_MEMORA_SMART_SEARCH_BASE_URL")
			slog.Info("memora context-compression oracle enabled",
				"base_url", memoraBase,
				"smart_search_url", smartSearchBase,
			)

			// 2026-07-09: DLQ and FallbackCache initialization
			// TODO: enable when memorySvc.DLQ()/Client()/Sink()/SetDLQ/SetFallbackCache are implemented
			slog.Debug("memora DLQ/FallbackCache: skipped (not yet implemented)")
		} else {
			slog.Info("memora context-compression oracle disabled (set LLM_GATEWAY_MEMORA_BASE_URL to enable)")
		}
		// G-2（审计）：结构化会话分析产出 → memora 的 v2 落地域
		// （POST /api/v2/session-analysis，契约 v1.1）。**独立于**上面那个
		// 「上下文压缩 oracle」开关：那条链用的是 memora 的 v1 通用记忆入口，
		// 而这条链用的是 v2 的会话分析契约面（端点、鉴权、幂等键都不同）。
		// ⇒ 装在 if/else **之外**，这样「配了 memora 但没开分析推送」
		//   与「完全没配 memora」两种情形都得到明确的禁用态（而不是漏装）。
		installSessionAnalysisPusher(os.Getenv("LLM_GATEWAY_MEMORA_BASE_URL"))

		// M2-2：安全事件的出网 sink。装在 if/else **之外** —— 这样
		// 「配了 memora 但没开安全事件出网」与「完全没配 memora」两种情形
		// 都得到明确的禁用态（而不是漏装）。
		securityEventSink, securityEventSinkStop = installSecurityEventSink(os.Getenv("LLM_GATEWAY_MEMORA_BASE_URL"))

		// M2-3：跨实例威胁模式的读面。装在 if/else **之外** —— 这样
		// 「配了 memora 但没开模式同步」与「完全没配 memora」两种情形
		// 都得到明确的禁用态（而不是漏装）。
		//
		// ★ 读面必须与写面同一身份通道（v2 service JWT）：memora 的
		//   memory 读端点硬过滤 user_id = actor，而 legacy 通道写的事件
		//   落在 user_id = 租户的命名空间里 ⇒ 读不到。前提不满足时
		//   installSecurityPatternSync 明确不装并说明原因。
		securityPatternCache, securityPatternSyncer, securityPatternStop = installSecurityPatternSync(os.Getenv("LLM_GATEWAY_MEMORA_BASE_URL"))
		if dbConn != nil && dbConn.Enabled() {
			routingExec.State = credential.NewWriter(dbConn.Pool())
			routingExec.DB = dbConn
			routingExec.HeaderProfiles = executors.NewHeaderProfileCache(dbConn.Pool())
			routingExec.ContextLimitUpdater = dbx.NewDBContextLimitUpdater(dbConn.Pool())
			contextLimitUpdateQueue = executors.NewContextLimitUpdateQueue(routingExec.ContextLimitUpdater, 64)
			routingExec.ContextLimitUpdateQueue = contextLimitUpdateQueue
		}
		// 三十七轮审计 §三#4 (2026-09-30): 熔断器迁移接通三个消费面。此前
		// credentials.circuit_state 只有 RestoreOnSuccess 一个 'closed' 写入方
		// （生产恒 'closed'）、RecordCircuitStateChange 零调用、routing 健康检
		// 查的 circuit_open 永假。DB 面经 128 容量异步队列顺序落库（热路径零
		// 阻塞），metrics 面直连全局 recorder 的 transitions 计数器。
		if dbConn != nil && dbConn.Enabled() {
			// W1 缺口① (2026-11-19): 传递 cm 用于上卷凭据状态
			circuitSync := credential.NewDBStateSync(dbConn.Pool(), 128, cm)
			// SpawnLoop 而非 Go（2026-10-01 审计）：DBStateSync.Run 是纯 select
			// 消费循环，无 wg.Done/done channel 外部握手（见
			// domains/credential/state_sync.go Run）——正是 SpawnLoop 的适用形态。
			// bg.Go 语义是 recover→日志→goroutine 终止**不重启**：一次 panic
			// （如 pgx 驱动深层异常）后 circuit_state 永久停止更新，三十七轮
			// 审计 §三#4 修掉的「熔断状态恒 closed」病灶复发且无人重启。
			// SpawnLoop（BaseWorker 监督）在 panic 后指数退避于同一 ctx 上重启
			// 自愈，restart 计数进 llm_gateway_bg_worker_restarts_total。
			// 同一 P1 的结构性根因（约 40 个 done 握手型循环 worker 无法迁移
			// SpawnLoop，重启会二次触发握手）属设计变更，见 bg/spawn.go 头注。
			// 重启语义钉测：bg/circuit_state_sync_supervise_test.go。
			bg.SpawnLoop(context.Background(), "circuit_state_sync.run", circuitSync.Run)
			cm.SetObserver(func(sc credential.StateChange) {
				metrics.Global().RecordCircuitStateChange(sc.From.String(), sc.To.String())
				circuitSync.Observe(sc)
			})
			slog.Info("circuit state sync enabled (breaker → credentials.circuit_state + transitions counter)")
		}
		routingExec.FpSlots = fpSlots

		// Health tracking (2026-06-22): sliding window recorder + concurrency tuner + continuous failure checker
		if fpSlotRedis != nil && dbConn != nil {
			healthTracker := executors.NewHealthTracker(
				fpSlotRedis,
				dbConn.Pool(),
				2*time.Hour, // window TTL
				100,         // max size
			)
			routingExec.HealthTracker = healthTracker
			slog.Info("health_tracker initialized", "window", "1h", "max_size", 100)
		}

		// 2026-06-23 Phase 2 (P1): per-candidate failure logger. Writes one
		// row to candidate_failure_logs per failed (request, credential,
		// model, attempt) tuple so operators can see WHICH credentials
		// failed in a sequence (_request_logs only records the LAST one).
		if dbConn != nil {
			routingExec.FailureLogger = executors.NewCandidateFailureWriter(dbConn.Pool())
			slog.Info("candidate_failure_logger initialized")
		}

		routingExec.Provider = providerClient
		// Inject peak collector (after bg workers have started it).
		if peakCollector != nil {
			routingExec.PeakCollector = peakCollector
		}
		// Enable disguise mode if configured.
		if cfg.EnableDisguise {
			if fpSlotRedis != nil {
				routingExec.DisguisePool = disguise.NewRedisPool(fpSlotRedis, 30*time.Minute)
			} else {
				routingExec.DisguisePool = disguise.DefaultPool
			}
			slog.Info("disguise mode enabled")
		}
		// V3.1 (2026-06-26): wire route node recorder + session routing
		routingExec.Recorder = executors.NewRouteNodeRecorder(fpSlots)

		// 2026-07-01 Phase 2.x: wire credential state observer for real request feedback
		if stateManager != nil {
			routingExec.StateObserver = stateManager
			slog.Info("credential state observer enabled (Phase 2.x real request feedback)")
		}

		// 2026-07-21, URSM v2 plan T20: 把 v2 Manager 注入 Executor，使
		// 请求完成后能调 Manager.RecordRequest 把结果回写到 v2 store（影子/金丝雀
		// 模式下由 Manager 内部 ShouldUseV2 决定是否真的写入）。Manager 自身 nil-safe，
		// 这条赋值在 URSM_V2_MODE=off 时也安全——RecordRequest 在 off 模式下走 no-op。
		routingExec.URSMv2 = ursmV2Mgr

		// 2026-07-15: shadow-only state/probe observer. It reads the hot
		// platform settings on each event and cannot alter routing, state,
		// cache invalidation, or probe dispatch while in shadow mode.
		routingExec.RoutingStateShadow = routingstate.NewShadowObserver()
		slog.Info("routing state shadow observer initialized")

		// 2026-07-07 Phase 1: wire FpSlot degradation tracker.
		// Unconditional — it is in-memory only (Prometheus counters + a
		// 1-minute sliding window) and has no external dependencies, so it
		// is safe to enable in every environment. When nil the executor
		// silently skips recording, so this also documents the contract.
		routingExec.DegradationTracker = executors.NewDegradationTracker()
		slog.Info("fp_slot_degradation_tracker enabled (Phase 1 monitoring)")

		// 2026-07-16: 自适应超时与状态管理增强
		// Phase 2 (2026-07-23): Use TimeoutConfigAdapter if available
		if timeoutConfig != nil {
			routingExec.TimeoutAdapter = executors.NewTimeoutConfigAdapter(timeoutConfig)
			slog.Info("using TimeoutConfigAdapter from Phase 2")

			// Phase 3 (2026-07-23): Configure keepalive interval
			routingExec.KeepaliveInterval = timeoutConfig.GetKeepaliveInterval()
			slog.Info("keepalive interval configured from TimeoutConfig",
				"interval_seconds", routingExec.KeepaliveInterval)
		}
		routingExec.TTFBTracker = executors.NewTTFBTracker()
		// O-1 predictive TTFT pre-skip went with the legacy sync candidate
		// loop (AUDIT_24H B2b, 2026-08-17): the dispatch path explicitly
		// excluded it, and its only consumer was that loop.

		routingExec.PreRequestValidator = executors.NewRequestValidator(false) // non-strict mode
		if routingExec.State != nil {
			routingExec.PostExecutionHook = executors.NewExecutionRecorder(routingExec.State)
		}
		slog.Info("adaptive_timeout_and_state_management enabled",
			"base_timeout", "30s",
			"min_timeout", "15s",
			"max_timeout", "120s",
			"validator_strict", false,
		)

		chatHandler.SetExecutor(routingExec, providerClient, stickyCache)

		// ── SR-W2 request survival (doc 18 §6) ─────────────────────────────
		// Arm the in-connection survival branch: global flag + per-tenant
		// allowlist gate every request; disabled (default) the handler's
		// goal-retry loop runs untouched.
		if cfg.RequestSurvivalEnabled {
			chatHandler.SetRequestSurvival(cfg.RequestSurvivalEnabledForTenant, streaming.SurvivalOptions{
				Deadline:          time.Duration(cfg.RequestSurvivalInteractiveDeadlineSeconds) * time.Second,
				RetryBase:         time.Duration(cfg.RequestSurvivalRetryBaseSeconds) * time.Second,
				RetryMax:          time.Duration(cfg.RequestSurvivalRetryMaxSeconds) * time.Second,
				RetryInterval:     time.Duration(cfg.RequestSurvivalRetryIntervalSeconds) * time.Second,
				MaxRetries:        cfg.RequestSurvivalMaxAttempts,
				NightMaxRetries:   cfg.RequestSurvivalNightMaxAttempts,
				NightStartHour:    cfg.RequestSurvivalNightStartHour,
				KeepaliveInterval: time.Duration(cfg.KeepaliveInterval) * time.Second,
			})
			slog.Info("request_survival_armed",
				"interactive_deadline_sec", cfg.RequestSurvivalInteractiveDeadlineSeconds,
				"retry_base_sec", cfg.RequestSurvivalRetryBaseSeconds,
				"retry_max_sec", cfg.RequestSurvivalRetryMaxSeconds,
			)
		}
		chatHandler.SetSessionRouting(lastSystemSession, sessionPref)

		// ── 2026-08-07 OmniFree (Phase 4) ────────────────────────────────
		// 装配 auto/* 虚拟路由: Resolver + VirtualFactory + QuotaTracker.
		// 默认仅当 OMNIFREE_ENABLED=true 才启用, 避免生产环境未准备好
		// 时影响常规流量; 关闭时 ChatHandler.shouldTryOmniFree 直接
		// 返回 false, 走原 provider resolver.
		if dbConn != nil && dbConn.Enabled() && os.Getenv("OMNIFREE_ENABLED") == "true" {
			stdlibDB := dbConn.Stdlib()
			if stdlibDB != nil {
				resolver := autocombo.NewResolver(stdlibDB)
				gOmniFreeTracker = freeresource.NewQuotaTracker(stdlibDB)
				factory := autocombo.NewVirtualFactory(stdlibDB, gOmniFreeTracker)
				// P1 主动配额预取 (2026-08-11): wire a proactive upstream quota
				// fetcher so preflightQuota reads real remaining quota (OpenRouter
				// /api/v1/key, DeepSeek/SiliconFlow balance) instead of relying
				// solely on 429-reactive calibration. providerClient implements
				// quotafetcher.KeyRevealer (RevealAPIKey, cached+singleflighted).
				quotaFetchMgr := quotafetcher.NewManager(providerClient)
				quotaFetchMgr.RegisterBuiltins()
				factory.SetQuotaFetcher(autocombo.NewQuotaFetcherFromManager(quotaFetchMgr))
				chatHandler.SetOmniFree(resolver, factory, gOmniFreeTracker)
				slog.Info("omnifree: virtual auto/* routing enabled",
					"resolver_db", stdlibDB != nil,
					"tracker_enabled", true,
					"quota_fetcher_providers", []string{"openrouter", "deepseek", "siliconflow", "openai"})
			}
		}

		// ── 2026-08-09: zero-candidate model suggestions ─────────────────
		// When the requested model has no routable node, offer the models that
		// ARE routable so the caller can switch instead of polling a dead
		// model. Availability is judged by v_routable_credential_models, the
		// same gate the router uses, so a suggestion is genuinely reachable.
		//
		// The intent cache is a second handle on the same Redis key space the
		// autoroute Decider uses (10min TTL), so a session already classified
		// by a model="auto" request yields task-matched suggestions without
		// reclassifying. Wired independently of the Decider because the
		// Decider is constructed inside a deeply-nested DB-enabled branch,
		// and this path must also work when that branch is skipped.
		if dbConn != nil && dbConn.Enabled() && dbConn.Pool() != nil {
			altFinder := streaming.NewModelAlternativesFinder(dbConn.Pool())
			if redisClientForCache != nil && redisClientForCache.Client() != nil {
				altFinder.SetIntentCache(
					autoroute.NewRedisSessionIntentCache(redisClientForCache.Client(), 10*time.Minute),
				)
			}
			chatHandler.SetModelAlternativesFinder(altFinder)
			slog.Info("model_alternatives: zero-candidate suggestions enabled",
				"intent_cache", redisClientForCache != nil && redisClientForCache.Client() != nil)
		}

		// ── 2026-07-17: 请求链路追踪 ──────────────────────────────────────
		// 创建 trace.Recorder (Redis 暂存 + JSONB 持久化),注入到 ChatHandler
		// 与 routingExec。Redis 不可用时降级 NoopRecorder (零开销)。
		var traceRec gwtrace.Recorder = gwtrace.NewRedisRecorder(redisClientForCache.Client())
		chatHandler.SetTraceRecorder(traceRec)
		routingExec.SetTraceRecorder(traceRec)
		slog.Info("request_trace_recorder: enabled",
			"redis_connected", redisClientForCache != nil,
			"recorder_type", fmt.Sprintf("%T", traceRec))
		// ── 2026-08-15 (V3.3-OBS OBS-B1): 请求生命周期动作事件发射器 ──────
		// docs/会话优化v3/24 §2/§4。Redis 不可用时写侧静默降级（计数）；
		// 发射旁路异步、满即丢，热路径零阻塞。gatewayLiveActionsEmitter
		// 供 main_dispatch.go 注入 dispatch pipeline（model_enqueued /
		// node_enqueued / node_switch / model_switch / no_route）。
		gatewayLiveActionsEmitter = liveactions.NewEmitter(redisClientForCache.Client(), 0)
		defer gatewayLiveActionsEmitter.Close()
		chatHandler.SetLiveActions(gatewayLiveActionsEmitter)
		routingExec.SetLiveActions(gatewayLiveActionsEmitter)
		slog.Info("live_actions_emitter: wired",
			"redis_connected", redisClientForCache != nil && redisClientForCache.Client() != nil)
		// 2026-06-26: configurable recent-session reuse window. Default
		// is 5m (session.LastSystemSessionTTL). Operators can shorten it
		// to reduce the chance of two unrelated clients being merged.
		chatHandler.SetSessionReuseWindow(streaming.ParseSessionReuseWindow())
		// Track C C5 (2026-06-18): wire the idempotent dedup cache.
		// Default 100 entries / 5 min TTL; override via env.
		idempotentCap := 100
		idempotentTTL := 300 // seconds
		if v := os.Getenv("LLM_GATEWAY_IDEMPOTENT_CAP"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				idempotentCap = n
			}
		}
		if v := os.Getenv("LLM_GATEWAY_IDEMPOTENT_TTL"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				idempotentTTL = n
			}
		}
		chatHandler.SetIdempotentCache(streaming.NewIdempotentCache(idempotentCap, time.Duration(idempotentTTL)*time.Second))
		slog.Info("idempotent_cache_enabled",
			"cap", idempotentCap,
			"ttl_seconds", idempotentTTL,
		)

		slog.Info("routing executor enabled")
	} else {
		slog.Warn("routing executor disabled (no database connection)")
	}

	// ── Auth + Rate Limiting ──────────────────────────────────────────────
	keyVerifier := authentication.NewKeyVerifier()
	if dbConn != nil && dbConn.Enabled() {
		keyVerifier.SetDB(dbConn.Pool(), cfg.SecretKey)
		// 2026-09-04 availability: full api_keys replica in memory. Startup
		// full load + 5-minute delta sync (last_used_at watermark + invalid
		// set); a DB outage freezes the replica at its last state and
		// keeps authorizing instead of 503-ing. The periodic local snapshot
		// additionally lets a future cold boot authorize while the DB is
		// unreachable. LLM_GATEWAY_KEYSTORE_SYNC_INTERVAL=0 disables (pure
		// lazy verification as before). The deferred cancel is
		// function-scoped and runs before the dbConn close deferred earlier
		// in main (LIFO), so the sync never races pool shutdown.
		keyVerifier.SetSnapshotDir(keyStoreSnapshotDirFromEnv())
		if syncInterval := keyStoreSyncIntervalFromEnv(); syncInterval > 0 {
			keyStoreSyncCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			keyVerifier.StartKeyStoreSync(keyStoreSyncCtx, syncInterval)
			slog.Info("api key store sync enabled", "interval", syncInterval.String())
		}
	} else if snapshotDir := keyStoreSnapshotDirFromEnv(); snapshotDir != "" {
		// 2026-09-04 cold-start gear: database unreachable at boot. The
		// local snapshot (HMAC hashes + metadata, no key material) lets
		// authentication keep working until the database returns.
		keyVerifier.SetSecretKey(cfg.SecretKey)
		if n, err := keyVerifier.LoadSnapshot(snapshotDir); err != nil {
			slog.Warn("api key auth: no usable local snapshot, authentication store unavailable",
				"error", err, "snapshot_dir", snapshotDir)
		} else {
			slog.Warn("api key auth: database unavailable at boot, serving from local snapshot",
				"keys", n, "snapshot_dir", snapshotDir)
		}
	}
	if keyVerifier.Enabled() {
		// ★ 2026-11-23（211 配置优化 · §七 WARN #2）：★ 限流器的 Redis 来源改成
		// **三级选择**（★ 见 ratelimit.NewRedisLimiterPreferEnvOrClient）：
		//	① RATE_LIMIT_REDIS_URL / REDIS_URL（★ 运维显式指定，★ 优先）；
		//	② **网关已经装配好的 Redis 客户端**（★ redisClientForCache）；
		//	③ 都没有 ⇒ in-process（★ 既有降级）。
		//
		// ★ 为什么必须给 ②：★ 部署的 Redis 走 **Config 装配路径**
		// （★ LLM_GATEWAY_REDIS_ADDR 等），★ 而限流器原先只认
		// RATE_LIMIT_REDIS_URL / REDIS_URL ⇒ ★ **两者从不对上** ⇒ ★ 限流器一直
		// 静默退化成 **in-process** ⇒ ★ 211 是蓝绿双槽 ⇒ ★ 每个实例各有一份
		// 计数 ⇒ ★ **RPM/TPM 配额被放大到实例数倍** ⇒ ★ **成本保护被稀释**。
		// ★ key 空间独立（rl:rpm:* / rl:tpm:*）⇒ ★ 与 session/URSM 不撞。
		var sharedRLClient *redis.Client
		if redisClientForCache != nil {
			sharedRLClient = redisClientForCache.Client()
		}
		slidingRL := ratelimit.NewRedisLimiterPreferEnvOrClient(sharedRLClient)
		chatHandler.SetAuth(keyVerifier, slidingRL)
		// 2026-10-11: /v1/models 此前从未接上 KeyVerifier，而 AuthMiddleware 对
		// sk-* 故意放行（Rule 20 §2），于是任意 sk- 开头的字符串都能拉到全量
		// 模型清单。补上这一节委托链，详见 streaming/models.go 的 SetAuth。
		modelsHandler.SetAuth(keyVerifier)
		// /v1/embeddings handler (22 章 §22.2). providerClient + upClient
		// are both ready by this point.
		embeddingsHandler = streaming.NewEmbeddingsHandler(providerClient, upClient)
		embeddingsHandler.SetAuth(keyVerifier, slidingRL)
		if supplierAttemptRecorder != nil {
			embeddingsHandler.SetAttemptRecorder(supplierAttemptRecorder)
		}
		// 2026-09-14 audit #8: failed embedding candidates feed the shared
		// candidate_failure_logs / supplier_errors ledger, same as chat —
		// keeps credential quality views complete across all data planes.
		candidateFailureLedger := executors.NewCandidateFailureWriter(dbConn.Pool())
		embeddingsHandler.SetFailureLogger(candidateFailureLedger)
		// 2026-10-03 音频端点轮：转写/合成/MCP 三个面共享 AudioService。
		audioService = streaming.NewAudioService(providerClient, upClient)
		audioService.SetAuth(keyVerifier, slidingRL)
		if supplierAttemptRecorder != nil {
			audioService.SetAttemptRecorder(supplierAttemptRecorder)
		}
		// R40（R39 §七.3 移交收口）：音频候选失败与 chat/embeddings 同进
		// 共享台账——音频面此前在 credential quality 视图上不可见。
		audioService.SetFailureLogger(candidateFailureLedger)
		// ★ 模型策略（2026-11-27 三级配额制轮）：embeddings/音频三面此前
		//   不检查租户/组织/用户模型策略（审计发现：gemini 经 chat 间接
		//   继承、直连面零检查）⇒ 与 chat 面共享同一 Checker 单例接入。
		//   modelPolicy 在 main 前段构造（:1116 起），此处已就位；nil 时
		//   SetModelPolicy 仍安全（面内 nil 判定跳过 = 既有行为）。
		embeddingsHandler.SetModelPolicy(modelPolicy, resolver)
		audioService.SetModelPolicy(modelPolicy, resolver)
		audioTranscriptionsHandler = streaming.NewAudioTranscriptionsHandler(audioService)
		audioSpeechHandler = streaming.NewAudioSpeechHandler(audioService)
		audioMCPHandler = streaming.NewAudioMCPHandler(audioService)
		// 2026-10-06 ASR 多模型轮：refine（精细化转写）+ analyze（实时
		// 总结分析）共享鉴权；MCP 面同步暴露 refine_transcription /
		// analyze_transcription 两个工具。
		transformSvc := streaming.NewAudioTransformService(audioService)
		audioTransformHandler = streaming.NewAudioTransformHandler(transformSvc)
		audioMCPHandler.SetTransformService(transformSvc)
		// 2026-11-26 语音流式轮：级联语音会话编排（复用 audioService 的
		// ASR/TTS/鉴权，LLM 步走环回 chat 面）。
		audioConverseHandler = streaming.NewConverseHandler(streaming.NewConverseService(audioService))
		// 2026-10-26 多模态标准接口轮：文本三件套（标题/总结/分类）。
		// 只接鉴权不接 RPM limiter——环回 chat 步携带调用方 key 已计
		// 一次限流（authenticateNoRPM 的口径，见 summarize.go）。
		summarizeSvc := streaming.NewSummarizeService()
		summarizeSvc.SetAuth(keyVerifier)
		// 2026-10-27：asm 在线优先委托——长文本总结在 ai-session-manager
		// 在线时交给它的智能体端点（grounded 纪要；其 LLM 上游同样指向
		// 本地模型），离线/失败回退本服务的 map-reduce。LLM_GATEWAY_ASM_
		// BASE_URL 为空 = 关闭（恒走网关管线）。
		if asmBase := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ASM_BASE_URL")); asmBase != "" {
			asmPluginID := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ASM_PLUGIN_ID"))
			if asmPluginID == "" {
				asmPluginID = "ai-session-manager"
			}
			summarizeSvc.SetASMDelegate(asmBase, asmPluginID, "default", []byte(cfg.SecretKey))
			slog.Info("summarize asm delegate enabled", "base_url", asmBase, "plugin_id", asmPluginID)
		}
		summarizeHandler = streaming.NewSummarizeHandler(summarizeSvc)
		// 2026-10-08 Phase C：图/视频统一出口骨架（media 路由域）。
		imagesGenerationsHandler = streaming.NewImagesGenerationsHandler(providerClient, upClient)
		imagesGenerationsHandler.SetAuth(keyVerifier, slidingRL)
		if supplierAttemptRecorder != nil {
			imagesGenerationsHandler.SetAttemptRecorder(supplierAttemptRecorder)
		}
		videosGenerationsHandler = streaming.NewVideosGenerationsHandler(providerClient, upClient)
		videosGenerationsHandler.SetAuth(keyVerifier, slidingRL)
		if supplierAttemptRecorder != nil {
			videosGenerationsHandler.SetAttemptRecorder(supplierAttemptRecorder)
		}
		slog.Info("API key authentication + RPM rate limiting enabled")
	} else if cfg.SecretKey != "" {
		// 2026-09-14 audit H-P0-1: DB verifier unavailable (lite mode /
		// no-DB degraded boot). The middleware sk-* passthrough previously
		// left the data plane fully open. With a static key deployed, arm
		// the handler-side fallback so every data-plane request must present
		// exactly this key.
		chatHandler.SetStaticDataPlaneKey(cfg.SecretKey)
		slog.Warn("API key authentication: DB verifier unavailable — static secret-key-only auth enforced for all data-plane requests (sk-* keys rejected)")
	} else {
		exposed := storageRt.liteMode() // lite 模式即常态开放；full 降级态为临时暴露（full 热区装配 P3 的 runtime 非 nil 但非 lite）
		if exposed && os.Getenv("LLM_GATEWAY_LITE_ALLOW_UNAUTHENTICATED") != "1" {
			// R28-S-3 (2026-09-30 round 31): lite is a deliberate deployment
			// mode, not a transient degradation — shipping its data plane with
			// zero auth is a configuration hole. Refuse to start unless the
			// operator explicitly opts in to an open data plane. The full-mode
			// degraded boot below keeps the historical warn-and-continue.
			slog.Error("lite mode requires data-plane authentication: set LLM_GATEWAY_SECRET_KEY (static-key fallback), LLM_GATEWAY_KEYSTORE_SNAPSHOT_DIR (snapshot auth), or LLM_GATEWAY_LITE_ALLOW_UNAUTHENTICATED=1 to explicitly accept an unauthenticated data plane")
			os.Exit(1)
		}
		slog.Error("DATA PLANE UNAUTHENTICATED: api key verification unavailable and no static key configured — any bearer token is accepted. Set LLM_GATEWAY_SECRET_KEY (static-key fallback) or LLM_GATEWAY_KEYSTORE_SNAPSHOT_DIR (snapshot auth) to close this.",
			"lite_mode", exposed)
	}

	// ── Telemetry ─────────────────────────────────────────────────────────
	telemetryClient := telemetry.NewClient()
	// audit-24h-20260829-r5 §5.5: classify success-but-empty-response-body
	// on every persisted _request_logs row. Wired at process start so the
	// hook sees every INSERT/UPDATE that survives persistRequestLog.
	telemetry.RegisterEmptyResponseGate(telemetryClient)
	// 2026-09-05 审计 B2 接线：lite 模式（无 PG，telemetry Enabled 恒 false、
	// 请求日志不落盘）把 telemetry 持久化管道桥接到存储工厂——SQLite
	// _request_logs/sessions/session_turns + FileBodies 原文文件。full/未启用
	// 模式不注册 sink，全部路径行为零变化（full 热区装配 P3 的 runtime 非 nil
	// 但 liteMode()==false，必须走历史 PG 持久化，factory 亦为 nil）。
	// lite 会话读面（R28-S-2）：lite 块先捕获 reader，admin handler 创建后
	// 再注入（adminHandler 在本函数更晚处构造）。
	var liteSessionsReader func(ctx context.Context, tenantID string, opts *storage.ListOptions) ([]*storage.Session, error)
	if storageRt.liteMode() {
		telemetryClient.SetRequestLogSink(storageRt.newLiteRequestLogSink())
		slog.Info("storage lite mode: telemetry request log sink wired (SQLite _request_logs + session journal + file bodies)")
		// R28-S-1/S-2 (2026-09-30 round 31): lite 模式的能力边界显式声明——
		// 计费面（积分扣费/usage_ledger/对帐）不运行；cost_usd 依赖 PG 价表
		// （model_offers/pricing_plans），lite 无 PG 时恒 NULL（价表进 lite
		// 属产品决策，登记待 owner 拍板）；管理面 PG 端点 503，会话数据经
		// /api/lite/sessions 读 SQLite。
		slog.Warn("storage lite mode capability boundary: NO billing face (credits/usage_ledger/reconciliation); cost_usd is NULL without the PG price tables; admin PG endpoints return 503; sessions are readable via /api/lite/sessions")
		if sessionsStore := storageRt.factory.NewSessionStore(); sessionsStore != nil {
			liteSessionsReader = func(ctx context.Context, tenantID string, opts *storage.ListOptions) ([]*storage.Session, error) {
				return sessionsStore.ListSessions(ctx, tenantID, opts)
			}
		}
	}
	// H3 请求侧镜像（2026-09-24 方案）：full 热区装配时把 RequestMirror 的
	// fire-and-forget 投递闭包注入 telemetry——persistRequestLog 顶部与 PG 往返
	// 之前镜像三件套，PG 不可用时镜像仍写入。lite / 热区关闭 / request_mirror
	// 关闭时 bodyMirrorFn() 为 nil，telemetry 保持纯落库行为。
	if mirrorFn := storageRt.bodyMirrorFn(); mirrorFn != nil {
		telemetryClient.SetBodyMirror(mirrorFn)
		slog.Info("storage hotzone: telemetry request body mirror wired (fire-and-forget, fail-open)")
	}
	if dbConn != nil && dbConn.Enabled() {
		telemetryClient.SetDB(dbConn.Pool())

		// WP4: Enable outbox writer for Gateway → ASM event delivery
		// Only when both ASM_INTERNAL_ENDPOINT and
		// AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET are configured.
		// The actual INSERT happens in insertRequestLog() using its pgx.Tx.
		asmEndpoint := strings.TrimSpace(os.Getenv("ASM_INTERNAL_ENDPOINT"))
		hmacSecret := gatewayEventSecret()
		if asmEndpoint != "" && hmacSecret != "" {
			// Pass a non-nil writer as a feature flag. The writer itself is not used;
			// insertRequestLog() directly executes INSERT via tx.Exec().
			telemetryClient.SetOutboxWriter(&outboxWriterStub{})
			slog.Info("outbox writer enabled for telemetry", "asm_endpoint", asmEndpoint)
		} else {
			slog.Info("outbox writer disabled: incomplete ASM configuration",
				"endpoint_configured", asmEndpoint != "",
				"secret_configured", hmacSecret != "")
		}
	} else {
		slog.Warn("telemetry client created WITHOUT database connection",
			"dbConn_nil", dbConn == nil,
			"dbConn_enabled", dbConn != nil && dbConn.Enabled(),
			"telemetry_will_be_disabled", true)
	}

	// Startup validation: log telemetry initialization state
	slog.Info("telemetry client initialized",
		"dbPool_set", telemetryClient.Enabled(),
		"has_dbPool", false, // telemetryClient doesn't expose this; use Enabled() as proxy
		"hooks_pending", true)
	if !telemetryClient.Enabled() {
		slog.Warn("telemetry DISABLED at startup — live stream, chat handler, embeddings will NOT receive telemetry",
			"action_required", "check database connection and credentials",
			"dbConn_nil", dbConn == nil,
			"dbConn_enabled", dbConn != nil && dbConn.Enabled())
	}

	// Wire telemetry to handlers regardless of Enabled() state;
	// handlers will no-op if client is disabled, but this ensures
	// they're ready when telemetry becomes enabled later.
	chatHandler.SetTelemetry(telemetryClient)
	if embeddingsHandler != nil {
		embeddingsHandler.SetTelemetry(telemetryClient)
	}

	// 2026-07-15: clientprofile 画像管线接通（消费 EventEmitter → ProfileWorker →
	// client_profiles / client_behavior_events 表）。Setup 内部启动 RunLoop goroutine。
	if dbConn != nil && dbConn.Enabled() {
		pub := bus.NewPGPublisher(dbConn.Pool(), slog.Default())
		profileBundle, profileErr := integration.SetupClientProfileIntegration(
			context.Background(),
			bus.AsPGDB(dbConn.Pool()),
			nil, // *sql.DB 桥接复用 main pipeline 已有的 nil-safe 模式（同位 detector/checker）
			pub,
			integration.ClientProfileLoopConfig{
				Interval:  5 * time.Second,
				BatchSize: 10,
				Logger:    slog.Default(),
			},
		)
		if profileErr == nil && profileBundle != nil {
			chatHandler.SetProfileEmitter(profileBundle.Emitter)
			slog.Info("clientprofile: bundle wired into chatHandler",
				"worker", profileBundle.Worker.Name())
			defer func() {
				if profileBundle.Cancel != nil {
					profileBundle.Cancel()
				}
			}()
		} else {
			slog.Warn("clientprofile: SetupClientProfileIntegration failed; profile disabled",
				"error", profileErr)
		}
	}

	// Telemetry wiring is now done at startup regardless of Enabled() state.
	// This log reflects current enabled state for operator visibility.
	if telemetryClient.Enabled() {
		slog.Info("telemetry emission enabled (chatHandler + routingExec + live stream)")
	} else {
		slog.Warn("telemetry DISABLED — no request logs will be persisted; live stream will be empty",
			"check", "database connectivity and credentials")
	}

	// ── Live request stream SSE hub (2026-07-03) ───────────────────
	// Fans out newly-persisted _request_logs rows to dashboard clients
	// at GET /api/admin/live-stream. Created here (not in admin) so
	// we have access to the database pool and the telemetry client.
	// Without a DB the hub still relays live broadcasts from
	// telemetry — only the initial replay is empty.
	// 2026-07-06: RedisClient wired for 1-hour persistent cache.
	// 2026-07-09: cached snapshot TTL/cleanup interval are configurable.
	// Cleanup follows TTL unless explicitly overridden.
	// 2026-07-16: snapshot refresh interval (30 min default) — env LLM_GATEWAY_LIVE_STREAM_SNAPSHOT_REFRESH_INTERVAL.
	liveStreamCachedTTL, liveStreamCachedCleanup := liveStreamCachedDurationsFromEnv()
	liveStreamSnapshotRefresh := positiveDurationEnv(
		"LLM_GATEWAY_LIVE_STREAM_SNAPSHOT_REFRESH_INTERVAL",
		30*time.Minute,
	)
	var liveStreamHub *admin.LiveStreamSSEHub
	// 2026-08-25: telemetry onEmitted 转发器引用。声明提升到 main 顶层作用域,
	// 因为 wiring 在 ~2000 行、关停块在 ~6000 行, 两处必须引用同一实例
	// (先 stop 转发器、再 stop hub, 对齐生产者→消费者的关停顺序)。
	var liveStreamEmittedFwd *liveStreamEmittedForwarder
	// probeStreamHub (2026-08-11) mirrors the live request stream for the
	// 自检 tab. Declared at this scope so it can be constructed in the
	// system-monitor wiring block and later wired into probe emitters.
	var probeStreamHub *admin.ProbeSSEHub
	var freePoolSSEHub *admin.FreePoolSSEHub
	var anomalyHarvester *streaming.AnomalyHarvester
	var integrityDriftWorker *bg.IntegrityFingerprintDrift
	var integrityHarvester *bg.IntegrityHarvester
	var integrityProbePlanner *bg.IntegrityProbePlanner

	// Always create live stream hub; DB-backed features (replay, node status)
	// are enabled only when database is available.
	// Without DB, hub relays live broadcasts from telemetry — initial replay empty.
	dbPool := (*pgxpool.Pool)(nil)
	if dbConn != nil && dbConn.Enabled() {
		dbPool = dbConn.Pool()
	}
	liveStreamHub = admin.NewLiveStreamSSEHub(dbPool, admin.LiveStreamConfig{
		BroadcastQueueSize:            2048,
		InitialReplayLimit:            200,
		IdleThreshold:                 admin.LiveStreamIdleThreshold,
		IdleTickInterval:              10 * time.Second,
		KeepaliveInterval:             25 * time.Second,
		RedisClient:                   fpSlotRedis, // reuse the existing Redis connection
		CachedSnapshotTTL:             liveStreamCachedTTL,
		CachedSnapshotCleanupInterval: liveStreamCachedCleanup,
		SnapshotRefreshInterval:       liveStreamSnapshotRefresh,
	})
	go liveStreamHub.Run()

	if dbPool != nil {
		// V3.2 BE-A4: the hub emits node status from a cached DB projection.
		// Refreshing outside the SSE goroutine keeps the 2s fan-out tick cheap.
		liveNodeStatusCache, stopLiveNodeStatusRefresh := startLiveNodeStatusRefresh(dbPool, 2*time.Second, fpSlots)
		defer stopLiveNodeStatusRefresh()
		liveStreamHub.SetNodeStatusProvider(liveNodeStatusCache.get)
		slog.Info("live stream hub: DB-backed replay and node status enabled")
	} else {
		slog.Warn("live stream hub created WITHOUT database — initial replay empty, node status disabled",
			"dbConn_nil", dbConn == nil,
			"dbConn_enabled", dbConn != nil && dbConn.Enabled())
	}

	// Publish terminal live-stream updates only after the request log
	// transaction commits. Emitting before persistence allowed a green
	// tile to reach the dashboard before GET /api/logs/{id} could see it.
	// The provider_id→catalog_code resolution is bounded by the hub's
	// 2026-08-25 两阶段实时流契约（取代此前"仅在事务提交后发布"的单一
	// persisted 契约 —— 那会让 DB 缺失/延迟直接挡住实时显示）:
	//
	//   阶段一 emitted   — telemetry EmitRequestLog 在入 DB 队列前、请求热路径
	//                      goroutine 上同步触发 onEmitted。回调只做浅拷贝 +
	//                      select-default 投递（liveStreamEmittedForwarder.emit）,
	//                      provider 解析（≤200ms DB 查找）与 Publish 移到转发器的
	//                      单消费者 goroutine → 请求一被接收就进实时流, 不被
	//                      DB 写入节奏阻塞。
	//   阶段二 persisted — 落库后补偿最终状态, 与阶段一走同一转发器 FIFO
	//                      (2026-08-25 审计修正: 两路直发无顺序保证, DB 慢时
	//                      forwarder 积压会让晚到的 in_progress 把前端已显示
	//                      的终态卡片回退 —— 同一 FIFO + 单消费者恒保
	//                      in_progress → terminal 顺序, 见 forwarder type doc)。
	//
	// 2026-08-27: restored from deployed build 298201fe0 after d2cbaf88b
	// collapsed this back to a single direct Publish hook.
	if telemetryClient != nil {
		hub := liveStreamHub
		fwd := newLiveStreamEmittedForwarder(hub)
		liveStreamEmittedFwd = fwd
		go fwd.run()
		telemetryClient.SetOnRequestLogEmitted(func(entry *telemetry.RequestLogEntry) {
			requestdetail.CaptureFromEntry(entry)
			fwd.emit(entry)
		})

		slog.Info("telemetry onEmitted forwarder wired → live stream SSE hub (pre-DB in_progress projection) + request detail capture")
		// 阶段二: persisted → 最终状态补偿。经同一转发器 FIFO 发布(顺序保证
		// 见上), 回调在 telemetry worker 上仍只做非阻塞投递 —— 比 旧直发
		// Publish 回调更轻, 不会拖慢 telemetry 落库 worker。
		horizonCanary := dataHorizonCanaryHook(hub, nil)
		telemetryClient.AddOnRequestLogPersisted(func(entry *telemetry.RequestLogEntry) {
			horizonCanary(entry)
			fwd.persist(entry)
		})
		telemetryClient.AddOnRequestLogPersisted(requestdetail.ClearAfterPersist)

		slog.Info("telemetry onPersisted wired → live stream SSE hub via forwarder FIFO (post-commit compensation) + request detail clear")
	} else {
		slog.Warn("live stream hub created but telemetryClient is nil; no data will flow to swim lanes")
	}
	if telemetryClient != nil && !telemetryClient.Enabled() {
		slog.Warn("telemetryClient.Enabled() == false; live stream hub will receive no onEmitted/onPersisted callbacks")
	}

	slog.Info("live request stream hub enabled (sse /api/admin/live-stream)",
		"cached_snapshot_ttl", liveStreamCachedTTL.String(),
		"cached_snapshot_cleanup_interval", liveStreamCachedCleanup.String())

	// ── Request WAL (Request Logger) ───────────────────────────────────────
	// 2026-06-22: Synchronous initial log + async batch updates for request lifecycle.
	// Uses same DB pool as telemetryClient. Disabled if env var LLM_GATEWAY_REQUEST_WAL_DISABLE=true.
	var requestLogger *telemetry.RequestLogger
	if dbConn != nil && dbConn.Enabled() && os.Getenv("LLM_GATEWAY_REQUEST_WAL_DISABLE") != "true" {
		requestLogger = telemetry.NewRequestLogger(dbConn.Pool(), &telemetry.RequestLoggerConfig{
			QueueSize:    10000,
			BatchSize:    50,
			FlushTimeout: 100 * time.Millisecond,
			Enabled:      true,
		})
		chatHandler.SetRequestLogger(requestLogger)
		slog.Info("request WAL enabled", "queue_size", 10000, "batch_size", 50)
	}

	// 2026-07-15: Mirror _request_logs.attachments JSONB into the relational
	// public.request_attachments table (migration 401). Best-effort hook:
	// any DB error is logged but never blocks the primary INSERT.
	if telemetryClient != nil && dbConn != nil && dbConn.Enabled() {
		attachmentRepo := attachments.NewRepository(dbConn.Pool())
		telemetryClient.AddOnRequestLogPersisted(attachmentmirror.PersistHook(attachmentRepo))
		slog.Info("attachment mirror enabled (request_attachments relational write)")
	}

	// 2026-07-21: V2 sessions shadow write (public.sessions / session_turns /
	// session_bodies / session_turn_logs). Feature-flagged via
	// sessions_v2.enabled + sessions_v2.shadow_write in the hot-reload
	// settings system. Best-effort hook: any DB error is logged but never
	// blocks the primary INSERT. Schema prerequisite: migration 430 must
	// have been applied on the target database.
	if telemetryClient != nil && dbConn != nil && dbConn.Enabled() {
		sessionV2Writer = initSessionV2Writer(dbConn.Pool())
		if sessionV2Writer != nil {
			// H3 请求侧镜像（2026-09-24 方案）：full 热区装配时给
			// SessionWriterV2 注入镜像 seam——turn bodies 写入成功后
			// fire-and-forget 投递三件套（per-turn + final_full）。lite /
			// 热区关闭 / request_mirror 关闭时 bodyMirrorFn() 为 nil，
			// SessionWriterV2 零开销 no-op。
			if mirrorFn := storageRt.bodyMirrorFn(); mirrorFn != nil {
				sessionV2Writer.SetBodyMirror(mirrorFn)
				slog.Info("storage hotzone: session v2 body mirror wired (fire-and-forget, fail-open)")
			}
			// session_dim 维度（任务/项目/属主/客户端）随同一 hook 维护：
			// 旧 350/358 触发器链路在部分环境缺失，这里以 Go 侧 best-effort
			// UPSERT 兜底，/admin/turns 的项目→任务层级依赖该表。
			sessionDimWriter := sessionv2mirror.NewSessionDimWriter(dbConn.Pool())
			// S4 交接（2026-10-13）：session_summaries 聚合此前由
			// _request_logs_hot 触发器喂养，停写后断粮。summary 写入器接管
			// 同样的聚合维护（v1 写入开启时自 no-op，翻转即交接、无双计数）。
			sessionSummaryWriter := sessionv2mirror.NewSessionSummaryDimWriter(dbConn.Pool())
			telemetryClient.AddOnRequestLogPersisted(sessionv2mirror.PersistHook(sessionV2Writer, sessionDimWriter, sessionSummaryWriter))
			slog.Info("session V2 shadow write hook registered (live feature-gated; public.sessions public.session_turns public.session_bodies public.session_turn_logs + session_dim + session_summaries(S4 交接)")

		}

		// audit-data-closure-C (2026-08-31): start the durable retry reaper
		// for session aggregate snapshot updates. The writer enqueues outbox
		// rows in the turn+bodies transaction; the reaper drains them with
		// FOR UPDATE SKIP LOCKED and exponential backoff so a failed
		// aggregate update (kill -9, DB blip, advisory-lock timeout) is
		// eventually recovered instead of being permanently off-by-one.
		// Bound to the gateway lifecycle context (the shutdown goroutine
		// cancels it via Stop before the pool is closed).
		sessionAggregateOutboxReaperForShutdown = startSessionAggregateOutboxReaper(context.Background(), dbConn.Pool())
		if sessionAggregateOutboxReaperForShutdown != nil {
			slog.Info("session aggregate outbox reaper started (FOR UPDATE SKIP LOCKED, 30s tick, batch=100, max_attempts=10)")
		}
		sessionBodiesCleanupForShutdown = startSessionBodiesCleanupWorker(dbConn.Pool())

		// Spec §12 GAP 2 closure (2026-09-15, migration 712): durable replay
		// queue for the sessionv2mirror shadow write. Failed mirror writes
		// (timeout / DB error / all 8 slots busy) register in
		// session_mirror_outbox with the full entry JSON; this reaper drains
		// them so a V2 outage or slot exhaustion no longer silently drops
		// turns (observed 3.71%/24h on the local deployment). Bound to the
		// gateway lifecycle context like the aggregate reaper above.
		sessionMirrorOutboxReaperForShutdown = startSessionMirrorOutboxReaper(context.Background(), dbConn.Pool(), sessionV2Writer)
		if sessionMirrorOutboxReaperForShutdown != nil {
			slog.Info("session mirror outbox reaper started (GAP-2 replay: FOR UPDATE SKIP LOCKED, 30s tick, batch=100, max_attempts=10)")
		}

		// turn-digest 第二阶段 (2026-09-04): 回填存量 session_turns.digest
		// NULL 行的 jsonb envelope。限速默认 100 rows/s、幂等（digest IS NULL
		// 守卫）、空闲指数退避；可通过 SESSIONS_V2_DIGEST_BACKFILL_ENABLED=false
		// 关闭。与 reaper 同样绑定网关生命周期。
		sessionDigestBackfillForShutdown = startSessionDigestBackfill(context.Background(), dbConn.Pool())
		// request_status 存量回填：限速默认 100 rows/s、幂等
		// （AND request_status IS NULL 守卫）、游标式分页；可通过
		// SESSIONS_V2_REQUEST_STATUS_BACKFILL_ENABLED=false 关闭。
		// 源表被删后自动安静停摆。
		sessionRequestStatusBackfillForShutdown = startSessionRequestStatusBackfill(context.Background(), dbConn.Pool())
	}

	// v3 (2026-06-19) session-level intelligent compression.
	// Builds SessionCache (L1+L2+L3) and SessionCompressor (orchestrator),
	// then wires them into the chat handler. Feature-flagged via
	// LLM_GATEWAY_SESSION_COMPRESSOR_DISABLE so the deploy can roll back
	// instantly without code change. Captures `exec` from the outer scope.
	var scCache *compression.SessionCache // 2026-07-03: outer-scope for approval integration
	if !compressorSessionDisabled() {
		// Keep proactive compression available even when Redis or PostgreSQL is
		// temporarily unavailable. NewSessionCache accepts nil backends, so L1
		// remains a useful per-process fallback instead of disabling the entire
		// compressor because one lower tier is degraded.
		scCache = compression.NewSessionCache(
			redisBackendFromClient(redisClientForCache),
			dbBackendFromPool(dbConn),
		)

		// V2 components initialization (Phase V2-2.4)
		var sessionCacheV2 *v2.SessionCacheV2
		var outboundBuilder *v2.OutboundBuilder
		if dbConn != nil && dbConn.Enabled() && dbConn.Pool() != nil {
			scCache.SetTurnReader(v2.NewTurnReader(dbConn.Pool()))

			// Initialize V2 components for compression
			turnReader := v2.NewTurnReader(dbConn.Pool())
			outboundBuilder = v2.NewOutboundBuilder(turnReader)

			// Initialize SessionCacheV2 with Redis support
			// Use cfg.RedisAddr + cfg.RedisDB from outer scope (2026-08-25:
			// session:v2 governance cache must respect db isolation, no longer
			// hardcoded to db=0).
			// Task 4.2 + H2/P3: lite 走 mode-aware 装配（摘除 L2、注入 L1.5）；
			// full 热区走 WithMode(full, fileCache)（保留 L2、注入 L1.5，读链
			// L1→L1.5→L2→L3）；未启用双模式（runtime nil）保持历史构造不变。
			sessionCacheV2 = storageRt.newSessionCacheV2(dbConn.Pool(), cfg.RedisAddr, cfg.RedisDB)
			sessionCacheV2ForShutdown = sessionCacheV2

			slog.Info("v2 session components initialized",
				"outbound_builder", outboundBuilder != nil,
				"session_cache_v2", sessionCacheV2 != nil,
				"redis_addr", cfg.RedisAddr)
		} else if storageRt.liteMode() {
			// Task 4.2: lite 模式且 PG 被跳过时仍装配 V2 缓存（L1 + L1.5 文件
			// 两层，L3 无 db 时等价于永远 miss），保证压缩链路不依赖 PostgreSQL。
			sessionCacheV2 = storageRt.newSessionCacheV2(nil, "", 0)
			sessionCacheV2ForShutdown = sessionCacheV2
			slog.Info("v2 session components initialized (lite, no PostgreSQL)",
				"session_cache_v2", sessionCacheV2 != nil)
		}
		// Shared LLM-compaction dependencies: used by both the proactive
		// SessionCompressor and the reactive RecoveryCoordinator so both
		// paths run the same lossless summary. Built once here to avoid
		// constructing two adapter chains.
		compactionDeps := NewDependenciesFromExecutor(routingExec)

		// docs/omni-ref3 C3: compression result memo. OFF by default — set
		// LLM_GATEWAY_COMPRESSION_MEMO_TTL to a positive duration (e.g. "5m")
		// to enable. Requires Redis; without a client the memo stays disabled.
		var resultMemo *compression.ResultMemo
		if memoTTLRaw := os.Getenv("LLM_GATEWAY_COMPRESSION_MEMO_TTL"); memoTTLRaw != "" {
			memoTTL, memoErr := time.ParseDuration(memoTTLRaw)
			switch {
			case memoErr != nil || memoTTL <= 0:
				slog.Warn("compression memo disabled: invalid LLM_GATEWAY_COMPRESSION_MEMO_TTL",
					"value", memoTTLRaw, "error", memoErr)
			case fpSlotRedis == nil:
				slog.Warn("compression memo disabled: no Redis client available",
					"requested_ttl", memoTTL.String())
			default:
				resultMemo = compression.NewResultMemo(fpSlotRedis, memoTTL)
				slog.Info("compression result memo enabled (C3)", "ttl", memoTTL.String())
			}
		}

		scDeps := compression.SessionCompressorDeps{
			Cache:          scCache,
			CacheV2:        sessionCacheV2,  // V2 cache (Phase V2-2.4)
			Builder:        outboundBuilder, // V2 builder (Phase V2-2.4)
			CompactionDeps: compactionDeps,
			ResultMemo:     resultMemo, // nil = memo disabled (C3)
		}
		chatHandler.SetSessionCompressor(compression.NewSessionCompressor(scDeps))
		slog.Info("v3 session-level compressor wired",
			"l1_in_memory", true,
			"l2_redis", redisClientForCache != nil,
			"l3_postgres", dbConn != nil && dbConn.Enabled())

		// v5 (2026-06-25) session-aware smart recovery coordinator.
		// Summarizer is wired so the reactive (4xx context_length_exceeded)
		// path produces a structured LLM summary (preserving original goal,
		// progress, and plan) instead of degrading to mechanical trim.
		// When compactionDeps has no Provider/Memora, NewSummaryFunc returns
		// a func that always reports ok=false → falls back to mechanical trim,
		// so deployments without an LLM endpoint keep existing behaviour.
		if routingExec != nil {
			rcDeps := compression.RecoveryDeps{
				Cache:      scCache,
				V2Meta:     sessionCacheV2,
				V2Builder:  outboundBuilder,
				Summarizer: compression.NewSummaryFunc(compactionDeps),
			}

			routingExec.RecoveryCoord = compression.NewRecoveryCoordinator(rcDeps)
			slog.Info("v5 smart recovery coordinator wired (session-aware incremental compression)")
		}
	} else {
		slog.Info("v3 session-level compressor disabled by LLM_GATEWAY_SESSION_COMPRESSOR_DISABLE")
	}

	// ── Prompt-cache optimization (rtk borrowing, 2026-07-06) ───────────────
	// (a) prefix.Stabilize: reorders messages by stability class to maximise
	//     upstream KV-prefix-cache hits. Default ON; the transform is
	//     idempotent + fail-open so it can never break a request. Disable
	//     with LLM_GATEWAY_PROMPT_CACHE_STABILIZE=0.
	// (b) CacheInjector: places cache_control markers on the stabilized
	//     boundary for candidates that declare SupportsPromptCache. Default
	//     OFF (opt-in via LLM_GATEWAY_PROMPT_CACHE_INJECT=1) because it
	//     depends on candidate.CacheMode data accuracy.
	stabilizeOn := envBool("LLM_GATEWAY_PROMPT_CACHE_STABILIZE", true)
	chatHandler.SetPromptCacheStabilize(stabilizeOn)
	if stabilizeOn {
		slog.Info("prompt-cache prefix stabilization enabled (cache/prefix.Stabilize)")
	}
	if sessionMgr != nil {
		chatHandler.SetCacheInjector(session.NewCacheInjector(sessionMgr))
		if envBool("LLM_GATEWAY_PROMPT_CACHE_INJECT", false) {
			chatHandler.SetPromptCacheInject(true)
			slog.Info("prompt-cache-control injection enabled (session.CacheInjector) — opt-in")
		}
	}

	// ── Phase 2: Meta-tools handler ─────────────────────────────────────
	if dbConn != nil && dbConn.Enabled() {
		metaHandler := metatools.NewHandler(dbConn.Pool())
		interceptor := streaming.NewMetaToolInterceptor(metaHandler)
		chatHandler.SetMetaToolInterceptor(interceptor)
		slog.Info("Phase 2 meta-tools interceptor wired (list_categories, load_tools)")
	} else {
		slog.Info("Phase 2 meta-tools disabled (no DB)")
	}

	// ── Phase 3: Tool Registry ──────────────────────────────────────────
	var toolRegistryAPI *admin.ToolRegistryAPI
	var toolRegistry *registry.ToolRegistry
	// ★ W1：billing retry worker 的停机句柄（下方 maas 块赋值；shutdown 序列
	//   调用）。nil = worker 未启动，Stop 分支自然跳过。
	var billingRetryWorkerStop context.CancelFunc
	// 2026-11-30 L176 合流订正：上注所述「悬空句柄」的实现文件（maas/billing
	// cron.go）已随 billing 数据面车道成批入库；本处恢复 cron 停机句柄声明，
	// 下方 billing 块 SetupCronJobs 赋值，shutdown 序列调用 Stop。nil = cron
	// 未启动，Stop 分支自然跳过。
	var billingCronJobs *billing.CronJobs
	if dbConn != nil && dbConn.Enabled() {
		toolRegistry = registry.NewToolRegistry(dbConn.Pool(), slog.Default())
		adapter := registry.NewAdapter(toolRegistry)
		chatHandler.SetToolRegistry(adapter)
		toolRegistryAPI = admin.NewToolRegistryAPI(toolRegistry)
		slog.Info("Phase 3 tool registry wired (tool_ids expansion)")
	} else {
		slog.Info("Phase 3 tool registry disabled (no DB)")
	}

	if dbConn != nil && dbConn.Enabled() {
		maasSvc := maas.NewService(dbConn.Pool())
		chatHandler.SetMaas(maasSvc)
		if audioService != nil {
			audioService.SetMaas(maasSvc)
			audioService.SetUsageLogger(streaming.NewPGAudioUsageLogger(dbConn.Pool()))
		}
		slog.Info("maas credits billing enabled")

		// Fill missing hourly consumption buckets from already posted request
		// debits so the admin dashboard can use retained billing evidence.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if _, err := maasSvc.BackfillCreditConsumptionBuckets(ctx, 90); err != nil {
				slog.Warn("maas: startup backfill of credit consumption buckets failed",
					"error", err)
			}
		}()

		// P0-3: Start billing retry worker for async credit deduction
		// This worker processes failed billing attempts from the retry queue.
		// ★ 2026-11-27 12h 审计轮（W1 根修）：worker 生命周期接优雅停机——
		//   此前 go worker.Start(context.Background()) 无任何取消通道，
		//   SIGTERM 时批处理被硬杀（retrying 行虽可自愈，但半截批次/在途
		//   advisory 锁要等事务超时才释放）。workerCtx 由下方 shutdown 序列
		//   （billingRetryWorkerStop）显式取消，worker 的 ctx.Done 分支退出。
		if maasSvc != nil && maasSvc.Enabled() {
			worker := bg.NewBillingRetryWorker(
				maasSvc,
				5*time.Minute, // scan interval
				100,           // batch size
			)

			workerCtx, workerCancel := context.WithCancel(context.Background())
			billingRetryWorkerStop = workerCancel
			go worker.Start(workerCtx)

			slog.Info("billing retry worker started",
				"interval", 5*time.Minute,
				"batch_size", 100)
		}
	}

	// ── Attachment Extractor (2026-07-01) ───────────────────────────────
	// 从请求体中提取 base64/data-URI 附件并保存到存储后端。
	// 配置项：
	//   LLM_GATEWAY_STORAGE_TYPE          : "filesystem" | "oss" | "s3" | "minio" | "cloudreve"
	//                                       （未设置 = filesystem，旧行为）
	//   LLM_GATEWAY_ATTACHMENT_DIR        : 文件系统后端根目录 (默认 ./data/attachments)
	//                                       —— 当 STORAGE_TYPE=filesystem 时使用
	//   LLM_GATEWAY_ATTACHMENT_MAX_SIZE   : 单文件上限（字节，默认 10MB）
	//   LLM_GATEWAY_OSS_* / S3_* / CLOUDREVE_* : 对应后端的认证/端点变量
	//                                          （详见 domains/attachments/storage_config.go）
	//
	// initAttachmentStorage 是 boot 接线入口：
	//   - 默认行为不变（filesystem / unset 走 LocalStorageBackend）
	//   - 显式 opt-in 到 oss / s3 / cloudreve 时走对应后端构造
	//   - 任何错误退化到 filesystem + Warn，不阻塞启动
	// 详见 cmd/gateway/attachment_storage_init.go。
	defaultAttachmentDir := "./data/attachments"
	if envDir := os.Getenv("LLM_GATEWAY_ATTACHMENT_DIR"); envDir != "" {
		defaultAttachmentDir = envDir
	}
	attachmentStorage, attachmentBackendType := initAttachmentStorage(defaultAttachmentDir)
	slog.Info("attachment extractor: storage backend selected",
		"type", attachmentBackendType,
		"dir", defaultAttachmentDir)
	if attachmentStorage != nil {
		attachmentExtractor := attachments.NewExtractor(attachmentStorage)
		chatHandler.SetAttachmentExtractor(attachmentExtractor)
		slog.Info("attachment extractor enabled",
			"type", attachmentBackendType,
			"max_size_mb", attachmentStorage.MaxSize/(1024*1024))

		// MM-2 (doc 19): URL 拉取回退——目标 provider 矩阵判定不支持
		// url source 而出站 body 以网关 URL 引用附件时，从自身存储取回
		// 内容重新内联 base64。默认 OFF；依赖公开 base URL（与 MM-1
		// 共用 LLM_GATEWAY_ATTACHMENT_PUBLIC_BASE_URL）。
		if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ATTACHMENT_URL_FETCH_FALLBACK")); v != "" && v != "0" {
			base := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ATTACHMENT_PUBLIC_BASE_URL"))
			if base == "" {
				slog.Warn("attachments: URL fetch fallback disabled: LLM_GATEWAY_ATTACHMENT_PUBLIC_BASE_URL not set")
			} else if routingExec != nil {
				routingExec.AttachmentURLFetchFallback = attachments.NewURLFetchFallback(base, attachmentStorage)
				slog.Info("attachments: URL fetch fallback enabled", "base_url", base)
			}
		}
	}

	// ── Model Discovery ─────────────────────────────────────────────────
	// A traffic-only blue-green candidate must serve requests and readiness
	// checks without claiming leases or starting background writers. Reuse
	// the existing data-plane gates so this role remains compatible with
	// the established worker ownership model.
	bgDataPlaneOnly := strings.EqualFold(cfg.BGMode, "data-plane") || cfg.IsTrafficOnly()
	var discoverySvc *discovery.Service
	var fernetKey []byte
	var keyring *secret.Keyring
	// SR-12: durable recovery worker (nil unless the durable flag + store
	// prerequisites armed it); stopped before the DB pool closes.
	var durableWorker *streaming.DurableRecoveryWorker
	if dbConn != nil && dbConn.Enabled() {
		modelsHandler.SetDB(dbConn.Pool())

		// Derive credential decryption keys early so discovery can use them
		var ferr error
		fernetKey, ferr = secret.FernetKeyFromSecret(cfg.SecretKey, cfg.CredentialEncryptionKey)
		if ferr != nil {
			slog.Warn("fernet key unavailable", "error", ferr)
			fernetKey = nil
		}
		// Gating on the credential key alone left deploys without it running
		// keyring-less: every AES-GCM credential then failed with "no
		// decryption key available" even though KeyringFromEnv's documented
		// priority (KEYRING_JSON → credential key → SECRET_KEY SHA-256) still
		// had a source left. Attempt init whenever any source exists;
		// KeyringFromEnv returns ErrNoKey only when all three are absent
		// (incident 2026-09-05: provider 587, all credentials undecryptable).
		if cfg.CredentialEncryptionKey != "" || cfg.SecretKey != "" || strings.TrimSpace(os.Getenv("KEYRING_JSON")) != "" {
			if kr, kErr := secret.KeyringFromEnv(cfg.SecretKey, cfg.CredentialEncryptionKey); kErr != nil {
				slog.Warn("AES-GCM keyring init failed, falling back to Fernet only", "error", kErr)
			} else {
				keyring = kr
				slog.Info("AES-GCM keyring initialized")
			}
		}

		// ── SR-12 durable execution wiring (doc 18 §11.2/§11.3, §19.1) ──
		// Only armed when the durable flag is on AND both the task store
		// prerequisites (DB pool + keyring) exist; otherwise fail closed —
		// the handler never sees a durable store and no 202 path exists.
		if cfg.RequestSurvivalDurableEnabled {
			switch {
			case keyring == nil:
				slog.Warn("durable requested but keyring unavailable; durable creation disabled (fail closed)")
			default:
				durableStore := durable.NewStore(dbConn.Pool(), keyring)
				chatHandler.SetDurableExecution(durableStore, cfg.RequestSurvivalEnabledForTenant, streaming.DurableExecutionOptions{
					Deadline: time.Duration(cfg.RequestSurvivalDurableDeadlineSeconds) * time.Second,
				})
				// The pending cache gains the PG 回源 source (doc 18 §12.1):
				// Redis projection loss must not lose task state/results.
				pendingStore = pending.NewStoreWithFallback(fpSlotRedis, time.Duration(cfg.PendingTTLSeconds)*time.Second, pending.NewPGSource(dbConn.Pool(), keyring))
				if routingExec != nil {
					routingExec.PendingStore = pendingStore
				}
				durableRunner := streaming.NewDurableAttemptRunner(routingExec, providerClient, keyVerifier)
				durableWorker = streaming.NewDurableRecoveryWorker(durableStore, pendingStore,
					durableRunner,
					streaming.DurableWorkerOptions{
						Lease:       time.Duration(cfg.RequestSurvivalWorkerLeaseSecs) * time.Second,
						MaxRetries:  cfg.RequestSurvivalMaxAttempts,
						RetryBase:   time.Duration(cfg.RequestSurvivalRetryBaseSeconds) * time.Second,
						RetryMax:    time.Duration(cfg.RequestSurvivalRetryMaxSeconds) * time.Second,
						WorkerCount: cfg.RequestSurvivalWorkerCount,
					})
				// Every detached execution of one durable task shares the
				// worker-owned budget, mirroring the foreground coordinator's
				// request-wide UpstreamAttemptBudget.
				durableRunner.BudgetProvider = durableWorker.BudgetForTask
				durableWorker.Start(context.Background())
				slog.Info("durable_recovery_worker_started",
					"durable_deadline_sec", cfg.RequestSurvivalDurableDeadlineSeconds,
					"worker_lease_sec", cfg.RequestSurvivalWorkerLeaseSecs,
					"worker_count", cfg.RequestSurvivalWorkerCount,
				)
			}
		}

		if !bgDataPlaneOnly {
			discoverySvc = discovery.NewService(dbConn.Pool(), 1*time.Hour)
			discoverySvc.SetKeyring(keyring)
			discoverySvc.SetFernetKey(fernetKey)
			discoverySvc.Start(context.Background())
			slog.Info("model discovery service enabled")
			slog.Info("CHECKPOINT: discovery.Start() returned")
		} else {
			slog.Info("model discovery skipped (bg_mode=data-plane)")
		}
	}

	slog.Info("CHECKPOINT: after discovery section")

	// ── Admin API ───────────────────────────────────────────────────────
	// 2026-07-10 fix: 即使 dbConn=nil (DB 不可达) 也要注册 /api/auth/* 路由。
	// 否则 SPA 启动调 /api/auth/me 探测登录态时拿到 404（而非 401），
	// 永远认为未登录；username/password 登录 (/api/auth/token) 也无法用。
	// 修复：admin.NewHandler 在 db=nil 时仍能创建（handler 内部按需 db），
	// 保证 /api/auth/* 路由全部注册上，DB 相关 handler 在请求时再 503/500。
	var adminHandler *admin.Handler
	var promptInjectionHandler *admin.PromptInjectionHandler
	var outputComplianceHandler *admin.OutputComplianceHandler
	var scanScheduler *bg.ScanScheduler // R20 §二.6: FreeDiscovery periodic scan worker
	// ★ 2026-11-27 12h 审计轮（P1-F 合一收口）：authRegistry 声明提到本层，
	//   下方 9100 行的 pluginRegistry 复用同一实例（SwitchConfig 热切换贯穿
	//   登录面/PUT 面/审批面），不再各自为政造两个实例。
	var authRegistry *authplugin.Registry
	{
		var adminDB *pgxpool.Pool
		if dbConn != nil && dbConn.Enabled() {
			adminDB = dbConn.Pool()
		}

		// Phase 2: Initialize auth plugin registry
		// ★ 2026-11-27 L135 轮（断点③修复）：直接走统一装配点
		//   initializePluginRegistry（plugin_init.go）—— 与下方 plugin-config
		//   API（~9090 行）共用**同一个** registry 实例：四接口单点注册、
		//   配置源一致（env 覆盖 > plugin_config 表 > 默认）、plugin-config PUT
		//   经 SwitchConfig 热切换后登录面立即生效。旧 initAuthRegistry（只读
		//   env、三接口、无 ApprovalProvider）已薄壳化，不再是生产路径。
		if adminDB != nil {
			var err error
			// redisClientForCache 类型是 session.RedisClient 包装；装配点此处
			// 它已就位（1209 行赋值，早于本块），nil 时 approval store 缓存退化
			// 为直连 DB（domains/approval 各路径均有 cache==nil 分支，实测安全）。
			var approvalRedis *redis.Client
			if redisClientForCache != nil {
				approvalRedis = redisClientForCache.Client()
			}
			authRegistry, err = initializePluginRegistry(adminDB, approvalRedis, cfg.SecretKey)
			if err != nil {
				slog.Error("failed to initialize auth registry", "error", err)
				// Continue without registry for now (legacy mode)
			}
		}

		adminHandler = admin.NewHandler(adminDB, cfg.SecretKey, fernetKey, authRegistry)
		if mobileNodeService, mobileNodeErr := admin.NewMobileNodeDescriptorServiceFromEnv(); mobileNodeErr != nil {
			slog.Warn("mobile node QR provisioning disabled; check node descriptor and NetBird configuration")
		} else if mobileNodeService != nil && adminHandler != nil {
			adminHandler.SetMobileNodeDescriptorService(mobileNodeService)
			slog.Info("mobile node QR provisioning enabled")
		}
		if adminHandler != nil {
			adminHandler.StartProxyRuntime()
		}
		// 2026-11-29 billing 接线包第二批（handoff P0 任务 2/3）：全组件装配。
		// Redis 共享主实例（billing:/quota: 前缀键域隔离，不占新 DB number）；
		// Redis 未配置/不可达 ⇒ SetupStack 降级为仅 L1（Resilient 层自容错，
		// 不需要预 ping 成功——A-5 修订后的读降级/失效上报契约）。
		// 迁移 1008 已进部署通道（五点同步），表在库后管理面即可用。
		if adminHandler != nil && adminDB != nil {
			var billingRedisRaw *redis.Client
			if redisClientForCache != nil {
				billingRedisRaw = redisClientForCache.Client()
			}
			if billingStack, stackErr := billing.SetupStack(adminDB, billingRedisRaw, 10000); stackErr == nil {
				billingAPI := billing.NewAdminAPI(adminDB, billingStack.Loader, billingStack.Cache,
					billingStack.QuotaManager, billingStack.PackManager, billingStack.Factory)
				// 窗口配额读面（2026-12-03 套餐窗口轮）：管理面 quotas 端点的
				// ?window= 形态读数源；nil = 降级（读数 0、配置面照常透出）。
				if billingStack.Windows != nil {
					billingAPI.SetWindowQuotaManager(billingStack.Windows)
				}
				adminHandler.SetBillingAdmin(billingAPI)
				// 2026-11-29 P0 任务 3：数据面接线——分层计费栈进 chat/messages/
				// responses 三面（判定体 fail-open，billing_gate.go；settings
				// billing.data_plane_enabled 热更开关）。
				if chatHandler != nil {
					chatHandler.SetBillingEngineGate(&streaming.BillingStackGate{
						Loader:  billingStack.Loader,
						Factory: billingStack.Factory,
						Packs:   billingStack.PackManager,
						Quota:   billingStack.QuotaManager,
						// 窗口配额管理器（2026-12-03 套餐窗口轮）：与月配额同源
						//（Redis 在场 ⇒ Redis 窗口实现；缺席 ⇒ nil = 窗口判定
						// 降级恒不超 + 记账 no-op）。
						Windows: billingStack.Windows,
					})
					// ★ 2026-11-30 12h 审计轮 A-6/A-20：闸「是否在位」变成可观测
					//   事实。此前 SetupStack 失败 ⇒ 整个数据面闸**静默失活**
					//   （只有一行 Warn、无 metric、无告警）⇒ 运营无法知道
					//   「分层计费没在工作」。此处用 billing_gate_active 记在位状态。
					billing.SetBillingGateActive(true)
				}
				slog.Info("billing stack wired",
					"l2_redis", billingRedisRaw != nil,
					"quota", billingStack.QuotaManager != nil,
					"packs", "db-backed",
					"data_plane_gate", chatHandler != nil)

				// 2026-11-30 L176 合流：P1 Task 4 定时任务（配额重置/增值包
				// 过期/热配置预载/指标采集）。lister 与 preloader 都指向同一
				// Loader（实现了 TenantLister 接口）；全部组件为 nil 时返回
				// no-op 句柄。
				billingCronJobs = billing.SetupCronJobs(billingStack.Loader, billingStack.Loader,
					billingStack.QuotaManager, billingStack.PackManager)
			} else {
				// 兜底形态：db-only（管理面各端点按组件缺失各自 503）。
				slog.Warn("billing stack setup failed; falling back to db-only surface", "error", stackErr)
				adminHandler.SetBillingAdmin(billing.NewAdminAPI(adminDB, nil, nil, nil, nil, nil))
				// ★ 2026-11-30 12h 审计轮 A-20：SetupStack 失败 ⇒ 数据面闸
				//   **静默失活** ⇒ 显式把在位状态记 0（否则 gauge 永远停在
				//   默认 0/未定义，运营看不出「闸根本没装上」）。
				billing.SetBillingGateActive(false)
			}
		}
		// R28-P-1 (2026-09-30 round 29): data-plane egress routing —
		// providers marked egress_profile='proxy' leave through their
		// subscription node pool instead of the env single proxy / direct.
		// R28-P-3: providers marked 'direct' join the never-proxy list so
		// policy, not the hardcoded domestic table, decides who bypasses
		// the env proxy.
		if adminHandler != nil && liteSessionsReader != nil {
			adminHandler.SetLiteSessionsReader(liteSessionsReader)
		}
		if adminHandler != nil && adminDB != nil {
			if egressMgr := adminHandler.EgressProxyManager(); egressMgr != nil {
				upClient.SetEgressProvider(proxy.NewEgressProvider(egressMgr, adminDB, 0))
				if directHosts := loadDirectEgressHosts(context.Background(), adminDB); len(directHosts) > 0 {
					upClient.Proxy().AddDomesticHosts(directHosts...)
					slog.Info("egress: injected direct-profile provider hosts into never-proxy list", "hosts", len(directHosts))
				}
			}
		}
		// Wave 1 A1 (2026-09-22): /api/routing/resolve 的 plan_order 与真实
		// 选路同源——resolve 经同一 Router.PlanCandidatesPinned 产出运行时
		// 候选序。routingRouter 为 nil（provider 路由未启用）时不注入，
		// resolve 返回 plan_order_source=unavailable。
		if adminHandler != nil && routingRouter != nil {
			adminHandler.SetLiveRoutingSource(&admin.LiveRoutingSource{
				Router:   routingRouter,
				Resolver: providerClient,
			})
		}
		// reqprobe (2026-09-21): 管理页（/format-anomalies 请求错误 tab +
		// 导航徽标）直读同一协调器。reqProbeCoord 在 provider 路由未启用时
		// 为 nil，路由保留、请求时 503。
		if reqProbeCoord != nil {
			adminHandler.SetRequestAnomalyStore(reqProbeCoord)
		}
		// ── 免费资源自动发现 (2026-09-09, 084 迁移) ──
		// stdlib 桥接 + credential keyring 注入; no-DB 模式下 SetFreeDiscovery
		// 内部跳过, 路由在请求时返回 503.
		// R39 (2026-09-17): provider_templates 未 provisioned 的部署（共享库
		// traffic-only 角色、未跑 084 bootstrap）同样不接线 —— 否则路由 500
		// 携带裸 42P01、scan scheduler 每 sweep 必告警。信号来自启动 ensure
		// 链（db.ProviderTemplatesProvisioned）。
		if dbConn != nil && dbConn.Enabled() && db.ProviderTemplatesProvisioned() {
			adminHandler.SetFreeDiscovery(dbConn.Stdlib(), keyring)
			slog.Info("free-discovery admin routes wired", "keyring", keyring != nil)
		} else if dbConn != nil && dbConn.Enabled() {
			slog.Info("provider_templates not provisioned; free-discovery routes stay unwired (503 on request)")
		}
		// ── FreeDiscovery scheduled scan worker (2026-09-14, R20 §二.6) ──
		// Periodic sweep of all enabled provider templates → TriggerScheduled
		// runs. Shares the same DiscoveryEngine/TemplateManager the admin
		// handler uses. Disabled when free-discovery is not wired or
		// LLM_GATEWAY_FD_SCAN_SCHEDULER=off.
		if adminHandler.FreeDiscoveryEngine() != nil {
			scanScheduler = bg.NewScanScheduler(
				dbConn.Pool(),
				adminHandler.FreeDiscoveryEngine(),
				adminHandler.FreeDiscoveryTemplates(),
			)
			// 2026-11-09（运营审计轮项5）：扫描成功 ⇒ 自动导入 pending 结果
			// 到 free_resource_catalog（conflict_policy=skip）。此前 Import
			// 只有 admin 手动 POST ⇒ discovery_results 永久积压、目录空转
			// ——「无法引入免费模型」的第三段断链。
			if stdlibDB := dbConn.Stdlib(); stdlibDB != nil {
				importer := freediscovery.NewImportService(stdlibDB)
				scanScheduler.SetAutoImporter(func(taskID int64, tenantID, triggeredBy string) error {
					_, err := importer.Import(context.Background(), freediscovery.ImportRequest{
						TaskID:         taskID,
						TenantID:       tenantID,
						ImportedBy:     triggeredBy,
						ConflictPolicy: freediscovery.ConflictSkip,
					})
					if err == nil {
						slog.Info("scan_scheduler auto-import committed",
							"task_id", taskID, "tenant_id", tenantID)
					}
					return err
				})
				slog.Info("scan_scheduler auto-import wired (conflict_policy=skip)")
			}
			scanScheduler.Start(context.Background())
			adminHandler.SetScanSchedulerStatus(scanScheduler)
			// Start 内部按 disabled/未接线实际情况打点（"started" /
			// "disabled or not fully wired"），这里不再重复，避免 env=off
			// 时两条矛盾日志（2026-09-14 审计 D-P3-7）。
		}
		// 会话优化 v4 (T4/R1.6): 流式连接注册表 — request_id → 客户端写出
		// 流，供心跳/思考帧桥接回写与 /api/admin/connection-registry 只读
		// 投影；写 deadline 默认 30s（G7：慢/僵死客户端按断开处理）。
		// 流式 ingress 的 Register/Unregister 挂接见 streaming handler 装配。
		// 2026-08-27: share the connectionRegistry instance that stream
		// ingress writes to (see SetConnectionRegistry near chatHandler
		// construction). Previously this allocated a second registry, so
		// /api/admin/connection-registry always showed an empty list.
		admin.SetConnectionRegistry(connectionRegistry)
		// 注册 /api/admin/prompt-injection/* 路由(策略、规则、引擎、
		// Canary、严重度矩阵、检测日志、统计)。修复前端调用 404 的 bug。
		// 之前 handler 已实现但从未被 wire 到 main mux,导致 SPA 中所有
		// prompt-injection API 都返回 404 (page is empty)。
		promptInjectionHandler = admin.NewPromptInjectionHandler(adminDB, cfg.SecretKey)

		// 2026-10-03：output-compliance 与上面 prompt-injection 是同一种病 ——
		// handler 写好了、RegisterRoutes 也有，但从来没被 wire 到 main mux，
		// 于是 /admin/output-compliance 页面所有 API 全 404、页面永远空。
		// 它的单测能过是因为测试自己 new 了一个 handler 直接打，
		// 覆盖不到「路由到底注册没有」这一层。
		if adminDB != nil {
			outputComplianceHandler = admin.NewOutputComplianceHandler(adminDB, cfg.SecretKey)
		}

		slog.Info("admin handler created", "db_enabled", adminDB != nil)
	}

	// 2026-07-24: Wire URSM v2 Manager to admin handler so emergency repair
	// operations can also clear Redis state (cooling/fail counters).
	if ursmV2Mgr != nil {
		adminHandler.SetURSMv2(ursmV2Mgr)
		slog.Info("ursm.v2 manager wired to admin handler for emergency repair")
	}

	// 2026-08-15: emergency repair must also reset the IN-PROCESS state
	// layers (circuit breaker / credentialstate cache) so force_enable and
	// clear_circuit take effect on the next routing cycle instead of after
	// the in-memory cooling windows (docs/会话优化v3/29 §A1).
	adminHandler.SetCircuitResetter(cm)
	if stateManager != nil {
		adminHandler.SetCredStateRecoverer(stateManager)
	}

	// 2026-08-27: PATCH binding/credential admin handlers need to clear
	// stale sticky entries and refresh the in-process limiter capacity
	// after a credential/binding change. SetHotReloadDeps wires the same
	// stickyCache/lim instances the router uses, so the emergency clear
	// path is consistent across PATCH endpoints. d2cbaf88b dropped this
	// wiring — without it, sticky entries linger after a credential
	// swap and rate-limiter capacity stays at the boot-time value until
	// process restart. Nil-safe: nil stickyCache (provider disabled)
	// means PATCH endpoints will silently no-op the clear step, which
	// matches the no-sticky-router configuration.
	if stickyCache != nil {
		adminHandler.SetHotReloadDeps(stickyCache, lim)
		slog.Info("admin handler: hot-reload deps wired (sticky + limiter) for PATCH binding/credential")
	}

	var approvalMgr *sessionaudit.ApprovalManager // 2026-06-27: outer-scope so the timeout worker can read it
	if dbConn != nil && dbConn.Enabled() {
		slog.Info("CHECKPOINT: before admin.SetKeyring etc")
		// 2026-07-17: wire KeyVerifier so admin write endpoints
		// (updateKeyLimits/enable/disable/revoke/patchKey) invalidate the
		// cached KeyInfo and rate-limit changes apply immediately instead of
		// after the 60s TTL.
		if keyVerifier != nil && keyVerifier.Enabled() {
			adminHandler.SetKeyVerifier(keyVerifier)
		}
		if keyring != nil {
			adminHandler.SetKeyring(keyring)
		}
		if discoverySvc != nil {
			adminHandler.SetDiscoveryService(discoverySvc)
		}
		// 2026-07-01 (migration 325): 为 admin mux 注入附件下载/列表 handler，
		// 使 GET /api/attachments/{path...} 与 GET /api/logs/{id}/attachments 可用。
		// attachmentStorage 可能为 nil（启动时存储初始化失败），admin 端点对此 nil-safe。
		//
		// 2026-08-09: 支持 API Key 认证（Phase 2）。根据环境变量配置认证模式。
		if attachmentStorage != nil {
			adminHandler.SetAttachmentStorage(attachmentStorage)

			// 创建 attachment handler
			attachmentHandler := attachments.NewHandler(attachmentStorage, dbConn.Pool())

			// 加载认证配置
			attachmentCfg := attachments.LoadConfigFromEnv()
			slog.Info("attachment access config loaded",
				"auth_mode", attachmentCfg.AuthMode,
				"public_url", attachmentCfg.PublicURL)

			// 基础设置轮（2026-11-20）：附件公开 URL 前缀的启动期播种。
			// 优先级：settings_kv（DB 可改）> env > 默认 "/api/attachments"。
			// 此后 admin 改键经 applyRuntimeSetting 即时发布（热加载）。
			settings.SeedAttachmentPublicBaseURLFromRegistry()
			slog.Info("attachment public url base seeded from settings chain",
				"key", settings.AttachmentPublicBaseURLKey,
				"effective", settings.AttachmentPublicBaseURL())

			// 如果配置了 API Key 认证，注入 KeyVerifier
			if attachmentCfg.AuthMode == attachments.AuthModeAPIKey {
				if keyVerifier != nil && keyVerifier.Enabled() {
					keyVerifierAdapter := attachments.NewKeyVerifierAdapter(keyVerifier)
					authenticator := attachments.NewAuthenticator(attachmentCfg.AuthMode, keyVerifierAdapter)
					attachmentHandler.SetAuthenticator(authenticator)
					slog.Info("attachment API Key authentication enabled")
				} else {
					slog.Warn("attachment auth_mode=apikey but KeyVerifier not available, falling back to no auth")
				}
			}

			adminHandler.SetAttachmentHandler(attachmentHandler)
			slog.Info("attachment download/list handler wired",
				"dir", attachmentStorage.BaseDir())
		}

		// 2026-08-25: in-flight request detail content store (memory meta +
		// per-request_id local files). Cleared after telemetry DB persist
		// (see onEmitted/onPersisted wiring near live stream hub).
		//
		// 2026-08-29 (audit follow-up): the SetOnRequestLogEmitted callback
		// is registered earlier in this file (~line 2118), but the
		// callback dereferences requestdetail.globalFwd at CALL time (via
		// CaptureFromEntry → RLock + lookup), not at registration time.
		// This means the call site order is safe by construction: by the
		// time any telemetry event fires, this block has already wired
		// globalFwd and started the consumer goroutine. Do NOT swap the
		// block above (2602-2609) with the hook registration block without
		// also re-architecting the deferred-lookup in hooks.go.
		detailDir := strings.TrimSpace(os.Getenv("LLM_GATEWAY_REQUEST_DETAIL_DIR"))
		if detailDir == "" {
			detailDir = filepath.Join(os.TempDir(), "llmgw-request-detail")
		}
		detailTTL := 30 * time.Minute
		if rawTTL := strings.TrimSpace(os.Getenv("LLM_GATEWAY_REQUEST_DETAIL_TTL")); rawTTL != "" {
			if parsedTTL, parseErr := time.ParseDuration(rawTTL); parseErr == nil && parsedTTL > 0 {
				detailTTL = parsedTTL
			} else {
				slog.Warn("invalid request detail TTL; using default", "value", rawTTL, "default", detailTTL)
			}
		}
		detailMaxEntries := getEnvInt("LLM_GATEWAY_REQUEST_DETAIL_MAX_ENTRIES", 4096)
		if detailMaxEntries <= 0 {
			slog.Warn("invalid request detail maximum entries; using default", "value", detailMaxEntries, "default", 4096)
			detailMaxEntries = 4096
		}
		// 2026-08-29 (方案 D, 短期): read-your-writes retry on the L3 DB
		// fallback. Bounded by LLM_GATEWAY_REQUEST_DETAIL_DB_RETRY (default 1;
		// 0 disables) and LLM_GATEWAY_REQUEST_DETAIL_DB_RETRY_DELAY (default
		// 100ms). Keeps the in-flight vs persisted race window from
		// surfacing as 404 for admin reads that follow a write within the
		// same second. See
		// docs/implementation/request-detail-cross-replica-visibility-20260828.md
		// §3.
		detailDBRetryCount := getEnvInt("LLM_GATEWAY_REQUEST_DETAIL_DB_RETRY", 1)
		if detailDBRetryCount < 0 {
			slog.Warn("invalid request detail DB retry count; using default", "value", detailDBRetryCount, "default", 1)
			detailDBRetryCount = 1
		}
		detailDBRetryDelay := 100 * time.Millisecond
		if rawDelay := strings.TrimSpace(os.Getenv("LLM_GATEWAY_REQUEST_DETAIL_DB_RETRY_DELAY")); rawDelay != "" {
			if parsedDelay, parseErr := time.ParseDuration(rawDelay); parseErr == nil && parsedDelay >= 0 {
				detailDBRetryDelay = parsedDelay
			} else {
				slog.Warn("invalid request detail DB retry delay; using default", "value", rawDelay, "default", detailDBRetryDelay)
			}
		}
		if detailStore, err := requestdetail.NewStoreWithOptions(detailDir, requestdetail.StoreOptions{TTL: detailTTL, MaxEntries: detailMaxEntries}); err != nil {
			slog.Warn("request detail content store disabled", "dir", detailDir, "error", err)
		} else {
			requestdetail.SetGlobal(detailStore)
			requestdetail.StartGlobalCaptureForwarder()
			// 2026-08-30: wire the Redis-backed live-stream detail cache
			// into the admin handler before SetRequestDetailStore so the
			// unified detail locator can answer swim-lane clicks
			// immediately, before the eventual _request_logs write.
			if fpSlotRedis != nil {
				liveStreamStore := admin.NewLiveStreamRedisStore(fpSlotRedis)
				adminHandler.SetLiveStreamRedisStore(liveStreamStore)
			}
			adminHandler.SetRequestDetailStore(detailStore, admin.LocatorRetryConfig{
				Count: detailDBRetryCount,
				Delay: detailDBRetryDelay,
			})
			// 2026-11-02：统一详情的**兜底**正文源（本地热区请求侧镜像）。
			// PG 会话族正文受录制同意门控 ⇒ 同意关闭时 bodies 为空 ⇒
			// 前端「对话」页全空；镜像里同一批请求的正文仍在磁盘上 ⇒ 补位。
			// 未装配热区/镜像关闭时 requestsDir 为空 ⇒ 不回源（原行为不变）。
			if mirrorDir := storageRt.requestMirrorDir(); mirrorDir != "" {
				adminHandler.SetHotzoneBodySource(mirrorDir)
				slog.Info("request detail hotzone mirror fallback wired",
					"requests_dir", mirrorDir)
			}
			slog.Info("request detail content store wired", "dir", detailDir, "ttl", detailTTL, "max_entries", detailMaxEntries,
				"db_retry_count", detailDBRetryCount, "db_retry_delay", detailDBRetryDelay,
				"live_stream_reader", fpSlotRedis != nil)
		}

		formatAnomalyRecorder := streaming.NewFormatAnomalyRecorderFromPool(dbConn.Pool())
		chatHandler.SetFormatAnomalyRecorder(formatAnomalyRecorder)
		if requestLogger != nil {
			requestLogger.SetAnomalyRecorder(formatAnomalyRecorder)
		}
		slog.Info("response format anomaly recorder wired")

		// ── Format Detection & Auto-Fix System (2026-07-26) ──
		// Initialize intelligent format detection system for automatic client
		// format identification and common issue fixes (empty objects, wrong types).
		formatRegistry := streaming.NewFormatRegistry()
		formatDetector := streaming.NewFormatDetector(formatRegistry)
		formatFixer := streaming.NewFormatFixer()

		// Use Redis cache if available for session-level format caching
		var formatCache streaming.FormatCache
		if redisClientForCache != nil && redisClientForCache.Client() != nil {
			formatCache = streaming.NewRedisFormatCache(
				redisClientForCache.Client(),
				24*time.Hour, // TTL: 24 hours
			)
			slog.Info("format detection: Redis cache enabled")
		} else {
			formatCache = streaming.NewNullFormatCache()
			slog.Info("format detection: cache disabled (Redis not available)")
		}

		chatHandler.SetFormatDetection(formatDetector, formatFixer, formatCache)
		slog.Info("format detection system initialized",
			"patterns", len(formatRegistry.List()),
			"cache_enabled", formatCache != nil)

		// 2026-06-27 session-audit: wire the approval manager so
		// /api/admin/session-{audit,approvals}/* endpoints can serve
		// queries and approve/reject decisions through the audit hook
		// pipeline (ApprovalGateHook → approval_queue).
		approvalTimeout := sessionAuditApprovalTimeoutFromEnv()
		approvalMgr = sessionaudit.NewApprovalManager(dbConn.Pool(), approvalTimeout)
		// R49 接线 session_audit.timeout_action；R50 审计 P2 修订：装配期
		// 一次性读取违背 spec 的 HotReload:true 契约（UI 改 deny 收紧后
		// 清扫仍按旧值放行直至重启），动作解析已下沉到 ApprovalTimeoutWorker
		// 的每轮 sweep（resolveSessionAuditTimeoutAction，见下方 worker
		// 构造点）。这里保持 reject 默认即可。
		adminHandler.SetApprovalManager(approvalMgr)
		slog.Info("session audit approval manager wired",
			"timeout", approvalTimeout.String())

		// 2026-06-28: 在 v1 ChatHandler 集成 session-audit hook。
		// 之前 handoff 修复 G 只写到 cmd/gateway-v2/main.go（demo binary），
		// 184 生产跑的 v1 完全没有 chat-time hook — 补这个。
		// env LLM_GATEWAY_ENABLE_SESSION_AUDIT 控制是否启用 (默认 true)。
		enableSessionAudit := os.Getenv("LLM_GATEWAY_ENABLE_SESSION_AUDIT")
		if enableSessionAudit == "" {
			enableSessionAudit = "true" // 默认启用
		}
		if enableSessionAudit == "true" {
			auditDetector := sessionaudit.NewFastDetector(sessionaudit.DefaultDetectorConfig())
			auditBus := eventbus.NewMemoryBus(100)
			auditHook := sessionaudithook.NewSessionAuditHookV1(auditDetector, auditBus, approvalMgr)

			// 初始化审批通知器（从 DB 加载路由规则 + 创建 IM 渠道）
			// 2026-07-09: 多返回 larkCh 以便 feishubot 模块复用。
			if dbConn != nil && dbConn.Enabled() {
				notifier, lc, nerr := initApprovalNotifier(dbConn.Pool(), approvalMgr)
				if nerr != nil {
					slog.Error("init approval notifier failed", "error", nerr)
				} else if notifier != nil {
					auditHook.SetNotifier(notifier)
					slog.Info("approval notifier initialized and injected to audit hook")
					gLarkCh = lc
				}
			}
			gAuditBus = auditBus
			gApprovalMgr = approvalMgr

			chatHandler.SetSessionAuditHook(auditHook)
			slog.Info("session audit chat-time hook wired (v1)",
				"approval_timeout", approvalTimeout.String())
		} else {
			slog.Info("session audit chat-time hook disabled by env",
				"env_var", "LLM_GATEWAY_ENABLE_SESSION_AUDIT="+enableSessionAudit)
		}

		// 2026-07-03: approval resume handler wiring.
		//
		// 审批触发由现有 ApprovalGateHook (pipeline priority 105) 完成。
		// 此处只创建 ApprovalResumeHandler——管理员 approve 后，
		// POST /api/admin/approvals/:id/resume 从 DB record 中的 snapshot
		// 恢复 LLM 调用。
		if enableSessionAudit == "true" && scCache != nil && pendingStore != nil {
			resumeHandler, err := NewApprovalResumeHandler(
				scCache, approvalMgr, chatHandler, pendingStore, approvalTimeout)
			if err != nil {
				slog.Error("approval resume handler init failed", "error", err)
			} else {
				adminHandler.SetApprovalResumeHandler(resumeHandler)
				slog.Info("approval resume handler wired")
			}
		} else {
			slog.Info("approval resume handler skipped: missing dependencies",
				"session_audit_enabled", enableSessionAudit == "true",
				"scCache", scCache != nil,
				"pendingStore", pendingStore != nil)
		}

		// 2026-07-03: Tool Execution Tracking (migration 134)
		// 记录工具调用的生命周期（start/success/error/timeout），统计 P50/P95/P99 延迟。
		// 依赖：migration 134 (tool_executions, tool_usage_stats 表)
		var toolExecTracking *ToolExecutionTrackingComponents
		if dbConn != nil && dbConn.Enabled() && dbConn.Stdlib() != nil {
			var err error
			toolExecTracking, err = InitializeToolExecutionTracking(dbConn.Stdlib(), nil)
			if err != nil {
				slog.Error("tool execution tracking init failed", "error", err)
			} else if err := ValidateToolExecutionTracking(toolExecTracking); err != nil {
				slog.Error("tool execution tracking validation failed", "error", err)
			} else {
				slog.Info("tool execution tracking initialized successfully",
					"store", "postgres",
					"hook", toolExecTracking.Hook.Name(),
					"priority", toolExecTracking.Hook.Priority())
			}
		} else {
			slog.Info("tool execution tracking skipped: database disabled or Stdlib unavailable")
		}

		// settings-management: inject the DB-backed settings store so the
		// /api/admin/settings/* endpoints can read/write settings_kv.
		adminHandler.SetSettingsStore(settings.NewStoreDB(dbConn.Pool()))

		// 2026-07-03: wire the live request stream SSE hub into the
		// admin mux. The hub is created earlier in this file (so the
		// telemetry client can publish into it before adminHandler is
		// fully configured); this just registers the route.
		if liveStreamHub != nil {
			adminHandler.SetLiveStreamSSE(liveStreamHub)
		}

		// SystemMonitor SSE uses the same Redis client as the live request
		// stream. Mount it independently of the worker feature flag so legacy
		// probe workers can still feed the dashboard lane through telemetry.
		var systemMonitorSSE *admin.SystemMonitorSSEHub
		if fpSlotRedis != nil {
			systemMonitorSSE = admin.NewSystemMonitorSSEHub(fpSlotRedis)
			adminHandler.SetSystemMonitorSSE(systemMonitorSSE)
			if telemetryClient != nil {
				telemetryClient.AddOnRequestLogPersisted(func(entry *telemetry.RequestLogEntry) {
					// Only legacy probe rows belong in the system-monitor lane;
					// ordinary business requests stay in live-stream SSE.
					if entry == nil || entry.TaskType == nil || *entry.TaskType != "probe_triggered" {
						return
					}
					model := ""
					if entry.ClientModel != nil {
						model = *entry.ClientModel
					} else if entry.OutboundModel != nil {
						model = *entry.OutboundModel
					}
					status := ""
					if entry.RequestStatus != nil {
						status = *entry.RequestStatus
					}
					var credentialID, providerID int64
					if entry.CredentialID != nil {
						credentialID = int64(*entry.CredentialID)
					}
					if entry.ProviderID != nil {
						providerID = int64(*entry.ProviderID)
					}
					timestamp := time.Now().UTC()
					if entry.EventAt != nil {
						timestamp = entry.EventAt.UTC()
					}
					systemMonitorSSE.PublishTelemetry(admin.SystemMonitorTelemetry{
						RequestID: entry.RequestID, Model: model, Source: "legacy_worker",
						Status: status, CredentialID: credentialID, ProviderID: providerID,
						PromptTokens: valueOrZero(entry.PromptTokens), CompletionTokens: valueOrZero(entry.CompletionTokens),
						ErrorCode: valueOrEmpty(entry.ErrorKind), Timestamp: timestamp,
						IsInsert: entry.Op == telemetry.RequestLogInsert,
					})
				})
			}
		}

		// 2026-08-11: 自检队列 SSE 流（与 live-stream 物理隔离）。无论系统
		// 监测模块是否启用都挂载，让 node-probe / integrity-probe / selfcheck
		// 的生命周期事件实时反映到首页自检 tab。fpSlotRedis 为 nil 时 hub 走
		// 单实例内存模式（仅同实例 fan-out，无 Redis 持久化）。
		probeStreamHub = admin.NewProbeSSEHub(fpSlotRedis)
		adminHandler.SetProbeStreamSSE(probeStreamHub)

		// 2026-08-11: 免费资源池 SSE 流（与 probe / live-stream 物理隔离）。
		// 让凭据配额状态变化（rate_limited / quota_exhausted / recovered）实时
		// 推送到「免费资源」tab，管理员无需手动刷新。fpSlotRedis 为 nil 时走
		// 单实例内存模式（仅同实例 fan-out）。
		freePoolSSEHub = admin.NewFreePoolSSEHub(fpSlotRedis)
		adminHandler.SetFreePoolSSE(freePoolSSEHub)
		// Wire the SSE sink into the OmniFree QuotaTracker so credential quota
		// state changes are pushed to the 免费资源 tab in real time.
		if gOmniFreeTracker != nil {
			gOmniFreeTracker.SetQuotaSink(freePoolSSEHub)
		}

		// 2026-07-23: 系统监测模块 — 探测任务的唯一入口 (design docs/会话优化v2/32).
		// env LLM_GATEWAY_SYSTEM_MONITOR_ENABLED=true 才会启；Phase 1 默认关。
		// 旧 worker (NodeProbe / ActiveProbe / CredentialSelfcheck) 在启用
		// 后仍保留双写兼容；Phase 2 才切流。
		if os.Getenv("LLM_GATEWAY_SYSTEM_MONITOR_ENABLED") == "true" {
			smConcurrency := 5
			if v := os.Getenv("LLM_GATEWAY_SYSTEM_MONITOR_WORKERS_PER_NODE"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					smConcurrency = n
				}
			}
			// 2026-07-28 (audit follow-up #1,
			// docs/architecture/2026-07-28-routing-state-anomaly-audit.md §4.1):
			// on persistent Redis health failures, automatically close the
			// URSM v2 authoritative gate cluster-wide via the debounced
			// MarkClosedDebounced. Only wired when v2 mode is non-off
			// (otherwise the gate is never authoritative anyway, and
			// wiring it would just produce no-op logs).
			//
			// 2026-07-29 (audit follow-up #4): the gate is wrapped in a
			// v2RecoveryGateAdapter so the bg/systemmonitor package does
			// not need to import domains/ursm/v2/recovery — the adapter
			// does the typed field-by-field conversion at wire time.
			var recoveryGate systemmonitor.RecoveryGate
			if ursmV2Mgr != nil && ursmV2Mgr.Mode() != ursmv2api.ModeOff {
				adapter := newV2RecoveryGateAdapter(ursmV2Mgr)
				// 2026-09-04 availability: authoritative 模式下接入空命名空间
				// 自愈 —— Redis 丢数据重启后从 PostgreSQL 重建 v2 状态并重开
				// gate，而不是永久 503 直到进程重启。
				if ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative &&
					dbConn != nil && dbConn.Enabled() && redisClientForCache != nil {
					adapter.withRebuild(rebuildOptions{
						pool:        dbConn.Pool(),
						rdb:         ursmV2Redis,
						keyPrefix:   ursmV2Cfg.RedisKeyPrefix,
						coolSeconds: ursmV2Cfg.CoolSeconds,
						schemaMode:  ursmV2Cfg.KeySchemaMode,
					})
				}
				recoveryGate = adapter
			}
			sm, smErr := systemmonitor.NewSystemMonitor(systemmonitor.Config{
				DB:          dbConn.Pool(),
				Redis:       fpSlotRedis,
				Keyring:     keyring,
				EncKey:      fernetKey,
				ProxyFunc:   upClient.Proxy().ProxyFunc(),
				TimeoutMs:   30000,
				Concurrency: smConcurrency,
				WorkerCount: smConcurrency,
				// Auto-close URSM v2 gate on persistent Redis health
				// failures (audit follow-up #1). Threshold / TTL have
				// sensible defaults; env overrides live in
				// bg/systemmonitor.Config.
				RecoveryGate: recoveryGate,
				// Audit follow-up #2: durable backstop pool. When DB
				// is enabled, fallback-mode tasks are also INSERTed
				// into system_monitor_fallback_queue (PG) so they
				// survive a process restart during the fallback
				// window. nil when DB is disabled preserves legacy
				// in-memory-only behaviour.
				FallbackDB: dbConn.Pool(),
			})
			if smErr != nil {
				slog.Error("system_monitor: construct failed", "error", smErr)
			} else {
				sm.Start(context.Background())
				adminHandler.SetSystemMonitor(newSystemMonitorAdapter(sm))
				slog.Info("system_monitor: started",
					"worker_count", smConcurrency,
					"redis_enabled", fpSlotRedis != nil,
				)
				// SSE 流：仅在 Redis 可用时挂载
				if systemMonitorSSE != nil {
					slog.Info("system_monitor sse hub: started")
				}
				// 5min 自动跳过规则需要 _request_logs 行触发 RecentSuccessHook；
				// 挂到 telemetryClient.AddOnRequestLogPersisted。
				if telemetryClient != nil {
					hook := systemmonitor.NewRecentSuccessHook(sm.Dedup())
					telemetryClient.AddOnRequestLogPersisted(hook.Hook())
					slog.Info("system_monitor: recent_success hook wired to telemetry")
				}
			}
		}

		// ── 2026-07-17: 请求链路追踪查看 API ──────────────────────────────
		// 把 trace viewer 端点挂到 admin handler。复用现有 redis + db 连接。
		var traceRDB *redis.Client
		if redisClientForCache != nil {
			traceRDB = redisClientForCache.Client()
		}
		var traceDB *pgxpool.Pool
		if dbConn != nil && dbConn.Enabled() {
			traceDB = dbConn.Pool()
		}
		traceHandler := admin.NewRequestTraceHandler(traceRDB, traceDB)
		if traceHandler != nil {
			adminHandler.SetRequestTraceHandler(traceHandler)
			slog.Info("admin_handler: request_trace wired",
				"redis_connected", traceRDB != nil,
				"db_connected", traceDB != nil)
		}

		slog.Info("CHECKPOINT: before modelPolicy check")
		// model-policy: share the same Checker instance with the
		// relay ChatHandler so admin writes can invalidate the
		// per-tenant cache entry immediately (Round 48).
		if modelPolicy != nil {
			adminHandler.SetModelPolicy(modelPolicy)
		}

		// 2026-07-09: Wire Memora DLQ into admin handler
		// TODO: enable when memorySvc.DLQ() and adminHandler.SetDLQ are implemented
		slog.Debug("admin handler DLQ: skipped (not yet implemented)")

		slog.Info("CHECKPOINT: before EnsureUsersTable")
		// Ensure users table exists for multi-tenant admin auth
		migCtx, migCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := dbConn.EnsureUsersTable(migCtx); err != nil {
			slog.Error("failed to ensure users table", "error", err)
		}
		migCancel()

		slog.Info("CHECKPOINT: after EnsureUsersTable")
		// Seed initial admin user if table is empty
		admin.EnsureSeedAdmin(dbConn.Pool())

		slog.Info("CHECKPOINT: after EnsureSeedAdmin")

		// 2026-07-13: 启动 hot 表夜间自动迁移 cron。
		// 配置来源：环境变量 HOT_CRON_RUN_AT（"HH:MM"，默认 02:00），
		// HOT_CRON_DISABLED=1 可关掉；保留时长 HOT_CRON_RETENTION_HOURS（默认 8）。
		hotCronCfg := admin.HotCronConfigFromEnv()
		if hotCronCfg.Enabled {
			hotCron := admin.NewHotCronScheduler(adminHandler, hotCronCfg)
			// 用 shutdown root ctx（<-ctx.Done() 之后整个进程退出），所以这里
			// 直接用 adminHandler 生命周期内的 ctx 即可，shutdown 时显式 Stop。
			hotCron.Start(context.Background())
			adminHandler.SetHotCron(hotCron)
			defer hotCron.Stop()
			slog.Info("hot cron started via env config",
				"run_at", fmt.Sprintf("%02d:%02d", hotCronCfg.RunAtHour, hotCronCfg.RunAtMinute),
				"retention_hours", hotCronCfg.RetentionHours)
		} else {
			slog.Info("hot cron disabled via HOT_CRON_DISABLED env")
		}

		// Seed providers asynchronously to avoid blocking HTTP server startup (2026-06-22)
		go func() {
			seedCtx, seedCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer seedCancel()
			// 2026-10-26 多模态标准接口轮：播种的占位凭据必须走 admin 的
			// 加密链路（此前明文落库，refresh-models/健康检查解密即失败）。
			if created, err := admin.SeedProvidersFromCatalog(seedCtx, dbConn.Pool(), adminHandler.EncryptCredentialBytes); err != nil {
				slog.Warn("provider catalog seed failed", "error", err)
			} else if created > 0 {
				slog.Info("seeded providers from catalog", "created", created)
			}
		}()
	}

	slog.Info("CHECKPOINT: after admin handler init block")

	// Auto session title generator (2026-06-22).
	// Wire the admin handler's auto title generator into the chat handler
	// so it can trigger title generation after the first successful request.
	if adminHandler != nil {
		autoTitleGen := adminHandler.GetAutoTitleGenerator()
		if autoTitleGen != nil {
			chatHandler.SetAutoTitleGenerator(autoTitleGen)
			slog.Info("auto session title generator wired (async, fire-and-forget)")
		}
		// 2026-08-06: wire the auto summary generator — incremental rolling
		// map-reduce over the request path. Symmetric to the title wiring.
		autoSummaryGen := adminHandler.GetAutoSummaryGenerator()
		if autoSummaryGen != nil {
			chatHandler.SetAutoSummaryGenerator(autoSummaryGen)
			slog.Info("auto session summary generator wired (incremental, map-reduce)")
		}
	}

	// ── Route incident diagnosis (2026-07-13, Phase 1 read-only) ───────
	// Wires the route-incident store, observer, read-only API, and the
	// SSE `incident_update` envelope publication. The store requires
	// a database; the SSE hub is required for the live publish path.
	// Either being nil degrades gracefully (the diagnose entry is
	// hidden, the API returns 503, the observer drops its events).
	// The observer is wired to telemetry.AddOnRequestLogPersisted (NOT
	// the "Emitted" hook) so it only runs on rows that are already
	// durable in request_logs.
	if adminHandler != nil && dbConn != nil && dbConn.Enabled() {
		incidentStore := routeincident.NewStore(dbConn.Pool())
		incidentHandler := admin.NewRouteIncidentsHandler(incidentStore, dbConn.Pool())
		adminHandler.SetRouteIncidentsHandler(incidentHandler)

		if telemetryClient.Enabled() {
			publishFn := newIncidentPublishFn(liveStreamHub)
			incidentObserver := routeincident.NewObserver(incidentStore, routeincident.ObserverConfig{
				QueueSize:    1024,
				MaxRetries:   4,
				RetryBackoff: 200 * time.Millisecond,
				MaxBackoff:   5 * time.Second,
				Publish:      publishFn,
			})
			if incidentObserver != nil {
				incidentObserver.Start(context.Background())
				telemetryClient.AddOnRequestLogPersisted(incidentObserver.AsHook())
				slog.Info("route incident observer enabled (telemetry onPersisted → store → SSE incident_update)")
			}
		}
	}

	// ── Background Services ─────────────────────────────────────────────
	var credRecovery *bg.CredentialRecovery
	var probeRollback *bg.ProbeRollback // 2026-08-13: delayed-rollback for tentative probe restores
	var modelTier *bg.ModelTier         // 2026-08-13: 常用模型 tier cache
	var brokenProbeReviver *bg.BrokenProbeReviver
	var credCycler *bg.CredentialCycler
	var credProbeV2 *bg.CredentialProbeV2
	var periodicQuotaProbe *bg.PeriodicQuotaProbe
	var balanceQuotaProbe *bg.BalanceQuotaProbe
	var balanceFloorGuard *bg.BalanceFloorGuard
	var pendingSweeper *bg.PendingSweeper
	var candidateFailureMonitor *bg.CandidateFailureMonitor

	slog.Info("CHECKPOINT: before bg services init")
	var defaultProbePicker *bg.DefaultProbePicker
	// 2026-08-31 hzx-2 round-5: high-frequency scanner that fills
	// default_probe_model for credentials the operator never pinned and
	// the daily DefaultProbePicker hasn't reached yet. Independent of
	// discovery / admin refresh so a brand-new credential is reachable
	// within LLM_GATEWAY_DEFAULT_PROBE_SCAN_INTERVAL minutes rather than
	// up to 24h.
	var defaultProbeScanner *bg.DefaultProbeScanner

	// Health tracking workers (2026-06-22)
	var callHistoryAggregator *bg.CallHistoryAggregator
	var concurrencyAutoScaleUp *bg.ConcurrencyAutoScaleUp
	var healthAutoRecover *bg.HealthAutoRecover
	var autoRouteListener *bg.AutoRouteRealtimeListener
	// v7 (2026-06-28): UnifiedProbeScheduler 曾计划替换 modelProbe + suspiciousProbe，
	// cutover 未完成已于 2026-09-01 作为死代码移除（见 docs/audit/2026-09-01-deadcode-cleanup-round2.md）。
	// modelProbe 是当前唯一的 model_probe_state writer（另有 admin 手动探测端点与
	// credentialstate 提交回调消费），保留；suspiciousProbe 从未被构造（NewSuspiciousProbeRunner
	// 零调用方），已于 2026-09-04 随死代码清理第二批删除。
	var modelProbe *bg.ModelProbeRunner
	// Construct before starting any probe workers that receive this pointer.
	modelAvailabilityCache := bg.NewModelAvailabilityCache(fpSlotRedis, 4*time.Hour)
	var modelAvailabilityReader *bg.ModelAvailabilityReader
	var modelAvailabilityBackfill *bg.AvailabilityCacheBackfill
	var modelAvailabilityKeyCounter *bg.AvailabilityKeyCounter
	var passiveProbe *bg.PassiveProbeListener
	var activeProbe *bg.ActiveProbeWorker // 2026-07-13: 错误触发的主动探测
	var probeQueue *bg.ProbeQueue
	var probeQueueWorker *bg.ProbeQueueWorker
	var queueExecutor *bg.ActiveProbeExecutor // 2026-08-13: 统一自检队列执行器 (gateway 轮 + ProbeService)
	// New-mode workers are held at this scope so shutdown can stop them
	// before telemetry and the database pool are closed.
	var credentialSelfcheckWorker *bg.CredentialSelfcheckWorker
	var nodeProbeWorker *bg.NodeProbeWorker
	var dailyProbeAudit *bg.DailyProbeAudit
	var todaySuccessProbe *bg.TodaySuccessProbe
	// 2026-07-14: 30s system-health monitor (GDRT H badge).
	var systemHealthWorker *bg.SystemHealthWorker
	// R48 §五-1（§9.264 接线落地）：v1 写入腿存活信号 worker，
	// 见 v1_write_liveness_worker.go。
	var v1WriteLivenessWorker *V1WriteLivenessWorker
	// 2026-08-31: Materialized view refresher for routing analytics performance
	var materializedViewRefresher *bg.MaterializedViewRefresher

	// newProbeEmitter (2026-08-11) builds an ActiveProbeEmitter and wires the
	// self-check SSE sink so every node-probe / integrity-probe completion is
	// mirrored to the 自检 tab. probeStreamHub may be nil (single-instance
	// dev without Redis) — SetProbeSink is then a no-op.
	newProbeEmitter := func() *bg.ActiveProbeEmitter {
		em := bg.NewActiveProbeEmitter(telemetryClient)
		if em != nil && probeStreamHub != nil {
			em.SetProbeSink(probeStreamHub)
		}
		return em
	}
	var modelQualityWorker *bg.ModelQualityWorker
	var modelCredibilityWorker *bg.ModelCredibilityWorker
	var modelIQCleaner *bg.ModelIQCleaner
	var stickyCleaner *bg.StickyCleaner
	var envelopeCleaner *bg.EnvelopeCleaner
	var settingsAuditCleaner *bg.SettingsAuditCleaner
	var taxonomySync *bg.TaxonomySync
	var partitionManager *bg.PartitionManager
	var selfCheckWorker *bg.SelfCheckWorker
	// Provider Profile System (Phase 1, 2026-07-26)
	var profileWorkers *ProviderProfileWorkers
	// peakCollector / weeklyPeakRollup / slotSuggester are declared
	// at the top of main() so the executor can reference them.

	// Phase 3.7 (A3-1): apihub.Service is used both inside the
	// dbConn-enabled init block (for the AssetWatcher) and outside
	// (for the Agent Registry API routes registered in the router
	// section below). Declaring it at the outer scope avoids the
	// "undefined: apihubSvc" scoping bug at line ~1346.
	var apihubSvc *apihub.Service

	// 2026-09-01: materialized view refresher for routing analytics
	// (migration 632). Deliberately OUTSIDE the !IsTrafficOnly() bg block:
	// blue-green units pin every candidate to traffic-only, and this
	// cluster runs no full-role instance — yet the analytics endpoints it
	// feeds are served by exactly those traffic-only instances. Without a
	// refresher the views go stale inside the 15-minute freshness budget
	// and every request falls back to the timing-out base query. Safe to
	// run on all instances: REFRESH ... CONCURRENTLY never blocks readers
	// and a pg advisory lock dedupes concurrent instances.
	if dbConn != nil && dbConn.Enabled() {
		// 2026-09-01: single shared instance — assigned to the outer-scope
		// materializedViewRefresher variable (declared above at the top of
		// this bg-services section) so the later !IsTrafficOnly() block does
		// NOT construct a second one. Two independent refreshers previously
		// existed here (one unconditional, one gLarkCh-alerting inside the
		// full-role block); on a full-role instance both ran their own
		// refreshLoop against the same views, doubling REFRESH churn and
		// splitting the distlock/alert wiring across two objects whose
		// Stop() calls didn't agree. Merged into one.
		materializedViewRefresher = bg.NewMaterializedViewRefresher(dbConn.Pool())
		// Prefer Redis-based leader election (token bucket) over the
		// Postgres advisory lock for cross-instance refresh dedup — see
		// bg/materialized_view_refresher.go doc comment. Reuses the same
		// fpSlotRedis connection as session/pending-response caching; when
		// Redis is not configured (fpSlotRedis == nil) distlock.NewRedisManager
		// still returns a manager, but Enabled() reports false and the
		// refresher transparently falls back to its Postgres advisory lock.
		materializedViewRefresher.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
		// P1-B: alert via Lark on 2+ consecutive refresh failures. gLarkCh
		// is assigned earlier during plugin init (~line 2761); nil on
		// deployments without Lark configured, in which case SetAlertCallback
		// is simply not called and refresh failures are still logged.
		if gLarkCh != nil {
			materializedViewRefresher.SetAlertCallback(func(viewName string, consecutiveFailures int, err error) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				msg := &notification.Message{
					ID:    fmt.Sprintf("mv-refresh-failure-%s-%d", viewName, time.Now().Unix()),
					Title: "⚠️ 物化视图刷新告警",
					Content: fmt.Sprintf("视图: %s\n连续失败次数: %d\n错误: %v\n时间: %s",
						viewName, consecutiveFailures, err, time.Now().Format(time.RFC3339)),
					Recipients: []string{os.Getenv("LARK_ALERT_RECIPIENT")},
				}
				if sendErr := gLarkCh.Send(ctx, msg); sendErr != nil {
					slog.Error("failed to send MV refresh alert", "error", sendErr)
				} else {
					slog.Info("sent MV refresh alert", "view", viewName, "failures", consecutiveFailures)
				}
			})
			// P2-D (2026-09-01): drift alert — reuses the same Lark
			// channel as refresh failures, so ops see both signals in one
			// IM thread. The callback is gated inside checkConsistency
			// (>= 3 breaches AND abs >= 1000) and has a 30-minute cooldown,
			// so a steady drift pattern produces one IM every ~30 min
			// instead of one per refresh cycle. Prometheus metrics always
			// carry the live value.
			materializedViewRefresher.SetDriftAlertCallback(func(viewName string, breaches int, maxPct float64, maxAbs int64, summary string) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				msg := &notification.Message{
					ID:    fmt.Sprintf("mv-drift-%s-%d", viewName, time.Now().Unix()),
					Title: "⚠️ 物化视图数据一致性告警 (P2-D)",
					Content: fmt.Sprintf("%s\n时间: %s\n建议: 检查刷新日志；如失败可手动触发 TriggerRefresh",
						summary, time.Now().Format(time.RFC3339)),
					Recipients: []string{os.Getenv("LARK_ALERT_RECIPIENT")},
				}
				if sendErr := gLarkCh.Send(ctx, msg); sendErr != nil {
					slog.Error("failed to send MV drift alert", "error", sendErr)
				} else {
					slog.Info("sent MV drift alert",
						"view", viewName, "breaches", breaches, "max_pct", maxPct, "max_abs", maxAbs)
				}
			})
		}
		materializedViewRefresher.Start()
	}

	// The shared projection serializes backfill across gateway instances.
	var requestMetricsDB *sql.DB
	if dbConn != nil && dbConn.Enabled() {
		requestMetricsDB = dbConn.Stdlib()
		// ★ 2026-11-28 L142 轮接线：投影器换用 repair-state 机制（projection.go 的
		//   ProjectionProcessor）。旧 Processor 的 (occurred_at, request_id) 复合游标
		//   扫描在 211 自 2026-11-25 22:40 起冻结（游标停走、readiness 恒 503）⇒
		//   部署水印门（DD_REQUIRE_REQUEST_METRICS=1）全部超时回退。新机制自带
		//   repair 回填（repair_state 从 (0,-inf) 重扫 usage_facts）＋双队列消费
		//   （pending ∪ refresh_pending）＋INTEGER 钳制，983j 已播种 repair_state。
		//   ★ 接线前 NewProjectionProcessor 零调用点（写了判定体没有调用点的
		//   team_budget_gate 同型）⇒ readiness 永远 false、部署永远失败。
		metricsProcessor := metricsstore.NewProjectionProcessor(requestMetricsDB)
		metricsCtx, cancelMetrics := context.WithCancel(context.Background())
		defer cancelMetrics()
		metricsConfig := metricsstore.ConfigFromEnv(metricsstore.DefaultConfig())
		go metricsProcessor.Run(metricsCtx, metricsConfig)

		slog.Info("CHECKPOINT: request_metrics processor started",
			"gateway_node", os.Getenv("GATEWAY_NODE_ID"),
			"interval", metricsConfig.Interval.String(),
			"batch_size", metricsConfig.BatchSize,
			"max_rounds_per_tick", metricsConfig.MaxRoundsPerTick)
	}
	// 2026-09-09 P0 fix: credential_recovery MUST run on traffic-only
	// instances as well, not just on the active-role primary.
	//
	// Root cause (245/154 prod, 2026-09-09): the primary llm-gateway-go.service
	// on 154 was inactive (canary had replaced it via the blue-green swap).
	// Every canary unit pins RUNTIME_ROLE=traffic-only (deploy/llm-gateway-go-
	// canary@.service:27), and `!cfg.IsTrafficOnly()` therefore prevented
	// credRecovery.Start on every running instance. As a result the
	// `quota_periodic_recover` / `availability_recover` / `expired-binding`
	// ticks never fired; credentials in periodic_exhausted / suspended with
	// quota_recover_at <= now() stayed stuck for hours, blocking routing
	// even after upstream balance had been restored (see hzx cred 41 stuck on
	// `availability_state=suspended / quota_state=permanently_exhausted`
	// for ~9h after `unavailable_recover_at` elapsed).
	//
	// Rationale for running the loop on traffic-only nodes:
	//   - The probe queue uses ON CONFLICT DO NOTHING on dedup_key, so two
	//     instances queuing the same (cred, model) pair collapse into one
	//     entry — duplicate ticks are safe.
	//   - The recovery UPDATE statements only flip rows currently in a
	//     failure state with a past recover_at; idempotent re-runs converge.
	//   - The 30s tick is cheap relative to the active chat workload.
	//   - The same precedent already exists for materializedViewRefresher
	//     above (line 3465), explicitly "OUTSIDE the !IsTrafficOnly() block"
	//     because the analytics endpoints it feeds are served by canaries.
	//
	// Operators retain full control via two opt-out levers:
	//   1. Set LLM_GATEWAY_CRED_RECOVERY_DISABLED=true to skip the loop.
	//   2. Set LLM_GATEWAY_CRED_RECOVERY_INTERVAL_SECONDS=0 to keep the
	//      worker alive (Start() runs) but make the ticker idle.
	//
	// 2026-09-10 audit note: this gate swap intentionally unlocks the WHOLE
	// bg-services block below (not just credRecovery) on traffic-only nodes,
	// restoring the pre-2026-08-31 always-on behaviour on clusters where the
	// canaries are the only instances. The quota-probe family nested inside
	// has its own gate + opt-out further down (LLM_GATEWAY_QUOTA_PROBE_DISABLED);
	// see docs/audit/2026-09-10-selfcheck-recovery-gate-audit.md for the full
	// R48 §五-1 / R48-A5（§9.264）接线落地：v1 写入腿存活信号——
	// 分类器从「全仓零调用点」（R48-A5 的原始发现）接成常驻 worker +
	// admin 拉取面（GET /internal/v1-write-liveness，dead→503）。
	// 刻意独立成块（只看 dbConn）：不挂 cred-recovery / probe-worker /
	// data-plane 任何一个配置门——§9.238 的失效形态（5 天中断零信号）
	// 恰恰发生在「没人主动去看」的组合态。日志信号策略见
	// v1_write_liveness_worker.go 文件头（dead 每 tick 一条 ERROR）。
	// 只读、每 5m 一次计数查询，不加 kill switch。
	if dbConn != nil && dbConn.Enabled() {
		v1WriteLivenessWorker = NewV1WriteLivenessWorker(dbConn.Pool(),
			v1WriteLivenessDefaultWindow, v1WriteLivenessDefaultInterval)
		v1WriteLivenessWorker.Start(context.Background())
	}

	// worker/gate matrix and residual-risk notes.
	if dbConn != nil && dbConn.Enabled() && !config.IsCredRecoveryDisabled() {
		slog.Info("CHECKPOINT: inside bg services enabled block",
			"runtime_role", cfg.RuntimeRole,
			"cred_recovery_disabled", config.IsCredRecoveryDisabled())
		credRecovery = bg.NewCredentialRecovery(dbConn.Pool())
		// 会话优化 v4 (T5/R4.4): 36h 成功回看扫描 — 探测结果以 Recover(30)
		// 优先级回写 URSM；扫描间隔/回看窗口走 settings_kv 热配置。
		if ursmV2Mgr != nil {
			credRecovery.SetURSMRecoverSink(func(ctx context.Context, tenantID string, credID int, model string, success bool, latencyMs int) error {
				return ursmV2Mgr.ApplyProbeForTenantWithSource(ctx, tenantID, ursmv2api.ProbeOutcome{
					CredentialID: credID, RawModel: model, Success: success, LatencyMs: latencyMs,
				}, ursmv2api.SourcePriorityRecover)
			})
		}
		if executorHotConfig != nil {
			credRecovery.SetLookbackHotConfig(executorHotConfig)
		}
		// 2026-08-17 P0 fix: allow ops to override the recovery tick interval
		// via env without recompiling. Default stays at 30s (set inside
		// bg/credential_recovery.go). Set to 0 to disable the loop entirely
		// (useful during maintenance windows).
		if intervalSec := strings.TrimSpace(os.Getenv("LLM_GATEWAY_CRED_RECOVERY_INTERVAL_SECONDS")); intervalSec != "" {
			if v, err := strconv.Atoi(intervalSec); err == nil && v >= 0 {
				credRecovery.SetTickInterval(time.Duration(v) * time.Second)
				slog.Info("credRecovery: tick interval overridden by env",
					"seconds", v, "disabled", v == 0)
			} else {
				slog.Warn("credRecovery: invalid LLM_GATEWAY_CRED_RECOVERY_INTERVAL_SECONDS, using default",
					"value", intervalSec)
			}
		}
		credRecovery.Start(context.Background())
		slog.Info("CHECKPOINT: credRecovery started")
		// 2026-08-13 (需求 6 bullet 3): delayed-rollback for tentative probe restores.
		probeRollback = bg.NewProbeRollback(dbConn.Pool(), bg.ProbeRollbackConfig{Interval: 10 * time.Second})
		probeRollback.Start(context.Background())
		slog.Info("CHECKPOINT: probeRollback started")
		// 2026-08-13 (常用模型分级自检): process-wide 常用模型 tier cache
		// (routing_policy.featured_models ∪ _request_logs_hot 用量 Top-N), 供
		// model_probe featured cycle / node_probe priority / probe_service backoff
		// 分级使用。
		modelTier = bg.NewModelTier(dbConn.Pool(), bg.ModelTierConfig{RefreshInterval: 10 * time.Minute})
		modelTier.Start(context.Background())
		bg.SetGlobalModelTier(modelTier)
		// R37 对账：BrokenProbeReviver 的新模式 no-op 门控在 worker 内部
		// （bg/broken_probe_reviver.go newProbeModeEnabled，R36 补位轮实现），
		// main 侧不再二次门控。
		brokenProbeReviver = bg.NewBrokenProbeReviver(dbConn.Pool(), 0, 0)
		brokenProbeReviver.Start(context.Background())
		slog.Info("CHECKPOINT: brokenProbeReviver started")

		// Routing health checker — runs diagnostic checks every 15 min,
		// persists findings to routing_health_checks for admin review.
		routingHealthChecker := bg.NewRoutingHealthChecker(dbConn.Pool())
		routingHealthChecker.Start(context.Background())
		slog.Info("CHECKPOINT: routingHealthChecker started")

		// Provider Profile System (Phase 1, 2026-07-26)
		// Monitors provider quality across 7 dimensions with automated collection,
		// aggregation, and scoring. Feature-flagged via provider_profile.enabled.
		profileWorkers = initProviderProfile(dbConn.Pool(), fernetKey, keyring)
		if profileWorkers != nil {
			slog.Info("CHECKPOINT: provider profile system started")
		}

		// 2026-10-13：供应商成本对账**从 provider profile 解耦**。
		//
		// 原来这段挂在 profile 总开关内：`initProviderProfile` 在
		// `LLM_GATEWAY_PROVIDER_PROFILE_ENABLED` 未开时整个返回 nil，
		// 于是对帐端点永远不注册，移动端「费用对账」那一页必然 404，
		// 且 404 与「端点不存在」同形 ⇒ 没有一层会说真话。
		//
		// 不用总开关去解它，是因为 profile 的 AlertWorker 有权**自动停用凭据**；
		// 为一个只读对帐页开那个开关，代价与收益不成比例。
		// 现在对帐只受自己的子开关控制，且必须在 RegisterRoutes（main.go:6817）
		// **之前**装配 —— 晚于它设置 handler 也不会补注册路由。
		if dbConn != nil && dbConn.Enabled() && adminHandler != nil {
			if cr := initCostReconciliation(dbConn.Pool()); cr != nil {
				adminHandler.SetProviderCostReconciliationHandler(admin.NewProviderCostReconciliationHandler(cr))
			}
		}

		// Self-check worker — runs periodic ping + tool-call smoke tests
		// against key models to verify gateway availability (2026-07-12).
		slog.Info("CHECKPOINT: before self-check worker init")

		// P0-1 startup self-heal (probe-cost-optimization §5): legacy
		// self-check system keys sit in the 'default' tier (12 RPM) and
		// self-throttle the probes into a zero-signal storm. Promote them to
		// 'system' (300 RPM); idempotent, no-op on fresh installs. Migration
		// 748 is the installer-channel twin of this UPDATE.
		if healed, err := bg.HealSelfCheckSystemKeyTier(context.Background(), dbConn.Pool()); err != nil {
			slog.Warn("self-check system key tier heal failed (non-fatal)", "error", err)
		} else {
			slog.Info("CHECKPOINT: self-check system key tier heal ran", "updated_keys", healed)
		}

		// Try env var first, then generate system key
		selfCheckAPIKey := os.Getenv("LLM_GATEWAY_SELF_CHECK_API_KEY")
		if selfCheckAPIKey == "" {
			var err error
			selfCheckAPIKey, err = bg.EnsureSystemAPIKey(context.Background(), dbConn.Pool(), fernetKey, keyring, cfg.SecretKey)
			if err != nil {
				slog.Warn("self-check worker disabled: cannot get system API key", "error", err)
				selfCheckAPIKey = ""
			}
		}

		if selfCheckAPIKey != "" {
			// 2026-07-18: add explicit gate for legacy featured-model self-check.
			// The legacy worker (1-min tick, 3-model pool) is now DOUBLE-GATED:
			// 1. LLM_GATEWAY_USE_NEW_PROBE_MODE must be false (rollback mode)
			// 2. LLM_GATEWAY_ENABLE_LEGACY_SELFCHECK must be explicitly "true"
			// This prevents accidental re-activation when rolling back the probe mode.
			// The new bg/credential_selfcheck.go handles per-credential daily checks.
			if useNewProbeMode() {
				slog.Info("selfCheckWorker (legacy featured) skipped: LLM_GATEWAY_USE_NEW_PROBE_MODE=true")
			} else if strings.ToLower(strings.TrimSpace(os.Getenv("LLM_GATEWAY_ENABLE_LEGACY_SELFCHECK"))) != "true" {
				slog.Info("selfCheckWorker (legacy featured) skipped: LLM_GATEWAY_ENABLE_LEGACY_SELFCHECK != true (explicit opt-in required)")
			} else {
				// Use empty baseURL to trigger env var / default detection in NewSelfCheckWorker
				selfCheckWorker = bg.NewSelfCheckWorker(dbConn.Pool(), selfCheckAPIKey, "", keyring)
				selfCheckWorker.Start(context.Background())
				slog.Info("CHECKPOINT: selfCheckWorker started (LEGACY MODE - explicit opt-in)", "api_key_source", func() string {
					if os.Getenv("LLM_GATEWAY_SELF_CHECK_API_KEY") != "" {
						return "env_var"
					}
					return "generated"
				}())
			}
		}

		// Track C C6 (2026-06-18): pending entry sweeper. Marks
		// abandoned in_progress entries (e.g. a crashed async
		// goroutine, a client that never polls) as failed so
		// the GET endpoint can return a terminal response.
		// Default 10m stale / 60s interval; override via env.
		slog.Info("CHECKPOINT: before pendingStore check", "pendingStore", pendingStore != nil)
		if pendingStore != nil {
			slog.Info("CHECKPOINT: inside pendingStore block")
			pendingStaleTimeout := 10 * time.Minute
			pendingSweepInterval := 60 * time.Second
			if v := os.Getenv("LLM_GATEWAY_PENDING_STALE_TIMEOUT"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					pendingStaleTimeout = time.Duration(n) * time.Second
				}
			}
			if v := os.Getenv("LLM_GATEWAY_PENDING_SWEEP_INTERVAL"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					pendingSweepInterval = time.Duration(n) * time.Second
				}
			}
			// Second-round audit (2026-08-07): under default config
			// pendingStaleTimeout (10m) > cfg.PendingTTLSeconds (5m), so Redis
			// evicts a stuck in_progress row via TTL before the sweeper's
			// staleness window ever considers it — the entry just vanishes
			// instead of being marked failed, and a client poll gets 404
			// instead of a terminal status. Clamp staleTimeout below the
			// pending TTL so the sweeper always gets a chance to run first.
			if pendingTTL := time.Duration(cfg.PendingTTLSeconds) * time.Second; pendingTTL > 0 && pendingStaleTimeout >= pendingTTL {
				clamped := pendingTTL - pendingSweepInterval
				if clamped <= 0 {
					clamped = pendingTTL / 2
				}
				slog.Warn("pending_sweeper: staleTimeout >= pendingTTL, clamping to avoid entries expiring before sweep",
					"stale_timeout", pendingStaleTimeout,
					"pending_ttl", pendingTTL,
					"clamped_stale_timeout", clamped,
				)
				pendingStaleTimeout = clamped
			}
			slog.Info("CHECKPOINT: before NewPendingSweeper")
			pendingSweeper = bg.NewPendingSweeper(pendingStore, pendingStaleTimeout, pendingSweepInterval)
			slog.Info("CHECKPOINT: before pendingSweeper.Start")
			pendingSweeper.Start(context.Background())
			slog.Info("CHECKPOINT: after pendingSweeper.Start")
		}
		slog.Info("CHECKPOINT: after pendingStore block")
		slog.Info("CHECKPOINT: before credCycler check", "bgDataPlaneOnly", bgDataPlaneOnly, "fernetKey", fernetKey != nil)
		if !bgDataPlaneOnly && fernetKey != nil {
			slog.Info("CHECKPOINT: before NewCredentialCycler")
			credCycler = bg.NewCredentialCycler(dbConn.Pool(), fernetKey)
			if keyring != nil {
				credCycler.SetKeyring(keyring)
			}
			slog.Info("CHECKPOINT: before credCycler.Start")
			credCycler.Start(context.Background())
			slog.Info("CHECKPOINT: after credCycler.Start")
		} else if bgDataPlaneOnly {
			slog.Info("credential cycler skipped (bg_mode=data-plane)")
		}

		slog.Info("CHECKPOINT: after credCycler block")

		// 900-series: v2 mini-chat probe (spec §5) — independent of v1 cycler
		slog.Info("CHECKPOINT: before credProbeV2 block", "bgDataPlaneOnly", bgDataPlaneOnly)
		// 2026-09-10 P0 audit fix: on clusters whose only instances are
		// traffic-only / data-plane canaries (154/245 since the 2026-08-31
		// blue-green pinning), this block is the ONLY home of the
		// quota-recovery probe family — credProbeV2 (the ProbeNow executor),
		// PeriodicQuotaProbe and BalanceQuotaProbe. credential_recovery's SQL
		// deliberately refuses to auto-flip hard-quota credentials
		// (quota_state='permanently_exhausted' / 'balance_exhausted') and
		// defers them to BalanceQuotaProbe → writeHealth, so the bare
		// `!bgDataPlaneOnly` gate left recharged credentials such as MiniMax
		// cred 41 (hzx) with zero automatic recovery path even after the
		// 2026-09-09 credential_recovery fix. Run the family by default on
		// every node; operators with a genuine split topology can restore the
		// strict behaviour via LLM_GATEWAY_QUOTA_PROBE_DISABLED=true
		// (config.IsQuotaProbeDisabled).
		if !bgDataPlaneOnly || !config.IsQuotaProbeDisabled() {
			slog.Info("CHECKPOINT: before NewCredentialProbeV2")
			credProbeV2 = bg.NewCredentialProbeV2(dbConn.Pool(), fernetKey)
			if keyring != nil {
				credProbeV2.SetKeyring(keyring)
			}
			credProbeV2.SetAvailabilityCache(modelAvailabilityCache)
			// F04 (V3 持久化协议能力, 2026-09-30): wire the fpslot node-state
			// manager so the probe can persist durable protocol-capability
			// verdicts (e.g. "this credential+model does not support the
			// Responses API"). Without this the verdict is rediscovered on
			// every single request. nil-safe: the setter tolerates a disabled
			// manager, in which case the capability write is a no-op and the
			// request path keeps live detection.
			if fpSlots != nil {
				credProbeV2.SetFpSlots(fpSlots)
			}
			// 2026-06-30: wire state manager so probe results update
			// the real-time state cache immediately.
			if stateManager != nil {
				credProbeV2.SetStateManager(stateManager)
			}
			// 2026-08-26 quota-recovery-notify fix: dispatch the
			// post-probe-success notification fired from cycleAll's
			// healthy-ready success branch. Source label "cycle_all"
			// matches credential_probe_v2.go's invocation.
			credProbeV2.SetOnQuotaRecovered(func(credID int, source string) {
				provider.InvalidateCandidateCacheForCredential(credID)
				// 2026-11-07: quota recovered ⇒ wake this credential's failed
				// probe rows (incl. the quota-recover_at pins) so the pump
				// re-verifies the pairs within one tick instead of waiting out
				// the parked horizon. Nil guard: this closure is built before
				// the node probe worker is constructed and only fires at
				// runtime.
				if nodeProbeWorker != nil {
					nodeProbeWorker.RearmCredentialFailures(credID)
				}
				metrics.RoutingCredentialQuotaRecoveredNotifyTotal.WithLabelValues(source).Inc()
			})
			slog.Info("CHECKPOINT: before credProbeV2.Start")
			if useNewProbeMode() {
				slog.Info("credProbeV2 (legacy 1h) skipped: LLM_GATEWAY_USE_NEW_PROBE_MODE=true")
				// 2026-08-18 fix: periodicQuotaProbe/balanceQuotaProbe below
				// still submit into credProbeV2.fastReprobeQueue. Skipping
				// Start() entirely left that queue without a consumer, so it
				// filled up (64 slots) and every quota-recovery probe was
				// dropped ("fast probe queue full"). Keep the queue drain
				// alive without the legacy hourly cycleAll.
				credProbeV2.StartFastProbeConsumer(context.Background())
			} else {
				credProbeV2.Start(context.Background())
			}
			slog.Info("CHECKPOINT: after credProbeV2.Start")

			// 2026-07-27: periodic quota probe for periodic_exhausted credentials
			// Probes credentials in periodic_exhausted state every N minutes (default 5min)
			// to detect when quota has recovered. Configurable via
			// LLM_GATEWAY_PERIODIC_QUOTA_PROBE_INTERVAL.
			periodicQuotaProbe = bg.NewPeriodicQuotaProbe(dbConn.Pool())
			if credProbeV2 != nil {
				periodicQuotaProbe.SetProbeSubmitter(credProbeV2.SubmitFastProbe)
			}
			periodicQuotaProbe.Start(context.Background())
			slog.Info("CHECKPOINT: periodicQuotaProbe started")

			// 2026-08-07: balance quota probe for balance_exhausted and permanently_exhausted credentials
			// Probes credentials in balance/permanently exhausted state every N minutes (default 2min)
			// to detect recharge recovery faster. These require actual account top-up to recover,
			// so we use a shorter interval than periodic quota (5min) to provide faster feedback
			// after users add credits. Configurable via LLM_GATEWAY_BALANCE_QUOTA_PROBE_INTERVAL.
			balanceQuotaProbe = bg.NewBalanceQuotaProbe(dbConn.Pool())
			if credProbeV2 != nil {
				balanceQuotaProbe.SetProbeSubmitter(credProbeV2.SubmitFastProbe)
				// 2026-08-26 self-check audit (apigpt / gpt-5.6-terra):
				// wire the immediate-execution hook so admin force-probe
				// and the recharge webhook (OnQuotaRecharged) bypass the
				// fastReprobeQueue's delay (P1-2 default 30s) and execute
				// synchronously. Without this, the admin "force probe"
				// button after a top-up waits up to 30s for results, and
				// the user's recharge signal is delayed by the same
				// window. Pinned by
				// TestCredentialProbeV2_BalanceQuotaProbeForceProbeDispatchesImmediate.
				balanceQuotaProbe.SetProbeNowAsync(credProbeV2.ProbeNowAsync)
			}
			balanceQuotaProbe.Start(context.Background())
			slog.Info("CHECKPOINT: balanceQuotaProbe started")

			// 2026-09-13 migration 701: balance-floor guard — 主动感知
			// zhipu/minimax 订阅套餐额度（+ 被摘出凭据的货币余额刷新），低于
			// 操作员配置的下限时把凭据摘出路由池（quota_state=
			// 'balance_exhausted' + reason='balance_floor'），充值/窗口重置后
			// 自动恢复。floor 字段默认 NULL → 选点为空 → 空转，可安全常开。
			// LLM_GATEWAY_BALANCE_FLOOR_GUARD=off 可整体关闭。
			balanceFloorGuard = bg.NewBalanceFloorGuard(dbConn.Pool(), fernetKey)
			if keyring != nil {
				balanceFloorGuard.SetKeyring(keyring)
			}
			// 2026-11-09（minimax 套餐恢复感知轮 F-B）：扫描器发现「配额挂起
			// 但厂商窗口有容量」⇒ 快速凭据级探测（OnQuotaRecharged →
			// ProbeNowAsync；探针模型配额族失败时由 F-A 回退梯换套餐覆盖
			// 模型重试）。探测成功走既有 writeHealth → onQuotaRecovered 链。
			if balanceQuotaProbe != nil {
				balanceFloorGuard.SetOnPlanCapacityAvailable(func(credID int64) {
					balanceQuotaProbe.OnQuotaRecharged(int(credID), "plan_window_capacity_rearm")
				})
				slog.Info("balance_floor_guard: plan-capacity notification wired to balance quota probe fast re-check")
			}
			balanceFloorGuard.Start(context.Background())
			slog.Info("CHECKPOINT: balanceFloorGuard started")

			// 900-series: default probe model picker (spec §4.2.1) — daily 0:00
			slog.Info("CHECKPOINT: before NewDefaultProbePicker")
			defaultProbePicker = bg.NewDefaultProbePicker(dbConn.Pool())
			slog.Info("CHECKPOINT: before defaultProbePicker.Start")
			defaultProbePicker.Start(context.Background())
			slog.Info("CHECKPOINT: after defaultProbePicker.Start")

			// 2026-08-31 hzx-2 round-5: high-frequency default_probe_model
			// scanner. Bridges the gap between "credential just onboarded,
			// no manual pin, default_probe_model is empty" and "the daily
			// DefaultProbePicker happens to run". Scans every
			// LLM_GATEWAY_DEFAULT_PROBE_SCAN_INTERVAL (default 5 min).
			slog.Info("CHECKPOINT: before NewDefaultProbeScanner")
			defaultProbeScanner = bg.NewDefaultProbeScanner(dbConn.Pool())
			slog.Info("CHECKPOINT: before defaultProbeScanner.Start")
			defaultProbeScanner.Start(context.Background())
			slog.Info("CHECKPOINT: after defaultProbeScanner.Start")

			// 2026-06-18: per-model re-probe of failing bindings.  Runs
			// every 10 minutes; flips the binding back to routable as
			// soon as the upstream issue clears, but never overwrites
			// manual_disable.
			slog.Info("CHECKPOINT: before NewModelProbeRunner")
			modelProbe = bg.NewModelProbeRunner(dbConn.Pool(), fernetKey)
			modelProbe.SetResponsesCapabilitySink(fpSlots)
			if keyring != nil {
				modelProbe.SetKeyring(keyring)
			}
			modelProbe.SetAvailabilityCache(modelAvailabilityCache)
			// 2026-11-11（缓存与路由状态即时同步轮）：★ 探针翻判定 ⇒ 候选缓存作废。
			//   ★ 之前**这个 runner 一次都没通知过** ⇒ ⇒ 绑定被标成不可用后，
			//     缓存里那条计划还能再被选中最多 30s（candidateCacheTTL）
			//     ⇒ ⇒ 表现就是「路由总是命中不可用或失败的供应商桶」。
			//   ★ 新探针栈的 nodeProbeWorker 早就有这个注入点（bg/node_probe.go），
			//     而 legacy 栈没有 ⇒ ⇒ **同一个缺陷只修了一半** ⇒ 本行补齐另一半。
			//   ★ 注意：★ 新模式下 consensus 循环被跳过，但 **TriggerManual
			//     （管理端「立即探测」）走的是同一条 applyResult** ⇒ ⇒
			//     这条路在新模式下**也是活的**。
			modelProbe.SetInvalidateCandidateCache(provider.InvalidateCandidateCacheForCredential)
			slog.Info("CHECKPOINT: before modelProbe.Start")
			if useNewProbeMode() {
				slog.Info("modelProbe (legacy 5min consensus) skipped: LLM_GATEWAY_USE_NEW_PROBE_MODE=true")
				// 2026-08-13 (需求: 常用模型强化自检): even in new mode, run the
				// 常用模型 deep-ping cycle (the consensus loop is skipped to avoid
				// duplicate state writes; NodeProbeWorker/CredentialSelfcheckWorker
				// own error/daily probes). This is the "higher frequency + deeper
				// probe for 常用 models" lever.
				modelProbe.StartFeaturedOnly(context.Background())
			} else {
				modelProbe.Start(context.Background())
			}
			slog.Info("CHECKPOINT: after modelProbe.Start")

			// materializedViewRefresher is initialized unconditionally
			// earlier (outside this !IsTrafficOnly() block, alongside the
			// distlock + Lark alert wiring) so it also runs on traffic-only
			// instances. Nothing to do here.

			// 2026-09-04: unified_probe_scheduler 已完全移除。
			// ModelProbeRunner + CredentialProbeV2 + PassiveProbeListener
			// 是 model_probe_state 的单一 writer（见 bg/model_probe.go）。

			// 2026-09-04: 原 "TODO: After validation, remove the old probe runners"
			// 前提（unifiedProbe 验证收编）已随 unifiedProbe 一并移除，注释作废。
			// modelProbe 保留：它是 model_probe_state 的单一 writer，并被 admin
			// 手动探测端点与 credentialstate 提交回调消费；suspiciousProbe 因
			// 从未被构造已删除（bg/model_probe_suspicious.go）。

			// v6 (2026-06-22): Layer 5 passive probe observer.
			// Scans _request_logs every 30s for failures, promotes to
			// reviewing, and after the 5-min observation window resolves:
			// still-failing → mark unreachable; recovered → clear.
			// stateWriter lets it write availability_state='unreachable'.
			slog.Info("CHECKPOINT: before NewPassiveProbeListener")
			passiveProbe = bg.NewPassiveProbeListener(dbConn.Pool(), credential.NewWriter(dbConn.Pool()))
			passiveProbe.SetAvailabilityCache(modelAvailabilityCache)
			slog.Info("CHECKPOINT: before passiveProbe.Start")
			if useNewProbeMode() {
				slog.Info("passiveProbe (legacy 30s _request_logs scan) skipped: LLM_GATEWAY_USE_NEW_PROBE_MODE=true")
			} else {
				passiveProbe.Start(context.Background())
			}
			slog.Info("CHECKPOINT: after passiveProbe.Start")
		}
		slog.Info("CHECKPOINT: after probe workers block")

		// 2026-07-13: 错误触发的主动探测 (active_probe)。
		// 连续失败 ≥2 次 → 立即直连上游探测，按 5s → 30s → 2m → 5m → 15m backoff
		// 多轮执行，每轮结果写 _request_logs（task_type='probe_triggered'），
		// 自动出现在实时请求流中。
		if !bgDataPlaneOnly && dbConn != nil && dbConn.Enabled() {
			slog.Info("CHECKPOINT: before NewActiveProbeWorker")
			// 2026-09-22 Wave 3 B5: the four error_probe.* settings keys were
			// registered but never consumed (UI-editable no-ops). Wired here
			// with the same priority chain as the workers key below —
			// settings_kv > env (each spec's EnvName keeps the historical
			// LLM_GATEWAY_ERROR_PROBE_* vars working) > default. Values are
			// captured once at construction (executor HTTP client, worker
			// pool, manager threshold are all fixed at Start), so the specs
			// are HotReload=false by design.
			epEnabled := settings.ErrorProbeEnabled()
			epThreshold := settings.ErrorProbeConsecutiveThreshold()
			epMaxAttempts := settings.ErrorProbeMaxAttempts()
			epTimeoutMs := settings.ErrorProbeTimeoutMs()
			// 2026-09-22 Wave 2: workers moved into the settings registry
			// (error_probe.workers, default 5 / max 5 per design §5.6).
			// Priority settings_kv > env (LLM_GATEWAY_ERROR_PROBE_WORKERS,
			// kept as the spec's EnvName) > default; pool size is fixed at
			// Start, so the spec is HotReload=false by design.
			epWorkers := settings.ErrorProbeWorkers()
			activeProbe = bg.NewActiveProbeWorker(bg.ActiveProbeWorkerConfig{
				DB:                      dbConn.Pool(),
				Keyring:                 keyring,
				EncKey:                  fernetKey,
				ResponsesCapabilitySink: fpSlots,
				Telemetry:               telemetryClient,
				StateManager:            stateManager,
				Enabled:                 epEnabled,
				ConsecutiveThreshold:    epThreshold,
				MaxAttempts:             epMaxAttempts,
				TimeoutMs:               epTimeoutMs,
				Workers:                 epWorkers,
			})
			slog.Info("CHECKPOINT: before activeProbe.Start")
			if stateManager != nil {
				activeProbe.SetStateManager(stateManager)
			}
			if useNewProbeMode() {
				slog.Info("activeProbe (legacy error-triggered) skipped: LLM_GATEWAY_USE_NEW_PROBE_MODE=true")
			} else {
				activeProbe.Start(context.Background())
			}
			// 2026-08-13 (需求 6 完全统一): durable probe queue now defaults ON.
			// LLM_GATEWAY_PROBE_QUEUE_ENABLED=false reverts to the legacy
			// node_probe_state path (kill-switch). The queue is the single entry
			// point for node_probe + integrity_verify + selfcheck; ProbeService
			// (wired below after NodeProbeWorker is built) owns node-probe
			// execution. The worker starts now; node_probe tasks fall back to the
			// executor direct path until ProbeService is injected (~ms window).
			if envBoolOff("LLM_GATEWAY_PROBE_QUEUE_ENABLED") {
				slog.Info("durable probe queue DISABLED by env (legacy node_probe path)")
			} else {
				queueExecutor = bg.NewActiveProbeExecutor(dbConn.Pool(), keyring, fernetKey, epTimeoutMs)
				queueExecutor.SetResponsesCapabilitySink(fpSlots)
				probeQueue = bg.NewProbeQueue(dbConn.Pool())
				if ursmV2Mgr != nil && ursmV2Mgr.StrictCanary() {
					probeQueue.SetScope(ursmV2Mgr)
				}
				if probeStreamHub != nil {
					probeQueue.SetProbeSink(probeStreamHub)
					// OBS-BE5 (2026-08-15): enriched transitions (origin +
					// backoff next hop) take precedence over the legacy sink,
					// so each enqueue/claim/re-arm reaches the 自检 tab SSE
					// exactly once. Scheduling semantics stay untouched.
					probeQueue.SetProbeTaskDetailSink(probeStreamHub)
				}
				probeQueueWorker = bg.NewProbeQueueWorker(bg.ProbeQueueWorkerConfig{
					Queue:      probeQueue,
					Executor:   queueExecutor,
					Scope:      ursmV2Mgr,
					Emitter:    newProbeEmitter(),
					ResultSink: bg.NewPostgresIntegrityProbeResultSink(dbConn.Pool()),
					BatchSize:  epWorkers,
					Workers:    epWorkers,
					Lease:      bg.ProbeQueueLeaseDefault,

					PollInterval: 250 * time.Millisecond,
				})
				probeQueueWorker.Start(context.Background())
				slog.Info("durable probe queue worker started", "workers", epWorkers)
				// 2026-08-13 (需求 6 bullet 1): expose the unified queue via the
				// public POST/DELETE /api/admin/probe/tasks API.
				adminHandler.SetProbeQueue(probeQueue)
			}
			slog.Info("CHECKPOINT: after activeProbe.Start")
		}

		// 2026-06-30: Start the credential-state manager AFTER probe
		// services have been wired. The manager watches for state changes
		// from probes, requests, and admin actions, and triggers fast
		// re-probes when consecutive failures exceed threshold.
		if stateManager != nil {
			// Wire the fast-reprobe submitters so UpdateOnFailure can
			// trigger immediate verification after threshold breaches.
			if credProbeV2 != nil {
				stateManager.SetProbeSubmitter(
					credProbeV2.ProbeNowAsync,
					func(ctx context.Context, credID int, model string) error {
						if modelProbe != nil {
							return modelProbe.TriggerManual(ctx, credID, model)
						}
						return nil
					},
				)
			}
			// 2026-07-03: Bug #8 fix - wire candidate cache invalidation
			stateManager.SetInvalidateCandidateCache(provider.InvalidateCandidateCacheForCredential)
			// 2026-07-13: wire active_probe submitter so consecutive_fails >= threshold
			// immediately triggers a direct-to-provider probe (instead of waiting
			// for credProbeV2's 5-min delayed reprobe).
			// R56 audit: only in legacy probe mode. In the default new-probe
			// mode activeProbe.Start is skipped, so its Submit enqueued into a
			// queue with no consumer (per-key running leak + WARN spam once
			// full); the new probe stack owns failure-triggered probing there.
			if activeProbe != nil && !useNewProbeMode() {
				// 2026-09-22 Wave 3 B5: same resolution chain as the
				// epThreshold read at construction (settings_kv > env >
				// default). The previous second env-only parse here would
				// have diverged from a settings_kv override.
				activeProbeThresh := settings.ErrorProbeConsecutiveThreshold()
				stateManager.SetActiveProbeSubmitter(activeProbe.Submit, activeProbeThresh)
				slog.Info("credstate: active_probe submitter wired",
					"consecutive_threshold", activeProbeThresh)
			}
			stateManager.Start(context.Background())
			slog.Info("credential state manager started")

			// 2026-07-14: launch the new probe workers from the
			// spec rewrite. They replace the legacy selfCheck /
			// credProbeV2 / modelProbe / passiveProbe / activeProbe
			// stack, all of which are gated by useNewProbeMode() above.
			if shouldStartNewProbeWorkers(selfCheckAPIKey) {
				// A. credential_selfcheck — 24h/cred daily check
				// (uses the same system api key as the legacy worker).
				if !ursmV2Cfg.StrictCanary {
					credentialSelfcheckWorker = bg.NewCredentialSelfcheckWorker(dbConn.Pool(), selfCheckAPIKey, "")
					credentialSelfcheckWorker.SetRedisClient(fpSlotRedis)
					if probeStreamHub != nil {
						credentialSelfcheckWorker.SetProbeSink(probeStreamHub)
					}
					credentialSelfcheckWorker.Start(context.Background())
					slog.Info("CHECKPOINT: credential_selfcheck_worker started")
				} else {
					slog.Info("credential_selfcheck_worker skipped in strict canary mode")
				}

				// B. node_probe — error-triggered 5s/30s/60s/5m/1h/2h/24h
				// backoff, direct + gateway two rounds.
				nodeProbeWorker = bg.NewNodeProbeWorker(dbConn.Pool(), fernetKey, keyring, selfCheckAPIKey, "", upClient.Proxy().ProxyFunc(), settings.ErrorProbeTimeoutMs())
				nodeProbeWorker.SetResponsesCapabilitySink(fpSlots)
				// ★ 2026-11-26（第36轮 · 第四处修正）：注入路由层自己的候选解析器。
				wireGatewayPlanLookup(nodeProbeWorker, providerClient)
				if ursmV2Mgr != nil && (ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative || ursmV2Mgr.StrictCanary()) {
					nodeProbeWorker.SetNodeStateSink(ursmV2ProbeSink{manager: ursmV2Mgr})
				}
				nodeProbeWorker.SetStateObserver(stateManager)
				nodeProbeWorker.SetStateProvider(stateManager)
				nodeProbeWorker.SetEmitter(newProbeEmitter())
				if probeStreamHub != nil {
					nodeProbeWorker.SetProbeSink(probeStreamHub)
				}
				nodeProbeWorker.SetInvalidateCandidateCache(provider.InvalidateCandidateCacheForCredential)
				if routingExec != nil && routingExec.Circuit != nil {
					nodeProbeWorker.SetCircuitRecovery(routingExec.Circuit.RecordSuccessPerModel)
				}
				// 2026-08-11: suspicious-action hook — when a node fails 2+ times
				// in a row, request an async model-IQ re-test (modelQualityWorker
				// may be constructed later / be nil if model_quality.enabled=false).
				nodeProbeWorker.SetModelQualityTrigger(func(credID int, rawModel string, consec int) {
					if modelQualityWorker != nil {
						modelQualityWorker.TriggerNodeIQTest(credID, rawModel)
					}
				})
				// 2026-11-02 B：探活成功 → 独立可信度扫描（冷却/featured 闸在
				// NotifyProbeSuccess）。闭包捕获后赋值的 modelCredibilityWorker；
				// ★ 不挂 MarkNodeProbeHealthy —— 业务成功路径高频会烧标定预算。
				nodeProbeWorker.SetModelCredibilityTrigger(func(credID int, rawModel string) {
					if modelCredibilityWorker != nil {
						modelCredibilityWorker.NotifyProbeSuccess(int64(credID), rawModel, "node_probe_success")
					}
				})
				// 2026-07-17: 同步探测 hold 模式开关。env LLM_GATEWAY_SYNC_NO_CANDIDATE_PROBE
				// 取值 "0"/"false"/"off" 即关闭（默认开启）。关闭时 executor 走原 fire-and-forget
				// 路径，503 立即返回。该 kill-switch 用于紧急回滚，无需重新打包。
				if routingExec != nil {
					syncOn := !envBoolOff("LLM_GATEWAY_SYNC_NO_CANDIDATE_PROBE")
					routingExec.SyncNoCandidateProbe = syncOn
					routingExec.SyncNoCandidateTimeout = syncNoCandidateTimeoutEnv()
					routingExec.ProbeSync = nodeProbeWorker.ProbeSync
					routingExec.NodeProbeHealthy = func(ctx context.Context, credentialID int, rawModel string) error {
						return bg.MarkNodeProbeHealthy(ctx, dbConn.Pool(), credentialID, rawModel)
					}
					// Wave 3 B2②: flash-blip double confirmation for the
					// dispatch node-health path (first network/timeout
					// failure defers its degrade behind two light pings).
					routingExec.NodeProbeConfirm = nodeProbeWorker.ProbeConfirm
					slog.Info("sync_no_candidate_probe", "enabled", syncOn, "timeout", routingExec.SyncNoCandidateTimeout)
				}

				// 2026-08-13 (需求 6 完全统一): wire ProbeService so node_probe tasks
				// dequeued from credential_probe_queue run through the unified
				// two-round (direct + pinned-gateway) executor with all side-effects.
				// Also flip NodeProbeWorker.Submit to enqueue into the queue and park
				// its legacy picker. The gateway round uses the system key +
				// X-LLM-Pin-Credential so it attributes to the exact node under test.
				if probeQueueWorker != nil && probeQueue != nil {
					gatewayURL := strings.TrimSpace(os.Getenv("LLM_GATEWAY_NODE_PROBE_BASE_URL"))
					if gatewayURL == "" {
						gatewayURL = loopback.GatewayBase() + "/v1"
					}
					if queueExecutor != nil {
						queueExecutor.SetGateway(gatewayURL, selfCheckAPIKey, &http.Client{Timeout: 30 * time.Second})
					}
					probeService := bg.NewProbeService(nodeProbeWorker, queueExecutor)
					probeService.SetProbeQueue(probeQueue)
					// 2026-09-11 自检必要性检查: feed the gate fresh Redis node
					// state (URSM v2 node hashes) so unnecessary probes are
					// skipped and removed from queue + database before execution.
					if ursmV2Mgr != nil {
						probeService.SetHealthEvidenceSource(ursmV2EvidenceSource{manager: ursmV2Mgr})
					}
					if ursmV2Mgr != nil && ursmV2Mgr.StrictCanary() {
						probeService.SetScope(ursmV2Mgr)
					}
					probeQueueWorker.SetProbeService(probeService)
					nodeProbeWorker.SetProbeQueue(probeQueue)
					// 2026-08-26 quota-recovery-notify fix: dispatch the
					// post-probe-success notification fired from
					// processTask's success branch (legacy executor path
					// AND ProbeService path). Source label "fast_probe"
					// matches probe_queue_worker.go's invocation.
					probeQueueWorker.SetOnQuotaRecovered(func(credID int, source string) {
						provider.InvalidateCandidateCacheForCredential(credID)
						// 2026-11-07: quota recovered ⇒ wake the credential's
						// failed probe rows so the pump re-verifies the pairs
						// within one tick (pairs stay view-excluded by
						// node_probe_failed until their own probe succeeds).
						if nodeProbeWorker != nil {
							nodeProbeWorker.RearmCredentialFailures(credID)
						}
						metrics.RoutingCredentialQuotaRecoveredNotifyTotal.WithLabelValues(source).Inc()
					})
					slog.Info("unified probe service wired",
						"gateway_url", gatewayURL, "gateway_round", queueExecutor != nil && queueExecutor.GatewayEnabled())
				}

				nodeProbeWorker.Start(context.Background())
				slog.Info("CHECKPOINT: node_probe_worker started")

				// ★★ 2026-11-08（第 51 增量审计 F-1）：balance-floor guard 的
				//   四处翻 ok（清下限释放/逃生门/货币恢复/套餐恢复）此前**不发任何
				//   恢复事件** ⇒ 该凭据被 W5 配额钉或长梯停在未来的失败探针行
				//   无人唤醒（211 实测：用尽凭据 24h 内仍被探测 297 次、258 次）。
				//   ★ 与 credRecovery.SetRearmFunc 同族（真恢复事件 ⇒ 回拉失败行），
				//   ★ 但**不挂在 credRecovery != nil 条件下** —— 那条分支可被
				//   config.IsCredRecoveryDisabled() 关掉，而 guard 仍在跑。
				if balanceFloorGuard != nil && nodeProbeWorker != nil {
					balanceFloorGuard.SetOnCredentialRecovered(func(credID int64, reason string) {
						nodeProbeWorker.RearmCredentialFailures(int(credID))
					})
					slog.Info("balance_floor_guard: recovery notification wired to node_probe rearm")
				}

				// capability_backfill (2026-10-02, 遗留 #1): credential_model_
				// capabilities 一直没有任何代码写入（全树唯一引用是
				// provider/client.go 的那条 SELECT），所以
				// cand.SupportsNativeResponses 对每个模型都恒为 false。
				// 这个任务定期对 openai-responses 绑定跑一次现成的
				// responses 探测器，把结论写回那张表。
				// 蓝绿单跑选举（R33 审计 #1）：回填是出网成本项，双实例双跑
				// =上游调用翻倍。Redis 未配置时 Enabled()==false，按既有行为
				// 双跑（与 settle/affinity 同一降级路径）。
				capBackfill := bg.NewCapabilityBackfill(dbConn.Pool(), fernetKey, keyring, fpSlots)
				capBackfill.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
				go capBackfill.Run(context.Background())
				slog.Info("CHECKPOINT: capability_backfill started")

				// modality_verification —— 多模态能力分级核实的定时任务
				// （迁移 825）。与 capability_backfill 同构，因为两者是同一类
				// 东西：一个会定期花真钱出网、且必须单跑的周期任务。
				//
				// 它与上面那个能力位回填的区别在**判据**：
				//   - capability_backfill 判的是「上游支不支持 /v1/responses」，
				//     2xx 即为支持。
				//   - 本任务判的是「模型到底看不看得见图」，2xx 只算「载得下」
				//     （carry），要再发一张随机色块挑战图并要求读对颜色
				//     才算「真能读」（read）。两胜定论。
				// 而且它是**唯一**能发现 text → 多模态 升级的机制：现状
				// verifyTargetModality 在 modality=='text' 时直接 return。
				//
				// 出网比能力位回填贵（挑战带图），所以它自己另有一道
				// **kill switch**：`LLM_GATEWAY_MODALITY_VERIFY`。
				//
				// ★ 这道开关是 **opt-out（不设 = 开）**，不是 opt-in。
				//   `modalityVerifyEnabled()` 只在取值为 0/false/off/no 时才关，
				//   并且 Run() 每轮都会重读一次（2026-10-06 实测：unset → true）。
				//   判据 `TestModalityVerifyKillSwitch` 钉的就是这一条，注释里
				//   写着 "opt-out, not opt-in"。
				//   ⇒ **要让这个任务跑起来，唯一需要设的是
				//   `LLM_GATEWAY_SELF_CHECK_API_KEY`（下面那道门）；
				//   `LLM_GATEWAY_MODALITY_VERIFY` 不需要设成 1**，
				//   设成 "0" 反而是把它关掉。
				//   （本注释原先写的是「默认关闭…显式 opt-in」，与代码相反 ——
				//   一个要花钱出网的任务被说成默认关，运维读它会做出错误判断。）
				if shouldStartNewProbeWorkers(selfCheckAPIKey) {
					modalityVerify := bg.NewModalityVerification(dbConn.Pool(), fernetKey, keyring)
					modalityVerify.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
					go modalityVerify.Run(context.Background())
					slog.Info("CHECKPOINT: modality_verification started",
						"kill_switch", bg.ModalityVerifyEnvKillSwitch)
				} else {
					slog.Info("modality_verification skipped: new probe workers disabled")
				}

				// baseline_price_sync —— 把「原厂标准价」这份带出处的清单
				// 写进 models_canonical（迁移 826）。零出网：它只读内嵌
				// SSOT，不拉任何外部源。价差对账需要外部 observations，
				// 由 ReconcileBaselinePrice 单独走，不在这条路径上。
				go bg.RunBaselinePriceSync(context.Background(), dbConn.Pool())
				slog.Info("CHECKPOINT: baseline_price_sync started",
					"kill_switch", "LLM_GATEWAY_BASELINE_PRICE_SYNC")

				// baseline_reconciliation —— SSOT（人确认过的原厂标准价）与
				// 外部机读源逐模型对账，**只记账不改价**。漂移是给人看的
				// 信号，不是让机器替运营决定「我们按这个价卖」。
				go bg.RunBaselineReconciliation(context.Background(), dbConn.Pool(), nil)
				slog.Info("CHECKPOINT: baseline_reconciliation started",
					"source", bg.MachineReadablePricingURL)
				dailyProbeAudit = bg.NewDailyProbeAudit(dbConn.Pool(), nodeProbeWorker)
				dailyProbeAudit.Start(context.Background())
				slog.Info("CHECKPOINT: daily_probe_audit started")
				todaySuccessProbe = bg.NewTodaySuccessProbe(dbConn.Pool(), nodeProbeWorker)
				todaySuccessProbe.Start(context.Background())
				slog.Info("CHECKPOINT: today_success_probe started")
				// Wire stateManager → node_probe so consecutive
				// failures >= threshold trigger the new path
				// (replaces the legacy active_probe wiring above).
				stateManager.SetActiveProbeSubmitter(nodeProbeWorker.Submit, 2)
				slog.Info("credstate: node_probe submitter wired",
					"consecutive_threshold", 2)

				// 2026-07-24 P0 fix: bg/credential_recovery's 60s tick
				// scans cmb.available=FALSE rows whose unavailable_recover_at
				// has elapsed and hands them to NodeProbeWorker. Without
				// this wiring those rows stay excluded from routing until
				// an operator manually clears and re-fetches the model list.
				// The probe worker is the authoritative writer of cmb.available
				// — per the FR-5 timely-recovery contract (applyOutcome) it
				// restores availability on a direct probe success; the pinned
				// gateway round only refines the evidence.
				if credRecovery != nil {
					// 2026-11-07 (audit round, root-fix A): EVERY recovery path
					// wakes the credential's parked failed probe rows (F5 was
					// quota-only before; the hourly probe audit caught
					// availability-recovered rows still parked 5h out).
					if nodeProbeWorker != nil {
						credRecovery.SetRearmFunc(nodeProbeWorker.RearmCredentialFailures)
					}
					credRecovery.SetProbeSubmitter(func(credID int, model string) {
						// 2026-11-07 fix: the recovery tick passes model="" for
						// its credential-level verification probes expecting
						// Submit's "let the worker decide" sentinel — but
						// Submit returns silently on an empty model, so every
						// recovery verification was dropped on the floor.
						// Resolve the model here (default_probe_model → first
						// binding) and submit under the credential_recovery
						// source, which also bypasses the automatic model-scope
						// gate (recovery path) and the request_failure pair
						// throttle.
						if strings.TrimSpace(model) == "" {
							resolved, rerr := bg.ResolveRecoveryProbeModel(context.Background(), dbConn.Pool(), credID)
							if rerr != nil {
								slog.Warn("credRecovery: verification probe model resolve failed, dropping submit",
									"credential_id", credID, "error", rerr)
								return
							}
							if resolved == "" {
								slog.Warn("credRecovery: verification probe dropped, credential has no probeable model",
									"credential_id", credID)
								return
							}
							model = resolved
						}
						nodeProbeWorker.SubmitWithSource(credID, model, "default", "expired-binding-recovery", "credential_recovery")
					})
					credRecovery.SetInvalidateCandidateCache(provider.InvalidateCandidateCacheForCredential)
					// 2026-08-26 quota-recovery-notify fix: dispatch the
					// post-probe-success notification to invalidate the
					// candidate cache and bump the metric. Without this the
					// routing layer keeps stale state until candCache TTL
					// elapses, so the first chat request after a recharge
					// still picks a fallback node.
					credRecovery.SetOnQuotaRecovered(func(credID int, source string) {
						provider.InvalidateCandidateCacheForCredential(credID)
						// 2026-11-07: quota recovered ⇒ wake the credential's
						// failed probe rows (quota pins included) — the pump
						// re-verifies them within one tick.
						if nodeProbeWorker != nil {
							nodeProbeWorker.RearmCredentialFailures(credID)
						}
						metrics.RoutingCredentialQuotaRecoveredNotifyTotal.WithLabelValues(source).Inc()
					})
					// 2026-08-26 P1-4 (landing point D): also wire the
					// *immediate* probe-submitter. After recover() flips a
					// credential back from quota_periodic_exhausted /
					// availability=suspended, dispatchRecoveryHooks now
					// fires credProbeV2.ProbeNowAsync synchronously so
					// the credential is re-validated without waiting for
					// the 30s fastReprobeDelay (P1-2 default). The wiring
					// is best-effort — if credProbeV2 hasn't been
					// constructed yet (early-boot race during unit tests),
					// SetProbeSubmitterImmediate no-ops on nil.
					if credProbeV2 != nil {
						credRecovery.SetProbeSubmitterImmediate(credProbeV2.ProbeNowAsync)
					}
					slog.Info("credRecovery: expired-binding probe submitter wired")
				}
			} else if useNewProbeMode() {
				slog.Warn("new probe workers skipped: system API key unavailable")
			}
			// 2026-08-29: system_health_worker and model_quality_worker moved
			// outside the stateManager != nil block to line ~3923 so they can
			// run in URSM v2 authoritative mode. See comment at new location.
		}

		// 2026-08-11: start the model_iq_runs retention cleaner. Mirrors
		// ProfileCleaner: daily tick, 365-day retention default. Only started
		// when DB is available (the table does not exist without migration 350).
		if dbConn != nil {
			modelIQCleaner = bg.NewModelIQCleaner(dbConn.Pool(), 24*time.Hour, 365)
			modelIQCleaner.Start()
		}

		// 2026-08-11: wire the provider-profile alert handler so a quality
		// degradation alert (score_drop / dimension_low) on a credential
		// triggers model-IQ re-tests for that credential's nodes — the
		// "suspicious action" path in docs/model-iq/01-design.md §3.4.
		// Best-effort: enumerates the credential's routable models and fires
		// an async IQ re-test for each. No-op when model-quality worker is
		// absent (e.g. model_quality.enabled=false) or the alert engine is
		// absent (provider_profile disabled).
		if modelQualityWorker != nil && profileWorkers != nil {
			if eng := profileWorkers.AlertEngine(); eng != nil {
				pool := dbConn.Pool()
				mqw := modelQualityWorker
				eng.SetAlertHandler(func(ctx context.Context, credentialID, providerID int64, alertType providerprofile.AlertType) {
					switch alertType {
					case providerprofile.AlertTypeScoreDrop,
						providerprofile.AlertTypeTrendDrop,
						providerprofile.AlertTypeDimensionLow:
					default:
						return // only quality-degradation alerts trigger a re-test
					}
					rows, err := pool.Query(ctx, `
						SELECT DISTINCT pm.raw_model_name
						FROM credential_model_bindings cmb
						JOIN provider_models pm ON pm.id = cmb.provider_model_id
						WHERE cmb.credential_id = $1`, credentialID)
					if err != nil {
						return
					}
					var models []string
					for rows.Next() {
						var m string
						if err := rows.Scan(&m); err == nil {
							models = append(models, m)
						}
					}
					rows.Close()
					for _, m := range models {
						mqw.TriggerNodeIQTest(int(credentialID), m)
					}
				})
			}
		}

		// Authoritative URSM v2 has no credentialstate.Manager by design, but
		// active probes must continue to provide recovery evidence. Start the
		// worker independently and route its final state through the v2 sink.
		if stateManager == nil && ursmV2Mgr != nil && ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative && shouldStartNewProbeWorkers(selfCheckAPIKey) {
			nodeProbeWorker = bg.NewNodeProbeWorker(dbConn.Pool(), fernetKey, keyring, selfCheckAPIKey, "", upClient.Proxy().ProxyFunc(), settings.ErrorProbeTimeoutMs())
			nodeProbeWorker.SetResponsesCapabilitySink(fpSlots)
			// ★ 2026-11-26（第36轮 · 第四处修正）：同 site 1 的接线（判据单源）。
			wireGatewayPlanLookup(nodeProbeWorker, providerClient)
			nodeProbeWorker.SetNodeStateSink(ursmV2ProbeSink{manager: ursmV2Mgr})
			nodeProbeWorker.SetEmitter(newProbeEmitter())
			if probeStreamHub != nil {
				nodeProbeWorker.SetProbeSink(probeStreamHub)
			}
			nodeProbeWorker.SetInvalidateCandidateCache(provider.InvalidateCandidateCacheForCredential)
			if routingExec != nil && routingExec.Circuit != nil {
				nodeProbeWorker.SetCircuitRecovery(routingExec.Circuit.RecordSuccessPerModel)
			}
			nodeProbeWorker.SetModelQualityTrigger(func(credID int, rawModel string, consec int) {
				if modelQualityWorker != nil {
					modelQualityWorker.TriggerNodeIQTest(credID, rawModel)
				}
			})
			// 2026-11-02 B：与主路径同款探活成功 → 可信度钩子。
			nodeProbeWorker.SetModelCredibilityTrigger(func(credID int, rawModel string) {
				if modelCredibilityWorker != nil {
					modelCredibilityWorker.NotifyProbeSuccess(int64(credID), rawModel, "node_probe_success")
				}
			})
			// 2026-08-13: mirror the unified-queue wiring for the authoritative
			// URSM v2 fallback path (no credentialstate.Manager).
			if probeQueueWorker != nil && probeQueue != nil {
				gatewayURL := strings.TrimSpace(os.Getenv("LLM_GATEWAY_NODE_PROBE_BASE_URL"))
				if gatewayURL == "" {
					gatewayURL = loopback.GatewayBase() + "/v1"
				}
				if queueExecutor != nil {
					queueExecutor.SetGateway(gatewayURL, selfCheckAPIKey, &http.Client{Timeout: 30 * time.Second})
				}
				ps := bg.NewProbeService(nodeProbeWorker, queueExecutor)
				ps.SetProbeQueue(probeQueue)
				// 2026-09-11 自检必要性检查: same Redis-backed gate as the
				// credentialstate path above.
				if ursmV2Mgr != nil {
					ps.SetHealthEvidenceSource(ursmV2EvidenceSource{manager: ursmV2Mgr})
				}
				// Mirror the first wiring site's strict-canary identity gate —
				// authoritative fallback deployments run the same queue worker.
				if ursmV2Mgr != nil && ursmV2Mgr.StrictCanary() {
					ps.SetScope(ursmV2Mgr)
				}
				probeQueueWorker.SetProbeService(ps)
				nodeProbeWorker.SetProbeQueue(probeQueue)
			}
			// 2026-08-18: the legacy block above wires SyncNoCandidateProbe /
			// ProbeSync / NodeProbeHealthy on the executor, but only when the
			// credentialstate.Manager exists. In authoritative URSM v2 mode the
			// manager is disabled (spec §10 Step 5 C-1) and this fallback path
			// runs instead — without this wiring a request whose node keys
			// expired (NodeTTL < probe backoff) got an immediate 503 with no
			// probe and no recovery path (glm-5.2 outage on 154).
			if routingExec != nil {
				syncOn := !envBoolOff("LLM_GATEWAY_SYNC_NO_CANDIDATE_PROBE")
				routingExec.SyncNoCandidateProbe = syncOn
				routingExec.SyncNoCandidateTimeout = syncNoCandidateTimeoutEnv()
				routingExec.ProbeSync = nodeProbeWorker.ProbeSync
				routingExec.NodeProbeHealthy = func(ctx context.Context, credentialID int, rawModel string) error {
					return bg.MarkNodeProbeHealthy(ctx, dbConn.Pool(), credentialID, rawModel)
				}
				// Wave 3 B2②: same flash-blip double confirmation as the
				// primary wiring site above.
				routingExec.NodeProbeConfirm = nodeProbeWorker.ProbeConfirm
				slog.Info("sync_no_candidate_probe", "enabled", syncOn, "path", "authoritative_fallback", "timeout", routingExec.SyncNoCandidateTimeout)
			}
			nodeProbeWorker.Start(context.Background())
			slog.Info("authoritative URSM v2 node_probe_worker started")
			// ★★ 2026-11-08（F-1）：mirror of branch-1 —— balance-floor guard 的
			//   恢复通知接到本分支的 nodeProbeWorker（否则 authoritative 路径下
			//   用尽凭据的失败探针行同样无人唤醒）。
			if balanceFloorGuard != nil && nodeProbeWorker != nil {
				balanceFloorGuard.SetOnCredentialRecovered(func(credID int64, reason string) {
					nodeProbeWorker.RearmCredentialFailures(int(credID))
				})
				slog.Info("balance_floor_guard: recovery notification wired to node_probe rearm (authoritative v2)")
			}
			// 2026-11-09（minimax 套餐恢复感知轮 F-B）：authoritative 分支
			// mirror —— plan-capacity 通知同样要接到快速凭据级探测，否则该
			// 路径下「挂起但厂商有容量」的凭据无人唤醒（与上面 F-1 mirror
			// 同族：两条装配路径都要接，漏一条就是又一次 stranded）。
			if balanceFloorGuard != nil && balanceQuotaProbe != nil {
				balanceFloorGuard.SetOnPlanCapacityAvailable(func(credID int64) {
					balanceQuotaProbe.OnQuotaRecharged(int(credID), "plan_window_capacity_rearm")
				})
				slog.Info("balance_floor_guard: plan-capacity notification wired to balance quota probe fast re-check (authoritative v2)")
			}
			// capability_backfill: 同一张能力位表在 URSM v2 authoritative
			// 路径下同样需要有人维护——与上面的 node_probe_worker 装配点
			// 互斥，两条路径各起一份。蓝绿单跑选举同上（R33 审计 #1）。
			capBackfillV2 := bg.NewCapabilityBackfill(dbConn.Pool(), fernetKey, keyring, fpSlots)
			capBackfillV2.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
			go capBackfillV2.Run(context.Background())
			slog.Info("authoritative URSM v2 capability_backfill started")

			// ★ 2026-10-05 补的接线缺口（实测，不是推理）。
			//
			// 下面这三个 worker 原本**只**装配在 `if stateManager != nil` 那条
			// legacy 分支里（main.go 4588 起的 modality_verification、
			// baseline_price_sync、baseline_reconciliation）。而 `stateManager`
			// **只在 URSM v2 authoritative 模式下为 nil**（main.go:1574）。
			//
			// 实测（本地 authoritative 栈）：
			//   - `model_modality_verification` **0 行**，
			//     `v_model_modality_verification_progress` 2880 个组合
			//     **全部 verdict=unknown / evidence_rows=0** ⇒ 「定时核实」从来没跑过；
			//   - 日志里 `CHECKPOINT: modality_verification started`、
			//     `… skipped`、`new probe workers disabled` **三条全是 0 行**
			//     ⇒ 连「被跳过」都没有一句日志，是**静默**没启动；
			//   - 本条补偿分支里**没有**这三个 worker，只有 nodeProbeWorker、
			//     ProbeService、capability_backfill、credRecovery。
			//
			// ⇒ **这不是配置问题**：authoritative 模式下无论怎么设
			// `LLM_GATEWAY_MODALITY_VERIFY` 或 `LLM_GATEWAY_SELF_CHECK_API_KEY`
			// 都够不着它们，因为那条分支里就没有这段代码。health 面那两条
			// 多模态检查（modality_verification_stale / readiness_floor）于是
			// 在「生产者从不写」的表上读数，读出来的是「核实了但什么都没确认」。
			//
			// 装配范式照 capability_backfill（上面几行）：两条路径各起一份，
			// distlock 做蓝绿单跑选举。
			//
			// ★ 行为变化为零的前提：本块的外层条件已经含
			// `shouldStartNewProbeWorkers(selfCheckAPIKey)`，而实测该环境
			// **没有**设 LLM_GATEWAY_SELF_CHECK_API_KEY ⇒ 这三段永远进不来，
			// 除非有人显式 opt-in。核实 worker 另有一道 kill switch
			// LLM_GATEWAY_MODALITY_VERIFY，基准价同步一道
			// LLM_GATEWAY_BASELINE_PRICE_SYNC。
			modalityVerifyV2 := bg.NewModalityVerification(dbConn.Pool(), fernetKey, keyring)
			modalityVerifyV2.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
			go modalityVerifyV2.Run(context.Background())
			slog.Info("authoritative URSM v2 modality_verification started",
				"kill_switch", bg.ModalityVerifyEnvKillSwitch)

			go bg.RunBaselinePriceSync(context.Background(), dbConn.Pool())
			slog.Info("authoritative URSM v2 baseline_price_sync started",
				"kill_switch", "LLM_GATEWAY_BASELINE_PRICE_SYNC")

			go bg.RunBaselineReconciliation(context.Background(), dbConn.Pool(), nil)
			slog.Info("authoritative URSM v2 baseline_reconciliation started",
				"source", bg.MachineReadablePricingURL)

			// 2026-09-11 fix: mirror branch-1's credRecovery wiring. The
			// authoritative fallback path starts its own nodeProbeWorker but
			// never handed credRecovery a submitter, so after f56598b59
			// unlocked the bg block on traffic-only canaries every 30s tick
			// logged "probeSubmitter not wired" and expired-binding recovery
			// never enqueued probes (observed on 154, URSM v2 authoritative).
			// See docs/audit/2026-09-10-selfcheck-recovery-gate-audit.md.
			if credRecovery != nil {
				// 2026-11-07 (audit round, root-fix A): mirror of branch-1.
				if nodeProbeWorker != nil {
					credRecovery.SetRearmFunc(nodeProbeWorker.RearmCredentialFailures)
				}
				credRecovery.SetProbeSubmitter(func(credID int, model string) {
					// 2026-11-07 fix: mirror of the branch-1 wiring — resolve
					// the empty-model sentinel locally (Submit drops it
					// silently) and submit under the credential_recovery
					// source (scope-gate recovery bypass, no request_failure
					// pair throttle).
					if strings.TrimSpace(model) == "" {
						resolved, rerr := bg.ResolveRecoveryProbeModel(context.Background(), dbConn.Pool(), credID)
						if rerr != nil {
							slog.Warn("credRecovery: verification probe model resolve failed, dropping submit",
								"credential_id", credID, "error", rerr)
							return
						}
						if resolved == "" {
							slog.Warn("credRecovery: verification probe dropped, credential has no probeable model",
								"credential_id", credID)
							return
						}
						model = resolved
					}
					nodeProbeWorker.SubmitWithSource(credID, model, "default", "expired-binding-recovery", "credential_recovery")
				})
				credRecovery.SetInvalidateCandidateCache(provider.InvalidateCandidateCacheForCredential)
				credRecovery.SetOnQuotaRecovered(func(credID int, source string) {
					provider.InvalidateCandidateCacheForCredential(credID)
					// 2026-11-07: quota recovered ⇒ wake the credential's
					// failed probe rows (quota pins included) — the pump
					// re-verifies them within one tick.
					if nodeProbeWorker != nil {
						nodeProbeWorker.RearmCredentialFailures(credID)
					}
					metrics.RoutingCredentialQuotaRecoveredNotifyTotal.WithLabelValues(source).Inc()
				})
				if credProbeV2 != nil {
					credRecovery.SetProbeSubmitterImmediate(credProbeV2.ProbeNowAsync)
				}
				slog.Info("credRecovery: expired-binding probe submitter wired (authoritative)")
			}
		}

		// 2026-08-29: system_health_worker and model_quality_worker do not depend
		// on stateManager, so they can run in URSM v2 authoritative mode.
		// Move them outside the stateManager != nil block to ensure they start
		// in all configurations when shouldStartNewProbeWorkers returns true.
		if shouldStartNewProbeWorkers(selfCheckAPIKey) {
			// C. system_health — 30s windowed success-rate monitor
			// for the GDRT H badge. Starts with the new probe worker group so
			// all new probe/self-check workers share the system API key gate.
			systemHealthWorker = bg.NewSystemHealthWorker(dbConn.Pool(), cm)
			systemHealthWorker.Start(context.Background())
			slog.Info("CHECKPOINT: system_health_worker started")

			// 2026-08-06: Model Quality Monitoring worker (MMLU benchmark
			// against featured models to detect provider model degradation).
			// Controlled by settings.model_quality.enabled (default true).
			// Can be disabled by setting model_quality.enabled = false in settings_kv.
			mqEnabledRaw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.enabled", "")
			mqEnabled := true // default enabled
			jsoncol.Decode("gateway.modelQuality/enabled", mqEnabledRaw, &mqEnabled)

			if mqEnabled {
				var mqDataDir, mqBaseURL, mqAPIKey string
				mqIntervalHours := 24
				mqUseLite := true
				mqAlertThreshold := 5.0
				mqTimeoutSec := 30

				// 读取data_dir
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.data_dir", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/data_dir", raw, &mqDataDir)
				}
				if mqDataDir == "" {
					mqDataDir = "./data"
				}

				// 读取base_url
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.base_url", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/base_url", raw, &mqBaseURL)
				}
				// 2026-10-29 (24h 审计第 7 轮): 空值留给 worker/invoker 侧的
				// loopback.GatewayBase() 解析（不再落 8787 死端口）。

				// 读取api_key
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.api_key", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/api_key", raw, &mqAPIKey)
				}
				useDedicatedKey := mqAPIKey != ""
				if mqAPIKey == "" {
					mqAPIKey = selfCheckAPIKey
				}

				// 读取interval_hours
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.interval_hours", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/interval_hours", raw, &mqIntervalHours)
				}
				if mqIntervalHours < 1 {
					mqIntervalHours = 24
				}

				// 读取use_lite_benchmark
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.use_lite_benchmark", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/use_lite_benchmark", raw, &mqUseLite)
				}

				// 读取alert_threshold
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.alert_threshold", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/alert_threshold", raw, &mqAlertThreshold)
				}
				if mqAlertThreshold < 1.0 {
					mqAlertThreshold = 5.0
				}

				// 读取test_timeout_seconds
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.test_timeout_seconds", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/test_timeout_seconds", raw, &mqTimeoutSec)
				}
				if mqTimeoutSec < 10 {
					mqTimeoutSec = 30
				}

				// 构造MonitorConfig
				mqConfig := &modelquality.MonitorConfig{
					EnableScheduled:      true,
					ScheduleInterval:     time.Duration(mqIntervalHours) * time.Hour,
					UseLiteBenchmark:     mqUseLite,
					EnableAnomalyTrigger: true,
					ErrorRateThreshold:   0.3,
					LatencyThreshold:     5000,
					AlertOnQualityDrop:   true,
					QualityDropThreshold: mqAlertThreshold,
					TargetModels:         modelquality.GetDefaultMonitorModels(),
				}

				// 2026-08-10: 按凭据节点测试（直连节点，绕过网关）。默认关闭。
				// 需要 DB pool + fernet/keyring 才能解密凭据并发现节点。
				var mqEnablePerNode bool
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.enable_per_node", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/enable_per_node", raw, &mqEnablePerNode)
				}
				mqConfig.EnablePerNodeTesting = mqEnablePerNode

				// 2026-10-30 (24h 审计第 7 轮)：per-node 范围与去重窗口。
				// featured 默认 —— 与 model_credibility.scope 的 featured 同口径；
				// min-interval 默认 24h —— 防止每次部署重启把同一批节点重打一遍。
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.per_node_scope", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/per_node_scope", raw, &mqConfig.PerNodeScope)
				}
				var mqPerNodeMinHours float64
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.per_node_min_interval_hours", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/per_node_min_interval_hours", raw, &mqPerNodeMinHours)
				}
				mqConfig.PerNodeMinIntervalHours = int(mqPerNodeMinHours)
				// 2026-10-30 (24h 审计第 8 轮)：失败冷却窗（spec 默认 4h）。
				var mqPerNodeFailedHours float64
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_quality.per_node_failed_interval_hours", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelQuality/per_node_failed_interval_hours", raw, &mqPerNodeFailedHours)
				}
				mqConfig.PerNodeFailedIntervalHours = int(mqPerNodeFailedHours)

				modelQualityWorker = bg.NewModelQualityWorker(mqDataDir, mqAPIKey, mqBaseURL, time.Duration(mqTimeoutSec)*time.Second)
				// ★ nodeSource 常驻注入（db + 解密 key 可用即设）。
				// enable_per_node 只控制**定时** per-node 循环（loop 里的
				// EnablePerNodeTesting 门）。2026-10-30 211 实测：把 SetNodeSource
				// 绑在 enable_per_node 上，手动「立即测试 IQ」按钮 503
				// （node source not configured）—— 与 credibility trigger 同族缺陷。
				if dbConn != nil && (keyring != nil || len(fernetKey) == 32) {
					modelQualityWorker.SetNodeSource(bg.NewCredentialNodeSource(dbConn.Pool(), keyring, fernetKey))
					if mqEnablePerNode {
						slog.Info("model_quality_worker: per-node direct testing enabled")
					}
				} else if mqEnablePerNode {
					slog.Warn("model_quality_worker: enable_per_node=true but DB/keyring unavailable, falling back to gateway-only")
					mqConfig.EnablePerNodeTesting = false
				}
				// 2026-08-11: persist node IQ runs to model_iq_runs / node_iq_latest
				// (migration 350) so the admin API + provider model list can read
				// them. Falls back to pure file storage when DB is unavailable.
				if dbConn != nil {
					modelQualityWorker.SetDBStorage(modelquality.NewDBStorage(dbConn.Pool()))
					// 2026-08-20 (feat/standard-models-rollout): use DB-backed
					// CanonicalCatalogDiscovery so grok-4.6 / kimi-k* / gemini-3.*
					// show up in the monitor target list without code changes when
					// new canonical rows land via migration.
					modelQualityWorker.SetDiscovery(modelquality.NewCanonicalCatalogDiscovery(dbConn.Pool()))
				}
				modelQualityWorker.Start(context.Background(), mqConfig)
				slog.Info("CHECKPOINT: model_quality_worker started",
					"data_dir", mqDataDir,
					"base_url", mqBaseURL,
					"use_dedicated_key", useDedicatedKey,
					"interval_hours", mqIntervalHours,
					"alert_threshold", mqAlertThreshold,
					"timeout_seconds", mqTimeoutSec,
					"use_lite", mqUseLite,
					"per_node", mqEnablePerNode)

				// 2026-10-29: 模型可信度（防掺水）扫描 worker。
				//
				// ★ 与 model_quality_worker 的关系：两者互补不重叠 ——
				//   model_quality_worker 跑 MMLU 题库 ⇒「这个模型答对多少题」（质量）；
				//   model_credibility_worker 发一次标定请求 + 复用上面的实测 ⇒
				//   「这个供应商给的是不是它声称的那个模型」（身份）。
				// ⇒ 后者依赖前者的产出（model_iq_runs 的准确率）：前者没跑过时，
				//   能力维度记为「未测量」，判定只靠身份与指纹两把尺。
				//
				// ★ 需要解密 key（直连上游发标定请求）⇒ keyring / fernetKey 至少
				//   有一个可用，否则 worker 不启动（admin API 仍可读已落库的判定）。
				// ★ 默认关。worker 启动后会对每个活跃节点直连上游发真实请求，
				// 消耗 token、打到供应商限流。必须显式打开，不能靠零值当「开」。
				mcEnabled := false
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_credibility.enabled", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelCredibility/enabled", raw, &mcEnabled)
				}
				// 扫描面：featured（默认，routing_policy.featured_models）| all。
				mcScope := modelcredibility.ScopeFeatured
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_credibility.scope", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelCredibility/scope", raw, &mcScope)
				}
				mcIntervalHours := 6
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_credibility.interval_hours", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelCredibility/interval_hours", raw, &mcIntervalHours)
				}
				if mcIntervalHours < 1 {
					mcIntervalHours = 6
				}
				mcProbeTimeoutSec := 60
				if raw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "model_credibility.probe_timeout_seconds", ""); len(raw) > 0 {
					jsoncol.Decode("gateway.modelCredibility/probe_timeout_seconds", raw, &mcProbeTimeoutSec)
				}
				if mcProbeTimeoutSec < 10 {
					mcProbeTimeoutSec = 60
				}
				// ★ worker 常驻创建（只要 db + 解密 key 可用），`enabled` 只控制
				// **定时循环**是否启动。手动单点检测（POST /trigger）不依赖
				// enabled —— 2026-10-30 211 实测教训：把 worker 创建绑在
				// enabled 上，运维点「立即检测」会 503（worker not configured），
				// 而 admin API 是实时验证扫描链路的唯一通道。
				if keyring != nil || len(fernetKey) == 32 {
					mcCfg := bg.DefaultModelCredibilityWorkerConfig()
					mcCfg.Enabled = mcEnabled
					mcCfg.Interval = time.Duration(mcIntervalHours) * time.Hour
					mcCfg.ProbeTimeout = time.Duration(mcProbeTimeoutSec) * time.Second
					mcCfg.Scope = mcScope
					modelCredibilityWorker = bg.NewModelCredibilityWorker(dbConn.Pool(), keyring, fernetKey, mcCfg)
					modelCredibilityWorker.Start(context.Background())
					if mcEnabled {
						slog.Info("CHECKPOINT: model_credibility_worker started",
							"interval_hours", mcIntervalHours,
							"probe_timeout_seconds", mcProbeTimeoutSec,
							"scope", mcScope)
					} else {
						// 定时关，但手动 trigger/scan 仍可用（admin backend 已注入）。
						slog.Info("model_credibility_worker: scheduled scan disabled by settings; manual trigger still available")
					}
				} else {
					slog.Warn("model_credibility_worker: keyring/fernet key unavailable, not created")
				}
			}
		}

		slog.Info("CHECKPOINT: before NewStickyCleaner")
		stickyCleaner = bg.NewStickyCleaner(dbConn.Pool())
		slog.Info("CHECKPOINT: before stickyCleaner.Start")
		stickyCleaner.Start(context.Background())
		slog.Info("CHECKPOINT: after stickyCleaner.Start")

		// Partition manager: auto-creates monthly _request_logs partitions
		// and archives 2+ months old data to columnar storage.
		// 2026-06-26: Added per storage-optimization plan.
		// 2026-10-06: LLM_GATEWAY_PARTITION_MANAGER_ENABLED=false 可关闭本节点
		// 的 promote/analyze（审计 §10.51/§10.52：154 与 245 连同一个库时
		// 两个实例对同一批 hot 表各跑一遍全量 44 表 ANALYZE）。默认不变。
		if partitionManagerEnabledFromEnv() {
			slog.Info("CHECKPOINT: before NewPartitionManager")
			partitionManager = bg.NewPartitionManager(dbConn.Pool(), 24*time.Hour)
			slog.Info("CHECKPOINT: before partitionManager.Start")
			partitionManager.Start(context.Background())
			slog.Info("CHECKPOINT: after partitionManager.Start")
		} else {
			slog.Info("partition_manager disabled on this node by env; " +
				"promote/analyze 由其他节点负责")
		}

		// Wave 3 B8 (2026-09-22): internal ledger reconciliation —
		// balance_after chain integrity plus request-log credit charges vs
		// credit_ledger consume deductions; differences land in
		// maas_reconciliation_findings with a warning log + metric.
		ledgerReconciler := bg.NewLedgerReconciler(dbConn.Pool())
		ledgerReconciler.Start(context.Background())
		slog.Info("CHECKPOINT: after ledgerReconciler.Start")

		// 2026-08-30 审计修复 P1-7: VACUUM worker for _request_logs_bodies
		// Runs VACUUM FULL weekly (default: Sunday 2am) to reclaim TOAST space.
		vacuumWorker := bg.NewVacuumWorker(dbConn.Pool())
		// Allow environment override for testing or custom schedules
		if intervalHours := os.Getenv("LLM_GATEWAY_VACUUM_INTERVAL_HOURS"); intervalHours != "" {
			if h, err := strconv.Atoi(intervalHours); err == nil && h > 0 {
				vacuumWorker.SetInterval(time.Duration(h) * time.Hour)
				slog.Info("vacuum worker: interval overridden by env", "hours", h)
			} else {
				slog.Warn("vacuum worker: invalid LLM_GATEWAY_VACUUM_INTERVAL_HOURS, using default 168",
					"value", intervalHours, "default_hours", 168)
			}
		}
		if executeHour := os.Getenv("LLM_GATEWAY_VACUUM_HOUR"); executeHour != "" {
			if h, err := strconv.Atoi(executeHour); err == nil && h >= 0 && h <= 23 {
				vacuumWorker.SetExecuteHour(h)
				slog.Info("vacuum worker: execute hour overridden by env", "hour", h)
			} else {
				slog.Warn("vacuum worker: invalid LLM_GATEWAY_VACUUM_HOUR, using default 2",
					"value", executeHour, "default_hour", 2)
			}
		}
		vacuumWorker.Start(context.Background())
		defer vacuumWorker.Stop()
		slog.Info("vacuum worker started", "default_schedule", "weekly Sunday 2am")

		// 2026-08-07 OmniFree: free quota reset/cleanup background workers. 只有
		// OMNIFREE_ENABLED=true 且 dbConn 可用时才启动; 与 chatHandler.SetOmniFree
		// 协同工作 (records/校正 free_resource 配额窗口).
		if dbConn != nil && dbConn.Enabled() && os.Getenv("OMNIFREE_ENABLED") == "true" {
			stdlibDB := dbConn.Stdlib()
			if stdlibDB != nil {
				quotaResetWorker := freequotareset.NewWorker(stdlibDB, 5*time.Minute)
				quotaResetCtx, quotaResetCancel := context.WithCancel(context.Background())
				go quotaResetWorker.Run(quotaResetCtx)
				defer quotaResetCancel()
				slog.Info("omnifree: free quota reset worker started (5m interval)")

				quotaCleanupWorker := freequotacleanup.NewWorker(stdlibDB, 24*time.Hour)
				quotaCleanupCtx, quotaCleanupCancel := context.WithCancel(context.Background())
				go quotaCleanupWorker.Run(quotaCleanupCtx)
				defer quotaCleanupCancel()
				slog.Info("omnifree: free quota cleanup worker started (24h interval)")
			}
		}

		envelopeCleaner = bg.NewEnvelopeCleaner(dbConn.Pool())

		// settings-management: 7-day audit retention worker (Q6: C).
		slog.Info("CHECKPOINT: before NewSettingsAuditCleaner")
		settingsAuditCleaner := bg.NewSettingsAuditCleaner(dbConn.Pool())
		slog.Info("CHECKPOINT: before settingsAuditCleaner.Start")
		settingsAuditCleaner.Start(context.Background())
		slog.Info("CHECKPOINT: after settingsAuditCleaner.Start")
		envelopeCleaner.Start(context.Background())
		slog.Info("CHECKPOINT: after envelopeCleaner.Start")
		// 2026-07-05: wire the telemetry ingest worker so HTTP
		// /api/telemetry/request-log (and friends) actually persist
		// rows. Without this, the request handler queues into a
		// channel that no consumer ever drains.
		admin.StartIngester(dbConn.Pool())
		admin.SetIngesterRedisClient(fpSlotRedis)
		// 2026-10-17：预热 /storage 与 /storage/tables 的两份快照。
		// stale-while-revalidate（1233e7931）消掉了"每 30s 破一次 2 秒"，
		// 但进程启动后的**第一个**请求仍无快照可读、仍要同步付全额聚合，
		// 实测 /storage/tables 首调 2.82s 仍超任务规定的 2 秒门槛。
		// 启动后台先采好，首调即退化为纯读。失败只记 warning，
		// 请求路径自己会同步采集兜底，不会 500。
		if adminHandler != nil {
			adminHandler.PrewarmStorageSnapshots(context.Background())
		}
		// 2026-10-01 F5：admin HTTP ingest（/api/telemetry/request-log）是
		// _request_logs_bodies_hot 的第三落库点（方案 §3-H3 只点了 telemetry
		// client 与 session v2），补接热区请求侧镜像。闭包与前两处同源
		// （storageRt.bodyMirrorFn()，full 热区装配时才非 nil）；lite 模式 /
		// 热区关闭 / request_mirror=false 时为 nil，ingester 保持纯落库。
		if mirrorFn := storageRt.bodyMirrorFn(); mirrorFn != nil {
			admin.SetIngesterBodyMirror(mirrorFn)
			slog.Info("storage hotzone: admin ingest request body mirror wired (fire-and-forget, fail-open)")
		}
		defer admin.StopIngester()

		slog.Info("CHECKPOINT: after StartIngester")
		// 2026-06-27: 启动审批超时扫描 worker。approvalMgr 在前面
		// 已通过 adminHandler.SetApprovalManager 注入；这里直接构造 worker
		// 并把 mgr 复用过去。
		if approvalMgr != nil {
			// R50 审计 P2：timeout_action spec 声明 HotReload:true，改为每轮
			// sweep 重读。仅 auto_approve 放行；deny/escalate/空/未知值/
			// settings 未就绪一律 reject fail-safe。escalate 未实现，配置
			// 变化时显式 Warn 不静默；留痕只在配置值变化时打，避免 60s tick
			// 刷日志。
			lastConfiguredTimeoutAction := "\x00init"
			resolveSessionAuditTimeoutAction := func() sessionaudit.TimeoutAction {
				action := sessionaudit.TimeoutActionReject
				configured := ""
				if settings.Global != nil {
					if sp := settings.Global.Spec("session_audit.timeout_action"); sp != nil {
						if raw, _, err := settings.Global.EffectiveValue(sp.Scope, "session_audit.timeout_action", ""); err == nil && len(raw) > 0 {
							var s string
							if json.Unmarshal(raw, &s) == nil {
								configured = s
							}
						}
					}
				}
				switch configured {
				case "auto_approve":
					action = sessionaudit.TimeoutActionApprove
				case "deny", "escalate", "":
				default:
					configured = "unknown:" + configured
				}
				if configured != lastConfiguredTimeoutAction {
					switch configured {
					case "auto_approve":
						slog.Warn("session audit timeout action = auto_approve: expired approvals will be AUTO-APPROVED by the timeout sweep")
					case "escalate":
						slog.Warn("session audit timeout action = escalate: NOT IMPLEMENTED, acting as reject (fail-safe)")
					case "deny", "":
					default:
						slog.Warn("session_audit.timeout_action unknown value, keeping reject fail-safe", "value", configured)
					}
					slog.Info("session audit timeout action resolved", "configured", configured, "action", action.String())
					lastConfiguredTimeoutAction = configured
				}
				return action
			}
			approvalTimeoutWorker := bg.NewApprovalTimeoutWorker(approvalMgr).WithActionResolver(resolveSessionAuditTimeoutAction)
			approvalTimeoutWorker.Start(context.Background())
			defer approvalTimeoutWorker.Stop()
			slog.Info("approval timeout worker started")
		}

		// 2026-09-06: 启动 AUTO 路由特征统计 worker (P2.3)。
		// 每小时计算结构化特征分布和去重率，用于监控 ML 训练数据质量。
		// 隐私保证：只访问结构化特征列，不查询 prompt/messages/response。
		featureStatsWorker := bg.NewFeatureStatsWorker(dbConn.Pool(), 1*time.Hour)
		featureStatsWorker.Start(context.Background())
		defer featureStatsWorker.Stop()
		slog.Info("feature stats worker started", "interval", "1h")

		if !bgDataPlaneOnly {
			taxonomySync = bg.NewTaxonomySync(dbConn.Pool(), "")
			taxonomySync.Start(context.Background())
		} else {
			slog.Info("taxonomy sync skipped (bg_mode=data-plane)")
		}

		// Peak concurrency tracking — runs in both full and data-plane
		// modes because it only needs read access to credentials.
		peakCollector = bg.NewConcurrencyPeakCollector(dbConn.Pool())
		peakCollector.Start(context.Background())

		// 2026-06-23 Phase 3 (P2): candidate_failure_monitor. Reads
		// candidate_failure_logs every minute, fires debounced alerts on
		// sustained failure patterns, and auto-cools credentials whose
		// recent failure ratio exceeds the configured threshold. Background
		// best-effort; failures here never affect request hot path.
		candidateFailureMonitor = bg.NewCandidateFailureMonitor(dbConn.Pool())
		candidateFailureMonitor.Start(context.Background())
		slog.Info("candidate_failure_monitor wired into main")

		// Health tracking workers (2026-06-22): sliding window aggregation,
		// auto-scaleup, and auto-recovery. Run in both modes.
		if fpSlotRedis != nil {
			callHistoryAggregator = bg.NewCallHistoryAggregator(fpSlotRedis, dbConn.Pool(), 1*time.Minute)
			// R36 (2026-09-17 audit, R34 遗留#4): single-writer election —
			// instance-local watermarks + replace ON CONFLICT make dual
			// instances clobber each other's buckets (see aggregator doc).
			callHistoryAggregator.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
			callHistoryAggregator.Start(context.Background())

			slog.Info("CHECKPOINT: before healthAutoRecover")
			healthAutoRecover = bg.NewHealthAutoRecover(dbConn.Pool(), 1*time.Minute)
			// 2026-08-17 P0 fix: ops can shrink this to 30s during a flapping
			// provider window without recompiling. Default 60s preserved.
			if intervalSec := strings.TrimSpace(os.Getenv("LLM_GATEWAY_AUTO_RECOVER_INTERVAL_SECONDS")); intervalSec != "" {
				if v, err := strconv.Atoi(intervalSec); err == nil && v >= 0 {
					healthAutoRecover.SetTickInterval(time.Duration(v) * time.Second)
					slog.Info("healthAutoRecover: tick interval overridden by env", "seconds", v)
				} else {
					slog.Warn("healthAutoRecover: invalid LLM_GATEWAY_AUTO_RECOVER_INTERVAL_SECONDS, using default",
						"value", intervalSec)
				}
			}
			healthAutoRecover.Start(context.Background())
			slog.Info("CHECKPOINT: after healthAutoRecover.Start")

			// Wire the Redis availability reader so admin /api/admin/probe/cache-state
			// can serve cache-only views without touching PostgreSQL.
			if modelAvailabilityReader == nil {
				modelAvailabilityReader = bg.NewModelAvailabilityReader(fpSlotRedis)
			}

			// Periodic DB→Redis backfill so the cache recovers after Redis
			// flush / cold deploy. The on-demand trigger lives in
			// /api/admin/probe/cache-rebuild.
			if dbConn != nil && dbConn.Enabled() {
				modelAvailabilityBackfill = bg.NewAvailabilityCacheBackfill(
					dbConn.Pool(),
					modelAvailabilityCache,
					modelAvailabilityReader,
					bg.AvailabilityCacheBackfillConfig{},
				)
				if modelAvailabilityBackfill != nil {
					modelAvailabilityBackfill.Start(context.Background())
					defer modelAvailabilityBackfill.Stop()
				}
			}

			// Periodic SCAN-based key counter so the
			// llmgw_availability_keys_count gauge stays accurate even
			// after Redis failover or operator-initiated FLUSHDB.
			if fpSlotRedis != nil {
				modelAvailabilityKeyCounter = bg.NewAvailabilityKeyCounter(
					fpSlotRedis,
					5*time.Minute,
				)
				if modelAvailabilityKeyCounter != nil {
					modelAvailabilityKeyCounter.Start(context.Background())
					defer modelAvailabilityKeyCounter.Stop()
				}
			}
		}

		// Dashboard board cache: Redis online read path for /api/admin/dashboard/board.
		// Must run in both full and data-plane modes (245 uses bgDataPlaneOnly=true).
		if fpSlotRedis != nil && adminHandler != nil {
			statsBoardCache = boardcache.New(fpSlotRedis)
			statsBoardCache.SetBaselineBuilder(adminHandler.BuildBoardBaseline)
			statsBoardCache.Start(context.Background())
			adminHandler.SetBoardCache(statsBoardCache)
			if telemetryClient.Enabled() {
				telemetryClient.AddOnRequestLogPersisted(statsBoardCache.Record)
				slog.Info("boardcache wired (telemetry onPersisted)")
			}
			slog.Info("boardcache service started")

			// 2026-07-25: Body size tracker for real-time dashboard stats
			bodyTracker := stats.NewBodySizeTracker(fpSlotRedis, slog.Default())
			adminHandler.SetBodySizeTracker(bodyTracker)
			if telemetryClient.Enabled() {
				telemetryClient.AddOnRequestLogPersisted(bodyTracker.Record)
				slog.Info("body size tracker wired (telemetry onPersisted)")
			}
		}
		if dbConn.Pool() != nil && telemetryClient.Enabled() {
			statsEventWriter = stats.NewEventWriter(dbConn.Pool(), 4096)
			if ready, err := stats.InboxConsumerSchemaReady(context.Background(), dbConn.Pool()); err != nil {
				slog.Warn("stats inbox consumer schema check failed; retaining synchronous projection", "error", err)
			} else if ready && os.Getenv("LLM_GATEWAY_STATS_INBOX_CONSUMER") == "1" {
				statsEventWriter.SetAsyncProjection(true)
				statsInboxConsumer = stats.NewInboxConsumer(dbConn.Pool(), stats.InboxConfig{})
				statsInboxConsumer.Start(context.Background())
				slog.Info("stats inbox consumer started")
			} else if ready {
				slog.Info("stats inbox consumer schema ready; retaining synchronous projection until LLM_GATEWAY_STATS_INBOX_CONSUMER=1")
			} else {
				slog.Warn("stats inbox consumer schema unavailable; retaining synchronous projection")
			}
			statsEventWriter.Start(context.Background())
			telemetryClient.AddOnRequestLogPersisted(statsEventWriter.Record)
			statsDailyMonthlyRollup = stats.NewDailyMonthlyRollup(dbConn.Pool(), time.Hour)
			statsDailyMonthlyRollup.Start(context.Background())

			// Start reconciliation worker to compare usage_facts with projections
			statsReconciliationWorker = stats.NewReconciliationWorker(dbConn.Pool(), 6*time.Hour)
			statsReconciliationWorker.Start(context.Background())

			slog.Info("stats event writer started", "queue_size", 4096)
		}

		if dbConn.Pool() != nil && fpSlotRedis != nil && adminHandler != nil {
			blSvc := ipblocklist.NewService(dbConn.Pool(), fpSlotRedis)

			if err := blSvc.Warmup(context.Background()); err != nil {
				slog.Warn("ip blocklist warmup failed", "error", err)
			}
			adminHandler.SetIPBlocklist(blSvc)
			slog.Info("ip blocklist admin wired")
		}

		// 物理车道开启时启动期校验探测族表存在，避免 PersistTurn 全失败却
		// 只打一条 error、下游 hooks 静默不发（12h 审计 §六 P1-3）。
		//
		// ★ 2026-11-02：本检查**必须在 !bgDataPlaneOnly 闸门之外**。
		//   探测分流写路径（telemetry → probelane.PersistTurn）由
		//   telemetryClient.SetDB(dbConn.Pool()) 决定是否可达，而那处
		//   **只看 dbConn**，不看 bgDataPlaneOnly ⇒ 245 这类
		//   data-plane-only 实例同样会走探测写路径（见 cmd/gateway/
		//   probelane_boot_check_wiring_guard_test.go）。
		//   若把检查留在 full-only 闸门内：245 开了 flag 又缺迁移 928 时，
		//   PersistTurn 每条探测都失败、只留一条 error 日志、下游 hooks 静默
		//   —— 正是本检查要防的那种静默失败面。
		if dbConn.Pool() != nil {
			if err := probelane.AssertWithQueryRow(context.Background(), func(ctx context.Context, sql string, args ...any) probelane.DBRow {
				return dbConn.Pool().QueryRow(ctx, sql, args...)
			}); err != nil {
				slog.Error("probelane lane table check failed", "error", err)
				// fail-loud but do not abort boot: flag may be set ahead of a
				// rolling migration; operators still see ERROR and can fix.
			}
		}

		// Weekly rollup + auto-tune suggester require writes to
		// credentials/audit; only run in "full" mode.
		slog.Info("CHECKPOINT: before bgDataPlaneOnly check for weekly/auto-tune", "bgDataPlaneOnly", bgDataPlaneOnly)
		if !bgDataPlaneOnly {
			slog.Info("CHECKPOINT: inside auto-tune block")
			weeklyPeakRollup = bg.NewWeeklyPeakRollup(dbConn.Pool())
			weeklyPeakRollup.Start(context.Background())

			// The database rollup is the sole writer for request_stats_minute.
			// The former onPersisted accumulator used additive upserts in
			// parallel with the scanner, which made a retry double-count a
			// bucket. Keep the type available for a future event projection,
			// but do not wire it into the live request path.
			//
			// ★ 2026-11-02：探测分钟表的生产写入者是
			// bg.StatsMinuteRollup（stats_minute_probe_rollup.go），不是
			// domains/stats.MinuteAccumulator（后者全仓无 New* 调用方）。
			statsMinuteRollup = bg.NewStatsMinuteRollup(dbConn.Pool())
			statsMinuteRollup.Start(context.Background())
			// 定稿 M2-T3：每日评分 job（C1/C2/C3 双币落 supplier_market_position，
			// 默认 03:10 本地时 —— 同步 cron 02:30 之后；bg/market_scoring.go）。
			marketScoringWorker = bg.NewMarketScoringWorker(dbConn.Pool())
			marketScoringWorker.Start(context.Background())
			// 探测排除的历史回填（superAdmin 端点）：
			// POST /api/admin/dashboard/rollup/rebuild
			// 游标只前进，已聚合的分钟不会被重算，存量脏数据只能靠它修正。
			if adminHandler != nil {
				adminHandler.SetStatsMinuteRebuilder(statsMinuteRollup)
			}

			slog.Info("CHECKPOINT: after weeklyPeakRollup.Start")
			slotSuggester = bg.NewSlotSuggester(dbConn.Pool())
			slotSuggester.Start(context.Background())

			slog.Info("CHECKPOINT: after slotSuggester.Start")
			// Concurrency auto-scaleup (2026-06-22): increases limit for healthy high-load credentials
			concurrencyAutoScaleUp = bg.NewConcurrencyAutoScaleUp(dbConn.Pool(), 1*time.Hour)
			concurrencyAutoScaleUp.Start(context.Background())

			slog.Info("CHECKPOINT: after concurrencyAutoScaleUp.Start, before NewIndex")
			// 2026-09-14 O5 fix: everything from InitFeatureFlags down to the
			// auto-route feedback loop is REQUEST-PATH infrastructure (it is
			// what makes model="auto" resolve at all), not background write
			// load. It previously lived inside this !bgDataPlaneOnly block, so
			// a permanent data-plane instance (LLM_GATEWAY_BG_MODE=data-plane,
			// e.g. the 245 canary) never wired a decider; maybeResolveAuto then
			// took the decider==nil branch and rewrote model="auto" to the
			// autoFallbackModel() default ("claude-sonnet-4.5", credentials
			// dead) — every auto request 503 no_candidate. Split the block:
			// the write-heavy rollup/suggest workers stay full-mode-only
			// (reopened below), the decision engine runs in BOTH modes.
		}
		{
			autoroute.InitFeatureFlags()
			autoIdx := autoroute.NewIndex()

			autoIdx.SetPool(dbConn.Pool())

			slog.Info("CHECKPOINT: before tuningStore.Reload")
			// v2.1: TuningStore provides dynamic keyword/threshold/weight
			// overrides from the tuning_params table. Reloaded on a 5-min
			// ticker aligned with auto_index_refresher. Falls back to
			// compiled defaults when the DB is empty (already seeded in
			// db.ensureTuningParamsSchema).
			tuningStore := autoroute.NewTuningStore(dbConn.Pool())
			if err := tuningStore.Reload(context.Background()); err != nil {
				slog.Warn("tuning_store initial reload failed, using defaults", "error", err)
			}
			slog.Info("CHECKPOINT: after tuningStore.Reload")
			tuningRefresher := bg.NewTuningStoreRefresher(tuningStore, dbConn.Pool())
			tuningRefresher.Start(context.Background())

			classifier := autoroute.NewHeuristicClassifierWithTuning(
				autoroute.DefaultHeuristicThresholds(),
				autoroute.DefaultKeywords(),
				tuningStore,
			)
			decider := autoroute.NewDecider(
				classifier,
				// v2.1: LLM fallback classifier. Default uses
				// DisabledCaller (no LLM call performed). Production
				// can swap in a real LLM endpoint via env var
				// LLMGatewayAutoLLMEndpoint; the wrapper is here
				// so the dependency-graph and metrics are wired
				// before the first low-confidence heuristic result.
				// 2026-09-18: LLM_GATEWAY_JEV_CLASSIFIER=1 +
				// TYPESAFE_API_KEY swaps the slot to the TypeSafe Jev
				// choice classifier (default OFF, same fail-open
				// contract) — see buildAutoFallbackClassifier.
				buildAutoFallbackClassifier(),
				autoIdx,
				// v2.0.3 audit fix #14: switch from in-memory
				// (process-local) sticky to DB-backed (cluster-wide).
				autoroute.NewDBProfileStore(dbConn.Pool()),
			)
			if fpSlotRedis != nil {
				ic := autoroute.NewRedisSessionIntentCache(fpSlotRedis, 10*time.Minute)
				// URSM v2 双写过渡: 注入 IntentStore (Task 3)。
				// intentStore 在 redis 不可用时为 nil, SetRedisStore 退化为纯内存。
				ic.SetRedisStore(intentStore)
				decider.SetIntentCache(ic)
			} else {
				decider.SetIntentCache(nil)
			}
			// v2.1: Decider reads the LLM-fallback threshold from
			// tuningStore dynamically (atomic.Pointer load, no lock).
			decider.SetTuningStore(tuningStore)
			if flags := autoroute.GetFeatureFlags(); flags != nil && flags.AutoEmbeddingRoute {
				analysisBaseURL := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ANALYSIS_BASE_URL"))
				if analysisBaseURL == "" {
					analysisBaseURL = strings.TrimSpace(os.Getenv("LLM_ANALYSIS_BASE_URL"))
				}
				analysisAPIKey := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ANALYSIS_API_KEY"))
				if analysisAPIKey == "" {
					analysisAPIKey = strings.TrimSpace(os.Getenv("LLM_ANALYSIS_API_KEY"))
				}
				analysisModel := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EMBEDDING_MODEL"))
				if analysisModel == "" {
					analysisModel = strings.TrimSpace(os.Getenv("LLM_GATEWAY_SA_MODEL_EMBEDDING"))
				}
				if analysisModel == "" || analysisModel == "auto" {
					analysisModel = analysis.NewLLMStageConfig(nil).ModelFor(analysis.StageEmbedding)
				}
				if analysisModel == "" || analysisModel == "auto" {
					analysisModel = "text-embedding-3-small"
				}
				allowInsecureLocal := os.Getenv("LLM_GATEWAY_ANALYSIS_ALLOW_INSECURE_LOCAL") == "true"
				// 2026-12-03: embedding 维度从硬编码 1024 改为 LLM_GATEWAY_EMBEDDING_DIM 可配。
				// 背景：DB 列是 vector(1024)（task_type_centroids.centroid），而
				// validateVector 会按构造时传入的 dim 校验 embedding 返回长度 ——
				// 硬编码 1024 意味着「换 8b(4096 维) 等高维模型」时向量永远校验失败、
				// 分类器静默降级 lowConfidence，且没有任何 env 出口能修。
				// 未配置时仍取 1024（与建库 DDL 一致，行为字节不变）。
				// 注意：改这个值不改 DB 列 ⇒ 新旧向量无法共存，需要先 ALTER
				// vector 列 + 全量重嵌（见 autoroute/embedding_classifier.go 的
				// task_type_centroids 读写）。
				embeddingDim := 1024
				if rawDim := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EMBEDDING_DIM")); rawDim != "" {
					parsedDim, convErr := strconv.Atoi(rawDim)
					if convErr != nil || parsedDim <= 0 {
						slog.Warn("autoroute: invalid LLM_GATEWAY_EMBEDDING_DIM, falling back to 1024", "value", rawDim)
					} else {
						embeddingDim = parsedDim
					}
				}
				if analysisBaseURL == "" || analysisAPIKey == "" {
					slog.Warn("autoroute: embedding shadow disabled, analysis client is not configured")
				} else if validatedURL, validateErr := validateAnalysisEndpoint(analysisBaseURL, allowInsecureLocal); validateErr != nil {
					slog.Warn("autoroute: embedding shadow disabled, analysis endpoint rejected", "error", validateErr)
				} else {
					oc := analysis.NewOpenAIClientWithNetworkPolicy(validatedURL, analysisAPIKey, 10*time.Second, allowInsecureLocal)
					embedClf := autoroute.NewEmbeddingClassifier(dbConn.Pool(), &embedAdapter{oc: oc, model: analysisModel}, analysisModel, embeddingDim)
					decider.SetShadowClassifier(embedClf)
					decider.SetShadowSampleRate(0.01)
					slog.Info("autoroute: embedding shadow enabled", "sample_rate", 0.01, "model", analysisModel, "dim", embeddingDim, "base_url", validatedURL)
				}
			}
			// v2.1: Score() also reads profile weights from tuningStore.
			autoroute.SetTuningStore(tuningStore)
			// taskprofile (2026-09-18): load the profile overlay file once —
			// admin task-profile API + optimizer correction blend share the
			// registry. Independent of ROUTING_OPT_ENABLED, but still nested
			// in the dbConn-enabled + !IsCredRecoveryDisabled() block above
			// (R43 注释纠偏：设 LLM_GATEWAY_CRED_RECOVERY_DISABLED=true 会
			// 连带关闭 overlay 加载与 task-profile 装配——既有结构，注释
			// 如实记录，不另开门控)。
			initTaskProfile()
			// P2.2: routing optimization plugin (nil unless ROUTING_OPT_ENABLED=true;
			// nil keeps routing byte-identical to the pre-P2.2 baseline).
			// fpSlotRedis（line ~800 函数级声明，此处的赋值早已顺序完成）供
			// Track A 亲和力缓存复用同一 Redis 连接；nil 时缓存自动降级直查 DB。
			if opt := buildRoutingOptimizer(dbConn.Pool(), fpSlotRedis); opt != nil {
				decider.SetOptimizer(opt)
				routingOptimizerForShutdown = opt
				// P2.2 §2.4: roll routing_feedback_log into the 5-minute
				// metrics table. Only meaningful when feedback is written,
				// hence gated on the optimizer being enabled rather than a
				// separate flag.
				// R31 pattern alignment: token-bucket leader election so a
				// blue-green pair does not double-run every sweep (correctness
				// stays on the advisory lock; this only saves the follower's
				// wasted scan). Without Redis both instances sweep as before.
				metricsAggregator := bg.NewRoutingMetricsAggregator(dbConn.Pool())
				metricsAggregator.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
				metricsAggregator.Start(context.Background())
				defer metricsAggregator.Stop()
			}
			chatHandler.SetAutoRoute(decider)
			if routingExec != nil {
				routingExec.SetDispatchModelRecommender(decider)
			}
			// /v1/embeddings model=auto resolution (22 章 §22.2).
			// Shares the same index as chat; AutoOnEmbeddings flag gates it.
			// NOTE: embeddingsHandler may be nil if auth is disabled.
			if embeddingsHandler != nil {
				embeddingsHandler.SetAutoIndex(autoIdx)
			}

			// ── Goal-mode auto control (2026-07-06) ───────────────────────
			// Wire the goal/audit response interceptors. Safe-by-default:
			// disabled unless LLM_GATEWAY_GOAL_ENABLED / goal.enabled is set,
			// and the whole chain is a no-op until SetResponseInterceptor is
			// called. Runs after autoroute so the audit follow-up can reuse
			// the autoroute model selection. The goal stores use database/sql,
			// so bridge the app's pgxpool via dbConn.Stdlib().
			initGoalControl(dbConn.Stdlib(), chatHandler)

			// ── SmartSaniGuard (2026-08-07) ─────────────────────────
			// 输入脱敏 + 占位符还原（仅依赖 Redis）。必须放在 initGoalControl
			// 之后调用：append 模式需要现有 chain 已注册到 chatHandler。
			// 2026-09-14 O5 拆分后 initGoalControl 在 data-plane 模式同样
			// 执行（自身受 LLM_GATEWAY_GOAL_ENABLED 门控，默认 no-op），
			// SmartSaniGuard 只依赖 Redis，两模式可用。
			// 706：db 句柄额外接 session_censors 审计双写（best-effort）。
			var redisForGuard *redis.Client
			if redisClientForCache != nil {
				redisForGuard = redisClientForCache.Client()
			}
			sanitizePatternDetector = installSmartSaniGuard(chatHandler, imagesGenerationsHandler, videosGenerationsHandler, redisForGuard, dbConn.Stdlib())

			autoIndexRefresher = bg.NewAutoIndexRefresher(dbConn.Pool(), autoIdx)
			autoIndexRefresher.Start(context.Background())

			// 迁移 963（2026-11-13 24h 审计轮路径③）：凭据请求数预物化。
			// monitor-summary 的 total_requests 读面在预物化表非空时走
			// O(1) 行取；首跑落地前（或刷新持续失败时）读面自动回落
			// 旧两臂实时计数（行为与 963 之前一致）。首跑异步，不阻塞 boot。
			credRollupRefresher = bg.NewCredentialRollupRefresher(dbConn.Pool())
			credRollupRefresher.Start(context.Background())

			// v2.0.1: realtime listener for sub-second index refresh
			// (PG LISTEN/NOTIFY trigger on credential_model_bindings /
			// credentials / api_keys / model_offers).
			autoRouteListener = bg.NewAutoRouteRealtimeListener(dbConn.Pool(), autoIndexRefresher)
			autoRouteListener.Start(context.Background())

			// v2.1 (P7.5): TuningViewRefresher keeps the materialised
			// views (tuning_signals_5m + daily) up to date.
			//
			// 2026-10-20（R51 96h 轮）：接上 Redis 令牌桶做**跨实例
			// leader 选举**。此前本 worker 无任何协调且 ticker 是进程
			// 启动相位 ⇒ 两个实例各刷各的，实测 24.4 次/小时（名义 12）。
			// 详见 bg/tuning_view_refresher.go 文件头的实测数据与根因。
			// 未配置 Redis 时 distlock.NewRedisManager 仍返回 manager，
			// 但 Enabled() 为 false ⇒ 自动退到 Postgres advisory lock。
			tuningViewRefresher := bg.NewTuningViewRefresher(dbConn.Pool())
			tuningViewRefresher.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
			tuningViewRefresher.Start(context.Background())
			defer func() {
				tuningViewRefresher.Stop()
			}()

			// v2.1 (P7.7): OverrideStoreRefresher keeps the
			// routing_overrides snapshot up to date so admin
			// POST/PATCH/DELETE operations take effect within
			// 1 min on the hot path. 1-min cadence (vs 5-min
			// for tuning signals) because overrides are
			// operational levers, not analytical.
			overrideStore := autoroute.NewOverrideStore(dbConn.Pool())
			if err := overrideStore.Reload(context.Background()); err != nil {
				slog.Warn("override store initial reload failed", "error", err)
			}
			overrideRefresher := bg.NewOverrideStoreRefresher(dbConn.Pool(), overrideStore)
			overrideRefresher.Start(context.Background())
			defer func() {
				overrideRefresher.Stop()
			}()

			// 2026-07-02: 统一存储水位 worker。
			// 定期检查磁盘水位，超阈值时按策略自动清理附件和日志。
			// 受 storage.auto_cleanup_enabled 开关控制（默认关闭）。
			// 注入 attachmentStorage（而非目录字符串快照），worker 每次 sweep
			// 读 BaseDir() 以跟随运行时目录热切换（迁移）。
			var logDirForWorker string
			if lc := logging.ActiveConfig(); lc.File != "" {
				logDirForWorker = filepath.Dir(lc.File)
			}
			retentionCfgProvider := newStorageRetentionConfigProvider()
			retentionWorker := bg.NewStorageRetentionWorker(attachmentStorage, logDirForWorker, retentionCfgProvider)
			// §三#2（2026-09-30 三十七轮续）：附件删除前反查 request_attachments
			// 存活引用；nil 时 worker fail-closed 拒删附件。
			retentionWorker.RefChecker = bg.NewAttachmentRefChecker(dbConn.Pool())
			if ttl, _ := readIntSettingPublic("storage.attachment_ttl_days"); ttl > 0 {
				retentionWorker.AttachmentTTLDays = ttl
			} else {
				retentionWorker.AttachmentTTLDays = 30
			}
			if v, _ := readIntSettingPublic("log.delete_days"); v > 0 {
				retentionWorker.LogDeleteDays = v
			}
			retentionWorker.Start(context.Background())
			defer retentionWorker.Stop()
			// Wire the store into the Decider so ban/pin logic
			// runs on every decision.
			decider.SetOverrideStore(overrideStore)

			defaultRoutingStore := autoroute.NewDefaultRoutingStore(dbConn.Pool())
			if err := defaultRoutingStore.Reload(context.Background()); err != nil {
				slog.Warn("default routing store initial reload failed", "error", err)
			}
			defaultRoutingRefresher := bg.NewDefaultRoutingStoreRefresher(dbConn.Pool(), defaultRoutingStore)
			defaultRoutingRefresher.Start(context.Background())
			defer func() { defaultRoutingRefresher.Stop() }()
			decider.SetDefaultRoutingStore(defaultRoutingStore)

			// 2026-08-13: work_type_model_route store — bridges admin panel
			// task→model preferences into the V2 routing path. Without this,
			// work_type_model_route rows written by PUT /api/admin/work-types/:key/routes
			// have zero runtime effect (P0 audit finding).
			workTypeRouteStore := autoroute.NewWorkTypeRouteStore(dbConn.Pool())
			workTypeRouteRefresher := bg.NewWorkTypeRouteStoreRefresher(workTypeRouteStore)
			workTypeRouteRefresher.Start(context.Background())
			defer workTypeRouteRefresher.Stop()
			decider.SetWorkTypeRouteStore(workTypeRouteStore)

			// R48 (2026-09-20): role × kind LLM 偏好路由器（role_task_llm_mapping
			// 表 + 内存默认表）。灰度开关 AUTO_ROLE_ROUTING_ENABLED 默认关闭，
			// 装配不改变 flag-off 行为；refresher 让 admin 改表 1 分钟内生效。
			roleLLMRouter := autoroute.NewRoleLLMRouter(dbConn.Pool())
			roleLLMRouterRefresher := bg.NewRoleLLMRouterRefresher(roleLLMRouter)
			roleLLMRouterRefresher.Start(context.Background())
			defer func() { roleLLMRouterRefresher.Stop() }()
			decider.SetRoleLLMRouter(roleLLMRouter)
			// 2026-07-17 (audit H1): wire the apiKeyID -> tenantID resolver so
			// tenant-scoped default routing rows can actually match. Without
			// this, TenantResolver stays nil, tenantID is always empty, and every
			// tenant-level rule an operator configures silently never resolves
			// (Resolve falls back to platform-level rows). Best-effort: a
			// missing/disabled key resolves to an empty code (platform-level).
			decider.SetTenantResolver(func(apiKeyID int) string {
				if apiKeyID <= 0 {
					return ""
				}
				var tid string
				lookupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = dbConn.Pool().QueryRow(lookupCtx,
					`SELECT COALESCE(tenant_id, '') FROM api_keys WHERE id = $1`,
					apiKeyID).Scan(&tid)
				return tid
			})

			// ── Auto-route feedback loop (docs/AUTO_ROUTE_FEEDBACK_OPTIMIZATION.md) ──
			// AffinityStore is the 5th scoring dimension: a learned, per-(task,
			// profile, model) score that reorders candidates which already passed
			// the hard availability filter. It is additive — never revives a
			// banned/unavailable model — and defaults to shadow mode, where it is
			// computed and recorded but cannot change any routing decision.
			//
			// AUTO_AFFINITY_MODE: off | shadow (default) | on
			// AUTO_AFFINITY_EXPLORE_RATIO: 0..1 (default 0.10)
			affinityMode := autoroute.ParseAffinityMode(os.Getenv("AUTO_AFFINITY_MODE"))
			affinityExploreRatio := autoroute.AffinityDefaultExploreRatio
			if v := strings.TrimSpace(os.Getenv("AUTO_AFFINITY_EXPLORE_RATIO")); v != "" {
				if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 1 {
					affinityExploreRatio = f
				}
			}
			affinityStore := autoroute.NewAffinityStore(dbConn.Pool(), affinityMode, affinityExploreRatio)
			if affinityMode != autoroute.AffinityOff {
				if err := affinityStore.Reload(context.Background()); err != nil {
					slog.Warn("affinity store initial reload failed (will retry on schedule)", "error", err)
				}
				affinityRefresher := bg.NewAffinityStoreRefresher(affinityStore, 5*time.Minute)
				affinityRefresher.Start(context.Background())
				defer affinityRefresher.Stop()
			}
			// Reuse the same apiKeyID→tenantID resolver the Decider uses, so
			// tenant-scoped affinity rows resolve consistently with default routing.
			autoIdx.SetAffinityStore(affinityStore, decider.TenantResolver)
			slog.Info("auto-route affinity loop wired",
				"mode", affinityMode, "explore_ratio", affinityExploreRatio)

			// The async writers and settle/affinity workers run unconditionally
			// (even in shadow/off mode): recording selections and computing
			// rewards is what produces the data to validate before flipping to
			// `on`. They are no-ops without the tables; the tables come from
			// migration 478.
			telemetry.StartSelectionWriter()
			defer telemetry.StopSelectionWriter()

			settleWorker := bg.NewAutoRouteSettleWorker(dbConn.Pool())
			// R31 (audit 2026-09-16 §四#1): token-bucket leader election so a
			// blue-green pair does not double-run every sweep. Same
			// fpSlotRedis connection as the materialized-view refresher;
			// without Redis both instances sweep as before (sweeps are
			// idempotent).
			settleWorker.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
			settleWorker.Start(context.Background())
			defer settleWorker.Stop()

			affinityWorker := bg.NewAutoRouteAffinityWorker(dbConn.Pool())
			affinityWorker.SetDistLock(distlock.NewRedisManager(fpSlotRedis))
			affinityWorker.Start(context.Background())
			defer affinityWorker.Stop()
		}
		// Full-mode-only maintenance writers (DELETE batches / proposal
		// generation). O5 split: skipped on data-plane instances exactly as
		// before — the shared tables are trimmed by the full-mode instance.
		if !bgDataPlaneOnly {
			// v2.2 (P8.8): AuditTrimmer caps growth of the two
			// audit tables (routing_overrides_audit from P7.9
			// trigger, routing_audit_log from P7.9.1 app-level
			// log) at 90 days. Daily cadence; bounded
			// LIMIT 5000 per batch to avoid long locks.
			auditTrimmer := bg.NewAuditTrimmer(dbConn.Pool())
			auditTrimmer.Start(context.Background())
			defer func() {
				auditTrimmer.Stop()
			}()

			// Package 07: postpaid monthly bill issuer (previous calendar month).
			monthlyBillWorker := bg.NewMonthlyBillWorker(maas.NewService(dbConn.Pool()), 24*time.Hour).
				WithSharedThrottleDB(dbConn.Pool())
			monthlyBillWorker.Start(context.Background())
			defer monthlyBillWorker.Stop()

			handoffPendingTrimmer := bg.NewHandoffPendingTrimmer(dbConn.Pool())
			handoffPendingTrimmer.Start(context.Background())
			defer handoffPendingTrimmer.Stop()

			handoffTrimmer := bg.NewHandoffTrimmer(dbConn.Pool())
			handoffTrimmer.Start(context.Background())
			defer handoffTrimmer.Stop()

			// 2026-09-09 (审计 R3#1): OpslogTrimmer 的行删路径此前是死代码
			//(全仓无接线),加上 689 之前 columnar 分区 append-only,即使
			// 接线了 DELETE 也必败。689 转 heap 后行删可用,这里正式接线:
			// candidate_failure_logs 7d TTL(lifecycle.candidate_failure_logs_ttl_days)
			// + credential_probe_model_log 30d TTL,每日一轮。
			opslogTrimmer := bg.NewOpslogTrimmer(dbConn.Pool())
			opslogTrimmer.Start(context.Background())
			defer opslogTrimmer.Stop()

			// 2026-09-09 (审计 R3#4): session_summaries 归档行 TTL
			//(lifecycle.session_summaries_ttl_days,默认 90d)。
			// 471 起归档但从不删除,表无界增长;每日分批 DELETE
			// (单批 ≤5000),索引自迁移 690 idx_session_summaries_archived。
			sessionSummariesTrimmer := bg.NewSessionSummariesTrimmer(dbConn.Pool())
			sessionSummariesTrimmer.Start(context.Background())
			defer sessionSummariesTrimmer.Stop()

			// 2026-09-30 (R33 P-3): session_summaries.gw_project_id 存量
			// 分批回填（迁移 762 触发器负责增量写链）。批上限走 settings
			// lifecycle.session_project_backfill_batches（HotReload），
			// tick 10m；排空后批次为 0 自动转为空转轮询。
			sessionProjectBackfillWorker := bg.NewSessionProjectBackfillWorker(dbConn.Pool())
			sessionProjectBackfillWorker.Start(context.Background())
			defer sessionProjectBackfillWorker.Stop()

			// 2026-12-01（L267）：本地推理服务自动感知 worker ——
			// 周期扫描本机（本容器）可达的候选端点，认出跑着的是哪种本地
			// 推理运行时（ollama / llama.cpp / LM Studio / vLLM / MLX），
			// 把认出来的**幂等**注册成 kind='local' 供应商，并触发既有的
			// 模型发现管线 ⇒ 本地模型直接进供应商、可路由。
			//
			// ★ 为什么放在 bg 而不是 discovery：discovery 扫的是**已有供应商**
			//   的模型清单；「有没有供应商」这件事此前**没人管**。
			// ★ 加密用 admin handler 的同一把尺子（EncryptCredentialBytes），
			//   不另立一份加密实现。
			if settings.GetPlatformBool("local_service.autoscan_enabled", true) {
				var localEnc func([]byte) (string, error)
				if adminHandler != nil {
					localEnc = adminHandler.EncryptCredentialBytes
				}
				var localTrigger func(context.Context, int) error
				if discoverySvc != nil {
					localTrigger = func(ctx context.Context, providerID int) error {
						return discoverySvc.RunOnce(ctx, providerID)
					}
				}
				localServiceWorker := bg.NewLocalServiceWorker(dbConn.Pool(),
					bg.LocalServiceOptionsFromSettings(localEnc, localTrigger))
				localServiceWorker.Start(context.Background())
				defer localServiceWorker.Stop()
			}

			// v2.1: FeedbackAnalyzer — daily worker that generates
			// tuning_proposals from tuning_signals. Skipped in data-plane
			// mode to avoid write load on the secondary instance.
			feedbackAnalyzer := bg.NewFeedbackAnalyzer(dbConn.Pool())
			feedbackAnalyzer.Start(context.Background())
			if adminHandler != nil {
				adminHandler.SetFeedbackAnalyzer(feedbackAnalyzer)
			}

			// 2026-09-25 (对账报表落地轮): 每日对账报表聚合——昨日
			// usage_facts → report_snapshots 六 scope 快照，钟点走
			// settings reports.daily_rollup.hour（默认凌晨 02:00 UTC，
			// HotReload）。与 FeedbackAnalyzer 同处跳过 data-plane 模式。
			// R65 披露：本块还隐式继承外层 !IsCredRecoveryDisabled()
			// 门控——运维设 LLM_GATEWAY_CRED_RECOVERY_DISABLED=true 会
			// 连带停掉对账日报（gate-swap 系 2026-09-10 有意设计，非
			// 本 worker 引入）；如需解耦，把报表 worker 挪出该条件块。
			reportRollupWorker := bg.NewReportRollupWorker(dbConn.Pool())
			reportRollupWorker.Start(context.Background())
			defer reportRollupWorker.Stop()
			if adminHandler != nil {
				adminHandler.SetReportRollupWorker(reportRollupWorker)
			}
		}
		{
			// B (continued): request-path telemetry writers — per-instance
			// by design, every instance persists its own selections/signals.
			// v2.1: tuning_signals async writer. Wired with the same PG
			// pool the rest of the system uses; runs an independent
			// batching goroutine so _request_logs is unaffected.
			telemetry.Adapter.PoolExec = func(ctx context.Context, sql string, args ...any) (telemetry.PgxTag, error) {
				return dbConn.Pool().Exec(ctx, sql, args...)
			}
			telemetry.StartTuningWriter()
			defer telemetry.StopTuningWriter()

			// Wire LLM HTTP status counter indirection so the
			// HTTPLlmCaller (in autoroute) can emit status codes
			// without importing the telemetry package.
			autoroute.RecordLLMHTTPStatus = telemetry.RecordLLMHTTPStatus

			slog.Info("auto-route decider enabled (with realtime LISTEN/NOTIFY + tuning feedback loop)")
		}

		if adminHandler != nil {
			slog.Info("CHECKPOINT: before SetBackgroundServices")
			adminHandler.SetBackgroundServices(credCycler, credRecovery, envelopeCleaner, stickyCleaner, taxonomySync)
			slog.Info("CHECKPOINT: after SetBackgroundServices")
			adminHandler.SetProbeServices(credProbeV2, defaultProbePicker)
			slog.Info("CHECKPOINT: after SetProbeServices")
			if modelProbe != nil {
				adminHandler.SetModelProbeRunner(modelProbe)
			}
			slog.Info("CHECKPOINT: after SetModelProbeRunner")
			// 2026-06-30: wire state manager for /api/credentials/*/state
			// and /api/credentials/*/test endpoints.
			if stateManager != nil {
				adminHandler.SetStateManager(stateManager)
			}
			adminHandler.SetFpSlots(fpSlots)
			slog.Info("CHECKPOINT: after SetFpSlots")
			adminHandler.SetPeakCollector(peakCollector)
			slog.Info("CHECKPOINT: after SetPeakCollector")

			// 2026-08-17 B3-PR1: the V3.2 state-transition logger is retired;
			// its two event producers now write through the requestjourney
			// recorder, and its table-retention duty moved to the journey
			// retention worker (1h tick / 7d retention, same semantics).
			if dbConn != nil && dbConn.Enabled() {
				journeyRetentionWorker = requestjourney.NewRetentionWorker(dbConn.Pool())
				journeyRetentionWorker.Start()
				// 容量门禁整改（2026-09-05）：request_stage_events 与
				// request_state_transitions 同属请求链路观测数据，
				// 保留窗口默认同为 7 天（STAGE_EVENTS_RETENTION_DAYS 可调）。
				stageEventsRetentionWorker = gwtrace.NewStageEventsRetentionWorker(dbConn.Pool(), gwtrace.StageEventsRetentionConfigFromEnv())
				if !stageEventsRetentionWorker.Disabled() {
					stageEventsRetentionWorker.Start()
				}
			}

			// 2026-08-11: expose the on-demand node IQ test endpoint. Only wire
			// when the worker is running with a node source (per-node direct
			// testing enabled); otherwise the trigger endpoint 503s and the
			// read-only catalog/history/node-latest endpoints still work.
			if modelQualityWorker != nil {
				adminHandler.SetModelQualityBackend(modelQualityWorker)
			}
			// 2026-10-29: 模型可信度（防掺水）admin 后端。
			// 读端点（list/catalog/detail/history）直接查 DB ⇒ worker 未启动
			// 也能读已落库的判定；只有 trigger/scan 端点需要 worker。
			if modelCredibilityWorker != nil {
				adminHandler.SetModelCredibilityBackend(modelCredibilityWorker)
			}
			// Wire redis for credential monitor endpoints (2026-06-22).
			if fpSlotRedis != nil {
				adminHandler.SetRedisClient(fpSlotRedis)
				if modelAvailabilityReader == nil {
					modelAvailabilityReader = bg.NewModelAvailabilityReader(fpSlotRedis)
				}
				adminHandler.SetAvailabilityReader(modelAvailabilityReader)
				if modelAvailabilityBackfill != nil {
					adminHandler.SetAvailabilityBackfill(modelAvailabilityBackfill)
				}
				if modelAvailabilityKeyCounter != nil {
					adminHandler.SetAvailabilityKeyCounter(modelAvailabilityKeyCounter)
				}
				// 2026-08-19: upgrade the title-generation distlock from
				// the in-process LocalManager to a Redis-backed manager so
				// multi-replica deployments get single-flight semantics.
				adminHandler.SetTitleDistLock(distlock.NewRedisManager(fpSlotRedis))
			}
			slog.Info("CHECKPOINT: after SetRedisClient")
		}

		// 2026-07-06: Session State Management runtime wiring
		// 初始化会话状态管理组件（Manager, DBWriter, CleanupWorker, RotationHook）
		// 并注入到 adminHandler，使 /api/admin/sessions* 端点可用。
		if fpSlotRedis != nil && adminHandler != nil && dbConn != nil && dbConn.Enabled() {
			sessionState, ssErr := InitializeSessionState(
				context.Background(),
				dbConn.Pool(),
				fpSlotRedis,
				adminHandler,
				sessionMgr, // 传入已初始化的 sessionMgr
			)
			if ssErr != nil {
				slog.Error("session state init failed", "error", ssErr)
			} else if sessionState != nil {
				defer sessionState.Shutdown()
				// 2026-07-28 request-flow Step 3: 主 shutdown 在 telemetryClient.Stop
				// 之后、pools.CloseAll 之前会再调用一次 sessionState.DBWriter.Stop()，
				// 由 DBWriter.stopOnce 兜底做幂等，不重复触发 close-of-closed-channel。
				// 这里把引用保存到函数级变量供 shutdown goroutine 读取。
				sessionStateForShutdown = sessionState
				// 将 RotationHook 注入到 ChatHandler，使请求链路自动检测凭据轮换
				if sessionState.RotationHook != nil {
					chatHandler.SetRotationHook(sessionState.RotationHook)
					slog.Info("session rotation hook wired into chat handler")
				}
				slog.Info("session state management initialized")
			}
		}

		// 2026-07-10: 数据库降级和备份恢复模块
		// 当数据库离线时，系统自动切换到降级模式，会话数据备份到文件（gzip 压缩）
		if dbConn != nil && dbConn.Enabled() && sessionMgr != nil && fpSlotRedis != nil {
			// 配置备份目录
			backupDir := os.Getenv("LLM_GATEWAY_BACKUP_DIR")
			if backupDir == "" {
				backupDir = "./data/backups"
			}

			// 1. 初始化数据库监控器
			dbMonitor := dbdegradation.NewMonitor(dbConn.Pool(), dbdegradation.MonitorConfig{
				CheckInterval:    10 * time.Second,
				FailThreshold:    3,
				RecoverThreshold: 3,
			})

			// 2. 初始化文件写入器（支持 gzip 压缩）+ 内存 ring buffer（在线 dump/replay）
			// 2026-07-20: 双写。FileWriter 继续写磁盘（重启恢复），ring buffer 是快速访问层。
			// ring buffer 容量走 env TELEMETRY_FALLBACK_BUFFER_CAP，默认 10000。
			fileWriter := dbdegradation.NewFileWriter(backupDir)
			ringBuffer = dbdegradation.NewRingBuffer(positiveIntEnv("TELEMETRY_FALLBACK_BUFFER_CAP", 10000))
			fallbackWriter := dbdegradation.NewMultiBackupWriter(fileWriter, ringBuffer)
			telemetryClient.SetFallbackWriter(fallbackWriter)
			if requestLogger != nil {
				requestLogger.SetFallbackWriter(fallbackWriter)
			}
			defer fileWriter.Close()

			// 3. 初始化文件读取器
			fileReader := dbdegradation.NewFileReader(backupDir)

			// 4. 初始化数据恢复管理器
			recovery := dbdegradation.NewRecovery(dbConn.Pool(), fileReader, 100)
			genericRecovery := dbdegradation.NewGenericRecovery(fileReader, func(ctx context.Context, record dbdegradation.BackupRecord) error {
				if record.Type == "request_log" {
					return telemetryClient.ReplayFallback(ctx, record)
				}
				if requestLogger != nil {
					return requestLogger.ReplayFallback(ctx, record)
				}
				return fmt.Errorf("request WAL logger not configured")
			})

			// 5. 初始化 TTL 管理器
			sessionRedisClient := session.NewRedisClientFromClient(fpSlotRedis)
			ttlManager := dbdegradation.NewTTLManager(
				sessionRedisClient,
				7*24*time.Hour,  // 正常 TTL
				30*24*time.Hour, // 降级 TTL
			)
			defer func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := ttlManager.Stop(stopCtx); err != nil {
					slog.Warn("failed to stop TTL manager", "error", err)
				}
			}()

			// 6. 注册状态变更监听器
			dbMonitor.AddListener(func(event dbdegradation.StatusChangeEvent) {
				slog.Info("database status changed",
					"old_status", event.OldStatus.String(),
					"new_status", event.NewStatus.String(),
					"message", event.Message,
				)

				switch event.NewStatus {
				case dbdegradation.DBStatusDegraded:
					// 进入降级模式
					sessionMgr.SetDegradedMode(true)
					telemetryClient.SetDegraded(true)
					if requestLogger != nil {
						requestLogger.SetDegraded(true)
					}

					if err := ttlManager.EnterDegradedMode(context.Background()); err != nil {
						slog.Error("failed to enter degraded mode", "error", err)
					}
					slog.Warn("⚠️  ENTERED DEGRADED MODE - sessions will be backed up to compressed files",
						"backup_dir", backupDir,
						"ttl_extended_to", "30 days")

				case dbdegradation.DBStatusAvailable:
					// 退出降级模式
					sessionMgr.SetDegradedMode(false)
					telemetryClient.SetDegraded(false)
					if requestLogger != nil {
						requestLogger.SetDegraded(false)
					}

					if err := ttlManager.ExitDegradedMode(context.Background()); err != nil {
						slog.Error("failed to exit degraded mode", "error", err)
					}
					slog.Info("✓ EXITED DEGRADED MODE - database available, normal operations resumed")
				}
			})

			// 7. 将文件写入器注入到 session manager
			sessionMgr.SetFileWriter(fileWriter)

			// 8. 启动数据库监控
			dbMonitor.Start(context.Background())
			defer dbMonitor.Stop()

			// 9. 注入到管理 Handler
			if adminHandler != nil {
				adminHandler.WireDBDegradation(dbMonitor, fileReader, recovery, ttlManager)
				adminHandler.WireDegradationControl(dbMonitor, ttlManager, fileWriter, fileReader, genericRecovery,
					func(context.Context) error {
						sessionMgr.SetDegradedMode(true)
						telemetryClient.SetDegraded(true)
						if requestLogger != nil {
							requestLogger.SetDegraded(true)
						}
						return nil
					},
					func(context.Context) error {
						sessionMgr.SetDegradedMode(false)
						telemetryClient.SetDegraded(false)
						if requestLogger != nil {
							requestLogger.SetDegraded(false)
						}
						return nil
					},
				)
			}

			slog.Info("database degradation module initialized",
				"backup_dir", backupDir,
				"check_interval", "10s",
				"compression", "gzip",
				"normal_ttl", "7 days",
				"degraded_ttl", "30 days")
		} else {
			slog.Info("database degradation module skipped (missing dependencies)",
				"db", dbConn != nil && dbConn.Enabled(),
				"session_mgr", sessionMgr != nil,
				"redis", fpSlotRedis != nil)
		}

		slog.Info("CHECKPOINT: before memoraClient check")
		if memorySvc != nil {
			adminHandler.SetMemoraServices(memorySvc.AdminClient(), memorySvc.AdminSink())
		}
		// M2-2：安全事件出网 sink 的计数挂到 memora 状态端点。丢弃数必须
		// 可见 —— 看不见的丢弃与"没有发生过威胁"无法区分。
		if securityEventSink != nil {
			adminHandler.SetSecurityEventSink(securityEventSink)
		}
		// M2-3：跨实例模式读面的计数同样挂到 memora 状态端点。失败数与
		// 快照新鲜度必须可见 —— 共享域读不到时快照会停在上一份，看不见的
		// 失败会被读成"别的实例没有新模式"。
		if securityPatternSyncer != nil {
			adminHandler.SetSecurityPatternSync(securityPatternSyncer, securityPatternCache)
		}

		slog.Info("CHECKPOINT: before autoIndexRefresher check")

		// v2.0.2 audit fix #6: admin auto-route refresh endpoint needs
		// the live AutoIndexRefresher wired in. Without this, /refresh
		// returns 503 "index refresher not wired".
		if autoIndexRefresher != nil && adminHandler != nil {
			adminHandler.SetAutoIndexRefresher(autoIndexRefresher)
		}
		// Track C C7 (2026-06-18): wire the pending response cache
		// into the admin handler so the /api/admin/pending-responses*
		// endpoints can list, inspect, and manually clear entries.
		if pendingStore != nil && adminHandler != nil {
			adminHandler.SetPendingStore(pendingStore)
		}

		bg.StartWorkTypeACCSync(context.Background(), dbConn.Pool(), func(ctx context.Context) error {
			return admin.SyncWorkTypesFromACCForBG(ctx, dbConn.Pool())
		})

		// 2026-08-20: 项目归属 ACC 同步 worker。
		//
		// 默认关闭（env 缺省时 StartProjectACCSync 立即返回，不挂 goroutine）。
		// 与 StartWorkTypeACCSync 的差异：
		//   - env 缺省 = 默认关闭（work_type 是默认启动）
		//   - 多一个 tenant 维度：env LLM_GATEWAY_ACC_PROJECT_TENANT 控制
		//     本次同步的租户范围；为空 = 同步公共项目。
		//
		// 注意：StartProjectACCSync 不会因为 ACC 不可达而阻塞启动；任何失败
		// 只记 slog.Warn。这是 fail-soft 行为——数据可稍后补偿。
		bg.StartProjectACCSync(context.Background(), dbConn.Pool(),
			func(ctx context.Context, db *pgxpool.Pool, tenantID string) error {
				return admin.SyncProjectsFromACCForBG(ctx, db, tenantID)
			})

		// ── APIHub AssetWatcher (Track A A1-1 / A1-2) ──────────────────
		// Periodically syncs model_offers + tool_registry.tools into the
		// unified assets table. RLS is enforced via PGStore per-query.
		// Best-effort: if DB is misconfigured the gateway still serves
		// traffic; we only log.
		apihubStore := apihub.NewPGStore(dbConn.Pool())
		apihubSvc = apihub.New(apihubStore, apihub.WithLogger(slog.Default()))
		apihubSvc.StartRefresh(context.Background())
		apihubWatcher := bg.NewAssetWatcher(apihubSvc, bg.NewPGSyncer(dbConn.Pool()))
		apihubWatcher.WithInterval(60 * time.Second)
		apihubWatcher.Start(context.Background())
		defer apihubWatcher.Stop()
		slog.Info("apihub watcher initialized", "interval", "60s")

		// Phase 7: Asset Health Probe — marks stale assets as degraded,
		// missing-from-source as down. Default 6h stale / 1h tick.
		healthProbe := bg.NewAssetHealthProbe(apihubSvc, bg.NewPGSyncer(dbConn.Pool()))
		healthProbe.Start(context.Background())
		defer healthProbe.Stop()

		// ── Armor Logger (Track A B1-4) ─────────────────────────────────
		// Writes armor judgments to armor_judgments table. Used by relay
		// handlers (when armor is enabled) to audit every judge decision.
		// Safe for concurrent use; failures are logged, never block relay.
		armorLogger := armor.NewLogger(dbConn.Pool())
		slog.Info("armor logger initialized")

		// ── Armor Judge (Track A B1-5) ──────────────────────────────────
		// HTTP judge client calls external LLM to score prompts. v1 observe-only mode.
		var armorJudge armor.Judge
		judgeEndpoint := os.Getenv("ARMOR_JUDGE_ENDPOINT") // e.g. "https://api.openai.com/v1"
		judgeModel := os.Getenv("ARMOR_JUDGE_MODEL")       // e.g. "gpt-4o-mini"
		judgeAPIKey := os.Getenv("ARMOR_JUDGE_API_KEY")    // OpenAI-compatible API key
		// F-41 缺省披露（2026-11-13）：armor 全程 observe-only（永不阻断）且
		// threshold 硬编码 0.7（handler.go 的 TODO 未接 policy）⇒ 两条缺省路径
		// 都要把「判定是噪声」这件事在 boot 时说清楚，别让运维把 mock 0 分
		// 当成「一切正常」的指标。
		const armorJudgeMode = "observe-only"
		const armorJudgeThreshold = 0.7
		if judgeEndpoint != "" && judgeModel != "" && judgeAPIKey != "" {
			var err error
			armorJudge, err = armor.NewHTTPJudge(armor.HTTPOptions{
				BaseURL: judgeEndpoint,
				Model:   judgeModel,
				APIKey:  judgeAPIKey,
			})
			if err != nil {
				slog.Error("armor judge init failed",
					"error", err,
					"mode", armorJudgeMode,
					"threshold", armorJudgeThreshold,
					"judge", "unconfigured(判定恒 0；写入 armor_judgments 时 judge_model=unconfigured —— 不代表安全)",
					"fix", "check ARMOR_JUDGE_ENDPOINT/MODEL/API_KEY")
				armorJudge = armor.NewUnconfiguredJudge() // fallback: always safe, but NOT a verdict
			} else {
				slog.Info("armor judge initialized",
					"endpoint", judgeEndpoint, "model", judgeModel,
					"mode", armorJudgeMode, "threshold", armorJudgeThreshold)
			}
		} else {
			// ★ 2026-11-23（211 遗留 L2）：用**可辨识**的未配置判官。
			//
			//	旧行为：NewMockJudge(0.0, "mock") ⇒ 写进 armor_judgments 的行是
			//	  judge_model='mock' / score=0 / decision='safe'
			//	  ⇒ 与真实判官给出的「安全」在表里长得一样
			//	  ⇒ 任何按 decision='safe' 统计「安全通过率」的面，
			//	    都会把「根本没判过」当成「判过且安全」。
			//	  211 实测：近 3 天 49,889 条判定全是 mock/safe（≈16k 条/天）。
			//
			//	新行为：judge_model='unconfigured' + reason 写明「没有判定」
			//	  ⇒ 表里的行自解释；统计口径必须排除 judge_model='unconfigured'。
			//	  （判定行为本身不变：分数恒 0、observe 模式永不拦截。）
			armorJudge = armor.NewUnconfiguredJudge() // fallback: always safe, but NOT a verdict
			slog.Warn("armor judge not configured, using unconfigured judge (no verdict)",
				"mode", armorJudgeMode,
				"threshold", armorJudgeThreshold,
				"judge", "unconfigured(判定恒 0；写入 armor_judgments 时 judge_model=unconfigured —— 不代表安全)",
				"counting", "安全通过率必须排除 judge_model='unconfigured' 的行",
				"fix", "set ARMOR_JUDGE_ENDPOINT + ARMOR_JUDGE_MODEL + ARMOR_JUDGE_API_KEY to score for real")
		}

		// Wire armor into chat handler
		chatHandler.SetArmor(armorJudge, armorLogger)
	}

	// ── Sanitize Shadow Judge (r1047 Phase 0) ────────────────────────
	// 命中二次判读·影子模式：审核单登记后异步 LLM 对照判读，结论回写
	// match_detail。总开关是 settings 键 sanitize.judge_shadow_enabled（默认
	// 关）；env 三件套（ENDPOINT/MODEL/API_KEY）任一缺失 ⇒ 完全不激活。
	// ★ 后端必须同信任域（载荷携带被审原文）——方案档
	// docs/audit/2026-11-13-命中二次判读LLM判官方方案分析.md §三。
	if sj := sanitizejudge.FromEnv(); sj != nil {
		streaming.SetShadowJudge(sj)
		slog.Info("sanitize shadow judge configured",
			"endpoint", os.Getenv("SANITIZE_JUDGE_ENDPOINT"),
			"model", os.Getenv("SANITIZE_JUDGE_MODEL"),
			"settings_switch", "sanitize.judge_shadow_enabled")
	}

	slog.Info("CHECKPOINT: before static handler init")

	// ── Static files (Vue SPA) ───────────────────────────────────────────
	staticHandler := streaming.NewStaticHandler(cfg.StaticDir)

	// maintain-web SPA + assets. Optional: only configured when
	// MAINTAIN_WEB_DIST points at the maintain-web build. When absent the
	// /maintain/* and /maintain-assets/* routes simply aren't registered.
	maintainStatic := NewMaintainStaticHandler(os.Getenv("MAINTAIN_WEB_DIST"))
	if maintainStatic != nil {
		slog.Info("maintain-web static handler configured", "dir", os.Getenv("MAINTAIN_WEB_DIST"))
	}

	// web-mobile（Hyper 移动前端）SPA + assets。MOBILE_WEB_DIST 优先；
	// 未设置时探测 ./web-mobile/dist（repo 根运行自动挂载本地构建，
	// 容器镜像不带该目录 → 不注册，零行为变化）。
	mobileStatic := NewMobileStaticHandler(os.Getenv("MOBILE_WEB_DIST"))
	if mobileStatic != nil {
		slog.Info("mobile-web static handler configured", "dir", mobileStatic.distDir)
	}

	slog.Info("CHECKPOINT: before router init")

	// ── Router ────────────────────────────────────────────────────────────
	mux := http.NewServeMux()

	slog.Info("CHECKPOINT: before healthz registration")

	// Redis/DB-free and lite startup must still protect visible request/output
	// text. With no Redis, restoration uses the current request's private map.
	if sanitizePatternDetector == nil && chatHandler != nil {
		sanitizePatternDetector = installSmartSaniGuard(chatHandler, imagesGenerationsHandler, videosGenerationsHandler, nil, nil)
	}

	// ── Sensitive Word Engine (2026-07-18) ───────────────────────────────
	// AC automaton for multi-pattern sensitive word detection. Lifted out
	// of buildV2DispatchPipeline so it's always available regardless of
	// v2 pipeline flag. Admin API can reload the word list at runtime.
	// If configs/sensitive_words.json is missing or invalid, engine stays
	// empty (all checks pass) — best-effort, non-blocking.
	swEngine := sensitive.NewSensitiveWordEngine()
	swCfgPath := "configs/sensitive_words.json"
	if err := swEngine.BuildFromFile(swCfgPath); err != nil {
		slog.Warn("sensitive word engine init skipped", "path", swCfgPath, "error", err)
	} else {
		slog.Info("sensitive word engine ready", "words", swEngine.LoadedWordCount())
	}
	// Wire into admin handler immediately so /api/admin/sensitive-words/*
	// endpoints are always available.
	if adminHandler != nil {
		adminHandler.SetSensitiveWordEngine(swEngine)
		adminHandler.SetSanitizePatternDetector(sanitizePatternDetector)
		if sanitizePatternDetector != nil {
			adminHandler.SetSanitizeRuleManager(sanitizePatternDetector.RuleManager())
		}
		slog.Info("admin: sensitive word engine wired", "words", swEngine.LoadedWordCount())
	}

	// 2026-07-09: 飞书机器人模块 late-binding（在 mux 创建后注入 callback 路由）。
	// 复用 initApprovalNotifier 阶段创建的 LarkBotChannel 与 auditBus；
	// 装配失败仅记日志，不影响主进程启动（best-effort）。
	if dbConn != nil && dbConn.Enabled() && dbConn.Pool() != nil {
		if _, ferr := InitFeishubotPlugin(gAuditBus, gLarkCh, gApprovalMgr, mux, dbConn.Pool()); ferr != nil {
			slog.Warn("v2 pipeline: feishubot init failed (best-effort)", "error", ferr)
		}
	} else {
		// 兼容模式：无 db pool，Plugin 走 settings_kv 兜底
		if _, ferr := InitFeishubotPlugin(gAuditBus, gLarkCh, gApprovalMgr, mux, nil); ferr != nil {
			slog.Warn("v2 pipeline: feishubot init failed (best-effort)", "error", ferr)
		}
	}

	// 2026-08-26 hzx-2 / 充值回调 webhook (落点 B):
	//
	// 供应商在用户充值完成后 POST /api/webhooks/quota/recharged，HMAC 验签
	// 通过后立即触发 BalanceQuotaProbe.OnQuotaRecharged，把"充值完成 → 凭据
	// 探活"链路从 2 分钟 tick 提到秒级。
	//
	// secret 从 env LLM_GATEWAY_QUOTA_WEBHOOK_SECRET 读（settings_kv 集成
	// 留给后续 PR）。balanceQuotaProbe 在 dbConn 为 nil 的纯兼容模式下不会
	// 被构造，此处 nil-safe 跳过即可。
	if balanceQuotaProbe != nil {
		quotaWebhookSecret := webhooks.SecretSource()
		if len(quotaWebhookSecret) == 0 {
			slog.Warn("quota_recharged webhook disabled: LLM_GATEWAY_QUOTA_WEBHOOK_SECRET not set")
		} else {
			quotaWebhookMetrics := webhooks.NewQuotaWebhookMetrics()
			quotaWebhookHandler := &webhooks.QuotaRechargedHandler{
				Secret:           quotaWebhookSecret,
				OnQuotaRecharged: balanceQuotaProbe.OnQuotaRecharged,
				Metrics:          quotaWebhookMetrics,
			}
			mux.Handle("POST /api/webhooks/quota/recharged", http.HandlerFunc(quotaWebhookHandler.ServeHTTP))
			slog.Info("quota_recharged webhook registered at POST /api/webhooks/quota/recharged")
		}
	}

	// NET-007 fix: /healthz 拆分两 path：
	//   - /healthz            匿名基础探测（K8s liveness 用）
	//   - /healthz/full       admin token 才能访问的详细状态（替换 ?full=true）
	//
	// 历史 /healthz?full=true 仍被 healthHandler 接住，但 server 端会因
	// query 参数含 full=true 且 Authorization 不存在而 401（见
	// domains/streaming/handler.go ServeHTTP 改动）。
	mux.Handle("/healthz", healthHandler)
	mux.Handle("/healthz/full",
		middleware.NewAdminTokenMiddleware(cfg.AdminAPIKey).Wrap(healthHandler))
	// /readyz 用于网关基础健康检查，投影就绪单独由运维验证。
	mux.Handle("/readyz", healthHandler)
	mux.Handle("/readyz/request-metrics",
		middleware.NewAdminTokenMiddleware(cfg.AdminAPIKey).Wrap(metricsstore.ProjectionReadinessHandler(requestMetricsDB)))
	mux.Handle("/version", healthHandler)
	// 2026-07-14: 30s system-health JSON for the GDRT H badge on the
	// homepage. CORS open (no auth) so the SPA login page can show
	// the indicator. Returns "suspect" when the worker is not
	// configured (db disabled).
	mux.HandleFunc("/api/health/system", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if systemHealthWorker == nil {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"suspect","detail":"worker not configured"}`))
			return
		}
		s := systemHealthWorker.Last()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(s)
	})

	// GW-0.2 (docs/全面优化v1): GET /api/v2/capabilities 返回网关当前能力
	// 清单（current/partial/planned 如实标注，见 capabilities.go）。匿名
	// 可读：不含 provider/credential 等敏感数据，供跨服务能力发现使用。
	mux.Handle("/api/v2/capabilities", NewCapabilitiesHandler(Version(), cfg.Listen))

	// 上下文智能体（网关侧上下文识别 + 记忆分层加载 + 动态压缩）。
	//
	// ★ 默认关（LLM_GATEWAY_CONTEXT_AGENT_ENABLED=1 才开）：这是**新增能力面**
	//   （新的 HTTP 端点 + 新的 MCP 本地工具），默认开启等于改变现网行为面。
	//
	// ★ 必须排在 registerMCPGateway **之前**：它产出的本地工具注册表要注入
	//   MCP 网关（否则记忆工具在 MCP 数据面里既列不出也调不了）。
	//
	// ★ 依赖是软依赖：没有 PG 就少 L0/L1 层，没有 Memora 就少 L2 层，
	//   缺层不阻断请求（记忆是增强，不是前置条件）。
	var ctxAgentLocalTools *mcp.LocalToolRegistry
	var ctxAgentPool *pgxpool.Pool
	if dbConn != nil && dbConn.Enabled() {
		ctxAgentPool = dbConn.Pool()
	}
	ctxAgent := registerContextAgent(mux, slog.Default(), contextAgentDeps{
		Pool:        ctxAgentPool,
		Memory:      memorySvc.Reader(),
		Listen:      cfg.Listen,
		AdminAPIKey: cfg.AdminAPIKey,
	})
	if ctxAgent != nil {
		ctxAgentLocalTools = ctxAgent.LocalTools
	}

	// MCP 服务网关（数据面 /mcp + 控制面 /mcp/control + 看板 /mcp/admin）。
	// 装配失败只记日志不阻断启动：MCP 网关是附加能力。
	//
	// ★ 必须排在 /metrics 注册**之前**：下面的 /metrics 端点要在这个网关上
	//   挂「抓取前刷新抓取时刻求值指标」的包装（mcp_gateway_uptime_seconds
	//   只有抓取时刻才有意义），拿不到网关实例就没法挂。
	mcpGateway := registerMCPGateway(mux, slog.Default(), ctxAgentLocalTools)

	// NET-008 fix: /metrics 必须 admin 鉴权（暴露所有 prometheus 注册
	// 指标含 provider / credential 等敏感标签）。使用
	// LLM_GATEWAY_ADMIN_API_KEY 静态 token（与 AdminTokenMiddleware 配合）。
	//
	// ★ MCP 网关装配成功时，抓取前先刷新它的抓取时刻求值指标：否则
	//   mcp_gateway_uptime_seconds 在 /metrics 上恒为 ABSENT（不是 0），
	//   面板无数据、rate() 告警永不触发。
	metricsHandler := middleware.MetricsHandler()
	if mcpGateway != nil {
		metricsHandler = mcpGateway.ScrapeHandler(metricsHandler)
	}
	mux.Handle("/metrics", middleware.NewAdminTokenMiddleware(cfg.AdminAPIKey).Wrap(metricsHandler))
	registerStorageMetricsHandler(mux, storageRt, cfg.AdminAPIKey) // Task 5.3: 存储分层指标端点，鉴权与 /metrics 一致

	// Mock Probe 端点（2026-09-24 v2 设计；2026-09-26 生产入口接入，审计
	// docs/audit/2026-09-27-mock-probe-production-entry-audit.md §修复）。仅 MockProbeEnabled=true
	// 时注册（关闭时 /mock/* 落 mux 404，语义与未部署该子系统一致——需求
	// "开关关闭时不可见"）。每个端点挂 auth.MockEndpoint 守卫（POST +
	// Bearer mock-probe-client + 供应商 scope 白名单）。协议矩阵：OpenAI
	// Chat Completions（探测主通道，协议锁定）+ Anthropic Messages（管理/
	// 联调用，探测不经过），4 端点 = 2 供应商 × 2 协议；stream/non-stream
	// 由请求体决定。鉴权全局门对 /mock/ 前缀放行（middleware/auth_mw.go
	// bypass 规则），端点守卫是唯一强制点。
	if cfg.MockProbeEnabled {
		mux.Handle("/mock/v1/chat/completions/fast", auth.MockEndpoint(mock.CodeFast, mock.ChatCompletionsFast()))
		mux.Handle("/mock/v1/chat/completions/slow", auth.MockEndpoint(mock.CodeSlow, mock.ChatCompletionsSlow()))
		mux.Handle("/mock/v1/messages/fast", auth.MockEndpoint(mock.CodeFast, mock.MessagesFast()))
		mux.Handle("/mock/v1/messages/slow", auth.MockEndpoint(mock.CodeSlow, mock.MessagesSlow()))
		slog.Info("mock probe endpoints registered",
			"paths", "/mock/v1/chat/completions/{fast,slow},/mock/v1/messages/{fast,slow}")
	}

	// 2026-07-20: telemetry fallback ring buffer 暴露面。
	// 路径: /internal/telemetry/fallback-buffer/{stats,dump,clear,replay}
	// 鉴权: 与 /healthz/full 一致（LLM_GATEWAY_ADMIN_API_KEY）。
	// 用途: 当 telemetry worker 写 DB 失败时，ring buffer 保留最近 N 条
	//       BackupRecord 在内存中；运维可通过 dump 拉快照，replay 重放到 DB。
	// 注: ringBuffer 在 dbConn != nil 块里赋值；db 关闭模式（ringBuffer == nil）
	//     下不挂路由，运维接口自动 fail-closed。
	if ringBuffer != nil {
		fbHandler := NewTelemetryFallbackBufferHandler(ringBuffer, telemetryClient.ReplayFallback)
		mux.Handle("/internal/telemetry/fallback-buffer/",
			middleware.NewAdminTokenMiddleware(cfg.AdminAPIKey).Wrap(fbHandler))
	}

	// R48 §五-1 接线：v1 写入腿存活读数拉取面。鉴权与上方 fallback-buffer
	// 一致（LLM_GATEWAY_ADMIN_API_KEY）；verdict=dead → 503，供 curl -f 族
	// 零解析告警。worker 未启动（db 关闭模式）时不挂路由，fail-closed
	// 惯例与上方 ringBuffer 相同。
	if v1WriteLivenessWorker != nil {
		mux.Handle("/internal/v1-write-liveness",
			middleware.NewAdminTokenMiddleware(cfg.AdminAPIKey).Wrap(
				NewV1WriteLivenessHandler(v1WriteLivenessWorker)))
	}

	slog.Info("CHECKPOINT: healthz and metrics registered")

	// plugin-runtime: scan installed plugins and serve /api/v1/plugin-nav.
	// nav is admin-auth-gated; viewer is derived from the real auth context
	// (replaces the P0 super-admin placeholder).
	pluginRegistry := pluginruntime.NewRegistry()
	pluginCapabilities := pluginruntime.NewCapabilityRegistry()
	pluginsDir := os.Getenv("LLM_GATEWAY_PLUGINS_DIR")
	runtimeConfigPath := os.Getenv("LLM_GATEWAY_PLUGIN_RUNTIME_CONFIG")
	pluginsDir, runtimeConfigErr := pluginControllerDirectory(runtimeConfigPath, pluginsDir, cfg.Listen)
	if runtimeConfigErr != nil {
		slog.Error("plugin runtime configuration invalid", "error", runtimeConfigErr)
		os.Exit(1)
	}
	var pluginController *controller.Controller
	var sup *pluginruntime.Supervisor // P12: hoisted so the install handler can use it when plugins are enabled
	var pluginManifests []*pluginruntime.Manifest
	// D-S1（2026-11-14 审计轮）：管理性停用门——pluginapiHandler 创建后赋值
	// （闭包按引用捕获）。停用的插件跳过 HealthLoop 检查，空 socket 不再触发
	// Restarter 把手动 deactivate 的进程复活。
	pluginDisabledGate := func(pluginID string) bool { return false }

	// Plugin eventbus for broadcasting plugin lifecycle events to frontend SSE
	pluginEventBus := pluginruntimeeventbus.NewMemoryEventBus(100)

	if pluginsDir != "" {
		var err error
		pluginManifests, err = ScanPlugins(pluginsDir, pluginRegistry)
		if err != nil {
			slog.Warn("plugin scan failed", "error", err, "dir", pluginsDir)
		}
		registerPluginStaticRoutes(mux, pluginsDir)

		// P5: start plugin processes + register API proxy wired to the
		// supervisor's actual unix socket paths. pluginBaseFor returns
		// "unix://<socketPath>" for a running plugin, or "" if the plugin
		// failed to start — the proxy then responds 502 Bad Gateway.

		var pluginBases map[string]string
		if runtimeConfigPath != "" {
			pluginController, err = startPluginController(context.Background(), runtimeConfigPath, pluginRegistry, pluginCapabilities)
			if err != nil {
				slog.Error("plugin controller start failed", "error", err)
				os.Exit(1)
			}
			sup = pluginController.Supervisor()
			defer func() {
				if err := pluginController.Close(); err != nil {
					slog.Error("plugin controller shutdown failed", "error", err)
				}
			}()
		} else {
			sup = pluginruntime.NewSupervisor(pluginruntime.SupervisorConfig{
				SocketDir:     filepath.Join(pluginsDir, ".sockets"),
				ContextSecret: []byte(cfg.SecretKey),
				SigningPubkey: os.Getenv("LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY"),
				EventBus:      pluginEventBus,
			})
			pluginBases = ScanAndStartPluginsWithRegistryDir(sup, pluginRegistry, pluginManifests, pluginsDir)
		}
		if pluginController == nil {
			for _, manifest := range pluginManifests {
				// ★ 2026-10-24 P0-2：manifest 声明**未实现**的插件能力 ⇒ 声明即拒
				//   （该能力永远不被授予 ⇒ 走那条路由必然 403 capability_denied）。
				//   其余能力照常登记 ⇒ 一个多声明了一条用不了的能力的插件，
				//   不会因此失去它本来能用的能力。
				if err := pluginCapabilities.RegisterManifest(manifest); err != nil {
					slog.Warn("plugin manifest declares unimplemented capabilities",
						"error", err)
				}
			}
		}
		pluginActivations := make(map[string]pluginruntime.Activation, len(pluginManifests))
		for _, manifest := range pluginManifests {
			if manifest != nil {
				pluginActivations[manifest.PluginID] = manifest.Activation
			}
		}
		var entitlementAuthorizer pluginEntitlementAuthorizer
		maintainServiceURL := os.Getenv("MAINTAIN_SERVICE_URL")
		jwtSecret := resolveJWTSecret(os.Getenv("LLM_GATEWAY_JWT_SECRET"), cfg.SecretKey)
		if maintainServiceURL != "" && jwtSecret != "" {
			entitlementAuthorizer = pluginruntime.NewEntitlementClient(maintainServiceURL, jwtSecret, "ai-native-gateway")
		}
		registerPluginAPIProxyWithCapabilities(mux, []byte(cfg.SecretKey), func(pluginID string) string {
			if pluginController != nil {
				return pluginController.BaseURL(pluginID)
			}
			return pluginBases[pluginID] // "" if not running → apiproxy returns 502
		}, func(pluginID string) (string, bool) {
			if pluginController != nil {
				if m := pluginController.Manifest(pluginID); m != nil {
					return m.Activation.ModuleKey, m.Activation.LicenseRequired
				}
				return "", false
			}
			activation, ok := pluginActivations[pluginID]
			if !ok {
				return "", false
			}
			return activation.ModuleKey, activation.LicenseRequired
		}, entitlementAuthorizer, dbConn.Pool(), cfg.SecretKey, pluginCapabilities)

		// P6: health loop — precise HTTP health check as the liveness signal.
		// Each tick GETs manifest.Runtime.HealthPath over the plugin's unix
		// socket; consecutive failures (default 2) mark the plugin degraded in
		// the registry, which surfaces in /api/v1/plugin-nav. P8: switched from
		// socket-only dial (which missed wedged-but-listening plugins) to a
		// real GET that requires a 200 response.
		// §5.3：插件资源限制指标导出（llmgw_plugin_*，/metrics 已有 admin 鉴权）。
		// 零插件配限制时 collector 空转零开销。两条 supervisor 路径都要挂：
		// legacy（env 目录直连）与 controller（LLM_GATEWAY_PLUGIN_RUNTIME_CONFIG，
		// 生产 gateway.yaml plugins: 管理的路径）——collector 只认 sup，
		// controller.Supervisor() 同一个类型。
		pluginMetrics := newPluginMetricsCollector(sup, 15*time.Second)
		pluginMetrics.Start()
		defer pluginMetrics.Stop()

		if pluginController == nil {
			healthCheck := newPluginHealthCheck(sup)
			healthLoop := pluginruntime.NewHealthLoop(pluginRegistry, healthCheck, pluginruntime.HealthLoopConfig{
				Interval:         30 * time.Second,
				FailureThreshold: 2,
				Restarter:        sup.Restart, // P7: auto-restart crashed plugins
				MaxRestarts:      5,
				BackoffStart:     5 * time.Second,
				BackoffMax:       2 * time.Minute,
				ShouldCheck:      func(pluginID string) bool { return !pluginDisabledGate(pluginID) },
			})
			healthLoop.Start()
			defer healthLoop.Stop() // graceful shutdown: stop the loop on gateway exit
			// graceful shutdown: SIGTERM each plugin process (health loop already stopped above)
			defer func() {
				for pluginID := range pluginBases {
					_ = sup.Stop(pluginID)
				}
			}()
		}
	}
	wirePluginAuthExtractor()
	manifestByID := func(id string) *pluginruntime.Manifest {
		if pluginController != nil {
			return pluginController.Manifest(id)
		}
		for _, m := range pluginManifests {
			if m != nil && m.PluginID == id {
				return m
			}
		}
		return nil
	}
	// pluginapi: public list/get for the Shell. Settings stay behind admin auth.
	// Shell asks for /manifests; the Day 3 probe asks for both slash forms.
	pluginapiHandler := pluginapi.NewPluginAPIHandler(pluginsDir, sup)
	pluginDisabledGate = pluginapiHandler.IsDisabled
	settingsHandler := admin.AdminMiddleware(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/settings") {
				pluginruntime.SettingsHandler(manifestByID).ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}),
		dbConn.Pool(), cfg.SecretKey,
	)
	// W2.4 设置保存（PUT /api/v1/plugins/{id}/settings）——2026-11-30 12h 审计轮 D-1。
	//
	// ★ 缺陷：a9ceabcc09 交付了写侧全链（schema 校验 → plugins.yml 原子写回 →
	//   reconcile 刷新），但**从未挂载路由** ⇒ catch-all "/api/v1/plugins/" 把
	//   所有非 GET 方法交给只支持 GET 的 SettingsHandler ⇒ 实测 405；
	//   SettingsSaveHandler 与 pluginSettingsSaver 是**死代码**（git log -S
	//   "SettingsSaveHandler" -- cmd/ 零命中）。仓内 6 个测试只跑 fakeSaver，
	//   **结构上不可能发现**「路由没挂」⇒ 这条特性自交付起从未可达。
	//
	// ★ 修法：按 activate/deactivate/uninstall 同款「专属路由优先于 catch-all」
	//   形态挂载（stdlib ServeMux：更具体的 pattern 恒胜出 "/api/v1/plugins/"）。
	// ★ pluginsDir 必须与 reconcilePluginsFromYML 用同一个 ⇒ 否则写入的文件
	//   不是加载器读的那个（键族分叉 ⇒ 保存成功但不生效）。
	pluginSettingsSaveHandler := admin.AdminMiddleware(
		pluginruntime.SettingsSaveHandler(&pluginSettingsSaver{
			byID:       manifestByID,
			manifests:  pluginManifests,
			pluginsDir: pluginsDir,
		}).ServeHTTP,
		dbConn.Pool(), cfg.SecretKey,
	)
	// SSE endpoint: GET /api/v1/plugins/events (public for Shell consumption)
	pluginEventsSSE := pluginapi.ServePluginEventsSSE(pluginEventBus)
	// activate/deactivate需鉴权；wrap为AdminMiddleware handler
	activateHandler := admin.AdminMiddleware(
		http.HandlerFunc(pluginapiHandler.ActivatePluginHandler),
		dbConn.Pool(), cfg.SecretKey,
	)
	deactivateHandler := admin.AdminMiddleware(
		http.HandlerFunc(pluginapiHandler.DeactivatePluginHandler),
		dbConn.Pool(), cfg.SecretKey,
	)

	servePluginAPI := func(w http.ResponseWriter, r *http.Request) {
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins"), "/")
		// POST activate/deactivate: 需admin权限
		if r.Method == http.MethodPost {
			switch {
			case strings.HasSuffix(rest, "/activate"):
				activateHandler.ServeHTTP(w, r)
				return
			case strings.HasSuffix(rest, "/deactivate"):
				deactivateHandler.ServeHTTP(w, r)
				return
			default:
				// 其他POST请求（如settings）走settingsHandler
				settingsHandler.ServeHTTP(w, r)
				return
			}
		}
		if r.Method != http.MethodGet {
			// ★ 2026-11-30 12h 审计轮 D-1 收口：此前**所有**非 GET 方法都落到
			//   只支持 GET 的 settingsHandler ⇒ PUT /settings 恒 405（特性不可达）。
			//   现只保留 POST（activate/deactivate 的兜底），PUT/DELETE 交专属路由；
			//   专属 pattern（"PUT /api/v1/plugins/{id}/settings"）本就是更具体
			//   的匹配、恒胜出本 catch-all，此处收窄是为多段畸形 URL 不被误吞。
			if r.Method == http.MethodPost {
				settingsHandler.ServeHTTP(w, r)
				return
			}
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// GET请求：list/get公开，settings需鉴权
		switch {
		case rest == "" || rest == "manifests":
			pluginapiHandler.ListPluginsHandler(w, r)
		case strings.HasSuffix(rest, "/settings"):
			settingsHandler.ServeHTTP(w, r)
		default:
			pluginapiHandler.GetPluginHandler(w, r)
		}
	}

	mux.HandleFunc("GET /api/v1/plugins", servePluginAPI)
	mux.HandleFunc("GET /api/v1/plugins/events", pluginEventsSSE)
	mux.HandleFunc("/api/v1/plugins/", servePluginAPI)
	mux.Handle("/api/v1/plugin-nav", admin.AdminMiddleware(
		func(w http.ResponseWriter, r *http.Request) {
			pluginruntime.NavHandler(pluginRegistry, pluginruntime.ViewerFromRequest).ServeHTTP(w, r)
		},
		dbConn.Pool(), cfg.SecretKey,
	))

	// P12: plugin installer — manual install trigger via admin API.
	// Catalog base URL + platform/arch come from env; gateway version from version.json.
	// Disabled (503 on the endpoint) when LLM_GATEWAY_MAINTAIN_URL is unset OR
	// pluginsDir is unset (sup == nil).
	maintainURL := os.Getenv("LLM_GATEWAY_MAINTAIN_URL")
	var installer pluginInstaller
	if pluginController != nil {
		installer = configManagedPluginControl{}
	} else if maintainURL != "" && sup != nil {
		catalogClient := pluginruntime.NewMaintainCatalogClient(
			maintainURL, runtime.GOOS, runtime.GOARCH, Version(),
		)
		installer = pluginruntime.NewInstaller(pluginruntime.InstallerConfig{
			PluginsDir:    pluginsDir,
			Client:        catalogClient,
			Supervisor:    sup,
			Registry:      pluginRegistry,
			SigningPubkey: os.Getenv("LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY"),
		})
		slog.Info("plugin installer enabled", "maintain_url", maintainURL, "platform", runtime.GOOS, "arch", runtime.GOARCH)
	} else {
		slog.Info("plugin installer disabled", "maintain_url_set", maintainURL != "", "supervisor_set", sup != nil)
	}
	mux.Handle("POST /api/v1/plugins/install", admin.AdminMiddleware(
		makePluginInstallHandler(installer),
		dbConn.Pool(), cfg.SecretKey,
	))

	// plugin-runtime: lifecycle admin API (activate/deactivate/uninstall).
	// V5.1 minimum-viable: dispatches into the supervisor when plugins are
	// wired, otherwise 503s with a stable error code. DB-truth (catalog rows)
	// is not yet consulted — the catalog side will fold in under the same
	// handler when ready.
	lifecycle := resolveLifecycle(sup, pluginsDir)
	if pluginController != nil {
		lifecycle = configManagedPluginControl{}
	}
	// D-S4（2026-11-14 审计轮）：activate/deactivate 路由归一。此前 dedicated
	// 单段路由（{id}/activate）按 ServeMux 优先级恒胜出 servePluginAPI 的
	// catch-all 分发，pluginapi 的编排+disabled 覆盖层只在多段畸形 URL 可达，
	// 且 lifecycle 路径从不更新 disabled ⇒ GET 清单恒报 Enabled=true。
	// 现两条路径统一委派 pluginapiHandler（幂等 activate + disabled 覆盖层），
	// uninstall 仍走 lifecycle（pluginapi 无此动作）。
	mux.Handle("POST /api/v1/plugins/{id}/activate", admin.AdminMiddleware(
		http.HandlerFunc(pluginapiHandler.ActivatePluginHandler),
		dbConn.Pool(), cfg.SecretKey,
	))
	mux.Handle("POST /api/v1/plugins/{id}/deactivate", admin.AdminMiddleware(
		http.HandlerFunc(pluginapiHandler.DeactivatePluginHandler),
		dbConn.Pool(), cfg.SecretKey,
	))
	mux.Handle("POST /api/v1/plugins/{id}/uninstall", admin.AdminMiddleware(
		makePluginUninstallHandler(lifecycle),
		dbConn.Pool(), cfg.SecretKey,
	))
	// W2.4 设置保存（PUT）——2026-11-30 12h 审计轮 D-1：a9ceabcc09 交付了写侧
	// 全链但从未挂载路由 ⇒ 该特性自交付起不可达（恒 405）。此处按 activate/
	// deactivate/uninstall 同款专属路由形态挂载（stdlib ServeMux：更具体的
	// pattern 恒胜出 "/api/v1/plugins/" catch-all）。
	mux.Handle("PUT /api/v1/plugins/{id}/settings", pluginSettingsSaveHandler)

	// canonical API for plugin processes (signed context, not admin cookie).
	// Reuses admin.HandleSessionAnalyticsList under a tenant-scoped AuthContext.
	// Only mount when the admin handler is available (requires DB). The plugin
	// side (Task 8) signs with AI_SESSION_MANAGER_GATEWAY_CONTEXT_SECRET, which
	// must equal cfg.SecretKey for verification to pass.
	//
	// Replay protection: a single NonceCache backs the canonical routes. Its
	// TTL (10 min) deliberately exceeds the VerifyPluginContext ±5min skew
	// window, so a signed token cannot fall out of the cache before its
	// freshness window closes — every token within that window is seen at most
	// once and a replayed (pluginID|tenantID|ts|nonce) is rejected with 401.
	//
	// compareAPI is hoisted to function scope (declared here, assigned below at
	// the Phase 3.5 block inside `if dbConn != nil && toolRegistry != nil`)
	// because the canon turns route — registered here at ~line 294x — needs to
	// close over it via HandleCompare, but that block runs before the Phase 3.5
	// block where the admin /api/admin/session-compare route is mounted.
	//
	// Pool extraction mirrors the adminHandler wiring above (line ~1468): when
	// dbConn is nil/disabled the pool is nil, the API is constructed against a
	// nil pool (same as every other admin handler in that mode), and requests
	// fail at query time rather than crashing at startup. This preserves the
	// original `if adminHandler != nil` semantics — canon routes still mount
	// even when DB is unavailable, matching list/detail.
	var canonPool *pgxpool.Pool
	if dbConn != nil && dbConn.Enabled() {
		canonPool = dbConn.Pool()
	}
	var compareAPI *admin.SessionCompareAPI
	if adminHandler != nil {
		compareAPI = admin.NewSessionCompareAPI(canonPool)
		pluginNonceCache := pluginruntime.NewNonceCache(10 * time.Minute)
		registerPluginCanonRoutes(mux, []byte(cfg.SecretKey), CanonHandlers{
			List:       http.HandlerFunc(adminHandler.HandleSessionAnalyticsList),
			Detail:     http.HandlerFunc(adminHandler.HandleSessionAnalyticsDetail),
			Turns:      http.HandlerFunc(compareAPI.HandleCompare),
			Panorama:   http.HandlerFunc(adminHandler.HandleSessionPanorama),
			Breakdown:  http.HandlerFunc(adminHandler.HandleModelBreakdown),
			Timeseries: http.HandlerFunc(adminHandler.HandleCostTrend),
			Top:        http.HandlerFunc(adminHandler.HandleTopSessions),
			Clusters:   http.HandlerFunc(adminHandler.HandleSessionClustersList),
		}, pluginruntime.WithCanonNonceCache(pluginNonceCache))
	}

	// ── W3 External Hook wiring (2026-11-27) ─────────────────────────────
	// 生产装配：外部钩子默认关（LLM_GATEWAY_EXTERNAL_HOOK_ENABLED=1 显式开启），
	// 装载失败不阻断启动（fail-open 精神，仅告警）。见 external_hook_init.go。
	// XFF 信任链（2026-11-28）：TrustedProxyHops>0 时来源判定按 XFF 穿透地址。
	if ehCfg := loadExternalHookConfig(); ehCfg.Enabled {
		if integrator := initExternalHooks(context.Background(), ehCfg, sup); integrator != nil {
			chatHandler.SetExternalHooks(integrator)
			chatHandler.SetExternalHookTrustedProxyHops(ehCfg.TrustedProxyHops)
		}
	}

	// v2 Pipeline feature flag (R1.12). Opt-in via LLM_GATEWAY_V2_ENABLED.
	// Default OFF → no-op; production v1 routes are untouched. When ON,
	// a parallel /v2/* route group is mounted on the same mux. See
	// cmd/gateway/main_v2_pipeline.go for the wiring.
	registerV2PipelineRoutes(mux, dbConn.Pool())

	// R1.12 (2026-06-26): v1 dispatch Pipeline wrapper. When
	// LLM_GATEWAY_USE_V2_PIPELINE=true, the 4 v1 chat endpoints
	// (/v1/chat/completions, /v1/completions, /v1/messages,
	// /v1/responses) are wrapped through the v2 Hook Pipeline
	// (tracing, security, audit, observability) before reaching
	// the existing relay.ChatHandler. Default OFF keeps the v1
	// dispatch unchanged. See cmd/gateway/main_pipeline.go for
	// the wiring.
	//
	// The v1 routes are registered in exactly ONE place: when
	// v2DispatchEnabled is true the plain registrations below are
	// SKIPPED and only the wrapped handlers are registered by the
	// v2 block later in this function. ★ 2026-11-18 订正：旧注释声称
	// 「先注册 v1、再注册 v2 包装，后者获胜」——stdlib http.ServeMux 对
	// 同一路径的重复注册是 panic（"multiple registrations"），没有
	// 「后者获胜」语义；该错误认知让 LLM_GATEWAY_USE_V2_PIPELINE 一开
	// 就 boot panic（245 生产实证：panic 展开 defer 时又卡死在
	// v2ShutdownPipeline 的连接池 Close，进程僵尸化、监听从未绑定）。
	v2DispatchEnabled := v2UsePipeline()
	if v2DispatchEnabled {
		slog.Info("v2 pipeline: LLM_GATEWAY_USE_V2_PIPELINE=true; 4 v1 endpoints will be Pipeline-wrapped")
	} else {
		slog.Info("v2 pipeline: flag not set; 4 v1 endpoints stay on v1 chatHandler (production default)")
	}

	// ── 2026-08-12: pre-stream retry wrapper (streamretry) ────────────
	// Wrap the v1 chat handler with internal/streamretry.DefaultStreamExecutor
	// so upstream 5xx / 429 / connection drops BEFORE the first byte are
	// retried server-side. The client stays connected via ": thinking:" SSE
	// comments emitted during backoff sleeps. Off by default; enable via
	// LLM_GATEWAY_STREAM_RETRY_ENABLED=true. The wrapper implements
	// http.Handler so it can replace chatHandler in mux.Handle() directly.
	chatRouteHandler := http.Handler(chatHandler)
	messagesRouteHandler := http.Handler(messagesHandler)
	responsesRouteHandler := http.Handler(responsesHandler)
	if cfg.StreamRetryEnabled {
		srCfg := streamretry.Config{
			MaxRetries:        cfg.StreamRetryMaxRetries,
			BaseDelayMs:       cfg.StreamRetryBaseDelayMs,
			MaxDelayMs:        cfg.StreamRetryMaxDelayMs,
			KeepaliveInterval: time.Duration(cfg.StreamRetryKeepaliveSecs) * time.Second,
			Enabled:           true,
		}
		if srCfg.MaxRetries < 0 {
			srCfg.MaxRetries = 3
		}
		if srCfg.BaseDelayMs <= 0 {
			srCfg.BaseDelayMs = 200
		}
		if srCfg.MaxDelayMs <= 0 {
			srCfg.MaxDelayMs = 5000
		}
		if srCfg.KeepaliveInterval <= 0 {
			srCfg.KeepaliveInterval = 10 * time.Second
		}
		wrapped := streamretry.NewDefaultStreamExecutor(chatHandler, srCfg)
		chatRouteHandler = wrapped
		messagesRouteHandler = streamretry.NewDefaultStreamExecutor(messagesHandler, srCfg)
		responsesRouteHandler = streamretry.NewDefaultStreamExecutor(responsesHandler, srCfg)
		slog.Info("stream_retry_enabled: chat handler wrapped with NewDefaultStreamExecutor",
			"max_attempts", srCfg.MaxRetries,
			"base_delay_ms", srCfg.BaseDelayMs,
			"max_delay_ms", srCfg.MaxDelayMs,
			"keepalive_interval", srCfg.KeepaliveInterval)
	}

	// ── 2026-11-14: Anomaly Detection Wrapper ────────────────────────────
	// 在 stream retry 之后、memora 预热之前包装异常检测器
	// 检测附件重发循环、请求频率异常、媒体/文本失衡
	if anomalyManager != nil {
		chatRouteHandler = wrapAnomalyDetector(chatRouteHandler, anomalyManager, securityEventSink, securityPatternCache)
		messagesRouteHandler = wrapAnomalyDetector(messagesRouteHandler, anomalyManager, securityEventSink, securityPatternCache)
		responsesRouteHandler = wrapAnomalyDetector(responsesRouteHandler, anomalyManager, securityEventSink, securityPatternCache)
		slog.Info("anomaly_detector: handlers wrapped",
			"endpoints", []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"})
	}

	// ── 2026-11-15: per-key 并发闸（限流统一按 key 轮）────────────────────
	// api_keys.rate_limit_concurrent 从「软告警放行」变真执法；全局资源兜底
	// 仍是 LargeIngress 并发槽（维度不同：按 key 配置 vs 进程保护）。
	// 2026-11-15 三点审计轮：① 装配身份回退解析器（embeddings/audio(STT/TTS)/
	// images/videos/count_tokens 不写 context memo，闸需自行 Verify 才能不
	// 空转——Verify cache-backed，handler 内的二次 Verify 是 map 命中）；
	// ② 扩面到全部「直连上游/独立鉴权」的数据面端点，同一 key 在任何端点
	// 适用同一把并发帽。refine/analyze/summarize/mcp **不包**：其 LLM 步
	// 环回 chat 面携带同一把 key，chat 闸已计一次，外层再包=双计并发槽
	//（与 authenticateNoRPM 的 RPM 不双计纪律同款）。
	// ③ gate 同时是分钟观测源（SnapshotAndResetMinute →
	// bg.KeyConcurrencyStatsWriter → api_key_concurrency_minute 迁移 965）。
	keyConcurrentGate := streaming.NewKeyConcurrentGate()
	{
		if keyVerifier != nil {
			keyConcurrentGate.SetVerifier(keyVerifier)
		}
		chatRouteHandler = keyConcurrentGate.Wrap(chatRouteHandler)
		messagesRouteHandler = keyConcurrentGate.Wrap(messagesRouteHandler)
		responsesRouteHandler = keyConcurrentGate.Wrap(responsesRouteHandler)
		slog.Info("key concurrent gate: handlers wrapped",
			"config_source", "api_keys.rate_limit_concurrent (explicit-only: NULL/0=uncapped, N=cap)",
			"routes", []string{"/v1/chat/completions", "/v1/completions", "/v1/messages", "/v1/responses",
				"/v1/messages/count_tokens", "/v1/embeddings", "/v1/audio/transcriptions", "/v1/audio/speech",
				"/v1/images/generations", "/v1/videos/generations"})
	}

	// ── 2026-11-15 三点审计轮③：per-key 并发分钟观测落库 ──────────────────
	// 每 ~60s 从并发闸取观测窗口样本（在飞/峰值/被拒/生效帽）UPSERT 进
	// api_key_concurrency_minute（迁移 965）。instance_id 取进程级常量
	//（rule 71 同源），蓝绿双槽各写各的行；空窗口零写；retention 7d 自清。
	// 启动条件 = 有 DB（观测写入不依赖 keyVerifier.Enabled，lite 模式下
	// 内存 key 的并发执法与观测仍有意义——批判式审计轮修正条件过严问题）。
	if dbConn != nil {
		keyConcurrencyStatsWriter := bg.NewKeyConcurrencyStatsWriter(dbConn.Pool(), func() []bg.KeyConcurrencySample {
			src := keyConcurrentGate.SnapshotAndResetMinute()
			out := make([]bg.KeyConcurrencySample, 0, len(src))
			for _, s := range src {
				out = append(out, bg.KeyConcurrencySample{
					KeyID: s.KeyID, InFlight: s.InFlight, PeakInFlight: s.PeakInFlight,
					Rejected: s.Rejected, Limit: s.Limit,
				})
			}
			return out
		}, instanceID)
		keyConcurrencyStatsWriter.Start(context.Background())
		defer keyConcurrencyStatsWriter.Stop()
		slog.Info("key concurrency stats writer: started",
			"interval", "60s (env LLM_GATEWAY_KEY_CONCURRENCY_STATS_INTERVAL)",
			"retention", "7d (env LLM_GATEWAY_KEY_CONCURRENCY_RETENTION)")
	}

	// P1-2③ W1/W3 memora 上下文预热（ADR memory-prewarm-injection）：
	// AI_SESSION_MANAGER_URL + ASM_PLUGIN_CONTEXT_TOKEN 双配时构造 client；
	// Redis client 可用时构造旁路 writer 与读侧。全部就绪 ⇒ 挂载
	// ChatHandler（预热 fire-and-forget + 门内租户注入）并启动 settings
	// → Gate 同步（memory.prewarm.enabled/tenant_allowlist，15s 热更上界）。
	// Gate 默认关 ⇒ 未灰度时数据面与未装配同形。
	var prewarmClient memoraprewarm.Client
	var prewarmWriter memoraprewarm.RedisSideWriter
	if pc := memoraprewarm.NewPrewarmHTTPClientFromEnv(); pc != nil {
		prewarmClient = pc
		if redisClientForCache != nil {
			prewarmWriter = memoraprewarm.NewRedisWriter(redisClientForCache.Client())
		}
		if prewarmWriter != nil {
			prewarmGate := memoraprewarm.NewGate()
			chatHandler.SetMemoraPrewarm(memoraprewarm.NewWiring(
				prewarmClient, prewarmWriter,
				memoraprewarm.NewRedisReader(redisClientForCache.Client()),
				prewarmGate, nil,
				// ★ 旁路写的 EXPIRE 必须用**会话 hash 自己的 TTL**（B-2）
				sessionTTL))
			go memoraprewarm.SyncGateFromSettings(context.Background(), prewarmGate, memoraprewarm.GateSyncInterval)
			slog.Info("memora prewarm wired (chat handler mount + settings gate sync)",
				"asm_url", os.Getenv("AI_SESSION_MANAGER_URL"))
		} else {
			slog.Info("memora prewarm client armed, writer missing (no redis)")
		}
	}

	// P0-3 M1 userscript capture 摄取（ADR userscript-capture-gateway-endpoint）：
	// LLM_GATEWAY_USERSCRIPT_CAPTURE_SECRET 非空才挂（未配置=能力不可用，
	// userscript 停发保留本地队列——契约行为要求）。身份层复用数据面
	// keyVerifier（Bearer api key → tenant）。
	if capSecret := os.Getenv("LLM_GATEWAY_USERSCRIPT_CAPTURE_SECRET"); capSecret != "" && dbConn != nil {
		captureHandler := userscriptcapture.NewHandler(userscriptcapture.HandlerConfig{
			Secret: capSecret,
			Keys:   keyVerifierAdapter{kv: keyVerifier},
			Store:  userscriptcapture.NewStore(userscriptcapture.PoolBeginner(dbConn.Pool().Begin)),
			// M2：同事务写 userscript.captured.v1（payload string 化喂
			// jsonb——SimpleProtocol 下 []byte 必炸，同 telemetry R11 注记）。
			OutboxWriter: func(ctx context.Context, tx pgx.Tx, envelope outbox.EventEnvelope) error {
				payloadJSON, err := json.Marshal(envelope.Payload)
				if err != nil {
					return err
				}
				_, err = tx.Exec(ctx, `
					INSERT INTO outbox_events (
						event_id, event_type, schema_version, tenant_id,
						aggregate_id, aggregate_version, occurred_at, payload, status
					) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'pending')
					ON CONFLICT (event_id) DO NOTHING`,
					envelope.EventID, envelope.EventType, envelope.SchemaVersion,
					envelope.TenantID, envelope.AggregateID, envelope.AggregateVersion,
					envelope.OccurredAt, string(payloadJSON))
				return err
			},
		})
		mux.Handle("/v1/userscript/captures", captureHandler)
		slog.Info("userscript capture endpoint enabled", "path", "/v1/userscript/captures")
	}

	// ★ 2026-11-18 根修（V2 开关一开必 panic，245 生产实证）：stdlib
	// http.ServeMux 对同一路径重复注册会直接 panic（"multiple registrations
	// for /v1/chat/completions"），**不存在**「后注册者获胜」的语义——
	// 下方 V2 块（v2DispatchHandler 包装）与这里的裸 v1 注册必须二选一。
	// V2 开启时这里跳过，由 V2 块统一注册包装版；count_tokens /
	// handoffs 等派生端点不经过 V2 包装，恒注册。
	if !v2DispatchEnabled {
		mux.Handle("/v1/chat/completions", chatRouteHandler)
		mux.Handle("/v1/completions", chatRouteHandler)
		mux.Handle("/v1/messages", messagesRouteHandler)
		mux.Handle("/v1/responses", responsesRouteHandler)
	}
	// 2026-09-21: Anthropic Messages token-count endpoint. Claude Code probes
	// it every context-management cycle; without the route the mux answered a
	// plain-text 404 that strict clients treat as a session-fatal error. The
	// handler answers with the same heuristic estimate the streaming bridge
	// writes into message_start.usage.input_tokens.
	mux.Handle("/v1/messages/count_tokens", keyConcurrentGate.Wrap(streaming.NewCountTokensHandler(chatHandler)))
	mux.HandleFunc("/v1/handoffs/confirm", chatHandler.HandleHandoffConfirmation)
	observeModality := func(handler http.Handler) http.Handler {
		if supplierAttemptRecorder == nil || requestLogger == nil {
			return handler
		}
		return streaming.ObserveModalityIngress(handler, requestLogger, telemetryClient.EmitContextAttrs)
	}
	if embeddingsHandler != nil {
		mux.Handle("/v1/embeddings", observeModality(keyConcurrentGate.Wrap(embeddingsHandler)))
	}
	// 2026-10-03 音频端点轮：OpenAI 兼容转写/合成 + MCP 面板。handler 仅在
	// 数据面鉴权可用（keyVerifier.Enabled）时构造，与 embeddings 同款门槛。
	if audioTranscriptionsHandler != nil {
		mux.Handle("/v1/audio/transcriptions", observeModality(keyConcurrentGate.Wrap(audioTranscriptionsHandler)))
	}
	if audioSpeechHandler != nil {
		mux.Handle("/v1/audio/speech", observeModality(keyConcurrentGate.Wrap(audioSpeechHandler)))
	}
	if audioMCPHandler != nil {
		mux.Handle("/v1/mcp", observeModality(audioMCPHandler))
	}
	// 2026-10-06 ASR 多模型轮：转写后处理二件套（LLM 步骤经环回 chat 面）。
	if audioTransformHandler != nil {
		mux.Handle("/v1/audio/refine", observeModality(audioTransformHandler))
		mux.Handle("/v1/audio/analyze", observeModality(audioTransformHandler))
	}
	// 2026-11-26 语音流式轮：级联语音会话。不包 keyConcurrentGate——
	// ASR/TTS 步走 audioService 自身的 8 路并发闸，LLM 步经环回 chat 面
	// 携带同一把调用方 key 已计一次并发；外层再包=双计（refine/analyze
	// 同款装配论证，见 audio_converse.go 头注）。
	if audioConverseHandler != nil {
		mux.Handle("/v1/audio/converse", observeModality(audioConverseHandler))
	}
	// 2026-10-26 多模态标准接口轮：文本加工三件套（LLM 编排经环回 chat 面）。
	if summarizeHandler != nil {
		mux.Handle("/v1/summarize", observeModality(summarizeHandler))
		mux.Handle("/v1/summarize/title", observeModality(summarizeHandler))
		mux.Handle("/v1/classify", observeModality(summarizeHandler))
	}
	// 2026-10-08 Phase C：OpenAI 兼容图/视频生成出口。
	if imagesGenerationsHandler != nil {
		mux.Handle("/v1/images/generations", observeModality(keyConcurrentGate.Wrap(imagesGenerationsHandler)))
	}
	if videosGenerationsHandler != nil {
		mux.Handle("/v1/videos/generations", observeModality(keyConcurrentGate.Wrap(videosGenerationsHandler)))
	}
	mux.Handle("/v1/models", modelsHandler)

	// audit-gateway-gemini (2026-07-13): Gemini native API endpoints.
	// Both /v1beta/models/{m}:generateContent and /v1/models/{m}:generateContent
	// shapes are routed through a single GeminiHandler which parses the
	// Gemini-native body via the IR layer, dispatches through ChatHandler,
	// and converts the response back to Gemini native format. This gives
	// Gemini clients full compatibility without a separate executor —
	// credentials, stickiness, retries, audit, telemetry all reuse the
	// OpenAI infrastructure via IR translation.
	geminiHandler := streaming.NewGeminiHandler(chatHandler)
	mux.Handle("/v1beta/models/", geminiHandler)
	mux.Handle("/v1/models/", geminiHandler) // also catch Gemini :generateContent on newer paths
	// 2026-10-27（Gemini 剩余登记项处置轮）: the Gemini NATIVE model list.
	//
	// A native Gemini client (google-genai SDK) lists models via
	// GET /v1beta/models and parses Google's shape
	// ({"models":[{"name":"models/…"}]}). The OpenAI-shaped /v1/models
	// answer would fail at the client's unmarshal step, far from the
	// cause ⇒ so the native path gets the native shape.
	//
	// ★ SAME data source as /v1/models (the routable-model query) — only
	// the wire shape differs; two sources would be two truths about
	// "what can this gateway serve".
	//
	// ★ "/v1/models" (no trailing slash) stays the OpenAI-shaped list: it
	// is the OpenAI SDK's contract and is already registered above. The
	// Gemini GA path therefore keeps pointing at the OpenAI-shaped list.
	mux.HandleFunc("/v1beta/models", modelsHandler.ServeGeminiModels)

	// Overlay the v2 Pipeline wrapper on top of the 4 v1 endpoints
	// when the flag is on. The wrapper is a Pipeline preflight
	// (tracing/security/audit/...) → chatHandler.ServeHTTP →
	// postflight. The 4 v1 handlers above stay registered as the
	// fallback inside v2DispatchHandler; the Pipeline re-routes
	// through them on a stage error or feature-flag off path.
	// ★ 2026-11-17 审计轮 P1：PI 智能体**独立于 V2 pipeline** 初始化。
	//
	//	原接线把 PI 错误收集器/分析器的构造放在
	//	`if v2DispatchEnabled { ... }` **里面** ⇒
	//	V2 pipeline 默认**关** ⇒ 这条链在生产**整条不存在**：
	//	  · Detector 拿不到 collector（检测失败不入队）；
	//	  · 管理 API 不注册 ⇒ 已上线的「PI 错误分析」页面**打不开**（404）。
	//	⇒ 提到 V2 块**外面**：管理面**常驻**（关着时是惰性壳，不落库），
	//	  而 Detector 的注入仍在 V2 块内做（那里才有 d）。
	//
	//	★ 数据面影响为零：采集默认关闭（LLMGatewayPIErrorCollectorEnabled），
	//	  collector.enabled=false ⇒ Collect 是空操作（不落攻击者原文）。
	if dbConn != nil && dbConn.Enabled() && dbConn.Pool() != nil {
		piSQLDB := stdlib.OpenDB(*dbConn.Pool().Config().ConnConfig)
		// ★ 2026-12-01 分析 key 回退共享 provider：PI 分析链与 session summary 链
		//   **共用同一个实例**——同一把备选 key、同一份 consumed 集（坏 key 两侧都
		//   防重）、同一份 5 分钟 TTL 缓存。nil 材料时 provider 仍安全空转
		//   （FallbackAnalysisKey 恒 ""）。
		//
		// ★★ 2026-12-02 12h 修订审计轮 P1-2 订正：★★
		//   此前本注释宣称「PI 分析链（initPIAgent 内部另建）与 session summary 链
		//   共用同一个实例」——**这是假的**：initPIAgent 当时**自己另建**了一个
		//   ⇒ 两份 consumed 集、两份缓存 ⇒ 「坏 key 两侧都防重」并未成立。
		//   ⇒ 现已把**本实例注入 initPIAgent**（★ 见 pi_agent_init.go 的
		//   sharedFallback 参数 ★）⇒ 注释与实现终于一致。
		analysisFallbackKeyProviderShared = newAnalysisFallbackKeyProvider(piSQLDB, keyring, fernetKey)
		// ★ 2026-11-18 审计轮 P1：有界关闭。
		//
		//	★ 2026-11-18 审计轮订正（假根因）：本注释此前断言
		//	「*sql.DB.Close 会等所有在途连接归还（底层 puddle Pool.Close
		//	卡 WaitGroup.Wait）」——**这是错的**：Go 1.27.4 stdlib
		//	database/sql.(*DB).Close 只关空闲连接，**不等在途查询**；
		//	本仓走 stdlib.OpenDB → pgx.ConnectConfig（裸 pgx，
		//	**不经 pgxpool/puddle**）⇒ 这条路径上根本等不到。
		//	「僵尸进程」的真实机制在 PGPublisher.Close() → pool.Close()
		//	（domains/analysis/bus/publisher.go）——那一半是对的。
		//	⇒ 此处的有界包装是**纵深防御**（未来换驱动实现时兜底）：
		//	boot 期主流程出错走 defer 清理时，后台任务（PI 检测器规则
		//	加载 / 采集器 worker）仍持连接 ⇒ 有界关闭保证清理路径必然
		//	返回，不把「崩溃 + systemd 自动拉起」拖成「进程不退出」。
		//	超时放弃并留痕：连接随进程退出由 OS 回收，
		//	代价远小于卡死整条 shutdown 路径。
		defer closeAnalysisSQLDBBounded(piSQLDB, analysisSQLDBCloseTimeout)
		// ★ 2026-11-17 第57增量 P1：PI 智能体的停机闭环。
		//   原实现 ctx=context.Background() 且 worker 返回值被丢弃 ⇒
		//   停机时 collector drain / worker 循环仍在跑，而 piSQLDB 的
		//   defer Close 已执行 ⇒ 关库后访问 + goroutine 泄漏。
		//   ⇒ 派生可取消 ctx + 保留 worker，停机段先 Stop 再 cancel
		//   （piAgentStopForShutdown，在 DB 关闭前执行）。
		piAgentCtx, piAgentCancel := context.WithCancel(context.Background())
		piCollector, piAnalyzer, piWorker := initPIAgent(piAgentCtx, piSQLDB, loadPIAgentConfig(), keyring, fernetKey, analysisFallbackKeyProviderShared)
		piAgentStopForShutdown = func() {
			if piWorker != nil {
				piWorker.Stop()
			}
			piAgentCancel()
		}
		if piCollector != nil {
			piErrorCollectorGlobal = piCollector
			piErrorAnalyzerGlobal = piAnalyzer
			piSQLDBGlobal = piSQLDB
			setPIAgentComponents(piCollector, piAnalyzer)
			// ★ 2026-11-20 PI 接入轮：输出守卫格式类拦截（tool_json_invalid /
			// redact_invalid / frame_encode_failed）投给 PI 智能体动态分析——
			// 这类事件此前只有 WARN 日志，零持久化零分析。collector 自带总开关
			// /深度闸/24h 去重（CollectAsync 非阻塞、满即丢），拦截反馈路径
			// 不受影响。分析模板见 error_analyzer.getOutputGuardBlockedTemplate
			//（归因 + 分受众继续建议；apply 面对这类事件恒 view-only）。
			piCollectorForSink := piCollector
			streaming.SetOutputGuardPISink(func(ctx context.Context, ev streaming.OutputGuardPIEvent) {
				tenant := ev.TenantID
				if tenant == "" {
					tenant = "default"
				}
				piCollectorForSink.CollectAsync(ctx, &promptinjection.CollectedError{
					ErrorType:    promptinjection.ErrorTypeOutputGuardBlocked,
					TenantID:     tenant,
					SessionID:    ev.SessionID,
					RequestID:    ev.RequestID,
					InputText:    ev.Evidence,
					ErrorMessage: ev.Reason,
					ErrorDetails: map[string]interface{}{
						"rule":        ev.Rule,
						"field":       ev.Field,
						"digest":      ev.Digest,
						"client_type": ev.ClientType,
						"degraded":    ev.Degraded,
					},
					Priority: 5,
				})
			})
			slog.Info("output guard PI analysis sink configured",
				"error_type", promptinjection.ErrorTypeOutputGuardBlocked)
		}

		// ★ 2026-11-20 错误处理手册轮：与 PI 智能体共用 piSQLDB（同一分析库
		//   连接面）与 piAgentCtx（停机时随 PI 智能体一起收口，先于 DB 关闭）。
		//   组件经进程内全局传给管理 API 注册点（worker 默认关：
		//   error_playbook.enabled=false ⇒ 惰性壳，管理面仍可用）。
		// ★ 任务 3（2026-11-21）：call_admin_api 闭集扩容——三条高频处置路由
		//   的依赖全部来自 main 作用域已有组件（缺项 ⇒ 路由不进闭集 ⇒
		//   归一化期 fail-fast）。变更类 POST ⇒ PI 自动执行过 0.80 置信度门。
		// ★ 2026-11-22 审计轮修正（P1-6）：**typed-nil 接口陷阱**。
		//	此前 `PlaybookDeps{IndexRefresh: autoIndexRefresher, CredibilityScan: modelCredibilityWorker}`
		//	把**可能为 nil 的具体指针**直接装进接口字段 ⇒ 即使指针是 nil，
		//	接口值也**非 nil** ⇒ `deps.X != nil` 判定为真 ⇒
		//	① 依赖缺项时路由**照样**进闭集（与「缺项 ⇒ 不进闭集 ⇒ 归一化期
		//	   fail-fast」的宣称**相反**）；
		//	② CredibilityScan 命中 nil 接收者时 `w.db` 取字段会 **panic**；
		//	③ IndexRefresh 命中 nil 接收者时 RefreshOnce 返回 (false, nil) ⇒
		//	   路由回 200「索引已刷新」——**什么都没刷却报成功**。
		//	⇒ 装配期显式判空后再装接口。
		pbDeps := PlaybookDeps{PluginController: pluginController}
		if autoIndexRefresher != nil {
			pbDeps.IndexRefresh = autoIndexRefresher
		}
		if modelCredibilityWorker != nil {
			pbDeps.CredibilityScan = modelCredibilityWorker
		}
		if adminHandler != nil {
			pbDeps.ForceRecoverCredential = adminHandler.ForceRecoverCredential
		}
		if pbStore, pbActions, pbEngine, _ := initErrorPlaybook(piAgentCtx, piSQLDB, pbDeps); pbStore != nil {
			errorPlaybookStoreGlobal = pbStore
			errorPlaybookActionsGlobal = pbActions
			errorPlaybookEngineGlobal = pbEngine
		}
	}

	var v2SecurityRegistry *security.Registry
	// 2026-11-20 会话分析闭环审计轮：V2 块是否已经启动 session.closed 消费循环
	//（EnableAnalysis env + summarizer 双条件）。独立闭链据此决定补挂还是全启。
	var v2SumChainStarted bool
	if v2DispatchEnabled {
		// Pass the engine in so the Pipeline's sensitive-word plugins scan with
		// the SAME instance the admin handler reloads. Assigning it to v2Deps
		// afterwards was a dead wire: buildV2DispatchPipeline had already run.
		if _, v2Deps, ok := v2DispatchMux(chatRouteHandler, messagesRouteHandler, responsesRouteHandler, swEngine); ok && v2Deps != nil {
			v2SecurityRegistry = v2Deps.SecurityRegistry

			// ★ 2026-11-23（N3 接线）：把**真实 provider 目录**注入 discovery
			// 阶段。★ 目录＝路由的权威候选查询（provider.Client.GetCandidates）
			// ⇒ ★ 与「路由会怎么选」同源、★ 不复制门槛、★ 不会漂移。
			// ★ providerClient 在这里已就绪（★ 它在 main() 早期创建、
			// ★ SetDB 在 dbConn 可用时完成）⇒ ★ 目录可用。
			// ★ 目录失败**不会中止管线**（★ advisory 契约）⇒ ★ 这里不判错。
			SetV2DispatchProviderCatalog(v2Deps, &routerDiscoveryCatalog{client: providerClient})

			// PR-V4-09 / PR-V4-10: 注入 DB pool + ApprovalManager + Publisher +
			// IntentStore 后再启动 Loop 和 Flusher。
			if dbConn != nil && dbConn.Pool() != nil {
				pool := dbConn.Pool()
				pub := bus.NewPGPublisher(pool, slog.Default())
				intentStore := assets.NewPGIntentAggregateStore(pool, slog.Default())
				// F-41 桥接（2026-11-13，docs/全面审计v3/2026-11-12/03 移交清单）：
				// 注入检测器按 EnhancedPIPlugin 同款 pgxpool→*sql.DB 桥接形态构建，
				// governance_prompt_injection stage 经 BindDetector 延迟绑定生效。
				// checker/summarizer 仍传 nil（output compliance hook 与会话摘要
				// 分别走既有 outputcompliance / session analytics 面，非 F-41 范围）。
				// 整条链在 LLM_GATEWAY_USE_V2_PIPELINE（默认关）之内——默认生产形态
				// 行为不变；detector 初始化失败仅降级（stage 空转），不阻断启动。
				var piDetector promptinjectionhooks.Detector
				piSQLDB := stdlib.OpenDB(*pool.Config().ConnConfig)

				if d, derr := promptinjection.NewDetector(piSQLDB); derr != nil {
					slog.Warn("prompt injection detector init failed; governance_prompt_injection stays no-op",
						"error", derr)
					_ = piSQLDB.Close()
				} else {
					piDetector = piDetectorAdapter{core: d}
					// ★ 2026-11-18 PI 分析管理面优化轮：记录在役 detector，
					//	供管理面「应用修复」改规则后热刷新（RefreshRules
					//	此前零生产调用方——改库不刷新 ⇒「修了 ≠ 生效」）。
					piDetectorCoreGlobal = d
					// ★ 2026-11-18 审计轮 P1：检测链已接线
					//	（⇒ 采集队列**有生产者**）——管理面据此区分
					//	「队列为空」与「没有生产者」。
					piDetectionChainWired = true
					// ★ 2026-11-18 审计轮 P1：把**判官端点解析器**接上线。
					//
					//	此前 LLMDetectionEngine.SetEngineResolver 零调用方
					//	⇒ resolver 恒 nil ⇒ 判官层每次调用都返回
					//	「endpoint resolver not wired」⇒ 判官层从不产出结论
					//	（且 fail_closed 默认 false ⇒ 只落一条 Warn 就放行）。
					//	⇒ 注入实现（cmd/gateway/pi_engine_resolver.go）：
					//	  base_url ← 凭据的 provider；model ← provider_models
					//	  的出站模型名（退回 canonical_name）；api_key ← 解密凭据。
					d.SetLLMEngineResolver(newPIEngineResolver(piSQLDB, keyring, fernetKey))
					v2Deps.AnalysisSQLDBs = append(v2Deps.AnalysisSQLDBs, piSQLDB) // 随 v2ShutdownPipeline 统一关闭

					// ★ 2026-11-17 审计轮 P1：把**已在 V2 块外构造好的**采集器
					//   注入 Detector（检测失败现场入队）。
					//
					//   ★ 采集/分析的**装配**（opt-in、外部分析端点、队列深度闸、
					//     批大小）统一在 V2 块外的 initPIAgent 里完成 ——
					//     否则 V2 关时整条链不存在（管理面 404）。
					if piErrorCollectorGlobal != nil {
						d.SetErrorCollector(piErrorCollectorGlobal)
					}
				}
				SetV2DispatchAnalysisResources(v2Deps, pool, approvalMgr, pub, intentStore, piDetector, nil, nil, fpSlotRedis)
			}
			StartV2DispatchAnalysisLoop(v2Deps)
			// 2026-11-20 闭环审计轮：记录 V2 侧是否真的启动了 session.closed
			// 消费循环（独立闭链据此去重，避免双跑）。
			v2SumChainStarted = v2Deps.Config.EnableAnalysis && v2Deps.SessionSummarizer != nil
			defer v2ShutdownPipeline(v2Deps)
			mux.Handle("/v1/chat/completions", v2DispatchHandler(v2Deps, chatRouteHandler))
			mux.Handle("/v1/completions", v2DispatchHandler(v2Deps, chatRouteHandler))
			// /v1/messages and /v1/responses internally call
			// chatHandler.ServeHTTP, so the selected route handlers retain
			// stream-retry wrapping when enabled.
			mux.Handle("/v1/messages", v2DispatchHandler(v2Deps, messagesRouteHandler))
			mux.Handle("/v1/responses", v2DispatchHandler(v2Deps, responsesRouteHandler))
			slog.Info("v2 pipeline: 4 v1 endpoints overridden with Pipeline wrappers")
		}
	}

	// ★ 2026-11-20 会话分析闭环审计轮（P1）：独立启动
	//   「提示词合并总结 → 元数据 final → 项目归属 → 会话关闭」链。
	//
	//   此前整条链寄生在 LLM_GATEWAY_USE_V2_PIPELINE 块内（211 生产实测该
	//   开关关闭 ⇒ 链不存在），且 session.closed 事件全仓无发布者 ⇒ 三条
	//   hook 订阅空事件类型，生产空转。修法三件：
	//   ① 本入口与 V2 管线开关解耦（211 不开 V2 也能跑）；
	//   ② bg.SessionLifecycleWorker 接活为会话关闭的事实判定器（此前零接线
	//      且 UPDATE 引用不存在的列 ⇒ 42703，session_dim 全 'active'）；
	//   ③ 消费循环 → SessionSummaryWorker → GenerateRollingSummary →
	//      closeHooks（元数据 final + 项目归属）。
	//   总闸 = settings session_analytics.enabled（默认 false，热更）；V2 已
	//   启动同款循环时只补挂 lifecycle worker 不双跑。停机走
	//   StopSessionAnalyticsCloseChain（shutdown 序列）。
	var sessionLifecycleWorker *bg.SessionLifecycleWorker
	if dbConn != nil && dbConn.Enabled() {
		sessionLifecycleWorker = StartSessionAnalyticsCloseChain(dbConn.Pool(), fpSlotRedis, v2SumChainStarted, analysisFallbackKeyProviderShared)
	}

	// 2026-10-18: 实时拓扑「在用插件」清单。v2 管线开启时读治理注册中心；
	// 关闭（默认）时回退报告 v1 数据面真实装配的守卫（脱敏检测器/敏感词/
	// 输出合规，见 topology_plugins_wiring.go）。external 注册中心未配插件
	// 目录时为 nil —— 对应清单为空；端点只在完全没装配时才走 degraded 信封。
	if adminHandler != nil {
		adminHandler.SetTopologyPlugins(topologyPluginsAdapter{
			builtin:   v2SecurityRegistry,
			external:  pluginRegistry,
			swEngine:  swEngine,
			sanitizer: sanitizePatternDetector,
		})
	}

	if sessionMgr != nil {
		sessionHandler := session.NewHandler(sessionMgr)
		if keyVerifier.Enabled() {
			sessionHandler.SetAuth(sessionAuthAdapter{kv: keyVerifier})
		}
		// Track C (2026-06-18): wire the pending response cache.
		// The adapter lives in main.go (the only place that can
		// import both sessions and pending without a cycle). nil
		// pendingStore leaves the endpoint returning 503 gracefully.
		if pendingStore != nil {
			sessionHandler.SetPendingStore(newPendingStoreAdapter(pendingStore))
		}
		mux.Handle("/v1/sessions", sessionHandler)
		mux.Handle("/v1/sessions/", sessionHandler)
		mux.Handle("/v1/gw/sessions", sessionHandler)
		mux.Handle("/v1/gw/sessions/", sessionHandler)
		slog.Info("session endpoints enabled", "paths", []string{"/v1/sessions", "/v1/gw/sessions"})
	}

	// ── GoalRun 状态端点（§0-F2 修复后挂载，hosted-task-delegation-design
	// §6.1）：KeyVerifier 归属校验已接入（SetAuth），tenant 取自验证结果而非
	// X-Tenant-ID 头，store nil 时 503 fail-closed。
	if keyVerifier.Enabled() {
		goalRunHandler.SetAuth(goalrunAuthAdapter{kv: keyVerifier})
	}
	mux.Handle("/v1/goal-runs", goalRunHandler)
	mux.Handle("/v1/goal-runs/", goalRunHandler)
	slog.Info("goal run status endpoint enabled", "path", "/v1/goal-runs/{id}", "auth", keyVerifier.Enabled())

	// ── Hosted task delegation (P0, hosted-task-delegation-design §6.1) ──
	// 前端只对接网关：委托/查询/结果/取消走 /v1/hosted-tasks 门面；执行真相
	// 在 ACC（dispatch 同键重放，租约/围栏由 ACC+companion 持有）；通知经
	// 签名回调 + 拉取兜底。Opt-in：LLM_GATEWAY_HOSTED_TASKS_ENABLED=true
	// 且 PG 可用（§6.0 跨仓库门禁：companion 常驻 + ACC/Memora JWT）。
	if cfg.HostedTasks.Enabled {
		if dbConn == nil || !dbConn.Enabled() || dbConn.Pool() == nil {
			slog.Warn("hosted task delegation enabled but PostgreSQL unavailable; endpoints not mounted")
		} else {
			htStore := hostedtask.NewStore(dbConn.Pool())
			htACC := hostedtask.NewACCClient(cfg.HostedTasks.ACCBaseURL, cfg.HostedTasks.ACCToken,
				cfg.HostedTasks.ACCRuntimeID, nil)
			// 回调 url/secret 的 AES-GCM keyring：专用 key 优先，回退凭据
			// keyring 派生（§9：secret 加密存储）。nil → 带回调的委托 503
			// fail-closed（不落明文），deliverer 跳过认领。
			htCallbackKey := cfg.HostedTasks.CallbackEncKey
			if htCallbackKey == "" {
				htCallbackKey = cfg.CredentialEncryptionKey
			}
			var htKeyring *secret.Keyring
			if kr, krErr := secret.KeyringFromEnv(cfg.SecretKey, htCallbackKey); krErr == nil {
				htKeyring = kr
			} else {
				slog.Warn("hosted task delegation: no callback encryption keyring; callback-carrying delegations will be rejected",
					"error", krErr)
			}
			htHandler := hostedtask.NewHandler(htStore, hostedtaskAuthAdapter{kv: keyVerifier},
				hostedtask.Config{
					Workspaces:        cfg.HostedTasks.Workspaces,
					Model:             cfg.HostedTasks.Model,
					TimeoutSeconds:    cfg.HostedTasks.TimeoutSeconds,
					DefaultDeadline:   time.Duration(cfg.HostedTasks.DefaultDeadlineSeconds) * time.Second,
					MaxDeadline:       time.Duration(cfg.HostedTasks.MaxDeadlineSeconds) * time.Second,
					CallbackAllowlist: cfg.HostedTasks.CallbackAllowlist,
				}, htKeyring, slog.Default())
			htReconciler := bg.NewHostedTaskReconciler(bg.HostedTaskReconcilerConfig{
				Store: htStore,
				ACC:   htACC,
				Callbacks: hostedtask.CallbackDeps{
					Store:     htStore,
					Deliverer: hostedcallback.NewDeliverer(10*time.Second, cfg.HostedTasks.CallbackAllowlist),
					Keyring:   htKeyring,
					Logger:    slog.Default(),
				},
				Interval:           time.Duration(cfg.HostedTasks.ReconcileIntervalSeconds) * time.Second,
				DispatchRetryAfter: time.Duration(cfg.HostedTasks.DispatchRetryAfterSeconds) * time.Second,
			})
			htHandler.SetACCCancel(htReconciler.CancelOnACC)
			htReconciler.Start(context.Background())
			defer htReconciler.Stop()
			mux.Handle("/v1/hosted-tasks", htHandler)
			mux.Handle("/v1/hosted-tasks/", htHandler)
			slog.Info("hosted task delegation enabled",
				"paths", []string{"/v1/hosted-tasks"},
				"acc_configured", htACC.Configured(),
				"callback_keyring", htKeyring != nil,
				"workspaces", len(cfg.HostedTasks.Workspaces))
		}
	}

	// ── Config reload endpoint ──────────────────────────────────────────
	//
	// NET-003 fix:
	//   1. 必须 admin token（LLM_GATEWAY_ADMIN_API_KEY），未授权返回 401
	//   2. 错误响应脱敏：只返回通用 "config reload failed"，详细 err 保留
	//      在服务端 slog 日志（供运维排查）
	//   3. 成功响应保持 {status: ok}
	if configFile != "" {
		configPath := configFile
		reloadHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if err := cfgStore.ReloadFile(configPath); err != nil {
				slog.Error("config: hot-reload failed", "path", configPath, "error", err)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				//nolint:errcheck // HTTP write error non-recoverable
				json.NewEncoder(w).Encode(map[string]string{"status": "error", "error": "config reload failed"})
				return
			}
			slog.Info("config: hot-reload succeeded", "path", configPath)
			w.Header().Set("Content-Type", "application/json")
			//nolint:errcheck // HTTP write error non-recoverable
			json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		})
		mux.Handle("/admin/config/reload",
			middleware.NewAdminTokenMiddleware(cfg.AdminAPIKey).Wrap(reloadHandler))
		slog.Info("config: hot-reload endpoint enabled (admin auth required)", "path", configFile)
	}

	// Static files / SPA fallback
	if staticHandler != nil {
		mux.Handle("/", staticHandler)
		slog.Info("serving Vue SPA", "dir", cfg.StaticDir)
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				//nolint:errcheck // HTTP write error non-recoverable
				//nolint:errcheck // HTTP write error non-recoverable
				w.Write([]byte(fmt.Sprintf(`{"service":"llm-gateway-go","version":"%s","git_sha":"%s","build_seq":"%s"}`,
					Version(), GitCommit(), BuildNumber())))
				return
			}
			http.NotFound(w, r)
		})
	}

	// Admin API routes
	if adminHandler != nil {
		slog.Info("CHECKPOINT: before admin RegisterRoutes")
		adminHandler.RegisterRoutes(mux)
		// /api/admin/prompt-injection/* — 策略、规则、引擎、Canary、严重度矩阵、检测日志。
		if promptInjectionHandler != nil {
			promptInjectionHandler.RegisterRoutes(mux)
			slog.Info("prompt-injection API registered")
		}
		// /api/admin/pi-analysis/* — PI 错误分析管理 API（2026-11-17）
		if piErrorCollectorGlobal != nil && piSQLDBGlobal != nil {
			piAnalysisHandler := admin.NewPIAnalysisHandler(
				piErrorCollectorGlobal,
				piErrorAnalyzerGlobal,
				piSQLDBGlobal,
				dbConn.Pool(),
				cfg.SecretKey,
			)
			piAnalysisHandler.RegisterRoutes(mux, "/api/admin/pi-analysis")
			// ★ 2026-11-18 审计轮 P1：把「检测链是否接线」暴露给管理面，
			//	否则队列恒空会被读成「没有错误发生」。
			piAnalysisHandler.SetDetectionChainWired(piDetectionChainWired)
			// ★ 2026-11-18 PI 分析管理面优化轮：把「应用修复 → 规则热刷新」
			//	接上（在役 detector 的构造点在 v2 pipeline 段，早于本注册点，
			//	经 piDetectorCoreGlobal 传递）。未开 v2 pipeline 时为 nil ⇒
			//	修复仍可应用（落库），刷新跳过并在重启后生效。
			piAnalysisHandler.SetRuleRefresher(func() error {
				if piDetectorCoreGlobal == nil {
					return errors.New("prompt injection detector not wired; rules reload deferred to restart")
				}
				return piDetectorCoreGlobal.RefreshRules()
			})
			// ★ 2026-11-25 取证轮：取证采集面（分析前取证 + 按需取证端点）与
			//	复测用的在线检测器（判官复查要走它的端点解析器；未开 V2 时为 nil ⇒
			//	该复测项如实报不可用，其余复测项不受影响）。
			piEvidenceGatherer := admin.NewPIEvidenceGatherer(piSQLDBGlobal)
			piAnalysisHandler.SetEvidenceGatherer(piEvidenceGatherer)
			piAnalysisHandler.SetReplayJudge(piDetectorCoreGlobal)
			if piErrorAnalyzerGlobal != nil {
				piErrorAnalyzerGlobal.SetEvidenceProvider(piEvidenceGatherer)
			}
			slog.Info("pi-analysis API registered")
		}
		// /api/admin/error-playbook/* — 错误处理手册（2026-11-20）：
		// 手册 CRUD / 手动执行 / 执行留痕 / 按快照回滚 / 手动分析 / 统计。
		// 自动化（worker/自动分析/自动执行）由 initErrorPlaybook 装配
		//（默认关：error_playbook.enabled=false）。
		if errorPlaybookStoreGlobal != nil {
			pbHandler := admin.NewErrorPlaybookHandler(
				errorPlaybookStoreGlobal,
				errorPlaybookEngineGlobal,
				errorPlaybookActionsGlobal,
				dbConn.Pool(),
				cfg.SecretKey,
			)
			pbHandler.RegisterRoutes(mux, "/api/admin/error-playbook")
			slog.Info("error-playbook API registered")
		}
		// /api/admin/output-compliance/* — 策略、关键词、复核队列、反馈、统计。
		if outputComplianceHandler != nil {
			outputComplianceHandler.RegisterRoutes(mux)
			slog.Info("output-compliance API registered")
		}
		// Routing health check endpoints (2026-07-10)
		if dbConn != nil && dbConn.Enabled() {
			healthCheckHandler := admin.NewHealthCheckHandler(dbConn.Pool())
			healthCheckHandler.RegisterRoutes(mux)
			slog.Info("health-check API registered")

			// Self-check admin endpoints (2026-07-12)
			selfCheckHandler := admin.NewSelfCheckHandler(dbConn.Pool())
			if selfCheckWorker != nil {
				selfCheckHandler.SetWorker(selfCheckWorker)
			}
			// 2026-08-18: under the new probe mode the legacy featured-model
			// worker is retired, so the 自检 trigger gets a real path — fan a
			// node_probe task out to every credential bound to the model via
			// the durable queue (same executor as /api/admin/probe/tasks).
			// Lifecycle-disabled credentials are included on purpose: a manual
			// self-check is exactly how operators gather evidence to re-enable.
			if probeQueue != nil {
				pq, pool := probeQueue, dbConn.Pool()
				selfCheckHandler.SetProbeEnqueue(func(ctx context.Context, model string) (int, error) {
					if model == "" {
						return 0, fmt.Errorf("model is required")
					}
					rows, err := pool.Query(ctx, `
						SELECT DISTINCT cmb.credential_id, COALESCE(c.tenant_id, 'default')
						FROM credential_model_bindings cmb
						JOIN provider_models pm ON pm.id = cmb.provider_model_id
						JOIN credentials c ON c.id = cmb.credential_id
						JOIN providers p ON p.id = c.provider_id
						WHERE pm.raw_model_name = $1
						  AND COALESCE(c.status, 'active') = 'active'
						  AND COALESCE(c.manual_disabled, FALSE) = FALSE
						  AND COALESCE(p.enabled, TRUE) = TRUE
						  AND COALESCE(p.manual_disabled, FALSE) = FALSE
						LIMIT 50`, model)
					if err != nil {
						return 0, fmt.Errorf("list bound credentials: %w", err)
					}
					type boundCred struct {
						id     int64
						tenant string
					}
					var creds []boundCred
					for rows.Next() {
						var bc boundCred
						if err := rows.Scan(&bc.id, &bc.tenant); err == nil {
							creds = append(creds, bc)
						}
					}
					rows.Close()
					if err := rows.Err(); err != nil {
						return 0, err
					}
					enqueued := 0
					for _, bc := range creds {
						credID, tenantID := bc.id, bc.tenant
						_, inserted, err := pq.Enqueue(ctx, bg.ProbeQueueTask{
							CredentialID: credID,
							TenantID:     tenantID,
							RawModel:     model,
							Command:      "node_probe",
							Mode:         "multi_round",
							Priority:     80,
							MaxAttempts:  7,
							// CHECK constraint allows request_failure|periodic|
							// external_async|admin|integrity_probe_planner;
							// "selfcheck" would reject every enqueue.
							Source:   "admin",
							DedupKey: bg.BuildProbeDedupKey("node_probe", credID, model),
						})
						if err != nil {
							return enqueued, err
						}
						if inserted {
							enqueued++
						}
					}
					return enqueued, nil
				})
			}
			adminMw := newAdminMiddleware(dbConn.Pool(), cfg.SecretKey)
			superAdminMw := newSuperAdminMiddleware(dbConn.Pool(), cfg.SecretKey)
			selfCheckHandler.RegisterRoutes(mux, adminMw, superAdminMw)
			// 2026-07-23: 系统监测 REST 端点（systemMonitor 已通过 SetSystemMonitor 注入）。
			adminHandler.RegisterSystemMonitorRoutes(mux, adminMw, superAdminMw)
			slog.Info("self-check API registered")
			// 存储优化方案 v2 S2：dual_read_validator 对账端点（plan §4 S2）。
			// GET /api/admin/sessions/{id}/dual-read —— turns vs _request_logs
			// 行级等值（§8-C 集合差 + §8-D 计费合计 + 字段漂移样本）。
			NewDualReadValidator(dbConn.Pool()).RegisterRoutes(mux, adminMw)
		}
		// 2026-06-23 Phase 3: wire candidate_failure_monitor alert ring.
		if candidateFailureMonitor != nil {
			adminHandler.SetCandidateFailureHandlers(candidateFailureMonitor.RecentAlerts)
		}
		slog.Info("CHECKPOINT: after admin RegisterRoutes - admin API enabled")
	}

	// ── 运维平台 API (Phase 1-8) ───────────────────────────────────────
	// Licensing, Fault Management, Auto-update, Center Ops, VibeCoding
	if dbConn != nil && dbConn.Enabled() {
		// 创建 Echo 实例用于运维平台路由
		e := echo.New()
		e.Logger = slog.Default()

		// Customer-facing routes must use a separate Echo instance. Echo's
		// e.Use middleware applies to every route in the instance, so mounting
		// public customer routes on the admin instance would still require JWT.
		customerEcho := echo.New()
		customerEcho.Logger = slog.Default()

		jwtSecret := resolveJWTSecret(os.Getenv("LLM_GATEWAY_JWT_SECRET"), cfg.SecretKey)
		// ★ 2026-10-27（r1039 后续轮，§8 第 9 条）：把连接池交给中间件，
		// 让 Echo 侧也能做「改密即吊销」探测（此前只有 ServeMux 侧有）。
		// pool 为 nil 时探测 fail-open（放行），不会把管理面锁死。
		jwtMiddleware := newJWTMiddleware(jwtSecret, dbConn.Pool())
		e.Use(jwtMiddleware)

		// 2026-07-21: 受限模式中间件必须在 jwtMiddleware 之前注册，
		// 这样受限请求会先被白名单检查拦截，避免无效的 JWT 校验。
		// 中间件内部已经包含 /api/healthz 等健康检查的放行逻辑。
		if gRestrictedMode {
			slog.Warn("enabling restricted mode middleware — only license/health/public endpoints are reachable")
			e.Pre(licensing.RestrictedModeMiddleware())
		}

		requireSuperAdmin := newRequireSuperAdminMiddleware()

		if jwtSecret == "" {
			slog.Warn("JWT secret not configured — admin Echo routes will reject requests")
		}

		pool := dbConn.Pool()

		// Phase 2: Licensing (License管理)
		licensingStore := licensing.NewPgxStore(pool)

		// Where the v2 grace-period FailureMarker lives. We use the
		// same path the offline / token-refresh enforcement path uses
		// so the grace and the daemon agree on where state is rooted.
		// Default path mirrors the offline license check; can be
		// overridden via LLM_GATEWAY_LICENSE_DATA_DIR for tests.
		licenseDataDir := os.Getenv("LLM_GATEWAY_LICENSE_DATA_DIR")
		if licenseDataDir == "" {
			licenseDataDir = "/var/lib/kx-gateway"
		}

		// 从配置加载 License 加密密钥
		licensingCrypto := &licensing.CryptoConfig{
			JWTSecret:     []byte(jwtSecret),
			DefaultExpiry: 24 * time.Hour,
		}
		if cfg.LicensePrivateKey != "" {
			key, err := licensing.LoadPrivateKeyFromPEM(cfg.LicensePrivateKey)
			if err != nil {
				slog.Error("failed to load license RSA private key", "error", err)
			} else {
				licensingCrypto.PrivateKey = key
				slog.Info("license RSA private key loaded")
			}
		} else {
			slog.Warn("LLM_GATEWAY_LICENSE_PRIVATE_KEY not set — license signing disabled")
		}
		publicKeyConfigured := false
		if cfg.LicensePublicKey != "" {
			key, err := licensing.LoadPublicKeyFromPEM(cfg.LicensePublicKey)
			if err != nil {
				slog.Error("failed to load license RSA public key", "error", err)
			} else {
				licensingCrypto.PublicKey = key
				publicKeyConfigured = true
				slog.Info("license RSA public key loaded")
			}
		} else {
			slog.Warn("LLM_GATEWAY_LICENSE_PUBLIC_KEY not set — license verification disabled")
		}
		if cfg.LicenseAESKey != "" {
			licensingCrypto.AESKey = []byte(cfg.LicenseAESKey)
			slog.Info("license AES key loaded")
		} else {
			slog.Warn("LLM_GATEWAY_LICENSE_AES_KEY not set — offline activation encryption disabled")
		}
		licensingValidator := licensing.NewValidator(licensingCrypto, licensingStore)
		licensingDeviceManager := licensing.NewDeviceManager(licensingStore, licensingValidator)
		licensingActivator := licensing.NewActivator(licensingCrypto, licensingStore, licensingDeviceManager)
		licensingOffline := licensing.NewOfflineManager(licensingCrypto, licensingStore)
		licensingHandler := licensing.NewAdminHandler(licensingStore, licensingCrypto, licensingActivator, licensingOffline, licensingValidator)
		adminGroup := e.Group("/api/admin", requireSuperAdmin)
		licensingHandler.RegisterRoutes(adminGroup)
		licensing.RegisterModuleRoutes(adminGroup, licensingStore)
		registerRoutingOptMLRoutes(adminGroup) // P2.5: GET /api/admin/routing-opt/ml
		slog.Info("Phase 2: Licensing API enabled (/api/admin/licenses, /api/admin/modules)")

		// 2026-07-13: Customer-facing license endpoints. Unauthenticated by
		// design — the customer must query status & activate before any
		// admin login. Mounted under /api/system/license/ on the same mux.
		licensingCustomerAPI := licensing.NewCustomerAPI(licensingStore, licensingActivator, licensingOffline)
		licensingCustomerAPI.SetTrialAuthorityURL(os.Getenv("LICENSE_AUTHORITY_URL"))
		customerLicenseGroup := customerEcho.Group("/api/system/license")
		customerLicenseGroup.Use(noAuthCustomerMiddleware())
		licensingCustomerAPI.RegisterRoutes(customerLicenseGroup)
		licensingCustomerAPI.RegisterTelemetryPreferenceRoutes(e.Group("/api/tenant/telemetry-preference"))

		// First-boot bootstrap: status / fingerprint / activate / activate-quick (issue+import).
		licensingBootstrap := licensing.NewBootstrapHandler(licensingValidator, licensingActivator, licensingOffline, licensingStore, publicKeyConfigured)
		customerBootstrapGroup := customerEcho.Group("/api/system/bootstrap")
		customerBootstrapGroup.Use(noAuthCustomerMiddleware())
		licensingBootstrap.RegisterRoutes(customerBootstrapGroup)
		slog.Info("Bootstrap API enabled (/api/system/bootstrap/*)")

		// v2 Phase 3B-1: License health endpoints for ops dashboards
		// (DaemonHealth snapshot + grace state). No auth — these
		// expose only metadata about the licensing subsystem itself.
		licensing.NewLicenseHealthHandler(licenseDataDir, licensing.DefaultGracePeriod).RegisterHealthRoutes(customerLicenseGroup)
		slog.Info("Phase 3B-1: License health endpoints enabled (/api/system/license/health, /api/system/license/status)")

		// Phase 3: Fault Management (故障自愈)
		faultStore := fault.NewPgxStore(pool)
		faultActionExecutor := fault.NewActionExecutor()
		faultRuleEngine := fault.NewRuleEngine(faultStore, faultActionExecutor)
		faultDetector := fault.NewDetector(faultStore, faultRuleEngine)
		faultHandler := fault.NewAdminHandler(faultStore, faultDetector, faultRuleEngine)
		faultHandler.RegisterRoutes(adminGroup.Group("/faults"))
		slog.Info("Phase 3: Fault Management API enabled (/api/admin/faults/*)")

		// Phase 4: Auto-update (自动升级)
		//
		// ★ 2026-11-16 自更新链路补全：
		//   旧实现在这里硬编码 /usr/local/bin + /var/backups + /var/lib，
		//   与本仓真实部署布局（/opt/llm-gateway-go）完全不符；且 AdminAPI 从未
		//   调用过 downloader/installer ⇒ 「点击安装升级」根本没有入口。
		//   现在：路径/服务名/迁移命令全部可配置（默认对齐真实部署），
		//   安装执行器 + 远端版本检索器（自动提醒）一并接线。
		autoupdateRuntime := setupAutoupdate(pool, adminGroup, currentGatewayVersionProvider())
		if autoupdateRuntime != nil {
			autoupdateRuntime.api.RegisterRoutes(adminGroup.Group("/releases"))
			slog.Info("Phase 4: Auto-update API enabled (/api/admin/releases/*)",
				"config", describeAutoupdateEnv(loadAutoupdateConfig()))
			startAutoupdateChecker(context.Background(), autoupdateRuntime)
		}

		// 2026-07-13: Customer-facing upgrade endpoints. Read-only — actual
		// upgrade execution stays on /api/admin/releases/*. These allow the
		// customer's browser to see "an update is available" before login.
		//
		// ★ 2026-11-16：原先另有 `/api/admin/autoupdate/*` 一套重复注册（同一组
		//   handler 挂在两个前缀下 = 双真源路由；前端只用 /api/admin/releases）。
		//   已删除重复注册，保留单一权威路径。
		if autoupdateRuntime != nil && autoupdateRuntime.customerAPI != nil {
			customerUpgradeGroup := customerEcho.Group("/api/system/upgrade")
			customerUpgradeGroup.Use(noAuthCustomerMiddleware())
			autoupdateRuntime.customerAPI.RegisterRoutes(customerUpgradeGroup)
			slog.Info("Phase 4: Customer upgrade API enabled (/api/system/upgrade/*)")
		}
		slog.Info("Phase 4: Customer upgrade API enabled (/api/system/upgrade/*)")

		// Phase 5: Center Ops (中心运维)
		centerStore := center.NewPgxStore(pool)
		centerServer := center.NewServer(centerStore)
		centerAPI := center.NewAdminAPI(centerServer, centerStore)
		centerAPI.RegisterRoutes(adminGroup.Group("/center"))
		slog.Info("Phase 5: Center Ops API enabled (/api/admin/center/*)")

		// Phase 7: VibeCoding
		vibecodingStore := vibecoding.NewPgxStore(pool)
		vibecodingProjectManager := vibecoding.NewProjectManager(vibecodingStore)
		vibecodingSessionManager := vibecoding.NewSessionManager(vibecodingStore)
		vibecodingReviewManager := vibecoding.NewReviewManager(vibecodingStore)
		vibecodingAPI := vibecoding.NewAdminAPI(vibecodingProjectManager, vibecodingSessionManager, vibecodingReviewManager)
		vibecodingAPI.RegisterRoutes(adminGroup.Group("/vibecoding"))
		tenantops.NewHandler(pool).RegisterRoutes(e.Group("/api/tenant", jwtMiddleware))
		slog.Info("Phase 7: VibeCoding API enabled (/api/admin/vibecoding/*)")

		// Phase 8: Distribution was here. The whole distribution/ package has
		// been retired to _to_be_deleted/distribution-v1/ (B1 of the maintain
		// migration). The /api/downloads/*, /api/donations/*,
		// /api/public/offline-activation/* and /llm-gateway-go/* (artifact)
		// paths are now served by ai-native-maintain via the
		// newMaintainGatewayHandler reverse proxy registered in B0, which also
		// tags those legacy prefixes with a Deprecation header.
		slog.Info("Phase 8: Distribution retired to maintain (see _to_be_deleted/distribution-v1/)")

		// 将 Echo 挂载到 http.ServeMux
		mux.Handle("/api/admin/", e)
		mux.Handle("/api/tenant/", e)
		// Customer-facing endpoints use an Echo instance without the admin JWT
		// middleware. Keep this mount separate from the admin instance so public
		// activation and status checks remain reachable before login.
		mux.Handle("/api/system/license/", customerEcho)
		mux.Handle("/api/system/upgrade/", customerEcho)
		mux.Handle("/api/system/bootstrap/", customerEcho)
		slog.Info("运维平台 API 已注册 (4 modules via Echo bridge; distribution → maintain)")
	}

	slog.Info("CHECKPOINT: before middleware chain")
	// wrapAdmin wraps a handler with admin JWT/API-key authentication.
	// Used for Phase 2/3 admin endpoints registered outside RegisterRoutes.
	var wrapAdmin func(http.HandlerFunc) http.HandlerFunc
	var adminPool *pgxpool.Pool
	if dbConn != nil {
		adminPool = dbConn.Pool()
		wrapAdmin = newWrapAdmin(adminPool, cfg.SecretKey)
	}
	requestJourneyWrapAdmin := newWrapAdmin(adminPool, cfg.SecretKey)
	requestJourneyAPI := admin.NewRequestJourneyAPI(journeyQueryService)
	mux.HandleFunc("/api/admin/request-journeys/queues", requestJourneyWrapAdmin(requestJourneyAPI.ServeHTTP))
	mux.HandleFunc("/api/admin/request-journeys/", requestJourneyWrapAdmin(requestJourneyAPI.ServeHTTP))
	// A2 量具出库（2026-10-11）：自禁用位与永久拒绝计数此前只活在 Stats()
	// 里且无生产读方；未启用报告器时端点回 {"enabled":false}。lite（无 db）
	// 模式 wrapAdmin 为 nil，与其他 admin 注册点同口径跳过。
	if wrapAdmin != nil {
		mux.HandleFunc("/api/admin/anomaly-reporter/stats", wrapAdmin(handleAnomalyReporterStats(anomalyReporter)))
	}
	journalSnapshotAPI := admin.NewJournalSnapshotAPI(journalSnapshotStore)
	journalSnapshotAPI.RegisterRoutes(mux, requestJourneyWrapAdmin)
	slog.Info("request journey admin API enabled",
		"routes", []string{"GET /api/admin/request-journeys/queues", "GET /api/admin/request-journeys/{id}", "GET /api/admin/dispatch/journal/{tenant}/{request_id}"})
	if dbConn != nil && dbConn.Enabled() {
		attemptQualityAPI := admin.NewAttemptQualityAPIWithPool(dbConn.Pool())
		mux.HandleFunc("/api/admin/quality/attempts", requestJourneyWrapAdmin(attemptQualityAPI.ServeHTTP))
		slog.Info("attempt quality admin API enabled", "route", "GET /api/admin/quality/attempts")
	}

	var wrapSessionAnalytics func(http.HandlerFunc) http.HandlerFunc
	if dbConn != nil {
		pool := dbConn.Pool()
		secret := cfg.SecretKey
		wrapSessionAnalytics = newWrapSessionAnalytics(pool, secret)
	}

	// ── 会话分析系统（981 物化视图族）───────────────────────────────────
	//
	// ★ 这个包此前**从未被任何地方 import** ⇒ RegisterRoutes 从未被调用
	//   ⇒ /api/admin/session-analytics/{overview,user-ranking} 在网关里根本不存在。
	//   也就是说：Phase 2 的后端代码是**死代码**——单测全绿、代码齐备，
	//   但线上没有任何一条路径能走到它（仓内教训：单测打不穿"从未接线"）。
	//   本次把路由真正接到 mux 上。
	//
	// ★ 为什么用 stdlib.OpenDB 而不是直接用 pgxpool：本包的查询层用
	//   database/sql（*sql.DB），与仓内 pi_analysis 线的做法一致
	//   （piSQLDB := stdlib.OpenDB(*pool.Config().ConnConfig)）。
	//
	// ★ 与 Echo 挂载共存：mux.Handle("/api/admin/", e) 是**子树**模式，
	//   而 /api/admin/session-analytics/overview 是**精确**模式 ⇒ Go 的
	//   ServeMux 里精确模式优先 ⇒ 请求不会被 Echo 抢走，也不会 panic
	//   （ServeMux 只禁止**同一**模式重复注册）。
	//
	// ★★★ 2026-11-20 211 部署事故（真·生产日志）：上面那句"不会 panic"
	//   **只对 Echo 子树成立**，对本 mux 上**已存在的精确模式**不成立：
	//
	//	旧族（2026-07-07 用户画像）早就注册了
	//	  /api/admin/session-analytics/users （admin/handler.go:1334）
	//	而本包首版按设计文档也注册了同名路径
	//	⇒ 同一 ServeMux 上重复注册 ⇒ panic("conflicts with pattern")
	//	⇒ main.go 的 panic 兜底 ⇒ 进程退出(1)
	//	⇒ 蓝绿候选槽起不来 ⇒ 部署 120s 就绪探测失败 ⇒ 回退
	//	⇒ 新端点永远上不了线（且旧槽零影响 ⇒ 现场看起来"只是没发上去"）
	//
	//	⇒ 路径清单是 SSOT（sessionanalytics.RoutePaths），
	//	  且由 cmd/gateway/session_analytics_routes_guard_test.go
	//	  在**生产同形的 mux**上钉死（扫全仓已注册路径 ⇒ 撞车即红）。
	//	⇒ 通用式：★ 路由冲突的后果不是"某个端点 404"，是**整个网关起不来**；
	//	  可达性钉测必须在"生产同形的 mux"上做，空 mux 上的钉测等于没钉。
	if dbConn != nil && dbConn.Enabled() && dbConn.Pool() != nil {
		saSQLDB := stdlib.OpenDB(*dbConn.Pool().Config().ConnConfig)
		defer closeAnalysisSQLDBBounded(saSQLDB, analysisSQLDBCloseTimeout)
		sessionanalytics.RegisterRoutes(mux, saSQLDB, wrapAdmin)
		slog.Info("session analytics admin API enabled",
			"routes", sessionanalytics.RoutePaths)
	}

	// ── 质量画像更新器（先创建，后续启动和注册 API）───────────────────
	var profileUpdater *quality.ProfileUpdater
	if dbConn != nil && dbConn.Enabled() {
		profileUpdater = quality.NewProfileUpdater(
			dbConn.Stdlib(),
			quality.WithUpdateInterval(1*time.Hour),
			quality.WithUpdateTimeout(5*time.Minute),
		)
	}

	// Phase 2: Meta-tools API routes
	if dbConn != nil && dbConn.Enabled() {
		metaHandler := metatools.NewHandler(dbConn.Pool())
		metaAPI := admin.NewMetaToolsHandler(metaHandler)
		mux.HandleFunc("/api/meta-tools/definitions", wrapAdmin(metaAPI.GetMetaToolDefinitions))
		mux.HandleFunc("/api/meta-tools/categories", wrapAdmin(metaAPI.ListCategories))
		mux.HandleFunc("/api/meta-tools/load", wrapAdmin(metaAPI.LoadTools))
		slog.Info("Phase 2 meta-tools API enabled (/api/meta-tools/*)")
	}

	// Phase 3: Tool Registry Admin API routes
	if toolRegistryAPI != nil && wrapAdmin != nil {
		mux.HandleFunc("/api/admin/tools/reload", wrapAdmin(toolRegistryAPI.HandleReload))
		mux.HandleFunc("/api/admin/tools/list", wrapAdmin(toolRegistryAPI.HandleList))
		mux.HandleFunc("/api/admin/tools/get", wrapAdmin(toolRegistryAPI.HandleGet))
		slog.Info("Phase 3 tool registry admin API enabled (/api/admin/tools/*)")
	}

	// ── 质量画像 API ───────────────────────────────────────────────────
	if dbConn != nil && dbConn.Enabled() && profileUpdater != nil {
		qualityHandler := handlers.NewQualityHandler(dbConn.Stdlib(), profileUpdater)
		mux.Handle("/api/quality/", qualityHandler)
		slog.Info("质量画像 API 已启用", "routes", []string{
			"GET /api/quality/summary",
			"GET /api/quality/providers/:id",
			"GET /api/quality/ranking",
			"POST /api/quality/providers/:id/recalculate",
		})
	}

	// Phase 3.4: Tool Policy Admin API routes
	if dbConn != nil && toolRegistry != nil {
		policyAPI := admin.NewPolicyAPI(dbConn.Pool(), toolRegistry)
		mux.HandleFunc("/api/admin/policies", wrapAdmin(policyAPI.HandleCreate))
		mux.HandleFunc("/api/admin/policies/list", wrapAdmin(policyAPI.HandleList))
		mux.HandleFunc("/api/admin/policies/delete", wrapAdmin(policyAPI.HandleDelete))
		mux.HandleFunc("/api/admin/policies/check", wrapAdmin(policyAPI.HandleCheck))
		slog.Info("Phase 3.4 tool policy admin API enabled (/api/admin/policies/*)")

		// Phase 3.3: Usage Statistics API
		statsAPI := admin.NewUsageStatsAPI(dbConn.Pool())
		mux.HandleFunc("/api/admin/tools/stats", wrapAdmin(statsAPI.HandleStats))
		mux.HandleFunc("/api/admin/tools/top", wrapAdmin(statsAPI.HandleTopTools))
		slog.Info("Phase 3.3 tool usage stats API enabled (/api/admin/tools/stats, /top)")

		// Phase 3.5: Session Compare & Handoff API
		// compareAPI was hoisted to function scope for the canonical plugin
		// turns route (registered earlier). If adminHandler was nil at that
		// point (canon block skipped), compareAPI is still nil — construct it
		// here so the admin /api/admin/session-compare route still works.
		if compareAPI == nil {
			compareAPI = admin.NewSessionCompareAPI(dbConn.Pool())
		}
		mux.HandleFunc("/api/admin/session-compare", wrapAdmin(compareAPI.HandleCompare))
		handoffAPI := admin.NewHandoffAPI(dbConn.Pool())
		mux.HandleFunc("/api/admin/session-handoff", wrapAdmin(handoffAPI.HandleHandoff))
		// Phase 3.6 (2026-07-09): Handoff logs read-only endpoints.
		// /api/admin/handoff/logs[/{id}] + /api/admin/handoff/stats — supply
		// operator UI with the trigger history written by the new handoff hook
		// (domains/hooks/handoff/trigger_hook.go).
		handoffLogsAPI := admin.NewHandoffLogsHandler(dbConn.Pool())
		handoffLogsAPI.RegisterRoutes(mux, wrapAdmin)
		slog.Info("Phase 3.5 session compare & handoff API enabled (/api/admin/session-compare, /session-handoff)")
		slog.Info("Phase 3.6 handoff logs API enabled (/api/admin/handoff/logs, /stats)")

		// 会话迁移方案：Session Export / Import / Pack API
		// GET  /api/admin/session-export?id=<gw_session_id>&tenant=<t>      导出迁移包
		// POST /api/admin/session-export/import?tenant=<t>                  导入迁移包到 staging
		// GET  /api/admin/session-export/pack?id=<pack_id>&tenant=<t>       拉取已导入的迁移包
		exportAPI := admin.NewSessionExportAPI(dbConn.Pool())
		mux.HandleFunc("/api/admin/session-export", wrapAdmin(exportAPI.ServeHTTP))
		mux.HandleFunc("/api/admin/session-export/import", wrapAdmin(exportAPI.ServeHTTP))
		mux.HandleFunc("/api/admin/session-export/pack", wrapAdmin(exportAPI.ServeHTTP))
		slog.Info("session migration API enabled (/api/admin/session-export{,/import,/pack})")

		// Phase 3.5: Session List & Detail API
		// NOTE (2026-07-06): removed duplicate registration here. admin/handler.go
		// already registers /api/admin/sessions via handleListSessions + handleSessionSubrouter
		// (which is a strict superset including detail, cred-rotations, stop, recover,
		// annotation, etc.). Keeping both caused ServeMux panic at startup.

		// Phase 4: Session Analytics API (会话全景分析)
		if adminHandler != nil {
			mux.HandleFunc("/api/admin/session-analytics", wrapSessionAnalytics(adminHandler.HandleSessionAnalyticsList))
			mux.HandleFunc("GET /api/admin/session-analytics/v2/filter-options", wrapSessionAnalytics(adminHandler.HandleSessionFilterOptionsV2))
			mux.HandleFunc("/api/admin/session-analytics/", wrapSessionAnalytics(adminHandler.RouteSessionAnalytics))
			mux.HandleFunc("/api/admin/session-clusters", wrapSessionAnalytics(adminHandler.HandleSessionClustersList))
			mux.HandleFunc("/api/admin/session-clusters/", wrapSessionAnalytics(adminHandler.RouteSessionClusters))
			// Task T1.1: 时间序列分析端点 (2026-07-06)
			mux.HandleFunc("/api/admin/session-analytics/activity", wrapSessionAnalytics(adminHandler.HandleActivityTrend))
			mux.HandleFunc("/api/admin/session-analytics/cost-trend", wrapSessionAnalytics(adminHandler.HandleCostTrend))
			mux.HandleFunc("/api/admin/session-analytics/latency-trend", wrapSessionAnalytics(adminHandler.HandleLatencyTrend))
			mux.HandleFunc("/api/admin/session-analytics/health-trend", wrapSessionAnalytics(adminHandler.HandleHealthTrend))

			slog.Info("Phase 4 session analytics API enabled (/api/admin/session-analytics)")

			// Task T1.3: 会话健康评分后台 worker (2026-07-06)
			// 每小时扫描 last_request_at < now-1h 且 health_score IS NULL 的会话，
			// 批量计算并写入 session_summaries.health_score/grade/outcome。
			// 缺失此 worker 则未主动停止的会话永远不会有健康分。
			if dbConn != nil {
				healthWorker := bg.NewSessionHealthWorker(dbConn.Pool())
				healthWorker.Start(context.Background())
				slog.Info("session health worker started (hourly)")
			}

			// Phase 3.11: Anomaly Harvester (TTL cleanup + fault-event bridge).
			if dbConn != nil {
				ahCfg := streaming.DefaultAnomalyHarvesterConfig()
				anomalyHarvester = streaming.NewAnomalyHarvester(dbConn.Pool(), ahCfg)
				anomalyHarvester.Start()
				slog.Info("anomaly harvester started (phase 3.11)",
					"cleanup_interval", ahCfg.CleanupInterval,
					"retention_days", ahCfg.RetentionDays,
					"bridge_interval", ahCfg.BridgeInterval)
			}

			// 2026-07-28: model integrity (per-request signal + 7-day
			// fingerprint drift worker). Default-on. The recorder
			// runs at 10% sample for non-critical events; critical
			// events (secrets leaked, model swap confirmed) are
			// always recorded.
			if dbConn != nil {
				integrityRecorder := integrity.NewPoolRecorder(
					dbConn.Pool(),
					integrity.LoadSampleRatioFromEnv(0.1),
				)
				// C 方案：采样前挂钩 —— high/critical model_mismatch 即使被
				// sampleRatio 丢行，仍异步触发独立可信度 ScanNode。
				// 闭包捕获后赋值的 modelCredibilityWorker（本节前已构造）。
				integrityNotify := &integrity.NotifyRecorder{
					Inner: integrityRecorder,
					Notify: func(ev integrity.Event) {
						if modelCredibilityWorker == nil || ev.CredentialID == nil {
							return
						}
						model := strings.TrimSpace(ev.RawModel)
						if model == "" {
							model = strings.TrimSpace(ev.OutboundModel)
						}
						if model == "" {
							return
						}
						modelCredibilityWorker.NotifyIntegrityAnomaly(
							int64(*ev.CredentialID),
							model,
							ev.ProviderCode,
							string(ev.AnomalyType),
							"integrity_live",
						)
					},
				}
				integrityDetector := integrity.NewDetector(integrityNotify)
				integrityAdapter := integrity.NewExecutorAdapter(integrityDetector)
				routingExec.IntegrityDetector = integrityAdapter
				chatHandler.SetIntegrityDetector(integrityAdapter)

				// 被动时序指纹基线（2026-11-09 模型指纹验证增强轮，迁移 955）：
				// worker 一体承担 handler 两端（factory/sink）+ 周期 Flush。
				// 环境开关默认开（LLM_GATEWAY_PASSIVE_BASELINE=off 关闭——
				// 关闭 ⇒ SetPassiveTiming 不接线 ⇒ 零热路径开销）。
				if os.Getenv("LLM_GATEWAY_PASSIVE_BASELINE") != "off" {
					passiveWorker := bg.NewPassiveBaselineWorker(
						modelcredibility.NewStore(dbConn.Pool()), 0)
					chatHandler.SetPassiveTiming(passiveWorker, passiveWorker)
					passiveWorker.Start(context.Background())
					defer passiveWorker.Stop()
				} else {
					// 关闭态也要留正面证据：否则「零基线行」既可能是
					// 没流量，也可能是有人显式关掉了采集。
					slog.Info("passive baseline worker disabled",
						"env", "LLM_GATEWAY_PASSIVE_BASELINE=off")
				}

				// Fingerprint drift: 1h tick, 7-day window, 20+
				// samples, 80% dominant ratio (env overrides).
				// 2026-07-28 rewrite: baseline vs current comparison
				// with integrity_fingerprint_baseline dedup; synthetic
				// traffic (self_check / node_probe / active_probe /
				// integrity_probe / credential_selfcheck) is filtered
				// out of the sample.
				fpd := bg.NewIntegrityFingerprintDrift(dbConn.Pool())
				fpd.SetCredibilityOnDrift(func(credID int64, rawModel string) {
					if modelCredibilityWorker == nil {
						return
					}
					modelCredibilityWorker.NotifyIntegrityAnomaly(
						credID, rawModel, "", "fingerprint_drift", "integrity_fp_drift",
					)
				})
				fpd.Start(context.Background())
				integrityDriftWorker = fpd

				// Integrity event → fault_events bridge. Critical rows
				// past the age threshold bridge immediately; high rows
				// bridge per-cluster after a count threshold. Reuses
				// the same advisory-lock pattern as the legacy
				// AnomalyHarvester so concurrent gateway instances
				// do not double-bridge the same rows.
				ihCfg := bg.DefaultIntegrityHarvesterConfig()
				integrityHarvester = bg.NewIntegrityHarvester(dbConn.Pool(), ihCfg)
				integrityHarvester.Start(context.Background())

				// Integrity probe planner: durable queue producer that
				// watches unresolved model_mismatch / fingerprint_drift
				// events and enqueues a single deduped integrity_verify
				// task per (cred, model). Requires probe_queue to be
				// enabled so we have a consumer; otherwise we skip.
				if probeQueue != nil {
					ipCfg := bg.DefaultIntegrityProbePlannerConfig()
					integrityProbePlanner = bg.NewIntegrityProbePlanner(dbConn.Pool(), probeQueue, ipCfg)
					integrityProbePlanner.Start(context.Background())
					slog.Info("integrity probe planner started (2026-07-28)",
						"interval", ipCfg.Interval,
						"dedup_window", ipCfg.DedupWindow,
					)
				} else {
					slog.Info("integrity probe planner disabled: probe_queue feature flag off")
				}

				slog.Info("integrity detector + drift + harvester + planner started (2026-07-28)")
			}
		}

		// Task T1.4: Usage Cost Enhanced API 注册已在 admin/handler.go:572 完成
		// (避免与 admin 包的双重注册 panic, 与 33d9d4fe fix 同型)

		// Phase 3.6: Credential Success Rate Management (2026-06-23)
		mux.HandleFunc("/api/admin/credential-success-rates", wrapAdmin(admin.HandleCredentialSuccessRates(dbConn.Pool())))
		mux.HandleFunc("/api/admin/credential-success-rates/reset", wrapAdmin(admin.HandleResetCredentialSuccessRate(dbConn.Pool())))
		slog.Info("Phase 3.6 credential success rate management enabled (/api/admin/credential-success-rates)")

		// A4 Phase 1 (2026-08-07): Context Window Calibration API
		// Allows manual override of model context_window when providers mis-declare (虚标)
		contextWindowHandler := admin.NewContextWindowCalibrationHandler(dbConn.Pool())
		contextWindowHandler.RegisterRoutes(mux, wrapAdmin)
		slog.Info("A4 Phase 1 context window calibration enabled (/api/admin/models/context-window/{id})")

		// 2026-08-11 (479): V2 多层队列调度实时快照（Tier-3 显示与统计）。
		mux.HandleFunc("/api/admin/dispatch/queues", wrapAdmin(handleDispatchQueues))
		mux.HandleFunc("/api/admin/dispatch/waterfall", wrapAdmin(handleDispatchWaterfall))
		mux.HandleFunc("/api/admin/dispatch/waterfall/request/", wrapAdmin(handleDispatchWaterfallByRequest))
		// v6 G-Ⅳ (2026-08-27): 分维成员索引（模型/凭据/供应商）查询。
		mux.HandleFunc("/api/admin/dispatch/dimensions", wrapAdmin(handleDispatchDimensions))
		// V6-W1.6 R10（2026-08-27 范围修正）：按请求查分维成员归属；执行轨迹
		// (AttemptJournal) 通过 tenant/request-scoped journal snapshot 端点查询。
		mux.HandleFunc("/api/admin/dispatch/request-dimensions/", wrapAdmin(handleDispatchRequestDimensions))
		slog.Info("dispatch_v2 queue snapshot enabled (/api/admin/dispatch/queues, /waterfall, /dimensions, /request-dimensions/{request_id})")

		// D2 (2026-08-07): Cache Metrics API
		// Unified cache observability for semantic/prefix/delta/kv/session_state layers
		cacheMetricsHandler := admin.NewCacheMetricsHandler(dbConn.Pool())
		cacheMetricsHandler.RegisterRoutes(mux, wrapAdmin)
		slog.Info("D2 cache metrics API enabled (/api/admin/cache-metrics/summary, /timeline)")

		// M5 (2026-08-07): Session Archive API
		// Archival of old inactive session_summaries to reduce active table size
		sessionArchiver := sessionarchive.NewArchiver(dbConn.Pool())
		sessionArchiveHandler := admin.NewSessionArchiveHandler(sessionArchiver)
		sessionArchiveHandler.RegisterRoutes(mux, wrapAdmin)
		slog.Info("M5 session archive API enabled (/api/admin/session-archive/trigger, /stats)")

		// C7 (2026-08-07): Compression Preview API
		// Dry-run compression pipeline: reports what would happen to a given body
		compressionPreviewHandler := admin.NewCompressionPreviewHandler()
		compressionPreviewHandler.RegisterRoutes(mux, wrapAdmin)
		slog.Info("C7 compression preview API enabled (/api/admin/compression/preview)")

		// Phase 3.6.5 (2026-07-24): Sessions V2 Detail & Summary API
		// Provides session detail query from gateway.session_* tables and LLM-powered session summary
		sessionDetailAPI := admin.NewSessionDetailV2API(dbConn.Pool())
		sessionSummaryAPI := admin.NewSessionSummaryV2API(dbConn.Pool())
		// 2026-09-29 (审计二十一轮): 注入真实 LLM 摘要链路（Handler.
		// SessionSummaryLLMCaller，与 session title 同一 admin LLM 任务管线）。
		// 此前端点内是写死 localhost:8080/gpt-4o-mini 的占位桩，生产必败
		// 静默落入字节截断伪摘要。
		if adminHandler != nil {
			sessionSummaryAPI.SetLLMCaller(adminHandler.SessionSummaryLLMCaller())
		}
		mux.HandleFunc("/api/admin/sessions/detail", wrapAdmin(sessionDetailAPI.ServeHTTP))
		mux.HandleFunc("/api/admin/sessions/summary", wrapAdmin(sessionSummaryAPI.ServeHTTP))
		// R69 audit: list v2（9f62818c5 落地的信封化列表端点）此前无生产
		// 构造点——/api/admin/sessions/list 被 /sessions/ 子树路由吞成
		// sessionID="list"（sessionforensics --from 模式因此必 404）。精确
		// pattern 优先于子树，挂载即闭合该契约；鉴权/租户钉扎在 handler 内。
		sessionListV2API := admin.NewSessionListV2API(dbConn.Pool())
		mux.HandleFunc("/api/admin/sessions/list", wrapAdmin(sessionListV2API.ServeHTTP))
		slog.Info("Phase 3.6.5 sessions v2 API enabled (/api/admin/sessions/detail, /summary, /list)")

		// Phase 3.7 (A3-1): Agent Registry API (Track A APIHub)
		agentsAPI := admin.NewAgentsHandler(apihubSvc)
		mux.HandleFunc("/api/agents", wrapAdmin(agentsAPI.List))
		mux.HandleFunc("/api/agents/stats", wrapAdmin(agentsAPI.Stats))
		mux.HandleFunc("/api/agents/health", wrapAdmin(agentsAPI.Health))
		mux.HandleFunc("/api/agents/", func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/link") && r.Method == http.MethodPost:
				wrapAdmin(agentsAPI.Link)(w, r)
			case strings.HasSuffix(r.URL.Path, "/neighbors") && r.Method == http.MethodGet:
				wrapAdmin(agentsAPI.Neighbors)(w, r)
			case r.Method == http.MethodGet:
				wrapAdmin(agentsAPI.Get)(w, r)
			default:
				http.NotFound(w, r)
			}
		})
		slog.Info("Phase 3.7+6 agent registry API enabled (/api/agents, /:id, /:id/link, /:id/neighbors, /stats)")

		// Phase 3.8 (2026-06-28): Probe Health Dashboard API
		adminHandler.RegisterProbeDashboardRoutes(mux, wrapAdmin)
		slog.Info("Phase 3.8 probe health dashboard API enabled (/api/admin/probe/*)")

		// Model status page — 24h traffic availability (Statuspage-style).
		//
		// ★ 2026-10-21（R72 轮）：本调用点曾被**合并静默冲掉**——
		//   引入提交 0174ec0aa 把它放在 RegisterProbeDashboardRoutes 旁边，
		//   而合并提交 d2cbaf88b 的 main.go 改动里只有一行
		//   `- adminHandler.RegisterModelStatusRoutes(mux, wrapAdmin)`，
		//   **没有对应的新增** ⇒ handler 与注册函数都还在，路由却没了。
		//   后果：/api/admin/model-status 恒 404（实测于本机 8782）。
		//   该缺陷不会让任何现有测试变红（没有测试断言「端点存在」），
		//   所以只能靠「注册函数有调用点」这条静态门兜住（见
		//   admin/admin_route_mount_test.go）。
		adminHandler.RegisterModelStatusRoutes(mux, wrapAdmin)
		slog.Info("model status API enabled (/api/admin/model-status)")

		// Phase 3.9 (2026-07-02, Task D2): Approval Request Query API
		// Provides REST API for querying, approving, and rejecting approval requests
		// with statistics support. Complements the existing admin approval handlers.
		if approvalMgr != nil {
			approvalAPI := api.NewApprovalHandler(approvalMgr, api.NewAdminAuthAdapter())
			mux.HandleFunc("/api/v1/approvals/", func(w http.ResponseWriter, r *http.Request) {
				// Route to appropriate handler based on path suffix
				path := r.URL.Path
				switch {
				case strings.HasSuffix(path, "/approve"):
					wrapAdmin(approvalAPI.ApproveApproval)(w, r)
				case strings.HasSuffix(path, "/reject"):
					wrapAdmin(approvalAPI.RejectApproval)(w, r)
				case strings.HasSuffix(path, "/resume"):
					wrapAdmin(adminHandler.HandleApprovalResume)(w, r)
				case strings.Contains(path, "/approvals/") && !strings.HasSuffix(path, "/approvals/"):
					wrapAdmin(approvalAPI.GetApproval)(w, r)
				default:
					http.NotFound(w, r)
				}
			})
			mux.HandleFunc("/api/admin/approvals", wrapAdmin(approvalAPI.ListApprovals))
			mux.HandleFunc("/api/admin/approvals/stats", wrapAdmin(approvalAPI.GetApprovalStats))
			slog.Info("Phase 3.9 approval query API enabled (/api/v1/approvals/*, /api/admin/approvals/stats)")

			// DingTalk approval callback (钉钉机器人审批回调)
			// 签名校验密钥优先读取 dingtalk_bot.* 模块设置，回退到环境变量，
			// 保证模块开关与配置真正控制回调验签。
			dingSignSecret := os.Getenv("DINGTALK_SIGN_SECRET")
			if dingSignSecret == "" {
				dingSignSecret = os.Getenv("DINGTALK_APP_SECRET")
			}
			if cfg, ok := dingTalkConfigFromSettings(); ok {
				if cfg.SignSecret != "" {
					dingSignSecret = cfg.SignSecret
				} else if cfg.AppSecret != "" {
					dingSignSecret = cfg.AppSecret
				}
			}
			if dingSignSecret != "" {
				// P0-2: 传入 redis 客户端用于 event_id 重放去重（SETNX event_id → HMAC(body)，TTL ≥ 2h）。
				// redisClientForCache 为 nil 时 handler 内部跳过重放保护（仅 dev 环境）。
				var dingRedisClient *redis.Client
				if redisClientForCache != nil {
					dingRedisClient = redisClientForCache.Client()
				}
				api.RegisterDingTalkRoutes(mux, approvalMgr, dingSignSecret, dingRedisClient)
				slog.Info("dingtalk approval callback enabled (/api/webhooks/dingtalk/approval-callback)",
					"replay_dedup_enabled", dingRedisClient != nil)
			} else {
				slog.Warn("DINGTALK_SIGN_SECRET not set, dingtalk approval callback disabled")
			}
		}

		// Phase 4 (2026-11-15): Plugin Registry Initialization
		// Initialize plugin-based architecture supporting Native (PostgreSQL) and Casdoor providers.
		// Enables runtime switching between authentication/user/tenant/approval providers.
		//
		// ★ 2026-11-27 12h 审计轮（P1-F 合一收口）：此前这里无条件
		//   initializePluginRegistry 再造一个新实例——SwitchConfig 热切换只
		//   改到本实例（PUT/审批面），登录面 adminHandler 持有的 authRegistry
		//   （3601 行装配）是另一个实例 ⇒ 「登录面立即生效」只兑现了审批面，
		//   登录面要等重启。改为复用已装配的 authRegistry（同一实例贯穿
		//   登录面/PUT 面/审批面）；仅在 authRegistry 尚未装配时兜底自建
		//   （老装配块未命中的部署形态）。
		var pluginRegistry *authplugin.Registry
		if dbConn != nil && dbConn.Enabled() && redisClientForCache != nil {
			if authRegistry != nil {
				pluginRegistry = authRegistry
				slog.Info("plugin registry: reusing auth registry instance (login/admin/PUT faces unified)")
			} else {
				var err error
				pluginRegistry, err = initializePluginRegistry(dbConn.Pool(), redisClientForCache.Client(), cfg.SecretKey)
				if err != nil {
					slog.Error("failed to initialize plugin registry", "error", err)
					// Continue without plugin registry - handlers will fall back to legacy implementations
				} else {
					slog.Info("plugin registry initialized successfully")
				}
			}
		}

		// Phase 3.10 (2026-07-03, Task D1): Approval Configuration Management API
		// Provides REST API for managing approval configuration, approvers, and rules.
		// Enables tenant admins to configure approval workflows.
		if dbConn != nil && dbConn.Enabled() && redisClientForCache != nil {
			approvalStore := approval.NewPGApprovalStore(dbConn.Pool(), redisClientForCache.Client())
			approvalConfigMgr := approval.NewConfigManager(approvalStore, redisClientForCache.Client())

			// Use plugin-aware handler if registry is available, otherwise fall back to legacy
			var approvalConfigHandler *admin.ApprovalConfigHandler
			if pluginRegistry != nil {
				approvalConfigHandler = admin.NewApprovalConfigHandlerWithRegistry(pluginRegistry, approvalConfigMgr)
			} else {
				approvalConfigHandler = admin.NewApprovalConfigHandler(approvalConfigMgr)
			}

			// Configuration endpoints
			// (2026-07-03 fix) Changed path from /api/admin/tenants/ to
			// /api/admin/tenant-approval-config/ to avoid conflict with the
			// legacy tenant handler at admin/handler.go:407 which also
			// owns /api/admin/tenants/. Both paths map to the same URL
			// pattern in net/http.ServeMux, so registering both caused
			// a runtime panic during startup (caught by the new recover
			// in main's top-level defer).
			mux.HandleFunc("/api/admin/tenant-approval-config/", func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				switch {
				case strings.Contains(path, "/approval-config/stats"):
					wrapAdmin(approvalConfigHandler.GetConfigStats)(w, r)
				case strings.Contains(path, "/approval-config") && r.Method == http.MethodGet:
					wrapAdmin(approvalConfigHandler.GetConfig)(w, r)
				case strings.Contains(path, "/approval-config") && r.Method == http.MethodPut:
					wrapAdmin(approvalConfigHandler.UpdateConfig)(w, r)
				case strings.Contains(path, "/approvers/") && r.Method == http.MethodPut:
					wrapAdmin(approvalConfigHandler.UpdateApprover)(w, r)
				case strings.Contains(path, "/approvers/") && r.Method == http.MethodDelete:
					wrapAdmin(approvalConfigHandler.DeleteApprover)(w, r)
				case strings.Contains(path, "/approvers") && r.Method == http.MethodGet:
					wrapAdmin(approvalConfigHandler.GetApprovers)(w, r)
				case strings.Contains(path, "/approvers") && r.Method == http.MethodPost:
					wrapAdmin(approvalConfigHandler.AddApprover)(w, r)
				case strings.Contains(path, "/approval-rules/") && r.Method == http.MethodDelete:
					wrapAdmin(approvalConfigHandler.DeleteRule)(w, r)
				case strings.Contains(path, "/approval-rules") && r.Method == http.MethodGet:
					wrapAdmin(approvalConfigHandler.GetRules)(w, r)
				case strings.Contains(path, "/approval-rules") && r.Method == http.MethodPost:
					wrapAdmin(approvalConfigHandler.AddRule)(w, r)
				default:
					http.NotFound(w, r)
				}
			})
			slog.Info("Phase 3.10 approval configuration API enabled (/api/admin/tenant-approval-config/{id}/approval-config, /approvers, /approval-rules)")

			// Phase 4 (2026-11-15): Plugin Configuration API
			// Provides REST API for managing plugin provider selection (Native vs Casdoor).
			// Enables super admins to switch between authentication providers at runtime.
			//
			// ★ 2026-12-03（Casdoor 参数可配置化轮）：装配参数热切换的两条腿：
			//   ① SetPluginConfigKeyring —— client_secret 落库加密面（keyring 与
			//      adminHandler 凭据加密同源，nil ⇒ 带新 secret 的 PUT 被 400 拒存）。
			//   ② SetCasdoorRebuilder —— PUT 携带参数时重建 casdoor 四 provider
			//      实例并重注册（rebuildCasdoorProvidersInRegistry，下方具名函数）。
			//      nil ⇒ 参数 PUT 落库成功但热切换如实报「no rebuilder wired」。
			//   ③ test-connection 路由 —— 三态探针（B 桶），无副作用只读探活。
			if pluginRegistry != nil {
				pluginConfigHandler := admin.NewPluginConfigHandler(pluginRegistry, dbConn.Pool())
				if keyring != nil {
					pluginConfigHandler.SetPluginConfigKeyring(keyring)
				}
				pluginConfigHandler.SetCasdoorRebuilder(func(cfg *authplugin.CasdoorConfig) error {
					return rebuildCasdoorProvidersInRegistry(pluginRegistry, dbConn.Pool(), cfg)
				})

				mux.HandleFunc("/api/admin/plugin-config", func(w http.ResponseWriter, r *http.Request) {
					switch r.Method {
					case http.MethodGet:
						wrapAdmin(pluginConfigHandler.GetPluginConfig)(w, r)
					case http.MethodPut:
						wrapAdmin(pluginConfigHandler.UpdatePluginConfig)(w, r)
					default:
						http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
					}
				})

				mux.HandleFunc("/api/admin/plugin-config/casdoor/test-connection", func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						wrapAdmin(pluginConfigHandler.HandleCasdoorTestConnection)(w, r)
					} else {
						http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
					}
				})

				mux.HandleFunc("/api/admin/plugin-providers", func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						wrapAdmin(pluginConfigHandler.GetProviderStatus)(w, r)
					} else {
						http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
					}
				})

				slog.Info("Phase 4 plugin configuration API enabled (/api/admin/plugin-config, /api/admin/plugin-config/casdoor/test-connection, /api/admin/plugin-providers)",
					"keyring_wired", keyring != nil)
			}
		}
	}

	slog.Info("CHECKPOINT: before middleware stack build")
	// ── Middleware stack (declarative chain) ─────────────────────────────
	//
	// NET-005 fix: 新增 SecurityHeadersMiddleware 在 chain 最内侧（紧贴
	// mux），保证所有响应（包括 panic 兜底、SSE 流、metrics scrape）都附
	// 加安全响应头。位置选择：紧贴 mux 确保 Recovery 的 panic 响应也带
	// 头；选在 Cors/Prometheus 之外避免被后续中间件覆盖。
	//
	// R49-A1 (2026-10-07): maintain 与 mobile 两个挂载必须组合在链**内**。
	// 此前二者包在链外（先 Build().Then(mux) 再往外叠网关），/m、/m-assets、
	// /maintain 的响应全部不带安全响应头（CSP/X-Frame-Options/nosniff/HSTS）、
	// 不进日志/追踪/Recovery——而这两个都是带登录态的运维面。AuthMiddleware
	// 的 bypass 名单（auth_mw.go）为 /m、/m-assets/、/maintain/ 放行全局
	// API key，端点级鉴权仍由各挂载与 /api/* wrapAdmin 自守卫。
	var publicSurface http.Handler = newMobileGatewayHandler(
		newMaintainGatewayHandler(mux, maintainStatic), mobileStatic)
	// The archive must precede V2 dispatch and streamretry snapshots. Its root
	// lives outside the evictable hot-zone tree and must be a persistent volume.
	rawDirectory := os.Getenv("LLM_GATEWAY_SESSION_RAW_DIR")
	if rawDirectory == "" {
		rawDirectory = filepath.Join("data", "session-archive")
		if cfg.LogFile != "" {
			rawDirectory = filepath.Join(filepath.Dir(cfg.LogFile), "session-archive")
		}
	}
	rawStore, rawErr := largebody.NewStore(rawDirectory)
	if rawErr != nil {
		slog.Error("session archive initialization failed", "error", rawErr)
		os.Exit(1)
	}
	defer rawStore.Close()
	// 2026-11-10 (mock-only stress round): the zero-value LargeIngressConfig
	// caps the WHOLE generation surface at 4 concurrent requests (the slot
	// is held for the request's full duration), which silently 429s every
	// burst beyond 4 in flight — s19's 200-concurrent gate is unreachable
	// with the default. Expose an explicit knob; default stays 4 so existing
	// deployments keep byte-identical behavior until an owner sizes it.
	ingressMaxConcurrent := 0
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_INGRESS_MAX_CONCURRENT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			ingressMaxConcurrent = n
		} else {
			slog.Warn("LLM_GATEWAY_INGRESS_MAX_CONCURRENT invalid, keeping default 4", "value", v)
		}
	}
	publicSurface = streaming.NewLargeIngress(chatHandler, rawStore, streaming.LargeIngressConfig{MaxConcurrent: ingressMaxConcurrent}).Wrap(publicSurface)
	slog.Info("bounded session ingress enabled", "max_input_bytes", largebody.LimitBytes, "archive_root", rawDirectory, "max_concurrent", ingressMaxConcurrent)

	var reconciliationLinks *reconciliation.RequestLinks
	if supplierAttemptRecorder != nil && dbConn != nil {
		reconciliationLinks = reconciliation.NewRequestLinks(dbConn.Pool())
	}
	handler := middleware.NewBuilder().
		Add(middleware.NewRecoveryMiddleware()).
		Add(middleware.NewRequestIDMiddleware()).
		// 2026-10-16：Logging 必须排在 Auth **之外**。此前它挂在 Auth
		// 内侧，于是 AuthMiddleware 拒掉的请求（401 missing_key /
		// invalid_key）不产生任何 http_request 记录——客户端拿着网关发的
		// X-Request-Id 去网关日志里查，命中 0 次（实测 19d7d64a… 在 154
		// 两份实例日志中均为 0），只剩 nginx access log 可查。
		// 紧跟 RequestID 之后：RequestIDMiddleware 会把生成的 id 写回
		// r.Header["X-Request-Id"]，再往内排会让本记录的 request_id 退化成
		// 客户端原值/空值。
		Add(middleware.NewLoggingMiddleware()).
		Add(middleware.NewLocaleMiddleware(cfg.DefaultLanguage)). // i18n: before auth so auth errors localize too
		Add(middleware.NewCORSMiddleware(cfg.CORSOrigins)).
		Add(middleware.NewPrometheusMiddleware()).
		Add(middleware.NewTracingMiddleware()).
		Add(streaming.NewGatewayAdmissionObserver(requestLogger, supplierAttemptRecorder != nil, reconciliationLinks)).
		Add(middleware.NewAuthMiddleware(cfg.APIKey)).
		Add(middleware.NewOriginMiddlewareWithTrustedProxies(
			middleware.ParseTrustedProxyCIDRs(cfg.TrustedProxyCIDRs))).
		Add(middleware.NewSecurityHeadersMiddleware()).
		Build().
		// ★ 2026-10-24（P2-2 续）：内层探针 —— 量「业务耗时」，
		//   外层（LedgerMiddleware，见下）量「总耗时」⇒ 两者相减 = **主链自身的开销**
		//   ⇒ 扩展点台账里的 p99 才是「中间件链的耗时」，而不是 LLM 请求的耗时。
		Then(middleware.LedgerInnerProbe(publicSurface))

	slog.Info("CHECKPOINT: after middleware build, before http.Server init")

	// R49-A1: maintain/mobile 组合已上移进链（见上方 publicSurface），
	// 此处不再在链外二次包裹。
	//
	// ★ 2026-10-24（P2-2 续）：把**主链**接进扩展点台账。
	//   ⇒ 读端 `/api/admin/extension-points` 的 `http_middleware_chain` 一行
	//   才有真实的调用次数 / p99 / 拒绝数。
	//   ⇒ 口径：p99 量的是**主链自身的开销**（整段 − 内层处理），
	//   **不是**整个请求的耗时（后者会被 LLM 调用主导 ⇒ 对"扩展点耗时"没有意义）。
	//   ⇒ 纯观测：不改状态码、不改响应体、不吞错误。
	finalHandler := middleware.LedgerMiddleware(handler)

	// 2026-11-26（211 充值事故轮）：**需求驱动复探**。
	//
	// 事故形状：凭据被判「永久配额耗尽」后，候选 SQL 把它整体排除
	// ⇒ 该模型零候选 ⇒ 没有业务流量 ⇒ 没有新的健康证据 ⇒ 只能等
	// 余额探针的**时间轮询**（退避上限 1 小时）⇒「充值了但网关最长
	// 1 小时不知道」。
	//
	// 本接线把发现机制升级为**需求驱动**：新请求打到一个模型上 ⇒ 若
	// 它有额度耗尽的节点 ⇒ 立刻为这些节点发起一次探活（不等 1 小时
	// 退避）⇒ 探到已恢复 ⇒ 凭据翻绿 ⇒ 候选恢复 ⇒ 模型立刻可用。
	// 探测间隔由调度器自动回退（30s→1m→2m→4m→**5m 封顶**）⇒ 高频
	// 请求不会把上游打爆。
	//
	// 与余额探针共用同一个凭据级探针（credProbeV2）⇒ 恢复动作完全
	// 一致（writeHealth → quota_state=ok → 候选恢复）。
	//
	// ★ **为什么接线放在这里（而不是 credProbeV2 块旁边）**：
	//   `cmd/gateway/main.go` 有一批**按行号钉**的权威坐标
	//   （对拍表 `scripts/ursmcheck/request_surface_doc_currency_test.go`
	//   的 9173-9178 / 9217-9237 / 9220-9227 三窗口、设计页
	//   `docs/subsystems/request-surface.md`、认证表 A1
	//   `docs/audit/2026-10-24-magpie-v0.1.1367-改造落地审计.md`，
	//   以及 admin 路由快照 `scripts/audit/asset/admin-routes.txt` 里
	//   main.go 最大行 9152）⇒ 在这些坐标**之前**插一行就要重钉四面文档。
	//   ★ 本块放在最后一个窗口（9237）之后 ⇒ **零位移** ⇒ 不触碰他人
	//   在途修改的三份共享文档 ⇒ 也不需要为它再重钉一次。
	//   ★ 约束：位置仍在 `srv := &http.Server{` 之前 ⇒ 接线必然早于
	//   服务开始收流量 ⇒ 不会有"先来请求后接线"的空窗。
	if credProbeV2 != nil && chatHandler != nil && dbConn != nil {
		demandExhaustedProbe := bg.NewExhaustedNodeDemandProbe(dbConn.Pool(), credProbeV2.ProbeNowAsyncIfIdle)
		chatHandler.SetExhaustedNodeProbeTrigger(func(ctx context.Context, model, tenantID string) {
			demandExhaustedProbe.NotifyRequest(ctx, model, tenantID)
		})
		slog.Info("exhausted node demand probe wired",
			"trigger", "new_request_on_exhausted_model",
			"backoff_first", "30s", "backoff_cap", "5m")
	}

	// 2026-08-11 (479): 构建 V2 多层队列调度 Pipeline 并注入 executor。
	// Pipeline 长生命周期；adapters 在请求时惰性读取 routingExec 字段，
	// 因此只要在 srv 接受请求前注入即可。dispatch_v2.enabled 的 atomic 缓存
	// 已在 syncDispatchGateFromSettings 同步；此处仅构造与启动 worker 池。
	pipeline := wireDispatchPipeline(routingExec, executorHotConfig)
	// Wire every dependency that affects lazily-created forwarders before
	// starting the worker pool. This guarantees the first credential lane
	// observes Redis/local Governor policy and the optional snapshot observer.
	if pipeline != nil {
		if sched := pipeline.NewDefaultRetryScheduler(); sched != nil {
			pipeline.SetRetryScheduler(sched)
			defer sched.Close()
		}
		if redisClientForCache != nil {
			pipeline.SetQueueMirror(dispatch.NewQueueMirror(redisClientForCache.Client()))
		}
		var queueBackendRedis *redis.Client
		if redisClientForCache != nil {
			queueBackendRedis = redisClientForCache.Client()
		}
		wireDispatchQueueBackend(pipeline, queueBackendRedis, stableGatewayInstanceID())
		wireDispatchGovernorBackend(pipeline, queueBackendRedis, stableGatewayInstanceID())
		wireDispatchCapacityAwareSort(routingExec, pipeline)
		pipeline.Start()
		routingExec.SetDispatchPipeline(pipeline)
		slog.Info("dispatch_v2 pipeline wired (only execute path, AUDIT_24H B2b)",
			"allow_model_change", dispatch.IsModelChangeEnabled())
	}
	if liveStreamHub != nil {
		projection := gatewayQueueProjection.Load()
		liveStreamHub.SetQueueSnapshotProvider(wireQueueSnapshotProvider(projection))
		slog.Info("live stream: queue snapshot provider wired", "wired", projection != nil)
	}

	srv := &http.Server{
		Addr:    cfg.Listen,
		Handler: finalHandler,
		// ReadHeaderTimeout: headers only. ReadTimeout covers the full request
		// body window from connection accept (see net/http readRequest). The
		// previous 10s total caused body_read_error when clients uploaded
		// large chat payloads slowly — production logs showed latency_ms ≈ 10001.
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout 从 120s → 300s: LLM 推理（特别是 reasoning models）
		// 可能超过 2 分钟。SSE streaming 期间持续有数据传输，不受 IdleTimeout 限制，
		// 但 ReadTimeout 是整个请求的上限（从接受连接到最后一个 byte）。
		ReadTimeout:  300 * time.Second,
		WriteTimeout: 0,
		// IdleTimeout 从 60s → 300s: 匹配 ReadTimeout，防止 keepalive 连接
		// 在 LLM 推理期间被提前关闭。IdleTimeout 是指连接完全空闲（无读写）的时间。
		IdleTimeout:    300 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}
	// Wrap handler with h2c so the same listener accepts BOTH HTTP/1.1 and
	// HTTP/2 cleartext. h2c.NewHandler falls back to HTTP/1.1 when the
	// client doesn't send the HTTP/2 preface, so existing HTTP/1.1 clients
	// (older curl, most monitoring agents) keep working unchanged.
	//
	// Why this matters (2026-07-16):
	//   252 nginx fronts llm.kxpms.cn with `http2 on;` (HTTP/2 to client)
	//   and proxies to gateway over HTTP/1.1 with `proxy_buffering off;`.
	//   That combination caused `HTTP/2 stream ... INTERNAL_ERROR`
	//   surfaced as `net::ERR_HTTP2_PROTOCOL_ERROR` in VSCode Copilot.
	//   With h2c on the gateway, 252 nginx can speak HTTP/2 to the backend
	//   (`proxy_http_version 1.1` becomes optional) and HTTP/2 frame
	//   conversion stays correct end-to-end.
	srv.Handler = h2c.NewHandler(finalHandler, &http2.Server{
		MaxConcurrentStreams: 250,
		MaxReadFrameSize:     1 << 20,
		// IdleTimeout 从 60s → 300s: 匹配 http.Server.IdleTimeout。
		// 对于 LLM reasoning models (o1/o3/deepseek-reasoner)，推理时间可能
		// 超过 2 分钟。HTTP/2 connection 在 SSE streaming 期间有持续 DATA frame，
		// 不算 idle，但 connection 复用的 keepalive 窗口需要足够长。
		IdleTimeout: 300 * time.Second,
	})
	var pprofSrv *http.Server
	if pprofAddr := strings.TrimSpace(os.Getenv("LLM_GATEWAY_PPROF_LISTEN")); pprofAddr != "" {
		var enabled bool
		pprofSrv, enabled = newPprofServer(pprofAddr)
		if !enabled {
			slog.Error("LLM_GATEWAY_PPROF_LISTEN must be a loopback address", "listen", pprofAddr)
			if resourceMonitor != nil {
				_ = resourceMonitor.Stop()
			}
			if persistentLogger != nil {
				persistentLogger.LogAbnormalExit("config_error", "LLM_GATEWAY_PPROF_LISTEN must be a loopback address: "+pprofAddr)
				_ = persistentLogger.Close()
			}
			os.Exit(2)
		}
		go func() {
			slog.Info("pprof diagnostic server listening", "listen", pprofAddr)
			if err := pprofSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("pprof diagnostic server failed", "error", err)
			}
		}()
	}

	// ── 启动质量指标采集器 ───────────────────────────────────────────────
	if dbConn != nil && dbConn.Enabled() {
		qualityCollectorEnabled := os.Getenv("QUALITY_COLLECTOR_ENABLED")
		if qualityCollectorEnabled == "" || qualityCollectorEnabled == "true" {
			slog.Info("启动质量指标采集器")
			qualityCollector := quality.New(
				dbConn.Stdlib(),
				quality.WithMinuteInterval(1*time.Minute),
				quality.WithHourInterval(1*time.Hour),
				quality.WithTimeout(30*time.Second),
			)
			go func() {
				if err := qualityCollector.Start(context.Background()); err != nil {
					slog.Error("质量采集器退出", "error", err)
				}
			}()
		} else {
			slog.Info("质量指标采集器已禁用", "QUALITY_COLLECTOR_ENABLED", qualityCollectorEnabled)
		}
	}

	// ── 启动质量画像更新器 ───────────────────────────────────────────────
	if profileUpdater != nil {
		profileUpdaterEnabled := os.Getenv("PROFILE_UPDATER_ENABLED")
		if profileUpdaterEnabled == "" || profileUpdaterEnabled == "true" {
			slog.Info("启动质量画像更新器")

			go func() {
				if err := profileUpdater.Start(context.Background()); err != nil {
					slog.Error("质量画像更新器退出", "error", err)
				}
			}()
		} else {
			slog.Info("质量画像更新器已禁用", "PROFILE_UPDATER_ENABLED", profileUpdaterEnabled)
		}
	}

	slog.Info("CHECKPOINT: HTTP server configured, about to start", "listen", cfg.Listen)

	// ── Graceful shutdown context (used by mDNS and server) ───────────────
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// ── Mock Probe runner 装配（2026-09-24 v2 设计；2026-09-26 生产入口
	// 接入）。默认不启动（cfg.MockProbeEnabled=false 时完全静默——需求
	// "开关关闭时客户端不发任何请求"）；启用时复用主 DB 池落
	// mock_probe_history（无 DB 部署降级为只打指标）。实际 Start 在下方
	// 监听绑定之后，保证首轮探测不因入口未就绪记脏失败。probeCtx 独立
	// 派生：停机序列先 cancel 它使在途探测即刻收敛，再排空历史写入。
	var probeRunner *mockprobe.Runner
	probeCtx, probeCancel := context.WithCancel(ctx)
	defer probeCancel()
	if cfg.MockProbeEnabled {
		probeRunner = startMockProbeRunner(probeCtx, cfg, dbConn)
	}

	// ── Start mDNS advertiser if enabled ──────────────────────────────────
	var lanAdvertiser *discovery.LANAdvertiser
	if cfg.LANAdvertise {
		// Parse port from cfg.Listen (e.g., ":8781" or "0.0.0.0:8781")
		listenPort := 8781 // default
		_, portStr, err := net.SplitHostPort(cfg.Listen)
		if err == nil {
			if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
				listenPort = p
			}
		}

		hostname, _ := os.Hostname()
		if hostname == "" {
			hostname = "llm-gateway"
		}
		// Suffix the port into the instance name: blue-green keeps TWO
		// gateway processes (:8781/:8782) on one host, and hashicorp/mdns
		// does no conflict probing — identical instance names would give
		// one name two SRV records pointing at different ports.
		instanceName := fmt.Sprintf("%s-%d", hostname, listenPort)

		apis := []string{"openai", "anthropic", "gemini"}
		lanAdvertiser = discovery.NewLANAdvertiser(
			instanceName,
			listenPort,
			Version(),
			apis,
		)

		// Use signal-cancellable context for proper shutdown coordination
		if err := lanAdvertiser.Start(ctx); err != nil {
			slog.Error("failed to start mDNS advertiser", "error", err)
			lanAdvertiser = nil
		}
	}

	// 监听绑定改为主 goroutine 同步完成（原 ListenAndServe 在子 goroutine
	// 内绑定）：Mock Probe runner（设计 §四"部署时同步启动"）必须在入口
	// 绑定后、Serve 前启动——内核 accept 队列兜住绑定后到达的连接，首轮
	// 探测不记脏失败。绑定失败沿用在子 goroutine 中的清理路径（异常退出
	// 日志 + 资源监控停止 + os.Exit(1)）。
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		slog.Error("gateway listen failed", "error", err)
		if resourceMonitor != nil {
			_ = resourceMonitor.Stop()
		}
		if persistentLogger != nil {
			persistentLogger.LogAbnormalExit("listen_error", err.Error())
			_ = persistentLogger.Close()
		}
		os.Exit(1)
	}
	if probeRunner != nil {
		probeRunner.Start(probeCtx)
	}
	go func() {
		slog.Info("gateway listening", "listen", cfg.Listen)
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("gateway listen failed", "error", err)
			if resourceMonitor != nil {
				_ = resourceMonitor.Stop()
			}
			if persistentLogger != nil {
				persistentLogger.LogAbnormalExit("listen_error", err.Error())
				_ = persistentLogger.Close()
			}
			os.Exit(1)
		}
	}()

	// goacos 服务发现注册（方案 54 / CO-20）：**已落地**。
	//
	// ⚠ **2026-10-31 订正**：这一行原来写的是「**设计在案、实现未落地**」——
	//   那说的是 **2026-10-29 审计轮**的**当时**状态（下面那段历史记着），
	//   **不是今天的事实** ⇒ 今天**已落地**：包随 count_tokens 收口提交入仓
	//   （2026-10-30 `ede0c5f7a`）＋ 并行会话补接线 ＋ 第 8 轮补上 shutdown
	//   侧的 Stop（Start / Stop 成对）⇒ **别再按「未落地」读这段**：
	//   下面那行 `registration.Start` **就是**实现。
	//
	// 2026-10-29 24h 审计轮：Mavis 合并 bot 曾在此注入
	// `registryClient := registration.Start(...)`，但 internal/registration 包
	// 在当时任何提交里都不存在（bot 的 "go build ✓" 是其工作区里未入库的包）⇒
	// main 从该提交起编译必红 ⇒ 本轮移除引用。**重落此功能必须连同包一起提交**。
	// 2026-10-30（ede0c5f7a）：包已随 count_tokens 收口提交入仓 ⇒ 并行会话补接线，
	// 第 8 轮补上 shutdown 侧的 Stop（Start/Stop 成对）。
	//
	// 落地时的两条硬约束（从 bot 注释里抢救下来的设计事实）：
	//   1. ⚠ **必须在端口真的 listen 之后**：通告的端口（从 cfg.Listen 派生）
	//      一定是本进程正在听的端口 ⇒ 蓝绿切流当天也不会通告一个已经不再
	//      监听的端口（活跃端口在 8781/8782 之间来回换，见 AGENTS.md
	//      §「端口：必须现场确认，不要假设」）。
	//   2. ⚠ 注册失败**不挡服务**：注册中心不可达时照常对外服务。

	registryClient := registration.Start(ctx, cfg.Listen, slog.Default())
	<-ctx.Done()
	slog.Info("gateway shutting down")
	// goacos 注销（方案 54 / CO-20）：必须在 listener 关闭前——实例行还在注册表里
	// 时，对端会继续拨一个即将死掉的进程。Stop(nil) 安全（未启用时 Start 返回 nil）。
	registration.Stop(registryClient)
	if persistentLogger != nil {
		persistentLogger.LogShutdown("termination_signal", true, "signal", "SIGINT/SIGTERM")
	}

	// Stop mDNS advertiser first (fast operation)
	if lanAdvertiser != nil {
		lanAdvertiser.Stop()
		slog.Info("mDNS advertiser stopped")
	}

	// Mock Probe runner 先停（设计 §二"先停 runner → 关 mux"）：先 cancel
	// 运行 ctx 使在途探测（单次自带 probeTimeout 超时）即刻收敛，再以独立
	// 预算排空历史写入队列——正常毫秒级，5s 是 PG 停摆兜底上限；不与
	// 下方 srv.Shutdown 预算混算（两者不叠加挤占，drain 典型远小于 1s）。
	// ★ 2026-11-17：预算改引 shutdown_budget.go 的具名常量 ⇒ 部署侧与
	//   systemd 侧的等待预算可以由同一个门对拍（见 shutdown_budget.go 抬头）。
	if probeRunner != nil {
		probeCancel()
		probeDrainCtx, probeDrainCancel := context.WithTimeout(context.Background(), shutdownProbeDrainBudget)
		probeRunner.Stop(probeDrainCtx)
		probeDrainCancel()
		slog.Info("mock probe runner stopped")
	}

	// goacos 注销（方案 54 / CO-20）：**已落地**（见上方 Start 处的 2026-10-29 说明
	// 与 2026-10-30 补接线）——注销必须**在停端口之前发起**：注册面还留着这个
	// 实例的那几秒里，peer 会继续往一个已经不再接请求的进程上打。
	//
	// ⚠ **2026-10-31 订正（现状 ≠ 下面那段的设计）**：下面那段「为什么注销要
	//   **并发发起**」是 2026-08-19 审计轮给出的**修法**，但**至今没有落地**：
	//   ⇒ 代码走的是**同步** `registration.Stop`（`DeregisterTimeout` = **3s** 上限），
	//     而并发版 `registration.StopAsync` **全仓无调用点**；
	//   ⇒ 停机最坏预算 = 注销 **3s** ＋ probe drain **5s** ＋ `srv.Shutdown` **23s**
	//     = **31s**（到 HTTP drain 结束）⇒ 活体的 drop-in（35s）勉强在内，
	//     而 **tracked 单元写的是 `TimeoutStopSec=25s`**
	//     （`deploy/llm-gateway-go.service` / `deploy/llmgo-245.service`）
	//     ⇒ **超 6s** ⇒ 新装遇到慢注册中心 + 慢 drain 会被 systemd **SIGKILL**
	//     ⇒ 租约与 DB 连接留脏（正是下面那段自己写的后果）。
	//   ⇒ 该不该切到并发注销 ／ 或把 tracked 单元提到 35s = **待决**
	//     （登记在 2026-10-31 24h 审计第 12 轮审计档的遗留清单；本订正
	//     落盘时「决策表 B96」在仓内不存在 ⇒ 引用已改为指向可查的
	//     审计档，别再按一个不存在的编号找）⇒ **本轮只订正事实，不改停机行为**。
	//
	// ⚠ 为什么注销要**并发发起**而不是同步等待：systemd TimeoutStopSec=35s 的预算**已经占满**
	//   （下方 srv.Shutdown 23s drain + 12s worker 余量，见 2026-08-19 的注释）。
	//   同步注销会挤掉 worker 的那份 ⇒ 进程可能在 35s 被 SIGKILL ⇒ 租约与 DB 连接留脏。
	//   那比 peer 多拨一次已经关掉的端口更糟。DELETE **先发出**，通常在毫秒级内落地。
	//
	// ⚠ 停机预算有**两面**，只有一面在仓内：deploy/llm-gateway-go.service 与
	//   deploy/llmgo-245.service 写的是 TimeoutStopSec=25s（tracked）；活体主机靠一个
	//   systemd drop-in 提到 35s（上面 2026-08-19 的注释引用的就是它），而那个 drop-in
	//   **不在仓内** ⇒ 活体预算属于「仓内不可核对」的主机侧状态。
	//   按**较小**的那一面（25s）算，同步注销也放不下 ⇒ 并发发起是稳的那一边。

	// 1. Stop accepting new connections — in-flight requests drain naturally
	// 2026-08-19: 30s→23s. srv.Shutdown 必须 ≤ 23s
	// 留 12s 余量给 worker stop (stopCtx 5s + 启动新进程 ~3s + 系统开销 ~4s).
	// 245 实测 in-flight drain < 5s, 23s 足够覆盖 (handoff changelog §3 B1-follow-up).
	//
	// ★★ 2026-11-17（切流窗口 502 的根修）：本段预算曾只写在**注释**里，
	//   部署侧与 systemd 侧看不见它 ⇒ 两侧各自拍脑袋：
	//     · 部署侧 `docker stop` 不带 -t ⇒ docker 默认 **10 秒**就 SIGKILL；
	//     · systemd 单元 TimeoutStopSec=25s < 本段 23s + 前面的注销/探针排空。
	//   ⇒ 进程在排空完成前被强杀 ⇒ 在途 SSE / 流式请求被硬切 ⇒ nginx 502
	//     （llm.itestu.cn 的用户可见形态＝「打不开 / 一直转圈 / 登录失败」）。
	//   ⇒ 现在预算集中到 shutdown_budget.go 的具名常量，且由
	//     tests/deploy_stop_budget_test.sh 对拍「部署侧 ≥ 应用侧」。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownHTTPDrainBudget)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("gateway shutdown error", "error", err)
	}
	if pprofSrv != nil {
		if err := pprofSrv.Shutdown(shutdownCtx); err != nil {
			slog.Error("pprof diagnostic server shutdown error", "error", err)
		}
	}

	// ── Stop background services with a global timeout ──
	// 2026-08-19: stopCtx 20s→5s. srv.Shutdown 23s 之后
	// worker stop 必须快速失败. 5s 足够让 in-flight workers drain, 超时则 SIGKILL.
	// ★ 2026-11-17：预算改引 shutdown_budget.go 的具名常量（原因见上方抬头）。
	stopCtx, stopCancel := context.WithTimeout(context.Background(), shutdownWorkerBudget)
	defer stopCancel()
	stopDone := make(chan struct{}, 1)

	go func() {
		// Drain discovered context-limit writes while the shared DB pool is
		// still available. Stop is idempotent and waits for queued work.
		if contextLimitUpdateQueue != nil {
			contextLimitUpdateQueue.Stop()
		}
		if adminHandler != nil {
			adminHandler.StopProxyRuntime()
		}
		// 2026-11-17 第57增量：先停 PI 智能体（worker + collector ctx），
		// 再往下关 DB——否则 collector/worker 在 piSQLDB 关闭后仍可能发查询。
		if piAgentStopForShutdown != nil {
			piAgentStopForShutdown()
		}
		// Stop monitors before closing the database pool they query. The

		// monitor is idempotent and safely handles a not-started instance.
		if candidateFailureMonitor != nil {
			candidateFailureMonitor.Stop()
		}
		// ★ W1：停 billing retry worker（取消其 ctx；worker 的 ctx.Done 分支
		//   退出，在途批最多再跑一个 processOnce 的 5s 超时窗口）。
		if billingRetryWorkerStop != nil {
			billingRetryWorkerStop()
		}
		// 2026-11-30 L176 合流：停 billing cron jobs（关闭 ticker，等待当前
		// 任务完成）。
		if billingCronJobs != nil {
			billingCronJobs.Stop()
		}
		// R47：停 sticky 负载滑窗的 sweep goroutine（sync.Once 幂等）。
		if stickyLoadTrackerForShutdown != nil {
			stickyLoadTrackerForShutdown.Close()
		}
		// Stop dispatch before its RequestJourney Redis/PostgreSQL dependencies.
		if pipeline != nil {
			pipeline.Stop()
			pipeline.SetObservationSink(nil)
			pipeline.SetJournalSink(nil)
			pipeline.SetQueueObservationSink(nil)
		}
		gatewayRequestJourneySink = nil
		// Close journal sink to stop TTL cleanup goroutine (2026-08-29)
		if gatewayRequestJourneyJournalSink != nil {
			if closer, ok := gatewayRequestJourneyJournalSink.(interface{ Close() error }); ok {
				if err := closer.Close(); err != nil {
					slog.Warn("journal sink cleanup failed", "error", err)
				}
			}
		}
		gatewayRequestJourneyJournalSink = nil
		gatewayQueueProjection.Close()
		if err := journeyRecorder.Close(stopCtx); err != nil {
			slog.Warn("request journey recorder drain failed", "error", err)
		}
		if journeyObservationOutbox != nil {
			if err := journeyObservationOutbox.Close(stopCtx); err != nil {
				slog.Warn("request journey durable outbox stop failed", "error", err)
			}
		}

		// Stop outbox dispatcher before other background services

		if outboxDispatcherStop != nil {
			outboxDispatcherStop()
		}

		// Stop the security event sink (M2-2).
		//
		// ★ 2026-11-18 审计轮 P2：原注释断言「cancel 就够了 —— 队列由
		//	worker 在退出前排空」，**与实现不符**：worker 在 ctx 取消时
		//	立刻 return ⇒ 队列里已入队的安全事件（攻击现场）全部丢失，
		//	而 Publish 仍往无人消费的队列里塞 ⇒ 静默丢失。
		//	⇒ 现在先 Stop（关队列 + 排空 + 等在途写入），**再** cancel
		//	（顺序反了排空会被 ctx 取消抢先）。
		if securityEventSink != nil {
			securityEventSink.Stop(stopCtx)
		}
		if securityEventSinkStop != nil {
			securityEventSinkStop()
		}

		// Stop the cross-instance pattern sync (M2-3): the sync loop only
		// reads from the shared domain; cancelling it is enough.
		if securityPatternStop != nil {
			securityPatternStop()
		}

		// Stop accepting quota tasks and drain the bounded OmniFree worker queue
		// before the shared database pool is closed.
		chatHandler.ShutdownOmniFree()

		// Stop the durable recovery worker (bounded grace; in-flight
		// detached attempts release their leases and get re-claimed) before
		// the shared database pool is closed.
		if durableWorker != nil {
			durableWorker.Stop()
		}

		// Stop Router-owned shadow comparisons before closing URSM Redis.
		if routingRouter != nil {
			routingRouter.StopShadowWorker()
		}
		// 2026-07-22: 停止 URSM v2 persist writer（如果已启动）
		if persistWriterStop != nil {
			persistWriterStop()
		}
		if ursmV2Mgr != nil {
			ursmV2Mgr.Close()
		}

		if journeyRetentionWorker != nil {
			journeyRetentionWorker.Stop()
		}
		// 容量门禁整改（2026-09-05）：保留清理 worker 优雅退出，
		// Stop 会在退出前尽力清一次（幂等，未启动时是安全 no-op）。
		if snapshotRetentionWorker != nil {
			snapshotRetentionWorker.Stop()
		}
		if stageEventsRetentionWorker != nil {
			stageEventsRetentionWorker.Stop()
		}

		if sessionCacheV2ForShutdown != nil {
			if err := sessionCacheV2ForShutdown.Close(); err != nil {
				slog.Warn("session cache v2 close failed", "error", err)
			}
		}

		// Stop new probe/self-check workers before closing telemetry or the
		// database pool they use.
		if todaySuccessProbe != nil {
			todaySuccessProbe.Stop()
		}
		if dailyProbeAudit != nil {
			dailyProbeAudit.Stop()
		}
		if credentialSelfcheckWorker != nil {
			credentialSelfcheckWorker.Stop()
		}
		if nodeProbeWorker != nil {
			nodeProbeWorker.Stop()
		}
		if systemHealthWorker != nil {
			systemHealthWorker.Stop()
		}
		if v1WriteLivenessWorker != nil {
			v1WriteLivenessWorker.Stop()
		}
		if materializedViewRefresher != nil {
			materializedViewRefresher.Stop()
		}
		// 2026-11-20 会话分析闭环审计轮：停机时停闭链（lifecycle worker + 消费循环 ctx）。
		StopSessionAnalyticsCloseChain(sessionLifecycleWorker)
		if modelQualityWorker != nil {
			modelQualityWorker.Stop()
		}
		if modelCredibilityWorker != nil {
			modelCredibilityWorker.Stop()
		}
		if modelIQCleaner != nil {
			modelIQCleaner.Stop()
		}

		// Stop probe/state services before closing their shared dependencies.
		if activeProbe != nil {
			activeProbe.Stop()
		}
		if probeQueueWorker != nil {
			probeQueueWorker.Stop()
		}
		// Quota probe producers must stop before their shared
		// CredentialProbeV2 consumer; otherwise a final ticker event can
		// enqueue work after the consumer has exited.
		if periodicQuotaProbe != nil {
			periodicQuotaProbe.Stop()
		}
		// balance_floor_guard 的恢复判定依赖它自己的周期 sweep，先于
		// BalanceQuotaProbe 停止可避免停机窗口内的最后一批拉取无人复核。
		if balanceFloorGuard != nil {
			balanceFloorGuard.Stop()
		}
		if scanScheduler != nil {
			scanScheduler.Stop()
		}
		if balanceQuotaProbe != nil {
			balanceQuotaProbe.Stop()
		}
		// 2026-08-31 hzx-2 round-5: stop the high-frequency probe-model
		// scanner alongside the other bg workers.
		if defaultProbeScanner != nil {
			defaultProbeScanner.Stop()
		}
		if credProbeV2 != nil {
			credProbeV2.Stop()
		}
		if stateManager != nil {
			stateManager.Stop()
		}

		stopSanitizeRules()

		// 2. Stop hub/background producers before closing their dependencies.
		// Forwarder must stop FIRST so its consumer exits before the hub
		// (matches producer→consumer shutdown order set up at wiring).
		if liveStreamEmittedFwd != nil {
			liveStreamEmittedFwd.stop()
		}
		if liveStreamHub != nil {
			liveStreamHub.Stop()
		}
		if probeStreamHub != nil {
			probeStreamHub.Stop()
		}
		if anomalyHarvester != nil {
			anomalyHarvester.Stop()
		}
		if integrityDriftWorker != nil {
			integrityDriftWorker.Stop()
		}
		if integrityHarvester != nil {
			integrityHarvester.Stop()
		}
		if integrityProbePlanner != nil {
			integrityProbePlanner.Stop()
		}
		if requestLogger != nil {
			requestLogger.Stop()
		}
		telemetryClient.Stop()
		requestdetail.StopGlobalCaptureForwarder()
		// 2026-07-28 request-flow Step 3 (spec §6.3 + Step 3): session DBWriter
		// 必须在 telemetryClient.Stop 之后、依赖（pools）关闭之前显式 Stop，
		// 排空 flush loop。DBWriter.Stop 自身是 idempotent（sync.Once），
		// 与 init 处 defer sessionState.Shutdown() 中的 Stop 安全共存。
		if sessionStateForShutdown != nil && sessionStateForShutdown.DBWriter != nil {
			sessionStateForShutdown.DBWriter.Stop()
			slog.Info("session db writer stopped (shutdown goroutine)")
		}
		// 2026-08-02 request-flow Step 3 deep fix (spec §6.3): drain the V2
		// sessions aggregate goroutine. MUST run after telemetryClient.Stop
		// because the aggregate's work is triggered by the telemetry
		// onPersisted hook — only once telemetry has drained can we be sure no
		// new aggregate work is enqueued. stopSessionV2Writer is nil-safe and
		// idempotent (Stop is sync.Once-guarded).
		stopSessionV2Writer(sessionV2Writer)
		// audit-data-closure-C (2026-08-31): drain the session aggregate
		// outbox reaper. Must run AFTER telemetryClient.Stop (so no new
		// outbox rows are enqueued) and BEFORE pools.CloseAll (so the final
		// tick's DB transaction can still reach the server).
		stopSessionAggregateOutboxReaper(sessionAggregateOutboxReaperForShutdown)
		stopSessionBodiesCleanupWorker(sessionBodiesCleanupForShutdown)
		// GAP-2 closure (migration 712): drain the mirror outbox reaper.
		// Same ordering contract as the aggregate reaper above.
		stopSessionMirrorOutboxReaper(sessionMirrorOutboxReaperForShutdown)
		// turn-digest 第二阶段: 排空回填批。同样必须在 pools.CloseAll 之前，
		// 让 in-flight 批的事务还能到达数据库。
		stopSessionDigestBackfill(sessionDigestBackfillForShutdown)
		// request_status 回填：同样必须在 pools.CloseAll 之前排空
		// in-flight 批，让其事务还能到达数据库。
		stopSessionRequestStatusBackfill(sessionRequestStatusBackfillForShutdown)
		// P2.2 Track B: 排空异步路由反馈批量队列。必须在 pools.CloseAll 之前
		// （批量 INSERT 要还能到达 DB）；约 5s 超时防慢库拖住退出——队列本身
		// 满时丢弃计数，Flush 失败只会在 routingopt 内部 slog，绝不阻塞退出。
		if routingOptimizerForShutdown != nil {
			flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
			routingOptimizerForShutdown.FlushFeedback(flushCtx)
			flushCancel()
			slog.Info("routingopt: feedback queue flushed (graceful shutdown)")
		}
		lim.Stop()
		pools.Stop()
		pools.CloseAll()
		upClient.Stop()

		// 3. Stop background services last
		if discoverySvc != nil {
			discoverySvc.Stop()
		}
		if credRecovery != nil {
			credRecovery.Stop()
		}
		if probeRollback != nil {
			probeRollback.Stop()
		}
		if modelTier != nil {
			modelTier.Stop()
			bg.SetGlobalModelTier(nil) // clear global accessor before DB close
		}
		if brokenProbeReviver != nil {
			brokenProbeReviver.Stop()
		}
		if pendingSweeper != nil {
			pendingSweeper.Stop()
		}
		if credCycler != nil {
			credCycler.Stop()
		}
		if modelProbe != nil {
			modelProbe.Stop()
		}
		if passiveProbe != nil {
			passiveProbe.Stop()
		}
		if taxonomySync != nil {
			taxonomySync.Stop()
		}
		if stickyCleaner != nil {
			stickyCleaner.Stop()
		}
		if partitionManager != nil {
			partitionManager.Stop()
		}
		if envelopeCleaner != nil {
			envelopeCleaner.Stop()
		}
		if settingsAuditCleaner != nil {
			settingsAuditCleaner.Stop()
		}
		if peakCollector != nil {
			peakCollector.Stop()
		}
		if weeklyPeakRollup != nil {
			weeklyPeakRollup.Stop()
		}
		if marketScoringWorker != nil {
			marketScoringWorker.Stop()
		}
		if statsBoardCache != nil {
			statsBoardCache.Stop()
		}
		if statsEventWriter != nil {
			statsEventWriter.Stop()
		}
		if statsInboxConsumer != nil {
			statsInboxConsumer.Stop()
		}
		if statsDailyMonthlyRollup != nil {
			statsDailyMonthlyRollup.Stop()
		}
		if statsReconciliationWorker != nil {
			statsReconciliationWorker.Stop()
		}
		if statsMinuteAccumulator != nil {

			statsMinuteAccumulator.Stop()
		}
		if statsMinuteRollup != nil {
			statsMinuteRollup.Stop()
		}
		if slotSuggester != nil {
			slotSuggester.Stop()
		}
		if autoIndexRefresher != nil {
			autoIndexRefresher.Stop()
		}
		if credRollupRefresher != nil {
			credRollupRefresher.Stop()
		}
		if autoRouteListener != nil {
			autoRouteListener.Stop()
		}
		if healthAutoRecover != nil {
			healthAutoRecover.Stop()
		}
		// Provider Profile System shutdown (Phase 1, 2026-07-26)
		stopProviderProfile(profileWorkers)
		// Drain the Memora sink queue on shutdown so in-flight writes
		// are not lost. Bounded to 5s so shutdown is not held hostage
		// to a slow Memora.
		if memorySvc != nil {
			memStopCtx, memStopCancel := context.WithTimeout(context.Background(), 5*time.Second)
			memorySvc.Stop(memStopCtx)
			memStopCancel()
		}
		// R16 (2026-09-12): raw sinks close BEFORE the anomaly reporter —
		// their Close-drain reporting lands only while the reporter is still
		// enabled; the old order silently discarded every close_drained
		// anomaly (enqueue is gated on r.enabled).
		if rawDataLogger != nil {
			if err := rawDataLogger.Close(); err != nil {
				slog.Warn("raw_data_logger: shutdown failed", "error", err)
			}
		}
		if anomalyReporter != nil {
			if err := anomalyReporter.Close(); err != nil {
				slog.Warn("anomaly_reporter: shutdown failed", "error", err)
			}
		}

		// Task 4.2: 双模式存储运行时收尾。lite 模式：停 cache/bodies trimmers
		// 并关闭存储工厂（排空 bodies 异步写队列保证落盘）；full/未启用时
		// storageRt 为 nil，Shutdown 是 no-op。nil-safe 且幂等。
		storageRt.Shutdown()

		close(stopDone)
	}()

	select {
	case <-stopDone:
		slog.Info("background services stopped cleanly")
	case <-stopCtx.Done():
		slog.Warn("background service stop timed out, forcing shutdown")
	}

	// Flush + close the persistent resource and critical-event logs before
	// the normal rotated logger, so shutdown diagnostics survive process exit.
	if resourceMonitor != nil {
		if err := resourceMonitor.Stop(); err != nil {
			fmt.Fprintf(os.Stderr, "resource monitor shutdown error: %v\n", err)
		}
	}
	if persistentLogger != nil {
		persistentLogger.LogShutdown("shutdown_complete", true)
		if err := persistentLogger.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "persistent logger shutdown error: %v\n", err)
		}
	}

	// Flush + close the rotated log file last so the final
	// "gateway stopped" record (and any deferred background-task
	// shutdown logs above) make it to disk.
	if err := logging.Shutdown(); err != nil {
		fmt.Fprintf(os.Stderr, "logging: shutdown error: %v\n", err)
	}

	slog.Info("gateway stopped")
}

// pendingStoreAdapter, sessionAuthAdapter, extractTenantIDFromUpstreamResp,
// markCapturedPendingInProgress, saveCapturedPending, buildAutoLLMCaller,
// and irAdapter were moved to main_types.go as part of the P0 main.go split
// refactor. See docs/refactor-plans/main-go-split.md.

// syncRateLimitGateFromSettings, applyLogSettingsToLogging, readIntSettingPublic,
// readBoolSettingPublic, parseIntSetting, parseBoolSetting, and readBoolSettingValue
// were moved to main_settings.go as part of the P0 main.go split refactor.
// See docs/refactor-plans/main-go-split.md.

// initApprovalNotifier, dingTalkConfigFromSettings, hasCompleteDingTalkAppConfig,
// dingTalkAllowedUsersFromSettings, dingTalkCallbackSecretFromSettings, and
// dingTalkUserIsAllowed were moved to main_notification.go as part of the P0
// main.go split refactor. See docs/refactor-plans/main-go-split.md.

// adminLiveRequestFromEntry, liveStreamEventTime, and incidentUpdateFromResult
// were moved to main_livestream.go as part of the P0 main.go split refactor.
// See docs/refactor-plans/main-go-split.md.

// gatewayEarlyLogLevel 从环境变量取早期日志级别。
//
// 早期窗口（配置加载过程）只有几行日志，级别取不准无所谓——
// 但**默认值必须是 info**：用 debug 会让早期窗口静默，
// 用 trace 则会先装一个比最终级别更宽的 handler。
func gatewayEarlyLogLevel() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LLM_GATEWAY_LOG_LEVEL"))) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// wrapAnomalyDetector 包装 HTTP handler 添加异常检测。
//
// 2026-11-14: kimi-k3 事故防御 - 检测附件重发循环、请求频率异常。
// 2026-11-15（限流统一按 key 轮）三处改判：
//
//	① 身份读取改走 streaming.VerifiedKeyInfoFromContext（typed context，
//	   LargeIngress 的 prepareSanitizeRequest 在本 wrap 之前已装配）——旧
//	   裸字符串键 "api_key_id"/"session_id"/"tenant_id" 全仓无写入方，
//	   api_key_id 恒 0、无法归因；
//	② 无 key 身份（静态 key 旁路/内部回环探针/无验证模式）直接放行、不
//	   计数——空桶共享缺陷的消除面（无会话头流量曾全挤一个窗口，211 实证
//	   ~9 笔/分钟即越过 10 笔/5min 阈值，23:36 起全体被拦近 1 小时）；
//	③ 频率检测降级为观察模式（ObserveOnly）：只 slog+指标，零客户端可见
//	   拦截/改写；客户端限流统一由按 key RPM 链（checkGatewayRateLimit）
//	   执法——「各处不同标准的限流」收敛为一个标准。
func wrapAnomalyDetector(next http.Handler, manager *anomaly.Manager, securitySink *securityevent.Sink, patternCache *securitypattern.Cache) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 快速路径：非聊天端点直接放行
		path := r.URL.Path
		isChatEndpoint := strings.HasSuffix(path, "/chat/completions") ||
			strings.HasSuffix(path, "/messages") ||
			strings.HasSuffix(path, "/completions") ||
			strings.HasSuffix(path, "/responses")

		if !isChatEndpoint {
			next.ServeHTTP(w, r)
			return
		}

		// 无 key 身份不检测不计数（内部回环探针/静态 key 旁路/无验证模式）。
		keyInfo := streaming.VerifiedKeyInfoFromContext(r.Context())
		if keyInfo == nil || keyInfo.IsInternal {
			next.ServeHTTP(w, r)
			return
		}

		// session id 仅作日志元数据（窗口已按 api key ID 分桶）。
		//
		// ★ 2026-11-18：会话身份统一走 internal/sessionid（SSOT），不再直读头。
		//   旧写法只读 legacy `X-Session-Id` ⇒ **拿不到网关规范的 `X-Gw-Session-Id`**
		//   ⇒ 与 main_pipeline.go:853（G-ID-1）同一个洞：规范会话 id 整段丢失，
		//   安全事件的 session scope 挂不上会话谱系（memora 的 TaskID/AgentSessionID）。
		// ★ 口径与 main_pipeline.go:861 一致：FromHeaders（头表优先级 + 去敏）
		//   → DeriveGatewayID（裸 id 映射进 gw_ 命名空间 ⇒ 与会话表里的规范 id 同形）。
		// ★ 为什么**不**用 Resolve：它按 body > header 取值，而**本层不读 body**
		//   （body 归下游 handler 读）⇒ 这里只能用头表口径。
		// ★ 行为面：取值只进【日志字段】与【安全事件 scope】；检测器侧
		//   req.SessionID 无人消费（附件/媒体两个检测器在 Attachments/Messages 为空时
		//   直接返回 nil；频率检测按 api key ID 分桶）⇒ **不产生任何拦截差异**。
		sessionID := ""
		if sid, _ := sessionid.FromHeaders(r.Header); sid != "" {
			sessionID = sessionid.DeriveGatewayID(sid)
		}

		// 构造检测请求（轻量级，主要检测频率）
		req := &anomaly.Request{
			SessionID: sessionID,
			APIKeyID:  int64(keyInfo.ID),
			TenantID:  keyInfo.TenantID,
			// Attachments/Messages 暂时为空，只做频率检测
			// 完整的附件检测需要解析 body，后续可优化
		}

		ctx := r.Context()
		anomalies := manager.CheckAll(ctx, req)

		if len(anomalies) > 0 {
			// 出网用的作用域：检测发生的那一刻能拿到的标识。
			//
			// ★ 拿不到就留空，**不要用猜的值填充**：空值在消费侧能读成
			// 「当时没有」，猜出来的值会污染检索。
			securityScope := securityevent.Scope{
				TenantID:   keyInfo.TenantID,
				ProjectID:  os.Getenv("LLM_GATEWAY_MEMORA_PROJECT_ID"),
				InstanceID: instanceid.Resolve(),
				SessionID:  sessionID,
				RequestID:  strings.TrimSpace(r.Header.Get("X-Request-Id")),
				APIKeyID:   int64(keyInfo.ID),
			}
			detectedAt := time.Now().UTC()

			// 观察面：只记录（含原本会拦截的 high 档——观察模式零执法）。
			var enforce []*anomaly.AnomalyResult
			for _, a := range anomalies {
				if a.ObserveOnly {
					slog.Info("anomaly_observed",
						"code", a.Code,
						"severity", a.Severity,
						"message", a.Message,
						"metrics", a.Metrics,
						"session_id", sessionID,
						"api_key_id", keyInfo.ID,
						"tenant_id", keyInfo.TenantID,
						"path", path)
					publishSecurityEvent(securitySink, patternCache, a, securityScope, securityevent.ActionObserved, detectedAt)
					continue
				}
				enforce = append(enforce, a)
			}
			if len(enforce) == 0 {
				next.ServeHTTP(w, r)
				return
			}

			worst := anomaly.SelectHighestSeverity(enforce)

			// 记录所有执法面异常
			for _, a := range enforce {
				slog.Info("anomaly_detected",
					"code", a.Code,
					"severity", a.Severity,
					"message", a.Message,
					"metrics", a.Metrics,
					"session_id", sessionID,
					"api_key_id", keyInfo.ID,
					"path", path)
			}

			// 拦截高危异常
			if anomaly.ShouldBlock(worst.Severity) {
				slog.Warn("anomaly_blocked_request",
					"code", worst.Code,
					"severity", worst.Severity,
					"message", worst.Message,
					"session_id", sessionID,
					"api_key_id", keyInfo.ID,
					"path", path)

				// 处置动作如实上报：被拦的那条是 blocked，其余是 flagged。
				publishSecurityEvent(securitySink, patternCache, worst, securityScope, securityevent.ActionBlocked, detectedAt)
				for _, a := range enforce {
					if a != worst {
						publishSecurityEvent(securitySink, patternCache, a, securityScope, securityevent.ActionFlagged, detectedAt)
					}
				}

				httpStatus := anomaly.GetHTTPStatus(worst.Severity)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Anomaly-Code", worst.Code)
				w.WriteHeader(httpStatus)

				// 返回错误响应
				errResp := anomaly.FormatAnomalyError(worst)
				if err := json.NewEncoder(w).Encode(errResp); err != nil {
					slog.Error("failed to encode anomaly error", "error", err)
				}
				streaming.RecordGatewayAdmissionRejection(r, httpStatus, "anomaly_blocked", keyInfo)
				return
			}

			// medium/low severity：打标记但不拦截
			ctx = context.WithValue(ctx, "anomaly_flags", enforce)
			r = r.WithContext(ctx)

			for _, a := range enforce {
				publishSecurityEvent(securitySink, patternCache, a, securityScope, securityevent.ActionFlagged, detectedAt)
			}

			slog.Info("anomaly_warning",
				"code", worst.Code,
				"severity", worst.Severity,
				"action", "passed_with_flags",
				"session_id", sessionID,
				"api_key_id", keyInfo.ID)
		}

		next.ServeHTTP(w, r)
	})
}

// publishSecurityEvent 把一条检测结果按统一契约送进出网 sink。
//
// 非阻塞：sink 队列满时会丢事件并计数，**绝不阻塞请求**。写不进去也不影响
// 请求结果 —— 检测结论已经生效，事件只是它的投影。
//
// patternCache 是跨实例模式快照（M2-3）：命中时给事件挂上"全网视角"
// （这个模式别的实例也见过多少次）。它**不改变**事件的严重度、动作或任何
// 处置结论 —— 共享域的内容可能被污染，让它影响拦截等于把外部系统的
// 可信度接到请求路径上。
func publishSecurityEvent(sink *securityevent.Sink, patternCache *securitypattern.Cache, result *anomaly.AnomalyResult, scope securityevent.Scope, action securityevent.Action, detectedAt time.Time) {
	if sink == nil || result == nil {
		return
	}
	event := securityevent.FromAnomaly(*result, scope, action, detectedAt)
	if patternCache != nil {
		// 命中与否都不影响本函数的返回值与后续动作。
		patternCache.Annotate(&event)
	}
	sink.Publish(event)
}

// reconciliationShadowSetup logs why a gateway cannot capture per-attempt
// supplier evidence. Database-backed gateways capture it by default.
func reconciliationShadowSetup(env string, poolReady bool) bool {
	enabled, reason := reconciliationShadowDecision(env, poolReady)
	if !enabled {
		slog.Info("supplier attempt shadow ledger disabled; per-attempt provider evidence is NOT collected",
			"reason", reason,
			"env", "LLM_GATEWAY_RECONCILIATION_SHADOW_ENABLED")
	}
	return enabled
}

// An explicit value other than "true" remains an operator opt-out.
func reconciliationShadowDecision(env string, poolReady bool) (enabled bool, reason string) {
	switch {
	case env != "" && env != "true":
		return false, "switch_not_enabled"
	case !poolReady:
		return false, "database_pool_unavailable"
	default:
		return true, ""
	}
}
