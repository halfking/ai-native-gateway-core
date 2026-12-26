package inferencepath

import (
	"context"
	"net/url"
	"testing"
)

func TestLocalScopeFollowsTheOriginalRequest(t *testing.T) {
	bg := context.Background()
	target := Target{ProviderID: 42, Model: "chat", BaseURL: "http://localhost:11333/v1"}
	req := Pin(bg, []Target{target})
	if Local(bg) || !Local(req) || !Allowed(req, target) || !Allowed(bg, Target{}) || Local(Inherit(bg, bg)) {
		t.Fatal("invalid original scope")
	}
	ctx := Inherit(bg, req)
	for _, alt := range []Target{{41, 0, target.Model, target.BaseURL}, {42, 1, target.Model, target.BaseURL}, {42, 0, "other", target.BaseURL}, {42, 0, "chat", "http://localhost:11334"}} {
		if Allowed(ctx, alt) {
			t.Fatalf("dispatch widened to %+v", alt)
		}
	}
	for _, raw := range []string{"https://localhost:11333", "http://localhost:11334", "http://name@localhost:11333", "http://localhost:11333/v1/chat/completions"} {
		u, _ := url.Parse(raw)
		if AllowedURL(ctx, u) != (raw == target.BaseURL+"/chat/completions") || !AllowedURL(bg, u) {
			t.Errorf("wrong permission for %s", raw)
		}
	}
	if !Allowed(ctx, target) || AllowedURL(ctx, nil) || Local(Pin(bg, nil)) {
		t.Fatal("incorrect target inheritance")
	}
}
