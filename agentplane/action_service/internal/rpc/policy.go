package rpc

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policyview"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (s *Service) GetActionPolicy(ctx context.Context, request *action_servicepb.GetActionPolicyRequest) (*action_servicepb.GetActionPolicyResponse, error) {
	var subject reader.Subject
	viewer := policyview.Workload
	switch principal := grpcgate.Admitted(ctx).Principal.(type) {
	case store.Owner:
		subject = policySubject(principal)
	case store.OperatorPrincipal:
		viewer = policyview.Operator
	}
	account, identity := request.GetSubject(), request.GetIdentity()
	selectedUID := request.IdentityUid
	if selector := request.GetIdentitySelector(); selector != nil {
		if selectedUID != nil {
			return nil, invalidRequest("set only one policy selector")
		}
		selectedUID = &selector.Uid
	}
	if selectedUID != nil && (identity != nil || account != nil) {
		return nil, invalidRequest("set only one policy selector")
	}
	switch {
	case account != nil && identity != nil:
		return nil, invalidRequest("set only one of subject (ServiceAccount) and identity")
	case account != nil:
		if len(validation.IsDNS1123Label(account.GetNamespace())) != 0 || len(validation.IsDNS1123Subdomain(account.GetName())) != 0 {
			return nil, invalidRequest("subject must set a valid ServiceAccount namespace and name")
		}
		subject = reader.ServiceAccount{Namespace: account.GetNamespace(), Name: account.GetName()}
	case identity != nil || selectedUID != nil:
		raw := identity.GetUid()
		if selectedUID != nil {
			raw = *selectedUID
		}
		uid, err := uuid.Parse(raw)
		if (identity.GetName() != "" && len(validation.IsDNS1123Subdomain(identity.GetName())) != 0) || err != nil || uid == uuid.Nil || uid.String() != raw {
			return nil, invalidRequest("identity needs a canonical UUID and any supplied name must be valid")
		}
		if identity.GetName() == "" {
			subject = s.policy.Rules.IdentityByUID(raw)
		} else {
			subject = reader.Identity{Name: identity.GetName(), UID: identity.GetUid()}
		}
	case subject == nil:
		return nil, invalidRequest("an operator must name a ServiceAccount or Identity")
	}
	return &action_servicepb.GetActionPolicyResponse{ActionPolicy: policyview.View(s.policy, subject, viewer)}, nil
}

// WatchActionPolicy follows the same view and authorization as GetActionPolicy. Subscribing before each read
// prevents a change between the read and the wait from being lost.
func (s *Service) WatchActionPolicy(request *action_servicepb.GetActionPolicyRequest, stream grpc.ServerStreamingServer[action_servicepb.GetActionPolicyResponse]) error {
	ctx := stream.Context()
	writeCtx, stopWrites := watchWriteContext(ctx, s.gate)
	defer stopWrites()
	recheck := time.NewTicker(recheckInterval)
	defer recheck.Stop()
	var previous *action_servicepb.GetActionPolicyResponse
	for {
		rulesChanged := s.policy.Rules.Changed()
		healthChanged := s.policy.Health.Changed()
		current, err := s.GetActionPolicy(ctx, request)
		if err != nil {
			return err
		}
		if !proto.Equal(previous, current) {
			if err := send(ctx, writeCtx, s.gate, stream, current); err != nil {
				return err
			}
			previous = current
		}
		select {
		case <-rulesChanged:
		case <-healthChanged:
		case <-recheck.C:
			if err := s.gate.Recheck(ctx); err != nil {
				return err
			}
		case <-s.gate.DrainingContext().Done():
			return grpcgate.ErrDraining
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
