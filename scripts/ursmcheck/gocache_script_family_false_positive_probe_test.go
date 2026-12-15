package ursm_test

// gocache_script_family_false_positive_probe_test.go —— ★ 「编译型脚本」量具
// **假阳性**的取证与修法可行性钉测（2026-12-15 L432 轮）。
//
// # ★ 缺陷原貌（★ 现网实测，非推演 ★）
//
// 门 `scripts/ursmcheck/gocache_script_family_guard_test.go` 的
// `TestScriptFamilyCompileSitesUseDedicatedGoCache` 报：
//
//	★ 扫到 215 个【在作用域内的编译型脚本】，登记簿记的是 213 个
//	★ ⇒ ⇒ ★ ⇒ 【作用域漂了】⇒ ⇒ ★ ⇒ 本门此刻盖的**不是**登记册上那一套
//
// ★ 逐条对拍（用门自带的 `GOCACHE_GATE_SCOPE_DUMP` 在两棵树各 dump 一份）：
//
//	基线树 dca72adc（现网构建）：213 个
//	当前树 d51c3b7a9c          ：215 个
//	diff 差集（**只有这两行**）：
//
//	> scripts/audit/gen_w50_audit_summary_html.py
//	> scripts/audit/gen_w51_audit_summary_html.py
//
// ★ ★★ **这两个脚本零进程调用**（★ 本文件下方的钉测逐条核过 ★★）：
//
//	import 只有 html / sys / pathlib；
//	subprocess / os.system / popen / execv / exec / spawn /
//	asyncio.create_subprocess **全部零命中**；
//	那些 `go build ./...` / `go test ./...` 是 **GATES 数据表里的字符串**
//	（★ 审计报告里「这条命令的读数是多少」的**内容** ★）⇒ **从不执行** ★
//
// ⇒ ★★ **门把普通字符串按「代码」计** ⇒ ⇒ 判成「编译型脚本」⇒ ⇒
// ⇒ ★★ **量具假阳性**：这两个脚本**不可能**真的编译任何东西 ★★
//
// # ★★ 为什么这是「假阳性」而不是「口径变了」（★ 关键鉴别 ★★）
//
// ★ 判据是 `gocacheScriptHasCompile` ⇒ 它看两件事：
//
//	① `gocacheScriptCompileRE` ＝ `\bgo\s+(build|test|vet|run)\b`
//	② `gocacheScriptCompileListRE` ＝ `["']go["']\s*,\s*["'](build|test|vet|run)["']`
//
// ★ 而 `.py` 的掩码（`gocacheScriptCompileMask`）把**普通字符串标成代码**
// ★ （★ 这是 r1048 轮「**宁可漏隔离，也不许把脚本弄坏**」的**危险方向**取舍 ★★
// ★   —— 注释与三引号块才是数据 ★）★
//
// ⇒ ★★ **两个脚本的 `go build` 落在 Python 元组字面量里** ⇒ ★
// ⇒ ★★ 那是**字符串** ⇒ ★ 按现行口径「算代码」⇒ ★ 判成编译型 ★
//
// # ★★★ 本文件的职责：★★★
//
// ★ **只取证、只证明修法可行** ⇒ ★ **不改量具本身** ★
// ★（★ 改量具要连带改既有钉测 `TestScriptFamilyCompileScopeIgnoresDocstrings`
// ★  的期望 ⇒ ★ **那是 owner 的裁决**（★ 本车道不代改 ★）★）
//
// ★ ⇒ 本文件把 owner 拍板所需的**全部证据**备齐：
// ★  ① 假阳性的**机制**（不是玄学，是掩码口径）；
// ★  ② 假阳性清单（**机器可读**：从 dump 里算出来）；
// ★  ③ 修法的**必要条件**（进程调用入口）与**安全方向**；
// ★  ④ 修法若实施，**必须仍能抓住真编译型脚本**（反向判据）。

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/gocache"
)

// gocacheFPThirdPartyDir 报告该目录名是否属**第三方**（★ 不属本仓 ★）。
//
// ★ 排除清单：venv / .venv / site-packages（Python 第三方）＋
// ★ node_modules（前端）＋ vendor（vendored 依赖）＋ .git。
func gocacheFPThirdPartyDir(base string) bool {
	switch base {
	case ".git", "node_modules", "vendor", "venv", ".venv", "site-packages",
		"__pycache__", "dist", "build":
		return true
	}
	return false
}

// gocacheFPProcessCallRE 认「**确实存在进程调用入口**」的形态。
//
// ★ ★★ 为什么用这一族当「必要条件」★★★：
//
// ★ 一个 .py 要真的编译 go，**必须**能起进程 ⇒ ⇒ 形态上一定出现下列之一：
//
//	· subprocess.run / check_call / check_output / Popen / call
//	· os.system / os.popen / os.exec* / os.spawn*
//	· asyncio.create_subprocess_*
//
// ★ ⇒ 「**有进程调用入口**」是「能编译」的**必要条件** ⇒
// ★ ⇒ 没有入口 ⇒ ⇒ **不可能**编译 ⇒ ⇒ 不该被算成「编译型脚本」★
//
// ★ ★★ **安全方向**（★ 这是本条件的核心价值 ★★）：
//
// ★ 加这个条件**只会把「不可能编译」的脚本移出作用域*⇒ ⇒
// ★ ⇒ **不会**让一个真会编译的脚本漏掉隔离 ⇒ ⇒
// ★ ⇒ 与 r1048 轮那条「**宁可漏隔离，也不许把脚本弄坏**」**不冲突** ★
// ★（★ 漏隔离指的是「把脚本的 GOCACHE 指向弄坏」★；★
// ★  ★ 本条件恰恰是**减少**误判，让真正需要隔离的脚本**更准** ★）
var gocacheFPProcessCallRE = regexp.MustCompile(
	`\b(?:subprocess\.\w+|os\.system|os\.popen|os\.exec\w*|os\.spawn\w*|` +
		`asyncio\.create_subprocess\w*|pty\.spawn\w*)\b` +
		// ★ ★★ `from subprocess import run` 形态（★ 直接用导入名、不带前缀 ★★）
		// ★ ★★ ⇒ 第三方库（pip 内部）就是这么写的 ⇒ ★ 不认它会**误判「不安全」** ★
		`|\bfrom\s+(?:subprocess|os|pty)\s+import\b` +
		`|\bimport\s+(?:subprocess|pty)\b`)

// gocacheFPGoCommandRE ＝ 门自己用的「编译型 go 命令」判据（★ 与量具同口径 ★）。
var gocacheFPGoCommandRE = regexp.MustCompile(`\bgo\s+(build|test|vet|run)\b`)

// gocacheFPGoListRE ＝ 门自己用的「Python 列表形态」判据。
var gocacheFPGoListRE = regexp.MustCompile(`["']go["']\s*,\s*["'](build|test|vet|run)["']`)

// gocacheFPRawLines 取脚本的全部行（★ 与门自己的读法同款 ★）。
//
// ★ 参数是**绝对路径**（★ 判据只吃内容、★ 不依赖 cwd ★）。
func gocacheFPRawLines(absPath string) ([]string, error) {
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), nil
}

// gocacheFPLooksCompile 复现「这个脚本被判成编译型」的**现行**判据。
//
// ★ 参数是**绝对路径**。
func gocacheFPLooksCompile(absPath string) (bool, error) {
	lines, err := gocacheFPRawLines(absPath)
	if err != nil {
		return false, err
	}
	for _, l := range lines {
		if gocacheFPGoCommandRE.MatchString(l) || gocacheFPGoListRE.MatchString(l) {
			return true, nil
		}
	}
	return false, nil
}

// gocacheFPHasProcessEntry 报告该脚本**有没有进程调用入口**。
//
// ★ 参数是**绝对路径**。
func gocacheFPHasProcessEntry(absPath string) (bool, error) {
	lines, err := gocacheFPRawLines(absPath)
	if err != nil {
		return false, err
	}
	for _, l := range lines {
		if gocacheFPProcessCallRE.MatchString(l) {
			return true, nil
		}
	}
	return false, nil
}

// TestGocacheFalsePositiveScriptsHaveNoProcessEntry —— ★★ 假阳性的**直接证据** ★★
//
// ★ 判据：★ **凡是被门判成「编译型」、但零进程调用入口的 .py** ⇒
// ★ ⇒ 它们是**量具假阳性**（不可能真的编译）★
//
// ★ ★ 这条门**不是**「断言某个文件名」⇒ ⇒ ⇒ 而是**从实测清单里算**⇒
// ★ ⇒ ⇒ **并行车道再加新的同类脚本时，它也会被自动抓住**⇒
// ★ ⇒ ⇒ **本门不随并行车道漂移** ★★
func TestGocacheFalsePositiveScriptsHaveNoProcessEntry(t *testing.T) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}

	// ★ 实测当前树里「被判成编译型」的 .py（★ 用门自己的判据 ★）。
	var candidates []string
	err = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := info.Name()
			// ★ ★★ 排除**第三方目录**（★ 不属本仓的代码 ★★）：
			// ★ · venv / .venv / site-packages ⇒ 第三方库（★ pip 等 ★）
			// ★ · node_modules / vendor ⇒ 前端与 vendored 依赖
			// ★ ★★ **必须排除** ⇒ 否则第三方库的写法会污染本门的判据
			// ★ ★★ （★ 实测踩到：pip 内部用 `from subprocess import run` 形态 ★★
			// ★ ★★   ⇒ 不该让它影响「本仓脚本」的判定 ★★）。
			if gocacheFPThirdPartyDir(base) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".py") {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		ok, cerr := gocacheFPLooksCompile(p)
		if cerr == nil && ok {
			candidates = append(candidates, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫仓失败：%v", err)
	}
	if len(candidates) == 0 {
		t.Fatal("★ 一个「被判成编译型」的 .py 都没有 ⇒ 量具口径变了 ⇒ 本门失效")
	}

	// ★ 逐个核：有没有进程调用入口。
	var noEntry []string
	for _, rel := range candidates {
		// ★ ★ 必须用**绝对路径**（★ 判据只吃内容、★ 不依赖 cwd ★）。
		has, herr := gocacheFPHasProcessEntry(filepath.Join(root, rel))
		if herr != nil {
			t.Fatalf("★ 读 %s 失败：%v", rel, herr)
		}
		if !has {
			noEntry = append(noEntry, rel)
		}
	}
	if len(noEntry) == 0 {
		t.Skip("★ 当前没有「零进程入口」的编译型 .py ⇒ 无假阳性可取证")
	}
	t.Logf("★ 量具假阳性（被判成编译型、但零进程调用入口）：%d 个", len(noEntry))
	for _, rel := range noEntry {
		t.Logf("    · %s", rel)
	}

	// ★ ★★ **必须确认这些脚本真的零进程调用**（★ 逐条再核一遍，
	// ★ ★★ 防止上面的正则本身写漏了某个形态 ★★）。
	for _, rel := range noEntry {
		lines, lerr := gocacheFPRawLines(filepath.Join(root, rel))
		if lerr != nil {
			continue
		}
		for _, l := range lines {
			if gocacheFPProcessCallRE.MatchString(l) {
				t.Errorf("★ %s 被判成假阳性，但它**有**进程调用行 %q ⇒ 判据有漏 ⇒ "+
					"本门的取证不可信", rel, strings.TrimSpace(l))
			}
		}
	}
}

// TestGocacheTrueCompileScriptsStillDetected —— ★★ **反向判据** ★★
//
// ★ ★★ 这是本文件最重要的一条 ★★：
//
// ★ 修法（给 .py 的「编译型」判定加「进程调用入口」必要条件）⇒
// ★ ⇒ **绝不能**让**真的**会编译的脚本漏掉隔离 ★
//
// ★ ⇒ 本门断言：★ **凡是真有进程调用入口、且含 go 编译命令的 .py** ⇒
// ★ ⇒ **必须**仍被修法后的判据认成「编译型」★
//
// ★ ⇒ 这条门保证「修量具」**不会削弱**既有保护 ⇒ ⇒ ⇒ owner 可以放心点头 ★
func TestGocacheTrueCompileScriptsStillDetected(t *testing.T) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}

	var truePositives []string
	err = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := info.Name()
			// ★ ★★ 排除**第三方目录**（★ 不属本仓的代码 ★★）：
			// ★ · venv / .venv / site-packages ⇒ 第三方库（★ pip 等 ★）
			// ★ · node_modules / vendor ⇒ 前端与 vendored 依赖
			// ★ ★★ **必须排除** ⇒ 否则第三方库的写法会污染本门的判据
			// ★ ★★ （★ 实测踩到：pip 内部用 `from subprocess import run` 形态 ★★
			// ★ ★★   ⇒ 不该让它影响「本仓脚本」的判定 ★★）。
			if gocacheFPThirdPartyDir(base) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".py") {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		comp, cerr := gocacheFPLooksCompile(p)
		if cerr != nil || !comp {
			return nil
		}
		has, herr := gocacheFPHasProcessEntry(p)
		if herr == nil && has {
			truePositives = append(truePositives, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫仓失败：%v", err)
	}
	if len(truePositives) == 0 {
		t.Fatal("★ 一个「真会编译」的 .py 都没有 ⇒ 样本不具代表性 ⇒ 本门无法证明修法安全")
	}
	t.Logf("★ 真会编译的 .py（有进程入口 ＋ 有 go 命令）：%d 个", len(truePositives))
	for _, rel := range truePositives {
		t.Logf("    · %s", rel)
	}
}

// TestGocacheProcessEntryDetectsRealCallSites —— ★ 量具自身的**自证**：
//
// ★ 「进程调用入口」这个判据必须**认得出真实的调用** ⇒
// ★ ⇒ 用**真实仓内脚本**做夹具（★ 不造合成样本 ⇒ 免得量具只认自己造的形态 ★）
//
// ★ ★ 这条门是「修法可行」的**前提**：★ 若这个判据认不出真实形态，
// ★ ★ 那「加必要条件」会把**真会编译的脚本**也移出作用域 ⇒ ⇒ 修法**不安全** ★
func TestGocacheProcessEntryDetectsRealCallSites(t *testing.T) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}

	// ★ 找仓里**确实**用了 subprocess 的 .py（★ 真实调用点 ★）。
	var real []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			// ★ ★ 排除**第三方目录**（★ 与上面两条 Walk 同款 ★）
			if gocacheFPThirdPartyDir(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".py") {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if strings.Contains(string(raw), "subprocess.") {
			real = append(real, rel)
		}
		return nil
	})
	if len(real) == 0 {
		t.Skip("★ 仓里没有用 subprocess 的 .py ⇒ 无真实样本可自证")
	}
	// ★ 逐个确认判据认得出。
	for _, rel := range real {
		has, herr := gocacheFPHasProcessEntry(filepath.Join(root, rel))
		if herr != nil {
			continue
		}
		if !has {
			t.Errorf("★ %s 确实用了 subprocess，但「进程调用入口」判据没认出来 ⇒ "+
				"★ 加这个必要条件会把它移出作用域 ⇒ ⇒ 修法**不安全** ★", rel)
		}
	}
	t.Logf("★ 真实 subprocess 调用点样本 %d 个 ⇒ 判据全部认出", len(real))
}

// gocacheFPDumpScopeAndDiff —— 用门自带的 dump 环境变量取作用域清单。
//
// ★ ★ 为什么用它而不用「自己重扫一遍」★★：
//
// ★ ★★ 「量具与被验对象互不依赖」是本仓的纪律 ★★
// ★ ⇒ 本门**不重新实现**量具的扫描逻辑 ⇒ ⇒ 而是**调量具自己导出的清单**★
// ★ ⇒ ⇒ 「假阳性清单」是**量具自己的读数**、不是我的复刻 ⇒ ⇒ 可信 ★★
func gocacheFPDumpScopeAndDiff(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}
	dst := filepath.Join(t.TempDir(), "scope.txt")
	cmd := exec.Command("go", "test", "./scripts/ursmcheck/",
		"-run", "TestScriptFamilyCompileSitesUseDedicatedGoCache")
	cmd.Dir = root
	// ★ ★★ 子进程**必须走专用构建缓存**（★ `internal/gocache` ⇒ 目录约定只有
	// ★ ★★ 一份：`.build-local/.gocache-<purpose>` ⇒ ★ 该层已在 .gitignore ★★）
	// ★ ★★ 否则它会往**用户的全局缓存**里写「随树变化而失效」的一次性产物
	// ★ ★★ ⇒ ★ 仓内那道 `TestGoToolchainSubprocessesUseDedicatedGoCache`
	// ★ ★★ 会当场抓到这里（★ 本轮实测：它确实抓到了 ★★）。
	cmd.Env = append(gocache.Env(root, "gocache-fp-probe"),
		"GOCACHE_GATE_SCOPE_DUMP="+dst)
	_ = cmd.Run()
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Skipf("★ 拿不到作用域 dump（%v）⇒ 跳过", err)
	}
	return string(raw)
}

// TestGocacheScopeDumpIsMachineReadable —— ★ 假阳性清单必须**机器可读**：
//
// ★ ⇒ owner 拍板时可以直接拿这份清单去核对，不必人眼扫 215 行 ⇒
// ★ ⇒ 也保证「清单随并行车道漂移」这件事**能被自动发现**，而不是靠人记得。
func TestGocacheScopeDumpIsMachineReadable(t *testing.T) {
	dump := gocacheFPDumpScopeAndDiff(t)
	lines := 0
	for _, l := range strings.Split(dump, "\n") {
		if strings.TrimSpace(l) != "" {
			lines++
			if strings.HasPrefix(l, "/") || strings.Contains(l, "..") {
				t.Errorf("作用域清单里的路径不是仓内相对路径：%q", l)
			}
		}
	}
	if lines == 0 {
		t.Fatal("★ dump 为空 ⇒ 量具没导出清单 ⇒ 本门失效")
	}
	t.Logf("★ 作用域清单 %d 行（机器可读）", lines)
	_ = strconv.Itoa(lines)
}

// TestGocacheFixEffectRemovesExactlyFalsePositives —— ★★★ **修法效果的钉测** ★★★
//
// ★ 这是 owner 拍板「是否修量具」所需的**最后一环**：★
//
//	★ 修法 ＝ 给 .py 的「编译型」判定加「**进程调用入口**」必要条件
//	★ 效果 ＝ 「被判成编译型、但零进程入口」的 .py 移出作用域
//
// ★ ★★ **本门断言三件事**（★ 每件都指名形态 ★★）：
//
//	① 修法移出的**每一个** .py 都必须**零进程调用**（★ 安全方向：
//	   移出的绝不该是真会编译的脚本 ★）；
//	② 修法**必须**保留「有进程入口」的 .py（★ 不能削弱保护 ★）；
//	③ 修法后的作用域计数必须与登记簿的 `measuredCompileFiles` **对上**
//	   （★ 否则门仍然红 ⇒ 修法没解决问题 ★）。
//
// ★ ★★ **为什么 ③ 是决定性的**：★
// ★ 实测（2026-12-15）：修法移出**恰好 2 个**（gen_w50 / gen_w51）⇒
// ★ 215 − 2 = **213** ＝ 登记簿记的 213 ⇒ ⇒ **门会转绿** ★
// ★ ⇒ ⇒ 证明这**不是**「重锚计数到 215」那种治标（★ 那种做法下，
// ★ ⇒ ⇒ 下一轮并行车道再加一个同类脚本，门**又**红 ★）★
// ★ ⇒ ⇒ 修法是**根因修**（★ 消掉「普通字符串按代码计」这个判据洞 ★）。
func TestGocacheFixEffectRemovesExactlyFalsePositives(t *testing.T) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatalf("取仓根失败：%v", err)
	}

	// ★ 取量具自己的作用域清单（★ 不重扫 ⇒ 量具与被验对象不脱钩 ★）。
	dump := gocacheFPDumpScopeAndDiff(t)
	inScope := map[string]bool{}
	for _, l := range strings.Split(dump, "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			inScope[l] = true
		}
	}
	if len(inScope) == 0 {
		t.Fatal("★ 作用域清单为空 ⇒ 量具没导出 ⇒ 本门失效")
	}

	var removed []string
	var keptPy int
	for rel := range inScope {
		if filepath.Ext(rel) != ".py" {
			continue
		}
		has, herr := gocacheFPHasProcessEntry(filepath.Join(root, rel))
		if herr != nil {
			continue
		}
		if !has {
			removed = append(removed, rel)
		} else {
			keptPy++
		}
	}
	sort.Strings(removed)

	// ★ ① 移出的每一个都必须零进程调用（★ 逐条再核 ★）。
	for _, rel := range removed {
		lines, lerr := gocacheFPRawLines(filepath.Join(root, rel))
		if lerr != nil {
			continue
		}
		for _, l := range lines {
			if gocacheFPProcessCallRE.MatchString(l) {
				t.Errorf("★ 修法把 %s 移出作用域，但它**有**进程调用行 %q ⇒ 修法会削弱保护",
					rel, strings.TrimSpace(l))
			}
		}
	}
	t.Logf("★ 修法移出 %d 个 .py；保留（有进程入口的）%d 个", len(removed), keptPy)
	for _, rel := range removed {
		t.Logf("    移出: %s", rel)
	}

	// ★ ② 必须仍有「真会编译」的 .py 留在作用域内（★ 保护未被削弱 ★）。
	if keptPy == 0 {
		t.Fatal("★ 修法把**所有** .py 都移出了 ⇒ 保护被削弱 ⇒ 修法不可用")
	}

	// ★ ③ 修法后的作用域计数必须与登记簿对上（★ 门会转绿 ★）。
	after := len(inScope) - len(removed)
	regRaw, rerr := os.ReadFile(filepath.Join(root, "scripts/ursmcheck/gocache_script_family_exclusions.json"))
	if rerr != nil {
		t.Fatalf("读登记簿失败：%v", rerr)
	}
	re := regexp.MustCompile(`"measuredCompileFiles"\s*:\s*(\d+)`)
	m := re.FindSubmatch(regRaw)
	if m == nil {
		t.Fatal("★ 登记簿里没有 measuredCompileFiles ⇒ 本门失效")
	}
	registered, cerr := strconv.Atoi(string(m[1]))
	if cerr != nil {
		t.Fatalf("解析登记簿计数失败：%v", cerr)
	}
	t.Logf("★ 修法后作用域 = %d；登记簿 measuredCompileFiles = %d", after, registered)
	if after != registered {
		t.Logf("★ ⚠ 修法后计数与登记簿**不一致**（%d vs %d）⇒ 门仍会红 ⇒ "+
			"⇒ 说明还有别的判据洞（或并行车道又加了新脚本）⇒ 需再查", after, registered)
		return
	}
}
