package ursm_test

// docs_snapshot_freshness_gate_test.go —— docs 快照登记册的「登记不许陈旧」门
// （★ 2026-12-02 L294 轮 ★ ／ ★★ 2026-12-08 L418 轮改判据 ★★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ L290 块 ⑧⑧ 登记了一处「**有登记、但没有门**」的不变量：
//
//	★ docs 快照登记册的 `snapshot_sha`【应当指向那份文档最后一次被改的那笔提交】
//	  ⇒ ★★ **⇒ 而那扇门只判【可寻址】、★ 不判【快照是不是还成立】★★**
//	  ⇒ ⇒ ★★ **⇒ 所以【登记册可以静默陈旧】、而没有任何东西会红 ★★**
//
// ★★ **本轮（L418）把判据从「sha 逐字相等」改成「内容一致」★★
//
//	★★ **为什么必须改（★ 本轮实测、★ 不是推测 ★）★★：
//
//	★ 原判据 ＝ 「登记的 sha ＝ 该文件最后一次被改的提交（★ 逐字相等 ★）」
//	★ ⇒ ★ 本仓**历史谱系被改写过**（★ 本地与远端是两套被重写过的谱系 ★）
//	★ ⇒ ★ 实测台账 1,851 行里、★ **1,847 行**的「登记 sha」与「按现谱系实测的
//	  最后修改提交」**不一致** ⇒ ★ 原判据红 1,847 行
//	★ ⇒ ★ **而那 1,847 行绝大多数不是债** ★：★ 逐条实测它们的
//	  **登记 sha 所在树里该文件的 blob** 与 **当前工作树里该文件的 blob**
//	  **逐字节相同**（★ 实测 1,845/1,845 全同 ★）
//	★ ⇒ ★ ⇒ ★ **成因 ＝ 谱系被改写后的「同笔提交、两个 sha」** ★：
//	  ★ 旧新两个 sha 的**作者／作者日期／提交信息逐字相同**（★ 实测 ✓ ★）、
//	  ★ **该文件的 blob 逐字节相同**（★ 实测 ✓ ★）
//	  ⇒ ★ ⇒ ★ ★ ⇒ **「sha 逐字相等」这个判据在谱系被改写后必然全红、★ 而内容
//	    毫发无损** ⇒ ★ ⇒ **门判错了** ⇒ ★ ⇒ **判据应当对准「登记的那棵树里的
//	    内容、是不是当前内容」** ★
//
//	★★ **新判据 C1（L418）★★：
//
//	★ 「登记的 sha 所在树里、★ 该文件的 blob」必须等于
//	  「当前工作树里、★ 该文件的 blob」
//	★ ⇒ ★ **语义不变、★ 而抗谱系改写** ★：★
//	  ① **有人改了文档却没更新登记** ⇒ ★ blob 变 ⇒ ★ **红**（★ 判据仍有牙 ★）
//	  ② **谱系被改写但内容没动** ⇒ ★ blob 不变 ⇒ ★ **绿**（★ 不再假红 ★）
//	  ③ ★ **工作树里改了文档但还没提交** ⇒ ★ blob 变 ⇒ ★ **红**
//	    （★ 原判据判不出来、★ 因为它只看提交 ★）
//
// ★★ **C1a（★ 不许静默跳过 ★）★★：
//
//	★ 「登记的 sha 所在树里【根本没有这个路径】」⇒ ★ **判红**（★ 不是跳过 ★）
//	★ ⇒ ★ 实测台账里有 **870 行**是这一类（★ 登记的 sha 多半是「把文档**搬走／
//	  删除**」的那笔 ⇒ ★ 那一行登记的树**压根不含这份文档** ★）★
//	  ⇒ ★ ⇒ ★ **这 870 行是实打实的债**（★ 登记无效 ★）★ ⇒ ★ **本轮已重钉** ★
//	★ ⇒ ★ **不跳过的理由**：★ 原实现「算不出来 ⇒ continue」⇒ ★ 那 870 行会
//	  **静默逃过** ⇒ ★ ⇒ **门就成了一道【判不全】的门、★ 而它自己看不出来** ★
//
// ★★ **C1b（★ 过期行也要判红 ★）★★：
//
//	★ 文件已不在工作树里 ⇒ ★ 那一行是**过期行** ⇒ ★ 判红（★ 必须删 ★）
//	  （★ 那 2 行由既有门 `docs_snapshot_gate_test.go` 的 C2「死行红」覆盖 ★
//	    ⇒ ★ 本门也判、★ 两道门互为兜底 ★）
//
// # ★★ C2 ★ 口径不许自说自话 ★★
//
// ★ 本门**自己**独立算出两侧的 blob ⇒ ★ **不读** `docs_snapshot_ledger_gen.py`
//   的输出、★ **不调用**它 ⇒ ★ ⇒ ★ **量具与被验对象互不依赖** ★★
//
// # ★★ C3 ★ 负控（★ 两侧各一、★ 证明判据真有牙 ★）★★
//
// ★ 负控 ①（★ **登记侧** ★）：★ 把某行的 `snapshot_sha` 改成【该文件更早的一笔
//   提交】⇒ ★ 那棵树里的内容与当前不同 ⇒ ★ **必须报红** ★
// ★ 负控 ②（★ **内容侧、★ 逐行** ★）：★ 把**每一行**的当前内容 blob 换成一个
//   【保证不同】的值 ⇒ ★ **每一行都必须报红**（★ 证明没有行能静默逃逸 ★）
//
// # ★★ 诚实边界 ★★
//
// ★ 本门**不判**「登记的 sha 是不是最后一次修改的提交」（★ 那是 sha 口径 ★
//   ⇒ ★ **在谱系被改写后、★ 它是一个会被历史改写反复弄坏的判据** ★）
//   ⇒ ★ 本门判的是**内容**：★ **登记的那棵树里的这份文档、是不是当前这份文档** ★
// ★ 本门**不判**「那棵树上的行号指不指得到东西」★ ⇒ ★ 那是
//   `docs_snapshot_line_gate_test.go` 的职责 ★
// ★ 本门**不判** `refs`／`anchored_refs` ⇒ ★ 那是既有 `docs_snapshot_gate_test.go`
//   的职责 ★
// ★ 本门**依赖历史树可寻址** ⇒ ★ 那是既有门的 C4 ★
// ★ 本门**不依赖全历史扫描**（★ 只需要「登记的 sha 所在树」★）⇒ ★ 比 L294 轮那版
//   更快、★ 且**不受浅克隆影响**（★ 只要求登记的 sha 可寻址 ★）
import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	// docsFreshLedgerFile ＝ 被验的登记册。
	docsFreshLedgerFile = "scripts/ursmcheck/docs_snapshot_ledger.tsv"
	// docsFreshDocsRoot ＝ 扫描范围根（★ 与既有门同款 ★）。
	docsFreshDocsRoot = "docs"
)

// docsFreshSHARe ＝ 40 位十六进制。
var docsFreshSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// docsFreshRow ＝ 登记册的一行（★ 只取本门要用的两列 ★）。
type docsFreshRow struct {
	File string
	SHA  string
}

// docsFreshKey ＝ 「(登记 sha, 路径)」的复合键（★ L418 轮新增 ★）。
//
// ★★★ **为什么必须带 sha、★ 而不能只用路径 ★★★：
//
//	★ 负控 ① 要把某行的 sha 改成【更早的一笔提交】⇒ ★ 那棵树里的 blob 就变了
//	  ⇒ ★ ⇒ ★ **如果键里没有 sha、★ 判据根本看不见这次改动** ★
//	  ⇒ ★ ⇒ ★ **⇒ 键必须是 (sha, 路径) 而不是路径** ★
//
// ★ 分隔符用 `\x00`（★ NUL ★）⇒ ★ 路径里不会出现 NUL ⇒ ★ **键无歧义** ★。
func docsFreshKey(sha, file string) string { return sha + "\x00" + file }

// docsFreshReadLedger 读登记册（★ 只取 file/snapshot_sha 两列 ★）。
//
// ★★ 为什么【复用既有门的解析器】而不是自己写一份 ★★：
//
//	★ 解析口径**必须单一来源** ⇒ ★ 否则两边解析分叉 ⇒ ★ 假红 ／ 假绿
//	  ⇒ ★ 既有门已经提供 `docsSnapReadLedger`（★ 顺带把「表头／列数／数字」都校验了 ★）
//	  ⇒ ★ 本门直接用它 ★★（★ 沿 L257 轮那条「两个实现给出两个数时、★ 差的是输入规范化」 ★）
func docsFreshReadLedger(t *testing.T, root string) ([]docsFreshRow, []string) {
	t.Helper()
	rows, bad := docsSnapReadLedger(t, root)
	out := make([]docsFreshRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, docsFreshRow{File: r.File, SHA: r.SHA})
	}
	return out, bad
}

// docsFreshWorktreeBlobs 返回「**当前工作树**里各文件的 blob」（★ 键 ＝ 路径 ★）。
//
// ★ ★★ **口径：★ `git hash-object --stdin-paths`（★ 一次进程、★ 批量 ★）★★
//
//	★ 它读的是**磁盘上现在的内容**（★ 不是索引、★ 不是某棵树 ★）
//	  ⇒ ★ ⇒ ★ **它反映的是「这份文档现在长什么样」** ★
//	★ 为什么不用「逐文件 `git hash-object -- <path>`」：★ 台账 1,851 行
//	  ⇒ ★ 逐文件要 1,851 次进程 ⇒ ★ 实测太慢 ⇒ ★ ⇒ **必须批量** ★
//	★ **文件不存在 ⇒ 那一行不进 map**（★ 由判据判成「过期行」★）
//	  ⇒ ★ 而**不是**让 `git hash-object` 整批报错（★ 那会连累其余 1,849 行 ★）
func docsFreshWorktreeBlobs(t *testing.T, root string, files []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	existing := make([]string, 0, len(files))
	for _, f := range files {
		p := filepath.Join(root, f)
		fi, err := os.Lstat(p)
		if err != nil {
			continue // ★ 文件已不在仓里 ⇒ 判据 C1b 负责报红 ★
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			// ★★★ **符号链接必须单独处理（★ 本轮实测踩到的第二个量具坑 ★）** ★★★
			//
			//	★ **git 的树里存的是【链接目标文本】**（★ 实测：`git show HEAD:<path>`
			//	  输出的是 `"../../../fixes/…md"` 那一行、★ 而 `git rev-parse HEAD:<path>`
			//	  给的 blob ＝ `sha1("blob 59\0../../../fixes/…md")` ★）
			//	★ ⇒ ★ **而 `git hash-object -- <path>` 会【跟随链接】、★ 算目标文件的内容**
			//	  （★ 实测两者不同 ★）⇒ ★ ⇒ **拿它当「工作树侧的口径」就是错的** ★
			//	★ ⇒ ★ ⇒ **本门对符号链接改用 git 的真实口径：★ 链接目标文本的 blob ★**
			target, err := os.Readlink(p)
			if err != nil {
				continue
			}
			out[f] = docsFreshBlobHash([]byte(target))
			continue
		}
		existing = append(existing, f)
	}
	if len(existing) == 0 {
		return out
	}
	cmd := exec.Command("git", "hash-object", "--stdin-paths")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(strings.Join(existing, "\n") + "\n")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("★ git hash-object --stdin-paths 跑不通：%v", err)
	}
	hashes := strings.Fields(string(raw))
	if len(hashes) != len(existing) {
		t.Fatalf("★ hash-object 输出 %d 条、★ 输入 %d 条 ⇒ 解析口径不对",
			len(hashes), len(existing))
	}
	for i, f := range existing {
		if !docsFreshSHARe.MatchString(hashes[i]) {
			t.Fatalf("★ hash-object 输出不是 40 位十六进制：%s", hashes[i])
		}
		out[f] = hashes[i]
	}
	return out
}

// docsFreshTreeBlobs 返回「**登记的 sha 所在树**里各文件的 blob」
// （★ 键 ＝ `sha\x00路径`、★ 值 ＝ blob hash ★）。
//
// ★ ★★ **口径：★ `git cat-file --batch-check`（★ 一次进程、★ 批量 ★）★★
//
//	★ 输入每行一个 `<sha>:<路径>` ⇒ ★ 输出每行一个
//	  `<解析出的 blob sha> blob <字节数>` 或 `<输入> missing`
//	★ ⇒ ★ ⇒ **一次进程问完 1,851 个 (sha, 路径) 对**（★ 实测秒级 ★）
//	★ 为什么不用「逐个 `git ls-tree -r <sha>`」：★ 那要按唯一 sha 分组、★
//	  **近千次进程**（★ 实测几十秒 ★）⇒ ★ ⇒ **批量接口更快** ★
//	★ 为什么不用 `git rev-parse`：★ 实测**路径不存在时它直接 fatal、★ 整批中止**
//	  （★ exit 128 ★）⇒ ★ ⇒ **`cat-file --batch-check` 才是能批量问「在不在」的接口** ★
func docsFreshTreeBlobs(t *testing.T, root string, rows []docsFreshRow) map[string]string {
	t.Helper()
	out := map[string]string{}
	if len(rows) == 0 {
		return out
	}
	var in strings.Builder
	for _, r := range rows {
		in.WriteString(r.SHA)
		in.WriteString(":")
		in.WriteString(r.File)
		in.WriteString("\n")
	}
	cmd := exec.Command("git", "cat-file", "--batch-check")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(in.String())
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("★ git cat-file --batch-check 跑不通：%v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != len(rows) {
		t.Fatalf("★ cat-file 输出 %d 行、★ 输入 %d 行 ⇒ 解析口径不对", len(lines), len(rows))
	}
	for i, line := range lines {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[len(f)-1] == "missing" {
			// ★ 该 (sha, 路径) 在树里不存在 ⇒ 判据 C1a 负责报红、★ 这里不记 ★
			continue
		}
		if len(f) >= 3 && f[1] == "blob" && docsFreshSHARe.MatchString(f[0]) {
			out[docsFreshKey(rows[i].SHA, rows[i].File)] = f[0]
		}
	}
	return out
}

// docsFreshBlobHash ＝ 算一份内容的 **git blob hash**（★ Go 内算、★ 不调 git ★）。
//
// ★ ★★ **口径（★ git 的 blob 对象格式 ★）★★：
//
//	★ `blob <字节数>\0<内容>` ⇒ ★ 对它的内容做 SHA-1 ⇒ ★ 取 40 位十六进制 ★
//
// ★ 它用来做「**内容侧负控**」：★ 把某行的工作树 blob 换成一个
//
//	**保证与真实内容不同**、★ 但**形态完全合法**的 blob hash ★
//
// ★ ⇒ ★ ⇒ **判据必须报红**（★ 而不是因为「值非法」才报红 ★）
//
// ★ ★★ **必须与 git 对拍（★ `TestDocsSnapshotFreshnessBlobHashMatchesGit` ★）★★
//
//	★ 自算哈希最危险的失败模式是「**算错了、★ 而没人发现**」★
//	  ⇒ ★ ⇒ **本门自带一条与 git 逐条对拍的测试** ★
func docsFreshBlobHash(content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// docsFreshJudge 是判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
//
// ★ 参数 `rows`  ＝ 登记册的 (file, sha) 行。
// ★ 参数 `work`  ＝ 【实测出来的】「路径 ⇒ 当前工作树里它的 blob」。
// ★ 参数 `tree`  ＝ 【实测出来的】「(sha, 路径) ⇒ 登记 sha 所在树里它的 blob」。
//
// ★ ⇒ ★ 主判据与负控**共用这一条比对** ⇒ ★ 负控能证明它有牙 ★。
func docsFreshJudge(rows []docsFreshRow, work, tree map[string]string) []string {
	var bad []string
	for _, r := range rows {
		tb, ok := tree[docsFreshKey(r.SHA, r.File)]
		if !ok {
			bad = append(bad, fmt.Sprintf(
				"台账 %s：登记的 sha %s 所在树里【**没有这个路径**】"+
					"⇒ ⇒ ★ **这一行登记的是一棵不含这份文档的树**"+
					"（★ 该 sha 多半是「把文档搬走／删除」的那笔 ★）⇒ ★ **登记无效** ★",
				r.File, r.SHA))
			continue
		}
		wb, ok := work[r.File]
		if !ok {
			bad = append(bad, fmt.Sprintf(
				"台账 %s：★ 该文件**已不在工作树里** ⇒ 这一行是**过期行**（★ 必须删 ★）", r.File))
			continue
		}
		if tb != wb {
			bad = append(bad, fmt.Sprintf(
				"台账 %s：登记的 sha %s 所在树里该文件的 blob 是 %s、★ 而当前工作树里是 %s"+
					"⇒ ⇒ ★ **登记册陈旧了**（★ 有人改了文档却没更新登记 ★）★",
				r.File, r.SHA, tb, wb))
		}
	}
	return bad
}

// TestDocsSnapshotLedgerIsFresh —— 登记册不许陈旧（★ L418 轮判据＝内容一致 ★）。
func TestDocsSnapshotLedgerIsFresh(t *testing.T) {
	root := docsSnapRoot(t)
	rows, ledgerBad := docsFreshReadLedger(t, root)
	if len(ledgerBad) > 0 {
		t.Fatalf("★ 台账本身形状就不对（★ 既有门该管这个 ★）：%v", ledgerBad)
	}
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有 ⇒ 量具失效")
	}

	files := make([]string, 0, len(rows))
	for _, r := range rows {
		files = append(files, r.File)
	}
	work := docsFreshWorktreeBlobs(t, root, files)
	tree := docsFreshTreeBlobs(t, root, rows)

	// ★ 覆盖率守卫：★ 量具必须**每一条都问得出答案** ★
	//
	// ★★ **为什么要求【每一条】而不是【绝大多数】★★：
	//
	//	★ 「问不出答案」有两种：★ ① 文件已不在仓里（★ 那本身就是债 ★）
	//	  ② 登记的 sha 所在树里没有这个路径（★ 那本身就是债 ★）
	//	★ ⇒ ★ 两种在判据里都**判红**（★ C1a／C1b ★）⇒ ★ ⇒ **不存在「静默跳过」**
	//	★ ⇒ ★ ★ ⇒ **这里的守卫只查「量具自己有没有跑起来」**（★ 而不是查债 ★）
	if len(tree) == 0 && len(rows) > 0 {
		t.Fatal("★ 一条都没问出结果 ⇒ 量具失效（★ 不能把「量具坏了」写成「台账没问题」★）")
	}
	if len(work) == 0 && len(rows) > 0 {
		t.Fatal("★ 工作树侧一个 blob 都没算出来 ⇒ 量具失效")
	}
	t.Logf("★ 台账 %d 条 ／ 工作树侧算出 %d 条 ／ 快照树侧算出 %d 条",
		len(rows), len(work), len(tree))

	// ★ ★★ **量具自检（★ 两侧口径必须对得上 ★）★★：
	//
	//	★ 取一行、★ **独立地**再问 git 一次「这份文件当前内容的 blob 是多少」★
	//	  ⇒ ★ 与批量口径的结果**逐字比对** ★
	//	★ ⇒ ★ **证明「批量解析没解析歪」**（★ 这正是 L257 轮那条
	//	  「两个实现给出两个数时、★ 差的是输入规范化」★）★★
	for _, r := range rows {
		got, ok := work[r.File]
		if !ok {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(root, r.File)); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			continue // ★ 符号链接的口径不同、★ 下面单独对拍 ★
		}
		cmd := exec.Command("git", "hash-object", "--", r.File)
		cmd.Dir = root
		raw, err := cmd.Output()
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(raw)) != got {
			t.Fatalf("★ 量具自检失败：%s ⇒ 批量口径 %s、★ 单问口径 %s",
				r.File, got, strings.TrimSpace(string(raw)))
		}
		t.Logf("★ 量具自检通过：%s ⇒ 两侧口径一致（%s）", r.File, got)
		break
	}
	// ★ 符号链接的单独对拍（★ 本轮实测踩到的坑、★ 必须有独立自检 ★）：
	// ★ 本门按 git 的真实口径（★ 链接目标文本 ★）算 ⇒ ★ 与「把链接文本喂给
	//   `git hash-object --stdin`」逐字比对 ★ ⇒ ★ 证明本门没算错 ★
	for _, r := range rows {
		p := filepath.Join(root, r.File)
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(p)
		if err != nil {
			continue
		}
		cmd := exec.Command("git", "hash-object", "--stdin")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(target)
		raw, err := cmd.Output()
		if err != nil {
			t.Fatalf("★ 符号链接对拍跑不通：%v", err)
		}
		if got := strings.TrimSpace(string(raw)); got != work[r.File] {
			t.Fatalf("★ 符号链接口径自检失败：%s ⇒ 本门算 %s、★ git 算 %s",
				r.File, work[r.File], got)
		}
		t.Logf("★ 符号链接口径自检通过：%s ⇒ 与 git 逐字一致（%s）", r.File, work[r.File])
		break
	}

	bad := docsFreshJudge(rows, work, tree)
	if len(bad) > 0 {
		for _, b := range bad {
			t.Errorf("%s", b)
		}
		t.Fatalf("★ 登记册有 %d 条陈旧（★ 登记的快照内容 ≠ 当前内容 ★）", len(bad))
	}
	t.Logf("★ 登记册 %d 条**逐条**内容一致（★ 零陈旧 ★）", len(rows))
}

// TestDocsSnapshotFreshnessJudgeHasTeeth —— 负控：★ 两侧各一、★ 证明判据真有牙 ★。
//
// ★★★ **为什么负控不能只取一个臂 ★★★：
//
//	★ 臂①（★ **登记侧** ★）证的是「★ 登记指向了另一棵树、★ 而本门看得见 ★」
//	★ 臂②（★ **内容侧** ★）证的是「★ 文档内容变了、★ 而本门看得见 ★」
//	★ ⇒ ★ ★ ⇒ **两臂缺一、★ 判据就只长了一半的牙** ★
func TestDocsSnapshotFreshnessJudgeHasTeeth(t *testing.T) {
	root := docsSnapRoot(t)
	rows, ledgerBad := docsFreshReadLedger(t, root)
	if len(ledgerBad) > 0 {
		t.Fatalf("★ 台账形状不对：%v", ledgerBad)
	}
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有 ⇒ 量具失效")
	}
	files := make([]string, 0, len(rows))
	for _, r := range rows {
		files = append(files, r.File)
	}
	work := docsFreshWorktreeBlobs(t, root, files)
	tree := docsFreshTreeBlobs(t, root, rows)

	// ★ 基线：★ 不改 ⇒ 绿（★ 证明「红」不是因为别的毛病 ★）
	if bad := docsFreshJudge(rows, work, tree); len(bad) != 0 {
		t.Fatalf("★ 基线就不绿（★ %d 条 ★）⇒ 靶子选错了、★ 或台账本身有债", len(bad))
	}

	// ★★ **臂①（★ 登记侧 ★）：★ 把靶子那行的 sha 改成【该文件更早的一笔提交】★★
	//
	// ★ 靶子挑选口径（★ 必须满足三条 ★）：
	//
	//	★ ① 该文件的历史**不止一笔**（★ 否则造不出「更早的一笔」★）
	//	★ ② 那笔更早的提交**树里仍有这个路径**（★ 否则取不到 blob ★）
	//	★ ③ 那笔更早的提交里的内容**与当前不同**（★ 否则改了也不会红 ★）
	//
	// ★ ⇒ ★ 三条都要**实测**、★ 不满足就换下一个候选（★ 最多试 20 个 ★）
	var (
		targetFile  string
		targetOlder string
		targetBlob  string
		tried       int
	)
	for _, r := range rows {
		if tried >= 20 {
			break
		}
		tried++
		cmd := exec.Command("git", "log", "--format=%H", "--", r.File)
		cmd.Dir = root
		raw, err := cmd.Output()
		if err != nil {
			continue
		}
		shas := strings.Fields(string(raw))
		if len(shas) < 2 {
			continue
		}
		older := shas[1]
		// ★ 那笔更早的提交里、★ 这个路径的 blob（★ 一次批量问 ★）
		probe := docsFreshTreeBlobs(t, root, []docsFreshRow{{File: r.File, SHA: older}})
		blob, ok := probe[docsFreshKey(older, r.File)]
		if !ok {
			continue // ★ 那笔提交里没有这个路径（★ 多半是删除／搬走 ★）⇒ 换下一个
		}
		if blob == work[r.File] {
			continue // ★ 内容一样 ⇒ 改了也不会红 ⇒ 换下一个
		}
		targetFile, targetOlder, targetBlob = r.File, older, blob
		break
	}
	if targetFile == "" {
		t.Skip("★ 找不到满足三条的靶子行 ⇒ 负控臂①造不出来")
	}

	// ★ 负控臂①：★ 把靶子那行的登记 sha 改成那笔更早的提交 ★
	mutated := make([]docsFreshRow, len(rows))
	copy(mutated, rows)
	tree2 := map[string]string{}
	for k, v := range tree {
		tree2[k] = v
	}
	tree2[docsFreshKey(targetOlder, targetFile)] = targetBlob
	for i := range mutated {
		if mutated[i].File == targetFile {
			mutated[i].SHA = targetOlder
			break
		}
	}
	bad := docsFreshJudge(mutated, work, tree2)
	if len(bad) == 0 {
		t.Fatalf("★ 负控臂①存活（★ 把 %s 的登记 sha 改成 %s 仍然绿 ★）⇒ 本门无牙",
			targetFile, targetOlder)
	}
	t.Logf("★ 负控臂①当场红：%s", bad[0])

	// ★★ **臂②（★ 内容侧、★ 逐行 ★）：★ 把每一行的当前内容 blob 换掉 ★★
	//
	// ★ 换成什么：★ 一个**保证与真实内容不同**、★ 但**形态完全合法**的 blob hash
	//   （★ 算的是 `L418-negctl:<路径>` 这份内容的 blob ★）
	// ★ ⇒ ★ ⇒ **判据必须逐行报红**（★ 证明没有行能静默逃逸 ★）
	work2 := map[string]string{}
	for k, v := range work {
		work2[k] = v
	}
	for _, r := range rows {
		work2[r.File] = docsFreshBlobHash([]byte("L418-negctl:" + r.File))
	}
	allBad := docsFreshJudge(rows, work2, tree)
	if len(allBad) != len(rows) {
		t.Fatalf("★ 负控臂②：%d 行里只有 %d 行报红 ⇒ ★ 判据对部分行失效 ★",
			len(rows), len(allBad))
	}
	t.Logf("★ 负控臂②逐行当场红：%d/%d 行全部报红", len(allBad), len(rows))
}

// TestDocsSnapshotFreshnessBlobHashMatchesGit —— Go 内自算的 blob 哈希必须与 git 一致。
//
// ★ ★★ **为什么这条要有（★ 自算哈希最危险的失败模式 ★）★★：
//
//	★ 「自算哈希算错了、★ 而门一直绿」⇒ ★ **⇒ 门变成假绿** ★
//	★ ⇒ ★ ⇒ **必须有一条与 git 逐条对拍的测试** ★
//
// ★ 对拍口径：★ 取台账里的文件、★ **读它的真实内容**、★ Go 内算 blob hash
//
//	⇒ ★ 与 git 算出来的（★ 同一份内容、★ 同一个算法 ★）**逐字比对** ★
func TestDocsSnapshotFreshnessBlobHashMatchesGit(t *testing.T) {
	root := docsSnapRoot(t)
	rows, _ := docsFreshReadLedger(t, root)
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有 ⇒ 量具失效")
	}
	files := make([]string, 0, len(rows))
	for _, r := range rows {
		files = append(files, r.File)
	}
	work := docsFreshWorktreeBlobs(t, root, files)

	checked := 0
	for _, r := range rows {
		got, ok := work[r.File]
		if !ok {
			continue
		}
		var content []byte
		p := filepath.Join(root, r.File)
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			// ★ 符号链接：★ git 的口径是【链接目标文本】★（★ 而 `git hash-object`
			//   跟随链接、★ 算的是目标文件的内容 ★ ⇒ ★ 两者不是一回事 ★）
			target, err := os.Readlink(p)
			if err != nil {
				continue
			}
			content = []byte(target)
		} else {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			content = b
		}
		want := docsFreshBlobHash(content)
		if want != got {
			t.Fatalf("★ Go 内算的 blob 哈希与 git 不一致：%s ⇒ Go=%s git=%s",
				r.File, want, got)
		}
		checked++
		if checked >= 25 {
			break
		}
	}
	if checked == 0 {
		t.Fatal("★ 一条都没对拍上 ⇒ 量具失效")
	}
	t.Logf("★ Go 内 blob 哈希与 git 逐条一致（★ 抽 %d 条 ★）", checked)
}

// TestDocsSnapshotFreshnessScopeIsPinned —— 作用域不许漂移（★ 门自己守自己 ★）。
func TestDocsSnapshotFreshnessScopeIsPinned(t *testing.T) {
	root := docsSnapRoot(t)
	rows, _ := docsFreshReadLedger(t, root)
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有")
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if !strings.HasPrefix(r.File, docsFreshDocsRoot+"/") {
			t.Errorf("★ 台账里有非 docs/ 路径：%s", r.File)
		}
		if seen[r.File] {
			t.Errorf("★ 台账里有重复行：%s", r.File)
		}
		seen[r.File] = true
	}
	t.Logf("★ 作用域：%d 条、★ 全部在 docs/ 下、★ 零重复", len(rows))
}
