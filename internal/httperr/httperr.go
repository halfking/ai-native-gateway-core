// Package httperr 判定「读面超时 / 客户端取消」并给出应落的状态码。
//
// ★ 背景（W-4）：admin / licensing / fault 三个包各有**一份同名**的
// writeInternalErr（统一 500 收口 helper）⇒ 它们的调用点合计769 处
// （admin 732 / licensing 28 / fault 9）。这三个 helper **只分三类**：
// 全部落 500 ⇒ **读超时与客户端取消被记成「服务端内部错误」**。
//
// ★ 为什么放在 internal/ 而不是各包各写一份：三个包的 helper 是三份
// 独立的同名实现（签名还不同：admin 是 http.ResponseWriter 版，
// licensing/fault 是 echo.Context 版）⇒ 分类逻辑若各写一份，三份必然
// 漂移（沿 L188 教训：修一个调用点≠修这类缺陷，先找统一入口）。
// 分类语义必须**逐字一致** ⇒ 收敛到一处。
//
// ★ 分类口径（与 admin/aggregate_read_guard.go 的既有守卫**逐字对齐**）：
//
//	客户端取消 ⇒ 499（客户端自己关的，不是服务端故障）
//	读超时    ⇒ 503（可重试的过载语义，不是内部错误）
//	其余 ⇒ 500（真内部错误）
//
// ★ 为什么「取消」优先于「超时」：客户端断开时 ctx.Err() 是 Canceled，
// 此时即便 err 链上带 DeadlineExceeded 也应归因于「客户端走了」（499）。
// 与 admin/dashboard_board_v2.go 的 classifyBoardAggregateError 同序。
//
// ★ 与既有守卫的差别（重要）：aggregate_read_guard 的 writeAggRowsErr
// **收得到 ctx**（B-3 轮加了 ctx 参数）⇒ 能在「err 链上没有 sentinel、
// 只有 ctx 看得出」的客户端取消场景判出 499。
// 而本包的三个 helper **签名里没有 ctx**（它们的调用点 769 处，
// 绝大多数不传 ctx）⇒ **只能靠 err 链上的 sentinel 判**。
// ⇒ 这是本包与既有守卫的**能力差**，不是行为差：同一个 err，
// 既有守卫能判 499 而本包只能判 500（err 链无 sentinel 时）。
// ⇒ 诚实的边界登记见本文件末尾「能力边界」。
package httperr

import (
	"context"
	"errors"
)

// ClientClosedRequest 是 nginx 约定的「客户端关闭请求」状态码。
//
// ★ 为什么是 499 而不是 500/503：客户端已经断开，写回响应无处可去；
//
//	把它记成 500 会污染「服务端内部错误」的告警面（沿 admin/logs.go:1967
//	 与 admin/aggregate_read_guard.go:134 的既有先例）。
const ClientClosedRequest = 499

// Class 是错误分类的结果。
type Class int

const (
	// ClassInternal 是真内部错误 ⇒ 落 500。
	ClassInternal Class = iota
	// ClassCanceled 是客户端取消 ⇒ 落 499。
	ClassCanceled
	// ClassTimeout 是读超时 ⇒ 落 503。
	ClassTimeout
)

// Status 返回该分类对应的 HTTP 状态码。
//
// ★ 形状契约：调用方**只换状态码**，响应**形状**由各端点自己的 helper
//
//	保持不变（admin 的 writeError 是嵌套 {"error":{"detail":…}}，
//	writeInternalErrStr 是扁平 {"error":…}，writeInternalTextErr 是
//	text/plain）⇒ 本函数不参与形状决策。
func (c Class) Status() int {
	switch c {
	case ClassCanceled:
		return ClientClosedRequest
	case ClassTimeout:
		return 503
	default:
		return 500
	}
}

// StatusWrite 返回该分类对应的**写路径** HTTP 状态码。
//
// ★★ **为什么写路径必须有独立的状态码映射（★ 本轮自查抓出的真缺陷）★★：
//
// 读路径超时 ⇒ 落 503 ⇒ 客户端知道「**重试是安全的**」⇒ 语义正确。
//
// 而**写路径**超时（INSERT/UPDATE/DELETE/COMMIT 的 ctx 到期）⇒
// **服务端不知道这次写到底提交了没有**（★ PG 可能已提交、只是回执没回来；
// ★ 也可能根本没执行）⇒ ⇒ ★★ **「重试」这个建议是错的** ⇒
// ★★ 落 503 会**主动诱导客户端重试一次可能已经成功的非幂等写**
// ⇒ ⇒ ★★ ⇒ **重复写 / 双写 / 状态错乱** ⇒ ⇒ ★★ ⇒ ★★
// ★★ 这是**比「把读超时记成 500」更严重**的缺陷（前者只是分类不准，
// ★★ 后者会**改坏数据**）⇒ ⇒ ★★ 必须修。
//
// ⇒写路径超时一律落 **500**（=既有行为，语义不变）：
// ★★ 「我不知道写没写成功」本来就**不是**「服务端内部错误」，
// ★★ 但它是**服务端无法保证的操作结果**⇒ 500 是最诚实的表达
// ★★ （**不**承诺可重试 ⇒ 客户端不会盲目重试）。
//
// ★★ **客户端取消**在写路径同理：客户端自己断了 ⇒ 但写可能已提交
// ⇒落 499（客户端已断开，写回无处可去）⇒ 语义与读路径一致。
func (c Class) StatusWrite() int {
	switch c {
	case ClassCanceled:
		return ClientClosedRequest
	default:
		// ★ ClassTimeout 在写路径**故意**落 500（不落 503）。
		return 500
	}
}

// Classify 按 err 链上的 context哨兵判定错误分类。
//
// ★ 判据只用 errors.Is（哨兵 + %w 包装链），**不用文本匹配**：
//   - pgx v5 的超时错误链是 errTimeout → context.DeadlineExceeded
//     （vendor/github.com/jackc/pgx/v5/pgconn/errors.go:191 的 Unwrap）
//     ⇒ errors.Is 能穿透；
//   - pgx 的「ctx 已 done」错误链是 errTimeout → contextAlreadyDoneError
//     → ctx.Err()（errors.go:207 的 Unwrap）⇒ 同样能穿透；
//   - go-redis 在 ctx.Done() 触发时 cmd.SetErr(ctx.Err()) ⇒ 哨兵直出。
//
// ★ 为什么**不**做文本兜底（对比 domains/streaming/routing_errors.go 的
//
//	classifyRoutingError 那个「哨兵 + 文本」双形态判据）：那个分类器的
//	对象是**上游供应商返回的**错误串（生产形态是裸文本 "context canceled"，
//	见其注释），而本包的 err 来自**本进程自己的 ctx** ⇒ 恒是哨兵形态。
//	加文本兜底反而会引入误伤面（任何 err文本里含 "timeout" 的真内部错误
//	都会被误判成 503）。⇒ 本包**只认哨兵**，这是有意的收窄。
//
// ★ 取消优先于超时（与 admin/dashboard_board_v2.go 同序）：客户端断开时
//
//	ctx.Err() 是 Canceled，此时即便 err 链上也带 DeadlineExceeded，
//	归因仍应是「客户端走了」（499）。
func Classify(err error) Class {
	if err == nil {
		return ClassInternal
	}
	if errors.Is(err, context.Canceled) {
		return ClassCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ClassTimeout
	}
	return ClassInternal
}

// ClassifyWrite 按 err 链上的 ctx 哨兵判定错误分类，**并按写路径口径**取状态码。
//
// ★ 与 Classify 的差别只有一个：**超时的状态码**。
// ★★ 写路径超时**故意**落 500（不是 503）——理由见 Class.StatusWrite 的注释：
// ★★ 「写可能已经提交」⇒ **不能**用 503 诱导客户端重试。
func ClassifyWrite(err error) Class { return Classify(err) }

// StatusWriteFor 返回 err 在**写路径**下应落的状态码。
//
// ★ 这是写路径调用点的**唯一**入口（不要直接用 Classify(err).Status()）。
func StatusWriteFor(err error) int { return Classify(err).StatusWrite() }

// IsCanceled 判定 err 是否属于「客户端取消」（哨兵或包装形态）。
func IsCanceled(err error) bool { return Classify(err) == ClassCanceled }

// IsTimeout 判定 err 是否属于「读超时」（哨兵或包装形态）。
func IsTimeout(err error) bool { return Classify(err) == ClassTimeout }

// ─────────────────────────────────────────────────────────────────────────────
// 能力边界（诚实登记，勿当「已覆盖」读）
//
// ★ ① 本包**收不到 ctx** ⇒ 「客户端断开但 err 链上没有 sentinel」这一形态
//   **判不出来**（落 500）。该形态在 pgx 上真实存在：连接被 ctx watcher
//   掐断时驱动可能返回「连接层中断」而非 ctx.Err()。
//   admin/aggregate_read_guard.go 的 writeAggRowsErr **收得到 ctx** ⇒ 同一
//   形态在聚合读面能判 499。⇒ **本包收敛的是「err 链带哨兵」的那一半**。
//
// ★ ② 覆盖比不是100%：三个 helper 的调用点里，**err 由本进程 ctx 产生**
//   的那些才会带哨兵。err来自「业务逻辑失败」「上游 HTTP 失败」「文件
//   IO 失败」的调用点，err 链上根本没有 ctx 哨兵 ⇒ 恒落 500（= 既有行为，
//   不变）。⇒ **本包不改变业务失败的状态码语义**。
//
// ★ ③ 「故意用 500 表达业务失败」的端点（如「触发探测失败」「创建任务失败」）
//   走的是同一个 helper，但它们的 err 是**业务错误**（不是 ctx 哨兵）
//   ⇒ 分类恒为 ClassInternal ⇒ **状态码不变、语义不变**。
//   这就是「不需要逐处判 op 语义」的根据：**判据挂在 err 的来源上，
//   不是挂在 op 字符串上** ⇒ 一处改全族生效，且不误伤业务 500。
//   （对比：若按 op 字符串分类，就得维护 374 个 op 的清单，且新增 op 会
//   默认落到哪一边都不对。）
//
// ★ ④ 499 对客户端不可见（客户端已断开）⇒ 客户端侧契约不受影响；
//   503 与 500 在前端都落 `status >= 500` 分支（web-mobile/src/utils/errors.ts:23
//   与 components/common/HyperList.vue:62）⇒ **前端文案不变**。
//   nginx侧：245 的 llmgo.kxpms.cn.conf **没有** proxy_intercept_errors
//   （实测 2026-11-30）⇒ 上游 503 原样透传、不会被 error_page 503 =200
//   那个「维护页」规则吞掉（该规则只作用于 nginx 自己 `return 503` 的
//   维护态；且 245 实配用的是 599 而非 503 ⇒ 连维护态都不受影响）。
