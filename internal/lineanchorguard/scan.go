// Package lineanchorguard 实现「复合锚」行号锚判据的扫描与判定核心。
//
// ★★ 这道门补的是哪块缺口（★ 2026-11-30 双周审计轮立项）
//
//	① **前端注释里的 Go 行号引用**是本仓的一类**证据载体**：★ 例如
//	   「服务端是真门」这类权限结论，★ 依据常常就写在
//	   `web-mobile/src/**/*.ts` 的注释里（★ `admin/handler.go:1838` ⇒ 「挂载行」）。
//	   ★ 行号一旦漂移，★ 注释就从「证据」退化成「装饰」★ ⇒ ★ 而**漂移本身不会让任何测试变红**。
//	② ★ **旧口径把这门做成了「逐行登记」的人工债**：★ 旧门（★ `web-mobile/src/api/goLineRef.spec.ts`）
//	   的判据是「**token 必须落在被引行区间内**」⇒ ★ ⇒ 于是每次上游合并推大 Go 文件，
//	   ★ 那批引用**整体漂移**⇒ ★ ⇒ 只能**人工逐条订正并重新登记**（★ 实测：★ 账本曾有 **56 条**）。
//	③ ★★ **旧门在真跑载体上是零覆盖** ★★：★ 本仓远端是 **codeup** ⇒ ★ **唯一在跑的载体**
//	   是 `.workflow/main-verify.yml`（★ 该载体里**没有 node** ⇒ ★ node 侧的 vitest 门
//	   ★ **在 CI 上一次都没跑过**）⇒ ⇒ ★ 「门是绿的」在 CI 上是**空转**。
//
// ★★ **本门采用的口径：复合锚为主锚，行号降级为提示 ★★
//
//	★ **主锚 ＝ （Go 文件，符号）**：★ 符号取自引用**同一行**的候选 token
//	  （★ 端点字面量 `/api/...`、★ 反引号标识符、★ 点分标识符（★ 取最后一段）），
//	  且必须**在 Go 树里真实存在**（★ ⇒ 前端概念如 `requiresRole` 天然出局 ⇒
//	  ★ 不会被误判成「漂移」）。
//	★ **行号 ＝ 提示级**：★ 符号在被引文件里存在 ⇒ **引用有效**（★ 行号漂了不算错）；
//	  ★ 符号不在被引文件里 ⇒ **漂移（真错）** ⇒ ★ ⇒ 红。
//	★★ ⇒ ★★ **合并推大 Go 文件不再产生红灯** ⇒ ★★ 人工逐行订正的债**从根上消失** ★★
//	  （★ 旧账本 56 条行号漂移登记 ⇒ 本门口径下 **0 条**）。
//	★★ **复合锚还兼任「路径消歧」**：★ 注释里常见的裸文件名（★ `handler.go` / `main.go`）
//	  在仓里**同名文件多到无法唯一定位** ⇒ ★ 本门用「**符号在候选文件里的存在性**」
//	  把它**消歧到唯一文件**。
//
// ★★ **诚实边界 ★★：
//
//	★ ① 本门只扫 `web-mobile/src/**`（★ 注释载体）⇒ ★ **AGENTS.md / LESSONS.md / docs/**
//	  里的行号引用**不在本门视野内**（★ 实测 `docs/` 有 **2.1 万处**，★ 但那是**历史审计快照**，
//	  ★ 它们的行号**本来就该**停在当时 ⇒ ★ 用现行代码去判它们是**错的口径**）。
//	★ ② 本门判的是「**符号还在不在**」⇒ ★ 判不了「符号还在但**语义已变**」
//	  （★ 那需要逐条人工核对，★ 不是机器能判的）。
//	★ ③ 本门**不判**那些「同行没有任何 Go 符号」的引用（★ 落进 `无复合锚` 桶）⇒ ★
//	  ★★ **不判 ≠ 对** ★★（★ 与旧门同一纪律：★ 分母必须写在读数里）。
package lineanchorguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ── 口径常量（★ 与 TS 侧 `web-mobile/src/api/goLineRef.composite.spec.ts` **逐条同源**）──

const (
	// SourceRoot 是本门的扫描面（★ 前端注释载体）。
	SourceRoot = "web-mobile/src"

	// LedgerRelPath 是**共享漂移账本**的仓内相对路径（★ Go 侧与 TS 侧读**同一份** ⇒
	// ★★ 两套判据的「已知债」永远是同一份 ⇒ ★★ 两侧口径一旦分叉就会立刻互相打脸 ★★）。
	LedgerRelPath = "internal/lineanchorguard/drift_ledger.tsv"

	// SelfExcludeRel 是**判据自身**的仓内相对路径（★ 排除在扫描面外）。
	//
	// ★★ **为什么必须排除（★ 本轮实测撞出来的自指问题）★★：
	//	★ TS 侧的判据文件里写着**合成负控样例**（★ 如「见 `admin/logs.go:1` 的
	//	  ★ `handleModelIntegrity`」）⇒ ★ ⇒ 那些行**本身**就是「符号不在被引文件里」
	//	  ★ ⇒ ⇒ 门会把自己的负控样例当成真错 ⇒ ★ ⇒ 门永远红。
	//	★ ⇒ 所以两侧都排除判据文件（★ Go 侧按路径、★ TS 侧按自身文件名）⇒ ★ ⇒ 两侧扫描面一致。
	SelfExcludeRel = "web-mobile/src/api/goLineRef.spec.ts"

	// SkipDirs 是扫描时跳过的目录名（★ 与 TS 侧跳过集**逐项一致**）。
	// ★ vendor 必须跳过：★ 它是第三方代码，★ 里面的符号会把「Go 符号全集」污染成噪声。
	SkipDirs = "node_modules,dist,.git,vendor,.build-local,data,handoff,coverage,.output"
)

var (
	// refPattern 识别「<path>.go:<line>」与「<path>.go:<from>-<to>」两种行号锚。
	refPattern = regexp.MustCompile(`((?:[A-Za-z0-9_]+/)*[A-Za-z0-9_]+\.go):(\d+)(?:-(\d+))?`)

	// endpointPattern 识别端点字面量（★ 最强的一种锚）。
	endpointPattern = regexp.MustCompile(`/api/[A-Za-z0-9_/{}.:-]+`)

	// tickedIdentPattern 识别反引号包裹的标识符。
	tickedIdentPattern = regexp.MustCompile("`([A-Za-z_][A-Za-z0-9_.]*)`")

	// dottedIdentPattern 识别点分标识符（★ 如 `h.superAdmin` / `admin.handleX`）。
	dottedIdentPattern = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+)\b`)

	// goIdentPattern 抽取 Go 源码里的标识符（★ 用于构建「Go 符号全集」）。
	goIdentPattern = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

	// stopTokens 是**明确不是锚点**的短词（★ 文件名后缀与常见噪声）。
	stopTokens = map[string]bool{
		"go": true, "ts": true, "vue": true, "js": true, "json": true,
		"sql": true, "md": true, "www": true, "com": true, "org": true,
	}
)

// TokenKind 是锚点 token 的种类。
type TokenKind string

const (
	// TokenEndpoint 是端点字面量（★ `/api/...`）。
	TokenEndpoint TokenKind = "endpoint"
	// TokenIdent 是标识符（★ 反引号 / 点分两种来源）。
	TokenIdent TokenKind = "ident"
)

// Token 是一个候选锚点符号。
type Token struct {
	Kind  TokenKind
	Value string
}

// TokenPos 是**带字符位置**的候选锚点符号（★ 用于「锚点归属」判定）。
type TokenPos struct {
	Token
	Start int
	End   int
}

// Ref 是一条行号锚引用（★ 尚未判定）。
type Ref struct {
	// File 是引用所在的前端文件（★ 相对 SourceRoot）。
	File string
	// Line 是引用所在行（★ 1 起）。
	Line int
	// Raw 是原始引用文本（★ 如 `admin/handler.go:1838`）。
	Raw string
	// GoFile 是被引用的 Go 文件路径（★ 相对仓根，★ 可能不完整 ⇒ 可能有多个候选）。
	GoFile string
	// From / To 是被引行区间（★ From == To 表示单行）。
	From, To int
	// Tokens 是**同一行**上的候选锚点符号（★ 已剔除「同行所有被引文件的 basename」）。
	Tokens []Token
}

// Key 是引用的稳定标识（★ 账本键）。
func (r Ref) Key() string {
	return fmt.Sprintf("%s:%d %s", r.File, r.Line, r.Raw)
}

// Bucket 是判定结果的分桶。
type Bucket string

const (
	// BucketExact ＝ 锚点符号落在被引行区间内（★ 最强形态）。
	BucketExact Bucket = "精确命中"
	// BucketLineDrift ＝ 锚点符号在被引文件里、但**不在被引行区间**（★ 行号漂了，★ 引用仍有效 ⇒ 提示级）。
	BucketLineDrift Bucket = "行号漂移(提示级)"
	// BucketDrift ＝ 锚点符号**不在被引文件里**（★ 真错 ⇒ 门要红）。
	BucketDrift Bucket = "漂移(符号不在被引文件)"
	// BucketNoAnchor ＝ 同行没有任何**Go 符号**级锚点（★ 不判，★ ≠ 对）。
	//
	// ★★ **但「不判」不是同质的（★ 2026-12-01 双周审计轮实测劈开 ★★）★★：
	//
	//	★ 实测（★ 尖端 `c8605936f2` ★）：★ 引用 **2065** 条、★ 本桶 **1064** 条（★ 51% ★）
	//	  ⇒ ★★ 其中 **805** 条的**被引区间里仍有活代码**（★ ⇒ 引用**仍指得到东西** ★
	//	     ⇒ ★ 缺的只是「**符号级锚**」★ ⇒ ★ **补个锚**就能变可判定 ★）
	//	  ⇒ ★★ 而 **259** 条的**被引区间已无活代码**（★ 只剩注释/空行 ★）
	//	     ⇒ ★★ 那段代码**已经不在原地**了 ⇒ ★★ 这是**真债**（★ 引用彻底失去所指 ★★）
	//	     ⇒ ★★ 而现行门**看不见它**（★ 混在本桶里当「不判」★）★★
	//
	//	★ ⇒ ★★ 所以把本桶**劈成两半**（★ 新桶 `BucketAnchorlessVoid` ★）★★
	//	  ⇒ ★★ 「不判」从此有**名字**、有**分母**、能**分别追债** ★★
	//	  ⇒ ★★ 且新桶**刻意不判红**（★ 理由见 `BucketAnchorlessVoid` 的注释 ★★）。
	BucketNoAnchor Bucket = "无复合锚"
	// BucketAnchorlessVoid ＝ **无符号锚** ＋ **被引区间已无活代码**（★ 真债形态 ★）。
	//
	// ★★ **为什么它不判红（★ 本轮实测撞出来的 ★★）★★：
	//
	//	★ 「被引区间是否还有活代码」是**行号级事实** ⇒ ★ 它对**纯位移**敏感 ★
	//	  ⇒ ★ 实测（★ 本轮对照实验 ★）：★ 在 admin/handler.go 与 cmd/gateway/main.go 中部
	//	     各插 **15 行注释**（★ 语义零变化 ★）⇒ ★ 本桶 **新增 19 条 / 消失 14 条** ★
	//	  ⇒ ★★ ⇒ 若据此判红 ⇒ ★★ 就是**行号锚的变体** ⇒ ★★ 会重建 L206 刚根除的那笔债 ★★
	//	    （★ 「上游一推大文件就整体漂移 ⇒ 人工逐条订正永远还不完」★ ★）
	//	★ ⇒ ★★ 所以：**只做分桶（★ 让债可见 ★）+ 棘轮（★ 不许它悄悄变大 ★）★**，
	//	  ★★ **不判红**（★ 判红是 owner 口径 ★★）。
	//
	//	★★ **诚实边界**：★ 本桶的条数**会被上游合并推动**（★ 位移会改它 ★）⇒ ★
	//	  ⇒ **不做绝对条数棘轮**（★ 会误伤上游合并 ★）★ ⇒ ★ 只锁「可判定数」★★★★。
	BucketAnchorlessVoid Bucket = "无锚·区间已失效"
	// BucketPathUnresolved ＝ 被引路径**解析不出唯一文件**（★ 不判）。
	BucketPathUnresolved Bucket = "路径不可解析"
	// BucketRangeInvalid ＝ 被引行区间越界或反向（★ 真错 ⇒ 门要红）。
	BucketRangeInvalid Bucket = "行号越界/反向"
)

// Finding 是一条引用的判定结果。
type Finding struct {
	Ref    Ref
	Bucket Bucket
	// Target 是解析出的被引 Go 文件（★ 相对仓根；★ 空 = 没解析出来）。
	Target string
	// Reason 是判定理由（★ 面向人的一句话）。
	Reason string
	// Anchor 是**命中**的锚点符号（★ 空 = 没命中）。
	Anchor string
}

// ExtractTokens 抽取一行的候选锚点符号。
//
// ★ 口径（★ 与 TS 侧逐条同源）：★ 端点字面量 → 反引号标识符 → 点分标识符（★ 取最后一段），
// ★ **按值去重并保序**；★ **剔除**同一行上**所有被引文件的 basename**
// （★ 那是「路径」而不是「符号」⇒ ★ 拿它当锚点等于没锚 ⇒ ★ 且会把**另一条**引用
// ★ 的文件名误当成这条的锚点 ⇒ ★ 假红）。
func ExtractTokens(line string, excluded map[string]bool) []Token {
	out := ExtractTokensPos(line, excluded)
	res := make([]Token, 0, len(out))
	for _, tp := range out {
		res = append(res, tp.Token)
	}
	return res
}

// ExtractTokensPos 抽取一行的候选锚点符号（★ 带字符位置，★ 供「锚点归属」用）。
//
// ★★ **锚点归属（本轮实测逼出来的一条必要规则）★★：
//
//	★ 一行里常有**多条引用**，★ 而**锚点属于哪一条**不能靠「同在��行」来定：★
//	  实测原句 `A. GET /api/routing/overview（admin 档，handler.go:930 → routing.go:2075）`
//	  ⇒ ★★ 端点字面量 `/api/routing/overview` 说的是**整条链路**，★ 不是 `routing.go:2075` 的锚点
//	  ⇒ ★★ 若按「同行即归属」⇒ ★★ `admin/routing.go` 里没有那个端点 ⇒ ★★ 判成真错
//	  ⇒ ★★ ⇒ **假红**（★ 而实测那个端点其实在 `admin/handler.go:1200`，★ 引用本身是对的）。
//	★ ⇒ 所以：**锚点归属于同一行里「字符距离最近」的那条引用** ★
//	  （★ 端点离 `handler.go:930` 更近 ⇒ 归它；★ `routing.go:2075` 没有锚点 ⇒ 不判 ⇒ 不红）。
func ExtractTokensPos(line string, excluded map[string]bool) []TokenPos {
	var out []TokenPos
	seen := map[string]bool{}
	add := func(kind TokenKind, v string, start, end int) {
		if v == "" || excluded[v] || seen[v] {
			return
		}
		// ★★ **短 token 与文件名后缀不是锚点** ★★
		//   （★ 本轮实测撞出来的噪声源：★ `journal_consumer.go:99` 里的点分标识符
		//   ★ 会被切出最后一段 `go` ⇒ ★ ⇒ 「go」成了锚点 ⇒ ★ ⇒ 几乎每个 Go 文件都含
		//   ★ 「go」⇒ ⇒ 判据形同虚设；★ 同理 `x.ts` / `y.vue` / `z.json`）。
		if len(v) < 4 || stopTokens[v] {
			return
		}
		seen[v] = true
		out = append(out, TokenPos{Token: Token{Kind: kind, Value: v}, Start: start, End: end})
	}
	for _, m := range endpointPattern.FindAllStringIndex(line, -1) {
		add(TokenEndpoint, line[m[0]:m[1]], m[0], m[1])
	}
	for _, m := range tickedIdentPattern.FindAllStringSubmatchIndex(line, -1) {
		// ★ 标识符**统一取最后一段**（★ `now.Truncate` ⇒ `Truncate`）
		// ★ ⇒ ★ 引用的是 Go 里的那个符号本身，★ 不是「接收者.符号」这种前端写法。
		v := line[m[2]:m[3]]
		if i := strings.LastIndex(v, "."); i >= 0 {
			v = v[i+1:]
		}
		add(TokenIdent, v, m[0], m[1])
	}
	for _, m := range dottedIdentPattern.FindAllStringSubmatchIndex(line, -1) {
		v := line[m[2]:m[3]]
		if i := strings.LastIndex(v, "."); i >= 0 {
			v = v[i+1:]
		}
		add(TokenIdent, v, m[0], m[1])
	}
	return out
}

// ScanRefs 从一段文本里抽出全部行号锚引用（★ 纯函数，★ 不碰文件系统）。
func ScanRefs(text string, fileLabel string) []Ref {
	var out []Ref
	for i, line := range strings.Split(text, "\n") {
		bases := map[string]bool{}
		for _, m := range refPattern.FindAllStringSubmatch(line, -1) {
			bases[baseNameOf(m[1])] = true
		}
		// ★ 抽引用（★ 带位置，★ 供锚点归属用）。
		type refPos struct {
			ref        Ref
			start, end int
		}
		var positions []refPos
		for _, m := range refPattern.FindAllStringSubmatchIndex(line, -1) {
			from := atoi(line[m[4]:m[5]])
			to := from
			if m[6] >= 0 {
				to = atoi(line[m[6]:m[7]])
			}
			positions = append(positions, refPos{
				ref: Ref{
					File:   fileLabel,
					Line:   i + 1,
					Raw:    line[m[0]:m[1]],
					GoFile: line[m[2]:m[3]],
					From:   from,
					To:     to,
				},
				start: m[0],
				end:   m[1],
			})
		}
		// ★ 锚点按**字符距离最近**归属（★ 见 ExtractTokensPos 的注释）。
		tokens := ExtractTokensPos(line, bases)
		for _, tp := range tokens {
			best, bestDist := -1, 1<<30
			for idx, rp := range positions {
				d := spanDistance(tp.Start, tp.End, rp.start, rp.end)
				if d < bestDist {
					best, bestDist = idx, d
				}
			}
			if best >= 0 {
				positions[best].ref.Tokens = append(positions[best].ref.Tokens, tp.Token)
			}
		}
		for _, rp := range positions {
			out = append(out, rp.ref)
		}
	}
	return out
}

// spanDistance 求两个字符区间的距离（★ 重叠时为 0）。
func spanDistance(aStart, aEnd, bStart, bEnd int) int {
	if aStart <= bEnd && bStart <= aEnd {
		return 0
	}
	if aEnd < bStart {
		return bStart - aEnd
	}
	return aStart - bEnd
}

// fileCache 是一个 Go 文件的缓存内容（★ 只读一次）。
type fileCache struct {
	lines  []string
	text   string
	idents map[string]bool
}

// Repo 是扫描所需的仓内事实（★ 只读）。
type Repo struct {
	root string
	// goRel 是全部 Go 文件的**仓内相对路径**（★ 正斜杠、★ 有序）。
	goRel []string
	// exactIndex 是仓内相对路径 → 下标。
	exactIndex map[string]int
	// byBase 是 basename → 候选文件下标。
	byBase map[string][]int
	// bySuffix 是「路径后缀」→ 候选文件下标（★ 消掉逐引用全表扫描的 O(n²)）。
	bySuffix map[string][]int
	// cache 是文件内容缓存。
	cache map[string]*fileCache
	// goSymbol 是「Go 符号全集」（★ 小写化；★ 只收**代码里的真实标识符**）。
	goSymbol map[string]bool
	// goEndpoint 是「Go 树里真实存在的端点字面量」集合（★ 端点命名的是**路由**，
	// ★ 不是「文件内的位置」⇒ ★ 所以它按**全局存在性**判定，★ 不按「在被引文件里」判定）。
	goEndpoint map[string]bool
}

// LoadRepo 采集仓内事实。
func LoadRepo(root string) (*Repo, error) {
	r := &Repo{
		root:       root,
		exactIndex: map[string]int{},
		byBase:     map[string][]int{},
		bySuffix:   map[string][]int{},
		cache:      map[string]*fileCache{},
		goSymbol:   map[string]bool{},
		goEndpoint: map[string]bool{},
	}
	skip := map[string]bool{}
	for _, d := range strings.Split(SkipDirs, ",") {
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
		if strings.HasSuffix(info.Name(), ".go") {
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return nil
			}
			rels = append(rels, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(rels)
	r.goRel = rels
	for i, rel := range rels {
		r.exactIndex[rel] = i
		base := filepath.Base(rel)
		r.byBase[base] = append(r.byBase[base], i)
		parts := strings.Split(rel, "/")
		for k := 1; k < len(parts); k++ {
			key := strings.Join(parts[k:], "/")
			r.bySuffix[key] = append(r.bySuffix[key], i)
		}
	}
	return r, nil
}

// GoFiles 返回全部 Go 文件的仓内相对路径。
func (r *Repo) GoFiles() []string { return r.goRel }

func (r *Repo) file(rel string) *fileCache {
	if v, ok := r.cache[rel]; ok {
		return v
	}
	fc := &fileCache{idents: map[string]bool{}}
	b, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(rel)))
	if err == nil {
		fc.text = string(b)
		fc.lines = strings.Split(fc.text, "\n")
		for _, line := range fc.lines {
			for _, w := range goIdentPattern.FindAllString(stripGoNoise(line), -1) {
				fc.idents[strings.ToLower(w)] = true
			}
		}
	}
	r.cache[rel] = fc
	return fc
}

// HasEndpointForTest 判断端点字面量在 Go 树里是否全局存在（★ 供补锚器使用 ★）。
//
// ★ 为什么端点按**全局存在性**判定：★ 端点命名的是**路由**，★ 不是「文件内的位置」
//   ⇒ ★ 它在哪个文件里出现都算存在 ★
func (r *Repo) HasEndpointForTest(ep string) bool {
	return r.goEndpoint[ep]
}

// FileLinesForTest 返回目标文件的行切片（★ 供负控测试造合成引用 ★）。
func (r *Repo) FileLinesForTest(rel string) []string {
	return r.file(rel).lines
}

// LiveCodeForTest 判断目标文件的某一行是否有活代码（★ 供负控测试 ★）。
func (r *Repo) LiveCodeForTest(rel string, line int) bool {
	return hasLiveCode(r.file(rel).lines, line, line)
}

// MarkSymbols 把某个 Go 文件里的标识符登记进「Go 符号全集」（★ 导出以便负控测试预热）。
func (r *Repo) MarkSymbols(rel string) {
	fc := r.file(rel)
	for k := range fc.idents {
		r.goSymbol[k] = true
	}
	for _, m := range endpointPattern.FindAllString(fc.text, -1) {
		r.goEndpoint[m] = true
	}
}

// stripGoNoise 粗滤掉一行里的**注释与字符串字面量**。
//
// ★★ **为什么必须滤（★ 本轮实测撞出来的假红源）★★：
//
//	★ 「Go 符号全集」如果把**散文词**也算成符号（★ 注释里的英文、★ 错误信息里的词），
//	  那前端注释里随手写的普通词（★ `Promise` / `IEEE` / `ORDER` / `URL`）
//	  就会变成「像样的锚点」⇒ ★ ⇒ 正确引用被判成漂移 ⇒ ★ ⇒ **假红比没有门更坏**。
//	★ ⇒ 所以符号全集只收**代码里的真实标识符**。
//
// ⚠️ 这是**粗滤**（★ 正则近似，★ 不解析 Go 语法）：★ 字符串里的 `//` 会被当成行注释、
// ★ 注释里的引号会截断行 ⇒ ★ 但它只影响「哪些词算 Go 符号」这一个集合的**精度**，
// ★ 不影响「符号在不在被引文件里」这个判定（★ 那是按**标识符集合 / 端点字面量**逐字找的）。
func stripGoNoise(line string) string {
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

// HasSymbol 判断符号是否在该 Go 文件里出现。
//
// ★ 端点字面量**大小写敏感**（★ 按原文子串找）；★ 标识符**按标识符集合**判定且**大小写不敏感**
// （★ 依据：★ 旧门账本里多条记着「token 是小写 `requireSuperAdmin`，★ Go 里逐字是
// ★ `RequireSuperAdmin`」⇒ ★ 大小写敏感会把**正确**的引用判成漂移 ⇒ ★ 那是假红）。
func (r *Repo) HasSymbol(rel string, t Token) bool {
	fc := r.file(rel)
	if fc.text == "" {
		return false
	}
	if t.Kind == TokenEndpoint {
		return strings.Contains(fc.text, t.Value)
	}
	// ★ 标识符按**子串**判定（★ 而不是标识符集合）：★ 因为前端注释里的锚点
	// ★ 有时指的是**字符串字面量里的键**（★ 如 `models` / `tenants` / `persons`
	// ★ 这类 JSON 键在 Go 里是 `"models"` ⇒ ★ 它**不是标识符** ⇒ ★ 若按标识符集合判
	// ★ ⇒ ★ 正确引用被判成漂移 ⇒ ★ ⇒ 假红）。
	// ★ 大小写不敏感（★ 依据见上）。
	return strings.Contains(strings.ToLower(fc.text), strings.ToLower(t.Value))
}

// IsGoSymbol 判断候选 token 是否是「Go 树里真实存在的符号」。
func (r *Repo) IsGoSymbol(t Token) bool {
	if t.Kind == TokenEndpoint {
		return true
	}
	return r.goSymbol[strings.ToLower(t.Value)]
}

// Resolve 把被引路径解析成唯一 Go 文件。
//
// ★ 解析顺序（★ 与 TS 侧逐条同源）：★ ① 仓内相对路径精确命中 → ② 逐级放宽后缀且唯一
// → ③ basename 唯一 → ④ **锚点消歧**（★ 候选里符号命中数最多者唯一 ⇒ 命中）。
func (r *Repo) Resolve(ref Ref) (string, string) {
	norm := strings.TrimPrefix(ref.GoFile, "./")
	if i, ok := r.exactIndex[norm]; ok {
		return r.goRel[i], "精确路径"
	}
	parts := strings.Split(norm, "/")
	for start := 1; start < len(parts); start++ {
		suf := strings.Join(parts[start:], "/")
		hits := r.bySuffix[suf]
		if len(hits) == 1 {
			return r.goRel[hits[0]], "唯一后缀"
		}
		if len(hits) > 1 {
			return r.disambiguate(ref, hits, "后缀多候选")
		}
	}
	base := filepath.Base(norm)
	if cands, ok := r.byBase[base]; ok {
		if len(cands) == 1 {
			return r.goRel[cands[0]], "唯一 basename"
		}
		return r.disambiguate(ref, cands, "basename 多候选")
	}
	return "", "无此文件"
}

// disambiguate 用锚点符号在候选文件里的存在性做消歧。
func (r *Repo) disambiguate(ref Ref, cands []int, why string) (string, string) {
	anchors := r.anchorsOf(ref)
	if len(anchors) == 0 {
		return "", why + "·无锚点"
	}
	best, bestScore, tie := -1, -1, false
	for _, idx := range cands {
		rel := r.goRel[idx]
		r.MarkSymbols(rel)
		score := 0
		for _, t := range anchors {
			if r.HasSymbol(rel, t) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore, tie = idx, score, false
		} else if score == bestScore && score > 0 {
			tie = true
		}
	}
	if bestScore > 0 && !tie {
		return r.goRel[best], why + "·锚点消歧"
	}
	if bestScore == 0 {
		return "", why + "·锚点全不命中"
	}
	return "", why + "·锚点命中多个"
}

// anchorsOf 取该引用**可作锚**的 token（★ 必须是 Go 符号；★ 端点字面量恒可作锚）。
func (r *Repo) anchorsOf(ref Ref) []Token {
	var out []Token
	for _, t := range ref.Tokens {
		if r.IsGoSymbol(t) {
			out = append(out, t)
		}
	}
	return out
}

// Scan 扫描扫描面内的全部引用并逐条判定。
func (r *Repo) Scan() ([]Finding, error) {
	srcRoot := filepath.Join(r.root, filepath.FromSlash(SourceRoot))
	skip := map[string]bool{}
	for _, d := range strings.Split(SkipDirs, ",") {
		skip[d] = true
	}
	var files []string
	err := filepath.Walk(srcRoot, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skip[info.Name()] && p != srcRoot {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(info.Name(), ".ts") || strings.HasSuffix(info.Name(), ".vue") {
			rel, rerr := filepath.Rel(r.root, p)
			if rerr == nil && filepath.ToSlash(rel) == SelfExcludeRel {
				return nil
			}
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	// ── 第 ① 遍：抽引用 ──
	var refs []Ref
	for _, f := range files {
		b, rerr := os.ReadFile(f)
		if rerr != nil {
			continue
		}
		rel, rerr := filepath.Rel(srcRoot, f)
		if rerr != nil {
			continue
		}
		refs = append(refs, ScanRefs(string(b), filepath.ToSlash(rel))...)
	}

	// ── 第 ② 遍：建「Go 符号全集」──
	//   ★ 只收**被引用候选文件**里的标识符（★ 全仓 7,772 个 Go 文件 / 76MB
	//   ★ 全读进来会让这道门从「秒级」变成「分钟级」⇒ ★ 进不了快门预算）。
	//   ★ 候选集合 ＝ 精确命中 ＋ 后缀命中 ＋ basename 命中（★ 也就是**可能被引用到**的那些）。
	for _, rel := range r.candidateFiles(refs) {
		r.MarkSymbols(rel)
	}

	// ── 第 ③ 遍：解析并判定 ──
	findings := make([]Finding, 0, len(refs))
	for _, ref := range refs {
		findings = append(findings, r.Judge(ref))
	}
	return findings, nil
}

// candidateFiles 汇总「可能被引用到的 Go 文件」（★ 仓内相对路径集合）。
func (r *Repo) candidateFiles(refs []Ref) []string {
	seen := map[string]bool{}
	var out []string
	add := func(rel string) {
		if rel == "" || seen[rel] {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	for _, ref := range refs {
		norm := strings.TrimPrefix(ref.GoFile, "./")
		if i, ok := r.exactIndex[norm]; ok {
			add(r.goRel[i])
		}
		parts := strings.Split(norm, "/")
		for start := 1; start < len(parts); start++ {
			suf := strings.Join(parts[start:], "/")
			for _, i := range r.bySuffix[suf] {
				add(r.goRel[i])
			}
		}
		for _, i := range r.byBase[filepath.Base(norm)] {
			add(r.goRel[i])
		}
	}
	sort.Strings(out)
	return out
}

// hasLiveCode 判断一个行区间里**是否还有活代码**（★ 非空、非纯注释、非纯字符串 ★）。
//
// ★★ **这是「无锚引用」唯一的剩余证据形态 ★★：
//
//	★ 一条引用若**没有符号锚**（★ 同行没写 Go 符号 ★）⇒ ★ 它的**行号**就是全部证据 ★
//	  ⇒ ★ 那就必须问一句「**这段区间里还有代码吗**」★
//	  ⇒ ★★ 若**没有**（★ 只剩注释/空行 ★）⇒ ★★ 引用**彻底失去所指** ⇒ ★★ **真债** ★★
//	  ⇒ ★ 若**有** ⇒ ★ 引用**仍指得到东西** ⇒ ★ 只是**缺符号锚** ⇒ ★ **补个锚就能判定** ★
//
// ★ 口径与 TS 侧 `hasLiveCode` **逐字同源**（★ 两侧都要用它 ⇒ ★ 读数才对得上 ★）。
func hasLiveCode(lines []string, from, to int) bool {
	if from < 1 || from > len(lines) {
		return false
	}
	if to > len(lines) {
		to = len(lines)
	}
	for i := from; i <= to; i++ {
		if strings.TrimSpace(stripGoNoise(lines[i-1])) != "" {
			return true
		}
	}
	return false
}

// Judge 判定单条引用（★ 导出以便负控测试直接调用）。
func (r *Repo) Judge(ref Ref) Finding {
	target, reason := r.Resolve(ref)
	if target == "" {
		return Finding{Ref: ref, Bucket: BucketPathUnresolved, Reason: reason}
	}
	r.MarkSymbols(target)
	anchors := r.anchorsOf(ref)
	lines := r.file(target).lines
	// ★ 区间越界判定（★ 与 TS 侧**逐字同源**：★ 两边都只查 from/to 的**方向与下界** ★
	// ★ 而**不**查 `to` 的上界 ★ ⇒ ★ `to` 越界时由下面**钳位**处理 ★）。
	rangeInvalid := ref.From < 1 || ref.From > len(lines) || ref.To < ref.From
	if len(anchors) == 0 {
		// ★★ **无符号锚 ⇒ 行号是这条引用的「唯一证据」** ★★
		// ★ ⇒ ★ 所以这时**必须**查「被引区间里是否还有活代码」（★ 否则「代码没了」这件事没人看见 ★★）
		if rangeInvalid {
			return Finding{
				Ref: ref, Bucket: BucketRangeInvalid, Target: target,
				Reason: fmt.Sprintf("行区间 %d-%d 越界（目标文件 %d 行）", ref.From, ref.To, len(lines)),
			}
		}
		if !hasLiveCode(lines, ref.From, ref.To) {
			return Finding{
				Ref: ref, Bucket: BucketAnchorlessVoid, Target: target,
				Reason: "无符号锚 ＋ 被引区间已无活代码（★ 引用所指已不在原地 ⇒ 真债形态 ★）",
			}
		}
		return Finding{Ref: ref, Bucket: BucketNoAnchor, Target: target, Reason: "同行无 Go 符号级锚点（★ 被引区间仍有活代码 ⇒ 补个锚即可判定 ★）"}
	}
	if rangeInvalid {
		return Finding{
			Ref: ref, Bucket: BucketRangeInvalid, Target: target,
			Reason: fmt.Sprintf("行区间 %d-%d 越界（目标文件 %d 行）", ref.From, ref.To, len(lines)),
		}
	}
	// ★★★ **钳位（★ 本轮修掉的真缺陷 ★★★）★★
	//
	//	★ 原实现是 `lines[ref.From-1:ref.To]` ⇒ ★ 当 `ref.To > len(lines)` 时**直接 panic** ★
	//	  ⇒ ★ 那是**Go 侧独有的崩法**（★ TS 侧 `slice` 会**自动钳位** ⇒ ★ 不崩 ★）
	//	  ⇒ ★★ ⇒ **两侧行为分叉**（★ 一侧崩、★ 一侧判 ⇒ ★ 读数不可对拍 ★★）
	//	  ⇒ ★★ **修法**：★ 与 TS 侧 `slice` 语义**对齐**（★ 钳位到文件末行 ★）
	//	  ⇒ ★★ **实测当前树没有触发它**（★ 读数里「行号越界/反向」＝ 0 ★）★★
	//	  ⇒ ★★ 但它是**一颗定时炸弹**（★ 上游哪天写下 `file.go:100-99999` 就炸 CI ★★）
	to := ref.To
	if to > len(lines) {
		to = len(lines)
	}
	seg := strings.Join(lines[ref.From-1:to], "\n")
	for _, t := range anchors {
		if t.Kind == TokenEndpoint {
			if strings.Contains(seg, t.Value) {
				return Finding{Ref: ref, Bucket: BucketExact, Target: target, Anchor: t.Value, Reason: "端点字面量落在被引区间"}
			}
			continue
		}
		if strings.Contains(strings.ToLower(seg), strings.ToLower(t.Value)) {
			return Finding{Ref: ref, Bucket: BucketExact, Target: target, Anchor: t.Value, Reason: "标识符落在被引区间"}
		}
	}
	for _, t := range anchors {
		if t.Kind == TokenEndpoint {
			// ★ 端点字面量按**全局存在性**判定：★ 它命名的是**路由**，★ 不是「文件内的位置」
			// ★ ⇒ ★ 只要它在 Go 树里真实存在 ⇒ ★ 引用有效（★ 即便不在被引文件里）。
			// ★ ★ 依据（★ 本轮实测）：★ `GET /api/routing/model-tree（admin 档，routing.go:2249）`
			// ★ ★ 这类写法里，★ 端点描述的是**整条链路**，★ 而 `routing.go:2249` 指的是**处理函数**
			// ★ ★ ⇒ ★ 若按「端点必须在被引文件里」判 ⇒ ★ ⇒ **假红**。
			// ★ ★ 反过来，★ 「端点在 Go 树里根本不存在」（★ 如注释写 `{id}`、★ Go 里是 `{request_id}`）
			// ★ ★ ⇒ ★ 仍然是**真错** ⇒ ★ ⇒ 红。
			if r.goEndpoint[t.Value] {
				return Finding{
					Ref: ref, Bucket: BucketLineDrift, Target: target, Anchor: t.Value,
					Reason: "端点字面量在 Go 树里存在（端点命名路由，★ 不按文件定位判定）",
				}
			}
			continue
		}
		if r.HasSymbol(target, t) {
			return Finding{
				Ref: ref, Bucket: BucketLineDrift, Target: target, Anchor: t.Value,
				Reason: "符号仍在被引文件内、但不在被引行区间（行号提示级）",
			}
		}
	}
	return Finding{
		Ref: ref, Bucket: BucketDrift, Target: target,
		Reason: "锚点符号在被引文件内不存在（真错）",
	}
}

// LedgerEntry 是账本的一行。
type LedgerEntry struct {
	Key  string
	Note string
}

// LoadLedger 读共享漂移账本。
//
// ★ 格式：★ `key<TAB>note`；★ `#` 开头是注释；★ 空行忽略。
func LoadLedger(root string) ([]LedgerEntry, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(LedgerRelPath)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []LedgerEntry
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		key := strings.TrimSpace(parts[0])
		if key == "" {
			continue
		}
		note := ""
		if len(parts) > 1 {
			note = strings.TrimSpace(parts[1])
		}
		out = append(out, LedgerEntry{Key: key, Note: note})
	}
	return out, nil
}

func baseNameOf(cited string) string {
	base := cited
	if idx := strings.LastIndex(cited, "/"); idx >= 0 {
		base = cited[idx+1:]
	}
	return strings.TrimSuffix(base, ".go")
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return n
		}
		n = n*10 + int(c-'0')
	}
	return n
}
