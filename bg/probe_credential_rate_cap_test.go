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

	// ★ 断言 2：闸必须按 credential_id 分组计数（并按 credential_id 关联回候选行）。
	//   ★ 2026-12-21（12h 审计轮 · F1）：形态从「逐行相关子查询」改成
	//   「两个带 GROUP BY 的 CTE ＋ LEFT JOIN」—— 代价与候选行数解耦。
	//   ⇒ 门继续钉住「分组 + 关联」这两个性质，但**不再钉住子查询形态**。
	if !strings.Contains(sql, "GROUP BY npr.credential_id") {
		t.Fatalf("★ 速率闸必须按凭据分组计数 —— 上游限额是凭据级的，对级闸管不住")
	}
	if !strings.Contains(sql, "pr.credential_id = nps.credential_id") {
		t.Fatalf("★ 速率闸的聚合结果必须按 credential_id 关联回候选行")
	}

	// ★ 断言 2b：闸的计数必须是**一次性聚合**，不得退回逐行相关子查询。
	//   逐行相关子查询的代价是 O(候选行数 × 扫描行数)，而泵查询只有 10s 超时、
	//   超时即整轮丢弃 ⇒ 该形态可能让泵直接停摆。
	if strings.Contains(sql, "SELECT COUNT(*) FROM node_probe_runs npr") {
		t.Fatalf("★ 速率闸不得退回逐行相关子查询（代价随候选行数放大）—— " +
			"必须用 CTE 聚合一并按 credential_id 关联")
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

	// ★ 断言 4b：★ 「已入队未执行」的计数必须有**占用上界** ★
	//   ★ 2026-12-21（12h 审计轮 · F1）：ReviveExpiredReady 会无限复活
	//     attempt < max_attempts 的 'ready' 行（只续 TTL、不置 expired）
	//   ⇒ 无上界的计数会让僵尸行把某凭据的闸**永久压成假**
	//   ⇒ 该凭据的到期探测被永久跳过、恢复路径永久 defer ⇒ 凭据永久不可路由。
	if !strings.Contains(sql, "npq.expires_at > now()") {
		t.Fatalf("★ 「已入队未执行」的计数必须带占用上界（expires_at > now()）—— " +
			"否则被复活的僵尸 'ready' 行会把某凭据的闸永久压成假")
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

// TestProbeRateGatesCountQueuedNotYetRun 守住「闸是硬上限」这条性质。
//
// ★ 2026-12-21（L445 轮 · 第二版）★
//
// ★ 为什么补这条门 ★
// 第一版闸只数 node_probe_runs（**已发**的轮数）⇒ ★ 同一窗口内可以
// 「先放 20 个、它们还没跑完、再放 20 个」⇒ ★ 实测出现 **30 轮/分钟**的尖峰
// ⇒ ★ 闸不是硬上限 ★
//
// ★ 修法：把 credential_probe_queue 里 status IN ('ready','running') 的行
// **一并计入** ⇒ 「已发 ＋ 已排」才是真实占用 ⇒ 窗口内总占用 ≤ 闸值。
func TestProbeRateGatesCountQueuedNotYetRun(t *testing.T) {
	for _, rel := range []string{"node_probe.go", "credential_recovery.go"} {
		src, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", rel, err)
		}
		body := string(src)
		if !strings.Contains(body, "credential_probe_queue") {
			t.Fatalf("★ %s 的速率闸必须把 credential_probe_queue 里 "+
				"status IN ('ready','running') 的行一并计入 —— 只数 node_probe_runs "+
				"会让同一窗口内「放满又放满」、闸形同虚设", rel)
		}
		if !strings.Contains(body, "'ready', 'running'") {
			t.Fatalf("★ %s 的速率闸必须同时计入 ready 与 running 两种在途状态", rel)
		}
	}
}
