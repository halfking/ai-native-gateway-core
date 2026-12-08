package streaming

// 2026-12-08（12h 审计轮 P1-2）回归门：
//
//	**ModelFailoverState 的导出字段不得被直接读写** —— 必须走带锁 getter。
//
// ★★ 为什么这道门存在（★ 缺陷本体 ★★）：
//
//	internal/sessioncontext/model_failover.go 的 ModelFailoverState 用一把
//	`mu sync.RWMutex` 保护全部字段 ⇒ ★ 它的**读取**必须走带锁 getter
//	（★ 仓内既有纪律：GetCurrentModel / IsInFailoverState /
//	ShouldCheckRecovery / GetState 都是这一形态 ★）。
//	⇒ ★★ 而 2026-12-08 之前，domains/streaming/auto_model_failover.go 里
//	**直接读了导出字段**：
//
//		originalModel := failoverState.OriginalModel      ← 无锁读
//		"previous_model", failoverState.CurrentModel,     ← 无锁读
//		"check_count", failoverState.CheckCount,           ← 无锁读
//
//	⇒ ★★ 而这些字段**同时**被 RecordFailover / RecordRecovery /
//	 UpdateCheckTime / CheckAndUpdateRecoveryTime **持锁写** ⇒
//	⇒ ★★ **数据竞争**（★ -race 实测可复现 ★）。
//
// ★★ 为什么用 **AST** 而不是文本正则（★ 这一点是本门的成败关键 ★★）：
//
//	★ 本文件（★ auto_model_failover.go ★）的**注释里就写着**
//	  「此前直接读导出字段 `failoverState.OriginalModel`」★
//	⇒ ★★ **文本正则会把自己人判红** ⇒ ★★ ⇒ 必须用 AST：
//	  ★ **注释根本不在 AST 里** ⇒ ★★ 注释里的字段名天然不被计入 ★★。
//	（★ 本仓同族教训：★「注释里出现 helper 名」曾让文本门恒红 ★）
//
// ★★ 覆盖边界（★ 写进门里，不是只写在报告里 ★★）：
//
//	① 本门只扫 **domains/streaming/**（★ ModelFailoverState 的唯一消费包 ★）。
//	② 其它包若开始持有该状态，**必须**把本门的作用域一并扩过去 ⇒
//	   否则那些包的直读不会被本门看见。
//	③ 字段名清单是**手抄**的（★ 与 internal/sessioncontext/model_failover.go
//	   的结构体对应 ★）⇒ ★ 该结构体加字段时本门要一并更新（★ 漏更新 ⇒
//	   新字段的直读不被本门看见 ⇒ ★★ 这条边界要靠评审守住 ★）。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/sessioncontext"
)

// failoverStateFields 是 ModelFailoverState 的**导出字段全集**。
//
// ★ 与 internal/sessioncontext/model_failover.go 的结构体逐字对应 ★
// ★（★ 该结构体的字段全部导出、且全部由 mu 保护 ⇒ ★ 任一字段被直读
//
//	都是竞态 ⇒ ★ 清单必须完整 ★）。
var failoverStateFields = map[string]bool{
	"OriginalModel":  true,
	"CurrentModel":   true,
	"FailoverReason": true,
	"FailoverTime":   true,
	"LastCheckTime":  true,
	"CheckCount":     true,
	"IsFailedOver":   true,
}

// directFieldAccess 是一条「直读/直写 ModelFailoverState 导出字段」的站点。
type directFieldAccess struct {
	file  string
	line  int
	field string
}

// findDirectFailoverFieldAccess 扫一个 .go 文件，返回直访导出字段的站点。
//
// ★ 只看 **AST**：★ 注释不在 AST 里 ⇒ ★ 注释里提到字段名**不判红** ★。
func findDirectFailoverFieldAccess(path string) ([]directFieldAccess, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []directFieldAccess
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if !failoverStateFields[sel.Sel.Name] {
			return true
		}
		out = append(out, directFieldAccess{
			file:  filepath.Base(path),
			line:  fset.Position(sel.Pos()).Line,
			field: sel.Sel.Name,
		})
		return true
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		return out[i].line < out[j].line
	})
	return out, nil
}

// TestNoDirectFailoverStateFieldAccess —— 门本体。
func TestNoDirectFailoverStateFieldAccess(t *testing.T) {
	dir := "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败：%v", err)
	}
	var scanned int
	var findings []directFieldAccess
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		scanned++
		hits, herr := findDirectFailoverFieldAccess(filepath.Join(dir, e.Name()))
		if herr != nil {
			// 解析不过的文件不是本门的问题（编译器会报）。
			continue
		}
		findings = append(findings, hits...)
	}
	if scanned == 0 {
		t.Fatalf("扫到 0 个 .go 文件 ⇒ 扫描面不对（★ 这是门坏了、★ 不是判据绿 ★）")
	}
	for _, f := range findings {
		t.Errorf("%s:%d: 直接访问 ModelFailoverState 的导出字段「%s」⇒ ★ 无锁读一个由 mu 保护的字段 ⇒ 数据竞争 ★"+
			"（★ 请改走该类型的带锁 getter：GetOriginalModel / GetCurrentModel / GetCheckCount / IsInFailoverState / GetState ★）",
			f.file, f.line, f.field)
	}
}

// TestDirectFailoverFieldAccessDetector_MutationProof —— 对**真实文件**做变异证明。
//
// ★ 为什么不是「写个假夹具」：★ 真实文件才是判据面对的对象 ★
//
//	⇒ ★ 把一个**直读**注入真实文件的副本 ⇒ ★ 门必须抓到它 ⇒
//	★★ ⇒★ 证明「门在真实文件上确实有牙」，而不是「门在夹具上有牙」★★。
//
// ★ 同时它证明「注释里的字段名不判红」：★ 真实文件里那段注释就写着
//
//	`failoverState.OriginalModel` ⇒ ★ 而门对真实文件报 0 条 ⇒
//	★★ ⇒★ 注释确实没被算进去 ★★。
func TestDirectFailoverFieldAccessDetector_MutationProof(t *testing.T) {
	const target = "auto_model_failover.go"
	orig, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", target, err)
	}

	// ① 真实文件 ⇒ 必须 0 条（★ 注释里的字段名不判红 ★）。
	base, err := findDirectFailoverFieldAccess(target)
	if err != nil {
		t.Fatalf("解析真实文件失败：%v", err)
	}
	if len(base) != 0 {
		t.Fatalf("真实文件命中 %d 条：%+v", len(base), base)
	}

	// ② 注入一处直读 ⇒ 必须被抓到。
	mutated := string(orig) + "\nfunc _mutationProbeForGuard(s *sessioncontext.ModelFailoverState) string {\n\treturn s.OriginalModel\n}\n"
	tmp := filepath.Join(t.TempDir(), target)
	if err := os.WriteFile(tmp, []byte(mutated), 0o600); err != nil {
		t.Fatalf("写变异副本失败：%v", err)
	}
	hits, err := findDirectFailoverFieldAccess(tmp)
	if err != nil {
		t.Fatalf("解析变异副本失败：%v", err)
	}
	if len(hits) != 1 || hits[0].field != "OriginalModel" {
		t.Fatalf("变异副本命中 %d 条（%+v），want 1 条 OriginalModel ⇒ ★ 门在真实文件上没有牙 ★",
			len(hits), hits)
	}

	// ③ 注入一处**走 getter** 的写法 ⇒ 必须**不被**抓到（★ 别把门做成恒红 ★）。
	clean := string(orig) + "\nfunc _mutationProbeForGuard(s *sessioncontext.ModelFailoverState) string {\n\treturn s.GetOriginalModel()\n}\n"
	tmp2 := filepath.Join(t.TempDir(), target)
	if err := os.WriteFile(tmp2, []byte(clean), 0o600); err != nil {
		t.Fatalf("写对照副本失败：%v", err)
	}
	hits2, err := findDirectFailoverFieldAccess(tmp2)
	if err != nil {
		t.Fatalf("解析对照副本失败：%v", err)
	}
	if len(hits2) != 0 {
		t.Fatalf("走 getter 的写法被误报 %d 条：%+v", len(hits2), hits2)
	}
}

// TestModelFailoverStateGettersAreRaceFree —— 并发读写下的**取值器**自证。
//
// ★ 本仓 CI 的 race 通道是 `make test-race-core`（★ CORE_GO_PACKAGES 含
//
//	./domains/streaming/... ★）⇒ ★ 本文件在该通道下会被 -race 跑 ⇒
//	★ 这里的并发读写若有竞态 ⇒ **CI 会红** ★
//	⇒ ★★ 门 + race 通道 = 两层 ★★。
//
// ★ 为什么并发的是**取值器**而不是 EvaluateFailover：
//
//	★ EvaluateFailover 依赖 autoroute.Index 与 ModelAlternativesFinder
//	（★ 构造需要真索引 ★）⇒ ★ 用它做并发夹具会把「索引装配」混进来
//	⇒ ★ 而本门要证明的是**状态对象**的读写契约 ⇒ ★ 直接压状态对象更纯 ★。
func TestModelFailoverStateGettersAreRaceFree(t *testing.T) {
	s := sessioncontext.NewModelFailoverState()
	s.RecordFailover("orig-a", "alt-a", "reason-a")

	const workers = 8
	const rounds = 200

	var wg sync.WaitGroup
	// 写侧：持锁写（★ 这是 ModelFailoverState 自己的 API ★）。
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			s.RecordFailover("orig-a", "alt-a", "reason-a")
			s.UpdateCheckTime()
			s.RecordRecovery()
		}
	}()

	// 读侧：必须**全部**走带锁 getter。
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				_ = s.GetOriginalModel()
				_ = s.GetCurrentModel()
				_ = s.GetCheckCount()
				_ = s.IsInFailoverState()
				_ = s.GetState()
			}
		}()
	}
	// ★ 必须等读侧全部结束（★ 不等 ⇒ 测试结束时它们可能还在跑 ⇒
	//   ★ race 检测器可能看不到全部事件 ⇒ ★ 门就成了「有时能抓到」 ★）。
	wg.Wait()
}
