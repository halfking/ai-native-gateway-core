package frontendcacheguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。

// gate_test.go —— 「前端模块级缓存必须有界」门（★ 2026-12-01 架构降熵轮立项 ★）
//
// ★★ **这道门立的是哪条规矩 ★★：
//
//	★ 仓内前端（★ `web/` ＋ `web-mobile/` ★）的**模块级** Map / Set 容器
//	  （★ 写在模块顶层 ⇒ **跨组件、跨路由存活** ★）⇒ ⇒ 若它**运行期填充**
//	  （★ 高基数 key ★）且**无容量/存活期上界** ⇒ ⇒ 内存单调增长直到整页刷新。
//	★ 本门要求：★ 每个运行期填充的模块级容器必须
//	  ① 初始化为**字面量常量**（★ 天然有界 ★），**或**
//	  ② 命中**豁免账本**（★ 并写明为何无需上界 ★）。
//	★★ 而「迁移到 canonical 原语」（★ `web/src/lib/boundedCache.ts` ★）
//	  ⇒ 声明从扫描面消失 ⇒ ⇒ ★★ **迁移即合规** ★★ ⇒ ⇒ 门不阻碍治理，只阻碍**复发** ★★。
//
// ★★ **为什么门在 Go 侧（★ 而不是 TS 侧 vitest）★★：
//
//	★ 本仓远端是 codeup ⇒ ★ 唯一在跑的载体 `.workflow/main-verify.yml` 里
//	  **没有 node** ⇒ ⇒ TS 侧 vitest 门在 CI 上**一次都没跑过** ⇒ ⇒
//	  「门是绿的」在 CI 上是**空转**（★ 同 L202/L206 轮纪律 ★）。
//	★ ⇒ 本包进 `GUARD_PACKAGES`（★ 快门族 ★）⇒ ⇒ 每次 push 真跑。
//
// ★★ **★ 负控是本门的牙齿 ★★：★
//	★ 若判据恒绿（★ 例如扫描面写错、★ 正则失配 ★）⇒ ⇒ 门形同虚设
//	  ⇒ ⇒ **比没有门更坏**（★ 它会给出「已覆盖」的假信号 ★）。
//	★ ⇒ 本文件用**合成夹具**逐条证明：★ 摘掉豁免 ⇒ 红；★ 恢复豁免 ⇒ 绿。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/frontendcacheguard"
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

// TestGuardRepoIsGreen —— ★ 主判据：★ 真实仓上不得有未登记的运行期模块级容器 ★。
//
// ★★★ **这条是「真实读数」★★★：★ 它跑在**真实前端源码**上 ⇒ ⇒
//
//	★ 任何新增的无界模块级缓存 ⇒ ⇒ **当场红** ★★。
func TestGuardRepoIsGreen(t *testing.T) {
	root := repoRoot(t)
	repo, err := frontendcacheguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	decls, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	ledger, err := frontendcacheguard.LoadLedger(root)
	if err != nil {
		t.Fatalf("LoadLedger: %v", err)
	}
	t.Logf("★ 扫描面＝%d 个文件；模块级容器声明＝%d 条；豁免登记＝%d 条",
		len(repo.Files), len(decls), len(ledger))

	if len(decls) == 0 {
		t.Fatalf("★ 扫描到 **0 条**模块级容器声明 ⇒ ⇒ 判据的扫描面已失效（★ 量具坏了 ★）")
	}

	findings := frontendcacheguard.Judge(decls, ledger)
	if len(findings) > 0 {
		var b strings.Builder
		for _, f := range findings {
			b.WriteString("\n  · " + f.Reason)
			if f.Decl.File != "" {
				b.WriteString("（" + f.Decl.File + ":" + itoa(f.Decl.Line) + "）")
			}
		}
		t.Errorf("★ 前端模块级容器门：%d 条未登记的运行期容器 ⇒ ⇒ %s\n★ "+
			"处置：★ ① 若它真的是缓存 ⇒ ★ **改用 `web/src/lib/boundedCache.ts` 的 `BoundedCache`** ★；"+
			"② 若它**不需要**上界（★ 如订阅者表 ★）⇒ ★ 在 `web/src/lib/frontend_cache_ledger.tsv` "+
			"登记一行 `路径#变量名<TAB>理由` ★（★ **键不含行号** ★）★",
			len(findings), b.String())
	}
}

// TestGuardScansRealSources —— ★ 扫描面必须真的覆盖前端源码 ★。
//
// ★★★ **这条是「量具有效」的自证 ★★★：★ 若扫描面写错（★ 路径拼错 ★、
// ★ ★ `.vue` 全被跳过 ★、★ 测试文件全被算进去 ★）⇒ ⇒ 主判据会**恒绿**
// ★ ⇒ ⇒ 门形同虚设 ⇒ ⇒ **比没有门更坏** ★★。
func TestGuardScansRealSources(t *testing.T) {
	root := repoRoot(t)
	repo, err := frontendcacheguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	// 两端都必须被扫到。
	var hasDesktop, hasMobile bool
	for _, f := range repo.Files {
		if strings.HasPrefix(f, "web/src/") {
			hasDesktop = true
		}
		if strings.HasPrefix(f, "web-mobile/src/") {
			hasMobile = true
		}
	}
	if !hasDesktop {
		t.Errorf("★ 扫描面缺 `web/src` ⇒ ⇒ 桌面端不在门内 ⇒ 门是空转")
	}
	if !hasMobile {
		t.Errorf("★ 扫描面缺 `web-mobile/src` ⇒ ⇒ 移动端不在门内 ⇒ 门是空转")
	}
	// 测试文件必须在扫描面外（★ 否则判据自身与夹具会污染分母 ★）。
	for _, f := range repo.Files {
		if strings.HasSuffix(f, ".test.ts") || strings.HasSuffix(f, ".spec.ts") {
			t.Errorf("★ 测试文件 %s 落在扫描面内 ⇒ ⇒ 分母被污染", f)
		}
	}
	t.Logf("★ 扫描面：%d 个文件（desktop=%v mobile=%v）", len(repo.Files), hasDesktop, hasMobile)
}

// TestGuardVueScriptSetupExcluded —— ★★ `<script setup>` 内的声明**必须排除** ★★。
//
// ★★★ **为什么这条必须钉死（★ 本轮实测撞出来的量具缺陷 ★）★★★：
//
//	★ `.vue` 文件里的 `<script setup>` 块是**组件实例级** ⇒ 声明随组件卸载即释放
//	  ⇒ ⇒ **不是模块级缓存** ⇒ ⇒ **不该判红** ★
//	★ ★★ 判据若把它算进来 ⇒ ⇒ 仓内**每个组件**都会命中 ⇒ ⇒ 门大面积假红
//	  ⇒ ⇒ **门不可用 ⇒ ⇒ 等于没有门** ★★。
//	★ ⇒ 本条用**真实文件**证明排除生效。
func TestGuardVueScriptSetupExcluded(t *testing.T) {
	root := repoRoot(t)
	repo, err := frontendcacheguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	decls, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, d := range decls {
		if !strings.HasSuffix(d.File, ".vue") {
			continue
		}
		t.Errorf("★ %s:%d 的声明 `%s` 落在 `.vue` 的模块级扫描面内 ⇒ ⇒ "+
			"`<script setup>` 排除失效 ⇒ ⇒ 门会对每个组件假红",
			d.File, d.Line, d.Name)
	}
}

// TestGuardLiteralInitPasses —— ★ 字面量初始化的常量表**必须通过**（★ 不得假红 ★）。
//
// ★★★ **为什么这条必须钉死（★ 同族量具缺陷 ★）★★★：
//
//	★ 仓内有**大量**模块级常量表（★ `SCAN_EXT` / `SKIP_DIRS` / 各类词表 ★）
//	  它们是 `new Set([...])` 形态 ⇒ ★★ **它们不是缓存** ★★
//	  ⇒ ★★ **天然有界**（★ 条目数＝字面量长度 ★）⇒ ⇒ 不该判红 ★★
//	★ ⇒ 若判据把它们判红 ⇒ ⇒ 门不可用 ⇒ ⇒ **等于没有门** ★★。
func TestGuardLiteralInitPasses(t *testing.T) {
	root := repoRoot(t)
	repo, err := frontendcacheguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	decls, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	var literals int
	for _, d := range decls {
		if d.LiteralInit {
			literals++
		}
	}
	if literals == 0 {
		t.Fatalf("★ 扫描到 **0 条**字面量初始化声明 ⇒ ⇒ 「字面量 vs 运行期」的区分已失效（★ 量具坏了 ★）")
	}
	t.Logf("★ 字面量初始化的常量表＝%d 条（★ 它们天然有界 ⇒ 直接通过 ★）", literals)
}

// TestGuardNegativeControl —— ★★★ **负控：★ 摘掉豁免 ⇒ 必须判红 ★★★**。
//
// ★★★ **为什么负控是本门最关键的一条 ★★★：
//
//	★ 若判据恒绿（★ 扫描面错、★ 正则失配、★ 豁免匹配恒真 ★）⇒ ⇒
//	  门会给出「已覆盖」的**假信号** ⇒ ⇒ **比没有门更坏** ★★。
//	★ ⇒ 本条用**合成夹具**证明：★ 摘掉豁免 ⇒ 红；★ 恢复豁免 ⇒ 绿。
func TestGuardNegativeControl(t *testing.T) {
	// 合成声明：★ 运行期填充的高基数缓存（★ 模拟「新增一个无界模块级缓存」★）。
	decl := frontendcacheguard.CacheDecl{
		File: "web/src/composables/zzSynthetic.ts",
		Line: 42,
		Name: "zzSyntheticCache",
		Kind: "Map",
		Raw:  "const zzSyntheticCache = new Map<string, string>()",
	}
	ledger := map[string]frontendcacheguard.LedgerEntry{}

	// ① 无豁免 ⇒ 必须红。
	findings := frontendcacheguard.Judge([]frontendcacheguard.CacheDecl{decl}, ledger)
	if len(findings) != 1 {
		t.Fatalf("★ 负控失败：无豁免时判红数＝%d，期望 1 ⇒ ⇒ 判据恒绿 ⇒ 门没有牙齿",
			len(findings))
	}
	t.Logf("★ 负控命中：%s", findings[0].Reason)

	// ② 有豁免 ⇒ 必须绿。
	ledger[decl.Key()] = frontendcacheguard.LedgerEntry{
		Key:    decl.Key(),
		Reason: "合成夹具",
	}
	if f := frontendcacheguard.Judge([]frontendcacheguard.CacheDecl{decl}, ledger); len(f) != 0 {
		t.Fatalf("★ 负控失败：有豁免时判红数＝%d，期望 0", len(f))
	}

	// ③ ★★ 豁免悬空 ⇒ 必须红（D2）★★。
	// ★★ 这一条是「迁移到 canonical ⇒ 声明消失 ⇒ 必须同时删豁免」的强制机制 ★★。
	stale := map[string]frontendcacheguard.LedgerEntry{
		"web/src/composables/zzGone.ts#zzGoneCache": {Key: "web/src/composables/zzGone.ts#zzGoneCache", Reason: "合成夹具"},
	}
	if f := frontendcacheguard.Judge(nil, stale); len(f) != 1 {
		t.Fatalf("★ 负控失败：豁免悬空时判红数＝%d，期望 1", len(f))
	}

	// ④ ★★ 字面量初始化 ⇒ 必须直接通过（★ 不得要求豁免 ★）★★。
	litDecl := frontendcacheguard.CacheDecl{
		File:        "web/src/design/zzConst.ts",
		Line:        7,
		Name:        "ZZ_CONST_TABLE",
		Kind:        "Set",
		Raw:         "export const ZZ_CONST_TABLE = new Set(['a', 'b'])",
		LiteralInit: true,
	}
	if f := frontendcacheguard.Judge([]frontendcacheguard.CacheDecl{litDecl}, nil); len(f) != 0 {
		t.Fatalf("★ 负控失败：字面量初始化被判红 %d 条 ⇒ ⇒ 门会对常量表假红 ⇒ 门不可用", len(f))
	}
}

// TestGuardLedgerFormat —— ★ 豁免账本格式必须可解析且理由非空 ★。
func TestGuardLedgerFormat(t *testing.T) {
	root := repoRoot(t)
	ledger, err := frontendcacheguard.LoadLedger(root)
	if err != nil {
		t.Fatalf("LoadLedger: %v", err)
	}
	if len(ledger) == 0 {
		t.Fatalf("★ 豁免账本为空 ⇒ ⇒ 要么判据没抓到任何容器（★ 量具坏了 ★），" +
			"要么豁免被整体删空（★ 门会立刻把真实容器判红 ★）")
	}
	for key, e := range ledger {
		if e.Reason == "" {
			t.Errorf("★ 豁免 `%s` 的理由为空 ⇒ ⇒ 不接受空泛豁免", key)
		}
		if !strings.Contains(key, "#") {
			t.Errorf("★ 豁免键 `%s` 不含 `#` ⇒ ⇒ 键格式非法（★ 应为 `路径#变量名` ★）", key)
		}
	}
	t.Logf("★ 豁免账本＝%d 条", len(ledger))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
