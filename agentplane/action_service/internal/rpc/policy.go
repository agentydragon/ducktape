package rpc

import (
	"context"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policyview"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (s *Service) GetActionPolicy(ctx context.Context, request *action_servicepb.GetActionPolicyRequest) (*action_servicepb.GetActionPolicyResponse, error) {
	policy, err := s.actionPolicy(ctx, request.GetSubject(), request.IdentityUid, request.ProtoReflect().GetUnknown(), true)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.GetActionPolicyResponse{ActionPolicy: policy}, nil
}

// actionPolicy resolves GetActionPolicy's and WatchActionPolicy's shared selector. unknown is the request's unknown
// fields.
func (s *Service) actionPolicy(ctx context.Context, account *identitypb.ServiceAccount, identityUID *string, unknown []byte, refresh bool) (*action_servicepb.CallerActionPolicy, error) {
	var subject reader.Subject
	viewer := policyview.Workload
	switch principal := grpcgate.Admitted(ctx).Principal.(type) {
	case store.Owner:
		subject = policySubject(principal)
	case store.OperatorPrincipal:
		viewer = policyview.Operator
	}
	// A retired selector must never fall back to the caller's own policy.
	if len(unknown) != 0 {
		return nil, invalidRequest("unknown policy selector")
	}
	switch {
	case account != nil && identityUID != nil:
		return nil, invalidRequest("set only one policy selector")
	case account != nil:
		if len(validation.IsDNS1123Label(account.GetNamespace())) != 0 || len(validation.IsDNS1123Subdomain(account.GetName())) != 0 {
			return nil, invalidRequest("subject must set a valid ServiceAccount namespace and name")
		}
		subject = reader.ServiceAccount{Namespace: account.GetNamespace(), Name: account.GetName()}
	case identityUID != nil:
		if !canonicaluuid.Valid(*identityUID) {
			return nil, invalidRequest("identity_uid must be a canonical UUID")
		}
		subject, _ = s.policy.Rules.IdentityByUID(*identityUID)
	case subject == nil:
		return nil, invalidRequest("an operator must name a ServiceAccount or Identity")
	}
	// The policy read may land on a different replica than ListActionGroups.
	// Warm missing rosters on opening, never in response to a watch wakeup.
	if refresh {
		var wg sync.WaitGroup
		for _, group := range s.catalog.Groups() {
			if group.CallerProfileID != "" && group.ObservedActions == nil {
				wg.Go(func() { group.Current(ctx) })
			}
		}
		wg.Wait()
	}
	return policyview.View(s.policy, subject, viewer, s.catalog), nil
}

// WatchActionPolicy follows the same view and authorization as GetActionPolicy. Subscribing before each read
// prevents a change between the read and the wait from being lost.
func (s *Service) WatchActionPolicy(request *action_servicepb.WatchActionPolicyRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionPolicyResponse]) error {
	ctx := stream.Context()
	writeCtx, stopWrites := watchWriteContext(ctx, s.gate)
	defer stopWrites()
	recheck := time.NewTicker(recheckInterval)
	defer recheck.Stop()
	var previous *action_servicepb.CallerActionPolicy
	for {
		catalogChanged := s.catalog.Changed()
		rulesChanged := s.policy.Rules.Changed()
		healthChanged := s.policy.Health.Changed()
		current, err := s.actionPolicy(ctx, request.GetSubject(), request.IdentityUid, request.ProtoReflect().GetUnknown(), previous == nil)
		if err != nil {
			return err
		}
		if !proto.Equal(previous, current) {
			if err := send(ctx, writeCtx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchActionPolicyResponse{ActionPolicy: current}); err != nil {
				return err
			}
			previous = current
		}
		select {
		case <-catalogChanged:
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
