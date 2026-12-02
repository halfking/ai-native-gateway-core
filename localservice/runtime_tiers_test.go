package localservice

// runtime_tiers_test.go —— 「仓内静态档位真源」与「迁移登记」的逐条一致性门。
//
// # 这道门守的是哪条债（★ 2026-12-02 第 165 轮 ★）
//
// ★ 宿主侧 CLI（★ `cmd/localctl` ★）**没有 DB 连接** ⇒ ★ 它按档位归并靠的是
// **★ `localservice/runtime_tiers.tsv`（★ 仓内静态真源 ★）★★ ⇒ ★
//
// ★ ⇒ ★ **⇒ 那么「这份静态真源会不会与 DB 漂移」就是一条真实债务** ★★
//
// ★ 而【漂移的路径有两条】：
//
//	★ ① 迁移里**新增／改了**一个本地运行时的档位 ⇒ ★ 而静态真源**没跟** ★
//	★ ② 静态真源里**手写错了**端口 ⇒ ★ 而 DB 里是对滴 ★
//
// ★ ⇒ ★ **⇒ 本门逐条核对两边**（★ 用迁移 SQL 当真源、★ 因为迁移是
// ★ `provider_catalog` 的**唯一写入途径** ★）★★
//
// # ★ 为什么真源是「迁移 SQL」而不是「真库」（★ 重要 ★）
//
// ★ ★★ **因为真库是【运行态】、★ 而门必须能在【任何机器】上跑**（★ CI 里
// 没有那个用户的 PG ★）⇒ ★⇒ ★ **⇒ 门只能读仓内可复算的东西** ★★ ★★
//
// ★ ⇒ ★ **⇒ 而迁移 SQL 正是【仓内可复算】的那一份**（★ 它是 DB 的写入来源 ★）★★

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestLocalRuntimeTiersMatchCatalogMigration —— 静态真源与迁移登记逐条一致。
//
// ★ 方向一（★ 迁移 ⇒ 真源 ★）：★ 迁移里登记的每个
// ★ `<hosting_type>／<default_port>` 对 ⇒ ★ 静态真源里**必须有一模一样的一条** ★
//
// ★ 方向二（★ 真源 ⇒ 迁移 ★）：★ 静态真源里的每一条 ⇒ ★ 迁移里**必须登记过**
// ★（★ 否则就是一条【凭空多出来的档位】★ ⇒ ★ 而它会让扫描器把某个端口
// ★ 当成独立的一档、★ 而那个档位在目录里**不存在** ★）★★
func TestLocalRuntimeTiersMatchCatalogMigration(t *testing.T) {
	static := StaticRuntimeTiers()

	// 静态真源摊平成「hosting_type|port」的集合（★ 便于逐条比对 ★）。
	staticSet := map[string]bool{}
	for kind, ports := range static {
		for _, p := range ports {
			staticSet[kind+"|"+strconv.Itoa(p)] = true
		}
	}

	// 迁移侧摊平成同一形状。
	migrationSet := map[string]bool{}
	for _, e := range scanCatalogLocalEntries(t) {
		if e.HostingType == "" || e.Port <= 0 {
			continue
		}
		migrationSet[e.HostingType+"|"+strconv.Itoa(e.Port)] = true
	}

	// 方向一：迁移里的每一条，静态真源里都要有。
	for key := range migrationSet {
		if !staticSet[key] {
			kind, port, _ := strings.Cut(key, "|")
			t.Errorf("★ 迁移里登记了 `%s`（hosting_type=%s、★ 端口=%s ★）⇒ ★ "+
				"而仓内静态真源 `localservice/runtime_tiers.tsv` 里**没有**这一档 ⇒ ⇒ "+
				"★ **宿主侧 CLI 会按旧档位归并、★ 多档服务会被合并掉一档** ★⇒ "+
				"★ 修法：★ 在 `runtime_tiers.tsv` 里补一行 `<hosting_type>\\t<端口>` ★",
				key, kind, port)
		}
	}

	// 方向二：静态真源里的每一条，迁移里都要登记过。
	for key := range staticSet {
		if !migrationSet[key] {
			kind, port, _ := strings.Cut(key, "|")
			t.Errorf("★ 仓内静态真源 `localservice/runtime_tiers.tsv` 里有一条 `%s`"+
				"（hosting_type=%s、★ 端口=%s ★）⇒ ★ 而**迁移里没有登记它** ⇒ ⇒ "+
				"★ **目录里不存在这一档** ⇒ ★ 扫描器会把它当独立的一档归并、★ 而那是错的 ★⇒ "+
				"★ 修法：★ 删掉那一行、★ 或在迁移里补上对应的 catalog 条目 ★",
				key, kind, port)
		}
	}
}

// TestLocalRuntimeTiersCoverAllCatalogEntries —— 静态真源的**覆盖率**。
//
// ★ 上面那道门守的是「两边一致」；★ 这道门守的是「**迁移里一条本地条目都没漏**」★
//
// ★ 而【为什么要有它】：★ 上一条门是**集合比对**（★ 两边都有的才算 ★）⇒ ★
// **⇒ 要是迁移解析器整体失效（★ 扫不到条目 ★）⇒ ★ 那条门会「两边都空 ⇒ 全绿」** ★
// ⇒ ★⇒ ★ **⇒ 这条门独立地钉住「迁移侧至少扫到了 N 条」** ★★ ★★
func TestLocalRuntimeTiersCoverAllCatalogEntries(t *testing.T) {
	entries := scanCatalogLocalEntries(t)

	// ★ 迁移侧应当扫到的档位数量（★ 与真源里的条数一致 ★）。
	staticCount := 0
	for _, ports := range StaticRuntimeTiers() {
		staticCount += len(ports)
	}

	migrationCount := 0
	seen := map[string]bool{}
	for _, e := range entries {
		if e.HostingType == "" || e.Port <= 0 {
			continue
		}
		key := e.HostingType + "|" + strconv.Itoa(e.Port)
		if seen[key] {
			continue
		}
		seen[key] = true
		migrationCount++
	}

	if migrationCount == 0 {
		t.Fatalf("★ 迁移侧一条本地档位都没扫到 ⇒ ⇒ ★ **口径失效了**（★ 多半是迁移格式变了 ★）")
	}
	if migrationCount != staticCount {
		t.Errorf("★ 迁移侧扫到 %d 条档位、★ 而静态真源里有 %d 条 ⇒ ⇒ ★ **数量对不上** ⇒ ⇒ "+
			"★ **要么真源漏了、★ 要么真源多了** ⇒ ★ ⇒ ★ 修法：★ 跑一遍上面那道门看是哪条对不上 ★",
			migrationCount, staticCount)
	}
}

// TestParseRuntimeTiersRejectsBadInput —— 真源解析器的**负控**。
//
// ★ 为什么要有它：★ `parseRuntimeTiers` 是**解析外部文本**（★ 哪怕它内嵌在二进制里 ★）★
// ⇒ ★⇒ ★ **⇒ 它的每个拒绝分支都得有牙**（★ 不然解析器「什么都收」⇒ ★ 而真源
// 里的一行笔误会**静默**变成一条假档位 ★）★★
func TestParseRuntimeTiersRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"缺 TAB 分隔", "ollama 11434\n"},
		{"端口不是数字", "ollama\tabc\n"},
		{"hosting_type 为空", "\t11434\n"},
		{"端口非正", "ollama\t0\n"},
		{"端口为负", "ollama\t-1\n"},
		{"重复档位", "ollama\t11434\nollama\t11434\n"},
		{"一条都没有", "# 只有注释\n\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := parseRuntimeTiers(c.text); err == nil {
				t.Errorf("★ 解析器**放过了**一份非法真源（★ %s ★）⇒ ⇒ ★ "+
					"★ 真源里的一行笔误会**静默**变成一条假档位 ★", c.name)
			}
		})
	}
}

// TestParseRuntimeTiersAcceptsGoodInput —— 解析器的**正向**（★ 含注释与空行 ★）。
func TestParseRuntimeTiersAcceptsGoodInput(t *testing.T) {
	got, err := parseRuntimeTiers("# 注释\n\nollama\t11434\nwhisper.cpp\t8081\nwhisper.cpp\t8082\n")
	if err != nil {
		t.Fatalf("★ 合法真源被拒：%v", err)
	}
	if len(got) != 2 {
		t.Fatalf("★ 解析出 %d 个 kind、★ 期望 2 个", len(got))
	}
	if got["ollama"][0] != 11434 {
		t.Errorf("★ ollama 的档位端口 = %v、★ 期望 [11434]", got["ollama"])
	}
	if len(got["whisper.cpp"]) != 2 {
		t.Errorf("★ whisper.cpp 的档位 = %v、★ 期望两档", got["whisper.cpp"])
	}
}

// TestRuntimeTiersFileIsEmbedded —— 静态真源**真的被内嵌进二进制**。
//
// ★ 为什么要有它：★ `go:embed` 写错路径／文件名改了就**静默**编不出内容
// ⇒ ★⇒ ★ **⇒ 门要钉住「内嵌内容非空、★ 且含关键档位」** ★★ ★★
func TestRuntimeTiersFileIsEmbedded(t *testing.T) {
	if strings.TrimSpace(runtimeTiersTSV) == "" {
		t.Fatalf("★ 内嵌的档位真源是空的 ⇒ ⇒ ★ `go:embed` 没生效 ⇒ ★ 宿主侧 CLI 会退回「按 kind 归并」")
	}
	static := StaticRuntimeTiers()
	// ★ whisper.cpp 的两档必须都在（★ 那正是本轮修的那个缺口 ★）。
	ports := static["whisper.cpp"]
	if len(ports) != 2 {
		t.Errorf("★ 静态真源里 whisper.cpp 只有 %d 档（%v）⇒ ⇒ ★ 期望两档（8081／8082）★", len(ports), ports)
	}
	sort.Ints(ports)
	if len(ports) == 2 && (ports[0] != 8081 || ports[1] != 8082) {
		t.Errorf("★ whisper.cpp 的两档端口 = %v、★ 期望 [8081 8082]", ports)
	}
}

// TestRuntimeTiersSourceFileExists —— 静态真源文件**在仓里**（★ 便于人工核对 ★）。
func TestRuntimeTiersSourceFileExists(t *testing.T) {
	path := filepath.Join("runtime_tiers.tsv")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("★ 读 %s 失败：%v", path, err)
	}
	if len(raw) == 0 {
		t.Fatalf("★ %s 是空的", path)
	}
}
