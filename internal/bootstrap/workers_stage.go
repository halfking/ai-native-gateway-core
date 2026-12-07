package bootstrap

import (
	"context"
	"log/slog"
)

// WorkersResult holds references to all background workers for lifecycle management.
type WorkersResult struct {
	// Resource monitor
	ResourceMonitor interface{} // *monitor.Monitor

	// URSM v2 workers
	UrsmHealthReconciler interface{}
	UrsmPersistWriter    interface{}

	// Billing and recovery workers
	BillingRetryWorker  interface{}
	DurableWorker       interface{}
	DiscoveryService    interface{}

	// Credential and probe workers
	V1WriteLivenessWorker    interface{}
	CredRecoveryWorker       interface{}
	ProbeRollbackWorker      interface{}
	ModelTierWorker          interface{}
	BrokenProbeReviverWorker interface{}
	RoutingHealthChecker     interface{}
	SelfCheckWorker          interface{}
	PendingSweeperWorker     interface{}
	CredCyclerWorker         interface{}
	CredProbeV2Worker        interface{}
	PeriodicQuotaProbeWorker interface{}

	// Session and cleanup workers
	SessionBodiesCleanupWorker interface{}

	// Provider profile workers
	ProfileWorkers []interface{}

	// Incident observer
	IncidentObserver interface{}

	// Scan scheduler
	ScanScheduler interface{}

	// Hot reload cron
	HotCron interface{}

	// Node probe worker
	NodeProbeWorker interface{}
}

type WorkersStage struct {
	configResult *ConfigResult
	dbResult     *DatabaseResult
	result       *WorkersResult
}

func NewWorkersStage(configResult *ConfigResult, dbStage *DatabaseStage) *WorkersStage {
	return &WorkersStage{
		configResult: configResult,
		dbResult:     dbStage.Result(),
		result:       &WorkersResult{},
	}
}

func (s *WorkersStage) Name() string { return "Workers" }

func (s *WorkersStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.3 - 从 main() 提取 workers 初始化逻辑
	// 包括但不限于：
	// - Resource monitor (memory, goroutines, file descriptors)
	// - URSM v2 reconciler and persist writer
	// - Billing retry worker
	// - Durable recovery worker
	// - Various credential and probe workers
	// - Session cleanup workers
	// - Provider profile workers
	// - Incident observer
	// - Scan scheduler
	// - Hot reload cron
	// - Node probe workers

	slog.Info("workers stage: initializing background workers (placeholder)")

	cfg := s.configResult.Config
	if cfg == nil {
		slog.Warn("workers stage: config not loaded, skipping worker initialization")
		return nil
	}

	dbConn := s.dbResult.DBConn
	if dbConn == nil {
		slog.Warn("workers stage: database not connected, some workers may be disabled")
	}

	// Placeholder: actual worker initialization will be migrated from main()
	slog.Info("workers stage: workers initialization placeholder",
		"db_enabled", dbConn != nil,
		"redis_enabled", s.dbResult.RedisClientForCache != nil)

	return nil
}

func (s *WorkersStage) Cleanup(ctx context.Context) error {
	// TODO: Stop all background workers gracefully
	slog.Info("workers stage: stopping background workers (placeholder)")
	return nil
}

// Result returns the workers collection.
func (s *WorkersStage) Result() *WorkersResult {
	return s.result
}
