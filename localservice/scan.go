package localservice

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

// 环境变量（全部可选；未设置时走默认候选集）。
//
// ★ 命名与仓库既有风格一致（LLM_GATEWAY_ 前缀 + 大写下划线）。
const (
	// EnvLocalHosts 覆盖候选主机（逗号分隔）。
	EnvLocalHosts = "LLM_GATEWAY_LOCAL_HOSTS"
	// EnvLocalPorts 覆盖候选端口（逗号分隔）。
	EnvLocalPorts = "LLM_GATEWAY_LOCAL_PORTS"
	// EnvLocalEndpoints 追加显式候选端点（host:port，逗号分隔）。
	EnvLocalEndpoints = "LLM_GATEWAY_LOCAL_ENDPOINTS"
)

// 容器内访问宿主机的标准主机名（Docker Desktop / docker-compose 都会注入）。
const dockerHostAlias = "host.docker.internal"

// Endpoint 是一个候选端点。
type Endpoint struct {
	Host string
	Port int
}

// Root 拼出该端点的服务根 URL。
func (e Endpoint) Root() string {
	host := e.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]" // IPv6 字面量
	}
	return "http://" + host + ":" + strconv.Itoa(e.Port)
}

// Options 是扫描器的配置。
type Options struct {
	// HTTPClient 是探测用的客户端（nil ⇒ 默认短超时客户端）。
	HTTPClient *http.Client
	// Hosts 是候选主机（nil ⇒ 由 DefaultHosts 推导）。
	Hosts []string
	// Ports 是候选端口（nil ⇒ DefaultPorts 兜底表）。
	Ports []int
	// Endpoints 是显式候选端点（追加，不替换）。
	Endpoints []Endpoint
	// MaxConcurrent 限制并发探测数（0 ⇒ 默认 8）。
	MaxConcurrent int
}

// ProbeAttempt 是一次候选端点的探测结论（报告用）。
type ProbeAttempt struct {
	// Root 是被探的服务根。
	Root string `json:"root"`
	// Recognized 表示认出了一种本地推理服务。
	Recognized bool `json:"recognized"`
	// Kind 是运行时种类（认出来时）。
	Kind string `json:"kind"`
	// Models 是该端点暴露的模型数。
	Models int `json:"models"`
	// Reason 是没认出来的原因（认出来时为空）。
	Reason string `json:"reason"`
}

// ScanReport 是一次扫描的完整结论。
type ScanReport struct {
	// Services 是认出来的服务（按 kind 归并后的结果）。
	Services []Service
	// Attempts 是每个候选端点的探测结论。
	Attempts []ProbeAttempt
}

// Scanner 扫描候选端点，认出本机可达的本地推理服务。
type Scanner struct {
	opts Options
}

// NewScanner 构造扫描器。
func NewScanner(opts Options) *Scanner {
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = 8
	}
	return &Scanner{opts: opts}
}

// Scan 扫描所有候选端点。
//
// ★ 只读：不碰 DB、不改任何状态。
// ★ 同一 kind 在多个端点上都出现时，按**主机优先级**取一个（见 hostPriority）：
//
//	容器内优先 host.docker.internal（那才是「宿主机上跑着的服务」），
//	其次 127.0.0.1 / localhost / ::1。
func (s *Scanner) Scan(ctx context.Context) ScanReport {
	endpoints := s.candidates()
	report := ScanReport{Attempts: make([]ProbeAttempt, 0, len(endpoints))}

	if len(endpoints) == 0 {
		return report
	}

	type result struct {
		attempt ProbeAttempt
		service *Service
	}
	results := make([]result, len(endpoints))
	sem := make(chan struct{}, s.opts.MaxConcurrent)
	var wg sync.WaitGroup
	for i, ep := range endpoints {
		wg.Add(1)
		go func(i int, ep Endpoint) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			root := ep.Root()
			res := Probe(ctx, s.opts.HTTPClient, root)
			if !res.Recognized {
				results[i] = result{attempt: ProbeAttempt{Root: root, Reason: res.Reason}}
				return
			}
			svc := res.Service
			svc.Host, svc.Port = ep.Host, ep.Port
			svc.BaseURL = root + "/v1"
			results[i] = result{
				attempt: ProbeAttempt{Root: root, Recognized: true, Kind: svc.Kind, Models: len(svc.Models)},
				service: svc,
			}
		}(i, ep)
	}
	wg.Wait()

	// 归并：同一 kind 只保留优先级最高的一个端点。
	best := map[string]int{}
	for i, r := range results {
		report.Attempts = append(report.Attempts, r.attempt)
		if r.service == nil {
			continue
		}
		kind := r.service.Kind
		cur, ok := best[kind]
		if !ok || betterEndpoint(r.service, results[cur].service) {
			best[kind] = i
		}
	}
	for _, idx := range best {
		svc := results[idx].service
		if svc == nil {
			continue
		}
		report.Services = append(report.Services, *svc)
	}
	sortServices(report.Services)
	return report
}

// betterEndpoint 判断 a 是否比 b 更该被选中（主机优先级优先，其次端口小者）。
func betterEndpoint(a, b *Service) bool {
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	pa, pb := hostPriority(a.Host), hostPriority(b.Host)
	if pa != pb {
		return pa < pb
	}
	return a.Port < b.Port
}

// hostPriority 给候选主机排序（越小越优先）。
//
// ★ 容器内把 host.docker.internal 排在回环之前：容器里的 127.0.0.1 指的是
//
//	**容器自己**，而用户想接的本地模型通常跑在**宿主机**上。
func hostPriority(host string) int {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case dockerHostAlias:
		return 0
	case "127.0.0.1", "localhost", "::1", "0.0.0.0":
		return 1
	default:
		return 2
	}
}

// candidates 汇总候选端点。
//
// ★ 口径（**显式即排他**）：给了显式端点就**只**扫那些 ——
//
//	显式端点的语义是「就扫这几个」，若还把默认矩阵叠上去，
//	会出现「我说扫 A，结果 B 也被扫了」⇒ 报告与结论都不可信。
//	没给显式端点时，才走 主机 × 端口 的默认矩阵。
func (s *Scanner) candidates() []Endpoint {
	var out []Endpoint
	seen := map[string]bool{}
	add := func(e Endpoint) {
		if e.Host == "" || e.Port <= 0 {
			return
		}
		key := e.Host + ":" + strconv.Itoa(e.Port)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, e)
	}

	if len(s.opts.Endpoints) > 0 {
		for _, e := range s.opts.Endpoints {
			add(e)
		}
		return out
	}
	if env := envEndpoints(); len(env) > 0 {
		for _, e := range env {
			add(e)
		}
		return out
	}
	hosts := s.opts.Hosts
	if len(hosts) == 0 {
		hosts = DefaultHosts()
	}
	ports := s.opts.Ports
	if len(ports) == 0 {
		ports = DefaultPorts()
	}
	for _, h := range hosts {
		for _, p := range ports {
			add(Endpoint{Host: h, Port: p})
		}
	}
	return out
}

// DefaultHosts 返回默认候选主机集。
//
// ★ 容器内**额外**加 host.docker.internal（否则永远扫不到宿主机上的 ollama）。
func DefaultHosts() []string {
	var hosts []string
	seen := map[string]bool{}
	add := func(h string) {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		hosts = append(hosts, h)
	}
	if env := strings.TrimSpace(os.Getenv(EnvLocalHosts)); env != "" {
		for _, h := range strings.Split(env, ",") {
			add(h)
		}
		return hosts
	}
	if InContainer() {
		add(dockerHostAlias)
	}
	add("127.0.0.1")
	add("localhost")
	add("::1")
	return hosts
}

// PrimaryHost 返回本部署下本地服务的**首选主机**。
//
// ★ 与扫描（★ `Scanner.candidates` ★）／启动（★ `startProbeHosts` ★）**同一把尺子**：
// ★ 三者都以 `DefaultHosts()` 为底 ⇒ ★ 容器内首选 `host.docker.internal`
// （★ 容器里的 127.0.0.1 指的是**容器自己** ★）⇒ ★ 原生部署仍是 `127.0.0.1`
// （★ 行为逐字不变 ★）。
//
// ★ 为什么要单独给一个「首选」：★ 凡是**要写死一个本地服务地址**的地方
// （★ 如本地供应商默认 base_url ★），★ 都必须问这一句而不是自己写回环 ——
// ★ 否则就会在容器化部署下写出一个**指向容器自己**的地址 ★
func PrimaryHost() string {
	for _, h := range DefaultHosts() {
		if h = strings.TrimSpace(h); h != "" {
			return h
		}
	}
	return "127.0.0.1"
}

// envEndpoints 读 LLM_GATEWAY_LOCAL_ENDPOINTS（host:port 列表）。
func envEndpoints() []Endpoint {
	env := strings.TrimSpace(os.Getenv(EnvLocalEndpoints))
	if env == "" {
		return nil
	}
	var out []Endpoint
	for _, item := range strings.Split(env, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		host, portStr, ok := strings.Cut(item, ":")
		if !ok {
			continue
		}
		port, err := strconv.Atoi(strings.TrimSpace(portStr))
		if err != nil || port <= 0 {
			continue
		}
		out = append(out, Endpoint{Host: strings.TrimSpace(host), Port: port})
	}
	return out
}

// InContainer 判断当前进程是否跑在容器里。
//
// ★ 判据两条任一命中即可：存在 /.dockerenv；或 /proc/1/cgroup 里出现
//
//	docker / containerd / kubepods。
func InContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	raw, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	s := string(raw)
	for _, marker := range []string{"docker", "containerd", "kubepods"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}
