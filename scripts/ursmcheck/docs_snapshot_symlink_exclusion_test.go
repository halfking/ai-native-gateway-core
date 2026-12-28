package ursm_test

// docs_snapshot_symlink_exclusion_test.go —— 「仓外符号链接路径不可判」这条
// **判据面修正**的防回退门（★ 2026-12-02 12h 修订审计轮 ★）
//
// # ★★ 这道门钉住的是什么 ★★
//
// ★ 门与探针在判「引用超前（pre）」时，★ 会用**当前工作树**的 `os.Stat` ／
//   `os.path.exists` 去看候选路径在不在 ★
//
//	★ 而本仓的 `scripts/deploy-lib` 是**指向仓外独立仓**的符号链接 ★
//	  （★ git 里 mode 120000、★ 内容是 19 字节的链接目标串 ★）
//	★ ⇒ ★ 在**任何快照树**里、★ `scripts/deploy-lib/xxx.sh` 都**不存在**
//	  （★ `git cat-file` 回 `missing` ★）⇒ ★ 判据落到「引用超前」
//	★ ⇒ ★ 而当前工作树里 `os.Stat` **跟穿符号链接**能命中那个**仓外**的文件
//	  ⇒ ★ 于是被判成「当前树有、快照树当时没有」★ ⇒ ★ **14 条假真错** ★
//
// ★ ★★ 而这些文件**从来就不在这个仓的 git 里** ★
//
//	★ ⇒ ★ 它们**不是**「行号漂移」、★ 也**不是**「引用超前」★
//	★ ⇒ ★ 它们**根本不可判**（★ 判据面压根够不着 ★）★★
//
// ★ ★★ 为什么是「结构性排除」而不是「登记进基线」★★
//
//	★ 基线契约 C2 要求「每一条都必须**仍然越界**」⇒ ★ 登记进去就必须**永远**越界 ★
//	★ 而 `scripts/deploy-lib` 是**独立仓**（★ deploy-lib/ ★）⇒ ★ 它**会持续漂移** ★
//	★ ⇒ ★ 登记法要么长期挂着一批**判不了**的条目、★ 要么每次漂移都要重登 ★
//	★ ⇒ ★ **结构性排除**才是稳的 ★
//
// ★ ★★ 关键验证（★ 本轮实测 ★）★★：
//
//	★ 修前：★ 实测真错 **72** 条 ／ 基线 58 行 ⇒ ★ 多出 14 条（★ 全是假真错 ★）
//	★ 修后：★ 实测真错 **58** 条 ／ 基线 58 行 ⇒ ★ **逐条相等、零基线改动** ★
//	★ ⇒ ★ 这条读数是「判据面修正正确」的**决定性证据** ★
//
// # ★★ 为什么这道门要同时守住「排除」与「不误伤」两面 ★★
//
//	★ 只守「排除」⇒ ★ 有人把排除写成「一律排除所有符号链接」⇒
//	  ★ **仓内**符号链接（★ 实测有 2 个 ★）的引用会被误判 ⇒ ★ 假红 ★
//	★ ⇒ ★ 所以必须同时钉住「仓内链接**照常判**」 ★

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDocsSnapshotOutOfRepoSymlinkDetection 钉住**排除判据本身**的行为。
//
// ★ 三个用例：★ 仓外链接 ⇒ 排除 ／ 仓内链接 ⇒ 不排除 ／ 普通路径 ⇒ 不排除 ★
func TestDocsSnapshotOutOfRepoSymlinkDetection(t *testing.T) {
	root := docsSnapLineRoot(t)

	// ★ ① 仓外符号链接 ⇒ ★ 必须被识别为「不可判」★★
	//   ★ 2026-12-29：★ 原夹具是本仓旧软链 `scripts/deploy-lib/host.sh`；★ 该软链已在
	//   `8706d380a5`（2026-12-28）被删除（改走 `scripts/deploy-lib-resolve.sh` 共享源解析 SSOT）⇒
	//   ★ 本仓现已**没有**仓外软链 ⇒ ★ 夹具改为**自建临时仓**（★ 不依赖本仓现状、★ 判据不因此变松 ★）★
	{
		base := t.TempDir()
		repo := filepath.Join(base, "repo")
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(filepath.Join(repo, "scripts"), 0o755); err != nil {
			t.Fatalf("建临时仓失败：%v", err)
		}
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatalf("建仓外目录失败：%v", err)
		}
		if err := os.WriteFile(filepath.Join(outside, "host.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatalf("写仓外文件失败：%v", err)
		}
		if err := os.Symlink(outside, filepath.Join(repo, "scripts", "deploy-lib")); err != nil {
			t.Skipf("★ 本机建不了符号链接（%v）⇒ 跳过仓外软链夹具 ★", err)
		}
		if !docsSnapLineOutOfRepoSymlink(repo, "scripts/deploy-lib/host.sh") {
			t.Errorf("★ 临时仓里指向仓外的 scripts/deploy-lib 应被判为「不可判」 ★")
		}
		// ★ 对照：★ 同一个临时仓里指向**仓内**的软链 ⇒ ★ 不得被排除 ★
		if err := os.WriteFile(filepath.Join(repo, "inside.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatalf("写仓内文件失败：%v", err)
		}
		if err := os.Symlink(filepath.Join(repo, "inside.sh"), filepath.Join(repo, "scripts", "inside-link.sh")); err != nil {
			t.Skipf("★ 本机建不了符号链接（%v）⇒ 跳过仓内软链对照 ★", err)
		}
		if docsSnapLineOutOfRepoSymlink(repo, "scripts/inside-link.sh") {
			t.Errorf("★ 临时仓里的仓内软链被误判为仓外 ⇒ 排除判据过宽（会漏判真错）★")
		}
	}
	// ★ ② 仓内符号链接（★ 实测存在 1 个：★ 2026-12-28 后 `blue-green-deploy-recovery.md` 已由软链改为普通文件 ★）⇒ ★ **不得**被排除 ★
	//   ⇒ ★ 否则它们身上的真错会被**放过**（★ 那是漏判、★ 比假红更坏 ★）
	inRepo := []string{
		"docs/02-resources/research/pricing/scripts/vendor_pricing_table.py",
	}
	for _, p := range inRepo {
		full := filepath.Join(root, p)
		if _, err := os.Lstat(full); err != nil {
			t.Skipf("★ %s 在本工作树里不存在 ⇒ ★ 跳过本用例 ★", p)
		}
		if docsSnapLineOutOfRepoSymlink(root, p) {
			t.Errorf("★ %s 是**仓内**符号链接、★ 不该被排除（★ 排除它 ⇒ 漏判真错 ★）", p)
		}
	}
	// ★ ③ 普通路径 ⇒ ★ 不排除 ★
	for _, p := range []string{"admin/providers.go", "docs/12小时内修订审计-20261201-0713.md"} {
		if docsSnapLineOutOfRepoSymlink(root, p) {
			t.Errorf("★ 普通路径 %s 被误判为仓外符号链接 ★", p)
		}
	}
}

// TestDocsSnapshotExcludedSymlinkPathsAreNotInBaseline 钉住**基线与实测的关系**：
// ★ 被排除的路径**不许**出现在基线里 ★
// ★ ⇒ ★ 这是「排除」与「登记」两条路的**分界** ★
//
//	★ 若有人后来改口、★ 想把仓外路径登记进基线 ⇒ ★ 本门会红 ★
//	★ ⇒ ★ 逼着走「判据面修正」这条**结构性**的路 ★
func TestDocsSnapshotExcludedSymlinkPathsAreNotInBaseline(t *testing.T) {
	root := docsSnapLineRoot(t)
	rows, bad := docsSnapLineReadBaseline(t, root)
	if len(bad) > 0 {
		t.Fatalf("基线形状坏了：\n  %s", strings.Join(bad, "\n  "))
	}
	for _, r := range rows {
		for _, c := range docsSnapLineCandidates(r.Doc, r.Raw) {
			if docsSnapLineOutOfRepoSymlink(root, c) {
				t.Errorf("★ 基线里的 %s｜%s:%d 指向**仓外符号链接路径** %s ⇒ ★ "+
					"那条路径**不可判**、★ 不该进基线（★ 不可判的东西进基线 ⇒ C2 契约要求它**永远**越界 ★）★",
					r.Doc, r.Raw, r.Line, c)
			}
		}
	}
}
