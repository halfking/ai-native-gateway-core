package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ★ 2026-11-30 真机审计轮（手机 4c308e2e）缺陷的判据。
//
// 现象（真机实证，245主机 / llmgo.kxpms.cn）：
//   01:33:59 GET /api/admin/dashboard/v2/board ⇒ 500（duration 4.8s）
//     服务端 log：err="context canceled"
//   01:35:04 GET /api/admin/dashboard/v2/board ⇒ 500（duration 30.0s）
//     服务端 log：err="timeout: context deadline exceeded"
//   根因：客户端切页时 AbortController 取消在途聚合；服务端把「客户端取消」
//   与「聚合超时」都当成内部错误回 500 ⇒ 污染故障面。
//
// 修法：分类（取消⇒499 / 超时⇒503 / 其它⇒500），沿 admin/logs.go:1967 先例。

// ① 判定体：三种分类。
func TestClassifyBoardAggregateError_Kinds(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	deadlineCtx, cancel2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Minute))
	defer cancel2()

	cases := []struct {
		name    string
		reqCtx  context.Context
		err     error
		want    boardAggregateErrorKind
		comment string
	}{
		{"nil err", context.Background(), nil, boardErrInternal, "nil err 归内部（防御）"},
		{"plain error", context.Background(), errors.New("boom"), boardErrInternal, "真内部错误保持 500"},
		{"wrapped canceled", context.Background(), fmt.Errorf("read: %w", context.Canceled), boardErrCanceled, "err链上的 canceled"},
		{"bare canceled", context.Background(), context.Canceled, boardErrCanceled, "err 自身是 canceled"},
		{"ctx canceled only", canceledCtx, errors.New("no rows"), boardErrCanceled, "err 无 sentinel 但请求 ctx 已取消（DB 层常见）"},
		{"deadline", context.Background(), fmt.Errorf("timeout: %w", context.DeadlineExceeded), boardErrDeadline, "聚合超时 ⇒ 503"},
		{"ctx deadline only", deadlineCtx, errors.New("slow"), boardErrInternal, "仅 ctx 超时而 err 无 sentinel ⇒ 不误判（err 才是权威）"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := classifyBoardAggregateError(c.reqCtx, c.err); got != c.want {
				t.Fatalf("分类错：got=%v want=%v（%s）", got, c.want, c.comment)
			}
		})
	}
}

// ② 响应形态：499 / 503 / 500 三种落法。
func TestWriteBoardAggregateError_StatusShapes(t *testing.T) {
	t.Run("canceled ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard/v2/board", nil)
		writeBoardAggregateError(rec, req, "request metrics board failed", context.Canceled)
		if rec.Code != 499 {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("deadline ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard/v2/board", nil)
		writeBoardAggregateError(rec, req, "request metrics board failed", context.DeadlineExceeded)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("聚合超时应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "timed out") {
			t.Fatalf("503 响应体应说明超时：%s", rec.Body.String())
		}
	})
	t.Run("internal ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard/v2/board", nil)
		writeBoardAggregateError(rec, req, "request metrics board failed", errors.New("boom"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("真内部错误应为 500，实际 %d", rec.Code)
		}
		// 内部错误的响应体不得回显 err.Error()（TestNoInternalErrorEchoIn500Responses 纪律）
		if strings.Contains(rec.Body.String(), "boom") {
			t.Fatalf("500 响应体回显了 err：%s", rec.Body.String())
		}
	})
}

// ③ 调用点源码锚：board 面与 drill 面**都要**走分类判定，
//    否则「只修一个调用点」的同族漏网会复现（沿 L168 的教训）。
func TestBoardHandlersUseAggregateErrorClassification(t *testing.T) {
	src, err := os.ReadFile("dashboard_board_v2.go")
	if err != nil {
		t.Fatalf("读源码失败：%v", err)
	}
	text := string(src)
	if !strings.Contains(text, "writeBoardAggregateError(w, r, \"request metrics board failed\", err)") {
		t.Fatalf("board 面没有走分类判定（writeBoardAggregateError 调用点缺失）")
	}
	if !strings.Contains(text, "writeBoardAggregateError(w, r, \"request metrics drill failed\", err)") {
		t.Fatalf("drill 面没有走分类判定（writeBoardAggregateError 调用点缺失）")
	}
	// 反向：这两个面不得再直接 writeInternalErr
	re := regexp.MustCompile(`writeInternalErr\(w, "request metrics (board|drill) failed"`)
	if re.MatchString(text) {
		t.Fatalf("仍有直接 writeInternalErr 的板面错误路径（应统一走分类判定）")
	}
}

// ④ 499 先例对齐：仓内既有先例在 admin/logs.go，
//    新代码的语义不得与之冲突（两处都回 499）。
func TestBoard499PrecedentMatchesLogsHandler(t *testing.T) {
	src, err := os.ReadFile("logs.go")
	if err != nil {
		t.Fatalf("读 logs.go 失败：%v", err)
	}
	if !strings.Contains(string(src), "w.WriteHeader(499)") {
		t.Fatalf("499 先例缺失（logs.go）")
	}
	if !regexp.MustCompile(`(?s)r\.Context\(\)\.Err\(\) == context\.Canceled.{0,200}WriteHeader\(499\)`).MatchString(string(src)) {
		t.Fatalf("logs.go 的 499 先例形态变了（取消判定与 499 不再相邻）")
	}
}
