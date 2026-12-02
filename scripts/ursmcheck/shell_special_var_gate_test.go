package ursm

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// bash 特殊变量清单（★ 只读或【静默失效】的那一类 ★）。
//
// ★ 为什么把它们单列出来：★ 它们**不是普通变量** ⇒ ★ 给它们赋值会被拒，
//
//	而 `read` 的目标参数**不会报错**、★ 只是【静默地】不赋值 ⇒ ★
//	⇒ 脚本照跑、★ 但拿到的是**别的含义**（★ 最典型：LINENO ＝ 脚本自身行号 ★）★
var bashSpecialVars = []string{
	"LINENO", "IFS", "PATH", "HOME", "PWD", "OLDPWD", "SECONDS", "RANDOM",
	"PPID", "UID", "EUID", "GROUPS", "BASH", "BASH_VERSION", "BASH_SOURCE",
	"BASH_LINENO", "BASH_ARGV", "BASH_ARGC", "FUNCNAME", "HOSTNAME",
	"HISTFILE", "OPTARG", "OPTIND", "OSTYPE", "PS1", "PS2", "PS3", "PS4",
	"SHELLOPTS", "SHLVL", "TMOUT", "REPLY", "TMPDIR", "PIPESTATUS",
}

// read 的目标变量：★ `read` 之后的非选项词 ★
// （★ 选项形如 -r／-p／-n／-t；★ 选项的实参（★ 如 -p "提示" ★）不是变量 ★）。
var readTargetRe = regexp.MustCompile(`\bread\b[^|;&]*`)

// TestShellScriptsDoNotReadIntoBashSpecialVars —— 全仓 .sh 断言：
// **`read` 的目标不得是 bash 特殊变量**。
//
// ★ 为什么需要（★ 2026-12-02 第 170 轮实测的真坑 ★）：★ 仓里新写的
// `scripts/monitoring/pg-crash-scene.sh` 里有 `read -r LINENO TS` ★
// ⇒ ★ 而 **LINENO 是 bash 的【特殊变量】**（★ 当前行号、★ 只读 ★）★
// ⇒ ★ **`read` 会【静默地】不赋值** ⇒ ★ 而 LINENO 保持成【脚本自身的行号】
// ⇒ ⇒ ★ 于是 `sed -n "${START},${LINENO}p"` 截了【完全无关】的行 ★
// ⇒ ⇒ ★ ★ 实测症状：★ 报「崩溃事件在日志第 **118** 行」而实际是第 **79815** 行 ★★
//
// ★ 而【为什么需要一条门】：★ `bash -n` **抓不到**（★ 语法完全正确 ★）★
// ⇒ ★ 而【值不对】这件事只有【实跑】才看得见 ⇒ ⇒ ★ ⇒ ★ 只能靠一条**静态**门 ★
// ⇒ ★ ⇒ ★ 故本门在【提交前】就把它挡住 ★★
//
// ★ 判据的宽松处（★ 如实记录 ★）：★ 本门只看 `read` 的**目标变量**，
//
//	不看 `VAR=value` 形式的普通赋值（★ 那类 bash 自己会报错、★ 不会被静默吞 ★）★
func TestShellScriptsDoNotReadIntoBashSpecialVars(t *testing.T) {
	root := ".."
	special := make(map[string]bool, len(bashSpecialVars))
	for _, v := range bashSpecialVars {
		special[v] = true
	}

	checked := 0
	var offenders []string

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "vendor" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".sh") {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		checked++
		for ln, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			// ★ 注释行不算（★ 本门只判【真正执行的行】 ★）
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			seg := readTargetRe.FindString(line)
			if seg == "" {
				continue
			}
			// ★ 取 read 之后的词（★ 去掉选项 ★）
			fields := strings.Fields(seg)
			for i, f := range fields {
				if f == "read" {
					fields = fields[i+1:]
					break
				}
			}
			for _, f := range fields {
				if strings.HasPrefix(f, "-") {
					continue // 选项
				}
				if !isPlainShellVarName(f) {
					continue // 字符串字面量、标点等
				}
				if special[f] {
					offenders = append(offenders,
						filepath.Join(path, ":")+strconv.Itoa(ln+1)+": read 的目标是 bash 特殊变量 "+f+
							"（★ 它是只读/静默失效的 ⇒ ★ read 不报错但也不赋值 ★）")
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s: %v", root, err)
	}
	if checked == 0 {
		t.Fatal("★ 一个 .sh 都没扫到 ⇒ ★ 本门正在空转 ★")
	}
	if len(offenders) > 0 {
		for _, o := range offenders {
			t.Error(o)
		}
		t.Errorf("★ 共 %d 处把 bash 特殊变量当 read 的目标 ⇒ ★ 这类赋值【静默失效】★", len(offenders))
	}
}

// isPlainShellVarName 判一个词是不是「普通的 shell 变量名」。
func isPlainShellVarName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}
