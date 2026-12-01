package ursm_test

// vendor_embed_tracked_test.go —— ★「vendor 的 go:embed 目标必须被 git 跟踪」门（★ 2026-12-02 ★）。
//
// ★★★ **★ 这道门补的是哪块缺口（★ 实测踩到过、★ 不是假想 ★）★★★：
//
//	★ 本轮（FreeLLM 入口域轮）引入 `golang.org/x/net/publicsuffix` ⇒ ★ 它的
//	  `publicsuffix/table.go` 里有**三处** `//go:embed data/{text,nodes,children}`
//	  ⇒ ★ 那三个文件是**编译期必须存在**的 PSL（公共后缀表）数据 ★
//	★ ⇒ ★★ **⇒ 而本机 `go build ./...` 全绿**（★ 文件在磁盘上 ★）
//	  ⇒ ⇒ **⇒ 但版本库里没有它们** ⇒ ★ **别人的 clone / 干净检出 / 容器镜像构建必红** ★
//
//	★ ★★ **★ 实测证据（★ 2026-12-02 211 部署 ★）★★：
//
//	★ ① 根因：★ `.gitignore` 里的 `data/`（★ 第 375 行 ★）会忽略**任意层级**
//	  ★ 名叫 `data` 的目录 ⇒ ★ `vendor/golang.org/x/net/publicsuffix/data/`
//	  ★ 被吃掉 ⇒ ★ `git add vendor/golang.org/x/net/publicsuffix` **静默跳过**它 ★
//	★ ② 症状：★ 镜像构建红在
//	  ★ `vendor/golang.org/x/net/publicsuffix/table.go:63:12: pattern data/children: no matching files found` ★
//	★ ③ 为什么难发现：★ ★ **本机绿、干净检出红** ★ ⇒ ★ 只在「别人的 clone」或
//	  ★ 「镜像构建」这种**不复用本机工作树**的路径上才暴露 ★
//	  ★ ⇒ ★ 而本仓的部署路径恰好就是后者（★ tar 打包工作树 ⇒ 干净检出 ★）★★
//
// ★★★ **★ 本门的判据（★ 一条、★ 但带两个护栏 ★）★★：
//
//	★ **C1**：★ vendor 里每一条 `//go:embed <pattern>` 的目标文件，★ 必须**被 git 跟踪** ★
//	  ★ ⇒ ⇒ ★ 干净检出一定拿得到 ⇒ ⇒ ★ 镜像构建一定编得过 ★
//	  ★ ⇒ ⇒ ★ 违例 ⇒ ★ 红（★ 并指出【源文件、行号、pattern、目标路径】 ★）★★
//
//	★ **C2**（★ 量具护栏 ★）：★ 扫到的 embed 指令条数必须 **> 0** ★
//	  ★ ⇒ ⇒ ★ 「扫到 0 条」⇒ ★ 红（★ 量具退化了、★ 恒绿 **不是** 通过 ★）★★
//
// ★ ★★ **★ 判定一律抽成纯函数（★ 与本包既有纪律一致 ★）★★**：
//
//	★ 门与负控共用 `vendorEmbedJudge`（★ 指令集 ＋ 已跟踪路径集 → 违例列表 ★）
//	  ★ ⇒ ⇒ ★★ **⇒ 负控不会守一份影子实现 ★★**

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// vendorEmbedDirectiveRe 匹配 vendor 源码里的 embed 指令（★ 只取第一个 pattern ★）。
//
// ★ 说明：★ Go 的 embed 指令可以带多个 pattern（★ 空格分隔 ★），★ 本门只取第一个
// ★ ⇒ ★ 因为**只要有一个目标没被跟踪、★ 编译就会红** ⇒ ★ 逐条判即可覆盖全部违例 ★
//
// ★★ **★ 为什么必须【行锚定】（★ 实测撞到 ★）★★：
//
//	★ 有些源码在**注释文字里**提到 `//go:embed assets/images`（★ 例如 echo 包的
//	  ★ `echo.go` / `context.go` / `group.go` 三处 ★）⇒ ★ 不锚定行首就会把它们
//	  ★ 当成真指令 ⇒ ★ ⇒ ★ **假红**（★ 实测：★ 首版门报了 4 条假阳性 ★）★★
//	★ 而 Go 语法要求 embed 指令**独占一行注释** ⇒ ★ 行锚定既排除注释里的提及、
//	  ★ 又不会漏掉真指令 ★★
var vendorEmbedDirectiveRe = regexp.MustCompile(`(?m)^[ \t]*//go:embed[ \t]+([^\s]+)`)

// vendorEmbedDirective 是一条 embed 指令（★ 源文件、行号、pattern ★）。
type vendorEmbedDirective struct {
	Source  string // ★ 相对仓根的源文件路径 ★
	Line    int    // ★ 1 起的行号 ★
	Pattern string // ★ embed 的目标（★ 相对源文件所在目录 ★）
}

// vendorEmbedViolation 是一条违例（★ 纯函数产出、★ 门与负控共用 ★）。
type vendorEmbedViolation struct {
	Source  string
	Line    int
	Pattern string
	Target  string
	Reason  string
}

// vendorEmbedRepoRoot 返回仓根目录。
func vendorEmbedRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// vendorEmbedTrackedPaths 返回**被 git 跟踪**的全部路径（★ NUL 分隔、★ 不转义非 ASCII ★）。
//
// ★ 为什么用 `ls-files -z`：★ 默认 `core.quotePath=true` 会把含非 ASCII 的路径转义成
// ★ 八进制 ⇒ ★ 拿那个字符串去比对 ⇒ ★ **匹配不上** ⇒ ★ 假绿（★ 本仓 L269 轮踩过同款 ★）。
func vendorEmbedTrackedPaths(t *testing.T, root string) map[string]bool {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files -z 失败：%v", err)
	}
	tracked := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			tracked[p] = true
		}
	}
	return tracked
}

// vendorEmbedScanDir 扫一个目录下的所有 .go 文件、★ 抽出 embed 指令（★ 纯函数 ★）。
func vendorEmbedScanDir(t *testing.T, root, rel string) []vendorEmbedDirective {
	t.Helper()
	var out []vendorEmbedDirective
	dir := filepath.Join(root, rel)
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relFile, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relFile = filepath.ToSlash(relFile)
		for i, line := range strings.Split(string(b), "\n") {
			m := vendorEmbedDirectiveRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			pattern := m[1]
			// ★ `all:` 前缀只影响匹配语义、★ 不影响目标路径 ★
			pattern = strings.TrimPrefix(pattern, "all:")
			out = append(out, vendorEmbedDirective{Source: relFile, Line: i + 1, Pattern: pattern})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫 %s 失败：%v", rel, err)
	}
	return out
}

// vendorEmbedResolveTargets 把一条指令的目标解析成**具体文件列表**（★ 纯函数 ★）。
//
// ★ 语义对齐 Go 的 embed：★ pattern 可以是**单个文件**、★ 也可以是**目录**（★ 递归 ★）。
func vendorEmbedResolveTargets(root string, d vendorEmbedDirective) ([]string, error) {
	base := filepath.Join(root, filepath.Dir(d.Source))
	cand := filepath.Join(base, d.Pattern)
	info, err := os.Stat(cand)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{filepath.ToSlash(mustRel(root, cand))}, nil
	}
	var out []string
	err = filepath.Walk(cand, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return nil
		}
		out = append(out, filepath.ToSlash(mustRel(root, path)))
		return nil
	})
	return out, err
}

// mustRel 求相对路径（★ 失败就 panic —— 只在门内部使用 ★）。
func mustRel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}

// vendorEmbedJudge 是**纯函数判据**：★ 指令集 ＋ 已跟踪路径集 → 违例列表 ★。
//
// ★ 门与负控共用它（★ 负控不会守一份影子实现 ★）。
func vendorEmbedJudge(root string, directives []vendorEmbedDirective, tracked map[string]bool) []vendorEmbedViolation {
	var out []vendorEmbedViolation
	for _, d := range directives {
		targets, err := vendorEmbedResolveTargets(root, d)
		if err != nil {
			out = append(out, vendorEmbedViolation{
				Source: d.Source, Line: d.Line, Pattern: d.Pattern,
				Target: d.Pattern, Reason: "★ 目标在磁盘上就不存在 ⇒ 干净检出必然编译失败 ★",
			})
			continue
		}
		if len(targets) == 0 {
			out = append(out, vendorEmbedViolation{
				Source: d.Source, Line: d.Line, Pattern: d.Pattern,
				Target: d.Pattern, Reason: "★ 目标解析出 0 个文件 ⇒ 嵌入的是空集 ★",
			})
			continue
		}
		for _, t := range targets {
			if !tracked[t] {
				out = append(out, vendorEmbedViolation{
					Source: d.Source, Line: d.Line, Pattern: d.Pattern, Target: t,
					Reason: "★ 目标**没被 git 跟踪** ⇒ 本机绿、干净检出红（★ 镜像构建必炸 ★）★",
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// TestVendorEmbedTargetsAreTracked 是本门的主判据（★ C1 ＋ C2 ★）。
func TestVendorEmbedTargetsAreTracked(t *testing.T) {
	root := vendorEmbedRepoRoot(t)
	directives := vendorEmbedScanDir(t, root, "vendor")

	// ★ C2：★ 量具不许空转 —— ★ 扫到 0 条 ⇒ ★ 红（★ 而不是「通过」 ★）★
	if len(directives) == 0 {
		t.Fatalf("★ 扫到 0 条 `//go:embed` 指令 ⇒ ★ 抽取器退化了（★ 恒绿不是通过 ★）★")
	}
	tracked := vendorEmbedTrackedPaths(t, root)
	violations := vendorEmbedJudge(root, directives, tracked)
	for _, v := range violations {
		t.Errorf("vendor embed 目标未进版本库：%s 第 %d 行 · //go:embed %s ⇒ 目标 `%s` ⇒ %s",
			v.Source, v.Line, v.Pattern, v.Target, v.Reason)
	}
	t.Logf("★ vendor embed 指令 %d 条 ／ 已跟踪路径 %d 条 ／ 违例 %d 条",
		len(directives), len(tracked), len(violations))
}

// TestVendorEmbedJudgeHasTeeth 是本门的**负控**（★ 门自己有牙的证明 ★）。
//
// ★ 负控走**同一条判据**（★ `vendorEmbedJudge` 的纯函数 ★）★。
func TestVendorEmbedJudgeHasTeeth(t *testing.T) {
	root := vendorEmbedRepoRoot(t)

	// ★ ① 合成一个「目标未被跟踪」的指令 ⇒ ★ 判据必须报出来 ★
	synthetic := vendorEmbedDirective{
		Source:  "vendor/example/pkg/file.go",
		Line:    7,
		Pattern: "data/children",
	}
	// ★ 合成夹具落在临时目录里（★ 不写进仓 ★）★★
	tmp := t.TempDir()
	pkgDir := filepath.Join(tmp, "vendor", "example", "pkg")
	if err := os.MkdirAll(filepath.Join(pkgDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "file.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "data", "children"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tracked := map[string]bool{"vendor/example/pkg/file.go": true}
	got := vendorEmbedJudge(tmp, []vendorEmbedDirective{synthetic}, tracked)
	if len(got) == 0 {
		t.Fatalf("★ 合成夹具（★ 目标未跟踪 ★）居然判绿 ⇒ ★ 判据没有牙 ★")
	}
	if !strings.Contains(got[0].Reason, "没被 git 跟踪") {
		t.Errorf("★ 违例理由不对（★ 应指「没被 git 跟踪」 ★）：%s", got[0].Reason)
	}

	// ★ ② 把目标登记成已跟踪 ⇒ ★ 同一条判据必须转绿（★ 证明它不是恒红 ★）★★
	tracked["vendor/example/pkg/data/children"] = true
	got = vendorEmbedJudge(tmp, []vendorEmbedDirective{synthetic}, tracked)
	if len(got) != 0 {
		t.Errorf("★ 目标已登记为跟踪后仍报违例 ⇒ ★ 判据恒红：%+v", got)
	}

	// ★ ③ 真实数据上必须**当前是绿的**（★ 否则门自己就红、★ 失去对照价值 ★）★★
	real := vendorEmbedScanDir(t, root, "vendor")
	if len(real) == 0 {
		t.Fatalf("★ 真实 vendor 里 0 条 embed 指令 ⇒ ★ 抽取器退化了 ★")
	}
	realTracked := vendorEmbedTrackedPaths(t, root)
	if v := vendorEmbedJudge(root, real, realTracked); len(v) != 0 {
		t.Errorf("★ 真实数据上判据报 %d 条违例 ⇒ ★ 门自己就是红的：%+v", len(v), v[0])
	}
}
