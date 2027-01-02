package resolve

// W4 modality 写路径判据（2026-12-30）：请求期 auto-seed（missWithAutoSeed）
// 经 EnsureCanonicalAndAliases 写 models_canonical（含 modality 升级）/别名，
// 对 provider 候选缓存可见 ⇒ ensureFn 成功后必须立即调用
// provider.InvalidateAllCandidateCache()（且不能在错误分支或函数末尾之后）。

import (
	"os"
	"strings"
	"testing"
)

func resolveCodeLinesOf(src string) []string {
	out := make([]string, 0, 64)
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func TestMissWithAutoSeedInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("resolve.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := resolveCodeLinesOf(string(src))

	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "func (r *Resolver) missWithAutoSeed(") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatal("resolve.go missing missWithAutoSeed")
	}
	body := []string{lines[start]}
	depth := strings.Count(lines[start], "{") - strings.Count(lines[start], "}")
	for i := start + 1; i < len(lines) && depth > 0; i++ {
		body = append(body, lines[i])
		depth += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
	}
	if depth != 0 {
		t.Fatal("missWithAutoSeed body brace depth unbalanced")
	}
	text := strings.Join(body, "\n")

	ensureIdx := strings.Index(text, "ensureFn(ctx, r.dbPool, rawName, \"resolve_autoseed\")")
	invIdx := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	relookupIdx := strings.Index(text, "relookup := r.resolveDBFn")
	if ensureIdx < 0 || invIdx < 0 || relookupIdx < 0 {
		t.Fatalf("missWithAutoSeed markers missing: ensure=%d inv=%d relookup=%d", ensureIdx, invIdx, relookupIdx)
	}
	if !(ensureIdx < invIdx && invIdx < relookupIdx) {
		t.Errorf("missWithAutoSeed ordering wrong: ensure (%d) < invalidate (%d) < relookup (%d)", ensureIdx, invIdx, relookupIdx)
	}
	calls := 0
	invDepth := -1
	depth = 0
	for _, line := range body {
		if strings.Contains(line, "provider.InvalidateAllCandidateCache()") {
			calls++
			invDepth = depth
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
	}
	if calls != 1 {
		t.Errorf("missWithAutoSeed real invalidations = %d, want 1", calls)
	}
	if invDepth != 1 {
		t.Errorf("missWithAutoSeed invalidation must sit at function top level after the ensureFn error branch (invDepth=%d)", invDepth)
	}
}
