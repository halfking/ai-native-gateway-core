package frontendcontractguard

// pathresolve_fidelity_test.go —— ★ 裁剪器**保真性**的锚点测试（★ L238 轮 ★）。
//
// ★★★ **★ 这一组测的是「量具自己的盲区」（★ 本轮的核心 ★）★★★：
//
//	★ L231 轮建的裁剪器**测的是「选中哪个叶子」**（★ 选得对不对 ★）★
//	★ ⇒ ★ 但它**没测「保不保真」**（★ 裁完的结构**还是不是原来那个结构** ★）★
//	★ ⇒ ★ 而「保真」一旦破了 ⇒ ★ **拍平** ⇒ ★ **条件写变成必然写** ★
//	★ ⇒ ★ 动态分析归成「**必然返回**」⇒ ★ **假绿**（★ 门说「Go 一定返回它」★）★★
//
// ★★★ **★ 五类拍平（本轮逐条修掉、★ 逐条钉死 ★）★★★：
//
//	★ ① **判不了的 `if` 被拍平** ⇒ ★ 条件写变必然写 ★
//	★ ② **tag switch 判不了时丢掉 `default`** ⇒ ★ 分支里的 `writeJSON` 找不着 ★
//	★ ③ **表达式 switch 全假时留下不可达 case** ⇒ ★ 形状被污染（★ 更宽 ★）★
//	★ ④ **循环体被拍平成块** ⇒ ★ 循环写变必然写 ★
//	★ ⑤ **else-if 链被拍平** ⇒ ★ 分支结构丢失 ★
import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// scopedShapeOfSource 对**合成源码**按路径裁剪取形状（★ 用来钉死裁剪器的语义 ★）。
func scopedShapeOfSource(t *testing.T, src, fn, path string) goResponseShape {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "synthetic.go", src, 0)
	if err != nil {
		t.Fatalf("★ 解析合成源码失败：%v", err)
	}
	shape, err := goResponseShapeOfPath([]*ast.File{file}, fn,
		pathRequest{path: path, method: "GET"})
	if err != nil {
		t.Fatalf("★ 取合成源码的形状失败（%s）：%v", fn, err)
	}
	return shape
}

// TestPathScopedKeepsUndecidableIf —— ★ ① **判不了的 `if` 必须保留结构** ★。
//
// ★★★ **★ 真实源码锚点（★ `admin/memora_handlers.go#handleMemoraStatus` ★）★★★：
//
//	★ `if h.memoraClient != nil { resp["last_error"] = … }` ★
//	★ ⇒ ★ 条件判不了 ⇒ ★ `last_error` 是**条件返回**、★ **不是必然返回** ★
//	★ ⇒ ★ 拍平 ⇒ ★ `last_error` 进 `Always` ⇒ ★ **假绿** ★
func TestPathScopedKeepsUndecidableIf(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	shape, err := goResponseShapeOfPath(idx.list(), "handleMemoraStatus",
		pathRequest{path: "/api/system/memora-status", method: "GET"})
	if err != nil {
		t.Fatalf("取 memora-status 形状: %v", err)
	}
	for _, k := range []string{"enabled", "base_url", "connected"} {
		if !contains(shape.Always, k) {
			t.Errorf("★ 锚点失灵：★ %s 应当**必然返回**、★ 实得 Always=%v", k, shape.Always)
		}
	}
	conditional := []string{
		"last_error", "sink", "sink_paused", "security_event_sink", "security_pattern_sync",
	}
	for _, k := range conditional {
		if contains(shape.Always, k) {
			t.Errorf("★ 锚点失灵：★ %s 是**条件返回**、★ 却进了 Always（★ Always=%v ★）"+
				"⇒ ★ 判不了的 if 被拍平了（★ **假绿** ★）", k, shape.Always)
		}
		if !contains(shape.All(), k) {
			t.Errorf("★ 锚点失灵：★ %s 应当仍在「可能返回」里、★ 实得 %v", k, shape.All())
		}
	}
}

// TestPathScopedKeepsSwitchDefault —— ★ ② **tag switch 判不了时必须留住 `default`** ★。
//
// ★★★ **★ 真实源码锚点（★ `admin/probe_dashboard.go#handleProbeCacheState` ★）★★★：
//
//	★ `switch query.Get("format") { case "prom","prometheus": writeCacheStateProm(…); default: writeJSON(…) }` ★
//	★ ⇒ ★ tag 判不了 ⇒ ★ **default 恒可达**（★ 兜底 ★）★
//	★ ⇒ ★ 丢掉 default ⇒ ★ 函数体里**没有 writeJSON** ⇒ ★ 提取失败 ★
func TestPathScopedKeepsSwitchDefault(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	shape, err := goResponseShapeOfPath(idx.list(), "handleProbeCacheState",
		pathRequest{path: "/api/admin/probe/cache-state", method: "GET"})
	if err != nil {
		t.Fatalf("★ 锚点失灵：★ 裁剪后提取失败（★ default 被丢掉 ★）：%v", err)
	}
	for _, k := range []string{"reader", "key_prefix", "credential_id", "model", "count", "entries"} {
		if !contains(shape.All(), k) {
			t.Errorf("★ 锚点失灵：★ default 分支的键 %s 丢了（★ 全集 %v ★）", k, shape.All())
		}
	}
}

// TestPathScopedDropsUnreachableSwitchCase —— ★ ③ **全假的 case 不得留下** ★。
//
// ★★★ **★ 为什么这条重要（★ 形状污染 ★）★★★：
//
//	★ `switch { case flag: …; default: … }`（★ `flag` 确定为假 ★）★
//	★ ⇒ ★ case **不可达** ⇒ ★ 它的键**不该出现在形状里** ★
//	★ ⇒ ★ 留下 ⇒ ★ 形状**更宽** ⇒ ★ 前端声明的键可能被误判成「Go 也返回」⇒ ★ **假阳** ★
func TestPathScopedDropsUnreachableSwitchCase(t *testing.T) {
	src := `package p

func h(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{}
	flag := false
	switch {
	case flag:
		resp["never"] = 1
	default:
		resp["fallback"] = 1
	}
	writeJSON(w, 200, resp)
}
`
	shape := scopedShapeOfSource(t, src, "h", "/api/x")
	if contains(shape.All(), "never") {
		t.Errorf("★ 锚点失灵：★ 不可达的 case 的键 never 留在了形状里（★ 全集 %v ★）"+
			"⇒ ★ 全假时仍保留了不可达分支", shape.All())
	}
	if !contains(shape.All(), "fallback") {
		t.Errorf("★ 锚点失灵：★ default 的键 fallback 丢了（★ 全集 %v ★）", shape.All())
	}
}

// TestPathScopedKeepsLoopStructure —— ★ ④ **循环体必须保留循环节点** ★。
//
// ★★★ **★ 为什么这是假绿源（★ 同族 ★）★★★：
//
//	★ `for … { resp["in_loop"] = x }` ⇒ ★ 循环**可能零次** ⇒ ★ `in_loop` 是「**不确定**」★
//	★ ⇒ ★ 拍平成块 ⇒ ★ `in_loop` 变成**无条件写入** ⇒ ★ 归「**必然返回**」⇒ ★ **假绿** ★
//
// ★★★ **★ 两种循环都要测（★ `for` 与 `range` 是两条不同的分支 ★）★★★：
//
//	★ 拍平成块的代码**两处各写了一份** ⇒ ★ 漏掉一处 ⇒ ★ 那个洞就留着 ★
func TestPathScopedKeepsLoopStructure(t *testing.T) {
	src := `package p

func h(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{}
	for i := 0; i < 3; i++ {
		resp["in_for"] = i
	}
	for _, x := range []string{"a"} {
		resp["in_range"] = x
	}
	writeJSON(w, 200, resp)
}
`
	shape := scopedShapeOfSource(t, src, "h", "/api/x")
	for _, k := range []string{"in_for", "in_range"} {
		if contains(shape.Always, k) {
			t.Errorf("★ 锚点失灵：★ 循环里的键 %s 进了 Always（★ Always=%v ★）"+
				"⇒ ★ 循环体被拍平成块了（★ **假绿** ★）", k, shape.Always)
		}
		if !contains(shape.All(), k) {
			t.Errorf("★ 锚点失灵：★ 循环里的键 %s 丢了（★ 全集 %v ★）", k, shape.All())
		}
	}
}

// TestPathScopedKeepsElseIfChain —— ★ ⑤ **else-if 链必须保留结构** ★。
//
// ★★★ **★ 真实形态（★ `admin` 包里到处都是 ★）★★★：
//
//	★ `if c { … } else if d { … } else { … }` ★
//	★ ⇒ ★ 三臂**各自可能执行** ⇒ ★ 三个键都是「**条件返回**」★
//	★ ⇒ ★ 拍平 ⇒ ★ 三个键全进 `Always` ⇒ ★ **假绿** ★
//
// ★★★ **★ 为什么这条断言里**必须有一个「两臂共写的键」（★ 关键 ★）★★★：
//
//	★ `x` 被「外层 then」与「内层 then」**都写了**、★ 但「内层 else」没写 ★
//	★ ⇒ ★ 拍平后：★ else 臂变成「**无条件下写 x**」⇒ ★ 与外层 then 求交 ⇒ ★ `x` 进 `Always` ★
//	★ ⇒ ★ 而保留结构时：★ 内层 else 没写 x ⇒ ★ `x` 只是**条件返回** ★
//	★ ⇒ ⇒ ★ **只有这种键才能区分「拍平」与「保留结构」**（★ 否则两条路径读数一样 ★）★
func TestPathScopedKeepsElseIfChain(t *testing.T) {
	src := `package p

func h(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{}
	if r.Header.Get("X-Mode") == "a" {
		resp["x"] = 1
	} else if unknownCondition(r) {
		resp["x"] = 2
		resp["only_else_if"] = 1
	} else {
		resp["z"] = 1
	}
	writeJSON(w, 200, resp)
}
`
	shape := scopedShapeOfSource(t, src, "h", "/api/x")
	for _, k := range []string{"x", "only_else_if", "z"} {
		if contains(shape.Always, k) {
			t.Errorf("★ 锚点失灵：★ %s 是条件返回、★ 却进了 Always（★ Always=%v ★）"+
				"⇒ ★ else-if 链被拍平了（★ **假绿** ★）", k, shape.Always)
		}
		if !contains(shape.All(), k) {
			t.Errorf("★ 锚点失灵：★ %s 应当仍在「可能返回」里、★ 实得 %v", k, shape.All())
		}
	}
}
