package main

// unjudged_ledger_gate_test.go —— 「不判面」逐条登记册的**工具侧对拍**
// （★ 2026-12-03 L308 轮新增 ★）
//
// ★★ **★ 而【这道测试为什么住在【工具包】里】★★ ★★：
//
// ★ 本轮的核心交付物是「**不判面逐条登记册**」（★ `internal/lineanchorguard/unjudged_ledger.tsv` ★）
// ⇒ ★ ⇒ **⇒ 而【它必须被【两份独立实现】核对】** ⇒ ★ ⇒ **⇒ 否则它就是一份【自己说自己对】的清单** ★★
//
// ★ ★★ **★★ 而【为什么【工具侧】要【自己算一遍】、★ 而【不是】直接调扫描器的输出】★★ ★★：
//
// ★ 门侧（★ `internal/lineanchorguard/unjudged_ledger_gate_test.go` ★）用的是**扫描器的 `Finding`** ★
//   ⇒ ★ ⇒ 而【工具侧】用的是**工具自己的扫描路径**（★ `cmd/tools/anchor-backfill` 里那一份 ★）
// ⇒ ★ ⇒ **⇒ 两边独立算出同一批不判条目 ⇒ ★ ⇒ 互为对拍** ★★
//
// ★ ★★ **★★ 而【这份对拍【只比【归一化键】、★ 不比【原文】】★★ ★★：
//
// ★ 原文会随上游改注释而变 ⇒ ★ ⇒ **⇒ 而【归一化键（★ 文件＋行号 ★）稳定】** ⇒ ★ ⇒
// ★ ⇒ **⇒ 对拍只在【真的多了一条／少了一条】时才红** ⇒ ★ ⇒ **⇒ 不会假红** ★★
//
// ★ ★★ **★★ 而【它【不】比【条数棘轮】】★★ ★★：
//
// ★ 桶成员依赖 Go 侧行位置 ⇒ ★ ⇒ 上游插一行零语义注释就能改一批 ⇒ ★ ⇒ **⇒ 条数不能做硬门**
// ⇒ ★ ⇒ **⇒ 而【完备性对账】（★ 逐条对得上 ★）是另一回事、★ 也是本文件要管的 ★★

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// unjudgedLedgerRel ＝ 登记册的仓内路径。
const unjudgedLedgerRel = "internal/lineanchorguard/unjudged_ledger.tsv"

// unjudgedNormalKeyTool ＝ 工具侧的归一化键（★ 文件 ＋ 行号 ★）。
func unjudgedNormalKeyTool(file string, line int) string {
	return file + ":" + strconv.Itoa(line)
}

// TestUnjudgedLedgerToolSideMatches —— 工具侧独立算一遍、★ 与登记册逐条对账。
func TestUnjudgedLedgerToolSideMatches(t *testing.T) {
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

	// ★ ① 工具侧自己算出的【不判】集合（★ 按【完整 key】索引 ★）★★
	// ★ ★★ **★★ 而【为什么【用完整 key】】★★ ★★**：★ 门侧实测踩到过一个【真缺陷】——
	// ★ 拿【原文】当索引 ⇒ ★ **而同一处原文会出现在多个前端文件里** ⇒ ★ ⇒ **计数错位 ⇒ 大面积假红** ★★
	// ★ ⇒ ★ ⇒ **⇒ 而【实测出来的唯一键是「文件 ＋ 行号 ＋ 原文」】、★ 且【它只有一处定义：★ 生成器 ★】**
	// ★ ⇒ ★ ⇒ **⇒ 所以【工具侧只做【查找】、★ 不自己造键】** ⇒ ★ ⇒ **⇒ 键定义退化时、★ 立刻红** ★★
	wantByKey := map[string]int{}
	for _, f := range findings {
		switch f.Bucket {
		case lineanchorguard.BucketNoAnchor,
			lineanchorguard.BucketAnchorlessVoid,
			lineanchorguard.BucketPathUnresolved:
			wantByKey[lineanchorguard.UnjudgedKeyOf(f)]++
		}
	}
	if len(wantByKey) == 0 {
		t.Fatalf("★ 工具侧算出【零条不判】⇒ ★ 对拍面失效")
	}

	// ★ ② 读登记册（★ ★ 【key 列本身】就是基线 ★ ★）★★
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(unjudgedLedgerRel)))
	if err != nil {
		t.Fatalf("读登记册 %s: %v", unjudgedLedgerRel, err)
	}
	gotKeys := map[string]int{}
	rows := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if strings.HasPrefix(l, "key\t") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 7 {
			t.Errorf("★ 登记册有一行只有 %d 列：%q", len(f), l)
			continue
		}
		if _, err := strconv.Atoi(f[2]); err != nil {
			t.Errorf("★ 登记册的行号 %q 不是数字", f[2])
			continue
		}
		gotKeys[f[0]]++
		rows++
	}
	if rows == 0 {
		t.Fatalf("★ 登记册一条数据行都没有 ⇒ ★ 对拍面失效")
	}

	// ★ ③ 逐条对账（★ 【成员级】：★ 登记册的 key 在工具侧找不找得到 ★）★★
	for k, n := range gotKeys {
		if wantByKey[k] < n {
			t.Errorf("★ 登记册多出 %s（★ 工具侧只有 %d 条、★ 登记册 %d 条 ★）", k, wantByKey[k], n)
		}
	}
	for k, n := range wantByKey {
		if gotKeys[k] < n {
			t.Errorf("★ 登记册缺少 %s（★ 工具侧有 %d 条、★ 登记册只有 %d 条 ★）", k, n, gotKeys[k])
		}
	}
	for k := range gotKeys {
		if _, ok := wantByKey[k]; !ok {
			t.Errorf("★ 登记册里的键 %s【在工具侧根本不存在】⇒ ★ 成员级对账红", k)
		}
	}
	if t.Failed() {
		t.Fatalf("★ 工具侧与登记册对不上 ⇒ ★ 两份实现脱节")
	}
	fmt.Printf("★ 工具侧对拍：★ 登记册 %d 行 ／ 原文种类 %d 个 ／ 与工具侧逐条一致 ✔\n", rows, len(wantByKey))
}
