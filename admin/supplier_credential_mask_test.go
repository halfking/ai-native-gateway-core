// supplier_credential_mask_test.go — 供应商凭据「管理面掩码」与「审计面脱敏」
// 两套机制的验收对拍。
//
// ★ 背景（2026-12-28 供应商凭据统一测试验收缺口审计）★：
//
// 　报告把「Mask」当成**一套**机制，实际项目里有**两套独立**的：
//
//	① 管理面掩码 `admin.maskAPIKey`（admin/crypto.go）——
//	  凭据列表回显用，形态是「前 4 字符 + "..." + 后 4 字符」。
//	  ⇒ 它**不认识**任何供应商前缀，对所有 key 一视同仁。
//
//	② 审计面脱敏 `domains/secretmask.MaskSecrets` ——
//	  摘要输入 / 审计环自由文本用，形态是「整条换成 [REDACTED]」。
//	  ⇒ 它**按厂商前缀**分规则，命中即整条遮。
//
// 　两者的**安全属性完全不同**：
//
//	① 是「部分可逆」（前 4 + 后 4 可见），
//	② 是「整条不可逆」（只剩占位符）。
//
// 　⇒ 本文件把它们分开验收，并额外对拍「同一把 key 在两个面上的遮蔽结果」。
//
// ★ 为什么必须新增这些断言 ★：
//
//	`maskAPIKey` 在本轮之前**零测试覆盖**（全仓 `grep maskAPIKey --include=*_test.go`
//	命中 0），所以「Mask 操作验收状态 = ⚠️ 未验收」不是保守估计，而是事实。
package admin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

// supplierCredentialShape 描述一个供应商凭据的**公开形态**样本。
//
// ★ 这些是**厂商公开文档的格式**，不是真实凭据 ★
// 　（不访问真实供应商、不含任何真实密钥；长度按公开格式的下界取，
// 　以便 secretmask 的下界阈值能够命中）。
type supplierCredentialShape struct {
	// code 是 provider_catalog.code。
	code string
	// label 是人类可读的供应商名。
	label string
	// key 是该供应商凭据的形态样本。
	key string
	// tier 是 catalog 分层（tier1/tier2/local/restricted）。
	tier string
	// prefix 是该厂商凭据的**公开固定前缀**（空串＝无固定前缀）。
	//
	// ★ 口径 ★：有固定前缀 ⇒ 遮蔽是**必须**（漏遮就是漏洞）；
	// 无固定前缀 ⇒ 命中与否取决于通用规则，**不构成承诺**。
	prefix string
	// placeholderOnly 标记这是**本地供应商的占位符**而非真实凭据
	// （见 admin/provider_credential.go:70-76：local 供应商允许
	//  空 api_key，系统写入占位密钥）⇒ **不要求**被遮蔽。
	placeholderOnly bool
}

// supplierCredentialShapes 是**已核实的 catalog 供应商凭据形态表**。
//
// ★ 数据来源与核实口径（2026-12-28 实测）★：
//
//	清单取自 `sql/schema/02-seed.sql` 的 `provider_catalog` 种子行
//	（唯一 code 共 40 个，见 TestSupplierCatalogShapesCoverEveryCatalogCode）。
//	凭据形态取自各厂商**公开格式**；没有公开固定前缀的供应商
//	（OpenAI 兼容代理、国内聚合商等）用 `sk-` 形态 —— 因为它们
//	**直接透传上游的 OpenAI 格式 key**。
//
// ★ 重要边界 ★：本表**不是**「哪些 key 必须被遮」的承诺清单 ——
//
//	secretmask 是**减漏**不是**止漏**（见该包注释）。本表只用于
//	**度量当前遮蔽面**，差集本身是**已登记的残余风险**。
var supplierCredentialShapes = []supplierCredentialShape{
	// ── tier2 海外官方/兼容 ──
	{code: "openai", label: "OpenAI", tier: "tier2", prefix: "sk-", key: "sk-proj-" + strings.Repeat("a", 48)},
	{code: "anthropic", label: "Anthropic", tier: "tier2", prefix: "sk-ant-", key: "sk-ant-" + strings.Repeat("b", 40)},
	{code: "azure-openai", label: "Azure OpenAI", tier: "tier2", prefix: "sk-", key: "sk-" + strings.Repeat("c", 32) + "azure01"},
	{code: "cohere", label: "Cohere", tier: "tier2", prefix: "co-", key: "co-" + strings.Repeat("d", 40)},
	{code: "google-gemini", label: "Google Gemini", tier: "tier2", prefix: "AIza", key: "AIza" + strings.Repeat("e", 39)},
	{code: "groq", label: "Groq", tier: "tier2", prefix: "gsk_", key: "gsk_" + strings.Repeat("f", 52)},
	{code: "mistral", label: "Mistral AI", tier: "tier2", prefix: "sk-", key: "sk-" + strings.Repeat("g", 32)},
	{code: "perplexity", label: "Perplexity AI", tier: "tier2", prefix: "pplx-", key: "pplx-" + strings.Repeat("h", 40)},
	{code: "xai", label: "xAI (Grok)", tier: "tier2", prefix: "xai-", key: "xai-" + strings.Repeat("i", 80)},
	{code: "nvidia", label: "NVIDIA NIM", tier: "tier2", prefix: "nvapi-", key: "nvapi-" + strings.Repeat("j", 40)},
	{code: "fireworks", label: "Fireworks AI", tier: "tier2", prefix: "fw_", key: "fw_" + strings.Repeat("k", 32)},
	{code: "together", label: "Together AI", tier: "tier2", prefix: "sk-", key: "sk-" + strings.Repeat("l", 32)},
	{code: "openrouter", label: "OpenRouter", tier: "tier2", prefix: "sk-or-v1-", key: "sk-or-v1-" + strings.Repeat("m", 64)},
	{code: "evol", label: "EvolAI 聚合代理", tier: "tier2", prefix: "sk-", key: "sk-" + strings.Repeat("n", 32)},
	{code: "xiaomi", label: "小米大模型", tier: "tier2", prefix: "sk-", key: "sk-" + strings.Repeat("o", 32)},

	// ── tier1 国内厂商（多为 OpenAI 兼容，透传上游 key 形态）──
	{code: "deepseek", label: "DeepSeek", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("p", 32)},
	{code: "moonshot", label: "Moonshot / Kimi", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("q", 32)},
	{code: "zhipu", label: "智谱AI", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("r", 32)},
	{code: "qwen", label: "阿里百炼", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("s", 32)},
	{code: "doubao", label: "豆包", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("t", 32)},
	{code: "minimax", label: "MiniMax", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("u", 32)},
	{code: "siliconflow", label: "硅基流动", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("v", 32)},
	{code: "sensenova", label: "商汤 SenseNova", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("w", 32)},
	{code: "baichuan", label: "百川 AI", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("x", 32)},
	{code: "stepfun", label: "阶跃星辰", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("y", 32)},
	{code: "yi", label: "零一万物", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("z", 32)},
	{code: "vapeur", label: "Vapeur AI", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("1", 32)},
	{code: "scnet", label: "SCNet", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("2", 32)},
	{code: "volcano-normal", label: "Volcano Ark", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("3", 32)},
	{code: "volcano-tokenplan", label: "Volcano Ark TokenPlan", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("4", 32)},
	{code: "volcengine-coding", label: "火山方舟 Coding", tier: "tier1", prefix: "sk-", key: "sk-" + strings.Repeat("5", 32)},

	// ── local 自托管（凭据是占位符，见 addCredential 的 local 分支）──
	{code: "ollama", label: "Ollama", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "llamacpp", label: "llama.cpp Server", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "lmstudio", label: "LM Studio", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "mlx", label: "Apple MLX Server", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "vllm", label: "vLLM Server", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "whisper-cpp", label: "whisper.cpp (fast)", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "whisper-cpp-large", label: "whisper.cpp (large)", tier: "local", placeholderOnly: true, key: "local-no-key"},
	{code: "macos-say", label: "macOS say TTS", tier: "local", placeholderOnly: true, key: "local-no-key"},

	// ── restricted ──
	{code: "github-copilot", label: "GitHub Copilot", tier: "restricted", prefix: "ghp_", key: "ghp_" + strings.Repeat("6", 36)},
}

// TestMaskAPIKeyNeverDisclosesFullCredential 是「管理面掩码」的正控：
// 任何供应商的凭据，回显形态都不得等于明文。
//
// ★ 口径 ★：管理面掩码的**契约**是「前 4 + "..." + 后 4」
// （admin/crypto.go:78 `maskAPIKey`）⇒ 它**有意**暴露首尾各 4 字符。
// 本断言钉的是**契约本身**：绝不能整条明文回显、绝不能空回显、
// 且**绝不能把短 key 暴露成半条**（≤12 字符必须整条遮成 "****"）。
func TestMaskAPIKeyNeverDisclosesFullCredential(t *testing.T) {
	for _, shape := range supplierCredentialShapes {
		t.Run(shape.code, func(t *testing.T) {
			masked := maskAPIKey(shape.key)

			if masked == shape.key {
				t.Fatalf("maskAPIKey returned the credential verbatim: %q", masked)
			}
			if masked == "" {
				t.Fatalf("maskAPIKey returned empty string for %s", shape.code)
			}
			if len(shape.key) <= 12 {
				if masked != "****" {
					t.Fatalf("short credential (%d chars) must be fully redacted, got %q", len(shape.key), masked)
				}
				return
			}
			// 长 key：必须恰好是「前 4 ... 后 4」。
			want := shape.key[:4] + "..." + shape.key[len(shape.key)-4:]
			if masked != want {
				t.Fatalf("masked form = %q, want %q", masked, want)
			}
		})
	}
}

// TestMaskAPIKeyRevealsAtMostEightCharacters 是「管理面掩码」的**信息量上限**
// 断言：任何长度下，掩码回显的**原文字符数**都不得超过 8 个字符位置
// （4 + 4），且不含中间连续片段。
//
// ★ 为什么单独钉这一条 ★：报告 §4.1 要求「断言脱敏后形态」。
// 上面那条钉了「精确形态」；这条钉了**更一般的性质**
// —— 即使将来有人改了拼接方式（比如改成前 4 + 后 8），
// 上面那条会红，而这条会**先**红 ⇒ 暴露面的**增长**会被立刻看见。
func TestMaskAPIKeyRevealsAtMostEightCharacters(t *testing.T) {
	for _, shape := range supplierCredentialShapes {
		t.Run(shape.code, func(t *testing.T) {
			masked := maskAPIKey(shape.key)
			// 掩码里出现的原文字符数（去掉 "..." 分隔符与 "****"）。
			revealed := strings.ReplaceAll(masked, "...", "")
			revealed = strings.ReplaceAll(revealed, "****", "")
			if len(revealed) > 8 {
				t.Fatalf("masked form discloses %d original characters (limit 8): %q", len(revealed), masked)
			}
		})
	}
}

// TestMaskSecretsCoversCatalogSupplierShapes 是「审计面脱敏」对
// **catalog 供应商形态**的覆盖度验收。
//
// ★ 三档口径 ★：
//
//	① **有公开固定前缀** ⇒ 遮蔽是**必须**。漏遮就是漏洞 ⇒ 失败即红。
//	   （本轮实测发现 5 个漏网：cohere `co-`／perplexity `pplx-`／
//	     xai `xai-`／nvidia `nvapi-`／fireworks `fw_` —— 见
//	     docs/audit/2026-12-28-供应商凭据统一测试验收缺口.md）
//
//	② **无公开固定前缀**（国内 OpenAI 兼容代理等）⇒ 命中与否取决于
//	   通用 `sk-` 规则，那是**规则碰巧覆盖**而非**供应商承诺**
//	   ⇒ 实测落账（t.Log），不硬断言。
//
//	③ **本地供应商占位符** ⇒ 不是真凭据（addCredential 在 local 分支
//	   写入占位密钥）⇒ **不要求**被遮蔽。
//
// ★ secretmask 是「减漏」不是「止漏」★（该包注释原文）——
// 　本测试**不**试图把 ① 变成对所有厂商形态的止漏承诺，
// 　它只保证**已登记在案的固定前缀**不回归。
func TestMaskSecretsCoversCatalogSupplierShapes(t *testing.T) {
	// supplierCredentialShapes 里 prefix 非空 ⇒ 属第 ① 档（必须遮）。
	for _, shape := range supplierCredentialShapes {
		t.Run(shape.code, func(t *testing.T) {
			if shape.placeholderOnly {
				// 第 ③ 档：本地占位符不是凭据，只验证它**不会**被误伤
				// 成奇怪的形态（即掩码函数对它要么原样、要么整条遮，
				// 不允许出现「半条」这种既不像原文也不像占位符的输出）。
				out := secretmask.MaskSecrets("key=" + shape.key)
				if out != "key="+shape.key && !strings.Contains(out, secretmask.Placeholder) {
					t.Fatalf("local placeholder produced a partial mask: %q", out)
				}
				return
			}

			out := secretmask.MaskSecrets("key=" + shape.key)

			if shape.prefix == "" {
				// 第 ② 档：无固定前缀 ⇒ 实测落账。
				t.Logf("no-fixed-prefix supplier %s: %q -> %q", shape.code, shape.key[:4]+"...", out)
				return
			}

			// 第 ① 档：有公开固定前缀 ⇒ 必须**整条**遮成占位符。
			if !strings.Contains(out, secretmask.Placeholder) {
				t.Fatalf("%s credential (prefix %q) not replaced by placeholder: %s",
					shape.code, shape.prefix, out)
			}
			// 整条遮 ⇒ 前缀也不能残留。
			if strings.Contains(out, shape.prefix) {
				t.Fatalf("%s credential prefix %q survived audit-plane mask: %s",
					shape.code, shape.prefix, out)
			}
		})
	}
}

// TestManagementMaskAndAuditMaskDifferIsDocumented 钉住两套掩码的
// **差异契约**：同一把 key，管理面回显首尾各 4，审计面整条遮。
//
// ★ 为什么需要这条 ★：如果哪天有人把两套机制「统一」成同一套，
// 那么**管理面会变严**（不再暴露首尾）或**审计面会变松**（开始暴露首尾）。
// 两种改动都有安全含义，但都会**静默改变**既有行为 ⇒ 必须显式钉住。
func TestManagementMaskAndAuditMaskDifferIsDocumented(t *testing.T) {
	const key = "sk-proj-" + "0123456789abcdef0123456789abcdef0123456789abcdef"

	management := maskAPIKey(key)
	audit := secretmask.MaskSecrets("key=" + key)

	// 管理面：暴露首尾，但仍是「部分可逆」。
	if !strings.HasPrefix(management, "sk-p") {
		t.Fatalf("management mask should expose the 4-char prefix, got %q", management)
	}
	if !strings.Contains(management, "...") {
		t.Fatalf("management mask should use the '...' separator, got %q", management)
	}

	// 审计面：整条遮，且**不暴露任何原文字符**。
	if !strings.Contains(audit, secretmask.Placeholder) {
		t.Fatalf("audit mask should replace with placeholder, got %q", audit)
	}
	// 审计面输出里除占位符外，不得残留任何一段 ≥4 位的原始 key 片段。
	residual := strings.ReplaceAll(audit, secretmask.Placeholder, "")
	residual = strings.ReplaceAll(residual, "key=", "")
	if len(residual) >= 4 {
		t.Fatalf("audit mask leaked %d original characters: %q", len(residual), audit)
	}
}

// TestSupplierCredentialShapesCoverEveryCatalogCode 是**清单完整性**对拍：
// 本文件的供应商形态表必须覆盖 `sql/schema/02-seed.sql` 里
// `provider_catalog` 的**每一个** code。
//
// ★ 为什么必须有这条 ★：审计报告 §2.1 的验收矩阵只列了 7 个供应商，
//
//	而 catalog 实际有 **40** 个（实测）。若形态表跟着报告写，
//	那 33 个没被列出来的供应商就**永远不会**进入遮蔽验收面
//	⇒ ⇒ 「secretmask 规则全覆盖」这句话就失去意义。
//	⇒ 本门把「清单」钉在**真源**（seed SQL）上，而不是钉在报告上。
//
// ★ 口径 ★：这是**清单**门（漏一个就红），不是**遮蔽**门
//
//	（某个供应商的 key 形态当前没被遮住，由上面那条负责红）。
func TestSupplierCredentialShapesCoverEveryCatalogCode(t *testing.T) {
	seedPath := filepath.Join("..", "sql", "schema", "02-seed.sql")
	raw, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("read catalog seed: %v", err)
	}

	// 解析 provider_catalog 的 INSERT 行，取每行第一个字段（code）。
	// 口径与 provider/catalog/contract_test.go 的 parsePositionalInserts
	// 一致（那里解析列序；这里只要 code，故取首个单引号字段）。
	catalogCodes := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "INSERT INTO public.provider_catalog VALUES") {
			continue
		}
		// 形如：VALUES ('code', 'tier', 'Name', ...) ⇒ 取 VALUES 之后的
		// 第一个单引号包裹的字段。
		afterValues := trimmed[strings.Index(trimmed, "VALUES")+len("VALUES "):]
		open := strings.Index(afterValues, "'")
		if open < 0 {
			continue
		}
		afterOpen := afterValues[open+1:]
		closeIdx := strings.Index(afterOpen, "'")
		if closeIdx < 0 {
			continue
		}
		catalogCodes[afterOpen[:closeIdx]] = true
	}

	if len(catalogCodes) == 0 {
		t.Fatalf("parsed 0 provider_catalog codes from %s — the parse is broken, not the catalog", seedPath)
	}

	covered := map[string]bool{}
	for _, shape := range supplierCredentialShapes {
		if covered[shape.code] {
			t.Fatalf("duplicate supplier code in shape table: %s", shape.code)
		}
		covered[shape.code] = true
	}

	for code := range catalogCodes {
		if !covered[code] {
			t.Errorf("catalog supplier %q has no entry in supplierCredentialShapes — "+
				"it would be absent from the credential-masking acceptance surface", code)
		}
	}

	// 形态表里不得有 catalog 里**不存在**的 code（否则是在验收幽灵供应商）。
	for _, shape := range supplierCredentialShapes {
		if !catalogCodes[shape.code] {
			t.Errorf("shape table references %q which is not in provider_catalog", shape.code)
		}
	}

	t.Logf("catalog suppliers=%d covered=%d", len(catalogCodes), len(covered))
}
