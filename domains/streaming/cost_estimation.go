package streaming

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"unicode/utf8"
)

// messageForEstimation 用于成本预估的消息结构
type messageForEstimation struct {
	Content interface{} `json:"content"` // 可能是string或array（multimodal）
	Role    string      `json:"role"`
}

// defaultCreditsPerMillionTokens 默认积分费率（10000 积分/百万 token）。
//
// ★ 这个与 EstimateRequestCostCreditsFromBody（预检）与
//
//	estimateCreditsFromActualUsage（结算兜底）**共用同一常量** ⇒ 两个口径
//	不会因各自硬编码而漂移。
//
// ★ 「按模型实际费率计价」仍是 12h 审计轮 A-1 的单位契约议题（owner 裁决），
//
//	此处不擅自改口径。
const defaultCreditsPerMillionTokens = int64(10000)

// minEstimatedCredits 预检估算的**地板**（10 积分）。
//
// ★ 它只属于**预检**口径：「防止免费调用绕过预检」——请求发出前还不知道
//
//	会用多少 token，若不给地板则「max_tokens=1 的空请求」会被算成 0 积分
//	而绕过预检。
//
// ★ ★ 它**绝不能**用在**结算**上：结算时已知实际用量，零用量就是零用量；
//
//	把地板带进结算 ⇒ 原本「故意不计费」的请求（empty_response / 零 token）
//	被计 10 积分（12h 审计轮 N-1）。
const minEstimatedCredits = int64(10)

// estimateCreditsFromActualUsage 用**已经在手的实际 token 用量**折算积分。
//
// ★ 为什么不用 EstimateRequestCostCreditsFromBody（预检口径）：
//
//	预检在请求发出前**只能猜**输出量（max_tokens/缺省 2048）、加 20% 余量、
//	并设 10 积分地板 ⇒ 用于结算时：① 零用量请求被算成 10 积分；
//	② 真实用量被放大 2.2×～16.7× ⇒ **maas 算账故障期计费反而放大**
//	（最坏时机最贵）。完成侧已知实际用量 ⇒ 结算必须用它。
//
// ★ 口径：与预检同费率（defaultCreditsPerMillionTokens），但**不含**猜测的
//
//	输出量、余量与地板；取整语义与 maas 侧 CalcCreditsMultimodal 一致
//	（向上取整 ⇒ 任何非零用量至少 1 积分）。
//
// ★ 缓存读写按入/出同价折算（与预检的单一费率一致；按模型实际费率属 A-1 议题）。
func estimateCreditsFromActualUsage(promptTokens, completionTokens, cacheReadTokens, cacheWriteTokens int) int64 {
	total := int64(promptTokens) + int64(completionTokens) + int64(cacheReadTokens) + int64(cacheWriteTokens)
	if total <= 0 {
		return 0
	}
	// 向上取整（与 maas CalcCreditsMultimodal 的 math.Ceil 同语义）。
	return (total*defaultCreditsPerMillionTokens + 999_999) / 1_000_000
}

// EstimateRequestCostCredits 预估请求成本（单位：积分）
//
// 预估策略（简化版）：
//  1. 输入token: 基于 messages 粗略估算（1个字符≈1token）
//  2. 输出token: 基于 max_tokens 或默认值（2048）
//  3. 使用默认费率（10000积分/百万token）
//  4. 加安全余量（+20%），宁可高估也不能低估
//
// 注意：这是粗略预估，真实扣费在请求完成后基于实际token数
//
// ★ 2026-11-27 12h 审计轮（P1-D 根修）：改为接收 handler 已读入的
//
//	bodyBytes（handler.go:3189 readRequestBody 的返回值）。此前签名收
//	*http.Request 并重读 r.Body——预检点之前请求体已被 readRequestBody
//	消费且该变体不回填（回填版 readRequestBodyRestore 只用于
//	messages/responses 入口）⇒ 这里读到空 body ⇒ json.Unmarshal 恒失败
//	⇒ 恒走 getDefaultEstimate(50)，输入 token 估算成死代码，且每请求
//	打一条 Warn 噪声。
func (h *ChatHandler) EstimateRequestCostCredits(_ *http.Request, modelName string) int64 {
	return h.EstimateRequestCostCreditsFromBody(nil, modelName)
}

// EstimateRequestCostCreditsFromBody 用已读入的请求体字节预估成本。
// body 为空/不可解析时走默认估算（预检 fail-open 口径，不阻断）。
func (h *ChatHandler) EstimateRequestCostCreditsFromBody(body []byte, modelName string) int64 {
	if len(body) == 0 {
		return getDefaultEstimate(modelName)
	}

	var req struct {
		Messages            []messageForEstimation `json:"messages"`
		MaxTokens           int                    `json:"max_tokens"`
		MaxCompletionTokens int                    `json:"max_completion_tokens"` // 有些模型用这个
	}

	if err := json.Unmarshal(body, &req); err != nil {
		slog.Warn("failed to parse request body for cost estimation", "error", err)
		return getDefaultEstimate(modelName)
	}

	// 2. 估算输入token
	estimatedInputTokens := estimateInputTokens(req.Messages)

	// 3. 估算输出token
	estimatedOutputTokens := int64(req.MaxTokens)
	if estimatedOutputTokens == 0 {
		estimatedOutputTokens = int64(req.MaxCompletionTokens)
	}
	if estimatedOutputTokens == 0 {
		estimatedOutputTokens = 2048 // 默认预估
	}

	// 4. 使用默认费率（TODO: 未来从数据库查询模型实际费率）
	defaultRate := defaultCreditsPerMillionTokens

	// 5. 计算预估成本
	estimatedCost := (estimatedInputTokens + estimatedOutputTokens) * defaultRate / 1_000_000

	// 6. 加安全余量（+20%），确保预检不会低估
	estimatedCostWithMargin := estimatedCost * 120 / 100

	// 7. 最小预估成本（避免免费调用绕过预检）
	if estimatedCostWithMargin < minEstimatedCredits {
		estimatedCostWithMargin = minEstimatedCredits
	}

	slog.Debug("estimated request cost",
		"model", modelName,
		"input_tokens", estimatedInputTokens,
		"output_tokens", estimatedOutputTokens,
		"estimated_cost", estimatedCost,
		"with_margin", estimatedCostWithMargin)

	return estimatedCostWithMargin
}

// estimateInputTokens 估算输入token数
func estimateInputTokens(messages []messageForEstimation) int64 {
	totalChars := 0

	for _, msg := range messages {
		switch content := msg.Content.(type) {
		case string:
			// 纯文本消息
			totalChars += utf8.RuneCountInString(content)

		case []interface{}:
			// Multimodal消息（可能包含text、image_url等）
			for _, part := range content {
				if partMap, ok := part.(map[string]interface{}); ok {
					if textContent, exists := partMap["text"]; exists {
						if textStr, ok := textContent.(string); ok {
							totalChars += utf8.RuneCountInString(textStr)
						}
					}
					// 图片token暂不估算（通常很多，但预估复杂）
					// 保守起见，图片按5000 token估算
					if _, exists := partMap["image_url"]; exists {
						totalChars += 5000 * 2 // 转换为字符数等价物
					}
				}
			}

		default:
			// 未知格式，按空处理
			slog.Debug("unknown message content type", "type", content)
		}
	}

	// 粗略转换：英文1个字符≈0.5token，中文1个字符≈1token
	// 这里保守估算：1个字符≈1token（高估）
	estimatedTokens := int64(totalChars)

	// 加上系统prompt和格式开销（约10%）
	estimatedTokens = estimatedTokens * 110 / 100

	// 最小值
	if estimatedTokens < 100 {
		estimatedTokens = 100
	}

	return estimatedTokens
}

// getDefaultEstimate 返回默认预估（查询失败时的fallback）
func getDefaultEstimate(modelName string) int64 {
	// 保守估算：假设输入2000 token + 输出2000 token，单价10000积分/百万token
	// (2000 + 2000) * 10000 / 1_000_000 = 40 积分
	// 加20%余量 = 48 积分
	defaultEstimate := int64(50)

	slog.Warn("using default cost estimate",
		"model", modelName,
		"estimate", defaultEstimate)

	return defaultEstimate
}
