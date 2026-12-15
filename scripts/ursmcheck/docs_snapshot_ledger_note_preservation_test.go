//go:build !integration

package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// docs_snapshot_ledger_note_preservation_test.go —— 快照登记册【重钉不许抹掉人工 note】的钉测
// （★ 2026-12-15 L432 轮实测到的缺陷 ★）。
//
// ★★★ 这道门防的是什么（★ 缺陷的根因 ★★★）★★
//
// ★ 仓内生成器 `scripts/tools/docs_snapshot_ledger_gen.py` 的 `render()` 里：
//
//	if not sha:
//	    note = '★ 最后修改提交不可寻址（★ 需人工核 ★）'
//	out.append(f'{rel}\t{sha}\t{date}\t{refs}\t{anchored}\t{note}')
//
// ★ ⇒ **note 列只有在「sha 不可寻址」时才被写、★ 其余情形一律写空串** ★
// ★ ⇒ ⇒ **每轮重钉登记册 ⇒ 人工写过的 note 会被静默抹掉** ★
//
// ★★★ 而这个副作用**没有任何门会报出来**（★ 门只看 sha／refs／anchored ★）★★★
//
// ★ 实测形态（L432 轮连续三轮都撞上）：★
//
//   - `docs/12小时内修订审计-2026-12-15-0745.md` 那一行带一句人工 note
//     （★「独立复验轮：F1-F4 属实 + P1 窗口口径差异登记」★）；
//   - 跑一次生成器 ⇒ **note 变成空**；
//   - **登记册的行数、sha、refs 全对** ⇒ 门绿 ⇒ ⇒ **信息静默丢失** ★
//
// ★⇒ ⇒ ⇒ **⇒ 本门钉住「★ 重钉 ⇒ 既有 note 仍在 ★」这条性质 ★**
//
// ★★ 判据（★ 两条 ★★）：
//
//	C1 ★ **生成器必须支持保留既有 note**：★ 对着一份「带 note 的迷你台账」跑一次
//	   生成器 ⇒ ★ 那条 note 必须**逐字仍在**（★ 既有为空则仍为空 ★）。
//	C2 ★ **量具自证（★ 防假绿 ★）**：★ 把生成器改回「不保留 note」的形态 ⇒
//	   C1 **必须红** ⇒ ⇒ 证明 C1 真的咬得住、★ 不是恒绿。
//
// ★★ 跑法：
//
//	go test ./scripts/ursmcheck/ -run 'TestDocsSnapshotLedgerNotePreservation' -count=1

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	docsNoteGenRel = "scripts/tools/docs_snapshot_ledger_gen.py"
	docsNoteTplRel = "scripts/ursmcheck/docs_snapshot_ledger.tsv"
)

// docsNoteGenRepoRoot 返回仓根。
func docsNoteGenRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	dir := wd
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, docsNoteGenRel)); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("★ 从 %s 往上没找到 %s", wd, docsNoteGenRel)
	return ""
}

// docsNoteRunGen 在【一次性目录】里跑一次生成器（★ 不碰仓内台账 ★）。
//
// ★★ 关键设计（★ 踩过一次 ★）★★：★ 生成器从 **`--out` 指向的那个文件**里读既有 note
// （★ 因为真实用法里 `--out` 就是登记册本身、★ 它带着人工写过的 note ★）
// ⇒ ⇒ ★ 所以本门必须让「★ 带 note 的种子文件 ★」**就是** `--out` 路径 ★
// ⇒ ⇒ ★ 否则种子在别处、`--out` 指向不存在的文件 ⇒ ★ 读到空 note ⇒ ★ 假红 ★
//
// ★ 参数 mutateGen 非空时、★ 先把生成器源码按该替换改一遍（★ 用负控 ★）。
func docsNoteRunGen(t *testing.T, root, seed string, mutateGen string) string {
	t.Helper()
	dir := t.TempDir()

	gen := filepath.Join(dir, "gen.py")
	src, err := os.ReadFile(filepath.Join(root, docsNoteGenRel))
	if err != nil {
		t.Fatalf("读生成器失败：%v", err)
	}
	code := string(src)
	// ★★ 必须把 `REPO` 覆盖成**真仓路径** ★★ ——
	// ★ 生成器用 `os.path.dirname(...__file__)` 推 REPO、★ 而本门把生成器**复制到临时目录** ★
	// ★ ⇒ ★ 不覆盖的话 REPO 指向临时目录 ⇒ ★ 它扫的根本不是真仓 ⇒ ★ 产物里一条都没有 ★
	// ★ ⇒ ★ 这是本门首版踩的第二个坑（★ 第一个坑是「造假路径」★）⇒ ★ 留痕。
	repoLine := "REPO = " + strconv.Quote(root)
	repoRe := regexp.MustCompile(`(?m)^REPO = .*$`)
	if !repoRe.MatchString(code) {
		t.Fatalf("★ 生成器里找不到 REPO 赋值行 ⇒ ★ 量具本身变了（★ 本门的替换策略失效 ★）")
	}
	code = repoRe.ReplaceAllString(code, repoLine)
	if mutateGen != "" {
		if !strings.Contains(code, mutateGen) {
			t.Fatalf("★ 负控用的替换目标在生成器里不存在（★ 量具本身变了 ★）：%q", mutateGen)
		}
		code = strings.Replace(code, mutateGen,
			"            note = ''", 1)
	}
	if err := os.WriteFile(gen, []byte(code), 0o644); err != nil {
		t.Fatalf("写临时生成器失败：%v", err)
	}

	// ★ `--out` 就是种子文件本身（★ 让生成器能读到种子里的 note ★）。
	out := filepath.Join(dir, "out.tsv")
	if err := os.WriteFile(out, []byte(seed), 0o644); err != nil {
		t.Fatalf("写种子台账失败：%v", err)
	}

	cmd := exec.Command("python3", gen, "--out", out)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("★ 生成器跑失败：%v\n%s", err, b)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("读生成器产物失败：%v", err)
	}
	return string(raw)
}

// docsNoteLookup 取生成器产物里某一行的 note 列。
func docsNoteLookup(text, rel string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, rel+"\t") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) >= 6 {
			return strings.Join(parts[5:], "\t"), true
		}
	}
	return "", false
}

// TestDocsSnapshotLedgerNotePreservation —— C1：重钉不许抹掉既有 note。
func TestDocsSnapshotLedgerNotePreservation(t *testing.T) {
	root := docsNoteGenRepoRoot(t)

	// ★ 选**两条仓内真实存在**的 docs 路径（★ 生成器的 build() 只处理 docs_with_refs() 的真实文件 ★
	// ★ ⇒ ★ 造一个假路径 ⇒ 它压根不会出现在产物里 ⇒ ★ 那是测试设计错、★ 不是缺陷 ★）。
	// ★ 第一条：★ 迷你台账里给它写 note ⇒ 断言「★ 重钉后仍在 ★」★
	// ★ 第二条：★ 迷你台账里给它留空 ⇒ 断言「★ 重钉后仍为空、★ 不许凭空造 ★」
	relWith, relWithout := docsNotePickTwoRealRels(t, root)

	// ★ 造一份「★ 带 note 的迷你台账 ★」（★ 真实台账有 1878 行、★ 本门只取形状 ★）。
	const marker = "★ 这是人工写的 note、★ 重钉必须保留 ★"
	seed := "file\tsnapshot_sha\tsnapshot_date\trefs\tanchored_refs\tnote\n" +
		relWith + "\tdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef\t2026-12-15\t3\t1\t" + marker + "\n" +
		relWithout + "\tdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef\t2026-12-15\t3\t1\t\n"

	got := docsNoteRunGen(t, root, seed, "")

	// ★ 断言 1：★ note 列必须**逐字仍在** ★。
	note, found := docsNoteLookup(got, relWith)
	if !found {
		t.Fatalf("★ 迷你台账里的真实路径 %q 在生成器产物里**不存在** ⇒ ★ 判据面选错了（★ 生成器只处理 docs_with_refs() 的文件 ★）",
			relWith)
	}
	if note != marker {
		t.Fatalf("★ **重钉把人工 note 抹掉了** ⇒ ★ 登记册静默丢信息（★ 门只看 sha／refs ★ ⇒ 不会报出来 ★）\n"+
			"★ 期望 note=%q ／ 实测 note=%q", marker, note)
	}

	// ★ 断言 2：★ 既有为空 ⇒ 仍为空（★ 不许凭空造 note ★）。
	if n, found := docsNoteLookup(got, relWithout); found && n != "" {
		t.Fatalf("★ 既有为空的那行凭空长出了 note（读数 %q）⇒ 生成器不许造 note", n)
	}

	t.Logf("★ 重钉后人工 note 逐字保留（★ 且空白行仍为空白 ★）")
}

// docsNotePickTwoRealRels 从仓内真实台账里挑**两条不同**的 docs 路径。
//
// ★★ 为什么必须是「★ 真实存在的 ★」★★：★ 生成器的 `build()` 只处理 `docs_with_refs()`
// 的真实文件 ⇒ ★ 造一个假路径 ⇒ 它压根不会出现在产物里 ⇒ ★★ **那是测试设计错、不是缺陷 ★★
// ⇒ ⇒ ★ 踩过一次（★ 首版钉测用 `docs/audit/2026-12/example.md` ⇒ C1 假红 ★）⇒ ★ 留痕。
func docsNotePickTwoRealRels(t *testing.T, root string) (string, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, docsNoteTplRel))
	if err != nil {
		t.Fatalf("读真实台账失败：%v", err)
	}
	var rels []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "docs/") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 6 {
			continue
		}
		rels = append(rels, parts[0])
	}
	if len(rels) < 2 {
		t.Fatalf("★ 真实台账里可用的 docs 路径不足 2 条（读到 %d 条）", len(rels))
	}
	return rels[0], rels[1]
}

// TestDocsSnapshotLedgerNotePreservationHasTeeth —— C2：负控。
// ★ 把生成器改回「★ 不保留 note ★」的形态 ⇒ C1 的断言必须红 ★。
func TestDocsSnapshotLedgerNotePreservationHasTeeth(t *testing.T) {
	root := docsNoteGenRepoRoot(t)

	relWith, relWithout := docsNotePickTwoRealRels(t, root)
	const marker = "★ 这是人工写的 note、★ 重钉必须保留 ★"
	seed := "file\tsnapshot_sha\tsnapshot_date\trefs\tanchored_refs\tnote\n" +
		relWith + "\tdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef\t2026-12-15\t3\t1\t" + marker + "\n" +
		relWithout + "\tdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef\t2026-12-15\t3\t1\t\n"

	// ★ 负控：★ 把「沿用既有 note」那一行换成「恒空」⇒ note 必被抹掉 ★。
	got := docsNoteRunGen(t, root, seed, "            note = existing_notes.get(rel, '')")

	if n, found := docsNoteLookup(got, relWith); !found || n == marker {
		t.Fatalf("★ 量具自证失败：★ 负控里 note 仍在（读数 %q found=%v）⇒ ★ C1 恒绿 ⇒ ★ 判据没咬住",
			n, found)
	}
	t.Logf("★ 负控通过：★ 去掉「沿用既有 note」后 note 被抹掉 ⇒ ★ C1 真咬得住 ★")
}
