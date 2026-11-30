package main

// ★★ 补锚计划的**生成**（★ 核心：★ 只在「唯一命中」时动手 ★）★★

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// repoRoot 返回仓根（★ 靠 `go.mod` 定位 ★）。
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		dir = filepath.Dir(dir)
	}
	return "", fmt.Errorf("找不到仓根（go.mod）")
}

// planPhaseFn 是「生成某个阶段的补锚计划」的函数签名（★ 供测试注入替身 ★）。
//
// ★★★ **★ 为什么把阶段生成器做成参数（★ 2026-12-01 审计轮 F6 修 ★）★★★：
//
//	★ F6 的本质是「**阶段选错了**」⇒ ★ 而阶段选择**纯靠 repoRoot 里的真实数据**才能观察到 ★
//	★ ⇒ ★ 若不注入 ⇒ ★ 测试要么改真仓（★ 不可 ★）、★ 要么只能测一个**恒真的**纯函数 ★
//	★ ⇒ ⇒ ★ 注入替身 ⇒ ★ 测试能**精确断言**「选了哪个阶段、选了哪些编辑」★
type planPhaseFn func(routeFilter string, pathPhase bool) (*Plan, error)

// buildPlan 生成补锚计划（★ **两阶段** ★）。
//
// ★★ **为什么必须两阶段（★ 本轮实测撞出来的顺序问题 ★★）★★
//
//	★ 门侧 `Judge` 的**第一步**是 `Resolve`（★ 路径 ★）⇒ ★ 路径解不出来 ⇒ ★ 直接落
//	  「路径不可解析」⇒ ★ **根本走不到锚判定** ★
//	★ ⇒ ★ 所以「先补锚、后补路径」是**无效的** ⇒ ★ 必须「**先补路径 → 重扫 → 再补锚**」★★
func buildPlan(routeFilter string) (*Plan, error) {
	return buildPlanWith(buildPlanPhase, routeFilter)
}

// buildPlanWith 是 buildPlan 的**阶段生成器可注入**版本（★ 供测试断言阶段选择 ★）。
func buildPlanWith(phase planPhaseFn, routeFilter string) (*Plan, error) {
	// ★★★ **★ F6 修（★ 2026-12-01 审计轮 ★）★★★ ★★★
	//
	//	★ **原实现**：★ 阶段 ① **无条件先跑**、★ 然后在
	//	★   `routeFilter != "" && routeFilter != "R4"` 时 **return p1**（★ 阶段 ① 的计划 ★）★
	//	★ ⇒ ★ 但阶段 ① **只有 R4 块**（★ 路径补全 ★）⇒ ★ 而 R4 块对 R1/R2/R3 是**关**的 ★
	//	★ ⇒ ★ p1 **恒为空** ⇒ ★ `--route=R1/R2/R3` **恒返回 0 条计划且 exit 0** ★
	//	★ ⇒ ★ 且阶段 ②（★ R1/R2/R3 真正所在的阶段 ★）**从未执行** ★
	//	★ ⇒ ★ ★★ **后果**：★ 使用者按 `--help` 跑 `--route=R1` ⇒ ★ 得到「0 处」＋ exit 0 ★
	//	★   ⇒ ★ 误以为「该路线无事可做」⇒ ★ 而真相是「这条路线**从未被执行**」★★
	//	★ ⇒ ⇒ ★ **正确形态**：★ R1/R2/R3 **只跑阶段 ②**、★ 并**返回阶段 ② 的计划** ★
	if routeNeedsOnlyAnchorPhase(routeFilter) {
		// ── 只跑 R1/R2/R3 ⇒ ★ 跳过阶段 ①（★ 保持路线隔离 ★）、★ 直接出阶段 ② 的计划 ★
		return phase(routeFilter, false)
	}
	// ── 阶段 ①：路径补全（R4）──
	p1, err := phase(routeFilter, true)
	if err != nil {
		return nil, err
	}
	// ★ 阶段 ① 的结果要**落盘**才看得见（★ 因为阶段 ② 要重扫 ★）。
	// ★ dry-run 时不能落盘 ⇒ ⇒ 阶段 ② 在 dry-run 下**只跑 R4**（★ 保持「未改文件」的诚实 ★）。
	// ★ 阶段 ① 的落盘结果也要**可观测**（★ 本轮修的静默失败 ★）。
	phase1Done, phase1Skipped := 0, 0
	if !dryRunMode {
		phase1Done, phase1Skipped, err = applyPlan(p1)
		if err != nil {
			return nil, err
		}
	}
	// ── 阶段 ②：补锚（R1 / R2 / R3）──
	p2, err := phase(routeFilter, false)
	if err != nil {
		return nil, err
	}
	// ★ apply 模式下阶段 ① 已落盘 ⇒ ★ `plan` 里**只放阶段 ② 的编辑**（★ 免得重复应用 ★）。
	if !dryRunMode {
		// ★ ★ **Planned ＝ 两阶段计划总数**（★ 阶段① ＋ 阶段② ★）⇒ ★
		//   ★ **「计划数」与「实际落地数」的落差因此可见**（★ 本轮修的静默失败 ★）
		p2.Planned = len(p1.Edits) + len(p2.Edits)
		p2.Applied = phase1Done
		p2.Skipped = phase1Skipped
		p2.RouteCount["__阶段一已落盘"] = phase1Done
		p2.RouteCount["__阶段一被跳过"] = phase1Skipped
		return p2, nil
	}
	// ★ dry-run：★ 合并两个阶段（★ 让人看到**全量**计划 ★）。
	merged := &Plan{Edits: append(append([]Edit{}, p1.Edits...), p2.Edits...), RouteCount: map[string]int{}}
	for _, e := range merged.Edits {
		merged.RouteCount[e.Route]++
	}
	merged.Planned = len(merged.Edits)
	return merged, nil
}

// routeNeedsOnlyAnchorPhase 判断某条 routeFilter 是否**只跑阶段 ②**（★ 不跑阶段 ① ★）。
//
// ★★ **★ 为什么是这个判据（★ F6 修 ★）★★：
//
//	★ **R1 / R2 / R3 是「补锚」路线** ⇒ ★ 它们住在**阶段 ②** ★
//	★ **R4 是「补路径」路线** ⇒ ★ 它住在**阶段 ①** ★
//	★ **空 ＝ 全跑** ⇒ ★ 两阶段都跑 ★
//	★ ⇒ ⇒ ★ 所以「只跑 R1/R2/R3」的正确形态是「**只跑阶段 ②**」★
//	★ ⇒ ★ 而**不是**「跑阶段 ① 然后把阶段 ① 的空计划返回」（★ 原实现的错 ★）★★
func routeNeedsOnlyAnchorPhase(routeFilter string) bool {
	return routeFilter != "" && routeFilter != "R4"
}

// dryRunMode 是全局的 dry-run 开关（★ 由 `main` 设置 ★）。
var dryRunMode = true

// buildPlanPhase 生成单个阶段的计划。
//
// ★★ **重要：★ 每个阶段都**重新扫描**（★ 因为上一阶段已改了文件 ★）★★
func buildPlanPhase(routeFilter string, pathPhase bool) (*Plan, error) {
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return nil, err
	}
	findings, err := repo.Scan()
	if err != nil {
		return nil, err
	}

	// ★ 预热：★ 把「basename 后缀唯一命中」的文件也登记进符号全集
	//   （★ 否则那些文件的标识符不在全集里 ⇒ ★ R1 找不到候选 ★）。
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketPathUnresolved {
			continue
		}
		for _, rel := range suffixCandidates(repo, f.Ref.GoFile) {
			repo.MarkSymbols(rel)
		}
	}

	srcRoot := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot))
	plan := &Plan{RouteCount: map[string]int{}}

	for _, f := range findings {
		// ★ 只处理「无锚」与「路径不可解析」两类（★ 其余已可判定 ★）。
		if f.Bucket != lineanchorguard.BucketNoAnchor &&
			f.Bucket != lineanchorguard.BucketAnchorlessVoid &&
			f.Bucket != lineanchorguard.BucketPathUnresolved {
			continue
		}
		// ★★ **死区间的引用是真债 ⇒ 不补锚**（★ 补了也救不了它 ⇒ 留给人工重定位 ★★）
		if f.Bucket == lineanchorguard.BucketAnchorlessVoid {
			continue
		}

		p := filepath.Join(srcRoot, filepath.FromSlash(f.Ref.File))
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		if f.Ref.Line < 1 || f.Ref.Line > len(lines) {
			continue
		}
		line := lines[f.Ref.Line-1]
		spans := commentSpans(line)

		target := f.Target
		pathNote := ""
		if target == "" {
			// ★ 路径不可解析 ⇒ 先尝试「basename 后缀 ＋ 区间合理性」唯一消歧。
			cands := suffixCandidates(repo, f.Ref.GoFile)
			var plausible []string
			for _, c := range cands {
				if c == "" {
					continue
				}
				cl := repo.FileLinesForTest(c)
				if len(cl) > 0 && f.Ref.To <= len(cl) {
					plausible = append(plausible, c)
				}
			}
			if len(plausible) != 1 {
				continue
			}
			target = plausible[0]
			pathNote = fmt.Sprintf("★ 路径消歧 %s ⇒ %s", f.Ref.GoFile, target)
		}

		tl := repo.FileLinesForTest(target)
		if len(tl) == 0 {
			continue
		}

		// ── R4：路径补全（★ 把裸 basename 补成**仓内完整路径** ★）──
		//
		// ★★ **为什么这条路线价值最高（★ 交接件 §5.1 的第一步 ★★）★★
		//
		//	★ 仓里 `handler.go` 有 **11 个**同名文件（★ `main.go` / `auth.go` 同理 ★）
		//	  ⇒ ★ 裸文件名引用**在语义上就是残缺的**（★ 读的人不知道是哪个 ★）
		//	★ ⇒ ★ 补成完整路径 = **纯事实补全**（★ 不引入任何新语义 ★）
		//	  ⇒ ★ 而且它**同时修好了路径消歧**（★ 门侧 `Resolve` 直接走「精确路径」★）
		//	★ ⇒ ★ **零风险**（★ 不碰任何断言 ★、★ 不碰语义 ★）
		//
		// ★★ **为什么它必须**先跑**（★ 本轮实测撞出来的顺序问题 ★★）★★
		//
		//	★ 门侧 `Judge` 的**第一步**是 `Resolve`（★ 路径）⇒ ★ 路径解不出来 ⇒ ★ 直接落
		//	  「路径不可解析」⇒ ★ **根本走不到锚判定** ★
		//	★ ⇒ ★ 所以「先补锚、后补路径」是**无效的** ⇒ ★ 必须**先补路径、再补锚** ★★
		if routeFilter == "" || routeFilter == "R4" {
			if pathPhase {
				// ★ 只在「被引路径**能被唯一确定**」时补（★ 不猜 ★）。
				full := ""
				if f.Target != "" && f.Ref.GoFile != f.Target {
					full = f.Target
				} else if f.Target == "" {
					// ★ 路径不可解析 ⇒ 用 basename 唯一命中来补（★ 「唯一 basename」★）。
					base := filepath.Base(f.Ref.GoFile)
					var bs []string
					for _, rel := range repo.GoFiles() {
						if filepath.Base(rel) == base {
							bs = append(bs, rel)
						}
					}
					if len(bs) == 1 {
						full = bs[0]
					}
				}
				if full != "" && full != f.Ref.GoFile {
					// ★ 补全点是**被引路径文本本身**（★ 注释里那一段 ★）。
					col := strings.Index(line, f.Ref.GoFile)
					if col >= 0 && inComment(spans, col) {
						plan.Edits = append(plan.Edits, Edit{
							File: f.Ref.File, Line: f.Ref.Line, Route: "R4-路径补全",
							Anchor: full, Col: col, Length: len(f.Ref.GoFile),
							// ★★★ **R4 的替换语义与 R1 不同（★ 本轮修的真缺陷 ★）★★★：
							//   ★ 原文本 ＝ **裸 basename**（★ `handler.go` ★）
							//   ★ 替换文本 ＝ **完整路径**（★ `admin/handler.go` ★）
							//   ★ ⇒ ★ 若沿用 R1 的「原文 == Anchor」校验 ⇒ ★★ **每条都被静默跳过** ★★
							//   ★ ⇒ ★★ 走独立的 Replace/Original 分支 ★★ ⇒ ★ **且不加反引号**
							//     （★ 零语义增量优先 ★）
							Replace: full, Original: f.Ref.GoFile,
							Note: fmt.Sprintf("★ 裸文件名补成完整路径（★ 仓内唯一命中 ★）⇒ %s", full),
						})
						plan.RouteCount["R4-路径补全"]++
						continue
					}
				}
			}
		}
		if pathPhase {
			// ★ 阶段 ① 只做路径补全（★ 锚留给阶段 ② ★）。
			continue
		}
		to := f.Ref.To
		if to > len(tl) {
			to = len(tl)
		}
		seg := strings.Join(tl[f.Ref.From-1:to], "\n")

		// ★ 同行已有的锚（★ 避免重复补 ★）。
		bases := map[string]bool{}
		for _, m := range lineanchorguard.ScanRefs(line, f.Ref.File) {
			bases[baseStem(m.GoFile)] = true
		}
		existing := lineanchorguard.ExtractTokens(line, bases)

		// ── R2：唯一端点锚 ──
		if routeFilter == "" || routeFilter == "R2" {
			var eps []string
			seen := map[string]bool{}
			for _, m := range endpointPat.FindAllString(seg, -1) {
				if seen[m] {
					continue
				}
				seen[m] = true
				eps = append(eps, m)
			}
			if len(eps) == 1 {
				ep := eps[0]
				// ★ 端点必须**在 Go 树里全局存在**（★ 否则它是拼错的 ★）。
				if repo.HasEndpointForTest(ep) {
					// ★★ **只在「注释里已经写着这个端点」时才加反引号**（★ 不追加新词 ★）
					//   ★ 理由：★ 追加一个端点字面量到句尾 ⇒ ★ 读起来像噪声（★ 本轮实测 ★
					//   ★ `globalFunnelCache` 那种「句尾挂个锚」的可读性代价 ★★）
					//   ★ ⇒ ★ 只做「**形式化**」（★ 把已有词标成锚 ★）★ ⇒ ★ 零语义增量 ★
					if col, ok := findBareEndpoint(line, spans, ep); ok {
						plan.Edits = append(plan.Edits, Edit{
							File: f.Ref.File, Line: f.Ref.Line, Route: "R2-端点锚",
							Anchor: ep, Col: col, Length: len(ep),
							Note: pathNote + fmt.Sprintf("★ 注释里已有的端点 `%s` ＝ Go 树里全局存在 ⇒ 只加反引号", ep),
						})
						plan.RouteCount["R2-端点锚"]++
						continue
					}
				}
			}
		}

		// ── R1：形式化（★ 注释里已有的词 ＋ 被引文件的定义级符号 ＋ 唯一 ★）──
		if routeFilter == "" || routeFilter == "R1" {
			defs := defLevelSymbols(tl)
			commentIdents := map[string]int{}
			for _, m := range bareIdent.FindAllStringSubmatchIndex(line, -1) {
				v := line[m[2]:m[3]]
				if bases[v] || !looksLikeGoIdent(v) {
					continue
				}
				if hasToken(existing, v) {
					continue
				}
				commentIdents[v] = m[2]
			}
			var cands []string
			for v := range commentIdents {
				if defs[v] {
					cands = append(cands, v)
				}
			}
			if len(cands) == 1 {
				v := cands[0]
				// ★★ **安全约束 ①：★ 只改注释内、且该词**未被反引号包住** ★★
				//   （★ 字符串里改了会动测试标题 ★；★ 已包住的再套一层会**破坏**锚识别 ★）
				col, ok := findBareIdent(line, spans, v)
				if !ok {
					continue
				}
				plan.Edits = append(plan.Edits, Edit{
					File: f.Ref.File, Line: f.Ref.Line, Route: "R1-形式化",
					Anchor: v, Col: col, Length: len(v),
					Note: pathNote + fmt.Sprintf("★ 注释里已有的 `%s` ＝ 被引文件的定义级符号 ⇒ 只加反引号", v),
				})
				plan.RouteCount["R1-形式化"]++
				continue
			}
		}

		// ── R3：唯一区分度符号（★ 区间内 ＋ **定义级** ＋ 全文件只出现一次 ★）──
		//
		// ★★ **为什么必须再加「定义级」这一层（★ 本轮实测撞出来的 ★★）★★
		//
		//	★ 首版只要求「全文件只出现一次」⇒ ★ 候选里混进了 `Minute` / `required`
		//	  ★ / `approved` / `ANALYZE`（★ 散文词 / JSON 键 / SQL 关键词 ★）
		//	  ★ ⇒ ★ 把它们当锚 = **不忠实**（★ 注释里突然冒出一个无意义的反引号词 ★）
		//	★ ⇒ ★ 收窄到「**这个符号是此处定义的**」⇒ ★ 语义上「这段代码定义了 X」★
		//
		// ★★ **为什么也必须「只加反引号、不追加新词」（★ 本轮实测 ★★）★★
		//
		//	★ 首版把符号**追加到句尾** ⇒ ★ 实测产出像
		//	  `（funnel_cache.go:21-24，key = scope|model|window）。 `globalFunnelCache``
		//	  ★ ⇒ ★ **可读性代价明显**（★ 句尾挂个无关的词 ★）★
		//	★ ⇒ ★ 改为「**只给注释里已经写着的那个词加反引号**」⇒ ★ 零语义增量 ★
		if routeFilter == "" || routeFilter == "R3" {
			defs := defLevelSymbols(tl)
			var uniq []string
			for _, m := range bareIdent.FindAllStringSubmatch(seg, -1) {
				w := m[1]
				if len(w) < 6 {
					continue
				}
				if hasToken(existing, w) {
					continue
				}
				if !defs[w] {
					continue
				}
				cnt := 0
				for _, tl2 := range tl {
					if strings.Contains(strings.ToLower(tl2), strings.ToLower(w)) {
						cnt++
					}
				}
				if cnt == 1 {
					uniq = append(uniq, w)
				}
			}
			if len(uniq) == 1 {
				w := uniq[0]
				// ★ 注释里必须**已经写着**它（★ 否则不追加 ★）。
				col, ok := findBareIdent(line, spans, w)
				if !ok {
					continue
				}
				plan.Edits = append(plan.Edits, Edit{
					File: f.Ref.File, Line: f.Ref.Line, Route: "R3-唯一区分度符号",
					Anchor: w, Col: col, Length: len(w),
					Note: pathNote + fmt.Sprintf("★ 注释里已有的 `%s` ＝ 区间内唯一的定义级符号 ⇒ 只加反引号", w),
				})
				plan.RouteCount["R3-唯一区分度符号"]++
				continue
			}
		}
	}

	// ★ 排序（★ 让改写顺序确定 ⇒ ★ 幂等 ★）。
	sort.Slice(plan.Edits, func(i, j int) bool {
		if plan.Edits[i].File != plan.Edits[j].File {
			return plan.Edits[i].File < plan.Edits[j].File
		}
		return plan.Edits[i].Line < plan.Edits[j].Line
	})
	// ★★ **同一行的编辑必须**互不重叠**（★ 否则两次改写会互相踩 ★★）
	//   ★ 追加类（★ AppendAnchor ★）的 Col ＝ 插入点（★ 它**不占用**原有字节 ★）
	//   ★ 替换类（R1 / R4）的区间是 [Col, Col+Length) ★
	plan.Edits = dedupeOverlaps(plan.Edits)
	// ★ 去重后重算路线计数（★ 因为有些编辑被丢掉了 ★）。
	plan.RouteCount = map[string]int{}
	for _, e := range plan.Edits {
		plan.RouteCount[e.Route]++
	}
	// ★★ **计划数必须**在这里就落定**（★ F6 修 ★）★★
	//
	//	★ 原实现在 `buildPlan` 的两条分支里**分别**赋值 ⇒ ★
	//	★ `--route=R1/R2/R3` 那条早返回路径**没有赋值** ⇒ ★ `Planned` 恒为 0 ★
	//	★ ⇒ ★ main 的「全跳过即 exit 2」守卫靠 `plan.Planned > 0` 起作用 ⇒ ★
	//	★   ⇒ ★ 那条路径上**守卫恒不触发** ★
	plan.Planned = len(plan.Edits)
	return plan, nil
}

// dedupeOverlaps 去掉同一行内**区间重叠**的编辑（★ 保留先出现的那条 ★）。
func dedupeOverlaps(edits []Edit) []Edit {
	type span struct {
		s, e int
	}
	byLine := map[string][]span{}
	kept := make([]Edit, 0, len(edits))
	for _, e := range edits {
		key := fmt.Sprintf("%s:%d", e.File, e.Line)
		var s, en int
		if e.AppendAnchor {
			s, en = e.Col, e.Col
		} else {
			s, en = e.Col, e.Col+e.Length
		}
		overlap := false
		for _, sp := range byLine[key] {
			if e.AppendAnchor {
				// ★ 追加点落在某个替换区间内 ⇒ ★ 踩了 ★
				if s >= sp.s && s <= sp.e {
					overlap = true
					break
				}
				continue
			}
			if sp.s < en && s < sp.e {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		byLine[key] = append(byLine[key], span{s, en})
		kept = append(kept, e)
	}
	return kept
}

// applyPlan 执行改写。
// applyPlan 执行改写。★ 返回（★ 实际改动数、★ **被静默跳过的条数**、★ 错误 ★）★★
//
// ★ ★★ **为什么必须回传「跳过数」（★ 本轮实测抓到的真缺陷 ★★）★★：
//
//	★ 首版只回传「实际改动数」⇒ ★ ★ R4 的 199 条计划被**全部静默跳过**时，
//	  ★ **它打印「已改写 0 处」却 exit 0** ⇒ ★★ **没有任何信号提示「计划没落地」** ★★
//	★ ⇒ ★ ★ **「计划数 ≫ 实际改动数」就是量具失灵的信号** ⇒ ★ ★
//	  ★ **必须显式回传跳过数** ⇒ ★ **由调用方决定是否报警** ★★
func applyPlan(plan *Plan) (int, int, error) {
	root, err := repoRoot()
	if err != nil {
		return 0, 0, err
	}
	srcRoot := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot))
	return applyPlanIn(srcRoot, plan)
}

// applyPlanIn 是 applyPlan 的**源根可注入**版本（★ 供测试构造夹具 ★）。
//
// ★★★ **★ 为什么必须抽出来（★ 2026-12-01 审计轮 F5 修 ★）★★★：
//
//	★ 「跳过数」的准确性**必须能被测试证伪** ★
//	★ ⇒ ★ 若 applyPlan 内部自己算 repoRoot ⇒ ★ 测试只能跑真实仓 ★
//	★ ⇒ ★ 真实仓里「行号越界」这类夹具**造不出来**（★ 会改到真文件 ★）★
//	★ ⇒ ⇒ ★ 把源根做成参数 ⇒ ★ 测试能在**临时目录**里造出越界夹具 ★
func applyPlanIn(srcRoot string, plan *Plan) (int, int, error) {
	// ★ 按文件聚合（★ 逐文件改 ⇒ ★ 避免行号漂移 ★）。
	byFile := map[string][]Edit{}
	for _, e := range plan.Edits {
		byFile[e.File] = append(byFile[e.File], e)
	}
	files := make([]string, 0, len(byFile))
	for f := range byFile {
		files = append(files, f)
	}
	sort.Strings(files)

	total := 0
	// ★ skipped ＝ 计划里有、但**没能落盘**的条数（★ 静默失败的可观测化 ★）。
	skipped := 0
	for _, f := range files {
		p := filepath.Join(srcRoot, filepath.FromSlash(f))
		raw, err := os.ReadFile(p)
		if err != nil {
			return total, skipped, err
		}
		lines := strings.Split(string(raw), "\n")
		edits := byFile[f]
		// ★ 同一行可能有多处编辑 ⇒ ★ **从后往前改**（★ 列偏移才不会失效 ★）
		// ★ 排序键：★ 替换类按区间**起点**倒序；★ 追加类按**插入点**倒序 ★
		// ★ ⇒ ★ 一律用 `Col` 倒序即可（★ 追加类的 Col ＝ 插入点 ★）
		sort.Slice(edits, func(i, j int) bool {
			if edits[i].Line != edits[j].Line {
				return edits[i].Line > edits[j].Line
			}
			return edits[i].Col > edits[j].Col
		})
		for _, e := range edits {
			li := e.Line - 1
			if li < 0 || li >= len(lines) {
				// ★★★ **★ F5 修（★ 2026-12-01 审计轮 ★）★★ ★
				//
				//	★ 这一条原来**既不落地、★ 也不计数** ⇒ ★ 若**全部**编辑都走这条路 ★
				//	★ ⇒ ★ `total == 0` **且** `skipped == 0` ⇒ ★
				//	★   ⇒ ★ 「全跳过即 exit 2」的守卫**不触发** ⇒ ★ **静默失败原样复现** ★
				skipped++
				continue
			}
			line := lines[li]
			if e.AppendAnchor {
				// ★ 追加：★ 在**指定插入点**加 ` 锚`（★ 用反引号包住 ⇒ ★ 与 R1 同形 ★）。
				if e.Col < 0 || e.Col > len(line) {
					// ★★★ **★ F5 修：★ 同上、★ 这条原来也不计数 ★**
					skipped++
					continue
				}
				lines[li] = line[:e.Col] + " `" + e.Anchor + "`" + line[e.Col:]
				total++
				continue
			}
			if e.Replace != "" {
				// ★★★ **R4 分支：★ 按 Original 校验、★ 按 Replace 替换（★ 不加反引号 ★）★★★
				if e.Col < 0 || e.Col+e.Length > len(line) {
					skipped++
					continue
				}
				if line[e.Col:e.Col+e.Length] != e.Original {
					skipped++
					continue
				}
				lines[li] = line[:e.Col] + e.Replace + line[e.Col+e.Length:]
				total++
				continue
			}
			if e.Col < 0 || e.Col+e.Length > len(line) {
				skipped++
				continue
			}
			if line[e.Col:e.Col+e.Length] != e.Anchor {
				skipped++
				continue
			}
			lines[li] = line[:e.Col] + "`" + e.Anchor + "`" + line[e.Col+e.Length:]
			total++
		}
		out := strings.Join(lines, "\n")
		if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
			return total, skipped, err
		}
	}
	return total, skipped, nil
}

// appendPos 找「追加锚」的安全插入位置（★ 必须在**注释 span 内** ★）。
//
// ★ 口径：★ 取**包含被引路径**的那个注释 span ⇒ ★ 插在它的**末尾**（★ 行注释即行尾 ★）
//
//	★ ⇒ ★ 绝不会落进代码区（★ 那会改行为 ★）
func appendPos(spans [][2]int, goFile, line string) (int, bool) {
	col := strings.Index(line, goFile)
	if col < 0 {
		// ★ 找不到被引路径 ⇒ ★ 退到第一个注释 span（★ 若无 ⇒ 放弃 ★）。
		if len(spans) == 0 {
			return 0, false
		}
		return spans[0][1], true
	}
	return spanEnd(spans, col)
}

// suffixCandidates 找「basename 后缀匹配」的候选（★ `aux.go` ⇒ `dashboard_board_aux.go` ★）。
func suffixCandidates(repo *lineanchorguard.Repo, cited string) []string {
	stem := baseStem(cited)
	var out []string
	for _, rel := range repo.GoFiles() {
		b := baseStem(filepath.Base(rel))
		if b == stem || strings.HasSuffix(b, "_"+stem) {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

// baseStem 取路径的 basename 去掉 `.go`。
func baseStem(p string) string {
	b := filepath.Base(p)
	return strings.TrimSuffix(b, ".go")
}

// hasToken 判断 token 列表里是否已有该值（★ 大小写不敏感 ★）。
func hasToken(toks []lineanchorguard.Token, v string) bool {
	for _, t := range toks {
		if strings.EqualFold(t.Value, v) {
			return true
		}
	}
	return false
}
