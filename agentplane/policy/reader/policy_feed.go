package reader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"github.com/sethvargo/go-retry"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type resource[T any] struct {
	identity *policypb.PolicyResourceIdentity
	value    T
}

type frame[T any] struct {
	snapshot []*resource[T]
	complete bool
	upsert   *resource[T]
	removed  *policypb.PolicyResourceIdentity
}

func addPolicyFeed[T any](w *Watches, kind watchhealth.Kind, namespace string, watch func(context.Context) (func() (frame[T], error), error), handlers *[]changes[T]) {
	var synced atomic.Bool
	w.synced = append(w.synced, synced.Load)
	w.feeds = append(w.feeds, func(ctx context.Context) {
		newBackoff := func() retry.Backoff {
			return retry.WithFullJitter(retry.WithCappedDuration(5*time.Second, retry.NewExponential(100*time.Millisecond)))
		}
		backoff := newBackoff()
		current := map[string]string{}
		for ctx.Err() == nil {
			streamCtx, stop := context.WithCancel(ctx)
			next, err := watch(streamCtx)
			if err == nil {
				err = followFeed(next, namespace, current, *handlers, func() {
					w.health.RecordSuccess(kind)
					synced.Store(true)
					backoff = newBackoff()
				})
			}
			stop()
			if ctx.Err() != nil {
				return
			}
			w.health.RecordFailure(kind, err)
			slog.WarnContext(ctx, "PolicyService watch ended", "kind", kind, "error", err)
			delay, _ := backoff.Next()
			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
		}
	})
}

func followFeed[T any](next func() (frame[T], error), namespace string, current map[string]string, handlers []changes[T], completed func()) error {
	pending := map[string]*resource[T]{}
	apply := func(record *resource[T]) {
		current[record.identity.GetName()] = record.identity.GetUid()
		for _, handler := range handlers {
			handler.put(record.value)
		}
	}
	remove := func(name string) {
		delete(current, name)
		for _, handler := range handlers {
			handler.remove(name)
		}
	}
	validate := func(identity *policypb.PolicyResourceIdentity) error {
		if identity.GetNamespace() != namespace || identity.GetName() == "" || identity.GetUid() == "" {
			return fmt.Errorf("invalid resource identity in PolicyService watch: %v", identity)
		}
		return nil
	}
	for {
		f, err := next()
		if err != nil {
			return err
		}
		switch {
		case f.complete && pending != nil:
			var removed []string
			for name := range current {
				if _, found := pending[name]; !found {
					delete(current, name)
					removed = append(removed, name)
				}
			}
			upserts := make([]T, 0, len(pending))
			for _, record := range pending {
				current[record.identity.GetName()] = record.identity.GetUid()
				upserts = append(upserts, record.value)
			}
			for _, handler := range handlers {
				if handler.snapshot != nil {
					handler.snapshot(upserts, removed)
					continue
				}
				for _, name := range removed {
					handler.remove(name)
				}
				for _, record := range upserts {
					handler.put(record)
				}
			}
			pending = nil
			completed()
		case f.snapshot != nil && pending != nil:
			for _, record := range f.snapshot {
				if err := validate(record.identity); err != nil {
					return err
				}
				pending[record.identity.GetName()] = record
			}
		case f.upsert != nil && pending == nil:
			if err := validate(f.upsert.identity); err != nil {
				return err
			}
			apply(f.upsert)
		case f.removed != nil && pending == nil:
			if err := validate(f.removed); err != nil {
				return err
			}
			if current[f.removed.GetName()] == f.removed.GetUid() {
				remove(f.removed.GetName())
			}
		default:
			return errors.New("unexpected PolicyService watch frame")
		}
	}
}

// WatchEgressCredentials attaches the proxy's definition index to a PolicyService
// stream. The complete snapshot is installed before the watch is considered healthy.
func WatchEgressCredentials(w *Watches, service policypb.PolicyServiceClient, namespace string, kind watchhealth.Kind, put func(*policypb.EgressCredential), remove func(string)) {
	wrap := func(record *policypb.EgressCredential) (*resource[*policypb.EgressCredential], error) {
		return &resource[*policypb.EgressCredential]{identity: record.GetIdentity(), value: record}, nil
	}
	handlers := []changes[*policypb.EgressCredential]{{put: put, remove: remove}}
	addPolicyFeed(w, kind, namespace, func(ctx context.Context) (func() (frame[*policypb.EgressCredential], error), error) {
		stream, err := service.WatchEgressCredentials(ctx, &policypb.WatchEgressCredentialsRequest{})
		if err != nil {
			return nil, err
		}
		return func() (f frame[*policypb.EgressCredential], err error) {
			response, err := stream.Recv()
			if err != nil {
				return f, err
			}
			switch item := response.GetFrame().(type) {
			case *policypb.WatchEgressCredentialsResponse_Snapshot:
				f.snapshot, err = convertSnapshot(item.Snapshot.GetCredentials(), wrap)
			case *policypb.WatchEgressCredentialsResponse_SnapshotComplete:
				f.complete = true
			case *policypb.WatchEgressCredentialsResponse_Upsert:
				f.upsert, err = wrap(item.Upsert)
			case *policypb.WatchEgressCredentialsResponse_Removed:
				f.removed = item.Removed
			}
			return f, err
		}, nil
	}, &handlers)
}

func (w *PolicyWatches) watchSets(ctx context.Context) (func() (frame[*policyapi.PolicySet], error), error) {
	stream, err := w.policy.WatchPolicySets(ctx, &policypb.WatchPolicySetsRequest{})
	if err != nil {
		return nil, err
	}
	return func() (f frame[*policyapi.PolicySet], err error) {
		response, err := stream.Recv()
		if err != nil {
			return f, err
		}
		switch item := response.GetFrame().(type) {
		case *policypb.WatchPolicySetsResponse_Snapshot:
			f.snapshot, err = convertSnapshot(item.Snapshot.GetPolicySets(), policySet)
		case *policypb.WatchPolicySetsResponse_SnapshotComplete:
			f.complete = true
		case *policypb.WatchPolicySetsResponse_Upsert:
			f.upsert, err = policySet(item.Upsert)
		case *policypb.WatchPolicySetsResponse_Removed:
			f.removed = item.Removed
		}
		return f, err
	}, nil
}

func (w *PolicyWatches) watchBindings(ctx context.Context) (func() (frame[*policyapi.PolicyBinding], error), error) {
	request := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_EveryBinding{EveryBinding: true}}
	stream, err := w.policy.WatchPolicyBindings(ctx, request)
	if err != nil {
		return nil, err
	}
	return func() (f frame[*policyapi.PolicyBinding], err error) {
		response, err := stream.Recv()
		if err != nil {
			return f, err
		}
		switch item := response.GetFrame().(type) {
		case *policypb.WatchPolicyBindingsResponse_Snapshot:
			f.snapshot, err = convertSnapshot(item.Snapshot.GetBindings(), policyBinding)
		case *policypb.WatchPolicyBindingsResponse_SnapshotComplete:
			f.complete = true
		case *policypb.WatchPolicyBindingsResponse_Upsert:
			f.upsert, err = policyBinding(item.Upsert)
		case *policypb.WatchPolicyBindingsResponse_Removed:
			f.removed = item.Removed
		}
		return f, err
	}, nil
}

func convertSnapshot[P, T any](items []P, convert func(P) (*resource[T], error)) ([]*resource[T], error) {
	snapshot := make([]*resource[T], 0, len(items))
	for _, item := range items {
		record, err := convert(item)
		if err != nil {
			return nil, err
		}
		snapshot = append(snapshot, record)
	}
	return snapshot, nil
}

func policySet(record *policypb.PolicySet) (*resource[*policyapi.PolicySet], error) {
	set := &policyapi.PolicySet{ObjectMeta: objectMeta(record.GetIdentity(), record.GetGeneration(), record.GetResourceVersion())}
	if err := unmarshal(record.GetSpec(), &set.Spec); err != nil {
		return nil, err
	}
	return &resource[*policyapi.PolicySet]{identity: record.GetIdentity(), value: set}, nil
}

func policyBinding(record *policypb.PolicyBinding) (*resource[*policyapi.PolicyBinding], error) {
	binding := &policyapi.PolicyBinding{ObjectMeta: objectMeta(record.GetIdentity(), record.GetGeneration(), record.GetResourceVersion())}
	binding.Labels = record.GetLabels()
	for _, ref := range record.GetOwnerReferences() {
		binding.OwnerReferences = append(binding.OwnerReferences, metav1.OwnerReference{
			APIVersion: ref.GetApiVersion(), Kind: ref.GetKind(), Name: ref.GetName(), UID: types.UID(ref.GetUid()),
		})
	}
	if err := unmarshal(record.GetSpec(), &binding.Spec); err != nil {
		return nil, err
	}
	for _, reported := range record.GetStatus().GetConditions() {
		condition := metav1.Condition{
			Type: reported.GetType(), Status: metav1.ConditionStatus(reported.GetStatus()),
			Reason: reported.GetReason(), Message: reported.GetMessage(), ObservedGeneration: reported.GetObservedGeneration(),
		}
		if transition := reported.GetLastTransitionTime(); transition != nil {
			condition.LastTransitionTime = metav1.NewTime(transition.AsTime())
		}
		binding.Status.Conditions = append(binding.Status.Conditions, condition)
	}
	for _, role := range record.GetStatus().GetMissingRoles() {
		binding.Status.MissingRoles = append(binding.Status.MissingRoles, policyapi.MissingRole{
			Namespace: role.GetNamespace(), Kind: role.GetKind(), Name: role.GetName(),
		})
	}
	return &resource[*policyapi.PolicyBinding]{identity: record.GetIdentity(), value: binding}, nil
}

func objectMeta(identity *policypb.PolicyResourceIdentity, generation int64, resourceVersion string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Namespace: identity.GetNamespace(), Name: identity.GetName(), UID: types.UID(identity.GetUid()),
		Generation: generation, ResourceVersion: resourceVersion,
	}
}

func unmarshal(message proto.Message, target any) error {
	data, err := protojson.Marshal(message)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}
