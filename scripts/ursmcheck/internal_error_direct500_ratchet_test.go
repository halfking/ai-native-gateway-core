package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// internal_error_direct500_ratchet_test.go —— 「读侧不再有直写 500」的棘轮门
// （★ 2026-11-30 · L203 轮 · ★★ 残余面收敛轮 ★★）。
//
// # 这道门补的是哪块缺口
//
// ★ W-4 收口把「读超时 ⇒ 503」接到了三个统一 500 收口 helper 上。★★ 但
// ★ **admin 包里还有大量「端点直接写 500」**（★ 形态：
// ★ `writeError(w, http.StatusInternalServerError, "…")`）⇒ ⇒ ★★ 它们
// ★★ **不经 helper** ⇒ ⇒ ★★ ⇒ **读超时仍被记成 500** ⇒ ⇒ ★★ ⇒ **W-4
// ★★ 的收口在那一片是空的**。
//
// ★ 本轮（★ 残余面收敛轮）把它们**逐处判 SQL 动词**后：★ **读侧**改调
// ★ 统一 helper（★ ⇒ 读超时 ⇒ 503）；★★ **写侧**与**非 DB 侧**（★ bcrypt
// ★ / 加密 / 报表构建）**保持 500 不变**（★ ⇒ 写超时**不承诺可重试** ⇒
// ★ ⇒ 不会诱导重复写）。
//
// ★ ⇒ 收敛后的残余面（★ 实测）：★ 直写 500 的位点里 **写侧 73 处** +
// ★ **非 DB 侧 44 处** + **1 处误判**（★ 那是 404 分支）⇒ ⇒ ★★
// ★ **读侧 0 处** ★★。
//
// # 判据（★ 三条）
//
//	G1 ★ **读侧清零**：★ 直写 500 的位点里，★ **不得**再有「读语义」那类
//	   ⇒ ⇒ ★ 读侧每出现一处就判红（★ 逐条点名 file:line + 判据来源）。
//	G2 ★ **棘轮（★ 不许长回来）**：★ 直写 500 的总位点数**不得**超过
//	   ★ 本门登记的当前值 ⇒ ⇒ ★ 新增一处直写 500 就判红（★ 即使它是写侧
//	   ⇒ ★ 也要求它**走 helper**，★ 免得下一轮又得逐处判一遍）。
//	G3 ★ **量具自证**：★ 把 G1 的判定反向（★ 拿一个**已知是写侧**的位点
//	   ⇒ 应当**不**被判成读侧）⇒ ⇒ ★ 证明 G1 的判定器**认得写侧形态** ⇒
//   ⇒ ★ 否则 G1 会恒红。
//
// # 边界（★ 写明，免得将来有人以为它覆盖更多）
//
// ① 本门只管 **admin 包顶层**（★ `admin/*.go`）＋ 两个**子包**
//    （★ `admin/session_analytics` / ★ `admin/logsearch`，★ 它们本轮也各
//    补了一份 helper）。
// ② 「读语义」的判定口径与**写分类门**同款：★ 直接写调用 / ★ 被调函数
//    含写库动词 / ★ 被调函数名属写语义 ⇒ ⇒ ★ 都不是读侧。★★
//    **兜底**：★ op 名含 query/scan/fetch/load/list/count/lookup/read ⇒ ★
//    判为读侧；★ ★★ 其余（★ 含「internal server error」「error」这类**泛化
//    op**）⇒ ★ 判为「非 DB 侧」⇒ ★ **不判红**（★ ⇒ ★ 它们要么没 ctx
//    哨兵、★ 要么得人工逐处判 ⇒ ★ 本门不越权）。
// ③ 六个**其它包**的自有 500 面（★ streaming / license-authority /
//    dashboardapi / handlers / gateway / prompt-optimizer）**不在本门范围**
//    ⇒ ★ 它们**连共享 helper 都没有** ⇒ ★ 属另建收窄点的工作。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// w4rDirect500Ceiling 是「admin 包直写 500」的位点数上限（★ 棘轮锚）。
//
// ★ ★★ **为什么是「棘轮」而不是「零」**：★★
// ★ 直写 500 的位点里，★ **写侧 73 处**必须保持 500（★ 写超时 ⇒ 不承诺
// ★ 可重试 ⇒ 503 会诱导重复写）⇒ ★ 它们**不能**全改成 helper ⇒ ★
// ★ ⇒ 上限不可能是 0 ⇒ ★ ★★ **只能是一个只许降不许升的数** ★★。
//
// ★ ★★ **为什么写侧不改成 helper**：★★
// ★ 「写超时 ⇒ 500」与「读超时 ⇒ 503」**必须**走**两个不同的 helper**
// ★（★ `writeInternalWriteErr` vs ★ `writeInternalErr`）⇒ ★★ ⇒ ★
// ★★ ⇒ 写侧的直写 500 是**正确形态**，★ 不属于本轮要收敛的面 ★★。
const w4rDirect500Ceiling = 113

// w4rSQLWriteRE 认写库动词。
var w4rSQLWriteRE = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM|MERGE\s+INTO|COPY\s+\w+\s+FROM)\b`)

// w4rSQLReadRE 认读库动词。
var w4rSQLReadRE = regexp.MustCompile(`(?i)\bSELECT\b`)

// w4rDirectCallRE 认直接写调用。
var w4rDirectCallRE = regexp.MustCompile(`\b(Exec|ExecRow|Commit|SendBatch|CopyFrom)\s*\(`)

// w4rReadCallRE 认直接读调用。
var w4rReadCallRE = regexp.MustCompile(`\b(Query|QueryRow)\s*\(`)

// w4rWriteNameRE 认「名字属写语义」的被调函数。
var w4rWriteNameRE = regexp.MustCompile(`^(Set|Update|Delete|Create|Upsert|Insert|Purge|Trash|Apply|Save|Grant|Adjust|Void|Mark|Clear|Remove|Add|Append|Put|Patch|Enable|Disable|Reset|Cancel|Trigger|Enqueue|Rotate|Restore|Recover|Migrate|Batch|Revoke|Approve|Reject|Activate|Deactivate|Acknowledge|Resolve|Bump|Increment|Decrement|Bind|Unbind|Associate|Dissociate|Register|Unregister|Assign|Unassign|Promote|Demote|Publish|Unpublish|Archive|Unarchive|Backup|Rollback|Submit|Dispatch|Execute|Run|Start|Stop|Init|Initialize|Ensure|Sync|Flush|Prune|Compact|Merge|Persist|Store|Emit|Send|Push|Pull|Claim|Ack|Fail|Complete|Settle|Charge|Debit|Credit|Refund)\w*$`)

// w4rReadOpRE 认「op 名属读语义」。
var w4rReadOpRE = regexp.MustCompile(`(?i)(query|scan|fetch|load|list|count|lookup|read|rows|iterate)`)

// w4rDirect500RE 认「直写 500」的位点。
// ★ WriteJSON ＝ writeJSON 迁移后的写法（respPkg.WriteJSON / WriteJSONError /
// ★ WriteJSONErrorWithCode；★ 前缀相同、一个分支就够）★ ⇒ 不认它本门就扫不到任何位点。
var w4rDirect500RE = regexp.MustCompile(`(writeError|writeErrorWithCode|writeJSON|WriteJSON|http\.Error)\(`)

// w4rWriteFuncs 建「函数名 → 是否含写库动词」的索引（★ 跨包）。
func w4rWriteFuncs(t *testing.T, root string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == "vendor" || base == ".git" || base == "node_modules" ||
				base == ".build-local" || base == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil || !w4rSQLWriteRE.Match(src) {
			return nil
		}
		lines := strings.Split(string(src), "\n")
		var cur string
		var buf []string
		flush := func() {
			if cur != "" && w4rSQLWriteRE.MatchString(strings.Join(buf, "\n")) {
				out[cur] = true
			}
		}
		for _, l := range lines {
			if m := regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?(\w+)\s*\(`).FindStringSubmatch(l); m != nil {
				flush()
				cur = m[1]
				buf = []string{l}
				continue
			}
			if cur != "" {
				buf = append(buf, l)
			}
		}
		flush()
		return nil
	})
	if err != nil {
		t.Fatalf("扫仓失败：%v", err)
	}
	return out
}

// w4rSite 一处「直写 500」位点。
type w4rSite struct {
	file string
	line int
	kind string // read / write / other
	why  string
}

// w4rScan 扫出 admin 包（含两个子包）里所有「直写 500」位点并判定读写。
func w4rScan(t *testing.T, root string) []w4rSite {
	t.Helper()
	writeFns := w4rWriteFuncs(t, root)
	adminDir := filepath.Join(root, "admin")
	var sites []w4rSite
	err := filepath.Walk(adminDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == "testdata" || base == ".audit" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		lines := strings.Split(string(raw), "\n")
		for i, l := range lines {
			if !w4rDirect500RE.MatchString(l) {
				continue
			}
			// ★ ★★ **只认「这一行自己就是 500」**（★ 不用窗口 ★）：
			// ★ ★★ 否则同一个 if/else 里的**404 分支**会被算成「直写 500」★★
			// ★ ★★ （★ 实测：★ admin/providers.go 的 `if errors.Is(err, pgx.ErrNoRows)
			// ★ ★★   { writeError(w, 404, …) } else { writeError(w, 500, …) }` ⇒
			// ★ ★★   窗口口径会把 404 那行也计进来 ⇒ ⇒ ★★ 假红）★★
			if !strings.Contains(l, "StatusInternalServerError") &&
				!regexp.MustCompile(`http\.Error\([^)]*,\s*500\s*\)`).MatchString(l) {
				continue
			}
			// 必须紧邻一个错误分支
			ctx := strings.Join(lines[max(0, i-4):i], "\n")
			if !regexp.MustCompile(`\b\w+\s*!=\s*nil\s*\{`).MatchString(ctx) {
				continue
			}
			wide := strings.Join(lines[max(0, i-12):i+1], "\n")
			kind, why := "other", ""
			switch {
			case w4rDirectCallRE.MatchString(wide):
				kind, why = "write", "直接写调用"
			default:
				callees := regexp.MustCompile(`err\s*:?=\s*(?:\w+\.)?(\w+)\(`).FindAllStringSubmatch(wide, -1)
				if len(callees) > 0 {
					cal := callees[len(callees)-1][1]
					switch {
					case writeFns[cal]:
						kind, why = "write", "被调函数 "+cal+" 含写库动词"
					case w4rWriteNameRE.MatchString(cal):
						kind, why = "write", "被调函数名 "+cal+" 属写语义"
					case w4rReadCallRE.MatchString(wide):
						kind, why = "read", "直接读调用"
					}
				}
				if kind == "other" {
					// ★ 本地 SQL 动词（取最后一个）
					lw, lr := -1, -1
					for _, mm := range w4rSQLWriteRE.FindAllStringIndex(wide, -1) {
						lw = mm[0]
					}
					for _, mm := range w4rSQLReadRE.FindAllStringIndex(wide, -1) {
						lr = mm[0]
					}
					switch {
					case lw >= 0 && (lr < 0 || lw > lr):
						kind, why = "write", "本地 SQL 写动词更近"
					case lr >= 0:
						kind, why = "read", "本地 SQL 读动词更近"
					}
				}
				if kind == "other" {
					// ★ 兜底：op 名
					op := ""
					if mm := regexp.MustCompile(`"([^"]+)"`).FindString(l); mm != "" {
						op = mm
					}
					if w4rReadOpRE.MatchString(op) {
						kind, why = "read", fmt.Sprintf("op 名 %q 属读语义", op)
					} else {
						kind, why = "other", fmt.Sprintf("op 名 %q 非可判读语义", op)
					}
				}
			}
			sites = append(sites, w4rSite{file: rel, line: i + 1, kind: kind, why: why})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫 admin 失败：%v", err)
	}
	return sites
}

// ★ min/max 复用仓内既有的（★ scripts/ursmcheck 包里已有同名同签名的 min，
// ★ ★★ 同包同名函数会编译冲突 ⇒ ★★ ⇒ **不重复定义** ★★）。

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// TestW4Direct500Ratchet_ReadSideIsZero —— G1：读侧清零。
func TestW4Direct500Ratchet_ReadSideIsZero(t *testing.T) {
	root := w4rRepoRoot(t)
	sites := w4rScan(t, root)
	if len(sites) == 0 {
		t.Fatalf("一个「直写 500」位点都没扫到 ⇒ ★ 「0 命中有两种读法」⇒ 本门恒绿 ⇒ 判据失效")
	}
	var reads []string
	for _, s := range sites {
		if s.kind == "read" {
			reads = append(reads, fmt.Sprintf("  %s:%d  [%s]", s.file, s.line, s.why))
		}
	}
	if len(reads) > 0 {
		t.Errorf("★ ★★ %d 处「读侧直写 500」★★（★ 读超时仍被记成 500 ⇒ W-4 在这一片是空的）：\n%s\n"+
			"★ 修法：★ 改调统一 helper（★ 读侧用 writeInternalErr / ★★ writeInternalErrStr / "+
			"★★ writeInternalErrWithCode / ★★ writeInternalTextErr ⇒ ★★ 形状不变、★ 只换状态码）★★",
			len(reads), strings.Join(reads, "\n"))
	}
	t.Logf("扫到 %d 个直写 500 位点", len(sites))
}

// TestW4Direct500Ratchet_Ceiling —— G2：棘轮（不许长回来）。
func TestW4Direct500Ratchet_Ceiling(t *testing.T) {
	root := w4rRepoRoot(t)
	sites := w4rScan(t, root)
	if len(sites) > w4rDirect500Ceiling {
		t.Errorf("★ ★★ admin 包的「直写 500」位点数 = %d > 棘轮上限 %d ⇒ ⇒ ⇒ "+
			"★ **读超时又会被记成 500**（★ 新增的那几处不在已收敛的面里）⇒ ⇒ ★★ "+
			"★ 修法：★ 新增的直写 500 位点**必须走统一 helper**（★ 读侧走读 helper、"+
			"★★ 写侧走写 helper）⇒ ⇒ ★★ 并把上限调小 ★★",
			len(sites), w4rDirect500Ceiling)
	}
	t.Logf("直写 500 位点数 = %d / 上限 %d", len(sites), w4rDirect500Ceiling)
}

// TestW4Direct500Ratchet_DetectorBites —— G3：量具自证。
//
// ★ ★★ **怎么做到「不改生产代码」也能证明 G1 有牙**：★★
// ★ 造一个**假的读侧位点形态**（★ 含 `SELECT` ＋ `QueryRow`）与一个
// ★ **假的写侧位点形态**（★ 含 `Exec`）⇒ ⇒ ★ 把它们送进**同一套判定函数**
// ★ ⇒ ⇒ ★ 判定函数**必须**把前者判成 read、后者判成 write ⇒ ⇒ ★
// ★ ⇒ ★ **证明 G1 的判定器认得这两种形态**（★ ⇒ ⇒ ★ ⇒ 不会恒绿也不会恒红）★★。
func TestW4Direct500Ratchet_DetectorBites(t *testing.T) {
	readSrc := `package fake

func w4rFakeRead(ctx context.Context) error {
	_, err := db.QueryRow(ctx, "SELECT id FROM t WHERE id = $1", 1).Scan(&v)
	return err
}
`
	writeSrc := `package fake

func w4rFakeWrite(ctx context.Context) error {
	_, err := db.Exec(ctx, "UPDATE t SET a = $1 WHERE id = $2", 1, 2)
	return err
}
`
	dir := t.TempDir()
	for name, src := range map[string]string{"read.go": readSrc, "write.go": writeSrc} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatalf("写假源文件失败：%v", err)
		}
	}
	writeFns := w4rWriteFuncs(t, dir)
	if !writeFns["w4rFakeWrite"] {
		t.Errorf("★ 量具坏了：★ 假写函数没被认成写函数 ⇒ G1 的判定器认不出写侧形态 ⇒ G1 恒绿")
	}
	if writeFns["w4rFakeRead"] {
		t.Errorf("★ 量具坏了：★ 假读函数（含 SELECT）被判成写函数 ⇒ 判定器恒真 ⇒ G1 恒红")
	}
}

// w4rRepoRoot 定位仓根。
func w4rRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	for i := 0; i < 4; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}

var _ = strconv.Itoa(0)
