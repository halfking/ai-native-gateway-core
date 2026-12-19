package main

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

func TestWireSecurityKernelDefaultOffNoAttach(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "")
	k := initSecurityKernel()
	if wireSecurityKernelHandlers(k, &streaming.ChatHandler{}, &streaming.ImagesGenerationsHandler{}, &streaming.VideosGenerationsHandler{}) {
		t.Fatal("default off must not attach kernel to handlers")
	}
	if wireSecurityKernelMCP(k) {
		t.Fatal("default off must not attach kernel to MCP")
	}
	if wireSecurityKernelHandlers(nil, nil, nil, nil) || wireSecurityKernelMCP(nil) {
		t.Fatal("nil kernel must be a no-op")
	}
	_ = seckernel.ModeOff
}

func TestWireSecurityKernelShadowAttaches(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_MODE", "shadow")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_TENANTS", "*")
	t.Setenv("LLM_GATEWAY_SECURITY_KERNEL_POINTS", "P3,P4,P5,P6")
	k := initSecurityKernel()
	if !wireSecurityKernelHandlers(k, &streaming.ChatHandler{}, nil, nil) {
		t.Fatal("shadow kernel should attach to handlers")
	}
	if !wireSecurityKernelMCP(k) {
		t.Fatal("shadow kernel should attach to MCP")
	}
}
