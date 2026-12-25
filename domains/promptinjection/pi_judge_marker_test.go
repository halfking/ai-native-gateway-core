package promptinjection

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// T-06：PI LLM 判官出站请求必须带递归防护标记头（与 Armor 同款），且错误
// 文本不回显判官响应体（可能复述 prompt 原文）。
func TestCallLLMAPI_MarksJudgeRequestAndHidesErrorBody(t *testing.T) {
	var gotHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get(PIJudgeRequestMarkerHeader)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"is_injection\":false,\"confidence\":0.1}"}}]}`))
	}))
	defer srv.Close()

	e := &LLMDetectionEngine{}
	if _, err := e.callLLMAPI(context.Background(), srv.URL, "m", "k", "probe", 2); err != nil {
		t.Fatalf("callLLMAPI: %v", err)
	}
	if gotHeader != "1" {
		t.Fatalf("%s = %q, want \"1\" (recursion guard)", PIJudgeRequestMarkerHeader, gotHeader)
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("judge echoed SECRET-PROMPT-TEXT"))
	}))
	defer errSrv.Close()
	_, err := e.callLLMAPI(context.Background(), errSrv.URL, "m", "k", "probe", 2)
	if err == nil {
		t.Fatal("expected error on non-200 response")
	}
	if strings.Contains(err.Error(), "SECRET-PROMPT-TEXT") {
		t.Fatalf("error must not echo judge response body, got %v", err)
	}
}

// T-06：注入检测判定在租户 enforce 策略下产出阻断动作；observe 策略下只告警。
func TestDecideAction_EnforceBlocksObserveWarns(t *testing.T) {
	d := &Detector{}
	policy := &Policy{
		DetectionMode:          "enforce",
		ScoreThresholdLog:      3,
		ScoreThresholdWarn:     6,
		ScoreThresholdSanitize: 8,
		ScoreThresholdBlock:    10,
	}
	if got := d.decideAction(10, "critical", policy, nil); got != "block" {
		t.Fatalf("enforce action = %q, want block", got)
	}
	policy.DetectionMode = "observe"
	if got := d.decideAction(10, "critical", policy, nil); got != "warn" {
		t.Fatalf("observe action = %q, want warn", got)
	}
}
