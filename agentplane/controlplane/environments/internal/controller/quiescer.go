package controller

import (
	"context"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
)

// QuiesceResult is an Environment Runtime's answer to a quiesce.
type QuiesceResult struct {
	// True unless the Environment Runtime explicitly reports QUIESCE_STAGE_QUIESCED. An absent or
	// unknown stage is not final.
	Quiescing bool
}

// Quiescer asks an Environment's Environment Runtime to seal every Session. A non-nil ifIdleSince makes
// the request conditional: an Environment Runtime that is busy, or idle since another instant,
// refuses with `ABORTED` instead of beginning to quiesce.
type Quiescer interface {
	Quiesce(ctx context.Context, environment *environmentapi.Environment, ifIdleSince *time.Time) (QuiesceResult, error)
}

// Publish admission and the retry deadline in one version-checked transaction.
// An idle probe drains the route without committing the Environment to suspension.
func (r *Reconciler) recordQuiesce(ctx context.Context, environment *environmentapi.Environment, w workload, uid string, snapshot RuntimeSnapshot) error {
	if err := r.checkOwner(ctx, environment); err != nil {
		return err
	}
	now := r.Now()
	environment.Status.QuiesceAttempt = &environmentapi.QuiesceAttempt{RunnerPodUID: uid, AttemptedAt: metav1.NewTime(now)}
	environment.Status.RuntimeAssignment = runtimeAssignmentForMode(environment, w, snapshot, false, true, now)
	return r.Rows.WriteStatus(ctx, environment)
}

func (r *Reconciler) sendQuiesce(ctx context.Context, environment *environmentapi.Environment, idle *time.Time) (QuiesceResult, error) {
	if err := r.checkOwner(ctx, environment); err != nil {
		return QuiesceResult{}, err
	}
	result, err := r.Quiescer.Quiesce(ctx, environment, idle)
	if lost := r.checkOwner(ctx, environment); lost != nil {
		return QuiesceResult{}, lost
	}
	return result, err
}
