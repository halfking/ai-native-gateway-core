package mcp

import (
	"strings"
	"testing"
)

// TestAuditSinkMasksCredentialShapes covers the **audit write gate**
// (`maskAuditEventFreeText` → `maskAuditFreeText` → `secretmask.MaskSecrets`).
//
// ★ 2026-12-27（12 小时内修订审计 F1）★：审计环是**长期留存面**
// （`MCP_GATEWAY_AUDIT_FILE` 落 NDJSON）⇒ ⇒ 凭据明文落盘 = 永久留存。
//
//	根因：`domains/secretmask` 的通用规则 `sk-[a-zA-Z0-9]{32,}` 的本体字符类
//	  **不含连字符** ⇒ 而 OpenAI Project/Service/Live 形态本体带连字符
//	  ⇒ ⇒ 整条规则匹配不上 ⇒ 明文进审计环。
//
//	另：Google API key 规则 `AIza[...]{35}` 的 35 是**恰好** 35 位
//	  ⇒ ⇒ 更长的 key 尾部逐字泄漏（实测 `[REDACTED]890ab`）。
//
//	本用例锁死的是**审计环这一层**（工具结果面另有
//
// `domains/secretmask` 的包级用例）：任何走审计写入口闸的自由文本位
// 都不允许残留凭据明文。
func TestAuditSinkMasksCredentialShapes(t *testing.T) {
	t.Setenv(EnvMaskPII, "1")
	g, _ := newTestGateway(t, nil)

	const projKey = "sk-proj-" + "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwx"
	const googleKey = "AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890ab"
	// ★ 2026-12-27（审计 §7-2／L507 轮）★：下划线族／厂商前缀也必须不落盘。
	groqKey := "gsk_" + strings.Repeat("g", 52)
	slackKey := "xoxb-1234567890-abcdefghijklmnop"

	g.audit.Record(AuditEvent{
		Kind:   AuditKindCall,
		Tool:   "chosen__" + projKey,
		Method: "call/" + projKey,
		Reason: "upstream said " + googleKey + " and " + groqKey + " and " + slackKey,
		Work:   "job " + projKey + " " + groqKey,
		Detail: map[string]any{
			"requested_tool": "search__" + projKey,
			"note":           "token " + googleKey + " " + groqKey + " " + slackKey,
		},
	})

	events := g.audit.Query(AuditFilter{Kind: AuditKindCall})
	if len(events) != 1 {
		t.Fatalf("expected 1 audit event, got %d", len(events))
	}
	ev := events[0]

	// 逐位检查：审计事件的**每一个**自由文本位都不得残留凭据明文。
	leaks := []struct {
		name  string
		value string
	}{
		{"tool", ev.Tool},
		{"method", ev.Method},
		{"reason", ev.Reason},
		{"work", ev.Work},
	}
	for _, d := range leaks {
		if strings.Contains(d.value, projKey) || strings.Contains(d.value, googleKey) ||
			strings.Contains(d.value, groqKey) || strings.Contains(d.value, slackKey) {
			t.Errorf("%s leaked a credential verbatim: %q", d.name, d.value)
		}
	}
	for key, value := range ev.Detail {
		text, ok := value.(string)
		if !ok {
			continue
		}
		if strings.Contains(text, projKey) || strings.Contains(text, googleKey) ||
			strings.Contains(text, groqKey) || strings.Contains(text, slackKey) {
			t.Errorf("detail[%q] leaked a credential verbatim: %q", key, text)
		}
	}
	// gsk_ 曾被通用规则的 sk_ 子串部分吞掉 ⇒ 首字母 g 残留。
	if strings.Contains(ev.Reason, "g[REDACTED]") {
		t.Errorf("groq key left its leading prefix char behind: %q", ev.Reason)
	}
	// Google key 的**尾部**是最容易漏的一截（规则长度下界写死时会剩尾巴）。
	if strings.Contains(ev.Reason, "7890ab") {
		t.Errorf("google key tail leaked: %q", ev.Reason)
	}
}

// TestAuditSinkCredentialMaskIsIdempotent locks the **two-layer masking**
// contract: the audit ring masks at fill time (`auditEventForTool`) and again
// at the write gate (`maskAuditEventFreeText`) ⇒ ⇒ masking must be idempotent,
// otherwise the second pass corrupts the stored value.
func TestAuditSinkCredentialMaskIsIdempotent(t *testing.T) {
	t.Setenv(EnvMaskPII, "1")
	g, _ := newTestGateway(t, nil)

	const projKey = "sk-proj-" + "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwx"
	groqKey := "gsk_" + strings.Repeat("g", 52)
	g.audit.Record(AuditEvent{Kind: AuditKindCall, Work: "job " + projKey + " " + groqKey})

	events := g.audit.Query(AuditFilter{Kind: AuditKindCall})
	if len(events) != 1 {
		t.Fatalf("expected 1 audit event, got %d", len(events))
	}
	got := events[0].Work
	if got == "job "+projKey {
		t.Fatalf("credential survived the audit sink: %q", got)
	}
	// 再过一次脱敏器必须**逐字不变**（幂等）。
	if again := maskAuditFreeText(got); again != got {
		t.Fatalf("masking is not idempotent: %q -> %q", got, again)
	}
}
