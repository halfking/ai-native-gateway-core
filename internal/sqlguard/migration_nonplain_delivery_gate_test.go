package sqlguard

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 本文件是「非三位纯数字前缀 startup 迁移」的**投递面自动门**（R7，2026-12-21 L448 轮）。
//
// # 背景（2026-12-21 L447 批判式审计轮 · A9 与 R7）
//
//	迁移 1016（v_routable_credential_models 视图原因优先级）首轮只落了
//	canonical 文件 ⇒ build 3495 部署「成功」但**迁移根本没被应用**
//	（211 真库视图定义里 quota_periodic_exhausted 位置 = 0、部署日志无报错）。
//
//	★ 为什么既有门全绿：
//	  · internal/sqlguard 的两道全量门
//	    （TestStartupMigrationsStayInEveryDeliveryChannel /
//	     TestStartupMigrationsStayInEveryInstallerChannel）都靠
//	    `migrationNumPrefix = ^[0-9]{3}_` 过滤 ⇒ **4 位号（1000–1017）、
//	    NNNx 后缀（999a–999e / 1004A / 1004B / 983b…）全部隐形**；
//	  · 非纯前缀的登记册（startup_migration_nonplain.tsv）与 bash 门只核对
//	    「册子 ↔ 目录」两边都在，**不核对「声明的那条腿是否真有投递点位」**
//	    （files=() 条目 / embeddata 副本字节一致 / go:embed / embeddedSQLFiles /
//	     StartupFiles / installed_startup_migrations.tsv）。
//	  ⇒ ⇒ 「只落 canonical / 只补其中一两面」**依然没有任何门会红**。
//
// # 本门钉住什么（全量，不限近邻窗口）
//
//	① **不漏扫**：startup/ 下每个 `.sql`（非 .down）恰好落入两个集合之一
//	   —— 三位纯数字前缀（旧门管）或非纯前缀（本门管）；两集合之和 == 目录总数。
//	② **必须登记**：每个非纯前缀文件必须在 startup_migration_nonplain.tsv 有
//	   `canonical/<name>` 行，leg ∈ {none, channel, installer, both}、理由非空。
//	③ **声明 == 现实**（双向）：
//	   · leg=both      ⇒ 六点位全在（通道 files=() + embeddata 副本字节一致 +
//	                     go:embed + embeddedSQLFiles map + StartupFiles + TSV 行）
//	   · leg=installer ⇒ 五个安装器点位全在、且不在通道 files=()
//	   · leg=channel   ⇒ 在通道 files=()、且没有任何安装器点位
//	   · leg=none      ⇒ 六点位全不在（登记为「不投递」就必须真的不投递，
//	                     否则是「偷偷投递而册子说没有」的声明漂移）
//	④ **反向**：册子里 `canonical/<name>` 行在磁盘上必须存在（陈旧条目 = 红）；
//	   `embeddata/<name>` 且 leg 含安装器 ⇒ embeddata 目录里必须有该文件。
//	⑤ **判据精度**：通道条目正则必须吃大写后缀（`1004A_…`）——
//	   既有 `revisionSequenceEntryRe` 的字符类是 `[0-9a-z_]`，大写会漏。
//
// # 为什么不用「近邻窗口」
//
//	非纯前缀一共 49 个文件（2026-12-21 实测），逐个检查成本可忽略，且
//	**新迁移无论编号形态都在门内**（旧门的窗口只管三位前缀，4 位号一旦
//	超窗就再也没人管）。
const (
	nonPlainRegistryPath  = "../../sql/schema/startup_migration_nonplain.tsv"
	nonPlainInstallerMain = "../../installer/cmd/llm-gw-installer/main.go"
	nonPlainDbinitRunner  = "../../installer/internal/dbinit/runner.go"
	nonPlainInstalledTSV  = "../../sql/schema/installed_startup_migrations.tsv"
)

// nonPlainChannelEntryRe 匹配 deploy 通道 files=() 数组里的条目。
//
// ★ 字符类必须含大写（`1004A_` / `1004B_` 是本仓在用的命名）与下划线。
// 这里的 `[0-9]` 开头与目录文件名同形，不会把注释里的文件名当成条目
// （注释形态没有 `"$ROOT_DIR/sql/migrations/startup/` 前缀）。
var nonPlainChannelEntryRe = regexp.MustCompile(`"\$ROOT_DIR/sql/migrations/startup/([0-9][0-9A-Za-z_]*\.sql)"`)

// nonPlainPoints 是某条非纯前缀迁移的六个投递点位是否在场。
type nonPlainPoints struct {
	channel   bool // deploy 通道 files=() 数组条目
	embeddata bool // embeddata 副本存在且与 canonical 逐字节一致
	goEmbed   bool // installer main.go 的 //go:embed 指令
	mapEntry  bool // installer main.go 的 embeddedSQLFiles 条目
	startup   bool // installer dbinit 的 StartupFiles 条目
	ledger    bool // installed_startup_migrations.tsv 的登记行
}

var nonPlainLegs = map[string]bool{
	"none": true, "channel": true, "installer": true, "both": true,
}

// nonPlainDeliveryGaps 是「声明腿 ↔ 投递点位」的双向判据纯函数。
//
// 返回空切片 = 声明与实际一致；每条 gap 是一句可读的缺口/矛盾描述。
// 抽成纯函数是为了能用合成样本做正负控（见 TestNonPlainDeliveryGapPredicate），
// 不依赖仓库当前状态。
func nonPlainDeliveryGaps(leg string, p nonPlainPoints) []string {
	var gaps []string
	require := func(name string, ok bool) {
		if !ok {
			gaps = append(gaps, "missing "+name)
		}
	}
	forbid := func(name string, ok bool) {
		if ok {
			gaps = append(gaps, "declared leg="+leg+" but "+name+" present")
		}
	}
	if !nonPlainLegs[leg] {
		return []string{"unknown delivery leg: " + leg}
	}
	installerLeg := leg == "installer" || leg == "both"
	channelLeg := leg == "channel" || leg == "both"

	// 通道腿
	if channelLeg {
		require("channel files=() entry", p.channel)
	} else {
		forbid("channel files=() entry", p.channel)
	}

	// 安装器腿（五个点位必须同进同退）
	for _, pt := range []struct {
		name string
		ok   bool
	}{
		{"embeddata copy", p.embeddata},
		{"go:embed directive", p.goEmbed},
		{"embeddedSQLFiles map entry", p.mapEntry},
		{"StartupFiles entry", p.startup},
		{"installed_startup_migrations.tsv row", p.ledger},
	} {
		if installerLeg {
			require(pt.name, pt.ok)
		} else {
			forbid(pt.name, pt.ok)
		}
	}
	return gaps
}

func TestNonPlainStartupMigrationsDeliverEveryDeclaredLeg(t *testing.T) {
	// ── ① 穷举 startup/ 并与三位前缀集合做**完备性恒等式** ────────────────
	entries, err := os.ReadDir(startupMigrationsDir)
	if err != nil {
		t.Fatalf("读迁移目录 %s：%v", startupMigrationsDir, err)
	}
	var nonPlain []string
	plainCount, total := 0, 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".down.sql") {
			continue
		}
		total++
		if migrationNumPrefix.MatchString(name) {
			plainCount++
			continue
		}
		nonPlain = append(nonPlain, name)
	}
	if total != plainCount+len(nonPlain) {
		t.Fatalf("完备性恒等式破了：total=%d ≠ plain=%d + nonPlain=%d —— 扫描被改坏",
			total, plainCount, len(nonPlain))
	}
	if len(nonPlain) == 0 {
		t.Fatalf("非纯三位前缀迁移扫到 0 条（total=%d）—— 判据形态写坏了（不是没有迁移）", total)
	}
	// 2026-12-21 实测 49 条（4 位号 20 + 其它后缀 28 + 1 个日期名）。
	// 下限只防「扫描面塌缩」，不锁死具体数量（新增迁移是正常演进）。
	if len(nonPlain) < 40 {
		t.Fatalf("非纯前缀迁移只扫到 %d 条（实测 2026-12-21 应 ≥ 49）⇒ 扫描面塌缩 ⇒ 门失效", len(nonPlain))
	}

	// 判据精度：大写后缀必须命中（既有 revisionSequenceEntryRe 字符类漏大写）。
	if !nonPlainChannelEntryRe.MatchString(`"$ROOT_DIR/sql/migrations/startup/1004A_default_org_support.sql"`) {
		t.Fatalf("nonPlainChannelEntryRe 匹配不到大写后缀条目（1004A_…）—— 判据字符类写坏了")
	}
	if nonPlainChannelEntryRe.MatchString(`ledger_artifact_probe "1004A_default_org_support.sql" "x"`) {
		t.Fatalf("nonPlainChannelEntryRe 把 artifact probe 的按名形态当成了数组条目 ⇒ 门会误判")
	}

	// ── ② 解析登记册 ──────────────────────────────────────────────────────
	regRaw, err := os.ReadFile(nonPlainRegistryPath)
	if err != nil {
		t.Fatalf("读登记册 %s：%v", nonPlainRegistryPath, err)
	}
	legOf := map[string]string{}         // canonical name -> leg
	embeddataLegs := map[string]string{} // embeddata name -> leg
	for ln, line := range strings.Split(string(regRaw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 4 {
			t.Errorf("%s:%d 行字段数 %d < 4（应为 <键>TAB<腿>TAB<效果落点>TAB<理由>）",
				nonPlainRegistryPath, ln+1, len(fields))
			continue
		}
		key := strings.TrimSpace(fields[0])
		leg := strings.TrimSpace(fields[1])
		reason := strings.TrimSpace(fields[3])
		if !nonPlainLegs[leg] {
			t.Errorf("%s:%d 键 %s 的投递腿 %q 不在 none|channel|installer|both 内",
				nonPlainRegistryPath, ln+1, key, leg)
		}
		if reason == "" {
			t.Errorf("%s:%d 键 %s 没写理由 —— 没有理由的登记＝缺口改名",
				nonPlainRegistryPath, ln+1, key)
		}
		switch {
		case strings.HasPrefix(key, "canonical/"):
			name := strings.TrimPrefix(key, "canonical/")
			if prev, dup := legOf[name]; dup {
				t.Errorf("%s:%d canonical/%s 重复登记（前值 leg=%s）", nonPlainRegistryPath, ln+1, name, prev)
			}
			legOf[name] = leg
		case strings.HasPrefix(key, "embeddata/"):
			embeddataLegs[strings.TrimPrefix(key, "embeddata/")] = leg
		default:
			t.Errorf("%s:%d 键 %s 不是 canonical/ 或 embeddata/ 开头", nonPlainRegistryPath, ln+1, key)
		}
	}
	if len(legOf) == 0 {
		t.Fatalf("登记册解析出 0 条 canonical 行 —— 格式写坏了")
	}

	// ── ③ 读投递面载体 ────────────────────────────────────────────────────
	seqRaw, err := os.ReadFile(revisionSequenceScriptPath)
	if err != nil {
		t.Fatalf("读 deploy 通道脚本：%v", err)
	}
	arrBlock := revisionSequenceArrayBlock(t, string(seqRaw))
	channelCount := map[string]int{}
	for _, m := range nonPlainChannelEntryRe.FindAllStringSubmatch(arrBlock, -1) {
		channelCount[m[1]]++
	}
	if len(channelCount) == 0 {
		t.Fatalf("解析不到 deploy 通道 files=() 的任何条目 —— 判据写坏了")
	}

	mainText, err := os.ReadFile(nonPlainInstallerMain)
	if err != nil {
		t.Fatalf("读 installer main.go：%v", err)
	}
	runnerText, err := os.ReadFile(nonPlainDbinitRunner)
	if err != nil {
		t.Fatalf("读 dbinit runner.go：%v", err)
	}
	ledgerRaw, err := os.ReadFile(nonPlainInstalledTSV)
	if err != nil {
		t.Fatalf("读 installed_startup_migrations.tsv：%v", err)
	}
	ledgerRows := map[string]bool{}
	for _, line := range strings.Split(string(ledgerRaw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) >= 2 {
			ledgerRows[strings.TrimSpace(fields[1])] = true
		}
	}

	// ── ④ 逐条表态 ────────────────────────────────────────────────────────
	for _, name := range nonPlain {
		leg, registered := legOf[name]
		if !registered {
			t.Errorf("★ startup 迁移 %s 是**非纯三位前缀**（4 位号或带后缀），对两道三位前缀门隐形，"+
				"且**不在 %s 登记册**里 ⇒ 「它到底投不投递」没有任何声明，也没有任何门会检查它的投递点位。\n"+
				"后果：若它只落 canonical，部署通道与安装器都会静默跳过（2026-12-21 A9：1016 即此形态）。\n"+
				"修法：在 %s 补 `canonical/%s\\t<none|channel|installer|both>\\t<效果落点>\\t<理由>` 一行，"+
				"并按 leg 补齐对应投递点位。",
				name, nonPlainRegistryPath, nonPlainRegistryPath, name)
			continue
		}

		canonPath := filepath.Join(startupMigrationsDir, name)
		embedPath := filepath.Join(migChannelEmbedDir, name)
		embedOK := false
		if eBytes, err := os.ReadFile(embedPath); err == nil {
			if cBytes, err := os.ReadFile(canonPath); err == nil {
				embedOK = bytes.Equal(cBytes, eBytes)
			}
		}
		points := nonPlainPoints{
			channel:   channelCount[name] > 0,
			embeddata: embedOK,
			goEmbed:   strings.Contains(string(mainText), "//go:embed embeddata/startup/"+name),
			mapEntry:  strings.Contains(string(mainText), `"startup/`+name+`"`),
			startup:   strings.Contains(string(runnerText), `"`+name+`"`),
			ledger:    ledgerRows[name],
		}
		if gaps := nonPlainDeliveryGaps(leg, points); len(gaps) > 0 {
			t.Errorf("★ 非纯前缀迁移 %s 的声明与实际不符（登记 leg=%s）：%s\n"+
				"后果：声明说投递的腿没补齐 ⇒ 那条路线静默跳过（升级库/新装库缺对象）；"+
				"声明说不投递却偷偷投递 ⇒ 册子与真相源脱节。\n"+
				"修法：按 leg 补齐/清理投递面（通道 files=() 数组条目；installer 的 embeddata 逐字节副本 + "+
				"go:embed + embeddedSQLFiles map + dbinit StartupFiles + installed_startup_migrations.tsv 行），"+
				"或修正 %s 的 leg。",
				name, leg, strings.Join(gaps, "; "), nonPlainRegistryPath)
		}
	}

	// ── ⑤ 反向：册子条目必须在磁盘上活着 ──────────────────────────────────
	for name := range legOf {
		if _, err := os.Stat(filepath.Join(startupMigrationsDir, name)); err != nil {
			t.Errorf("%s 登记了 canonical/%s，但磁盘上不存在该文件 ⇒ 陈旧条目（册子自己漂移）",
				nonPlainRegistryPath, name)
		}
	}
	for name, leg := range embeddataLegs {
		if leg == "none" || leg == "channel" {
			continue
		}
		if _, err := os.Stat(filepath.Join(migChannelEmbedDir, name)); err != nil {
			t.Errorf("%s 登记了 embeddata/%s（leg=%s），但 embeddata 目录里没有该文件 ⇒ 陈旧条目",
				nonPlainRegistryPath, name, leg)
		}
	}
}

// TestNonPlainDeliveryGapPredicate 用合成样本钉住双向判据本身（正控 + 负控）。
//
// ★ 负控是重点：本门要能抓住「leg 说 both 但少一个点位」「leg 说 none 却出现在通道」
// 这两类会静默投递/静默跳过的形态，而不是只靠真实数据恰好全绿。
func TestNonPlainDeliveryGapPredicate(t *testing.T) {
	all := nonPlainPoints{channel: true, embeddata: true, goEmbed: true, mapEntry: true, startup: true, ledger: true}
	installerOnly := nonPlainPoints{embeddata: true, goEmbed: true, mapEntry: true, startup: true, ledger: true}
	channelOnly := nonPlainPoints{channel: true}
	zero := nonPlainPoints{}

	cases := []struct {
		name     string
		leg      string
		points   nonPlainPoints
		wantGaps int
	}{
		{"both_全在_通过", "both", all, 0},
		{"both_少一条_红", "both", nonPlainPoints{channel: true, embeddata: true, goEmbed: true, mapEntry: true, startup: true}, 1},
		{"both_形状容错_全无开始_红六条", "both", zero, 6},
		{"installer_五点齐_通过", "installer", installerOnly, 0},
		{"installer_多点通道腿_矛盾", "installer", all, 1},
		{"channel_只在通道_通过", "channel", channelOnly, 0},
		{"channel_多了安装器映射_矛盾", "channel", nonPlainPoints{channel: true, goEmbed: true}, 1},
		{"none_全无_通过", "none", zero, 0},
		{"none_却偷偷进通道_红", "none", nonPlainPoints{channel: true}, 1},
		{"未知leg_红", "sometimes", all, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gaps := nonPlainDeliveryGaps(tc.leg, tc.points)
			if len(gaps) != tc.wantGaps {
				t.Fatalf("leg=%s gaps=%d want=%d: %v", tc.leg, len(gaps), tc.wantGaps, gaps)
			}
		})
	}
}
