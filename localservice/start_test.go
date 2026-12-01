package localservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// catalogCapabilityRE 抓迁移里「给 kind='local' 的 catalog 条目写 capabilities」的语句。
//
// ★ 口径要**机械**：手抄端口进 Go 表 ⇒ 两份真源 ⇒ 迟早漂。
//
//	这道门让「Go 兜底表」与「迁移里登记的端口」逐条对拍。
var catalogCapabilityRE = regexp.MustCompile(`(?s)capabilities = \(\s*'(\{.*?\})'::jsonb\s*\)\s*WHERE code = '([a-z0-9\-]+)' AND kind = 'local'`)

// migrationDirs 是「本地 catalog 元数据」的登记处。
//
// ★ 为什么扫目录而不是只盯 671：以后有人再加一个本地运行时条目（迁移号会变），
//
//	本门必须照样抓到 ⇒ 钉「目录」而不是钉「某一个文件」。
var migrationDirs = []string{
	filepath.Join("..", "sql", "migrations", "startup"),
}

// TestDefaultPortsMatchCatalogMigration —— Go 兜底端口表与迁移登记的端口逐条一致。
func TestDefaultPortsMatchCatalogMigration(t *testing.T) {
	catalogPorts := scanCatalogDefaultPorts(t)

	for _, rt := range KnownRuntimes() {
		got, ok := catalogPorts[rt.Kind]
		if !ok {
			t.Errorf("Go 指纹表里的 %q 在迁移里没有对应条目 ⇒ "+
				"要么删掉这个指纹，要么在迁移里补上 catalog 条目（别让两处各说各话）", rt.Kind)
			continue
		}
		if got != rt.DefaultPort {
			t.Errorf("运行 %q 的兜底端口 = %d，迁移登记的是 %d ⇒ "+
				"两份真源漂了（DB 是权威，Go 表必须跟上）", rt.Kind, rt.DefaultPort, got)
		}
	}

	// 反向：迁移里登记的本地运行时，Go 侧必须有指纹（否则它永远认不出来）。
	for kind := range catalogPorts {
		if _, ok := RuntimeByKind(kind); !ok {
			t.Errorf("迁移登记了 hosting_type=%q，但 Go 侧没有对应指纹 ⇒ "+
				"这个本地运行时会被扫到却认不出 ⇒ 补一条指纹", kind)
		}
	}
}

// scanCatalogDefaultPorts 扫出迁移里登记的 hosting_type → default_port。
func scanCatalogDefaultPorts(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, dir := range migrationDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("读迁移目录 %s 失败：%v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读 %s 失败：%v", path, err)
			}
			for _, m := range catalogCapabilityRE.FindAllStringSubmatch(string(raw), -1) {
				var caps struct {
					HostingType string `json:"hosting_type"`
					DefaultPort int    `json:"default_port"`
				}
				if err := json.Unmarshal([]byte(m[1]), &caps); err != nil {
					t.Fatalf("解析 %s 里的 capabilities 失败：%v", path, err)
				}
				if caps.HostingType == "" {
					continue
				}
				if prev, ok := out[caps.HostingType]; ok && prev != caps.DefaultPort {
					t.Errorf("hosting_type=%q 在迁移里出现两个不同端口（%d / %d）⇒ "+
						"迁移之间自相矛盾", caps.HostingType, prev, caps.DefaultPort)
				}
				out[caps.HostingType] = caps.DefaultPort
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("一条本地 catalog 元数据都没扫到（迁移目录：%v）⇒ "+
			"口径失效（多半是迁移格式变了）", migrationDirs)
	}
	return out
}

// TestStartNotStartable —— 认得出家数但**不能机器启动**的运行时 ⇒ 明确报错，
// 而不是假装启动成功。
func TestStartNotStartable(t *testing.T) {
	rt, ok := RuntimeByKind(KindVLLM)
	if !ok {
		t.Fatal("指纹表里没有 vllm")
	}
	_, err := Start(context.Background(), rt, StartOptions{Port: 8123})
	if err == nil {
		t.Fatal("vLLM 不可机器启动，必须报错")
	}
	if !isErrNotStartable(err) {
		t.Errorf("err = %v，want ErrNotStartable", err)
	}
}

// TestStartAlreadyRunning —— 已经在跑 ⇒ 什么都不做（幂等，不重复拉进程）。
func TestStartAlreadyRunning(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/tags":    map[string]any{"models": []any{map[string]any{"name": "m"}}},
		"/api/version": map[string]any{"version": "0.40.18"},
		"/v1/models":   map[string]any{"object": "list", "data": []any{map[string]any{"id": "m"}}},
	})
	root := serverRoot(t, srv)
	hostport := strings.TrimPrefix(root, "http://")
	host, portStr, _ := strings.Cut(hostport, ":")

	res, err := Start(context.Background(), Runtime{
		Kind:         KindOllama,
		DisplayName:  "Ollama",
		DefaultPort:  atoiOrFail(t, portStr),
		StartCommand: []string{"ollama", "serve"},
	}, StartOptions{Host: host, Port: atoiOrFail(t, portStr)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !res.AlreadyRunning {
		t.Error("AlreadyRunning = false，want true")
	}
	if res.Started {
		t.Error("Started = true，want false（已在跑 ⇒ 不该再起一个）")
	}
	if !res.Ready {
		t.Error("Ready = false，want true")
	}
}

// TestStartLaunchesButNeverReady —— 进程拉起来了但服务没就绪 ⇒ 必须**如实报错**
// （把「拉起失败」静默成成功，正是本仓最贵的失败形态）。
func TestStartLaunchesButNeverReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上没有 /bin/sh")
	}
	res, err := Start(context.Background(), Runtime{
		Kind:         "test-runtime",
		DisplayName:  "Test Runtime",
		DefaultPort:  45999,
		StartCommand: []string{"/bin/sh", "-c", "sleep 30"},
	}, StartOptions{
		Host:        "127.0.0.1",
		Port:        45999,
		WaitTimeout: 800 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("服务没就绪，必须报错")
	}
	if !res.Started {
		t.Error("Started = false，want true（进程确实拉起来了）")
	}
	if res.Ready {
		t.Error("Ready = true，want false")
	}
}

// TestStartFindsAlreadyRunningOnNonLoopbackHost —— **服务跑在非回环地址上**
// （★ 容器场景的形态：★ 服务在宿主、★ 网关在容器 ★）⇒ ★ 也要被认出来、
// ★ 且报**它真正在的那个地址**。
//
// ★ 为什么这条重要（2026-12-02 第 148 轮实测）：★ 旧实现只探 `opts.Host`
//   （默认 127.0.0.1）⇒ ★ 容器里那是**容器自己** ⇒ ⇒ 探不到 ⇒ ⇒ 于是把
//   「服务其实已经在跑」误报成「binary not found in PATH」★ ⇒ ★ 用户看到的
//   结论与事实相反 ★★
func TestStartFindsAlreadyRunningOnNonLoopbackHost(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/tags":    map[string]any{"models": []any{map[string]any{"name": "m"}}},
		"/api/version": map[string]any{"version": "0.40.18"},
		"/v1/models":   map[string]any{"object": "list", "data": []any{map[string]any{"id": "m"}}},
	})
	hostport := strings.TrimPrefix(serverRoot(t, srv), "http://")
	_, portStr, _ := strings.Cut(hostport, ":")
	port := atoiOrFail(t, portStr)

	res, err := Start(context.Background(), Runtime{
		Kind:         KindOllama,
		DisplayName:  "Ollama",
		DefaultPort:  port,
		StartCommand: []string{"ollama", "serve"},
	}, StartOptions{
		// ★ 显式的候选主机（★ 模拟「宿主上那个别名」★）：★ Host 留空 ⇒ 走候选集。
		Hosts: []string{"localhost"},
		Port:  port,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !res.AlreadyRunning {
		t.Error("AlreadyRunning = false，want true（★ 候选主机上它在跑 ⇒ 不该说「起不来」★）")
	}
	if res.Started {
		t.Error("Started = true，want false（已在跑 ⇒ 不该再起一个）")
	}
	if !res.Ready {
		t.Error("Ready = false，want true")
	}
	// ★ 报**它真正在的那个地址**（★ 不是默认的回环 ★）。
	if !strings.Contains(res.RootURL, "localhost:"+portStr) {
		t.Errorf("RootURL = %q，want 含 %q（★ 要报它真正在的地址 ★）", res.RootURL, "localhost:"+portStr)
	}
}

// TestStartExplicitHostIsExclusive —— **显式即排他**（★ 沿扫描器那条同款口径 ★）。
//
// ★ 调用方显式给了 Host ⇒ 只探那一个 ⇒ ★ 否则会出现「我说起 A、★ 结果报了
//   B 已经在跑」★ ⇒ 结论指错地方 ★
func TestStartExplicitHostIsExclusive(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/tags":    map[string]any{"models": []any{map[string]any{"name": "m"}}},
		"/v1/models":   map[string]any{"object": "list", "data": []any{map[string]any{"id": "m"}}},
	})
	hostport := strings.TrimPrefix(serverRoot(t, srv), "http://")
	_, portStr, _ := strings.Cut(hostport, ":")
	port := atoiOrFail(t, portStr)

	// ★ PATH 清空 ⇒ 找不到二进制 ⇒ 必然落到「起不来」那条 ⇒ 于是**错误里探过
	//   哪些地址**就是「排他」的证据 ★
	t.Setenv("PATH", "")

	res, err := Start(context.Background(), Runtime{
		Kind:         KindOllama,
		DisplayName:  "Ollama",
		DefaultPort:  port,
		StartCommand: []string{"ollama", "serve"},
	}, StartOptions{
		// ★ 显式 Host = 一个**没人在听**的回环别名（★ 服务只绑在 127.0.0.1 ★）。
		Host:  "127.0.0.2",
		Hosts: []string{"127.0.0.1"},
		Port:  port,
	})
	if err == nil {
		t.Fatal("显式 Host 上没有服务 ⇒ 必须报错（★ 不能拿别的地址顶替 ★）")
	}
	if res.AlreadyRunning {
		t.Error("AlreadyRunning = true，want false（★ 显式 Host 上没有它 ★）")
	}
	msg := err.Error()
	if !strings.Contains(msg, "127.0.0.2") {
		t.Errorf("错误里应带上探过的地址（★ 让人知道去哪儿看 ★），got %q", msg)
	}
	if strings.Contains(msg, "127.0.0.1") {
		t.Errorf("显式 Host ⇒ **只探那一个** ⇒ 错误里不该出现别的候选地址，got %q", msg)
	}
}

// isErrNotStartable 判断错误是否 ErrNotStartable（含包装）。
func isErrNotStartable(err error) bool {
	return err != nil && strings.Contains(err.Error(), ErrNotStartable.Error())
}
