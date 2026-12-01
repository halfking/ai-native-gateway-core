package localservice

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// ErrNotStartable 表示该运行时**不能机器化启动**（启动命令依赖具体模型路径
// 或 GUI 操作）——调用方应把 catalog 的 start_hint 回给操作者。
var ErrNotStartable = errors.New("localservice: runtime is not machine-startable")

// 默认启动参数。
const (
	// DefaultStartWait 是启动后等待就绪的默认超时。
	DefaultStartWait = 30 * time.Second
	// startPollInterval 是就绪轮询间隔。
	startPollInterval = 500 * time.Millisecond
)

// StartOptions 是启动参数。
type StartOptions struct {
	// Host 是监听地址（空 ⇒ 127.0.0.1）。
	Host string
	// Port 是监听端口（<=0 ⇒ 运行时的默认端口）。
	Port int
	// LogDir 是日志目录（空 ⇒ <tmp>/llmgw-local-services）。
	LogDir string
	// WaitTimeout 是等待就绪的超时（<=0 ⇒ DefaultStartWait）。
	WaitTimeout time.Duration
	// Env 是追加的环境变量（形如 "K=V"）。
	Env []string
}

// StartResult 是启动结果。
type StartResult struct {
	// Started 表示本轮**真的拉起了进程**。
	Started bool
	// AlreadyRunning 表示启动前它就已经在跑（⇒ 什么都没做）。
	AlreadyRunning bool
	// Ready 表示就绪探测通过。
	Ready bool
	// PID 是新进程 id。
	PID int
	// LogPath 是日志文件路径。
	LogPath string
	// RootURL 是被探测的服务根。
	RootURL string
	// Version 是服务自报版本。
	Version string
	// Hint 是给操作者的启动提示（不可机器启动时回填）。
	Hint string
}

// Start 拉起一个本地推理运行时并等它就绪。
//
// ★ **只管进程**：注册入供应商是 Register 的事（两件事分开 ⇒ 一个失败
//
//	不会把另一个的状态搅浑）。
//
// ★ **只对「可机器化启动」的运行时有效**：目前只有 ollama（`ollama serve`）。
//
//	vLLM / llama.cpp / LM Studio 的启动依赖具体模型路径或 GUI ⇒ 返回
//	ErrNotStartable 并把提示词回给操作者（**不假装能自动起**）。
func Start(ctx context.Context, rt Runtime, opts StartOptions) (StartResult, error) {
	var res StartResult
	if len(rt.StartCommand) == 0 {
		res.Hint = rt.StartHint
		return res, fmt.Errorf("%w: %s (%s)", ErrNotStartable, rt.DisplayName, rt.StartHint)
	}

	host := opts.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := opts.Port
	if port <= 0 {
		port = rt.DefaultPort
	}
	root := "http://" + net.JoinHostPort(host, strconv.Itoa(port))
	res.RootURL = root

	client := &http.Client{Timeout: DefaultProbeTimeout}

	// ① 已经在跑？⇒ 什么都不做（幂等）。
	if pr := Probe(ctx, client, root); pr.Recognized {
		res.AlreadyRunning = true
		res.Ready = true
		res.Version = pr.Service.Version
		return res, nil
	}

	// ② 找二进制。
	bin, err := exec.LookPath(rt.StartCommand[0])
	if err != nil {
		res.Hint = rt.StartHint
		return res, fmt.Errorf("localservice: %s binary %q not found in PATH (start hint: %s): %w",
			rt.DisplayName, rt.StartCommand[0], rt.StartHint, err)
	}

	// ③ 日志文件。
	logDir := opts.LogDir
	if logDir == "" {
		logDir = filepath.Join(os.TempDir(), "llmgw-local-services")
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return res, fmt.Errorf("localservice: create log dir %s: %w", logDir, err)
	}
	logPath := filepath.Join(logDir, fmt.Sprintf("%s-%d.log", rt.Kind, port))
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return res, fmt.Errorf("localservice: open log file %s: %w", logPath, err)
	}
	defer func() { _ = logFile.Close() }()

	// ④ 拉起。
	cmd := exec.Command(bin, rt.StartCommand[1:]...)
	cmd.Env = append(os.Environ(), opts.Env...)
	if rt.Kind == KindOllama {
		// ollama 默认监听 127.0.0.1:11434；显式钉住端口，别靠默认值。
		cmd.Env = append(cmd.Env, "OLLAMA_HOST="+net.JoinHostPort(host, strconv.Itoa(port)))
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	configureDetachedProcess(cmd)
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("localservice: start %s: %w", rt.DisplayName, err)
	}
	res.Started = true
	res.PID = cmd.Process.Pid
	res.LogPath = logPath

	// ⑤ 回收子进程（避免僵尸）：进程组已分离 ⇒ 网关退出不影响它。
	go func() {
		if werr := cmd.Wait(); werr != nil {
			slog.Warn("localservice: started process exited", "runtime", rt.Kind, "pid", res.PID, "error", werr)
		}
	}()
	slog.Info("localservice: runtime process started", "runtime", rt.Kind, "pid", res.PID, "root", root, "log", logPath)

	// ⑥ 等就绪。
	wait := opts.WaitTimeout
	if wait <= 0 {
		wait = DefaultStartWait
	}
	deadline := time.Now().Add(wait)
	for {
		if pr := Probe(ctx, client, root); pr.Recognized {
			res.Ready = true
			res.Version = pr.Service.Version
			slog.Info("localservice: runtime ready", "runtime", rt.Kind, "root", root, "version", res.Version)
			return res, nil
		}
		if time.Now().After(deadline) {
			return res, fmt.Errorf("localservice: %s not ready within %s (log: %s)", rt.DisplayName, wait, logPath)
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(startPollInterval):
		}
	}
}
