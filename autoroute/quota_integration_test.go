package autoroute

import (
	"context"
	"errors"
	"testing"
	"time"
)

// mockQuotaIntegration is a test mock for QuotaIntegration interface.
type mockQuotaIntegration struct {
	// reorderCalled tracks whether ReorderByQuotaAwareness was called
	reorderCalled bool
	// returnError when set, ReorderByQuotaAwareness returns this error
	returnError error
	// reorderedCandidates when set, ReorderByQuotaAwareness returns this list
	reorderedCandidates []ScoredCandidate
}

func (m *mockQuotaIntegration) ReorderByQuotaAwareness(
	ctx context.Context,
	candidates []ScoredCandidate,
	tenantID string,
) ([]ScoredCandidate, error) {
	m.reorderCalled = true
	if m.returnError != nil {
		return candidates, m.returnError
	}
	if m.reorderedCandidates != nil {
		return m.reorderedCandidates, nil
	}
	return candidates, nil
}

// simpleClassifier always returns the same classification for testing.
type simpleClassifier struct{}

func (simpleClassifier) Classify(ctx context.Context, sigs ClassificationSignals) (*Classification, error) {
	return &Classification{Primary: TaskCode, Confidence: 0.9, Classifier: "test"}, nil
}

func (simpleClassifier) Name() string { return "simple" }

// simpleIndex returns a fixed list of candidates.
type simpleIndex struct {
	candidates []ScoredCandidate
}

func (si *simpleIndex) Recommend(task TaskType, sigs ClassificationSignals, profile Profile, topN int) []ScoredCandidate {
	return si.candidates
}

func (si *simpleIndex) Snapshot() []Candidate {
	return []Candidate{}
}

func (si *simpleIndex) LastRefresh() time.Time {
	return time.Now()
}

// TestDecider_Decide_QuotaIntegration_Disabled verifies that when quotaIntegration is nil,
// candidates pass through unchanged (backward compatible behavior, REQ-08).
func TestDecider_Decide_QuotaIntegration_Disabled(t *testing.T) {
	// Setup: decider without quota integration (nil)
	idx := &simpleIndex{
		candidates: []ScoredCandidate{
			{Candidate: Candidate{CanonicalName: "gpt-4", CredentialID: 1}},
			{Candidate: Candidate{CanonicalName: "claude-3", CredentialID: 2}},
		},
	}

	decider := NewDecider(simpleClassifier{}, nil, idx, nil)
	decider.quotaIntegration = nil // Explicitly set to nil (quota integration disabled)

	// Execute
	ctx := context.Background()
	decision, err := decider.Decide(ctx, ClassificationSignals{}, 123, "", "", "")

	// Verify: no error, decision returned
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if decision == nil {
		t.Fatal("expected decision, got nil")
	}

	// Verify: candidates present
	if len(decision.CandidatesTopN) == 0 {
		t.Error("expected candidates, got empty list")
	}
}

// TestDecider_Decide_QuotaIntegration_Enabled verifies that when quotaIntegration is set,
// ReorderByQuotaAwareness is called and candidates are reordered (REQ-06, REQ-07).
func TestDecider_Decide_QuotaIntegration_Enabled(t *testing.T) {
	// Setup: mock candidates (original order: gpt-4, claude-3, deepseek-v3)
	originalCandidates := []ScoredCandidate{
		{Candidate: Candidate{CanonicalName: "gpt-4", CredentialID: 1}},
		{Candidate: Candidate{CanonicalName: "claude-3", CredentialID: 2}},
		{Candidate: Candidate{CanonicalName: "deepseek-v3", CredentialID: 3}},
	}

	// Setup: reordered candidates (quota-aware order: deepseek-v3, gpt-4, claude-3)
	reorderedCandidates := []ScoredCandidate{
		{Candidate: Candidate{CanonicalName: "deepseek-v3", CredentialID: 3}},
		{Candidate: Candidate{CanonicalName: "gpt-4", CredentialID: 1}},
		{Candidate: Candidate{CanonicalName: "claude-3", CredentialID: 2}},
	}

	idx := &simpleIndex{candidates: originalCandidates}
	mockQuota := &mockQuotaIntegration{reorderedCandidates: reorderedCandidates}

	decider := NewDecider(simpleClassifier{}, nil, idx, nil)
	decider.quotaIntegration = mockQuota // Quota integration enabled
	decider.TenantResolver = func(apiKeyID int) string { return "test-tenant" }

	// Execute
	ctx := context.Background()
	decision, err := decider.Decide(ctx, ClassificationSignals{}, 123, "", "", "")

	// Verify: no error
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Verify: ReorderByQuotaAwareness was called
	if !mockQuota.reorderCalled {
		t.Error("expected ReorderByQuotaAwareness to be called, but it wasn't")
	}

	// Verify: candidates are reordered (deepseek-v3 should be first)
	if len(decision.CandidatesTopN) == 0 {
		t.Fatal("expected candidates, got empty list")
	}
	if decision.CandidatesTopN[0].Candidate.CanonicalName != "deepseek-v3" {
		t.Errorf("expected first candidate to be deepseek-v3 (quota-aware order), got %s",
			decision.CandidatesTopN[0].Candidate.CanonicalName)
	}
}

// TestDecider_Decide_QuotaIntegration_ErrorHandling verifies graceful degradation
// when quota integration returns an error (REQ-08).
func TestDecider_Decide_QuotaIntegration_ErrorHandling(t *testing.T) {
	// Setup: mock candidates
	candidates := []ScoredCandidate{
		{Candidate: Candidate{CanonicalName: "gpt-4", CredentialID: 1}},
		{Candidate: Candidate{CanonicalName: "claude-3", CredentialID: 2}},
	}

	idx := &simpleIndex{candidates: candidates}
	mockQuota := &mockQuotaIntegration{
		returnError: errors.New("database connection failed"),
	}

	decider := NewDecider(simpleClassifier{}, nil, idx, nil)
	decider.quotaIntegration = mockQuota // Quota integration with error
	decider.TenantResolver = func(apiKeyID int) string { return "test-tenant" }

	// Execute
	ctx := context.Background()
	decision, err := decider.Decide(ctx, ClassificationSignals{}, 123, "", "", "")

	// Verify: no error (graceful degradation, REQ-08)
	if err != nil {
		t.Fatalf("expected no error (graceful degradation), got %v", err)
	}

	// Verify: ReorderByQuotaAwareness was called
	if !mockQuota.reorderCalled {
		t.Error("expected ReorderByQuotaAwareness to be called")
	}

	// Verify: decision returned with original order (fallback behavior)
	if len(decision.CandidatesTopN) == 0 {
		t.Fatal("expected candidates, got empty list")
	}
	// Original order preserved (gpt-4 first)
	if decision.CandidatesTopN[0].Candidate.CanonicalName != "gpt-4" {
		t.Errorf("expected first candidate to be gpt-4 (original order), got %s",
			decision.CandidatesTopN[0].Candidate.CanonicalName)
	}
}
