package pluginruntime

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
)

// VerifyManifestSignature 校验 <manifestPath>.sig 是 manifest 内容的 ed25519 签名。
// pubkeyHex 是 ed25519 公钥的 hex 编码（来自 env LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY）。
// pubkeyHex 为空时跳过校验（开发模式，返回 nil）。
// 这是离线最小闭环：完整签名链（maintain 签发 + activation）由分发激活模块提供。
func VerifyManifestSignature(manifestPath, pubkeyHex string) error {
	if pubkeyHex == "" {
		slog.Warn("plugin manifest signature verification skipped (LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY unset — dev mode)", "manifest", manifestPath)
		return nil
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read manifest for verify: %w", err)
	}
	return VerifyManifestSignatureBytes(manifestBytes, manifestPath+".sig", pubkeyHex)
}

// VerifyManifestSignatureBytes 用**已经读到的** manifest 字节校验签名文件 sigPath。
//
// ★ 为什么要拆出「字节版」：调用方（LoadManifest）本来就把清单读进内存了，
// 若再按路径读一次去验签，就凭空造出一个 TOCTOU 窗口——被验的字节与解析用的
// 字节可能不是同一份 ⇒ 验签通过 ≠ 解析的就是那份内容。
func VerifyManifestSignatureBytes(manifestBytes []byte, sigPath, pubkeyHex string) error {
	pub, err := hex.DecodeString(pubkeyHex)
	if err != nil {
		return fmt.Errorf("invalid signing pubkey hex: %w", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid signing pubkey size: got %d want %d", len(pub), ed25519.PublicKeySize)
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("read manifest signature (missing .sig file): %w", err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), manifestBytes, sig) {
		return fmt.Errorf("manifest signature verification failed")
	}
	return nil
}
