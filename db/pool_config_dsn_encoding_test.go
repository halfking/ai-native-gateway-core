package db

// ★★ db/pool_config_dsn_encoding_test.go —— ★ 部署面口令编码的**库级往返**守卫 ★★
//
// ★★ 它守的是什么（★ 2026-12-06 L377 轮 ★）★★
//
// ★ L373 轮发现：★ compose 把口令**原样**拼进 DSN（★ postgres://llm_gateway:<口令>@… ★）
// ★ 而 pgx 走 url.Parse ⇒ ★ ⇒ 口令里的裸 @ / / / # 会把 host 段**错切** ★
// ★ L376 轮据此在 `scripts/local-v4-build.sh` 里加了一道 percent-encode ★
// ★ ⇒ ★ 但那一步**只验过「pgx 会自己解码」**（★ 代码阅读 ★）、★ **没验过
// ★ 「encode 之后拼出来的 DSN 真能还原成原口令」** ★ ⇒ ★ 本文件补这一条 ★
//
// ★ 为什么这条要落到 Go 里：★ 判定「host 段有没有被错切」需要的是 **pgx 自己的
// ★ 解析结果** ⇒ ★ python 门看不见它 ⇒ ★ 只能在 Go 里对着 `newPoolConfig`
// ★ （★ 生产链 db.Open → db/pool_config.go → pgxpool.ParseConfig ★）断言 ★
//
// ★★ 负控不是装饰：★★
// ★ 「未编码会破」这一条**不是推演**、★ 是本文件用 pgx 实测出来的：★
// ★   ★ 裸 @ / / / # ⇒ **静默错切**（★ host 变成 "ss"、★ db 变成 "w" ★）
// ★   ★ 裸 % ⇒ **解析直接报错**（★ invalid URL escape ★）
// ★   ★ 裸空格 / 制表符 / 双引号 ⇒ **解析直接报错**（★ invalid userinfo ★）
// ★ ⇒ ★ 而 `&` / `:` / `+` / `!` / `'` 这几个在 URL userinfo 里**本来就合法**、
// ★ ⇒ ★ 未编码也能往返 ⇒ ★ ⇒ ★ **「encode 之后一定更安全」是错的、★
// ★ 「encode 之后一定更正确」才是对的** ★ ★★

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// dsnEncodingCase 是一条「口令原文 ↔ 部署脚本产出的 percent-encoded 形态」。
//
// ★ quoted 列**不是手抄**：★ 是本机 python3 的
// ★ `urllib.parse.quote(raw, safe="")` **逐条实测产出**的（★ 2026-12-06 ★）
// ★ ⇒ ★ 与 `scripts/local-v4-build.sh` 里那一行**同一个**函数、★ 同一套规则 ★
type dsnEncodingCase struct {
	raw    string
	quoted string
}

var dsnEncodingCases = []dsnEncodingCase{
	{"p@ss/w#rd", "p%40ss%2Fw%23rd"},
	{"a%b", "a%25b"},
	{"x y", "x%20y"},
	{"q?r", "q%3Fr"},
	{"s&t", "s%26t"},
	{"u:v", "u%3Av"},
	{"p+ss", "p%2Bss"},
	{"Aa1!Zz9_-.~", "Aa1%21Zz9_-.~"},
	{"tab\there", "tab%09here"},
	{"quote'and\"dq", "quote%27and%22dq"},
}

// dsnRawBreaks 标出「**未编码**就会解析不出正确结果」的那些口令（★ 实测 ★）。
//
// ★ 这一列是**负控清单**：★ 本文件断言它们在未编码形态下**必须**解析不出
// ★ (user=llm_gateway, password=原文, host=llm-gateway-pg) ★
// ★ ⇒ ★ 若哪天 pgx 改了行为、★ 这些口令不再破、★ 本文件会**红** ⇒ ★
// ★ ⇒ ★ 那不是「修好了」、★ 是「负控失效了」⇒ ★ 该重新评估还要不要 encode ★
var dsnRawBreaks = map[string]bool{
	"p@ss/w#rd":     true, // ★ 静默错切：★ host 变 "ss"、★ db 变 "w" ★
	"a%b":           true, // ★ invalid URL escape "%b" ★
	"x y":           true, // ★ invalid userinfo ★
	"q?r":           true, // ★ invalid port ":q" after host ★
	"tab\there":     true, // ★ invalid control character in URL ★
	"quote'and\"dq": true, // ★ invalid userinfo ★
}

const dsnEncodingHost = "llm-gateway-pg"

// TestNewPoolConfigDecodesPercentEncodedPassword 是**正向**判据：
// ★ 部署脚本产出的 percent-encoded 口令 ⇒ 拼进 DSN ⇒ **必须**被 pgx 精确还原。
func TestNewPoolConfigDecodesPercentEncodedPassword(t *testing.T) {
	for _, tc := range dsnEncodingCases {
		dsn := "postgres://llm_gateway:" + tc.quoted + "@" + dsnEncodingHost + ":5432/llm_gateway?sslmode=disable"
		cfg, err := newPoolConfig(dsn)
		if err != nil {
			t.Errorf("★ percent-encoded 口令 %q 解析失败：★ %v ★", tc.raw, err)
			continue
		}
		cc := cfg.ConnConfig
		if cc.User != "llm_gateway" {
			t.Errorf("★ 口令 %q：★ user ＝ %q、★ 期望 llm_gateway ★", tc.raw, cc.User)
		}
		if cc.Password != tc.raw {
			t.Errorf("★ 口令 %q：★ 解出来是 %q、★ 期望逐字相同 ★", tc.raw, cc.Password)
		}
		if cc.Host != dsnEncodingHost {
			t.Errorf("★ 口令 %q：★ host ＝ %q、★ 期望 %s（★ host 段被错切 ★）★", tc.raw, cc.Host, dsnEncodingHost)
		}
		if cc.Port != 5432 {
			t.Errorf("★ 口令 %q：★ port ＝ %d、★ 期望 5432 ★", tc.raw, cc.Port)
		}
		if cc.Database != "llm_gateway" {
			t.Errorf("★ 口令 %q：★ database ＝ %q、★ 期望 llm_gateway ★", tc.raw, cc.Database)
		}
	}
}

// TestNewPoolConfigRawPasswordMisparses 是**负控**：★ 未编码的口令 ⇒
// ★ 对清单里的那些口令 ⇒ **必须**解析不出正确结果（★ 报错或错切都算 ★）。
func TestNewPoolConfigRawPasswordMisparses(t *testing.T) {
	for _, tc := range dsnEncodingCases {
		if !dsnRawBreaks[tc.raw] {
			continue
		}
		dsn := "postgres://llm_gateway:" + tc.raw + "@" + dsnEncodingHost + ":5432/llm_gateway?sslmode=disable"
		cfg, err := newPoolConfig(dsn)
		if err != nil {
			continue // ★ 解析直接报错 ⇒ 确实「没往返」⇒ 负控成立 ★
		}
		cc := cfg.ConnConfig
		if cc.User == "llm_gateway" && cc.Password == tc.raw && cc.Host == dsnEncodingHost {
			t.Errorf("★ 负控失效：★ 裸口令 %q 未编码也解析出了正确结果（★ pgx 行为变了、★ 该重评 encode 的必要性 ★）★", tc.raw)
		}
	}
}

// TestDSNEncodingQuoteMatchesPythonQuote 是**跨语言口径**判据：
// ★ Go 侧记的 quoted 值必须与 **部署脚本实际跑的那行 python** 跑出来的结果一致 ★
// ★ ⇒ ★ 部署脚本（★ python ★）与网关（★ Go ★）用的是同一套编码规则 ★
//
// ★ ★ 为什么不能只比两张手抄表（★ L377 轮第一版的缺陷 ★）★★
// ★   两张表都是手写的 ⇒ ★ **改掉其中一张、★ 测试照样绿** ⇒ ★ 它守不住任何东西 ★
// ★   ⇒ ★ 本版改成：**当场跑脚本里那行 python**、★ 再拿它的输出对表 ★
// ★   ⇒ ★ python 不在 ⇒ ★ 显式 Skip（★ 而不是假装通过 ★）
//
// ★ ★ 而且还要守住「脚本那行 python 本身没被换掉」：★★
// ★   脚本若把 `urllib.parse.quote` 换成别的编码器、★ 本测试跑的仍是旧表达式 ★
// ★   ⇒ ★ 那就又变成「单边绿、合起来坏」⇒ ★ 故先从脚本里**抽出**那行表达式、
// ★   ★ 拿它去跑 ★ ⇒ ★ 脚本换编码器时本测试会红 ★★
func TestDSNEncodingQuoteMatchesPythonQuote(t *testing.T) {
	const scriptRel = "../scripts/local-v4-build.sh"
	raw, err := os.ReadFile(scriptRel)
	if err != nil {
		t.Fatalf("★ 读部署脚本失败（★ %v ★）★", err)
	}
	m := regexp.MustCompile(`python3\s+-c\s+'([^']+)'`).FindSubmatch(raw)
	if m == nil {
		t.Fatalf("★ 部署脚本里找不到 `python3 -c '…'` 那行（★ 编码器被换掉了？ ★）★")
	}
	expr := string(m[1])

	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skipf("★ 本机没有 python3 ⇒ ★ 跨语言口径判据**跳过**（★ 不当成通过 ★）：★ %v ★", err)
	}
	for _, tc := range dsnEncodingCases {
		cmd := exec.Command(py, "-c", expr, tc.raw)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("★ 用脚本那行 python 算 %q 失败：★ %v ★", tc.raw, err)
		}
		got := strings.TrimRight(string(out), "\n")
		if got != tc.quoted {
			t.Errorf("★ 用例 %q：★ Go 侧记的是 %q、★ **脚本那行 python 实跑是 %q** ★（★ 跨语言口径漂了 ★）★",
				tc.raw, tc.quoted, got)
		}
	}
}
