// Pprof diagnostic server setup extracted from main() as Phase 5
// micro-extraction Round 3.
//
// The server is optional: it only starts when LLM_GATEWAY_PPROF_LISTEN is set,
// and newPprofServer rejects non-loopback addresses. The returned *http.Server
// is consumed by the shutdown sequence in main(), so the caller keeps ownership
// of the Shutdown call.
package main

import (
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/kaixuan/llm-gateway-go/pkg/logger"
	"github.com/kaixuan/llm-gateway-go/pkg/monitor"
)

// setupPprofServer starts the optional pprof diagnostic server.
//
// Parameters:
//   - resourceMonitor: stopped before a fail-fast exit (nil-safe)
//   - persistentLogger: records the abnormal exit before os.Exit(2) (nil-safe)
//
// Returns:
//   - *http.Server: running pprof server, or nil when the env var is unset
//
// Design notes:
//   - Fail-fast on non-loopback address: pprof exposes process internals, so a
//     routable bind address is a config error, not a warning.
//   - os.Exit(2) stays inside the helper (same precedent as Phase 3's lite
//     fail-closed os.Exit(1)); callers cannot meaningfully recover from it.
func setupPprofServer(
	resourceMonitor *monitor.ResourceMonitor,
	persistentLogger *logger.PersistentLogger,
) *http.Server {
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
	return pprofSrv
}
