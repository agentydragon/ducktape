package state

import "time"

// White-box probes for the integration tests. These stay out of the service API.
const IngressLock = githubIngressLock

func (l RefreshLease) Expiry() time.Time { return l.held.Until }

func BudgetDeferral(installation int64, until time.Time) *RefreshDeferredError {
	return &RefreshDeferredError{Until: until, budgetInstallation: &installation}
}
