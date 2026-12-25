package admin

import (
	"os"
	"strings"
	"testing"
)

// codeLinesOf strips comment-only lines from a Go source file so a
// source-pin test cannot be satisfied by prose mentioning the symbol.
//
// ★ 为什么需要 ★：负控实测发现「匹配注释文本」的断言会被
// 「在注释里写了 `provider.InvalidateAllCandidateCache()`」骗过
// ⇒ 源码门必须只认**真实调用语句**。
func codeLinesOf(src string) []string {
	out := make([]string, 0, 64)
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// TestUpdateModelResidencyInvalidatesCandidateCache pins the 12h audit
// round FIX-2 contract: writing `models_canonical.residency` must
// invalidate the candidate cache.
//
// ★ 为什么必须失效 ★：候选缓存（`provider/client.go`）把
// `models_canonical.residency` 聚合进每个候选（`Candidate.Residency`），
// 而 P5 出域闸（`provider/candidate_egress_gate.go`）**读的就是缓存里
// 那份值** ⇒ 写完不失效 ⇒ 缓存 TTL 内（默认 30s）闸按**旧标签**裁决
// ⇒ 模型从 `local` 改成 `overseas` 后请求仍按 `local` 放行
// ⇒ **出域闸用陈旧事实放行**。
//
// ★ 与既有写面同口径 ★：`admin/providers.go` 与
// `admin/provider_endpoints.go` 在写 provider/endpoint 后都调
// `provider.InvalidateAllCandidateCache()`（候选载入把该表聚合进每个
// 候选）⇒ residency 写面此前是**漏网的**。
//
// ★ 负控 ★：把 models.go 里 residency 分支的
// `provider.InvalidateAllCandidateCache()` 调用删掉 ⇒ 本用例变红。
func TestUpdateModelResidencyInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := codeLinesOf(string(src))

	// Anchor on the residency **write statement**, then require a REAL
	// call to provider.InvalidateAllCandidateCache() inside the branch
	// that owns it.
	//
	// ★ 为什么用「写语句」作锚点而不是「`if req.Residency != nil {`」★
	//	：admin/models.go 里有**两处**同名分支 ——
	//	① updateModel 里的**校验**分支（只做 normalize + 报错，**不写库**）
	//	② updateModel 里的**写入**分支（真正 UPDATE ... SET residency）
	//	若按「首个匹配」取锚 ⇒ 会落到 ① ⇒ 断言必然红（实测踩过）。
	//	⇒ 锚点必须是**唯一**且语义确定的写语句。
	anchor := -1
	for i, line := range lines {
		if strings.Contains(line, "UPDATE models_canonical SET residency") {
			anchor = i
			break
		}
	}
	if anchor < 0 {
		t.Fatal("models.go missing the residency UPDATE statement")
	}

	// Depth before the anchor line = the nesting level the write lives at
	// (i.e. inside `if req.Residency != nil { ... }`).
	depthBefore := 0
	for i := 0; i < anchor; i++ {
		depthBefore += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
	}

	// Walk forward from the write until the enclosing branch is closed.
	//
	// ★ 块边界用**花括号深度**判定 ★：该分支内部还有一个
	// `if err := exec(...); err != nil { ... }` ⇒ 只按「第一个 }」截断会
	// 在内层闭合处提前退出 ⇒ 必须按深度配平。
	depth := depthBefore
	found := false
	for i := anchor; i < len(lines); i++ {
		if strings.Contains(lines[i], "provider.InvalidateAllCandidateCache()") {
			found = true
			break
		}
		after := depth + strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
		if after < depthBefore {
			// Left the residency branch without the invalidation.
			break
		}
		depth = after
	}
	if !found {
		t.Errorf("residency write must invalidate the candidate cache " +
			"(P5 egress gate reads residency from the cached candidate); " +
			"no provider.InvalidateAllCandidateCache() call found in the " +
			"residency branch of models.go")
	}
}

// TestModelResidencyWriteInvalidationIsNotCommentOnly guards the guard:
// the invalidation must exist as a real statement, not only as prose.
//
// ★ 负控 ★：把调用删掉、只留注释 ⇒ 本用例变红。
func TestModelResidencyWriteInvalidationIsNotCommentOnly(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	real := 0
	for _, line := range codeLinesOf(string(src)) {
		if strings.Contains(line, "provider.InvalidateAllCandidateCache()") {
			real++
		}
	}
	if real < 1 {
		t.Errorf("models.go must contain a real (non-comment) call to "+
			"provider.InvalidateAllCandidateCache(); found %d", real)
	}
}
