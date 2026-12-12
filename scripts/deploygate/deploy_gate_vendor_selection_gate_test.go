package deploygate_test

// deploy_gate_vendor_selection_gate_test.go —— 门：部署闸门的选包判据**不得**
// 把 vendor/ 下的包选进被测面。
//
// # 这道门守什么（2026-12-13 三日修订审计轮实测）
//
// 选包判据按「改动的 .go 文件所在目录（含 _test.go 才选）」选包 ⇒ 依赖一旦
// 升降级（go mod vendor 重写 vendor/）⇒ vendor 下几十个带 _test.go 的第三方包
// 全部被选中。后果有二：
//
//	① 平台约束：vendor/golang.org/x/sys/windows 在 macOS / Linux 上必然
//	   `FAIL ... [setup failed]` ⇒ 当前树红、基线树同红 ⇒ 既不是「新红」、
//	   又没人在豁免表里认领 ⇒ 闸门 die ⇒ **按真实 BASE_REF 部署被拒**；
//	② 被测面失真：第三方包的测试不是本仓的交付面，跑它们只拖长闸门。
//
// 依赖能否编译由 docker build（go build）把守，不归这道闸门。
//
// # 判据（两条）
//
// ① 【行为】真 git 仓库里：改动同时碰 admin/ 与 vendor/ ⇒ 选包必须选出
//    ./admin、**不得**选出 ./vendor/…。
// ② 【变异自证】把 skip 那一行摘掉 ⇒ 同一场景必须选出 ./vendor/… ⇒ 证明①
//    不是恒绿。

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gateVendorSkipLine —— 选包函数里跳过 vendor 的那一行（变异自证要精确命中）。
const gateVendorSkipLine = `[[ "$dir" == vendor || "$dir" == vendor/* ]] && continue`

// vendorGateRepo —— 造一个真 git 仓库：commit1（基线）建 admin 与 vendor 两个
// 带 _test.go 的包；commit2 同时改两边的一个 .go 文件。
func vendorGateRepo(t *testing.T) (dir string, baseCommit string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=gate", "GIT_AUTHOR_EMAIL=gate@example.com",
			"GIT_COMMITTER_NAME=gate", "GIT_COMMITTER_EMAIL=gate@example.com",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s 失败: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("建目录 %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("写 %s: %v", rel, err)
		}
	}

	git("init", "-q")
	git("config", "user.name", "gate")
	git("config", "user.email", "gate@example.com")

	write("admin/x.go", "package admin\n")
	write("admin/x_test.go", "package admin\n")
	write("vendor/example.com/x/y.go", "package x\n")
	write("vendor/example.com/x/y_test.go", "package x\n")
	git("add", "-A")
	git("commit", "-qm", "c1")
	baseCommit = git("rev-parse", "HEAD")

	write("admin/x.go", "package admin\n\n// touched by c2\n")
	write("vendor/example.com/x/y.go", "package x\n\n// touched by c2\n")
	git("add", "-A")
	git("commit", "-qm", "c2")
	return dir, baseCommit
}

// TestDeployGateSkipsVendoredPackages —— 判据①【行为】。
func TestDeployGateSkipsVendoredPackages(t *testing.T) {
	dir, base := vendorGateRepo(t)
	out, code := runGateSelector(t, dir, gateSelectorBundle(t), base)
	if code != 0 {
		t.Fatalf("选包判据退出码 %d（期望 0）\n%s", code, out)
	}
	if !hasLine(out, "./admin") {
		t.Errorf("选包判据没有选出 ./admin（本仓的包必须照常选）\n实际输出：\n%s", out)
	}
	if hasLine(out, "./vendor/example.com/x") {
		t.Errorf("选包判据选出了 vendor 包（第三方只读副本不属本仓测试面 ⇒ 且在部署机上必然 setup failed）\n实际输出：\n%s", out)
	}
}

// TestDeployGateVendorSkipHasTeeth —— 判据②【变异自证】。
func TestDeployGateVendorSkipHasTeeth(t *testing.T) {
	dir, base := vendorGateRepo(t)
	bundle := gateSelectorBundle(t)
	if !strings.Contains(bundle, gateVendorSkipLine) {
		t.Fatalf("闸门脚本里找不到跳过 vendor 的那一行（形态变了？请同步更新本测试）：%q", gateVendorSkipLine)
	}
	broken := strings.Replace(bundle, gateVendorSkipLine, ":", 1)
	if broken == bundle {
		t.Fatal("变异臂没改到任何东西 ⇒ 本门会恒绿")
	}
	got, code := runGateSelector(t, dir, broken, base)
	if code != 0 {
		t.Fatalf("变异臂退出码 %d（期望 0）\n%s", code, got)
	}
	if !hasLine(got, "./vendor/example.com/x") {
		t.Errorf("变异臂（摘掉 skip）仍选不出 vendor 包 ⇒ 判据①的 PASS 是假的 ⇒ 本门自证不成立\n实际输出：\n%s", got)
	}
}
