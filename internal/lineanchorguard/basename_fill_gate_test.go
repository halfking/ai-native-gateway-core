package lineanchorguard_test

// basename_fill_gate_test.go —— 「**basename 多候选未消歧**」的棘轮门（★ 2026-12-02 L292 轮新增 ★）
//
// ★★ 这道门补的是哪块缺口 ★★
//
// ★ handoff §5 第 1 项 ① 点名的「**裸文件名补全路径**」——★ 本轮把它从「一句待办」变成
// ★ **可判定、可棘轮、有名字**的面 ★
//
// ★ 事实（★ 逐条实测、★ 树 ＝ `781ae119f1` ＋ 本轮改动 ★）：
// ★ `web-mobile/src` 里有一批行号锚引用**只写了文件名、没写目录**（★ 如 `handler.go:1115` ★）
// ★ 而仓内**有多个同名 Go 文件**（★ `handler.go` **11** 个 ／ `main.go` **89** 个 ★）
// ★ ⇒ ★ **解析不出唯一文件** ⇒ ★ 它们落在「**路径不可解析**」桶里（★ 不判 ★）★★
//
// ★★ 本轮做成的三件事（★ **终态读数**、★ 下面这些数字是**最终**的 ★）★★：
//
//	★ ① **补全**：★ **12 条**引用**补成了完整路径**（★ 依据：★ 端点归属唯一 ＋ **人工逐条核对** ★）
//	  ⇒ ★ 「路径不可解析」从 **64** 降到 **52** ★
//	  ⇒ ★ 而**并行车道**随后用自己的批次 35／36／37／40 把余下 **51** 条也全补成完整路径
//	  ⇒ ★ ⇒ ★ **本轮终态该桶只剩 1 条**（★ 而那 1 条是上游批次 40 补错后被本轮撤销的 ★）★
//	★ ② **分类**：★ 逐条**劈成四类**（★ `no-anchor` ／ `anchor-tie` ／ `filename-wrong` ／
//	  `anchor-absent` ★）⇒ ★ 「不判」从此**逐条有名字** ★★
//	  ⇒ ★ 终态只剩 `filename-wrong` **1** 条（★ 其余三类已归零 ★）★
//	★ ③ **棘轮**：★ 新增一条多候选引用必须登记、★ 登记项修好了必须删 ⇒ ★ 门会红 ★
//	  ⇒ ★ 而**反向棘轮本轮实测真触发过**：★ 登记 20 条 ⇒ ★ 上游补全 19 条 ⇒ ★ **逐条删到只剩 1 条** ★
//
// ★★ **★ 而「面被清空」这件事本身、★ 本轮也真踩到了 ★★**：
// ★ 并行车道把整桶补空之后、★ 「扫描面里一条多候选未消歧的引用都没有」⇒ ★ 而这**既可能是**
// ★ 「面真的干净了」、★ **也可能是**「扫描器死了」⇒ ★ 两者**在读数上长得一模一样** ★
// ★ ⇒ ★ 所以本门加了一条【C8 合成正例】：★ 扫描器还抓不抓得到一条**裸名多候选**引用？ ★
// ★ ⇒ ★ 抓得到 ⇒ ★ 面是真干净（★ 本门无事可做、★ 绿 ★）；抓不到 ⇒ ★ 扫描器坏了（★ 红 ★）★
//
// ★★★ **★ 而本门最要紧的一条是【C6 补全自证】★★★ ★
//
// ★ 补全路径是**改引用文本**（★ 前端注释 ★）⇒ ★ 补错 ⇒ **引用就指向了错文件** ★
// ★ ⇒ ★ 所以补全**必须被机器验证**、★ 而不是靠人觉得自己补对了 ★
// ★ ⇒ ★ 本门重算每条**已补全**引用的判定结果：★ **落进「漂移(符号不在被引文件)」**
//   （★ 那是真错 ★）⇒ ★ **红** ★
// ★ ⇒ ★ ★ **本轮实测真抓到了**：★ `api/annotations.ts:24` 曾被补成 `admin/handler.go:1136-1139`
//   ★ ⇒ ★ 而它的锚点符号 `writeInternalTextErr` **不在任何 `handler.go` 里**
//   ★ ⇒ ★ ⇒ **被引文件名本身写错** ⇒ ★ ⇒ **已撤销那次补全** ★★ ★
// ★ ⇒ ★ ⇒ **⇒ 补全的门自证是真有牙齿的、★ 不是走过场** ★★
//
// ★★ **判据清单（★ C1–C8、★ 逐条对应仓内测试函数 ★）★★：
//
//	C1（双向完备·棘轮）：★ 所有「basename 多候选未消歧」的引用 ⇒ **必须逐条登记**；
//	                       ★ 登记的 ⇒ **必须仍然是**多候选未消歧（★ 修好了就删登记 ★）
//	C2（候选集重算）：★ 登记的**同名候选数**与**锚点命中候选数**必须与磁盘实测一致
//	C3（分类重算）：★ 登记的**分类**必须与判据重算一致（★ 封闭词表 ★）
//	C4（端点归属重算）：★ 登记的**端点归属候选**必须与判据重算一致
//	C5（理由非空）：★ 每条必须写清「为什么它还不能判」
//	C6（补全自证·漂移）：★ 凡**已补全**的引用 ⇒ **不得**落进「漂移(真错)」★
//	C6b（补全自证·存在）：★ 凡**已补全**的引用 ⇒ **被引路径必须在仓内真实存在** ★
//	C8（扫描器活性）：★ 合成一条裸名多候选引用 ⇒ ★ 扫描器必须仍能把它抓出来 ★
//	                   （★ 「面空了」与「扫描器死了」在读数上一样 ⇒ ★ 必须有这条区分 ★）★★
//
// ★★ **与既有门的分工（★ 不重叠 ★）**：★
//
//	★ 既有 `drift_ledger.tsv` 管的是「**已解析出文件**、★ 但锚点符号不在里面」的真错 ★
//	★ ★ 而本门管的是「**连文件都指不到**」这一族 ★（★ 解析阶段的问题 ★）★
//	★ ⇒ ★ 两族**不重叠**、★ 但合起来才是「引用指不到东西」的全部形态 ★★

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

const (
	// basenameAmbiguousLedgerRel 是「多候选未消歧」基线的仓内相对路径。
	basenameAmbiguousLedgerRel = "internal/lineanchorguard/basename_ambiguous_ledger.tsv"
)

// ★ 分类的封闭词表（★ 门会逐条校验 ★）
const (
	ambClassNoAnchor      = "no-anchor"
	ambClassAnchorTie     = "anchor-tie"
	ambClassFilenameWrong = "filename-wrong"
	ambClassAnchorAbsent  = "anchor-absent"
)

var knownAmbClasses = []string{
	ambClassNoAnchor,
	ambClassAnchorTie,
	ambClassFilenameWrong,
	ambClassAnchorAbsent,
}

// ── 判据本体（★ 纯函数、★ 与生成基线的探针**独立实现** ⇒ 两者互为对拍 ★）──

// ambEndpointRe 是端点字面量正则（★ 与 `scan.go` 的 `endpointPattern` 同口径 ★）。
var ambEndpointRe = regexp.MustCompile(`/api/[A-Za-z0-9_/{}.:-]+`)

// ambGoFiles 复刻 `LoadRepo` 的候选集口径（★ 跳过 SkipDirs、★ 含 `_test.go` ★）。
func ambGoFiles(t *testing.T, root string) []string {
	t.Helper()
	skip := map[string]bool{}
	for _, d := range strings.Split(lineanchorguard.SkipDirs, ",") {
		skip[d] = true
	}
	var rels []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skip[info.Name()] && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(info.Name(), ".go") {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	sort.Strings(rels)
	return rels
}

// ambFileReader 读仓内文件（★ 带缓存 ★）。
type ambFileReader struct {
	root  string
	text  map[string]string
	lines map[string][]string
}

func newAmbFileReader(t *testing.T, root string) *ambFileReader {
	t.Helper()
	return &ambFileReader{root: root, text: map[string]string{}, lines: map[string][]string{}}
}

func (r *ambFileReader) textOf(rel string) string {
	if v, ok := r.text[rel]; ok {
		return v
	}
	p := filepath.Join(r.root, filepath.FromSlash(rel))
	if filepath.IsAbs(rel) {
		// ★ 负控臂会用**临时目录里的合成候选文件** ⇒ ★ 绝对路径要能直接读 ★
		p = rel
	}
	b, err := os.ReadFile(p)
	if err != nil {
		r.text[rel] = ""
		r.lines[rel] = nil
		return ""
	}
	r.text[rel] = string(b)
	r.lines[rel] = strings.Split(string(b), "\n")
	return r.text[rel]
}

func (r *ambFileReader) linesOf(rel string) []string {
	r.textOf(rel)
	return r.lines[rel]
}

// ambAnchorHit 判断某个锚点 token 是否出现在该文件里（★ 与 `Repo.HasSymbol` 同口径 ★）：
// ★ 端点按**大小写敏感**子串、★ 标识符按**大小写不敏感**子串 ★。
func ambAnchorHit(fileText string, t lineanchorguard.Token) bool {
	if fileText == "" {
		return false
	}
	if t.Kind == lineanchorguard.TokenEndpoint {
		return strings.Contains(fileText, t.Value)
	}
	return strings.Contains(strings.ToLower(fileText), strings.ToLower(t.Value))
}

// ambAnchorHitCandidates 数「锚点命中」的同名候选个数。
func ambAnchorHitCandidates(cands []string, tokens []lineanchorguard.Token, fr *ambFileReader) int {
	n := 0
	for _, c := range cands {
		txt := fr.textOf(c)
		for _, tk := range tokens {
			if ambAnchorHit(txt, tk) {
				n++
				break
			}
		}
	}
	return n
}

// ambEndpointAttribution 算「端点归属」：★ 引用附近端点字面量**唯一**落在的同名候选 ★。
//
// ★ 为什么这条判据值钱（★ 本轮实测 ★）：★ 它**对行号位移完全不敏感**（★ 端点路由不随插行而变 ★）
// ★ ⇒ ★ 而「被引行区间有无活代码」那条（★ 行号级 ★）**会误命中**（★ 本轮实测到 1 例 ★）
// ⇒ ★ ⇒ ★ 两个口径必须都留着、★ 且**不许把行号级那条当消歧依据** ★
func ambEndpointAttribution(f lineanchorguard.Finding, cands []string, fr *ambFileReader) string {
	srcRel := filepath.Join(fr.root, "web-mobile/src", filepath.FromSlash(f.Ref.File))
	b, err := os.ReadFile(srcRel)
	if err != nil {
		return ""
	}
	srcLines := strings.Split(string(b), "\n")
	eps := map[string]bool{}
	for i := f.Ref.Line - 1; i < len(srcLines) && i < f.Ref.Line+40; i++ {
		if i < 0 {
			continue
		}
		for _, e := range ambEndpointRe.FindAllString(srcLines[i], -1) {
			eps[e] = true
		}
	}
	score := map[string]int{}
	for e := range eps {
		for _, c := range cands {
			if strings.Contains(fr.textOf(c), e) {
				score[c]++
			}
		}
	}
	best, bestScore, tie := "", 0, false
	for c, s := range score {
		if s > bestScore {
			best, bestScore, tie = c, s, false
		} else if s == bestScore && s > 0 {
			tie = true
		}
	}
	if bestScore > 0 && !tie {
		return best
	}
	return ""
}

// ambClassify 判一条多候选引用的**分类**（★ 互斥、★ 优先级自上而下 ★）。
//
// ★ 四类（★ 与基线文件的 class 列一一对应 ★）：
//
//	① `no-anchor`      —— ★ 同行没有任何锚点 ⇒ ★ 没有行内证据 ★
//	② `filename-wrong` —— ★ 锚点不在任何同名候选里、★ 却在仓内别的文件里 ⇒ ★ 文件名写错 ★
//	③ `anchor-absent`  —— ★ 锚点不在仓内任何 Go 文件里 ⇒ ★ 锚点是死符号 ★
//	④ `anchor-tie`     —— ★ 锚点在 ≥2 个同名候选里都存在 ⇒ ★ 锚点不区分 ★
func ambClassify(f lineanchorguard.Finding, cands []string, fr *ambFileReader, allGoText string) string {
	if len(f.Ref.Tokens) == 0 {
		return ambClassNoAnchor
	}
	hit := ambAnchorHitCandidates(cands, f.Ref.Tokens, fr)
	if hit > 0 {
		return ambClassAnchorTie
	}
	for _, tk := range f.Ref.Tokens {
		if ambAnchorHit(allGoText, tk) {
			return ambClassFilenameWrong
		}
	}
	return ambClassAnchorAbsent
}

// ── 基线读取 ─────────────────────────────────────────────────────────────

type ambLedgerRow struct {
	Key       string
	Base      string
	CandCount int
	AnchorHit int
	Endpoint  string
	Class     string
	Reason    string
}

func ambParseLedger(t *testing.T, root string) []ambLedgerRow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(basenameAmbiguousLedgerRel)))
	if err != nil {
		t.Fatalf("读基线 %s: %v", basenameAmbiguousLedgerRel, err)
	}
	var rows []ambLedgerRow
	for i, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 7 {
			t.Errorf("基线 %s 第 %d 行只有 %d 列（★ 期望 7 列 ★）", basenameAmbiguousLedgerRel, i+1, len(f))
			continue
		}
		rows = append(rows, ambLedgerRow{
			Key:       f[0],
			Base:      f[1],
			CandCount: atoiSafe(f[2]),
			AnchorHit: atoiSafe(f[3]),
			Endpoint:  f[4],
			Class:     f[5],
			Reason:    f[6],
		})
	}
	if len(rows) == 0 {
		// ★ ★★ 基线为空**不是**门失效 ★★ ★
		// ★ 它只说明「**当前没有多候选未消歧的引用**」⇒ ★ 而这是**好事** ★
		// ★ ⇒ ★ 所以这里不硬失败、★ 把「面是不是真的空」交给【C8 合成正例】去证明 ★
		// ★ ⇒ ★ 而「登记了但面里没有」那种陈旧登记、★ 由 C1 的反向棘轮去报 ★
		return rows
	}
	return rows
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return n
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// ── 事实收集（★ 扫描面：★ 所有「多候选未消歧」的引用 ★）──────────────────

type ambFact struct {
	Key       string
	Base      string
	CandCount int
	AnchorHit int
	Endpoint  string
	Class     string
	Finding   lineanchorguard.Finding
}

// ambCollectFacts 收集扫描面：★ 桶＝路径不可解析、★ 且**同名候选数 > 1** 的引用 ★。
func ambCollectFacts(t *testing.T, root string) []ambFact {
	t.Helper()
	findings, _ := load(t)
	goFiles := ambGoFiles(t, root)
	byBase := map[string][]string{}
	all := strings.Builder{}
	fr := newAmbFileReader(t, root)
	for _, rel := range goFiles {
		byBase[filepath.Base(rel)] = append(byBase[filepath.Base(rel)], rel)
		all.WriteString(fr.textOf(rel))
	}
	var out []ambFact
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketPathUnresolved {
			continue
		}
		base := filepath.Base(f.Ref.GoFile)
		cands := byBase[base]
		if len(cands) <= 1 {
			continue
		}
		out = append(out, ambFact{
			Key:       f.Ref.Key(),
			Base:      base,
			CandCount: len(cands),
			AnchorHit: ambAnchorHitCandidates(cands, f.Ref.Tokens, fr),
			Endpoint:  ambEndpointAttribution(f, cands, fr),
			Class:     ambClassify(f, cands, fr, all.String()),
			Finding:   f,
		})
	}
	return out
}

// ── C1：双向完备（★ 棘轮 ★）───────────────────────────────────────────────

// TestBasenameAmbiguousLedgerIsCompleteBothWays 是本门的主判据：
// ① 扫描面里每一条「basename 多候选未消歧」的引用 ⇒ **必须逐条登记**；
// ② 登记的 ⇒ **必须仍然是**多候选未消歧（★ 修好了就删登记 ★）。
func TestBasenameAmbiguousLedgerIsCompleteBothWays(t *testing.T) {
	root := repoRoot(t)
	facts := ambCollectFacts(t, root)
	rows := ambParseLedger(t, root)

	if len(facts) == 0 {
		// ★ ★★ 「面空了」≠「扫描器死了」★★ ★
		// ★ 这两件事**在读数上完全一样** ⇒ ★ ⇒ 所以必须有一条**合成正例**来区分它们 ★
		// ★ ⇒ ★ 面空了就跑合成正例：★ 扫描器还抓不抓得到一条「裸名多候选」的引用？ ★
		// ★   抓得到 ⇒ ★ 面是真干净（★ 本门无事可做 ★）；抓不到 ⇒ ★ 扫描器坏了（★ 红 ★）★
		if !ambScannerAlive(t, root) {
			t.Fatalf("扫描面里一条「basename 多候选未消歧」的引用都没有、★ 而【C8 合成正例】也没被抓到\n" +
				"  ★ ⇒ ★ **扫描面失效** ⇒ ★ 本门会恒绿 ⇒ ★ 不许放过 ★\n" +
				"  ★ ⇒ ★ 请先修扫描器、★ 再谈门")
		}
		t.Logf("扫描面里没有「basename 多候选未消歧」的引用、★ 而【C8 合成正例】证明扫描器仍活着 ⇒ ★ 面已清干净 ⇒ 本门无事可做")
	}
	registered := map[string]bool{}
	for _, r := range rows {
		if registered[r.Key] {
			t.Errorf("基线里 %s 登记了两次", r.Key)
			continue
		}
		registered[r.Key] = true
	}
	for _, f := range facts {
		if !registered[f.Key] {
			t.Errorf("「basename 多候选未消歧」的引用 **没有登记**在 %s 里 ⇒\n"+
				"  ★ 引用：%s（★ 被引 %s、★ 同名候选 %d 个 ★）\n"+
				"  ★ ⇒ ★ 它落在「路径不可解析」桶里（★ **不判** ★）⇒\n"+
				"  ★ ⇒ ★ 不登记 ⇒ ★ 它的分类没人知道、★ 它的债没人认领 ⇒\n"+
				"  ★ ⇒ ★ 请在基线里补一行（★ 分类 ＋ 理由 ★）",
				basenameAmbiguousLedgerRel, f.Key, f.Base, f.CandCount)
		}
	}
	for _, r := range rows {
		if !registered[r.Key] {
			continue
		}
		found := false
		for _, f := range facts {
			if f.Key == r.Key {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("基线里登记了 %s、★ 而扫描面里已经没有这条「多候选未消歧」引用 ⇒ **登记陈旧**\n"+
				"  ★ ⇒ ★ 要么它被修好了（★ 路径补全了 / 歧义消失了 ★）⇒ ★ **请删掉这一行** ★\n"+
				"  ★ ⇒ ★ 要么基线登记错了 ⇒ ★ **名单不许变成免死金牌** ★",
				r.Key)
		}
	}
	t.Logf("多候选未消歧引用 %d 条；基线登记 %d 条", len(facts), len(rows))
}

// ── C2／C3／C4：三项重算（★ 候选数 ／ 分类 ／ 端点归属 ★）─────────────────

// TestBasenameAmbiguousLedgerMatchesJudge 逐条重算基线的三项派生值。
//
// ★ ★★ 为什么这一条要有牙 ★★
//
// ★ 基线里写着候选数、锚点命中数、分类、端点归属 ⇒ ★ 而它们**都能从磁盘重算** ★
// ⇒ ⇒ ★ ⇒ **若基线写错、★ 这一条会红** ⇒ ⇒ ★ ⇒ **基线与事实不可能各说各话** ★★
// ★ ⇒ ★ 而且生成基线的探针与本门是**两份独立实现** ⇒ ★ ★ **两者一致即对拍** ★★
func TestBasenameAmbiguousLedgerMatchesJudge(t *testing.T) {
	root := repoRoot(t)
	rows := ambParseLedger(t, root)
	facts := ambCollectFacts(t, root)
	byKey := map[string]ambFact{}
	for _, f := range facts {
		byKey[f.Key] = f
	}
	legal := map[string]bool{}
	for _, c := range knownAmbClasses {
		legal[c] = true
	}
	for _, r := range rows {
		f, ok := byKey[r.Key]
		if !ok {
			// ★ 陈旧登记由 C1 报 ⇒ 这里不重复报 ★
			continue
		}
		if r.CandCount != f.CandCount {
			t.Errorf("基线里 %s 的同名候选数写成 %d、★ 而判据重算得 %d",
				r.Key, r.CandCount, f.CandCount)
		}
		if r.AnchorHit != f.AnchorHit {
			t.Errorf("基线里 %s 的锚点命中候选数写成 %d、★ 而判据重算得 %d",
				r.Key, r.AnchorHit, f.AnchorHit)
		}
		wantEP := f.Endpoint
		if wantEP == "" {
			wantEP = "-"
		}
		if r.Endpoint != wantEP {
			t.Errorf("基线里 %s 的端点归属候选写成 %q、★ 而判据重算得 %q",
				r.Key, r.Endpoint, wantEP)
		}
		if !legal[r.Class] {
			t.Errorf("基线里 %s 的分类 %q 不在封闭词表内（★ 合法值：%s ★）",
				r.Key, r.Class, strings.Join(knownAmbClasses, " / "))
			continue
		}
		if r.Class != f.Class {
			t.Errorf("基线里 %s 的分类写成 %q、★ 而判据重算得 %q\n"+
				"  ★ ⇒ ★ 分类变了（★ 锚点补上了 / 文件名被改了 / 歧义消失了 ★）⇒\n"+
				"  ★ ⇒ ★ 请同步基线（★ 分类是债的**形状**、★ 变了就得重写 ★）",
				r.Key, r.Class, f.Class)
		}
	}
}

// ── C5：理由非空 ─────────────────────────────────────────────────────────

// TestBasenameAmbiguousLedgerReasonsWritten 钉住基线的**理由**列。
//
// ★ ★★ 为什么理由也要钉 ★★
//
// ★ ★ 基线不是白名单、★ 是「已认领的债」⇒ ⇒ 每条都要写清「★ 为什么它还不能判 ★」
// ★ ⇒ ★ 而「理由」是**人**给的 ⇒ ★ **门能查它非空、★ 但查不了它对不对** ★
// ★ ⇒ ★ ⇒ 所以更要查「非空、★ 且不是空壳」★
func TestBasenameAmbiguousLedgerReasonsWritten(t *testing.T) {
	root := repoRoot(t)
	rows := ambParseLedger(t, root)
	for _, r := range rows {
		if strings.TrimSpace(r.Reason) == "" {
			t.Errorf("基线里 %s **没有写理由** ⇒\n"+
				"  ★ ⇒ ★ 登记不是白名单、★ 是「已认领的债」⇒ ⇒ 每条都要写清它为什么还不能判 ★", r.Key)
			continue
		}
		if len([]rune(r.Reason)) < 12 {
			t.Errorf("基线里 %s 的理由只有 %d 个字 ⇒ 太短 ⇒\n"+
				"  ★ ⇒ ★ 请写清「★ 它为什么还不能判、★ 以及缺的是什么证据 ★」", r.Key, len([]rune(r.Reason)))
		}
	}
}

// ── C6：补全自证（★ 本门最要紧的一条 ★）──────────────────────────────────

// TestFilledBasenameRefsDoNotBecomeRealDrift 是本轮补全的**机器自证**。
//
// ★ ★★ 为什么必须有这一条 ★★
//
// ★ 补全路径是**改引用文本** ⇒ ★ 补错 ⇒ **引用就指向了错文件** ⇒ ★ 而那是**真错** ★
// ★ ⇒ ★ 所以「补全对不对」**不能靠人觉得自己对** ⇒ ★ **必须由门重算并判红** ★
//
// ★ ★★ 而本轮实测真抓到了 ★★：★ `api/annotations.ts:24` 曾被补成 `admin/handler.go:1136-1139`
// ★ ⇒ ★ 而它的锚点符号 `writeInternalTextErr` **不在任何 `handler.go` 里**（★ 实测在
// ★ `admin/annotation_handler.go` 等 10 个文件里 ★）⇒ ★ ⇒ **被引文件名本身写错**
// ★ ⇒ ★ ⇒ **那次补全已撤销** ⇒ ★ ⇒ **⇒ 这条门是真有牙齿的** ★★
func TestFilledBasenameRefsDoNotBecomeRealDrift(t *testing.T) {
	findings, _ := load(t)
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketDrift {
			continue
		}
		// ★ 只看**被引路径含目录**的（★ 那是本轮补全出来的形状 ★）
		if !strings.Contains(f.Ref.GoFile, "/") {
			continue
		}
		t.Errorf("**已补全**的引用 %s 落进了「%s」⇒\n"+
			"  ★ 目标：%s（★ 理由：%s ★）\n"+
			"  ★ ⇒ ★ **补全补错了** ⇒ ★ 引用现在指向错文件 ⇒ ★ **这是真错** ★\n"+
			"  ★ ⇒ ★ 请把引用改回裸名、★ 或改成真正的那个文件（★ 判据：★ 锚点符号必须落在目标文件里 ★）",
			f.Ref.Key(), f.Bucket, f.Target, f.Reason)
	}
}

// ── C6b：已补全的路径必须**真实存在**（★ 本轮实测真抓到上游的错路径 ★）──────

// TestFilledBasenamePathsMustExist 是本轮补全的**第二条机器自证**。
//
// ★ ★★ 为什么需要这一条（★ 本轮实测撞出来的 ★）★★
//
// ★ C6（漂移自证）只能抓「**文件存在、★ 但补错成另一个真实文件**」那一类 ★
// ★ ⇒ ★ 而本轮实测撞到**另一类**：★ 上游批次 35–37 的批量补全把路径补成了
//
//	★ **`admin/annotation_admin/handler.go`**（★ **多了一个不存在的目录段 `_admin`** ★）
//
// ★ ⇒ ★ 这种路径在仓内**根本不存在** ⇒ ★ **落进「路径不可解析」桶** ⇒ ★
// ★ **而「路径不可解析」是【不判】桶** ⇒ ★ ⇒ ★ **C6 抓不到它** ★
// ★ ⇒ ⇒ ★ ⇒ **必须有第二条判据**：★ **凡看起来补全过（★ 路径含目录 ★）的引用、
//
//	★ 那个路径必须在仓内真实存在（★ 精确命中或唯一后缀命中 ★）** ★
//
// ★ ⇒ ⇒ ★ 否则批量补全会把「不判」桶**灌满错路径**、★ 而门全绿 ★★
//
// ★ ★★ 而这一条在本轮**实测抓到了 10 处**（★ 全部来自上游的批量补全 ★）★★
func TestFilledBasenamePathsMustExist(t *testing.T) {
	root := repoRoot(t)
	goFiles := ambGoFiles(t, root)
	exact := map[string]bool{}
	bySuffix := map[string][]string{}
	for _, rel := range goFiles {
		exact[rel] = true
		parts := strings.Split(rel, "/")
		for k := 1; k < len(parts); k++ {
			key := strings.Join(parts[k:], "/")
			bySuffix[key] = append(bySuffix[key], rel)
		}
	}
	resolvable := func(path string) bool {
		if exact[path] {
			return true
		}
		parts := strings.Split(path, "/")
		for k := 1; k < len(parts); k++ {
			if hits := bySuffix[strings.Join(parts[k:], "/")]; len(hits) == 1 {
				return true
			}
		}
		return false
	}

	findings, _ := load(t)
	for _, f := range findings {
		if !strings.Contains(f.Ref.GoFile, "/") {
			continue
		}
		if resolvable(f.Ref.GoFile) {
			continue
		}
		t.Errorf("**已补全**的引用 %s 指向的路径 %q **在仓内不存在** ⇒\n"+
			"  ★ ⇒ ★ 批量补全补出了一个**不存在的路径**（★ 多半是多加了目录段 ★）⇒\n"+
			"  ★ ⇒ ★ 而这种错**落进「路径不可解析」桶**（★ 不判 ★）⇒ ★ **C6 抓不到它** ⇒\n"+
			"  ★ ⇒ ★ 请把路径改成仓内**真实存在**的那个文件（★ 判据：★ 路径必须能唯一解析 ★）",
			f.Ref.Key(), f.Ref.GoFile)
	}
}

// ── C7：负控（★ 判据自检 ★）───────────────────────────────────────────────

// TestAmbClassifyJudgeHasTeeth 是分类判据的负控臂：★ 判据本身必须能分辨差异 ★。
//
// ★ ★★ 五组对照（★ 每一组都是「★ 一对一错 ★」）★★
//
//	① 无锚点 ⇒ `no-anchor`
//	② 锚点在 ≥2 个候选里 ⇒ `anchor-tie`
//	③ 锚点不在候选里、★ 但在仓内别的文件里 ⇒ `filename-wrong`
//	④ 锚点不在仓内任何文件里 ⇒ `anchor-absent`
//	⑤ 端点锚按**大小写敏感**子串判（★ 判据自检：★ 大小写不同 ⇒ 不算命中 ★）
func TestAmbClassifyJudgeHasTeeth(t *testing.T) {
	root := repoRoot(t)
	fr := newAmbFileReader(t, root)

	// 合成候选集：★ 两个假文件 + 一个「仓内别处」的文件 ★
	dir := t.TempDir()
	mk := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("写 %s: %v", p, err)
		}
		return p
	}
	candA := mk("cand_a.go", "package a\nfunc Alpha() {}\n")
	candB := mk("cand_b.go", "package b\nfunc Alpha() {}\n")
	mk("elsewhere.go", "package c\nfunc Gamma() {}\n")

	allText := "package c\nfunc Gamma() {}\n"

	mkRef := func(tokens []lineanchorguard.Token) lineanchorguard.Finding {
		return lineanchorguard.Finding{Ref: lineanchorguard.Ref{Tokens: tokens}}
	}

	// ① 无锚点
	if got := ambClassify(mkRef(nil), []string{candA, candB}, fr, allText); got != ambClassNoAnchor {
		t.Errorf("无锚点 ⇒ 分类 %q，want %q", got, ambClassNoAnchor)
	}
	// ② 锚点在两个候选里都存在 ⇒ tie
	if got := ambClassify(mkRef([]lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "Alpha"}}),
		[]string{candA, candB}, fr, allText); got != ambClassAnchorTie {
		t.Errorf("锚点在多候选命中 ⇒ 分类 %q，want %q", got, ambClassAnchorTie)
	}
	// ③ 锚点不在候选里、但在仓内别处 ⇒ filename-wrong
	if got := ambClassify(mkRef([]lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "Gamma"}}),
		[]string{candA, candB}, fr, allText); got != ambClassFilenameWrong {
		t.Errorf("锚点在别处 ⇒ 分类 %q，want %q", got, ambClassFilenameWrong)
	}
	// ④ 锚点在仓内任何地方都不存在 ⇒ anchor-absent
	if got := ambClassify(mkRef([]lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "Zeta"}}),
		[]string{candA, candB}, fr, allText); got != ambClassAnchorAbsent {
		t.Errorf("锚点不存在 ⇒ 分类 %q，want %q", got, ambClassAnchorAbsent)
	}
	// ⑤ 端点锚大小写敏感
	if ambAnchorHit("package x\nconst P = \"/API/Foo\"\n", lineanchorguard.Token{Kind: lineanchorguard.TokenEndpoint, Value: "/api/Foo"}) {
		t.Errorf("端点锚的大小写敏感判据失效 ⇒ 大小写不同却被判命中")
	}
	if !ambAnchorHit("package x\nconst P = \"/api/Foo\"\n", lineanchorguard.Token{Kind: lineanchorguard.TokenEndpoint, Value: "/api/Foo"}) {
		t.Errorf("端点锚逐字命中判据失效")
	}
}

// ── C8：扫描器活性（★ 「面空了」与「扫描器死了」必须能分开 ★）─────────────

// ambScannerAlive 是本轮实测逼出来的**活性探针**。
//
// ★ ★★ 为什么需要它 ★★
//
// ★ 本轮落笔前、★ 并行车道用自己的批次 35／36／37／40 把「路径不可解析」整桶补空了
// ⇒ ★ 于是「扫描面里一条多候选未消歧的引用都没有」这件事**真的发生了** ★
// ⇒ ★ 而它**既可能是**「面真的干净了」、★ **也可能是**「扫描器坏了」★
// ⇒ ★ 两者**在读数上完全一样** ⇒ ★ ⇒ 所以必须造一条**合成的裸名多候选引用**
// ⇒ ★ 交给扫描器判一遍：★ 抓得到 ⇒ ★ 扫描器活着；抓不到 ⇒ ★ 扫描器死了 ★
//
// ★ ★★ 为什么不落文件 ★★：★ 合成引用**只在内存里**（★ `ScanRefs` + `Judge` ★）
// ⇒ ★ **零生产写**、★ 零临时文件、★ 不碰仓内任何一行 ★
func ambScannerAlive(t *testing.T, root string) bool {
	t.Helper()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	// ★ 预热符号全集（★ 否则锚点符号会被符号过滤器剔掉 ⇒ 落进「无复合锚」桶 ★）
	// ★ 而本探针要验的是「**路径不可解析**」这一桶 ⇒ ★ 得给它一个**活着**的锚点 ★
	repo.MarkSymbols("admin/handler.go")
	refs := lineanchorguard.ScanRefs("// 见 handler.go:1517 的 `writeError`\n", "api/__synthetic__.ts")
	if len(refs) != 1 {
		t.Logf("【C8 合成正例】扫描器只抓到 %d 条引用（want 1）⇒ 它对真实引用同样会漏", len(refs))
		return false
	}
	f := repo.Judge(refs[0])
	if f.Bucket != lineanchorguard.BucketPathUnresolved {
		t.Logf("【C8 合成正例】合成引用被判成 %q（want %q）⇒ 判据抓不住这一族",
			f.Bucket, lineanchorguard.BucketPathUnresolved)
		return false
	}
	return true
}

// TestBasenameScannerStillCatchesBareMultiCandidate 是【C8】的门面。
//
// ★ ★★ 它每次 push 都跑、★ 不管扫描面空不空 ★★
//
// ★ 有了它、★ 「面空了」就**不再**是一个会误伤的红项 ★
// ★ ⇒ ★ 而「扫描器死了」仍然是红的 ★★ ★
func TestBasenameScannerStillCatchesBareMultiCandidate(t *testing.T) {
	root := repoRoot(t)
	if !ambScannerAlive(t, root) {
		t.Fatalf("【C8 合成正例】扫描器抓不到一条合成的裸名多候选引用 ⇒ 扫描面失效 ⇒ 本门会恒绿")
	}
}
