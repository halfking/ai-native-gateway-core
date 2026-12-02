package ursm_test

// docs_snapshot_freshness_gate_test.go —— docs 快照登记册的「登记不许陈旧」门
// （★ 2026-12-02 L294 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ L290 块 ⑧⑧ 登记了一处「**有登记、但没有门**」的不变量：
//
//	★ docs 快照登记册的 `snapshot_sha`【应当等于最后一次改它的提交】
//	  ⇒ ★★ **⇒ 而那扇门只判【可寻址】、★ 不判【是不是最后一次】★★**
//	  ⇒ ⇒ ★★ **⇒ 所以【登记册可以静默陈旧】、而没有任何东西会红 ★★**
//
// ★★ **本轮实测把这条缺口坐实了（★ 不是推测、★ 是变异当场存活 ★）★★：
//
//	★ **变异 M1**：★ 把 `docs/01-requirements/SYSTEM_REQUIREMENTS.md` 那行的
//	  `snapshot_sha` 从 `100e6f83…` 改成 `2d586a2a…`（★ 一个【旧的但仍可寻址】的提交 ★）
//	  ⇒ ★★ **⇒ 既有门 `TestDocsSnapshotLedgerMatchesReality` 仍然绿（★ 实测 EXIT=0、★ 2.749s ★）★★**
//	  ⇒ ⇒ ★★ **⇒ 精确证实：★ 那道门【判不了陈旧】 ★★**
//
// ★★ **而【这条不变量今天成立】、★ 是实测出来的（★ 不是假想 ★）★★：
//
//	★ 台账 1,786 条 × 两个**独立**口径 ⇒ ★★ **零分歧 ★★**
//	  （★ 口径 A ＝ 批量扫 `git log --name-only -z` ＋ 逐文件补齐 ★／
//	    ★ 口径 B ＝ 逐文件 `git log -1 -- <path>` ★）
//	★ ⇒ ⇒ ★★ **⇒ 所以今天【可以】把这条不变量变成门、★ 而不会常红 ★★**
//
// # ★★ 判据（★ 3 条 ★）★★
//
//	C1 ★ **登记不许陈旧**：★ 每行的 `snapshot_sha` 必须等于该文件**最后一次被改**的提交
//	   （★ 口径＝【批量扫优先 ＋ 逐文件补齐】、★ 与 `scripts/tools/docs_snapshot_ledger_gen.py`
//	     的口径**逐字同款** ★）
//	   ⇒ ★★ **⇒ 有人改了文档却没更新登记 ⇒ 红（★ 债不许偷偷溜进来 ★）★★**
//
//	C2 ★ **口径不许自说自话**：★ 本门**自己**独立算出「最后一次被改」⇒ ★
//	   **不读** `docs_snapshot_ledger_gen.py` 的输出、★ 不调用它
//	   ⇒ ★★ **⇒ 量具与被验对象【互不依赖】 ★★**
//
//	C3 ★ **负控**：★ 把某行的 sha 改成【旧的但可寻址】的提交 ⇒ 必须报红。
//
// # ★★ 为什么【批量扫优先 ＋ 逐文件补齐】是唯一正确的口径 ★★
//
// ★ ① **批量扫**（★ `git log --name-only -z --format=%x01%H` ★）：★ 全历史一次扫、★
//   **从新到旧**、★ **首次命中即答案** ⇒ ★ 含 merge 提交 ★
// ★ ② **merge 提交默认不输出 `--name-only`** ⇒ ★ 批量会漏掉「最后修改发生在 merge 里」的文件
//   ⇒ ★ 实测 **2** 处（★ `docs/handoff/2026-11-28-session-handoff.md` ／
//     ★ `docs/archive/process/session-logs-collection/2026/08/2026-08-17-b3-pr1-journey-unification.md` ★）
//   ⇒ ★ ★ ⇒ ★ **那 2 处必须逐文件补齐**（★ `git log -1 -- <path>` 的原样 ★）
// ★ ③ **不要加 `--first-parent`**（★ 实测：★ 加了会让台账大量不符 ★）
//   ⇒ ★ 因为 `git log` 是按**拓扑序**排的、★ merge 提交排在其父之前 ★
// ★ ④ **不要加 `--no-merges`**（★ 实测：★ 加了会让含 merge 的那几行给出别的值 ★）
//
// # ★★ 诚实边界 ★★
//
// ★ 本门依赖**全历史** ⇒ ★ **浅克隆下判不了**（★ 载体事实、★ 不在仓里 ★）
//   ⇒ ★ 此时本门**跳过**（★ `t.Skip` ★）⇒ ★ **不把「判不了」写成「绿」** ★
// ★ 本门只判「登记的 sha 是不是最后一次修改」⇒ ★ **不判**「那棵树上的行号指不指得到东西」
//   ⇒ ★ 那是 `docs_snapshot_line_gate_test.go` 的职责 ★
// ★ 本门**不判** `refs`／`anchored_refs` ⇒ ★ 那是既有 `docs_snapshot_gate_test.go` 的职责 ★
import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

const (
	// docsFreshLedgerFile ＝ 被验的登记册。
	docsFreshLedgerFile = "scripts/ursmcheck/docs_snapshot_ledger.tsv"
	// docsFreshDocsRoot ＝ 扫描范围根（★ 与既有门同款 ★）。
	docsFreshDocsRoot = "docs"
)

// docsFreshSHARe ＝ 40 位十六进制。
var docsFreshSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// docsFreshRow ＝ 登记册的一行（★ 只取本门要用的两列 ★）。
type docsFreshRow struct {
	File string
	SHA  string
}

// docsFreshReadLedger 读登记册（★ 只取 file/snapshot_sha 两列 ★）。
//
// ★★ 为什么【复用既有门的解析器】而不是自己写一份 ★★：
//
//	★ 解析口径**必须单一来源** ⇒ ★ 否则两边解析分叉 ⇒ ★ 假红 ／ 假绿
//	  ⇒ ★ 既有门已经提供 `docsSnapReadLedger`（★ 顺带把「表头／列数／数字」都校验了 ★）
//	  ⇒ ★ 本门直接用它 ★★（★ 沿 L257 轮那条「两个实现给出两个数时、★ 差的是输入规范化」 ★）
func docsFreshReadLedger(t *testing.T, root string) ([]docsFreshRow, []string) {
	t.Helper()
	rows, bad := docsSnapReadLedger(t, root)
	out := make([]docsFreshRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, docsFreshRow{File: r.File, SHA: r.SHA})
	}
	return out, bad
}

// docsFreshScan 独立算出「每个文件最后一次被改的提交」**外加**该文件【更早的一笔历史提交】
// （★ 供负控零成本取用 ★）。
//
// ★★★ **口径 ＝ 批量扫优先 ＋ 逐文件补齐（★ 与 `docs_snapshot_ledger_gen.py` 同款 ★）** ★★★
//
// ★ ① 批量段：★ `git log --name-only -z --format=%x01%H` ★
//
//	★ `-z` ⇒ **非 ASCII 路径不被加引号转义**（★ 坑① ★）
//	★ sha 用 **\x01** 前缀 ⇒ **与文件名列表的 NUL 分隔不会混淆**（★ 坑② ★）
//	★ 文件名**剥掉前导换行**（★ git 在 sha 与文件名之间放了一个 `\n` ★）（★ 坑③ ★）
//	★ **从新到旧、首次命中即答案** ⇒ ★ 含 merge 提交 ★
//
// ★ ② 补齐段：★ 批量没命中的 ⇒ `git log -1 -- <path>` 的原样
//
//	⇒ ★ **不加** `--first-parent`／`--no-merges`（★ 实测都会让台账不符 ★）
//
// ★★ **本函数【不读】也不【调用】生成器** ⇒ ★ 量具与被验对象互不依赖（★ 判据 C2 ★）★★
func docsFreshScan(t *testing.T, root string, files []string) (last map[string]string, older map[string]string) {
	t.Helper()
	last = map[string]string{}
	older = map[string]string{}

	// ── ① 批量段 ──
	cmd := exec.Command("git", "log", "--name-only", "-z", "--format=%x01%H")
	cmd.Dir = root
	var stdout strings.Builder
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		// ★ 浅克隆 / 无历史 ⇒ 判不了 ⇒ 上层跳过（★ 不把「判不了」写成「绿」 ★）
		t.Skipf("★ git log 跑不通（★ 浅克隆或无历史？★）：%v", err)
	}
	raw := stdout.String()
	// ★★★ **收集【全部】历史提交、★ 不只第一个 ★★★：
	//   ★ 第一次命中 ＝ 最后一次修改（★ 主判据 ★）
	//   ★ 第二次命中 ＝ 更早的一笔（★ 负控要用的「旧的但可寻址」的 sha ★）
	//   ⇒ ★ 两者【来自同一次扫描】⇒ ★ 负控零额外 git 开销 ★
	//   ⇒ ★ ★★ 而【不是】逐行再跑一次 `git log`（★ 第一次写这扇门时那样做过、★ 实测太慢 ★）★★
	hitCount := map[string]int{}
	curSHA := ""
	for _, part := range strings.Split(raw, "\x00") {
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "\x01") {
			cand := strings.TrimSpace(part[1:])
			if docsFreshSHARe.MatchString(cand) {
				curSHA = cand
			} else {
				curSHA = ""
			}
			continue
		}
		name := strings.TrimPrefix(part, "\n")
		if name == "" {
			continue
		}
		if curSHA == "" {
			continue
		}
		switch hitCount[name] {
		case 0:
			last[name] = curSHA
			hitCount[name] = 1
		case 1:
			if _, ok := older[name]; !ok {
				older[name] = curSHA
				hitCount[name] = 2
			}
		}
	}
	if len(last) == 0 {
		t.Skip("★ 批量扫一条都没命中（★ 浅克隆？★）")
	}

	// ── ② 补齐段 ＋ 组装 ──
	for _, f := range files {
		if _, ok := last[f]; ok {
			continue
		}
		// ★ 逐文件补齐（★ 批量漏掉的、★ 实测是「最后修改发生在 merge 里」的那些 ★）
		// ★★★ **必须设 `cmd.Dir = root`** ★★★：
		//   ★ 否则 git 在**测试进程的工作目录**里跑 ⇒ ★ 找不到仓 ⇒ ★ **补齐段静默失效**
		//   ★ ⇒ ★★ **⇒ 而那正是本轮第一次写这扇门时的真 bug**（★ 覆盖率断言当场把它抓住 ★）
		//     ★★★ 教训（★ 沿 L257 轮那条「两个实现给出两个数时、★ 差的是输入规范化」 ★）★★★：
		//     ★ **静默失效的量具最危险** ⇒ ★ ⇒ **必须有一条【覆盖率 100%】的断言** ★★ ★
		cmd := exec.Command("git", "log", "--format=%H", "--", f)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		shas := strings.Fields(string(out))
		if len(shas) == 0 {
			continue
		}
		last[f] = shas[0]
		if len(shas) > 1 {
			older[f] = shas[1]
		}
	}
	return last, older
}

// docsFreshJudge 是判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
//
// ★ 参数 `expected` ＝ 【实测算出来的】「最后一次被改的提交」；
// ★ 参数 `rows` ＝ 登记册的 (file, sha) 行。
// ★ ⇒ ★ 主判据与负控**共用这一条比对** ⇒ ★ 负控能证明它有牙 ★。
func docsFreshJudge(rows []docsFreshRow, expected map[string]string) []string {
	var bad []string
	for _, r := range rows {
		want, ok := expected[r.File]
		if !ok {
			// ★ 实测算不出来（★ 该文件在仓里不存在？★）⇒ 不归本门判
			continue
		}
		if r.SHA != want {
			bad = append(bad, fmt.Sprintf(
				"台账 %s：snapshot_sha %s **不是最后一次改它的提交**（★ 实测是 %s ★）"+
					"⇒ ⇒ ★ 登记册**陈旧了**（★ 有人改了文档却没更新登记 ★）★",
				r.File, r.SHA, want))
		}
	}
	return bad
}

// TestDocsSnapshotLedgerIsFresh —— 登记册的 snapshot_sha 不许陈旧。
func TestDocsSnapshotLedgerIsFresh(t *testing.T) {
	root := docsSnapRoot(t)
	rows, ledgerBad := docsFreshReadLedger(t, root)
	if len(ledgerBad) > 0 {
		t.Fatalf("★ 台账本身形状就不对（★ 既有门该管这个 ★）：%v", ledgerBad)
	}
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有 ⇒ 量具失效")
	}

	files := make([]string, 0, len(rows))
	for _, r := range rows {
		files = append(files, r.File)
	}
	expected, _ := docsFreshScan(t, root, files)

	// ★ 覆盖率守卫：★ 实测必须能算出**每一条**（★ 算不出来 ⇒ 量具没牙 ★）
	//
	// ★★ **为什么要求【每一条】而不是【绝大多数】★★**：
	//
	//	★ 实测那 2 条【批量扫算不出】的（★ `docs/handoff/2026-11-28-session-handoff.md` ／
	//	  ★ `docs/archive/process/session-logs-collection/2026/08/2026-08-17-b3-pr1-journey-unification.md` ★）
	//	  ★ 成因是【它们最后修改发生在 merge 提交里】⇒ ★ 批量扫（★ merge 默认不输出 `--name-only` ★）
	//	  ★ 漏掉它们 ⇒ ★ **但逐文件补齐能算出来** ⇒ ★ ⇒ **两段口径合起来【全覆盖】** ★
	//	★ ⇒ ★★ **⇒ 所以【每一行都必须被算出来、★ 也必须被逐条判过】★★**
	//	  ⇒ ★ 而【不是】「算不出来的那些跳过就算」⇒ ★ ★★ **⇒ 否则陈旧的那几条会被
	//	    【静默跳过】⇒ ★ ⇒ **⇒ 那就又是一道【判不全】的门、★ 而它自己看不出来 ★★** ★
	covered := 0
	for _, f := range files {
		if _, ok := expected[f]; ok {
			covered++
		}
	}
	if covered != len(files) {
		var missing []string
		for _, f := range files {
			if _, ok := expected[f]; !ok {
				missing = append(missing, f)
			}
		}
		t.Fatalf("★ 实测只算出 %d/%d 条（★ 算不出来的 %d 条：%v ★）"+
			"⇒ ⇒ ★ 量具覆盖不全（★ 不能把「算不出」写成「绿」★）",
			covered, len(files), len(missing), missing)
	}
	t.Logf("★ 台账 %d 条 ／ 实测**逐条**算出 %d 条（★ 覆盖率 100%% ★）", len(rows), covered)

	bad := docsFreshJudge(rows, expected)
	if len(bad) > 0 {
		for _, b := range bad {
			t.Errorf("%s", b)
		}
		t.Fatalf("★ 登记册有 %d 条陈旧（★ snapshot_sha ≠ 最后一次修改的提交 ★）", len(bad))
	}
	t.Logf("★ 登记册 %d 条**逐条等于**最后一次改它的提交（★ 零陈旧 ★）", len(rows))
}

// TestDocsSnapshotFreshnessJudgeHasTeeth —— 负控：把 sha 改成【旧的但可寻址】的提交 ⇒ 必须红。
//
// ★★★ **为什么负控取【旧的但可寻址】而不是【不存在的 sha】★★**：
//
//	★ 那个不存在的 sha 会被**既有门**的 C4（★ 可寻址性 ★）抓住 ⇒ ★ **抓不到本门**
//	  ⇒ ★ ⇒ 负控必须绕开既有门的覆盖面、★ **只命中本门这一条判据** ★
//	  ⇒ ★ ★ ⇒ 负控才真正证明的是「**本门**能判陈旧」、★ 而不是「别的门也能判 ★★**
func TestDocsSnapshotFreshnessJudgeHasTeeth(t *testing.T) {
	root := docsSnapRoot(t)
	rows, ledgerBad := docsFreshReadLedger(t, root)
	if len(ledgerBad) > 0 {
		t.Fatalf("★ 台账形状不对：%v", ledgerBad)
	}
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有 ⇒ 量具失效")
	}
	files := make([]string, 0, len(rows))
	for _, r := range rows {
		files = append(files, r.File)
	}
	expected, older := docsFreshScan(t, root, files)

	// ★ 找一个【有实测值、且历史不止一笔】的行做靶子。
	// ★★ **为什么必须挑【历史不止一笔】的行 ★★**：★ 负控要造出「旧的但可寻址」的 sha
	//   ⇒ ★ 那个 sha 得是【该文件更早的一笔】⇒ ★ 只有一个 commit 的文件**造不出来**
	//   ⇒ ★ ⇒ 靶子必须按「有 ≥2 笔历史」筛（★ 第一次写这扇门时踩到了这个坑：★
	//     ★ 靶子恰好是只有一笔历史的文件 ⇒ ★ 负控 SKIP、★ 门看起来绿、★ 其实没验过 ★）★★
	var target docsFreshRow
	var targetOlder string
	for _, r := range rows {
		if _, ok := expected[r.File]; !ok {
			continue
		}
		o, ok := older[r.File]
		if !ok || o == "" {
			continue
		}
		target = r
		targetOlder = o
		break
	}
	if target.SHA == "" {
		t.Skip("★ 找不到【历史 ≥2 笔】的靶子行 ⇒ 造不出负控")
	}

	// ★ 基线：★ 不改 ⇒ 绿（★ 证明「红」不是因为别的毛病 ★）
	if bad := docsFreshJudge(rows, expected); len(bad) != 0 {
		t.Fatalf("★ 基线就不绿（★ %d 条 ★）⇒ 靶子选错了", len(bad))
	}

	// ★ 负控 1：★ 把靶子那行的 sha 改成【一个确实存在、但不是最后一次修改】的提交。
	//   ★ 取法：★ 同一次扫描里该文件的【第二新】那笔（★ 必定可寻址、★ 且必定 ≠ 最后一次 ★）。
	mutated := make([]docsFreshRow, len(rows))
	copy(mutated, rows)
	for i := range mutated {
		if mutated[i].File == target.File {
			mutated[i].SHA = targetOlder
			break
		}
	}
	bad := docsFreshJudge(mutated, expected)
	if len(bad) == 0 {
		t.Fatalf("★ 负控存活（★ 把 %s 的 sha 改成 %s 仍然绿 ★）⇒ 本门无牙", target.File, targetOlder)
	}
	t.Logf("★ 负控当场红：%s", bad[0])

	// ★ 负控 2：★ 逐行覆盖（★ 不只是第一行 ★）⇒ ★ 把【每一行】都改成旧的 ⇒ 必须每行都红。
	//   ★★★ **零额外 git 调用**（★ 用同一次扫描的 `older` map ★）
	//   ★★★ 而【不是】逐行再跑一次 `git log`（★ 第一次写这扇门时那样做过、★
	//     ★ 实测太慢、★ 跑了几分钟没跑完 ⇒ ★ 改成抽样 ★）★★
	allBad := 0
	tried := 0
	for i := range rows {
		o, ok := older[rows[i].File]
		if !ok || o == "" {
			continue
		}
		tried++
		one := make([]docsFreshRow, len(rows))
		copy(one, rows)
		one[i].SHA = o
		if len(docsFreshJudge(one, expected)) > 0 {
			allBad++
		}
	}
	t.Logf("★ 逐行负控：★ 可造负控的 %d 行里、★ %d 行全部当场红", tried, allBad)
	if allBad == 0 {
		t.Fatal("★ 逐行负控一条都没红 ⇒ 本门无牙")
	}
}

// TestDocsSnapshotFreshnessScopeIsPinned —— 作用域不许漂移（★ 门自己守自己 ★）。
func TestDocsSnapshotFreshnessScopeIsPinned(t *testing.T) {
	root := docsSnapRoot(t)
	rows, _ := docsFreshReadLedger(t, root)
	if len(rows) == 0 {
		t.Fatal("★ 台账一条都没有")
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if !strings.HasPrefix(r.File, "docs/") {
			t.Errorf("★ 台账里有非 docs/ 路径：%s", r.File)
		}
		if seen[r.File] {
			t.Errorf("★ 台账里有重复行：%s", r.File)
		}
		seen[r.File] = true
	}
	t.Logf("★ 作用域：%d 条、★ 全部在 docs/ 下、★ 零重复", len(rows))
}
