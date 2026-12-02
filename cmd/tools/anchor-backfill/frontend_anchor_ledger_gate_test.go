package main

// frontend_anchor_ledger_gate_test.go —— 「前端侧无锚人口」基线的**工具侧对拍**
// （★ 2026-12-02 L300 轮新增 ★）
//
// ★★ 这道测试为什么住在【工具包】里 ★★：
//
// ★ 「引用是否落在前端注释内」这个划分、★ 本轮是**两份独立实现**算的：★
//
//	★ ① 门侧量具 `internal/lineanchorguard/frontend_anchor_gate_test.go`
//	  （★ 自己写了一份 `feInComment` ★）
//	★ ② 工具侧（本文件、★ 用**工具自己的** `commentSpans` ＋ `inComment` ★）★★
//
// ★ ⇒ ★ 两份实现**都对着同一份基线文件**
//   （★ `internal/lineanchorguard/frontend_anchor_ledger.tsv` ★）
// ★ ⇒ ★ ⇒ **⇒ 两边都算出同一个数 ⇒ ★ 互为对拍；★ 两边算出不同的数 ⇒ ★ 必有一份错了** ★★
//
// ★ ★★ **而【口径列 ＝ `both`】的那几行（★ total-a ／ a-in-comment ／ a-in-string ★）★★
// ★ **就是本文件要核对的** ★★ —— ★ 门侧那一份在 `frontend_anchor_gate_test.go` ★
//
// ★★★ **★★ 而【为什么上上一轮（L298）的那份工具侧对拍被替换掉了】★★★：
//
// ★ 它核对的基线是「**桶口径**」的（★ `anchorless_ledger.tsv` ★）
// ⇒ ★ 而那一版的读数**已被本轮实测证明会因上游改 Go 文件而假红** ★
// ⇒ ★ ⇒ **⇒ 它被退役为【诊断读数】**（★ 口径列改成 `diag` ★）
// ⇒ ★ ⇒ **⇒ 新的对拍面在【前端侧口径】的基线上**（★ 就是本文件 ★）★★

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

const frontendAnchorLedgerRel = "internal/lineanchorguard/frontend_anchor_ledger.tsv"

// TestFrontendAnchorToolSideMatchesBaseline 是工具侧的对拍。
func TestFrontendAnchorToolSideMatchesBaseline(t *testing.T) {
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

	// ★ ★★ **定义 A（★ 连 token 都没分到 ★）** ★★
	totalA, cntComment, cntString := 0, 0, 0
	for _, f := range findings {
		if len(f.Ref.Tokens) != 0 {
			continue
		}
		totalA++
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
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(frontendAnchorLedgerRel)))
	if err != nil {
		t.Fatalf("读基线 %s: %v", frontendAnchorLedgerRel, err)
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
		"total-a":      totalA,
		"a-in-comment": cntComment,
		"a-in-string":  cntString,
	}
	for k, want := range baseline {
		v, ok := got[k]
		if !ok {
			t.Errorf("基线里的键 %q 不在工具侧的读数集合里（★ 两份实现脱节 ★）", k)
			continue
		}
		if v != want {
			t.Errorf("★ 工具侧与基线不一致：★ **%s** 工具侧算出 **%d**、★ 而基线写的是 **%d** ★\n"+
				"          ★ ⇒ ★ 两份实现必有一份口径变了（★ 本轮把两处都写进台账、★ 不许只改一边 ★）",
				k, v, want)
		}
	}
	for k, v := range got {
		if _, ok := baseline[k]; !ok {
			t.Errorf("工具侧算出了键 %q（读数 %d）、★ 而基线里没有 ⇒ ★ 两份实现脱节 ★", k, v)
		}
	}
}
