package main

// wide_lower_cmd.go —— R7「小写符号唯一候选补锚」路线的**命令层**（★ 2026-12-03 L317 轮新增 ★）
//
// ★ ★★ **★★ 而【为什么【R7 的【追加位置】是【紧跟引用】、★ 而【不是【给裸词加反引号】】】★★★ ★★★：
//
// ★ ★★ **★ 本轮的判决性实验测出：那 629 条的锚【已经【以裸词形态】写在前端那一行里了】** ★
// ⇒ ★ ⇒ **⇒ 而【所以【最忠实的补法是【给那个裸词加反引号】、★ 而不是【另加一个锚】】** ★
// ⇒ ★ ⇒ **⇒ 而【可是【那个裸词【不一定就在那处引用【紧后面】】、★ 而【在它【前面】也可能是】】** ★
// ⇒ ★ ⇒ **⇒ 所以【R7 有【两种补法】、★ 而【本轮【先做第一种】、★ 并【把第二种留作待裁决】】** ★★ ★
//
// ★ ★★ **★★ 而【第一种补法：★ 【在【那处引用紧后面】追加锚】★★ ★★：
//
// ★ ⇒ ★ ⇒ **⇒ 而【它【不改那个裸词】、★ 只【多写一个反引号形态的锚】】** ⇒ ★ ⇒ **⇒ 零语义增量** ★
// ⇒ ★ ⇒ **⇒ 而【而【那【也正是 R6 的做法】、★ 所以【R7 与 R6 的差别【只在于【候选的筛选】】** ★★ ★
import (
	"fmt"
	"os"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// runLowerAnchorRoute 跑 R7 路线。
func runLowerAnchorRoute(apply bool) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}

	before, err := unjudgedCounts(repo)
	if err != nil {
		return err
	}

	cands, err := CollectLowerCandidates(repo, root)
	if err != nil {
		return err
	}
	fmt.Printf("★ R7 小写符号唯一候选补锚计划 %d 处（★ 判据：★ 区间里有且仅有一个真 Go 符号、★ "+
		"★ 且它【在前端那一行里以裸词形态出现过】★）\n", len(cands))
	if !apply {
		fmt.Printf("★ dry-run：★ 未改任何文件\n")
		for _, c := range cands {
			fmt.Printf("  %s:%d\t%s\t%s\t%s\n", c.File, c.Line, c.Raw, c.Symbol, c.Note())
		}
		return nil
	}

	// ★ ① 落盘（★ 复用 R6 的追加逻辑 ★）★★
	wc := make([]WideCandidate, 0, len(cands))
	for _, c := range cands {
		wc = append(wc, WideCandidate{
			File: c.File, Line: c.Line, Raw: c.Raw, Target: c.Target,
			From: c.From, To: c.To, Symbol: c.Symbol,
		})
	}
	applied, err := ApplyWideCandidates(root, wc)
	if err != nil {
		return err
	}
	fmt.Printf("★ R7 已追加 %d 处锚（★ 计划 %d 处 ★）\n", applied, len(cands))

	// ★ ② 重扫并报读数（★ 实测、★ 不猜 ★）★★
	repo2, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	after, err := unjudgedCounts(repo2)
	if err != nil {
		return err
	}
	fmt.Printf("★ R7 补后读数：★ noAnchor %d ⇒ %d ／ void %d ⇒ %d ／ pathUnresolved %d ⇒ %d\n",
		before["no-anchor"], after["no-anchor"],
		before["anchorless-void"], after["anchorless-void"],
		before["path-unresolved"], after["path-unresolved"])
	bt := before["no-anchor"] + before["anchorless-void"] + before["path-unresolved"]
	at := after["no-anchor"] + after["anchorless-void"] + after["path-unresolved"]
	fmt.Printf("★ R7 ⇒ ★ **总不判面 %d ⇒ %d（★ 降了 %d 条 ★）**\n", bt, at, bt-at)

	// ★ ③ 而【真错桶】——★ 补错的代价、★ 必须报出来 ★
	repo3, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	findings3, err := repo3.Scan()
	if err != nil {
		return err
	}
	drift := 0
	for _, f := range findings3 {
		if f.Bucket == lineanchorguard.BucketDrift {
			drift++
			fmt.Printf("  ★ 真错：★ %s:%d raw=%s ⇒ %s\n", f.Ref.File, f.Ref.Line, f.Ref.Raw, f.Reason)
		}
	}
	fmt.Printf("★ R7 ⇒ ★ **而【真错桶】= %d（★ 补错的代价、★ 实测 ★）**\n", drift)
	return nil
}

var _ = os.Stdout
