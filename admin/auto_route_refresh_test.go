package admin

// handleRefresh 的「跳过诚实语义」门（2026-10-05 P2，R44 移交 §R44/移交.2）。
//
// 4315a598c 给 AutoIndexRefresher 加了 singleflight 互斥后，「跳过」成了一种
// 正常返回（旧形态返回 nil error）。handleRefresh 旧代码只看 error，对跳过
// 照样回 {"refreshed": true} 假成功 —— 运维点了刷新、看到成功，以为新配置
// 已生效，实际这次触发没有执行。本文件守：skipped 必须如实上报
// {"refreshed": false, "skipped": true}；执行路径的响应保持不变。
//
// 全部离线可跑：注入 stub，不触真库（handleRefresh 本身不读 db）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// statusStub 与生产装配的 *bg.AutoIndexRefresher 形态一致：同时实现
// RefreshOnce（SetIndexRefresher 参数接口要求的）与 RefreshOnceStatus。
type statusStub struct {
	skipped     bool
	err         error
	onceCalls   int
	statusCalls int
}

func (s *statusStub) RefreshOnce(context.Context) error {
	s.onceCalls++
	return s.err
}

func (s *statusStub) RefreshOnceStatus(context.Context) (bool, error) {
	s.statusCalls++
	return s.skipped, s.err
}

// plainStub 是旧形态 stub（只有 RefreshOnce）—— 用于验证回退路径不回归。
type plainStub struct {
	calls int
}

func (p *plainStub) RefreshOnce(context.Context) error {
	p.calls++
	return nil
}

func postRefresh(h *AutoRouteHandlers) (*httptest.ResponseRecorder, map[string]interface{}) {
	req := httptest.NewRequest(http.MethodPost, "/api/admin/auto-route/refresh", nil)
	rr := httptest.NewRecorder()
	h.handleRefresh(rr, req)
	var out map[string]interface{}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr, out
}

// 缺陷 1 的 admin 面：跳过必须返回 {"refreshed": false, "skipped": true}，
// 而不是 {"refreshed": true} 假成功。
func TestHandleRefreshReportsSkippedHonestly(t *testing.T) {
	stub := &statusStub{skipped: true}
	h := &AutoRouteHandlers{}
	h.SetIndexRefresher(stub)

	rr, out := postRefresh(h)
	if rr.Code != http.StatusOK {
		t.Fatalf("跳过不是错误，HTTP 状态 = %d, want 200", rr.Code)
	}
	if out["refreshed"] != false {
		t.Fatalf("跳过时 refreshed = %v, want false —— 假成功会误导运维以为新配置已生效", out["refreshed"])
	}
	if out["skipped"] != true {
		t.Fatalf("跳过时必须返回 skipped=true，得到 %v", out["skipped"])
	}
	if stub.statusCalls != 1 || stub.onceCalls != 0 {
		t.Fatalf("statusRefresher 存在时必须走 RefreshOnceStatus（status=%d once=%d）", stub.statusCalls, stub.onceCalls)
	}
}

// 执行路径的响应保持不变：refreshed=true + refreshed_at，且无 skipped 键。
func TestHandleRefreshExecutedResponseUnchanged(t *testing.T) {
	stub := &statusStub{skipped: false}
	h := &AutoRouteHandlers{}
	h.SetIndexRefresher(stub)

	rr, out := postRefresh(h)
	if rr.Code != http.StatusOK {
		t.Fatalf("HTTP 状态 = %d, want 200", rr.Code)
	}
	if out["refreshed"] != true {
		t.Fatalf("执行后 refreshed = %v, want true", out["refreshed"])
	}
	if _, ok := out["refreshed_at"]; !ok {
		t.Fatal("执行后响应缺少 refreshed_at")
	}
	if v, ok := out["skipped"]; ok && v == true {
		t.Fatal("执行后不应携带 skipped=true")
	}
}

// statusRefresher 探测失败（旧形态 stub 只有 RefreshOnce）时走回退路径，
// 行为与修复前一致 —— 不破坏既有装配形态。
func TestHandleRefreshFallsBackToPlainRefresher(t *testing.T) {
	stub := &plainStub{}
	h := &AutoRouteHandlers{}
	h.SetIndexRefresher(stub)

	rr, out := postRefresh(h)
	if rr.Code != http.StatusOK {
		t.Fatalf("HTTP 状态 = %d, want 200", rr.Code)
	}
	if out["refreshed"] != true {
		t.Fatalf("回退路径 refreshed = %v, want true", out["refreshed"])
	}
	if stub.calls != 1 {
		t.Fatalf("回退路径应调用 RefreshOnce 一次，得到 %d", stub.calls)
	}
}

// 错误透传：RefreshOnceStatus 返回**业务错误**时保持 500 内部错误形态。
//
// ★ 2026-11-30 W-4 收口订正：本用例原用 context.DeadlineExceeded 当
//   「错误」的替身，并断言 500。**那正是被 W-4 收掉的缺陷形态**——
//   「读超时被记成服务端内部错误」。
//
// ★ 为什么判定「旧断言钉的是缺陷、不是契约」——**生产链可复现**：
//   bg/auto_index_refresher.go:497 的 rollupCredentialModelIndex 把
//   pgx 的错误用 %w 包一层（"advisory lock: %w"）⇒ :340 的
//   RefreshOnceStatus 再包一层（"rollup credential_model_index: %w"）
//   ⇒ 而 pgx v5 的超时错误链是 errTimeout → Unwrap →
//   context.DeadlineExceeded（vendor/.../pgconn/errors.go:191）
//   ⇒ **生产真跑超时时，到达 writeAutoRouteInternalErr 的 err 链上
//   确实带 context.DeadlineExceeded 哨兵** ⇒ 旧断言要求 500
//   ＝ 要求「生产超时必须被记成内部错误」。
//
// ⇒ 现改为两条断言，两端互为证据：
//   ① **业务错误** ⇒ 仍 500（语义未变，这是本用例原本要守的东西）；
//   ② **ctx 超时哨兵** ⇒ 503（可重试的过载语义，不再伪装成内部错误）。
func TestHandleRefreshPropagatesError(t *testing.T) {
	t.Run("业务错误 ⇒ 仍 500（原有语义未变）", func(t *testing.T) {
		stub := &statusStub{err: errors.New("rollup credential_model_index: connection refused")}
		h := &AutoRouteHandlers{}
		h.SetIndexRefresher(stub)

		rr, _ := postRefresh(h)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("HTTP 状态 = %d, want 500", rr.Code)
		}
	})
	t.Run("读超时哨兵 ⇒ 503（W-4 收口：不再记成内部错误）", func(t *testing.T) {
		stub := &statusStub{err: fmt.Errorf("rollup credential_model_index: %w", context.DeadlineExceeded)}
		h := &AutoRouteHandlers{}
		h.SetIndexRefresher(stub)

		rr, _ := postRefresh(h)
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("HTTP 状态 = %d, want 503（读超时是可重试的过载语义）", rr.Code)
		}
	})
}
