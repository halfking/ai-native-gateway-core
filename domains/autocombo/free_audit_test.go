package autocombo

import (
	"database/sql"
	"github.com/kaixuan/llm-gateway-go/provider"
	"os"
	"testing"
)

func TestFreeSeedNullable(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TEMP TABLE auto_combo_templates AS SELECT * FROM public.auto_combo_templates WITH NO DATA; INSERT INTO auto_combo_templates(combo_name,variant,tenant_id,id,enabled) VALUES ('auto/free','cheap','default',1,true)")
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewResolver(db).Resolve(t.Context(), "auto/free", "default")
	if err != nil || s == nil || s.MaxCandidates != 50 {
		t.Fatalf("spec=%v err=%v", s, err)
	}
}
func TestFreePriceAndLatency(t *testing.T) {
	a := cand(1, "groq", "llama-3.3-70b", "free", 9999, 0, 1)
	b := a
	b.CredentialID = 2
	b.P95LatencyMs = 12000
	pool := routingPool{candidates: []provider.Candidate{a, b}}
	pool.latency()
	if pool.candidates[0].CredentialID != 2 {
		t.Error("unknown latency ranked first")
	}
	cost := 1.0
	a.PriceOutPer1M = &cost
	spec := baseSpec(t)
	spec.TierFilter = []string{"free"}
	got := NewVirtualFactoryWith(nil, nil).filterCandidates([]provider.Candidate{a, b}, catalogFixtures(), spec)
	if len(got) != 1 || got[0].CredentialID != 2 {
		t.Errorf("zero-price filter got %d", len(got))
	}
}

func TestFreePluginBoundaries(t *testing.T) {
	if freeOnly(&AutoComboSpec{TierFilter: []string{"free", "pro"}}) || freeOnly(&AutoComboSpec{}) {
		t.Fatal("mixed or unfiltered combo opted into free policy")
	}
	for _, url := range []string{"https://proxy.invalid", "https://api.groq.com/openai/v1.evil", ""} {
		if quotaProviderCode("groq-free", url) != "groq-free" {
			t.Fatal("relay mapped to official fetcher")
		}
	}
	if quotaProviderCode("groq-free", "https://api.groq.com/openai/v1/") != "groq" {
		t.Fatal("official alias not recognized")
	}
}
