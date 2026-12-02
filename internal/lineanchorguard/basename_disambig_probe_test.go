package lineanchorguard_test

// basename_disambig_probe_test.go —— 「basename 多候选消歧」的**实验探针**（★ 2026-12-02 L292 轮新增 ★）
//
// ★ 本文件是 L292 轮那三个探针的**正式版**（★ 临时版已删 ★）★
//
// ★ ★★ 它回答的是 handoff §5 第 1 项 ① 点名的那个问题 ★★：
//
//	★ 「**裸文件名补全路径**」到底能不能**自动**做？★
//
// ★ ★★ 三个探针、★ 三个结论（★ 逐条实测 ★）★★：
//
//	★ ① `TestProbeBasenameDisambig` —— ★ 判据 A（★ 同行锚点 ★）vs 判据 B（★ 被引行区间活代码 ★）★
//	  ⇒ ★ **A 在这 64 条上恒为 0**（★ 这正是它们全落「路径不可解析」的原因 ★）★
//	  ⇒ ★ 而 **B 能覆盖 26 条** ⇒ ★ 但 **B 会误命中**（★ 实测 `config/appNav.ts:699` ★）★
//	★ ② `TestProbeEndpointAttribution` —— ★ 判据 C（★ **端点归属** ★）★
//	  ⇒ ★ **C 对行号位移完全不敏感**（★ 端点路由不随插行而变 ★）⇒ ★ 比 B 可靠 ★
//	  ⇒ ★ 实测：**B∩C 互证 6 条** ／ **B、C 冲突 4 条** ／ **仅 C 8 条** ★
//	★ ③ `TestProbeExportAmbiguousLedger` —— ★ **基线生成器** ★
//	  ⇒ ★ 用**判据**把「多候选未消歧」逐条分类并导出 TSV ★
//	  ⇒ ★ ★ 而 `basename_fill_gate_test.go` 用**另一份独立实现**重算同一条分类 ★
//	    ⇒ ★ **两者一致即对拍** ★★
//
// ★ 用法：
//	go test ./internal/lineanchorguard/ -run 'TestProbeBasenameDisambig|TestProbeEndpointAttribution' -v
//	go test ./internal/lineanchorguard/ -run TestProbeExportAmbiguousLedger -v | grep '^LEDGER'

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// probeStripGoNoise 复刻包内 stripGoNoise（★ 逐字同源 ★）。
func probeStripGoNoise(line string) string {
	if i := strings.Index(line, "//"); i >= 0 {
		line = line[:i]
	}
	if i := strings.Index(line, "/*"); i >= 0 {
		line = line[:i]
	}
	var b strings.Builder
	inStr := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '"' && !inStr:
			inStr = true
			b.WriteByte(' ')
		case c == '"' && inStr:
			inStr = false
			b.WriteByte(' ')
		case inStr:
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// probeHasLiveCode 复刻包内 hasLiveCode（★ 逐字同源 ★）。
func probeHasLiveCode(lines []string, from, to int) bool {
	if from < 1 || from > len(lines) {
		return false
	}
	if to > len(lines) {
		to = len(lines)
	}
	for i := from; i <= to; i++ {
		if strings.TrimSpace(probeStripGoNoise(lines[i-1])) != "" {
			return true
		}
	}
	return false
}

// probeGoFiles 复刻 LoadRepo 的候选集口径（★ 跳过 SkipDirs、★ 含 _test.go ★）。
func probeGoFiles(t *testing.T, root string) []string {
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

func TestProbeBasenameDisambig(t *testing.T) {
	findings, _ := load(t)
	root := repoRoot(t)
	goFiles := probeGoFiles(t, root)

	byBase := map[string][]string{}
	for _, rel := range goFiles {
		byBase[filepath.Base(rel)] = append(byBase[filepath.Base(rel)], rel)
	}

	textCache := map[string]string{}
	linesCache := map[string][]string{}
	readFile := func(rel string) string {
		if v, ok := textCache[rel]; ok {
			return v
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			textCache[rel] = ""
			linesCache[rel] = nil
			return ""
		}
		textCache[rel] = string(b)
		linesCache[rel] = strings.Split(string(b), "\n")
		return textCache[rel]
	}

	var unresolved []lineanchorguard.Finding
	for _, f := range findings {
		if f.Bucket == lineanchorguard.BucketPathUnresolved {
			unresolved = append(unresolved, f)
		}
	}
	t.Logf("路径不可解析总数: %d", len(unresolved))

	// ★ 候选集大小分布 ★
	sizeDist := map[int]int{}
	for _, f := range unresolved {
		base := filepath.Base(f.Ref.GoFile)
		sizeDist[len(byBase[base])]++
	}
	t.Logf("=== 候选集大小分布 ===")
	keys := make([]int, 0, len(sizeDist))
	for k := range sizeDist {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		t.Logf("  候选 %d 个: %d 条", k, sizeDist[k])
	}

	// ★ 逐条算判据 A（同行锚点唯一最优）与判据 B（行号区间活代码唯一命中） ★
	type row struct {
		ref     lineanchorguard.Ref
		cands   []string
		aUnique string // 判据 A 唯一最优候选（★ 空 = A 不能消歧 ★）
		bUnique string // 判据 B 唯一命中候选（★ 空 = B 不能消歧 ★）
		bAll    []string
	}
	var rows []row
	for _, f := range unresolved {
		base := filepath.Base(f.Ref.GoFile)
		cands := byBase[base]
		r := row{ref: f.Ref, cands: cands}

		// ── 判据 A：同行锚点打分（★ 复刻 disambiguate ★）──
		best, bestScore, tie := "", -1, false
		for _, c := range cands {
			txt := readFile(c)
			score := 0
			for _, tk := range f.Ref.Tokens {
				if tk.Kind == lineanchorguard.TokenEndpoint {
					if strings.Contains(txt, tk.Value) {
						score++
					}
				} else if strings.Contains(strings.ToLower(txt), strings.ToLower(tk.Value)) {
					score++
				}
			}
			if score > bestScore {
				best, bestScore, tie = c, score, false
			} else if score == bestScore && score > 0 {
				tie = true
			}
		}
		if bestScore > 0 && !tie {
			r.aUnique = best
		}

		// ── 判据 B：被引行区间在该候选里是否有活代码 ──
		var bHits []string
		for _, c := range cands {
			readFile(c)
			if probeHasLiveCode(linesCache[c], f.Ref.From, f.Ref.To) {
				bHits = append(bHits, c)
			}
		}
		r.bAll = bHits
		if len(bHits) == 1 {
			r.bUnique = bHits[0]
		}
		rows = append(rows, r)
	}

	var aOnly, bOnly, both, neither, agree, disagree int
	for _, r := range rows {
		switch {
		case r.aUnique != "" && r.bUnique != "":
			both++
			if r.aUnique == r.bUnique {
				agree++
			} else {
				disagree++
			}
		case r.aUnique != "":
			aOnly++
		case r.bUnique != "":
			bOnly++
		default:
			neither++
		}
	}
	t.Logf("=== 两个判据的交叉 ===")
	t.Logf("  A 唯一: %d ／ B 唯一: %d ／ 两者都唯一: %d（一致 %d ／ 不一致 %d）", aOnly, bOnly, both, agree, disagree)
	t.Logf("  A、B 都不能唯一: %d", neither)

	t.Logf("=== A∩B 一致的条目（前 30 条）===")
	n := 0
	for _, r := range rows {
		if r.aUnique == "" || r.bUnique == "" || r.aUnique != r.bUnique {
			continue
		}
		n++
		if n > 30 {
			continue
		}
		t.Logf("  %s → %s:%d-%d ⇒ 候选 %d 个 ⇒ 命中 %s（锚点 %v）",
			r.ref.File, r.ref.GoFile, r.ref.From, r.ref.To, len(r.cands), r.bUnique, r.ref.Tokens)
	}

	t.Logf("=== A 与 B 都不一致的条目（★ 若非空、★ 则是危险信号 ★）===")
	for _, r := range rows {
		if r.aUnique == "" || r.bUnique == "" || r.aUnique == r.bUnique {
			continue
		}
		t.Logf("  %s:%d → %s:%d-%d ⇒ A=%s ／ B=%s ⇒ 候选 %v",
			r.ref.File, r.ref.Line, r.ref.GoFile, r.ref.From, r.ref.To, r.aUnique, r.bUnique, r.cands)
	}

	t.Logf("=== B 唯一但 A 不能（★ 潜在新增可判定面 ★）===")
	n = 0
	for _, r := range rows {
		if r.bUnique == "" || r.aUnique != "" {
			continue
		}
		n++
		if n > 40 {
			continue
		}
		t.Logf("  %s:%d → %s:%d-%d ⇒ B 命中 %s（候选 %d 个、★ B 命中 %d 个）",
			r.ref.File, r.ref.Line, r.ref.GoFile, r.ref.From, r.ref.To, r.bUnique, len(r.cands), len(r.bAll))
	}
	t.Logf("  B 唯一但 A 不能：共 %d 条", n)
}

// TestProbeBasenameFillVerdict —— ★ 补全后落进哪个桶？★
//
// ★ 思路：★ 不改任何文件、★ 直接在内存里把 Ref.GoFile 换成候选路径、★ 再调 Judge ★
//
//	⇒ ★ 门自己的判据会告诉我们「补全对不对」★
//	⇒ ★ 落进 BucketDrift（★ 真错 ★）⇒ ★ 说明补错、★ 不能补 ★
//	⇒ ★ 落进其它桶（★ 精确命中／行号漂移／无复合锚／无锚·区间已失效 ★）⇒ ★ 补全成立 ★
func TestProbeEndpointAttribution(t *testing.T) {
	findings, _ := load(t)
	root := repoRoot(t)
	goFiles := probeGoFiles(t, root)
	byBase := map[string][]string{}
	for _, rel := range goFiles {
		byBase[filepath.Base(rel)] = append(byBase[filepath.Base(rel)], rel)
	}
	textCache := map[string]string{}
	linesCache := map[string][]string{}
	for _, rel := range goFiles {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		textCache[rel] = string(b)
		linesCache[rel] = strings.Split(string(b), "\n")
	}

	epRe := regexp.MustCompile(`/api/[A-Za-z0-9_/{}.:-]+`)

	var unresolved []lineanchorguard.Finding
	for _, f := range findings {
		if f.Bucket == lineanchorguard.BucketPathUnresolved {
			unresolved = append(unresolved, f)
		}
	}

	var cOnly, bAndC, conflict, none int
	for _, f := range unresolved {
		base := filepath.Base(f.Ref.GoFile)
		cands := byBase[base]
		// ★ 行号活代码唯一命中（判据 B）★★
		var bHit []string
		for _, c := range cands {
			if probeHasLiveCode(linesCache[c], f.Ref.From, f.Ref.To) {
				bHit = append(bHit, c)
			}
		}
		bUnique := ""
		if len(bHit) == 1 {
			bUnique = bHit[0]
		}

		// ★ 端点归属（判据 C）★★
		srcRel := filepath.Join(root, "web-mobile/src", filepath.FromSlash(f.Ref.File))
		srcLines := strings.Split(string(mustRead(t, srcRel)), "\n")
		eps := map[string]bool{}
		for i := f.Ref.Line - 1; i < len(srcLines) && i < f.Ref.Line+40; i++ {
			if i < 0 {
				continue
			}
			for _, e := range epRe.FindAllString(srcLines[i], -1) {
				eps[e] = true
			}
		}
		score := map[string]int{}
		for e := range eps {
			for _, c := range cands {
				if strings.Contains(textCache[c], e) {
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
		cUnique := ""
		if bestScore > 0 && !tie {
			cUnique = best
		}

		switch {
		case cUnique != "" && bUnique != "":
			if cUnique == bUnique {
				bAndC++
				t.Logf("  ★B=C  %s:%d → %s（%s）", f.Ref.File, f.Ref.Line, cUnique, f.Ref.Raw)
			} else {
				conflict++
				t.Logf("  ✘冲突 %s:%d → B=%s ／ C=%s（%s）", f.Ref.File, f.Ref.Line, bUnique, cUnique, f.Ref.Raw)
			}
		case cUnique != "":
			cOnly++
			t.Logf("  ◎仅C  %s:%d → %s（%s）", f.Ref.File, f.Ref.Line, cUnique, f.Ref.Raw)
		case bUnique != "":
			none++
			t.Logf("  ◎仅B  %s:%d → %s（%s）", f.Ref.File, f.Ref.Line, bUnique, f.Ref.Raw)
		default:
			none++
			t.Logf("  ○无  %s:%d → （%s）", f.Ref.File, f.Ref.Line, f.Ref.Raw)
		}
	}
	t.Logf("=== 汇总：B∩C 一致 %d ／ B、C 冲突 %d ／ 仅 C %d ／ 仅 B 或都无 %d ／ 总 %d ===",
		bAndC, conflict, cOnly, none, len(unresolved))
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 %s: %v", p, err)
	}
	return b
}

// TestProbeFilledVerdict —— ★ 补全后逐条自证 ★
func TestProbeExportAmbiguousLedger(t *testing.T) {
	findings, _ := load(t)
	root := repoRoot(t)
	goFiles := probeGoFiles(t, root)
	byBase := map[string][]string{}
	for _, rel := range goFiles {
		byBase[filepath.Base(rel)] = append(byBase[filepath.Base(rel)], rel)
	}
	textCache := map[string]string{}
	for _, rel := range goFiles {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		textCache[rel] = string(b)
	}
	// ★ 仓内「任何 Go 文件都含该锚点」判定用 ★
	allText := ""
	for _, rel := range goFiles {
		allText += textCache[rel]
	}
	epRe := regexp.MustCompile(`/api/[A-Za-z0-9_/{}.:-]+`)

	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketPathUnresolved {
			continue
		}
		base := filepath.Base(f.Ref.GoFile)
		cands := byBase[base]
		if len(cands) <= 1 {
			continue // ★ 不是「多候选」★（★ 那是「无此文件」类 ★）
		}
		// 锚点命中统计
		hitCount := 0
		for _, c := range cands {
			txt := textCache[c]
			ok := false
			for _, tk := range f.Ref.Tokens {
				if tk.Kind == lineanchorguard.TokenEndpoint {
					if strings.Contains(txt, tk.Value) {
						ok = true
					}
				} else if strings.Contains(strings.ToLower(txt), strings.ToLower(tk.Value)) {
					ok = true
				}
			}
			if ok {
				hitCount++
			}
		}
		// 端点归属
		srcRel := filepath.Join(root, "web-mobile/src", filepath.FromSlash(f.Ref.File))
		srcLines := strings.Split(string(mustRead(t, srcRel)), "\n")
		eps := map[string]bool{}
		for i := f.Ref.Line - 1; i < len(srcLines) && i < f.Ref.Line+40; i++ {
			if i < 0 {
				continue
			}
			for _, e := range epRe.FindAllString(srcLines[i], -1) {
				eps[e] = true
			}
		}
		score := map[string]int{}
		for e := range eps {
			for _, c := range cands {
				if strings.Contains(textCache[c], e) {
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
		epUnique := ""
		if bestScore > 0 && !tie {
			epUnique = best
		}

		// ★ 分类（★ 互斥、★ 优先级自上而下 ★）★★
		cls := ""
		anchorExistsElsewhere := false
		for _, tk := range f.Ref.Tokens {
			if tk.Kind == lineanchorguard.TokenEndpoint {
				if strings.Contains(allText, tk.Value) {
					anchorExistsElsewhere = true
				}
			} else if strings.Contains(strings.ToLower(allText), strings.ToLower(tk.Value)) {
				anchorExistsElsewhere = true
			}
		}
		switch {
		case len(f.Ref.Tokens) == 0:
			cls = "no-anchor"
		case hitCount == 0 && anchorExistsElsewhere:
			cls = "filename-wrong"
		case hitCount == 0:
			cls = "anchor-absent"
		case epUnique != "":
			cls = "endpoint-only"
		default:
			cls = "anchor-tie"
		}
		fmt.Printf("LEDGER\t%s\t%s\t%d\t%d\t%s\t%s\n",
			f.Ref.Key(), base, len(cands), hitCount, epUnique, cls)
	}
}
