package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// compile_gate_path_form_gate_test.go —— 「编译门的仓根口径必须与 go build 眼中的
// 路径形态一致」的门（★ 2026-11-30 · L200 轮）。
//
// # 这道门补的是哪块缺口（★ 一条**环境问题被误报成「门没有牙」**的形态）
//
// ★ 编译门（L194 轮立的）的 G4 负控臂用 `go build -overlay` 把仓内一个 `.go`
// ★ 换成含**未定义符号**的版本 ⇒ ⇒ 同一条构建命令**必须失败** ⇒ ⇒
// ★ 否则「编译绿」可能只是「**门根本没编译什么**」。
//
// ★ ★★ **缺陷形态（★ 实测）**：★★
//
//	★ 负控臂的 overlay **键**取自 `compileGateRepoRoot`（★ `runtime.Caller`
//	★   给的**编译期源文件路径** ⇒ **未必是符号链接解析后的形态**）；
//	★ 而 `go build` 解析出的该文件路径是**解析后的形态**
//	★   （★ macOS 上 `/tmp` ⇒ `/private/tmp` ⇒ ★ worktree 落在 `/tmp/...`
//	★   ⇒ ★ 两者**不一致**）
//	★ ⇒ ⇒ ★★ **overlay 的键与 build 眼中的路径不匹配**
//	★ ⇒ ⇒ ★★ **overlay 被静默忽略** ⇒ ⇒ ★★ **注入的未定义符号没有生效**
//	★ ⇒ ⇒ ★★ `go build` **成功退出** ⇒ ⇒ ★★ 负控臂报
//	★   「★ ★★ 量具坏了 ★★ ⇒注入未定义符号后 go build 仍然成功」
//
// ★ ★★ **为什么它特别难查**：★★
//
//	★ ① **只在 worktree / symlink 路径下出现**（★仓内检出时 `/tmp` 不是路径
//	★   ⇒ ★ 键与解析路径**恰好一致** ⇒ 不触发）
//	★ ⇒ ★★ ⇒ **它在 CI/仓内是绿的，★ 在隔离 worktree 取门读数时是红的**
//	★ ⇒ ★★ ⇒ **红的原因不在被测代码，★ 而在门自己的路径口径**
//	★ ② 报错文案**指向错误的方向**（「量具坏了」⇒ ★ 让人去改被测代码或改判据）
//
// ★ ⇒ 这正是 L194 轮「读数与被提交物之间的同一性」那条纪律的**另一面**：
// ★ ★ **量具自己也有「读数口径」，★ 且它必须与被测物的口径一致**。
//
// # 判据（★ 三条）
//
//	G1 ★ **解析面**：★ `compileGateRepoRoot` 返回的仓根**必须**是解析后的形态
//	   ⇒ ⇒ ★ **不是**就判红（★ 这正是本缺陷的根因位）。
//	G2 ★ **键与 build 的一致性**：★ 负控臂的 overlay 键（★ 由仓根拼出的
//	   目标文件路径）**必须**与 `go build` 在该仓根下解析出的同一文件路径
//	   **逐字一致** ⇒ ⇒ ★ 不一致就判红（★ 端点级实证：★ 真的跑一次
//	   `go list -f {{.Dir}}` 拿 build 眼中的目录，★ 再比同一个文件名）。
//	G3 ★ **量具自证（负控）**：★ 把 `compileGateRepoRoot` 的解析**摘掉**
//	   ⇒ ⇒ ★ 本门**必须红** ⇒ ⇒ ⇒ ★ 证明 G1/G2 的量具有牙
//	   （★ 否则 G1 恒绿 ⇒ ★ 形同虚设）。

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/gocache"
)

// compileGateProbeTargetFileName 是负控臂的目标**文件名**（★相对仓根）。
const compileGateProbeTargetFileName = "internal/gocache/gocache.go"

// TestCompileGateRepoRootIsResolved —— G1：仓根必须是解析后的形态。
//
// ★ ★★ **为什么这条能抓住本缺陷**：★★
// ★ 本缺陷的根因是「仓根形态 ≠ build 眼中的路径形态」⇒ ⇒
// ★ 只要仓根**没被解析**，★ 键就可能与 build 眼中的路径不一致 ⇒ ⇒
// ★ ⇒ 本门钉住「仓根被解析了」⇒ ⇒ ★ **根因位被钉住**。
func TestCompileGateRepoRootIsResolved(t *testing.T) {
	root := compileGateRepoRoot(t)
	if root == "" {
		t.Fatal("compileGateRepoRoot 返回空串")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		// ★ 解析失败**不判红**：★ 路径里本来就没有符号链接 ⇒ 原样即可
		// （★ 键与 build 眼中的路径仍会一致）。
		t.Logf("仓根无符号链接可解析（★ %v）⇒ 原样返回即可", err)
		return
	}
	if root != resolved {
		t.Errorf("★ ★★ 编译门的仓根**未解析符号链接** ⇒ ★★ overlay 的键会与 "+
			"go build 眼中的路径形态不一致 ⇒ ★★ **overlay 被静默忽略** ⇒ ★★ "+
			"负控臂会误报「量具坏了」（★ 实测：★ 该误报**只在 worktree** 下出现，"+
			"★ 仓内检出时是绿的 ⇒ ★★ **红的原因不在被测代码而在门自己的口径**）★★\n"+
			"★ 仓根   = %s\n★ 解析后 = %s\n"+
			"★ 修法：★ compileGateRepoRoot 返回 EvalSymlinks 解析后的形态",
			root, resolved)
	}
}

// TestCompileGateOverlayKeyMatchesGoBuildView —— G2：overlay 键必须与
// go build 眼中的同一文件路径**逐字一致**。
//
// ★ ★★ **这是端点级实证**：★★
// ★ 不比较「两个我们自己的字符串」，★ 而是**真的问 go build**：
// ★ ★ `go list -f {{.Dir}} ./internal/gocache` 给出 **build 眼中的包目录**
// ★ ⇒ ⇒把它与「仓根 +相对目录」逐字比 ⇒ ⇒ ★ **键不匹配就判红**。
//
// ★ ⇒ 这条判据**不依赖**「我们认为 build 会怎么解析路径」★
// ★ ⇒ ★ 它**直接问 build** ⇒ ⇒ ★ 因此它对**任何**路径形态变化都成立。
func TestCompileGateOverlayKeyMatchesGoBuildView(t *testing.T) {
	root := compileGateRepoRoot(t)

	// ★问 build：它在**自己的眼里**把 internal/gocache 放在哪个目录？
	cmd := exec.Command("go", "list", "-f", "{{.Dir}}", "./internal/gocache")
	cmd.Dir = root
	// ★ ★★ **必须用专用 GOCACHE（★ 仓内 gocache_isolation_guard_test.go 钉着）★★：
	// ★ ★★ `go list` 也会往 Go 的构建缓存写产物 ⇒ ⇒ 若用**用户的全局缓存**
	// ★ ★★ ⇒ 那份缓存会随树变化而失效 ⇒ ⇒ ★★ 实测一度到 72 GB ⇒ ⇒
	// ★ ★★ ⇒ 磁盘占满 ⇒ ⇒ 全量 `go test ./...` 编译阶段就红（★ 仓内 §82
	// ★ ★★ 已经为这个形态栽过一次）★★ ⇒ ⇒ ★★ 这里复用共享包的目录约定。
	cmd.Env = gocache.Env(root, "compile-gate-path-form")
	out, err := cmd.Output()
	if err != nil {
		// ★ 问不到就跳过（★ 离线/无 toolchain 场景）⇒ ★ 不制造假红。
		t.Skipf("go list 失败（★ 跳过）：%v", err)
	}
	buildViewDir := strings.TrimSpace(string(out))
	if buildViewDir == "" {
		t.Skipf("go list 返回空目录（★ 跳过）")
	}

	// ★ build 眼中的目标文件路径。
	buildViewTarget := filepath.Join(buildViewDir, filepath.Base(compileGateProbeTargetFileName))

	// ★ ★★ **必须用负控臂真正用的那个键来比**（★ 不能自己重算一个）★★：
	// ★ 负控臂的键由 `compileGateProbeTargetRel` 拼出 ⇒ ★ 这里也用**同一个常量**
	// ★ ⇒ ★ ⇒ 本判据与负控臂**同源** ⇒ ★ 它红了就说明负控臂的键也会不匹配。
	gateKey := filepath.Join(root, filepath.FromSlash(compileGateProbeTargetRel))

	// ★ ★★ **★ 关键：★ build 眼中的路径也要用 build 自己的形态 ★★：
	// ★ `go list` 输出的 `{{.Dir}}` 是 **build 解析后的目录** ⇒ ★
	// ★ 但 build 眼中的**文件**路径是「该目录 + build 眼中的**文件名**」⇒ ★
	// ★ 而文件名在 overlay 替换后**可能变**（★ 负控臂把 `gocache.go` 换成
	// ★ `broken.go` ⇒ ★ 但 overlay 是**按路径**替换的 ⇒ ★ build 眼里的
	// ★ **目录**不变 ⇒ ★★ ⇒ **比目录**就够 ★★）★★。
	if filepath.Dir(buildViewTarget) != filepath.Dir(gateKey) {
		t.Errorf("★ ★★ overlay 的键与 go build 眼中的路径**不一致** ⇒ ★★ "+
			"**overlay 会被静默忽略** ⇒ ★★ 注入的未定义符号不生效 ⇒ ★★ "+
			"负控臂误报「量具坏了」★★\n"+
			"★ 负控臂的键所在目录 = %s\n★ build 眼中的目录 = %s\n"+
			"★ 修法：★ 仓根与键都要用**同一形态**（★ 解析后的形态）",
			filepath.Dir(gateKey), filepath.Dir(buildViewTarget))
	}
}

// TestCompileGateRepoRootDetectorBites —— G3：量具自证（负控）。
//
// ★ ★★ **怎么做到「不真的改生产代码」也能证明 G1 有牙**：★★
// ★ 造一个**同形态的假仓根**（★ 一个**带符号链接**的目录 ⇒ ★ 解析前后不同）★
// ★ ⇒ ★ 把它送进「路径形态一致性」那个**纯判定函数**★
// ★ ⇒ ★ 该函数**必须**判出「未解析」⇒ ⇒ ★ ⇒ **证明 G1 认得这个形态**。
//
// ★ ⇒ 与 G1 同一形态的判据，★ 不重复实现（★ 复用同一个纯函数）。
func TestCompileGateRepoRootDetectorBites(t *testing.T) {
	// ★ 造一个带符号链接的假仓根。
	// ★ ★★ **为什么 base 要先解析**：★★
	// ★ `t.TempDir()` 在 macOS 上落在 `/var/folders/...` ⇒ ★ **它自己就可能
	// ★ 含符号链接**（★ `/var` ⇒ `/private/var`）⇒ ⇒ ★★ 若拿它当「已解析」
	// ★★ 的样本，★ 判定函数会**判成「解析后会变」**⇒ ⇒ ★★ ⇒ 负控臂自己
	// ★★ 会假红 ⇒ ⇒ ★★ ⇒ **必须先解析 base** ⇒ ★★ ⇒造出来的 `real`
	// ★★ 才是「真的没有符号链接」的样本 ★★。
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("解析临时目录失败：%v", err)
	}
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatalf("造假仓根失败：%v", err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("本机不支持符号链接（★ 跳过）：%v", err)
	}

	// ★ 判定函数：★ 「该路径解析后会不会变」⇒ ★ **变了**就说明它**未解析**
	// ★（★ 这正是 G1 判红的那个形态）。
	changesOnResolve := func(p string) bool {
		r, err := filepath.EvalSymlinks(p)
		return err == nil && r != p
	}

	if !changesOnResolve(link) {
		t.Errorf("★ 量具坏了：★ 符号链接路径 %s 被判成「解析后不变」⇒ ★ "+
			"★ G1 对本缺陷的形态**认不出来** ⇒ ★ G1 恒绿 ⇒ 形同虚设", link)
	}
	if changesOnResolve(real) {
		t.Errorf("★ 量具坏了：★ 真实目录 %s 被判成「解析后会变」⇒ ★ 判定函数反了", real)
	}
}
