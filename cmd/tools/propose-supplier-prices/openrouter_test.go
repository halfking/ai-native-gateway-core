package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRouterOfficialRatesUseMillionTokenUnitsAndPreserveCacheWrite(t *testing.T) {
	observation, err := parseOpenRouterObservation([]byte(`{"data":[
	  {"id":"vendor/sample","pricing":{"prompt":"0.000002","completion":"0.000008","input_cache_read":"0.0000002","input_cache_write":"0.000003","request":"0"}},
	  {"id":"vendor/flat","pricing":{"prompt":"0.000002","completion":"0.000008","request":"0.01"}},
	  {"id":"vendor/missing","pricing":{"prompt":"0.000002"}},
	  {"id":"vendor/auto","pricing":{"prompt":"-1","completion":"-1"}}
	]}`), openRouterPriceSource)
	if err != nil {
		t.Fatal(err)
	}
	draft := Resolve([]Offer{
		{OfferID: 1, Provider: "openrouter", Model: "vendor/sample"},
		{OfferID: 2, Provider: "openrouter", Model: "vendor/flat"},
		{OfferID: 3, Provider: "openrouter", Model: "vendor/missing"},
		{OfferID: 4, Provider: "openrouter", Model: "vendor/auto"},
		{OfferID: 5, Provider: "other", Model: "vendor/sample"},
	}, observation, "2026-12-03T11:00:00Z", "USD")
	if draft.AcceptedCount != 1 || len(draft.Rejected) != 4 {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	conditional := draft.Rejected[0]
	if conditional.UnitPriceInPer1M == nil || *conditional.UnitPriceInPer1M != 2 ||
		string(conditional.ExtraPriceDimensions["request"]) != `"0.01"` {
		t.Fatalf("conditional evidence was lost: %+v", conditional)
	}
	row := draft.Accepted[0]
	if *row.UnitPriceInPer1M != 2 || *row.UnitPriceOutPer1M != 8 || *row.CacheWritePricePer1M != 3 {
		t.Fatalf("unexpected prices: %+v", row)
	}
	path := filepath.Join(t.TempDir(), "openrouter.csv")
	if err := writeImportCSV(path, draft); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "currency,cache_write_price_per_1m") ||
		!strings.Contains(string(data), "1,2,8,0.2,USD,3") {
		t.Fatalf("unexpected CSV: %s (%v)", data, err)
	}
}
