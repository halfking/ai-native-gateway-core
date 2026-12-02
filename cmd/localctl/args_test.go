package main

import (
	"flag"
	"strings"
	"testing"
)

// TestParseStartArgsAcceptsFlagsAfterPositional —— ★ **本轮缺口的直接回归门**：
// ★ 「子命令名在前、flag 在后」必须**同样生效**。
//
// ★ 2026-12-02 第 168 轮实测（★ 事实 ★）：★ `localctl start ollama --port 11435`
//
//	里 `--port` **被 Go 的 flag 包静默丢弃** ⇒ ★ 实际去探的是默认端口 11434 ★
//	⇒ ★ 而输出还报「已在运行（…11434…）」★ ⇒ ★ **用户看到的结论与实际执行相反** ★
func TestParseStartArgsAcceptsFlagsAfterPositional(t *testing.T) {
	sa, err := parseStartArgs([]string{"ollama", "--port", "11435"})
	if err != nil {
		t.Fatalf("parseStartArgs: %v", err)
	}
	if sa.Kind != "ollama" {
		t.Errorf("Kind = %q，want ollama", sa.Kind)
	}
	if sa.Port != 11435 {
		t.Errorf("Port = %d，want 11435（★ flag 在位置参数之后也必须生效 ★）", sa.Port)
	}
	if sa.Host != "127.0.0.1" {
		t.Errorf("Host = %q，want 127.0.0.1", sa.Host)
	}
}

// TestParseStartArgsAcceptsFlagsBeforePositional —— ★ 传统写法**不能被改坏** ★
func TestParseStartArgsAcceptsFlagsBeforePositional(t *testing.T) {
	sa, err := parseStartArgs([]string{"--port", "11435", "--host", "127.0.0.1", "ollama"})
	if err != nil {
		t.Fatalf("parseStartArgs: %v", err)
	}
	if sa.Kind != "ollama" || sa.Port != 11435 {
		t.Errorf("Kind=%q Port=%d，want ollama/11435", sa.Kind, sa.Port)
	}
}

// TestParseStartArgsAcceptsEqualsForm —— ★ `--port=11435` 这种写法也要认 ★
func TestParseStartArgsAcceptsEqualsForm(t *testing.T) {
	sa, err := parseStartArgs([]string{"ollama", "--port=11435"})
	if err != nil {
		t.Fatalf("parseStartArgs: %v", err)
	}
	if sa.Port != 11435 {
		t.Errorf("Port = %d，want 11435", sa.Port)
	}
}

// TestParseStartArgsRejectsMissingKind —— ★ 缺子命令名 ⇒ 报错（★ 不是静默跑 ★）
func TestParseStartArgsRejectsMissingKind(t *testing.T) {
	if _, err := parseStartArgs([]string{"--port", "11435"}); err == nil {
		t.Fatal("缺子命令名，必须报错")
	}
}

// TestReorderFlagArgsDoesNotSwallowNextArgAfterBoolFlag —— ★ **bool flag 不吃
//
//	下一个参数**（★ 否则那个参数会被悄悄吞掉 ★）。
func TestReorderFlagArgsDoesNotSwallowNextArgAfterBoolFlag(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	verbose := fs.Bool("verbose", false, "")
	fs.Int("port", 0, "")
	out := reorderFlagArgs(fs, []string{"kind", "--verbose", "8080"})
	if err := fs.Parse(out); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !*verbose {
		t.Error("--verbose 没被解析")
	}
	if got := fs.Arg(0); got != "kind" {
		t.Errorf("位置参数 = %q，want kind", got)
	}
	if got := fs.Arg(1); got != "8080" {
		t.Errorf("第二个位置参数 = %q，want 8080（★ bool flag 不该把它吃掉 ★）", got)
	}
}

// TestReorderFlagArgsKeepsDoubleDashTail —— ★ `--` 之后的一切都是位置参数 ★
//
// ★ 判据（★ 逐条实测 ★）：★ ① `--` 本身**被保留**（★ ⇒ flag 包解析到它就停 ★
//
//	★ ⇒ `--not-a-flag` 不会被当成 flag ★）｜★ ② `--` 之后的内容**原样保留** ★
//	｜★ ③ **位置参数的相对顺序不变**（★ `kind` 仍在最前 ★）★
func TestReorderFlagArgsKeepsDoubleDashTail(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.Int("port", 0, "")
	out := reorderFlagArgs(fs, []string{"kind", "--port", "1", "--", "--not-a-flag", "x"})
	joined := strings.Join(out, " ")
	if !strings.Contains(joined, "--") {
		t.Errorf("重排结果 = %q，★ `--` 本身必须保留（★ 否则 `--not-a-flag` 会被当 flag ★）", joined)
	}
	if !strings.Contains(joined, "--not-a-flag x") {
		t.Errorf("重排结果 = %q，★ `--` 之后的内容必须原样保留", joined)
	}
	// ★ 真正解析一次：★ 位置参数应是 [kind, --not-a-flag, x]（★ 顺序不变 ★）★
	pFS := flag.NewFlagSet("t", flag.ContinueOnError)
	pFS.Int("port", 0, "")
	if err := pFS.Parse(out); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := pFS.Arg(0); got != "kind" {
		t.Errorf("位置参数[0] = %q，want kind", got)
	}
	if got := pFS.Arg(1); got != "--not-a-flag" {
		t.Errorf("位置参数[1] = %q，want --not-a-flag（★ 它不该被当成 flag ★）", got)
	}
	if got := pFS.Arg(2); got != "x" {
		t.Errorf("位置参数[2] = %q，want x", got)
	}
}

// TestReorderFlagArgsPassesUnknownFlagThrough —— ★ 未知 flag **原样交给 flag
//
//	包**（★ 让它报「flag provided but not defined」★）⇒ ★ 不在这里猜、★
//	**不静默吞** ★
func TestReorderFlagArgsPassesUnknownFlagThrough(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.Int("port", 0, "")
	out := reorderFlagArgs(fs, []string{"kind", "--bogus", "7"})
	joined := strings.Join(out, " ")
	if !strings.Contains(joined, "--bogus") || !strings.Contains(joined, "7") {
		t.Errorf("重排结果 = %q，★ 未知 flag 及其值必须原样保留 ★", joined)
	}
	// ★ 且 flag 包自己会报错 ★
	errFS := flag.NewFlagSet("t", flag.ContinueOnError)
	errFS.Int("port", 0, "")
	if err := errFS.Parse(reorderFlagArgs(errFS, out)); err == nil {
		t.Error("★ 未知 flag 必须由 flag 包报错、★ 不能静默通过 ★")
	}
}
