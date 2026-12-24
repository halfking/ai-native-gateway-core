package pluginruntime

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/kaixuan/llm-gateway-go/security/kernel"
)

// PluginSigningPubkeyEnvKey 是插件清单签名公钥的环境变量名。
const PluginSigningPubkeyEnvKey = "LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY"

// SignaturePolicy 描述「当前进程对插件清单签名」的强制口径。
//
// ★ 默认（RequireSignature=false）时加载链**不做**签名校验：v1 的既有行为是
// 「验签发生在 Supervisor.Start，且没配公钥时跳过并 WARN」⇒ 保持不变，
// default 开发/测试路径零行为变更。
//
// ★ RequireSignature=true（Bank Security Profile）时才变成硬门禁：
// 缺公钥、缺 <manifest>.sig、验签失败 ⇒ 一律拒载。
type SignaturePolicy struct {
	// RequireSignature 为 true 时，签名校验是**拒载级**门禁。
	RequireSignature bool

	// PubkeyHex 是 ed25519 公钥的 hex 编码（空 ⇒ 未配置签名公钥）。
	PubkeyHex string
}

// SignaturePolicyFromEnv 从进程环境推导签名口径。
//
// ★ Bank 判定走 kernel.BankProfileActiveFromEnv —— 与内核自己判断
// 「本进程/本租户是不是 bank 画像」用的是**同一个解析器**
// （security/kernel/config.go 的 parseBankProfileEnv），因此不会出现
// 「内核按 default 放行、运行时按 bank 拒载」这类互相打架的语义。
//
// ★ Bank 开关写坏时（解析失败）：与内核**同样**降级为「非 bank」并打 ERROR。
//
//	内核在配置错误时会退化成 off-mode（日志里是 ERROR），若加载链此时反而
//	更严格，就会出现「内核都不管了、加载链却拒绝一切插件」的不一致——
//	两边必须同时松或同时紧。
func SignaturePolicyFromEnv() SignaturePolicy {
	bank, err := kernel.BankProfileActiveFromEnv()
	if err != nil {
		slog.Error("plugin signature policy: invalid bank profile env, signature verification not enforced (mirrors the kernel off-mode degradation)",
			"error", err,
			"hint", "fix the value of "+kernel.BankProfileEnvKey+" / "+kernel.BankProfileTenantsEnvKey)
		bank = false
	}
	return SignaturePolicy{
		RequireSignature: bank,
		PubkeyHex:        strings.TrimSpace(os.Getenv(PluginSigningPubkeyEnvKey)),
	}
}

// VerifyBytes 按当前口径校验 manifest 字节的签名。
//
// manifestPath 只用于拼出 <manifestPath>.sig 并写进错误信息。
func (p SignaturePolicy) VerifyBytes(manifestBytes []byte, manifestPath string) error {
	if !p.RequireSignature {
		// default 画像：不在加载链校验（验签仍在 Supervisor.Start）。
		//
		// ★ 这里**明确记录一次 WARN**：加载链不校验是一个「有意的弱化」，
		//   而不是「验过了」。审计要求「default 无公钥允许跳过但需保留明确
		//   WARN」⇒ 用 sync.Once 保证每个进程只喊一次（扫描目录会加载很多
		//   份清单，逐条 WARN 只会把真信号淹掉）。
		warnSignatureVerificationSkipped.Do(func() {
			slog.Warn("plugin manifest signature verification is not enforced at load time (default profile); it stays in Supervisor.Start",
				"manifest", manifestPath,
				"hint", "set "+PluginSigningPubkeyEnvKey+" to enable verification, or enable the bank security profile to make a missing key a hard rejection")
		})
		return nil
	}
	if p.PubkeyHex == "" {
		return fmt.Errorf("bank security profile requires a plugin signing public key: set %s", PluginSigningPubkeyEnvKey)
	}
	return VerifyManifestSignatureBytes(manifestBytes, manifestPath+".sig", p.PubkeyHex)
}

// warnSignatureVerificationSkipped 保证「加载链不验签」这个事实每个进程只
// 告警一次。
var warnSignatureVerificationSkipped sync.Once
