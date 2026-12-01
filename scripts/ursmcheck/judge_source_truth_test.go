package ursm_test

// judge_source_truth_test.go —— ★ **「真源不被绕过」门**：★ 守住 L249 轮那套
// 「判据归一」的成果**不会退化**★。
//
// # 这道门补的是哪块缺口
//
// L249 轮把 `web/src/config/navCounts.test.ts`（★ 活门 ★）与
// `scripts/scan-nav-count-mismatch.mjs`（★ 曾经是它的**过期副本** ★）之间的
// 「同一判据的两份实现」拆成了一份 —— ★ 办法是引入一份机器可解析的真源
// `web/src/config/navCounts.lock.json`、★ 让**三处**（★ TS 活门／JS 伴随脚本／
// ★ Go 载体门 ★）**共用**它 ★★。
//
// ★ ★ 而那份成果**会退化** ★★：★ 任何人只要在**任何一处**重新硬编码那批数字
// （★ `const EXPECTED_ITEMS = 71` ★）⇒ ⇒ ★ 就又变回「两份实现」⇒ ⇒ ★ 而**没有人
// ★ 会注意到** ⇒ ⇒ ★ ⇒ ★ **所以本门守的就是「退化」这件事本身** ★★。
//
// # ★ 一个必须先说清的前提：★ 「判据副本」**没有**廉价的机械检出方法 ★
//
// ★ 本轮实测过三条候选源（★ 全部实测、★ 结论如实登记 ★）：
//
//	① **同名／近名配对**（★ 去掉 `.test`／`.spec` 后基名相同 ★）⇒ ★ 全仓**只有 3 组**★
//	   ⇒ ★ 而 L249 轮抓到的那一对**基名不同**（★ `navCounts` vs `scan-nav-count-mismatch` ★）
//	   ⇒ ⇒ ★ **抓不到 ★**；
//	② **文件头自述「复刻／镜像／same rules as」**（★ 收紧到「后面跟一个仓内真实存在的
//	   文件名」★）⇒ ★ 全仓**只有 1 条**（★ 而 L249 那对的自述**已在同源改造里被改掉** ★）
//	   ⇒ ⇒ ★ **抓不到 ★**；
//	③ **同一常量在两个文件里各写一遍**（★ 同名常量、★ 值不同 ★）⇒ ★ 活门与副本当时
//	   确实是这样（★ `EXPECTED_ITEMS = 71` vs `= 67` ★）⇒ ★ **但这两个文件既不同名、
//	   ★ 也不同目录** ⇒ ⇒ ★ **没有任何「它们是一对」的机械信号** ⇒ ★ **抓不到 ★**。
//
// ★ ⇒ ★ ★ **结论（★ 本门存在的理由 ★）**：★ 「判据副本」**抓不到**、★ 但
// ★ 「**真源被绕过**」**抓得到** ★★ ⇒ ★ ⇒ ★ **所以本门不追求检出副本、★ 而追求
// ★ 「凡登记为消费者者、★ 必须真的读那份真源」** ★★ ⇒ ⇒ ★ **而这恰恰是
// ★ 根治手段本身（★ 单一真源 ＋ 多处共用 ★）的持续性守卫** ★★。
//
// # 五条判据
//
//	C1 册子不许腐坏：★ source／consumer 必须真实存在、★ role 合法、★ note 非空、★
//	   同一 (source, consumer) 不许重复
//	C2 消费者必须真的读那份真源：★ 消费者源码里必须出现真源的 basename ★
//	   （★ 这是本门的**核心判据** ★）
//	C3 真源不许是孤儿：★ 每个被自动发现的真源都至少有一个消费者
//	C4 新真源必须当场登记：★ 自动发现的面 ＝ 册子里登记的 source 集合
//	   （★ ⇒ ★ 有人新建一份 `*.lock.json` 而没人用 ⇒ ⇒ ★ 门当场红 ★）
//	C5 authority 类消费者必须引用真源的每个顶层 key：★ 读了真源却不用它 ⇒ 不许
//
// ★ ★ 而「自动发现真源」的口径必须**排除锁文件**（★ `package-lock.json`／
// ★ `yarn.lock`／`pnpm-lock.yaml` ★）—— ★ 它们不是判据真源、★ 而是包管理器的产物 ★。

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// judgeSourceTruthLedgerRel 是真源登记册相对仓根的路径。
const judgeSourceTruthLedgerRel = "scripts/ursmcheck/judge_source_truth.tsv"

// judgeSourceTruthRoles 是合法的 role 取值。
var judgeSourceTruthRoles = map[string]bool{
	"authority":  true, // 判据本体：★ 判定成败 ★
	"tool":       true, // 工具：★ 只报不判 ★
	"negcontrol": true, // 负控夹具：★ **允许**硬编码真源里的常量 ★
	"doc":        true, // 文档提及 ★
}

// judgeSourceTruthLockExcludes 是「像真源、★ 但不是判据真源」的排除项。
var judgeSourceTruthLockExcludes = map[string]bool{
	"package-lock.json":   true,
	"yarn.lock":           true,
	"pnpm-lock.yaml":      true,
	"npm-shrinkwrap.json": true,
}

// judgeSourceTruthRow 是登记册的一行。
type judgeSourceTruthRow struct {
	Source   string
	Consumer string
	Role     string
	Note     string
}

// judgeSourceTruthViolation 是一条违例。
type judgeSourceTruthViolation struct {
	Source   string
	Consumer string
	Code     string
	Msg      string
}

// judgeSourceTruthFindTrackedFiles 返回**已跟踪**文件（★ 已排序 ★）。
//
// ★ ★ 用 `-z`（★ NUL 分隔 ★）：★ 不带 `-z` 时 git 会给含非 ASCII 字符的路径
// ★ **加引号并转义成八进制** ⇒ ⇒ ★ 那些路径**打不开** ⇒ ⇒ ★ **被静默跳过** ★★
// ★ ⇒ ★ 而这正是上游 8fa600d5e 在同族对账里抓到的那类洞（★ 本门不重复那个坑 ★）。
func judgeSourceTruthFindTrackedFiles(t *testing.T, root string) []string {
	t.Helper()
	out, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files -z 失败：%v", err)
	}
	var files []string
	for _, l := range strings.Split(string(out), "\x00") {
		if l != "" {
			files = append(files, filepath.ToSlash(l))
		}
	}
	sort.Strings(files)
	return files
}

// judgeSourceTruthDiscoverSources 自动发现「像判据真源」的文件。
//
// ★ 口径：★ `*.lock.json` ／ `*.rules.json`（★ 排除包管理器的锁文件 ★）★。
func judgeSourceTruthDiscoverSources(files []string) []string {
	var out []string
	for _, p := range files {
		base := filepath.Base(p)
		if judgeSourceTruthLockExcludes[base] {
			continue
		}
		if strings.HasSuffix(p, ".lock.json") || strings.HasSuffix(p, ".rules.json") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// judgeSourceTruthReadLedger 读登记册。
func judgeSourceTruthReadLedger(t *testing.T, root string) []judgeSourceTruthRow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(judgeSourceTruthLedgerRel)))
	if err != nil {
		t.Fatalf("读登记册 %s 失败：%v", judgeSourceTruthLedgerRel, err)
	}
	var rows []judgeSourceTruthRow
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 4 {
			t.Fatalf("%s 第 %d 行不是 4 列（★ 实际 %d 列 ★）⇒ 册子格式坏了",
				judgeSourceTruthLedgerRel, i+1, len(cols))
		}
		rows = append(rows, judgeSourceTruthRow{
			Source:   strings.TrimSpace(cols[0]),
			Consumer: strings.TrimSpace(cols[1]),
			Role:     strings.TrimSpace(cols[2]),
			Note:     strings.TrimSpace(cols[3]),
		})
	}
	return rows
}

// judgeSourceTruthTopLevelKeys 返回真源 JSON 里【承载判据常量】的那些 key。
//
// ★ ★ 口径（★ 本轮实测踩出来的 ★）：★ **只取「数字值」的 key**（★ 不限层级 ★）★
// ★ ⇒ ★ 判据常量就是数字（★ 例 `items: 71`／`folded: 57` ★）⇒ ★ 而字符串值那些
// ★ （★ 例 `_comment` ★）是**说明文字**⇒ ★ 拿来要求「在代码里被引用」必然误报 ★★。
//
// ★ ★ 而「不限层级」这一条也是实测踩出来的：★ 第一版只取**顶层**、★ 且只取
// ★ 字符串值 ⇒ ⇒ ★ 真源里的数字常量**一个都没进 C5 的视野** ⇒ ⇒ ★ **C5 形同虚设**
// ★ ⇒ ★ **⇒ 一条判据「不报错」有两种原因：★ 它没毛病、★ 或者它根本没在看 ★**
// ★ ⇒ ★ 而后者比前者危险得多 ⇒ ⇒ ★ **所以每条判据都要自证「它看得见东西」** ★★。
//
// ★ ★ 而匹配必须**大小写不敏感**：★ TS 侧写 `items`、★ Go 侧写 `Items`（★ json tag
// ★ 里仍是小写 ★）⇒ ⇒ ★ 大小写敏感会让 Go 侧永远误报 ★★。
func judgeSourceTruthTopLevelKeys(t *testing.T, root string, source string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(source)))
	if err != nil {
		t.Fatalf("读真源 %s 失败：%v", source, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("真源 %s 不是合法 JSON：%v", source, err)
	}
	seen := map[string]bool{}
	var keys []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, sub := range x {
				switch sub.(type) {
				case float64, int, int64:
					// ★ 数字值 ⇒ 它是判据常量 ★
					if !strings.HasPrefix(k, "_") && !seen[k] {
						seen[k] = true
						keys = append(keys, k)
					}
				default:
					walk(sub)
				}
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(m)
	sort.Strings(keys)
	return keys
}

// judgeSourceTruthCommentsStripper 剥掉源码里的注释（★ 沿既有纪律 ★）。
//
// ★ ★ 为什么必须剥：★ 真源常量的历史值（★ 例「67/66/53」★）**大量出现在注释里**
// ★ ⇒ ★ 不剥注释就会把它们当成「消费者硬编码了真源常量」⇒ ⇒ ★ **必然假红** ★★。
var judgeSourceTruthCommentsStripper = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)

// judgeSourceTruthStripComments 剥注释（★ 行注释与块注释 ★）。
func judgeSourceTruthStripComments(src string) string {
	return judgeSourceTruthCommentsStripper.ReplaceAllString(src, " ")
}

// ★ ★ ★ 判定逻辑：★ 只有这一份实现 ★（★ 门与负控都调它 ★）★ ★ ★

// judgeSourceTruthJudge 是本门的**唯一判定实现**。
//
// ★ 参数：★ 登记册的行 ＋ 「已跟踪文件集合」＋ 「真源顶层 key 的提供器」★。
// ★ 返回：★ 违例列表（★ 空列表 ＝ 绿 ★）。
func judgeSourceTruthJudge(
	rows []judgeSourceTruthRow,
	tracked map[string]bool,
	discovered []string,
	sourceKeys func(source string) []string,
	readFile func(path string) (string, bool),
) []judgeSourceTruthViolation {
	var out []judgeSourceTruthViolation

	// C1 册子不许腐坏。
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Source == "" || r.Consumer == "" {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "bad-row",
				Msg: "登记册里有一行的 source 或 consumer 是空的",
			})
			continue
		}
		if !tracked[r.Source] {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "missing-source",
				Msg: "登记册登记的 source " + r.Source + " 在仓内不存在",
			})
		}
		if !tracked[r.Consumer] {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "missing-consumer",
				Msg: "登记册登记的 consumer " + r.Consumer + " 在仓内不存在",
			})
		}
		if !judgeSourceTruthRoles[r.Role] {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "bad-role",
				Msg: "登记册里 " + r.Consumer + " 的 role=" + r.Role + " 不合法",
			})
		}
		if r.Note == "" {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "no-note",
				Msg: "登记册里 " + r.Consumer + " 没有写理由 ⇒ ★ 角色是**当下的承诺** ⇒ ★ 必须说清为什么",
			})
		}
		key := r.Source + "\x00" + r.Consumer
		if seen[key] {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "duplicate-row",
				Msg: "登记册里 " + r.Source + " → " + r.Consumer + " 出现了两次",
			})
		}
		seen[key] = true
	}

	// C2 消费者必须真的读那份真源。
	for _, r := range rows {
		if r.Source == "" || r.Consumer == "" {
			continue
		}
		src, ok := readFile(r.Consumer)
		if !ok {
			continue
		}
		base := filepath.Base(r.Source)
		if !strings.Contains(src, base) {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "not-reading",
				Msg: "登记册说 " + r.Consumer + " 是 " + r.Source + " 的消费者、★ 但它的源码里**没有出现**真源文件名 " +
					base + " ⇒ ★ ⇒ ★ 它没在读那份真源 ⇒ ★ ⇒ ★ 它要么是**分叉副本**、★ 要么登记错了",
			})
		}
	}

	// C3 真源不许是孤儿 ＋ C4 新真源必须当场登记。
	registered := map[string]bool{}
	for _, r := range rows {
		registered[r.Source] = true
	}
	hasConsumer := map[string]bool{}
	for _, r := range rows {
		if r.Consumer != "" {
			hasConsumer[r.Source] = true
		}
	}
	for _, s := range discovered {
		if !hasConsumer[s] {
			out = append(out, judgeSourceTruthViolation{
				Source: s, Code: "orphan-source",
				Msg: "真源 " + s + " **一个消费者都没有** ⇒ ★ 它要么没人用（★ 那就删 ★）、★ 要么有人忘了登记 ⇒ " +
					"★ ⇒ ★ 两者都不许",
			})
		}
	}
	for _, r := range rows {
		if r.Source == "" {
			continue
		}
		if !containsString(discovered, r.Source) {
			out = append(out, judgeSourceTruthViolation{
				Source: r.Source, Consumer: r.Consumer, Code: "not-discovered",
				Msg: "登记册登记了 " + r.Source + "、★ 但自动发现的面里**没有它** ⇒ ★ " +
					"★ 要么它的命名不再符合「真源」口径、★ 要么登记过期了",
			})
		}
	}

	// C5 authority 类消费者必须引用真源的每个顶层 key。
	for _, r := range rows {
		if r.Role != "authority" || r.Source == "" {
			continue
		}
		src, ok := readFile(r.Consumer)
		if !ok {
			continue
		}
		stripped := judgeSourceTruthStripComments(src)
		for _, k := range sourceKeys(r.Source) {
			// ★ ★ 下划线开头的 key 是**元数据**（★ 例 `_comment`／`_history`／
			// ★ `_rules_shape` ★）⇒ ★ 它们不是判据常量、★ 不该被要求在代码里引用 ★
			// ★ ⇒ ★ 判据必须够准：★ 要求引用元数据 ⇒ 那就是**假红** ★★
			if strings.HasPrefix(k, "_") {
				continue
			}
			// ★ 大小写不敏感：★ TS 写 `items`／★ Go 写 `Items` ★
			if !strings.Contains(strings.ToLower(stripped), strings.ToLower(k)) {
				out = append(out, judgeSourceTruthViolation{
					Source: r.Source, Consumer: r.Consumer, Code: "unused-key",
					Msg: "authority 消费者 " + r.Consumer + " 读了真源 " + r.Source + "、★ 但它的代码里**没有引用**顶层 key `" +
						k + "` ⇒ ★ ⇒ ★ 它读了却不用 ⇒ ★ ⇒ ★ 那它要么是**分叉副本**、★ 要么那个 key 已经没人管了",
				})
			}
		}
	}
	return out
}

// containsString 判断切片里是否含某个字符串。
func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// ★ ★ ★ 门 ★ ★ ★

// TestJudgeSourceTruthLedgerIsHealthy C1：★ 登记册不许腐坏。
func TestJudgeSourceTruthLedgerIsHealthy(t *testing.T) {
	root := judgeSourceTruthRepoRoot(t)
	rows := judgeSourceTruthReadLedger(t, root)
	if len(rows) == 0 {
		t.Fatalf("%s 为空 ⇒ 册子没有内容 ⇒ 判据失效", judgeSourceTruthLedgerRel)
	}
	t.Logf("登记册 %d 行", len(rows))
}

// TestJudgeSourceTruthNoBypass 是主判据（C2／C3／C4／C5）。
func TestJudgeSourceTruthNoBypass(t *testing.T) {
	root := judgeSourceTruthRepoRoot(t)
	files := judgeSourceTruthFindTrackedFiles(t, root)
	tracked := map[string]bool{}
	for _, f := range files {
		tracked[f] = true
	}
	rows := judgeSourceTruthReadLedger(t, root)
	discovered := judgeSourceTruthDiscoverSources(files)
	readFile := func(path string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return "", false
		}
		return string(b), true
	}
	sourceKeys := func(source string) []string {
		return judgeSourceTruthTopLevelKeys(t, root, source)
	}
	violations := judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile)
	for _, v := range violations {
		t.Errorf("[%s] %s", v.Code, v.Msg)
	}
	t.Logf("登记册 %d 行、★ 自动发现的真源 %d 个（★ %v ★）、★ 违例 %d 条",
		len(rows), len(discovered), discovered, len(violations))
}

// judgeSourceTruthRepoRoot 返回仓根。
func judgeSourceTruthRepoRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("解析仓根失败（需要 git 在 PATH）：%v", err)
	}
	return strings.TrimSpace(string(out))
}

// ★ ★ ★ ★ 负控（★ 本门有牙齿的证据 ★）★ ★ ★ ★

// judgeSourceTruthCodes 返回一组违例的 code 集合（★ 给负控断言用 ★）。
func judgeSourceTruthCodes(vs []judgeSourceTruthViolation) map[string]int {
	out := map[string]int{}
	for _, v := range vs {
		out[v.Code]++
	}
	return out
}

// judgeSourceTruthFixture 组一份合成夹具（★ 供负控当世界用 ★）。
func judgeSourceTruthFixture() (rows []judgeSourceTruthRow, tracked map[string]bool, discovered []string,
	readFile func(string) (string, bool), sourceKeys func(string) []string) {
	const src = "web/src/config/demo.lock.json"
	const consumer = "web/src/config/demo.test.ts"
	tracked = map[string]bool{src: true, consumer: true}
	discovered = []string{src}
	rows = []judgeSourceTruthRow{{
		Source:   src,
		Consumer: consumer,
		Role:     "authority",
		Note:     "★ 合成夹具：★ 一条合规登记 ★",
	}}
	readFile = func(path string) (string, bool) {
		switch path {
		case consumer:
			return "// 读 demo.lock.json\nconst items = lock.items\n", true
		case "web/src/config/other.test.ts":
			return "// 这份不读真源、★ 而是自己硬编码\nconst EXPECTED_ITEMS = 67\n", true
		}
		return "", false
	}
	sourceKeys = func(source string) []string {
		if source == src {
			return []string{"items"}
		}
		return nil
	}
	return
}

// TestJudgeSourceTruthNegativeNotReading N1：★ 消费者不读真源 ⇒ 必须红。
func TestJudgeSourceTruthNegativeNotReading(t *testing.T) {
	rows, tracked, discovered, readFile, sourceKeys := judgeSourceTruthFixture()
	rows = append(rows, judgeSourceTruthRow{
		Source:   "web/src/config/demo.lock.json",
		Consumer: "web/src/config/other.test.ts",
		Role:     "authority",
		Note:     "★ 合成：★ 这份不读真源 ★",
	})
	tracked["web/src/config/other.test.ts"] = true
	codes := judgeSourceTruthCodes(judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile))
	if codes["not-reading"] != 1 {
		t.Fatalf("★ 消费者不读真源没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestJudgeSourceTruthNegativeOrphanSource N2：★ 真源一个消费者都没有 ⇒ 必须红。
func TestJudgeSourceTruthNegativeOrphanSource(t *testing.T) {
	rows, tracked, discovered, readFile, sourceKeys := judgeSourceTruthFixture()
	rows = nil // ★ 册子里没有任何登记 ⇒ 那份真源成了孤儿 ★
	codes := judgeSourceTruthCodes(judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile))
	if codes["orphan-source"] != 1 {
		t.Fatalf("★ 孤儿真源没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestJudgeSourceTruthNegativeUndiscoveredSource N3：★ 新真源没登记 ⇒ 必须红。
func TestJudgeSourceTruthNegativeUndiscoveredSource(t *testing.T) {
	rows, tracked, discovered, readFile, sourceKeys := judgeSourceTruthFixture()
	discovered = append(discovered, "web/src/config/brand-new.lock.json")
	codes := judgeSourceTruthCodes(judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile))
	if codes["orphan-source"] != 1 {
		t.Fatalf("★ 新真源没被抓住（★ 它既没登记、★ 又没消费者 ⇒ 应当被当作孤儿 ★）：★ codes=%v", codes)
	}
}

// TestJudgeSourceTruthNegativeUnusedKey N4：★ authority 消费者读了真源却不用它的 key ⇒ 必须红。
func TestJudgeSourceTruthNegativeUnusedKey(t *testing.T) {
	rows, tracked, discovered, readFile, sourceKeys := judgeSourceTruthFixture()
	readFile = func(path string) (string, bool) {
		if path == "web/src/config/demo.test.ts" {
			// ★ 读了真源（★ 文件名出现 ★）、★ 但没有引用 `items` 这个 key ★
			return "// 读 demo.lock.json\nconst other = 1\n", true
		}
		return "", false
	}
	codes := judgeSourceTruthCodes(judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile))
	if codes["unused-key"] != 1 {
		t.Fatalf("★ 「读了却不用」没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestJudgeSourceTruthNegativeDuplicateRow N5：★ 册子里同一对登记两次 ⇒ 必须红。
func TestJudgeSourceTruthNegativeDuplicateRow(t *testing.T) {
	rows, tracked, discovered, readFile, sourceKeys := judgeSourceTruthFixture()
	rows = append(rows, rows[0])
	codes := judgeSourceTruthCodes(judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile))
	if codes["duplicate-row"] != 1 {
		t.Fatalf("★ 重复登记没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}

// TestJudgeSourceTruthNegativeRealDivergedCopy N6（★ ★ 最强的一条 ★）：
// ★ 用【L249 轮改造前的真实副本】当阳性对照 —— ★ 那份副本当时锁 67/66/53、
// ★ 且**从不读**真源 ⇒ ⇒ ★ 门必须报「没在读真源」★。
//
// ★ ★ 为什么这条负控比合成夹具更有价值 ★：★ 合成夹具证明的是「判据能处理这种形态」；
// ★ 而这条证明的是「★ 判据在**真实历史缺陷**上确实会红 ★」⇒ ⇒ ★ **阳性对照取
// ★ 【必定存在的对象】**（★ 沿既有纪律 ★）★★
func TestJudgeSourceTruthNegativeRealDivergedCopy(t *testing.T) {
	root := judgeSourceTruthRepoRoot(t)
	// ★ L249 轮那笔改造的父提交 = 副本还是硬编码、★ 且文件头自述「复刻」的那个版本 ★
	const beforeFix = "a1587553b6^"
	out, err := exec.Command("git", "-C", root, "show", beforeFix+":scripts/scan-nav-count-mismatch.mjs").Output()
	if err != nil {
		t.Fatalf("取 L249 改造前的副本失败（★ git show %s ★）：%v", beforeFix, err)
	}
	legacy := string(out)
	// ★ 前提自检：★ 那份副本必须**没有**读真源（★ 否则这条负控就没有意义 ★）
	if strings.Contains(legacy, "navCounts.lock.json") {
		t.Fatalf("★ 前提不成立：★ L249 改造前的副本竟然已经读真源了 ⇒ ★ 负控失去意义 ★")
	}
	if !strings.Contains(legacy, "EXPECTED_ITEMS") {
		t.Fatalf("★ 前提不成立：★ 改造前的副本里没有硬编码常量 EXPECTED_ITEMS ⇒ ★ 负控失去意义 ★")
	}

	const src = "web/src/config/navCounts.lock.json"
	const consumer = "scripts/scan-nav-count-mismatch.mjs"
	rows := []judgeSourceTruthRow{{
		Source: src, Consumer: consumer, Role: "authority",
		Note: "★ 合成登记：★ 把改造前那份副本登记成消费者 ★",
	}}
	tracked := map[string]bool{src: true, consumer: true}
	discovered := []string{src}
	readFile := func(path string) (string, bool) {
		if path == consumer {
			return legacy, true
		}
		return "", false
	}
	sourceKeys := func(string) []string { return []string{"items"} }

	codes := judgeSourceTruthCodes(judgeSourceTruthJudge(rows, tracked, discovered, sourceKeys, readFile))
	if codes["not-reading"] != 1 {
		t.Fatalf("★ ★ 真实历史缺陷（★ L249 改造前的过期副本 ★）没被抓住 ⇒ 判据无牙：★ codes=%v", codes)
	}
}
