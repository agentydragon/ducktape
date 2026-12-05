package recordstore

import (
	"context"
	"fmt"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// Mirror copies every Sandbox in Namespace into the Store. Only the leader runs it.
type Mirror struct {
	// Client reads the manager's cache, which drives reconciles.
	Client client.Reader
	// Objects reads the API server: neither the sweep's listing nor a removal may lag a Sandbox the cache has not
	// seen yet.
	Objects   client.Reader
	Store     *Store
	Namespace string
	// SweepInterval is the period of the sweep that drops rows of Sandboxes deleted while no replica led.
	SweepInterval time.Duration
}

func (m *Mirror) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var sandbox sandboxapi.Sandbox
	err := m.Client.Get(ctx, request.NamespacedName, &sandbox)
	if apierrors.IsNotFound(err) {
		// The cache can lag a Sandbox created again under this name, whose create wrote its row through.
		return ctrl.Result{}, m.Store.current(ctx, m.Objects, request.NamespacedName, m.Store.Put)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, m.Store.Put(ctx, &sandbox)
}

func (m *Mirror) SetupWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(mgr).Named("sandbox-record-mirror").For(&sandboxapi.Sandbox{}).Complete(m); err != nil {
		return err
	}
	// Runnables without NeedLeaderElection run on the leader only.
	return mgr.Add(manager.RunnableFunc(m.sweep))
}

// sweep runs Store.Sweep at startup and on a ticker until ctx ends.
func (m *Mirror) sweep(ctx context.Context) error {
	log := ctrl.Log.WithName("sandbox-record-mirror")
	ticker := time.NewTicker(m.SweepInterval)
	defer ticker.Stop()
	for {
		if err := m.Store.Sweep(ctx, m.Namespace, m.list); err != nil && ctx.Err() == nil {
			log.Error(err, "Sandbox record sweep failed; the next tick retries")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (m *Mirror) list(ctx context.Context) ([]types.UID, error) {
	var sandboxes sandboxapi.SandboxList
	if err := m.Objects.List(ctx, &sandboxes, client.InNamespace(m.Namespace)); err != nil {
		return nil, fmt.Errorf("list Sandboxes: %w", err)
	}
	uids := make([]types.UID, len(sandboxes.Items))
	for i, sandbox := range sandboxes.Items {
		uids[i] = sandbox.UID
	}
	return uids, nil
}
