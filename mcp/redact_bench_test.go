package mcp

import (
	"strings"
	"testing"
)

// 本文件是 F-9（脱敏快速路径口径收紧）的**性能基准**。
//
// ★ 为什么留着基准：F-9 的修法是「把快速路径判据放宽到规则集的超集」，
//
//	放宽判据 = 多跑几次字符串查找 ⇒ ⇒ 必须证明**没有把脱敏变成性能热点**。
//	⇒ 报告里引用的那组数字（完整脱敏 ~1.8ms/10KB vs 快速路径 ~32µs/10KB）
//	就是从这三个基准里出来的。
//
// ★ 跑法：`go test ./mcp/ -run '^$' -bench 'BenchmarkRedact' -benchmem`。
//
// ★ 判读：快速路径必须显著快于完整脱敏（数量级差距）⇒ 预筛依然值得存在；
//   若两者拉平 ⇒ 预筛失去意义，应回头简化实现。

// redactBenchPlainText 是「无任何敏感形状」的普通文本（9.6KB）。
//
// ★ 长度刻意选在 10KB 附近，与 F-9 注释里的「每 10KB」口径一致。
func redactBenchPlainText() string {
	return strings.Repeat("plain prose without any sensitive markers at all ", 200)
}

// BenchmarkRedactMaskFull 测**完整脱敏**的成本（15 条凭据正则 + 4 条 PII 正则）。
func BenchmarkRedactMaskFull(b *testing.B) {
	r := NewRedactor(true)
	raw := redactBenchPlainText()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.Mask(raw)
	}
}

// BenchmarkRedactFastPath 测**快速路径**的成本（廉价预筛，无正则）。
func BenchmarkRedactFastPath(b *testing.B) {
	r := NewRedactor(true)
	raw := redactBenchPlainText()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.MaskToolResult(raw)
	}
}

// BenchmarkRedactDigitScan 测**数字游程扫描**的成本（纯字节扫描）。
//
// ★ 这是 F-9 新增判据里最贵的一条 ⇒ 单独量 ⇒ 若它本身就很慢，
//
//	说明「数字游程」这个判据选错了。
func BenchmarkRedactDigitScan(b *testing.B) {
	raw := redactBenchPlainText()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = hasLongDigitRun(raw, 10)
	}
}

// BenchmarkRedactFastPathWithDigitRun 测「文本里有数字游程」时的快速路径成本。
//
// ★ 这一臂是 F-9 收紧后的**新成本**：旧口径下这臂会走快速路径原样返回，
// 新口径下必须多跑一次完整脱敏 ⇒ 量出这笔开销。
func BenchmarkRedactFastPathWithDigitRun(b *testing.B) {
	r := NewRedactor(true)
	raw := redactBenchPlainText() + " " + strings.Repeat("7", 19)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.MaskToolResult(raw)
	}
}
