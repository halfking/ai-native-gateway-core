package deploygate_test

// deploy_gate_script_source_path_gate_test.go —— 门：仓内 shell 脚本**不得**用
// 仓内相对软链 `scripts/deploy-lib/` 的路径去 source 共享部署库（★ SSOT ★）。
//
// # 这道门守什么
//
// 仓内 `scripts/deploy-lib` 是**指向仓外的相对软链**（`../../../deploy-lib`）：
//
//	⇒ 它只在**规范 checkout 深度**下解析得到；
//	⇒ 在**隔离 worktree**（★ 部署动作必须在「HEAD==origin/main 且工作树干净」的
//	  独立树里做 ★ ⇒ 典型就是 `/tmp/lgw-*` ★）里**悬空**；
//	⇒ 于是 `source .../deploy-lib/targets.sh` ⇒ `No such file or directory`。
//
// ★ ★ **2026-12-15 实测：245 部署就是死在这一行** ★
//
//	scripts/ops/sync-admin-password-from-env.sh:51
//	  ⇒ `scripts/deploy-lib/targets.sh: No such file or directory`
//	  ⇒ 部署脚本判「admin 密码同步失败」⇒ **自动回滚**
//	  ⇒ 候选已就绪、★ nginx 已切流、★ 身份仲裁已过、★ 却因**这一行**被打回。
//
// ★ 而**闸门当时是绿的** ⇒ 因为 `DD_GUARDED_DOMAINS` 的规则只匹配
// ★ `scripts/deploy-*.sh`（★ **顶层** ★）⇒ ★ `scripts/ops/*.sh` **无任何规则命中**
// ★ ⇒ ★ **改了部署路径上的脚本却没有任何门会看它** ★（★ 结构性不可见 ★）。
//
// # 判据（三条）
//
// ① 【行为】★ 仓内**所有 git 跟踪的** `.sh` 里，★ 凡 `source`／`.` 命令的目标路径
//    里出现 `deploy-lib/`（★ 仓内相对软链目录 ★）⇒ ★ 判红。
//    ★ 合规口径只有两种：★ `deploy-lib-resolve.sh`（★ SSOT 解析器 ★）与
//    ★ `$AIAN_DEPLOY_LIB/...`（★ 解析器解析出来的绝对路径 ★）。
// ② 【对照臂】★ 注入一行硬编码 source ⇒ ★ 判据必须抓到它（★ 有牙 ★）；
//    ★ 同时注入合规形态 ⇒ ★ 判据**不得**误伤（★ 不许把判据写成「见 deploy-lib 就红」★）。
// ③ 【正面】★ 仓内必须**确实**存在走 `$AIAN_DEPLOY_LIB` 的脚本 ⇒ ★ 否则判据可能
//    因为「没有样本」而恒绿（★ 恒绿的门不是门 ★）。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// sourceCmdRe —— 一行**命令**形态的 source／`.`（★ 注释行由调用方先剔除 ★）。
var sourceCmdRe = regexp.MustCompile(`^\s*(?:source|\.)\s+(.+)$`)

// deployLibSymlinkDir —— 仓内相对软链目录名（★ 含尾部斜杠 ★）。
//
// ★ 为什么带斜杠：★ `deploy-lib-resolve.sh`（★ 解析器 ★）与 `deploy-lib.legacy/`
// ★ （★ 退役的**仓内**副本 ★）**都不该**被误判 ⇒ ★ 只有「目录 `deploy-lib/`」才是
// ★ 那根**指向仓外**的悬空软链 ★。
const deployLibSymlinkDir = "deploy-lib/"

// findHardcodedDeployLibSources —— 返回「硬编码软链 source」的行号（★ 1 起 ★）。
func findHardcodedDeployLibSources(content string) []int {
	var hits []int
	for i, ln := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(ln)
		// ★ 注释行不算命令：★ `# shellcheck source=deploy-lib/targets.sh` 是
		// ★ **给 shellcheck 的提示**、★ 不是真的 source ⇒ 不得计入。
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		m := sourceCmdRe.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		if strings.Contains(m[1], deployLibSymlinkDir) {
			hits = append(hits, i+1)
		}
	}
	return hits
}

// TestScriptSourcesDoNotHardcodeDeployLibSymlink —— 判据①（★ 行为 ★）。
func TestScriptSourcesDoNotHardcodeDeployLibSymlink(t *testing.T) {
	tracked := gitTrackedFiles(t)
	scanned := 0
	for _, rel := range tracked {
		if !strings.HasSuffix(rel, ".sh") {
			continue
		}
		// ★ `scripts/deploy-lib` 是软链 ⇒ 它**不在**跟踪集里；★ 而
		// ★ `scripts/deploy-lib.legacy/**` 是**仓内**副本 ⇒ 它 source 自己
		// ★ 的仓内文件是安全的（★ 不会悬空 ★）⇒ 跳过。
		if strings.HasPrefix(rel, "scripts/deploy-lib/") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("../../", rel))
		if err != nil {
			t.Fatalf("读 %s: %v", rel, err)
		}
		scanned++
		for _, line := range findHardcodedDeployLibSources(string(b)) {
			t.Errorf("%s:%d 硬编码了仓内相对软链 `deploy-lib/` 的 source 路径 ⇒ "+
				"★ 隔离 worktree（★ /tmp/lgw-* ★）里该软链**悬空** ⇒ "+
				"★ 部署会在这一步报 `No such file or directory` ★（★ 2026-12-15 245 部署实测 ★）⇒ "+
				"★ 改走 `scripts/deploy-lib-resolve.sh` + `$AIAN_DEPLOY_LIB` ★",
				rel, line)
		}
	}
	if scanned == 0 {
		t.Fatal("一个 .sh 都没扫到 ⇒ 判据面失效（★ 门是空的 ★）")
	}
}

// TestScriptSourcePathGateHasTeeth —— 判据②（★ 对照臂 ★）。
func TestScriptSourcePathGateHasTeeth(t *testing.T) {
	// ★ 对照臂：★ 硬编码形态必须被抓到。
	bad := "#!/usr/bin/env bash\n" +
		"SCRIPT_DIR=\"$(cd \"$(dirname \"${BASH_SOURCE[0]}\")\" && pwd)\"\n" +
		"source \"$SCRIPT_DIR/../deploy-lib/targets.sh\"\n"
	if hits := findHardcodedDeployLibSources(bad); len(hits) != 1 || hits[0] != 3 {
		t.Errorf("硬编码 source 未被抓到（★ 命中行号 %v ★）⇒ 这道门恒绿 ⇒ "+
			"★ 接线被删也发现不了 ★", hits)
	}
	// ★ 正面：★ 合规形态必须**不被**误伤（★ 两款 ★）。
	good := "#!/usr/bin/env bash\n" +
		"source \"$ROOT/scripts/deploy-lib-resolve.sh\"\n" +
		"source \"$AIAN_DEPLOY_LIB/targets.sh\"\n" +
		"# shellcheck source=deploy-lib/targets.sh\n" +
		"# source \"$SCRIPT_DIR/../deploy-lib/targets.sh\"\n"
	if hits := findHardcodedDeployLibSources(good); len(hits) != 0 {
		t.Errorf("合规形态被误伤（★ 命中行号 %v ★）⇒ 判据过宽", hits)
	}
}

// TestScriptSourcePathGateHasPositiveSamples —— 判据③（★ 正面样本 ★）。
//
// ★ 没有样本的门是恒绿的门：★ 若仓内**没有任何**脚本走 `$AIAN_DEPLOY_LIB`
// ★ ⇒ ★ 上面的判据①就算全红也可能是「判据根本没在工作」★ ⇒ 必须显式钉住。
func TestScriptSourcePathGateHasPositiveSamples(t *testing.T) {
	tracked := gitTrackedFiles(t)
	samples := 0
	for _, rel := range tracked {
		if !strings.HasSuffix(rel, ".sh") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("../../", rel))
		if err != nil {
			continue
		}
		if strings.Contains(string(b), "AIAN_DEPLOY_LIB") {
			samples++
		}
	}
	if samples == 0 {
		t.Fatal("仓内没有一个脚本走 `$AIAN_DEPLOY_LIB` ⇒ 判据①可能恒绿（★ 无样本 ★）")
	}
	t.Logf("★ 正面样本 %d 个脚本走 `$AIAN_DEPLOY_LIB` ★", samples)
}
