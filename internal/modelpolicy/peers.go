package modelpolicy

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ShareInvalidations connects this process's local policy cache to peers.
// Publishing is best-effort. Only cache keys cross the channel, never grants.
// Redis Pub/Sub is server-wide, so include the database in the channel name.
// The caller owns the Redis client and must call the returned stop function.
func (c *Checker) ShareInvalidations(client *redis.Client) func() {
	if c == nil || client == nil {
		return func() {}
	}
	queue := make(chan string, 128)
	c.mu.Lock()
	if c.peerChanges != nil {
		c.mu.Unlock()
		return func() {}
	}
	c.peerChanges = queue
	c.mu.Unlock()

	channel := "llmgw:meta:model_policy:" + strconv.Itoa(client.Options().DB)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sub := client.Subscribe(ctx, channel)
		defer sub.Close()
		// go-redis resubscribes on reconnect. Discard possibly stale snapshots
		// after any gap, including between gateway startup and subscription.
		events := sub.ChannelWithSubscriptions()
		for {
			select {
			case <-ctx.Done():
				return
			case key := <-queue:
				send, finish := context.WithTimeout(ctx, 500*time.Millisecond)
				err := client.Publish(send, channel, key).Err()
				finish()
				if err != nil && ctx.Err() == nil {
					slog.Warn("model policy invalidation delivery failed, peers will fall back to TTL", "error", err)
				}
			case event, ok := <-events:
				if !ok {
					return
				}
				switch msg := event.(type) {
				case *redis.Subscription:
					if msg.Kind == "subscribe" {
						c.InvalidateAll()
					}
				case *redis.Message:
					c.evictSubject(msg.Payload)
				}
			}
		}
	}()
	return sync.OnceFunc(func() {
		c.mu.Lock()
		c.peerChanges = nil
		c.mu.Unlock()
		cancel()
		<-done
	})
}
