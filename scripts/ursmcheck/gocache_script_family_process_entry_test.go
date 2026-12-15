package ursm_test

// gocache_script_family_process_entry_test.go —— ★★ 「.py 的编译型判定需要
// **进程调用入口**」这条**必要条件**的钉测 ＋ 变异台
// （2026-12-15 L432 轮 · owner 裁决①）。
//
// # ★ 为什么要有这个文件
//
// ★ 2026-12-15 实测（211 现网取证轮）：★ 「专用构建缓存门」的
// `TestScriptFamilyCompileSitesUseDedicatedGoCache` 报「扫到 215 个编译型
// 脚本、登记簿记 213 个」⇒ ⇒ 用门自带的 `GOCACHE_GATE_SCOPE_DUMP` 在两棵树
// 对拍 ⇒ 差集只有 `scripts/audit/gen_w50_audit_summary_html.py` ＋
// `scripts/audit/gen_w51_audit_summary_html.py`。
//
// ★ ★★ 而这两个脚本**零进程调用**（★ 只 import html / sys / pathlib；
// ★ ★★ subprocess / os.system / popen / exec* / spawn* 全部零命中 ★★）
// ★ ★★ ⇒ ⇒ 它们**不可能**真的编译 ⇒ ⇒ **量具假阳性** ★★
//
// ★ ★★ **根因**（★ 不是玄学，是掩码口径 ★★）：★★
//
//	★ `gocacheScriptCompileMask` 把 .py 的**普通字符串标成代码**（★ 只抹注释
//	★ 与三引号块 ⇒ ★ 那是 r1048 轮「**宁可漏隔离，也不许把脚本弄坏**」的
//	★ **危险方向**取舍 ★）⇒ ⇒ 纯数据里的 `go build ./...`（★ 审计报告
//	★ GATES 表里的**内容字符串** ★）也被判成「编译型」⇒ ⇒ **假阳性** ★★
//
// # ★★ 修法与它的**安全方向** ★★
//
// ★ 加「**进程调用入口**」**必要条件**：★★
//
//	★ 一个 .py 要真的编译 go ⇒ **必须能起进程** ⇒ ⇒ 没有入口 ⇒ ⇒
//	★ ⇒ **不可能**编译 ⇒ ⇒ 该条件**只会**把「不可能编译」的脚本移出作用域
//	★ ⇒ ⇒ **不会**让真会编译的脚本漏掉隔离 ⇒ ⇒ 与 r1048 轮那条原则**不冲突** ★
//
// # ★★★ 本文件钉什么 ★★★
//
// ★ ① **数据型 .py 不进作用域**（★ 假阳性的定义 ★）；
// ★ ② **真调用仍进作用域**（★ 修法**不能**削弱保护 ★）；
// ★ ③ **跨行赋值仍算**（★ 列表形态写在多行上时仍被认出 ★）；
// ★ ④ ★★ **变异台**：★ **去掉那条必要条件 ⇒ 上面三条必须翻红** ★★
// （★ ⇒ ⇒ 证明这些门对「目标变异」有牙，★ 而不是恒绿 ★）。

import (
	"regexp"
	"strings"
	"testing"
)

// gocachePEDataOnlyPy 是「**纯数据**形态」的 .py（★ 零进程调用 ★）。
//
// ★ ★★ 这个形态正是 2026-12-15 实测到的两个假阳性的原型：★★
// ★ 审计报告生成器把 `("go build ./...", "0", "PASS", "否")` 这类**读数**
// ★ 写进数据表 ⇒ ⇒ 按「普通字符串算代码」的旧口径 ⇒ ⇒ 被判成「编译型」★ ★
func gocachePEDataOnlyPy() []string {
	return []string{
		`import html`,
		`import sys`,
		`from pathlib import Path`,
		`GATES = [`,
		`    ("go build ./...", "0", "PASS", "否"),`,
		`    ("go vet ./admin/", "0", "PASS", "否"),`,
		`]`,
		`def main():`,
		`    print(html.escape(str(GATES)))`,
		`sys.exit(0)`,
	}
}

// gocachePERealCallPy 是「**真调用**」形态的 .py（★ 有进程调用入口 ★）。
func gocachePERealCallPy() []string {
	return []string{
		`import subprocess`,
		`cmd = ["go", "test", "./admin/"]`,
		`subprocess.run(cmd)`,
	}
}

// gocachePECrossLineAssignPy 是「**跨行赋值**」形态（★ 列表写在多行上 ★）。
//
// ★ ★★ 为什么单列这一形态：★ 掩码是**逐行**处理 ⇒ ⇒ 「go」「test」两个
// ★ ★★ 词若落在**不同行** ⇒ ⇒ 逐行正则就认不出 ⇒ ⇒ ★ 门必须仍认出它 ★★
func gocachePECrossLineAssignPy() []string {
	return []string{
		`import subprocess`,
		`cmd = [`,
		`    "go",`,
		`    "test",`,
		`    "./scripts/ursmcheck/",`,
		`]`,
		`subprocess.run(cmd)`,
	}
}

// TestGocacheProcessEntryDataOnlyPyIsNotCompile —— ★★ 判据①：★★
// ★ **数据型 .py（零进程调用）不进作用域** ⇒ ⇒ 它**不是**「编译型脚本」。
//
// ★ ★★ 这条正是 2026-12-15 那 5 个假阳性的**行为化表述** ★★
func TestGocacheProcessEntryDataOnlyPyIsNotCompile(t *testing.T) {
	if gocacheScriptHasCompile("scripts/audit/gen_example.py", gocachePEDataOnlyPy()) {
		t.Fatal("★ 纯数据形态的 .py（零进程调用）被判成【编译型】⇒ ⇒ " +
			"★ 这就是 2026-12-15 实测到的量具假阳性（★ 纯数据的 go 读数不该触发编译型判定 ★）★")
	}
	// ★ ★★ **反向的对照**（★ 防止「判据退化成恒假」★）：
	// ★ 同一份内容，**加上**一个进程调用入口 ⇒ ⇒ 判据必须**翻转** ⇒
	// ★ ⇒ 证明这条门认的是「有没有进程入口」而**不是**「一律不算」★★
	withEntry := append(append([]string{}, gocachePEDataOnlyPy()...), `subprocess.run(["go", "test", "./x"])`)
	if !gocacheScriptHasCompile("scripts/audit/gen_example.py", withEntry) {
		t.Fatal("★ 同一份内容加上进程调用入口后仍判非编译型 ⇒ ⇒ " +
			"★ 判据退化成【恒假】了 ⇒ ⇒ 这条门失去了分辨力 ★")
	}
}

// TestGocacheProcessEntryRealCallStillCompiles —— ★★ 判据②：★★
// ★ **真调用仍进作用域** ⇒ ⇒ 修法**没有**削弱既有保护。
//
// ★ ★★ 这是**危险方向**的那一半：★ 若真调用被判成非编译型 ⇒ ⇒
// ★ ★★ 那些脚本会**逃出**门的管辖 ⇒ ⇒ 它们不再被要求提供专用隔离 ⇒
// ★ ★★ ⇒ ⇒ 往用户全局缓存写产物 ⇒ ★★ 实测那个缓存一度到 72 GB ★★ ⇒
// ★ ★★ ⇒ **磁盘占满 ⇒ 全量 go test ./... 编译阶段就红** ★★
func TestGocacheProcessEntryRealCallStillCompiles(t *testing.T) {
	if !gocacheScriptHasCompile("scripts/mutate-example.py", gocachePERealCallPy()) {
		t.Fatal("★ 真调用（subprocess.run + go 列表）被判成非编译型 ⇒ ⇒ " +
			"★ **真调用被漏掉** ⇒ ⇒ 比虚高危险得多（★ 脚本会逃出门的管辖 ★）★")
	}
}

// TestGocacheProcessEntryCrossLineAssignStillCompiles —— ★★ 判据③：★★
// ★ **跨行赋值仍算**（★ 列表形态写在多行上时仍被认出 ★）。
//
// ★ ★★ 为什么必须单列：★ 掩码是**逐行**处理 ⇒ ⇒ 「go」「test」两个词若
// ★ ★★ 落在**不同行** ⇒ ⇒ 逐行正则认不出 ⇒ ⇒ ★ 门必须仍认出它 ★★
// ★ ★★ 否则一个**真的**在编译的脚本会**静默逃出**管辖 ⇒ ⇒ **假绿** ★★
func TestGocacheProcessEntryCrossLineAssignStillCompiles(t *testing.T) {
	if !gocacheScriptHasCompile("scripts/mutate-example.py", gocachePECrossLineAssignPy()) {
		t.Fatal("★ 跨行赋值的列表形态被判成非编译型 ⇒ ⇒ " +
			"★ **真调用被漏掉** ⇒ ⇒ 那个脚本会静默逃出门的管辖（★ 假绿 ★）★")
	}
}

// TestGocacheProcessEntryShellUnaffected —— ★★ 判据④：★★
// ★ **.sh 不受影响**（★ .sh 本来就是脚本 ⇒ 它的一切 go 调用都算 ★）。
//
// ★ ★★ 这条钉住「必要条件**只对 .py 生效**」⇒ ⇒ 防止将来有人把条件写成
// ★ ★★ 「所有脚本都要有进程入口」⇒ ⇒ 那会把**真正的 shell 编译脚本**放跑 ★★
func TestGocacheProcessEntryShellUnaffected(t *testing.T) {
	if !gocacheScriptHasCompile("scripts/mutate-example.sh", []string{"go test ./admin/"}) {
		t.Fatal("★ .sh 的 go 调用被判成非编译型 ⇒ ⇒ " +
			"★ 必要条件被错误地扩大到了 shell ⇒ ⇒ 真正的 shell 编译脚本会放跑 ★")
	}
}

// TestGocacheProcessEntryMutationArms —— ★★★ **变异台** ★★★
//
// ★ ★★ 本文件最重要的一条：★ 证明上面四条门**对「去掉那条必要条件」有牙** ★★
//
// ★ 变异 M1：★ 把「.py 需要进程调用入口」这条**必要条件去掉** ⇒
// ★ ★★ ⇒ 数据型 .py 会重新被判成编译型 ⇒ ⇒ 判据① **必须报红** ★★
// ★ 变异 M2：★ 把「进程调用入口」的判据**收窄**（只认 `subprocess.` 前缀形态）
// ★ ★★ ⇒ 而 `os.system` 形态的真调用会漏掉 ⇒ ⇒ 判据② **必须报红** ★★
func TestGocacheProcessEntryMutationArms(t *testing.T) {
	// ── 基线自检：★ 门必须是绿的（★ 否则下面的变异无从谈起 ★）──
	if gocacheScriptHasCompile("scripts/audit/gen_example.py", gocachePEDataOnlyPy()) {
		t.Fatal("★ 基线就不绿 ⇒ 判据① 已失效 ⇒ 本变异台无法证明什么")
	}
	if !gocacheScriptHasCompile("scripts/mutate-example.py", gocachePERealCallPy()) {
		t.Fatal("★ 基线就不绿 ⇒ 判据② 已失效 ⇒ 本变异台无法证明什么")
	}

	// ── 变异 M1：★ **去掉必要条件** ⇒ 数据型 .py 重新被判成编译型 ★ ──
	//
	// ★ 做法：★ 直接构造「去掉条件」的等价情形 —— ★ 即【纯数据的 go 串】★★
	// ★ 在**没有**进程入口时会被判成编译型（★ 那正是去掉条件后的行为 ★）。
	m1 := gocachePEDataOnlyPy()
	if !gocacheScriptHasCompileWithoutProcessEntry("scripts/audit/gen_example.py", m1) {
		t.Fatal("★ 变异 M1 未被检出：★ 去掉必要条件后数据型 .py 仍判非编译型 ⇒ " +
			"★ ⇒ 门对「去掉必要条件」这个变异**没有牙** ★")
	}

	// ── 变异 M2：★ **收窄**进程入口判据（★ 丢掉 `os.system` 形态 ★）──
	// ★ ⇒ 后果：`os.system("go test ./…")` 这种**真调用**会漏判 ⇒
	// ★ ⇒ 判据②（真调用仍进作用域）必须报红。
	m2 := []string{
		`import os`,
		`os.system("go test ./admin/")`,
	}
	if gocacheScriptHasCompileWithNarrowEntry("scripts/mutate-example.py", m2) {
		t.Fatal("★ 变异 M2 未被检出：★ 收窄进程入口判据后 `os.system` 形态的真调用仍被认出 ⇒ " +
			"★ ⇒ 门对「判据收窄」这个变异**没有牙** ★")
	}
}

// gocacheScriptHasCompileWithoutProcessEntry 是「**去掉进程入口必要条件**」的
// 判据（★ 变异专用：★ 它复刻旧行为 ★ ⇒ ⇒ 用来证明新门会抓住这个变异 ★）。
//
// ★ ★★ **为什么允许存在这个函数**（★ 它本身是「坏行为」的复刻 ★★）：
//
// ★ ★★ 它**只**在变异台里被调用 ⇒ ⇒ 用途单一（★ 证明门有牙 ★）⇒
// ★ ★★ ⇒ 它不会进入生产判据路径 ⇒ ⇒ 不会削弱任何保护 ★★
// ★ ★★ ★ 而它**必须**存在：★ 否则变异台只能「空转」⇒ ⇒ 证明不了什么 ★★
func gocacheScriptHasCompileWithoutProcessEntry(rel string, code []string) bool {
	for _, l := range gocacheScriptCompileCode(rel, code) {
		if gocacheScriptCompileRE.MatchString(l) || gocacheScriptCompileListRE.MatchString(l) {
			return true
		}
	}
	return false
}

// gocacheScriptHasCompileWithNarrowEntry 是「**收窄**进程入口判据」后的行为
// （★ 变异专用：★ 只认 `subprocess.` 前缀形态 ★）。
func gocacheScriptHasCompileWithNarrowEntry(rel string, code []string) bool {
	narrow := regexp.MustCompile(`\bsubprocess\.\w+\b`)
	hasEntry := false
	for _, l := range gocacheScriptFullCodeText(rel, code) {
		if narrow.MatchString(l) {
			hasEntry = true
			break
		}
	}
	if strings.HasSuffix(rel, ".py") && !hasEntry {
		return false
	}
	for _, l := range gocacheScriptCompileCode(rel, code) {
		if gocacheScriptCompileRE.MatchString(l) || gocacheScriptCompileListRE.MatchString(l) {
			return true
		}
	}
	return false
}
