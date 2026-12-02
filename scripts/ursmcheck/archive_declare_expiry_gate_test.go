package ursm_test

// archive_declare_expiry_gate_test.go —— 「声明过期」判据的门（★ 2026-12-03 L306 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ L305 轮登记的那条入口：
//
//	★ 过期判据是【启发式】不是【绝对】：★ 现在是【base 是祖先 ⇒ 过期】★
//	  ⇒ ★ ⇒ **⇒ 而【基于是祖先】只说明【时间关系】、★ 不说明【那块被处理了】★★
//	  ⇒ ★ ⇒ **⇒ 所以它会【假过期】：★ 一个【还没归档】的块、★ 只要有人【在它声明之后】
//	    ★ 推了任何一笔提交、★ 它就【被判过期】⇒ ★ ⇒ **★ 那道护栏就在那一刻【静默失效】了】★★**
//
// ★ L306 轮把过期判据改成**绝对**：★ **「该块在远端归档档里已有副本」⇒ 过期** ★★
//
// # ★★ 判据（★ 3 条 ★）★★
//
//	C1 ★ **绝对判据成立**：★ 该块在远端归档档里已有副本 ⇒ ★ 那条声明**过期**
//	   ⇒ ★ **不再拦归档**（★ 事实、★ 而非推断 ★）。
//	C2 ★ **绝对判据【不被启发式压过】**：★ 该块**还没归档**、★ 而声明的 `base`
//	   **已是当前 `origin/main` 的祖先** ⇒ ★ 那条声明**仍然活**（★ 不许被启发式假过期 ★）。
//	   ★ ★★ **★★ 而这一条【是本轮实测踩出来的设计错误】★★ ★★：
//	   ★   ★ 我第一版把两条判据写成【并集】（★ 任一成立即过期 ★）⇒ ★ ⇒ **实测无效** ★
//	   ★   ★ ⇒ 因为【并集】⇒ ★ B 的假过期【照样】放行 ⇒ ★ ⇒ **★ 而 A 必须【取代】B、★ 而不是【并集】★★**
//	   ★   ★ ⇒ ★ **⇒ 「假过期」这个洞、★ 只有在【A 优先】时才被堵上** ★★
//	C3 ★ **兜底不失效**：★ 远端归档档**取不到**时（★ 判据 A 判不了 ★）⇒ ★
//	   退回启发式 B（★ base 是祖先 ⇒ 过期 ★）⇒ ★ **不因为「判不了」就【永久拦住】** ★★
//
// # ★★ 隔离方式（★ 沿 L304／L305 轮那条教训 ★）★★
//
// ★ **独立的小仓**（★ 不是 worktree、★ 不是 clone 整个项目 ★）⇒ ★ ⇒ **零污染** ★
// ★ ⇒ ★ 而【护栏进程的工作目录必须是那个小仓】（★ 工具的 `repo_root()`跟 cwd 走 ★）
// ★ ⇒ ★ **⇒ 而【这一条只有门能抓到】★★
import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// arcExpTool ＝ 归档工具的仓内路径。
const arcExpTool = "scripts/tools/archive_block.py"

// arcExpEnv 造一个隔离的小仓（★ 含一份声明册 ＋ 一份归档档 ★）。
//
// ★ `archived` 决定归档档里**有没有**那一块（★ 这是判据 A 的输入 ★）。
// ★ `baseIsAncestor` 决定声明的 `base` 是不是当前 origin/main 的祖先（★ 判据 B 的输入 ★）。
func arcExpEnv(t *testing.T, archived bool, baseIsAncestor bool) (dir string, cleanup func()) {
	t.Helper()
	tmp, err := os.MkdirTemp("", "arc-decl-expiry-")
	if err != nil {
		t.Fatal(err)
	}
	cleanup = func() { os.RemoveAll(tmp) }
	iso := filepath.Join(tmp, "iso")
	if err := os.MkdirAll(filepath.Join(iso, "scripts", "ursmcheck"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(iso, "scripts", "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", iso}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=exp-gate", "GIT_AUTHOR_EMAIL=[REDACTED:email]",
			"GIT_COMMITTER_NAME=exp-gate", "GIT_COMMITTER_EMAIL=[REDACTED:email]")
		o, err := c.CombinedOutput()
		return string(o), err
	}
	if _, err := run("init", "--quiet"); err != nil {
		t.Fatalf("建隔离仓失败：%v", err)
	}
	for _, kv := range [][2]string{{"user.email", "[REDACTED:email]"}, {"user.name", "exp-gate"}} {
		if _, err := run("config", "--local", kv[0], kv[1]); err != nil {
			t.Fatalf("配 config 失败：%v", err)
		}
	}
	toolSrc, err := os.ReadFile(filepath.Join(arcDeclareRoot(t), arcExpTool))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(iso, "scripts", "tools", "ab.py"), toolSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	// ★ 主档：★ 一个标准形态的块 L999 ★
	mk := "> ★★★★ **★ L999（★ 测试块 ★）**：★ 测试 ★\n> ★★★★★ **① ★★ 【★ 测试段 ★】★★】★★：★ 测试 ★\n"
	if err := os.WriteFile(filepath.Join(iso, "AGENTS.md"), []byte(mk), 0o644); err != nil {
		t.Fatal(err)
	}
	// ★ 归档档：★ archived 决定有没有 L999 ★
	arcText := ""
	if archived {
		arcText = "> ★★★★ **★ L999（★ 测试块 ★）**：★ 测试 ★\n"
	}
	if err := os.WriteFile(filepath.Join(iso, "AGENTS-archive-20261031.md"), []byte(arcText), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run("add", "-A"); err != nil {
		t.Fatalf("git add 失败：%v", err)
	}
	if _, err := run("commit", "--quiet", "-m", "init"); err != nil {
		t.Fatalf("init 提交失败：%v", err)
	}
	head := strings.TrimSpace(mustGit(t, iso, "rev-parse", "HEAD"))
	// ★ 声明的 base：★ baseIsAncestor ⇒ 用 HEAD（★ 它是 origin/main 的祖先 ★）★
	base := "0000000000000000000000000000000000000000"
	if baseIsAncestor {
		base = head
	}
	ledger := fmt.Sprintf("L999\tlane-A\t2026-12-03T00:00:00\t%s\t★ 测试声明 ★\n", base)
	if err := os.WriteFile(filepath.Join(iso, "scripts", "ursmcheck", "archive_declare_ledger.tsv"),
		[]byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run("add", "-A"); err != nil {
		t.Fatalf("git add 失败：%v", err)
	}
	if _, err := run("commit", "--quiet", "-m", "声明"); err != nil {
		t.Fatalf("提交声明失败：%v", err)
	}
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

// arcExpClaims 调工具的 `remote_claims_for`（★ 判据的真正入口 ★）。
func arcExpClaims(t *testing.T, iso string) []string {
	t.Helper()
	py := `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("ab", sys.argv[1])
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
rows = m.remote_claims_for(sys.argv[2], "L999", "other-lane", "AGENTS-archive-20261031.md")
for r in rows:
    print(r[0])
`
	c := exec.Command("python3", "-c", py,
		filepath.Join(iso, "scripts", "tools", "ab.py"), iso)
	c.Dir = iso
	c.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("调 remote_claims_for 失败：%v（%s）", err, out)
	}
	// ★ ★★ **★ 解析：★ 只取【纯 lane 名】的那些行 ★★ ★★
	//	  ★ ⇒ ★ **因为工具的警告（★ 「第三档的口径是…」／★ SyntaxWarning ★）也走 stdout** ★
	//	  ★ ⇒ ★ ⇒ **按行全收会把警告当结果** ⇒ ★ ⇒ **⇒ 所以只收【不含空格与标点】的行** ★★
	var lanes []string
	for _, ln := range strings.Split(string(out), "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		// ★ lane 名形如 `lane-A` ⇒ ★ 只含字母数字与连字符 ★
		if strings.ContainsAny(t, " \t★：/") {
			continue
		}
		lanes = append(lanes, t)
	}
	return lanes
}

// TestArchiveDeclareExpiryIsAbsolute —— 过期判据是【绝对】的（C1 ＋ C2）。
func TestArchiveDeclareExpiryIsAbsolute(t *testing.T) {
	// ── C1：★ 块已在远端归档档里 ⇒ ★ 声明过期（★ 不再拦 ★）──
	iso1, clean1 := arcExpEnv(t, true, true)
	defer clean1()
	if got := arcExpClaims(t, iso1); len(got) != 0 {
		t.Errorf("★ 该块在远端归档档里已有副本、★ 而声明仍被当成活的 ⇒ ★ **绝对判据没生效**（★拿到 %v ★）", got)
	} else {
		t.Logf("★ C1：★ 块已归档 ⇒ 声明过期 ✔")
	}

	// ── C2：★ 块【还没归档】＋ base 已是祖先 ⇒ ★ 声明【仍活】★ ──
	//   ★ ★★ **★ 而这一条【是本轮实测踩出来的设计错误】★★ ★★：
	//   ★   ★ 第一版把两条判据写成【并集】⇒ ★ ⇒ **实测无效**（★ B 的假过期照样放行 ★）★★
	iso2, clean2 := arcExpEnv(t, false, true)
	defer clean2()
	got2 := arcExpClaims(t, iso2)
	if len(got2) == 0 {
		t.Errorf("★ 该块【还没归档】、★ 而声明被判【过期】⇒ ★ **启发式假过期、★ 绝对判据没压过它** ★")
	} else {
		t.Logf("★ C2：★ 块未归档 ＋ base 是祖先 ⇒ 声明仍活 ✔（★ A 压过了 B 的假过期 ★）")
	}
}

// TestArchiveDeclareExpiryFallback —— 兜底不失效（C3）。
//
// ★ ★★ **★ 为什么【远端归档档取不到】这个场景【必须能造出来】★★ ★★：
//
//	★ 判据 A 依赖远端那份归档档 ⇒ ★ ⇒ 【取不到时】必须退回启发式 B ★
//	  ⇒ ★ ⇒ **否则「判不了」会变成「永久拦住」** ⇒ ★ ⇒ **那是一个新的、更隐蔽的洞** ★★
func TestArchiveDeclareExpiryFallback(t *testing.T) {
	iso, cleanup := arcExpEnv(t, false, true)
	defer cleanup()

	// ★ ★★ **★ 而【怎么让远端归档档【取不到】】★★ ★★：
	//	★ 工具用它自己的路径解析（★ `repo_relative_path` ★）⇒ ★ ⇒
	//	★ ★★ **⇒ 删掉【远端那份】归档档、★ 【origin/main】上就没有它了 ★★** ⇒ ★ ⇒ A 判不了 ★
	//	★ ⇒ ★ 而【本地那份还在】⇒ ★ ⇒ B 仍可算 ★
	run := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", iso}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=exp-gate", "GIT_AUTHOR_EMAIL=[REDACTED:email]",
			"GIT_COMMITTER_NAME=exp-gate", "GIT_COMMITTER_EMAIL=[REDACTED:email]")
		o, err := c.CombinedOutput()
		return string(o), err
	}
	if _, err := run("rm", "-q", "AGENTS-archive-20261031.md"); err != nil {
		t.Fatalf("删本地归档档失败：%v", err)
	}
	if _, err := run("add", "-A"); err != nil {
		t.Fatalf("git add 失败：%v", err)
	}
	if _, err := run("commit", "--quiet", "-m", "删掉归档档"); err != nil {
		t.Fatalf("提交失败：%v", err)
	}
	if _, err := run("update-ref", "refs/remotes/origin/main", "HEAD"); err != nil {
		t.Fatalf("更新 origin/main 失败：%v", err)
	}
	if _, err := run("fetch", "--quiet", "origin", "main"); err != nil {
		t.Fatalf("fetch 失败：%v", err)
	}

	// ★ ⇒ ★ 此时 A 判不了（★ 远端归档档不存在 ★）⇒ ★ ⇒ 退回 B ★
	// ★ ⇒ ★ 而 B：★ base 是祖先 ⇒ ★ ⇒ 声明过期 ⇒ ★ **不因为「判不了」就永久拦住** ★
	got := arcExpClaims(t, iso)
	if len(got) != 0 {
		t.Errorf("★ 远端归档档取不到时、★ 而声明仍被判活 ⇒ ★ **兜底没生效**（★ 拿到 %v ★）", got)
	} else {
		t.Logf("★ C3：★ 远端归档档取不到 ⇒ 退回启发式 ⇒ 声明过期 ✔")
	}
}
