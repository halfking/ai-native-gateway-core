package kernel

import (
	"context"
	"slices"
	"time"
)

// Engaged reports whether the kernel is globally enabled in shadow or active
// mode. Request paths use it as a cheap pre-check: when it returns false
// (default configuration, nil kernel, or MODE=off) callers must keep using the
// legacy objects untouched, so the v1 path pays nothing beyond one nil check.
func (k *Kernel) Engaged() bool {
	if k == nil {
		return false
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.cfg.Enabled && k.cfg.Mode != ModeOff && k.cfg.Mode.Valid()
}

// ObserveLegacy evaluates an enforcement point against a legacy decision that
// the v1 path has ALREADY produced (or will produce unchanged). Unlike Execute,
// it never invokes the legacy implementation, so side-effecting v1 steps such
// as input redaction (which persists placeholder mappings) are never re-run.
//
// Returned mode tells the caller how to treat the returned verdict:
//   - ModeOff: kernel not applicable; caller must ignore the verdict and keep
//     the exact legacy behaviour.
//   - ModeShadow: a metadata-only diff event was recorded when decisions
//     differ; caller must still keep the exact legacy behaviour.
//   - ModeActive: caller enforces the returned kernel verdict.
//
// legacy.Reason and kernel reasons are never copied into diff events; only
// actions, rule IDs, latencies and error codes are recorded.
func (k *Kernel) ObserveLegacy(
	ctx context.Context,
	snap *RequestSnapshot,
	meta RequestMeta,
	point EnforcementPoint,
	legacy Verdict,
	legacyLatency time.Duration,
) (Mode, Verdict) {
	if k == nil {
		return ModeOff, legacy
	}
	k.totalEvaluations.Add(1)

	k.mu.RLock()
	cfg := k.cfg.Clone()
	outputGuardHealthy := k.outputGuardHealthy
	observer := k.observer
	k.mu.RUnlock()

	mode := cfg.EffectiveMode(meta.TenantID, point)
	if mode == ModeOff {
		k.offPassthroughs.Add(1)
		return ModeOff, legacy
	}

	if snap == nil {
		snap = RequestSnapshotFromContext(ctx)
	}
	if snap == nil {
		snap = k.PinRequest(meta)
	}
	req := EvalRequest{Meta: meta, Point: point, PolicyVersion: snap.PolicyVersion, Legacy: &legacy}

	if mode == ModeShadow {
		k.shadowEvaluations.Add(1)
		start := time.Now()
		kernelVerdict, errCode := k.evalKernelSafe(ctx, snap, req, cfg, outputGuardHealthy)
		kernelLatency := time.Since(start).Milliseconds()
		if errCode != "" {
			k.shadowKernelErrors.Add(1)
		}
		if errCode != "" || legacy.Action != kernelVerdict.Action || legacy.Modified != kernelVerdict.Modified {
			k.shadowDiffCount.Add(1)
			if observer != nil {
				observer(ShadowDiffEvent{
					RequestID:       meta.RequestID,
					TenantID:        meta.TenantID,
					Point:           point,
					PolicyVersion:   snap.PolicyVersion,
					LegacyAction:    legacy.Action,
					KernelAction:    kernelVerdict.Action,
					LegacyModified:  legacy.Modified,
					KernelModified:  kernelVerdict.Modified,
					RuleIDs:         slices.Clone(kernelVerdict.RuleIDs),
					LegacyLatencyMs: legacyLatency.Milliseconds(),
					KernelLatencyMs: kernelLatency,
					KernelErrCode:   errCode,
					Timestamp:       time.Now().UTC(),
				})
			}
		}
		return ModeShadow, kernelVerdict
	}

	k.activeEvaluations.Add(1)
	verdict, _ := k.evalActive(ctx, snap, req, cfg, outputGuardHealthy)
	switch verdict.Action {
	case ActionBlock:
		k.activeBlocks.Add(1)
	case ActionRouteLocal:
		k.activeRouteLocals.Add(1)
	}
	return ModeActive, verdict
}

// ProfileOf returns the pinned profile, defaulting to ProfileDefault.
func (s *RequestSnapshot) ProfileOf() Profile {
	if s == nil || s.Profile == "" {
		return ProfileDefault
	}
	return s.Profile
}
