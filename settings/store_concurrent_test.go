package settings

import (
	"context"
	"github.com/jackc/pgx/v5"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

type blockedReads struct {
	poolDB
	queries atomic.Int32
	release chan struct{}
}

func (b *blockedReads) QueryRow(context.Context, string, ...any) pgx.Row {
	b.queries.Add(1)
	<-b.release
	return b
}
func (*blockedReads) Scan(v ...any) error {
	*v[0].(*[]byte) = []byte("true")
	return nil
}
func TestConcurrentSettingReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &blockedReads{release: make(chan struct{})}
		s := newStoreDBForTest(b)
		out := make(chan []byte, 3)
		read := func(k string) {
			v, e := s.Get(ScopePlatform, k)
			if e != nil {
				t.Error(e)
			}
			out <- v
		}
		go read("a")
		go read("a")
		go read("b")
		synctest.Wait()
		close(b.release)
		for range 3 {
			v := <-out
			if string(v) != "true" {
				t.Fatal("aliased result")
			}
			v[0] = 'X'
		}
		if n := b.queries.Load(); n != 2 {
			t.Fatalf("got %d reads, want two distinct keys", n)
		}
		read("a")
		if b.queries.Load() != 3 {
			t.Fatal("completed reads must not be cached")
		}
	})
}
