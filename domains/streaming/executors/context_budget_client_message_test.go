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

// TestContextBudgetClientMessageDoesNotLeakInternals 钉住 2026-12-08
// （12h 审计轮 P2-2）的**泄漏面**修缮：default 分支此前直接返回
// `err.Error()` ⇒ 而 `ContextBudgetError.Error()` 的形状是
//
//	"context_budget_exceeded: model <模型名>: <内部 detail> (actual=N limit=M)"
//
// ⇒ 模型名 + 内部 detail + 计数器被写进**客户端可见**的错误正文（三个
// handler 都把本函数的返回值直接写进响应体与 SSE 错误帧）⇒ 信息泄漏路径。
//
// 判据：客户端文案**不得**包含模型名、内部 detail、计数器；
// 原始错误在服务端仍完整留痕（requestLogger.UpdateSync + slog.Error）。
func TestContextBudgetClientMessageDoesNotLeakInternals(t *testing.T) {
	const modelName = "secret-model-name-xyz"
	const internalDetail = "final model input exceeds bucket budget"
	err := &ContextBudgetError{
		Model: modelName,
		Cause: &contextbudget.Error{
			Kind:   contextbudget.InvalidSpec,
			Limit:  4242,
			Actual: 9999,
			Detail: internalDetail,
		},
	}
	msg := ContextBudgetClientMessage(err)
	for _, forbidden := range []string{modelName, internalDetail, "4242", "9999", "actual=", "limit="} {
		if strings.Contains(msg, forbidden) {
			t.Fatalf("client message leaks internal detail %q: %q", forbidden, msg)
		}
	}
	// 仍保留可判别性：稳定的 kind 串必须出现。
	if !strings.Contains(msg, contextbudget.InvalidSpec) {
		t.Fatalf("client message must still expose the stable kind: %q", msg)
	}
}

// TestContextBudgetWebSearchToolPasses 是 2026-12-07 事故的端到端钉测
// （executor 层）：Codex 在 tools[] 里声明
// {"type":"web_search","external_web_access":true} 时，请求**不得**被本地
// 预算门拒掉 —— 211 实测这类请求只有几万 token，却因被判成「网关看不见的
// 远端态」而一律 422。
//
// ★ 判据（2026-12-08 批判式审计轮订正）：tools[] 里的**工具声明**是一段
//
//	schema，网关逐字节看得见 ⇒ 声明本身不构成远端态；检索工具取回的字节
//	由客户端以 `web_search_call` / `web_search_tool_result` item 回传进
//	下一轮 input ⇒ 按普通文本计量 ⇒ 网关能计量。
func TestContextBudgetWebSearchToolPasses(t *testing.T) {
	body := []byte(`{"model":"test-model","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"tools":[{"type":"web_search","external_web_access":true}]}`)
	e := &Executor{EnforceContextBudget: true}
	params := &ExecParams{R: httptest.NewRequest("POST", "/v1/responses", nil).WithContext(context.Background()), UpstreamAttempts: NewUpstreamAttemptBudget(3)}
	err := e.beginUpstreamAttempt(params, contextBudgetCandidate(128000), "openai-completions", body)
	if err != nil {
		t.Fatalf("web_search tool declaration must pass the budget gate: %v", err)
	}
}
