package balancenorm

import "sort"

// PriorityKey is the routing priority level a queue item belongs to. Balance
// NEVER reorders across distinct PriorityKey values: operator priority is the
// highest dimension, and all balance ordering happens inside one level.
type PriorityKey struct {
	PriorityBucket bool // operator priority flag AND quota ok
	BillingRound   int  // 1 = free/plan/subscription, 2 = pay-as-you-go
	ManualPriority int  // lower = higher priority (binding.manual_priority, default 99)
	Tier           int  // binding routing tier (1/2/3/9)
}

// QueueItem is one row of the operator-facing balance queue.
type QueueItem struct {
	CredentialID    int
	ProviderID      int
	ProviderName    string
	CredentialLabel string
	CanonicalID     *int
	Model           string
	Priority        PriorityKey
	Snapshot        Snapshot
	Normalized      Normalized
}

// BuildQueue computes normalized balances and returns items ordered by:
//
//  1. priority level (highest first; balance never crosses this boundary);
//  2. inside a level: non-exhausted before exhausted, then Penalty ascending,
//     Urgency descending, EstimatedRequests descending, CredentialID ascending.
//
// It returns a new slice and does not mutate the input order.
func BuildQueue(items []QueueItem, opts Options) []QueueItem {
	out := make([]QueueItem, len(items))
	for i, item := range items {
		item.Normalized = Normalize(item.Snapshot, opts)
		out[i] = item
	}
	sort.SliceStable(out, func(i, j int) bool {
		return queueLess(out[i], out[j])
	})
	return out
}

func queueLess(a, b QueueItem) bool {
	// 1) Priority level boundaries — balance must never cross these.
	if a.Priority.PriorityBucket != b.Priority.PriorityBucket {
		return a.Priority.PriorityBucket
	}
	if a.Priority.BillingRound != b.Priority.BillingRound {
		return a.Priority.BillingRound < b.Priority.BillingRound
	}
	if a.Priority.ManualPriority != b.Priority.ManualPriority {
		return a.Priority.ManualPriority < b.Priority.ManualPriority
	}
	if a.Priority.Tier != b.Priority.Tier {
		return a.Priority.Tier < b.Priority.Tier
	}
	// 2) Same priority level — order by normalized balance signals.
	if a.Normalized.Exhausted != b.Normalized.Exhausted {
		return !a.Normalized.Exhausted
	}
	if a.Normalized.Penalty != b.Normalized.Penalty {
		return a.Normalized.Penalty < b.Normalized.Penalty
	}
	if a.Normalized.Urgency != b.Normalized.Urgency {
		return a.Normalized.Urgency > b.Normalized.Urgency
	}
	if a.Normalized.EstimatedRequests != b.Normalized.EstimatedRequests {
		return a.Normalized.EstimatedRequests > b.Normalized.EstimatedRequests
	}
	if a.CredentialID != b.CredentialID {
		return a.CredentialID < b.CredentialID
	}
	if a.ProviderID != b.ProviderID {
		return a.ProviderID < b.ProviderID
	}
	return a.Model < b.Model
}
