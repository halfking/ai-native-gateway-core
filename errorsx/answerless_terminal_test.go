package errorsx

import "testing"

// answerless_terminal_test.go — 2026-12-20（211 日志取证轮）：流式「有终态
// 无答案」在策略层必须直接终态（不重试、不换兄弟），并且只收窄
// KindEmptyResponse 这一个 kind；其余 kind 与非终态空流的既有梯子不变。
func TestDecideNextActionAnswerlessTerminalFailsTerminal(t *testing.T) {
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

	d := DecideNextAction(base(func(c *DecisionContext) { c.AnswerlessTerminal = true }))
	if d.Action != ActionFailTerminal {
		t.Fatalf("action = %v, want %v: an answerless terminal must not spend the retry ladder", d.Action, ActionFailTerminal)
	}
	if d.ReasonCode != ReasonAnswerlessTerminal {
		t.Errorf("reason = %q, want %q", d.ReasonCode, ReasonAnswerlessTerminal)
	}
	// No node state may be written: the evidence is about the request shape.
	if d.RecordProviderFailure || d.RecordCredentialFailure || d.RecordCredentialState {
		t.Errorf("record flags = provider:%v credential_failure:%v credential_state:%v, want all false",
			d.RecordProviderFailure, d.RecordCredentialFailure, d.RecordCredentialState)
	}
	if d.RetryAfter != 0 || d.PreserveClientConnection {
		t.Errorf("retry hints leaked on a terminal decision: retry_after=%v preserve=%v", d.RetryAfter, d.PreserveClientConnection)
	}

	// Negative control: the same kind without the flag keeps the retry ladder.
	d = DecideNextAction(base(nil))
	if d.Action != ActionRetrySameNode {
		t.Fatalf("action without the flag = %v, want %v (pre-existing empty-response ladder unchanged)", d.Action, ActionRetrySameNode)
	}

	// The flag narrows KindEmptyResponse only: it must not make other kinds terminal.
	for _, kind := range []ErrorKind{KindTransient, KindTimeout, KindNetwork, KindUpstreamOverloaded} {
		d := DecideNextAction(base(func(c *DecisionContext) { c.AnswerlessTerminal = true; c.Kind = kind }))
		if d.Action != ActionRetrySameNode {
			t.Errorf("kind %q with the flag: action = %v, want %v", kind, d.Action, ActionRetrySameNode)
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
