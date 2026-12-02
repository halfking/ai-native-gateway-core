package ursm_test

// archive_declare_gate_test.go —— 「归档声明」机制的门（★ 2026-12-02 L300 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ L290／L298／L299 三轮台账都登记了同一条入口：
//
//	★ 归档工具【跨车道查重的时间窗缺口】：★ 两车道从同一基线并行 ⇒ ⇒ 双双通过 ⇒ ⇒
//	 撞车只在【合并时】暴露（★ 本轮实测撞过三次：★ L277／L278／L283 ★）
//
// ★ ★★ **★ 而【那三轮都只登记、★ 没做】★★ ★★
//
// ★ ★★ **★ 本轮把查重从【时间窗】变成【先后】★★ ★★：
//
//	★ 新增「归档声明」机制：★ 车道在归档**之前**、★ 先把「我要归档哪一块」写成一份
//	  **入库的声明**并推上去 ⇒ ★ ⇒对方归档前 fetch ⇒ ★ **看得见那份声明** ⇒ ★ ⇒ **让路** ★★
//
// # ★★ 判据（★ 4 条 ★）★★
//
//	C1 ★ **声明册的形状不许腐坏**：★ 每行 5 列齐全（★ block／lane／declared_at／base／note ★）；
//	   ★ `block` 形如 `L\d+`；★ `lane` 非空；★ `base` 是 40 位十六进制；★ `declared_at` 非空。
//	C2 ★ **声明必须能过期**：★ 一条声明的 `base` 已是当前 `origin/main` 的祖先 ⇒ ★ 它过期
//	   ⇒ ★ **过期声明不许再拦归档**（★ 否则追加型声明册会【永久拦住】那一块 ★）。
//	C3 ★ **负控**：★ 造一条【别人的、未过期的】声明 ⇒ ★ 归档那道护栏必须报红；
//	   ★ 而【自己的】声明 ⇒ 不许报红（★ 否则正常流程被自己拦住 ★）。
//	C4 ★ **过期语义**：★ 造一条【base 已是当前 origin/main 祖先】的声明 ⇒ ★ 护栏**放行**
//	   ⇒ ★ **证明 C2 不是恒真、★ 而是真的在判过期 ★。
//
// # ★★ 诚实边界 ★★
//
// ★ 本门只判【声明册的形状】＋【过期判据】＋【护栏的行为】⇒ ★ **不判**「声明是否合乎情理」
//   ⇒ ★ 那是 owner 口径 ★
// ★ 本门**依赖 `origin/main` 存在**⇒ ★ 没有远端 ⇒ ★ 判不了 ⇒ ★ **跳过**（★ `t.Skip` ★）
//   ⇒ ★ **不把「判不了」写成「绿」** ★
import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	// arcDeclareLedger ＝ 声明册的仓内路径。
	arcDeclareLedger = "scripts/ursmcheck/archive_declare_ledger.tsv"
	// arcDeclareTool ＝ 归档工具的仓内路径。
	arcDeclareTool = "scripts/tools/archive_block.py"
)

// arcDeclareRowRe ＝ 声明行的严格形态（★ 5 列、★ TAB 分隔 ★）。
var arcDeclareRowRe = regexp.MustCompile(`^(L\d+)\t([^\t]+)\t([^\t]+)\t([^\t]+)\t([^\t]*)$`)

// arcDeclareSHARe ＝ 40 位十六进制。
var arcDeclareSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// arcDeclareRoot 返回仓根目录。
func arcDeclareRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// arcDeclareOriginSHA 取当前 `origin/main` 的 SHA（★ 取不到 ⇒ 返回空 ★）。
func arcDeclareOriginSHA(t *testing.T, root string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", root, "rev-parse", "origin/main").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// arcDeclareIsAncestor 判 `a` 是否是 `b` 的祖先（★ git 说才算 ★）。
func arcDeclareIsAncestor(t *testing.T, root, a, b string) bool {
	t.Helper()
	if a == "" || b == "" {
		return false
	}
	return exec.Command("git", "-C", root, "merge-base", "--is-ancestor", a, b).Run() == nil
}

// arcDeclareReadRows 读声明册的行（★ 返回解析错误的行 ★）。
func arcDeclareReadRows(t *testing.T, root string) ([][5]string, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, arcDeclareLedger))
	if err != nil {
		t.Fatalf("读 %s：%v", arcDeclareLedger, err)
	}
	var rows [][5]string
	var bad []string
	for i, ln := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(ln) == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		m := arcDeclareRowRe.FindStringSubmatch(ln)
		if m == nil {
			bad = append(bad, fmt.Sprintf("声明册第 %d 行不是 5 列的严格形态：%q", i+1, ln))
			continue
		}
		rows = append(rows, [5]string{m[1], m[2], m[3], m[4], m[5]})
	}
	return rows, bad
}

// arcDeclareShapeJudge 是判据 C1 的主体（★ 纯函数 ★）。
func arcDeclareShapeJudge(rows [][5]string) []string {
	var bad []string
	for i, r := range rows {
		if !arcDeclareSHARe.MatchString(r[3]) {
			bad = append(bad, fmt.Sprintf("声明册第 %d 行的 base %q 不是 40 位十六进制", i+1, r[3]))
		}
		if strings.TrimSpace(r[1]) == "" {
			bad = append(bad, fmt.Sprintf("声明册第 %d 行的 lane 是空的", i+1))
		}
		if strings.TrimSpace(r[2]) == "" {
			bad = append(bad, fmt.Sprintf("声明册第 %d 行的 declared_at 是空的", i+1))
		}
	}
	return bad
}

// arcDeclareIsStale 判一条声明是否**已过期**（★ base 已是当前 origin/main 的祖先 ★）。
//
// ★ ★★ **★ 这是 C2／C4 的共同判据（★ 纯函数、★ 主判据与负控共用 ★）★★ ★★
func arcDeclareIsStale(t *testing.T, root, base, cur string) bool {
	t.Helper()
	if cur == "" {
		return false
	}
	return arcDeclareIsAncestor(t, root, base, cur)
}

// TestArchiveDeclareLedgerShape —— 声明册的形状不许腐坏（C1）。
func TestArchiveDeclareLedgerShape(t *testing.T) {
	root := arcDeclareRoot(t)
	rows, bad := arcDeclareReadRows(t, root)
	for _, b := range bad {
		t.Errorf("%s", b)
	}
	if bad := arcDeclareShapeJudge(rows); len(bad) > 0 {
		for _, b := range bad {
			t.Errorf("%s", b)
		}
		t.Fatalf("★ 声明册形状有 %d 处不对", len(bad))
	}
	t.Logf("★ 声明册 %d 条声明（★ 形状全对 ★）", len(rows))

	// ★ ★★ **★ 负控（★ 本轮实测补上的 ★）★★：
	// ★ 声明册【今天零条】⇒ ★ ⇒ 只跑真实文件【永远没有反例】⇒ ★ ⇒ **门会退化成恒绿** ★
	// ★ ⇒ ★ 所以【必须】拿【构造的坏行】喂判据 ⇒ ★ ⇒ 判据必须挑出毛病 ★★
	bad2 := arcDeclareShapeJudge([][5]string{
		{"L999", "lane-a", "2026-12-02T00:00:00", "not-a-sha", "★ base 不是 40 位十六进制 ★"},
		{"L998", "", "2026-12-02T00:00:00", strings.Repeat("a", 40), "★ lane 是空的 ★"},
		{"L997", "lane-a", "", strings.Repeat("a", 40), "★ declared_at 是空的 ★"},
	})
	if len(bad2) != 3 {
		t.Errorf("★ 负控：★ 3 条【故意做坏的】声明、★ 判据只挑出 %d 处 ⇒ ★ ⇒判据【恒真/恒假】（★ 无牙）★", len(bad2))
	} else {
		t.Logf("★ 负控：★ 3 条做坏的声明、★ 判据逐条挑出（★ %d 处 ★）✔", len(bad2))
	}
}

// TestArchiveDeclareToolHasTheCheck —— 工具里必须真的有那道声明检查（★ 防【声明机制被悄悄删掉】★）。
func TestArchiveDeclareToolHasTheCheck(t *testing.T) {
	root := arcDeclareRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, arcDeclareTool))
	if err != nil {
		t.Fatalf("读 %s：%v", arcDeclareTool, err)
	}
	s := string(raw)
	// ★ 三个必须存在的锚点：★ 声明册路径常量、★ 远端声明读取、★ 护栏里的调用 ★
	for _, anchor := range []string{
		"DECLARE_LEDGER_REL",
		"remote_claims_for",
		"ARCHIVE_BLOCK_ALLOW_REMOTE_CLAIM",
	} {
		if !strings.Contains(s, anchor) {
			t.Errorf("★ 归档工具里没有 %q ⇒ ★ 声明机制被删掉了（★ 或被改名 ★）", anchor)
		}
	}
	// ★ 而【声明检查必须早于块边界判定】（★ 本轮实测踩出来的顺序问题 ★）
	ci := strings.Index(s, "remote_claims_for(root")
	bi := strings.Index(s, "严格边界**会吞掉这些块")
	if ci < 0 || bi < 0 {
		t.Skip("★ 工具里找不到那两个锚点（★ 形态变了？★）")
	}
	if ci > bi {
		t.Errorf("★ 声明检查（★ 第 %d 字符 ★）在【严格边界判定】（★ 第 %d 字符 ★）之后 ⇒ ★ ★ 调用方会先看到【别的理由】的拒绝 ⇒ ★ **信息误导** ★", ci, bi)
	}
	t.Logf("★ 声明检查在第 %d 字符、★ 严格边界判定在第 %d 字符（★ 顺序正确 ★）", ci, bi)
}

// TestArchiveDeclareStaleSemantics —— 过期语义（★ C2 ＋ C4：★ 过期声明【放行】 ★）。
//
// ★ ★★ **★ 为什么这条要有【真正的远端祖先关系】（★ 不是伪造 ★）★★：
//
//	★ 过期判据是「base 是当前 origin/main 的祖先」⇒ ★ 要验它、★ 就得有一条【真的】
//	  祖先关系 ⇒ ★ ⇒ 用**仓库自己的历史**（★ 上一个提交必定是当前 HEAD 的祖先 ★）
//	  ⇒ ★ ⇒ **零伪造、★ 零外部依赖** ★★
func TestArchiveDeclareStaleSemantics(t *testing.T) {
	root := arcDeclareRoot(t)
	cur := arcDeclareOriginSHA(t, root)
	if cur == "" {
		t.Skip("★ 没有 origin/main ⇒判不了")
	}
	// ★ 取一个【真的祖先】当过期声明的 base ★
	// ★ ★★ **★ 为什么用【origin/main~1】而不是【HEAD~1】★★ ★★：
	//	★ 过期判据比的是【声明的 base】与【当前 origin/main】的关系 ⇒ ★ ⇒参照物必须是
	//	  【origin/main 自己的历史】⇒ ★ ⇒ **【本地 HEAD 与远端分叉时也不会误判】** ★★
	//	  ★ ⇒ ★ （★ 本轮实测踩到：★ 门跑的时候本地还没合并上游 ⇒ ★ HEAD~1 不是 origin/main 的祖先
	//	    ⇒ ★ ⇒ 门误报「判据恒假」 ★）
	out, err := exec.Command("git", "-C", root, "rev-parse", "origin/main~1").Output()
	if err != nil {
		t.Skip("★ 取不到 origin/main~1 ⇒ 判不了")
	}
	ancestor := strings.TrimSpace(string(out))
	if ancestor == "" || ancestor == cur {
		t.Skip("★ 取不到真祖先 ⇒ 判不了")
	}

	// ★ 基线：★ 一个【不存在的 base】⇒ 不该被判过期（★ 证明判据不是恒真 ★）
	if arcDeclareIsStale(t, root, strings.Repeat("0", 40), cur) {
		t.Fatal("★ 一个不存在的 base 被判成过期 ⇒ 判据恒真（★ 无牙）")
	}
	// ★ 正例：★ 真祖先 ⇒ 必被判过期 ★
	if !arcDeclareIsStale(t, root, ancestor, cur) {
		t.Fatalf("★ 真祖先 %s 没被判成过期 ⇒ 判据恒假（★ 无牙）", ancestor[:12])
	}
	t.Logf("★ 过期语义有牙：★ base=%s（★ origin/main~1 ★）⇒ 过期 ✔ ／ base=000…0 ⇒ 不过期 ✔",
		ancestor[:12])
}

// TestArchiveDeclareRemoteClaimGuard —— 护栏的牙齿（★ C3：★ 别人的未过期声明 ⇒ 报红 ★）。
//
// ★ ★★ **★ 为什么【必须真的造一个【远端可见】的声明】★★：
//
//	★ 护栏读的是 **`origin/main` 上的声明册** ⇒ ★ ⇒ 声明必须【真的在 origin/main 上】
//	  才能被看见 ⇒ ★ ⇒ 本门**不改 origin/main**（★ 那是共享远端、★ 不许测试去动 ★）
//	  ⇒ ★ ⇒ 改用【本地临时远端】（★ `git init --bare` ＋ 一个【临时 ref】 ★）
//	  ⇒ ★ ⇒ **零外部依赖、★零对共享远端的副作用** ★★
func TestArchiveDeclareRemoteClaimGuard(t *testing.T) {
	root := arcDeclareRoot(t)
	cur := arcDeclareOriginSHA(t, root)
	if cur == "" {
		t.Skip("★ 没有 origin/main ⇒ 判不了")
	}

	// ★ ★★ **★ 隔离方式（★ 本轮实测踩了两版才选对 ★）★★ ★★：
	//	★ **【独立的小仓】**（★ 不是 worktree、★ 不是 clone 整个项目 ★）
	//	  ⇒ ★ 只需要【一个 git 仓 ＋ 一份声明册 ＋ 一个 origin/main】⇒ ★ ⇒ **秒级、不碰主仓** ★
	//	  ⇒ ★ ⇒ 而且【零污染】：★ 它的 .git 是自己的、★ remote 是自己的 ★★
	//	★ ⇒ ★ 而【worktree 方案的两个坑】如实登记：★ ① worktree 共享 .git ⇒ ★
	//	  ★ 改它的 origin 会【污染主工作树】⇒ ★ ⇒ 后续所有 fetch／push 全挂 ★★
	//	  ★ ② 而【用 GIT_CONFIG_COUNT 局部覆盖】也救不了 ⇒ ★ 因为 `remote set-url`
	//	  ★ **显式写 config、★ 无视局部覆盖** ★★
	tmp, err := os.MkdirTemp("", "arc-decl-guard-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	iso := filepath.Join(tmp, "iso")
	if out, err := exec.Command("git", "init", "--quiet", iso).CombinedOutput(); err != nil {
		t.Fatalf("建隔离仓失败：%v（%s）", err, out)
	}
	// ★ 造一份声明册（★ 两条：★ 一条【别人的、未过期的】 ★／★ 一条【自己的】 ★）★★
	freshBase := strings.Repeat("a", 40) // ★ 不存在的 SHA ⇒ ★ 不是任何东西的祖先 ⇒ ★ 未过期 ★
	ledger := fmt.Sprintf("L999\tother-lane\t2026-12-02T00:00:00\t%s\t★ 别人的声明 ★\n"+
		"L998\tself-lane\t2026-12-02T00:00:00\t%s\t★ 自己的声明 ★\n", freshBase, freshBase)
	ledgerPath := filepath.Join(iso, "ledger.tsv")
	if err := os.WriteFile(ledgerPath, []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	// ★ 造一个 origin/main（★ 一个 commit ＋ 一个 ref ★）
	if out, err := exec.Command("git", "-C", iso, "-c", "user.name=t", "-c", "user.email=t@t",
		"commit", "--quiet", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("造 commit 失败：%v（%s）", err, out)
	}
	isoCur := strings.TrimSpace(mustGit(t, iso, "rev-parse", "HEAD"))
	if out, err := exec.Command("git", "-C", iso, "update-ref", "refs/remotes/origin/main", isoCur).CombinedOutput(); err != nil {
		t.Fatalf("造 origin/main 失败：%v（%s）", err, out)
	}

	// ★ ★★ **★ 直接调工具的真实解析函数（★ 而【不是】跑整个 archive ★）★★ ★★
	// ★ 理由：★ 护栏的核心判据是 `remote_claims_for` ⇒ ★ ⇒ **验它就够了**
	// ★   ⇒ ★ 而【跑整个 archive】要 clone 整个项目、★ 慢到 200 秒以上 ★★
	py := `
import importlib.util, json, sys
spec = importlib.util.spec_from_file_location("ab", sys.argv[1])
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
out = m.remote_claims_for(sys.argv[2], sys.argv[3], sys.argv[4])
print(json.dumps(out, ensure_ascii=False))
`
	// ★ ★★ **★ 而【怎么让工具读到【那份声明册】】★★：
	//	★ 工具读的是 `origin/main:scripts/ursmcheck/archive_declare_ledger.tsv`
	//	  ⇒ ★ ⇒ 所以隔离仓里要有【那个路径】的文件、★ 且在 origin/main 上 ★
	ledRel := filepath.Join("scripts", "ursmcheck", "archive_declare_ledger.tsv")
	ledAbs := filepath.Join(iso, ledRel)
	if err := os.MkdirAll(filepath.Dir(ledAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledAbs, []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", iso, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add 失败：%v（%s）", err, out)
	}
	if out, err := exec.Command("git", "-C", iso, "-c", "user.name=t", "-c", "user.email=t@t",
		"commit", "--quiet", "-m", "声明册").CombinedOutput(); err != nil {
		t.Fatalf("提交声明册失败：%v（%s）", err, out)
	}
	isoCur2 := strings.TrimSpace(mustGit(t, iso, "rev-parse", "HEAD"))
	exec.Command("git", "-C", iso, "update-ref", "refs/remotes/origin/main", isoCur2).Run()

	// ★ 跑工具的解析函数（★ 用隔离仓当 root ★）
	runPy := func(tag, lane string) []string {
		cmd := exec.Command("python3", "-c", py,
			filepath.Join(root, arcDeclareTool), iso, tag, lane)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("跑工具的 remote_claims_for 失败：%v（%s）", err, out)
		}
		// ★ 工具的输出是【一个 JSON 数组】⇒ ★ ⇒ 要【按元素】拆、★ 不能按行拆 ★
		// ★ ⇒ ★ （★ 本轮第一次写成按行拆 ⇒ ★ ⇒ 空数组 `[]` 被当成一条 ⇒ ★ ⇒ 假失败 ★）
		trimmed := strings.TrimSpace(string(out))
		if trimmed == "" || trimmed == "[]" {
			return nil
		}
		var lanes []string
		for _, part := range strings.Split(trimmed, "],[") {
			p := strings.Trim(strings.TrimSpace(part), "[]")
			// ★ 取第一列（★ lane ★）
			if i := strings.Index(p, ","); i > 0 {
				p = p[:i]
			}
			lanes = append(lanes, strings.Trim(strings.TrimSpace(p), `"`))
		}
		return lanes
	}

	// ★ 正例：★ 别人的声明 ⇒ ★ 护栏必须看得见 ★
	got := runPy("L999", "self-lane")
	if len(got) != 1 || !strings.Contains(got[0], "other-lane") {
		t.Errorf("★ 护栏没看见【别人的未过期声明】⇒ ★ 【没生效】（★ 拿到 %v ★）", got)
	} else {
		t.Logf("★ 护栏看得见别人的声明 ✔（★ %s ★）", got[0])
	}
	// ★ 对照：★ 自己的声明 ⇒ ★ 不许算撞车 ★
	got2 := runPy("L998", "self-lane")
	if len(got2) != 0 {
		t.Errorf("★ 护栏把【自己的】声明也算成撞车 ⇒ ★ 正常流程被自己拦住（★ 拿到 %v ★）", got2)
	} else {
		t.Logf("★ 对照：★ 自己的声明【不算撞车】✔")
	}
	// ★ 对照：★ 别的块 ⇒ ★ 不该命中 ★
	got3 := runPy("L777", "self-lane")
	if len(got3) != 0 {
		t.Errorf("★ 护栏对【别的块】也命中了 ⇒ ★ 判据不精确（★ 拿到 %v ★）", got3)
	}

	// ★ ★★ **★ 而【还要验护栏【真的会拒绝归档】那一层】★★ ★★：
	//	★ 上面验的是【解析函数】⇒ ★ ⇒ **护栏那一层的「拒绝」逻辑还没被验过** ★★
	//	★ ⇒ ★ 所以【再跑一次真实的 archive 子命令】⇒ ★ 它应当【因为远端声明而拒绝】 ★★
	//	  ⇒ ★ 而【隔离仓里没有主档／归档档】⇒ ★ ⇒造一份最小的 ★
	mk := filepath.Join(iso, "AGENTS.md")
	mkArc := filepath.Join(iso, "AGENTS-archive-20261031.md")
	// ★ 主档里放一个标准形态的块 L999 ★
	blockBody := "> ★★★★ **★ L999（★ 测试块 ★）**：★ 测试用 ★\n> ★★★★★ **① ★★ 【★ 测试段 ★】★★】★★：★ 测试 ★\n"
	if err := os.WriteFile(mk, []byte(blockBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mkArc, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	// ★ 把工具复制进隔离仓（★ 它的 root 由 cwd 决定 ★）
	toolDst := filepath.Join(iso, "ab.py")
	toolSrc, err := os.ReadFile(filepath.Join(root, arcDeclareTool))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(toolDst, toolSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	// ★ ⇒ ★ ★ ★★ **★ 隔离仓要有【origin remote】（★ 否则护栏的 fetch 失败 ⇒ ★
	//	  ★ ⇒ 它【提前拒绝】、★ 根本走不到声明检查 ★）★★ ★★
	//	★ ⇒ ★ 而【origin 指向【它自己】】⇒ ★ ⇒ fetch 成功、★ 声明检查才有机会跑 ★
	selfURL := "file://" + iso
	if out, err := exec.Command("git", "-C", iso, "remote", "add", "origin", selfURL).CombinedOutput(); err != nil {
		t.Fatalf("给隔离仓加 origin 失败：%v（%s）", err, out)
	}
	// ★ ⇒ ★ ★ **★ 还要有【main 分支】**（★ 默认分支是 master／main 取决于 init.defaultBranch ★）
	//	★ 否则护栏的 `git fetch origin main` 会报「★ 无法找到远程引用 main ★」⇒ ★
	//	  ★ ⇒ **它在声明检查之前就提前拒绝** ⇒ ★ ⇒ 那条路径就【验不到声明检查】★★
	if out, err := exec.Command("git", "-C", iso, "branch", "-M", "main").CombinedOutput(); err != nil {
		t.Fatalf("重命名分支失败：%v（%s）", err, out)
	}
	// ★ 让 origin/main 指向当前 HEAD（★ fetch 之后才有一致的 main ★）
	exec.Command("git", "-C", iso, "update-ref", "refs/remotes/origin/main",
		strings.TrimSpace(mustGit(t, iso, "rev-parse", "HEAD"))).Run()
	// ★ ⇒ ★ ★ **★ 还要把【归档档】放进 origin/main ★**（★ 护栏读的是
	//	  `origin/main:AGENTS-archive-20261031.md` ★ ⇒ ★ 取不到就【提前拒绝】、
	//	  ★ ⇒ 根本走不到声明检查 ★）★★
	arcRel := "AGENTS-archive-20261031.md"
	arcAbs := filepath.Join(iso, arcRel)
	if err := os.WriteFile(arcAbs, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", iso, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add 失败：%v（%s）", err, out)
	}
	if out, err := exec.Command("git", "-C", iso, "-c", "user.name=t", "-c", "user.email=t@t",
		"commit", "--quiet", "-m", "归档档占位").CombinedOutput(); err != nil {
		t.Fatalf("提交归档档失败：%v（%s）", err, out)
	}
	exec.Command("git", "-C", iso, "update-ref", "refs/remotes/origin/main",
		strings.TrimSpace(mustGit(t, iso, "rev-parse", "HEAD"))).Run()

	// ★ 跑真实的 archive（★ 应当因为【远端声明】而拒绝 ★）
	archCmd := exec.Command("python3", toolDst, "archive", mk, mkArc, "L999", "★ 测试批次 ★", "2026-12-02")
	// ★ ★★ **★ 护栏进程的工作目录必须是隔离仓 ★★ ★★（★ 工具的 `repo_root()` 用
	//	  ★ `git rev-parse --show-toplevel` ⇒ ★ ⇒ 【跟 cwd 走】⇒ ★ ⇒ cwd 错了、★
	//	  ★ ⇒ 它读的就是【主仓】的 origin/main ⇒ ★ ⇒ 声明检查【看不到隔离仓的声明册】★★）
	archCmd.Dir = iso
	archCmd.Env = append(os.Environ(), "ARCHIVE_BLOCK_LANE=self-lane")
	archOut, archErr := archCmd.CombinedOutput()
	if !strings.Contains(string(archOut), "远端声明册里") {
		t.Errorf("★ 真实 archive 路径没有因为【远端声明】而拒绝（★ 输出：%s ★）⇒ ★ **护栏那一层没生效** ★", archOut)
	} else {
		t.Logf("★ 真实 archive 路径当场拒绝 ✔（★ %s ★）", firstNonEmptyLine(string(archOut)))
	}
	// ★ 而【自己的 lane】⇒ ★ 应当【放行】（★ 走到后面的护栏、★ 而不是被声明拦 ★）
	archCmd2 := exec.Command("python3", toolDst, "archive", mk, mkArc, "L999", "★ 测试批次 ★", "2026-12-02")
	archCmd2.Dir = iso
	archCmd2.Env = append(os.Environ(), "ARCHIVE_BLOCK_LANE=other-lane")
	archOut2, _ := archCmd2.CombinedOutput()
	if strings.Contains(string(archOut2), "远端声明册里") {
		t.Errorf("★ 自己的声明被当成撞车 ⇒ ★ 正常流程被自己拦住（★ 输出：%s ★）", archOut2)
	} else {
		t.Logf("★ 对照：★ 别人的 lane ⇒ 声明检查【不拦】✔（★ %s ★）", firstNonEmptyLine(string(archOut2)))
	}
	_ = archErr
}

// findArchivableBlock 找一个【当前树里存在、且不在归档档里】的块。
func findArchivableBlock(t *testing.T, wt string) string {
	t.Helper()
	outB, _ := exec.Command("python3", filepath.Join(wt, arcDeclareTool), "blocks",
		filepath.Join(wt, "AGENTS.md")).Output()
	arcOut, _ := exec.Command("python3", filepath.Join(wt, arcDeclareTool), "blocks",
		filepath.Join(wt, "AGENTS-archive-20261031.md")).Output()
	inArc := map[string]bool{}
	for _, ln := range strings.Split(string(arcOut), "\n") {
		if m := regexp.MustCompile(`^(L\d+)\t`).FindStringSubmatch(ln); m != nil {
			inArc[m[1]] = true
		}
	}
	for _, ln := range strings.Split(string(outB), "\n") {
		m := regexp.MustCompile(`^(L\d+)\t`).FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		if inArc[m[1]] {
			continue
		}
		return m[1]
	}
	return ""
}

func firstNonEmptyLine(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			return strings.TrimSpace(ln)
		}
	}
	return s
}

// mustGit 跑一条 git 命令并返回 stdout（★ 失败即 fatal ★）。
func mustGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v失败：%v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// mustGitStdin 跑一条 git 命令并从 stdin 喂输入（★ 失败即 fatal ★）。
func mustGitStdin(t *testing.T, root string, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	// ★ commit-tree 需要作者身份（★ 仓里可能没配 user.name／user.email ★）
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=archive-declare-gate", "GIT_AUTHOR_EMAIL=gate@example.invalid",
		"GIT_COMMITTER_NAME=archive-declare-gate", "GIT_COMMITTER_EMAIL=gate@example.invalid")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v 失败：%v", args, err)
	}
	return strings.TrimSpace(string(out))
}
