package navcountguard

// ★ 本文件是**包内**测试（★ 与 `gate_test.go` 的外部包测试不同 ★）。
//
// ★ 它存在的唯一目的：★ 证明「跨口径对拍自证」**真的有牙齿** ★
//
// ★★ **为什么这道自证必须有牙齿（★ 不许把「自证自己先绿」当成通过 ★）★★
//
//	★ 本包判的是「文档数字 == 锁定值」⇒ ★ 而它用的是**掩码抽取**（★ 为了给行号 ★）
//	★ ⇒ ★ 如果掩码抽取坏掉了（★ 例：忘了抹 <script> 整块 ★）
//	★ ⇒ ★ 它会把 script 里的示例数字也当成口径数字 ⇒ ★ **要么误报、★ 要么漏报** ★
//	★ ⇒ ★ 而「它自己绿」这件事**证明不了它对** ★
//	★ ⇒ ★ ⇒ 所以负控必须**故意把掩码弄坏**、★ 并证明「自证会红」 ★
import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// brokenMasked 是**故意坏掉的**掩码抽取：★ 少抹 <script> 整块 ★。
func brokenMasked(html string) string {
	return MaskedTextWith(html, []*regexp.Regexp{reStyle, reSVG})
}

// TestSelfCheckHasTeeth —— 负控：★ 坏掉的掩码 ⇒ 对拍自证必须抓到它 ★。
//
// ★ 这是「自证不是恒绿」的证据：★ 合成文档里 script 块藏了一个 99 ★
//
//	⇒ 正确掩码：★ script 里的 99 被抹掉 ⇒ 命中集 == 活门口径 ★
//	⇒ 坏掩码：★ 99 留着 ⇒ 命中集 ≠ 活门口径 ⇒ ★ **自证必须报出来** ★
func TestSelfCheckHasTeeth(t *testing.T) {
	html := `<html><body><p>71 个导航入口</p><script>const x = "99 个导航入口";</script></body></html>`
	pat := `(\d+)\s*个(?:导航入口|专家面入口|入口)`
	re := regexp.MustCompile(pat)

	nums := func(s string) []string {
		var out []string
		for _, m := range re.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return out
	}

	good := nums(MaskedText(html))
	collapsed := nums(CollapsedText(html))
	broken := nums(brokenMasked(html))

	if len(good) != 1 || good[0] != "71" {
		t.Fatalf("★ 正控失败：正确掩码应只命中正文的 71（script 里的 99 不该计入）⇒ 实际 %v", good)
	}
	if strings.Join(good, ",") != strings.Join(collapsed, ",") {
		t.Fatalf("★ 正控失败：正确掩码与活门口径的命中集应相等 ⇒ %v vs %v", good, collapsed)
	}
	if strings.Join(broken, ",") == strings.Join(collapsed, ",") {
		t.Fatalf("★ 负控失败：坏掩码（少抹 script）的命中集仍与活门相等 ⇒ 对拍自证【没有牙齿】⇒ %v", broken)
	}
	t.Logf("★ 正确掩码 %v ／ 活门 %v ／ 坏掩码 %v ⇒ 自证能区分「好掩码」与「坏掩码」", good, collapsed, broken)
}

// TestJudgeReportsSelfCheckFailure —— 负控：★ 把掩码换成坏的那个、★ Judge 必须自己红 ★。
//
// ★ 这是「**门自己**会红」的证据：★ 不是靠人眼发现差异、★ 而是门**自己**报出来 ★。
func TestJudgeReportsSelfCheckFailure(t *testing.T) {
	dir := t.TempDir()
	html := `<html><body><p>71 个导航入口</p><script>const x = "99 个导航入口";</script></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "d.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}

	lock := &Lock{
		Items: 71,
		Docs:  []Doc{{File: "d.html", Label: "合成稿"}},
		CountRules: []Rule{{
			Label:   "专家面条目数",
			Pattern: `(\d+)\s*个(?:导航入口|专家面入口|入口)`,
			Key:     "items",
		}},
		Decomposition: Decomposition{Pattern: `(\d+)\s*组\s*(\d+)\s*项`},
	}

	// ① 正控：好掩码 ⇒ 无 finding、无 err
	findings, errs := Judge(lock, dir)
	if len(errs) != 0 {
		t.Fatalf("★ 正控失败：好掩码下不该有自证失败 ⇒ %v", errs)
	}
	if len(findings) != 0 {
		t.Fatalf("★ 正控失败：合成稿写的 71 与锁定值一致 ⇒ 不该有 finding ⇒ %v", findings)
	}

	// ② 负控：把掩码换成坏的那个 ⇒ Judge 必须自己报「对拍自证失败」
	orig := maskFn
	maskFn = brokenMasked
	defer func() { maskFn = orig }()

	findings2, errs2 := Judge(lock, dir)
	if len(errs2) == 0 {
		t.Fatalf("★ 负控失败：坏掩码下 Judge 应当报「对拍自证失败」⇒ 实际 findings=%v errs=%v", findings2, errs2)
	}
	found := false
	for _, e := range errs2 {
		if strings.Contains(e.Error(), "对拍自证失败") {
			found = true
		}
	}
	if !found {
		t.Fatalf("★ 负控失败：报错内容里应含「对拍自证失败」⇒ %v", errs2)
	}
	t.Logf("★ 坏掩码下 Judge 自己报：%v", errs2[0])
}
