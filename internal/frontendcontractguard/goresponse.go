package frontendcontractguard

// goresponse.go —— ★「Go 函数返回给前端的顶层 JSON 键集」的 AST 级提取器 ★。
//
// ★★★ **为什么必须是 AST（★ 而不能是正则 ★）★★★：
//
//	★ 响应构造有**四种形态**（★ 本轮实测全仓命中 ★）：
//	  ① `writeJSON(w, code, map[string]any{...})`（★ 内联 map 字面量 ★）
//	  ② `resp := map[string]any{...}` ＋ `writeJSON(w, code, resp)`
//	     （★ **且带 `resp["k"] = v` 动态写入** ★）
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
//	★ ⇒ ⇒ ★★ **把一处真漂移包庇成了「契约一致」** ★★
//	★ ⇒ ⇒ 本提取器用 AST 的**结构位置**表达深度：★
//	  ★ 顶层 map 字面量的元素是 `KeyValueExpr`（★ 取它的键 ★）
//	  ★ 嵌套 map 字面量是某个 `KeyValueExpr` 的**值** ⇒ ★ **不是顶层元素** ⇒ ★ 天然不取 ★
//
// ★★★ **★★ 「必然／条件／不确定」三态为什么必需（★ L223 轮实测撞到的假红源 ★）★★**：
//
//	★ **两臂都写**的键（★ 最常见的形态 ★）：
//	  ★ `if err != nil { resp["selected_node"] = nil } else { resp["selected_node"] = view }` ★
//	★ ⇒ ★ 该键**两条路径都会写** ⇒ ★ 它是**必然返回** ★
//	★ ⇒ ★ 而「动态写入 ⇒ 条件」这个两值分类**会把它误判成条件** ★
//	★ ⇒ ⇒ ★ **前端把它声明成必填就会被误判为漂移** ⇒ ★ **假红** ★
//	★ ⇒ ⇒ ★ 必须做 must／may 数据流分析（★ 本文件 `analyzeStmts` ★）★
//
//	★ **循环／switch** 里写的键：★ 循环可能零次 ⇒ ★ **判不了** ⇒ ★ 单列第三态 ★
//	  ⇒ ★ C9 规则①**不拿它判红**（★ 宁可漏判、★ 不可假红 ★）★★
//
// ★★★ **委托跟随（★ L223 轮实测撞到 ★）★★★：
//
//	★ `handleLogsRoot`（★ `/api/logs` 的路由 handler ★）**自己不写响应** ★
//	★ 它 `h.listLogs(w, r)` 委托给另一个方法 ★
//	★ ⇒ ★ 只看路由 handler 会提取出**空键集** ⇒ ★ **看起来像「后端不返回任何字段」** ★
//	★ ⇒ ⇒ ★ 本提取器在「本函数没有 writeJSON」时**跟随唯一的一跳委托** ★
//
// ★★★ **诚实边界 ★★★：
//
//	★ ① `writeJSON` 的响应实参若是**函数调用**（★ 如 `toProxyNodeView(node)` ★）⇒
//	  ★ 本提取器**解析不出来** ⇒ ★ **直接报错**（★ 而不是静默少取几个键 ★）
//	  ⇒ ★ 「报错」会变成门上的违规 ⇒ ★ **宁可红、不可假装绿** ★
//	★ ② 只认 `writeJSON`（★ 不认 `writeError`／`writeInternalErr` ★）⇒ ★ 错误路径不算响应 ★
//	★ ③ struct 形态按 **json tag** 取键（★ 无 tag 时取字段名、★ `json:"-"` 跳过 ★）
//	★ ④ must／may 分析**只看直接赋值与分支结构**；★ 循环／switch 里的写入归「不确定」 ★
//	★ ⑤ 委托只跟随**一跳**、★ 且要求候选**唯一**（★ 多候选 ⇒ ★ 报错、★ 不猜 ★）

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// goResponseShape 是一个 Go 函数的响应**形状**。
type goResponseShape struct {
	// Func 是函数名（★ 稳定键的一部分 ★）。
	Func string
	// Always 是**必然返回**的顶层键（★ map 字面量／struct tag／无分支写入 ★）。
	Always []string
	// Conditional 是**条件返回**的顶层键（★ 只在某个分支里被写入 ★）。
	Conditional []string
	// Uncertain 是**判不了**的顶层键（★ 只在循环／switch 里被写入 ★）。
	//
	// ★★★ **为什么要有第三态（★ 本轮实测出来的假红源 ★）★★★：
	//
	//	★ 「动态写入 ⇒ 条件返回」这个两值分类**太粗** ⇒ ★
	//	  ★ `if err != nil { resp["k"] = … } else { resp["k"] = … }`（★ **两臂都写** ★）★
	//	  ★ 也被判成「条件」⇒ ★ **前端把它声明成必填就会被误判为漂移** ★★
	//	★ ⇒ ⇒ ★ 必须区分「**两臂都写**」（★ 必然 ★）与「**只在一臂写**」（★ 条件 ★）★
	//	★ ⇒ ⇒ ★ 而**循环／switch** 里的写入**判不了**（★ 循环可能零次 ★）
	//	  ⇒ ★ 单列第三态 ⇒ ★ **C9 规则①不拿它判红**（★ 宁可漏判、★ 不可假红 ★）
	Uncertain []string
	// Variants 是**各个 2xx 调用点各自的「必然返回」键集**（★ 去重、★ 稳定排序 ★）。
	//
	// ★★★ **★ 为什么要有它（★ L227 轮实测撞到的通用假阳源 ★）★★★：
	//
	//	★ 一个 handler 可以有**互斥的多条成功分支**、★ 且**每条分支的形状不同** ★
	//	★ 实测锚点：★ `admin/auth.go#handleLogin`（★ JWT 登录 ／ legacy admin-key 兜底 ★）
	//	  ★ JWT 分支返回 {access_token,token_type,expires_at,token_source,user} ★
	//	  ★ legacy 分支返回 {api_key,key_prefix} ★
	//	★ ⇒ ★ 两组键**互不相交** ⇒ ★ 「必然返回」＝ **交集** ＝ **空集** ★
	//	★ ⇒ ★ 前端把 `access_token` 声明成必填 ⇒ ★ **必然被判成「必填越界」** ★
	//	★ ⇒ ★ 但那是**假阳**：★ 前端声明的是「**我走的那条分支**上它必然有」 ★
	//	★ ⇒ ⇒ ★ 所以要**保留每个分支各自的形状** ⇒ ★ 让人能看清「★ 是哪一组 ★」★★
	//
	// ★ **门（C9）的口径不变**（★ 仍是「必填 ⊆ 交集」★）★★
	//	★ ⇒ ★ 因为门要**零假阳**、★ 且「一个端点有两种形状」本身**就该被拆成两个端点** ★
	//	★ ⇒ ★ Variants 是给**量具／人工**看清全貌用的 ★
	Variants [][]string
	// DynamicUnknown 是「★ 这个响应里有**键名判不出来**的写入 ★」。
	//
	// ★★★ **★ 为什么要有它（★ L231 轮实测撞到的通用缺口 ★）★★★：
	//
	//	★ `fields[key] = value`（★ key 来自 **json.Unmarshal 出来的数据** ★）★
	//	  ★ 或 `response["top_"+group] = entries`（★ 键名是**拼接**的 ★）★
	//	★ ⇒ ★ 这类写入的键**列不出来** ⇒ ★ 形状的键集**不完整** ★
	//	★ ⇒ ★ 而前端声明的必填字段**可能正在那堆未知键里** ★
	//	★ ⇒ ⇒ ★ 「必填越界」（★ 前端要、★ 我们说没有 ★）与「死声明」
	//	  ★ （★ 前端有、★ 我们说没有 ★）**两条都不能判** ★
	//	★ ⇒ ⇒ ★ 所以调用方必须**显式处理它**（★ 归「不可判定」桶 ★）★★
	//
	// ★★★ **★ 诚实边界 ★★★：
	//
	//	★ 这是**保守方向**的判定（★ 宁可漏判、★ 不可假红 ★）★★
	//	★ ⇒ ★ 「Go 不返回某个键」那种真漂移**仍要靠别的键集变化**才抓得到 ★
	//	★ ⇒ ★ 所以**登记**这类端点时仍要**人工核对**（★ 本字段只是「机器判不了」★）★★
	DynamicUnknown bool
}

// MultiShape 判断一个端点是不是「多个互斥形状」（★ 交集为空、★ 但并集非空 ★）。
//
// ★ ★ **判据：★ 交集为空 ＋ 并集非空 ★**（★ 也就是「分支之间的键完全不相交」 ★）
func (s goResponseShape) MultiShape() bool {
	return len(s.Always) == 0 && len(s.Variants) >= 2
}

// All 返回全部顶层键（★ 必然 ＋ 条件 ＋ 不确定 ★）。
func (s goResponseShape) All() []string {
	out := make([]string, 0, len(s.Always)+len(s.Conditional)+len(s.Uncertain))
	out = append(out, s.Always...)
	out = append(out, s.Conditional...)
	out = append(out, s.Uncertain...)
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
	return goResponseShapeOfFile([]*ast.File{file}, funcName, map[string]bool{})
}

// goResponseShapeOfFiles 是**包级**入口（★ L227 轮 ★）。
//
// ★★★ **★ 为什么要有它（★ 两个同族缺口的共同修法 ★）★★：
//
//	★ ① **struct 定义在别的文件** ⇒ ★ 单文件查找**必然查不到** ⇒ ★ 形状**空** ★
//	  ★ 实测锚点：★ `admin/usage_trend_v2.go#handleUsageTrendV2` 用的
//	  ★ `usageTrendModelsResponse`／`usageTrendSeriesResponse` **定义在
//	  ★ `admin/usage_trend_series.go`** ⇒ ★ 单文件查找查不到 ⇒ ★ 形状空 ★
//	★ ② **委托目标在别的文件** ⇒ ★ `soleDelegate` 同样只看单文件 ⇒ ★ 跟不到 ★
//	★ ⇒ ⇒ ★ 两者的根因**同族**：★ 「结构信息不在本文件」 ★
//	★ ⇒ ⇒ ★ 本函数把**查找面**从单文件换成**整个包** ★
//	  ★ ★★ 语义（★ omitempty／嵌入内联／`json:"-"` ★）**完全沿用上游实现**、★ 不重写 ★★
func goResponseShapeOfFiles(files []*ast.File, funcName string) (goResponseShape, error) {
	return goResponseShapeOfFile(files, funcName, map[string]bool{})
}

// goResponseShapeOfFilesIn 是**声明文件优先**的包级入口（★ L231 轮 ★）。
//
// ★★★ **★ 为什么需要它（★ 同名方法取错函数 ⇒ 必然假阳 ★）★★★：
//
//	★ `ServeHTTP` 在 `admin` 包里**重名 12+ 处**（★ 每个 API 类型一个 ★）★
//	★ ⇒ ★ 只按**函数名**在整包里找 ⇒ ★ 取到的是**字母序最靠前**的那个 ★
//	★ ⇒ ★ 形状来自**别的端点** ⇒ ★ 拿它比某个端点的声明 ⇒ ★ **必然假阳** ★
//	★ ⇒ ⇒ ★ 实测锚点：★ `/api/admin/sessions/list`（★ `SessionListV2API.ServeHTTP` ★）
//	  ★ 与 `/api/admin/request-journeys/`（★ `RequestJourneyAPI.ServeHTTP` ★）★
//	  ★ 曾**拿到同一个** usage-trend 端点的形状 ⇒ ★ 前端 6 个必填字段
//	  ★ 全被误判成「死声明」⇒ ★ **8 条差异里有 3 条是这么来的** ★
//	★ ⇒ ⇒ ★ 本入口**先在声明文件里找**；★ 找不到才退回整包查找（★ 不猜 ★）★★
func goResponseShapeOfFilesIn(files []*ast.File, home *ast.File, funcName string) (goResponseShape, error) {
	return goResponseShapeOfFileScopedIn(files, home, funcName, map[string]bool{}, nil)
}

// goResponseShapeOfPath 取某个函数在**具体请求路径**下的响应形状（★ L231 轮 ★）。
//
// ★★★ **★ 它是「分发器 ⇒ 端点形状」的正解（★ 补的是哪块缺口 ★）★★★：
//
//	★ 一个 handler **按 URL 路径分派** ⇒ ★ 不同路径**各有各的**响应形状 ★
//	★ ⇒ ★ 「路由 ⇒ handler」派生出的形状是**分发器自己**的（★ 或者取不出来 ★）★
//	★ ⇒ ★ 拿它比某个端点的声明 ⇒ ★ **必然假阳** ★
//	★ ⇒ ⇒ ★ 本入口**先按路径裁剪分支**、★ 再提取形状 ⇒ ★ 得到的是「这个端点」的形状 ★
//
// ★★★ **★ 委托跟随也能穿过分发器（★ 关键 ★）★★★：
//
//	★ 裁剪后分支里若只剩**唯一**的一跳委托（★ `h.handleFormatAnomalyCount(w, r)` ★）★
//	★ ⇒ ★ 提取器跟随它 ⇒ ★ 拿到**叶子函数**的形状 ★
//	★ ⇒ ★ 所以「分支自己写响应」与「分支委托给叶子」**两种形态都覆盖** ★
func goResponseShapeOfPath(files []*ast.File, funcName string, scope pathRequest) (goResponseShape, error) {
	return goResponseShapeOfFileScoped(files, funcName, map[string]bool{}, &scope)
}

// goResponseShapeOfPathIn 是**声明文件优先**的路径裁剪入口（★ L231 轮 ★）。
//
// ★ 语义与 `goResponseShapeOfPath` 完全相同（★ 裁剪 ⇒ 提形状 ★）★
// ★ 差别只有一个：★ 函数**先在 `home` 文件里找**（★ 同名方法消歧 ★）★★
func goResponseShapeOfPathIn(files []*ast.File, home *ast.File, funcName string,
	scope pathRequest) (goResponseShape, error) {
	return goResponseShapeOfFileScopedIn(files, home, funcName, map[string]bool{}, &scope)
}

// goResponseShapeOfFile 是可跟随委托的入口（★ seen 防环 ★）。
func goResponseShapeOfFile(files []*ast.File, funcName string, seen map[string]bool) (goResponseShape, error) {
	return goResponseShapeOfFileScoped(files, funcName, seen, nil)
}

// findFuncDeclIn 在**优先文件**里找函数（★ 同名函数消歧 ★）。
//
// ★★★ **★ 语义（★ 不猜 ★）★★★：
//
//	★ `home != nil` 且 `home` 声明了它 ⇒ ★ **就用 `home` 里那个** ★
//	★ `home != nil` 但 `home` 没声明它 ⇒ ★ **退回整包按名字找**（★ 旧口径 ★）★
//	★ `home == nil` ⇒ ★ 整包按名字找（★ 旧口径 ★）★★
func findFuncDeclIn(files []*ast.File, home *ast.File, name string) *ast.FuncDecl {
	if home != nil {
		if d := funcDeclInFile(home, name); d != nil {
			return d
		}
	}
	for _, f := range files {
		if f == home {
			continue
		}
		if d := funcDeclInFile(f, name); d != nil {
			return d
		}
	}
	return nil
}

// funcDeclInFile 取一个文件里声明的某个函数／方法（★ 找不到 ⇒ nil ★）。
func funcDeclInFile(file *ast.File, name string) *ast.FuncDecl {
	if file == nil {
		return nil
	}
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == name && d.Body != nil {
			return d
		}
	}
	return nil
}

// homeOfFunc 找一个函数名**唯一**的声明文件（★ L231 轮 ★）。
//
// ★ ★★ **★ 多处声明 ⇒ 返回 nil（★ 不猜 ★）★★**：★
//
//	★ 此时退回「整包按名字找」（★ 旧口径 ★）★
//	★ ⇒ ★ 行为与旧口径**一致**、★ 不引入新的不确定性 ★
func homeOfFunc(files []*ast.File, name string) *ast.File {
	var hit *ast.File
	for _, f := range files {
		if funcDeclInFile(f, name) != nil {
			if hit != nil {
				return nil
			}
			hit = f
		}
	}
	return hit
}

// goResponseShapeOfFileScoped 是**带路径裁剪**的入口（★ L231 轮 ★）。
//
// ★★★ **★ scope 的语义（★ 关键 ★）★★★：
//
//	★ scope == nil ⇒ ★ **全量**函数体（★ 旧口径 ★）★
//	★ scope != nil ⇒ ★ **按 scope.path 裁剪后的**函数体（★ 只留该路径下可能执行的语句 ★）★
//
// ★★★ **★ 为什么裁剪要放在**这一层**（★ 而不是调用方 ★）★★★：
//
//	★ 裁剪后函数体里的 `writeJSON` **才是这个端点真实会写的** ★
//	★ ⇒ ★ 形状提取器直接复用既有实现 ⇒ ★ **must／may 分析、struct tag、
//	★   ★ 委托跟随**全部沿用**（★ 不重写一套 ★）★
func goResponseShapeOfFileScoped(files []*ast.File, funcName string, seen map[string]bool,
	scope *pathRequest) (goResponseShape, error) {
	return goResponseShapeOfFileScopedIn(files, nil, funcName, seen, scope)
}

// goResponseShapeOfFileScopedIn 是**带声明文件优先**的核心提取器（★ L231 轮 ★）。
//
// ★★★ **★ `home` 的语义（★ 关键 ★）★★★：
//
//	★ `home != nil` ⇒ ★ 函数**先在 `home` 这个文件里找** ★
//	★ ⇒ ★ 找不到才退回「整包按名字找」（★ 旧口径 ★）★
//	★ `home == nil` ⇒ ★ 整包按名字找（★ 旧口径 ★）★★
func goResponseShapeOfFileScopedIn(files []*ast.File, home *ast.File, funcName string,
	seen map[string]bool, scope *pathRequest) (goResponseShape, error) {
	if seen[funcName] {
		return goResponseShape{}, fmt.Errorf("函数 %s 委托成环（★ 别让它无限跟下去 ★）", funcName)
	}
	seen[funcName] = true
	defer delete(seen, funcName)

	// ★ 跨文件找函数（★ L227 轮：★ 单文件找 ⇒ ★ 跨文件的 handler 永远找不到 ★）★★
	// ★ **声明文件优先**（★ L231 轮：★ 同名方法必须落到自己那个文件 ★）★★
	fn := findFuncDeclIn(files, home, funcName)
	if fn == nil {
		return goResponseShape{}, fmt.Errorf("找不到函数 %s（★ 函数改名了？★）", funcName)
	}

	// ★★★ **★ 路径裁剪（★ L231 轮 ★）★★
	//
	// ★ 裁剪后的函数体用一个**影子 FuncDecl** 承载（★ 只换 Body ★）★★
	// ★ ⇒ ★ 下游所有提取逻辑（★ mapLits／dyn／writeJSONCalls／soleDelegate ★）
	// ★   ★ **一个字都不用改** ★
	body := fn.Body
	if scope != nil {
		kept := pruneFuncForPath(fn, *scope)
		body = &ast.BlockStmt{List: kept}
	}

	// ── 符号表：★ 变量 → 它被赋成的字面量／struct 类型名 ★
	mapLits := map[string]*ast.CompositeLit{}
	structLits := map[string]string{}
	// ★★★ **★ 函数内声明的 struct 类型（★ L231 轮补 ★）★★
	//
	// ★ **既有提取器只在**包里**找类型定义（★ `goJSONTagsOfStruct` ★）** ★
	// ★ ⇒ ★ 函数体内 `type tenantUsage struct { … }` 这种**局部类型** ★
	// ★   **永远找不到** ⇒ ★ 形状**空** ⇒ ★ 前端声明的键全成「死声明」⇒ ★ **假阳** ★
	// ★ 实测锚点：★ `admin/usage.go#usageByTenant` 的 `type tenantUsage struct{…}` ★
	// ★   ⇒ ★ `/api/usage/by-tenant` 的 8 个必填字段全被误判 ★
	localStructs := map[string]*ast.StructType{}
	ast.Inspect(body, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return true
		}
		localStructs[ts.Name.Name] = st
		return true
	})

	// ★★★ **★ `var x SomeStruct` 形态（★ L231 轮补 ★）★★
	//
	// ★ **既有提取器只认 `x := …` 赋值**、★ **不认 `var` 声明** ★
	// ★ ⇒ ★ `var counts FormatAnomalyCounts` 声明出来的响应变量 **解析不出来** ★
	// ★   ⇒ ★ 门报「响应变量来源解析不出来」⇒ ★ **提取失败**（★ 而不是假红 ★）★
	// ★ ⇒ ★ 仓内这种形态 **207 处**（★ 生产代码与测试都有 ★）⇒ ★ **是通用盲区** ★
	// ★ ⇒ ⇒ ★ 本轮补上：★ `var x T` ⇒ ★ x 的类型是 T ★
	ast.Inspect(body, func(n ast.Node) bool {
		decl, ok := n.(*ast.DeclStmt)
		if !ok {
			return true
		}
		gd, ok := decl.Decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			return true
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			typeName := ""
			switch t := vs.Type.(type) {
			case *ast.Ident:
				typeName = t.Name
			case *ast.StarExpr:
				if id, ok := t.X.(*ast.Ident); ok {
					typeName = id.Name
				}
			}
			if typeName == "" {
				continue
			}
			for _, name := range vs.Names {
				structLits[name.Name] = typeName
			}
		}
		return true
	})

	ast.Inspect(body, func(n ast.Node) bool {
		st, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, lhs := range st.Lhs {
			if i >= len(st.Rhs) {
				continue
			}
			l, ok := lhs.(*ast.Ident)
			if !ok {
				continue
			}
			lit, typeName := compositeLitOf(st.Rhs[i])
			if lit == nil {
				// ★★★ **★ 新形态：响应变量来自「带闭包结果的调用」（★ 2026-12-22 W52 轮补 ★）** ★★★
				//
				// ★ **起因（★ 实测、★ 不是推测 ★）**：★ 08b61f059fa／85e3030938 的
				// ★ writeJSON 迁移把 `writeJSON(w, 200, LogFilesListResponse{…})` 改成了
				// ★   `resp, err := computeCached(ctx, cache, key, 15*time.Second,
				// ★       func(_ context.Context) (LogFilesListResponse, error) { … })`
				// ★   ＋ `writeJSON(w, 200, resp)`
				// ★ ⇒ ★ 响应变量**不再是字面量**、★ 而是**调用结果** ⇒ ★ 既不在 mapLits
				// ★ 里、★ 也不在 structLits 里 ⇒ ★ 提取器解析不出来 ⇒ ★ 门报
				// ★ 「响应变量来源解析不出来」（★ 那是**提取失败**、★ 不是假红 ★）★
				// ★ ⇒ ★ 本分支从闭包的**具名结果类型**反推形状 ★
				// ★（★ 只认「单值 ＋ error」那一种闭包形态 ★；★ 认不出就交回原判据 ★）。
				if tn := closureResultTypeName(st.Rhs[i]); tn != "" {
					structLits[l.Name] = tn
				}
				continue
			}
			if typeName == "" {
				mapLits[l.Name] = lit
			} else {
				structLits[l.Name] = typeName
			}
		}
		return true
	})

	// ── 动态写入的 must／may 分析（★ 分支感知 ★）★★
	dyn := analyzeStmts(body.List)

	allCalls := writeJSONCallsOf(body)
	if len(allCalls) == 0 {
		// ★ 本函数不写响应 ⇒ ★ 跟随唯一的一跳委托（★ `/api/logs` 的形态 ★）
		if target, ok := soleDelegateOf(body, fn, files); ok {
			// ★ 委托目标**用它自己的声明文件**定位（★ 不用上游那个 home ★）
			// ★ ⇒ ★ 免得委托目标与上游 handler **同名**时取错 ★
			return goResponseShapeOfFileScopedIn(files, homeOfFunc(files, target), target, seen, scope)
		}
		return goResponseShape{}, fmt.Errorf("%s：函数体内没有 writeJSON、★ 且找不到唯一的一跳委托", funcName)
	}

	// ★★★ **★ 逐「调用点」算形状（★ 2026-12-01 审计轮 F1 修 ★）★★ ★★
	//
	//	★ 一个函数里常有**多条互斥的响应路径**（★ 早退分支 ＋ 正常分支 ★）★
	//	★ ⇒ ★ 若把各调用点的键**并集**当成「必然返回」⇒ ★
	//	  ★ 只在一条路径上出现的键会被**误判成必然** ★
	//	★ ⇒ ★ 前端把它声明成必填 ⇒ ★ 运行时**恒 undefined** ⇒ ★ **假绿** ★
	//	★ ⇒ ⇒ ★ 必须**逐调用点算**、★ 再**取交集**（★ 交集 ＝ 每条路径都有的键 ★）★★
	//
	//	★ 实测锚点（★ 真实端点 ★）：★ `admin/proxy.go#healthCheckProxyNode` ★
	//	  ★ 早退（不可拨号）＝ {ok,id,dialable,reason,detail} ★
	//	  ★ 正常（探测完成）＝ {ok,id,dialable,status,response_time_ms,health_status} ★
	//	  ★ ⇒ ★ 交集 ＝ {ok,id,dialable} ⇒ ★ `reason`/`detail`/`status` 等**不是必然** ★
	var sites []*siteFacts
	// ★ 业务失败信封的键集（★ 2xx ＋ 顶层 `error` 键 ⇒ ★ 见 isBusinessErrorEnvelope ★）
	var envelopeKeys []string
	for _, call := range allCalls {
		kind := writeJSONRespKind(call)
		if kind == respError {
			// ★ 4xx/5xx 的响应**不是成功响应形状** ⇒ ★ 完全不参与（★ F2 修 ★）
			continue
		}
		sf, err := siteFactsOf(files, call, dyn, mapLits, structLits, localStructs, kind)
		if err != nil {
			return goResponseShape{}, fmt.Errorf("%s：%w", funcName, err)
		}
		if kind == respSuccess && isBusinessErrorEnvelope(call, mapLits) {
			// ★ **状态码 200 但响应体带顶层 `error` 键** ⇒ ★ 那是**业务失败信封** ★
			// ★ ⇒ ★ 它**不是成功响应形状** ⇒ ★ **不进「必然返回」的交集** ★
			// ★ ⇒ ★ 但它的键**仍进「可能返回」的并集**（★ 客户端确实能观测到 ★）
			// ★ ⇒ ★ 所以归「条件」：★ 只在那条失败路径上出现 ★
			for k := range sf.always {
				envelopeKeys = append(envelopeKeys, k)
			}
			continue
		}
		sites = append(sites, sf)
	}
	if len(sites) == 0 {
		return goResponseShape{}, fmt.Errorf("%s：函数体内没有 2xx 的成功 writeJSON"+
			"（★ 找到的 %d 处全是错误响应／业务失败信封 ★）", funcName, len(allCalls))
	}

	// ★ 跨调用点合并：★ always ＝ **交集**（★ 每条路径都有的键 ★）★
	always := map[string]bool{}
	for k := range sites[0].always {
		always[k] = true
	}
	for _, sf := range sites[1:] {
		for k := range always {
			if !sf.always[k] {
				delete(always, k)
			}
		}
	}
	conditional := map[string]bool{}
	uncertain := map[string]bool{}
	for _, sf := range sites {
		for k := range sf.always {
			conditional[k] = true
		}
		for k := range sf.conditional {
			conditional[k] = true
		}
		for k := range sf.uncertain {
			uncertain[k] = true
		}
	}
	// ★ 优先级：★ always ＞ conditional ＞ uncertain ★
	for k := range always {
		delete(conditional, k)
		delete(uncertain, k)
	}
	for k := range conditional {
		delete(uncertain, k)
	}
	// ★ 业务失败信封的键 ⇒ ★ 归「条件」（★ 只在失败那条路径上出现 ★）
	for _, k := range envelopeKeys {
		if !always[k] {
			conditional[k] = true
		}
	}

	shape := goResponseShape{Func: funcName}
	for k := range always {
		shape.Always = append(shape.Always, k)
	}
	for k := range conditional {
		if !always[k] {
			shape.Conditional = append(shape.Conditional, k)
		}
	}
	for k := range uncertain {
		if !always[k] && !conditional[k] {
			shape.Uncertain = append(shape.Uncertain, k)
		}
	}
	sort.Strings(shape.Always)
	sort.Strings(shape.Conditional)
	sort.Strings(shape.Uncertain)
	// ★ **各调用点各自的必然键集**（★ 去重、★ 稳定排序 ★）★。
	shape.Variants = shapeVariants(sites)
	// ★ 任一调用点的载荷里有「键名判不出来」的写入 ⇒ ★ 形状**不完整** ★
	for _, sf := range sites {
		if sf.hasUnknown {
			shape.DynamicUnknown = true
			break
		}
	}
	return shape, nil
}

// shapeVariants 取各 2xx 调用点各自的「必然返回」键集（★ 去重、★ 稳定排序 ★）。
func shapeVariants(sites []*siteFacts) [][]string {
	seen := map[string]bool{}
	var out [][]string
	for _, sf := range sites {
		keys := make([]string, 0, len(sf.always))
		for k := range sf.always {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		id := strings.Join(keys, ",")
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, keys)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.Join(out[i], ",") < strings.Join(out[j], ",")
	})
	return out
}

// siteFacts 是**某一个 writeJSON 调用点**上的键集三态。
//
// ★★★ **为什么必须按「调用点」算（★ 2026-12-01 审计轮 F1 修 ★）★★★：
//
//	★ 一个函数里常有**多条互斥的响应路径**（★ 早退分支 ＋ 正常分支 ★）★
//	★ ⇒ ★ 若把各调用点的键**并集**当成「必然返回」⇒ ★
//	  ★ 只在一条路径上出现的键会被**误判成必然** ★
//	★ ⇒ ★ 前端把它声明成必填 ⇒ ★ 运行时**恒 undefined** ⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 必须**逐调用点算**、★ 再**取交集**（★ 交集 ＝ 每条路径都有的键 ★）★★
//
// ★★ **它与上游 L223 的 must／may 分析是**正交**的两件事 ★★：
//
//	★ 上游 L223 解的是「**同一个响应变量**上的动态写入」（★ `resp["k"] = v` ★）
//	  ★ 在 if/else 两臂都写 ⇒ 必然；只在一臂写 ⇒ 条件 ★
//	★ 本轮 F1 解的是「**多个 writeJSON 调用点**之间」（★ 各自独立的响应字面量 ★）
//	★ ⇒ ★ **两者都要做** ⇒ ★ 才既不假红、★ 也不假绿 ★★
type siteFacts struct {
	// always 是**这个调用点上必然出现**的键。
	always map[string]bool
	// conditional 是**这个调用点上有条件出现**的键。
	conditional map[string]bool
	// uncertain 是**这个调用点上判不了**的键（★ 循环／switch 写入、★ 或状态码判不出来 ★）。
	uncertain map[string]bool
	// hasUnknown 是「★ 这个调用的载荷里有**键名判不出来**的写入 ★」。
	//
	// ★★★ **★ 为什么要有它（★ L231 轮 ★）★★★：
	//
	//	★ `fields[key] = value`（★ key 来自**数据** ★）⇒ ★ 键集合**不完整** ★
	//	★ ⇒ ★ 我们**看不到**前端声明的某个必填字段是不是正在那堆未知键里 ★
	//	★ ⇒ ⇒ ★ 「必填越界」与「死声明」**两条都不能判**（★ 不可判定 ≠ 对 ★）★★
	hasUnknown bool
}

// siteFactsOf 算**单个 writeJSON 调用点**上的键集三态。
//
// ★ kind ＝ 该调用的响应类别（★ 成功／错误／判不了 ★）：
//
//	★ 成功 ⇒ ★ 键照常归类 ★
//	★ 错误 ⇒ ★ **不建调用点**（★ 由调用方跳过 ★）
//	★ 判不了 ⇒ ★ 键**全部归「不确定」**（★ 保守：★ 不进「必然」★）
func siteFactsOf(files []*ast.File, call *ast.CallExpr, dyn *dynFacts,
	mapLits map[string]*ast.CompositeLit, structLits map[string]string,
	localStructs map[string]*ast.StructType,
	kind respKind) (*siteFacts, error) {

	sf := &siteFacts{
		always:      map[string]bool{},
		conditional: map[string]bool{},
		uncertain:   map[string]bool{},
	}
	if len(call.Args) < 3 {
		return nil, fmt.Errorf("writeJSON 调用形态异常（★ 少于三个实参 ★）")
	}

	// ★ 状态码判不出来 ⇒ ★ 整个调用点归「不确定」（★ 不进「必然」★）
	put := func(keys []string) {
		for _, k := range keys {
			if kind == respUnknown {
				sf.uncertain[k] = true
			} else {
				sf.always[k] = true
			}
		}
	}
	putCond := func(keys []string) {
		for _, k := range keys {
			if kind == respUnknown {
				sf.uncertain[k] = true
			} else {
				sf.conditional[k] = true
			}
		}
	}

	switch e := call.Args[2].(type) {
	case *ast.CompositeLit:
		if typeName, ok := e.Type.(*ast.Ident); ok {
			// ★ struct 字面量 ⇒ ★ 取该 struct 的 json tag ★
			a, c := goJSONTagsOfTypeName(files, localStructs, typeName.Name)
			put(a)
			putCond(c)
			return sf, nil
		}
		if st, ok := e.Type.(*ast.StructType); ok {
			// ★★ **匿名 struct 响应**（★ L227 轮新增 ★）★★
			// ★ 实测锚点：★ `admin/user_usage_stats_v2.go#handleUserUsageSummaryV2`
			// ★   的 `writeJSON(w, 200, struct { … }{…})` ★
			// ★ ⇒ ★ 之前 Type 不是 Ident ⇒ ★ **被当成 map 字面量** ⇒ ★ 键集取错 ⇒ ★ **假阳** ★
			a, c := goJSONTagsOfStructType(files, st, map[string]bool{})
			put(a)
			putCond(c)
			return sf, nil
		}
		put(compositeLitTopKeys(e))
	case *ast.UnaryExpr:
		// ★ `&SomeStruct{}` ⇒ ★ 取该 struct 的 json tag ★
		lit, typeName := compositeLitOf(e)
		if lit == nil || typeName == "" {
			return nil, fmt.Errorf("writeJSON 的响应实参是取址表达式、★ 但不是 struct 字面量 ★")
		}
		a, c := goJSONTagsOfTypeName(files, localStructs, typeName)
		put(a)
		putCond(c)
	case *ast.Ident:
		lit, isMap := mapLits[e.Name]
		if isMap {
			put(compositeLitTopKeys(lit))
		}
		typeName, isStruct := structLits[e.Name]
		if isStruct {
			a, c := goJSONTagsOfTypeName(files, localStructs, typeName)
			put(a)
			putCond(c)
		}
		// ★ 动态写入按变量名归类（★ must ⇒ 必然；★ 单分支 ⇒ 条件；★ 循环 ⇒ 不确定 ★）
		for k := range dyn.must[e.Name] {
			if kind == respUnknown {
				sf.uncertain[k] = true
			} else {
				sf.always[k] = true
			}
		}
		for k := range dyn.cond[e.Name] {
			if kind == respUnknown {
				sf.uncertain[k] = true
			} else {
				sf.conditional[k] = true
			}
		}
		for k := range dyn.loop[e.Name] {
			sf.uncertain[k] = true
		}
		// ★ 载荷变量上有「键名判不出来」的写入 ⇒ ★ 这个调用的键集**不完整** ★
		if dyn.unknown[e.Name] {
			sf.hasUnknown = true
		}
		if !isMap && !isStruct {
			return nil, fmt.Errorf("writeJSON 的响应变量 %q 的来源解析不出来"+
				"（★ 既没有 map 字面量赋值、★ 也不是 struct ★）", e.Name)
		}
	default:
		return nil, fmt.Errorf("writeJSON 的响应实参形态不支持（%T）"+
			"（★ 例：响应是函数调用 toProxyNodeView(node) ⇒ ★ 本提取器解析不了 ★）", call.Args[2])
	}
	return sf, nil
}

// isBusinessErrorEnvelope 判断一个 **2xx** 写出调用是不是「业务失败信封」。
//
// ★★★ **★ 为什么需要它（★ L231 轮实测撞到的假阳 ★）★★★：
//
//	★ 仓里有一批**状态码 200、★ 但响应体带顶层 `error` 键**的失败路径 ★
//	  ★ 实测锚点：★ `admin/model_name_mapping.go` 的两处查询失败 ★
//	    ★ `writeJSON(w, http.StatusOK, map[string]any{"items": …, "error": err.Error()})` ★
//	  ★ 以及 `admin/free_pool_extra.go` 的四处 `{"ok": false, "error": "…"}` ★
//	    ★ 以及 `admin/models.go`／`admin/routing.go` 各一处 ★
//	★ ⇒ ★ 它们**不是成功响应形状**（★ 失败路径 ★）⇒ ★ 不该参与「必然返回」的交集 ★
//	★ ⇒ ★ 否则交集被拉成 `["items","total"]` ⇒ ★ 前端声明的 `page`／`page_size`／
//	  ★ `page_count` 这些**成功路径才有的键**全被误判成「必填越界」⇒ ★ **假阳** ★
//
// ★★★ **★ 判据（★ 保守 ★）★★★：
//
//	★ 状态码是 **2xx**（★ 4xx／5xx 本来就不参与 ★）★
//	★ 且 载荷是**map 字面量**（★ 或绑到 map 字面量的变量 ★）★
//	★ 且 它的**顶层键集**里有一个 `error` 键 ★
//	★ ⇒ ★ 判「业务失败信封」⇒ ★ 完全不参与成功形状 ★
//
// ★★★ **★ 为什么只认 map 字面量（★ 不认 struct ★）★★★：
//
//	★ struct 响应是**显式声明的契约类型**（★ 它的字段名是**设计出来的** ★）★
//	★ ⇒ ★ 一个带 `error` 字段的 struct 可能是**合法的成功响应**（★ 部分成功语义 ★）★
//	★ ⇒ ★ 所以**不猜**、★ 只认 map 字面量这种**明显是失败信封的形态** ★
//
// ★★★ **★ 诚实边界 ★★★：
//
//	★ 本判据是**形态判据**（★ 「2xx ＋ 顶层 `error` 键」★）★
//	★ ⇒ ★ 若将来出现**成功响应也带顶层 `error` 键**（★ 如「部分成功」语义 ★）★
//	  ★ ⇒ ★ 会被误判成失败信封 ⇒ ★ **必须改判据**（★ 而不是加例外名单 ★）★★
func isBusinessErrorEnvelope(call *ast.CallExpr, mapLits map[string]*ast.CompositeLit) bool {
	if len(call.Args) < 3 {
		return false
	}
	var lit *ast.CompositeLit
	switch e := call.Args[2].(type) {
	case *ast.CompositeLit:
		// ★ struct 字面量（★ 具名或匿名 ★）⇒ ★ 是显式契约类型 ⇒ ★ 不判 ★
		switch e.Type.(type) {
		case *ast.Ident, *ast.StructType:
			return false
		}
		lit = e
	case *ast.Ident:
		l, ok := mapLits[e.Name]
		if !ok {
			return false
		}
		lit = l
	default:
		return false
	}
	for _, k := range compositeLitTopKeys(lit) {
		if k == "error" {
			return true
		}
	}
	return false
}

// respKind 是一个 writeJSON 调用的**响应类别**。
type respKind int

const (
	// respSuccess 是 2xx（★ 成功响应形状 ★）。
	respSuccess respKind = iota
	// respError 是 4xx/5xx（★ 错误响应 ⇒ **不是**成功响应形状 ★）。
	respError
	// respUnknown 是状态码判不出来（★ ⇒ 归「不确定」★）。
	respUnknown
)

// writeJSONRespKind 判定一个 writeJSON 调用的响应类别。
//
// ★★★ **★ 为什么必须按状态码分类（★ 2026-12-01 审计轮 F2 修 ★）★★★：
//
//	★ `writeJSON(w, http.StatusInternalServerError, map[string]any{"error": …})` ★
//	★ ⇒ ★ 那是**错误响应**、★ 不是成功响应形状 ★
//	★ ⇒ ★ 若把它算进「必然返回」⇒ ★ 前端声明 `error` 为必填 ⇒ ★
//	  ★ 运行时（成功路径上）**恒 undefined** ⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 只认 **2xx** ★
//
// ★ 状态码判不出来（★ 形如 `writeJSON(w, code, v)` ★）⇒ ★ 归「不确定」★
//
//	★ **不进「必然」**（★ 保守 ★）★ **但仍进「可能返回」**（★ `All()` ★）★
func writeJSONRespKind(call *ast.CallExpr) respKind {
	if len(call.Args) < 2 {
		return respUnknown
	}
	code, ok := intLitOf(call.Args[1])
	if !ok {
		// ★ `http.StatusOK` 这类**选择器常量** ⇒ ★ 按名字判定 ★
		if name, ok := selectorConstName(call.Args[1]); ok {
			if v, known := httpStatusByName[name]; known {
				if v >= 200 && v < 300 {
					return respSuccess
				}
				return respError
			}
		}
		return respUnknown
	}
	if code >= 200 && code < 300 {
		return respSuccess
	}
	return respError
}

// intLitOf 取整数字面量的值。
func intLitOf(expr ast.Expr) (int, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return 0, false
	}
	n, err := strconv.Atoi(lit.Value)
	if err != nil {
		return 0, false
	}
	return n, true
}

// selectorConstName 取 `http.StatusOK` 这类选择器常量的**末段名**（★ 如 StatusOK ★）。
func selectorConstName(expr ast.Expr) (string, bool) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return "", false
	}
	return sel.Sel.Name, true
}

// httpStatusByName 是本门认识的 `net/http` 状态码常量名 → 数值。
//
// ★ 只收**本门已登记的 Go 真源里真实用到的**那些（★ 收到的是「常量名」而非任意标识符 ★）。
//
// ★★★ **★ 它必须**跟着登记走**（★ 由 `TestHTTPStatusMapCoversRepoUsage` 棘轮盯住 ★）★★★：
//
//	★ 若某天 `admin/logs.go` 之类开始用一个新的状态码常量、★ 而这里没登记 ⇒ ★
//	★   它会被判成「解析不出来」⇒ ★ 归「不确定」⇒ ★
//	★   ⇒ ★ 该错误路径的键**进了「可能返回」集** ⇒ ★ **C10 的登记对拍会红** ★
//	★ ⇒ ⇒ ★ 那正是本门**应该**红的时刻（★ 「登记与源码不一致」★）★
//	★ ⇒ ⇒ ★ **补一行即可**（★ 本轮实测：★ `admin/logs.go` 的 `StatusRequestEntityTooLarge` ★
//	★   **就是加强后的判据抓出来的** ★）★★
var httpStatusByName = map[string]int{
	// ★ 2xx ★
	"StatusOK":                200,
	"StatusCreated":           201,
	"StatusAccepted":          202,
	"StatusNoContent":         204,
	"StatusResetContent":      205,
	"StatusPartialContent":    206,
	"StatusMultipleChoices":   300,
	"StatusNotModified":       304,
	"StatusTemporaryRedirect": 307,
	"StatusPermanentRedirect": 308,
	// ★ 4xx ★
	"StatusBadRequest":                   400,
	"StatusUnauthorized":                 401,
	"StatusPaymentRequired":              402,
	"StatusForbidden":                    403,
	"StatusNotFound":                     404,
	"StatusMethodNotAllowed":             405,
	"StatusNotAcceptable":                406,
	"StatusConflict":                     409,
	"StatusGone":                         410,
	"StatusRequestEntityTooLarge":        413,
	"StatusRequestedRangeNotSatisfiable": 416,
	"StatusExpectationFailed":            417,
	"StatusUnprocessableEntity":          422,
	"StatusLocked":                       423,
	"StatusFailedDependency":             424,
	"StatusTooEarly":                     425,
	"StatusUpgradeRequired":              426,
	"StatusPreconditionRequired":         428,
	"StatusTooManyRequests":              429,
	"StatusRequestHeaderFieldsTooLarge":  431,
	// ★ 5xx ★
	"StatusInternalServerError":     500,
	"StatusNotImplemented":          501,
	"StatusBadGateway":              502,
	"StatusServiceUnavailable":      503,
	"StatusGatewayTimeout":          504,
	"StatusHTTPVersionNotSupported": 505,
}

// dynFacts 是「某个响应变量上、动态写入的键」的三态归类。
type dynFacts struct {
	// must 是**必然写入**的键（★ 无条件写入、★ 或 if/else 两臂都写 ★）。
	must map[string]map[string]bool
	// cond 是**条件写入**的键（★ 只在某一条分支上写 ★）。
	cond map[string]map[string]bool
	// loop 是**判不了**的键（★ 只在循环／switch 里写 ★）。
	loop map[string]map[string]bool
	// scope 是「★ range 键变量 ⇒ 它穷尽遍历到的键集合 ★」（★ 只对**穷尽**的 range 有效 ★）。
	//
	// ★★★ **★ 为什么需要它（★ L227 轮实测撞到的通用缺口 ★）★★★：
	//
	//	★ `for key, value := range map[string]any{ "user_id": …, … } { fields[key] = … }` ★
	//	★ ⇒ ★ 写入的下标是 **range 变量**、★ 不是字符串字面量 ★
	//	★ ⇒ ★ 旧实现只看「下标是字面量」⇒ ★ **整条写入被丢弃** ★
	//	★ ⇒ ★ 于是 `fields` 只剩种子 map 的那几个键 ⇒ ★ 前端声明的必填字段全成「越界」 ★
	//	★ 实测锚点：★ `admin/user_usage_stats_v2.go#handleUserStatsV2` ★
	scope rangeScope
	// unknown 是「★ 键名判不出来 ★」的 map 变量集合（★ varName ⇒ true ★）。
	//
	// ★★★ **★ 为什么需要它（★ L231 轮实测撞到的通用缺口 ★）★★★：
	//
	//	★ ① `for key, value := range aggregate { fields[key] = value }` ★
	//	  ★ 其中 `aggregate` 来自 `json.Unmarshal` ⇒ ★ **键集合由数据决定** ★
	//	★ ② `response["top_"+group] = entries` ★
	//	  ★ 键名是**拼接**出来的 ⇒ ★ 静态分析**列不出**那些键 ★
	//	★ ⇒ ★ 这两种写入的键**既不在「必然」、★ 也不在「可能」** ★
	//	★ ⇒ ★ 而它们**确实存在** ⇒ ★ 前端声明的字段可能**正在其中** ★
	//	★ ⇒ ⇒ ★ 所以这类响应的键集是**不完整**的 ⇒ ★ 「必填越界」与「死声明」
	//	  ★ **两条都不适用**（★ 宁可漏判、★ 不可假红 ★）★★
	unknown map[string]bool
}

// rangeScope 是「range 键变量 ⇒ 穷尽遍历到的键集合」。
type rangeScope map[string][]string

// with 返回一个**追加了绑定**的新作用域（★ 不改原作用域 ★）。
func (sc rangeScope) with(keyVar string, keys []string) rangeScope {
	out := rangeScope{}
	for k, v := range sc {
		out[k] = v
	}
	if keyVar != "" {
		out[keyVar] = keys
	}
	return out
}

func newDynFacts() *dynFacts {
	return &dynFacts{
		must:    map[string]map[string]bool{},
		cond:    map[string]map[string]bool{},
		loop:    map[string]map[string]bool{},
		scope:   rangeScope{},
		unknown: map[string]bool{},
	}
}

func (d *dynFacts) add(bucket map[string]map[string]bool, varName, key string) {
	if bucket[varName] == nil {
		bucket[varName] = map[string]bool{}
	}
	bucket[varName][key] = true
}

// analyzeStmts 对一段语句做 must／may 数据流分析（★ 分支感知 ★）。
//
// ★★ **算法（★ 三桶 ★）★★：
//
//	★ **must**：★ 无条件执行的赋值；★ 或 if/else **两臂都写**（★ 交集 ★）★
//	★ **cond**：★ 只在一条分支上写（★ 并集减交集 ★）★
//	★ **loop**：★ 只在循环／switch 里写（★ 循环可能零次 ⇒ ★ 判不了 ★）★
//
// ★★ **★ 为什么必须做 must／may（★ 而不能「有写入就算条件」★）★★：
//
//	★ 两臂都写的键**必然返回** ⇒ ★ 若把它算成「条件」⇒ ★
//	  ★ 前端把它声明成必填就会被**误判为漂移** ⇒ ★ **假红** ★
//	★ ⇒ ⇒ ★ 这就是本轮把提取器从「两值」升级成「三态」的动因 ★
func analyzeStmts(stmts []ast.Stmt) *dynFacts {
	return analyzeStmtsWith(stmts, nil)
}

// analyzeStmtsWith 带**外层 range 作用域**地分析一段语句。
//
// ★ **为什么要传作用域**：★
//
//	★ 嵌套在穷尽 range 体内的写入（★ `fields[key] = v` ★）★
//	★ 必须知道「★ `key` 这个变量对应哪些键 ★」⇒ ★ 才能把键集合算进去 ★
func analyzeStmtsWith(stmts []ast.Stmt, scope rangeScope) *dynFacts {
	d := newDynFacts()
	if scope != nil {
		d.scope = scope
	}
	analyzeStmtList(d, stmts)
	return d
}

// analyzeStmtList 顺序处理一段语句（★ 合并各语句的结论 ★）。
func analyzeStmtList(d *dynFacts, stmts []ast.Stmt) {
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.AssignStmt:
			analyzeAssign(d, s)
		case *ast.IfStmt:
			thenSet := analyzeStmtsWith(s.Body.List, d.scope)
			var elseSet *dynFacts
			if s.Else != nil {
				elseSet = analyzeElse(s.Else, d.scope)
			} else {
				elseSet = newDynFacts()
				elseSet.scope = d.scope
			}
			mergeBranches(d, thenSet, elseSet)
		case *ast.ForStmt:
			mergeLoop(d, analyzeStmtsWith(s.Body.List, d.scope))
		case *ast.RangeStmt:
			// ★★★ **穷尽 range**（★ `for k, v := range <map 字面量> { … }` ★）★★
			// ★ 遍历的是**字面量** ⇒ ★ 每个键**一定**被访问到 ⇒ ★ 循环体里的写入**必然发生** ★
			// ★ ⇒ ★ 不再归「不确定」（★ 旧实现把 range 一律当「可能零次」★）★
			if keyVar, keys, ok := exhaustiveRangeKeys(s); ok {
				inner := analyzeStmtsWith(s.Body.List, d.scope.with(keyVar, keys))
				mergeExhaustive(d, inner)
				break
			}
			mergeLoop(d, analyzeStmtsWith(s.Body.List, d.scope))
		case *ast.SwitchStmt:
			mergeSwitch(d, s, d.scope)
		case *ast.BlockStmt:
			analyzeStmtList(d, s.List)
		case *ast.SelectStmt:
			for _, c := range s.Body.List {
				cc, ok := c.(*ast.CommClause)
				if !ok {
					continue
				}
				mergeLoop(d, analyzeStmtsWith(cc.Body, d.scope))
			}
		}
	}
}

// analyzeElse 处理 else 分支（★ 可能是块、★ 也可能是 else-if 链 ★）。
func analyzeElse(elseStmt ast.Stmt, scope rangeScope) *dynFacts {
	switch e := elseStmt.(type) {
	case *ast.BlockStmt:
		return analyzeStmtsWith(e.List, scope)
	case *ast.IfStmt:
		// ★ else-if ⇒ ★ 视作「这一侧的条件分支」★★
		d := newDynFacts()
		thenSet := analyzeStmtsWith(e.Body.List, scope)
		var elseSet *dynFacts
		if e.Else != nil {
			elseSet = analyzeElse(e.Else, scope)
		} else {
			elseSet = newDynFacts()
		}
		mergeBranches(d, thenSet, elseSet)
		return d
	}
	return newDynFacts()
}

// mergeBranches 合并 if/else 两臂的结论（★ 交集 ⇒ must；★ 并集减交集 ⇒ cond ★）。
func mergeBranches(d *dynFacts, thenSet, elseSet *dynFacts) {
	for varName, keys := range thenSet.must {
		for k := range keys {
			if elseSet.must[varName][k] {
				// ★ 两臂都写 ⇒ ★ 必然 ★
				d.add(d.must, varName, k)
			} else {
				d.add(d.cond, varName, k)
			}
		}
	}
	for varName, keys := range elseSet.must {
		for k := range keys {
			if !thenSet.must[varName][k] {
				d.add(d.cond, varName, k)
			}
		}
	}
	// ★ 两臂里的条件写入 ⇒ ★ 条件 ★
	for _, set := range []*dynFacts{thenSet, elseSet} {
		for varName, keys := range set.cond {
			for k := range keys {
				d.add(d.cond, varName, k)
			}
		}
	}
	// ★ 两臂里的循环写入 ⇒ ★ 不确定 ★
	for _, set := range []*dynFacts{thenSet, elseSet} {
		for varName, keys := range set.loop {
			for k := range keys {
				d.add(d.loop, varName, k)
			}
		}
	}
	// ★ 任一臂里「键名判不出来」⇒ ★ 整个响应就判不出来（★ 保守 ★）★★
	for varName := range thenSet.unknown {
		d.unknown[varName] = true
	}
	for varName := range elseSet.unknown {
		d.unknown[varName] = true
	}
}

// mergeSwitch 合并 switch 各分支的结论。
//
// ★★ **★ 为什么 switch 要单独处理（★ 而不能一律归「不确定」★）★★：
//
//	★ `switch { case a: resp["k"]=…; case b: resp["k"]=…; default: resp["k"]=… }` ★
//	★ ⇒ ★ **每个分支都写** ⇒ ★ 该键**必然返回** ★
//	★ ⇒ ★ 若一律归「不确定」⇒ ★ 精度白丢（★ 虽不假红、★ 但抓不到漂移 ★）★★
//
// ★★ **判据**：★ **有 default 且每个 case 都写** ⇒ ★ 必然 ★；★ 否则 ⇒ ★ 不确定 ★
func mergeSwitch(d *dynFacts, sw *ast.SwitchStmt, scope rangeScope) {
	type clauseFacts struct {
		set *dynFacts
	}
	var clauses []clauseFacts
	hasDefault := false
	for _, c := range sw.Body.List {
		cc, ok := c.(*ast.CaseClause)
		if !ok {
			continue
		}
		if cc.List == nil {
			// ★ default 分支（★ CaseClause.List 为 nil ★）★★
			hasDefault = true
		}
		clauses = append(clauses, clauseFacts{set: analyzeStmtsWith(cc.Body, scope)})
	}
	if len(clauses) == 0 {
		return
	}
	// ★ 逐键看：★ 是否每个分支都写 ★
	for varName, keys := range clauses[0].set.must {
		for k := range keys {
			all := true
			for _, c := range clauses[1:] {
				if !c.set.must[varName][k] {
					all = false
					break
				}
			}
			if all && hasDefault {
				d.add(d.must, varName, k)
			} else {
				d.add(d.loop, varName, k)
			}
		}
	}
	// ★ 各分支里的条件／循环写入 ⇒ ★ 归「不确定」★★
	for _, c := range clauses {
		for varName, keys := range c.set.cond {
			for k := range keys {
				d.add(d.loop, varName, k)
			}
		}
		for varName, keys := range c.set.loop {
			for k := range keys {
				d.add(d.loop, varName, k)
			}
		}
		// ★ 任一分支里「键名判不出来」⇒ ★ 整个响应就判不出来（★ 保守 ★）★★
		for varName := range c.set.unknown {
			d.unknown[varName] = true
		}
	}
}

// exhaustiveRangeKeys 判断一个 range 语句是不是「★ 遍历一个 map 字面量 ★」。
//
// ★★★ **★ 为什么这类 range 是「穷尽」的（★ 语义依据 ★）★★★：
//
//	★ `for key, value := range map[string]any{ "a": …, "b": … } { … }` ★
//	★ ⇒ ★ 遍历的是**字面量** ⇒ ★ 它的每个键**一定**被访问到 ★
//	★ ⇒ ★ 循环体里的 `base[key] = …` ⇒ ★ **base 一定拿到全部这些键** ★
//	★ ⇒ ⇒ ★ 所以这些写入是「★ 必然 ★」而不是「★ 判不了 ★」★★
//
// ★ **判据**：★ `s.X` 是 **map 类型的复合字面量** ★（★ 不是变量、★ 不是 channel ★）★★
func exhaustiveRangeKeys(s *ast.RangeStmt) (string, []string, bool) {
	lit, ok := s.X.(*ast.CompositeLit)
	if !ok || lit.Type == nil {
		return "", nil, false
	}
	// ★ 必须是 map 类型（★ `map[string]any` ／ `map[string]json.RawMessage` … ★）★★
	switch lit.Type.(type) {
	case *ast.MapType:
	default:
		return "", nil, false
	}
	var keys []string
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := stringLitOf(kv.Key)
		if !ok {
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return "", nil, false
	}
	// ★ range 的键变量（★ `for key, value := range …` ★）★。
	keyVar := ""
	if s.Key != nil {
		if id, ok := s.Key.(*ast.Ident); ok {
			keyVar = id.Name
		}
	}
	if keyVar == "" {
		// ★ `for range mapLit { … }` ⇒ ★ 没有键变量 ⇒ ★ 写不进 `base[k]` ⇒ ★ 用不上 ★
		return "", nil, false
	}
	return keyVar, keys, true
}

// mergeExhaustive 合并「穷尽 range」的循环体结论（★ 不再归「不确定」★）。
func mergeExhaustive(d *dynFacts, inner *dynFacts) {
	for varName, keys := range inner.must {
		for k := range keys {
			d.add(d.must, varName, k)
		}
	}
	for varName, keys := range inner.cond {
		for k := range keys {
			d.add(d.cond, varName, k)
		}
	}
	for varName, keys := range inner.loop {
		for k := range keys {
			d.add(d.loop, varName, k)
		}
	}
	// ★ 循环体里「键名判不出来」⇒ ★ 外层也判不出来（★ 保守 ★）★★
	for varName := range inner.unknown {
		d.unknown[varName] = true
	}
}

// mergeLoop 合并循环／switch 里的结论（★ 循环可能零次 ⇒ ★ 全部归「不确定」★）。
func mergeLoop(d *dynFacts, inner *dynFacts) {
	for varName, keys := range inner.must {
		for k := range keys {
			d.add(d.loop, varName, k)
		}
	}
	for varName, keys := range inner.cond {
		for k := range keys {
			d.add(d.loop, varName, k)
		}
	}
	for varName, keys := range inner.loop {
		for k := range keys {
			d.add(d.loop, varName, k)
		}
	}
	// ★ 循环体里「键名判不出来」⇒ ★ 外层也判不出来（★ 保守 ★）★★
	for varName := range inner.unknown {
		d.unknown[varName] = true
	}
}

// analyzeAssign 处理一条赋值语句。
func analyzeAssign(d *dynFacts, st *ast.AssignStmt) {
	for _, lhs := range st.Lhs {
		idx, ok := lhs.(*ast.IndexExpr)
		if !ok {
			continue
		}
		base, ok := idx.X.(*ast.Ident)
		if !ok {
			continue
		}
		key, ok := stringLitOf(idx.Index)
		if ok {
			d.add(d.must, base.Name, key)
			continue
		}
		// ★★★ **穷尽 range 的键变量**（★ `fields[key] = v` ★）★★
		// ★ `key` 是 range 变量 ⇒ ★ 它对应**字面量的全部键** ⇒ ★ 全部必然写入 ★
		if id, ok := idx.Index.(*ast.Ident); ok {
			if keys := d.scope[id.Name]; len(keys) > 0 {
				for _, k := range keys {
					d.add(d.must, base.Name, k)
				}
				continue
			}
		}
		// ★★★ **★ 键名判不出来（★ L231 轮 ★）★★
		//
		//	★ 走到这里 ⇒ ★ 下标既不是字面量、★ 也不是穷尽 range 的键变量 ★
		//	★ ⇒ ★ 那它要么来自**数据**（★ `range aggregate` ★）、★ 要么是**拼接**的 ★
		//	★ ⇒ ★ 静态分析**列不出**那些键 ⇒ ★ 该响应的键集**不完整** ★
		//	★ ⇒ ⇒ ★ 标记这个 map 变量「键名判不出来」（★ 不是「没有键」★）★★
		d.unknown[base.Name] = true
	}
}

// soleDelegate 找一个函数体内**唯一**的一跳委托（★ 同接收者的方法调用 ★）。
//
// ★ **为什么需要它（★ L223 轮实测撞到 ★）**：
//
//	★ `handleLogsRoot`（★ `/api/logs` 的路由 handler ★）**自己不写响应** ★
//	★ 它把活儿交给 `h.listLogs(w, r)` ★
//	★ ⇒ ★ 只看路由 handler ⇒ ★ 提取出**空键集** ⇒ ★ **看起来像「后端不返回任何字段」** ★
func soleDelegate(fn *ast.FuncDecl, files []*ast.File) (string, bool) {
	return soleDelegateOf(fn.Body, fn, files)
}

// soleDelegateOf 在**任意语句块**里找唯一的一跳委托（★ L231 轮 ★）。
//
// ★ ★★ **为什么要有它（★ L231 轮 ★）★★：
//
//	★ 路径裁剪产出的「影子 body」里只剩**被选中的那个分支** ★
//	★ ⇒ ★ 委托候选**天然收窄到一个** ⇒ ★ 委托跟随能穿过分发器 ★
//	★   ★ （★ `handleFormatAnomalySubrouter` → `handleFormatAnomalyCount` ★）★
func soleDelegateOf(body *ast.BlockStmt, fn *ast.FuncDecl, files []*ast.File) (string, bool) {
	// ★ 同文件里、★ 同接收者类型的方法名集合 ★
	recvType := receiverTypeName(fn)
	methods := map[string]bool{}
	for _, file := range files {
		for _, decl := range file.Decls {
			d, ok := decl.(*ast.FuncDecl)
			if !ok || d.Recv == nil || len(d.Recv.List) == 0 {
				continue
			}
			if recvType != "" {
				if receiverTypeName(d) != recvType {
					continue
				}
			}
			methods[d.Name.Name] = true
		}
	}
	var candidates []string
	seen := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := sel.Sel.Name
		if !methods[name] || seen[name] {
			return true
		}
		seen[name] = true
		candidates = append(candidates, name)
		return true
	})
	if len(candidates) != 1 {
		return "", false
	}
	return candidates[0], true
}

// receiverTypeName 取一个方法的**接收者类型名**（★ 去掉指针 ★）。
//
// ★★★ **★ 为什么必须去掉指针（★ L231 轮实测踩到的真缺陷 ★）★★★：
//
//	★ 仓内的方法**全是指针接收者**（★ `func (h *Handler) …` ★）★
//	★ ⇒ ★ 而 AST 里 `*ast.StarExpr` **不是** `*ast.Ident` ★
//	★ ⇒ ★ 旧写法只认 `*ast.Ident` ⇒ ★ 指针接收者**取不到类型名** ★
//	★   ⇒ ★ `recvType` 恒为空串 ⇒ ★ 「同接收者」这个过滤**整个失效** ★
//	★   ⇒ ★ 候选集合被放大成「包内所有方法名」⇒ ★ 委托跟随**永远不唯一** ★
//	★     ⇒ ★ L231 轮的锚点 `handleUsageTrendV2` → `writeUsageRankingsV2`
//	★       **就是被它挡住的**（★ 体内还有 `tr.trendBucketMinutes()` 这个**别的类型**的方法 ★）★
//
// ★★★ **★ 修好之后的效果（★ 不只是修一个锚点 ★）★★★：
//
//	★ 「同接收者」过滤**真的生效** ⇒ ★ 委托候选**收窄到真正的同族方法** ★
//	★ ⇒ ★ 分发器裁剪后的「唯一叶子」**能被可靠认出** ★
func receiverTypeName(fn *ast.FuncDecl) string {
	if fn == nil || fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	switch t := fn.Recv.List[0].Type.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexExpr:
		// ★ 泛型接收者（★ `Handler[T]` ★）⇒ ★ 取其基础类型名 ★
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

// writeJSONCalls 取函数体内全部 `writeJSON(...)` 调用（★ 只认成功响应、★ 不认错误路径 ★）。
func writeJSONCalls(fn *ast.FuncDecl) []*ast.CallExpr {
	return writeJSONCallsOf(fn.Body)
}

// writeJSONCallsOf 取一个**语句块**内全部 `writeJSON(...)` 调用。
//
// ★ ★★ **为什么要有它（★ L231 轮 ★）★★：
//
//	★ 路径裁剪产出的「影子 body」**不是**某个 FuncDecl 的 Body ★
//	★ ⇒ ★ 提取器必须能对**任意块**取调用点 ★
//	★ ⇒ ★ 旧签名 `writeJSONCalls(fn)` 保留（★ 供既有测试与调用方 ★）
func writeJSONCallsOf(body *ast.BlockStmt) []*ast.CallExpr {
	var out []*ast.CallExpr
	ast.Inspect(body, func(n ast.Node) bool {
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
			// ★ writeJSON 迁移后成功响应写作 `<alias>.WriteJSON(w, status, payload)`
			//	（★ 旧 writeJSON 与 writeJSONOk 都落到这里；★ WriteJSONError* 是
			//	错误路径、★ 与旧 writeError 一样不认 ★）★★
			if f.Sel != nil && (f.Sel.Name == "writeJSON" || isMigratedWriteJSON(f)) {
				out = append(out, call)
			}
		}
		return true
	})
	return out
}

// isMigratedWriteJSON 认 internal/response 的 WriteJSON（★ 限定别名 respPkg /
// ★ response ★，★ 不把 httpx.WriteJSON 这类同名的四参调用算进来 ★）。
func isMigratedWriteJSON(sel *ast.SelectorExpr) bool {
	if sel.Sel == nil || sel.Sel.Name != "WriteJSON" {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && (x.Name == "respPkg" || x.Name == "response")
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

// closureResultTypeName 从「一次函数调用」的实参里找出**闭包的具名结果类型**。
//
// ★ 2026-12-22 W52 轮新增（★ 配合 goresponse.go 里那条新分支 ★）。
//
// ★ **为什么需要它**：★ writeJSON 迁移后、★ 不少 handler 把响应体包进
// ★ `computeCached(…, func(…) (T, error) { … })` ⇒ ★ 响应变量成了**调用结果**
// ★ ⇒ ★ 提取器从「变量 → 字面量／struct 赋值」那条路上拿不到形状 ★
// ★ ⇒ ★ 门只能报「来源解析不出来」（★ 提取失败 ★）⇒ ★ 本函数从闭包的
// ★ **结果类型**反推 ★。
//
// ★ **边界（★ 刻意保守 ★）**：★ 只认「单个非 error 的具名结果类型」★
// ★（★ 多个非 error 结果 ⇒ 认不出 ★；★ 结果是 map／slice ⇒ 也认不出 ★）
// ★ ⇒ ★ 认不出时**交回原判据**（★ 门照旧报「来源解析不出来」★）★。
func closureResultTypeName(expr ast.Expr) string {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return ""
	}
	for _, arg := range call.Args {
		fl, ok := arg.(*ast.FuncLit)
		if !ok || fl.Type == nil || fl.Type.Results == nil {
			continue
		}
		for _, res := range fl.Type.Results.List {
			id, ok := res.Type.(*ast.Ident)
			if !ok || id.Name == "error" {
				continue
			}
			return id.Name
		}
	}
	return ""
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
//
// ★★★ **★ 返回两集（★ 2026-12-01 审计轮 F3／F4 修 ★）★★★：
//
//	★ **always** ＝ **必然出现**的键（★ 无 `omitempty` 的字段 ★）
//	★ **conditional** ＝ **有条件出现**的键（★ 带 `,omitempty` 的字段 ★）
//
// ★★★ **★ 为什么 `omitempty` 不能算「必然」（★ F3 ★）★★★：
//
//	★ `encoding/json` 在字段值为**零值**时会把 `omitempty` 字段**整个省略** ★
//	★ ⇒ ★ 该键在响应里**可能根本没有** ★
//	★ ⇒ ★ 前端把它声明成必填 ⇒ ★ 运行时**恒 undefined** ⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 它只能算「**条件返回**」★
//
// ★★★ **★ 为什么嵌入字段要**内联**取键（★ F4 ★）★★★：
//
//	★ `encoding/json` 对**匿名字段**（★ 嵌入 struct ★）是**内联**处理的 ★
//	★   ⇒ ★ 它的字段**提升**到外层 JSON 的顶层 ★
//	★ ⇒ ★ 若按「匿名字段没有 json tag ⇒ 跳过」处理 ⇒ ★ **整组内联键全丢** ★
//	★ ⇒ ★ 后果是**假红**（★ 门说 Go 不返回、★ 其实返回 ★）★
//	★ ⇒ ⇒ ★ 嵌入字段必须**递归取其键集** ★
//
// goJSONTagsOfTypeName 取一个类型名的 json tag（★ **函数内局部类型优先** ★）。
//
// ★★★ **★ 为什么要有它（★ L231 轮实测撞到的通用缺口 ★）★★★：
//
//	★ `goJSONTagsOfStruct` 只在**包里**找类型定义 ★
//	★ ⇒ ★ 函数体内 `type tenantUsage struct { … }` 这种**局部类型** ★
//	  ★ **永远找不到** ⇒ ★ 形状**空** ⇒ ★ 前端声明的键全成「死声明」⇒ ★ **假阳** ★
//	★ 实测锚点：★ `admin/usage.go#usageByTenant`（★ `/api/usage/by-tenant` ★）
//	★ ⇒ ★ 前端 8 个必填字段（★ `tenant_id`／`total_requests` … ★）全被误判 ★
//	★ ⇒ ⇒ ★ 所以取 tag 前**先查局部类型**、★ 查不到再退回包级查找 ★★★
func goJSONTagsOfTypeName(files []*ast.File, local map[string]*ast.StructType,
	typeName string) (always, conditional []string) {
	if st, ok := local[typeName]; ok {
		return goJSONTagsOfStructType(files, st, map[string]bool{})
	}
	return goJSONTagsOfStruct(files, typeName)
}

func goJSONTagsOfStruct(files []*ast.File, typeName string) (always, conditional []string) {
	return goJSONTagsOfStructSeen(files, typeName, map[string]bool{})
}

// goJSONTagsOfStructSeen 是 goJSONTagsOfStruct 的递归实现（★ seen 防嵌入成环 ★）。
func goJSONTagsOfStructSeen(files []*ast.File, typeName string, seen map[string]bool) (always, conditional []string) {
	if typeName == "" || seen[typeName] {
		// ★ 嵌入成环 ⇒ ★ 保守不取（★ 宁可少取、★ 不可死循环 ★）
		return nil, nil
	}
	seen[typeName] = true
	defer delete(seen, typeName)

	// ★★ **跨文件找类型**（★ L227 轮的核心改动 ★）★★
	// ★ 之前只看**一个** `*ast.File` ⇒ ★ 类型定义在别的文件就**必然查不到** ★
	for _, file := range files {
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
				a, c := goJSONTagsOfStructType(files, st, seen)
				always = append(always, a...)
				conditional = append(conditional, c...)
				return always, conditional
			}
		}
	}
	return always, conditional
}

// goJSONTagsOfStructType 取一个 struct 类型的 json 键集（★ 字段遍历逻辑的唯一出处 ★）。
//
// ★★ **★ 为什么把它从 goJSONTagsOfStructSeen 里拆出来（★ L227 轮 ★）★★★：
//
//	★ **匿名 struct 响应**（★ `writeJSON(w, 200, struct { … }{…})` ★）的字段**没有类型名** ★
//	★ ⇒ ★ 它进不了「按名字找类型」那条路 ⇒ ★ 必须能**直接遍历一个 `*ast.StructType`** ★
//	★ ⇒ ★ 两条路（★ 按名字找 ／★ 直接给类型 ★）**共用同一套字段遍历语义** ★
//	  ★ ★★ ⇒ ★ omitempty／嵌入内联／`json:"-"` 的处理**只有一份实现** ★★
func goJSONTagsOfStructType(files []*ast.File, st *ast.StructType, seen map[string]bool) (always, conditional []string) {
	for _, f := range st.Fields.List {
		tagRaw := ""
		hasTag := false
		if f.Tag != nil {
			if raw, err := strconv.Unquote(f.Tag.Value); err == nil {
				tagRaw = raw
				hasTag = true
			}
		}
		tagName, omitEmpty := jsonTagParts(tagRaw)
		tagged := hasTag && tagName != ""

		if len(f.Names) > 0 {
			// ── 具名字段 ──
			name := tagName
			if name == "" {
				name = f.Names[0].Name
			}
			if name == "-" {
				continue
			}
			if omitEmpty {
				conditional = append(conditional, name)
			} else {
				always = append(always, name)
			}
			continue
		}

		// ── 嵌入字段（★ 匿名字段 ★）──
		if tagged {
			// ★ 带 json tag ⇒ ★ 按**具名**处理（★ 不是内联 ★）
			if tagName == "-" {
				continue
			}
			if omitEmpty {
				conditional = append(conditional, tagName)
			} else {
				always = append(always, tagName)
			}
			continue
		}
		// ★ 无 tag 的匿名字段 ⇒ ★ encoding/json **内联**它 ⇒ ★ 递归取其键集 ★
		embedded := embeddedTypeName(f.Type)
		if embedded == "" {
			// ★ 跨包类型（★ 本文件里查不到 ★）⇒ ★ 保守不取 ★
			continue
		}
		a, c := goJSONTagsOfStructSeen(files, embedded, seen)
		always = append(always, a...)
		conditional = append(conditional, c...)
	}

	return always, conditional
}

// embeddedTypeName 取嵌入字段的类型名（★ `Foo`／`*Foo` ⇒ `Foo` ★）。
//
// ★ 跨包类型（★ `pkg.Foo` ★）⇒ ★ 返回空串（★ 本文件里解析不出它的字段 ★）。
func embeddedTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return embeddedTypeName(e.X)
	}
	return ""
}

// jsonTagParts 从 struct tag 里解析 json 字段名与 omitempty 语义。
//
// ★ 返回 (字段名, 是否 omitempty) ★：★ 无 json tag ⇒ ("", false) ★。
func jsonTagParts(tag string) (name string, omitEmpty bool) {
	if tag == "" {
		return "", false
	}
	v, ok := reflect.StructTag(tag).Lookup("json")
	if !ok {
		return "", false
	}
	parts := strings.SplitN(v, ",", 2)
	name = parts[0]
	if len(parts) == 2 {
		for _, opt := range strings.Split(parts[1], ",") {
			if opt == "omitempty" {
				omitEmpty = true
			}
		}
	}
	return name, omitEmpty
}

// jsonTagName 从 struct tag 里取 json 字段名（★ `json:"k,omitempty"` ⇒ `k` ★）。
func jsonTagName(tag string) string {
	name, _ := jsonTagParts(tag)
	return name
}
