package lineanchorguard_test

// path_unresolvable_probe_test.go —— 探针：分析 316 条「路径不可解析」引用的分布与模式
//
// ★ 本轮任务（★ handoff §4.3 & §6.3 明确为「未探明」）：
//   - 这 316 条的具体分布（哪些文件、哪些路径模式）
//   - 人工可处理的比例
//   - 是否需要更强的路径消歧策略
//
// ★ 用法：go test ./internal/lineanchorguard/ -run TestProbePathUnresolvable -v

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

func TestProbePathUnresolvable(t *testing.T) {
	findings, _ := load(t)

	// 筛选出「路径不可解析」的项
	var unresolved []lineanchorguard.Finding
	for _, f := range findings {
		if f.Bucket == lineanchorguard.BucketPathUnresolved {
			unresolved = append(unresolved, f)
		}
	}

	t.Logf("路径不可解析总数: %d", len(unresolved))

	// ── 分析 1：被引路径的分布（哪些 Go 文件名最常被引用但解析不出） ──
	goFileCount := map[string]int{}
	for _, f := range unresolved {
		goFileCount[f.Ref.GoFile]++
	}

	t.Logf("\n=== 被引路径分布（Top 20）===")
	type kv struct {
		path  string
		count int
	}
	var sorted []kv
	for path, count := range goFileCount {
		sorted = append(sorted, kv{path, count})
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].count != sorted[j].count {
			return sorted[i].count > sorted[j].count
		}
		return sorted[i].path < sorted[j].path
	})

	for i, item := range sorted {
		if i >= 20 {
			break
		}
		t.Logf("  %3d 次: %s", item.count, item.path)
	}

	// ── 分析 2：引用来源文件的分布（哪些前端文件包含最多不可解析引用） ──
	sourceFileCount := map[string]int{}
	for _, f := range unresolved {
		sourceFileCount[f.Ref.File]++
	}

	t.Logf("\n=== 引用来源文件分布（Top 20）===")
	var sourceSorted []kv
	for file, count := range sourceFileCount {
		sourceSorted = append(sourceSorted, kv{file, count})
	}
	sort.Slice(sourceSorted, func(i, j int) bool {
		if sourceSorted[i].count != sourceSorted[j].count {
			return sourceSorted[i].count > sourceSorted[j].count
		}
		return sourceSorted[i].path < sourceSorted[j].path
	})

	for i, item := range sourceSorted {
		if i >= 20 {
			break
		}
		t.Logf("  %3d 次: %s", item.count, item.path)
	}

	// ── 分析 3：路径模式（裸文件名 vs 带目录） ──
	bareNames := 0    // 纯文件名（如 handler.go）
	withOneDir := 0   // 一级目录（如 admin/handler.go）
	withTwoDir := 0   // 二级目录（如 internal/admin/handler.go）
	withMoreDir := 0  // 更多级目录

	for _, f := range unresolved {
		parts := strings.Split(f.Ref.GoFile, "/")
		switch len(parts) {
		case 1:
			bareNames++
		case 2:
			withOneDir++
		case 3:
			withTwoDir++
		default:
			withMoreDir++
		}
	}

	t.Logf("\n=== 路径模式分布 ===")
	t.Logf("  裸文件名（无目录）: %d (%.1f%%)", bareNames, float64(bareNames)/float64(len(unresolved))*100)
	t.Logf("  一级目录: %d (%.1f%%)", withOneDir, float64(withOneDir)/float64(len(unresolved))*100)
	t.Logf("  二级目录: %d (%.1f%%)", withTwoDir, float64(withTwoDir)/float64(len(unresolved))*100)
	t.Logf("  更多级目录: %d (%.1f%%)", withMoreDir, float64(withMoreDir)/float64(len(unresolved))*100)

	// ── 分析 4：同行是否有锚点候选 ──
	withTokens := 0
	withoutTokens := 0
	for _, f := range unresolved {
		if len(f.Ref.Tokens) > 0 {
			withTokens++
		} else {
			withoutTokens++
		}
	}

	t.Logf("\n=== 同行锚点情况 ===")
	t.Logf("  有候选锚点: %d (%.1f%%)", withTokens, float64(withTokens)/float64(len(unresolved))*100)
	t.Logf("  无候选锚点: %d (%.1f%%)", withoutTokens, float64(withoutTokens)/float64(len(unresolved))*100)

	// ── 分析 5：样例展示（每类各显示 3 条） ──
	t.Logf("\n=== 样例展示 ===")

	// 裸文件名样例
	t.Logf("裸文件名样例（前3条）:")
	count := 0
	for _, f := range unresolved {
		if !strings.Contains(f.Ref.GoFile, "/") {
			t.Logf("  %s:%d → %s （同行token: %v）", f.Ref.File, f.Ref.Line, f.Ref.Raw, tokenValues(f.Ref.Tokens))
			count++
			if count >= 3 {
				break
			}
		}
	}

	// 一级目录样例
	t.Logf("一级目录样例（前3条）:")
	count = 0
	for _, f := range unresolved {
		parts := strings.Split(f.Ref.GoFile, "/")
		if len(parts) == 2 {
			t.Logf("  %s:%d → %s （同行token: %v）", f.Ref.File, f.Ref.Line, f.Ref.Raw, tokenValues(f.Ref.Tokens))
			count++
			if count >= 3 {
				break
			}
		}
	}
}

func tokenValues(tokens []lineanchorguard.Token) []string {
	var vals []string
	for _, t := range tokens {
		vals = append(vals, fmt.Sprintf("%s(%s)", t.Value, t.Kind))
	}
	return vals
}
