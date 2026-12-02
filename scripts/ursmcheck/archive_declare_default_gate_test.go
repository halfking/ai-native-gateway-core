package ursm_test

// archive_declare_default_gate_test.go —— 「声明成为默认动作」这道机制的门
// （★ 2026-12-02 L305 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ L300／L304 轮把「归档声明」机制做出来了、★ 但它是【车道手动跑的一条命令】⇒ ★ ⇒
//
//	★ **「忘声明」这个洞还在** ⇒ ★ ⇒ **而那正是这道护栏失效的根因** ★★
//
// ★ L305 轮把它变成**默认动作**：★ **归档时若远端没有本车道的声明 ⇒ 工具当场自动写一份
// 声明、★ 并拒绝归档** ⇒ ★ ⇒ **「忘声明」从【可能发生】变成【当场失败】** ★★
//
// # ★★ 判据（★ 4 条 ★）★★
//
//	C1 ★ **默认动作成立**：★ 归档时若远端没有本车道的声明 ⇒ ★ 工具**自动写一份声明**
//	   ＋ **拒绝归档**（★ exit ≠ 0 ★）＋ 输出里说清「请先提交并推送、★ 再重跑」。
//	C2 ★ **闭环成立**：★ 声明**到远端之后** ⇒ ★ 同一块**再归档** ⇒ ★ **成功**（★ exit ＝ 0 ★）。
//	C3 ★ **豁免口成立**：★ 设 `ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM=1` ⇒ ★ 跳过这一步 ⇒ ★ 归档成功。
//	C4 ★ **车道标识不许为空**：★ `ARCHIVE_BLOCK_LANE` 优先；★ 否则取 `git config user.email`；
//	   ★ 都没有 ⇒ 退化 `local`（★ 而【空字符串】会让【自己的声明】被当成【别人的】★ ⇒ ★
//	   ★ **那是【自己把自己拦住】、★ 必须防止** ★）。
//
// # ★★ 隔离方式（★ 沿 L304 轮那条教训 ★）★★
//
// ★ **独立的小仓**（★ 不是 worktree、★ 不是 clone 整个项目 ★）⇒ ★ ⇒ **零污染** ★
// ★ ⇒ ★ 而【护栏进程的工作目录必须是那个小仓】（★ 工具的 `repo_root()` 用
// ★ `git rev-parse --show-toplevel` ⇒ ★ ⇒ **跟 cwd 走** ⇒ ★ ⇒ cwd 错了、★ 它读的是
// ★ 主仓的 `origin/main` ⇒ ★ ⇒ **声明检查【看不到那个小仓的声明册】** ★）
// ★ ⇒ ★ **★ 而【这条只有门能抓到】★★（★ 本轮实测：★ 错误形态是「已归档 L999」⇒ ★
// ★   看起来像「护栏没生效」、★ 实际是「它看错了地方」 ★）
//
// # ★★ 诚实边界 ★★
//
// ★ 本门只判【工具的行为】⇒ ★ **不判**「声明是否合乎情理」⇒ ★ 那是 owner 口径 ★
// ★ 本门【不覆盖】真实共享远端 ⇒ ★ ⇒ **它对共享远端零副作用** ★
import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// arcDefTool ＝ 归档工具的仓内路径。
const arcDefTool = "scripts/tools/archive_block.py"

// arcDefBlock ＝ 隔离环境里造的主档块正文。
const arcDefBlock = "> ★★★★ **★ %s（★ 测试块 ★）**：★ 测试 ★\n> ★★★★★ **① ★★ 【★ 测试段 ★】★★】★★：★ 测试 ★\n"

// arcDefEnv 造一个隔离的小仓（★ 独立 .git、★ 独立 remote、★ 独立 cwd ★）。
func arcDefEnv(t *testing.T) (dir string, cleanup func()) {
	t.Helper()
	tmp, err := os.MkdirTemp("", "arc-decl-default-")
	if err != nil {
		t.Fatal(err)
	}
	cleanup = func() { os.RemoveAll(tmp) }
	iso := filepath.Join(tmp, "iso")
	if err := os.MkdirAll(iso, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", iso}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=decl-gate", "GIT_AUTHOR_EMAIL=[REDACTED:email]",
			"GIT_COMMITTER_NAME=decl-gate", "GIT_COMMITTER_EMAIL=[REDACTED:email]")
		o, err := c.CombinedOutput()
		return string(o), err
	}
	if _, err := run("init", "--quiet"); err != nil {
		t.Fatalf("建隔离仓失败：%v", err)
	}
	if _, err := run("config", "user.email", "[REDACTED:email]"); err != nil {
		t.Fatalf("配 user.email 失败：%v", err)
	}
	if _, err := run("config", "user.name", "decl-gate"); err != nil {
		t.Fatalf("配 user.name 失败：%v", err)
	}
	// ★ 复制工具 ★
	toolSrc, err := os.ReadFile(filepath.Join(arcDeclareRoot(t), arcDefTool))
	if err != nil {
		t.Fatal(err)
	}
	toolDst := filepath.Join(iso, "ab.py")
	if err := os.WriteFile(toolDst, toolSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	// ★ 造主档 ＋ 空归档档 ★
	if err := os.WriteFile(filepath.Join(iso, "AGENTS.md"),
		[]byte(fmt.Sprintf(arcDefBlock, "L999")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(iso, "AGENTS-archive-20261031.md"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run("add", "-A"); err != nil {
		t.Fatalf("git add 失败：%v", err)
	}
	if _, err := run("commit", "--quiet", "-m", "init"); err != nil {
		t.Fatalf("init 提交失败：%v", err)
	}
	// ★ origin 指向自己、★ 且【要有 main 分支】（★ 否则 fetch 报「无法找到远程引用 main」★）
	if _, err := run("branch", "-M", "main"); err != nil {
		t.Fatalf("建 main 分支失败：%v", err)
	}
	if _, err := run("remote", "add", "origin", "file://"+iso); err != nil {
		t.Fatalf("加 origin 失败：%v", err)
	}
	if _, err := run("update-ref", "refs/remotes/origin/main", "HEAD"); err != nil {
		t.Fatalf("造 origin/main 失败：%v", err)
	}
	if _, err := run("fetch", "--quiet", "origin", "main"); err != nil {
		t.Fatalf("fetch 失败：%v", err)
	}
	return iso, cleanup
}

// arcDefArchive 跑一次归档（★ 返回 (exit码, 输出) ★）。
func arcDefArchive(t *testing.T, iso, tag string, env ...string) (int, string) {
	t.Helper()
	c := exec.Command("python3", filepath.Join(iso, "ab.py"), "archive",
		filepath.Join(iso, "AGENTS.md"), filepath.Join(iso, "AGENTS-archive-20261031.md"),
		tag, "★ 测试批次 ★", "2026-12-02")
	// ★ ★★ **★ cwd 必须是隔离仓 ★★（★ 工具的 repo_root() 跟 cwd 走 ★）
	c.Dir = iso
	c.Env = append(os.Environ(), env...)
	out, err := c.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("跑归档失败：%v", err)
	}
	return code, string(out)
}

// arcDefGitEmail 读隔离仓的 git config user.email（★ 诊断用 ★）。
func arcDefGitEmail(t *testing.T, iso string) string {
	t.Helper()
	c := exec.Command("git", "-C", iso, "config", "--local", "user.email")
	o, _ := c.Output()
	return strings.TrimSpace(string(o))
}

// arcDefCommitPush 把隔离仓里的改动提交并推到它自己的 origin（★ 模拟「车道提交并推送声明」★）。
func arcDefCommitPush(t *testing.T, iso string) {
	t.Helper()
	run := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", iso}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=decl-gate", "GIT_AUTHOR_EMAIL=[REDACTED:email]",
			"GIT_COMMITTER_NAME=decl-gate", "GIT_COMMITTER_EMAIL=[REDACTED:email]")
		o, err := c.CombinedOutput()
		return string(o), err
	}
	if _, err := run("add", "-A"); err != nil {
		t.Fatalf("git add 失败：%v", err)
	}
	if _, err := run("commit", "--quiet", "-m", "声明"); err != nil {
		t.Fatalf("提交声明失败：%v", err)
	}
	if _, err := run("push", "--quiet", "origin", "main"); err != nil {
		t.Fatalf("推声明失败：%v", err)
	}
	if _, err := run("update-ref", "refs/remotes/origin/main", "HEAD"); err != nil {
		t.Fatalf("更新 origin/main 失败：%v", err)
	}
}

// TestArchiveDeclareIsDefault —— 「声明」是默认动作（C1 ＋ C2 ＋ C3）。
func TestArchiveDeclareIsDefault(t *testing.T) {
	iso, cleanup := arcDefEnv(t)
	defer cleanup()

	// ── C1：★ 远端没有本车道的声明 ⇒ 自动写声明 ＋ 拒绝归档 ★ ──
	code, out := arcDefArchive(t, iso, "L999")
	if code == 0 {
		t.Fatalf("★ 远端没有本车道的声明、★ 而归档【成功了】⇒ ★ **「忘声明」这个洞还在** ★\n%s", out)
	}
	if !strings.Contains(out, "没有本车道") {
		t.Errorf("★ 拒绝时没有说清「远端没有本车道的声明」⇒ ★ 输出：%s", out)
	}
	// ★ 声明必须【真的被写出来】★
	ledger := filepath.Join(iso, "scripts", "ursmcheck", "archive_declare_ledger.tsv")
	raw, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatalf("★ 声明册没被写出来：%v", err)
	}
	if !strings.Contains(string(raw), "L999") {
		t.Errorf("★ 声明册里没有 L999 那一条 ⇒ ★ 自动写声明没生效（★ 内容：%s ★）", raw)
	}
	t.Logf("★ C1：★ 自动写声明 ＋ 拒绝归档 ✔（★ exit=%d ★）", code)

	// ── C2：★ 声明到远端之后 ⇒ 同一块再归档 ⇒ 成功 ★ ──
	arcDefCommitPush(t, iso)
	code2, out2 := arcDefArchive(t, iso, "L999")
	if code2 != 0 {
		t.Fatalf("★ 声明已到远端、★ 而归档仍被拒 ⇒ ★ **闭环不成立**（★ exit=%d ★）\n%s", code2, out2)
	}
	t.Logf("★ C2：★ 声明到远端后归档成功 ✔（★ exit=%d ★）", code2)

	// ── C3：★ 豁免口 ⇒ 跳过这一步 ──
	//   ★ 换一个新块、★ 且【不给它写声明】⇒ ★ 豁免口应当放行 ★
	if err := os.WriteFile(filepath.Join(iso, "AGENTS.md"),
		[]byte(fmt.Sprintf(arcDefBlock, "L998")), 0o644); err != nil {
		t.Fatal(err)
	}
	code3, out3 := arcDefArchive(t, iso, "L998", "ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM=1")
	if code3 != 0 {
		t.Fatalf("★ 设了豁免口、★ 而归档仍被拒 ⇒ ★ **豁免口不成立**（★ exit=%d ★）\n%s", code3, out3)
	}
	t.Logf("★ C3：★ 豁免口放行 ✔（★ exit=%d ★）", code3)
}

// TestArchiveDeclareLaneIdentity —— 车道标识不许为空（C4）。
func TestArchiveDeclareLaneIdentity(t *testing.T) {
	iso, cleanup := arcDefEnv(t)
	defer cleanup()

	// ★ 环境变量优先 ★
	code, out := arcDefArchive(t, iso, "L999", "ARCHIVE_BLOCK_LANE=lane-explicit")
	if code == 0 {
		t.Fatalf("★ 没有声明时归档【成功】了 ⇒ ★ 默认动作不成立\n%s", out)
	}
	ledger := filepath.Join(iso, "scripts", "ursmcheck", "archive_declare_ledger.tsv")
	raw, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatalf("★ 声明册没被写出来：%v", err)
	}
	if !strings.Contains(string(raw), "lane-explicit") {
		t.Errorf("★ 声明里的 lane 不是环境变量给的那个 ⇒ ★ lane 解析不对（★ 内容：%s ★）", raw)
	}
	t.Logf("★ C4：★ 环境变量优先 ✔")

	// ★ ★★ **★ 而【退化链的最后一环、★ 也是最险的一环】★★ ★★：
	//	★ 【两层配置都空】⇒ ★ ⇒ lane 退到 `local` ⇒ ★ ⇒ **那不区分车道**
	//	  ★ ⇒ ★ ⇒ **⇒ 而【空 lane 更糟】：★ 它会让【自己的声明】被当成【别人的】★★
	//	  ★ ⇒ ★ ⇒ **⇒ 所以判据是「lane 永不空」**（★ 那是【真缺陷】★）
	//	  ★ ⇒ ★ ⇒ **而「退到 local」只是【不完美】、★ 不是缺陷** ⇒ ★ ⇒ 工具【明说】即可 ★★
	//	★ ⇒ ★ ⇒ **⇒ 用【直接调 current_lane】测 ⇒ ★ 不依赖 git config 的作用域层级 ★★
	pyLane := `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("ab", sys.argv[1])
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
print(m.current_lane(sys.argv[2], sys.argv[3]))
`
	runLane := func(override string) (string, string) {
		c := exec.Command("python3", "-c", pyLane, filepath.Join(iso, "ab.py"), iso, override)
		// ★ ⇒ ★ ★ **★ 必须把【环境变量】也清掉 ★★（★ 否则它会抢在 git config 前面 ★）
		//	  ★ ⇒ ★ ⇒ **而【那正是本函数的第一优先级】** ⇒ ★ ⇒ 不清它就【测不到退化链】★★
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		c.Env = append(c.Env, "ARCHIVE_BLOCK_LANE=")
		o, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("调 current_lane 失败：%v（%s）", err, o)
		}
		// ★ ★★ **★ 解析：★ lane 是【最后一行】（★ 前面可能夹着警告 ★）★★ ★★
		lines := []string{}
		for _, ln := range strings.Split(strings.TrimSpace(string(o)), "\n") {
			if strings.TrimSpace(ln) != "" {
				lines = append(lines, ln)
			}
		}
		if len(lines) == 0 {
			return "", ""
		}
		last := strings.TrimSpace(lines[len(lines)-1])
		rest := strings.Join(lines[:len(lines)-1], "\n")
		return last, rest
	}
	// ★ ⇒ ★ ★ **★ 而【两层都空】要【真的两层都空】★★ ★★：
	//	★ 隔离仓的【本地】config 里【设了 user.email】（★ 见 arcDefEnv ★）⇒ ★ ⇒ 必须清掉 ★
	//	  ★ ⇒ ★ ⇒ **而【清本地那份】要用 `--local`、★ 且【不能带 GIT_CONFIG_GLOBAL】**
	//	    （★ 带上的话、★ `--local --unset-all` 仍能工作、★ 但【读】的时候才需要清全局 ★）★★
	runCfgLocal := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", iso}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=decl-gate", "GIT_AUTHOR_EMAIL=[REDACTED:email]",
			"GIT_COMMITTER_NAME=decl-gate", "GIT_COMMITTER_EMAIL=[REDACTED:email]")
		c.CombinedOutput()
	}
	runCfgLocal("config", "--local", "--unset-all", "user.email")

	// ★ 显式给 ⇒ 优先 ★
	got, _ := runLane("lane-explicit")
	if got != "lane-explicit" {
		t.Errorf("★ current_lane 没有优先用显式值 ⇒ ★ 拿到 %q", got)
	}
	// ★ 不给、★ 且两层都空 ⇒ ★ **lane 必须是 `local`、★ 且绝不空 ★**
	got2, warn2 := runLane("")
	if got2 == "" {
		t.Errorf("★ current_lane 在【两层配置都空】时返回了【空 lane】⇒ ★ ★ **那会让自己的声明被当成别人的】⇒ ★ ⇒ **自己把自己拦住** ★")
	}
	if got2 == "local" && !strings.Contains(warn2, "不区分车道") {
		t.Errorf("★ 退到 `local` 时、★ 工具【没有】明说「这不区分车道」⇒ ★ ★ **调用方会误以为声明有效】⇒ ★ ⇒ 【缺口被掩盖了】 ★\n%s", warn2)
	}
	t.Logf("★ C4：★ 显式优先 ✔ ／ 两层都空时退到 %q（★ 绝不空 ★）✔", got2)
}
