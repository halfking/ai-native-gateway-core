// Command gateway — L1 守卫（2026-11-23，211 配置优化遗留 L1）
//
// 背景：211 的 maintain 服务跑在 127.0.0.1:8082（nginx 边缘已在代理
// /maintain-api/*），但**网关自身**没有设 MAINTAIN_SERVICE_URL ⇒
//
//	· 直连网关端口（8781/8783）的 /maintain-api/* 恒 503
//	  （code=maintain.not_configured）；
//	· 启动日志恒有一条 WARN「maintain proxy disabled」。
//
// 而 legacy 那 17 个 /api/* 前缀在 maintain 侧**全是 404**（它的路由挂在
// /maintain-api/* 下），鉴权模型也不同（maintain 认自己的会话，不认网关的
// admin key ⇒ 401）。
//
// ⇒ 接线的口径：**maintain 能服务就由 maintain 服务，不能服务网关自己顶上**
//
//	（尽力迁移，不是开关式切换）。
package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ── 门 1：上游 404 ⇒ 回落到网关自己的 in-process handler ──────────────
//
// ★ 这条是本轮最关键的守卫：如果没有回落，仅仅是「设了 MAINTAIN_SERVICE_URL」
//
//	就会把 /api/admin/licenses、/api/downloads/catalog … 一批现在能用的端点
//	变成 404。
func TestMaintainCompatFallsBackToInProcessOn404(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("legacy"))
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/downloads/catalog", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if !legacyCalled {
		t.Fatal("上游 404 时没有回落到 in-process handler：legacy 端点会被打成 404")
	}
	if response.Code != http.StatusTeapot {
		t.Errorf("status = %d，期望 %d（回落后的响应）", response.Code, http.StatusTeapot)
	}
	if body := response.Body.String(); body != "legacy" {
		t.Errorf("body = %q，期望 %q", body, "legacy")
	}
	// 回落后不应再带 Deprecation 标（响应不是 maintain 给的）。
	if got := response.Header().Get("Deprecation"); got != "" {
		t.Errorf("回落响应带上了 Deprecation=%q：它不是 maintain 服务的", got)
	}
}

// ── 门 2：上游 401/403 ⇒ 同样回落（鉴权模型不同，不是「端点不存在」）───
func TestMaintainCompatFallsBackOnAuthRejection(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
		}))
		t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
		legacyCalled := false
		handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			legacyCalled = true
			w.WriteHeader(http.StatusTeapot)
		}))

		request := httptest.NewRequest(http.MethodGet, "/api/admin/licenses", nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		upstream.Close()

		if !legacyCalled {
			t.Errorf("上游 %d 时没有回落：legacy 端点会被网关的 admin key 打成 401", code)
		}
		if response.Code != http.StatusTeapot {
			t.Errorf("上游 %d：status = %d，期望 %d", code, response.Code, http.StatusTeapot)
		}
	}
}

// ── 门 3：上游 2xx ⇒ 采用 maintain 的响应（这才是「迁移」）────────────
func TestMaintainCompatAdoptsSuccessfulUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 路径改写：legacy /api/X → maintain /maintain-api/X
		if r.URL.Path != "/maintain-api/downloads/catalog" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("maintain"))
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/downloads/catalog", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if legacyCalled {
		t.Error("上游 2xx 时却回落了：迁移没有生效")
	}
	if response.Code != http.StatusOK {
		t.Errorf("status = %d，期望 200", response.Code)
	}
	if body := response.Body.String(); body != "maintain" {
		t.Errorf("body = %q，期望 %q", body, "maintain")
	}
	if got := response.Header().Get("Deprecation"); got != "true" {
		t.Errorf("Deprecation = %q，期望 true（legacy 路径由 maintain 服务时要带弃用标）", got)
	}
}

// ── 门 4：上游 5xx ⇒ 统一 503 信封，**不回落** ────────────────────────
//
// 既有契约：上游故障时运维看到的必须是「维护面挂了」，而不是
// 「端点偶尔正常」（静默回落旧实现）。这条门防止有人把回落范围扩大到 5xx。
func TestMaintainCompatDoesNotFallBackOnUpstreamFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/downloads/catalog", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if legacyCalled {
		t.Error("上游 5xx 时回落了：运维会看到「端点偶尔正常」而不是「维护面挂了」")
	}
	if response.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d，期望 503", response.Code)
	}
	if !strings.Contains(response.Body.String(), "maintain.upstream_unavailable") {
		t.Errorf("body 不是统一 503 信封: %s", response.Body.String())
	}
}

// ── 门 5：canonical 路径（/maintain-api/*）不做回落 ───────────────────
//
// /maintain-api/* 是 maintain 的**权威**前缀：它回 404 就意味着「这个
// 端点不存在」，回落到网关的 in-process handler 会掩盖问题（客户端拿到
// 一个网关自造的响应，却以为问的是维护面）。
func TestMaintainCanonicalPathDoesNotFallBack(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodGet, "/maintain-api/menu/ops", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if legacyCalled {
		t.Error("canonical 路径回落了：客户端会拿到网关自造的响应，却以为问的是维护面")
	}
	if response.Code != http.StatusNotFound {
		t.Errorf("status = %d，期望 404", response.Code)
	}
}

// ── 门 6：未配置 MAINTAIN_SERVICE_URL 时行为不变（回落到 legacy）──────
func TestMaintainCompatUnconfiguredStillServesLegacy(t *testing.T) {
	t.Setenv("MAINTAIN_SERVICE_URL", "")
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/downloads/catalog", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if !legacyCalled {
		t.Fatal("未配置 maintain 时 legacy 端点不可达")
	}
	if response.Code != http.StatusTeapot {
		t.Errorf("status = %d，期望 %d", response.Code, http.StatusTeapot)
	}
}

// ── 门 7：上游 405/501 ⇒ 回落（**方法不匹配**也是「上游没服务这个请求」）──
//
// ★ 2026-12-06 211 真机实证（这条门守的就是那个真缺陷）：
//
//	211 设了 MAINTAIN_SERVICE_URL ⇒ /api/admin/releases/* 先走兼容代理。
//	maintain 用 Go 1.22 方法化 ServeMux（"GET /admin/releases/{version}" 等），
//	于是 POST /maintain-api/admin/releases/check 被它当成
//	「路径存在、方法不匹配」⇒ 回 405（Allow: DELETE, GET, HEAD, PUT）。
//	★ 405 此前不在回落名单里 ⇒ 网关直接采用上游的 405 ⇒ 网关自己注册的
//	  POST /api/admin/releases/check（自更新「立即检查」）永远不会被执行。
//	★ 只认 2xx 的旧契约在这里是**错**的：405 的语义是「上游不能服务这个请求」，
//	  与 404 同族 ⇒ 必须回落，否则网关自己的端点被上游遮蔽。
func TestMaintainCompatFallsBackOnMethodNotAllowed(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodPost, "/api/admin/releases/check", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	upstream.Close()

	if !legacyCalled {
		t.Error("上游 405 时没有回落：网关自己的端点被上游的「方法不匹配」遮蔽了")
	}
	if response.Code != http.StatusTeapot {
		t.Errorf("status = %d，期望 %d（回落后的响应）", response.Code, http.StatusTeapot)
	}
}

// ── 门 7b：上游 5xx（含 501）⇒ **不**回落（5xx 已被统一改写成 503）────
//
// ★ 这条门是为了钉住一个**曾经写错**的实现：把 501 加进回落名单时，
//
//	门 7 会判红 —— 因为 ModifyResponse 把所有 5xx 改写成 503 信封，
//	501 **根本到不了**回落判定 ⇒ 写进名单是**不可达代码**。
//
// ★ 口径：5xx 是「上游故障」⇒ 如实报 503，不静默换实现（与 404/405 相反）。
func TestMaintainCompatDoesNotFallBackOnUpstream5xxIncluding501(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodPost, "/api/admin/releases/check", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if legacyCalled {
		t.Error("上游 501 时回落了：上游故障必须如实报 503，不能静默换实现")
	}
	if response.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d，期望 503（5xx 统一信封）", response.Code)
	}
}

// ── 门 8：上游 2xx ⇒ 仍然采用上游（**回落名单不得扩大成「什么都回落」）**─
//
// ★ 门 7 的反向腿：把 405 纳入回落**不等于**把上游的 2xx 也丢掉。
//
//	（「遮蔽型假绿」：只放宽一层不会让门叫——所以反向腿必须单列。）
func TestMaintainCompatStillAdoptsUpstreamOn2xxAfterMethodFallback(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("maintain"))
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	legacyCalled := false
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		legacyCalled = true
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodPost, "/api/admin/releases/check", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if legacyCalled {
		t.Error("上游 2xx 时却回落了：迁移语义被门 7 的放宽带坏")
	}
	if response.Code != http.StatusOK {
		t.Errorf("status = %d，期望 200", response.Code)
	}
}

// ── 门 9：回落时**请求体不丢**（反代会消费 body）───────────────────────
//
// ★ 2026-12-06 审计发现：反代会把 r.Body 读空（httputil.ReverseProxy 转发时
//
//	直接消费原始 body 读者）⇒ 回落时 legacy 拿到的是**空 body**。
//
// ★ 后果（autoupdate 管理面）：211 上 POST /api/admin/releases（建发布版本）、
//
//	POST /api/admin/releases/:version/install（点安装）、…/source-build、
//	…/gray 全都带 JSON body ⇒ 回落后 body 为空 ⇒ 绑定失败（「invalid request」）。
//	⇒ 与门 7 是**同一条链上的第二个遮蔽**：一个遮蔽方法、一个遮蔽载荷。
func TestMaintainCompatFallbackPreservesRequestBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	t.Setenv("MAINTAIN_SERVICE_URL", upstream.URL)
	var gotBody string
	var gotMethod string
	handler := newMaintainCompatHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("读 legacy body 失败: %v", err)
		}
		gotBody = string(raw)
		gotMethod = r.Method
		w.WriteHeader(http.StatusTeapot)
	}))

	payload := `{"version":"2.6.20","build_seq":3430,"channel":"stable","title":"t","image_tag":"i","created_by":"admin"}`
	request := httptest.NewRequest(http.MethodPost, "/api/admin/releases", strings.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if gotMethod != http.MethodPost {
		t.Errorf("legacy 收到的 method = %q，期望 POST", gotMethod)
	}
	if gotBody != payload {
		t.Errorf("回落后 legacy 收到的 body = %q（长度 %d），期望原文（长度 %d）\n"+
			"★ body 被反代消费了 ⇒ 带 body 的管理端点在 211 上会绑定失败",
			gotBody, len(gotBody), len(payload))
	}
}
