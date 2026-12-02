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
//
// ★ 2026-12-02 第 155 轮修订（★ 修「门的盲区」 ★）：★ 原来这道门只认
//
//	**UPDATE 形态** ⇒ ⇒ migration 911 的**多行 INSERT 形态**它**从来没看见**
//	⇒ ⇒ macos-say 与 whisper.cpp **从未进过这道门** ⇒ ⇒ 门是**假绿** ★
//	⇒ ★ 而 macos-say 恰恰是「被 /health ⇒ MLX 松判据抢走」的那一族 ⇒
//	⇒ 盲区与缺陷**指向同一个方向** ⇒ ★ 门必须看得见 INSERT 形态 ★
func TestDefaultPortsMatchCatalogMigration(t *testing.T) {
	entries := scanCatalogLocalEntries(t)

	// 按 hosting_type 归并（★ 一个 hosting_type 可以有多个 code ⇒ 多档 ★）。
	byHosting := map[string][]catalogLocalEntry{}
	for _, e := range entries {
		if e.HostingType == "" {
			continue
		}
		byHosting[e.HostingType] = append(byHosting[e.HostingType], e)
	}

	// 正向：Go 指纹表里的每种运行时，目录里都要有对应条目、端口要对上。
	for _, rt := range KnownRuntimes() {
		got := byHosting[rt.Kind]
		if len(got) == 0 {
			t.Errorf("Go 指纹表里的 %q 在迁移里没有对应条目 ⇒ "+
				"要么删掉这个指纹，要么在迁移里补上 catalog 条目（别让两处各说各话）", rt.Kind)
			continue
		}
		for _, e := range got {
			if !e.Participates {
				continue
			}
			if e.Port != rt.DefaultPort {
				t.Errorf("运行 %q（code=%q）的兜底端口 = %d，迁移登记的是 %d ⇒ "+
					"两份真源漂了（DB 是权威，Go 表必须跟上）", rt.Kind, e.Code, rt.DefaultPort, e.Port)
			}
		}
	}

	// 反向：迁移里登记的本地运行时，Go 侧必须有指纹（否则它永远认不出来）。
	//
	// ★ 只对**参与**的条目生效（★ = 有非空 models_endpoint_template ★）：
	//
	//	★ whisper.cpp 两条的 models_endpoint_template 是 NULL（★ 它们只说
	//	  /inference 方言 ★）⇒ ★ 它们**不在扫描器的射程内**（★ 端口不进
	//	  cat.Ports() ★）⇒ ⇒ 不能拿「Go 侧缺指纹」去红它们 ⇒ ★ 否则门会
	//	  逼着人写一条**永远认不出**的指纹 ★
	for hostingType, list := range byHosting {
		for _, e := range list {
			if !e.Participates {
				continue
			}
			if _, ok := RuntimeByKind(hostingType); !ok {
				t.Errorf("迁移登记了 hosting_type=%q（code=%q），但 Go 侧没有对应指纹 ⇒ "+
					"这个本地运行时会被扫到却认不出 ⇒ 补一条指纹", hostingType, e.Code)
			}
		}
	}

	// 自相矛盾：同一 hosting_type 下**参与**的条目出现两个不同端口。
	for hostingType, list := range byHosting {
		ports := map[int]bool{}
		for _, e := range list {
			if !e.Participates {
				continue
			}
			ports[e.Port] = true
		}
		if len(ports) > 1 {
			t.Errorf("hosting_type=%q 在迁移里出现 %d 个不同端口 ⇒ "+
				"迁移之间自相矛盾", hostingType, len(ports))
		}
	}
}

// TestCatalogScanSeesInsertFormEntries —— 门**必须看得见 INSERT 形态**的条目。
//
// ★ 这是一条**独立**的判据（★ 不依赖「门恰好红了才被发现」 ★）：★ 门是假绿的
//
//	时候**不会红** ⇒ ⇒ 只能另立一条「门看得见哪些条目」的自检 ★
//
// ★ 钉住 migration 911 那三条（★ whisper-cpp / whisper-cpp-large / macos-say ★）
func TestCatalogScanSeesInsertFormEntries(t *testing.T) {
	entries := scanCatalogLocalEntries(t)
	got := map[string]catalogLocalEntry{}
	for _, e := range entries {
		got[e.Code] = e
	}

	// 正例：macos-say（★ INSERT 形态 ＋ 有模型端点 ⇒ 参与 ★）。
	ms, ok := got["macos-say"]
	if !ok {
		t.Fatalf("门没看见 migration 911 的 macos-say 条目（★ INSERT 形态解析有盲区 ★）")
	}
	if ms.HostingType != KindMacosSay {
		t.Errorf("macos-say 的 hosting_type = %q，want %q", ms.HostingType, KindMacosSay)
	}
	if ms.Port != 8086 {
		t.Errorf("macos-say 的 default_port = %d，want 8086", ms.Port)
	}
	if !ms.Participates {
		t.Error("macos-say 有 models_endpoint_template ⇒ 该参与自动感知 ⇒ Participating 应为 true")
	}

	// 正例：whisper.cpp 两条看得见（★ 但**不参与** ★）。
	for _, code := range []string{"whisper-cpp", "whisper-cpp-large"} {
		e, ok := got[code]
		if !ok {
			t.Fatalf("门没看见 migration 911 的 %s 条目（★ INSERT 形态解析有盲区 ★）", code)
		}
		if e.HostingType != "whisper.cpp" {
			t.Errorf("%s 的 hosting_type = %q，want whisper.cpp", code, e.HostingType)
		}
		if e.Participates {
			t.Errorf("%s 的 models_endpoint_template 是 NULL ⇒ 不该参与自动感知", code)
		}
	}
}

// catalogLocalEntry 是从迁移里解析出来的一条 kind='local' 目录条目。
type catalogLocalEntry struct {
	// Code 是目录 code（★ 如 ollama / macos-say ★）。
	Code string
	// HostingType 是 capabilities.hosting_type（★ 与探测结果对接的键 ★）。
	HostingType string
	// Port 是 capabilities.default_port。
	Port int
	// Participates 表示这条条目**参与**「自动感知模型」的流程。
	//
	// ★ 口径 = **有非空 models_endpoint_template** ⇒ ★ 与
	//
	//	`localservice.LoadCatalog` 的过滤口径**逐字一致**（★ 同一把尺子 ★）
	//
	// ★ 这道豁免不是放水：★ 不参与的条目**不在扫描器的射程内**（★ 它的端口
	//   不进 `Catalog.Ports()` ★）⇒ ⇒ 「Go 侧缺指纹」对它们**不是缺陷** ★
	Participates bool
}

// scanCatalogLocalEntries 扫出迁移里登记的全部 kind='local' 目录条目。
//
// ★ 两种书写形态都要认（★ 缺一种就是半个盲区 —— 门会**假绿** ★）：
//
//	① UPDATE 形态（★ migration 671 ★）：
//
//		capabilities = ('{…}'::jsonb) WHERE code = 'x' AND kind = 'local'
//
//	② INSERT 形态（★ migration 911 ★）：
//
//		INSERT INTO provider_catalog (code, …, capabilities, …)
//		VALUES (…), (…);
//
// ★ ① 只有 capabilities、★ ② 还带列名（含 models_endpoint_template）⇒
//
//	★ 只有 ② 能判「这条条目参不参与自动感知」⇒ ★ ① 一律按「参与」处理
//	（★ 保守方向：★ 宁可门吵、★ 不要门瞎 ★）
func scanCatalogLocalEntries(t *testing.T) []catalogLocalEntry {
	t.Helper()
	var out []catalogLocalEntry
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
			out = append(out, scanCatalogUpdateEntries(t, path, string(raw))...)
			out = append(out, scanCatalogInsertEntries(t, path, string(raw))...)
		}
	}
	if len(out) == 0 {
		t.Fatalf("一条本地 catalog 元数据都没扫到（迁移目录：%v）⇒ "+
			"口径失效（多半是迁移格式变了）", migrationDirs)
	}
	return out
}

// scanCatalogUpdateEntries 抓 UPDATE 形态的本地目录条目。
func scanCatalogUpdateEntries(t *testing.T, path, raw string) []catalogLocalEntry {
	t.Helper()
	var out []catalogLocalEntry
	for _, m := range catalogCapabilityRE.FindAllStringSubmatch(raw, -1) {
		caps := parseCatalogCapabilities(t, path, m[1])
		if caps.HostingType == "" {
			continue
		}
		out = append(out, catalogLocalEntry{
			Code:        m[2],
			HostingType: caps.HostingType,
			Port:        caps.DefaultPort,
			// ★ UPDATE 形态看不到 models_endpoint_template ⇒ 按「参与」处理
			//   （★ 保守方向 ★）。
			Participates: true,
		})
	}
	return out
}

// scanCatalogInsertEntries 抓 INSERT 形态的本地目录条目。
func scanCatalogInsertEntries(t *testing.T, path, raw string) []catalogLocalEntry {
	t.Helper()
	var out []catalogLocalEntry
	for _, row := range sqlInsertRows(raw, "provider_catalog") {
		kind, ok := row.Field("kind")
		if !ok || !strings.EqualFold(strings.TrimSpace(sqlUnquote(kind)), "local") {
			continue
		}
		capsRaw, ok := row.Field("capabilities")
		if !ok {
			continue
		}
		caps := parseCatalogCapabilities(t, path, sqlUnquote(capsRaw))
		if caps.HostingType == "" {
			continue
		}
		code, _ := row.Field("code")
		modelsEndpoint, _ := row.Field("models_endpoint_template")
		out = append(out, catalogLocalEntry{
			Code:        sqlUnquote(code),
			HostingType: caps.HostingType,
			Port:        caps.DefaultPort,
			// ★ 参与口径 = 有非空 models_endpoint_template（★ 同 LoadCatalog ★）。
			Participates: !sqlIsNull(modelsEndpoint) && sqlUnquote(modelsEndpoint) != "",
		})
	}
	return out
}

// parseCatalogCapabilities 解析目录条目的 capabilities JSON。
//
// ★ 取值走 `ParseCapabilities`（★ 同一把尺子 ★）；★ 但**坏 JSON 要当场红**
//
//	（★ 解析器本身把坏 JSON 吞成零值 ⇒ ★ 门不能跟着吞 ⇒ ★ 否则又是假绿 ★）
func parseCatalogCapabilities(t *testing.T, path, raw string) Capabilities {
	t.Helper()
	raw = strings.TrimSpace(raw)
	if !json.Valid([]byte(raw)) {
		t.Fatalf("%s 里的 capabilities 不是合法 JSON：%q", path, raw)
	}
	return ParseCapabilities(raw)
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
