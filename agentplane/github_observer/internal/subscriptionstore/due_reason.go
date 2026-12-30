package subscriptionstore

// DueReason is why a subscription's source became due. It is written with each next_attempt and is a bounded
// metric dimension. SQL writers that cannot take a parameter (watchrow.Insert, the fanout wake and idle
// schedules) spell their value literally; keep those in sync.
type DueReason string

const (
	// DueFollow is a new or revived subscription's first read.
	DueFollow DueReason = "follow"
	// DueWake is ingress that may concern the subscription.
	DueWake DueReason = "wake"
	// DueContinuation is a full page, or ingress that committed while the page was read.
	DueContinuation DueReason = "continuation"
	// DueRepair is the periodic repair of a resource that has no other pending work.
	DueRepair DueReason = "repair"
	// DueBudgetDeferral is a read the GitHub PR API budget turned away.
	DueBudgetDeferral DueReason = "budget_deferral"
	// DueLeaseDeferral is a read another worker's shared refresh lease held off.
	DueLeaseDeferral DueReason = "lease_deferral"
	// DueMergeabilityRecheck is a PR whose mergeability GitHub had not computed yet.
	DueMergeabilityRecheck DueReason = "mergeability_recheck"
	// DueBranchFreshness is the freshness bound of a subscription observing branch heads.
	DueBranchFreshness DueReason = "branch_freshness"
	// DueFailureRetry is the retry of a failed read.
	DueFailureRetry DueReason = "failure_retry"
	// DueUnknown is a deadline written without a reason, or with one this release does not know.
	DueUnknown DueReason = "unknown"
)

var dueReasons = map[DueReason]bool{
	DueFollow: true, DueWake: true, DueContinuation: true, DueRepair: true,
	DueBudgetDeferral: true, DueLeaseDeferral: true, DueMergeabilityRecheck: true, DueBranchFreshness: true,
	DueFailureRetry: true,
}

// Stored reasons may come from a newer replica, so an unrecognized one decodes as unknown.
func decodeDueReason(stored *string) DueReason {
	if stored == nil || !dueReasons[DueReason(*stored)] {
		return DueUnknown
	}
	return DueReason(*stored)
}
