// Package identity reconciles Identity objects into PolicyService's Identity records.
//
// It calls the ordinary GetIdentity, CreateIdentity and DeleteIdentity every writer calls, and holds no
// protection for its records: another caller may delete one, which this provider reports and does not repair.
package identity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	ctrl "sigs.k8s.io/controller-runtime"
)

// PolicyService is the part of PolicyService the provider calls.
type PolicyService interface {
	GetIdentity(ctx context.Context, in *policypb.GetIdentityRequest, opts ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
	CreateIdentity(ctx context.Context, in *policypb.CreateIdentityRequest, opts ...grpc.CallOption) (*policypb.CreateIdentityResponse, error)
	DeleteIdentity(ctx context.Context, in *policypb.DeleteIdentityRequest, opts ...grpc.CallOption) (*policypb.DeleteIdentityResponse, error)
}

type connector struct{ policy PolicyService }

func (c *connector) Connect(context.Context, *v1alpha1.Identity) (managed.TypedExternalClient[*v1alpha1.Identity], error) {
	return &external{policy: c.policy}, nil
}

type external struct{ policy PolicyService }

// idempotencyKey names the one record this object creates: a repeated Create, such as one after a crash before
// Crossplane recorded the result, meets the incarnation the first created, and never makes a second.
func idempotencyKey(cr *v1alpha1.Identity) (string, error) {
	if cr.UID == "" {
		return "", errors.New("metadata.uid is required")
	}
	return "crossplane-provider-agentplane/" + string(cr.UID), nil
}

// get returns the record named name, nil when there is none.
func (e *external) get(ctx context.Context, name string) (*policypb.Identity, error) {
	response, err := e.policy.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: name})
	if status.Code(err) == codes.NotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get Identity %q: %w", name, err)
	}
	return response.GetIdentity(), nil
}

// Observe reads the record by name and recognises it as this object's by `status.atProvider.uid`. A record this
// object did not create is a conflict, reported and never adopted or deleted. The UID is learned by the Observe after
// Create, because Crossplane reverts the status writes of Create.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalObservation, error) {
	name := meta.GetExternalName(cr)
	recorded := cr.Status.AtProvider
	if recorded.Name != "" && recorded.Name != name {
		return managed.ExternalObservation{}, fmt.Errorf("external name %q differs from the Identity %q; it cannot change after creation", name, recorded.Name)
	}
	record, err := e.get(ctx, name)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	deleting := meta.WasDeleted(cr)
	absent := managed.ExternalObservation{ResourceExists: false}
	switch {
	case record == nil && recorded.UID == "":
		return absent, nil
	case record == nil && deleting:
		return absent, nil
	case record == nil:
		return managed.ExternalObservation{}, fmt.Errorf("Identity %q (UID %s) no longer exists: it was deleted by another caller; delete this object and apply it again to create a new Identity", name, recorded.UID)
	case recorded.UID == "" && !meta.GetExternalCreateSucceeded(cr).IsZero():
		// This object's Create succeeded and its UID was not kept: the record is the one it created.
		recorded.UID = record.GetIdentity().GetUid()
	case recorded.UID == "" && meta.ExternalCreateIncomplete(cr) && !deleting:
		// Whether Create created the record is unknown. Create again: the idempotency key returns this object's
		// record, and refuses (ALREADY_EXISTS) one it did not create.
		return absent, nil
	case record.GetIdentity().GetUid() != recorded.UID && deleting:
		// Not this object's record: releasing the object must not delete it.
		return absent, nil
	case record.GetIdentity().GetUid() != recorded.UID:
		return managed.ExternalObservation{}, fmt.Errorf("Identity %q exists and this object did not create it (record UID %s, recorded UID %q); it is not adopted or deleted",
			name, record.GetIdentity().GetUid(), recorded.UID)
	}
	cr.Status.AtProvider = v1alpha1.IdentityObservation{Name: name, UID: recorded.UID}
	upToDate := record.GetSpec().GetDescription() == cr.Spec.ForProvider.Description &&
		proto.Equal(record.GetSpec().GetOidcLogin(), oidcLogin(cr.Spec.ForProvider.OperatorLogin))
	if upToDate {
		cr.Status.SetConditions(xpv2.Available())
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate}, nil
}

func oidcLogin(login *v1alpha1.OperatorLogin) *resourcepb.OidcLogin {
	if login == nil {
		return nil
	}
	return &resourcepb.OidcLogin{Issuer: login.Issuer, Subject: login.Subject}
}

// Create creates the record. Its answer cannot be kept: Crossplane reverts status writes made in Create.
func (e *external) Create(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalCreation, error) {
	name := meta.GetExternalName(cr)
	if name == "" {
		return managed.ExternalCreation{}, errors.New("external name is required")
	}
	key, err := idempotencyKey(cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	if _, err := e.policy.CreateIdentity(ctx, &policypb.CreateIdentityRequest{
		Name: name, Description: cr.Spec.ForProvider.Description, IdempotencyKey: key,
		OidcLogin: oidcLogin(cr.Spec.ForProvider.OperatorLogin),
	}); err != nil {
		return managed.ExternalCreation{}, fmt.Errorf("create Identity %q: %w", name, err)
	}
	return managed.ExternalCreation{}, nil
}

// Update refuses because a changed spec requires a new Identity incarnation.
func (*external) Update(context.Context, *v1alpha1.Identity) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.New("forProvider.description and forProvider.operatorLogin are immutable: restore the recorded spec, or delete this object and apply it again to create a new Identity with a new UID")
}

// Delete deletes exactly the incarnation this object recorded. PolicyService refuses with FAILED_PRECONDITION while
// claims, or bindings and credentials that name the Identity, remain; the error leaves the finalizer on the object
// and Crossplane retries with backoff until they are gone.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalDelete, error) {
	recorded := cr.Status.AtProvider
	record, err := e.get(ctx, recorded.Name)
	if err != nil {
		return managed.ExternalDelete{}, err
	}
	if record == nil || record.GetIdentity().GetUid() != recorded.UID {
		return managed.ExternalDelete{}, nil
	}
	_, err = e.policy.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{
		Namespace: record.GetIdentity().GetNamespace(), Name: recorded.Name, Uid: recorded.UID,
	})
	if status.Code(err) == codes.NotFound {
		return managed.ExternalDelete{}, nil
	}
	if err != nil {
		return managed.ExternalDelete{}, fmt.Errorf("delete Identity %q: %w", recorded.Name, err)
	}
	return managed.ExternalDelete{}, nil
}

func (*external) Disconnect(context.Context) error { return nil }

func newReconciler(mgr ctrl.Manager, policy PolicyService) *managed.Reconciler {
	return managed.NewReconciler(
		mgr, resource.ManagedKind(v1alpha1.IdentityGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.Identity](&connector{policy: policy}),
		managed.WithPollInterval(time.Minute),
		managed.WithInitializers(managed.NewNameAsExternalName(mgr.GetClient())),
		// Creating is idempotent on the idempotency key, so a create whose outcome was lost is safe to repeat.
		managed.WithDeterministicExternalName(true),
		// PolicyService answers each read consistently, so a missing record is not a lagging read.
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
}

// Setup registers the Identity controller.
func Setup(mgr ctrl.Manager, policy PolicyService) error {
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-identity").For(&v1alpha1.Identity{}).Complete(newReconciler(mgr, policy))
}
