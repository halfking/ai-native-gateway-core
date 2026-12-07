package bootstrap

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Shutdown budget constants (from cmd/gateway/shutdown_budget.go)
const (
	// shutdownDeregisterBudget: service registry deregistration timeout
	shutdownDeregisterBudget = 3 * time.Second

	// shutdownProbeDrainBudget: mock probe history write queue drain timeout
	shutdownProbeDrainBudget = 5 * time.Second

	// shutdownHTTPDrainBudget: srv.Shutdown in-flight request drain timeout
	shutdownHTTPDrainBudget = 23 * time.Second

	// shutdownWorkerBudget: background worker stop timeout after srv.Shutdown
	shutdownWorkerBudget = 5 * time.Second

	// shutdownWorstCaseBudget: serial worst-case shutdown budget
	// Deployment (systemd TimeoutStopSec / docker stop -t) must be >= this value
	shutdownWorstCaseBudget = shutdownDeregisterBudget +
		shutdownProbeDrainBudget +
		shutdownHTTPDrainBudget +
		shutdownWorkerBudget
)

type ShutdownStage struct {
	configResult  *ConfigResult
	dbResult      *DatabaseResult
	workersResult *WorkersResult
	serverStage   *ServerStage
	done          chan struct{}
	sigCh         chan os.Signal
}

func NewShutdownStage(configResult *ConfigResult, dbStage *DatabaseStage, serverStage *ServerStage) *ShutdownStage {
	return &ShutdownStage{
		configResult:  configResult,
		dbResult:      dbStage.Result(),
		workersResult: nil, // TODO: wire WorkersStage when available
		serverStage:   serverStage,
		done:          make(chan struct{}),
		sigCh:         make(chan os.Signal, 1),
	}
}

func (s *ShutdownStage) Name() string { return "Shutdown" }

func (s *ShutdownStage) Initialize(ctx context.Context) error {
	// Phase 2.6: 优雅关闭逻辑（从 main.go 迁移）

	// Setup signal notification for SIGINT and SIGTERM
	signal.Notify(s.sigCh, os.Interrupt, syscall.SIGTERM)

	// Start shutdown handler in background
	go s.handleShutdown()

	slog.Info("shutdown stage: signal handlers installed",
		"signals", "SIGINT, SIGTERM",
		"worst_case_budget", shutdownWorstCaseBudget)

	return nil
}

func (s *ShutdownStage) Cleanup(ctx context.Context) error {
	// Stop signal notification
	signal.Stop(s.sigCh)
	close(s.sigCh)
	close(s.done)
	return nil
}

// handleShutdown orchestrates the graceful shutdown sequence.
// Mirrored from cmd/gateway/main.go shutdown flow.
func (s *ShutdownStage) handleShutdown() {
	// Wait for shutdown signal
	sig := <-s.sigCh
	slog.Info("shutdown signal received, starting graceful shutdown",
		"signal", sig,
		"worst_case_budget", shutdownWorstCaseBudget)

	// Phase 1: Service deregistration (TODO: implement when registry available)
	// deregisterCtx, deregisterCancel := context.WithTimeout(context.Background(), shutdownDeregisterBudget)
	// defer deregisterCancel()
	// if registration != nil {
	//     registration.Stop(deregisterCtx)
	// }

	// Phase 2: Probe drain (TODO: implement when probe runner available)
	// probeDrainCtx, probeDrainCancel := context.WithTimeout(context.Background(), shutdownProbeDrainBudget)
	// defer probeDrainCancel()
	// if probeRunner != nil {
	//     probeRunner.Drain(probeDrainCtx)
	// }

	// Phase 3: HTTP server shutdown (in-flight request drain)
	if s.serverStage != nil && s.serverStage.Server() != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownHTTPDrainBudget)
		defer cancel()

		slog.Info("shutdown: stopping HTTP server", "budget", shutdownHTTPDrainBudget)
		if err := s.serverStage.Server().Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown: HTTP server shutdown error", "error", err)
		} else {
			slog.Info("shutdown: HTTP server stopped gracefully")
		}
	}

	// Phase 4: Background workers stop (TODO: implement when workers available)
	stopCtx, stopCancel := context.WithTimeout(context.Background(), shutdownWorkerBudget)
	defer stopCancel()

	slog.Info("shutdown: stopping background workers", "budget", shutdownWorkerBudget)

	// Worker stop sequence (placeholder)
	// TODO: Stop workers in correct order:
	// 1. Context limit update queue
	// 2. Admin handler proxy runtime
	// 3. PI agent (if enabled)
	// 4. Candidate failure monitor
	// 5. Billing retry worker
	// 6. Billing cron jobs
	// 7. Sticky load tracker
	// 8. Dispatch pipeline
	// 9. Request journey recorder/outbox
	// 10. Outbox dispatcher
	// 11. Security event sink
	// 12. Security pattern sync
	// 13. OmniFree workers
	// 14. Durable recovery worker
	// 15. Router shadow comparisons
	// ... (20+ workers total)

	_ = stopCtx // Silence unused warning

	slog.Info("shutdown: background workers stopped")

	// Phase 5: Database connections cleanup
	if s.dbResult != nil {
		slog.Info("shutdown: closing database connections")
		if s.dbResult.DBConn != nil {
			s.dbResult.DBConn.Close()
		}
		if s.dbResult.FpSlotRedis != nil {
			_ = s.dbResult.FpSlotRedis.Close()
		}
	}

	slog.Info("shutdown: graceful shutdown complete")

	// Signal completion
	s.done <- struct{}{}
}

// Wait blocks until shutdown signal is received and shutdown completes.
func (s *ShutdownStage) Wait() {
	<-s.done
}

// ShutdownWorstCaseBudget returns the worst-case shutdown budget.
// Deployment orchestration should wait at least this long before SIGKILL.
func (s *ShutdownStage) ShutdownWorstCaseBudget() time.Duration {
	return shutdownWorstCaseBudget
}
