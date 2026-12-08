//go:build !integration

package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// nginx_request_buffering_gate_test.go —— nginx「请求体落盘暴露面」门
//（★ 2026-12-09 L422／第 293 轮收口 ★）
//
// # ★★ 这道门补的是哪块缺口（★ 那一轮的现场读数 ★）★★
//
// ★ L422 轮实测的根因链末端是：**245 边缘 nginx 把请求体写临时文件时**
// ★ `open() "/var/lib/nginx/tmp/client_body/…" failed (28: No space left on device)`
// ★ ⇒ nginx 吐默认 HTML 500 页 ⇒ 客户端看到「★ a web page, not an API reply ★」。
//
// ★ 而那个暴露面的**成立条件**是两个指令的**组合** ★：
//
//	① `client_max_body_size` **大于** nginx 的 `client_body_buffer_size`
//	   （★ 默认 1m ★）⇒ ★ 请求体**必须落盘**到 `client_body_temp_path` ★
//	② 该 location **没有** `proxy_request_buffering off`
//	   ⇒ ★ 请求体**一定**会被落盘、★ 而不是流式透传给上游 ★
//
// ★ ⇒ ★ **「★ 允许收大请求 ★」＋「★ 还要把请求体落盘 ★」＝ 活的 500 HTML 面 ★** ★
//
// ★★ 而那一轮的**手工判据有一个漏口** ★★：
//
// ★ 手工扫的时候是**逐文件** grep `client_max_body_size` ★
// ★ ⇒ ★ **漏掉了 http 级继承** ★
// ★ ⇒ ★ 实测 245 的 `/etc/nginx/nginx.conf` 在 http 级就有 `client_max_body_size 100m;`
// ★ ⇒ ★ **凡是没有自己写 client_max_body_size 的 vhost、★ 实际生效值是 100m ★**
// ★ ⇒ ★ 「★ 文件里没有 client_max_body_size ★」**不等于**「★ 这个 vhost 不暴露 ★」 ★
//
// ★★ 所以本门把判据**做成工具**、★ 门只跑工具 ★★
//
//	判定器：scripts/tools/nginx_exposure_audit.py
//	        （★ 按 http → server → location 三层**继承后**的有效值算 ★
//	          ★ 跟随 nginx.conf 的 include ★、★ 阈值默认 1 MiB ★）
//
// ★★ 三条判据 ★★
//
//	C1 ★ **判据有牙（★ 负控 ★）**：★ 把一个**故意写坏**的 nginx 片段喂给判定器
//	   ⇒ ★ 必须报出暴露面；★ 再喂一个写好的 ⇒ ★ 必须干净 ★
//	   ⇒ ★ 否则这道门自己就是恒绿、★ 形同虚设 ★
//
//	C2 ★ **仓内安装源零暴露面**：★ 仓内**会被装到机器上**的 nginx 配置
//	   （★ 口径见下 ★）必须**一处暴露面都没有** ★
//
//	C3 ★ **不许空跑（★ 防假绿 ★）**：★ 判定器必须**真的读到并解析了**这些文件
//	   ⇒ ★ 文件数为 0 ⇒ ★ 红 ★（★ 「★ 没文件可审 ★」不等于「★ 没暴露面 ★」 ★）
//
// # ★★ 口径：★ 哪些文件算「安装源」 ★★
//
// ★ **算**：★ `deploy/` 下**顶层**的 `*.conf` ★（★ 例：`deploy/llmgo-245.nginx.conf`、
// ★ `deploy/download.kxpms.cn.nginx.conf` —— ★ 这两份正是 245 的部署文档指定的安装文件 ★）
//
// ★ **不算**：★ `deploy/nginx/active-*/` 下的归档快照 ★
// ★ ⇒ ★ 理由：★ house 惯例里 `active-<日期>/` 是「★ **改前备份** ★」（★ 回滚материал ★），
// ★ **不是**当前安装源；★ 改它等于**改写历史快照** ★
// ★ ⇒ ★ 而它们**确实**仍带暴露面（★ 本门实测：★ 归档里有 100+ 处 ★）
// ★ ⇒ ★ 处置：**不代改历史**、★ 但**登记在案**（★ 见
// ★ `docs/incidents/2026-12-09-245-inode-exhaustion-500-html.md` §8 ★）
// ★ ⇒ ★ 谁要拿归档装机、★ 先跑 `scripts/tools/nginx_exposure_audit.py` ★
//
// ★★ 而判定器本身的正确性由**实测语料**兜底（★ 2026-12-09 ★）★★
//
//	★ 修前副本（★ 12 份、★ 245 上 L422 轮改前备份 ★）⇒ ★ 报出 **45 处**暴露面 ★
//	★ 修后副本（★ 11 份、★ 245 上 L422 轮改后配置 ★）⇒ ★ **9 处**
//	  （★ **不是 0** ★：★ 那 9 处全在 llmgo 的**薄 location**（★ /healthz 等 ★）★
//	  ⇒ ★ **它们在活着的 245 上现场复现过 500 HTML、★ 本轮已补齐 ★）★
//	★ 本轮再处置后的活机 ⇒ ★ **0 处**（★ 17 个文件 ★）★
//	★ ⇒ ★ 同一份工具、★ 同一套口径、★ 三个读数都能复现 ★

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// ngxExpTool 是判定器（★ 与门同款口径 ★）。
	ngxExpTool = "scripts/tools/nginx_exposure_audit.py"
	// ngxExpDir 是「★ 安装源 ★」目录（★ 顶层 conf；★ 归档目录不在其中 ★）。
	ngxExpDir = "deploy"
	// ngxExpExcludeArchive 排除「★ 改前备份归档目录 ★」（★ 相对扫描根的路径 ★）。
	//
	// ★ 为什么排除：★ house 惯例里 `deploy/nginx/active-<日期>/` 是「★ 改前备份 ★」、
	// ★ **不是**当前安装源；★ 改它等于改写历史快照 ★
	// ★ ⇒ ★ 而它们仍带暴露面（★ 实测 100+ 处 ★）⇒ ★ 登记在事故文档 §8、★ 不代改历史 ★
	ngxExpExcludeArchive = "nginx/active-*"
)

// ngxExpFinding 是判定器的一条读数（★ 与工具的 --json 输出同款 ★）。
type ngxExpFinding struct {
	File                 string `json:"file"`
	Line                 int    `json:"line"`
	Server               string `json:"server"`
	Location             string `json:"location"`
	ClientMaxBodySize    string `json:"client_max_body_size"`
	ProxyRequestBufferig string `json:"proxy_request_buffering"`
}

// ngxExpRun 跑一次判定器（★ 拿 JSON ★）。
func ngxExpRun(t *testing.T, args ...string) ([]ngxExpFinding, int, error) {
	t.Helper()
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("解析仓根失败（需要 git 在 PATH）：%v", err)
	}
	repo := strings.TrimSpace(string(root))
	full := append([]string{filepath.Join(repo, ngxExpTool), "--json"}, args...)
	cmd := exec.Command("python3", full...)
	cmd.Dir = repo
	out, runErr := cmd.Output()
	var findings []ngxExpFinding
	filesScanned := 0
	if len(out) > 0 {
		var payload struct {
			Threshold    int             `json:"threshold"`
			FilesScanned int             `json:"files_scanned"`
			Findings     []ngxExpFinding `json:"findings"`
		}
		if jsonErr := json.Unmarshal(out, &payload); jsonErr != nil {
			t.Fatalf("判定器输出不是合法 JSON（%s）：%v\n原始输出：%s", strings.Join(args, " "), jsonErr, out)
		}
		findings = payload.Findings
		filesScanned = payload.FilesScanned
	}
	return findings, filesScanned, runErr
}

// TestNginxRequestBufferingJudgeHasTeeth 是 C1（★ 负控 ★）：
// ★ 故意写坏 ⇒ 必须报出；★ 写好 ⇒ 必须干净 ★
func TestNginxRequestBufferingJudgeHasTeeth(t *testing.T) {
	dir := t.TempDir()

	broken := filepath.Join(dir, "broken.conf")
	brokenBody := `server {
    listen 443 ssl;
    server_name broken.example.com;
    client_max_body_size 256m;
    location / {
        proxy_pass http://upstream_backend;
    }
}
`
	if err := os.WriteFile(broken, []byte(brokenBody), 0o600); err != nil {
		t.Fatalf("写不了坏样例：%v", err)
	}
	findings, _, err := ngxExpRun(t, "--conf", broken)
	if err == nil {
		t.Errorf("★ 负控失效：★ 明明有暴露面（★ client_max_body_size 256m ＋ 无 proxy_request_buffering off ★）、★ 判定器却退出 0 ★")
	}
	if len(findings) == 0 {
		t.Errorf("★ 负控失效：★ 判定器没报出任何暴露面 ★")
	} else {
		if !strings.Contains(findings[0].Server, "broken.example.com") {
			t.Errorf("★ 负控读数不对：★ server=%q ★", findings[0].Server)
		}
	}

	fixed := filepath.Join(dir, "fixed.conf")
	fixedBody := `server {
    listen 443 ssl;
    server_name fixed.example.com;
    client_max_body_size 256m;
    proxy_request_buffering off;
    location / {
        proxy_pass http://upstream_backend;
    }
}
`
	if err := os.WriteFile(fixed, []byte(fixedBody), 0o600); err != nil {
		t.Fatalf("写不了好样例：%v", err)
	}
	// ★ --main 口径的负控：★ nginx.conf 用 include 引入 vhost ★
	// ★ 这一条专门盯「★ include 展开丢顶层 ⇒ 一个文件都没读到 ⇒ 却报无暴露面 ★」
	// ★ 那个假绿（★ 2026-12-09 本轮实测到过一次 ★）
	mainConf := filepath.Join(dir, "nginx.conf")
	mainBody := "http {\n    include vhost.conf;\n}\n"
	if err := os.WriteFile(mainConf, []byte(mainBody), 0o600); err != nil {
		t.Fatalf("写不了 nginx.conf 夹具：%v", err)
	}
	vhostConf := filepath.Join(dir, "vhost.conf")
	vhostBody := `server {
    listen 443 ssl;
    client_max_body_size 256m;
    location / {
        proxy_pass http://upstream_backend;
    }
}
`
	if err := os.WriteFile(vhostConf, []byte(vhostBody), 0o600); err != nil {
		t.Fatalf("写不了 vhost 夹具：%v", err)
	}
	mainFindings, mainScanned, mainErr := ngxExpRun(t, "--main", mainConf)
	if mainErr == nil {
		t.Errorf("★ --main 负控失效：★ include 进来的 vhost 有暴露面、★ 判定器却退出 0 ★")
	}
	if len(mainFindings) == 0 {
		t.Errorf("★ --main 负控失效：★ 判定器没报出 include 进来的暴露面 ★")
	}
	if mainScanned < 1 {
		t.Errorf("★ --main 负控失效：★ files_scanned=%d ⇒ ★ include 展开**没读到任何文件** ★", mainScanned)
	}

	cleanFindings, _, err := ngxExpRun(t, "--conf", fixed)
	if err != nil {
		t.Errorf("★ 负控失效：★ 写好的配置被判成有暴露面：%v（★ 读数：%+v ★）", err, cleanFindings)
	}
	if len(cleanFindings) != 0 {
		t.Errorf("★ 负控失效：★ 写好的配置仍报出 %d 处暴露面：%+v", len(cleanFindings), cleanFindings)
	}
}

// TestNginxInstallSourcesHaveNoRequestBufferingExposure 是 C2＋C3：
// ★ 仓内安装源必须零暴露面、★ 且必须真读到文件 ★
func TestNginxInstallSourcesHaveNoRequestBufferingExposure(t *testing.T) {
	findings, filesScanned, err := ngxExpRun(t, "--conf", ngxExpDir, "--exclude", ngxExpExcludeArchive)
	if err != nil {
		t.Fatalf("★ 判定器判成有暴露面（★ 退出码非 0 ★）：%v\n读数：%s", err, ngxExpFormat(findings))
	}
	if len(findings) != 0 {
		t.Errorf("★ 仓内安装源出现请求体落盘暴露面 %d 处：\n%s", len(findings), ngxExpFormat(findings))
	}
	// ★ C3：★ 不许空跑（★ 「没文件可审」不等于「没暴露面」★）★
	if filesScanned < 1 {
		t.Errorf("★ 判定器一个文件都没读到（★ files_scanned=%d ★）⇒ ★ 这道门是**空跑**、★ 形同虚设 ★", filesScanned)
	}
}

// ngxExpFormat 把读数排成可读文本。
func ngxExpFormat(findings []ngxExpFinding) string {
	if len(findings) == 0 {
		return "（无）"
	}
	var b strings.Builder
	for _, f := range findings {
		b.WriteString("  " + f.File + ":" + ngxExpItoa(f.Line) +
			"  server=" + f.Server +
			"  location=" + f.Location +
			"  client_max_body_size=" + f.ClientMaxBodySize +
			"  proxy_request_buffering=" + f.ProxyRequestBufferig + "\n")
	}
	return b.String()
}

// ngxExpItoa 是最小化的整数转字符串（★ 不引 strconv、★ 免得与别的门撞名 ★）。
func ngxExpItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
