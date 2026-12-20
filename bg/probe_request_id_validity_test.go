package bg

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/requestdetail"
)

// 2026-12-20（211 日志取证轮）：探针 request_id 必须能被
// requestdetail 接受，否则该次探针的请求详情整条抓取失败。
//
// ★ 211 在役 24h 内 28 次
//
//	「requestdetail: capture failed / requestdetail: invalid request_id」
//
//	根因：requestdetail 的 safeRequestIDPattern 要求**每个分隔符后必须跟
//	一个字母数字**（禁止连续分隔符），而 sanitizeModelForID 会产出两类违规：
//	  ① 模型名含 `//`、`/-/` 等 ⇒ 分隔符连排；
//	  ② out[:40] 截断切在分隔符上，再拼 `-a{attempt}` ⇒ 出现 `--`。
//
// ★ 本用例把「生成的 id 一定能过校验」钉成不变式，并覆盖
//	211 现场出现过的真实形态。

func TestProbeRequestIDAlwaysPassesRequestDetailValidation(t *testing.T) {
	ts := time.Unix(0, 1797703061031638234)

	models := []string{
		// 211 现场形态：多级斜杠 + 截断
		"community/sharktide/inference/port-ai/kimi",
		// 分隔符连排
		"a//b",
		"x/-/y",
		"vendor__model",
		"a..b",
		// 尾部/首部分隔符
		"trailing-",
		"-leading",
		"_both_",
		// 超长（触发 40 字符截断，且切点可能落在分隔符上）
		"0123456789012345678901234567890123456789",
		"aaaaaaaaaa-bbbbbbbbbb-cccccccccc-dddddddddd-eeeeeeeeee",
		// 非 ASCII / 特殊字符
		"模型/glm-5.3",
		"model with spaces",
		"model@v1#tag",
		// 边界
		"",
		"-",
		"///",
	}

	for _, model := range models {
		for _, attempt := range []int{0, 1, 451} {
			for _, ok := range []bool{true, false} {
				id := buildProbeRequestID(99023, model, attempt, ok, ts)
				if err := requestdetail.ValidateRequestID(id); err != nil {
					t.Errorf("probe request_id 被 requestdetail 拒绝（model=%q attempt=%d ok=%t）: id=%q err=%v",
						model, attempt, ok, id, err)
				}
			}
		}
	}
}

// 反向钉住：requestdetail 的校验确实会拒绝旧实现产出的形态，
// 确保本用例不是恒真（判据自证）。
func TestRequestDetailRejectsAdjacentSeparators(t *testing.T) {
	for _, id := range []string{
		"probe-direct-c1-ma__b-a1-fail-1797703061031638234",
		"probe-direct-c1-mabc--a1-fail-1797703061031638234",
	} {
		if err := requestdetail.ValidateRequestID(id); err == nil {
			t.Fatalf("前提不成立：%q 竟然通过了校验，本组用例失去判别力", id)
		}
	}
}
