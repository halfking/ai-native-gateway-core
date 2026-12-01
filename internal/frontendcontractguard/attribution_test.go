package frontendcontractguard

// attribution_test.go —— ★ C11 归属核对的**包内负控**（★ L227 轮 ★）。
//
// ★★★ **★ 为什么这条要写在**包内**、★ 而不是 `gate_test.go`（★ `_test` 包 ★）★★★：
//
//	★ C11 的「登记表」是**包级变量**（★ `endpointContracts` ★）⇒ ★ 外部包改不动 ★
//	★ ⇒ ★ 而**改 Go 源码文件**来测「登记的文件写错了」⇒ ★ 会**连带**弄坏别的判据 ★
//	★   （★ C9 会因提取失败而红、★ C11 的「没归属」子判据也会红 ★）★
//	★ ⇒ ★ 负控就**没法断言「恰好红这一条」** ⇒ ★ **负控失灵** ★
//	★ ⇒ ⇒ ★ 所以：★ 把「检查哪份登记」做成**参数**（★ `checkEndpointAttributionOf` ★）★
//	★   ⇒ ★ 包内测试可以喂一份**只错在文件这一处**的登记 ⇒ ★ **可精确断言** ★★

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRootOf 找仓根（★ 往上有 go.mod 的那一层 ★）。
func repoRootOf(t *testing.T) string {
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

// TestC11RegisteredFileMustDeclareFunc —— ★ C11 新子判据的负控 ★。
//
// ★★★ **★ 这条负控守的是什么（★ 一个真实的假绿口子 ★）★★★：
//
//	★ 子判据④「★ 登记的文件必须真的声明这个函数 ★」★
//	★ ⇒ ★ 它防的是「★ 函数名写对了、★ 但**文件**写错了 ★」这种登记 ★
//	★ ⇒ ★ 没有它 ⇒ ★ 归属核对会拿**同名方法**去比（★ `sourceServesRoute` 认的是**函数名** ★）★
//	★   ⇒ ★ 文件错了也照样判「已归属」⇒ ★ **假绿** ★
//
// ★★★ **★ 怎么造出这个错（★ 只错一处、★ 其余全对 ★）★★★：
//
//	★ 拿 `memora-status` 这条登记（★ `admin/memora_handlers.go#handleMemoraStatus` ★）★
//	★ ⇒ ★ 只把**文件**换成同包的 `admin/handler.go`（★ 路由注册文件、★ **不声明**那个函数 ★）★
//	★ ⇒ ★ 函数名不变 ⇒ ★ **归属仍然成立**（★ 不触发「没归属」子判据 ★）★
//	★ ⇒ ★ 路径不变 ⇒ ★ **不触发**「路径不存在」子判据 ★
//	★ ⇒ ★ 所以**唯一**该红的就是新子判据④ ⇒ ★ 可精确断言 ★★
func TestC11RegisteredFileMustDeclareFunc(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)

	// ★ 基线：★ 真登记表必须**零违规**（★ 否则「恰好红一条」无从谈起 ★）。
	base, err := r.checkEndpointAttributionOf(endpointContracts)
	if err != nil {
		t.Fatalf("C11 基线: %v", err)
	}
	if len(base) != 0 {
		t.Fatalf("★ C11 基线不绿（★ %d 条 ★）：%v", len(base), base)
	}

	// ★ 造一份「只错在文件」的登记 ★。
	// ★ ★★ **深拷贝（★ 而非浅拷贝 ★）**：★ 浅拷贝会让**嵌套切片的底层数组**仍是全局那块 ★
	// ★ ⇒ ★ 负控一改、★ 全局登记表就被改掉 ⇒ ★ **后面的测试读到脏登记** ★
	// ★ ⇒ ⇒ ★ **本轮真的踩到过这个坑**（★ 首跑红、★ 次跑绿 ★）⇒ ★ 这里也换成深拷贝 ★
	snapshot := cloneContracts(endpointContracts)
	doctored := cloneContracts(endpointContracts)
	patched := 0
	for i := range doctored {
		if doctored[i].ID != "memora-status" {
			continue
		}
		doctored[i].GoSources = []goSource{{
			File: FileGoAdminHandler, // ★ `admin/handler.go` ⇒ ★ **不声明** `handleMemoraStatus` ★
			Func: "handleMemoraStatus",
		}}
		patched++
	}
	if patched != 1 {
		t.Fatalf("★ 找不到 `memora-status` 这条登记（★ 改了就 %d 处 ★）", patched)
	}

	vs, err := r.checkEndpointAttributionOf(doctored)
	if err != nil {
		t.Fatalf("C11（改坏后）: %v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望**恰好 1 条**违规、★ 实际 %d 条：%v", len(vs), vs)
	}
	if vs[0].CheckID != CheckEndpointAttribution {
		t.Fatalf("★ 负控不精确：★ 期望 %s、★ 实际 %s", CheckEndpointAttribution, vs[0].CheckID)
	}
	if !strings.Contains(vs[0].Detail, "没有声明这个函数") {
		t.Fatalf("★ 负控失灵：★ 违规不是新子判据④（★ 「登记的文件没声明这个函数」★）：%s", vs[0].Detail)
	}
	t.Logf("★ 负控命中：%s", vs[0])

	// ★ ★★ 守门：★ 负控**不许污染全局登记表**（★ 浅拷贝共享底层数组 ★）★★
	assertRegistryIntact(t, snapshot)

	// ★ 还原：★ 改回正确的文件 ⇒ ★ 必须**重新变绿**（★ 证明红是「改动引起」的 ★）。
	doctored2 := cloneContracts(endpointContracts)
	for i := range doctored2 {
		if doctored2[i].ID == "memora-status" {
			doctored2[i].GoSources = []goSource{{
				File: FileGoMemoraHandlers,
				Func: "handleMemoraStatus",
			}}
		}
	}
	vs2, err := r.checkEndpointAttributionOf(doctored2)
	if err != nil {
		t.Fatalf("C11（还原后）: %v", err)
	}
	if len(vs2) != 0 {
		t.Fatalf("★ 还原后仍有违规：%v", vs2)
	}
}
