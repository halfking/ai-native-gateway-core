package main

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/vendorprice"
)

var geminiModelLink = regexp.MustCompile(`\x60(gemini-[a-z0-9.-]+)\x60\]\(/docs/models/(gemini-[a-z0-9.-]+)\)`)
var geminiTab = regexp.MustCompile(`^{% tab title="([^"]+)" %}$`)
var dollarCell = regexp.MustCompile(`^\$([0-9]+(?:\.[0-9]+)?)$`)

// Gemini's current Markdown lists each model's tabs and renders its paid and
// free columns with template directives. Only the paid column with explicit
// USD/token units can provide a baseline candidate.
func geminiWebsitePrices(source string, raw []byte) []vendorprice.Candidate {
	var out []vendorprice.Candidate
	var model, tier string
	var tableStart int
	var table []string
	for lineNo, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "## "):
			model, tier = "", ""
		case strings.HasPrefix(line, "*[`"):
			if m := geminiModelLink.FindStringSubmatch(line); m != nil && m[1] == m[2] {
				model = m[1]
			}
		case strings.HasPrefix(line, "{% tab title="):
			tier = ""
			if m := geminiTab.FindStringSubmatch(line); m != nil {
				tier = strings.ToLower(m[1])
			}
		case line == "{% table %}":
			tableStart, table = lineNo+1, nil
		case line == "{% /table %}":
			if model != "" && tier != "" && tableStart > 0 {
				if c, ok := geminiPaidTable(source, model, tier, tableStart, table); ok {
					out = append(out, c)
				}
			}
			tableStart = 0
		default:
			if tableStart > 0 {
				table = append(table, line)
			}
		}
	}
	return out
}

func geminiPaidTable(source, model, tier string, line int, table []string) (vendorprice.Candidate, bool) {
	c := vendorprice.Candidate{
		Vendor: "google", Model: model, SourceURL: source, ProductTier: tier, LineNo: line,
		Currency: "USD", Unit: vendorprice.UnitPer1M, Confidence: vendorprice.ConfidenceUnusable,
	}
	var groups [][]string
	var row []string
	for _, text := range table {
		switch {
		case strings.HasPrefix(text, "* "):
			row = append(row, strings.TrimPrefix(text, "* "))
		case text == "---":
			groups = append(groups, row)
			row = nil
		case text != "" && len(row) > 0:
			row[len(row)-1] += " " + text
		}
	}
	groups = append(groups, row)
	if len(groups[0]) != 3 || groups[0][2] != "Paid Tier, per 1M tokens in USD" {
		return c, false
	}
	var evidence []string
	for _, row := range groups[1:] {
		if len(row) < 3 {
			continue
		}
		label := strings.ToLower(row[0])
		rates := row[2:]
		switch {
		case strings.HasPrefix(label, "input price"):
			c.Input = exactGeminiDollar(rates)
		case strings.HasPrefix(label, "output price"):
			c.Output = exactGeminiDollar(rates)
		case strings.HasPrefix(label, "context caching price"):
			// The same row can also contain hourly storage charges.
			c.CacheRead = exactGeminiDollar(rates)
		default:
			continue
		}
		evidence = append(evidence, row[0]+": "+strings.Join(rates, " / "))
	}
	c.Row = strings.Join(evidence, " | ")
	switch {
	case tier != "standard":
		c.Warnings = []string{"conditional product tier: use only for the named request mode"}
	case c.Input == nil || c.Output == nil:
		c.Warnings = []string{"conditional price: multiple rates or units in the paid token column"}
	default:
		c.Confidence = vendorprice.ConfidenceTableRow
	}
	return c, len(evidence) > 0
}

func exactGeminiDollar(rates []string) *float64 {
	if len(rates) != 1 {
		return nil
	}
	if m := dollarCell.FindStringSubmatch(rates[0]); m != nil {
		if price, err := strconv.ParseFloat(m[1], 64); err == nil && price <= 10000 {
			return &price
		}
	}
	return nil
}
