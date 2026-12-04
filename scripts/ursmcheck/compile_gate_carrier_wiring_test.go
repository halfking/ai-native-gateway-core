package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// compile_gate_carrier_wiring_test.go —— ★★ 「载体面接线判据」（★ 2026-11-30 · L198 轮）
//
// # 这道门补的是哪块缺口
//
//	★ 编译门（`compile_gate_test.go`）住在**门套件**里 ⇒ 它在 `make guards` / 官方门
//	  `verify.sh` 上跑 ⇒ ★★ 但 **codeup 载体的快门只跑 `make guards-fast`**（★ 慢门
//	  不进快门）⇒ ⇒ ⇒ ★ **编译门在 codeup 流水线上不在执行路径上** ⇒ ⇒ 载体面上真正跑的
//	  编译检查只有 `go build ./...` 一步（★ **不含测试文件**、★★ **不含搜索面自检**、
//	  ★★ **不含负控**）⇒ ⇒ ⇒ 「门读数含编译面」**只覆盖本地/官方门**，★★ **不覆盖
//	  流水线** ⇒ ⇒ ⇒ 这是**执行面缺口**（★ 自证型门第四形态：★ 文件在、门绿、CI
//	  根本不跑它）。
//	★ ⇒ 本轮把编译门接进载体（★ `.workflow/main-verify.yml` 一条**非注释行**调
//	  `make guards-compile-gate`）⇒ ⇒ ★★ 但「接了」这件事**本身**也需要判据 ⇒ ⇒
//	  ⇒ ★★ 「**下次有人把那一行删了**」必须当场红 ⇒ ⇒ ⇒ 本门就是那道判据。
//
// # ★★★★★ 2026-12-05（L346／第 217 轮）★ 判据口径订正 ★★
//
// ★ **原判据的三个形状问题**（★ 本轮实测坐实、★ 不是推断）：
//
//	★ ① **载体集合随本地 remote 命名漂移**：★ 原载体集合由 `ciCarrierPipelineConfigs`
//	  ★ 决定，★ 而它**只看名为 origin 的那一个**远端 ⇒ ⇒ ⇒ 同一棵树在源仓
//	  ★ （origin＝codeup）判 `.workflow/` ⇒ 绿、在本车道（origin＝github）判
//	  ★ `.github/workflows/` ⇒ 红 ⇒ ⇒ ⇒ **结论随本地配置变** ★★
//	  ★ ★ ⇒ ★ 本轮改为：**所有已配置远端的并集**（★ 见 `ci_carrier_truth_test.go`）★★
//	★ ② **粒度是「每个配置」**：★ 写于载体目录**只有一份配置**时（★ `.workflow/`
//	  ★ 只有 `main-verify.yml`）⇒ 那时它恰好等价于「那个目录里必须有」⇒ ★
//	  ★ 迁移到有 11 份配置的 `.github/workflows/` 后 ⇒ 「每个配置」变成
//	  ★ 「11 份 workflow 各自都要背一遍全仓编译门」⇒ ⇒ **重复且无意义**
//	  ★ （★ `ml-training-ci` 这类专项 CI 不该背全仓编译门）★★
//	★ ③ **覆盖判据是「字面形态」**：★ 原判据把 `make guards` 列为**不算**编译门
//	  ★ ⇒ ★★ 而这与事实矛盾：★★ `make guards` ⇒ `guards-ursmcheck` ⇒
//	  ★ `go test ./scripts/ursmcheck ./admin` ⇒ ⇒ ★★ **编译门测试整包真跑** ★★
//	  ★ ⇒ ⇒ 「编译面在 CI 上空转」这句**在该形态下不成立** ★★
//
// ★ ⇒ ⇒ ⇒ **本轮改为**：★
//
//	C2 ★ **每个载体目录至少一个配置在执行「覆盖编译门」的 target**
//	   ⇒ ★ 覆盖与否**由 Makefile 推导**（★ 不是字面匹配）★
//	   ⇒ ★ `make guards-compile-gate`（★ 专用）**与** `make guards`（★ 经
//	     ★ `guards-ursmcheck` 整包）**都算覆盖** ⇒ ★ 而 `make guards-fast`
//	     ★ （★ 快门**不含**慢门包 ⇒ 由推导证其**不覆盖**）**不算** ★★
//	C3 ★ **匹配器有牙（合成负控）**：★ 注释行 / `echo` 包装 / 后缀命令 / 别的 target /
//	   ★ **快门** 都不得被判成「载体在跑编译门」⇒ ⇒ ★★ 否则 C2 恒绿 ★★
//	C4 ★ **载体侧预算不得倒挂**：★ 载体单跑这一门时的 `-timeout=` 必须 **大于**门内
//	   整门总预算（★ 25 min）⇒ ⇒ 否则包的 `testing` 超时 panic 会**先**发作（★ 腰斩 ⇒
//	   ★ 假红比没有门更坏）⇒ ⇒ ★★ 这条关系做成判据，★ 而不是注释里的纪律 ★★
//
// ★ ★★ **为什么覆盖判据要自己解析 Makefile 而不调 `make -n`**（★ 三个理由）：
//
//	★ ① **CI 镜像未必有 make**：★ codeup 载体（`.workflow/main-verify.yml`）只
//	  ★ export 了 Go 的 PATH ⇒ ⇒ 判据**不能**依赖 make 存在 ⇒ ⇒ 否则 CI 上这道门
//	  ★ ⇒ 会因「量具缺失」**自己红**（★ 而不是因为它要保护的东西红）★★
//	★ ② `make -n` 会执行 `$(shell …)`（★ 本仓 Makefile 第 43 行有 `$(shell find …)`）
//	  ★ ⇒ ⇒ 判据带副作用 ★★
//	★ ③ 判据必须**可解释**：★ 「这个 target 覆盖编译门」要给得出**理由**（★ 哪条
//	  ★ `go test`、命中哪个包、`-run` 过滤器是什么）★★

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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

// compileGateCarrierTarget 是编译门的**专用 target 名**（★ 不含 `make ` 前缀）。
const compileGateCarrierTarget = "guards-compile-gate"

// compileGatePackagePath 是编译门测试所在的**包路径**（★ 相对仓根）。
//
// ★ 判据据此认定「某条 `go test` 有没有跑到编译门」。
const compileGatePackagePath = "./scripts/ursmcheck"

// compileGateTestNamePrefix 是编译门测试的**函数名前缀**（★ 用于判定 `-run` 过滤器）。
const compileGateTestNamePrefix = "TestCompileGate"

// # ★★ Makefile 模型（★ 2026-12-05 新增）★★
//
// ★ 只需要三样东西：★ **变量表**（★ `$(GO)`／`$(GUARD_PACKAGES_SLOW)` 要能展开）、
// ★ **target 的依赖**（★ `guards` ⇒ `guards-ursmcheck`）�� ★ **target 的命令**
// ★ （★ `go test …` 那几行）★★ ⇒ ⇒ ⇒ 够算出「某个 target 会不会真的跑编译门」★★

// makefileTarget 是 Makefile 里的一个 target。
type makefileTarget struct {
	Name   string
	Deps   []string
	Recipe []string
}

// makefileModel 是 Makefile 的最小模型（★ 变量 ＋ target）。
type makefileModel struct {
	Vars    map[string]string
	Targets map[string]*makefileTarget
}

var (
	// makefileVarDefRE 匹配变量定义行（★ `NAME := v` / `NAME = v` / `NAME ?= v`）。
	makefileVarDefRE = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*(?::=|::=|\?=|=)\s*(.*)$`)
	// makefileVarRefRE 匹配变量引用（★ `$(NAME)`）。
	makefileVarRefRE = regexp.MustCompile(`\$\(([A-Za-z_][A-Za-z0-9_]*)\)`)
)

// stripMakeComment 去掉 Makefile 行尾的 `##` / `#` 注释。
//
// ★ 为什么必须去掉：★ `guards:` 这类 target 的依赖后面跟着 `## 运行全部审计守卫（…）`
// ★ ⇒ ⇒ 不去掉就会把注释里的词当成依赖 ⇒ ⇒ 依赖图会被污染 ★★。
func stripMakeComment(s string) string {
	for _, marker := range []string{" ##", " #"} {
		if i := strings.Index(s, marker); i >= 0 {
			s = s[:i]
		}
	}
	return s
}

// parseMakefile 解析 Makefile，产出「变量表」＋「target → 依赖/命令」。
//
// ★ 只支持本仓 Makefile 用到的子集（★ target 单行依赖、★ `$(VAR)` 引用、★
// ★ tab 缩进的命令、★ `\` 续行）⇒ ⇒ ⇒ **够用即可**（★ 不追求完整 make 语义）★★。
func parseMakefile(content string) *makefileModel {
	m := &makefileModel{
		Vars:    map[string]string{},
		Targets: map[string]*makefileTarget{},
	}

	// ① 合并续行（★ `\` 结尾 ⇒ 与下一行接成一行）。
	var lines []string
	raw := strings.Split(content, "\n")
	for i := 0; i < len(raw); i++ {
		line := strings.TrimRight(raw[i], " \t")
		for strings.HasSuffix(line, "\\") && i+1 < len(raw) {
			line = strings.TrimSuffix(line, "\\") + " " + strings.TrimSpace(raw[i+1])
			i++
		}
		lines = append(lines, line)
	}

	var cur *makefileTarget
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue // ★ 整行注释
		}
		if strings.HasPrefix(line, "\t") {
			if cur != nil {
				cur.Recipe = append(cur.Recipe, strings.TrimSpace(line))
			}
			continue
		}
		if m1 := makefileVarDefRE.FindStringSubmatch(line); m1 != nil {
			m.Vars[m1[1]] = strings.TrimSpace(m1[2])
			cur = nil
			continue
		}
		if idx := strings.Index(line, ":"); idx > 0 {
			name := strings.TrimSpace(line[:idx])
			rest := line[idx+1:]
			if name != "" && !strings.ContainsAny(name, " \t$") && !strings.HasPrefix(rest, "=") {
				cur = &makefileTarget{Name: name}
				m.Targets[name] = cur
				cur.Deps = strings.Fields(stripMakeComment(rest))
			}
			continue
		}
		cur = nil
	}
	return m
}

// expand 展开 `$(VAR)` 引用（★ 最多 8 轮，★ 防自引用死循环）。
func (m *makefileModel) expand(s string) string {
	for i := 0; i < 8; i++ {
		out := makefileVarRefRE.ReplaceAllStringFunc(s, func(ref string) string {
			name := ref[2 : len(ref)-1]
			if v, ok := m.Vars[name]; ok {
				return v
			}
			return ref
		})
		if out == s {
			break
		}
		s = out
	}
	return s
}

// recipesFor 返回某个 target **连同其传递依赖**的全部命令。
func (m *makefileModel) recipesFor(name string) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(string)
	walk = func(n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		t, ok := m.Targets[n]
		if !ok {
			return
		}
		for _, d := range t.Deps {
			walk(d)
		}
		out = append(out, t.Recipe...)
	}
	walk(name)
	return out
}

// goTestValueFlags 是「**带值**」的 `go test` 标志（★ 值要跳过、★ 别当包名）。
var goTestValueFlags = map[string]bool{
	"-tags": true, "-run": true, "-timeout": true, "-count": true,
	"-benchtime": true, "-args": true, "-exec": true, "-o": true, "-vet": true,
}

// goTestPackagesAndFilter 从一条命令里抽出「包集合」与「`-run` 过滤器」。
//
// ★ ★★ **为什么要区分「带值标志」**（★ 本轮踩过）：★ `go test -tags ursmhollowout
// ★ ./scripts/ursmcheck/ …` 里的 `ursmhollowout` 是**标志的值**、★ 不是包名
// ★ ⇒ ⇒ 不区分就会把它当包、★ 判据就**认错了面** ★★。
func goTestPackagesAndFilter(cmd string) (pkgs []string, filter string) {
	fields := strings.Fields(cmd)
	start := -1
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "go" && fields[i+1] == "test" {
			start = i + 2
			break
		}
	}
	if start < 0 {
		return nil, ""
	}
	rest := fields[start:]
	for i := 0; i < len(rest); i++ {
		f := rest[i]
		if strings.HasPrefix(f, "-") {
			name := f
			if j := strings.Index(f, "="); j >= 0 {
				name = f[:j]
			}
			if name == "-run" && !strings.Contains(f, "=") && i+1 < len(rest) {
				filter = strings.Trim(rest[i+1], "'\"")
				i++
				continue
			}
			if goTestValueFlags[name] && !strings.Contains(f, "=") {
				i++
			}
			continue
		}
		pkgs = append(pkgs, f)
	}
	return pkgs, filter
}

// targetCoversCompileGate 判定某个 make target **会不会真的执行编译门**。
//
// ★ 判据（★ 两条）：★
//
//	★ ① 它（连同传递依赖）展开出的某条 `go test` **命中编译门所在包**
//	  （★ `./scripts/ursmcheck`）★
//	★ ② 若那条 `go test` 带 `-run` 过滤器 ⇒ ⇒ 过滤器必须**能匹配**编译门测试名
//	  （★ `TestCompileGate` 前缀）★ ⇒ ⇒ 否则它只跑包里的**一部分** ⇒ 不算覆盖 ★
//
// ★ 没有 `-run` 过滤器 ⇒ ★ 整包都跑 ⇒ ⇒ **覆盖** ★（★ 这正是 `make guards`
// ★ 经 `guards-ursmcheck` 的形态）★★。
func (m *makefileModel) targetCoversCompileGate(target string) (bool, string) {
	recipes := m.recipesFor(target)
	if len(recipes) == 0 {
		return false, fmt.Sprintf("Makefile 里没有 `%s` 这个 target（或它没有任何命令）", target)
	}
	for _, raw := range recipes {
		cmd := m.expand(stripMakeComment(raw))
		if !strings.Contains(cmd, "go test") {
			continue
		}
		pkgs, filter := goTestPackagesAndFilter(cmd)
		hit := false
		for _, p := range pkgs {
			if strings.TrimSuffix(p, "/") == compileGatePackagePath {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		if filter == "" {
			return true, fmt.Sprintf("`%s` 整包跑（含编译门测试）", strings.TrimSpace(cmd))
		}
		if re, err := regexp.Compile(filter); err == nil && re.MatchString(compileGateTestNamePrefix) {
			return true, fmt.Sprintf("`%s`（`-run %s` 命中 %s）",
				strings.TrimSpace(cmd), filter, compileGateTestNamePrefix)
		}
	}
	return false, fmt.Sprintf("`make %s` 没有展开出命中 %s 包的 go test",
		target, compileGatePackagePath)
}

// compileGateMakefileModel 读 Makefile 并解析成模型（★ 含**量具自检**）。
//
// ★ ★★ **量具自检为什么必须有**：★ 解析器坏了 ⇒ `Targets` 变空 ⇒ ⇒ 覆盖判据
// ★ 「一个 target 都不覆盖」⇒ ⇒ ⇒ C2 会**恒红**（★ 假红比没有门更坏）★★
// ★ ⇒ ⇒ ⇒ 解析结果太少 ⇒ **直接 Fatal**（★ 明确说「量具失效」）★★。
func compileGateMakefileModel(t *testing.T, root string) *makefileModel {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("读 Makefile 失败：%v", err)
	}
	m := parseMakefile(string(b))
	if len(m.Targets) < 10 {
		t.Fatalf("★ Makefile 只解析出 %d 个 target ⇒ 量具失效（★ 解析器坏了，★ "+
			"不是「门没接线」）★ ⇒ 门不许在这种状态下报红", len(m.Targets))
	}
	if _, ok := m.Targets[compileGateCarrierTarget]; !ok {
		t.Fatalf("★ Makefile 里没有 `%s` target ⇒ 量具失效", compileGateCarrierTarget)
	}
	return m
}

// carrierContentCoversCompileGate 判断「一段载体内容」是否在执行编译门。
//
// ★ 返回值第二项是**理由**（★ 命中时给出命中的那条命令；★ 未命中时给出判据依据）★。
func carrierContentCoversCompileGate(mk *makefileModel, content []byte) (bool, string) {
	targets := ciCarrierMakeTargets(content)
	if len(targets) == 0 {
		return false, "内容里没有任何「整条命令就是 `make <target>`」的行"
	}
	for _, target := range targets {
		if ok, why := mk.targetCoversCompileGate(target); ok {
			return true, fmt.Sprintf("`make %s`（%s）", target, why)
		}
	}
	return false, fmt.Sprintf("内容里的 make target %v 都没覆盖编译门", targets)
}

// TestCompileGateCarrierWiringIsPresent 是 C2：★ **每个载体目录都必须有配置在执行编译门**。
//
// ★ ★★ **为什么这条不能省**：★ 「接进载体」是一次**编辑**⇒ ⇒ 编辑会被回滚、
// ⇒ ⇒ 会被重构、⇒ ⇒ 会被下一个人当噪音删掉⇒ ⇒ ★★ ⇒ ★ 只有会红的判据守得住。
//
// ★ ★★ **粒度为什么是「每个载体目录至少一个配置」**（★ 2026-12-05 订正）：★
// ★ 原判据是「每个配置」，★ 写于载体目录**只有一份配置**时 ⇒ 那时它恰好等价于
// ★ 「那个目录里必须有」⇒ ⇒ 迁移到有 11 份配置的 `.github/workflows/` 后 ⇒
// ⇒ 「每个配置」就意味着 **11 份 workflow 各自都要背一遍全仓编译门** ⇒ ⇒
// ⇒ **重复执行且无意义** ⇒ ⇒ ⇒ 语义等价物 = 「每个目录有一个配置在跑就够」★★
func TestCompileGateCarrierWiringIsPresent(t *testing.T) {
	root := compileGateRepoRoot(t)
	mk := compileGateMakefileModel(t, root)
	groups := ciCarrierDirGroups(t, root)

	// ★ 量具自检：★ 找不到任何流水线配置 ⇒ C2 判不到任何东西 ⇒ 恒绿。
	if len(groups) == 0 {
		t.Fatalf("★ ★★ 仓内找不到任何流水线配置（查过 %v）⇒ ⇒ 量具失效，"+
			"「载体在不在跑编译门」这件事本门判不了", ciCarrierCandidateDirs(t))
	}
	t.Logf("在跑的载体目录：%v", ciCarrierCandidateDirs(t))

	for _, g := range groups {
		var hits []string
		for _, rel := range g.Configs {
			b, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				t.Errorf("读流水线配置 %s 失败：%v", rel, err)
				continue
			}
			ok, why := carrierContentCoversCompileGate(mk, b)
			if ok {
				hits = append(hits, fmt.Sprintf("%s ⇒ %s", rel, why))
				break
			}
		}
		if len(hits) == 0 {
			t.Errorf("★ ★★ 载体目录 %s 下**没有任何**流水线配置在执行编译门 ★★ ⇒ ⇒ "+
				"编译面在该平台的 CI 上是**空转**的（★ 本地绿、CI 也绿，★ 但 CI 从没跑过它）。\n"+
				"   修法：在该目录的**某个**配置的 step 里加一条**整条命令就是** `%s`"+
				"（★ 或任何**经 Makefile 推导确认覆盖编译门**的 target）★ 的**非注释行**。\n"+
				"   ★ 判据是**按目录**的（★ 一个目录里有一个配置在跑编译门即可）★ ⇒ ⇒ "+
				"   专项 CI **不需要**各自背一遍全仓编译门。",
				g.Dir, compileGateCarrierCommand)
			continue
		}
		t.Logf("载体目录 %s：编译门在 %s 执行（★ 该目录共 %d 份配置）",
			g.Dir, strings.Join(hits, "；"), len(g.Configs))
	}
}

// TestCompileGateCarrierMatcherHasTeeth 是 C3：★ **匹配器必须有牙**（★ 合成负控）。
//
// ★ ★★ **为什么必须自证**：★ C2 的判据是「载体里有一个配置在执行覆盖编译门的 target」
// ★ ⇒ ⇒ ★★ 若那个匹配器写得太松（★ 如「出现过这个子串就算」）⇒ ⇒ ⇒ ★★ C2
// ★★ **恒绿** ⇒ ⇒ ⇒ ★★ **假绿比没有门更坏**（★ 仓内纪律：★ 「天天红的门没人信」
// ★★ ／★「恒绿的门没人看」）★★。
//
// ★★★ 2026-12-05 订正：★ 负控里**新增「只有快门」**（★ `make guards-fast`）★★
// ★★ ⇒ 且这一条**不是断言**、★ 而是**由 Makefile 推导证伪**（★ 快门不含慢门包
// ★★ ⇒ 推导结论是「不覆盖」）★★ ⇒ ⇒ ⇒ 负控**跟着事实走**，★ 不是跟着注释走 ★★★
func TestCompileGateCarrierMatcherHasTeeth(t *testing.T) {
	root := compileGateRepoRoot(t)
	mk := compileGateMakefileModel(t, root)

	negative := []struct {
		name    string
		content string
	}{
		{"注释行", "            # make guards-compile-gate\n"},
		{"echo 包装（带引号）", "            echo \"make guards-compile-gate\"\n"},
		{"echo 包装（不带引号）", "            echo make guards-compile-gate\n"},
		{"命令后面还挂着别的命令", "            make guards-compile-gate && echo done\n"},
		{"target 名相近但不是它", "            make guards-compile-gate-extra\n"},
		{"只有快门（★ 快门不含慢门包 ⇒ 真跑不到编译门）", "            make guards-fast\n"},
	}
	for _, c := range negative {
		if ok, why := carrierContentCoversCompileGate(mk, []byte(c.content)); ok {
			t.Errorf("★ ★★ 匹配器**没有牙** ★★ ⇒ ⇒ 「%s」这行**不该**被判成"+
				"「载体在执行编译门」，★ 但它被判成了 ⇒ ⇒ ⇒ C2 会**恒绿**\n"+
				"   （★ 它被认成覆盖的原因是：%s）", c.name, why)
		}
	}

	positive := []struct {
		name    string
		content string
	}{
		{"专用 target（整条命令）", "                make guards-compile-gate\n"},
		{"YAML 单行形（run: 前缀）", "        run: make guards-compile-gate\n"},
		{"全量门（★ 经 guards-ursmcheck 整包 ⇒ 含编译门）", "                make guards\n"},
		{"行尾有空白", "                make guards-compile-gate   \n"},
	}
	for _, c := range positive {
		if ok, why := carrierContentCoversCompileGate(mk, []byte(c.content)); !ok {
			t.Errorf("★ ★★ 匹配器**过严** ★★ ⇒ ⇒ 「%s」这行**应该**被判成"+
				"「载体在执行编译门」，★ 但它没被判出来（★ 原因：%s）", c.name, why)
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
			"★ 包的 `testing` 超时 panic 会**先**发作（★ **腰斩** ⇒ 假红比没有门更坏）⇒ ⇒ ★★ "+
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
// ★ 「本门所守护的那条接线」）⇒ ⇒ ★★ 全局扫描留给下一轮（★ 现在做会把「所有慢门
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
