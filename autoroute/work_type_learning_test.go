package autoroute

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestWorkTypeLearningMatchesOnlyPreciseEnabledKeys(t *testing.T) {
	store := NewWorkTypeRouteStore(nil)
	store.snapshot.Store(&wtRouteSnapshot{
		workTypeL1: map[string]string{"review": "code", "generate": "code", "support": "chat"},
		workTypePrompts: map[string]workTypePromptRules{
			"review":   {label: "代码审查", keywords: []string{"review", "代码审查"}},
			"generate": {keywords: []string{"generate"}},
			"support":  {keywords: []string{"contact support"}},
			"disabled": {keywords: []string{"deprecated keyword"}},
		},
	})
	decider := &Decider{workTypeRouteStore: store}
	for _, tc := range []struct{ key, prompt, want string }{
		{" review ", "Generate code", "review"},
		{"disabled", "", ""},
		{"", "Please REVIEW the patch", "review"},
		{"", "请完成代码审查", "review"},
		{"", "The reviewer is offline", ""},
		{"", "Generate a patch for review", ""},
		{"", "Please use the deprecated keyword", ""},
	} {
		if got := decider.MatchWorkType(tc.key, tc.prompt); got != tc.want {
			t.Errorf("work type for %q, %q = %q, want %q", tc.key, tc.prompt, got, tc.want)
		}
	}
}

func newWorkTypeLearningTestDecider(curated bool) *Decider {
	idx := newV2Index([]Candidate{
		{CredentialID: 1, CanonicalID: 1, CanonicalName: "ordinary", Tags: []string{"code"}, SuccessRate: 0.99},
		{CredentialID: 2, CanonicalID: 2, CanonicalName: "learned", Tags: []string{"code"}, SuccessRate: 0.95},
	})
	store := NewWorkTypeRouteStore(nil)
	snapshot := &wtRouteSnapshot{
		workTypeL1:    map[string]string{"review": "code", "generate": "code"},
		byWorkTypeKey: make(map[string][]WorkTypeRoute),
	}
	if curated {
		snapshot.byWorkTypeKey["review"] = []WorkTypeRoute{{CanonicalName: "ordinary", Tier: "primary"}}
	}
	store.snapshot.Store(snapshot)
	store.learning.Store(&workTypeLearningSnapshot{
		candidates: map[string][]WorkTypeLearningCandidate{"review": {{CanonicalName: "learned"}}},
		loadedAt:   time.Now(),
	})
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())
	decider.SetWorkTypeRouteStore(store)
	return decider
}

func TestWorkTypeLearningKeepsSessionCacheIndependentOfLearnedChoices(t *testing.T) {
	old := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true, UseCacheRevalidation: true})
	defer SetGlobalFeatureFlagsForTest(old)

	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			d := newWorkTypeLearningTestDecider(false)
			d.intentCache.Put("session", CachedIntent{
				WorkType: "review", TaskType: TaskCode, ChosenModel: "ordinary", CredentialID: 1,
			})
			decide := d.Decide
			if version == "v2" {
				decide = d.DecideV2
			}
			ctx := WithWorkType(context.Background(), "review")
			choice, err := decide(ctx, ClassificationSignals{}, 0, "", "", "session")
			if err != nil {
				t.Fatal(err)
			}
			if choice.ChosenModel != "learned" || choice.CacheReused {
				t.Fatalf("enabled exact work type did not learn for existing session: %+v", choice)
			}
			if cached, ok := d.intentCache.Get("session"); !ok || cached.ChosenModel != "ordinary" {
				t.Fatalf("learning changed the session cache: %+v, present=%t", cached, ok)
			}

			_, err = decide(WithWorkType(context.Background(), "generate"), ClassificationSignals{}, 0, "", "", "sibling-session")
			if err != nil {
				t.Fatal(err)
			}
			if cached, ok := d.intentCache.Get("sibling-session"); !ok || cached.WorkType != "generate" {
				t.Fatalf("same-L1 sibling lost ordinary caching: %+v, present=%t", cached, ok)
			}

			d.workTypeRouteStore.learning.Store(nil)
			choice, err = decide(ctx, ClassificationSignals{}, 0, "", "", "session")
			if err != nil || choice.ChosenModel != "ordinary" {
				t.Fatalf("disabled learning leaked into same session: %+v, error %v", choice, err)
			}
		})
	}
}

func TestWorkTypeLearningKeepsCanonicalFailoverWithOptionalTierSelector(t *testing.T) {
	old := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true, EnableTierSelection: true})
	defer SetGlobalFeatureFlagsForTest(old)

	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			d := newWorkTypeLearningTestDecider(true)
			d.SetTierSelector(NewTierSelector(nil, true))
			decide := d.Decide
			if version == "v2" {
				decide = d.DecideV2
			}
			ctx := WithWorkType(context.Background(), "review")
			choice, err := decide(ctx, ClassificationSignals{}, 0, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			if choice.ChosenModel != "ordinary" || choice.Tier == "" ||
				!slices.Equal(choice.TierFailoverModels, []string{"ordinary", "learned"}) {
				t.Fatalf("configured model and learned alternative must remain ordered with tier metadata: %+v", choice)
			}
		})
	}
}

func TestWorkTypeLearningUsesExactLearnedRoutesBeforeSiblingDefaults(t *testing.T) {
	old := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(old)

	d := newWorkTypeLearningTestDecider(false)
	snapshot := d.workTypeRouteStore.current()
	siblingRoutes := []WorkTypeRoute{{WorkTypeKey: "generate", L1TaskType: "code", CanonicalName: "ordinary", Tier: "primary"}}
	snapshot.byWorkTypeKey["generate"] = siblingRoutes
	snapshot.byTaskType = map[string][]WorkTypeRoute{"code": siblingRoutes}

	ctx := WithWorkType(context.Background(), "review")
	choice, err := d.DecideV2(ctx, ClassificationSignals{}, 0, "", "", "")
	if err != nil || choice.ChosenModel != "learned" ||
		!slices.Equal(choice.TierFailoverModels, []string{"learned"}) {
		t.Fatalf("exact learned routes were ranked behind a sibling's L1 routes: %+v, error %v", choice, err)
	}

	if !d.HasWorkTypeRoutes("review") || !d.HasWorkTypeRoutes("generate") {
		t.Fatal("exact learned and exact curated routes must both report an active policy")
	}

	d.workTypeRouteStore.learning.Store(nil)
	if d.HasWorkTypeRoutes("review") {
		t.Fatal("sibling L1 routes do not constitute an exact policy")
	}
	if allocations := testing.AllocsPerRun(20, func() { d.HasWorkTypeRoutes("review") }); allocations != 0 {
		t.Fatalf("empty exact policies allocated %f times per lookup", allocations)
	}
	choice, err = d.DecideV2(ctx, ClassificationSignals{}, 0, "", "", "")
	if err != nil || choice.ChosenModel != "ordinary" {
		t.Fatalf("exact key with no policy did not return to L1 fallback: %+v, error %v", choice, err)
	}
}
