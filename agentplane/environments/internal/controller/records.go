package sandboxcontroller

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/sethvargo/go-retry"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// sandboxes reads Sandboxes from their rows and every other kind from objects.
func (r *Reconciler) sandboxes(objects client.Reader) client.Reader {
	return recordstore.Reader{Store: r.Rows, Objects: objects}
}

// rowChanges enqueues the Sandbox each row change notice names, and every recorded Sandbox once the notices connect
// and again after each reconnection, because notices sent meanwhile are lost.
func (r *Reconciler) rowChanges() source.Source {
	return source.Func(func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		reconnected, stop, err := r.Rows.SubscribeNames(func(name types.NamespacedName) {
			if name.Namespace == r.Namespace {
				queue.Add(reconcile.Request{NamespacedName: name})
			}
		})
		if err != nil {
			return err
		}
		go func() {
			defer stop()
			for {
				if err := retry.Do(ctx, sourceListRetry(), func(ctx context.Context) error {
					recorded, _, err := r.Rows.List(ctx, r.Namespace, "", 0)
					if err != nil {
						ctrl.LoggerFrom(ctx).Error(err, "listing Sandbox rows failed; retrying")
						return retry.RetryableError(err)
					}
					for i := range recorded {
						queue.Add(reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&recorded[i])})
					}
					return nil
				}); err != nil {
					return // Every failure is retried, so only ctx ending stops it: the manager is stopping.
				}
				r.auditOwnership(ctx)
				if err := r.auditChildren(ctx); err != nil {
					ctrl.LoggerFrom(ctx).Error(err, "Sandbox orphan audit incomplete")
				}
				// Repair a dropped event or a resolved conflict outside our cache selector.
				interval := r.RepairInterval
				if interval <= 0 {
					interval = quiesceDeadline
				}
				select {
				case <-ctx.Done():
					return
				case <-reconnected:
				case <-time.After(wait.Jitter(interval, 0.2)):
				}
			}
		}()
		return nil
	})
}

var orphanChildren = prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentplane_sandbox_orphan_children", Help: "UID-labelled children with no corresponding Sandbox at the last completed audit."})

var unconfirmedCreates = prometheus.NewCounter(prometheus.CounterOpts{Name: "agentplane_sandbox_unconfirmed_create_total", Help: "Reconciliations blocked waiting for live evidence of a child create."})

var lastPass = prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentplane_sandbox_last_success_timestamp_seconds", Help: "Unix time of the last successful Sandbox reconciliation on this replica."})

var claimAttempts = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "agentplane_sandbox_claim_total", Help: "Sandbox claim attempts by outcome.",
}, []string{"outcome"})

var ownership = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "agentplane_sandbox_ownership", Help: "Rows by ownership state at the last successful audit. Only local is per replica.",
}, []string{"state"})

var oldestExpired = prometheus.NewGauge(prometheus.GaugeOpts{
	Name: "agentplane_sandbox_oldest_expired_seconds", Help: "Time since the oldest outstanding expiry in the namespace at the last audit.",
})

var ownershipAudit = prometheus.NewGauge(prometheus.GaugeOpts{
	Name: "agentplane_sandbox_ownership_audit_timestamp_seconds", Help: "Unix time of the last successful ownership audit.",
})

func init() {
	metrics.Registry.MustRegister(orphanChildren, unconfirmedCreates, lastPass, claimAttempts, ownership, oldestExpired, ownershipAudit)
}

func (r *Reconciler) auditOwnership(ctx context.Context) {
	counts, err := r.Rows.ControllerCounts(ctx, r.Namespace, r.Owner)
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "Sandbox ownership audit incomplete")
		return
	}
	ownership.WithLabelValues("local").Set(float64(counts.Local))
	ownership.WithLabelValues("expired").Set(float64(counts.Expired))
	ownership.WithLabelValues("unclaimed").Set(float64(counts.Unclaimed))
	oldestExpired.Set(counts.OldestExpiredSeconds)
	ownershipAudit.SetToCurrentTime()
}

// Report drift, never infer authority to delete from a missing parent.
func (r *Reconciler) auditChildren(ctx context.Context) error {
	kinds := []client.ObjectList{&corev1.PodList{}, &corev1.ConfigMapList{}, &corev1.PersistentVolumeClaimList{}}
	if r.Kube.kubeVirt {
		kinds = append(kinds, &kubevirtv1.VirtualMachineList{}, &kubevirtv1.VirtualMachineInstanceList{})
	}
	var children []client.Object
	for _, list := range kinds {
		if err := r.Kube.uncached.List(ctx, list, client.InNamespace(r.Namespace), client.HasLabels{reference.SandboxUIDLabel}); err != nil {
			return err
		}
		if err := meta.EachListItem(list, func(child runtime.Object) error {
			children = append(children, child.(client.Object))
			return nil
		}); err != nil {
			return err
		}
	}
	rows, _, err := r.Rows.List(ctx, r.Namespace, "", 0)
	if err != nil {
		return err
	}
	live := make(map[string]bool, len(rows))
	for i := range rows {
		live[string(rows[i].UID)] = true
	}
	var orphans int
	for _, child := range children {
		uid := child.GetLabels()[reference.SandboxUIDLabel]
		if !live[uid] {
			orphans++
			ctrl.LoggerFrom(ctx).Info("Sandbox child without recorded parent", "sandboxUID", uid, "child", client.ObjectKeyFromObject(child), "childUID", child.GetUID())
		}
	}
	orphanChildren.Set(float64(orphans))
	return nil
}
