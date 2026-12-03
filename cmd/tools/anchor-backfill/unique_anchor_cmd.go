package main

// unique_anchor_cmd.go —— R5「唯一候选补锚」路线的**命令层**（★ 2026-12-03 L309 轮新增 ★）
//
// ★ ★★ **★★ 而【为什么【这条路线【单独一个函数】】★★ ★★★：
//
// ★ R5 与 R1–R4 的**语义不同**（★ 追加新词 vs 给已有词加反引号 ★）
// ⇒ ★ ⇒ **⇒ 而【R1–R4 住在两阶段编排里、★ R5 必须独立】** ⇒ ★ ⇒ **⇒ 详见 `main.go` 的注释 ★★
//
// ★ ★★ **★★ 而【为什么【dry-run 要把【计划】全打出来】★★ ★★★：
//
// ★ 本轮实测过：★ 既有工具的 `--route=R1` 跑出来是「**0 处 ＋ exit 0**」
// ⇒ ★ ⇒ **⇒ 而【那是个【静默失败】：★ 使用者会以为【这条路线无事可做】、★ 而真相是【它压根没执行】】**
// ⇒ ★ ⇒ **⇒ 而 R5 的计划量【很大】、★ 所以【必须逐条打出来、★ 让人能审阅】** ★★
//
// ★ ★★ **★★ 而【为什么【apply 之后要【重扫并报读数】】★★ ★★★：
//
// ★ L309 轮实测：**补 234 条 ⇒ 总不判面降 222 条**（★ 而【不是】降 234 ★）
// ⇒ ★ ⇒ **⇒ 而【那 12 条的差额是【锚被同行的别的引用抢走】】** ⇒ ★ ⇒ **⇒ 所以【apply 的结果【必须实测】、
//   不能只报「改了几处】】** ⇒ ★ ⇒ **⇒ 这是【本轮新增的关键读数】** ★★

import (
	"fmt"
	"os"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// runUniqueAnchorRoute 跑 R5 路线。
func runUniqueAnchorRoute(apply bool) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}

	// ★ ① 基线读数（★ 补之前的三个不判桶 ★）★★
	before, err := unjudgedCounts(repo)
	if err != nil {
		return err
	}

	cands, err := CollectUniqueCandidates(repo, root)
	if err != nil {
		return err
	}
	fmt.Printf("★ R5 唯一候选补锚计划 %d 处（★ 判据：★ 被引区间内【有且仅有一个】定义级符号 ★）\n", len(cands))
	if !apply {
		fmt.Printf("★ dry-run：★ 未改任何文件（★ 改写后【总不判面】预计降约 %d 条 ★）\n", len(cands))
		for _, c := range cands {
			fmt.Printf("  %s:%d\t%s\t%s\t%s\n", c.File, c.Line, c.Raw, c.Symbol, c.Note())
		}
		return nil
	}

	// ★ ② 落盘 ★
	applied, err := ApplyUniqueCandidates(root, cands)
	if err != nil {
		return err
	}
	fmt.Printf("★ R5 已追加 %d 处锚（★ 计划 %d 处 ★）\n", applied, len(cands))

	// ★ ③ 重扫并报读数（★ 实测、★ 不猜 ★）★★
	repo2, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	after, err := unjudgedCounts(repo2)
	if err != nil {
		return err
	}
	fmt.Printf("★ R5 补后读数：★ noAnchor %d ⇒ %d ／ void %d ⇒ %d ／ pathUnresolved %d ⇒ %d\n",
		before["no-anchor"], after["no-anchor"],
		before["anchorless-void"], after["anchorless-void"],
		before["path-unresolved"], after["path-unresolved"])
	bt := before["no-anchor"] + before["anchorless-void"] + before["path-unresolved"]
	at := after["no-anchor"] + after["anchorless-void"] + after["path-unresolved"]
	fmt.Printf("★ R5 ⇒ ★ **总不判面 %d ⇒ %d（★ 降了 %d 条 ★）**\n", bt, at, bt-at)

	// ★ ★★ **★★ 而【而【还有一类【补了却没生效】的】★★ ★★★：
	//
	// ★ 补完之后、★ **那一条引用【仍然是 no-anchor】** ⇒ ★ ⇒ **⇒ 而【那说明【锚没落到它头上】】**
	// ★ ⇒ ★ ⇒ **⇒ 而【根因是【锚点归属规则】】：★ 同一行有多条引用时、★ 锚按【字符距离最近】归属
	// ★   ⇒ ★ ⇒ 而【若那一行【已经有一个锚】、★ 新的这个【要么被同名的去重吃掉、★ 要么被更近的那个抢走】**
	// ★ ⇒ ★ ⇒ **⇒ 而【这类【补了也没用】的、★ 必须【报出来】、★ 不能静默】** ★★
	// ★   ⇒ ★ ⇒ **⇒ 而【它们的量【就是 L308 轮量化的「归属偏斜」的另一个侧面】** ★★
	repo3, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	findings3, err := repo3.Scan()
	if err != nil {
		return err
	}
	still := map[string]bool{}
	for _, f := range findings3 {
		if f.Bucket == lineanchorguard.BucketNoAnchor {
			still[fmt.Sprintf("%s:%d", f.Ref.File, f.Ref.Line)] = true
		}
	}
	effective := 0
	for _, c := range cands {
		if !still[fmt.Sprintf("%s:%d", c.File, c.Line)] {
			effective++
		}
	}
	fmt.Printf("★ R5 ⇒ ★ **补后【真的不再是不判】的：%d ／ %d 条**\n", effective, len(cands))
	if effective < len(cands) {
		fmt.Printf("★ R5 ⇒ ★ **而【有 %d 条【补了却仍然不判】、★ 原因是【锚点归属】**：★\n",
			len(cands)-effective)
		for _, c := range cands {
			if still[fmt.Sprintf("%s:%d", c.File, c.Line)] {
				fmt.Printf("  ★ %s:%d（★ %s ★）\n", c.File, c.Line, c.Symbol)
			}
		}
	}
	return nil
}

// unjudgedCounts 取三个不判桶的读数（★ 按登记册的三档口径 ★）。
func unjudgedCounts(repo *lineanchorguard.Repo) (map[string]int, error) {
	findings, err := repo.Scan()
	if err != nil {
		return nil, err
	}
	out := map[string]int{
		"no-anchor":       0,
		"anchorless-void": 0,
		"path-unresolved": 0,
	}
	for _, f := range findings {
		switch f.Bucket {
		case lineanchorguard.BucketNoAnchor:
			out["no-anchor"]++
		case lineanchorguard.BucketAnchorlessVoid:
			out["anchorless-void"]++
		case lineanchorguard.BucketPathUnresolved:
			out["path-unresolved"]++
		}
	}
	return out, nil
}

var _ = os.Stdout
