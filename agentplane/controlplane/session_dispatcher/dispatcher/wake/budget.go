package wake

import (
	"context"
	"errors"
	"time"
)

// ErrTargetGone means teardown won before the reservation could commit.
var ErrTargetGone = errors.New("wake target is deleting or absent")

// WakeBudgetKey is whose budget a wake attempt spends. Identities use their UID; services use their SPIFFE ID.
// Namespace and name are still written for older Dispatcher replicas.
type WakeBudgetKey struct {
	Namespace, Name, UID string
	ServiceSPIFFEID      string
}

// WakeBudget reserves a bounded automatic wake attempt without depending on Dispatcher storage.
// Implementations share reservations across replicas. Explicit resume does not reserve budget.
type WakeBudget interface {
	ReserveWakeAttempt(context.Context, WakeBudgetKey, string, int64) (time.Duration, error)
}
