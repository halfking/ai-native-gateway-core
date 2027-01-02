package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/bg"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/discovery"
	"github.com/kaixuan/llm-gateway-go/domains/analysis/sessionmeta"
	"github.com/kaixuan/llm-gateway-go/domains/attachments"     //nolint:depguard // attachment download/list routes live in the admin mux
	"github.com/kaixuan/llm-gateway-go/domains/credentialstate" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/dbdegradation"   //nolint:depguard // 数据库降级模块
	"github.com/kaixuan/llm-gateway-go/domains/memory"          //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/metrics"
	"github.com/kaixuan/llm-gateway-go/domains/modelcredibility" // model-credibility backend interface (modelCredibilityBackend)
	"github.com/kaixuan/llm-gateway-go/domains/modelquality"     // model-IQ backend interface (modelQualityBackend)
	"github.com/kaixuan/llm-gateway-go/domains/reportrollup"     // 对账报表读面/导出（2026-09-25）
	"github.com/kaixuan/llm-gateway-go/domains/requestdetail"
	"github.com/kaixuan/llm-gateway-go/domains/sanitizerules"
	"github.com/kaixuan/llm-gateway-go/domains/session"      //nolint:depguard // session state manager
	"github.com/kaixuan/llm-gateway-go/domains/sessionaudit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/stats"
	"github.com/kaixuan/llm-gateway-go/domains/stats/boardcache"
	v2 "github.com/kaixuan/llm-gateway-go/domains/ursm/v2"
	"github.com/kaixuan/llm-gateway-go/internal/accesspackage" // 2026-12-21 访问套餐 checker（管理 API + 路由访问门）
	"github.com/kaixuan/llm-gateway-go/internal/distlock"      // 2026-08-19 title-gen per-session distributed lock
	"github.com/kaixuan/llm-gateway-go/internal/jsonbody"
	"github.com/kaixuan/llm-gateway-go/internal/reqprobe"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/internal/securityevent"
	"github.com/kaixuan/llm-gateway-go/internal/securitypattern"
	"github.com/kaixuan/llm-gateway-go/internal/summarystore" //nolint:depguard // 2026-08-06 auto summary persistence
	"github.com/kaixuan/llm-gateway-go/internal/titlestore"   //nolint:depguard // durable title fencing/tombstone state
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/kaixuan/llm-gateway-go/pending"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
	"github.com/kaixuan/llm-gateway-go/proxy"
	"github.com/kaixuan/llm-gateway-go/secret"
	"github.com/kaixuan/llm-gateway-go/security/ipblocklist"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/security/sensitive"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/kaixuan/llm-gateway-go/taskprofile"
	"github.com/redis/go-redis/v9"
)

type controlledBodyDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// topologyStatsDB 是「实时拓扑当天统计」只读查询面。刻意保持窄接口
// （只有 Query）：db 字段是具体 *pgxpool.Pool，无法在单测里注入 pgxmock，
// 而这个端点的三条真问题（租户隔离 / 降级信封 / 未知桶保留）都必须能被
// 单测钉住，所以按 controlledBodyDB 的同款范式开一个窄口。
type topologyStatsDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	// QueryRow 供 clients-today 的 rollup 水位封顶查询（单值行）；pgxmock 与
	// 真实连接池都实现它。2026-10-29 头部统计轮扩展。
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// loginDB 是 handleLogin 的读写查询面。刻意保持窄接口（QueryRow + Exec）：
// db 字段是具体 *pgxpool.Pool，无法在单测里注入 pgxmock，而 handleLogin 的
// 登录路径（registry fallback探测 / users·tenants查询 / admin key落库）
// 都必须能被单测钉住，所以按 controlledBodyDB 的同款范式开一个窄口。
// nil ⇒ 用 h.db（生产路径零变化）。
type loginDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// teamGuardDB 是「api key 挂团队」的归属校验读面（★ 2026-11-23 12h 修订审计轮 ★）。
// 刻意保持窄接口（只有 Begin）：db 字段是具体 *pgxpool.Pool，无法在单测里注入
// pgxmock，而「跨租户挂团队」这条**安全判据**必须能被单测钉住，所以按
// controlledBodyDB / loginDB 的同款范式开一个窄口。nil ⇒ 用 h.db（生产路径零变化）。
type teamGuardDB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// usersDB 是**用户管理写路径**（建号 / 改号 / 删号 / 重置密码）的读写查询面。
// 刻意保持窄接口（QueryRow + Query + Exec）：db 字段是具体 *pgxpool.Pool，
// 单测里注入不了 pgxmock，而「非 default 租户不得拥有 super_admin」这条
// **安全判据**（建号与变更角色两条写路径）必须能被单测钉住 ⇒ 按
// controlledBodyDB / loginDB / teamGuardDB 的同款范式开一个窄口。
// nil ⇒ 用 h.db（生产路径零变化）。
type usersDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// tenantsDB 是租户写路径（createTenant 预检/事务/补偿回滚 + updateTenant 更新）
// 的读写查询面（2026-12-18 管理台写路径接 provider 族轮）。db 字段是具体
// *pgxpool.Pool、单测注入不了 pgxmock，而「Casdoor 建组织失败要补偿删组织 /
// 回滚本地半成品租户」与「Casdoor 组织不存在（ErrNotFound）仍照写本地」两条
// 判据必须能被单测钉住 ⇒ 按 usersDB / teamGuardDB 同款范式开窄口。
// nil ⇒ h.db（生产路径零变化）。
type tenantsDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// providerWriteDB 是**供应商写路径**（PATCH 改属性）的窄注入面。
// nil ⇒ h.db（生产路径零变化）。
//
// ★ 2026-12-02 12h 修订审计轮 P1-3：★ 「真源写失败不得被吞」这条判据
// 必须能被单测钉住（★ 而 db 字段是具体 *pgxpool.Pool、★ 注入不了 pgxmock ★）
// ⇒ ★ 按 usersDB / keyCreateDB 的同款范式开这个窄口。
//
// ★ 刻意保持**极窄**（★ 只有 Exec ★）：★ 它只服务于「写失败要报错」这条判据 ★
// ⇒ ★ 不给它开读面（★ 免得变成第二个万能 DB 口 ★）。
type providerWriteDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type Handler struct {
	db       *pgxpool.Pool
	registry *authplugin.Registry // Phase 2: plugin registry for auth/user/tenant operations
	bodyDB   controlledBodyDB
	// loginDB 是 handleLogin 的窄注入面（2026-11-15 phase3 合并轮）：nil ⇒ h.db。
	// 单测（auth_handlelogin_integration_test.go）需注入 pgxmock，而 db 是具体
	// *pgxpool.Pool —— 按 controlledBodyDB 同款范式开窄口。
	loginDB loginDB
	// teamGuardDB 是「api key 挂团队」归属校验的窄注入面（★ 2026-11-23 12h
	// 修订审计轮 ★）：nil ⇒ h.db。作用见 teamGuardDB 接口注释。
	teamGuardDB teamGuardDB
	// usersDB 是**用户管理写路径**的窄注入面（2026-11-26 角色治理轮）：nil ⇒ h.db。
	// 作用：让「非 default 租户不得拥有 super_admin」这条判据能在单测里被钉住。
	usersDB usersDB
	// orgPolicyDB 是 org/user 级模型策略 + org/user 钱包读写路径的窄注入面
	//（2026-11-27 三级配额制轮）：nil ⇒ h.db。作用见 orgPolicyDB 注释。
	orgPolicyDB orgPolicyDB
	// myProfileDB 是「用户综合信息只读自查」端点（GET /api/my/profile，
	// 2026-12-02 用户综合信息轮）的窄注入面：nil ⇒ h.db。
	// 作用：让「载荷三段俱全」与「无写路径」两条判据能在单测里被钉住。
	myProfileDB myProfileDB
	// keyCreateDB 是 createKey 的落库查询面（★ 2026-11-23 211 建 key 全量 500 回归
	// 根修 ★）：nil ⇒ h.db（keyCreateQuerier）。db 字段是具体 *pgxpool.Pool，单测里
	// 注入不了 pgxmock ⇒ 此前建 key 的测试都停在 DB 面之前 ⇒ 「落库语句引用了未应用
	// 迁移的列」这种缺陷没有任何东西会红。按 teamGuardDB 的同款范式开窄口。
	keyCreateDB keyConflictQuerier
	// keyCapsOverride 是 updateKeyCapabilities 的读写查询面（W4.2 能力绑 Key）：
	// nil ⇒ h.db（keyCapsQuerier）。按 keyCreateDB 同款窄注入面范式开，
	// 让「存在性检查 + UPDATE 语句形状」能被 pgxmock 钉住。
	keyCapsOverride keyCapsDB
	// resellerDB 是渠道商 CRUD 的读写查询面（W4.3 渠道商门户）：nil ⇒ h.db。
	// 按 usersDB / keyCreateDB 同款窄注入面范式开，让 resellers 表的 CRUD
	// 操作能在单测里用 pgxmock 钉住（reseller_handler.go）。
	resellerDB resellerDB
	// providerWriteDB 是**供应商 PATCH 写路径**的窄注入面（★ 2026-12-02 12h
	// 修订审计轮 P1-3 ★）：nil ⇒ h.db。让「真源写失败必须报错、且不得继续写
	// 派生副本」这条判据能被单测钉住。
	providerWriteDB providerWriteDB
	// tenantsDB 是租户写路径（createTenant / updateTenant）的窄注入面：
	// nil ⇒ h.db。见 tenantsDB 接口注释。
	tenantsDB tenantsDB
	// blockReviewCandidateReader 是「审核单候选规则」的读面（★ 2026-10-31
	// 拦截归因轮 ★）。★ nil ⇒ 用默认实现（sanitizerules 的逐单窗口读面）★
	// ⇒ ★ 单测可注入（★ 这个读面的**口径**是本轮的关键：逐单窗口 vs
	// ★ 整批一个窗口 ★ ⇒ 必须能被测到 ★）。
	blockReviewCandidateReader blockReviewCandidateReader
	topologyStatsDB            topologyStatsDB
	// topologyProviderKindsDB（2026-10-28 选路层轮）：provider-kinds 端点的
	// 注入口，理由与 topologyStatsDB 相同 —— 单测要能注入 pgxmock。
	topologyProviderKindsDB topologyStatsDB
	// marketPlatformDB（2026-11-13 A-17 收口 M1-T3）：市场平台注册表读写面
	// 注入口，同款范式（nil ⇒ 用 h.db）—— market_platforms.go。
	marketPlatformDB     marketPlatformDB
	bodyServiceJWTSecret string
	secret               string
	encKey               []byte
	keyring              *secret.Keyring // AES-256-GCM keyring; nil → Fernet legacy
	// requestAnomalies (2026-09-21) 请求侧异常（reqprobe）存储门面；
	// nil → /api/admin/request-anomalies* 返回 503。SetRequestAnomalyStore
	// 在启动时按 Full(Redis)/lite(内存) 模式注入。
	requestAnomalies *reqprobe.Coordinator
	// freeDiscovery (2026-09-09): 免费资源自动发现服务 (084 迁移三表).
	// SetFreeDiscovery 在启动时注入; nil = 路由返回 503 (no-DB 模式).
	freeDiscovery *freeDiscoveryDeps
	// topologyPlugins (2026-10-18): 实时拓扑「在用插件」清单来源
	// （builtin 治理插件 + external 插件进程状态）。SetTopologyPlugins
	// 在启动时注入；nil = /api/admin/topology/plugins 返回 degraded 信封。
	topologyPlugins topologyPluginsSource
	// scanSchedulerStatus (2026-09-14, R20 §二.6): liveness probe for the
	// periodic scan worker. nil → /api/free-discovery/scan-scheduler/status
	// returns 503. Set by SetScanSchedulerStatus at startup.
	scanSchedulerStatus ScanSchedulerStatusProvider
	discSvc             *discovery.Service
	credCycler          *bg.CredentialCycler
	credRecov           *bg.CredentialRecovery
	envCleaner          *bg.EnvelopeCleaner
	stickyClean         *bg.StickyCleaner
	taxSync             *bg.TaxonomySync

	// localServiceDB（★ 2026-12-01 L268 轮 ★）是「本地推理服务」端点的
	// 读/写面。★ nil ⇒ 用 h.db（pgxpool.Pool）。按 usersDB / keyCreateDB /
	// teamPolicyDB 的同款窄注入面范式：h.db 是具体类型 ⇒ 单测注不进 pgxmock
	// ⇒ 没有这个口，新端点在单测里就**一条 DB 语句都跑不到**。
	//
	// ★ ★ ★ **★ 为什么放在 `taxSync` 之后、★ 而不是紧挨着 `scanSchedulerStatus` ★ ★ ★**：★
	// 上游那几个字段与 `scanSchedulerStatus`（★ 20 字符 ★）**同属一个 gofmt 对齐组** ★
	// ⇒ ★ **在它们中间插一个字段、★ 就会把那个对齐组切成两段** ★
	// ⇒ ★ **⇒ 那一段的列宽会变、★ 而上游那段就跟着变成 gofmt 噪声** ★
	// ⇒ ★★ **⇒ 所以本轮把新字段放在这一组**之后**、★ 上游那一段保持逐字不动 ★★（★
	// ★ 顺带是本仓「不给上游添噪音」那条纪律的一个小实例 ★）★★
	localServiceDB localServiceDB
	// localServiceScan（★ 2026-12-01 L268 轮 ★）是扫描器的注入面：nil ⇒ 真扫描
	// （探真实端点）。★ 单测注入假扫描结果 ⇒ handler 的**编排逻辑**（报告 ⇒ JSON、
	// 跳过语义、错误码）可被钉住，而不必依赖本机跑着 ollama。
	localServiceScan func(ctx context.Context, hosts []string, ports []int) localservice.ScanReport
	// 2026-08-26 hot-reload: in-process sticky cache for clear-for-credential
	// on PATCH binding/credential. Cleared by HandleRoutingCandidateBindingUpdate
	// and updateCredential so new sessions can re-enter load balancing
	// without waiting for the sticky TTL to expire.
	stickyCache StickyCacheClearer
	// 2026-08-26 hot-reload: in-process limiter for hot-update of
	// concurrency_limit on PATCH credential/binding. The Limiter pool's
	// per-credential semaphore capacity is refreshed by
	// HandleRoutingCandidateBindingUpdate / updateCredential.
	limiter LimiterCapacitySetter
	// liveRouting (Wave 1 A1, 2026-09-22): 生产路由源，/api/routing/resolve
	// 用它经 Router.PlanCandidatesPinned 产出与真实请求同源的 plan_order。
	// nil → plan_order 空 + source=unavailable（no-DB / 老装配形态）。
	liveRouting *LiveRoutingSource
	probeV2     *bg.CredentialProbeV2  // 900-series: mini-chat probe (spec §5)
	probePicker *bg.DefaultProbePicker // 900-series: default probe model (spec §4)
	modelProbe  *bg.ModelProbeRunner   // 2026-06-18: per-model re-probe of failing bindings (spec 2026-06-18-model-probe-rounds)
	// 2026-08-29 代理管理：由 proxyRuntime() 惰性构建（见 admin/proxy.go），
	// 避免改动所有 Handler 构造点。请求路径不会启动后台 goroutine。
	proxyOnce sync.Once
	proxyMgr  *proxy.Manager
	// liteSessions 为 lite(sqlite) 存储模式的会话读面（R28-S-2）；nil=非 lite 模式。
	liteSessions LiteSessionsReader
	proxyStore   proxy.Store
	// balanceQuotaProbe (2026-08-23 hzx-2 audit) was intended to back an admin
	// "force re-check after recharge" endpoint, but that endpoint was never
	// implemented (2026-11-20 L6 audit). The field has a setter
	// (SetBalanceQuotaProbe) but zero HTTP route consumers. Recharge detection
	// currently relies on the 2-minute background tick or manual SQL.
	balanceQuotaProbe *bg.BalanceQuotaProbe
	// 2026-07-23: 系统监测模块 — 所有探测任务的唯一入口 (design §1.2 #1).
	// nil 时 /api/admin/system-monitor/* 端点 503；探测仍可能由旧 worker 跑。
	systemMonitor    SystemMonitorBackend
	systemMonitorSSE *SystemMonitorSSEHub
	// probeStreamHub (2026-08-11) fans out self-check / node-probe lifecycle
	// events to the dashboard 自检 tab over SSE, mirroring the live request
	// stream. nil when Redis is not wired — the route is then not registered.
	probeStreamHub *ProbeSSEHub
	// probeQueue (2026-08-13, 需求 6) is the unified self-check queue; exposed via
	// the public POST/DELETE /api/admin/probe/tasks API so external callers can
	// add/remove probe tasks without knowing internal details. nil in tests.
	probeQueue *bg.ProbeQueue
	// freePoolSSE (2026-08-11) fans out free-pool credential quota events
	// (rate_limited / quota_exhausted / recovered) to the 免费资源 tab over
	// SSE, so the operator sees state changes without manual refresh. nil when
	// Redis is not wired — the route is then not registered (polling still works).
	freePoolSSE *FreePoolSSEHub
	// 2026-06-23 Phase 2/3: backs /api/candidate-failures* endpoints.
	// Wired from cmd/gateway/main.go via SetCandidateFailureHandlers so
	// /alerts can read live data from the CandidateFailureMonitor.
	cfHandlers  *candidateFailureHandlers
	vceHandlers *vendorCredentialErrorHandlers
	// 2026-09-05 审计闭环1: backs GET /api/errors/trend（supplier_error_stats
	// 预聚合读端 + supplier_errors_unified 明细兜底）。
	errorsTrendHandlers *errorsTrendHandlers
	fpSlots             *credentialfpslot.Manager
	// pendingStore (Track C C7, 2026-06-18) is the durable cache
	// for client reconnect and vendor async retry. nil disables
	// the /api/admin/pending-responses* endpoints; the GET
	// endpoint on /v1/sessions/{id}/pending-response is
	// unaffected (it lives in the sessions package, not here).
	pendingStore  *pending.Store
	settingsStore *settings.StoreDB // settings-management: DB-backed settings backend (Q1: B)
	// liveStreamHub (2026-07-03) fans out newly-persisted
	// _request_logs rows to dashboard SSE clients at
	// GET /api/admin/live-stream. nil disables the endpoint.
	liveStreamHub *LiveStreamSSEHub
	// requestTraceHandler (2026-07-17) exposes the per-request trace
	// viewer + AI prompt builder. nil hides the endpoints.
	requestTraceHandler *RequestTraceHandler
	// boardCache (2026-07-14) Redis baseline+delta for dashboard board API.
	boardCache *boardcache.Service
	// boardOperationalCache caches discovery/probe/selfcheck for /dashboard/operational.
	boardOperationalCache *boardOperationalCache
	// opsOverviewCache bundles ops overview stats for /api/admin/ops/overview.
	opsOverviewCache *opsOverviewCache
	// 2026-08-17 OPTIMIZATION: in-memory LRU+TTL cache for fetchRequestBodies.
	// Reduces repeat dashboard click latency from 5s columnar scan to < 1ms.
	// Stats surfaced via admin/stats endpoint (see admin/handler.go stats handler).
	bodyFetchCache *bodyFetchCache
	// ipBlocklist backs security IP denylist admin + request gate cache.
	ipBlocklist *ipblocklist.Service
	// bodySizeTracker (2026-07-25) tracks request/response body size stats in Redis
	// for real-time dashboard display. nil disables body size metrics.
	bodySizeTracker *stats.BodySizeTracker
	// sensitiveWordEngine (2026-07-18) backs the admin sensitive-words
	// management endpoints (reload, status, match). nil disables the
	// endpoints. Wired from cmd/gateway/main.go.
	sensitiveWordEngine *sensitive.SensitiveWordEngine
	// sanitizePatternDetector reloads SmartSaniGuard's YAML rule set through
	// the same admin operation as sensitive words.
	sanitizePatternDetector *sanitize.PatternDetector
	sanitizeRuleManager     *sanitizerules.Manager
	// routeIncidentHandler (2026-07-13) backs the read-only
	// /api/admin/route-incidents* endpoints. nil disables the
	// diagnose feature on the swim lane.
	routeIncidentHandler *RouteIncidentsHandler
	// providerCostReconciliationHandler (2026-08-15, M3 CO-3) backs the
	// /api/admin/provider-cost-reconciliation* endpoints (月度账单导入 +
	// diff 查询). nil (default) keeps the endpoints unregistered —
	// flag-off behavior is identical to main.
	providerCostReconciliationHandler *ProviderCostReconciliationHandler
	// mobileNodeDescriptor signs short-lived node QR payloads for the native
	// client; the signed endpoint remains super-admin-only.
	mobileNodeDescriptor *MobileNodeDescriptorService
	peakCollector        interface {
		Acquire(credID int64, model string)
		Release(credID int64, model string)
		Stats() map[string]interface{}
		GetLiveConcurrent(credID int64, model string) int64
	}
	// autoIndexRefresher is wired from cmd/gateway/main.go to let the
	// /api/admin/auto-route/refresh endpoint trigger immediate
	// credential_model_index refresh. nil in test mode.
	autoIndexRefresher interface {
		RefreshOnce(ctx context.Context) error
	}
	feedbackAnalyzer interface {
		AnalyzeOnce(ctx context.Context) error
	}
	// reportRollupWorker 对账报表每日聚合 worker（手动重跑端点用）。
	reportRollupWorker interface {
		RollupDateDetached(day time.Time) (reportrollup.RollupStats, error)
	}
	// statsMinuteRebuilder 看板分钟统计表的历史回填 worker
	// （/api/admin/dashboard/rollup/rebuild 用）。
	statsMinuteRebuilder statsRebuildWorker
	// memoraClient provides connectivity status for the admin UI.
	// Structural interface avoids importing the memora package directly.
	memoraClient interface {
		Disabled() bool
		Ping(ctx context.Context) error
		BaseURL() string
		SmartSearch(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error)
	}
	// memoraSink provides write-path stats for the admin UI.
	memoraSink interface {
		Stats() memory.Stats
		Pause()
		Resume()
	}
	// securityEventSink provides the M2-2 security event outbox stats.
	//
	// ★ 为什么单独一个字段而不是并进 memoraSink：两者是**不同的写面**
	// （会话记忆 vs 安全事件），丢弃率与失败率的含义也不同 —— 并在一起
	// 会让"会话记忆在写"被误读成"安全事件也在写"。
	securityEventSink interface {
		Stats() securityevent.Stats
	}
	// securityPatternSync provides the M2-3 cross-instance pattern sync
	// stats (pulls / observations / patterns / errors + cache counters).
	//
	// ★ 单独一个字段：它是**读面**（会话记忆与安全事件的写面都不属于它），
	//   并进去会让"会话记忆在写"被误读成"跨实例模式在同步"。
	//
	// ★ errors / stale 必须露出来：共享域读不到时快照会停在上一份，
	//   一个看不见的失败会被读成"别的实例没有新模式"。
	securityPatternSync interface {
		Stats() securitypattern.SyncStats
	}
	// securityPatternCache provides the M2-3 local pattern snapshot
	// counters (patterns / fetched_at / stale / annotated / stale_skipped).
	securityPatternCache interface {
		Stats() securitypattern.CacheStats
	}
	// stateManager (2026-06-30) provides live credential×model state for
	// the /api/credentials/{id}/test + /state endpoints and feeds the
	// router with real-time availability decisions. nil disables the
	// state-management feature; routing falls back to DB-based health.
	stateManager credentialstate.StateProvider
	// modelPolicy (Round 48, 2026-06-21) is the tenant-scoped model
	// denylist cache.  admin handlers call Invalidate after every
	// write so the next chat request sees the change without waiting
	// for the 60s TTL.  Interface avoids an import cycle (admin
	// → relay would be ugly; relay → admin already exists).
	// 2026-11-27 三级配额制轮：加 InvalidateOrg/InvalidateUser（组织/用户
	// 级策略写路径的缓存失效；*modelpolicy.Checker 同时满足三方法）。
	// 2026-11-28 L144 轮：加 InvalidateApplication（application/Key 级
	// allowed_models_json allowlist 写路径同款失效）。
	modelPolicy interface {
		Invalidate(tenantID string)
		InvalidateOrg(orgID int64)
		InvalidateUser(userID int64)
		InvalidateApplication(appID int64)
	}
	// accessPackages (2026-12-21 余额归一化路由与访问套餐轮) 是租户访问套餐
	// 判定/计价 checker；管理 API 读写后调用 Invalidate 立即失效 60s 缓存。
	// nil = 未接线（/effective 返回 503，其它管理端点仍可读写 DB）。
	accessPackages *accesspackage.Checker
	// keyVerifier (2026-07-17) invalidates the KeyInfo cache when admin
	// writes (update rate limits, enable/disable, revoke, patch profile)
	// change a key, so the next chat request reloads from DB instead of
	// serving a stale entry for up to 60s. Interface avoids importing
	// domains/authentication here.
	keyVerifier interface {
		InvalidateKeyID(id int)
	}
	// modelQualityBackend (2026-08-11) backs the model-IQ admin endpoints:
	//   POST /api/admin/model-iq/trigger  — run an on-demand IQ test on one node
	// nil disables the trigger endpoint (history/node-latest/catalog still work
	// by reading the DB directly). Wired from cmd/gateway/main.go.
	modelQualityBackend interface {
		TestSingleNode(ctx context.Context, credentialID int, rawModel string) (*modelquality.QualityScore, error)
	}
	// modelCredibilityBackend (2026-10-29) backs the model-credibility admin
	// endpoints:
	//   POST /api/admin/model-credibility/trigger — scan one node on demand
	//   POST /api/admin/model-credibility/scan    — scan all active nodes
	// nil disables those two endpoints; list/catalog/detail/history read the
	// DB directly and keep working. Wired from cmd/gateway/main.go.
	modelCredibilityBackend interface {
		ScanNode(ctx context.Context, credentialID int64, rawModelName string) (*modelcredibility.Result, error)
		ScanAll(ctx context.Context) (int, error)
	}
	// providerSettingsResolver (2026-06-20) provides provider-level setting
	// overrides for compression, cache, etc. Wired from cmd/gateway/main.go.
	providerSettingsResolver *settings.ProviderSettingsResolver
	refreshMu                sync.Mutex            // guards lazy init of refreshState
	refreshState             *providerRefreshState // per-provider "refresh model list" tracking (see providers.go)
	// healthTracker (2026-06-22) provides access to the routing health tracker
	// for credential monitor endpoints. Wired from cmd/gateway/main.go.
	healthTracker interface {
		Enabled() bool
	}
	redisClient            interface{}                   // Redis client for sliding window access
	titleDistLock          distlock.Manager              // 2026-08-19 per-session title-gen distributed lock; defaults to in-process LocalManager
	billingAdmin           *billingAdmin                 // 2026-11-29 billing 引擎接线包：/api/admin/billing/* 桥接（SetBillingAdmin 注入；nil ⇒ 该面 503）
	titleStore             *titlestore.Store             // durable title fencing/tombstone state
	analysisMetadataStore  *sessionmeta.MetadataStore    // arrival/final session analysis metadata
	availabilityReader     *bg.ModelAvailabilityReader   // 2026-06-29 mirror of unified probe state to Redis
	availabilityBackfill   *bg.AvailabilityCacheBackfill // 2026-06-29 on-demand DB→Redis cache rebuild
	availabilityKeyCounter *bg.AvailabilityKeyCounter    // 2026-06-29 on-demand SCAN-based key count
	autoTitleGen           *AutoTitleGenerator           // Auto session title generator (2026-06-22)
	autoSummaryGen         *AutoSummaryGenerator         // 2026-08-06 incremental session summary via map-reduce
	sessionManager         *session.Manager              // 2026-07-06 会话状态管理 (state, cred rotation, lifecycle)
	sessionDBWriter        *session.DBWriter             // 2026-07-06 批量异步写 DB worker
	sessionCleanupWorker   *session.CleanupWorker        // 2026-07-06 清理过期 stopped session

	// 数据库降级模块 (2026-07-10)
	dbMonitor   *dbdegradation.Monitor
	fileReader  *dbdegradation.FileReader
	recovery    *dbdegradation.Recovery
	ttlManager  *dbdegradation.TTLManager
	degradation *degradationControl

	dashboardEventRecorder interface {
		RecordAccess(tenantID, userID, userRole, sessionID, apiPath, apiMethod string, statusCode int, responseTime time.Duration, cacheHit bool)
	}

	// identityPool is the legacy Layer 0 cap on total distinct end-user fingerprints.
	// nil when the global cap feature is disabled.
	// Wired from cmd/gateway/main.go.
	// Defined as an interface here to avoid a direct package dependency.
	identityPool interface {
		Stats(ctx context.Context) interface{}
		SetMaxIdentities(n int)
	}

	// approvalMgr (2026-06-27) 会话审批管理器，用于审批高风险会话
	approvalMgr *sessionaudit.ApprovalManager

	// approvalResumeHandler (2026-07-03) 审批恢复处理器，用于在审批通过后恢复 LLM 调用
	approvalResumeHandler interface {
		ResumeAfterApproval(ctx context.Context, approvalID, tenantID string) error
	}

	// configManager (2026-07-08) 审批配置管理器，用于管理租户审批规则
	configManager ConfigManagerService

	// attachmentHandler (2026-07-01, migration 325) 提供附件下载
	// (GET /api/attachments/{path...}) 与按请求列出附件元数据
	// (GET /api/logs/{request_id}/attachments) 的能力。nil 时附件下载
	// 端点返回 503，按请求列表端点返回空数组。由 cmd/gateway/main.go
	// 在 attachmentStorage 初始化成功后通过 SetAttachmentHandler 注入。
	attachmentHandler *attachments.Handler
	// attachmentStorage (2026-07-02) 持有附件文件系统存储实例，用于
	// 运行时热切换目录（迁移）与文件系统统计。nil 表示未启用文件存储。
	attachmentStorage AttachmentStorageService
	// migrationState / migrationMu 用于「存储目录迁移」的异步进度跟踪
	// （复制旧目录→切换 BaseDir→删除旧目录）。lazy 初始化，与 provider
	// refresh 的 providerRefreshState 同构。见 admin/storage_migration.go。
	migrationState *migrationState
	migrationMu    sync.Mutex
	// pendingMigrationRunID 在 PUT /api/admin/storage/config 触发迁移后短暂
	// 置位，供随后的 GET-assemble 响应带上 migration_run_id。atomic.Value
	// 避免与并发 GET 竞争。每次 PUT 末尾复位为 ""。
	pendingMigrationRunID atomic.Value // string

	// hotJobMgr 持有所有 hot 表迁移的异步任务状态；详见 data_lifecycle_hot_partition.go。
	// 在 NewHandler 中初始化，永不为 nil。
	hotJobMgr *hotJobManager

	// lifecycleJobs 是通用异步任务注册表（drop partition / vacuum / reindex）；
	// 详见 data_lifecycle_jobs.go。在 NewHandler 中初始化，永不为 nil。
	lifecycleJobs *jobRegistry

	// hotCron 是 hot 表夜间自动迁移调度器；StartHotCron() 启动 goroutine。
	// nil 表示未启用（DB 不可用 / 测试模式）。
	hotCron *HotCronScheduler

	// jobRegistry 是通用异步任务注册表（drop partition / vacuum / reindex）；
	// 详见 data_lifecycle_jobs.go。在 NewHandler 中初始化，永不为 nil。
	jobRegistry   *jobRegistry
	jobRegistryMu sync.Mutex

	// ursmV2 (2026-07-24) 是 URSM v2 Manager，用于紧急修复操作时
	// 同时清除 Redis 中的冷却/错误计数状态。通过 SetURSMv2 注入。
	ursmV2 *v2.Manager

	// circuitResetter (2026-08-15) resets the in-process credential circuit
	// breaker so emergency repair (force_enable / clear_circuit) takes effect
	// on the request hot path immediately instead of waiting for the in-memory
	// OPEN cooling window. nil → in-memory breakers are left untouched.
	//
	// ★ P0-a (2026-11-19 审计轮): 补齐 model 分量——熔断器键为
	// "providerID/credentialID/model"，重置必须落到生产记账所用的那把
	// breaker 上。修复前只重置 legacy 凭据作用域 ⇒ 管理面「清除熔断」
	// 返回 200 却毫无效果（per-model breaker 仍是 OPEN）。
	// model 为空 ⇒ 重置该 (provider, credential) 下的全部模型作用域。
	circuitResetter interface {
		Reset(providerID, credentialID int, model string)
	}

	// credStateRecoverer (2026-08-15) marks the legacy credentialstate cache
	// (mem 10s / Redis 5min) as available with a probe-success semantics so
	// emergency repair is not blocked by stale Unavailable=false entries.
	// nil → credentialstate is left to its 60s recovery ticker / Redis TTL.
	credStateRecoverer interface {
		UpdateFromProbe(ctx context.Context, state *credentialstate.State)
	}

	// probeSubmitter (2026-08-23, hzx-2 audit) lets the focused
	// /api/routing/credentials/{id}/reset-state endpoint trigger an
	// immediate self-check probe so the operator doesn't have to wait for
	// the next 5-min tick to learn whether the upstream is back.
	// nil → trigger_probe=true is silently ignored.
	//
	// Stored as a function value (not an interface) so cmd/gateway/main.go
	// can wire a closure around the late-constructed NodeProbeWorker
	// without needing a named adapter type.
	probeSubmitter func(credentialID int, rawModel, tenantID, parentReqID string)

	// autoHealOneShot (2026-08-23, hzx-2 audit) is the bg.CredentialAutoHealWorker.OneShot
	// method bound to the credentialAutoHealWorker instance. The reset-state
	// endpoint calls it synchronously after a successful reset so the
	// self-heal probes start within the same request instead of waiting
	// for the next 5-min tick. Returns the number of (cred, model) pairs
	// submitted. nil → the endpoint silently skips this step.
	autoHealOneShot func(ctx context.Context, credentialID int) int

	// requestDetailStore (2026-08-25): in-flight request meta + per-request_id
	// local body files. Locator prefers memory/file before DB dual-write.
	requestDetailStore   *requestdetail.Store
	requestDetailLocator *requestdetail.Locator
	// liveStreamRedisStore (2026-08-30): optional Redis-backed live
	// request cache. When non-nil, SetRequestDetailStore wires it as the
	// Locator's LiveDetailReader so swim-lane clicks resolve immediately.
	liveStreamRedisStore *LiveStreamRedisStore
	// requestDetailRetry preserves the operator-supplied retry policy when
	// the locator is rebuilt after live-stream wiring.
	requestDetailRetry    LocatorRetryConfig
	requestDetailRetrySet bool

	// rateLimiter (V3.2-LP5, 2026-08-14) 节点操作限流器：test-now 1req/s per-cred + 10req/min per-operator。
	rateLimiter *nodeOperationsRateLimiter
	// statsShadowExecutor runs bounded, read-only legacy/canonical comparisons.
	statsShadowExecutor *statsShadowExecutor
	// auditLogger (V3.2-LP5, 2026-08-14) 节点操作审计：异步写入 request_state_transitions。
	auditLogger *nodeOperationAuditLogger

	// titleGenerator (2026-12-02) generates session titles using LLM.
	// Backs the /api/sessions/{id}/title/* endpoints. When nil, falls back
	// to simple string truncation. Wired from cmd/gateway/main.go.
	// See: domains/session/title_generator.go, Migration 1013.
	titleGenerator *session.TitleGenerator

	// readCache（2026-12-17 性能优化轮）：热点读聚合接口的有界 TTL + singleflight
	// 结果缓存；惰性初始化（responseReadCache，见 admin/read_cache.go）。
	readCacheOnce sync.Once
	readCache     *readCache

	// tenantStatsDB（2026-12-18 性能优化验证轮）：租户统计 V2 的窄注入面；
	// nil ⇒ h.db。让缓存命中/键归一化/错误不缓存可被 pgxmock 直接钉住。
	tenantStatsDB tenantStatsQuerier

	// routingProbeDB（2026-12-29 低危收口）：handleRoutingProbe 的供应商/凭据
	// 查表读面；nil ⇒ h.db。让「无可用供应商 ⇒ 503」与「DB 错误 ⇒ 500」的
	// 分流能被 pgxmock 直接钉住。
	routingProbeDB queryRower

	// keyPatchOverride 是 patchKey 的读写查询面（★ 2026-12-29 R-L463-1 同族缺口 ★）：
	// nil ⇒ h.db（keyPatchQuerier）。让「owner_user 必须属于 key 所在租户，否则
	// 400 且不写库」这条安全判据能被 pgxmock 单测钉住。
	keyPatchOverride keyPatchDB

	// modelDeleteOverride 是 deleteModel（W4 模型 DELETE）的事务 + 审计窄注入面：
	// nil ⇒ h.db。同 usersDB / keyCreateDB 范式，让「404 / 已删幂等 200 不写审计 /
	// FOR UPDATE / UPDATE 参数 / 提交后失效缓存」这些分支能被 pgxmock 直接钉住。
	modelDeleteOverride modelDeleteDB
}

// refreshDB returns the pool used by catalog writes during an admin model
// refresh. Keeping the accessor local avoids widening Handler's public API.
func (h *Handler) refreshDB() *pgxpool.Pool {
	return h.db
}

// NewHandler creates a new admin handler.
// registry can be nil for legacy operation (Phase 2 migration in progress).
func NewHandler(db *pgxpool.Pool, secretKey string, encKey []byte, registry *authplugin.Registry) *Handler {
	h := &Handler{
		db:                   db,
		registry:             registry,
		bodyDB:               db,
		topologyStatsDB:      db,
		bodyServiceJWTSecret: strings.TrimSpace(os.Getenv("LLM_GATEWAY_SESSION_SERVICE_JWT_SECRET")),
		secret:               secretKey,
		encKey:               encKey,
		rateLimiter:          newNodeOperationsRateLimiter(),
		auditLogger:          newNodeOperationAuditLogger(db),
		// 2026-08-17 OPTIMIZATION: LRU 1024 entries × 5min TTL.
		// 1024 entries × ~20KB/entry ≈ 20MB max footprint (rule 23 §3).
		// 5min TTL ≈ body 数据写入后罕见被修改（rule 36 §1 持久化）。
		bodyFetchCache:      newBodyFetchCache(1024, 5*time.Minute),
		statsShadowExecutor: newStatsShadowExecutor(db),
		// 2026-08-19: title generation lock defaults to the in-process
		// LocalManager so no-Redis deployments still benefit from
		// single-flight semantics within a single replica. The wiring
		// code in cmd/gateway/main.go upgrades this to a Redis-backed
		// manager once the cluster Redis client is healthy.
		titleDistLock:         distlock.NewLocalManager(),
		titleStore:            titlestore.New(db),
		analysisMetadataStore: sessionmeta.NewMetadataStore(db),
	}

	// Initialize auto title generator
	h.autoTitleGen = NewAutoTitleGenerator(h)
	// 2026-08-06: initialize incremental-rolling session summary generator.
	// Persists via internal/summarystore so the v2 dispatch worker and the
	// on-request path share one row shape.
	h.autoSummaryGen = NewAutoSummaryGenerator(h, summarystore.NewStore(db))
	// 2026-07-13: hot 表异步迁移任务注册表（内存）；异步任务状态由前端轮询查询
	h.hotJobMgr = newHotJobManager()
	// 2026-07-13: 通用异步任务注册表，管理 drop partition / vacuum / reindex 等任务
	// lazy init via getJobRegistry()
	return h
}

// SetLoginDB wires the loginDB narrowing interface for handleLogin.
// Called from cmd/gateway/main.go in lite mode to inject SQLite connection.
// When left nil, authDB() falls back to h.db (legacy PG path).
func (h *Handler) SetLoginDB(db loginDB) {
	h.loginDB = db
}

// SetAttachmentHandler wires the attachment download/list handler. Called
// from cmd/gateway/main.go after attachmentStorage is successfully built.
func (h *Handler) SetAttachmentHandler(ah *attachments.Handler) {
	h.attachmentHandler = ah
}

// SetAttachmentStorage wires the attachment filesystem storage instance.
// Called from cmd/gateway/main.go；用于运行时目录迁移与文件系统统计。
func (h *Handler) SetAttachmentStorage(s AttachmentStorageService) {
	h.attachmentStorage = s
}

// SetModelPolicy (Round 48, 2026-06-21) wires the tenant-scoped model
// denylist cache so admin write endpoints can invalidate per-tenant
// entries.  Called from cmd/gateway/main.go after constructing both
// the admin Handler and the modelpolicy.Checker.
// 2026-11-27 三级配额制轮：接口加 InvalidateOrg/InvalidateUser（组织/用户
// 级策略写路径同款失效）。2026-11-28 L144 轮：加 InvalidateApplication。
func (h *Handler) SetModelPolicy(mp interface {
	Invalidate(tenantID string)
	InvalidateOrg(orgID int64)
	InvalidateUser(userID int64)
	InvalidateApplication(appID int64)
}) {
	h.modelPolicy = mp
}

// SetAccessPackageChecker wires the shared access-package Checker (same instance
// installed as provider.SetCandidateAccessGate) so admin writes invalidate the
// 60s snapshot immediately.
func (h *Handler) SetAccessPackageChecker(c *accesspackage.Checker) {
	h.accessPackages = c
}

// SetKeyVerifier (2026-07-17) wires the KeyInfo cache so admin write endpoints
// (updateKeyLimits, setKeyEnabled, deleteKey, patchKey) can invalidate a key's
// cached entry after mutating it, making rate-limit / status changes effective
// immediately instead of after the 60s TTL. Called from cmd/gateway/main.go.
func (h *Handler) SetKeyVerifier(kv interface{ InvalidateKeyID(id int) }) {
	h.keyVerifier = kv
}

// invalidateKeyCache drops the cached KeyInfo for an api_key after a write.
// Safe to call when no verifier is wired (no-op). Called by admin write
// endpoints in admin/keys.go so rate-limit / status changes apply on the next
// request instead of after the 60s TTL.
func (h *Handler) invalidateKeyCache(id int) {
	if h.keyVerifier != nil {
		h.keyVerifier.InvalidateKeyID(id)
	}
}

// SetProviderSettingsResolver (2026-06-20) wires the provider-level settings
// resolver so admin endpoints can clear cache after updates.
func (h *Handler) SetProviderSettingsResolver(psr *settings.ProviderSettingsResolver) {
	h.providerSettingsResolver = psr
}

// SetHealthTracker (2026-06-22) wires the routing health tracker for credential monitor endpoints.
func (h *Handler) SetHealthTracker(ht interface{ Enabled() bool }) {
	h.healthTracker = ht
}

// SetRedisClient (2026-06-22) wires the Redis client for sliding window access.
func (h *Handler) SetRedisClient(rc interface{}) {
	h.redisClient = rc
}

// SetTitleDistLock (2026-08-19) upgrades the title-generation distributed
// lock from the in-process LocalManager (set in NewHandler) to a
// Redis-backed manager. Safe to leave unset when Redis is unavailable —
// the title pipeline will still acquire the lock, just without
// cross-replica coordination. The title DistLock guards the leader /
// follower pattern for both the streaming auto-title pipeline and the
// admin summarize-title / PUT / DELETE handlers.
func (h *Handler) SetTitleDistLock(m distlock.Manager) {
	if m == nil {
		return
	}
	h.titleDistLock = m
}

// SetAvailabilityReader (2026-06-29) wires the Redis availability reader
// so admin endpoints can query the unified probe-state cache directly.
func (h *Handler) SetAvailabilityReader(r *bg.ModelAvailabilityReader) {
	h.availabilityReader = r
}

// SetAvailabilityBackfill (2026-06-29) wires the periodic DB→Redis cache
// rebuild worker. The admin /api/admin/probe/cache-rebuild endpoint
// invokes it on demand; the worker also runs every interval if started.
func (h *Handler) SetAvailabilityBackfill(b *bg.AvailabilityCacheBackfill) {
	h.availabilityBackfill = b
}

// SetAvailabilityKeyCounter (2026-06-29) wires the SCAN-based
// keyspace cardinality worker. The admin /api/admin/probe/cache-keys
// endpoint invokes CountOnce on demand; the worker also runs every
// interval if started.
func (h *Handler) SetAvailabilityKeyCounter(k *bg.AvailabilityKeyCounter) {
	h.availabilityKeyCounter = k
}

// GetAutoTitleGenerator (2026-06-22) returns the auto title generator for use by routing package.
func (h *Handler) GetAutoTitleGenerator() *AutoTitleGenerator {
	return h.autoTitleGen
}

// GetAutoSummaryGenerator (2026-08-06) returns the auto summary generator
// for use by the streaming chat handler. Symmetric with
// GetAutoTitleGenerator.
func (h *Handler) GetAutoSummaryGenerator() *AutoSummaryGenerator {
	return h.autoSummaryGen
}

// SetKeyring configures AES-256-GCM key rotation.  Call this at startup after
// loading the KEYRING_JSON environment variable.
func (h *Handler) SetKeyring(kr *secret.Keyring) {
	h.keyring = kr
}

// SetLiveStreamSSE wires the dashboard swim-lane SSE hub. Once set,
// GET /api/admin/live-stream starts streaming real-time request
// telemetry to connected dashboards. Pass nil to disable.
func (h *Handler) SetLiveStreamSSE(hub *LiveStreamSSEHub) {
	h.liveStreamHub = hub
}

// SetLiveStreamRedisStore wires the Redis-backed live-stream detail
// cache so the unified request detail locator can answer swim-lane
// clicks immediately, before the eventual _request_logs write.
// Pass nil to disable. It is safe to call before or after
// SetRequestDetailStore; the existing retry policy is preserved when
// the locator is rebuilt.
func (h *Handler) SetLiveStreamRedisStore(store *LiveStreamRedisStore) {
	h.liveStreamRedisStore = store
	// Rebuild the locator if the request-detail store was already
	// configured so a later wiring still picks up the live reader.
	if h.requestDetailStore != nil {
		h.SetRequestDetailStore(h.requestDetailStore)
	}
}

// SetRequestTraceHandler (2026-07-17) wires the trace viewer endpoints.
// nil disables the page.
func (h *Handler) SetRequestTraceHandler(rth *RequestTraceHandler) {
	h.requestTraceHandler = rth
}

// SetRouteIncidentsHandler wires the read-only route-incident API
// (Phase 1, 2026-07-13). Once set, /api/admin/route-incidents* and
// the /incident_update SSE envelope become available. Pass nil to
// disable (the swim lane's diagnose button is hidden in that case).
func (h *Handler) SetRouteIncidentsHandler(rih *RouteIncidentsHandler) {
	h.routeIncidentHandler = rih
}

// SetProviderCostReconciliationHandler wires the provider cost
// reconciliation API (M3 CO-3, 2026-08-15). Once set,
// POST /api/admin/provider-cost-reconciliation/bill and
// GET  /api/admin/provider-cost-reconciliation become available.
// Pass nil (or leave unset) to keep the endpoints unregistered.
func (h *Handler) SetProviderCostReconciliationHandler(hh *ProviderCostReconciliationHandler) {
	h.providerCostReconciliationHandler = hh
}

// SetMobileNodeDescriptorService enables signed gateway QR provisioning.
func (h *Handler) SetMobileNodeDescriptorService(service *MobileNodeDescriptorService) {
	if service != nil && service.netbird != nil {
		service.netbird.lock = netBirdDatabaseLock(h.db)
	}
	h.mobileNodeDescriptor = service
}

// SetSessionManager (2026-07-06) wires the session.Manager for the
// /api/admin/sessions/* endpoints. Pass nil to disable.
func (h *Handler) SetSessionManager(m *session.Manager) {
	h.sessionManager = m
}

// SetSessionDBWriter (2026-07-06) wires the batch DB writer.
func (h *Handler) SetSessionDBWriter(w *session.DBWriter) {
	h.sessionDBWriter = w
}

// SetSessionCleanupWorker (2026-07-06) wires the cleanup worker.
func (h *Handler) SetSessionCleanupWorker(c *session.CleanupWorker) {
	h.sessionCleanupWorker = c
}

// encryptCred encrypts a plaintext credential using AES-256-GCM (if keyring is
// configured) or Fernet-CBC legacy (backward-compat fallback).
// Returns the envelope string ready to store in key_ciphertext.
//
// 2026-08-18 (incident 154): a round-trip self-check is now performed before
// returning. The 154 production failure was caused by raw Fernet bytes being
// stored without base64-encode, leaving the column unreadable by DecryptAny.
// The self-check catches any future drift in the Encrypt path — if a caller
// returns an envelope that cannot be re-decrypted by the active keyring/fernet
// key, we refuse to hand it back, so the bad value never reaches the DB.
func (h *Handler) encryptCred(plaintext []byte) (string, error) {
	var envelope string
	if h.keyring != nil {
		out, err := secret.EncryptAESGCM(plaintext, h.keyring)
		if err != nil {
			return "", err
		}
		envelope = out
	} else {
		enc, err := encryptFernet(plaintext, h.encKey)
		if err != nil {
			return "", err
		}
		envelope = string(enc)
	}
	// round-trip: ensure decryptCred can read back exactly the plaintext we
	// just encrypted. If it fails, fail closed so callers never persist a
	// ciphertext the gateway can't later decrypt.
	if _, _, derr := h.decryptCred(envelope); derr != nil {
		return "", fmt.Errorf("encryptCred round-trip failed: %w", derr)
	}
	return envelope, nil
}

// decryptCred decrypts a credential stored as either a v1 AES-GCM envelope or
// a legacy Fernet token.  Returns (plaintext, isLegacy, error).
// When isLegacy=true the caller MAY re-encrypt and update the DB row.
//
// 2026-10-26 多模态标准接口轮：占位常量 localNoKeyPlaceholder 的**明文**
// 直通。历史成因：ensureLocalCredentialsForSeededProviders（启动期从 catalog
// 播种本地供应商）没有 Handler 的加密设施，把占位 key 明文写进了
// secret_ciphertext——该值不是秘密（是全仓公开常量），解密失败只会把
// 「刷新模型/健康检查」卡死在 "credential decrypt failed"（211 实测：
// refresh run 1ms 内失败）。明文直通等价于「按本来的值返回」，不引入任何
// 可伪造面：密文列里出现该常量 ⇔ 播种路径写过它。播种路径现已改为真
// 加密（SeedProvidersFromCatalog 接收加密器），本分支兜住全部存量行。
func (h *Handler) decryptCred(ciphertext string) (string, bool, error) {
	if ciphertext == localNoKeyPlaceholder {
		return localNoKeyPlaceholder, false, nil
	}
	pt, isLegacy, err := secret.DecryptAny(ciphertext, h.keyring, h.encKey)
	if err != nil {
		return "", false, err
	}
	return string(pt), isLegacy, nil
}

// decryptCredStr is a convenience wrapper over decryptCred that returns only
// the plaintext string and an error, discarding the isLegacy flag.
// Use this where lazy re-encryption is not needed.
func (h *Handler) decryptCredStr(ciphertext string) (string, error) {
	pt, _, err := h.decryptCred(ciphertext)
	return pt, err
}

func (h *Handler) SetDashboardEventRecorder(recorder interface {
	RecordAccess(tenantID, userID, userRole, sessionID, apiPath, apiMethod string, statusCode int, responseTime time.Duration, cacheHit bool)
}) {
	h.dashboardEventRecorder = recorder
}

func (h *Handler) SetDiscoveryService(svc *discovery.Service) {
	h.discSvc = svc
}

// SetApprovalManager (2026-06-27) 注入审批管理器
func (h *Handler) SetApprovalManager(mgr *sessionaudit.ApprovalManager) {
	h.approvalMgr = mgr
}

// SetApprovalResumeHandler (2026-07-03) 注入审批恢复处理器
func (h *Handler) SetApprovalResumeHandler(handler interface {
	ResumeAfterApproval(ctx context.Context, approvalID, tenantID string) error
}) {
	h.approvalResumeHandler = handler
}

// SetConfigManager (2026-07-08) wires the approval config manager for tenant approval rules.
// Called from cmd/gateway/main.go after constructing the config manager.
func (h *Handler) SetConfigManager(cm ConfigManagerService) {
	h.configManager = cm
}

func (h *Handler) SetBackgroundServices(credCycler *bg.CredentialCycler, credRecov *bg.CredentialRecovery, envCleaner *bg.EnvelopeCleaner, stickyClean *bg.StickyCleaner, taxSync *bg.TaxonomySync) {
	h.credCycler = credCycler
	h.credRecov = credRecov
	h.envCleaner = envCleaner
	h.stickyClean = stickyClean
	h.taxSync = taxSync
}

// 2026-08-26 hot-reload: small interfaces decouple admin handlers from the
// concrete Limiter / StickyCache types. The executors.StickyCache and
// credential.Limiter types already implement these (duck-typed). Defined
// here so admin/handler.go doesn't have to import the heavy packages just
// for two methods.

// StickyCacheClearer is the small surface of executors.StickyCache that the
// admin handler needs to clear sticky bindings for one credential.
type StickyCacheClearer interface {
	ClearForCredential(credID int) (int, error)
}

// LimiterCapacitySetter is the small surface of credential.Limiter that
// the admin handler needs to hot-update concurrency capacity.
type LimiterCapacitySetter interface {
	SetCredentialCapacity(providerID, credentialID, capacity int)
}

// SetHotReloadDeps wires the runtime caches that PATCH endpoints need to
// invalidate when admin changes a credential's priority / weight /
// concurrency_limit. Called from cmd/gateway/main.go.
func (h *Handler) SetHotReloadDeps(stickyCache StickyCacheClearer, limiter LimiterCapacitySetter) {
	if stickyCache != nil {
		h.stickyCache = stickyCache
	}
	if limiter != nil {
		h.limiter = limiter
	}
}

// SetProbeServices injects the 900-series background services (spec §4-5).
func (h *Handler) SetProbeServices(probeV2 *bg.CredentialProbeV2, picker *bg.DefaultProbePicker) {
	h.probeV2 = probeV2
	h.probePicker = picker
}

// SetModelProbeRunner wires the per-model re-probe worker (spec
// 2026-06-18-model-probe-rounds).  nil-safe — admin keeps working
// without the manual-trigger endpoint if the worker isn't running.
func (h *Handler) SetModelProbeRunner(r *bg.ModelProbeRunner) { h.modelProbe = r }

// SetBalanceQuotaProbe wires the balance/permanent quota probe worker.
// ⚠️ 2026-11-20 L6: the endpoint POST /api/admin/probe/force/{id} mentioned
// in earlier versions of this comment was never implemented — this field has
// a setter but zero HTTP consumers. Recharge detection currently relies on the
// 2-minute background tick or manual SQL (RearmCredentialFailures).
func (h *Handler) SetBalanceQuotaProbe(b *bg.BalanceQuotaProbe) { h.balanceQuotaProbe = b }

// SetModelQualityBackend wires the model-quality worker for the on-demand
// node IQ test endpoint (POST /api/admin/model-iq/trigger). Pass nil to
// disable only that endpoint; history/node-latest/catalog read the DB directly.
func (h *Handler) SetModelQualityBackend(b interface {
	TestSingleNode(ctx context.Context, credentialID int, rawModel string) (*modelquality.QualityScore, error)
}) {
	h.modelQualityBackend = b
}

// SetModelCredibilityBackend wires the model-credibility worker for the
// on-demand scan endpoints. Pass nil to disable only those endpoints;
// list/catalog/detail/history read the DB directly.
func (h *Handler) SetModelCredibilityBackend(b interface {
	ScanNode(ctx context.Context, credentialID int64, rawModelName string) (*modelcredibility.Result, error)
	ScanAll(ctx context.Context) (int, error)
}) {
	h.modelCredibilityBackend = b
}

// SetStateManager wires the credential-state manager for /api/credentials/*/state
// and /api/credentials/*/test endpoints. Pass nil to disable.
func (h *Handler) SetStateManager(sm credentialstate.StateProvider) { h.stateManager = sm }

func (h *Handler) SetFpSlots(m *credentialfpslot.Manager) {
	h.fpSlots = m
}

// SetPeakCollector injects the concurrency peak collector so the admin
// API can report live stats. Accepts a structural interface to avoid
// an import cycle with the bg package's optional methods.
func (h *Handler) SetPeakCollector(pc interface {
	Acquire(credID int64, model string)
	Release(credID int64, model string)
	Stats() map[string]interface{}
	GetLiveConcurrent(credID int64, model string) int64
}) {
	h.peakCollector = pc
}

// SetAutoIndexRefresher injects the bg.AutoIndexRefresher so the
// /api/admin/auto-route/refresh endpoint can trigger an immediate
// credential_model_index refresh. Accepts a structural interface to
// avoid an import cycle with the bg package.
func (h *Handler) SetAutoIndexRefresher(r interface {
	RefreshOnce(ctx context.Context) error
}) {
	h.autoIndexRefresher = r
}

// SetPendingStore (Track C C7, 2026-06-18) injects the durable
// pending response cache. nil disables the /api/admin/pending-
// responses* endpoints; the operator can still hit the public
// /v1/sessions/{id}/pending-response endpoint (lives in
// sessions/handler.go, not here).
func (h *Handler) SetPendingStore(s *pending.Store) {
	h.pendingStore = s
}

// SetURSMv2 (2026-07-24) injects the URSM v2 Manager so that emergency
// repair operations can also clear Redis state (cooling/disabled/fail_streak).
func (h *Handler) SetURSMv2(m *v2.Manager) {
	h.ursmV2 = m
}

// SetCircuitResetter (2026-08-15) injects the in-process circuit breaker
// manager (domains/credential.Manager) so emergency repair can reset a
// single credential's breaker immediately.
func (h *Handler) SetCircuitResetter(r interface {
	Reset(providerID, credentialID int, model string)
}) {
	h.circuitResetter = r
}

// SetCredStateRecoverer (2026-08-15) injects the credentialstate manager so
// emergency repair can force-recover its cached state via UpdateFromProbe.
func (h *Handler) SetCredStateRecoverer(r interface {
	UpdateFromProbe(ctx context.Context, state *credentialstate.State)
}) {
	h.credStateRecoverer = r
}

// SetProbeSubmitter (2026-08-23, hzx-2 audit) wires the focused
// /api/routing/credentials/{id}/reset-state endpoint to a probe-submitting
// function. Optional — when nil the reset endpoint still works but
// trigger_probe=true is silently ignored.
func (h *Handler) SetProbeSubmitter(s func(credentialID int, rawModel, tenantID, parentReqID string)) {
	h.probeSubmitter = s
}

// SetAutoHealOneShot (2026-08-23, hzx-2 audit) wires the bg.CredentialAutoHealWorker.OneShot
// method into the focused reset-state endpoint so a successful reset kicks
// off self-heal probes immediately. Optional — when nil the endpoint skips
// the immediate self-heal submission.
func (h *Handler) SetAutoHealOneShot(f func(ctx context.Context, credentialID int) int) {
	h.autoHealOneShot = f
}

// SetSettingsStore (settings-management, 2026-06-20) injects the
// DB-backed settings backend so /api/admin/settings/* endpoints
// can read/write settings_kv / tenant_settings_kv.
func (h *Handler) SetSettingsStore(s *settings.StoreDB) {
	h.settingsStore = s
}

// SetFeedbackAnalyzer wires the daily feedback analyzer for tuning endpoints.
func (h *Handler) SetFeedbackAnalyzer(a interface {
	AnalyzeOnce(ctx context.Context) error
}) {
	h.feedbackAnalyzer = a
}

// SetMemoraServices wires the Memora client and sink so the admin UI
// can display connectivity status and sink statistics.
func (h *Handler) SetMemoraServices(client interface {
	Disabled() bool
	Ping(ctx context.Context) error
	BaseURL() string
	AddMessage(ctx context.Context, userID string, messages []memory.Message, info map[string]any) error
	Search(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error)
	SmartSearch(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error)
}, sink interface {
	Stats() memory.Stats
	Pause()
	Resume()
}) {
	h.memoraClient = client
	h.memoraSink = sink
}

// SetSecurityEventSink wires the security event sink so the admin UI can
// display its counters (enqueued / dropped / processed / errored).
//
// The security event sink is best-effort by design: a full queue drops
// events instead of blocking the request path. Those drops must be
// **visible** — an invisible drop is indistinguishable from "no threats
// happened".
func (h *Handler) SetSecurityEventSink(sink interface {
	Stats() securityevent.Stats
}) {
	h.securityEventSink = sink
}

// SetSecurityPatternSync wires the M2-3 cross-instance pattern sync so the
// admin UI can display its counters.
//
// The sync is best-effort by design: when the shared domain is unreachable
// the previous snapshot is kept. That must be **visible** — an invisible
// failure reads exactly like "no other instance has new patterns".
func (h *Handler) SetSecurityPatternSync(syncer interface {
	Stats() securitypattern.SyncStats
}, cache interface {
	Stats() securitypattern.CacheStats
}) {
	h.securityPatternSync = syncer
	h.securityPatternCache = cache
}

func (h *Handler) fpSlotsDefaultLimit() int {
	if h.fpSlots == nil {
		return 5
	}
	return h.fpSlots.DefaultLimit()
}

func (h *Handler) SetIPBlocklist(svc *ipblocklist.Service) {
	h.ipBlocklist = svc
}

// SetSensitiveWordEngine (2026-07-18) wires the sensitive word AC engine
// for the /api/admin/sensitive-words/* endpoints. Pass nil to disable.
func (h *Handler) SetSensitiveWordEngine(engine *sensitive.SensitiveWordEngine) {
	h.sensitiveWordEngine = engine
}

// SetSanitizePatternDetector wires the SmartSaniGuard YAML detector for admin reload.
func (h *Handler) SetSanitizePatternDetector(detector *sanitize.PatternDetector) {
	h.sanitizePatternDetector = detector
}

// SetSanitizeRuleManager wires managed policy administration; nil keeps routes available as 503.
func (h *Handler) SetSanitizeRuleManager(manager *sanitizerules.Manager) {
	h.sanitizeRuleManager = manager
}

func (h *Handler) admin(fn http.HandlerFunc) http.HandlerFunc {
	return AdminMiddleware(fn, h.db, h.secret)
}

// superAdmin wraps the handler with auth + super_admin role enforcement.
// tenant_admin gets 403 Forbidden.
func (h *Handler) superAdmin(fn http.HandlerFunc) http.HandlerFunc {
	return SuperAdminMiddleware(fn, h.db, h.secret)
}

// subscriptionPlanTenantAdmin wraps the subscription-plan handler with the
// dual-role middleware: super_admin / admin_key keep full access; tenant_admin
// gets read-only access to the plan catalog (2026-12-08).
func (h *Handler) subscriptionPlanTenantAdmin(fn http.HandlerFunc) http.HandlerFunc {
	return SubscriptionPlanTenantAdminMiddleware(fn, h.db, h.secret)
}

// formatAnomalyTenantAdmin wraps the format-anomalies handler with the
// new dual-role middleware: super_admin (and admin_key) keep full
// access; tenant_admin gets read-only access via RLS policy isolation.
// Sub-routes that mutate rows (POST /{id}/resolve) are additionally
// gated inside the subrouter. (批 157, 2026-10-16)
func (h *Handler) formatAnomalyTenantAdmin(fn http.HandlerFunc) http.HandlerFunc {
	return FormatAnomalyTenantAdminMiddleware(fn, h.db, h.secret)
}

// modelCatalogRead wraps the model-catalog page's read endpoints
// (/api/catalog, /api/tags, /api/routing/featured GET) with
// modelCatalogReadGate: three roles read, only super writes
// (2026-11-27 非管理员菜单重构轮第二轮).
func (h *Handler) modelCatalogRead(fn http.HandlerFunc) http.HandlerFunc {
	return modelCatalogReadGate(fn, h.db, h.secret)
}

// modelIntegrityTenantAdmin wraps the model-integrity handler with the
// same dual-role middleware as format-anomalies. (批 157, 2026-10-16)
func (h *Handler) modelIntegrityTenantAdmin(fn http.HandlerFunc) http.HandlerFunc {
	return ModelIntegrityTenantAdminMiddleware(fn, h.db, h.secret)
}

// providerConsole wraps the provider console tree with
// ProviderConsoleMiddleware: super_admin keeps full access, and a
// default-tenant tenant_admin gets read-only access plus credential API
// key rotation (2026-09-04). Everything else is unchanged.
func (h *Handler) providerConsole(fn http.HandlerFunc) http.HandlerFunc {
	return ProviderConsoleMiddleware(fn, h.db, h.secret)
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	h.registerSanitizeRuleRoutes(mux)
	// Public routes (no Bearer admin key)
	mux.HandleFunc("/api/auth/token", h.handleLogin)
	mux.HandleFunc("/api/auth/logout", h.handleLogout)
	// 登录图形验证码签发（2026-10-10）。公开端点 —— 它必须能在未登录时取到，
	// 否则「登录失败 N 次后才要验证码」的路径就自相矛盾了（用户拿不到验证码，
	// 也就永远无法登录）。
	mux.HandleFunc("/api/auth/captcha", h.handleCaptcha)
	mux.HandleFunc("/api/system/version", h.handleSystemVersion)    // Public endpoint for frontend version display
	mux.HandleFunc("/api/system/client-error", h.handleClientError) // Frontend error reporting (public, rate-limited)
	// JWT-authenticated routes (JWT or admin key)
	mux.Handle("/v1/keys/apply", h.admin(h.handleV1KeysApply))
	h.registerRequestMetricsV2Routes(mux)
	admin := h.admin
	// JWT-authenticated routes (JWT or admin key)
	mux.HandleFunc("/api/auth/me", admin(h.handleAuthMe))
	// Single sign-on ticket for a sibling service (FreeLLM API, …). The
	// gateway owns the identity, so it mints a short-lived, audience-scoped
	// JWT the peer verifies with the shared identity secret.
	mux.HandleFunc("/api/auth/app-token", admin(h.handleAppToken))
	// Browser landing for a sibling service: same ticket, then a 302 to the
	// peer's /sso endpoint. The peer's address is resolved at request time
	// from the deployment's site domain (never hardcoded in the front end),
	// so one build serves every deployment.
	mux.HandleFunc("/api/auth/app-entry", admin(h.handleAppEntry))
	mux.HandleFunc("/api/auth/change-password", admin(h.handleChangePassword))
	mux.HandleFunc("/api/users", admin(h.handleUsers))

	// 用户级端点（2026-11-26 数据权限审计轮实施）
	// 普通用户可访问自己的数据，admin 可看本租户/全平台
	mux.HandleFunc("/api/sessions/my", admin(h.handleMySessions))
	mux.HandleFunc("/api/usage/my", admin(h.handleMyUsage))
	// 用户综合信息只读自查（2026-12-02 用户综合信息轮）：钱包 + 模型策略 +
	// 用量摘要 + 组织归属，本人一行；无写路径（配置变更走 /users 管理面）。
	mux.HandleFunc("/api/my/profile", admin(h.handleMyProfile))

	mux.HandleFunc("/api/admin/audit-logs", h.superAdmin(h.handleListAuditLogs))
	mux.HandleFunc("/api/admin/format-anomaly-summary", h.superAdmin(h.handleFormatAnomalySummary))
	// P1-4：ASM 影子对账报表转发（internal/shadow report；ASM_INTERNAL_ENDPOINT 未配 ⇒ 503）。
	mux.HandleFunc("/api/admin/shadow-reconciliation", h.superAdmin(h.handleShadowReconciliation))
	// 扩展点台账（P2-2）：静态裁决表 + 运行期计数合并的一行一机制视图。
	// ★ superAdmin：这是内部运维视图（暴露「哪些扩展点活着、哪些是死的」）。
	mux.HandleFunc("/api/admin/extension-points", h.superAdmin(h.handleExtensionPoints))
	mux.HandleFunc("/api/admin/format-anomalies", h.formatAnomalyTenantAdmin(h.handleFormatAnomalies))
	mux.HandleFunc("/api/admin/format-anomalies/", h.formatAnomalyTenantAdmin(h.handleFormatAnomalySubrouter))
	// reqprobe (2026-09-21): 请求侧异常（参数被拒/模式不匹配）列表、
	// 徽标计数与批量解决；存储与部署模式无关（Full=Redis / lite=内存）。
	mux.HandleFunc("/api/admin/request-anomalies", h.superAdmin(h.handleRequestAnomalies))
	mux.HandleFunc("/api/admin/request-anomalies/", h.superAdmin(h.handleRequestAnomalySubrouter))
	// 2026-07-28: model integrity detection (model_mismatch,
	// finish_refusal, finish_truncation, empty_response, repeated_content,
	// fingerprint_drift). See domains/streaming/integrity/ and
	// admin/model_integrity.go for the read/write surface.
	mux.HandleFunc("/api/admin/model-integrity", h.modelIntegrityTenantAdmin(h.handleModelIntegrity))
	mux.HandleFunc("/api/admin/model-integrity/", h.modelIntegrityTenantAdmin(h.handleModelIntegrity))
	// 2026-12-23 权限层级：租户路由改用 admin 认证包装 + handleTenants 内部
	// 角色闸（super/admin_key 全权；tenant_admin 仅本租户只读详情 + 本级钱包/
	// 周期额度；其余 403）。原先 h.superAdmin 会在中间件层直接拒掉 tenant_admin。
	mux.HandleFunc("/api/admin/tenants", admin(h.handleTenants))
	mux.HandleFunc("/api/admin/tenants/", admin(h.handleTenants))
	mux.HandleFunc("/api/admin/tenants/v2/{code}/stats", h.superAdmin(h.handleTenantStatsV2))
	// 三级配额制（2026-11-27）：组织管理 API（列表/CRUD/钱包/成员）。
	// 2026-12-23 权限层级：组织操作仅 tenant_admin（+ super_admin）；org_admin
	// 只读本组织。角色闸在 handleOrgs 内（AdminMiddleware 只做认证）。
	mux.HandleFunc("/api/admin/orgs", admin(h.handleOrgs))
	mux.HandleFunc("/api/admin/orgs/", admin(h.handleOrgs))
	// 三级配额制第四级（2026-11-28 L144 轮）：application（Key）级模型
	// allowlist 读写（allowed_models_json 死列激活，super_admin）。
	mux.HandleFunc("/api/admin/applications/", h.superAdmin(h.handleApplicationAllowedModels))
	mux.HandleFunc("/api/admin/mobile-node/descriptor", h.superAdmin(h.handleMobileNodeDescriptor))
	mux.HandleFunc("/api/users/", admin(h.handleUsers))
	mux.HandleFunc("/api/routing/resolve", admin(h.handleRoutingResolve))
	mux.HandleFunc("/api/routing/overview", admin(h.handleRoutingOverview))
	mux.HandleFunc("/api/routing/recent-model-failures", admin(h.handleRoutingRecentModelFailures))
	// 2026-07-24: routing-v2 resolve 页"候选设置"写入端点（仅 super_admin）。
	// 仅允许改 credential_model_bindings 的 manual_priority / routing_tier /
	// weight / priority 四个排序相关字段；状态/熔断/可用性等硬规则必须走原有监控路径。
	mux.HandleFunc("/api/routing/candidate-binding/", h.superAdmin(h.handleRoutingCandidateBindingUpdate))
	mux.HandleFunc("/api/routing/candidate-bindings/reorder", h.superAdmin(h.handleRoutingCandidateBindingReorder))
	// 2026-12-21（余额归一化路由）：可解释余额队列（只读，按优先级分组）。
	mux.HandleFunc("/api/routing/balance-queue", admin(h.handleRoutingBalanceQueue))
	// 2026-12-21（访问套餐与统一计价）：租户访问套餐管理 API（super_admin）。
	mux.HandleFunc("/api/admin/access-packages", h.superAdmin(h.handleAccessPackages))
	mux.HandleFunc("/api/admin/access-packages/", h.superAdmin(h.handleAccessPackageSubrouter))
	// 2026-07-24: emergency repair endpoint for routing-v2 resolve page.
	// Supports: force_enable, force_disable, clear_circuit, reset_errors.
	// Only super_admin can access. All actions are audited.
	mux.HandleFunc("/api/routing/emergency-repair", h.superAdmin(h.handleEmergencyRepair))

	// 2026-08-23 (hzx-2 audit): focused credential state reset. Body
	// {reason, raw_model?, trigger_probe?}; runs the same DB + in-memory
	// + URSM v2 chain as emergency-repair force_enable, with optional
	// immediate self-check probe. super_admin only.
	mux.HandleFunc("POST /api/routing/credentials/{id}/reset-state", h.superAdmin(h.handleResetCredentialState))

	// NOTE: /api/credentials/monitor-summary is registered later in
	// RegisterMonitorRoutes (line ~460) via NewCredentialMonitorHandlers.
	// Do NOT register it here to avoid mux.HandleFunc panic.
	// Controlled body resolver: service JWT only; intentionally bypasses the
	// human admin middleware and never exposes the /api/logs surface.
	mux.HandleFunc("/api/admin/bodies/{body_ref...}", h.handleControlledBody)
	mux.HandleFunc("/api/admin/compression/stats", admin(h.handleCompressionStats))
	mux.HandleFunc("/api/admin/compression/sessions", admin(h.handleCompressionSessions))

	// 2026-08-17 OPTIMIZATION: bodyFetchCache 命中率/淘汰数可观测端点。
	// 运维用来判断 cold path 是否被 cache 缓解（命中率应 > 50%）。
	mux.HandleFunc("/api/admin/logs/body-cache-stats", admin(h.handleBodyFetchCacheStats))
	mux.HandleFunc("/api/admin/data-lifecycle/stats", admin(h.handleDataLifecycleStats))
	mux.HandleFunc("/api/admin/data-lifecycle/cleanup/preview", admin(h.handleDataLifecycleCleanupPreview))
	mux.HandleFunc("/api/admin/data-lifecycle/metrics", admin(h.handleDataLifecycleMetrics))
	// Partition management endpoints (2026-06-28)
	mux.HandleFunc("/api/admin/data-lifecycle/partitions", admin(h.handleDataLifecyclePartitions))
	mux.HandleFunc("/api/admin/data-lifecycle/partitions/archive", h.superAdmin(h.handleDataLifecycleArchivePartition))
	mux.HandleFunc("/api/admin/data-lifecycle/partitions/archive-batch", h.superAdmin(h.handleDataLifecycleArchiveBatch))
	// Hot table to partition migration endpoints (2026-07-10)
	// 2026-07-13: /promote 统一走异步分发，保留 /promote-async 以便兼容
	mux.HandleFunc("/api/admin/data-lifecycle/hot/promote", h.superAdmin(h.handleDataLifecyclePromoteHotAsync))
	mux.HandleFunc("/api/admin/data-lifecycle/hot/promote-async", h.superAdmin(h.handleDataLifecyclePromoteHotAsync))
	mux.HandleFunc("/api/admin/data-lifecycle/hot/jobs", h.superAdmin(h.handleDataLifecycleHotJobs))
	mux.HandleFunc("/api/admin/data-lifecycle/hot/job/", h.superAdmin(h.handleDataLifecycleHotJob)) // /job/{id}
	mux.HandleFunc("/api/admin/data-lifecycle/hot/job", h.superAdmin(h.handleDataLifecycleHotJob))  // /job/{id}/cancel 等
	mux.HandleFunc("/api/admin/data-lifecycle/hot/cron/stats", h.superAdmin(h.handleDataLifecycleHotCronStats))
	// Drop partition — async dispatch (2026-07-13: both /drop and /drop-async dispatch to job registry)
	mux.HandleFunc("/api/admin/data-lifecycle/partitions/drop", h.superAdmin(h.handleDataLifecycleDropPartitionAsync))
	mux.HandleFunc("/api/admin/data-lifecycle/partitions/drop-async", h.superAdmin(h.handleDataLifecycleDropPartitionAsync))
	// Generic async job query endpoints (2026-07-13)
	mux.HandleFunc("/api/admin/data-lifecycle/jobs", admin(h.handleLifecycleJobs))
	mux.HandleFunc("/api/admin/data-lifecycle/jobs/", admin(h.handleLifecycleJobByID))
	// Storage overview endpoints (2026-07-01)
	mux.HandleFunc("/api/admin/data-lifecycle/storage", admin(h.handleDataLifecycleStorage))
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables", admin(h.handleDataLifecycleTableSizes))
	// Per-table maintenance (2026-07-08): VACUUM / VACUUM FULL / REINDEX
	// superAdmin 限定：操作有锁表风险，仅平台运维可执行
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables/vacuum", h.superAdmin(h.handleDataLifecycleTableVacuum))
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables/vacuum-full", h.superAdmin(h.handleDataLifecycleTableVacuumFull))
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables/reindex", h.superAdmin(h.handleDataLifecycleTableReindex))
	// Async per-table maintenance (2026-07-13): VACUUM / VACUUM FULL / REINDEX
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables/vacuum-async", h.superAdmin(h.handleDataLifecycleTableVacuum))
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables/vacuum-full-async", h.superAdmin(h.handleDataLifecycleTableVacuumFull))
	mux.HandleFunc("/api/admin/data-lifecycle/storage/tables/reindex-async", h.superAdmin(h.handleDataLifecycleTableReindex))
	// Blob management endpoints (2026-07-01)
	mux.HandleFunc("/api/admin/data-lifecycle/blobs/top", admin(h.handleDataLifecycleBlobTop))
	mux.HandleFunc("/api/admin/data-lifecycle/blobs/cleanup/preview", admin(h.handleDataLifecycleBlobCleanupPreview))
	mux.HandleFunc("/api/admin/data-lifecycle/blobs/cleanup/execute", h.superAdmin(h.handleDataLifecycleBlobCleanupExecute))
	// 数据初始化（2026-11-16）：各类数据的统计 + 重置。
	// ★ 三个端点全部 superAdmin —— 能删掉全部用户/租户/凭据的动作不给 tenant_admin。
	// ★ 客户端只传「类别 key」；类别 → 表清单的映射写死在 admin/data_lifecycle_data_init.go。
	mux.HandleFunc("/api/admin/data-lifecycle/data-init/catalog", h.superAdmin(h.handleDataInitCatalog))
	mux.HandleFunc("/api/admin/data-lifecycle/data-init/preview", h.superAdmin(h.handleDataInitPreview))
	mux.HandleFunc("/api/admin/data-lifecycle/data-init/execute", h.superAdmin(h.handleDataInitExecute))
	// Attachment filesystem management endpoints (2026-07-01)
	mux.HandleFunc("/api/admin/attachments/filesystem/stats", admin(h.handleAttachmentFilesystemStats))
	mux.HandleFunc("/api/admin/attachments/filesystem/cleanup", h.superAdmin(h.handleAttachmentFilesystemCleanup))

	// 2026-07-02: 补齐附件 DB 元数据管理路由（方法已实现，路由此前缺失）
	mux.HandleFunc("/api/admin/attachments", admin(h.handleDataLifecycleAttachments))
	mux.HandleFunc("/api/admin/attachments/stats", admin(h.handleDataLifecycleAttachmentStats))
	mux.HandleFunc("/api/admin/attachments/policy", admin(h.handleDataLifecycleAttachmentPolicy))
	mux.HandleFunc("/api/admin/attachments/cleanup/preview", admin(h.handleDataLifecycleAttachmentCleanupPreview))
	mux.HandleFunc("/api/admin/attachments/cleanup/execute", h.superAdmin(h.handleDataLifecycleAttachmentCleanupExecute))
	mux.HandleFunc("/api/admin/attachments/", admin(h.handleDataLifecycleAttachmentItem))

	// 2026-07-03: live request stream SSE feed. Rides the cookie
	// JWT auth path (admin middleware) — no custom token shim, no
	// query-string bearer leakage. nil hub means the endpoint is
	// not registered.
	if h.liveStreamHub != nil {
		mux.HandleFunc("/api/admin/live-stream", admin(h.liveStreamHub.HandleLiveStream))
		mux.HandleFunc("/api/admin/live-stream/stats", admin(h.handleLiveStreamStats))
		// TEMPORARY DEBUG: snapshot_refresh validation (added 2026-07-26, TODO: remove when no longer needed)
		mux.HandleFunc("/api/admin/live-stream/trigger-snapshot", admin(h.liveStreamHub.HandleTriggerSnapshot))
	}

	// 2026-12-12: 请求成本分析端点
	mux.HandleFunc("/api/admin/request-cost-analysis", h.superAdmin(h.HandleRequestCostAnalysis))

	// 2026-08-18: 会话优化 v4（T4）连接注册表只读投影 + 请求 action
	// 时间线 REST 回退（liveactions Redis LIST 有界扫描，(request_id,seq)
	// 去重）。仅元数据/计数，不暴露请求正文或凭据（§13.5 安全约束）。
	// Registry 未装配时 list/get 返回 503（SetConnectionRegistry 门控）。
	mux.HandleFunc("/api/admin/connection-registry", admin(h.handleConnectionRegistryList))
	mux.HandleFunc("/api/admin/connection-registry/{request_id}", admin(h.handleConnectionRegistryGet))
	mux.HandleFunc("/api/admin/requests/{id}/actions", admin(h.handleRequestActions))
	// 2026-08-23: 节点恢复时间线（node_probe_runs → SPA NodeRecoveryEvent）。
	mux.HandleFunc("/api/admin/node-health/{credential_id}/timeline", admin(h.handleNodeHealthTimeline))

	// 2026-07-13: read-only route-incident diagnosis API (Phase 1).
	// Super-admin only. nil handler means the diagnose entry is
	// hidden on the swim lane and the SSE incident_update envelope
	// is suppressed.
	if h.routeIncidentHandler != nil {
		h.routeIncidentHandler.RegisterRoutes(mux, h.superAdmin)
	}

	// 2026-08-15: 供应商成本对账端点（super_admin only，账单导入 + diff
	// 查询）。nil（对账开关关闭）时不注册。
	if h.providerCostReconciliationHandler != nil {
		h.providerCostReconciliationHandler.RegisterRoutes(mux, h.superAdmin)
	}

	// 2026-07-17: 请求链路追踪查看端点 (super_admin only, 仅子路径 /trace 与 /ai-prompt).
	if h.requestTraceHandler != nil {
		h.requestTraceHandler.RegisterRoutes(mux, h.superAdmin)
	}

	// 2026-07-05: 泳道初始化数据接口（从_request_logs查询最近N小时的请求）
	mux.HandleFunc("/api/admin/dashboard/swim-lane-init", admin(h.HandleSwimLaneInit))

	// 2026-07-07: 首页会话统计概览接口
	mux.HandleFunc("/api/admin/dashboard/session-overview", admin(h.handleDashboardSessionOverviewAudited))

	// 2026-07-10: Dashboard API v2 - 6个新接口
	mux.HandleFunc("/api/admin/dashboard/session-trend", admin(h.handleDashboardSessionTrend))
	mux.HandleFunc("/api/admin/dashboard/v2/session-overview", admin(h.dashboardSessionV2(metrics.SessionDashboardOverview)))
	mux.HandleFunc("/api/admin/dashboard/v2/session-trend", admin(h.dashboardSessionV2(metrics.SessionDashboardTrend)))
	mux.HandleFunc("/api/admin/dashboard/v2/session-health", admin(h.dashboardSessionV2(metrics.SessionDashboardHealth)))
	mux.HandleFunc("/api/admin/dashboard/v2/session-active", admin(h.dashboardSessionV2(metrics.SessionDashboardActive)))
	mux.HandleFunc("/api/admin/dashboard/session-health", admin(h.handleDashboardSessionHealth))
	mux.HandleFunc("/api/admin/dashboard/session-active", admin(h.handleDashboardSessionActive))
	mux.HandleFunc("/api/admin/dashboard/module-stats", admin(h.handleDashboardModuleStats))
	mux.HandleFunc("/api/admin/dashboard/errors", admin(h.handleDashboardErrors))
	mux.HandleFunc("/api/admin/dashboard/performance", admin(h.handleDashboardPerformance))
	mux.HandleFunc("/api/admin/dashboard/board", admin(h.handleDashboardBoard))
	mux.HandleFunc("/api/admin/dashboard/v2/board", admin(h.handleDashboardBoardV2))
	mux.HandleFunc("/api/admin/dashboard/v2/board/error-drill", admin(h.handleDashboardBoardErrorDrillV2))
	// 2026-11-20: 分析详情端点 —— 为运营看板详情分析系统提供后端支持
	// 支持4个维度: model/provider/client/tenant
	// 权限: superAdmin / admin_key (与 /dashboard/board 保持一致)
	mux.HandleFunc("/api/admin/analytics/{dimension}/{identifier}", admin(h.handleAnalyticsDetail))
	mux.HandleFunc("/api/admin/analytics/v2/{dimension}/{identifier}", admin(h.handleAnalyticsDetailV2))
	mux.HandleFunc("/api/admin/stats", admin(h.handleStats))
	mux.HandleFunc("/api/admin/stats/", admin(h.handleStats))
	mux.HandleFunc(requestStatsV2Path+"/summary", admin(h.handleRequestStatsV2))
	mux.HandleFunc(requestStatsV2Path+"/trend", admin(h.handleRequestStatsV2))
	mux.HandleFunc(requestStatsV2Path+"/breakdown", admin(h.handleRequestStatsV2))
	mux.HandleFunc(requestStatsV2Path+"/errors", admin(h.handleRequestStatsV2))
	// 2026-10-16: 实时拓扑首页左栏「供应商当天请求/token 统计」只读投影。
	// 与 /api/admin/stats/* 同源（stats_usage_daily），租户隔离走 statsTenantScope；
	// 聚合表未迁移时返回 200 + degraded 信络而不是零行。
	mux.HandleFunc("/api/admin/topology/providers-today", admin(h.handleTopologyProvidersToday))
	// 2026-10-18: 实时拓扑网关大方块「在用插件」清单（builtin 治理插件 +
	// external 插件进程状态）。装配缺失返回 200 + degraded 而不是零清单。
	mux.HandleFunc("/api/admin/topology/plugins", admin(h.handleTopologyPlugins))
	// 2026-10-28（live 拓扑·选路层轮）：供应商 kind 两列投影（判定内部直连
	// kind='local'）。走 admin 权限而非 /api/providers 的 providerConsole ——
	// /live 任意租户管理员可进，辅助信息不该要求更高权限。DB 不可用 →
	// 200 + degraded（与 plugins 同契约，前端渲染「未测量」）。
	mux.HandleFunc("/api/admin/topology/provider-kinds", admin(h.handleTopologyProviderKinds))
	// 2026-10-28（live 页当天汇总轮）：模型当天聚合（stats_usage_daily 的
	// provider_model 维度在 canonical_id 上再聚合）。同表同口径，不引入第二套真值。
	mux.HandleFunc("/api/admin/topology/models-today", admin(h.handleTopologyModelsToday))
	// 2026-10-29（live 页单一统计轮）：客户端区间聚合 —— 客户端维度没有日桶
	// （usage_facts 不携带客户端身份列），恒直查 request_logs；day 模式以 rollup
	// 水位封顶对齐 providers/models 组的日桶滞后（同面板三组对得上账）。
	mux.HandleFunc("/api/admin/topology/clients-today", admin(h.handleTopologyClientsToday))
	// 2026-09-25: 对账报表（供应商/内部双视角区间汇总 + xlsx 双 sheet 导出
	// + 单日手动重跑）。superAdmin——数据含全租户内部计费。
	mux.HandleFunc("/api/admin/report-rollup/", h.superAdmin(h.handleReportRollup))
	mux.HandleFunc("/api/admin/report-rollup/v2/{section}", h.superAdmin(h.handleReportRollupV2))
	// ★★ 2026-11-04 12h 审计轮（D-1）：dashboard/operational 是平台级聚合，
	//   三条子查询**都不按调用方租户隔离**：
	//   · model_discovery_runs —— 硬编码 tenant_id = 'default'（别的租户）；
	//   · credential_health_checks —— **完全没有 WHERE**（全租户合计）；
	//   · self_check_runs —— 只按时间，**无 tenant 条件**。
	//   ⇒ 而注册曾是 admin(...) 档 ⇒ **tenant_admin 够得着** ⇒
	//   ⇒ 租户管理员能看到别家租户的 discovery 状态与全租户合计。
	//   ⇒ 与同族的 ops/overview（上一行）**同一处置**：降到 superAdmin。
	//   ★ 前端早已只对 super_admin 可见（web-mobile/src/api/dashboardBoard.ts
	//   的文件头 + DashboardOpsView.vue 的 operationalVisible）⇒
	//   ⇒ 降到 superAdmin **不改变任何合法用户的可见性**，只堵住
	//     「绕过前端直接调端点」的调用方。
	mux.HandleFunc("/api/admin/dashboard/operational", h.superAdmin(h.handleDashboardOperational))
	mux.HandleFunc("/api/admin/dashboard/board/error-drill", admin(h.handleDashboardBoardErrorDrill))
	// superAdmin：重写全租户的分钟聚合存量（探测排除的历史回填）。
	mux.HandleFunc("/api/admin/dashboard/rollup/rebuild", h.superAdmin(h.handleDashboardRollupRebuild))
	// 批 158e (2026-10-17): ops/overview is a 12-way platform aggregate
	// over gateway_instances / licenses / fault_events / upgrade_logs /
	// download_events / offline_activation_requests / runtime_metrics —
	// tables without tenant_id columns. Downgraded to superAdmin so
	// tenant_admin cannot reach the endpoint (admin(...) previously
	// accepted any admin role including tenant_admin).
	mux.HandleFunc("/api/admin/ops/overview", h.superAdmin(h.handleOpsOverview))
	mux.HandleFunc("/api/admin/security/ip-blocklist", h.superAdmin(h.handleIPBlocklistCollection))
	mux.HandleFunc("/api/admin/security/ip-blocklist/reload", h.superAdmin(h.handleIPBlocklistReload))
	mux.HandleFunc("/api/admin/security/ip-blocklist/", h.superAdmin(h.handleIPBlocklistItem))

	// 2026-07-18: 敏感词管理端点 (reload / status / match)
	// 引擎未注入时隐藏这些端点（nil-safe）。
	if h.sensitiveWordEngine != nil {
		swH := NewSensitiveWordsHandler(h.sensitiveWordEngine)
		swH.SetPatternDetector(h.sanitizePatternDetector)
		swH.RegisterRoutes(mux, h.admin)
	}

	// 2026-10-15（r1033）：流量数据地平线告示（前一代 v1-data-horizon 已退役）。
	//
	// 判据基于 session_turns 新鲜度 × hub 流量信号（admin/data_horizon.go），
	// 彻底不再读 v1 停写门。因判据要查 DB，中央 JSON 出口不再挂告示头
	// （旧版设置读取足够便宜才挂中央），头只在本端点自身携带。
	mux.HandleFunc("/api/admin/data-horizon", admin(h.handleDataHorizon))

	// 2026-07-07: P2会话分析 - 客户端/任务维度分析
	mux.HandleFunc("/api/admin/session-analytics/clients", admin(h.handleClientAnalyticsList))
	mux.HandleFunc("/api/admin/session-analytics/clients/", admin(h.handleClientAnalyticsDetail))
	mux.HandleFunc("/api/admin/session-analytics/tasks", admin(h.handleTaskAnalyticsList))
	mux.HandleFunc("/api/admin/session-analytics/tasks/", admin(h.handleTaskAnalyticsDetail))

	// ★ 2026-11-23（12h 修订审计轮）：W2-Q2 团队层级管理端点接线。
	//
	// ★ 为什么此前是「孤儿」：`domains/team`（仓储）与迁移 055~058 已在 main，
	//   `maas/team_budget_gate.go` 也已入库，但**没有任何代码 import domains/team**
	//   ⇒ 整条团队链是「已交付未接线」：表建了、门写了、API 一个都没有。
	// ★ 现在接上：registerTeamRoutes 之前从未被调用 ⇒ 端点全部 404。
	//
	// ★ 权限档位：admin(...)（任意 admin 档，含 tenant_admin）——
	//   团队是**租户内**资源，tenant_admin 管理自己租户的团队是合理诉求；
	//   租户隔离由 handler 内的 owner_id 校验 + teams 表的
	//   (tenant_id, name) 唯一约束承担（见 domains/team 与迁移 055）。
	//   ★ 注意这与「跨租户聚合」类端点（ops/overview、dashboard/operational）
	//   降到 superAdmin 的理由**不同**——那些是不按租户隔离的聚合，
	//   而团队表本身带 tenant_id 且每次查询都按 owner 过滤。
	h.registerTeamRoutes(mux)

	// 2026-07-07: P2会话分析 - 用户画像（三层隔离：super_admin/tenant_admin/user）
	mux.HandleFunc("/api/admin/session-analytics/users", admin(h.handleUserAnalyticsList))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/users", admin(h.handleUserProfilesV2))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/users/usage-matrix", admin(h.handleUserProfilesV2))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/users/{owner}", admin(h.handleUserProfileDetailV2))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/users/{owner}/projects", admin(h.handleUserProfileDetailV2))
	mux.HandleFunc("/api/admin/session-analytics/v2/model-ranking", admin(h.handleSessionRequestRankingV2))
	mux.HandleFunc("/api/admin/session-analytics/v2/provider-ranking", admin(h.handleSessionRequestRankingV2))
	mux.HandleFunc("/api/admin/session-analytics/v2/agent-ranking", admin(h.handleSessionRequestRankingV2))
	mux.HandleFunc("/api/admin/session-analytics/v2/task-ranking", admin(h.handleSessionRequestRankingV2))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/user-ranking", admin(h.sessionPeopleV2("ranking")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/user-ranking/{owner}", admin(h.sessionPeopleV2("detail")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/user-ranking/{owner}/projects", admin(h.sessionPeopleV2("projects")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/user-ranking/{owner}/projects/{project}/tasks", admin(h.sessionPeopleV2("tasks")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/user-ranking/{owner}/models", admin(h.sessionPeopleV2("models")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/user-ranking/{owner}/api-keys", admin(h.sessionPeopleV2("api_keys")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/clients", admin(h.sessionDimensionV2("clients")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/clients/{id}", admin(h.sessionDimensionV2("clients")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/tasks", admin(h.sessionDimensionV2("tasks")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/tasks/{id}", admin(h.sessionDimensionV2("tasks")))
	mux.HandleFunc("GET /api/admin/session-analytics/v2/overview", admin(h.sessionPeopleV2("overview")))
	// 2026-11-20 数字出处轮：员工×模型用量矩阵（一行 = owner×model）。
	// 精确路径注册在 /users/ 前缀路由之前 —— 列表页展开行与「分模型看每个
	// 员工」的数据源；成本/模型名表达式与 /users/{owner}/models 逐字一致。
	mux.HandleFunc("/api/admin/session-analytics/users/usage-matrix", admin(h.handleUserUsageMatrix))
	mux.HandleFunc("/api/admin/session-analytics/users/", admin(h.handleUserAnalyticsDetail))

	// 2026-09-30 统计 UI 优化轮：/users 页面用户级用量统计
	// （api_key_owner_user 维度；不依赖缺失的 session_owners 视图，
	//   详见 admin/user_usage_stats.go 头注）。注意精确路径必须在
	// /api/admin/users/ 前缀路由之前注册。
	mux.HandleFunc("/api/admin/users/usage-summary", admin(h.handleUserUsageSummary))
	mux.HandleFunc("/api/admin/users/v2/usage-summary", admin(h.handleUserUsageSummaryV2))
	mux.HandleFunc("/api/admin/users/v2/{id}/stats", admin(h.handleUserStatsV2))
	mux.HandleFunc("/api/admin/users/", admin(h.handleUserStatsDispatcher))

	// 2026-11-26 W4.3: 渠道商/客户视角API（S2渠道商门户）
	// 权限模型：channel 用户验证归属链（user→channel→customer），super_admin 放行。
	// 中间件用 admin()（任意认证身份），handler 内部检查 IsChannelUser/IsSuperAdmin。
	mux.HandleFunc("GET /api/channels/{id}/customers", admin(h.listChannelCustomers))
	mux.HandleFunc("GET /api/channels/{id}/stats", admin(h.getChannelStats))
	mux.HandleFunc("GET /api/channels/{id}/customers/{customer_id}/stats", admin(h.getChannelCustomerStats))
	mux.HandleFunc("GET /api/channels/{id}/customers/{customer_id}/sessions", admin(h.listChannelCustomerSessions))

	// 2026-07-02: 存储配置管理（附件目录/保留策略/水位/自动清理）
	mux.HandleFunc("/api/admin/storage/config", h.superAdmin(h.handleStorageConfig))
	mux.HandleFunc("/api/admin/storage/config/test-path", h.superAdmin(h.handleStorageTestPath))
	// 2026-07-02: 存储目录迁移进度查询（GET，供前端轮询迁进度）
	mux.HandleFunc("/api/admin/storage/migration-state", admin(h.handleMigrationState))

	// 2026-07-02: 日志文件统一管理（轮转配置热加载/文件列表/归档/删除）
	mux.HandleFunc("/api/admin/logs/config", h.superAdmin(h.handleLogConfig))
	mux.HandleFunc("/api/admin/logs/files", admin(h.handleLogFiles))
	mux.HandleFunc("/api/admin/logs/stats", admin(h.handleLogStats))
	mux.HandleFunc("/api/admin/logs/archive", h.superAdmin(h.handleLogArchive))
	mux.HandleFunc("/api/admin/logs/cleanup", h.superAdmin(h.handleLogCleanup))
	mux.HandleFunc("/api/admin/logs/archive/list", admin(h.handleLogArchiveList))

	// settings-management (Q1: B, Q2: A, Q3: B): 4 platform + 4 tenant endpoints.
	// Tenant endpoints require super_admin (enforced inside the handler).
	h.registerSettingsRoutes(mux)

	// 2026-11-20 时区设置轮：系统时区读/便捷写
	//（GET/PUT /api/admin/system-timezone，前端启动读取用于显示与日切对齐）。
	h.registerTimezoneRoutes(mux)

	// 2026-11-20 基础设置轮：系统级公共配置聚合面
	//（GET /api/admin/basic-config，分组键清单 + 只读基础设施实况）。
	h.registerBasicConfigRoutes(mux)

	// 2026-12-03：环境变量展示（GET /api/admin/env-vars，只读、脱敏）。
	h.registerEnvVarsRoutes(mux)

	// 2026-12-03：认证配置管理（GET/PUT /api/admin/auth-config，测试、切换）。
	h.registerAuthConfigRoutes(mux)

	// 2026-12-03：统一系统设置管理（配置查询、验证、文件系统浏览）。
	h.registerSystemSettingsRoutes(mux)

	// 2026-12-04：统一系统配置视图（时区、环境变量、认证配置聚合展示）。
	h.registerSystemConfigUnifiedRoutes(mux)

	// 2026-07-06: session state management endpoints.
	mux.HandleFunc("/api/admin/sessions", admin(h.handleListSessions))
	mux.HandleFunc("/api/admin/sessions/", admin(h.handleSessionSubrouter))

	// 2026-08-06: session management endpoints (project/task/tag dimensions)
	// These new endpoints complement the existing session list/detail APIs
	// with enhanced filtering by project_id, task_id, user_tags, and full-text search.
	mux.HandleFunc("/api/sessions/list", admin(h.HandleSessionManagementList))
	mux.HandleFunc("/api/sessions/detail/", admin(h.HandleSessionManagementDetail))
	mux.HandleFunc("/api/sessions/update/", admin(h.HandleSessionManagementUpdate))
	mux.HandleFunc("/api/sessions/task-flow/", admin(h.HandleTaskFlow))
	mux.HandleFunc("/api/sessions/project-costs/", admin(h.HandleProjectCosts))

	// Session title management endpoints (2026-12-02, Migration 1013)
	// Generate LLM-based titles for sessions to improve UX and searchability.
	// All endpoints require authentication and enforce tenant isolation.
	//
	// Routes handled:
	//   POST   /api/sessions/{session_id}/title/regenerate
	//   PUT    /api/sessions/{session_id}/title/update
	//   GET    /api/sessions/{session_id}/title
	//
	// Implementation: Uses HandleSessionTitleRouter to dispatch requests
	// based on path suffix, since Go's http.ServeMux doesn't support path parameters.
	// This route is registered last among /api/sessions/ routes to allow more
	// specific routes (like /api/sessions/list) to match first.
	mux.HandleFunc("/api/sessions/", admin(h.HandleSessionTitleRouter))

	// 2026-07-10: 数据库降级和备份恢复端点
	if h.dbMonitor != nil {
		mux.HandleFunc("/api/admin/db-status", admin(h.handleDBStatus))
	}
	if h.fileReader != nil {
		mux.HandleFunc("/api/admin/backups", admin(h.handleListBackups))
		mux.HandleFunc("/api/admin/backups/{filename}", admin(h.handleGetBackupFile))
		mux.HandleFunc("/api/admin/backups/{filename}/validate", admin(h.handleValidateBackupFile))
	}
	if h.recovery != nil {
		mux.HandleFunc("/api/admin/backups/{filename}/recover", h.superAdmin(h.handleRecoverBackupFile))
		mux.HandleFunc("/api/admin/backups/recover-all", h.superAdmin(h.handleRecoverAllBackups))
		mux.HandleFunc("/api/admin/recovery-tasks/{task_id}", admin(h.handleGetRecoveryTask))
	}
	if h.degradation != nil {
		mux.HandleFunc("/api/admin/data-lifecycle/degradation/control", h.superAdmin(h.handleDegradationControl))
		mux.HandleFunc("/api/admin/data-lifecycle/degradation/status", admin(h.handleDegradationStatus))
		mux.HandleFunc("/api/admin/data-lifecycle/degradation/recover", h.superAdmin(h.handleDegradationRecovery))
		mux.HandleFunc("/api/admin/data-lifecycle/degradation/tasks/{task_id}", admin(h.handleDegradationRecoveryTask))
	}

	// Module management — enterprise feature module listing, toggling, and
	// integration configuration (Feishu bot, webhook, etc.).
	h.registerModuleRoutes(mux)

	// 2026-06-27 Session audit & approval queue endpoints (sessionaudit domain).
	// All require JWT/admin-key auth (h.admin wrap). Approve/Reject endpoints
	// additionally enforce tenant_id comparison in handler (cross-tenant 403).
	mux.HandleFunc("/api/admin/session-audit", admin(h.handleSessionAuditList))
	mux.HandleFunc("/api/admin/session-audit/", admin(h.handleSessionAuditGet))
	mux.HandleFunc("/api/admin/session-audit/stats", admin(h.handleSessionAuditStats))
	mux.HandleFunc("/api/admin/session-audit/export", admin(h.handleSessionAuditExport))
	mux.HandleFunc("/api/admin/session-approvals", admin(h.handleApprovalList))
	mux.HandleFunc("/api/admin/session-approvals/", admin(h.handleApprovalSubrouter))

	// 2026-07-09 Session Inspector stats endpoint (session_inspector module).
	// Platform-level aggregate stats: active/idle/closed counts, average health score, recycled today.
	mux.HandleFunc("/api/admin/sessions/inspector-stats", admin(h.HandleSessionInspectorStats))

	// B3 PR2 (2026-08-17): admin 节点操作审计独立查询面，替换
	// /api/admin/requests/{id}/transitions 中 audit 行查询部分
	// （transition_type='state' 的伪 request_id 行）。请求生命周期事件
	// 已迁入 requestjourney，由 /api/admin/request-journeys/ Detail 覆盖。
	mux.HandleFunc("/api/admin/audit/node-operations", admin(h.handleAuditNodeOperations))
	mux.HandleFunc("/api/admin/sessions/online", admin(h.handleSessionsOnline))
	mux.HandleFunc("/api/admin/sessions/{id}/timeline", admin(h.handleSessionTimeline))
	// 2026-08-15 V3.3-OBS (OBS-BE6): 会话轮次-子请求树（仅元数据，分页）。
	// 主请求按 ts 排序派生 turn_number，子请求经 parent_request_id 关联，
	// request_type 优先 510 迁移列、缺失回退 origin_actor（X-Gw-Source-Actor 落库）。
	mux.HandleFunc("/api/admin/sessions/{id}/turns", admin(h.handleSessionTurnsListRouted))

	// Public polling endpoint (no auth) — clients poll this to learn whether
	// their pending approval was approved/rejected/timeout. Cross-tenant
	// protection via optional X-Tenant-ID header (see handler docstring).
	mux.HandleFunc("/v1/approvals/", h.handleApprovalStatus)

	// Identity pool (Layer 0 cap) — admin can inspect live stats and
	// update the global max-identities setting. superAdmin-only because
	// raising the cap affects upstream rate-limit exposure.
	mux.HandleFunc("/api/admin/identity-pool/stats", h.superAdmin(h.getIdentityPoolStats))
	mux.HandleFunc("/api/admin/identity-pool/max", h.superAdmin(h.setIdentityPoolMax))
	mux.HandleFunc("/api/routing/model-tree", admin(h.handleRoutingModelTree))
	mux.HandleFunc("/api/routing/policy", h.superAdmin(h.handleRoutingPolicy))
	// 「模型与目录」页读面（2026-11-27 非管理员菜单重构轮第二轮）：
	// GET 三角色放行（super/ta/user），featured PATCH 仍在闸内 method 拦下
	// （仅 super 可写）；handler 侧 RequireSuperAdminForWrite 双保险。
	mux.HandleFunc("/api/routing/featured", h.modelCatalogRead(h.handleRoutingFeatured))
	mux.HandleFunc("/api/routing/available-models", admin(h.handleRoutingAvailableModels))
	mux.HandleFunc("/api/routing/available-models/raw", admin(h.handleRoutingAvailableModelsRaw))
	mux.HandleFunc("/api/routing/decisions", admin(h.handleRoutingDecisions))
	mux.HandleFunc("/api/routing/health", admin(h.handleRoutingHealth))
	mux.HandleFunc("/api/routing/audit", h.superAdmin(h.handleRoutingAudit))
	mux.HandleFunc("/api/routing/probe", h.superAdmin(h.handleRoutingProbe))
	mux.HandleFunc("/api/routing/manual-priority", h.superAdmin(h.handleRoutingManualPriority))
	mux.HandleFunc("/api/routing/score-details", admin(h.handleRoutingScoreDetails))
	// Audit 2026-09-14 R28 #13: scoring-weights is a DISPLAY-ONLY knob — it
	// feeds the /api/routing/resolve and /api/routing/score-details preview
	// endpoints only, never the live routing hot path (which reads
	// executors.DefaultLoadScoreWeights). GET/PATCH responses carry
	// "display_only":true + "note" to disclose this to API consumers.
	mux.HandleFunc("/api/routing/scoring-weights", h.superAdmin(h.handleRoutingScoringWeights))
	mux.HandleFunc("/api/routing/featured-models", admin(h.handleRoutingFeaturedModelsDynamic))
	mux.HandleFunc("/api/telemetry/decision-log", admin(h.handleTelemetryDecisionLog))
	mux.HandleFunc("/api/telemetry/request-log", admin(h.handleTelemetryRequestLog))
	mux.HandleFunc("/api/telemetry/batch", admin(h.handleTelemetryBatch))
	// 2026-09-04: 供应商列表/详情树改挂 providerConsole —— super_admin 行为
	// 不变；default 租户 tenant_admin 获得只读 + 凭据 API Key 轮换。
	// seed-from-catalog 与 /credentials/ 强制恢复仍为 super_admin 专属。
	mux.HandleFunc("/api/credentials/", h.admin(h.handleUnifiedCredentialSecrets))
	mux.HandleFunc("/api/providers", h.providerConsole(h.handleProvidersRoot))
	mux.HandleFunc("/api/providers/", h.providerConsole(h.handleProviders))
	mux.HandleFunc("/api/providers/seed-from-catalog", h.superAdmin(h.handleSeedFromCatalog))
	mux.HandleFunc("/api/providers/credentials/", h.superAdmin(h.handleForceRecover))

	// 2026-08-14 V3.2 (BE-A2): 节点操作 API — 同步测试 + 启用/禁用切换。
	// handleNodeTestNow / handleNodeToggle 内部已调 RequireSuperAdminForWrite，
	// 此处直接注册、不外加 super_admin wrapper（避免双层鉴权）。
	// 路径中的 {id} 由 Go 1.22+ ServeMux 解析，handler 用 r.PathValue("id")。
	mux.HandleFunc("/api/admin/providers/{id}/test-now", h.handleNodeTestNow)
	mux.HandleFunc("/api/admin/providers/{id}/enable", h.handleNodeToggle)

	// 2026-12-01 本地推理服务自动感知轮（L267）：
	//   scan    —— 只读：探本机可达的候选端点，报出「认出了什么 / 为什么没认出来」；
	//   register—— 写：把认出来的服务幂等注册成 kind='local' 供应商并触发模型发现；
	//   start   —— 写：拉起可机器化启动的运行时（当前只有 ollama）。
	// ★ 读写分级：scan 用 admin（JWT 或 admin key），register/start 用 superAdmin
	//   （注册与拉起会改平台状态）。
	mux.HandleFunc("GET /api/admin/local-services", h.admin(h.handleLocalServicesScan))
	mux.HandleFunc("POST /api/admin/local-services/register", h.superAdmin(h.handleLocalServicesRegister))
	mux.HandleFunc("POST /api/admin/local-services/start", h.superAdmin(h.handleLocalServicesStart))
	mux.HandleFunc("/api/admin/credentials/{id}/session-ping", h.superAdmin(h.handleCredentialSessionPing))

	// 2026-06-23 Phase 2 (P1) + Phase 3 (P2): candidate_failure_logs query
	// endpoints + alert ring view from the CandidateFailureMonitor.
	// JWT-auth required (same as /api/routing/*).
	if h.cfHandlers == nil {
		h.cfHandlers = &candidateFailureHandlers{db: h.db}
	}
	if h.vceHandlers == nil {
		h.vceHandlers = &vendorCredentialErrorHandlers{db: h.db}
	}
	if h.errorsTrendHandlers == nil {
		h.errorsTrendHandlers = &errorsTrendHandlers{db: h.db}
	}
	mux.HandleFunc("/api/errors/trend", admin(h.errorsTrendHandlers.getErrorsTrend))
	mux.HandleFunc("/api/candidate-failures", admin(h.cfHandlers.listCandidateFailures))
	mux.HandleFunc("/api/candidate-failures/stats", admin(h.cfHandlers.getCandidateFailureStats))
	mux.HandleFunc("/api/candidate-failures/credential/{id}", admin(h.cfHandlers.getCandidateFailuresByCredential))
	mux.HandleFunc("/api/candidate-failures/alerts", admin(h.cfHandlers.listRecentAlerts))
	mux.HandleFunc("/api/vendors/credentials/{id}/error-detail", admin(h.vceHandlers.getVendorCredentialErrorDetail))
	mux.HandleFunc("/api/keys", admin(h.handleKeysRoot))
	mux.HandleFunc("/api/keys/", admin(h.handleKeys))
	// W4.2 能力绑 Key（前端）：可售卖会话能力词表枚举（只读，供 Key 表单渲染
	// 勾选项）。与 /api/admin/capabilities（功能开关位）、/api/v2/capabilities
	// （平台成熟度）词表不相交，见 admin/capability_catalog.go 头注。
	mux.HandleFunc("/api/capabilities", admin(h.handleCapabilityCatalog))
	// W4.3 渠道商门户（前端）：渠道商 CRUD（持久化到 public.resellers；
	// 迁移件 sql/migrations/startup/999e_resellers_table.sql 已于 2026-12-02
	// 补进投递通道 scripts/apply-db-revision-sequence.sh ⇒ 部署与新装都会建表）
	mux.HandleFunc("/api/resellers", admin(h.handleResellers))
	mux.HandleFunc("/api/resellers/", admin(h.handleResellerDetail))
	mux.HandleFunc("/api/key-applications", admin(h.handleKeyApplicationsList))
	mux.HandleFunc("/api/key-applications/", admin(h.handleKeyApplications))
	mux.HandleFunc("/api/models", admin(h.handleModelsRoot))
	mux.HandleFunc("/api/models/", admin(h.handleModels))
	mux.HandleFunc("/api/models/name-mapping", admin(h.handleModelNameMapping))
	mux.HandleFunc("/api/models/name-mapping/", admin(h.handleModelNameMapping))
	mux.HandleFunc("/api/client-configs/audit", admin(h.handleClientConfigAudit))
	mux.HandleFunc("/api/client-configs/featured", admin(h.handleClientConfigFeatured))
	mux.HandleFunc("/api/usage", admin(h.handleUsageSummary))
	mux.HandleFunc("/api/usage/", admin(h.handleUsage))
	mux.HandleFunc(usageV2Path+"/summary", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/by-model", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/by-provider", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/hot-keys", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/keys/{api_key_id}", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/keys/{api_key_id}/models", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/keys/{api_key_id}/trend", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/providers/export", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/providers/{provider_id}", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/providers/{provider_id}/trend", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/providers/{provider_id}/models", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/providers/{provider_id}/daily-models", admin(h.handleRequestStatsV2))
	mux.HandleFunc(usageV2Path+"/providers/{provider_id}/export", admin(h.handleRequestStatsV2))
	// T1.4 用量成本增强端点 (2026-07-06)
	mux.HandleFunc("/api/admin/usage/", h.admin(h.HandleUsageAdmin))
	mux.HandleFunc("/api/admin/usage/v2/trend-series", h.admin(h.handleUsageTrendV2))
	mux.HandleFunc("/api/admin/usage/v2/trend-models", h.admin(h.handleUsageTrendV2))
	mux.HandleFunc("/api/admin/usage/v2/top-rankings", h.admin(h.handleUsageTrendV2))
	mux.HandleFunc("/api/admin/usage/v2/period-compare", h.admin(h.handleUsagePeriodCompareV2))
	mux.HandleFunc("/api/admin/usage/v2/cost-trend", h.admin(h.handleUsageEconomicsV2))
	mux.HandleFunc("/api/admin/usage/v2/cache-economics", h.admin(h.handleUsageEconomicsV2))
	mux.HandleFunc("/api/admin/usage/request-reconciliation", h.admin(h.handleRequestReconciliation))
	mux.HandleFunc("/api/admin/usage/v2/request-reconciliation", h.admin(h.handleRequestReconciliationV2))
	mux.HandleFunc("/api/admin/provider-cost-reconciliation/invoices", h.superAdmin(h.handleProviderInvoices))
	mux.HandleFunc("/api/admin/provider-cost-reconciliation/rates", h.superAdmin(h.handleSupplierContractRates))
	mux.HandleFunc("/api/logs", admin(h.handleLogsRoot))
	mux.HandleFunc("/api/logs/", admin(h.handleLogs))
	// T4 审计（2026-10-01 起）：top-problems 报表端点。
	//
	// ★ 为什么以前打不开：handler（admin/top_problems.go）与它的单测**都在**，
	//   但**路由从未注册** ⇒ 请求落到 "/api/logs/" 子树，被按 {id} 解析 ⇒
	//   404 "request log not found"。⇒ 单测是绿的（它**直接调 handler**，
	//   绕过了路由表）⇒ 「组件齐全 ≠ 链路能跑」的又一条实例。
	// ★ 放在这里而不是别处：Go 的 ServeMux 里 "/api/logs/top-problems"
	//   （精确路径）比 "/api/logs/"（子树）**更具体** ⇒ 精确匹配优先，
	//   不会被子树抢走。
	mux.HandleFunc("/api/logs/top-problems", admin(h.handleTopProblems))
	// 2026-08-25: unified request detail (memory/file → _request_logs → session_turns)
	mux.HandleFunc("/api/admin/request-detail/", admin(h.handleUnifiedRequestDetail))
	// 2026-08-09: 跨会话轮次列表端点（复用 session_turns 表）
	mux.HandleFunc("/api/admin/turns", admin(h.handleTurnsList))
	// 2026-08-10: 会话分组轮次列表端点（最外层会话 + 内层轮次，分层展示）
	mux.HandleFunc("/api/admin/turns/sessions", admin(h.handleTurnsSessions))
	// 2026-08-10: 轮次列表页各筛选维度的热门可选值（供前端 filterable 下拉）
	mux.HandleFunc("/api/admin/turns/sessions/filter-options", admin(h.handleTurnsFilterOptions))
	// 2026-07-01 (migration 325): attachment file download.
	// GET /api/attachments/{path...} streams an attachment file from the
	// configured storage dir. Admin-authenticated so attachments are not
	// publicly accessible. The handler is nil-safe (returns 503 when
	// attachment storage was not configured at startup).
	mux.HandleFunc("/api/attachments/", admin(h.handleAttachmentsDownload))
	mux.HandleFunc("/api/catalog", h.modelCatalogRead(h.handleCatalogRoot))
	mux.HandleFunc("/api/catalog/", h.modelCatalogRead(h.handleCatalog))
	mux.HandleFunc("/api/tags", h.modelCatalogRead(h.handleTags))
	mux.HandleFunc("/api/system/background-tasks", h.admin(h.handleSystemTasks))
	// /api/system/version is registered as public route above
	mux.HandleFunc("/api/system/memora-status", h.admin(h.handleMemoraStatus))
	mux.HandleFunc("/api/system/memora-ping", h.admin(h.handleMemoraPing))
	mux.HandleFunc("/api/system/memora-sink", h.admin(h.handleMemoraSinkControl))
	mux.HandleFunc("/api/system/memora-query/", h.admin(h.handleMemoraQuery))
	mux.HandleFunc("/api/system/memora-sessions", h.admin(h.handleMemoraSessions))
	mux.HandleFunc("/api/system/memora-context/", h.admin(h.handleMemoraContext))
	mux.HandleFunc("/api/system/session-messages/", h.admin(h.handleSessionMessages))
	mux.HandleFunc("/api/system/session-context/", h.admin(h.handleSessionContextRoutes))
	mux.HandleFunc("/api/system/no-topic-session/", h.admin(h.handleNoTopicSessionRoutes))
	mux.HandleFunc("/api/admin/session-crosstalk", h.admin(h.handleSessionCrosstalkCheck))
	mux.HandleFunc("/api/tasks/", admin(h.handleTasks))
	mux.HandleFunc("/api/free-pool/status", h.admin(h.handleFreePoolStatus))
	// ── 免费资源自动发现 (2026-09-09, 084 迁移) ──
	mux.HandleFunc("GET /api/free-discovery/templates", h.admin(h.handleFreeDiscoveryTemplates))
	mux.HandleFunc("POST /api/free-discovery/templates", h.admin(h.handleFreeDiscoveryTemplates))
	mux.HandleFunc("GET /api/free-discovery/templates/presets", h.admin(h.handleFreeDiscoveryPresets))
	mux.HandleFunc("POST /api/free-discovery/templates/import-orbi", h.admin(h.handleFreeDiscoveryImportOrbi))
	mux.HandleFunc("GET /api/free-discovery/templates/{id}", h.admin(h.handleFreeDiscoveryTemplateByID))
	mux.HandleFunc("PUT /api/free-discovery/templates/{id}", h.admin(h.handleFreeDiscoveryTemplateByID))
	mux.HandleFunc("PATCH /api/free-discovery/templates/{id}", h.admin(h.handleFreeDiscoveryTemplateByID))
	mux.HandleFunc("DELETE /api/free-discovery/templates/{id}", h.admin(h.handleFreeDiscoveryTemplateByID))
	mux.HandleFunc("POST /api/free-discovery/scan", h.admin(h.handleFreeDiscoveryScan))
	mux.HandleFunc("GET /api/free-discovery/tasks", h.admin(h.handleFreeDiscoveryTasks))
	mux.HandleFunc("GET /api/free-discovery/tasks/{id}", h.admin(h.handleFreeDiscoveryTask))
	mux.HandleFunc("GET /api/free-discovery/tasks/{id}/results", h.admin(h.handleFreeDiscoveryTaskResults))
	// superAdmin(而非 admin): scheduler 全局单例,last_error 携带其他租户
	// 模板的上游地址/响应片段/env 变量名(2026-09-14 审计轮 D-P3-3)。
	mux.HandleFunc("GET /api/free-discovery/scan-scheduler/status", h.superAdmin(h.handleFreeDiscoveryScanSchedulerStatus))
	mux.HandleFunc("POST /api/free-discovery/import", h.admin(h.handleFreeDiscoveryImport))
	mux.HandleFunc("/api/free-pool/register", h.superAdmin(h.handleFreePoolRegister))
	mux.HandleFunc("/api/free-pool/models", h.admin(h.handleFreePoolModels))
	mux.HandleFunc("/api/free-pool/catalog", h.admin(h.handleFreePoolCatalog))
	mux.HandleFunc("/api/free-pool/available", h.admin(h.handleFreePoolAvailable))
	mux.HandleFunc("/api/free-pool/register-all", h.superAdmin(h.handleFreePoolRegisterAll))
	mux.HandleFunc("/api/free-pool/import-env", h.superAdmin(h.handleFreePoolImportEnv))
	mux.HandleFunc("/api/free-pool/bootstrap", h.superAdmin(h.handleFreePoolBootstrap))
	mux.HandleFunc("/api/free-pool/bridge-oauth", h.superAdmin(h.handleFreePoolBridgeOAuth))
	mux.HandleFunc("/api/free-pool/discover", h.superAdmin(h.handleFreePoolDiscover))
	mux.HandleFunc("/api/free-pool/bulk-register", h.superAdmin(h.handleFreePoolBulkRegister))
	mux.HandleFunc("/api/free-pool/methods", h.admin(h.handleFreePoolMethods))
	mux.HandleFunc("/api/free-pool/discovery-status", h.admin(h.handleFreePoolDiscoveryStatus))
	mux.HandleFunc("/api/free-pool/signup-hub", h.admin(h.handleFreePoolSignupHub))
	mux.HandleFunc("/api/free-pool/temp-email", h.superAdmin(h.handleFreePoolTempEmail))
	mux.HandleFunc("/api/free-pool/temp-email/poll", h.superAdmin(h.handleFreePoolTempEmailPoll))
	mux.HandleFunc("/api/free-pool/probe", h.superAdmin(h.handleFreePoolProbe))
	mux.HandleFunc("/api/free-pool/quick-entry", h.superAdmin(h.handleFreePoolQuickEntry))
	mux.HandleFunc("/api/free-pool/keys", h.superAdmin(h.handleFreePoolKeysRouter))
	mux.HandleFunc("/api/free-pool/keys/", h.superAdmin(h.handleFreePoolKeysSubRouter))

	// 2026-08-29 代理管理（出口基础设施，仅 superAdmin）
	// R28-S-2: lite(sqlite) 会话读面——lite 模式此前只写不读。
	mux.HandleFunc("/api/lite/sessions", h.admin(h.handleLiteSessions))
	mux.HandleFunc("/api/proxy/status", h.superAdmin(h.handleProxyStatus))
	mux.HandleFunc("/api/proxy/subscriptions", h.superAdmin(h.handleProxySubscriptionsRoot))
	mux.HandleFunc("/api/proxy/subscriptions/", h.superAdmin(h.handleProxySubscriptions))
	mux.HandleFunc("/api/proxy/nodes", h.superAdmin(h.handleProxyNodesRoot))
	mux.HandleFunc("/api/proxy/nodes/", h.superAdmin(h.handleProxyNodes))
	mux.HandleFunc("/api/proxy/health-check-all", h.superAdmin(h.handleProxyHealthCheckAll))
	mux.HandleFunc("/api/proxy/swap", h.superAdmin(h.handleProxySwap))
	mux.HandleFunc("/api/proxy/policy", h.superAdmin(h.handleProxyPolicy))
	// 审计修复 R5：trailing-slash 路径返回 405 而不是让 net/http 默认 404，
	// 防止浏览器/代理在自动重定向时吞掉错误。
	mux.HandleFunc("/api/proxy/policy/", h.superAdmin(h.handleProxyPolicySlash))
	mux.HandleFunc("/api/proxy/regions", h.superAdmin(h.handleProxyRegions))
	if h.freePoolSSE != nil {
		mux.HandleFunc("/api/free-pool/stream", h.admin(h.freePoolSSE.HandleStream))
	}
	mux.HandleFunc("/api/pricing/", admin(h.handlePricing))
	mux.HandleFunc("/api/config/default-limits", admin(h.handleDefaultLimits))

	// Track C C7 (2026-06-18): pending response admin API.
	// Three endpoints, all under the standard admin auth wrap.
	// The /stats path is a peer of the list endpoint, registered
	// BEFORE the catch-all /api/admin/pending-responses/ to
	// avoid the slash-suffix path swallowing the literal "stats".
	mux.HandleFunc("/api/admin/pending-responses/stats", admin(h.handlePendingStats))
	mux.HandleFunc("/api/admin/pending-responses", admin(h.handlePendingList))
	mux.HandleFunc("/api/admin/pending-responses/", admin(h.handlePendingSubrouter))

	// Peak concurrency + auto-tune endpoints (Phase 2).
	if h.db != nil {
		peakH := NewPeakHandlers(h.db)
		peakH.RegisterPeakRoutes(mux, h.superAdmin)

		// v2.0 auto-route admin endpoints (Phase 3).
		autoH := NewAutoRouteHandlers(h.db)
		if h.autoIndexRefresher != nil {
			autoH.SetIndexRefresher(h.autoIndexRefresher)
		}
		if h.feedbackAnalyzer != nil {
			autoH.SetFeedbackAnalyzer(h.feedbackAnalyzer)
		}
		autoH.RegisterAutoRouteRoutes(mux, h.superAdmin)

		// P2.1+ Human annotation Web workflow (2026-09-06).
		// admin middleware: allows any authenticated user to annotate samples.
		// Annotation routes are registered here to keep them with other auto-route endpoints.
		mux.HandleFunc("/api/admin/annotations/samples", admin(h.handleAnnotationSamples))
		// First-turn workbench (2026-09-14): one row per session's turn_no=1
		// request with its auto-route decision + annotation summary.
		mux.HandleFunc("/api/admin/annotations/first-turn-samples", admin(h.handleAnnotationFirstTurnSamples))
		mux.HandleFunc("/api/admin/annotations/stats", admin(h.handleAnnotationStats))
		mux.HandleFunc("/api/admin/annotations/batch", admin(h.handleBatchAnnotate))
		mux.HandleFunc("/api/admin/annotations/", admin(h.handleDeleteAnnotation)) // DELETE /annotations/{request_id}
		mux.HandleFunc("/api/admin/annotations", admin(h.handleCreateAnnotation))  // POST /annotations

		// taskprofile (2026-09-18): 任务类型档案 + 逐请求人工修正反馈闭环。
		// Consolidates task taxonomy + model-tier data in one plugin-style
		// module; corrections feed routingopt.PostClassify (human ×2 weight).
		// Same admin middleware tier as the P2.1 annotation endpoints.
		// R43 (2026-09-18): attach the classification-feedback recorder HERE —
		// admin POST/import is the only production write path into the
		// corrections store; without it the Prometheus classification feedback
		// counters stay at zero (routingopt side is read-only).
		taskProfileHandlers := taskprofile.NewHandlers(h.db)
		taskProfileHandlers.SetRecorder(autoroute.NewClassificationFeedbackAggregator())
		// R45（R43 §五#3 落地）: 四个变更端点（corrections create/import、
		// reload、apply-tier-config）的审计留痕。taskprofile 定义 AuditEvent
		// + SetAuditHook 避免反向依赖 admin；本侧注入 sink：结构化 slog
		// （journald/日志管道可检索），actor 从 admin 鉴权上下文提取。
		// hook 在 taskprofile 内已 panic 隔离，这里保持非阻塞。
		// R46 F5: sink 抽为命名函数 taskProfileAuditSink——行为可测
		// （actor 提取此前零测试执行）。
		taskProfileHandlers.SetAuditHook(taskProfileAuditSink)
		taskProfileHandlers.RegisterTaskProfileRoutes(mux, admin)

		// P2.2 Track C (2026-09-07): routing-opt admin API — stats / accuracy /
		// parameters / metrics. DB-only: aggregates routing_feedback_log +
		// routing_optimization_state through h.db (no in-memory optimizer
		// dependency); nil pool → 503. Same admin middleware as annotations.
		// metrics (2026-09-16): 5 分钟聚合表只读投影（R30 P3 遗留债——
		// 该表首个生产读者），支持 hours/task_type/provider 过滤。
		mux.HandleFunc("/api/admin/routing-opt/stats", admin(h.handleRoutingOptStats))
		mux.HandleFunc("/api/admin/routing-opt/accuracy", admin(h.handleRoutingOptAccuracy))
		mux.HandleFunc("/api/admin/routing-opt/parameters", admin(h.handleRoutingOptParameters))
		mux.HandleFunc("/api/admin/routing-opt/metrics", admin(h.handleRoutingOptMetrics))

		// Phase 2a analytics (matrix / flow / model-task-index / decision-replay).
		// superAdmin only: these expose cross-tenant credential/model routing
		// internals and auto-route tuner metrics; tenant_admin must not see them.
		analyticsH := NewAnalyticsHandlers(h.db)
		analyticsH.RegisterAnalyticsRoutes(mux, h.superAdmin)

		// Phase 1 work type config CRUD.
		wtH := NewWorkTypeHandlers(h.db)
		wtH.RegisterWorkTypeRoutes(mux, h.superAdmin)

		// 2026-08-20: 项目归属 admin 端点（POST sync-from-acc / GET list）。
		// 与 work_type 一样的 superAdmin 保护：同步动作会写 project_dim，
		// 列表会泄漏租户项目清单。
		pH := NewProjectHandlers(h.db)
		pH.RegisterProjectAdminRoutes(mux, h.superAdmin)

		// Credential monitor (2026-06-22): sliding window + manual promote/demote.
		// Redis is optional: monitor-summary works from DB alone; sliding window
		// degrades to _request_logs fallback when Redis is unavailable.
		// 2026-07-04: 改用 h.admin 中间件，允许 tenant_admin 访问凭据监控页面
		var rc *redis.Client
		if h.redisClient != nil {
			if r, ok := h.redisClient.(*redis.Client); ok {
				rc = r
			}
		}
		monitorH := NewCredentialMonitorHandlers(h, nil, rc)
		monitorH.RegisterMonitorRoutes(mux, h.admin)

		// Credential state management (2026-06-30): manual probe + live state query.
		// Routes are guarded by superAdmin (same as monitor routes).
		h.registerStateRoutes(mux)

		// 2026-07-12: 应急诊断接口 — 连续异常时管理员手动恢复
		mux.HandleFunc("/api/admin/diagnostics/credential", h.superAdmin(h.handleCredentialDiagnostic))
		mux.HandleFunc("/api/admin/diagnostics/credential/force-recover", h.superAdmin(h.handleForceRecoverSingle))

		// 2026-07-24: 供应商级路由阻塞诊断 — "凭据正常但路由不到"场景
		mux.HandleFunc("/api/admin/diagnostics/routing-blocked", h.superAdmin(h.handleRoutingBlockedDiagnostic))
		mux.HandleFunc("/api/admin/diagnostics/routing-blocked/fix", h.superAdmin(h.handleRoutingBlockedFix))
		mux.HandleFunc("/api/admin/diagnostics/model-routing", h.superAdmin(h.handleModelRoutingDiagnostic))

		// 2026-08-11: 模型智商（Model IQ）— 标准智商 / 节点智商历史 / 立即测试。
		// catalog/node-latest/history 只读 DB；trigger 调用 modelQualityBackend。
		mux.HandleFunc("/api/admin/model-iq/catalog", h.superAdmin(h.handleModelIQCatalog))
		mux.HandleFunc("/api/admin/model-iq/node-latest", h.superAdmin(h.handleModelIQNodeLatest))
		mux.HandleFunc("/api/admin/model-iq/history", h.superAdmin(h.handleModelIQHistory))
		mux.HandleFunc("/api/admin/model-iq/trigger", h.superAdmin(h.handleModelIQTrigger))

		// 2026-10-29: 模型可信度（防掺水）— 身份判定 / 判定历史 / 立即检测。
		// list/catalog/detail/history 只读 DB；trigger/scan 调用 modelCredibilityBackend。
		mux.HandleFunc("/api/admin/model-credibility/list", h.superAdmin(h.handleModelCredibilityList))
		mux.HandleFunc("/api/admin/model-credibility/catalog", h.superAdmin(h.handleModelCredibilityCatalog))
		mux.HandleFunc("/api/admin/model-credibility/detail", h.superAdmin(h.handleModelCredibilityDetail))
		mux.HandleFunc("/api/admin/model-credibility/history", h.superAdmin(h.handleModelCredibilityHistory))
		mux.HandleFunc("/api/admin/model-credibility/trigger", h.superAdmin(h.handleModelCredibilityTrigger))
		mux.HandleFunc("/api/admin/model-credibility/scan", h.superAdmin(h.handleModelCredibilityScan))

		h.registerMaasRoutes(mux)

		// 2026-11-13（A-17 收口 M1-T3）：市场平台注册表（958）admin 读写面
		// —— A-17 双币制区域/币种裁定权威 + A-5 我方平台排除清单。元数据表，
		// 无价格数字 ⇒ 无「行情价回流」通路（红线锚点见 market_platforms.go 头注释）。
		mux.HandleFunc("GET /api/admin/market/platforms", h.superAdmin(h.handleMarketPlatformsList))
		mux.HandleFunc("PUT /api/admin/market/platforms/{platformId}", h.superAdmin(h.handleMarketPlatformUpdate))
		// M3-T2：价格对比分析页读面（C1/C2/C3 评分行 + 双地板对拍，只读对账）。
		mux.HandleFunc("GET /api/admin/market/compare", h.superAdmin(h.handleMarketCompare))
		// 970：按模型跨平台现价（运营定价参考，对齐 salesdecorate Compare）。
		mux.HandleFunc("GET /api/admin/market/model-platforms", h.superAdmin(h.handleMarketModelPlatforms))

		// 2026-11-26 P0-2：账单支付管理端点（billing system admin API）
		// 财务敏感操作，仅 super_admin 可访问
		mux.HandleFunc("POST /api/admin/bills/{id}/mark-paid", h.superAdmin(h.handleMarkBillPaid))
		mux.HandleFunc("POST /api/admin/bills/{id}/void", h.superAdmin(h.handleVoidBill))
		mux.HandleFunc("POST /api/admin/bills/batch-mark-paid", h.superAdmin(h.handleBatchMarkBillsPaid))
		mux.HandleFunc("GET /api/admin/bills", h.superAdmin(h.handleListBills))
		mux.HandleFunc("GET /api/admin/bills/{id}", h.superAdmin(h.handleGetBillDetails))

		// 2026-11-29 billing 引擎插件化接线包：/api/admin/billing/*（配置/
		// 套餐/配额/增值包管理面，super_admin——财务敏感，与 bills 同级）。
		// 组件装配在 main（SetBillingAdmin）；未装配 ⇒ 各端点 503（存在性
		// 与装配状态分开表达）。迁移 1008 已进部署通道（五点同步）。
		h.registerBillingRoutes(mux)

		// 2026-11-05 W1：报价系统 MVP admin 面（supply/demand/quotes，
		// 角色闸在应用层 —— 自营内部运营表，无 RLS，见 sales 包头注释）。
		h.registerSalesRoutes(mux)
	}

	// 2026-11-05 W1-T2：报价分享的**唯一公开面**（无登录，无条件注册——
	// 未配库时同样走 404，不向匿名调用方区分后端状态）。
	h.registerSalesPublicRoutes(mux)

	// 2026-10-21 R72f：功能能力位端点（**无条件注册** —— 理由见 admin/capabilities.go）
	h.RegisterCapabilityRoutes(mux)

	mux.HandleFunc("GET /api/free-pool/registered", h.modelCatalogRead(h.handleRegisteredFreeModels))
	mux.HandleFunc("POST /api/free-pool/registered/test", h.superAdmin(h.handleRegisteredFreeProbe))
	mux.HandleFunc("GET /api/free-pool/routing-mode", h.modelCatalogRead(h.handleFreeMode))
	mux.HandleFunc("PUT /api/free-pool/routing-mode", h.superAdmin(h.handleFreeMode))
}

func readJSONRequired(r *http.Request, v any) error {
	if r == nil || r.Body == nil {
		return jsonbody.ErrEmptyBody
	}
	return readJSON(r, v)
}

func readJSON(r *http.Request, v any) error {
	if r == nil || r.Body == nil {
		return nil
	}
	// 2026-08-27 P1 fix: Add 2MB size limit to prevent OOM from malicious payloads.
	// This protects all 82 admin endpoints using readJSON.
	const maxAdminBodySize = 2 << 20 // 2 MiB
	limited := http.MaxBytesReader(nil, r.Body, maxAdminBodySize)
	//nolint:errcheck // best-effort close
	defer r.Body.Close()
	raw, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	return jsonbody.DecodeBody(raw, v)
}

func queryInt(r *http.Request, key string, def int) int {
	s := r.URL.Query().Get(key)
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

func queryBool(r *http.Request, key string) bool {
	s := r.URL.Query().Get(key)
	return strings.EqualFold(s, "true") || s == "1"
}

func queryString(r *http.Request, key string) string {
	return r.URL.Query().Get(key)
}

// queryFloat 读一个浮点查询参数；缺失或解析失败时返回 0。
//
// ★ 用它而不是 Atoi：成本分位比例（cost_top_pct）是小数口径，
// 且 0 是「不过滤」的自然默认值（缺失 ⇒ 不过滤 ⇒ 与改动前同行为）。
func queryFloat(r *http.Request, key string) float64 {
	s := strings.TrimSpace(r.URL.Query().Get(key))
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

func queryOptionalBool(r *http.Request, key string) *bool {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return nil
	}
	v := strings.EqualFold(raw, "true") || raw == "1"
	return &v
}

// handleDefaultLimits handles GET and PUT /api/config/default-limits
// It stores the default limits in the database (app_settings table).
func (h *Handler) handleDefaultLimits(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.getDefaultLimits(w, r)
	case http.MethodPut:
		if !IsSuperAdminOrLegacy(r) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin role required to modify default limits", nil)
			return
		}
		h.setDefaultLimits(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// keyDefaultRateLimitRPM/Concurrent/TPM are settings_kv keys backing the
// legacy app_settings table (Q4:C migration). The legacy table was dropped
// from the canonical schema (sql/migrations/startup/022_settings_kv.sql) in
// favor of settings_kv; the admin handler kept a SELECT/INSERT that hit
// 42P01 on every boot, so we now read/write through settings.Global, which
// is hot-reload-aware and matches the runtime path used by the gateway.
const (
	keyDefaultRateLimitRPM        = "default.rate_limit_rpm"
	keyDefaultRateLimitConcurrent = "default.rate_limit_concurrent"
	keyDefaultRateLimitTPM        = "default.rate_limit_tpm"
)

func (h *Handler) getDefaultLimits(w http.ResponseWriter, r *http.Request) {
	_, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	rpm := settings.GetPlatformInt(keyDefaultRateLimitRPM, 60)
	concurrent := settings.GetPlatformInt(keyDefaultRateLimitConcurrent, 20)
	// TPM stays *int in the API contract: nil means "unset / no limit".
	var tpm *int
	if raw, _, err := settings.Global.EffectiveValue(settings.ScopePlatform, keyDefaultRateLimitTPM, ""); err == nil && len(raw) > 0 {
		var v int
		if jerr := json.Unmarshal(raw, &v); jerr == nil {
			tpm = &v
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"rate_limit_rpm":        rpm,
		"rate_limit_concurrent": concurrent,
		"rate_limit_tpm":        tpm,
	})
}

func (h *Handler) setDefaultLimits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RateLimitRPM        *int `json:"rate_limit_rpm"`
		RateLimitConcurrent *int `json:"rate_limit_concurrent"`
		RateLimitTPM        *int `json:"rate_limit_tpm"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}

	if h.settingsStore == nil || settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings store unavailable", nil)
		return
	}

	if req.RateLimitRPM != nil {
		if _, err := h.settingsStore.Set(settings.ScopePlatform, keyDefaultRateLimitRPM, *req.RateLimitRPM); err != nil {
			slog.Error("setDefaultLimits rpm failed", "error", err)
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "failed to save default.rate_limit_rpm", nil)
			return
		}
	}
	if req.RateLimitConcurrent != nil {
		if _, err := h.settingsStore.Set(settings.ScopePlatform, keyDefaultRateLimitConcurrent, *req.RateLimitConcurrent); err != nil {
			slog.Error("setDefaultLimits concurrent failed", "error", err)
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "failed to save default.rate_limit_concurrent", nil)
			return
		}
	}
	if req.RateLimitTPM != nil {
		if _, err := h.settingsStore.Set(settings.ScopePlatform, keyDefaultRateLimitTPM, *req.RateLimitTPM); err != nil {
			slog.Error("setDefaultLimits tpm failed", "error", err)
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "failed to save default.rate_limit_tpm", nil)
			return
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status":                "ok",
		"rate_limit_rpm":        req.RateLimitRPM,
		"rate_limit_concurrent": req.RateLimitConcurrent,
		"rate_limit_tpm":        req.RateLimitTPM,
	})
}

// SetCandidateFailureHandlers (2026-06-23 Phase 3) wires the alert ring
// getter onto the handler. Called by main.go right after starting the
// CandidateFailureMonitor so the /api/candidate-failures/alerts endpoint
// returns live data.
func (h *Handler) SetCandidateFailureHandlers(getter func() []bg.CandidateFailureAlert) {
	if h.cfHandlers == nil {
		h.cfHandlers = &candidateFailureHandlers{db: h.db}
	}
	h.cfHandlers.SetRecentAlerts(getter)
}

// SystemMonitorBackend 是 admin 与 bg/systemmonitor 的对接类型。
//
// 设计依据 (docs/会话优化v2/32 §6.2): handler.go 不直接 import
// bg/systemmonitor，用结构投影 + 适配器（systemMonitorAdapter 在
// cmd/gateway/system_monitor_adapter.go 中实现）隔离依赖。
//
// main.go 在 wire 时构造 *systemMonitorAdapter 传入 SetSystemMonitor。
type SystemMonitorBackend interface {
	Submit(ctx context.Context, task *SystemMonitorTask) (int64, error)
	QueueStats(ctx context.Context) (SystemMonitorQueueStats, error)
	IsFallback() bool
	GetMetricsCollector() interface{} // Returns *systemmonitor.MetricsCollector, but we use interface{} to avoid import cycle
	// RecoveryStats returns the URSM v2 recovery gate snapshot:
	// last error (with timestamp) and last successful reopen (with
	// timestamp + observed key count). Safe on a nil receiver; returns
	// the zero value when no operation has happened yet. Added in
	// audit follow-up #4 to expose the recovery gate observability
	// surface to admin endpoints and Prometheus exporters.
	RecoveryStats() SystemMonitorRecoveryStats
}

// SystemMonitorTask 是 systemmonitor.Task 的最小投影（字段全名相同），
// 让 admin 包不 import systemmonitor。
//
// KEEP: 系统监测 backend 接口 —— 直到 bg/systemmonitor/types.go 拆为独立
// 子包 sysevent 后再考虑去掉 [@monitoring] [review 2026-Q4]
type SystemMonitorTask struct {
	ID           int64
	TaskType     string
	Automaticity string
	Source       string
	CredentialID int64
	ProviderID   int64
	RawModel     string
	ScheduledAt  time.Time
	NextRunAt    time.Time
	MaxAttempts  int
}

// SystemMonitorQueueStats 是 admin 自己定义的快照类型；字段与
// bg/systemmonitor.QueueStats 一致。
type SystemMonitorQueueStats struct {
	QueueSize   int64
	RunningSize int64
	InFallback  bool
}

// SystemMonitorRecoveryStats is the admin-side projection of
// bg/systemmonitor.RecoveryStats. Mirrors recovery.Stats with JSON
// tags so it can be returned directly from the admin endpoint.
type SystemMonitorRecoveryStats struct {
	// LastError is the most recent operation failure (empty on success).
	LastError string `json:"last_error,omitempty"`
	// LastErrorAt is the timestamp of LastError (zero on success).
	LastErrorAt time.Time `json:"last_error_at,omitempty"`
	// LastRecoveryAt is the timestamp of the most recent successful
	// gate reopen (zero when no recovery has happened yet).
	LastRecoveryAt time.Time `json:"last_recovery_at,omitempty"`
	// LastRecoveryKeyCount is the key count observed on the most recent
	// successful reopen.
	LastRecoveryKeyCount int `json:"last_recovery_key_count,omitempty"`
	// ConsecutiveFailures is the monitor's own counter — included
	// here so admin dashboards can render "consecutive failures" +
	// "last error" + "last recovery" in a single round-trip.
	ConsecutiveFailures int `json:"consecutive_failures"`
	// FailThreshold is the configured consecutive-failures threshold
	// before auto-close fires. Useful for "X / Y failures" displays.
	FailThreshold int `json:"fail_threshold"`
}

// ErrSystemMonitorDisabled 由 SetSystemMonitor(nil) 后调用 Submit 触发。
var ErrSystemMonitorDisabled = errors.New("system monitor disabled")

// SetSystemMonitor wires the system-monitoring module so the
// /api/admin/system-monitor/* endpoints can submit tasks and read
// queue state. Safe to call with nil to disable.
func (h *Handler) SetSystemMonitor(sm SystemMonitorBackend) {
	h.systemMonitor = sm
}

// SetSystemMonitorSSE wires the dashboard SSE hub for the system-monitor
// stream. Pass nil to disable.
func (h *Handler) SetSystemMonitorSSE(hub *SystemMonitorSSEHub) {
	h.systemMonitorSSE = hub
}

// SetProbeStreamSSE wires the dashboard SSE hub for the self-check / node-probe
// queue stream (自检 tab). Pass nil to disable.
func (h *Handler) SetProbeStreamSSE(hub *ProbeSSEHub) {
	h.probeStreamHub = hub
}

// SetProbeQueue wires the unified self-check queue (需求 6). Enables the public
// POST/DELETE /api/admin/probe/tasks API so external callers can add/remove
// probe tasks without knowing internal details. Pass nil to disable.
func (h *Handler) SetProbeQueue(q *bg.ProbeQueue) {
	h.probeQueue = q
}

// SetFreePoolSSE wires the dashboard SSE hub for free-pool credential quota
// events (免费资源 tab). Pass nil to disable (the page falls back to polling).
func (h *Handler) SetFreePoolSSE(hub *FreePoolSSEHub) {
	h.freePoolSSE = hub
}

// SetTitleGenerator wires the session title generator so the
// /api/sessions/{id}/title/* endpoints can generate LLM-based titles.
// Pass nil to fall back to simple string truncation (not recommended for production).
//
// Typical wiring from cmd/gateway/main.go:
//
//	llmClient := promptinjection.NewGatewayLLMClient(...)
//	titleGen := session.NewTitleGenerator(llmClient, "claude-haiku-3-5", "concise")
//	adminHandler.SetTitleGenerator(titleGen)
func (h *Handler) SetTitleGenerator(tg *session.TitleGenerator) {
	h.titleGenerator = tg
}
