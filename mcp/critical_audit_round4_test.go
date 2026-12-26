package mcp

import (
	"fmt"
	"testing"
)

// ★ 本文件是 2026-12-26（12h 修订审计轮）的回归集：
//   · F-22 转发面脱敏失败必须 **fail-closed**（不得回退到未脱敏的原始值）。
//   · F-23 归属表 FIFO 淘汰后不留**引用滞留**（map 与 order 同步、槽位清空）。

// TestMaskForwardResultIsFailClosed —— ★ 2026-12-26（F-22）★
//
//	转发面的出参脱敏一旦失败，**绝不能**把未脱敏的原始值交出去。
//
//	★ 修复前：`maskForwardResult` 的注释写着「fail-closed」，实际行为是
//	  「回退到原始结构（只可能含未脱敏的敏感值）」⇒ fail-open。
//	★ 当前生产路径不可达（入参必是合法 JSON），但这条安全性依赖隐式前提
//	  ⇒ 改为显式契约并用「没有脱敏器」这条可构造的路径钉住。
func TestMaskForwardResultIsFailClosed(t *testing.T) {
	t.Run("nil redactor must not leak unmasked data", func(t *testing.T) {
		raw := map[string]any{"email": "alice@example.com", "card": "4111111111111111"}
		out, ok := maskForwardResult(raw, nil)
		if ok {
			t.Fatalf("没有脱敏器时必须 fail-closed，却返回 ok=true")
		}
		if out != nil {
			t.Fatalf("fail-closed 时不得返回任何数据，却返回了 %v", out)
		}
	})

	t.Run("nil value is a no-op", func(t *testing.T) {
		out, ok := maskForwardResult(nil, NewRedactor(true))
		if !ok {
			t.Fatalf("nil 入参应当是无操作（ok=true），却 fail-closed")
		}
		if out != nil {
			t.Fatalf("nil 入参不应产生输出，却返回了 %v", out)
		}
	})

	t.Run("normal path still masks and stays parsable", func(t *testing.T) {
		raw := map[string]any{"email": "alice@example.com", "n": 42}
		out, ok := maskForwardResult(raw, NewRedactor(true))
		if !ok {
			t.Fatalf("正常路径不得 fail-closed")
		}
		if out == nil {
			t.Fatalf("正常路径应返回脱敏后的结构")
		}
		if got, _ := out["email"].(string); got == "alice@example.com" {
			t.Fatalf("邮箱未被脱敏：%q", got)
		}
		// ★ 数字经 `UseNumber` 解码 ⇒ 是 `json.Number`（保留原始字面量，A-6 的既定口径）
		//   ⇒ 断言原始文本，而不是 Go 的 `int`/`float64`。
		if got := fmt.Sprint(out["n"]); got != "42" {
			t.Fatalf("非敏感值被改写：%v", out["n"])
		}
	})
}

// TestForwardOwnerEvictionKeepsTableConsistent —— ★ 2026-12-26（F-23）★
//
//	归属表有界淘汰后：map 与 order 必须同步（长度一致）、最旧条目必须被淘汰、
//	可见的 order 槽位里不得残留空串。
//
//	★ 修复前：出队用 `order = order[1:]`（只把 slice 起点前移）
//	  ⇒ 被淘汰的元素**仍留在底层数组里**、仍持有 key 字符串的引用
//	  ⇒ 淘汰后内存**不释放**（要等 append 触发重新分配才自愈）。
//	  ★ 该滞留位于 slice 的**底层数组**里，常规断言不可直接观测 ⇒
//	    本测试钉住「行为不变 + 可见槽位无残留」，
//	    引用释放本身以代码审查 ＋ 变异负控确认。
func TestForwardOwnerEvictionKeepsTableConsistent(t *testing.T) {
	g := &Gateway{forwardOwner: map[string]string{}}
	total := maxForwardOwnerEntries + 25
	for i := 0; i < total; i++ {
		g.forwardOwnerRecord("tenant-a", fmt.Sprintf("mem://uri-%d", i), "adapter-a")
	}
	if len(g.forwardOwner) > maxForwardOwnerEntries {
		t.Fatalf("归属表未生效：条目数 %d > 上限 %d", len(g.forwardOwner), maxForwardOwnerEntries)
	}
	if len(g.forwardOwner) != len(g.forwardOwnerOrder) {
		t.Fatalf("map 与 order 长度不一致：map=%d order=%d", len(g.forwardOwner), len(g.forwardOwnerOrder))
	}
	for _, k := range g.forwardOwnerOrder {
		if k == "" {
			t.Fatalf("order 里出现空槽位（被淘汰项的引用未清理）")
		}
	}
	// 最旧的条目必须已被淘汰（先到先得的 FIFO 口径）。
	if _, ok := g.forwardOwnerLookup("tenant-a", "mem://uri-0"); ok {
		t.Fatalf("最旧条目未按 FIFO 淘汰")
	}
	// 最近的条目必须仍在（主路径不受影响）。
	if _, ok := g.forwardOwnerLookup("tenant-a", fmt.Sprintf("mem://uri-%d", total-1)); !ok {
		t.Fatalf("最近的条目被误淘汰")
	}
}
