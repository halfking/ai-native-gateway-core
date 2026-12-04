package admin

// env_source_test.go —— 「这个值在哪个环境文件里、能不能直接改」的**行为门**。
//
// ★ 这道门守的是三件事，每一件都对应一个真实踩过的坑：
//
//	① 行号索引必须与 systemd 语义一致（同键多行 ⇒ 取**最后**一处）；
//	② 写文件必须**不伤邻居**（别的行一字不动、`export ` 前缀保留、原子替换、
//	   写前留备份）——env 文件是服务的启动配置 ⇒ 写坏了＝服务起不来；
//	③ 直改可行性必须**按形态分**（宿主 systemd 可改 / 容器不可改 / 未知形态
//	   不可改）⇒ 不能在容器里报「可改」然后让人白忙。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTempEnvFile 在临时目录里造一个 env 文件并返回路径。
func writeTempEnvFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp env file: %v", err)
	}
	return p
}

// TestIndexEnvFileKeys_TakesLastOccurrenceLikeSystemd —— 同键多行时取最后一行。
func TestIndexEnvFileKeys_TakesLastOccurrenceLikeSystemd(t *testing.T) {
	p := writeTempEnvFile(t, "gateway.env", `# 注释行不算
export LLM_GATEWAY_LISTEN=:8781
LLM_GATEWAY_REDIS_ADDR=localhost:6379

LLM_GATEWAY_LISTEN=:8782
`)
	idx, ok := indexEnvFileKeys(p)
	if !ok {
		t.Fatal("indexEnvFileKeys 读不到文件（临时文件应当可读）")
	}
	if got := idx["LLM_GATEWAY_LISTEN"]; got != 5 {
		t.Fatalf("LLM_GATEWAY_LISTEN 行号 = %d, want 5（systemd 取最后一次赋值）", got)
	}
	if got := idx["LLM_GATEWAY_REDIS_ADDR"]; got != 3 {
		t.Fatalf("LLM_GATEWAY_REDIS_ADDR 行号 = %d, want 3", got)
	}
	if _, ok := idx["注释行不算"]; ok {
		t.Fatal("注释行被当成键收录了")
	}
}

// TestParseEnvironmentFiles_HandlesOptionalPrefixAndQuotes —— unit 指令解析。
func TestParseEnvironmentFiles_HandlesOptionalPrefixAndQuotes(t *testing.T) {
	p := writeTempEnvFile(t, "svc.service", `[Service]
# EnvironmentFile=/commented/out
EnvironmentFile=-/opt/llm-gateway-go/.env
EnvironmentFile="/etc/llm-gateway-go/env"
Environment=LLM_GATEWAY_LISTEN=:8781
`)
	got := parseEnvironmentFiles(p)
	if len(got) != 2 {
		t.Fatalf("解析到 %d 个文件，want 2 ⇒ %v", len(got), got)
	}
	if got[0] != "/opt/llm-gateway-go/.env" {
		t.Fatalf("第 1 个 = %q（可选标记 `-` 与引号都要剥掉）", got[0])
	}
	if got[1] != "/etc/llm-gateway-go/env" {
		t.Fatalf("第 2 个 = %q", got[1])
	}
}

// TestParseCgroupUnitName_PicksServiceSegment —— cgroup 里只认 .service 段。
func TestParseCgroupUnitName_PicksServiceSegment(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"0::/system.slice/llmgo-245-canary@8782.service\n", "llmgo-245-canary@8782.service"},
		{"0::/system.slice/llm-gateway-go-canary@8781.service\n", "llm-gateway-go-canary@8781.service"},
		{"1:name=systemd:/user.slice/user-1000.slice/session-3.scope\n", ""},
		{"0::/docker/abc123\n", ""},
	}
	for _, c := range cases {
		if got := parseCgroupUnitName(c.in); got != c.want {
			t.Fatalf("parseCgroupUnitName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestReadEnvFileManagedBy_DetectsOwnerFromHeader —— 托管方来自**文件头自述**。
func TestReadEnvFileManagedBy_DetectsOwnerFromHeader(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "154",
			content: "# /etc/llm-gateway-go/env — 154 server\n# 由 deploy-154.sh 自动写入 (mode 600)\n",
			want:    "deploy-154.sh",
		},
		{
			name:    "injector",
			content: "# 密钥 (从 env-injector 注入, 不在仓库)\n",
			want:    "env-injector（密钥注入）",
		},
		{
			name:    "manual",
			content: "# 手写的一份 env\nKEY=value\n",
			want:    "手工维护（文件头无托管标记）",
		},
	}
	for _, c := range cases {
		p := writeTempEnvFile(t, "env", c.content)
		if got := readEnvFileManagedBy(p); got != c.want {
			t.Fatalf("%s: readEnvFileManagedBy = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestWriteEnvValueToFile_UpdatesInPlaceAndKeepsNeighbours —— 改值不许伤邻居。
func TestWriteEnvValueToFile_UpdatesInPlaceAndKeepsNeighbours(t *testing.T) {
	orig := `# llm-gateway-go env
LLM_GATEWAY_LISTEN=:8781
export LLM_GATEWAY_ADMIN_PASSWORD=old-secret
LLM_GATEWAY_REDIS_ADDR=localhost:6379
`
	p := writeTempEnvFile(t, "gateway.env", orig)

	line, action, backup, err := writeEnvValueToFile(p, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret")
	if err != nil {
		t.Fatalf("writeEnvValueToFile: %v", err)
	}
	if action != "updated" {
		t.Fatalf("action = %q, want updated", action)
	}
	if line != 3 {
		t.Fatalf("行号 = %d, want 3", line)
	}
	if backup == "" || !fileExists(backup) {
		t.Fatalf("备份文件缺失（backup=%q）", backup)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	got := string(raw)
	if !strings.Contains(got, "export LLM_GATEWAY_ADMIN_PASSWORD=new-secret") {
		t.Fatalf("`export ` 前缀或新值没保住：\n%s", got)
	}
	if !strings.Contains(got, "LLM_GATEWAY_LISTEN=:8781") || !strings.Contains(got, "LLM_GATEWAY_REDIS_ADDR=localhost:6379") {
		t.Fatalf("邻居行被改了：\n%s", got)
	}
	if !strings.Contains(got, "# llm-gateway-go env") {
		t.Fatalf("注释行被改了：\n%s", got)
	}
	// 备份内容必须等于**改之前**的原文件。
	braw, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(braw) != orig {
		t.Fatalf("备份内容不是改之前的原文：\n%s", string(braw))
	}
	// 原子替换 ⇒ 目录里不该留下临时文件。
	entries, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".env-write-") {
			t.Fatalf("留下了临时文件 %q（原子替换没走 rename 收尾）", e.Name())
		}
	}
}

// TestWriteEnvValueToFile_AppendsWhenKeyMissing —— 没有这一行就追加，且沿用 export 习惯。
func TestWriteEnvValueToFile_AppendsWhenKeyMissing(t *testing.T) {
	p := writeTempEnvFile(t, "gateway.env", "export LLM_GATEWAY_LISTEN=:8781\n")
	line, action, _, err := writeEnvValueToFile(p, "LLM_GATEWAY_ADMIN_PASSWORD", "s3cret")
	if err != nil {
		t.Fatalf("writeEnvValueToFile: %v", err)
	}
	if action != "appended" {
		t.Fatalf("action = %q, want appended", action)
	}
	if line != 2 {
		t.Fatalf("行号 = %d, want 2", line)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "export LLM_GATEWAY_ADMIN_PASSWORD=s3cret") {
		t.Fatalf("追加行没沿用 export 前缀：\n%s", string(raw))
	}
}

// TestValidateEnvValue_RejectsLineBreakingValues —— env 文件是行式格式。
func TestValidateEnvValue_RejectsLineBreakingValues(t *testing.T) {
	if err := validateEnvValue("ok-value"); err != nil {
		t.Fatalf("合法值被拒：%v", err)
	}
	for _, bad := range []string{"", "a\nb", "a\rb", "a\x00b"} {
		if err := validateEnvValue(bad); err == nil {
			t.Fatalf("非法值 %q 竟然通过了校验", bad)
		}
	}
}

// TestQuoteEnvValue_QuotesOnlyWhenNeeded —— 能裸着就裸着，要引号时才引号。
func TestQuoteEnvValue_QuotesOnlyWhenNeeded(t *testing.T) {
	if got := quoteEnvValue("plain-value"); got != "plain-value" {
		t.Fatalf("裸值被加了引号：%q", got)
	}
	if got := quoteEnvValue("has space"); got != `"has space"` {
		t.Fatalf("带空格的值没加引号：%q", got)
	}
	if got := quoteEnvValue(`say "hi"`); !strings.HasPrefix(got, `"`) || !strings.Contains(got, `\"`) {
		t.Fatalf("双引号没转义：%q", got)
	}
}

// TestFileWritableByProcess —— 不可写的文件必须判成不可写。
func TestFileWritableByProcess(t *testing.T) {
	p := writeTempEnvFile(t, "env", "KEY=value\n")
	if !fileWritableByProcess(p) {
		t.Fatal("临时目录里的文件应当可写（当前 uid 是文件属主）")
	}
	if fileWritableByProcess(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("不存在的文件被判成可写")
	}
}

// TestResolverSourceFor_SystemdShape —— 宿主 systemd 形态：给文件、给行号、说清可不可改。
func TestResolverSourceFor_SystemdShape(t *testing.T) {
	dir := t.TempDir()
	runtime := filepath.Join(dir, "runtime.env")
	ssot := filepath.Join(dir, "ssot.env")
	os.WriteFile(runtime, []byte("LLM_GATEWAY_ADMIN_PASSWORD=old\n"), 0o600)
	os.WriteFile(ssot, []byte("LLM_GATEWAY_ADMIN_PASSWORD=old\n"), 0o600)

	res := &envSourceResolver{
		shape:           envShapeSystemdHost,
		unitName:        "llmgo-245-canary@8782.service",
		runtimeFile:     runtime,
		runtimeIndex:    map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1},
		runtimeReadable: true,
		ssotFile:        ssot,
		ssotIndex:       map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1},
		ssotReadable:    true,
		managedBy:       "手工维护（文件头无托管标记）",
	}
	info := res.sourceFor("LLM_GATEWAY_ADMIN_PASSWORD")
	if info.RuntimeFile != runtime || info.RuntimeLine != 1 {
		t.Fatalf("运行文件/行号 = %q/%d", info.RuntimeFile, info.RuntimeLine)
	}
	if info.SSOTFile != ssot || info.SSOTLine != 1 {
		t.Fatalf("SSOT 文件/行号 = %q/%d", info.SSOTFile, info.SSOTLine)
	}
	if !info.DirectWrite {
		t.Fatalf("宿主形态下临时目录里的文件应当可直改：reason=%q", info.Reason)
	}
	if info.EffectiveAfter != "restart" {
		t.Fatalf("EffectiveAfter = %q, want restart", info.EffectiveAfter)
	}
	if !strings.Contains(info.RestartCommand, "llmgo-245-canary@8782.service") {
		t.Fatalf("重启命令没点名本实例的 unit：%q", info.RestartCommand)
	}
}

// TestResolverSourceFor_ContainerShapeIsNotWritable —— 容器形态：不可改，且要给出去哪改。
func TestResolverSourceFor_ContainerShapeIsNotWritable(t *testing.T) {
	res := &envSourceResolver{
		shape:     envShapeContainer,
		hintPath:  "/opt/llm-gateway-go-211/env/gateway.env",
		managedBy: "未知（未定位到 env 文件）",
	}
	info := res.sourceFor("LLM_GATEWAY_ADMIN_PASSWORD")
	if info.DirectWrite {
		t.Fatal("容器形态竟然报成可直改")
	}
	if info.Writable {
		t.Fatal("容器形态竟然报成可写")
	}
	if !strings.Contains(info.Remediation, "/opt/llm-gateway-go-211/env/gateway.env") {
		t.Fatalf("没告诉运维去哪个文件改：%q", info.Remediation)
	}
	if !strings.Contains(info.Reason, "容器") {
		t.Fatalf("原因没说明容器形态：%q", info.Reason)
	}
}

// TestResolverSourceFor_UnknownShape —— 非 systemd 形态：不可改。
func TestResolverSourceFor_UnknownShape(t *testing.T) {
	res := &envSourceResolver{shape: envShapeUnknown, managedBy: "未知（未定位到 env 文件）"}
	info := res.sourceFor("LLM_GATEWAY_ADMIN_PASSWORD")
	if info.DirectWrite {
		t.Fatal("未知形态竟然报成可直改")
	}
	if info.Reason == "" {
		t.Fatal("未知形态必须给出原因")
	}
}

// TestResolverWriteTargets_PrefersSSOT —— 直改要落 SSOT（跨部署不被覆盖的那份）。
func TestResolverWriteTargets_PrefersSSOT(t *testing.T) {
	res := &envSourceResolver{
		shape:       envShapeSystemdHost,
		ssotFile:    "/etc/llm-gateway-go/env",
		runtimeFile: "/opt/llm-gateway-go/.env",
	}
	got := res.writeTargets()
	if len(got) != 2 {
		t.Fatalf("落笔目标 = %v, want 2 个（SSOT + 运行文件派生副本）", got)
	}
	if got[0] != "/etc/llm-gateway-go/env" {
		t.Fatalf("第 1 个落笔目标 = %q, want SSOT", got[0])
	}
	if got[1] != "/opt/llm-gateway-go/.env" {
		t.Fatalf("第 2 个落笔目标 = %q, want 运行文件", got[1])
	}
}
