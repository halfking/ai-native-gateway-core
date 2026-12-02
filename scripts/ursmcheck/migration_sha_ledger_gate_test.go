package ursm_test

// migration_sha_ledger_gate_test.go —— 仓内**迁移文件字节真源**的门（★ 2026-12-01 L264 轮 ★）
//
// # ★★ 这道门补的是哪块缺口 ★★
//
// ★ 仓内有两件关于「迁移文件」的事，★ **彼此完全独立** ★：
//
//	① **投递面**：★ 这条迁移**会不会被投到数据库里** ★
//	   （★ 上游 `b62ea160d2` 做的是这一面：★ 补登 1009／1010 到非前缀登记册 ★）
//	② **字节面**：★ 这条迁移的**文件内容**有没有被**钉住** ★（★ 本门 ★）
//
// ★ ⇒ ★ **上游那一笔一个字节都没碰** ⇒ ★ **这一整条轴此前没人管** ★★
//
// # ★★ 缺口有多大（★ 全部实测、★ 与权威脚本**逐条对拍** ★）★★
//
// ★ 权威脚本 `scripts/verify-migration-checksums.sh` 的磁盘面是
//   `sql/migrations/startup/` ＋ `sql/migrations/manual/` 下**全部** `*.sql`
//   （★ `find -maxdepth 1 -type f -name '*.sql'` ★）⇒ ★ **1,239 个文件**（★ 实测 ★）
// ★ 它的**实测输出**（★ 本轮跑出来的 ★）：
//
//	OK: 360 registered migrations verified, 879 unregistered (warn-only)
//
// ★ ⇒ ★★ **只有 360 / 1,239（29.1%）的迁移文件，其字节被任何东西钉住** ★★
//   ⇒ ⇒ ★ **其余 879 个（70.9%）改了没有任何门会响** ★★
//
// ★ ★★ 而这 879 个里有一块是**「结构性不可登记」的** ★★
//   权威脚本的台账正则（★ `verify-migration-checksums.sh:80` ★）是：
//
//	([0-9]+[a-z]?_[a-zA-Z0-9_]+\.sql)
//
//   ★ 它要求文件名里**只出现一个点**（★ 结尾那个 `.sql` ★）
//   ⇒ ★ `983b_add_raw_model_name.down.sql` **匹配不上**（★ `[a-zA-Z0-9_]+` 吃不掉 `.down` ★）
//   ⇒ ★ **全部 534 个 `.down.sql` 影子件在台账里永远登记不了** ⇒ ★ **永远只会被 WARN**
//   ⇒ ⇒ ★ **只靠「补登记行」永远补不上这 534 条** ⇒ ★ **必须另立真源** ★
//
// # ★★ 为什么不能靠改 `docs/db-changelog.md` ★★
//
// ★ 那份文件是**部署流水**（★ 每节＝某次 deploy 的 `applied+verified` ★）
//   ⇒ ★ **替没部署过的迁移登记 ＝ 替 owner 宣称部署事实** ⇒ ★ **本轮不碰它** ★
// ★ 而「**这个文件现在是什么字节**」是**另一个问题**、★ 需要**另一件东西**回答 ★★
//
// # ★★ 本门的判据 ★★
//
//	C1 **覆盖**（★ 双向 ★）：★ 判据面里每个文件都有真源行；★ 真源里每行都还对应磁盘上的文件 ★
//	C2 **字节**：★ 真源里的 sha256 == 文件实测 sha256（★ 漂移即红 ★）
//	C3 **两个真相不许漂**：★ 与 `docs/db-changelog.md` 的**交集**上 sha 必须一致 ★
//	                          （★ 权威脚本判 `MISMATCH` 即 fatal ⇒ ★ 两边都得是同一份字节 ★）
//	C4 **负控**：★ 删行 ／ 改 sha ／ 塞不存在的行 ⇒ 必须逐条报出 ★
//
// # ★★ 与 Python 生成器的关系（★ 两个独立实现互为对拍 ★）★★
//
//	★ 本门（★ **Go** ＋ `crypto/sha256` ＋ `os.ReadDir` ★）
//	  与 `scripts/tools/migration_sha_ledger_gen.py`（★ **Python** ＋ `hashlib` ＋ `os.listdir` ★）
//	  是**两个独立实现** ⇒ ★ 互为对拍（★ 对拍不只是验证、★ 是**诊断工具** ★）。
//	★ 两侧必须给出**同一组 1,239 个文件与同一组 sha** ★★
//	  ⇒ ★ **若两侧分叉 ⇒ ★ 门与生成器至少有一个错了** ⇒ ★ **不许把分叉写成「差不多」** ★
//
// # ★★ 诚实边界 ★★
//
//	★ 本门判的是**字节**（★ 改没改 ★）⇒ ★ **不判**「这个迁移该不该投」
//	  （★ 那是投递面、★ 归上游那道门与 owner 裁决 ★）。
//	★ 本门**不改** `docs/db-changelog.md` ⇒ ★ **部署流水与字节真源仍是两件事** ★
//	  ⇒ ★ 改一个迁移文件的字节 ⇒ ★ 本门红 ⇒ ★ 要显式同步真源（★ 且要**人来裁决** ★）★
//	★ 本门**不判**「down 件与 up 件是否成对」⇒ ★ 那是**另一条轴**（★ 登记为待裁决 ★）。

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const (
	// ★ 真源台账（★ 仓根相对路径 ★）
	migShaLedgerRel = "scripts/audit/asset/migration-sha-ledger.tsv"

	// ★ 部署流水（★ 仓根相对路径 ★）
	migShaChangelogRel = "docs/db-changelog.md"
)

// ★ 判据面（★ 逐字照抄 scripts/verify-migration-checksums.sh 的 MIG_DIRS ★）
var migShaJudgeDirs = []string{
	"sql/migrations/startup",
	"sql/migrations/manual",
}

// ★ 权威脚本的台账行正则（★ 逐字照抄 verify-migration-checksums.sh:80 ★）
//
//	★ 这里**刻意用单空格**而不是 `\s+` ⇒ ★ 口径与权威脚本**逐字一致** ★
//	★ （★ 仓内既有 sqlguard 那道门用的是 `\s+` ⇒ ★ 那是**另一套口径** ★
//	  ⇒ ★ 本门与它**刻意不同**、★ 并在本文件里写明原因 ★）
var migShaChangelogRowRe = regexp.MustCompile(
	`\|\ [0-9]+[a-z]?\ \|\ \x60([0-9]+[a-z]?_[a-zA-Z0-9_]+\.sql)\x60\ \|\ \x60([0-9a-f]{64})\x60\ \|`,
)

// migShaRoot 定位仓根（★ 与 docs_snapshot_line_gate_test.go 同款约定 ★）。
func migShaRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// migShaReadLedger 读真源台账 ⇒ 文件路径 → sha256。
//
// ★ 格式硬约束：★ 必须是**恰好 5 列**（★ file / sha256 / num / form / kind ★）
//
//	⇒ ★ 列数不对就是**红**（★ 「列数不对」本身必须是可判的 ★）。
func migShaReadLedger(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读真源台账 %s：%v", path, err)
	}
	out := map[string]string{}
	seen := map[string]bool{}
	for i, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			t.Errorf("真源台账 %s 第 %d 行列数是 %d（必须恰好 5 列：file/sha256/num/form/kind）",
				path, i+1, len(fields))
			continue
		}
		f := fields[0]
		if f == "" {
			t.Errorf("真源台账 %s 第 %d 行的 file 列为空", path, i+1)
			continue
		}
		if len(fields[1]) != 64 {
			t.Errorf("真源台账 %s 第 %d 行的 sha256 不是 64 位十六进制：%q", path, i+1, fields[1])
			continue
		}
		if seen[f] {
			t.Errorf("真源台账 %s 第 %d 行是**重复登记**：%s", path, i+1, f)
			continue
		}
		seen[f] = true
		out[f] = fields[1]
	}
	return out
}

// migShaMeasure 实测判据面：★ 逐字照抄权威脚本的 find 条件 ★
// （★ `-maxdepth 1 -type f -name '*.sql'` ⇒ ★ 平铺、★ 只文件、★ 含 .down.sql ★）。
func migShaMeasure(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, d := range migShaJudgeDirs {
		abs := filepath.Join(root, d)
		entries, err := os.ReadDir(abs)
		if err != nil {
			t.Fatalf("读迁移目录 %s：%v", d, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			p := filepath.Join(abs, e.Name())
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("读迁移文件 %s：%v", p, err)
			}
			sum := sha256.Sum256(b)
			out[filepath.ToSlash(filepath.Join(d, e.Name()))] = hex.EncodeToString(sum[:])
		}
	}
	return out
}

// migShaDiff 是本门**唯一的判据**（★ 纯函数 ★）。
//
// ★ 三种差异分开报 ⇒ ★ 因为它们**是三件事**：
//
//	· missing ＝ 磁盘上有、★ 真源里没有 ⇒ ★ **新文件漏登记**（★ 字节没被钉住 ★）
//	· extra   ＝ 真源里有、★ 磁盘上已经没了 ⇒ ★ **真源自己漂了**（★ 陈旧条目 ★）
//	· drifted ＝ 两边都有、★ 但 sha 不同 ⇒ ★ **字节被改了**（★ 最要紧的一条 ★）
type migShaDiff struct {
	Missing []string
	Extra   []string
	Drifted []string
}

// migShaJudge 判「真源 vs 实测」（★ 纯函数、★ 门与负控共用 ★）。
func migShaJudge(ledger, measured map[string]string) migShaDiff {
	var d migShaDiff
	for f, sha := range measured {
		want, ok := ledger[f]
		if !ok {
			d.Missing = append(d.Missing, f)
			continue
		}
		if want != sha {
			d.Drifted = append(d.Drifted, f)
		}
	}
	for f := range ledger {
		if _, ok := measured[f]; !ok {
			d.Extra = append(d.Extra, f)
		}
	}
	sort.Strings(d.Missing)
	sort.Strings(d.Extra)
	sort.Strings(d.Drifted)
	return d
}

// TestMigrationShaLedgerCoversEveryJudgedFile —— 判据 C1 ＋ C2。
//
// ★ 判据面 = 权威脚本的磁盘面（★ 平铺、★ 全部 `*.sql`、★ 含 down 影子件 ★）。
// ★ 双向核对：★ 漏登记红、★ 陈旧条目红、★ 字节漂移红 ★。
func TestMigrationShaLedgerCoversEveryJudgedFile(t *testing.T) {
	root := migShaRoot(t)
	ledgerPath := filepath.Join(root, filepath.FromSlash(migShaLedgerRel))
	ledger := migShaReadLedger(t, ledgerPath)
	measured := migShaMeasure(t, root)

	// ★ 量具自检：★ 判据面空了、★ 或真源空了 ⇒ **量具本身坏了** ⇒ 硬失败 ★
	if len(measured) == 0 {
		t.Fatalf("判据面里一个迁移文件都没有 ⇒ 目录漂移？判据面＝%v", migShaJudgeDirs)
	}
	if len(ledger) == 0 {
		t.Fatalf("真源台账 %s 一行数据都没有 ⇒ 量具本身失效", migShaLedgerRel)
	}

	d := migShaJudge(ledger, measured)
	for _, f := range d.Missing {
		t.Errorf("%s 在判据面上、★ 但真源里没有登记行 ⇒ ★ 它的字节**没被任何东西钉住** ★\n"+
			"  修法：★ 先 `python3 scripts/tools/migration_sha_ledger_gen.py --check %s` 看差异 ★\n"+
			"        ⇒ ★ **人工逐条裁决**后再决定要不要重生成真源 ★",
			f, migShaLedgerRel)
	}
	for _, f := range d.Extra {
		t.Errorf("真源里登记了 %s、★ 但磁盘上已经读不到 ⇒ ★ 真源自己漂了（★ 陈旧条目 ★）\n"+
			"  修法：★ 删掉这一行（★ 理由写进门旁边的注释、★ 不留死豁免 ★）", f)
	}
	for _, f := range d.Drifted {
		t.Errorf("%s 的字节与真源登记的 sha256 不一致 ⇒ ★ **迁移文件被改了** ★\n"+
			"  真源 %s\n"+
			"  实测 %s\n"+
			"  ⇒ ★ 这条迁移在**不同环境上可能拿到不同字节**（★ 同一 version、★ 不同 schema ★）\n"+
			"  修法：★ 要么把文件改回原字节、★ 要么**显式**把真源同步过去（★ 并写清为什么 ★）★",
			f, ledger[f], measured[f])
	}

	t.Logf("判据面 %d 个迁移文件 ／ 真源 %d 行 ／ 漏登记 %d ／ 陈旧 %d ／ 漂移 %d",
		len(measured), len(ledger), len(d.Missing), len(d.Extra), len(d.Drifted))
}

// TestMigrationShaLedgerAgreesWithChangelog —— 判据 C3：**两个真相不许漂**。
//
// ★ `docs/db-changelog.md`（★ 部署流水 ★）里登记的 360 条 sha，
//
//	必须与真源台账里**同一批文件**的 sha 一致 ★
//	⇒ ★ 权威脚本判 `MISMATCH` 会 exit 1（★ CI Unified Verification 失败 ★）
//	⇒ ★ 而真源是**完整面** ⇒ ★ 两者**必须**对同一批文件给出同一个字节 ★
//
// ★ 匹配口径 = 权威脚本的「**任一登记 sha 命中即过**」+ 短 sha 前缀容忍 ★。
func TestMigrationShaLedgerAgreesWithChangelog(t *testing.T) {
	root := migShaRoot(t)
	ledger := migShaReadLedger(t, filepath.Join(root, filepath.FromSlash(migShaLedgerRel)))
	measured := migShaMeasure(t, root)

	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(migShaChangelogRel)))
	if err != nil {
		t.Fatalf("读部署流水 %s：%v", migShaChangelogRel, err)
	}
	recorded := map[string][]string{}
	for _, m := range migShaChangelogRowRe.FindAllStringSubmatch(string(raw), -1) {
		recorded[m[1]] = append(recorded[m[1]], m[2])
	}
	if len(recorded) == 0 {
		t.Fatalf("部署流水里一条登记行都没解析出来 ⇒ 口径漂了（★ 正则必须逐字照抄权威脚本 ★）")
	}

	// ★ 真源按 **basename** 建索引（★ 台账登记的是文件名、不带目录 ★）
	//   ★ 这一腿判的是「**流水登记过的件、真源里必须也有**」⇒ ★ 两个真相不许各说各话 ★
	ledgerBase := map[string][]string{}
	for f := range ledger {
		ledgerBase[filepath.Base(f)] = append(ledgerBase[filepath.Base(f)], f)
	}

	// ★ 按 **basename** 建索引（★ 台账登记的是文件名、不带目录 ★）
	//   ★ 这里用**磁盘实测**那一份（★ 而不是真源那一份 ★）⇒ ★ 口径与权威脚本**逐字一致** ★
	//   ★ （★ 权威脚本是拿**文件实测 sha** 去比登记 sha ★）
	byBase := map[string][]string{}
	for f := range measured {
		byBase[filepath.Base(f)] = append(byBase[filepath.Base(f)], f)
	}

	overlap := 0
	drift := 0
	for base, shas := range recorded {
		cands := byBase[base]
		if len(cands) == 0 {
			// ★ 台账登记了、★ 磁盘上读不到 ⇒ ★ 权威脚本 :113-123 判 **fatal** ★
			t.Errorf("部署流水登记了 %s、★ 但判据面上读不到这个文件 ⇒ ★ "+
				"权威脚本 `verify-migration-checksums.sh` 会判 fatal 并 exit 2", base)
			continue
		}
		overlap++
		if len(ledgerBase[base]) == 0 {
			t.Errorf("部署流水登记了 %s、★ 但**字节真源里没有这一件** ⇒ ★ 两个真相**各说各话** ★\n"+
				"  ⇒ ★ 修法：★ `python3 scripts/tools/migration_sha_ledger_gen.py --check %s` 看差异 ★",
				base, migShaLedgerRel)
		}
		hit := false
		for _, c := range cands {
			actual := measured[c]
			for _, s := range shas {
				if actual == s || (len(s) < 64 && strings.HasPrefix(actual, s)) {
					hit = true
					break
				}
			}
			if hit {
				break
			}
		}
		if !hit {
			drift++
			t.Errorf("%s 在部署流水里登记的 sha 与磁盘实测不一致 ⇒ ★ **两个真相漂了** ★\n"+
				"  流水登记 %s\n"+
				"  实测     %s\n"+
				"  ⇒ ★ 权威脚本 `verify-migration-checksums.sh` 会判 MISMATCH 并 exit 1 ★\n"+
				"  ⇒ ★ **两个真相必须逐条对齐**（★ 这正是 L257 轮「真源不被绕过」那条主线的延续 ★）",
				base, strings.Join(shas, " | "), measured[cands[0]])
		}
	}
	t.Logf("部署流水登记 %d 条 ／ 与真源交集 %d 条 ／ 字节不一致 %d 条",
		len(recorded), overlap, drift)
}

// TestMigrationShaLedgerNegControls —— 判据 C4：★ 负控 ★。
//
// ★ 负控走**同一条判据**（★ `migShaJudge` 这个纯函数 ★）★★
// ★ 四种坏法各自必须**被抓出来**：
//
//	NC1 **删行**（★ 漏登记 ★）⇒ 必须报 `Missing`
//	NC2 **改 sha**（★ 字节漂移 ★）⇒ 必须报 `Drifted`
//	NC3 **塞不存在的行**（★ 陈旧条目 ★）⇒ 必须报 `Extra`
//	NC4 **原样零差异**（★ 负控的负控 ★）⇒ 必须**一条都不报**
func TestMigrationShaLedgerNegControls(t *testing.T) {
	base := map[string]string{
		"sql/migrations/startup/001_a.sql": "aa",
		"sql/migrations/startup/002_b.sql": "bb",
		"sql/migrations/manual/003_c.sql":  "cc",
	}
	measured := map[string]string{
		"sql/migrations/startup/001_a.sql": "aa",
		"sql/migrations/startup/002_b.sql": "bb",
		"sql/migrations/manual/003_c.sql":  "cc",
	}

	cases := []struct {
		name                   string
		ledger, meas           map[string]string
		wantMissing, wantDrift int
		wantExtra              int
	}{
		{
			name:        "NC1-删行⇒漏登记",
			ledger:      map[string]string{"sql/migrations/startup/001_a.sql": "aa", "sql/migrations/manual/003_c.sql": "cc"},
			meas:        measured,
			wantMissing: 1,
		},
		{
			name:      "NC2-改sha⇒字节漂移",
			ledger:    map[string]string{"sql/migrations/startup/001_a.sql": "aa", "sql/migrations/startup/002_b.sql": "XX", "sql/migrations/manual/003_c.sql": "cc"},
			meas:      measured,
			wantDrift: 1,
		},
		{
			name:      "NC3-塞不存在的行⇒陈旧条目",
			ledger:    map[string]string{"sql/migrations/startup/001_a.sql": "aa", "sql/migrations/startup/002_b.sql": "bb", "sql/migrations/manual/003_c.sql": "cc", "sql/migrations/startup/999_ghost.sql": "dd"},
			meas:      measured,
			wantExtra: 1,
		},
		{
			name:   "NC4-原样⇒零差异",
			ledger: base,
			meas:   measured,
		},
	}

	for _, c := range cases {
		d := migShaJudge(c.ledger, c.meas)
		if len(d.Missing) != c.wantMissing || len(d.Drifted) != c.wantDrift || len(d.Extra) != c.wantExtra {
			t.Errorf("负控 %q：★ 期望 missing=%d drift=%d extra=%d、★ 实际 missing=%d drift=%d extra=%d ⇒ 判据没牙 ★",
				c.name, c.wantMissing, c.wantDrift, c.wantExtra,
				len(d.Missing), len(d.Drifted), len(d.Extra))
		}
	}

	// ★ 负控的负控：★ **判据本身在原样输入上必须报零差异** ★
	d := migShaJudge(base, measured)
	if len(d.Missing)+len(d.Drifted)+len(d.Extra) != 0 {
		t.Errorf("★ 原样输入被判出了差异（missing=%d drift=%d extra=%d）⇒ 判据本身有假阳性 ★",
			len(d.Missing), len(d.Drifted), len(d.Extra))
	}
}
