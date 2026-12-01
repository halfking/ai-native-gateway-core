package ursm_test

// agents_md_archive_residual_test.go —— ★ 「主档不许残留已归档块的正文」门（★ L256 轮 ★）。
//
// ★★★ **★ 为什么要有这道门（★ 一条真缺口、★ 本轮当场撞到 ★）★★★：
//
//	★ 现有归档块门（★ `agents_md_archive_block_test.go` ★）判了三条对拍：
//	  ★ **C1**：★ 归档档里某块的段头位置集合 ＝ 清单记录 ★
//	  ★ **C2**：★ 实测正文行数 ＝ 清单记录 ★
//	  ★ **C3**：★ 实测正文 sha256 ＝ 清单记录 ★
//	★ 指针行门判了 **C4**：★ 主档指针行声称的行数 ＝ 清单记录 ★
//	★ ⇒ ⇒ ★★ **⇒ 但没有一条判「主档里是否还残留那块正文」** ★★
//
//	★ ⇒ ⇒ ★ **⇒ 本轮当场撞到那个缺口（★ 实测 ★）**：
//	  ★ 上游 `25a77340c8`／`7aea0254ef` 那两笔的 L254 轮**归档了 L227**（★ 归档档里有一份正文、★
//	  ★   `archive_blocks_manifest.tsv` 里也登记了一条 ★）
//	  ★ ⇒ ★★ **⇒ 而主档里 L227 的 6 行正文**原封不动地留着**、★ 指针行**也没有** ★★
//	  ★ ⇒ ★★ **⇒ ⇒ 同一块正文**同时存在于主档与归档档** ⇒ ★ 状态不自洽 ★★
//	  ★ ⇒ ★★ **⇒ 而当时所有归档门**全绿**（★ EXIT=0 ★）⇒ ⇒ ★★ **⇒ 这就是那条缺口的实证** ★★ ★★
//
// ★★★ **★ 本门怎么判（★ C6 ★）★★：
//
//	★ 对**清单里已登记的每个块** ⇒ ★ **主档里不许再有它的段头** ★
//	★ ⇒ ★ 有 ⇒ ★ 红（★ 并指出块号与主档行号 ★）★★
//
// ★ ★★ **★ 为什么这条判据是「该有的」（★ 而不是「多管闲事」★）★★：
//
//	★ 「归档」这个动作的**语义**是「正文搬走、★ 主档只留指针」★
//	★ ⇒ ★ 若主档仍留着正文 ⇒ ★ **那就等于没归档**（★ 而清单却说它归档了 ★）★
//	★ ⇒ ⇒ ★ 两处正文**同哈希**（★ 实测确实同哈希 ★）⇒ ★ 内容没冲突、★ 但**结构**是两份 ★
//	★ ⇒ ⇒ ★ 而「一份真源」要求**同一块正文只有一处** ★★

import (
	"regexp"
	"testing"
)

// agentsMdResidualHeadRe 抽主档里的块段头（★ 形态：`> ★★★★ **★ Lxxx（…` ★）。
var agentsMdResidualHeadRe = regexp.MustCompile(`^>\s*[★\s]*\*\*[★\s]*(L\d+)[（(★]`)

// TestAgentsMdArchiveNoResidualInMain —— ★ **主档不许残留已归档块的正文** ★。
//
// ★ ★★ **★ 这条为什么是「门」而不是「一次性修正」（★ 重要 ★）★★：
//
//	★ 本轮把那处双份**修掉**之后、★ 若只有一次性修正 ⇒ ★ **下一个撞上同一坑的车道还会再犯** ★
//	★ ⇒ ⇒ ★ 所以它必须**变成一条门** ⇒ ★ 以后任何人归档完却忘了删主档正文 ⇒ ★ **当场红** ★★
func TestAgentsMdArchiveNoResidualInMain(t *testing.T) {
	md, _, manifest, bad := agentsBlockLoad(t)
	if len(bad) > 0 {
		t.Fatalf("★ 真源清单本身有错：%v", bad)
	}
	if len(manifest) == 0 {
		t.Skip("★ 真源清单为空 ⇒ 无素材")
	}

	archived := map[string]bool{}
	for _, e := range manifest {
		archived[e.Block] = true
	}

	residuals := 0
	for i, l := range md {
		m := agentsMdResidualHeadRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if archived[m[1]] {
			residuals++
			t.Errorf("★ 主档第 %d 行：★ 块 **%s** 的正文**还在主档里**、★ 而它已被登记为「已归档」"+
				"（★ 清单 %s 里有它、★ 归档档里也有一份 ★）⇒ ★ **等于没归档** ★⇒ ★ "+
				"请删掉主档这段正文、★ 并按工具的格式留一行【归档指针】",
				i+1, m[1], agentsBlockManifestRel)
		}
	}
	if residuals == 0 {
		t.Logf("★ 主档 %d 行 ⇒ 清单 %d 块（★ 已归档）⇒ ★ **主档里没有残留任何已归档块的正文** ★",
			len(md), len(archived))
	}
}

// TestAgentsMdArchiveResidualGateBites —— ★ **本门的负控**：★ 造一处残留 ⇒ ★ 必须红 ★。
//
// ★ ★★ **★ 为什么必须有（★ 恒绿门的形态 ★）★★：
//
//	★ 一条只会「报残留」的判据、★ 若判据本身写错 ⇒ ★ 它会**恒绿** ★
//	★ ⇒ ⇒ ★ 所以要用**故障注入**证明它**真的咬得住** ★⇒ ★ 与本仓既有负控同款 ★★
func TestAgentsMdArchiveResidualGateBites(t *testing.T) {
	md, _, manifest, bad := agentsBlockLoad(t)
	if len(bad) > 0 {
		t.Fatalf("★ 真源清单本身有错：%v", bad)
	}
	if len(manifest) == 0 {
		t.Skip("★ 真源清单为空 ⇒ 无素材")
	}
	archived := map[string]bool{}
	for _, e := range manifest {
		archived[e.Block] = true
	}

	// ★ 挑一个**清单里已登记**、★ 而**主档里没有**的块（★ 拿它当残留素材 ★）
	pick := ""
	for block := range archived {
		present := false
		for _, l := range md {
			if m := agentsMdResidualHeadRe.FindStringSubmatch(l); m != nil && m[1] == block {
				present = true
				break
			}
		}
		if !present {
			pick = block
			break
		}
	}
	if pick == "" {
		t.Skip("★ 找不到「已归档但主档里没有」的块 ⇒ 无素材")
	}

	// ★ 注入：★ 把它的段头**塞回主档** ⇒ ★ 判据必须**多报出 1 处** ★
	// ★ ★★ **★ 为什么比「恰好 1 处」更严（★ 本轮踩到 ★）★★：
	// ★ 注入前主档里**本来就可能**有残留（★ 本轮就有一处：★ 上游 L227 ★）
	// ★ ⇒ ★ 负控若断言「注入后恰好 1 处」⇒ ★ **只要主档本来有残留、★ 负控就误红** ★
	// ★ ⇒ ⇒ ★ 所以改成「**注入后 ＝ 注入前 ＋ 1**」⇒ ★ 判据对既有残留**免疫** ★★
	before := 0
	for _, l := range md {
		if m := agentsMdResidualHeadRe.FindStringSubmatch(l); m != nil && archived[m[1]] {
			before++
		}
	}
	injected := append([]string{}, md...)
	injected = append([]string{"> ★★★★ **★ " + pick + "（★ 注入的残留 ★）"}, injected...)
	after := 0
	for i, l := range injected {
		m := agentsMdResidualHeadRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if archived[m[1]] {
			after++
			t.Logf("★ 负控命中：★ 主档第 %d 行 ★ 块 %s ★ 被判为残留 ★", i+1, m[1])
		}
	}
	if after != before+1 {
		t.Fatalf("★ 负控失灵：★ 注入一处残留后、★ 期望残留数 **%d → %d**、★ 实得 %d",
			before, before+1, after)
	}
}
