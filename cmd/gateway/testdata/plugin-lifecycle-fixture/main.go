// Command plugin-lifecycle-fixture is a minimal external plugin used by the
// isolated plugin lifecycle E2E test. It implements the gateway-plugin-v2
// handshake/health contract over the Supervisor-injected unix socket.
package main

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	sock := os.Getenv("AI_SESSION_MANAGER_PLUGIN_SOCKET")
	manifestPath := os.Getenv("AI_SESSION_MANAGER_MANIFEST")
	if sock == "" || manifestPath == "" {
		log.Fatal("AI_SESSION_MANAGER_PLUGIN_SOCKET and AI_SESSION_MANAGER_MANIFEST are required")
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		log.Fatalf("read manifest: %v", err)
	}
	var mf struct {
		PluginID      string `json:"plugin_id"`
		PluginVersion string `json:"plugin_version"`
		DisplayName   string `json:"display_name"`
	}
	if err := json.Unmarshal(data, &mf); err != nil {
		log.Fatalf("decode manifest: %v", err)
	}

	_ = os.Remove(sock)
	listener, err := net.Listen("unix", sock)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	defer os.Remove(sock)

	mux := http.NewServeMux()
	mux.HandleFunc("/plugin/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("/plugin/handshake", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugin_id":      mf.PluginID,
			"plugin_version": mf.PluginVersion,
			"api_contract":   "gateway-plugin-v2",
			"status":         "ready",
		})
	})
	mux.HandleFunc("/plugin/ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("pong"))
	})

	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	_ = server.Close()
}
