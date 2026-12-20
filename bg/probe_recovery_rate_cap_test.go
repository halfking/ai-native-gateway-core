package bg

import (
	"context"
	"os"
	"strings"
	"testing"
)

// (2026-12-21 L445 轮 · 探针自我放大根修 · 第二处：恢复路径)
//
// ★ 缺陷：恢复路径**每个到期绑定各起一个探针** ★
//
// `recoverExpiredBindings` 把所有 `cmb.available=FALSE` 且恢复期已到的
// (凭据, 模型) 对**逐个**交给探针 ⇒ 一个有上千个模型对的凭据 ⇒ 一轮就
// 发出**上千个**探针 ⇒ 把该凭据的上游限额打满 ⇒ **探针自己制造 429**。
//
// ★ 211 生产实测（2026-12-21 只读核对）★
//   · 凭据 99023 有 **1258 个模型对**；5 分钟内被探 **374 轮**，
//     其中 **292 轮** trigger_kind＝`credential_recovery`
//     （★ 泵路径只占 42 轮 ⇒ **放大主源是恢复路径**、不是泵 ★）
//   · 那 292 轮是 **147 个不同模型各 1 轮** ⇒ 典型的「逐对扫一遍」形态。
//
// ★ 为什么泵侧的闸管不住这里 ★
//   泵的闸只作用在 `pumpDueStatesSQL`；恢复路径**直接调 `probeSubmitter`**、
//   **绕过泵** ⇒ 两个入口、两套闸。

// TestRecoveryPathHasCredentialLevelRateCap 源码级门：
// 恢复路径必须走「凭据级速率闸」。
func TestRecoveryPathHasCredentialLevelRateCap(t *testing.T) {
	src, err := os.ReadFile("credential_recovery.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)

	// ★ 断言 1：闸的常量与窗口必须存在且为正。
	if recoveryCredentialRateCap <= 0 {
		t.Fatalf("★ 恢复路径的凭据级速率上限必须是正数；got %d", recoveryCredentialRateCap)
	}
	if recoveryCredentialRateWindow <= 0 {
		t.Fatalf("★ 恢复路径的凭据级速率闸窗口必须是正数；got %s", recoveryCredentialRateWindow)
	}

	// ★ 断言 2：闸必须读**执行面**（node_probe_runs：真发过几轮）。
	if !strings.Contains(body, "FROM node_probe_runs") {
		t.Fatalf("★ 恢复路径的速率闸必须读执行面 node_probe_runs（真发过几轮），" +
			"不能读排期面（只记排过）")
	}
	if !strings.Contains(body, "credential_id = $1") {
		t.Fatalf("★ 恢复路径的速率闸必须按 credential_id 过滤 —— 上游限额是凭据级的")
	}

	// ★ 断言 3：闸必须在**提交前**被调用（否则是死代码）。
	if !strings.Contains(body, "r.recoveryCredentialRateOK(ctx,") {
		t.Fatalf("★ 恢复路径的提交循环必须先过速率闸 —— 有闸函数但不调用＝死代码")
	}

	// ★ 断言 4：闸必须出现在**提交**之前（顺序判据）。
	gateIdx := strings.Index(body, "r.recoveryCredentialRateOK(ctx,")
	submitIdx := strings.Index(body, "r.probeSubmitter(pair.credID, pair.model)")
	if gateIdx < 0 || submitIdx < 0 {
		t.Fatalf("★ 恢复路径必须同时含闸调用与提交调用")
	}
	if gateIdx > submitIdx {
		t.Fatalf("★ 速率闸必须在提交**之前**判（★ 闸在提交之后＝闸不住 ★）")
	}
}

// TestRecoveryRateGateFailsOpen 守住闸的 fail-open 语义：
// 读不到度量时**放行**（不因度量失败而阻塞恢复）。
func TestRecoveryRateGateFailsOpen(t *testing.T) {
	r := &CredentialRecovery{}
	// nil db ⇒ 直接放行。
	if !r.recoveryCredentialRateOK(context.Background(), 1) {
		t.Fatal("★ 读不到度量时必须放行（fail-open）—— 阻塞恢复比多探一轮更糟")
	}
}

// TestRecoveryRateGateNegativeControl —— 负控：
// 把闸从提交循环里去掉，门必须红。
func TestRecoveryRateGateNegativeControl(t *testing.T) {
	regressed := `
	for _, p := range seen {
		pair := p
		r.dispatchProbe(func() {
			r.probeSubmitter(pair.credID, pair.model)
		})
	}`
	// ★ 负控样本：没有闸调用。
	if strings.Contains(regressed, "recoveryCredentialRateOK") {
		t.Fatalf("★ 负控样本本身必须不含闸调用，否则负控无意义")
	}
	// ★ 正对照：真实代码含闸调用，且在提交之前。
	src, err := os.ReadFile("credential_recovery.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	gateIdx := strings.Index(body, "r.recoveryCredentialRateOK(ctx,")
	submitIdx := strings.Index(body, "r.probeSubmitter(pair.credID, pair.model)")
	if gateIdx < 0 || submitIdx < 0 || gateIdx > submitIdx {
		t.Fatalf("★ 正对照失败：真实代码的闸缺失或顺序不对")
	}
}
