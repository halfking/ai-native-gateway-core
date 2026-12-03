// Command unjudged-ledger 生成「不判面」的**逐条登记册**。
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ 这道工具解决的是什么（★ 2026-12-03 L308 轮立项）★★
//
//	★ handoff §7 记的最大敞口是：★ 「无复合锚」＋「路径不可解析」＝ **1422 处不判**（★ 69% ★）
//	  ⇒ ★ ⇒ **不判 ≠ 对** ⇒ ★ ⇒ 而【截至 L307、★ 那 1422 处只有一个总数】⇒ ★ ⇒ **谁也追不动它** ★★
//
//	★ ⇒ ★ ⇒ **⇒ 本工具把扫描器的不判面【逐条导出】成一份 TSV** ★
//	  ⇒ ★ ⇒ **⇒ 而【那之后、★ 每一处不判都有【稳定键】＋【分类】＋【人读理由】】** ★★
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ ★★ **★★ 而【为什么【生成器在【工具包】里】、★ 而【不在判据包里】★★ ★★：
//
// ★ 判据包（★ `internal/lineanchorguard` ★）是**被测对象**、★ 不该带【会改文件的工具】★★
// ⇒ ★ ⇒ **⇒ 而【生成器【只写一份登记册】、★ 它的输出由两门对账】** ⇒ ★ ⇒ **⇒ 各司其职** ★★
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ ★★ **★★ 而【为什么【登记册【不参与任何红绿判定】】★★ ★★：
//
// ★ 桶成员**依赖 Go 侧行位置**（★ 被引区间里还有没有活代码 ★）⇒ ★ ⇒ **绝对条数会天天漂**
// ⇒ ★ ⇒ 若拿它做条数棘轮、★ 上游插一行零语义注释就能把门推红（★ L300 轮实测过这个坑 ★）
// ⇒ ★ ⇒ **⇒ 而【完备性对账】是另一回事、★ 由两门单独管】**（★ 门侧 ＋ 工具侧 ★）★★
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ 用法 ═══════════════════════════════════════════════════════════════════════════
//
//	go run ./cmd/tools/unjudged-ledger            # ★ 生成到默认路径 ★
//	go run ./cmd/tools/unjudged-ledger -check     # ★ 只核对、★ 不写盘（★ 退出码非 0 ⇒ 对不上 ★）
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// repoRoot 从当前目录往上找仓根（★ 找 `go.mod` ★）。
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("找不到仓根（★ 往上没找到 go.mod ★）")
		}
		dir = parent
	}
}

func main() {
	check := flag.Bool("check", false, "★ 只核对、★ 不写盘（★ 对不上 ⇒ 退出码 1 ★）")
	out := flag.String("out", "", "★ 输出路径（★ 空 ＝ 默认 `internal/lineanchorguard/unjudged_ledger.tsv` ★）")
	flag.Parse()

	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "unjudged-ledger: %v\n", err)
		os.Exit(1)
	}
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unjudged-ledger: LoadRepo: %v\n", err)
		os.Exit(1)
	}
	entries, err := lineanchorguard.CollectUnjudged(repo)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unjudged-ledger: CollectUnjudged: %v\n", err)
		os.Exit(1)
	}
	counts := lineanchorguard.UnjudgedCounts(entries)
	rendered := lineanchorguard.RenderUnjudgedLedger(entries)

	target := lineanchorguard.UnjudgedLedgerRel
	if *out != "" {
		target = *out
	}
	abs := filepath.Join(root, filepath.FromSlash(target))

	if *check {
		old, err := os.ReadFile(abs)
		if err != nil {
			fmt.Fprintf(os.Stderr, "unjudged-ledger: 读 %s: %v\n", target, err)
			os.Exit(1)
		}
		if string(old) != rendered {
			fmt.Fprintf(os.Stderr, "unjudged-ledger: ★ %s 与扫描器输出【对不上】⇒ ★ 请重跑生成 ★\n", target)
			os.Exit(1)
		}
		fmt.Printf("★ %s 与扫描器输出【逐字一致】：★ %d 条 ✔\n", target, len(entries))
		return
	}

	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "unjudged-ledger: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(abs, []byte(rendered), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "unjudged-ledger: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("★ 已生成 %s：★ %d 条 ／ no-anchor=%d void=%d path-unresolved=%d\n",
		target, len(entries),
		counts[lineanchorguard.UnjudgedNoAnchor],
		counts[lineanchorguard.UnjudgedAnchorlessVoid],
		counts[lineanchorguard.UnjudgedPathUnresolved])
}
