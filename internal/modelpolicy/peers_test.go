package modelpolicy

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestPolicyPeerInvalidation(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), DB: 3})
	defer client.Close()
	writer, reader := New(nil), New(nil)
	stopWriter := writer.ShareInvalidations(client)
	defer stopWriter()
	stopReader := reader.ShareInvalidations(client)
	defer stopReader()

	until := func(label string, f func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !f() {
			if time.Now().After(deadline) {
				t.Fatal(label)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	channel := "llmgw:meta:model_policy:3"
	until("subscriptions", func() bool { return server.PubSubNumSub(channel)[channel] == 2 })
	until("snapshot synchronized", func() bool {
		reader.ownerMu.RLock()
		defer reader.ownerMu.RUnlock()
		return reader.ownerRevision > 0
	})
	seed := func(c *Checker) {
		c.mu.Lock()
		for _, key := range []string{"t:shop", "u:21", "o:42", "a:100", "u:22"} {
			c.cache[key] = &subjectPolicy{deny: map[string]bool{"alpha": true}}
			c.expires[key] = time.Now().Add(time.Minute)
		}
		c.mu.Unlock()
		c.ownerMu.Lock()
		c.ownerCache = map[ownerKey]OwnerAccess{
			{tenant: "shop", username: "aa"}: {UserID: 21, OrgID: 7},
			{tenant: "shop", username: "bb"}: {UserID: 22, OrgID: 42},
			{tenant: "shop", username: "cc"}: {UserID: 23, OrgID: 43},
		}
		c.ownerMu.Unlock()
	}
	seed(reader)
	// Redis Pub/Sub normally crosses database numbers. A gateway on another
	// logical database must not receive any of these policy messages.
	if listeners := server.Publish("llmgw:meta:model_policy:4", "u:22"); listeners != 0 {
		t.Fatalf("unexpected subscriber outside the selected DB: %d", listeners)
	}
	writer.Invalidate("shop")
	writer.InvalidateUser(21)
	writer.InvalidateOrg(42)
	writer.InvalidateApplication(100)
	until("peer policy and membership", func() bool {
		reader.mu.RLock()
		defer reader.mu.RUnlock()
		reader.ownerMu.RLock()
		defer reader.ownerMu.RUnlock()
		return len(reader.cache) == 1 && len(reader.expires) == 1 && reader.cache["u:22"] != nil &&
			len(reader.ownerCache) == 1 && reader.ownerCache[ownerKey{tenant: "shop", username: "cc"}].UserID == 23
	})
	// A grant could have been withdrawn while the subscription was down.
	server.Close()
	if err := server.Restart(); err != nil {
		t.Fatal(err)
	}
	until("cache discarded on reconnect", func() bool {
		reader.mu.RLock()
		defer reader.mu.RUnlock()
		reader.ownerMu.RLock()
		defer reader.ownerMu.RUnlock()
		return len(reader.cache) == 0 && len(reader.expires) == 0 && len(reader.ownerCache) == 0 &&
			server.PubSubNumSub(channel)[channel] == 2
	})
	stopReader()
	until("unsubscribed", func() bool { return server.PubSubNumSub(channel)[channel] == 1 })
	seed(reader)
	reader.InvalidateUser(22)
	if reader.cache["u:22"] != nil || len(reader.cache) != 4 {
		t.Fatal("local eviction must work with sharing disabled")
	}
}
