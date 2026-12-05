// Package workloadprovisioner drives certificate provisioning from a registration inventory.
package workloadprovisioner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// AuthorityRecords pins one active registration epoch. WithAuthority fences an individual
// Kubernetes write against an authority change. The callback must not make registration reads
// or writes: those take their own SQL locks and could block behind a concurrent authority change.
type AuthorityRecords interface {
	issuer.Registrations
	WithAuthority(context.Context, func() error) error
}

// Driver is a leader-elected inventory and retry loop. Each pass opens a new epoch-scoped
// inventory. A wakeup starts the next pass at once; the configured interval discovers rows changed
// while no wakeup arrived and repairs missed changes. When the issuer asks for an earlier retry,
// the next pass honors it.
type Driver struct {
	open  func(context.Context) (AuthorityRecords, error)
	sweep func(context.Context, AuthorityRecords) (time.Duration, error)
	every time.Duration
	wake  <-chan struct{}
}

// NewDriver constructs a runnable for the existing Policy Controller leader election. The
// source returns a nil inventory while PostgreSQL is not authoritative. wake signals a changed
// registration row; nil leaves only the interval.
func NewDriver(open func(context.Context) (AuthorityRecords, error), every time.Duration, wake <-chan struct{}, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) (*Driver, error) {
	if open == nil || every <= 0 || len(namespaces) == 0 || objects == nil || reader == nil || clusterIssuer == "" {
		return nil, errors.New("the registration issuer requires a source, sweep interval, namespaces, Kubernetes clients and its ClusterIssuer")
	}
	namespaces = slices.Clone(namespaces)
	return &Driver{open: open, every: every, wake: wake, sweep: func(ctx context.Context, records AuthorityRecords) (time.Duration, error) {
		return reconcile(ctx, records, namespaces, objects, reader, clusterIssuer)
	}}, nil
}

func (*Driver) NeedLeaderElection() bool { return true }

func (d *Driver) Start(ctx context.Context) error {
	log := ctrl.Log.WithName("postgres-workload-provisioner")
	for ctx.Err() == nil {
		next := d.every
		records, err := d.open(ctx)
		if err == nil && records != nil {
			var requested time.Duration
			requested, err = d.sweep(ctx, records)
			if requested > 0 {
				next = min(next, requested)
			}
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
		}
	}
	return nil
}

// ReconcileOnce runs one pass for tests that examine intermediate issuance states.
func ReconcileOnce(ctx context.Context, records AuthorityRecords, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) error {
	_, err := reconcile(ctx, records, namespaces, objects, reader, clusterIssuer)
	return err
}

type fencedWrites struct {
	client.Client
	authority AuthorityRecords
}

func (w fencedWrites) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return w.authority.WithAuthority(ctx, func() error { return w.Client.Create(ctx, obj, opts...) })
}

func (w fencedWrites) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	return w.authority.WithAuthority(ctx, func() error { return w.Client.Delete(ctx, obj, opts...) })
}

func reconcile(ctx context.Context, records AuthorityRecords, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) (time.Duration, error) {
	provisioner := issuer.Reconciler{
		Client: fencedWrites{objects, records}, APIReader: reader, Issuer: clusterIssuer,
		Registrations: records, AllowDetachedCertificates: true,
	}
	var retryAfter time.Duration
	var failures []error
	for _, namespace := range namespaces {
		if err := ctx.Err(); err != nil {
			return retryAfter, errors.Join(append(failures, err)...)
		}
		if err := provisioner.SweepDetachedCertificates(ctx, namespace); err != nil {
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
			key := client.ObjectKeyFromObject(&record)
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
