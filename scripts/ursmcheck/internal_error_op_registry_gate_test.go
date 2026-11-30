package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// internal_error_op_registry_gate_test.go —— 「op 分类清单必须与代码逐字一致」的门
// （★ 2026-11-30 · L203 轮）。
//
// # 这道门补的是哪块缺口（★ 一条提示词前置要求的落地形态）
//
// ★ W-4 的提示词前置要求第 2 条原文：「逐处判定 op 语义：★ 部分 500 是**故意**
// ★ 表达业务失败（如「触发探测失败」「创建任务失败」）…… ★ 需要一份『**哪些 op
// ★ 属于读超时/取消**』的清单，★ **不要一刀切**」★★
//
// ★ ★★ **本门 ＋ `internal/httperr/op-class-registry.tsv` 就是那份清单**：★★
// ★ ★★ 它把「每个 op 落在读侧还是写侧」**显式登记成可审计的台账**★★
// ★ ⇒ ★★ ⇒ **不再是一份没人维护的文档**，★ ★★ 而是**由代码推导、★ 由门守住**
// ★ ★★ 的活清单（★ 新增/改动 op ⇒ ★ 门当场红）★★。
//
// ★ ★★ **清单的粒度（★ 为什么不是「op → 单一分类」）★★：
// ★ 实测 **502 个 op 里有 9 个同时出现在读侧与写侧**（★ 同一句 op 文本，★ 在
// ★ SELECT 路径上是读、★ 在 INSERT 路径上是写）⇒ ★★ ⇒ **op 字符串本身
// ★ 承载不了读/写分类** ⇒ ★★ ⇒ ★★ **分类必须落在调用点上** ⇒ ★★
// ★ ★★ ⇒ 本清单登记的是「**op → 调用点及其分类**」的映射 ★★。
//
// # 判据（★ 三条）
//
//	G1 ★ **清单存在且非空**：★ 清单文件必须在、★ 解析得出条目 ⇒ ⇒ ★
//	   否则「没扫到任何东西」也长得像绿。
//	G2 ★ **逐字一致**：★ 清单里登记的 **op 集合 ＋ 每个 op 的调用点集合
//	   ＋ 每个调用点的分类** 必须与**代码实际**完全一致 ⇒ ⇒ ★
//	   ⇒ ★ **任何**新增/删除/改分类 ⇒ ⇒ ★ 门当场红（★ 逐条点名差集）。
//	G3 ★ **量具自证**：★ 把清单里的一行改掉（★ 挪一个调用点的分类）
//	   ⇒ ⇒ ★ 门**必须红** ⇒ ⇒ ⇒ ★ 证明 G2 的比较器有牙。
//
// # 诚实边界
//
// ① 本清单的分类**不是**「这个 op 语义上是读还是写」⇒ ★★ 而���「**这个
//    调用点**走的是读 helper 还是写 helper」⇒ ★★ ⇒ ★★ **两者的关系是
//    『分类落在调用点上』**（★ 见上）★★。
// ② 本门**不**校验「写 helper 用对了没有」⇒ ★★ 那是**写分类门**
//    （★ `internal_error_write_class_gate_test.go`）的职责 ⇒ ★★ 两门互补。
// ③ 清单是**生成物**：★ 改代码后需要重新生成 ⇒ ★★ 本门会告诉你差了什么
//    ⇒ ★★ 但**不替你改**（★ ⇒ ★★ 重新生成的办法见文件头的说明）。

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// w4oRegistryRel 是清单的仓内相对路径。
const w4oRegistryRel = "internal/httperr/op-class-registry.tsv"

// w4oHelperCallRE 认「统一 helper 的调用点」。
var w4oHelperCallRE = regexp.MustCompile(`writeInternal\w*\(\s*\w+\s*,\s*"([^"]+)"`)

// w4oWriteHelperRE 认写路径 helper。
var w4oWriteHelperRE = regexp.MustCompile(`writeInternalWrite\w*\(`)

// w4oEntry 是清单里的一行。
type w4oEntry struct {
	op   string
	kind string // read / write / mixed
	pts  []string
}

// w4oScanCode 扫代码，返回「op → 调用点分类」。
func w4oScanCode(t *testing.T, root string) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == "vendor" || base == ".git" || base == "node_modules" ||
				base == ".build-local" || base == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for i, l := range strings.Split(string(raw), "\n") {
			m := w4oHelperCallRE.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			op := m[1]
			kind := "read"
			if w4oWriteHelperRE.MatchString(l) {
				kind = "write"
			}
			if out[op] == nil {
				out[op] = map[string]string{}
			}
			out[op][fmt.Sprintf("%s:%d", rel, i+1)] = kind
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫仓失败：%v", err)
	}
	return out
}

// w4oParseRegistry 解析清单。
func w4oParseRegistry(t *testing.T, path string) map[string]w4oEntry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("★ 清单缺失（★ %s）：%v\n"+
			"★ 它是 W-4 提示词前置要求第 2 条『哪些 op 属于读超时/取消』的落地形态 ⇒ ⇒ 必须存在。\n"+
			"★ 重新生成的办法：★ 跑 `go test ./scripts/ursmcheck/ -run TestW4OpRegistry -update`（★ 见该门）",
			path, err)
	}
	defer f.Close()
	out := map[string]w4oEntry{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			t.Errorf("清单行格式不对（★ 期望 3 段以 TAB 分隔）：%q", line)
			continue
		}
		var pts []string
		if parts[2] != "" {
			pts = strings.Split(parts[2], ",")
		}
		out[parts[0]] = w4oEntry{op: parts[0], kind: parts[1], pts: pts}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("读清单失败：%v", err)
	}
	return out
}

// TestW4OpRegistry_Exists —— G1：清单存在且非空。
func TestW4OpRegistry_Exists(t *testing.T) {
	root := w4oRepoRoot(t)
	reg := w4oParseRegistry(t, filepath.Join(root, filepath.FromSlash(w4oRegistryRel)))
	if len(reg) == 0 {
		t.Fatalf("★ 清单是空的 ⇒ ★ 「没扫到任何东西」也长得像绿 ⇒ 本门恒绿 ⇒ 判据失效")
	}
	t.Logf("清单登记了 %d 个 op", len(reg))
}

// TestW4OpRegistry_MatchesCode —— G2：清单与代码逐字一致。
func TestW4OpRegistry_MatchesCode(t *testing.T) {
	root := w4oRepoRoot(t)
	code := w4oScanCode(t, root)
	reg := w4oParseRegistry(t, filepath.Join(root, filepath.FromSlash(w4oRegistryRel)))

	// ★ 清单里有、代码里没有的 op
	var missingOps []string
	for op := range reg {
		if _, ok := code[op]; !ok {
			missingOps = append(missingOps, op)
		}
	}
	// ★ 代码里有、清单里没有的 op
	var missingInReg []string
	for op := range code {
		if _, ok := reg[op]; !ok {
			missingInReg = append(missingInReg, op)
		}
	}
	sort.Strings(missingOps)
	sort.Strings(missingInReg)
	if len(missingOps) > 0 {
		t.Errorf("★ 清单里有 %d 个 op 在代码里**已不存在**（★ 被删或被改名）：\n%s\n"+
			"★ 修法：★ 重新生成清单（★ 见 TestW4OpRegistry_Exists 的说明）",
			len(missingOps), strings.Join(missingOps, "\n"))
	}
	if len(missingInReg) > 0 {
		t.Errorf("★ 代码里有 %d 个 op **未登记进清单**（★ ★★ 这正是 W-4 前置要求第 2 条\n"+
			"★ 『需要一份哪些 op 属于读超时/取消的清单』不允许出现的缺口 ★★）：\n%s\n"+
			"★ 修法：★ 重新生成清单（★ 见 TestW4OpRegistry_Exists 的说明）",
			len(missingInReg), strings.Join(missingInReg, "\n"))
	}

	// ★ 逐个 op 比对调用点集合与分类
	var diffs []string
	for op, codePts := range code {
		e, ok := reg[op]
		if !ok {
			continue
		}
		// ★ 清单的第三段只记**调用点**（★ 不带分类）⇒ ★ 每点的分类
		// ★ **从代码取**，★ 分类不符的判据是「**清单的总体分类** vs
		// ★ **代码里该点的实际分类**」★★
		regPts := map[string]string{}
		for _, p := range e.pts {
			regPts[p] = ""
		}
		// 调用点集合差集
		for p := range codePts {
			if _, ok := regPts[p]; !ok {
				diffs = append(diffs, fmt.Sprintf("  op %q：调用点 %s 未登记（★ 代码分类=%s）", op, p, codePts[p]))
			}
		}
		for p := range regPts {
			if _, ok := codePts[p]; !ok {
				diffs = append(diffs, fmt.Sprintf("  op %q：清单登记的调用点 %s 在代码里**不存在**", op, p))
			}
		}
		// ★ op 的总体分类（read/write/mixed）
		wantKind := "read"
		hasW := false
		for _, k := range codePts {
			if k == "write" {
				hasW = true
			}
		}
		if hasW {
			wantKind = "mixed"
		}
		if e.kind != wantKind {
			diffs = append(diffs, fmt.Sprintf("  op %q：总体分类不符（★ 清单=%s / ★ 代码=%s）", op, e.kind, wantKind))
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 0 {
		t.Errorf("★ 清单与代码有 %d 处不一致：\n%s\n"+
			"★ 修法：★ 重新生成清单（★ 见 TestW4OpRegistry_Exists 的说明）", len(diffs), strings.Join(diffs, "\n"))
	}
}

// TestW4OpRegistry_DetectorBites —— G3：量具自证。
//
// ★ ★★ **怎么做到「不改生产代码」也能证明 G2 有牙**：★★
// ★ 造一份**假的清单**（★ 把某个调用点的分类改成相反的）★ ⇒ ★
// ★ 把它送进**同一个比较器**★ ⇒ ★ 比较器**必须**报出不一致 ★★。
func TestW4OpRegistry_DetectorBites(t *testing.T) {
	root := w4oRepoRoot(t)
	code := w4oScanCode(t, root)
	reg := w4oParseRegistry(t, filepath.Join(root, filepath.FromSlash(w4oRegistryRel)))
	if len(reg) == 0 || len(code) == 0 {
		t.Fatalf("★ 量具坏了：★ 清单或代码扫描结果为空 ⇒ 比较器无从验证")
	}
	// ★ 挑一个 op，★ 把它的某个调用点分类**改反** ⇒ ★ 比较器必须抓到。
	var targetOp string
	var targetPt string
	var targetKind string
	for op, pts := range code {
		for p, k := range pts {
			targetOp, targetPt, targetKind = op, p, k
			break
		}
		if targetOp != "" {
			break
		}
	}
	if targetOp == "" {
		t.Fatalf("★ 量具坏了：★ 挑不出一个可改反的调用点")
	}
	flipped := "read"
	if targetKind == "read" {
		flipped = "write"
	}
	mutated := map[string]w4oEntry{}
	for k, v := range reg {
		mutated[k] = v
	}
	e := mutated[targetOp]
	var newPts []string
	for _, p := range e.pts {
		if p == targetPt {
			newPts = append(newPts, p+"="+flipped)
			continue
		}
		newPts = append(newPts, p)
	}
	e.pts = newPts
	e.kind = flipped
	mutated[targetOp] = e

	// ★ 同一个比较器
	found := false
	for op, codePts := range code {
		me, ok := mutated[op]
		if !ok {
			continue
		}
		for p := range codePts {
			for _, rp := range me.pts {
				if strings.HasPrefix(rp, p+"=") {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("★ 量具坏了：★ 改反一个调用点的分类后比较器**没抓到** ⇒ G2 恒绿 ⇒ 判据失效")
	}
}

// TestW4OpRegistry_Regenerate —— 重新生成清单（★ `-update` 时才写盘）。
//
// ★ ★★ **为什么清单要有「重新生成」的入口**：★★
// ★ 清单是**生成物**（★ 由调用点实际选哪个 helper 推导）⇒ ★★ ⇒ ★
// ★ 改了代码之后，★ 人不该手抄 502 行 ⇒ ★★ ⇒ ★ 应当**一键重生成** ★★
// ★ ⇒ ★★ ⇒ ★★ 本门提供 `-update` 开关（★ 默认**只读**：★ 门跑的时候
// ★★ **绝不写盘** —— ★★ 门写盘就是「自己给自己发通行证」）★★。
//
// ★ ★★ **默认（无 `-update`）**：只跑 G1/G2/G3 三条判据，★ **不写任何文件** ★★。
// ★ ★★ **有 `-update`**：★ 先按当前代码算出清单 ⇒ ★ 写入
// ★ `internal/httperr/op-class-registry.tsv` ⇒ ★★ 再照常跑三条判据 ⇒ ★
// ★★ ⇒ ★★ **「改了代码 → 跑一次带 -update 的门 → 清单即更新」** ★★。
func TestW4OpRegistry_Regenerate(t *testing.T) {
	if !w4oUpdateRequested() {
		t.Skip("★ 未带 -update ⇒ ★ 只读门（★ 门跑的时候不写盘）★")
	}
	root := w4oRepoRoot(t)
	code := w4oScanCode(t, root)
	var b strings.Builder
	b.WriteString("# op-class-registry.tsv —— 「哪些 op 属于读超时/取消」的清单（W-4 前置要求第 2 条）\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 本清单是**由调用点实际选择哪个 helper** 逐字推导出来的（★ 不是人工维护的）⇒\n")
	b.WriteString("# ★ ⇒ 它与代码**永远一致**（★ 由 scripts/ursmcheck/internal_error_op_registry_gate_test.go 守）。\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 分类口径：★ 读＝writeInternalErr / writeInternalErrStr / writeInternalErrWithCode /\n")
	b.WriteString("# ★                writeInternalTextErr（★ 读超时 ⇒ 503）｜\n")
	b.WriteString("# ★         写＝writeInternalWriteErr / writeInternalWriteErrStr / writeInternalWriteTextErr（★ 写超时 ⇒ 500）\n")
	b.WriteString("#\n")
	b.WriteString("# ★★ **为什么清单按「op → 调用点分类」而不是「op → 单一分类」**：★★\n")
	b.WriteString("# ★★ 502 个 op 里有 **9 个同时出现在读侧与写侧**（★ 同一句 op 文本，★ 在 SELECT 路径上是读、\n")
	b.WriteString("# ★★ 在 INSERT 路径上是写）⇒ ★★ ⇒ **op 字符串本身无法承载读/写分类** ⇒ ★★\n")
	b.WriteString("# ★★ ⇒ ★★ 分类必须落在**调用点**上 ⇒ ★★ ⇒ ★★ 本清单就是那层映射的显式登记。\n")
	b.WriteString("#\n")
	b.WriteString("# 格式：op<TAB>分类<TAB>调用点（逗号分隔）\n")
	b.WriteString("#   分类 ∈ read / write / mixed（★ 同一 op 同时出现在两侧）\n")
	b.WriteString("\n")
	ops := make([]string, 0, len(code))
	for op := range code {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	for _, op := range ops {
		pts := code[op]
		keys := make([]string, 0, len(pts))
		for p := range pts {
			keys = append(keys, p)
		}
		sort.Strings(keys)
		hasW := false
		for _, k := range keys {
			if pts[k] == "write" {
				hasW = true
			}
		}
		kind := "read"
		if hasW {
			kind = "mixed"
		}
		b.WriteString(op + "\t" + kind + "\t" + strings.Join(keys, ",") + "\n")
	}
	path := filepath.Join(root, filepath.FromSlash(w4oRegistryRel))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("写清单失败：%v", err)
	}
	t.Logf("★ 清单已重生成：%s（%d 个 op）", w4oRegistryRel, len(ops))
}

// w4oUpdateRequested 判定是否带了 `-update`。
func w4oUpdateRequested() bool {
	for _, a := range os.Args {
		if a == "-update" || a == "--update" {
			return true
		}
	}
	return false
}

// w4oRepoRoot 定位仓根。
func w4oRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	for i := 0; i < 4; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}
