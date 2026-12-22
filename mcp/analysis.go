package mcp

import (
	"sort"
	"strings"
	"time"
)

// AnalysisDimension names a bounded audit grouping kept out of Prometheus labels.
type AnalysisDimension string

const (
	AnalysisDimensionService       AnalysisDimension = "service"
	AnalysisDimensionAdapter       AnalysisDimension = "adapter"
	AnalysisDimensionUser          AnalysisDimension = "user"
	AnalysisDimensionOrg           AnalysisDimension = "org"
	AnalysisDimensionDepartment    AnalysisDimension = "department"
	AnalysisDimensionTenant        AnalysisDimension = "tenant"
	AnalysisDimensionApplication   AnalysisDimension = "application"
	AnalysisDimensionWorkload      AnalysisDimension = "workload"
	AnalysisDimensionClientProfile AnalysisDimension = "client_profile"
	AnalysisDimensionTeam          AnalysisDimension = "team"
	AnalysisDimensionWork          AnalysisDimension = "work"
	AnalysisDimensionCapability    AnalysisDimension = "capability"
	AnalysisDimensionTool          AnalysisDimension = "tool"
	AnalysisDimensionSensitivity   AnalysisDimension = "sensitivity"
	DefaultAnalysisRiskMinSamples                    = 5
	AnalysisRiskMinSamples                           = DefaultAnalysisRiskMinSamples
)

// AnalysisWindow describes the actual event boundaries included in a report.
type AnalysisWindow struct {
	Start time.Time `json:"start,omitempty"`
	End   time.Time `json:"end,omitempty"`
}
type AnalysisTopReason struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}
type AnalysisGroup struct {
	Key          string              `json:"key"`
	Calls        int                 `json:"calls"`
	Allowed      int                 `json:"allowed"`
	Denied       int                 `json:"denied"`
	Errors       int                 `json:"errors"`
	SuccessRate  float64             `json:"success_rate"`
	P50LatencyMS float64             `json:"p50_latency_ms"`
	P95LatencyMS float64             `json:"p95_latency_ms"`
	TopReasons   []AnalysisTopReason `json:"top_reasons,omitempty"`
}
type AnalysisRisk struct {
	Code     string  `json:"code"`
	Severity string  `json:"severity"`
	Message  string  `json:"message"`
	Samples  int     `json:"samples"`
	Ratio    float64 `json:"ratio"`
}

// AnalysisReport is derived from the currently retained AuditLog window.
// RetainedEvents is scoped to the requested tenant when TenantID is present so
// a business key cannot infer activity volume in another tenant.
type AnalysisReport struct {
	Source         string                                `json:"source"`
	RetainedEvents int                                   `json:"retained_events"`
	MatchedEvents  int                                   `json:"matched_events"`
	Window         AnalysisWindow                        `json:"window"`
	Calls          int                                   `json:"calls"`
	Allowed        int                                   `json:"allowed"`
	Denied         int                                   `json:"denied"`
	Errors         int                                   `json:"errors"`
	SuccessRate    float64                               `json:"success_rate"`
	P50LatencyMS   float64                               `json:"p50_latency_ms"`
	P95LatencyMS   float64                               `json:"p95_latency_ms"`
	Dimensions     map[AnalysisDimension][]AnalysisGroup `json:"dimensions"`
	Risks          []AnalysisRisk                        `json:"risks,omitempty"`
}
type analysisAccumulator struct {
	AnalysisGroup
	latencies []int64
	reasons   map[string]int
}

// Analyze aggregates the retained audit ring after applying every filter.
func (l *AuditLog) Analyze(filter AuditFilter) AnalysisReport {
	filter.Limit = 0
	events := l.Query(filter)
	retained, source := l.auditRetentionMetadata()
	if filter.TenantID != "" {
		// The ring length is useful to operators, but exposing the global length
		// to a tenant-scoped caller leaks cross-tenant activity volume. Count the
		// tenant-visible slice before applying the remaining dimensions instead.
		retained = len(l.Query(AuditFilter{TenantID: filter.TenantID}))
	}
	report := AnalysisReport{
		Source:         source,
		RetainedEvents: retained,
		MatchedEvents:  len(events),
		Dimensions:     make(map[AnalysisDimension][]AnalysisGroup),
	}
	setAnalysisWindow(&report.Window, events)
	callEvents := make([]AuditEvent, 0, len(events))
	latencies := make([]int64, 0, len(events))
	for _, event := range events {
		if event.Kind == AuditKindCall {
			callEvents = append(callEvents, event)
			if event.LatencyMS > 0 {
				latencies = append(latencies, event.LatencyMS)
			}
		}
	}
	for _, event := range callEvents {
		accumulateCall(&report, event)
	}
	report.P50LatencyMS = percentile(latencies, 0.50)
	report.P95LatencyMS = percentile(latencies, 0.95)
	report.Dimensions = aggregateDimensions(callEvents)
	report.Risks = analyzeRisks(callEvents, report)
	return report
}
func (l *AuditLog) UsageAnalysis(filter AuditFilter) AnalysisReport { return l.Analyze(filter) }
func (l *AuditLog) auditRetentionMetadata() (int, string) {
	l.mu.RLock()
	retained := len(l.ring)
	l.mu.RUnlock()
	l.fileMu.Lock()
	defer l.fileMu.Unlock()
	if l.file != nil {
		return retained, "memory_ring+jsonl"
	}
	return retained, "memory_ring"
}
func setAnalysisWindow(window *AnalysisWindow, events []AuditEvent) {
	for _, event := range events {
		if event.At.IsZero() {
			continue
		}
		if window.Start.IsZero() || event.At.Before(window.Start) {
			window.Start = event.At
		}
		if window.End.IsZero() || event.At.After(window.End) {
			window.End = event.At
		}
	}
}
func accumulateCall(report *AnalysisReport, event AuditEvent) {
	report.Calls++
	switch event.Outcome {
	case OutcomeAllowed:
		report.Allowed++
	case OutcomeDenied:
		report.Denied++
	case OutcomeError:
		report.Errors++
	}
	if report.Calls > 0 {
		report.SuccessRate = float64(report.Allowed) / float64(report.Calls)
	}
}
func aggregateDimensions(events []AuditEvent) map[AnalysisDimension][]AnalysisGroup {
	acc := make(map[AnalysisDimension]map[string]*analysisAccumulator)
	for _, event := range events {
		for dimension, key := range eventDimensionValues(event) {
			byKey := acc[dimension]
			if byKey == nil {
				byKey = make(map[string]*analysisAccumulator)
				acc[dimension] = byKey
			}
			group := byKey[key]
			if group == nil {
				group = &analysisAccumulator{AnalysisGroup: AnalysisGroup{Key: key}, reasons: map[string]int{}}
				byKey[key] = group
			}
			group.Calls++
			switch event.Outcome {
			case OutcomeAllowed:
				group.Allowed++
			case OutcomeDenied:
				group.Denied++
			case OutcomeError:
				group.Errors++
			}
			if event.LatencyMS > 0 {
				group.latencies = append(group.latencies, event.LatencyMS)
			}
			if event.Reason != "" {
				group.reasons[event.Reason]++
			}
		}
	}
	out := make(map[AnalysisDimension][]AnalysisGroup, len(acc))
	for dimension, byKey := range acc {
		groups := make([]AnalysisGroup, 0, len(byKey))
		for _, group := range byKey {
			group.SuccessRate = float64(group.Allowed) / float64(group.Calls)
			group.P50LatencyMS = percentile(group.latencies, 0.50)
			group.P95LatencyMS = percentile(group.latencies, 0.95)
			group.TopReasons = topReasons(group.reasons)
			groups = append(groups, group.AnalysisGroup)
		}
		sort.Slice(groups, func(i, j int) bool { return groups[i].Key < groups[j].Key })
		out[dimension] = groups
	}
	return out
}
func eventDimensionValues(event AuditEvent) map[AnalysisDimension]string {
	team := event.Team
	if team == "" {
		team = event.OrgID
	}
	workload := event.WorkloadID
	if workload == "" {
		workload = event.ClientProfile
	}
	return map[AnalysisDimension]string{
		AnalysisDimensionService: valueOrUnknown(event.Adapter), AnalysisDimensionAdapter: valueOrUnknown(event.Adapter),
		AnalysisDimensionUser: valueOrUnknown(event.UserID), AnalysisDimensionOrg: valueOrUnknown(event.OrgID),
		AnalysisDimensionDepartment: valueOrUnknown(event.OrgID), AnalysisDimensionTenant: valueOrUnknown(event.TenantID),
		AnalysisDimensionApplication: valueOrUnknown(event.ApplicationCode), AnalysisDimensionWorkload: valueOrUnknown(workload),
		AnalysisDimensionClientProfile: valueOrUnknown(event.ClientProfile), AnalysisDimensionTeam: valueOrUnknown(team),
		AnalysisDimensionWork: valueOrUnknown(event.Work), AnalysisDimensionCapability: valueOrUnknown(event.Capability),
		AnalysisDimensionTool:        valueOrUnknown(event.Tool),
		AnalysisDimensionSensitivity: valueOrUnknown(string(event.Sensitivity)),
	}
}
func analyzeRisks(calls []AuditEvent, report AnalysisReport) []AnalysisRisk {
	if len(calls) < DefaultAnalysisRiskMinSamples {
		return nil
	}
	risks := make([]AnalysisRisk, 0, 6)
	if float64(report.Denied)/float64(report.Calls) >= 0.50 {
		risks = append(risks, AnalysisRisk{"high_denied_rate", "high", "denied calls are unusually concentrated", report.Denied, float64(report.Denied) / float64(report.Calls)})
	}
	if float64(report.Errors)/float64(report.Calls) >= 0.25 {
		risks = append(risks, AnalysisRisk{"high_error_rate", "high", "call errors are unusually concentrated", report.Errors, float64(report.Errors) / float64(report.Calls)})
	}
	counts := map[string]int{}
	for _, event := range calls {
		if event.Outcome != OutcomeDenied && event.Outcome != OutcomeError {
			continue
		}
		if category := riskCategory(event); category != "" {
			counts[category]++
		}
	}
	for category, count := range counts {
		if count < DefaultAnalysisRiskMinSamples || float64(count)/float64(len(calls)) < 0.50 {
			continue
		}
		code := category + "_concentration"
		risks = append(risks, AnalysisRisk{code, "medium", category + " denials/errors are concentrated", count, float64(count) / float64(len(calls))})
	}
	sort.Slice(risks, func(i, j int) bool { return risks[i].Code < risks[j].Code })
	return risks
}
func riskCategory(event AuditEvent) string {
	reason := strings.ToLower(event.Reason)
	switch {
	case strings.Contains(reason, "approval"):
		return "approval"
	case strings.Contains(reason, "rate") || strings.Contains(reason, "ratelimit"):
		return "rate_limit"
	case strings.Contains(reason, "circuit"):
		return "circuit_open"
	case event.Kind == AuditKindUpstream || strings.Contains(reason, "upstream"):
		return "upstream_error"
	default:
		return ""
	}
}
func topReasons(reasons map[string]int) []AnalysisTopReason {
	out := make([]AnalysisTopReason, 0, len(reasons))
	for reason, count := range reasons {
		out = append(out, AnalysisTopReason{Reason: reason, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Reason < out[j].Reason
	})
	return out
}
func percentile(values []int64, fraction float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted))*fraction+0.999999999) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return float64(sorted[index])
}
func valueOrUnknown(value string) string {
	if strings.TrimSpace(value) == "" {
		return "unknown"
	}
	return value
}
