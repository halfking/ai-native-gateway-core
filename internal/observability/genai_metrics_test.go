package observability

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestGenAIMetricsDefaultOffAndRecording(t *testing.T) {
	orig := IsGenAIMetricsEnabled()
	defer SetGenAIMetricsEnabled(orig)

	// Default OFF: recording must be a no-op
	SetGenAIMetricsEnabled(false)
	RecordGenAIRequestMetrics("chat", "openai", "gpt-4o-off-test", 120, 60, 200*time.Millisecond, 1200*time.Millisecond)

	// Enable and record
	SetGenAIMetricsEnabled(true)
	RecordGenAIRequestMetrics("chat", "openai", "gpt-4o-test", 128, 64, 150*time.Millisecond, 1410*time.Millisecond)

	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	found := map[string]bool{}
	for _, mf := range mfs {
		switch mf.GetName() {
		case "gen_ai_client_token_usage",
			"gen_ai_server_time_to_first_token_seconds",
			"gen_ai_server_time_per_output_token_seconds":
			found[mf.GetName()] = true
			for _, m := range mf.GetMetric() {
				for _, lp := range m.GetLabel() {
					if lp.GetName() == "gen_ai_request_model" && lp.GetValue() == "gpt-4o-off-test" {
						t.Fatalf("metric %s recorded while disabled", mf.GetName())
					}
				}
			}
		}
	}
	for _, name := range []string{
		"gen_ai_client_token_usage",
		"gen_ai_server_time_to_first_token_seconds",
		"gen_ai_server_time_per_output_token_seconds",
	} {
		if !found[name] {
			t.Fatalf("expected metric %s in DefaultGatherer output", name)
		}
	}
}
