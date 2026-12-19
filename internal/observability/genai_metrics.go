// Package observability — OTel GenAI Semantic Convention metrics (Wave 2 D94 P0-3).
//
// Exposes standard OpenTelemetry GenAI metric names on prometheus.DefaultRegisterer
// alongside all legacy Prometheus metrics (zero breaking changes):
//   - gen_ai_client_token_usage                    (OTel: gen_ai.client.token.usage)
//   - gen_ai_server_time_to_first_token_seconds    (OTel: gen_ai.server.time_to_first_token)
//   - gen_ai_server_time_per_output_token_seconds  (OTel: gen_ai.server.time_per_output_token)
//
// Default OFF: gated by LLM_GATEWAY_OTEL_GENAI_METRICS_ENABLED (false by default).
// When OFF, all Record* helpers are fast atomic-bool no-ops with zero series emitted.
package observability

import (
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var genAIMetricsEnabled atomic.Bool

func init() {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LLM_GATEWAY_OTEL_GENAI_METRICS_ENABLED"))) {
	case "1", "true", "yes", "on":
		genAIMetricsEnabled.Store(true)
	}
}

// IsGenAIMetricsEnabled reports whether OTel GenAI standard metrics recording is enabled.
func IsGenAIMetricsEnabled() bool {
	return genAIMetricsEnabled.Load()
}

// SetGenAIMetricsEnabled toggles OTel GenAI standard metrics recording at runtime or in tests.
func SetGenAIMetricsEnabled(enabled bool) {
	genAIMetricsEnabled.Store(enabled)
}

var (
	// GenAIClientTokenUsage corresponds to OTel GenAI gen_ai.client.token.usage.
	GenAIClientTokenUsage = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gen_ai_client_token_usage",
			Help:    "Measures number of input and output tokens used (OTel gen_ai.client.token.usage).",
			Buckets: []float64{1, 4, 16, 64, 256, 1024, 4096, 16384, 65536, 262144, 1048576},
		},
		[]string{"gen_ai_operation_name", "gen_ai_system", "gen_ai_request_model", "gen_ai_token_type"},
	)

	// GenAIServerTimeToFirstTokenSeconds corresponds to OTel GenAI gen_ai.server.time_to_first_token.
	GenAIServerTimeToFirstTokenSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gen_ai_server_time_to_first_token_seconds",
			Help:    "Time to generate first token for successful responses in seconds (OTel gen_ai.server.time_to_first_token).",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		},
		[]string{"gen_ai_operation_name", "gen_ai_system", "gen_ai_request_model"},
	)

	// GenAIServerTimePerOutputTokenSeconds corresponds to OTel GenAI gen_ai.server.time_per_output_token.
	GenAIServerTimePerOutputTokenSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gen_ai_server_time_per_output_token_seconds",
			Help:    "Time per output token generated after the first token in seconds (OTel gen_ai.server.time_per_output_token).",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.15, 0.2, 0.3, 0.5, 1, 2.5},
		},
		[]string{"gen_ai_operation_name", "gen_ai_system", "gen_ai_request_model"},
	)
)

func normGenAILabel(v, fallback string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return fallback
	}
	return s
}

// RecordGenAITokenUsage records input/output token counts under OTel GenAI semantics.
func RecordGenAITokenUsage(operation, system, model string, inputTokens, outputTokens int64) {
	if !genAIMetricsEnabled.Load() {
		return
	}
	op := normGenAILabel(operation, "chat")
	sys := normGenAILabel(system, "unknown")
	mdl := normGenAILabel(model, "unknown")
	if inputTokens > 0 {
		GenAIClientTokenUsage.WithLabelValues(op, sys, mdl, "input").Observe(float64(inputTokens))
	}
	if outputTokens > 0 {
		GenAIClientTokenUsage.WithLabelValues(op, sys, mdl, "output").Observe(float64(outputTokens))
	}
}

// RecordGenAITimeToFirstToken records TTFT in seconds under OTel GenAI semantics.
func RecordGenAITimeToFirstToken(operation, system, model string, ttft time.Duration) {
	if !genAIMetricsEnabled.Load() || ttft <= 0 {
		return
	}
	GenAIServerTimeToFirstTokenSeconds.WithLabelValues(
		normGenAILabel(operation, "chat"),
		normGenAILabel(system, "unknown"),
		normGenAILabel(model, "unknown"),
	).Observe(ttft.Seconds())
}

// RecordGenAITimePerOutputToken records TPOT in seconds under OTel GenAI semantics.
func RecordGenAITimePerOutputToken(operation, system, model string, tpot time.Duration) {
	if !genAIMetricsEnabled.Load() || tpot <= 0 {
		return
	}
	GenAIServerTimePerOutputTokenSeconds.WithLabelValues(
		normGenAILabel(operation, "chat"),
		normGenAILabel(system, "unknown"),
		normGenAILabel(model, "unknown"),
	).Observe(tpot.Seconds())
}

// RecordGenAIRequestMetrics is a convenience helper that records token usage,
// TTFT, and derived TPOT (when outputTokens > 1 and totalDuration > ttft).
func RecordGenAIRequestMetrics(operation, system, model string, inputTokens, outputTokens int64, ttft, totalDuration time.Duration) {
	if !genAIMetricsEnabled.Load() {
		return
	}
	RecordGenAITokenUsage(operation, system, model, inputTokens, outputTokens)
	if ttft > 0 {
		RecordGenAITimeToFirstToken(operation, system, model, ttft)
	}
	if outputTokens > 1 && totalDuration > ttft {
		tpot := (totalDuration - ttft) / time.Duration(outputTokens-1)
		if tpot > 0 {
			RecordGenAITimePerOutputToken(operation, system, model, tpot)
		}
	}
}
