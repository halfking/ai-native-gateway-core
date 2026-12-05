package admin

import (
	"os"
	"strings"
	"testing"
)

// liveStreamReplayOrderGate —— 2026-12-05「请求阶段树/实时流数据查询审计」轮新增门。
//
// # 这道门钉的是什么
//
// `LiveStreamSSEHub.replay()` 是实时流首帧的 **DB 兜底回放窗**
// （Redis 不可用时走这条路）。它必须返回**回放窗内最新的 N 条**请求，
// 再按时间升序交给前端渲染（首帧要求 oldest → newest）。
//
// # 为什么需要这道门（真实缺陷，已修）
//
// 原查询是 `ORDER BY rl.ts ASC … LIMIT $1` ⇒ LIMIT 作用在**升序**上 ⇒
// 取到的是回放窗里**最旧**的 N 条。2h 窗口内只要请求数超过 limit：
//
//   ✗ 首帧显示两小时前的旧请求；
//   ✗ **当前正在发生的请求被丢弃**；
//   ✗ ⇒ 实时视图的「统计及时性」与「准确性」双失，且恰好在 Redis 降级
//     （运维最需要看画面的时刻）发生。
//
// # 为什么是源码级门
//
// 这条查询要真库才有意义，而真库门在本仓属于「需要 DSN 的一次性库」类，
// 成本高且不稳定。而缺陷的**判据本身**是「LIMIT 配的是什么序」——
// 这是纯源码事实 ⇒ 用源码级门钉住，成本为零、每次 CI 必跑。
//
// ★ 并且门自带**负控**：同一套判据对着「改回 ASC」的合成体必须判红
//   （否则这道门自己就成了永远绿的装饰）。

const liveStreamSSEHubSource = "live_stream_sse.go"

// liveStreamReplayBody 抽取 admin/live_stream_sse.go 里 `replay` 方法的源码体。
func liveStreamReplayBody(t *testing.T) string {
	t.Helper()

	src, err := os.ReadFile(liveStreamSSEHubSource)
	if err != nil {
		t.Fatalf("read %s: %v", liveStreamSSEHubSource, err)
	}
	text := string(src)

	const marker = "func (h *LiveStreamSSEHub) replay("
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("%s must define replay()", liveStreamSSEHubSource)
	}
	// 取到下一个顶层 func 为止。
	rest := text[start+1:]
	next := strings.Index(rest, "\nfunc ")
	if next < 0 {
		return text[start:]
	}
	return text[start : start+1+next]
}

// checkLiveStreamReplayOrder 判定一个 replay 函数体是否满足「取最新 N 条 + 反转回升序」。
// 抽成独立函数是为了让负控能对着合成体复用同一套判据。
//
// ★ 判据跑在**剥掉注释之后**的源码上（复用包内既有的 stripGoLineComments，
//
//	见 turns_filter_options_test.go）：判据是纯文本包含，而注释里经常要
//	**引用**被判据的那些字面量（例如「ASC 才是 canonical 次序口径」这句话
//	本身写着 ORDER BY rl.ts ASC）⇒ 不剥注释的话门会因为自己的说明文字恒红。
//	仓内对这条坑有既成结论：「纯文本判据会把注释当成 DDL ⇒ 门恒红 ⇒
//	门被关掉 ⇒ 真缺陷没人管」（见 db/work_type_request_logs_guard_test.go）。
func checkLiveStreamReplayOrder(body string) (ok bool, reasons []string) {
	code := stripGoLineComments(body)
	if !strings.Contains(code, "ORDER BY rl.ts DESC") {
		reasons = append(reasons, "回放查询必须按 rl.ts DESC 取「最新 N 条」"+
			"（LIMIT 配 ASC 会取到最旧 N 条 ⇒ 当前请求被丢弃）")
	}
	if strings.Contains(code, "ORDER BY rl.ts ASC") {
		reasons = append(reasons, "回放查询里不该再出现 ORDER BY rl.ts ASC（那是缺陷本身）")
	}
	if !strings.Contains(code, "rl.request_id DESC") {
		reasons = append(reasons, "次序键必须带上 rl.request_id（同一毫秒多条时的次序抖动）")
	}
	// 反转：把 DESC 取回的切片翻回时间升序（首帧 oldest → newest 渲染口径）。
	if !strings.Contains(code, "out[i], out[j] = out[j], out[i]") {
		reasons = append(reasons, "回放结果必须在 Go 侧反转回时间升序"+
			"（首帧渲染口径是 oldest → newest）")
	}
	return len(reasons) == 0, reasons
}

func TestLiveStreamReplayTakesNewestRowsAndRestoresAscendingOrder(t *testing.T) {
	body := liveStreamReplayBody(t)

	ok, reasons := checkLiveStreamReplayOrder(body)
	if !ok {
		for _, r := range reasons {
			t.Error(r)
		}
		t.Fatal("live stream replay 必须在「取最新 N 条」与「按时间升序渲染」之间成立")
	}
}

// TestLiveStreamReplayOrderGateNegativeControl —— 负控：把判据对着「改回 ASC」的
// 合成体跑一遍，必须判红。防止这道门自己变成永远绿的装饰。
func TestLiveStreamReplayOrderGateNegativeControl(t *testing.T) {
	broken := `func (h *LiveStreamSSEHub) replay(ctx context.Context) ([]LiveRequest, error) {
	query := ` + "`" + `
		SELECT rl.request_id FROM request_logs_with_current_month rl
		WHERE rl.ts >= NOW() - INTERVAL '2 hours'
		ORDER BY rl.ts ASC
		LIMIT $1
	` + "`" + `
	return nil, nil
}`

	ok, reasons := checkLiveStreamReplayOrder(broken)
	if ok {
		t.Fatal("负控失败：改回 ORDER BY rl.ts ASC 的回放查询竟然被判为合格 ⇒ 判据本身失效")
	}
	if len(reasons) == 0 {
		t.Fatal("负控失败：判红时必须给出理由")
	}
	t.Logf("负控按预期判红，理由：%v", reasons)
}
