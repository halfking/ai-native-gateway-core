package bg

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ★ 2026-12-21（L445 轮 · 探测状态不更新根修）★
//
// 问题的来源：探针的**状态写面**（credential / binding 面）在三处用了
// `_, _ = w.db.Exec(...)` —— **写失败被完全吞掉**：
//
//	bg/node_probe.go:4263  updateBindingAvailability(available=true)
//	bg/node_probe.go:4275  updateBindingAvailability(available=false)
//	bg/node_probe.go:4292  updateCredentialHealth
//
// 直接后果（与 owner 投诉「探测执行了但状态经常不更新」逐字对应）：
//
//  1. 写失败（锁竞争／连接重置／约束冲突）⇒ 探针跑过了、结果**丢了**，
//     没有日志、没有指标、没有重试 ⇒ 凭据行保留**陈旧**的 health_status ／
//     availability_state，而管理台与供应商/节点状态页读的就是这一面。
//  2. 写成功但命中 0 行（WHERE 守卫把它挡了，例如 balance_floor 属主守卫）
//     ⇒ 与写成功**不可区分** ⇒ 同样是「静默不更新」。
//
// 同一仓内已有反面先例并已修过：bg/probe_service.go:1314 明确写着
// 「The pre-fix version swallowed the pgx Exec error (_, _ = ...). 2026-08-18」
// —— 说明这个坑在本仓**被踩过一次**，但 node_probe 这条面没跟上。
//
// 本文件给出**唯一口径**的写面护栏：
//   - 写失败 ⇒ WARN 日志 + 错误指标 + 返回 error（调用方可决定重试）
//   - 命中 0 行 ⇒ 单独的错误指标（reason=zero_rows），
//     因为「被守卫挡下」与「没东西要改」是两件必须能分开看的事
//
// 为什么不用 fatal：探针的**写面**失败不应让整个探针 worker 崩掉
// （它是后台 worker，崩掉会让全部凭据从此不再被探测）；
// 但也不能静默 —— 所以是「可见」而不是「致命」。

// nodeProbeStatusWriteTotal 按结果统计探针状态写入。
// result 取值：ok ／ error ／ zero_rows
var nodeProbeStatusWriteTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "node_probe_status_write_total",
		Help: "探针状态写入（credential/binding 面）结果计数。result=error 表示写失败被吞（已修），result=zero_rows 表示写成功但命中 0 行（守卫挡下或无脏数据）。",
	},
	[]string{"surface", "result"},
)

// nodeProbeStatusWriteErrorTotal 只按 surface 聚合写失败次数，
// 供告警规则直接用（避免按 reason 展开导致基数爆炸）。
var nodeProbeStatusWriteErrorTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "node_probe_status_write_error_total",
		Help: "探针状态写入失败次数（写面错误被吞的守门指标）。",
	},
	[]string{"surface"},
)

// probeStatusWriteResult 描述一次状态写入的结果。
type probeStatusWriteResult struct {
	// Rows 是实际更新的行数。
	Rows int64
	// ZeroRows 为真时表示「写成功但命中 0 行」。
	ZeroRows bool
}

// probeStatusExecer 是 writeProbeStatus 需要的最小执行面。
// 生产传 *pgxpool.Pool；测试传 pgxmock。
type probeStatusExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// writeProbeStatus 执行一次探针状态写入并**不吞错误**。
//
// surface 是写面标签（credential / binding），用于日志与指标的区分。
// 返回 error 时调用方必须决定后续动作（至少不能当成成功继续走）。
//
// ★ 关键约定：**error != nil ⇒ 状态没有落库**；**ZeroRows ⇒ 状态没变化**
// （可能是「本来就没脏数据」，也可能是「被 WHERE 守卫挡下」）。
// 两者都**不是**「探针成功且状态已更新」。
func writeProbeStatus(ctx context.Context, db probeStatusExecer, surface, sql string, args ...any) (probeStatusWriteResult, error) {
	res := probeStatusWriteResult{}
	if db == nil {
		err := errors.New("probe status write: nil db pool")
		nodeProbeStatusWriteTotal.WithLabelValues(surface, "error").Inc()
		nodeProbeStatusWriteErrorTotal.WithLabelValues(surface).Inc()
		return res, err
	}
	tag, err := db.Exec(ctx, sql, args...)
	if err != nil {
		nodeProbeStatusWriteTotal.WithLabelValues(surface, "error").Inc()
		nodeProbeStatusWriteErrorTotal.WithLabelValues(surface).Inc()
		slog.Warn("node_probe_worker: probe status write failed",
			"surface", surface,
			"error", err)
		return res, err
	}
	res.Rows = tag.RowsAffected()
	if res.Rows == 0 {
		res.ZeroRows = true
		nodeProbeStatusWriteTotal.WithLabelValues(surface, "zero_rows").Inc()
		return res, nil
	}
	nodeProbeStatusWriteTotal.WithLabelValues(surface, "ok").Inc()
	return res, nil
}

// isProbeStatusCtxError 判断错误是否来自 context 取消/超时。
// 这类错误**不计入**「写失败」告警面（进程正在关停或调用方超时），
// 但仍然要可见（Debug 级），否则「关停期间的最后一次探测写丢了」会变成永久谜团。
func isProbeStatusCtxError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// pgxNoRowsOk 把 pgx 的「无行」语义归一成可忽略的零行结果。
// （pgxpool.Exec 不会返回 ErrNoRows，这里只是留一个显式的兜底位，
//
//	防止将来有人把 QueryRow 换进来时把 ErrNoRows 当成写失败。）
func pgxNoRowsOk(err error) bool {
	return err == nil || errors.Is(err, pgx.ErrNoRows)
}
