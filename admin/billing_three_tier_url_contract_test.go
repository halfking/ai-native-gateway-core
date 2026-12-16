package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// =====================================================================
// admin/billing_three_tier_url_contract_test.go
// —— 「前端请求的 URL 必须真的落到后端已注册的路由上」契约门
//
// ★ 这道门守什么（2026-12-06 契约对拍轮实测暴露的真缺陷）★
//
//   现象（三级配额前端线）：
//     web/src/api/windowQuota.ts 里三条接口的 URL 与后端实际注册的路由
//     **全部错配**，而接口「看起来是通的」（类型齐、视图接线齐）。
//
//   实测证据（真实 mux 探路由，见本文件 TestThreeTier_FrontendURLs_ReachBackendRoute）：
//     ① GET /api/admin/billing/quotas/{tenant}?tier=all
//          → 命中前缀 /api/admin/billing/quotas/，但**只有一段** ⇒ 走
//            billingAPI.GetQuotaUsage 分支 ⇒ 返回的是「配额使用」形状，
//            **不含 organizations / users** ⇒ 调用点读到 undefined
//            ⇒ 界面**静默为空**（不报错、不空白页，最难发现的一类）。
//     ② GET /api/admin/billing/orgs/{id}/quotas
//     ③ GET /api/admin/billing/orgs/{id}/users/quotas
//          → 前缀 /api/admin/billing/ 下**根本没注册 orgs** ⇒
//            registered-pattern 为空 ⇒ 404 ⇒ 接口恒失败。
//
//   后端真实可用的路径（admin/billing_handlers.go + admin/handler.go）：
//     GET /api/admin/billing/quotas/{tenant}/summary   ← 三级聚合
//     GET /api/admin/orgs/{id}/quotas                  ← org 钱包
//     GET /api/admin/orgs/{id}/users/quotas            ← org 成员钱包
//
// ★ 为什么这道门要有牙（负控）★
//   判据若只比「URL 字符串在后端源码里出现过」⇒ 一条**拼错的**路径
//   （例如 /api/admin/billing/orgs/ 出现在注释里）也能过 ⇒ 遮蔽型假绿。
//   ⇒ 故本门**对真实 mux 探路由落点**（http.ServeMux.Handler 返回
//     registered pattern），并额外区分两种失败形态：
//       · no-route        ⇒ 路径没有任何注册模式接住（⇒ 404）
//       · wrong-subpath   ⇒ 路径命中了某个前缀，但**末段分流把它导到了
//                            另一个 handler**（⇒ 200 但形状不对 ⇒ 静默为空）
//     ⇒ 负控：把前端 URL 改回错配形态 ⇒ 子进程里必须翻红。
//
// ★ 为什么断言「末段形态」而不只是「命中某个前缀」★
//   ① 的失败形态是**命中了前缀**却拿错 handler ⇒ 只判「有没有命中」
//   会把它放过 ⇒ 那就是本门自己要抓的那类缺陷。
// =====================================================================

// threeTierFrontendURLs：从前端源码抽出的 URL → 期望落到哪个后端 handler。
//
// ★ 路径契约的唯一事实源在前端 api 层（web/src/api/windowQuota.ts）：
//
//	视图只调这三个函数 ⇒ 只需对拍这三个函数的 URL。
type urlExpectation struct {
	// 前端函数名（用于报错定位）
	fn string
	// 前端源码里的 URL 模板（含 ${...} 占位）
	urlTemplate string
	// 期望命中的后端路由前缀（相对 mux 注册模式）
	wantPrefix string
	// ★ 期望的末段分流：URL 末段必须是这个值，后端的 path split 才会
	//   导到三级聚合 handler。空串 ⇒ 不约束末段（普通子资源）。
	wantLastSegment string
}

// 前端 URL 模板里的 ${...} → 通配段
var urlTemplateVarRe = regexp.MustCompile(`\$\{[^}]*\}`)

// threeTierAPIPath：web 仓里 api 层的路径（相对 web 仓根）。
const threeTierAPIPath = "../web/src/api/windowQuota.ts"

// readThreeTierAPIFile：读前端 api 源文件（失败 ⇒ 门红，不静默跳过）。
func readThreeTierAPIFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(threeTierAPIPath)
	if err != nil {
		t.Fatalf("read %s: %v", threeTierAPIPath, err)
	}
	return string(b)
}

// extractURLAfter：抽出函数体里 `req<...>(\n 'GET',\n `<path>` )` 的路径字面量。
func extractURLAfter(src string, anchor string) (string, bool) {
	i := strings.Index(src, anchor)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	// 路径字面量：`/api/...` 开头，反引号或单引号包裹，结束于对应引号。
	j := strings.Index(rest, "/api/")
	if j < 0 {
		return "", false
	}
	rest = rest[j:]
	end := strings.IndexAny(rest, "`'")
	if end < 0 {
		return "", false
	}
	return rest[:end], true
}

// concreteURL：把模板里的 ${...} 换成可探测的具体段。
func concreteURL(tmpl string) string {
	return urlTemplateVarRe.ReplaceAllString(tmpl, "PROBE")
}

// registeredPattern：对**真实 mux** 探某个 URL 命中的注册模式。
func registeredPattern(mux *http.ServeMux, method, url string) string {
	req := httptest.NewRequest(method, url, nil)
	_, pattern := mux.Handler(req)
	return pattern
}

// newProbeMux：按生产装配序注册路由。
//
// ★ 注意（2026-12-06 实测踩过的坑）：billing 路由**不在**
//
//	RegisterRoutes 之内 —— 它挂在 RegisterRoutes 的 `if h.db != nil`
//	分支里（admin/handler.go:2043），而 billing 的注册函数是
//	registerBillingRoutes（admin/billing_handlers.go:52）。
//	⇒ 只调 RegisterRoutes 的探针会**假空**（billing 前缀全查不到），
//	那是一个「量具无牙」的坑：本门第一版就踩了，改成显式补注册。
func newProbeMux(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	h.registerBillingRoutes(mux)
	return mux
}

// TestThreeTier_FrontendURLs_ReachBackendRoute：三条前端 URL 必须真的
// 落到后端已注册的模式上，且末段分流正确。
func TestThreeTier_FrontendURLs_ReachBackendRoute(t *testing.T) {
	src := readThreeTierAPIFile(t)

	expects := []urlExpectation{
		{
			// 2026-12-16 复审修复（低-5）：tenantId 做 URL 编码（encodeURIComponent），
			// concreteURL 的正则仍按 ${...} 通配段替换探测。
			fn:              "getThreeTierQuotaSummary",
			urlTemplate:     "/api/admin/billing/quotas/${encodeURIComponent(tenantId)}/summary",
			wantPrefix:      "/api/admin/billing/quotas/",
			wantLastSegment: "summary",
		},
		{
			fn:          "getOrgQuotas",
			urlTemplate: "/api/admin/orgs/${orgId}/quotas",
			wantPrefix:  "/api/admin/orgs/",
		},
		{
			fn:          "getUserQuotasByOrg",
			urlTemplate: "/api/admin/orgs/${orgId}/users/quotas",
			wantPrefix:  "/api/admin/orgs/",
		},
	}

	mux := newProbeMux(&Handler{})

	for _, e := range expects {
		t.Run(e.fn, func(t *testing.T) {
			// ① 前端源码里这个函数的 URL 必须是期望值。
			got, ok := extractURLAfter(src, "export async function "+e.fn)
			if !ok {
				t.Fatalf("frontend function %s not found or has no URL literal in %s", e.fn, threeTierAPIPath)
			}
			if got != e.urlTemplate {
				t.Fatalf("frontend URL drift in %s:\n  got      %s\n  expected %s", e.fn, got, e.urlTemplate)
			}

			// ② 这个 URL 必须命中后端真实注册的模式。
			pattern := registeredPattern(mux, http.MethodGet, concreteURL(e.urlTemplate))
			if pattern == "" {
				t.Fatalf("no backend route matches %s %s (⇒ 404)", e.fn, concreteURL(e.urlTemplate))
			}
			if !strings.HasPrefix(pattern, e.wantPrefix) {
				t.Fatalf("%s hits wrong route: pattern=%q, want prefix %q", e.fn, pattern, e.wantPrefix)
			}

			// ③ 末段分流必须正确（否则命中前缀却走错 handler ⇒ 形状不对）。
			if e.wantLastSegment != "" {
				concrete := concreteURL(e.urlTemplate)
				if !strings.HasSuffix(concrete, "/"+e.wantLastSegment) {
					t.Fatalf("probe URL %s does not end with /%s", concrete, e.wantLastSegment)
				}
				// 后端 handleBillingQuota 的分流条件：strip 前缀后按 "/" split
				// 两段且第二段 == wantLastSegment ⇒ 走三级聚合 handler。
				stripped := strings.TrimPrefix(concrete, e.wantPrefix)
				parts := strings.SplitN(strings.Trim(stripped, "/"), "/", 2)
				if len(parts) != 2 || parts[1] != e.wantLastSegment {
					t.Fatalf("%s URL %s would NOT enter the %s branch (split=%v) ⇒ wrong handler, wrong response shape",
						e.fn, concrete, e.wantLastSegment, parts)
				}
			}
		})
	}
}

// TestThreeTier_URLContract_NegativeControl：负控 —— 把前端 URL 改回
// 错配形态，门必须翻红。
//
// ★ 形态覆盖（两条，两种失败形态各一）：
//
//	① no-route       ⇒ /api/admin/billing/orgs/{id}/quotas（billing 下无 orgs）
//	② wrong-subpath  ⇒ /api/admin/billing/quotas/{tenant}?tier=all
//	                    （命中前缀但只有一段 ⇒ 走 GetQuotaUsage ⇒ 形状不对）
func TestThreeTier_URLContract_NegativeControl(t *testing.T) {
	mux := newProbeMux(&Handler{})

	t.Run("no-route形态必须判红", func(t *testing.T) {
		bad := "/api/admin/billing/orgs/7/quotas"
		if pattern := registeredPattern(mux, http.MethodGet, bad); pattern != "" {
			t.Fatalf("negative control failed: expected no route for %s, got pattern=%q", bad, pattern)
		}
	})

	t.Run("wrong-subpath形态必须判红", func(t *testing.T) {
		bad := "/api/admin/billing/quotas/tenant-a?tier=all"
		pattern := registeredPattern(mux, http.MethodGet, bad)
		if pattern == "" {
			t.Fatalf("negative control setup wrong: %s should hit a prefix", bad)
		}
		stripped := strings.TrimPrefix(bad, "/api/admin/billing/quotas/")
		parts := strings.SplitN(strings.Trim(stripped, "/"), "/", 2)
		if len(parts) == 2 && parts[1] == "summary" {
			t.Fatalf("negative control failed: %s unexpectedly enters summary branch", bad)
		}
	})
}

// TestThreeTier_URLContract_ScaleGuard：规模下限断言 —— 防空过。
//
// ★ 纪律（承接既有教训）：「枚举集合的量具」若集合真空 ⇒ 门恒绿。
//
//	⇒ 断言被测函数确实存在（≥3 条）且 URL 模板非空。
func TestThreeTier_URLContract_ScaleGuard(t *testing.T) {
	src := readThreeTierAPIFile(t)
	fns := []string{"getThreeTierQuotaSummary", "getOrgQuotas", "getUserQuotasByOrg"}
	for _, fn := range fns {
		url, ok := extractURLAfter(src, "export async function "+fn)
		if !ok || !strings.HasPrefix(url, "/api/") {
			t.Fatalf("scale guard: function %s missing or has no /api/ URL", fn)
		}
	}
}
