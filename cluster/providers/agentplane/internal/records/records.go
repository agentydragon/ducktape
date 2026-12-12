// Package records reconciles declarations into the records an Agentplane service keeps through its CRUD API: a
// unique name, a UID the service assigns, creates keyed so a retry meets the record it made, and updates and
// deletes that name the UID.
package records

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
)

type Declaration interface {
	resource.ModernManaged
	RecordObservation() *v1alpha1.RecordObservation
}

// Key names one incarnation of a record.
type Key struct {
	Name string
	UID  string
}

type Record[S proto.Message] struct {
	Key
	Spec            S
	Removing        bool
	TargetBacked    bool
	TargetCondition *resourcepb.Condition
}

// Operations are one kind's calls to the service keeping its records. Get with a create key returns the record that
// keyed create made while it still holds the name; NOT_FOUND means there is none.
type Operations[M Declaration, S proto.Message] struct {
	Kind                    schema.GroupVersionKind
	Desired                 func(ctx context.Context, cr M, previous S) (S, error)
	ResolvePreviousOnUpdate bool
	Get                     func(ctx context.Context, name, createKey string) (Record[S], error)
	Create                  func(ctx context.Context, name, key string, spec S) error
	Update                  func(context.Context, Key, S) error
	Delete                  func(context.Context, Key) error
}

// ToProto converts a forProvider spec to the record's message: proto field JSON names come from the same Kubernetes
// API structs used in spec.forProvider.
func ToProto[S proto.Message](from any, to S) (S, error) {
	data, err := json.Marshal(from)
	if err != nil {
		return to, err
	}
	return to, protojson.Unmarshal(data, to)
}

type external[M Declaration, S proto.Message] struct{ ops Operations[M, S] }

func (e external[M, S]) Connect(context.Context, M) (managed.TypedExternalClient[M], error) {
	return e, nil
}

func createKey(cr Declaration) (string, error) {
	if cr.GetUID() == "" {
		return "", fmt.Errorf("metadata.uid is required")
	}
	return "crossplane-provider-agentplane/" + string(cr.GetUID()), nil
}

func (e external[M, S]) Observe(ctx context.Context, cr M) (managed.ExternalObservation, error) {
	o := e.ops
	name := cr.GetName()
	deleting := meta.WasDeleted(cr)
	if externalName := meta.GetExternalName(cr); !deleting && externalName != "" && externalName != name {
		return managed.ExternalObservation{}, fmt.Errorf("external name %q must match metadata.name %q", externalName, name)
	}
	got, err := o.Get(ctx, name, "")
	recordedUID := cr.RecordObservation().UID
	if status.Code(err) == codes.NotFound {
		if recordedUID == "" || deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("%s %q (UID %s) no longer exists", o.Kind.Kind, name, recordedUID)
	}
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("get %s %q: %w", o.Kind.Kind, name, err)
	}
	uid := got.UID
	if uid == "" || got.Name != name || !got.Spec.ProtoReflect().IsValid() {
		return managed.ExternalObservation{}, fmt.Errorf("the service returned an incomplete %s %q", o.Kind.Kind, name)
	}
	if recordedUID == "" {
		// Crossplane may restart after Create commits but before status records its UID.
		key, err := createKey(cr)
		if err != nil {
			return managed.ExternalObservation{}, err
		}
		created, err := o.Get(ctx, name, key)
		if err != nil && status.Code(err) != codes.NotFound {
			return managed.ExternalObservation{}, fmt.Errorf("resolve the create of %s %q: %w", o.Kind.Kind, name, err)
		}
		recordedUID = created.UID
	}
	if recordedUID != uid {
		if deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("%s %q (UID %s) was created by another caller", o.Kind.Kind, name, uid)
	}
	cr.RecordObservation().UID = uid
	if got.Removing {
		cr.SetConditions(xpv2.Unavailable().WithMessage("Agentplane removal requested; target cleanup pending"))
		return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
	}
	if deleting {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	desired, err := o.Desired(ctx, cr, got.Spec)
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("encode %s %q: %w", o.Kind.Kind, name, err)
	}
	upToDate := proto.Equal(got.Spec, desired)
	if upToDate {
		switch {
		case !got.TargetBacked || got.TargetCondition.GetStatus() == "True":
			cr.SetConditions(xpv2.Available())
		case got.TargetCondition != nil:
			cr.SetConditions(xpv2.Unavailable().WithMessage(got.TargetCondition.GetReason() + ": " + got.TargetCondition.GetMessage()))
		default:
			cr.SetConditions(xpv2.Unavailable().WithMessage("Waiting for Agentplane target reconciliation"))
		}
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate}, nil
}

func (e external[M, S]) Create(ctx context.Context, cr M) (managed.ExternalCreation, error) {
	key, err := createKey(cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	var previous S
	spec, err := e.ops.Desired(ctx, cr, previous)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	return managed.ExternalCreation{}, e.ops.Create(ctx, cr.GetName(), key, spec)
}

func (e external[M, S]) Update(ctx context.Context, cr M) (managed.ExternalUpdate, error) {
	key := Key{cr.GetName(), cr.RecordObservation().UID}
	if key.UID == "" {
		return managed.ExternalUpdate{}, fmt.Errorf("update %s %q requires an observed record UID", e.ops.Kind.Kind, key.Name)
	}
	var previous S
	if e.ops.ResolvePreviousOnUpdate {
		current, err := e.ops.Get(ctx, key.Name, "")
		if err != nil {
			return managed.ExternalUpdate{}, fmt.Errorf("get %s %q before resolving references: %w", e.ops.Kind.Kind, key.Name, err)
		}
		if current.UID != key.UID {
			return managed.ExternalUpdate{}, fmt.Errorf("%s %q changed from UID %q to %q before its update", e.ops.Kind.Kind, key.Name, key.UID, current.UID)
		}
		previous = current.Spec
	}
	spec, err := e.ops.Desired(ctx, cr, previous)
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	return managed.ExternalUpdate{}, e.ops.Update(ctx, key, spec)
}

func (e external[M, S]) Delete(ctx context.Context, cr M) (managed.ExternalDelete, error) {
	key := Key{cr.GetName(), cr.RecordObservation().UID}
	if key.UID == "" {
		return managed.ExternalDelete{}, fmt.Errorf("delete %s %q requires an observed record UID", e.ops.Kind.Kind, key.Name)
	}
	if err := e.ops.Delete(ctx, key); err != nil && status.Code(err) != codes.NotFound {
		return managed.ExternalDelete{}, fmt.Errorf("delete %s %q: %w", e.ops.Kind.Kind, key.Name, err)
	}
	return managed.ExternalDelete{}, nil
}

func (external[M, S]) Disconnect(context.Context) error { return nil }

func NewReconciler[M Declaration, S proto.Message](mgr ctrl.Manager, ops Operations[M, S]) *managed.Reconciler {
	return managed.NewReconciler(
		mgr, resource.ManagedKind(ops.Kind),
		managed.WithTypedExternalConnector[M](external[M, S]{ops}),
		managed.WithPollInterval(time.Minute),
		managed.WithInitializers(managed.NewNameAsExternalName(mgr.GetClient())),
		// Creates use a stable idempotency key for this managed object.
		managed.WithDeterministicExternalName(true),
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
}
