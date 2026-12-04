package rules_test

// 2026-12-05 L341 轮：窗口配额告警规则的守卫门。
//
// ★ 为什么需要这道门（★ 本轮实测出的真缺陷 ★）：
//
//	① 仓根 `prometheus/rules/window-quota-alerts.yml` **全仓零装载引用**
//	   ⇒ Prometheus 的 rule_files 只装载 `/etc/prometheus/rules/*.yml` 与
//	   `/etc/prometheus/alerts/*.yml|.yaml`，而 compose 只挂载
//	   `./alerts:/etc/prometheus/alerts:ro` ⇒ 仓根那份**从未被装载**
//	   ⇒ 告警面「文件存在」但「不真在跑」
//
//	② 那份文件的 **YAML 缩进错乱**（多处 1/3 空格错位）
//	   ⇒ yaml 解析在 line 2 col 3 / line 8 col 4 即失败
//	   ⇒ 而 docs/WEEK1_DAY3_DEPLOYMENT_GUIDE.md 明确指引运维把它加入
//	   rule_files ⇒ **照做即装载失败**
//
// ★ ⇒ 而【这两条都不该靠人记得】⇒ ⇒ 所以本门把它们**钉住** ★
//
// ★ 而【为什么门里要有「落点」这一条】★★：
// ★ 只验「YAML 能解析」是不够的 —— ★ 一个放在零引用位置的、能解析的 YAML
// ★ **照样不会被装载** ⇒ ⇒ 所以门必须同时验「它在真实装载目录里」★

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// windowQuotaAlertFile 是本门守的那个文件的**仓内路径**。
//
// ★ 落点＝`deploy/prometheus/rules/`（★ compose 挂载 ./rules ＋ 裸机 rule_files
// ★ 只认 /opt/monitoring/prometheus/rules/*.yml ⇒ 落这儿才覆盖两种形态 ★）★
const windowQuotaAlertFile = "deploy/prometheus/rules/window-quota-alerts.yml"

// windowQuotaAlertFileLocal 是**同包内**读取用的相对路径。
//
// ★ 为什么两个路径（★ 测试的 cwd ＝ 包目录 ★）：
// ★ 仓内路径用于「落点判定」（★ 与仓根目录结构对齐 ★），
// ★ 相对路径用于「读文件」（★ 测试进程 cwd ＝ 包目录 ★）★
// ★ 而【两者必须同时成立】⇒ ⇒ 落点判定与实际读的是同一个文件 ★
const windowQuotaAlertFileLocal = "window-quota-alerts.yml"

// prometheusLoadedDirs 是**真实会被 Prometheus 装载**的仓内目录。
//
// ★ 依据：deploy/prometheus/docker-compose.yml 的
// ★   - ./rules:/etc/prometheus/rules:ro
// ★   - ./alerts:/etc/prometheus/alerts:ro
// ★ 而 prometheus-native.yml 的 rule_files 是
// ★   - '/opt/monitoring/prometheus/rules/*.yml'
var prometheusLoadedDirs = []string{
	"deploy/prometheus/rules",
	"deploy/prometheus/alerts",
}

type wqRule struct {
	Alert       string `yaml:"alert"`
	Record      string `yaml:"record"`
	Expr        string `yaml:"expr"`
	For         string `yaml:"for"`
	Labels      map[string]string
	Annotations map[string]string
}

type wqGroup struct {
	Name  string   `yaml:"name"`
	Rules []wqRule `yaml:"rules"`
}

type wqDoc struct {
	Groups []wqGroup `yaml:"groups"`
}

// repoRoot 定位仓根（★ 本测试的 cwd ＝ 包目录 ★）。
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取 cwd 失败：%v", err)
	}
	// ★ deploy/prometheus/rules ⇒ 上溯三级到仓根 ★
	for i := 0; i < 3; i++ {
		dir = filepath.Dir(dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("仓根定位失败（★ %s 无 go.mod ★）：%v", dir, err)
	}
	return dir
}

// TestWindowQuotaAlertsAreLoadable —— 守「YAML 能解析」＋「规则集完整」。
func TestWindowQuotaAlertsAreLoadable(t *testing.T) {
	data, err := os.ReadFile(windowQuotaAlertFileLocal)
	if err != nil {
		t.Fatalf("★ 读 %s 失败：%v（★ 规则文件缺失 ⇒ 告警面不存在 ★）", windowQuotaAlertFileLocal, err)
	}

	var doc wqDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("★ %s **YAML 解析失败**：%v（★ ★ 缩进错乱 ⇒ Prometheus 装载失败 ★）",
			windowQuotaAlertFile, err)
	}

	if len(doc.Groups) != 1 {
		t.Fatalf("★ %s 应有 1 个 group，实测 %d 个", windowQuotaAlertFile, len(doc.Groups))
	}
	g := doc.Groups[0]
	if g.Name != "window_quota_alerts" {
		t.Errorf("★ group 名应是 window_quota_alerts，实测 %q", g.Name)
	}

	// ★ 告警 5 条 ＋ 记录规则 4 条（★ 与交付清单逐条对应 ★）
	wantAlerts := map[string]bool{
		"WindowQuotaWarning":             false,
		"WindowQuotaCritical":            false,
		"WindowQuotaTokensLow":           false,
		"WindowQuotaOverageDetected":     false,
		"WindowQuotaMetricsNotReporting": false,
	}
	wantRecords := map[string]bool{
		"billing:window_quota:usage_ratio:avg":           false,
		"billing:window_quota:usage_ratio:max_by_window": false,
		"billing:window_quota:remaining_tokens:total":    false,
		"billing:window_quota:tenants:by_policy":         false,
	}
	for _, r := range g.Rules {
		if r.Alert != "" {
			if _, ok := wantAlerts[r.Alert]; !ok {
				t.Errorf("★ 出现未登记的告警 %q（★ 清单与实现对不上 ⇒ 登记要同步 ★）", r.Alert)
				continue
			}
			wantAlerts[r.Alert] = true
			if strings.TrimSpace(r.Expr) == "" {
				t.Errorf("★ 告警 %s 的 expr 为空", r.Alert)
			}
			if r.For == "" {
				t.Errorf("★ 告警 %s 的 for 为空（★ 缺 for ⇒ 瞬时抖动即触发 ★）", r.Alert)
			}
		}
		if r.Record != "" {
			if _, ok := wantRecords[r.Record]; !ok {
				t.Errorf("★ 出现未登记的记录规则 %q", r.Record)
				continue
			}
			wantRecords[r.Record] = true
			if strings.TrimSpace(r.Expr) == "" {
				t.Errorf("★ 记录规则 %s 的 expr 为空", r.Record)
			}
		}
	}
	for name, seen := range wantAlerts {
		if !seen {
			t.Errorf("★ 告警 %s 缺失（★ 清单与实现对不上 ⇒ 登记要同步 ★）", name)
		}
	}
	for name, seen := range wantRecords {
		if !seen {
			t.Errorf("★ 记录规则 %s 缺失", name)
		}
	}
}

// TestWindowQuotaNoDataAlertCoversAbsentCase —— 守「无数据告警的两个臂都在」。
//
// ★ 为什么需要（★ 2026-12-05 L342 实测 ★）：
// ★ 原表达式只有 `increase(metric[5m]) == 0` ⇒ ★ 而序列**整个不存在**时
// ★ increase 产出**空向量** ⇒ ⇒ `== 0` 匹配不到 ⇒ ⇒ **指标面完全没数据时
// ★ 这条告警反而不触发**（★ 恰与其本意相反 ★）
// ★ ⇒ 所以必须带 `absent(...)` 臂 ★
//
// ★ 而【absent 的两条仓内教训也一并钉住】★★：
// ★   - 不支持 `by` 子句
// ★   - 标签集为空 ⇒ **不能**与 `on(...)` 做二元匹配（★ 永远匹配不上 ★）
func TestWindowQuotaNoDataAlertCoversAbsentCase(t *testing.T) {
	data, err := os.ReadFile(windowQuotaAlertFileLocal)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", windowQuotaAlertFileLocal, err)
	}
	var doc wqDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("解析 %s 失败：%v", windowQuotaAlertFileLocal, err)
	}

	var found *wqRule
	for _, g := range doc.Groups {
		for i := range g.Rules {
			if g.Rules[i].Alert == "WindowQuotaMetricsNotReporting" {
				found = &g.Rules[i]
			}
		}
	}
	if found == nil {
		t.Fatal("★ 没有 WindowQuotaMetricsNotReporting 规则（★ 无数据告警缺失 ★）")
	}

	expr := found.Expr
	if !strings.Contains(expr, "absent(") {
		t.Errorf("★ 无数据告警**缺 absent 臂**（★ 序列完全不存在时 increase 产出空向量 ⇒ ★ "+
			"没有 absent 臂 ⇒ 指标面全没数据时这条告警反而不触发 ★）\n当前 expr：%s", expr)
	}
	if !strings.Contains(expr, "increase(") {
		t.Errorf("★ 无数据告警**缺 increase 臂**（★ 有序列但采集停摆时需要它 ★）\n当前 expr：%s", expr)
	}
	if !strings.Contains(expr, "or") {
		t.Errorf("★ 无数据告警的两个臂**没有用 or 组合**（★ 语义应是「任一情形都触发」★）\n当前 expr：%s", expr)
	}
	// ★ absent() 不支持 by 子句、★ 且标签集为空 ⇒ **不许**与 on(...) 做二元匹配
	if strings.Contains(expr, "on(") {
		t.Errorf("★ 无数据告警里出现了 `on(`（★ absent() 的标签集是空的 ⇒ ★ "+
			"与 on(...) 永远匹配不上 ⇒ ★ 这是仓内已踩过的坑 ★）\n当前 expr：%s", expr)
	}
}

// TestWindowQuotaAlertsLiveInLoadedDir —— 守「文件在真实装载目录里」。
//
// ★ 这条才是【缺陷②的真正要害】★★：
// ★ 一个「能解析但放在零引用位置」的 YAML ⇒ **照样不被装载** ★
func TestWindowQuotaAlertsLiveInLoadedDir(t *testing.T) {
	dir := filepath.Dir(windowQuotaAlertFile)
	loaded := false
	for _, d := range prometheusLoadedDirs {
		if dir == d {
			loaded = true
			break
		}
	}
	if !loaded {
		t.Errorf("★ %s 在目录 %q，★ 而它**不在任何真实装载目录**里（★ 装载目录＝%v ★）"+
			"⇒ ⇒ ★ **告警面不会被 Prometheus 装载**（★ 这正是本轮修掉的缺陷 ★）",
			windowQuotaAlertFile, dir, prometheusLoadedDirs)
	}

	// ★ 而【反向也要守】：★ 仓内**不许再存在**同名的零引用副本 ★
	// （★ 副本 ＝ 两个真源 ⇒ 改一个另一个就漂 ⇒ 比没有还坏 ★）
	stale := filepath.Join(repoRoot(t), "prometheus", "rules", "window-quota-alerts.yml")
	if _, err := os.Stat(stale); err == nil {
		t.Errorf("★ %s 仍存在（★ 它是**零装载引用**的位置 ⇒ 副本即漂移源 ⇒ 请只保留 %s ★）",
			stale, windowQuotaAlertFile)
	}
}

// TestWindowQuotaAlertMetricsMatchGoSide —— 守「告警引用的指标在 Go 侧真的存在」。
//
// ★ 为什么需要（★ 本轮缺陷①的教训 ★）：
// ★ 告警面若引用了**Go 侧从不写**的指标 ⇒ 告警恒不触发 ⇒ **假绿**
// ★ ⇒ 而缺陷①正是「指标静默不出数」⇒ ⇒ 所以两侧必须对得上 ★
func TestWindowQuotaAlertMetricsMatchGoSide(t *testing.T) {
	data, err := os.ReadFile(windowQuotaAlertFileLocal)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", windowQuotaAlertFileLocal, err)
	}
	var doc wqDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("解析 %s 失败：%v", windowQuotaAlertFile, err)
	}

	// ★ 告警侧引用的窗口配额指标名 ★
	used := map[string]bool{}
	for _, g := range doc.Groups {
		for _, r := range g.Rules {
			for _, m := range []string{
				"billing_window_quota_usage_ratio",
				"billing_window_quota_remaining_tokens",
			} {
				if strings.Contains(r.Expr, m) {
					used[m] = true
				}
			}
		}
	}
	if len(used) == 0 {
		t.Fatal("★ 告警里一个窗口配额指标都没引用（★ 规则内容疑似被清空 ★）")
	}

	// ★ Go 侧：metrics.go 里必须有对应的指标名 ★
	// ★ 跨包读 ⇒ 用仓根定位（★ 测试 cwd ＝ 包目录 ★）
	goSide, err := os.ReadFile(filepath.Join(repoRoot(t), "maas", "billing", "metrics.go"))
	if err != nil {
		t.Fatalf("读 maas/billing/metrics.go 失败：%v", err)
	}
	for m := range used {
		if !strings.Contains(string(goSide), m) {
			t.Errorf("★ 告警引用了指标 %q，★ 而 maas/billing/metrics.go 里**找不到它**"+
				"⇒ ⇒ 告警恒不触发（★ 假绿 ★）", m)
		}
	}
}
