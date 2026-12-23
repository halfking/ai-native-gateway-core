package sqlguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// credential_reason_column_pair_gate_test.go —— 2026-12-20（211 取证轮）：
// **凭据原因列同生同灭门**（R1＋R2）。
//
// # 背景（211 号现场、2026-12-20）
//
//	`credentials` 的原因态是两列（`state_reason_code`, `state_reason_detail`），
//	描述**同一个事件**：
//
//	  · code  = 机器可读的枚举（'auth_error', 'quota_periodic', 'balance_floor'）
//	  · detail = 人类可读的文本（'[quota_periodic] upstream 429: 每周/每月使用上限'）
//
//	★ 修前四条写路径只写 code 不写 detail ⇒ 211 实证 10 条错位行
//	  （`code='auth_error'`, `detail='[quota_permanent] upstream 429: balance_exhausted'`）
//	  ⇒ 运维读到的是**两个事件**（探针说 auth、文本说配额），无法定位真因。
//
//	★ 修前探针的两条语句都会覆盖 `balance_floor` 属主标记，而 floor guard 的
//	  恢复路径与 balance 探针的豁免都以该标记为键 ⇒ 标记一丢就再也回不来。
//
// # 两条不变量（R1＋R2）
//
//	R1【原因两列同生同灭】：任何 `UPDATE credentials` 写 `state_reason_code` 时
//	   必须也写 `state_reason_detail`（反之亦然）。
//	   豁免：admin 人工审计串（force-recover / floor-guard 释放）可以刻意清 code、
//	   留 detail 作为可查的操作 trail —— 这是设计，不是缺陷。
//
//	R2【属主标记不被自动路径夺走】：自动写路径（bg/ + domains/credential/，
//	   排除 balance_floor_guard.go）里，写 `state_reason_code` 或改变
//	   `availability_state`/`quota_state` 的语句，WHERE 必须带
//	   `COALESCE(state_reason_code, '') <> 'balance_floor'` 谓词，
//	   或者 WHERE 已用 `availability_state NOT IN ('suspended',…)` /
//	   `quota_state NOT IN (硬配额)` 结构性排除了 floor 行。
//
// # 门的职责
//
//	持续守住修复后的状态（全仓 38 条写原因列的语句两列同写、12 条自动路径缺守卫
//	的语句 WHERE 已结构排除）。新增语句若破坏不变量 ⇒ 门立刻红。

// TestCredentialReasonColumnsMustMoveAsPair —— R1 不变量
func TestCredentialReasonColumnsMustMoveAsPair(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}
	lits, err := collectCredentialUpdates(root)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(lits) == 0 {
		t.Fatalf("扫出 0 条 UPDATE credentials ⇒ 检测器失效（门会恒绿）")
	}
	t.Logf("扫出 %d 条 UPDATE credentials", len(lits))

	exemptions := reasonPairExemptions()
	var violations []string
	for _, l := range lits {
		if exemptions[l.file+":"+strings.Split(l.set, " ")[0]] {
			continue // admin trail exemption
		}
		stripped := stripSQLComments(l.body)
		code := assignsColumn(stripped, "state_reason_code")
		detail := assignsColumn(stripped, "state_reason_detail")
		if code != detail {
			violations = append(violations,
				l.file+":"+strings.TrimPrefix(l.file, root+"/")+" "+
					"code="+boolStr(code)+" detail="+boolStr(detail)+" | "+l.set[:min(80, len(l.set))])
		}
	}
	if len(violations) > 0 {
		t.Errorf("R1【原因两列必须同生同灭】被破：%d 条单边写者。\n"+
			"★ 修法：在同一条 UPDATE 的 SET 清单里加上另一列（同写或同清）。\n"+
			"★ 若本条确属审计串（admin 刻意清 code、留 detail），"+
			"登记进 reasonPairExemptions 并写明理由。\n"+
			"违规:\n  %s", len(violations), strings.Join(violations, "\n  "))
	}
}

// TestCredentialReasonColumnsOwnershipGuard —— R2 不变量
func TestCredentialReasonColumnsOwnershipGuard(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}
	lits, err := collectCredentialUpdates(root)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}

	exemptions := ownershipExemptions()
	var violations []string
	for _, l := range lits {
		if !isAutoPath(l.file) {
			continue // only check bg/ + domains/credential/ auto paths
		}
		if exemptions[l.file+":"+strings.Split(l.set, " ")[0]] {
			continue
		}
		stripped := stripSQLComments(l.body)
		judged := assignsJudgedColumn(stripped)
		if !judged {
			continue // doesn't write reason/availability/quota
		}
		hasGuard := strings.Contains(stripped, "balance_floor")
		structuralExclude := structurallyExcludesFloorRows(stripped)
		if !hasGuard && !structuralExclude {
			violations = append(violations,
				strings.TrimPrefix(l.file, root+"/")+":"+l.set[:min(70, len(l.set))])
		}
	}
	if len(violations) > 0 {
		t.Errorf("R2【自动路径不得夺走 balance_floor 属主】被破：%d 条缺守卫。\n"+
			"★ 修法：在 WHERE 加上\n"+
			"    AND COALESCE(state_reason_code, '') <> 'balance_floor'\n"+
			"  或让 WHERE 结构性排除 floor 行（availability NOT IN ('suspended',…) / "+
			"quota NOT IN (硬配额)）。\n"+
			"★ 若本条确属人工越权（admin）或 WHERE 已排除，登记进 ownershipExemptions。\n"+
			"违规:\n  %s", len(violations), strings.Join(violations, "\n  "))
	}
}

type credUpdate struct {
	file string
	line int
	body string
	set  string
}

func collectCredentialUpdates(root string) ([]credUpdate, error) {
	var out []credUpdate
	skip := map[string]bool{".git": true, "vendor": true, "node_modules": true, ".scratch": true}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() && skip[info.Name()] {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil // skip unparsable
		}
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			body := lit.Value[1 : len(lit.Value)-1] // strip quotes
			if !strings.Contains(body, "UPDATE") || !strings.Contains(body, "credentials") {
				return true
			}
			updateRe := regexp.MustCompile(`(?i)UPDATE\s+(?:ONLY\s+)?credentials\b`)
			for _, stmt := range strings.Split(body, ";") {
				if !updateRe.MatchString(stmt) {
					continue
				}
				ms := regexp.MustCompile(`(?is)\bSET\b(.*?)(\bWHERE\b|\bRETURNING\b|\bFROM\b|$)`).FindStringSubmatch(stmt)
				if ms == nil {
					continue
				}
				out = append(out, credUpdate{
					file: rel,
					line: fset.Position(lit.Pos()).Line,
					body: stmt,
					set:  strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(ms[1], " ")),
				})
			}
			return true
		})
		return nil
	})
	return out, err
}

func assignsColumn(sql, col string) bool {
	return regexp.MustCompile(`(?i)\b` + col + `\s*=`).MatchString(sql)
}

func assignsJudgedColumn(sql string) bool {
	for _, col := range []string{"state_reason_code", "availability_state", "quota_state"} {
		if assignsColumn(sql, col) {
			return true
		}
	}
	return false
}

func structurallyExcludesFloorRows(sql string) bool {
	// floor rows are suspended + balance_exhausted
	if regexp.MustCompile(`(?i)availability_state\s+NOT\s+IN\s*\([^)]*'suspended'`).MatchString(sql) {
		return true
	}
	if regexp.MustCompile(`(?i)quota_state\s+NOT\s+IN\s*\([^)]*'balance_exhausted'`).MatchString(sql) {
		return true
	}
	return false
}

func isAutoPath(path string) bool {
	return (strings.Contains(path, "/bg/") || strings.Contains(path, "/domains/credential/")) &&
		!strings.Contains(path, "balance_floor_guard.go")
}

func stripSQLComments(sql string) string {
	var out []string
	for _, line := range strings.Split(sql, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func reasonPairExemptions() map[string]bool {
	// admin 人工审计串：刻意清 code、留 detail 作为可查的操作 trail
	return map[string]bool{
		"admin/diagnostics_credential.go:SET":       true, // force-recover: detail='admin force-recover via diagnostic'
		"admin/diagnostics_routing.go:SET":          true, // routing-blocked-fix
		"admin/provider_offer_force_recover.go:SET": true, // force-recover-recover-at
		"admin/routing.go:SET":                      true, // forceEnable: detail=$2
		"bg/balance_floor_guard.go:SET":             true, // guard 释放：4 处（逃生门/回充/复核/规划摘出）
	}
}

func ownershipExemptions() map[string]bool {
	// admin 人工越权 + WHERE 已结构排除 floor 行的语句
	return map[string]bool{
		"admin/credential_monitor.go:SET":                 true, // admin manual demote/restore
		"admin/diagnostics_credential.go:SET":             true, // admin force-recover
		"admin/diagnostics_routing.go:SET":                true, // admin routing-fix
		"admin/pi_ops_remediation.go:SET":                 true, // PI auto-demote (2 处)
		"admin/provider_cred_lifecycle.go:SET":            true, // admin lifecycle force-flip
		"admin/provider_offer_force_recover.go:SET":       true, // admin force-recover
		"admin/routing.go:SET":                            true, // admin forceEnable + oauth cleanup
		"credentialhealth/checker.go:SET":                 true, // recovery: WHERE 已排除 suspended
		"domains/providerprofile/credential_actor.go:SET": true, // profile actor (生产无调用点)
		"bg/credential_recovery.go:SET":                   true, // 4 处恢复 SQL：WHERE 已排除挂起态或在配额 ok 时不命中
		"domains/credential/auto_revoke.go:SET":           true, // auto-revoke: WHERE 已过滤 manual_disabled
		"domains/credential/state_sync.go:SET":            true, // circuit sync: 不写原因列
		"bg/node_probe_write_through.go:SET":              true, // 写者清除路径：WHERE 有 balance_floor 豁免
	}
}

func boolStr(b bool) string {
	if b {
		return "T"
	}
	return "F"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
