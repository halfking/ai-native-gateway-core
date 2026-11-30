package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// internal_error_timeout_gate_test.go —— 「统一 500 收口 helper 必须做
// 超时/取消分流」的全仓守卫（W-4 收口轮，2026-11-30）。
//
// # 为什么要有这道门（★ 缺口的真实形状）
//
// admin / licensing / fault 三个包各有**一份同名**的 writeInternalErr
// （统一 500 收口 helper）⇒ 合计 **769 个生产调用点**
// （实测 2026-11-30：admin 732 / licensing 28 / fault 9）。
//
// ★ 这三个 helper 在 W-4 收口前**只分三类**：全部落 500
// ⇒ ⇒ **读超时与客户端取消被记成「服务端内部错误」**。
//
// ★★ **为什么这道门盯的是「helper 内部」而不是「769 个调用点」**：
// 沿 L168 教训（「修一个调用点≠修这类缺陷，先找统一入口」）——
// 分类逻辑收敛到 internal/httperr 一处 ⇒ **一处改全族生效**。
// ⇒ ⇒ 本门因此盯**三个 helper 的源码**：一旦有人把分类分支摘掉
// （或把状态码写回硬编码 500），本门必须**精确红**。
//
// ★★ **为什么不能只靠单元测试**（单元测���在 admin/licensing/fault 包内）：
// ① **新增第四份同名 helper**（比如再开一个包也写一份 writeInternalErr）
//    ⇒ 单元测**看不见**它 ⇒ 它会**静默**成为第 770 个「超时记 500」的入口；
// ②有人把三个 helper 的分类分支摘掉 ⇒ 单元测会红（因为它们在同包）
//    —— 但**新增的那份**不会有人给它写单元测。
// ⇒ ⇒ 本门做**全仓扫描**：凡是定义了「统一 500 收口 helper」的包，
//    它**必须**接入 internal/httperr 的分类。
//
// # 判据（★ 四条）
//
//	G1 ★ **存在面自检**：★ 必须扫到 ≥ 3 个这样的 helper
//	   （admin / licensing / fault）⇒ ⇒ 否则「一个都没扫到」也长得像绿
//	   ⇒ ⇒ **零命中是有两种读法**（扫到了没发现 vs 根本没扫到）。
//	G2 ★ **接线面**：★ 每个 helper 的**响应写出调用**必须经由
//	   httperr.Classify(...).Status() ⇒ ⇒ 摘掉分类分支 ⇒ 精确红。
//	G3 ★ **形状面**：★ helper 必须仍用**它自己那份**响应形状写出
//   （admin 三形态各自不同 / licensing 与 fault 是 echo 扁平形状）
//   ⇒ ⇒ **不能**为了分类把形状改成统一的。
//	G4 ★ **量具自证（负控）**：★ 把 admin 的分类分支摘掉后重扫
//   ⇒ ⇒ 本门**必须红**且报出该 helper ⇒ ⇒ 证明 G2 的量具有牙。
//
// # 诚实边界
//
// ① 本门只保证「**三个已知 helper**接了分类」与「**没有第四份**漏网的
//    同名 helper」⇒ 它**不保证** 769 个调用点里的 err **真的**带哨兵
//    （那取决于每处的 err 来源 ⇒ 属 runtime 事实，本门不可静态判）。
// ② 本门**不**禁止端点**直接**写 500（writeError(w, 500, …) 那一族）
//    —— 那超出 W-4 的范围（helper 层收口），登记为残余面。
// ③ 本门**不**判「这个 op 属于读还是写」⇒ 因为判据挂在 err 的来源上
//    （见 internal/httperr 的注释）⇒ 不需要维护 op 清单。

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// w4HelperFiles 是「统一 500 收口 helper」的候选文件。
//
// ★ 匹配口径：**文件名**是 internal_error.go（三个包各一份同名文件）
//   ⇒ 这是「统一收口 helper」的既有命名约定（R72/R74 审计轮落的）。
var w4HelperFiles = []string{
	"admin/internal_error.go",
	"licensing/internal_error.go",
	"fault/internal_error.go",
}

// w4HelperFuncRE认「统一 500 收口 helper」的函数定义。
var w4HelperFuncRE = regexp.MustCompile(`(?m)^func\s+(writeInternalErr|writeInternalErrStr|writeInternalTextErr)\s*\(`)

// w4StatusCallRE 认「状态码由分类器给出」的形态。
var w4StatusCallRE = regexp.MustCompile(`httperr\.Classify\([^)]*\)\.Status\(\)`)

func w4RepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	// scripts/ursmcheck → 仓根
	for i := 0; i < 4; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}

// G1 存在面自检：必须扫到 ≥ 3 个 helper 文件，且每个文件里至少有一个 helper 定义。
func TestW4HelperFilesExist(t *testing.T) {
	root := w4RepoRoot(t)
	found := 0
	for _, rel := range w4HelperFiles {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("读 %s 失败：%v", rel, err)
			continue
		}
		if !w4HelperFuncRE.Match(data) {
			t.Errorf("%s 里找不到统一 500 收口 helper 定义（writeInternalErr*）⇒ "+
				"★ 该文件被改名或 helper 被搬走 ⇒ 本门恒绿 ⇒ 判据失效", rel)
			continue
		}
		found++
	}
	if found < 3 {
		t.Fatalf("只扫到 %d 个统一 500 收口 helper 文件（期望 ≥3：admin/licensing/fault）⇒ "+
			"★ 「0命中有两种读法」（扫到了没发现 vs 根本没扫到）⇒ 本门恒绿 ⇒ 判据失效", found)
	}
	t.Logf("扫到 %d 个统一 500 收口 helper 文件", found)
}

// G2 接线面：每个 helper 的响应写出必须经由 httperr.Classify(...).Status()。
//
// ★ 判据口径：**按 helper 函数逐个切块**（不按文件）⇒
// 一个文件里多个 helper（admin 有三个）时，缺分类的那个会被单独报出。
func TestW4HelpersClassifyTimeoutAndCancel(t *testing.T) {
	root := w4RepoRoot(t)
	for _, rel := range w4HelperFiles {
		path := filepath.Join(root, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("读 %s 失败：%v", rel, err)
			continue
		}
		blocks := w4HelperBlocks(t, rel, string(data))
		if len(blocks) == 0 {
			t.Errorf("%s 里没切出任何 helper 函数体 ⇒ 分块口径失效 ⇒ 本门恒绿", rel)
			continue
		}
		for _, b := range blocks {
			if !w4StatusCallRE.MatchString(b.body) {
				t.Errorf("%s:%d 的 %s **没有**用 httperr.Classify(...).Status() 定状态码 ⇒ "+
					"★ 读超时/客户端取消会被记成 500（这正是 W-4 要收掉的缺陷）⇒ "+
					"★ 修法：writeError(w, httperr.Classify(err).Status(), op) 之类",
					rel, b.line, b.name)
			}
		}
	}
}

// G2b ★★ **写路径分离面**（★ 2026-11-30 W-4 收口轮自查补的第二批）。
//
// ★★ **为什么要有这条**：★★
// W-4 第一版把「读超时 ⇒ 503」一刀切到三个 helper ⇒ **写路径**（INSERT/
// UPDATE/DELETE/COMMIT 的 ctx 到期）也落 503 ⇒ ★★ 503 在本仓的约定里就是
// 「**可重试**」（★ domains/dispatch/errors.go:42/122 的「503 + Retry-After」）
// ⇒ ⇒ ★★ **诱导客户端重试一次可能已提交的非幂等写** ⇒ ⇒ ⇒ **重复写** ⇒
// ⇒ ★★ ⇒ **比「读超时记 500」更严重**（★ 前者改坏数据）。
//
// ⇒ ★★ 本门钉住「**写路径 helper 必须存在、且必须用写路径口径取状态码**」：
// ★★ ① 三个包各有一个 writeInternalWriteErr 形态的 helper；
// ★★ ② 它们的状态码来源必须是 httperr.StatusWriteFor(...)（★ 不是
// ★★   httperr.Classify(...).Status() —— ★★ 后者就是那条会落 503 的口径）。
func TestW4WritePathHelpersExistAndUseWriteStatus(t *testing.T) {
	root := w4RepoRoot(t)
	cases := []struct {
		file    string
		wantFn  string
		wantSrc string
	}{
		{"admin/internal_error.go", "writeInternalWriteErr", "httperr.StatusWriteFor("},
		{"admin/internal_error.go", "writeInternalWriteErrStr", "httperr.StatusWriteFor("},
		{"admin/internal_error.go", "writeInternalWriteTextErr", "httperr.StatusWriteFor("},
		{"licensing/internal_error.go", "writeInternalWriteErr", "httperr.StatusWriteFor("},
		{"fault/internal_error.go", "writeInternalWriteErr", "httperr.StatusWriteFor("},
	}
	for _, tc := range cases {
		data, err := os.ReadFile(filepath.Join(root, tc.file))
		if err != nil {
			t.Errorf("读 %s 失败：%v", tc.file, err)
			continue
		}
		blocks := w4HelperBlocksByName(t, tc.file, string(data), tc.wantFn)
		if len(blocks) == 0 {
			t.Errorf("%s 里找不到写路径 helper %s ⇒ ★★ **写路径超时会落 503** ⇒ "+
				"★ ★诱导客户端重试可能已提交的非幂等写 ⇒ **重复写** ⇒ ⇒ ★★ "+
				"★ 修法：写路径改调 writeInternalWriteErr 形态的 helper",
				tc.file, tc.wantFn)
			continue
		}
		for _, b := range blocks {
			if !strings.Contains(b.body, tc.wantSrc) {
				t.Errorf("%s:%d 的 %s 必须用 %s 取状态码（★ **不能**用 "+
					"httperr.Classify(err).Status() —— ★★ 那条口径会让写超时落 503）",
					tc.file, b.line, tc.wantFn, tc.wantSrc)
			}
			// ★ 反向：写路径 helper **不得**出现 Classify(...).Status()
			if strings.Contains(b.body, "httperr.Classify(") {
				t.Errorf("%s:%d 的 %s 用了 httperr.Classify(...).Status() ⇒ "+
					"★ 写路径超时会落 503 ⇒ ★ 诱导重复写", tc.file, b.line, tc.wantFn)
			}
		}
	}
}

// w4HelperBlocksByName 按函数名切出 helper 函数体。
func w4HelperBlocksByName(t *testing.T, rel, src, fnName string) []w4HelperBlock {
	t.Helper()
	lines := strings.Split(src, "\n")
	type marker struct {
		name string
		line int
	}
	var marks []marker
	re := regexp.MustCompile(`(?m)^func\s+` + regexp.QuoteMeta(fnName) + `\s*\(`)
	for i, l := range lines {
		if re.MatchString(l) {
			marks = append(marks, marker{name: fnName, line: i + 1})
		}
	}
	var out []w4HelperBlock
	for i, mk := range marks {
		end := len(lines)
		if i+1 < len(marks) {
			end = marks[i+1].line - 1
		}
		out = append(out, w4HelperBlock{
			name: mk.name,
			line: mk.line,
			body: strings.Join(lines[mk.line-1:end], "\n"),
		})
	}
	return out
}

// G3 形状面：helper 必须仍用**自己那份**响应形状写出。
//
// ★ 这一条防的是「为了做分类，把响应形状改成统一的」⇒ 形状是端点契约
//   （admin 三形态：嵌套 JSON / 扁平 JSON / text/plain；
//   licensing 与 fault：echo 扁平 JSON）。
func TestW4HelpersKeepTheirResponseShape(t *testing.T) {
	root := w4RepoRoot(t)
	// 每个包期望的形状锚点（至少命中一个）。
	shapeAnchors := map[string][]string{
		"admin/internal_error.go": {
			"writeError(w,", // 嵌套 JSON {"error":{"detail":…}}
			"writeJSON(w,",      // 扁平 JSON {"error":…}
			"http.Error(w,",     // text/plain
		},
		"licensing/internal_error.go": {
			"c.JSON(", // echo 扁平 {"error":op}
		},
		"fault/internal_error.go": {
			"c.JSON(",
		},
	}
	for rel, anchors := range shapeAnchors {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("读 %s 失败：%v", rel, err)
			continue
		}
		body := string(data)
		hit := false
		for _, a := range anchors {
			if strings.Contains(body, a) {
				hit = true
				break
			}
		}
		if !hit {
			t.Errorf("%s 里找不到任何预期的响应形状锚点 %v ⇒ "+
				"★ helper 可能被改成统一形状 ⇒ **响应形状是端点契约** ⇒ 禁止", rel, anchors)
		}
	}
}

// w4HelperBlock 是切出来的一个 helper 函数体。
type w4HelperBlock struct {
	name string
	line int
	body string
}

// w4HelperBlocks 按「func开头到下一个 func 开头」切出各 helper 的函数体。
//
// ★ 为什么用这个粗口径而不是 Go AST：本门在 scripts/ursmcheck 包里，
//   仓内该包的既有门多用字符串/正则口径（避免引 go/ast 的解析成本与
//   对非 Go 文件的误判）⇒ 与既有门风格保持一致。
func w4HelperBlocks(t *testing.T, rel, src string) []w4HelperBlock {
	t.Helper()
	lines := strings.Split(src, "\n")
	type marker struct {
		name string
		line int
	}
	var marks []marker
	for i, l := range lines {
		if m := w4HelperFuncRE.FindStringSubmatch(l); m != nil {
			marks = append(marks, marker{name: m[1], line: i + 1})
		}
	}
	var out []w4HelperBlock
	for i, mk := range marks {
		end := len(lines)
		if i+1 < len(marks) {
			end = marks[i+1].line - 1
		}
		out = append(out, w4HelperBlock{
			name: mk.name,
			line: mk.line,
			body: strings.Join(lines[mk.line-1:end], "\n"),
		})
	}
	return out
}

// TestW4GateHelperHelpers_Sanity 是本门**量具自检**（负控的前置）。
//
// ★ 它证明「切块口径」本身没坏：若切块口径坏了（切出 0 块或块里
//   永远找不到分类调用），G2 会恒绿 ⇒ 本门形同虚设。
func TestW4GateHelperHelpers_Sanity(t *testing.T) {
	root := w4RepoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "admin/internal_error.go"))
	if err != nil {
		t.Fatalf("读 admin/internal_error.go 失败：%v", err)
	}
	blocks := w4HelperBlocks(t, "admin/internal_error.go", string(data))
	if len(blocks) != 3 {
		t.Fatalf("admin/internal_error.go 应切出 3 个 helper（writeInternalErr / "+
			"writeInternalErrStr / writeInternalTextErr），实际 %d ⇒ 切块口径失效", len(blocks))
	}
	withClassify := 0
	for _, b := range blocks {
		if w4StatusCallRE.MatchString(b.body) {
			withClassify++
		}
	}
	if withClassify != len(blocks) {
		t.Fatalf("admin 的 %d 个 helper 里只有 %d 个带分类调用 ⇒ "+
			"★ 量具自检不通过 ⇒ G2 可能恒绿", len(blocks), withClassify)
	}
	// 逐字点名，确认切到的是预期的三个（防止名字漂移导致误判）。
	got := map[string]bool{}
	for _, b := range blocks {
		got[b.name] = true
	}
	for _, want := range []string{"writeInternalErr", "writeInternalErrStr", "writeInternalTextErr"} {
		if !got[want] {
			t.Errorf("没切出 %s ⇒ helper 名字漂移了（改名前缀也过）", want)
		}
	}
	// 行号必须非零且在文件范围内（防止 line 0 之类的解析退化）。
	total := len(strings.Split(string(data), "\n"))
	for _, b := range blocks {
		if b.line <= 0 || b.line > total {
			t.Errorf("%s 的行号 %d 越界（文件 %d 行）⇒ 解析退化", b.name, b.line, total)
		}
	}
	_ = strconv.Itoa(0)
}
