package main

// anchorless_ledger_gate_test.go —— 「无复合锚」基线的**工具侧对拍**（★ 2026-12-02 L295 轮新增 ★）
//
// ★★ 这道测试为什么住在【工具包】里 ★★：
//
// ★ 「注释内／字符串内」这个划分、★ 本轮是**两份独立实现**算的：★
//
//	★ ① 门侧探针 `internal/lineanchorguard/anchor_fill_probe_test.go`（★ 自己复刻了一份 `commentSpans` ★）
//	★ ② 工具侧（本文件、★ 用**工具自己的** `commentSpans` ★）★★
//
// ★ ⇒ ★ 而两份实现**都对着同一份基线文件**（★ `internal/lineanchorguard/anchorless_ledger.tsv` ★）★
// ⇒ ★ ⇒ ★ **⇒ 两边都算出同一个数 ⇒ ★ 互为对拍；★ 两边算出不同的数 ⇒ ★ 必有一份错了 ★★ ★
//
// ★ ★★ 而这份基线里、★ 口径列 ＝ `both` 的那三行（★ total ／ in-comment ／ in-string ★）★★
// ★ **就是本文件要核对的** ★★ —— ★ 门侧那一份在 `internal/lineanchorguard/anchor_fill_gate_test.go` ★
//
// ★ ★★ **纪律：★ 本文件里的读数与门侧读数**必须逐条一致** ★★ ★
// ★ ⇒ ★ 一致即对拍 ✔ ｜ 不一致 ⇒ ★ **本轮把两处都写进台账**（★ 不许只改一边 ★）★

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

const anchorlessLedgerRel = "internal/lineanchorguard/anchorless_ledger.tsv"

// TestAnchorlessToolSideMatchesBaseline 是工具侧的对拍。
func TestAnchorlessToolSideMatchesBaseline(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatalf("repoRoot: %v", err)
	}
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	srcRoot := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot))

	total, cntComment, cntString := 0, 0, 0
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketNoAnchor {
			continue
		}
		total++
		p := filepath.Join(srcRoot, filepath.FromSlash(f.Ref.File))
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		if f.Ref.Line < 1 || f.Ref.Line > len(lines) {
			continue
		}
		line := lines[f.Ref.Line-1]
		col := strings.Index(line, f.Ref.Raw)
		if col < 0 {
			continue
		}
		if inComment(commentSpans(line), col) {
			cntComment++
		} else {
			cntString++
		}
	}

	// ★ 读基线里口径 ＝ `both` 的那几行 ★
	baseline := map[string]int{}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(anchorlessLedgerRel)))
	if err != nil {
		t.Fatalf("读基线 %s: %v", anchorlessLedgerRel, err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 5 || f[3] != "both" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(f[1]))
		if err != nil {
			t.Fatalf("基线里的数字 %q 解析失败: %v", f[1], err)
		}
		baseline[f[0]] = n
	}
	if len(baseline) == 0 {
		t.Fatalf("基线里没有口径 ＝ `both` 的行 ⇒ ★ 对拍面失效")
	}

	got := map[string]int{
		"total":      total,
		"in-comment": cntComment,
		"in-string":  cntString,
	}
	for k, v := range got {
		want, ok := baseline[k]
		if !ok {
			t.Errorf("基线里没有口径 ＝ `both` 的 %s 行 ⇒ ★ 请在基线里补上", k)
			continue
		}
		if v != want {
			t.Errorf("工具侧算出的 %s ＝ **%d**、★ 而基线里写的是 **%d** ⇒ ★ **两份实现对不上** ⇒\n"+
				"  ★ ⇒ ★ 必有一份的口径变了（★ 门侧探针与工具侧 ★）⇒ ★ ⇒ ★ **请两处一起核、★ 不许只改一边** ★",
				k, v, want)
		}
	}
	t.Logf("工具侧读数：★ 总 %d ／ 注释内 %d ／ 字符串内 %d", total, cntComment, cntString)
}
