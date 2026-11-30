// Package frontendcacheguard 实现「前端模块级缓存必须有界」判据的扫描与判定核心。
//
// ★★ 这道门补的是哪块缺口（★ 2026-12-01 架构降熵轮立项）★★
//
//	★ 前端（`web/` 桌面端 ＋ `web-mobile/` 移动端）有若干**模块级** Map 缓存
//	  （★ 即 `const x = new Map(...)` 写在模块顶层 ⇒ **跨组件、跨路由存活** ★）。
//	★★ 其中**三处**同时缺「时间上界」与「空间上界」★★：
//	  ① `web/src/composables/useTurnTitleSummary.ts` —— **两者皆无**：
//	     每个打开过的会话永久驻留一份最多 200 条的标题/摘要 ⇒ 会话数增长 ⇒
//	     内存单调增长，直到整页刷新。
//	  ② `web/src/composables/useRequestDetailLoader.ts` —— **有 TTL 但无容量上限**：
//	     TTL 是**惰性**的（★ 只在再次访问同一 requestId 时才清除）⇒
//	     从未被再次访问的 requestId 永久驻留；requestId 是高基数 key。
//	  ③ `web/src/api-autoroute.ts` 的 `_relayApiKeyCache` —— **两者皆无**：
//	     key 里内嵌 bearer ⇒ **每次 token 轮换都产生一个全新 key** ⇒
//	     旧 key 永不再命中却仍占位 ⇒ 条目数随轮换次数单调增长。
//	★ 另有一处**按租户分槽**的同族容器（★ `web/src/composables/useCredentialLabels.ts`
//	  的 `tenantCaches` ★）：★ 跨租户运维（★ 客服 / 值班工程师在客户之间切换 ★）
//	  每切一个租户就新增一个槽，★ **槽只在 logout 时整体清空** ⇒ 单调增长。
//
// ★★ **为什么要有这道门（★ 「修完就忘了」是这类债的常态）★★
//
//	★ 本轮已把上述几处**迁移**到 canonical 原语（★ `web/src/lib/boundedCache.ts` ★）
//	  ⇒ 但**迁移本身不防复发** ⇒ ★ 新增一个模块级 `new Map()` 缓存
//	  （★ 尤其是「高基数 key + 无 TTL」那种形态 ★）⇒ ★ **没有任何东西会红** ★
//	⇒ ⇒ 所以把「模块级缓存必须有界」这条规则变成**机器可执行的判据** ★
//	⇒ ⇒ ★★ 这正是题面「**Enforceable Architecture**」的落点 ★★：
//	  已确立的工程规范 → 机器可执行的约束 ⇒ 防止未来开发重新引入已消除的混乱。
//
// ★★ **为什么这道门必须是 Go 侧的（★ 而不是只写 TS 侧 vitest）★★
//
//	★ 本仓远端是 **codeup** ⇒ ★ **唯一在跑的载体**是 `.workflow/main-verify.yml`
//	  ⇒ ★ 该载体里**没有 node** ⇒ ★ ⇒ **TS 侧的 vitest 门在 CI 上一次都没跑过**
//	  ⇒ ⇒ 「门是绿的」在 CI 上是**空转**（★ 同 L202/L206 轮那条纪律：
//	    ★ 读数必须来自**在跑的载体** ★ ⇒ 否则它只是一段本地日志 ★）。
//	★ ⇒ 本包登记进 `GUARD_PACKAGES`（★ 快门族）⇒ ★ ⇒ **每次 push 都真跑它** ★。
//
// ★★ **★ 判据的稳定键（★ 本仓 L206 轮「行号锚」教训的直接应用 ★★）★★
//
//	★★ **豁免账本的键 = 「文件路径 ＋ 变量名」**，★ **不含行号** ★★
//	★ 理由：★ 本仓 L206 轮已实测过「用行号做键 ⇒ 上游一改文件 ⇒ 键全漂
//	  ⇒ 逼人逐条重钉」这个坑（★ 旧账本一度 **56 条** ★）⇒ ★★ 本门**不得重蹈** ★★
//	★ ⇒ ⇒ 键用 `<路径>#<变量名>` ⇒ ⇒ **文件增删行不会让任何豁免失效** ★
//	★ ⇒ ⇒ ★★ 而「变量改名」才会让豁免失效 ⇒ ⇒ 那正是**应该被看见**的变化 ★★ ★
//
// ★★ **诚实边界（★ 不许把「不判」读成「对」）★★
//
//	★ ① 本门只判**模块顶层**的 `new Map(...)` / `new Set(...)` 声明。
//	  ★★ **`<script setup>` 块内的声明被排除**（★ 那是**组件实例级** ⇒
//	    随组件卸载即释放 ⇒ **无需上界** ★）★★
//	  ★★ 函数体内的局部 Map 同样不在视野内（★ 短命对象 ★）。
//	★ ② 本门判的是「**该声明是否在豁免账本里**」⇒ ★ 判不了
//	  「豁免理由是否成立」（★ 那是人工判断 ★）。
//	★ ③ 本门**认得** canonical 原语（★ `web/src/lib/boundedCache.ts` 的
//	  `BoundedCache` ★）⇒ ★⇒ **迁移到 canonical ⇒ 该声明从扫描面消失**
//	  （★ `new BoundedCache(...)` 不是 `new Map(...)` ★）⇒ ★★ 于是
//	  ★★ 「迁移」与「登记豁免」**互斥** ★★ ⇒ ⇒ ★★ **不可能既迁移又留豁免** ★★
//	  ⇒ ⇒ ★★ ★★ 而这正是 D2（★ 豁免不得悬空 ★）要强制的那件事 ★★ ★★。
package frontendcacheguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// SourceRoots 是本门的扫描面（★ 两个前端的应用源码目录）。
	//
	// ★ 为什么两端都要扫：★ 两端是**两个独立部署的前端**（★ 桌面端 `web/`、
	//   移动端 `web-mobile/` ★）⇒ ⇒ 任一端新增无界缓存都是同一种熵 ⇒ ⇒ 判据必须同口径。
	SourceRoots = "web/src,web-mobile/src"

	// SkipDirs 是扫描时跳过的目录名。
	SkipDirs = "node_modules,dist,.git,coverage,.output"

	// CanonicalSymbol 是 canonical 有界缓存原语的导出名（★ `web/src/lib/boundedCache.ts` ★）。
	CanonicalSymbol = "BoundedCache"

	// LedgerRelPath 是豁免账本的仓内相对路径（★ 桌面端 ★）。
	//
	// ★ 账本放在 canonical 原语**旁边** ⇒ ⇒ 改原语的人必然看到它
	//   ⇒ ⇒ 「豁免登记」与「被豁免的对象」**同处一地** ⇒ ⇒ 不会各放一处而漂移。
	LedgerRelPath = "web/src/lib/frontend_cache_ledger.tsv"
)

var (
	// moduleMapDeclRE 匹配**模块顶层**的 Map / Set 声明。
	//
	// ★ 形态：★ 行首无缩进的 `const x = new Map(...)` / `new Map<...>(...)`。
	// ★★ **为什么用行级正则而不是 AST（★ 口径取舍 ★）★★：
	//	★ AST 更精确，但本门要在**没有 node 的载体**里跑 ⇒ ⇒ 不能用 TS 编译器 API
	//	  ⇒ ⇒ 退到行级正则 ⇒ ★ 代价是「函数体内的顶层声明」理论上会漏判
	//	  ⇒ ⇒ ★★ **诚实登记**：★ 本门是**保守门**（★ 宁可多报也不漏报该报的那类 ★）。
	moduleMapDeclRE = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*new\s+(Map|Set)\b`)
)

// CacheDecl 是一个模块级 Map / Set 声明（★ 尚未判定 ★）。
type CacheDecl struct {
	// File 是声明所在文件（★ 相对仓根 ★）。
	File string
	// Line 是声明所在行（★ 1 起 ★）。
	Line int
	// Name 是变量名。
	Name string
	// Kind 是 `Map` 或 `Set`。
	Kind string
	// Raw 是原始声明行。
	Raw string
	// LiteralInit 表示该声明是**字面量初始化**（★ 如 `new Set(['a','b'])` ★）。
	//
	// ★★★ **为什么必须区分它（★ 否则门会大面积假红 ★）★★★：
	//	★ 仓内有**大量**模块级常量表（★ 如 `SCAN_EXT` / `SKIP_DIRS` / 词表 ★）
	//	  它们是 `new Set([...])` 形态 ⇒ ★★ **它们不是缓存** ★★
	//	  ⇒ ★★ 它们**天然有界**（★ 条目数 = 字面量长度 ★）⇒ ⇒ 不该判红 ★★
	//	★ ⇒ ⇒ 判据必须把「字面量初始化」与「运行期填充」分开 ⇒ ⇒ 否则门不可用 ★。
	LiteralInit bool
}

// Key 是该声明的**稳定键**（★ 供豁免账本登记 ★）。
//
// ★★★ **为什么不带行号（★ 本仓 L206 轮教训 ★★★）**：★★
//
//	★ 行号会随上游任何编辑漂移 ⇒ ⇒ 豁免账本会整体失效 ⇒ ⇒ 逼人逐条重钉 ★
//	★ ⇒ ⇒ 键 = `路径#变量名` ⇒ ⇒ 只有**变量改名**才会让豁免失效 ★
//	★ ⇒ ⇒ 那正是**应该被看见**的变化 ★★ ★
func (d CacheDecl) Key() string {
	return d.File + "#" + d.Name
}

// Repo 是被扫描的源码树。
type Repo struct {
	// Root 是仓根（★ 含 go.mod 的目录 ★）。
	Root string
	// Files 是参与扫描的文件（★ 相对仓根 ★），按路径升序。
	Files []string
}

// LoadRepo 载入扫描面。
//
// ★ 扫描面＝`SourceRoots` 下的 `.ts` / `.vue` 文件，**排除测试文件**
// （★ `*.test.ts` / `*.spec.ts` ⇒ ★ 判据自身与测试夹具里的 Map 不在视野内 ★）。
func LoadRepo(root string) (*Repo, error) {
	repo := &Repo{Root: root}
	for _, srcRoot := range sourceRoots() {
		base := filepath.Join(root, srcRoot)
		if _, err := os.Stat(base); err != nil {
			return nil, fmt.Errorf("frontendcacheguard: 扫描面不存在：%s", srcRoot)
		}
		err := filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				if skipDirs[info.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			name := info.Name()
			if strings.HasSuffix(name, ".test.ts") || strings.HasSuffix(name, ".spec.ts") {
				return nil
			}
			ext := filepath.Ext(path)
			if ext != ".ts" && ext != ".vue" {
				return nil
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				return rerr
			}
			repo.Files = append(repo.Files, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(repo.Files)
	return repo, nil
}

func sourceRoots() []string {
	var out []string
	for _, r := range strings.Split(SourceRoots, ",") {
		r = strings.TrimSpace(r)
		if r != "" {
			out = append(out, r)
		}
	}
	return out
}

var skipDirs = func() map[string]bool {
	m := map[string]bool{}
	for _, d := range strings.Split(SkipDirs, ",") {
		d = strings.TrimSpace(d)
		if d != "" {
			m[d] = true
		}
	}
	return m
}()

// Scan 扫描全部模块级 Map / Set 声明。
//
// ★★★ **`.vue` 的处理口径（★ 上一版曾假红，★ 这里修正 ★）★★★：
//
//	★ `.vue` 文件里的 `<script setup>` 块是**组件实例级** ⇒ 声明随组件卸载即释放
//	  ⇒ ⇒ **不是模块级缓存** ⇒ ⇒ **必须排除** ★
//	★ 而 `<script>`（非 setup）块是**模块级** ⇒ ⇒ 参与判定 ★
func (r *Repo) Scan() ([]CacheDecl, error) {
	var out []CacheDecl
	for _, rel := range r.Files {
		raw, err := os.ReadFile(filepath.Join(r.Root, rel))
		if err != nil {
			return nil, err
		}
		lines := strings.Split(string(raw), "\n")
		inSetup := make([]bool, len(lines))
		if strings.HasSuffix(rel, ".vue") {
			inSetup = vueSetupLines(lines)
		}
		for i, line := range lines {
			if i < len(inSetup) && inSetup[i] {
				continue
			}
			m := moduleMapDeclRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			out = append(out, CacheDecl{
				File:        rel,
				Line:        i + 1,
				Name:        m[1],
				Kind:        m[2],
				Raw:         strings.TrimSpace(line),
				LiteralInit: isLiteralInit(line, m),
			})
		}
	}
	return out, nil
}

// vueSetupRE 识别 `<script setup>` 块的开头（★ 预编译：★ 逐行编译会让
// ★ 全量扫描慢一个数量级 ★ —— 1747 个文件 × 每行一次 MustCompile ★）。
var vueSetupRE = regexp.MustCompile(`<script[^>]*\bsetup\b`)

// vueSetupLines 标记哪些行落在 `<script setup>` 块内。
func vueSetupLines(lines []string) []bool {
	out := make([]bool, len(lines))
	inBlock := false
	for i, l := range lines {
		if !inBlock && vueSetupRE.MatchString(l) {
			inBlock = true
			continue
		}
		if inBlock && strings.Contains(l, "</script>") {
			inBlock = false
			continue
		}
		out[i] = inBlock
	}
	return out
}

// isLiteralInit 判断声明是否为**字面量初始化**。
//
// ★ 判据：★ `new Map(` / `new Set(` 之后（★ 跳过可选的泛型参数与开括号 ★）
//
//	第一个非空字符是 `[` 或 `{` ⇒ ⇒ 那是**字面量集合** ⇒ ⇒ 条目数由源码决定
//	⇒ ⇒ 天然有界 ★。
func isLiteralInit(line string, m []string) bool {
	idx := strings.Index(line, "new "+m[2])
	if idx < 0 {
		return false
	}
	rest := line[idx+len("new "+m[2]):]
	// 跳过泛型参数（★ 如 `new Map<string, number>` ★）。
	//
	// ★★★ **口径陷阱（本轮实测撞出）★★★：★ 泛型参数只可能出现在**开括号之前** ★
	//	★ ⇒ 所以判据必须先看「开括号」在哪 ⇒ ⇒ 若 `<` 出现在开括号**之后**，
	//	  那它只是**实参里的字符**（★ 如 `new Set(['<', '>'])` ★）
	//	  ⇒ ⇒ 早先版本无条件找第一个 `<` ⇒ ⇒ 把实参里的 `<` 当成泛型起点
	//	  ⇒ ⇒ 跳过整段实参 ⇒ ⇒ **字面量判定失效** ⇒ ⇒ 门对常量表假红 ★★★。
	if paren := strings.Index(rest, "("); paren >= 0 {
		if lt := strings.Index(rest[:paren], "<"); lt >= 0 {
			if gt := strings.Index(rest[lt:], ">"); gt >= 0 {
				rest = rest[lt+gt+1:]
			}
		}
	}
	rest = strings.TrimLeft(rest, " \t")
	// 跳过构造调用的开括号（★ `new Set(` ⇒ 之后才是实参 ★）。
	if strings.HasPrefix(rest, "(") {
		rest = rest[1:]
	}
	rest = strings.TrimLeft(rest, " \t")
	return strings.HasPrefix(rest, "[") || strings.HasPrefix(rest, "{")
}

// Finding 是一条判红组。
type Finding struct {
	// Decl 是涉事声明（★ 悬空豁免时该字段的 File/Line 为空 ★）。
	Decl CacheDecl
	// Reason 说明为何判红。
	Reason string
}

// LedgerEntry 是**已知豁免**登记项。
type LedgerEntry struct {
	// Key 是声明稳定键（★ `路径#变量名` ★）。
	Key string
	// Reason 是豁免理由（★ 必须非空 ★）。
	Reason string
}

// LoadLedger 读豁免账本。
//
// ★ 账本格式（★ TSV ★）：★ `key<TAB>reason` ★，每行一条；★ 空行与 `#` 开头行忽略 ★。
func LoadLedger(root string) (map[string]LedgerEntry, error) {
	out := map[string]LedgerEntry{}
	path := filepath.Join(root, LedgerRelPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("frontendcacheguard: 豁免账本行格式非法（★ 需要 `key<TAB>reason` ★）：%q", line)
		}
		key := strings.TrimSpace(parts[0])
		out[key] = LedgerEntry{Key: key, Reason: strings.TrimSpace(parts[1])}
	}
	return out, nil
}

// Judge 判定一组声明，返回判红项。
//
// ★ 判据（★ 两条 ★）：
//
//	D1 ★ **有界**：★ 每个**运行期填充**的模块级 Map / Set 声明
//	   （★ 即非字面量初始化者 ★）必须命中豁免账本 ⇒ 否则判红。
//	   ★★ **字面量初始化者直接通过**（★ 常量表天然有界 ★）。
//	D2 ★ **豁免不得悬空**：★ 账本里登记的键若已不存在于扫描结果中 ⇒ 判红
//	   （★ ⇒ 豁免不会随代码删除而留下悬空条目 ⇒ ⇒ 账本自身不会腐烂 ★）。
//	   ★★★ **★ 这一条是「迁移到 canonical ⇒ 声明从扫描面消失 ⇒ 必须同时删豁免」
//	     的强制机制 ★★★**（★ 否则「既迁移又留豁免」会长期并存 ⇒ 违反
//	     ★ 「禁止让新旧体系长期并存」★ ★）。
func Judge(decls []CacheDecl, ledger map[string]LedgerEntry) []Finding {
	seen := map[string]bool{}
	var findings []Finding
	for _, d := range decls {
		key := d.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		if d.LiteralInit {
			continue
		}
		if _, ok := ledger[key]; ok {
			continue
		}
		findings = append(findings, Finding{
			Decl:   d,
			Reason: "模块级 " + d.Kind + " 容器（" + key + "）既未初始化为字面量常量，也未在豁免账本登记 ⇒ 缺容量/存活期上界",
		})
	}

	var dangling []string
	for key := range ledger {
		if !seen[key] {
			dangling = append(dangling, key)
		}
	}
	sort.Strings(dangling)
	for _, key := range dangling {
		findings = append(findings, Finding{
			Decl:   CacheDecl{Name: key, Raw: key},
			Reason: "豁免账本登记了已不存在的声明（" + key + "）⇒ 豁免悬空（★ 账本须随代码删除/迁移同步清理 ★）",
		})
	}
	return findings
}
