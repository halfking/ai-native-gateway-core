package ursm_test

// guard_shape_taxonomy_test.go —— ★ **「哑弹普查」门**：★ 把「会报问题、★ 却永远退出 0」
// 这件事从【人眼普查】变成【机械普查 ＋ 台账 ＋ 门】★。
//
// # 这道门补的是哪块缺口
//
// L249 轮抓到一枚**恒响的哑弹**（`scripts/scan-nav-count-mismatch.mjs`）：
// 它报一屏「✗」、★ 却**永远退出 0** ⇒ ★ 谁把它接进 CI 都会拿到**假绿** ⇒
// ★ 而「它长得像一道门」这件事、★ 是**人眼读出来的** ⇒ ⇒ ★ 下一个哑弹还会躲在别处。
//
// L249／L251 轮都把「**把判据副本的普查变成机械的**」登记成下一轮入口 ⇒
// ★ 本轮就做这件事。
//
// # 「哑弹」的机械定义（本门的三条判据共用这一个定义）
//
// ★ **候选**（三者同时成立）：
//  ① 路径在脚本作用域内（见 guardShapeScope）；
//  ② **文件名**像一道门（`guard` / `check` / `verify` / `audit` / `lint` / `scan` / `probe`）；
//  ③ **源码里会报问题**（含失败输出标记 `✗ ❌ ❗ ✘ [FAIL] FAIL`）。
//
// ★ **哑弹** ＝ 候选 ∧ **没有任何非零退出出口**。
//
// ★ 为什么「会报问题」是必要条件：★ 一个只出数的 census（★ 例如「列出有多少条」
// ★）本来就不该红 ⇒ ★ 把它算成哑弹是**误报** ⇒ ★ 所以必须先看它**有没有失败语义**。
//
// ★ 为什么「文件名像门」是必要条件：★ 否则整仓几千个业务脚本都会被扫进来 ⇒
// ★ 判据会变成噪音 ⇒ ★ 门就没人看了（★ 恒红门与恒绿门同样坏 ★）。
//
// # 三态定性台账（★ 为什么是台账、而不是直接改代码 ★）
//
// ★ 候选里绝大多数**不该有红出口**（★ census / library / mutator ★）⇒
// ★ 若本门直接要求「所有候选都必须有红出口」⇒ ⇒ ★ 它会立刻红、★ 而且是**真红**
// ★ （★ 那 10 个候选里确实有哑弹 ★）⇒ ⇒ ★ 但把 census 也改成「有红出口」⇒
// ★ ⇒ ★ 那是在**制造假的失败语义**（★ 「清单里有 3 个未安装的工具」不是缺陷 ★）★。
//
// ★ ⇒ ⇒ ★ 所以定性必须是**显式的**：★ 每个候选在台账里有一行、★ 写清它属于哪一类、
// ★ 以及**为什么** ⇒ ⇒ ★ 门只对 `gate` 类要求非零退出出口。
//
// ★ 台账列（★ TSV、★ 制表符分隔 ★）：
//
//	path <TAB> class <TAB> has_red_exit <TAB> reason
//
// ★ `class` ∈ `gate` / `census` / `library` / `mutator`。
//
// # 四条判据
//
//	L1 台账不许腐坏：★ 文件存在、★ 可解析、★ 每行 4 列、★ path 不重复、★ class 合法
//	L2 覆盖完整：★ **每个候选都必须在台账里有一行**（★ 漏登记 ⇒ 红 ★）
//	L3 哑弹判据：★ 台账里 `class=gate` 的行、★ 其脚本**必须真的有非零退出出口** ⇒ ★
//	   否则红（★ 这一条就是抓哑弹的那一条 ★）
//	L4 无死行：★ 台账里每一行的 path **必须在候选集合里**（★ 脚本被删了或改名了 ⇒ 红 ★）
//
// ★ 而「候选集合为空 ⇒ 恒绿」这件事由 TestGuardShapeTaxonomyHasCandidates 单独拦（★
// ★ 量具自检 ★）。
//
// # 为什么「已跟踪文件」口径（★ 共享工作树纪律 ★）
//
// ★ 真实仓的候选集合用 `git ls-files` 取 ⇒ ⇒ ★ **并发车道的未提交文件不在集合里**
// ★ ⇒ ⇒ ★ 这道门在共享工作树上**不会因为别人在途的脚本而红** ⇒ ⇒ ★ 而在 CI 上
// ★ （检出的就是已提交树）**完全等价**。
//
// ★ 负控用临时目录 ⇒ ⇒ ★ 那条路径走**文件系统遍历** ⇒ ⇒ ★ 两条 IO 路径、★ 一份判定逻辑。

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// guardShapeLedgerRel 是定性台账相对仓根的路径。
const guardShapeLedgerRel = "scripts/ursmcheck/guard_shape_taxonomy.tsv"

// guardShapeScope 是脚本作用域：★ 只有这三个前缀下的脚本进入候选集合。
var guardShapeScope = []string{
	"web/scripts/",
	"web-mobile/scripts/",
	"scripts/",
}

// guardShapeScopeExclude 是作用域内的排除目录（★ 理由：★ 这些目录里的脚本
// 要么是**库**（★ 被别处 import ★）、★ 要么是**变异注入器**、★ 要么是**压测/运维**
// ★ 工具、★ 要么是**子目录自己的门**（★ 归属另一个口径 ★）★）。
var guardShapeScopeExclude = []string{
	"scripts/mocks/",              // mock 服务
	"scripts/loadtest-scenarios/", // 压测场景
	"scripts/lib/",                // 共享 shell 库（★ 被 source、★ 不是可执行判据 ★）
	"scripts/ops/",                // 运维工具
	"scripts/user/",               // 用户侧工具
	"scripts/local-dev/",          // 本地开发
	"scripts/diag/",               // 诊断
	"scripts/deploy-lib.legacy/",  // 已退役的部署库
	"scripts/bench/",              // 基准
	"scripts/audit/",              // 审计脚本（★ 另一个口径 ★）
	"scripts/tools/",              // 仓内工具（★ 台账工具自己 ★）
	"scripts/omnifree/",           // 第三方形态
}

// guardShapeNameRE 是「文件名像一道门」的判定。
var guardShapeNameRE = regexp.MustCompile(`(?i)(guard|check|verify|audit|lint|scan|probe)`)

// guardShapeFailRE 是「源码里会报问题」的判定。
//
// ★ ★ 关键限定：★ 失败标记必须出现在**输出语句**里（★ `echo` / `printf` /
// ★ `console.*` / `print` / `log_error` / `log_warn` ★）★★ ⇒ ★
// ★ ⇒ ★ 这道限定把两类**不是判据**的东西排除掉了：
//
// ★ ① **注释里的 ✗**（★ 例：`web-mobile/scripts/audit-entry-url.mjs` 的
// ★    「深链 ✗」只是**说明**、★ 而它本身是被 `viewport-matrix.spec.ts`
// ★    import 的**库** ★）⇒ ★ 库不该有红出口、★ 它的红出口由调用方承担 ★；
// ② **SQL 表达式里的 ✗**（★ 例：`scripts/verify-bodies-consistency.sh` 的
// ★    `CASE WHEN … THEN '✗' END` ★ ⇒ ★ 那是**查询结果列**、★ 不是失败输出 ★）。
//
// ★ ★ 而「注释要剥」这条纪律在这里是**由限定实现的**：★ 注释里不会出现
// ★ 「`echo` 后面跟着 ✗」这种形态（★ 除非整行注释以 echo 开头 ★）★。
//
// ★ ★ 为什么不把 `mismatch` 之类也算进来：★ 判据宁可**漏**不可**误报** ——
// ★ ★ 漏报的后果是「多一个人来看」、★ 误报的后果是「门变成噪音、★ 没人看了」。
var guardShapeFailRE = regexp.MustCompile(`(?i)(echo|printf|console\.\w+|print|log_error|log_warn)\b[^\n]*(✗|❌|❗|✘|\[FAIL\]|\bFAIL\b)`)

// guardShapeRedExitRE 是「有非零退出出口」的判定（★ 按扩展名分派 ★）。
var (
	// shell：`exit 1` / `exit "$fail"` / `exit ${rc}` / `exit "$rc"` / `exit $?` ⇒ 算有；
	//         `exit 0` ⇒ **不算**（那是「成功路径」的正常退出）。
	//
	// ★ ★ 口径修正（★ L259 轮实测踩到的 ★）：★ 最初的写法只认 `exit <数字>`
	// ★ ⇒ ★ **漏掉了 `exit $?`**（★ 「把上一条命令的退出码传出去」★）★★
	// ★ ⇒ ★ 而 `exit $?` 在「main 返回 0/1、★ 顶层 `main "$@"`」这种
	// ★ ★ 极常见的正确写法里就是标准形态 ⇒ ★ 不认它 ⇒ ★ 量具自己制造假红 ★
	// ★ ⇒ ★ 记在这里、★ 免得下一个量具再踩一次。
	guardShapeExitShellRE = regexp.MustCompile(`exit\s+(?:[1-9][0-9]*|"?\$\{?[A-Za-z_][A-Za-z0-9_]*\}?"?|\$\?)`)
	// node：`process.exit(...)` / `process.exitCode = ...`
	guardShapeExitNodeRE = regexp.MustCompile(`process\.exit\s*\(|process\.exitCode\s*=`)
	// python：`sys.exit(...)` / `raise SystemExit`
	guardShapeExitPyRE = regexp.MustCompile(`sys\.exit\s*\(|raise\s+SystemExit`)
)

// guardShapeClasses 是台账里合法的 class 取值。
var guardShapeClasses = map[string]bool{
	"gate":    true, // 自己就是一道门（★ 必须有非零退出出口 ★）
	"census":  true, // 只出数/出报告（★ 本就不该红 ★）
	"library": true, // 被别的测试/脚本 import 的判据模块（★ 红出口由调用方承担 ★）
	"mutator": true, // 变异注入器（★ 故意把树改坏、★ 让门红 ★）
}

// guardCandidate 是一个候选脚本的机器可读形态。
type guardCandidate struct {
	Path       string // 相对仓根、★ 斜杠分隔
	HasRedExit bool
}

// guardLedgerRow 是台账的一行。
type guardLedgerRow struct {
	Path       string
	Class      string
	HasRedExit bool
	Reason     string
}

// guardViolation 是一条违例。
type guardViolation struct {
	Path string
	Code string
	Msg  string
}

// ★ ★ ★ 判定逻辑：★ 只有这一份实现 ★（★ 门与负控都调它 ★）★ ★ ★

// judgeGuardShape 是本门的**唯一判定实现**。
//
// ★ 参数：★ 候选集合（★ 机器扫出来的 ★）＋ 台账行（★ 人写出来的 ★）。
// ★ 返回：★ 违例列表（★ 空列表 ＝ 绿 ★）。
//
// ★ ★ 纪律沿用 L239／L249：★ 负控**必须**与主判据共用这个函数 ⇒
// ★ ⇒ ★ 否则负控守的是一份影子实现、★ 主判据烂了它照样绿。
func judgeGuardShape(cands []guardCandidate, rows []guardLedgerRow) []guardViolation {
	var out []guardViolation

	byPath := map[string]guardCandidate{}
	for _, c := range cands {
		byPath[c.Path] = c
	}
	ledger := map[string]guardLedgerRow{}
	for _, r := range rows {
		ledger[r.Path] = r
	}

	// L2 覆盖完整：★ 每个候选都要在台账里。
	for _, c := range cands {
		if _, ok := ledger[c.Path]; !ok {
			out = append(out, guardViolation{
				Path: c.Path,
				Code: "missing-ledger",
				Msg: fmt.Sprintf("候选脚本 %s 没有在 %s 里有定性行 ⇒ "+
					"它的分类（gate/census/library/mutator）没人负责 ⇒ "+
					"「它到底该不该红」这件事没有事实源。", c.Path, guardShapeLedgerRel),
			})
		}
	}

	for _, r := range rows {
		c, ok := byPath[r.Path]
		if !ok {
			out = append(out, guardViolation{
				Path: r.Path,
				Code: "stale-ledger",
				Msg: fmt.Sprintf("台账登记的 %s 不在候选集合里 ⇒ "+
					"它已被删除、★ 改名、★ 或形状变了（★ 不再像门、★ 或不再报问题 ★）⇒ "+
					"⇒ 登记已经过期。", r.Path),
			})
			continue
		}
		// L3 哑弹判据：★ `gate` 类必须有非零退出出口。
		if r.Class == "gate" && !c.HasRedExit {
			out = append(out, guardViolation{
				Path: r.Path,
				Code: "no-red-exit",
				Msg: fmt.Sprintf("%s 被定性为 gate、★ 但它**没有任何非零退出出口** ⇒ "+
					"★ 它会报问题、★ 却永远退出 0 ⇒ ★ 这是一枚**恒响的哑弹** ⇒ "+
					"★ 谁把它接进 CI 都会拿到假绿。", r.Path),
			})
		}
		// 台账与实测的 `has_red_exit` 必须逐字一致（★ 不许台账自己漂 ★）。
		if r.HasRedExit != c.HasRedExit {
			out = append(out, guardViolation{
				Path: r.Path,
				Code: "ledger-mismatch",
				Msg: fmt.Sprintf("%s 的台账 has_red_exit=%v、★ 而实测是 %v ⇒ "+
					"★ 台账与事实源不一致 ⇒ ★ 不许台账自己说了算。",
					r.Path, r.HasRedExit, c.HasRedExit),
			})
		}
	}
	return out
}

// ★ ★ ★ 扫描（IO 层）★ ★ ★

// guardShapeHasRedExit 判断脚本源码里有没有非零退出出口（★ 按扩展名分派 ★）。
func guardShapeHasRedExit(path string, src string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".sh", ".bash":
		return guardShapeExitShellRE.MatchString(src)
	case ".mjs", ".cjs", ".js":
		return guardShapeExitNodeRE.MatchString(src)
	case ".py":
		return guardShapeExitPyRE.MatchString(src)
	}
	return false
}

// guardShapeIsCandidate 判断一个路径是不是候选（★ 作用域 ∧ 文件名 ∧ 会报问题 ★）。
//
// ★ ★ 三个条件必须**同时**成立 ★ ★。
func guardShapeIsCandidate(rel string, src string) bool {
	if !guardShapeInScope(rel) {
		return false
	}
	base := filepath.Base(rel)
	if !guardShapeNameRE.MatchString(base) {
		return false
	}
	return guardShapeFailRE.MatchString(src)
}

// guardShapeInScope 判断路径是否落在脚本作用域内（★ 且不在排除目录里 ★）。
func guardShapeInScope(rel string) bool {
	in := false
	for _, p := range guardShapeScope {
		if strings.HasPrefix(rel, p) {
			in = true
			break
		}
	}
	if !in {
		return false
	}
	for _, p := range guardShapeScopeExclude {
		if strings.HasPrefix(rel, p) {
			return false
		}
	}
	return true
}

// ★ ★ ★ B 族（★ 「意外红」★）的机械判据 ★ ★ ★
//
// ★ ★ 这一族是 L259 轮修完「永远绿」之后剩下的那一族 ★ ★：
// ★ 脚本**会红**、★ 但它红得莫名其妙 —— ★ 不是因为判据失败、★ 而是因为
// ★ **计数器自己撞了 `set -e`** ★。
//
// ★ 机制（★ bash 语义 ★）：★ `((VAR++))` 这条命令的**退出码是表达式的值**、
// ★ 而 `((VAR++))` 的表达式值是**自增之前**的值 ⇒ ⇒ ★ 当 `VAR` 还是 0 时
// ★ 退出码是 **1** ⇒ ⇒ ★ 在 `set -e` 下**当场中止脚本** ⇒ ⇒ ★ 于是
// ★ 「跑完全部检查、★ 再按失败计数退出」这件事**从来没发生过**：
// ★ 脚本要么**第一个计数就死**、★ 要么**永远退出 0** ★★。
//
// ★ ★ 修法：★ 改成**赋值式** `VAR=$((VAR + 1))` —— ★ 语义等价（★ 同样是加一 ★）、
// ★ 而**赋值命令的退出码恒为 0** ⇒ ⇒ ★ 计数能一路走到汇总 ★★。
//
// ★ ★ 而本判据的价值有一半来自它**抓到了本车道上一轮自己漏掉的两处**（★
// ★ `scripts/audit-partition-architecture.sh` 的 `((TOTAL_CHECKS++))` 与
// ★ `((PASSED_CHECKS++))` ★）—— ★ 上一轮只改了 `FAILED_CHECKS` 与 `WARNINGS`
// ★ ⇒ ⇒ ★ **人眼逐个读会漏、★ 而这一条机械口径不会 ★** ★★。

// guardShapeSetERe 匹配「启用 `set -e`」的形态（★ 含 `set -euo pipefail` ★）。
//
// ★ ★ 注意：**不**匹配 `set +e`（★ 那恰恰是**关掉**这个行为 ★）★★。
var guardShapeSetERe = regexp.MustCompile(`(?m)^[ \t]*set\s+-[a-zA-Z]*e`)

// guardShapeArithTrapRE 匹配「**独立语句**」形态的 `((VAR++))` / `((VAR--))`。
//
// ★ ★ 为什么要求「独立语句」（★ 整行只有这一条命令 ★）★★：
// ★ 写在 `if`/`while` 条件里、或跟在 `&&`／`||`／`!` 后面的 `((...))`，
// ★ 它的非零退出码**被条件上下文吸收了** ⇒ ⇒ ★ 不会触发 `set -e` ⇒
// ★ ⇒ ★ 那种形态**不是**陷阱、★ 不该报。
var guardShapeArithTrapRE = regexp.MustCompile(`(?m)^[ \t]*\(\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*(\+\+|--)\s*\)\)[ \t]*$`)

// guardShapeArithTrapSite 是「B 族陷阱」的一处位置。
type guardShapeArithTrapSite struct {
	Path string
	Line int
	Var  string
	Op   string
}

// guardShapeFindSetEArithTraps 是 B 族判据的**唯一实现**（★ 门与负控共用 ★）。
//
// ★ 返回空列表 ＝ 该脚本没有 B 族陷阱 ★。
func guardShapeFindSetEArithTraps(rel string, src string) []guardShapeArithTrapSite {
	if !guardShapeSetERe.MatchString(src) {
		return nil
	}
	var out []guardShapeArithTrapSite
	for i, line := range strings.Split(src, "\n") {
		m := guardShapeArithTrapRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		out = append(out, guardShapeArithTrapSite{
			Path: rel,
			Line: i + 1,
			Var:  m[1],
			Op:   m[2],
		})
	}
	return out
}

// guardShapeRepoRoot 返回仓根。
func guardShapeRepoRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("解析仓根失败（需要 git 在 PATH）：%v", err)
	}
	return strings.TrimSpace(string(out))
}

// guardShapeTrackedFiles 返回**已跟踪**文件的相对路径列表（★ 已排序 ★）。
//
// ★ 为什么用已跟踪而不是工作树遍历：★ 共享工作树上、★ 并发车道的**未提交**文件
// ★ 不该让本门变红（★ 那是别人的在途工作 ★）⇒ ⇒ ★ 而 CI 检出的就是已提交树 ⇒
// ★ ⇒ ★ 两条路径等价。
func guardShapeTrackedFiles(t *testing.T, root string) []string {
	t.Helper()
	// ★★★ 2026-12-01 订正（★ 本轮实测撞出来的 ★★★）：
	//   ★ 旧版 `git ls-files`（★ **不带 `-z`** ★★）⇒ ★★ git 对**含非 ASCII 字符的路径**
	//   ★ **加引号并转义成八进制** ⇒ ★★ 下面按行切出来的路径**打不开那个文件**
	//   ★ ⇒ ★★ 那些文件被**静默跳过** ⇒ ★★ 本门对它们**完全隐形** ★★
	//   ★ ⇒ ★★ 正解：★ `-z`（★ NUL 分隔、★ 路径原样 ★★）＋ ★ 按 NUL 切 ★★
	//   ★ ⇒ ★★ 与本仓那条「枚举面调用点必须带 -z」的契约门**同口径** ★★
	out, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files 失败：%v", err)
	}
	var files []string
	for _, l := range strings.Split(string(out), "\x00") {
		l = strings.TrimSpace(l)
		if l != "" {
			files = append(files, filepath.ToSlash(l))
		}
	}
	sort.Strings(files)
	return files
}

// guardShapeScanFiles 从给定文件列表里扫出候选（★ 纯 IO、★ 不判定 ★）。
func guardShapeScanFiles(t *testing.T, root string, files []string) []guardCandidate {
	t.Helper()
	var out []guardCandidate
	for _, rel := range files {
		ext := strings.ToLower(filepath.Ext(rel))
		switch ext {
		case ".sh", ".bash", ".mjs", ".cjs", ".js", ".py":
		default:
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Stat(full)
		if err != nil || st.Size() > 4<<20 {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		src := string(b)
		if !guardShapeIsCandidate(rel, src) {
			continue
		}
		out = append(out, guardCandidate{
			Path:       rel,
			HasRedExit: guardShapeHasRedExit(rel, src),
		})
	}
	return out
}

// guardShapeReadLedger 读定性台账（★ L1 的解析在这 ★）。
func guardShapeReadLedger(t *testing.T, root string) []guardLedgerRow {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(guardShapeLedgerRel))
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读定性台账 %s 失败：%v", guardShapeLedgerRel, err)
	}
	var rows []guardLedgerRow
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 4 {
			t.Fatalf("%s 第 %d 行不是 4 列（★ 实际 %d 列 ★）⇒ 台账格式坏了", guardShapeLedgerRel, i+1, len(cols))
		}
		has, err := strconv.ParseBool(strings.TrimSpace(cols[2]))
		if err != nil {
			t.Fatalf("%s 第 %d 行的 has_red_exit 不是布尔值：%q", guardShapeLedgerRel, i+1, cols[2])
		}
		rows = append(rows, guardLedgerRow{
			Path:       strings.TrimSpace(cols[0]),
			Class:      strings.TrimSpace(cols[1]),
			HasRedExit: has,
			Reason:     strings.TrimSpace(cols[3]),
		})
	}
	return rows
}

// ★ ★ ★ 门 ★ ★ ★

// TestGuardShapeTaxonomyHasCandidates 是【量具自检】：★ 候选集合不许为空。
//
// ★ 没有这一条、★ 一旦扫描口径漂了（★ 例如有人改了目录名 ★）⇒ ⇒ ★
// ★ 门会在「零候选」上**恒绿** ⇒ ⇒ ★ 形同虚设。
func TestGuardShapeTaxonomyHasCandidates(t *testing.T) {
	root := guardShapeRepoRoot(t)
	cands := guardShapeScanFiles(t, root, guardShapeTrackedFiles(t, root))
	if len(cands) == 0 {
		t.Fatalf("候选集合为空 ⇒ 本门恒绿 ⇒ 判据失效（★ 扫描口径漂了？★）")
	}
	rows := guardShapeReadLedger(t, root)
	class := map[string]string{}
	for _, r := range rows {
		class[r.Path] = r.Class
	}
	// ★ 只对 `gate` 类要求「存量哑弹为 0」：★ census（★ 只出事实 ★）与
	// ★ mutator（★ 故意让别的门红 ★）本来就**不该**有判据语义的退出码。
	var bad []string
	for _, c := range cands {
		if c.HasRedExit {
			continue
		}
		if class[c.Path] == "gate" {
			bad = append(bad, c.Path)
		}
	}
	t.Logf("候选 %d 个、★ 台账 %d 行、★ 其中 gate 类且无红出口 %d 个（★ 存量哑弹 ⇒ 应当是 0 ★）",
		len(cands), len(rows), len(bad))
	if len(bad) != 0 {
		t.Errorf("★ 存量哑弹还有 %d 个 ⇒ 本轮修的不彻底：%v", len(bad), bad)
	}
}

// TestGuardShapeTaxonomyLedgerIsHealthy L1：★ 台账不许腐坏。
func TestGuardShapeTaxonomyLedgerIsHealthy(t *testing.T) {
	root := guardShapeRepoRoot(t)
	rows := guardShapeReadLedger(t, root)
	if len(rows) == 0 {
		t.Fatalf("%s 为空 ⇒ 台账没有内容 ⇒ 判据失效", guardShapeLedgerRel)
	}
	seen := map[string]bool{}
	for i, r := range rows {
		if r.Path == "" {
			t.Errorf("%s 第 %d 行的 path 是空的", guardShapeLedgerRel, i+1)
			continue
		}
		if seen[r.Path] {
			t.Errorf("%s 里 %s 出现了两次 ⇒ 台账有重复行", guardShapeLedgerRel, r.Path)
		}
		seen[r.Path] = true
		if !guardShapeClasses[r.Class] {
			t.Errorf("%s 里 %s 的 class=%q 不合法（★ 只允许 gate/census/library/mutator ★）",
				guardShapeLedgerRel, r.Path, r.Class)
		}
		if r.Reason == "" {
			t.Errorf("%s 里 %s 没有写理由 ⇒ ★ 分类是**当下的承诺** ⇒ ★ 必须说清为什么",
				guardShapeLedgerRel, r.Path)
		}
	}
}

// TestGuardShapeTaxonomyNoDudScripts L2／L3／L4：★ 主判据。
func TestGuardShapeTaxonomyNoDudScripts(t *testing.T) {
	root := guardShapeRepoRoot(t)
	cands := guardShapeScanFiles(t, root, guardShapeTrackedFiles(t, root))
	rows := guardShapeReadLedger(t, root)
	violations := judgeGuardShape(cands, rows)
	for _, v := range violations {
		t.Errorf("[%s] %s", v.Code, v.Msg)
	}
	t.Logf("候选 %d 个、★ 台账 %d 行、★ 违例 %d 条", len(cands), len(rows), len(violations))
}

// TestGuardShapeNoSetEArithTrap 是【B 族形态判据】：★ 作用域内的 shell 脚本
// ★ 不许同时出现「启用 `set -e`」与「独立语句 `((VAR++))`」。
//
// ★ ★ 为什么它独立成一条、★ 而不是塞进 L1–L4 ★★：
// ★ L1–L4 审的是「**门有没有牙齿**」（★ 退出码、★ 覆盖、★ 台账 ★）；
// ★ 而这一条审的是「**脚本的失败语义对不对**」（★ 它会不会在第一个计数处就死 ★）★
// ★ ⇒ ★ 两个问题、★ 两个判据 ⇒ ★ 不混在一起 ★★。
//
// ★ ★ 而它的作用域比「129 个候选」**宽**（★ 不要求文件名像门、★ 也不要求会报问题 ★）★
// ★ ⇒ ★ 因为「撞上 `set -e` 就中途死」这件事、★ 与它是不是判据无关 ★★。
func TestGuardShapeNoSetEArithTrap(t *testing.T) {
	root := guardShapeRepoRoot(t)
	files := guardShapeTrackedFiles(t, root)
	var hits []guardShapeArithTrapSite
	checked := 0
	for _, rel := range files {
		if !guardShapeInScope(rel) {
			continue
		}
		ext := strings.ToLower(filepath.Ext(rel))
		if ext != ".sh" && ext != ".bash" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		checked++
		hits = append(hits, guardShapeFindSetEArithTraps(rel, string(b))...)
	}
	t.Logf("作用域内 shell 脚本 %d 个、★ B 族陷阱 %d 处", checked, len(hits))
	if len(hits) != 0 {
		for _, h := range hits {
			t.Errorf("★ B 族陷阱：%s 第 %d 行的 `((%s%s))` 是**独立语句** ⇒ ★ "+
				"它的退出码是表达式值（★ 自增前的值 ★）⇒ ★ 当该变量还是 0 时退出码为 1 ⇒ ★ "+
				"★ 在 `set -e` 下**当场中止脚本** ⇒ ★ ⇒ ★ 计数走不到汇总 ⇒ ★ "+
				"★ 修法：★ 改成赋值式 `VAR=$((VAR + 1))`（★ 退出码恒 0 ★）",
				h.Path, h.Line, h.Var, h.Op)
		}
	}
}

// guardShapeNoExitPaths 返回无红出口的候选路径列表（★ 给日志用 ★）。
func guardShapeNoExitPaths(cands []guardCandidate) []string {
	var out []string
	for _, c := range cands {
		if !c.HasRedExit {
			out = append(out, c.Path)
		}
	}
	sort.Strings(out)
	return out
}

// ★ ★ ★ ★ 负控（★ 本门有牙齿的证据 ★）★ ★ ★ ★
//
// ★ ★ 纪律：★ 负控**必须**与主判据共用同一个判定函数 ★
// ★ ⇒ ★ 否则负控守的是一份影子实现、★ 主判据烂了它照样绿 ★
// ★ ⇒ ★ 下面的 N1–N4 全部调 `judgeGuardShape`、★ N5–N6 全部调
// ★ `guardShapeIsCandidate` / `guardShapeHasRedExit` ★

// guardShapeCodes 返回一组违例的 code 集合（★ 给负控断言用 ★）。
func guardShapeCodes(vs []guardViolation) map[string]int {
	out := map[string]int{}
	for _, v := range vs {
		out[v.Code]++
	}
	return out
}

// TestGuardShapeNegativeDudScriptIsCaught N1：★ 一枚哑弹必须被抓住。
//
// ★ 合成数据：★ 候选里有一个「会报问题、★ 却无红出口」的脚本、★
// ★ 台账把它定性成 `gate` ⇒ ⇒ ★ 判据必须报 `no-red-exit` ★。
func TestGuardShapeNegativeDudScriptIsCaught(t *testing.T) {
	cands := []guardCandidate{{Path: "scripts/synthetic-dud-check.sh", HasRedExit: false}}
	rows := []guardLedgerRow{{
		Path: "scripts/synthetic-dud-check.sh", Class: "gate",
		HasRedExit: false, Reason: "★ 合成：★ 定性成 gate、★ 但没有红出口 ★",
	}}
	codes := guardShapeCodes(judgeGuardShape(cands, rows))
	if codes["no-red-exit"] != 1 {
		t.Fatalf("★ 哑弹没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
	// ★ 对照腿：★ 同一个候选、★ 但**有**红出口 ⇒ ⇒ ★ 同一份实现必须不报 ★
	cands[0].HasRedExit = true
	rows[0].HasRedExit = true
	codes = guardShapeCodes(judgeGuardShape(cands, rows))
	if codes["no-red-exit"] != 0 {
		t.Fatalf("★ 对照腿也红了 ⇒ 判据分不出两种形态：★ codes=%v", codes)
	}
}

// TestGuardShapeNegativeMissingLedgerIsCaught N2：★ 漏登记必须被抓住。
func TestGuardShapeNegativeMissingLedgerIsCaught(t *testing.T) {
	cands := []guardCandidate{{Path: "scripts/synthetic-unlisted-check.sh", HasRedExit: true}}
	codes := guardShapeCodes(judgeGuardShape(cands, nil))
	if codes["missing-ledger"] != 1 {
		t.Fatalf("★ 漏登记没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestGuardShapeNegativeStaleLedgerIsCaught N3：★ 死行必须被抓住。
func TestGuardShapeNegativeStaleLedgerIsCaught(t *testing.T) {
	rows := []guardLedgerRow{{
		Path: "scripts/synthetic-deleted-check.sh", Class: "gate",
		HasRedExit: true, Reason: "★ 合成：★ 脚本已被删 ★",
	}}
	codes := guardShapeCodes(judgeGuardShape(nil, rows))
	if codes["stale-ledger"] != 1 {
		t.Fatalf("★ 死行没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestGuardShapeNegativeLedgerMismatchIsCaught N4：★ 台账与实测不一致必须被抓住。
//
// ★ ★ 这一条守的是「**台账自己说了算**」那个失效形态 ★
func TestGuardShapeNegativeLedgerMismatchIsCaught(t *testing.T) {
	cands := []guardCandidate{{Path: "scripts/synthetic-mismatch-check.sh", HasRedExit: true}}
	rows := []guardLedgerRow{{
		Path: "scripts/synthetic-mismatch-check.sh", Class: "gate",
		HasRedExit: false, Reason: "★ 合成：★ 台账说没有红出口、★ 实测有 ★",
	}}
	codes := guardShapeCodes(judgeGuardShape(cands, rows))
	if codes["ledger-mismatch"] != 1 {
		t.Fatalf("★ 台账与实测不一致没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestGuardShapeNegativeCensusNeedNoRedExit N7：★ `census` 类**不该**被要求有红出口。
//
// ★ ★ 这一条是「**判据不许过宽**」的对照腿：★ 若把 census 也要求成 gate、
// ★ ⇒ ★ 门会开始要求「只出事实的脚本」也去失败 ⇒ ★ ⇒ ★ 那是在制造假的失败语义 ★
func TestGuardShapeNegativeCensusNeedNoRedExit(t *testing.T) {
	cands := []guardCandidate{{Path: "scripts/synthetic-census-report.sh", HasRedExit: false}}
	rows := []guardLedgerRow{{
		Path: "scripts/synthetic-census-report.sh", Class: "census",
		HasRedExit: false, Reason: "★ 合成：★ 只出事实报告 ★",
	}}
	codes := guardShapeCodes(judgeGuardShape(cands, rows))
	if codes["no-red-exit"] != 0 || codes["ledger-mismatch"] != 0 {
		t.Fatalf("★ census 被错误地要求有红出口 ⇒ 判据过宽：★ codes=%v", codes)
	}
}

// guardShapeWriteScript 在临时目录写一个脚本并返回相对路径。
func guardShapeWriteScript(t *testing.T, dir string, rel string, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

// TestGuardShapeNegativeScannerHasTeeth N5／N6：★ 扫描器本身要有牙、★ 且不许过宽。
//
// ★ N5：★ 一个「像门 ＋ 会报问题 ＋ 无红出口」的文件 ⇒ 必须进候选、★ 且被认出没有红出口 ★
// ★ N6：★ 一个「不像门」的文件 ＋ 一个「像门但不报问题」的文件 ⇒ **都不许**进候选 ★
func TestGuardShapeNegativeScannerHasTeeth(t *testing.T) {
	dir := t.TempDir()

	// N5：★ 真·哑弹样本。
	guardShapeWriteScript(t, dir, "scripts/synthetic-check.sh", `#!/usr/bin/env bash
set -e
echo "开始检查"
if [ 1 -eq 2 ]; then
    echo "✗ 检查不通过"
fi
echo "检查结束"
`)
	// N6-1：★ 名字不像门。
	guardShapeWriteScript(t, dir, "scripts/synthetic-helper.sh", `#!/usr/bin/env bash
echo "✗ 这不是判据"
`)
	// N6-2：★ 像门、★ 但不报问题。
	guardShapeWriteScript(t, dir, "scripts/synthetic-check-quiet.sh", `#!/usr/bin/env bash
echo "一切正常"
exit 0
`)

	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return rerr
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("遍历临时目录失败：%v", err)
	}

	cands := guardShapeScanFiles(t, dir, files)
	if len(cands) != 1 {
		t.Fatalf("★ 扫描结果应当**恰好** 1 个候选（★ 哑弹样本 ★）、★ 实得 %d 个：%v", len(cands), cands)
	}
	if cands[0].Path != "scripts/synthetic-check.sh" {
		t.Fatalf("★ 扫到的不是哑弹样本：%q", cands[0].Path)
	}
	if cands[0].HasRedExit {
		t.Fatalf("★ 哑弹样本被误判成「有红出口」⇒ 扫描器有假绿")
	}

	// ★ 判据必须把它报红（★ 扫描 ＋ 判定 ＋ 报错 三段连起来 ★）。
	rows := []guardLedgerRow{{
		Path: cands[0].Path, Class: "gate",
		HasRedExit: false, Reason: "★ 合成：★ 定性成 gate、★ 但没有红出口 ★",
	}}
	codes := guardShapeCodes(judgeGuardShape(cands, rows))
	if codes["no-red-exit"] != 1 {
		t.Fatalf("★ 端到端（★ 扫描 → 判定 ★）没报红 ⇒ 整条链无牙：★ codes=%v", codes)
	}
}

// TestGuardShapeNegativeScannerAcceptsRedExit N8：★ 扫描器必须认出「有红出口」的形态。
//
// ★ ★ 这是 N5 的**对照腿**（★ 两种候选实现必须给出不同读数 ★）。
func TestGuardShapeNegativeScannerAcceptsRedExit(t *testing.T) {
	dir := t.TempDir()
	guardShapeWriteScript(t, dir, "scripts/synthetic-check.sh", `#!/usr/bin/env bash
set -e
FAIL_COUNT=0
if [ 1 -eq 2 ]; then
    echo "✗ 检查不通过"
    FAIL_COUNT=$((FAIL_COUNT + 1))
fi
if [ "$FAIL_COUNT" -gt 0 ]; then
    exit 1
fi
`)

	var files []string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})

	cands := guardShapeScanFiles(t, dir, files)
	if len(cands) != 1 {
		t.Fatalf("★ 应当恰好 1 个候选、★ 实得 %d 个", len(cands))
	}
	if !cands[0].HasRedExit {
		t.Fatalf("★ 有 `exit 1` 的样本被误判成「无红出口」⇒ 扫描器口径漂了")
	}
}

// TestGuardShapeNegativeSetEArithTrapIsCaught N8：★ 「`set -e` ∧ 独立 `((VAR++))`」
// ★ 必须被抓住；★ 而它的两个对照腿（★ 改成赋值式 ／ 去掉 `set -e` ★）必须不报。
func TestGuardShapeNegativeSetEArithTrapIsCaught(t *testing.T) {
	bad := "#!/usr/bin/env bash\nset -e\nFAILED=0\necho \"x\"\n((FAILED++))\n"
	hits := guardShapeFindSetEArithTraps("scripts/synthetic-trap.sh", bad)
	if len(hits) != 1 {
		t.Fatalf("★ B 族陷阱没被抓住 ⇒ 判据无牙：★ hits=%v", hits)
	}
	if hits[0].Var != "FAILED" || hits[0].Op != "++" {
		t.Fatalf("★ 变量名或运算符没读对：%+v", hits[0])
	}

	// ★ 对照腿 1：★ 改成赋值式 ⇒ ★ 退出码恒 0 ⇒ ⇒ ★ 不该报 ★
	fixed := "#!/usr/bin/env bash\nset -e\nFAILED=0\necho \"x\"\nFAILED=$((FAILED + 1))\n"
	if got := guardShapeFindSetEArithTraps("scripts/synthetic-ok.sh", fixed); len(got) != 0 {
		t.Fatalf("★ 赋值式形态被误报 ⇒ 判据过宽：★ %v", got)
	}

	// ★ 对照腿 2：★ 没有 `set -e` ⇒ ★ `((VAR++))` 不会中止任何东西 ⇒ ⇒ ★ 不该报 ★
	noSetE := "#!/usr/bin/env bash\nFAILED=0\necho \"x\"\n((FAILED++))\n"
	if got := guardShapeFindSetEArithTraps("scripts/synthetic-nosete.sh", noSetE); len(got) != 0 {
		t.Fatalf("★ 无 set -e 的形态被误报 ⇒ 判据过宽：★ %v", got)
	}

	// ★ 对照腿 3：★ `((VAR++))` 写在**条件里** ⇒ ★ 非零退出码被条件吸收 ⇒ ⇒ ★ 不该报 ★
	inCond := "#!/usr/bin/env bash\nset -e\nFAILED=0\nif ((FAILED++)); then echo x; fi\n"
	if got := guardShapeFindSetEArithTraps("scripts/synthetic-cond.sh", inCond); len(got) != 0 {
		t.Fatalf("★ 条件里的形态被误报 ⇒ 判据过宽：★ %v", got)
	}
}
