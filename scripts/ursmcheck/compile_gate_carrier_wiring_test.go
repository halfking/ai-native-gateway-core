package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// compile_gate_carrier_wiring_test.go —— ★★ 「载体面接线判据」（★ 2026-11-30 · L198 轮）
//
// # 这道门补的是哪块缺口
//
//	★ 编译门（`compile_gate_test.go`）住在**门套件**里 ⇒ 它在 `make guards` / 官方门
//	  `verify.sh` 上跑 ⇒ ★★ 但 **codeup 载体的快门只跑 `make guards-fast`**（★ 慢门
//	  不进快门）⇒ ⇒ ⇒ ★ **编译门在流水线上不在执行路径上** ⇒ ⇒ 载体面上真正跑的
//	  编译检查只有 `go build ./...` 一步（★ **不含测试文件**、★★ **不含搜索面自检**、
//	  ★★ **不含负控**）⇒ ⇒ ⇒ 「门读数含编译面」**只覆盖本地/官方门**，★★ **不覆盖
//	  流水线** ⇒ ⇒ ⇒ 这是**执行面缺口**（★ 自证型门第四形态：★ 文件在、门绿、CI
//	  根本不跑它）。
//	★ ⇒ 本轮把编译门接进载体（★ `.workflow/main-verify.yml` 一条**非注释行**调
//	  `make guards-compile-gate`）⇒ ⇒ ★★ 但「接了」这件事**本身**也需要判据 ⇒ ⇒
//	  ⇒ ★★ 「**下次有人把那一行删了**」必须当场红 ⇒ ⇒ ⇒ 本门就是那道判据。
//
// # 三条判据
//
//	C2 ★ **载体必须真的调这道编译门**：★ 按**远端宿主**推导在跑的载体目录
//	   （★ 复用 `ciCarrierPipelineConfigs` ⇒ 与 `ci_carrier_truth_test.go` **同一口径**）
//	   ⇒ ⇒ 载体里必须有**非注释行**、且**整条命令就是** `make guards-compile-gate`。
//	C3 ★ **匹配器有牙（合成负控）**：★ 注释行 / `echo` 包装 / 后缀命令 / 别的 target /
//	   `make guards`（快门）**都不得**被判成「载体在跑编译门」⇒ ⇒ ★★ 否则 C2 恒绿。
//	C4 ★ **载体侧预算不得倒挂**：★ 载体单跑这一门时的 `-timeout=` 必须 **大于**门内
//	   整门总预算（★ 25 min）⇒ ⇒ 否则包的 `testing` 超时 panic 会**先**发作（★ 腰斩 ⇒
//	   ★ 假红比没有门更坏）⇒ ⇒ ★★ 这条关系做成判据，★ 而不是注释里的纪律。
//
// # ★★ 为什么这道门自己**不能**当「载体在跑」的证据
//
//	★ 载体那一步跑的就是 `make guards-compile-gate` ⇒ ⇒ ⇒ **本门在载体上跑时**，
//	  它读到的是「自己所在的那一行」⇒ ⇒ ★★ **删掉那一行 ⇒ 编译门在 CI 上根本不跑**
//	  ⇒ ⇒ ⇒ **CI 上不会红**（★ 这不是缺陷，★ 是必然：★ 没跑的东西不会报红）★ ⇒ ⇒
//	  ⇒ ★★ 本门的牙只长在**本地/官方门**那条路上（★ `make guards` / `verify.sh`
//	  ⇒ ⇒ ★ 那条路上本门**会**跑 ⇒ ⇒ ★★ 删掉载体接线 ⇒ ⇒ ★★ **本地/官方门当场红**）。
//	★ ⇒ ⇒ ★★ 与 `ci_carrier_truth_test.go` 的 C3 **同族**（★ 同一个形态：★ 判
//	  「载体在不在跑门」的那个判据，**自己住在被它审判的那个体系里**）★★。

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// compileGateCarrierCommand 是「载体调用编译门」的那条**完整命令**（★ 逐字）。
//
// ★ ★★ **为什么要求「整条命令就是它」**：★ 若只判「这一行里出现过这个字符串」⇒ ⇒
// ★★ `echo "make guards-compile-gate"`、★ `make guards-compile-gate && echo done`
// ★★ 都会被判成「在跑」⇒ ⇒ ⇒ ★★ **假满足**（★ 仓内 `guards-sync.sh` 记的就是这个坑：
// ★★ 「注释里写不算」「命令必须完整」）★★ ⇒ ⇒ ★★ ⇒ 本判据只认**整行等于**本常量。
const compileGateCarrierCommand = "make guards-compile-gate"

// compileGateCarrierHasCompileGateStep 判断「载体内容里是否有一行**真的在执行**编译门」。
//
// ★ ★★ **为什么不用正则**：★ 正则很难同时表达「非注释行」＋「整条命令就是它」
// ★★ （★ `^[^#\n]*\bmake\s+guards-compile-gate\s*$` 会把 `echo make guards-compile-gate`
// ★★ 也判成真 ⇒ ★★ 假满足）⇒ ⇒ ★★ ⇒ 逐行**去空白后**做**整串相等**判定。
func compileGateCarrierHasCompileGateStep(content []byte) bool {
	for _, line := range strings.Split(string(content), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == compileGateCarrierCommand {
			return true
		}
	}
	return false
}

// TestCompileGateCarrierWiringIsPresent 是 C2：★ **在跑的载体必须真的执行编译门**。
//
// ★ ★★ **为什么这条不能省**：★ 「接进载体」是一次**编辑**⇒ ⇒ 编辑会被回滚、
// ⇒ ⇒ 会被重构、⇒ ⇒ 会被下一个人当噪音删掉⇒ ⇒ ★★ ⇒ ★ 只有会红的判据守得住。
func TestCompileGateCarrierWiringIsPresent(t *testing.T) {
	root := compileGateRepoRoot(t)
	dirs, configs := ciCarrierPipelineConfigs(t, root)

	// ★ 量具自检：★ 找不到任何流水线配置 ⇒ C2 判不到任何东西 ⇒ 恒绿。
	if len(configs) == 0 {
		t.Fatalf("★ ★★ 仓内找不到任何流水线配置（查过 %v）⇒ ⇒ 量具失效，"+
			"「载体在不在跑编译门」这件事本门判不了", dirs)
	}
	t.Logf("在跑的流水线配置（目录 %v）：%s", dirs, strings.Join(configs, ", "))

	for _, rel := range configs {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("读流水线配置 %s 失败：%v", rel, err)
			continue
		}
		if !compileGateCarrierHasCompileGateStep(b) {
			t.Errorf("★ ★★ 流水线配置 %s **没有在执行编译门** ★★ ⇒ ⇒ "+
				"编译面在 CI 上是**空转**的（★ 本地绿、CI 也绿，★ 但 CI 从没跑过它）。\n"+
				"   修法：在该配置的 step 里加一条**非注释行**的 `%s`（★ 整条命令就是它，★ 别写成 echo）。\n"+
				"   ★ 注意：★ `.github/workflows/` 不在本仓的执行路径上（★ 远端是 codeup）⇒ ⇒\n"+
				"     往那个目录里加 step **不会**让门在 CI 上跑起来。",
				rel, compileGateCarrierCommand)
		}
	}
}

// TestCompileGateCarrierMatcherHasTeeth 是 C3：★ **匹配器必须有牙**（★ 合成负控）。
//
// ★ ★★ **为什么必须自证**：★ C2 的判据是「载体里有一行等于某常量」⇒ ⇒ ★★ 若那个
// ★★ 匹配器写得太松（★ 如「出现过这个子串就算」）⇒ ⇒ ⇒ ★★ C2 **恒绿** ⇒ ⇒ ⇒
// ★★ **假绿比没有门更坏**（★ 仓内纪律：★ 「天天红的门没人信」★ / ★「恒绿的门没人看」）。
func TestCompileGateCarrierMatcherHasTeeth(t *testing.T) {
	negative := []struct {
		name    string
		content string
	}{
		{"注释行", "            # make guards-compile-gate\n"},
		{"echo 包装（带引号）", "            echo \"make guards-compile-gate\"\n"},
		{"echo 包装（不带引号）", "            echo make guards-compile-gate\n"},
		{"命令后面还挂着别的命令", "            make guards-compile-gate && echo done\n"},
		{"target 名相近但不是它", "            make guards-compile-gate-extra\n"},
		{"只有快门（不是编译门）", "            make guards-fast\n"},
		{"只有全量门（不是编译门）", "            make guards\n"},
	}
	for _, c := range negative {
		if compileGateCarrierHasCompileGateStep([]byte(c.content)) {
			t.Errorf("★ ★★ 匹配器**没有牙** ★★ ⇒ ⇒ 「%s」这行**不该**被判成"+
				"「载体在执行编译门」，★ 但它被判成了 ⇒ ⇒ ⇒ C2 会**恒绿**", c.name)
		}
	}

	positive := []struct {
		name    string
		content string
	}{
		{"真实形态（缩进 + 整条命令）", "                make guards-compile-gate\n"},
		{"行尾有空白", "                make guards-compile-gate   \n"},
	}
	for _, c := range positive {
		if !compileGateCarrierHasCompileGateStep([]byte(c.content)) {
			t.Errorf("★ ★★ 匹配器**过严** ★★ ⇒ ⇒ 「%s」这行**应该**被判成"+
				"「载体在执行编译门」，★ 但它没被判出来", c.name)
		}
	}
	t.Logf("★ 匹配器自证通过：★ %d 条负控全部被拒、★ %d 条正控全部被认",
		len(negative), len(positive))
}

// TestCompileGateCarrierBudgetNotInverted 是 C4：★ **载体侧预算不得与门内预算倒挂**。
//
// ★ ★★ **为什么这条必须是判据**：★ 编译门**自带整门总预算**（★ 25 min，★ 锚在测试
// ★★ 二进制启动）⇒ ⇒ ★★ 载体单跑它时给的 `-timeout=` 必须 **大于**它 ⇒ ⇒ ★★ 否则
// ★★ 包的 `testing` 超时 panic 会**先**发作（★ panic 不跑其它 goroutine 的 defer ⇒
// ★★ **腰斩** ⇒ ⇒ ★★ 假红比没有门更坏）★★ ⇒ ⇒ ★★ 「注释里写 1800s」约束不了任何人。
//
// ★ ★★ **为什么还要判 `-run` 过滤**：★ 若 target 忘了 `-run 'TestCompileGate'` ⇒ ⇒
// ★★ 它会跑**整个慢门包**（★ 200+ 个门文件、★ 实测 500s+）⇒ ⇒ ⇒ ★★ 载体那一步会
// ★★ **超时**（★ 而超时在 codeup 侧表现为「job 失败」⇒ ⇒ ★★ 归因很难）★★ ⇒ ⇒ ★★
// ★★ ⇒ 「载体单跑这一门」这件事必须**真的**只跑这一门。
func TestCompileGateCarrierBudgetNotInverted(t *testing.T) {
	root := compileGateRepoRoot(t)
	mk, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("读 Makefile 失败：%v", err)
	}

	// 取 `guards-compile-gate:` target 的命令行（★ target 的第一条缩进行）。
	cmdLine := ""
	inTarget := false
	for _, line := range strings.Split(string(mk), "\n") {
		if strings.HasPrefix(line, "guards-compile-gate:") {
			inTarget = true
			continue
		}
		if !inTarget {
			continue
		}
		if strings.HasPrefix(line, "\t") {
			cmdLine = line
			break
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		break // 出了 target（下一个非缩进行）
	}
	if cmdLine == "" {
		t.Fatalf("★ Makefile 里找不到 `guards-compile-gate:` target 的命令行 ⇒ ⇒ "+
			"★ 载体那一步（`%s`）**无门可跑**", compileGateCarrierCommand)
	}

	// ① 必须带 `-run 'TestCompileGate'` 过滤（★ 否则跑的是整个慢门包）。
	if !strings.Contains(cmdLine, "-run") || !strings.Contains(cmdLine, "TestCompileGate") {
		t.Fatalf("★ ★★ `guards-compile-gate` 的命令行**没有**用 `-run 'TestCompileGate'` 过滤 ★★ ⇒ ⇒ "+
			"★ 它会跑**整个** scripts/ursmcheck 包（★ 200+ 个门文件）⇒ ⇒ ⇒ 载体那一步会超时 ⇒ ⇒ "+
			"★ 红的归因会指向「CI 慢」而不是真正的原因：\n%s", cmdLine)
	}

	// ② 预算必须大于门内整门总预算（★ 且留 ≥1 min 余量）。
	m := compileGateTimeoutRE.FindStringSubmatch(cmdLine)
	if m == nil {
		t.Fatalf("★ ★★ `guards-compile-gate` 的命令行**没有** `-timeout=` ★★ ⇒ ⇒ "+
			"★ 它会落回 `go test` 的默认单包超时（★ 10m）⇒ ⇒ ⇒ 比门内总预算还小 ⇒ ⇒ ⇒ "+
			"★ **必腰斩**（★ 包的 `testing` 超时 panic 会先发作）：\n%s", cmdLine)
	}
	n, perr := strconv.Atoi(m[1])
	if perr != nil {
		t.Fatalf("★ 解析 `-timeout=%s` 失败：%v", m[1], perr)
	}
	got := time.Duration(n) * time.Second
	if got <= compileGateTotalBudget {
		t.Fatalf("★ ★★ 预算倒挂 ★★ ⇒ ⇒ 载体侧单包预算 **%v** ≤ 门内整门总预算 **%v** ⇒ ⇒ ⇒ "+
			"★ 包的 `testing` 超时 panic 会**先**发作（★ **腰斩** ⇒ ★ 假红比没有门更坏）⇒ ⇒ ★★ "+
			"★ 请把 `-timeout=` 提到 **>%v**（★ 并留 ≥1min 余量）：\n%s",
			got, compileGateTotalBudget, compileGateTotalBudget, cmdLine)
	}
	if got < compileGateTotalBudget+time.Minute {
		t.Fatalf("★ ★★ 载体侧预算余量不足 ★★ ⇒ ⇒ `-timeout=%v` 与门内总预算 %v 之间只有 %v ⇒ ⇒ "+
			"★ 余量被「构建测试二进制」的开销吃掉就会腰斩 ⇒ ⇒ ★ 请留 ≥1min：\n%s",
			got, compileGateTotalBudget, got-compileGateTotalBudget, cmdLine)
	}

	t.Logf("★ 载体侧预算自证通过：★ `-timeout=%v` > 门内整门总预算 %v（★ 余量 %v）；★ `-run` 过滤在位",
		got, compileGateTotalBudget, got-compileGateTotalBudget)
}

// compileGateCarrierTargetNames 列出 Makefile 里以 `guards-` 开头的 target 名。
//
// ★ ★★ **为什么本门要留这个辅助函数**：★ 它让「新增 target 是否在载体上有调用点」
// ★★ 这件事**可被查**（★ 下一个人新增一个 `guards-*` target 却忘了接进载体 ⇒ ⇒
// ★★ ⇒ ★ 有人能一条命令查出来）★★ ⇒ ⇒ ★ ★★ 但**判据**只针对本门自己（★ 那是
// ★★ 「本门所守护的那条接线」）⇒ ⇒ ★★ 全局扫描留给下一轮（★ 现在做会把「所有慢门
// ★★ target」都拖进载体预算 ⇒ ⇒ ★★ 那是**预算事故**，★ 不是修复）。
func compileGateCarrierTargetNames(mk []byte) []string {
	var out []string
	for _, line := range strings.Split(string(mk), "\n") {
		if !strings.HasPrefix(line, "guards-") {
			continue
		}
		name, _, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		out = append(out, name)
	}
	return out
}

// TestCompileGateCarrierTargetIsDeclared 是**辅助自检**：★ 本门自己依赖的 target
// 必须真的存在（★ 否则 C4 的解析会走到空命令行那条路）。
func TestCompileGateCarrierTargetIsDeclared(t *testing.T) {
	root := compileGateRepoRoot(t)
	mk, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("读 Makefile 失败：%v", err)
	}
	names := compileGateCarrierTargetNames(mk)
	found := false
	for _, n := range names {
		if n == "guards-compile-gate" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("★ Makefile 里没有 `guards-compile-gate` target ⇒ ⇒ 载体那一步"+
			"（`%s`）**无门可跑**（★ 仓内 `guards-*` target 共 %d 个）",
			compileGateCarrierCommand, len(names))
	}
	t.Logf("★ `guards-compile-gate` target 在位（★ 仓内 `guards-*` target 共 %d 个）", len(names))
}
