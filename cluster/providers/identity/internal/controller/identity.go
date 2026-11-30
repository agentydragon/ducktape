// Package controller reconciles Identity declarations into PolicyService.
package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/identity/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc"
	ctrl "sigs.k8s.io/controller-runtime"
)

// PolicyService is the part of PolicyService the provider is admitted to call. It has no read, so
// the provider learns a record's state only from the answers to these.
type PolicyService interface {
	DeclareIdentity(ctx context.Context, in *policypb.DeclareIdentityRequest, opts ...grpc.CallOption) (*policypb.DeclareIdentityResponse, error)
	WithdrawDeclaredIdentity(ctx context.Context, in *policypb.WithdrawDeclaredIdentityRequest, opts ...grpc.CallOption) (*policypb.WithdrawDeclaredIdentityResponse, error)
}

type connector struct{ policy PolicyService }

func (c *connector) Connect(context.Context, *v1alpha1.Identity) (managed.TypedExternalClient[*v1alpha1.Identity], error) {
	return &external{policy: c.policy}, nil
}

type external struct{ policy PolicyService }

// declarationKey is the declaring object's key. It names the object, not its UID, so deleting and
// re-applying the same manifest adopts the record the earlier object declared and keeps its UID.
func declarationKey(cr *v1alpha1.Identity) string {
	return cr.Namespace + "/" + cr.Name
}

func (e *external) declare(ctx context.Context, cr *v1alpha1.Identity, name, description string) (string, error) {
	response, err := e.policy.DeclareIdentity(ctx, &policypb.DeclareIdentityRequest{
		Name:        name,
		Description: description,
		Declaration: declarationKey(cr),
	})
	if err != nil {
		return "", fmt.Errorf("declare Identity %q: %w", name, err)
	}
	uid := response.GetIdentity().GetIdentity().GetUid()
	if uid == "" {
		return "", fmt.Errorf("declare Identity %q: PolicyService returned no UID", name)
	}
	return uid, nil
}

// declared reports whether Create has succeeded for this object, which is the only fact Create can
// persist: Crossplane keeps its annotations but reverts its status writes.
func declared(cr *v1alpha1.Identity) bool {
	return !meta.GetExternalCreateSucceeded(cr).IsZero()
}

// Observe learns the record's UID with DeclareIdentity, which is idempotent on (name, declaration)
// and the only call that returns it: it answers the same UID while the record stands, and recreates
// the record, under a new UID reported here, if it was lost. It probes with the last description it
// recorded, so a description change is left to Update. A deleted object is not probed once its UID
// is known; PolicyService has no read for the provider.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalObservation, error) {
	recorded := cr.Status.AtProvider
	if recorded.Withdrawn || !declared(cr) {
		return managed.ExternalObservation{ResourceExists: false}, nil
	}
	name := meta.GetExternalName(cr)
	if recorded.Name != "" && recorded.Name != name {
		return managed.ExternalObservation{}, fmt.Errorf("external name %q differs from the declared Identity %q; it cannot change after creation", name, recorded.Name)
	}
	if meta.WasDeleted(cr) && recorded.UID != "" {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	description := recorded.Description
	if description == "" {
		description = cr.Spec.ForProvider.Description
	}
	uid, err := e.declare(ctx, cr, name, description)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	cr.Status.AtProvider = v1alpha1.IdentityObservation{Name: name, UID: uid, Description: description}
	upToDate := description == cr.Spec.ForProvider.Description
	if upToDate {
		cr.Status.SetConditions(xpv2.Available())
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate}, nil
}

// Create declares the record. Its answer cannot be kept: Crossplane reverts status writes made in
// Create, so the next Observe learns the UID.
func (e *external) Create(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalCreation, error) {
	name := meta.GetExternalName(cr)
	if name == "" {
		return managed.ExternalCreation{}, errors.New("external name is required")
	}
	_, err := e.declare(ctx, cr, name, cr.Spec.ForProvider.Description)
	return managed.ExternalCreation{}, err
}

func (e *external) Update(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalUpdate, error) {
	description := cr.Spec.ForProvider.Description
	uid, err := e.declare(ctx, cr, cr.Status.AtProvider.Name, description)
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	cr.Status.AtProvider.UID = uid
	cr.Status.AtProvider.Description = description
	return managed.ExternalUpdate{}, nil
}

// Delete withdraws the record. PolicyService refuses with FAILED_PRECONDITION while claims name it;
// the error leaves the finalizer on the object, and Crossplane retries with backoff until the claims
// are released.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.Identity) (managed.ExternalDelete, error) {
	recorded := cr.Status.AtProvider
	_, err := e.policy.WithdrawDeclaredIdentity(ctx, &policypb.WithdrawDeclaredIdentityRequest{
		Name:        recorded.Name,
		Uid:         recorded.UID,
		Declaration: declarationKey(cr),
	})
	if err != nil {
		return managed.ExternalDelete{}, fmt.Errorf("withdraw declared Identity %q: %w", recorded.Name, err)
	}
	cr.Status.AtProvider = v1alpha1.IdentityObservation{Name: recorded.Name, Withdrawn: true}
	return managed.ExternalDelete{}, nil
}

func (*external) Disconnect(context.Context) error { return nil }

func newReconciler(mgr ctrl.Manager, policy PolicyService) *managed.Reconciler {
	return managed.NewReconciler(
		mgr, resource.ManagedKind(v1alpha1.IdentityGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.Identity](&connector{policy: policy}),
		managed.WithPollInterval(time.Minute),
		managed.WithInitializers(managed.NewNameAsExternalName(mgr.GetClient())),
		// Declaring is idempotent on (name, declaration), so a create whose outcome was lost is safe to repeat.
		managed.WithDeterministicExternalName(true),
		// PolicyService answers each declaration consistently, so a missing record is not a lagging read.
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
}

// Setup registers the Identity controller.
func Setup(mgr ctrl.Manager, policy PolicyService) error {
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-identity").For(&v1alpha1.Identity{}).Complete(newReconciler(mgr, policy))
}
