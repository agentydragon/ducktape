package reader

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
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
		current := map[string]string{}
		follow := func(streamCtx context.Context) (bool, error) {
			next, err := watch(streamCtx)
			if err != nil {
				return false, err
			}
			complete := false
			err = followFeed(next, namespace, current, *handlers, func() {
				w.health.RecordSuccess(kind)
				synced.Store(true)
				complete = true
			})
			return complete, err
		}
		streaming.FollowSnapshots(ctx, follow, func(err error) {
			w.health.RecordFailure(kind, err)
			slog.WarnContext(ctx, "PolicyService watch ended", "kind", kind, "error", err)
		})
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
		// The stream opens with every record, then caught_up; a later caught_up is a checkpoint.
		switch {
		case f.complete && pending == nil:
		case f.complete:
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
		case f.upsert != nil:
			if err := validate(f.upsert.identity); err != nil {
				return err
			}
			if pending != nil {
				pending[f.upsert.identity.GetName()] = f.upsert
				continue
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
				f.snapshot = wrapAll(item.Snapshot.GetCredentials())
			case *policypb.WatchEgressCredentialsResponse_CaughtUp:
				f.complete = true
			case *policypb.WatchEgressCredentialsResponse_Upsert:
				f.upsert = wrap(item.Upsert)
			case *policypb.WatchEgressCredentialsResponse_Removed:
				f.removed = item.Removed
			}
			return f, err
		}, nil
	}, &handlers)
}

func (w *PolicyWatches) watchSets(ctx context.Context) (func() (frame[*policypb.PolicySet], error), error) {
	stream, err := w.policy.WatchPolicySets(ctx, &policypb.WatchPolicySetsRequest{})
	if err != nil {
		return nil, err
	}
	return func() (f frame[*policypb.PolicySet], err error) {
		response, err := stream.Recv()
		if err != nil {
			return f, err
		}
		switch item := response.GetFrame().(type) {
		case *policypb.WatchPolicySetsResponse_Snapshot:
			f.snapshot = wrapAll(item.Snapshot.GetPolicySets())
		case *policypb.WatchPolicySetsResponse_CaughtUp:
			f.complete = true
		case *policypb.WatchPolicySetsResponse_Upsert:
			f.upsert = wrap(item.Upsert)
		case *policypb.WatchPolicySetsResponse_Removed:
			f.removed = item.Removed
		}
		return f, nil
	}, nil
}

func (w *PolicyWatches) watchBindings(ctx context.Context) (func() (frame[*policypb.PolicyBinding], error), error) {
	request := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_EveryBinding{EveryBinding: true}}
	stream, err := w.policy.WatchPolicyBindings(ctx, request)
	if err != nil {
		return nil, err
	}
	return func() (f frame[*policypb.PolicyBinding], err error) {
		response, err := stream.Recv()
		if err != nil {
			return f, err
		}
		switch item := response.GetFrame().(type) {
		case *policypb.WatchPolicyBindingsResponse_Snapshot:
			f.snapshot = wrapAll(item.Snapshot.GetBindings())
		case *policypb.WatchPolicyBindingsResponse_CaughtUp:
			f.complete = true
		case *policypb.WatchPolicyBindingsResponse_Upsert:
			f.upsert = wrap(item.Upsert)
		case *policypb.WatchPolicyBindingsResponse_Removed:
			f.removed = item.Removed
		}
		return f, nil
	}, nil
}

// record is a PolicyService record that names itself.
type record interface {
	GetIdentity() *policypb.PolicyResourceIdentity
}

func wrap[T record](item T) *resource[T] {
	return &resource[T]{identity: item.GetIdentity(), value: item}
}

func wrapAll[T record](items []T) []*resource[T] {
	snapshot := make([]*resource[T], len(items))
	for i, item := range items {
		snapshot[i] = wrap(item)
	}
	return snapshot
}
