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
	response, err := o.service.GetStandingWorkloadRegistration(ctx, declarationOwner(cr))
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
	if response.GetReady() {
		cr.SetConditions(xpv2.Available())
	} else {
		cr.SetConditions(xpv2.Unavailable().WithMessage("Waiting for the workload issuer"))
	}
	return managed.ExternalObservation{
		ResourceExists: true, ResourceUpToDate: response.GetIdentityName() == cr.Spec.ForProvider.IdentityName,
	}, nil
}

func (o standingWorkloads) Create(ctx context.Context, cr *v1alpha1.StandingWorkloadRegistration) (managed.ExternalCreation, error) {
	_, err := o.service.EnsureStandingWorkloadRegistration(ctx, &policypb.EnsureStandingWorkloadRegistrationRequest{
		Owner: declarationOwner(cr), IdentityName: cr.Spec.ForProvider.IdentityName,
	})
	return managed.ExternalCreation{}, err
}

func (standingWorkloads) Update(context.Context, *v1alpha1.StandingWorkloadRegistration) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, fmt.Errorf("replace this declaration to change the subject")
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
