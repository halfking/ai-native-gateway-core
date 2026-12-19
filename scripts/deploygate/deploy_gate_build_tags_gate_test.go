package deploygate_test

// deploy_gate_build_tags_gate_test.go —— 门：部署闸门的 `go test` / `go list`
// 必须带与【生产构建】同款的 build tags（★ storage_s3,storage_oss）。
//
// # 为什么（2026-12-17 实测出来的盲区）
//
//	domains/attachments 的 S3/OSS 后端是 build-tag 门控的
//	（`storage_backend_s3.go` 的 `//go:build storage_s3`、
//	 `storage_backend_oss.go` 的 `//go:build storage_oss`）
//	⇒ 不带 tag 时它们是 stub（返回 "not available - build with -tags …"）。
//	而生产构建默认带 `storage_s3,storage_oss`
//	（`scripts/deploy-seamless.sh` 的 `LLM_GATEWAY_BUILD_TAGS` 默认值）
//	⇒ ⇒ 闸门若不带 tag：**生产跑真后端、闸门测的是 stub**
//	⇒ ⇒ 闸门测的不是真正上线的那份代码。
//
//	★ 实测（2026-12-17）：不带 tag 时 attachments 包里带 tag 的测试**执行 0 个**；
//	  带 tag 时 19 个全绿。7 个受影响的包（attachments 与其全部导入方 ——
//	  session / attachmentmirror / streaming / streaming/executors / cmd/gateway / admin）
//	  带与不带 tag **都全绿** ⇒ 补 tag 不动任何既有读数。
//
// # 判据（★ 行为优先；每条都带对照臂）
//
//	① 同源默认值：闸门的默认 tag 串必须与 deploy-seamless.sh 的**逐字相同**
//	   （★ 两边各有一份默认值 ⇒ 会漂移 ⇒ 必须由门钉住）。
//	② 【行为】run_native 真跑（假 go 记录 argv）⇒ argv 必须含 `-tags storage_s3,storage_oss`；
//	   ★ 对照臂：GATE_BUILD_TAGS="" ⇒ argv 里**不得**出现 `-tags`（★ 否则会留下无取值的 flag）。
//	③ 【行为】run_docker 真跑（假 docker 记录 argv）⇒ 传给 `sh -c` 的 `go test`
//	   命令行必须含 `-tags storage_s3,storage_oss`；对照臂同上。
//	④ 【行为】assert_full_coverage 的 `go list` 也必须带同款 tags（★ 口径一致：
//	   「list 的包集」与「test 的编译配置」不能两套）⇒ 假 go 记录 argv；
//	   ★ 对照臂：结果文件缺该包行 ⇒ 必须 die（证明覆盖断言不是恒绿）。
//	⑤ 【行为】字符集守卫：非法 LLM_GATEWAY_BUILD_TAGS ⇒ **整脚本**当场拒绝
//	   （★ 该值会拼进 docker 路径的 `sh -c` 命令行 ⇒ 是命令注入面）。

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const seamlessBuildTagsScript = "../../scripts/deploy-seamless.sh"

// buildTagsDefaultRE 抓 `LLM_GATEWAY_BUILD_TAGS-<默认值>` 这种 shell 默认值写法
// （★ `${VAR-default}`：空串也算「已设置」⇒ 正是逃生舱语义，不是 `:-`）。
var buildTagsDefaultRE = regexp.MustCompile(`LLM_GATEWAY_BUILD_TAGS-([A-Za-z0-9_,-]*)`)

// buildTagsDefault —— 从脚本文本里抽默认 tag 串。
func buildTagsDefault(src string) (string, bool) {
	m := buildTagsDefaultRE.FindStringSubmatch(src)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// TestBuildTagsDefaultExtractionHasTeeth —— 判据①的**解析器自证**（正负两侧）。
func TestBuildTagsDefaultExtractionHasTeeth(t *testing.T) {
	pos := map[string]string{
		`GATE_BUILD_TAGS="${LLM_GATEWAY_BUILD_TAGS-storage_s3,storage_oss}"`:  "storage_s3,storage_oss",
		`local build_tags="${LLM_GATEWAY_BUILD_TAGS-storage_s3,storage_oss}"`: "storage_s3,storage_oss",
		`T="${LLM_GATEWAY_BUILD_TAGS-}"`:                                      "",
		`T="${LLM_GATEWAY_BUILD_TAGS-a,b}"`:                                   "a,b",
	}
	for in, want := range pos {
		got, ok := buildTagsDefault(in)
		if !ok {
			t.Errorf("应当抽到默认值：%s", in)
			continue
		}
		if got != want {
			t.Errorf("默认值抽错：%s ⇒ got=%q want=%q", in, got, want)
		}
	}
	// ★ 负控：没有该形态（例如只写了变量名、或用了 :- 而非 -）⇒ 必须报「没抽到」。
	for _, in := range []string{
		`echo LLM_GATEWAY_BUILD_TAGS`,
		`T="${LLM_GATEWAY_BUILD_TAGS:-storage_s3}"`,
	} {
		if got, ok := buildTagsDefault(in); ok {
			t.Errorf("不该抽到默认值，却得到 %q：%s", got, in)
		}
	}
}

// TestDeployGateBuildTagsMatchProductionBuildTags —— 判据①：两边默认值必须逐字相同。
func TestDeployGateBuildTagsMatchProductionBuildTags(t *testing.T) {
	prodSrc, err := os.ReadFile(seamlessBuildTagsScript)
	if err != nil {
		t.Fatalf("读 %s: %v", seamlessBuildTagsScript, err)
	}
	prod, ok := buildTagsDefault(string(prodSrc))
	if !ok {
		t.Fatalf("deploy-seamless.sh 里找不到 LLM_GATEWAY_BUILD_TAGS 的默认值形态")
	}
	if prod != "storage_s3,storage_oss" {
		t.Errorf("生产构建默认 tags = %q，期望 storage_s3,storage_oss（本门的前提变了，须同步复核）", prod)
	}

	gate, ok := buildTagsDefault(readGateScript(t))
	if !ok {
		t.Fatalf("闸门脚本里找不到 GATE_BUILD_TAGS 的默认值形态（★ 接线被删了？）")
	}
	if gate != prod {
		t.Errorf("闸门测试 tags 默认值 = %q，生产构建 = %q ⇒ 两者不一致：**生产跑真后端、闸门测 stub**", gate, prod)
	}
}

// extractGateFuncRaw —— 从闸门脚本里**原样**抽出某个函数（`name() {` 到行首 `}`）。
func extractGateFuncRaw(t *testing.T, script, name string) string {
	t.Helper()
	lines := strings.Split(script, "\n")
	start := -1
	for i, ln := range lines {
		if strings.HasPrefix(ln, name+"() {") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("闸门脚本里找不到函数 %s（★ 判据形态变了？）", name)
	}
	for j := start + 1; j < len(lines); j++ {
		if lines[j] == "}" {
			return strings.Join(lines[start:j+1], "\n")
		}
	}
	t.Fatalf("函数 %s 没有以行首 } 结束", name)
	return ""
}

// runGateHarness —— 用真 bash 跑一段抽出来的脚本（判据是**行为**，不是文本匹配）。
func runGateHarness(t *testing.T, script string) (string, error) {
	t.Helper()
	cmd := exec.Command(bashPath(t), "-c", script)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// writeFakeGo —— 假 go 二进制：`version` 打印版本；其余调用把 argv 逐行写进
// FAKE_GO_ARGV（★ 记录**真实收到的参数**）；`list` 额外打印一个包路径。
func writeFakeGo(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "go")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"version\" ]; then echo 'go version go1.27.4 darwin/arm64'; exit 0; fi\n" +
		"printf '%s\\n' \"$@\" > \"$FAKE_GO_ARGV\"\n" +
		"if [ \"$1\" = \"list\" ]; then\n" +
		"  echo 'github.com/kaixuan/llm-gateway-go/domains/attachments'\n" +
		"else\n" +
		"  printf 'ok  \\tgithub.com/kaixuan/llm-gateway-go/domains/attachments\\t0.001s\\n'\n" +
		"fi\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("写假 go: %v", err)
	}
	return p
}

// argvFlag —— 在记录的 argv 里找 `flag` 及其**紧随的取值**。
// 返回 (值, 是否出现)。★ 「出现但没取值」也返回出现=true（值空串）⇒ 门能抓住。
func argvFlag(argv []string, flag string) (string, bool) {
	for i, a := range argv {
		if a == flag {
			if i+1 < len(argv) {
				return argv[i+1], true
			}
			return "", true
		}
	}
	return "", false
}

func readArgvFile(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 argv 记录 %s: %v", p, err)
	}
	var out []string
	for _, ln := range strings.Split(string(b), "\n") {
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// TestDeployGateNativeRunPassesProductionBuildTags —— 判据②（行为）。
func TestDeployGateNativeRunPassesProductionBuildTags(t *testing.T) {
	script := readGateScript(t)
	fn := extractGateFuncRaw(t, script, "run_native")

	cases := []struct {
		name     string
		tags     string
		wantFlag bool
		wantVal  string
	}{
		{"默认（与生产同款）", "storage_s3,storage_oss", true, "storage_s3,storage_oss"},
		{"运维覆盖值", "storage_s3", true, "storage_s3"},
		{"逃生舱：显式空串 ⇒ 不传 -tags", "", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeGo := writeFakeGo(t, dir)
			argvFile := filepath.Join(dir, "argv.txt")
			tree := filepath.Join(dir, "tree")
			if err := os.MkdirAll(tree, 0o755); err != nil {
				t.Fatal(err)
			}
			outfile := filepath.Join(dir, "out.txt")

			harness := strings.Join([]string{
				"set -euo pipefail",
				"log() { :; }",
				`modflag_for() { echo "-mod=mod"; }`,
				"NATIVE_GO=" + shellQuote(fakeGo),
				"TEST_TIMEOUT=1m",
				"GATE_BUILD_TAGS=" + shellQuote(tc.tags),
				"FAKE_GO_ARGV=" + shellQuote(argvFile),
				"export FAKE_GO_ARGV",
				fn,
				"run_native " + shellQuote(tree) + " " + shellQuote(outfile) + ` "" ./pkg`,
			}, "\n")
			if out, err := runGateHarness(t, harness); err != nil {
				t.Fatalf("harness 失败: %v\n%s", err, out)
			}
			argv := readArgvFile(t, argvFile)
			got, present := argvFlag(argv, "-tags")
			if present != tc.wantFlag {
				t.Fatalf("-tags 出现与否不符：present=%v want=%v；argv=%q", present, tc.wantFlag, argv)
			}
			if tc.wantFlag && got != tc.wantVal {
				t.Errorf("-tags 取值 = %q，期望 %q；argv=%q", got, tc.wantVal, argv)
			}
			// ★ 回归护栏：原有 -timeout 不能被挤掉。
			if _, ok := argvFlag(argv, "-timeout"); !ok {
				t.Errorf("argv 里没有 -timeout（★ 被 tags 改动挤掉了？）；argv=%q", argv)
			}
			if _, ok := argvFlag(argv, "-count=1"); !ok {
				t.Errorf("argv 里没有 -count=1；argv=%q", argv)
			}
		})
	}
}

// writeFakeDocker —— 假 docker：把收到的 argv 逐行写进 FAKE_DOCKER_ARGV。
func writeFakeDocker(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, "docker")
	// ★ 假 docker 只打印**包导入路径**（★ 真实 `go list` 的输出形态 ⇒
	//   assert_full_coverage 的 docker 分支才拿得到包清单）。
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FAKE_DOCKER_ARGV\"\n" +
		"echo 'github.com/kaixuan/llm-gateway-go/domains/attachments'\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("写假 docker: %v", err)
	}
}

// TestDeployGateDockerRunPassesProductionBuildTags —— 判据③（行为）。
func TestDeployGateDockerRunPassesProductionBuildTags(t *testing.T) {
	script := readGateScript(t)
	fn := extractGateFuncRaw(t, script, "run_docker")

	cases := []struct {
		name     string
		tags     string
		wantFlag bool
		wantVal  string
	}{
		{"默认（与生产同款）", "storage_s3,storage_oss", true, "storage_s3,storage_oss"},
		{"逃生舱：显式空串 ⇒ 不传 -tags", "", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFakeDocker(t, dir)
			argvFile := filepath.Join(dir, "docker-argv.txt")
			tree := filepath.Join(dir, "tree")
			if err := os.MkdirAll(tree, 0o755); err != nil {
				t.Fatal(err)
			}
			outfile := filepath.Join(dir, "out.txt")

			harness := strings.Join([]string{
				"set -euo pipefail",
				"log() { :; }",
				`modflag_for() { echo "-mod=mod"; }`,
				"PATH=" + shellQuote(dir) + `:"$PATH"`,
				"GO_IMAGE=golang:test",
				"CACHE_VOLUME=vol-test",
				"DOCKER_TIMEOUT_SECS=60",
				"TEST_TIMEOUT=1m",
				"GATE_BUILD_TAGS=" + shellQuote(tc.tags),
				"FAKE_DOCKER_ARGV=" + shellQuote(argvFile),
				"export FAKE_DOCKER_ARGV",
				fn,
				"run_docker " + shellQuote(tree) + " " + shellQuote(outfile) + ` "" ./pkg`,
			}, "\n")
			if out, err := runGateHarness(t, harness); err != nil {
				t.Fatalf("harness 失败: %v\n%s", err, out)
			}
			argv := readArgvFile(t, argvFile)
			// sh -c 的命令串是其中一个 argv 元素（含 "go test -count=1"）。
			cmdLine := ""
			for _, a := range argv {
				if strings.Contains(a, "go test -count=1") {
					cmdLine = a
					break
				}
			}
			if cmdLine == "" {
				t.Fatalf("假 docker 收到的 argv 里找不到 `go test -count=1` 命令串；argv=%q", argv)
			}
			hasTag := strings.Contains(cmdLine, "-tags "+tc.wantVal)
			if tc.wantFlag && !hasTag {
				t.Errorf("sh -c 命令行缺 `-tags %s`；命令串=%s", tc.wantVal, cmdLine)
			}
			if !tc.wantFlag && strings.Contains(cmdLine, "-tags") {
				t.Errorf("显式空串时不该出现 -tags；命令串=%s", cmdLine)
			}
			if !strings.Contains(cmdLine, "-timeout 1m") {
				t.Errorf("sh -c 命令行缺 `-timeout 1m`（★ 被挤掉了？）；命令串=%s", cmdLine)
			}
		})
	}
}

// TestDeployGateCoverageGoListCarriesProductionBuildTags —— 判据④（行为）。
func TestDeployGateCoverageGoListCarriesProductionBuildTags(t *testing.T) {
	script := readGateScript(t)
	fn := extractGateFuncRaw(t, script, "assert_full_coverage")

	const pkg = "github.com/kaixuan/llm-gateway-go/domains/attachments"

	runCase := func(t *testing.T, outfileContent string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		fakeGo := writeFakeGo(t, dir)
		argvFile := filepath.Join(dir, "argv.txt")
		tree := filepath.Join(dir, "tree")
		if err := os.MkdirAll(tree, 0o755); err != nil {
			t.Fatal(err)
		}
		outfile := filepath.Join(dir, "out.txt")
		if err := os.WriteFile(outfile, []byte(outfileContent), 0o644); err != nil {
			t.Fatal(err)
		}
		harness := strings.Join([]string{
			"set -euo pipefail",
			"log() { :; }",
			`die() { printf 'DIE: %s\n' "$*" >&2; exit 1; }`,
			`modflag_for() { echo "-mod=mod"; }`,
			"NATIVE_GO=" + shellQuote(fakeGo),
			"GATE_BUILD_TAGS=storage_s3,storage_oss",
			"GO_IMAGE=golang:test",
			"FAKE_GO_ARGV=" + shellQuote(argvFile),
			"export FAKE_GO_ARGV",
			fn,
			"assert_full_coverage " + shellQuote(outfile) + " native " + shellQuote(tree) + ` "" ./domains/attachments`,
		}, "\n")
		out, err := runGateHarness(t, harness)
		return out + "\nARGV_FILE=" + argvFile, err
	}

	t.Run("正控：go list 必须带同款 tags", func(t *testing.T) {
		out, err := runCase(t, "ok  \t"+pkg+"\t0.5s\n")
		if err != nil {
			t.Fatalf("正控不该失败：%v\n%s", err, out)
		}
		argvFile := ""
		for _, ln := range strings.Split(out, "\n") {
			if strings.HasPrefix(ln, "ARGV_FILE=") {
				argvFile = strings.TrimPrefix(ln, "ARGV_FILE=")
			}
		}
		argv := readArgvFile(t, argvFile)
		if len(argv) == 0 || argv[0] != "list" {
			t.Fatalf("假 go 收到的不是 go list 调用：argv=%q", argv)
		}
		got, present := argvFlag(argv, "-tags")
		if !present {
			t.Fatalf("go list 没带 -tags；argv=%q", argv)
		}
		if got != "storage_s3,storage_oss" {
			t.Errorf("go list -tags 取值 = %q，期望 storage_s3,storage_oss", got)
		}
	})

	t.Run("负控：结果文件缺该包行 ⇒ 必须 die", func(t *testing.T) {
		out, err := runCase(t, "ok  \tgithub.com/kaixuan/llm-gateway-go/other\t0.5s\n")
		if err == nil {
			t.Fatalf("缺包行时应当 die，实际成功：\n%s", out)
		}
		if !strings.Contains(out, "读数不全") {
			t.Errorf("die 理由应点名「读数不全」：\n%s", out)
		}
	})

	// ★ docker 路径的 go list 是**另一处**调用（★ 只测 native 会漏掉这一处）⇒ 必须单独钉住。
	t.Run("docker 路径：go list 也必须带同款 tags", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeDocker(t, dir) // 假 docker 会把 argv 写进 FAKE_DOCKER_ARGV 并打印包路径
		argvFile := filepath.Join(dir, "docker-argv.txt")
		tree := filepath.Join(dir, "tree")
		if err := os.MkdirAll(tree, 0o755); err != nil {
			t.Fatal(err)
		}
		outfile := filepath.Join(dir, "out.txt")
		if err := os.WriteFile(outfile, []byte("ok  \t"+pkg+"\t0.5s\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		harness := strings.Join([]string{
			"set -euo pipefail",
			"log() { :; }",
			`die() { printf 'DIE: %s\n' "$*" >&2; exit 1; }`,
			`modflag_for() { echo "-mod=mod"; }`,
			"PATH=" + shellQuote(dir) + `:"$PATH"`,
			"NATIVE_GO=",
			"GATE_BUILD_TAGS=storage_s3,storage_oss",
			"GO_IMAGE=golang:test",
			"FAKE_DOCKER_ARGV=" + shellQuote(argvFile),
			"export FAKE_DOCKER_ARGV",
			fn,
			"assert_full_coverage " + shellQuote(outfile) + " docker " + shellQuote(tree) + ` "" ./domains/attachments`,
		}, "\n")
		if out, err := runGateHarness(t, harness); err != nil {
			t.Fatalf("docker 路径 harness 失败: %v\n%s", err, out)
		}
		argv := readArgvFile(t, argvFile)
		joined := strings.Join(argv, " ")
		if !strings.Contains(joined, "go list -tags storage_s3,storage_oss") {
			t.Errorf("docker 路径的 go list 缺 `-tags storage_s3,storage_oss`；argv=%q", argv)
		}
	})
}

// TestDeployGateBuildTagsCharsetGuardRefusesInjection —— 判据⑤（整脚本实跑）。
func TestDeployGateBuildTagsCharsetGuardRefusesInjection(t *testing.T) {
	// ★ 超时兜底：★ 守卫若被改坏、脚本会往下跑真实选包/测试（分钟级）⇒
	//   门最危险的失败形态是「挂起」⇒ 这里必须自己带 deadline。
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bashPath(t), gateScriptPath)
	cmd.Env = append(os.Environ(), "LLM_GATEWAY_BUILD_TAGS=storage_s3;echo pwned")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("闸门在 60s 内没有拒绝非法 tags（★ 守卫失效或挂起）；输出：\n%s", out)
	}
	if err == nil {
		t.Fatalf("非法 LLM_GATEWAY_BUILD_TAGS 必须被拒绝，实际成功退出：\n%s", out)
	}
	s := string(out)
	if !strings.Contains(s, "非法字符") {
		t.Errorf("拒绝理由应点名「非法字符」：\n%s", s)
	}
	if strings.Contains(s, "要跑的包") {
		t.Errorf("★ 守卫必须在**选包/跑测之前**生效 ⇒ 不该看到「要跑的包」：\n%s", s)
	}
}
