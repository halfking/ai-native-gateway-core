package admin

// internal_error_write_path_gate_test.go — W-4 收口轮**自查**补的写路径判据。
//
// ★★ **为什么需要这份判据（★ 本轮抓到的真缺陷）★★：
//
// W-4 第一版把「读超时 ⇒ 503」**一刀切**到三个统一500 收口 helper ⇒
// ★★ 于是**写路径**（INSERT/UPDATE/DELETE/COMMIT 的 ctx 到期）也落 503 ⇒
// ★★ 而 503 在本仓的约定里就是「**可重试**」（★ 见 domains/dispatch/errors.go:42/122
// ★★ 的「503 + Retry-After」表述）⇒ ⇒ ★★ **主动诱导客户端重试一次可能已经
// ★★ 提交的非幂等写** ⇒ ⇒ ★★ ⇒ 重复写 / 状态错乱 ⇒ ⇒ ★★ ⇒
// ★★ **这比「读超时被记成 500」更严重**（★ 后者只是分类不准，
// ★★ 前者会**改坏数据**）⇒ ⇒ ★★ 必须有独立判据钉住。
//
// ★ 本组判据钉三件事：
// ① **写路径超时 ⇒ 500**（不承诺可重试 ⇒客户端不会盲目重试）；
//  ② **写路径取消 ⇒ 499**（与读路径同口径：客户端已断开）；
//  ③ **读路径超时 ⇒ 503**（**未被**写路径判据误伤 ⇒ 两个 helper 语义分离）。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ① 写路径超时 ⇒ 500（不是 503）。
func TestWriteInternalWriteErr_TimeoutStays500(t *testing.T) {
	t.Run("写路径超时 ⇒ 500（不落 503，不诱导重试）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErr(rec, "update org failed", context.DeadlineExceeded)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500（不可承诺重试），实际 %d", rec.Code)
		}
		if rec.Code == http.StatusServiceUnavailable {
			t.Fatalf("写路径超时落 503 ⇒ 会诱导客户端重试可能已提交的非幂等写")
		}
	})
	t.Run("写路径：包装后的超时 ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErr(rec, "delete failed", fmt.Errorf("exec: %w", context.DeadlineExceeded))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("包装后的写路径超时应为 500，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：pgx 风格 Unwrap 链 ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErr(rec, "commit failed", &pgxStyleTimeout{inner: context.DeadlineExceeded})
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("pgx 风格链的写路径超时应为 500，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：取消 ⇒ 499（客户端已断开）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErr(rec, "update failed", context.Canceled)
		if rec.Code != 499 {
			t.Fatalf("写路径取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：业务错误 ⇒ 500（语义不变）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErr(rec, "create failed", errors.New("unique violation"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：500 响应体不回显 err（既有不变量）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErr(rec, "update failed", errors.New("dsn=postgres://u:FALSE@h/db"))
		if strings.Contains(rec.Body.String(), "FALSE") {
			t.Fatalf("响应体回显了 err：%s", rec.Body.String())
		}
	})
}

// pgxStyleTimeout 复刻 pgx v5 errTimeout 的 Unwrap 语义（不引 vendor）。
type pgxStyleTimeout struct{ inner error }

func (e *pgxStyleTimeout) Error() string { return "timeout: " + e.inner.Error() }
func (e *pgxStyleTimeout) Unwrap() error { return e.inner }

// ② 写路径的其它两种响应形状（形状是端点契约 ⇒ 只换状态码）。
func TestWriteInternalWriteErr_ShapesPreserved(t *testing.T) {
	t.Run("writeInternalWriteErrStr：扁平 JSON + 超时 ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteErrStr(rec, "Failed to update rule", context.DeadlineExceeded)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500，实际 %d", rec.Code)
		}
		body := decodeJSONBody(t, rec.Body.String())
		if _, nested := body["error"].(map[string]any); nested {
			t.Fatalf("writeInternalWriteErrStr 必须是扁平形状，实际 %s", rec.Body.String())
		}
		if body["error"] != "Failed to update rule" {
			t.Fatalf("error = %v, want \"Failed to update rule\"", body["error"])
		}
	})
	t.Run("writeInternalWriteTextErr：text/plain + 超时 ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeInternalWriteTextErr(rec, "query analysis result failed", context.DeadlineExceeded)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500，实际 %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("Content-Type = %q, want text/plain", ct)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "query analysis result failed" {
			t.Fatalf("body = %q, want \"query analysis result failed\"", got)
		}
	})
}

// ③ 读/写两个 helper 的语义**分离**（读路径超时仍是 503 ⇒ 未被写路径判据误伤）。
func TestReadWriteHelpers_SemanticsSeparated(t *testing.T) {
	t.Run("同一个超时：读路径 ⇒ 503，写路径 ⇒ 500", func(t *testing.T) {
		readRec := httptest.NewRecorder()
		writeInternalErr(readRec, "query failed", context.DeadlineExceeded)
		if readRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读路径超时应为 503，实际 %d", readRec.Code)
		}

		writeRec := httptest.NewRecorder()
		writeInternalWriteErr(writeRec, "update failed", context.DeadlineExceeded)
		if writeRec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500，实际 %d", writeRec.Code)
		}
	})
	t.Run("同一个业务错误：两者都 ⇒ 500", func(t *testing.T) {
		bizErr := errors.New("unique violation")
		readRec := httptest.NewRecorder()
		writeInternalErr(readRec, "create failed", bizErr)
		writeRec := httptest.NewRecorder()
		writeInternalWriteErr(writeRec, "create failed", bizErr)
		if readRec.Code != http.StatusInternalServerError || writeRec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误两条路径都应是 500，实际读=%d 写=%d", readRec.Code, writeRec.Code)
		}
	})
}

// ★ **端点级实证**：★ 一个**真实写端点**在写失败时仍落 500。
//
// ★ 选点：admin/auto_route.go 的 handleRefresh（★ 注入式刷新器、★ 离线可跑）
// ★★ 但它走的是**读语义**的刷新执行 ⇒ 不是写路径 ⇒ 本组用另一个更贴的点：
// ★★ 「业务错误 ⇒ 500」在**端点级**已由 TestBusinessFailurePaths_StillReturn500 覆盖。
// ★★ ⇒ 本组只补一条「写路径 helper 在端点级不改变响应形状」的对照。
func TestWritePathHelper_EndpointLevelShapeUnchanged(t *testing.T) {
	t.Run("写路径 helper 的响应形状与读路径 helper 逐字一致", func(t *testing.T) {
		readRec := httptest.NewRecorder()
		writeInternalErr(readRec, "update org failed", errors.New("boom"))

		writeRec := httptest.NewRecorder()
		writeInternalWriteErr(writeRec, "update org failed", errors.New("boom"))

		if readRec.Body.String() != writeRec.Body.String() {
			t.Fatalf("读/写两条路径的响应体应逐字一致：\n读=%s\n写=%s",
				readRec.Body.String(), writeRec.Body.String())
		}
		if readRec.Code != writeRec.Code {
			t.Fatalf("读/写两条路径对业务错误的状态码应一致：读=%d 写=%d",
				readRec.Code, writeRec.Code)
		}
	})
}
