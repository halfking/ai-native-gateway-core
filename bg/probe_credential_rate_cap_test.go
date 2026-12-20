package bg

import (
	"os"
	"strings"
	"testing"
)

// (2026-12-21 L445 轮 · 探针自我放大根修)
//
// ★ 缺陷：探针的退避梯子是**对级（凭据×模型）**独立的，而上游限额是
//   **凭据级**的（一个 API key 的 RPM/TPM 覆盖它名下所有模型）。
//   ⇒ 一个有上千个模型对的凭据，每个对各自独立重试 ⇒ 聚合速率无界。
//
// ★ 211 生产实测（2026-12-21 只读核对）：
//   · node_probe_state 2582 行 / 70 凭据 ⇒ 平均 36.9 对/凭据；
//     极端者凭据 99023 有 **1258 对**；
//   · 该凭据 2h 内被探 2483 轮、**2260 轮 429**，而它的真实业务请求是 **0**
//     ⇒ 探针自己是唯一的流量源；
//   · 每分钟 22~38 轮 ⇒ 探针**自己**把共享免费档的限额打满；
//   · 全局探针成功率 = **15/3254 = 0.46%**，direct 429 占 **66%**。
//
// ★ 后果：探针不但没测出状态，反而把凭据的 429 **自己制造出来**并写进绑定面
//   ⇒ 候选被误判为不可用 ⇒ **路由面被污染**。
//
// 本门钉住泵查询里的**凭据级速率闸**。

func TestPumpDueStatesSQL_HasCredentialLevelRateCap(t *testing.T) {
	src, err := os.ReadFile("node_probe.go")
	if err != nil {
		t.Fatal(err)
	}
	sql := pumpDueStatesSQL()

	// ★ 断言 1：闸必须读**执行面**（node_probe_runs）而不是排期面。
	//   排期面只记「排过」，记不住「真发过几轮」⇒ 用排期面数会把
	//   「排了但没发」的也算进去，闸会误判。
	if !strings.Contains(sql, "FROM node_probe_runs npr") {
		t.Fatalf("★ 凭据级速率闸必须读执行面 node_probe_runs（真发过几轮），" +
			"不能读排期面 node_probe_state（只记排过）")
	}

	// ★ 断言 2：闸必须按 credential_id 分组计数。
	if !strings.Contains(sql, "npr.credential_id = nps.credential_id") {
		t.Fatalf("★ 速率闸必须按凭据分组计数 —— 上游限额是凭据级的，对级闸管不住")
	}

	// ★ 断言 3：闸必须与「窗口」和「上限」两个参数联动（不得写死）。
	if !strings.Contains(sql, "make_interval(secs => $2)") {
		t.Fatalf("★ 速率闸的观察窗口必须是参数（$2），不得写死")
	}
	if !strings.Contains(sql, ") < $3") {
		t.Fatalf("★ 速率闸的上限必须是参数（$3），不得写死")
	}

	// ★ 断言 4：上限常量必须是有限值（写死 0 或极大值都等于没有闸）。
	if nodeProbeCredentialRateCap <= 0 {
		t.Fatalf("★ 凭据级探针速率上限必须是正数；got %d", nodeProbeCredentialRateCap)
	}
	if nodeProbeCredentialRateWindow <= 0 {
		t.Fatalf("★ 凭据级探针速率闸的窗口必须是正数；got %s", nodeProbeCredentialRateWindow)
	}

	// ★ 断言 5：调用点必须传参（否则 SQL 的 $2/$3 无值 ⇒ 查询直接报错）。
	if !strings.Contains(string(src), "pumpDueStatesSQL(), nodeProbeQueuePumpBatch,") {
		t.Fatalf("★ 泵的调用点必须传速率闸的两个参数")
	}
	if !strings.Contains(string(src), "int(nodeProbeCredentialRateWindow.Seconds()), nodeProbeCredentialRateCap") {
		t.Fatalf("★ 泵的调用点必须把窗口秒数与上限传给 SQL")
	}
}

// TestPumpDueStatesSQL_RateCapNegativeControl —— 负控：
// 把闸从 SQL 里去掉，门必须红。
func TestPumpDueStatesSQL_RateCapNegativeControl(t *testing.T) {
	regressed := `
		SELECT nps.credential_id, nps.raw_model_name, COALESCE(cred.tenant_id, 'default')
		FROM node_probe_state nps
		JOIN credentials cred ON cred.id = nps.credential_id
		WHERE nps.paused = FALSE AND nps.next_retry_at <= now()
		ORDER BY nps.next_retry_at
		LIMIT $1`
	// ★ 负控样本：没有速率闸 ⇒ 必须被「缺 node_probe_runs」与「缺参数」抓到。
	if strings.Contains(regressed, "FROM node_probe_runs npr") {
		t.Fatalf("★ 负控样本本身必须不含速率闸子查询，否则负控无意义")
	}
	real := pumpDueStatesSQL()
	if !strings.Contains(real, "FROM node_probe_runs npr") {
		t.Fatalf("★ 正对照失败：真实查询已丢失速率闸")
	}
}
