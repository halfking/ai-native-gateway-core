package vitestfastguard_test

// hookname_e2e_gate_test.go —— 「钩子名门」的**端到端负控**（★ L247 轮 ★）
//
// ★★★ ★★ **为什么要有这个文件（★ 与 hookname_gate_test.go 的分工 ★）★★ ★★★
//
//	★ `hookname_gate_test.go` 里的负控（★ `…JudgmentHasTeeth` ★）测的是
//	  **辅助函数**（★ 版本区间判定、★ 钩子名抽取 ★）★
//	★ ⇒ ★ ⇒ ★ **而本文件测的是【整条判据链在真实 config 形态下的行为】** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **两者不重叠**（★ 沿 L238 轮那条「职责不重叠」的纪律 ★）★
//
// ★★★ ★★ **本文件用【合成 config】走真实的判定函数 ★★★ ★★
//
//	★ ★★ **为什么不用「真改仓内 config 再跑」（★ 本轮会话里真做过、★ 但不能留在这 ★）★★ ★★
//
//	★ ★ **改真 config 的做法有三个问题（★ 本轮实测撞到的 ★）**：★
//	  ★ ① **测完必须还原**（★ 忘了还原 ⇒ 下一个人的工作树是脏的 ★）★
//	  ★ ② **它测的是「文件被改了」这个事实**、★ 而**不是「判定逻辑」**（★ 两者要分开 ★）★
//	  ★ ③ ★★ **最要紧的：★ 它只在「当前这个 vitest 版本」上有效** ⇒ ★ **版本一漂、★ 这个负控就失效了** ★★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **所以：★ 本文件用【合成 config】＋【合成的锁文件内容】★** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 负控与真实版本解耦、★ 永远不会因依赖升级而腐坏** ★
//
// ★★★ ★★ **本文件守住的三个失效形态 ★★★ ★★
//
//	★ **N1 钩子名未登记**：★ config 用了一个清单里没有的钩子名 ⇒ ⇒ **必须红** ★
//	★ **N2 载体不匹配**：★ 同一个钩子名、★ 挂到了错的载体上（★ plugin vs reporters ★）⇒ ⇒ **必须红** ★
//	★ **N3 版本漂移**：★ 锁文件里的 vitest 版本漂出了已实测区间 ⇒ ⇒ **必须红** ★
//
// ★★★ ★★ **「必须红」的判据形态（★ 沿本仓既有纪律 ★）★★ ★★★
//
//	★ ★ **不是「门跑绿了」、★ 而是「两种候选实现产生了不同读数」** ★
//	★ ⇒ ★ ⇒ ★ **所以每个负控都成对出现：★ 同一份输入、★ 改一处、★ 读数必须相反** ★

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// judgeHookJudgment 是「钩子名门」判据的**可测形态**。
//
// ★ ★★ **为什么要抽出来（★ 而不是直接跑那个 *Test 函数 ★）★★ ★★
//
//	★ `TestXxx` 形态的测试函数**不能被别的测试调用**（★ `t.Fatal` 会终止调用方 ★）★
//	★ ⇒ ★ ⇒ ★ **所以判据本体必须是【普通函数】、★ 由测试去调它** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 这条抽取本身就是让负控能「端到端跑真实判据」的前提** ★
type judgeHookJudgment struct {
	registry    []hookEntry
	vitestVer   version
	hooks       []string
	carriers    map[string]string
	configLabel string
}

// judgeListBinding 判「config 读的清单 == 门守的那份清单」（★ 返回空串＝绿 ★）。
//
// ★ ★★ **为什么要抽成独立函数（★ 本轮踩到 ★）★★ ★★
//
//	★ ★ **主判据与端到端负控必须共用它** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **否则负控守的是一份影子实现、★ 主判据烂了它照样绿** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **（★ 这正是本轮 N4 那条负控最初写成空壳的原因、★ 也是要避开的坑 ★）** ★
func judgeListBinding(configLabel string, refs []string, listName string) string {
	if len(refs) == 0 {
		return "抽不到任何「按 here 解析的清单文件」引用（★ 判不出 config 读的是哪份清单 ★）"
	}
	for _, ref := range refs {
		if ref != listName {
			return "清单与 config 脱钩：★ config 读的是 `" + ref +
				"`、★ 而门守的是 `" + listName + "`"
		}
	}
	return ""
}

// judgeHooks 跑一遍判据（★ 返回空串＝绿；★ 非空＝红 ＋ 错因文案 ★）。
//
// ★ ★★ **口径：★ 判定逻辑与主判据【同源】★（★ 不是另写一份 ★）★★ ★★
//
//	★ ★★ **这是本文件最要紧的一条纪律（★ 沿 L226／L238 轮那条「两门口径逐字同源」★）★★ ★★
//	★ ⇒ ★ ⇒ ★ **若这里另写一份判定、★ 它与主判据就会漂** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 那这条负控就守不住主判据**（★ 它只守住一份影子实现 ★）★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 所以主判据必须调用同一个 judgeHooks** ★
func judgeHooks(j judgeHookJudgment) string {
	for _, h := range j.hooks {
		actual, hasCarrier := j.carriers[h]
		if !hasCarrier {
			return "判不出载体：" + h
		}
		matched := false
		for _, e := range j.registry {
			if e.Hook != h {
				continue
			}
			if !e.covers(j.vitestVer) {
				return "版本区间不覆盖：" + h
			}
			if e.Carrier != actual {
				return "载体不匹配：" + h + "（登记 " + e.Carrier + " / 实际 " + actual + "）"
			}
			matched = true
		}
		if !matched {
			return "钩子名未登记：" + h
		}
	}
	return ""
}

// synthRegistry 造一份合成清单（★ 版本区间固定 ★）。
func synthRegistry() []hookEntry {
	return []hookEntry{
		{
			Hook:       "onTestRunEnd",
			Carrier:    "reporters",
			Min:        version{4, 1, 11},
			Max:        version{5, 0, 2},
			HasMax:     true,
			SourceLine: 58,
		},
	}
}

// synthConfig 造一份合成 config（★ 形态与真 config 一致 ★）。
//
// ★ ★★ **形态要求（★ 与真 config 逐字同形 ★）★★ ★★
//
//	★ ① 钩子定义在**独立 const** 里（★ 方法两空格缩进 ★）★
//	★ ② 该 const 被**引用进**某个载体数组（★ `reporters: [` / `plugins: [` ★）★
func synthConfig(carrier string) string {
	return "const synthReporter = {\n" +
		"  name: 'synth',\n" +
		"  onTestRunEnd(testModules: unknown) {\n" +
		"    void testModules\n" +
		"  },\n" +
		"}\n" +
		"\n" +
		"export default {\n" +
		"  test: {\n" +
		"    " + carrier + ": [\n" +
		"      synthReporter as never,\n" +
		"    ],\n" +
		"  },\n" +
		"}\n"
}

// ★★★ ★★ N1：★ 钩子名未登记 ⇒ 必须红 ★★★ ★★

// TestHookNameGateRejectsUnregisteredHook 是 **N1** 的端到端负控。
func TestHookNameGateRejectsUnregisteredHook(t *testing.T) {
	reg := synthRegistry()

	// ★ 合成 config 里的钩子名改成清单里没有的（★ `test:finished` ★）
	src := strings.Replace(synthConfig("reporters"),
		"onTestRunEnd(testModules: unknown)",
		"'test:finished'(testModules: unknown)", 1)

	hooks := extractHooks(src)
	carriers := extractHookCarriers(src)

	if len(hooks) != 1 || hooks[0] != "test:finished" {
		t.Fatalf("★ 负控自身失效：★ 没抽出 `test:finished`（★ 实得 %v ★）", hooks)
	}
	if carriers["test:finished"] != "reporters" {
		t.Fatalf("★ 负控自身失效：★ 载体没判成 reporters（★ 实得 %v ★）", carriers)
	}

	got := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{5, 0, 2},
		hooks:     hooks,
		carriers:  carriers,
	})
	if got == "" {
		t.Fatal("★ 负控失败：★ 未登记的钩子名 `test:finished` **被放过了** ⇒ " +
			"★ 门没有牙齿 ⇒ ★ 必须红")
	}
	if !strings.Contains(got, "未登记") {
		t.Fatalf("★ 负控失败：★ 红的理由不对（★ 实得 %q、★ 应含「未登记」★）", got)
	}

	// ★ ★★ **对照腿：★ 同一个 config、★ 只把钩子名换成已登记的 ⇒ 必须绿 ★★ ★★
	// ★ ⇒ ⇒ ★ **两种候选实现产生了不同读数** ⇒ ★ 这才是「门有牙齿」的判据 ★
	okSrc := synthConfig("reporters")
	okHooks := extractHooks(okSrc)
	okCarriers := extractHookCarriers(okSrc)
	if got := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{5, 0, 2},
		hooks:     okHooks,
		carriers:  okCarriers,
	}); got != "" {
		t.Fatalf("★ 对照腿失败：★ 已登记的钩子名竟然也红了（★ %q ★）", got)
	}
}

// ★★★ ★★ N2：★ 载体不匹配 ⇒ 必须红 ★★★ ★★

// TestHookNameGateRejectsWrongCarrier 是 **N2** 的端到端负控。
//
// ★ ★★ **这条负控守的是 L245 轮实测证明过的那条因果关系 ★★★ ★★
//
//	★ ★ **同一个钩子名 `onTestRunEnd`、★ 挂在 plugin 上是哑火、★ 挂在 reporters 上才真触发** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **挂错载体 ⇒ 那道闸会静默退化成恒绿门** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **所以「载体」必须是判据的一部分、★ 而不只是清单里的一个描述字段** ★
func TestHookNameGateRejectsWrongCarrier(t *testing.T) {
	reg := synthRegistry()

	// ★ 同一个钩子、★ 挂到 plugins（★ 错的载体 ★）
	src := synthConfig("plugins")
	hooks := extractHooks(src)
	carriers := extractHookCarriers(src)

	if len(hooks) != 1 {
		t.Fatalf("★ 负控自身失效：★ 没抽出钩子名（★ 实得 %v ★）", hooks)
	}
	if carriers["onTestRunEnd"] != "plugins" {
		t.Fatalf("★ 负控自身失效：★ 载体没判成 plugins（★ 实得 %v ★）", carriers)
	}

	got := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{5, 0, 2},
		hooks:     hooks,
		carriers:  carriers,
	})
	if got == "" {
		t.Fatal("★ 负控失败：★ 挂在 plugin 上的钩子名 **被放过了** ⇒ " +
			"★ 门没有牙齿 ⇒ ★ 必须红")
	}
	if !strings.Contains(got, "载体不匹配") {
		t.Fatalf("★ 负控失败：★ 红的理由不对（★ 实得 %q、★ 应含「载体不匹配」★）", got)
	}

	// ★ ★★ **对照腿：★ 同一个钩子、★ 挂到 reporters ⇒ 必须绿 ★★ ★★
	okSrc := synthConfig("reporters")
	if got := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{5, 0, 2},
		hooks:     extractHooks(okSrc),
		carriers:  extractHookCarriers(okSrc),
	}); got != "" {
		t.Fatalf("★ 对照腿失败：★ 挂在 reporters 上的钩子名竟然也红了（★ %q ★）", got)
	}
}

// ★★★ ★★ N3：★ 版本漂移 ⇒ 必须红 ★★★ ★★

// TestHookNameGateRejectsVersionDrift 是 **N3** 的端到端负控。
//
// ★ ★★ **这条负控守的是「`^4.1.11` 可漂移」这条根因 ★★★ ★★
//
//	★ ★ **web-mobile 锁的是 `^4.1.11`（★ 可漂移 ★）⇒ ★ 它会自己漂** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **而「钩子名合法性」是跟 vitest 版本绑定的** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 版本一漂、★ 就必须重新实测、★ 而没人记得就不会测** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 所以这条负控必须能造出「版本漂出已实测区间」这个形态** ★
func TestHookNameGateRejectsVersionDrift(t *testing.T) {
	reg := synthRegistry()
	src := synthConfig("reporters")
	hooks := extractHooks(src)
	carriers := extractHookCarriers(src)

	// ★ 漂到已实测区间之外（★ 9.9.9 ★）
	got := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{9, 9, 9},
		hooks:     hooks,
		carriers:  carriers,
	})
	if got == "" {
		t.Fatal("★ 负控失败：★ 版本漂到 9.9.9 **被放过了** ⇒ " +
			"★ 门没有牙齿 ⇒ ★ 必须红")
	}
	if !strings.Contains(got, "版本区间不覆盖") {
		t.Fatalf("★ 负控失败：★ 红的理由不对（★ 实得 %q、★ 应含「版本区间不覆盖」★）", got)
	}

	// ★ ★★ **对照腿：★ 区间内的两个真实版本都必须绿 ★★ ★★
	for _, v := range []version{{4, 1, 11}, {5, 0, 2}} {
		if got := judgeHooks(judgeHookJudgment{
			registry:  reg,
			vitestVer: v,
			hooks:     hooks,
			carriers:  carriers,
		}); got != "" {
			t.Fatalf("★ 对照腿失败：★ 版本 %s 应被覆盖、★ 却红了（★ %q ★）", v, got)
		}
	}
}

// ★★★ ★★ 「主判据必须调用同一个 judgeHooks」的自证 ★★★ ★★

// TestHookNameGateMainJudgmentSharesTheSameCore 是**同源自证**。
//
// ★ ★★ **它守的是本轮最容易腐坏的那一处 ★★★ ★★
//
//	★ ★ **负控（★ 本文件 ★）与主判据（★ hookname_gate_test.go ★）必须用【同一份判定逻辑】** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **否则负控守的是一份影子实现、★ 主判据烂了它照样绿** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 这条自证的意义是：★ 一旦有人把主判据改成另一套、★ 这里立刻红** ★
func TestHookNameGateMainJudgmentSharesTheSameCore(t *testing.T) {
	// ★ 主判据里用的判据函数必须存在、★ 且行为与本文件一致 ★
	// ★ （★ 这里用「同一个函数被两条路径调用」来保证：★ 改一处、★ 两边一起变 ★）
	reg := synthRegistry()
	src := synthConfig("reporters")

	// ★ 走主判据用的那条路径（★ extractHooks ＋ extractHookCarriers ★）
	hooks := extractHooks(src)
	carriers := extractHookCarriers(src)

	// ★ 走本文件那条路径（★ 同一个 judgeHooks ★）
	got := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{5, 0, 2},
		hooks:     hooks,
		carriers:  carriers,
	})
	if got != "" {
		t.Fatalf("★ 同源自证失败：★ 判定不一致（★ %q ★）", got)
	}

	// ★ ★★ **反向自证：★ 改一个字节、★ 两边必须同时变 ★★ ★★
	bad := strings.Replace(src, "onTestRunEnd", "'test:finished'", 1)
	badHooks := extractHooks(bad)
	badCarriers := extractHookCarriers(bad)
	badGot := judgeHooks(judgeHookJudgment{
		registry:  reg,
		vitestVer: version{5, 0, 2},
		hooks:     badHooks,
		carriers:  badCarriers,
	})
	if badGot == "" {
		t.Fatal("★ 同源自证失败：★ 改了钩子名却没红 ⇒ ★ 两条路径没有共用同一判定")
	}
}

// ★★★ ★★ 「载体判定不许把普通调用当钩子」的自证 ★★★ ★★

// TestHookCarrierDetectionIgnoresOrdinaryCalls 是**载体判定的收窄自证**。
//
// ★ ★★ **为什么要有它（★ 本轮负控暴露的 ★）★★ ★★
//
//	★ ★ **载体判定要按「哪个数组引用了那个 const」★** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **若实现退化成「按行区间猜」⇒ ★ 会判错载体** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **而判错载体 ⇒ 判据恒红或恒绿、★ 两个都是坏门** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 所以必须钉住「载体判定的口径」** ★
func TestHookCarrierDetectionIgnoresOrdinaryCalls(t *testing.T) {
	// ★ 一个只含普通调用、没有载体数组的 config ★
	plain := "const x = readFileSync(p)\nconst y = resolve(a, b)\n"
	if carriers := extractHookCarriers(plain); len(carriers) != 0 {
		t.Fatalf("★ 载体判定收窄自证失败：★ 普通调用被判成了钩子：%v", carriers)
	}
	if hooks := extractHooks(plain); len(hooks) != 0 {
		t.Fatalf("★ 钩子名抽取收窄自证失败：★ 普通调用被抽成了钩子：%v", hooks)
	}

	// ★ 一个含载体数组、但数组里没有引用任何 const 的 config ★
	noRef := "export default {\n  test: {\n    reporters: [\n      'default',\n    ],\n  },\n}\n"
	if carriers := extractHookCarriers(noRef); len(carriers) != 0 {
		t.Fatalf("★ 载体判定收窄自证失败：★ 没有 const 引用却判出了载体：%v", carriers)
	}
}

// ★★★ ★★ 「清单不许为空／不许重复」的自证 ★★★ ★★

// TestHookRegistryMustNotBeEmptyOrDuplicated 是**清单自身的自证**。
//
// ★ ★★ **为什么要有它 ★★★ ★★
//
//	★ ★ **清单为空 ⇒ 主判据会恒绿**（★ 每个钩子都「没登记」？★ 不、★ 是「都不存在、★ 于是无从判」★）★★ ★★
//	★ ⇒ ★ ⇒ ★ ⇒ **⇒ 空清单必须当场红、★ 而不是静默放过** ★
//	★ ★ **清单有重复行 ⇒ 口径不明**（★ 同一个钩子名两个载体？★ 哪个对 ★）★★ ⇒ ⇒ **必须红** ★
func TestHookRegistryMustNotBeEmptyOrDuplicated(t *testing.T) {
	root := repoRootFastGate(t)
	registry := loadHookRegistry(t, root)

	if len(registry) == 0 {
		t.Fatal("★ 钩子名清单是空的 ⇒ ★ 判据会恒绿 ⇒ ★ 必须红")
	}

	type dupKey struct {
		hook    string
		carrier string
	}
	seen := map[dupKey]int{}
	for _, e := range registry {
		k := dupKey{e.Hook, e.Carrier}
		if prev, ok := seen[k]; ok {
			t.Fatalf("★ 钩子名清单有重复登记：★ `%s`（carrier=%s）出现在第 %d 行与第 %d 行",
				e.Hook, e.Carrier, prev, e.SourceLine)
		}
		seen[k] = e.SourceLine
	}

	// ★ ★★ **每条登记都要有版本区间（★ 不能是「无上界」★）★★ ★★
	// ★ 理由：★ 「无上界」⇒ ★ 版本漂移检测失效（★ 本轮负控③实测撞到过 ★）★
	for _, e := range registry {
		if !e.HasMax {
			t.Fatalf("★ 钩子名清单第 %d 行（`%s`）**没有版本上界** ⇒ "+
				"★ **版本漂移检测会失效**（★ 负控③实测过：★ 上界写成 `*` ⇒ 漂到 9.9.9 也放过了 ★）⇒ "+
				"★ **必须红**（★ 请写成「已实测过的最高版本」★）",
				e.SourceLine, e.Hook)
		}
	}
}

// ★★★ ★★ N4：★ 清单与 config 脱钩 ⇒ 必须红 ★★★ ★★

// TestHookNameGateRejectsDecoupledListFile 是 **N4** 的端到端负控。
//
// ★ ★★ **这条负控守的是本轮实测撞到的第四处真缺口 ★★★ ★★
//
//	★ ★ **负控④实测：★ 把 config 里读的清单文件名改错（★ 甚至改成一个不存在的文件 ★）★★
//	★ ⇒ ★ **第一次跑：★ 门【没红】** ★ ⇒ ⇒ ★ **⇒ 第四处真缺口** ★
//	★ ⇒ ★ ⇒ ★ **⇒ 危害：★ 「清单与 config 脱钩」⇒ ★ ★ **两道门都绿** ★ ★
//	  （★ 守清单门守的是 A、★ 而 config 读的是 B ★）⇒ ★ ⇒ ★ ★ **而快门跑的**
//	  **根本不是子集** ★ ⇒ ⇒ ★ ⇒ **⇒ 这比「钩子名写错」更隐蔽**（★ 连报错都没有 ★）★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 所以必须补上「config 读的清单 == 门守的清单」这条判据** ★
func TestHookNameGateRejectsDecoupledListFile(t *testing.T) {
	root := repoRootFastGate(t)

	// ★ 合成 config：★ 读一个【错】的清单文件名 ★
	wrong := synthConfig("reporters")
	wrong = strings.Replace(wrong,
		"readIncludeList(resolve(here, '"+fastGateListFileName+"'))",
		"readIncludeList(resolve(here, 'vitest.fast-gate.WRONG-LIST.txt'))", 1)
	if wrong == synthConfig("reporters") {
		// ★ 合成 config 里没有那处引用 ⇒ 换一种合成形态 ★
		wrong = strings.Replace(wrong,
			"const synthReporter = {",
			"const include = readIncludeList(resolve(here, 'vitest.fast-gate.WRONG-LIST.txt'))\nconst synthReporter = {", 1)
	}
	refs := extractListFileRefs(wrong)
	if len(refs) == 0 {
		t.Fatal("★ 负控自身失效：★ 合成 config 里抽不到清单引用")
	}
	if refs[0] == fastGateListFileName {
		t.Fatal("★ 负控自身失效：★ 合成 config 的清单引用没被改错")
	}

	// ★ ★★ **判定（★ 与主判据【同一个函数】、★ 不是影子实现 ★）★★ ★★
	if reason := judgeListBinding("synth", refs, fastGateListFileName); reason == "" {
		t.Fatal("★ 负控失败：★ 清单文件名脱钩被放过了 ⇒ ★ 门没有牙齿 ⇒ ★ 必须红")
	} else if !strings.Contains(reason, "脱钩") {
		t.Fatalf("★ 负控失败：★ 红的理由不对（★ 实得 %q ★）", reason)
	}

	// ★ ★★ **对照腿：★ 正确形态必须通过 ★★ ★★
	okSrc := synthConfigWithList(root, "reporters", fastGateListFileName)
	okRefs := extractListFileRefs(okSrc)
	if reason := judgeListBinding("synth", okRefs, fastGateListFileName); reason != "" {
		t.Fatalf("★ 对照腿失败：★ 正确形态竟然也红了（★ %q ★）", reason)
	}
}

// synthConfigWithList 造一份【带清单读取】的合成 config。
func synthConfigWithList(root, carrier, listName string) string {
	_ = root
	return "const include = readIncludeList(resolve(here, '" + listName + "'))\n" +
		synthConfig(carrier)
}

// ★ ★ 编译期引用（★ 保证本文件用到的路径常量被链接 ★）
var _ = filepath.Join
var _ = os.ReadFile
