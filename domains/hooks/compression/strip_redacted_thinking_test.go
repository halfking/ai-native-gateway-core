package compression

import (
	"encoding/json"
	"strings"
	"testing"
)

// ★ 2026-12-05（12h 修订审计轮 · P1-6）：redacted_thinking 家族的自愈闭环。
//
// Anthropic 的安全拦截会产出 `redacted_thinking` 块：
//   - 它**同样带 signature**、同样受"跨上游弹跳 ⇒ 上游验不过"影响；
//   - 而旧口径只认 `thinking` ⇒ 判不出、也剥不掉 ⇒ 剥离-自愈重试对它完全失效
//     ⇒ 用户仍看到"客户端请求体有 bug"式误报 —— 正是本轮要治的病。
//
// 本门钉三件事：
//
//	① 判得出：hasThinkingBlocks 对 redacted_thinking 为真；
//	② 剥得掉：stripThinkingBlocks 把 redacted_thinking 块删掉、保留其余块；
//	③ 端到端：StripThinkingBlocksOnly 对含 redacted_thinking 的请求体报告
//	   DidStrip=true（这才是 anthropic 腿触发"剥-重试"臂的判据）。
func TestRedactedThinkingIsStrippedAndDetected(t *testing.T) {
	t.Run("detected", func(t *testing.T) {
		msg := json.RawMessage(`{"role":"assistant","content":[{"type":"redacted_thinking","redacted_thinking":"abc","signature":"sig"}]}`)
		if !hasThinkingBlocks([]json.RawMessage{msg}) {
			t.Fatal("redacted_thinking must be detected as a thinking block")
		}
	})
	t.Run("stripped", func(t *testing.T) {
		raw := json.RawMessage(`{"role":"assistant","content":[{"type":"redacted_thinking","redacted_thinking":"abc","signature":"sig"},{"type":"text","text":"answer"}]}`)
		out := stripThinkingBlocks(raw)
		var message map[string]any
		if err := json.Unmarshal(out, &message); err != nil {
			t.Fatal(err)
		}
		parts, ok := message["content"].([]any)
		if !ok {
			t.Fatalf("content is not an array: %v", message["content"])
		}
		if len(parts) != 1 {
			t.Fatalf("content parts = %d, want 1 (only the text block survives)", len(parts))
		}
		if parts[0].(map[string]any)["type"] != "text" {
			t.Errorf("surviving block = %v, want the text block", parts[0])
		}
	})
	t.Run("end_to_end", func(t *testing.T) {
		body := []byte(`{"model":"claude-x","messages":[` +
			`{"role":"assistant","content":[{"type":"redacted_thinking","redacted_thinking":"abc","signature":"sig"}]},` +
			`{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)
		out, res := StripThinkingBlocksOnly(body)
		if res == nil || !res.DidStrip {
			t.Fatalf("DidStrip = %v, want true (the anthropic leg's strip-retry arm keys off it)", res != nil && res.DidStrip)
		}
		if strings.Contains(string(out), "redacted_thinking") {
			t.Errorf("redacted_thinking block survived the strip: %s", string(out))
		}
	})
}

// 负控：普通文本块不得被当成 thinking（否则会把正常历史剥光）。
func TestRedactedThinkingDetectionDoesNotOverreach(t *testing.T) {
	msg := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hello"}]}`)
	if hasThinkingBlocks([]json.RawMessage{msg}) {
		t.Fatal("a plain text block must NOT be detected as a thinking block")
	}
}
