package ursm_test

// migration_delivery_intent_gate_test.go —— 仓内「**startup 投递意图声明**」的门
// （★ 2026-12-02 L290 轮 ★）
//
// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ `sql/migrations/startup/` 下有一批**带「投递意图后缀」的件**（★ 本轮实测 **9** 条 ★）：
//
//	★ `.sql.skip`（6）／ `.sql.bak.skip`（1）／ `.sql.retired`（2）★
//
// ★ 它们**不是迁移**（★ 按文件名不进 installer 自动序列 ★）⇒ ★ 而是
// ★ 「**这条迁移为什么不自动投递**」的**留痕** ★
// ★ ⇒ ★ **而它们是【为什么这条迁移不投递】的唯一仓内证据** ★★
//
// # ★★ 三条缺口（★ 逐条实测、★ 不是推断 ★）★★
//
// ★ ★★ ① 这些声明件的**字节不在仓内字节真源里** ★★
//
// ★ 字节真源 `scripts/audit/asset/migration-sha-ledger.tsv`（★ L284 轮建立 ★）扫的是
//   **全部 `*.sql`**（★ 实测 1239 行 ★）⇒ ⇒ ★ **`.sql.skip` / `.sql.retired`
//   天然不在其中** ★
// ⇒ ⇒ ★ **这 9 个声明件的字节、★ 至今没有任何一份真源钉住** ★★
//
// ★ ★★ ② 「后缀形态」与「真实语义」脱节、★ 而仓内没有任何册子写下来 ★★
//
// ★ 在役 SSOT（★ 仓外软链 ★）的 `_deploy_migration_retirement_declarations()` 把三种后缀
//   **一视同仁**地收成「退役声明」：
//
//	for f in "$repo_root"/sql/migrations/startup/"${ver}"_*.sql.skip \
//	         "$repo_root"/sql/migrations/startup/"${ver}"_*.sql.bak.skip \
//	         "$repo_root"/sql/migrations/startup/"${ver}"_*.sql.retired; do
//
// ⇒ ⇒ ★ **而本仓这 9 条的真实语义是四种**（★ 见登记册 semantic 列 ★）：
//
//	① `retired` —— ★ **已应用过、后来退役** ⇒ ★ **对账闸的退役分支认它** ★
//	② `withdrawn` —— ★ **迁移被撤销、从未应用** ⇒ ★ 形态上被当退役声明收走、★ 语义上不是 ★
//	③ `manual-only` —— ★ **有意不自动投递、★ 需人工执行** ⇒ ★ 形态上被当退役声明收走 ★
//	④ `never-in-repo` —— ★ **从未入仓、★ 在库直执行** ⇒ ★ checksum 台账登记为占位值 ★
//
// ★ ★★ ③ 在役退役分支的**实际触发面**、★ 比形态看上去窄得多 ★★
//
// ★ 它的账本循环源（★ `_deploy_migration_checksum_reconcile` ★）是：
//
//	SELECT version || '|' || COALESCE(description,'') FROM schema_migrations
//	 WHERE version ~ '^[0-9]+$' AND version::int >= $ledger_reconcile_from
//
// ⇒ ⇒ ★ **两层过滤**（★ 本轮逐环境查库实测 ★）：
//   ① 账本层 `^[0-9]+$` ⇒ ★ **字母后缀版本永不进入退役分支** ★
//     （★ 实测 211 上有 17 个：★ 361b／983b–983r／999a–999e ★）★
//   ② glob 层 `"${ver}"_*.sql.skip` ⇒ ★ **要求数字前缀之后紧跟下划线** ★
// ⇒ ⇒ ★ **实测：★ 211 与 252 的两张账本表里只有 641 与 830 有行** ★
// ⇒ ⇒ ★ **⇒ 真正会走退役分支的、★ 恰好是【形态与语义不一致】的那两条** ★★
//
// # ★★ 本门的判据（★ 纯函数、★ 门与负控共用同一实现 ★）★★
//
// ★ **C1（主判据·双向完备）**：★
//   · 目录里扫到的**每一个**投递意图声明件 ⇒ ★ **必须逐条登记**在册子里 ★
//   · 册子里登记的 ⇒ ★ **磁盘上必须存在**（★ 防陈旧条目 ★）★
//
// ★ **C2（词表 + 理由）**：★ 后缀形态／内容性质／语义分类都必须落在**封闭词表**内 ★
//   ⇒ ⇒ ★ **而且**每条**必须写理由**、★ 且理由不许是空壳 ★
//
// ★ **C3（字节钉住）**：★ 登记册里每条的 sha256 必须与**磁盘实测**一致 ★
//   ⇒ ⇒ ★ **这一条把 9 个声明件的字节补进真源**（★ 缺口 ① 的闭合方式 ★）★
//
// ★ **C4（三项重算）**：★ version 键 ／ 后缀形态 ／ 内容性质 **全部由判据重算** ★
//   ⇒ ⇒ ★ **登记册与事实不可能各说各话** ★
//
// ★ **C5（形态命中重算）**：★ 在役 glob 口径的可达性必须与**判据重算**一致 ★
//
// ★ **C6（账本实测列）**：★ 格式（★ 环境名白名单 ★）＋ **同 version 键自洽** ★
//   ⇒ ⇒ ★ ★ **这一列是人工实测读数、★ 门只判格式与自洽、★ 不判真值** ★★
//   ⇒ ⇒ ★ （★ 真值靠人工查库、★ 复测方法写在登记册头部 ★）★★
//
// ★ **C7（负控）**：★ 判据自检（★ 见文件末 ★）

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ★ 路径常量（★ 工作目录＝包目录 scripts/ursmcheck ★）★★
const (
	deliveryIntentRegistryPath = "migration_delivery_intent_declarations.tsv"
	intentStartupDir           = "../../sql/migrations/startup"
)

// ★ 三套封闭词表（★ 门会逐条校验 ★）★★
const (
	formSkip     = "skip"
	formBakSkip  = "bak_skip"
	formRetired  = "retired"
	natureBody   = "body"
	natureNotice = "notice"

	semanticRetired     = "retired"
	semanticWithdrawn   = "withdrawn"
	semanticManualOnly  = "manual-only"
	semanticNeverInRepo = "never-in-repo"
)

var (
	knownForms     = []string{formSkip, formBakSkip, formRetired}
	knownNatures   = []string{natureBody, natureNotice}
	knownSemantics = []string{
		semanticRetired,
		semanticWithdrawn,
		semanticManualOnly,
		semanticNeverInRepo,
	}
	// ★ 账本实测列允许出现的环境名（★ 本轮实测覆盖 211／252；154／245 本轮不可得 ★）
	knownLedgerEnvs = []string{"211", "252", "154", "245", "local"}
)

// ── 判据本体（★ 纯函数、★ 门与负控共用 ★）────────────────────────────────

// intentDeclarationFormOf 判「一个 startup 目录里的文件名」是不是**投递意图声明件**、
// 以及它是哪一种后缀形态、它的 canonical 名是什么。
//
// ★ ★★ 判据必须与在役 SSOT 的收集口径**逐字对齐** ★★
//
// ★ 在役那份（★ `_deploy_migration_retirement_declarations` ★）收三种后缀：
//
//	*.sql.skip ／ *.sql.bak.skip ／ *.sql.retired
//
// ★ ⇒ ★ 本门用**同一组后缀**、★ 且**长后缀优先**（★ `.sql.bak.skip` 必须先于 `.sql.skip` 判 ★
// ★ ⇒ ★ 否则 `336_x.sql.bak.skip` 会被判成 `.skip`、★ canonical 名会被算错 ★）
func intentDeclarationFormOf(fileName string) (form string, canonical string, ok bool) {
	switch {
	case strings.HasSuffix(fileName, ".sql.bak.skip"):
		return formBakSkip, strings.TrimSuffix(fileName, ".bak.skip"), true
	case strings.HasSuffix(fileName, ".sql.skip"):
		return formSkip, strings.TrimSuffix(fileName, ".skip"), true
	case strings.HasSuffix(fileName, ".sql.retired"):
		return formRetired, strings.TrimSuffix(fileName, ".retired"), true
	}
	return "", "", false
}

// intentDDLRe 是「**内容是迁移 SQL 本体**」的判据。
//
// ★ ★★ 为什么要有这一轴（★ 本轮实测 ★）★★
//
// ★ 9 个声明件里 **7 个是 body**（★ 318b／336×3／338／350／830 ★）
//
//	⇒ ★ **它们的迁移本体【就在仓内】**（★ 只是文件名带后缀、★ 所以既不被 `*.sql`
//	扫进字节真源、★ 也不被 installer 自动投递 ★）★
//
// ★ 而 **2 个是 notice**（★ 619／641 ★）⇒ ★ **迁移本体不在仓内** ★
// ⇒ ⇒ ★ **⇒ 「canonical 不在仓内」这句话、★ 对 9 条不能一概而论** ★★
//
// ★ 判据口径与本轮人工实测用的是**同一条正则**（★ case-insensitive ★）：
//
//	CREATE[[:space:]]+(TABLE|OR REPLACE|UNIQUE|INDEX)
//	| ALTER[[:space:]]+TABLE
//	| DO $$
//	| DROP TABLE
var intentDDLRe = regexp.MustCompile(`(?i)CREATE[[:space:]]+(TABLE|OR REPLACE|UNIQUE|INDEX)|ALTER[[:space:]]+TABLE|DO \$\$|DROP TABLE`)

// intentContentNatureOf 判一个声明件的**内容性质**：★ body（迁移本体）／ notice（说明文本）★。
func intentContentNatureOf(content string) string {
	if intentDDLRe.MatchString(content) {
		return natureBody
	}
	return natureNotice
}

// intentGlobReachability 判「一条声明件的 canonical 名」能不能被在役那份 glob 收集到。
//
// ★ ★★ 口径必须与在役 glob **逐字对齐** ★★
//
// ★ 在役 glob 是 `"${ver}"_*.sql.skip`（★ 及其 `.bak.skip` / `.retired` 两种 ★）
// ⇒ ★ 而 `${ver}` 来自账本循环、★ 那里已经被 `version ~ '^[0-9]+$'` 过滤过 ★
//
//	（★ 实测 211 上有 17 个字母后缀版本、★ 它们永远进不了退役分支 ★）
//
// ⇒ ⇒ ★ **所以 `${ver}` 必为纯数字、★ 且 canonical 必须在它之后紧跟下划线** ★
// ⇒ ⇒ ★ 而 `318b_...` 的第一段是 `318b`、★ **不是纯数字** ⇒ ⇒ **匹配不上** ★★
//
// ★ 返回的 ver 是 canonical 里「第一个下划线之前」的那一段（★ 无论是否纯数字 ★）
// —— ★ 它同时是登记册 version 键列的**重算来源** ★
func intentGlobReachability(canonical string) (ver string, reachable bool) {
	idx := strings.Index(canonical, "_")
	if idx <= 0 {
		return "", false
	}
	prefix := canonical[:idx]
	for i := 0; i < len(prefix); i++ {
		if prefix[i] < '0' || prefix[i] > '9' {
			return prefix, false
		}
	}
	return prefix, true
}

// intentSha256OfFile 读文件并算 sha256。
func intentSha256OfFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ── 登记册读取 ───────────────────────────────────────────────────────────

// intentDeclarationRow 是登记册的一行。
type intentDeclarationRow struct {
	File      string
	Canonical string
	Version   string
	Form      string
	Nature    string
	Semantic  string
	Reachable string
	LedgerEnv string
	SHA256    string
	Reason    string
}

// readIntentRegistry 读投递意图声明登记册。
func readIntentRegistry(t *testing.T) []intentDeclarationRow {
	t.Helper()
	f, err := os.Open(deliveryIntentRegistryPath)
	if err != nil {
		t.Fatalf("读登记册 %s: %v", deliveryIntentRegistryPath, err)
	}
	defer f.Close()
	var rows []intentDeclarationRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 10 {
			t.Errorf("登记册 %s 第 %d 行只有 %d 列（★ 格式：声明件/canonical/version/形态/内容性质/语义/形态命中/账本环境/sha256/理由 ★）",
				deliveryIntentRegistryPath, lineNo, len(fields))
			continue
		}
		rows = append(rows, intentDeclarationRow{
			File:      strings.TrimSpace(fields[0]),
			Canonical: strings.TrimSpace(fields[1]),
			Version:   strings.TrimSpace(fields[2]),
			Form:      strings.TrimSpace(fields[3]),
			Nature:    strings.TrimSpace(fields[4]),
			Semantic:  strings.TrimSpace(fields[5]),
			Reachable: strings.TrimSpace(fields[6]),
			LedgerEnv: strings.TrimSpace(fields[7]),
			SHA256:    strings.TrimSpace(fields[8]),
			Reason:    strings.TrimSpace(fields[9]),
		})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("扫登记册: %v", err)
	}
	return rows
}

// scanDeliveryIntentDeclarations 扫 startup 目录里全部投递意图声明件。
//
// ★ ★★ 判据用**同一个纯函数**（★ intentDeclarationFormOf ★）★ ⇒ ★ 门与量具不会各说各话 ★★
func scanDeliveryIntentDeclarations(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(intentStartupDir)
	if err != nil {
		t.Fatalf("读 %s: %v", intentStartupDir, err)
	}
	out := map[string]string{} // 文件名 → 后缀形态
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if form, _, ok := intentDeclarationFormOf(e.Name()); ok {
			out[e.Name()] = form
		}
	}
	return out
}

// ── C1：主判据（★ 双向完备 ★）────────────────────────────────────────────

// TestDeliveryIntentDeclarationsAreRegisteredBothWays 是本门的主判据：
// ① 目录里扫到的每一个投递意图声明件 ⇒ **必须逐条登记**；
// ② 登记册里登记的 ⇒ **磁盘上必须存在**（★ 防陈旧条目 ★）。
func TestDeliveryIntentDeclarationsAreRegisteredBothWays(t *testing.T) {
	declared := scanDeliveryIntentDeclarations(t)
	rows := readIntentRegistry(t)

	// ★ 量具自检：★ 扫描面不许空 ★
	//   ⇒ ★ 否则「目录里一个声明件都没有」会让 ① 恒绿 ★
	if len(declared) == 0 {
		t.Fatalf("startup 目录里一个投递意图声明件都没扫到 ⇒ 扫描面失效 ⇒ 本门会恒绿")
	}
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有 ⇒ 登记面失效 ⇒ 本门会恒绿",
			deliveryIntentRegistryPath)
	}

	registered := map[string]bool{}
	for _, r := range rows {
		if registered[r.File] {
			t.Errorf("登记册里 %s 登记了两次", r.File)
			continue
		}
		registered[r.File] = true
		// ② 登记的必须在磁盘上存在
		if _, ok := declared[r.File]; !ok {
			t.Errorf("登记册登记了 %s、★ 而 startup 目录里没有这个文件 ⇒ 登记册陈旧\n"+
				"  ★ ⇒ 声明件被删了？★ 那要么把登记册那行删掉、★ 要么把文件放回去 ★\n"+
				"  ★ ⇒ **留着它 ⇒ 登记册说的与磁盘不是一回事** ★", r.File)
		}
	}

	// ① 目录里有、册子里没有 ⇒ 漏登记
	for file := range declared {
		if !registered[file] {
			t.Errorf("startup 目录里的投递意图声明件 %s **没有登记**在 %s 里 ⇒\n"+
				"  ★ ⇒ 它是「这条迁移为什么不自动投递」的**唯一仓内证据**（★ canonical 文件已删 ★）⇒\n"+
				"  ★ ⇒ **不登记 ⇒ 它的语义没人知道、★ 它的字节没人钉住** ⇒\n"+
				"  ★ ⇒ 请在登记册里补一行（★ 内容性质 ＋ 语义分类 ＋ 理由 ＋ sha256 ★）",
				file, deliveryIntentRegistryPath)
		}
	}
	t.Logf("startup 投递意图声明件 %d 条；登记册 %d 条", len(declared), len(rows))
}

// ── C2：词表 + 理由完备 ──────────────────────────────────────────────────

// TestDeliveryIntentVocabulariesAreClosedAndReasonsWritten 钉住三套词表与理由：
// ① 后缀形态／内容性质／语义分类都必须落在**封闭词表**内；
// ② 每条**必须写理由**；③ 理由不许是空壳。
func TestDeliveryIntentVocabulariesAreClosedAndReasonsWritten(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有 ⇒ 登记面失效", deliveryIntentRegistryPath)
	}
	legal := func(vocab []string) map[string]bool {
		m := map[string]bool{}
		for _, v := range vocab {
			m[v] = true
		}
		return m
	}
	legalForms := legal(knownForms)
	legalNatures := legal(knownNatures)
	legalSemantics := legal(knownSemantics)

	for _, r := range rows {
		if !legalForms[r.Form] {
			t.Errorf("登记册里 %s 的后缀形态 %q 不在词表内（★ 合法值：%s ★）",
				r.File, r.Form, strings.Join(knownForms, " / "))
		}
		if !legalNatures[r.Nature] {
			t.Errorf("登记册里 %s 的内容性质 %q 不在词表内（★ 合法值：%s ★）⇒\n"+
				"  ★ ⇒ 「文件里装的是迁移本体还是说明文本」是**两个不同的事实**、★ 必须分开登记 ★",
				r.File, r.Nature, strings.Join(knownNatures, " / "))
		}
		if !legalSemantics[r.Semantic] {
			t.Errorf("登记册里 %s 的语义分类 %q 不在词表内（★ 合法值：%s ★）⇒\n"+
				"  ★ ⇒ 「形态」与「语义」脱节、★ 而这是本门要防的那件事 ⇒\n"+
				"  ★ ⇒ 请给它一个**封闭词表内**的分类 ★",
				r.File, r.Semantic, strings.Join(knownSemantics, " / "))
		}
		if r.Reason == "" {
			t.Errorf("登记册里 %s **没有写理由** ⇒\n"+
				"  ★ ⇒ 登记册不是白名单、★ 是「已认领的债」⇒ ⇒ 每条都要写清它为什么还在 ★", r.File)
			continue
		}
		// ★ 理由不许是空壳（★ 至少要有实质长度 ★）
		if len([]rune(r.Reason)) < 30 {
			t.Errorf("登记册里 %s 的理由只有 %d 个字 ⇒ 太短 ⇒\n"+
				"  ★ ⇒ 理由要能回答「★ 它为什么还在、★ 以及它与对账闸是什么关系 ★」⇒\n"+
				"  ★ ⇒ 请写清楚（★ 不接受「已完成」「同上」这类空壳 ★）",
				r.File, len([]rune(r.Reason)))
		}
	}
}

// ── C3：字节钉住 ─────────────────────────────────────────────────────────

// TestDeliveryIntentDeclarationBytesArePinned 把 9 个声明件的**字节**钉住。
//
// ★ ★★ 这一条闭合的是「【字节真源只扫 *.sql】⇒ 【声明件不在真源里】」那条缺口 ★★
// ⇒ ⇒ ★ 而声明件是【为什么这条迁移不投递】的唯一仓内证据 ⇒ ⇒ ★ **改了它、★ 没有任何门会响** ★★
func TestDeliveryIntentDeclarationBytesArePinned(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有 ⇒ 登记面失效", deliveryIntentRegistryPath)
	}
	for _, r := range rows {
		path := filepath.Join(intentStartupDir, r.File)
		if _, err := os.Stat(path); err != nil {
			// ★ 文件不在 ⇒ 由 C1 的「陈旧条目」那条报 ⇒ 这里不重复报 ★
			continue
		}
		actual := intentSha256OfFile(t, path)
		if actual != r.SHA256 {
			t.Errorf("投递意图声明件 %s 的字节与登记册不符 ⇒\n"+
				"  ★ 登记册：%s\n"+
				"  ★ 磁盘实测：%s\n"+
				"  ★ ⇒ ★ **声明件是【为什么这条迁移不投递】的唯一仓内证据】** ⇒ ⇒ ★ 改它的字节、★ 没有任何门会响 ★\n"+
				"  ★ ⇒ 而本条门现在响了 ⇒ ⇒ ★ 改字节时**必须同步登记册** ★",
				r.File, r.SHA256, actual)
		}
	}
}

// ── C4：三项重算（★ version 键 / 后缀形态 / 内容性质 ★）───────────────────

// TestDeliveryIntentDerivedColumnsMatchJudge 逐条重算登记册的三列派生值。
//
// ★ ★★ 为什么这一条要有牙 ★★
//
// ★ 登记册里写着 version 键、后缀形态、内容性质 ⇒ ★ 而这三项**都能从磁盘重算** ★
// ⇒ ⇒ ★ ⇒ **若登记册写错、★ 这一条会红** ⇒ ⇒ ★ ⇒ **登记册与事实不可能各说各话** ★★
//
// ★ ★★ 内容性质这一列尤其要紧 ★★
//
// ★ 7 个声明件是 body（★ 迁移本体就在文件里 ★）、2 个是 notice（★ 只有说明文本 ★）
// ⇒ ⇒ ★ **把它们混为一谈 ⇒ 就会得出「canonical 不在仓内、★ 声明件是唯一本体」这种
// 对 7 条不成立的结论** ★
func TestDeliveryIntentDerivedColumnsMatchJudge(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有 ⇒ 登记面失效", deliveryIntentRegistryPath)
	}
	for _, r := range rows {
		path := filepath.Join(intentStartupDir, r.File)

		// ① 后缀形态 ＋ canonical
		form, canonical, ok := intentDeclarationFormOf(r.File)
		if !ok {
			t.Errorf("登记册里 %s 已经不是投递意图声明件了（★ 形态判定不通过 ★）⇒\n"+
				"  ★ ⇒ 它的文件名后缀变了？★ 那要么把它从登记册删掉、★ 要么改登记册 ★",
				r.File)
			continue
		}
		if r.Form != form {
			t.Errorf("登记册里 %s 的后缀形态写成 %q、★ 而判据从文件名算出的是 %q",
				r.File, r.Form, form)
		}
		if r.Canonical != canonical {
			t.Errorf("登记册里 %s 的 canonical 写成 %q、★ 而判据算出的是 %q",
				r.File, r.Canonical, canonical)
		}

		// ② version 键（★ 从 canonical 的第一段重算 ★）
		ver, _ := intentGlobReachability(canonical)
		if r.Version != ver {
			t.Errorf("登记册里 %s 的 version 键写成 %q、★ 而判据从 canonical %q 算出的是 %q",
				r.File, r.Version, canonical, ver)
		}

		// ③ 内容性质（★ 读磁盘内容重算 ★）
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("读 %s: %v", path, err)
			continue
		}
		nature := intentContentNatureOf(string(raw))
		if r.Nature != nature {
			t.Errorf("登记册里 %s 的内容性质写成 %q、★ 而判据读磁盘内容算出的是 %q ⇒\n"+
				"  ★ ⇒ 「文件里装的是迁移本体（★ body ★）还是说明文本（★ notice ★）」是**两个事实** ⇒\n"+
				"  ★ ⇒ 而它决定了「★ 这个迁移的字节到底还在不在仓内 ★」",
				r.File, r.Nature, nature)
		}
	}
}

// ── C5：形态命中重算 ─────────────────────────────────────────────────────

// TestDeliveryIntentGlobReachabilityMatchesJudge 逐条核对登记册的「形态命中」。
//
// ★ ★★ 为什么这条要有牙 ★★
//
// ★ 「字母后缀的声明在在役 glob 下收集不到」是本轮实测到的**第三条缺口**
// ⇒ ⇒ ★ 而它**不是**从登记册里读出来的、★ 是**判据重算**出来的 ★
// ⇒ ⇒ ★ ⇒ **若登记册写错、★ 这一条会红** ⇒ ⇒ ★ ⇒ **登记册与事实不可能各说各话** ★★
func TestDeliveryIntentGlobReachabilityMatchesJudge(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有 ⇒ 登记面失效", deliveryIntentRegistryPath)
	}
	for _, r := range rows {
		_, reachable := intentGlobReachability(r.Canonical)
		want := "no"
		if reachable {
			want = "yes"
		}
		if r.Reachable != want {
			t.Errorf("登记册里 %s 的形态命中写成 %q、★ 而判据重算得 %q\n"+
				"  ★ canonical：%s\n"+
				"  ★ ⇒ ★ **在役那份 glob 是 `\"${ver}\"_*.sql.skip` ⇒ ★ 要求数字前缀之后紧跟下划线** ★\n"+
				"  ★ ⇒ ★ **而 `${ver}` 来自账本循环的 `version ~ '^[0-9]+$'` ⇒ ★ 必为纯数字** ★\n"+
				"  ★ ⇒ ★ **字母后缀件（★ 如 `318b_...` ★）匹配不上 ⇒ ⇒ 它在生产侧不参与任何对账分支** ★\n"+
				"  ★ ⇒ ★ 这一列必须**如实写**（★ 不可达就写 no ★）★",
				r.File, r.Reachable, want, r.Canonical)
		}
	}
}

// ── C6：账本实测列（★ 格式 + 自洽、★ 不判真值 ★）─────────────────────────

// TestDeliveryIntentLedgerEnvColumnIsWellFormedAndConsistent 钉住「账本实测环境」列。
//
// ★ ★★ 这一列的性质必须说清楚（★ 否则就成了「门在假装能查生产库」★★
//
// ★ 这一列是**人工实测读数**（★ 本轮实查 211／252 两套生产库 ★）★
// ⇒ ⇒ ★ 门**不判它的真值**（★ 真值要连生产库、★ CI 上做不到 ★）★
// ⇒ ⇒ ★ 门判的是：**① 格式**（★ 环境名在白名单内 ★）＋ **② 自洽**
//
//	（★ 同一个 version 键的多条声明件、★ 命中环境必须一致 ★）★
//
// ⇒ ⇒ ★ ⇒ **「登记册说的」与「上一个人实测的」至少不会互相矛盾** ★
//
// ★ ★★ 「同 version 必须一致」这条、★ 本轮是有牙齿的 ★★
//
// ★ 336 的三条声明件（★ sql／bak_skip／down ★）⇒ ★ 它们指向同一批迁移 ⇒ ★
// ★ 若有人在其中一条上写了「211 命中」、★ 而另一条写 `-` ⇒ ★ **那就是登记册内部矛盾** ★
func TestDeliveryIntentLedgerEnvColumnIsWellFormedAndConsistent(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有 ⇒ 登记面失效", deliveryIntentRegistryPath)
	}
	legal := map[string]bool{}
	for _, e := range knownLedgerEnvs {
		legal[e] = true
	}
	// ★ 同 version 键 ⇒ 命中环境必须一致 ★
	byVersion := map[string]string{}
	for _, r := range rows {
		if r.LedgerEnv == "" {
			t.Errorf("登记册里 %s 的账本实测环境列是空的 ⇒\n"+
				"  ★ ⇒ 不许空着：★ 写 `-`（★ 没有环境有行 ★）或写实测到的环境名 ★\n"+
				"  ★ ⇒ 复测方法写在登记册头部 ★", r.File)
			continue
		}
		if r.LedgerEnv != "-" {
			for _, e := range strings.Split(r.LedgerEnv, ",") {
				e = strings.TrimSpace(e)
				if e == "" {
					t.Errorf("登记册里 %s 的账本实测环境列 %q 里有空项 ⇒ 格式应为 `211,252` 或 `-`",
						r.File, r.LedgerEnv)
					continue
				}
				if !legal[e] {
					t.Errorf("登记册里 %s 的账本实测环境列里有 %q、★ 而它不在白名单内（★ 合法值：%s / `-` ★）",
						r.File, e, strings.Join(knownLedgerEnvs, " / "))
				}
			}
		}
		if prev, ok := byVersion[r.Version]; ok && prev != r.LedgerEnv {
			t.Errorf("登记册里 version %s 的两条声明件账本命中环境不一致（★ %q vs %q ★）⇒\n"+
				"  ★ ⇒ **同一个 version 键、★ 它的账本命中环境只能有一个答案** ⇒ ⇒ 这是登记册内部矛盾 ★\n"+
				"  ★ ⇒ 请重查后统一（★ 复测方法写在登记册头部 ★）",
				r.Version, prev, r.LedgerEnv)
			continue
		}
		byVersion[r.Version] = r.LedgerEnv
	}
}

// ── C7：负控（★ 判据自检 + 格式 ★）───────────────────────────────────────

// TestDeliveryIntentJudgeHasTeeth 是本门的负控臂：★ 判据本身必须能分辨差异 ★。
//
// ★ ★★ 六条对照（★ 每一对都是「★ 一对一错 ★」）★★
//
//	① 形态判定：★ `x.sql.bak.skip` 必须判成 `bak_skip`（★ **不是** `skip` ★）★
//	  ⇒ ★ 否则 canonical 名会被算错（★ `336_x.sql.bak.skip` ⇒ canonical 应是 `336_x.sql` ★）★★
//	② glob 可达性：★ 纯数字件可达、★ 字母后缀件不可达 ★
//	③ glob 可达性：★ 无下划线的名字**不可达**（★ 而**不是**「看起来像数字就可达」★）★
//	④ 形态判定：★ 普通 `.sql` **不是**声明件 ★
//	⑤ 内容性质：★ 含 DDL 的判 body、★ 纯说明文本判 notice ★
//	⑥ 内容性质：★ `DO $$` 与 `CREATE TABLE` 两个判据各自都能触发 body ★
func TestDeliveryIntentJudgeHasTeeth(t *testing.T) {
	cases := []struct {
		name         string
		file         string
		wantForm     string
		wantCanon    string
		wantOK       bool
		wantVer      string
		wantReach    bool
		wantHasUnder bool
	}{
		{
			name: "① 长后缀优先：bak_skip 不许被当成 skip",
			file: "336_x.sql.bak.skip",
			// ★ ⇒ canonical 必须是 `336_x.sql`、★ **不是** `336_x.sql.bak` ★
			wantForm: formBakSkip, wantCanon: "336_x.sql", wantOK: true,
			wantVer: "336", wantReach: true, wantHasUnder: true,
		},
		{
			name:     "①b 普通 skip",
			file:     "336_x.sql.skip",
			wantForm: formSkip, wantCanon: "336_x.sql", wantOK: true,
			wantVer: "336", wantReach: true, wantHasUnder: true,
		},
		{
			name:     "①c retired",
			file:     "619_x.sql.retired",
			wantForm: formRetired, wantCanon: "619_x.sql", wantOK: true,
			wantVer: "619", wantReach: true, wantHasUnder: true,
		},
		{
			name:     "② 字母后缀件不可达",
			file:     "318b_x.sql.skip",
			wantForm: formSkip, wantCanon: "318b_x.sql", wantOK: true,
			wantVer: "318b", wantReach: false, wantHasUnder: true,
		},
		{
			name:     "③ 无下划线的名字不可达",
			file:     "2026-07-13-x.sql.skip",
			wantForm: formSkip, wantCanon: "2026-07-13-x.sql", wantOK: true,
			// ★ ★ 它通篇没有下划线（用的是连字符）⇒ 判不出版本键 ⇒ ver 为空 ★
			wantVer: "", wantReach: false, wantHasUnder: true,
		},
		{
			name:     "④ 普通 .sql 不是声明件",
			file:     "983_request_metrics.sql",
			wantForm: "", wantCanon: "", wantOK: false,
			wantVer: "", wantReach: false, wantHasUnder: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form, canon, ok := intentDeclarationFormOf(tc.file)
			if form != tc.wantForm || canon != tc.wantCanon || ok != tc.wantOK {
				t.Fatalf("intentDeclarationFormOf(%q) = (%q, %q, %v)，want (%q, %q, %v)",
					tc.file, form, canon, ok, tc.wantForm, tc.wantCanon, tc.wantOK)
			}
			if !tc.wantHasUnder {
				return
			}
			ver, reachable := intentGlobReachability(canon)
			if ver != tc.wantVer || reachable != tc.wantReach {
				t.Fatalf("intentGlobReachability(%q) = (%q, %v)，want (%q, %v)",
					canon, ver, reachable, tc.wantVer, tc.wantReach)
			}
		})
	}
}

// TestDeliveryIntentContentNatureJudgeHasTeeth 是内容性质判据的负控臂。
//
// ★ ★★ 六组对照（★ 每一组都是「★ 一对一错 ★」）★★
//
//	① `CREATE TABLE` ⇒ body
//	② `ALTER TABLE` ⇒ body
//	③ `DO $$`（★ PL/pgSQL 块 ★）⇒ body
//	④ `DROP TABLE` ⇒ body
//	⑤ 纯说明文本 ⇒ notice
//	⑥ 大小写不敏感（★ `create table` 小写也要判成 body ★）
func TestDeliveryIntentContentNatureJudgeHasTeeth(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"① CREATE TABLE", "-- x\nCREATE TABLE public.t (id int);\n", natureBody},
		{"② ALTER TABLE", "ALTER TABLE public.t ADD COLUMN c int;\n", natureBody},
		{"③ DO $$ 块", "DO $$\nBEGIN\n  RAISE NOTICE 'x';\nEND $$;\n", natureBody},
		{"④ DROP TABLE", "DROP TABLE public.t;\n", natureBody},
		{"⑤ 纯说明文本", "-- 这是一条退役声明。\n-- 它不是 SQL。\n", natureNotice},
		{"⑥ 大小写不敏感", "create table public.t (id int);\n", natureBody},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := intentContentNatureOf(tc.body)
			if got != tc.want {
				t.Fatalf("intentContentNatureOf(%q) = %q，want %q", tc.body, got, tc.want)
			}
		})
	}
}

// TestDeliveryIntentRegistryColumnsAreSortedAndUnique 钉住登记册的**结构**：
// ① 数据行不许重复；② 第一列必须**按字典序**（★ 便于 diff 读 ★）。
func TestDeliveryIntentRegistryColumnsAreSortedAndUnique(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有", deliveryIntentRegistryPath)
	}
	seen := map[string]bool{}
	var files []string
	for _, r := range rows {
		if seen[r.File] {
			t.Errorf("登记册里 %s 重复登记", r.File)
			continue
		}
		seen[r.File] = true
		files = append(files, r.File)
	}
	sorted := append([]string(nil), files...)
	sort.Strings(sorted)
	for i := range files {
		if files[i] != sorted[i] {
			t.Errorf("登记册的数据行没按字典序排（★ 第 %d 行是 %q、★ 字典序应是 %q ★）⇒\n"+
				"  ★ ⇒ 请排序后重写（★ 便于人 diff ★）", i+1, files[i], sorted[i])
			break
		}
	}
}

// intentSha256HexRe 是登记册里 sha256 列的形态校验用（★ 纯机械 ★）。
var intentSha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// TestDeliveryIntentRegistryShaColumnShape 钉住 sha256 列的**形态**。
//
// ★ ★★ 为什么形态也要钉 ★★
//
// ★ ★ 上一轮 L284 轮的一条教训：★ 「工具的输出形态」与「门期待的形态」一旦不一致 ★
// ★ ⇒ ★ **门会恒红或恒绿、★ 而没有人知道是哪边错了** ⇒ ⇒ ★ **形态本身就是契约** ★★
func TestDeliveryIntentRegistryShaColumnShape(t *testing.T) {
	rows := readIntentRegistry(t)
	if len(rows) == 0 {
		t.Fatalf("登记册 %s 一条数据行都没有", deliveryIntentRegistryPath)
	}
	for _, r := range rows {
		if !intentSha256HexRe.MatchString(r.SHA256) {
			t.Errorf("登记册里 %s 的 sha256 列 %q 不是 64 位小写十六进制 ⇒\n"+
				"  ★ ⇒ 形态不符 ⇒ ★ 请用 `shasum -a 256 <file> | awk '{print $1}'` 的输出形态 ★",
				r.File, r.SHA256)
		}
	}
}
