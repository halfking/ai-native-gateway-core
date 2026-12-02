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
	"strings"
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
	// Hosts 是「已经在跑吗」的候选主机（★ 空 ⇒ DefaultHosts() ★）。
	//
	// ★ 为什么需要它（2026-12-02 第 148 轮实测）：★ 调用方没给 Host 时，★
	//   **不能只探回环** —— ★ 容器里 127.0.0.1 指的是**容器自己**（★ 而用户的
	//   服务跑在**宿主**上 ★）⇒ ⇒ 探不到 ⇒ ★ 于是把「服务其实已经在跑」误报成
	//   「binary not found in PATH」★ ⇒ ★ 用户看到的结论与事实相反 ★★
	//   ⇒ ★ 而 DefaultHosts() 在容器内**含 host.docker.internal** ⇒ 那一栏才是
	//   「宿主上的服务」的真实地址 ★
	//
	// ★ 语义与扫描器同款：★ **显式即排他**（★ 见 startProbeHosts ★）。
	Hosts []string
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

// startProbeHosts 组出「已经在跑吗」的候选主机清单。
//
// ★ **显式即排他**（★ 沿扫描器那条同款口径 ★：★ `localservice/scan.go` 的
//
//	「给了显式端点就只扫那些」★）：★ 调用方显式给了 Host ⇒ **只探那一个**
//	（★ 否则会出现「我说起 A、★ 结果报了 B 已经在跑」★ ⇒ 结论指错地方 ★）；
//	★ 没给 ⇒ ★ 按 **StartOptions.Hosts ＋ DefaultHosts()** 探一遍（★ 容器内
//	DefaultHosts 含 host.docker.internal ⇒ 那是「宿主上的服务」的真实地址 ★）。
func startProbeHosts(opts StartOptions) []string {
	if h := strings.TrimSpace(opts.Host); h != "" {
		return []string{h}
	}
	var out []string
	seen := map[string]bool{}
	add := func(h string) {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		out = append(out, h)
	}
	for _, h := range opts.Hosts {
		add(h)
	}
	for _, h := range DefaultHosts() {
		add(h)
	}
	return out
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
	//
	// ★ **探哪些地址**：★ 见 startProbeHosts —— ★ 容器里只探回环会探不到「跑在
	//   宿主上的服务」⇒ ⇒ 于是把「已经在跑」误报成「起不来」★★
	probed := make([]string, 0, 4)
	for _, h := range startProbeHosts(opts) {
		root := "http://" + net.JoinHostPort(h, strconv.Itoa(port))
		probed = append(probed, root)
		if pr := Probe(ctx, client, root); pr.Recognized {
			res.AlreadyRunning = true
			res.Ready = true
			res.Version = pr.Service.Version
			// ★ 报**它真正在的那个地址**（★ 容器场景下通常不是 127.0.0.1 ★）。
			res.RootURL = root
			slog.Info("localservice: runtime already running",
				"runtime", rt.Kind, "root", root, "version", res.Version)
			return res, nil
		}
	}

	// ② 找二进制。
	bin, err := exec.LookPath(rt.StartCommand[0])
	if err != nil {
		res.Hint = rt.StartHint
		return res, fmt.Errorf("localservice: %s binary %q not found in PATH (start hint: %s; probed: %s): %w",
			rt.DisplayName, rt.StartCommand[0], rt.StartHint, strings.Join(probed, ", "), err)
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
			// ★ ★★ **拉起失败 ⇒ 把进程收掉**（★ 2026-12-02 审计轮真缺陷 ★★）：
			//   进程被 detach（进程组已分离）⇒ 网关退出不影响它 ⇒ **它会一直活着**
			//   ⇒ ⇒ 而 worker 的 `startMissingRuntimes` 只在**拉起前**探「在不在跑」
			//   ⇒ ⇒ 下一轮它**仍然探不到**（半死不活的服务不答话）
			//   ⇒ ⇒ **又拉起第二个** ⇒ ★ 两个实例抢同一份模型目录、各占一个端口 ★
			//   ⇒ ⇒ 且每轮泄一个 `cmd.Wait()` goroutine ⇒ ★ 进程/句柄泄漏 ★
			//   ⇒ ★★ 故：未就绪 ⇒ **杀掉刚拉起的进程组**、再返回错误 ★★
			killStartedProcess(cmd)
			return res, fmt.Errorf("localservice: %s not ready within %s (log: %s)", rt.DisplayName, wait, logPath)
		}
		select {
		case <-ctx.Done():
			// ★ 同理：调用方取消（超时/断开）⇒ 收掉刚拉起的进程 ⇒
			//   否则它留在后台占着端口（★ 与上面同一类泄漏 ★）。
			killStartedProcess(cmd)
			return res, ctx.Err()
		case <-time.After(startPollInterval):
		}
	}
}

// killStartedProcess 收掉刚拉起但**没就绪**的子进程。
//
// ★ 平台相关的「杀整个进程组」在 start_unix.go / start_windows.go 里
//   （Unix 有进程组、Windows 没有 ⇒ 两边语义**如实不同**）。
// ★ ★ 杀完**不**再 Wait：⑤ 已经起了一个 `cmd.Wait()` 的回收 goroutine
//   ⇒ ★ 两个 Wait 抢同一个进程 ⇒ 其中一个必报 "waitid: no child processes"
//   ⇒ ★ 故：只发信号，回收交给那个 goroutine ★
func killStartedProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	killProcessGroup(cmd)
}
