package frontendcontractguard

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// feCallRE 匹配前端的 `req<T>('METHOD', 'path')` 与 `req<T>('path')` 调用点。
var feCallRE = regexp.MustCompile(`req<\s*([A-Za-z_$][\w$]*)\s*>\(\s*(?:'([A-Z]+)'\s*,\s*)?['` + "`" + `]([^'` + "`" + `]+)['` + "`" + `]`)

// feFileRE 匹配接口声明。
var feIfaceRE = regexp.MustCompile(`export\s+interface\s+([A-Za-z_$][\w$]*)`)

// TestZZMeasureFieldLayer —— ★ 字段层全量测量（★ L224 轮 L224-2 ★）。
func TestProbeFieldLayerCoverage(t *testing.T) {
	// ★★★ **★ 为什么它默认不跑（★ 一条量具纪律 ★）★★★ ★
	//
	//	★ 本文件是**量具**（★ 打印覆盖漏斗 ★）⇒ ★ **不是判据**（★ 它从不判红 ★）★
	//	★ ⇒ ★ 按仓内既有纪律（「量具不该进门」★）⇒ ★ **不进载体** ★
	//	★ ⇒ ★ 需要数字时显式打开：★ `FRONTEND_CONTRACT_PROBE=1 go test ./internal/frontendcontractguard/ -run ProbeFieldLayer -v` ★
	//	★
	//	★ **★ 为什么「默认 SKIP」在这道门里不是盲区（★ 沿 L221 轮的教训 ★）★★：
	//
	//	★ 那条教训是「**恒 SKIP 的判据**是盲区不是绿灯」⇒ ★ 说的是**判据** ★
	//	★ ⇒ ★ 本文件**从不判红** ⇒ ★ 它 SKIP 的时候**没有任何「绿灯」被发出去** ★
	//	★ ⇒ ★ **零误报风险** ★★（★ 而真判据 19 组负控**全部无条件跑** ★）★★
	if os.Getenv("FRONTEND_CONTRACT_PROBE") == "" {
		t.Skip("★ 量具：★ 设 FRONTEND_CONTRACT_PROBE=1 才跑（★ 它只打印覆盖漏斗、★ 从不判红 ★）")
	}
	root, _ := os.Getwd()
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		root = filepath.Dir(root)
	}
	idx, err := buildGoRouteIndex(root)
	if err != nil {
		t.Fatalf("route index: %v", err)
	}

	type feSite struct {
		file   string
		iface  string
		method string
		path   string
	}
	var sites []feSite
	apiDirs := []string{"web/src/api", "web-mobile/src/api"}
	for _, dir := range apiDirs {
		filepath.Walk(filepath.Join(root, dir), func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".ts") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			src := string(b)
			for _, m := range feCallRE.FindAllStringSubmatch(src, -1) {
				sites = append(sites, feSite{
					file:   rel,
					iface:  m[1],
					method: m[2],
					path:   m[3],
				})
			}
			return nil
		})
	}
	t.Logf("★ 前端 API 调用点：%d", len(sites))

	type stat struct{ total, matched, shaped, comparable, mismatch int }
	var s stat
	var drift []string
	var cands []string
	for _, site := range sites {
		s.total++
		matches := idx.routesFor(site.path)
		if len(matches) == 0 {
			continue
		}
		s.matched++
		exact := normalizeRoutePath(matches[0].Path) == normalizeRoutePath(site.path)
		// ★ 路由 handler 的声明文件 ⇒ ★ 提取形状 ★
		file, ok := idx.declFileOf(matches[0].Handler, dirOf(matches[0].File))
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			continue
		}
		shape, err := goResponseShapeOf(string(b), matches[0].Handler)
		if err != nil {
			t.Logf("★ ★提取失败★ %s ⇒ %s#%s：%v", site.path, file, matches[0].Handler, err)
			continue
		}
		s.shaped++
		// ★ 前端声明的字段 ★
		fb, err := os.ReadFile(filepath.Join(root, site.file))
		if err != nil {
			continue
		}
		req, opt := tsFields(string(fb), site.iface)
		if len(req) == 0 && len(opt) == 0 {
			continue
		}
		s.comparable++
		all := shape.All()
		always := shape.Always
		var over, missing []string
		for _, f := range req {
			if !contains(always, f) {
				over = append(over, f)
			}
		}
		for _, f := range append(append([]string{}, req...), opt...) {
			if !contains(all, f) {
				missing = append(missing, f)
			}
		}
		if len(over) > 0 || len(missing) > 0 {
			s.mismatch++
			drift = append(drift, site.file+" :: "+site.iface+" :: "+site.method+" "+site.path+
				" ⇒ 必填越界["+strings.Join(over, ",")+"] 死声明["+strings.Join(missing, ",")+"]")
		}
		// ★ 扩面候选：★ **精确路由匹配**（★ handler 自己 owns 响应、★ 不是子路由分发器 ★）
		//   ＋ 形状与声明都提取得出 ＋ **零差异** ★
		if exact && len(over) == 0 && len(missing) == 0 {
			cands = append(cands, site.file+" :: "+site.iface+" :: "+site.method+" "+site.path+
				" ⇒ "+file+"#"+matches[0].Handler)
		}
	}
	sort.Strings(drift)
	t.Logf("★ 调用点 %d ⇒ 命中路由 %d ⇒ 形状可提取 %d ⇒ 前端声明可提取 %d ⇒ **有差异 %d**",
		s.total, s.matched, s.shaped, s.comparable, s.mismatch)
	sort.Strings(cands)
	t.Logf("★ 扩面候选（精确路由 ＋ 零差异）：%d", len(cands))
	for i, c := range cands {
		if i >= 80 {
			t.Logf("★ …（还有 %d 条）", len(cands)-i)
			break
		}
		t.Logf("★ %s", c)
	}
	for i, d := range drift {
		if i >= 60 {
			t.Logf("★ …（还有 %d 条）", len(drift)-i)
			break
		}
		t.Logf("★ %s", d)
	}
}
