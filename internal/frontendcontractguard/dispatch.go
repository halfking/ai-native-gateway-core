package frontendcontractguard

// dispatch.go —— ★「路径分发器」识别（★ L227 轮 ★）。
//
// ★★★ **★ 它识别的是什么 ★★★：
//
//	★ 一个 handler 服**多条路径**、★ 且**按 URL 路径分派**到不同分支 ★
//	★ ⇒ ★ 它**自己拥有的响应形状**取决于「请求打的是哪条路径」 ★
//	★ ⇒ ★ 「路由 ⇒ handler」的派生**拿不到端点级的形状** ★
//
// ★★★ **★ 为什么必须识别它（★ 一个会误导人的量具缺口 ★）★★★：
//
//	★ 字段层探针从「路由 ⇒ handler」派生形状 ⇒ ★ 对分发器而言拿到的是**分发器自己**的形状 ★
//	★ ⇒ ★ 拿它跟某个端点的声明比 ⇒ ★ **必然假阳** ★
//	★ 实测锚点（★ L227 轮真跑出来的 ★）：
//	  ★ `admin/usage_trend_v2.go#handleUsageTrendV2`（★ `strings.HasSuffix(r.URL.Path, …)` ★）
//	  ★ `admin/format_anomalies.go#handleFormatAnomalySubrouter`（★ `parts[0] == "count"` ★）
//	  ★ `admin/maas_usage_v2.go#handleMaaSUsageV2`（★ `r.URL.Path == "…/usage/requests"` ★）
//	★ ⇒ ⇒ ★ 所以：**判别「是不是分发器」是探针出真债清单的**前置条件** ★
//	★   ⇒ ★ 否则清单里混着假阳 ⇒ ★ 下一轮按清单改前端 ⇒ ★ **改错** ★
//
// ★★★ **★ 为什么它住在**量具**里、★ 不进判据 ★★★：
//
//	★ 判据要**零假阳**；★ 而「分发器」这个形态**没有唯一的形式**（★ 前缀派发／后缀派发／
//	  ★ 段索引派发／`http.ServeMux` 子树 ★ … ★）⇒ ★ 一个形态检测器**必然不完整** ★
//	★ ⇒ ⇒ ★ 所以它只做**一件事**：★ 把这类端点**标成不可判定**、★ 不让它们污染清单 ★
//	★ ⇒ ★ 清单里剩下的每一条 ⇒ ★ 才可以拿去逐条回读 Go 源码 ★

import (
	"go/ast"
	"go/token"
	"strings"
)

// isPathDispatcher 判断一个函数是不是「按 URL 路径分派」的 handler（★ 条件① ★）。
//
// ★★★ **★ 判据口径（★ 两个必要条件、★ 缺一不可 ★）★★★：
//
//	★ **函数体里存在「★ 按 URL 路径选分支 ★」的判断** ★
//	★ （★ 路径派生的值 与 **非空字符串字面量** 作比较 ★）★
//
// ★★★ **★ 为什么判据是「与字面量比较」（★ 本轮实测校准出来的 ★）★★★：
//
//	★ **第一版口径**：★ 「条件里出现 `r.URL.Path` 就算」★
//	  ★ ⇒ ★ 实测**误判 122 个端点**（★ 而真正的分发器只有十几个 ★）★
//	  ★ ⇒ ★ 根因：★ **从路径里解析一个 id** 也是「条件里提到路径」 ★
//	    ★ （★ `idStr := strings.TrimPrefix(r.URL.Path, "/api/users/")` ★
//	    ★   ★ `if idStr != "" { … }` ★ ⇒ ★ 那是**单端点内的正常解析**、★ 不是分派 ★）★
//	★ **第二版口径**：★ 「与**非空字符串字面量**比较才算」★
//	  ★ ⇒ ★ `!= ""` 不再命中 ★
//	  ★ ⇒ ★ 而真正的分派（★ `parts[0] == "count"`、★ `HasSuffix(path, "/trend-models")` ★）★
//	    ★ **照样命中** ★
//
// ★ **为什么只认 `X.URL.Path` 而不认裸 `.Path`**：★
//
//	★ 裸 `.Path` 会命中**结构体字段**（★ `resp.Path`／`req.Path` ★）★
//	★ ⇒ ★ 仓里 `handleStorageTestPath` 的响应体就有 `Path` 字段 ★
//	★ ⇒ ★ 裸匹配会把「一个正常的单端点 handler」误判成分发器 ★
//
// ★ **为什么还要「污点传播」这一层（★ 路径常经局部变量 ★）**：★
//
//	★ `path := strings.TrimPrefix(r.URL.Path, "…")` ⇒ ★ `parts := strings.Split(path, "/")` ★
//	★ ⇒ ★ 条件里只有 `parts`、★ **看不到 `r.URL.Path`** ⇒ ★ 只认直接出现 ⇒ ★ **漏判** ★
func isPathDispatcher(files []*ast.File, funcName string) bool {
	fn := findFuncDecl(files, funcName)
	if fn == nil {
		return false
	}
	// ★ **先把「由 URL 路径派生的局部变量」标出来**（★ 污点传播 ★）★★
	tainted := pathTaintedIdents(fn)
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch s := n.(type) {
		case *ast.IfStmt:
			if s.Init != nil && conditionBranchesOnPath(s.Init, tainted) {
				found = true
				return false
			}
			if conditionBranchesOnPath(s.Cond, tainted) {
				found = true
				return false
			}
		case *ast.SwitchStmt:
			if s.Init != nil && conditionBranchesOnPath(s.Init, tainted) {
				found = true
				return false
			}
			if switchBranchesOnPath(s, tainted) {
				found = true
				return false
			}
		case *ast.ForStmt:
			if s.Cond != nil && conditionBranchesOnPath(s.Cond, tainted) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// conditionBranchesOnPath 判断一个条件是不是「按路径分派」。
//
// ★★★ **★ 判据口径（★ 为什么这么窄 ★）★★★：
//
//	★ **路径派生的值** 与 **非空字符串字面量** 作比较 ⇒ ★ 它在按路径选分支 ★
//
//	★ **为什么必须比字面量（★ 上一版太宽的教训 ★）**：★
//	★ 上一版是「条件里提到路径就算」⇒ ★ 实测**误判 122 个端点** ★
//	★ ⇒ ★ 因为**从路径里解析一个 id** 也是「条件里提到路径」 ★
//	  ★ （★ `idStr := strings.TrimPrefix(r.URL.Path, "/api/users/")` ★
//	  ★   ★ `if idStr != "" { … }` ★ ⇒ ★ 这是**单端点内的正常解析**、★ 不是分派 ★）★
//	★ ⇒ ⇒ ★ 加上「★ 必须与非空字面量比 ★」⇒ ★ `!= ""` 不再命中 ★
//	★   ⇒ ★ 而真正的分派（★ `parts[0] == "count"`、★ `HasSuffix(path, "/trend-models")` ★）★
//	★     **照样命中** ★★
func conditionBranchesOnPath(cond ast.Node, tainted map[string]bool) bool {
	if cond == nil {
		return false
	}
	found := false
	ast.Inspect(cond, func(n ast.Node) bool {
		if found {
			return false
		}
		switch t := n.(type) {
		case *ast.BinaryExpr:
			if t.Op != token.EQL && t.Op != token.NEQ {
				return true
			}
			if isPathDerived(t.X, tainted) && isNonEmptyStringLit(t.Y) {
				found = true
				return false
			}
			if isPathDerived(t.Y, tainted) && isNonEmptyStringLit(t.X) {
				found = true
				return false
			}
		case *ast.CallExpr:
			// ★ `strings.HasSuffix(pathExpr, "literal")` 一类 ★
			if len(t.Args) != 2 || !isNonEmptyStringLit(t.Args[1]) {
				return true
			}
			if isPathDerived(t.Args[0], tainted) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// switchBranchesOnPath 判断一个 `switch` 是不是按路径选分支。
//
// ★ `switch r.URL.Path { case "/a": … }` ⇒ ★ tag 是路径派生、★ 且 case 里有字面量 ★
func switchBranchesOnPath(s *ast.SwitchStmt, tainted map[string]bool) bool {
	if s.Tag == nil || !isPathDerived(s.Tag, tainted) {
		return false
	}
	for _, stmt := range s.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		for _, expr := range cc.List {
			if isNonEmptyStringLit(expr) {
				return true
			}
		}
	}
	return false
}

// isPathDerived 判断一个表达式是不是「路径派生」（★ 直接读路径、★ 或引用污点变量 ★）。
func isPathDerived(e ast.Node, tainted map[string]bool) bool {
	if e == nil {
		return false
	}
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if found {
			return false
		}
		switch t := n.(type) {
		case *ast.SelectorExpr:
			switch t.Sel.Name {
			case "RequestURI":
				found = true
				return false
			case "Path", "RawPath":
				if inner, ok := t.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "URL" {
					found = true
					return false
				}
			}
		case *ast.Ident:
			if tainted[t.Name] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// isNonEmptyStringLit 判断一个表达式是不是「非空字符串字面量」。
func isNonEmptyStringLit(e ast.Node) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	return len(strings.Trim(lit.Value, `"`)) > 0
}

// pathTaintedIdents 求出「由 URL 路径派生」的局部变量名（★ 污点传播 ★）。
//
// ★★★ **★ 为什么需要这一层（★ 实测撞到的形态 ★）★★★：
//
//	★ 仓里最典型的子路由写法**不直接在条件里读路径** ★
//	  ★ `path := strings.TrimPrefix(r.URL.Path, "/api/admin/format-anomalies/")` ★
//	  ★ `parts := strings.Split(strings.Trim(path, "/"), "/")` ★
//	  ★ `if len(parts) == 1 && parts[0] == "count" { … }` ★
//	★ ⇒ ★ 条件里只有 `parts`、★ **看不到 `r.URL.Path`** ★
//	★ ⇒ ★ 只认「条件里直接出现 `r.URL.Path`」⇒ ★ **漏判** ⇒ ★ 分发器混进差异清单 ★
//	★ ⇒ ⇒ ★ 所以要**顺着赋值把污点传下去**（★ 迭代到不动点 ★）★★
func pathTaintedIdents(fn *ast.FuncDecl) map[string]bool {
	tainted := map[string]bool{}
	// ★ 迭代到不动点（★ 实测最深 2 跳：★ `path` ⇒ ★ `parts` ★）★★
	for round := 0; round < 4; round++ {
		changed := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			st, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, lhs := range st.Lhs {
				if i >= len(st.Rhs) {
					continue
				}
				id, ok := lhs.(*ast.Ident)
				if !ok || tainted[id.Name] {
					continue
				}
				if isPathDerived(st.Rhs[i], tainted) {
					tainted[id.Name] = true
					changed = true
				}
			}
			return true
		})
		if !changed {
			break
		}
	}
	return tainted
}

// findFuncDecl 在文件集合里按名字找一个函数／方法（★ 稳定顺序、★ 首个命中 ★）。
func findFuncDecl(files []*ast.File, funcName string) *ast.FuncDecl {
	for _, file := range files {
		for _, decl := range file.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == funcName && d.Body != nil {
				return d
			}
		}
	}
	return nil
}
