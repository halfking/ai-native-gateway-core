// Dispatch v2 pipeline wiring extracted from main() as Phase 5 micro-extraction
// Round 2.
//
// The pipeline is long-lived: adapters read routingExec fields lazily at request
// time, so wiring only needs to complete before srv accepts requests. The
// dispatch_v2.enabled atomic cache is already synced by syncDispatchGateFromSettings
// before this point, so this function only constructs and starts the worker pool.
//
// The returned pipeline is consumed by the shutdown sequence in main(), and the
// returned cleanup closes the retry scheduler. The original inline code used
// `defer sched.Close()`; deferring inside the helper would fire at helper return
// and kill the scheduler immediately, so the close is returned to the caller —
// same pattern as Phase 2's stopTokenRefreshDaemon and Phase 4's CloseSessionAnalyticsSQLDB.
package main

import (
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/session"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/hotconfig"
	"github.com/redis/go-redis/v9"
)

// setupDispatchPipeline constructs and starts the dispatch v2 pipeline, then
// wires the queue snapshot provider for the live stream hub.
//
// Parameters:
//   - routingExec: routing executor that receives the pipeline
//   - executorHotConfig: hot config passed to wireDispatchPipeline
//   - redisClientForCache: Redis client factory (nil-safe; queue mirror/backends skipped)
//   - liveStreamHub: live stream hub (nil-safe; snapshot provider skipped)
//   - queueProjection: queue projection holder, read-only (Load only)
//
// Returns:
//   - *dispatch.Pipeline: started pipeline, or nil when wireDispatchPipeline declines
//   - func(): retry scheduler cleanup; nil when no scheduler was created
func setupDispatchPipeline(
	routingExec *executors.Executor,
	executorHotConfig *hotconfig.Config,
	redisClientForCache *session.RedisClient,
	liveStreamHub *admin.LiveStreamSSEHub,
	queueProjection *queueProjectionHolder,
) (*dispatch.Pipeline, func()) {
	// 已在 syncDispatchGateFromSettings 同步；此处仅构造与启动 worker 池。
	pipeline := wireDispatchPipeline(routingExec, executorHotConfig)
	var cleanupRetryScheduler func()
	// Wire every dependency that affects lazily-created forwarders before
	// starting the worker pool. This guarantees the first credential lane
	// observes Redis/local Governor policy and the optional snapshot observer.
	if pipeline != nil {
		if sched := pipeline.NewDefaultRetryScheduler(); sched != nil {
			pipeline.SetRetryScheduler(sched)
			cleanupRetryScheduler = sched.Close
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
		projection := queueProjection.Load()
		liveStreamHub.SetQueueSnapshotProvider(wireQueueSnapshotProvider(projection))
		slog.Info("live stream: queue snapshot provider wired", "wired", projection != nil)
	}
	return pipeline, cleanupRetryScheduler
}
