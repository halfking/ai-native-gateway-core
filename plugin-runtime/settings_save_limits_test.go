package pluginruntime

// settings_save_limits_test.go —— 插件设置保存端点的请求体上限
// （12h 审计轮 2026-11-30，D-12 子项）。
//
// ★ D-1 把 `PUT /api/v1/plugins/{id}/settings` 挂上后，这个端点**首次对外
//   可达** ⇒ 此前「请求体无上限」这个缺陷的暴露面从「死代码」变成「真实可
//   达」⇒ 一个超大 JSON 就能让网关吃满内存。
// ★ 本轮只落「体量上限」这半边：「是否允许未知顶层字段 / PUT 是全量替换还是
//   部分更新」属对外 API 契约（owner 决策），本轮**不动**。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// limitFakeSaver 是 SettingsSaver 的最小实现（记录调用）。
type limitFakeSaver struct {
	onSave func(pluginID string, config map[string]any) (int, string)
}

func (f limitFakeSaver) SaveAndReconcile(pluginID string, config map[string]any) (int, string) {
	if f.onSave == nil {
		return http.StatusOK, "ok"
	}
	return f.onSave(pluginID, config)
}

// TestSettingsSave_RejectsOversizedBody —— 超限请求体必须被拒（413/400）。
func TestSettingsSave_RejectsOversizedBody(t *testing.T) {
	saved := false
	saver := limitFakeSaver{onSave: func(id string, cfg map[string]any) (int, string) {
		saved = true
		return http.StatusOK, "ok"
	}}

	h := SettingsSaveHandler(saver)

	// 构造一个**超过上限**的 JSON（config 里塞一大段字符串）。
	big := strings.Repeat("x", maxSettingsBodyBytes+1024)
	body := `{"config":{"blob":"` + big + `"}}`

	req := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/demo/settings", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatalf("超限请求体必须被拒（期望 4xx），实际 %d；且不得落盘（saved=%v）", rec.Code, saved)
	}
	if saved {
		t.Error("超限请求体不得进入保存路径")
	}
}

// TestSettingsSave_AcceptsNormalBody —— 正常体积不被误拒。
func TestSettingsSave_AcceptsNormalBody(t *testing.T) {
	savedCfg := map[string]any(nil)
	saver := limitFakeSaver{onSave: func(id string, cfg map[string]any) (int, string) {
		savedCfg = cfg
		return http.StatusOK, "ok"
	}}

	h := SettingsSaveHandler(saver)
	body := `{"config":{"enabled":true,"endpoint":"https://example.com/x"}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/demo/settings", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("正常请求体必须被接受，实际 %d（body=%s）", rec.Code, rec.Body.String())
	}
	if savedCfg["enabled"] != true {
		t.Errorf("配置未被正确解码：%v", savedCfg)
	}
}
