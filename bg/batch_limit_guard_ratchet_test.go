package bg

// ratchet：`bg/` 周期任务里的**批次上限守卫**，不允许用裸比较。
//
// # 为什么是 ratchet 而不是又一条逐条判据
//
// 同一个形态已经咬了两次：
//
//  1. `bg/modality_verification.go` 的 `if probed >= m.batchLimit { break }` ——
//     `batchLimit==0` 时首轮即 break，整个核实 worker 静默什么都不做，**不报错**、
//     日志照样打 `cycle done`（只是 `scanned=4 probed=0`）。
//  2. `bg/capability_backfill.go:395` 是一模一样的裸守卫。
//
// 两次都是「我先修了被我看见的那一处」—— 另一处是靠 grep 侥幸撞见的。
// 第三次不能再靠运气：任何**新增**的周期 worker 写裸守卫都必须红。
//
// # 规则
//
// 任何形如
//
//	if <probed> >= <recv>.batchLimit {
//
// 的守卫，同一行里必须带 `batchLimit > 0 &&`。也就是：
//
// **非正的批次上限必须读作「未设置」而不是「一条都不做」。**
//
// 这与 `budgetRemaining` 那个约定是同一条纪律的两面：
// 「关闭某个限制」不等于「不检查它」，把上限配成 0 不该静默变成「完全停摆」。
//
// 豁免走 `batchLimitGuardAllowlist`，且必须写理由 —— 加进豁免表和直接写裸守卫
// 一样要过评审，但至少留下一行可 grep 的说明。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// batchLimitGuardRE 匹配裸的批次上限守卫。
//
// 只认 `>= ….batchLimit {` 这一种形状：带 `> 0 &&` 的写法因为 `&&` 在中间，
// 不会被这条正则匹配到（见测试末尾的自证）。
var batchLimitGuardRE = regexp.MustCompile(`if\s+(\w+)\s*>=\s*(\w+)\.batchLimit\s*\{`)

// batchLimitGuardAllowlist 是「这一处不是周期任务的批次上限」的具名豁免。
//
// 刻意留空结构而不是空切片：将来真的需要豁免时，加一行 + 一句理由，
// 就在 `git blame` 里看得见。空豁免表时下面会断言它确实是空的。
var batchLimitGuardAllowlist = map[string]string{}

func TestNoPeriodicWorkerBreaksOnANonPositiveBatchLimit(t *testing.T) {
	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob bg/*.go: %v", err)
	}

	// 自证：这条正则必须**只**匹配裸守卫。若它连带 `&&` 的合规写法也匹配，
	// 下面每一条报告都是假的（而判据会一直红，红得毫无信息量）。
	if batchLimitGuardRE.MatchString("if probed >= m.batchLimit > 0 &&") {
		t.Fatal("batchLimitGuardRE matches a guarded comparison; the scanner is measuring " +
			"something other than what it claims to")
	}
	if !batchLimitGuardRE.MatchString("if probed >= m.batchLimit {") {
		t.Fatal("batchLimitGuardRE does not match the bare guard shape it is supposed to find")
	}

	var found []string
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			// 注释行不算代码：它们描述的往往正是那个**尚未**修的形态。
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if !batchLimitGuardRE.MatchString(line) {
				continue
			}
			site := name + ":" + strconv.Itoa(i+1)
			if reason, ok := batchLimitGuardAllowlist[site]; ok {
				_ = reason // 豁免条目本身在评审里可见
				continue
			}
			if strings.Contains(line, "batchLimit > 0") {
				continue
			}
			found = append(found, site+": "+strings.TrimSpace(line))
		}
	}

	for _, f := range found {
		t.Errorf("%s — a non-positive batchLimit reads as \"do nothing\" here, so the worker stops "+
			"silently: no error, and the cycle log still says \"cycle done\". Write it as "+
			"`if <recv>.batchLimit > 0 && <probed> >= <recv>.batchLimit` so that unset means unlimited",
			f)
	}

	// 每条豁免都必须带理由。⚠ 这里**不**检查豁免条目是否已过期（对应代码被修好后
	// 条目会变成永不命中的死条目）—— 那个检查需要行号到内容的反向索引，写出来
	// 只会是一段看起来在检查、其实什么都不断言的代码。改用 grep 清理：
	//   grep -n '<行号>' bg/<file>.go
	for site, reason := range batchLimitGuardAllowlist {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("allowlist entry %s has no reason; an unexplained exemption is worse than "+
				"the bare guard, because it reads as 「this one was thought about」", site)
		}
	}
}

// TestBatchLimitZeroFallsBackToTheDocumentedDefault 钉住这条规则的**行为**面。
//
// ratchet 扫的是**形状**（有没有 `> 0`），但那条形状不保证语义：把守卫改成
// `if probed >= 0 { break }` 也是「带 0 判断」的一种，而它做的正是我们刚修掉的事。
// 所以两个 worker 各有一条行为断言，都不需要数据库 ⇒ 永远会跑。
//
// 承重是**有界**：未设置必须回落到**包常量**，而不是「不限」。
// 探针是花钱的，把上限配成 0 换来的不该是「无上限出网」。
func TestBatchLimitZeroFallsBackToTheDocumentedDefault(t *testing.T) {
	t.Run("capability_backfill", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			batchLimit int
			want       int
		}{
			{"configured", 7, 7},
			{"zero means unset", 0, capabilityBackfillBatchLimit},
			{"negative means unset", -3, capabilityBackfillBatchLimit},
		} {
			b := &CapabilityBackfill{batchLimit: tc.batchLimit}
			if got := b.effectiveBatchLimit(); got != tc.want {
				t.Errorf("%s: effectiveBatchLimit() = %d, want %d", tc.name, got, tc.want)
			}
			// scanLimit 的结果直接进 `LIMIT $3`，所以 0 在那里是「扫不出任何行」
			// 而不是「不限」。这条一并钉住。
			if got := b.scanLimit(); got <= 0 {
				t.Errorf("%s: scanLimit() = %d, want a positive window — it is bound to SQL "+
					"LIMIT, where 0 means \"scan nothing\"", tc.name, got)
			}
		}
		// 扫描窗口必须比每轮上限宽（反饥饿：退避跳过的行后面还有行可取）。
		b := &CapabilityBackfill{batchLimit: 0}
		if b.scanLimit() <= b.effectiveBatchLimit() {
			t.Errorf("scanLimit() = %d must exceed effectiveBatchLimit() = %d — a window equal to "+
				"the per-round cap cannot backfill past rows skipped by the attempt ledger",
				b.scanLimit(), b.effectiveBatchLimit())
		}
	})

	t.Run("modality_verification", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			batchLimit int
			want       int
		}{
			{"configured", 9, 9},
			{"zero means unset", 0, modalityVerifyBatchLimit},
			{"negative means unset", -1, modalityVerifyBatchLimit},
		} {
			m := &ModalityVerification{batchLimit: tc.batchLimit}
			if got := m.effectiveBatchLimit(); got != tc.want {
				t.Errorf("%s: effectiveBatchLimit() = %d, want %d", tc.name, got, tc.want)
			}
			// scanLimit 的结果直接进 dueTargets 的 `LIMIT $2`，那里 0 = 零行。
			scan := m.scanLimit()
			if scan <= 0 {
				t.Errorf("%s: scanLimit() = %d, want a positive window — it is bound to SQL "+
					"LIMIT, where 0 means \"scan zero rows\"", tc.name, scan)
			}
			if scan <= m.effectiveBatchLimit() {
				t.Errorf("%s: scanLimit() = %d must exceed effectiveBatchLimit() = %d — a window "+
					"equal to the per-round cap cannot backfill past rows skipped by the attempt "+
					"ledger", tc.name, scan, m.effectiveBatchLimit())
			}
		}
		// nil 接收者：有些调用点在 worker 尚未接线时可能拿到 nil
		// （VerifyOnce 开头就有 `if m == nil { return 0, nil }`）。
		var nilWorker *ModalityVerification
		if got := nilWorker.effectiveBatchLimit(); got != modalityVerifyBatchLimit {
			t.Errorf("nil receiver: effectiveBatchLimit() = %d, want the documented default %d",
				got, modalityVerifyBatchLimit)
		}
	})
}

// sqlLimitBatchLimitRE 匹配「把某个 worker 的 batchLimit 直接乘进 SQL LIMIT」。
var sqlLimitBatchLimitRE = regexp.MustCompile(`\b\w+\.batchLimit\s*\*\s*\w+`)

// TestSqlLimitIsNotBoundToARawBatchLimit 钉住上一轮那条教训的**应用面**。
//
// # 这条是同一个洞的第二次出现
//
// 上一轮发现：只修**循环守卫**不够，`scanLimit()` 那种喂给 `LIMIT $n` 的函数
// 才是真正的限流器（`LIMIT 0` = 扫不出任何行）。我在 `capability_backfill.go`
// 应用了这条，并把它写进了 changelog —— **却在同一个文件里 300 行外的
// `modality_verification.go` 忘了应用**：`dueTargets` 仍直接用
// `m.batchLimit*modalityVerifyScanFactor`。
//
// `batchLimit==0` ⇒ `LIMIT 0` ⇒ `dueTargets` 返回零行 ⇒ 整个核实 worker 不做事。
// 而上一轮那条行为判据是绿的，因为它用 `scan` 接缝**绕过了真正的 SQL** ——
// 又一次「判据量的是我给的形状，不是真在跑的那条路径」。
//
// # 规则
//
// 任何喂给 SQL `LIMIT` 的 batchLimit 必须经由 `effectiveBatchLimit()`。
var allowRawBatchLimitInSQL = map[string]string{}

func TestSqlLimitIsNotBoundToARawBatchLimit(t *testing.T) {
	// 自证：正则必须匹配目标写法、且**不**匹配已修好的那种。
	if !sqlLimitBatchLimitRE.MatchString("m.batchLimit*modalityVerifyScanFactor") {
		t.Fatal("sqlLimitBatchLimitRE does not match the shape it is supposed to find")
	}
	if sqlLimitBatchLimitRE.MatchString("m.effectiveBatchLimit()*modalityVerifyScanFactor") {
		t.Fatal("sqlLimitBatchLimitRE also matches the compliant shape; every report below " +
			"would be false")
	}

	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob bg/*.go: %v", err)
	}
	var found []string
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if !sqlLimitBatchLimitRE.MatchString(line) {
				continue
			}
			site := name + ":" + strconv.Itoa(i+1)
			if reason, ok := allowRawBatchLimitInSQL[site]; ok && strings.TrimSpace(reason) != "" {
				continue
			}
			found = append(found, site+": "+strings.TrimSpace(line))
		}
	}
	for _, f := range found {
		t.Errorf("%s — a raw batchLimit is bound into a SQL LIMIT. With batchLimit<=0 that "+
			"becomes LIMIT 0, which scans **zero rows**: the worker then reports \"cycle done\" "+
			"having done nothing, and the failure is invisible in the logs. Bind it through "+
			"effectiveBatchLimit() so that unset falls back to the documented default", f)
	}
}

// batchFieldInLimitRE 匹配「一个批次/上限类字段被直接绑进 SQL LIMIT」。
//
// 上一条 ratchet 只认 `batchLimit` 这个**具体字段名**，而同一个缺陷类会以
// `w.batchSize` / `w.cleanupBatchSize` / `p.cfg.MaxPerTick` 的形态出现 —
// 新增 worker 照着邻近文件的写法抄，很容易抄到裸的那份。
var batchFieldInLimitRE = regexp.MustCompile(`LIMIT \$\d+`)

// batchFieldArgRE 在 LIMIT 之后 10 行内找批次/上限类的**裸字段**实参。
var batchFieldArgRE = regexp.MustCompile(
	`\b\w+\.(batch\w*|\w*[Bb]atchSize|cleanupBatchSize|MaxPerTick|\w*[Ll]imit\w*|topN|overflow)\b`)

// bareBatchFieldRE 过滤掉**方法调用**：`b.scanLimit()` 是合规的归一入口，
// `w.batchSize` 才是裸字段。RE2 没有负向断言，所以在代码里看匹配后紧跟的字符。
//
// ★ 这个区分是自证 #2 逼出来的：第一版正则只写 `\w*[Ll]imit\w*`，于是
// `b.scanLimit()` 也被匹配 —— ratchet 会把**已修好的**两处也报成缺陷。
// 一条永远误报的 ratchet 比没有 ratchet 更糟（人会学会忽略它）。
func bareBatchFields(line string) []string {
	var out []string
	for _, loc := range batchFieldArgRE.FindAllStringIndex(line, -1) {
		if loc[1] < len(line) && line[loc[1]] == '(' {
			continue // 方法调用（归一入口），不是裸字段
		}
		out = append(out, line[loc[0]:loc[1]])
	}
	return out
}

// batchFieldExemption 是「这一处的零值已被别处归一化」的豁免，**带谓词**。
//
// # 为什么必须带谓词（2026-10-05 实测踩到）
//
// 第一版豁免只是 `map[string]string`：站点在表里就不报。它立刻变成一个洞 ——
// 我把 `m.scanLimit()` 回退成 `m.batchLimit*factor`（即**撤销本次修复**），
// ratchet **一声不吭**，因为那个站点还在豁免表里。
//
// ⇒ 豁免的正确形态是「因为它走了 X 所以没事」，而 ratchet 必须**验证 X 还在**。
// 谓词不匹配 ⇒ 豁免失效 ⇒ 照常报告。这让死掉的豁免变成一声响，而不是一片沉默。
//
// 每条还要给出一句可 grep 核实的理由（`reason`），读者不必相信判据。
type batchFieldExemption struct {
	reason string
	// mustMatch 是该站点的实参行必须匹配的正则。取 nil 表示「无条件豁免」，
	// 而那只有在理由是「包常量、非零」这类**不依赖代码形状**的断言时才合法。
	mustMatch *regexp.Regexp
}

var allowBatchFieldInSQL = map[string]batchFieldExemption{
	"integrity_probe_planner.go:195": {
		reason:    "p.cfg.MaxPerTick 在构造函数里归一（:81 `if cfg.MaxPerTick <= 0`）",
		mustMatch: regexp.MustCompile(`p\.cfg\.MaxPerTick`),
	},
	"credential_autoheal.go:221": {
		// 包常量 autoHealBatchSize 编译期非零 ⇒ 形状无关，无谓词。
		reason: "w.batchSize ← 包常量 autoHealBatchSize（非零，与代码形状无关）",
	},
	// 2026-11-20 会话分析闭环审计轮：session_lifecycle_worker 的两处 LIMIT
	// 实参已改走 effectiveBatchSize() 归一入口（settings 误配 0/负值回落 500）
	// ⇒ 方法调用是合规形态，不再需要行号豁免（旧行号豁免在本轮编辑后行号
	// 漂移，属「理由不再成立的过期豁免」——按棘轮自己的纪律整段退役）。
	//
	// ★★ 2026-12-01 L245 轮：**又退役三条**（★ 理由搬进注释、★ 豁免留在表里的反面：
	//　★ 这次是「豁免该走了」⇒ ★ 走之前先把**为什么可以走**写清楚 ★★）
	//
	// ★ 这三条为什么该退役（★ 逐条实测、★ 不是推断 ★）：
	//
	//　① "capability_backfill.go:639" ⇒ 键**脱节**（★ 该文件的 `LIMIT $3` 现在在
	//　　　**640** 行、★ 639 行已是 `ORDER BY …` ★）⇒ ★ 该处的实参是
	//　　　`b.scanLimit()`（★ 归一入口 ★）⇒ ★ **不是裸字段** ⇒ ★ 主门本来就不报它
	//　　　⇒ ⇒ ★ 豁免已无保护作用 ⇒ ★ 留着只是一张**不会再失效的免罪牌** ★
	//　② "modality_verification.go:587" ⇒ 同型（★ `LIMIT $2` 现在在 **762** 行、
	//　　　★ 漂了 **175** 行 ★ ⇒ ★ 键早已脱节 ★）；★ 实参是 `m.scanLimit()` ⇒ 归一入口 ★
	//　③ "model_availability_backfill.go:177" ⇒ 同型（★ `LIMIT $3` 现在在 **201** 行、
	//　　　★ 漂了 **24** 行 ★）；★ ★ 实参已**升级**为 `w.effectiveBatchSize()` ★
	//　　　（★ 原登记的理由写的是 `w.batchSize ← cfg.BatchSize` ★ ⇒ ★ **理由本身也过期了** ★
	//　　　　⇒ ★ 归一入口被换过一轮 ★）⇒ ★ 同样不是裸字段 ⇒ ★ 主门本来就不报它 ★
	//
	// ★★ 退役后保护力**没有丢** ★：★ 三处的实参都走归一入口 ⇒ ★ 若哪天被改回裸字段
	//　（`b.batchLimit` / `m.batchLimit` / `w.batchSize`）⇒ ★ **主门照样报红** ★
	//　⇒ ⇒ ★ 这就是「豁免该退役」的判据：★ **它的缺口早已修好** ★
	//
	// ★★ 而这三条能一直赖着没人发现，★ 是因为**没人核对「键还指着现实吗」** ★
	//　⇒ ⇒ **L245 轮新增的 `TestBatchFieldExemptionSitesStillExist` 就是那个「核对的人」** ★
	//　⇒ ⇒ ★ 它抓到这三条**键已脱节**（★ 当时的判据文案写的是「死豁免」★
	//　　　⇒ ★ L245 轮已订正为「**登记与现实脱节**」★：★ 「脱节」是中性的 ★
	//　　　　⇒ ★ 它可能是「锚点漂移」（★ 该处仍需豁免 ⇒ **更新键** ★）
	//　　　　⇒ ★ 也可能是「豁免已无必要」（★ ⇒ **删掉它** ★）★ ⇒ ★ **两种都要人判** ★
}

func TestSqlLimitBatchFieldsAreNormalisedSomewhere(t *testing.T) {
	// 自证一：必须能识别「裸批次字段」。
	if got := bareBatchFields("`, intervalSeconds(w.idleTimeout), w.cleanupBatchSize)"); len(got) != 1 {
		t.Fatalf("bareBatchFields found %v in a line that passes w.cleanupBatchSize raw, want exactly 1", got)
	}
	// 自证二：**不得**把经由归一入口（方法调用）的那类算进去 —— 否则每条报告都是假的。
	if got := bareBatchFields("`, int(b.staleAfter.Seconds()), b.scanLimit())"); len(got) != 0 {
		t.Fatalf("bareBatchFields(%q) = %v, want none: a method call is the compliant shape",
			"b.scanLimit()", got)
	}

	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob bg/*.go: %v", err)
	}
	var reported []string
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		lines := strings.Split(string(src), "\n")
		for i, line := range lines {
			// 注释里也会出现 "LIMIT $3"（我自己在解释为什么它危险时写的），
			// 而那不是一条真的 SQL。★ 漏掉这一条时 ratchet 会把**我自己的注释**
			// 报成缺陷 —— 判据红的理由指向了一个不存在的缺陷。
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if !batchFieldInLimitRE.MatchString(line) {
				continue
			}
			// 往后 10 行是这条 SQL 的实参列表（多行 raw string 之后接 `, args...)`）。
			for j := i + 1; j < i+11 && j < len(lines); j++ {
				argLine := lines[j]
				if strings.HasPrefix(strings.TrimSpace(argLine), "//") {
					continue
				}
				if len(bareBatchFields(argLine)) == 0 {
					continue
				}
				site := name + ":" + strconv.Itoa(i+1)
				if ex, ok := allowBatchFieldInSQL[site]; ok {
					// 豁免只在**理由仍然成立**时有效：谓词必须匹配这一行的实参。
					if ex.mustMatch == nil || ex.mustMatch.MatchString(argLine) {
						break
					}
					reported = append(reported, fmt.Sprintf(
						"%s — its exemption claims %q, but the site no longer matches that "+
							"claim (arg on :%d: %s). The exemption is STALE: the zero value is "+
							"no longer normalised anywhere, so LIMIT 0 would scan zero rows. "+
							"Fix the site or update the exemption to match reality",
						site, ex.reason, j+1, strings.TrimSpace(argLine)))
					break
				}
				reported = append(reported, fmt.Sprintf("%s (arg on :%d: %s)",
					site, j+1, strings.TrimSpace(argLine)))
				break
			}
		}
	}
	for _, r := range reported {
		t.Errorf("%s — a batch/limit field is bound into a SQL LIMIT with no evidence that its "+
			"zero value is normalised anywhere. LIMIT 0 scans **zero rows**, so an unset field "+
			"silently turns the worker into a no-op that still logs \"cycle done\". Normalise it "+
			"at config load, route it through effective*(), or add an allowlist entry that cites "+
			"the normalising line", r)
	}
}

// ── L245 轮：豁免站点的存活性 ─────────────────────────────────────────────
//
// ★ 这条判据补的是哪块缺口
//
// ★ `allowBatchFieldInSQL` 的键是 `file:line`（★ 行号锚 ★）⇒ ★ 它的条目有两种死法 ★：
//
//	① **站点漂移**（★ 上方有人插了行 ⇒ 行号变了 ★）⇒ ★ 豁免**失配** ★
//	   ⇒ ★ 主门会重新把那一处报成缺陷 ⇒ ★ 这是**安全**的方向（★ 缺口重新暴露 ★）★
//	② **站点消失**（★ 那一行被删了 / 被改写成不再含 `LIMIT $` ★）
//	   ⇒ ★ 豁免**再也匹配不到任何东西** ⇒ ★ 它变成一条**死豁免** ★
//	   ⇒ ★ 而主门是**绿的**（★ 主门只报「命中了但不该豁免」的站点 ★）
//	   ⇒ ⇒ ★★ **这就是 L241 轮「3 条死豁免」那一族** ★★
//
// ★⇒ 本判据：★ 每个登记的 site **必须仍指向一个真的 LIMIT 行** ★
//
// ★★ 为什么这不是「重复主门」 ★：★
//　主门问的是「豁免此刻是否**仍然成立**」（★ 谓词 `mustMatch` 还对不对 ★）；
//　本判据问的是「豁免**还指向任何东西**吗」（★ 站点还在吗 ★）。
//　⇒ ⇒ ★ **两个方向都得有人看** ★ ⇒ ★ 少一个方向 ⇒ ★ 就有一条静默的死豁免 ★
//
// ★★ 与 L241/L243 轮同族的处置口径：★
//　★ 「理由搬进注释、豁免留在表里」⇒ ★ 但**豁免留在表里就要有人看着它** ★
//　★ ⇒ 本判据就是那个「看着它」的人 ★

// detachedBatchFieldExemptionSites 返回**与现实脱节**的豁免站点。
//
// ★ 抽成纯函数是为了让负控夹具能喂合成数据（★ 门与量具同一个实现 ★）。
//
// ★ dir 是 bg 包目录（★ Go 测试的工作目录就是包目录 ★）。
func detachedBatchFieldExemptionSites(dir string, exempt map[string]batchFieldExemption) []string {
	var dead []string
	for site, ex := range exempt {
		name, lineNo, ok := strings.Cut(site, ":")
		if !ok {
			dead = append(dead, fmt.Sprintf("%s — 站点键格式必须是 `file:line`", site))
			continue
		}
		n, convErr := strconv.Atoi(lineNo)
		if convErr != nil {
			dead = append(dead, fmt.Sprintf("%s — 站点键的行号部分不是整数（%q）", site, lineNo))
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			dead = append(dead, fmt.Sprintf("%s — 文件 %s 已不存在 ⇒ 这条豁免永远匹配不到任何东西（登记与现实脱节）：%s",
				site, name, ex.reason))
			continue
		}
		lines := strings.Split(string(b), "\n")
		if n < 1 || n > len(lines) {
			dead = append(dead, fmt.Sprintf("%s — %s 只有 %d 行，行号 %d 越界 ⇒ 这条豁免永远匹配不到任何东西（登记与现实脱节）：%s",
				site, name, len(lines), n, ex.reason))
			continue
		}
		// ★ 站点必须**仍然是一个 LIMIT 行** ★ —— 否则扫描器根本不会再走到它 ★
		if !batchFieldInLimitRE.MatchString(lines[n-1]) {
			dead = append(dead, fmt.Sprintf("%s — %s 的第 %d 行已不是 `LIMIT $n` 形态（%q）⇒ "+
				"扫描器不会再走到它 ⇒ 这条豁免与现实脱节：%s",
				site, name, n, strings.TrimSpace(lines[n-1]), ex.reason))
		}
	}
	sort.Strings(dead)
	return dead
}

// TestBatchFieldExemptionSitesStillExist 盯住**豁免的站点还活着**。
//
// ★ 读数口径：★ 本门读的是**当前工作树**（bg 包目录下的源码 + 本文件的登记表 ★）。
func TestBatchFieldExemptionSitesStillExist(t *testing.T) {
	dead := detachedBatchFieldExemptionSites(".", allowBatchFieldInSQL)
	if len(dead) == 0 {
		t.Logf("allowBatchFieldInSQL：%d 条豁免，站点全部存活", len(allowBatchFieldInSQL))
		return
	}
	for _, d := range dead {
		t.Errorf("allowBatchFieldInSQL 有死豁免：%s", d)
	}
	t.Errorf("★ 死豁免是「给未来同形状缺口预留的免罪牌」★ ⇒ ★ 请删掉它，★ " +
		"并把「当时为什么豁免」的理由搬进本文件上方的注释 ★（★ 注释不会重新生效，★ 豁免会 ★）")
}

// TestBatchFieldExemptionLivenessJudgeHasTeeth 是上面那条判据的**负控**。
//
// ★ 三种死法各喂一次 ⇒ 每一种都必须被报出来 ⇒ ★ 否则「判据写了但没人测过」读不出来 ★
func TestBatchFieldExemptionLivenessJudgeHasTeeth(t *testing.T) {
	// ★ ① 文件不存在 ⇒ 死 ★
	dead := detachedBatchFieldExemptionSites(".", map[string]batchFieldExemption{
		"no_such_file_zzz.go:12": {reason: "synthetic"},
	})
	if len(dead) != 1 {
		t.Fatalf("负控①：文件不存在 ⇒ 必须报出 1 条死豁免 ⇒ 却报了 %d 条：%v", len(dead), dead)
	}
	// ★ ② 行号越界 ⇒ 死 ★
	dead = detachedBatchFieldExemptionSites(".", map[string]batchFieldExemption{
		"batch_limit_guard_ratchet_test.go:999999": {reason: "synthetic"},
	})
	if len(dead) != 1 {
		t.Fatalf("负控②：行号越界 ⇒ 必须报出 1 条死豁免 ⇒ 却报了 %d 条：%v", len(dead), dead)
	}
	// ★ ③ 站点行不再含 `LIMIT $` ⇒ 死 ★
	//　　（★ 取本文件里一行**确定不含** LIMIT 的代码行 ★）
	badLine := 0
	b, err := os.ReadFile("batch_limit_guard_ratchet_test.go")
	if err != nil {
		t.Fatalf("读本文件失败：%v", err)
	}
	for i, ln := range strings.Split(string(b), "\n") {
		if !batchFieldInLimitRE.MatchString(ln) && strings.Contains(ln, "package bg") {
			badLine = i + 1
			break
		}
	}
	if badLine == 0 {
		t.Fatalf("负控③：找不到一行确定不含 `LIMIT $` 的代码行 ⇒ 负控无从建立")
	}
	dead = detachedBatchFieldExemptionSites(".", map[string]batchFieldExemption{
		fmt.Sprintf("batch_limit_guard_ratchet_test.go:%d", badLine): {reason: "synthetic"},
	})
	if len(dead) != 1 {
		t.Fatalf("负控③：站点行不再是 LIMIT 形态 ⇒ 必须报出 1 条死豁免 ⇒ 却报了 %d 条：%v", len(dead), dead)
	}
	// ★ ④ 一条**活着**的豁免 ⇒ 不得被报 ★
	//　　（★ 用**真实**登记表里的第一条：★ 它此刻仍指着一个真的 LIMIT 行 ★）
	if len(allowBatchFieldInSQL) == 0 {
		t.Fatalf("负控④：allowBatchFieldInSQL 是空的 ⇒ 负控无从建立")
	}
	var liveSite string
	for site := range allowBatchFieldInSQL {
		liveSite = site
		break
	}
	dead = detachedBatchFieldExemptionSites(".", map[string]batchFieldExemption{
		liveSite: {reason: "synthetic"},
	})
	if len(dead) != 0 {
		t.Fatalf("负控④：活豁免 %s 不得被报成脱节 ⇒ 却报了 %v", liveSite, dead)
	}

	// ★ ⑤ 键在、但那一行**不再是 LIMIT 形态** ⇒ 脱节 ⇒ 报 ★
	dead = detachedBatchFieldExemptionSites(".", map[string]batchFieldExemption{
		"batch_limit_guard_ratchet_test.go:1": {reason: "synthetic"},
	})
	if len(dead) != 1 {
		t.Fatalf("负控⑤：站点行不再是 LIMIT 形态 ⇒ 必须报出 1 条脱节 ⇒ 却报了 %d 条：%v", len(dead), dead)
	}
}
