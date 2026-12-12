package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (s *Service) WatchPolicyBindings(request *policypb.WatchPolicyBindingsRequest, stream grpc.ServerStreamingServer[policypb.WatchPolicyBindingsResponse]) error {
	if err := s.requireReader(stream.Context()); err != nil {
		return err
	}
	if request.GetEveryBinding() {
		admitted, err := auth.Admitted(stream.Context())
		if err != nil {
			return err
		}
		caller, ok := admitted.(auth.ServiceAdmission)
		if !ok || !allBindingReaders.Has(caller.Caller.SPIFFEID) {
			return status.Error(codes.PermissionDenied, "service cannot watch all bindings")
		}
	}
	selected, err := selectBindings(request)
	if err != nil {
		return err
	}
	var decorate func([]identitystore.PolicyRecord) (func(*policypb.PolicyBinding), error)
	if request.GetIncludeEgressDiagnostics() {
		decorate = egressDiagnostics
	}
	return servePolicyWatch(stream, s.policies, identitystore.Binding, decorate,
		func(record identitystore.PolicyRecord, binding *policyapi.PolicyBinding) bool {
			return selected(record, binding.Spec.Subject)
		}, bindingMessageWithRecord, "invalid policy binding",
		watchFrames[*policypb.PolicyBinding, policypb.WatchPolicyBindingsResponse]{
			snapshot: func(items []*policypb.PolicyBinding) *policypb.WatchPolicyBindingsResponse {
				return &policypb.WatchPolicyBindingsResponse{Frame: &policypb.WatchPolicyBindingsResponse_Snapshot{Snapshot: &policypb.PolicyBindingChunk{Bindings: items}}}
			},
			complete: func() *policypb.WatchPolicyBindingsResponse {
				return &policypb.WatchPolicyBindingsResponse{Frame: &policypb.WatchPolicyBindingsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}}
			},
			upsert: func(item *policypb.PolicyBinding) *policypb.WatchPolicyBindingsResponse {
				return &policypb.WatchPolicyBindingsResponse{Frame: &policypb.WatchPolicyBindingsResponse_Upsert{Upsert: item}}
			},
			removed: func(id *policypb.PolicyResourceIdentity) *policypb.WatchPolicyBindingsResponse {
				return &policypb.WatchPolicyBindingsResponse{Frame: &policypb.WatchPolicyBindingsResponse_Removed{Removed: id}}
			},
		})
}

// selectBindings requires an explicit subject: a service caller has no account identity.
func selectBindings(request *policypb.WatchPolicyBindingsRequest) (func(identitystore.PolicyRecord, policyapi.Subject) bool, error) {
	switch selector := request.GetSelector().(type) {
	case *policypb.WatchPolicyBindingsRequest_IdentityUid:
		identityUID, err := uuid.Parse(selector.IdentityUid)
		if err != nil || identityUID == uuid.Nil || identityUID.String() != selector.IdentityUid {
			return nil, status.Error(codes.InvalidArgument, "identity_uid must be a nonzero UUID")
		}
		return func(record identitystore.PolicyRecord, bound policyapi.Subject) bool {
			return bound.Identity != nil && record.IdentityUID.Valid && record.IdentityUID.UUID == identityUID
		}, nil
	case *policypb.WatchPolicyBindingsRequest_EveryBinding:
		if !selector.EveryBinding {
			return nil, status.Error(codes.InvalidArgument, "every_binding must be true when set")
		}
		return func(_ identitystore.PolicyRecord, _ policyapi.Subject) bool { return true }, nil
	case *policypb.WatchPolicyBindingsRequest_EveryIdentity:
		if !selector.EveryIdentity {
			return nil, status.Error(codes.InvalidArgument, "every_identity must be true when set")
		}
		return func(_ identitystore.PolicyRecord, bound policyapi.Subject) bool { return bound.Identity != nil }, nil
	case *policypb.WatchPolicyBindingsRequest_Subject, nil:
		subject := request.GetSubject()
		if subject.GetNamespace() == "" || subject.GetName() == "" {
			return nil, status.Error(codes.InvalidArgument, "subject namespace and name are required")
		}
		return func(_ identitystore.PolicyRecord, bound policyapi.Subject) bool {
			return bound.Identity == nil && bound.Namespace == subject.GetNamespace() && bound.Name == subject.GetName()
		}, nil
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown binding selector")
	}
}

func (s *Service) WatchIdentities(_ *policypb.WatchIdentitiesRequest, stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	if err := s.requireReader(stream.Context()); err != nil {
		return err
	}
	return s.identities.watch(stream)
}

func (s *Service) WatchPolicySets(_ *policypb.WatchPolicySetsRequest, stream grpc.ServerStreamingServer[policypb.WatchPolicySetsResponse]) error {
	if err := s.requireReader(stream.Context()); err != nil {
		return err
	}
	return servePolicyWatch(stream, s.policies, identitystore.Set, nil,
		func(_ identitystore.PolicyRecord, _ *policyapi.PolicySet) bool { return true },
		func(_ identitystore.PolicyRecord, set *policyapi.PolicySet) (*policypb.PolicySet, error) {
			return policySetMessage(set)
		}, "invalid policy set",
		watchFrames[*policypb.PolicySet, policypb.WatchPolicySetsResponse]{
			snapshot: func(items []*policypb.PolicySet) *policypb.WatchPolicySetsResponse {
				return &policypb.WatchPolicySetsResponse{Frame: &policypb.WatchPolicySetsResponse_Snapshot{Snapshot: &policypb.PolicySetChunk{PolicySets: items}}}
			},
			complete: func() *policypb.WatchPolicySetsResponse {
				return &policypb.WatchPolicySetsResponse{Frame: &policypb.WatchPolicySetsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}}
			},
			upsert: func(item *policypb.PolicySet) *policypb.WatchPolicySetsResponse {
				return &policypb.WatchPolicySetsResponse{Frame: &policypb.WatchPolicySetsResponse_Upsert{Upsert: item}}
			},
			removed: func(id *policypb.PolicyResourceIdentity) *policypb.WatchPolicySetsResponse {
				return &policypb.WatchPolicySetsResponse{Frame: &policypb.WatchPolicySetsResponse_Removed{Removed: id}}
			},
		})
}

// watchFrames builds one Watch RPC's response frames.
type watchFrames[T, F any] struct {
	snapshot func([]T) *F
	complete func() *F
	upsert   func(T) *F
	removed  func(*policypb.PolicyResourceIdentity) *F
}

// policyResource is a policy object's wire message.
type policyResource interface {
	proto.Message
	GetIdentity() *policypb.PolicyResourceIdentity
}

// serveWatch streams the policy namespace's objects of one kind that keep admits, from informer's store: a snapshot,
// then upserts and removals as they change. invalid names the Internal error for an object that does not convert.
func servePolicyWatch[T any, O interface {
	*T
	policyObject
	client.Object
}, W policyResource, F any](
	stream grpc.ServerStreamingServer[F], store *identitystore.Store, kind identitystore.PolicyKind,
	decorate func([]identitystore.PolicyRecord) (func(W), error),
	keep func(identitystore.PolicyRecord, O) bool, convert func(identitystore.PolicyRecord, O) (W, error),
	invalid string, frames watchFrames[W, F],
) error {
	ctx := stream.Context()
	wake, closeWatch, err := store.SubscribePolicies()
	if err != nil {
		return unavailable(ctx, err)
	}
	defer closeWatch()
	var revision int64 = -1
	var cached map[string]W
	read := func() (map[string]W, error) {
		if err := store.Ready(ctx); err != nil {
			return nil, unavailable(ctx, err)
		}
		current, err := store.PolicyRevision(ctx)
		if err != nil {
			return nil, unavailable(ctx, err)
		}
		if current == revision {
			return cached, nil
		}
		var records []identitystore.PolicyRecord
		var annotate func(W)
		if decorate == nil {
			records, err = store.Policies(ctx, kind)
		} else {
			// Resolve the binding and its referenced sets from the same PostgreSQL snapshot.
			var sets []identitystore.PolicyRecord
			current, records, sets, err = store.BindingCatalog(ctx)
			if err == nil {
				annotate, err = decorate(sets)
			}
		}
		if err != nil {
			return nil, unavailable(ctx, err)
		}
		out := make(map[string]W, len(records))
		for _, record := range records {
			object := O(new(T))
			if err := record.Decode(object); err != nil {
				return nil, unavailable(ctx, err)
			}
			if keep(record, object) {
				message, err := convert(record, object)
				if err != nil {
					return nil, status.Error(codes.Internal, invalid)
				}
				if annotate != nil {
					annotate(message)
				}
				out[object.GetName()] = message
			}
		}
		revision, cached = current, out
		return out, nil
	}
	return follow(ctx, wake, read, func(frame *F) error { return send(ctx, stream, frame) }, frames, true)
}

// ListPolicySetNames returns one sorted snapshot of the PolicySets visible to the caller.
func (s *Service) ListPolicySetNames(ctx context.Context, _ *policypb.ListPolicySetNamesRequest) (*policypb.ListPolicySetNamesResponse, error) {
	if err := s.requireReader(ctx); err != nil {
		return nil, err
	}
	list, err := s.listSets(ctx)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	response := &policypb.ListPolicySetNamesResponse{}
	for _, set := range list {
		response.Names = append(response.Names, set.Name)
		if strings.HasSuffix(set.Name, ".launcher") || slices.ContainsFunc(set.OwnerReferences, func(owner metav1.OwnerReference) bool {
			return owner.Kind == reference.SandboxKind
		}) {
			response.LauncherNames = append(response.LauncherNames, set.Name)
		}
	}
	slices.Sort(response.Names)
	slices.Sort(response.LauncherNames)
	return response, nil
}

func bindingMessage(obj *policyapi.PolicyBinding) (*policypb.PolicyBinding, error) {
	spec := &resourcepb.PolicyBindingSpec{}
	state := &resourcepb.Status{}
	if err := convert(obj.Spec, spec); err != nil {
		return nil, err
	}
	if err := convert(obj.Status, state); err != nil {
		return nil, err
	}
	result := &policypb.PolicyBinding{Identity: identity(obj.ObjectMeta), Generation: obj.Generation, Labels: obj.Labels, Spec: spec, Status: state, ResourceVersion: obj.ResourceVersion}
	for _, owner := range obj.OwnerReferences {
		result.OwnerReferences = append(result.OwnerReferences, &kubernetespb.OwnerReference{ApiVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, Uid: string(owner.UID), Controller: owner.Controller != nil && *owner.Controller})
	}
	return result, nil
}

func bindingMessageWithRecord(record identitystore.PolicyRecord, obj *policyapi.PolicyBinding) (*policypb.PolicyBinding, error) {
	identityUID := ""
	if record.IdentityUID.Valid && obj.Spec.Subject.Identity != nil {
		identityUID = record.IdentityUID.UUID.String()
	}
	return bindingMessageWithIdentityUID(obj, identityUID)
}

func bindingMessageWithIdentityUID(obj *policyapi.PolicyBinding, identityUID string) (*policypb.PolicyBinding, error) {
	message, err := bindingMessage(obj)
	if err != nil {
		return nil, err
	}
	if obj.Spec.Subject.Identity == nil {
		identityUID = ""
	}
	message.SubjectIdentityUid = identityUID
	return message, nil
}

func policySetMessage(obj *policyapi.PolicySet) (*policypb.PolicySet, error) {
	spec := &resourcepb.PolicySetSpec{}
	if err := convert(obj.Spec, spec); err != nil {
		return nil, err
	}
	return &policypb.PolicySet{Identity: identity(obj.ObjectMeta), Generation: obj.Generation, Spec: spec, ResourceVersion: obj.ResourceVersion}, nil
}

func identity(obj metav1.ObjectMeta) *policypb.PolicyResourceIdentity {
	return &policypb.PolicyResourceIdentity{Namespace: obj.Namespace, Name: obj.Name, Uid: string(obj.UID)}
}

func convert(value any, message proto.Message) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return protojson.Unmarshal(data, message)
}

func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	slog.WarnContext(ctx, "PolicyService watch unavailable", "error", err)
	return status.Error(codes.Unavailable, "policy watch unavailable; reconnect for a snapshot")
}

func send[T any](ctx context.Context, stream grpc.ServerStreamingServer[T], frame *T) error {
	if err := auth.RevalidateStream(ctx); err != nil {
		return err
	}
	if err := streaming.SendWithin(ctx, writeTimeout, stream.Send, frame); err != nil {
		if errors.Is(err, streaming.ErrSendTimeout) {
			return status.Error(codes.DeadlineExceeded, "policy watch write deadline exceeded")
		}
		return err
	}
	return nil
}

func follow[T policyResource, F any](ctx context.Context, wake <-chan struct{}, read func() (map[string]T, error), emit func(*F) error, frames watchFrames[T, F], verifyOnTick bool) error {
	current, err := read()
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(current))
	for key := range current {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for len(keys) > 0 {
		n := min(len(keys), snapshotChunk)
		items := make([]T, 0, n)
		for _, key := range keys[:n] {
			items = append(items, current[key])
		}
		if err := emit(frames.snapshot(items)); err != nil {
			return err
		}
		keys = keys[n:]
	}
	if err := emit(frames.complete()); err != nil {
		return err
	}
	ticker := time.NewTicker(recheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-ticker.C:
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			if !verifyOnTick {
				continue
			}
		case <-wake:
		}
		next, err := read()
		if err != nil {
			return err
		}
		removed := make([]string, 0)
		// A name present in both passes with a new UID gets only the new incarnation's upsert, which a client
		// applies by name; a removed frame first would show readers the name absent.
		for key := range current {
			if _, ok := next[key]; !ok {
				removed = append(removed, key)
			}
		}
		slices.Sort(removed)
		for _, key := range removed {
			if err := emit(frames.removed(current[key].GetIdentity())); err != nil {
				return err
			}
		}
		keys = keys[:0]
		for key := range next {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			item := next[key]
			if old, ok := current[key]; !ok || !proto.Equal(old, item) {
				if err := emit(frames.upsert(item)); err != nil {
					return err
				}
			}
		}
		current = next
	}
}
