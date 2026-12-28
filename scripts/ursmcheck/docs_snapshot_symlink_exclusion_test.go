package ursm_test

// 文件快照不跟踪仓外依赖。用临时链接复现曾经的 scripts/deploy-lib，
// 让排除判据与开发机目录布局和当前仓库里的链接数量无关。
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
	root := t.TempDir()
	outside := t.TempDir()
	for _, dir := range []string{root, outside} {
		if err := os.WriteFile(filepath.Join(dir, "host.sh"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"external": outside,
		"internal": ".",
		"alias.sh": "host.sh",
		"broken":   "missing",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	for path, excluded := range map[string]bool{
		"external/host.sh": true,
		"broken/host.sh":   true,
		"internal/host.sh": false,
		"alias.sh":         false,
		"host.sh":          false,
		"missing/host.sh":  false,
	} {
		if got := docsSnapLineOutOfRepoSymlink(root, path); got != excluded {
			t.Errorf("%s: excluded=%t, want %t", path, got, excluded)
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
