package autocombo

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/quotafetcher"
)

type staticQuotaFetcher struct {
	quota *quotafetcher.QuotaInfo
}

func (f staticQuotaFetcher) Fetch(context.Context, quotafetcher.FetchRequest) (*quotafetcher.QuotaInfo, error) {
	return f.quota, nil
}

func TestQuotaFetcherAdapterPreservesWindowEvidence(t *testing.T) {
	reset := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	mgr := quotafetcher.NewManager(nil)
	mgr.Register("groq", staticQuotaFetcher{quota: &quotafetcher.QuotaInfo{
		Total:       100,
		Used:        25,
		PercentUsed: 0.25,
		ResetAt:     &reset,
		Windows: map[string]quotafetcher.Window{
			"requests_per_day": {
				Used:        25,
				Total:       100,
				PercentUsed: 0.25,
				ResetAt:     &reset,
			},
			"tokens_per_minute": {
				Used:        500,
				Total:       1000,
				PercentUsed: 0.5,
				ResetAt:     &reset,
			},
		},
		Extra: map[string]any{"quota_scope": "groq_org_project"},
	}})

	got, err := NewQuotaFetcherFromManager(mgr).FetchQuota(
		context.Background(), "groq", 42, 9, "https://api.groq.com/openai/v1", "gsk-test", "llama", "tenant-a")
	if err != nil {
		t.Fatalf("FetchQuota returned error: %v", err)
	}
	if got == nil {
		t.Fatal("FetchQuota returned nil")
	}
	if got.Total != 100 || got.PercentUsed != 0.25 || got.ResetAt == nil || !got.ResetAt.Equal(reset) {
		t.Fatalf("primary quota projection = %+v", got)
	}
	if got.Windows["tokens_per_minute"].Total != 1000 {
		t.Fatalf("token window evidence was dropped: %+v", got.Windows)
	}
	if got.Extra["quota_scope"] != "groq_org_project" {
		t.Fatalf("quota scope evidence was dropped: %+v", got.Extra)
	}
}

func TestQuotaFetcherAdapterPreservesPrimaryEvidenceForFractionalBalance(t *testing.T) {
	mgr := quotafetcher.NewManager(nil)
	mgr.Register("deepseek", staticQuotaFetcher{quota: &quotafetcher.QuotaInfo{
		Total:           0.5,
		PercentUsed:     0,
		Fresh:           true,
		HealthyEvidence: true,
		PrimaryKnown:    true,
	}})

	got, err := NewQuotaFetcherFromManager(mgr).FetchQuota(
		context.Background(), "deepseek", 42, 9, "https://api.deepseek.com", "sk-test", "deepseek-chat", "tenant-a")
	if err != nil {
		t.Fatalf("FetchQuota returned error: %v", err)
	}
	if got == nil || !got.PrimaryKnown || !got.HealthyEvidence || !got.Fresh {
		t.Fatalf("fractional primary evidence was lost: %+v", got)
	}
	if got.Total != 0 {
		t.Fatalf("fractional balance should remain an integer-safe zero projection, got %d", got.Total)
	}
}
