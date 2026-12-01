package frontendcontractguard

// contract_pathscope_test.go —— ★「门侧按路径裁剪」的锚点测试（★ L242 轮 ★）。
//
// ★★★ **★ 为什么这条必须存在（★ 量具/判据的量具 ★）★★★：
//
//	★ 本轮的改造**不改变任何既有登记的结论**（★ L240 轮 114 组合实测逐条相同 ★）★
//	★ ⇒ ★ 「门还是绿的」**证明不了**「裁剪接上了」（★ 那正是**恒绿门**的老形态 ★）★
//	★ ⇒ ⇒ ★ 必须**直接断言「按路径算出来的形状真的不同」** ★★
//
// ★★★ **★ 锚点用**真实源码**里的真实分发器 ★★★**：
//
//	★ `admin/usage_trend_v2.go#handleUsageTrendV2` ★
//	★   ★ 按 URL 后缀分派 `/trend-models` 与 `/trend-series` ★
//	★   ★ 两条路径**各有各的**响应结构体（★ `usageTrendModelsResponse` ／★ `usageTrendSeriesResponse` ★）★
import (
	"os"
	"path/filepath"
	"testing"
)

// TestContractPathScopeShapesDiffer —— ★ **同一分发器、★ 不同路径 ⇒ 形状必须不同** ★。
//
// ★★★ **★ 为什么这条是本轮的**核心锚点**（★ 而不只是「形状算得出来」★）★★★：
//
//	★ 若门侧仍是「全量口径」⇒ ★ 两条路径拿到的形状**一样**（★ 都是两条分支的并集 ★）★
//	★ ⇒ ★ 那么「另一条路径独有的键」**永远抓不到**（★ 死声明判不出来 ★）★
//	★ ⇒ ⇒ ★ 本条断言的就是「**形状随路径变**」——★ **恒绿的判据过不了这一条** ★★
func TestContractPathScopeShapesDiffer(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	models, err := goResponseShapeOfPathIn(idx.list(), idx.fileOf("admin/usage_trend_v2.go"),
		"handleUsageTrendV2", pathRequest{path: "/api/admin/usage/v2/trend-models", method: "GET"})
	if err != nil {
		t.Fatalf("取 trend-models 形状: %v", err)
	}
	series, err := goResponseShapeOfPathIn(idx.list(), idx.fileOf("admin/usage_trend_v2.go"),
		"handleUsageTrendV2", pathRequest{path: "/api/admin/usage/v2/trend-series", method: "GET"})
	if err != nil {
		t.Fatalf("取 trend-series 形状: %v", err)
	}
	// ★ **models 独有**：★ `models` ★ ／★ **series 独有**：★ `series`／`bucket_minutes`／`top` ★
	if !contains(models.Always, "models") {
		t.Errorf("★ 锚点失灵：★ trend-models 的形状应当含 models、★ 实得 Always=%v", models.Always)
	}
	if contains(models.Always, "series") {
		t.Errorf("★ 锚点失灵：★ trend-models 的形状**混进了** series 分支的键 series"+
			"（★ Always=%v ★）⇒ ★ 路径裁剪没生效（★ 恒绿形态 ★）", models.Always)
	}
	if !contains(series.Always, "series") {
		t.Errorf("★ 锚点失灵：★ trend-series 的形状应当含 series、★ 实得 Always=%v", series.Always)
	}
	if contains(series.Always, "models") {
		t.Errorf("★ 锚点失灵：★ trend-series 的形状**混进了** models 分支的键 models"+
			"（★ Always=%v ★）⇒ ★ 路径裁剪没生效（★ 恒绿形态 ★）", series.Always)
	}
	if contains(models.Always, "bucket_minutes") || contains(models.Always, "top") {
		t.Errorf("★ 锚点失灵：★ trend-models 的形状混进了 series 独有的键"+
			"（★ Always=%v ★）⇒ ★ 路径裁剪没生效", models.Always)
	}
}

// TestContractPathScopeIsTighterThanFull —— ★ **裁剪后的形状必须比全量形状更窄** ★。
//
// ★★★ **★ 为什么这条必测（★ 方向性 ★）★★★：
//
//	★ 「裁剪」的意义是**变窄**（★ 只含这条路径真会写的键 ★）★
//	★ ⇒ ★ 若某条路径裁剪后的形状**反而更宽** ⇒ ★ 说明裁剪器在**合并分支**（★ 而非选中分支 ★）★
//	★ ⇒ ⇒ ★ 那就是「拍平」的另一种形态（★ L240 轮修的那一族 ★）★★
func TestContractPathScopeIsTighterThanFull(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	full, err := goResponseShapeOfFilesIn(idx.list(), idx.fileOf("admin/usage_trend_v2.go"), "handleUsageTrendV2")
	if err != nil {
		t.Fatalf("取全量形状: %v", err)
	}
	models, err := goResponseShapeOfPathIn(idx.list(), idx.fileOf("admin/usage_trend_v2.go"),
		"handleUsageTrendV2", pathRequest{path: "/api/admin/usage/v2/trend-models", method: "GET"})
	if err != nil {
		t.Fatalf("取 trend-models 形状: %v", err)
	}
	if len(models.All()) >= len(full.All()) {
		t.Errorf("★ 锚点失灵：★ 裁剪后的形状应当**更窄**（★ 全量 %v ／★ 裁剪 %v ★）⇒ ★ 裁剪器在合并分支",
			full.All(), models.All())
	}
	// ★ **全量口径下** models 分支的键**也在** ⇒ ★ 这正是「不裁剪就抓不到死声明」的原因 ★
	if !contains(full.All(), "series") {
		t.Errorf("★ 锚点失灵：★ 全量形状应当含 series（★ 那是另一条路径独有的键 ★）、★ 实得 %v", full.All())
	}
	if contains(models.All(), "series") {
		t.Errorf("★ 锚点失灵：★ 裁剪后的形状不该含 series、★ 实得 %v", models.All())
	}
}

// TestContractPathScopeCoversDeclaredRequired —— ★ **裁剪后的形状必须覆盖前端必填** ★。
//
// ★★★ **★ 为什么这条必测（★ 登记的前置条件 ★）★★★：
//
//	★ 这两条 usage-trend 端点**能登记**的前提是：★ 裁剪后的形状**覆盖**前端声明的必填字段 ★
//	★ ⇒ ★ 少了它、★ 「能登记」只是探针的一句打印、★ 门侧并没有真的验过 ★★
func TestContractPathScopeCoversDeclaredRequired(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "web/src/api/usage.ts"))
	if err != nil {
		t.Fatalf("读前端声明: %v", err)
	}
	b := string(raw)
	cases := []struct {
		iface string
		path  string
	}{
		{"UsageTrendModelsResponse", "/api/admin/usage/v2/trend-models"},
		{"UsageTrendSeriesResponse", "/api/admin/usage/v2/trend-series"},
	}
	for _, c := range cases {
		required, optional := tsFields(b, c.iface)
		if len(required) == 0 {
			t.Fatalf("★ 取不到 %s 的必填字段（★ 前端声明改名了？★）", c.iface)
		}
		shape, err := goResponseShapeOfPathIn(idx.list(), idx.fileOf("admin/usage_trend_v2.go"),
			"handleUsageTrendV2", pathRequest{path: c.path, method: "GET"})
		if err != nil {
			t.Fatalf("★ 取 %s 的形状失败: %v", c.iface, err)
		}
		for _, f := range required {
			if !contains(shape.Always, f) {
				t.Errorf("★ 锚点失灵：★ %s 的必填字段 %s 不在**必然返回**里（★ Always=%v ★）",
					c.iface, f, shape.Always)
			}
		}
		for _, f := range optional {
			if !contains(shape.All(), f) {
				t.Errorf("★ 锚点失灵：★ %s 的可选字段 %s 不在**可能返回**里（★ 全集 %v ★）",
					c.iface, f, shape.All())
			}
		}
	}
}
