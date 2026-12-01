// Package policy reconciles declarative policy records through PolicyService.
package policy

import (
	"context"
	"fmt"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
)

type declaration interface {
	resource.ModernManaged
	PolicyObservation() *v1alpha1.PolicyObservation
}

type recordKey struct {
	name      string
	recordUID string
}

type record[S proto.Message] struct {
	identity        *policypb.PolicyResourceIdentity
	spec            S
	removing        bool
	targetBacked    bool
	targetCondition *resourcepb.Condition
}

type operations[M declaration, S proto.Message] struct {
	kind    schema.GroupVersionKind
	desired func(M) (S, error)
	get     func(ctx context.Context, name, createKey string) (record[S], error)
	create  func(ctx context.Context, name, key string, spec S) error
	update  func(context.Context, recordKey, S) error
	delete  func(context.Context, recordKey) error
}

func (o operations[M, S]) Connect(context.Context, M) (managed.TypedExternalClient[M], error) {
	return o, nil
}

func createKey(cr declaration) (string, error) {
	if cr.GetUID() == "" {
		return "", fmt.Errorf("metadata.uid is required")
	}
	return "crossplane-provider-agentplane/" + string(cr.GetUID()), nil
}

func (o operations[M, S]) Observe(ctx context.Context, cr M) (managed.ExternalObservation, error) {
	name := cr.GetName()
	deleting := meta.WasDeleted(cr)
	if externalName := meta.GetExternalName(cr); !deleting && externalName != "" && externalName != name {
		return managed.ExternalObservation{}, fmt.Errorf("external name %q must match metadata.name %q", externalName, name)
	}
	got, err := o.get(ctx, name, "")
	recordedUID := cr.PolicyObservation().UID
	if status.Code(err) == codes.NotFound {
		if recordedUID == "" || deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("%s %q (UID %s) no longer exists", o.kind.Kind, name, recordedUID)
	}
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("get %s %q: %w", o.kind.Kind, name, err)
	}
	uid := got.identity.GetUid()
	if uid == "" || got.identity.GetName() != name || !got.spec.ProtoReflect().IsValid() {
		return managed.ExternalObservation{}, fmt.Errorf("PolicyService returned an incomplete %s %q", o.kind.Kind, name)
	}
	if recordedUID == "" {
		// Crossplane may restart after Create commits but before status records its UID.
		key, err := createKey(cr)
		if err != nil {
			return managed.ExternalObservation{}, err
		}
		created, err := o.get(ctx, name, key)
		if err != nil && status.Code(err) != codes.NotFound {
			return managed.ExternalObservation{}, fmt.Errorf("resolve the create of %s %q: %w", o.kind.Kind, name, err)
		}
		recordedUID = created.identity.GetUid()
	}
	if recordedUID != uid {
		if deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("%s %q (UID %s) was created by another caller", o.kind.Kind, name, uid)
	}
	cr.PolicyObservation().UID = uid
	if got.removing {
		cr.SetConditions(xpv2.Unavailable().WithMessage("Agentplane removal requested; target cleanup pending"))
		return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
	}
	if deleting {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	desired, err := o.desired(cr)
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("encode %s %q: %w", o.kind.Kind, name, err)
	}
	upToDate := proto.Equal(got.spec, desired)
	if upToDate {
		switch {
		case !got.targetBacked || got.targetCondition.GetStatus() == "True":
			cr.SetConditions(xpv2.Available())
		case got.targetCondition != nil:
			cr.SetConditions(xpv2.Unavailable().WithMessage(got.targetCondition.GetReason() + ": " + got.targetCondition.GetMessage()))
		default:
			cr.SetConditions(xpv2.Unavailable().WithMessage("Waiting for Agentplane target reconciliation"))
		}
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate}, nil
}

func (o operations[M, S]) Create(ctx context.Context, cr M) (managed.ExternalCreation, error) {
	key, err := createKey(cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	spec, err := o.desired(cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	return managed.ExternalCreation{}, o.create(ctx, cr.GetName(), key, spec)
}

func (o operations[M, S]) Update(ctx context.Context, cr M) (managed.ExternalUpdate, error) {
	key := recordKey{cr.GetName(), cr.PolicyObservation().UID}
	if key.recordUID == "" {
		return managed.ExternalUpdate{}, fmt.Errorf("update %s %q requires an observed record UID", o.kind.Kind, key.name)
	}
	spec, err := o.desired(cr)
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	return managed.ExternalUpdate{}, o.update(ctx, key, spec)
}

func (o operations[M, S]) Delete(ctx context.Context, cr M) (managed.ExternalDelete, error) {
	key := recordKey{cr.GetName(), cr.PolicyObservation().UID}
	if key.recordUID == "" {
		return managed.ExternalDelete{}, fmt.Errorf("delete %s %q requires an observed record UID", o.kind.Kind, key.name)
	}
	if err := o.delete(ctx, key); err != nil && status.Code(err) != codes.NotFound {
		return managed.ExternalDelete{}, fmt.Errorf("delete %s %q: %w", o.kind.Kind, key.name, err)
	}
	return managed.ExternalDelete{}, nil
}

func (operations[M, S]) Disconnect(context.Context) error { return nil }

func newReconciler[M declaration, S proto.Message](mgr ctrl.Manager, ops operations[M, S]) *managed.Reconciler {
	return managed.NewReconciler(
		mgr, resource.ManagedKind(ops.kind),
		managed.WithTypedExternalConnector[M](ops),
		managed.WithPollInterval(time.Minute),
		managed.WithInitializers(managed.NewNameAsExternalName(mgr.GetClient())),
		// Creates use a stable idempotency key for this managed object.
		managed.WithDeterministicExternalName(true),
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
}
