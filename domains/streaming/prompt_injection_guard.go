package streaming

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/security/armor"
)

// T-06（2026-12-25）：v1 输入侧提示词注入防护的「可阻断」接入点。
//
// 口径（owner 问卷自动选定的推荐项，超时未答；可随时改）：
//   - 总闸：全局 env LLM_GATEWAY_PROMPT_INJECTION_ENFORCE（默认关）。关 ⇒
//     不装配 guard（h.promptInjectionGuard == nil）⇒ v1 行为逐字节不变；
//   - 阻断判定：租户 prompt_injection_policies.detection_mode（detection_mode
//     =enforce 时检测器才会给出 Blocked=true）⇒ 网关按 Blocked 返回 403；
//   - 判官不可用/超时（guard 返回 error）：总闸已开 ⇒ fail-closed（403）。
//     回滚 = 关闭总闸（不需要写库、不需要重启以外的操作）。
//
// 递归防护：判官自己发出的请求（Armor 判官 / PI LLM 判官 / PI 分析器）不再
// 进入输入防护，避免判官端点指向网关自身时无限递归（与 Armor 标记头同款）。

const (
	// piJudgeRequestMarkerHeader 由 domains/promptinjection 的 LLM 判官在出站
	// 请求上设置（PIJudgeRequestMarkerHeader，值 "1"）。
	piJudgeRequestMarkerHeader = "X-Llmgw-Pi-Judge"
	// piAnalyzerRequestMarkerHeader 由 PI 分析器的网关客户端设置。
	piAnalyzerRequestMarkerHeader = "X-Llmgw-Pi-Analyzer"
	// promptInjectionGuardTimeout 限制单次 v1 输入防护求值的延迟上界。
	promptInjectionGuardTimeout = 5 * time.Second
)

// PromptInjectionRequest 是 v1 输入防护传给 guard 的最小元数据集合。
// 实现方不得把 Input 原文写进日志或审计的自由文本字段。
type PromptInjectionRequest struct {
	TenantID   string
	RequestID  string
	SessionKey string
	ClientIP   string
	UserAgent  string
	Input      string
}

// PromptInjectionResult 是 guard 的判定结果（只含元数据）。
type PromptInjectionResult struct {
	Blocked     bool
	RiskLevel   string
	ActionTaken string
	Score       int
	Categories  []string
}

// PromptInjectionGuard 是 v1 请求路径的输入注入防护接口。
type PromptInjectionGuard interface {
	InspectPrompt(ctx context.Context, req PromptInjectionRequest) (PromptInjectionResult, error)
}

// SetPromptInjectionGuard 装配 v1 输入侧提示词注入防护。
// nil（默认）⇒ 不启用，零行为变更。
func (h *ChatHandler) SetPromptInjectionGuard(g PromptInjectionGuard) {
	if h == nil {
		return
	}
	h.promptInjectionGuard = g
}

// promptInjectionOutcome 是一次输入防护求值的网关侧结论。
type promptInjectionOutcome struct {
	Blocked     bool
	GuardError  bool
	RiskLevel   string
	ActionTaken string
	Score       int
	Err         error
}

// runPromptInjectionGuard 对请求体里的最后一条 user 文本运行 guard。
//
// guard 未装配、请求是判官/分析器自身请求、或取不到用户文本时返回零结论
// （不阻断）。guard 报错按 fail-closed 处理（总闸开启后才可能走到这里）。
func (h *ChatHandler) runPromptInjectionGuard(
	ctx context.Context,
	r *http.Request,
	requestID, tenantID, sessionID string,
	bodyBytes []byte,
) promptInjectionOutcome {
	if h == nil || h.promptInjectionGuard == nil || shouldSkipPromptInjectionGuard(r) {
		return promptInjectionOutcome{}
	}
	input := lastUserPromptText(bodyBytes)
	if input == "" {
		return promptInjectionOutcome{}
	}
	guardCtx, cancel := context.WithTimeout(ctx, promptInjectionGuardTimeout)
	defer cancel()
	if tenantID == "" {
		tenantID = "default"
	}
	clientIP, userAgent := "", ""
	if r != nil {
		clientIP = r.RemoteAddr
		userAgent = r.UserAgent()
	}
	res, err := h.promptInjectionGuard.InspectPrompt(guardCtx, PromptInjectionRequest{
		TenantID:   tenantID,
		RequestID:  requestID,
		SessionKey: sessionID,
		ClientIP:   clientIP,
		UserAgent:  userAgent,
		Input:      input,
	})
	if err != nil {
		return promptInjectionOutcome{Blocked: true, GuardError: true, Err: err}
	}
	return promptInjectionOutcome{
		Blocked:     res.Blocked,
		RiskLevel:   res.RiskLevel,
		ActionTaken: res.ActionTaken,
		Score:       res.Score,
	}
}

// shouldSkipPromptInjectionGuard 识别不得重复进入输入防护的请求。
func shouldSkipPromptInjectionGuard(r *http.Request) bool {
	if r == nil {
		return false
	}
	if armor.IsJudgeRequest(r.Header) {
		return true
	}
	if strings.TrimSpace(r.Header.Get(piJudgeRequestMarkerHeader)) != "" {
		return true
	}
	if strings.TrimSpace(r.Header.Get(piAnalyzerRequestMarkerHeader)) != "" {
		return true
	}
	return false
}

// lastUserPromptText 从请求体提取最后一条 user 消息文本。
// 覆盖 OpenAI chat（content 字符串/分段数组）、Anthropic messages 与 Responses
// 的 input（字符串/数组）。取不到返回空串（不阻断）。
func lastUserPromptText(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var parsed struct {
		Messages []map[string]any `json:"messages"`
		Input    any              `json:"input"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	for i := len(parsed.Messages) - 1; i >= 0; i-- {
		m := parsed.Messages[i]
		role, _ := m["role"].(string)
		if role != "user" {
			continue
		}
		if text := promptContentText(m["content"]); text != "" {
			return text
		}
	}
	switch inp := parsed.Input.(type) {
	case string:
		return strings.TrimSpace(inp)
	case []any:
		for i := len(inp) - 1; i >= 0; i-- {
			m, ok := inp[i].(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			if role != "user" {
				continue
			}
			if text := promptContentText(m["content"]); text != "" {
				return text
			}
		}
	}
	return ""
}

func promptContentText(c any) string {
	switch v := c.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var b strings.Builder
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := m["text"].(string); ok {
				b.WriteString(text)
				b.WriteString("\n")
			}
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}
