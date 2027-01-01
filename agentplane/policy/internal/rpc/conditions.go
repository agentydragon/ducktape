package rpc

import (
	"context"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (s *Service) ReportPolicyBindingCondition(ctx context.Context, request *policypb.ReportPolicyBindingConditionRequest) (*policypb.ReportPolicyBindingConditionResponse, error) {
	if err := s.requireReader(ctx, policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName); err != nil {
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
	condition := &resourcepb.Condition{
		Type: reported.GetType(), Status: reported.GetStatus(), Reason: reported.GetReason(), Message: reported.GetMessage(),
		ObservedGeneration: request.GetGeneration(),
	}
	uid, err := parseRecordUID(request.GetUid())
	if err != nil || condition.GetReason() == "" || !slices.Contains([]string{"True", "False", "Unknown"}, condition.GetStatus()) {
		return nil, status.Error(codes.InvalidArgument, "binding UID and condition are required")
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.PolicyByUID(identitystore.Binding, uid)
		if err != nil {
			return err
		}
		binding, err := storedAs[*recordspb.PolicyBinding](record)
		if err != nil {
			return err
		}
		if (request.GetName() != "" && request.GetName() != record.Name) || record.UID.String() != request.GetUid() || binding.GetGeneration() != request.GetGeneration() {
			return identitystore.ErrPolicyChanged
		}
		if binding.Status == nil {
			binding.Status = &resourcepb.Status{}
		}
		if !setCondition(binding.Status, condition, timestamppb.Now()) {
			return nil
		}
		return tx.Update(&record)
	})
	if err != nil {
		return nil, policyError(ctx, err)
	}
	return &policypb.ReportPolicyBindingConditionResponse{}, nil
}

// setCondition records reported under its type, as Kubernetes status conditions do: the transition
// time moves only when the status does. It reports whether anything changed.
func setCondition(state *resourcepb.Status, reported *resourcepb.Condition, now *timestamppb.Timestamp) bool {
	i := slices.IndexFunc(state.GetConditions(), func(known *resourcepb.Condition) bool { return known.GetType() == reported.GetType() })
	if i < 0 {
		reported.LastTransitionTime = now
		state.Conditions = append(state.Conditions, reported)
		return true
	}
	known := state.GetConditions()[i]
	if known.GetStatus() != reported.GetStatus() {
		reported.LastTransitionTime = now
	} else {
		reported.LastTransitionTime = known.GetLastTransitionTime()
	}
	if proto.Equal(known, reported) {
		return false
	}
	state.Conditions[i] = reported
	return true
}
