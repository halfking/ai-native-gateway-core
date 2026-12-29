package executors

import (
	"context"
	"errors"
	"fmt"

	"github.com/kaixuan/llm-gateway-go/internal/contextbudget"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// ContextBudgetError is a local capacity mismatch, not supplier health evidence.
// It survives dispatch exhaustion so HTTP handlers can return an explicit 422.
type ContextBudgetError struct {
	CredentialID int
	Model        string
	Cause        error
}

func (e *ContextBudgetError) Error() string {
	return fmt.Sprintf("context_budget_exceeded: model %s: %v", e.Model, e.Cause)
}

func (e *ContextBudgetError) Unwrap() error { return e.Cause }

func IsContextBudgetError(err error) bool {
	var budgetErr *ContextBudgetError
	return errors.As(err, &budgetErr)
}

// ContextBudgetKind returns the underlying contextbudget kind (e.g.
// "context_budget_exceeded", "context_budget_uncountable") carried by err.
//
// 2026-12-07（211 Codex 事故轮）：客户端文案此前对**所有** kind 一律写
// 「input cannot fit the selected bucket budget」。而 uncountable 分支
// 的真实含义是「请求引用了网关无法计量的远端态」——**不是**装不下。
// 把它说成装不下 ⇒ 客户端与排障都指向错误方向（真按「太大了」去裁剪
// 请求体也无济于事）。本访问器让上层能按 kind 说实话。
func ContextBudgetKind(err error) string {
	var budgetErr *ContextBudgetError
	if !errors.As(err, &budgetErr) {
		return ""
	}
	var kindErr *contextbudget.Error
	if errors.As(budgetErr.Cause, &kindErr) {
		return kindErr.Kind
	}
	return ""
}

// ContextBudgetClientMessage renders the client-facing sentence for a budget
// rejection, per kind.
//
// 2026-12-07（211 Codex 事故轮）：此前三处 handler（chat/messages/responses）
// 各自硬编码同一句「input cannot fit the selected bucket budget」，把
// uncountable（引用了无法计量的远端态）也说成「装不下」⇒ 客户端收到的是
// 不实描述。统一到此函数后：
//
//	· tokens/bytes 超限 ⇒ 保持原句（那句话对这些 kind 是真的）；
//	· uncountable ⇒ 说清是「请求引用了网关无法计量的外部状态」；
//	· 其余（invalid_request / invalid_spec 等）⇒ 透出真实原因。
func ContextBudgetClientMessage(err error) string {
	switch ContextBudgetKind(err) {
	case contextbudget.TokensExceeded, contextbudget.BytesExceeded:
		return "input cannot fit the selected bucket budget"
	case contextbudget.Uncountable:
		return "request references external state the gateway cannot measure; remove remote-state references or send them inline"
	default:
		if err == nil {
			return "input cannot fit the selected bucket budget"
		}
		// ★ 2026-12-08（12h 审计轮 P2-2）：★ 此前 default 分支**直接返回
		//   `err.Error()`** ⇒ 而 ContextBudgetError.Error() 的形状是
		//
		//	"context_budget_exceeded: model <模型名>: <内部 detail> (actual=N limit=M)"
		//
		//   ⇒ ★ **模型名 + 内部 detail + 计数器**被写进了**客户端可见**的
		//     错误正文（★ 三个 handler 都把本函数的返回值直接写进响应体
		//     与 SSE 错误帧 ★）⇒ ★ 这是一条**信息泄漏**路径。
		//
		// ★ 现在只透出 **kind**：★ 它是稳定的判别串、★ 与响应体里本来就有的
		//   `kind`/`code` 字段**同源**（★ handler 写的是常量
		//   "context_budget_exceeded" ★）⇒ ★ 不新增暴露面、但仍保留
		//   「真实原因」这一层可判别性。
		//
		// ★ **不丢排障能力**：★ 原始错误在服务端**已经**被完整记录 ——
		//   handler.go 的 `requestLogger.UpdateSync{Error: execErr.Error()}`
		//   ＋ `slog.Error("executor failed", "error", execErr)` ★
		//   ⇒ ★ 客户端脱敏、服务器留痕，两边各取所需。
		kind := ContextBudgetKind(err)
		if kind == "" {
			return "request rejected by the context budget check"
		}
		return "request rejected by the context budget check (kind=" + kind + ")"
	}
}

func (e *Executor) candidateBudgetSpec(params *ExecParams, cand provider.Candidate) (contextbudget.Spec, bool) {
	ctx := context.Background()
	if params != nil && params.R != nil {
		ctx = params.R.Context()
	}
	spec, inherited := contextbudget.SpecFromContext(ctx)
	if !inherited && (e == nil || !e.EnforceContextBudget) {
		return spec, false
	}
	// A failover must use the new bucket's specification, never the preceding
	// bucket's window carried by a shared request context.
	spec.ContextWindow = 0
	if cand.ContextWindow != nil {
		spec.ContextWindow = *cand.ContextWindow
	}
	if discovered := discoveredContextLimit(params, cand); discovered > 0 && (spec.ContextWindow <= 0 || discovered < spec.ContextWindow) {
		spec.ContextWindow = discovered
	}
	return spec, true
}

func wrapContextBudget(cand provider.Candidate, err error) error {
	if err == nil {
		return nil
	}
	return &ContextBudgetError{CredentialID: cand.CredentialID, Model: cand.RawModel, Cause: err}
}

func (e *Executor) checkCandidateContextBudget(params *ExecParams, cand provider.Candidate, _ string, body []byte) error {
	spec, enabled := e.candidateBudgetSpec(params, cand)
	if !enabled {
		return nil
	}
	_, err := contextbudget.Check(body, spec)
	return wrapContextBudget(cand, err)
}

func (e *Executor) checkCandidateContextSpec(params *ExecParams, cand provider.Candidate) error {
	spec, enabled := e.candidateBudgetSpec(params, cand)
	if !enabled {
		return nil
	}
	_, err := contextbudget.Resolve(spec)
	return wrapContextBudget(cand, err)
}

func canFitBudget(err error) bool {
	var budgetErr *contextbudget.Error
	return errors.As(err, &budgetErr) && (budgetErr.Kind == contextbudget.TokensExceeded || budgetErr.Kind == contextbudget.BytesExceeded)
}

// fitCandidateContextBudget only changes an attempt-local body. Each candidate
// starts from its source again, and each retry is checked after wire conversion.
func (e *Executor) fitCandidateContextBudget(params *ExecParams, cand provider.Candidate, wire string, body []byte) ([]byte, error) {
	spec, enabled := e.candidateBudgetSpec(params, cand)
	if !enabled {
		return body, nil
	}
	_, err := contextbudget.Check(body, spec)
	if err == nil {
		return body, nil
	}
	if e == nil || e.FitContext == nil || !canFitBudget(err) {
		return nil, wrapContextBudget(cand, err)
	}
	budget, resolveErr := contextbudget.Resolve(spec)
	if resolveErr != nil {
		return nil, wrapContextBudget(cand, resolveErr)
	}
	// 2026-11-10（用户规则：大输入要压缩，不能直接报错）：Fit 按字节裁剪，
	// 校准估计器下 bytes ≈ tokens×3（CJK ~3B/token、代码 ~3.5B/token，blob
	// 5B/token）⇒ 字节目标取 InputTokens×3，紧缩后估计 ≈ 0.86×limit，Check
	// 必然通过。旧目标 InputTokens/2 把 256k-token 预算（minimax 512k 窗）
	// 压成 128KB 字节——ZCode 受保护区（系统指令+工具链+最近轮）本身就有
	// 60-100KB+，Fit 必然 ErrProtectedContext ⇒ 全候选 422，压缩机制名存
	// 实亡（生产日志 16:44 "cannot contain the protected task…" 实证）。
	// Check 仍是最终权威：fit 结果必须过校准估计器。
	limit := min(budget.JSONBytes, budget.InputTokens*3)
	for i := 0; i < 3 && limit > 0; i++ {
		out, fitErr := e.FitContext(append([]byte(nil), body...), limit)
		if fitErr != nil {
			return nil, wrapContextBudget(cand, fitErr)
		}
		// A fitting hook can rebuild the envelope. Measure the actual bound
		// payload, including any length change from replacing the model.
		out, fitErr = params.bindAttemptModel(cand, wire, out)
		if fitErr != nil {
			return nil, fitErr
		}
		_, err = contextbudget.Check(out, spec)
		if err == nil {
			return out, nil
		}
		if !canFitBudget(err) {
			break
		}
		limit = limit * 3 / 4
	}
	return nil, wrapContextBudget(cand, err)
}
