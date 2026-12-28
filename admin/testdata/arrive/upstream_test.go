package arrive_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The external candidate also terminates on loopback. Only its DirectLocal flag differs.
func loopbackUpstream(t *testing.T, entered chan struct{}, release <-chan struct{}) string {
	var mu sync.Mutex
	var local, external []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key != "first" && key != "backup" && key != "cloud" {
			t.Error("unexpected test credential")
			w.WriteHeader(400)
			return
		}
		t.Logf("loopback %s %s", body.Model, key)
		w.Header().Set("Content-Type", "application/json")
		if body.Model == "hold" {
			if key != "first" {
				t.Error("wrong holder")
				return
			}
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		} else {
			mu.Lock()
			switch body.Model {
			case "local":
				select {
				case <-release:
				default:
					t.Error("local forwarded before queue release")
				}
				local = append(local, key)
			case "external":
				external = append(external, key)
			default:
				t.Error("unexpected model")
			}
			mu.Unlock()
			if key == "first" {
				w.WriteHeader(503)
				fmt.Fprint(w, `{"error":{"message":"upstream unavailable"}}`)
				return
			}
		}
		fmt.Fprintf(w, `{"id":"chat_test","object":"chat.completion","model":"%s","choices":[{"index":0,"message":{"role":"assistant","content":"winner-%s"},"finish_reason":"stop"}]}`, body.Model, body.Model)
	}))
	t.Cleanup(func() {
		server.Close()
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(local, []string{"first", "backup"}) || !slices.Equal(external, []string{"cloud"}) {
			t.Errorf("unexpected calls local=%v external=%v", local, external)
		}
	})
	return server.URL
}
