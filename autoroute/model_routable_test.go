package autoroute

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestDeciderModelRoutable_RejectsStaleSnapshotThatSaysAvailable pins the
// 2026-12-28 audit fix: ModelRoutable must not trust the 5-minute
// credential_model_index snapshot. When the snapshot still lists the model as
// available but the live availability filter rejects every binding, failback
// must be refused (otherwise every request switches to a dead original model
// and immediately has to fall back again).
//
// Negative control: the old implementation returned HasRoutableModel() == true
// here, which would make this test fail.
func TestDeciderModelRoutable_RejectsStaleSnapshotThatSaysAvailable(t *testing.T) {
	idx := NewIndex()
	idx.entries = []Candidate{{
		CredentialID:      42,
		CanonicalName:     "model-stale-live",
		UnavailableReason: "", // snapshot (up to 5 min old) still says available
	}}
	idx.modelBindingsLoader = func(context.Context, string) ([]Candidate, error) {
		return []Candidate{{CredentialID: 42, CanonicalName: "model-stale-live"}}, nil
	}
	idx.availabilityFilter = func(context.Context, *pgxpool.Pool, []Candidate) ([]Candidate, error) {
		return nil, nil // live gate says: no routable binding
	}

	d := &Decider{index: idx}
	if d.ModelRoutable(context.Background(), "model-stale-live") {
		t.Fatal("ModelRoutable must be false when the live availability filter rejects all bindings")
	}
	if !idx.HasRoutableModel("model-stale-live") {
		t.Fatal("negative control: snapshot helper should still report true")
	}
}

// TestDeciderModelRoutable_AcceptsLiveRecoveredWhenSnapshotIsStale pins the
// mirror case: after recovery the snapshot may have dropped the model or
// marked it unavailable for up to 5 minutes; the live probe must still allow
// switch-back immediately.
func TestDeciderModelRoutable_AcceptsLiveRecoveredWhenSnapshotIsStale(t *testing.T) {
	cases := []struct {
		name    string
		entries []Candidate
	}{
		{name: "snapshot dropped model entirely", entries: nil},
		{
			name: "snapshot still marks binding unavailable",
			entries: []Candidate{{
				CredentialID:      42,
				CanonicalName:     "model-recovered",
				UnavailableReason: "binding_unavailable",
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := NewIndex()
			idx.entries = tc.entries
			idx.modelBindingsLoader = func(context.Context, string) ([]Candidate, error) {
				return []Candidate{{CredentialID: 42, CanonicalName: "model-recovered"}}, nil
			}
			idx.availabilityFilter = func(_ context.Context, _ *pgxpool.Pool, all []Candidate) ([]Candidate, error) {
				return all, nil // live gate: routable again
			}
			d := &Decider{index: idx}
			if !d.ModelRoutable(context.Background(), "model-recovered") {
				t.Fatal("ModelRoutable must be true once the live filter says the model is routable")
			}
			if idx.HasRoutableModel("model-recovered") {
				t.Fatal("negative control: stale snapshot helper should report false")
			}
		})
	}
}

// TestDeciderModelRoutable_FailsClosedOnLookupOrFilterErrors pins failure
// semantics: unverifiable availability must never trigger failback.
func TestDeciderModelRoutable_FailsClosedOnLookupOrFilterErrors(t *testing.T) {
	t.Run("binding lookup error", func(t *testing.T) {
		idx := NewIndex()
		idx.modelBindingsLoader = func(context.Context, string) ([]Candidate, error) {
			return nil, errors.New("db unavailable")
		}
		if (&Decider{index: idx}).ModelRoutable(context.Background(), "model-a") {
			t.Fatal("lookup error must fail closed")
		}
	})

	t.Run("availability filter error", func(t *testing.T) {
		idx := NewIndex()
		idx.modelBindingsLoader = func(context.Context, string) ([]Candidate, error) {
			return []Candidate{{CredentialID: 42, CanonicalName: "model-a"}}, nil
		}
		idx.availabilityFilter = func(context.Context, *pgxpool.Pool, []Candidate) ([]Candidate, error) {
			return nil, errors.New("sql timeout")
		}
		if (&Decider{index: idx}).ModelRoutable(context.Background(), "model-a") {
			t.Fatal("availability filter error must fail closed")
		}
	})

	t.Run("no bindings", func(t *testing.T) {
		idx := NewIndex()
		idx.modelBindingsLoader = func(context.Context, string) ([]Candidate, error) {
			return nil, nil
		}
		if (&Decider{index: idx}).ModelRoutable(context.Background(), "model-a") {
			t.Fatal("zero bindings must report not routable")
		}
	})

	t.Run("empty name and nil decider", func(t *testing.T) {
		idx := NewIndex()
		if (&Decider{index: idx}).ModelRoutable(context.Background(), "  ") {
			t.Fatal("empty model name must report not routable")
		}
		var d *Decider
		if d.ModelRoutable(context.Background(), "model-a") {
			t.Fatal("nil decider must report not routable")
		}
	})

	t.Run("checker seam overrides", func(t *testing.T) {
		d := NewDecider(nil, nil, nil, nil)
		d.ModelRoutableChecker = func(context.Context, string) bool { return true }
		if !d.ModelRoutable(context.Background(), "model-a") {
			t.Fatal("ModelRoutableChecker seam must take precedence")
		}
	})
}
