package dispatch

import (
	"context"
	"testing"
)

// throttle_identity_cap_test.go —— 身份维度上限（P-3）的用例（L4）。
//
// ★ 口径（★ owner 取舍 ★）★：
//
//	★ 指纹槽位是**身份池**、**不是并发闸** ★（★ 审计 F-1：
//	  credentialfpslot/slot.go 的注释原文「fp_slot_limit = max distinct
//	  USER IDENTITIES」★）⇒ ★ 把它当并发上限用会**改变既有并发语义** ★
//	  ⇒ ★ 默认**关闭** ★，★ 只有 owner 显式打开开关才生效 ★。
//
// ★ 本文件同时是「默认行为不变」的**回归护栏** ★：★ 打开前 ⇒ 指纹槽上限
//   **不得**影响并发；★ 打开后 ⇒ 并发上限取更小者 ★。

func identityCapCred(id, concurrencyLimit, fpSlotLimit int) CredentialRef {
	c := cred(id, ModeConcurrency, concurrencyLimit)
	c.FpSlotLimit = fpSlotLimit
	return c
}

// L4-1：默认关闭 ⇒ 指纹槽上限**不**影响并发上限。
func TestThrottleIdentityCapDisabledByDefault(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {identityCapCred(1, 4, 2)},
		},
		forwardCalls: map[int]int{},
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	if cfg.RateLimitIdentityCapEnabled {
		t.Fatal("the identity-dimension cap must be OFF by default (owner ruling)")
	}
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("idc-off", "t", "m", context.Background(), nil)
	if _, err := p.Submit(context.Background(), qr); err != nil {
		t.Fatalf("request failed: %v", err)
	}

	cf := p.getForwarderIfExists(1)
	if cf == nil {
		t.Fatal("forwarder for credential 1 not found")
	}
	dc, ok := cf.govLocked().(DynamicCapper)
	if !ok {
		t.Fatal("the concurrency governor must implement DynamicCapper")
	}
	if got := dc.EffectiveCap(); got != 4 {
		t.Fatalf("governor effective cap = %d, want 4 (the identity cap must be off by default)", got)
	}
}

// L4-2：显式打开 ⇒ 并发上限取 min(自适应预算, 指纹槽上限)。
func TestThrottleIdentityCapAppliesWhenEnabled(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {identityCapCred(1, 4, 2)},
		},
		forwardCalls: map[int]int{},
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RateLimitIdentityCapEnabled = true
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("idc-on", "t", "m", context.Background(), nil)
	if _, err := p.Submit(context.Background(), qr); err != nil {
		t.Fatalf("request failed: %v", err)
	}

	cf := p.getForwarderIfExists(1)
	if cf == nil {
		t.Fatal("forwarder for credential 1 not found")
	}
	dc, ok := cf.govLocked().(DynamicCapper)
	if !ok {
		t.Fatal("the concurrency governor must implement DynamicCapper")
	}
	if got := dc.EffectiveCap(); got != 2 {
		t.Fatalf("governor effective cap = %d, want 2 (fingerprint slot limit)", got)
	}
}
