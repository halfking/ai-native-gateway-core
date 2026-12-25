package plugins

import (
	"os"
	"strings"
	"testing"
)

// TestNoStubSecurityPluginRemains —— T-06 守卫（2026-12-25）：
//
// 2026-12-24 审计时 domains/security/plugins/stubs.go 里仍有 5 个「恒返回
// Allow=true + Code="stub"」的占位检查器（sensitive_input / sensitive_output /
// policy_compliance / tool_risk / data_exfiltration）。它们注册在治理链里
// 只会制造「已经检查过」的假象，T-06 要求「stub 实现或删除」⇒ 本包只保留
// 真实实现（PromptInjectionChecker / PromptInjectionEnhancedPlugin）。
//
// 守卫：本包非测试源码不得再出现 stub 判定的特征串。
func TestNoStubSecurityPluginRemains(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	markers := []string{
		`Code:       "stub"`,
		`Code: "stub"`,
		"PR-V4-03 stub",
		"stub; real impl in",
	}
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		checked++
		src := string(b)
		for _, m := range markers {
			if strings.Contains(src, m) {
				t.Errorf("%s contains stub marker %q — 占位安全插件不得留在生产代码", name, m)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no production go files found in domains/security/plugins")
	}
}
