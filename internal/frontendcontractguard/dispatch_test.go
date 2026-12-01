package frontendcontractguard

// dispatch_test.go —— ★「路径分发器」识别的**锚点测试**（★ L227 轮 ★）。
//
// ★★★ **★ 为什么这条必须存在（★ 量具也要有牙齿 ★）★★★：
//
//	★ `dispatch.go` 是**量具**的一部分（★ 它决定哪些端点进差异清单 ★）★
//	★ ⇒ ★ 若它恒假 ⇒ ★ 分发器**混进清单** ⇒ ★ 下一轮按清单改前端 ⇒ ★ **改错** ★
//	★ ⇒ ★ 若它恒真 ⇒ ★ 大量可判端点被剔出 ⇒ ★ 清单**空得没意义** ★
//	★ ⇒ ⇒ ★ 所以必须**钉死**：★ 已知分发器**必须命中**、★ 已知普通 handler **必须不命中** ★★
import (
	"os"
	"path/filepath"
	"testing"
)

// TestPathDispatcherAnchors —— ★ 分发器识别的锚点（★ 必须命中／必须不命中 ★）。
func TestPathDispatcherAnchors(t *testing.T) {
	root := repoRootOf(t)

	// ★ **必须命中**：★ 这些都是**按 URL 路径分派**的 handler ★
	mustHit := []struct {
		file string
		fn   string
		why  string
	}{
		{"admin/usage_trend_v2.go", "handleUsageTrendV2",
			"★ `strings.HasSuffix(r.URL.Path, \"/top-rankings\")` ★"},
		{"admin/format_anomalies.go", "handleFormatAnomalySubrouter",
			"★ 路径经局部变量派生（★ `parts := strings.Split(…r.URL.Path…)` ★）⇒ ★ 条件里只看得见 `parts` ★"},
		{"admin/maas_usage_v2.go", "handleMaaSUsageV2",
			"★ `r.URL.Path == \"/api/maas/v2/usage/requests\"` ★"},
		{"admin/users.go", "handleUsers",
			"★ `r.URL.Path == \"/api/users\"` ★"},
	}
	// ★ **必须不命中**：★ 这些是**单端点**的普通 handler ★
	mustMiss := []struct {
		file string
		fn   string
		why  string
	}{
		{"admin/auth_captcha.go", "handleCaptcha", "★ 体内完全不碰 URL 路径 ★"},
		{"admin/storage_config.go", "handleStorageTestPath",
			"★ 体内只有**结构体字段** `.Path`（★ 不是 `X.URL.Path` ★）★"},
		{"admin/session_state_handlers.go", "handleListSessions",
			"★ 单端点、★ 不按路径分派 ★"},
	}

	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	for _, c := range mustHit {
		if !isPathDispatcher(idx.list(), c.fn) {
			t.Errorf("★ 锚点失灵：★ %s#%s **应当命中**分发器（★ %s ★）", c.file, c.fn, c.why)
		}
	}
	for _, c := range mustMiss {
		if isPathDispatcher(idx.list(), c.fn) {
			t.Errorf("★ 锚点失灵：★ %s#%s **不该命中**分发器（★ %s ★）", c.file, c.fn, c.why)
		}
	}
}

// TestExhaustiveRangeKeys —— ★「穷尽 range 写 map」的语义（★ 键集合被算进去 ★）。
//
// ★★★ **★ 为什么必须钉它（★ L227 轮实测撞到的通用缺口 ★）★★★：
//
//	★ `admin/user_usage_stats_v2.go#handleUserStatsV2` 写的是 ★
//	  ★ `for key, value := range map[string]any{ … } { fields[key] = … }` ★
//	★ ⇒ ★ 旧实现只看「下标是字符串字面量」⇒ ★ **整条写入被丢弃** ★
//	★ ⇒ ★ 于是 `fields` 只剩种子 map 的几个键 ⇒ ★ 前端声明的必填字段**全成越界** ★
//	★ ⇒ ⇒ ★ 这是**假阳** ⇒ ★ 必须让这条判据有牙齿 ★
func TestExhaustiveRangeKeys(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	shape, err := goResponseShapeOfFiles(idx.list(), "handleUserStatsV2")
	if err != nil {
		t.Fatalf("提取 handleUserStatsV2: %v", err)
	}
	// ★ 这些键**由穷尽 range 写入** ⇒ ★ 必须在「必然返回」里 ★
	for _, k := range []string{"user_id", "username", "tenant_id", "days", "key_count", "degraded"} {
		if !contains(shape.Always, k) {
			t.Errorf("★ 穷尽 range 语义失灵：★ `fields[key] = …` 写入的键 %q 不在必然返回键集里（★ %v ★）",
				k, shape.Always)
		}
	}
	// ★ 种子 map 的键**本来就在**⇒ ★ 也要在 ★
	for _, k := range []string{"daily", "kpi", "top_models", "top_apps", "top_keys", "recent_requests"} {
		if !contains(shape.Always, k) {
			t.Errorf("★ 种子 map 的键 %q 不在必然返回键集里（★ %v ★）", k, shape.Always)
		}
	}
}

// TestExhaustiveRangeIsConditionalUnderIf —— ★ 同族形态：★ 写在 `if` 里 ⇒ ★ **条件**而非必然 ★。
//
// ★ 实测锚点：★ `admin/session_turns_v2.go` 的 `meta[key] = value`（★ 在 `if value != nil` 里 ★）★★
func TestExhaustiveRangeIsConditionalUnderIf(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	shape, err := goResponseShapeOfFiles(idx.list(), "serveSessionTurnDetailDB")
	if err != nil {
		t.Skipf("★ 提取 serveSessionTurnDetailDB 失败（★ 换实现就跳过 ★）：%v", err)
	}
	// ★ `t0_arrived_at` 等键**只在 `value != nil` 时写** ⇒ ★ 不能算「必然」 ★
	for _, k := range []string{"t0_arrived_at", "t1_total_enqueued_at"} {
		if contains(shape.Always, k) {
			t.Errorf("★ 条件写被误判成必然：★ %q 在必然返回键集里（★ %v ★）", k, shape.Always)
		}
	}
}

// TestMultiShapeDetection —— ★「多形状端点」的识别（★ 互斥分支 ⇒ ★ 交集为空 ★）。
//
// ★ 实测锚点：★ `admin/auth.go#handleLogin`（★ JWT 分支 ／ legacy admin-key 分支 ★）★★
func TestMultiShapeDetection(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	shape, err := goResponseShapeOfFiles(idx.list(), "handleLogin")
	if err != nil {
		t.Fatalf("提取 handleLogin: %v", err)
	}
	if !shape.MultiShape() {
		t.Errorf("★ 多形状识别失灵：★ handleLogin 应被认出是「互斥的多种成功形状」（★ %v ★）", shape.Variants)
	}
	if len(shape.Variants) < 2 {
		t.Errorf("★ 多形状识别失灵：★ 变体数应 ≥2、★ 实际 %d", len(shape.Variants))
	}
	// ★ 对照组：★ `handleCaptcha` 只有一个成功分支 ⇒ ★ **不是**多形状 ★
	s2, err := goResponseShapeOfFiles(idx.list(), "handleCaptcha")
	if err != nil {
		t.Fatalf("提取 handleCaptcha: %v", err)
	}
	if s2.MultiShape() {
		t.Errorf("★ 多形状识别**误判**：★ handleCaptcha 只有一条成功分支、★ 不该是多形状（★ %v ★）", s2.Variants)
	}
}

// TestGoPkgIndexFindsCrossFileDecl —— ★ 包级索引能跨文件找到声明（★ 本轮改造的根因修复 ★）。
func TestGoPkgIndexFindsCrossFileDecl(t *testing.T) {
	root := repoRootOf(t)
	idx, err := newGoPkgIndex(root, "admin")
	if err != nil {
		t.Fatalf("建 admin 包索引: %v", err)
	}
	// ★ `handleUsageTrendV2` 在 `usage_trend_v2.go`、★ 而它用的结构体在 `usage_trend_series.go` ★
	// ★ ⇒ ★ 单文件查找**必然查不到**（★ 那是本轮修的根因 ★）★
	shape, err := goResponseShapeOfFiles(idx.list(), "handleUsageTrendV2")
	if err != nil {
		t.Fatalf("提取 handleUsageTrendV2: %v", err)
	}
	if len(shape.All()) == 0 {
		t.Fatalf("★ 包级提取仍拿到空形状（★ %v ★）", shape)
	}
	// ★ 该 handler 的结构体定义在**另一个文件**⇒ ★ 单文件入口拿不到 ⇒ ★ 用来证明改动有效 ★
	src, err := os.ReadFile(filepath.Join(root, "admin/usage_trend_v2.go"))
	if err != nil {
		t.Fatalf("读 usage_trend_v2.go: %v", err)
	}
	single, err := goResponseShapeOf(string(src), "handleUsageTrendV2")
	if err != nil {
		t.Fatalf("单文件提取: %v", err)
	}
	if len(single.All()) > 0 {
		t.Errorf("★ 单文件入口**本该拿不到**跨文件类型（★ 却拿到 %v ★）⇒ ★ 本轮的根因修复可能失效", single.All())
	}
}
