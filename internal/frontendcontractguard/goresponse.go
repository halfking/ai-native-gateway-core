package frontendcontractguard

// goresponse.go —— ★「Go 函数返回给前端的顶层 JSON 键集」的 AST 级提取器 ★。
//
// ★★★ **为什么必须是 AST（★ 而不能是正则 ★）★★★：
//
//	★ 响应构造有**四种形态**（★ 本轮实测全仓命中 ★）：
//	  ① `writeJSON(w, code, map[string]any{...})`（★ 内联 map 字面量 ★）
//	  ② `resp := map[string]any{...}` ＋ `writeJSON(w, code, resp)`
//	     （★ **且带 `resp["k"] = v` 动态追加** ★）
//	  ③ `resp := &SomeStruct{}` ＋ `writeJSON(w, code, resp)`
//	     （★ **struct + json tag** ★）
//	  ④ 同一函数里**多个 writeJSON**（★ 早退分支返回另一种形状 ★）
//	★ ⇒ ⇒ **只有 AST 能把它们统一成「顶层键集」** ★
//
// ★★★ **★ 顶层语义为什么是本提取器的命门（★ L222 轮实测踩到的坑 ★）★★★：
//
//	★ `handleMemoraStatus` 的响应里有 `resp["sink"] = map[string]any{... last_error_at ...}` ★
//	★ ⇒ ★ **`last_error_at` 是「嵌套键」、不是顶层键** ★
//	★ ⇒ ★ 上一轮自动提取器**没做深度区分** ⇒ ★ 把它当成顶层键收进了登记 ★
//	★ ⇒ ★★ 结果：**把一处真漂移包庇成了「契约一致」** ★★
//	★ ⇒ ⇒ 本提取器用 AST 的**结构位置**表达深度：★
//	  ★ 顶层 map 字面量的元素是 `KeyValueExpr`（★ 取它的键 ★）
//	  ★ 嵌套 map 字面量是某个 `KeyValueExpr` 的**值** ⇒ ★ **不是顶层元素** ⇒ ★ 天然不取 ★
//	★ ⇒ ⇒ **嵌套键再也混不进来了** ★
//
// ★★★ **诚实边界 ★★★：
//
//	★ ① `writeJSON` 的响应实参若是**函数调用**（★ 如 `toProxyNodeView(node)` ★）⇒
//	  ★ 本提取器**解析不出来** ⇒ ★ **直接报错**（★ 而不是静默少取几个键 ★）
//	  ★ ⇒ ★ 「报错」会变成门上的违规 ⇒ ★ **宁可红、不可假装绿** ★
//	★ ② 只认 `writeJSON`（★ 不认 `writeError`／`writeInternalErr` ★）⇒ ★ 错误路径不算响应 ★
//	★ ③ struct 形态按 **json tag** 取键（★ 无 tag 时取字段名、★ `json:"-"` 跳过 ★）

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strconv"
)

// goResponseShape 是一个 Go 函数的响应**形状**。
type goResponseShape struct {
	// Func 是函数名（★ 稳定键的一部分 ★）。
	Func string
	// Always 是**必然返回**的顶层键（★ map 字面量与 struct tag ⇒ 写出去就有 ★）。
	Always []string
	// Conditional 是**条件返回**的顶层键（★ `resp["k"] = v` 动态追加 ⇒ 跑到才有 ★）。
	Conditional []string
}

// All 返回全部顶层键（★ 必然 ＋ 条件 ★）。
func (s goResponseShape) All() []string {
	out := make([]string, 0, len(s.Always)+len(s.Conditional))
	out = append(out, s.Always...)
	out = append(out, s.Conditional...)
	sort.Strings(out)
	return out
}

// goResponseShapeOf 取某个 Go 函数返回给前端的**顶层** JSON 形状。
//
// ★ 解析不出来时返回 error（★ 绝不静默返回空集 ★）⇒ ★ 门会把它报成违规 ★。
func goResponseShapeOf(src, funcName string) (goResponseShape, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		return goResponseShape{}, fmt.Errorf("解析 Go 源码失败（%s）：%w", funcName, err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == funcName && d.Body != nil {
			fn = d
			break
		}
	}
	if fn == nil {
		return goResponseShape{}, fmt.Errorf("找不到函数 %s（★ 函数改名了？★）", funcName)
	}

	// ── 符号表：★ 变量 → 它被赋成的字面量／struct 类型名／动态追加键 ★
	mapLits := map[string]*ast.CompositeLit{}
	structLits := map[string]string{}
	dynKeys := map[string]map[string]bool{}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		st, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, lhs := range st.Lhs {
			if i >= len(st.Rhs) {
				continue
			}
			switch l := lhs.(type) {
			case *ast.Ident:
				lit, typeName := compositeLitOf(st.Rhs[i])
				if lit == nil {
					continue
				}
				if typeName == "" {
					mapLits[l.Name] = lit
				} else {
					structLits[l.Name] = typeName
				}
			case *ast.IndexExpr:
				// ★ `resp["k"] = v` ⇒ ★ 动态追加（★ 顶层键 ★）
				base, ok := l.X.(*ast.Ident)
				if !ok {
					continue
				}
				key, ok := stringLitOf(l.Index)
				if !ok {
					continue
				}
				if dynKeys[base.Name] == nil {
					dynKeys[base.Name] = map[string]bool{}
				}
				dynKeys[base.Name][key] = true
			}
		}
		return true
	})

	always := map[string]bool{}
	conditional := map[string]bool{}
	for _, call := range writeJSONCalls(fn) {
		if len(call.Args) < 3 {
			return goResponseShape{}, fmt.Errorf("%s：writeJSON 调用形态异常（★ 少于三个实参 ★）", funcName)
		}
		switch e := call.Args[2].(type) {
		case *ast.CompositeLit:
			if typeName, ok := e.Type.(*ast.Ident); ok {
				// ★ struct 字面量 ⇒ ★ 取该 struct 的 json tag（★ 必然返回 ★）
				for _, k := range goJSONTagsOfStruct(file, typeName.Name) {
					always[k] = true
				}
				continue
			}
			for _, k := range compositeLitTopKeys(e) {
				always[k] = true
			}
		case *ast.UnaryExpr:
			// ★ `&SomeStruct{}` ⇒ ★ 取该 struct 的 json tag（★ 必然返回 ★）
			lit, typeName := compositeLitOf(e)
			if lit == nil || typeName == "" {
				return goResponseShape{}, fmt.Errorf("%s：writeJSON 的响应实参是取址表达式、★ 但不是 struct 字面量 ★", funcName)
			}
			for _, k := range goJSONTagsOfStruct(file, typeName) {
				always[k] = true
			}
		case *ast.Ident:
			keys, cond, resolved := identResponseShape(e.Name, mapLits, structLits, dynKeys, file)
			if !resolved {
				return goResponseShape{}, fmt.Errorf("%s：writeJSON 的响应变量 %q 的来源解析不出来"+
					"（★ 既没有 map 字面量赋值、★ 也不是 struct ★）", funcName, e.Name)
			}
			for _, k := range keys {
				always[k] = true
			}
			for _, k := range cond {
				conditional[k] = true
			}
		default:
			return goResponseShape{}, fmt.Errorf("%s：writeJSON 的响应实参形态不支持（%T）"+
				"（★ 例：响应是函数调用 toProxyNodeView(node) ⇒ ★ 本提取器解析不了 ★）", funcName, call.Args[2])
		}
	}

	shape := goResponseShape{Func: funcName}
	for k := range always {
		shape.Always = append(shape.Always, k)
	}
	for k := range conditional {
		// ★ 已经在必然集里的键不算「条件」（★ map 字面量里的键写出去就有 ★）
		if !always[k] {
			shape.Conditional = append(shape.Conditional, k)
		}
	}
	sort.Strings(shape.Always)
	sort.Strings(shape.Conditional)
	return shape, nil
}

// identResponseShape 取一个响应变量的顶层键（★ 必然 ＋ 条件 ★）。
func identResponseShape(name string,
	mapLits map[string]*ast.CompositeLit,
	structLits map[string]string,
	dynKeys map[string]map[string]bool,
	file *ast.File) (always []string, conditional []string, resolved bool) {
	if lit, ok := mapLits[name]; ok {
		resolved = true
		always = append(always, compositeLitTopKeys(lit)...)
	}
	for k := range dynKeys[name] {
		resolved = true
		conditional = append(conditional, k)
	}
	if typeName, ok := structLits[name]; ok {
		resolved = true
		always = append(always, goJSONTagsOfStruct(file, typeName)...)
	}
	sort.Strings(always)
	sort.Strings(conditional)
	return always, conditional, resolved
}

// writeJSONCalls 取函数体内全部 `writeJSON(...)` 调用（★ 只认成功响应、★ 不认错误路径 ★）。
func writeJSONCalls(fn *ast.FuncDecl) []*ast.CallExpr {
	var out []*ast.CallExpr
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			if f.Name == "writeJSON" {
				out = append(out, call)
			}
		case *ast.SelectorExpr:
			if f.Sel != nil && f.Sel.Name == "writeJSON" {
				out = append(out, call)
			}
		}
		return true
	})
	return out
}

// compositeLitOf 取右值里的复合字面量（★ 并判明它是 map 还是 struct ★）。
//
// ★ 返回 (字面量, struct 类型名) ★：★ 类型名为空 ⇒ map 字面量 ★
func compositeLitOf(expr ast.Expr) (*ast.CompositeLit, string) {
	switch e := expr.(type) {
	case *ast.CompositeLit:
		if id, ok := e.Type.(*ast.Ident); ok {
			return e, id.Name
		}
		return e, ""
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return compositeLitOf(e.X)
		}
	}
	return nil, ""
}

// compositeLitTopKeys 取 map 字面量的**顶层**键（★ 嵌套字面量的键不在其中 ★）。
func compositeLitTopKeys(lit *ast.CompositeLit) []string {
	var out []string
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := stringLitOf(kv.Key)
		if !ok {
			continue
		}
		out = append(out, key)
	}
	return out
}

// stringLitOf 取字符串字面量的值（★ 非字符串字面量返回 false ★）。
func stringLitOf(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

// goJSONTagsOfStruct 取文件里某个 struct 类型的 JSON 键集（★ 按 json tag ★）。
func goJSONTagsOfStruct(file *ast.File, typeName string) []string {
	var out []string
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != typeName {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, f := range st.Fields.List {
				name := ""
				if f.Tag != nil {
					if raw, err := strconv.Unquote(f.Tag.Value); err == nil {
						name = jsonTagName(raw)
					}
				}
				if name == "" && len(f.Names) > 0 {
					name = f.Names[0].Name
				}
				if name == "" || name == "-" {
					continue
				}
				out = append(out, name)
			}
		}
	}
	return out
}

// jsonTagName 从 struct tag 里取 json 字段名（★ `json:"k,omitempty"` ⇒ `k` ★）。
func jsonTagName(tag string) string {
	v, ok := reflect.StructTag(tag).Lookup("json")
	if !ok {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] == ',' {
			return v[:i]
		}
	}
	return v
}
