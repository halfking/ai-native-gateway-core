package streaming

import (
	"context"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/autoroute"
)

func browserSessionUtility(r *http.Request) bool {
	switch r.Header.Get("X-Gw-Request-Purpose") {
	case "session_title", "session_summary":
		return true
	default:
		return false
	}
}

func skipWorkTypeInference(r *http.Request) bool {
	return browserSessionUtility(r) ||
		strings.EqualFold(r.Header.Get(autoIsAutoHeader), "true") ||
		autoroute.IsSyntheticActor(r.Header.Get(autoSourceActorHeader))
}

func autoWorkTypeContext(ctx context.Context, decider *autoroute.Decider, r *http.Request, latestUserPrompt string, hint autoroute.TaskType) (context.Context, autoroute.TaskType, string) {
	key := routingWorkType(decider, r, latestUserPrompt)
	declared := strings.TrimSpace(r.Header.Get(autoWorkTypeHeader)) != ""
	// A keyword match alone records the work type. Only a concrete policy
	// (or an explicit request) should change the model and task selection.
	if key != "" && (declared || decider.HasWorkTypeRoutes(key)) {
		if task, ok := decider.ResolveWorkType(key); ok {
			return autoroute.WithWorkType(ctx, key), task, key
		}
	}
	return ctx, hint, key
}

func routingWorkType(decider *autoroute.Decider, r *http.Request, latestUserPrompt string) string {
	if declared := strings.TrimSpace(r.Header.Get(autoWorkTypeHeader)); declared != "" {
		return decider.MatchWorkType(declared, "")
	}
	if skipWorkTypeInference(r) {
		return ""
	}
	key := decider.MatchWorkType("", latestUserPrompt)
	if hint := strings.TrimSpace(r.Header.Get(autoTaskHintHeader)); hint != "" && key != "" {
		task, ok := decider.ResolveWorkType(key)
		if !ok || string(task) != hint {
			return ""
		}
	}
	return key
}

// captureSpecifiedWorkType records the task label on named-model requests.
func (c *RequestLogContext) captureSpecifiedWorkType(decider *autoroute.Decider, r *http.Request, latestUserPrompt func() string) {
	if browserSessionUtility(r) {
		c.SetWorkType("")
		return
	}
	if declared := strings.TrimSpace(r.Header.Get(autoWorkTypeHeader)); declared != "" {
		c.SetWorkType(declared)
		return
	}
	if decider != nil && !skipWorkTypeInference(r) {
		c.SetWorkType(routingWorkType(decider, r, latestUserPrompt()))
	}
}
