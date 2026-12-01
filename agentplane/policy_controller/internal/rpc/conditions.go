package rpc

import (
	"context"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policyapply "github.com/agentydragon/ducktape/agentplane/policy/client/apply"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (s *Service) ReportPolicyBindingCondition(ctx context.Context, request *policypb.ReportPolicyBindingConditionRequest) (*policypb.ReportPolicyBindingConditionResponse, error) {
	if err := s.requireReader(ctx); err != nil {
		return nil, err
	}
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	caller, ok := admitted.(auth.ServiceAdmission)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "service caller required")
	}
	reported := request.GetCondition()
	if reported.GetType() == "" {
		return nil, status.Error(codes.InvalidArgument, "condition type is required")
	}
	if !slices.Contains(conditionTypes[caller.Caller.SPIFFEID], reported.GetType()) {
		return nil, status.Error(codes.PermissionDenied, "service does not own this binding condition")
	}
	condition := metav1.Condition{
		Type: reported.GetType(), Status: metav1.ConditionStatus(reported.GetStatus()),
		Reason: reported.GetReason(), Message: reported.GetMessage(), ObservedGeneration: request.GetGeneration(),
	}
	if request.GetName() == "" || request.GetUid() == "" || condition.Reason == "" ||
		(condition.Status != metav1.ConditionTrue && condition.Status != metav1.ConditionFalse && condition.Status != metav1.ConditionUnknown) {
		return nil, status.Error(codes.InvalidArgument, "binding name, UID and condition are required")
	}
	if kubePolicyFixtures && s.policies == nil {
		binding, err := s.getBinding(ctx, request.GetName())
		if err != nil {
			return nil, err
		}
		if string(binding.UID) != request.GetUid() || binding.Generation != request.GetGeneration() {
			return nil, policyError(ctx, identitystore.ErrPolicyChanged)
		}
		configuration := policyapply.PrepareConditionApply(binding, condition)
		if configuration != nil {
			configuration.WithUID(binding.UID).WithResourceVersion(binding.ResourceVersion)
			if err := s.objects.Status().Apply(ctx, configuration, client.FieldOwner(caller.Caller.SPIFFEID), client.ForceOwnership); err != nil {
				return nil, unavailable(ctx, err)
			}
		}
	} else {
		err := s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
			record, err := tx.Policy(identitystore.Binding, request.GetName())
			if err != nil {
				return err
			}
			var binding policyapi.PolicyBinding
			if err := record.Decode(&binding); err != nil {
				return err
			}
			if string(binding.UID) != request.GetUid() || binding.Generation != request.GetGeneration() {
				return identitystore.ErrPolicyChanged
			}
			if !apimeta.SetStatusCondition(&binding.Status.Conditions, condition) {
				return nil
			}
			updated, err := recordObject(&binding, identitystore.Binding)
			if err != nil {
				return err
			}
			record.Object = updated.Object
			return tx.Update(&record)
		})
		if err != nil {
			return nil, policyError(ctx, err)
		}
	}
	return &policypb.ReportPolicyBindingConditionResponse{}, nil
}
