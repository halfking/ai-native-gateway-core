package httperr

// httperr_test.go — W-4 收口的**量具自证**。
//
// ★ 本门钉三件事（对应交付要求的三类判据）：
//  ① 分类正确：取消⇒499 / 超时⇒503 / 其余⇒500 / nil⇒500；
//  ② 包装形态（%w 链）同样能穿透（生产 err 常被包过一层）；
//  ③ **取消优先于超时**（客户端断开时 ctx.Err() 是 Canceled，
//     即便 err 链上带 DeadlineExceeded 也应归因499）。
//
// ★ **量具有牙的自证（负控）**：本门**不是恒绿**——把判据里的
//   errors.Is 换成文本匹配、或把取消/超时的判定顺序调换，都会让本门转红
//   （见 TestClassify_NegativeControl 组）。

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// ① 分类正确。
func TestClassify_BasicClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Class
	}{
		{"nil ⇒ 内部错误", nil, ClassInternal},
		{"普通错误 ⇒ 内部错误", errors.New("conn reset"), ClassInternal},
		{"pgx 风格连接错误 ⇒ 内部错误", errors.New("failed to connect to host=pg17"), ClassInternal},
		{"取消 ⇒ 取消类", context.Canceled, ClassCanceled},
		{"超时 ⇒ 超时类", context.DeadlineExceeded, ClassTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.err); got != tc.want {
				t.Fatalf("分类 = %v, want %v", got, tc.want)
			}
		})
	}
}

// ② 包装形态能穿透（生产 err 常被 fmt.Errorf("%w") 包过一层）。
func TestClassify_WrappedSentinels(t *testing.T) {
	t.Run("包装后的取消 ⇒ 取消类", func(t *testing.T) {
		err := fmt.Errorf("rows: %w", context.Canceled)
		if got := Classify(err); got != ClassCanceled {
			t.Fatalf("包装后的取消分类 = %v, want ClassCanceled", got)
		}
	})
	t.Run("包装后的超时 ⇒ 超时类", func(t *testing.T) {
		err := fmt.Errorf("timeout: %w", context.DeadlineExceeded)
		if got := Classify(err); got != ClassTimeout {
			t.Fatalf("包装后的超时分类 = %v, want ClassTimeout", got)
		}
	})
	t.Run("双层包装 ⇒ 仍能穿透", func(t *testing.T) {
		err := fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", context.DeadlineExceeded))
		if got := Classify(err); got != ClassTimeout {
			t.Fatalf("双层包装后的超时分类 = %v, want ClassTimeout", got)
		}
	})
	// ★ pgx v5 的真实错误链：errTimeout → context.DeadlineExceeded
	//   （vendor/github.com/jackc/pgx/v5/pgconn/errors.go:191 的 Unwrap）。
	//   用**自定义包装类型**复刻该链的形状（Unwrap 逐层透传）。
	t.Run("pgx 风格的 Unwrap 链 ⇒ 超时类", func(t *testing.T) {
		err := &pgxStyleTimeout{inner: context.DeadlineExceeded}
		if got := Classify(err); got != ClassTimeout {
			t.Fatalf("pgx 风格链分类 = %v, want ClassTimeout", got)
		}
	})
}

// pgxStyleTimeout 复刻 pgx v5 errTimeout 的 Unwrap 语义（不引 vendor）。
type pgxStyleTimeout struct{ inner error }

func (e *pgxStyleTimeout) Error() string { return "timeout: " + e.inner.Error() }
func (e *pgxStyleTimeout) Unwrap() error { return e.inner }

// ③ 取消优先于超时（与 admin/dashboard_board_v2.go 同序）。
//
// ★ 为什么这条要钉：客户端断开时 ctx.Err() 是 Canceled，而 err 链上
//   可能同时带 DeadlineExceeded ⇒ 若判据写成「先查超时」⇒ 客户端断开
//   会被记成 503（可重试过载）⇒ 客户端重试反而更糟。
func TestClassify_CanceledWinsOverDeadline(t *testing.T) {
	// 一个同时匹配两个哨兵的错误（自定义 Is语义）。
	err := &bothSentinels{}
	if got := Classify(err); got != ClassCanceled {
		t.Fatalf("同时匹配取消与超时时分类 = %v, want ClassCanceled（取消优先）", got)
	}
}

// bothSentinels 同时 Is(Canceled) 与 Is(DeadlineExceeded)。
type bothSentinels struct{}

func (e *bothSentinels) Error() string { return "both" }
func (e *bothSentinels) Is(target error) bool {
	return target == context.Canceled || target == context.DeadlineExceeded
}

// 状态码映射。
func TestClass_Status(t *testing.T) {
	cases := []struct {
		class Class
		want  int
	}{
		{ClassInternal, 500},
		{ClassCanceled, 499},
		{ClassTimeout, 503},
	}
	for _, tc := range cases {
		if got := tc.class.Status(); got != tc.want {
			t.Fatalf("Class(%v).Status() = %d, want %d", tc.class, got, tc.want)
		}
	}
}

// 便捷判定函数与 Classify 同口径。
func TestIsCanceledAndIsTimeout(t *testing.T) {
	if !IsCanceled(context.Canceled) {
		t.Fatalf("IsCanceled(context.Canceled) 应为 true")
	}
	if IsCanceled(context.DeadlineExceeded) {
		t.Fatalf("IsCanceled(context.DeadlineExceeded) 应为 false")
	}
	if !IsTimeout(context.DeadlineExceeded) {
		t.Fatalf("IsTimeout(context.DeadlineExceeded) 应为 true")
	}
	if IsTimeout(context.Canceled) {
		t.Fatalf("IsTimeout(context.Canceled) 应为 false")
	}
	if IsCanceled(nil) || IsTimeout(nil) {
		t.Fatalf("nil 不该被判中")
	}
}

// ★ **负控组**：证明本门的判据**不是恒绿**。
//
// ★ 手段不是改生产代码（那是另一轮的事），而是**在本门内构造
//
// 「如果判据被写坏会怎样」的等价输入**：
//
//	① 若取消/超时判定被写成**文本匹配**（如只看 err.Error() 是否含
//	   "cancel"），那么一个**文本像但哨兵不同**的错误就会被误判 ⇒
//	   本门必须能钉住「文本像 ≠ 哨兵」；
//	② 若判定顺序被调换（先超时后取消），bothSentinels 就会落503 ⇒
//	   上面的「取消优先」用例即红。
//
// ⇒ 这两条负控合起来说明：文本兜底与顺序调换**都会**被本门抓住。
func TestClassify_NegativeControl(t *testing.T) {
	t.Run("文本像取消但哨兵不同 ⇒ 不得判为取消", func(t *testing.T) {
		// 业务错误里含 "canceled" 字样（真实存在：上游返回 "request canceled"）。
		// 若判据退化成文本匹配，它会被误判成 499 ⇒ 本门必须钉住它仍落 500。
		err := errors.New("upstream said: request canceled")
		if got := Classify(err); got != ClassInternal {
			t.Fatalf("文本像取消的业务错误分类 = %v, want ClassInternal（只认哨兵，不做文本兜底）", got)
		}
	})
	t.Run("文本像超时但哨兵不同 ⇒ 不得判为超时", func(t *testing.T) {
		err := errors.New("upstream said: timeout after 30s")
		if got := Classify(err); got != ClassInternal {
			t.Fatalf("文本像超时的业务错误分类 = %v, want ClassInternal（只认哨兵，不做文本兜底）", got)
		}
	})
	t.Run("pgx 的42P01 缺关系错误 ⇒ 内部错误（不得被误判成超时）", func(t *testing.T) {
		// 生产真实形态：缺视图是「环境态」，但**不是** ctx 超时 ⇒ 必须落 500
		// （既有聚合守卫 writeAggRowsErr 有专门的 42P01→503 分支，那是另一层）。
		err := errors.New(`ERROR: relation "request_stats_dim_minute" does not exist (SQLSTATE 42P01)`)
		if got := Classify(err); got != ClassInternal {
			t.Fatalf("42P01 分类 = %v, want ClassInternal", got)
		}
	})
}
