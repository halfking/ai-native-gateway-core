package main

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
)

type handshake struct {
	PluginID      string `json:"plugin_id"`
	PluginVersion string `json:"plugin_version"`
	APIContract   string `json:"api_contract"`
	Status        string `json:"status"`
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("expected a handshake marker path")
	}
	marker := os.Args[1]
	manifest, err := os.ReadFile(os.Getenv("AI_SESSION_MANAGER_MANIFEST"))
	if err != nil {
		log.Fatal(err)
	}
	result := handshake{APIContract: "gateway-plugin-v1", Status: "ready"}
	if err := json.Unmarshal(manifest, &result); err != nil {
		log.Fatal(err)
	}
	switch result.PluginID {
	case "starting":
		result.Status = "starting"
	case "empty":
		result.PluginVersion = ""
	}
	payload, err := json.Marshal(result)
	if err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("unix", os.Getenv("AI_SESSION_MANAGER_PLUGIN_SOCKET"))
	if err != nil {
		log.Fatal(err)
	}

	var markerOnce sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/handshake":
			markerOnce.Do(func() {
				if err := os.WriteFile(marker, payload, 0600); err != nil {
					log.Fatal(err)
				}
			})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})
	log.Fatal(http.Serve(listener, handler))
}
