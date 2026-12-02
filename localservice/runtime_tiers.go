package localservice

// runtime_tiers.go —— 「同一运行时的多档端口」的**仓内静态真源**（★ 生产链路读它 ★）。
//
// # 为什么存在（★ 2026-12-02 第 165 轮实测 ★）
//
// 宿主机上 **8081 与 8082 各跑着一个 whisper.cpp server**（★ 正好是目录里的快速档
// 与高精档 ★）⇒ ★ 两档是**两个供应商**（★ whisper-cpp ＋ whisper-cpp-large ★）
// ⇒ ★ ⇒ 扫描结果**必须按档位归并**（★ 否则高精档那台会被整个丢掉 ★）★★
//
// 而**档位信息只来自目录**（★ `provider_catalog` ★）——★ 这是本包的既有纪律：
// **不猜、★ 不从端口大小推断** ★★
//
// ★ 而【谁需要档位、★ 却拿不到 DB】：
//
//   ★ 网关侧（★ admin 端点／worker ★）⇒ ★ **有 DB** ⇒ ★ 直接读 `Catalog.Tiers()` ★
//   ★ 宿主侧 CLI（★ `cmd/localctl` ★）⇒ ★ **没有 DB 连接、★ 也没有管理面凭据** ★
//     ⇒ ★ ⇒ ★ **⇒ 那它凭什么按档位归并？** ★★
//
// ⇒ ★★ **⇒ 就是这份文件**：★ 仓内静态真源 ＋ 门守着它与迁移逐条一致 ★★
//
// # 为什么不是「运行时去解析迁移 SQL」
//
// ★ SQL 解析在生产链路上脆弱（★ 改个空格就失效 ★）⇒ ★ ⇒ **⇒ 仓内解析只放在门里**
// （★ 门是校验器 ★）⇒ ★ ⇒ **⇒ 生产链路读这份【已校验过的】数据文件** ★★★
//
// # 不变量（★ 门 `TestLocalRuntimeTiersMatchCatalogMigration` 守着 ★）
//
// ★ 本文件与 `sql/migrations/startup/*.sql` 里登记的
// ★ `hosting_type`／`default_port` 对**逐条一致** ★
// ⇒ ★⇒ ★ 而迁移是 `provider_catalog` 的**唯一写入途径** ⇒ ★⇒ ★
// **⇒ 本文件是可信的静态真源** ★★★

import (
	_ "embed"
	"errors"
	"strconv"
	"strings"
)

// runtimeTiersTSV 是档位真源文件的内容（★ 内嵌进二进制 ★）。
//
// ★ 为什么 `go:embed` 而不是「读磁盘路径」（★ 2026-12-02 第 165 轮 ★）：
// ★ 读磁盘 ⇒ ★ 要猜文件在哪儿（★ 源码目录？★ 二进制旁边？★ 容器里？★）★
// ⇒ ★⇒ ★ **⇒ 而 `go:embed` 让它跟着二进制走**（★ 宿主／容器都一样 ★）★★
//
//go:embed runtime_tiers.tsv
var runtimeTiersTSV string

// init 解析内嵌的档位真源。
//
// ★ 解析**失败即 panic**：★ 这是**编译期常量**（★ 内嵌文件 ★）⇒ ★
// 解析不过 ⇒ ★ **那是构建期就该发现的问题**（★ 不是运行期能降级的 ★）★
// ⇒ ⇒ ★ **⇒ 而 CLI 侧那个【降级路径】只留给【真的拿不到档位】的情况**
// （★ 网关不可用、★ 而 DB 也连不上 ★）★★
var runtimeTiers map[string][]int

func init() {
	parsed, err := parseRuntimeTiers(runtimeTiersTSV)
	if err != nil {
		// ★ 这是**内嵌常量**解析失败 ⇒ ★ 构建期就该暴露 ⇒ ★ 不用降级 ★
		panic("localservice: 内嵌档位真源解析失败（★ 构建期问题 ★）: " + err.Error())
	}
	runtimeTiers = parsed
}

// parseRuntimeTiers 解析档位真源文本。
//
// ★ 格式：★ `<hosting_type>\t<端口>` ★ 一行一条；★ `#` 开头是注释、★ 空行忽略 ★
func parseRuntimeTiers(text string) (map[string][]int, error) {
	out := map[string][]int{}
	seen := map[string]bool{}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, portStr, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, errors.New(strconv.Itoa(i+1) + " 行：缺 TAB 分隔（★ 格式是 `<hosting_type>\\t<端口>` ★）")
		}
		kind = strings.TrimSpace(kind)
		port, err := strconv.Atoi(strings.TrimSpace(portStr))
		if err != nil {
			return nil, errors.New(strconv.Itoa(i+1) + " 行：端口不是数字（" + portStr + "）")
		}
		if kind == "" {
			return nil, errors.New(strconv.Itoa(i+1) + " 行：hosting_type 为空")
		}
		if port <= 0 {
			return nil, errors.New(strconv.Itoa(i+1) + " 行：端口非正（" + portStr + "）")
		}
		key := kind + "|" + strconv.Itoa(port)
		if seen[key] {
			return nil, errors.New(strconv.Itoa(i+1) + " 行：重复的档位（" + key + "）")
		}
		seen[key] = true
		out[kind] = append(out[kind], port)
	}
	if len(out) == 0 {
		return nil, errors.New("真源里一条档位都没有")
	}
	return out, nil
}

// StaticRuntimeTiers 返回「每个运行时的档位端口」（★ kind → 端口列表 ★）。
//
// ★ 与 `Catalog.Tiers()` **同构**（★ 键＝hosting_type、★ 值＝该 kind 的端口列表 ★）
// ⇒ ★⇒ ★ **⇒ 两边能直接互换**（★ `Options.Tiers` 就是这个形状 ★）★★
//
// ★ 而【什么时候该用哪个】：
//
//	★ 有 DB（★ 网关侧 ★）⇒ ★ **优先 `Catalog.Tiers()`**（★ 那是运行时真源 ★）
//	★ 没有 DB（★ 宿主侧 CLI ★）⇒ ★ 用本函数（★ 仓内静态真源、★ 门守着它一致 ★）
//
// ★ ★★ **而【两者该一致】这件事由门守着**（★
// ★ `TestLocalRuntimeTiersMatchCatalogMigration` ★）★★ ★
func StaticRuntimeTiers() map[string][]int {
	out := make(map[string][]int, len(runtimeTiers))
	for kind, ports := range runtimeTiers {
		out[kind] = append([]int(nil), ports...)
	}
	return out
}
