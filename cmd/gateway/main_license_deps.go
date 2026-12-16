// License enforcement and core dependency wiring of main(), extracted from
// main.go as part of the P2 main.go split refactor.
//
// The statements in setupLicenseAndCoreDeps are verbatim from the former
// inline "── License enforcement ──" block plus the core DI object farm
// (cm/lim/matrix/resolver/auditSink/upClient/pools/chatHandler). Only two
// structural adaptations were needed, both commented at the site:
//
//  1. The token-refresh daemon's `defer daemonCancel()` used to live in
//     main(), where the daemon lived until process exit. Inside a helper
//     the same defer would kill the daemon the moment the helper returns —
//     so the cancel func is returned instead and main() defers it.
//  2. processStartedAt is a main() local, passed in as a parameter.
//
// The outbox dispatcher block (formally just above this span) stays in
// main(): its `defer`-free stop-func pattern is already safe, but it
// belongs to the ASM wiring phase rather than license/DI.
//
// All functions here are package-private; see docs/refactor-plans/main-go-split.md.
package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/center"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/domains/transformation"
	"github.com/kaixuan/llm-gateway-go/internal/centeragent"
	"github.com/kaixuan/llm-gateway-go/internal/collector"
	"github.com/kaixuan/llm-gateway-go/licensing"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/resolve"
	upstream "github.com/kaixuan/llm-gateway-go/upstream"
	"log/slog"
)

// setupLicenseAndCoreDeps verifies the license at startup (offline vs online
// mode, community-mode fallback), starts the license/collector/center-agent
// daemons, and constructs the eight core DI objects every later phase of
// main() consumes. The returned cancel func notifies the token-refresh
// daemon to exit; the caller must defer it (see the file comment on why the
// defer had to move out of this function).
func setupLicenseAndCoreDeps(dbConn *db.DB, processStartedAt time.Time) (
	cm *credential.Manager, lim *credential.Limiter, matrix *transformation.Matrix,
	resolver *resolve.Resolver, auditSink *audit.MultiSink, upClient *upstream.Client,
	pools *pool.PoolManager, chatHandler *streaming.ChatHandler, stopTokenRefreshDaemon context.CancelFunc) {

	// ★ 2026-12-17（211 停机期 panic 的根因）：具名返回值默认是 **nil**，而
	//   main 侧 `defer stopTokenRefreshDaemon()` 是**无条件**的 ⇒ 未设
	//   LICENSE_AUTHORITY_URL 时（211 实测：LICENSE_* 键数 0、启动日志
	//   "token refresh daemon disabled (LICENSE_AUTHORITY_URL not set)"）
	//   main 返回时会调用一个 **nil 函数值** ⇒ SIGSEGV addr=0x0、栈只剩
	//   main.main() 一帧且行号落在 main 收尾 `}`、退出码 2
	//   （本机最小复现 `var f func(); defer f()` 四项特征逐项吻合）。
	//   ⇒ 这里给一个 no-op 默认值，兑现本文件头「caller must defer it」的契约。
	//   ★ 必须放在**任何分支之前**：它是默认值，后面的条件赋值才会覆盖它。
	stopTokenRefreshDaemon = func() {}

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
			// 原内联块里这里写作 `defer daemonCancel()`（活到 main 结束）；
			// defer 只覆盖自己的函数，搬进本函数后会在返回时杀掉刚启动的
			// 守护进程 ⇒ 改为把 cancel 交给调用方 defer（行为等价：仍活到
			// 进程退出）。
			stopTokenRefreshDaemon = daemonCancel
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

	cm = credential.NewManager()
	lim = credential.NewLimiter()

	matrixPath := transformation.DefaultMatrixPath()
	matrix = transformation.New(matrixPath)

	resolver = resolve.NewResolver("", 120*time.Second)

	auditSink = audit.NewMultiSink(
		&audit.LogSink{},
		audit.NewJSONSink(10000),
	)

	// OPT-4 (2026-07-12): use 0 internal retries so retry decisions are
	// owned entirely by the routing executor (which can switch credentials,
	// skip client-bug kinds, and update health state). The previous default
	// of 2 inner retries × N candidate retries could amplify a single
	// failure to 6×N upstream dials.
	upClient = upstream.NewWithRetries(0)
	slog.Info("upstream proxy resolver initialised",
		"proxy_configured", upClient.ProxyStatus()["proxy"] != "",
		"domestic_hosts", len(upClient.ProxyStatus()["domestic"].([]string)),
	)

	pools = pool.NewPoolManager(upClient.Proxy().ProxyFunc())

	chatHandler = streaming.NewChatHandler(cm, lim, matrix, pools, resolver, auditSink)

	return cm, lim, matrix, resolver, auditSink, upClient, pools, chatHandler, stopTokenRefreshDaemon
}
