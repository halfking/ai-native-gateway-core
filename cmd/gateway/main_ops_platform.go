// setupOpsPlatformAPI 装配运维平台 API 面（Phase 1-8：Licensing / Fault Management /
// Auto-update / Center Ops / VibeCoding），并把 Echo 实例挂到 http.ServeMux。
// 语句逐字自搬自 main() 原「── 运维平台 API (Phase 1-8) ──」内联块（P4 main.go split）。
//
// 零结构适配：本段 0 产出变量、0 defer、0 goroutine——段内构造的 e / customerEcho
// 在段外无任何引用（实测：段外 `e` 的命中全是注释里的 "e.g."），故 helper 无返回值；
// gRestrictedMode 是包级 var、currentGatewayVersionProvider 等均为包级函数 ⇒ 无需入参。
//
// All functions here are package-private.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/kaixuan/llm-gateway-go/center"
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/fault"
	"github.com/kaixuan/llm-gateway-go/licensing"
	"github.com/kaixuan/llm-gateway-go/tenantops"
	"github.com/kaixuan/llm-gateway-go/vibecoding"
	"github.com/labstack/echo/v5"
)

// setupOpsPlatformAPI 注册运维平台 API 路由面（Echo 桥接到 mux）。
func setupOpsPlatformAPI(mux *http.ServeMux, dbConn *db.DB, cfg *config.Config) {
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
		// ★★ 2026-12-20（12h 审计轮）：★ 外部告警路由接线（Wave 2 P0-1 的
		// ★ 生产调用点收口）。★ 故障自愈的 notify 动作此前只写日志、从不真正
		// ★ 投递到外部通道（★ SetAlertRouter 无 caller ⇒ ★ 告警路由整条链
		// ★ 在生产上是死代码）⇒ ★ 这里把进程级 router 交给 fault 执行器 ⇒ ★
		// ★ 「notify」动作才能真正到达飞书/企微/钉钉/邮件/webhook。
		// ★ 默认关闭（LLM_GATEWAY_ALERT_ROUTER_ENABLED=false）⇒ ★ 未配置时
		// ★ router.Enabled() 为 false ⇒ ★ 行为与此前逐字节相同、零出网。
		faultActionExecutor.SetAlertRouter(getRuntimeAlertRouter())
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
}
