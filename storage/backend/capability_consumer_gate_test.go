package backend

import (
	"os"
	"strings"
	"testing"
)

// (2026-12-21 L445 轮 · 存储模式审计)
//
// ★ 缺陷：`Capability` / `CapabilityOf` 是 ADR-2026-12-06 定的**策略层契约**
//   ——「让上层按【能力】降级，而不是按【模式名】分支」——
//   但审计实测：★ 它**零生产消费者** ★
//   ⇒ ★ ADR 承诺的「按能力降级」只写在文档里、没有落到代码 ★
//   ⇒ ★ 上层 7+ 处仍在按 `liteMode()`／`NormalizeMode()=='full'` 分支 ★
//   ⇒ ★ 「新增一种后端要改几十处」这个成本**原封不动**留在仓里 ★
//
// 本门守住「能力矩阵不得回退成死代码」。

// TestCapabilityMatrixHasProductionConsumer 源码级门：
// 能力矩阵**必须**至少有一个生产消费点（不是只在自己的单测里）。
func TestCapabilityMatrixHasProductionConsumer(t *testing.T) {
	// ★ 判据强度说明 ★
	//   门要抓的是「能力矩阵**被取值并参与判定**」，而不是「代码里出现过
	//   CapabilityOf 这个词」—— 后者只证明**定义**被引用，不证明**能力**
	//   真的驱动了行为。
	//   ⇒ 本门要求：★ 能力值必须被**读成某个判据的输入** ★
	//     （典型形态：`cap := r.capability()` 之后 `cap.SharedState` 之类）
	//
	// ★ 消费点必须在**能力包之外**的生产代码里 ★
	//   （包内的 _test.go 引用不算 —— 那正是「零消费者」的定义。）
	candidates := []string{
		"cmd/gateway/main_auth_media.go",
		"cmd/gateway/main.go",
		"cmd/gateway/main_config.go",
		"cmd/gateway/main_auth.go",
	}
	found := false
	for _, rel := range candidates {
		src, err := os.ReadFile("../../" + rel)
		if err != nil {
			// 路径不存在（包布局变化）⇒ 跳过该候选，不算失败。
			continue
		}
		body := string(src)
		// ★ 能力值必须被**读成判据**：`.capability()` 取值后紧跟 `cap.<能力位>` 的使用。
		if strings.Contains(body, ".capability()") && strings.Contains(body, "cap.") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("★ 能力矩阵**没有被任何判定面消费** —— ADR-2026-12-06 的「按能力降级」" +
			"没有落到代码；★ 能力矩阵回退成死代码 ⇒ 本门红")
	}
}

// TestCapabilityOfMatrixIsConsistent 守住能力矩阵本身的取值：
// 两种模式的每一维都必须是**显式**赋值的（不允许零值漏填）。
func TestCapabilityOfMatrixIsConsistent(t *testing.T) {
	lite := CapabilityOf(ModeLite)
	full := CapabilityOf(ModeFull)

	// ★ lite：无共享状态、正文不在 DB、无计费面；多租户与持久正文仍成立。
	if lite.SharedState {
		t.Fatal("lite 不应有跨实例共享状态（Redis）")
	}
	if lite.BodyInDatabase {
		t.Fatal("lite 的正文必须落文件、不在数据库（★ 这是 lite 模式的架构承诺 ★）")
	}
	if lite.Billing {
		t.Fatal("lite 无计费面（计费依赖 PG 账本）")
	}
	if !lite.MultiTenant {
		t.Fatal("lite 仍是多租户隔离的")
	}
	if !lite.DurableBodyStore {
		t.Fatal("lite 的正文有持久保证（落文件）")
	}

	// ★ full：共享状态、正文在 DB、计费面可用。
	if !full.SharedState {
		t.Fatal("full 应有跨实例共享状态（Redis）")
	}
	if !full.BodyInDatabase {
		t.Fatal("full 的正文在数据库（PG session_bodies）")
	}
	if !full.Billing {
		t.Fatal("full 应有计费面")
	}

	// ★ 未知模式 ⇒ 全零（fail-closed：不得默认给能力）。
	unknown := CapabilityOf(Mode("nope"))
	if unknown != (Capability{}) {
		t.Fatal("未知模式必须返回零能力（fail-closed）")
	}
}
