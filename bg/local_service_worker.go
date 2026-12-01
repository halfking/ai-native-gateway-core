package bg

// local_service_worker.go —— 本地推理服务（ollama 等）的周期感知 worker。
//
// # 这个 worker 补的是哪块缺口
//
// 本地推理服务是**宿主机上的、随用随起**的东西：用户今天装了 ollama、pull
// 了模型、起了服务，网关却完全不知道 ⇒ 本地模型不进供应商 ⇒ 路由里看不见。
//
// ⇒ 这个 worker 周期性地：扫描本机（本容器）可达的候选端点 ⇒ 认出运行时 ⇒
//   幂等注册成 kind='local' 供应商 ⇒ 触发既有的模型发现管线。
//
// ★ **复用既有实现，不重写**：模型清单落库仍走 discovery/modelcatalog 这条
//   唯一通路；本 worker 只负责「认出」与「触发」。
// ★ **幂等**：同一服务重复扫到只会更新 base_url，不会产生第二行供应商/凭据。
// ★ **默认只读感知**：autostart 默认关（拉进程是有副作用的动作）。
import (
	"context"
	"log/slog"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// LocalServiceWorkerOptions 是 worker 的构造参数。
type LocalServiceWorkerOptions struct {
	// Interval 是扫描周期（<=0 ⇒ 不启动）。
	Interval time.Duration
	// AutoStart 表示「扫到可机器化启动但没在跑的运行时 ⇒ 拉起来」。
	AutoStart bool
	// Hosts 是候选主机（空 ⇒ 按部署形态自动推导）。
	Hosts []string
	// Encrypt 是凭据加密函数（nil ⇒ 落明文占位值，解密缝容忍）。
	Encrypt func([]byte) (string, error)
	// Trigger 在注册成功后触发模型发现（可为 nil）。
	Trigger func(ctx context.Context, providerID int) error
}

// LocalServiceDB 是 worker 用到的最小 DB 面。
//
// ★ 与 localservice.Querier **同形**（⇒ 可直接喂给它）。
// ★ 收窄成接口（★ 而不是 *pgxpool.Pool ★）⇒ ★ 单测能注入 pgxmock ★
//
//	（★ 与 admin 侧 localServiceDB 同款范式 ★）。
type LocalServiceDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// LocalServiceWorker 周期扫描本地推理服务并注册为供应商。
type LocalServiceWorker struct {
	*BaseWorker

	pool      LocalServiceDB
	interval  time.Duration
	autoStart bool
	hosts     []string
	encrypt   func([]byte) (string, error)
	trigger   func(ctx context.Context, providerID int) error
	// scan 是扫描器的注入面（nil ⇒ 真扫描）。
	//
	// ★ 单测注入假扫描结果 ⇒ worker 的编排逻辑（登记计数、跳过语义、错误处理）
	//   可被钉住，★ 而不必依赖「本机恰好跑着 ollama」★★
	scan func(ctx context.Context, hosts []string, ports []int) localservice.ScanReport

	mu         sync.Mutex
	lastRun    time.Time
	lastErr    error
	found      int
	registered int
	skipped    int
}

// LocalServiceOptionsFromSettings 从 settings 读出本地服务 worker 的参数。
//
// ★ 间隔与开关走 settings（HotReload）⇒ 运维不用重启网关就能调周期；
//
//	而**扫描端口**不在这儿 —— 它来自 DB 的 provider_catalog（目录真源）。
func LocalServiceOptionsFromSettings(encrypt func([]byte) (string, error), trigger func(ctx context.Context, providerID int) error) LocalServiceWorkerOptions {
	opts := LocalServiceWorkerOptions{
		Interval:  time.Duration(settings.GetPlatformInt("local_service.autoscan_interval_seconds", 300)) * time.Second,
		AutoStart: settings.GetPlatformBool("local_service.autostart_enabled", false),
		Encrypt:   encrypt,
		Trigger:   trigger,
	}
	if hosts := strings.TrimSpace(settings.GetPlatformString("local_service.hosts", "")); hosts != "" {
		for _, h := range strings.Split(hosts, ",") {
			if h = strings.TrimSpace(h); h != "" {
				opts.Hosts = append(opts.Hosts, h)
			}
		}
	}
	return opts
}

// NewLocalServiceWorker 构造 worker。
func NewLocalServiceWorker(pool LocalServiceDB, opts LocalServiceWorkerOptions) *LocalServiceWorker {
	return &LocalServiceWorker{
		BaseWorker: NewBaseWorker("local_service_worker"),
		pool:       pool,
		interval:   opts.Interval,
		autoStart:  opts.AutoStart,
		hosts:      opts.Hosts,
		encrypt:    opts.Encrypt,
		trigger:    opts.Trigger,
	}
}

// Start 启动周期扫描（幂等；interval<=0 ⇒ 不启动）。
//
// ★ 启动时**先跑一轮**：用户刚起的 ollama 不该再等一个周期才被认出来。
func (w *LocalServiceWorker) Start(ctx context.Context) {
	if w == nil || w.pool == nil {
		return
	}
	if w.interval <= 0 {
		slog.Info("local service worker disabled (interval<=0)")
		return
	}
	w.BaseWorker.Start(ctx, w.run) //nolint:errcheck // 已启动/已停止时静默不重复拉起
	slog.Info("local service worker started", "interval", w.interval.String(), "autostart", w.autoStart)
}

// run 是监督循环体（BaseWorker 负责 panic 自愈与退避重启）。
func (w *LocalServiceWorker) run(ctx context.Context) {
	w.RunOnce(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.RunOnce(ctx)
		}
	}
}

// RunOnce 跑一轮「感知 ⇒ 注册」。
func (w *LocalServiceWorker) RunOnce(ctx context.Context) error {
	if w == nil || w.pool == nil {
		return nil
	}
	found, registered, skipped, err := w.runOnce(ctx)

	w.mu.Lock()
	w.lastRun = time.Now()
	w.lastErr = err
	w.found = found
	w.registered = registered
	w.skipped = skipped
	w.mu.Unlock()

	if err != nil {
		slog.Warn("local service worker: cycle failed", "error", err)
		return err
	}
	slog.Info("local service worker: cycle done",
		"found", found, "registered", registered, "skipped", skipped)
	return nil
}

// runOnce 是实际的一轮（返回值便于单测断言）。
func (w *LocalServiceWorker) runOnce(ctx context.Context) (found, registered, skipped int, err error) {
	cat, err := localservice.LoadCatalog(ctx, w.pool)
	if err != nil {
		return 0, 0, 0, err
	}

	opts := localservice.Options{Hosts: w.hosts, Ports: cat.Ports()}
	var report localservice.ScanReport
	if w.scan != nil {
		report = w.scan(ctx, opts.Hosts, opts.Ports)
	} else {
		report = localservice.NewScanner(opts).Scan(ctx)
	}
	found = len(report.Services)

	// 可选：把「装了但没跑」的运行时拉起来（默认关）。
	if w.autoStart {
		w.startMissingRuntimes(ctx, cat)
	}

	reg := &localservice.Registrar{
		DB:      w.pool,
		Catalog: cat,
		Encrypt: w.encrypt,
		Trigger: w.trigger,
	}
	for _, svc := range report.Services {
		res, rerr := reg.Register(ctx, svc)
		if rerr != nil {
			slog.Warn("local service worker: register failed", "kind", svc.Kind, "error", rerr)
			skipped++
			continue
		}
		if res.Skipped != "" {
			skipped++
			slog.Info("local service worker: skipped", "kind", svc.Kind, "reason", res.Skipped)
			continue
		}
		registered++
		slog.Info("local service worker: registered",
			"kind", svc.Kind, "provider_id", res.ProviderID,
			"created", res.Created, "base_url_changed", res.BaseURLChanged)
	}
	return found, registered, skipped, nil
}

// startMissingRuntimes 拉起「目录里有、但当前没在跑」的运行时。
//
// ★ 只拉**可机器化启动**的运行时（StartCommand 非空）⇒ 依赖模型路径/GUI 的
//
//	运行时不会被瞎拉（那会变成「假装能自动起」）。
//
// ★ 二进制不在 PATH ⇒ 跳过（宿主侧可装可卸，网关不该替用户装）。
// ★★★ **「在跑」的判定要覆盖**所有候选主机**（★ 本轮修的一处真缺陷 ★★★）：
//
//	容器化部署下，★ 宿主机上的 ollama 跑在 `host.docker.internal:11434` ★
//	⇒ 若只探 `127.0.0.1` ⇒ ★ 探不到 ⇒ ★ **于是又去拉起第二个 ollama** ★
//	⇒ ⇒ **两个实例抢同一份模型目录、★ 端口还各占一个** ⇒ ★ **必须覆盖全部候选主机** ★
func (w *LocalServiceWorker) startMissingRuntimes(ctx context.Context, cat *localservice.Catalog) {
	hosts := w.hosts
	if len(hosts) == 0 {
		hosts = localservice.DefaultHosts()
	}
	for _, rt := range localservice.KnownRuntimes() {
		if len(rt.StartCommand) == 0 {
			continue
		}
		if _, ok := cat.ByKind(rt.Kind); !ok {
			continue // 目录里没有这个本地条目 ⇒ 不归网关管
		}
		if _, err := exec.LookPath(rt.StartCommand[0]); err != nil {
			continue // 没装 ⇒ 不管
		}
		// 任一候选主机上该端口已经在答 ⇒ 已在跑，不动它。
		if w.anyHostServing(ctx, hosts, rt.DefaultPort) {
			continue
		}
		res, err := localservice.Start(ctx, rt, localservice.StartOptions{})
		if err != nil {
			slog.Warn("local service worker: autostart failed", "kind", rt.Kind, "error", err)
			continue
		}
		slog.Info("local service worker: autostarted", "kind", rt.Kind, "pid", res.PID, "root", res.RootURL)
	}
}

// anyHostServing 报告候选主机里是否有任一台在该端口上答着。
func (w *LocalServiceWorker) anyHostServing(ctx context.Context, hosts []string, port int) bool {
	for _, host := range hosts {
		root := "http://" + net.JoinHostPort(host, strconv.Itoa(port))
		if localservice.Probe(ctx, nil, root).Recognized {
			return true
		}
	}
	return false
}

// Status 返回 worker 状态（报告/健康面用）。
func (w *LocalServiceWorker) Status() map[string]any {
	if w == nil {
		return map[string]any{"status": "disabled"}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	status := map[string]any{
		"started":    w.Started(),
		"interval":   w.interval.String(),
		"autostart":  w.autoStart,
		"last_run":   w.lastRun,
		"found":      w.found,
		"registered": w.registered,
		"skipped":    w.skipped,
	}
	if w.lastErr != nil {
		status["last_error"] = w.lastErr.Error()
	}
	return status
}

// SetScan 注入扫描器（单测用；nil ⇒ 恢复真扫描）。
func (w *LocalServiceWorker) SetScan(fn func(ctx context.Context, hosts []string, ports []int) localservice.ScanReport) {
	if w == nil {
		return
	}
	w.scan = fn
}
