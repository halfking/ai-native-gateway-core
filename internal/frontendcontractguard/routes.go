package frontendcontractguard

// routes.go —— ★「Go 路由注册表」的 AST 级提取器 ★。
//
// ★★★ **★ 为什么需要它（★ L224 轮立项的根因 ★）★★：
//
//	★ 端点契约登记表里的 Go 真值，★ **从来都是「手写的 `文件#函数`」** ★
//	★ ⇒ ★ **没有任何机器判据证明「那个函数真的是这个端点的响应来源」** ★
//	★ ⇒ ★ 登记可以指向**错误的函数** ⇒ ⇒ ★ 而门照样绿 ⇒ ★★ **假绿** ★★
//	★ ⇒ ⇒ ★ 本文件提供**归属能力**：★ 端点路径 ⇒ ★ 路由注册 ⇒ ★ handler 函数 ★
//	★ ⇒ ⇒ ★ 登记的「端点路径 ⇄ Go 函数」这一对**从此可被机器核对** ★
//
// ★★★ **★ 提取时踩过的坑（★ 与 L221 轮探针同一个、★ 但这次是 AST 级修掉 ★）★★：
//
//	★ ① **handler 名藏在第二层括号里**（★ 「取第一个 `h.xxx(`」必然取错 ★）：
//	  ★ `mux.HandleFunc(path, h.admin(h.handleXxx))` ⇒ ★ 第一个 `h.xxx(` 是 **admin**（★ 中间件 ★）★
//	  ★ ⇒ ★ 本文件取**表达式树里最深的选择器** ⇒ ★ 得到 `handleXxx` ★
//	★ ② **中间件是局部变量**（★ `admin := h.admin` ★）：
//	  ★ `mux.HandleFunc(path, admin(h.handleAuthMe))` ⇒ ★ 外层是 **Ident**、★ 不是选择器 ★
//	  ★ ⇒ ★ 本文件只看**选择器** ⇒ ★ 自然落到 `h.handleAuthMe` ★
//	★ ③ **子树挂载点不是路由**（★ L221 轮假阴源 ① ★）：
//	  ★ `mux.Handle("/api/admin/", adminSubtree)` ⇒ ★ handler 是 **Ident** ⇒ ★ **没有选择器** ★
//	  ★ ⇒ ★ 本文件据此判定它是**挂载点**、★ 不登记成路由 ⇒ ★ 避免「拿挂载点做前缀匹配 ⇒ 假阴」★
//	★ ④ **方法前缀形式**（★ Go 1.22 的 `mux.HandleFunc("GET /api/x", …)` ★）：
//	  ★ ⇒ ★ 本文件剥掉方法前缀、★ 把它放进 `Method` 字段 ★
//	★ ⑤ **常量拼接注册**（★ `mux.HandleFunc(usageV2Path+"/hot-keys", …)` ★）：
//	  ★ ⇒ ★ 本文件把**全仓字符串常量表**合并、★ 再解析拼接表达式 ★
//	★ ⑥ **跨文件常量**（★ 常量定义与拼接点常不在同一文件 ★）⇒ ★ 同 ⑤ ★
//
// ★★★ **诚实边界 ★★★：
//
//	★ ① **handler 名只取「最深的那个选择器」** ⇒ ★ 若一个路由的 handler 是
//	  ★ **函数字面量**、★ 或中间件里还有更深的调用（★ 罕见 ★）⇒ ★ 会取错 ★
//	  ★ ⇒ ★ 所以登记里**允许覆盖**（★ `GoOverrides` ★）⇒ ★ 覆盖必须**可核对** ★
//	★ ② **路由表只覆盖 net/http `ServeMux` 与 Echo 的 `GET/POST/…` 两种形态** ★
//	  ★ ⇒ ★ 其它框架（★ gin／chi／mux 变体 ★）不在视野内 ★
//	★ ③ **动态路径**（★ `prefix + "/x"` 而 `prefix` 是函数入参 ★）**解析不出来** ★
//	  ★ ⇒ ★ 这类路由**不登记** ⇒ ★ 「不在路由表里」**不等于**「端点不存在」 ★

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// goRoute 是一条路由注册（★ 机器提取、★ 非手写 ★）。
// goRoute 是条路由。
type goRoute struct {
	// Method 是 HTTP 方法（★ 如 "GET" ★）；★ 空串＝不限方法 ★。
	Method string
	// Path 是注册路径（★ 常量已解析 ★）。
	Path string
	// Handler 是 handler 的**函数／方法名**（★ 不含接收者 ★）。
	Handler string
	// File 是注册发生的文件（★ 相对仓根 ★）。
	File string
	// RecvType 是 handler 的**接收者类型名**（★ L231 轮新增 ★）。
	//
	// ★★★ **★ 为什么需要它（★ 同名方法消歧 ★）★★★：
	//
	//	★ `ServeHTTP` 在仓内 **12+ 处**重名 ⇒ ★ 只按名字找声明**必然取错** ★
	//	★ ⇒ ★ 实测锚点：★ `/api/admin/sessions/list` ⇒ ★ 路由 handler 是
	//	★   ★ `sessionListV2API.ServeHTTP`（★ `*admin.SessionListV2API` ★）★
	//	★   ★ 而 `ServeHTTP` 在仓内另有 12 处声明 ⇒ ★ 按名字找会取到**别的** ★
	//	★ ⇒ ★ 所以登记**接收者类型名** ⇒ ★ 归属核对时用它筛掉同名异型 ★
	RecvType string
}

// goDecl 是一个函数／方法的声明处（★ 供归属核对用 ★）。
type goDecl struct {
	// File 是声明所在文件（★ 相对仓根 ★）。
	File string
	// Recv 是接收者类型名（★ 空串＝包级函数 ★）。
	Recv string
}

// goRouteIndex 是全仓的路由注册表（★ 一次构建、★ 多次查询 ★）。
type goRouteIndex struct {
	// routes 是全部路由（★ 按路径排序、★ 便于稳定输出 ★）。
	routes []goRoute
	// blind 是「★ 路由注册调用点、★ 但 handler 解析不出来 ★」的盲区清单（★ L292 轮 ★）。
	//
	// ★★★ **★ 为什么它必须与 routes **同源**（★ 而不是另写一遍扫描 ★）★★★：
	//
	//	★ 盲区的定义就是「★ 索引**没能**收下它 ★」⇒ ★ 两者是同一件事的两面 ★
	//	★ ⇒ ⇒ 若另写一遍扫描 ⇒ ★ 两边口径迟早分叉 ⇒ ★ **假绿** ★
	//	★ ⇒ ⇒ ★ 所以盲区在**收路由的同一个地方**记录（★ `parseRoutes` ★）★★
	blind []routeBlind
	// consts 是**字符串常量表**（★ 全仓合并 ★）。
	//
	// ★ 键：★ 包级常量用裸名（★ `usageV2Path` ★）、★ 跨包常量用 `pkg.Name` ★。
	// ★ 同名不同值 ⇒ ★ **不收录**（★ 不猜 ★）。
	consts map[string]string
	// constAlias 是**常量别名**（★ `Name = OtherName` ★）⇒ ★ 迭代解析 ★。
	constAlias map[string]string
	// decls 是**函数／方法名 ⇒ 声明处列表**（★ 供「登记的函数名真的存在吗」核对 ★）。
	decls map[string][]goDecl
	// packageOf 是**文件 ⇒ 包名**（★ 供跨包常量解析 ★）。
	packageOf map[string]string
}

// routeBlind 是一条「★ 路由注册调用点、★ 但 handler 解析不出来 ★」的盲区（★ L292 轮 ★）。
//
// ★★★ **★ 盲区为什么是**真问题**（★ 而不只是「没收录」 ★）★★★：
//
//	★ 路由索引是 **C11 归属核对**的输入 ⇒ ★ 索引里没有的路由 ⇒ ★ **核对不了** ★
//	★ ⇒ ★ 前端在调的端点若落在盲区 ⇒ ★ **它的响应形状从来没被核对过** ⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 所以盲区必须**可枚举**（★ 否则连「有多少条看不见」都不知道 ★）★
type routeBlind struct {
	// Method 是 HTTP 方法（★ 空串＝不限方法 ★）。
	Method string
	// Path 是注册路径（★ 常量已解析 ★）。
	Path string
	// File 是注册发生的文件（★ 相对仓根 ★）。
	File string
	// Shape 是 handler 表达式的**形态类别**（★ 稳定键 ★、★ 不用行号 ★）。
	//
	// ★ 取值：★ `func-lit`（★ 内联闭包 ★）／★ `bare-ident`（★ 裸标识符 ★）／
	// ★ `call`（★ 调用表达式 ★）／★ `other`（★ 其它 ★）★★
	Shape string
	// Named 标记「★ handler 表达式里有**实参位置的裸标识符**、★ 且它是**仓内声明的包级函数** ★」。
	//
	// ★★★ **★ 这一类**本不该存在**（★ L292 轮的核心 ★）★★★：
	//
	//	★ 它意味着「★ 有一个具名 handler 被包装器包着、★ 却被索引漏掉了 ★」★★
	//	★ ⇒ ⇒ ★ 这类盲区必须**归零**（★ 由 C14 的绝对判据守住 ★）★★
	Named bool
	// BareNames 是「★ 实参位置的裸标识符 ★」的名字清单（★ 供口径对拍用 ★）。
	//
	// ★ ★★ **★ 为什么存名单而不只存布尔值 ★★：
	//
	//	★ 口径对拍要**逐个名字**比对（★ 独立走法 vs 被测实现 ★）★★
	//	★ ⇒ ★ 只存布尔值就只能比「★ 有没有 ★」⇒ ★ 比不出**名字对不对** ★
	//	★ ⇒ ⇒ ★ 多带这一个字段、★ 换来一条**能发现口径分叉**的对拍 ★★
	BareNames []string
}

var (
	// goPackageRE 匹配包名。
	goPackageRE = regexp.MustCompile(`(?m)^package[ \t]+(\w+)`)
)

// buildGoRouteIndex 扫描全仓、★ 建出路由注册表 ★。
func buildGoRouteIndex(root string) (*goRouteIndex, error) {
	idx := &goRouteIndex{
		consts:     map[string]string{},
		constAlias: map[string]string{},
		decls:      map[string][]goDecl{},
		packageOf:  map[string]string{},
	}
	// ★ ① 一趟：★ 读文件、★ 收常量与声明、★ 标出路由候选 ★
	type candidate struct {
		rel string
		src []byte
	}
	var candidates []candidate
	ambiguous := map[string]bool{}

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "vendor", ".git", "node_modules", "dist", "build", "third_party", ".venv", "installer-gui":
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		src := string(b)
		if m := goPackageRE.FindStringSubmatch(src); m != nil {
			idx.packageOf[rel] = m[1]
		}
		idx.collectDecls(rel, src)
		idx.collectConsts(rel, src, ambiguous)
		if looksLikeRouteCaller(src) {
			candidates = append(candidates, candidate{rel: rel, src: b})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// ★ 同名不同值的常量 ⇒ ★ 不收录（★ 不猜 ★）
	for name := range ambiguous {
		delete(idx.consts, name)
	}
	// ★ 常量别名 ⇒ ★ 迭代解析（★ 别名指向别名、★ 至多 N 轮 ★）
	for round := 0; round < 8; round++ {
		changed := false
		for name, target := range idx.constAlias {
			if _, ok := idx.consts[name]; ok {
				continue
			}
			if v, ok := idx.consts[target]; ok {
				idx.consts[name] = v
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	// ★ ② 二趟：★ AST 解析候选文件、★ 提取路由 ★
	for _, c := range candidates {
		idx.parseRoutes(c.rel, c.src)
	}
	sort.Slice(idx.routes, func(i, j int) bool {
		a, b := idx.routes[i], idx.routes[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Handler < b.Handler
	})
	return idx, nil
}

// collectConsts 收一个文件里的字符串常量（★ 手写行扫描、★ 不用正则 ★）。
//
// ★★★ **★ 为什么不用正则（★ L224 轮实测的性能事实 ★）★★★：
//
//	★ 正则全树扫 35.6 MB：`FindAllStringSubmatch` 实测 **12.1 秒** ★
//	★ ⇒ ★ 一道门吃 12 秒不可接受（★ GUARD_PACKAGES 是 600 秒预算、共四十几个包 ★）★
//	★ ⇒ ⇒ 改成**手写行扫描**：★ 先用 `HasPrefix`／`Contains` 粗筛、★ 再手工切字段 ★
func (idx *goRouteIndex) collectConsts(rel, src string, ambiguous map[string]bool) {
	pkg := idx.packageOf[rel]
	// ★ **const 块内**的声明行没有 `const` 前缀（★ `const ( … )` ★）⇒ ★ 用标志位跟踪 ★
	inBlock := false
	for _, line := range eachLine(src) {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if inBlock {
			if s == ")" {
				inBlock = false
				continue
			}
		} else {
			if s == "const (" || s == "var (" {
				inBlock = true
				continue
			}
			if strings.HasPrefix(s, "const ") {
				s = strings.TrimSpace(s[len("const "):])
			} else if strings.HasPrefix(s, "var ") {
				s = strings.TrimSpace(s[len("var "):])
			} else {
				// ★ 只收 `const` / `var` 开头的行（★ 避免把结构体字段、★ map 字面量误收 ★）
				continue
			}
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			continue
		}
		name := leadingIdent(s[:eq])
		if name == "" {
			continue
		}
		rest := strings.TrimSpace(s[eq+1:])
		if len(rest) == 0 {
			continue
		}
		if rest[0] == '"' {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				continue
			}
			val := rest[1 : 1+end]
			idx.recordConst(name, val, pkg, ambiguous)
			continue
		}
		// ★ 常量别名：★ `Name = OtherName` ⇒ ★ 迭代解析 ★
		alias := leadingIdent(rest)
		if alias == "" || alias == name {
			continue
		}
		if _, ok := idx.consts[name]; ok {
			continue
		}
		idx.constAlias[name] = alias
	}
}

// recordConst 把一个常量值记进表（★ 同名不同值 ⇒ ★ 不收录 ★）。
func (idx *goRouteIndex) recordConst(name, val, pkg string, ambiguous map[string]bool) {
	if old, ok := idx.consts[name]; ok && old != val {
		ambiguous[name] = true
	} else {
		idx.consts[name] = val
	}
	if pkg == "" {
		return
	}
	key := pkg + "." + name
	if old, ok := idx.consts[key]; ok && old != val {
		ambiguous[key] = true
	} else {
		idx.consts[key] = val
	}
}

// collectDecls 收一个文件里的函数／方法声明（★ 手写行扫描 ★）。
func (idx *goRouteIndex) collectDecls(rel, src string) {
	for _, line := range eachLine(src) {
		if !strings.HasPrefix(line, "func ") {
			continue
		}
		recv, name, ok := parseDeclLine(line)
		if !ok {
			continue
		}
		idx.decls[name] = append(idx.decls[name], goDecl{File: rel, Recv: recv})
	}
}

// parseDeclLine 解析一行函数／方法声明（★ 取接收者类型与函数名 ★）。
func parseDeclLine(line string) (recv, name string, ok bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "func ") {
		return "", "", false
	}
	rest := strings.TrimSpace(s[len("func "):])
	if strings.HasPrefix(rest, "(") {
		depth := 0
		end := -1
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return "", "", false
		}
		fields := strings.Fields(rest[1:end])
		if len(fields) == 0 {
			return "", "", false
		}
		recv = strings.TrimPrefix(fields[len(fields)-1], "*")
		name = leadingIdent(strings.TrimSpace(rest[end+1:]))
		if name == "" {
			return "", "", false
		}
		return recv, name, true
	}
	name = leadingIdent(rest)
	if name == "" {
		return "", "", false
	}
	return "", name, true
}

// leadingIdent 取字符串开头的标识符（★ 空串表示不是标识符 ★）。
func leadingIdent(s string) string {
	i := 0
	for i < len(s) && (s[i] == '_' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9') {
		if s[i] >= '0' && s[i] <= '9' && i == 0 {
			return ""
		}
		i++
	}
	return s[:i]
}

// eachLine 按行切一个源码块（★ 不分配切片、★ 只给子串 ★）。
func eachLine(src string) []string {
	var out []string
	start := 0
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			out = append(out, src[start:i])
			start = i + 1
		}
	}
	if start < len(src) {
		out = append(out, src[start:])
	}
	return out
}

// looksLikeRouteCaller 粗筛「这个文件可能含路由注册」（★ 比正则快一个量级 ★）。
func looksLikeRouteCaller(src string) bool {
	for _, pat := range []string{
		".HandleFunc(", ".Handle(",
		".GET(", ".POST(", ".PUT(", ".DELETE(", ".PATCH(",
		".HEAD(", ".OPTIONS(",
	} {
		if strings.Contains(src, pat) {
			return true
		}
	}
	return false
}

// parseRoutes 从一个候选文件里提取路由注册。
func (idx *goRouteIndex) parseRoutes(rel string, src []byte) {
	fset := token.NewFileSet()
	// ★ SkipObjectResolution：★ 本文件**不需要类型信息** ⇒ ★ 跳过对象解析（★ 实测省一截 ★）
	file, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
	if err != nil {
		return
	}
	// ★ Echo 的 group 前缀：★ `x := e.Group("/api/admin", …)` ⇒ ★ x ⇒ "/api/admin" ★
	groupPrefix := map[string]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Group" {
			return true
		}
		if p, ok := idx.resolvePath(call.Args[0]); ok {
			groupPrefix[id.Name] = p
		}
		return true
	})

	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "HandleFunc", "Handle":
			if len(call.Args) < 2 {
				return true
			}
			raw, ok := idx.resolvePath(call.Args[0])
			if !ok {
				return true
			}
			handler, ok := idx.resolveHandler(call.Args[1])
			if !ok {
				// ★ handler 表达式里**没有选择器** ⇒ ★ 这是**子树挂载点**、★ 不是路由 ★
				// ★★★ **★ L292 轮：★ 记下这条盲区（★ ★ 不是路由 **不等于** ★ 不需要看见 ★）★★★：
				//	★ 「子树挂载点」也是**一条真实注册**（★ 它把一整棵子路由挂上去 ★）★★
				//	★ ⇒ ★ 前端若打它 ⇒ ★ **归属核对不到** ⇒ ★ 所以它**必须被看见** ★★
				method, path := splitMethodPath(raw)
				idx.recordBlind(method, path, rel, call.Args[1])
				return true
			}
			method, path := splitMethodPath(raw)
			idx.addRouteWithRecv(method, path, handler, rel, idx.recvTypeOfHandler(call.Args[1], src))
		case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
			if len(call.Args) < 2 {
				return true
			}
			raw, ok := idx.resolvePath(call.Args[0])
			if !ok {
				return true
			}
			if grp, ok := sel.X.(*ast.Ident); ok {
				if prefix, ok := groupPrefix[grp.Name]; ok {
					raw = prefix + raw
				}
			}
			handler, ok := idx.resolveHandler(call.Args[1])
			if !ok {
				method, path := splitMethodPath(raw)
				idx.recordBlind(method, path, rel, call.Args[1])
				return true
			}
			method, path := splitMethodPath(raw)
			idx.addRouteWithRecv(method, path, handler, rel, idx.recvTypeOfHandler(call.Args[1], src))
		}
		return true
	})
}

// recordBlind 记下一条「★ 路由注册调用点、★ 但 handler 解析不出来 ★」的盲区。
//
// ★★★ **★ 形态分类（★ 稳定键 ★）★★★：
//
//	★ `func-lit` —— ★ 内联闭包（★ `mux.HandleFunc(p, func(w,r){…})` ★）★
//	★ `bare-ident` —— ★ 裸标识符（★ `mux.HandleFunc(p, handlerVar)` ★）★
//	★ `call` —— ★ 调用表达式（★ `mux.HandleFunc(p, wrapAdmin(h))` ★）★
//	★ `other` —— ★ 其它形态 ★
func (idx *goRouteIndex) recordBlind(method, path, rel string, e ast.Expr) {
	if path == "" {
		return
	}
	shape := "other"
	switch e.(type) {
	case *ast.FuncLit:
		shape = "func-lit"
	case *ast.Ident:
		shape = "bare-ident"
	case *ast.CallExpr:
		shape = "call"
	}
	idx.blind = append(idx.blind, routeBlind{
		Method: method, Path: path, File: rel, Shape: shape,
		Named:     idx.hasNamedBareArg(e),
		BareNames: namedBareIdents(e),
	})
}

// hasNamedBareArg 判断 handler 表达式里有没有「★ 实参位置的裸标识符、★ 且它是**仓内声明的包级函数** ★」。
//
// ★★★★ **★ 为什么这里**自己走一遍 AST**、★ 而不调用 `collectHandlerCandidates`（★ L292 轮 ★）★★★★：
//
//	★ **门必须能发现「★ 自己被改坏 ★」** ★
//	★ ⇒ ★ 若这里与被测实现**共用**候选收集 ⇒ ★ 把那个实现改坏 ⇒ ★ **两边一起坏** ★
//	★   ⇒ ★ 门就**看不见**这次退化 ⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 所以这里**独立走一遍**（★ 语义与 `collectHandlerCandidates` **逐条相同** ★）★
//	★ ⇒ ⇒ ★ 两者的一致性由**口径对拍测试**守住（★ 见 `routeblind_test.go` ★）★★
//
//	★ ★★ **★ 语义（★ 与 `collectHandlerCandidates` **完全一致** ★）★★：
//
//	★ ★ **实参位置**（★ 某个调用的参数 ★）的**裸标识符** ★
//	★ ⇒ ★ 调用者位置（★ `wrapAdmin` ★）与根位置（★ `handleX` ★）**都不算** ★
//	★ ⇒ ★ 且必须是**仓内声明的包级函数**（★ 接收者为空 ★）★
func (idx *goRouteIndex) hasNamedBareArg(e ast.Expr) bool {
	for _, n := range namedBareIdents(e) {
		if idx.isPackageFunc(n) {
			return true
		}
	}
	return false
}

// namedBareIdents 独立地找出「★ 实参位置的裸标识符 ★」（★ 不看它是不是函数 ★）。
//
// ★ ★★ **★ 深度规则（★ 必须与 `collectHandlerCandidates` **逐条相同** ★）★★：
//
//	★ ★ 根位置（★ depth 0 ★）**不算** ★
//	★ ★ 调用表达式的**被调用者**（★ `wrapAdmin` ★）**不算** ★
//	★ ★ 调用表达式的**实参**（★ depth+1 ★）**算** ★
func namedBareIdents(e ast.Expr) []string {
	var out []string
	var walk func(x ast.Expr, depth int, arg bool)
	walk = func(x ast.Expr, depth int, arg bool) {
		switch v := x.(type) {
		case *ast.CallExpr:
			walk(v.Fun, depth, false)
			for _, a := range v.Args {
				walk(a, depth+1, true)
			}
		case *ast.SelectorExpr:
			walk(v.X, depth, arg)
		case *ast.ParenExpr:
			walk(v.X, depth, arg)
		case *ast.IndexExpr:
			walk(v.X, depth, arg)
			walk(v.Index, depth, arg)
		case *ast.Ident:
			if arg {
				out = append(out, v.Name)
			}
		case *ast.FuncLit:
		}
	}
	walk(e, 0, false)
	return out
}

// addRoute 把一条路由登记进表（★ 同路径同 handler 只留一条 ★）。
func (idx *goRouteIndex) addRoute(method, path, handler, file string) {
	idx.addRouteWithRecv(method, path, handler, file, "")
}

// addRouteWithRecv 把一条路由登记进表（★ 额外记下接收者类型名 ★）。
func (idx *goRouteIndex) addRouteWithRecv(method, path, handler, file, recvType string) {
	if path == "" || handler == "" {
		return
	}
	for _, r := range idx.routes {
		if r.Path == path && r.Method == method && r.Handler == handler {
			return
		}
	}
	idx.routes = append(idx.routes, goRoute{
		Method: method, Path: path, Handler: handler, File: file, RecvType: recvType,
	})
}

// recvTypeOfHandler 从 handler 表达式里推出接收者类型名（★ 取最深选择器的接收者 ★）。
//
// ★ ★★ **为什么取「最深」的（★ 与 `resolveHandler` 同规则 ★）★★：
//
//	★ `wrapAdmin(sessionListV2API.ServeHTTP)` ⇒ ★ 真正的 handler 是 `ServeHTTP` ★
//	★ ⇒ ★ 它的接收者是 `sessionListV2API` ★
//	★ ⇒ ★ 而不是中间件 `wrapAdmin` ★
func (idx *goRouteIndex) recvTypeOfHandler(e ast.Expr, src []byte) string {
	cands := collectHandlerCandidates(e)
	if len(cands) == 0 {
		return ""
	}
	best := -1
	var chosen *ast.SelectorExpr
	var walk func(x ast.Expr, depth int)
	walk = func(x ast.Expr, depth int) {
		switch v := x.(type) {
		case *ast.CallExpr:
			walk(v.Fun, depth)
			for _, a := range v.Args {
				walk(a, depth+1)
			}
		case *ast.SelectorExpr:
			if depth >= best {
				best = depth
				chosen = v
			}
			walk(v.X, depth)
		case *ast.ParenExpr:
			walk(v.X, depth)
		case *ast.IndexExpr:
			walk(v.X, depth)
			walk(v.Index, depth)
		}
	}
	walk(e, 0)
	if chosen == nil {
		return ""
	}
	return recvTypeOfExpr(chosen, src)
}

// recvTypeOfExpr 从 handler 表达式里推出**接收者的类型名**。
//
// ★★★ **★ 怎么推（★ 三步 ★）★★★：
//
//	★ ① handler 表达式是 `X.Method` ⇒ ★ 取 X ★
//	★ ② X 是**变量**（★ `sessionListV2API` ★）⇒ ★ 找它的**构造调用** ★
//	★   ★ `sessionListV2API := admin.NewSessionListV2API(dbConn.Pool())` ★
//	★   ★ ⇒ ★ 构造器名 `NewSessionListV2API` ⇒ ★ 去掉 `New` 前缀 ⇒ ★ `SessionListV2API` ★
//	★ ③ X 是**类型转换**（★ `(*SessionListV2API)(x)` ★）或**指针** ⇒ ★ 直接取类型名 ★
//
// ★ **推不出来 ⇒ 返回空串**（★ 不猜 ★）⇒ ★ 归属核对退回到「同目录优先」口径 ★
func recvTypeOfExpr(e ast.Expr, src []byte) string {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	switch x := sel.X.(type) {
	case *ast.Ident:
		// ★ 变量 ⇒ ★ 找它的构造调用 ★
		return recvTypeOfVar(x.Name, src)
	case *ast.StarExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.CallExpr:
		// ★ 类型转换 `(*T)(v)` ⇒ ★ 取 T ★
		if id, ok := x.Fun.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

// recvTypeOfVar 从变量的构造调用推出类型名。
func recvTypeOfVar(varName string, src []byte) string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return ""
	}
	found := ""
	ast.Inspect(file, func(n ast.Node) bool {
		if found != "" {
			return false
		}
		st, ok := n.(*ast.AssignStmt)
		if !ok || len(st.Lhs) != 1 || len(st.Rhs) != 1 {
			return true
		}
		id, ok := st.Lhs[0].(*ast.Ident)
		if !ok || id.Name != varName {
			return true
		}
		call, ok := st.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			found = strings.TrimPrefix(f.Name, "New")
		case *ast.SelectorExpr:
			found = strings.TrimPrefix(f.Sel.Name, "New")
		}
		return true
	})
	return found
}

// resolvePath 解析一个路径表达式（★ 字面量／常量／常量拼接 ★）。
func (idx *goRouteIndex) resolvePath(e ast.Expr) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		if err != nil {
			return "", false
		}
		return s, true
	case *ast.Ident:
		s, ok := idx.consts[v.Name]
		return s, ok
	case *ast.SelectorExpr:
		if id, ok := v.X.(*ast.Ident); ok {
			s, ok := idx.consts[id.Name+"."+v.Sel.Name]
			return s, ok
		}
		return "", false
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		l, ok1 := idx.resolvePath(v.X)
		r, ok2 := idx.resolvePath(v.Y)
		if !ok1 || !ok2 {
			return "", false
		}
		return l + r, true
	case *ast.ParenExpr:
		return idx.resolvePath(v.X)
	}
	return "", false
}

// handlerCandidate 是 handler 表达式里的一个候选选择器。
type handlerCandidate struct {
	// name 是被调用的方法／函数名。
	name string
	// depth 是它在表达式树里的**嵌套深度**（★ 越大越靠近真正的 handler ★）。
	depth int
	// bare 标记「这个候选来自**实参位置**的**裸标识符**」（★ L292 轮新增 ★）。
	//
	// ★★★ **★ 为什么要有这一项（★ 而不直接把所有标识符都收进来 ★）★★★：
	//
	//	★ 裸标识符在 Go 里有**三种**完全不同的身份 ★：
	//	  ★ ① **被包装的 handler**（★ `wrapAdmin(handleDispatchQueues)` ★）⇒ ★ **是** handler ★
	//	  ★ ② **包装器自身**（★ `wrapAdmin` ★）⇒ ★ **不是** handler ★
	//	  ★ ③ **局部变量**（★ `audioSpeechHandler` ★）⇒ ★ **不是** handler ★
	//	★ ⇒ ⇒ 「是不是 handler」**不能靠位置判断** ⇒ ★ 只能靠「**仓内有没有这个函数**」判断 ★
	//	★ ⇒ ★ 而「是不是包装器」可以靠位置判断：★ **实参位置**才是被包装的那个 ★
	//	★ ⇒ ★ 所以：★ **实参位置**的裸标识符 **且** **仓内声明为包级函数** ⇒ ★ 才是真 handler ★
	bare bool
}

// collectHandlerCandidates 收集 handler 表达式里的全部候选（★ 附深度 ★）。
//
// ★★★ **★ L292 轮：★ 增「★ 实参位置的裸标识符 ★」这一类候选 ★★★★：
//
//	★ 旧口径只收「★ 选择器 ★」（★ `h.handleX` ⇒ `handleX` ★）★
//	★ ⇒ ★ 而 `wrapAdmin(handleDispatchQueues)` 里**没有任何选择器** ★
//	★   （★ `handleDispatchQueues` 是**裸标识符** ★）⇒ ★ 旧口径**整类看不见** ★
//	★ ⇒ ★ 实测：★ 1064 个路由注册调用点里 **115 个**解析不出 handler ★
//	★   其中 **5 个是前端真实在调的 `/api/admin/dispatch/*`** ★
//	★ ⇒ ⇒ **这些路由对 C11 的归属核对完全不存在** ⇒ ★ **假绿** ★★
func collectHandlerCandidates(e ast.Expr) []handlerCandidate {
	var out []handlerCandidate
	// ★ arg 标记「当前节点处在**实参位置**」（★ 即：★ 它是某个调用的参数 ★）★★
	// ★ ⇒ ★ 调用者位置（★ `wrapAdmin` ★）与根位置（★ `handleX` ★）**都不是**实参位置 ★
	var walk func(x ast.Expr, depth int, arg bool)
	walk = func(x ast.Expr, depth int, arg bool) {
		switch v := x.(type) {
		case *ast.CallExpr:
			walk(v.Fun, depth, false)
			for _, a := range v.Args {
				walk(a, depth+1, true)
			}
		case *ast.SelectorExpr:
			out = append(out, handlerCandidate{name: v.Sel.Name, depth: depth})
			walk(v.X, depth, arg)
		case *ast.ParenExpr:
			walk(v.X, depth, arg)
		case *ast.IndexExpr:
			walk(v.X, depth, arg)
			walk(v.Index, depth, arg)
		case *ast.Ident:
			// ★ **实参位置**的裸标识符 ⇒ ★ 才可能是「被包装的 handler」 ★
			// ★ （★ 是不是真 handler 由 resolveHandler 按「仓内声明」判定 ★）★★
			if arg {
				out = append(out, handlerCandidate{name: v.Name, depth: depth, bare: true})
			}
		case *ast.FuncLit:
			// ★ 函数字面量内部**不算候选**（★ 它不是 handler ★）
		}
	}
	walk(e, 0, false)
	return out
}

// resolveHandler 从 handler 表达式里解析出真正的 handler 名。
//
// ★★★ **★ 核心规则：★ 取「最深的那个选择器」 ★★★：
//
//	★ `h.admin(h.handleXxx)` ⇒ ★ 深度 0 是 admin（★ 中间件 ★）、★ 深度 1 才是 handleXxx ★
//	★ ⇒ ★ **这正是 L221 轮探针取错的地方**（★ 它取「第一个 `h.xxx(`」⇒ 得到 admin ★）★★
//
// ★★★ **★ 同名方法消歧（★ L231 轮 ★）★★★：
//
//	★ `ServeHTTP` 在仓内 **12+ 处**重名（★ 各种 `*Handler` 都实现了它 ★）★
//	★ ⇒ ★ 只按**名字**找声明 ⇒ ★ **必然取错文件** ⇒ ★ 形状取自**别的** handler ★
//	★   ⇒ ★ **假阳** ★（★ 实测锚点：★ `/api/admin/sessions/list` ★）
//	★ ⇒ ⇒ ★ 所以这里**额外**解析出接收者的**类型名**（★ 见 `recvTypeOfExpr` ★）★
//	★   ★ 与它一起登记进路由表 ⇒ ★ 归属核对时用它**筛掉**同名但接收者不同的声明 ★
func (idx *goRouteIndex) resolveHandler(e ast.Expr) (string, bool) {
	cands := collectHandlerCandidates(e)
	if len(cands) == 0 {
		return "", false
	}
	// ★★★ **★ L292 轮：★ 裸标识符候选必须「★ 仓内声明为**包级函数** ★」才被接受 ★★★★：
	//
	//	★ 实参位置的裸标识符有三种身份（★ 见 handlerCandidate.bare 的注释 ★）★★
	//	★ ⇒ ★ 「是不是被包装的 handler」**只能靠「仓内有没有这个包级函数」判定** ★
	//	★ ⇒ ★ 这一条同时把「**子树挂载点**」挡在外面（★ 局部变量不在 decls 里 ★）★★
	cands = idx.dropUndeclaredBare(cands)
	if len(cands) == 0 {
		return "", false
	}
	best := -1
	var names []string
	seen := map[string]bool{}
	for _, c := range cands {
		if c.depth < best {
			continue
		}
		if c.depth > best {
			best = c.depth
			names = names[:0]
			seen = map[string]bool{}
		}
		if !seen[c.name] {
			seen[c.name] = true
			names = append(names, c.name)
		}
	}
	if len(names) == 1 {
		return names[0], true
	}
	// ★ 同深度有多个候选 ⇒ ★ 若其中**只有一个在仓内声明过**⇒ ★ 取它 ★
	var declared []string
	for _, n := range names {
		if len(idx.decls[n]) > 0 {
			declared = append(declared, n)
		}
	}
	if len(declared) == 1 {
		return declared[0], true
	}
	return "", false
}

// dropUndeclaredBare 剔掉「★ 实参位置的裸标识符、★ 但仓内**没有**同名**包级函数** ★」的候选。
//
// ★★★ **★ 为什么必须是「★ 包级函数 ★」而不是「★ 有同名声明 ★」★★★：
//
//	★ 仓里有 `func (h *Handler) admin(fn http.HandlerFunc) http.HandlerFunc`（★ admin/handler.go ★）★
//	★ ⇒ ★ 若按「有同名声明」判定 ⇒ ★ `mux.Handle(path, admin)` 这种
//	★   **子树挂载点**会被当成路由 ⇒ ★ **索引里会多出一条不存在的路由** ★
//	★ ⇒ ⇒ 「包级函数」这一条把**方法**与**子树挂载点**一并挡在外面 ★★
func (idx *goRouteIndex) dropUndeclaredBare(cands []handlerCandidate) []handlerCandidate {
	out := cands[:0:0]
	for _, c := range cands {
		if c.bare && !idx.isPackageFunc(c.name) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// isPackageFunc 判断仓内有没有**包级函数**（★ 接收者为空 ★）叫这个名字。
func (idx *goRouteIndex) isPackageFunc(name string) bool {
	for _, d := range idx.decls[name] {
		if d.Recv == "" {
			return true
		}
	}
	return false
}

// splitMethodPath 剥掉 Go 1.22 的方法前缀（★ `"GET /api/x"` ⇒ ★ ("GET", "/api/x") ★）。
func splitMethodPath(s string) (method, path string) {
	for _, m := range []string{"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"} {
		if strings.HasPrefix(s, m+" ") {
			return m, s[len(m)+1:]
		}
	}
	return "", s
}

// normalizeRoutePath 把路径规范化成**可比较**的形态。
//
// ★ Go 的 `{id}` 通配与前端的 `${id}` 模板**都归一为 `*`** ⇒ ★ 两边才能对上 ★。
// ★ **查询串要剥掉**（★ 前端常把 `?a=b` 拼在模板里 ★）⇒ ★ 否则前缀匹配会失配 ★。
//
// ★★★ **★ 查询串剥离复用 `stripQueryTemplate`（★ L231 轮 ★）★★★：
//
//	★ 旧写法只认**字面 "?"** ⇒ ★ 而前端常把查询串**整个包在插值里** ★
//	★   （★ `/api/admin/sessions/online${s ? '?' + s : ''}` ★）★
//	★ ⇒ ★ 那条路径**剥不掉查询串** ⇒ ★ **精确路由匹配失效** ★
//	★   ⇒ ★ 落到**前缀路由** ⇒ ★ 拿到**分发器**而不是真正的 handler ★
//	★   ⇒ ★ 探针于是拿**分发器的形状**去比端点声明 ⇒ ★ **假阳** ★
//	★ ⇒ ⇒ ★ 归一必须与裁剪器**逐字同源**（★ 否则「匹配的路由」与「裁剪的路径」会不一致 ★）★
func normalizeRoutePath(p string) string {
	p = stripQueryTemplate(p)
	if q := strings.IndexByte(p, '?'); q >= 0 {
		p = p[:q]
	}
	var b strings.Builder
	for i := 0; i < len(p); {
		switch {
		case p[i] == '{':
			end := strings.IndexByte(p[i:], '}')
			if end < 0 {
				b.WriteByte(p[i])
				i++
				continue
			}
			b.WriteByte('*')
			i += end + 1
		case p[i] == '$' && i+1 < len(p) && p[i+1] == '{':
			end := strings.IndexByte(p[i:], '}')
			if end < 0 {
				b.WriteByte(p[i])
				i++
				continue
			}
			b.WriteByte('*')
			i += end + 1
		default:
			b.WriteByte(p[i])
			i++
		}
	}
	return b.String()
}

// routesFor 取匹配某个端点路径的路由（★ 精确优先、★ 否则最长前缀 ★）。
//
// ★★★ **★ 为什么要有「最长前缀」（★ Go 1.22 `ServeMux` 的语义 ★）★★：
//
//	★ `mux.HandleFunc("/api/proxy/nodes/", h.handleProxyNodes)` ★
//	★ ⇒ ★ 它**同时**服务 `/api/proxy/nodes/123/health-check` ★
//	★ ⇒ ★ 前端那条路径的**路由来源**就是它 ★
//	★ ⇒ ★ 而它的 handler 是个**子路由分发器**（★ 真正写响应的是更深的函数 ★）★
//	★ ⇒ ★ 所以契约登记里**允许覆盖**（★ `GoOverrides` ★）
func (idx *goRouteIndex) routesFor(path string) []goRoute {
	norm := normalizeRoutePath(path)
	var exact []goRoute
	for _, r := range idx.routes {
		if normalizeRoutePath(r.Path) == norm {
			exact = append(exact, r)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	// ★ 最长前缀（★ Go 的子树路由以 `/` 结尾 ★）
	best := -1
	var prefix []goRoute
	for _, r := range idx.routes {
		if !strings.HasSuffix(r.Path, "/") {
			continue
		}
		if !strings.HasPrefix(norm, normalizeRoutePath(r.Path)) {
			continue
		}
		n := len(normalizeRoutePath(r.Path))
		if n > best {
			best = n
			prefix = prefix[:0]
		}
		if n == best {
			prefix = append(prefix, r)
		}
	}
	return prefix
}

// handlerNames 取匹配某路径的全部 handler 名（★ 去重、★ 排序 ★）。
func (idx *goRouteIndex) handlerNames(path string) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range idx.routesFor(path) {
		if !seen[r.Handler] {
			seen[r.Handler] = true
			out = append(out, r.Handler)
		}
	}
	sort.Strings(out)
	return out
}

// declFilesOf 取某个函数／方法名的声明文件列表（★ 供「登记的文件对不对」核对 ★）。
func (idx *goRouteIndex) declFilesOf(name string) []string {
	var out []string
	for _, d := range idx.decls[name] {
		out = append(out, d.File)
	}
	sort.Strings(out)
	return out
}

// declFileOf 取某个函数／方法名的声明文件（★ 优先取与 preferDir 同目录的那个 ★）。
//
// ★ **为什么要「同目录优先」（★ 而不是取第一个 ★）**：
//
//	★ 方法名在**不同包**里可能重名（★ 例如两个包都叫 `handleList` ★）★
//	★ ⇒ ★ 取错了 ⇒ ★ 归属核对会用错文件 ⇒ ★ **假红** ★
//	★ ⇒ ⇒ ★ 同目录优先、★ 仍重名 ⇒ ★ 判「归属不明」（★ 不猜 ★）
func (idx *goRouteIndex) declFileOf(name, preferDir string) (string, bool) {
	return idx.declFileOfRecv(name, preferDir, "")
}

// declFileOfRecv 取某个函数／方法名的声明文件（★ 优先取与 preferDir 同目录的那个 ★）。
//
// ★★★ **★ 接收者类型消歧（★ L231 轮 ★）★★★：
//
//	★ `recvType` 非空 ⇒ ★ **只接受接收者类型名相同**的声明 ★
//	★ ⇒ ★ 这是「同名方法跨包」的唯一可靠解法（★ 实测锚点：★ `ServeHTTP` 12+ 处重名 ★）★
//	★ ⇒ ★ 收窄后若**仍不唯一** ⇒ ★ 判「归属不明」（★ 不猜 ★）★
func (idx *goRouteIndex) declFileOfRecv(name, preferDir, recvType string) (string, bool) {
	decls := idx.decls[name]
	if len(decls) == 0 {
		return "", false
	}
	// ★ 先按接收者类型收窄（★ 跨包同名方法的主消歧手段 ★）★★
	if recvType != "" {
		var sameRecv []goDecl
		for _, d := range decls {
			if d.Recv == recvType {
				sameRecv = append(sameRecv, d)
			}
		}
		if len(sameRecv) > 0 {
			decls = sameRecv
		}
	}
	if preferDir != "" {
		var same []string
		for _, d := range decls {
			if dirOf(d.File) == preferDir {
				same = append(same, d.File)
			}
		}
		if len(same) == 1 {
			return same[0], true
		}
	}
	if len(decls) == 1 {
		return decls[0].File, true
	}
	return "", false
}

// declFileOfRoute 按**一条路由**取 handler 的声明文件（★ 用路由记下的接收者类型消歧 ★）。
func (idx *goRouteIndex) declFileOfRoute(r goRoute, preferDir string) (string, bool) {
	return idx.declFileOfRecv(r.Handler, preferDir, r.RecvType)
}

// dirOf 取路径所在目录（★ 仓根下的目录名、★ 空串表示仓根 ★）。
func dirOf(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return ""
	}
	return p[:i]
}

// calleesOfScoped 解析一份 Go 源码、★ 返回某个函数在**指定请求路径下**、
// ★ **该路径下真会执行到的**直接调用（★ 含方法调用 ★）。
//
// ★★★ **★ 为什么要有这个「路径敏感」变体（★ L303 轮 ★）★★★：
//
//	★ `calleesOf` 看的是**整个函数体** ⇒ ★ 一个「★ 按路径分派 ★」的 handler
//	  ★ 会把**所有分支**的 callee 都算进去 ★
//	★ ⇒ ★ 于是「★ 归属核对 ★」变成**路径盲**的 ⇒ ★
//	  ★ 「★ 这个来源服务哪条路由 ★」的答案**与路径无关** ★
//	★ ⇒ ⇒ ★ 而多叶子分发器（★ `handleModelIntegrity` 有 4 个叶子 ★）★
//	  ★ ⇒ ★ 它的**每个**叶子都被判为服务**每一条**路由 ★
//	★ ⇒ ⇒ ★ 于是「★ 一个多叶子分发器最多只能登记一个叶子 ★」★
//	  （★ 登记第二个叶子 ⇒ ★ 它进入来源宇宙 ⇒ ★ 兄弟登记全部当场变红 ★）★
//
// ★★★ **★ 为什么复用 `pruneFuncForPath`（★ 而不另写一套 ★）★★★：
//
//	★ C9 的**形状**判定**已经**用这条裁剪机按路径裁剪（★ `contractSourceShapes` ★）★
//	★ ⇒ ★ 若归属判定**另写一套**分支感知 ⇒ ★ 两条判据对**同一个 handler**
//	  ★ 会给出**不同**的分支结论 ⇒ ★ **同源破口** ★
//	★ ⇒ ⇒ ★ 所以这里**必须**走同一条裁剪机（★ 「Single Source of Truth」★）
//
// ★★★ **★ 口径：★ 判不了的分支**两臂都留**（★ 与形状层逐字一致 ★）★★★：
//
//	★ 裁剪机对「★ 判不了 ★」的条件**保留 if／switch 节点**（★ 不拍平 ★）★
//	★ ⇒ ★ 这里看到的 callee 集合会**偏宽** ⇒ ★ 归属判定**偏保守** ★
//	★ ⇒ ★ 偏保守的方向是「★ 多算归属 ★」⇒ ★ 不会把真归属**判没** ★
//	★ ⇒ ★ ⇒ ★ 不会产生**假红** ★★（★ 假红会让人无理由地改登记 ★）
func calleesOfScoped(src, caller string, scope pathRequest) map[string]bool {
	out := map[string]bool{}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return out
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == caller && d.Body != nil {
			fn = d
			break
		}
	}
	if fn == nil {
		return out
	}
	// ★ **按路径裁剪函数体**（★ 与形状层同一条裁剪机 ★）★★
	kept := pruneFuncForPath(fn, scope)
	ast.Inspect(&ast.BlockStmt{List: kept}, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := call.Fun.(type) {
		case *ast.SelectorExpr:
			if f.Sel != nil {
				out[f.Sel.Name] = true
			}
		case *ast.Ident:
			out[f.Name] = true
		}
		return true
	})
	return out
}

// calleesOf 解析一份 Go 源码、★ 返回某个函数**直接调用到**的函数名集合（★ 含方法调用 ★）。
//
// ★★★ **★ 为什么要有这个集合版（★ L257 轮 ★）★★★：
//
//	★ 旧口径只有 `goCallsFunc(src, caller, callee)`（★ **一问一答** ★）★
//	★ ⇒ ★ 同一个 caller 被问 N 次就要**解析 N 次** ⇒ ★ 「来源宇宙」判定下 ⇒ ★ 8,645 次解析 ★
//	★ ⇒ ★ 改成「**一次解析、★ 取全集**」⇒ ★ 缓存下来 ⇒ ★ 复用 N 次 ★
//	★ ⇒ ★ ⇒ ★ **一份实现、★ 两种问法**（★ `goCallsFunc` 变成它的一行包装 ★）★★
//
// ★★★ **★ 为什么只跟「直接调用」（★ 而不做完整调用图 ★）★★★：
//
//	★ 登记的 Go 来源与路由 handler 的关系只有两种（★ 实测全仓形态 ★）：
//	  ★ ① **它就是 handler**（★ `handleMemoraStatus` ★）★
//	  ★ ② **handler 直接调它**（★ 子路由分发形态：★ `handleProxyNodes` → `healthCheckProxyNode` ★）★
//	★ ⇒ ⇒ ★ 直接调用**足够覆盖**、★ 且**不会因为深层调用而误判归属** ★
//	★ ⇒ ⇒ ★ 跟完整调用图（★ 成本高、★ 误判面大 ★）相比是**更保守**的选择 ★
func calleesOf(src, caller string) map[string]bool {
	out := map[string]bool{}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return out
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == caller && d.Body != nil {
			fn = d
			break
		}
	}
	if fn == nil {
		return out
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := call.Fun.(type) {
		case *ast.SelectorExpr:
			if f.Sel != nil {
				out[f.Sel.Name] = true
			}
		case *ast.Ident:
			out[f.Name] = true
		}
		return true
	})
	return out
}

// goCallsFunc 判断某份源码里、★ caller 是否**直接调用** callee（★ 一问一答的包装 ★）。
//
// ★ ★★ **★ 它现在是 `calleesOf` 的一行包装（★ L257 轮 ★）★★：
//
//	★ ⇒ ★ **只有一份 AST 提取实现**（★ 沿「Canonical Implementation」★）
//	★ ⇒ ★ 集合版可被缓存、★ 一问一答版语义**逐字不变** ★
func goCallsFunc(src, caller, callee string) bool {
	return calleesOf(src, caller)[callee]
}
