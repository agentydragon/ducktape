package reader

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"k8s.io/client-go/util/workqueue"
)

// PolicyWatches follows a single pair of PolicyService streams for the rule indexes of one service.
type PolicyWatches struct {
	watches    *Watches
	policy     policypb.PolicyServiceClient
	identities []func([]auth.Identity, bool)
	sets       []changes[*policyapi.PolicySet]
	bindings   []changes[*policyapi.PolicyBinding]
}

type changes[T any] struct {
	put      func(T)
	remove   func(string)
	snapshot func(upserts []T, removed []string)
}

// WatchPolicy starts following the policy namespace when w runs. Each registered rule index
// receives the same set and binding events.
func WatchPolicy(w *Watches, policy policypb.PolicyServiceClient, namespace string, identities *identitycache.Cache) (*PolicyWatches, error) {
	if policy == nil || namespace == "" || identities == nil {
		return nil, errors.New("reader: PolicyService client, namespace and Identity view are required")
	}
	r := &PolicyWatches{watches: w, policy: policy}
	addPolicyFeed(w, PolicySets, namespace, r.watchSets, &r.sets)
	addPolicyFeed(w, PolicyBindings, namespace, r.watchBindings, &r.bindings)
	followView(w, identities, &r.identities)
	return r, nil
}

// WatchRules keeps index equal to the PolicyService view without reporting a condition.
func WatchRules[R any](w *PolicyWatches, index *Index[R]) {
	w.sets = append(w.sets, changes[*policyapi.PolicySet]{put: index.PutPolicySet, remove: index.DeletePolicySet, snapshot: index.replacePolicySets})
	w.bindings = append(w.bindings, changes[*policyapi.PolicyBinding]{put: index.PutBinding, remove: index.DeleteBinding, snapshot: index.replaceBindings})
	w.identities = append(w.identities, index.replaceIdentities)
}

// WatchRulesAndReport also reports this reader's condition once all watches have synced.
func WatchRulesAndReport[R any](w *PolicyWatches, index *Index[R], condition Condition) {
	r := &rules[R]{
		index:     index,
		condition: condition,
		watches:   w,
		queue:     workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]()),
	}
	w.sets = append(w.sets, changes[*policyapi.PolicySet]{put: r.putSet, remove: r.deleteSet})
	w.bindings = append(w.bindings, changes[*policyapi.PolicyBinding]{put: r.putBinding, remove: index.DeleteBinding})
	w.identities = append(w.identities, index.replaceIdentities)
	w.watches.afterSync = append(w.watches.afterSync, r.reportReadiness)
	w.watches.shutdown = append(w.watches.shutdown, r.queue.ShutDown)
}

type rules[R any] struct {
	index     *Index[R]
	condition Condition
	watches   *PolicyWatches
	// queue holds the names of bindings whose condition may be out of date.
	queue workqueue.TypedRateLimitingInterface[string]
}

func (r *rules[R]) putBinding(binding *policyapi.PolicyBinding) {
	r.index.PutBinding(binding)
	r.queue.Add(binding.Name)
}

// putSet and deleteSet re-judge every binding: any of them may name the set.
func (r *rules[R]) putSet(set *policyapi.PolicySet) {
	r.index.PutPolicySet(set)
	r.enqueueBindings()
}

func (r *rules[R]) deleteSet(name string) {
	r.index.DeletePolicySet(name)
	r.enqueueBindings()
}

func (r *rules[R]) enqueueBindings() {
	r.index.mu.RLock()
	defer r.index.mu.RUnlock()
	for name := range r.index.bindings {
		r.queue.Add(name)
	}
}

// waitCurrent waits for both policy streams to have caught up. Readiness reports made while
// replaying a snapshot could otherwise claim that a set the reader has yet to see is missing.
func (w *PolicyWatches) waitCurrent(ctx context.Context) error {
	for {
		changed := w.watches.health.Changed()
		state := w.watches.health.Status()
		_, setsFailing := state.Failing[PolicySets]
		_, bindingsFailing := state.Failing[PolicyBindings]
		if state.Synced && !setsFailing && !bindingsFailing {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
