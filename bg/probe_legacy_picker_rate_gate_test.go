package bg

import (
	"os"
	"strings"
	"testing"
)

// (2026-12-21 L451 轮 · 探针自我放大根修 —— authoritative 分支漏装 durable probe queue)
//
// ★ 缺陷形状：★ 凭据级探针速率闸有**两道**，但**两道都长在队列路径上**：
//   ① L445 轮的 SQL 侧闸 ＝ bg/node_probe.go#pumpDueStatesSQL（泵查询）；
//   ② L448 轮的提交点闸 ＝ bg/node_probe.go#submitViaQueueSource（入队点）。
//   ⇒ 而**取件面有两条**：队列路径（pumpDueStatesToQueue → 队列）与
//     **legacy picker**（drainDue → cycle → pickDueAtomically）。
//   ⇒ legacy picker **两道闸都够不着** ⇒ 凭据级上限对它无效。
//
// ★ 211 生产实测（2026-12-21 11:0x–11:4x CST，只读核对）：
//   · 凭据 99023：node_probe_state 1256 行、其中 **651 行已到期**
//     （next_retry_at <= now()）⇒ legacy picker 每次 tick 都能挑到活；
//   · 10 分钟窗口内该凭据被探 **299 轮**（闸值 20 轮/5min ⇒ 超约 7.4 倍），
//     逐分钟读数 8~67 轮；
//   · 其中 trigger_kind=request_failure **160 轮** —— ★ 而同窗口业务侧
//     对该凭据的真实请求是 **0**（request_logs_with_current_month 共 120 行、
//     credential_id=99023 的 0 行）⇒ 「request_failure」与事实不符；
//   · ★ 时间相关 join 佐证：这 160 轮**没有对应的队列行**
//     （credential_probe_queue 里 source=request_failure 的最后一条停在
//     2026-11-07）⇒ ⇒ 它们**不是队列路径产出的** ⇒ **legacy picker 产出**。
//
// ★ 为什么 legacy picker 会「被走到」：★ authoritative URSM v2 模式下
//   stateManager==nil ⇒ 装 probeQueue 的整块（cmd/gateway/main.go 的
//   `if stateManager != nil`）**一行都不执行** ⇒ probeQueue==nil
//   ⇒ authoritative 分支的 mirror 装配守卫
//   `if probeQueueWorker != nil && probeQueue != nil` **整块被跳过**
//   ⇒ w.probeQueue==nil ⇒ UseProbeQueue()==false ⇒ 走 legacy picker。
//
// 本门钉住三件事：
//   ① legacy picker 必须有**凭据级速率闸**（且读执行面，不是排期面）；
//   ② legacy picker 的审计 trigger_kind 必须是 `periodic`（排期复检）
//      而不是 `request_failure`（业务信号）—— 否则归因失真 + 闸被豁免；
//   ③ authoritative 分支必须**补装** durable probe queue（否则上面两道都白上）。

// ── ① legacy picker 的凭据级速率闸 ────────────────────────────────────────────

func TestLegacyPickerHasCredentialLevelRateGate(t *testing.T) {
	src, err := os.ReadFile("node_probe.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ★ 断言 1：闸的判据必须读**执行面** node_probe_runs（真发过几轮），
	//   不能只读排期面 node_probe_state（只记「排过」）。
	if !strings.Contains(text, "FROM node_probe_runs") {
		t.Fatalf("★ legacy picker 的凭据级速率闸必须读执行面 node_probe_runs" +
			"（真发过几轮），不能只读排期面 node_probe_state（只记排过）")
	}

	// ★ 断言 2：必须并上「已入队未执行」的量 ⇒ 「已发 ＋ 已排」才是真实占用
	//   ⇒ 窗口内总占用 ≤ 闸值 ⇒ 真硬上限（与 L445 轮第二版同纪律）。
	if !strings.Contains(text, "status IN ('ready', 'running')") {
		t.Fatalf("★ legacy picker 的凭据级速率闸必须并上「已入队未执行」的量" +
			"（credential_probe_queue 的 ready/running 行）⇒ 否则窗口内可" +
			"「先放 20 个、还没跑完、再放 20 个」⇒ 闸不是硬上限")
	}

	// ★ 断言 3：闸必须在**取件路径**上被问到（cycle / pickDueAtomically 段），
	//   而不是只定义不使用。
	//
	//   ★ 判据形态：必须是**裸调用** `!w.legacyPickerCredentialRateOK(ctx, credID)`
	//   ⇒ 任何 `if false && …` / `if <const> {` 形态的短路都**不含**该子串
	//   ⇒ 撤掉闸（改成常量假）会当场红。
	if !strings.Contains(text, "!w.legacyPickerCredentialRateOK(ctx, credID)") {
		t.Fatalf("★ legacy picker 的取件路径必须**裸问**凭据级速率闸" +
			"（`!w.legacyPickerCredentialRateOK(ctx, credID)`）—— 只定义不调用" +
			"等于没有闸；短路形态（if false && …）同样等于没有闸")
	}

	// ★ 断言 4：读不到时必须**放行**（fail-open）⇒ 度量失败不阻塞恢复。
	//   与 L445 轮 SQL 侧闸、credential_recovery 的闸同一口径。
	if !strings.Contains(text, "legacy picker rate gate read failed, allowing probe") {
		t.Fatalf("★ legacy picker 的闸读不到时必须放行（fail-open）—— " +
			"把度量失败当成拒绝会阻塞恢复")
	}
}

// ── ② legacy picker 的 trigger_kind 归因 ────────────────────────────────────

func TestLegacyPickerTriggerKindIsPeriodicNotRequestFailure(t *testing.T) {
	src, err := os.ReadFile("node_probe.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ★ 断言：legacy picker 调 runOne 时必须传 `periodic`。
	//
	//   ★ 为什么：legacy picker 取的是**到期的 node_probe_state 行**
	//   （排期复检），不是业务失败 ⇒ 审计行记 `request_failure` 与事实不符
	//   ⇒ 211 实测里 160 轮「request_failure」探针对应的业务请求是 **0**。
	//   ★ 后果有二：① 看板/审计归因失真；② `request_failure` 在
	//   probeSourceIsBulk 里**被豁免**于凭据级闸 ⇒ 「业务信号不挡」这条
	//   纪律被一条**根本不是业务信号**的流量绕开。
	//
	// ★ 为什么记 periodic 而不是新增枚举：node_probe_runs 的 trigger_kind
	//   CHECK 约束（迁移 536）不允许新增值，而 periodic 已在枚举内
	//   ⇒ 复用它零迁移、零审计断档。
	if strings.Contains(text, `w.runOne(ctx, credID, model, "", trigger)`) {
		t.Fatalf("★ legacy picker 不得再把 triggerKind 传空串 —— " +
			"空串会在 runOne 内默认成 `request_failure`，把排期复检误标成" +
			"业务信号（211 实测：160 轮「request_failure」对应的业务请求是 0）")
	}
	if !strings.Contains(text, `w.runOne(ctx, credID, model, "periodic", trigger)`) {
		t.Fatalf("★ legacy picker 的 runOne 必须传 triggerKind=\"periodic\"" +
			"（排期复检口径，与队列路径的泵同一口径）")
	}
}

// ── ③ authoritative 分支必须补装 durable probe queue ─────────────────────────

func TestAuthoritativeBranchWiresDurableProbeQueue(t *testing.T) {
	src, err := os.ReadFile("../cmd/gateway/main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ★ 作用域：只看 authoritative 分支那段（`stateManager == nil && … ModeAuthoritative`）。
	//
	// ★ 为什么必须切段：★ site 1（`if stateManager != nil`）里**也有**同样的
	//   构造调用 ⇒ 全文件文本匹配**分不出**「authoritative 分支补了没有」
	//   ⇒ 负控（把 authoritative 的构造短路掉）不会红 ⇒ 门是假的。
	// ⇒ 判据必须落在 authoritative 分支**自己的那段文本**上。
	const marker = "stateManager == nil && ursmV2Mgr != nil && ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative"
	idx := strings.Index(text, marker)
	if idx < 0 {
		t.Fatalf("★ 找不到 authoritative 分支的入口标记 —— " +
			"cmd/gateway/main.go 的分支形状变了？本门需要跟着更新")
	}
	branch := text[idx:]

	// ★ 断言 1：authoritative 分支必须**构造** probeQueue。
	//
	//   ★ 缺陷：装 probeQueue 的整块被包在 `if stateManager != nil` 里，
	//   而 authoritative 模式按设计没有 stateManager ⇒ 队列从未被构造
	//   ⇒ mirror 装配的守卫 `probeQueue != nil` 整块被跳过
	//   ⇒ w.probeQueue==nil ⇒ 走 legacy picker（无闸 + 归因失真）。
	//
	// ★ 判据形态：必须命中**构造调用本身** `probeQueue = bg.NewProbeQueue(dbConn.Pool())`
	//   ⇒ 任何「把构造条件短路掉」的改动（if false && …）都**不含**该子串
	//   ⇒ 负控当场红。
	if !strings.Contains(branch, "probeQueue = bg.NewProbeQueue(dbConn.Pool())") {
		t.Fatalf("★ authoritative 分支必须**构造** durable probe queue —— " +
			"probeQueue 只在 `if stateManager != nil` 里构造，而 authoritative " +
			"模式没有 stateManager ⇒ 队列为 nil ⇒ legacy picker 旁路了两道闸")
	}
	if !strings.Contains(branch, "probeQueueWorker = bg.NewProbeQueueWorker(bg.ProbeQueueWorkerConfig{") {
		t.Fatalf("★ authoritative 分支必须构造 probe_queue_worker —— " +
			"只有队列没有 worker ⇒ 无人消费 ⇒ 队列积压")
	}
	// ★ 断言 2：必须**起** queue worker —— 队列建了没人消费同样是不工作。
	if !strings.Contains(branch, "probeQueueWorker.Start(context.Background())") {
		t.Fatalf("★ authoritative 分支必须起 probe_queue_worker —— " +
			"队列建了没人消费 ⇒ 探针队列积压 ⇒ 等于没修")
	}
	// ★ 断言 3：authoritative 分支的 worker 必须**拿到队列**
	//   （SetProbeQueue）—— 否则它照样走 legacy picker。
	if !strings.Contains(branch, "nodeProbeWorker.SetProbeQueue(probeQueue)") {
		t.Fatalf("★ authoritative 分支的 nodeProbeWorker 必须 SetProbeQueue —— " +
			"拿不到队列 ⇒ UseProbeQueue()==false ⇒ 走 legacy picker（无闸）")
	}
}
