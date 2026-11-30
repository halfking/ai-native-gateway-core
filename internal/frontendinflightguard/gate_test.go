package frontendinflightguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。

// gate_test.go —— 「前端在途请求必须有代次守卫」门（★ 2026-12-01 12h 审计轮 F2 ★）
//
// ★★ **这道门立的是哪条规矩 ★★：
//
//	★ 模块级「在途请求表」的两个写点 —— ★ **写回缓存** 与 **删除在途条目** ——
//	  **都必须带代次令牌比对**（★ `?.token !== token` / `?.token === token` ★）。
//	★ 理由（★ 缺陷形态 ★）：
//	  ① 没有写回守卫 ⇒ ★ **清除后在途请求仍会把旧数据写回** ⇒ 被清的数据复活 ★
//	  ② 没有删除守卫 ⇒ ★ **旧请求的 finally 误删新请求的条目** ⇒ 在途去重被破坏 ★
//
// ★★ **负控是本门的牙齿 ★★：★
//	★ 判据恒绿 ⇒ 门形同虚设 ⇒ **比没有门更坏**（★ 给出「已覆盖」的假信号 ★）。
//	★ ⇒ 本文件用**变异夹具**逐条证明：★ 摘掉任一守卫 ⇒ 对应那一臂红。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/frontendinflightguard"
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

// TestGuardRepoIsGreen —— ★ 主判据：★ 真实仓上两处守卫都必须在位 ★。
func TestGuardRepoIsGreen(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendinflightguard.LoadTurnTitleSummary(root)
	if err != nil {
		t.Fatalf("LoadTurnTitleSummary: %v", err)
	}
	if v := frontendinflightguard.ScanTurnTitleSummary(src); len(v) > 0 {
		for _, x := range v {
			t.Errorf("★ 前端在途代次守卫门红：%s", x)
		}
		t.Fatalf("★ 前端在途代次守卫门红：%d 条违规（★ 见上 ★）", len(v))
	}
}

// TestGuardScansRealSources —— ★ 扫描面自证：★ 真实文件里**确实有**被检锚点 ★。
func TestGuardScansRealSources(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendinflightguard.LoadTurnTitleSummary(root)
	if err != nil {
		t.Fatalf("LoadTurnTitleSummary: %v", err)
	}
	for _, want := range []string{
		frontendinflightguard.WriteBackMarker,
		frontendinflightguard.InflightDeleteMarker,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("★ 扫描面失配：真实源文件里找不到 %q（★ 门会恒绿 ⇒ 必须当场红 ★）", want)
		}
	}
}

// TestGuardNegativeControlWriteBack —— ★★★ **负控①：摘掉写回守卫 ⇒ 必须红** ★★★
func TestGuardNegativeControlWriteBack(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendinflightguard.LoadTurnTitleSummary(root)
	if err != nil {
		t.Fatalf("LoadTurnTitleSummary: %v", err)
	}
	base := frontendinflightguard.ScanTurnTitleSummary(src)
	if len(base) != 0 {
		t.Fatalf("★ 基线本应零违规（★ 否则负控无从比较 ★）：%v", base)
	}

	mutated := strings.Replace(src, "?.token !== token", "?.token === token", 1)
	if mutated == src {
		t.Fatal("★ 变异未生效：源文件里没有写回守卫形态（★ 扫描面失配 ★）")
	}
	violations := frontendinflightguard.ScanTurnTitleSummary(mutated)
	if len(violations) == 0 {
		t.Fatal("★ 负控恒绿＝量具无牙：摘掉写回守卫后门必须红")
	}
	joined := ""
	for _, v := range violations {
		joined += v.Target + "|" + v.Reason + "\n"
	}
	if !strings.Contains(joined, "write-back") {
		t.Fatalf("★ 负控没点名 write-back 这一臂：\n%s", joined)
	}

	// 还原即绿。
	if v := frontendinflightguard.ScanTurnTitleSummary(src); len(v) != 0 {
		t.Fatalf("★ 还原后仍红（★ 变异未真正可逆 ★）：%v", v)
	}
}

// TestGuardNegativeControlInflightDelete —— ★★★ **负控②：摘掉删除守卫 ⇒ 必须红** ★★★
func TestGuardNegativeControlInflightDelete(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendinflightguard.LoadTurnTitleSummary(root)
	if err != nil {
		t.Fatalf("LoadTurnTitleSummary: %v", err)
	}
	base := frontendinflightguard.ScanTurnTitleSummary(src)
	if len(base) != 0 {
		t.Fatalf("★ 基线本应零违规（★ 否则负控无从比较 ★）：%v", base)
	}

	mutated := strings.Replace(src, "?.token === token", "?.token !== token", 1)
	if mutated == src {
		t.Fatal("★ 变异未生效：源文件里没有删除守卫形态（★ 扫描面失配 ★）")
	}
	violations := frontendinflightguard.ScanTurnTitleSummary(mutated)
	if len(violations) == 0 {
		t.Fatal("★ 负控恒绿＝量具无牙：摘掉删除守卫后门必须红")
	}
	joined := ""
	for _, v := range violations {
		joined += v.Target + "|" + v.Reason + "\n"
	}
	if !strings.Contains(joined, "inflight-delete") {
		t.Fatalf("★ 负控没点名 inflight-delete 这一臂：\n%s", joined)
	}

	// 还原即绿。
	if v := frontendinflightguard.ScanTurnTitleSummary(src); len(v) != 0 {
		t.Fatalf("★ 还原后仍红（★ 变异未真正可逆 ★）：%v", v)
	}
}

// TestGuardSyntheticFixture —— ★ 合成夹具：★ 一份「裸 promise、无守卫」的源码 ⇒ 必须红 ★
func TestGuardSyntheticFixture(t *testing.T) {
	fixture := `const pending = new Map<string, Promise<void>>()

export async function ensureTurnTitleSummary(sessionId: string): Promise<void> {
  const task = listSessionTurns(sessionId)
    .then((response) => {
      cache.set(sessionId, response)
    })
    .finally(() => {
      pending.delete(sessionId)
    })
  pending.set(sessionId, task)
  return task
}
`
	violations := frontendinflightguard.ScanTurnTitleSummary(fixture)
	if len(violations) != 2 {
		t.Fatalf("★ 合成夹具应报 2 条违规（★ 写回 ＋ 删除各一条 ★），实得 %d：%v", len(violations), violations)
	}
}
