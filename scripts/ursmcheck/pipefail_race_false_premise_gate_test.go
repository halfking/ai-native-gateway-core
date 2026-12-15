package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// pipefail_race_false_premise_gate_test.go —— 台账的【假前提活跃断言】门（2026-12-16 L434 轮末笔）
//
// # ★ 为什么补这道门（★ 缺口是 verifier 抓出来的 ★）
//
// ★ L434 轮把「管道退出码被命令替换丢弃」这个**假前提**从台账里拔掉了（★ 实测：
//   `set -o pipefail; x=$(false | true); echo $?` ⇒ **退出码 1** ⇒ 命令替换**继承** pipefail
//   ⇒ 管道码**没有被丢弃**、★ 它成为赋值语句的退出状态 ★）★
// ★ 但 ★★ **只改了 reason 列、★ evidence 列漏了两行** ★★（★ `tests/push_ff_guard_test.sh:238`
//   与 `:239` ★）⇒ ★ **两个门都没抓出来** ★：
//   ★ ① `pipefail_race_threshold_wording_test.go` ⇒ 只校验**判据量／形态**、★ **不查这句短语** ★
//   ★ ② 当轮的自检脚本 ⇒ 只扫「100,000 B 不翻」「≳100 KB」两类模式、★ **也没覆盖到** ★
// ⇒ ⇒ **下一行被改时同样的漏法会再来一次** ⇒ ⇒ ★ **本门把它钉住** ★
//
// # ★ 判据（★ 只有一条、★ 但要有牙 ★）
//
// ★ 台账每一行的 **reason ／ evidence 两列**里、★ 若出现「退出码被（命令替换）丢弃」这句短语 ⇒
//   ★ 它**必须**处在**留痕引述**语境里（★ 即：短语之前 60 字内出现「留痕／原写／原 reason 写／
//     原 evidence 写／原裁决／原口径／假前提」之一 ★）★
//   ★ 否则 ⇒ ★ 它就是把假前提**当事实写** ⇒ ★ 判红 ★
//
// ★ ★★ **为什么允许引述 ★★**：★ 台账的纪律是「★ 就地订正并保留『原写 X』留痕 ★」⇒ ★
//   **引述是纪律要求的**、★ **断言是要拔除的** ⇒ ★ 两者必须**分开判** ★
//   （★ 实测：★ 当前台账该短语共 163 处、★ 全部落在留痕标记 **15 字**之内；★
//     而短变体「退出码被丢弃」实测 **0 处** ⇒ ★ 把变体一并查**不产生假阳** ★）★
//
// # ★ 本门**自己**读台账、★ 自己判 ★
//
// ★ 不调用量具、★ 不复用别门的解析器 ⇒ ★ 与量具、与其它门**零漂移** ★
//
// # ★ 负控（★ 证明判据真有牙 ★）★★
//
// ★ 臂①：★ 造一行**活跃断言**（★ 无留痕标记 ★）⇒ ★ **必须**报红 ★
// ★ 臂②：★ 造一行**留痕引述**（★ 有留痕标记 ★）⇒ ★ **必须**不报红 ★
// ★ 臂③：★ 造一行**别的变体**（★ 「退出码被丢弃」★）⇒ ★ **必须**报红 ★
//   （★ 证明它查的是**概念**、★ 而不只是某一句原话 ★）

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const (
	// fpLedgerRel ＝ 被验的台账（★ 相对仓根 ★）。
	fpLedgerRel = "scripts/ursmcheck/pipefail_race_ledger.tsv"
	// fpTraceWindow ＝ 留痕标记允许出现在短语之前的最大字符数（★ 实测最大 15、★ 取 60 留余量 ★）。
	fpTraceWindow = 60
)

// fpFalsePremiseRe ＝ ★ 要拔除的那句假前提（★ 含短变体 ★）。
//
// ★ 为什么连短变体一起查：★ 只查长句会漏掉「退出码被丢弃」这类**改写** ★
// ⇒ ★ 查**概念**、★ 而不只是某一句原话 ★（★ 负控臂③ 专门盯这条 ★）。
var fpFalsePremiseRe = regexp.MustCompile(`退出码被(?:命令替换)?丢弃`)

// fpTraceMarkers ＝ ★ 合法引述（★ 留痕 ★）的标记 ★。
//
// ★ 这张表是**按台账里真实出现的写法**枚举出来的（★ 实测：★ 163 处命中里、★
//
//	前置写法只有「★ 留痕 ★」与「★ 原 reason 写 ★」两类 ⇒ ★ 另留了同族的「★ 原 evidence 写 ★」
//	「★ 原写 ★」「★ 原裁决 ★」「★ 原口径 ★」「★ 假前提 ★」以免下轮措辞一变就假红 ★）。
var fpTraceMarkers = []string{
	"留痕",
	"原写",
	"原 reason 写",
	"原 evidence 写",
	"原裁决",
	"原口径",
	"假前提",
}

// fpRow ＝ 台账一行的最小视图（★ 只取门要用到的四列 ★）。
type fpRow struct {
	file     string
	line     string
	reason   string
	evidence string
}

// fpRows ＝ 读台账 ⇒ 行视图（★ 自己解析、★ 不依赖别门 ★）。
func fpRows(t *testing.T) []fpRow {
	t.Helper()
	root := fpRepoRoot(t)
	p := filepath.Join(root, fpLedgerRel)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("★ 读台账失败：%v", err)
	}
	var out []fpRow
	hdrSeen := false
	cols := map[string]int{}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if !hdrSeen {
			for i, c := range f {
				cols[c] = i
			}
			if _, ok := cols["verdict"]; !ok {
				continue
			}
			hdrSeen = true
			continue
		}
		get := func(name string) string {
			i, ok := cols[name]
			if !ok || i >= len(f) {
				return ""
			}
			return f[i]
		}
		out = append(out, fpRow{
			file:     get("file"),
			line:     get("line"),
			reason:   get("reason"),
			evidence: get("evidence"),
		})
	}
	if len(out) == 0 {
		t.Fatalf("★ 台账为空 ⇒ 分母为 0 ⇒ 拒绝出结论")
	}
	return out
}

// fpRepoRoot ＝ 仓根（★ 从本文件向上找 go.mod ★）。
func fpRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("★ 取工作目录失败：%v", err)
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("★ 找不到仓根（go.mod）")
	return ""
}

// fpIsTrace ＝ ★ 这处短语是不是**留痕引述** ★。
func fpIsTrace(text string, at int) bool {
	back := text
	if at > len(back) {
		back = back[:len(back)]
	}
	start := at - fpTraceWindow
	if start < 0 {
		start = 0
	}
	window := back[start:at]
	for _, m := range fpTraceMarkers {
		if strings.Contains(window, m) {
			return true
		}
	}
	return false
}

// fpJudge ＝ ★ 判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
func fpJudge(rows []fpRow) []string {
	var out []string
	for _, r := range rows {
		for _, col := range []struct {
			name string
			text string
		}{{"reason", r.reason}, {"evidence", r.evidence}} {
			for _, loc := range fpFalsePremiseRe.FindAllStringIndex(col.text, -1) {
				if fpIsTrace(col.text, loc[0]) {
					continue
				}
				out = append(out, sprintfFP(r.file, r.line, col.name, col.text[loc[0]:loc[1]]))
			}
		}
	}
	sort.Strings(out)
	return out
}

// sprintfFP ＝ 违例描述（★ 单独一个函数、★ 便于负控比对 ★）。
func sprintfFP(file, line, col, phrase string) string {
	return "★ " + file + ":" + line + " 的 " + col + " 列在**没有留痕引述**的语境里写着 " + phrase +
		"（★ 这就是把假前提当事实 ★）⇒ ★ 改法：换成实测真相（★ 管道码**不被**命令替换丢弃 ★）" +
		"并按纪律补「★ 原写『…』⇒ ★ 假前提 ★」留痕"
}

// TestPipefailRaceNoActiveFalsePremise：★ 主判据 ★。
func TestPipefailRaceNoActiveFalsePremise(t *testing.T) {
	rows := fpRows(t)
	if bad := fpJudge(rows); len(bad) > 0 {
		for _, b := range bad {
			t.Errorf("%s", b)
		}
		t.Fatalf("★ 台账有 %d 处**假前提活跃断言**（★ 留痕引述不算 ★）", len(bad))
	}
}

// TestPipefailRaceFalsePremiseJudgeHasTeeth：★ 负控：★ 证明判据真能抓、★ 且不误伤留痕 ★。
func TestPipefailRaceFalsePremiseJudgeHasTeeth(t *testing.T) {
	// ★ 臂①：★ 活跃断言（★ 无留痕标记 ★）⇒ 必须报红 ★
	active := fpRow{
		file:     "x.sh",
		line:     "1",
		reason:   "取值用：★ 管道退出码被命令替换丢弃 ⇒ ★ benign-value",
		evidence: "★ 叠加用途判据（★ 管道退出码被命令替换丢弃 ★）⇒ ★ **benign-value**",
	}
	if bad := fpJudge([]fpRow{active}); len(bad) != 2 {
		t.Fatalf("★ 臂① 期望 2 处违例（★ reason ＋ evidence 各一 ★）、★ 实得 %d 处：%v", len(bad), bad)
	}
	// ★ 臂②：★ 留痕引述 ⇒ 必须**不**报红 ★
	traced := fpRow{
		file:     "x.sh",
		line:     "1",
		reason:   "取值用：★ 管道退出码**不被**命令替换丢弃；★ 留痕：★ 原写「管道退出码被命令替换丢弃」⇒ ★ **假前提** ⇒ ★ 本轮订正 ★",
		evidence: "★ 留痕：★ 原 evidence 写「退出码被命令替换丢弃」⇒ ★ **假前提** ⇒ ★ 本轮订正 ★",
	}
	if bad := fpJudge([]fpRow{traced}); len(bad) != 0 {
		t.Fatalf("★ 臂② 期望 0 处违例（★ 留痕引述必须被放过 ★）、★ 实得 %d 处：%v", len(bad), bad)
	}
	// ★ 臂③：★ 短变体「退出码被丢弃」⇒ 必须报红（★ 证明查的是概念、★ 不是某一句原话 ★）
	variant := fpRow{
		file:     "x.sh",
		line:     "1",
		reason:   "取值用：★ 管道退出码被丢弃 ⇒ ★ benign-value",
		evidence: "★ 无输出",
	}
	if bad := fpJudge([]fpRow{variant}); len(bad) != 1 {
		t.Fatalf("★ 臂③ 期望 1 处违例（★ 短变体必须被抓 ★）、★ 实得 %d 处：%v", len(bad), bad)
	}
}
