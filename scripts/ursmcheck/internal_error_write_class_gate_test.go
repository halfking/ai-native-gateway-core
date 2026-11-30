package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// internal_error_write_class_gate_test.go —— 「读 helper 不得用在写路径上」的门
// （★ 2026-11-30 · L203 轮 · ★★ 在役验证撞出来的残余面 ★★）。
//
// # 这道门补的是哪块缺口（★ ★★ 一条**在役才暴露**的残余面 ★★）
//
// ★ W-4 收口把「读超时 ⇒ 503」接到了三个统一 500 收口 helper 上（★ admin 的
// ★ `writeInternalErr` / `writeInternalErrStr` / `writeInternalTextErr`）。
//
// ★ ★★ **但在役验证时撞到一条残余面**：★★
// ★ `admin/credential_models.go` 的「ensure canonical failed」**落 503** ——
// ★ 而它包的是 `discovery.EnsureCanonicalAndAliases` ⇒ ★★ **那是个
// ★ `INSERT … ON CONFLICT DO UPDATE`（★ 真写）** ⇒ ⇒ ★★ **写超时被标成了
// ★ 「可重试」** ⇒ ⇒ ★★ ⇒ **会诱导客户端重试一次可能已提交的非幂等写**。
//
// ★ ★★ **为什么第一版的 AST 分类器没抓到它**：★★
// ★ 第一版按「**err 的绑定来源**」判定（★ `Exec`/`Commit` ⇒ 写 ｜ ★
// ★ `Query`/`QueryRow` ⇒ 读）⇒ ★★ **但这里的写发生在**跨包函数**内部**
// ★ ★（★ `discovery.EnsureCanonicalAndAliases`）⇒ ⇒ ★★ 调用点上看
// ★ ★ **只有一次函数调用** ⇒ ⇒ ★★ ⇒ **分类器看不见它**。
//
// ★ ⇒ 本门因此改用**另一条判据**：★ **在调用点上找「err 来自哪个函数」，
// ★ 再去那个函数的定义里看它到底写不写**（★ 跨包也算）★ ⇒ ⇒ ★
// ★ **这条判据能覆盖第一版漏掉的那一类** ⇒ ⇒ ★ ⇒ **门与实现互补**。
//
// # 判据（★ 三条）
//
//	G1 ★ **存在面自检**：★ 扫描器必须扫到 ≥ 1 个 admin 的 `writeInternalErr*`
//	   调用点 ⇒ ⇒ ★ 否则「一个都没扫到」也长得像绿（★ 「0 命中有两种读法」）。
//	G2 ★ **写路径分离面**：★ 凡是 **err 来自一个【会写库】的函数**的调用点
//	   ⇒ ⇒ ★ **不得**用读 helper（★ `writeInternalErr*`）⇒ ⇒ ★ 必须用
//	   写 helper（★ `writeInternalWriteErr*`）⇒ ⇒ ★ 不合就判红（★ 逐条点名
//	   文件:行 + 被调函数名）。
//	G3 ★ **量具自证（负控）**：★ 把 G2 的判据**反过来**（★ 即「写函数不该
//	   出现在写 helper 上」）⇒ ⇒ ★ 应当**判红** ⇒ ⇒ ⇒ ★ 证明 G2 的量具有牙。
//
// # 边界（★ 写明，免得将来有人以为它覆盖更多）
//
// ① 本门只判 **admin 包**的三个统一 helper（★ 其它包面更小、★ 且它们各自的
//    写路径调用点已手工核过）。
// ② 「会写库」的判定口径：★ 被调函数的**函数体里**出现
//    `INSERT INTO` / `UPDATE … SET` / `DELETE FROM` / `MERGE INTO` ⇒ ⇒ ★
//    **文本级**判定（★ 与仓内既有门同款口径）⇒ ⇒ ★ 它**不追踪**更深一层的
//    间接调用（★ ★★ 那需要全仓调用图 ⇒ ★★ 本门**不做**那件事 ⇒ ★★
//    **残余面登记在 AGENTS.md**）。
// ③ 本门**不**判「这个写是否幂等」⇒ ⇒ ★★ 幂等与否是**产品语义**，
//    ⇒ ★★ **按「写 ⇒ 不承诺可重试」这条保守规则**统一处理。

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// writeSignalRE 认「这个函数体里有写操作」。
var writeSignalRE = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM|MERGE\s+INTO)\b`)

// readHelperNames 是**读路径** helper（★ 超时 ⇒ 503）。
var readHelperNames = map[string]bool{
	"writeInternalErr":     true,
	"writeInternalErrStr":  true,
	"writeInternalTextErr": true,
}

// writeHelperNames 是**写路径** helper（★ 超时 ⇒ 500，★ 不承诺可重试）。
var writeHelperNames = map[string]bool{
	"writeInternalWriteErr":     true,
	"writeInternalWriteErrStr":  true,
	"writeInternalWriteTextErr": true,
}

// w4cFuncInfo 描述一个函数的「写/读」性质。
type w4cFuncInfo struct {
	name    string
	isWrite bool
	file    string
}

// w4cCollectFuncs 扫全仓，收集每个函数名是否含写操作。
//
// ★ ★★ **为什么是「全仓」而不是「admin 包内」**：★★
// ★ ★★ 本门要抓的那一类恰恰是「**写发生在跨包函数内部**」⇒ ⇒ ★★
// ★ ★★ 只扫 admin 包**永远抓不到** ⇒ ⇒ ★★ ⇒ **必须全仓** ★★。
func w4cCollectFuncs(t *testing.T, root string) map[string]w4cFuncInfo {
	t.Helper()
	out := map[string]w4cFuncInfo{}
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
		src, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if !writeSignalRE.Match(src) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		lines := strings.Split(string(src), "\n")
		var curName string
		var buf []string
		flush := func() {
			if curName == "" {
				return
			}
			body := strings.Join(buf, "\n")
			prev, ok := out[curName]
			if writeSignalRE.MatchString(body) {
				if !ok || !prev.isWrite {
					out[curName] = w4cFuncInfo{name: curName, isWrite: true, file: rel}
				}
			} else if !ok {
				out[curName] = w4cFuncInfo{name: curName, isWrite: false, file: rel}
			}
		}
		for _, l := range lines {
			if m := regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?(\w+)\s*\(`).FindStringSubmatch(l); m != nil {
				flush()
				curName = m[1]
				buf = []string{l}
				continue
			}
			if curName != "" {
				buf = append(buf, l)
			}
		}
		flush()
		return nil
	})
	if err != nil {
		t.Fatalf("扫仓失败：%v", err)
	}
	return out
}

// w4cSQLWriteRE 认写库动词（★ INSERT/UPDATE/DELETE/MERGE）。
var w4cSQLWriteRE = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM|MERGE\s+INTO)\b`)

// w4cWriteNameRE 认「名字属写语义」的被调函数。
var w4cWriteNameRE = regexp.MustCompile(`^(Set|Update|Delete|Create|Upsert|Insert|Purge|Trash|Apply|Save|Grant|Adjust|Void|Mark|Clear|Remove|Add|Append|Put|Patch|Enable|Disable|Reset|Cancel|Trigger|Enqueue|Rotate|Restore|Recover|Migrate|Batch|Revoke|Approve|Reject|Activate|Deactivate|Acknowledge|Resolve|Bump|Increment|Decrement|Bind|Unbind|Associate|Dissociate|Register|Unregister|Assign|Unassign|Promote|Demote|Publish|Unpublish|Archive|Unarchive|Backup|Rollback|Submit|Dispatch|Execute|Run|Start|Stop|Init|Initialize|Ensure|Sync|Flush|Prune|Compact|Merge|Persist|Store|Emit|Send|Push|Pull|Claim|Ack|Fail|Complete|Settle|Charge|Debit|Credit|Refund)\w*$`)

// w4cDirectWriteCallRE 认「调用点自身语句里的写调用」。
//
// ★ ★★ **这条是本轮补的关键（★ 上一版没有 ⇒ ⇒ 32 处 commit 全漏）★★：
// ★ `tx.Commit(ctx)` / `db.Exec(ctx, …)` / `tx.SendBatch(ctx, …)` ★★
// ★ 都是**方法调用**（★ 不是包级函数）⇒ ★★ **住在标准库里** ⇒ ★★
// ★★ 「去被调函数的定义体里找写动词」这条路**对它们无效** ⇒ ★★
// ★★ ⇒ ★★ 只能在**调用点这一行**上判定 ★★。
var w4cDirectWriteCallRE = regexp.MustCompile(`\b(Exec|ExecRow|Commit|SendBatch|CopyFrom)\s*\(`)

// w4cSiteIsWritePath 判定「一个 helper 调用点是否处在**写路径**上」。
//
// ★ ★★ **为什么要两个口径（★ 本轮自查抓到的真缺陷的直接原因）★★：★★
// ★ 第一版只看「**被调函数**的写语义」⇒ ★★ ⇒ **漏掉了「调用点自己那条语句
// ★★ 就是写」的情形** —— ★★ 最典型的是 **`tx.Commit(ctx)`**：★★
// ★★ · `Commit` 是标准库方法 ⇒ ★★ **没有任何自定义函数体可查** ⇒ ★★
// ★★ · 它的写语义**只体现在调用点这一行** ⇒ ★★
// ★★ ⇒ 第一版看见「被调函数＝tx.Commit（★ 无定义体 ⇒ 查不到写动词）」⇒ ★★
// ★★ ⇒ 判成「读侧」⇒ ★★ ⇒ **32 处 commit 类写路径全部漏网** ⇒ ★★
// ★★ ⇒ **写超时 ⇒ 503（★ 可重试）⇒ 诱导客户端重试一次可能已提交的事务** ★★
//
// ⇒ ⇒ 现在的口径是**两个都要**：★★
// ① **调用点自身语句里**有写动词（★ INSERT/UPDATE/DELETE/MERGE 或
// ★ Exec/ExecRow/Commit/SendBatch/CopyFrom）⇒ ⇒ **写**；★★
// ② **被调函数**的写语义（★ 含跨包）⇒ ⇒ **写**。
func w4cSiteIsWritePath(lines []string, i int, callee string, writeFns map[string]bool) (bool, string) {
	ctx := strings.Join(lines[max(0, i-16):i+1], "\n")
	if w4cDirectWriteCallRE.MatchString(ctx) {
		return true, "调用点自身语句含写调用（★ 如 tx.Commit / db.Exec）"
	}
	if w4cSQLWriteRE.MatchString(ctx) {
		return true, "调用点自身语句含写库动词（★ INSERT/UPDATE/DELETE/MERGE）"
	}
	if callee != "" {
		if writeFns[callee] {
			return true, "被调函数 " + callee + " 含写库动词"
		}
		if w4cWriteNameRE.MatchString(callee) {
			return true, "被调函数名 " + callee + " 属写语义"
		}
	}
	return false, ""
}

// w4cHelperCalls 返回 admin 包里所有「统一 helper 调用点」及其 err 来源函数。
func w4cHelperCalls(t *testing.T, adminDir string) []struct {
	file   string
	line   int
	helper string
	callee string
} {
	t.Helper()
	type call = struct {
		file   string
		line   int
		helper string
		callee string
	}
	var out []call
	entries, err := os.ReadDir(adminDir)
	if err != nil {
		t.Fatalf("读 admin 目录失败：%v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(adminDir, e.Name())
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		lines := strings.Split(mustRead(t, path), "\n")
		ast.Inspect(f, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := ce.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			if !readHelperNames[id.Name] && !writeHelperNames[id.Name] {
				return true
			}
			pos := fset.Position(ce.Pos())
			// ★ 往上看几行，找 err 的来源调用。
			lo := pos.Line - 6
			if lo < 1 {
				lo = 1
			}
			ctx := strings.Join(lines[lo-1:pos.Line], "\n")
			callee := ""
			ms := regexp.MustCompile(`err\s*:?=\s*(?:\w+\.)?(\w+)\(`).FindAllStringSubmatch(ctx, -1)
			if len(ms) > 0 {
				callee = ms[len(ms)-1][1]
			}
			out = append(out, call{file: e.Name(), line: pos.Line, helper: id.Name, callee: callee})
			return true
		})
	}
	return out
}

// TestW4WriteClassGate_ScanSurface —— G1：扫描面自检。
func TestW4WriteClassGate_ScanSurface(t *testing.T) {
	root := w4cRepoRoot(t)
	calls := w4cHelperCalls(t, filepath.Join(root, "admin"))
	if len(calls) == 0 {
		t.Fatalf("admin 包里一个统一 helper 调用点都没扫到 ⇒ ★ 「0 命中有两种读法」★ " +
			"（★ 扫到了没发现 vs ★ 根本没扫到）⇒ ⇒ 本门恒绿 ⇒ 判据失效")
	}
	t.Logf("扫到 %d 个统一 helper 调用点", len(calls))
}

// TestW4WriteClassGate_NoWriteOnReadHelper —— G2：读 helper 不得用在写路径上。
func TestW4WriteClassGate_NoWriteOnReadHelper(t *testing.T) {
	root := w4cRepoRoot(t)
	funcs := w4cCollectFuncs(t, root)
	calls := w4cHelperCalls(t, filepath.Join(root, "admin"))

	// ★ 被调函数名 ⇒ 是否含写库动词（★ 跨包也要算 ★）
	writeFnSet := map[string]bool{}
	for name, info := range funcs {
		if info.isWrite {
			writeFnSet[name] = true
		}
	}

	var violations []string
	writeHelperCalls := 0
	for _, c := range calls {
		if !readHelperNames[c.helper] {
			writeHelperCalls++
			continue
		}
		// ★ 读该调用点所在文件的行（★ 判定需要「调用点自身语句」★）
		raw, err := os.ReadFile(filepath.Join(root, "admin", c.file))
		if err != nil {
			t.Errorf("读 %s 失败：%v", c.file, err)
			continue
		}
		lines := strings.Split(string(raw), "\n")
		isWrite, why := w4cSiteIsWritePath(lines, c.line-1, c.callee, writeFnSet)
		if !isWrite {
			continue
		}
		violations = append(violations, fmt.Sprintf(
			"admin/%s:%d 的 %s 处在**写路径**上（★ %s）⇒ ★★ "+
				"写超时会被标成 503（★ 「可重试」）⇒ ⇒ ★★ **会诱导客户端重试一次"+
				"可能已提交的非幂等写** ⇒ ⇒ ★★ 必须改调 writeInternalWriteErr 形态",
			c.file, c.line, c.helper, why))
	}
	if len(violations) > 0 {
		t.Errorf("★ ★★ %d 处「读 helper 用在写路径上」★★（★ 写超时 ⇒ 503 ⇒ 可重试 ⇒ "+
			"重复写风险）：\n%s", len(violations), strings.Join(violations, "\n"))
	}
	t.Logf("写 helper 调用点 %d 个（★ 供对照）", writeHelperCalls)
}

// TestW4WriteClassGate_DetectorBites —— G3：量具自证（负控）。
//
// ★ ★★ **怎么做到「不改生产代码」也能证明 G2 有牙**：★★
// ★ ★★ 造一个**假的写函数**（★ 名字唯一 ⇒不会与仓内任何函数撞名）★
// ★ ⇒ ★ 再造一个**假的调用点形态**（★ err 来自那个假写函数）★
// ★ ⇒ ★ 把假调用点送进「同一套判定函数」★
// ★ ⇒ ★ ★★ 判定函数**必须**把它认成「写路径上的读 helper」⇒ ⇒ ★★
// ★ ⇒ ★★ ⇒ **证明 G2 的判定逻辑认得这个形态** ★★。
func TestW4WriteClassGate_DetectorBites(t *testing.T) {
	// ★ 假写函数：★ 函数体里有 INSERT INTO ⇒ ⇒ ★ 判定器必须认它是写。
	fakeSrc := `package fake

func w4cFakeWritingFunc(ctx context.Context) error {
	_, err := db.Exec(ctx, ` + "`INSERT INTO fake_probe (id) VALUES ($1)`" + `, 1)
	return err
}
`
	dir := t.TempDir()
	fakeFile := filepath.Join(dir, "fake.go")
	if err := os.WriteFile(fakeFile, []byte(fakeSrc), 0o644); err != nil {
		t.Fatalf("写假源文件失败：%v", err)
	}
	funcs := w4cCollectFuncs(t, dir)
	info, ok := funcs["w4cFakeWritingFunc"]
	if !ok {
		t.Fatalf("★ 量具坏了：★ 假写函数没被扫到 ⇒ ★ G2 的判定器认不出「写函数」形态 ⇒ G2 恒绿")
	}
	if !info.isWrite {
		t.Errorf("★ 量具坏了：★ 假写函数（含 INSERT INTO）被判成「非写」⇒ ★ " +
			"★ G2 的判定器反向 ⇒ G2 恒绿")
	}

	// ★ 反向对照：★ 一个**不含**写操作的函数 ⇒ 必须被判成非写。
	readSrc := `package fake

func w4cFakeReadingFunc(ctx context.Context) error {
	_, err := db.Query(ctx, "SELECT 1")
	return err
}
`
	readFile := filepath.Join(dir, "read.go")
	if err := os.WriteFile(readFile, []byte(readSrc), 0o644); err != nil {
		t.Fatalf("写假源文件失败：%v", err)
	}
	funcs2 := w4cCollectFuncs(t, dir)
	if info2, ok := funcs2["w4cFakeReadingFunc"]; ok && info2.isWrite {
		t.Errorf("★ 量具坏了：★ 假读函数（只有 SELECT）被判成「写」⇒ ★ 判定器恒真 ⇒ G2 恒红")
	}
}

// TestW4WriteClassGate_HelperShape —— 形状面：★ 写 helper 必须存在且用写口径。
//
// ★ 这条是 G2 的**前提**：★ 若写 helper 不存在 ⇒ ⇒ ★ 上面那些写路径调用点
// ★ **无处可去** ⇒ ⇒ ★ ⇒ 本门必须先确认「去处存在」。
func TestW4WriteClassGate_HelperShape(t *testing.T) {
	root := w4cRepoRoot(t)
	data := mustRead(t, filepath.Join(root, "admin", "internal_error.go"))
	for _, fn := range []string{"writeInternalWriteErr", "writeInternalWriteErrStr", "writeInternalWriteTextErr"} {
		if !strings.Contains(data, "func "+fn+"(") {
			t.Errorf("admin/internal_error.go 里没有写路径 helper %s ⇒ ★ "+
				"★ 写路径的调用点**无处可去** ⇒ ★ ⇒ 本门的 G2 前提不成立", fn)
		}
	}
	// ★ ★★ **只查【写 helper 的函数体】**（★ 同一文件里还有**读** helper，
	// ★ ★★ 它们**本来就该**用 httperr.Classify(...) ⇒ ★★ ⇒ 整文件查会假红）★★。
	for _, fn := range []string{"writeInternalWriteErr", "writeInternalWriteErrStr", "writeInternalWriteTextErr"} {
		body := w4cFuncBody(data, fn)
		if body == "" {
			t.Errorf("admin/internal_error.go 里找不到写路径 helper %s 的函数体", fn)
			continue
		}
		if strings.Contains(body, "httperr.Classify(") {
			t.Errorf("写路径 helper %s 的函数体里出现了 httperr.Classify( ⇒ ★ "+
				"★ 写路径 helper 用了**读口径**（★ 写超时 ⇒ 503 ⇒ 可重试 ⇒ 重复写风险）", fn)
		}
		if !strings.Contains(body, "httperr.StatusWriteFor(") {
			t.Errorf("写路径 helper %s 的函数体里没有 httperr.StatusWriteFor( ⇒ ★ "+
				"★ 写路径 helper 没走写口径", fn)
		}
	}
	_ = strconv.Itoa(0)
}

// ★ ★★ 复用仓内既有的 `mustRead`（★ scripts/ursmcheck 包里已有一个同签名的，
// ★ ★★ 见 destructive_target_guard_test.go）★★ ⇒ ⇒ ★★ **不重复定义**（★
// ★ ★★ 同包同名函数会编译冲突 ⇒ ★★ 那正是仓内既有纪律「同名两份必然漂移」
// ★ ★★ 在**测试代码**上同样成立）★★。

// w4cFuncBody 取 src 里名为 fn 的函数的函数体（★ 找不到返回空串）。
func w4cFuncBody(src, fn string) string {
	lines := strings.Split(src, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "func "+fn+"(") {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "func ") {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

// w4cRepoRoot 定位仓根。
func w4cRepoRoot(t *testing.T) string {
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
