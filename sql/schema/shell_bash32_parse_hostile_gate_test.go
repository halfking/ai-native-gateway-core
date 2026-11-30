package schema

// shell_bash32_parse_hostile_gate_test.go —— ★★「bash 3.2 解析不过」这一类缺陷的门。
//
// # 这道门补的是什么
//
// §7 记录的第一个实例（`scripts/pre-commit-check.sh`）和第二个实例
// （`scripts/local-dev/apply-routing-mv-fixup.sh`）**是同一家族**：
//
//	**「命令替换 `$( )` 里套 heredoc」** ＋ **heredoc 正文里的单引号没配对**
//	⇒ ★ **bash 3.2 的解析器整份脚本解析失败**（★ bash 5.3 无此行为）。
//
// ★★★ 为什么这在 macOS 上是**真缺陷**而不是「宿主版本落差」：
//
// ★ 仓内 `sql/schema/shell_bash_prereq_declaration_gate_test.go` 定的规矩是
// ★ 「用了 bash 4+ 特性（`declare -A` / `mapfile` / `${v^}` / …）的脚本，
// ★ 必须**要么声明 `# requires-bash: 4`、★ 要么有可执行版本守卫**」。
// ★ ⇒ ⇒ ★★ **反过来读：★ 没有声明的脚本 ⇒ 它必须能在 bash 3.2 上跑。**
// ★ ★★ 而这两个实例**都没有声明** ⇒ ★★ **它们违反的是仓内自己的约定。**
//
// ★★ 后果不是「脚本自己跑不起来」而是「**把调用方一起带走**」：
// ★ `scripts/pg-table-copy.sh` 的 PHASE 8.5 会真的执行 fixup 脚本
// ⇒ ⇒ macOS 上必红 ⇒ ★★ 而它给出的指引「Invoke manually: `bash …fixup.sh`」
// ⇒ ⇒ ★★ **那条指引命令自己也是死的** ⇒ ⇒ **用户走进死胡同。**
//
// # 口径边界（★ 不得夸大）
//
// ★★ **「在 bash 3.2 下跑 `bash -n`」这件事在 Linux/CI 上【结构性不可跑】**
// ★★ （★ CI 只有 bash 5 ⇒ 跑出来必然是绿 ⇒ ⇒ **拿它当 CI 门就是恒绿门**）。
// ★★ 所以本门**不**去执行 bash 3.2，★ 而是把「**会触发 bash 3.2 那个解析缺陷的
// ★★ 写法**」变成**静态判据**（★ 跨平台一致、★ CI 可跑、★ 可复算）。
//
// ★★ 判据的**真值来源**：★ 2026-12-01 在本机（★ macOS 自带 bash 3.2）上
// ★★ **对 779 个仓内 .sh 逐个跑过 `bash -n`** ⇒ ★★ 静态判据与真值的
// ★★ **差集为空（★ 零多报、★ 零漏报）** ⇒ ★★ 判据口径与 bash 3.2 的实际行为一致。
//
// # 判据（★ 一句话）
//
//	**`$( )` 内的 heredoc 正文里，★ 「单引号定界符」不成对**
//	⇒ ★★ bash 3.2 整份脚本解析失败。
//
// ★★★ 「单引号定界符」**不是**「单引号字符个数」★ —— 这是本门最关键的一处精确化：
//
//	★ **双引号里的单引号是字面量**（★ 不算定界符）
//	★ **单引号里的双引号是字面量**
//	★ **反斜杠转义下一个字符**
//
// ★★★ 反例（★ 本轮实测踩到过）：★ `scripts/pg17-shm-preflight.sh` 的正文里
// ★★ 有 **27 个**单引号字符、★ 其中一行有 **3 个**（★ `gsub(/["'"'"']/, …)`
// ★★ 这种「嵌单引号」写法）⇒ ★★ **裸数是奇数**，★ ★★ **但它解析得好好的**
// ⇒ ⇒ ★★ **裸数会把它误报** ⇒ ★★ **必须按 shell 词法定界符来数**。
//
// ★ ★★ **另一个反例**：★ 同文件里**另一行**只有一个单引号（★ 跨行的 awk 程序），
// ★ ★★ **裸数是奇数**、★ ★★ **定界符数也是奇数**，★ ★★ **但 bash 3.2 放它过**
// ⇒ ⇒ ★★ **说明 bash 3.2 是按「跨行字符串」来配对的** ⇒ ★★ 词法器必须跨行保持状态。

// # 扫描面
//
// ★ 复用同包的 `bashPrereqShellScripts`（★ `scripts/` ＋ `deploy/` ＋ `tests/`）
// ⇒ ★ 与兄弟门**同一把尺子**、★ 同一扫描面 ⇒ ★ 免得「分档」本身变成逃逸口。
// ★ ★★ **不做豁免**：★ 本门不按「是否声明 `requires-bash: 4`」分档
// ⇒ ★★ 因为**解析失败发生在守卫之前**（★ 守卫是脚本里的代码 ⇒ 脚本解析不过 ⇒ 守卫跑不到）
// ⇒ ⇒ ★★ **声明了也一样坏** ⇒ ⇒ ★★ 分档没有意义。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bash32HostileHit 描述一处「会让 bash 3.2 解析失败」的写法。
type bash32HostileHit struct {
	line   int    // heredoc 起始行号（1 起）
	term   string // heredoc 终止符
	delims int    // 正文里的单引号定界符个数
	open   bool   // 扫描结束时是否仍处于单引号字符串内
}

// lexSingleQuoteDelims 用 shell 词法数「单引号定界符」个数。
//
// ★ 口径（★ 与 bash 3.2 的实际行为对齐，★ 见文件头「反例」两段）：
//   · 处于单引号字符串内时，★ 下一个 `'` **关闭**该字符串（★ 双引号是字面量）
//   · 处于双引号字符串内时，★ `'` 是**字面量**（★ 不算定界符）
//   · 反斜杠转义下一个字符
//
// 返回：定界符个数、★ 结束时是否仍在单引号字符串内。
func lexSingleQuoteDelims(src string) (int, bool) {
	const (
		stNone = iota
		stSingle
		stDouble
	)
	state := stNone
	delims := 0
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch state {
		case stNone:
			switch c {
			case '\\':
				i++
			case '\'':
				delims++
				state = stSingle
			case '"':
				state = stDouble
			}
		case stSingle:
			if c == '\'' {
				delims++
				state = stNone
			}
		case stDouble:
			switch c {
			case '\\':
				i++
			case '"':
				state = stNone
			}
		}
	}
	return delims, state == stSingle
}

// parseBashHeredocStart 解析 `<<` / `<<-` 形式的 heredoc 起始。
//
// ★ 返回：终止符、★ 是否 `<<-`（★ 剥前导 TAB）、★ 解析结束位置、★ 是否是 heredoc。
// ★ ★★ `<<<`（herestring）**不是** heredoc ⇒ ★ 直接排除。
func parseBashHeredocStart(line string, i int) (term string, stripTabs bool, end int, ok bool) {
	if i+1 >= len(line) || line[i] != '<' || line[i+1] != '<' {
		return "", false, 0, false
	}
	if i+2 < len(line) && line[i+2] == '<' {
		return "", false, 0, false // ★ herestring
	}
	j := i + 2
	if j < len(line) && line[j] == '-' {
		stripTabs = true
		j++
	}
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	quote := byte(0)
	if j < len(line) && (line[j] == '\'' || line[j] == '"') {
		quote = line[j]
		j++
	}
	start := j
	for j < len(line) && (isBashWordByte(line[j])) {
		j++
	}
	word := line[start:j]
	if word == "" {
		return "", false, 0, false
	}
	if quote != 0 {
		if j >= len(line) || line[j] != quote {
			return "", false, 0, false
		}
		j++
	}
	return word, stripTabs, j, true
}

func isBashWordByte(c byte) bool {
	return c == '_' ||
		(c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z')
}

// bash32HostileHeredocHits 返回 src 里所有「会让 bash 3.2 解析失败」的写法。
//
// ★ 扫描算法（★ 行级状态机）：
//   ① 代码行：★ 逐字符扫描，★ 维护 `$( )` 嵌套深度与引号状态；
//      遇到 heredoc 起始 ⇒ ★ 记下「它是否在 `$( )` 内」。
//   ② heredoc 正文行：★ 原样收集（★ 正文不做任何展开）
//      ⇒ ★ 遇到终止符时，★ 用 shell 词法数正文的单引号定界符
//      ⇒ ★ 定界符数为奇数 **或** 结束时仍在单引号串内 ⇒ ★★ 判为命中。
func bash32HostileHeredocHits(src string) []bash32HostileHit {
	lines := strings.Split(src, "\n")
	var hits []bash32HostileHit
	depth := 0 // ★ 未闭合的 `$( ` 深度

	type pending struct {
		startLine int
		term      string
		stripTabs bool
		inSubst   bool
		body      []string
	}
	var cur *pending

	for idx, line := range lines {
		if cur != nil {
			cur.body = append(cur.body, line)
			t := line
			if cur.stripTabs {
				t = strings.TrimLeft(t, "\t")
			}
			if strings.TrimRight(t, "\r") == cur.term {
				delims, open := lexSingleQuoteDelims(strings.Join(cur.body, "\n"))
				if cur.inSubst && (delims%2 == 1 || open) {
					hits = append(hits, bash32HostileHit{
						line:   cur.startLine,
						term:   cur.term,
						delims: delims,
						open:   open,
					})
				}
				cur = nil
			}
			continue
		}

		// ★ 代码行扫描
		inSingle, inDouble := false, false
		i := 0
		for i < len(line) {
			c := line[i]
			if inSingle {
				if c == '\'' {
					inSingle = false
				}
				i++
				continue
			}
			if inDouble {
				if c == '\\' {
					i += 2
					continue
				}
				if c == '"' {
					inDouble = false
				}
				i++
				continue
			}
			switch {
			case c == '\\':
				i += 2
				continue
			case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
				// ★ 注释到行尾
				i = len(line)
				continue
			case c == '\'':
				inSingle = true
				i++
				continue
			case c == '"':
				inDouble = true
				i++
				continue
			case c == '$' && i+1 < len(line) && line[i+1] == '(':
				if i+2 < len(line) && line[i+2] == '(' {
					i += 3 // ★ 算术展开 `$(( … ))`
					continue
				}
				depth++
				i += 2
				continue
			case c == ')':
				if depth > 0 {
					depth--
				}
				i++
				continue
			case c == '<':
				term, stripTabs, end, ok := parseBashHeredocStart(line, i)
				if ok {
					cur = &pending{
						startLine: idx + 1,
						term:      term,
						stripTabs: stripTabs,
						inSubst:   depth > 0,
					}
					i = end
					continue
				}
				i++
				continue
			}
			i++
		}
	}
	return hits
}

// bash32HostileViolations 返回扫描面内所有违规脚本。
func bash32HostileViolations(t *testing.T) []string {
	t.Helper()
	scripts := bashPrereqShellScripts(t)
	if len(scripts) < 100 {
		t.Fatalf("只扫到 %d 个 .sh（★ 预期 ≥100）⇒ ★ 扫描面坏了 ⇒ 判据会变成恒绿门",
			len(scripts))
	}
	var out []string
	for _, s := range scripts {
		raw, err := os.ReadFile(s.path)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", s.rel, err)
		}
		for _, h := range bash32HostileHeredocHits(string(raw)) {
			state := "定界符数为奇数"
			if h.open {
				state = "扫描结束时仍处于单引号字符串内"
			}
			out = append(out, sprintfBash32(s.rel, h.line, h.term, h.delims, state))
		}
	}
	return out
}

func sprintfBash32(rel string, line int, term string, delims int, state string) string {
	return rel + ":" + itoa(line) + "（heredoc 终止符 " + term +
		"）⇒ 单引号定界符 " + itoa(delims) + " 个（" + state +
		"）⇒ ★ bash 3.2 会整份脚本解析失败"
}

// TestShellScriptsAvoidBash32UnparseableHeredoc 是本门的主判据。
func TestShellScriptsAvoidBash32UnparseableHeredoc(t *testing.T) {
	for _, v := range bash32HostileViolations(t) {
		t.Errorf("★ 该写法会让 macOS 自带的 bash 3.2 **整份脚本解析不过**："+
			"⇒ ★★ 脚本在 macOS 上是死的（★ 违反仓内「未声明 requires-bash ⇒ 必须 3.2 兼容」的约定）\n"+
			"  %s\n"+
			"  ★ 修法：★ 让 heredoc 正文里的单引号**成对**（★ 最省事的是把注释里的\n"+
			"  ★ 「local's」写成「local」⇒ ★ SQL 语义零变化）", v)
	}
}

// TestBash32HostileHeredocDetectorHasTeeth 是判据的**阳性/阴性对照**。
//
// ⚠ 没有这道对照，★ 本门可能是「恒真空」：★ 判据写坏了 ⇒ 一个违规都报不出来。
func TestBash32HostileHeredocDetectorHasTeeth(t *testing.T) {
	// ① 阳性：★ 仓内真实形态（★ 单引号定界符不成对）必须被抓出来。
	hostile := "#!/usr/bin/env bash\n" +
		"SQL=$(cat <<'SQL_EOF'\n" +
		"BEGIN;\n" +
		"-- search_path='' guard (breaks 252/local's trigger) and the\n" +
		"SQL_EOF\n" +
		")\n"
	if got := bash32HostileHeredocHits(hostile); len(got) != 1 {
		t.Errorf("判据抓不出「$() 内 heredoc + 单引号不成对」这个真实形态（★ 命中 %d 处）"+
			"⇒ ★ 没有区分力，★ 本门是恒真空", len(got))
	}

	// ② 阴性：★ 单引号**成对**的同样写法 ⇒ ★ 不得判红（★ 否则门会惩罚正确代码）。
	ok := "#!/usr/bin/env bash\n" +
		"SQL=$(cat <<'SQL_EOF'\n" +
		"-- search_path='' guard and the 252/local trigger\n" +
		"SQL_EOF\n" +
		")\n"
	if got := bash32HostileHeredocHits(ok); len(got) != 0 {
		t.Errorf("判据把「单引号成对」的写法判红（★ 命中 %d 处）⇒ ★ 判据过宽", len(got))
	}

	// ③ 阴性：★ heredoc **不在** `$( )` 内 ⇒ ★ bash 3.2 不受影响 ⇒ ★ 不得判红。
	notInSubst := "#!/usr/bin/env bash\n" +
		"cat <<'SQL_EOF' > /tmp/x.sql\n" +
		"-- search_path='' guard and 252/local's trigger\n" +
		"SQL_EOF\n"
	if got := bash32HostileHeredocHits(notInSubst); len(got) != 0 {
		t.Errorf("判据把「heredoc 不在 $() 内」的写法判红（★ 命中 %d 处）⇒ ★ 判据过宽", len(got))
	}

	// ④ 阴性：★ 反引号上下文 ⇒ ★ bash 3.2 不受影响（★ 本轮实测）。
	backtick := "#!/usr/bin/env bash\n" +
		"SQL=`cat <<'SQL_EOF'\n" +
		"-- search_path='' guard and 252/local's trigger\n" +
		"SQL_EOF\n" +
		"`\n"
	if got := bash32HostileHeredocHits(backtick); len(got) != 0 {
		t.Errorf("判据把「反引号上下文」的写法判红（★ 命中 %d 处）⇒ ★ 判据过宽", len(got))
	}

	// ⑤ 阴性：★ herestring（★ `<<<`）**不是** heredoc ⇒ ★ 不得判红。
	herestring := "#!/usr/bin/env bash\n" +
		"cat <<<'-- 252/local'\n"
	if got := bash32HostileHeredocHits(herestring); len(got) != 0 {
		t.Errorf("判据把 herestring（★ `<<<`）当成 heredoc 判红（★ 命中 %d 处）⇒ ★ 判据过宽", len(got))
	}

	// ⑥ 阴性：★ 双引号里的单引号是**字面量** ⇒ ★ 不算定界符（★ 本轮实测的反例）。
	literalInDouble := "#!/usr/bin/env bash\n" +
		"SQL=$(cat <<'SQL_EOF'\n" +
		"gsub(/[\"it's\"]/,\"\",x)\n" +
		"SQL_EOF\n" +
		")\n"
	if got := bash32HostileHeredocHits(literalInDouble); len(got) != 0 {
		t.Errorf("判据把「双引号里的单引号」当定界符算（★ 命中 %d 处）⇒ ★ 判据过宽", len(got))
	}
}

// TestBash32HostileHeredocRuleMatchesMeasuredGroundTruth 把本轮**实测到的 bash 3.2 真值**
// 固化成表驱动回归（★ ★ 判据与真值的一致性**必须**能被复算 ⇒ ★ 不得只靠「我以为」）。
//
// ★ 真值来源：★ 2026-12-01 在本机 macOS 自带 bash 3.2 上逐个跑 `bash -n` 得到的读数。
func TestBash32HostileHeredocRuleMatchesMeasuredGroundTruth(t *testing.T) {
	// ★ ★★ **每一行的 wantHit 都是本机 bash 3.2 实跑 `bash -n` 得到的读数**
	// ★ ★★ （★ **不是推出来的** ⇒ ★ 第一版这张表里就有一行是「我以为」⇒ ★ 门红了
	// ★ ★★ ⇒ ★ **表必须只装实测值** ⇒ ★ 这是本轮自己踩到的一条方法论）。
	cases := []struct {
		name    string
		body    []string
		wantHit bool // ★ bash 3.2 实测：★ true ＝ 解析失败
	}{
		{"1 个单引号", []string{"it's"}, true},
		{"1 个单引号（另一形态）", []string{"a it's b"}, true},
		{"3 个单引号", []string{"it's a 'x'"}, true},
		{"2 个单引号成对", []string{"a 'x' b"}, false},
		{"2 个单引号成对（另一形态）", []string{"it's and it's"}, false},
		{"1 个双引号", []string{`say "hi"`}, false},
		{"双引号里的单引号（字面量）", []string{`gsub(/["it's"]/,"",x)`}, false},
		{"跨行字符串：开…闭（成对）", []string{"awk '", "BEGIN{}", "'"}, false},
		{"无引号", []string{"plain"}, false},
	}
	for _, c := range cases {
		src := "X=$(cat <<'E'\n" + strings.Join(c.body, "\n") + "\nE\n)\n"
		got := len(bash32HostileHeredocHits(src)) > 0
		if got != c.wantHit {
			t.Errorf("判据与实测真值不一致（★ %s）：★ 判据说 %v、★ bash 3.2 实测 %v"+
				"⇒ ★ 判据口径偏了", c.name, got, c.wantHit)
		}
	}
}

// TestBash32HostileHeredocGateSurvivesRepoLayout 是**扫描面**的自证：
// ★ 扫描面必须真的扫到了仓内脚本（★ 否则判据是恒真空）。
func TestBash32HostileHeredocGateSurvivesRepoLayout(t *testing.T) {
	scripts := bashPrereqShellScripts(t)
	if len(scripts) == 0 {
		t.Fatal("一个 .sh 都没扫到 ⇒ ★ 扫描面坏了")
	}
	// ★ 至少要覆盖到三个扫描根里的两个（★ 防「只扫到一棵子树」）。
	roots := map[string]bool{}
	root := repoRootOf(t)
	for _, s := range scripts {
		if rel, err := filepath.Rel(root, s.path); err == nil {
			roots[strings.Split(filepath.ToSlash(rel), "/")[0]] = true
		}
	}
	if len(roots) < 2 {
		t.Errorf("只扫到了 %d 棵子树（★ %v）⇒ ★ 扫描面可能塌了", len(roots), roots)
	}
}
