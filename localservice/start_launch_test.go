package localservice

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestStartLaunchesRealProcessAndBecomesReady —— **成功路径**：★ 一个**真的
// 被 exec 拉起的进程** ⇒ ★ 等它就绪 ⇒ ★ 报出 PID、日志路径与版本。
//
// ★ 为什么这条门不可省（★ 本轮实测：★ 宿主侧 `localctl start ollama` 的
//
//	**真实拉起链路**从未被验证过 ★ —— 既有 6 条门覆盖的是「不可启动／
//	已在跑／没就绪要回收／非回环／显式即排他」，★ **唯独缺「真拉起」** ★）：
//
//	而「可以启动」正是用户那条目标的**第三段**（★ 感知 ／ 加入供应商 ／
//	可以启动 ★）⇒ ⇒ ★ ⇒ 它必须有门 ★
//
// ★ 实现手法（★ 零生产影响、★ 不碰用户真服务 ★）：★ 用**测试二进制自身**
//
//	  冒充 `ollama` ——
//
//		① 在临时目录写一个名为 `ollama` 的 wrapper 脚本（★ 它 exec 测试二进制 ＋
//		   `-test.run` 指向下面的 helper ★）⇒ ★ `exec.LookPath("ollama")` 真能找到它 ★
//		② helper 从 `OLLAMA_HOST` 读 host:port（★ **正是 Start 钉住的那个变量** ★
//		   ⇒ ★ 这条门顺带钉住了「端口被显式钉住」这条语义 ★）
//		③ helper 起一个真的 HTTP 服务、真的回 ollama 的原生面（★ `/api/tags` ★）
//		   ⇒ ★ Probe 真能认出它 ⇒ ★ 就绪判据走的是**真路径**、★ 不是假桩 ★
//
// ★ 端口取法：★ 先 Listen(":0") 拿到一个空闲端口、再关掉、★ 再交给 helper 去占
//
//	（★ 经典的「先占后放」★、★ 有极小的抢占窗口 ★、★ 对本地测试足够 ★）
func TestStartLaunchesRealProcessAndBecomesReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上没有 /bin/sh ⇒ wrapper 脚本方案不适用")
	}

	// ① 端口：先占后放。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取空闲端口：%v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	// ② 假二进制：名为 `ollama` 的 wrapper 脚本。
	dir := t.TempDir()
	binPath := filepath.Join(dir, "ollama")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run='^TestOllamaServeHelperProcess$' -- \"$@\"\n", os.Args[0])
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("写假二进制：%v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GO_WANT_OLLAMA_HELPER", "1")

	// ③ 拉起（★ 走的是**生产那条** Start 路径 ★）。
	logDir := t.TempDir()
	res, err := Start(context.Background(), Runtime{
		Kind:         KindOllama,
		DisplayName:  "Ollama",
		DefaultPort:  port,
		StartCommand: []string{"ollama", "serve"},
	}, StartOptions{
		Host:        "127.0.0.1",
		Port:        port,
		LogDir:      logDir,
		WaitTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// ④ 收尾：★ helper 是 detach 的（★ 独立进程组 ★）⇒ ★ 必须显式收掉、
	//   否则它会一直占着端口留在后台 ★。
	if res.PID > 0 {
		if p, perr := os.FindProcess(res.PID); perr == nil {
			_ = p.Kill()
		}
	}

	// ⑤ 判决性断言：★ **真的拉起了**（★ 不是「本来就在跑」★）。
	if !res.Started {
		t.Error("Started = false，want true（★ 这一条正是本门要钉的：★ 真拉起 ★）")
	}
	if res.AlreadyRunning {
		t.Error("AlreadyRunning = true，want false（★ 端点本来是空的 ★）")
	}
	if !res.Ready {
		t.Error("Ready = false，want true（★ 进程起来后 Probe 必须能认出它 ★）")
	}
	if res.PID <= 0 {
		t.Errorf("PID = %d，want > 0", res.PID)
	}
	if res.Version == "" {
		t.Error("Version 为空（★ 就绪时应从 /api/version 取到版本 ★）")
	}
	if res.LogPath == "" {
		t.Error("LogPath 为空（★ 拉起时应给出日志路径 ★）")
	} else if _, statErr := os.Stat(res.LogPath); statErr != nil {
		t.Errorf("日志文件不存在：%v", statErr)
	}
	if res.RootURL != fmt.Sprintf("http://127.0.0.1:%d", port) {
		t.Errorf("RootURL = %q，want http://127.0.0.1:%d", res.RootURL, port)
	}
}

// TestOllamaServeHelperProcess —— **不是一条真测试**：★ 它只在被上面那个
// wrapper 脚本当作 `ollama` 二进制拉起时才干活 ★（★ 普通跑测试时 skip ★）。
//
// ★ 它扮演的角色＝ollama server：★ 监听 `OLLAMA_HOST` 指到的 host:port ＋
//
//	回 ollama 的原生面（★ `/api/tags` ★）与 OpenAI 兼容面（★ `/v1/models` ★）★。
func TestOllamaServeHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_OLLAMA_HELPER") != "1" {
		t.Skip("★ 只在被 wrapper 当作 ollama 二进制拉起时才跑 ★")
	}
	hostport := os.Getenv("OLLAMA_HOST")
	if hostport == "" {
		fmt.Fprintln(os.Stderr, "helper: OLLAMA_HOST 未设")
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", hostport)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper: listen %s: %v\n", hostport, err)
		os.Exit(3)
	}
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"models": []any{map[string]any{"name": "helper-model:latest"}}})
	})
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"version": "0.40.18-helper"})
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"object": "list", "data": []any{map[string]any{"id": "helper-model:latest"}}})
	})
	srv := &http.Server{Handler: mux}
	_ = srv.Serve(ln)
}
