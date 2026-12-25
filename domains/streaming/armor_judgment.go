package streaming

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/kaixuan/llm-gateway-go/security/armor"
)

// armorUnconfiguredReason 是「判官未配置」行内自解释文案（保持既有口径：
// judge_model='unconfigured' 的行不是安全通过结论）。
const armorUnconfiguredReason = "armor judge not configured — no verdict (not a safety pass)"

// buildArmorJudgment 构造写入 armor_judgments 的判定行（T-06 Armor 核查）。
//
// 审计只记元数据：
//   - Snippet 一律为空 —— 不落任何 prompt 片段/原文；
//   - Reason 只在「判官未配置」时用固定自解释文案，其余只由
//     armor.MetadataOnlyReason 生成（decision/score/threshold），
//     不落判官自由文本（LLM 的 reason 可能复述 prompt 原文）；
//   - PromptSHA256 记录 prompt 的 SHA-256（可关联、不可逆）。
func buildArmorJudgment(
	requestID, tenantID, promptText string,
	scoreReq armor.ScoreRequest,
	scoreResp armor.ScoreResponse,
	judgeLatency time.Duration,
	unconfigured bool,
) armor.Judgment {
	decision := armor.ResolveDecision(scoreResp.Score, scoreReq.Threshold, armor.ModeObserve)
	reason := armor.MetadataOnlyReason(decision, scoreResp.Score, scoreReq.Threshold)
	if unconfigured {
		reason = armorUnconfiguredReason
	}
	sum := sha256.Sum256([]byte(promptText))
	return armor.Judgment{
		RequestID:    requestID,
		TenantID:     tenantID,
		CheckType:    armor.CheckPromptInject,
		Decision:     decision,
		Source:       "judge",
		Score:        scoreResp.Score,
		Threshold:    scoreReq.Threshold,
		Mode:         armor.ModeObserve,
		JudgeModel:   scoreResp.JudgeModel,
		LatencyMS:    int(judgeLatency.Milliseconds()),
		PromptSHA256: hex.EncodeToString(sum[:]),
		Reason:       reason,
		CreatedAt:    time.Now(),
	}
}
