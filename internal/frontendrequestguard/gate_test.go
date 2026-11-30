package frontendrequestguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。

// gate_test.go —— 「前端请求必须有超时上限」门（★ 2026-12-01 12h 审计轮 F1 ★）
//
// ★★ **这道门立的是哪条规矩 ★★：
//
//	★ 凡是**走前端并发闸门**（`acquireSlot` / `releaseSlot`）的请求函数，
//	  **必须装上可清理的超时截止装置**（★ `withRequestDeadline` ★）。
//	★ 理由（★ 缺陷形态 ★）：★ 没有超时 ⇒ ★ **停滞连接 ⇒ fetch 永不 settle**
//	  ⇒ ★ `finally` 永不执行 ⇒ ★ **并发槽永不归还** ★
//	  ⇒ ★ `MAX_SAME_ORIGIN_CONCURRENCY = 4` ⇒ ★ **4 个停滞请求即令整个前端
//	  API 层永久卡死** ★
//	  ⇒ ★ 同时，★ 依赖「promise 必 settle」才成立的那些**模块级容器上界**
//	  （★ 如 L209 豁免账本里的 `pending` 条目 ★）也一并失效 ★
//
// ★★ **负控是本门的牙齿 ★★：★
//	★ 判据恒绿 ⇒ 门形同虚设 ⇒ **比没有门更坏**（★ 给出「已覆盖」的假信号 ★）。
//	★ ⇒ 本文件用**变异夹具**证明：★ 把截止装置摘掉 ⇒ 红；★ 还原 ⇒ 绿。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/frontendrequestguard"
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

// TestGuardRepoIsGreen —— ★ 主判据：★ 真实仓上不得有「无超时上限」的请求函数 ★。
//
// ★★★ **这条是「真实读数」★★★：★ 它跑在**真实前端源码**上 ⇒ ⇒
//
//	★ 任何把超时摘掉的改动 ⇒ ⇒ **当场红** ★★。
func TestGuardRepoIsGreen(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendrequestguard.LoadCoreTS(root)
	if err != nil {
		t.Fatalf("LoadCoreTS: %v", err)
	}
	if v := frontendrequestguard.ScanCoreTS(src); len(v) > 0 {
		for _, x := range v {
			t.Errorf("★ 前端请求超时门红：%s", x)
		}
		t.Fatalf("★ 前端请求超时门红：%d 条违规（★ 见上 ★）", len(v))
	}
}

// TestGuardScansRealSources —— ★ 扫描面自证：★ 真实文件里**确实有**被检目标 ★
//
// ★ 防止「扫描面失配 ⇒ 门恒绿」⇒ ★ 若哪天 `req` 改了签名（★ 特征串失配 ★）
// ⇒ 门必须**当场红**（★ 而不是安静地什么都不检 ★）。
func TestGuardScansRealSources(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendrequestguard.LoadCoreTS(root)
	if err != nil {
		t.Fatalf("LoadCoreTS: %v", err)
	}
	for _, want := range []string{
		frontendrequestguard.ReqFuncHeader,
		frontendrequestguard.ThrottledFetchFuncHeader,
		frontendrequestguard.DefaultTimeoutConst,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("★ 扫描面失配：真实源文件里找不到 %q（★ 门会恒绿 ⇒ 必须当场红 ★）", want)
		}
	}
}

// TestGuardNegativeControl —— ★★★ **负控是本门的牙齿** ★★★
//
// ★ 变异：★ 把「装截止装置」的那一调用**换名**（★ 等价于摘掉超时 ★）
//
//	⇒ 门**必须红**（★ 且必须点名 `req` 与 `throttledFetch` 两个目标 ★）
//
// ★ 还原：★ 变异体扫描结果必须**多于**原始结果（★ 证明红是变异带来的 ★）。
func TestGuardNegativeControl(t *testing.T) {
	root := repoRoot(t)
	src, err := frontendrequestguard.LoadCoreTS(root)
	if err != nil {
		t.Fatalf("LoadCoreTS: %v", err)
	}
	base := frontendrequestguard.ScanCoreTS(src)
	if len(base) != 0 {
		t.Fatalf("★ 基线本应零违规（★ 否则负控无从比较 ★）：%v", base)
	}

	// 变异：把 `withRequestDeadline(` 的调用换成别的名字（★ 连同定义一起换 ★）。
	mutated := strings.ReplaceAll(src, "withRequestDeadline(", "withoutRequestDeadline(")
	if mutated == src {
		t.Fatal("★ 变异未生效：源文件里没有 `withRequestDeadline(`（★ 扫描面失配 ★）")
	}
	violations := frontendrequestguard.ScanCoreTS(mutated)
	if len(violations) == 0 {
		t.Fatal("★ 负控恒绿＝量具无牙：摘掉超时装置后门必须红")
	}

	// 必须点名两个受检函数（★ 只红一个 ⇒ 覆盖面不全 ★）。
	joined := ""
	for _, v := range violations {
		joined += v.Target + "|" + v.Reason + "\n"
	}
	for _, want := range []string{"req", "throttledFetch"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("★ 负控没点名 %q（★ 覆盖面不全 ★）：\n%s", want, joined)
		}
	}

	// 还原即绿（★ 证明红是变异带来的，而不是恒红 ★）。
	if v := frontendrequestguard.ScanCoreTS(src); len(v) != 0 {
		t.Fatalf("★ 还原后仍红（★ 变异未真正可逆 ★）：%v", v)
	}
}

// TestGuardSyntheticFixture —— ★ 合成夹具：★ 一份「完全没有超时」的源码 ⇒ 必须红 ★
//
// ★ 与变异负控互补：★ 变异负控证明「摘掉调用会红」，★ 本条证明
// 「**从零写一份没有超时的实现**也会红」（★ ⇒ 门不是只认某一份源码的形状 ★）。
func TestGuardSyntheticFixture(t *testing.T) {
	fixture := `export const BASE = ''

export async function req<T>(method: string, path: string): Promise<T> {
  await acquireSlot()
  const r = await fetch(BASE + path, { method })
  releaseSlot()
  return (await r.json()) as T
}

export function throttledFetch(input: RequestInfo | URL): Promise<Response> {
  return (async () => {
    await acquireSlot()
    const r = await fetch(input)
    releaseSlot()
    return r
  })()
}
`
	violations := frontendrequestguard.ScanCoreTS(fixture)
	if len(violations) == 0 {
		t.Fatal("★ 合成夹具恒绿＝量具无牙：一份完全没有超时的实现必须报红")
	}
	joined := ""
	for _, v := range violations {
		joined += v.Target + "|" + v.Reason + "\n"
	}
	for _, want := range []string{"req", "throttledFetch", frontendrequestguard.DefaultTimeoutConst} {
		if !strings.Contains(joined, want) {
			t.Fatalf("★ 合成夹具没点名 %q：\n%s", want, joined)
		}
	}
}
