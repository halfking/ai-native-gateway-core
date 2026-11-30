package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// frontend_op_contract_gate_test.go —— 「前端按后端 op 文案分支的依赖点」的门
// （★ 2026-11-30 · L203 轮 · ★★ W-4 读超时收口轮的**契约面**核查 ★★）。
//
// # 这道门补的是哪块缺口（★ 一条**被高估的风险**的固化）
//
// ★ W-4 把「读超时 ⇒ 503」接到了统一 500 收口 helper 上 ⇒ ⇒ ★★ **响应体的
// ★★ 状态码变了**（★ 500 ⇒ 503）⇒ ⇒ ★★ 「前端有没有按【状态码】或【op 文案】
// ★★ 分支的地方？」这个问题**必须**有答案 ⇒ ⇒ ★★ **否则一次静默的前端回归
// ★★ 就可能上线** ★★。
//
// ★ ★★ 本轮实测的结论（★ 这就是本门要固化的事实）★★：★★
// ★ ① **前端按后端 op 文案分支的全部点只有两处**（★ `web-mobile/src/api/
// ★    userUsageStats.ts`：★ `detail === 'user not found'` ／
// ★ ★ `detail === 'lookup user failed'`）⇒ ⇒ ★★ **而它们用的 op 既不是**那
// ★ ★ 9 个多态 op 之一（★ ★★ `'lookup failed'` ≠ `'lookup user failed'` ★★）★★
// ★ ② 前端有一处 `statusCode === 500` 分支（★ `AnnotationsView.vue`）★ ★★
// ★ ★★ **它依赖的端点没有服务端 ctx 预算**（★ 只用 `r.Context()`）⇒ ⇒ ★★
// ★ ★★ ⇒ **读超时不可能发生** ⇒ ⇒ ★★ ⇒ **500 的实际触发是业务失败**（★
// ★ ★★ err 链无 ctx 哨兵）⇒ ⇒ ★★ ⇒ **仍落 500** ⇒ ⇒ ★★ ⇒ **前端分支语义不变** ★★
// ★ ③ 前端的几处 `status === 503` 分支对应的是后端**写死的「not wired」信号**
// ★    （★ 如 `writeError(w, 503, "connection registry not wired")`）⇒ ⇒ ★★
// ★ ★★ ⇒ **与 ctx 超时无关** ⇒ ⇒ ★★ ⇒ **本轮不产生新的 503** ⇒ ⇒ ★★ ⇒ **不影响** ★★
//
// ★ ⇒ ⇒ ★★ **⇒ 本门钉住「那两处真实依赖的 op 文案不许变」**（★ ★★ 变文案
// ★ ★★ ⇒ 前端那两个判定函数立刻失效 ⇒ ★★ **⇒ 必须同步改前端** ⇒ ★★
// ★ ★★ ⇒ 本门让它**当场红**）★★
//
// # 判据（★ 两条）
//
//	G1 ★ **依赖点存在**：★ 前端那两处依赖必须**仍在**（★ 若前端改掉了，★ 本门
//	   应当提示「可以放宽后端约束」⇒ ★★ 但**默认仍按「依赖存在」处理** ⇒ ★
//	   ★★ 只报**事实变化**（★ 依赖点消失 ⇒ ★ 说明契约面变了，★ **需要人看一眼**）★★
//	G2 ★ **后端 op 文案与前端依赖**逐字一致：★ ★★ **这是真正的判据** ★★
//	   ⇒ ★ 后端那两处 op 字面量必须与前端常量**逐字相同** ⇒ ⇒ ★
//	   ⇒ ★ 任何一侧单方面改文案 ⇒ ⇒ ★ 门当场红。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// w4fFrontendDep 是「前端按后端 op 文案分支」的真实依赖点。
//
// ★ ★★ **这张表是本轮的实测结果，★ 不是猜的**（★ 见文件头的三段实测）★★
// ★ ★★ **每一条都必须与后端逐字一致** ⇒ ⇒ ★ 任一侧单方面改文案 ⇒ 门当场红 ★★。
var w4fFrontendDep = []struct {
	frontendFile string
	frontendRE   string
	backendFile  string
	backendOp    string
}{
	{
		frontendFile: "web-mobile/src/api/userUsageStats.ts",
		frontendRE:   `detail === 'user not found'`,
		backendFile:  "admin/user_usage_stats.go",
		backendOp:    `"user not found"`,
	},
	{
		frontendFile: "web-mobile/src/api/userUsageStats.ts",
		frontendRE:   `detail === 'lookup user failed'`,
		backendFile:  "admin/user_usage_stats.go",
		backendOp:    `"lookup user failed"`,
	},
}

// TestFrontendOpContract_DependenciesExist —— G1：依赖点存在性。
//
// ★ ★★ **为什么要报「依赖点不见了」**：★★
// ★ 若前端把那两处判定改掉 ⇒ ★★ 那「后端 op 文案不能动」这个约束**就松了** ⇒
// ★★ ⇒ ★ 这是**契约面的变化**，★ **不该被静默放过** ⇒ ⇒ ★ 门**报出来**
// ★★ （★ ★★ 但**不判红** —— ★★ 因为它**不一定是坏事** ⇒ ★★ ⇒ ★ 门只报告
// ★★ ⇒让人看一眼 ★★）。
func TestFrontendOpContract_DependenciesExist(t *testing.T) {
	root := w4fRepoRoot(t)
	for _, dep := range w4fFrontendDep {
		path := filepath.Join(root, filepath.FromSlash(dep.frontendFile))
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("读前端文件失败（★ %s）：%v", dep.frontendFile, err)
			continue
		}
		if !regexp.MustCompile(regexp.QuoteMeta(dep.frontendRE)).Match(raw) {
			t.Logf("★ ★ 前端依赖点已不见：★ %s 里不再有 `%s` ⇒ ★★ "+
				"★ ⇒ 「后端 op 文案不能动」这个约束**可能已松** ⇒ ★★ "+
				"★ ⇒ **契约面变了，★ 请人看一眼**（★ 本门**不判红** —— ★★ "+
				"★ 因为它不一定是坏事）★★",
				dep.frontendFile, dep.frontendRE)
		}
	}
}

// TestFrontendOpContract_BackendMatchesFrontend —— G2：两侧逐字一致。
func TestFrontendOpContract_BackendMatchesFrontend(t *testing.T) {
	root := w4fRepoRoot(t)
	for _, dep := range w4fFrontendDep {
		fePath := filepath.Join(root, filepath.FromSlash(dep.frontendFile))
		bePath := filepath.Join(root, filepath.FromSlash(dep.backendFile))
		feRaw, err := os.ReadFile(fePath)
		if err != nil {
			t.Errorf("读前端文件失败（★ %s）：%v", dep.frontendFile, err)
			continue
		}
		beRaw, err := os.ReadFile(bePath)
		if err != nil {
			t.Errorf("读后端文件失败（★ %s）：%v", dep.backendFile, err)
			continue
		}
		// ★ 前端那一侧必须仍按这个文案分支
		if !regexp.MustCompile(regexp.QuoteMeta(dep.frontendRE)).Match(feRaw) {
			continue // ★ 依赖点已不见 ⇒ ★ 由 G1 报告 ⇒ ★ 这里不重复判
		}
		// ★ 后端这一侧必须仍产出这个文案
		if !strings.Contains(string(beRaw), dep.backendOp) {
			t.Errorf("★ ★★ 前后端 op 文案**不一致**（★ 契约面破了）★★\n"+
				"★ 前端 %s 仍按 `%s` 分支\n"+
				"★ 后端 %s 里已**找不到** `%s` ⇒ ★★ ⇒ 前端那个判定会**永远不成立** ⇒ ★★\n"+
				"★ 修法：★ 要么后端恢复该文案，★ 要么**同步改前端**（★ 二者必须一起动）★★",
				dep.frontendFile, dep.frontendRE, dep.backendFile, dep.backendOp)
		}
	}
}

// w4fRepoRoot 定位仓根。
func w4fRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	for i := 0; i < 4; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}
