package admin

// ★★★ 2026-11-30 双周审计轮 A8 判据：★ 聚合读面统一守卫的**两个洞** ★
//
// ① 【洞 B：socket 级超时不可见】★ ★
//
//	守卫的 isClientGoneOrTimeout 此前**只**认 err 链上的
//	context.DeadlineExceeded ⇒ ★ 而 pgx 把**裸 socket 超时**包成
//	errTimeout{netErr}（★ vendor/.../pgconn/errors.go 的
//	normalizeTimeoutError ★）⇒ ★ ⇒ errors.Is(err, context.DeadlineExceeded)
//	为 false ⇒ ★ ⇒ ★ 于是这类超时**落回 500**（★ 被记成服务端内部错误 ★）
//	⇒ ★ ⇒ ★ 而 pgx 专为此提供了 pgconn.Timeout(err)（★ 用 errors.As 穿透
//	包装链 ★）⇒ ★ ⇒ ★ 而**本仓此前零调用**。
//	⇒ ⇒ ⇒ 这类超时与「读超时被记 500」是**同一个缺陷族**。
//
// ② 【洞 C：499/503 日志的 caller 锚点指错文件】★ ★
//
//	slogCaller 的跳过集此前**只有** internal_error.go ⇒ ★ 而 499/503 路径
//	从 writeAggregateTimeoutOrCancel（★ 在 aggregate_read_guard.go 里 ★）
//	**直接**调 slogCaller() ⇒ ★ ⇒ runtime.Caller(2) 落在守卫文件上 ⇒ ⇒
//	★ ⇒ 循环立刻返回 ⇒ ★ ⇒ ★ 于是 **116 个调用点**的超时日志里
//	caller 字段**全部**是 aggregate_read_guard.go:NNN ⇒ ★ ⇒ ★ 不是真正的
//	handler ⇒ ★ ⇒ ★ 这正是当初暴露缺陷那条信号的原形状（★提交自陈的证据
//	就是 "caller":"aggregate_read_guard.go:34" ★）⇒ ⇒ ★ ⇒同一个缺陷换了
//	个姿势又出现了。
//
// 【本判据的形状】★ 沿 admin/aggregate_read_guard_timeout_test.go 的既有体例：
// 中文文件头 + t.Run("描述 ⇒ 期望") + httptest.NewRecorder() + slog.SetDefault
// 抓日志。★ 每个断言都配**负控**（★ 摘掉判据 ⇒ 精确红 ★）。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// fakeNetTimeout 是一个 net.Error 且 Timeout() 为真的错误——pgx 的
// normalizeTimeoutError 遇到它时会包成 errTimeout{netErr}（★ 而
// errors.Is(err, context.DeadlineExceeded) 对它**为 false** ★）。
type fakeNetTimeout struct{}

func (fakeNetTimeout) Error() string   { return "i/o timeout" }
func (fakeNetTimeout) Timeout() bool   { return true }
func (fakeNetTimeout) Temporary() bool { return true }

var _ net.Error = fakeNetTimeout{}

// ① 洞 B：socket 级超时 ⇒ 503（★ 而**不是** 500 ★）。
func TestWriteAggRowsErr_SocketLevelTimeoutIs503(t *testing.T) {
	t.Run("裸 socket 超时（net.Error）⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", fakeNetTimeout{})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("socket 级超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("socket 超时被包装后 ⇒ 仍是 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list",
			fmt.Errorf("rows: %w", fakeNetTimeout{}))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("包装后的 socket 超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("★ 取消优先级不变：ctx 已取消 + socket 超时 ⇒ 仍 499 ★", func(t *testing.T) {
		// ★ pgconn.Timeout 对「ctx 已取消」形态也可能为真（★ newContextAlreadyDoneError ★）
		// ★ ⇒ ⇒ ★ 必须保证取消仍然优先 ⇒ ⇒ ★ 否则客户端取消会被误报成 503。
		rec := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		writeAggRowsErr(rec, ctx, "models.list", fakeNetTimeout{})
		if rec.Code != 499 {
			t.Fatalf("ctx取消应优先判 499，实际 %d", rec.Code)
		}
	})
	t.Run("★ 42P01 缺视图语义不被本轮改动破坏 ★", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "analytics matrix", &pgconn.PgError{
			Code:      "42P01",
			Message:   `relation "request_stats_dim_minute" does not exist`,
			TableName: "request_stats_dim_minute",
		})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("缺视图应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "analytics_view_missing") {
			t.Fatalf("缺视图应带 analytics_view_missing 码：%s", rec.Body.String())
		}
	})
	t.Run("真内部错误仍是 500（不被 socket判据误吞）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", errors.New("conn reset"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("真内部错误应为 500，实际 %d", rec.Code)
		}
	})
}

// ① 的负控：★ 摘掉 pgconn.Timeout ⇒ 上面的 socket 用例**必须精确红** ★
// （★ 判据有牙齿 ⇒ 它不是恒绿 ★）。
func TestIsClientGoneOrTimeout_SocketTimeoutNeedsPgconnCheck(t *testing.T) {
	if !isClientGoneOrTimeout(fakeNetTimeout{}) {
		t.Fatalf("socket 级超时必须被判中（★ 缺 pgconn.Timeout ⇒ 本门红 ★）")
	}
	if !isClientGoneOrTimeout(fmt.Errorf("rows: %w", fakeNetTimeout{})) {
		t.Fatalf("包装后的 socket 级超时必须被判中")
	}
	// ★ 普通错误仍不该被判中（★ 判据不能变宽到吞掉真内部错误 ★）。
	if isClientGoneOrTimeout(errors.New("boom")) {
		t.Fatalf("普通错误不该被判中")
	}
	if isClientGoneOrTimeout(nil) {
		t.Fatalf("nil 不该被判中")
	}
}

// ① board 分类器：★ 与聚合守卫**同步**（★ 仓内多处注释明写两者「逐字对齐」
// ★ ⇒ 只改一边会让那条注释变假 ★）。
func TestClassifyBoardAggregateError_SocketLevelTimeoutIsDeadline(t *testing.T) {
	if got := classifyBoardAggregateError(context.Background(), fakeNetTimeout{}); got != boardErrDeadline {
		t.Fatalf("socket 级超时应判 boardErrDeadline，实际 %v", got)
	}
	if got := classifyBoardAggregateError(context.Background(), fmt.Errorf("rows: %w", fakeNetTimeout{})); got != boardErrDeadline {
		t.Fatalf("包装后的 socket 级超时应判 boardErrDeadline，实际 %v", got)
	}
	// ★ 取消优先级不变。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := classifyBoardAggregateError(ctx, fakeNetTimeout{}); got != boardErrCanceled {
		t.Fatalf("ctx 取消应优先判 boardErrCanceled，实际 %v", got)
	}
	// ★ 普通错误仍是 internal。
	if got := classifyBoardAggregateError(context.Background(), errors.New("boom")); got != boardErrInternal {
		t.Fatalf("普通错误应判 boardErrInternal，实际 %v", got)
	}
}

// ② 洞 C：499/503 日志的 caller 锚点必须是**真正的 handler**，不是守卫文件。
//
// ★★★ 【★ ★ ★ 判据必须走**真入口** ★ ★ ★】★★★
// ★ 第一版直接调 `writeAggregateTimeoutOrCancel` ⇒ ★ ⇒ ★ **测不出来**
// ★ ★ ⇒ ★ 因为那样调用时，**栈里根本没有守卫文件那一帧**（★ skip=2 直接
// ★ ★ 落在调用方 ★）⇒ ⇒ ★ ⇒ **无论跳过集怎么改，锚点都是「测试文件」**
// ★ ★ ⇒ ★ ⇒ 判据**恒绿** ⇒ ★ ★ ⇒ 负控实测：★ 把跳过集还原成
// ★ ★ 「仅 internal_error.go」⇒ ★ ★ 该判据**仍然绿** ⇒ ★ ★ ⇒ 证伪。
// ★ ⇒ ⇒ ★ ★ 真正的入口是 `writeAggRowsErr`（★ **116 个调用点**都走它 ★）
// ★ ★ ⇒ ★ 它内部再调 writeAggregateTimeoutOrCancel ⇒ ★ ⇒ ★ 栈里**才有**
// ★ ★ ★ aggregate_read_guard.go 那一帧 ⇒ ★ ⇒ ★ ⇒ 这才是缺陷的真实形态。
func TestSlogCallerOnTimeoutPath_PointsAtHandlerNotGuard(t *testing.T) {
	t.Run("499（取消）⇒ caller 不是 aggregate_read_guard.go", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		defer slog.SetDefault(prev)
		rec := httptest.NewRecorder()
		// ★ 走**真入口** writeAggRowsErr（★ 而非直接调 writeAggregateTimeoutOrCancel ★）。
		writeAggRowsErr(rec, context.Background(), "models.list", context.Canceled)
		out := buf.String()
		if !strings.Contains(out, "caller=") {
			t.Fatalf("日志应含 caller 字段：%s", out)
		}
		if strings.Contains(out, "caller=aggregate_read_guard.go") {
			t.Fatalf("★ caller 锚点仍指向守卫文件自己 ⇒ 定位不到 handler：%s", out)
		}
		// ★ 锚点应当是**调用方**（★ 本测试文件 ★）。
		if !strings.Contains(out, "caller=aggregate_read_guard_timeout_socket_test.go") {
			t.Fatalf("★ caller 锚点应是调用方（测试文件），实际：%s", out)
		}
	})
	t.Run("503（超时）⇒ caller 不是 aggregate_read_guard.go", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		defer slog.SetDefault(prev)
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", context.DeadlineExceeded)
		out := buf.String()
		if strings.Contains(out, "caller=aggregate_read_guard.go") {
			t.Fatalf("★ caller 锚点仍指向守卫文件自己 ⇒ 定位不到 handler：%s", out)
		}
		if !strings.Contains(out, "caller=aggregate_read_guard_timeout_socket_test.go") {
			t.Fatalf("★ caller 锚点应是调用方（测试文件），实际：%s", out)
		}
	})
	t.Run("★ 500 路径的锚点仍应是 handler（不被本轮改动破坏）★", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		defer slog.SetDefault(prev)
		rec := httptest.NewRecorder()
		writeInternalErr(rec, "models.list", errors.New("boom"))
		out := buf.String()
		if strings.Contains(out, "caller=internal_error.go") {
			t.Fatalf("500 路径的 caller 也不应指向 helper 文件：%s", out)
		}
		if !strings.Contains(out, "caller=aggregate_read_guard_timeout_socket_test.go") {
			t.Fatalf("500 路径的 caller 应是调用方（测试文件），实际：%s", out)
		}
	})
}
