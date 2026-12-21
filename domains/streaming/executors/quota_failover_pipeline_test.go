package executors_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/identity"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// quota_failover_pipeline_test.go — 2026-12-22（answerless 无感切换轮）。
//
// 用户原始报障形态：一个供应商节点额度用完、另一个节点可用，原请求却一直
// 落在第一个节点上重试，直到错误次数超限中断。
//
// 本测试钉住：首个候选上游以额度耗尽（credential-fatal）拒绝时，请求不得
// 在同节点空耗重试 —— 直接无感切到下一个可用候选并在同一连接上回送答案，
// 客户端线路只出现最终答案（无首节点错误帧泄漏）。
func TestExecuteChat_QuotaExhaustedNodeSwitchesToAvailableSibling(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") == "Bearer quota-dead" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprint(w, `{"error":{"message":"quota exhausted for this account"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"from available sibling\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	exec := newAnswerlessChatExecutor(t)
	rec := httptest.NewRecorder()
	result, err := exec.Execute(&executors.ExecParams{
		W:              rec,
		R:              httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)),
		BodyBytes:      []byte(`{"model":"MiniMax-M3.1-Flash","messages":[],"stream":true}`),
		Model:          "MiniMax-M3.1-Flash",
		ClientModel:    "MiniMax-M3.1-Flash",
		ClientProtocol: "openai-completions",
		IsStream:       true,
		ClientID:       identity.ClientIdentity{IdentityHash: "quota-failover"},
		Candidates: []provider.Candidate{
			// providerID%100==2 → tier 2, so the quota-exhausted tier-1 node is tried first.
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "quota-dead", 741, 7401),
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "quota-ok", 802, 8002),
		},
		Policy:                      &provider.Policy{TierFallbackMax: 4, RetryPerCredential: 0},
		DispatchAllowProviderChange: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v (quota exhaustion on node1 must fail over to node2)", err)
	}
	if result == nil || result.Candidate.CredentialID != 8002 {
		t.Fatalf("result candidate = %+v, want the available sibling 8002", result)
	}
	mu.Lock()
	got := append([]string(nil), auth...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "Bearer quota-dead" || got[1] != "Bearer quota-ok" {
		t.Fatalf("upstream Authorization sequence = %v, want [Bearer quota-dead Bearer quota-ok] (one try on the exhausted node, then switch)", got)
	}
	wire := rec.Body.String()
	if !strings.Contains(wire, "from available sibling") {
		t.Fatalf("wire = %q, want the sibling's assistant answer", wire)
	}
	if strings.Contains(wire, "quota") || strings.Contains(wire, "upstream_incomplete") ||
		strings.Contains(wire, "error") {
		t.Fatalf("wire leaked the exhausted node's error: %q", wire)
	}
}
