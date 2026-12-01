package navcountguard

import (
	"regexp"
	"strings"
)

// 抽取用的正则（★ 与 TS 侧 `docText` **同形** ★）。
//
// ★ 为什么剥 style/script/svg 整块：★ 那三块里的数字**不是正文口径**
//
//	（★ 例：<style> 里的 CSS 数值、<script> 里的示例常量 ★）。
//
// ★ 为什么剥标签：★ 稿子把数字包在 <span class="num">71</span> 里
//
//	⇒ 不剥标签就看不见「71 项」这种措辞。
var (
	reStyle    = regexp.MustCompile(`(?s)<style[^>]*>.*?</style>`)
	reScript   = regexp.MustCompile(`(?s)<script[^>]*>.*?</script>`)
	reSVG      = regexp.MustCompile(`(?s)<svg[^>]*>.*?</svg>`)
	reTag      = regexp.MustCompile(`<[^>]+>`)
	reInlineWS = regexp.MustCompile(`[ \t]+`)
)

// maskBlocks 是掩码抽取要「整块抹掉」的三类块（★ 顺序固定 ★）。
var maskBlocks = []*regexp.Regexp{reStyle, reScript, reSVG}

// CollapsedText 是**活门口径**的抽取：★ 剥整块 → 剥标签 → 折叠行内空白 ★。
//
// ★ 这一份与 TS 活门的 `docText` 逐条同源（★ 同样的三个整块、同样的标签式、同样的折叠式 ★）
//
//	⇒ ★ 它是【跨语言对拍】的一边 ★。
func CollapsedText(html string) string {
	s := reStyle.ReplaceAllString(html, " ")
	s = reScript.ReplaceAllString(s, " ")
	s = reSVG.ReplaceAllString(s, " ")
	s = reTag.ReplaceAllString(s, " ")
	return reInlineWS.ReplaceAllString(s, " ")
}

// MaskedText 是**定位口径**的抽取：★ 与上面同形、★ 但换成**等长空白** ★
// ⇒ 掩码文本的每个下标仍对应原文的同一位置 ⇒ ⇒ 能给出**行号 + 那一行原文** ★。
//
// ★ 等长替换必须**保留换行**（★ 换行原样留下、★ 其余字符变空格 ★）：
//
//	否则整块（★ <svg> 那种几十行的 ★）里的换行被一并抹掉
//	⇒ ⇒ **后面所有行的行号都会偏**（★ L249 轮在 .mjs 侧踩过这个坑、★ 实测报 445 而真实是 939 ★）。
func MaskedText(html string) string {
	return MaskedTextWith(html, maskBlocks)
}

// maskFn 是掩码抽取的**注入点**（★ 变量、★ 不是常量 ★）。
//
// ★ 它存在的唯一理由：★ 「掩码 vs 折叠」的对拍自证**必须有牙齿** ★
//
//	⇒ ⇒ 负控要能**故意造一个坏掩码**、★ 并证明自证会抓到它 ★
//	⇒ ⇒ 若抽取写死在调用点、★ 那道自证就永远验不到自己 ★
//	⇒ ⇒ **只在负控里被临时替换**、★ 测完立刻还原 ★。
var maskFn = MaskedText

// MaskedTextWith 是 MaskedText 的可注入版本（★ 给负控用：★ 故意少抹一块 ★）。
//
// ★ 为什么留这个可注入口：★ 「掩码 vs 折叠」的对拍自证**必须有牙齿** ★
//
//	⇒ ⇒ 负控要能**故意造一个坏掩码**、★ 并证明自证会抓到它 ★
//	⇒ ⇒ 若没有这个口子、★ 那道自证就是「自证自己先绿」★。
func MaskedTextWith(html string, blocks []*regexp.Regexp) string {
	out := []byte(html)
	for _, re := range blocks {
		out = re.ReplaceAllFunc(out, func(m []byte) []byte {
			b := make([]byte, len(m))
			for i, c := range m {
				if c == '\n' {
					b[i] = '\n'
				} else {
					b[i] = ' '
				}
			}
			return b
		})
	}
	out = reTag.ReplaceAllFunc(out, func(m []byte) []byte {
		b := make([]byte, len(m))
		for i, c := range m {
			if c == '\n' {
				b[i] = '\n'
			} else {
				b[i] = ' '
			}
		}
		return b
	})
	return string(out)
}

// LineOf 返回掩码下标对应的**原文行号**（★ 1 起 ★）。
func LineOf(masked string, index int) int {
	if index > len(masked) {
		index = len(masked)
	}
	return 1 + strings.Count(masked[:index], "\n")
}
