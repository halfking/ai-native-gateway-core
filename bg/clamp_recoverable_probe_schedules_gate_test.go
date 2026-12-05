package bg

import (
	"strings"
	"testing"
)

// clampRecoverableProbeSchedulesGate —— 2026-12-05「211 生产实测 · 探测状态不更新」轮新增门。
//
// # 缺陷（211 生产实况）
//
// `clampRecoverableProbeSchedulesSQL` 是把「排期过远的可恢复失败」拉回恢复 SLA 的兜底。
// 它的可恢复错误码清单里**没有** `queue_submit_failed` ⇒
//
//	queue_submit_failed = 探针任务**没能提交进队列**（系统侧失败，不是上游故障）
//	                   ⇒ 100% 可恢复，重排一次即可；
//	⇒ 但它不在清单里 ⇒ 该错误码的 node_probe_state 行永远不会被拉回；
//
//	211 实测（2026-12-05 05:1x）：62 行落在这个错误码，其中 59 行 next_retry_at
//	已过期却没人复检；其中 5 行自 2026-11-28 22:13 起就卡住 ⇒ **状态一周多没更新过**。
//
// # 为什么要门
//
// 这份清单是**纯文本**常量，加一个错误码很容易、漏一个错误码很难被发现
// （漏了不会报错、只会「状态悄悄不更新」）⇒ 用门把「可恢复错误码必须覆盖
// 系统侧提交失败」这条约定钉死。

func TestClampRecoverableProbeSchedulesCoversQueueSubmitFailure(t *testing.T) {
	sql := clampRecoverableProbeSchedulesSQL()

	if !strings.Contains(sql, "queue_submit_failed") {
		t.Error("clampRecoverableProbeSchedulesSQL 的可恢复清单必须包含 queue_submit_failed —— " +
			"它是**系统侧**的探针提交失败（不是上游故障）⇒ 100% 可恢复；" +
			"漏了它 ⇒ 该错误码的行永远不会被拉回重试（211 实测：62 行卡住、5 行自 2026-11-28 起不更新）")
	}

	// 反向对照：永久停泊的错误码仍必须被排除在外（它们重探治不好）。
	for _, permanent := range []string{"http_404", "http_410", "model_not_served"} {
		if !strings.Contains(sql, permanent) {
			t.Errorf("可恢复清单的反向对照：永久停泊错误码 %q 应当仍被排除在清单之外", permanent)
		}
	}
}
