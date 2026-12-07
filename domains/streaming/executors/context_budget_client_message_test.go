package executors

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/contextbudget"
)

// TestContextBudgetClientMessagePerKind 钉住 2026-12-07（211 Codex 事故轮）
// 的文案分流：此前三处 handler 各自硬编码同一句
// 「input cannot fit the selected bucket budget」，把 uncountable（引用了网关
// 无法计量的远端态）也说成「装不下」⇒ 客户端收到不实描述，排障被带偏。
//
// 判据是**逐 kind**：同一句文案对不同 kind 的真假不同 ⇒ 不能一刀切。
func TestContextBudgetClientMessagePerKind(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		wantSub string
	}{
		{
			name: "tokens exceeded keeps the fits-budget wording",
			err: &ContextBudgetError{
				Model: "m",
				Cause: &contextbudget.Error{Kind: contextbudget.TokensExceeded, Detail: "final model input exceeds bucket budget"},
			},
			wantSub: "cannot fit the selected bucket budget",
		},
		{
			name: "bytes exceeded keeps the fits-budget wording",
			err: &ContextBudgetError{
				Model: "m",
				Cause: &contextbudget.Error{Kind: contextbudget.BytesExceeded, Detail: "final JSON exceeds byte limit"},
			},
			wantSub: "cannot fit the selected bucket budget",
		},
		{
			name: "uncountable must not claim the input is too large",
			err: &ContextBudgetError{
				Model: "m",
				Cause: &contextbudget.Error{Kind: contextbudget.Uncountable, Detail: "media or remote context requires a trusted token bound"},
			},
			wantSub: "external state the gateway cannot measure",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ContextBudgetClientMessage(tc.err)
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("message %q does not mention %q", got, tc.wantSub)
			}
		})
	}
	// uncountable 那条**不得**再出现「装不下」的说法。
	uncountable := &ContextBudgetError{
		Model: "m",
		Cause: &contextbudget.Error{Kind: contextbudget.Uncountable, Detail: "media or remote context requires a trusted token bound"},
	}
	if msg := ContextBudgetClientMessage(uncountable); strings.Contains(msg, "cannot fit") {
		t.Fatalf("uncountable message must not claim the input is too large: %q", msg)
	}
	if ContextBudgetKind(uncountable) != contextbudget.Uncountable {
		t.Fatalf("kind=%q, want %q", ContextBudgetKind(uncountable), contextbudget.Uncountable)
	}
	if ContextBudgetKind(errors.New("other")) != "" {
		t.Fatal("non-budget error must expose no kind")
	}
}

// TestContextBudgetClientExecutedWebSearchToolPasses 是 2026-12-07 事故的
// 端到端钉测（executor 层）：Codex 在 tools[] 里声明
// {"type":"web_search","external_web_access":true}（客户端自己执行的搜索
// 工具）时，请求**不得**被本地预算门拒掉 —— 211 实测这类请求只有几万
// token，却因被判成「网关看不见的远端态」而一律 422。
func TestContextBudgetClientExecutedWebSearchToolPasses(t *testing.T) {
	body := []byte(`{"model":"test-model","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"tools":[{"type":"web_search","external_web_access":true}]}`)
	e := &Executor{EnforceContextBudget: true}
	params := &ExecParams{R: httptest.NewRequest("POST", "/v1/responses", nil).WithContext(context.Background()), UpstreamAttempts: NewUpstreamAttemptBudget(3)}
	err := e.beginUpstreamAttempt(params, contextBudgetCandidate(128000), "openai-completions", body)
	if err != nil {
		t.Fatalf("client-executed web_search tool must pass the budget gate: %v", err)
	}
}
