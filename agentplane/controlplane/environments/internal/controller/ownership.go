package controller

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/prometheus/client_golang/prometheus"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// Ownership identifies one process across passes. The writer lock serializes
// a single pass; the row claim protects observations between passes.
type Ownership struct {
	Holder   string
	Duration time.Duration
}

func (r *Reconciler) withWriter(ctx context.Context, name string, work func(context.Context) error) error {
	if r.WithWriter == nil {
		return work(ctx)
	}
	return r.WithWriter(ctx, name, work)
}

func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	if r.Ownership.Holder == "" || r.Ownership.Duration <= 0 {
		return ctrl.Result{}, errors.New("Environment ownership is required")
	}
	var result ctrl.Result
	var admitted bool
	err := r.withWriter(ctx, req.Name, func(ctx context.Context) error {
		environment, err := r.Rows.Get(ctx, req.NamespacedName)
		if err != nil {
			r.idle.forget(req.NamespacedName)
			if !errors.Is(err, recordstore.ErrNotFound) {
				return err
			}
			r.States.Forget(req.NamespacedName)
			// Keep the Identity claim until teardown has removed the row.
			return r.Claims.Drop(ctx, req.NamespacedName)
		}
		version := environment.Revision
		owned, err := r.Rows.ClaimController(ctx, environment, r.Ownership.Holder, r.Ownership.Duration)
		if err != nil {
			claimAttempts.WithLabelValues("error").Inc()
			return err
		}
		if !owned || version != environment.Revision {
			r.States.Forget(req.NamespacedName)
			r.idle.forget(req.NamespacedName)
		}
		renew := r.Ownership.Duration / 3
		if !owned {
			claimAttempts.WithLabelValues("skipped").Inc()
			result.RequeueAfter = renew
			return nil
		}
		admitted = true
		if version == environment.Revision {
			claimAttempts.WithLabelValues("renewed").Inc()
		} else {
			claimAttempts.WithLabelValues("acquired").Inc()
		}
		result, err = r.reconcileOwned(ctx, environment)
		if err == nil {
			result.RequeueAfter = earliest(result.RequeueAfter, renew)
		}
		return err
	})
	if admitted && err == nil {
		lastPass.SetToCurrentTime()
	}
	return result, err
}

// ReleaseOwnership is only safe after a clean manager drain.
func (r *Reconciler) ReleaseOwnership(ctx context.Context) error {
	return r.Rows.ReleaseController(ctx, r.Ownership.Holder)
}

func (r *Reconciler) checkOwner(ctx context.Context, environment *environmentapi.Environment) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ok, err := r.Rows.CheckController(ctx, environment, r.Ownership.Holder)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Environment ownership or revision changed")
	}
	return nil
}

var lastPass = prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentplane_environment_last_success_timestamp_seconds", Help: "Unix time of the last successful Environment reconciliation on this replica."})

var claimAttempts = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "agentplane_environment_claim_total", Help: "Environment claim attempts by outcome.",
}, []string{"outcome"})

var ownership = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "agentplane_environment_ownership", Help: "Rows by ownership state at the last successful audit. Only local is per replica.",
}, []string{"state"})

var oldestExpired = prometheus.NewGauge(prometheus.GaugeOpts{
	Name: "agentplane_environment_oldest_expired_seconds", Help: "Time since the oldest outstanding expiry in the namespace at the last audit.",
})

var ownershipAudit = prometheus.NewGauge(prometheus.GaugeOpts{
	Name: "agentplane_environment_ownership_audit_timestamp_seconds", Help: "Unix time of the last successful ownership audit.",
})

func init() {
	metrics.Registry.MustRegister(lastPass, claimAttempts, ownership, oldestExpired, ownershipAudit)
}

func (r *Reconciler) auditOwnership(ctx context.Context) {
	counts, err := r.Rows.ControllerCounts(ctx, r.Namespace, r.Ownership.Holder)
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "Environment ownership audit incomplete")
		return
	}
	ownership.WithLabelValues("local").Set(float64(counts.Local))
	ownership.WithLabelValues("expired").Set(float64(counts.Expired))
	ownership.WithLabelValues("unclaimed").Set(float64(counts.Unclaimed))
	oldestExpired.Set(counts.OldestExpiredSeconds)
	ownershipAudit.SetToCurrentTime()
}
