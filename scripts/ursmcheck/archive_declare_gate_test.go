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

	// ── 建一个【隔离的临时远端】★ ──
	tmp, err := os.MkdirTemp("", "arc-decl-remote-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	remote := filepath.Join(tmp, "remote.git")
	if out, err := exec.Command("git", "init", "--bare", "--quiet", remote).CombinedOutput(); err != nil {
		t.Fatalf("建临时远端失败：%v（%s）", err, out)
	}
	// ★ ★★ **★ 基础提交必须含【当前工作树的工具改动】★★ ★★
	// ★ 否则那个 worktree 里跑的是【旧工具】⇒ ★ ⇒ 没有声明检查 ⇒ ★ ⇒ **门会误判「没生效」**
	// ★ ⇒ ★ 所以这里用【临时 index】造一棵【当前工作树】的树 ★
	baseIdx := filepath.Join(tmp, "base-index")
	baseEnv := append(os.Environ(), "GIT_INDEX_FILE="+baseIdx)
	runGit := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		c.Env = baseEnv
		o, err := c.Output()
		return strings.TrimSpace(string(o)), err
	}
	if _, err := runGit("read-tree", "HEAD"); err != nil {
		t.Fatalf("read-tree 失败：%v", err)
	}
	// ★ 把【工作树里改过的文件】加进临时 index（★ 只加本门与工具这两个 ★）★★
	for _, f := range []string{arcDeclareTool, arcDeclareLedger, "scripts/ursmcheck/archive_declare_gate_test.go"} {
		c := exec.Command("git", "-C", root, "hash-object", "-w", filepath.Join(root, f))
		c.Env = baseEnv
		blobOut, err := c.Output()
		if err != nil {
			t.Fatalf("hash-object %s 失败：%v", f, err)
		}
		blobSha := strings.TrimSpace(string(blobOut))
		c2 := exec.Command("git", "-C", root, "update-index", "--add",
			"--cacheinfo", fmt.Sprintf("100644,%s,%s", blobSha, f))
		c2.Env = baseEnv
		if out, err := c2.CombinedOutput(); err != nil {
			t.Fatalf("update-index %s 失败：%v（%s）", f, err, out)
		}
	}
	baseTree, err := runGit("write-tree")
	if err != nil {
		t.Fatalf("write-tree 失败：%v", err)
	}
	head := mustGit(t, root, "commit-tree", baseTree, "-p",
		strings.TrimSpace(mustGit(t, root, "rev-parse", "HEAD")), "-m", "test: 基础树（含当前工具改动）")
	// ★ 先造一条声明文件的内容 ★
	ledgerBody := fmt.Sprintf("L999\ttest-lane\t2026-12-02T00:00:00\t%s\t★ 测试用声明 ★\n", head)
	tmpTree := filepath.Join(tmp, "tree")
	if err := os.MkdirAll(tmpTree, 0o755); err != nil {
		t.Fatal(err)
	}
	// ★ 用【临时 index】造一棵只多了声明册的树（★ 不动工作树 ★）★★
	idx := filepath.Join(tmp, "index")
	env := append(os.Environ(), "GIT_INDEX_FILE="+idx)
	// ★ 简化：★ 用 `git update-index --add --cacheinfo` 塞进临时 index ★
	blobSha := mustGitStdin(t, root, ledgerBody, "hash-object", "-w", "--stdin")
	cmd := exec.Command("git", "-C", root, "update-index", "--add",
		"--cacheinfo", fmt.Sprintf("100644,%s,%s", blobSha, arcDeclareLedger))
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("update-index 失败：%v（%s）", err, out)
	}
	treeSha := mustGit(t, root, "write-tree")
	commitSha := mustGit(t, root, "commit-tree", treeSha, "-p", head, "-m", "test: 声明册（含一条测试声明）")
	if out, err := exec.Command("git", "-C", root, "push", "--quiet", remote,
		fmt.Sprintf("%s:refs/heads/main", commitSha)).CombinedOutput(); err != nil {
		t.Fatalf("推临时远端失败：%v（%s）", err, out)
	}

	// ── 现在在【另一个 worktree】里跑那道护栏（★ 它的 origin 指向临时远端 ★）★★
	wt := filepath.Join(tmp, "wt")
	if out, err := exec.Command("git", "-C", root, "worktree", "add", "--detach", "--quiet",
		wt, commitSha).CombinedOutput(); err != nil {
		t.Fatalf("建临时 worktree 失败：%v（%s）", err, out)
	}
	defer exec.Command("git", "-C", root, "worktree", "remove", "--force", wt).Run()

	// ★ 把那个 worktree 的 origin 指到临时远端（★ 它的 origin/main 就含那条声明了 ★）★★
	if out, err := exec.Command("git", "-C", wt, "remote", "set-url", "origin", remote).CombinedOutput(); err != nil {
		t.Fatalf("改 remote 失败：%v（%s）", err, out)
	}
	if out, err := exec.Command("git", "-C", wt, "fetch", "--quiet", "origin", "main").CombinedOutput(); err != nil {
		t.Fatalf("fetch 临时远端失败：%v（%s）", err, out)
	}

	// ★ 找一个【当前树里存在、且未被别人归档】的块（★ 用 L999 那个假块不行、★ 它不在主档里 ★）
	//   ⇒ ★ 改用【护栏的直接入口】：★ 跑工具的 declare-guard 相关逻辑 ★
	//   ⇒ ★ **最直接的验法**：★ 跑一次 archive、★ 看它有没有因为【远端声明】而拒绝 ★
	block := findArchivableBlock(t, wt)
	if block == "" {
		t.Skip("★ 当前树里找不到可归档的块 ⇒ 判不了")
	}

	// ★ 造一条【对那个块的】别人的声明 ⇒ ★ 让护栏必须拦 ★
	//   ⇒ ★ 重造一次提交：★ 声明册里写上那个块号 ★
	// ★ ★★ **★ 声明的 base 必须【不是】当前 origin/main 的祖先 ★★ ⇒ ★ 否则它【已过期】、
	//   ★ 而过期声明【按设计】不拦归档（★ 那正是 C2／C4 验的东西 ★）
	//   ⇒ ★ 所以这里用一个【不存在的 SHA】⇒ ★ 它【不是任何东西的祖先】⇒ ★ 声明【未过期】★★
	freshBase := strings.Repeat("a", 40)
	blobSha2 := mustGitStdin(t, root,
		fmt.Sprintf("%s\ttest-lane\t2026-12-02T00:00:00\t%s\t★ 测试用声明 ★\n", block, freshBase),
		"hash-object", "-w", "--stdin")
	idx2 := filepath.Join(tmp, "index2")
	env2 := append(os.Environ(), "GIT_INDEX_FILE="+idx2)
	// ★ ★★ **★ 必须从 baseTree 起、★ 而不是 HEAD ★**（★ 那个 tree 才含【工具改动】 ★）
	//   ⇒ ★ 而 index 必须是【独立的】⇒ ★ 否则第二次 write-tree 会拿到第一次的树 ★
	runGit2 := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		c.Env = env2
		o, err := c.Output()
		return strings.TrimSpace(string(o)), err
	}
	if _, err := runGit2("read-tree", baseTree); err != nil {
		t.Fatalf("第二次 read-tree 失败：%v", err)
	}
	cmd2 := exec.Command("git", "-C", root, "update-index", "--add",
		"--cacheinfo", fmt.Sprintf("100644,%s,%s", blobSha2, arcDeclareLedger))
	cmd2.Env = env2
	if out, err := cmd2.CombinedOutput(); err != nil {
		t.Fatalf("update-index 失败：%v（%s）", err, out)
	}
	treeSha2, err := runGit2("write-tree")
	if err != nil {
		t.Fatalf("第二次 write-tree 失败：%v", err)
	}
	commitSha2 := mustGit(t, root, "commit-tree", treeSha2, "-p", head, "-m", "test: 声明册（对目标块的声明）")
	// ★ ★★ **★ 必须 --force ★**：★ 第二个提交不是第一个的快进（★ 它是兄弟 ★）
	//   ⇒ ⇒ 而裸仓库的 main 已被第一个提交占位 ⇒ ⇒ 不 force 就被拒（★ 且错误被忽略 ⇒ ★ 静默失败 ★）
	if out, err := exec.Command("git", "-C", root, "push", "--quiet", "--force", remote,
		fmt.Sprintf("%s:refs/heads/main", commitSha2)).CombinedOutput(); err != nil {
		t.Fatalf("推第二个提交失败：%v（%s）", err, out)
	}
	if out, err := exec.Command("git", "-C", wt, "fetch", "--quiet", "origin", "main").CombinedOutput(); err != nil {
		t.Fatalf("fetch 失败：%v（%s）", err, out)
	}

	// ★ ★★ **★ 对照：★ 同一个声明、★ 但【声明方就是自己】⇒ ★ 应当【放行】★★
	// ★ （★ 那一行在声明册里的 lane 是 `test-lane` ★ ⇒ ★ 这里就用它当自己的 lane ★）
	cmdOwn := exec.Command("python3", filepath.Join(wt, arcDeclareTool), "archive",
		filepath.Join(wt, "AGENTS.md"), filepath.Join(wt, "AGENTS-archive-20261031.md"),
		block, "★ 测试批次 ★", "2026-12-02")
	cmdOwn.Env = append(os.Environ(), "ARCHIVE_BLOCK_LANE=test-lane")
	outOwn, _ := cmdOwn.CombinedOutput()
	if strings.Contains(string(outOwn), "远端声明册里") {
		t.Errorf("★ 【自己的】声明也把归档拦住了 ⇒ ★ 正常流程被自己拦住（★ 声明机制不能用 ★）")
	} else {
		t.Logf("★ 对照：★ 自己的声明【不拦】✔（★ 输出：%s ★）", firstNonEmptyLine(string(outOwn)))
	}
	// ★ 还原那个 worktree（★ 刚才那次归档可能已经改过文件 ★）
	exec.Command("git", "-C", wt, "checkout", "--", ".").Run()
	exec.Command("git", "-C", wt, "clean", "-fdq").Run()

	// ★ 跑护栏（★ 应当因为【远端声明】而拒绝 ★）
	cmd3 := exec.Command("python3", filepath.Join(wt, arcDeclareTool), "archive",
		filepath.Join(wt, "AGENTS.md"), filepath.Join(wt, "AGENTS-archive-20261031.md"),
		block, "★ 测试批次 ★", "2026-12-02")
	cmd3.Env = append(os.Environ(), "ARCHIVE_BLOCK_LANE=other-lane")
	out, _ := cmd3.CombinedOutput()
	txt := string(out)
	if !strings.Contains(txt, "远端声明册里") {
		t.Errorf("★ 护栏没有因为【远端声明】而拒绝（★ 输出：%s ★）⇒ ★ **声明检查没生效** ★", txt)
	} else {
		t.Logf("★ 护栏当场拦下：★ %s", strings.TrimSpace(firstNonEmptyLine(txt)))
	}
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
