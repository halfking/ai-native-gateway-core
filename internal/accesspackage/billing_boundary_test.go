package accesspackage

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/maas"
)

// ─────────────────────────────────────────────────────────────────────────────
// 计费边界守卫（2027-01-01 审计复核）
//
// 现状口径（docs/design/2026-12-21-balance-aware-routing-and-access-packages.md §4.3）：
//   - MaaS 钱包扣减的唯一来源是 model_credit_rates（maas_settings 全局基价为兜底）：
//     CalculateCredits / chargeTokensWithMultiplier → modelRateValues → SQL JOIN model_credit_rates，
//     扣减金额只由 token 用量、费率与峰谷倍率决定。
//   - 套餐价（FilterCandidates 回写到候选的 PriceIn/OutPer1M）只进入
//     AssignRequestCost → request_logs.cost_usd（telemetry / 路由成本维度），不参与钱包扣减。
//   - 套餐收费模型 Quote（基础费 + 包含额度 + 超额）尚未接入任何扣减链路。
//
// 这样当前不会出现「套餐 Quote + model_credit_rates」双重扣费。若后续把套餐扣费接入
// 钱包（通过 cents_per_credit 换算 credits），必须同时把 model_credit_rates 扣减从同一
// 请求上摘掉，并显式更新本守卫测试；下面的断言会在「悄悄接线」时变红。
// ─────────────────────────────────────────────────────────────────────────────

func billingBoundaryRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return root
}

func billingBoundaryGoFiles(t *testing.T, root string) []string {
	t.Helper()
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "vendor": true,
		"web": true, "web-mobile": true,
	}
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	return files
}

// TestBillingBoundary_PackagePricingNotWiredIntoWalletDebit pins that package
// pricing (accesspackage.Quote) has no production caller and that the wallet
// debit packages do not import accesspackage. Wiring Quote into deduction while
// model_credit_rates still debits the same request would double charge.
func TestBillingBoundary_PackagePricingNotWiredIntoWalletDebit(t *testing.T) {
	root := billingBoundaryRepoRoot(t)
	var quoteCallers []string
	var walletImports []string
	for _, path := range billingBoundaryGoFiles(t, root) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatalf("rel path %s: %v", path, err)
		}
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		src := string(raw)
		if !strings.HasPrefix(rel, "internal/accesspackage/") && strings.Contains(src, "accesspackage.Quote(") {
			quoteCallers = append(quoteCallers, rel)
		}
		if strings.HasPrefix(rel, "maas/") || strings.HasPrefix(rel, "domains/streaming/") {
			if strings.Contains(src, `"github.com/kaixuan/llm-gateway-go/internal/accesspackage"`) {
				walletImports = append(walletImports, rel)
			}
		}
	}
	if len(quoteCallers) > 0 {
		t.Fatalf("accesspackage.Quote is called from production code %v: package charge is not "+
			"integrated with wallet deduction; wiring it requires removing the model_credit_rates "+
			"debit on the same request and updating this boundary guard", quoteCallers)
	}
	if len(walletImports) > 0 {
		t.Fatalf("wallet debit packages import accesspackage (%v): package pricing must not enter "+
			"the model_credit_rates wallet debit path", walletImports)
	}
}

// TestBillingBoundary_WalletDebitSourceIsModelCreditRates pins the single
// source of wallet debits: CalculateCredits and chargeTokensWithMultiplier both
// resolve rates through modelRateValues, whose SQL reads model_credit_rates.
func TestBillingBoundary_WalletDebitSourceIsModelCreditRates(t *testing.T) {
	root := billingBoundaryRepoRoot(t)
	read := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(raw)
	}

	calc := read("maas/calculate_credits.go")
	if !strings.Contains(calc, "rates, err := s.modelRateValues(ctx, input.CanonicalName, settings)") {
		t.Fatal("CalculateCredits must resolve rates via modelRateValues (model_credit_rates)")
	}
	if !strings.Contains(calc, "CalcCreditsMultimodalWithMultiplier(input.Usage, rates, rateMultiplier)") {
		t.Fatal("CalculateCredits must compute credits from token usage and model rates")
	}

	svc := read("maas/service.go")
	if !strings.Contains(svc, "rates, err := s.modelRateValues(ctx, canonicalName, settings)") {
		t.Fatal("chargeTokensWithMultiplier must resolve rates via modelRateValues (model_credit_rates)")
	}
	if !strings.Contains(svc, "LEFT JOIN model_credit_rates mcr ON mcr.canonical_id = mc.id") {
		t.Fatal("modelRateValues must read model_credit_rates")
	}
}

// TestBillingBoundary_CreditInputHasNoPriceField keeps candidate/package
// prices out of the wallet credit calculation by construction: the input
// carries only tenant, model name, token usage and rate multiplier.
func TestBillingBoundary_CreditInputHasNoPriceField(t *testing.T) {
	typ := reflect.TypeOf(maas.CalculateCreditsInput{})
	want := map[string]bool{
		"TenantID": true, "CanonicalName": true, "Usage": true, "RateMultiplier": true,
	}
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if !want[name] {
			t.Fatalf("CalculateCreditsInput gained field %q: wallet credits must not depend on "+
				"candidate/package prices (currently model_credit_rates is the only debit source)", name)
		}
	}
	usage := reflect.TypeOf(maas.TokenUsage{})
	for i := 0; i < usage.NumField(); i++ {
		name := usage.Field(i).Name
		if strings.Contains(strings.ToLower(name), "price") || strings.Contains(strings.ToLower(name), "cost") {
			t.Fatalf("TokenUsage gained price/cost field %q: token usage must stay unit-only", name)
		}
	}
}

// TestBillingBoundary_RequestCostUsesCandidatePriceNotCredits pins that the
// telemetry cost path reads the (possibly package-overridden) candidate price
// while credits come from CalculateCredits, keeping the two accounting streams
// separate.
func TestBillingBoundary_RequestCostUsesCandidatePriceNotCredits(t *testing.T) {
	root := billingBoundaryRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "domains/streaming/handler.go"))
	if err != nil {
		t.Fatalf("read handler.go: %v", err)
	}
	src := string(raw)
	if !strings.Contains(src, "reqLog.CostUSD, reqLog.CostDisplay, reqLog.CostCurrency = AssignRequestCost(CostPriceInput{") {
		t.Fatal("handler.go must assign request cost via AssignRequestCost(CostPriceInput{...})")
	}
	if !strings.Contains(src, "PriceIn:          result.Candidate.PriceInPer1M,") {
		t.Fatal("request cost must come from the resolved candidate price (package override visible in telemetry)")
	}
	if !strings.Contains(src, "result, err := h.maasSvc.CalculateCredits(calcCtx, maas.CalculateCreditsInput{") {
		t.Fatal("charges must come from maasSvc.CalculateCredits (model_credit_rates)")
	}
}
