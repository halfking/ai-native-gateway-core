package grafana_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOTelGenAIOpsDashboardValidAndCoversP0Metrics(t *testing.T) {
	data, err := os.ReadFile("otel-genai-ops-dashboard.json")
	require.NoError(t, err)

	var dash struct {
		UID    string `json:"uid"`
		Title  string `json:"title"`
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	require.NoError(t, json.Unmarshal(data, &dash))
	require.Equal(t, "llm-gateway-otel-genai-ops", dash.UID)
	require.GreaterOrEqual(t, len(dash.Panels), 4)

	var allExprs strings.Builder
	for _, p := range dash.Panels {
		require.NotEmpty(t, p.Title)
		require.NotEmpty(t, p.Targets)
		for _, tgt := range p.Targets {
			allExprs.WriteString(tgt.Expr)
			allExprs.WriteString("\n")
		}
	}
	combined := allExprs.String()
	for _, metric := range []string{
		"gen_ai_client_token_usage",
		"gen_ai_server_time_to_first_token_seconds",
		"gen_ai_server_time_per_output_token_seconds",
		"llmgw_alert_router_dispatched_total",
	} {
		require.Contains(t, combined, metric)
	}
}
