package admin

// providers_base_url_write_test.go —— 供应商 PATCH 改 base_url 时
// 「**真源写失败必须报错、且不得继续写派生副本**」这条判据的回归门
// （★ 2026-12-02 12h 修订审计轮 P1-3 ★）
//
// # ★★ 这道门钉住的是什么 ★★
//
// ★ PATCH /api/providers/{id} 改 base_url 时，原实现是：
//
//	//nolint:errcheck // best-effort exec, non-critical
//	h.db.Exec(ctx, `UPDATE providers SET base_url = $1 ...`, *req.BaseURL, id)
//
// ★ ⇒ ★ **真源写失败完全无感知** ★
//
// ★ ★★ 而 base_url 是**真源**（★ provider_endpoint_protocols 是它的派生副本 ★）★★：
//
//	★ 真源写失败 ⇒ ★ 下游的副本同步**仍按请求值写** ★
//	★ ⇒ ★ 两份副本**分叉**（★ 真源旧址 / 副本新址 ★）★
//	★ ⇒ ★ 而端点选择器在协议匹配命中端点行时**一律取副本地址** ★
//	  （★ internal/endpointselect 的 stage1a/1b/1c 全是 `BaseURL: ep.BaseURL` ★）
//	★ ⇒ ★ **副本赢了真源** ⇒ ★ 生效地址与真源不一致 ★
//	★ ⇒ ★ 而操作者收到的是 **200 OK** ⇒ ★ 毫无线索 ★
//
// ★ ★★ 修法（★ 本门要挡的回归 ★）★★：
//
//	★ 真源写失败 ⇒ ★ **立即 5xx 返回**、★ 且**不**再写副本 ★
//
// # ★★ 为什么用「源码断言」而不是「跑 handler 打 DB」★★
//
//	★ `Handler.db` 是具体 *pgxpool.Pool（★ 注入不了 pgxmock ★）★
//	★ ⇒ ★ 本门用**源码守卫**钉住判据的**存在性与形状** ★
//	★ ⇒ ★ 这是本仓既有范式（★ 例：cmd/gateway/auto_route_wiring_guard_test.go ★）
//	★ ⇒ ★ 且它**不受 DB 夹具改动影响** ⇒ ★ 更稳 ★

import (
	"os"
	"strings"
	"testing"
)

// providersSource 读 admin/providers.go 的源码（★ 源码守卫用 ★）。
func providersSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("providers.go")
	if err != nil {
		t.Fatalf("读 providers.go: %v", err)
	}
	return string(b)
}

// TestProviderBaseURLWriteIsNotBestEffort 钉住：★ 真源写 base_url **必须检查错误** ★
//
// ★ ★★ 变异自证（★ 本门有牙的证明 ★）★★：
//
//	★ 把 `if _, err := h.providerWriteFace().Exec(...); err != nil { ...; return }`
//	  改回 `//nolint:errcheck` 的 best-effort 形态 ⇒ ★ 本门 FAIL ★
func TestProviderBaseURLWriteIsNotBestEffort(t *testing.T) {
	text := providersSource(t)

	// ★ 定位「改 base_url」的那一段 ★
	const marker = "UPDATE providers SET base_url"
	idx := strings.Index(text, marker)
	if idx < 0 {
		t.Fatal("providers.go: 找不到 UPDATE providers SET base_url（★ 判据位置变了 ⇒ ★ 请重新评估本门 ★）")
	}
	// ★ ★★ 取「**含 `if` 的那一行**」★★：
	//   ★ 语句本身跨行（★ `if ... {` 一行、★ 体内一行 ★）★
	//   ★ 而它的**上一行**可能只是注释 ⇒ ★ 上一行的读法不可靠 ★
	//   ★ ⇒ ★ 改为**向上找第一行含 `if` 且含 UPDATE 的行** ★
	stmt := ""
	for start := strings.LastIndex(text[:idx], "\n") + 1; start > 0; {
		lineEnd := strings.Index(text[start:], "\n")
		if lineEnd < 0 {
			lineEnd = len(text)
		}
		line := text[start : start+lineEnd]
		if strings.Contains(line, "if") && strings.Contains(line, "UPDATE providers SET base_url") {
			stmt = line
			break
		}
		prev := strings.LastIndex(text[:start-1], "\n") + 1
		if prev >= start {
			break
		}
		start = prev
	}
	if stmt == "" {
		t.Fatalf("providers.go: 找不到「改 base_url 的 if 语句」（★ 判据位置变了 ⇒ ★ 请重新评估本门 ★）")
	}

	// ★ ① 这条语句**必须**在 `if ... err != nil` 的守护下 ★
	if !strings.Contains(stmt, "err != nil") {
		t.Fatalf("★ 改 base_url 的语句没有被错误检查守护 ⇒ ★ 真源写失败会被静默吞掉 ★\n语句：\n%s", stmt)
	}
	// ★ ② 错误分支必须**返回**（★ 不许继续往下写派生副本 ★）
	//   ★ ⇒ ★ 判据取「该 if 语句的整个块」（★ 到配对的 `}` 为止 ★）
	block := providersIfBlock(text, idx)
	if !strings.Contains(block, "return") {
		t.Fatalf("★ 错误分支没有 return ⇒ ★ 会继续往下走、★ 把派生副本也写掉 ★\n块：\n%s", block)
	}
	// ★ ③ 这条语句**不许**再挂 `//nolint:errcheck`（★ 那是「故意吞掉」的标记 ★）
	if strings.Contains(stmt, "nolint:errcheck") {
		t.Fatalf("★ 改 base_url 的语句仍挂着 //nolint:errcheck ⇒ ★ 它被当成 best-effort 吞掉了 ★\n语句：\n%s", stmt)
	}
}

// providersIfBlock 从「含 UPDATE providers SET base_url 的那一行」起，
// 取出它所在的 **if 语句块**（★ 到配对的 `}` 为止 ★）。
//
// ★ ★★ 为什么需要它 ★★：
//
//	★ 判据「错误分支必须 return」**落在块内**（★ 不在同一行 ★）★
//	★ ⇒ ★ 只看单行会漏判 ⇒ ★ 必须取整块 ★
func providersIfBlock(text string, markerIdx int) string {
	lineStart := strings.LastIndex(text[:markerIdx], "\n") + 1
	// ★ 向上找含 `if` 的那一行的起点 ★
	blockStart := lineStart
	for {
		prev := strings.LastIndex(text[:blockStart-1], "\n") + 1
		line := text[prev : strings.Index(text[prev:], "\n")+prev]
		if strings.Contains(line, "if") && strings.Contains(line, "UPDATE providers SET base_url") {
			blockStart = prev
			break
		}
		if prev == 0 {
			break
		}
		blockStart = prev
	}
	// ★ 从块起点向下找配对的 `}`（★ 按花括号计数 ★）
	depth := 0
	started := false
	for i := blockStart; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
			started = true
		case '}':
			depth--
			if started && depth == 0 {
				return text[blockStart : i+1]
			}
		}
	}
	return text[blockStart:]
}

// TestProviderBaseURLWriteUsesCheckedFace 钉住：★ 写入走的是**受检的 DB 面** ★
//
// ★ ★★ 为什么单独一条 ★★：
//
//	★ 判据不能只靠「源码里有 err != nil」——★ 那是**可绕过的写法** ★
//	★（★ 比如把错误检查挪到别处、★ 或者写到一个不生效的变量上 ★）★
//	★ ⇒ ★ 追加一条「写入必须走 providerWriteFace()」⇒ ★ 窄面 + 检查两件都在 ★
//	★ ⇒ ★ 且窄面是**可单测注入**的（★ pgxmock 能注 ★）★
func TestProviderBaseURLWriteUsesCheckedFace(t *testing.T) {
	text := providersSource(t)

	const marker = "UPDATE providers SET base_url"
	idx := strings.Index(text, marker)
	if idx < 0 {
		t.Fatal("providers.go: 找不到 UPDATE providers SET base_url")
	}
	lineStart := strings.LastIndex(text[:idx], "\n") + 1
	stmt := text[lineStart : strings.Index(text[idx:], "\n")+idx]

	if !strings.Contains(stmt, "h.providerWriteFace().Exec") {
		t.Fatalf("★ 改 base_url 没有走 h.providerWriteFace() ⇒ ★ 单测无法注入、★ 且窄面契约可能已破 ★\n语句：\n%s", stmt)
	}
}

// TestProviderBaseURLWriteFailureSkipsEndpointSync 钉住**顺序**：
// ★ 真源写失败 ⇒ ★ **端点副本同步不得发生** ★
//
// ★ ★★ 判据用**代码顺序**表达 ★★：
//
//	★ 「写副本」的那行必须**排在**「写真源并检查错误」之后 ★
//	★ ⇒ ★ 而真源写失败时**已 return** ⇒ ★ 写不到写副本那行 ★
//	★ ⇒ ★ 这条比「跑起来看有没有打库」更直接、★ 且不依赖夹具 ★
func TestProviderBaseURLWriteFailureSkipsEndpointSync(t *testing.T) {
	text := providersSource(t)

	writeIdx := strings.Index(text, "UPDATE providers SET base_url")
	if writeIdx < 0 {
		t.Fatal("providers.go: 找不到 UPDATE providers SET base_url")
	}
	// ★ 端点副本同步的调用点 ★
	syncIdx := strings.Index(text, "h.syncLocalProviderEndpoint(ctx, id,")
	if syncIdx < 0 {
		t.Fatal("providers.go: 找不到 h.syncLocalProviderEndpoint(ctx, id, ...) 调用点")
	}
	if syncIdx < writeIdx {
		t.Fatalf("★ 端点副本同步排在真源写**之前** ⇒ ★ 真源写失败时副本已经被写了 ⇒ ★ 两份副本分叉 ★")
	}
}
