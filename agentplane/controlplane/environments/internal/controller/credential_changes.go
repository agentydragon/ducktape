package controller

import (
	"context"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

type credentialOwner struct {
	key types.NamespacedName
	uid types.UID
}

// credentialChanges installs the callback before workers start. Never wait under
// the Environment writer lock. The first frame covers issuance racing watch setup.
// A lost stream or a peer without the readiness field leaves the usual retry intact.
func (r *Reconciler) credentialChanges() source.Source {
	return source.Func(func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		var pending sync.Map
		r.watchPending = func(owner credentialOwner, retry time.Duration) {
			if _, loaded := pending.LoadOrStore(owner, struct{}{}); loaded {
				return
			}
			go func() {
				wait, cancel := context.WithTimeout(ctx, retry)
				defer cancel()
				err := waitForCredential(wait, r.RegistrationWatch, owner)
				// Allow the next pass to watch a new binding even if it starts immediately.
				pending.Delete(owner)
				if err != nil {
					if wait.Err() == nil {
						ctrl.LoggerFrom(ctx).V(1).Info("Credential watch interrupted, retaining scheduled retry", "environment", owner.key, "error", err)
					}
					return
				}
				// Only enqueue a name. Reconcile must read the current UID, claim ownership
				// and check the exact credential and binding again before acting.
				queue.Add(reconcile.Request{NamespacedName: owner.key})
			}()
		}
		return nil
	})
}

func waitForCredential(ctx context.Context, policy policypb.PolicyServiceClient, owner credentialOwner) error {
	stream, err := policy.WatchEnvironmentWorkloadIdentity(ctx, &policypb.WatchEnvironmentWorkloadIdentityRequest{
		Owner: &policypb.WorkloadRegistrationOwner{Namespace: owner.key.Namespace, Name: owner.key.Name, EnvironmentUid: string(owner.uid)},
	})
	if err != nil {
		return err
	}
	for {
		state, err := stream.Recv()
		if err != nil {
			return err
		}
		if state.GetCredentialReady() {
			return nil
		}
	}
}
