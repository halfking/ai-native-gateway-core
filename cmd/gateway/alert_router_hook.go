package main

import (
	"context"
	"sync"

	"github.com/kaixuan/llm-gateway-go/internal/observability/alertrouter"
)

var (
	runtimeAlertRouterOnce sync.Once
	runtimeAlertRouter     *alertrouter.Router
)

// getRuntimeAlertRouter returns the process-wide external alert router
// configured from env vars (default OFF — zero outbound traffic unless enabled).
func getRuntimeAlertRouter() *alertrouter.Router {
	runtimeAlertRouterOnce.Do(func() {
		runtimeAlertRouter = alertrouter.New(alertrouter.ConfigFromEnv())
	})
	return runtimeAlertRouter
}

// notifyRuntimeAlert dispatches a runtime alert through the external alert
// router if enabled; otherwise it is a zero-cost no-op.
func notifyRuntimeAlert(ctx context.Context, alert alertrouter.Alert) alertrouter.DispatchResult {
	return getRuntimeAlertRouter().Notify(ctx, alert)
}
