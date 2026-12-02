package localservice

import (
	"net/url"
	"testing"
)

// TestRenderLocalBaseURL 钉住目录模板的渲染口径。
//
// ★ 关键负控：**已经是具体地址的必须逐字原样返回**（★ 不覆盖运营的显式配置 ★）。
func TestRenderLocalBaseURL(t *testing.T) {
	cases := []struct {
		name string
		tmpl string
		host string
		port int
		want string
	}{
		{
			name: "目录模板（host+port）⇒ 具体地址",
			tmpl: "http://{host}:{port}/v1",
			host: "host.docker.internal",
			port: 11434,
			want: "http://host.docker.internal:11434/v1",
		},
		{
			name: "原生部署 ⇒ 回环",
			tmpl: "http://{host}:{port}/v1",
			host: "127.0.0.1",
			port: 11434,
			want: "http://127.0.0.1:11434/v1",
		},
		{
			name: "无 /v1 后缀的模板（whisper 形态）",
			tmpl: "http://{host}:{port}",
			host: "host.docker.internal",
			port: 8081,
			want: "http://host.docker.internal:8081",
		},
		{
			name: "已是具体地址 ⇒ 逐字原样（负控）",
			tmpl: "http://192.168.1.9:9999/v1",
			host: "host.docker.internal",
			port: 11434,
			want: "http://192.168.1.9:9999/v1",
		},
		{
			name: "端口未知 ⇒ 不渲染 {port}（负控：不猜端口）",
			tmpl: "http://{host}:{port}/v1",
			host: "host.docker.internal",
			port: 0,
			want: "http://host.docker.internal:{port}/v1",
		},
		{
			name: "主机未知 ⇒ 不渲染 {host}（负控）",
			tmpl: "http://{host}:{port}/v1",
			host: "",
			port: 11434,
			want: "http://{host}:11434/v1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RenderLocalBaseURL(tc.tmpl, tc.host, tc.port); got != tc.want {
				t.Fatalf("RenderLocalBaseURL(%q, %q, %d) = %q, want %q",
					tc.tmpl, tc.host, tc.port, got, tc.want)
			}
		})
	}
}

// TestRenderedLocalBaseURLIsParsable 钉住「渲染后的地址一定能被 url.Parse 解析」。
//
// ★ 这条是本轮缺陷的**判决性判据**：★ 渲染前 `http://{host}:{port}/v1` 让
// ★ `url.Parse` 直接报 `invalid port ":{port}" after host` ⇒ ★ 渲染后必须能解析 ★
func TestRenderedLocalBaseURLIsParsable(t *testing.T) {
	const tmpl = "http://{host}:{port}/v1"
	rendered := RenderLocalBaseURL(tmpl, "host.docker.internal", 11434)
	if _, err := url.Parse(rendered); err != nil {
		t.Fatalf("rendered base_url %q must be parsable: %v", rendered, err)
	}
}
