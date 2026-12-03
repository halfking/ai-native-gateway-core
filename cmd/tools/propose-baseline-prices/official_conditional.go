package main

import (
	"strconv"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/vendorprice"
)

// DeepSeek's first-party Markdown uses model columns and price rows. Its flat
// website export repeats the merged table labels. Each row declares its time
// tier, so keep the per-model conditional amount and never send it to SSOT.
func supplementalOfficialPrices(vendor, source string, raw []byte) []vendorprice.Candidate {
	switch vendor {
	case "deepseek":
		return deepSeekWebsitePrices(source, raw)
	case "google":
		return geminiWebsitePrices(source, raw)
	default:
		return nil
	}
}

func deepSeekWebsitePrices(source string, raw []byte) []vendorprice.Candidate {
	const vendor = "deepseek"
	var prices []vendorprice.Candidate
	var models []string
	for i, row := range strings.Split(string(raw), "\n") {
		row = strings.TrimSpace(row)
		if !strings.HasPrefix(row, "|") || !strings.HasSuffix(row, "|") {
			continue
		}
		cells := strings.Split(row[1:len(row)-1], "|")
		if len(cells) < 4 {
			continue
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if cells[0] == "MODEL VERSION" {
			models = cells[3:]
			continue
		}
		if len(models) == 0 || len(cells) != 3+len(models) || !strings.HasPrefix(cells[1], "1M ") {
			continue
		}
		tier := strings.ToLower(cells[2])
		if tier != "peak" && tier != "off-peak" {
			continue
		}
		for col, model := range models {
			value, err := strconv.ParseFloat(strings.TrimPrefix(cells[col+3], "$"), 64)
			if model == "" || err != nil || value < 0 || value > 10000 || !strings.HasPrefix(cells[col+3], "$") {
				continue
			}
			candidate := vendorprice.Candidate{
				Vendor: vendor, SourceURL: source, Model: model, LineNo: i + 1, Row: row,
				Currency: "USD", Unit: vendorprice.UnitPer1M, Tier: tier,
				Confidence: vendorprice.ConfidenceUnusable, Warnings: []string{"time-of-day rate: depends on the supplier billing window"},
			}
			switch {
			case strings.Contains(cells[1], "CACHE HIT"):
				candidate.CacheRead = &value
			case strings.Contains(cells[1], "INPUT"):
				candidate.Input = &value
			case strings.Contains(cells[1], "OUTPUT"):
				candidate.Output = &value
			default:
				continue
			}
			prices = append(prices, candidate)
		}
	}
	return prices
}

// The direct OpenAI Markdown annotates each product as a section heading.
// Some standard and discounted rows otherwise have identical column labels.
func labelOpenAIProductTiers(raw []byte, candidates []vendorprice.Candidate) {
	lines := strings.Split(string(raw), "\n")
	tiers := make([]string, len(lines))
	var tier string
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			tier = ""
			switch strings.ToLower(strings.TrimLeft(line, "# ")) {
			case "standard pricing data":
				tier = "standard"
			case "batch pricing data":
				tier = "batch"
			case "flex pricing data":
				tier = "flex"
			case "fast pricing data":
				tier = "fast"
			case "ultrafast pricing data", "ultrafast promotion pricing data", "ultrafast list pricing data":
				tier = "ultrafast"
			}
		}
		tiers[i] = tier
	}
	for i := range candidates {
		c := &candidates[i]
		if c.LineNo < 1 || c.LineNo > len(tiers) {
			continue
		}
		if tier := tiers[c.LineNo-1]; tier != "" {
			c.ProductTier = tier
			if tier != "standard" {
				c.Confidence = vendorprice.ConfidenceUnusable
				c.Warnings = append(c.Warnings, "conditional product tier: use only for the named request mode")
			}
		}
	}
}
