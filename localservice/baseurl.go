package localservice

import (
	"strconv"
	"strings"
)

// RenderLocalBaseURL 把目录模板里的 {host}／{port} 占位符渲染成具体地址。
//
// ★ 为什么需要它（2026-12-02 第 150 轮实测）：★ `provider_catalog.base_url_template`
//
//	的本地条目**带字面占位符**（★ 如 "http://{host}:{port}/v1" ★）
//
// ⇒ ★ 而前端（★ `web/src/views/SimpleProvidersView.vue` ★）**原样**把它当 base_url
//
//	提交 ⇒ ⇒ ★ 后端 `url.Parse` 直接报 `invalid port ":{port}" after host` ★
//
//	⇒ ⇒ ★ UI 建本地供应商**必然 400** ★★
//
// ★ 渲染口径（★ 同一把尺子 ★）：★ 主机用**本部署的首选本地主机**（★ `PrimaryHost` ★：
//
//	★ 容器内 host.docker.internal、★ 原生 127.0.0.1 ★）＋ 端口用目录的
//
//	`capabilities.default_port` ⇒ ★ 与扫描／启动／注册**口径一致** ★
//
// ★ 已经是具体地址的（★ 不含占位符 ★）⇒ **逐字原样返回**（★ 不覆盖运营的显式配置 ★）。
//
// ★ 端口未知（★ port<=0 ★）⇒ **不渲染 {port}** ⇒ ★ 让后续校验照常拒绝（★ 不猜端口 ★）。
func RenderLocalBaseURL(template, host string, port int) string {
	out := template
	if host = strings.TrimSpace(host); host != "" {
		out = strings.ReplaceAll(out, "{host}", host)
	}
	if port > 0 {
		out = strings.ReplaceAll(out, "{port}", strconv.Itoa(port))
	}
	return out
}
