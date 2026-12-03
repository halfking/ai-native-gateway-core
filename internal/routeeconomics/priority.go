package routeeconomics

// Priority is a bounded penalty. A lower value gives a route more traffic.
// The cost term blends sustained cost and the upper tail.
func (s Stats) Priority(includeCost bool) (float64, bool) {
	if s.Requests < MinSamples {
		return 0, false
	}
	failure := 1 - s.SuccessRate
	latency := 0.75
	if s.LatencySamples >= MinSamples {
		latency = saturate(s.P95LatencyMS, 3000)
	}
	if !includeCost {
		return (0.50*failure + 0.30*latency) / 0.80, true
	}
	cost := 1.0
	if s.TokenCostSamples >= MinSamples {
		cost = 0.7*saturate(s.AverageUSDPerMillion, 10) + 0.3*saturate(s.P95USDPerMillion, 10)
	} else if s.CostSamples >= MinSamples {
		cost = 0.7*saturate(s.AverageUSDPerRequest, 0.05) + 0.3*saturate(s.P95USDPerRequest, 0.05)
	}
	return 0.50*failure + 0.30*latency + 0.20*cost, true
}

func saturate(value, scale float64) float64 {
	return value / (value + scale)
}
