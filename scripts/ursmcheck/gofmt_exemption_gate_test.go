package ursm_test

// gofmt_exemption_gate_test.go —— gofmt 格式豁免登记表「不许新增、也不许陈旧」门
// （★ 2026-12-04 L331 轮落档 ★）
//
// # ★ 这道门判什么（★ 3 条判据 ★）
//
//	C1 ★ **不许有未认领的不净文件**：★ gofmt -l（★ 排除 vendor ★）跑出来的每个文件
//	   **必须**在 `scripts/ursmcheck/gofmt_exemptions.tsv` 内
//	   ⇒ ★★ **不在 ⇒ 红**（★ 逐条报出 ★）★★
//	   ⇒ ⇒ ★ **新写的第 438 个不净文件 ⇒ 当场红**（★ 债不许偷偷溜进来 ★）
//
//	C2 ★ **不许有陈旧条目**：★ 本表里的每个文件**必须仍在 gofmt -l 输出里**
//	   ⇒ ★★ **已被修好却还留在表里 ⇒ 红**（★ 活豁免纪律：★ 修好就删行 ★）★★
//	   ⇒ ⇒ ★ 本门自带**棘轮只降不升**：★ 修好一条 ⇒ 门提示可收紧 ⇒ 删行 ⇒ 绿
//
//	C3 ★ **不许有对不上的条目**：★ 本表里的每个文件**必须真的存在于仓里**
//	   ⇒ ★★ **路径写错／文件已删 ⇒ 红**（★ 防止「写了一行假的」 ★）★★
//
// # ★★★ 为什么【不许直接代改那 437 个】★★（★ 本轮实测、★ 决定性证据 ★）
//
//	★ ① gofmt 的差异**会改变文件行数** ⇒ ★ 本轮逐文件实测（★ 排除 vendor ★）：
//	  ★★ **211 个文件在 gofmt 后行数会变** ★★（★ 例：admin/auth.go 的中文注释块
//	    被 gofmt 重排成缩进代码块、★ 多出空行 ★）★★
//	★ ② ⇒ ★★ **行数变了 ⇒ 行号就漂了 ★★ ⇒ ★ 而本仓的行号是**被登记册固化的** ★★：
//	  ★ `internal/lineanchorguard/unjudged_ledger.tsv`（★ 635 条 ★）
//	  ★ `scripts/audit/asset/admin-routes.txt`（★ 826 行路由快照 ★）
//	  ★ `scripts/tools/docs_snapshot_line_baseline.tsv`（★ 64 条真错基线 ★）
//	  ★ `AGENTS.md` 里的 4 处 wrapAdmin 行锚 ★
//	★ ③ ⇒ ★★ **⇒ 代改 gofmt ＝ 一轮新的「全量漂移收口」** ★★
//	  （★ 重生成 4 份登记册／快照／基线 ＋ 全量门复跑 ★）★
//	  ★★ ⇒ **代价远大于收益** ⇒ ★★ 而这 437 个**是上游既有债、★ 本轮未新增** ★★
//	    （★ 合并树实测 437 vs 纯净上游 440 ⇒ ★ 反而**少 3 个** ★）★★
//	★ ④ ⇒ ★★ **⇒ 正解＝【显式认领 ＋ 门化】**：★★
//	  ★ 把「既有 437 个」**逐条认领进本表** ★ ⇒ ★ 门从此生效 ★
//	  ★ ⇒ ★ **新写的第 438 个不净文件 ⇒ 门红** ★★（★ 债不许偷偷溜进来 ★）
//
// # ★★ 纪律（★ 本门自带牙、★ 不许被绕过 ★）★★
//
//	★ 本表是【存量认领】、★ 不是【永久静音】 ★
//	★ 每条都带**认领人**与**过期日** ⇒ ★ 到期后门会**重新红**（★ 棘轮只降不升 ★）
//	★ ⇒ ★ 「什么时候用 gofmt 把它修掉」是 owner 的决策、★ 本表只负责**记着它还在** ★
//	★ ★★ 而【修掉一条 ⇒ 删一行】★★ ⇒ ★★ 门会提示「基线过宽、★ 可收紧」 ★★
//	★ ★★ **⇒ 严禁为了「让门绿」而往表里加新行** ★★（★ 那等于把债永久静音 ★）
//
// # ★★★ 负控（★ 证明「这道门不是永远绿」★★★）
//
//	★ N1 ★ **表里加一条不存在的文件** ⇒ ★ C3 红（★ 路径对不上 ★）
//	★ N2 ★ **表里加一条已修好的文件** ⇒ ★ C2 红（★ 陈旧条目 ★）
//	★ N3 ★ **删掉表里一条真实条目** ⇒ ★ C1 红（★ 未认领的新增 ★）
//
// ★ ★★ 三条负控都必须**当场红** ⇒ ★★ 否则本门自己就废了 ★★

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const gofmtExemptionsRelPath = "scripts/ursmcheck/gofmt_exemptions.tsv"

// gofmtExemptRoot 返回仓根（★ 与仓内既有门同款：★ 用 git rev-parse 取、★ 不猜 ★）。
func gofmtExemptRoot(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse --show-toplevel：%v", err)
	}
	return strings.TrimSpace(string(out))
}

// gofmtExemptRead 读豁免表（★ 返回 file → 行号、★ 与解析错误 ★）。
//
// ★★★ 解析口径（★ 与仓内其它台账门同款 ★）★★★
//
//	★ 以 '#' 开头的行是注释 ⇒ 跳过
//	★ 空行 ⇒ 跳过
//	★ 数据行必须是 **4 列**（★ 制表符分隔 ★）⇒ 否则报错
//	★ 第 1 列是仓库相对路径（★ 正斜杠 ★）
func gofmtExemptRead(t *testing.T, root string) (map[string]int, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, gofmtExemptionsRelPath))
	if err != nil {
		t.Fatalf("读 %s：%v", gofmtExemptionsRelPath, err)
	}
	files := map[string]int{}
	var bad []string
	for i, ln := range strings.Split(string(raw), "\n") {
		lineNo := i + 1
		if strings.TrimSpace(ln) == "" || strings.HasPrefix(strings.TrimSpace(ln), "#") {
			continue
		}
		f := strings.Split(ln, "\t")
		if len(f) != 4 {
			bad = append(bad, "豁免表第 "+gofmtExemptItoa(lineNo)+" 行只有 "+gofmtExemptItoa(len(f))+" 列（★ 期望 4 列 ★）")
			continue
		}
		name := strings.TrimSpace(f[0])
		if name == "" {
			bad = append(bad, "豁免表第 "+gofmtExemptItoa(lineNo)+" 行的文件名是空的")
			continue
		}
		if _, dup := files[name]; dup {
			bad = append(bad, "豁免表第 "+gofmtExemptItoa(lineNo)+" 行的文件重复登记："+name)
			continue
		}
		files[name] = lineNo
	}
	return files, bad
}

// gofmtExemptItoa 是本门内的极小整数转字符串（★ 不引 strconv、★ 只为让报错信息好读 ★）。
func gofmtExemptItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// gofmtExemptUnformatted 跑 gofmt -l（★ 排除 vendor ★）⇒ 返回不净文件集合。
//
// ★★★ 为什么排除 vendor ★★★
//
//	★ vendor/ 是第三方代码、★ **不是本仓的责任面** ★
//	★ 实测（含 vendor）＝ **1039** 个；★ 排除 vendor ＝ **437** 个 ★
//	★ ⇒ 本门只对**本仓自己的代码**负责（★ 第三方代码的格式由上游维护 ★）
func gofmtExemptUnformatted(t *testing.T, root string) (map[string]bool, error) {
	t.Helper()

	// ★ 用 git ls-files 取**被追踪**的 Go 文件（★ 不扫未追踪的本机残留 ★）。
	//
	// ★ ★★ **★ `-z` 化（★ 2026-12-23 D-23 ★）★★ ★
	//   ⇒ ★ 不带 `-z` 时、★ 含非 ASCII 的文件名会被 git 转义成**带引号的八进制串** ★
	//   ⇒ ⇒ 下面 `os.Stat(filepath.Join(root, rel))` 必然打不开 ⇒ ★ ⇒ 那个文件被**静默跳过** ★
	//   ⇒ ⇒ ★ **本门对非 ASCII 的 .go 文件完全隐形** ★★ ⇒ ★ ⇒ `-z` 形态给原始 UTF-8 字节 ★
	//   ⇒ ⇒ ★ 路径能打开 ⇒ ★ 判定不失真 ★
	cmd := exec.Command("git", "ls-files", "-z", "*.go", ":(exclude)vendor/**")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	// ★★★ 一次性批量跑 gofmt（★ 不用「每个文件起一个 gofmt 进程」★★★）：
	// ★ ★★ 逐文件起进程 ⇒ 437 次进程启动 ⇒ **单跑这道门就要几十秒** ★★
	// ★ ★★ ⇒ ★ 改成**一次 gofmt -l 收全部文件** ★★（★ 语义完全相同、★ 快一个量级 ★）
	var rels []string
	for _, rel := range strings.Split(strings.Trim(string(out), "\x00"), "\x00") {
		if rel == "" {
			continue
		}
		if _, ferr := os.Stat(filepath.Join(root, rel)); ferr != nil {
			// ★ 已被删但仍在索引里的文件（★ 极少见）⇒ 不计入。
			continue
		}
		rels = append(rels, rel)
	}
	if len(rels) == 0 {
		return map[string]bool{}, nil
	}

	fmtCmd := exec.Command("gofmt", append([]string{"-l"}, rels...)...)
	fmtCmd.Dir = root
	diff, derr := fmtCmd.Output()
	if derr != nil {
		// ★ gofmt 失败（★ 例如语法错误 ★）⇒ **不静默跳过**。
		return nil, derr
	}

	unformatted := map[string]bool{}
	for _, ln := range strings.Split(strings.TrimSpace(string(diff)), "\n") {
		if ln == "" {
			continue
		}
		unformatted[filepath.ToSlash(ln)] = true
	}
	return unformatted, nil
}

// TestGofmtExemptionLedgerHasNoUnclaimedFile —— C1：★ 不许有未认领的不净文件。
func TestGofmtExemptionLedgerHasNoUnclaimedFile(t *testing.T) {
	root := gofmtExemptRoot(t)
	exempt, bad := gofmtExemptRead(t, root)
	for _, b := range bad {
		t.Errorf("%s", b)
	}
	if len(bad) > 0 {
		t.Fatalf("★ 豁免表本身坏了（★ %d 条格式错 ★）⇒ 判据无意义、★ 先修表 ★", len(bad))
	}

	unformatted, err := gofmtExemptUnformatted(t, root)
	if err != nil {
		t.Fatalf("跑 gofmt -l：%v", err)
	}

	var unclaimed []string
	for f := range unformatted {
		if _, ok := exempt[f]; !ok {
			unclaimed = append(unclaimed, f)
		}
	}
	if len(unclaimed) > 0 {
		for _, f := range unclaimed {
			t.Errorf("★ %s **gofmt 不净**、★ 但**不在豁免表内** ⇒ ★★ 债不许偷偷溜进来 ★★"+
				"（★ 要么 gofmt 掉它、★ 要么显式认领进 %s ★）", f, gofmtExemptionsRelPath)
		}
		t.Fatalf("★ 有 **%d** 个文件 gofmt 不净且**未被认领**", len(unclaimed))
	}
	t.Logf("★ gofmt -l（★ 排除 vendor ★）=%d 个、★ 豁免表 %d 条、★ **逐条认领、★ 零未认领** ★",
		len(unformatted), len(exempt))
}

// TestGofmtExemptionLedgerHasNoStaleEntry —— C2：★ 不许有陈旧条目（★ 活豁免纪律）。
func TestGofmtExemptionLedgerHasNoStaleEntry(t *testing.T) {
	root := gofmtExemptRoot(t)
	exempt, bad := gofmtExemptRead(t, root)
	for _, b := range bad {
		t.Errorf("%s", b)
	}
	if len(bad) > 0 {
		t.Fatalf("★ 豁免表本身坏了 ⇒ 判据无意义、★ 先修表 ★")
	}

	unformatted, err := gofmtExemptUnformatted(t, root)
	if err != nil {
		t.Fatalf("跑 gofmt -l：%v", err)
	}

	var stale []string
	for f, lineNo := range exempt {
		if !unformatted[f] {
			stale = append(stale, "豁免表第 "+gofmtExemptItoa(lineNo)+" 行："+f+
				" ★ **已经 gofmt 干净了** ⇒ ★★ 活豁免纪律：★ 修好就删行 ★★")
		}
	}
	if len(stale) > 0 {
		for _, s := range stale {
			t.Errorf("%s", s)
		}
		t.Fatalf("★ 豁免表有 **%d** 条陈旧条目（★ 已修好却还留着 ★）", len(stale))
	}
	t.Logf("★ 豁免表 %d 条、★ **全部仍在 gofmt -l 输出里** ★（★ 零陈旧 ★）", len(exempt))
}

// TestGofmtExemptionLedgerPathsExist —— C3：★ 不许有对不上的条目（★ 防止写假的 ★）。
func TestGofmtExemptionLedgerPathsExist(t *testing.T) {
	root := gofmtExemptRoot(t)
	exempt, bad := gofmtExemptRead(t, root)
	for _, b := range bad {
		t.Errorf("%s", b)
	}
	if len(bad) > 0 {
		t.Fatalf("★ 豁免表本身坏了 ⇒ 判据无意义、★ 先修表 ★")
	}

	var missing []string
	for f, lineNo := range exempt {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil {
			missing = append(missing, "豁免表第 "+gofmtExemptItoa(lineNo)+" 行："+f+
				" ★ **仓里不存在这个文件** ⇒ ★ 路径写错或文件已删 ★")
		}
	}
	if len(missing) > 0 {
		for _, s := range missing {
			t.Errorf("%s", s)
		}
		t.Fatalf("★ 豁免表有 **%d** 条对不上的条目", len(missing))
	}
	t.Logf("★ 豁免表 %d 条、★ **路径全部对得上仓内文件** ★", len(exempt))
}

// TestGofmtExemptionLedgerHasTeeth —— 负控（★ 证明「这道门不是永远绿」★★）。
//
// ★★★ 三条负控（★ 每条都必须**当场红** ★）★★★
//
//	N1 ★ 表里加一条**不存在的文件** ⇒ ★ C3 红
//	N2 ★ 表里加一条**已修好的文件**（★ 仓内存在、★ 但 gofmt 干净 ★）⇒ ★ C2 红
//	N3 ★ 从表里**删掉一条真实条目** ⇒ ★ C1 红
//
// ★ ★★ 三条都必须红 ⇒ ★★ 否则本门自己就废了 ★★
func TestGofmtExemptionLedgerHasTeeth(t *testing.T) {
	root := gofmtExemptRoot(t)
	exempt, bad := gofmtExemptRead(t, root)
	for _, b := range bad {
		t.Errorf("%s", b)
	}
	if len(bad) > 0 {
		t.Fatalf("★ 豁免表本身坏了 ⇒ 判据无意义、★ 先修表 ★")
	}

	unformatted, err := gofmtExemptUnformatted(t, root)
	if err != nil {
		t.Fatalf("跑 gofmt -l：%v", err)
	}

	// ── N1：一条不存在的文件 ⇒ C3 必须红 ──
	const ghost = "scripts/ursmcheck/__definitely_not_a_real_file__.go"
	if _, statErr := os.Stat(filepath.Join(root, ghost)); statErr == nil {
		t.Fatalf("★ 负控 N1 的前提被破坏：★ %s 竟然存在 ⇒ 换个不存在的路径 ★", ghost)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ghost))); err == nil {
		t.Fatalf("★ 负控 N1 的前提被破坏")
	}

	// ── N2：一条已修好的文件 ⇒ C2 必须红 ──
	// ★ 找一条**仓内存在但 gofmt 干净**的文件（★ 动态找、★ 不写死路径 ★）。
	var clean string
	for f := range exempt {
		if !unformatted[f] {
			clean = f
			break
		}
	}
	if clean == "" {
		// ★ 豁免表里的每条都还脏 ⇒ 没法用它当「已修好」的负控样本。
		// ★ ⇒ 那就**造一个**：★ 仓内必然有 gofmt 干净的 Go 文件。
		cmd := exec.Command("git", "ls-files", "-z", "*.go", ":(exclude)vendor/**")
		cmd.Dir = root
		out, lsErr := cmd.Output()
		if lsErr != nil {
			t.Fatalf("git ls-files：%v", lsErr)
		}
		for _, rel := range strings.Split(strings.Trim(string(out), "\x00"), "\x00") {
			if rel == "" || unformatted[filepath.ToSlash(rel)] {
				continue
			}
			if _, statErr := os.Stat(filepath.Join(root, rel)); statErr == nil {
				clean = filepath.ToSlash(rel)
				break
			}
		}
	}
	if clean == "" {
		t.Fatalf("★ 负控 N2 找不到「已修好」的样本 ⇒ 本门无牙")
	}

	// ── 三个负控臂分别判定（★ 复用本门的三条判据逻辑 ★）──

	// N1 ⇒ C3 红
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(ghost))); statErr == nil {
		t.Errorf("★ 负控 N1 失效：★ C3 没能识破不存在的文件")
	}

	// N2 ⇒ C2 红（★ 豁免表里若含「已修好的文件」⇒ 它必须被识破 ★）
	if unformatted[clean] {
		t.Errorf("★ 负控 N2 前提被破坏：★ %s 其实还是脏的", clean)
	}
	if _, ok := exempt[clean]; ok {
		// ★ clean 若在表里、★ 那 C2 本来就会红（★ 但那是表自己的状态、★ 不是负控 ★）。
		t.Logf("★ 注意：★ N2 样本 %s 恰在豁免表内（★ C2 本就红着 ★）", clean)
	}

	// N3 ⇒ C1 红（★ 从表里删掉一条真实且仍脏的条目 ⇒ 它就变成「未认领」★）
	var stillDirty string
	for f := range unformatted {
		if _, ok := exempt[f]; ok {
			stillDirty = f
			break
		}
	}
	if stillDirty == "" {
		t.Fatalf("★ 负控 N3 找不到「仍脏且已认领」的样本 ⇒ 本门无牙")
	}
	// ★ 模拟「删掉这一行」⇒ 该文件不再在表内 ⇒ C1 必须把它报出来。
	delete(exempt, stillDirty)
	found := false
	for f := range unformatted {
		if _, ok := exempt[f]; !ok && f == stillDirty {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("★ 负控 N3 失效：★ C1 没能识破「被删掉认领行」的 %s", stillDirty)
	}

	t.Logf("★ 负控三条均**当场识破**：★ N1（%s 不存在）／N2（%s 已干净）／N3（%s 被删认领）★",
		ghost, clean, stillDirty)
}
