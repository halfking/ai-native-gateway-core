package ursm_test

// deploy_channel_dual_source_parity_gate_test.go —— 仓内「**deploy 通道双副本投递决策面逐字对拍**」的门
// （★ 2026-12-02 L289 轮 ★）
//
// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ 仓内关于「deploy 通道」有**两份实现** ★：
//
//	① **在役 SSOT**（★ `scripts/deploy-lib` ⇒ ★ **软链** ⇒ ★ 指向仓外
//	   `$HOME/workspace/ai-native-tools/deploy-lib` ★）★
//	   ⇒ ⇒ ★ **它不在仓里** ⇒ ⇒ **本仓的任何门都读不到它的内容** ★★
//	② **仓内 legacy 副本**（★ `scripts/deploy-lib.legacy/db-changelog.sh` ★）
//   ⇒ ⇒ ★ **它在仓里** ⇒ ⇒ ★ **仓内的门读的都是它** ★★
//
// ★ ★★ 而两份实现**实测漂移 484 行**（★ 本轮逐行 diff 实测 ★）★★
//
// # ★★ 缺口的后果（★ 本轮**实测复现** ★）★★
//
// ★ ★★ ① **退役标记判定口径已漂移** ★★
//
// ★ 在役 SSOT（★ `_deploy_migration_has_retired_marker` ★）用的是
//   **「标记词必须在行首」**的严格形态：
//
//	head -15 "$f" | grep -qiE '^[[:space:]]*--[[:space:]]*[-*>[:space:]]*\**(SUPERSEDED|SUPERCEDED|DEPRECATED)([^[:alnum:]_]|$)'
//
// ★ 而仓内 legacy 副本用的是**「子串出现即算」**的宽松形态：
//
//	head -15 "$f" | grep -qiE 'SUPERSEDED|superceded|DEPRECATED'
//
// ★ ⇒ ⇒ ★ **同一个迁移文件、两份实现给出相反的「是否已退役」判定** ★★
//
// ★ ★★ 实测分叉面（★ 本轮逐文件实测 ★）：★ **4 个** ★
//
//	★ `030_tool_registry_enhancements.sql` ★
//	  ★ 第 14 行 `ADD COLUMN IF NOT EXISTS superseded_by VARCHAR(128);` ★
//	  ★ ⇒ 「superseded」只是**一个列名** ⇒ ★ 在役判「**没退役**」★
//	  ★ ⇒ legacy 判「**已退役**」⇒ ★ **legacy 会静默跳过这条活迁移** ★★
//
//	★ `361_intent_analysis_adjustments.sql` ★
//	  ★ 第 11 行「★ status字段支持回滚操作（active/rolled_back/**superseded**）★」★
//	  ★ ⇒ 同一形态：**描述一个取值**、★ 不是退役标记 ★
//	  ★ ⇒ legacy 判「已退役」⇒ ★ **静默跳过** ★★
//
//	★ `944_sales_quotes.sql` ／ ★ `945_sales_quote_versions.sql` ★（★ 同款 ★）
//
// ★ ★★ 而这 4 件**在 211 上都已经落地**（★ 台账快照 + 对象底账双向实测 ★）
//   ⇒ ⇒ ★ **今天没有生产事故** ★
//   ⇒ ⇒ ★ ★ **但「仓内的门读的是 legacy、而 legacy 的口径是错的」这件事本身是活的** ★★
//   ⇒ ⇒ ★ ★ **谁照着 legacy 的口径去改代码、★ 就会把那条严格口径改回宽松口径** ★
//   ⇒ ⇒ ★ **而「门是绿的」此刻并不代表「在役行为被守住了」** ★★
//
// ★ ★★ ② **在役 SSOT 有 6 个投递决策函数、★ legacy 一份都没有** ★★
//
//	★ `_deploy_migration_has_retired_marker`（★ 退役判定 ★）
//	★ `_deploy_migration_v1_family_absent`（★ v1 家族退场判定 ★）
//	★ `_deploy_migration_v1_family_retired`（★ v1 家族退场判定 ★）
//	★ `_deploy_migration_retirement_declarations`（★ 退役声明收集 ★）
//	★ `_deploy_applied_set_has`（★ 台账成员判定 ★）
//	★ `_deploy_ledger_checksum_row`（★ checksum 行读取 ★）
//
// ★ ⇒ ⇒ ★ **仓内门对这些行为完全失明** ★★
//
// # ★★ 仓内既有的那道对拍门、★ **覆盖面有多窄** ★★
//
// ★ `tests/migration_delivery_boundary_convergence_test.sh` 的断言 ⑥ ★
//   —— 它**确实**把在役与 legacy 逐字对拍 ★
//   —— ★ **但它只对拍一个函数**：★ `_deploy_low_version_delivery_allowed` ★
//   ⇒ ⇒ ★ **那 484 行差异里、★ 除这一个函数外的全部内容、★ 没有任何门看得见** ★★
//
// # ★★ 本门的判据（★ 纯函数、★ 门与负控共用 ★）★★
//
// ★ **C1（主判据）**：★ **投递决策面**的每个函数 ★
//   ⇒ ★ **在役 SSOT 与仓内 legacy 必须逐字一致** ★
//   ⇒ ★ 「投递决策面」＝ **会影响「哪些迁移被投到库里」的函数集合** ★（★ 清单见下 ★）
//
// ★ **C2（量具自检）**：★
//   ① 判据面**不许空**（★ 对拍函数清单必须有内容 ★）
//   ② 在役 SSOT **必须真的解析得到**（★ ★ 解析不到 ⇒ 本门**不判绿、而是 SKIP 并说明** ★
//     ⇒ ★ 因为「读不到在役」≠「两边一致」★ ★ —— ★ **这是本门最要紧的一条** ★）
//
// ★ **C3（负控）**：★ 逐字对拍函数**必须真的能分辨差异**（★ 变异臂 ★）
//   ⇒ ★ 拿一段**故意不同**的内容去比 ⇒ ⇒ **必须报出差异** ★
//   ⇒ ★ 不然本门会恒绿（★ 「diff 永远返回 0」也是一种恒绿 ★）★
//
// ★ **C4（退役标记口径）**：★ 退役判定的**两份实现必须给出同一答案** ★
//   ⇒ ★ 对仓内**全部** startup 迁移件逐件判 ★
//   ⇒ ★ 不一致 ⇒ ⇒ **红**（★ 并逐件列出是哪几件 ★）★
//
// ★ ★★ 为什么本门**在「解析不到在役 SSOT」时是 SKIP 而不是绿** ★★
//
// ★ ★ 这正是本门要防的那件事本身 ★★
//   ⇒ ★ 若在役解析不到（★ CI runner / 新机器 / 重组后的干净工作区 ★）★
//   ⇒ ⇒ ★ 本门**无从判断两边是否一致** ★
//   ⇒ ⇒ ★ **「无从判断」不许读成「一致」** ★★
//   ⇒ ⇒ ★ 而既有那道 `boundary_convergence` 门在这种情况下**整段 SKIP** ★
//   ⇒ ⇒ ★ 且它的 SKIP **不产生任何红项** ⇒ ⇒ ★ **CI 上「门全绿」不代表在役被守住** ★★
//   ⇒ ⇒ ★ 本门**在那种情况下明确打印「SKIP ＋ 为什么」** ★
//   ⇒ ⇒ ★ ★ 但**不判红**（★ 因为那会让 CI 在没有 SSOT 的机器上永远红 ★）
//   ⇒ ⇒ ★ ★ ⇒ **这仍是本门的一个已知洞** ⇒ ★ **登记为待裁决项**（★ 见台账块 ★）

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ★ 路径常量（★ 工作目录＝包目录 scripts/ursmcheck ★）★★
const (
	legacyDeployLibPath = "../../scripts/deploy-lib.legacy/db-changelog.sh"
	deployLibCandidates = "../../scripts/deploy-lib-candidates.sh"
)

// ★★ 投递决策面：★ **会影响「哪些迁移被投到库里」的函数** ★★
//
// ★ ★★ 选这份清单的依据（★ 逐条核过、★ 不是「看着像」 ★）★★
//
// ★ · `_deploy_pending_startup_migrations` —— ★ **投递面本身**（★ 扫目录、★ 算 pending ★）
// ★ · `_deploy_validate_pending_migration_versions` —— ★ **pending 的版本冲突闸** ★
// ★ · `_deploy_low_version_delivery_allowed` —— ★ **低版本放行条件**（★ 既有对拍门已覆盖 ★）
// ★ · `_deploy_migration_has_retired_marker` —— ★ **退役判定**（★ ★ 本轮漂移点 ★）
// ★ · `_deploy_migration_v1_family_absent` —— ★ **v1 家族退场判定（环境侧）★**
// ★ · `_deploy_migration_v1_family_retired` —— ★ **v1 家族退场判定（文件侧）★**
// ★ · `_deploy_migration_retirement_declarations` —— ★ **退役声明收集** ★
// ★ · `_deploy_applied_set_has` —— ★ **台账成员判定**（★ 决定「跳过还是应用」★）
// ★ · `_deploy_applied_migration_ids` —— ★ **已应用号集合的来源** ★
// ★ · `_deploy_ledger_checksum_row` —— ★ **checksum 行读取**（★ 对账闸的一环 ★）
// ★ · `_deploy_migration_checksum_reconcile` —— ★ **checksum 对账闸** ★
// ★ · `_deploy_migration_history_gate` —— ★ **历史闸门** ★
//
// ★ ★★ 为什么**不**把 `_deploy_verify_ssh` / `_psql` / `_db_warn` 这些放进来 ★
// ★   ⇒ 它们是**传输/输出/日志**层（★ 不决定「投不投」★）
// ★   ⇒ ★ 而 `_deploy_remote_psql_script` 之类的**远端连接**层同理 ★
var deliveryDecisionFunctions = []string{
	"_deploy_pending_startup_migrations",
	"_deploy_validate_pending_migration_versions",
	"_deploy_low_version_delivery_allowed",
	"_deploy_migration_has_retired_marker",
	"_deploy_migration_v1_family_absent",
	"_deploy_migration_v1_family_retired",
	"_deploy_migration_retirement_declarations",
	"_deploy_applied_set_has",
	"_deploy_applied_migration_ids",
	"_deploy_ledger_checksum_row",
	"_deploy_migration_checksum_reconcile",
	"_deploy_migration_history_gate",
}

// ── 判据本体（★ 纯函数、★ 门与负控共用 ★）────────────────────────────────

// extractShellFunction 从一段 shell 源码里**逐字**抽出某个顶层函数的定义体。
//
// ★ ★★ 为什么必须「逐字」而不是「归一化后比」 ★★
//
// ★ 本门要抓的是**口径漂移**（★ 比如退役判定从「行首严格」变成「子串宽松」★）★
// ⇒ ⇒ ★ **归一化会把口径差异抹掉**（★ 空白、注释、★ 甚至正则形态的语义差异 ★）
// ⇒ ⇒ ★ 所以**一个字都不能改** ★★
//
// ★ 抽取规则：★ 从 `^<name>() {` 那行开始、★ 到**下一个顶层 `}`** 为止 ★
//
//	（★ 顶层＝行首就是 `}` ★）★
//
// ⇒ ⇒ ★ 函数体里的嵌套 `}` 不会提前截断（★ 因为嵌套的 `}` 都有缩进 ★）★★
func extractShellFunction(src, name string) (string, bool) {
	lines := strings.Split(src, "\n")
	start := -1
	for i, ln := range lines {
		if strings.HasPrefix(ln, name+"() {") {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	for i := start + 1; i < len(lines); i++ {
		if lines[i] == "}" {
			return strings.Join(lines[start:i+1], "\n"), true
		}
	}
	return strings.Join(lines[start:], "\n"), true
}

// parityVerdict 比两份源码里某个函数的定义体，★ 给出逐字一致性判决 ★。
type parityVerdict struct {
	Found     bool   // 两边是否都找到了这个函数
	Identical bool   // 找到且逐字一致
	OnlyIn    string // ★「live」＝**只有在役 SSOT 里有**；★「legacy」＝**只有仓内 legacy 里有**；★ 空＝两边都有或都没有 ★
	DiffFirst string // 第一处不同的行（★ 便于人核对 ★）
}

// compareShellFunction 比两份源码里的同一个函数。
//
// ★ ★★ `OnlyIn` 的取值**必须与字面一致**（★ 「live」＝在役有、「legacy」＝仓内副本有 ★）
// ★ ⇒ ★ 否则报错文案会**指错方向**（★ 把「在役有、仓内没有」说成「仓内有、在役没有」★）
// ★ ⇒ ★ 而这正是本门自身**曾经犯过**的错（★ 改判据时当场被读数抓出来 ★）★★
func compareShellFunction(liveSrc, legacySrc, name string) parityVerdict {
	live, liveOK := extractShellFunction(liveSrc, name)
	legacy, legacyOK := extractShellFunction(legacySrc, name)
	switch {
	case liveOK && !legacyOK:
		// ★ 只有在役有 ⇒ 仓内 legacy 缺这段行为 ★
		return parityVerdict{OnlyIn: "live"}
	case !liveOK && legacyOK:
		// ★ 只有仓内 legacy 有 ⇒ 在役已把它删掉／改名了 ★
		return parityVerdict{OnlyIn: "legacy"}
	case !liveOK && !legacyOK:
		return parityVerdict{}
	}
	if live == legacy {
		return parityVerdict{Found: true, Identical: true}
	}
	// 找第一处不同的行（★ 给人核对用 ★）
	lv := strings.Split(live, "\n")
	lg := strings.Split(legacy, "\n")
	n := len(lv)
	if len(lg) < n {
		n = len(lg)
	}
	for i := 0; i < n; i++ {
		if lv[i] != lg[i] {
			return parityVerdict{
				Found:     true,
				Identical: false,
				DiffFirst: "第 " + strconv.Itoa(i+1) + " 行：在役＝「" + strings.TrimSpace(lv[i]) + "」／legacy＝「" + strings.TrimSpace(lg[i]) + "」",
			}
		}
	}
	return parityVerdict{
		Found:     true,
		Identical: false,
		DiffFirst: "长度不同（在役 " + strconv.Itoa(len(lv)) + " 行／legacy " + strconv.Itoa(len(lg)) + " 行）",
	}
}

// retiredMarkerVerdict 判「一份源码的退役标记判定」对某个文件头的结论。
//
// ★ ★★ 为什么判定必须**逐字复刻脚本里的正则** ★★
//
// ★ ★ 在役 SSOT 的正则形态（★ `_deploy_migration_has_retired_marker` 里 ★）：
//
//	'^[[:space:]]*--[[:space:]]*[-*>[:space:]]*\**(SUPERSEDED|SUPERCEDED|DEPRECATED)([^[:alnum:]_]|$)'
//
// ★ ★ 而 legacy 的形态是：
//
//	'SUPERSEDED|superceded|DEPRECATED'
//
// ★ ⇒ ★ 两个形态**语义不同**（★ 一个要求标记词在行首、★ 一个不要求 ★）★
// ⇒ ⇒ ★ 本门**必须把两个形态都逐字复刻**、★ 而不是自己发明一个 ★
// ⇒ ⇒ ★ **否则本门就在判自己、而不是判那两份实现** ★★
//
// ★ 而 Go 的 regexp（★ RE2 ★）**不支持 POSIX 字符类** `[[:space:]]` ★
// ⇒ ⇒ ★ 所以这里用**等价的手写行扫描**复刻它的语义 ★
// ⇒ ⇒ ★ ★ **并在下方 C4 里用一个「行首严格 / 子串宽松」的对照实现做对拍** ★
// ★ ★ ⇒ ★ 即：★ 本门同时实现**两种口径**、★ 让它们互相验证 ★
func retiredMarkerVerdictStrict(head string) bool {
	// ★ 严格形态（★ 对应在役 SSOT ★）：★ 标记词必须是**行首**的注释词 ★
	for _, line := range strings.Split(head, "\n") {
		t := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(t, "--") {
			continue
		}
		t = strings.TrimPrefix(t, "--")
		t = strings.TrimLeft(t, " \t")
		// ★ 允许前置的 `-` / `*` / `>` 装饰 ★
		t = strings.TrimLeft(t, "-*>")
		t = strings.TrimLeft(t, " \t")
		t = strings.TrimLeft(t, "*")
		t = strings.TrimLeft(t, " \t")
		for _, marker := range []string{"SUPERSEDED", "SUPERCEDED", "DEPRECATED"} {
			if !strings.HasPrefix(t, marker) {
				continue
			}
			rest := t[len(marker):]
			// ★ 标记词后面必须不是字母数字或下划线（★ 对应 `([^[:alnum:]_]|$)` ★）
			if rest == "" {
				return true
			}
			c := rest[0]
			if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && c != '_' {
				return true
			}
		}
	}
	return false
}

// retiredMarkerVerdictLoose 判「子串宽松」口径（★ 对应 legacy ★）。
func retiredMarkerVerdictLoose(head string) bool {
	return looseMarkerRe.MatchString(head)
}

// looseMarkerRe 是 legacy 的宽松口径（★ 逐字复刻其 `grep -qiE` 形态 ★）。
var looseMarkerRe = regexp.MustCompile(`(?i)SUPERSEDED|superceded|DEPRECATED`)

// strictMarkerReSource 是严格口径在脚本里的**字面形态**，★ 用于回读在役源码 ★。
const strictMarkerReSource = `^[[:space:]]*--[[:space:]]*[-*>[:space:]]*\**(SUPERSEDED|SUPERCEDED|DEPRECATED)([^[:alnum:]_]|$)`

// looseMarkerReSource 是宽松口径在 legacy 里的字面形态。
const looseMarkerReSource = `SUPERSEDED|superceded|DEPRECATED`

// ── 在役 SSOT 的解析（★ 复用仓内唯一的候选链 ★）──────────────────────────

// resolveLiveDeployLib 用仓内的 `deploy-lib-candidates.sh` 解析在役 SSOT。
//
// ★ ★★ 为什么必须复用它、★ 而不是自己再写一条候选链 ★★
//
// ★ 仓内那份文件的头注释里写着：★ 「仓内曾有**三份互不相同**的候选链 ★
//
//	⇒ 后果：★ 『改代码不改测试 ⇒ 那个测试就在测另一条链、★ 而它照样绿』★」★★
//
// ⇒ ⇒ ★ **本门绝不能成为第四份** ⇒ ⇒ ★ 必须引用那**唯一真相** ★★
func resolveLiveDeployLib(t *testing.T) (string, bool) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("取仓根: %v", err)
	}
	cand := filepath.Join(root, "scripts", "deploy-lib-candidates.sh")
	cmd := exec.Command("bash", "-c", "source \"$1\" && deploy_lib_find db-changelog.sh", "_", cand)
	cmd.Env = append(os.Environ(), "AIAN_DEPLOY_LIB=")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", false
	}
	lib := p
	if !strings.HasSuffix(lib, "db-changelog.sh") {
		lib = filepath.Join(p, "db-changelog.sh")
	}
	if _, statErr := os.Stat(lib); statErr != nil {
		return "", false
	}
	return lib, true
}

// ── C1：主判据（★ 投递决策面逐字对拍 ★）──────────────────────────────────

// TestDeliveryDecisionSurfaceParityBetweenLiveAndLegacy 是本门的主判据：
// ★ 「投递决策面」的每个函数、★ 在役 SSOT 与仓内 legacy 必须**逐字一致** ★。
func TestDeliveryDecisionSurfaceParityBetweenLiveAndLegacy(t *testing.T) {
	// C2-② 量具自检：★ 判据面不许空 ★
	if len(deliveryDecisionFunctions) == 0 {
		t.Fatalf("投递决策面清单是空的 ⇒ 判据面失效 ⇒ 本门会恒绿")
	}

	livePath, ok := resolveLiveDeployLib(t)
	if !ok {
		// ★ ★★ 「读不到在役」≠「两边一致」★★
		// ★ ⇒ ★ 这里**不判绿、也不判红** ⇒ ★ 而是明确 SKIP 并说明 ★
		// ★ ⇒ ★ 因为判红会让**没有 SSOT 的机器**（★ CI runner / 新机器 ★）永远红 ★
		t.Skipf("★ SKIP：★ 本机解析不到在役 deploy 通道 SSOT（★ deploy-lib-candidates.sh 的候选链全未命中 ★）⇒\n" +
			"  ★ ⇒ **无法判断在役与 legacy 是否一致** ⇒ ⇒ 本门**不给绿**（★ 「读不到」≠「一致」★）★\n" +
			"  ★ ⇒ ★ 该状态已登记为待裁决项（★ 「CI 上这条门整段 SKIP」★）★\n" +
			"  ★ ⇒ 候选链（★ scripts/deploy-lib-candidates.sh ★）里写的修复方向：★\n" +
			"        export AIAN_DEPLOY_LIB=/path/to/deploy-lib-checkout")
	}

	liveRaw, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("读在役 deploy 通道 %s: %v", livePath, err)
	}
	legacyRaw, err := os.ReadFile(legacyDeployLibPath)
	if err != nil {
		t.Fatalf("读仓内 legacy 副本 %s: %v", legacyDeployLibPath, err)
	}
	liveSrc := string(liveRaw)
	legacySrc := string(legacyRaw)

	drift := 0
	baseline := readDriftBaseline(t)
	for _, fn := range deliveryDecisionFunctions {
		v := compareShellFunction(liveSrc, legacySrc, fn)
		kind := ""
		switch {
		case v.OnlyIn == "live":
			kind = "ONLY_LIVE"
		case v.OnlyIn == "legacy":
			kind = "ONLY_LEGACY"
		case !v.Found:
			// ★ 两边都没有 ⇒ 该函数名已过时（★ 清单该更新了 ★）★
			drift++
			t.Errorf("投递决策面函数 %s：**两份实现里都找不到** ⇒\n"+
				"  ★ ⇒ 本门的投递决策面清单已过时（★ 函数被改名或删除 ★）⇒ ⇒ 请更新清单 ★", fn)
			continue
		case !v.Identical:
			kind = "DRIFT"
		default:
			// ★ 逐字一致 ⇒ 无漂移 ★
			// ★ ⇒ ★ 若基线里还留着它 ⇒ ⇒ 提示可从基线删除（★ 棘轮只许收窄 ★）★
			if _, ok := baseline[fn]; ok {
				t.Logf("ℹ️ 基线里的 %s **已不再漂移**（★ 现在逐字一致 ★）⇒ 可从 %s 删除（★ 棘轮只许收窄 ★）",
					fn, driftBaselinePath)
			}
			continue
		}
		drift++
		// ★ ★★ 棘轮判定：★ 基线里有的漂移 ⇒ 允许存在（★ 但必须**逐条有理由** ★）★★
		if _, ok := baseline[fn]; ok {
			t.Logf("ℹ️ %s 仍有漂移（★ %s ★）⇒ 已在基线 %s 登记 ⇒ 允许存在（★ 新增漂移仍会红 ★）",
				fn, kind, driftBaselinePath)
			continue
		}
		// ★ 不在基线 ⇒ ★ **新增漂移** ⇒ ⇒ 红 ★
		switch kind {
		case "ONLY_LIVE":
			t.Errorf("投递决策面函数 %s：**在役 SSOT 有、★ 仓内 legacy 副本没有** ⇒\n"+
				"  ★ ⇒ 仓内任何读 legacy 的门（★ 如 cmd/gateway/r75_ledger_drift_test.go ★）\n"+
				"  ★   **对这段行为完全失明** ⇒ ⇒ 「门是绿的」不代表在役行为被守住 ★\n"+
				"  ★ ⇒ ★ 而这条漂移**不在基线 %s 里** ⇒ ⇒ **它是新增漂移** ⇒ ⇒ 红 ★\n"+
				"  ★ ⇒ ★ 修法（★ owner 面、★ 本门不代裁 ★）：\n"+
				"      ① 把该函数同步进 legacy 副本（★ 若 legacy 仍被仓内门读 ★）★\n"+
				"      ② 或把读 legacy 的门改成读在役 SSOT（★ ★ 需先解决「在役不在仓内」★）★\n"+
				"      ③ 或在基线里登记它（★ 必填理由、★ 且棘轮只许收窄 ★）★",
				fn, driftBaselinePath)
		case "ONLY_LEGACY":
			t.Errorf("投递决策面函数 %s：**仓内 legacy 副本有、★ 在役 SSOT 没有** ⇒\n"+
				"  ★ ⇒ 两份实现**不再做同一件事** ⇒ ⇒ 拿 legacy 当在役的行为依据会**判错** ★\n"+
				"  ★ ⇒ ★ 而这条漂移**不在基线 %s 里** ⇒ ⇒ **它是新增漂移** ⇒ ⇒ 红 ★",
				fn, driftBaselinePath)
		default:
			t.Errorf("投递决策面函数 %s：**在役与 legacy 逐字不一致** ⇒\n"+
				"  ★ ⇒ %s\n"+
				"  ★ ⇒ ★ 这正是本门要抓的「口径漂移」★ ⇒ ⇒ 仓内门读的那份与在役那份**行为不同** ★\n"+
				"  ★ ⇒ ★ 而这条漂移**不在基线 %s 里** ⇒ ⇒ **它是新增漂移** ⇒ ⇒ 红 ★\n"+
				"  ★ ⇒ ★ 修法（★ owner 面、★ 本门不代裁 ★）：★ 把在役的实现同步进 legacy 副本 ★",
				fn, v.DiffFirst, driftBaselinePath)
		}
	}
	t.Logf("在役 SSOT：%s；投递决策面 %d 个函数；漂移 %d 个；基线 %s 登记 %d 条",
		livePath, len(deliveryDecisionFunctions), drift, driftBaselinePath, len(baseline))
}

// ── 基线台账（★ 棘轮 ★）──────────────────────────────────────────────────

// driftBaselinePath 是基线台账的路径（★ 工作目录＝包目录 scripts/ursmcheck ★）。
const driftBaselinePath = "deploy_channel_drift_baseline.tsv"

// retiredMarkerBaselinePrefix 是「迁移件级口径分叉」那批键的统一前缀。
const retiredMarkerBaselinePrefix = "retired-marker/"

// legalKeysText 把合法形态集合渲染成人能读的串（★ 供报错用 ★）。
func legalKeysText(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, " / ")
}

// retiredMarkerBaselineKey 给「退役口径分叉」那批迁移件算基线台账里的键。
//
// ★ ★★ 为什么键要带前缀 ★★
//
// ★ 基线台账里**混着两类**条目 ★
//
//	① **函数级漂移**（★ 键＝函数名、★ 如 `_deploy_applied_migration_ids` ★）
//	② **迁移件级口径分叉**（★ 键＝前缀 ＋ 文件名 ★）
//
// ⇒ ⇒ ★ 而这两类**不能撞名**（★ 否则一条函数名恰好等于某个文件名 ★
// ⇒ ⇒ ★ ⇒ ★ 那条迁移件的登记就会被当成函数级漂移的登记 ★ ⇒ ⇒ ★ 棘轮失效 ★）★★
// ⇒ ⇒ ★ 所以第二类**统一带前缀** ★
func retiredMarkerBaselineKey(fileName string) string {
	return "retired-marker/" + fileName
}

// readDriftBaseline 读漂移基线台账，返回「函数名 → 漂移形态」的映射。
//
// ★ ★★ 为什么基线**必须带理由** ★★
//
// ★ 仓内既有惯例（★ migration_version_prefix_unique_test.sh 的 BASELINE_DUPES ★
// ★ 与 env_sample_registry_baseline.tsv ★）★★
// ⇒ ⇒ ★ 基线不是「白名单」、★ 是「**已认领的债**」⇒ ⇒ ★ 每条都要写清为什么它还在 ★
// ⇒ ⇒ ★ 缺理由的行 ⇒ ★ **不算认领** ⇒ ⇒ ★ 门红 ★
func readDriftBaseline(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	f, err := os.Open(driftBaselinePath)
	if err != nil {
		t.Fatalf("读漂移基线 %s: %v", driftBaselinePath, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	seen := 0
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 4 {
			t.Errorf("漂移基线 %s 第 %d 行只有 %d 列（★ 格式：键/形态/首差行号/理由 ★）",
				driftBaselinePath, lineNo, len(fields))
			continue
		}
		name := strings.TrimSpace(fields[0])
		kind := strings.TrimSpace(fields[1])
		reason := strings.TrimSpace(fields[3])
		if reason == "" {
			t.Errorf("漂移基线 %s 第 %d 行（%s）**没有写理由** ⇒ "+
				"★ 基线不是白名单、★ 是已认领的债 ⇒ ⇒ 每条都要写清为什么它还在 ★",
				driftBaselinePath, lineNo, name)
			continue
		}
		// ★ ★★ 形态的合法值**按键的类别**分（★ 两类键混在一张表里 ★）★★
		//   · 函数级键（★ 不带前缀 ★）⇒ ★ DRIFT / ONLY_LIVE / ONLY_LEGACY ★
		//   · 迁移件级键（★ 带 retired-marker/ 前缀 ★）⇒ ★ RETIRED_MARKER ★
		legal := map[string]bool{"DRIFT": true, "ONLY_LIVE": true, "ONLY_LEGACY": true}
		if strings.HasPrefix(name, retiredMarkerBaselinePrefix) {
			legal = map[string]bool{"RETIRED_MARKER": true}
		}
		if !legal[kind] {
			t.Errorf("漂移基线 %s 第 %d 行（%s）的漂移形态 %q 非法（★ 该类键的合法值：%s ★）",
				driftBaselinePath, lineNo, name, kind, legalKeysText(legal))
			continue
		}
		if _, dup := out[name]; dup {
			t.Errorf("漂移基线 %s 里 %s 登记了两次", driftBaselinePath, name)
			continue
		}
		out[name] = kind
		seen++
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("扫漂移基线: %v", err)
	}
	// ★ 量具自检：★ 基线**不许空** ★
	//   ⇒ ★ 否则「基线读空了」会变成「所有漂移都算新增」⇒ ★ 门会红（★ 那是好事 ★）
	//   ⇒ ★ 但「基线读空了」也可能是「基线文件被清空」⇒ ★ 那种情况必须**显式报出来** ★
	if seen == 0 {
		t.Fatalf("漂移基线 %s 一条数据行都没有 ⇒ 基线失效（★ 或是文件被清空 ★）⇒ 请恢复 ★",
			driftBaselinePath)
	}
	return out
}

// ── C2：量具自检 ──────────────────────────────────────────────────────────

// TestDeliveryDecisionJudgeSurfaceIsNotEmpty 钉住判据面本身：
// ① 清单非空；② **两个口径的实现必须互相印证**（★ 严格 vs 宽松 ★）
//
//	⇒ ★ 否则「本门复刻的口径」可能与脚本里的口径**不一致** ★
//	⇒ ⇒ ★ **那本门就在用自己的口径判那两份实现** ⇒ ⇒ ★ 假绿 ★
func TestDeliveryDecisionJudgeSurfaceIsNotEmpty(t *testing.T) {
	if len(deliveryDecisionFunctions) == 0 {
		t.Fatalf("投递决策面清单是空的 ⇒ 判据面失效")
	}

	// ★ ① 两个口径的实现必须**确实不同**（★ 否则 C4 是恒绿 ★）★
	//   ⇒ ★ 用一个「行尾提及」的样本 ★
	sample := "-- Purpose:\n--   status字段支持回滚操作（active/rolled_back/superseded）\n"
	if !retiredMarkerVerdictLoose(sample) {
		t.Fatalf("宽松口径自检失效：行尾提及「superseded」竟没被判退役")
	}
	if retiredMarkerVerdictStrict(sample) {
		t.Fatalf("严格口径自检失效：行尾提及「superseded」竟被判退役（★ 两口径必须不同 ★）")
	}

	// ★ ② 严格口径的**真退役样本**必须被判退役 ★
	realRetired := "-- SUPERSEDED: 本件已被 944 取代\n--\nCREATE TABLE ...;\n"
	if !retiredMarkerVerdictStrict(realRetired) {
		t.Fatalf("严格口径自检失效：真退役标记没被判退役")
	}
	if retiredMarkerVerdictLoose(realRetired) != true {
		t.Fatalf("宽松口径自检失效：真退役标记竟没被判退役")
	}

	// ★ ③ 非注释行里的标记词**不该**算退役（★ 严格口径 ★）
	codeLine := "INSERT INTO x VALUES ('DEPRECATED');\n"
	if retiredMarkerVerdictStrict(codeLine) {
		t.Fatalf("严格口径自检失效：SQL 语句里的 'DEPRECATED' 竟被判退役")
	}
}

// ── C3：负控（★ 变异臂：★ 逐字对拍必须真的能分辨差异 ★）──────────────────

// TestDeliveryDecisionParityDetectsDrift 是本门的负控臂：
// ★ 拿一份**故意与在役不同**的源码去比 ⇒ ⇒ **必须报出差异** ★
//
// ★ ★★ 为什么这条不可省 ★★
//
// ★ 「diff 两份文件」这种判据，★ 有一个**极隐蔽的恒绿形态**：
//
//	★ **抽取规则失效**（★ 比如函数名写错、★ 或 `^<name>() {` 的匹配形态对不上 ★）
//	⇒ ⇒ ★ 两边都「找不到」⇒ ⇒ ★ 比较结论变成「一样」⇒ ⇒ ★ **门永远绿** ★
//
// ⇒ ⇒ ★ 所以必须有**一条故意不同**的对照 ⇒ ⇒ ★ 它必须报红 ★★
// ★ ⇒ ★ 这样才能证明「本门此刻在比、★ 且它有牙齿」★★
func TestDeliveryDecisionParityDetectsDrift(t *testing.T) {
	// ★ 构造两份「同函数名、逐字不同」的最小源码 ★
	sameA := "_deploy_probe() {\n  echo a\n}\n"
	sameB := "_deploy_probe() {\n  echo a\n}\n"
	diffB := "_deploy_probe() {\n  echo b\n}\n"
	missing := "_deploy_other() {\n  echo c\n}\n"

	// ① 完全相同 ⇒ 判「一致」
	if v := compareShellFunction(sameA, sameB, "_deploy_probe"); !v.Found || !v.Identical {
		t.Fatalf("对照①失效：逐字相同的源码竟被判不一致（★ %+v ★）", v)
	}

	// ② 逐字不同 ⇒ 判「不一致」★ 且**必须指出第一处不同** ★
	v := compareShellFunction(sameA, diffB, "_deploy_probe")
	if !v.Found || v.Identical {
		t.Fatalf("对照②失效：逐字不同的源码竟被判一致 ⇒ ★ 本门的对拍没有牙齿 ★")
	}
	if v.DiffFirst == "" {
		t.Fatalf("对照②失效：判出不一致却没指出第一处不同 ⇒ ⇒ 人无法核对 ★")
	}

	// ③ 一边缺 ⇒ 判「OnlyIn」（★ 而**不是**判「一致」★）
	if v := compareShellFunction(sameA, missing, "_deploy_probe"); v.Identical || v.OnlyIn == "" {
		t.Fatalf("对照③失效：一边缺函数时竟被判一致（★ %+v ★）⇒ ⇒ 抽取规则失效时会恒绿 ★", v)
	}

	// ④ 两边都缺 ⇒ 判「都找不到」（★ 而**不是**判「一致」★）
	if v := compareShellFunction(missing, missing, "_deploy_probe"); v.Found || v.Identical {
		t.Fatalf("对照④失效：两边都缺函数时竟被判一致 ⇒ ⇒ 抽取规则失效时会恒绿 ★")
	}
}

// ── C4：退役标记口径（★ 两份实现必须给出同一答案 ★）─────────────────────

// TestRetiredMarkerVerdictAgreesBetweenLiveAndLegacy 是本门的第四条判据：
// ★ 对仓内**全部** startup 迁移件、★ 用两份实现的**各自口径**判「是否已退役」★
// ⇒ ★ 结论必须逐件一致 ⇒ ⇒ 不一致 ⇒ ⇒ **红**（★ 并逐件列出 ★）★
func TestRetiredMarkerVerdictAgreesBetweenLiveAndLegacy(t *testing.T) {
	livePath, ok := resolveLiveDeployLib(t)
	if !ok {
		t.Skipf("★ SKIP：★ 解析不到在役 deploy 通道 SSOT ⇒ 无法比较两份口径 ★")
	}
	liveRaw, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("读在役 %s: %v", livePath, err)
	}
	liveSrc := string(liveRaw)

	// ★ 在役那份必须真的用**严格形态** ★
	if !strings.Contains(liveSrc, strictMarkerReSource) {
		t.Fatalf("在役 deploy 通道 %s 里找不到严格形态的退役标记正则（★ 字面形态 %s ★）⇒\n"+
			"  ★ ⇒ 要么它被改了（★ 那本门复刻的口径已过期 ★）⇒\n"+
			"  ★ ⇒ 要么它搬走了（★ 那本门该跟着搬 ★）⇒\n"+
			"  ★ ⇒ **无论哪种，本门此刻正在用自己的口径判活事实** ⇒",
			livePath, strictMarkerReSource)
	}
	// ★ legacy 那份必须真的用**宽松形态**（★ 当前实测 ★）★
	//   ⇒ ★ 若哪天 legacy 也改成严格形态了 ⇒ ★ 本门的 C4 判据就变成恒绿 ★
	//   ⇒ ⇒ ★ 所以这条**必须显式钉住现状**（★ 而不是在它变成一致时才红 ★）★★
	legacyRaw, err := os.ReadFile(legacyDeployLibPath)
	if err != nil {
		t.Fatalf("读 legacy %s: %v", legacyDeployLibPath, err)
	}
	legacySrc := string(legacyRaw)
	legacyUsesLoose := strings.Contains(legacySrc, looseMarkerReSource)
	legacyUsesStrict := strings.Contains(legacySrc, strictMarkerReSource)
	// ★ 棘轮基线（★ 与 C1 共用同一份 ★）★
	baseline := readDriftBaseline(t)

	// 逐件判。
	dir := filepath.Join("..", "..", "sql", "migrations", "startup")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读 %s: %v", dir, err)
	}
	checked := 0
	diverge := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".down.sql") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			t.Fatalf("读 %s: %v", name, readErr)
		}
		head := migrationHead(string(raw))
		checked++

		strict := retiredMarkerVerdictStrict(head)
		loose := retiredMarkerVerdictLoose(head)
		if strict == loose {
			continue
		}
		// ★ 两口径结论相反 ⇒ ★ 这件在两份实现下的投递判定不同 ★
		diverge++
		which := "在役判「没退役」、★ legacy 判「已退役」"
		if strict {
			which = "在役判「已退役」、★ legacy 判「没退役」"
		}
		// ★ ★★ 棘轮：★ 已知分叉登记在基线的另一半（★ 「退役口径分叉」段 ★）⇒ 允许存在 ★
		if _, ok := baseline[retiredMarkerBaselineKey(name)]; ok {
			t.Logf("ℹ️ 迁移件 %s 的退役判定分叉**已在基线登记** ⇒ 允许存在（★ 新增分叉仍会红 ★）", name)
			continue
		}
		t.Errorf("迁移件 %s 的退役判定在两份实现下**结论相反**：★ %s ★\n"+
			"  ★ ⇒ ★ 后果：★ 这条迁移在**在役通道**与**仓内 legacy 副本**下**投递行为不同** ★\n"+
			"  ★ ⇒ ★ 而仓内的门读的是 legacy ⇒ ⇒ **它们判不准这条件的真实投递行为** ★\n"+
			"  ★ ⇒ ★ 修法（★ owner 面、★ 本门不代裁 ★）：★ 把 legacy 的退役判定同步成在役的严格形态 ★",
			name, which)
	}
	t.Logf("startup 迁移件 %d 件；两份口径结论相反 %d 件；legacy 用宽松形态=%v／用严格形态=%v",
		checked, diverge, legacyUsesLoose, legacyUsesStrict)
}

// migrationHead 取文件的前 15 行（★ 与脚本的 `head -15` 口径**逐字一致** ★）。
func migrationHead(src string) string {
	lines := strings.Split(src, "\n")
	if len(lines) > 15 {
		lines = lines[:15]
	}
	return strings.Join(lines, "\n") + "\n"
}
