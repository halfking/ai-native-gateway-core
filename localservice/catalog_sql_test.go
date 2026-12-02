package localservice

// catalog_sql_test.go —— 迁移里「本地目录条目」的 SQL 解析（★ 只服务测试面 ★）。
//
// ★ 为什么需要它（★ 2026-12-02 第 155 轮审计轮 ★）：★ 门
//
//	TestDefaultPortsMatchCatalogMigration
//
//   原来只会认 **UPDATE 形态**（★ `capabilities = ('{…}'::jsonb) WHERE code='x'` ★）
//   ⇒ ⇒ migration 911 用的是**多行 INSERT 形态** ⇒ ⇒ 门**从来没看见**
//   macos-say 与 whisper.cpp ⇒ ⇒ 门是**假绿** ★ ⇒ ★ 而 macos-say 恰恰是
//   「被 /health ⇒ MLX 松判据抢走」的那一族 ★ ⇒ ★ 盲区与缺陷**同一个方向** ★
//
// ★ 这个解析器**不进生产代码**（★ 门是校验器、★ 生产链路读的是 DB ★）。

import (
	"strings"
	"testing"
)

// sqlInsertRow 是「INSERT INTO t (cols…) VALUES (f1, f2, …)」里的一行。
type sqlInsertRow struct {
	// Columns 是显式列名（★ 按出现顺序 ★）。
	Columns []string
	// Fields 是该行的字段值（★ 原始字面量、★ 未去引号 ★）⇒ 与 Columns 一一对应。
	Fields []string
}

// Field 按列名取值（★ 取不到 ⇒ ok=false ★）。
func (r sqlInsertRow) Field(name string) (string, bool) {
	for i, c := range r.Columns {
		if !strings.EqualFold(strings.TrimSpace(c), name) {
			continue
		}
		if i >= len(r.Fields) {
			return "", false
		}
		return r.Fields[i], true
	}
	return "", false
}

// sqlInsertRows 抽出文件里所有「INSERT INTO <table> (cols…) VALUES (…), (…)」的行。
//
// ★ 只认**显式列名**的形态（★ 没有列名的 INSERT 无法按名取值 ★）⇒
//
//	★ migration 911 是显式列名 ✔；★ seed 文件那种「VALUES 直接给全表列序」
//	的形态**不在射程内**（★ 门只扫迁移目录 ★）
//
// ★ 逐字符扫（★ 而不是一条大正则 ★）：★ SQL 字面量里可以藏任何字符
//
//	（★ 逗号、括号、换行 ★）⇒ ★ 正则会在 notes 里踩雷 ⇒ ★ 手工扫更稳 ★
func sqlInsertRows(raw, table string) []sqlInsertRow {
	raw = sqlStripComments(raw)
	var out []sqlInsertRow
	i := 0
	for i < len(raw) {
		idx := strings.Index(strings.ToUpper(raw[i:]), "INSERT")
		if idx < 0 {
			return out
		}
		i += idx
		j := sqlSkipSpace(raw, i+len("INSERT"))
		if !sqlKeywordAt(raw, j, "INTO") {
			i = j
			continue
		}
		j = sqlSkipSpace(raw, j+len("INTO"))
		identEnd := sqlIdentEnd(raw, j)
		ident := strings.Trim(raw[j:identEnd], `"`)
		// ★ 表名可能带 schema 限定（★ `public.provider_catalog` ★）⇒ ★ 只比
		//   **最后一段**（★ 否则整份迁移都扫不到 ★）。
		if dot := strings.LastIndex(ident, "."); dot >= 0 {
			ident = ident[dot+1:]
		}
		if !strings.EqualFold(ident, table) {
			i = identEnd
			continue
		}
		j = sqlSkipSpace(raw, identEnd)
		if j >= len(raw) || raw[j] != '(' {
			i = j
			continue
		}
		cols, next, ok := sqlBalanced(raw, j)
		if !ok {
			return out
		}
		j = sqlSkipSpace(raw, next)
		if !sqlKeywordAt(raw, j, "VALUES") {
			i = j
			continue
		}
		j = sqlSkipSpace(raw, j+len("VALUES"))
		colNames := sqlSplitTop(cols)
		for {
			j = sqlSkipSpace(raw, j)
			if j >= len(raw) || raw[j] != '(' {
				break
			}
			body, next, ok := sqlBalanced(raw, j)
			if !ok {
				return out
			}
			fields := sqlSplitTop(body)
			if len(fields) == len(colNames) {
				out = append(out, sqlInsertRow{Columns: colNames, Fields: fields})
			}
			j = sqlSkipSpace(raw, next)
			if j < len(raw) && raw[j] == ',' {
				k := sqlSkipSpace(raw, j+1)
				if k < len(raw) && raw[k] == '(' {
					j = k
					continue
				}
			}
			break
		}
		i = j
	}
	return out
}

// sqlStripComments 去掉 SQL 注释（★ 保留字符串字面量里的内容 ★）。
func sqlStripComments(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); {
		switch {
		case strings.HasPrefix(raw[i:], "--"):
			j := strings.IndexByte(raw[i:], '\n')
			if j < 0 {
				return b.String()
			}
			b.WriteByte('\n')
			i += j + 1
		case strings.HasPrefix(raw[i:], "/*"):
			j := strings.Index(raw[i+2:], "*/")
			if j < 0 {
				return b.String()
			}
			b.WriteByte(' ')
			i += 2 + j + 2
		case raw[i] == '\'':
			end := sqlQuoteEnd(raw, i)
			if end < 0 {
				b.WriteString(raw[i:])
				return b.String()
			}
			b.WriteString(raw[i : end+1])
			i = end + 1
		default:
			b.WriteByte(raw[i])
			i++
		}
	}
	return b.String()
}

// sqlSkipSpace 跳过空白。
func sqlSkipSpace(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// sqlKeywordAt 判断 s[i:] 处是否是给定关键字（★ 大小写不敏感 ★）。
func sqlKeywordAt(s string, i int, kw string) bool {
	if i+len(kw) > len(s) {
		return false
	}
	if !strings.EqualFold(s[i:i+len(kw)], kw) {
		return false
	}
	if i+len(kw) < len(s) {
		switch c := s[i+len(kw)]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
			return false
		}
	}
	return true
}

// sqlIdentEnd 返回标识符（★ 表名/列名 ★）的结束位置。
func sqlIdentEnd(s string, i int) int {
	for i < len(s) {
		switch c := s[i]; c {
		case ' ', '\t', '\n', '\r', '(', ')', ',', ';':
			return i
		}
		i++
	}
	return i
}

// sqlQuoteEnd 返回 s[i] 处单引号字符串**收尾引号**的下标（★ 未闭合 ⇒ -1 ★）。
func sqlQuoteEnd(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		if s[j] != '\'' {
			continue
		}
		if j+1 < len(s) && s[j+1] == '\'' {
			j++ // ★ '' 是转义的单引号 ★
			continue
		}
		return j
	}
	return -1
}

// sqlBalanced 返回 s[i] 处 '(' … ')' 的**内容**与结束位置（★ i 必须指向 '(' ★）。
func sqlBalanced(s string, i int) (string, int, bool) {
	if i >= len(s) || s[i] != '(' {
		return "", i, false
	}
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '\'':
			end := sqlQuoteEnd(s, j)
			if end < 0 {
				return "", j, false
			}
			j = end
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[i+1 : j], j + 1, true
			}
		}
	}
	return "", len(s), false
}

// sqlSplitTop 按**顶层**逗号切分（★ 引号内与括号内的逗号不算 ★）。
func sqlSplitTop(s string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			end := sqlQuoteEnd(s, i)
			if end < 0 {
				return nil
			}
			i = end
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	out = append(out, strings.TrimSpace(s[start:]))
	return out
}

// sqlUnquote 去掉单引号包裹（★ NULL / 数字原样返回 ★）。
func sqlUnquote(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || v[0] != '\'' {
		return v
	}
	end := sqlQuoteEnd(v, 0)
	if end < 0 {
		return ""
	}
	return v[1:end]
}

// sqlIsNull 判断字面量是不是 NULL。
func sqlIsNull(v string) bool {
	return strings.EqualFold(strings.TrimSpace(v), "NULL")
}

// TestSQLInsertRows —— 解析器自测（★ 正例 ＋ 负控 ★）。
func TestSQLInsertRows(t *testing.T) {
	raw := `-- 注释里出现 INSERT INTO provider_catalog 也不算数
INSERT INTO public.provider_catalog
    (code, kind, models_endpoint_template, capabilities, notes)
VALUES
    ('macos-say', 'local', '/models',
     '{"hosting_type":"macos-say","default_port":8086}'::jsonb,
     '说明：逗号,括号()都在字符串里'),
    ('whisper-cpp', 'local', NULL,
     '{"hosting_type":"whisper.cpp","default_port":8081}'::jsonb,
     '只说 /inference 方言')
ON CONFLICT DO NOTHING;`

	rows := sqlInsertRows(raw, "provider_catalog")
	if len(rows) != 2 {
		t.Fatalf("解析出行数 = %d，want 2（★ 注释里的 INSERT 不该被算进来 ★）", len(rows))
	}

	// 正例：第一个元组的各列取值。
	if v, _ := rows[0].Field("code"); sqlUnquote(v) != "macos-say" {
		t.Errorf("code = %q，want macos-say", sqlUnquote(v))
	}
	if v, _ := rows[0].Field("models_endpoint_template"); sqlUnquote(v) != "/models" {
		t.Errorf("models_endpoint_template = %q，want /models", sqlUnquote(v))
	}
	if v, _ := rows[0].Field("capabilities"); !strings.Contains(v, "macos-say") {
		t.Errorf("capabilities = %q，want 含 macos-say", v)
	}
	if v, _ := rows[0].Field("notes"); sqlUnquote(v) != "说明：逗号,括号()都在字符串里" {
		t.Errorf("notes = %q（★ 字符串里的逗号不该被切开 ★）", sqlUnquote(v))
	}

	// 正例：第二个元组的 NULL。
	if v, _ := rows[1].Field("models_endpoint_template"); !sqlIsNull(v) {
		t.Errorf("models_endpoint_template = %q，want NULL", v)
	}

	// 负控：没有列名的 INSERT 不认（★ 门只扫迁移目录的显式列名形态 ★）。
	if rows := sqlInsertRows("INSERT INTO provider_catalog VALUES ('x','local');", "provider_catalog"); len(rows) != 0 {
		t.Errorf("无列名的 INSERT 解析出行数 = %d，want 0", len(rows))
	}
	// 负控：别的表不认。
	if rows := sqlInsertRows(raw, "other_table"); len(rows) != 0 {
		t.Errorf("别的表解析出行数 = %d，want 0", len(rows))
	}
}
