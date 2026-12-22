package mcp

import (
	"testing"
	"time"
)

func TestAnalyzeUsageAggregatesCallsAndDimensions(t *testing.T) {
	log, err := NewAuditLog(32, "")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	events := []AuditEvent{
		{At: base.Add(1 * time.Second), Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", UserID: "user-a", OrgID: "dept-a", Team: "team-a", Adapter: "memora", Tool: "search", ApplicationCode: "codex", ClientProfile: "research", Work: "retrieve", Capability: "memory", Sensitivity: SensitivityRead, LatencyMS: 10},
		{At: base.Add(2 * time.Second), Kind: AuditKindAuthz, Outcome: OutcomeDenied, TenantID: "tenant-a", UserID: "user-a", Adapter: "memora", Tool: "search", Reason: "approval_required"},
		{At: base.Add(3 * time.Second), Kind: AuditKindUpstream, Outcome: OutcomeError, TenantID: "tenant-a", UserID: "user-a", Adapter: "memora", Tool: "search", Reason: "upstream_error"},
		{At: base.Add(4 * time.Second), Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", UserID: "user-a", OrgID: "dept-a", Team: "team-a", Adapter: "memora", Tool: "search", ApplicationCode: "codex", ClientProfile: "research", Work: "retrieve", Capability: "memory", Sensitivity: SensitivityRead, LatencyMS: 20},
		{At: base.Add(5 * time.Second), Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", UserID: "user-a", OrgID: "dept-a", Team: "team-a", Adapter: "memora", Tool: "search", ApplicationCode: "codex", ClientProfile: "research", Work: "retrieve", Capability: "memory", Sensitivity: SensitivityRead, LatencyMS: 30},
		{At: base.Add(6 * time.Second), Kind: AuditKindCall, Outcome: OutcomeDenied, TenantID: "tenant-a", UserID: "user-b", OrgID: "dept-b", Team: "team-b", Adapter: "code", Tool: "write", ApplicationCode: "ci", ClientProfile: "build", Work: "mutate", Capability: "code", Sensitivity: SensitivityHigh, LatencyMS: 40, Reason: "approval_required"},
		{At: base.Add(7 * time.Second), Kind: AuditKindCall, Outcome: OutcomeError, TenantID: "tenant-a", UserID: "user-b", OrgID: "dept-b", Team: "team-b", Adapter: "code", Tool: "write", ApplicationCode: "ci", ClientProfile: "build", Work: "mutate", Capability: "code", Sensitivity: SensitivityHigh, LatencyMS: 50, Reason: "upstream_error"},
		// This event has the same request context as a call and must not add to calls.
		{At: base.Add(8 * time.Second), Kind: AuditKindUpstream, Outcome: OutcomeError, TenantID: "tenant-a", UserID: "user-b", Adapter: "code", Tool: "write", Reason: "upstream_error"},
		{At: base.Add(9 * time.Second), Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-b", UserID: "other", Adapter: "other", Tool: "other", LatencyMS: 999},
	}
	for _, event := range events {
		log.Record(event)
	}

	report := log.Analyze(AuditFilter{TenantID: "tenant-a"})
	if report.Calls != 5 || report.Allowed != 3 || report.Denied != 1 || report.Errors != 1 {
		t.Fatalf("totals = calls:%d allowed:%d denied:%d errors:%d, want 5/3/1/1", report.Calls, report.Allowed, report.Denied, report.Errors)
	}
	if report.SuccessRate != 0.6 {
		t.Fatalf("success rate = %v, want 0.6", report.SuccessRate)
	}
	if report.P50LatencyMS != 30 || report.P95LatencyMS != 50 {
		t.Fatalf("percentiles = p50:%v p95:%v, want 30/50", report.P50LatencyMS, report.P95LatencyMS)
	}
	if report.RetainedEvents != 8 {
		t.Fatalf("retained events = %d, want tenant-a retention count 8", report.RetainedEvents)
	}
	if report.MatchedEvents != 8 {
		t.Fatalf("matched events = %d, want 8", report.MatchedEvents)
	}
	if got := report.Dimensions[AnalysisDimensionService]; len(got) != 2 || got[0].Key != "code" || got[1].Key != "memora" {
		t.Fatalf("service groups = %#v, want sorted code/memora", got)
	}
	if got := report.Dimensions[AnalysisDimensionUser]; len(got) != 2 {
		t.Fatalf("user groups = %#v, want two users", got)
	}
	if got := report.Dimensions[AnalysisDimensionTool]; len(got) != 2 {
		t.Fatalf("tool groups = %#v, want two tools", got)
	}
	if report.Window.Start.IsZero() || report.Window.End.IsZero() || !report.Window.Start.Equal(base.Add(time.Second)) || !report.Window.End.Equal(base.Add(8*time.Second)) {
		t.Fatalf("window = %#v, want filtered event boundaries", report.Window)
	}
}

func TestAnalyzeUsageAppliesTenantAndDimensionFiltersBeforeAggregation(t *testing.T) {
	log, err := NewAuditLog(8, "")
	if err != nil {
		t.Fatal(err)
	}
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a", UserID: "alice", ApplicationCode: "app-a", ClientProfile: "profile-a", Work: "read", Capability: "memory", Tool: "search", Sensitivity: SensitivityRead})
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-b", UserID: "bob", ApplicationCode: "app-b", ClientProfile: "profile-b", Work: "write", Capability: "code", Tool: "edit", Sensitivity: SensitivityWrite})
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeDenied, TenantID: "tenant-a", UserID: "alice", ApplicationCode: "app-a", ClientProfile: "profile-a", Work: "read", Capability: "memory", Tool: "search", Sensitivity: SensitivityRead})

	report := log.Analyze(AuditFilter{TenantID: "tenant-a", UserID: "alice", ApplicationCode: "app-a", ClientProfile: "profile-a", Work: "read", Capability: "memory", Sensitivity: SensitivityRead})
	if report.Calls != 2 || report.Allowed != 1 || report.Denied != 1 {
		t.Fatalf("filtered totals = %#v, want 2/1/1", report)
	}
	if groups := report.Dimensions[AnalysisDimensionTenant]; len(groups) != 1 || groups[0].Key != "tenant-a" {
		t.Fatalf("tenant groups = %#v, want tenant-a only", groups)
	}
	if groups := report.Dimensions[AnalysisDimensionUser]; len(groups) != 1 || groups[0].Key != "alice" {
		t.Fatalf("user groups = %#v, want alice only", groups)
	}
}

func TestAnalyzeRetainedEventsRespectsTenantBoundary(t *testing.T) {
	log, err := NewAuditLog(8, "")
	if err != nil {
		t.Fatal(err)
	}
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-a"})
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "tenant-b"})

	report := log.Analyze(AuditFilter{TenantID: "tenant-a"})
	if report.RetainedEvents != 1 {
		t.Fatalf("retained events = %d, want one tenant-visible event", report.RetainedEvents)
	}
}

func TestAnalyzeUsageRiskFlagsRequireMinimumSample(t *testing.T) {
	log, err := NewAuditLog(16, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeDenied, TenantID: "tenant-a", Reason: "approval_required"})
	}
	lowSample := log.Analyze(AuditFilter{TenantID: "tenant-a"})
	if len(lowSample.Risks) != 0 {
		t.Fatalf("low sample risks = %#v, want none", lowSample.Risks)
	}
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeDenied, TenantID: "tenant-a", Reason: "approval_required"})
	log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeDenied, TenantID: "tenant-a", Reason: "rate_limited"})
	report := log.Analyze(AuditFilter{TenantID: "tenant-a"})
	if !hasRiskCode(report.Risks, "high_denied_rate") {
		t.Fatalf("risks = %#v, want high denied rate", report.Risks)
	}
	if !hasRiskCode(report.Risks, "approval_concentration") {
		t.Fatalf("risks = %#v, want approval concentration", report.Risks)
	}
}

func TestAnalyzeRisksUseCallEventsWhenDetailRowsArePresent(t *testing.T) {
	log, err := NewAuditLog(16, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		log.Record(AuditEvent{Kind: AuditKindCall, Outcome: OutcomeError, TenantID: "tenant-a", Reason: "upstream_error"})
		// The upstream row is a detail event for the same call and must not
		// double the safety sample count.
		log.Record(AuditEvent{Kind: AuditKindUpstream, Outcome: OutcomeError, TenantID: "tenant-a", Reason: "upstream_error"})
	}
	report := log.Analyze(AuditFilter{TenantID: "tenant-a"})
	for _, risk := range report.Risks {
		if risk.Code == "upstream_error_concentration" {
			if risk.Samples != 5 || risk.Ratio != 1 {
				t.Fatalf("upstream risk = %#v, want five call samples at ratio 1", risk)
			}
			return
		}
	}
	t.Fatalf("risks = %#v, want upstream error concentration", report.Risks)
}

func TestAnalyzeUsageEmptyWindowIsExplicit(t *testing.T) {
	log, err := NewAuditLog(8, "")
	if err != nil {
		t.Fatal(err)
	}
	report := log.UsageAnalysis(AuditFilter{TenantID: "tenant-a"})
	if report.Calls != 0 || report.MatchedEvents != 0 || report.SuccessRate != 0 {
		t.Fatalf("empty report = %#v, want zero totals", report)
	}
	if report.Source != "memory_ring" {
		t.Fatalf("source = %q, want memory_ring", report.Source)
	}
	if !report.Window.Start.IsZero() || !report.Window.End.IsZero() {
		t.Fatalf("empty window = %#v, want zero boundaries", report.Window)
	}
}

func hasRiskCode(risks []AnalysisRisk, code string) bool {
	for _, risk := range risks {
		if risk.Code == code {
			return true
		}
	}
	return false
}
