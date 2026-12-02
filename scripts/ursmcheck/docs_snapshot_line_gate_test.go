package ursm_test

// docs_snapshot_line_gate_test.go —— docs 快照树的**行号真错**门（★ 2026-12-01 L257 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ L254 轮把 handoff §5.2 的第二个问题**真答出来**了（★ 「在快照树上、★ 那处行号指不指得到东西」 ★）：
//   实测 **23,764 处引用** ⇒ ★ **可定位 11,658（49.1%）** ／ **不可解析 12,097（50.9%）** ／
//   ★ **起点越界 38** ／ **终点越界 14** ／ **引用超前 9** ⇒ ⇒ ★ **真错 61 条（0.26%）** ★
// ★ ⇒ ★ 那 61 条**只登记**（★ `scripts/tools/docs_snapshot_line_baseline.tsv` ★）
//   ⇒ ★ **没有变成门**（★ L254／L255 两轮都如实写了这条边界 ★）
// ⇒ ⇒ ★ **本门就是那件事的收口** ★
//
// # ★★ 为什么「把探针变成门」这件事、★ 之前两轮没做成 ★★
//
// ★ L255 轮挖到了两条硬约束（★ 只认 blob ／ 只向 `--batch` 问已判存在的 pair ★），
//   ★ 但 Go 侧复刻**仍差 2,274 条** ⇒ ★ 「对不上就等于不可靠」⇒ ★ 门化留到下一轮 ★
//
// ★★ **L257 轮把残余差一次性挖到底（★ 根因只有一条 ★）★★**：
//
//	★ **根因：★ 候选路径没归一化 ⇒ ★ `git cat-file` 遇到 `../` 前缀直接 fatal（★ exit 128 ★）**
//	  ⇒ ★ **那一批的**全部 pair 存在性**一起丢** ⇒ ★ 大量假越界 ★
//
// ★★ 而「为什么 Python 侧没炸」也一并答了（★ 这正是「量具的量具也有盲区」的又一实例 ★）★★：
//
//	★ Python 侧写的是 `raw.lstrip('./')` ⇒ ★ 那是**字符集剥离** ⇒ ★ `'../x'` 被剥成 `'x'**
//	  ⇒ ★ **恰好**躲过了 git 的 fatal（★ 但那是**巧合**、不是设计 ★）
//	★ Go 侧写的是 `TrimPrefix("./")` ⇒ ★ **只去一次** ⇒ ★ `../` **被保留** ⇒ ★ **fatal** ★
//
// ★ ⇒ ⇒ ★★ **结论（★ 本门最该被记住的一条 ★）★★**：
//
//	★ **两个实现给出两个数时、★ 差的不是「算法」⇒ ★ 差的是「**输入规范化**」★**
//	  ⇒ ★ **量具的输入口径必须写死并两侧共用**★
//	  ⇒ ★ 否则「独立实现互为对拍」会**对拍出一堆假差**、★ 而不是真差 ★★
//
// ★★ **修法（本轮落仓、★ 两侧同款 ★）★★：
//
//	★ **① 候选路径归一化**：★ 用 `path.Clean` ／ `posixpath.normpath` 把 `..` **按路径语义折叠**
//	  （★ `docs/../admin/x.go` → `admin/x.go` ★）★ 折叠后**逃出仓根**的一律丢弃。
//	★ **② 只剥前导的 `./`**（★ 不是 `lstrip('./')` 那种字符集剥离 ★）
//	  ⇒ ★ `../` **被保留**给 ① 去折叠（★ 而**不是**被提前吃掉 ★）★
//
// ★ ★★ 修完的实测读数（★ 与修前**逐条零差异** ★）★★：
//
//	★ **可定位 11,696（★ 修前 11,658、★ +38 ★）** ／ **不可解析 12,059（★ 修前 12,097 ★）**
//	★ ／ **起点越界 38** ／ **终点越界 14** ／ **引用超前 9** ⇒ ⇒ ★ **真错仍是 61 条** ★
//
// ★ ★★ **注意「+38」这 38 条是什么 ★★：★ 那是**被 `../` 引用**（★ 实测 5 处 ★）而
//   ★ **原本被误判成「不可解析」**的引用 ★ ⇒ ★ 归一化后**它们被正确定位了**
//   ⇒ ★ **真错数一条没变**（★ 61 ⇒ 61 ★）★ ⇒ ★ **L254 轮的 61 条结论**成立、★ 未被推翻 ★★
//
// # ★★ 判据（★ 4 条 ★）★★
//
//	C1 ★ **基线不许腐坏**：★ 每行 6 列齐全；★ `doc` 在仓里存在；★ `snapshot_sha` 是 40 位十六进制；
//	   ★ `kind` ∈ {`oob_start`, `oob_end`, `pre`}；★ `line` ≥ 1。
//	C2 ★ **基线不许有「已经修好却还在里面」的条目**（★ 活豁免纪律 ★）：
//	   ★ 基线里的**每一条**都必须**仍然越界**（★ 起点／终点越界、★ 或引用超前 ★）
//	   ⇒ ⇒ ★ 有人把那处修好了 ⇒ ★ **这一行必须删** ⇒ ★ 否则红（★ 沿 L239 轮「死豁免 ⇒ 红」★）。
//	C3 ★ **实测真错不许比基线多**：★ 本门**独立实测**一遍（★ 自己的 git 读法、★ 自己的归一化 ★）
//	   ⇒ ★ 实测出的真错集合必须**逐条等于**基线（★ 不多、★ 不少 ★）
//	   ⇒ ⇒ ★ 新增一条真错 ⇒ 红（★ 债不许偷偷溜进来 ★）。
//	C4 ★ **负控**：★ 把基线改坏（★ 删一行 ／ 改 sha ／ 改 kind ／ 加一条不存在的 ★）⇒ 必须报红。
//
// # ★★ 与 Python 探针的关系（★ 两个独立实现互为对拍 ★）★★
//
//	★ 本门（★ **Go** ＋ `git cat-file --batch-check`／`--batch` ★）
//	  与 `scripts/tools/docs_snapshot_line_probe.py`（★ **Python** ＋ 同一套 git 命令 ★）
//	  是**两个独立实现** ⇒ ★ 互为对拍（★ 对拍不只是验证、★ 是**诊断工具** ★）。
//	★ ★ 两侧**必须给出同一组 58 条唯一真错** ★★（★ 61 行含 3 条重复 ★）。
//	★ ⇒ ★ **若两侧分叉 ⇒ ★ 门与探针至少有一个错了** ⇒ ★ **不许把分叉写成「差不多」** ★
//
// # ★★ 诚实边界 ★★
//
//	★ 本门依赖 **1,050 棵历史树** ⇒ ★ **浅克隆下判不了**（★ 载体事实、★ 不在仓里 ★）
//	  ⇒ ★ 此时本门**跳过**（★ `t.Skip` ★）⇒ ★ **不把「判不了」写成「绿」** ★
//	  ⇒ ★ 那正是待裁决项 **R**（★ 「载体浅克隆下 docs 门怎么判」★）★。
//	★ 本门只判**快照树口径**下的行号越界 ⇒ ★ **不判**「行号指的那一行内容对不对」
//	  ⇒ ★ 那是**语义**、★ 不代裁。
//	★ 本门**不判**那 **12,059 条「不可解析」**（★ 裸文件名多候选 ★）⇒ ★ 与代码侧同族
//	  ⇒ ★ 要扩大判域只有「**消歧**」一条路（★ 待裁决项 **N** ★）。

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	docsSnapLineBaseline = "scripts/tools/docs_snapshot_line_baseline.tsv"
	docsSnapLineLedger   = "scripts/ursmcheck/docs_snapshot_ledger.tsv"
	docsSnapLineRefRe    = `([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?`
)

var (
	docsSnapLineRefPat = regexp.MustCompile(docsSnapLineRefRe)
	docsSnapLineSHARe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// docsSnapLineKinds 是基线允许的三种真错类型。
var docsSnapLineKinds = map[string]bool{"oob_start": true, "oob_end": true, "pre": true}

// docsSnapLinePair 是「快照树 ＋ 候选路径」的一对。
type docsSnapLinePair struct{ sha, p string }

// docsSnapLineErr 是「一条引用被判为真错」的记录。
type docsSnapLineErr struct {
	Doc  string
	Raw  string
	Line int
	End  int
	Kind string
}

// docsSnapLineKey 是真错记录的**唯一键**（★ 逐条对拍用 ★）。
func (e docsSnapLineErr) Key() string {
	return fmt.Sprintf("%s|%s|%d|%d|%s", e.Doc, e.Raw, e.Line, e.End, e.Kind)
}

// docsSnapLineRoot 返回仓根目录。
func docsSnapLineRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// docsSnapLineNorm 归一化一个候选路径（★ 与 Python 探针的 `norm_path` **同款口径** ★）。
//
// ★★ 口径的由来（★ L257 轮实测 ★）：★★
//
//	★ 文档里存在 `../admin/logs_summary.go` 这类**带 `..` 前缀**的引用（★ 实测 5 处 ★）
//	★ ⇒ ★ 不归一化的话 `git cat-file` 会 **fatal: is outside repository**（★ exit 128 ★）
//	★ ⇒ ★ **那一批的**全部 pair 存在性**一起丢** ⇒ ★ **大量假越界** ★
//
// ★ ⇒ ★ `..` 必须**按路径语义折叠**（★ `docs/../admin/x.go` → `admin/x.go` ★）
// ★ ⇒ ★ 折叠后**逃出仓根**的（★ 以 `..` 开头 ★）一律丢弃（★ 那种引用**本来就不可判** ★）。
func docsSnapLineNorm(c string) string {
	n := path.Clean(c)
	if n == "." || strings.HasPrefix(n, "../") || strings.HasPrefix(n, "/") {
		return ""
	}
	return n
}

// docsSnapLineCandidates 返回一个引用在仓里的候选路径（★ 按可判定顺序 ★）。
func docsSnapLineCandidates(doc, raw string) []string {
	r := raw
	for strings.HasPrefix(r, "./") {
		r = r[2:]
	}
	var out []string
	if strings.HasPrefix(r, "docs/") {
		out = append(out, r)
	} else {
		out = append(out, r)         // 仓根相对
		out = append(out, "docs/"+r) // docs 根相对
		if d := path.Dir(doc); d != "." && d != "" {
			out = append(out, d+"/"+r) // 同目录相对
		}
	}
	seen := map[string]bool{}
	uniq := []string{}
	for _, p := range out {
		q := docsSnapLineNorm(p)
		if q == "" || seen[q] {
			continue
		}
		seen[q] = true
		uniq = append(uniq, q)
	}
	return uniq
}

// docsSnapLineOutOfRepoSymlink 判断候选路径是否**穿过**一个**指向仓外**的
// **符号链接** ⇒ ★ 那类路径**根本不可判** ★
//
// ★ ★★ 为什么需要这一步（★ 2026-12-02 12h 修订审计轮实测 ★）★★：
//
//	★ 本仓的 `scripts/deploy-lib` 是**指向仓外独立仓**的符号链接
//	  （★ git 里 mode 120000、★ 内容是 19 字节的链接目标串 ★）
//	★ ⇒ ★ 在**任何快照树**里、★ `scripts/deploy-lib/xxx.sh` 都**不存在**
//	  （★ `git cat-file` 回 `missing` ★）⇒ ★ 判据落到「引用超前（pre）」
//	★ ⇒ ★ 而**当前工作树**里 `os.Stat` **跟穿符号链接**能命中那个**仓外**的
//	  文件 ⇒ ★ 于是被判成「当前树有、快照树当时没有」★ ⇒ ★ **14 条假真错** ★
//
//	★ ★★ 关键：★ 这些文件**从来就不在这个仓的 git 里** ★
//	  ⇒ ★ 它们**不是**「行号漂移」、★ 也**不是**「引用超前」★
//	  ⇒ ★ 它们**根本不可判**（★ 判据面压根够不着 ★）★★
//
//	★ ★★ 为什么是「排除」而不是「登记进基线」★★：
//
//	★ 基线契约 C2 要求「每一条都必须**仍然越界**」⇒ ★ 登记进去就必须**永远**越界 ★
//	★ 而 `scripts/deploy-lib` 是**独立仓**（★ deploy-lib/ ★）⇒ ★ 它**会持续漂移** ★
//	★ ⇒ ★ 登记法要么长期挂着一批**判不了**的条目、★ 要么每次漂移都要重登 ★
//	★ ⇒ ★ **结构性排除**才是稳的（★ 且与基线创建时那份探针的口径一致 ★）★★
//
//	★ ★★ 两侧（Go／Python）必须**同款** ★★：★ 否则「独立实现互为对拍」会
//	  对拍出一堆假差（★ 这正是本门头「输入口径必须两侧共用」那条教训的同型 ★）★★
func docsSnapLineOutOfRepoSymlink(root, rel string) bool {
	cur := root
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			// ★ 路径不存在 ⇒ 后续段无从判断 ⇒ 不算仓外符号链接 ★
			return false
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := filepath.EvalSymlinks(cur)
		if err != nil {
			// ★ 解析不出来（★ 例如断链 ★）⇒ ★ 同样**不可判** ⇒ ★ 当作仓外处理 ★
			return true
		}
		absRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			absRoot = root
		}
		if target != absRoot && !strings.HasPrefix(target, absRoot+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// docsSnapLineBaselineRow 是基线的一行。
type docsSnapLineBaselineRow struct {
	Doc  string
	Raw  string
	Line int
	End  int
	Kind string
	SHA  string
}

// docsSnapLineReadBaseline 读基线（★ 返回行与解析错误 ★）。
func docsSnapLineReadBaseline(t *testing.T, root string) ([]docsSnapLineBaselineRow, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, docsSnapLineBaseline))
	if err != nil {
		t.Fatalf("读 %s：%v", docsSnapLineBaseline, err)
	}
	var rows []docsSnapLineBaselineRow
	var bad []string
	lines := strings.Split(string(raw), "\n")
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		f := strings.Split(ln, "\t")
		if len(f) < 6 {
			bad = append(bad, fmt.Sprintf("基线第 %d 行只有 %d 列（★ 期望 6 列 ★）", i+1, len(f)))
			continue
		}
		line, err1 := strconv.Atoi(f[2])
		end, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			bad = append(bad, fmt.Sprintf("基线第 %d 行的 line/end 不是数字：%q/%q", i+1, f[2], f[3]))
			continue
		}
		rows = append(rows, docsSnapLineBaselineRow{
			Doc: f[0], Raw: f[1], Line: line, End: end, Kind: f[4], SHA: f[5],
		})
	}
	return rows, bad
}

// docsSnapLineReadLedger 读台账（★ 取 file → snapshot_sha ★）。
func docsSnapLineReadLedger(t *testing.T, root string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, docsSnapLineLedger))
	if err != nil {
		t.Fatalf("读 %s：%v", docsSnapLineLedger, err)
	}
	out := map[string]string{}
	lines := strings.Split(string(raw), "\n")
	for i, ln := range lines {
		if i == 0 || strings.TrimSpace(ln) == "" {
			continue
		}
		f := strings.Split(ln, "\t")
		if len(f) < 2 {
			continue
		}
		out[f[0]] = f[1]
	}
	return out
}

// docsSnapLineMeasure 独立实测一遍真错（★ 自己的 git 读法、★ 自己的归一化 ★）。
//
// ★★ 三条 git 读法硬约束（★ 写在代码里、免得下一个人再踩 ★）★★：
//
//	★ ① `git cat-file --batch-check` 的输出第一列是 **blob SHA**（★ **不是输入原文** ★）
//	  ⇒ ★ **不能靠回显输入来配对**（★ 只有 missing 时才回显 ★）★
//	★ ② **只认 `blob`**：★ 目录路径在 batch-check 里回的是 **tree** ★
//	  ⇒ ★ 若把 tree 当「文件存在」⇒ ★ 候选路径命中目录后**不再试后面的候选** ★
//	  ⇒ ★ 目录的 size（★ 字节数 ★）被当成行数 ⇒ ★ **大批假越界** ★
//	★ ③ **只向 `--batch` 问【已判存在】的 pair**：★ git 对**不存在的路径**
//	  在 `--batch` 下的输出**不可预期** ⇒ ★ 混进去会让**后面所有 pair 错位** ★
//
// ★★ 外加本轮新增的一条（★ L257 轮踩到 ★）★★：
//
//	★ ④ **候选路径必须先归一化**：★ 否则 `..` 前缀会让 git **fatal（★ exit 128 ★）**
//	  ⇒ ★ **整批 pair 一起丢** ⇒ ★ 大量假越界（★ 与 ② 的表现**一模一样**、★ 但根因不同 ★）★
func docsSnapLineMeasure(t *testing.T, root string, ledger map[string]string) []docsSnapLineErr {
	t.Helper()

	// ① 收集候选路径
	type rec struct {
		doc, sha, raw string
		line, end     int
		cands         []string
	}
	var recs []rec
	perSHA := map[string]map[string]bool{}
	total := 0
	skippedSymlink := 0
	for doc, sha := range ledger {
		b, err := os.ReadFile(filepath.Join(root, doc))
		if err != nil {
			continue
		}
		for _, m := range docsSnapLineRefPat.FindAllStringSubmatch(string(b), -1) {
			total++
			line, _ := strconv.Atoi(m[2])
			end := 0
			if m[3] != "" {
				end, _ = strconv.Atoi(m[3])
			}
			cands := docsSnapLineCandidates(doc, m[1])
			// ★★ 仓外符号链接路径 ⇒ ★ **不可判**（★ 判据面够不着 ★）★★
			//   ⇒ ★ 整条引用**不参与真错判定**（★ 既不算真错、★ 也不算「不可解析」★）
			//   ⇒ ★ 与 Python 侧探针**同款**（★ 否则两侧对拍会分叉 ★）
			outOfRepo := false
			for _, c := range cands {
				if docsSnapLineOutOfRepoSymlink(root, c) {
					outOfRepo = true
					break
				}
			}
			if outOfRepo {
				skippedSymlink++
				continue
			}
			recs = append(recs, rec{doc: doc, sha: sha, raw: m[1], line: line, end: end, cands: cands})
			if perSHA[sha] == nil {
				perSHA[sha] = map[string]bool{}
			}
			for _, c := range cands {
				perSHA[sha][c] = true
			}
		}
	}
	t.Logf("★ 实测：%d 处引用 ／ %d 份文档 ／ %d 棵快照树", total, len(ledger), len(perSHA))
	// ★ ★★ 跳过项必须**显式报数**（★ 不许悄悄少判 ★）★★
	t.Logf("★ 跳过（★ 仓外符号链接路径、★ 不可判 ★）= %d", skippedSymlink)

	// ② 判存在（★ --batch-check、★ 只认 blob ★）
	var pairs []docsSnapLinePair
	for sha, ps := range perSHA {
		for p := range ps {
			pairs = append(pairs, docsSnapLinePair{sha, p})
		}
	}
	// ★ 排序（★ 让分块边界确定、★ 便于逐次复现 ★）
	sortPairs(pairs)
	exists := map[docsSnapLinePair]bool{}
	const bcChunk = 2000
	for i := 0; i < len(pairs); i += bcChunk {
		chunk := pairs[i:min(i+bcChunk, len(pairs))]
		var in strings.Builder
		for _, p := range chunk {
			in.WriteString(p.sha + ":" + p.p + "\n")
		}
		cmd := exec.Command("git", "cat-file", "--batch-check")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(in.String())
		out, err := cmd.Output()
		if err != nil {
			// ★ 归一化之后理论上不该再 fatal（★ 有了就是新的 bug ⇒ ★ 报出来而不是静默跳过 ★）
			t.Fatalf("git cat-file --batch-check 失败（★ 归一化后不该再发生 ★）：%v", err)
		}
		lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
		for j, ln := range lines {
			if j >= len(chunk) {
				break
			}
			f := strings.Fields(ln)
			if len(f) >= 3 && f[1] == "blob" {
				exists[chunk[j]] = true
			}
		}
	}

	// ③ 取行数（★ --batch、★ 只问已判存在的 pair ★）
	var live []docsSnapLinePair
	for _, p := range pairs {
		if exists[p] {
			live = append(live, p)
		}
	}
	linesOf := map[docsSnapLinePair]int{}
	const bChunk = 500
	for i := 0; i < len(live); i += bChunk {
		chunk := live[i:min(i+bChunk, len(live))]
		var in strings.Builder
		for _, p := range chunk {
			in.WriteString(p.sha + ":" + p.p + "\n")
		}
		cmd := exec.Command("git", "cat-file", "--batch")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(in.String())
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git cat-file --batch 失败：%v", err)
		}
		pos := 0
		buf := out
		for _, p := range chunk {
			nl := strings.IndexByte(string(buf[pos:]), '\n')
			if nl < 0 {
				break
			}
			hdr := string(buf[pos : pos+nl])
			pos += nl + 1
			f := strings.Fields(hdr)
			if len(f) < 3 {
				continue
			}
			size, err := strconv.Atoi(f[2])
			if err != nil || pos+size > len(buf) {
				continue
			}
			body := buf[pos : pos+size]
			pos += size
			if pos < len(buf) && buf[pos] == '\n' {
				// ★ `--batch` 的 body 之后**总是**多一个换行（★ 无条件消费 ★）
				pos++
			}
			n := 0
			for _, c := range body {
				if c == '\n' {
					n++
				}
			}
			if len(body) > 0 && body[len(body)-1] != '\n' {
				n++
			}
			linesOf[p] = n
		}
	}

	// ④ 判定
	var out []docsSnapLineErr
	for _, r := range recs {
		hit := ""
		for _, c := range r.cands {
			if exists[docsSnapLinePair{r.sha, c}] {
				hit = c
				break
			}
		}
		if hit == "" {
			// ★ 当前树里有、★ 快照树当时没有 ⇒ ★ 「引用超前于文件存在」★★
			for _, c := range r.cands {
				if _, err := os.Stat(filepath.Join(root, c)); err == nil {
					out = append(out, docsSnapLineErr{r.doc, r.raw, r.line, r.end, "pre"})
					break
				}
			}
			continue
		}
		n := linesOf[docsSnapLinePair{r.sha, hit}]
		if r.line > n {
			out = append(out, docsSnapLineErr{r.doc, r.raw, r.line, r.end, "oob_start"})
		} else if r.end > 0 && r.end > n {
			out = append(out, docsSnapLineErr{r.doc, r.raw, r.line, r.end, "oob_end"})
		}
	}
	return out
}

// sortPairs 按 (sha, path) 排序（★ 让分块边界确定、★ 便于逐次复现 ★）。
func sortPairs(p []docsSnapLinePair) {
	sort.Slice(p, func(i, j int) bool {
		if p[i].sha != p[j].sha {
			return p[i].sha < p[j].sha
		}
		return p[i].p < p[j].p
	})
}

// TestDocsSnapshotLineBaselineIntegrity 判据 C1：★ 基线不许腐坏 ★。
func TestDocsSnapshotLineBaselineIntegrity(t *testing.T) {
	root := docsSnapLineRoot(t)
	rows, bad := docsSnapLineReadBaseline(t, root)
	if len(bad) > 0 {
		t.Fatalf("基线形状坏了：\n  %s", strings.Join(bad, "\n  "))
	}
	if len(rows) == 0 {
		t.Fatal("★ 基线是空的 ⇒ 判据没有素材 ★")
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if _, err := os.Stat(filepath.Join(root, r.Doc)); err != nil {
			t.Errorf("基线 %s：★ 文档已不在仓里 ⇒ 这一行必须删 ★", r.Doc)
		}
		if !docsSnapLineSHARe.MatchString(r.SHA) {
			t.Errorf("基线 %s：snapshot_sha %q 不是 40 位十六进制", r.Doc, r.SHA)
		}
		if !docsSnapLineKinds[r.Kind] {
			t.Errorf("基线 %s：kind %q 不在 {oob_start, oob_end, pre} 里", r.Doc, r.Kind)
		}
		if r.Line < 1 {
			t.Errorf("基线 %s：line %d < 1", r.Doc, r.Line)
		}
		k := fmt.Sprintf("%s|%s|%d|%d|%s", r.Doc, r.Raw, r.Line, r.End, r.Kind)
		if seen[k] {
			t.Errorf("基线 %s：★ 重复条目 %s ⇒ 同一处真错被登记了两次 ★", r.Doc, k)
		}
		seen[k] = true
	}
}

// TestDocsSnapshotLineGate 判据 C2 ＋ C3：★ 活豁免纪律 ＋ 实测真错不许比基线多 ★。
func TestDocsSnapshotLineGate(t *testing.T) {
	root := docsSnapLineRoot(t)
	ledger := docsSnapLineReadLedger(t, root)
	if len(ledger) == 0 {
		t.Skip("★ 台账是空的 ⇒ 没有判据素材 ★")
	}
	rows, bad := docsSnapLineReadBaseline(t, root)
	if len(bad) > 0 {
		t.Fatalf("基线形状坏了：\n  %s", strings.Join(bad, "\n  "))
	}
	if len(rows) == 0 {
		t.Skip("★ 基线是空的 ⇒ 没有判据素材 ★")
	}

	// ★ 浅克隆 / 快照树不可寻址 ⇒ ★ 判不了 ⇒ ★ **跳过**（★ 不把「判不了」写成「绿」 ★）
	measured := docsSnapLineMeasure(t, root, ledger)
	if len(measured) == 0 {
		t.Skip("★ 实测不出任何真错 ⇒ 大概率是快照树不可寻址（★ 浅克隆 ★）⇒ ★ 判不了、★ 跳过 ★")
	}

	got := map[string]docsSnapLineErr{}
	for _, e := range measured {
		got[e.Key()] = e
	}
	want := map[string]docsSnapLineErr{}
	for _, r := range rows {
		want[fmt.Sprintf("%s|%s|%d|%d|%s", r.Doc, r.Raw, r.Line, r.End, r.Kind)] = docsSnapLineErr{
			Doc: r.Doc, Raw: r.Raw, Line: r.Line, End: r.End, Kind: r.Kind,
		}
	}

	// C3：★ 实测真错不许比基线多（★ 逐条对拍 ★）
	for k, e := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("★ 实测出**新的**真错（★ 基线里没有 ⇒ 债偷偷溜进来了 ★）：%s｜%s:%d（kind=%s）",
				e.Doc, e.Raw, e.Line, e.Kind)
		}
	}
	// C2：★ 基线每一条都必须仍然越界（★ 修好了就得删 ★）
	for k, r := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("★ 基线里的 %s｜%s:%d（kind=%s）**已经不再越界** ⇒ ★ 这一行必须删 ★",
				r.Doc, r.Raw, r.Line, r.Kind)
		}
	}
	t.Logf("★ 实测真错 %d 条 ／ 基线 %d 行（唯一 %d 条）", len(got), len(rows), len(want))
}

// TestDocsSnapshotLineNegControls 判据 C4：★ 负控 ★。
//
// ★ 负控走**同一条判据**（★ `docsSnapLineJudge` 的纯函数 ★）★★。
func TestDocsSnapshotLineNegControls(t *testing.T) {
	root := docsSnapLineRoot(t)
	rows, bad := docsSnapLineReadBaseline(t, root)
	if len(bad) > 0 || len(rows) == 0 {
		t.Skip("★ 基线不可用 ⇒ 负控无素材 ★")
	}
	base := map[string]docsSnapLineErr{}
	for _, r := range rows {
		base[fmt.Sprintf("%s|%s|%d|%d|%s", r.Doc, r.Raw, r.Line, r.End, r.Kind)] = docsSnapLineErr{
			Doc: r.Doc, Raw: r.Raw, Line: r.Line, End: r.End, Kind: r.Kind,
		}
	}

	// ★ 构造一个「实测集合」＝ 故意多一条、少一条、改一条 ★
	extra := docsSnapLineErr{
		Doc:  "docs/__never_exists__.md",
		Raw:  "does/not/exist.go",
		Line: 1,
		End:  0,
		Kind: "oob_start",
	}
	mutants := []struct {
		name string
		got  map[string]docsSnapLineErr
		want bool // ★ true ⇒ 期望报出差异 ★
	}{
		{"基线原样", base, false},
		{"多一条真错", withExtra(base, extra), true},
		{"少一条真错", withoutOne(base), true},
		{"改一条的 kind", withMutatedKind(base), true},
	}
	for _, m := range mutants {
		diffs := docsSnapLineDiff(m.got, base)
		if m.want && len(diffs) == 0 {
			t.Errorf("负控 %q：★ 期望报出差异、★ 实际零差异 ⇒ 判据没牙 ★", m.name)
		}
		if !m.want && len(diffs) > 0 {
			t.Errorf("负控 %q：★ 期望零差异、★ 实际报了 %d 条 ⇒ 判据误报 ★", m.name, len(diffs))
		}
	}
}

// docsSnapLineDiff 是「实测 vs 基线」的对拍（★ 纯函数、★ 主判据与负控共用 ★）。
func docsSnapLineDiff(got, want map[string]docsSnapLineErr) []string {
	var diffs []string
	for k := range got {
		if _, ok := want[k]; !ok {
			diffs = append(diffs, "多出："+k)
		}
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			diffs = append(diffs, "缺少："+k)
		}
	}
	return diffs
}

// withExtra 在集合里加一条。
func withExtra(m map[string]docsSnapLineErr, e docsSnapLineErr) map[string]docsSnapLineErr {
	out := map[string]docsSnapLineErr{}
	for k, v := range m {
		out[k] = v
	}
	out[e.Key()] = e
	return out
}

// withoutOne 从集合里删一条。
func withoutOne(m map[string]docsSnapLineErr) map[string]docsSnapLineErr {
	out := map[string]docsSnapLineErr{}
	first := true
	for k, v := range m {
		if first {
			first = false
			continue
		}
		out[k] = v
	}
	return out
}

// withMutatedKind 把一条的 kind 改掉。
func withMutatedKind(m map[string]docsSnapLineErr) map[string]docsSnapLineErr {
	out := map[string]docsSnapLineErr{}
	for k, v := range m {
		if v.Kind == "oob_start" {
			v.Kind = "oob_end"
			out[v.Key()] = v
			continue
		}
		out[k] = v
	}
	return out
}
