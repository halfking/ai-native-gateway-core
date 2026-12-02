package frontendcontractguard

// pathresolve.go —— ★「端点路径 ⇒ 实际响应写入者」的解析器（★ L231 轮 ★）。
//
// ★★★ **★ 它补的是哪块缺口（★ L230 轮量具实测出来的 ★）★★★：
//
//	★ 字段层量具的调用点里有 **102 个落在「路径分发器」上** ★
//	★ （★ 17 个真实 handler：★ `handleModelIntegrity`／★ `handleFormatAnomalySubrouter`／
//	★   ★ `handleUsageTrendV2`／★ `handleUsers`／★ … ★）★
//	★ ⇒ ★ 这些端点的响应形状**按路径不同** ⇒ ★ 「路由 ⇒ handler」派生出来的形状**是分发器自己** ★
//	★ ⇒ ★ 拿它去比某个端点的声明 ⇒ ★ **必然假阳** ★
//	★ ⇒ ★ 所以上一轮把它们整批剔出判域 ⇒ ★ **约九成端点仍在门外** ★
//
// ★★★ **★ 本文件的解法（★ 「路径 ⇒ 分支 ⇒ 写入者」 ★）★★★：
//
//	★ ① 前端路径模板里的 `${…}` ⇒ ★ 该段是**通配段**（★ 长度不定、★ 但**不含 "/"** ★）★
//	★ ② 在分发器体内**逐语句求值**路径派生表达式
//	★   （★ `TrimPrefix`／`Trim`／`TrimSuffix`／`Split`／`SplitN`／`Join`／
//	★     ★ `HasSuffix`／`HasPrefix`／`Contains`／★ 切片／★ 下标／★ `len` ★）★
//	★ ③ 用求值结果**裁剪分支**（★ 只保留该路径下**可能执行**的语句 ★）★
//	★ ④ 裁剪后的函数体**复用既有形状提取器** ⇒ ★ 「本分支自己写响应」与
//	★   ★ 「本分支委托给叶子函数」**两种形态都自动覆盖** ★
//
// ★★★ **★ 诚实边界（★ 不许把「判不了」读成「对」 ★）★★★：
//
//	★ ① **通配段不含 "/"** 是**本轮的口径假设**（★ 现实里 id 不会带斜杠 ★）★
//	★   ⇒ ★ 若某端点的 id 真含 "/" ⇒ ★ 分支判定可能错位 ⇒ ★ 该形态在仓内**不存在**（★ 可实测 ★）★
//	★ ② **判不了的分支一律保留**（★ 不猜 ★）⇒ ★ 形状退化成「多形状」★
//	★   ⇒ ★ 量具**不判**「必填越界」（★ 沿 L227 轮的既有口径 ★）★
//	★ ③ 本文件**只做形状派生** ⇒ ★ 它**从不判红** ⇒ ★ 代价是「量具少报」★
//	★   （★ 真正的判决在 C9／C11 门侧 ★）★

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// ══════════════════════════════════════════════════════════════════════
// 一、路径模式（★ 「字面文本 ／ 通配段」的序列 ★）
// ══════════════════════════════════════════════════════════════════════

// piece 是一个字符串模式的片段：要么全是已知文本、★ 要么整段未知（★ 通配 ★）。
type piece struct {
	// text 是已知文本（★ wild 为 true 时无意义 ★）。
	text string
	// wild 为 true ⇒ ★ 该处内容**完全未知**（★ 长度不定、★ 但**不含 "/"** ★）。
	wild bool
}

// strPat 是一个「可能含通配段」的字符串模式。
type strPat []piece

// literalText 返回模式的**全已知**文本（★ 含通配 ⇒ 返回 false ★）。
func (s strPat) literalText() (string, bool) {
	var b strings.Builder
	for _, p := range s {
		if p.wild {
			return "", false
		}
		b.WriteString(p.text)
	}
	return b.String(), true
}

// hasWild 判断模式里有没有通配段。
func (s strPat) hasWild() bool {
	for _, p := range s {
		if p.wild {
			return true
		}
	}
	return false
}

// strPatOfPath 把「前端路径模板」建成模式（★ 含 `${…}` 的段 ⇒ 通配 ★）。
//
// ★★★ **★ 为什么通配是「整段」的（★ 而不是一个字符 ★）★★★：
//
//	★ 前端把 id 插到路径的**一个段**里 ⇒ ★ 服务端看到的也是**一个段** ★
//	★ ⇒ ★ 该段的**长度**不定、★ 但**内容里不会有 "/"**（★ 否则就变成两段了 ★）★
//	★ ⇒ ★ 所以「通配段」这个抽象是**贴住现实**的、★ 不是保守近似 ★
//
// ★ ★★ **查询串必须先剥掉**（★ 否则 `${qs}` 会被当成路径段 ★）★★
// ★ ⇒ ★ 剥离口径见 `stripQueryTemplate` ★
func strPatOfPath(path string) strPat {
	segs := strings.Split(path, "/")
	out := make(strPat, 0, len(segs)*2)
	for i, seg := range segs {
		if i > 0 {
			out = append(out, piece{text: "/"})
		}
		if seg == "" {
			continue
		}
		if strings.Contains(seg, "${") {
			out = append(out, piece{wild: true})
			continue
		}
		out = append(out, piece{text: seg})
	}
	return out
}

// ══════════════════════════════════════════════════════════════════════
// 二、模式上的字符串运算（★ 语义与 `strings` 包逐字对齐 ★）
// ══════════════════════════════════════════════════════════════════════

// consumeFront 消耗模式开头的 len(lit) 个字符（★ Go 的 `s[len(lit):]` 语义 ★）。
//
// ★ 返回 (剩余模式, 是否匹配, 是否判得了) ★：
//
//	★ 「匹配」＝ ★ 前 len(lit) 个字符**确实**是 lit ★
//	★ 「判得了」＝ ★ **没有**通配段挡在前面（★ 有 ⇒ 可能匹配也可能不匹配 ★）★
func consumeFront(s strPat, lit string) (rest strPat, matched, known bool) {
	rest = append(strPat{}, s...)
	off := 0
	for off < len(lit) {
		if len(rest) == 0 {
			// ★ 模式比字面量短 ⇒ ★ 确定不匹配 ★
			return s, false, true
		}
		p := rest[0]
		if p.wild {
			// ★ 通配段挡在前面 ⇒ ★ 判不了（★ 可能匹配也可能不匹配 ★）★
			return s, false, false
		}
		room := len(lit) - off
		take := len(p.text)
		if take > room {
			take = room
		}
		if p.text[:take] != lit[off:off+take] {
			return s, false, true
		}
		if take == len(p.text) {
			off += take
			rest = rest[1:]
			continue
		}
		p.text = p.text[take:]
		rest[0] = p
		off += take
	}
	return rest, true, true
}

// consumeBack 消耗模式末尾的 len(lit) 个字符（★ Go 的 `s[:len(s)-n]` 语义 ★）。
func consumeBack(s strPat, lit string) (rest strPat, matched, known bool) {
	rest = append(strPat{}, s...)
	off := len(lit)
	for off > 0 {
		if len(rest) == 0 {
			// ★ 模式比字面量短 ⇒ ★ 确定不匹配 ★
			return s, false, true
		}
		last := rest[len(rest)-1]
		if last.wild {
			// ★ 通配段挡在后面 ⇒ ★ 判不了 ★
			return s, false, false
		}
		room := off
		take := len(last.text)
		if take > room {
			take = room
		}
		if last.text[len(last.text)-take:] != lit[off-take:off] {
			return s, false, true
		}
		if take == len(last.text) {
			off -= take
			rest = rest[:len(rest)-1]
			continue
		}
		last.text = last.text[:len(last.text)-take]
		rest[len(rest)-1] = last
		off -= take
	}
	return rest, true, true
}

// trimPrefixStr 实现 `strings.TrimPrefix` 的语义（★ 不匹配就原样返回 ★）。
//
// ★ ★★ **通配段在开头时**（★ `TrimPrefix` 拿不到确定结果 ★）★★
// ★ ⇒ ★ 判不了 ⇒ ★ 返回 (s, false) ★
func trimPrefixStr(s strPat, lit string) (strPat, bool) {
	rest, matched, known := consumeFront(s, lit)
	if !known {
		return s, false
	}
	if !matched {
		return s, true
	}
	return rest, true
}

// trimSuffixStr 实现 `strings.TrimSuffix` 的语义。
//
// ★ ★★ **通配段在末尾时**（★ `TrimSuffix` 拿不到确定结果 ★）★★
// ★ ⇒ ★ 判不了 ⇒ ★ 返回 (s, false) ★
func trimSuffixStr(s strPat, lit string) (strPat, bool) {
	rest, matched, known := consumeBack(s, lit)
	if !known {
		return s, false
	}
	if !matched {
		return s, true
	}
	return rest, true
}

// trimSlashes 实现 `strings.Trim(s, "/")` 的语义。
//
// ★ ★★ **只支持 cutset 为 "/"**（★ 仓内实测只有这一种 ★）★★
//
// ★ ★★ **通配段不受影响**（★ 通配不含 "/"、★ 所以它既不是前导也不是尾随的 "/" ★）★★
func trimSlashes(s strPat) strPat {
	rest := append(strPat{}, s...)
	for len(rest) > 0 && !rest[0].wild && strings.HasPrefix(rest[0].text, "/") {
		rest[0].text = rest[0].text[1:]
		if rest[0].text == "" {
			rest = rest[1:]
		}
	}
	for len(rest) > 0 && !rest[len(rest)-1].wild &&
		strings.HasSuffix(rest[len(rest)-1].text, "/") {
		last := rest[len(rest)-1]
		last.text = last.text[:len(last.text)-1]
		if last.text == "" {
			rest = rest[:len(rest)-1]
		} else {
			rest[len(rest)-1] = last
		}
	}
	return rest
}

// splitStr 实现 `strings.Split(s, "/")` 的语义（★ 保留空段 ★）。
//
// ★ ★★ **通配段不会被切开**（★ 因为它不含 "/" ★）★ ★★
func splitStr(s strPat) []strPat {
	var out []strPat
	cur := strPat{}
	flush := func() {
		out = append(out, cur)
		cur = strPat{}
	}
	for _, p := range s {
		if p.wild {
			cur = append(cur, p)
			continue
		}
		parts := strings.Split(p.text, "/")
		for i, t := range parts {
			if i > 0 {
				flush()
			}
			if t != "" {
				cur = append(cur, piece{text: t})
			}
		}
	}
	flush()
	return out
}

// splitNStr 实现 `strings.SplitN(s, "/", n)` 的语义。
//
// ★ n ≤ 0 ⇒ ★ 与 `strings.Split` 同义（★ Go 的语义 ★）★
// ★ n > 0 ⇒ ★ 前 n-1 段照切、★ 最后一段是**余下的全部**（★ 用 "/" 连起来 ★）★
func splitNStr(s strPat, n int) []strPat {
	segs := splitStr(s)
	if n <= 0 || len(segs) <= n {
		return segs
	}
	out := make([]strPat, 0, n)
	out = append(out, segs[:n-1]...)
	tail := strPat{}
	for i := n - 1; i < len(segs); i++ {
		if i > n-1 {
			tail = append(tail, piece{text: "/"})
		}
		tail = append(tail, segs[i]...)
	}
	return append(out, tail)
}

// joinStrs 实现 `strings.Join(list, "/")` 的语义。
func joinStrs(list []strPat) strPat {
	out := strPat{}
	for i, seg := range list {
		if i > 0 {
			out = append(out, piece{text: "/"})
		}
		out = append(out, seg...)
	}
	return out
}

// hasSuffixStr 判断模式是否以 lit 结尾（★ 返回 (结果, 是否判得了) ★）。
//
// ★★★ **★ 判得不了的两种情形（★ 口径 ★）★★★：
//
//	★ ① **尾部撞上通配段** ⇒ ★ 不知道通配内容 ⇒ ★ 判不了 ★
//	★ ② **尾部已知文本比 lit 短** ⇒ ★ 要匹配就得**跨过通配段** ⇒ ★ 判不了 ★
func hasSuffixStr(s strPat, lit string) (bool, bool) {
	if lit == "" {
		return true, true
	}
	acc := ""
	for i := len(s) - 1; i >= 0; i-- {
		p := s[i]
		if p.wild {
			return false, false
		}
		acc = p.text + acc
		if len(acc) >= len(lit) {
			return strings.HasSuffix(acc, lit), true
		}
	}
	// ★ 整个模式比 lit 短 ⇒ ★ 确定不是后缀 ★
	return false, true
}

// containsStr 判断模式是否含 lit（★ 返回 (结果, 是否判得了) ★）。
//
// ★ ★★ **通配段的存在 ⇒ ★ 一般判不了 ★
// ★ **唯一例外**：★ 模式**只有一个通配段**、★ 而 lit **含 "/"** ★
// ★   ⇒ ★ 通配内容不含 "/" ⇒ ★ 一定不含 lit ⇒ ★ **确定为假** ★
func containsStr(s strPat, lit string) (bool, bool) {
	if lit == "" {
		return true, true
	}
	if !s.hasWild() {
		text, _ := s.literalText()
		return strings.Contains(text, lit), true
	}
	if len(s) == 1 && s[0].wild && strings.Contains(lit, "/") {
		return false, true
	}
	return false, false
}

// ══════════════════════════════════════════════════════════════════════
// 三、三值比较（★ 真 ／ 假 ／ 判不了 ★）
// ══════════════════════════════════════════════════════════════════════

// tri 是三值逻辑结果。
type tri int

const (
	// triUnknown 是「判不了」（★ 通配挡路 ★）。
	triUnknown tri = iota
	// triTrue 是「确定为真」。
	triTrue
	// triFalse 是「确定为假」。
	triFalse
)

// cmpStrLit 把模式与字面量比（★ 返回三值 ★）。
//
// ★★★ **★ 三值口径（★ 关键 ★）★★★：
//
//	★ **逐字符对齐已知文本** ★
//	  ★ 已知文本对不上 ⇒ ★ **确定为假**（★ 假红风险为零 ★）★
//	  ★ 字面量先耗尽、★ 模式还有内容 ⇒ ★ **确定为假**（★ 模式文本更长 ★）★
//	  ★ 撞上通配段、★ 而字面量还有剩余 ⇒ ★ **判不了**（★ 通配内容可能补上 ★）★
func cmpStrLit(s strPat, lit string) tri {
	rest := s
	off := 0
	for off < len(lit) {
		if len(rest) == 0 {
			// ★ 模式比字面量短 ⇒ ★ 确定为假 ★
			return triFalse
		}
		p := rest[0]
		if p.wild {
			// ★ 撞上通配 ⇒ ★ 判不了（★ 通配可能补齐剩余字符、★ 也可能不补 ★）★
			return triUnknown
		}
		room := len(lit) - off
		take := len(p.text)
		if take > room {
			take = room
		}
		if p.text[:take] != lit[off:off+take] {
			return triFalse
		}
		if take == len(p.text) {
			off += take
			rest = rest[1:]
			continue
		}
		p.text = p.text[take:]
		rest[0] = p
		off += take
	}
	// ★ 字面量已耗尽 ★
	if len(rest) == 0 {
		return triTrue
	}
	if rest[0].wild {
		// ★ 剩下的只有通配 ⇒ ★ 它可能为空 ⇒ ★ 判不了 ★
		return triUnknown
	}
	// ★ 剩下的全是已知文本 ⇒ ★ 模式更长 ⇒ ★ 确定为假 ★
	return triFalse
}

// triNot 取反（★ 判不了仍是判不了 ★）。
func triNot(t tri) tri {
	switch t {
	case triTrue:
		return triFalse
	case triFalse:
		return triTrue
	default:
		return triUnknown
	}
}

// triAnd 求与（★ 经典三值逻辑 ★）。
func triAnd(a, b tri) tri {
	if a == triFalse || b == triFalse {
		return triFalse
	}
	if a == triTrue && b == triTrue {
		return triTrue
	}
	return triUnknown
}

// triOr 求或（★ 经典三值逻辑 ★）。
func triOr(a, b tri) tri {
	if a == triTrue || b == triTrue {
		return triTrue
	}
	if a == triFalse && b == triFalse {
		return triFalse
	}
	return triUnknown
}

// ══════════════════════════════════════════════════════════════════════
// 四、路径请求上下文与表达式求值
// ══════════════════════════════════════════════════════════════════════

// pathRequest 是一次「具体请求」的上下文（★ 路径 + 方法 ★）。
type pathRequest struct {
	// path 是前端路径模板（★ 含 `${…}` ⇒ 通配段 ★、★ 已剥查询串 ★）。
	path string
	// method 是 HTTP 方法（★ 空串＝未知 ★）。
	method string
}

// pathEnv 是「局部变量 ⇒ 已求值结果」的环境。
type pathEnv struct {
	vals map[string]pathValue
}

func newPathEnv() *pathEnv {
	return &pathEnv{vals: map[string]pathValue{}}
}

// valKind 是求值结果的类别。
type valKind int

const (
	// valNone 是「没有值」。
	valNone valKind = iota
	// valStr 是字符串（★ 含模式 ★）。
	valStr
	// valList 是字符串列表（★ `strings.Split` 的结果 ★）。
	valList
	// valInt 是整数（★ `len` 的结果 ★）。
	valInt
	// valBool 是布尔（★ 比较的结果 ★）。
	valBool
)

// pathValue 是一个已求值的表达式结果。
type pathValue struct {
	kind valKind
	str  strPat
	list []strPat
	num  int
	b    bool
}

// httpMethodByName 是 `http.MethodGet` 这类常量名 ⇒ 方法字面量。
var httpMethodByName = map[string]string{
	"MethodGet":     "GET",
	"MethodHead":    "HEAD",
	"MethodPost":    "POST",
	"MethodPut":     "PUT",
	"MethodPatch":   "PATCH",
	"MethodDelete":  "DELETE",
	"MethodConnect": "CONNECT",
	"MethodOptions": "OPTIONS",
	"MethodTrace":   "TRACE",
}

// evalExpr 对一个表达式求值（★ 求不出来 ⇒ 返回 false ★）。
func (e *pathEnv) evalExpr(expr ast.Expr, req pathRequest) (pathValue, bool) {
	switch ex := expr.(type) {
	case *ast.BasicLit:
		if ex.Kind == token.INT {
			// ★ 整数字面量（★ `parts[0]` 的下标、★ `len(parts) == 1` 的右值 ★）★★
			n, err := strconv.Atoi(ex.Value)
			if err != nil {
				return pathValue{}, false
			}
			return pathValue{kind: valInt, num: n}, true
		}
		if ex.Kind != token.STRING {
			return pathValue{}, false
		}
		text, err := strconv.Unquote(ex.Value)
		if err != nil {
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: strPat{{text: text}}}, true

	case *ast.ParenExpr:
		return e.evalExpr(ex.X, req)

	case *ast.Ident:
		if v, ok := e.vals[ex.Name]; ok {
			return v, true
		}
		switch ex.Name {
		case "true":
			return pathValue{kind: valBool, b: true}, true
		case "false":
			return pathValue{kind: valBool, b: false}, true
		}
		return pathValue{}, false

	case *ast.UnaryExpr:
		if ex.Op == token.NOT {
			v, ok := e.evalExpr(ex.X, req)
			if !ok || v.kind != valBool {
				return pathValue{}, false
			}
			return pathValue{kind: valBool, b: !v.b}, true
		}
		// ★ 取地址（★ `&SomeStruct{}` ★）⇒ ★ 里面的字段判不了 ⇒ ★ 保守 ★
		return pathValue{}, false

	case *ast.SelectorExpr:
		// ★ `r.URL.Path` ⇒ ★ 请求路径 ★
		if inner, ok := ex.X.(*ast.SelectorExpr); ok {
			if id, ok := inner.X.(*ast.Ident); ok && id.Name == "r" && inner.Sel.Name == "URL" {
				switch ex.Sel.Name {
				case "Path":
					return pathValue{kind: valStr, str: strPatOfPath(req.path)}, true
				case "RawPath", "RequestURI", "EscapedPath":
					return pathValue{}, false
				}
			}
		}
		// ★ `r.Method` ⇒ ★ 请求方法 ★
		if id, ok := ex.X.(*ast.Ident); ok && id.Name == "r" && ex.Sel.Name == "Method" {
			if req.method == "" {
				return pathValue{}, false
			}
			return pathValue{kind: valStr, str: strPat{{text: req.method}}}, true
		}
		// ★ `http.MethodGet` 这类常量 ★
		if name, ok := selectorConstName(ex); ok {
			if m, known := httpMethodByName[name]; known {
				return pathValue{kind: valStr, str: strPat{{text: m}}}, true
			}
		}
		return pathValue{}, false

	case *ast.IndexExpr:
		base, ok := e.evalExpr(ex.X, req)
		if !ok || base.kind != valList {
			return pathValue{}, false
		}
		idx, ok := e.evalExpr(ex.Index, req)
		if !ok || idx.kind != valInt {
			return pathValue{}, false
		}
		if idx.num < 0 || idx.num >= len(base.list) {
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: base.list[idx.num]}, true

	case *ast.SliceExpr:
		base, ok := e.evalExpr(ex.X, req)
		if !ok {
			return pathValue{}, false
		}
		low, ok := e.evalExpr(ex.Low, req)
		if !ok || low.kind != valInt {
			return pathValue{}, false
		}
		switch base.kind {
		case valStr:
			// ★ `s[n:]` ⇒ ★ 砍掉前 n 个字符 ★
			cut := cutFrontByLen(base.str, low.num)
			if cut == nil {
				return pathValue{}, false
			}
			return pathValue{kind: valStr, str: cut}, true
		case valList:
			if low.num < 0 || low.num > len(base.list) {
				return pathValue{}, false
			}
			return pathValue{kind: valList, list: base.list[low.num:]}, true
		}
		return pathValue{}, false

	case *ast.BinaryExpr:
		return e.evalBinary(ex, req)

	case *ast.CallExpr:
		return e.evalCall(ex, req)
	}
	return pathValue{}, false
}

// cutFrontByLen 砍掉模式开头的 n 个字符（★ Go 的 `s[n:]` 语义 ★）。
//
// ★ 砍点落在通配段里 ⇒ ★ 判不了 ⇒ ★ 返回 nil ★
func cutFrontByLen(s strPat, n int) strPat {
	if n <= 0 {
		return s
	}
	rest := append(strPat{}, s...)
	for n > 0 {
		if len(rest) == 0 {
			return nil
		}
		p := rest[0]
		if p.wild {
			return nil
		}
		if len(p.text) <= n {
			n -= len(p.text)
			rest = rest[1:]
			continue
		}
		p.text = p.text[n:]
		rest[0] = p
		n = 0
	}
	return rest
}

// evalBinary 求值一个二元表达式（★ 只处理字符串拼接与比较 ★）。
func (e *pathEnv) evalBinary(ex *ast.BinaryExpr, req pathRequest) (pathValue, bool) {
	switch ex.Op {
	case token.ADD:
		l, okL := e.evalExpr(ex.X, req)
		r, okR := e.evalExpr(ex.Y, req)
		if !okL || !okR || l.kind != valStr || r.kind != valStr {
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: append(append(strPat{}, l.str...), r.str...)}, true
	case token.EQL, token.NEQ:
		l, okL := e.evalExpr(ex.X, req)
		r, okR := e.evalExpr(ex.Y, req)
		if !okL || !okR {
			return pathValue{}, false
		}
		t := cmpValues(l, r)
		if t == triUnknown {
			return pathValue{}, false
		}
		eq := t == triTrue
		if ex.Op == token.NEQ {
			eq = !eq
		}
		return pathValue{kind: valBool, b: eq}, true
	}
	return pathValue{}, false
}

// cmpValues 比较两个已求值结果（★ 返回三值 ★）。
func cmpValues(l, r pathValue) tri {
	switch {
	case l.kind == valStr && r.kind == valStr:
		if !l.str.hasWild() && !r.str.hasWild() {
			lt, _ := l.str.literalText()
			rt, _ := r.str.literalText()
			if lt == rt {
				return triTrue
			}
			return triFalse
		}
		// ★ 一边有通配 ⇒ ★ 拿字面量去比（★ 谁是字面量就用谁 ★）★★
		if rt, ok := r.str.literalText(); ok {
			return cmpStrLit(l.str, rt)
		}
		if lt, ok := l.str.literalText(); ok {
			return cmpStrLit(r.str, lt)
		}
		return triUnknown
	case l.kind == valInt && r.kind == valInt:
		if l.num == r.num {
			return triTrue
		}
		return triFalse
	case l.kind == valBool && r.kind == valBool:
		if l.b == r.b {
			return triTrue
		}
		return triFalse
	}
	return triUnknown
}

// evalCall 求值一个函数调用（★ 只支持 `strings` 包里的少数几个 ＋ 内建 `len` ★）。
func (e *pathEnv) evalCall(ex *ast.CallExpr, req pathRequest) (pathValue, bool) {
	// ★ 内建 `len`（★ `len("/api/keys/")`／★ `len(parts)` ★）★★
	if id, ok := ex.Fun.(*ast.Ident); ok && id.Name == "len" && len(ex.Args) == 1 {
		v, ok := e.evalExpr(ex.Args[0], req)
		if !ok {
			return pathValue{}, false
		}
		switch v.kind {
		case valList:
			return pathValue{kind: valInt, num: len(v.list)}, true
		case valStr:
			text, known := v.str.literalText()
			if !known {
				return pathValue{}, false
			}
			return pathValue{kind: valInt, num: len(text)}, true
		}
		return pathValue{}, false
	}

	sel, ok := ex.Fun.(*ast.SelectorExpr)
	if !ok {
		return pathValue{}, false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "strings" {
		return pathValue{}, false
	}
	argStr := func(i int) (strPat, bool) {
		if i >= len(ex.Args) {
			return nil, false
		}
		v, ok := e.evalExpr(ex.Args[i], req)
		if !ok || v.kind != valStr {
			return nil, false
		}
		return v.str, true
	}
	argInt := func(i int) (int, bool) {
		if i >= len(ex.Args) {
			return 0, false
		}
		v, ok := e.evalExpr(ex.Args[i], req)
		if !ok || v.kind != valInt {
			return 0, false
		}
		return v.num, true
	}
	switch sel.Sel.Name {
	case "TrimPrefix":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		lit, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := lit.literalText()
		if !known {
			return pathValue{}, false
		}
		out, ok2 := trimPrefixStr(s, text)
		if !ok2 {
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: out}, true

	case "TrimSuffix":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		lit, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := lit.literalText()
		if !known {
			return pathValue{}, false
		}
		out, ok2 := trimSuffixStr(s, text)
		if !ok2 {
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: out}, true

	case "Trim":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		cut, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := cut.literalText()
		if !known || text != "/" {
			// ★ 只支持 cutset 为 "/"（★ 仓内实测只有这一种 ★）★
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: trimSlashes(s)}, true

	case "Split":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		sep, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := sep.literalText()
		if !known || text != "/" {
			return pathValue{}, false
		}
		return pathValue{kind: valList, list: splitStr(s)}, true

	case "SplitN":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		sep, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := sep.literalText()
		if !known || text != "/" {
			return pathValue{}, false
		}
		n, ok := argInt(2)
		if !ok {
			return pathValue{}, false
		}
		return pathValue{kind: valList, list: splitNStr(s, n)}, true

	case "Join":
		if len(ex.Args) != 2 {
			return pathValue{}, false
		}
		base, ok := e.evalExpr(ex.Args[0], req)
		if !ok || base.kind != valList {
			return pathValue{}, false
		}
		sep, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := sep.literalText()
		if !known || text != "/" {
			return pathValue{}, false
		}
		return pathValue{kind: valStr, str: joinStrs(base.list)}, true

	case "HasSuffix":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		lit, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := lit.literalText()
		if !known {
			return pathValue{}, false
		}
		got, decidable := hasSuffixStr(s, text)
		if !decidable {
			return pathValue{}, false
		}
		return pathValue{kind: valBool, b: got}, true

	case "HasPrefix":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		lit, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := lit.literalText()
		if !known {
			return pathValue{}, false
		}
		_, matched, decidable := consumeFront(s, text)
		if !decidable {
			return pathValue{}, false
		}
		return pathValue{kind: valBool, b: matched}, true

	case "Contains":
		s, ok := argStr(0)
		if !ok {
			return pathValue{}, false
		}
		lit, ok := argStr(1)
		if !ok {
			return pathValue{}, false
		}
		text, known := lit.literalText()
		if !known {
			return pathValue{}, false
		}
		got, decidable := containsStr(s, text)
		if !decidable {
			return pathValue{}, false
		}
		return pathValue{kind: valBool, b: got}, true
	}
	return pathValue{}, false
}

// evalGuard 求值一个条件（★ 返回三值 ★）。
func (e *pathEnv) evalGuard(expr ast.Expr, req pathRequest) tri {
	switch ex := expr.(type) {
	case *ast.ParenExpr:
		return e.evalGuard(ex.X, req)

	case *ast.UnaryExpr:
		if ex.Op == token.NOT {
			return triNot(e.evalGuard(ex.X, req))
		}
		return triUnknown

	case *ast.BinaryExpr:
		switch ex.Op {
		case token.LAND:
			return triAnd(e.evalGuard(ex.X, req), e.evalGuard(ex.Y, req))
		case token.LOR:
			return triOr(e.evalGuard(ex.X, req), e.evalGuard(ex.Y, req))
		case token.EQL, token.NEQ:
			l, okL := e.evalExpr(ex.X, req)
			r, okR := e.evalExpr(ex.Y, req)
			if !okL || !okR {
				return triUnknown
			}
			t := cmpValues(l, r)
			if t == triUnknown {
				return triUnknown
			}
			eq := t == triTrue
			if ex.Op == token.NEQ {
				eq = !eq
			}
			if eq {
				return triTrue
			}
			return triFalse
		}
		return triUnknown

	case *ast.CallExpr:
		v, ok := e.evalExpr(ex, req)
		if !ok || v.kind != valBool {
			return triUnknown
		}
		if v.b {
			return triTrue
		}
		return triFalse

	case *ast.Ident:
		v, ok := e.vals[ex.Name]
		if !ok || v.kind != valBool {
			return triUnknown
		}
		if v.b {
			return triTrue
		}
		return triFalse
	}
	return triUnknown
}

// ══════════════════════════════════════════════════════════════════════
// 五、分支裁剪（★ 「路径 ⇒ 具体分支 ⇒ 保留哪些语句」★）
// ══════════════════════════════════════════════════════════════════════

// pruneStmts 按请求路径裁剪一段语句（★ 只保留该路径下**可能执行**的语句 ★）。
//
// ★★★ **★ 裁剪口径（★ 三条 ★）★★★：
//
//	★ ① 条件**确定为真** ⇒ ★ 只留 then 臂 ★
//	★ ② 条件**确定为假** ⇒ ★ 只留 else 臂（★ 没有 else ⇒ ★ 什么都不留 ★）★
//	★ ③ 条件**判不了** ⇒ ★ **两臂都留**（★ 不猜 ★）★ ⇒ ★ 形状退化成「多形状」★
//
// ★★★ **★ 控制流终止（★ 本轮踩到的第二个坑 ★）★★★：
//
//	★ 被选中的分支里常有 `return`（★ 子路由分发的标准写法 ★）★
//	★ ⇒ ★ **它之后的语句不可达** ⇒ ★ 若不裁掉 ⇒ ★ 那些语句里的
//	★   ★ `writeJSON`（★ 属于**别的**分支 ★）会被算进形状 ⇒ ★ **形状污染** ★
//	★ ⇒ ★ 所以裁剪必须**传播终止状态** ★
//
// ★★★ **★ 保真原则（★ L238 轮 ★）★★★：
//
//	★ **判不了的分支不许被拍平**（★ 拍平 ⇒ ★ 条件写变成必然写 ⇒ ★ **假绿** ★）★
//	★ ⇒ ★ `if` 判不了 ⇒ ★ **保留 if 节点**（★ 两臂都在、★ 但结构保留 ★）★
//	★ ⇒ ★ `switch` 判不了 ⇒ ★ **保留 switch 节点**（★ 全部 clause 都在 ★）★
//	★ ⇒ ★ `for`／`range` ⇒ ★ **保留循环节点**（★ 拍成块 ⇒ ★ 循环写变成必然写 ★）★
func pruneStmts(stmts []ast.Stmt, env *pathEnv, req pathRequest) []ast.Stmt {
	out, _ := pruneStmtsFlow(stmts, env, req)
	return out
}

// pruneStmtsFlow 裁剪一段语句（★ 返回 (保留下来的语句, 是否终止) ★）。
//
// ★ 「终止」＝ ★ 该段语句**必然结束当前函数**（★ `return` ★）★
func pruneStmtsFlow(stmts []ast.Stmt, env *pathEnv, req pathRequest) ([]ast.Stmt, bool) {
	var out []ast.Stmt
	for _, stmt := range stmts {
		kept, terminated := pruneStmtFlow(stmt, env, req)
		out = append(out, kept...)
		if terminated {
			// ★ 终止 ⇒ ★ 后续语句不可达 ⇒ ★ 全部丢掉 ★
			return out, true
		}
	}
	return out, false
}

// pruneStmtFlow 裁剪一条语句（★ 返回 (保留下来的语句, 是否终止) ★）。
func pruneStmtFlow(stmt ast.Stmt, env *pathEnv, req pathRequest) ([]ast.Stmt, bool) {
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		env.recordAssign(s, req)
		return []ast.Stmt{s}, false

	case *ast.DeclStmt:
		if gd, ok := s.Decl.(*ast.GenDecl); ok {
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						env.assign(name.Name, vs.Values[i], req)
					}
				}
			}
		}
		return []ast.Stmt{s}, false

	case *ast.ReturnStmt:
		return []ast.Stmt{s}, true

	case *ast.IfStmt:
		if s.Init != nil {
			if as, ok := s.Init.(*ast.AssignStmt); ok {
				env.recordAssign(as, req)
			}
		}
		switch env.evalGuard(s.Cond, req) {
		case triTrue:
			// ★ 条件**确定为真** ⇒ ★ 只留 then 臂（★ 拍平是安全的：★ 条件已确定 ★）★
			return pruneStmtsFlow(s.Body.List, env, req)
		case triFalse:
			if s.Else == nil {
				return nil, false
			}
			return pruneElseFlow(s.Else, env, req)
		default:
			// ★★★ **★ 判不了 ⇒ ★ **保留 if 结构**（★ 不许拍平 ★）★★ ★
			//
			//	★ **拍平会把「条件写」变成「必然写」**（★ 这是本轮抓到的真缺陷 ★）★★
			//	★ `if h.client != nil { resp["last_error"] = … }` ★
			//	★ ⇒ ★ 拍平后 `resp["last_error"]` 变成**无条件写入** ★
			//	★ ⇒ ★ 动态分析把它归成「**必然返回**」⇒ ★ **假绿**（★ 门说「Go 一定返回它」★
			//	  ★ 而它其实是**条件返回** ★）★★
			//	★ ⇒ ⇒ ★ 判不了时**必须保留 if 节点** ⇒ ★ 条件结构原样交给动态分析 ★★
			return []ast.Stmt{pruneIfStmt(s, env, req)}, false
		}

	case *ast.SwitchStmt:
		return pruneSwitch(s, env, req)

	case *ast.BlockStmt:
		return pruneStmtsFlow(s.List, env, req)

	case *ast.ForStmt:
		// ★★★ **★ 必须保留循环节点（★ 不许拍平成块 ★）★★★**
		//
		//	★ 拍平成 `*ast.BlockStmt` ⇒ ★ 循环体里的写入变成**无条件写入** ★
		//	★ ⇒ ★ 动态分析把它归成「**必然返回**」⇒ ★ **假绿** ★
		//	★ ⇒ ⇒ ★ 保留 `*ast.ForStmt` ⇒ ★ 动态分析走「合并循环」⇒ ★ 归「不确定」★
		if s.Init != nil {
			if as, ok := s.Init.(*ast.AssignStmt); ok {
				env.recordAssign(as, req)
			}
		}
		kept, _ := pruneStmtsFlow(s.Body.List, env, req)
		return []ast.Stmt{&ast.ForStmt{
			Init: s.Init, Cond: s.Cond, Post: s.Post,
			Body: &ast.BlockStmt{List: kept},
		}}, false

	case *ast.RangeStmt:
		// ★★★ **★ 同样必须保留 range 节点 ★★★**
		//
		//	★ 除了「循环写变必然写」这个假绿源、★ 拍平还会**丢掉「穷尽 range」的判据** ★
		//	★ （★ 判据要看 `s.X` 是不是 map 字面量 ★）⇒ ★ 精度白丢 ★
		kept, _ := pruneStmtsFlow(s.Body.List, env, req)
		return []ast.Stmt{&ast.RangeStmt{
			Key: s.Key, Value: s.Value, Tok: s.Tok, X: s.X,
			Body: &ast.BlockStmt{List: kept},
		}}, false

	case *ast.LabeledStmt:
		return pruneStmtFlow(s.Stmt, env, req)
	}
	return []ast.Stmt{stmt}, false
}

// pruneElseFlow 裁剪 else 臂（★ 可能是块、★ 也可能是 else-if 链 ★）。
func pruneElseFlow(elseStmt ast.Stmt, env *pathEnv, req pathRequest) ([]ast.Stmt, bool) {
	switch e := elseStmt.(type) {
	case *ast.BlockStmt:
		return pruneStmtsFlow(e.List, env, req)
	case *ast.IfStmt:
		return pruneStmtFlow(e, env, req)
	}
	return nil, false
}

// pruneIfStmt 保留 **if 节点** 的裁剪（★ 条件判不了时用 ★）。
//
// ★★★ **★ 为什么必须保留节点（★ L238 轮抓到的假绿源 ★）★★★：
//
//	★ 判不了的 `if` 被拍平 ⇒ ★ **条件写变成必然写** ★
//	★ ⇒ ★ 动态分析归成「**必然返回**」⇒ ★ **假绿**（★ 门说「Go 一定返回它」★）
//	★ ⇒ ⇒ ★ 保留节点 ⇒ ★ 条件结构原样交给动态分析 ⇒ ★ 归「**条件返回**」★
func pruneIfStmt(s *ast.IfStmt, env *pathEnv, req pathRequest) ast.Stmt {
	bodyKept, _ := pruneStmtsFlow(s.Body.List, env, req)
	var elseStmt ast.Stmt
	if s.Else != nil {
		elseStmt = pruneElseStmt(s.Else, env, req)
	}
	return &ast.IfStmt{
		Init: s.Init, Cond: s.Cond,
		Body: &ast.BlockStmt{List: bodyKept}, Else: elseStmt,
	}
}

// pruneElseStmt 裁剪一个 else 臂（★ 返回**单条**语句 ★）。
//
// ★ 与 `pruneElseFlow` 的区别：★ 前者用于「条件已确定为假」⇒ ★ **else 臂必然执行** ★
// ⇒ ★ 可以拍平；★ 本函数用于「条件判不了」⇒ ★ else 臂**只是可能执行** ★
// ⇒ ★ **必须保留它自己的结构**（★ else-if 链要一层层保住 ★）
func pruneElseStmt(elseStmt ast.Stmt, env *pathEnv, req pathRequest) ast.Stmt {
	switch e := elseStmt.(type) {
	case *ast.BlockStmt:
		kept, _ := pruneStmtsFlow(e.List, env, req)
		return &ast.BlockStmt{List: kept}

	case *ast.IfStmt:
		// ★ else-if 链的一环 ⇒ ★ 它自己也是一个「可能不命中」的分支 ★
		if e.Init != nil {
			if as, ok := e.Init.(*ast.AssignStmt); ok {
				env.recordAssign(as, req)
			}
		}
		switch env.evalGuard(e.Cond, req) {
		case triTrue:
			// ★ 条件**确定为真** ⇒ ★ 只留 then 臂（★ 拍平是安全的：★ 条件已确定 ★）★
			kept, _ := pruneStmtsFlow(e.Body.List, env, req)
			return &ast.BlockStmt{List: kept}
		case triFalse:
			// ★ 条件**确定为假** ⇒ ★ 走它自己的 else（★ 没有 else ⇒ ★ 空臂 ★）★
			if e.Else == nil {
				return &ast.BlockStmt{}
			}
			return pruneElseStmt(e.Else, env, req)
		default:
			// ★ 判不了 ⇒ ★ 保留 if 结构（★ 不许拍平 ★）★
			return pruneIfStmt(e, env, req)
		}
	}
	return elseStmt
}

// pruneSwitch 裁剪一个 switch（★ 按 tag 值选 case ★）。
//
// ★★★ **★ 口径（★ L238 轮修订 ★）★★★：
//
//	★ ① **tag switch**（★ `switch x { case "a": … }` ★）：★
//	   ★ tag **能求值** ⇒ ★ 逐 case 比对 ★
//	     ★ **恰好一个 case 确定为真** ⇒ ★ 只留它（★ 条件已确定 ⇒ ★ 拍平安全 ★）★
//	     ★ **其余全确定为假** ⇒ ★ 留 default（★ 没有 default ⇒ ★ 什么都不留 ★）★
//	     ★ **有 case 判不了** ⇒ ★ **保留 switch 节点**（★ 只留「可能命中」的 clause ＋ default ★）★
//	   ★ tag **判不了** ⇒ ★ **全部 clause 可达**（★ 含 default ★）★
//	     ★ ⇒ ★ **保留 switch 节点**（★ **case 字面量不是独立 guard** ★）★
//	★ ② **表达式 switch**（★ `switch { case cond: … }` ★）：★
//	   ★ **每个 case 都是独立 guard** ⇒ ★ 逐 case 求值 ★
//	     ★ **第一个为真** ⇒ ★ 它前面没有判不了的 clause 时只留它 ★
//	     ★ **它前面有判不了的 clause** ⇒ ★ **保留 switch 节点**（★ 不猜谁先命中 ★）★
//	     ★ **全为假** ⇒ ★ 只留 default（★ 没有 default ⇒ ★ 什么都不留 ★）★
//	     ★ **有判不了的** ⇒ ★ **保留 switch 节点**（★ 含 default ★）★
func pruneSwitch(sw *ast.SwitchStmt, env *pathEnv, req pathRequest) ([]ast.Stmt, bool) {
	if sw.Init != nil {
		if as, ok := sw.Init.(*ast.AssignStmt); ok {
			env.recordAssign(as, req)
		}
	}
	clauses := switchClausesOf(sw)
	if len(clauses) == 0 {
		return []ast.Stmt{sw}, false
	}

	// ══ ① tag switch（★ `switch x { … }` ★）══
	if sw.Tag != nil {
		v, ok := env.evalExpr(sw.Tag, req)
		if !ok || v.kind != valStr {
			// ★★★ **★ tag 判不了 ⇒ ★ 全部 clause 可达（★ 含 default ★）★★★**
			//
			//	★ **case 字面量不是独立 guard** ⇒ ★ 不能按「case 条件」去求值 ★
			//	★ ⇒ ★ 保留 switch 节点（★ 拍平会把「分支写」变成「必然写」⇒ ★ 假绿 ★）★
			return []ast.Stmt{pruneSwitchKeep(sw, clauses, nil, true, env, req)}, false
		}
		// ★ tag 能求值 ⇒ ★ 逐 case 比对 ★
		trueCount := 0
		unknown := false
		for i := range clauses {
			if clauses[i].isDefault {
				// ★ default 恒可达 ⇒ ★ 它是「兜底」而不是「命中」★
				clauses[i].verdict = triFalse
				continue
			}
			verdict := cmpCaseLiterals(sw, i, v.str, env, req)
			clauses[i].verdict = verdict
			switch verdict {
			case triTrue:
				trueCount++
			case triUnknown:
				unknown = true
			}
		}
		if unknown {
			// ★ 有判不了的 ⇒ ★ 保留 switch 节点（★ 只留「可能命中」的 clause ＋ default ★）★
			keep := map[int]bool{}
			for i := range clauses {
				if !clauses[i].isDefault && clauses[i].verdict != triFalse {
					keep[i] = true
				}
			}
			return []ast.Stmt{pruneSwitchKeep(sw, clauses, keep, true, env, req)}, false
		}
		if trueCount == 1 {
			for i := range clauses {
				if clauses[i].verdict == triTrue {
					return pruneStmtsFlow(clauses[i].body, env, req)
				}
			}
		}
		// ★ 没有 case 命中 ⇒ ★ 留 default（★ 没有 default ⇒ ★ 什么都不留 ★）★
		for i := range clauses {
			if clauses[i].isDefault {
				return pruneStmtsFlow(clauses[i].body, env, req)
			}
		}
		return nil, false
	}

	// ══ ② 表达式 switch（★ `switch { case cond: … }` ★）══
	for i := range clauses {
		if clauses[i].isDefault {
			clauses[i].verdict = triFalse
			continue
		}
		clauses[i].verdict = caseConditionVerdict(sw, i, env, req)
	}
	firstTrue := -1
	for i := range clauses {
		if !clauses[i].isDefault && clauses[i].verdict == triTrue {
			firstTrue = i
			break
		}
	}
	if firstTrue >= 0 {
		// ★ 存在「确定为真」的 clause ★
		priorUnknown := false
		for j := 0; j < firstTrue; j++ {
			if !clauses[j].isDefault && clauses[j].verdict == triUnknown {
				priorUnknown = true
				break
			}
		}
		if !priorUnknown {
			// ★ 前面全确定为假 ⇒ ★ 命中的一定是它 ⇒ ★ 拍平是安全的 ★
			return pruneStmtsFlow(clauses[firstTrue].body, env, req)
		}
		// ★ 前面有判不了的 ⇒ ★ 不猜谁先命中 ⇒ ★ 保留 switch 节点 ★
		// ★ （★ default 不可达：★ 命中的一定是某个 case ★）★
		keep := map[int]bool{}
		for j := 0; j <= firstTrue; j++ {
			if !clauses[j].isDefault && clauses[j].verdict != triFalse {
				keep[j] = true
			}
		}
		return []ast.Stmt{pruneSwitchKeep(sw, clauses, keep, false, env, req)}, false
	}
	// ★ 没有 clause 确定为真 ★
	hasUnknown := false
	for i := range clauses {
		if !clauses[i].isDefault && clauses[i].verdict == triUnknown {
			hasUnknown = true
			break
		}
	}
	if hasUnknown {
		// ★ 有判不了的 ⇒ ★ 保留 switch 节点（★ 含 default ★）★
		keep := map[int]bool{}
		for i := range clauses {
			if !clauses[i].isDefault && clauses[i].verdict != triFalse {
				keep[i] = true
			}
		}
		return []ast.Stmt{pruneSwitchKeep(sw, clauses, keep, true, env, req)}, false
	}
	// ★ 所有 case 都确定为假 ⇒ ★ 只留 default（★ 没有 default ⇒ ★ 什么都不留 ★）★
	for i := range clauses {
		if clauses[i].isDefault {
			return pruneStmtsFlow(clauses[i].body, env, req)
		}
	}
	return nil, false
}

// switchClause 一个 switch clause 的裁剪用信息。
type switchClause struct {
	list      []ast.Expr
	body      []ast.Stmt
	isDefault bool
	verdict   tri
}

// switchClausesOf 按原顺序取出一个 switch 的全部 clause。
func switchClausesOf(sw *ast.SwitchStmt) []switchClause {
	var out []switchClause
	for _, stmt := range sw.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		out = append(out, switchClause{
			list:      cc.List,
			body:      cc.Body,
			isDefault: cc.List == nil,
		})
	}
	return out
}

// pruneSwitchKeep 保留 **switch 节点**（★ 只留指定 clause ★）。
//
// ★★★ **★ 为什么必须保留节点（★ L238 轮 ★）★★★：
//
//	★ 把各 clause 的正文拍平成一串语句 ⇒ ★ **分支写变成必然写** ★
//	★ ⇒ ★ 动态分析归成「**必然返回**」⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 保留 switch 节点 ⇒ ★ 动态分析走「合并 switch」⇒ ★ 归「不确定」★
//
// ★ `keep` 为 nil ⇒ ★ **全部 clause 都留**；★ 否则 ⇒ ★ 只留索引命中的 clause ★
// ★ `withDefault` 决定 **default 分支**留不留（★ default 是「兜底」★）
func pruneSwitchKeep(sw *ast.SwitchStmt, clauses []switchClause, keep map[int]bool, withDefault bool, env *pathEnv, req pathRequest) ast.Stmt {
	var body []ast.Stmt
	for i := range clauses {
		if clauses[i].isDefault {
			if !withDefault {
				continue
			}
		} else if keep != nil && !keep[i] {
			continue
		}
		kept, _ := pruneStmtsFlow(clauses[i].body, env, req)
		body = append(body, &ast.CaseClause{List: clauses[i].list, Body: kept})
	}
	return &ast.SwitchStmt{
		Init: sw.Init, Tag: sw.Tag,
		Body: &ast.BlockStmt{List: body},
	}
}

// caseExprs 取第 i 个 case 的条件表达式列表。
func caseExprs(sw *ast.SwitchStmt, i int) []ast.Expr {
	j := 0
	for _, stmt := range sw.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		if j == i {
			return cc.List
		}
		j++
	}
	return nil
}

// cmpCaseLiterals 把 tag 模式与第 i 个 case 的字面量逐个比对（★ 返回三值 ★）。
func cmpCaseLiterals(sw *ast.SwitchStmt, i int, tag strPat, env *pathEnv, req pathRequest) tri {
	exprs := caseExprs(sw, i)
	if exprs == nil {
		return triUnknown
	}
	verdict := triFalse
	for _, expr := range exprs {
		lit, ok := env.evalExpr(expr, req)
		if !ok || lit.kind != valStr {
			return triUnknown
		}
		text, known := lit.str.literalText()
		if !known {
			return triUnknown
		}
		verdict = triOr(verdict, cmpStrLit(tag, text))
	}
	return verdict
}

// caseConditionVerdict 求值第 i 个 case 的条件（★ tag 为 nil 的 switch 用 ★）。
func caseConditionVerdict(sw *ast.SwitchStmt, i int, env *pathEnv, req pathRequest) tri {
	exprs := caseExprs(sw, i)
	if exprs == nil {
		return triUnknown
	}
	verdict := triFalse
	for _, expr := range exprs {
		verdict = triOr(verdict, env.evalGuard(expr, req))
	}
	return verdict
}

// recordAssign 记录一条赋值（★ 供后续条件求值 ★）。
func (e *pathEnv) recordAssign(st *ast.AssignStmt, req pathRequest) {
	for i, lhs := range st.Lhs {
		if i >= len(st.Rhs) {
			continue
		}
		id, ok := lhs.(*ast.Ident)
		if !ok {
			continue
		}
		e.assign(id.Name, st.Rhs[i], req)
	}
}

// assign 把一个变量的值记进环境（★ 求不出来 ⇒ ★ **清掉旧值** ★）。
//
// ★★★ **★ 为什么求不出来必须清掉（★ 一个真实的坑 ★）★★★：
//
//	★ `path := strings.TrimPrefix(r.URL.Path, "…")` ⇒ ★ 记下 ★
//	★ `path = someUnevaluatableCall()` ⇒ ★ **旧值已经不代表现在的值了** ★
//	★ ⇒ ★ 若不清掉 ⇒ ★ 后续条件会拿**过期值**求值 ⇒ ★ **分支判错** ⇒ ★ **假阳** ★
func (e *pathEnv) assign(name string, rhs ast.Expr, req pathRequest) {
	v, ok := e.evalExpr(rhs, req)
	if !ok {
		delete(e.vals, name)
		return
	}
	e.vals[name] = v
}

// ══════════════════════════════════════════════════════════════════════
// 六、入口（★ 「路径 ⇒ 裁剪后的函数体」★）
// ══════════════════════════════════════════════════════════════════════

// pruneFuncForPath 按请求路径裁剪一个函数体（★ 返回裁剪后的语句列表 ★）。
func pruneFuncForPath(fn *ast.FuncDecl, req pathRequest) []ast.Stmt {
	env := newPathEnv()
	return pruneStmts(fn.Body.List, env, req)
}

// ══════════════════════════════════════════════════════════════════════
// 七、前端路径模板的规范化（★ 剥查询串 ★）
// ══════════════════════════════════════════════════════════════════════

// stripQueryTemplate 剥掉前端路径模板里的**查询串**部分。
//
// ★★★ **★ 为什么必须剥（★ 否则通配段会算错 ★）★★★：
//
//	★ 前端模板尾部常挂一个**查询串构造器**（★ `${qs}`／★ `${trendQuery(q)}`／
//	★   ★ `${s ? '?' + s : ''}` ★）★
//	★ ⇒ ★ 它的内容**可能含 "/"**（★ 查询串里什么都能有 ★）★
//	★ ⇒ ★ 若把它当路径段 ⇒ ★ 「通配段不含 "/"」这条口径就**破了** ★
//	★ ⇒ ★ 所以**先把查询串切掉**、★ 再把剩下的路径建成模式 ★
//
// ★★★ **★ 剥离口径（★ 两条规则、★ 按序 ★）★★★：
//
//	★ ① **深度 0 的 "?"** ⇒ ★ 从那儿切 ★
//	★   （★ 深度 ＝ `${…}` 的大括号嵌套层数 ★）★
//	★ ② **尾部整段插值**（★ 前面不是 "/" ★）⇒ ★ 从那儿切 ★
//	★   （★ 路径段插值**必然**前面是 "/" ★ ⇒ ★ 所以尾部那个不是路径段 ★）★
//
// ★ ★★ **深度 0 的 "?" 为什么优先（★ 实测踩到 ★）★★：
//
//	★ `${s ? '?' + s : ''}` 里的 "?" **在插值内部** ⇒ ★ 深度 ≠ 0 ★
//	★ ⇒ ★ 规则①不会误切它 ★
//	★ ⇒ ★ 而规则②会切掉整个尾部插值 ⇒ ★ 结果一致 ★
func stripQueryTemplate(tpl string) string {
	// ★ 规则①：深度 0 的 "?" ★
	depth := 0
	for i := 0; i < len(tpl); i++ {
		switch tpl[i] {
		case '$':
			if i+1 < len(tpl) && tpl[i+1] == '{' {
				depth++
				i++
			}
		case '{':
			if depth > 0 {
				depth++
			}
		case '}':
			if depth > 0 {
				depth--
			}
		case '?':
			if depth == 0 {
				return tpl[:i]
			}
		}
	}
	// ★ 规则②：尾部整段插值（★ 前面不是 "/" ★）★★
	//
	// ★ ★★ **★ 「★ 判据要精确到「★ 配对的 `}` 之后还有没有非插值内容 ★」★★ ★
	//
	//	★ 旧口径用 `last := LastIndex(tpl, "}")`（★ **最后一个** `}` ★）★ + 「★ `last > idx` ★」
	//	★ ⇒ ★ 那判的是「★ 后面还有没有**别的** `}` ★」★ ⇒ ★ **不是**「★ 插值是否延伸到末尾 ★」★★
	//	★ ⇒ ★ ⇒ ★ 于是「★ `/api/proxy/nodes/$${id}/region-ban` ★」被**误切**成
	//	  ★ `/api/proxy/nodes/$`（★ 通配段丢了、★ 连区分性后缀一起被吞 ★）★★
	//	★ ⇒ ★ ⇒ ★ 裁剪机**判不出分支** ⇒ ★ **真归属被剔掉** ⇒ ★ **假红** ★★
	//
	//	★ ⇒ ⇒ ★ 所以这里改成：★ 找 `${` 的**配对** `}`（★ 跳过嵌套 ★）★
	//	★ ⇒ ★ 判「★ 它之后**只剩**别的插值、★ 或**什么都没有** ★」⇒ ★ 那才是尾部插值 ★★ |★★ ★ **而「★ `$${…}` ★」这一形态（★ L303 轮 ★）**：★★
	//
	//	★ `$${id}` 是「★ 字面美元号 ＋ 插值 ★」的**合写**（★ TS 模板字符串里 ★
	//	  ★ 想输出一个**字面** `$` 时就要写 `$$` ★）★★
	//	★ ⇒ ★ 而 `strings.LastIndex(tpl, "${")` 命中的是**第二个** `$` 后的 `${` ★
	//	★ ⇒ ★ 旧口径切完只剩**一个字面 `$`**（★ `/api/proxy/nodes/$` ★）★★
	//	★ ⇒ ★ ⇒ ★ **通配段丢了、★ 尾段也被吞了** ⇒ ★ **错误收窄** ⇒ ★ **假红** ★★
	//	★ ⇒ ⇒ ★ 所以下面先扫 `$${`：★ 它是「★ 一个字面 `$` ＋ 一个插值 ★」★★
	//	★ ⇒ ★ **切点要落在**第一个** `$` 之前（★ 否则那个字面 `$` 会留在路径里 ★）★★
	if idx := strings.Index(tpl, "$${"); idx > 0 {
		// ★ 找这个 `$${` 的配对 `}`（★ 跳过嵌套 ★）★★
		if end, ok := matchBrace(tpl, idx+2); ok {
			// ★ 配对的 `}` **紧邻末尾** ⇒ ★ 这就是尾部插值 ⇒ ★ 切到 `$$` 之前 ★
			if end == len(tpl)-1 {
				return tpl[:idx]
			}
			// ★ 配对的 `}` 之后**只剩别的插值** ⇒ ★ 也是尾部插值（★ 一起切 ★）★★
			if rest := tpl[end+1:]; rest != "" && !strings.Contains(rest, "/") &&
				strings.Contains(rest, "${") && !strings.Contains(rest, "}") {
				return tpl[:idx]
			}
		}
	}
	if idx := strings.LastIndex(tpl, "${"); idx > 0 {
		if tpl[idx-1] != '/' {
			// ★ 找配对的 `}`（★ 跳过嵌套 ★）★★
			if end, ok := matchBrace(tpl, idx+2); ok {
				// ★ 配对的 `}` **紧邻末尾** ⇒ ★ 这就是尾部整段插值 ⇒ ★ 切 ★
				if end == len(tpl)-1 {
					return tpl[:idx]
				}
				// ★ 配对的 `}` 之后**只剩别的插值** ⇒ ★ 也是尾部插值（★ 一起切 ★）★★
				if rest := tpl[end+1:]; rest != "" && !strings.Contains(rest, "/") &&
					strings.Contains(rest, "${") && !strings.Contains(rest, "}") {
					return tpl[:idx]
				}
			} else {
				// ★ 没闭合 ⇒ ★ 切到这里（★ 旧口径的同一处理 ★）★★
				return tpl[:idx]
			}
		}
	}
	return tpl
}

// matchBrace 找「★ `tpl` 里从 `from` 开始的**那个 `{` ★」的配对 `}` 的**下标**（★ 跳过嵌套 ★）。
//
// ★★★ **★ 口径（★ 为什么不能只找「★ 最后一个 `}` ★」）★★★：
//
//	★ 「★ 最后一个 `}` ★」把**别的**插值的 `}` 也算进来了 ⇒ ★ 判不准「★ 自己配对的那个 ★」★
//	★ ⇒ ★ 而「★ 配对的那个 ★」才是「★ 这一段插值到哪儿结束 ★」的真答案 ★★
//
// ★★★ **★ `from` 的约定（★ 关键 ★）★★★：
//
//	★ `from` ＝ **`{` 紧跟其后那个字符**的下标（★ 即 `{` 的位置 ＋ 1 ★）★
//	★ ⇒ ★ 函数内部从 **depth=1** 起算（★ 因为 `{` 本身已被调用方计入 ★）★★
//
// ★ 返回 (下标, 是否找到配对) ★。
func matchBrace(tpl string, from int) (int, bool) {
	depth := 1
	for i := from; i < len(tpl); i++ {
		switch tpl[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}
