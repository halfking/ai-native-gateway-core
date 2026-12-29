// supplier_credential_nil_db_gaps_test.go — 供应商凭据管理中**落库前**
// 可离线验收、但当前**零覆盖**的高价值行为。
//
// ★ 定位说明 ★：
//
// 　本文件补的是「**不用连库**就能测、但目前没人测」的那些行为 ——
// 　它们恰好是**守卫型**行为（入参白名单、状态机终态、掩码不变量）：
// 　删掉任一条，错误会**静默地**走到落库层才暴露。
//
// ★ 覆盖的行为（均为 2026-12-30 实测确认当前零覆盖）★：
//
//	① `isCredentialStatus` 状态白名单（admin/credential_status.go:27）
//	② `updateCredentialLifecycle` 的 lifecycle_status 白名单
//	   （admin/provider_cred_lifecycle.go:105）
//	③ `addCredentialKey` 的入参校验（admin/credential_keys.go:159/164）
//	④ `resetCredentialKey` 的 status 白名单（admin/credential_keys.go:303）
//	⑤ `deriveStatusFromRate` 热力图状态契约（admin/credential_monitor_heatmap.go:580）
//	⑥ `handleBatchTestCredentials` 的批量上限（admin/credential_state_handlers.go:103-110）
//	⑦ `refreshCredentialModels` 的方法守卫（admin/credential_models.go:211-214）
//
// ★ 为什么单独成文件而不是并进既有文件 ★：
//
// 　本文件是**给「未来读者」的索引** —— 每条测试的注释都写明
// 　「这个行为原本没人测、为什么重要、删掉它会怎样」。
package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestSupplierCredentialStatusAllowList 钉住 `isCredentialStatus` 的白名单。
//
// ★ 为什么重要 ★：这个白名单是 PATCH 凭据 `status` 字段的**唯一**闸门
// 　（admin/provider_credential.go:538）⇒ 白名单放宽 = 运维能让凭据进入
// 　**产品不认识的终态** ⇒ 那些终态在别处（限流/熔断/路由）不被识别
// 　⇒ 凭据既不被路由、也不被清理（僵尸凭据）。
//
// ★ 边界 ★：`deleted` **在**白名单里（软删除走 status）⇒
// 　「PATCH status=deleted」是合法的（与 DELETE 端点语义重叠，但那是
// 　既有的产品决定，本测试只钉白名单事实）。
func TestSupplierCredentialStatusAllowList(t *testing.T) {
	want := []string{
		"active", "cooling", "degraded", "quarantine",
		"quota_expired", "disabled", "deleted",
	}

	// ① 集合**恰好**等于 want（不多不少）。
	//
	// ★ 为什么断言「精确集合」而不是「逐个值」★：
	//
	//　逐个值断言（"active" allowed / "bogus" rejected）**挡不住白名单被放宽**
	//　—— 加进一个**我没列举**的新状态（如 "bogus_state"）时，逐个值断言
	//　全绿 ⇒ **假绿**（2026-12-30 变异臂 M3 实测踩到）。
	//　⇒ 本测试断言「集合**恰好**等于这 7 个」⇒ 任何增删都当场红。
	got := make([]string, 0, len(credentialStatuses))
	for s := range credentialStatuses {
		got = append(got, s)
	}
	sort.Strings(got)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if len(got) != len(wantSorted) {
		t.Fatalf("白名单大小 = %d（%v），want %d（%v）", len(got), got, len(wantSorted), wantSorted)
	}
	for i := range wantSorted {
		if got[i] != wantSorted[i] {
			t.Fatalf("白名单[%d] = %q, want %q（完整集合：%v）", i, got[i], wantSorted[i], got)
		}
	}

	// ② 每个允许值都必须被认。
	for _, s := range want {
		if !isCredentialStatus(s) {
			t.Fatalf("isCredentialStatus(%q) = false，want true", s)
		}
	}

	// ③ 任何**不在**集合里的值都必须被拒（一般性质，不是逐个列举）。
	for _, s := range []string{
		"", "ACTIVE", "Active", " unknown", "unknown", "expired",
		"banned", "active ", " active", "actived", "bogus_state",
		"deleted_at", "quota expired", "none", "null", "0",
	} {
		if isCredentialStatus(s) {
			t.Fatalf("isCredentialStatus(%q) = true，want false（白名单被放宽？）", s)
		}
	}
}

// TestSupplierCredentialLifecycleStatusAllowList 钉住 lifecycle 端点的
// 状态白名单（`isCredentialLifecycleStatus`）。
//
// ★ 为什么重要 ★：lifecycle_status 是**另一条轴**
// 　（`domains/credential` 与 `providerprofile` 按 `lifecycle_status='active'`
// 　过滤凭据）⇒ 白名单放宽 = 凭据能进入「路由看不见但仍在表里」的状态。
func TestSupplierCredentialLifecycleStatusAllowList(t *testing.T) {
	// 先确认本仓实际允许哪些值（从实现读，不猜）。
	valid := []string{"active", "retired"}
	for _, s := range valid {
		if !isCredentialLifecycleStatus(s) {
			t.Fatalf("isCredentialLifecycleStatus(%q) = false，want true", s)
		}
	}
	for _, s := range []string{"", "bogus", "ACTIVE", " deleted", "deleted"} {
		if isCredentialLifecycleStatus(s) {
			t.Fatalf("isCredentialLifecycleStatus(%q) = true，want false", s)
		}
	}
}

// TestSupplierCredentialLifecycleRejectsInvalidStatusBeforeDB 钉住
// lifecycle 端点**先校验后落库**的契约（nil DB 下仍是 400，不是 5xx）。
func TestSupplierCredentialLifecycleRejectsInvalidStatusBeforeDB(t *testing.T) {
	h := &Handler{}

	for _, body := range []string{
		`{"lifecycle_status":"bogus"}`,
		`{"lifecycle_status":""}`,
		`{"lifecycle_status":"ACTIVE"}`,
		`{not-json`,
	} {
		t.Run(body, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch,
				"/api/providers/587/credentials/17/lifecycle", bytes.NewBufferString(body))
			rr := httptest.NewRecorder()

			h.updateCredentialLifecycle(rr, req, 587, 17)

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}

// TestSupplierCredentialExtraKeyRejectsInvalidInputBeforeDB 钉住
// **多密钥子表**（extra key）的入参校验 —— 这条路径此前**零覆盖**。
//
// ★ 为什么重要 ★：`credential_keys` 是「一把凭据挂 N 个上游 key」的机制
// 　（domains/credential/keyrotator.go 做 round-robin）⇒ 它是**额度放大**
// 　的关键路径 ⇒ 入参校验缺失 ⇒ 空 key 落库 ⇒ 轮转器拿到空 key ⇒
// 　上游 401 ⇒ 熔断误判 ⇒ 整条凭据被隔离。
func TestSupplierCredentialExtraKeyRejectsInvalidInputBeforeDB(t *testing.T) {
	h := &Handler{}

	t.Run("malformed body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost,
			"/api/providers/587/credentials/17/keys", bytes.NewBufferString("{not-json"))
		rr := httptest.NewRecorder()
		h.addCredentialKey(rr, req, 587, 17)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("missing api_key", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost,
			"/api/providers/587/credentials/17/keys", bytes.NewBufferString(`{"label":"x"}`))
		rr := httptest.NewRecorder()
		h.addCredentialKey(rr, req, 587, 17)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
		}
	})
}

// TestSupplierCredentialExtraKeyResetRejectsInvalidStatusBeforeDB 钉住
// extra key 状态重置端点的 status 白名单。
//
// ★ 为什么重要 ★：这是把一把「invalid」（终态）extra key 放回「active」
// 　的**唯一**入口 ⇒ 白名单放宽 = 终态 key 被复活 ⇒ 轮转器再次选中它
// 　⇒ 反复失败 ⇒ 额度放大变成额度浪费。
func TestSupplierCredentialExtraKeyResetRejectsInvalidStatusBeforeDB(t *testing.T) {
	h := &Handler{}

	for _, body := range []string{
		`{"status":"bogus"}`,
		`{"status":"deleted"}`,
		`{"status":"ACTIVE"}`,
	} {
		t.Run(body, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch,
				"/api/providers/587/credentials/17/keys/1", bytes.NewBufferString(body))
			rr := httptest.NewRecorder()

			h.resetCredentialKey(rr, req, 587, 17, 1)

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
			if !strings.Contains(rr.Body.String(), "status must be") {
				t.Fatalf("400 应说明 status 取值约束，got: %s", rr.Body.String())
			}
		})
	}
}

// TestSupplierCredentialHeatmapStatusContract 钉住热力图的**状态色契约**。
//
// ★ 为什么重要 ★：`deriveStatusFromRate` 是凭据健康热力图上
// 　「绿/黄/红」三种颜色的**唯一**来源 ⇒ 阈值错了 ⇒ 运维看到的健康度
// 　与实际不符 ⇒ **红色凭据被当绿色**（漏处理）比反过来更危险。
//
// ★ 边界（实测）★：`totalRequests == 0` ⇒ "no_data"（**先判**，即使
// 　successRate 传 1.0 也返回 no_data）⇒ 本测试钉住这个优先级。
func TestSupplierCredentialHeatmapStatusContract(t *testing.T) {
	cases := []struct {
		name         string
		successRate  float64
		totalRequest int
		want         string
	}{
		{"no data wins over high rate", 1.0, 0, "no_data"},
		{"no data wins over zero rate", 0.0, 0, "no_data"},
		{"perfect rate ready", 1.0, 100, "ready"},
		{"exactly 0.9 ready", 0.9, 100, "ready"},
		{"just below 0.9 degraded", 0.8999, 100, "degraded"},
		{"exactly 0.5 degraded", 0.5, 100, "degraded"},
		{"just below 0.5 unreachable", 0.4999, 100, "unreachable"},
		{"zero rate unreachable", 0.0, 100, "unreachable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := deriveStatusFromRate(c.successRate, c.totalRequest); got != c.want {
				t.Fatalf("deriveStatusFromRate(%v, %d) = %q, want %q",
					c.successRate, c.totalRequest, got, c.want)
			}
		})
	}
}

// TestSupplierCredentialBatchTestRejectsOversizedInputBeforeDB 钉住
// 批量凭据测试端点的**批量上限**（100 条）。
//
// ★ 为什么重要 ★：该端点会对每个凭据发起探测 ⇒ 无上限 = 一个请求就能
// 　让网关对**所有**凭据并发打上游 ⇒ 既是成本问题，也是**放大攻击面**。
//
// ★ 为什么用「远大于上限」而不是「上限+1」★：
//
// 　只测 101 条时，若上限被**放大**（100 ⇒ 1000），101 条**仍然合法**
// 　⇒ 测试照样绿 ⇒ **假绿**（2026-12-30 变异臂 M5 实测踩到）。
// 　⇒ 本测试用 **1000** 条（远超任何合理上限）⇒ 上限只要被放大到 ≥1000
// 　就必然被抓住。
// 　★ 同时测「恰好上限（100）」不被**误拒** ⇒ 保证上限不是被收紧成 0 ★。
func TestSupplierCredentialBatchTestRejectsOversizedInputBeforeDB(t *testing.T) {
	h := &Handler{}

	t.Run("empty ids", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost,
			"/api/admin/credentials/batch-test",
			bytes.NewBufferString(`{"credential_ids":[]}`))
		rr := httptest.NewRecorder()
		h.handleBatchTestCredentials(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	// batchTestBody 造一个含 n 个 credential_ids 的请求体。
	// 端点要求 []int ⇒ 元素不带引号；否则 JSON 解码直接 400（语义错误而非边界用例）。
	batchTestBody := func(n int) string {
		ids := make([]string, 0, n)
		for i := 0; i < n; i++ {
			ids = append(ids, strconv.Itoa(i+1)) // ← int 不带引号
		}
		return `{"credential_ids":[` + strings.Join(ids, ",") + `]}`
	}

	t.Run("far over the limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost,
			"/api/admin/credentials/batch-test", bytes.NewBufferString(batchTestBody(1000)))
		rr := httptest.NewRecorder()
		h.handleBatchTestCredentials(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for 1000 ids, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("exactly at the limit is not rejected by the size guard", func(t *testing.T) {
		// 恰好 100 条 ⇒ **不该**被「too many」拒。
		// （它会走到 probeV2 == nil 分支 ⇒ 503，那说明**通过了**上限闸。）
		req := httptest.NewRequest(http.MethodPost,
			"/api/admin/credentials/batch-test", bytes.NewBufferString(batchTestBody(100)))
		rr := httptest.NewRecorder()
		h.handleBatchTestCredentials(rr, req)
		if rr.Code == http.StatusBadRequest {
			t.Fatalf("恰好 100 条不应被上限闸拒（400）: %s", rr.Body.String())
		}
	})
}

// TestSupplierCredentialRefreshModelsRejectsWrongMethodBeforeDB 钉住
// 凭据模型刷新端点的方法守卫。
//
// ★ 为什么重要 ★：该端点成功时会**改写**凭据↔模型绑定 ⇒ 误触发
// 　（PUT/DELETE）可能把绑定清空 ⇒ 凭据变成「有 key 但无模型」⇒
// 　路由候选为 0 ⇒ 凭据静默失效。
func TestSupplierCredentialRefreshModelsRejectsWrongMethodBeforeDB(t *testing.T) {
	h := &Handler{}

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method,
				"/api/providers/587/credentials/17/refresh-models", nil)
			rr := httptest.NewRecorder()

			h.refreshCredentialModels(rr, req, 587, 17)

			if rr.Code != http.StatusMethodNotAllowed {
				t.Fatalf("expected 405, got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}
