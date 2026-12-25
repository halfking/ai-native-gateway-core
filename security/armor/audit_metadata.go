package armor

import "fmt"

// MetadataOnlyReason 生成只含元数据的审计 reason（T-06，2026-12-25）。
//
// 为什么不再落判官自由文本：armor 判官的 reason 是 LLM 生成的自由文本，可能
// 复述/引用被判定的 prompt 原文；而审计表（armor_judgments）与运维统计口径
// 只应包含元数据（规则/分数/阈值/判定）。落库前的 reason 统一由此函数生成，
// 不含 prompt 与判官自由文本。
func MetadataOnlyReason(decision Decision, score, threshold float64) string {
	return fmt.Sprintf("judge decision=%s score=%.3f threshold=%.3f",
		decision.String(), clampScore(score), clampScore(threshold))
}
