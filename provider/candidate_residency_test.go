package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCandidateQuerySQL_CarriesResidency(t *testing.T) {
	q := candidateQuerySQL()
	if !strings.Contains(q, "COALESCE(mc.residency, 'unknown') AS _mc_residency") {
		t.Fatal("matched CTE must project models_canonical.residency as _mc_residency (COALESCE for LEFT JOIN NULL)")
	}
	if !strings.Contains(q, "COALESCE(mo._mc_residency, 'unknown') AS residency") {
		t.Fatal("outer candidate SELECT must project mo._mc_residency as residency")
	}
	// The outer query reads FROM matched mo; mc.* is only reachable inside the CTE.
	outer := q[strings.Index(q, "FROM matched mo"):]
	if strings.Contains(outer, "mc.residency") {
		t.Fatal("outer query must not reference mc.residency directly — carry it through the matched CTE")
	}
	if _, ok := candidateQuerySQLWithoutCacheSignal(); !ok {
		t.Fatal("degraded (without chr) candidate SQL derivation must stay applicable after the residency projection")
	}

	hq, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")
	if !strings.Contains(hq, "COALESCE(mc.residency, 'unknown') AS residency") {
		t.Fatal("half-open fallback query must project residency like the normal candidate path")
	}
}

func TestCandidateResidencyScan_Binding(t *testing.T) {
	src := readProviderFile(t, "client.go")

	// Main candidate scan: residency is scanned right after modelFamily.
	fnAt := strings.Index(src, "func (c *Client) loadCandidatesByModalityDB(")
	if fnAt < 0 {
		t.Fatal("loadCandidatesByModalityDB not found")
	}
	body := src[fnAt:]
	scanAt := strings.Index(body, "if err := rows.Scan(")
	if scanAt < 0 {
		t.Fatal("main candidate row scan not found")
	}
	scanEnd := strings.Index(body[scanAt:], "); err != nil {")
	if scanEnd < 0 {
		t.Fatal("main candidate row scan terminator not found")
	}
	scanList := body[scanAt : scanAt+scanEnd]
	familyAt := strings.Index(scanList, "&modelFamily,")
	residencyAt := strings.Index(scanList, "&cand.Residency,")
	if familyAt < 0 || residencyAt < 0 || residencyAt < familyAt {
		t.Fatal("main candidate scan must bind &cand.Residency after &modelFamily (order must match the SELECT)")
	}

	// Half-open scan: residency is the last projected column, so it must be
	// the last scan destination.
	halfAt := strings.Index(src, "func (c *Client) loadHalfOpenFallback(")
	if halfAt < 0 {
		t.Fatal("loadHalfOpenFallback not found")
	}
	halfBody := src[halfAt:]
	halfScanAt := strings.Index(halfBody, "QueryRow(ctx, query, args...).Scan(")
	if halfScanAt < 0 {
		t.Fatal("half-open scan not found")
	}
	halfScanEnd := strings.Index(halfBody[halfScanAt:], "\n\t)")
	if halfScanEnd < 0 {
		t.Fatal("half-open scan terminator not found")
	}
	halfScan := halfBody[halfScanAt : halfScanAt+halfScanEnd]
	lastDest := ""
	for _, line := range strings.Split(halfScan, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "&") {
			lastDest = strings.TrimSuffix(trimmed, ",")
		}
	}
	if lastDest != "&cand.Residency" {
		t.Fatalf("half-open scan last destination = %q, want &cand.Residency (must match the SELECT column order)", lastDest)
	}
}

func TestFilterCandidatesByEgress_AllowAndBlock(t *testing.T) {
	cands := []Candidate{
		{CredentialID: 1, RawModel: "ext", Residency: "overseas"},
		{CredentialID: 2, RawModel: "local", Residency: "local"},
	}
	ctx := context.Background()

	allowed := filterCandidatesByEgress(ctx,
		func(context.Context, string, Candidate) CandidateEgressDecision {
			return CandidateEgressDecision{Allow: true, Action: "allow"}
		},
		"m", "", "t", "", cands, nil, 0)
	if len(allowed) != 2 {
		t.Fatalf("allow-all gate must keep both candidates, got %d", len(allowed))
	}

	blocked := filterCandidatesByEgress(ctx,
		func(_ context.Context, _ string, c Candidate) CandidateEgressDecision {
			return CandidateEgressDecision{Allow: c.Residency == "local", Action: "block"}
		},
		"m", "", "t", "", cands, nil, 0)
	if len(blocked) != 1 || blocked[0].CredentialID != 2 {
		t.Fatalf("gate must keep only the local candidate, got %+v", blocked)
	}

	none := filterCandidatesByEgress(ctx,
		func(context.Context, string, Candidate) CandidateEgressDecision {
			return CandidateEgressDecision{Allow: false, Action: "block"}
		},
		"m", "", "t", "", cands, nil, 0)
	if len(none) != 0 {
		t.Fatalf("block-all gate must return no candidates, got %+v", none)
	}
}

func TestFilterCandidatesByEgress_RouteLocalResolvesApprovedModel(t *testing.T) {
	ctx := context.Background()
	overseas := []Candidate{{CredentialID: 1, RawModel: "gpt-4o", Residency: "overseas"}}

	var resolvedModel string
	resolve := func(_ context.Context, model, profile, tenantID, modality string) ([]Candidate, error) {
		resolvedModel = model
		if profile != "p" || tenantID != "bank-tenant" || modality != "text" {
			t.Fatalf("route_local resolve args drifted: profile=%q tenant=%q modality=%q", profile, tenantID, modality)
		}
		return []Candidate{{CredentialID: 7, RawModel: "qwen-bank", Residency: "local"}}, nil
	}
	gate := func(_ context.Context, _ string, c Candidate) CandidateEgressDecision {
		if c.Residency == "local" {
			return CandidateEgressDecision{Allow: true, Action: "allow"}
		}
		return CandidateEgressDecision{Allow: false, RouteLocalModel: "local-qwen-bank", Action: "route_local"}
	}

	got := filterCandidatesByEgress(ctx, gate, "gpt-4o", "p", "bank-tenant", "text", overseas, resolve, 0)
	if resolvedModel != "local-qwen-bank" {
		t.Fatalf("resolver model = %q, want local-qwen-bank", resolvedModel)
	}
	if len(got) != 1 || got[0].CredentialID != 7 || got[0].Residency != "local" {
		t.Fatalf("route_local must yield the approved local candidates, got %+v", got)
	}
}

func TestFilterCandidatesByEgress_RouteLocalUnavailableFailsClosed(t *testing.T) {
	ctx := context.Background()
	overseas := []Candidate{{CredentialID: 1, RawModel: "gpt-4o", Residency: "overseas"}}
	gate := func(context.Context, string, Candidate) CandidateEgressDecision {
		return CandidateEgressDecision{Allow: false, RouteLocalModel: "local-qwen-bank"}
	}

	cases := []struct {
		name    string
		resolve candidateEgressResolver
	}{
		{"resolver_error", func(context.Context, string, string, string, string) ([]Candidate, error) {
			return nil, errors.New("db down")
		}},
		{"resolver_empty", func(context.Context, string, string, string, string) ([]Candidate, error) {
			return nil, nil
		}},
		{"local_also_denied", func(context.Context, string, string, string, string) ([]Candidate, error) {
			// Mislabeled local target: the gate denies it too. No second retry.
			return []Candidate{{CredentialID: 9, RawModel: "local", Residency: "unknown"}}, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := filterCandidatesByEgress(ctx, gate, "gpt-4o", "", "bank-tenant", "", overseas, tc.resolve, 0)
			if len(got) != 0 {
				t.Fatalf("unusable route_local destination must fail closed (empty), got %+v", got)
			}
		})
	}
}

func TestFilterCandidatesByEgress_LocalRetryDoesNotRecurse(t *testing.T) {
	ctx := context.Background()
	overseas := []Candidate{{CredentialID: 1, RawModel: "gpt-4o", Residency: "overseas"}}
	calls := 0
	resolve := func(context.Context, string, string, string, string) ([]Candidate, error) {
		calls++
		return []Candidate{{CredentialID: 9, RawModel: "local", Residency: "unknown"}}, nil
	}
	gate := func(context.Context, string, Candidate) CandidateEgressDecision {
		return CandidateEgressDecision{Allow: false, RouteLocalModel: "local-qwen-bank"}
	}
	got := filterCandidatesByEgress(ctx, gate, "gpt-4o", "", "t", "", overseas, resolve, 0)
	if len(got) != 0 || calls != 1 {
		t.Fatalf("local retry must happen exactly once and fail closed: got=%+v calls=%d", got, calls)
	}
}

type fakeCandidateFallback struct {
	cands []Candidate
}

func (f *fakeCandidateFallback) Enabled() bool { return true }
func (f *fakeCandidateFallback) GetCandidates(context.Context, string, string, string) ([]Candidate, *Policy, error) {
	return f.cands, DefaultPolicy(), nil
}
func (f *fakeCandidateFallback) GetCandidatesByModality(context.Context, string, string, string, string) ([]Candidate, *Policy, error) {
	return f.cands, DefaultPolicy(), nil
}
func (f *fakeCandidateFallback) ModelKnown(context.Context, string) bool { return true }
func (f *fakeCandidateFallback) ModelModalityMismatch(context.Context, string, string, string, string) (*ModalityMismatch, error) {
	return nil, nil
}

func TestGetCandidates_AppliesEgressGateOutsideCache(t *testing.T) {
	ctx := context.Background()
	client := NewClient() // dbPool nil ⇒ lite fallback path
	client.SetCandidateFallback(&fakeCandidateFallback{cands: []Candidate{
		{CredentialID: 1, RawModel: "ext-model", Residency: "overseas"},
		{CredentialID: 2, RawModel: "local-model", Residency: "local"},
	}})
	t.Cleanup(func() {
		client.SetCandidateFallback(nil)
		SetCandidateEgressGate(nil)
	})

	SetCandidateEgressGate(func(_ context.Context, _ string, c Candidate) CandidateEgressDecision {
		if c.Residency == "overseas" {
			return CandidateEgressDecision{Allow: false, Action: "block"}
		}
		return CandidateEgressDecision{Allow: true, Action: "allow"}
	})

	cands, _, err := client.GetCandidates(ctx, "m", "", "bank-tenant")
	if err != nil {
		t.Fatalf("GetCandidates: %v", err)
	}
	if len(cands) != 1 || cands[0].Residency != "local" {
		t.Fatalf("GetCandidates must apply the egress gate, got %+v", cands)
	}

	cands, _, err = client.GetCandidatesByModality(ctx, "m", "", "bank-tenant", "text")
	if err != nil {
		t.Fatalf("GetCandidatesByModality: %v", err)
	}
	if len(cands) != 1 || cands[0].Residency != "local" {
		t.Fatalf("GetCandidatesByModality must apply the egress gate, got %+v", cands)
	}

	// Removing the gate restores the unfiltered candidate pool immediately.
	SetCandidateEgressGate(nil)
	cands, _, err = client.GetCandidates(ctx, "m", "", "bank-tenant")
	if err != nil {
		t.Fatalf("GetCandidates after gate removal: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("gate removal must restore all candidates, got %+v", cands)
	}
}

func TestGetProbeCandidates_CarriesResidencyAndAppliesGate(t *testing.T) {
	src := readProviderFile(t, "client.go")
	fnAt := strings.Index(src, "func (c *Client) GetProbeCandidates(")
	if fnAt < 0 {
		t.Fatal("GetProbeCandidates not found")
	}
	// The next top-level func marks the end of GetProbeCandidates.
	rest := src[fnAt+len("func (c *Client) GetProbeCandidates("):]
	nextAt := strings.Index(rest, "\nfunc ")
	body := src[fnAt:]
	if nextAt >= 0 {
		body = src[fnAt : fnAt+len("func (c *Client) GetProbeCandidates(")+nextAt]
	}
	if !strings.Contains(body, "COALESCE(mc.residency, 'unknown')") {
		t.Fatal("GetProbeCandidates SQL must project models_canonical.residency (probe path must carry the egress fact)")
	}
	if !strings.Contains(body, "&candidate.Residency") {
		t.Fatal("GetProbeCandidates scan must bind residency")
	}
	if !strings.Contains(body, "applyCandidateEgressGate(") {
		t.Fatal("GetProbeCandidates must apply the P5 candidate egress gate (no ungated probe path)")
	}
}
