package streaming

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/maas"
	"github.com/stretchr/testify/require"
)

func TestUnchargedGatewayTerminalReleasesAdmission(t *testing.T) {
	cost, provider := int64(7), 1
	for _, tc := range []struct {
		kind     string
		provider *int
		amount   *int64
		want     int
	}{
		{"failure", nil, nil, 1},
		{"rate_limited", nil, nil, 1},
		{"failure", &provider, nil, 0},
		{"failure", nil, &cost, 0},
		{"success", nil, nil, 0},
	} {
		c := new(RequestLogContext)
		count := 0
		release := func() { count++ }
		c.releaseAdmission.Store(&release)
		require.True(t, c.SetTerminal(tc.kind, &telemetry.RequestLogEntry{ProviderID: tc.provider, CreditsCharged: tc.amount}))
		require.False(t, c.SetTerminal("failure", &telemetry.RequestLogEntry{}))
		require.Equal(t, tc.want, count)
	}
}

func TestBillingRejectionHidesSharedAmounts(t *testing.T) {
	d := &maas.BillingDecision{Policy: "block", BalanceBefore: 1878, CreditLimit: 20178, AvailableCredit: 26780, Reason: "in-flight estimates: 7802"}
	for _, kind := range []string{"wallet", "period", "disabled"} {
		if kind == "period" {
			d.PeriodQuota = &maas.PeriodQuotaWindow{Scope: "org", Period: "daily", ResetsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
		}
		d.AccountDisabled = kind == "disabled"
		failure := describeBalanceRejection(d)
		w := httptest.NewRecorder()
		new(ChatHandler).returnBillingError(w, failure)
		for _, private := range []string{"1878", "20178", "26780", "7802", "current_balance", "credit_limit", "available_credit", "in-flight estimates"} {
			require.NotContains(t, w.Body.String(), private)
			require.NotContains(t, failure.message, private)
		}
		var data map[string]map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &data))
		if d.AccountDisabled {
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Equal(t, "account_disabled", data["error"]["code"])
		} else {
			require.Equal(t, http.StatusPaymentRequired, w.Code)
			require.Equal(t, "insufficient_balance", data["error"]["type"])
		}
		if kind == "period" {
			require.Contains(t, failure.message, "2027-01-01T00:00:00Z")
			require.Contains(t, failure.message, "org")
		}
	}
}
