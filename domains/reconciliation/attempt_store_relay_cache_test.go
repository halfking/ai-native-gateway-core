// attempt_store_relay_cache_test.go —— 对账证据台账的「中转站缓存字段」判据。
//
// ★ 这道测试钉什么（2026-11-30 成本可见性轮）：
//
// ParseUsageEvidence 是**逐次上游调用证据台账**（provider_call_attempts）
// 的用量解析器 —— 也就是「成本数据」的最细粒度落点。
//
// 缺陷形态（211 生产实测，provider 36 = Vapeur AI，直连上游取到的**真实响应**）：
//
//	"usage":{"prompt_tokens":15,"completion_tokens":4,"total_tokens":19,
//	         "cache_creation_tokens":0,"cache_read_tokens":0}
//
// 旧解析器只认 cache_read_input_tokens / cache_creation_input_tokens
// ⇒ ⇒ **两个缓存档在这一层永远是 NULL**
// ⇒ ⇒ 而 EstimateAmount 的缓存档需要**显式的** cache 读/写量与对应单价，
//     缺任一档就整体放弃算金额 ⇒ ⇒ 供应商合约费率算不出成本。
//
// ★ 与 domains/streaming/usage.go 的 usageCacheReadPaths / usageCacheWritePaths
// 是**同一个字段口径缺口的两个副本**（一个喂请求日志，一个喂证据台账）
// ⇒ 必须同时补，否则两边的缓存数会互相打架。
//
// ★ 判别形态：只认实测到的这两个顶层名字，不臆造别的。
package reconciliation

import "testing"

// TestParseUsageEvidenceReadsRelayCacheFields 用真实上游 usage 片段钉住
// 「中转站自造口径」的缓存读/写提取。
func TestParseUsageEvidenceReadsRelayCacheFields(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-x","usage":{"prompt_tokens":15,"completion_tokens":4,"total_tokens":19,"cache_creation_tokens":297998,"cache_read_tokens":12345}}`)

	e := ParseUsageEvidence(body, "openai-completions")

	if e.CacheReadTokens == nil {
		t.Fatalf("cache_read_tokens = nil, 期望 12345（中转站顶层口径必须被认出来）")
	}
	if *e.CacheReadTokens != 12345 {
		t.Fatalf("cache_read_tokens = %d, 期望 12345", *e.CacheReadTokens)
	}
	if e.CacheWriteTokens == nil {
		t.Fatalf("cache_write_tokens = nil, 期望 297998（中转站顶层口径必须被认出来）")
	}
	if *e.CacheWriteTokens != 297998 {
		t.Fatalf("cache_write_tokens = %d, 期望 297998", *e.CacheWriteTokens)
	}
	if e.InputTokens == nil || *e.InputTokens != 15 {
		t.Fatalf("input_tokens = %v, 期望 15", e.InputTokens)
	}
	if e.OutputTokens == nil || *e.OutputTokens != 4 {
		t.Fatalf("output_tokens = %v, 期望 4", e.OutputTokens)
	}
	if e.Source == "" {
		t.Fatal("usage_source 为空")
	}
}

// TestParseUsageEvidenceKeepsVendorShapes 钉「不破坏既有厂商口径」。
func TestParseUsageEvidenceKeepsVendorShapes(t *testing.T) {
	t.Run("anthropic 原厂", func(t *testing.T) {
		e := ParseUsageEvidence([]byte(`{"usage":{"input_tokens":15,"output_tokens":4,"cache_creation_input_tokens":777,"cache_read_input_tokens":888}}`), "anthropic-messages")
		if e.CacheReadTokens == nil || *e.CacheReadTokens != 888 {
			t.Fatalf("cache_read_tokens = %v, 期望 888", e.CacheReadTokens)
		}
		if e.CacheWriteTokens == nil || *e.CacheWriteTokens != 777 {
			t.Fatalf("cache_write_tokens = %v, 期望 777", e.CacheWriteTokens)
		}
	})
	t.Run("openai details", func(t *testing.T) {
		e := ParseUsageEvidence([]byte(`{"usage":{"prompt_tokens":17,"completion_tokens":16,"prompt_tokens_details":{"cached_tokens":4096}}}`), "openai-completions")
		if e.CacheReadTokens == nil || *e.CacheReadTokens != 4096 {
			t.Fatalf("cache_read_tokens = %v, 期望 4096", e.CacheReadTokens)
		}
	})
	t.Run("字段缺失 ⇒ NULL", func(t *testing.T) {
		e := ParseUsageEvidence([]byte(`{"usage":{"prompt_tokens":17,"completion_tokens":16}}`), "openai-completions")
		if e.CacheReadTokens != nil {
			t.Fatalf("cache_read_tokens = %v, 期望 nil", *e.CacheReadTokens)
		}
		if e.CacheWriteTokens != nil {
			t.Fatalf("cache_write_tokens = %v, 期望 nil", *e.CacheWriteTokens)
		}
	})
}
