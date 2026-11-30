// usage_relay_cache_fields_test.go —— 中转站自造缓存字段名的判据。
//
// ★ 这道测试钉什么（2026-11-30 成本可见性轮）：
//
// 缺陷形态（211 生产实测，provider 36 = Vapeur AI，直连上游取到的**真实响应**）：
//
//	"usage":{"prompt_tokens":15,"completion_tokens":4,"total_tokens":19,
//	         "cache_creation_tokens":0,"cache_read_tokens":0}
//
// 它用的是 usage **顶层的复数形式** `cache_creation_tokens` / `cache_read_tokens`，
// 而网关的两张字段口径表里：
//
//   · domains/streaming/usage.go 的 usageCacheWritePaths 只有
//     cache_creation_input_tokens / cache_write_tokens / … ⇒ **缓存写入量丢失**
//   · domains/reconciliation/attempt_store.go 的 ParseUsageEvidence 只认
//     cache_read_input_tokens / cache_creation_input_tokens ⇒ **证据台账里两个
//     缓存档都是 NULL**
//
// ⇒ 后果不是「少一个数」：缓存写入单价通常是输入价的 1.25 倍 ⇒
// **成本本身算不准**；且合约费率（supplier_contract_rates）的
// cache_read_tokens / cache_write_tokens 两个计费档永远拿不到数 ⇒
// EstimateAmount 直接放弃算金额。
//
// ★ 判别形态：只认「顶层」两个名字（`cache_creation_tokens` 与
//   `cache_read_tokens`）—— 这是本次实测到的**唯一**新名字，不臆造别的。
//
// ★ 负控：把两个新名字从口径表里摘掉 ⇒ 本条当场红。
package streaming

import "testing"

// TestExtractUsageFromChunkReadsRelayCacheFields 用**真实上游响应**的
// usage 片段钉住缓存读/写的提取。
func TestExtractUsageFromChunkReadsRelayCacheFields(t *testing.T) {
	cases := []struct {
		name       string
		payload    string
		wantRead   int
		// wantWrite 用指针：nil = **上游没报这个字段**（⇒ 必须是 nil），
		// 非 nil = 「有值」（含明确的 0）。
		wantWrite  *int
		wantPrompt int
		wantOut    int
	}{
		{
			// ★ 211 实测样本（Vapeur AI，claude-sonnet-5-5，非流式响应体）。
			//   缓存两列当时都是 0 —— 这里把两个字段填上非零值，
			//   因为「字段存在但为 0」与「字段不存在」在提取器里是**两种**结果：
			//   前者应得到 0（明确零），后者应得到 nil（没这个数）。
			name:       "relay top-level cache_creation_tokens/cache_read_tokens",
			payload:    `{"usage":{"prompt_tokens":15,"completion_tokens":4,"total_tokens":19,"cache_creation_tokens":297998,"cache_read_tokens":12345}}`,
			wantRead:   12345,
			wantWrite:  intPtr(297998),
			wantPrompt: 15,
			wantOut:    4,
		},
		{
			// OpenAI 原生口径（glm-5.3 实测形态）⇒ 不得被新口径带偏。
			name:       "openai prompt_tokens_details.cached_tokens",
			payload:    `{"usage":{"prompt_tokens":17,"completion_tokens":16,"total_tokens":33,"prompt_tokens_details":{"cached_tokens":4096}}}`,
			wantRead:   4096,
			wantWrite:  nil,
			wantPrompt: 17,
			wantOut:    16,
		},
		{
			// Anthropic 原生口径 ⇒ 缓存写仍走 cache_creation_input_tokens。
			name:       "anthropic cache_creation_input_tokens",
			payload:    `{"usage":{"input_tokens":15,"output_tokens":4,"cache_creation_input_tokens":777,"cache_read_input_tokens":888}}`,
			wantRead:   888,
			wantWrite:  intPtr(777),
			wantPrompt: 15,
			wantOut:    4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := ExtractUsageFromChunk(tc.payload)
			if u.CacheReadTokens == nil {
				t.Fatalf("cache_read_tokens = nil, 期望 %d", tc.wantRead)
			}
			if *u.CacheReadTokens != tc.wantRead {
				t.Fatalf("cache_read_tokens = %d, 期望 %d", *u.CacheReadTokens, tc.wantRead)
			}
			if tc.wantWrite == nil {
				if u.CacheWriteTokens != nil {
					t.Fatalf("cache_write_tokens = %d, 期望 nil（上游没报这个字段）", *u.CacheWriteTokens)
				}
			} else {
				if u.CacheWriteTokens == nil {
					t.Fatalf("cache_write_tokens = nil, 期望 %d", *tc.wantWrite)
				}
				if *u.CacheWriteTokens != *tc.wantWrite {
					t.Fatalf("cache_write_tokens = %d, 期望 %d", *u.CacheWriteTokens, *tc.wantWrite)
				}
			}
			if u.PromptTokens == nil || *u.PromptTokens != tc.wantPrompt {
				t.Fatalf("prompt_tokens = %v, 期望 %d", u.PromptTokens, tc.wantPrompt)
			}
			if u.CompletionTokens == nil || *u.CompletionTokens != tc.wantOut {
				t.Fatalf("completion_tokens = %v, 期望 %d", u.CompletionTokens, tc.wantOut)
			}
		})
	}
}

// TestExtractUsageFromChunkCacheFieldPresenceVsAbsence 钉「**存在但为 0**」
// 与「**根本不存在**」的区别。
//
// ★ 为什么这条要单独钉：缓存为 0 是常态（没命中缓存）⇒ 必须落成
// 「明确的 0」而不是 nil；而上游没这个字段时必须落 nil ——
// 因为成本计算里「0 缓存」与「不知道有没有缓存」不是一回事
// （前者可按输入原价计，后者可能漏掉一整档缓存价）。
func TestExtractUsageFromChunkCacheFieldPresenceVsAbsence(t *testing.T) {
	zero := ExtractUsageFromChunk(`{"usage":{"prompt_tokens":15,"completion_tokens":4,"cache_creation_tokens":0,"cache_read_tokens":0}}`)
	if zero.CacheReadTokens == nil || *zero.CacheReadTokens != 0 {
		t.Fatalf("字段存在且为 0 时 cache_read_tokens 应为 0（不是 nil）：%v", zero.CacheReadTokens)
	}
	if zero.CacheWriteTokens == nil || *zero.CacheWriteTokens != 0 {
		t.Fatalf("字段存在且为 0 时 cache_write_tokens 应为 0（不是 nil）：%v", zero.CacheWriteTokens)
	}

	absent := ExtractUsageFromChunk(`{"usage":{"prompt_tokens":15,"completion_tokens":4}}`)
	if absent.CacheReadTokens != nil {
		t.Fatalf("字段不存在时 cache_read_tokens 应为 nil：%v", *absent.CacheReadTokens)
	}
	if absent.CacheWriteTokens != nil {
		t.Fatalf("字段不存在时 cache_write_tokens 应为 nil：%v", *absent.CacheWriteTokens)
	}
}
