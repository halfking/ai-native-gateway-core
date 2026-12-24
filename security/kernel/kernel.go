package kernel

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

// Evaluator executes a security check at a specific enforcement point.
type Evaluator func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error)

type pluginBinding struct {
	ref  PluginRef
	eval Evaluator
}

// RequestSnapshot pins the profile, policy version, and active plugin versions
// at P1 for the entire lifecycle of a request (including long-lived SSE streams),
// preventing P3/P6/P7 version skew during hot plugin upgrades.
type RequestSnapshot struct {
	RequestID     string
	TenantID      string
	ActorID       string
	Profile       Profile
	PolicyVersion string
	PinnedAt      time.Time

	pinnedPlugins map[EnforcementPoint]PluginRef
}

// PluginFor returns the pinned PluginRef for point, if one was active at P1.
func (s *RequestSnapshot) PluginFor(point EnforcementPoint) (PluginRef, bool) {
	if s == nil {
		return PluginRef{}, false
	}
	ref, ok := s.pinnedPlugins[point]
	return ref, ok
}

// PinnedPluginsCopy returns an immutable copy of all pinned plugin references.
func (s *RequestSnapshot) PinnedPluginsCopy() map[EnforcementPoint]PluginRef {
	if s == nil {
		return nil
	}
	return maps.Clone(s.pinnedPlugins)
}

// ShadowDiffEvent records a metadata-only comparison between legacy v1 and the
// new kernel verdict in shadow mode. It MUST NEVER contain prompt text, response
// bodies, or PII snippets.
type ShadowDiffEvent struct {
	RequestID       string
	TenantID        string
	Point           EnforcementPoint
	PolicyVersion   string
	LegacyAction    Action
	KernelAction    Action
	LegacyModified  bool
	KernelModified  bool
	RuleIDs         []string
	LegacyLatencyMs int64
	KernelLatencyMs int64
	KernelErrCode   string
	Timestamp       time.Time
}

// DiffObserver receives metadata-only shadow diff events.
type DiffObserver func(event ShadowDiffEvent)

// MetricsSnapshot is a point-in-time copy of kernel atomic counters.
type MetricsSnapshot struct {
	TotalEvaluations   int64
	OffPassthroughs    int64
	ShadowEvaluations  int64
	ShadowDiffCount    int64
	ShadowKernelErrors int64
	ActiveEvaluations  int64
	ActiveBlocks       int64
	ActiveRouteLocals  int64
	ActiveFallbacks    int64
}

// Option customizes a Kernel instance.
type Option func(*Kernel)

// WithDiffObserver attaches a metadata-only shadow diff observer.
func WithDiffObserver(obs DiffObserver) Option {
	return func(k *Kernel) {
		k.observer = obs
	}
}

// Kernel orchestrates dual-track (off | shadow | active) security evaluations.
type Kernel struct {
	mu                 sync.RWMutex
	cfg                Config
	builtins           map[EnforcementPoint]pluginBinding
	externals          map[EnforcementPoint]pluginBinding
	outputGuardHealthy bool
	observer           DiffObserver

	totalEvaluations   atomic.Int64
	offPassthroughs    atomic.Int64
	shadowEvaluations  atomic.Int64
	shadowDiffCount    atomic.Int64
	shadowKernelErrors atomic.Int64
	activeEvaluations  atomic.Int64
	activeBlocks       atomic.Int64
	activeRouteLocals  atomic.Int64
	activeFallbacks    atomic.Int64
}

// New constructs a Kernel with the given Config.
func New(cfg Config, opts ...Option) *Kernel {
	k := &Kernel{
		cfg:                cfg.Clone(),
		builtins:           make(map[EnforcementPoint]pluginBinding),
		externals:          make(map[EnforcementPoint]pluginBinding),
		outputGuardHealthy: true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(k)
		}
	}
	return k
}

// Config returns a safe copy of the current kernel configuration.
func (k *Kernel) Config() Config {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.cfg.Clone()
}

// EffectiveMode resolves the execution mode for a (tenant, point) pair without
// cloning the whole configuration. Per-request callers must use this instead of
// Config().EffectiveMode(): Config() deep-copies three maps on every call,
// which turns a read-only mode check into a per-request allocation hotspot.
func (k *Kernel) EffectiveMode(tenantID string, point EnforcementPoint) Mode {
	if k == nil {
		return ModeOff
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.cfg.EffectiveMode(tenantID, point)
}

// UpdateConfig atomically swaps the kernel configuration for future requests.
// Already-pinned RequestSnapshots retain their P1 profile and policy version.
func (k *Kernel) UpdateConfig(cfg Config) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cfg = cfg.Clone()
}

// UpdatePolicyVersion updates the policy version used for newly pinned requests.
func (k *Kernel) UpdatePolicyVersion(version string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cfg.PolicyVersion = version
}

// SetOutputGuardHealthy updates whether P6 OutputGuard is healthy (used by
// Bank Profile P2-P5 failure arbitration before permitting ActionRouteLocal).
func (k *Kernel) SetOutputGuardHealthy(healthy bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.outputGuardHealthy = healthy
}

// RegisterBuiltin registers a default in-process standard plugin for point.
func (k *Kernel) RegisterBuiltin(point EnforcementPoint, ref PluginRef, eval Evaluator) error {
	if !point.Valid() {
		return fmt.Errorf("invalid enforcement point: %q", point)
	}
	if eval == nil {
		return fmt.Errorf("evaluator is required for builtin plugin %q", ref.PluginID)
	}
	ref.Builtin = true
	if err := ValidatePluginAccess(ref); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.builtins[point] = pluginBinding{ref: ref, eval: eval}
	return nil
}

// RegisterExternal registers an independent override plugin for point.
func (k *Kernel) RegisterExternal(point EnforcementPoint, ref PluginRef, eval Evaluator) error {
	if !point.Valid() {
		return fmt.Errorf("invalid enforcement point: %q", point)
	}
	if eval == nil {
		return fmt.Errorf("evaluator is required for external plugin %q", ref.PluginID)
	}
	ref.Builtin = false
	if err := ValidatePluginAccess(ref); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	// Signature gate: a bank-profile deployment must never accept an external
	// plugin whose signature has not been verified.
	//
	// ★ Bank 判定走 Config.BankProfileActive()（与 env 解析同源），不在这里
	//   另写一份 `BankProfileEnabled || len(BankProfileTenants) > 0` ⇒ 避免
	//   同一个概念出现两套写法而各自漂移。
	if !ref.SignatureVerified && k.cfg.BankProfileActive() {
		return fmt.Errorf("external plugin %q requires a verified signature under bank profile", ref.PluginID)
	}
	// Priority gate: lower value wins. A different plugin with a lower priority
	// (higher number) may not silently override the incumbent binding, whether
	// the incumbent is another external plugin or the built-in default.
	if existing, ok := k.externals[point]; ok {
		if existing.ref.PluginID != ref.PluginID && existing.ref.Priority < ref.Priority {
			return fmt.Errorf("external plugin %q priority %d is lower than incumbent %q priority %d at %s",
				ref.PluginID, ref.Priority, existing.ref.PluginID, existing.ref.Priority, point)
		}
	} else if builtin, ok := k.builtins[point]; ok {
		if builtin.ref.PluginID != ref.PluginID && builtin.ref.Priority < ref.Priority {
			return fmt.Errorf("external plugin %q priority %d is lower than incumbent %q priority %d at %s",
				ref.PluginID, ref.Priority, builtin.ref.PluginID, builtin.ref.Priority, point)
		}
	}
	k.externals[point] = pluginBinding{ref: ref, eval: eval}
	return nil
}

// RegisteredPlugins returns a stable snapshot of all registered built-in and
// external plugins. It is used for startup observability and tests.
func (k *Kernel) RegisteredPlugins() []PluginRef {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make([]PluginRef, 0, len(k.builtins)+len(k.externals))
	for _, b := range k.builtins {
		out = append(out, b.ref)
	}
	for _, b := range k.externals {
		out = append(out, b.ref)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// PinRequest creates an immutable P1 snapshot of the active profile, policy
// version, and plugin bindings for the lifetime of a single request.
func (k *Kernel) PinRequest(meta RequestMeta) *RequestSnapshot {
	k.mu.RLock()
	defer k.mu.RUnlock()

	pinned := make(map[EnforcementPoint]PluginRef, len(k.builtins)+len(k.externals))
	for pt, b := range k.builtins {
		pinned[pt] = b.ref
	}
	for pt, b := range k.externals {
		pinned[pt] = b.ref
	}

	return &RequestSnapshot{
		RequestID:     meta.RequestID,
		TenantID:      meta.TenantID,
		ActorID:       meta.ActorID,
		Profile:       k.cfg.ProfileForTenant(meta.TenantID),
		PolicyVersion: k.cfg.PolicyVersion,
		PinnedAt:      time.Now().UTC(),
		pinnedPlugins: pinned,
	}
}

// Metrics returns a point-in-time snapshot of kernel counters.
func (k *Kernel) Metrics() MetricsSnapshot {
	return MetricsSnapshot{
		TotalEvaluations:   k.totalEvaluations.Load(),
		OffPassthroughs:    k.offPassthroughs.Load(),
		ShadowEvaluations:  k.shadowEvaluations.Load(),
		ShadowDiffCount:    k.shadowDiffCount.Load(),
		ShadowKernelErrors: k.shadowKernelErrors.Load(),
		ActiveEvaluations:  k.activeEvaluations.Load(),
		ActiveBlocks:       k.activeBlocks.Load(),
		ActiveRouteLocals:  k.activeRouteLocals.Load(),
		ActiveFallbacks:    k.activeFallbacks.Load(),
	}
}

// Evaluate runs a verdict-only dual-track evaluation at req.Point.
func (k *Kernel) Evaluate(
	ctx context.Context,
	snap *RequestSnapshot,
	req EvalRequest,
	legacyFn func(context.Context) (Verdict, error),
) (Verdict, error) {
	_, verdict, err := Execute(k, ctx, snap, req,
		func(ctx context.Context) (struct{}, Verdict, error) {
			if legacyFn == nil {
				return struct{}{}, Verdict{Point: req.Point, Action: ActionAllow}, nil
			}
			v, err := legacyFn(ctx)
			return struct{}{}, v, err
		},
		nil,
	)
	return verdict, err
}

// Execute runs a generic dual-track evaluation, guaranteeing exact legacy
// passthrough in ModeOff and ModeShadow.
//
// In ModeOff: invokes legacyFn directly with zero kernel logic.
// In ModeShadow: invokes legacyFn and kernel evaluator, records metadata-only
// diff metrics/events (never raw content), and ALWAYS returns legacyFn's exact
// (result, verdict, err).
// In ModeActive: invokes the kernel evaluator (and optional activeResultFn),
// applying PEP-aware HandleFailure on error/timeout.
func Execute[T any](
	k *Kernel,
	ctx context.Context,
	snap *RequestSnapshot,
	req EvalRequest,
	legacyFn func(context.Context) (T, Verdict, error),
	activeResultFn func(ctx context.Context, verdict Verdict) (T, error),
) (T, Verdict, error) {
	var zero T
	if k == nil {
		if legacyFn == nil {
			return zero, Verdict{Point: req.Point, Action: ActionAllow}, nil
		}
		return legacyFn(ctx)
	}

	k.totalEvaluations.Add(1)

	k.mu.RLock()
	cfg := k.cfg.Clone()
	outputGuardHealthy := k.outputGuardHealthy
	observer := k.observer
	k.mu.RUnlock()

	mode := cfg.EffectiveMode(req.Meta.TenantID, req.Point)
	if mode == ModeOff {
		k.offPassthroughs.Add(1)
		if legacyFn == nil {
			return zero, Verdict{Point: req.Point, Action: ActionAllow}, nil
		}
		return legacyFn(ctx)
	}

	if snap == nil {
		snap = RequestSnapshotFromContext(ctx)
	}
	if snap == nil {
		snap = k.PinRequest(req.Meta)
	}
	if req.PolicyVersion == "" {
		req.PolicyVersion = snap.PolicyVersion
	}

	if mode == ModeShadow {
		k.shadowEvaluations.Add(1)

		legacyStart := time.Now()
		var (
			legacyRes     T
			legacyVerdict Verdict
			legacyErr     error
		)
		if legacyFn != nil {
			legacyRes, legacyVerdict, legacyErr = legacyFn(ctx)
		} else {
			legacyVerdict = Verdict{Point: req.Point, Action: ActionAllow}
		}
		legacyLatency := time.Since(legacyStart).Milliseconds()

		kernelStart := time.Now()
		kernelVerdict, kernelErrCode := k.evalKernelSafe(ctx, snap, req, cfg, outputGuardHealthy)
		kernelLatency := time.Since(kernelStart).Milliseconds()

		if kernelErrCode != "" {
			k.shadowKernelErrors.Add(1)
		}

		differs := kernelErrCode != "" ||
			legacyVerdict.Action != kernelVerdict.Action ||
			legacyVerdict.Modified != kernelVerdict.Modified
		if differs {
			k.shadowDiffCount.Add(1)
			if observer != nil {
				observer(ShadowDiffEvent{
					RequestID:       req.Meta.RequestID,
					TenantID:        req.Meta.TenantID,
					Point:           req.Point,
					PolicyVersion:   snap.PolicyVersion,
					LegacyAction:    legacyVerdict.Action,
					KernelAction:    kernelVerdict.Action,
					LegacyModified:  legacyVerdict.Modified,
					KernelModified:  kernelVerdict.Modified,
					RuleIDs:         slices.Clone(kernelVerdict.RuleIDs),
					LegacyLatencyMs: legacyLatency,
					KernelLatencyMs: kernelLatency,
					KernelErrCode:   kernelErrCode,
					Timestamp:       time.Now().UTC(),
				})
			}
		}

		// Shadow mode ALWAYS returns the exact legacy result, verdict, and error.
		return legacyRes, legacyVerdict, legacyErr
	}

	// ModeActive
	k.activeEvaluations.Add(1)
	verdict, handledErr := k.evalActive(ctx, snap, req, cfg, outputGuardHealthy)
	if verdict.Action == ActionBlock {
		k.activeBlocks.Add(1)
	} else if verdict.Action == ActionRouteLocal {
		k.activeRouteLocals.Add(1)
	}
	if activeResultFn != nil {
		res, err := activeResultFn(ctx, verdict)
		if err != nil {
			return zero, verdict, err
		}
		return res, verdict, handledErr
	}
	if verdict.Action == ActionAllow || verdict.Action == ActionAlertOnly || verdict.Action == ActionRedact {
		if legacyFn != nil {
			res, _, err := legacyFn(ctx)
			return res, verdict, err
		}
	}
	return zero, verdict, handledErr
}

func (k *Kernel) resolveBindings(snap *RequestSnapshot, point EnforcementPoint) (active *pluginBinding, builtin *pluginBinding) {
	k.mu.RLock()
	defer k.mu.RUnlock()

	if b, ok := k.builtins[point]; ok {
		bc := b
		builtin = &bc
	}
	if ext, ok := k.externals[point]; ok {
		if snap != nil {
			if pinned, okPinned := snap.PluginFor(point); okPinned && !pinned.Builtin && pinned.PluginID == ext.ref.PluginID {
				ec := ext
				active = &ec
				return active, builtin
			}
			// If P1 pinned a builtin plugin before an external plugin was later registered,
			// respect the P1 pin for this in-flight request.
			if pinned, okPinned := snap.PluginFor(point); okPinned && pinned.Builtin && builtin != nil {
				return builtin, builtin
			}
		}
		ec := ext
		active = &ec
		return active, builtin
	}
	if builtin != nil {
		return builtin, builtin
	}
	return nil, nil
}

func (k *Kernel) evalKernelSafe(
	ctx context.Context,
	snap *RequestSnapshot,
	req EvalRequest,
	cfg Config,
	outputGuardHealthy bool,
) (verdict Verdict, errCode string) {
	defer func() {
		if r := recover(); r != nil {
			errCode = "kernel_panic"
			verdict = Verdict{
				Point:         req.Point,
				Action:        ActionBlock,
				PolicyVersion: snap.PolicyVersion,
				Reason:        "kernel_shadow_panic",
			}
		}
	}()

	active, builtin := k.resolveBindings(snap, req.Point)
	if active == nil {
		return Verdict{
			Point:         req.Point,
			Action:        ActionAllow,
			PolicyVersion: snap.PolicyVersion,
			Reason:        "no_plugin_registered",
		}, ""
	}

	var (
		v       Verdict
		err     error
		eligErr error
	)
	if eligErr = secplug.RegistrationEligible(snap.Profile, active.ref.secplugRegistration()); eligErr != nil {
		err = eligErr
	} else {
		v, err = k.callPlugin(ctx, cfg, snap, req, *active)
	}
	if err != nil {
		var builtinRef *PluginRef
		if builtin != nil {
			ref := builtin.ref
			builtinRef = &ref
		}
		dec := HandleFailure(req.Point, snap.Profile, active.ref, builtinRef, FailureOptions{
			AllowLocalFallback: cfg.AllowLocalFallback && eligErr == nil,
			LocalApprovedModel: cfg.LocalApprovedModel,
			OutputGuardHealthy: outputGuardHealthy,
			Err:                err,
		})
		errCode = dec.ReasonCode
		if errors.Is(err, context.DeadlineExceeded) {
			errCode = "kernel_timeout"
		}
		return Verdict{
			Point:         req.Point,
			Action:        dec.Action,
			PolicyVersion: snap.PolicyVersion,
			Reason:        dec.ReasonCode,
			TargetModel:   dec.TargetModel,
		}, errCode
	}
	v = gateRouteLocalVerdict(v, req.Point, cfg, outputGuardHealthy)
	if v.PolicyVersion == "" {
		v.PolicyVersion = snap.PolicyVersion
	}
	if v.Point == "" {
		v.Point = req.Point
	}
	return v, ""
}

// callPlugin invokes a plugin under the configured evaluation bound.
//
// The bound only constrains plugins that honour ctx cancellation; a plugin that
// ignores ctx can still block the caller (process-level isolation is the
// remaining safeguard for such plugins).
func (k *Kernel) callPlugin(
	ctx context.Context,
	cfg Config,
	snap *RequestSnapshot,
	req EvalRequest,
	binding pluginBinding,
) (Verdict, error) {
	if cfg.EvalTimeout <= 0 {
		return binding.eval(ctx, snap, req)
	}
	callCtx, cancel := context.WithTimeout(ctx, cfg.EvalTimeout)
	defer cancel()
	return binding.eval(callCtx, snap, req)
}

func (k *Kernel) evalActive(
	ctx context.Context,
	snap *RequestSnapshot,
	req EvalRequest,
	cfg Config,
	outputGuardHealthy bool,
) (verdict Verdict, err error) {
	// A plugin panic must not escape into the request path: the active track is
	// the enforcing track, so a panic has to be arbitrated by the same
	// PEP-aware fail-closed rules as an ordinary plugin error.
	var activeRef PluginRef
	defer func() {
		if r := recover(); r != nil {
			profile := ProfileDefault
			policyVersion := ""
			if snap != nil {
				profile = snap.Profile
				policyVersion = snap.PolicyVersion
			}
			dec := HandleFailure(req.Point, profile, activeRef, nil, FailureOptions{
				AllowLocalFallback: cfg.AllowLocalFallback,
				LocalApprovedModel: cfg.LocalApprovedModel,
				OutputGuardHealthy: outputGuardHealthy,
				Err:                fmt.Errorf("kernel plugin panic: %v", r),
			})
			verdict = Verdict{
				Point:         req.Point,
				Action:        dec.Action,
				PolicyVersion: policyVersion,
				Reason:        "kernel_active_panic",
				TargetModel:   dec.TargetModel,
			}
			err = nil
		}
	}()

	active, builtin := k.resolveBindings(snap, req.Point)
	if active == nil {
		if snap.Profile == ProfileBank {
			return Verdict{
				Point:         req.Point,
				Action:        ActionBlock,
				PolicyVersion: snap.PolicyVersion,
				Reason:        "bank_no_plugin_registered_fail_closed",
			}, nil
		}
		return Verdict{
			Point:         req.Point,
			Action:        ActionAllow,
			PolicyVersion: snap.PolicyVersion,
			Reason:        "default_no_plugin_registered",
		}, nil
	}
	activeRef = active.ref

	var (
		v       Verdict
		eligErr error
	)
	if eligErr = secplug.RegistrationEligible(snap.Profile, active.ref.secplugRegistration()); eligErr != nil {
		err = eligErr
	} else {
		v, err = k.callPlugin(ctx, cfg, snap, req, *active)
	}
	if err == nil {
		v = gateRouteLocalVerdict(v, req.Point, cfg, outputGuardHealthy)
		if v.PolicyVersion == "" {
			v.PolicyVersion = snap.PolicyVersion
		}
		if v.Point == "" {
			v.Point = req.Point
		}
		return v, nil
	}

	var builtinRef *PluginRef
	if builtin != nil {
		ref := builtin.ref
		builtinRef = &ref
	}
	dec := HandleFailure(req.Point, snap.Profile, active.ref, builtinRef, FailureOptions{
		AllowLocalFallback: cfg.AllowLocalFallback && eligErr == nil,
		LocalApprovedModel: cfg.LocalApprovedModel,
		OutputGuardHealthy: outputGuardHealthy,
		Err:                err,
	})

	if dec.FallbackToBuiltin && builtin != nil && !active.ref.Builtin {
		k.activeFallbacks.Add(1)
		bv, berr := k.callPlugin(ctx, cfg, snap, req, *builtin)
		if berr == nil {
			if bv.PolicyVersion == "" {
				bv.PolicyVersion = snap.PolicyVersion
			}
			if bv.Point == "" {
				bv.Point = req.Point
			}
			return bv, nil
		}
		// Builtin fallback also failed; arbitrate again as builtin.
		bdec := HandleFailure(req.Point, snap.Profile, builtin.ref, nil, FailureOptions{
			AllowLocalFallback: cfg.AllowLocalFallback,
			LocalApprovedModel: cfg.LocalApprovedModel,
			OutputGuardHealthy: outputGuardHealthy,
			Err:                berr,
		})
		return Verdict{
			Point:         req.Point,
			Action:        bdec.Action,
			PolicyVersion: snap.PolicyVersion,
			Reason:        bdec.ReasonCode,
			TargetModel:   bdec.TargetModel,
		}, nil
	}

	return Verdict{
		Point:         req.Point,
		Action:        dec.Action,
		PolicyVersion: snap.PolicyVersion,
		Reason:        dec.ReasonCode,
		TargetModel:   dec.TargetModel,
	}, nil
}
