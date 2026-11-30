// Package tssource 提供「读 TypeScript 源码时先剥掉注释」的能力。
//
// ★★ **为什么需要（★ 2026-12-01 12h 审计轮 F1/F2 的门都踩到了这个坑 ★）★★
//
//	★ 门要判的是**代码**，不是**散文**。★ 而仓内前端源码的注释密度极高
//	  （★ 大量 `★` 开头的说明段 ★）⇒ ⇒ **注释里出现的锚点字符串会骗过
//	  「按文本找锚点」的判据** ★
//
//	★ 真实踩坑（★ F2 的门第一次跑就红了 ★）：★
//	  `useTurnTitleSummary.ts` 的**注释里**有一句
//	  「在途 `listSessionTurns(...).then(...)` 落地时仍会 `cache.set(sessionId, map)`」
//	  ⇒ ★ 而这段注释**排在真正的代码之前** ⇒ ★ 「`cache.set(` 的第一次出现」
//	  落在注释里 ⇒ ★ 判据把注释当成写回点 ⇒ ★ **假红** ★
//
//	★ 反向风险同样真实：★ 若注释里写了「该调用应写成 `withRequestDeadline(`」
//	  ⇒ ★ 而代码里真的没写 ⇒ ★ 「按文本找调用」会**假绿** ⇒ ★ 门形同虚设 ★
//
//	★ ⇒ 所以：★ **判源码形态的门，一律先剥注释再看** ★
//	★ ⇒ ★ 本包就是这一层的**唯一实现**（★ 不在两个门包里各写一份 ——
//	  ★ 那正是 W-4 轮「三个包各写一份同名 helper ⇒ 必然漂移」的老坑 ★）★
package tssource

// StripComments 剥掉 TypeScript 源码里的注释（★ 行注释 ＋ 块注释 ★），
// **保留字符串/模板字面量原样**（★ 否则会把字面量里的 `//` 当成行注释 ★）。
//
// ★ 实现口径：★ 单趟扫描，★ 跟踪三种字面量状态（★ 单引号 / 双引号 / 反引号 ★）
//
//	⇒ ⇒ 只有在「不在字面量里」时，`//` 与 `/*` 才被当作注释起点 ★
//	⇒ ⇒ **行尾注释一律替换成等长空白**（★ 保留行号 ⇒ 上游报的行列不错位 ★）
func StripComments(src string) string {
	out := make([]byte, 0, len(src))
	i := 0
	n := len(src)
	for i < n {
		c := src[i]
		switch c {
		case '\'', '"', '`':
			// 字面量：原样复制到闭合引号（★ 处理反引号里的 `\` 转义 ★）。
			quote := c
			out = append(out, c)
			i++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					out = append(out, src[i], src[i+1])
					i += 2
					continue
				}
				out = append(out, src[i])
				if src[i] == quote {
					i++
					break
				}
				i++
			}

		case '/':
			if i+1 < n && src[i+1] == '/' {
				// 行注释：整行替换成空白（★ 保留换行 ⇒ 行号不变 ★）。
				for i < n && src[i] != '\n' {
					out = append(out, ' ')
					i++
				}
				continue
			}
			if i+1 < n && src[i+1] == '*' {
				// 块注释：连同 `*/` 一起替换成空白。
				out = append(out, ' ', ' ')
				i += 2
				for i < n {
					if i+1 < n && src[i] == '*' && src[i+1] == '/' {
						out = append(out, ' ', ' ')
						i += 2
						break
					}
					if src[i] == '\n' {
						out = append(out, '\n')
					} else {
						out = append(out, ' ')
					}
					i++
				}
				continue
			}
			out = append(out, c)
			i++

		default:
			out = append(out, c)
			i++
		}
	}
	return string(out)
}
