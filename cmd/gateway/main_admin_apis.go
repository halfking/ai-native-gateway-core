// setupAdminAPIs 装配 Admin API 路由面（wrapAdmin 族、session analytics、meta-tools、
// tool registry）并返回 3 个产出变量 + 1 个返回制 defer 闭包。
// 语句逐字自搬自 main() 原「CHECKPOINT: before middleware chain」与「质量画像 API」
// 分节之间的内联块（P4 第二刀 main.go split）。
//
// 结构适配（2 处形态差异）：
//
//	① defer closeAnalysisSQLDBBounded → 返回制：helper 返回闭包 closeSessionAnalyticsSQLDB、
//	   main() 里 defer closer()（8175 行原 defer 保语义）；
//	② 段内声明的 wrapAdmin / wrapSessionAnalytics / profileUpdater 在段外被大量消费
//	   （56 / 9 / 4 处）⇒ 作返回值承接；adminPool / requestJourneyWrapAdmin 段外零引用
//	   ⇒ 内部化（不返回）。
//
// All functions here are package-private.
package main

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/kaixuan/llm-gateway-go/admin"
	sessionanalytics "github.com/kaixuan/llm-gateway-go/admin/session_analytics"
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/requestjourney"
	"github.com/kaixuan/llm-gateway-go/internal/logging"
	"github.com/kaixuan/llm-gateway-go/internal/quality"
	"github.com/kaixuan/llm-gateway-go/metatools"
)

type adminAPIsResult struct {
	WrapAdmin            func(http.HandlerFunc) http.HandlerFunc
	WrapSessionAnalytics func(http.HandlerFunc) http.HandlerFunc
	ProfileUpdater       *quality.ProfileUpdater
	// closeSessionAnalyticsSQLDB 是返回制 defer 闭包（原 8175 行 defer）。
	// main() 里 defer result.CloseSessionAnalyticsSQLDB()。
	CloseSessionAnalyticsSQLDB func()
}

// setupAdminAPIs 注册 Admin API 路由面并返回产出。
func setupAdminAPIs(
	mux *http.ServeMux,
	dbConn *db.DB,
	cfg *config.Config,
	journeyQueryService *requestjourney.QueryService,
	anomalyReporter *logging.LockFreeAnomalyReporter,
	journalSnapshotStore *dispatch.InMemoryJournalStore,
	toolRegistryAPI *admin.ToolRegistryAPI,
) adminAPIsResult {
	var closeSessionAnalyticsSQLDB func()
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
		// （defer 改返回制：P4 第二刀 setupAdminAPIs 返回闭包、main() 里 defer closer()）
		closeSessionAnalyticsSQLDB = func() { closeAnalysisSQLDBBounded(saSQLDB, analysisSQLDBCloseTimeout) }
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

	return adminAPIsResult{
		WrapAdmin:                  wrapAdmin,
		WrapSessionAnalytics:       wrapSessionAnalytics,
		ProfileUpdater:             profileUpdater,
		CloseSessionAnalyticsSQLDB: closeSessionAnalyticsSQLDB,
	}
}
