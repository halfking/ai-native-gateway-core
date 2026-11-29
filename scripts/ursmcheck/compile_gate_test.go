package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// compile_gate_test.go —— ★★ 「编译门」（★ 2026-11-30 · L189 轮立项）
//
// # 这道门补的是哪块缺口（★ 两处实测撞出来的**同一个形态**）
//
//	① **L185 轮**：★ `go vet ./domains/streaming/` 在**测试文件**里报出 4 条
//	   `unknown field` ⇒ ⇒★ 那批错误**任何「只编译非测试代码」的口径都看不见**
//	   （★ `go build` **不编译 `_test.go`**）⇒ ⇒ ⇒ 只做 build 门＝漏掉一半。
//	② **L187 轮**：★ 提交 `414b0a5052` 的**提交树本身编译红**
//	   （★ 7 条 `h.billingLoader undefined`），而那笔提交的**提交信息**白纸黑字写着
//	   「门读数：build/vet EXIT=0；全量 ursmcheck ok 581.5s」
//	   ⇒ ⇒ **门读数与被提交物之间隔了一次 rebase**
//	   ⇒ ⇒ ★★ 「门全绿」与「树能编译」当时**没有任何关系**。
//
// ★★ **本门钉住的就是这两条的公共前提**：★ **凡是被门读数覆盖的那棵树，必须能编译。**
//
// # 为什么不是「把 `go build` 抄进 Makefile 就算完」（★ 载体现状实测）
//
//	★ 本仓远端是 **codeup** ⇒ ★ **唯一在跑的载体**是 `.workflow/main-verify.yml`
//	  （★ `.github/workflows/` 在本仓**不在执行路径上** ⇒ 那是「自证型门第四形态」
//	  ★ 的经典形态：★ 文件在、门绿、CI 根本不跑它）。
//	★ 而那个载体里**已经有** `go build ./...` 这一步（★ 第 53 行）★ ⇒ ★★ **那它
//	  ★★ 为什么没挡住 L187 那笔？** ★ ⇒ **因为它不在「门读数」里**：
//	  ★ ⇒ **提交信息引用的那组读数**（★ 「全量 ursmcheck ok …」）**仍然可以来自一棵红的树**。
//	★ ⇒ ⇒ 所以本门放在**门套件里**（★ `scripts/ursmcheck` ⇒ `GUARD_PACKAGES_SLOW`
//	  ⇒ `make guards-ursmcheck` ⇒ `verify.sh` 的 `go test ./...` 腿）⇒ ⇒
//	  ★ **凡是引用「门读数」的地方，这道编译面就自动在读数里**。
//
// ★★ **诚实边界（★ 别把本门当「CI 已强制」的证据）**：★
//	★ ① 本门在**门套件**里 ⇒ 它在**本地/官方门**（★ `make guards` / `verify.sh`）上跑；
//	  ★ 而 codeup 载体的快门只跑 `make guards-fast`（★ **慢门不进快门**）★ ⇒
//	  ★ ⇒ **本门在 codeup 流水线上仍然不在执行路径上**（★ 载体那一步 `go build ./...`
//	  ★ 才是载体面的编译检查）⇒ ⇒ **本门补的是「门读数」这个面，不是「流水线」那个面**。
//	★ ② **构建标签矩阵不在本门视野内**（★ `//go:build integration` 那些文件由
//	  ★ `scripts/check-build-tags.sh` 负责，★ 官方门 `verify.sh` 显式跑它）。
//	★ ③ 本门**只读树**（★ 不写任何仓内文件；★ 编译产物落在专用缓存目录里）。
//
// # 四条判据
//
//	G1 ★ **搜索面自检**：★ `go list ./...` 必须成功、包数 ≥ 下限、且必须含关键包
//	   ⇒ ⇒ 否则「编译绿」可能只是「**什么都没编译**」（★ 「0 命中有两种读法」：
//	   ★ 扫到了没发现 vs 根本没扫到）。
//	G2 ★ **编译面（非测试代码）**：★ `go build ./...` 必须退出 0。
//	G3 ★ **编译面（测试代码）**：★ `go vet ./...` 必须退出 0
//	   ⇒ ⇒ ★ `go build` **不编译 `_test.go`** ⇒ ⇒ ★★ 只做 G2 会漏掉 L185 轮那 4 条。
//	   ⇒ ⇒ ★★ **诚实边界**：★ vet 也会报**分析类**发现（★ 非编译错）⇒ ⇒ 那类红**也是真红**
//	   ★★ （★ 官方门 `verify.sh` 第 450 行早已把 `go vet ./...` 列为必过腿）⇒ ⇒ 不新增假红面。
//	G4 ★ **量具自证（负控）**：★ 用 `go build -overlay` 把仓内一个真实 `.go` 文件
//	   **替换**成含「未定义符号」的版本 ⇒ ⇒ 同一条构建命令**必须失败**且报出该符号
//	   ⇒ ⇒ ⇒ 证明 G2 的量具**有牙**（★ 否则「绿」只是「没编译」）。
//	G5 ★ **产物不入仓**：★ 构建前后**仓根**不得多出【可执行文件】
//	   ⇒ ⇒ ★ 与仓内既有那道 `tracked_binary_artifact_gate_test.go`（★ 管「**被跟踪的**」
//	   ★ 产物）合起来闭环（★ 「未跟踪的」＋「被跟踪的」＝「全部」）。
//	   ⇒ ⇒ ★★ **本条判据第一版写错过**：★ 它比的是「整棵树的 `git status` 差异」⇒ ⇒
//	   ★★ 那量的是「树有没有被别人动过」⇒ ⇒ ★★ 本轮全量复跑里**一次与构建无关的
//	   ★★ `git add`** 就把它顶红了 ⇒ ⇒ ★★ 假红比没门更坏 ⇒ ⇒ ★★ 改判据（★ 详见
//	   ★★ `compileGateRootExecutables` 的注释）。
//
// # 代价与隔离
//
//	★ 构建腿很重（★ 实测：本机 `go build ./...` 墙钟 **6m03s**、★ CPU 仅 1m50s
//	  ★ ⇒ ★ 慢在**等待**（★ 当日本机 load 195）⇒ ⇒ CI 4 核 Linux 另测）★ ⇒
//	★ ⇒ ★ 子进程**必须走专用构建缓存**（★ `internal/gocache` ⇒ `.build-local/.gocache-compile-gate`）
//	  ★ ⇒ ★ 否则会往**用户的全局缓存**里塞 GB 级产物（★ 背景见 `internal/gocache` 包注释）。
//	★ ⇒ ★ 子进程**必须带超时 + 管道兜底**（★ `cmd.WaitDelay`）★ ⇒
//	  ★ ⇒ 否则 ctx 到期时 `cmd.Wait()` 会一直等管道写端关闭（★ 仓内 `census_cmd_timeout_unix_test.go`
//	  ★ 记的就是这个坑：★ **只加 ctx 超时是不够的**）。
//	★ ⇒ ★ **本门两腿很重 ⇒ ★ 裸跑 `go test ./scripts/ursmcheck/`（★ 默认单包 10m 超时）
//	  ★ **会腰斩**（★ 这是本包既有的性质，★ `Makefile` 注释里早已写明）⇒ ⇒
//	  ★ ⇒ ★ 官方腿一律带 `-timeout=3600s`（★ `make guards-ursmcheck` / ★ `verify.sh`）★ ⇒
//	  ★ ⇒ ★ **两腿并行**（★ `t.Parallel()`）★ ⇒ ★ 墙钟取较大者而不是之和。

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/gocache"
)

const (
	// compileGateCachePurpose 是本门专用构建缓存的用途名
	// （★ 落在 `<仓根>/.build-local/.gocache-compile-gate`，★ 该层已在 `.gitignore`）。
	compileGateCachePurpose = "compile-gate"

	// compileGateBuildTimeout 是「编译」腿（★ `go build ./...`）的墙钟上限。
	//
	// ★ ★★ **为什么给到 30 分钟**：★ 实测本机（★ load 195 的重载机器）`go build ./...`
	// ★ 墙钟 6m03s（★ CPU 仅 1m50s ⇒ ★ 慢在**等待**）⇒ ⇒ ★ CI 4 核 Linux 另测
	// ★ ⇒ ⇒ ★★ 上限按**最坏情形**给（★ 仓内纪律：★ **预算按「在门里跑」的读数定**，
	// ★★ 不按隔离跑定）★★ ⇒ ★★ 宁可用满预算，★ 也**不要**让 `testing` 的
	// ★★ 超时 panic 把腰斩伪装成「判据红」（★ 仓内 `Makefile` 里那条「腰斩比红更糟」）。
	compileGateBuildTimeout = 30 * time.Minute

	// compileGateVetTimeout 是「类型检查（含测试文件）」腿（★ `go vet ./...`）的墙钟上限。
	//
	// ★ ★★ **为什么比编译腿更宽**：★ `go vet` 要**类型检查全树**（★ 含 `_test.go`）
	// ★★ 并跑一遍分析器 ⇒ ⇒ ★ 它比 `go build` 慢一档 ⇒ ⇒ ★★ 上限必须单独给。
	compileGateVetTimeout = 45 * time.Minute

	// compileGateMinPackages 是「搜索面没塌」的下限（★ 实测 518 ⇒ 取 300 留余量）。
	//
	// ★ ★★ **为什么要有下限**：★ 「`go list` 成功」**不等于**「列出了整棵树」⇒ ⇒
	// ★★ 万一某次 `go list` 只吐几个包（★ 如环境异常）⇒ ⇒ 「编译绿」就是**空绿**。
	compileGateMinPackages = 300

	// compileGateProbeSymbol 是负控（G4）注入的未定义符号名。
	compileGateProbeSymbol = "compileGateProbeUndefinedSymbol"

	// compileGateProbeTargetRel 是负控（G4）替换的目标文件（★ 相对仓根）。
	//
	// ★ ★★ **为什么选它**：★ `internal/gocache` 是个**叶子包**（★ 依赖它的生产包极少）
	// ★ ⇒ ⇒ 负控那次重编**代价小**；★ ★★ 而且它**一定在 `go build ./...` 的编译面里**
	// ★ ⇒ ⇒ 负控红得**必然**来自本门注入的那个符号。
	compileGateProbeTargetRel = "internal/gocache/gocache.go"
)

// compileGateRepoRoot 定位仓根（本文件在 scripts/ursmcheck/ 下 ⇒ 往上两级）。
func compileGateRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 失败 ⇒ 无法定位仓根")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// compileGateGo 在 root 下跑一条 go 子进程（★ 专用缓存隔离 + 超时 + 管道兜底）。
//
// ★ ★★ **为什么必须走 `internal/gocache`**：★ 子进程会往 Go 的构建缓存写产物，
// ★★ 而那个缓存默认是**用户那个全局的**（★ 实测能把本机磁盘撑爆 ⇒ ★ 红的原因
// ★★ 不指向真正的原因）⇒ ⇒ 本门**必须**隔离。
//
// ★ ★★ **为什么必须给 `WaitDelay`**：★ ctx 到期时 `exec` **只 kill 直接子进程**
// ★★ ⇒ ⇒ 若它继承了 stdout 管道 ⇒ ⇒ `cmd.Wait()` 会一直等「管道写端关闭」
// ★★ ⇒ ⇒ **只加 ctx 超时是不够的**（★ 仓内 `census_cmd_timeout_unix_test.go` 的实测）。
func compileGateGo(root string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = gocache.Env(root, compileGateCachePurpose)
	// ★ 2026-11-30 12h 审计轮 F3：按**仓内钉死的 macOS 口径**执行。
	//   仓内硬约定（verify.sh 顶部 + tests/verify_cgo_convention_test.sh 钉住
	//   「export 必须在前 60 行内」）：Darwin 上一切 go 验证钉 cgo=0 —— 因为
	//   本机 `go build ./...` 曾因 tapi/clang 链接步 RC=1。⇒ 本门不钉 ⇒ 红的
	//   可能来自**宿主工具链**而不是被测代码 ⇒ 违反本门自己写的「红的原因要
	//   指向真正的原因」。
	//   ★ 只在 Darwin 上钉（Linux/CI 不碰 ⇒ 全局钉 0 会让 6 个 lite/sqlite
	//   包整片红，见 verify_cgo_convention_test.sh 的说明）。
	if runtime.GOOS == "darwin" {
		cmd.Env = append(cmd.Env, "CGO_ENABLED=0")
	}
	cmd.WaitDelay = 30 * time.Second

	// ★ 2026-11-30 12h 审计轮 F4：**进程组**收口。
	//   ctx 到期时 exec 只 kill **直接子进程**（go），而 go 自己派生的
	//   compiler/linker/clang **孙进程**可以留孤儿 ⇒ 孤儿进程继续吃 CPU/内存。
	//   仓内已有**实测证明必要的现成范式**（scripts/ursmcheck/
	//   census_cmd_timeout_unix_test.go：「两道保险缺一不可」，实测「挂了
	//   120s ctx 超时之后，测试二进制**仍然活着**」）⇒ 直接复用，不新造。
	censusPrepareCmd(cmd)
	cmd.Cancel = func() error { return censusKillGroup(cmd) }

	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("★ `go %v` 超时（★ 上限 %v）", strings.Join(args, " "), timeout)
	}
	return string(out), err
}

// compileGateRootExecutables 返回**仓根目录**下【可执行普通文件】的名字集合（★ 已排序）。
//
// ★ ★★ **为什么只量「仓根的可执行文件」**：★ `go build` 的产物**只落在当前工作目录**
// ★★ ⇒ ⇒ 而仓内既有那道 `tracked_binary_artifact_gate_test.go` 管的是「**被跟踪的**产物」
// ★★ ⇒ ⇒ ★★ 本门补的是另一半：「**未被跟踪的**产物」⇒ ⇒ ★★ 两者合起来才闭环。
//
// ★ ★★ **为什么不量「整棵树的 `git status` 差异」**（★ ★★ 本门第一版就是这么写的，
// ★★ ★★ **并且在本轮的全量复跑里被自己顶红了** ⇒ ⇒ ★★ 必须如实登记）：★
//
//	★ 第一版 G5 比的是「构建前后 `git status --porcelain` 的行集合差」⇒ ⇒ ★
//	★ **那一版量错东西了**：★ 它量的其实是「**树有没有被别人动过**」，★ 而不是
//	★ 「**构建有没有留下产物**」⇒ ⇒ ★★ 而本仓是**多车道共享树**（★ 并行会话、
//	★ 人手、★ 本机其它脚本都会动这棵树）⇒ ⇒ ★★ 于是一次**与构建无关**的
//	★ `git add`（★ 把两条 `??` 变成 `A` / `M`）★ ★★ 就把门顶红了（★ 本轮实测：
//	★ 全量复跑里 `TestCompileGateBuildAllPackages` 就是这样红的）★ ⇒ ⇒ ★★
//	★ ★★ **假红比没有门更坏**（★ 仓内纪律：★ 「天天红的门没人信」）★ ⇒ ⇒ ★★
//	★ ⇒ ⇒ ★★ 改判据：★ **只量「仓根多出可执行文件」**★ ⇒ ⇒ ★★ 这才是
//	★ ★★ 「构建产物」这个**风险本身**，★ 且**不受并发改动干扰**（★ 暂存不改文件、
//	★ ★★ 改文件也不会造出可执行文件）。
func compileGateRootExecutables(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("读仓根目录失败：%v", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.Mode().Perm()&0o111 != 0 {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// compileGateNewExecutables 返回「构建后相对构建前**多出**的仓根可执行文件」。
//
// ★ ★★ **为什么比集合而不是比条数**：★ ★ 只比条数 ⇒ ⇒ 「删掉一个、同时多出一个」
// ★★ 会被判成「没变」⇒ ⇒ ★★ **正是那种「产物进来了却看不出来」的情形** ⇒ ⇒
// ★★ ⇒ ★ 逐项取差集，★ 只认「多出来的」。
func compileGateNewExecutables(before, after []string) []string {
	inBefore := make(map[string]bool, len(before))
	for _, l := range before {
		inBefore[l] = true
	}
	var added []string
	for _, l := range after {
		if !inBefore[l] {
			added = append(added, l)
		}
	}
	return added
}

// TestCompileGateSearchSurfaceCoversTree —— G1：★ 搜索面自检。
//
// ★ ★★ **为什么这条必须排在最前面**：★ ★「编译绿」只有在**确实编译了整棵树**时
// ★★ 才成立 ⇒ ⇒ ⇒ 「扫到了没发现」与「根本没扫到」必须分开表达。
func TestCompileGateSearchSurfaceCoversTree(t *testing.T) {
	root := compileGateRepoRoot(t)

	out, err := compileGateGo(root, compileGateBuildTimeout, "list", "./...")
	if err != nil {
		t.Fatalf("★ `go list ./...` 失败 ⇒ ⇒ 搜索面不可读（★ 本门是瞎的）⇒ ⇒ 别据此下「树能编译」的结论：\n%v\n%s", err, out)
	}

	pkgs := strings.Fields(out)
	if len(pkgs) < compileGateMinPackages {
		t.Fatalf("★ `go list ./...` 只列出 **%d** 个包（★ 下限 %d）⇒ ⇒ 搜索面塌了 ⇒ ⇒ 本门这次的绿**不能**当「树能编译」的证据",
			len(pkgs), compileGateMinPackages)
	}

	present := make(map[string]bool, len(pkgs))
	for _, p := range pkgs {
		present[p] = true
	}
	for _, must := range []string{
		"github.com/kaixuan/llm-gateway-go/cmd/gateway",
		"github.com/kaixuan/llm-gateway-go/admin",
		"github.com/kaixuan/llm-gateway-go/domains/streaming",
		"github.com/kaixuan/llm-gateway-go/scripts/ursmcheck",
	} {
		if !present[must] {
			t.Fatalf("★ `go list ./...` 里**没有**关键包 `%s`（★ 实测 %d 个包）⇒ ⇒ 搜索面不完整 ⇒ ⇒ 本门这次的绿**不能**当「树能编译」的证据",
				must, len(pkgs))
		}
	}
	t.Logf("★ 搜索面自检通过：%d 个包（★ 下限 %d）", len(pkgs), compileGateMinPackages)
}

// TestCompileGateBuildAllPackages —— G2 + G5：★ 编译面（非测试代码）＋ 产物不入仓。
//
// ★ ★★ **为什么要 `t.Parallel()`**：★ ★ 本门有两腿重活（★ 编译腿 + 类型检查腿）
// ★★ ⇒ ⇒ ★ 串行跑 ⇒ ★ **墙钟是两条腿之和** ⇒ ⇒ ★★ 而仓内这条慢门所在的包
// ★★ （★ `scripts/ursmcheck`）**单包预算是 3600s**（★ `Makefile` 的
// ★★ `GUARD_PACKAGES_SLOW` 腿 / ★ `verify.sh` 的 `go test ./...` 腿）★ ⇒ ⇒
// ★★ ⇒ ★ 两腿并行 ⇒ ★ **墙钟取两条腿的较大者** ⇒ ⇒ ★★ 省下的时间留给包里其它门。
func TestCompileGateBuildAllPackages(t *testing.T) {
	t.Parallel()

	root := compileGateRepoRoot(t)

	before := compileGateRootExecutables(t, root)

	out, err := compileGateGo(root, compileGateBuildTimeout, "build", "./...")
	if err != nil {
		t.Fatalf("★ ★★ `go build ./...` 失败 ⇒ ★★ 【这棵树编译红】★★ ⇒ 提交前必须修掉（★ 别拿别处的读数当这棵树的读数）：\n%s", out)
	}

	after := compileGateRootExecutables(t, root)
	if added := compileGateNewExecutables(before, after); len(added) > 0 {
		// ★ 2026-11-30 12h 审计轮 F2：**中性归因**。
		//   旧文案把「仓根多出可执行文件」直接归因给「构建」⇒ ★ 但本仓是
		//   **多车道共享树** ⇒ 并行车道的 `go build -o ./x ./cmd/...` 也会
		//   在仓根造出可执行文件 ⇒ ⇒ 旧文案会把**别人的**产物算到本门头上
		//   ⇒ ⇒ 假红 + 误归因（★ 仓内纪律：★ 红的归因要指向真正的原因）。
		//   新文案：说明「多出了什么」＋「可能来自并发车道」＋ 给出定位命令。
		t.Fatalf("★ ★★ 构建窗口内仓根**多出**了 %d 个可执行产物 ★★ ⇒ ⇒ 树被污染：\n%s\n"+
			"★ 注意：★ 本仓是多车道共享树 ⇒ ⇒ 这些产物**可能来自并发车道**的 "+
			"`go build -o ./x ./cmd/...`（★ 本门的 `go build ./...` 本身**不会**产出文件）★ "+
			"⇒ ⇒ 请先用 `ls -la <file>` 的 mtime 判断归属，★ 别直接归因给构建：",
			len(added), strings.Join(added, "\n"))
	}
	t.Logf("★ 编译面通过：`go build ./...` 退出 0；★ 仓根**无新增**可执行产物（★ 构建前 %d 个）", len(before))
}

// TestCompileGateExecutableDetectorHasTeeth —— G5 的**量具自证**。
//
// ★ ★★ **为什么需要这一条**（12h 审计轮 F1）：★ `go build ./...` 是**多条包**
// ★★ 构建 ⇒ ★★ `go help build` 明写「discards the resulting object」⇒ ⇒
// ★★ **这条命令本身不可能在仓根留下产物** ⇒ ⇒ G5 对**本命令**恒绿 ⇒ ⇒
// ★★ 「G5 是恒绿门」这件事必须**如实可知**，而不是让人以为它覆盖了产物面。
//
// ★ 本条给出**诚实的边界**：★ G5 的**探测器**（前后取差集）有牙 —— 它能
// ★ 抓到真实新增的可执行文件（下面用真造一个来证明）★ ⇒ ★ 只是**被测命令**
// ★ 造不出产物 ⇒ ★ G5 的真实价值是「**挡住将来把构建改成会落产物的形态**」
// ★（★ 如 `go build -o ./gateway ./cmd/gateway`）★ ⇒ ★ 而不是「证明了本次
// ★ 构建没落产物」。
func TestCompileGateExecutableDetectorHasTeeth(t *testing.T) {
	root := compileGateRepoRoot(t)

	before := compileGateRootExecutables(t, root)

	// 真造一个可执行文件在仓根（★ 造完即删 ⇒ 不污染树）。
	probe := filepath.Join(root, ".compile_gate_probe_executable")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("造探测器夹具失败：%v", err)
	}
	defer os.Remove(probe)

	after := compileGateRootExecutables(t, root)
	added := compileGateNewExecutables(before, after)
	if len(added) != 1 || added[0] != ".compile_gate_probe_executable" {
		t.Fatalf("★ G5 的探测器**没有牙**：★ 仓根多出一个可执行文件时它应当报出 1 条，★ 实得 %v",
			added)
	}
	t.Logf("★ G5 探测器自证通过：★ 真造的可执行文件被检出（★ %v）", added)
}

// TestCompileGateTypeChecksTestFiles —— G3：★ 编译面（**测试文件**）。
//
// ★ ★★ **为什么必须单列这一条**：★ `go build` **不编译 `_test.go`** ⇒ ⇒
// ★★ L185 轮那 4 条 `unknown field`（★ 测试文件里的编译错）★ **任何 build 口径都看不见**
// ★★ ⇒ ⇒ ★★ `go vet` 会类型检查测试文件 ⇒ ⇒ 它是这一面的尺。
func TestCompileGateTypeChecksTestFiles(t *testing.T) {
	// ★ 与编译腿**并行**（★ 见 `TestCompileGateBuildAllPackages` 的说明）。
	t.Parallel()

	root := compileGateRepoRoot(t)

	out, err := compileGateGo(root, compileGateVetTimeout, "vet", "./...")
	if err != nil {
		t.Fatalf("★ ★★ `go vet ./...` 失败 ⇒ ★★ 【编译面（测试文件）】或【vet 分析面】有红 ★★ ⇒ 提交前必须修掉（★ 官方门 `verify.sh` 第 450 行是同一条腿）：\n%s", out)
	}
	t.Logf("★ 编译面（测试文件）通过：`go vet ./...` 退出 0")
}

// TestCompileGateDetectsInjectedUndefinedSymbol —— G4：★ 量具自证（负控）。
//
// ★ ★★ **为什么这道负控是本门的关键**：★ 「编译绿」有两种可能：
// ★★ ① 树真的能编译；★★ ② **门根本没编译什么** ⇒ ⇒ ⇒ 只有「**注入一个已知的坏**」
// ★★ 才能把这两者分开 ⇒ ⇒ ★ 这就是「量具有牙」的自证。
//
// ★ ★★ **为什么用 `go build -overlay` 而不是改文件**：★ overlay **不改磁盘上的树**
// ★★ ⇒ ⇒ ★ 负控臂**零副作用**（★ 不会把坏文件留在仓里等下一个人收拾）。
func TestCompileGateDetectsInjectedUndefinedSymbol(t *testing.T) {
	root := compileGateRepoRoot(t)

	target := filepath.Join(root, filepath.FromSlash(compileGateProbeTargetRel))
	orig, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读负控目标文件失败（★ %s）：%v", compileGateProbeTargetRel, err)
	}

	// ★ 负控载荷：★ 原文件内容 + 一个**未定义符号**的包级引用
	// ⇒ ⇒ 编译错形态与 L187 轮那 7 条 `h.billingLoader undefined` **同族**。
	broken := string(orig) +
		"\n// compile gate probe（★ 负控臂：★ 注入一个未定义符号 ⇒ 期望构建失败）\n" +
		"var _ = " + compileGateProbeSymbol + "\n"

	tmpDir := t.TempDir()
	brokenPath := filepath.Join(tmpDir, "broken.go")
	if err := os.WriteFile(brokenPath, []byte(broken), 0o644); err != nil {
		t.Fatalf("写负控载荷失败：%v", err)
	}

	overlayPath := filepath.Join(tmpDir, "overlay.json")
	overlayJSON := fmt.Sprintf("{\"Replace\":{%q:%q}}", target, brokenPath)
	if err := os.WriteFile(overlayPath, []byte(overlayJSON), 0o644); err != nil {
		t.Fatalf("写 overlay 失败：%v", err)
	}

	out, err := compileGateGo(root, compileGateBuildTimeout, "build", "-overlay", overlayPath, "./...")
	if err == nil {
		t.Fatalf("★ ★★ 量具坏了 ★★ ⇒ 『注入未定义符号后 `go build` 仍然成功』⇒ ⇒ G2 的绿**不能**当「树能编译」的证据（★ overlay=%s）", overlayJSON)
	}
	if !strings.Contains(out, compileGateProbeSymbol) {
		t.Fatalf("★ 负控失败的原因**不对**（★ 期望输出里报出 `%s`）⇒ ⇒ 可能红在别处（★ 如依赖拉取失败/缓存异常）⇒ ⇒ 判据失真：\n%s",
			compileGateProbeSymbol, out)
	}
	t.Logf("★ 量具自证通过：★ 注入 `%s` 后同一条构建命令如期失败", compileGateProbeSymbol)
}
