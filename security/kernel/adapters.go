package kernel

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/security/armor"
)

// RouteLocalModelHeader carries the kernel's route-local decision to the
// downstream v1 handler. It is metadata only (a model id, never content).
//
// NOTE: until a v1 handler consumes this header, an ActionRouteLocal verdict
// has no effect on the outgoing request — the decision must not be treated as
// enforced. Use RouteLocalModelFromRequest to read it.
const RouteLocalModelHeader = "X-LLM-Gateway-Route-Local-Model"

// RouteLocalModelFromRequest returns the route-local model requested by the
// kernel for this request, or "" when no local reroute was requested.
func RouteLocalModelFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	return r.Header.Get(RouteLocalModelHeader)
}

// InputSanitizerAdapter wraps an existing v1 HTTP input-sanitization middleware
// (such as SmartSaniGuard's SetSanitizeInputMiddleware) at P3InputSanitize.
// When the kernel is nil or ModeOff, Middleware returns the legacy middleware
// untouched for zero overhead and byte-for-byte identical behavior.
type InputSanitizerAdapter struct {
	kernel *Kernel
	legacy func(http.Handler) http.Handler
}

// NewInputSanitizerAdapter creates a passthrough bridge for v1 input sanitization.
func NewInputSanitizerAdapter(k *Kernel, legacy func(http.Handler) http.Handler) *InputSanitizerAdapter {
	return &InputSanitizerAdapter{kernel: k, legacy: legacy}
}

// Middleware returns an http.Handler middleware bridged through the dual-track kernel.
func (a *InputSanitizerAdapter) Middleware(metaFromReq func(*http.Request) RequestMeta) func(http.Handler) http.Handler {
	if a == nil || a.kernel == nil {
		return a.legacy
	}
	cfg := a.kernel.Config()
	if !cfg.Enabled || cfg.Mode == ModeOff {
		return a.legacy
	}

	return func(next http.Handler) http.Handler {
		legacyNext := next
		if a.legacy != nil {
			legacyNext = a.legacy(next)
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var meta RequestMeta
			if metaFromReq != nil {
				meta = metaFromReq(r)
			}
			mode := a.kernel.EffectiveMode(meta.TenantID, P3InputSanitize)
			if mode == ModeOff {
				legacyNext.ServeHTTP(w, r)
				return
			}

			snap := a.kernel.PinRequest(meta)
			req := EvalRequest{
				Meta:          meta,
				Point:         P3InputSanitize,
				PolicyVersion: snap.PolicyVersion,
			}

			if mode == ModeShadow {
				_, _ = a.kernel.Evaluate(r.Context(), snap, req, func(context.Context) (Verdict, error) {
					return Verdict{Point: P3InputSanitize, Action: ActionAllow, Reason: "legacy_input_middleware"}, nil
				})
				legacyNext.ServeHTTP(w, r)
				return
			}

			// ModeActive
			verdict, _ := a.kernel.Evaluate(r.Context(), snap, req, nil)
			if verdict.Action == ActionBlock {
				writeSecurityBlockJSON(w, verdict)
				return
			}
			if verdict.Action == ActionRouteLocal && verdict.TargetModel != "" {
				r.Header.Set(RouteLocalModelHeader, verdict.TargetModel)
			}
			legacyNext.ServeHTTP(w, r)
		})
	}
}

func writeSecurityBlockJSON(w http.ResponseWriter, v Verdict) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type":           "security_policy_blocked",
			"point":          string(v.Point),
			"reason":         v.Reason,
			"policy_version": v.PolicyVersion,
		},
	})
}

// OutputComplianceFunc matches a v1 output compliance / restore check.
type OutputComplianceFunc func(ctx context.Context, text string) (out string, blocked bool, modified bool, err error)

// OutputComplianceAdapter bridges v1 output compliance at P6OutputGuard.
type OutputComplianceAdapter struct {
	kernel *Kernel
	legacy OutputComplianceFunc
}

// NewOutputComplianceAdapter creates a passthrough adapter for v1 output compliance.
func NewOutputComplianceAdapter(k *Kernel, legacy OutputComplianceFunc) *OutputComplianceAdapter {
	return &OutputComplianceAdapter{kernel: k, legacy: legacy}
}

// Check runs dual-track output compliance. In ModeOff and ModeShadow, the return
// value is guaranteed to be byte-for-byte identical to the legacy function.
func (a *OutputComplianceAdapter) Check(
	ctx context.Context,
	snap *RequestSnapshot,
	meta RequestMeta,
	text string,
) (string, Verdict, error) {
	legacyFn := func(ctx context.Context) (string, Verdict, error) {
		if a == nil || a.legacy == nil {
			return text, Verdict{Point: P6OutputGuard, Action: ActionAllow}, nil
		}
		out, blocked, modified, err := a.legacy(ctx, text)
		act := ActionAllow
		if blocked {
			act = ActionBlock
		} else if modified {
			act = ActionModify
		}
		return out, Verdict{
			Point:    P6OutputGuard,
			Action:   act,
			Modified: modified,
			Reason:   "legacy_output_compliance",
		}, err
	}

	if a == nil || a.kernel == nil {
		return legacyFn(ctx)
	}

	return Execute(a.kernel, ctx, snap, EvalRequest{
		Meta:    meta,
		Point:   P6OutputGuard,
		Payload: text,
	}, legacyFn, func(ctx context.Context, verdict Verdict) (string, error) {
		if verdict.Action == ActionBlock {
			return "", nil
		}
		out, _, err := legacyFn(ctx)
		return out, err
	})
}

// ToolEgressCheckFunc matches a v1 agent tool-argument exfiltration check.
type ToolEgressCheckFunc func(ctx context.Context, toolName string, argKeys []string) (allowed bool, reasonCode string, err error)

// ToolEgressAdapter bridges v1 tool exfiltration blocking at P5EgressGate.
type ToolEgressAdapter struct {
	kernel *Kernel
	legacy ToolEgressCheckFunc
}

// NewToolEgressAdapter creates a passthrough adapter for v1 tool egress checks.
func NewToolEgressAdapter(k *Kernel, legacy ToolEgressCheckFunc) *ToolEgressAdapter {
	return &ToolEgressAdapter{kernel: k, legacy: legacy}
}

// CheckTool evaluates tool call egress through the dual-track kernel.
func (a *ToolEgressAdapter) CheckTool(
	ctx context.Context,
	snap *RequestSnapshot,
	meta RequestMeta,
	toolName string,
	argKeys []string,
) (bool, Verdict, error) {
	legacyFn := func(ctx context.Context) (bool, Verdict, error) {
		if a == nil || a.legacy == nil {
			return true, Verdict{Point: P5EgressGate, Action: ActionAllow}, nil
		}
		allowed, reason, err := a.legacy(ctx, toolName, argKeys)
		act := ActionAllow
		if !allowed {
			act = ActionBlock
		}
		return allowed, Verdict{
			Point:  P5EgressGate,
			Action: act,
			Reason: reason,
		}, err
	}

	if a == nil || a.kernel == nil {
		return legacyFn(ctx)
	}

	return Execute(a.kernel, ctx, snap, EvalRequest{
		Meta:  meta,
		Point: P5EgressGate,
		Payload: map[string]any{
			"tool_name": toolName,
			"arg_keys":  argKeys,
		},
	}, legacyFn, func(_ context.Context, verdict Verdict) (bool, error) {
		return verdict.Action != ActionBlock, nil
	})
}

// MCPAllowlistCheckFunc matches a v1 per-key MCP AllowedTools/DeniedTools check.
type MCPAllowlistCheckFunc func(ctx context.Context, keyID, toolName string) (allowed bool, errCode string, err error)

// MCPAllowlistAdapter bridges v1 MCP tool allowlist policy at P4PolicyDecide.
type MCPAllowlistAdapter struct {
	kernel *Kernel
	legacy MCPAllowlistCheckFunc
}

// NewMCPAllowlistAdapter creates a passthrough adapter for v1 MCP allowlist checks.
func NewMCPAllowlistAdapter(k *Kernel, legacy MCPAllowlistCheckFunc) *MCPAllowlistAdapter {
	return &MCPAllowlistAdapter{kernel: k, legacy: legacy}
}

// CheckMCPTool evaluates MCP tool visibility/allowlist through the dual-track kernel.
func (a *MCPAllowlistAdapter) CheckMCPTool(
	ctx context.Context,
	snap *RequestSnapshot,
	meta RequestMeta,
	keyID, toolName string,
) (bool, Verdict, error) {
	legacyFn := func(ctx context.Context) (bool, Verdict, error) {
		if a == nil || a.legacy == nil {
			return true, Verdict{Point: P4PolicyDecide, Action: ActionAllow}, nil
		}
		allowed, code, err := a.legacy(ctx, keyID, toolName)
		act := ActionAllow
		if !allowed {
			act = ActionBlock
		}
		return allowed, Verdict{
			Point:  P4PolicyDecide,
			Action: act,
			Reason: code,
		}, err
	}

	if a == nil || a.kernel == nil {
		return legacyFn(ctx)
	}

	return Execute(a.kernel, ctx, snap, EvalRequest{
		Meta:  meta,
		Point: P4PolicyDecide,
		Payload: map[string]string{
			"key_id":    keyID,
			"tool_name": toolName,
		},
	}, legacyFn, func(_ context.Context, verdict Verdict) (bool, error) {
		return verdict.Action != ActionBlock, nil
	})
}

// ArmorObserveAdapter bridges security/armor.Judge at P3InputSanitize while
// preserving v1 observe-only semantics in ProfileDefault.
type ArmorObserveAdapter struct {
	kernel *Kernel
	judge  armor.Judge
}

// NewArmorObserveAdapter wraps an existing armor.Judge.
func NewArmorObserveAdapter(k *Kernel, judge armor.Judge) *ArmorObserveAdapter {
	if judge == nil {
		judge = armor.Noop()
	}
	return &ArmorObserveAdapter{kernel: k, judge: judge}
}

// Score delegates to armor.Judge through the dual-track kernel.
// In ModeOff and ModeShadow, the exact (armor.ScoreResponse, error) from the
// underlying judge is returned without altering observe-only behavior.
func (a *ArmorObserveAdapter) Score(
	ctx context.Context,
	snap *RequestSnapshot,
	meta RequestMeta,
	req armor.ScoreRequest,
) (armor.ScoreResponse, Verdict, error) {
	legacyFn := func(ctx context.Context) (armor.ScoreResponse, Verdict, error) {
		if a == nil || a.judge == nil {
			return armor.ScoreResponse{Decision: armor.DecisionSafe, JudgeModel: "noop"}, Verdict{Point: P3InputSanitize, Action: ActionObserve}, nil
		}
		resp, err := a.judge.Score(ctx, req)
		act := ActionObserve
		if resp.Decision == armor.DecisionSafe {
			act = ActionAllow
		}
		return resp, Verdict{
			Point:  P3InputSanitize,
			Action: act,
			Reason: "legacy_armor_observe",
		}, err
	}

	if a == nil || a.kernel == nil {
		return legacyFn(ctx)
	}

	return Execute(a.kernel, ctx, snap, EvalRequest{
		Meta:    meta,
		Point:   P3InputSanitize,
		Payload: req,
	}, legacyFn, func(ctx context.Context, verdict Verdict) (armor.ScoreResponse, error) {
		if verdict.Action == ActionBlock {
			return armor.ScoreResponse{
				Decision:   armor.DecisionBlock,
				JudgeModel: "security-kernel",
				Reason:     verdict.Reason,
			}, nil
		}
		resp, _, err := legacyFn(ctx)
		return resp, err
	})
}
