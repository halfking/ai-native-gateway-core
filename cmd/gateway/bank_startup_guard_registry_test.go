package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// bankGuardRepoRoot 从 cmd/gateway 往上找仓库根（go.mod 所在）。
func bankGuardRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("repository root (go.mod) not found")
	return ""
}

// TestBankStartupGuardRegistryMatchesCode does the **two-way** cross-check
// between the Bank startup-guard registry and the actual code.
//
// ★ 2026-12-27（12 小时内修订审计 F5）★：12 小时内的 Bank 收口是「一次一修」
// （L493 声称已做「其余 Bank 启动装配点审计」，此后仍被逐轮发现新缺口）
// ⇒ ⇒ 收口方法**不可证伪、也不可防回归**。
//
//	⇒ 本用例把登记册变成**可对拍的**事实源：
//	  · 登记册里的 startup 闸 ⇒ 必须在 main.go 有调用点 ＋ 在
//	    bank_startup_guard.go 有定义；
//	  · main.go 里调用的 Bank 闸 ⇒ 必须在登记册里；
//	  · 登记册里的 runtime 闸 ⇒ 必须在 main.go 有调用点。
//	⇒ 任何一侧漂移 ⇒ 红。
func TestBankStartupGuardRegistryMatchesCode(t *testing.T) {
	root := bankGuardRepoRoot(t)

	mainRaw, err := os.ReadFile(filepath.Join(root, "cmd", "gateway", "main.go"))
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	guardRaw, err := os.ReadFile(filepath.Join(root, "cmd", "gateway", "bank_startup_guard.go"))
	if err != nil {
		t.Fatalf("read bank_startup_guard.go: %v", err)
	}

	callRe := regexp.MustCompile(`\bbank[A-Za-z0-9]+StartupError\(`)
	defRe := regexp.MustCompile(`(?m)^func (bank[A-Za-z0-9]+StartupError)\(`)

	called := map[string]bool{}
	for _, m := range callRe.FindAllString(string(mainRaw), -1) {
		called[strings.TrimSuffix(m, "(")] = true
	}
	defined := map[string]bool{}
	for _, m := range defRe.FindAllSubmatch(guardRaw, -1) {
		defined[string(m[1])] = true
	}

	registeredStartup := map[string]bool{}
	registeredRuntime := map[string]bool{}
	for _, entry := range bankStartupGuardRegistry {
		if entry.Name == "" {
			t.Errorf("registry entry %s has no name", entry.Number)
			continue
		}
		if entry.Semantics == "" {
			t.Errorf("registry entry %s (%s) has no semantics: 下一轮审的判据不能为空", entry.Number, entry.Name)
		}
		switch entry.Kind {
		case bankGuardKindStartup:
			registeredStartup[entry.Name] = true
			if !defined[entry.Name] {
				t.Errorf("registry %s: %s is registered as a startup guard but not defined in bank_startup_guard.go",
					entry.Number, entry.Name)
			}
			if !called[entry.Name] {
				t.Errorf("registry %s: %s is registered as a startup guard but never called from main.go",
					entry.Number, entry.Name)
			}
		case bankGuardKindRuntime:
			registeredRuntime[entry.Name] = true
			if !strings.Contains(string(mainRaw), entry.Name+"(") {
				t.Errorf("registry %s: %s is registered as a runtime guard but never called from main.go",
					entry.Number, entry.Name)
			}
		default:
			t.Errorf("registry %s: unknown kind %q", entry.Number, entry.Kind)
		}
	}

	// 反向：main.go 里调用的 Bank 闸必须登记。
	for name := range called {
		if !registeredStartup[name] {
			t.Errorf("main.go calls %s but it is NOT in bankStartupGuardRegistry: "+
				"新增 Bank 降级点必须先登记（审计 F5）", name)
		}
	}
	// 反向：bank_startup_guard.go 里定义但既没登记也没被调用的闸＝死代码。
	for name := range defined {
		if !registeredStartup[name] {
			t.Errorf("bank_startup_guard.go defines %s but it is NOT in bankStartupGuardRegistry", name)
		}
		if !called[name] {
			t.Errorf("bank_startup_guard.go defines %s but main.go never calls it", name)
		}
	}

	// 序号不得重复（登记册自身的一致性）。
	seen := map[string]bool{}
	for _, entry := range bankStartupGuardRegistry {
		if seen[entry.Number] {
			t.Errorf("duplicate registry number %s", entry.Number)
		}
		seen[entry.Number] = true
	}

	// 登记册规模下限（防止有人把登记册清空来"消红"）。
	if len(bankStartupGuardRegistry) < 12 {
		t.Errorf("registry has %d entries, expected at least 12: "+
			"the 12h Bank 收口已累计 ⑫ 个启动/运行期降级点", len(bankStartupGuardRegistry))
	}
	t.Logf("registry: %d startup, %d runtime", len(registeredStartup), len(registeredRuntime))
}

// TestBankGuardRegistryNumbersAreSorted keeps the registry readable: the
// numbers must follow the Q4-b numbering order so a reader can diff it
// against bank_startup_guard.go's header comment.
func TestBankGuardRegistryNumbersAreSorted(t *testing.T) {
	got := make([]string, 0, len(bankStartupGuardRegistry))
	for _, entry := range bankStartupGuardRegistry {
		got = append(got, entry.Number)
	}
	if !sort.SliceIsSorted(got, func(i, j int) bool {
		return bankGuardNumberRank(got[i]) < bankGuardNumberRank(got[j])
	}) {
		t.Errorf("registry numbers are not in Q4-b order: %v", got)
	}
}

// bankGuardNumberRank 把登记序号映射成可比较的秩（T-0x 排在 ①…⑮ 之前）。
func bankGuardNumberRank(number string) int {
	switch {
	case strings.HasPrefix(number, "T-"):
		return -1
	default:
		// 形如 "⑬" ⇒ 取末位 Unicode 序号（①=0x2460 … ⑮=0x246E）。
		runes := []rune(number)
		last := runes[len(runes)-1]
		return int(last) - 0x2460
	}
}
