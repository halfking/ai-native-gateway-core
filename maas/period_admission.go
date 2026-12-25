package maas

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

const creditHoldLifetime = 15 * time.Minute

type periodGuardKey struct{}
type periodGuard struct {
	id   string
	undo atomic.Pointer[func()]
}

// TrackPeriodAdmission lets a synchronous handler release a hold on all
// unbilled exits, even when it fails before producing a telemetry event.
// Only successful reservations register cleanup. No policy means no DELETE.
func TrackPeriodAdmission(ctx context.Context, requestID string) (context.Context, func()) {
	guard := &periodGuard{id: requestID}
	return context.WithValue(ctx, periodGuardKey{}, guard), func() {
		if undo := guard.undo.Swap(nil); undo != nil {
			(*undo)()
		}
	}
}

func setPeriodCleanup(ctx context.Context, requestID string, undo *func()) {
	if guard, _ := ctx.Value(periodGuardKey{}).(*periodGuard); guard != nil && guard.id == requestID {
		guard.undo.Store(undo)
	}
}

// The same reservation covers every active period for one subject. Once
// the authoritative charge is visible it replaces the estimate, even if the
// operator changed the limit in the meantime. A rejected request has no
// posting, so its zero-charge terminal fact is sufficient for release.
const pendingPeriodCosts = `
 FROM (
    SELECT occurred_at,credits_charged FROM settled
    UNION ALL
    SELECT r.started_at,r.credits FROM period_quota_reservations r
    WHERE r.tenant_id=$3 AND r.scope=$%d AND r.subject_key=$%d
      AND r.request_id<>$%d AND r.expires_at>$%d AND r.started_at>=$1 AND r.started_at<$2
      AND r.request_id NOT IN (
         SELECT request_id FROM settled WHERE request_id IS NOT NULL
         UNION ALL
         SELECT request_id FROM terminal WHERE request_id IS NOT NULL AND COALESCE(credits_charged,0)=0
      )
 ) f`

func hasBlockingQuota(rules []periodQuotaRule) bool {
	for _, r := range rules {
		if r.OveragePolicy == "block" && r.LimitCredits > 0 && r.enabledPeriod() {
			return true
		}
	}
	return false
}

// Serialize just the short check-and-reserve transaction on the existing
// policy rows, in tenant/org/user order. Never hold a connection or row lock
// while contacting a provider. Normal uncapped traffic never enters here.
func (s *Service) reservePeriodQuota(ctx context.Context, tenantID string, orgID, userID int,
	scopes, keys []string, requestID string, estimate int64) (*BillingDecision, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rules, err := loadPeriodQuotaRules(ctx, tx, scopes, keys, true)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	decision := s.evaluatePeriodRules(ctx, tx, rules, tenantID, orgID, userID, requestID, estimate, now, true)
	if decision != nil && !decision.Allow {
		return decision, nil
	}
	reserved := make(map[string]bool)
	for _, rule := range rules {
		if reserved[rule.Scope] || rule.OveragePolicy != "block" || !rule.enabledPeriod() {
			continue
		}
		reserved[rule.Scope] = true
		// A tenant fact alone does not prove that its organization or owner
		// is already visible. Keep the attribution snapshot until expiry.
		_, err = tx.Exec(ctx, `DELETE FROM period_quota_reservations r
     WHERE r.tenant_id=$1 AND r.scope=$2 AND r.subject_key=$3
      AND r.expires_at<=$4`,
			tenantID, rule.Scope, rule.SubjectKey, now)
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO period_quota_reservations
     (tenant_id,scope,subject_key,request_id,credits,started_at,expires_at)
     VALUES($1,$2,$3,$4,$5,$6,$7)
     ON CONFLICT(tenant_id,scope,subject_key,request_id) DO UPDATE
       SET credits=GREATEST(period_quota_reservations.credits,EXCLUDED.credits)`,
			tenantID, rule.Scope, rule.SubjectKey, requestID, max(estimate, 1), now, now.Add(creditHoldLifetime))
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if len(reserved) > 0 {
		release := func() { s.cancelCreditReservations(ctx, tenantID, requestID) }
		setPeriodCleanup(ctx, requestID, &release)
	}
	return decision, nil
}

// If the lower level refuses this request, immediately return the estimate
// allocated by a previous level. No model call or wallet entry took place.
func (s *Service) cancelCreditReservations(ctx context.Context, tenantID, requestID string) {
	release, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_, err := s.pool.Exec(release, `WITH canceled AS (
       DELETE FROM wallet_credit_reservations WHERE tenant_id=$1 AND request_id=$2)
       DELETE FROM period_quota_reservations WHERE tenant_id=$1 AND request_id=$2`, tenantID, requestID)
	if err != nil && !isUndefinedTableErr(err) {
		slog.Warn("could not release rejected quota reservation", "request_id", requestID, "error", err)
	} else {
		setPeriodCleanup(ctx, requestID, nil)
	}
}
