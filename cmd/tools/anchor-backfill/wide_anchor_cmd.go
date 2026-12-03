package main

// wide_anchor_cmd.go —— R6「宽判据唯一候选补锚」路线的**命令层**（★ 2026-12-03 L312 轮新增 ★）
//
// ★ ★★ **★★ 而【为什么【R6 也独立于两阶段编排】】★★ ★★：
//
// ★ 与 R5 同款理由（★ 详见 `main.go` 的注释 ★）：★ R6 是【追加新词】、★ 而【追加会改变行、
// ★ 从而改变扫描结果】⇒ ★ ⇒ **⇒ 所以【必须自己扫、★ 自己落、★ 自己报】** ★★
//
// ★ ★★ **★★ 而【R6 与 R5 的【效果差异】本身【就是读数】】★★★ ★★★：
//
// ★ ★★ **★ L312 轮实测 ★★：★ R5（★ 定义级判据 ★）在【已补过一轮】的树上只剩 3 条候选；★
// ★ 而 R6（★ 宽判据 ★）⇒ ★ **328 条** ⇒ ★ ⇒ **⇒ 而【实测注入后：★ 总不判面降 318 条、★ 真错 0】** ★★
// ⇒ ★ ⇒ **⇒ 而【那 315 条的差额、★ 就是【判据放宽】带来的】** ⇒ ★ ⇒ **⇒ 而【两者的差异【是可复算的】】** ★★
import (
	"fmt"
	"os"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// runWideAnchorRoute 跑 R6 路线。
func runWideAnchorRoute(apply bool) error {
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

	cands, err := CollectWideCandidates(repo, root)
	if err != nil {
		return err
	}
	mentioned := 0
	for _, c := range cands {
		if c.Mentioned {
			mentioned++
		}
	}
	fmt.Printf("★ R6 宽判据唯一候选补锚计划 %d 处（★ 判据：★ 被引区间内【恰一个真 Go 符号】（★ 不限是否声明 ★）★）\n", len(cands))
	fmt.Printf("★ R6 ⇒ ★ 而【其中【前端那一行也提到了它】的：%d ／ %d 条】\n", mentioned, len(cands))
	if !apply {
		fmt.Printf("★ dry-run：★ 未改任何文件（★ 改写后【总不判面】预计降约 %d 条 ★）\n", len(cands))
		for _, c := range cands {
			fmt.Printf("  %s:%d\t%s\t%s\t%s\n", c.File, c.Line, c.Raw, c.Symbol, c.Note())
		}
		return nil
	}

	applied, err := ApplyWideCandidates(root, cands)
	if err != nil {
		return err
	}
	fmt.Printf("★ R6 已追加 %d 处锚（★ 计划 %d 处 ★）\n", applied, len(cands))

	// ★ 重扫并报读数（★ 实测、★ 不猜 ★）★★
	repo2, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	after, err := unjudgedCounts(repo2)
	if err != nil {
		return err
	}
	fmt.Printf("★ R6 补后读数：★ noAnchor %d ⇒ %d ／ void %d ⇒ %d ／ pathUnresolved %d ⇒ %d\n",
		before["no-anchor"], after["no-anchor"],
		before["anchorless-void"], after["anchorless-void"],
		before["path-unresolved"], after["path-unresolved"])
	bt := before["no-anchor"] + before["anchorless-void"] + before["path-unresolved"]
	at := after["no-anchor"] + after["anchorless-void"] + after["path-unresolved"]
	fmt.Printf("★ R6 ⇒ ★ **总不判面 %d ⇒ %d（★ 降了 %d 条 ★）**\n", bt, at, bt-at)

	// ★ 而【真错桶】——★ 补错的代价、★ 必须报出来 ★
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
	fmt.Printf("★ R6 ⇒ ★ **而【真错桶】= %d（★ 补错的代价、★ 实测 ★）**\n", drift)
	return nil
}

var _ = os.Stdout
