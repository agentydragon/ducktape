// Package workloadprovisioner drives certificate provisioning from a registration inventory.
package workloadprovisioner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Driver is a leader-elected inventory and retry loop. A registration or Certificate readiness
// wakeup starts the next pass at once; the configured interval discovers missed changes. When the
// issuer asks for an earlier retry, the next pass honors it.
type Driver struct {
	sweep            func(context.Context) (time.Duration, error)
	every            time.Duration
	wake             <-chan struct{}
	certificateReady <-chan struct{}
}

// NewDriver constructs a runnable for the existing Policy Controller leader election. wake signals
// changed registration rows and certificateReady signals workload Certificate readiness events;
// either channel may be nil.
func NewDriver(records issuer.Registrations, every time.Duration, wake, certificateReady <-chan struct{}, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) (*Driver, error) {
	if records == nil || every <= 0 || len(namespaces) == 0 || objects == nil || reader == nil || clusterIssuer == "" {
		return nil, errors.New("the registration issuer requires registrations, a sweep interval, namespaces, Kubernetes clients and its ClusterIssuer")
	}
	namespaces = slices.Clone(namespaces)
	return &Driver{every: every, wake: wake, certificateReady: certificateReady, sweep: func(ctx context.Context) (time.Duration, error) {
		return reconcile(ctx, records, namespaces, objects, reader, clusterIssuer)
	}}, nil
}

func (*Driver) NeedLeaderElection() bool { return true }

func (d *Driver) Start(ctx context.Context) error {
	log := ctrl.Log.WithName("postgres-workload-provisioner")
	for ctx.Err() == nil {
		next := d.every
		requested, err := d.sweep(ctx)
		if requested > 0 {
			next = min(next, requested)
		}
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			log.Error(err, "reconciling PostgreSQL workload Certificates")
		}
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		case <-d.wake:
			timer.Stop()
		case <-d.certificateReady:
			timer.Stop()
		}
	}
	return nil
}

// ReconcileOnce runs one pass for tests that examine intermediate issuance states.
func ReconcileOnce(ctx context.Context, records issuer.Registrations, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) error {
	_, err := reconcile(ctx, records, namespaces, objects, reader, clusterIssuer)
	return err
}

func reconcile(ctx context.Context, records issuer.Registrations, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) (time.Duration, error) {
	provisioner := issuer.Reconciler{
		Client: objects, APIReader: reader, Issuer: clusterIssuer,
		Registrations: records,
	}
	var retryAfter time.Duration
	var failures []error
	for _, namespace := range namespaces {
		if err := ctx.Err(); err != nil {
			return retryAfter, errors.Join(append(failures, err)...)
		}
		if err := provisioner.SweepRevoked(ctx, namespace); err != nil {
			failures = append(failures, fmt.Errorf("collect workload artifacts in %s: %w", namespace, err))
			continue
		}
		inventory, err := records.List(ctx, namespace)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for _, record := range inventory {
			if err := ctx.Err(); err != nil {
				return retryAfter, errors.Join(append(failures, err)...)
			}
			key := types.NamespacedName{Namespace: record.Namespace, Name: record.Name}
			result, err := provisioner.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			if err != nil {
				failures = append(failures, fmt.Errorf("issue for %s: %w", key, err))
			} else if result.RequeueAfter > 0 && (retryAfter == 0 || result.RequeueAfter < retryAfter) {
				retryAfter = result.RequeueAfter
			}
		}
	}
	return retryAfter, errors.Join(failures...)
}
