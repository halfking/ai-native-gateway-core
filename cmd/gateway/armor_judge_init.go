package main

import (
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/security/armor"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// T-06（2026-12-25）：Armor 判官装配闸 —— Bank Profile 下判官必须同信任域。
//
// 背景：ARMOR_JUDGE_ENDPOINT 可以配置为任意第三方 OpenAI 兼容端点；按设计
// 「银行 Profile 下，判官只能使用同信任域模型，或关闭」。同信任域口径由
// security/kernel.IsSameTrustDomainEndpoint 统一判定：loopback + 内网私有地址
// + 显式白名单（LLM_GATEWAY_TRUSTED_JUDGE_HOSTS）。
//
// 默认 Profile 不施加该限制（既有行为零变更）。
// 被策略禁用时回落到可辨识的 unconfigured 判官（judge_model='unconfigured'，
// 不是安全通过结论）。

// bankProfileActiveForJudgeTrust 用唯一 Bank env 解析器（security/kernel/config.go）
// 判断本进程是否处于 Bank 口径。解析失败按 Bank 处理（fail-closed），避免一个
// 拼写错误把第三方判官静默放回来。
func bankProfileActiveForJudgeTrust() bool {
	active, err := seckernel.BankProfileActiveFromEnv()
	if err != nil {
		slog.Error("bank profile env parse failed; treating judge trust policy as Bank (fail-closed)",
			"error", err)
		return true
	}
	return active
}

// armorJudgeInitResult 是 buildArmorJudge 的结果。
type armorJudgeInitResult struct {
	Judge                 armor.Judge
	DisabledByTrustPolicy bool
	InitErr               error
}

// buildArmorJudge 按 env 三件套构造 Armor 判官，并施加 Bank 同信任域闸。
//   - 三件套不全 ⇒ unconfigured judge（既有行为）；
//   - Bank 下端点不同信任域 ⇒ 禁用判官（unconfigured judge + DisabledByTrustPolicy）；
//   - NewHTTPJudge 失败 ⇒ unconfigured judge + InitErr（既有回退）。
func buildArmorJudge(endpoint, model, apiKey string, bankActive bool, trustedHosts []string) armorJudgeInitResult {
	if endpoint == "" || model == "" || apiKey == "" {
		return armorJudgeInitResult{Judge: armor.NewUnconfiguredJudge()}
	}
	if bankActive && !seckernel.IsSameTrustDomainEndpoint(endpoint, trustedHosts) {
		return armorJudgeInitResult{
			Judge:                 armor.NewUnconfiguredJudge(),
			DisabledByTrustPolicy: true,
		}
	}
	j, err := armor.NewHTTPJudge(armor.HTTPOptions{
		BaseURL: endpoint,
		Model:   model,
		APIKey:  apiKey,
	})
	if err != nil {
		return armorJudgeInitResult{Judge: armor.NewUnconfiguredJudge(), InitErr: err}
	}
	return armorJudgeInitResult{Judge: j}
}
