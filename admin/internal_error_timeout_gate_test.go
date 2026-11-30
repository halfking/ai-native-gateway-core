package admin

// internal_error_timeout_gate_test.go — W-4 收口的**端点侧**判据。
//
// ★ 与 internal/httperr/httperr_test.go 的分工：
//   - httperr 包本门测**分类器本身**（哨兵穿透、取消优先、文本不兜底）；
//   - 本门测**三个 helper 的接线**（admin 的三形态 + licensing + fault 的
//     echo 形态）：分类正确 ＋ **响应形状未被破坏** ＋
//     **故意 500 的业务路径未被误改**。
//
// ★ 三类判据逐条对应：
//   ① 分类正确：取消⇒499 / 超时⇒503 / 业务错误⇒500；
//   ② 响应形状未破坏：嵌套 JSON / 扁平 JSON / text/plain 三种形状**逐字
//     不变**，只换状态码（形状是端点契约）；
//   ③ 故意 500 的业务路径未被误改：业务错误的 err 链上没有 ctx 哨兵
//     ⇒ 恒落 500（**不是**因为 op名字被白名单保护，而是因为 err 的来源）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ① 分类正确 ＋ ② 响应形状未破坏（admin 的三种 helper 形态）。
func TestWriteInternalErr_TimeoutClassificationAndShapePreserved(t *testing.T) {
	t.Run("writeInternalErr：取消 ⇒ 499（形状仍是嵌套 JSON）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "query failed", context.Canceled)
		if rec.Code != 499 {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
		body := decodeJSONBody(t, rec.Body.String())
		detail, ok := body["error"].(map[string]any)
		if !ok {
			t.Fatalf("响应形状必须是嵌套 {\"error\":{\"detail\":…}}，实际 %s", rec.Body.String())
		}
		if detail["detail"] != "query failed" {
			t.Fatalf("detail = %v, want \"query failed\"", detail["detail"])
		}
	})
	t.Run("writeInternalErr：超时 ⇒ 503（形状不变）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "query failed", context.DeadlineExceeded)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		body := decodeJSONBody(t, rec.Body.String())
		detail, ok := body["error"].(map[string]any)
		if !ok {
			t.Fatalf("503 的响应形状必须与 500 一致，实际 %s", rec.Body.String())
		}
		if detail["detail"] != "query failed" {
			t.Fatalf("detail = %v, want \"query failed\"", detail["detail"])
		}
	})
	t.Run("writeInternalErr：包装后的超时 ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "query failed", fmt.Errorf("rows: %w", context.DeadlineExceeded))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("包装后的超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("writeInternalErr：业务错误 ⇒ 500（故意 500 的业务路径不变）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "trigger failed", errors.New("probe worker not configured"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		body := decodeJSONBody(t, rec.Body.String())
		detail, ok := body["error"].(map[string]any)
		if !ok {
			t.Fatalf("响应形状必须是嵌套 JSON，实际 %s", rec.Body.String())
		}
		if detail["detail"] != "trigger failed" {
			t.Fatalf("detail = %v, want \"trigger failed\"", detail["detail"])
		}
	})
	t.Run("writeInternalErr：500 响应体不回显 err（既有不变量）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "query failed", errors.New("conn reset to host=pg17 password=secret"))
		if strings.Contains(rec.Body.String(), "password=secret") {
			t.Fatalf("响应体回显了 err：%s", rec.Body.String())
		}
	})
	t.Run("writeInternalErr：503 响应体同样不回显 err", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "query failed", fmt.Errorf("boom: %w", context.DeadlineExceeded))
		if strings.Contains(rec.Body.String(), "boom") {
			t.Fatalf("503 响应体回显了 err：%s", rec.Body.String())
		}
	})

	// ★ writeInternalErrStr：扁平 {"error": op} 形状是端点契约。
	t.Run("writeInternalErrStr：超时 ⇒ 503 且仍是扁平 JSON", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErrStr(rec, "query failed", context.DeadlineExceeded)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		body := decodeJSONBody(t, rec.Body.String())
		if _, nested := body["error"].(map[string]any); nested {
			t.Fatalf("writeInternalErrStr 必须是扁平形状，实际 %s", rec.Body.String())
		}
		if body["error"] != "query failed" {
			t.Fatalf("error = %v, want \"query failed\"", body["error"])
		}
	})
	t.Run("writeInternalErrStr：业务错误 ⇒ 500 且形状不变", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalErrStr(rec, "create failed", errors.New("constraint violated"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		body := decodeJSONBody(t, rec.Body.String())
		if _, nested := body["error"].(map[string]any); nested {
			t.Fatalf("writeInternalErrStr 必须是扁平形状，实际 %s", rec.Body.String())
		}
	})

	// ★ writeInternalTextErr：text/plain 形状是端点契约。
	t.Run("writeInternalTextErr：超时 ⇒ 503 且仍是 text/plain", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalTextErr(rec, "query failed", context.DeadlineExceeded)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("Content-Type = %q, want text/plain", ct)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "query failed" {
			t.Fatalf("body = %q, want \"query failed\"", got)
		}
	})
	t.Run("writeInternalTextErr：取消 ⇒ 499 且形状不变", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalTextErr(rec, "query failed", context.Canceled)
		if rec.Code != 499 {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("Content-Type = %q, want text/plain", ct)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "query failed" {
			t.Fatalf("body = %q, want \"query failed\"", got)
		}
	})
	t.Run("writeInternalTextErr：业务错误 ⇒ 500 且形状不变", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalTextErr(rec, "create failed", errors.New("constraint violated"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("Content-Type = %q, want text/plain", ct)
		}
	})
}

// ★ ③ **故意 500 的业务路径未被误改** —— 端点级实证。
//
// ★ 这组用例直接打**真实的业务端点**（不是直接调 helper）⇒ 证明
//   「业务失败仍落 500」这条产品语义在真实路径上没被改。
//
// ★ 选点依据（实测枚举）：admin/auto_route.go 的 handleRefresh 是
//   「注入式刷新器」形态（SetIndexRefresher）⇒ **离线可打、零真库依赖**，
//   且它的 op 是 "internal error (see server logs)"（= admin 包最常见的
//   泛用 op，97 处调用点用同一个）。
//   W-4 提示词点名的「触发探测失败」「创建任务失败」那两个端点
//   （admin/probe_history.go:267 / admin/provider_diagnose.go:342）
//   **不可离线打**（前者 modelProbe 为 nil 时走的是**既有** 503 分支、
//   后者要真库 insertBackgroundTask）⇒ 不能拿它们当离线判据。
func TestBusinessFailurePaths_StillReturn500(t *testing.T) {
	t.Run("刷新执行失败（业务失败）⇒ 仍 500，且响应形状不变", func(t *testing.T) {
		stub := &bizFailRefresher{err: errors.New("rollup credential_model_index: connection refused")}
		h := &AutoRouteHandlers{}
		h.SetIndexRefresher(stub)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/auto-route/refresh", nil)
		h.handleRefresh(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务失败应仍为 500，实际 %d %s", rec.Code, rec.Body.String())
		}
		body := decodeJSONBody(t, rec.Body.String())
		detail, ok := body["error"].(map[string]any)
		if !ok {
			t.Fatalf("响应形状必须是嵌套 JSON，实际 %s", rec.Body.String())
		}
		if detail["detail"] != "internal error (see server logs)" {
			t.Fatalf("detail = %v, want \"internal error (see server logs)\"", detail["detail"])
		}
	})
	t.Run("刷新执行失败且 err 文本含 timeout ⇒ 仍 500（不按文本兜底）", func(t *testing.T) {
		// ★ 这条是「文本兜底误伤」的端点级对照：业务错误文本里含
		//   "timeout" 字样 ⇒ 若分类退化成文本匹配，它会被误判成 503
		//   ⇒ 业务500 的语义就被改了。⇒ 必须仍落 500。
		stub := &bizFailRefresher{err: errors.New("upstream refresh timeout after 30s")}
		h := &AutoRouteHandlers{}
		h.SetIndexRefresher(stub)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/auto-route/refresh", nil)
		h.handleRefresh(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("文本像超时的业务失败应仍为 500，实际 %d %s", rec.Code, rec.Body.String())
		}
	})
}

// bizFailRefresher 是「刷新执行失败」的注入式替身（离线可跑）。
//
// ★ 形态与生产装配的 *bg.AutoIndexRefresher 一致：同时实现
//   RefreshOnce 与 RefreshOnceStatus（后者是 admin/auto_route.go 的
//   statusRefresher 接口）。
type bizFailRefresher struct {
	err error
}

func (s *bizFailRefresher) RefreshOnce(context.Context) error { return s.err }

func (s *bizFailRefresher) RefreshOnceStatus(context.Context) (bool, error) {
	return false, s.err
}

// decodeJSONBody 解析 JSON 响应体（失败即测试失败）。
func decodeJSONBody(t *testing.T, s string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("响应体不是合法 JSON：%s（%v）", s, err)
	}
	return out
}
