package main

import (
	"os"
	"strings"
	"testing"
)

// (2026-12-21 L445 轮 · 探测状态不更新根修)
//
// ★ 缺陷：URSM v2 **authoritative 模式**下 `credential_selfcheck_worker`
//   **从未被装配** ⇒ 定时凭据级自检整条链是死的。
//
// ★ 根因（site 结构）：
//
//	site 1（cmd/gateway/main.go ~:4869）
//	    if shouldStartNewProbeWorkers(selfCheckAPIKey) {
//	        A. credential_selfcheck   ← 自检在这里装配
//	        B. node_probe
//	    }
//	    ★ site 1 的外层前置是 `stateManager != nil`
//
//	authoritative 模式**按设计**没有 credentialstate.Manager
//	（启动日志："credentialstate.Manager disabled in URSM v2 authoritative mode"）
//	⇒ **整个 site 1 块不进**
//	⇒ authoritative 专属分支（~:5221）只补了 node_probe、**没补 selfcheck**
//
// ★ 生产实证（211，2026-12-21）：
//   · mode=authoritative
//   · `self_check_runs` 最后一行 **2026-12-02**（19 天前）
//   · 而 session 族 24h 窗口里**确实有 13 个凭据有错误**（selfcheck 的硬过滤
//     条件成立）⇒ 不是「没活干」，是「没人干」
//   · 容器启动日志 `CHECKPOINT: credential_selfcheck_worker started` **零命中**
//     而 `node_probe_worker started` 命中 ⇒ 分支缺口坐实
//
// ★ 为什么这条要锁住：node_probe 是**错误触发**的（只有业务失败才入队）；
//   selfcheck 是**唯一的定时**凭据级巡检 ⇒ 漏掉它意味着
//   「没有任何业务流量触发过」的凭据**永远不会被主动探测**。
//
// 本测试是**源码级门**（与仓内既有 site 门同款做法）：它读 main.go 源码，
// 断言 authoritative 分支里**必须**同时出现 selfcheck 与 node_probe 两套装配。

func TestAuthoritativeBranchWiresCredentialSelfcheckWorker(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("读 main.go 失败: %v", err)
	}
	text := string(src)

	// 定位 authoritative 专属分支的起点。
	// 判据：同时出现 ursmv2api.ModeAuthoritative 与 shouldStartNewProbeWorkers。
	anchor := "ursmV2Mgr.Mode() == ursmv2api.ModeAuthoritative && shouldStartNewProbeWorkers(selfCheckAPIKey)"
	idx := strings.Index(text, anchor)
	if idx < 0 {
		t.Fatalf("main.go 里找不到 authoritative 分支锚点 %q —— ★ 装配位置变了，本门失效，请人工复核", anchor)
	}

	// 取该分支往后的一段（到下一个同缩进的 else 之前）。
	// ★ 用 4 个 tab 的缩进作为分支体边界标记。
	body := text[idx:]
	end := strings.Index(body, "\n\t\t}")
	if end < 0 {
		end = len(body)
	}
	branch := body[:end]

	// ★ 断言 1：authoritative 分支必须装配 credential_selfcheck_worker。
	if !strings.Contains(branch, "NewCredentialSelfcheckWorker") {
		t.Fatalf("★ authoritative 分支**没有**装配 credential_selfcheck_worker —— " +
			"定时凭据自检在 authoritative 模式下整条链是死的（211 实测 self_check_runs 最后一行 2026-12-02）")
	}

	// ★ 断言 2：必须真的 Start（装配了但没启动 = 同样死）。
	if !strings.Contains(branch, "credentialSelfcheckWorker.Start(") {
		t.Fatalf("★ authoritative 分支装配了 credential_selfcheck_worker 但**没有调用 Start**")
	}

	// ★ 断言 3：node_probe 装配必须仍在（防本轮修复把既有路径弄丢）。
	if !strings.Contains(branch, "NewNodeProbeWorker") {
		t.Fatalf("★ authoritative 分支的 node_probe 装配消失 —— 既有路径被破坏")
	}

	// ★ 断言 4：strict-canary 豁免必须仍在（canary 作用域下不装是**有意**的）。
	if !strings.Contains(branch, "ursmV2Cfg.StrictCanary") {
		t.Fatalf("★ authoritative 分支缺 strict-canary 豁免 —— canary 作用域下会误装全量自检")
	}
}
