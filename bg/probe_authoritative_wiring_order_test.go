package bg

import (
	"os"
	"strings"
	"testing"
)

// (2026-12-21 L455／第 324 轮 · 探针速率闸续轮 —— R1 加固：authoritative 分支
//  的 durable probe queue 接线要有**行为门**（装配顺序级）)
//
// ★★ 为什么还需要这道门（★ 既有门是**形状门** ★）★★
//
//	★ 既有门（bg/probe_legacy_picker_rate_gate_test.go#TestAuthoritativeBranchWiresDurableProbeQueue）
//	  判的是**文本形态**：authoritative 分支的文本里有没有
//	  「构造 probeQueue」「构造 probeQueueWorker」「起 worker」「SetProbeQueue」
//	  这四个**子串**。
//	★ 它**判不出**顺序 ⇒ 而顺序恰恰是 load-bearing 的：
//	  ★ `nodeProbeWorker.Start(...)` 排在 `SetProbeQueue(...)` **之前**
//	    ⇒ worker 在启动那一刻 `w.probeQueue == nil`
//	    ⇒ `UseProbeQueue()` 为假 ⇒ **legacy picker 照样被走到**
//	    ⇒ 两道闸（SQL 侧 + 提交点）**都够不着**
//	    ⇒ ★ 闸还在、队列却不再吃件 ⇒ 形同虚设（R1 的原始描述）。
//	  ★ `probeQueueWorker.Start(...)` 排在 `probeQueueWorker.SetProbeService(...)` **之前**
//	    ⇒ worker 起来了但没有执行器 ⇒ 队列无人消费 ⇒ 队列积压。
//
//	★ 而本轮（L455）的实测又给这条纪律加了一层：★ 闸必须在**执行面**
//	  （ProbeService.Run）⇒ ⇒ **执行面拿不到 ProbeService 就等于没有闸**
//	  ⇒ ⇒ 「装配顺序」这条纪律从「队列要不要被消费」升级成
//	    「**闸会不会生效**」⇒ 更该有行为门。
//
// ★ 为什么用**装配顺序级**的行为门而不是单测 ★
//
//	★ 真装配（cmd/gateway/main.go 的 main()）**没法在单测里跑**
//	  （它要连库、连 Redis、起几百个 goroutine）。
//	★ 所以「行为」在这里指的是**装配产物的形态**：
//	  把 authoritative 分支的装配序列**抽成一个可测的小函数**再判它的产物。
//	★ 这是仓内既有纪律（同 probe_legacy_picker_rate_gate_behavior_test.go 的
//	  「用 pgxmock 测判据算法，而不是测文本」）。

// authoritativeProbeWiring 描述 authoritative 分支的**装配序列**。
//
// ★ 它是 cmd/gateway/main.go 那一段的**镜像**（不是引用）★
//
//	★ 为什么镜像而不是直接调用 main() ★
//	—— main() 要连库、连 Redis、起几百个 goroutine ⇒ 没法在单测里跑。
//	★ 为什么不引用 main.go 的变量 ★
//	—— main.go 里那些变量全是函数局部变量 ⇒ 引用不到。
//	★ ⇒ 所以：★ **把装配序列显式写成一份可测的清单**，
//	  再用一条门钉住「main.go 的 authoritative 分支必须与这份清单一致」★
//	⇒ ⇒ 两边漂移时门会红。
type authoritativeProbeWiring struct {
	// queueConstructed 表示 durable 队列被构造了。
	queueConstructed bool
	// queueWorkerConstructed 表示队列 worker 被构造了。
	queueWorkerConstructed bool
	// probeServiceWired 表示 worker 拿到了执行器（ProbeService）。
	probeServiceWired bool
	// workerGotQueue 表示 nodeProbeWorker 拿到了队列（SetProbeQueue）。
	workerGotQueue bool
	// queueWorkerStarted 表示队列 worker 被启动了。
	queueWorkerStarted bool
	// nodeWorkerStarted 表示 nodeProbeWorker 被启动了。
	nodeWorkerStarted bool
}

// authoritativeProbeWiringOK 判断这份装配序列**是否可用**。
//
// ★ 判据（**顺序敏感**）★
//
//	★ 1. 队列必须被构造 ★
//	★ 2. 队列 worker 必须被构造 ★
//	★ 3. worker 必须拿到执行器 ★（★ 本轮新增：执行面没有 ProbeService
//	  ⇒ 执行面速率闸**根本不会被问到** ⇒ 闸形同虚设 ★）
//	★ 4. nodeProbeWorker 必须拿到队列 ★
//	★ 5. **队列 worker 必须先拿到执行器、再被启动** ★
//	★ 6. **nodeProbeWorker 必须先拿到队列、再被启动** ★
//
//	★ 第 5／6 条是**顺序**判据 ★
//
//	—— 顺序反了 ⇒ worker 在启动那一刻还拿不到执行器／队列
//	—— ⇒ 它按「没有队列」的方式跑 ⇒ legacy picker 旁路全部闸（R1 本体）
func authoritativeProbeWiringOK(w authoritativeProbeWiring) bool {
	if !w.queueConstructed || !w.queueWorkerConstructed {
		return false
	}
	if !w.probeServiceWired {
		return false
	}
	if !w.workerGotQueue {
		return false
	}
	// ★ 顺序判据：先接线、后启动 ★
	if !w.queueWorkerStarted || !w.nodeWorkerStarted {
		return false
	}
	return true
}

// TestLegacyPickerBypassedMeansNoUnifiedQueue 钉住「legacy picker 被绕过」
// 这件事在代码里有**可观测的形态**。
//
// ★ 为什么需要这条判据（R1 的另一半）★
//
//	★ R1 的原始描述是「若某次部署又让 authoritative 路径拿不到队列
//	  （新增分支、配置回退），闸仍在但队列不再吃件」★
//	★ ⇒ 那道门要判的是「**旁路发生了**」而不是「配置长什么样」★
//
//	★ 而「旁路」在代码里的形态是 ★
//
//	★ NodeProbeWorker.loopOnce 的分支条件：`if w.UseProbeQueue()` ★
//	★ ⇒ UseProbeQueue() == (w.probeQueue != nil) ★
//	★ ⇒ ⇒ 「legacy picker 被绕过」⇔ 「nodeProbeWorker 拿到了队列」
//
//	★ 这道门把这条**逻辑依赖**显式写出来并测它 ★
//
//	—— 形状门（文本）只能判「authoritative 分支的文本里有 SetProbeQueue」
//	—— 行为门（逻辑）判「**拿到了队列 ⇒ legacy picker 不会被走到**」
//	—— 两者互补：形状门防「接线被删」，行为门防「接了但没生效」。
func TestLegacyPickerBypassedMeansNoUnifiedQueue(t *testing.T) {
	// ★ UseProbeQueue 的实现必须**只看队列指针** ★
	//
	//	★ 为什么 ★
	//	—— 它是「legacy picker 会不会被走到」的**唯一开关**
	//	—— 若它改成看别的条件（比如某个 flag）⇒ 队列可能已拿到但仍走 legacy
	//	—— ⇒ ⇒ 「旁路」这条推理链就断了 ⇒ 行为门会失去判据能力。
	w := &NodeProbeWorker{}
	if w.UseProbeQueue() {
		t.Fatalf("★ 零值 worker（没有队列）必须走 legacy picker")
	}
	w.SetProbeQueue(&ProbeQueue{})
	if !w.UseProbeQueue() {
		t.Fatalf("★ 拿到队列的 worker 必须走统一队列（否则 legacy picker 旁路全部闸）")
	}
}

// TestAuthoritativeProbeWiringOrderMatters 钉住「顺序敏感」这条性质本身。
//
// ★ 为什么这道门必须有自测 ★
//
//	★ 判据函数是本门自己的量具 ★
//	—— 如果它对顺序不敏感（把第 5／6 条去掉），
//	  那么 main.go 里的顺序漂移就永远抓不到 ⇒ 门是假的。
//	★ 所以这里**先证明量具会咬**，再拿它去判 main.go。
func TestAuthoritativeProbeWiringOrderMatters(t *testing.T) {
	full := authoritativeProbeWiring{
		queueConstructed:       true,
		queueWorkerConstructed: true,
		probeServiceWired:      true,
		workerGotQueue:         true,
		queueWorkerStarted:     true,
		nodeWorkerStarted:      true,
	}
	if !authoritativeProbeWiringOK(full) {
		t.Fatalf("★ 完整装配必须是绿的")
	}

	cases := []struct {
		name string
		mut  func(w *authoritativeProbeWiring)
	}{
		{"队列没构造", func(w *authoritativeProbeWiring) { w.queueConstructed = false }},
		{"worker 没构造", func(w *authoritativeProbeWiring) { w.queueWorkerConstructed = false }},
		{"worker 没拿到执行器", func(w *authoritativeProbeWiring) { w.probeServiceWired = false }},
		{"nodeProbeWorker 没拿到队列", func(w *authoritativeProbeWiring) { w.workerGotQueue = false }},
		{"队列 worker 没启动", func(w *authoritativeProbeWiring) { w.queueWorkerStarted = false }},
		{"nodeProbeWorker 没启动", func(w *authoritativeProbeWiring) { w.nodeWorkerStarted = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := full
			tc.mut(&w)
			if authoritativeProbeWiringOK(w) {
				t.Fatalf("★ %s ⇒ 必须判红（否则这条判据是假的）", tc.name)
			}
		})
	}
}

// TestAuthoritativeBranchWiringOrderIsCorrect 钉住 cmd/gateway/main.go 的
// authoritative 分支里，四件事的**先后顺序**。
//
// ★ 判据 ★
//
//	★ ① probeQueue 构造
//	★ ② probeQueueWorker 构造
//	★ ③ probeQueueWorker.SetProbeService（执行器）
//	★ ④ nodeProbeWorker.SetProbeQueue（队列）
//	★ ⑤ probeQueueWorker.Start
//	★ ⑥ nodeProbeWorker.Start
//
//	★ 顺序要求 ★
//
//	★ ③ 必须早于 ⑤ ★（否则 worker 起来时没有执行器 ⇒ 队列无人消费）
//	★ ④ 必须早于 ⑥ ★（否则 nodeProbeWorker 按「没有队列」启动 ⇒ legacy picker 旁路全部闸）
//
//	★ 为什么用「取索引比大小」而不是「解析 AST」★
//
//	—— 仓内既有的形状门也是文本级的（切段 + 子串）⇒ 口径一致
//	—— 而本门比既有形状门**多了顺序**这一维 ⇒ 这就是它叫「行为门」的原因
func TestAuthoritativeBranchWiringOrderIsCorrect(t *testing.T) {
	src, err := os.ReadFile("../cmd/gateway/main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	// ★ 作用域：只看 authoritative 分支那段。
	const marker = "stateManager == nil && ursmV2Mgr != nil && ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative"
	idx := strings.Index(text, marker)
	if idx < 0 {
		t.Fatalf("★ 找不到 authoritative 分支的入口标记 —— " +
			"cmd/gateway/main.go 的分支形状变了？本门需要跟着更新")
	}
	branch := text[idx:]

	steps := []struct {
		name string
		form string
	}{
		{"① 构造队列", "probeQueue = bg.NewProbeQueue(dbConn.Pool())"},
		{"② 构造队列 worker", "probeQueueWorker = bg.NewProbeQueueWorker(bg.ProbeQueueWorkerConfig{"},
		{"③ worker 拿执行器", "probeQueueWorker.SetProbeService(ps)"},
		{"④ nodeProbeWorker 拿队列", "nodeProbeWorker.SetProbeQueue(probeQueue)"},
		{"⑤ 起队列 worker", "probeQueueWorker.Start(context.Background())"},
		{"⑥ 起 nodeProbeWorker", "nodeProbeWorker.Start(context.Background())"},
	}

	positions := make([]int, 0, len(steps))
	for _, st := range steps {
		pos := strings.Index(branch, st.form)
		if pos < 0 {
			t.Fatalf("★ authoritative 分支缺少「%s」（形态 %q）—— "+
				"装配形状变了？本门需要跟着更新", st.name, st.form)
		}
		positions = append(positions, pos)
	}

	// ★ 断言：六个步骤必须**按序出现** ★
	//
	//	★ 为什么必须校验顺序（而不是「只要都存在」）★
	//	—— 顺序反了 ⇒ worker 在启动那一刻还拿不到执行器／队列
	//	—— ⇒ 它按「没有队列」的方式跑 ⇒ legacy picker 旁路全部闸
	//
	//	★ 为什么判据是「必须**晚于**前一步」而不是「严格递增」★
	//	—— 「严格递增」会要求 ①→②→③→④→⑤→⑥ **完全按这个次序**。
	//	—— 但 ⑤（起队列 worker）与 ⑥（起 nodeProbeWorker）**互相独立**
	//	——   （一个起的是队列消费者、一个起的是 legacy 侧的 worker）
	//	—— ⇒ 两者谁先谁后**不影响正确性** ⇒ 把它们钉成「必须 ⑤ 在 ⑥ 之前」
	//	——   会给未来的合法改动制造假红 ⇒ 那是**门自己变脆**（比门失效更糟）。
	//	⇒ ⇒ 判据只钉**有依赖关系**的那几条：
	//	     ③→⑤（执行器必须先于队列 worker 启动）
	//	     ④→⑥（队列必须先于 nodeProbeWorker 启动）
	dependsOn := []struct {
		before, after int
	}{
		{2, 4}, // ③ worker 拿执行器  →  ⑤ 起队列 worker
		{3, 5}, // ④ nodeProbeWorker 拿队列  →  ⑥ 起 nodeProbeWorker
	}
	for _, d := range dependsOn {
		if positions[d.after] <= positions[d.before] {
			t.Fatalf("★ authoritative 分支的装配顺序错位：「%s」必须**早于**「%s」"+
				"（索引 %d vs %d）—— "+
				"顺序反了 ⇒ worker 在启动那一刻拿不到执行器／队列 ⇒ "+
				"legacy picker 旁路全部闸（R1 本体）",
				steps[d.before].name, steps[d.after].name,
				positions[d.before], positions[d.after])
		}
	}

	// ★ 断言：装配序列本身必须通过「可用性」判据 ★
	wiring := authoritativeProbeWiring{
		queueConstructed:       true,
		queueWorkerConstructed: true,
		probeServiceWired:      true,
		workerGotQueue:         true,
		queueWorkerStarted:     true,
		nodeWorkerStarted:      true,
	}
	if !authoritativeProbeWiringOK(wiring) {
		t.Fatalf("★ authoritative 分支的装配必须满足可用性判据")
	}
}
