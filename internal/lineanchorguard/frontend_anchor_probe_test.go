package lineanchorguard_test

import (
	"fmt"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// TestFrontendAnchorReadings 打印前端侧人口的读数（★ 探针 ★）。
func TestFrontendAnchorReadings(t *testing.T) {
	root := repoRoot(t)
	c := feCurrent(t, root)
	fmt.Printf("total-b=%d total-a=%d\n", c.TotalB, c.TotalA)
	fmt.Printf("b-in-comment=%d b-in-string=%d\n", c.BInComment, c.BInString)
	fmt.Printf("a-in-comment=%d a-in-string=%d\n", c.AInComment, c.AInString)
	fmt.Printf("b-dir:admin=%d b-dir:cmd=%d b-dir:domains=%d b-dir:other=%d\n",
		c.BByDir["admin"], c.BByDir["cmd"], c.BByDir["domains"], c.BByDir["other"])
	fmt.Printf("b-file:test=%d b-file:source=%d\n", c.BTestFiles, c.BSourceFiles)
	fmt.Printf("b-range:single=%d b-range:interval=%d\n", c.BSingleLine, c.BRange)
}

// TestFrontendAnchorScannerBucketReadings 打印**扫描器侧**各桶的读数（★ 探针 ★）。
//
// ★ 它存在的理由：★ C4 那道门【逐条对账】两个口径 ★
// ⇒ ★ 而「对账的结果长什么样」必须**可复算**、★ 不能只留一个 PASS/FAIL ★
// ⇒ ★ ⇒ ★ 所以这里把【扫描器每个桶多少条】和【两套口径差在哪】都打出来 ★★
//
// ★★★ **★ 而【本探针实测出来的那个「差一条对」】是本轮最要紧的一条证据 ★★★ ★★：
//
// ★ 扫描器的 `Judge` 是**先解析路径、★ 再看锚点** ⇒ ★
//
//	★ 「路径不可解析」那条**即使有锚**（★ 它落在「不判」桶里、★ 却不在前端侧人口里 ★）★
//	★ 而「行号越界」那条**没有锚**（★ 它落在前端侧人口里、★ 却不在两个「无锚」桶里 ★）★
//
// ⇒ ★ ⇒ ★ **⇒ 两个集合【数值相同】、★ 但【不是同一个集合】** ⇒ ★ ⇒ **「逐条同集」是错的写法** ★★
func TestFrontendAnchorScannerBucketReadings(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	buckets := map[lineanchorguard.Bucket]int{}
	for _, f := range findings {
		buckets[f.Bucket]++
	}
	fmt.Printf("scanner-total=%d\n", len(findings))
	for _, b := range []lineanchorguard.Bucket{
		lineanchorguard.BucketNoAnchor,
		lineanchorguard.BucketAnchorlessVoid,
		lineanchorguard.BucketPathUnresolved,
		lineanchorguard.BucketRangeInvalid,
	} {
		fmt.Printf("scanner-bucket %s=%d\n", b, buckets[b])
	}

	counts := feCurrent(t, root)
	scannerKeys := map[string]bool{}
	otherUnjudged := map[string]bool{}
	for _, f := range findings {
		rel := filepath.ToSlash(filepath.Join(lineanchorguard.SourceRoot, f.Ref.File))
		k := rel + ":" + strconv.Itoa(f.Ref.Line) + " " + f.Ref.Raw
		switch f.Bucket {
		case lineanchorguard.BucketNoAnchor, lineanchorguard.BucketAnchorlessVoid:
			scannerKeys[k] = true
		case lineanchorguard.BucketPathUnresolved, lineanchorguard.BucketRangeInvalid:
			otherUnjudged[k] = true
		}
	}
	missing, extra, onlyOther := 0, 0, 0
	for k := range scannerKeys {
		if !counts.Keys[k] {
			missing++
		}
	}
	for k := range counts.Keys {
		if scannerKeys[k] {
			continue
		}
		if otherUnjudged[k] {
			onlyOther++
			continue
		}
		extra++
	}
	fmt.Printf("c4 scanner-no-anchor-keys=%d frontend-population-keys=%d\n", len(scannerKeys), len(counts.Keys))
	fmt.Printf("c4 missing=%d extra=%d frontend-only-but-other-unjudged=%d\n", missing, extra, onlyOther)
}
