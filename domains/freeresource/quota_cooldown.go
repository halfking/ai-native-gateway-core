package freeresource

import (
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

const defaultRateLimitCooldown = time.Minute

type quotaCooldownKey struct {
	tenantID     string
	credentialID int64
	providerCode string
	modelID      string
}

type quotaCooldownEntry struct {
	resetAt   time.Time
	permanent bool
}

// quotaCooldownResetAt applies the same precedence as durable 429 correction.
// Explicit headers win, then Google RetryInfo or quota body reset evidence, and
// finally a conservative one-minute delay for a headerless transient 429.
func quotaCooldownResetAt(now time.Time, req CorrectionRequest) (time.Time, bool) {
	now = now.UTC()
	_, resetAt := parseRetryAfter(now, req.Headers)
	headerHadReset := !resetAt.Equal(now)
	classification := errorsx.ClassifyQuota429Body(req.Body)
	if !headerHadReset && len(req.Body) > 0 {
		if googleReset, ok := googleQuotaResetFromBody(req.Body, now); ok {
			resetAt = googleReset
		} else {
			switch classification {
			case errorsx.KindQuotaPeriodic:
				resetAt = errorsx.NextQuotaReset(string(req.Body), now)
			case errorsx.KindQuotaPermanent:
				return time.Time{}, true
			}
		}
	}
	if resetAt.IsZero() || !resetAt.After(now) {
		return now.Add(defaultRateLimitCooldown), false
	}
	return resetAt.UTC(), false
}

func quotaCooldownKeyFor(tenantID string, credentialID int64, providerCode, modelID string) quotaCooldownKey {
	if tenantID == "" {
		tenantID = "default"
	}
	return quotaCooldownKey{
		tenantID:     escapeTenant(tenantID),
		credentialID: credentialID,
		providerCode: normalizeCooldownPart(providerCode),
		modelID:      normalizeCooldownPart(modelID),
	}
}

func normalizeCooldownPart(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// MarkCooldown updates the in-memory gate synchronously. The database writer
// still persists the same CorrectionRequest asynchronously.
func (qt *QuotaTracker) MarkCooldown(req CorrectionRequest) uint64 {
	return qt.markCooldownAt(req, time.Now().UTC())
}

func (qt *QuotaTracker) markCooldownAt(req CorrectionRequest, now time.Time) uint64 {
	if qt == nil {
		return 0
	}
	resetAt, permanent := quotaCooldownResetAt(now, req)
	key := quotaCooldownKeyFor(req.TenantID, req.CredentialID, req.ProviderCode, req.ModelID)
	unlockKey := qt.lockCooldownKey(key)
	defer unlockKey()
	qt.cooldownMu.Lock()
	defer qt.cooldownMu.Unlock()
	if qt.cooldowns == nil {
		qt.cooldowns = make(map[quotaCooldownKey]quotaCooldownEntry)
	}
	if qt.cooldownClearedGeneration == nil {
		qt.cooldownClearedGeneration = make(map[quotaCooldownKey]uint64)
	}
	if qt.cooldownLatestGeneration == nil {
		qt.cooldownLatestGeneration = make(map[quotaCooldownKey]uint64)
	}
	qt.cooldownGeneration++
	generation := qt.cooldownGeneration
	delete(qt.cooldownClearedGeneration, key)
	qt.cooldownLatestGeneration[key] = generation
	qt.cooldowns[key] = quotaCooldownEntry{resetAt: resetAt, permanent: permanent}
	return generation
}

func (qt *QuotaTracker) cooldownActive(req PreflightRequest) bool {
	return qt.cooldownActiveAt(req, time.Now().UTC())
}

func (qt *QuotaTracker) cooldownActiveAt(req PreflightRequest, now time.Time) bool {
	if qt == nil {
		return false
	}
	key := quotaCooldownKeyFor(req.TenantID, req.CredentialID, req.ProviderCode, req.ModelID)
	unlockKey := qt.lockCooldownKey(key)
	defer unlockKey()
	qt.cooldownMu.Lock()
	defer qt.cooldownMu.Unlock()
	entry, ok := qt.cooldowns[key]
	if !ok {
		return false
	}
	if entry.permanent {
		return true
	}
	if entry.resetAt.After(now.UTC()) {
		return true
	}
	delete(qt.cooldowns, key)
	return false
}

func (qt *QuotaTracker) clearCooldown(req ApplyRequest) {
	if qt == nil {
		return
	}
	key := quotaCooldownKeyFor(req.TenantID, req.CredentialID, req.ProviderCode, req.ModelID)
	unlockKey := qt.lockCooldownKey(key)
	defer unlockKey()
	qt.cooldownMu.Lock()
	qt.clearCooldownLocked(key)
	qt.cooldownMu.Unlock()
}

func (qt *QuotaTracker) clearCooldownLocked(key quotaCooldownKey) {
	delete(qt.cooldowns, key)
	if qt.cooldownClearedGeneration == nil {
		qt.cooldownClearedGeneration = make(map[quotaCooldownKey]uint64)
	}
	qt.cooldownGeneration++
	qt.cooldownClearedGeneration[key] = qt.cooldownGeneration
}

func (qt *QuotaTracker) correctionSuperseded(req CorrectionRequest) bool {
	if qt == nil || req.CooldownGeneration == 0 {
		return false
	}
	key := quotaCooldownKeyFor(req.TenantID, req.CredentialID, req.ProviderCode, req.ModelID)
	unlockKey := qt.lockCooldownKey(key)
	defer unlockKey()
	qt.cooldownMu.Lock()
	defer qt.cooldownMu.Unlock()
	return qt.correctionSupersededLocked(key, req.CooldownGeneration)
}

func (qt *QuotaTracker) correctionSupersededLocked(key quotaCooldownKey, generation uint64) bool {
	if generation == 0 {
		return false
	}
	if latest, ok := qt.cooldownLatestGeneration[key]; ok && latest > generation {
		return true
	}
	cleared, ok := qt.cooldownClearedGeneration[key]
	return ok && cleared > generation
}

func (qt *QuotaTracker) currentCooldownGenerationLocked(key quotaCooldownKey) uint64 {
	current := qt.cooldownLatestGeneration[key]
	if cleared := qt.cooldownClearedGeneration[key]; cleared > current {
		current = cleared
	}
	return current
}

// CurrentCooldownGeneration returns the ordering point for a credential. The
// caller captures it before starting a network fetch and includes it with the
// resulting snapshot so a newer local event can supersede that snapshot.
func (qt *QuotaTracker) CurrentCooldownGeneration(tenantID string, credentialID int64, providerCode, modelID string) uint64 {
	if qt == nil {
		return 0
	}
	key := quotaCooldownKeyFor(tenantID, credentialID, providerCode, modelID)
	unlockKey := qt.lockCooldownKey(key)
	defer unlockKey()
	qt.cooldownMu.Lock()
	defer qt.cooldownMu.Unlock()
	return qt.currentCooldownGenerationLocked(key)
}

func (qt *QuotaTracker) lockCooldownKey(key quotaCooldownKey) func() {
	if qt == nil {
		return func() {}
	}
	qt.cooldownMu.Lock()
	if qt.cooldownLocks == nil {
		qt.cooldownLocks = make(map[quotaCooldownKey]*sync.Mutex)
	}
	keyLock := qt.cooldownLocks[key]
	if keyLock == nil {
		keyLock = &sync.Mutex{}
		qt.cooldownLocks[key] = keyLock
	}
	qt.cooldownMu.Unlock()
	keyLock.Lock()
	return keyLock.Unlock
}

// lockCorrectionGeneration serializes the durable transaction with newer
// marks and healthy clears. Holding the key lock until commit closes the
// check-then-commit window where an old queued correction could otherwise
// overwrite a newer event after correctionSuperseded returned.
func (qt *QuotaTracker) lockCorrectionGeneration(req CorrectionRequest) (func(), bool) {
	if qt == nil || !req.CooldownMarked {
		return func() {}, true
	}
	key := quotaCooldownKeyFor(req.TenantID, req.CredentialID, req.ProviderCode, req.ModelID)
	unlockKey := qt.lockCooldownKey(key)
	qt.cooldownMu.Lock()
	if qt.correctionSupersededLocked(key, req.CooldownGeneration) {
		qt.cooldownMu.Unlock()
		unlockKey()
		return func() {}, false
	}
	qt.cooldownMu.Unlock()
	return unlockKey, true
}

// lockApplyGeneration gives fresh proactive evidence the same ordering
// guarantee as queued corrections. Cached snapshots never enter this path.
func (qt *QuotaTracker) lockApplyGeneration(req ApplyRequest) (func(), bool) {
	if qt == nil || !req.Fresh {
		return func() {}, false
	}
	key := quotaCooldownKeyFor(req.TenantID, req.CredentialID, req.ProviderCode, req.ModelID)
	unlockKey := qt.lockCooldownKey(key)
	qt.cooldownMu.Lock()
	if current := qt.currentCooldownGenerationLocked(key); current > req.CooldownGeneration {
		qt.cooldownMu.Unlock()
		unlockKey()
		return func() {}, true
	}
	qt.cooldownMu.Unlock()
	return unlockKey, false
}
