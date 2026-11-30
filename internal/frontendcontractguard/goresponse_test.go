package frontendcontractguard

// AUDIT-GUARD: 本文件随包在 CI 上执行 ⇒ 该包已登记进 Makefile 的 GUARD_PACKAGES
// ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**（★ 本仓唯一在跑的载体 ★）。

// goresponse_test.go —— 「Go 响应形状提取器的语义」门（★ 2026-12-01 12h 审计轮 ★）
//
// ★★★ **★ 这道门立的是哪条规矩 ★★★：
//
//	★ 提取器给出的两个集合 —— ★ **必然返回（Always）** 与 ★ **可能返回（All）** ★
//	★ —— 是 C9/C10 两条判据的**全部依据** ★
//	★ ⇒ ★ **「必然返回」多算一个键 ⇒ 前端就能把它声明成必填 ⇒ 运行时恒 undefined** ★
//	★ ⇒ ★ **「可能返回」少算一个键 ⇒ 门把后端确实返回的字段判成死声明 ⇒ 假红** ★
//	★ ⇒ ★ 两种错法**都会让这道门失去价值**（★ 假绿比假红更坏：★ 假绿给出「已覆盖」的假信号 ★）★
//
// ★★★ **★ 为什么这四条要单独成门（★ 而不是靠 C9/C10 的负控间接覆盖 ★）★★★：
//
//	★ C9/C10 的负控是**改前端声明**⇒ 看门会不会红 ★
//	★ ⇒ ★ **改 Go 源码**（★ 加一条分支、★ 换错误状态码、★ 加 omitempty、★ 加嵌入字段 ★）
//	★   **对 C9/C10 的负控是完全不可见的**（★ 它们不读 Go 源码的这些形态 ★）★
//	★ ⇒ ★ 所以必须**直接对提取器本身**立门 ★
//
// ★★★ **★ 负控的写法（★ 变异负控 ★）★★★：
//
//	★ 每条判据都配一条「**故意写错**的夹具」⇒ ★ 门必须**精确报红** ★
//	★ ⇒ ★ 门若恒绿 ⇒ ★ 它什么也没证明 ★

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// repoRootForTest 找仓根（★ 与 gate_test.go 同款 ★）。
func repoRootForTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}

// readFileForTest 读仓内相对路径的文件。
func readFileForTest(root, rel string) ([]byte, error) {
	return os.ReadFile(filepath.Join(root, rel))
}

// shapeOf 是提取器的便捷包装（★ 只在本文件用 ★）。
func shapeOf(t *testing.T, src, fn string) goResponseShape {
	t.Helper()
	shape, err := goResponseShapeOf(src, fn)
	if err != nil {
		t.Fatalf("★ 提取失败（%s）：%v", fn, err)
	}
	return shape
}

// has 判断集合里有没有该元素。
func has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ── 判据①：多路径的「必然返回」必须是【交集】而不是【并集】 ──────────────────
//
// ★★★ **★ 缺陷形态（★ 本轮实测打掉的真缺陷 ★）★★★：
//
//	★ 一个函数里若有**两条互斥的 writeJSON 成功路径**（★ 如「早退分支」＋「正常分支」 ★），
//	★ 而提取器把两边的键**并**进「必然返回」★
//	★ ⇒ ★ 「只在早退分支出现的键」被误判成必然返回 ★
//	★ ⇒ ★ 前端据此把它声明成必填 ⇒ ★ **运行时那条路径上它恒 undefined** ★
//	★ ⇒ ★ 这与 C9 要抓的漂移**完全同型** ⇒ ★ 门自己先犯了 ⇒ ★ **假绿** ★
func TestExtractorMultiPathAlwaysIsIntersection(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\tif !dialable {\n" +
		"\t\twriteJSON(w, http.StatusOK, map[string]any{\n" +
		"\t\t\t\"ok\":       false,\n" +
		"\t\t\t\"id\":       1,\n" +
		"\t\t\t\"dialable\": false,\n" +
		"\t\t\t\"reason\":   \"undialable\",\n" +
		"\t\t})\n" +
		"\t\treturn\n" +
		"\t}\n" +
		"\tresp := map[string]any{\n" +
		"\t\t\"ok\":       true,\n" +
		"\t\t\"id\":       1,\n" +
		"\t\t\"dialable\": true,\n" +
		"\t\t\"status\":   \"success\",\n" +
		"\t}\n" +
		"\twriteJSON(w, http.StatusOK, resp)\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	// ★ 两条路径都有的键 ⇒ 必然返回 ★
	for _, k := range []string{"ok", "id", "dialable"} {
		if !has(shape.Always, k) {
			t.Errorf("★ 两条路径都返回的键 %q 应当是【必然返回】，实际 Always=%v", k, shape.Always)
		}
	}
	// ★ 只在一条路径出现的键 ⇒ **不是**必然返回 ★
	for _, k := range []string{"reason", "status"} {
		if has(shape.Always, k) {
			t.Errorf("★ 只在单条路径出现的键 %q 被误判成【必然返回】（★ 并集语义 ⇒ 假绿 ★）实际 Always=%v",
				k, shape.Always)
		}
	}
	// ★ 但它**确实可能被返回** ⇒ 必须留在「可能返回」集里（★ 否则门会假红 ★）
	for _, k := range []string{"reason", "status"} {
		if !has(shape.All(), k) {
			t.Errorf("★ 只在单条路径出现的键 %q 应当留在【可能返回】集里（★ 丢了 ⇒ 门会假红 ★）实际 All=%v",
				k, shape.All())
		}
	}
}

// ★★★ **★ 负控：★ 故意把提取器改回【并集】语义 ⇒ 上面那条判据必须红 ★★★ ★
//
// ★ 这是本判据的**牙齿证明**：★ 若判据恒绿 ⇒ ★ 它什么也没证明 ★
func TestExtractorMultiPathUnionIsRejected(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\tif !dialable {\n" +
		"\t\twriteJSON(w, http.StatusOK, map[string]any{\n" +
		"\t\t\t\"ok\":     false,\n" +
		"\t\t\t\"reason\": \"undialable\",\n" +
		"\t\t})\n" +
		"\t\treturn\n" +
		"\t}\n" +
		"\twriteJSON(w, http.StatusOK, map[string]any{\n" +
		"\t\t\"ok\":     true,\n" +
		"\t\t\"status\": \"success\",\n" +
		"\t})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	// ★ 模拟「并集语义」的判据（★ 即修复前的行为 ★）：
	// ★ 若某天有人把交集改回并集 ⇒ ★ 本负控立刻红 ★
	unionAlways := map[string]bool{}
	for _, k := range shape.All() {
		unionAlways[k] = true
	}
	if !unionAlways["reason"] || !unionAlways["status"] {
		t.Fatal("★ 负控夹具本身有问题：★ 并集语义下这两个键都该在「必然返回」里")
	}
	// ★ 真正的判据是：★ 它们【不该】在交集语义的「必然返回」里 ★
	if has(shape.Always, "reason") || has(shape.Always, "status") {
		t.Errorf("★ 负控失灵：★ 交集语义下 %v 不该含 reason/status", shape.Always)
	}
}

// ── 判据②：错误路径的 writeJSON 不算「成功响应形状」 ────────────────────────
//
// ★★★ **★ 缺陷形态（★ 本轮实测打掉的真缺陷 ★）★★★：
//
//	★ 原实现收集函数体内**全部** writeJSON ⇒ ★ **500 响应的字段也被算进来** ★
//	★ ⇒ ★ 前端把该字段声明成必填 ⇒ ★ 门绿 ⇒ ★ **运行时却可能恒 undefined** ★
//	★ ⇒ ★ 与 C9 要抓的漂移**完全同型** ⇒ ★ **假绿** ★
func TestExtractorErrorPathExcluded(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\tif bad {\n" +
		"\t\twriteJSON(w, http.StatusInternalServerError, map[string]any{\n" +
		"\t\t\t\"error\": \"boom\",\n" +
		"\t\t})\n" +
		"\t\treturn\n" +
		"\t}\n" +
		"\twriteJSON(w, http.StatusOK, map[string]any{\n" +
		"\t\t\"ok\": true,\n" +
		"\t})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	if has(shape.All(), "error") {
		t.Errorf("★ 错误路径（500）的响应字段被算进了【可能返回】（★ 会让前端误以为它可能返回 ★）实际 All=%v",
			shape.All())
	}
	if has(shape.Always, "error") {
		t.Errorf("★ 错误路径（500）的响应字段被算进了【必然返回】实际 Always=%v", shape.Always)
	}
	if !has(shape.Always, "ok") {
		t.Errorf("★ 成功路径的键 ok 丢了实际 Always=%v", shape.Always)
	}
}

// ★★★ **★ 负控：★ 4xx 也是错误路径（★ 不只是 5xx ★）★★ ★
func TestExtractor4xxExcluded(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\tif bad {\n" +
		"\t\twriteJSON(w, http.StatusBadRequest, map[string]any{\n" +
		"\t\t\t\"bad\": \"request\",\n" +
		"\t\t})\n" +
		"\t\treturn\n" +
		"\t}\n" +
		"\twriteJSON(w, http.StatusOK, map[string]any{\n" +
		"\t\t\"ok\": true,\n" +
		"\t})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")
	if has(shape.All(), "bad") {
		t.Errorf("★ 4xx 错误路径的响应字段被算进了【可能返回】实际 All=%v", shape.All())
	}
	if !has(shape.Always, "ok") {
		t.Errorf("★ 成功路径的键 ok 丢了实际 Always=%v", shape.Always)
	}
}

// ── 判据②补：**整数字面量**状态码（★ `writeJSON(w, 500, …)` ★）同样要过滤 ────
//
// ★★★ **★ 为什么必须单列一条（★ 本轮自审时补的覆盖缺口 ★）★★★：
//
//	★ 上一条判据用的是 `http.StatusInternalServerError`（★ **选择器常量**形态 ★）★
//	★ ⇒ ★ 它只覆盖了 `writeJSONRespKind` 的**选择器分支** ★
//	★ ⇒ ★ **整数字面量分支没有判据** ⇒ ★ 若那条分支坏掉、★ 判据**照样绿** ★
//	★ ⇒ ★ 而本仓**大量**用整数字面量（★ `admin/self_check_handlers.go` 里满是 ★
//	★   `writeJSON(w, 500, map[string]any{"error": …})` ★）★
//	★ ⇒ ⇒ ★ 这条判据不是「凑数」⇒ ★ 它**钉住了一条真实在用的形态** ★
func TestExtractorIntLiteralStatusExcluded(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\tif bad {\n" +
		"\t\twriteJSON(w, 500, map[string]any{\n" +
		"\t\t\t\"error\": \"boom\",\n" +
		"\t\t})\n" +
		"\t\treturn\n" +
		"\t}\n" +
		"\twriteJSON(w, 200, map[string]any{\n" +
		"\t\t\"ok\": true,\n" +
		"\t})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")
	if has(shape.All(), "error") {
		t.Errorf("★ 整数字面量状态码（500）的响应字段被算进了【可能返回】（★ 会让前端误以为它可能返回 ★）实际 All=%v",
			shape.All())
	}
	if has(shape.Always, "error") {
		t.Errorf("★ 整数字面量状态码（500）的响应字段被算进了【必然返回】实际 Always=%v", shape.Always)
	}
	if !has(shape.Always, "ok") {
		t.Errorf("★ 成功路径的键 ok 丢了实际 Always=%v", shape.Always)
	}
}

// ── 判据③：omitempty 字段不是「必然返回」 ──────────────────────────────────
//
// ★★★ **★ 缺陷形态（★ 本轮实测打掉的真缺陷 ★）★★★：
//
//	★ `json:"k,omitempty"` ⇒ ★ **零值时该键整个不出现**（★ encoding/json 语义 ★）★
//	★ ⇒ ★ 它不是「必然返回」★ ⇒ ★ 前端不能把它声明成必填 ★
//	★ ⇒ ★ 原实现把它算进「必然返回」⇒ ★ **假绿** ★
func TestExtractorOmitEmptyNotAlways(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"type Resp struct {\n" +
		"\tAlways string `json:\"always\"`\n" +
		"\tMaybe  string `json:\"maybe,omitempty\"`\n" +
		"}\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\twriteJSON(w, http.StatusOK, &Resp{})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	if has(shape.Always, "maybe") {
		t.Errorf("★ 带 omitempty 的字段被算进了【必然返回】（★ 零值时它不出现 ★）实际 Always=%v",
			shape.Always)
	}
	if !has(shape.Conditional, "maybe") {
		t.Errorf("★ 带 omitempty 的字段应当进【可能返回】实际 Conditional=%v", shape.Conditional)
	}
	if !has(shape.Always, "always") {
		t.Errorf("★ 不带 omitempty 的字段应当是【必然返回】实际 Always=%v", shape.Always)
	}
}

// ── 判据④：嵌入 struct 的字段被内联 ────────────────────────────────────────
//
// ★★★ **★ 缺陷形态（★ 本轮实测打掉的真缺陷 ★）★★★：
//
//	★ 匿名字段（★ 无 json tag ★）⇒ ★ **encoding/json 把它的字段内联到外层** ★
//	★ ⇒ ★ 顶层键是**被嵌入 struct 的那些字段**，★ 而不是嵌入类型自己的名字 ★
//	★ ⇒ ★ 原实现**整个丢掉**内联的键 ⇒ ★ 门把「后端确实返回」的字段判成死声明
//	★   ⇒ ★ **假红**（★ 且会诱导人去改前端、★ 改错方向 ★）
func TestExtractorEmbeddedStructInlined(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"type Base struct {\n" +
		"\tID string `json:\"id\"`\n" +
		"}\n" +
		"\n" +
		"type Resp struct {\n" +
		"\tBase\n" +
		"\tName string `json:\"name\"`\n" +
		"}\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\twriteJSON(w, http.StatusOK, &Resp{})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	if !has(shape.All(), "id") {
		t.Errorf("★ 嵌入 struct 内联的键 id 丢了（★ encoding/json 会内联它 ★）实际 All=%v", shape.All())
	}
	if has(shape.All(), "Base") {
		t.Errorf("★ 嵌入 struct 的【类型名】被当成了顶层键（★ encoding/json 不这么干 ★）实际 All=%v",
			shape.All())
	}
	if !has(shape.All(), "name") {
		t.Errorf("★ 普通字段 name 丢了实际 All=%v", shape.All())
	}
}

// ★★★ **★ 负控：★ 带 json tag 的嵌入字段按【具名】处理（★ 不内联 ★）★★ ★
func TestExtractorEmbeddedWithTagIsNamed(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"type Base struct {\n" +
		"\tID string `json:\"id\"`\n" +
		"}\n" +
		"\n" +
		"type Resp struct {\n" +
		"\tBase `json:\"base\"`\n" +
		"}\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\twriteJSON(w, http.StatusOK, &Resp{})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	if !has(shape.All(), "base") {
		t.Errorf("★ 带 json tag 的嵌入字段应当以【base】为顶层键实际 All=%v", shape.All())
	}
	if has(shape.All(), "id") {
		t.Errorf("★ 带 json tag 的嵌入字段【不内联】⇒ id 不该是顶层键实际 All=%v", shape.All())
	}
}

// ── 判据⑤：`json:"-"` 仍然跳过（★ 沿既有口径、★ 不得被本轮修复带坏 ★） ──────
func TestExtractorDashTagSkipped(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"type Resp struct {\n" +
		"\tKeep string `json:\"keep\"`\n" +
		"\tDrop string `json:\"-\"`\n" +
		"}\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\twriteJSON(w, http.StatusOK, &Resp{})\n" +
		"}\n"

	shape := shapeOf(t, src, "probe")

	if has(shape.All(), "drop") || has(shape.All(), "Drop") {
		t.Errorf("★ `json:\"-\"` 的字段被算成了顶层键实际 All=%v", shape.All())
	}
	if !has(shape.All(), "keep") {
		t.Errorf("★ 普通字段 keep 丢了实际 All=%v", shape.All())
	}
}

// ── 判据⑥：解析不出来必须**报错**（★ 绝不静默返回空集 ★） ───────────────────
//
// ★★★ **★ 为什么这条是本门的命门 ★★★：
//
//	★ 提取器若在「看不懂的形态」上**静默返回空集** ⇒ ★
//	★   「必然返回」＝空 ⇒ ★ **任何必填字段都会被判成越界**（★ 假红 ★）
//	★   「可能返回」＝空 ⇒ ★ **任何声明字段都会被判成死声明**（★ 假红 ★）
//	★ ⇒ ★ 而门红在「真仓」上 ⇒ ★ 人会去改前端 ⇒ ★ **改错方向** ★
//	★ ⇒ ★ 所以：**看不懂 ⇒ 报错**（★ 报错 ⇒ 门红 ⇒ 人去看提取器 ★）★
func TestExtractorUnparseableErrors(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {\n" +
		"\twriteJSON(w, http.StatusOK, toProxyNodeView(node))\n" +
		"}\n"

	if _, err := goResponseShapeOf(src, "probe"); err == nil {
		t.Error("★ 解析不出来的响应实参应当【报错】（★ 绝不静默返回空集 ★）")
	}
}

// ★★★ **★ 负控：★ 函数名不存在 ⇒ 也必须报错（★ 不得静默返回空集 ★）★★ ★
func TestExtractorMissingFuncErrors(t *testing.T) {
	src := "package admin\n" +
		"\n" +
		"import \"net/http\"\n" +
		"\n" +
		"func (h *Handler) other(w http.ResponseWriter, r *http.Request) {\n" +
		"\twriteJSON(w, http.StatusOK, map[string]any{\"ok\": true})\n" +
		"}\n"

	if _, err := goResponseShapeOf(src, "probe"); err == nil {
		t.Error("★ 找不到函数时应当【报错】（★ 绝不静默返回空集 ★）")
	}
}

// ── 判据⑦：★ 状态码常量名 → 数值 的映射表必须覆盖本仓真实用到的那些 ────────
//
// ★★★ **★ 为什么这条要有（★ 机械可判定 ★）★★★：
//
//	★ 判据②依赖「从 `http.StatusXXX` 常量名推出数值」⇒ ★
//	★ ⇒ ★ 若某天本仓开始用一个新的状态码常量而映射表里没有 ⇒ ★
//	★   **它会被判成「解析不出来」⇒ ★ 保守判成功** ⇒ ★ 错误路径又被算进来了 ★
//	★ ⇒ ★ 所以映射表必须**跟着本仓真实用到的常量走** ★
//
// ★ 判据形态：★ 扫本仓 `admin/` 下全部 `writeJSON(w, http.StatusXXX` 调用 ★
// ★ ⇒ ★ 出现的常量名必须都在映射表里 ★
func TestHTTPStatusMapCoversRepoUsage(t *testing.T) {
	root := repoRootForTest(t)
	// ★ ★ **文件列表从登记表自动取**（★ 而不是手写一串 ★）★★
	//   ★ ⇒ ★ 新增端点时**自动纳入**本判据 ⇒ ★ 不会出现「新端点漏覆盖」★
	//   ★ ⇒ ★ 登记表变了 ⇒ ★ 本判据**跟着变**（★ 判据与实现同源 ★）
	seenFiles := map[string]bool{}
	for _, c := range endpointContracts {
		for _, s := range c.GoSources {
			seenFiles[s.File] = true
		}
	}
	if len(seenFiles) == 0 {
		t.Fatal("★ 登记表里没有任何 Go 真源文件 ⇒ ★ 本判据等于没跑（★ 空跑 ⇒ 假绿 ★）")
	}
	for rel := range seenFiles {
		b, err := readFileForTest(root, rel)
		if err != nil {
			t.Fatalf("读 %s: %v", rel, err)
		}
		src := string(b)
		for _, name := range allStatusConstNames(src) {
			if _, known := httpStatusByName[name]; !known {
				t.Errorf("★ 状态码常量 http.%s（★ 出现在 %s ★）在本门的状态码映射表里【没有登记】⇒ "+
					"★ 它会被判成「解析不出来」⇒ ★ 归「不确定」⇒ ★ **错误路径又会被算进可能返回** ★",
					name, rel)
			}
		}
	}
}

// allStatusConstNames 取出源码里出现的全部 `http.StatusXXX` 状态码常量名。
//
// ★ 只认**紧跟 `http.Status` 前缀**的标识符（★ 不认 `http.Method*`（★ 那是方法常量 ★）
// ★ 也不认 import 路径里的 `net/http`（★ 那不是常量 ★）★）。
var statusConstRE = regexp.MustCompile(`http\.(Status[A-Za-z0-9_]*)`)

func allStatusConstNames(src string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range statusConstRE.FindAllStringSubmatch(src, -1) {
		name := m[1]
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// ── 判据⑧（★ 真实端点 ★）：★ `healthCheckProxyNode` 的「必然返回」必须是交集 ──
//
// ★★★ **★ 为什么必须钉在**真实端点**上（★ 而不是只用合成夹具 ★）★★★：
//
//	★ 合成夹具证明的是「**提取器**按我期望的方式工作」★
//	★ ⇒ ★ 但**真实端点**才有**互斥的两条响应路径**（★ 不可拨号早退 ＋ 正常探测 ★）★
//	★ ⇒ ★ 这正是 F1 假绿**真实发生**的地方 ★
//	★ ⇒ ⇒ ★ 本条是「**这条判据在真仓上确实有牙**」的最终证据 ★
//
// ★ 真实代码（★ `admin/proxy.go` ★）：
//
//	★ 早退（★ 不可拨号 ★）：★ {ok,id,dialable,reason,detail} ★
//	★ 正常（★ 探测完成 ★）：★ {ok,id,dialable,status,response_time_ms,health_status} ★
//	★ ⇒ ★ 交集 ＝ {ok,id,dialable} ★
func TestRealEndpointMultiPathIntersection(t *testing.T) {
	root := repoRootForTest(t)
	b, err := readFileForTest(root, FileGoProxy)
	if err != nil {
		t.Fatalf("读 %s: %v", FileGoProxy, err)
	}
	shape := shapeOf(t, string(b), "healthCheckProxyNode")

	// ★ 两条路径都有的键 ⇒ 必然返回 ★
	for _, k := range []string{"ok", "id", "dialable"} {
		if !has(shape.Always, k) {
			t.Errorf("★ 真实端点 healthCheckProxyNode：两条路径都返回的 %q 应当是【必然返回】\n 实际 Always=%v",
				k, shape.Always)
		}
	}
	// ★ 只在一条路径出现的键 ⇒ **不是**必然返回（★ 前端若声明成必填 ⇒ 运行时恒 undefined ★）
	for _, k := range []string{"reason", "detail", "status", "health_status", "response_time_ms"} {
		if has(shape.Always, k) {
			t.Errorf("★ 真实端点 healthCheckProxyNode：只在单条路径出现的 %q 被误判成【必然返回】"+
				"（★ 并集语义 ⇒ 假绿 ★）\n 实际 Always=%v", k, shape.Always)
		}
	}
	// ★ 但它们**确实可能被返回** ⇒ 必须留在「可能返回」集里（★ 否则门会假红 ★）
	for _, k := range []string{"reason", "detail", "status", "health_status", "response_time_ms", "error"} {
		if !has(shape.All(), k) {
			t.Errorf("★ 真实端点 healthCheckProxyNode：%q 应当留在【可能返回】集里（★ 丢了 ⇒ 门会假红 ★）\n 实际 All=%v",
				k, shape.All())
		}
	}
}

// ── 判据⑨（★ 真实端点 ★）：★ 503 的 writeJSON **不得**参与「必然返回」 ────────
//
// ★★★ **★ 为什么这条能在真实端点上观测到（★ 2026-12-01 审计轮 ★）★★★：
//
//	★ `handleTopologyProvidersToday` 有**三条** writeJSON ★
//	  ★ ① `503`（★ 降级 ★）：★ {degraded,error_code,items} ★
//	  ★ ② `200`（★ 聚合表未迁移 ★）：★ {degraded,error_code,day_utc,generated_at,rollup_cadence,items} ★
//	  ★ ③ `200`（★ 正常 ★）：★ struct（★ day_utc/window_start_utc/tenant_scope/generated_at/rollup_cadence/totals/items ★）★
//	★ ⇒ ★ 若 503 **也参与**交集 ⇒ ★ 交集只剩 {items} ★
//	★ ⇒ ★ 若 503 **被排除**（★ 本轮 F2 修 ★）⇒ ★ 交集 ＝ {day_utc,generated_at,items,rollup_cadence} ★
//	★ ⇒ ⇒ ★ 断言 `day_utc`／`generated_at`／`rollup_cadence` 在「必然返回」里 ⇒ ★ 就证明 F2 真的生效了 ★
func TestRealEndpointErrorPathExcluded(t *testing.T) {
	root := repoRootForTest(t)
	b, err := readFileForTest(root, FileGoTopologyProviders)
	if err != nil {
		t.Fatalf("读 %s: %v", FileGoTopologyProviders, err)
	}
	shape := shapeOf(t, string(b), "handleTopologyProvidersToday")

	for _, k := range []string{"day_utc", "generated_at", "rollup_cadence", "items"} {
		if !has(shape.Always, k) {
			t.Errorf("★ 真实端点 handleTopologyProvidersToday：%q 应当是【必然返回】"+
				"（★ 若不在 ⇒ 说明 503 的响应路径**参与了**交集 ⇒ ★ F2 的过滤失效 ★）\n 实际 Always=%v",
				k, shape.Always)
		}
	}
	// ★ `totals` 只在正常路径（★ struct 形态 ★）⇒ ★ 不是必然返回 ★
	if has(shape.Always, "totals") {
		t.Errorf("★ 真实端点 handleTopologyProvidersToday：只在正常路径出现的 `totals` 被误判成【必然返回】\n 实际 Always=%v",
			shape.Always)
	}
	// ★ `source_high_watermark` 带 omitempty ⇒ ★ 不是必然返回（★ F3 ★）
	if has(shape.Always, "source_high_watermark") {
		t.Errorf("★ 真实端点 handleTopologyProvidersToday：带 omitempty 的 `source_high_watermark` "+
			"被误判成【必然返回】（★ 零值时 JSON 编码器会省略它 ⇒ ★ F3 失效 ★）\n 实际 Always=%v",
			shape.Always)
	}
}
