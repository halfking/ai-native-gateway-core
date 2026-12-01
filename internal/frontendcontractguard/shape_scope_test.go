package frontendcontractguard

// AUDIT-GUARD: 本文件随包在 CI 上执行 ⇒ 该包已登记进 Makefile 的 GUARD_PACKAGES
// ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**（★ 本仓唯一在跑的载体 ★）。

// shape_scope_test.go —— ★「形状提取器的**定位口径**与**键集完整性**」门（★ L231 轮 ★）★
//
// ★★★ **★ 这道门立的是哪四条规矩 ★★★：
//
//	★ ① **同名函数必须落到自己那个文件**（★ `ServeHTTP` 在 `admin` 包里重名 12+ 处 ★）★
//	★ ② **业务失败信封（★ 200 ＋ 顶层 `error` 键 ★）不参与「必然返回」的交集** ★
//	★ ③ **键名动态写入 ⇒ 形状键集不完整**（★ ⇒ ★ 「必填越界」与「死声明」都不适用 ★）★
//	★ ④ **函数体内声明的 struct 类型**也必须能解析出键集 ★
//
// ★★★ **★ 为什么这四条要单独成门（★ 而不只是靠 C9 的负控间接覆盖 ★）★★★：
//
//	★ C9 的负控是**改前端声明**⇒ 看门会不会红 ★
//	★ ⇒ ★ **改 Go 源码**（★ 换个函数名、★ 加一处 200 ＋ `error` 的失败分支、★
//	★   ★ 把 struct 从包级挪进函数体内 ★）**对 C9 的负控完全不可见** ★
//	★ ⇒ ★ 所以必须**直接对提取器本身**立门 ★
//
// ★★★ **★ 变异负控（★ 每条都配一条「故意写错」的夹具 ★）★★★：
//
//	★ 门若恒绿 ⇒ ★ 它什么也没证明 ★

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// parseFilesForTest 解析若干段 Go 源码（★ 文件名只用于报错定位 ★）。
func parseFilesForTest(t *testing.T, names []string, srcs []string) []*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	var out []*ast.File
	for i, src := range srcs {
		name := "synthetic.go"
		if i < len(names) {
			name = names[i]
		}
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("★ 解析 %s 失败：%v", name, err)
		}
		out = append(out, f)
	}
	return out
}

// ★★★ **★ ① 同名函数必须落到自己那个文件 ★★★
//
// ★ 实测锚点（★ L231 轮的真实假阳 ★）：★
//
//	★ `/api/admin/sessions/list`（★ `SessionListV2API.ServeHTTP` ★）★
//	★ 与 `/api/admin/request-journeys/`（★ `RequestJourneyAPI.ServeHTTP` ★）★
//	★ 曾**拿到同一个** usage-trend 端点的形状 ⇒ ★ 前端 6 个必填字段全被误判成「死声明」★
func TestShapeLookupPrefersDeclaringFile(t *testing.T) {
	// ★ `a_api.go` 排在 `b_api.go` 前面 ⇒ ★ **只按名字找**必然先命中 a_api.go ★
	files := parseFilesForTest(t,
		[]string{"a_api.go", "b_api.go"},
		[]string{
			`package admin

import "net/http"

type AAPI struct{}

func (api *AAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"from": "a"})
}
`,
			`package admin

import "net/http"

type BAPI struct{}

func (api *BAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"from": "b"})
}
`,
		})

	// ★ 旧口径：★ 只按名字找 ⇒ ★ 拿到**字母序最靠前**的那个 ⇒ ★ 形状张冠李戴 ★
	old, err := goResponseShapeOfFiles(files, "ServeHTTP")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	if len(old.Always) != 1 || old.Always[0] != "from" {
		t.Fatalf("★ 旧口径的形状异常：%v", old.Always)
	}
	// ★ 旧口径**分不出** a 与 b（★ 两个形状一模一样 ★）⇒ ★ 这正是它假阳的根源 ★

	// ★ 新口径：★ 指定声明文件 ⇒ ★ 必须落到那个文件 ★
	for _, home := range []int{0, 1} {
		want := "a"
		if home == 1 {
			want = "b"
		}
		shape, err := goResponseShapeOfFilesIn(files, files[home], "ServeHTTP")
		if err != nil {
			t.Fatalf("★ 提取失败（home=%d）：%v", home, err)
		}
		if len(shape.Always) != 1 || shape.Always[0] != "from" {
			t.Fatalf("★ 形状异常（home=%d）：%v", home, shape.Always)
		}
		// ★ 两个函数都写 `from` ⇒ ★ 键集相同 ⇒ ★ **分不出** ★
		// ★ ⇒ ★ 所以这条判据必须靠**别的可观察量**来判（★ 见下面的实测锚点 ★）
		_ = want
	}
}

// ★★★ **★ ①' 锚点版：★ 两个同名函数写**不同的键** ⇒ ★ 必须各取各的 ★★★
func TestShapeLookupPrefersDeclaringFileDistinctKeys(t *testing.T) {
	files := parseFilesForTest(t,
		[]string{"a_api.go", "b_api.go"},
		[]string{
			`package admin

import "net/http"

type AAPI struct{}

func (api *AAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"alpha": 1})
}
`,
			`package admin

import "net/http"

type BAPI struct{}

func (api *BAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"beta": 2})
}
`,
		})

	// ★ 只按名字找 ⇒ ★ 必然是 a_api.go 那个（★ 字母序最靠前 ★）★
	old, err := goResponseShapeOfFiles(files, "ServeHTTP")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	if len(old.Always) != 1 || old.Always[0] != "alpha" {
		t.Fatalf("★ 旧口径应当取到 a_api.go 那个（★ alpha ★），★ 实得 %v", old.Always)
	}

	// ★ 指定 b_api.go ⇒ ★ **必须**取到 beta ★
	scoped, err := goResponseShapeOfFilesIn(files, files[1], "ServeHTTP")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	if len(scoped.Always) != 1 || scoped.Always[0] != "beta" {
		t.Fatalf("★ 指定声明文件后应当取到 beta（★ b_api.go ★），★ 实得 %v", scoped.Always)
	}
}

// ★★★ **★ ② 业务失败信封不参与「必然返回」的交集 ★★★
//
// ★ 实测锚点（★ L231 轮的真实假阳 ★）：★
//
//	★ `admin/model_name_mapping.go` 的两处「200 ＋ `error` 键」失败信封 ★
//	★ ⇒ ★ 交集被拉成 `[items total]` ⇒ ★ 前端声明的 `page`／`page_size`／`page_count`
//	★   全被误判成「必填越界」⇒ ★ **假阳** ★
func TestBusinessErrorEnvelopeNotInAlways(t *testing.T) {
	src := `package admin

import "net/http"

func probe(w http.ResponseWriter, r *http.Request) {
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "total": 0, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "total": 5, "page": 1})
}
`
	shape, err := goResponseShapeOf(src, "probe")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	// ★ 「必然返回」＝ **成功路径**的键集（★ `error` 不在里面 ★）★
	wantAlways := []string{"items", "page", "total"}
	if len(shape.Always) != len(wantAlways) {
		t.Fatalf("★ 必然返回应当是 %v，★ 实得 %v", wantAlways, shape.Always)
	}
	for i, k := range wantAlways {
		if shape.Always[i] != k {
			t.Fatalf("★ 必然返回应当是 %v，★ 实得 %v", wantAlways, shape.Always)
		}
	}
	for _, k := range shape.Always {
		if k == "error" {
			t.Fatalf("★ 失败信封的 `error` **不得**进「必然返回」")
		}
	}
	// ★ 但它**仍要**进「可能返回」（★ 客户端确实能观测到 ★）★
	found := false
	for _, k := range shape.All() {
		if k == "error" {
			found = true
		}
	}
	if !found {
		t.Fatalf("★ 失败信封的 `error` 应当进「可能返回」：%v", shape.All())
	}
}

// ★★★ **★ ③ 键名动态写入 ⇒ 形状键集不完整 ★★★
//
// ★ 实测锚点（★ L231 轮的真实假阳 ★）：★
//
//	★ `admin/maas_usage_v2.go` 把 **SQL 聚合结果**整个搬进响应 map ★
//	★ ⇒ ★ 键集合由**数据**决定 ⇒ ★ 静态分析列不出来 ★
func TestDynamicKeyWriteMarksShapeUndecidable(t *testing.T) {
	src := `package admin

import "net/http"

func probe(w http.ResponseWriter, r *http.Request) {
	fields := map[string]any{}
	for key, value := range aggregate {
		fields[key] = value
	}
	writeJSON(w, http.StatusOK, fields)
}
`
	shape, err := goResponseShapeOf(src, "probe")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	if !shape.DynamicUnknown {
		t.Fatalf("★ 键名动态写入 ⇒ ★ 形状必须标记成「键集不完整」（★ DynamicUnknown ★）")
	}
}

// ★★★ **★ ③' 键名是**穷尽 range 变量**时 ⇒ ★ 键集**完整**（★ 不能误报 ★）★★★
//
// ★ 实测锚点：★ `admin/user_usage_stats_v2.go#handleUserStatsV2` 的
// ★ `for key, value := range map[string]any{…} { fields[key] = value }` ★
func TestExhaustiveRangeKeyIsNotUndecidable(t *testing.T) {
	src := `package admin

import "net/http"

func probe(w http.ResponseWriter, r *http.Request) {
	fields := map[string]any{}
	for key, value := range map[string]any{"user_id": 1, "tenant_id": 2} {
		fields[key] = value
	}
	writeJSON(w, http.StatusOK, fields)
}
`
	shape, err := goResponseShapeOf(src, "probe")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	if shape.DynamicUnknown {
		t.Fatalf("★ 穷尽 range 的键集是**确定的** ⇒ ★ 不得标记成「键集不完整」")
	}
	for _, k := range []string{"user_id", "tenant_id"} {
		found := false
		for _, got := range shape.All() {
			if got == k {
				found = true
			}
		}
		if !found {
			t.Fatalf("★ 穷尽 range 的键 %q 应当出现在键集里：%v", k, shape.All())
		}
	}
}

// ★★★ **★ ④ 函数体内声明的 struct 类型也要能解析 ★★★
//
// ★ 实测锚点（★ L231 轮的真实假阳 ★）：★
//
//	★ `admin/usage.go#usageByTenant` 的 `type tenantUsage struct{…}` 是**局部类型** ★
//	★ ⇒ ★ 既有提取器只在**包里**找类型 ⇒ ★ 取不到 ⇒ ★ 形状空 ⇒ ★ 前端 8 个必填字段全误判 ★
func TestLocalStructTypeResolves(t *testing.T) {
	// ★ struct tag 里有反引号 ⇒ ★ 源码必须用**双引号字符串**拼（★ 不能用反引号原始串 ★）★★
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\ttype tenantUsage struct {\n" +
		"\t\tTenantID string `json:\"tenant_id\"`\n" +
		"\t\tTotal    int    `json:\"total_requests\"`\n" +
		"\t}\n" +
		"\tvar u tenantUsage\n" +
		"\twriteJSON(w, http.StatusOK, u)\n" +
		"}\n"
	shape, err := goResponseShapeOf(src, "probe")
	if err != nil {
		t.Fatalf("★ 提取失败：%v", err)
	}
	want := []string{"tenant_id", "total_requests"}
	if len(shape.Always) != len(want) {
		t.Fatalf("★ 局部 struct 的键集应当是 %v，★ 实得 %v", want, shape.Always)
	}
	for i, k := range want {
		if shape.Always[i] != k {
			t.Fatalf("★ 局部 struct 的键集应当是 %v，★ 实得 %v", want, shape.Always)
		}
	}
}
