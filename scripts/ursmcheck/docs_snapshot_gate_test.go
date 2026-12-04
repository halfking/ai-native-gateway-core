package ursm_test

// docs_snapshot_gate_test.go —— `docs/` 快照档「历史树可寻址性」门（★ 2026-12-01 L251 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ handoff §5.2 写着：★ 「`AGENTS.md` 78 处、★ `docs/` 2.1 万处**行号引用**未纳入本门
//   ⇒ ★ 若要纳入、★ 需**另立口径**（★ `docs/` 那些是**历史审计快照**、★ 行号**本来就该停在当时**
//   ⇒ ★ 用现行代码判它们是**错的口径**）★」★
//
// ★★ 而「另立口径」这件事、★ 有两个不可省的前置：★★
//
//	★ **① 「当时的树」找不找得回来**（★ **可寻址性** ★）★
//	  ⇒ ★ 没有它、★ 「按快照当时的树判」就是一句空话 ★
//	★ **② 「那棵树上的行号还指不指得到东西」**（★ 那才是**判定** ★）★
//	  ⇒ ★ 那是**下一步**（★ 本轮只做 ① ★）★
//
// ★★ 本门做的正是 ① ：★★
//
//	★ 把 `docs/` 下**每一份含行号引用的 md** 登记成一行 ★
//	  ⇒ ★ 每行记下「它最后一次被改的那笔提交」＝**它当时的树** ★
//	★ ⇒ ★ **判它那棵快照树在本仓历史里可不可寻址** ★
//	★ ⇒ ★ 并把「**不可寻址**」变成**看得见的红项**（★ 而不是沉默的「不判」 ★）
//
// ★★ 为什么这件事今天才做得成（★ 本轮实测的三条 ★）：★★
//
//	★ **① `docs/` 里 23,764 处行号引用、★ 带复合锚的只有 0 处** ★
//	  ⇒ ★★ **⇒ 「给它们补复合锚」这条路对历史快照**不适用**（★ 快照不该被改 ★）★★
//	  ⇒ ★★ **⇒ 正解只能是「按快照当时的树判」★★**（★ 与 handoff §5.2 一致 ★）
//	★ **② 快照树 100% 可寻址**：★ 实测 **1,779 份文档、★ 全部**找得到引入/最后修改它们的提交 ★
//	  ⇒ ★★ **⇒ handoff §5.2 说的「需要历史树的可寻址性」这个前置、★ 本轮**证成**了 ★★**
//	★ **③ 批量 git log 的解析**在不同 flags 下给出**两个不同的数**（★ 1,427 vs 933 ★）
//	  ⇒ ★★ **⇒ 「量具的量具也有盲区」**：★ 同一份数据、★ 两种解析、★ 两个数 ★★
//	  ⇒ ★★ **⇒ 修法：★ ① 用 `-z`（★ git 不给非 ASCII 路径加引号 ★）★ ② 对没命中的**逐文件权威查询**补齐 ★**
//	    ③ **抽样 25 份与逐文件查询对拍：0 不一致** ★ ⇒ ★ **⇒ 现在的数才可信** ★★
//
// # ★★ 判据（★ 5 条 ★）★★
//
//	C1 ★ **台账不许腐坏**：★ 每行 6 列齐全；★ `file` 在仓里存在；
//	   ★ `snapshot_sha` 是 40 位十六进制；★ `refs`／`anchored_refs` 与**实测**一致。
//	C2 ★ **死行红**（★ 沿 L231／L233／L239 那条主线：★ 债带着「当时」的理由、★ 理由会过期 ★
//	   ⇒ ★ **过期的那条必须删** ★）：★ 台账里的每一份文档必须**仍在仓里**、★ 且**仍含行号引用**
//	   ⇒ ⇒ ★ 文档被删、★ 或它的行号引用被清空 ⇒ ★ **那一行必须跟着删** ★
//	C3 ★ **覆盖率不许少**：★ 仓里「含行号引用的 docs md」必须**全部登记**
//	   ⇒ ⇒ ★ 新增一份带行号引用的文档而**不登记** ⇒ ★ 红（★ 债不许偷偷溜进来 ★）
//	C4 ★ **历史树必须可寻址**：★ 每行的 `snapshot_sha` 必须在本仓历史里存在
//	   ⇒ ⇒ ★ 「当时的树」找不到 ⇒ ★ 红（★ 那是 handoff §5.2 的前置条件 ★）
//	C5 ★ **负控**：★ 台账被篡改（★ sha 改错／refs 数改错／删掉一行 ★）⇒ 必须报红。
//
// # ★★★ `snapshot_sha` 的口径（★ 以及【最容易踩的那个坑】★★★）
//
//	★ **口径**：`snapshot_sha` ＝ **该文件最后一次被改的那笔提交**（★ 40 位 commit SHA ★）
//	  ⇒ ★ 那笔提交的树 ＝ **它当时的树** ★
//	★ ★★ 而【最容易踩的坑】★★：
//	  ★ ★★ **`git hash-object <file>` 给的是【blob hash】、★ 不是【commit SHA】★★ ★
//	  ★ ★★ ⇒ ★ 写成 blob hash ⇒ ★ **门会红「在本仓历史里不可寻址」** ★
//	    （★ 因为 C4 判的是【**提交**在历史里存在】、★ 而 blob 不在 `git cat-file` 的
//	      **commit** 类目里 ★）★
//	  ★ ⇒ ★ **两种 sha 对同一份文档「看着都对」**（★ blob 描述内容、★ commit 描述树 ★）
//	    ★★ ⇒ ★★ **不写下来、★ 下一轮就会再踩一次** ★★
//	  ★ ⇒ ★★ **正解**：★ 用 `git log -1 --format=%H -- <path>` 取**最后一次修改的提交** ★★
//	    ★ 或用仓内既有生成器 `scripts/tools/docs_snapshot_ledger_gen.py`（★ 口径与本门同款 ★）★★
//
// # ★★ 诚实边界 ★★
//
//	★ 本门只判「**可寻址性**」＋「**登记完整性**」★ ⇒ ★ **不判**「那棵树上的行号指不指得到东西」★
//	  ⇒ ★ 那是**下一步**（★ 需要把那棵树 checkout 出来再扫一遍 ★）★
//	★ 本门扫 `docs/` 下的 **md**（★ 仓里的文档快照都是 md ★）；★ **不扫** `AGENTS.md`
//	  （★ 那个已被 `agents_md_line_ref_test.go` 覆盖 ★）与 `AGENTS-archive-20261031.md`
//	  （★ 那是归档快照、★ 由 `agents_md_archive_pointer_test.go` 覆盖 ★）。

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	docsSnapLedgerFile = "scripts/ursmcheck/docs_snapshot_ledger.tsv"
	docsSnapDocsRoot   = "docs"
	docsSnapRefPattern = `([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?`
	docsSnapAnchorPatt = `([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?#([A-Za-z0-9_\-]+)`
)

var (
	docsSnapRefRe    = regexp.MustCompile(docsSnapRefPattern)
	docsSnapAnchorRe = regexp.MustCompile(docsSnapAnchorPatt)
	docsSnapSHARe    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// docsSnapRow 是台账的一行。
type docsSnapRow struct {
	File     string
	SHA      string
	Date     string
	Refs     int
	Anchored int
}

// docsSnapRoot 返回仓根目录。
func docsSnapRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// docsSnapReadLedger 读台账（★ 返回行与解析错误 ★）。
func docsSnapReadLedger(t *testing.T, root string) ([]docsSnapRow, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, docsSnapLedgerFile))
	if err != nil {
		t.Fatalf("读 %s：%v", docsSnapLedgerFile, err)
	}
	lines := strings.Split(string(raw), "\n")
	var rows []docsSnapRow
	var bad []string
	for i, ln := range lines {
		if i == 0 {
			if !strings.HasPrefix(ln, "file\tsnapshot_sha") {
				bad = append(bad, fmt.Sprintf("台账第 %d 行不是表头", i+1))
			}
			continue
		}
		if strings.TrimSpace(ln) == "" {
			continue
		}
		f := strings.Split(ln, "\t")
		if len(f) < 6 {
			bad = append(bad, fmt.Sprintf("台账第 %d 行只有 %d 列（★ 期望 6 列 ★）", i+1, len(f)))
			continue
		}
		refs, err1 := strconv.Atoi(f[3])
		anc, err2 := strconv.Atoi(f[4])
		if err1 != nil || err2 != nil {
			bad = append(bad, fmt.Sprintf("台账第 %d 行的 refs/anchored_refs 不是数字：%q/%q", i+1, f[3], f[4]))
			continue
		}
		rows = append(rows, docsSnapRow{File: f[0], SHA: f[1], Date: f[2], Refs: refs, Anchored: anc})
	}
	return rows, bad
}

// docsSnapScanDocs 扫 `docs/` 下所有含行号引用的 md（★ 返回 file → (refs, anchored) ★）。
func docsSnapScanDocs(root string) (map[string][2]int, error) {
	out := map[string][2]int{}
	base := filepath.Join(root, docsSnapDocsRoot)
	err := filepath.Walk(base, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".md") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s := string(b)
		n := len(docsSnapRefRe.FindAllString(s, -1))
		if n == 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = [2]int{n, len(docsSnapAnchorRe.FindAllString(s, -1))}
		return nil
	})
	return out, err
}

// docsSnapSHAExists 批量问 git：★ 这些 sha 在仓里可不可寻址（★ 用 --batch-check ⇒ 一次问完 ★）。
func docsSnapSHAExists(t *testing.T, root string, shas []string) map[string]bool {
	t.Helper()
	res := map[string]bool{}
	if len(shas) == 0 {
		return res
	}
	cmd := exec.Command("git", "cat-file", "--batch-check")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git cat-file --batch-check：%v", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, ln := range lines {
		if i >= len(shas) {
			break
		}
		fields := strings.Fields(ln)
		if len(fields) >= 2 && fields[1] == "commit" {
			res[shas[i]] = true
		}
	}
	return res
}

// docsSnapJudge 是判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
func docsSnapJudge(root string, rows []docsSnapRow, ledgerBad []string, scan map[string][2]int, shaOK map[string]bool) []string {
	var bad []string
	bad = append(bad, ledgerBad...)

	registered := map[string]bool{}
	for _, r := range rows {
		registered[r.File] = true

		// ★ C1：形状与数值不许腐坏 ★
		if !docsSnapSHARe.MatchString(r.SHA) {
			bad = append(bad, fmt.Sprintf("台账 %s：snapshot_sha %q 不是 40 位十六进制", r.File, r.SHA))
		} else if !shaOK[r.SHA] {
			// ★ C4：历史树必须可寻址 ★
			bad = append(bad, fmt.Sprintf("台账 %s：snapshot_sha %s **在本仓历史里不可寻址**（★ 当时的树找不回来 ⇒ handoff §5.2 的前置条件没了 ★）", r.File, r.SHA))
		}
		if _, err := os.Stat(filepath.Join(root, r.File)); err != nil {
			// ★ C2：死行红（★ 文档没了 ⇒ 台账那一行必须删 ★）
			bad = append(bad, fmt.Sprintf("台账 %s：★ 文件已不在仓里 ⇒ 这一行必须删（★ 债过期了就要删 ★）", r.File))
			continue
		}
		got, ok := scan[r.File]
		if !ok {
			// ★ C2：死行红（★ 它的行号引用被清空了 ⇒ 台账那一行必须删 ★）
			bad = append(bad, fmt.Sprintf("台账 %s：★ 它已经不含行号引用了 ⇒ 这一行必须删（★ 债过期了就要删 ★）", r.File))
			continue
		}
		if got[0] != r.Refs || got[1] != r.Anchored {
			// ★ C1：数值不许腐坏 ★
			bad = append(bad, fmt.Sprintf("台账 %s：实测 refs/anchored = %d/%d，★ 台账写的是 %d/%d ⇒ 台账腐坏了",
				r.File, got[0], got[1], r.Refs, r.Anchored))
		}
	}

	// ★ C3：覆盖率不许少（★ 新增带引用的文档而不登记 ⇒ 红 ★）
	for f := range scan {
		if !registered[f] {
			bad = append(bad, fmt.Sprintf("仓里 %s 含行号引用但**没登记** ⇒ 债不许偷偷溜进来", f))
		}
	}
	return bad
}

// TestDocsSnapshotLedgerMatchesReality —— 台账必须与仓现状一致，且每行的快照树可寻址。
func TestDocsSnapshotLedgerMatchesReality(t *testing.T) {
	root := docsSnapRoot(t)
	rows, ledgerBad := docsSnapReadLedger(t, root)
	scan, err := docsSnapScanDocs(root)
	if err != nil {
		t.Fatalf("扫 docs：%v", err)
	}
	uniq := map[string]bool{}
	for _, r := range rows {
		uniq[r.SHA] = true
	}
	shas := make([]string, 0, len(uniq))
	for s := range uniq {
		shas = append(shas, s)
	}
	shaOK := docsSnapSHAExists(t, root, shas)

	refs, anchored := 0, 0
	for _, v := range scan {
		refs += v[0]
		anchored += v[1]
	}
	t.Logf("★ 台账 %d 行 ／ 仓里含行号引用的 docs md %d 份 ／ 引用 %d 处（★ 其中带复合锚 %d 处 ★）",
		len(rows), len(scan), refs, anchored)
	t.Logf("★ 唯一快照树 %d 棵 ／ 可寻址 %d 棵", len(uniq), len(shaOK))

	bad := docsSnapJudge(root, rows, ledgerBad, scan, shaOK)
	for _, b := range bad {
		t.Errorf("★ %s", b)
	}
	if len(bad) == 0 {
		t.Logf("★ 台账与仓现状**逐条一致**、★ %d 棵快照树**全部可寻址**", len(uniq))
	}
}

// TestDocsSnapshotJudgeHasTeeth —— 量具自证：★ 台账被篡改必须报红 ★。
func TestDocsSnapshotJudgeHasTeeth(t *testing.T) {
	root := docsSnapRoot(t)
	rows, ledgerBad := docsSnapReadLedger(t, root)
	if len(rows) == 0 {
		t.Skip("★ 台账是空的 ⇒ 负控无素材")
	}
	scan, err := docsSnapScanDocs(root)
	if err != nil {
		t.Fatalf("扫 docs：%v", err)
	}
	uniq := map[string]bool{}
	for _, r := range rows {
		uniq[r.SHA] = true
	}
	shas := make([]string, 0, len(uniq))
	for s := range uniq {
		shas = append(shas, s)
	}
	shaOK := docsSnapSHAExists(t, root, shas)

	// ★ 负控①：★ 把第一行的 sha 改成一个不存在的 ★
	bad1 := append([]docsSnapRow{}, rows...)
	bad1[0].SHA = strings.Repeat("0", 40)
	if got := docsSnapJudge(root, bad1, ledgerBad, scan, shaOK); len(got) == 0 {
		t.Errorf("★ 负控①（sha 改成不存在的）：★ 没有报出来 ⇒ 判据恒绿")
	} else {
		t.Logf("★ 负控①（sha 改成不存在的）：★ 报出 %d 条", len(got))
	}

	// ★ 负控②：★ 把第一行的 refs 数改错 ★
	bad2 := append([]docsSnapRow{}, rows...)
	bad2[0].Refs = bad2[0].Refs + 7
	if got := docsSnapJudge(root, bad2, ledgerBad, scan, shaOK); len(got) == 0 {
		t.Errorf("★ 负控②（refs 数改错）：★ 没有报出来 ⇒ 判据恒绿")
	} else {
		t.Logf("★ 负控②（refs 数改错）：★ 报出 %d 条", len(got))
	}

	// ★ 负控③：★ 删掉一行 ⇒ 覆盖率那条必须报出来 ★
	bad3 := rows[1:]
	if got := docsSnapJudge(root, bad3, ledgerBad, scan, shaOK); len(got) == 0 {
		t.Errorf("★ 负控③（删掉一行）：★ 没有报出来 ⇒ 覆盖率判据恒绿")
	} else {
		t.Logf("★ 负控③（删掉一行）：★ 报出 %d 条", len(got))
	}

	// ★ 负控④：★ 台账里塞一条不存在的文件 ⇒ 死行那条必须报出来 ★
	bad4 := append([]docsSnapRow{}, rows...)
	bad4 = append(bad4, docsSnapRow{File: "docs/__不存在__.md", SHA: strings.Repeat("1", 40), Refs: 1})
	if got := docsSnapJudge(root, bad4, ledgerBad, scan, shaOK); len(got) == 0 {
		t.Errorf("★ 负控④（塞一条不存在的文件）：★ 没有报出来 ⇒ 死行判据恒绿")
	} else {
		t.Logf("★ 负控④（塞一条不存在的文件）：★ 报出 %d 条", len(got))
	}
}
