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
//
//	★ ★★ 2026-12-05（L346 轮）★ 上面那句「唯一在跑的载体」是**按 codeup 远端**说的，
//	★ ★ 而本仓**有两个**远端 ⇒ ⇒ ⇒ **同一棵树在两个平台上各有一套载体**：
//	★ ★ · `.workflow/main-verify.yml`（codeup Flow）★ ★★ 与
//	★ ★ · `.github/workflows/*.yml`（GitHub 镜像）★★ ★
//	★ ★ ⇒ ⇒ 「`.github/workflows/` 不在执行路径上」**只对 codeup 那个远端成立**
//	★ ★ ⇒ ⇒ **实测**：★ `halfking/ai-native-gateway-core` 是公开仓且 Actions 累计
//	★ ★ 5532 次 run ⇒ ⇒ **GitHub 侧那套也真在跑** ⇒ ⇒ ⇒ 载体面的判据必须
//	★ ★ 按「所有远端的并集」判（★ 见 `ci_carrier_truth_test.go` 的 2026-12-05 订正）★★
//	★ ★ ★ 而那个载体里**已经有** `go build ./...` 这一步（★ 第 53 行）★ ⇒ ★★ **那它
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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/gocache"
)

const (
	// compileGateCachePurpose 是本门专用构建缓存的用途名
	// （★ 落在 `<仓根>/.build-local/.gocache-compile-gate`，★ 该层已在 `.gitignore`）。
	compileGateCachePurpose = "compile-gate"

	// compileGatePackageBudget 是【本门所在包】的墙钟预算（★ `make guards-ursmcheck`
	// 与 `verify.sh` 的 `go test ./...` 腿都是 `-timeout=3600s`）★★ ⇒ ★★ 它是本门
	// 所有预算的**锚**（★ 本门**不得**把自己的预算建立在包预算之上）。
	compileGatePackageBudget = 60 * time.Minute

	// compileGateTotalBudget 是【整道门】的墙钟预算（★ 自**测试二进制启动**起算）。
	//
	// ★ ★★ **为什么必须有它（★ 2026-11-30 审计轮修掉的真缺陷）**：★★
	//	★ 原先每条腿各有各的上限（★ 编译 30 min / ★ vet 45 min）⇒ ⇒ ★★ **各腿上限
	//	★ 之和（★ ≈75–80 min）大于本门所在包的预算**（★ 60 min）⇒ ⇒ ★★ ⇒
	//	★ **慢机器上会先触发包的 `testing` 超时 panic** ⇒ ⇒ ★★ 那是**腰斩**
	//	★ ★（★ 仓内纪律：★ 「腰斩比红更糟」：★ 那个 panic 不跑其它 goroutine 的
	//	★ ★ defer）★ ⇒ ⇒ **假红比没有门更坏** ⇒ ⇒ ★★ ⇒ ★★ 修法：★ **整道门共用
	//	★ ★ 一个预算**，★ 各腿的**有效**上限 = min(本腿上限, ★ 整门剩余预算）★★ ⇒ ⇒
	//	★ ★ 门**永远吃不掉**包的全部预算 ⇒ ⇒ ★★ 余下的 35 min 留给包里其它门。
	compileGateTotalBudget = 25 * time.Minute

	// compileGateListTimeout 是「搜索面」腿（★ `go list ./...`）的单腿上限。
	//
	// ★ ★★ **为什么单独给一个小的**：★ `go list` 只解析包图、**不编译** ⇒ ⇒ ★
	// ★★ 实测秒级 ⇒ ⇒ ★★ 冷模块缓存下才需要解析依赖 ⇒ ⇒ ★ 5 min 足够。
	compileGateListTimeout = 5 * time.Minute

	// compileGateBuildTimeout 是「编译」腿（★ `go build ./...`）的单腿上限。
	//
	// ★ ★★ **为什么是 12 分钟而不是 30**：★ 实测本机（★ load 195 的重载机器）
	// ★ `go build ./...` 墙钟 **6m03s**（★ CPU 仅 1m50s ⇒ ★ 慢在**等待**）⇒ ⇒
	// ★ ★ CI 4 核 Linux 另测 ⇒ ⇒ ★★ **单腿上限必须与整门总预算相称**（★ 5+12+12+18
	// ★ ★ = 47 min < 60 min ⇒ ⇒ 即便**所有**腿都跑满，★ **也不会**把包撑爆）★★ ⇒ ⇒
	// ★★ 宁可**显式地**报「预算用尽」，★ 也**不要**让腰斩伪装成「判据红」。
	compileGateBuildTimeout = 12 * time.Minute

	// compileGateVetTimeout 是「类型检查（含测试文件）」腿（★ `go vet ./...`）的单腿上限。
	//
	// ★ ★★ **为什么比编译腿更宽**：★ `go vet` 要**类型检查全树**（★ 含 `_test.go`）
	// ★★ 并跑一遍分析器 ⇒ ⇒ ★ 它比 `go build` 慢一档 ⇒ ⇒ ★★ 上限必须单独给。
	compileGateVetTimeout = 18 * time.Minute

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

// compileGateBudget 是「整门截止点 ＋ 只置定一次」的状态。
//
// ★ ★★ **为什么抽成结构体（★ 2026-12-01 审计轮 F3 修的正是这里 ★）★★：
//
//	★ 原实现是三个**包级变量**（`compileGateStart` / `compileGateDeadline` /
//	  `compileGateDeadlineOnce`）⇒ **判据只能作用于「本进程那一个」实例** ★
//	★ ⇒ ⇒ 判据「二次 ensure 不得重锚截止点」只能靠**包内其它测试先跑过**
//	  （让 `once` 已被消耗）才拿得到非空截止点 ⇒ ★ **单独运行该测试时
//	  整条断言短路不执行 ⇒ 恒绿无牙** ★
//	★ ⇒ ⇒ 抽成结构体后，判据可构造**独立实例** ⇒ **顺序无关** ★
//	★ ⇒ ⇒ 且判据与实现**同源**（同一份 `ensure` 代码路径）⇒ 不出现
//	  「判据测的是另一套实现」的老坑 ★
//
// ★ 截止点语义（★ 2026-12-01 换锚，见 commit e6ae5c8ae9 的提交信息 ★）：
//
//	★ **缺陷形态（macOS 全量实测两次复现）**：★ `go test ./scripts/ursmcheck/ -timeout=3600s`
//	★ 全量跑墙钟 1611s（26.9 min）——而本门总预算 25 min **自进程启动起算** ⇒
//	★ 本门按文件名字母序（compile_gate_*，c 前缀）排在 agents_md_*／api_*／admin_* 等
//	★ 大量慢门（★ L200/L203 轮新增的写分类扫描 732 调用点、op 清单 532 op、
//	★ 直写 500 棘轮全仓扫描…）**之后** ⇒ 轮到本门 Build/TypeChecks 两腿时
//	★ remaining ≤ 0 ⇒ **0.01s 即红「总预算已用尽」**（★ 单跑与两腿合跑均绿 ⇒
//	★ 争抢假说实锤：其它门把 25 min 吞了，不是机器慢也不是编译红）。
//
//	★ **为什么换锚不会复发上游担心的「撑爆包」**：★ 原锚的意图是「门吃包预算的
//	★ 一份，不追加」。换锚后门从首腿起算 25 min ⇒ 门**自己**最坏多占
//	★ (其它门已耗时) 分钟——这正是**包余量自守卫**（下）的职责：若其它门已把
//	★ (包预算 − 整门预算) 的余量吃穿 ⇒ **本门在起腿前就红**，文案明说
//	★ 「其它门挤占了包预算余量」⇒ 归因指向真正的原因（★ 不是机器慢、
//	★ 不是编译红、也**不是本门超时**）⇒ 比伪装成「预算用尽」诚实。
type compileGateBudget struct {
	// start 是「进程启动 → 首腿开始」这段耗时的基准（包余量自守卫用）。
	start time.Time
	// once 保证「首腿开始」只被记录一次（多腿共享同一截止点）。
	once sync.Once
	// deadline 存 time.Time（首腿开始时由 ensure 置定）。
	deadline atomic.Value
}

// ensure 在每条腿开跑前调用：首次调用即「本门首腿开始」，以该时刻 + 整门总预算
// 为截止点；同时执行包余量自守卫。
//
// 返回 error ＝ 包余量自守卫红（其它门已把余量吃穿）⇒ 调用方以
// compileGateBudgetExhausted 形态上抛，文案点名「其它门挤占」。
func (b *compileGateBudget) ensure(total, packageBudget time.Duration) error {
	var reserveErr error
	b.once.Do(func() {
		now := time.Now()
		b.deadline.Store(now.Add(total))

		// ★ 包余量自守卫：进程启动 → 本门首腿开始的耗时（＝其它门吃掉的部分）
		// ★ 不得超过 (包预算 − 整门总预算)。超了 ⇒ 就算换锚让本门跑完，
		// ★ 包也会被 (其它门 + 本门最坏) 撑爆 ⇒ 提前红、归因指对方向。
		// ★ 算术提取为 ensureReserveCheck（本文件尾部）⇒ 判据与实现同源。
		reserveErr = ensureReserveCheck(now.Sub(b.start), packageBudget, total)
	})
	return reserveErr
}

// remaining 返回整门剩余预算（未 ensure 时回落整门总预算）。
func (b *compileGateBudget) remaining(total time.Duration) time.Duration {
	d, ok := b.deadline.Load().(time.Time)
	if !ok {
		// 尚未 ensure（防御：不该发生——compileGateGo 每腿先 ensure）。
		return total
	}
	return time.Until(d)
}

// deadlineAt 返回当前截止点（第二个返回值 false ＝ 尚未置定）。
func (b *compileGateBudget) deadlineAt() (time.Time, bool) {
	d, ok := b.deadline.Load().(time.Time)
	return d, ok
}

// compileGateState 是【本进程那一个】预算状态（★ 记录【测试二进制启动】时刻 ★）。
var compileGateState = &compileGateBudget{start: time.Now()}

// ensureCompileGateDeadline 是包级薄封装（★ 调用点不因重构而改 ★）。
func ensureCompileGateDeadline() error {
	return compileGateState.ensure(compileGateTotalBudget, compileGatePackageBudget)
}

// compileGateRemaining 返回整门剩余预算（换锚后自 compileGateState 取）。
func compileGateRemaining() time.Duration {
	return compileGateState.remaining(compileGateTotalBudget)
}

// compileGateTimeoutKind 区分「掐断」的两种形态（★ 归因要指向真正的原因）。
type compileGateTimeoutKind int

const (
	// compileGateLegTimeout = 单条腿跑满了它自己的上限。
	compileGateLegTimeout compileGateTimeoutKind = iota
	// compileGateBudgetExhausted = 整道门的总预算已用尽（★ 腿还没轮到就没预算了）。
	compileGateBudgetExhausted
)

// compileGateTimeoutError 表示「腿被掐断」⇒ ★★ **它不是「树编译红」的判决**。
type compileGateTimeoutError struct {
	cmd   string
	limit time.Duration
	kind  compileGateTimeoutKind
	// reason 非空 ＝ 预算用尽的具体归因（2026-12-01 起包余量自守卫红用它）。
	reason error
}

func (e *compileGateTimeoutError) Error() string {
	switch e.kind {
	case compileGateBudgetExhausted:
		if e.reason != nil {
			return fmt.Sprintf("★ `go %s` 没能开跑：★ %v", e.cmd, e.reason)
		}
		return fmt.Sprintf("★ 整道门的总预算（%v）已用尽 ⇒ ⇒ `go %s` **没跑完**", compileGateTotalBudget, e.cmd)
	default:
		return fmt.Sprintf("★ `go %s` 超时（★ 本腿有效上限 %v）", e.cmd, e.limit)
	}
}

// compileGateEffectiveTimeout 返回本腿的**有效**上限。
//
// ★ ★★ **为什么要有这个纯函数**：★ 各腿各有上限（★ 5/12/18 min）⇒ ⇒ ★ 但**整道门**
// ★ ★ 还有一个更小的总预算（★ 25 min）⇒ ⇒ ★★ ⇒ ★ 有效上限必须是二者的**较小者**
// ★ ★ ⇒ ⇒ ★★ 否则**总预算形同虚设**（★ 各腿都能跑满 ⇒ ⇒ 合计 47 min > 25 min）。
//
// ★ ★★ **剩余预算 ≤ 0 时返回 0**：★ 调用方据此判「预算用尽」⇒ ⇒ ★ **不是**编译红。
func compileGateEffectiveTimeout(legCap, remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	if legCap < remaining {
		return legCap
	}
	return remaining
}

// compileGateRepoRoot 定位仓根（本文件在 scripts/ursmcheck/ 下 ⇒ 往上两级）。
//
// ★ ★★ **为什么必须返回【符号链接已解析】的路径（★ 2026-11-30 L200 轮抓到）★★：
//
// ★ `runtime.Caller(0)` 给的是**编译期记录的源文件路径** ⇒ ★★ 在 **worktree**
// ★ 里那个路径**未必是解析后的形态**（★ 实测：★ worktree 落在 `/tmp/w4wt2`
// ★ ⇒ `runtime.Caller` 给 `/tmp/w4wt2/...` ⇒ ★ 而 `filepath.EvalSymlinks`
// ★ 给 `/private/tmp/w4wt2/...` —— ★ macOS 上 `/tmp` **本身是** `/private/tmp`
// ★ 的符号链接）★★
//
// ★ ★★ **这个差异会让负控臂（G4）**静默失效**：★★
// ★ · 负控用 `go build -overlay` 把仓内一个 `.go` 换成含未定义符号的版本；
// ★ · **overlay 的键必须与 `go build` 眼中的该文件路径【逐字一致】**
// ★   ⇒ ★★ 若键是 `/tmp/w4wt2/internal/gocache/gocache.go`，★ 而 build 的
// ★   工作目录是 `/tmp/w4wt2` ⇒ ★★ Go 解析出的该文件路径是
// ★   `/private/tmp/w4wt2/internal/gocache/gocache.go` ⇒ ⇒ ★★ **键不匹配**
// ★   ⇒ ⇒ ★★ **overlay 被静默忽略** ⇒ ⇒ ★★ **注入的未定义符号没有生效**
// ★   ⇒ ⇒ ★★ `go build` **成功退出** ⇒ ⇒ ★★ 负控臂于是报
// ★   「★ ★★ 量具坏了 ★★ ⇒注入未定义符号后 go build 仍然成功」
// ★   ⇒ ⇒ ★★ ⇒ **一个「路径形态不一致」的环境问题，被误报成「门没有牙」**
// ★   ⇒ ⇒ ★★ ⇒ ★ 而这个误报**只在 worktree 里出现**（★ 在仓内检出跑时
// ★   `/tmp` 不是路径 ⇒ 键与解析路径**恰好一致** ⇒ 不触发）⇒ ⇒ ★★
// ★   ⇒ ★★ ⇒ **它在 CI/仓内是绿的、★ 在隔离 worktree 取门读数时是红的**
// ★   ⇒ ⇒ ★★ ⇒ **红的原因不在被测代码，★ 而在门自己的路径口径** ⇒ ⇒ ★★
// ★   ⇒ ★★ ⇒ 这正是 L194 轮「读数与被提交物之间的同一性」那条纪律的**另一面**：
// ★   ⇒ ★★ **量具自己也有「读数口径」，★ 且它必须与被测物的口径一致**。
//
// ★ ⇒ 修法：★ 返回**解析后**的仓根 ⇒ ★ 子进程的 `cmd.Dir` 与 overlay 的键
// ★ 都用解析后的形态 ⇒ ★★ ⇒ **键与 build 眼中的路径一致** ⇒ ★★
// ★   ⇒ 负控臂在任何检出形态（仓内 / worktree / symlink 路径）下都成立。
func compileGateRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 失败 ⇒ 无法定位仓根")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	// ★ 解析符号链接（★ macOS 的 `/tmp` ⇒ `/private/tmp` ⇒ ★ 仓根形态会变）。
	// ★ 解析失败**不致命**：★ 仓根一定存在 ⇒ 解析失败只可能是路径里本来就没有
	// ★ 符号链接 ⇒ ⇒ 此时原样返回即可（★ 键与 build 眼中的路径仍会一致）。
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != "" {
		return resolved
	}
	return root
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
	// ★ ★★ **为什么要再取一次「整门剩余预算」**：★ 单腿上限只是**上限**，★ 而整道门
	// ★ ★ 还有一个更小的总预算 ⇒ ⇒ ★★ ⇒ 有效上限必须是二者的**较小者**（★ 见
	// ★ ★ `compileGateEffectiveTimeout`）★★ ⇒ ⇒ ★★ 否则总预算形同虚设。
	// ★ 2026-12-01 换锚：首腿开始时置定截止点并做包余量自守卫——
	// ★ 自守卫红 ⇒ 以「预算用尽」形态上抛，文案点名「其它门挤占包预算余量」。
	if err := ensureCompileGateDeadline(); err != nil {
		return "", &compileGateTimeoutError{
			cmd:    strings.Join(args, " "),
			limit:  timeout,
			kind:   compileGateBudgetExhausted,
			reason: err,
		}
	}
	effective := compileGateEffectiveTimeout(timeout, compileGateRemaining())
	if effective <= 0 {
		return "", &compileGateTimeoutError{
			cmd:   strings.Join(args, " "),
			limit: timeout,
			kind:  compileGateBudgetExhausted,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), effective)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = gocache.Env(root, compileGateCachePurpose)

	// ★★★ 2026-11-30 双周审计轮 A9：★同步 `PWD` 到 `cmd.Dir` ★
	//
	// ★ 【缺陷：★ 本门自己的**负控臂**恒红 ★】★ ★
	// ★ `TestCompileGateDetectsInjectedUndefinedSymbol`（★ 本文件的量具自证 ★）
	// ★ 用 `go build -overlay <json>` 注入一个未定义符号，**期望构建失败** ⇒ ★
	// ★ ⇒ ★ 若构建**成功**，就说明「注入未定义符号后 go build 仍然成功」⇒ ★
	// ★ ⇒ ★ 那 G2（★ `go build ./...` 通过 ⇒ 树能编译 ★）的绿**不能**当证据。
	// ★ ★ ⇒ ★ ★ 但该负控臂在尖端**恒红**（★ 实测：★ 报「量具坏了」★）★★
	// ★
	// ★ 【根因：★ overlay 的 target 路径是拿 `PWD` 解析的，不是拿 cwd ★】★
	// ★ ★ 实测矩阵（★ 同一份 overlay、★同一份 broken.go ★）：
	// ★ · cwd=仓根、★ PWD=仓根 ⇒ ★ 构建**如期失败**（★ EXIT=1 ★）★ ⇒ ★ 判据成立
	// ★ · cwd=包目录、★ PWD=包目录 ⇒ ★ 构建**错误地成功**（★ EXIT=0 ★）★
	// ★ · cwd=仓根、★ PWD=包目录 ⇒ ★ 构建**错误地成功**（★ EXIT=0 ★）★
	// ★ · cwd=包目录、★ PWD=仓根 ⇒ ★ 构建**错误地成功**（★ EXIT=0 ★）★
	// ★ ★ ⇒ ★ **只有「PWD == 仓根」时判据才成立** ★ ⇒ ★ ⇒ ★
	// ★ ★ ⇒ ★ 而 `go test` 起进程时**工作目录是包目录**（★ `scripts/ursmcheck` ★）
	// ★ ★ ⇒ ★ **且 `PWD` 环境变量也被设成包目录**（★ 实测：
	// ★ ★ `PWD=<repo>/scripts/ursmcheck` ★）⇒ ⇒ ★ ⇒ ★
	// ★ ★ ⇒ ★ 于是本门设了 `cmd.Dir = root`（★ **只改 cwd、不改 PWD** ★）⇒ ⇒
	// ★ ★ ⇒ ★ ★ `PWD` 仍指向包目录 ⇒ ⇒ ★ ⇒ ★ overlay 的 target路径
	// ★ ★ ⇒ ★ （★ `<repo>/internal/gocache/gocache.go` ★）与 `PWD` 解析出的
	// ★ ★ ⇒ ★ **模块根**不一致 ⇒ ⇒ ★ ★ ⇒ ★ **overlay 被静默忽略** ⇒ ⇒ ★
	// ★ ★ ⇒ ★ ★ 构建**照常成功** ⇒ ⇒ ★ ⇒ ★ 负控臂看到「构建成功」⇒ ⇒ ★
	// ★ ★ ⇒ ★ ★ ⇒ **误报「量具坏了」** ★。
	// ★
	// ★ 【修法：★ 让 PWD 与 cwd 一致 ★】★ ★ 追加一条 `PWD=<root>` 到
	// ★ ★ `cmd.Env`（★ **后出现的同名变量赢** ★）⇒ ⇒ ★ 子进程看到的 PWD
	// ★ ★ 与它的 cwd（★ `cmd.Dir = root` ★）一致 ⇒ ⇒ ★ ★ ⇒ overlay 的
	// ★ ★ target 路径能被正确解析 ⇒ ⇒ ★ ★ ⇒ 负控臂恢复「如期失败」⇒ ⇒ ★
	// ★ ★ ⇒ ★ 同时**不动**其它任何行为（★ G2/G4/G5 三腿不受影响 ★）。
	// ★
	// ★ 【★ 诚实边界：★ 这是上游 L189 轮那道门自带的缺陷，★ 不是本轮引入 ★】★
	// ★ ★ 在**纯净的 L195 尖端**上复跑同一负控臂 ⇒ ★ 同样红 ⇒ ★ ⇒ ★
	// ★ ★ ⇒ ★ 属上游既有缺陷，本轮只修不扩范围。

	// ★ ★★ **必须把 PWD 钉成解析后的仓根（★ 2026-11-30 L200 轮抓到）★★：
	//
	// ★ Go 的 `os.Getwd()` **优先读 PWD 环境变量**（★ 只当它是指向当前目录的
	// ★ 绝对路径时才采信；★ 否则回落到 `syscall.Getwd()`）⇒ ⇒ ★★ 而
	// ★ `syscall.Getwd()` 返回的是**符号链接解析后**的路径（★ macOS 上
	// ★ `/tmp` ⇒ `/private/tmp`）⇒ ⇒ ★★ ⇒
	// ★ ★★ **子进程看到的「当前目录」形态，取决于它继承到的 PWD** ★★：
	// ★ ★★ · PWD 缺失或形态不符 ⇒ Go 看到**解析后**的路径；
	// ★ ★★ · PWD 存在且形态相符 ⇒ Go 看到 **PWD 里的那个形态**。
	// ★ ★★
	// ★ ★★ **这正是负控臂失效的根因**：★★
	// ★ ★★ · 负控的 overlay **键**＝仓根形态（★ 当时是**未解析**的）；
	// ★ ★★ · 而子进程里的 go build看到的**包目录**＝**解析后**的形态
	// ★ ★★   （★ 测试二进制的 PWD 指向别处 ⇒ Go 回落到 syscall.Getwd）；
	// ★ ★★ ⇒ ★★ **键与 build 眼中的路径不一致** ⇒ ⇒ ★★ **overlay 被静默忽略**
	// ★ ★★ ⇒ ⇒ ★★ 注入的未定义符号没生效 ⇒ ⇒ ★★ `go build` 成功退出
	// ★ ★★ ⇒ ⇒ ★★ 负控臂误报「★ ★★ 量具坏了 ★★」。
	// ★ ★★
	// ★ ⇒修法：★ **把 PWD 显式钉成与 cmd.Dir 同一个形态** ⇒ ⇒ ★★
	// ★ ★★ 「go build 眼中的路径」与「overlay 的键」**必然同形态** ⇒ ⇒ ★★
	// ★ ★★ ⇒ 负控臂在任何检出形态（仓内 / worktree / symlink 路径）下都成立。

	cmd.Env = append(cmd.Env, "PWD="+root)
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
		// ★ ★★ **为什么必须是「可分辨的错误类型」**：★ 调用方要把这条腿的红
		// ★ ★ **归因**成「这台机器太慢」而不是「树编译红」⇒ ⇒ ★★ 否则一个
		// ★ ★ **超时**会被印成「【这棵树编译红】」⇒ ⇒ ★★ **误归因**（★ 仓内
		// ★ ★ 纪律：★ 红的归因要指向真正的原因）。
		return string(out), &compileGateTimeoutError{
			cmd:   strings.Join(args, " "),
			limit: effective,
			kind:  compileGateLegTimeout,
		}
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

// compileGateTimeoutRE 匹配腿上的 `-timeout=Ns`。
var compileGateTimeoutRE = regexp.MustCompile(`-timeout=(\d+)s`)

// compileGateBudgetAnchors 读出【真正把 scripts/ursmcheck 跑进去的那两条腿】的单包预算。
//
// ★ ★★ **为什么只认这两条腿**（★ 本轮审计补的第三个缺陷的另一半）：★★
//
//	★ `Makefile` 里带 `-timeout=` 的行有十几条，★ 其中多数**根本不跑** scripts/ursmcheck
//	★ （★ 快门 `GUARD_PACKAGES` 600s / ★ 单包腿 / ★ `installer` **独立 module** /
//	★ ★ `grep -v` 明确**排除** ursmcheck 的 short 腿 / ★ 带 tag 的空库腿）⇒ ⇒ ★★
//	★ ⇒ ★★ 若「凡带 `-timeout=` 就取最小」⇒ ⇒ ★★ 会把**别的腿**的预算当成本门的
//	★ ⇒ ★★ **口径失联** ⇒ ⇒ ★★ ⇒ ★★ 只认两条**确实包住本包**的腿：
//	★ ★ ① `Makefile` 的 `GUARD_PACKAGES_SLOW` 腿（★ `scripts/ursmcheck` 就在里面）；
//	★ ★ ② `verify.sh` 的 `go test ./...` 全量腿（★ 官方门）。
//
// ★ ★★ **为什么这件事必须有判据**：★ ★ 本门把「包预算＝60 分钟」**写死**在常量里
// ★ ★ ⇒ ⇒ ★★ 若有人把 Makefile/verify.sh 的超时**调小**（★ 例如改成 1800s）⇒ ⇒ ★★
// ★ ★ 本门的预算锚就**悄悄失真**了 ⇒ ⇒ ★★ **倒挂会重新出现**（★ 而那正是本轮
// ★ ★ 修掉的缺陷）⇒ ⇒ ★★ ⇒ ★★ ⇒ ★★ **口径漂移必须可执行地被抓**，★ 而不是靠人记得。
func compileGateBudgetAnchors(t *testing.T) map[string]time.Duration {
	t.Helper()
	root := compileGateRepoRoot(t)
	out := map[string]time.Duration{}

	// ① Makefile 的慢门腿。
	mk, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("读 Makefile 失败（★ 预算锚失联）：%v", err)
	}
	for _, line := range strings.Split(string(mk), "\n") {
		if !strings.Contains(line, "GUARD_PACKAGES_SLOW") {
			continue
		}
		m := compileGateTimeoutRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, perr := strconv.Atoi(m[1])
		if perr != nil {
			continue
		}
		out["Makefile:GUARD_PACKAGES_SLOW"] = time.Duration(n) * time.Second
		break
	}

	// ② 官方门 verify.sh 的全量腿。
	vs, err := os.ReadFile(filepath.Join(root, "verify.sh"))
	if err != nil {
		t.Fatalf("读 verify.sh 失败（★ 预算锚失联）：%v", err)
	}
	for _, line := range strings.Split(string(vs), "\n") {
		if !strings.Contains(line, "go test ./...") {
			continue
		}
		m := compileGateTimeoutRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, perr := strconv.Atoi(m[1])
		if perr != nil {
			continue
		}
		out["verify.sh:go test ./..."] = time.Duration(n) * time.Second
		break
	}

	return out
}

// TestCompileGateBudgetArithmetic —— ★★ 预算算术的**自证**（★ 纯函数，★ 不起子进程）。
//
// ★ ★★ **为什么需要这一条**：★ ★ 本轮审计修掉的真缺陷是「**门的预算与包的预算
// ★ ★ 倒挂**」⇒ ⇒ ★★ 而那个缺陷**只靠人读常量是守不住的**（★ 下一个人随手把
// ★ ★ 某个上限调大 ⇒ ⇒ ★★ 倒挂又回来了）⇒ ⇒ ★★ ⇒ ★★ **把不变量写成可执行判据**。
//
// ★ 三条不变量：
//
//	① **各腿上限之和 < 本门所在包的预算** ⇒ ⇒ 即便**所有**腿都跑满，★ **也不会**
//	   触发包的 `testing` 超时 panic（★ **腰斩**）⇒ ⇒ ★★ 假红比没有门更坏。
//	② **整门总预算 < 本门所在包的预算** ⇒ ⇒ 门吃到的是包预算里的**一份**，
//	   而不是追加在包预算**之上**。
//	③ **有效上限 = min(本腿上限, ★ 剩余预算）**；★ 剩余 ≤ 0 ⇒ 判「**预算用尽**」
//	   ⇒ ⇒ ★★ 且它**不是**「编译红」的判决（★ 归因要指向真正的原因）。
func TestCompileGateBudgetArithmetic(t *testing.T) {
	// ① 各腿上限之和（★ G4 负控腿复用编译腿上限 ⇒ ⇒ 编译腿算两次）。
	worst := compileGateListTimeout + 2*compileGateBuildTimeout + compileGateVetTimeout
	if worst >= compileGatePackageBudget {
		t.Fatalf("★ ★★ 预算倒挂 ★★ ⇒ ⇒ 各腿上限之和 **%v** ≥ 本门所在包的预算 **%v** ⇒ ⇒ ⇒ 慢机器上会先触发包的 `testing` 超时 panic（★ **腰斩**）⇒ ⇒ 请把单腿上限调小（★ 整门总预算也必须 < 包预算）：\n★ 各腿：list %v / build %v（★ G4 复用） / vet %v",
			worst, compileGatePackageBudget, compileGateListTimeout, compileGateBuildTimeout, compileGateVetTimeout)
	}

	// ② 整门总预算必须小于包预算。
	if compileGateTotalBudget >= compileGatePackageBudget {
		t.Fatalf("★ ★★ 预算倒挂 ★★ ⇒ ⇒ 整门总预算 **%v** ≥ 本门所在包的预算 **%v** ⇒ ⇒ ⇒ 门会把包撑爆（★ **腰斩**）", compileGateTotalBudget, compileGatePackageBudget)
	}

	// ②' ★★ **口径锚**：★ 本门假设的包预算必须 **≤ 事实源里真实跑本包的那两条腿**。
	//   ★ ★★ 若有人把 Makefile / verify.sh 的超时调小 ⇒ ⇒ ★★ 本门的锚就失真 ⇒ ⇒ ★★
	//   ★★ **倒挂会重新出现** ⇒ ⇒ ★★ ⇒ ★★ 这一条把它**可执行地**拦住。
	anchors := compileGateBudgetAnchors(t)
	if len(anchors) == 0 {
		t.Fatalf("★ ★★ 预算锚失联 ★★ ⇒ ⇒ 没从 Makefile / verify.sh 解析出任何 `-timeout=` ⇒ ⇒ ★ 本门对「包预算」的假设**没有事实源支撑**⇒ ⇒ ★ 请更新本门的预算锚（★ 或修好这两条腿的写法）")
	}
	for name, got := range anchors {
		if got < compileGatePackageBudget {
			t.Fatalf("★ ★★ 预算倒挂（★ 口径漂移）★★ ⇒ ⇒ `%s` 的单包预算是 **%v**，★ 而本门假设的是 **%v** ⇒ ⇒ ⇒ 本门的最坏情形（**%v**）会把那个包**撑爆**（★ **腰斩**）⇒ ⇒ ★★ 请把本门的总预算与单腿上限按真实预算重调：",
				name, got, compileGatePackageBudget, compileGateListTimeout+2*compileGateBuildTimeout+compileGateVetTimeout)
		}
	}

	// ③ 有效上限的算术。
	if got := compileGateEffectiveTimeout(compileGateBuildTimeout, 10*time.Minute); got != 10*time.Minute {
		t.Fatalf("★ 有效上限算术错（★ 剩余 %v 小于本腿上限 ⇒ ⇒ 应取剩余）：★ 实得 %v", 10*time.Minute, got)
	}
	if got := compileGateEffectiveTimeout(compileGateBuildTimeout, 30*time.Minute); got != compileGateBuildTimeout {
		t.Fatalf("★ 有效上限算术错（★ 剩余 %v 大于本腿上限 ⇒ ⇒ 应取本腿上限）：★ 实得 %v", 30*time.Minute, got)
	}
	if got := compileGateEffectiveTimeout(compileGateBuildTimeout, 0); got != 0 {
		t.Fatalf("★ 有效上限算术错（★ 剩余为 0 ⇒ ⇒ 应判「预算用尽」）：★ 实得 %v", got)
	}
	if got := compileGateEffectiveTimeout(compileGateBuildTimeout, -time.Minute); got != 0 {
		t.Fatalf("★ 有效上限算术错（★ 剩余为负 ⇒ ⇒ 应判「预算用尽」）：★ 实得 %v", got)
	}

	t.Logf("★ 预算算术自证通过：★ 各腿上限之和 %v < 包预算 %v；★ 整门总预算 %v < 包预算 %v；★ 事实源锚：%v",
		worst, compileGatePackageBudget, compileGateTotalBudget, compileGatePackageBudget, anchors)
}

// TestCompileGateSearchSurfaceCoversTree —— G1：★ 搜索面自检。
//
// ★ ★★ **为什么这条必须排在最前面**：★ ★「编译绿」只有在**确实编译了整棵树**时
// ★★ 才成立 ⇒ ⇒ ⇒ 「扫到了没发现」与「根本没扫到」必须分开表达。
func TestCompileGateSearchSurfaceCoversTree(t *testing.T) {
	root := compileGateRepoRoot(t)

	out, err := compileGateGo(root, compileGateListTimeout, "list", "./...")
	if err != nil {
		var te *compileGateTimeoutError
		if errors.As(err, &te) {
			t.Fatalf("★ ★★ %v ⇒ ⇒ ★★ **这不是「编译面有红」的判决**（★ 更可能是**这台机器太慢**／★ 整门预算已用尽）★ ⇒ ⇒ ★★ 请在更快的机器上复跑，★ 或调高 `compileGateTotalBudget`（★ 但仍须 < 包预算）：\n%s", err, out)
		}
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
		var te *compileGateTimeoutError
		if errors.As(err, &te) {
			t.Fatalf("★ ★★ %v ⇒ ⇒ ★★ **这不是「编译面有红」的判决**（★ 更可能是**这台机器太慢**／★ 整门预算已用尽）★ ⇒ ⇒ ★★ 请在更快的机器上复跑，★ 或调高 `compileGateTotalBudget`（★ 但仍须 < 包预算）：\n%s", err, out)
		}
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
		var te *compileGateTimeoutError
		if errors.As(err, &te) {
			t.Fatalf("★ ★★ %v ⇒ ⇒ ★★ **这不是「编译面有红」的判决**（★ 更可能是**这台机器太慢**／★ 整门预算已用尽）★ ⇒ ⇒ ★★ 请在更快的机器上复跑，★ 或调高 `compileGateTotalBudget`（★ 但仍须 < 包预算）：\n%s", err, out)
		}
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
	if err != nil {
		// ★ ★★ **负控腿也要归因**：★ 若这条腿是**超时/预算用尽**⇒ ⇒ ★★ 它**没有**
		// ★ ★ 证明「量具坏了」⇒ ⇒ ★★ 把它判成「量具坏了」是**误归因**⇒ ⇒ ★★ ⇒
		// ★ ★ 必须与「构建失败」**分开**（★ 这一条是本轮审计补的第二个缺陷）。
		var te *compileGateTimeoutError
		if errors.As(err, &te) {
			t.Fatalf("★ ★★ %v ⇒ ⇒ ★★ **这不是「编译面有红」的判决**（★ 更可能是**这台机器太慢**／★ 整门预算已用尽）★ ⇒ ⇒ ★★ 请在更快的机器上复跑，★ 或调高 `compileGateTotalBudget`（★ 但仍须 < 包预算）：\n%s", err, out)
		}
	}
	if err == nil {
		t.Fatalf("★ ★★ 量具坏了 ★★ ⇒ 『注入未定义符号后 `go build` 仍然成功』⇒ ⇒ G2 的绿**不能**当「树能编译」的证据（★ overlay=%s）", overlayJSON)
	}
	if !strings.Contains(out, compileGateProbeSymbol) {
		t.Fatalf("★ 负控失败的原因**不对**（★ 期望输出里报出 `%s`）⇒ ⇒ 可能红在别处（★ 如依赖拉取失败/缓存异常）⇒ ⇒ 判据失真：\n%s",
			compileGateProbeSymbol, out)
	}
	t.Logf("★ 量具自证通过：★ 注入 `%s` 后同一条构建命令如期失败", compileGateProbeSymbol)
}

// TestCompileGateDeadlineReanchorHasTeeth —— 2026-12-01 换锚的判据＋量具自证。
//
// ★ 三个命题：
//
//	① 换锚语义：compileGateRemaining 在 ensure 前回落整门预算、ensure 后按
//	   截止点递减（⇒ 腿的有效上限从「进程启动后剩余」变为「首腿开始后剩余」）。
//	② 包余量自守卫正臂：首腿前耗时 < 余量 ⇒ 不红。
//	③ 包余量自守卫负臂（量具有牙）：首腿前耗时 ≥ 余量 ⇒ 红、文案点名
//	   「其它门挤占包预算余量」——这正是 macOS 全量跑实锤的形态
//	   （1611s 全量墙钟 vs 25min 原锚 ⇒ 0.01s 即死）。
//
// ★ 判据形态说明（★ 2026-12-01 审计轮 F3 重写 ★）：
//
//	★ **原判据的牙依赖跨测试执行顺序**（★ 缺陷 ★）：★ 原臂①是
//	  `if first != compileGateTotalBudget && second > first` ⇒ ★ `first`
//	  取自**包级**状态 ⇒ ★ 若本测试**单独运行**（同包内更早的测试未触发过
//	  `compileGateGo` ⇒ `once` 未被消耗）⇒ ★ `first == compileGateTotalBudget`
//	  ⇒ ★ 整条断言**短路不执行** ⇒ ★ **恒绿无牙** ★
//	  ⇒ ★ 当前之所以有牙，纯靠同文件更早的
//	  `TestCompileGateDetectsInjectedUndefinedSymbol` 先跑 ⇒ **跨测试顺序耦合**
//
//	★ **修法**：★ 把截止点状态抽成**可注入的 `compileGateBudget` 结构体**
//	  ⇒ ★ 判据构造**独立实例** ⇒ ★ **顺序无关** ★
//	  ⇒ ★ 且判据调用的就是**生产代码同一条 `ensure` 路径** ⇒ 不出现
//	  「判据测的是另一套实现」的老坑 ★
//
//	★ **负控**：★ 断言「二次 ensure 不得重锚截止点」——★ 这才是「整门总预算
//	  不会被多腿无限续命」的真正判据（★ 若二次 ensure 重锚 ⇒ 整门预算形同虚设
//	  ⇒ 门可把包撑爆 ★）⇒ ★ 负控用**对照实现**（每次 ensure 都重锚）
//	  喂**同一套断言** ⇒ ★ 必须报红 ⇒ ★ 证明这条断言**确实能抓到该回归** ★
func TestCompileGateDeadlineReanchorHasTeeth(t *testing.T) {
	// ① 换锚语义（★ 独立实例 ⇒ 与包内其它测试的执行顺序无关 ★）：
	//    首次 ensure 后剩余预算从整门预算附近开始递减；二次 ensure 不得
	//    重锚截止点（否则多腿会不断续命 ⇒ 整门总预算形同虚设）。
	state := &compileGateBudget{start: time.Now()}
	if err := state.ensure(compileGateTotalBudget, compileGatePackageBudget); err != nil {
		t.Fatalf("★ 独立实例的首次 ensure 不该红（★ 自守卫只在首腿前跑一次 ★）：%v", err)
	}
	d1, ok := state.deadlineAt()
	if !ok {
		t.Fatal("★ 首次 ensure 后必须有截止点（★ 换锚后由首腿置定 ★）")
	}
	first := state.remaining(compileGateTotalBudget)
	if first > compileGateTotalBudget {
		t.Fatalf("★ 换锚语义红：ensure 后剩余预算超过整门总预算（first=%v）", first)
	}
	if err := state.ensure(compileGateTotalBudget, compileGatePackageBudget); err != nil {
		t.Fatalf("★ 二次 ensure 不该红（★ once 已消耗 ⇒ 自守卫不再跑 ★）：%v", err)
	}
	d2, ok := state.deadlineAt()
	if !ok {
		t.Fatal("★ 二次 ensure 后必须有截止点")
	}
	if compileGateReanchorDetected(d1, d2) {
		t.Fatalf("★ 二次 ensure 重锚了截止点（d1=%v d2=%v）⇒ ⇒ 整门总预算会被多腿无限续命", d1, d2)
	}
	if second := state.remaining(compileGateTotalBudget); second > first {
		t.Fatalf("★ 换锚语义红：二次 ensure 后剩余预算不降反升（first=%v second=%v）", first, second)
	}

	// ①的负控（★ 量具自证有牙 ★）：对照实现「每次 ensure 都把截止点推后」
	//    ⇒ 走**与正控完全相同**的「ensure → 采样 → ensure → 采样」序列
	//    ⇒ 同一套断言必须对它报红 ⇒ 否则上面的断言是恒绿的。
	ctl := &reanchoringControl{}
	_ = ctl.ensure()
	c1, _ := ctl.deadlineAt()
	_ = ctl.ensure()
	c2, _ := ctl.deadlineAt()
	if !compileGateReanchorDetected(c1, c2) {
		t.Fatal("★ 负控恒绿 ⇒ 量具无牙：对「每次 ensure 都重锚」的对照实现必须报红")
	}

	// ② 正臂：耗时 < 余量 ⇒ nil。
	if err := ensureReserveCheck(0, compileGatePackageBudget, compileGateTotalBudget); err != nil {
		t.Fatalf("自守卫正臂红：耗时 0 不该触发（err=%v）", err)
	}

	// ③ 负臂：耗时 ≥ 余量 ⇒ 红且文案点名「其它门挤占」。
	reserve := compileGatePackageBudget - compileGateTotalBudget
	err := ensureReserveCheck(reserve, compileGatePackageBudget, compileGateTotalBudget)
	if err == nil {
		t.Fatal("自守卫负臂恒绿＝量具无牙：耗时恰等余量必须红")
	}
	if !strings.Contains(err.Error(), "其它门") {
		t.Fatalf("负臂文案没指向真因（要求含「其它门」）：%v", err)
	}
}

// compileGateReanchorDetected 判定「二次 ensure 是否重锚了截止点」——★ 纯函数 ★
//
// ★ 抽成纯函数是为了让**正控与负控共用同一套判据** ⇒ ★ 负控才能真正证明
// ★ 「这条判据能抓到该回归」，而不是另写一套判据自说自话 ★
func compileGateReanchorDetected(d1, d2 time.Time) bool {
	return !d1.Equal(d2)
}

// reanchoringControl 是「每次 ensure 都重锚截止点」的**对照实现**（★ 负控用 ★）。
//
// ★ 它存在的唯一目的：证明 compileGateReanchorDetected 这条判据**有牙**——
// ★ 若去掉 `sync.Once`（即真实实现退化成这个形态）⇒ 判据必须报红 ★
type reanchoringControl struct {
	calls    int
	deadline atomic.Value
}

func (b *reanchoringControl) ensure() error {
	b.calls++
	// ★ 每次 ensure 都把截止点**推后**（★ 用递增计数保证与时钟分辨率无关 ——
	// ★ 否则在粗粒度时钟上两次 ensure 可能落在同一 tick ⇒ 负控变成假绿 ★）。
	b.deadline.Store(time.Now().Add(compileGateTotalBudget).Add(time.Duration(b.calls) * time.Nanosecond))
	return nil
}

func (b *reanchoringControl) deadlineAt() (time.Time, bool) {
	d, ok := b.deadline.Load().(time.Time)
	return d, ok
}

// ensureReserveCheck 是 ensureCompileGateDeadline 内联自守卫算术的**同一实现**
// （2026-12-01 提取，ensure 内调用它 ⇒ 判据与实现同源）。
// elapsed＝进程启动到首腿开始的耗时；返回 nil ＝ 余量充足。
func ensureReserveCheck(elapsed, packageBudget, gateBudget time.Duration) error {
	reserve := packageBudget - gateBudget
	if elapsed >= reserve {
		return fmt.Errorf(
			"★ 包预算余量已被包内其它门耗尽 ⇒ 本门从进程启动到首腿开始已等 %v（余量上限 %v ＝ 包预算 %v − 整门总预算 %v）⇒ ⇒ ★★ **这不是「机器慢」也不是「编译红」**，是包内其它门的耗时把本门的执行窗口挤没了 ⇒ 请给慢门族减负或把 GUARD_PACKAGES_SLOW 的 -timeout 调大",
			elapsed.Round(time.Second), reserve, packageBudget, gateBudget)
	}
	return nil
}
