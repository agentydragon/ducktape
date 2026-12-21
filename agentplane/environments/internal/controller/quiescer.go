package sandboxcontroller

import (
	"context"
	"errors"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

// QuiesceResult is an Environment Runtime's answer to a quiesce.
type QuiesceResult struct {
	// True unless the Environment Runtime explicitly reports QUIESCE_STAGE_QUIESCED. An absent or
	// unknown stage is not final.
	Quiescing bool
}

// Quiescer asks a Sandbox's Environment Runtime to seal every Session. A non-nil ifIdleSince makes
// the request conditional: an Environment Runtime that is busy, or idle since another instant,
// refuses with `ABORTED` instead of beginning to quiesce.
type Quiescer interface {
	Quiesce(ctx context.Context, sandbox *sandboxapi.Sandbox, ifIdleSince *time.Time) (QuiesceResult, error)
}

func (r *Reconciler) checkOwner(ctx context.Context, sb *sandboxapi.Sandbox) error {
	if err := ctx.Err(); err != nil || r.Owner == "" {
		return err
	}
	ok, err := r.Rows.CheckController(ctx, sb, r.Owner)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Sandbox ownership or revision changed")
	}
	return nil
}

// Publish admission and the retry deadline in one version-checked transaction.
// An idle probe drains the route without committing the Sandbox to suspension.
func (r *Reconciler) recordQuiesce(ctx context.Context, sb *sandboxapi.Sandbox, w workload, uid string, snapshot RuntimeSnapshot) error {
	if err := r.checkOwner(ctx, sb); err != nil {
		return err
	}
	now := r.Now()
	sb.Status.QuiesceAttempt = &sandboxapi.QuiesceAttempt{RunnerPodUID: uid, AttemptedAt: metav1.NewTime(now)}
	sb.Status.RuntimeAssignment = runtimeAssignmentForMode(sb, w, snapshot, false, true, now)
	return r.Rows.WriteStatus(ctx, sb)
}

func (r *Reconciler) sendQuiesce(ctx context.Context, sb *sandboxapi.Sandbox, idle *time.Time) (QuiesceResult, error) {
	if err := r.checkOwner(ctx, sb); err != nil {
		return QuiesceResult{}, err
	}
	result, err := r.Quiescer.Quiesce(ctx, sb, idle)
	if lost := r.checkOwner(ctx, sb); lost != nil {
		return QuiesceResult{}, lost
	}
	return result, err
}
