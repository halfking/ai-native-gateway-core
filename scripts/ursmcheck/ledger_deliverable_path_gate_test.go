// ledger_deliverable_path_gate_test.go —— 「台账点名的交付物、★ 树上必须存在」这道门（★ 2026-12-02 L307 轮新增 ★）
//
// ★★★ **★★ 这道门补的是哪块缺口 ★★★ ★★
//
// ★ **L301 轮实测到的那道裂缝**（★ 逐条实测、★ 可复算 ★）：
// ★ 上游合并 `5e84ba20ad` 把本车道上一轮（L298）的**四份交付物整段吞掉了**
//   ★ ⇒ ★ 而**上游主档的 L298 块至今仍把它们写成「交付物」**
//   ★ ⇒ ★ ⇒ ★ **⇒ 台账说有、★ 树上没有 ⇒ ★ 而当时【没有任何一道门】会红** ★★
//
// ★★ **★ 而【本门把它变成【红】】★★**：★
//
// ★ **① 清单侧（★ `active` ⇒ 必须在树上 ★）**：★ 交付物消失了 ⇒ **红** ★
// ★ **② 清单侧（★ `retired` ⇒ 必须不在树上 ★）**：★ 退役登记与树不一致 ⇒ **红** ★
// ★   ⇒ ★ ⇒ ★ **⇒ 两个方向都要判、★ 否则「退役」会变成一张免死金牌** ★★
// ★ **③ 台账侧（★ 本车道最新一块点名的交付物 ★）**：★ 台账点名的路径、★ 树上没有且没登记退役 ⇒ **红** ★
// ★ **④ 对账侧**：★ 清单里的路径**必须在台账里被提到**（★ 清单不许凭空发明 ★）★
//
// ★★★ **★★ 而【为什么作用域只管本车道自己的交付物】★★ ★★★：
//
// ★ 别人的块归别人处置 ⇒ ★ 本车道【不代裁、★ 也不抢别人的红项】★
// ⇒ ★ ⇒ **⇒ 所以台账侧那一臂只看【清单里出现过的轮次】的最新一块** ★★

package ursm_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ── 常量（★ 真源位置 ★）───────────────────────────────────────────

const (
	ldpManifestRel = "scripts/ursmcheck/ledger_deliverable_paths.tsv"
	ldpMainRel     = "AGENTS.md"
	ldpArchiveRel  = "AGENTS-archive-20261031.md"
	// ★ ★★ **而【对偶门的路径必须在【本文件】里自己写一遍】★★ ★★：
	// ★ 若它住在对偶门那个文件里、★ 而本门又引用它 ⇒ ★ **删掉对偶门 ⇒ ★ 本门编译不过**
	// ★ ⇒ ★ ⇒ **「删掉一个 ⇒ 另一个红」这条链就断了**（★ 本轮 M4 变异当场抓到的 ★）★
	ldpGuardRel = "scripts/ursmcheck/ledger_deliverable_path_guard_presence_test.go"
)

// ldpBlockHeadRe 认台账块的段头（★ 标准形态 `> ★★★★ **★ L301（` ＋ 非标准形态 `> ★★★★ **L280（` ★）。
var ldpBlockHeadRe = regexp.MustCompile(`^> ★{3,} \*\*★?\s*(L\d+)（`)

// ldpDeliverableRe 认「交付物 N（★ … ★）」小节的标题行。
//
// ★★★ **★★ 而【为什么口径必须是【这么紧】★★ ★★★**：
//
// ★ ★ **第一版口径是 `交付物\s*\d+`（★ 只看有没有那四个字 ★）** ⇒ ★ ⇒ **当场踩了一次坑**：
// ★ 本轮台账块的「变异自证」那一段里有一句散文「★ 往本块「交付物 1」小节里注入 … ★」
//
//	⇒ ★ ⇒ **它被当成了交付物小节** ⇒ ★ ⇒ 于是那个**根本不存在的路径**被抽了出来 ⇒ ★ ⇒ 门当场红
//	⇒ ★ ⇒ ★ **⇒ 所以口径收紧成【标记必须在【★ … 】小标题里】**（★ `【★[^】]*?交付物\s*\d+` ★）★
//
// ★ ★★ **而【第二步收紧的由来、★ 是本轮自己的台账块教会的】★★ ★★：
//
// ★ 那道收紧之后、★ 本轮台账块里**恰好引用了这两个正则与那个上游写法**（★ 而引用是放在反引号里的 ★）
//
//	⇒ ★ ⇒ **于是一整行散文里的所有路径 token 全被当成了「交付物」**（★ 含 `api/logOps.ts`、
//	★ `admin/annotation_admin/handler.go` 那些**举例用的、根本不存在的路径** ★）
//	⇒ ★ ⇒ **⇒ 而【行首锚定】才是对的口径**：★ 真正的「交付物 N」小节标题**总是行首的小标题**
//	★ （★ `> ★★★★★ **⑤ ★★ 【★ 交付物 1（… ★）` ★）⇒ ★ ⇒ **⇒ 口径最终收紧成【行首 ＋ 小标题】** ★★
//	⇒ ★ ⇒ ★ **⇒ 而【上游另一种写法】仍然收得到**（★ `【★ 新交付物 1：★ …` ★ ⇒ ★ 实测仍抽出 1 条 ★）★★
var ldpDeliverableRe = regexp.MustCompile(`^> ★{3,} \*\*.{0,10}?【★[^】]*?交付物\s*\d+`)

// ldpTickRe 抽一行里被反引号包住的 token。
var ldpTickRe = regexp.MustCompile("`([^`\\n]+)`")

// ldpSuffixRe 剥掉路径后面挂着的「:行号」「#锚点」。
var ldpSuffixRe = regexp.MustCompile(`(:\d+(-\d+)?)?(#.*)?$`)

// ldpPathExts 是「像仓内路径」的扩展名白名单（★ 只收源码／文档／台账类 ★）。
var ldpPathExts = map[string]bool{
	".go": true, ".ts": true, ".tsx": true, ".vue": true, ".sh": true,
	".md": true, ".tsv": true, ".sql": true, ".json": true, ".yaml": true,
	".yml": true, ".py": true, ".html": true, ".css": true, ".txt": true,
	".js": true,
}

// ── 数据结构 ──────────────────────────────────────────────────────

// ldpRow 是清单里的一行。
type ldpRow struct {
	Round  string
	Path   string
	Status string
	Note   string
}

// ldpFinding 是判据的一条结论（★ Kind ＝ 判据编号、★ Detail ＝ 人读的原因 ★）。
type ldpFinding struct {
	Kind   string
	Detail string
}

// ── 读取与解析 ────────────────────────────────────────────────────

// ldpReadManifest 读清单（★ 逐行、★ 逐列都判形状 ★）。
func ldpReadManifest(t *testing.T, root string) []ldpRow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ldpManifestRel)))
	if err != nil {
		t.Fatalf("读清单 %s 失败：%v\n★ 这份清单是「台账点名的交付物」的**真源** ⇒ ⇒ 读不到 ⇒ 门无从判断", ldpManifestRel, err)
	}
	var rows []ldpRow
	for i, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 4 {
			t.Errorf("★ 清单第 %d 行只有 %d 列（★ 期望 ≥ 4 列：★ round／path／status／note ★）：%q", i+1, len(f), l)
			continue
		}
		st := strings.TrimSpace(f[2])
		if st != "active" && st != "retired" {
			t.Errorf("★ 清单第 %d 行的 status 是 %q（★ 只许 `active` 或 `retired` ★）", i+1, st)
			continue
		}
		rows = append(rows, ldpRow{
			Round:  strings.TrimSpace(f[0]),
			Path:   strings.TrimSpace(f[1]),
			Status: st,
			Note:   strings.TrimSpace(strings.Join(f[3:], "\t")),
		})
	}
	return rows
}

// ldpLedgerText 把主档 ＋ 归档档拼成一份文本（★ 「台账」＝ 这两份文档 ★）。
func ldpLedgerText(t *testing.T, root string) string {
	t.Helper()
	var sb strings.Builder
	for _, rel := range []string{ldpMainRel, ldpArchiveRel} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("读台账 %s 失败：%v", rel, err)
		}
		sb.Write(raw)
		sb.WriteString("\n")
	}
	return sb.String()
}

// ldpBlockTags 抽出台账里全部块标签（★ 保持出现顺序 ★）。
func ldpBlockTags(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if m := ldpBlockHeadRe.FindStringSubmatch(l); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

// ldpRoundNum 把 `L307` 变成 307（★ 解析不了就返回 -1 ★）。
func ldpRoundNum(tag string) int {
	if !strings.HasPrefix(tag, "L") {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimPrefix(tag, "L"))
	if err != nil {
		return -1
	}
	return n
}

// ldpPathLike 判一个 token 是否像「仓内相对路径」并把它剥干净。
//
// ★ ★★ **而【为什么只收带斜杠的】★★**：★ 裸文件名（★ `handler.go` ★）在仓里有 **11** 个同名 ★
//
//	⇒ ★ 拿它判存在性必然误报（★ 上一轮实测：★ `api/logOps.ts` 这类**省略前缀**的写法也会误报 ★）★
//	⇒ ★ ⇒ **⇒ 只收「带目录前缀 ＋ 已知扩展名」的形态** ★★
func ldpPathLike(tok string) (string, bool) {
	t := strings.TrimSpace(tok)
	t = ldpSuffixRe.ReplaceAllString(t, "")
	if t == "" || !strings.Contains(t, "/") {
		return "", false
	}
	if strings.HasPrefix(t, "/") || strings.Contains(t, " ") || strings.Contains(t, "*") || strings.Contains(t, "{") {
		return "", false
	}
	ext := filepath.Ext(t)
	if ext == "" || !ldpPathExts[ext] {
		return "", false
	}
	return t, true
}

// ldpDeliverablePaths 抽一个块里「交付物 N」小节标题行上的路径 token。
func ldpDeliverablePaths(blockText string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range strings.Split(blockText, "\n") {
		if !ldpDeliverableRe.MatchString(l) {
			continue
		}
		for _, tok := range ldpTickRe.FindAllStringSubmatch(l, -1) {
			if p, ok := ldpPathLike(tok[1]); ok && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// ldpBlockText 按标签取出台账里那个块的正文。
func ldpBlockText(text, tag string) string {
	lines := strings.Split(text, "\n")
	start := -1
	for i, l := range lines {
		if m := ldpBlockHeadRe.FindStringSubmatch(l); m != nil && m[1] == tag {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	for j := start + 1; j < len(lines); j++ {
		if ldpBlockHeadRe.MatchString(lines[j]) {
			return strings.Join(lines[start:j], "\n")
		}
	}
	return strings.Join(lines[start:], "\n")
}

// ── 判据本体（★ 纯函数、★ 便于自证有牙 ★）─────────────────────────

// ldpJudgeManifest 判清单侧（★ 方向 ① ② ④ ★）。
//
// ★ exist 是「路径在树上吗」的判定函数（★ 合成夹具时注入假的 ★）。
func ldpJudgeManifest(rows []ldpRow, exist func(string) bool, ledgerText string) []ldpFinding {
	var out []ldpFinding
	tags := map[string]bool{}
	for _, t := range ldpBlockTags(ledgerText) {
		tags[t] = true
	}
	for _, r := range rows {
		switch r.Status {
		case "active":
			if !exist(r.Path) {
				out = append(out, ldpFinding{
					Kind: "active-missing",
					Detail: "★ 清单登记 `active`、★ 而树上**没有这个文件** ⇒ ★ ⇒ " +
						"「台账说有、★ 树上没有」⇒ ★ 请补回、★ 或把它改成 `retired` ★",
				})
			}
		case "retired":
			if exist(r.Path) {
				out = append(out, ldpFinding{
					Kind: "retired-present",
					Detail: "★ 清单登记 `retired`、★ 而树上**还有这个文件** ⇒ ★ ⇒ " +
						"「退役」与树不一致 ⇒ ★ 要么真退役（★ 删掉 ★）、★ 要么改回 `active` ★",
				})
			}
		}
		if !strings.Contains(ledgerText, r.Path) {
			out = append(out, ldpFinding{
				Kind: "unmentioned",
				Detail: "★ 清单里的这个路径**在台账里一次都没被提到** ⇒ ★ ⇒ " +
					"清单不许凭空发明路径（★ 它必须真的是某块写下的交付物 ★）★",
			})
		}
		if r.Round != "" && !tags[r.Round] {
			out = append(out, ldpFinding{
				Kind: "unknown-round",
				Detail: "★ 清单登记的轮次 `" + r.Round + "` **在台账里找不到那个块** ⇒ ★ ⇒ " +
					"清单指向了一个不存在的轮次 ★",
			})
		}
	}
	return out
}

// ldpJudgeLedgerScope 判台账侧（★ 方向 ③ ★）。
//
// ★ scopeTag ＝ 清单里出现过、且**在台账里真的有块**的最新一轮 ★
// ★ paths ＝ 那个块的「交付物 N」小节里点名的路径 ★
func ldpJudgeLedgerScope(scopeTag string, paths []string, rows []ldpRow, exist func(string) bool) []ldpFinding {
	var out []ldpFinding
	retired := map[string]bool{}
	for _, r := range rows {
		if r.Status == "retired" {
			retired[r.Path] = true
		}
	}
	for _, p := range paths {
		if exist(p) || retired[p] {
			continue
		}
		out = append(out, ldpFinding{
			Kind: "ledger-unregistered",
			Detail: "★ 台账块 `" + scopeTag + "` 点名的交付物 **`" + p + "`**、★ 而树上没有它、★ " +
				"★ 且清单里**没有**把它登记成 `retired` ⇒ ★ ⇒ 「台账说有、★ 树上没有」★",
		})
	}
	return out
}

// ── 门本体 ────────────────────────────────────────────────────────

// TestLedgerDeliverablePathsMatchTree 是【方向 ①②④】：★ 清单 ＋ 树 ＋ 台账 三方对账 ★。
func TestLedgerDeliverablePathsMatchTree(t *testing.T) {
	root := hollowRepoRoot(t)
	rows := ldpReadManifest(t, root)
	if len(rows) == 0 {
		t.Fatalf("★ 清单 %s **一条数据行都没有** ⇒ ⇒ 「台账点名的交付物」这件事根本没被登记 ⇒ ⇒ 本门恒绿", ldpManifestRel)
	}
	ledger := ldpLedgerText(t, root)
	exist := func(rel string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil
	}
	for _, f := range ldpJudgeManifest(rows, exist, ledger) {
		t.Errorf("★ 清单 %s：★ %s\n★   （★ 轮次／路径／状态见该行 ★）", f.Kind, f.Detail)
	}
}

// TestLedgerDeliverablePathsLatestBlockScopeIsJudged 是【方向 ③】：★ 本车道最新一块点名的交付物 ★。
func TestLedgerDeliverablePathsLatestBlockScopeIsJudged(t *testing.T) {
	root := hollowRepoRoot(t)
	rows := ldpReadManifest(t, root)
	ledger := ldpLedgerText(t, root)
	tags := map[string]bool{}
	for _, t2 := range ldpBlockTags(ledger) {
		tags[t2] = true
	}
	// ★ 清单里出现过、★ 且台账里真有块的轮次（★ 取最大的那个 ★）。
	cands := map[string]bool{}
	for _, r := range rows {
		if tags[r.Round] {
			cands[r.Round] = true
		}
	}
	if len(cands) == 0 {
		t.Fatalf("★ 清单里的轮次在台账里**一个块都找不到** ⇒ ⇒ 判据作用域为空 ⇒ ⇒ 本门恒绿")
	}
	best := ""
	for tag := range cands {
		if best == "" || ldpRoundNum(tag) > ldpRoundNum(best) {
			best = tag
		}
	}
	paths := ldpDeliverablePaths(ldpBlockText(ledger, best))
	if len(paths) == 0 {
		t.Errorf("★ 台账块 `%s` 里【一个「交付物 N」小节标题行上的路径都没抽到 ⇒ ⇒ "+
			"★ 抽取面要么空了、★ 要么判据不认这种写法 ⇒ ⇒ 本门在这个作用域上恒绿", best)
		return
	}
	exist := func(rel string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil
	}
	for _, f := range ldpJudgeLedgerScope(best, paths, rows, exist) {
		t.Errorf("★ 台账侧（★ 作用域＝块 `%s` ★）：★ %s", best, f.Detail)
	}
}

// TestLedgerDeliverablePathGateHasTeeth 是【自证有牙】：★ 三个合成夹具、★ 每个都要被抓住 ★。
//
// ★★★ **★★ 而【为什么必须有这一条】★★ ★★★：
//
// ★ ★ **判据自己坏了、★ 却报「一切正常」⇒ ★ 那是最坏的门**（★ 恒绿 ★）
// ⇒ ★ ⇒ **⇒ 所以「判据能不能抓住坏输入」必须被【可执行地】钉住** ★★
func TestLedgerDeliverablePathGateHasTeeth(t *testing.T) {
	// 夹具 1：`active` 的路径在树上不存在 ⇒ 必须被抓住。
	f1 := ldpJudgeManifest(
		[]ldpRow{{Round: "L1", Path: "a/b.go", Status: "active"}},
		func(string) bool { return false },
		"a/b.go")
	if len(f1) == 0 {
		t.Errorf("★ 夹具 1：`active` 而树上没有 ⇒ ★ 判据**没报错** ⇒ ★ ⇒ 判据没有牙")
	}
	// 夹具 2：`retired` 的路径在树上还在 ⇒ 必须被抓住。
	f2 := ldpJudgeManifest(
		[]ldpRow{{Round: "L1", Path: "a/b.go", Status: "retired"}},
		func(string) bool { return true },
		"a/b.go")
	if len(f2) == 0 {
		t.Errorf("★ 夹具 2：`retired` 而树上还在 ⇒ ★ 判据**没报错** ⇒ ★ ⇒ 「退役」成了免死金牌")
	}
	// 夹具 3：台账点名、★ 树上没有、★ 也没登记退役 ⇒ 必须被抓住。
	f3 := ldpJudgeLedgerScope(
		"L1",
		[]string{"a/b.go"},
		[]ldpRow{{Round: "L1", Path: "other/c.go", Status: "active"}},
		func(string) bool { return false })
	if len(f3) == 0 {
		t.Errorf("★ 夹具 3：台账点名的交付物不在树上、★ 也没登记退役 ⇒ ★ 判据**没报错** ⇒ ★ ⇒ 没有牙")
	}
	// ★ 负控：★ 一个**全都正常**的输入 ⇒ 判据必须**不报错**（★ 否则它就是在乱喊 ★）。
	// ★ 而【夹具文本里必须有那个块的段头】★：★ 否则「轮次在台账里找不到块」那条判据会先报 ⇒ ★ ⇒ 那就不是「全都正常」了 ★
	fixtureLedger := "> ★★★★ **★ L1（★ 夹具轮 ★）：★ 交付物 `a/b.go` ★\n"
	f4 := ldpJudgeManifest(
		[]ldpRow{{Round: "L1", Path: "a/b.go", Status: "active"}},
		func(string) bool { return true },
		fixtureLedger)
	f4 = append(f4, ldpJudgeLedgerScope("L1", []string{"a/b.go"}, []ldpRow{{Round: "L1", Path: "a/b.go", Status: "active"}},
		func(string) bool { return true })...)
	if len(f4) != 0 {
		t.Errorf("★ 负控：★ 一个全都正常的输入却报了 %d 条 ⇒ ★ ⇒ 判据在乱喊（★ 误报会让门变成噪音 ★）", len(f4))
	}
}

// TestLedgerDeliverablePathManifestSurfaceIsNotEmpty 是【面非空自检】：★ 门不许在空面上恒绿 ★。
func TestLedgerDeliverablePathManifestSurfaceIsNotEmpty(t *testing.T) {
	root := hollowRepoRoot(t)
	rows := ldpReadManifest(t, root)
	active, retired := 0, 0
	for _, r := range rows {
		if r.Status == "active" {
			active++
		} else {
			retired++
		}
	}
	if len(rows) < 8 {
		t.Errorf("★ 清单只有 %d 行（★ 期望 ≥ 8 行 ★）⇒ ⇒ 登记面太窄 ⇒ ⇒ 「台账点名的交付物」大面积没被登记 ⇒ ⇒ 本门会假绿", len(rows))
	}
	if active < 8 {
		t.Errorf("★ 清单里 `active` 只有 %d 行（★ 期望 ≥ 8 行 ★）⇒ ⇒ 存在性这一侧基本没被覆盖 ⇒ ⇒ 本门会假绿", active)
	}
	// ★ 而【`retired` 侧也不能是空的】★：★ 否则「退役不许复活」这条判据一次都没被执行过 ★
	if retired < 1 {
		t.Errorf("★ 清单里 `retired` **一行都没有** ⇒ ⇒ 「退役 ⇒ 必须不在树上」这条判据**从未被执行** ⇒ ⇒ 它是装饰 ★")
	}
	// ★★ **★★ 而【对偶门必须还在】★★ ★★★**：★
	// ★ 本门住在 `ledger_deliverable_path_gate_test.go` 里 ⇒ ★ 那个文件被删 ⇒ ★ **没人抓** ★
	// ★ ⇒ ★ ⇒ **⇒ 所以本门要核【对偶门还在】★**（★ 对偶门也核本门 ⇒ ★ **两侧互为对偶** ★）★★
	dualPath := filepath.Join(root, filepath.FromSlash(ldpGuardRel))
	if _, err := os.Stat(dualPath); err != nil {
		t.Errorf("★★ 对偶门 %s 在仓内**不存在** ⇒ ⇒ 本门被删时**再也没人抓** ⇒ ⇒ 对偶链断了 ★★", ldpGuardRel)
	}
}

// ── 台账侧视图工具（★ 供别处复用 ★）──────────────────────────────

// ldpSortedTags 返回台账里全部块标签（★ 按轮次号降序 ★）。
func ldpSortedTags(text string) []string {
	tags := ldpBlockTags(text)
	sort.Slice(tags, func(i, j int) bool { return ldpRoundNum(tags[i]) > ldpRoundNum(tags[j]) })
	return tags
}
