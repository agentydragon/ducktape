// Package policy reconciles declarative policy records through PolicyService.
package policy

import (
	"context"
	"fmt"
	"time"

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
	name           string
	declarationUID string
	recordUID      string
}

type record[S proto.Message] struct {
	identity       *policypb.PolicyResourceIdentity
	declarationUID string
	legacy         bool
	spec           S
}

type mutation[S proto.Message] struct {
	recordKey
	declarationNamespace string
	adoptLegacy          bool
	spec                 S
}

type operations[M declaration, S proto.Message] struct {
	kind    schema.GroupVersionKind
	desired func(M) (S, error)
	get     func(context.Context, string) (record[S], error)
	put     func(context.Context, mutation[S]) error
	delete  func(context.Context, recordKey) error
}

func (o operations[M, S]) Connect(context.Context, M) (managed.TypedExternalClient[M], error) {
	return &external[M, S]{operations: o}, nil
}

type external[M declaration, S proto.Message] struct {
	operations[M, S]
	// Adoption is authorized only for the record seen during this reconcile's Observe.
	adoptUID string
}

func (e *external[M, S]) Observe(ctx context.Context, cr M) (managed.ExternalObservation, error) {
	e.adoptUID = ""
	name := cr.GetName()
	deleting := meta.WasDeleted(cr)
	if externalName := meta.GetExternalName(cr); !deleting && externalName != "" && externalName != name {
		return managed.ExternalObservation{}, fmt.Errorf("external name %q must match metadata.name %q", externalName, name)
	}
	got, err := e.get(ctx, name)
	recordedUID := cr.PolicyObservation().UID
	if status.Code(err) == codes.NotFound {
		if recordedUID == "" || deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("%s %q (UID %s) no longer exists", e.kind.Kind, name, recordedUID)
	}
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("get %s %q: %w", e.kind.Kind, name, err)
	}
	uid := got.identity.GetUid()
	if uid == "" || got.identity.GetName() != name || !got.spec.ProtoReflect().IsValid() {
		return managed.ExternalObservation{}, fmt.Errorf("PolicyService returned an incomplete %s %q", e.kind.Kind, name)
	}
	owned := got.declarationUID == string(cr.GetUID()) && got.declarationUID != "" && (recordedUID == "" || recordedUID == uid)
	if deleting && !owned {
		return managed.ExternalObservation{}, nil
	}
	if owned {
		cr.PolicyObservation().UID = uid
		if deleting {
			return managed.ExternalObservation{ResourceExists: true}, nil
		}
	}
	adopt := !owned && got.legacy && got.declarationUID == "" && recordedUID == "" && cr.GetNamespace() == got.identity.GetNamespace() &&
		cr.GetAnnotations()[v1alpha1.AdoptLegacyAnnotation] == "true"
	if !owned && !adopt {
		return managed.ExternalObservation{}, fmt.Errorf("%s %q (UID %s) belongs to another owner", e.kind.Kind, name, uid)
	}
	desired, err := e.desired(cr)
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("encode %s %q: %w", e.kind.Kind, name, err)
	}
	upToDate := proto.Equal(got.spec, desired)
	if adopt {
		if !upToDate {
			return managed.ExternalObservation{}, fmt.Errorf("%s %q differs from the imported declaration", e.kind.Kind, name)
		}
		e.adoptUID = uid
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	if upToDate {
		cr.SetConditions(xpv2.Available())
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate}, nil
}

func (e *external[M, S]) Create(ctx context.Context, cr M) (managed.ExternalCreation, error) {
	return managed.ExternalCreation{}, e.write(ctx, cr, "", false)
}

func (e *external[M, S]) Update(ctx context.Context, cr M) (managed.ExternalUpdate, error) {
	uid := cr.PolicyObservation().UID
	adopt := e.adoptUID != ""
	if adopt {
		uid = e.adoptUID
	}
	if uid == "" {
		return managed.ExternalUpdate{}, fmt.Errorf("update %s %q requires an observed record UID", e.kind.Kind, cr.GetName())
	}
	return managed.ExternalUpdate{}, e.write(ctx, cr, uid, adopt)
}

func (e *external[M, S]) write(ctx context.Context, cr M, recordUID string, adopt bool) error {
	key := recordKey{name: cr.GetName(), declarationUID: string(cr.GetUID()), recordUID: recordUID}
	if key.name == "" || key.declarationUID == "" {
		return fmt.Errorf("metadata.name and metadata.uid are required to write a %s", e.kind.Kind)
	}
	spec, err := e.desired(cr)
	if err != nil {
		return fmt.Errorf("encode %s %q: %w", e.kind.Kind, key.name, err)
	}
	if err := e.put(ctx, mutation[S]{recordKey: key, declarationNamespace: cr.GetNamespace(), adoptLegacy: adopt, spec: spec}); err != nil {
		return fmt.Errorf("put %s %q: %w", e.kind.Kind, key.name, err)
	}
	return nil
}

func (e *external[M, S]) Delete(ctx context.Context, cr M) (managed.ExternalDelete, error) {
	key := recordKey{name: cr.GetName(), declarationUID: string(cr.GetUID()), recordUID: cr.PolicyObservation().UID}
	if key.declarationUID == "" || key.recordUID == "" {
		return managed.ExternalDelete{}, fmt.Errorf("delete %s %q requires a declaration UID and observed record UID", e.kind.Kind, key.name)
	}
	if err := e.delete(ctx, key); err != nil && status.Code(err) != codes.NotFound {
		return managed.ExternalDelete{}, fmt.Errorf("delete %s %q: %w", e.kind.Kind, key.name, err)
	}
	return managed.ExternalDelete{}, nil
}

func (*external[M, S]) Disconnect(context.Context) error { return nil }

func newReconciler[M declaration, S proto.Message](mgr ctrl.Manager, ops operations[M, S]) *managed.Reconciler {
	return managed.NewReconciler(
		mgr, resource.ManagedKind(ops.kind),
		managed.WithTypedExternalConnector[M](ops),
		managed.WithPollInterval(time.Minute),
		managed.WithInitializers(managed.NewNameAsExternalName(mgr.GetClient())),
		// The declaration UID fences repeated creates after an ambiguous result.
		managed.WithDeterministicExternalName(true),
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
}
