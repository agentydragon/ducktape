// Package workloadprovisioner drives certificate provisioning from a registration inventory.
package workloadprovisioner

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ReconcileOnce is one convergence pass. Its caller must hold the
// Kubernetes leader lease and schedule retries or watches; no production manager uses it yet.
func ReconcileOnce(ctx context.Context, records issuer.Registrations, namespaces []string, objects client.Client, reader client.Reader, clusterIssuer string) error {
	if records == nil || objects == nil || reader == nil || clusterIssuer == "" {
		return errors.New("the registration issuer requires a database source, Kubernetes clients and its ClusterIssuer")
	}
	provisioner := issuer.Reconciler{
		Client: objects, APIReader: reader, Issuer: clusterIssuer,
		Registrations: records, AllowDetachedCertificates: true,
	}
	var failures []error
	for _, namespace := range namespaces {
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
				return errors.Join(append(failures, err)...)
			}
			key := client.ObjectKeyFromObject(&record)
			if _, err := provisioner.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
				failures = append(failures, fmt.Errorf("issue for %s: %w", key, err))
			}
		}
	}
	return errors.Join(failures...)
}
