package policy

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	ctrl "sigs.k8s.io/controller-runtime"
)

type standingWorkloads struct{ service policypb.PolicyServiceClient }

func SetupStandingWorkloads(mgr ctrl.Manager, service policypb.PolicyServiceClient) error {
	reconciler := managed.NewReconciler(
		mgr, resource.ManagedKind(v1alpha1.StandingWorkloadRegistrationGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.StandingWorkloadRegistration](standingWorkloads{service}),
		managed.WithPollInterval(time.Minute),
		managed.WithInitializers(managed.NewNameAsExternalName(mgr.GetClient())),
		managed.WithDeterministicExternalName(true),
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-standing-workload").
		For(&v1alpha1.StandingWorkloadRegistration{}).Complete(reconciler)
}

func declarationOwner(cr *v1alpha1.StandingWorkloadRegistration) *policypb.StandingWorkloadRegistration {
	return &policypb.StandingWorkloadRegistration{Namespace: cr.Namespace, Name: cr.Name, DeclarationUid: string(cr.UID)}
}

func (o standingWorkloads) Connect(context.Context, *v1alpha1.StandingWorkloadRegistration) (managed.TypedExternalClient[*v1alpha1.StandingWorkloadRegistration], error) {
	return o, nil
}

func (o standingWorkloads) Observe(ctx context.Context, cr *v1alpha1.StandingWorkloadRegistration) (managed.ExternalObservation, error) {
	if external := meta.GetExternalName(cr); external != "" && external != cr.Name {
		return managed.ExternalObservation{}, fmt.Errorf("external name must match metadata.name")
	}
	response, err := o.service.GetStandingWorkloadRegistration(ctx, &policypb.GetStandingWorkloadRegistrationRequest{Owner: declarationOwner(cr)})
	deleting := meta.WasDeleted(cr)
	if status.Code(err) == codes.NotFound {
		if cr.Status.AtProvider.UID == "" || deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("observed registration is gone")
	}
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	id := response.GetRegistration()
	if id.GetUid() == "" || id.GetNamespace() != cr.Namespace || id.GetName() != cr.Name {
		return managed.ExternalObservation{}, fmt.Errorf("PolicyService returned an incomplete standing registration")
	}
	if previous := cr.Status.AtProvider.UID; previous != "" && previous != id.GetUid() {
		if deleting {
			return managed.ExternalObservation{}, nil
		}
		return managed.ExternalObservation{}, fmt.Errorf("registration was replaced")
	}
	cr.Status.AtProvider.UID = id.GetUid()
	if deleting {
		return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
	}
	if response.GetIdentityName() != cr.Spec.ForProvider.IdentityName {
		return managed.ExternalObservation{}, fmt.Errorf("registration Identity name %q differs from forProvider.identityName %q; replace this declaration to change the subject", response.GetIdentityName(), cr.Spec.ForProvider.IdentityName)
	}
	if response.GetIdentityUid() == "" {
		return managed.ExternalObservation{}, fmt.Errorf("standing registration has no Identity UID pin; revoke and recreate it")
	}
	if _, err := desiredStandingIdentityUID(ctx, o.service, cr, response.GetIdentityUid()); err != nil {
		return managed.ExternalObservation{}, err
	}
	if response.GetReady() {
		cr.SetConditions(xpv2.Available())
	} else {
		cr.SetConditions(xpv2.Unavailable().WithMessage("Waiting for the workload issuer"))
	}
	return managed.ExternalObservation{
		ResourceExists: true, ResourceUpToDate: true,
	}, nil
}

func (o standingWorkloads) Create(ctx context.Context, cr *v1alpha1.StandingWorkloadRegistration) (managed.ExternalCreation, error) {
	identityUID, err := desiredStandingIdentityUID(ctx, o.service, cr, "")
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	response, err := o.service.EnsureStandingWorkloadRegistration(ctx, &policypb.EnsureStandingWorkloadRegistrationRequest{
		Owner: declarationOwner(cr), IdentityUid: identityUID,
	})
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	if response.GetRegistration().GetUid() == "" || response.GetIdentityUid() != identityUID {
		return managed.ExternalCreation{}, fmt.Errorf("PolicyService did not retain the requested Identity UID pin")
	}
	return managed.ExternalCreation{}, nil
}

func (o standingWorkloads) Update(ctx context.Context, cr *v1alpha1.StandingWorkloadRegistration) (managed.ExternalUpdate, error) {
	if cr.Status.AtProvider.UID == "" {
		return managed.ExternalUpdate{}, fmt.Errorf("updating a standing registration requires an observed UID")
	}
	observed, err := o.service.GetStandingWorkloadRegistration(ctx, &policypb.GetStandingWorkloadRegistrationRequest{Owner: declarationOwner(cr)})
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	if observed.GetRegistration().GetUid() != cr.Status.AtProvider.UID {
		return managed.ExternalUpdate{}, fmt.Errorf("registration was replaced")
	}
	if observed.GetIdentityName() != cr.Spec.ForProvider.IdentityName {
		return managed.ExternalUpdate{}, fmt.Errorf("registration Identity name %q differs from forProvider.identityName %q; replace this declaration to change the subject", observed.GetIdentityName(), cr.Spec.ForProvider.IdentityName)
	}
	if observed.GetIdentityUid() == "" {
		return managed.ExternalUpdate{}, fmt.Errorf("standing registration has no Identity UID pin; revoke and recreate it")
	}
	identityUID, err := desiredStandingIdentityUID(ctx, o.service, cr, observed.GetIdentityUid())
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	updated, err := o.service.EnsureStandingWorkloadRegistration(ctx, &policypb.EnsureStandingWorkloadRegistrationRequest{
		Owner: declarationOwner(cr), IdentityUid: identityUID, RecordUid: cr.Status.AtProvider.UID,
	})
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	if updated.GetRegistration().GetUid() != cr.Status.AtProvider.UID || updated.GetIdentityUid() != identityUID {
		return managed.ExternalUpdate{}, fmt.Errorf("PolicyService did not retain the requested Identity UID pin for the observed registration")
	}
	return managed.ExternalUpdate{}, nil
}

func desiredStandingIdentityUID(ctx context.Context, service policypb.PolicyServiceClient, cr *v1alpha1.StandingWorkloadRegistration, observedUID string) (string, error) {
	var referencePolicy v1alpha1.ReferencePolicy
	if policies := cr.Spec.ReferencePolicies; policies != nil && policies.Identity != nil {
		referencePolicy = *policies.Identity
	}
	always, err := resolvesAlways(referencePolicy)
	if err != nil {
		return "", fmt.Errorf("referencePolicies.identity: %w", err)
	}
	explicitUID := cr.Spec.ForProvider.IdentityUID
	if explicitUID != "" {
		if always {
			return "", fmt.Errorf("referencePolicies.identity cannot use Always with an explicit forProvider.identityUid")
		}
		if observedUID != "" && observedUID != explicitUID {
			return "", fmt.Errorf("registration is pinned to Identity UID %q; changing to %q requires replacing this declaration", observedUID, explicitUID)
		}
		// The declaration specifies both fields. On creation, verify the
		// authored name before sending just the UID. Existing records have
		// already been checked against both fields during observation.
		if observedUID == "" {
			live, err := identityUID(service)(ctx, cr.Spec.ForProvider.IdentityName)
			if err != nil {
				return "", fmt.Errorf("resolve standing Identity: %w", err)
			}
			if live != explicitUID {
				return "", fmt.Errorf("Identity %q does not match the declared UID", cr.Spec.ForProvider.IdentityName)
			}
		}
		return explicitUID, nil
	}
	uid, err := resolveReferenceUID(
		ctx, cr.Spec.ForProvider.IdentityName, observedUID, observedUID != "", referencePolicy, identityUID(service),
	)
	if err != nil {
		return "", fmt.Errorf("resolve Identity %q: %w", cr.Spec.ForProvider.IdentityName, err)
	}
	if observedUID != "" && observedUID != uid {
		return "", fmt.Errorf("Identity %q now has UID %q but this registration is pinned to UID %q; replace this declaration to change the subject", cr.Spec.ForProvider.IdentityName, uid, observedUID)
	}
	return uid, nil
}

func (o standingWorkloads) Delete(ctx context.Context, cr *v1alpha1.StandingWorkloadRegistration) (managed.ExternalDelete, error) {
	if cr.Status.AtProvider.UID == "" {
		return managed.ExternalDelete{}, fmt.Errorf("revoking a standing registration requires an observed UID")
	}
	_, err := o.service.RevokeStandingWorkloadRegistration(ctx, &policypb.RevokeStandingWorkloadRegistrationRequest{
		Owner: declarationOwner(cr), RecordUid: cr.Status.AtProvider.UID,
	})
	return managed.ExternalDelete{}, err
}

func (standingWorkloads) Disconnect(context.Context) error { return nil }
