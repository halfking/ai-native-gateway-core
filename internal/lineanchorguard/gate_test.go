package lineanchorguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的 GUARD_PACKAGES
// ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**（★ 本仓唯一在跑的载体）★

// gate_test.go —— ★★ 「复合锚」行号锚门（★ 2026-11-30 双周审计轮立项）
//
// ★★ **这道门替代的是旧门（`web-mobile/src/api/goLineRef.spec.ts`）的「逐行登记」口径** ★★
//
//	★ 旧口径：★ 判据是「**token 必须落在被引行区间内**」⇒ ★ ⇒ 每次上游合并推大 Go 文件，
//	  那批引用**整体漂移** ⇒ ★ ⇒ 只能人工逐条订正并重新登记（★ 旧账本一度 **56 条**）。
//	★★ **本口径**：★ **主锚 ＝ （Go 文件，符号）**；★ **行号降级为提示**；
//	  ★ 符号在被引文件里 ⇒ 引用有效（★ 行号漂了不算错）；★ 符号不在 ⇒ **真错** ⇒ 红。
//	★★ ⇒ 合并推大 Go 文件**不再产生红灯** ⇒ ★★ 人工逐行订正的债**从根上消失** ★★
//
// ★★ **为什么这道门必须是 Go 侧的（★ 而不是只改 TS 侧）★★：
//	★ 本仓远端是 **codeup** ⇒ ★ **唯一在跑的载体**是 `.workflow/main-verify.yml`
//	  ⇒ ★ 该载体里**没有 node** ⇒ ★ ⇒ **TS 侧的 vitest 门在 CI 上一次都没跑过**
//	  ⇒ ⇒ 「门是绿的」在 CI 上是**空转**（★ 同 L202 轮那条纪律：★ 读数必须来自在跑的载体）。
//	★ ⇒ 本包登记进 `GUARD_PACKAGES`（★ 快门族）⇒ ★ ⇒ **每次 push 都真跑它**。
//
// ★★ **诚实边界 ★★：
//	★ ① 只扫 `web-mobile/src/**`（★ 注释载体）⇒ AGENTS.md / LESSONS.md / docs/ 不在视野内。
//	★ ② 判「符号还在不在」⇒ ★ 判不了「符号还在但语义已变」。
//	★ ③ 「同行无 Go 符号」的引用**不判** ⇒ ★★ **不判 ≠ 对**（★ 分母写在读数里）。
import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}

func load(t *testing.T) ([]lineanchorguard.Finding, []lineanchorguard.LedgerEntry) {
	t.Helper()
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	ledger, err := lineanchorguard.LoadLedger(root)
	if err != nil {
		t.Fatalf("LoadLedger: %v", err)
	}
	return findings, ledger
}

func bucketCounts(findings []lineanchorguard.Finding) map[lineanchorguard.Bucket]int {
	m := map[lineanchorguard.Bucket]int{}
	for _, f := range findings {
		m[f.Bucket]++
	}
	return m
}

// ── ① 读数：分母必须写在这里（★ 不许只报「红了几条」）────────────────────────

func TestGate01Readings(t *testing.T) {
	findings, _ := load(t)
	c := bucketCounts(findings)
	t.Logf("[①-1] 引用总数 %d", len(findings))
	for _, b := range []lineanchorguard.Bucket{
		lineanchorguard.BucketExact,
		lineanchorguard.BucketLineDrift,
		lineanchorguard.BucketDrift,
		lineanchorguard.BucketNoAnchor,
		lineanchorguard.BucketAnchorlessVoid,
		lineanchorguard.BucketPathUnresolved,
		lineanchorguard.BucketRangeInvalid,
	} {
		t.Logf("[①-1]   %s: %d", b, c[b])
	}
	judged := c[lineanchorguard.BucketExact] + c[lineanchorguard.BucketLineDrift]
	t.Logf("[①-1] 可判定（精确+行号漂移）= %d", judged)
	t.Logf("[①-1] ★ 不判 = %d（★ 无复合锚 %d ＋ 区间已失效 %d ＋ 路径不可解析 %d）",
		c[lineanchorguard.BucketNoAnchor]+c[lineanchorguard.BucketAnchorlessVoid]+
			c[lineanchorguard.BucketPathUnresolved],
		c[lineanchorguard.BucketNoAnchor], c[lineanchorguard.BucketAnchorlessVoid],
		c[lineanchorguard.BucketPathUnresolved])
	if len(findings) < 1200 {
		t.Fatalf("扫描面只有 %d 条引用 ⇒ 扫描器可能被改窄了", len(findings))
	}
	if judged < 500 {
		t.Fatalf("可判定只有 %d 条 ⇒ 判据分辨率塌了", judged)
	}
	// ★★ **棘轮：★ 不判面不得回升（★ 本轮把「不判」劈成两半后的基线 ★★）★★
	//
	//	★ 纪律来源（★ L206/L207 轮 ★）：★ 「**不判 ≠ 对**」★ ⇒ ★ 若不判面悄悄变大，
	//	  ★ 门就**假装自己还覆盖着**（★ 而实际覆盖在缩 ★）⇒ ★ ⇒ 必须有棘轮 ★
	//	★ 为什么锁「**不判总数**」而不是「新桶条数」（★ 前者稳 ★）：
	//	  ★ 新桶的条数**会被上游合并推动**（★ 位移会改它 ★）⇒ ★ 锁它会误伤上游合并 ★
	//	  ★ ⇒ ★ 只锁**总量**（★ 口径稳 ★）★。
	const maxUnjudged = 1382
	unjudged := c[lineanchorguard.BucketNoAnchor] + c[lineanchorguard.BucketAnchorlessVoid] +
		c[lineanchorguard.BucketPathUnresolved]
	if unjudged > maxUnjudged {
		t.Fatalf("★ 不判面 %d 条 > 基线 %d 条 ⇒ 覆盖在缩（★ 不判 ≠ 对 ★）",
			unjudged, maxUnjudged)
	}
}

// ── ② 棘轮：真错必须全部已登记（★ 不许悄悄新增）────────────────────────────

func TestGate02DriftMustBeRegistered(t *testing.T) {
	findings, ledger := load(t)
	registered := map[string]bool{}
	for _, e := range ledger {
		registered[e.Key] = true
	}
	var unknown []string
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketDrift {
			continue
		}
		if !registered[f.Ref.Key()] {
			unknown = append(unknown, fmtFinding(f))
		}
	}
	if len(unknown) > 0 {
		t.Fatalf("这些引用判为真错但没登记 ⇒ 债又欠下了（订正，或在 %s 里显式登记）：\n%s",
			lineanchorguard.LedgerRelPath, strings.Join(unknown, "\n"))
	}
}

// ── ③ 棘轮反向：登记项必须仍然是真错（★ 修好了就要删登记）──────────────────

func TestGate03RegisteredMustStillBeDrift(t *testing.T) {
	findings, ledger := load(t)
	drifted := map[string]bool{}
	for _, f := range findings {
		if f.Bucket == lineanchorguard.BucketDrift {
			drifted[f.Ref.Key()] = true
		}
	}
	var stale []string
	for _, e := range ledger {
		if !drifted[e.Key] {
			stale = append(stale, e.Key)
		}
	}
	if len(stale) > 0 {
		t.Fatalf("这些登记项已经不判为真错了 ⇒ 把它们从账本里删掉，别让名单变成免死金牌：\n%s",
			strings.Join(stale, "\n"))
	}
}

// ── ④ 账本自洽 ──────────────────────────────────────────────────────────────

func TestGate04LedgerSanity(t *testing.T) {
	_, ledger := load(t)
	seen := map[string]bool{}
	for _, e := range ledger {
		if seen[e.Key] {
			t.Fatalf("账本里有重名项：%s", e.Key)
		}
		seen[e.Key] = true
		if e.Note == "" {
			t.Fatalf("账本项缺说明（★ 登记必须写清「为什么它不是债」）：%s", e.Key)
		}
	}
}

// ── ⑤ 量具自证（★ 负控：★ 摘掉判据就得红）───────────────────────────────

func TestGate05MeterHasTeeth(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}

	// ★ 预热「Go 符号全集」：★ 两份文件都登记进来
	// ★（★ 否则 `queryInt` 因「不在被引文件里」而被符号过滤器剔掉 ⇒ ★ 判据变成恒绿）。
	repo.MarkSymbols("admin/handler.go")
	repo.MarkSymbols("admin/logs.go")

	// ★ 负控 ①：**符号存在但路径写错** ⇒ 必须判真错。
	// ★ `handleModelIntegrity` 是 `admin/handler.go` 里的真实 Go 符号；★ 把它挂到
	// ★ `admin/logs.go`（同仓、真实存在、但**没有**这个符号）⇒ ⇒ 必须判漂移。
	// ★ ⚠ 选材有讲究（★ 本轮实测撞过）：★ 早先选的 `queryInt` 在 `admin/logs.go` 里
	// ★ **也有 8 处** ⇒ ★ ⇒ 负控**前提不成立** ⇒ ★ ⇒ 判据被误判成「没牙」。
	bad := lineanchorguard.Ref{
		File:   "api/__synthetic__.ts",
		Line:   1,
		Raw:    "admin/logs.go:1",
		GoFile: "admin/logs.go",
		From:   1,
		To:     1,
		Tokens: []lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "handleModelIntegrity"}},
	}
	f := repo.Judge(bad)
	if f.Bucket != lineanchorguard.BucketDrift {
		t.Fatalf("负控 ①：路径写错 + 符号在别处 ⇒ 期望判「漂移」，实得 %q（★ 判据没牙）", f.Bucket)
	}
	// ★ 弱判据（★ 「文件存在即通过」）会放过它 ⇒ ★★ 说明这道判据不是白写的。
	if _, err := os.Stat(filepath.Join(root, "admin", "logs.go")); err != nil {
		t.Fatalf("负控 ① 的前提不成立：admin/logs.go 不存在")
	}

	// ★ 负控 ②：**符号就在被引文件里** ⇒ 绝不能判漂移（★ 假红比没门更坏）。
	good := lineanchorguard.Ref{
		File:   "api/__synthetic__.ts",
		Line:   1,
		Raw:    "admin/handler.go:1",
		GoFile: "admin/handler.go",
		From:   1,
		To:     1,
		Tokens: []lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "handleModelIntegrity"}},
	}
	g := repo.Judge(good)
	if g.Bucket == lineanchorguard.BucketDrift {
		t.Fatalf("负控 ②：符号在被引文件里却被判漂移 ⇒ 假红（★ 依据：%s）", g.Reason)
	}

	// ★ 负控 ③：**锚点不是 Go 符号**（★ 前端概念）⇒ 必须落进「无复合锚」（★ 不判）
	// ★ ⇒ ★ 这一条证明「Go 符号过滤」是**承重**的：★ 摘掉它，`requiresRole` 这类
	// ★ 前端概念会被当成锚点 ⇒ ★ ⇒ 正确引用被误判成漂移 ⇒ ★ ⇒ 假红。
	concept := lineanchorguard.Ref{
		File:   "api/__synthetic__.ts",
		Line:   1,
		Raw:    "admin/handler.go:1",
		GoFile: "admin/handler.go",
		From:   1,
		To:     1,
		Tokens: []lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "requiresRoleXyzNotAGoSymbol"}},
	}
	c := repo.Judge(concept)
	if c.Bucket != lineanchorguard.BucketNoAnchor {
		t.Fatalf("负控 ③：非 Go 符号的锚点 ⇒ 期望落进「无复合锚」，实得 %q", c.Bucket)
	}
}

// ── ⑥ 新桶负控：「区间已失效」判据必须有牙（★ 摘掉判据就得红）─────────────

// TestGate07AnchorlessVoidHasTeeth 证明新桶 `无锚·区间已失效` **不是恒空**。
//
// ★ 负控设计（★ 与 L206 轮的负控同形 ★）：
//   · 合成一条**无符号锚**、且被引区间**确实只有注释**的引用
//     ⇒ ★ 必须落进 `无锚·区间已失效`（★ 而不是混进「无复合锚」★）
//   · 再合成一条**无符号锚**、但被引区间**有活代码**的引用
//     ⇒ ★ 必须落进 `无复合锚`（★ 两个桶必须**分得开** ★）
func TestGate07AnchorlessVoidHasTeeth(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}

	// ★ 先找一个「整文件都是注释」的 Go 文件（★ 用来造死区间 ★）。
	// ★ 造法更稳：★ 直接用 admin/handler.go 的**第 1 行**（★ 通常是包注释 ★）。
	fc := repo.FileLinesForTest("admin/handler.go")
	if len(fc) == 0 {
		t.Skip("admin/handler.go 读不到 ⇒ 跳过")
	}
	// ★ 找第一行「没有活代码」的行。
	dead := -1
	for i := 1; i <= len(fc); i++ {
		if !repo.LiveCodeForTest("admin/handler.go", i) {
			dead = i
			break
		}
	}
	if dead < 0 {
		t.Skip("admin/handler.go 每行都有活代码 ⇒ 跳过")
	}

	// ★ 负控 ①：无锚 ＋ 死区间 ⇒ 必须落进 `无锚·区间已失效`。
	deadRef := lineanchorguard.Ref{
		File:   "api/__synthetic__.ts",
		Line:   1,
		Raw:    "admin/handler.go:1",
		GoFile: "admin/handler.go",
		From:   dead,
		To:     dead,
		Tokens: []lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "requiresRoleXyzNotAGoSymbol"}},
	}
	d := repo.Judge(deadRef)
	if d.Bucket != lineanchorguard.BucketAnchorlessVoid {
		t.Fatalf("负控 ①：无锚＋死区间 ⇒ 期望落进「无锚·区间已失效」，实得 %q（★ 判据没牙）", d.Bucket)
	}

	// ★ 负控 ②：无锚 ＋ 活区间 ⇒ 必须落进「无复合锚」（★ 两个桶要分得开 ★）。
	live := -1
	for i := 1; i <= len(fc); i++ {
		if repo.LiveCodeForTest("admin/handler.go", i) {
			live = i
			break
		}
	}
	if live < 0 {
		t.Skip("admin/handler.go 没有活代码行 ⇒ 跳过")
	}
	liveRef := lineanchorguard.Ref{
		File:   "api/__synthetic__.ts",
		Line:   1,
		Raw:    "admin/handler.go:1",
		GoFile: "admin/handler.go",
		From:   live,
		To:     live,
		Tokens: []lineanchorguard.Token{{Kind: lineanchorguard.TokenIdent, Value: "requiresRoleXyzNotAGoSymbol"}},
	}
	l := repo.Judge(liveRef)
	if l.Bucket != lineanchorguard.BucketNoAnchor {
		t.Fatalf("负控 ②：无锚＋活区间 ⇒ 期望落进「无复合锚」，实得 %q", l.Bucket)
	}
}

// ── ⑥ 负控自证（★ 合成引用必须被抓到，★ 否则「红了几条」可能只是「没扫到」）──

func TestGate06SyntheticRefIsCaught(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	// ★ 合成一条**必然错**的引用：★ 真实文件 ＋ 真实存在但**不在该文件里**的 Go 符号。
	// ★ 预热「Go 符号全集」（★ 符号本体在 `admin/handler.go`，★ 不预热就会被符号过滤器剔掉
	// ★ ⇒ ★ 判据落进「无复合锚」⇒ ★ ⇒ 负控会**误判量具没牙**）。
	repo.MarkSymbols("admin/handler.go")
	repo.MarkSymbols("admin/logs.go")
	refs := lineanchorguard.ScanRefs("// 见 admin/logs.go:1 的 `handleModelIntegrity`\n", "api/__synthetic__.ts")
	if len(refs) != 1 {
		t.Fatalf("扫描器没抓到合成引用（%d 条）⇒ 它对真实引用同样会漏", len(refs))
	}
	f := repo.Judge(refs[0])
	if f.Bucket != lineanchorguard.BucketDrift {
		t.Fatalf("抓到引用却判成 %q ⇒ 判据抓不住真错", f.Bucket)
	}
}

func fmtFinding(f lineanchorguard.Finding) string {
	return f.Ref.Key() + "  ⇒ " + f.Target + "  (" + f.Reason + ")"
}
