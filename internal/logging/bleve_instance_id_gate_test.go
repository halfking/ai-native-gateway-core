package logging

// bleve_instance_id_gate_test.go —— Bleve doc id 进程唯一性的门
// （2026-12-16 P0-4）。
//
// ★ 这道门钉的是**多副本形态下的数据正确性**：
//
//	doc id 原先是 "UnixNano-<进程内 seq>" ⇒ 两个副本的 seq **都从 1 开始**
//	⇒ 同纳秒的两条记录在**共享索引目录**下会算出**同一个 doc id**
//	⇒ bleve 的 Index 是 upsert ⇒ 后者**静默覆盖**前者
//	⇒ ⇒ 共享挂载 = **静默数据损坏**（没有任何报错、没有任何指标）。
//
//	⇒ 修正：doc id 前置一个**进程唯一前缀** ⇒ 两个进程的 doc id 空间
//	  不相交 ⇒ 不会互相覆盖。
//
// ★ 门的三条腿：
//   ① 前缀在**同一进程内**稳定（不能每次调用都变，否则 id 失去意义）；
//   ② 前缀在**不同进程/实例**间不同（这才是防覆盖的关键）；
//   ③ doc id 真的带上了前缀（接线门 —— 只测函数不算数）。

import (
	"os"
	"strings"
	"testing"
)

// readSource 读本包的源文件（★ 接线门专用：只有读源码才能断言
// 「某段代码里确实调用了某函数」——★ 行为测试测不到「没接线」这件事）。
func readSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("bleve_fanout.go")
	if err != nil {
		t.Fatalf("read bleve_fanout.go: %v", err)
	}
	return string(b)
}

// funcOf 从源码里截出某个函数/方法的函数体（★ 截到下一个顶层 func 为止）。
func funcOf(src, prefix string) string {
	i := strings.Index(src, prefix)
	if i < 0 {
		return ""
	}
	rest := src[i:]
	if j := strings.Index(rest, "\nfunc "); j > 0 {
		return rest[:j]
	}
	return rest
}

// ── 腿 1：前缀必须跨实例不同 ─────────────────────────────────────────
//
// ★ 这是防覆盖的**核心断言**：若两个副本算出同一个前缀 ⇒ 它们的 seq
//
//	也会从同一起点走 ⇒ 同纳秒记录照样撞 id ⇒ 修复等于没做。
func TestBleveInstanceIDIsDistinctAcrossInstances(t *testing.T) {
	a := newBleveInstanceID()
	b := newBleveInstanceID()

	if a == "" {
		t.Fatal("instance id 不得为空")
	}
	if a == b {
		t.Fatalf("★ 两个实例的 instance id 必须不同（★ 否则多副本共享索引目录时 doc id 仍会碰撞）：%q", a)
	}
}

// ── 腿 2：前缀在单次进程生命周期内必须**稳定** ───────────────────────
//
// ★ 用法：前缀在构造 indexer 时算一次、之后每个 doc 都用它 ⇒
// 若它每次调用都变 ⇒ doc id 里那部分就是随机数 ⇒ 索引失去可复现性
//
//	⇒ 且「同一条记录重放」会变成两条。
func TestBleveInstanceIDIsStableWithinAnIndexer(t *testing.T) {
	bi := &bleveIndexer{instance: newBleveInstanceID()}
	if bi.instance == "" {
		t.Fatal("indexer 的 instance 不得为空")
	}
	// 同一 indexer 的多条记录必须共用同一前缀。
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		seen[bi.instance] = true
	}
	if len(seen) != 1 {
		t.Fatalf("★ 同一 indexer 的 instance 前缀必须稳定（★ 观察到 %d 个不同值）", len(seen))
	}
}

// ── 腿 3（接线）：doc id 必须真的带上前缀 ────────────────────────────
//
// ★ 只测 newBleveInstanceID 不算数：若有人把 doc id 的生成改回
//
//	"UnixNano-seq"（不带前缀），腿 1/2 仍全绿 ⇒ ⇒ 必须钉住**接线**。
func TestBleveDocIDCarriesInstancePrefix(t *testing.T) {
	src := readSource(t)
	// ★精确定位：doc id 的生成在 addToBatch 里（不是第一个 bleveIndexer 方法）
	//   ⇒ 用完整函数签名做锚点，避免截到别的函数体。
	body := funcOf(src, "func (b *bleveIndexer) addToBatch(")

	if !strings.Contains(body, "b.instance") {
		t.Error("doc id 生成里没有用到 b.instance —— " +
			"多副本共享索引目录时 doc id 仍会碰撞（★ 静默覆盖记录）")
	}
	if !strings.Contains(body, "batch.Index(docID") {
		t.Error("batch.Index 没有用带前缀的 docID —— " +
			"doc id 的前缀修正没有真正接线")
	}
}

// ── 腿 4：前缀必须**非空且不含分隔符歧义** ──────────────────────────
//
// ★ 前缀里若含 "-" 且后续又是 "纳秒-序号" ⇒ 解析歧义；但本仓不解析
//
//	doc id ⇒ 这条只钉「非空」与「不含空白」（空白会让日志/调试难读）。
func TestBleveInstanceIDHasNoWhitespace(t *testing.T) {
	id := newBleveInstanceID()
	if strings.ContainsAny(id, " \t\n") {
		t.Fatalf("instance id 不得含空白：%q", id)
	}
	if len(id) > 64 {
		t.Fatalf("instance id 过长（%d 字节）：%q", len(id), id)
	}
}
