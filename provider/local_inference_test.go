package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/endpointselect"
)

func TestLocalInferenceSurvivesPrivateCandidateCacheOnly(t *testing.T) {
	c := &Client{keyCache: map[int]cacheEntry[string]{9: {value: "test", expires: time.Now().Add(time.Hour)}}}
	rr := &resolveResponse{}
	rr.setCandidatePlan([]Candidate{{ProviderID: 1, CredentialID: 9, BaseURL: "http://127.0.0.1:11434", RawModel: "m", DirectLocal: true}})
	for i := 0; i < 2; i++ {
		if !AllLocalInference(c.enrichWithAPIKeys(context.Background(), rr)) {
			t.Errorf("lost the verified local destination on plan read %d", i)
		}
	}
	raw, err := json.Marshal(rr)
	if err != nil {
		t.Fatal(err)
	}
	copyPlan := &resolveResponse{}
	if err := json.Unmarshal(raw, copyPlan); err != nil {
		t.Fatal(err)
	}
	if got := c.enrichWithAPIKeys(context.Background(), copyPlan); len(got) != 1 || got[0].IsLocalInference() {
		t.Fatal("serialized plans must never grant raw inference")
	}
}

func TestProviderLocalityFollowsEveryCandidateQuery(t *testing.T) {
	halfOpen, _ := buildHalfOpenFallbackQuery("chat", "default", "text")
	degraded, ok := candidateQuerySQLWithoutCacheSignal()
	if !ok {
		t.Fatal("missing degraded query")
	}
	for name, query := range map[string]string{"normal": candidateQuerySQL(), "degraded": degraded, "half-open": halfOpen} {
		for _, fact := range []string{"p.kind = 'local'", "p.category = 'self_host'", "p.egress_profile = 'direct'", "p.proxy_subscription_id IS NULL", "AS direct_local"} {
			if !strings.Contains(query, fact) {
				t.Errorf("%s query missing provider fact %q", name, fact)
			}
		}
	}
}

func TestLocalInferenceRequiresEveryDestination(t *testing.T) {
	direct := Candidate{DirectLocal: true, Residency: "unknown", BaseURL: "http://192.168.31.30:11434/v1", RawModel: "qwen"}
	cloud := Candidate{BaseURL: direct.BaseURL, Residency: "local"}
	for _, tc := range []struct {
		name string
		edit func(*Candidate)
		want bool
	}{
		{"direct", func(*Candidate) {}, true},
		{"loopback", func(c *Candidate) { c.BaseURL = "http://[::1]:8080" }, true},
		{"docker", func(c *Candidate) { c.BaseURL = "http://host.docker.internal:11434" }, true},
		{"missing fact", func(c *Candidate) { *c = cloud }, false},
		{"overseas", func(c *Candidate) { c.Residency = "overseas" }, false},
		{"domestic", func(c *Candidate) { c.Residency = "domestic_cloud" }, false},
		{"public", func(c *Candidate) { c.BaseURL = "https://example.com" }, false},
		{"prefix", func(c *Candidate) { c.BaseURL = "http://10.invalid.example" }, false},
		{"userinfo", func(c *Candidate) { c.BaseURL = "http://name@localhost" }, false},
		{"metadata", func(c *Candidate) { c.BaseURL = "http://169.254.169.254" }, false},
		{"unresolved outbound model", func(c *Candidate) { c.RawModel = " " }, false},
		{"relay model", func(c *Candidate) { c.RawModel = "m:cloud" }, false},
		{"alternate", func(c *Candidate) {
			c.NativeEndpoints = []endpointselect.EndpointLite{{BaseURL: "https://example.org"}}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := direct
			tc.edit(&c)
			if got := c.IsLocalInference(); got != tc.want {
				t.Fatalf("local = %v, want %v", got, tc.want)
			}
		})
	}
	for _, pool := range [][]Candidate{nil, {direct, cloud}, {cloud, direct}} {
		if AllLocalInference(pool) {
			t.Error("empty or mixed pool classified local")
		}
	}
	if !AllLocalInference([]Candidate{direct}) {
		t.Fatal("direct pool classified external")
	}
}
