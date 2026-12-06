package pending

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRecordRoutedModelRequiresCompletedOwnedReplay(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	store := NewStore(client, time.Minute)
	ctx := t.Context()
	const tenant, session, model = "tenant-1", "session-1", "resolved-model"
	for _, status := range []Status{StatusInProgress, StatusFailed, StatusCompleted} {
		request := string(status)
		entry := &Response{SessionID: session, TenantID: tenant, RequestID: request,
			Status: status, Body: "data: [DONE]\n\n", ContentType: "text/event-stream", IsStream: true}
		if err := store.Save(ctx, entry); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordRoutedModel(ctx, tenant, session, request, model); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordRoutedModel(ctx, "other-tenant", session, request, "wrong-model"); err != nil {
			t.Fatal(err)
		}
		got, found, err := store.Get(ctx, session, request)
		if err != nil || !found || got.Body != entry.Body {
			t.Fatalf("replay lost %s body: entry=%+v found=%t err=%v", status, got, found, err)
		}
		want := ""
		if status == StatusCompleted {
			want = model
		}
		if got.RoutedModel != want {
			t.Fatalf("%s routed model = %q, want %q", status, got.RoutedModel, want)
		}
	}
	if err := store.RecordRoutedModel(ctx, tenant, session, "missing", model); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get(ctx, session, "missing"); err != nil || found {
		t.Fatalf("unexpected replay creation found=%t err=%v", found, err)
	}
}
