package errorsx

import "testing"

// answerless_terminal_test.go — 2026-12-22（answerless 无感切换轮）。
//
// 2026-12-20 旧契约「有终态无答案（answerless）首次出现即终态」被推翻：
// answerless 是可恢复证据，走 KindEmptyResponse 的同一条重试梯子（同节点
// 重试 → 兄弟候选切换 → 全部耗尽才落 answerless_output 专属终态），并在
// reason 上保留专属标识（answerless_output_retry / _switch / answerless_output）。
func TestDecideNextActionAnswerlessTerminalFollowsRetryLadder(t *testing.T) {
	base := func(mutate func(*DecisionContext)) DecisionContext {
		ctx := DecisionContext{
			RequestID:          "req-1",
			Phase:              PhaseUpstream,
			AttemptNo:          1,
			MaxSameNodeRetries: 2,
			RemainingAttempts:  5,
			ProviderID:         14,
			CredentialID:       42,
			ResolvedModel:      "MiniMax-M3.1-Flash",
			HasAlternateNode:   true,
			Kind:               KindEmptyResponse,
		}
		if mutate != nil {
			mutate(&ctx)
		}
		return ctx
	}

	// Budget left: same-node retry with the answerless reason, preserving the
	// retryable contract (client connection kept, uncommitted-output required).
	d := DecideNextAction(base(func(c *DecisionContext) { c.AnswerlessTerminal = true }))
	if d.Action != ActionRetrySameNode {
		t.Fatalf("action = %v, want %v: an answerless terminal must use the retry ladder", d.Action, ActionRetrySameNode)
	}
	if d.ReasonCode != ReasonAnswerlessRetry {
		t.Errorf("reason = %q, want %q", d.ReasonCode, ReasonAnswerlessRetry)
	}
	if !d.PreserveClientConnection || !d.RequiresUncommittedOutput || !d.RecordProviderFailure {
		t.Errorf("retry flags = preserve:%v uncommitted:%v provider_failure:%v, want all true",
			d.PreserveClientConnection, d.RequiresUncommittedOutput, d.RecordProviderFailure)
	}

	// Negative control: the same kind without the flag keeps the ordinary
	// empty-response retry reason.
	d = DecideNextAction(base(nil))
	if d.Action != ActionRetrySameNode {
		t.Fatalf("action without the flag = %v, want %v", d.Action, ActionRetrySameNode)
	}
	if d.ReasonCode != "precommit_transient_retry" {
		t.Errorf("reason without the flag = %q, want %q", d.ReasonCode, "precommit_transient_retry")
	}

	// Same-node budget exhausted with a sibling available: switch node.
	d = DecideNextAction(base(func(c *DecisionContext) {
		c.AnswerlessTerminal = true
		c.SameNodeRetryCount = 2
	}))
	if d.Action != ActionSwitchNode {
		t.Fatalf("exhausted budget: action = %v, want %v", d.Action, ActionSwitchNode)
	}
	if d.ReasonCode != ReasonAnswerlessSwitch {
		t.Errorf("exhausted budget reason = %q, want %q", d.ReasonCode, ReasonAnswerlessSwitch)
	}
	// Negative control without the flag keeps the ordinary switch reason.
	d = DecideNextAction(base(func(c *DecisionContext) { c.SameNodeRetryCount = 2 }))
	if d.Action != ActionSwitchNode || d.ReasonCode != "node_retry_budget_exhausted" {
		t.Errorf("switch without the flag = %v/%q, want %v/%q", d.Action, d.ReasonCode, ActionSwitchNode, "node_retry_budget_exhausted")
	}

	// Budget exhausted and no alternate node: terminal with the dedicated
	// answerless reason only after the ladder is exhausted.
	d = DecideNextAction(base(func(c *DecisionContext) {
		c.AnswerlessTerminal = true
		c.SameNodeRetryCount = 2
		c.HasAlternateNode = false
	}))
	if d.Action != ActionFailTerminal {
		t.Fatalf("no sibling: action = %v, want %v", d.Action, ActionFailTerminal)
	}
	if d.ReasonCode != ReasonAnswerlessTerminal {
		t.Errorf("no sibling reason = %q, want %q", d.ReasonCode, ReasonAnswerlessTerminal)
	}

	// No attempt budget left: terminal with the dedicated reason as well.
	d = DecideNextAction(base(func(c *DecisionContext) {
		c.AnswerlessTerminal = true
		c.RemainingAttempts = 0
	}))
	if d.Action != ActionFailTerminal {
		t.Fatalf("no budget: action = %v, want %v", d.Action, ActionFailTerminal)
	}
	if d.ReasonCode != ReasonAnswerlessTerminal {
		t.Errorf("no budget reason = %q, want %q", d.ReasonCode, ReasonAnswerlessTerminal)
	}

	// The flag narrows KindEmptyResponse only: it must not change other kinds.
	for _, kind := range []ErrorKind{KindTransient, KindTimeout, KindNetwork, KindUpstreamOverloaded} {
		withFlag := DecideNextAction(base(func(c *DecisionContext) { c.AnswerlessTerminal = true; c.Kind = kind }))
		without := DecideNextAction(base(func(c *DecisionContext) { c.Kind = kind }))
		if withFlag != without {
			t.Errorf("kind %q: flag changed the decision: %+v vs %+v", kind, withFlag, without)
		}
	}

	// A client that already left is reported as canceled, not as answerless.
	d = DecideNextAction(base(func(c *DecisionContext) { c.AnswerlessTerminal = true; c.ClientDisconnected = true }))
	if d.Action != ActionClientCanceled {
		t.Errorf("disconnected client: action = %v, want %v", d.Action, ActionClientCanceled)
	}

	// The answer already visible: committed semantics win over the flag.
	d = DecideNextAction(base(func(c *DecisionContext) { c.AnswerlessTerminal = true; c.CommitState = ActionCommitContent }))
	if d.Action != ActionResumeBlocked {
		t.Errorf("committed output: action = %v, want %v", d.Action, ActionResumeBlocked)
	}
}

func TestIsAnswerlessStreamReason(t *testing.T) {
	for reason, want := range map[string]bool{
		"openai_empty_response":    true,
		"anthropic_empty_response": true,
		// No upstream terminal was reached: these stay on the retry ladder.
		"empty_stream_no_content": false,
		"early_empty_detection":   false,
		"eof_without_done":        false,
		"stream_timeout":          false,
		"":                        false,
	} {
		if got := IsAnswerlessStreamReason(reason); got != want {
			t.Errorf("IsAnswerlessStreamReason(%q) = %v, want %v", reason, got, want)
		}
	}
}
