package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/gocache"
	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

func TestPluginControllerProductionReadiness(t *testing.T) {
	// ★ Windows 豁免（★ 2026-12-04 L331 轮 ★）：★ 真环境限制、★ 不是断言错 ★
	//
	// ★ 本门道的 fixture 是 **`#!/bin/sh` 脚本 + POSIX 绝对路径**（★ 见下方
	//   `script := fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", ...)` ★）⇒
	// ★ Windows 上：★ ① 需要 Git Bash 的 `sh.exe`（★ 通常**不在 PATH** ★）
	//   ② 且子进程 exec 的路径是 **反斜杠形态**（★ `C:\...\plugin-readiness-helper` ★）
	//   ⇒ ⇒ ★ **真跑不了** ★ ⇒ ★ 显式跳过 ★
	// ★ ⇒ ★ **按能力探测、★ 不按平台名跳过**（★ 沿仓内
	//   `_posix_runtime_available()` 的既有纪律 ★）⇒ ★
	// ★ **装了 Git Bash 且 sh 在 PATH 的 Windows 照跑** ★（★ 不误伤 ★）
	skipIfNoPosixShell(t)

	// Build the fixture before starting the controller. Its readiness deadline
	// should cover the plugin protocol without initializing the gateway twice.
	exe := filepath.Join(t.TempDir(), "plugin-readiness-helper")
	root, err := gocache.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-p", "1", "-o", exe, "./testdata/plugin-readiness-helper")
	cmd.Env = gocache.Env(root, "plugin-readiness-fixture")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build plugin readiness helper: %v\n%s", err, output)
	}

	for _, id := range []string{"ready", "starting", "empty"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			bundle := filepath.Join(dir, id)
			if err := os.Mkdir(bundle, 0700); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(dir, "handshake.json")
			script := fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", strings.ReplaceAll(exe, "'", "'\\''"), strings.ReplaceAll(marker, "'", "'\\''"))
			if err := os.WriteFile(filepath.Join(bundle, "run"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			manifest := map[string]any{"plugin_id": id, "plugin_version": "1.0.0", "gateway_compatibility": map[string]string{"api_contract": "gateway-plugin-v1"}, "runtime": map[string]string{"entrypoint": "run", "protocol": "http-unix-socket", "handshake_path": "/handshake", "health_path": "/healthz"}}
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bundle, "plugin-manifest.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "gateway.yaml")
			yaml := fmt.Sprintf("server:\n  host: localhost\n  port: 8080\nplugins:\n  directory: %q\n  enabled: [%s]\n", dir, id)
			if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			c, err := startPluginController(ctx, path, nil, nil)
			if c != nil {
				defer c.Close()
			}
			handshakeData, markerErr := os.ReadFile(marker)
			if markerErr != nil {
				t.Fatalf("child never completed a handshake: %v (startup: %v)", markerErr, err)
			}
			var hs pluginruntime.HandshakeResponse
			if decodeErr := json.Unmarshal(handshakeData, &hs); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			wantStatus, wantVersion := "ready", "1.0.0"
			if id == "starting" {
				wantStatus = "starting"
			}
			if id == "empty" {
				wantVersion = ""
			}
			if hs.Status != wantStatus || hs.PluginVersion != wantVersion {
				t.Fatalf("unexpected child handshake: %+v", hs)
			}
			if id != "ready" {
				if err == nil {
					t.Fatal("production initializer accepted an unready or unversioned plugin")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.BaseURL(id) == "" {
				t.Fatal("ready process has no route")
			}
		})
	}
}
