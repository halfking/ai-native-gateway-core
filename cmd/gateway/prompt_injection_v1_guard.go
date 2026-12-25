package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/promptinjection"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/secret"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// T-06（2026-12-25）：v1 输入侧提示词注入防护的装配与总闸。
//
// 总闸 env：LLM_GATEWAY_PROMPT_INJECTION_ENFORCE（默认关；非法值按关处理并告警）。
//   - 关：main 不构造 detector、不装配 guard ⇒ v1 路径零行为变更；
//   - 开：v1 路径对最后一条 user 文本运行 promptinjection.Detector；
//     是否阻断由租户 prompt_injection_policies.detection_mode 决定
//     （enforce + 动作 block/reject ⇒ Blocked=true ⇒ 403）；
//     guard 自身报错按 fail-closed（403）处理。
//
// 回滚：关闭总闸即可。
const promptInjectionEnforceEnvKey = "LLM_GATEWAY_PROMPT_INJECTION_ENFORCE"

// promptInjectionEnforceEnabledFromLookup 解析总闸（可注入 lookup 便于测试）。
func promptInjectionEnforceEnabledFromLookup(lookup func(string) (string, bool)) bool {
	raw, ok := lookup(promptInjectionEnforceEnvKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return false
	}
	enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		slog.Warn("prompt_injection: invalid enforce switch value; staying OFF",
			"env", promptInjectionEnforceEnvKey, "value", raw)
		return false
	}
	return enabled
}

// promptInjectionEnforceEnabled 读取进程 env 总闸。
func promptInjectionEnforceEnabled() bool {
	return promptInjectionEnforceEnabledFromLookup(os.LookupEnv)
}

// v1PromptInjectionDetector 是 guard 依赖的最小检测器接口
// （*promptinjection.Detector 实现；测试可注入桩）。
type v1PromptInjectionDetector interface {
	DetectAndLog(ctx context.Context, tenantID, requestID, sessionKey, input, clientIP, userAgent string) (*promptinjection.DetectionResult, error)
}

// promptInjectionV1Guard 把检测器适配为 streaming.PromptInjectionGuard。
type promptInjectionV1Guard struct {
	detector v1PromptInjectionDetector
}

func (g *promptInjectionV1Guard) InspectPrompt(ctx context.Context, req streaming.PromptInjectionRequest) (streaming.PromptInjectionResult, error) {
	requestID := req.RequestID
	if strings.TrimSpace(requestID) == "" {
		// prompt_injection_detections.request_id 是 NOT NULL；取不到客户端 id
		// 时用占位而非空串（与 hooks/promptinjection 的既有口径一致）。
		requestID = "unknown-request"
	}
	result, err := g.detector.DetectAndLog(ctx, req.TenantID, requestID, req.SessionKey, req.Input, req.ClientIP, req.UserAgent)
	if err != nil {
		return streaming.PromptInjectionResult{}, err
	}
	if result == nil {
		return streaming.PromptInjectionResult{}, nil
	}
	return streaming.PromptInjectionResult{
		Blocked:     result.Blocked,
		RiskLevel:   result.RiskLevel,
		ActionTaken: result.ActionTaken,
		Score:       result.Score,
		Categories:  result.Categories,
	}, nil
}

// newV1PromptInjectionGuard 构造 v1 输入防护 guard。
//
// 判官端点信任策略与 v2 的 PI 检测器同源：Bank Profile 下判官端点必须同
// 信任域（loopback/内网/白名单），否则解析器显式报错（策略 fail_closed 时
// 阻断，否则按策略降级）。
func newV1PromptInjectionGuard(
	db *sql.DB,
	keyring *secret.Keyring,
	fernetKey []byte,
	collector *promptinjection.ErrorCollector,
	bankActive bool,
	trustedHosts []string,
) (*promptInjectionV1Guard, error) {
	detector, err := promptinjection.NewDetector(db)
	if err != nil {
		return nil, err
	}
	detector.SetLLMEngineResolver(
		newPIEngineResolver(db, keyring, fernetKey).SetJudgeTrustPolicy(bankActive, trustedHosts))
	if collector != nil {
		detector.SetErrorCollector(collector)
	}
	return &promptInjectionV1Guard{detector: detector}, nil
}

// piJudgeEndpointTrustError 是 PI 判官端点信任策略的纯函数检查（便于单测）。
// Bank Profile 下端点不在同信任域 ⇒ 返回显式错误；默认 Profile 恒 nil。
func piJudgeEndpointTrustError(bankActive bool, baseURL string, trustedHosts []string) error {
	if !bankActive {
		return nil
	}
	if seckernel.IsSameTrustDomainEndpoint(baseURL, trustedHosts) {
		return nil
	}
	return fmt.Errorf("pi judge endpoint is not in the same trust domain under bank profile; "+
		"use a loopback/internal endpoint or list the host in %s", seckernel.TrustedJudgeHostsEnvKey)
}
