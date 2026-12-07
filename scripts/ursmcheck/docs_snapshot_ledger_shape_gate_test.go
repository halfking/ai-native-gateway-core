package ursm_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestDocsSnapshotLedgerShapeIsIntact 是「快照登记册结构完整性」门。
//
// ★ 为什么单独造一道门（2026-12-06 续轮五 实测由来）：
//
//	`TestDocsSnapshotLedgerMatchesReality` 内部（docsSnapReadLedger）**已经**有列数判据
//	（`len(f) < 6` ⇒ 记一条 bad ⇒ continue ⇒ **该行整行不参与登记**）。
//	⇒ ★ 所以「整册被降成 5 列」这件事**它抓得住**；
//	⇒ ★ **但抓不住得好**：★ 那次它报出来的是**几百条「仓里 X 含行号引用但没登记」**，
//	★ 而**真正的原因（列数不对）只是其中一条 bad** ⇒ ⇒ ★ **噪声淹没了信号**。
//
//	⇒ ★ 本门的职责：**把结构问题单独、完整、安静地报出来** ⇒
//	★ ① 每行**必须恰好 6 列**（★ 第 6 列＝note，★ 它是空值也必须存在）；，
//	★ ② 表头**必须恰好 1 行**且逐字为 `file\tsnapshot_sha\tsnapshot_date\trefs\tanchored_refs\tnote`；
//	★ ③ **同一路径不得出现两行**（★ 合并期「两侧各补同一行」会产出这种重复 ⇒ 详见台账 §8.8.7）；
//	★ ④ `refs` / `anchored_refs` **必须是非负整数**；
//	★ ⑤ **路径不得重复**（★ 与 ③ 互为对照：★ ③ 报重复行、★ ⑤ 报重复路径）。
//
// ★ 判据不许有牙的形态：★ **空集 ⇒ rc≠0 守卫** ——
//
//	★ 若登记册读出来是 0 行数据行 ⇒ 那是「册空了」而不是「册很干净」⇒ **必须判红**。
func TestDocsSnapshotLedgerShapeIsIntact(t *testing.T) {
	root := docsSnapRoot(t)
	path := filepath.Join(root, docsSnapLedgerFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s：%v", docsSnapLedgerFile, err)
	}
	lines := strings.Split(string(raw), "\n")

	const wantHeader = "file\tsnapshot_sha\tsnapshot_date\trefs\tanchored_refs\tnote"
	var (
		headerSeen int
		headerBad  []string
		rowBad     []string
		rows       int
		seenPath   = map[string]int{}
	)

	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		f := strings.Split(ln, "\t")
		if i == 0 {
			headerSeen++
			if ln != wantHeader {
				headerBad = append(headerBad, "第 1 行表头逐字不符：\n★ 期望："+wantHeader+"\n★ 实际："+ln)
			}
			continue
		}
		rows++
		// ── ① 列数必须恰好 6 ──
		if len(f) != 6 {
			rowBad = append(rowBad, "第 "+strconv.Itoa(i+1)+" 行只有 "+strconv.Itoa(len(f))+
				" 列（★ 期望恰好 6 列 ★）⇒ ★ **整行不会被当成登记项** ⇒ ★ **该文档在门眼里就是「没登记」** ⇒ ★ 路径："+f[0])
			continue
		}
		// ── ④ refs / anchored 必须是非负整数 ──
		for _, col := range []struct {
			idx  int
			name string
		}{{3, "refs"}, {4, "anchored_refs"}} {
			v, err := strconv.Atoi(f[col.idx])
			if err != nil || v < 0 {
				rowBad = append(rowBad, "第 "+strconv.Itoa(i+1)+" 行的 "+col.name+
					" 不是非负整数：\""+f[col.idx]+"\" ⇒ 路径："+f[0])
			}
		}
		// ── ③⑤ 路径不得重复 ──
		if prev, dup := seenPath[f[0]]; dup {
			rowBad = append(rowBad, "路径重复出现：\""+f[0]+"\"（★ 第 "+strconv.Itoa(prev)+
				" 行与第 "+strconv.Itoa(i+1)+" 行 ★）⇒ ★ 常见成因：**共享仓合并时两侧各补了同一行** ⇒ ★ **git 只保证不丢行、不保证不重复** ⇒ 路径："+f[0])
		} else {
			seenPath[f[0]] = i + 1
		}
	}

	// ── ② 表头必须恰好 1 行 ──
	if headerSeen != 1 {
		headerBad = append(headerBad, "表头行数 = "+strconv.Itoa(headerSeen)+"（★ 期望恰好 1 行 ★）⇒ ★ 重复表头 ⇒ 解析时第 2 个表头会被当成数据行 ★")
	}
	// ── 判据要有牙：空集 ⇒ 判红（★ 「册空了」不是「册很干净」★）──
	if rows == 0 {
		rowBad = append(rowBad, "★ 登记册**没有任何数据行** ⇒ ★ 这是「册空了」、不是「册很干净」 ⇒ ★ 必须判红 ★")
	}

	for _, b := range headerBad {
		t.Errorf("★ 登记册结构：%s", b)
	}
	for _, b := range rowBad {
		t.Errorf("★ 登记册结构：%s", b)
	}
	if len(headerBad) == 0 && len(rowBad) == 0 {
		t.Logf("★ 登记册结构完好：★ 表头 1 行、★ 数据 %d 行、★ 每行恰好 6 列、★ 路径零重复、★ 数值全为非负整数 ★", rows)
	}
}
