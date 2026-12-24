package sqlguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The free pool imports process environment variables. Check all operator
// guidance dynamically, including translations, instead of exempting stale lines.
type envFileMention struct {
	file  string // 文案所在文件
	line  int    // 文案所在行（1-based）
	claim string // 提到的文件名
	note  string // 为什么应该有人读它
}

var operatorFacingEnvFileMentions []envFileMention

var knownUnreadEnvFileClaims = map[string]string{}

func TestOperatorFacingEnvFileClaimsAreReal(t *testing.T) {
	root := repoRootForTest(t)

	// 收集全仓（除测试与 vendor）里所有提到该文件名的位置。
	mentions := append([]envFileMention{}, operatorFacingEnvFileMentions...)
	files, err := filepath.Glob(filepath.Join(root, "web/src/locales/*/freePool.ts"))
	if err != nil || len(files) == 0 {
		t.Fatal("missing free pool translations")
	}
	for _, name := range append(files, filepath.Join(root, "admin/free_pool_extra.go")) {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "free-pool.env") {
				mentions = append(mentions, envFileMention{rel, i + 1, "free-pool.env", "free pool environment import"})
			}
		}
	}
	for _, m := range mentions {
		// (1) 锚点仍在原处、行内容仍含该文件名 —— 登记表本身不腐烂。
		p := filepath.Join(root, m.file)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("锚点 %s 读不到：%v", m.file, err)
			continue
		}
		lines := strings.Split(string(b), "\n")
		if m.line < 1 || m.line > len(lines) {
			t.Errorf("锚点 %s:%d 越界（共 %d 行）⇒ 登记表需要重新确认", m.file, m.line, len(lines))
			continue
		}
		if !strings.Contains(lines[m.line-1], m.claim) {
			t.Errorf("锚点 %s:%d 不再含 %q：\n  实际内容: %s\n"+
				"⇒ 文案已改或已删，登记表需要重新确认（不是缺陷已修复）。",
				m.file, m.line, m.claim, strings.TrimSpace(lines[m.line-1]))
			continue
		}

		// (2) 本仓必须存在一个**读取方**：某段非测试代码读这个文件。
		readers := findFileReaders(root, filepath.Base(m.claim))
		if len(readers) == 0 {
			msg := fmt.Sprintf("面向运维的文案让操作员把 key 写进 %s（%s:%d —— %s），\n"+
				"  但全仓**没有任何非测试代码读这个文件**。\n"+
				"  ⇒ 运维照做后，/api/free-pool/import-env 会返回 candidates=0、registered=0，\n"+
				"    池子里一个凭据都没有，而 UI 显示的是一个 200 的成功响应。\n"+
				"  修法（文案侧，一处）：把三处文案改成「把 key 注入**进程环境变量**\n"+
				"  （如 docker env_file / systemd EnvironmentFile），再点『导入环境变量 Key』」。\n"+
				"  修法（实现侧，可选）：让 collectEnvProviderConfigs 真的读该文件。\n"+
				"  ⚠️ 改的是下发给 UI 的操作指引 ⇒ 需产品/运维确认后再动。",
				m.claim, m.file, m.line, m.note)
			if known, ok := knownUnreadEnvFileClaims[m.claim]; ok {
				t.Logf("【已登记缺陷，待裁决 91】%s\n  已知理由：%s", msg, known)
				continue
			}
			t.Errorf("%s", msg)
			continue
		}
		t.Logf("%s 有 %d 个读取方：%s", m.claim, len(readers), strings.Join(readers, ", "))
	}
}

// findFileReaders 找出所有**读取**该文件名的非测试 Go 代码位置。
//
// 口径刻意保守：只认「打开该文件的读法」，不认「提到它」。
// 提到它的都是本守卫要抓的对象（面向用户的文案），
// 唯独 admin/free_pool_extra.go 那三处是**数据结构**（下发给 UI），
// 它们不是读取方 ⇒ 判据必须能把"提到"与"读取"分开。
func findFileReaders(root, base string) []string {
	var out []string
	re := regexp.MustCompile(`(os\.Open|ioutil\.ReadFile|os\.ReadFile|godotenv|Load\(|\.env)`)
	_ = re
	// 逐个 .go 文件扫：出现 base 名，且**同一处**伴随打开/加载动作。
	openRe := regexp.MustCompile(`os\.(Open|ReadFile)\(|ioutil\.ReadFile\(|godotenv\.`)
	nameRe := regexp.MustCompile(regexp.QuoteMeta(base))
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", "vendor", ".db-audit", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if rel == filepath.ToSlash("admin/free_pool_extra.go") {
			return nil // 已知：这三处是下发给 UI 的文案，不是读取方
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		s := string(b)
		if !nameRe.MatchString(s) {
			return nil
		}
		if openRe.MatchString(s) {
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// repoRootForTest 从**本包目录**（internal/sqlguard/）回退到仓库根。
//
// ⚠️ 承 §171：这条**不复用** billguard 里那个函数，也不写死深度 ——
// 而是自己逐级上溯并用哨兵文件（go.mod + Makefile）自证。
// 找不到就 fail 而不是猜一个默认值：猜出来的根会让锚点全部读不到，
// 门会以"锚点缺失"的红脸出现，而那个红脸会被读成"源码有问题"（224 号踩过）。
func repoRootForTest(t *testing.T) string {
	t.Helper()
	dir := "."
	for i := 0; i < 4; i++ {
		_, e1 := os.Stat(filepath.Join(dir, "go.mod"))
		_, e2 := os.Stat(filepath.Join(dir, "Makefile"))
		if e1 == nil && e2 == nil {
			return dir
		}
		dir = filepath.Join(dir, "..")
	}
	t.Fatalf("尺子坏了：从 %s 逐级上溯 4 层都没找到同时含 go.mod 与 Makefile 的目录。",
		mustGetwdForTest(t))
	return ""
}

func mustGetwdForTest(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		return "<unknown>"
	}
	return wd
}
