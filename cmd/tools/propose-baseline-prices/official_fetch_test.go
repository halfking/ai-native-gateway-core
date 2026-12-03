package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/vendorprice"
)

func TestOfficialHTTPDocumentAndSubscriptionEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><head><script>ignored $900</script></head><body>
<h2>Sample plan</h2><p>$25 per month</p><p>10,000 requests</p>
<p>USD per 1M tokens</p><table><tr><th>Model</th><th>Input</th><th>Output</th></tr>
<tr><td>sample-model</td><td>$1.25</td><td>$4.00</td></tr></table></body></html>`)
	}))
	defer server.Close()

	page := officialPage{URL: server.URL, Vendor: "sample", Mode: "token_plan"}
	got := fetchOfficialPage(context.Background(), server.Client(), page)
	if got.note.Error != "" || got.note.FetchedAt == "" || len(got.note.SHA256) != 64 || got.note.ResolvedURL != page.URL {
		t.Fatalf("missing provenance: %+v", got.note)
	}
	terms := strings.Join(got.note.Quotes, "\n")
	if !strings.Contains(terms, "$25 per month") || !strings.Contains(terms, "10,000 requests") || strings.Contains(terms, "$900") {
		t.Fatalf("bad subscription evidence: %q", terms)
	}
	rows := vendorprice.Extract("sample", got.note.ResolvedURL, got.body)
	if len(rows) != 1 || rows[0].Model != "sample-model" || rows[0].Input == nil || *rows[0].Input != 1.25 ||
		rows[0].Output == nil || *rows[0].Output != 4 || rows[0].Unit != vendorprice.UnitPer1M {
		t.Fatalf("API rate rows: %+v", rows)
	}
}

func TestOfficialGeminiPaidTier(t *testing.T) {
	raw := "## model\n*[`gemini-sample`](/docs/models/gemini-sample)*\n" + `
{% tab title="Standard" %}
{% table %}
* Feature
* Free Tier
* Paid Tier, per 1M tokens in USD
---
* Input price
* Free
* $4.00
---
* Output price
* Free
* $20.00
{% /table %}
{% tab title="Batch" %}
{% table %}
* Feature
* Free Tier
* Paid Tier, per 1M tokens in USD
---
* Input price
* Free
* $2.00
---
* Output price
* Free
* $10.00
{% /table %}
`
	prices := geminiWebsitePrices("https://ai.google.dev/pricing", []byte(raw))
	if len(prices) != 2 || prices[0].Confidence != vendorprice.ConfidenceTableRow || *prices[0].Input != 4 ||
		prices[1].Confidence != vendorprice.ConfidenceUnusable || *prices[1].Output != 10 {
		t.Fatalf("Gemini prices: %+v", prices)
	}
	unsafe := strings.Replace(raw, "$4.00", "$4.00 for short context, $8.00 for long context", 1)
	if rows := geminiWebsitePrices("https://ai.google.dev/pricing", []byte(unsafe)); rows[0].Input != nil || rows[0].Confidence != vendorprice.ConfidenceUnusable {
		t.Fatalf("conditional price promoted: %+v", rows)
	}
}

func TestOfficialDeepSeekPriceKeepsTierAndTokenRole(t *testing.T) {
	raw := `
| MODEL VERSION | MODEL VERSION | MODEL VERSION | example-flash | example-pro |
| PRICING | 1M INPUT TOKENS / (CACHE HIT) | OFF-PEAK | $0.003 | $0.022 |
| PRICING | 1M OUTPUT TOKENS | PEAK | $1.20 | $2.40 |
`
	prices := deepSeekWebsitePrices("https://api-docs.deepseek.com/pricing", []byte(raw))
	if len(prices) != 4 || prices[0].Tier != "off-peak" || prices[0].Input != nil ||
		prices[0].CacheRead == nil || *prices[0].CacheRead != .003 || prices[3].Tier != "peak" ||
		prices[3].Output == nil || *prices[3].Output != 2.4 {
		t.Fatalf("DeepSeek prices: %+v", prices)
	}
	for _, p := range prices {
		if p.Confidence != vendorprice.ConfidenceUnusable {
			t.Fatalf("time-dependent quote eligible for baseline: %+v", p)
		}
	}
}

func TestOfficialOpenAIProductTierHeadings(t *testing.T) {
	raw := []byte(`### Standard pricing data
USD per 1M tokens
| Model | Input | Output |
| --- | --- | --- |
| example-model | $2 | $8 |

### Batch pricing data
USD per 1M tokens
| Model | Input | Output |
| --- | --- | --- |
| example-model | $1 | $4 |
`)
	prices := vendorprice.Extract("openai", "https://developers.openai.com/api/docs/pricing", raw)
	labelOpenAIProductTiers(raw, prices)
	if len(prices) != 2 || prices[0].ProductTier != "standard" || prices[0].Confidence != vendorprice.ConfidenceTableRow ||
		prices[1].ProductTier != "batch" || prices[1].Confidence != vendorprice.ConfidenceUnusable {
		t.Fatalf("OpenAI rates lost their conditional product tiers: %+v", prices)
	}
}
