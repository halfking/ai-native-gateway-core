package navcountguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。
//
// navcount_guard_test.go —— 「三份对外设计稿的菜单口径」**Go 侧载体门**（★ L250 轮 ★）
//
// ★★ **这道门补的是哪个洞（★ 事实与归因分开 ★）★★
//
//	★ 活门是 `web/src/config/navCounts.test.ts`（★ vitest 侧 ★）—— 它守
//	  「三份对外设计稿里的菜单口径数字 == 锁定值」。
//	★ 而本仓的 codeup 载体（★ `.workflow/main-verify.yml` ★、**唯一在跑的载体** ★）
//	  **没有 node**（★ 该文件第 250–251 行明写 ★）
//	★ ⇒ ⇒ **活门在载体上零覆盖** ★
//	★ ⇒ ⇒ 而这三份稿是**对外可传播的产物** ⇒ ⇒ 数字漂了、★ 载体不会拦 ★
//	★ ⇒ ⇒ 本门就是那道「**载体上也能跑的**」判据 ★
//
// ★★ **为什么本门【不重写规则】、★ 而是读同一份 JSON（★ L249 轮铺的地基 ★）★★
//
//	★ 判据的常量 + 规则表 + 文档清单都在 `web/src/config/navCounts.lock.json` ★
//	★ ⇒ ⇒ TS 活门 / 伴随脚本 / 本门**三处共用一份判据** ★
//	★ ⇒ ⇒ 想让载体侧与活门口径分叉、★ 已经**无处可分叉** ★
//
// ★★ **门必须自己有牙齿（★ 沿「永远绿、且什么都不做」＝最坏的门 ★）★★：
//
//	★ 本文件用**合成夹具**逐条证明判据会红：
//	  ① 文档数字漂了 ⇒ 红（★ 且错因指向那条规则 ★）；
//	  ② 真源读不到 ⇒ 红（★ fail-closed、★ 绝不拿默认值硬跑 ★）；
//	  ③ 文档读不到 ⇒ 红（★ 同上 ★）。
//	★ 另有一道包内负控（★ `selfcheck_test.go` ★）证明「跨口径对拍自证」有牙齿 ★。

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/navcountguard"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestNavCountGateGreen —— 主判据：★ 三份稿的口径数字 == 锁定值 ★。
//
// ★ 这是本门在载体上真正会跑的那条断言：★ 绿 ⇒ 三份对外设计稿的数字没漂 ★。
func TestNavCountGateGreen(t *testing.T) {
	root := repoRoot(t)
	lock, err := navcountguard.LoadLock(root)
	if err != nil {
		t.Fatalf("★ 读不到口径真源 ⇒ ★ **fail-closed**（★ 绝不拿默认值硬跑 ★）⇒ %v", err)
	}
	t.Logf("★ 口径真源：条目 %d ／ 落地路径 %d ／ 折叠 %d ／ 规则 %d 条 ／ 文档 %d 份",
		lock.Items, lock.Paths, lock.Folded, len(lock.CountRules), len(lock.Docs))

	findings, errs := navcountguard.Judge(lock, filepath.Join(root, filepath.FromSlash(navcountguard.DocDirRelativePath)))
	for _, e := range errs {
		t.Errorf("★ 取数失败 / 对拍自证失败 ⇒ ⇒ **本门红** ⇒ %v", e)
	}
	for _, f := range findings {
		t.Errorf("★ 文档口径漂了 ⇒ ⇒ **本门红** ⇒ %s", f)
		t.Logf("    上下文：%s", f.Context)
	}
	if len(findings) == 0 && len(errs) == 0 {
		t.Logf("★ 三份稿的 %d 条口径规则全部命中锁定值", len(lock.CountRules))
	}
}

// TestNavCountGateRejectsDriftedDoc —— 负控①：★ 文档数字漂了 ⇒ 必须红 ★。
func TestNavCountGateRejectsDriftedDoc(t *testing.T) {
	dir := t.TempDir()
	// 合成稿：把「71 个导航入口」写成 70 ⇒ 应当被判为漂移。
	html := `<html><body><p>专家面 70 个导航入口 / 70 个落地路径 / 57 条收进「高级」折叠组</p></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "d.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := &navcountguard.Lock{
		Items: 71,
		Docs:  []navcountguard.Doc{{File: "d.html", Label: "合成稿"}},
		CountRules: []navcountguard.Rule{{
			Label:   "专家面条目数",
			Pattern: `(\d+)\s*个(?:导航入口|专家面入口|入口)`,
			Key:     "items",
		}},
		Decomposition: navcountguard.Decomposition{Pattern: `(\d+)\s*组\s*(\d+)\s*项`},
	}
	findings, errs := navcountguard.Judge(lock, dir)
	if len(errs) != 0 {
		t.Fatalf("★ 负控失败：合成稿不该有取数失败 ⇒ %v", errs)
	}
	if len(findings) == 0 {
		t.Fatalf("★ 负控失败：把 71 写成 70 ⇒ 门必须红 ⇒ 实际 0 处 finding")
	}
	f := findings[0]
	if f.Expected != 71 || f.Actual != 70 {
		t.Errorf("★ 负控失败：错因不对（期望 71 / 实得 70）⇒ %+v", f)
	}
	t.Logf("★ 负控①命中：%s ／ 上下文：%s", f, f.Context)
}

// TestNavCountGateFailsClosedOnMissingLock —— 负控②：★ 真源读不到 ⇒ 必须红（★ 不许拿默认值硬跑 ★）。
func TestNavCountGateFailsClosedOnMissingLock(t *testing.T) {
	_, err := navcountguard.LoadLock(t.TempDir())
	if err == nil {
		t.Fatalf("★ 负控失败：真源不在那儿 ⇒ 读不到 ⇒ 必须返回错误（★ fail-closed ★）")
	}
	if !strings.Contains(err.Error(), "读不到口径真源") {
		t.Errorf("★ 负控失败：报错应写明「读不到口径真源」⇒ %v", err)
	}
	t.Logf("★ 负控②命中：%v", err)
}

// navcountDumpFile 是【跨语言对拍】的输出路径（★ 用命令行 flag、★ 不用 env ★）。
//
// ★★ **为什么不用 env（★ 本轮实测撞到的一条纪律 ★）★★
//
//	★ 仓内有一道 env 登记门（★ `scripts/ursmcheck/pg_test_env_registry.tsv` ★）
//	  ⇒ ★ 它要求「测试文件里读到的每个 env」都要被登记、★ 还要说清它属于哪一类 ★
//	  （★ 整体 DSN／专用 DSN／隔离／危险／拼装 ★）★
//	★ 而本文件读的那个 env **压根不是 DSN**（★ 它是一个 dump 文件的路径 ★）
//	  ⇒ ★ 要么去登记册里给它编一个类（★ 骗人 ★）、★ 要么【换个形态】 ★
//	★ ⇒ ⇒ 【换形态】：★ 改成 `go test -navcount-dump=<路径>` 的**命令行 flag** ★
//	  ⇒ ★ ⇒ **一个 env 都不读** ⇒ ⇒ ⇒ 连登记都不需要 ⇒ ⇒ ⇒ 少一个 env、★ 少一道登记 ★
//	  （★ 而 Go 的 testing 包允许在测试里注册自定义 flag ★）
var navcountDumpFile = flag.String("navcount-dump", "",
	"★ 把命中集 dump 写到该文件（★ 供 scripts/checks/navcount-crosslang-compare.sh 对拍 ★）")

// TestNavCountCrossLangDump —— 维护期工具：★ 把 Go 侧的命中集写到文件 ★
//
// ★ 它**不是门**（★ 给了 `-navcount-dump` 才跑 ★）★ —— 它的用途是给
// ★ `scripts/checks/navcount-crosslang-compare.sh` 提供**对拍的另一半** ★
// ★ ⇒ ★ 办法：`bash scripts/checks/navcount-crosslang-compare.sh` ★
func TestNavCountCrossLangDump(t *testing.T) {
	out := *navcountDumpFile
	if out == "" {
		t.Skip("未给 -navcount-dump ⇒ 跳过（★ 这是维护期工具、★ 不是门 ★）")
	}
	root := repoRoot(t)
	lock, err := navcountguard.LoadLock(root)
	if err != nil {
		t.Fatalf("★ 读不到口径真源 ⇒ %v", err)
	}
	d, err := navcountguard.DumpHits(lock, filepath.Join(root, filepath.FromSlash(navcountguard.DocDirRelativePath)))
	if err != nil {
		t.Fatalf("★ 产出命中集失败 ⇒ %v", err)
	}
	if err := navcountguard.WriteHitsDump(out, d); err != nil {
		t.Fatalf("★ 写 dump 失败 ⇒ %v", err)
	}
	t.Logf("★ 已写出 %s（%d 份稿）", out, len(d.Docs))
}

// TestNavCountGateFailsClosedOnMissingDoc —— 负控③：★ 文档读不到 ⇒ 必须红 ★。
func TestNavCountGateFailsClosedOnMissingDoc(t *testing.T) {
	lock := &navcountguard.Lock{
		Items: 71,
		Docs:  []navcountguard.Doc{{File: "不存在.html", Label: "合成稿"}},
		CountRules: []navcountguard.Rule{{
			Label:   "专家面条目数",
			Pattern: `(\d+)\s*个(?:导航入口|专家面入口|入口)`,
			Key:     "items",
		}},
		Decomposition: navcountguard.Decomposition{Pattern: `(\d+)\s*组\s*(\d+)\s*项`},
	}
	findings, errs := navcountguard.Judge(lock, t.TempDir())
	if len(errs) == 0 {
		t.Fatalf("★ 负控失败：文档不存在 ⇒ 必须报错（★ fail-closed ★）⇒ findings=%v", findings)
	}
	t.Logf("★ 负控③命中：%v", errs[0])
}
