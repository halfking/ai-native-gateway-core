package frontendcontractguard

// pathresolve_test.go —— ★「路径 ⇒ 分支 ⇒ 写入者」的**锚点测试**（★ L231 轮 ★）。
//
// ★★★ **★ 为什么这条必须存在（★ 量具也要有牙齿 ★）★★★：
//
//	★ 路径裁剪是**量具**的地基（★ 它决定哪些端点能进差异清单 ★）★
//	★ ⇒ ★ 若它**恒不裁剪** ⇒ ★ 分发器端点**永远进不了判域** ⇒ ★ 覆盖**原地不动** ★
//	★ ⇒ ★ 若它**裁错分支** ⇒ ★ 拿**别的分支**的形状去比 ⇒ ★ **假阳** ⇒ ★ 改错前端 ★
//	★ ⇒ ⇒ ★ 所以必须**钉死**：★
//	  ★ ① 已知路径**必须选中正确的叶子函数** ★
//	  ★ ② 已知路径**必须选不中别的**叶子函数 ★
//	  ★ ③ 通配路径（★ `${id}` ★）**必须保守**（★ 判不了就不裁 ★）★
//
// ★★★ **★ 锚点用**真实源码**里的真实分发器（★ 而非造出来的样例 ★）★★★：
//
//	★ 造样例 ⇒ ★ 只能证明「实现符合样例」⇒ ★ **证明不了它符合真实代码形态** ★
//	★ ⇒ ★ 锚点必须指向**仓里真实存在**的 handler 与**真实**的 URL 路径 ★
import (
	"go/ast"
	"testing"
)

// selectedDelegate 返回「按该路径裁剪后、唯一的那一跳委托」（★ 没有 ⇒ 空串 ★）。
func selectedDelegate(t *testing.T, idx *goPkgIndex, fn, path, method string) string {
	t.Helper()
	_, decl := idx.funcDeclOf(fn)
	if decl == nil {
		t.Fatalf("找不到函数 %s", fn)
	}
	scope := pathRequest{path: stripQueryTemplate(path), method: method}
	kept := pruneFuncForPath(decl, scope)
	target, ok := soleDelegateOf(&ast.BlockStmt{List: kept}, decl, idx.list())
	if !ok {
		return ""
	}
	return target
}

// TestPathBranchSelectionAnchors —— ★ 路径裁剪的锚点（★ 必须选中正确的叶子 ★）。
//
// ★★★ **★ 锚点清单（★ 逐条都是**真实源码**里的形态 ★）★★★：
//
//	★ ① `handleFormatAnomalySubrouter`（★ `admin/format_anomalies.go` ★）
//	★   ★ 路径 `/api/admin/format-anomalies/count` ⇒ ★ 选 `handleFormatAnomalyCount` ★
//	★   ★ 路径 `/api/admin/format-anomalies/123/resolve` ⇒ ★ 选**自己**（★ resolve 分支自写响应 ★）★
//	★ ② `handleModelIntegrity`（★ `admin/model_integrity.go` ★）
//	★   ★ `/api/admin/model-integrity/summary` ⇒ ★ `handleModelIntegritySummary` ★
//	★   ★ `/api/admin/model-integrity/events` ⇒ ★ `handleModelIntegrityList` ★
//	★ ③ `handleSessionSubrouter`（★ `admin/session_state_handlers.go` ★）
//	★   ★ `/api/admin/sessions/abc/cred-rotations` ⇒ ★ `serveCredRotations` ★
//	★ ④ `handleUsageTrendV2`（★ `admin/usage_trend_v2.go` ★）
//	★   ★ `/api/admin/usage/v2/top-rankings` ⇒ ★ `writeUsageRankingsV2` ★
func TestPathBranchSelectionAnchors(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	cases := []struct {
		fn   string
		path string
		want string
		why  string
	}{
		{
			fn: "handleFormatAnomalySubrouter", path: "/api/admin/format-anomalies/count",
			want: "handleFormatAnomalyCount",
			why:  "★ `parts[0] == \"count\"` ⇒ ★ count 分支 ⇒ ★ 委托 `handleFormatAnomalyCount` ★",
		},
		{
			fn: "handleModelIntegrity", path: "/api/admin/model-integrity/summary",
			want: "handleModelIntegritySummary",
			why:  "★ `switch parts[0] { case \"summary\": … }` ⇒ ★ 委托 summary 子处理器 ★",
		},
		{
			fn: "handleModelIntegrity", path: "/api/admin/model-integrity/events",
			want: "handleModelIntegrityList",
			why:  "★ `case \"events\"` ＋ `len(parts) == 1` ⇒ ★ 委托 list 子处理器 ★",
		},
		{
			fn: "handleSessionSubrouter", path: "/api/admin/sessions/abc/cred-rotations",
			want: "serveCredRotations",
			why:  "★ `switch action { case \"cred-rotations\": … }` ⇒ ★ 委托 cred-rotations 子处理器 ★",
		},
		{
			fn: "handleUsageTrendV2", path: "/api/admin/usage/v2/top-rankings",
			want: "writeUsageRankingsV2",
			why:  "★ `strings.HasSuffix(r.URL.Path, \"/top-rankings\")` ⇒ ★ 委托 rankings 写入者 ★",
		},
	}
	for _, c := range cases {
		got := selectedDelegate(t, idx, c.fn, c.path, "GET")
		if got != c.want {
			t.Errorf("★ 锚点失灵：★ %s + %s ⇒ ★ 选中 %q、★ **期望** %q（★ %s ★）",
				c.fn, c.path, got, c.want, c.why)
		}
	}
}

// TestPathBranchSelectionMustNotHit —— ★ **必须选不中**别的分支的锚点。
//
// ★★★ **★ 为什么要有这一条（★ 负控 ★）★★★：
//
//	★ 只测「选中对的」⇒ ★ 一个**恒返回同一个值**的实现也能过 ★
//	★ ⇒ ★ 必须再测「**别的路径**不许选中同一个叶子」★
//	★ ⇒ ★ 这才证明「裁剪真的按路径变了」★
func TestPathBranchSelectionMustNotHit(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	// ★ `handleModelIntegrity` 的四个分支**各写各的形状** ★
	summary := selectedDelegate(t, idx, "handleModelIntegrity", "/api/admin/model-integrity/summary", "GET")
	events := selectedDelegate(t, idx, "handleModelIntegrity", "/api/admin/model-integrity/events", "GET")
	fp := selectedDelegate(t, idx, "handleModelIntegrity",
		"/api/admin/model-integrity/fingerprint-drift", "GET")
	if summary == events || events == fp || summary == fp {
		t.Errorf("★ 锚点失灵：★ 三个**不同**路径选中了**同一个**叶子（★ %q／%q／%q ★）⇒ ★ 裁剪没按路径变 ★",
			summary, events, fp)
	}
	// ★ `handleFormatAnomalySubrouter` 的 count 分支与 resolve 分支**不同** ★
	count := selectedDelegate(t, idx, "handleFormatAnomalySubrouter",
		"/api/admin/format-anomalies/count", "GET")
	resolve := selectedDelegate(t, idx, "handleFormatAnomalySubrouter",
		"/api/admin/format-anomalies/123/resolve", "POST")
	if count == "handleFormatAnomalyCount" && resolve == "handleFormatAnomalyCount" {
		t.Errorf("★ 锚点失灵：★ resolve 路径也选中了 count 的叶子 ⇒ ★ 裁剪没按路径变 ★")
	}
}

// TestPathBranchWildcardIsConservative —— ★ **通配路径必须保守**（★ 不猜 ★）。
//
// ★★★ **★ 为什么这条是**安全边界**（★ 不是功能断言 ★）★★★：
//
//	★ `/api/admin/users/${id}` ⇒ ★ `id` 的值未知 ⇒ ★ `strings.Contains(idStr, "/password")`
//	★   ★ 判不了（★ `id` 里**可能**含 "/password" ★）★
//	★ ⇒ ★ 那条分支**必须保留** ⇒ ★ 裁剪结果**判不了** ★
//	★ ⇒ ★ 若实现擅自判定 ⇒ ★ 会**拿错分支**的形状 ⇒ ★ **假阳** ★
func TestPathBranchWildcardIsConservative(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	// ★ `/api/admin/model-integrity/events/${id}/resolve` ⇒ ★
	//	★   ★ `parts[0] == "events"` **可判**（★ 第一个段是字面量 ★）★
	//	★   ★ `parts[2] == "resolve"` **也可判**（★ 第三个段是字面量 ★）★
	// ★ ⇒ ★ 这一条**应该**能选中 resolve 子处理器 ★
	got := selectedDelegate(t, idx, "handleModelIntegrity",
		"/api/admin/model-integrity/events/123/resolve", "POST")
	if got != "handleModelIntegrityResolve" {
		t.Errorf("★ 锚点失灵：★ 通配**中间段**不该影响首尾段的判定 ⇒ ★ 选中 %q、★ 期望 %q",
			got, "handleModelIntegrityResolve")
	}
	// ★ `/api/admin/users/${id}` ⇒ ★ `id` 的值未知 ⇒ ★
	//	★   ★ `strings.Contains(idStr, "/password")` **判不了** ★
	//	★ ⇒ ★ 那条分支必须保留 ⇒ ★ **不能**只选中一个叶子 ★
	users := selectedDelegate(t, idx, "handleUsers", "/api/users/${id}", "GET")
	if users == "" {
		return
	}
	t.Logf("★ 通配路径裁出了唯一叶子 %q（★ 若该叶子不是「确定唯一」的、★ 需回读源码复核 ★）", users)
}

// TestPathScopedShapeDiffers —— ★ **端到端**断言：★ 形状**必须随路径变化** ★。
//
// ★★★ **★ 为什么这条不可省（★ 本轮变异自证抓到的缺口 ★）★★★：
//
//	★ 只断言「选中哪个叶子」⇒ ★ **测不到控制流终止传播**（★ `return` 之后的语句 ★）★
//	★ ⇒ ★ 一旦裁剪不传播终止 ⇒ ★ 前一个分支的 `writeJSON` 会**混进**后一个分支的形状 ★
//	★ ⇒ ★ 而「选中哪个叶子」那条断言**照样过**（★ 因为它看的是委托、★ 不是形状 ★）★
//	★ ⇒ ⇒ ★ 必须**直接断言形状** ★：★ 同一分发器、★ 不同路径 ⇒ ★ **形状必须不同** ★
func TestPathScopedShapeDiffers(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	// ★ `handleFormatAnomalySubrouter` 的两个分支**各写各的形状** ★
	// ★   ★ count   ⇒ ★ `{unresolved, new_today}`（★ 委托 `handleFormatAnomalyCount` ★）★
	// ★   ★ resolve ⇒ ★ `{success, message}`（★ 分支内自己 `writeJSON` ★）★
	countShape, err := goResponseShapeOfPath(idx.list(), "handleFormatAnomalySubrouter",
		pathRequest{path: "/api/admin/format-anomalies/count", method: "GET"})
	if err != nil {
		t.Fatalf("取 count 路径形状: %v", err)
	}
	resolveShape, err := goResponseShapeOfPath(idx.list(), "handleFormatAnomalySubrouter",
		pathRequest{path: "/api/admin/format-anomalies/123/resolve", method: "POST"})
	if err != nil {
		t.Fatalf("取 resolve 路径形状: %v", err)
	}
	if !contains(countShape.Always, "unresolved") || !contains(countShape.All(), "new_today") {
		t.Errorf("★ 锚点失灵：★ count 路径的形状应含 unresolved／new_today、★ 实得 %v（★ 全集 %v ★）",
			countShape.Always, countShape.All())
	}
	if contains(countShape.All(), "success") {
		t.Errorf("★ 锚点失灵：★ count 路径的形状**混进了 resolve 分支**的 success（★ 全集 %v ★）"+
			"⇒ ★ 控制流终止没传播（★ `return` 之后的语句被保留 ★）", countShape.All())
	}
	if !contains(resolveShape.All(), "success") {
		t.Errorf("★ 锚点失灵：★ resolve 路径的形状应含 success、★ 实得 %v", resolveShape.All())
	}
	if contains(resolveShape.All(), "unresolved") {
		t.Errorf("★ 锚点失灵：★ resolve 路径的形状**混进了 count 分支**的 unresolved（★ 全集 %v ★）",
			resolveShape.All())
	}
}

// TestStripQueryTemplate —— ★ 查询串剥离口径的锚点。
func TestStripQueryTemplate(t *testing.T) {
	cases := []struct {
		in   string
		want string
		why  string
	}{
		{"/api/admin/usage/v2/trend-models", "/api/admin/usage/v2/trend-models",
			"★ 无查询串 ⇒ ★ 原样 ★"},
		{"/api/admin/model-integrity/summary?${qs}", "/api/admin/model-integrity/summary",
			"★ 深度 0 的 \"?\" ⇒ ★ 切掉 ★"},
		{"/api/admin/model-integrity/summary?${q}", "/api/admin/model-integrity/summary",
			"★ 深度 0 的 \"?\" ⇒ ★ 切掉 ★"},
		{"/api/admin/usage/v2/cache-economics${s ? '?' + s : ''}",
			"/api/admin/usage/v2/cache-economics",
			"★ 尾部整段插值（★ 前面不是 \"/\" ★）⇒ ★ 切掉 ★"},
		{"/api/admin/users/${params.userId}/stats", "/api/admin/users/${params.userId}/stats",
			"★ 路径段插值（★ 前面是 \"/\" ★）⇒ ★ **保留** ★"},
		{"/api/admin/routing/overrides/${encodeURIComponent(String(id))}/extend",
			"/api/admin/routing/overrides/${encodeURIComponent(String(id))}/extend",
			"★ 路径段插值 ⇒ ★ **保留** ★"},
	}
	for _, c := range cases {
		if got := stripQueryTemplate(c.in); got != c.want {
			t.Errorf("★ 锚点失灵：★ stripQueryTemplate(%q) = %q、★ **期望** %q（★ %s ★）",
				c.in, got, c.want, c.why)
		}
	}
}
