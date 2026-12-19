package main

import (
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/mcp"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// wireSecurityKernelHandlers attaches the process security kernel to the chat,
// images and videos handlers (S-W2). Call it after the SmartSaniGuard assembly
// so the stored v1 middleware and response chain are final. When the kernel is
// nil, disabled, or MODE=off nothing is attached, so the handlers stay on the
// pure v1 path.
func wireSecurityKernelHandlers(k *seckernel.Kernel, chat *streaming.ChatHandler, images *streaming.ImagesGenerationsHandler, videos *streaming.VideosGenerationsHandler) bool {
	if k == nil || !k.Engaged() {
		return false
	}
	if chat != nil {
		chat.SetSecurityKernel(k)
	}
	if images != nil {
		images.SetSecurityKernel(k)
	}
	if videos != nil {
		videos.SetSecurityKernel(k)
	}
	cfg := k.Config()
	slog.Info("security_kernel: wired to v1 request path",
		"mode", string(cfg.Mode),
		"points", "P3 input sanitize + armor observe, P4 MCP allowlist, P5 tool egress, P6 response chain")
	return true
}

// wireSecurityKernelMCP attaches the kernel to the MCP per-key tool allowlist
// (P4 PolicyDecide). No-op when the kernel is not engaged.
func wireSecurityKernelMCP(k *seckernel.Kernel) bool {
	if k == nil || !k.Engaged() {
		return false
	}
	mcp.SetSecurityKernel(k)
	return true
}
