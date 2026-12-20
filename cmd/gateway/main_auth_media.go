// setupAuthAndMediaHandlers 装配鉴权 + 限流 + 媒体/文本直连面 handler。
// 语句逐字自搬自 main() 原「── Auth + Rate Limiting ──」内联块（P3 main.go split）。
//
// 两处结构性适配，均在原位注释钉住：
//
//  1. keyStoreSync 的 `defer cancel()` 原活在 main()（进程退出才执行）；
//     搬进 helper 会在返回时立刻杀掉 sync goroutine ⇒ cancel func 随
//     返回值带出（stopKeyStoreSync），main() 侧 defer——同 P2
//     setupLicenseAndCoreDeps 的 stopTokenRefreshDaemon 先例。
//  2. 段内构造的 10 个 handler/service 原是 main() 侧 var 的 = 赋值；
//     helper 内改为局部 var 声明（同类型同零值）+ return 带出，
//     main() 侧接收变量由 := 接住——类型已在抽取时对原 var 区逐一对证。
//
// os.Exit(1)（lite fail-closed）留在 helper 内：os.Exit 绕过 defer 直接
// 终止进程，helper 内与原 main() 内行为等价（原位注释钉住）。
//
// All functions here are package-private.
package main

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"
	"github.com/kaixuan/llm-gateway-go/domains/session"
	streaming "github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/resolve"
	"github.com/kaixuan/llm-gateway-go/upstream"
	"github.com/redis/go-redis/v9"
)

func setupAuthAndMediaHandlers(dbConn *db.DB, cfg *config.Config, providerClient *provider.Client,
	upClient *upstream.Client, supplierAttemptRecorder reconciliation.AttemptStore,
	modelPolicy *modelpolicy.Checker, resolver *resolve.Resolver, redisClientForCache *session.RedisClient,
	storageRt *storageRuntime, chatHandler *streaming.ChatHandler, modelsHandler *streaming.ModelsHandler,
	accountHandler *streaming.AccountHandler, usersMeHandler *streaming.UsersMeHandler,
) (*authentication.KeyVerifier, func(),
	*streaming.EmbeddingsHandler, *streaming.AudioService,
	*streaming.AudioTranscriptionsHandler, *streaming.AudioSpeechHandler, *streaming.AudioMCPHandler,
	*streaming.AudioTransformHandler, *streaming.ConverseHandler, *streaming.SummarizeHandler,
	*streaming.ImagesGenerationsHandler, *streaming.VideosGenerationsHandler) {

	// ★ 2026-12-17：与 setupLicenseAndCoreDeps 的 stopTokenRefreshDaemon 同形 ——
	//   main 侧是**无条件** `defer stopKeyStoreSync()`，而本变量原来默认 nil
	//   （DB 未启用、或 LLM_GATEWAY_KEYSTORE_SYNC_INTERVAL=0 时都不会被赋值）
	//   ⇒ 停机时同样会调用 nil 函数值 panic。
	//   ⇒ 默认给 no-op，兑现头注 1「cancel func 随返回值带出、main 侧 defer」的契约。
	stopKeyStoreSync := func() {} // 原 defer cancel() 的承接变量（见函数头注 1）

	// ── 产出面局部声明（原 main() 侧 var；helper 内重建、return 带出，见头注 2）──
	keyVerifier := authentication.NewKeyVerifier() // 原段首行 := 原样
	var embeddingsHandler *streaming.EmbeddingsHandler
	var audioService *streaming.AudioService
	var audioTranscriptionsHandler *streaming.AudioTranscriptionsHandler
	var audioSpeechHandler *streaming.AudioSpeechHandler
	var audioMCPHandler *streaming.AudioMCPHandler
	var audioTransformHandler *streaming.AudioTransformHandler
	var audioConverseHandler *streaming.ConverseHandler
	var summarizeHandler *streaming.SummarizeHandler
	var imagesGenerationsHandler *streaming.ImagesGenerationsHandler
	var videosGenerationsHandler *streaming.VideosGenerationsHandler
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
			stopKeyStoreSync = cancel // 原 defer cancel()：defer 不出函数，cancel func 随返回值带出（main 侧 defer，同 P2 先例）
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
		// 2026-12-07: /v1/account 与 /v1/users/me（Claude Code CLI 启动期探活）
		// 同样落在「中间件对 sk-* 放行 ⇒ handler 自验」这条委托链上，漏接就是
		// 无鉴权端点。详见 streaming/account.go 头注。
		accountHandler.SetAuth(keyVerifier)
		usersMeHandler.SetAuth(keyVerifier)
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
		// ★ 2026-12-21（L445 轮 · 存储模式审计）：本判据改为**按能力**取，
		// 而不再直接问「是不是 lite 模式」。
		//
		// ★ 语义等价性论证（必须逐条核过，否则就是行为漂移）★
		//   · lite 模式：SharedState=false（无 Redis 共享状态、无 PG 账本）
		//     ⇒ 走「常态开放、需显式 opt-in」分支 ★ **与原 liteMode() 分支同** ★
		//   · full 模式（含 hotZoneOnly 热区装配）：SharedState=true
		//     ⇒ 走「临时暴露、warn-and-continue」分支 ★ **与原 liteMode()==false 分支同** ★
		//   · nil runtime（历史 full 装配）：capability() 返回 full 的能力
		//     ⇒ 同一分支 ★ **与原 liteMode()==false 分支同** ★
		//
		// ⇒ ★ 三条路径的行为**逐字不变**，但判据从「模式名」变成「能力」★
		// ⇒ ★ 将来新增第三种后端时，本处**不必再改**（只要它报对能力）★
		//
		// ★ 为什么用 SharedState 而不是别的能力位 ★
		//   「本实例能否查数据库里的凭据/账本」＝ 能否做**有状态**的鉴权与计费 ★
		//   ⇒ 正是 SharedState 那一维的语义 ★
		cap := storageRt.capability()
		exposed := !cap.SharedState // 无共享状态 ⇒ 鉴权/账本不可用 ⇒ 数据面常态开放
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
	return keyVerifier, stopKeyStoreSync, embeddingsHandler, audioService, audioTranscriptionsHandler, audioSpeechHandler, audioMCPHandler, audioTransformHandler, audioConverseHandler, summarizeHandler, imagesGenerationsHandler, videosGenerationsHandler
}
