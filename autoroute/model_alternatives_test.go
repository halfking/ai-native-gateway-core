package autoroute

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestRecommendModelAlternativesUsesRecommendV2AndExcludesTried(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	idx := &Index{
		entries: []Candidate{
			{CredentialID: 1, CanonicalID: 1, CanonicalName: "claude-sonnet-4-5", Tags: []string{"code"}, SuccessRate: 0.99},
			{CredentialID: 2, CanonicalID: 2, CanonicalName: "claude-opus-4-8", Tags: []string{"code"}, SuccessRate: 0.95},
		},
		lastRefresh: time.Now(),
	}
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())

	got, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task:         TaskCode,
		Profile:      ProfileSmart,
		InitialModel: "claude-sonnet-4-5",
		TriedModels:  []string{"claude-sonnet-4-5"},
	})
	if err != nil {
		t.Fatalf("RecommendModelAlternatives: %v", err)
	}
	if want := []string{"claude-opus-4-8"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("alternatives = %v, want %v", got, want)
	}
}

func TestRecommendModelAlternativesRejectsQualityDowngradeAndUnknownQuality(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	idx := &Index{entries: []Candidate{
		{CredentialID: 1, CanonicalID: 1, CanonicalName: "claude-opus-4-8", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 2, CanonicalID: 2, CanonicalName: "gpt-3.5-turbo", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 3, CanonicalID: 3, CanonicalName: "unknown-premium-model", Tags: []string{"code"}, SuccessRate: 0.99},
	}, lastRefresh: time.Now()}
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())

	_, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task: TaskCode, Profile: ProfileSmart, InitialModel: "claude-opus-4-8",
		TriedModels: []string{"claude-opus-4-8"},
	})
	if err != ErrNoCandidates {
		t.Fatalf("error = %v, want ErrNoCandidates", err)
	}
}

func TestRecommendModelAlternativesRequiresTaskCapability(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	idx := &Index{entries: []Candidate{
		{CredentialID: 1, CanonicalID: 1, CanonicalName: "claude-sonnet-4-5", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 2, CanonicalID: 2, CanonicalName: "claude-opus-4-8", Tags: []string{"creative"}, SuccessRate: 0.99},
	}, lastRefresh: time.Now()}
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())

	_, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task: TaskCode, Profile: ProfileSmart, InitialModel: "claude-sonnet-4-5",
		TriedModels: []string{"claude-sonnet-4-5"},
	})
	if err != ErrNoCandidates {
		t.Fatalf("error = %v, want ErrNoCandidates", err)
	}
}

func TestRecommendModelAlternativesPrefersTaskCandidateListOrder(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	idx := &Index{entries: []Candidate{
		{CredentialID: 1, CanonicalID: 1, CanonicalName: "claude-sonnet-4-5", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 2, CanonicalID: 2, CanonicalName: "claude-opus-4-8", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 3, CanonicalID: 3, CanonicalName: "claude-opus-4-6", Tags: []string{"code"}, SuccessRate: 0.99},
	}, lastRefresh: time.Now()}
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())

	got, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task:            TaskCode,
		Profile:         ProfileSmart,
		InitialModel:    "claude-sonnet-4-5",
		TriedModels:     []string{"claude-sonnet-4-5"},
		PreferredModels: []string{"claude-opus-4-6", "claude-opus-4-8"},
	})
	if err != nil {
		t.Fatalf("RecommendModelAlternatives: %v", err)
	}
	if want := []string{"claude-opus-4-6", "claude-opus-4-8"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("alternatives = %v, want task candidate order %v", got, want)
	}
}

// R73 审计 E3 回归钉：整池无任务词表时（untagged 线上库），
// TaskMatchScore<=0 过滤必须跳过，建议列表不得 fail-closed 成
// ErrNoCandidates（非 chat 任务 503 建议位恒空的复发形态）。
func TestRecommendModelAlternatives_AbsentVocabularyKeepsSuggestions(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	idx := &Index{
		entries: []Candidate{
			{CredentialID: 1, CanonicalID: 1, CanonicalName: "claude-sonnet-4-5", SuccessRate: 0.99},
			{CredentialID: 2, CanonicalID: 2, CanonicalName: "claude-opus-4-8", SuccessRate: 0.95},
		},
		lastRefresh: time.Now(),
	}
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())

	got, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task:         TaskCode,
		Profile:      ProfileSmart,
		InitialModel: "claude-sonnet-4-5",
		TriedModels:  []string{"claude-sonnet-4-5"},
	})
	if err != nil {
		t.Fatalf("alternatives with absent vocabulary: %v", err)
	}
	if want := []string{"claude-opus-4-8"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("alternatives = %v, want %v", got, want)
	}
}

func TestRecommendModelAlternativesFindsLearnedTierOutsideHotModels(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	const primary = "claude-sonnet-4-5"
	const learned = "claude-opus-4-8"
	idx := newV2Index([]Candidate{
		{CredentialID: 1, CanonicalID: 1, CanonicalName: primary, Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 2, CanonicalID: 2, CanonicalName: "claude-opus-4-6", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 3, CanonicalID: 3, CanonicalName: "gpt-5.4", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 4, CanonicalID: 4, CanonicalName: learned, Tags: []string{"code"}, SuccessRate: 0.95},
	})
	idx.hotCanonicals = []int{1, 2, 3}
	idx.hotCanonicalsTS = time.Now()
	idx.hotCanonicalsTTL = time.Minute
	store := NewWorkTypeRouteStore(nil)
	store.snapshot.Store(&wtRouteSnapshot{
		workTypeL1:    map[string]string{"code_review": "code"},
		byWorkTypeKey: map[string][]WorkTypeRoute{"code_review": {{CanonicalName: primary, Tier: "primary"}}},
	})
	store.learning.Store(&workTypeLearningSnapshot{
		candidates: map[string][]WorkTypeLearningCandidate{"code_review": {{CanonicalName: learned}}},
		loadedAt:   time.Now(),
	})
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())
	decider.SetWorkTypeRouteStore(store)

	ctx := WithWorkType(context.Background(), "code_review")
	admission, err := decider.DecideV2(ctx, ClassificationSignals{}, 0, "", "", "")
	if err != nil || !reflect.DeepEqual(admission.TierFailoverModels, []string{primary, learned}) {
		t.Fatalf("admission plan = %+v, error %v", admission, err)
	}
	req := ModelAlternativeRequest{
		Task: TaskCode, WorkType: "code_review", InitialModel: primary,
		TriedModels: []string{primary}, PreferredModels: admission.TierFailoverModels,
	}
	got, err := decider.RecommendModelAlternatives(ctx, req)
	if err != nil || !reflect.DeepEqual(got, []string{learned}) {
		t.Fatalf("alternatives after primary exhaustion = %v, error %v", got, err)
	}

	decider.SetOverrideStore(newStoreWith(Override{TaskType: "code", Profile: "smart", Mode: OverrideBan, ModelChosen: learned}))
	got, err = decider.RecommendModelAlternatives(ctx, req)
	if len(got) != 0 || err != ErrNoCandidates {
		t.Fatalf("a post-admission ban must stop the learned fallback: %v, error %v", got, err)
	}
}
