package analysis

import (
	"sync"
	"testing"
	"time"
)

// blockingFallbackProvider 模拟「provider 内部要做一次慢 I/O（★ 打库 ★）」。
//
// ★ 它的存在是为了把「客户端持锁期间调用 provider」这件事**变成可观测的**：
// ★ provider 被调用时会进入 inCall 状态并阻塞在 release 上 ⇒
// ★ 若调用方**持锁**调用它 ⇒ 其它并发调用方会**堵在客户端那把锁上**
// ⇒ ★ 而若调用方**出锁**再调用 ⇒ 其它调用方**不被牵连**。
type blockingFallbackProvider struct {
	mu       sync.Mutex
	inCall   bool
	entered  chan struct{}
	release  chan struct{}
	callNo   int
	callOnce sync.Once
}

func newBlockingFallbackProvider() *blockingFallbackProvider {
	return &blockingFallbackProvider{
		entered: make(chan struct{}, 8),
		release: make(chan struct{}),
	}
}

// FallbackAnalysisKey —— **只把第一次调用**卡住。
//
// ★ 为什么只卡第一次：★ 本门要测的是「客户端那把锁在 provider 调用期间是否被持有」
// ★ ⇒ ★ 若 provider 把**每次**调用都卡住 ⇒ ★ 第二个调用会在 provider 内部阻塞
// ★ ⇒ ★ 那就**测不出锁**（★ 判据就失去了分辨力 ★）⇒ ★ 只卡第一次 ⇒
// ★ ★ 第二个调用若能立刻返回 ⇒ ★ 说明它**没有被排在 provider 后面** ⇒ ★ 锁没被持有 ★
func (p *blockingFallbackProvider) FallbackAnalysisKey() string {
	p.mu.Lock()
	p.callNo++
	first := p.callNo == 1
	p.inCall = first
	p.mu.Unlock()
	if first {
		p.callOnce.Do(func() { close(p.entered) })
		<-p.release
	}
	return "fallback-key"
}

// TestCurrentKeyDoesNotHoldLockAcrossProviderCall —— 判据：
//
//	★ currentKey 在**粘性备选态**下会调 provider（★ 它是唯一会调 provider 的路径 ★）。
//	★ ⇒ 若那把客户端锁在 provider 调用**期间**被持有 ⇒
//	★   并发的另一个 currentKey 调用会**一直等**（★ 直到 provider 放行 ★）
//	★ ⇒ ⇒ **并发面被串行化到「一次 DB 往返」的量级**。
//	★ ⇒ 而本门断言的是**反面**：★ 第二个并发调用**必须能在 provider 被卡住时
//	★   立刻拿到结果**（★ 即：它没有排在 provider 后面 ★）。
//
// ★ 为什么这条要钉住：★ 2026-12-02 12h 审计轮实测到原实现把 provider 调用
// ★ **放在锁内**（★ domains/analysis/openai_client.go#currentKey ★），
// ★ 而参照实现 domains/promptinjection 的同名机制**刻意**出锁再调
// ★ ⇒ ⇒ 两把尺子不同形 ⇒ 本门把「同形」钉死。
func TestCurrentKeyDoesNotHoldLockAcrossProviderCall(t *testing.T) {
	c := &OpenAIClient{apiKey: "primary-key"}
	p := newBlockingFallbackProvider()
	c.SetFallbackKeyProvider(p)
	// 置粘性备选态（★ 走 currentKey 里那条会调 provider 的分支 ★）。
	c.fallbackMu.Lock()
	c.useFallback = true
	c.fallbackMu.Unlock()

	// 第一个调用：★ 它会进 provider 并被卡住 ★。
	firstDone := make(chan string, 1)
	go func() { firstDone <- c.currentKey() }()

	// 等 provider 确实被调进去了。
	select {
	case <-p.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("★ provider 未被调用 ⇒ 前置条件不成立（★ currentKey 没走粘性分支 ★）")
	}

	// 第二个并发调用：★ provider 仍被卡着 ★。
	// ⇒ 若客户端锁在 provider 调用期间被持有 ⇒ 这个调用会**被堵住** ⇒ 超时。
	secondDone := make(chan string, 1)
	go func() { secondDone <- c.currentKey() }()

	select {
	case got := <-secondDone:
		if got != "fallback-key" {
			t.Fatalf("★ 并发调用拿到 %q、★ 期望 fallback-key", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("★ 第二个 currentKey 调用在 provider 被卡住时**超时**（★ 2s ★）" +
			"⇒ ⇒ 说明客户端锁在 provider 调用期间被持有" +
			"⇒ ⇒ 并发分析请求会互相堵在锁上（★ 一次 DB 往返的量级 ★）")
	}

	// 收尾：★ 放掉 provider ⇒ 让第一个调用返回 ★。
	close(p.release)
	select {
	case <-firstDone:
	case <-time.After(5 * time.Second):
		t.Fatal("★ 第一个 currentKey 调用未返回")
	}
}

// TestCurrentKeyFallsBackToPrimaryWhenNoFallback —— 粘性态但 provider 无备选
// ⇒ 必须回主 key（★ 语义护栏：★ 锁的改法不该改语义 ★）。
func TestCurrentKeyFallsBackToPrimaryWhenNoFallback(t *testing.T) {
	c := &OpenAIClient{apiKey: "primary-key"}
	c.SetFallbackKeyProvider(&stubFallbackKeyProvider{key: ""})
	c.fallbackMu.Lock()
	c.useFallback = true
	c.fallbackMu.Unlock()

	if got := c.currentKey(); got != "primary-key" {
		t.Fatalf("★ 无备选时 currentKey ＝ %q、★ 期望 primary-key", got)
	}
}
