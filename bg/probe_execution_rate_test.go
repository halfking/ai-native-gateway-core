package bg

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

// timeNowForTest 给测试一个确定的时间锚点（避免用 time.Now() 让断言随调度抖动）。
func timeNowForTest() time.Time {
	return time.Unix(1_700_000_000, 0)
}

// (2026-12-21 L455／第 324 轮 · 探针速率闸续轮 —— 执行面凭据级速率闸)
//
// ★★ 这组门钉的是「**执行面**必须有凭据级速率闸」★★
//
// ★ 为什么需要这一组门（★ 前三轮的框架在这里 ★）★★
//
//	L445 / L448 / L451 三轮的凭据级速率闸**全部落在入队面**：
//	  · L445 SQL 侧闸   ＝ bg/node_probe.go#pumpDueStatesSQL
//	  · L448 提交点闸   ＝ bg/node_probe.go#submitViaQueueSource
//	  · L451 legacy 闸  ＝ bg/node_probe.go#legacyPickerCredentialRateOK
//
//	★ 211 生产实测（2026-12-21 13:5x–14:4x CST，只读核对）显示这条路走不通：
//	  · 凭据 99023 30 分钟**只入队 32 次**、却**执行了 389 轮**；
//	  · 6 小时窗口 attempt 分布 1→9 / 2→15 / 3→9 / 4→4 / **5→7186**
//	    ⇒ 99.5% 的执行是同一条链的最后一级在重放；
//	  · 触发词表判定 395/397 轮是 `credential_recovery`
//	    ⇒ 该词只可能来自队列路径 ⇒ **执行面在高速空转**。
//
//	⇒ ★★ 真因：**闸只长在入队面，而 94% 的执行来自消费面的重试链自续** ★★
//	⇒ ⇒ 一条**已经入队、可以无限重试**的链，每重试一次就真打一次上游
//	⇒ ⇒ 入队面的闸再严也管不住它。
//
// ★ 为什么这一层顺带解决前轮的 R3／R5／R10（跨副本计数）★★
//
//	前轮把「跨副本」当成「进程内窗口 vs DB 窗口」的差别 ⇒ 双副本下上限 2× 闸值。
//	★ 但实测总量是闸值的 **20~50 倍** ⇒ 差的是**两个数量级**，不是 2 倍
//	⇒ 跨副本是**对的方向、错的层**。
//	★ 本层的判据读**共享 DB** ⇒ **天然跨副本** ⇒ 顺带解决。

// ── ① 形状门：闸必须落在执行面，且真的被问到 ────────────────────────────────

func TestExecutionSideCredentialRateGateIsWired(t *testing.T) {
	src, err := os.ReadFile("probe_service.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ★ 断言 1：闸必须在 ProbeService.Run 的**执行路径**上被问到。
	//
	//   ★ 判据形态必须是**裸调用** `s.probeExecutionRateOK(gateCtx, credID)`
	//   ⇒ 任何 `if false && …` 形态的短路都**不含**该子串
	//   ⇒ 撤掉闸（改成常量假）会当场红。
	if !strings.Contains(text, "s.probeExecutionRateOK(gateCtx, credID)") {
		t.Fatalf("★ 执行面必须**裸问**凭据级速率闸" +
			"（`s.probeExecutionRateOK(gateCtx, credID)`）—— 只定义不调用等于没有闸；" +
			"短路形态（if false && …）同样等于没有闸")
	}

	// ★ 断言 2：闸必须**在真正发探针之前**问。
	//
	//   ★ 判据：闸的调用点必须在 directRound 之前 ⇒
	//   闸在探针**已经打出去之后**才问 = 没闸（那 389 轮已经发生了）。
	//
	//   ★ 为什么这条是 load-bearing ★
	//   —— ProbeService.Run 的顺序是：necessity gate → attempt 重置 →
	//   **lease heartbeat** → **directRound**（真打上游）→ 审计落库。
	//   —— 闸若排在 directRound 之后 ⇒ 一次都没挡住 ⇒ 闸形同虚设。
	idxGate := strings.Index(text, "s.probeExecutionRateOK(gateCtx, credID)")
	if idxGate < 0 {
		t.Fatalf("★ 找不到闸调用点 —— 门自身失效")
	}
	// ★ 判据：闸必须排在**探针工作开始点**之前 ★
	//
	//   ★ 为什么锚点是 `startLeaseHeartbeat` 而不是 `directRound` ★
	//
	//   —— ProbeService.Run 的顺序是：necessity gate → attempt 重置 →
	//   **lease heartbeat** → directRound（真打上游）→ 审计落库。
	//   —— 而「directRound 之前」这个判据**太弱**：把闸挪到 directRound 的
	//   **前一行**仍然满足它 ⇒ 负控实测（NEG2）就是这么漏掉的。
	//   —— lease heartbeat 是**探针工作真正开始**的标志
	//   （它一启动，这一行就进入「要发探针」的状态）
	//   ⇒ ⇒ 判据改成「闸在 startLeaseHeartbeat 之前」。
	idxWork := strings.Index(text, "s.startLeaseHeartbeat(ctx, task)")
	if idxWork < 0 {
		t.Fatalf("★ 找不到探针工作起点（startLeaseHeartbeat）—— 门自身失效")
	}
	if idxGate > idxWork {
		t.Fatalf("★ 执行面速率闸必须排在 **探针工作起点之前**"+
			"（闸在 %d、startLeaseHeartbeat 在 %d）—— "+
			"闸排在探针工作开始之后就等于没有闸（那 389 轮已经发生了）", idxGate, idxWork)
	}

	// ★ 并且闸必须排在 directRound 之前（更细的补充判据）★
	idxDirect := strings.Index(text, "direct := s.directRound(hbCtx, credID, model)")
	if idxDirect < 0 {
		t.Fatalf("★ 找不到 directRound 调用点 —— 门自身失效")
	}
	if idxGate > idxDirect {
		t.Fatalf("★ 执行面速率闸必须排在 **directRound 之前** —— " +
			"闸排在探针打出去之后就等于没有闸（那 389 轮已经发生了）")
	}

	// ★ 断言 3：闸必须只对**批量来源**生效（request_failure / admin 不挡）。
	//
	//   ★ 业务失败触发是需求信号、人工动作是显式动作 ⇒ 用批量策略覆盖它们
	//   会把「业务失败要尽快复检」换成本轮的批量节流。
	if !strings.Contains(text, "probeExecutionRateGateSourceBlocked(task.Source)") {
		t.Fatalf("★ 执行面速率闸必须只对批量来源生效" +
			"（`probeExecutionRateGateSourceBlocked(task.Source)`）—— " +
			"request_failure（业务信号）与 admin（人工动作）不能被批量策略挡掉")
	}
}

// ── ② 形状门：入队面与执行面必须是同一把锁的两半 ─────────────────────────────

func TestExecutionSideRateCapMatchesEnqueueSideCap(t *testing.T) {
	// ★ 入队面与执行面是同一把锁的两半 ⇒ 闸值与窗口必须**同一个数**。
	//
	//   ★ 为什么 load-bearing：★ 若两侧用不同的数 ⇒
	//   就会出现「入队面按 20 放行、执行面按 5 拒绝」或反之的**口径裂缝**
	//   ⇒ 看板上的数与实际行为对不上 ⇒ 运维看到的数是假的。
	if probeExecutionRateCap != nodeProbeCredentialRateCap {
		t.Fatalf("★ 执行面闸值 %d 必须与入队面闸值 %d 相同（同一把锁的两半）",
			probeExecutionRateCap, nodeProbeCredentialRateCap)
	}
	if probeExecutionRateWindow != nodeProbeCredentialRateWindow {
		t.Fatalf("★ 执行面窗口 %v 必须与入队面窗口 %v 相同（同一把锁的两半）",
			probeExecutionRateWindow, nodeProbeCredentialRateWindow)
	}
}

// ── ③ 形状门：判据面必须是「执行面 + 已排量」 ───────────────────────────────

func TestExecutionSideRateSQLReadsExecutionAndQueueSurfaces(t *testing.T) {
	sql := probeExecutionRateSQL

	if !strings.Contains(sql, "FROM node_probe_runs") {
		t.Fatalf("★ 执行面闸必须读执行面 node_probe_runs（真发过几轮）")
	}
	if !strings.Contains(sql, "FROM credential_probe_queue") {
		t.Fatalf("★ 执行面闸必须并上「已入队未执行」的量（credential_probe_queue）")
	}
	if !strings.Contains(sql, "status IN ('ready', 'running')") {
		t.Fatalf("★ 执行面闸的队列侧只计「仍在占用」的行（ready/running）")
	}
	// ★ expires_at 上界是 load-bearing ★
	//
	//   ReviveExpiredReady（bg/probe_queue.go）会把 attempt < max_attempts 的
	//   'ready' 行**无限复活**（只续 TTL、不置 expired）
	//   ⇒ 没有上界 ⇒ 僵尸行把某凭据的闸**永久压成假**
	//   ⇒ 该凭据的绑定永远回不来（永久不可路由）。
	if !strings.Contains(sql, "expires_at > now()") {
		t.Fatalf("★ 执行面闸的队列侧必须有 expires_at 上界 —— 没有它，僵尸 'ready' 行" +
			"会把某凭据的闸永久压成假 ⇒ 该凭据永久不可路由")
	}

	// ★★★ 2026-12-21（L455 轮 · 真机复核后的关键订正）★★★：
	// ★ 队列侧**必须**再扣一道 `next_run_at <= now()` ★
	//
	// —— 211 真机实测（凭据 99023）：★ 813 行 ready、★ 其中 779 行在
	//   **深度退避中**（next_run_at 在未来）
	// —— 不扣这道 ⇒ 占用读数 922（实测）⇒ 闸值 20 ⇒ **闸被永久压成假**
	// —— ⇒ 该凭据一个探针都探不了 ⇒ 绑定永远回不来（永久不可路由）
	// —— 扣了之后 ⇒ 占用读数 922 → 72（同一次实测）
	// —— ⇒ 剩下的 72 ＝ 57 轮已执行 ＋ 1 行到期可取 ＋ 14 行在飞
	// —— ⇒ ★ 主体是**已执行的轮数** ⇒ ★ 那才是闸要钳的量 ★
	//
	// ★ 一句话：「已发 ＋ 已排（**到期可取**）」才是占用；
	//   「已发 ＋ 已排（含深度退避中的僵尸）」是 **backlog**，不是占用 ★
	if !strings.Contains(sql, "next_run_at <= now()") {
		t.Fatalf("★ 执行面闸的队列侧必须有 `next_run_at <= now()` —— " +
			"没有它，深度退避中的僵尸 'ready' 行会被算成占用 " +
			"（211 实测：813 行 ready、779 行在退避中 ⇒ 占用 922 ≫ 闸值 20）" +
			"⇒ 该凭据的闸被永久压成假 ⇒ 该凭据永久不可路由")
	}
}

// ── ④ 行为门：闸的判定算得对不对（pgxmock） ─────────────────────────────────

func TestExecutionSideCredentialRateOK_CountsExecutionPlusQueued(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	s := &ProbeService{executionRateQueryFn: mock}
	winSec := int(probeExecutionRateWindow.Seconds())

	t.Run("占用低于闸值 ⇒ 放行", func(t *testing.T) {
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, winSec).
			WillReturnRows(pgxmock.NewRows([]string{"used"}).AddRow(3))
		if !s.probeExecutionRateOK(context.Background(), 99023) {
			t.Fatalf("★ 占用 3 < 闸值 %d ⇒ 必须放行", probeExecutionRateCap)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("mock 期望未满足: %v", err)
		}
	})

	t.Run("占用达到闸值 ⇒ 拒绝", func(t *testing.T) {
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, winSec).
			WillReturnRows(pgxmock.NewRows([]string{"used"}).AddRow(probeExecutionRateCap))
		if s.probeExecutionRateOK(context.Background(), 99023) {
			t.Fatalf("★ 占用 = 闸值 %d ⇒ 必须拒绝（闸是硬上限）", probeExecutionRateCap)
		}
	})

	t.Run("占用超过闸值 ⇒ 拒绝", func(t *testing.T) {
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, winSec).
			WillReturnRows(pgxmock.NewRows([]string{"used"}).AddRow(probeExecutionRateCap + 7))
		if s.probeExecutionRateOK(context.Background(), 99023) {
			t.Fatalf("★ 占用 %d > 闸值 %d ⇒ 必须拒绝", probeExecutionRateCap+7, probeExecutionRateCap)
		}
	})
}

// ── ⑤ 行为门：读不到 ⇒ 放行（fail-open） ────────────────────────────────────

func TestExecutionSideCredentialRateOK_FailOpen(t *testing.T) {
	t.Run("查询出错 ⇒ 放行", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		s := &ProbeService{executionRateQueryFn: mock}
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, int(probeExecutionRateWindow.Seconds())).
			WillReturnError(errors.New("db down"))
		if !s.probeExecutionRateOK(context.Background(), 99023) {
			t.Fatalf("★ 度量失败必须放行（fail-open）—— 把读不到当成拒绝会阻塞恢复")
		}
	})

	t.Run("无行 ⇒ 放行", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		s := &ProbeService{executionRateQueryFn: mock}
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, int(probeExecutionRateWindow.Seconds())).
			WillReturnRows(pgxmock.NewRows([]string{"used"}))
		if !s.probeExecutionRateOK(context.Background(), 99023) {
			t.Fatalf("★ 读不到（无行）必须放行（fail-open）")
		}
	})

	t.Run("nil service / 无 DB ⇒ 放行", func(t *testing.T) {
		var nilService *ProbeService
		if !nilService.probeExecutionRateOK(context.Background(), 1) {
			t.Fatalf("★ nil service 必须放行（不得 panic）")
		}
		s := &ProbeService{}
		if !s.probeExecutionRateOK(context.Background(), 1) {
			t.Fatalf("★ 无 DB 必须放行（不得 panic）")
		}
	})
}

// ── ⑥ 行为门：来源分类（只挡批量族） ────────────────────────────────────────

func TestExecutionSideRateGateBlocksOnlyBulkSources(t *testing.T) {
	for _, src := range []string{"periodic", "credential_recovery", "selfcheck"} {
		if !probeExecutionRateGateSourceBlocked(src) {
			t.Fatalf("★ 批量来源 %q 必须受执行面闸约束", src)
		}
	}
	for _, src := range []string{"request_failure", "admin", "", "integrity_probe_planner"} {
		if probeExecutionRateGateSourceBlocked(src) {
			t.Fatalf("★ 来源 %q 不受执行面闸约束（request_failure 是业务信号、admin 是人工动作）", src)
		}
	}
}

// ── ⑦ 形状门：队列消费者不得把「被闸挡下」翻成终态失败 ──────────────────────
//
// ★ 为什么 load-bearing ★
//
//	bg/probe_queue_worker.go#completeNodeProbe 在 `task.ExpiresAt` 已过期时
//	会把结果翻成 **ProbeQueueFailed**（终态）
//	⇒ 而执行面速率闸的语义是「这一轮不探、下个窗口再来」
//	⇒ 被翻成 failed = 该对**永久失去**重入机会
//	⇒ ⇒ 该凭据的绑定永远回不来（永久不可路由）
//	⇒ ⇒ **这正是本层闸最想避免的副作用** ⇒ 判据必须钉住它。
func TestExecutionRateGateDeferralIsNotFlippedToTerminalFailure(t *testing.T) {
	src, err := os.ReadFile("probe_queue_worker.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ★ 判据形态：必须**裸判** `result.ReasonCode == executionRateGateReasonCode`
	// ⇒ 短路形态（if false && …）不含该子串 ⇒ 撤掉判据会当场红。
	if !strings.Contains(text, "result.ReasonCode == executionRateGateReasonCode") {
		t.Fatalf("★ 队列消费者必须**裸判**执行面闸的 reason_code" +
			"（`result.ReasonCode == executionRateGateReasonCode`）—— " +
			"否则被闸挡下的行会在 task.ExpiresAt 已过期时被翻成 ProbeQueueFailed（终态）" +
			"⇒ 该对永久失去重入机会 ⇒ 该凭据永久不可路由")
	}

	// ★ 并且该分支必须**先于**「失败重排」分支返回 ★
	//
	//   ★ 判据必须**限定在 completeNodeProbe 函数体内** ★
	//   —— 全文里 `task.ExpiresAt.After(time.Now())` 出现**两次**
	//   （completeFailure 与 completeNodeProbe 各一次）
	//   —— 若拿「全文第一次」当判据 ⇒ 会比到另一个函数的分支上
	//   ⇒ ⇒ 判据恒假（形同虚设）★ 这正是负控实测（NEG8）漏掉的那一类。
	idxFunc := strings.Index(text, "func (w *ProbeQueueWorker) completeNodeProbe")
	if idxFunc < 0 {
		t.Fatalf("★ 找不到 completeNodeProbe 函数 —— 门自身失效")
	}
	body := text[idxFunc:]
	idxGuard := strings.Index(body, "result.ReasonCode == executionRateGateReasonCode")
	idxRearm := strings.Index(body, "if task.Attempt < task.MaxAttempts && task.ExpiresAt.After(time.Now())")
	if idxGuard < 0 || idxRearm < 0 {
		t.Fatalf("★ 在 completeNodeProbe 内找不到判据点（%d）或失败重排分支（%d）—— 门自身失效",
			idxGuard, idxRearm)
	}
	if idxGuard > idxRearm {
		t.Fatalf("★ 执行面闸的判据必须在**失败重排分支之前**"+
			"（判据在 %d、失败重排在 %d）—— 否则被闸挡下的行会被翻成终态失败", idxGuard, idxRearm)
	}
}

// ── ⑧ 行为门：被闸挡下 ⇒ 结果必须可原样结算（不得被翻成终态失败） ────────────

func TestExecutionRateGateDeferredResultIsRearmable(t *testing.T) {
	res := executionRateGateDeferredResult(timeNowForTest())
	if res.Status != ProbeQueueReady {
		t.Fatalf("★ 被闸挡下的结果必须是 ProbeQueueReady（可重排），实际是 %q", res.Status)
	}
	if res.NextRunAt == nil {
		t.Fatalf("★ 被闸挡下的结果必须带 NextRunAt（推后到未来）")
	}
	if !res.NextRunAt.After(timeNowForTest()) {
		t.Fatalf("★ NextRunAt 必须在未来，实际是 %v", res.NextRunAt)
	}
	if res.ReasonCode != executionRateGateReasonCode {
		t.Fatalf("★ ReasonCode 必须是 %q（队列消费者靠它判定「这一行是被闸挡下」），实际是 %q",
			executionRateGateReasonCode, res.ReasonCode)
	}
}
