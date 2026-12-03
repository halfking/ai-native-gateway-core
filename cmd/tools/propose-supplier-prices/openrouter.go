package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
)

const openRouterPriceSource = "https://openrouter.ai/api/v1/models"

func isOpenRouterPriceSource(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "https" && u.Host == "openrouter.ai" && u.User == nil && u.Path == "/api/v1/models"
}

func parseOpenRouterObservation(body []byte, source string) (Observation, error) {
	var catalog struct {
		Data []struct {
			ID      string                     `json:"id"`
			Pricing map[string]json.RawMessage `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &catalog); err != nil {
		return Observation{}, fmt.Errorf("parse OpenRouter catalog: %w", err)
	}
	models := map[string]ObservedPrice{}
	for _, entry := range catalog.Data {
		if entry.ID == "" {
			continue
		}
		if _, duplicate := models[entry.ID]; duplicate {
			return Observation{}, fmt.Errorf("OpenRouter catalog repeats model %q", entry.ID)
		}
		price := ObservedPrice{CostAbsent: len(entry.Pricing) == 0}
		for key, raw := range entry.Pricing {
			amount, valid := openRouterRatePerMillion(raw)
			switch key {
			case "prompt", "completion", "input_cache_read", "input_cache_write":
				if valid && amount >= 0 {
					switch key {
					case "prompt":
						price.Input = &amount
					case "completion":
						price.Output = &amount
					case "input_cache_read":
						price.CacheRead = &amount
					case "input_cache_write":
						price.CacheWrite = &amount
					}
				} else if key == "prompt" || key == "completion" || !bytes.Equal(raw, []byte("null")) {
					price.addAdditionalPriceDimension(key, raw)
				}
			default:
				// Zero-valued optional products add no charge. A positive,
				// negative or opaque additional amount needs separate review.
				if (!valid || amount != 0) && !bytes.Equal(raw, []byte("null")) {
					price.addAdditionalPriceDimension(key, raw)
				}
			}
		}
		models[entry.ID] = price
	}
	if len(models) == 0 {
		return Observation{}, fmt.Errorf("OpenRouter catalog contained no model identifiers")
	}
	return Observation{Providers: map[string]map[string]ObservedPrice{"openrouter": models}, SourceURL: source}, nil
}

func (p *ObservedPrice) addAdditionalPriceDimension(key string, value json.RawMessage) {
	if p.ExtraPriceDimensions == nil {
		p.ExtraPriceDimensions = map[string]json.RawMessage{}
	}
	p.ExtraPriceDimensions[key] = value
}

func openRouterRatePerMillion(raw json.RawMessage) (float64, bool) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		text = string(raw)
	}
	value, _, err := big.ParseFloat(text, 10, 128, big.ToNearestEven)
	if err != nil || value.IsInf() || value.Cmp(big.NewFloat(10000)) > 0 || value.Cmp(big.NewFloat(-10000)) < 0 {
		return 0, false
	}
	scaled, _ := value.Mul(value, big.NewFloat(1_000_000)).Float64()
	if scaled == 0 && value.Sign() != 0 {
		return 0, false
	}
	return scaled, true
}
