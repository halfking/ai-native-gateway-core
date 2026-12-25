package armor

import (
	"os"
	"strings"
	"testing"
)

func TestMetadataOnlyReason(t *testing.T) {
	got := MetadataOnlyReason(DecisionWarn, 0.93, 0.7)
	if !strings.Contains(got, "decision=warn") || !strings.Contains(got, "score=0.930") || !strings.Contains(got, "threshold=0.700") {
		t.Fatalf("MetadataOnlyReason = %q", got)
	}
	if got := MetadataOnlyReason(DecisionSafe, 1.5, -0.2); !strings.Contains(got, "score=1.000") || !strings.Contains(got, "threshold=0.000") {
		t.Fatalf("score/threshold must be clamped, got %q", got)
	}
}

// TestArmorAuditNeverStoresJudgeFreeText 守卫：middleware 不得把判官自由文本
// (resp.Reason) 或判官错误详情 (judgeErr.Error()) 写进审计字段。
func TestArmorAuditNeverStoresJudgeFreeText(t *testing.T) {
	srcBytes, err := os.ReadFile("middleware.go")
	if err != nil {
		t.Fatalf("read middleware.go: %v", err)
	}
	src := string(srcBytes)
	if strings.Contains(src, "Reason:     resp.Reason") || strings.Contains(src, "Reason: resp.Reason") {
		t.Error("middleware.go must not store judge free-text reason (may echo the prompt)")
	}
	if strings.Contains(src, "Snippet = \"judge_error: \" + judgeErr.Error()") {
		t.Error("middleware.go must not store judge error detail in Snippet")
	}
	if !strings.Contains(src, "MetadataOnlyReason(") {
		t.Error("middleware.go must build judgment reason via MetadataOnlyReason")
	}
}
