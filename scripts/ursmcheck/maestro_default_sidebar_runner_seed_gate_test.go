package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// maestro_default_sidebar_runner_seed_gate_test.go ——
// 「预置会话注入成功（seed=ok）」是 flow 层判 PASS 的**前置条件**（行为门）。
//
// # 这道门补的是哪块缺口（12 小时修订审计 2026-12-27 §8.4 行 8 · P3 守卫盲区）
//
// `maestro/run-default-sidebar-245.sh` 的 flow 层（run_maestro_flow）原先只在
// flow 失败（rc≠0）时才看 seed_note：登录段红 / YAML 解析失败 / seed=no
// ⇒ 判量具失效（rc=2，不冒充产品红）。
//
// ★ 但「seed 未注入（seed=no）」而 flow **意外通过（rc=0）** 时 ⇒ 仍计 PASS
//   ⇒ 断言可能跑在访客态上（假绿）⇒ 判定口径不自洽（同一条前提在 rc≠0 时
//   判量具失效、在 rc=0 时却放行）。
//
// ⇒ L506／第 375 轮把「seed=ok」钉成 flow 层 PASS（rc=0）的前置条件：
//   · seed≠ok ∧ rc==0 ⇒ 改判量具失效（rc=2），不再是 PASS；
//   · seed=ok ∧ rc==1 ⇒ 仍判产品红（rc=1，不被吞成量具失效）；
//   · seed≠ok ∧ rc≠0 ⇒ 仍判量具失效（既有行为不变）。
//
// # 判据（行为层：真跑脚本；替身驱动，不联网、不触生产/211/245）
//
// 把仓内脚本**逐字**拷进临时「假仓根」（REPORT_ROOT 落在临时目录 ⇒ 不污染
// 工作树），PATH 前置替身（maestro / node / ssh / curl / java / chrome），
// 断言只看脚本自己的产物：退出码 + summary.txt 汇总行 + stdout 的 VERDICT 行。
//
//	A 负控（回归核心）：flow 返回 0 但 seed 未注入（替身 maestro 立即退出、
//	  无 CDP 端口 ⇒ seed=no）⇒ 必须判量具失效（退出码 2、汇总行 rc=2 seed=no、
//	  VERDICT 含「量具失效」）。★ 修前行为是 PASS（退出码 0）⇒ 这条钉住修法本身。
//	B 反向臂：seed 注入成功（替身 maestro 造出 chromedriver→chrome 进程树 +
//	  DevToolsActivePort，替身 node 让 seed-session 返回 0）且 flow 返回 0
//	  ⇒ 仍必须判 PASS（退出码 0）。★ 防「改过头」把真绿判成量具失效。
//	C 产品红臂：seed 注入成功且 flow 返回 1 ⇒ 仍必须判 FAIL（退出码 1）。
//	  ★ 防「把真红吞成量具失效」。
//
// # 为什么 node 也是替身（而不是调真 node）
//
// codeup 精简载体**没有 node**（`.workflow/main-verify.yml` 已写明：既有门对 node
// 是「有就跑、没有就 skip」）⇒ 本门若依赖真 node，在 CI 上要么恒红要么被 skip。
// ⇒ 替身 node 用 shell 复刻 result.mjs 的 mergeExitCodes 口径（红 > 量具失效 > 绿；
// 未知码 ⇒ 量具失效）用于收尾合并；判定口径本身的 selftest 另在
// `maestro/tools/selftest.mjs`，不在本门范围。
//
// ★ 量具自证：替身 node 把每次调用写进日志 ⇒ 断言 flow 层 seed（--reuse-tab）
// 在 B/C 确实被调到、在 A 确实没被调到（seed=no 是真没注入，不是替身装错）。

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// maestroSidebarRunnerRel 是被测脚本在仓内的相对路径（正斜杠）。
const maestroSidebarRunnerRel = "maestro/run-default-sidebar-245.sh"

// maestroSidebarMintRel 是脚本启动时要求存在的现签工具（脚本会先做 -f 断言）。
const maestroSidebarMintRel = "maestro/tools/mint-jwt-envfile.py"

// maestroSidebarRunnerRoot 返回仓根（runtime.Caller ⇒ 不依赖 cwd）。
func maestroSidebarRunnerRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 失败 ⇒ 无法定位仓根")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("仓根定位可疑：%s 下没有 go.mod", root)
	}
	return root
}

// 替身脚本全文（只在临时目录落盘，不写进仓内文件）。
const (
	maestroSidebarStubMaestro = `#!/usr/bin/env bash
# 替身 maestro：只按 env 决定行为，不启动真实浏览器、不联网。
if [ "${STUB_MAESTRO_MODE:-pass_noseed}" = "seed_ok" ]; then
  profile="${STUB_PROFILE_DIR:?}"
  mkdir -p "$profile"
  printf '9333\n' > "$profile/DevToolsActivePort"
  # 伪造 chromedriver → chrome 进程链：runner 的 maestro_chrome_profile 用
  # pgrep -P + ps args 找 --user-data-dir ⇒ 树必须在、且 maestro 存活到注入完成。
  # Keep each flow alive until the runner actually calls the tab seed stub.
  # 用 /bin/rm 直调：本机 rm 可能被 mavis-trash 回收站 shim 接管，沙箱内移入回收站失败
  # 会把 marker 留在原地 ⇒ 第二个 flow 看到残留 marker 立即退出 ⇒ 假红（2026-12-30 批判式审计轮）。
  /bin/rm -f "$profile/seed-called"
  ( exec -a chromedriver bash -c '
    exec -a "stubchrome --user-data-dir=$STUB_PROFILE_DIR" sleep 90 &
    chrome=$!
    until [ -f "$STUB_PROFILE_DIR/seed-called" ] || [ "$SECONDS" -ge 60 ]; do sleep 0.1; done
    kill "$chrome" 2>/dev/null
    wait "$chrome" 2>/dev/null
    test -f "$STUB_PROFILE_DIR/seed-called"
  ' ) &
  wait "$!" || exit 2
fi
exit "${STUB_MAESTRO_RC:-0}"
`

	maestroSidebarStubNode = `#!/usr/bin/env bash
# 替身 node：用 shell 复刻 runner 调到的三种形态
#   · -e            ⇒ 按 result.mjs 的 mergeExitCodes 口径合并 codes
#   · seed-session  ⇒ 按 env 返回注入结果（--reuse-tab = flow 层 / 否则探针层）
#   · assert-default-ia ⇒ 按 env 返回探针结果
if [ -n "${STUB_NODE_LOG:-}" ]; then
  printf '%s\n' "$*" >> "${STUB_NODE_LOG}"
fi
if [ "$1" = "-e" ]; then
  js="$2"
  codes="${js#*const codes = [}"
  codes="${codes%%]*}"
  merged=0
  unexpected=""
  IFS=',' read -r -a arr <<< "$codes"
  for c in "${arr[@]}"; do
    c="${c// /}"
    case "$c" in
      0) ;;
      1) merged=1 ;;
      2) if [ "$merged" != "1" ]; then merged=2; fi ;;
      *)
        if [ "$merged" != "1" ]; then merged=2; fi
        if [ -z "$unexpected" ]; then unexpected="$c"; else unexpected="${unexpected},${c}"; fi
        ;;
    esac
  done
  printf '%s\n%s\n' "$unexpected" "$merged"
  exit 0
fi
case "$*" in
  *seed-session.mjs*)
    case "$*" in
      *--reuse-tab*)
        : > "${STUB_PROFILE_DIR:?}/seed-called"
        exit "${STUB_SEED_TAB_RC:-0}" ;;
      *) exit "${STUB_SEED_PROBE_RC:-0}" ;;
    esac
    ;;
  *assert-default-ia.mjs*) exit "${STUB_ASSERT_RC:-0}" ;;
esac
exit 0
`

	maestroSidebarStubSSH = `#!/usr/bin/env bash
# 替身 ssh：现签 JWT 只回一个占位 token（脚本只要求 stdout 非空）。
printf 'stub-jwt-token\n'
exit 0
`

	maestroSidebarStubCurl = `#!/usr/bin/env bash
# 替身 curl：
#   · -w ⇒ 登录态校验返回 200；
#   · /json/version ⇒ 首次「端口空闲」（pick_free_port），之后「端口已就绪」
#     （探针层等端口循环立即跳出，不白等 30×1s）。
for a in "$@"; do
  case "$a" in
    -w)
      printf '200'
      exit 0
      ;;
    */json/version)
      if [ -f "${STUB_PORTS_STATE:?}" ]; then exit 0; fi
      : > "${STUB_PORTS_STATE}"
      exit 7
      ;;
  esac
done
exit 7
`

	maestroSidebarStubNoop = `#!/usr/bin/env bash
exit 0
`
)

// maestroSidebarArm 是一组替身参数与期望判定。
type maestroSidebarArm struct {
	name        string
	maestroMode string // pass_noseed / seed_ok
	maestroRC   string
	wantExit    int
	wantVerdict string
	wantSummary []string
	wantReuse   bool // flow 层 seed（--reuse-tab）是否应被调到
}

// TestMaestroSidebarRunnerSeedIsFlowPassPrecondition —— 预置会话注入前置条件（A/B/C 三臂）。
func TestMaestroSidebarRunnerSeedIsFlowPassPrecondition(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("替身依赖 bash 与 POSIX 进程树（ps/pgrep），Windows 不适用")
	}
	root := maestroSidebarRunnerRoot(t)
	srcPath := filepath.Join(root, filepath.FromSlash(maestroSidebarRunnerRel))
	runnerBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", maestroSidebarRunnerRel, err)
	}
	mintBytes, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(maestroSidebarMintRel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", maestroSidebarMintRel, err)
	}
	if out, err := exec.Command("bash", "-n", srcPath).CombinedOutput(); err != nil {
		t.Fatalf("bash -n 失败（%s）：%v\n%s", maestroSidebarRunnerRel, err, out)
	}

	arms := []maestroSidebarArm{
		{
			// 负控（回归核心）：flow 返回 0 但 seed=no ⇒ 必须判量具失效，不是 PASS。
			name:        "A_flow_pass_without_seed_is_gauge_failure",
			maestroMode: "pass_noseed",
			maestroRC:   "0",
			wantExit:    2,
			wantVerdict: "VERDICT: 量具失效",
			wantSummary: []string{
				"28-flow rc=2 seed=no",
				"28b-flow rc=2 seed=no",
				"probe rc=0",
				"merged rc=2",
			},
			wantReuse: false,
		},
		{
			// 反向臂：seed=ok 且 flow 返回 0 ⇒ 仍判 PASS（防改过头）。
			name:        "B_flow_pass_with_seed_stays_pass",
			maestroMode: "seed_ok",
			maestroRC:   "0",
			wantExit:    0,
			wantVerdict: "VERDICT: PASS",
			wantSummary: []string{
				"28-flow rc=0 seed=ok",
				"28b-flow rc=0 seed=ok",
				"probe rc=0",
				"merged rc=0",
			},
			wantReuse: true,
		},
		{
			// 产品红臂：seed=ok 且 flow 返回 1 ⇒ 仍判 FAIL（防把真红吞成量具失效）。
			name:        "C_flow_fail_with_seed_stays_fail",
			maestroMode: "seed_ok",
			maestroRC:   "1",
			wantExit:    1,
			wantVerdict: "VERDICT: FAIL",
			wantSummary: []string{
				"28-flow rc=1 seed=ok",
				"28b-flow rc=1 seed=ok",
				"probe rc=0",
				"merged rc=1",
			},
			wantReuse: true,
		},
	}

	for _, arm := range arms {
		arm := arm
		t.Run(arm.name, func(t *testing.T) {
			runRoot := t.TempDir()
			binDir := filepath.Join(runRoot, "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatalf("建 bin 目录失败：%v", err)
			}
			homeDir := filepath.Join(runRoot, "home")
			if err := os.MkdirAll(homeDir, 0o755); err != nil {
				t.Fatalf("建 home 目录失败：%v", err)
			}
			// 假仓根：脚本逐字拷贝 + 现签工具（ROOT 由脚本路径推导 ⇒ 报告落临时目录）。
			runnerDir := filepath.Join(runRoot, "maestro")
			toolsDir := filepath.Join(runnerDir, "tools")
			if err := os.MkdirAll(toolsDir, 0o755); err != nil {
				t.Fatalf("建假仓根失败：%v", err)
			}
			runnerCopy := filepath.Join(runnerDir, "run-default-sidebar-245.sh")
			if err := os.WriteFile(runnerCopy, runnerBytes, 0o755); err != nil {
				t.Fatalf("写脚本副本失败：%v", err)
			}
			if err := os.WriteFile(filepath.Join(toolsDir, "mint-jwt-envfile.py"), mintBytes, 0o644); err != nil {
				t.Fatalf("写现签工具副本失败：%v", err)
			}
			for name, body := range map[string]string{
				"maestro": maestroSidebarStubMaestro,
				"node":    maestroSidebarStubNode,
				"ssh":     maestroSidebarStubSSH,
				"curl":    maestroSidebarStubCurl,
				"browser": maestroSidebarStubNoop,
			} {
				if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
					t.Fatalf("写 %s 替身失败：%v", name, err)
				}
			}
			jdkHome := filepath.Join(runRoot, "jdk")
			if err := os.MkdirAll(filepath.Join(jdkHome, "bin"), 0o755); err != nil {
				t.Fatalf("建 jdk 替身目录失败：%v", err)
			}
			if err := os.WriteFile(filepath.Join(jdkHome, "bin", "java"), []byte(maestroSidebarStubNoop), 0o755); err != nil {
				t.Fatalf("写 java 替身失败：%v", err)
			}
			profileDir := filepath.Join(runRoot, "maestro-profile")
			portsState := filepath.Join(runRoot, "ports.state")
			nodeLog := filepath.Join(runRoot, "node.log")

			overrides := map[string]string{
				"HOME":                homeDir,
				"PATH":                binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"MAESTRO_BIN":         filepath.Join(binDir, "maestro"),
				"MAESTRO_JAVA_HOME":   jdkHome,
				"MAESTRO_CHROME_BIN":  filepath.Join(binDir, "browser"),
				"SEED_SSH_HOST":       "stub245",
				"BASE_URL":            "http://127.0.0.1:9",
				"PROBE_CDP_PORT":      "19224",
				"STUB_PROFILE_DIR":    profileDir,
				"STUB_PORTS_STATE":    portsState,
				"STUB_NODE_LOG":       nodeLog,
				"STUB_MAESTRO_MODE":   arm.maestroMode,
				"STUB_MAESTRO_RC":     arm.maestroRC,
				"STUB_SEED_TAB_RC":    "0",
				"STUB_SEED_PROBE_RC":  "0",
				"STUB_ASSERT_RC":      "0",
				"ADMIN_PASSWORD":      "",
				"MAESTRO_SCREEN_SIZE": "1440x1400",
				"TMPDIR":              runRoot,
				"GIT_TERMINAL_PROMPT": "0",
			}
			cmd := exec.Command("bash", runnerCopy)
			cmd.Env = maestroSidebarEnv(overrides)

			var out strings.Builder
			cmd.Stdout = &out
			cmd.Stderr = &out
			runErr := cmd.Run()

			gotExit := 0
			if runErr != nil {
				var ee *exec.ExitError
				if errors.As(runErr, &ee) {
					gotExit = ee.ExitCode()
				} else {
					t.Fatalf("脚本未正常退出：%v\n%s", runErr, out.String())
				}
			}

			// 找到唯一一份 summary.txt（假仓根下）。
			summaryPath := ""
			matches, _ := filepath.Glob(filepath.Join(runnerDir, "reports", "*", "summary.txt"))
			if len(matches) == 1 {
				summaryPath = matches[0]
			}
			if summaryPath == "" {
				t.Fatalf("找不到唯一 summary.txt（matches=%v）⇒ 无法核对汇总行\n输出：\n%s", matches, out.String())
			}
			summaryBytes, err := os.ReadFile(summaryPath)
			if err != nil {
				t.Fatalf("读 summary.txt 失败：%v", err)
			}
			summary := string(summaryBytes)

			// ★ 量具自证：替身 node 被调到过；flow 层 seed 调用与否符合该臂前提。
			logBytes, err := os.ReadFile(nodeLog)
			if err != nil {
				t.Fatalf("读 node 替身日志失败（替身一次都没被调到 ⇒ 门是恒绿门）：%v\n输出：\n%s", err, out.String())
			}
			nodeLogText := string(logBytes)
			if !strings.Contains(nodeLogText, "seed-session.mjs") {
				t.Errorf("替身 node 日志里没有 seed-session.mjs 调用 ⇒ 预置会话路径没被测到\n日志：\n%s", nodeLogText)
			}
			hasReuse := strings.Contains(nodeLogText, "--reuse-tab")
			if hasReuse != arm.wantReuse {
				t.Errorf("flow 层 seed（--reuse-tab）被调到 = %v，期望 %v\n日志：\n%s",
					hasReuse, arm.wantReuse, nodeLogText)
			}

			if gotExit != arm.wantExit {
				t.Errorf("退出码 = %d，期望 %d\n汇总：\n%s\n输出：\n%s", gotExit, arm.wantExit, summary, out.String())
			}
			if !strings.Contains(out.String(), arm.wantVerdict) {
				t.Errorf("stdout 里没有 %q\n输出：\n%s", arm.wantVerdict, out.String())
			}
			for _, want := range arm.wantSummary {
				if !strings.Contains(summary, want) {
					t.Errorf("summary.txt 里没有 %q\n汇总：\n%s", want, summary)
				}
			}
		})
	}
}

// maestroSidebarEnv 组装脚本环境：先剔除可能污染判定的继承键，再追加覆盖项。
func maestroSidebarEnv(overrides map[string]string) []string {
	dropPrefixes := []string{
		"HOME=", "PATH=", "MAESTRO_", "SEED_", "PROBE_CDP_PORT=", "STUB_",
		"ADMIN_USER=", "ADMIN_PASSWORD=", "ADMIN_DISPLAY_NAME=", "BASE_URL=",
		"TMPDIR=", "GIT_TERMINAL_PROMPT=",
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		skip := false
		for _, p := range dropPrefixes {
			if strings.HasPrefix(kv, p) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}
