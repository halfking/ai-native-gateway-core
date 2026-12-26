package provider

import (
	"context"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/endpointselect"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
)

func TestPinLocalInferenceRestrictsRefreshedCandidates(t *testing.T) {
	bg := context.Background()
	a := Candidate{ProviderID: 17, DirectLocal: true, RawModel: "small", BaseURL: "http://localhost:1001",
		NativeEndpoints: []endpointselect.EndpointLite{{BaseURL: "http://localhost:1002"}}}
	b := a
	b.BaseURL = a.NativeEndpoints[0].BaseURL
	cloud := a
	cloud.DirectLocal = false
	other := a
	other.ProviderID++
	all := []Candidate{cloud, a, other, b}
	if ctx := PinLocalInference(bg, all); inferencepath.Local(ctx) || len(RestrictInference(ctx, all)) != 4 {
		t.Fatal("a mixed pool must retain the protected path")
	}
	ctx := PinLocalInference(bg, []Candidate{a})
	if !inferencepath.Local(ctx) || !b.AllowedForInference(ctx) {
		t.Fatal("did not allow verified native endpoint")
	}
	kept := RestrictInference(ctx, all)
	if len(kept) != 2 || kept[0].BaseURL != a.BaseURL || kept[1].BaseURL != b.BaseURL || all[0].DirectLocal {
		t.Fatal("filter escaped or modified resolver cache")
	}
	if other.AllowedForInference(PinLocalInference(ctx, []Candidate{other})) {
		t.Fatal("second resolution widened the local-only scope")
	}
}
